import Foundation

/// Underlying CLI coding agent provider aligned with MyCode Go's `internal/agent`.
public enum AgentProvider: String, CaseIterable, Identifiable, Codable, Sendable {
    case claude
    case codex
    case antigravity
    case opencode
    case hermes
    case zcode
    case pi
    case grok
    case mimocode
    case kimi
    case dsh
    case droid
    case ohmypi
    case codebuddy
    case cursor
    case copilot
    case qwen
    case kiro
    case cline

    public var id: String { rawValue }

    public var displayName: String {
        switch self {
        case .claude: "Claude"
        case .codex: "Codex"
        case .antigravity: "Antigravity"
        case .opencode: "OpenCode"
        case .hermes: "Hermes"
        case .zcode: "ZCode"
        case .pi: "Pi"
        case .grok: "Grok Build"
        case .mimocode: "MiMo Code"
        case .kimi: "Kimi"
        case .dsh: "DSH"
        case .droid: "Droid"
        case .ohmypi: "Oh My Pi"
        case .codebuddy: "CodeBuddy"
        case .cursor: "Cursor Agent"
        case .copilot: "GitHub Copilot CLI"
        case .qwen: "Qwen Code"
        case .kiro: "Kiro"
        case .cline: "Cline"
        }
    }

    public var defaultModel: String {
        switch self {
        case .claude: "Claude Code"
        case .codex: "Codex"
        case .antigravity: "Antigravity"
        case .opencode: "OpenCode"
        case .hermes: "Hermes"
        case .zcode: "ZCode"
        case .pi: "Pi"
        case .grok: "Grok Build"
        case .mimocode: "MiMo Code"
        case .kimi: "Kimi Code"
        case .dsh: "DeepSeek Harness"
        case .droid: "Factory Droid"
        case .ohmypi, .codebuddy, .cursor, .copilot, .qwen, .kiro, .cline: displayName
        }
    }

    public var assetName: String? {
        switch self {
        case .claude: "agent-claude"
        case .codex: "agent-codex"
        case .antigravity: "agent-antigravity"
        case .opencode: "agent-opencode"
        case .hermes: "agent-hermes"
        case .zcode, .pi, .grok, .mimocode, .kimi, .dsh, .droid, .ohmypi, .codebuddy, .cursor, .copilot, .qwen, .kiro, .cline: nil
        }
    }

    /// Monochrome brand marks inherit the active theme foreground color.
    public var isTemplateIcon: Bool {
        switch self {
        case .codex, .opencode, .hermes, .zcode, .pi, .grok, .mimocode, .kimi, .dsh, .droid, .ohmypi, .codebuddy, .cursor, .copilot, .qwen, .kiro, .cline: true
        case .claude, .antigravity: false
        }
    }

    public static func from(apiID: String) -> AgentProvider {
        switch apiID.lowercased() {
        case "claude", "claude_code": return .claude
        case "codex": return .codex
        case "antigravity", "agy": return .antigravity
        case "opencode": return .opencode
        case "hermes": return .hermes
        case "zcode": return .zcode
        case "pi": return .pi
        case "grok": return .grok
        case "mimocode": return .mimocode
        case "kimi", "kimi-code", "kimicode": return .kimi
        case "dsh", "deepseek", "deepseek-harness": return .dsh
        case "droid", "factory", "factory-droid", "factorydroid": return .droid
        case "ohmypi", "oh-my-pi", "oh my pi", "omp": return .ohmypi
        case "codebuddy", "codebuddy-code", "cbc": return .codebuddy
        case "cursor", "cursor-agent", "cursor agent": return .cursor
        case "copilot", "github copilot", "github copilot cli", "github-copilot": return .copilot
        case "qwen", "qwen code", "qwen-code", "qwencode": return .qwen
        case "kiro", "kiro-cli", "kiro cli": return .kiro
        case "cline": return .cline
        default: return .claude
        }
    }
}

public enum ThreadStatus: String, Codable, Hashable, Sendable {
    case waiting
    case running
    case ready
}

public enum ApprovalDecision: String, Codable, Hashable, Sendable {
    case approved
    case alwaysAllowed
    case denied
}

public struct PermissionMode: Identifiable, Hashable, Codable, Sendable {
    public let rawValue: String
    let wireValue: String
    private let label: String
    private let localizationKey: String?
    public var id: String { rawValue }

    public static let host = Self(key: "host", wireValue: "")
    public static let ask = Self(key: "ask", wireValue: "ask")
    public static let autoEdit = Self(key: "autoEdit", wireValue: "auto_edit")
    public static let planOnly = Self(key: "planOnly", wireValue: "plan_only")
    public static let allCases: [Self] = [.host, .ask, .autoEdit, .planOnly]

    private init(key: String, wireValue: String) {
        self.rawValue = key
        self.wireValue = wireValue
        self.label = key
        self.localizationKey = "perm.\(key)"
    }

    public init?(rawValue: String) {
        guard let mode = Self.allCases.first(where: { $0.rawValue == rawValue }) else { return nil }
        self = mode
    }

    init(nativeID: String, label: String) {
        self.rawValue = nativeID
        self.wireValue = nativeID
        self.label = label
        self.localizationKey = nil
    }

    public func localizedTitle(_ l10n: MyCodeL10n) -> String {
        localizationKey.map { l10n.t($0) } ?? label
    }
}

public enum WorkspaceMode: String, CaseIterable, Identifiable, Codable, Sendable {
    case worktree
    case mainRepo
    case quick

    public var id: String { rawValue }

    public var title: String {
        switch self {
        case .worktree: "独立 Worktree"
        case .mainRepo: "主目录 Main"
        case .quick: "快速对话"
        }
    }

    public func localizedTitle(_ l10n: MyCodeL10n) -> String {
        switch self {
        case .worktree: l10n.t("ws.worktree")
        case .mainRepo: l10n.t("ws.mainRepo")
        case .quick: l10n.t("ws.quick")
        }
    }

    public var apiValue: String {
        switch self {
        case .worktree: "worktree"
        case .mainRepo: "main"
        case .quick: "quick"
        }
    }
}

public enum InboxFilter: String, CaseIterable, Identifiable, Sendable {
    case all
    case active
    case ready

    public var id: String { rawValue }
}

public enum DetailTab: String, CaseIterable, Identifiable, Sendable {
    case chat
    case diff

    public var id: String { rawValue }
}

public enum AppThemeMode: String, CaseIterable, Identifiable, Codable, Sendable {
    case system
    case light
    case dark

    public var id: String { rawValue }

    public var title: String {
        switch self {
        case .system: "跟随系统"
        case .light: "浅色"
        case .dark: "深色"
        }
    }

    public func localizedTitle(_ l10n: MyCodeL10n) -> String {
        switch self {
        case .system: l10n.t("theme.system")
        case .light: l10n.t("theme.light")
        case .dark: l10n.t("theme.dark")
        }
    }
}

public enum PushChannel: String, CaseIterable, Identifiable, Codable, Sendable {
    case apnsDirect
    case bark
    case ntfy

    public var id: String { rawValue }

    public var title: String {
        switch self {
        case .apnsDirect: "APNs 直连"
        case .bark: "Bark"
        case .ntfy: "ntfy"
        }
    }

    public func localizedTitle(_ l10n: MyCodeL10n) -> String {
        switch self {
        case .apnsDirect: l10n.t("push.apns")
        case .bark: l10n.t("push.bark")
        case .ntfy: l10n.t("push.ntfy")
        }
    }
}

public struct PlanStep: Identifiable, Hashable, Codable, Sendable {
    public enum Status: String, Codable, Hashable, Sendable {
        case pending
        case inProgress
        case done
    }

    public let id: String
    public var title: String
    public var status: Status

    public init(id: String = UUID().uuidString, title: String, status: Status) {
        self.id = id
        self.title = title
        self.status = status
    }
}

public struct ToolCallRecord: Identifiable, Hashable, Codable, Sendable {
    public enum Kind: String, Codable, Hashable, Sendable {
        case read
        case edit
        case command
        case reasoning
        case status
    }

    public let id: String
    public var kind: Kind
    public var label: String
    public var durationText: String
    public var isRunning: Bool
    public var output: String
    public var failed: Bool?
    public var hookName: String?

    public init(
        id: String = UUID().uuidString,
        kind: Kind,
        label: String,
        durationText: String,
        isRunning: Bool = false,
        output: String,
        failed: Bool? = nil,
        hookName: String? = nil
    ) {
        self.id = id
        self.kind = kind
        self.label = label
        self.durationText = durationText
        self.isRunning = isRunning
        self.output = output
        self.failed = failed
        self.hookName = hookName
    }
}

public struct ApprovalGate: Identifiable, Hashable, Codable, Sendable {
    public let id: String
    public let threadID: String
    public var repoName: String
    public var branch: String
    public var worktreeRelativePath: String
    public var provider: AgentProvider
    public var toolName: String
    public var command: String
    public var timestampText: String
    public var decision: ApprovalDecision?

    public var isPending: Bool { decision == nil }
}

public struct DiffLine: Identifiable, Hashable, Codable, Sendable {
    public enum Kind: String, Codable, Hashable, Sendable {
        case context
        case addition
        case deletion
    }

    public let id: String
    public let kind: Kind
    public let lineNumber: Int
    public let text: String

    public init(id: String = UUID().uuidString, kind: Kind, lineNumber: Int, text: String) {
        self.id = id
        self.kind = kind
        self.lineNumber = lineNumber
        self.text = text
    }
}

public struct DiffFile: Identifiable, Hashable, Codable, Sendable {
    public let id: String
    public let name: String
    public let path: String
    public let changeKind: String // "M", "A", "D"
    public let added: Int
    public let deleted: Int
    public let hunkHeader: String
    public let lines: [DiffLine]
}

public struct AgentQuestionnaire: Identifiable, Hashable, Codable, Sendable {
    public let id: String
    public let items: [AgentQuestion]
    public let can_cancel: Bool
    public let async: Bool?
    public let before_text: String?
    public let after_text: String?

    func canSubmit(_ answers: [AgentQuestionAnswer]) -> Bool {
        let answered = answers.map { !$0.selected.isEmpty || !$0.other.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty }
        return answers.count == items.count && answered.contains(true) && zip(items, answered).allSatisfy { !$0.0.required || $0.1 }
    }
}

public struct AgentQuestion: Hashable, Codable, Sendable {
    public struct Option: Hashable, Codable, Sendable {
        public let label: String
        public let description: String
        public let recommended: Bool
    }

    public let prompt: String
    public let options: [Option]?
    public let multi_select: Bool
    public let has_other: Bool
    public let required: Bool
    public let is_secret: Bool?
}

public struct AgentQuestionAnswer: Hashable, Sendable {
    var selected: [Int] = []
    var other: String = ""
}

public struct ChatImage: Identifiable, Hashable, Codable, Sendable {
    public let id: String
    public let alt: String
    public let url: URL?
    public let markdown: String?
}

public struct ChatTurn: Identifiable, Hashable, Codable, Sendable {
    public enum Role: String, Codable, Hashable, Sendable {
        case user
        case assistant
    }

    public let id: String
    public let role: Role
    public var text: String
    public var attachedSummary: String?
    public var reasoningDuration: String?
    public var reasoningSteps: [String]
    public var planSteps: [PlanStep]
    public var tools: [ToolCallRecord]
    public var isStreaming: Bool
    public var questions: [AgentQuestionnaire]?
    public var changedFiles: [DiffFile]?
    public var images: [ChatImage]?
    public var timeline: [ChatTimelineEntry]?

    var assistantProse: String { questions?.first?.before_text ?? text }

    public init(
        id: String = UUID().uuidString,
        role: Role,
        text: String,
        attachedSummary: String? = nil,
        reasoningDuration: String? = nil,
        reasoningSteps: [String] = [],
        planSteps: [PlanStep] = [],
        tools: [ToolCallRecord] = [],
        isStreaming: Bool = false,
        questions: [AgentQuestionnaire]? = nil,
        timeline: [ChatTimelineEntry]? = nil,
        images: [ChatImage]? = nil,
        changedFiles: [DiffFile]? = nil
    ) {
        self.id = id
        self.role = role
        self.text = text
        self.attachedSummary = attachedSummary
        self.reasoningDuration = reasoningDuration
        self.reasoningSteps = reasoningSteps
        self.planSteps = planSteps
        self.tools = tools
        self.isStreaming = isStreaming
        self.questions = questions
        self.timeline = timeline
        self.images = images
        self.changedFiles = changedFiles
    }
}

enum QueueAction: String, CaseIterable {
    case promote
    case send
    case remove

    func label(isRunning: Bool) -> String {
        switch self {
        case .promote: "chat.queuePromote"
        case .send: isRunning ? "chat.queueSteerNow" : "chat.queueSendNow"
        case .remove: "chat.queueRemove"
        }
    }
}

public struct AgentThread: Identifiable, Hashable, Codable, Sendable {
    public let id: String
    public var title: String
    public var snippet: String
    public var repoName: String
    public var branch: String
    public var baseBranch: String
    public var workspace: String = "worktree"
    public var provider: AgentProvider
    public var model: String
    public var modelID: String = ""
    public var effort: String = ""
    public var hostPermissionMode: String? = nil
    public var status: ThreadStatus
    public var timeLabel: String
    public var added: Int
    public var deleted: Int
    public var prNumber: String?
    public var messages: [ChatTurn]
    public var diffs: [DiffFile]
    public var queuedMessages: [ChatTurn]? = nil
    public var canManageQueue: Bool? = nil
    public var unread: Bool? = nil

    var hasPendingQuestion: Bool {
        messages.last.map { $0.isStreaming && $0.questions?.contains { $0.async != true } == true } ?? false
    }
}

public enum HostConnectionState: Equatable, Sendable {
    case disconnected
    case live
    case reconnecting
    case offline
}

public struct HostProfile: Identifiable, Hashable, Codable, Sendable {
    public let id: String
    public var name: String
    public var tailscaleHost: String
    public var latencyMs: Int
    public var isOnline: Bool
    public var sseConnected: Bool
    public var version: String
    public var latencyHistory: [Double]
}

public struct HostRepo: Identifiable, Hashable, Codable, Sendable {
    public let id: String
    public var name: String
    public var path: String
    public var baseBranch: String
    public var branches: [String]
}

public struct HostModelOption: Identifiable, Hashable, Codable, Sendable {
    public let id: String
    public var label: String
    public var defaultEffort: String
    public var efforts: [String]

    public init(id: String, label: String, defaultEffort: String = "", efforts: [String] = []) {
        self.id = id
        self.label = label
        self.defaultEffort = defaultEffort
        self.efforts = efforts
    }
}

public struct HostAgent: Identifiable, Hashable, Codable, Sendable {
    public let id: String
    public var provider: AgentProvider
    public var name: String
    public var label: String
    public var enabled: Bool
    public var installed: Bool
    public var defaultModel: String
    public var models: [HostModelOption] = []
    public var permissions: [PermissionMode]? = nil
}

public struct HostDirEntry: Identifiable, Hashable, Codable, Sendable {
    public var id: String { path }
    public let name: String
    public let path: String
    public let isGitRepo: Bool
}

public struct HostDirListing: Hashable, Codable, Sendable {
    public let currentPath: String
    public let parentPath: String?
    public let isGitRepo: Bool
    public let entries: [HostDirEntry]
}

public struct ComposerChip: Identifiable, Hashable, Sendable {
    public enum Kind: Hashable, Sendable {
        case file
        case image
    }

    public let id: String
    public let label: String
    public let kind: Kind
    public let attachmentData: Data?
    let attachmentThreadID: String?

    public init(id: String = UUID().uuidString, label: String, kind: Kind) {
        self.init(id: id, label: label, kind: kind, attachmentData: nil, attachmentThreadID: nil)
    }

    init(id: String = UUID().uuidString, label: String, kind: Kind, attachmentData: Data?, attachmentThreadID: String?) {
        self.id = id
        self.label = label
        self.kind = kind
        self.attachmentData = attachmentData
        self.attachmentThreadID = attachmentThreadID
    }

    static let maxAttachmentBytes = 10 * 1024 * 1024

    var summaryLabel: String {
        kind == .file && attachmentData == nil ? "@\(label)" : "[\(label)]"
    }
}

public struct ToastBanner: Equatable, Sendable {
    public let id: UUID
    public let title: String
    public let subtitle: String
    public let targetThreadID: String?

    public init(title: String, subtitle: String, targetThreadID: String? = nil) {
        self.id = UUID()
        self.title = title
        self.subtitle = subtitle
        self.targetThreadID = targetThreadID
    }
}

public struct NewTaskDraft: Sendable {
    public var repoName: String
    public var repoPath: String
    public var workspaceMode: WorkspaceMode
    public var baseBranch: String
    public var provider: AgentProvider
    public var prompt: String
    public var permissionMode: PermissionMode
    public var model: HostModelOption?

    public init(
        repoName: String = "",
        repoPath: String = "",
        workspaceMode: WorkspaceMode = .worktree,
        baseBranch: String = "main",
        provider: AgentProvider = .claude,
        prompt: String = "",
        permissionMode: PermissionMode = .host,
        model: HostModelOption? = nil
    ) {
        self.model = model
        self.repoName = repoName
        self.repoPath = repoPath
        self.workspaceMode = workspaceMode
        self.baseBranch = baseBranch
        self.provider = provider
        self.prompt = prompt
        self.permissionMode = permissionMode
    }
}

public struct PairedDeviceInfo: Identifiable, Hashable, Sendable {
    public let id: String
    public let name: String
    public let pairedAtText: String
    public let lastSeenText: String
    public let isCurrentDevice: Bool

    public init(
        id: String,
        name: String,
        pairedAtText: String,
        lastSeenText: String,
        isCurrentDevice: Bool = false
    ) {
        self.id = id
        self.name = name
        self.pairedAtText = pairedAtText
        self.lastSeenText = lastSeenText
        self.isCurrentDevice = isCurrentDevice
    }
}

extension Array where Element == ToolCallRecord {
    func groupedHookRuns() -> [[ToolCallRecord]] {
        var rows: [[ToolCallRecord]] = []
        for tool in self {
            if tool.kind == .status, let name = tool.hookName, !name.isEmpty,
               let previous = rows.last?.last, previous.kind == .status, previous.hookName == name {
                rows[rows.count - 1].append(tool)
            } else {
                rows.append([tool])
            }
        }
        return rows
    }
}
