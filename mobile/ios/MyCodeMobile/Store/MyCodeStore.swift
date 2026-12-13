import Foundation
import SwiftUI
import UIKit

@MainActor
public protocol MyCodeBackgroundTaskManaging: AnyObject {
    func begin(name: String, expirationHandler: @escaping @MainActor () -> Void) -> UIBackgroundTaskIdentifier
    func end(_ identifier: UIBackgroundTaskIdentifier)
}

@MainActor
public final class LiveBackgroundTaskManager: MyCodeBackgroundTaskManaging {
    public init() {}

    public func begin(name: String, expirationHandler: @escaping @MainActor () -> Void) -> UIBackgroundTaskIdentifier {
        UIApplication.shared.beginBackgroundTask(withName: name, expirationHandler: expirationHandler)
    }

    public func end(_ identifier: UIBackgroundTaskIdentifier) {
        UIApplication.shared.endBackgroundTask(identifier)
    }
}

public enum RootTab: Int, CaseIterable, Identifiable, Sendable {
    case inbox = 0
    case projects = 1
    case host = 2

    public var id: Int { rawValue }

    public var title: String {
        switch self {
        case .inbox: "收件箱"
        case .projects: "仓库"
        case .host: "主机"
        }
    }

    public func localizedTitle(_ l10n: MyCodeL10n) -> String {
        switch self {
        case .inbox: l10n.t("tab.inbox")
        case .projects: l10n.t("tab.projects")
        case .host: l10n.t("tab.host")
        }
    }

    public var iconName: String {
        switch self {
        case .inbox: "tray"
        case .projects: "folder"
        case .host: "desktopcomputer"
        }
    }
}

/// Single source of truth for MyCode Mobile's UI state, synced directly with `mycode serve`.
@MainActor
@Observable
public final class MyCodeStore {
    private var client: (any MyCodeBackendClient)?

    func fetchMessageImage(threadID: String, messageID: String, image: ChatImage) async throws -> Data? {
        try await (client as? LiveMyCodeServeClient)?.fetchMessageImage(threadID: threadID, messageID: messageID, image: image)
    }

    private var liveClient: LiveMyCodeServeClient?
    private let defaults: UserDefaults
    private let authenticator: any MyCodeBiometricAuthenticator
    private let backgroundTasks: any MyCodeBackgroundTaskManaging
    private var backgroundSyncTaskID: UIBackgroundTaskIdentifier = .invalid
    public let notifications: MyCodeNotificationManager
    public let liveActivities: MyCodeLiveActivityManager

    // Connection state
    public var isLiveMode: Bool = false
    public var isSyncing: Bool = false
    public var isPairingInProgress: Bool = false
    public var pairingErrorMessage: String? = nil

    // Navigation
    public var activeTab: RootTab = .inbox
    public var navigationPath: [String] = []
    public var detailTab: DetailTab = .chat
    public var inboxFilter: InboxFilter = .all

    // Workspace state (populated strictly from the connected host)
    public var host: HostProfile? = nil
    public var repos: [HostRepo] = []
    public var agents: [HostAgent] = []
    public var threads: [AgentThread] = []
    public var approvals: [ApprovalGate] = []
    public var pairedDevices: [PairedDeviceInfo] = []

    // Composer & Diff state
    public var composerText: String = ""
    public var composerChips: [ComposerChip] = []
    private(set) var sendingAttachmentThreadIDs: Set<String> = []
    public var permissionMode: PermissionMode {
        didSet { defaults.set(permissionMode.rawValue, forKey: Self.permissionModeDefaultsKey) }
    }
    public var diffWrapLines: Bool = true
    public var selectedDiffFileIDByThread: [String: String] = [:]

    // Sheets & Overlays
    public var showNewTaskSheet: Bool = false
    public var showQRPairingSheet: Bool = false
    public var toast: ToastBanner? = nil

    // Settings (persisted in UserDefaults)
    public var themeMode: AppThemeMode {
        didSet { defaults.set(themeMode.rawValue, forKey: Self.themeModeDefaultsKey) }
    }
    public var language: AppLanguage {
        didSet {
            defaults.set(language.rawValue, forKey: Self.languageDefaultsKey)
            notifications.configureCategories(
                approveTitle: l10n.t("approval.allow"),
                denyTitle: l10n.t("approval.deny")
            )
        }
    }
    public var notifyApprovals: Bool {
        didSet { defaults.set(notifyApprovals, forKey: Self.notifyApprovalsDefaultsKey) }
    }
    public var enableLiveActivities: Bool {
        didSet { defaults.set(enableLiveActivities, forKey: Self.liveActivitiesDefaultsKey) }
    }
    public var requireFaceIDForApprovals: Bool {
        didSet { defaults.set(requireFaceIDForApprovals, forKey: Self.requireFaceIDDefaultsKey) }
    }

    private static let languageDefaultsKey = "mycode.mobile.language"
    private static let themeModeDefaultsKey = "mycode.mobile.themeMode"
    private static let notifyApprovalsDefaultsKey = "mycode.mobile.notifyApprovals"
    private static let liveActivitiesDefaultsKey = "mycode.mobile.liveActivities"
    private static let requireFaceIDDefaultsKey = "mycode.mobile.requireFaceID"
    private var threadPermissionOverrides: [String: String] = [:]
    private var taskPermissions: [String: String]
    private static let taskPermissionsKey = "mycode.mobile.taskPermissions"
    private static let permissionModeDefaultsKey = "mycode.mobile.permissionMode"

    public var l10n: MyCodeL10n {
        MyCodeL10n(language: language)
    }

    private var toastDismissTask: Task<Void, Never>?
    private var sseTask: Task<Void, Never>?
    private var sseSyncTask: Task<Void, Never>?
    private var pendingSSENeedsThread = false
    private var pendingSSENeedsSnapshot = false
    private var pendingSSENeedsDiffs = false
    private var pendingSSEAckThreadIDs: Set<String> = []
    private var lastEventSeq: UInt64 = 0
    private var notifiedApprovalIDs: Set<String> = []

    public init(
        client: (any MyCodeBackendClient)? = nil,
        notifications: MyCodeNotificationManager = MyCodeNotificationManager(),
        liveActivities: MyCodeLiveActivityManager = MyCodeLiveActivityManager(),
        authenticator: any MyCodeBiometricAuthenticator = LiveBiometricAuthenticator(),
        defaults: UserDefaults = .standard,
        backgroundTasks: any MyCodeBackgroundTaskManaging = LiveBackgroundTaskManager()
    ) {
        self.client = client
        self.notifications = notifications
        self.liveActivities = liveActivities
        self.authenticator = authenticator
        self.defaults = defaults
        self.backgroundTasks = backgroundTasks
        self.taskPermissions = defaults.dictionary(forKey: Self.taskPermissionsKey) as? [String: String] ?? [:]

        if let savedLang = defaults.string(forKey: Self.languageDefaultsKey),
           let parsed = AppLanguage(rawValue: savedLang) {
            self.language = parsed
        } else {
            self.language = .system
        }
        if let savedTheme = defaults.string(forKey: Self.themeModeDefaultsKey),
           let parsed = AppThemeMode(rawValue: savedTheme) {
            self.themeMode = parsed
        } else {
            self.themeMode = .system
        }
        if let savedPerm = defaults.string(forKey: Self.permissionModeDefaultsKey),
           let parsed = PermissionMode(rawValue: savedPerm) {
            self.permissionMode = parsed
        } else {
            self.permissionMode = .host
        }
        self.notifyApprovals = defaults.object(forKey: Self.notifyApprovalsDefaultsKey) as? Bool ?? true
        self.enableLiveActivities = defaults.object(forKey: Self.liveActivitiesDefaultsKey) as? Bool ?? true
        self.requireFaceIDForApprovals = defaults.object(forKey: Self.requireFaceIDDefaultsKey) as? Bool ?? true

        if client != nil {
            self.isLiveMode = true
        }

        self.notifications.onApprovalAction = { [weak self] approvalID, decision in
            self?.resolveApproval(id: approvalID, decision: decision)
        }
        self.notifications.onOpenThread = { [weak self] threadID in
            self?.openThread(id: threadID)
        }
    }

    public func bootstrap() async {
        notifications.configureCategories(
            approveTitle: l10n.t("approval.allow"),
            denyTitle: l10n.t("approval.deny")
        )
        if client == nil,
           let saved = MyCodeKeychainStore.load(),
           let live = try? LiveMyCodeServeClient(credentials: saved) {
            attachLiveClient(live)
        }
        if client != nil {
            await refreshSnapshot(silent: true, forceDiffs: false)
            await refreshDevices()
        }
    }

    public func refreshSnapshot(silent: Bool = false, forceDiffs: Bool = false) async {
        guard let activeClient = client else { return }
        isSyncing = true
        defer { isSyncing = false }

        do {
            let snap = try await activeClient.fetchSnapshot(refreshDiffs: forceDiffs)
            var updatedHost = snap.host
            var history = host?.latencyHistory ?? []
            if history.count >= 10 { history.removeFirst() }
            history.append(Double(updatedHost.latencyMs))
            updatedHost.latencyHistory = history
            // When connected via LiveMyCodeServeClient, only the live SSE loop owns
            // `sseConnected`; REST snapshot refreshes must not mask a broken stream.
            if liveClient != nil {
                updatedHost.sseConnected = host?.sseConnected ?? false
            }
            host = updatedHost
            repos = snap.repos
            agents = snap.agents

            // Preserve already-fetched full message transcripts and diff lines while
            // always taking live metadata (status, added/deleted, snippet, timeLabel, prNumber).
            let existingByID = Dictionary(uniqueKeysWithValues: threads.map { ($0.id, $0) })
            threads = snap.threads.map { incoming in
                var merged = incoming
                if let prev = existingByID[incoming.id] {
                    if merged.messages.isEmpty { merged.messages = prev.messages }
                    if merged.queuedMessages == nil { merged.queuedMessages = prev.queuedMessages }
                    if merged.diffs.allSatisfy({ $0.lines.isEmpty }) && !prev.diffs.isEmpty {
                        merged.diffs = prev.diffs
                    }
                }
                return merged
            }
            approvals = snap.approvals

            syncLiveActivity()
            if !silent {
                MyCodeHaptics.notify(.success)
                showToast(title: l10n.t("toast.syncedTitle"), subtitle: "\(updatedHost.name) · \(updatedHost.latencyMs)ms")
            }
        } catch MyCodeRemoteError.unauthorized {
            host?.isOnline = false
            host?.sseConnected = false
            showToast(title: l10n.t("toast.authExpiredTitle"), subtitle: l10n.t("toast.authExpiredDesc"))
        } catch {
            host?.isOnline = false
            host?.sseConnected = false
            if !silent {
                showToast(title: l10n.t("toast.connectFailTitle"), subtitle: l10n.t("toast.connectFailDesc"))
            }
        }
    }

    private func attachLiveClient(_ live: LiveMyCodeServeClient) {
        liveClient = live
        client = live
        isLiveMode = true
        startSSELoop(live)
    }

    public var connectionState: HostConnectionState {
        guard isLiveMode, let host else { return .disconnected }
        if !host.isOnline { return .offline }
        return host.sseConnected ? .live : .reconnecting
    }

    public func reconnectNow() async {
        if let live = liveClient {
            startSSELoop(live)
        }
        await refreshSnapshot(silent: false)
        if let openID = navigationPath.last {
            await loadThreadDetailIfLive(id: openID)
        }
    }

    private func startSSELoop(_ live: LiveMyCodeServeClient) {
        sseTask?.cancel()
        sseTask = Task { [weak self] in
            var backoffMs: UInt64 = 500
            while !Task.isCancelled {
                guard let self else { return }
                let since = self.lastEventSeq
                do {
                    let stream = live.streamEvents(since: since) { [weak self] in
                        Task { @MainActor [weak self] in
                            guard let self else { return }
                            self.host?.sseConnected = true
                            self.host?.isOnline = true
                        }
                    }
                    for try await frame in stream {
                        if Task.isCancelled { break }
                        backoffMs = 500
                        self.host?.sseConnected = true
                        self.host?.isOnline = true
                        if frame.seq > self.lastEventSeq {
                            self.lastEventSeq = frame.seq
                        }
                        await self.handleSSEFrame(frame)
                    }
                    self.host?.sseConnected = false
                } catch {
                    self.host?.sseConnected = false
                }
                try? await Task.sleep(for: .milliseconds(backoffMs))
                backoffMs = min(backoffMs * 2, 5000)
            }
        }
    }

    public func handleSceneBecameActive() async {
        endBackgroundSyncTask()
        guard isLiveMode else { return }
        await refreshSnapshot(silent: true)
        if let openID = navigationPath.last {
            // Returning to an already-open thread clears background-generated unread markers.
            await loadThreadDetailIfLive(id: openID, opened: true)
        }
    }

    /// Requests a short (~30s) iOS background execution grace window when leaving the app
    /// while agents are active so the live SSE stream can keep updating the Live Activity
    /// without requiring an APNs push gateway.
    public func handleSceneDidEnterBackground() {
        guard isLiveMode, enableLiveActivities, (runningThreadCount > 0 || !pendingApprovals.isEmpty) else {
            endBackgroundSyncTask()
            return
        }
        beginBackgroundSyncTask()
        syncLiveActivity()
    }

    private func beginBackgroundSyncTask() {
        endBackgroundSyncTask()
        let taskID = backgroundTasks.begin(name: "com.xiaoxi.mycode.live-activity-sync") { [weak self] in
            self?.endBackgroundSyncTask()
        }
        backgroundSyncTaskID = taskID
    }

    private func endBackgroundSyncTask() {
        let id = backgroundSyncTaskID
        guard id != .invalid else { return }
        backgroundSyncTaskID = .invalid
        backgroundTasks.end(id)
    }

    private func handleSSEFrame(_ frame: MyCodeSSEFrame) async {
        // Coalesce rapid streaming frames onto a single non-blocking sync worker
        // so the SSE stream never stalls and every trailing delta or completion
        // event is guaranteed to trigger a follow-up fetch.
        pendingSSENeedsThread = true
        let isLightDelta = frame.event == "message.delta"
        if !isLightDelta || navigationPath.isEmpty {
            pendingSSENeedsSnapshot = true
        }
        if frame.event == "diff.updated" || frame.event == "thread.finished" || frame.event == "resync_required" {
            pendingSSENeedsDiffs = true
        }
        let finishedThreadID: String? = (frame.event == "thread.finished")
            ? extractSSEThreadID(from: frame.data)
            : nil
        let isApprovalRequested = (frame.event == "approval.requested")
        if frame.event == "thread.finished" || frame.event == "approval.requested" || frame.event == "question.updated",
           let eventTID = extractSSEThreadID(from: frame.data),
           navigationPath.last == eventTID,
           UIApplication.shared.applicationState == .active {
            // Track foreground completion/input events explicitly so a coalesced
            // refreshSnapshot updating thread.status first cannot suppress unread clearing.
            pendingSSEAckThreadIDs.insert(eventTID)
        }

        if sseSyncTask != nil {
            return
        }
        sseSyncTask = Task { [weak self] in
            guard let self else { return }
            defer { self.sseSyncTask = nil }
            repeat {
                let needThread = self.pendingSSENeedsThread
                let needSnap = self.pendingSSENeedsSnapshot
                let needDiffs = self.pendingSSENeedsDiffs
                self.pendingSSENeedsThread = false
                self.pendingSSENeedsSnapshot = false
                self.pendingSSENeedsDiffs = false

                if needThread, let openID = self.navigationPath.last {
                    let ack = self.pendingSSEAckThreadIDs.remove(openID) != nil
                    if needDiffs {
                        await self.loadThreadDetailIfLive(id: openID, opened: ack)
                    } else {
                        await self.loadThreadMessagesOnlyIfLive(id: openID, opened: ack)
                    }
                }
                if needSnap {
                    await self.refreshSnapshot(silent: true)
                }
                if self.notifyApprovals {
                    if isApprovalRequested {
                        for gate in self.pendingApprovals where !self.notifiedApprovalIDs.contains(gate.id) {
                            self.notifiedApprovalIDs.insert(gate.id)
                            self.notifications.schedulePreviewApprovalNotification(gate: gate, delay: 0.2)
                        }
                    }
                    if let tid = finishedThreadID,
                       self.navigationPath.last != tid,
                       let th = self.thread(id: tid) {
                        self.notifications.scheduleThreadNotification(
                            id: "mycode-done-\(tid)-\(self.lastEventSeq)",
                            threadID: tid,
                            title: self.l10n.tf("notif.finishedTitle", ["title": th.title]),
                            subtitle: "\(th.repoName) · \(th.branch)",
                            body: th.snippet.isEmpty ? self.l10n.t("notif.finishedBody") : th.snippet,
                            delay: 0.2
                        )
                    }
                }
                // Short coalesce window if another delta arrived while fetching.
                if self.pendingSSENeedsThread || self.pendingSSENeedsSnapshot || self.pendingSSENeedsDiffs {
                    try? await Task.sleep(for: .milliseconds(50))
                }
            } while !Task.isCancelled && (self.pendingSSENeedsThread || self.pendingSSENeedsSnapshot || self.pendingSSENeedsDiffs)
        }
    }

    private func extractSSEThreadID(from data: Data) -> String? {
        guard let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any] else {
            return nil
        }
        return (obj["thread_id"] as? String) ?? (obj["id"] as? String)
    }

    private func loadThreadMessagesOnlyIfLive(id: String, opened: Bool = false) async {
        guard let live = liveClient else { return }
        if let full = try? await live.fetchThread(id: id),
           let idx = threads.firstIndex(where: { $0.id == id }) {
            var updated = full
            if updated.diffs.allSatisfy({ $0.lines.isEmpty }) && !threads[idx].diffs.isEmpty {
                updated.diffs = threads[idx].diffs
            }
            await applyThreadDetail(updated, at: idx, opened: opened)
        }
    }

    public func loadThreadDetailIfLive(id: String, opened: Bool = false) async {
        guard let live = liveClient else { return }
        if let full = try? await live.fetchThread(id: id) {
            var updated = full
            if let diffs = try? await live.fetchThreadDiffs(id: id) {
                updated.diffs = diffs
                updated.added = diffs.reduce(0) { $0 + $1.added }
                updated.deleted = diffs.reduce(0) { $0 + $1.deleted }
            }
            if let currentIndex = threads.firstIndex(where: { $0.id == id }) {
                await applyThreadDetail(updated, at: currentIndex, opened: opened)
            }
        }
    }

    internal func applyThreadDetail(_ updated: AgentThread, at index: Int, opened: Bool = false) async {
        let justFinished = threads[index].status != .ready && updated.status == .ready
        threads[index] = updated
        // Keep Live Activity in sync during streaming message.delta detail fetches
        // (which skip full snapshot refreshes when viewing an open thread).
        syncLiveActivity()
        if (opened || justFinished), updated.unread == true,
           navigationPath.last == updated.id, UIApplication.shared.applicationState == .active {
            await setThreadUnread(id: updated.id, unread: false)
        }
    }

    // MARK: - Host Directory & Repo Registration

    public func listDirectory(path: String = "") async throws -> HostDirListing {
        guard let activeClient = client else {
            throw MyCodeRemoteError.notConnected
        }
        return try await activeClient.listDirectory(path: path)
    }

    public func registerRepo(path: String) async throws -> HostRepo {
        guard let activeClient = client else {
            throw MyCodeRemoteError.notConnected
        }
        let repo = try await activeClient.registerRepo(path: path)
        if !repos.contains(where: { $0.path == repo.path }) {
            repos.append(repo)
        }
        return repo
    }

    // MARK: - Derived Selectors

    /// Enabled desktop agents synced from `preferences.json`, falling back to full catalog.
    public var enabledAgents: [HostAgent] {
        let enabled = agents.filter(\.enabled)
        if !enabled.isEmpty { return enabled }
        if !agents.isEmpty { return agents }
        return AgentProvider.allCases.map { prov in
            HostAgent(
                id: prov.rawValue,
                provider: prov,
                name: prov.displayName,
                label: prov.displayName,
                enabled: true,
                installed: false,
                defaultModel: prov.defaultModel
            )
        }
    }

    public func models(for provider: AgentProvider) -> [HostModelOption] {
        if let match = agents.first(where: { $0.provider == provider }), !match.models.isEmpty {
            return match.models
        }
        return [HostModelOption(id: "", label: "Default (CLI)")]
    }

    public var pendingApprovals: [ApprovalGate] {
        approvals.filter(\.isPending)
    }

    public var runningThreadCount: Int {
        threads.filter { $0.status == .running || $0.status == .waiting }.count
    }

    public var readyThreadCount: Int {
        threads.filter { $0.status == .ready }.count
    }

    public var filteredActiveThreads: [AgentThread] {
        guard inboxFilter != .ready else { return [] }
        return threads.filter { $0.status == .waiting || $0.status == .running }
    }

    public var filteredReadyThreads: [AgentThread] {
        guard inboxFilter != .active else { return [] }
        return threads.filter { $0.status == .ready }
    }

    public func thread(id: String) -> AgentThread? {
        threads.first { $0.id == id }
    }

    public func approvals(for threadID: String) -> [ApprovalGate] {
        approvals.filter { $0.threadID == threadID }
    }

    public func selectedDiffFile(for thread: AgentThread) -> DiffFile? {
        if let saved = selectedDiffFileIDByThread[thread.id],
           let match = thread.diffs.first(where: { $0.id == saved }) {
            return match
        }
        return thread.diffs.first
    }

    // MARK: - Navigation & Deep Linking

    public func setThreadUnread(id: String, unread: Bool) async {
        let previous = threads.first(where: { $0.id == id })?.unread
        await setThreadUnread(id: id, unread: unread, rollbackTo: previous)
    }

    private func setThreadUnread(id: String, unread: Bool, rollbackTo previous: Bool?) async {
        guard let live = liveClient else { return }
        if let idx = threads.firstIndex(where: { $0.id == id }) {
            threads[idx].unread = unread
        }
        do {
            try await live.setThreadUnread(threadID: id, unread: unread)
        } catch {
            if let idx = threads.firstIndex(where: { $0.id == id }) {
                threads[idx].unread = previous
            }
            showToast(title: l10n.t("inbox.readStateFailed"), subtitle: error.localizedDescription)
        }
    }

    public func openThread(id: String, tab: DetailTab = .chat) {
        detailTab = tab
        if navigationPath.last != id {
            navigationPath = [id]
        }
        if isLiveMode {
            let wasUnread = thread(id: id)?.unread == true
            if wasUnread, let idx = threads.firstIndex(where: { $0.id == id }) {
                threads[idx].unread = false
            }
            Task {
                // Clear unread before fetching detail so quickly peeking and backing out
                // still marks the thread read and the subsequent fetch sees unread=false.
                if wasUnread {
                    await setThreadUnread(id: id, unread: false, rollbackTo: true)
                }
                await loadThreadDetailIfLive(id: id, opened: true)
            }
        }
    }

    public func handleDeepLink(_ url: URL) {
        guard url.scheme == "mycode" else { return }
        if url.host == "pair" {
            activeTab = .host
            Task {
                await pairHost(qrPayload: url.absoluteString)
            }
        } else if url.host == "thread" {
            let tid = url.lastPathComponent
            if thread(id: tid) != nil {
                activeTab = .inbox
                let comps = URLComponents(url: url, resolvingAgainstBaseURL: false)
                let tabParam = comps?.queryItems?.first(where: { $0.name == "tab" })?.value
                openThread(id: tid, tab: tabParam == "diff" ? .diff : .chat)
            }
        } else if url.host == "tab" {
            navigationPath = []
            switch url.lastPathComponent {
            case "projects": activeTab = .projects
            case "host": activeTab = .host
            default: activeTab = .inbox
            }
        }
    }

    // MARK: - Approvals (Desktop 3-Action Parity + Biometric Guard)

    public func resolveApprovalWithAuth(id: String, decision: ApprovalDecision) async {
        if requireFaceIDForApprovals && decision != .denied {
            let ok = await authenticator.authenticate(reason: l10n.t("auth.reasonApproval"))
            guard ok else {
                showToast(title: l10n.t("toast.authCancelledTitle"), subtitle: l10n.t("toast.authCancelledDesc"))
                return
            }
        }
        resolveApproval(id: id, decision: decision)
    }

    public func resolveApproval(id: String, decision: ApprovalDecision) {
        guard let idx = approvals.firstIndex(where: { $0.id == id }) else { return }
        withAnimation(MyCodeMotion.disclosure) {
            approvals[idx].decision = decision
        }

        let threadID = approvals[idx].threadID
        let allowed = decision != .denied
        if let tIdx = threads.firstIndex(where: { $0.id == threadID }) {
            withAnimation(MyCodeMotion.spring) {
                threads[tIdx].status = allowed ? .running : .ready
                threads[tIdx].snippet = allowed
                    ? "已批准执行，Agent 正在继续运行…"
                    : "命令已拒绝，等待你的进一步指示"
                if allowed, let lastMsgIdx = threads[tIdx].messages.indices.last,
                   let stepIdx = threads[tIdx].messages[lastMsgIdx].planSteps.firstIndex(where: { $0.status == .inProgress }) {
                    threads[tIdx].messages[lastMsgIdx].planSteps[stepIdx].status = .done
                }
            }
        }

        let title: String = switch decision {
        case .alwaysAllowed: l10n.t("toast.approvalAlways")
        case .approved: l10n.t("toast.approvalAllowed")
        case .denied: l10n.t("toast.approvalDenied")
        }
        showToast(title: title, subtitle: allowed ? l10n.t("toast.approvalResumed") : l10n.t("toast.approvalPaused"))
        syncLiveActivity()

        if let activeClient = client {
            Task {
                try? await activeClient.resolveApproval(id: id, decision: decision)
            }
        }
    }

    public func undoApproval(id: String) {
        guard let idx = approvals.firstIndex(where: { $0.id == id }) else { return }
        withAnimation(MyCodeMotion.disclosure) {
            approvals[idx].decision = nil
        }
        let threadID = approvals[idx].threadID
        if let tIdx = threads.firstIndex(where: { $0.id == threadID }) {
            withAnimation(MyCodeMotion.spring) {
                threads[tIdx].status = .waiting
                threads[tIdx].snippet = "等待批准 \(approvals[idx].command.prefix(28))…"
            }
        }
        syncLiveActivity()
    }

    // MARK: - Composer, Chips & Diff Quoting

    public func addChip(label: String, kind: ComposerChip.Kind) {
        guard !composerChips.contains(where: { $0.label == label && $0.kind == kind }) else { return }
        withAnimation(MyCodeMotion.chip) {
            composerChips.append(ComposerChip(label: label, kind: kind))
        }
    }

    func composerChips(for threadID: String) -> [ComposerChip] {
        composerChips.filter { $0.attachmentThreadID == nil || $0.attachmentThreadID == threadID }
    }

    func addAttachment(threadID: String, name: String, data: Data, isImage: Bool) {
        guard navigationPath.last == threadID, !sendingAttachmentThreadIDs.contains(threadID) else { return }
        let uploads = composerChips(for: threadID).compactMap(\.attachmentData)
        guard !data.isEmpty, uploads.count < 10,
              data.count + uploads.reduce(0, { $0 + $1.count }) <= ComposerChip.maxAttachmentBytes else {
            showToast(title: l10n.t("detail.attach"), subtitle: l10n.t("detail.attachmentLimit"))
            return
        }
        composerChips.append(ComposerChip(
            label: name, kind: isImage ? .image : .file, attachmentData: data, attachmentThreadID: threadID
        ))
    }

    public func removeChip(id: String) {
        withAnimation(MyCodeMotion.chip) {
            composerChips.removeAll { $0.id == id }
        }
    }

    public func quoteFileInChat(threadID: String, file: DiffFile) {
        addChip(label: file.path, kind: .file)
        withAnimation(MyCodeMotion.spring) {
            detailTab = .chat
        }
        showToast(title: l10n.t("toast.quotedTitle"), subtitle: l10n.tf("toast.quotedDesc", ["path": file.path]))
    }

    func answerQuestion(threadID: String, questionID: String, answers: [AgentQuestionAnswer]?) async {
        guard let activeClient = client else {
            showToast(title: l10n.t("toast.notConnectedTitle"), subtitle: l10n.t("toast.notConnectedDesc"))
            return
        }
        do {
            try await activeClient.answerQuestion(threadID: threadID, questionID: questionID, answers: answers)
        } catch {
            showToast(title: l10n.t("toast.sendFailTitle"), subtitle: error.localizedDescription)
        }
        await loadThreadMessagesOnlyIfLive(id: threadID)
    }

    public func sendComposerMessage(threadID: String) async {
        guard let activeClient = client else {
            showToast(title: l10n.t("toast.notConnectedTitle"), subtitle: l10n.t("toast.notConnectedDesc"))
            return
        }
        let trimmed = composerText.trimmingCharacters(in: .whitespacesAndNewlines)
        let attachedChips = composerChips(for: threadID)
        let hasUploads = attachedChips.contains { $0.attachmentData != nil }
        guard (!trimmed.isEmpty || hasUploads), let tIdx = threads.firstIndex(where: { $0.id == threadID }) else { return }
        guard !threads[tIdx].hasPendingQuestion, !sendingAttachmentThreadIDs.contains(threadID) else { return }
        if hasUploads { sendingAttachmentThreadIDs.insert(threadID) }
        defer { if hasUploads { sendingAttachmentThreadIDs.remove(threadID) } }

        let mode = composerPermission(for: threads[tIdx])
        let draftText = composerText
        let previousStatus = threads[tIdx].status
        let previousSnippet = threads[tIdx].snippet
        let waitsForHost = liveClient != nil && previousStatus != .ready
        let summary = attachedChips.isEmpty
            ? nil
            : attachedChips.map(\.summaryLabel).joined(separator: " · ")

        let userTurn = ChatTurn(role: .user, text: trimmed, attachedSummary: summary)
        withAnimation(MyCodeMotion.disclosure) {
            if !waitsForHost {
                threads[tIdx].messages.append(userTurn)
                threads[tIdx].status = .running
                threads[tIdx].snippet = "正在思考并应用修改…"
            }
            composerText = ""
            composerChips.removeAll { $0.attachmentThreadID == nil || $0.attachmentThreadID == threadID }
        }

        let assistantID = UUID().uuidString
        let placeholder = ChatTurn(id: assistantID, role: .assistant, text: "", isStreaming: true)
        if !waitsForHost { threads[tIdx].messages.append(placeholder) }
        syncLiveActivity()

        do {
            let immediateReply = try await activeClient.sendMessage(
                threadID: threadID,
                text: trimmed,
                chips: attachedChips,
                mode: mode
            )
            if threadPermissionOverrides[threadID] == mode.rawValue {
                threadPermissionOverrides.removeValue(forKey: threadID)
                if let index = threads.firstIndex(where: { $0.id == threadID }) {
                    threads[index].hostPermissionMode = mode.wireValue
                }
            }
            if !immediateReply.isEmpty,
               let ti = threads.firstIndex(where: { $0.id == threadID }),
               let mi = threads[ti].messages.firstIndex(where: { $0.id == assistantID }) {
                threads[ti].messages[mi].text = immediateReply
                threads[ti].messages[mi].isStreaming = false
                threads[ti].snippet = immediateReply
                syncLiveActivity()
            } else {
                await loadThreadMessagesOnlyIfLive(id: threadID)
            }
        } catch {
            let questionPending: Bool
            if case MyCodeRemoteError.httpError(409, _) = error { questionPending = true }
            else { questionPending = false }
            let restore = questionPending || hasUploads || waitsForHost
            if let idx = threads.firstIndex(where: { $0.id == threadID }),
               threads[idx].messages.contains(where: { $0.id == assistantID }) {
                threads[idx].messages.removeAll { $0.id == assistantID || (restore && $0.id == userTurn.id) }
                threads[idx].status = restore ? previousStatus : .ready
                if restore { threads[idx].snippet = previousSnippet }
                syncLiveActivity()
            }
            if restore, client != nil, threads.contains(where: { $0.id == threadID }) {
                let active = navigationPath.last == threadID
                if active && composerText.isEmpty { composerText = draftText }
                let existingIDs = Set(composerChips.map(\.id))
                composerChips.append(contentsOf: attachedChips.filter {
                    !existingIDs.contains($0.id) && ($0.attachmentData != nil || active)
                })
            }
            if questionPending { await loadThreadMessagesOnlyIfLive(id: threadID) }
            showToast(title: l10n.t("toast.sendFailTitle"), subtitle: error.localizedDescription)
        }
    }

    // MARK: - New Task & Host Pairing

    func permissionChoices(for provider: AgentProvider, legacy: Bool = false) -> [PermissionMode] {
        if let options = agents.first(where: { $0.provider == provider })?.permissions {
            return [.host] + options
        }
        // Older hosts only understand the legacy composer options.
        return legacy ? PermissionMode.allCases : [.host]
    }

    func permissionSelection(for provider: AgentProvider) -> PermissionMode {
        let choices = permissionChoices(for: provider)
        let stored = taskPermissions[provider.rawValue]
        return choices.first { $0.rawValue == stored } ?? .host
    }

    func rememberPermission(_ mode: PermissionMode, for provider: AgentProvider) {
        taskPermissions[provider.rawValue] = mode.rawValue
        defaults.set(taskPermissions, forKey: Self.taskPermissionsKey)
    }

    func composerPermission(for thread: AgentThread) -> PermissionMode {
        let choices = permissionChoices(for: thread.provider, legacy: true)
        if choices == PermissionMode.allCases { return permissionMode }
        let override = threadPermissionOverrides[thread.id]
        return choices.first { $0.rawValue == override } ?? .host
    }

    func selectComposerPermission(_ mode: PermissionMode, for thread: AgentThread) {
        if permissionChoices(for: thread.provider, legacy: true) == PermissionMode.allCases {
            permissionMode = mode
        } else {
            // A remembered default for new tasks must never override another existing thread.
            threadPermissionOverrides[thread.id] = mode == .host ? nil : mode.rawValue
            rememberPermission(mode, for: thread.provider)
        }
    }

    func newTaskDraft() -> NewTaskDraft {
        let savedRepo = defaults.string(forKey: "mycode.mobile.lastTaskRepoPath")
        let savedAgent = defaults.string(forKey: "mycode.mobile.lastTaskAgent")
        let repo = repos.first { $0.path == savedRepo } ?? repos.first
        let options = enabledAgents
        let agent = options.first { $0.provider.rawValue == savedAgent } ?? options.first
        return NewTaskDraft(
            repoName: repo?.name ?? "",
            repoPath: repo?.path ?? "",
            baseBranch: repo?.baseBranch ?? "main",
            provider: agent?.provider ?? .claude,
            permissionMode: permissionSelection(for: agent?.provider ?? .claude)
        )
    }

    func rememberTaskRepo(_ path: String) {
        defaults.set(path, forKey: "mycode.mobile.lastTaskRepoPath")
    }

    func rememberTaskAgent(_ provider: AgentProvider) {
        defaults.set(provider.rawValue, forKey: "mycode.mobile.lastTaskAgent")
    }

    public func createNewTask(_ draft: NewTaskDraft) async {
        guard let activeClient = client else {
            showToast(title: "尚未连接宿主机", subtitle: "请先配对电脑端 mycode serve")
            return
        }
        do {
            var validated = draft
            validated.permissionMode = permissionChoices(for: draft.provider)
                .first { $0.rawValue == draft.permissionMode.rawValue } ?? .host
            let created = try await activeClient.createThread(draft: validated)
            withAnimation(MyCodeMotion.disclosure) {
                threads.insert(created, at: 0)
            }
            showNewTaskSheet = false
            let hasPrompt = !draft.prompt.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
            showToast(
                title: hasPrompt ? l10n.t("toast.taskStarted") : l10n.t("toast.sessionCreated"),
                subtitle: "\(created.repoName) · \(created.provider.displayName)"
            )
            syncLiveActivity()
            openThread(id: created.id)
        } catch {
            showToast(title: l10n.t("toast.createFail"), subtitle: error.localizedDescription)
        }
    }

    public func updateThreadModel(threadID: String, modelID: String, modelLabel: String, effort: String) async {
        guard let activeClient = client else { return }
        if let idx = threads.firstIndex(where: { $0.id == threadID }) {
            threads[idx].modelID = modelID
            threads[idx].model = modelLabel.isEmpty ? threads[idx].provider.defaultModel : modelLabel
            threads[idx].effort = effort
        }
        do {
            let updated = try await activeClient.updateThreadModel(
                threadID: threadID,
                modelID: modelID,
                modelLabel: modelLabel,
                effort: effort
            )
            if let idx = threads.firstIndex(where: { $0.id == threadID }) {
                var merged = updated
                if merged.messages.isEmpty { merged.messages = threads[idx].messages }
                if merged.queuedMessages == nil { merged.queuedMessages = threads[idx].queuedMessages }
                if merged.diffs.allSatisfy({ $0.lines.isEmpty }) && !threads[idx].diffs.isEmpty {
                    merged.diffs = threads[idx].diffs
                }
                threads[idx] = merged
            }
            let suffix = effort.isEmpty ? "" : " · \(effort)"
            showToast(title: l10n.t("toast.modelSwitched"), subtitle: "\(modelLabel)\(suffix)")
        } catch {
            showToast(title: l10n.t("toast.modelSwitchFail"), subtitle: error.localizedDescription)
        }
    }

    @discardableResult
    public func deleteThread(threadID: String, removeWorktree: Bool = false, discardIgnored: Bool = false) async -> Int? {
        guard let activeClient = client else { return nil }
        let title = thread(id: threadID)?.title ?? ""
        do {
            try await activeClient.deleteThread(threadID: threadID, removeWorktree: removeWorktree, discardIgnored: discardIgnored)
            withAnimation(MyCodeMotion.disclosure) {
                threads.removeAll { $0.id == threadID }
                threadPermissionOverrides.removeValue(forKey: threadID)
                approvals.removeAll { $0.threadID == threadID }
                composerChips.removeAll { $0.attachmentThreadID == threadID }
                if navigationPath.contains(threadID) {
                    navigationPath.removeAll { $0 == threadID }
                }
            }
            syncLiveActivity()
            MyCodeHaptics.notify(.success)
            showToast(title: removeWorktree ? l10n.t("toast.deletedWorktree") : l10n.t("toast.deletedSession"), subtitle: title)
        } catch MyCodeRemoteError.worktreeIgnored(let count, _) where removeWorktree && !discardIgnored {
            return count
        } catch {
            showToast(title: l10n.t("toast.deleteFail"), subtitle: error.localizedDescription)
        }
        return nil
    }

    func updateQueue(threadID: String, messageID: String, action: QueueAction) async {
        guard let live = liveClient else { return }
        do {
            try await live.updateQueue(threadID: threadID, messageID: messageID, action: action)
        } catch {
            showToast(title: l10n.t("toast.queueActionFailed"), subtitle: error.localizedDescription)
        }
        await loadThreadMessagesOnlyIfLive(id: threadID)
    }

    public func cancelThread(threadID: String) async {
        guard let activeClient = client else { return }
        do {
            try await activeClient.cancelThread(threadID: threadID)
            if let idx = threads.firstIndex(where: { $0.id == threadID }) {
                withAnimation(MyCodeMotion.spring) {
                    threads[idx].status = .ready
                    if let lastIdx = threads[idx].messages.indices.last {
                        threads[idx].messages[lastIdx].isStreaming = false
                    }
                }
            }
            syncLiveActivity()
            MyCodeHaptics.impact(.medium)
            showToast(title: l10n.t("toast.stoppedTitle"), subtitle: thread(id: threadID)?.title ?? "")
            await loadThreadDetailIfLive(id: threadID)
        } catch {
            showToast(title: l10n.t("toast.stopFail"), subtitle: error.localizedDescription)
        }
    }

    public func refreshDevices() async {
        guard let activeClient = client else { return }
        if let list = try? await activeClient.fetchDevices() {
            pairedDevices = list
        }
    }

    public func revokeDevice(id: String) async {
        guard let activeClient = client else { return }
        let target = pairedDevices.first(where: { $0.id == id })
        do {
            try await activeClient.revokeDevice(id: id)
            if target?.isCurrentDevice == true {
                disconnectHost()
                return
            }
            withAnimation(MyCodeMotion.disclosure) {
                pairedDevices.removeAll { $0.id == id }
            }
            MyCodeHaptics.notify(.success)
            showToast(title: l10n.t("toast.deviceRevokedTitle"), subtitle: target?.name ?? id)
        } catch {
            showToast(title: l10n.t("toast.deviceRevokeFail"), subtitle: error.localizedDescription)
        }
    }

    public func pairWithLANHost(rawHost: String, code: String) async {
        pairingErrorMessage = nil
        isPairingInProgress = true
        defer { isPairingInProgress = false }

        do {
            let previous = MyCodeKeychainStore.load()
            let deviceName = Self.readableDeviceName()
            let (creds, pairedHost) = try await LiveMyCodeServeClient.pair(
                rawHost: rawHost,
                code: code,
                deviceName: deviceName
            )
            let live = try LiveMyCodeServeClient(credentials: creds)
            MyCodeKeychainStore.save(creds)
            host = pairedHost
            lastEventSeq = 0
            attachLiveClient(live)
            if let apnsTok = notifications.apnsDeviceTokenHex {
                try? await live.registerPushTokens(apnsToken: apnsTok, liveActivityToken: nil)
            }
            await refreshSnapshot(silent: true, forceDiffs: true)
            if let devices = try? await live.devicesAfterPairing(creds, previous: previous), liveClient === live {
                pairedDevices = devices
            }
            showQRPairingSheet = false
            MyCodeHaptics.notify(.success)
            showToast(
                title: l10n.t("toast.pairedTitle"),
                subtitle: l10n.tf("toast.pairedDesc", ["name": pairedHost.name, "ms": "\(pairedHost.latencyMs)"])
            )
        } catch {
            pairingErrorMessage = error.localizedDescription
        }
    }

    public func pairHost(qrPayload: String) async {
        if let parsed = LiveMyCodeServeClient.parsePairingURI(qrPayload) {
            await pairWithLANHost(rawHost: parsed.baseURL, code: parsed.code)
            return
        }
        pairingErrorMessage = MyCodeRemoteError.invalidPairingInput.localizedDescription
    }

    public func disconnectHost() {
        sseTask?.cancel()
        sseTask = nil
        sseSyncTask?.cancel()
        sseSyncTask = nil
        pendingSSENeedsThread = false
        pendingSSENeedsSnapshot = false
        pendingSSENeedsDiffs = false
        pendingSSEAckThreadIDs.removeAll()
        liveClient = nil
        client = nil
        isLiveMode = false
        lastEventSeq = 0
        MyCodeKeychainStore.clear()
        host = nil
        repos = []
        agents = []
        threads = []
        threadPermissionOverrides = [:]
        approvals = []
        pairedDevices = []
        notifiedApprovalIDs = []
        composerChips.removeAll { $0.attachmentData != nil }
        navigationPath = []
        endBackgroundSyncTask()
        liveActivities.endAll()
        showToast(title: l10n.t("toast.disconnectedTitle"), subtitle: l10n.t("toast.disconnectedDesc"))
    }

    // MARK: - Live Activity & Toast Helpers

    public func triggerPreviewApprovalNotification() async {
        let granted = await notifications.requestAuthorization()
        guard granted else {
            showToast(title: l10n.t("toast.notifDeniedTitle"), subtitle: l10n.t("toast.notifDeniedDesc"))
            return
        }
        if let gate = pendingApprovals.first {
            notifications.schedulePreviewApprovalNotification(gate: gate, delay: 1.5)
        } else {
            notifications.scheduleThreadNotification(
                id: "mycode-test-\(UUID().uuidString)",
                threadID: threads.first?.id,
                title: l10n.t("notif.testTitle"),
                subtitle: host?.name ?? "MyCode",
                body: l10n.t("notif.testBody"),
                delay: 1.5
            )
        }
        showToast(title: l10n.t("toast.testPushTitle"), subtitle: l10n.t("toast.testPushDesc"))
    }

    public func syncLiveActivity() {
        guard let host else {
            endBackgroundSyncTask()
            liveActivities.endAll()
            return
        }
        let pendingGate = pendingApprovals.first
        let gateThread = pendingGate.flatMap { gate in threads.first(where: { $0.id == gate.threadID }) }
        let focusThread = gateThread
            ?? threads.first(where: { $0.status == .waiting })
            ?? threads.first(where: { $0.status == .running })
            ?? threads.first
        let headline: String
        if let gate = pendingGate {
            headline = "\(gate.provider.displayName) 等待批准 \(gate.command)"
        } else if let t = focusThread {
            headline = "\(t.provider.displayName) · \(t.snippet)"
        } else {
            headline = "所有 Agent 已空闲"
        }

        let runningCount = runningThreadCount
        let pendingCount = pendingApprovals.count
        if !enableLiveActivities || (runningCount == 0 && pendingCount == 0) {
            endBackgroundSyncTask()
        }

        liveActivities.sync(
            enabled: enableLiveActivities,
            host: host,
            runningCount: runningCount,
            pendingApprovalCount: pendingCount,
            headline: headline,
            activeRepo: pendingGate?.repoName ?? focusThread?.repoName ?? "workspace",
            activeBranch: pendingGate?.branch ?? focusThread?.branch ?? "main",
            activeProvider: pendingGate?.provider.displayName ?? focusThread?.provider.displayName ?? "Claude",
            activeThreadID: pendingGate?.threadID ?? focusThread?.id
        )
    }

    public func showToast(title: String, subtitle: String, targetThreadID: String? = nil) {
        let banner = ToastBanner(title: title, subtitle: subtitle, targetThreadID: targetThreadID)
        withAnimation(MyCodeMotion.panel) {
            toast = banner
        }
        toastDismissTask?.cancel()
        toastDismissTask = Task {
            try? await Task.sleep(for: .milliseconds(2600))
            guard !Task.isCancelled else { return }
            withAnimation(MyCodeMotion.fast) {
                if self.toast?.id == banner.id {
                    self.toast = nil
                }
            }
        }
    }

    private static func readableDeviceName() -> String {
        let raw = UIDevice.current.name.trimmingCharacters(in: .whitespacesAndNewlines)
        if !raw.isEmpty && raw != "iPhone" && raw != "iPad" {
            return raw
        }
        var sys = utsname()
        uname(&sys)
        let id = withUnsafePointer(to: &sys.machine) {
            $0.withMemoryRebound(to: CChar.self, capacity: 1) { String(cString: $0) }
        }
        let known: [String: String] = [
            "iPhone15,2": "iPhone 14 Pro",
            "iPhone15,3": "iPhone 14 Pro Max",
            "iPhone15,4": "iPhone 15",
            "iPhone15,5": "iPhone 15 Plus",
            "iPhone16,1": "iPhone 15 Pro",
            "iPhone16,2": "iPhone 15 Pro Max",
            "iPhone17,1": "iPhone 16 Pro",
            "iPhone17,2": "iPhone 16 Pro Max",
            "iPhone17,3": "iPhone 16",
            "iPhone17,4": "iPhone 16 Plus",
            "iPhone17,5": "iPhone 16e",
            "iPhone18,1": "iPhone 17 Pro",
            "iPhone18,2": "iPhone 17 Pro Max",
            "iPhone18,3": "iPhone 17",
            "iPhone18,4": "iPhone Air"
        ]
        if let mapped = known[id] {
            return mapped
        }
        return raw.isEmpty ? "iPhone" : raw
    }
}
