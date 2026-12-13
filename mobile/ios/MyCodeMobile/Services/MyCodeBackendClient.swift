import Foundation

/// Snapshot payload returned by `GET /api/v1/snapshot` on `mycode serve`.
public struct WorkspaceSnapshot: Sendable {
    public var host: HostProfile
    public var repos: [HostRepo]
    public var agents: [HostAgent]
    public var threads: [AgentThread]
    public var approvals: [ApprovalGate]

    public init(
        host: HostProfile,
        repos: [HostRepo],
        agents: [HostAgent],
        threads: [AgentThread],
        approvals: [ApprovalGate]
    ) {
        self.host = host
        self.repos = repos
        self.agents = agents
        self.threads = threads
        self.approvals = approvals
    }
}

/// Transport abstraction between MyCode Mobile and `mycode serve`.
public protocol MyCodeBackendClient: Sendable {
    func fetchSnapshot(refreshDiffs: Bool) async throws -> WorkspaceSnapshot
    func listDirectory(path: String) async throws -> HostDirListing
    func registerRepo(path: String) async throws -> HostRepo
    func answerQuestion(threadID: String, questionID: String, answers: [AgentQuestionAnswer]?) async throws
    func resolveApproval(id: String, decision: ApprovalDecision) async throws
    func sendMessage(threadID: String, text: String, chips: [ComposerChip], mode: PermissionMode) async throws -> String
    func cancelThread(threadID: String) async throws
    func createThread(draft: NewTaskDraft) async throws -> AgentThread
    func updateThreadModel(threadID: String, modelID: String, modelLabel: String, effort: String) async throws -> AgentThread
    func deleteThread(threadID: String, removeWorktree: Bool, discardIgnored: Bool) async throws
    func fetchDevices() async throws -> [PairedDeviceInfo]
    func revokeDevice(id: String) async throws
    func pairHost(qrPayload: String) async throws -> HostProfile
}

public extension MyCodeBackendClient {
    func cancelThread(threadID: String) async throws {}
    func fetchDevices() async throws -> [PairedDeviceInfo] { [] }
    func revokeDevice(id: String) async throws {}
}

extension MyCodeBackendClient {
    func devicesAfterPairing(_ current: PairedHostCredentials, previous: PairedHostCredentials?) async throws -> [PairedDeviceInfo] {
        let devices = try await fetchDevices()
        // Older pairings may have no client ID. Only retire the exact local credential on this host.
        guard let previous, previous.baseURL == current.baseURL,
              previous.deviceID != current.deviceID,
              devices.contains(where: { $0.id == previous.deviceID && !$0.isCurrentDevice }) else {
            return devices
        }
        do {
            try await revokeDevice(id: previous.deviceID)
            return devices.filter { $0.id != previous.deviceID }
        } catch {
            return devices
        }
    }
}
