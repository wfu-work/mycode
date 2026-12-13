import Foundation

/// Parsed SSE frame delivered by `GET /api/v1/events`.
public struct MyCodeSSEFrame: Equatable, Sendable {
    public let seq: UInt64
    public let event: String
    public let data: Data

    public init(seq: UInt64, event: String, data: Data) {
        self.seq = seq
        self.event = event
        self.data = data
    }
}

public enum MyCodeRemoteError: LocalizedError {
    case invalidURL
    case invalidPairingInput
    case notConnected
    case httpError(Int, String)
    case worktreeIgnored(Int, String)
    case unauthorized

    public var errorDescription: String? {
        switch self {
        case .invalidURL: "宿主机地址格式无效"
        case .invalidPairingInput: "配对二维码或配对码格式无效"
        case .notConnected: "尚未连接宿主机"
        case .unauthorized: "设备授权已失效，请重新配对"
        case .worktreeIgnored(_, let message): message
        case .httpError(let code, let msg): "宿主机返回错误 (\(code))：\(msg)"
        }
    }
}

/// Incremental byte-level Server-Sent Events parser.
/// NOTE: Do NOT replace with `URLSession.AsyncBytes.lines` — Foundation's
/// `AsyncLineSequence` omits blank lines, which silently swallows SSE `\n\n`
/// event terminators and prevents frames from ever being emitted.
public struct MyCodeSSEParser: Sendable {
    private var lineBuffer: [UInt8] = []
    private var currentID: UInt64
    private var currentEvent: String = "message"
    private var dataLines: [String] = []

    public init(initialSeq: UInt64 = 0) {
        self.currentID = initialSeq
    }

    public mutating func feed(_ byte: UInt8) -> MyCodeSSEFrame? {
        if byte == 0x0A { // '\n'
            if lineBuffer.last == 0x0D { // strip optional '\r'
                lineBuffer.removeLast()
            }
            let line = String(decoding: lineBuffer, as: UTF8.self)
            lineBuffer.removeAll(keepingCapacity: true)
            return processLine(line)
        }
        lineBuffer.append(byte)
        return nil
    }

    private mutating func processLine(_ line: String) -> MyCodeSSEFrame? {
        if line.isEmpty {
            guard !dataLines.isEmpty else { return nil }
            let joined = dataLines.joined(separator: "\n")
            let frame = MyCodeSSEFrame(seq: currentID, event: currentEvent, data: Data(joined.utf8))
            currentEvent = "message"
            dataLines.removeAll(keepingCapacity: true)
            return frame
        }
        if line.hasPrefix(":") {
            return nil // SSE comment / heartbeat ping
        }
        if line.hasPrefix("id:") {
            let v = line.dropFirst(3).trimmingCharacters(in: .whitespaces)
            if let parsed = UInt64(v) { currentID = parsed }
        } else if line.hasPrefix("event:") {
            currentEvent = line.dropFirst(6).trimmingCharacters(in: .whitespaces)
        } else if line.hasPrefix("data:") {
            var payload = line.dropFirst(5)
            if payload.first == " " { payload = payload.dropFirst() }
            dataLines.append(String(payload))
        }
        return nil
    }
}

/// Real REST + SSE client connecting MyCode Mobile directly to `mycode serve` over LAN (or HTTPS).
public final class LiveMyCodeServeClient: MyCodeBackendClient, Sendable {
    public let credentials: PairedHostCredentials
    private let baseURL: URL
    private let session: URLSession
    private let sseSession: URLSession

    public init(credentials: PairedHostCredentials, session: URLSession = .shared) throws {
        guard let url = Self.normalizeBaseURL(credentials.baseURL) else {
            throw MyCodeRemoteError.invalidURL
        }
        self.credentials = credentials
        self.baseURL = url
        self.session = session

        let sseCfg = URLSessionConfiguration.ephemeral
        // Apple's CFNetwork rejects Double.infinity as an immediate timeout; use a finite 24h ceiling.
        sseCfg.timeoutIntervalForRequest = 86_400
        sseCfg.timeoutIntervalForResource = 86_400
        sseCfg.requestCachePolicy = .reloadIgnoringLocalCacheData
        self.sseSession = URLSession(configuration: sseCfg)
    }

    // MARK: - URL & Pairing Helpers

    public static func normalizeBaseURL(_ raw: String) -> URL? {
        var trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return nil }
        if !trimmed.hasPrefix("http://") && !trimmed.hasPrefix("https://") {
            trimmed = "http://" + trimmed
        }
        while trimmed.hasSuffix("/") {
            trimmed.removeLast()
        }
        guard let url = URL(string: trimmed), url.host != nil else {
            return nil
        }
        return url
    }

    /// Parses `mycode://pair?host=http://192.168.1.8:8420&code=ABCDEF12`.
    public static func parsePairingURI(_ raw: String) -> (baseURL: String, code: String)? {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard let comps = URLComponents(string: trimmed),
              comps.scheme == "mycode",
              comps.host == "pair" else {
            return nil
        }
        let host = comps.queryItems?.first(where: { $0.name == "host" })?.value?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let code = comps.queryItems?.first(where: { $0.name == "code" })?.value?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        guard !host.isEmpty, !code.isEmpty else { return nil }
        return (host, code)
    }

    /// Exchanges a one-time pairing code with `POST /api/v1/pair`.
    public static func pair(
        rawHost: String,
        code: String,
        deviceName: String,
        clientID: String = "",
        session: URLSession = .shared
    ) async throws -> (PairedHostCredentials, HostProfile) {
        guard let base = normalizeBaseURL(rawHost) else {
            throw MyCodeRemoteError.invalidURL
        }
        let cleanCode = code.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !cleanCode.isEmpty else {
            throw MyCodeRemoteError.invalidPairingInput
        }

        let endpoint = base.appendingPathComponent("api/v1/pair")
        var req = URLRequest(url: endpoint)
        req.httpMethod = "POST"
        req.timeoutInterval = 10
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        let id = clientID.isEmpty ? await MyCodeKeychainStore.clientID() : clientID
        let payload = [
            "code": cleanCode,
            "device_name": deviceName,
            "client_id": id
        ]
        req.httpBody = try JSONSerialization.data(withJSONObject: payload)

        let start = Date()
        let (data, resp) = try await session.data(for: req)
        let latencyMs = max(1, Int(Date().timeIntervalSince(start) * 1000))
        try validateHTTP(resp, data: data)

        let decoded = try JSONDecoder().decode(PairResponseDTO.self, from: data)
        let creds = PairedHostCredentials(
            baseURL: base.absoluteString,
            token: decoded.token,
            deviceID: decoded.device_id,
            hostName: decoded.host.name
        )
        let hostProfile = HostProfile(
            id: decoded.host.id,
            name: decoded.host.name,
            tailscaleHost: decoded.host.tailscale_host.isEmpty ? base.absoluteString : decoded.host.tailscale_host,
            latencyMs: latencyMs,
            isOnline: true,
            sseConnected: true,
            version: decoded.host.version,
            latencyHistory: Array(repeating: Double(latencyMs), count: 10)
        )
        return (creds, hostProfile)
    }

    // MARK: - MyCodeBackendClient Conformance

    public func fetchSnapshot(refreshDiffs: Bool = false) async throws -> WorkspaceSnapshot {
        let start = Date()
        let query = refreshDiffs ? [URLQueryItem(name: "refresh", value: "1")] : []
        let data = try await send(method: "GET", path: "api/v1/snapshot", queryItems: query, body: nil)
        let latencyMs = max(1, Int(Date().timeIntervalSince(start) * 1000))
        let dto = try Self.makeDecoder().decode(SnapshotDTO.self, from: data)
        return dto.toDomain(baseURL: baseURL.absoluteString, latencyMs: latencyMs)
    }

    public func listDirectory(path: String) async throws -> HostDirListing {
        let query = path.isEmpty ? [] : [URLQueryItem(name: "path", value: path)]
        let data = try await send(method: "GET", path: "api/v1/fs/list", queryItems: query, body: nil)
        let dto = try Self.makeDecoder().decode(DirListingDTO.self, from: data)
        return dto.toDomain()
    }

    public func registerRepo(path: String) async throws -> HostRepo {
        let data = try await send(method: "POST", path: "api/v1/repos", body: ["path": path])
        let dto = try Self.makeDecoder().decode(RepoDTO.self, from: data)
        return dto.toDomain()
    }

    public func fetchThread(id: String) async throws -> AgentThread {
        let data = try await send(method: "GET", path: "api/v1/threads/\(id)", body: nil)
        let dto = try Self.makeDecoder().decode(ThreadDTO.self, from: data)
        return dto.toDomain()
    }

    func fetchMessageImage(threadID: String, messageID: String, image: ChatImage) async throws -> Data {
        let limit = 10 * 1024 * 1024
        if let url = image.url {
            guard url.scheme == "https" else { throw URLError(.unsupportedURL) }
            let (bytes, response) = try await session.bytes(for: URLRequest(url: url, timeoutInterval: 20))
            guard let http = response as? HTTPURLResponse, http.statusCode == 200,
                  response.expectedContentLength <= Int64(limit),
                  response.mimeType?.hasPrefix("image/") == true else {
                throw URLError(.badServerResponse)
            }
            var data = Data()
            for try await byte in bytes {
                guard data.count < limit else { throw URLError(.dataLengthExceedsMaximum) }
                data.append(byte)
            }
            return data
        }
        let path = "api/v1/threads/\(threadID)/messages/\(messageID)/images/\(image.id)"
        let data = try await send(method: "GET", path: path, body: nil)
        guard data.count <= limit else { throw URLError(.dataLengthExceedsMaximum) }
        return data
    }

    public func fetchThreadDiffs(id: String) async throws -> [DiffFile] {
        let data = try await send(method: "GET", path: "api/v1/threads/\(id)/diff", body: nil)
        let dto = try Self.makeDecoder().decode(DiffListDTO.self, from: data)
        return dto.files.map { $0.toDomain() }
    }

    public func answerQuestion(threadID: String, questionID: String, answers: [AgentQuestionAnswer]?) async throws {
        _ = try await send(
            method: "POST",
            path: "api/v1/threads/\(threadID)/questions/\(questionID)",
            body: ["cancel": answers == nil, "answers": (answers ?? []).map { ["selected": $0.selected, "other": $0.other] }]
        )
    }

    public func resolveApproval(id: String, decision: ApprovalDecision) async throws {
        let decisionWire: String = switch decision {
        case .approved: "approved"
        case .alwaysAllowed: "always_allowed"
        case .denied: "denied"
        }
        _ = try await send(
            method: "POST",
            path: "api/v1/approvals/\(id)",
            body: ["decision": decisionWire]
        )
    }

    public func sendMessage(threadID: String, text: String, chips: [ComposerChip], mode: PermissionMode) async throws -> String {
        let quotedFiles = chips.filter { $0.kind == .file && $0.attachmentData == nil }.map(\.label)
        let attachedSummary = chips.isEmpty
            ? ""
            : chips.map(\.summaryLabel).joined(separator: " · ")

        let attachments = chips.compactMap { chip in
            chip.attachmentData.map { ["name": chip.label, "data": $0.base64EncodedString()] }
        }
        var body: [String: Any] = [
            "text": text,
            "attached_summary": attachedSummary,
            "quoted_files": quotedFiles,
            "permission_mode": mode.wireValue
        ]
        if !attachments.isEmpty { body["attachments"] = attachments }
        let suffix = attachments.isEmpty ? "" : "/attachments"
        _ = try await send(method: "POST", path: "api/v1/threads/\(threadID)/messages\(suffix)", body: body)
        // Live streaming updates arrive incrementally over SSE (`streamEvents`).
        return ""
    }

    func updateQueue(threadID: String, messageID: String, action: QueueAction) async throws {
        _ = try await send(method: "POST", path: "api/v1/threads/\(threadID)/queue/\(messageID)/\(action.rawValue)", body: nil)
    }

    public func cancelThread(threadID: String) async throws {
        _ = try await send(
            method: "POST",
            path: "api/v1/threads/\(threadID)/cancel",
            body: nil
        )
    }

    public func createThread(draft: NewTaskDraft) async throws -> AgentThread {
        var payload: [String: Any] = [
            "workspace_mode": draft.workspaceMode.apiValue,
            "base_branch": draft.baseBranch,
            "provider": draft.provider.rawValue,
            "prompt": draft.prompt
        ]
        if !draft.permissionMode.wireValue.isEmpty {
            payload["permission_mode"] = draft.permissionMode.wireValue
        }
        if let model = draft.model {
            payload["model_label"] = model.label
            payload["model_id"] = model.id
            payload["effort"] = model.defaultEffort
        }
        if !draft.repoPath.isEmpty {
            payload["repo_path"] = draft.repoPath
        }
        if !draft.repoName.isEmpty {
            payload["repo_name"] = draft.repoName
        }

        let data = try await send(
            method: "POST",
            path: "api/v1/threads",
            body: payload
        )
        let dto = try Self.makeDecoder().decode(ThreadDTO.self, from: data)
        return dto.toDomain()
    }

    public func setThreadUnread(threadID: String, unread: Bool) async throws {
        _ = try await send(
            method: "PUT",
            path: "api/v1/threads/\(threadID)/unread",
            body: ["unread": unread]
        )
    }

    public func updateThreadModel(threadID: String, modelID: String, modelLabel: String, effort: String) async throws -> AgentThread {
        let data = try await send(
            method: "PATCH",
            path: "api/v1/threads/\(threadID)",
            body: [
                "model_id": modelID,
                "model_label": modelLabel,
                "effort": effort
            ]
        )
        let dto = try Self.makeDecoder().decode(ThreadDTO.self, from: data)
        return dto.toDomain()
    }

    public func deleteThread(threadID: String, removeWorktree: Bool, discardIgnored: Bool) async throws {
        var query = removeWorktree ? [URLQueryItem(name: "remove_worktree", value: "1")] : []
        if removeWorktree && discardIgnored {
            query.append(URLQueryItem(name: "discard_ignored", value: "1"))
        }
        _ = try await send(
            method: "DELETE",
            path: "api/v1/threads/\(threadID)",
            queryItems: query,
            body: nil
        )
    }

    public func fetchDevices() async throws -> [PairedDeviceInfo] {
        let data = try await send(method: "GET", path: "api/v1/devices", body: nil)
        let dto = try Self.makeDecoder().decode(DevicesListDTO.self, from: data)
        return (dto.devices ?? []).map { $0.toDomain(currentDeviceID: credentials.deviceID) }
    }

    public func revokeDevice(id: String) async throws {
        _ = try await send(method: "DELETE", path: "api/v1/devices/\(id)", body: nil)
    }

    public func pairHost(qrPayload: String) async throws -> HostProfile {
        guard let parsed = Self.parsePairingURI(qrPayload) else {
            throw MyCodeRemoteError.invalidPairingInput
        }
        let (_, host) = try await Self.pair(rawHost: parsed.baseURL, code: parsed.code, deviceName: "iPhone", session: session)
        return host
    }

    public func registerPushTokens(apnsToken: String?, liveActivityToken: String?) async throws {
        _ = try await send(
            method: "POST",
            path: "api/v1/devices/push-tokens",
            body: [
                "apns_device_token": apnsToken ?? "",
                "live_activity_push_token": liveActivityToken ?? ""
            ]
        )
    }

    // MARK: - Real SSE Event Stream

    /// Opens `GET /api/v1/events?since=<seq>` and yields parsed SSE frames until canceled.
    public func streamEvents(
        since seq: UInt64,
        onConnected: (@Sendable () -> Void)? = nil
    ) -> AsyncThrowingStream<MyCodeSSEFrame, Error> {
        AsyncThrowingStream { continuation in
            let task = Task {
                do {
                    var comps = URLComponents(url: baseURL.appendingPathComponent("api/v1/events"), resolvingAgainstBaseURL: false)!
                    if seq > 0 {
                        comps.queryItems = [URLQueryItem(name: "since", value: String(seq))]
                    }
                    var req = URLRequest(url: comps.url!)
                    req.httpMethod = "GET"
                    req.timeoutInterval = 86_400
                    req.cachePolicy = .reloadIgnoringLocalCacheData
                    req.setValue("Bearer \(credentials.token)", forHTTPHeaderField: "Authorization")
                    req.setValue("text/event-stream", forHTTPHeaderField: "Accept")

                    let (bytes, resp) = try await sseSession.bytes(for: req)
                    if let http = resp as? HTTPURLResponse {
                        if http.statusCode == 401 {
                            throw MyCodeRemoteError.unauthorized
                        }
                        if http.statusCode >= 300 {
                            throw MyCodeRemoteError.httpError(http.statusCode, "SSE connect failed")
                        }
                    }
                    onConnected?()

                    var parser = MyCodeSSEParser(initialSeq: seq)
                    for try await byte in bytes {
                        if Task.isCancelled { break }
                        if let frame = parser.feed(byte) {
                            continuation.yield(frame)
                        }
                    }
                    continuation.finish()
                } catch {
                    continuation.finish(throwing: error)
                }
            }
            continuation.onTermination = { _ in task.cancel() }
        }
    }

    // MARK: - HTTP Core

    private func send(
        method: String,
        path: String,
        queryItems: [URLQueryItem] = [],
        body: [String: Any]?
    ) async throws -> Data {
        let targetURL: URL
        if queryItems.isEmpty {
            targetURL = baseURL.appendingPathComponent(path)
        } else {
            var comps = URLComponents(url: baseURL.appendingPathComponent(path), resolvingAgainstBaseURL: false)!
            comps.queryItems = queryItems
            targetURL = comps.url ?? baseURL.appendingPathComponent(path)
        }
        var req = URLRequest(url: targetURL)
        req.httpMethod = method
        req.timeoutInterval = 20
        req.setValue("Bearer \(credentials.token)", forHTTPHeaderField: "Authorization")
        if let body {
            req.setValue("application/json", forHTTPHeaderField: "Content-Type")
            req.httpBody = try JSONSerialization.data(withJSONObject: body)
        }
        let (data, resp) = try await session.data(for: req)
        try Self.validateHTTP(resp, data: data)
        return data
    }

    private static func validateHTTP(_ resp: URLResponse, data: Data) throws {
        guard let http = resp as? HTTPURLResponse else { return }
        if http.statusCode == 401 {
            throw MyCodeRemoteError.unauthorized
        }
        if http.statusCode >= 300 {
            let error = try? JSONDecoder().decode(ErrorDTO.self, from: data)
            let msg = error?.error
                ?? String(data: data, encoding: .utf8)
                ?? "unknown error"
            if http.statusCode == 409, let count = error?.ignored_paths, count > 0 {
                throw MyCodeRemoteError.worktreeIgnored(count, msg)
            }
            throw MyCodeRemoteError.httpError(http.statusCode, msg)
        }
    }

    public static func makeDecoder() -> JSONDecoder {
        JSONDecoder()
    }
}

// MARK: - Relative Time Formatting

private enum RelativeTimeFormatter {
    static func format(isoString: String?) -> String {
        guard let raw = isoString, !raw.isEmpty else { return "" }
        let date = parseISO8601(raw)
        guard let date else { return "" }

        let elapsed = Date().timeIntervalSince(date)
        if elapsed < 60 { return "刚刚" }
        if elapsed < 3600 { return "\(Int(elapsed / 60))m 前" }
        if elapsed < 86_400 { return "\(Int(elapsed / 3600))h 前" }
        if elapsed < 172_800 { return "昨天" }
        if elapsed < 604_800 { return "\(Int(elapsed / 86_400))天前" }

        let cal = Calendar.current
        let m = cal.component(.month, from: date)
        let d = cal.component(.day, from: date)
        return "\(m)/\(d)"
    }

    private static func parseISO8601(_ raw: String) -> Date? {
        let withFrac = ISO8601DateFormatter()
        withFrac.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        if let d = withFrac.date(from: raw) { return d }

        let plain = ISO8601DateFormatter()
        plain.formatOptions = [.withInternetDateTime]
        return plain.date(from: raw)
    }
}

// MARK: - Wire DTOs aligned 1:1 with `internal/core/types.go`

private struct ErrorDTO: Decodable {
    let error: String
    let ignored_paths: Int?
}

private struct HostInfoDTO: Decodable {
    let id: String
    let name: String
    let tailscale_host: String
    let version: String
    let online: Bool
}

private struct PairResponseDTO: Decodable {
    let device_id: String
    let device_name: String
    let token: String
    let host: HostInfoDTO
}

private struct RepoDTO: Decodable {
    let id: String
    let name: String
    let path: String
    // Some desktop releases omit this key for non-Git workspaces.
    let base_branch: String?
    let branches: [String]?

    func toDomain() -> HostRepo {
        let branch = base_branch ?? ""
        return HostRepo(
            id: id,
            name: name,
            path: path,
            baseBranch: branch.isEmpty ? "main" : branch,
            branches: branches ?? []
        )
    }
}

private struct ModelOptionDTO: Decodable {
    let id: String
    let label: String
    let default_effort: String?
    let efforts: [String]?

    func toDomain() -> HostModelOption {
        HostModelOption(
            id: id,
            label: label.isEmpty ? id : label,
            defaultEffort: default_effort ?? "",
            efforts: efforts ?? []
        )
    }
}

private struct PermissionOptionDTO: Decodable {
    let id: String
    let label: String

    func toDomain() -> PermissionMode {
        PermissionMode(nativeID: id, label: label)
    }
}

private struct AgentInfoDTO: Decodable {
    let id: String
    let name: String
    let label: String
    let enabled: Bool
    let installed: Bool
    let default_model: String?
    let models: [ModelOptionDTO]?
    let permissions: [PermissionOptionDTO]?

    func toDomain() -> HostAgent {
        let prov = AgentProvider.from(apiID: id)
        return HostAgent(
            id: id,
            provider: prov,
            name: name.isEmpty ? prov.displayName : name,
            label: label.isEmpty ? prov.displayName : label,
            enabled: enabled,
            installed: installed,
            defaultModel: (default_model?.isEmpty == false) ? default_model! : prov.defaultModel,
            models: (models ?? []).map { $0.toDomain() },
            permissions: permissions?.map { $0.toDomain() }
        )
    }
}

private struct DirEntryDTO: Decodable {
    let name: String
    let path: String
    let is_git_repo: Bool

    func toDomain() -> HostDirEntry {
        HostDirEntry(name: name, path: path, isGitRepo: is_git_repo)
    }
}

private struct DirListingDTO: Decodable {
    let current_path: String
    let parent_path: String?
    let is_git_repo: Bool
    let entries: [DirEntryDTO]?

    func toDomain() -> HostDirListing {
        HostDirListing(
            currentPath: current_path,
            parentPath: (parent_path?.isEmpty == false) ? parent_path : nil,
            isGitRepo: is_git_repo,
            entries: (entries ?? []).map { $0.toDomain() }
        )
    }
}

private struct PlanStepDTO: Decodable {
    let id: String
    let title: String
    let status: String

    func toDomain() -> PlanStep {
        let st: PlanStep.Status = switch status {
        case "done": .done
        case "in_progress": .inProgress
        default: .pending
        }
        return PlanStep(id: id, title: title, status: st)
    }
}

private struct ToolCallDTO: Decodable {
    let id: String
    let kind: String
    let label: String
    let duration_text: String
    let is_running: Bool
    let output: String
    let failed: Bool?
    let hook_name: String?

    func toDomain() -> ToolCallRecord {
        let k: ToolCallRecord.Kind = switch kind {
        case "edit", "write", "delete": .edit
        case "command": .command
        case "reasoning": .reasoning
        case "status": .status
        default: .read
        }
        return ToolCallRecord(
            id: id,
            kind: k,
            label: label.isEmpty ? kind : label,
            durationText: duration_text,
            isRunning: is_running,
            output: output,
            failed: failed,
            hookName: hook_name
        )
    }
}

private struct ChatTimelineEntryDTO: Decodable {
    let id: String
    let kind: String
    let text: String?
    let tools: [ToolCallDTO]?
    let question_id: String?

    func toDomain() -> ChatTimelineEntry? {
        let content: ChatTimelineEntry.Content
        switch kind {
        case "text":
            guard let text, !text.isEmpty else { return nil }
            content = .text(text)
        case "activity":
            guard let tools, !tools.isEmpty else { return nil }
            content = .activity(tools.map { $0.toDomain() })
        case "question":
            guard let question_id, !question_id.isEmpty else { return nil }
            content = .question(question_id)
        default:
            return nil
        }
        return ChatTimelineEntry(id: id, content: content)
    }
}

private struct MessageDTO: Decodable {
    let id: String
    let role: String
    let text: String
    let attached_summary: String?
    let reasoning_duration: String?
    let reasoning_steps: [String]?
    let plan_steps: [PlanStepDTO]?
    let tools: [ToolCallDTO]?
    let is_streaming: Bool?
    let questions: [AgentQuestionnaire]?
    let timeline: [ChatTimelineEntryDTO]?
    let images: [ChatImage]?
    let changed_files: [DiffFileDTO]?

    func toDomain() -> ChatTurn {
        ChatTurn(
            id: id,
            role: role == "user" ? .user : .assistant,
            text: text,
            attachedSummary: attached_summary,
            reasoningDuration: reasoning_duration,
            reasoningSteps: reasoning_steps ?? [],
            planSteps: (plan_steps ?? []).map { $0.toDomain() },
            tools: (tools ?? []).map { $0.toDomain() },
            isStreaming: is_streaming ?? false,
            questions: questions,
            timeline: timeline?.compactMap { $0.toDomain() },
            images: images,
            changedFiles: changed_files?.map { $0.toDomain() }
        )
    }
}

private struct DiffLineDTO: Decodable {
    let kind: String
    let line_number: Int
    let text: String

    func toDomain() -> DiffLine {
        let k: DiffLine.Kind = switch kind {
        case "addition": .addition
        case "deletion": .deletion
        default: .context
        }
        return DiffLine(kind: k, lineNumber: line_number, text: text)
    }
}

private struct DiffFileDTO: Decodable {
    let id: String
    let name: String
    let path: String
    let change_kind: String
    let added: Int
    let deleted: Int
    let hunk_header: String
    let lines: [DiffLineDTO]?

    func toDomain() -> DiffFile {
        DiffFile(
            id: id,
            name: name,
            path: path,
            changeKind: change_kind.isEmpty ? "M" : change_kind,
            added: added,
            deleted: deleted,
            hunkHeader: hunk_header,
            lines: (lines ?? []).map { $0.toDomain() }
        )
    }
}

private struct DiffListDTO: Decodable {
    let files: [DiffFileDTO]
}

private struct ThreadDTO: Decodable {
    let id: String
    let repo_name: String
    let title: String
    let snippet: String
    let branch: String
    let base_branch: String
    let workspace: String?
    let provider: String
    let model: String
    let model_id: String?
    let effort: String?
    let permission_mode: String?
    let status: String
    let updated_at: String?
    let added: Int
    let deleted: Int
    let pr_number: String?
    let messages: [MessageDTO]?
    let queued_messages: [MessageDTO]?
    let can_manage_queue: Bool?
    let unread: Bool?
    let diffs: [DiffFileDTO]?

    func toDomain() -> AgentThread {
        let prov = AgentProvider.from(apiID: provider)
        let st: ThreadStatus = switch status {
        case "waiting": .waiting
        case "running": .running
        default: .ready
        }
        let relTime = RelativeTimeFormatter.format(isoString: updated_at)
        return AgentThread(
            id: id,
            title: title.isEmpty ? "未命名会话" : title,
            snippet: snippet.isEmpty ? "已就绪" : snippet,
            repoName: repo_name.isEmpty ? "快速对话" : repo_name,
            branch: branch.isEmpty ? "main" : branch,
            baseBranch: base_branch.isEmpty ? "main" : base_branch,
            workspace: (workspace?.isEmpty == false) ? workspace! : "worktree",
            provider: prov,
            model: model.isEmpty ? prov.defaultModel : model,
            modelID: model_id ?? "",
            effort: effort ?? "",
            hostPermissionMode: permission_mode,
            status: st,
            timeLabel: relTime.isEmpty ? "刚刚" : relTime,
            added: added,
            deleted: deleted,
            prNumber: (pr_number?.isEmpty == false) ? pr_number : nil,
            messages: (messages ?? []).map { $0.toDomain() },
            diffs: (diffs ?? []).map { $0.toDomain() },
            queuedMessages: queued_messages?.map { $0.toDomain() },
            canManageQueue: can_manage_queue,
            unread: unread
        )
    }
}

private struct ApprovalDTO: Decodable {
    let id: String
    let thread_id: String
    let repo_name: String
    let branch: String
    let worktree_relative_path: String
    let provider: String
    let tool_name: String
    let command: String
    let created_at: String?
    let decision: String?

    func toDomain() -> ApprovalGate {
        let dec: ApprovalDecision? = switch decision {
        case "approved": .approved
        case "always_allowed": .alwaysAllowed
        case "denied": .denied
        default: nil
        }
        let ts = RelativeTimeFormatter.format(isoString: created_at)
        return ApprovalGate(
            id: id,
            threadID: thread_id,
            repoName: repo_name,
            branch: branch,
            worktreeRelativePath: worktree_relative_path,
            provider: AgentProvider.from(apiID: provider),
            toolName: tool_name.isEmpty ? "PreToolUse" : tool_name,
            command: command,
            timestampText: ts.isEmpty ? "刚刚" : ts,
            decision: dec
        )
    }
}

private struct SnapshotDTO: Decodable {
    let host: HostInfoDTO
    let repos: [RepoDTO]?
    let agents: [AgentInfoDTO]?
    let threads: [ThreadDTO]?
    let approvals: [ApprovalDTO]?
    let event_seq: UInt64

    func toDomain(baseURL: String, latencyMs: Int) -> WorkspaceSnapshot {
        let displayAddr = host.tailscale_host.isEmpty ? baseURL : host.tailscale_host
        let profile = HostProfile(
            id: host.id,
            name: host.name,
            tailscaleHost: displayAddr,
            latencyMs: latencyMs,
            isOnline: host.online,
            sseConnected: true,
            version: host.version,
            latencyHistory: Array(repeating: Double(latencyMs), count: 10)
        )
        return WorkspaceSnapshot(
            host: profile,
            repos: (repos ?? []).map { $0.toDomain() },
            agents: (agents ?? []).map { $0.toDomain() },
            threads: (threads ?? []).map { $0.toDomain() },
            approvals: (approvals ?? []).map { $0.toDomain() }
        )
    }
}

private struct DevicesListDTO: Decodable {
    let devices: [PairedDeviceDTO]?
}

private struct PairedDeviceDTO: Decodable {
    let id: String
    let name: String
    let paired_at: String?
    let last_seen_at: String?

    func toDomain(currentDeviceID: String) -> PairedDeviceInfo {
        PairedDeviceInfo(
            id: id,
            name: name.isEmpty ? id : name,
            pairedAtText: RelativeTimeFormatter.format(isoString: paired_at),
            lastSeenText: RelativeTimeFormatter.format(isoString: last_seen_at),
            isCurrentDevice: id == currentDeviceID
        )
    }
}
