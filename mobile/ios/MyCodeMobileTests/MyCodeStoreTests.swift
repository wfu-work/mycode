import Foundation
import Testing
import UIKit
@testable import MyCodeMobile

/// Synthetic in-memory backend used exclusively in unit tests.
private struct SyntheticBackendClient: MyCodeBackendClient {
    var snapshot: WorkspaceSnapshot
    var rejectSend = false
    var failUpload = false

    init() {
        self.snapshot = Self.makeSnapshot()
    }

    func fetchSnapshot(refreshDiffs: Bool) async throws -> WorkspaceSnapshot {
        snapshot
    }

    func listDirectory(path: String) async throws -> HostDirListing {
        HostDirListing(
            currentPath: path.isEmpty ? "/synthetic/home" : path,
            parentPath: "/synthetic",
            isGitRepo: false,
            entries: [
                HostDirEntry(name: "demo-repo", path: "/synthetic/home/demo-repo", isGitRepo: true),
                HostDirEntry(name: "notes", path: "/synthetic/home/notes", isGitRepo: false)
            ]
        )
    }

    func registerRepo(path: String) async throws -> HostRepo {
        HostRepo(
            id: "repo-new",
            name: URL(fileURLWithPath: path).lastPathComponent,
            path: path,
            baseBranch: "main",
            branches: ["main"]
        )
    }

    func answerQuestion(threadID: String, questionID: String, answers: [AgentQuestionAnswer]?) async throws {}

    func resolveApproval(id: String, decision: ApprovalDecision) async throws {}

    func sendMessage(threadID: String, text: String, chips: [ComposerChip], mode: PermissionMode) async throws -> String {
        if failUpload { throw MyCodeRemoteError.httpError(503, "Synthetic failure") }
        if rejectSend { throw MyCodeRemoteError.httpError(409, "Question pending") }
        return "synthetic reply (\(mode.rawValue))"
    }

    func createThread(draft: NewTaskDraft) async throws -> AgentThread {
        let prompt = draft.prompt.trimmingCharacters(in: .whitespacesAndNewlines)
        return AgentThread(
            id: "th-new",
            title: prompt.isEmpty ? "新会话" : prompt,
            snippet: prompt.isEmpty ? "已就绪" : "starting",
            repoName: draft.repoName.isEmpty ? "快速对话" : draft.repoName,
            branch: draft.workspaceMode == .worktree ? "feat/new" : draft.baseBranch,
            baseBranch: draft.baseBranch,
            workspace: draft.workspaceMode.apiValue,
            provider: draft.provider,
            model: draft.provider.defaultModel,
            status: prompt.isEmpty ? .ready : .running,
            timeLabel: "刚刚",
            added: 0,
            deleted: 0,
            prNumber: nil,
            messages: prompt.isEmpty ? [] : [ChatTurn(role: .user, text: prompt)],
            diffs: []
        )
    }

    func updateThreadModel(threadID: String, modelID: String, modelLabel: String, effort: String) async throws -> AgentThread {
        var th = snapshot.threads.first(where: { $0.id == threadID }) ?? snapshot.threads[0]
        th.modelID = modelID
        th.model = modelLabel
        th.effort = effort
        return th
    }

    func deleteThread(threadID: String, removeWorktree: Bool, discardIgnored: Bool) async throws {}

    func fetchDevices() async throws -> [PairedDeviceInfo] {
        [
            PairedDeviceInfo(id: "dev-self", name: "Synthetic Phone", pairedAtText: "刚刚", lastSeenText: "刚刚", isCurrentDevice: true),
            PairedDeviceInfo(id: "dev-old", name: "Old Tablet", pairedAtText: "昨天", lastSeenText: "昨天", isCurrentDevice: false)
        ]
    }

    func revokeDevice(id: String) async throws {}

    func pairHost(qrPayload: String) async throws -> HostProfile {
        snapshot.host
    }

    static func makeSnapshot() -> WorkspaceSnapshot {
        let diff = DiffFile(
            id: "d1",
            name: "sample.go",
            path: "pkg/sample.go",
            changeKind: "M",
            added: 12,
            deleted: 3,
            hunkHeader: "@@ -1,3 +1,5 @@",
            lines: [
                DiffLine(kind: .addition, lineNumber: 1, text: "package sample")
            ]
        )
        return WorkspaceSnapshot(
            host: HostProfile(
                id: "host-test",
                name: "Test Host",
                tailscaleHost: "http://127.0.0.1:8420",
                latencyMs: 12,
                isOnline: true,
                sseConnected: true,
                version: "v0.5.0",
                latencyHistory: [12, 11, 12]
            ),
            repos: [
                HostRepo(id: "r1", name: "sample-repo", path: "/synthetic/sample-repo", baseBranch: "main", branches: ["main"])
            ],
            agents: [
                HostAgent(
                    id: "claude",
                    provider: .claude,
                    name: "Claude",
                    label: "Claude",
                    enabled: true,
                    installed: true,
                    defaultModel: "Claude Code",
                    models: [
                        HostModelOption(id: "", label: "Default (CLI)"),
                        HostModelOption(id: "claude-opus-4-6", label: "Claude Opus 4.6", defaultEffort: "high", efforts: ["low", "medium", "high", "max"])
                    ]
                ),
                HostAgent(id: "codex", provider: .codex, name: "Codex", label: "Codex", enabled: true, installed: true, defaultModel: "Codex"),
                HostAgent(id: "opencode", provider: .opencode, name: "OpenCode", label: "OpenCode", enabled: true, installed: false, defaultModel: "OpenCode"),
                HostAgent(id: "hermes", provider: .hermes, name: "Hermes", label: "Hermes", enabled: false, installed: false, defaultModel: "Hermes")
            ],
            threads: [
                AgentThread(
                    id: "t1",
                    title: "Fix concurrency bug",
                    snippet: "waiting approval",
                    repoName: "sample-repo",
                    branch: "fix/race",
                    baseBranch: "main",
                    provider: .claude,
                    model: "Claude Code",
                    status: .waiting,
                    timeLabel: "刚刚",
                    added: 12,
                    deleted: 3,
                    prNumber: nil,
                    messages: [
                        ChatTurn(id: "m1", role: .user, text: "Fix race"),
                        ChatTurn(id: "m2", role: .assistant, text: "Patch ready")
                    ],
                    diffs: [diff]
                ),
                AgentThread(
                    id: "t2",
                    title: "Add endpoint",
                    snippet: "running tests",
                    repoName: "sample-repo",
                    branch: "feat/api",
                    baseBranch: "main",
                    provider: .codex,
                    model: "Codex",
                    status: .running,
                    timeLabel: "2m 前",
                    added: 5,
                    deleted: 0,
                    prNumber: nil,
                    messages: [],
                    diffs: []
                ),
                AgentThread(
                    id: "t3",
                    title: "Refactor parser",
                    snippet: "done",
                    repoName: "sample-repo",
                    branch: "chore/parser",
                    baseBranch: "main",
                    provider: .opencode,
                    model: "OpenCode",
                    status: .ready,
                    timeLabel: "1h 前",
                    added: 0,
                    deleted: 0,
                    prNumber: nil,
                    messages: [],
                    diffs: []
                )
            ],
            approvals: [
                ApprovalGate(
                    id: "appr-1",
                    threadID: "t1",
                    repoName: "sample-repo",
                    branch: "fix/race",
                    worktreeRelativePath: ".worktree/fix-race",
                    provider: .claude,
                    toolName: "PreToolUse",
                    command: "git push origin fix/race",
                    timestampText: "刚刚",
                    decision: nil
                )
            ]
        )
    }
}

private struct PassBiometricAuth: MyCodeBiometricAuthenticator {
    func authenticate(reason: String) async -> Bool { true }
}

@MainActor
struct MyCodeStoreTests {
    @Test func replaceOnlyPreviousPairingOnSameHost() async throws {
        let backend = SyntheticBackendClient()
        let current = PairedHostCredentials(baseURL: "https://host.test", token: "new", deviceID: "dev-self", hostName: "test")
        var old = current
        old.deviceID = "dev-old"
        old.baseURL = "https://other.test"
        let unrelated = try await backend.devicesAfterPairing(current, previous: old)
        #expect(unrelated.count == 2)
        old.baseURL = current.baseURL
        let devices = try await backend.devicesAfterPairing(current, previous: old)
        #expect(devices.map(\.id) == ["dev-self"])
        let unchanged = try await backend.devicesAfterPairing(current, previous: current)
        #expect(unchanged.count == 2)
    }

    @Test func pairingIdentitySurvivesVendorChanges() {
        let original = MyCodeKeychainStore.pairingID(stored: nil, vendor: "vendor-a")
        #expect(original == "vendor-a")
        #expect(MyCodeKeychainStore.pairingID(stored: original, vendor: "vendor-b") == original)
        let fallback = MyCodeKeychainStore.pairingID(stored: nil, vendor: nil)
        #expect(!fallback.isEmpty)
        #expect(MyCodeKeychainStore.pairingID(stored: fallback, vendor: "vendor-a") == fallback)
    }

    private func makeLoadedStore() async -> MyCodeStore {
        let suite = UserDefaults(suiteName: "mycode.test.\(UUID().uuidString)")!
        let store = MyCodeStore(client: SyntheticBackendClient(), authenticator: PassBiometricAuth(), defaults: suite)
        await store.refreshSnapshot(silent: true)
        return store
    }

    @Test func unpairedStoreStartsCleanWithoutMockData() {
        let store = MyCodeStore()
        #expect(!store.isLiveMode)
        #expect(store.host == nil)
        #expect(store.threads.isEmpty)
        #expect(store.repos.isEmpty)
        #expect(store.approvals.isEmpty)
    }

    @Test func snapshotHydratesThreadsApprovalsReposAndEnabledAgents() async {
        let store = await makeLoadedStore()
        #expect(store.pendingApprovals.count == 1)
        #expect(store.runningThreadCount == 2)
        #expect(store.readyThreadCount == 1)
        #expect(store.repos.count == 1)
        #expect(store.enabledAgents.map(\.provider) == [.claude, .codex, .opencode])
    }

    @Test func approvingGateUnblocksThreadAndSupportsUndo() async {
        let store = await makeLoadedStore()
        let gateID = store.pendingApprovals[0].id

        store.resolveApproval(id: gateID, decision: .approved)
        #expect(store.pendingApprovals.isEmpty)
        #expect(store.thread(id: "t1")?.status == .running)

        store.undoApproval(id: gateID)
        #expect(store.pendingApprovals.count == 1)
        #expect(store.thread(id: "t1")?.status == .waiting)
    }

    @Test func denyingGatePausesThreadToReady() async {
        let store = await makeLoadedStore()
        let gateID = store.pendingApprovals[0].id

        store.resolveApproval(id: gateID, decision: .denied)
        #expect(store.pendingApprovals.isEmpty)
        #expect(store.thread(id: "t1")?.status == .ready)
    }

    @Test func inboxFilterNarrowsVisibleSections() async {
        let store = await makeLoadedStore()

        store.inboxFilter = .active
        #expect(store.filteredActiveThreads.count == 2)
        #expect(store.filteredReadyThreads.isEmpty)

        store.inboxFilter = .ready
        #expect(store.filteredActiveThreads.isEmpty)
        #expect(store.filteredReadyThreads.count == 1)
    }

    @Test func quoteFileInChatSwitchesTabAndAddsDeduplicatedChip() async {
        let store = await makeLoadedStore()
        let thread = store.thread(id: "t1")!
        let file = thread.diffs[0]
        store.detailTab = .diff

        store.quoteFileInChat(threadID: thread.id, file: file)
        store.quoteFileInChat(threadID: thread.id, file: file)

        #expect(store.detailTab == .chat)
        #expect(store.composerChips.count == 1)
        #expect(store.composerChips[0].label == file.path)
        #expect(store.composerChips[0].kind == .file)

        store.removeChip(id: store.composerChips[0].id)
        #expect(store.composerChips.isEmpty)
    }

    @Test func sendComposerMessageAppendsUserAndAssistantTurnsAndClearsDraft() async {
        let store = await makeLoadedStore()
        let beforeCount = store.thread(id: "t1")!.messages.count
        #expect(store.permissionMode == .host)
        store.addChip(label: "pkg/sample.go", kind: .file)
        store.composerText = "Add timeout option"

        await store.sendComposerMessage(threadID: "t1")

        let updated = store.thread(id: "t1")!
        #expect(updated.messages.count == beforeCount + 2)
        #expect(updated.messages[beforeCount].role == .user)
        #expect(updated.messages[beforeCount].attachedSummary == "@pkg/sample.go")
        #expect(updated.messages[beforeCount + 1].role == .assistant)
        #expect(updated.messages[beforeCount + 1].text == "synthetic reply (host)")
        #expect(store.composerText.isEmpty)
        #expect(store.composerChips.isEmpty)
    }

    @Test func asyncQuestionAllowsFollowUps() throws {
        let raw = #"{"id":"mock-async","async":true,"can_cancel":true,"items":[]}"#
        let question = try JSONDecoder().decode(AgentQuestionnaire.self, from: Data(raw.utf8))
        var thread = try #require(SyntheticBackendClient().snapshot.threads.first)
        thread.messages.append(ChatTurn(role: .assistant, text: "", isStreaming: true, questions: [question]))
        #expect(!thread.hasPendingQuestion)
    }

    @Test func liveQuestionKeepsComposerDraft() async throws {
        var backend = SyntheticBackendClient()
        let raw = #"{"id":"mock-q","can_cancel":true,"items":[{"prompt":"Which color?","multi_select":false,"has_other":false,"required":true}]}"#
        let questionnaire = try JSONDecoder().decode(AgentQuestionnaire.self, from: Data(raw.utf8))
        let index = try #require(backend.snapshot.threads.firstIndex { $0.id == "t1" })
        backend.snapshot.threads[index].messages.append(ChatTurn(role: .assistant, text: "", isStreaming: true, questions: [questionnaire]))
        let defaults = try #require(UserDefaults(suiteName: "mycode.test.\(UUID().uuidString)"))
        let store = MyCodeStore(client: backend, authenticator: PassBiometricAuth(), defaults: defaults)
        await store.refreshSnapshot(silent: true)
        store.composerText = "Keep this draft"
        await store.sendComposerMessage(threadID: "t1")
        #expect(store.composerText == "Keep this draft")
        #expect(store.thread(id: "t1")?.messages.last?.questions == [questionnaire])
    }

    @Test func questionConflictRestoresDraftAndRemovesUnsentTurn() async throws {
        var backend = SyntheticBackendClient()
        backend.rejectSend = true
        let defaults = try #require(UserDefaults(suiteName: "mycode.test.\(UUID().uuidString)"))
        let store = MyCodeStore(client: backend, authenticator: PassBiometricAuth(), defaults: defaults)
        await store.refreshSnapshot(silent: true)
        store.openThread(id: "t1")
        let thread = try #require(store.thread(id: "t1"))
        let file = try #require(thread.diffs.first)
        store.quoteFileInChat(threadID: thread.id, file: file)
        let chips = store.composerChips
        store.composerText = "  Keep this draft  "
        await store.sendComposerMessage(threadID: thread.id)

        #expect(store.composerText == "  Keep this draft  ")
        #expect(store.composerChips == chips)
        #expect(store.thread(id: thread.id)?.messages == thread.messages)
    }

    @Test func failedAttachmentOnlySendRestoresDraft() async throws {
        var backend = SyntheticBackendClient()
        backend.failUpload = true
        let defaults = try #require(UserDefaults(suiteName: "mycode.test.\(UUID().uuidString)"))
        let store = MyCodeStore(client: backend, authenticator: PassBiometricAuth(), defaults: defaults)
        await store.refreshSnapshot(silent: true)
        store.openThread(id: "t1")
        store.addAttachment(threadID: "t1", name: "trace.log", data: Data([1]), isImage: false)
        let original = store.thread(id: "t1")?.messages
        await store.sendComposerMessage(threadID: "t1")
        #expect(store.composerChips(for: "t1").first?.attachmentData == Data([1]))
        #expect(store.thread(id: "t1")?.messages == original)
        #expect(store.toast != nil)
    }

    @Test func createNewTaskWithDirectoryAndQuickMode() async {
        let store = await makeLoadedStore()
        let initialCount = store.threads.count

        await store.createNewTask(NewTaskDraft(
            repoName: "demo-repo",
            repoPath: "/synthetic/home/demo-repo",
            workspaceMode: .worktree,
            baseBranch: "main",
            provider: .hermes,
            prompt: "Add health endpoint"
        ))

        #expect(store.threads.count == initialCount + 1)
        #expect(store.threads[0].status == .running)
        #expect(store.threads[0].provider == .hermes)
        #expect(store.navigationPath == [store.threads[0].id])
    }

    @Test func listDirectoryAndDisconnectHostWorkCleanly() async throws {
        let store = await makeLoadedStore()
        let listing = try await store.listDirectory(path: "/synthetic/home")
        #expect(listing.entries.count == 2)
        #expect(listing.entries[0].isGitRepo)

        store.disconnectHost()
        #expect(!store.isLiveMode)
        #expect(store.host == nil)
        #expect(store.threads.isEmpty)
        #expect(store.repos.isEmpty)
    }

    @Test func deepLinksAndProviderMapping() async {
        let store = await makeLoadedStore()

        store.handleDeepLink(URL(string: "mycode://thread/t1?tab=diff")!)
        #expect(store.navigationPath == ["t1"])
        #expect(store.detailTab == .diff)

        store.handleDeepLink(URL(string: "mycode://tab/host")!)
        #expect(store.navigationPath.isEmpty)
        #expect(store.activeTab == .host)

        #expect(AgentProvider.from(apiID: "claude") == .claude)
        #expect(AgentProvider.from(apiID: "codex") == .codex)
        #expect(AgentProvider.from(apiID: "agy") == .antigravity)
        #expect(AgentProvider.from(apiID: "opencode") == .opencode)
        #expect(AgentProvider.from(apiID: "hermes") == .hermes)
        #expect(AgentProvider.from(apiID: "mimocode").id == "mimocode")
        #expect(AgentProvider.from(apiID: "omp").id == "ohmypi")
        #expect(AgentProvider.from(apiID: "ohmypi").id == "ohmypi")
        #expect(AgentProvider.from(apiID: "cursor-agent").id == "cursor")
        #expect(AgentProvider.from(apiID: "GitHub Copilot CLI").id == "copilot")
        #expect(AgentProvider.from(apiID: "Qwen Code").id == "qwen")
        #expect(AgentProvider.from(apiID: "kiro-cli").id == "kiro")
        #expect(AgentProvider.from(apiID: "Cline").id == "cline")
        #expect(AgentProvider.from(apiID: "codebuddy").id == "codebuddy")
    }

    @Test func liveClientNormalizesLANAddressesAndParsesPairingURI() {
        #expect(LiveMyCodeServeClient.normalizeBaseURL("192.168.1.25:8420/")?.absoluteString == "http://192.168.1.25:8420")
        #expect(LiveMyCodeServeClient.normalizeBaseURL("https://mac.local:8420")?.absoluteString == "https://mac.local:8420")
        #expect(LiveMyCodeServeClient.normalizeBaseURL("") == nil)

        let parsed = LiveMyCodeServeClient.parsePairingURI("mycode://pair?host=http%3A%2F%2F192.168.1.25%3A8420&code=AB12CD34")
        #expect(parsed?.baseURL == "http://192.168.1.25:8420")
        #expect(parsed?.code == "AB12CD34")
        #expect(LiveMyCodeServeClient.parsePairingURI("https://example.com") == nil)
    }

    @Test func liveClientDecodesSnapshotWithBranchlessWorkspace() async throws {
        let config = URLSessionConfiguration.ephemeral
        config.protocolClasses = [SnapshotFixtureProtocol.self]
        let session = URLSession(configuration: config)
        defer { session.invalidateAndCancel() }
        let client = try LiveMyCodeServeClient(
            credentials: PairedHostCredentials(baseURL: "https://mock-host.invalid", token: "mock-token", deviceID: "mock-device", hostName: "Mock host"),
            session: session
        )

        let snapshot = try await client.fetchSnapshot()
        #expect(snapshot.host.isOnline)
        #expect(snapshot.repos.map(\.id) == ["notes", "drafts", "project"])
        #expect(snapshot.repos.map(\.baseBranch) == ["main", "main", "develop"])
    }

    @Test func sseByteParserEmitsFramesAcrossBlankLineDelimiters() {
        let stream =
            ": ping\n\n" +
            "id: 7\nevent: message.delta\ndata: {\"thread_id\":\"t1\"}\n\n" +
            "id: 8\r\nevent: thread.finished\r\ndata: {\"thread_id\":\"t1\",\"text\":\"完成\"}\r\n\r\n"

        var parser = MyCodeSSEParser()
        var frames: [MyCodeSSEFrame] = []
        for b in stream.utf8 {
            if let f = parser.feed(b) {
                frames.append(f)
            }
        }

        #expect(frames.count == 2)
        #expect(frames[0].seq == 7)
        #expect(frames[0].event == "message.delta")
        #expect(String(data: frames[0].data, encoding: .utf8) == "{\"thread_id\":\"t1\"}")
        #expect(frames[1].seq == 8)
        #expect(frames[1].event == "thread.finished")
        #expect(String(data: frames[1].data, encoding: .utf8) == "{\"thread_id\":\"t1\",\"text\":\"完成\"}")
    }

    @Test func connectionStateUnifiesOnlineAndSSEStatus() async {
        let unpaired = MyCodeStore()
        #expect(unpaired.connectionState == .disconnected)

        let store = await makeLoadedStore()
        #expect(store.connectionState == .live)

        store.host?.sseConnected = false
        #expect(store.connectionState == .reconnecting)

        store.host?.isOnline = false
        #expect(store.connectionState == .offline)

        store.host?.isOnline = true
        store.host?.sseConnected = true
        #expect(store.connectionState == .live)
    }

    @Test func switchModelCreateEmptyThreadAndDeleteThread() async {
        let store = await makeLoadedStore()
        #expect(store.models(for: .claude).count == 2)

        await store.updateThreadModel(threadID: "t1", modelID: "claude-opus-4-6", modelLabel: "Claude Opus 4.6", effort: "max")
        #expect(store.thread(id: "t1")?.modelID == "claude-opus-4-6")
        #expect(store.thread(id: "t1")?.model == "Claude Opus 4.6")
        #expect(store.thread(id: "t1")?.effort == "max")

        // Creating a task with empty prompt creates a ready blank session.
        await store.createNewTask(NewTaskDraft(repoName: "sample-repo", repoPath: "/synthetic/sample-repo", workspaceMode: .worktree, provider: .claude, prompt: ""))
        #expect(store.threads[0].status == .ready)
        #expect(store.threads[0].messages.isEmpty)

        // Deleting a thread removes it and clears navigationPath if open.
        let newID = store.threads[0].id
        #expect(store.navigationPath == [newID])
        await store.deleteThread(threadID: newID, removeWorktree: false)
        #expect(store.thread(id: newID) == nil)
        #expect(store.navigationPath.isEmpty)
    }

    @Test func l10nCatalogsHaveFullParityAcrossAllEightLocales() {
        let base = MyCodeL10n.loadCatalog(for: .en)
        #expect(!base.isEmpty)

        for lang in AppLanguage.bundledLocales {
            let catalog = MyCodeL10n.loadCatalog(for: lang)
            #expect(Set(catalog.keys) == Set(base.keys), "key mismatch for \(lang.rawValue)")
        }

        #expect(MyCodeL10n.resolveLocale(override: .system, preferredLanguages: ["zh-Hans-CN"]) == .zhHans)
        #expect(MyCodeL10n.resolveLocale(override: .system, preferredLanguages: ["zh-TW"]) == .zhHant)
        #expect(MyCodeL10n.resolveLocale(override: .system, preferredLanguages: ["ja-JP"]) == .ja)
        #expect(MyCodeL10n.resolveLocale(override: .system, preferredLanguages: ["ko-KR"]) == .ko)
        #expect(MyCodeL10n.resolveLocale(override: .system, preferredLanguages: ["pt-BR"]) == .en)
        #expect(MyCodeL10n(language: .en).t("tab.inbox") == "Inbox")
        #expect(MyCodeL10n(language: .zhHans).t("tab.inbox") == "收件箱")
        #expect(MyCodeL10n(language: .ja).t("tab.inbox") == "受信トレイ")
    }

    @Test func newTaskRestoresSelectionsAndFallsBackWhenUnavailable() throws {
        let suiteName = "mycode.test.\(UUID().uuidString)"
        let defaults = try #require(UserDefaults(suiteName: suiteName))
        defer { defaults.removePersistentDomain(forName: suiteName) }

        let first = HostRepo(id: "r1", name: "first", path: "/synthetic/first", baseBranch: "main", branches: [])
        let recent = HostRepo(id: "r2", name: "recent", path: "/synthetic/recent", baseBranch: "develop", branches: [])
        let original = MyCodeStore(defaults: defaults)
        original.rememberTaskRepo(recent.path)
        original.rememberTaskAgent(.codex)
        let readOnly = PermissionMode(nativeID: "read-only", label: "Read only")
        original.rememberPermission(readOnly, for: .codex)

        let reopened = MyCodeStore(defaults: defaults)
        reopened.repos = [first, recent]
        reopened.agents = [HostAgent(id: "codex", provider: .codex, name: "Codex", label: "Codex", enabled: true, installed: true, defaultModel: "", permissions: [readOnly])]
        let draft = reopened.newTaskDraft()
        #expect(draft.repoPath == recent.path)
        #expect(draft.repoName == recent.name)
        #expect(draft.baseBranch == "develop")
        #expect(draft.provider == .codex)
        #expect(draft.permissionMode == readOnly)

        reopened.repos = [first]
        reopened.agents = [
            HostAgent(id: "claude", provider: .claude, name: "Claude", label: "Claude", enabled: true, installed: true, defaultModel: ""),
            HostAgent(id: "codex", provider: .codex, name: "Codex", label: "Codex", enabled: false, installed: true, defaultModel: "")
        ]
        let fallback = reopened.newTaskDraft()
        #expect(fallback.repoPath == first.path)
        #expect(fallback.provider == .claude)
        #expect(fallback.permissionMode == .host)
    }

    @Test func settingsPersistAcrossStoreInstances() {
        let suiteName = "mycode.tests.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suiteName)!
        defer { defaults.removePersistentDomain(forName: suiteName) }

        let store1 = MyCodeStore(defaults: defaults)
        store1.themeMode = .dark
        store1.language = .ja
        store1.notifyApprovals = false
        store1.enableLiveActivities = false
        store1.requireFaceIDForApprovals = false
        store1.permissionMode = .autoEdit

        let store2 = MyCodeStore(defaults: defaults)
        #expect(store2.themeMode == .dark)
        #expect(store2.language == .ja)
        #expect(store2.notifyApprovals == false)
        #expect(store2.enableLiveActivities == false)
        #expect(store2.requireFaceIDForApprovals == false)
        #expect(store2.permissionMode == .autoEdit)
    }

    @Test func biometricGateProtectsApprovals() async {
        struct StubAuth: MyCodeBiometricAuthenticator {
            let allow: Bool
            func authenticate(reason: String) async -> Bool { allow }
        }

        let suiteName = "mycode.tests.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suiteName)!
        defer { defaults.removePersistentDomain(forName: suiteName) }

        // 1. Cancelled Face ID blocks approval allow and PR creation, but still allows safe deny.
        let blocked = MyCodeStore(client: SyntheticBackendClient(), authenticator: StubAuth(allow: false), defaults: defaults)
        await blocked.refreshSnapshot(silent: true)
        blocked.requireFaceIDForApprovals = true

        let gateID = blocked.pendingApprovals[0].id
        await blocked.resolveApprovalWithAuth(id: gateID, decision: .approved)
        #expect(blocked.approvals.first(where: { $0.id == gateID })?.decision == nil)

        await blocked.resolveApprovalWithAuth(id: gateID, decision: .denied)
        #expect(blocked.approvals.first(where: { $0.id == gateID })?.decision == .denied)

        // 2. Passing Face ID permits approval and PR creation.
        let allowed = MyCodeStore(client: SyntheticBackendClient(), authenticator: StubAuth(allow: true), defaults: defaults)
        await allowed.refreshSnapshot(silent: true)
        allowed.requireFaceIDForApprovals = true

        await allowed.resolveApprovalWithAuth(id: gateID, decision: .approved)
        #expect(allowed.approvals.first(where: { $0.id == gateID })?.decision == .approved)
    }

    @Test func cancelRunningThreadAndManagePairedDevices() async {
        let store = await makeLoadedStore()

        // Cancel running thread t2 -> transitions cleanly to ready.
        #expect(store.thread(id: "t2")?.status == .running)
        await store.cancelThread(threadID: "t2")
        #expect(store.thread(id: "t2")?.status == .ready)

        // Fetch and revoke a non-current paired device.
        await store.refreshDevices()
        #expect(store.pairedDevices.count == 2)
        await store.revokeDevice(id: "dev-old")
        #expect(store.pairedDevices.count == 1)
        #expect(store.pairedDevices[0].id == "dev-self")
    }

    @Test func markdownParserHandlesBlocksTablesTasksAndStreamingFences() {
        let sample = """
        ## Summary

        Here is a paragraph with `inline.go` and **bold** text.

        - [x] Fix scroll freeze
        - [ ] Polish markdown
          - Nested detail

        1. First step
        2. Second step

        > Quoted note
        > second line

        | File | Status | Lines |
        | :--- | :---: | ---: |
        | `app.go` | Ready | +12 |

        ---

        ```swift
        let url = "http://localhost:8420" // comment
        func greet() -> Int { return 42 }
        ```

        ```go
        func streamingUnclosed() {
        """

        let blocks = MyCodeMarkdownParser.parse(sample)
        #expect(blocks.count == 9)

        #expect(blocks[0] == .heading(level: 2, text: "Summary"))
        #expect(blocks[1] == .paragraph("Here is a paragraph with `inline.go` and **bold** text."))
        #expect(blocks[2] == .unorderedList([
            .init(indent: 0, checked: true, text: "Fix scroll freeze"),
            .init(indent: 0, checked: false, text: "Polish markdown"),
            .init(indent: 1, checked: nil, text: "Nested detail")
        ]))
        #expect(blocks[3] == .orderedList([
            .init(indent: 0, number: "1", text: "First step"),
            .init(indent: 0, number: "2", text: "Second step")
        ]))
        #expect(blocks[4] == .blockquote(["Quoted note", "second line"]))
        #expect(blocks[5] == .table(
            headers: ["File", "Status", "Lines"],
            alignments: [.leading, .center, .trailing],
            rows: [["`app.go`", "Ready", "+12"]]
        ))
        #expect(blocks[6] == .thematicBreak)
        #expect(blocks[7] == .codeBlock(
            language: "swift",
            code: "let url = \"http://localhost:8420\" // comment\nfunc greet() -> Int { return 42 }",
            isClosed: true
        ))
        #expect(blocks[8] == .codeBlock(
            language: "go",
            code: "func streamingUnclosed() {",
            isClosed: false
        ))
    }
}

@Test func remoteQuestionDecodingAndRequiredAnswers() throws {
    let json = """
    {"id":"mock-q","can_cancel":true,"before_text":"","after_text":"Thanks.","items":[{"prompt":"Which color?","multi_select":false,"has_other":false,"required":true,"is_secret":true,"options":null}]}
    """
    let question = try JSONDecoder().decode(AgentQuestionnaire.self, from: Data(json.utf8))
    #expect(question.items.first?.options == nil)
    #expect(question.items.first?.is_secret == true)
    #expect(question.after_text == "Thanks.")
    #expect(ChatTurn(role: .assistant, text: "Full transcript", questions: [question]).assistantProse.isEmpty)
    #expect(!question.canSubmit([AgentQuestionAnswer()]))
    #expect(question.canSubmit([AgentQuestionAnswer(other: "Blue")]))
}

private final class SnapshotFixtureProtocol: URLProtocol, @unchecked Sendable {
    override class func canInit(with request: URLRequest) -> Bool {
        request.url?.host == "mock-host.invalid" && request.url?.path == "/api/v1/snapshot"
    }

    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }

    override func startLoading() {
        guard let url = request.url, let client,
              let response = HTTPURLResponse(url: url, statusCode: 200, httpVersion: nil, headerFields: nil) else { return }
        let body = """
        {
          "host":{"id":"mock-host","name":"Mock host","tailscale_host":"","version":"v0.20.0","online":true},
          "repos":[
            {"id":"notes","name":"Notes","path":"/synthetic/notes","non_git":true},
            {"id":"drafts","name":"Drafts","path":"/synthetic/drafts","non_git":true,"base_branch":""},
            {"id":"project","name":"Project","path":"/synthetic/project","base_branch":"develop","branches":["develop"]}
          ],
          "event_seq":0
        }
        """
        client.urlProtocol(self, didReceive: response, cacheStoragePolicy: .notAllowed)
        client.urlProtocol(self, didLoad: Data(body.utf8))
        client.urlProtocolDidFinishLoading(self)
    }

    override func stopLoading() {}
}

private final class QueueFixtureProtocol: URLProtocol, @unchecked Sendable {
    override class func canInit(with request: URLRequest) -> Bool {
        request.url?.host == "mock-host.invalid"
    }

    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }

    override func startLoading() {
        guard let url = request.url, let client else { return }
        let queue: String
        switch url.lastPathComponent {
        case "active":
            queue = #", "queued_messages":[{"id":"q1","role":"user","text":"First follow-up"},{"id":"q2","role":"user","text":"Second follow-up"}]"#
        case "drained":
            queue = #", "queued_messages":[]"#
        default:
            queue = ""
        }
        let body = """
        {"id":"sample","repo_name":"","title":"Sample","snippet":"","branch":"","base_branch":"main","provider":"codex","model":"","status":"running","added":0,"deleted":0,"messages":[{"id":"active","role":"assistant","text":"","is_streaming":true}]\(queue)}
        """
        guard let response = HTTPURLResponse(url: url, statusCode: 200, httpVersion: nil, headerFields: nil) else { return }
        client.urlProtocol(self, didReceive: response, cacheStoragePolicy: .notAllowed)
        client.urlProtocol(self, didLoad: Data(body.utf8))
        client.urlProtocolDidFinishLoading(self)
    }

    override func stopLoading() {}
}

@Test func remoteThreadDecodesQueueSeparatelyFromTranscript() async throws {
    let config = URLSessionConfiguration.ephemeral
    config.protocolClasses = [QueueFixtureProtocol.self]
    let session = URLSession(configuration: config)
    defer { session.invalidateAndCancel() }
    let client = try LiveMyCodeServeClient(
        credentials: PairedHostCredentials(baseURL: "https://mock-host.invalid", token: "mock-token", deviceID: "mock-device", hostName: "Mock host"),
        session: session
    )
    let active = try await client.fetchThread(id: "active")
    #expect(active.messages.map(\.id) == ["active"])
    #expect(active.queuedMessages?.map(\.id) == ["q1", "q2"])
    let drained = try await client.fetchThread(id: "drained")
    #expect(drained.queuedMessages?.isEmpty == true)
    let legacy = try await client.fetchThread(id: "legacy")
    #expect(legacy.queuedMessages == nil)
}

@Test func qrScanResumesAfterPairingAttempt() {
    var scan = QRScanGate()
    let first = "mycode://pair?code=TEST0001"
    let second = "mycode://pair?code=TEST0002"
    let initial = scan.begin(first, at: 0)
    #expect(initial)
    let whilePairing = !scan.begin(second, at: 0.1)
    #expect(whilePairing)
    scan.finish()
    let stillVisible = !scan.begin(first, at: 0.2)
    #expect(stillVisible)
    let differentCode = scan.begin(second, at: 0.3)
    #expect(differentCode)
    scan.finish()
    let sameCodeHeld = !scan.begin(second, at: 0.9)
    #expect(sameCodeHeld)
    let sameCodeReturned = scan.begin(second, at: 2)
    #expect(sameCodeReturned)
}

private final class SyntheticLiveActivityDriver: MyCodeLiveActivityDriver, @unchecked Sendable {
    private let lock = NSLock()
    var enabled = true
    var activities: [LiveActivitySnapshot] = []
    var requested: [(id: String, attributes: MyCodeLiveActivityAttributes, state: MyCodeLiveActivityAttributes.ContentState)] = []
    var updated: [(id: String, state: MyCodeLiveActivityAttributes.ContentState)] = []
    var endAllCount = 0
    private var nextSeq = 1

    func areActivitiesEnabled() -> Bool {
        lock.withLock { enabled }
    }

    func currentActivities() -> [LiveActivitySnapshot] {
        lock.withLock { activities }
    }

    func request(attributes: MyCodeLiveActivityAttributes, state: MyCodeLiveActivityAttributes.ContentState) throws -> String {
        lock.withLock {
            let id = "act-\(nextSeq)"
            nextSeq += 1
            activities.append(LiveActivitySnapshot(id: id, attributes: attributes, isAlive: true))
            requested.append((id: id, attributes: attributes, state: state))
            return id
        }
    }

    func update(id: String, state: MyCodeLiveActivityAttributes.ContentState) async {
        lock.withLock {
            updated.append((id: id, state: state))
        }
    }

    func endAll() async {
        lock.withLock {
            endAllCount += 1
            activities.removeAll()
        }
    }

    func simulateSystemDismiss(id: String) {
        lock.withLock {
            if let idx = activities.firstIndex(where: { $0.id == id }) {
                let old = activities[idx]
                activities[idx] = LiveActivitySnapshot(id: old.id, attributes: old.attributes, isAlive: false)
            }
        }
    }

    func simulateSystemRemoveAll() {
        lock.withLock {
            activities.removeAll()
        }
    }
}

@MainActor
private final class SyntheticBackgroundTaskManager: MyCodeBackgroundTaskManaging {
    var begunNames: [String] = []
    var endedIDs: [UIBackgroundTaskIdentifier] = []
    private var nextRaw = 100
    private var handlers: [UIBackgroundTaskIdentifier: @MainActor () -> Void] = [:]

    func begin(name: String, expirationHandler: @escaping @MainActor () -> Void) -> UIBackgroundTaskIdentifier {
        let id = UIBackgroundTaskIdentifier(rawValue: nextRaw)
        nextRaw += 1
        begunNames.append(name)
        handlers[id] = expirationHandler
        return id
    }

    func end(_ identifier: UIBackgroundTaskIdentifier) {
        endedIDs.append(identifier)
        handlers.removeValue(forKey: identifier)
    }

    func triggerExpiration(for identifier: UIBackgroundTaskIdentifier) {
        handlers[identifier]?()
    }
}

@MainActor
struct MyCodeLiveActivityAndBackgroundTests {
    private func makeHost(name: String = "Test Host", tailscaleHost: String = "http://127.0.0.1:8420") -> HostProfile {
        HostProfile(
            id: "host-test",
            name: name,
            tailscaleHost: tailscaleHost,
            latencyMs: 12,
            isOnline: true,
            sseConnected: true,
            version: "v0.20.0",
            latencyHistory: [12]
        )
    }

    @Test func contentStateDecodesWithoutActiveThreadIDAndBuildsDeepLink() throws {
        let legacyJSON = """
        {"runningCount":1,"pendingApprovalCount":0,"headline":"Working","activeRepo":"mycode","activeBranch":"main","activeProvider":"Claude","latencyMs":15,"progress":0.45}
        """
        let decoded = try JSONDecoder().decode(MyCodeLiveActivityAttributes.ContentState.self, from: Data(legacyJSON.utf8))
        #expect(decoded.activeThreadID == nil)
        #expect(decoded.deepLinkURL == URL(string: "mycode://tab/inbox"))

        let withThread = MyCodeLiveActivityAttributes.ContentState(
            runningCount: 1,
            pendingApprovalCount: 0,
            headline: "Working",
            activeRepo: "mycode",
            activeBranch: "main",
            activeProvider: "Claude",
            latencyMs: 15,
            progress: 0.45,
            activeThreadID: "t2"
        )
        #expect(withThread.deepLinkURL == URL(string: "mycode://thread/t2"))
    }

    @Test func liveActivityManagerRecreatesAfterDismissalDeduplicatesAndHandlesHostChange() async {
        let driver = SyntheticLiveActivityDriver()
        let manager = MyCodeLiveActivityManager(driver: driver)
        let hostA = makeHost(name: "Host A", tailscaleHost: "http://10.0.0.1:8420")

        manager.sync(
            enabled: true,
            host: hostA,
            runningCount: 1,
            pendingApprovalCount: 0,
            headline: "Running tests",
            activeRepo: "sample-repo",
            activeBranch: "feat/api",
            activeProvider: "Codex",
            activeThreadID: "t2"
        )
        await manager.waitForPendingOperations()
        #expect(driver.requested.count == 1)
        #expect(driver.requested[0].id == "act-1")
        #expect(driver.requested[0].state.activeThreadID == "t2")
        #expect(driver.updated.isEmpty)

        // Identical state while activity is alive should skip redundant update.
        manager.sync(
            enabled: true,
            host: hostA,
            runningCount: 1,
            pendingApprovalCount: 0,
            headline: "Running tests",
            activeRepo: "sample-repo",
            activeBranch: "feat/api",
            activeProvider: "Codex",
            activeThreadID: "t2"
        )
        await manager.waitForPendingOperations()
        #expect(driver.requested.count == 1)
        #expect(driver.updated.isEmpty)

        // Changed state updates the active activity in place.
        manager.sync(
            enabled: true,
            host: hostA,
            runningCount: 1,
            pendingApprovalCount: 0,
            headline: "Writing patch",
            activeRepo: "sample-repo",
            activeBranch: "feat/api",
            activeProvider: "Codex",
            activeThreadID: "t2"
        )
        await manager.waitForPendingOperations()
        #expect(driver.updated.count == 1)
        #expect(driver.updated[0].id == "act-1")
        #expect(driver.updated[0].state.headline == "Writing patch")

        // If user dismisses the Live Activity on Lock Screen, next sync must recreate it.
        driver.simulateSystemDismiss(id: "act-1")
        manager.sync(
            enabled: true,
            host: hostA,
            runningCount: 1,
            pendingApprovalCount: 0,
            headline: "Writing patch",
            activeRepo: "sample-repo",
            activeBranch: "feat/api",
            activeProvider: "Codex",
            activeThreadID: "t2"
        )
        await manager.waitForPendingOperations()
        #expect(driver.requested.count == 2)
        #expect(driver.requested[1].id == "act-2")

        // Changing host attributes ends previous activity and creates a new one.
        let hostB = makeHost(name: "Host B", tailscaleHost: "http://10.0.0.2:8420")
        manager.sync(
            enabled: true,
            host: hostB,
            runningCount: 1,
            pendingApprovalCount: 0,
            headline: "Writing patch",
            activeRepo: "sample-repo",
            activeBranch: "feat/api",
            activeProvider: "Codex",
            activeThreadID: "t2"
        )
        await manager.waitForPendingOperations()
        #expect(driver.endAllCount >= 1)
        #expect(driver.requested.count == 3)
        #expect(driver.requested[2].attributes.hostName == "Host B")

        // Going idle ends all activities cleanly.
        manager.sync(
            enabled: true,
            host: hostB,
            runningCount: 0,
            pendingApprovalCount: 0,
            headline: "Idle",
            activeRepo: "sample-repo",
            activeBranch: "main",
            activeProvider: "Codex",
            activeThreadID: nil
        )
        await manager.waitForPendingOperations()
        #expect(driver.activities.isEmpty)
    }

    @Test func storeBackgroundGraceWindowStartsOnActiveWorkAndEndsPromptly() async throws {
        let suiteName = "mycode.test.\(UUID().uuidString)"
        let defaults = try #require(UserDefaults(suiteName: suiteName))
        defer { defaults.removePersistentDomain(forName: suiteName) }

        let driver = SyntheticLiveActivityDriver()
        let bgTasks = SyntheticBackgroundTaskManager()
        let store = MyCodeStore(
            client: SyntheticBackendClient(),
            liveActivities: MyCodeLiveActivityManager(driver: driver),
            authenticator: PassBiometricAuth(),
            defaults: defaults,
            backgroundTasks: bgTasks
        )
        await store.refreshSnapshot(silent: true)
        await store.liveActivities.waitForPendingOperations()

        // Pending approval on t1 drives activeThreadID to t1.
        #expect(driver.requested.last?.state.activeThreadID == "t1")

        // Entering background with active tasks starts one background grace task.
        store.handleSceneDidEnterBackground()
        #expect(bgTasks.begunNames.count == 1)
        #expect(bgTasks.endedIDs.isEmpty)

        // Returning to foreground immediately ends the background grace task.
        await store.handleSceneBecameActive()
        #expect(bgTasks.endedIDs.count == 1)

        // Entering background again and letting expiration handler fire ends it once.
        store.handleSceneDidEnterBackground()
        #expect(bgTasks.begunNames.count == 2)
        bgTasks.triggerExpiration(for: UIBackgroundTaskIdentifier(rawValue: 101))
        #expect(bgTasks.endedIDs.count == 2)

        // Entering background and finishing all active tasks proactively ends the background task.
        store.handleSceneDidEnterBackground()
        #expect(bgTasks.begunNames.count == 3)
        store.resolveApproval(id: "appr-1", decision: .denied)
        await store.liveActivities.waitForPendingOperations()
        // t2 is still running, so activeThreadID switches to t2 and background task stays active.
        #expect(driver.updated.last?.state.activeThreadID == "t2")
        #expect(bgTasks.endedIDs.count == 2)

        await store.cancelThread(threadID: "t2")
        await store.liveActivities.waitForPendingOperations()
        // All work finished -> background task ended proactively and Live Activity ended.
        #expect(bgTasks.endedIDs.count == 3)
        #expect(driver.activities.isEmpty)

        // Entering background when idle does not start a background task.
        store.handleSceneDidEnterBackground()
        #expect(bgTasks.begunNames.count == 3)
    }

    @Test func foregroundDetailUpdateRefreshesLiveActivitySnippet() async throws {
        let suiteName = "mycode.test.\(UUID().uuidString)"
        let defaults = try #require(UserDefaults(suiteName: suiteName))
        defer { defaults.removePersistentDomain(forName: suiteName) }

        let driver = SyntheticLiveActivityDriver()
        let store = MyCodeStore(
            client: SyntheticBackendClient(),
            liveActivities: MyCodeLiveActivityManager(driver: driver),
            authenticator: PassBiometricAuth(),
            defaults: defaults
        )
        await store.refreshSnapshot(silent: true)
        await store.liveActivities.waitForPendingOperations()

        // Deny approval on t1 so t2 is the focus thread, then send a message on t2 (updates snippet immediately).
        store.resolveApproval(id: "appr-1", decision: .denied)
        await store.liveActivities.waitForPendingOperations()

        store.composerText = "Run integration tests"
        await store.sendComposerMessage(threadID: "t2")
        await store.liveActivities.waitForPendingOperations()

        let lastHeadline = driver.updated.last?.state.headline ?? ""
        #expect(lastHeadline.contains("synthetic reply"))
        #expect(driver.updated.last?.state.activeThreadID == "t2")

        // Streaming detail updates via applyThreadDetail also refresh the Live Activity directly.
        let t2Index = try #require(store.threads.firstIndex(where: { $0.id == "t2" }))
        var streamed = store.threads[t2Index]
        streamed.snippet = "Streaming step 3/5..."
        await store.applyThreadDetail(streamed, at: t2Index)
        await store.liveActivities.waitForPendingOperations()

        #expect(driver.updated.last?.state.headline.contains("Streaming step 3/5...") == true)
        #expect(driver.updated.last?.state.activeThreadID == "t2")
    }
}
