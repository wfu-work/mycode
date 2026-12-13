package com.xiaoxi.mycode.model

import java.util.UUID
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

enum class AgentProvider(
    val apiId: String,
    val displayName: String,
    val defaultModel: String,
    val isMonochrome: Boolean
) {
    CLAUDE("claude", "Claude", "Claude Code", false),
    CODEX("codex", "Codex", "Codex", true),
    ANTIGRAVITY("antigravity", "Antigravity", "Antigravity", false),
    OPENCODE("opencode", "OpenCode", "OpenCode", true),
    HERMES("hermes", "Hermes", "Hermes", true),
    ZCODE("zcode", "ZCode", "ZCode", true),
    PI("pi", "Pi", "Pi", true),
    GROK("grok", "Grok Build", "Grok Build", true),
    MIMOCODE("mimocode", "MiMo Code", "MiMo Code", true),
    KIMI("kimi", "Kimi", "Kimi Code", true),
    DSH("dsh", "DSH", "DeepSeek Harness", true),
    DROID("droid", "Droid", "Factory Droid", true),
    OH_MY_PI("ohmypi", "Oh My Pi", "Oh My Pi", true),
    CODEBUDDY("codebuddy", "CodeBuddy", "CodeBuddy", true),
    CURSOR("cursor", "Cursor Agent", "Cursor Agent", true),
    COPILOT("copilot", "GitHub Copilot CLI", "GitHub Copilot CLI", true),
    QWEN("qwen", "Qwen Code", "Qwen Code", true),
    KIRO("kiro", "Kiro", "Kiro", true),
    CLINE("cline", "Cline", "Cline", true);

    companion object {
        fun fromApiId(raw: String): AgentProvider = when (raw.lowercase().trim()) {
            "claude", "claude_code" -> CLAUDE
            "codex" -> CODEX
            "antigravity", "agy" -> ANTIGRAVITY
            "opencode" -> OPENCODE
            "hermes" -> HERMES
            "zcode" -> ZCODE
            "pi" -> PI
            "grok" -> GROK
            "mimocode" -> MIMOCODE
            "kimi", "kimi-code", "kimicode" -> KIMI
            "dsh", "deepseek", "deepseek-harness" -> DSH
            "droid", "factory", "factory-droid", "factorydroid" -> DROID
            "ohmypi", "oh-my-pi", "oh my pi", "omp" -> OH_MY_PI
            "codebuddy", "codebuddy-code", "cbc" -> CODEBUDDY
            "cursor", "cursor-agent", "cursor agent" -> CURSOR
            "copilot", "github copilot", "github copilot cli", "github-copilot" -> COPILOT
            "qwen", "qwen code", "qwen-code", "qwencode" -> QWEN
            "kiro", "kiro-cli", "kiro cli" -> KIRO
            "cline" -> CLINE
            else -> CLAUDE
        }
    }
}

enum class ThreadStatus {
    WAITING,
    RUNNING,
    READY;

    companion object {
        fun fromApi(raw: String): ThreadStatus = when (raw.lowercase().trim()) {
            "waiting" -> WAITING
            "running" -> RUNNING
            else -> READY
        }
    }
}

enum class ApprovalDecision(val wireValue: String) {
    APPROVED("approved"),
    ALWAYS_ALLOWED("always_allowed"),
    DENIED("denied");

    companion object {
        fun fromApi(raw: String?): ApprovalDecision? = when (raw?.lowercase()?.trim()) {
            "approved" -> APPROVED
            "always_allowed", "always" -> ALWAYS_ALLOWED
            "denied" -> DENIED
            else -> null
        }
    }
}

@ConsistentCopyVisibility
data class PermissionMode private constructor(
    val key: String,
    val wireValue: String,
    val i18nKey: String? = null,
    val label: String = key
) {
    companion object {
        val HOST = PermissionMode("host", "", "perm.host")
        val ASK = PermissionMode("ask", "ask", "perm.ask")
        val AUTO_EDIT = PermissionMode("autoEdit", "auto_edit", "perm.autoEdit")
        val PLAN_ONLY = PermissionMode("planOnly", "plan_only", "perm.planOnly")
        val entries = listOf(HOST, ASK, AUTO_EDIT, PLAN_ONLY)

        fun fromKey(raw: String?): PermissionMode = entries.firstOrNull { it.key == raw } ?: HOST
        fun native(id: String, label: String): PermissionMode = PermissionMode(id, id, label = label)
    }
}

enum class WorkspaceMode(val apiValue: String, val i18nKey: String) {
    WORKTREE("worktree", "ws.worktree"),
    MAIN_REPO("main", "ws.mainRepo"),
    QUICK("quick", "ws.quick")
}

enum class InboxFilter { ALL, ACTIVE, READY }

enum class DetailTab { CHAT, DIFF }

enum class RootTab(val i18nKey: String) {
    INBOX("tab.inbox"),
    PROJECTS("tab.projects"),
    HOST("tab.host")
}

enum class AppThemeMode(val key: String, val i18nKey: String) {
    SYSTEM("system", "theme.system"),
    LIGHT("light", "theme.light"),
    DARK("dark", "theme.dark");

    companion object {
        fun fromKey(raw: String?): AppThemeMode = entries.firstOrNull { it.key == raw } ?: SYSTEM
    }
}

enum class AppLanguage(val tag: String, val nativeName: String) {
    SYSTEM("system", "System"),
    EN("en", "English"),
    ZH_HANS("zh-Hans", "简体中文"),
    ZH_HANT("zh-Hant", "繁體中文"),
    JA("ja", "日本語"),
    KO("ko", "한국어"),
    DE("de", "Deutsch"),
    ES("es", "Español"),
    FR("fr", "Français");

    companion object {
        val bundledLocales: List<AppLanguage> = entries.filter { it != SYSTEM }
        fun fromTag(raw: String?): AppLanguage = entries.firstOrNull { it.tag == raw } ?: SYSTEM
    }
}

enum class HostConnectionState {
    DISCONNECTED,
    LIVE,
    RECONNECTING,
    OFFLINE
}

data class PairedHostCredentials(
    val baseURL: String,
    val token: String,
    val deviceID: String,
    val hostName: String
)

data class HostProfile(
    val id: String,
    val name: String,
    val tailscaleHost: String,
    val latencyMs: Int,
    val isOnline: Boolean,
    val sseConnected: Boolean,
    val version: String,
    val latencyHistory: List<Double>
)

data class HostRepo(
    val id: String,
    val name: String,
    val path: String,
    val baseBranch: String = "main",
    val branches: List<String> = emptyList()
)

data class HostModelOption(
    val id: String,
    val label: String,
    val defaultEffort: String = "",
    val efforts: List<String> = emptyList()
)

data class HostAgent(
    val id: String,
    val provider: AgentProvider,
    val name: String,
    val label: String,
    val enabled: Boolean,
    val installed: Boolean,
    val defaultModel: String,
    val models: List<HostModelOption> = emptyList(),
    val permissions: List<PermissionMode>? = null
)

data class HostDirEntry(
    val name: String,
    val path: String,
    val isGitRepo: Boolean
)

data class HostDirListing(
    val currentPath: String,
    val parentPath: String,
    val isGitRepo: Boolean,
    val entries: List<HostDirEntry>
)

data class PlanStep(
    val id: String = UUID.randomUUID().toString(),
    val title: String,
    val status: Status
) {
    enum class Status { PENDING, IN_PROGRESS, DONE }
}

data class ToolCallRecord(
    val id: String = UUID.randomUUID().toString(),
    val kind: Kind,
    val label: String,
    val durationText: String,
    val isRunning: Boolean = false,
    val output: String = "",
    val failed: Boolean = false,
    val hookName: String? = null
) {
    enum class Kind { READ, EDIT, COMMAND, REASONING, STATUS }
}

sealed interface ChatTimelineEntry {
    val id: String

    data class Text(override val id: String, val text: String) : ChatTimelineEntry
    data class Activity(override val id: String, val tools: List<ToolCallRecord>) : ChatTimelineEntry
    data class Question(override val id: String, val questionId: String) : ChatTimelineEntry
}

@Serializable
data class AgentQuestionnaire(
    val id: String,
    val items: List<AgentQuestion>,
    @SerialName("can_cancel") val canCancel: Boolean,
    @SerialName("before_text") val beforeText: String? = null,
    @SerialName("after_text") val afterText: String? = null,
    @SerialName("async") val isAsync: Boolean = false
) {
    fun canSubmit(answers: List<AgentQuestionAnswer>): Boolean {
        val answered = answers.map { it.selected.isNotEmpty() || it.other.isNotBlank() }
        return answers.size == items.size && answered.any { it } && items.zip(answered).all { (item, hasAnswer) ->
            !item.required || hasAnswer
        }
    }
}

@Serializable
data class AgentQuestion(
    val prompt: String,
    val options: List<Option>? = null,
    @SerialName("multi_select") val multiSelect: Boolean,
    @SerialName("has_other") val hasOther: Boolean,
    val required: Boolean,
    @SerialName("is_secret") val isSecret: Boolean = false
) {
    @Serializable
    data class Option(val label: String, val description: String, val recommended: Boolean)
}

@Serializable
data class AgentQuestionAnswer(val selected: List<Int> = emptyList(), val other: String = "")

@Serializable
data class ChatImage(
    val id: String,
    val alt: String,
    val url: String? = null,
    val markdown: String? = null
)

data class ChatTurn(
    val id: String = UUID.randomUUID().toString(),
    val role: Role,
    val text: String,
    val attachedSummary: String? = null,
    val reasoningDuration: String? = null,
    val reasoningSteps: List<String> = emptyList(),
    val planSteps: List<PlanStep> = emptyList(),
    val tools: List<ToolCallRecord> = emptyList(),
    val isStreaming: Boolean = false,
    val questions: List<AgentQuestionnaire> = emptyList(),
    val timeline: List<ChatTimelineEntry> = emptyList(),
    val images: List<ChatImage> = emptyList(),
    val changedFiles: List<DiffFile> = emptyList()
) {
    val assistantProse: String
        get() = if (timeline.isEmpty()) questions.firstOrNull()?.beforeText ?: text else ""

    val unplacedQuestions: List<AgentQuestionnaire>
        get() {
            val placed = timeline.filterIsInstance<ChatTimelineEntry.Question>().mapTo(mutableSetOf()) { it.questionId }
            return questions.filterNot { it.id in placed }
        }

    val pendingTimelineQuestionId: String?
        get() {
            if (!isStreaming) return null
            val pendingId = questions.lastOrNull()?.id ?: return null
            return pendingId.takeIf { timeline.any { it is ChatTimelineEntry.Question && it.questionId == pendingId } }
        }

    private val latestActivityId = timeline.lastOrNull { it is ChatTimelineEntry.Activity && it.tools.isNotEmpty() }?.id

    // Recompute the default from each snapshot so only an explicit toggle survives a new group.
    fun isActivityExpanded(activityId: String, overrides: Map<Pair<String, String>, Boolean>): Boolean =
        overrides[id to activityId] ?: (activityId == latestActivityId)

    enum class Role { USER, ASSISTANT }
}

data class DiffLine(
    val id: String = UUID.randomUUID().toString(),
    val kind: Kind,
    val lineNumber: Int,
    val text: String
) {
    enum class Kind { CONTEXT, ADDITION, DELETION }
}

data class DiffFile(
    val id: String,
    val name: String,
    val path: String,
    val changeKind: String,
    val added: Int,
    val deleted: Int,
    val hunkHeader: String,
    val lines: List<DiffLine>
)

internal enum class QueueAction(val wireValue: String) {
    PROMOTE("promote"),
    SEND("send"),
    REMOVE("remove");

    fun label(isRunning: Boolean): String = when (this) {
        PROMOTE -> "chat.queuePromote"
        SEND -> if (isRunning) "chat.queueSteerNow" else "chat.queueSendNow"
        REMOVE -> "chat.queueRemove"
    }
}

data class AgentThread(
    val id: String,
    val title: String,
    val snippet: String,
    val repoName: String,
    val branch: String,
    val baseBranch: String,
    val workspace: String = "worktree",
    val provider: AgentProvider,
    val modelID: String = "",
    val model: String,
    val effort: String = "",
    val hostPermissionMode: String? = null,
    val status: ThreadStatus,
    val timeLabel: String,
    val added: Int,
    val deleted: Int,
    val prNumber: String? = null,
    val messages: List<ChatTurn> = emptyList(),
    val diffs: List<DiffFile> = emptyList(),
    val queuedMessages: List<ChatTurn>? = null,
    val canManageQueue: Boolean = false,
    val unread: Boolean = false
) {
    val hasPendingQuestion: Boolean
        get() = messages.lastOrNull()?.let { it.isStreaming && it.questions.any { question -> !question.isAsync } } == true
}

data class ApprovalGate(
    val id: String,
    val threadID: String,
    val repoName: String,
    val branch: String,
    val worktreeRelativePath: String,
    val provider: AgentProvider,
    val toolName: String,
    val command: String,
    val timestampText: String,
    val decision: ApprovalDecision? = null
) {
    val isPending: Boolean get() = decision == null
}

data class ComposerChip(
    val id: String = UUID.randomUUID().toString(),
    val label: String,
    val kind: Kind,
    val attachmentData: ByteArray? = null,
    val attachmentThreadId: String? = null
) {
    enum class Kind { FILE, IMAGE }

    val summaryLabel: String
        get() = if (kind == Kind.FILE && attachmentData == null) "@$label" else "[$label]"

    companion object {
        const val MAX_ATTACHMENT_BYTES = 10 * 1024 * 1024
    }
}

data class ToastBanner(
    val id: String = UUID.randomUUID().toString(),
    val title: String,
    val subtitle: String,
    val targetThreadID: String? = null
)

data class NewTaskDraft(
    val repoName: String = "",
    val repoPath: String = "",
    val workspaceMode: WorkspaceMode = WorkspaceMode.WORKTREE,
    val baseBranch: String = "main",
    val provider: AgentProvider = AgentProvider.CLAUDE,
    val prompt: String = "",
    val permissionMode: PermissionMode = PermissionMode.HOST,
    val model: HostModelOption? = null
)

data class PairedDeviceInfo(
    val id: String,
    val name: String,
    val pairedAtText: String,
    val lastSeenText: String,
    val isCurrentDevice: Boolean = false
)

internal fun List<ToolCallRecord>.groupedHookRuns(): List<List<ToolCallRecord>> {
    val rows = mutableListOf<MutableList<ToolCallRecord>>()
    for (tool in this) {
        val previous = rows.lastOrNull()?.last()
        if (tool.kind == ToolCallRecord.Kind.STATUS && !tool.hookName.isNullOrEmpty() &&
            previous?.kind == ToolCallRecord.Kind.STATUS && previous.hookName == tool.hookName
        ) {
            rows.last().add(tool)
        } else {
            rows.add(mutableListOf(tool))
        }
    }
    return rows
}
