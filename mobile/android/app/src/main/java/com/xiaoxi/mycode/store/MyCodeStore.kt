package com.xiaoxi.mycode.store

import android.os.Build
import com.xiaoxi.mycode.data.*
import com.xiaoxi.mycode.i18n.MyCodeL10n
import com.xiaoxi.mycode.model.*
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import java.util.UUID

data class MyCodeUiState(
    val isLiveMode: Boolean = false,
    val isSyncing: Boolean = false,
    val isPairingInProgress: Boolean = false,
    val pairingErrorMessage: String? = null,

    val activeTab: RootTab = RootTab.INBOX,
    val activeThreadId: String? = null,
    val detailTab: DetailTab = DetailTab.CHAT,
    val inboxFilter: InboxFilter = InboxFilter.ALL,

    val host: HostProfile? = null,
    val repos: List<HostRepo> = emptyList(),
    val agents: List<HostAgent> = emptyList(),
    val threads: List<AgentThread> = emptyList(),
    val approvals: List<ApprovalGate> = emptyList(),
    val pairedDevices: List<PairedDeviceInfo> = emptyList(),

    val composerText: String = "",
    val composerChips: List<ComposerChip> = emptyList(),
    val sendingAttachmentThreadIds: Set<String> = emptySet(),
    val permissionMode: PermissionMode = PermissionMode.HOST,
    val threadPermissionOverrides: Map<String, String> = emptyMap(),
    val taskPermissions: Map<AgentProvider, String> = emptyMap(),
    val diffWrapLines: Boolean = true,
    val selectedDiffFileIdByThread: Map<String, String> = emptyMap(),

    val showNewTaskSheet: Boolean = false,
    val showQRPairingSheet: Boolean = false,
    val toast: ToastBanner? = null,

    val themeMode: AppThemeMode = AppThemeMode.SYSTEM,
    val language: AppLanguage = AppLanguage.SYSTEM,
    val notifyApprovals: Boolean = true,
    val requireBiometrics: Boolean = true,

    val appVersion: String = "0.1.0",
    val updateState: AppUpdateState = AppUpdateState.Idle
) {
    val connectionState: HostConnectionState
        get() {
            val h = host ?: return HostConnectionState.DISCONNECTED
            if (!isLiveMode) return HostConnectionState.DISCONNECTED
            if (!h.isOnline) return HostConnectionState.OFFLINE
            return if (h.sseConnected) HostConnectionState.LIVE else HostConnectionState.RECONNECTING
        }

    val pendingApprovals: List<ApprovalGate>
        get() = approvals.filter { it.isPending }

    val runningThreadCount: Int
        get() = threads.count { it.status == ThreadStatus.RUNNING || it.status == ThreadStatus.WAITING }

    val readyThreadCount: Int
        get() = threads.count { it.status == ThreadStatus.READY }

    val filteredActiveThreads: List<AgentThread>
        get() = if (inboxFilter == InboxFilter.READY) emptyList()
        else threads.filter { it.status == ThreadStatus.WAITING || it.status == ThreadStatus.RUNNING }

    val filteredReadyThreads: List<AgentThread>
        get() = if (inboxFilter == InboxFilter.ACTIVE) emptyList()
        else threads.filter { it.status == ThreadStatus.READY }

    val enabledAgents: List<HostAgent>
        get() {
            val en = agents.filter { it.enabled }
            if (en.isNotEmpty()) return en
            if (agents.isNotEmpty()) return agents
            return AgentProvider.entries.map { p ->
                HostAgent(p.apiId, p, p.displayName, p.displayName, true, false, p.defaultModel)
            }
        }

    fun chipsFor(threadId: String): List<ComposerChip> =
        composerChips.filter { it.attachmentThreadId == null || it.attachmentThreadId == threadId }

    fun permissionChoices(provider: AgentProvider, legacy: Boolean = false): List<PermissionMode> {
        val choices = agents.firstOrNull { it.provider == provider }?.permissions
        if (choices != null) return listOf(PermissionMode.HOST) + choices
        // Older hosts only understand the legacy composer options.
        return if (legacy) PermissionMode.entries else listOf(PermissionMode.HOST)
    }

    fun permissionSelection(provider: AgentProvider): PermissionMode {
        val choices = permissionChoices(provider)
        return choices.firstOrNull { it.key == taskPermissions[provider] } ?: PermissionMode.HOST
    }

    fun composerPermission(thread: AgentThread): PermissionMode {
        val choices = permissionChoices(thread.provider, legacy = true)
        if (choices == PermissionMode.entries) return permissionMode
        val override = threadPermissionOverrides[thread.id]
        return choices.firstOrNull { it.key == override } ?: PermissionMode.HOST
    }

    fun thread(id: String): AgentThread? = threads.firstOrNull { it.id == id }

    fun approvalsFor(threadId: String): List<ApprovalGate> = approvals.filter { it.threadID == threadId }

    fun modelsFor(provider: AgentProvider): List<HostModelOption> {
        val m = agents.firstOrNull { it.provider == provider }?.models
        return if (!m.isNullOrEmpty()) m else listOf(HostModelOption("", "Default (CLI)"))
    }

    fun selectedDiffFile(thread: AgentThread): DiffFile? {
        val saved = selectedDiffFileIdByThread[thread.id]
        return thread.diffs.firstOrNull { it.id == saved } ?: thread.diffs.firstOrNull()
    }
}

class MyCodeStore(
    private var client: MyCodeBackendClient? = null,
    private val prefs: MyCodePrefsStore = InMemoryPrefsStore(),
    private val authenticator: MyCodeBiometricAuthenticator,
    private val notifier: MyCodeNotifier = NoOpNotifier(),
    private val updater: MyCodeAppUpdater = MyCodeAppUpdater(),
    private val appVersion: String = "0.1.0",
    private val updatesDirProvider: () -> java.io.File = { java.io.File(System.getProperty("java.io.tmpdir"), "mycode-updates") },
    private val l10nFactory: (AppLanguage) -> MyCodeL10n,
    private val scope: CoroutineScope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
) {
    internal suspend fun fetchMessageImage(threadID: String, messageID: String, image: ChatImage): ByteArray? =
        (client as? LiveMyCodeServeClient)?.fetchMessageImage(threadID, messageID, image)

    private var liveClient: LiveMyCodeServeClient? = null
    private var sseJob: Job? = null
    private var sseSyncJob: Job? = null
    private var toastJob: Job? = null
    private var lastEventSeq: Long = 0L

    var inForeground = false
    @Volatile private var pendingThreadSync = false
    @Volatile private var pendingSnapshotSync = false
    @Volatile private var pendingDiffSync = false
    private val pendingAckThreadIds = java.util.Collections.synchronizedSet(mutableSetOf<String>())
    private val notifiedApprovalIds = mutableSetOf<String>()
    private val json = Json { ignoreUnknownKeys = true }

    private val _state = MutableStateFlow(
        MyCodeUiState(
            isLiveMode = client != null,
            themeMode = prefs.themeMode,
            language = prefs.language,
            notifyApprovals = prefs.notifyApprovals,
            requireBiometrics = prefs.requireBiometrics,
            permissionMode = prefs.permissionMode,
            taskPermissions = AgentProvider.entries.mapNotNull { provider ->
                prefs.taskPermission(provider)?.let { provider to it }
            }.toMap(),
            appVersion = appVersion
        )
    )
    val state: StateFlow<MyCodeUiState> = _state.asStateFlow()

    val l10n: MyCodeL10n
        get() = l10nFactory(_state.value.language)

    suspend fun bootstrap() {
        if (client == null) {
            val saved = prefs.loadCredentials()
            if (saved != null) {
                runCatching { LiveMyCodeServeClient(saved) }.getOrNull()?.let { attachLiveClient(it) }
            }
        }
        if (client != null) {
            refreshSnapshot(silent = true, forceDiffs = false)
            refreshDevices()
        }
    }

    private fun attachLiveClient(live: LiveMyCodeServeClient) {
        liveClient = live
        client = live
        _state.update { it.copy(isLiveMode = true) }
        startSSELoop(live)
    }

    suspend fun refreshSnapshot(silent: Boolean = false, forceDiffs: Boolean = false) {
        val activeClient = client ?: return
        _state.update { it.copy(isSyncing = true) }
        try {
            val snap = activeClient.fetchSnapshot(refreshDiffs = forceDiffs)
            _state.update { cur ->
                val history = cur.host?.latencyHistory.orEmpty().toMutableList()
                if (history.size >= 10) history.removeAt(0)
                history.add(snap.host.latencyMs.toDouble())
                val updatedHost = snap.host.copy(
                    latencyHistory = history,
                    sseConnected = if (liveClient != null) (cur.host?.sseConnected ?: false) else snap.host.sseConnected
                )
                val existingById = cur.threads.associateBy { it.id }
                val mergedThreads = snap.threads.map { incoming ->
                    val prev = existingById[incoming.id]
                    if (prev != null) {
                        incoming.copy(
                            messages = if (incoming.messages.isEmpty()) prev.messages else incoming.messages,
                            queuedMessages = incoming.queuedMessages ?: prev.queuedMessages,
                            diffs = if (incoming.diffs.all { it.lines.isEmpty() } && prev.diffs.isNotEmpty()) prev.diffs else incoming.diffs
                        )
                    } else incoming
                }
                cur.copy(
                    isSyncing = false,
                    host = updatedHost,
                    repos = snap.repos,
                    agents = snap.agents,
                    threads = mergedThreads,
                    approvals = snap.approvals
                )
            }
            if (!silent) {
                val h = _state.value.host
                if (h != null) {
                    showToast(l10n.t("toast.syncedTitle"), "${h.name} · ${h.latencyMs}ms")
                }
            }
        } catch (_: MyCodeRemoteException.Unauthorized) {
            _state.update { cur ->
                cur.copy(
                    isSyncing = false,
                    host = cur.host?.copy(isOnline = false, sseConnected = false)
                )
            }
            showToast(l10n.t("toast.authExpiredTitle"), l10n.t("toast.authExpiredDesc"))
        } catch (_: Exception) {
            _state.update { cur ->
                cur.copy(
                    isSyncing = false,
                    host = cur.host?.copy(isOnline = false, sseConnected = false)
                )
            }
            if (!silent) {
                showToast(l10n.t("toast.connectFailTitle"), l10n.t("toast.connectFailDesc"))
            }
        }
    }

    suspend fun reconnectNow() {
        liveClient?.let { startSSELoop(it) }
        refreshSnapshot(silent = false)
        _state.value.activeThreadId?.let { loadThreadDetailIfLive(it) }
    }

    suspend fun onForegroundResume() {
        if (!_state.value.isLiveMode) return
        refreshSnapshot(silent = true)
        // Returning to an already-open thread clears background-generated unread markers.
        _state.value.activeThreadId?.let { loadThreadDetailIfLive(it, opened = true) }
    }

    private fun startSSELoop(live: LiveMyCodeServeClient) {
        sseJob?.cancel()
        sseJob = scope.launch {
            var backoffMs = 500L
            while (isActive) {
                try {
                    live.streamEvents(sinceSeq = lastEventSeq) {
                        _state.update { cur ->
                            cur.copy(host = cur.host?.copy(sseConnected = true, isOnline = true))
                        }
                    }.collect { frame ->
                        backoffMs = 500L
                        _state.update { cur ->
                            cur.copy(host = cur.host?.copy(sseConnected = true, isOnline = true))
                        }
                        if (frame.seq > lastEventSeq) lastEventSeq = frame.seq
                        handleSSEFrame(frame)
                    }
                    _state.update { cur -> cur.copy(host = cur.host?.copy(sseConnected = false)) }
                } catch (_: CancellationException) {
                    break
                } catch (_: Exception) {
                    _state.update { cur -> cur.copy(host = cur.host?.copy(sseConnected = false)) }
                }
                delay(backoffMs)
                backoffMs = (backoffMs * 2).coerceAtMost(5000L)
            }
        }
    }

    private fun handleSSEFrame(frame: MyCodeSSEFrame) {
        pendingThreadSync = true
        val isLightDelta = frame.event == "message.delta"
        if (!isLightDelta || _state.value.activeThreadId == null) {
            pendingSnapshotSync = true
        }
        if (frame.event == "diff.updated" || frame.event == "thread.finished" || frame.event == "resync_required") {
            pendingDiffSync = true
        }
        val finishedTid = if (frame.event == "thread.finished") extractSSEThreadId(frame.data) else null
        val isApprovalRequested = frame.event == "approval.requested"
        if (frame.event == "thread.finished" || frame.event == "approval.requested" || frame.event == "question.updated") {
            val eventTid = extractSSEThreadId(frame.data)
            if (eventTid != null && inForeground && _state.value.activeThreadId == eventTid) {
                // Track foreground completion/input events explicitly so a coalesced
                // refreshSnapshot updating thread.status first cannot suppress unread clearing.
                pendingAckThreadIds.add(eventTid)
            }
        }

        if (sseSyncJob?.isActive == true) return
        sseSyncJob = scope.launch {
            do {
                val needThread = pendingThreadSync
                val needSnap = pendingSnapshotSync
                val needDiffs = pendingDiffSync
                pendingThreadSync = false
                pendingSnapshotSync = false
                pendingDiffSync = false

                val openId = _state.value.activeThreadId
                if (needThread && openId != null) {
                    val ack = pendingAckThreadIds.remove(openId)
                    if (needDiffs) loadThreadDetailIfLive(openId, opened = ack)
                    else loadThreadMessagesOnlyIfLive(openId, opened = ack)
                }
                if (needSnap) {
                    refreshSnapshot(silent = true)
                }

                if (_state.value.notifyApprovals) {
                    if (isApprovalRequested) {
                        for (gate in _state.value.pendingApprovals) {
                            if (notifiedApprovalIds.add(gate.id)) {
                                notifier.notify(
                                    id = gate.id.hashCode(),
                                    title = "${gate.provider.displayName} · ${gate.toolName}",
                                    body = "$ ${gate.command}",
                                    threadId = gate.threadID
                                )
                            }
                        }
                    }
                    if (finishedTid != null && _state.value.activeThreadId != finishedTid) {
                        val th = _state.value.thread(finishedTid)
                        if (th != null) {
                            notifier.notify(
                                id = finishedTid.hashCode(),
                                title = l10n.tf("notif.finishedTitle", mapOf("title" to th.title)),
                                body = th.snippet.ifBlank { l10n.t("notif.finishedBody") },
                                threadId = finishedTid
                            )
                        }
                    }
                }

                if (pendingThreadSync || pendingSnapshotSync || pendingDiffSync) {
                    delay(50)
                }
            } while (isActive && (pendingThreadSync || pendingSnapshotSync || pendingDiffSync))
        }
    }

    private fun extractSSEThreadId(raw: String): String? = runCatching {
        val obj = json.parseToJsonElement(raw).jsonObject
        obj["thread_id"]?.jsonPrimitive?.content ?: obj["id"]?.jsonPrimitive?.content
    }.getOrNull()

    private suspend fun loadThreadMessagesOnlyIfLive(id: String, opened: Boolean = false) {
        val activeClient = client ?: return
        val full = runCatching { activeClient.fetchThread(id) }.getOrNull() ?: return
        val previousStatus = _state.value.thread(id)?.status
        _state.update { cur ->
            val updated = cur.threads.map { existing ->
                if (existing.id != id) existing
                else full.copy(
                    diffs = if (full.diffs.all { it.lines.isEmpty() } && existing.diffs.isNotEmpty()) existing.diffs else full.diffs
                )
            }
            cur.copy(threads = updated)
        }
        acknowledgeUnread(full, previousStatus, opened)
    }

    suspend fun loadThreadDetailIfLive(id: String, opened: Boolean = false) {
        val activeClient = client ?: return
        val full = runCatching { activeClient.fetchThread(id) }.getOrNull() ?: return
        val diffs = runCatching { activeClient.fetchThreadDiffs(id) }.getOrNull()
        val merged = if (diffs != null) {
            full.copy(
                diffs = diffs,
                added = diffs.sumOf { it.added },
                deleted = diffs.sumOf { it.deleted }
            )
        } else full
        val previousStatus = _state.value.thread(id)?.status
        _state.update { cur ->
            cur.copy(threads = cur.threads.map { if (it.id == id) merged else it })
        }
        acknowledgeUnread(merged, previousStatus, opened)
    }

    private suspend fun acknowledgeUnread(thread: AgentThread, previousStatus: ThreadStatus?, opened: Boolean = false) {
        val justFinished = previousStatus != null && previousStatus != ThreadStatus.READY && thread.status == ThreadStatus.READY
        if ((opened || justFinished) && thread.unread && inForeground && _state.value.activeThreadId == thread.id) {
            setThreadUnread(thread.id, false)
        }
    }

    // MARK: - Navigation & Deep Links

    fun setActiveTab(tab: RootTab) = _state.update { it.copy(activeTab = tab) }
    fun setInboxFilter(filter: InboxFilter) = _state.update { it.copy(inboxFilter = filter) }
    fun setDetailTab(tab: DetailTab) = _state.update { it.copy(detailTab = tab) }
    fun setShowNewTaskSheet(show: Boolean) = _state.update { it.copy(showNewTaskSheet = show) }
    fun setShowQRPairingSheet(show: Boolean) = _state.update { it.copy(showQRPairingSheet = show, pairingErrorMessage = if (show) null else it.pairingErrorMessage) }
    fun setComposerText(text: String) = _state.update { it.copy(composerText = text) }
    fun toggleDiffWrapLines() = _state.update { it.copy(diffWrapLines = !it.diffWrapLines) }
    fun selectDiffFile(threadId: String, fileId: String) = _state.update {
        it.copy(selectedDiffFileIdByThread = it.selectedDiffFileIdByThread + (threadId to fileId))
    }

    suspend fun setThreadUnread(id: String, unread: Boolean) {
        val previous = _state.value.thread(id)?.unread ?: false
        setThreadUnread(id, unread, rollbackTo = previous)
    }

    private suspend fun setThreadUnread(id: String, unread: Boolean, rollbackTo: Boolean) {
        val live = client as? LiveMyCodeServeClient ?: return
        _state.update { cur ->
            cur.copy(threads = cur.threads.map { if (it.id == id) it.copy(unread = unread) else it })
        }
        try {
            live.setThreadUnread(id, unread)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            _state.update { cur ->
                cur.copy(threads = cur.threads.map { if (it.id == id) it.copy(unread = rollbackTo) else it })
            }
            showToast(l10n.t("inbox.readStateFailed"), e.message.orEmpty())
        }
    }

    fun openThread(id: String, tab: DetailTab = DetailTab.CHAT) {
        val wasUnread = _state.value.isLiveMode && _state.value.thread(id)?.unread == true
        _state.update { cur ->
            cur.copy(
                activeThreadId = id,
                detailTab = tab,
                threads = if (wasUnread) {
                    cur.threads.map { if (it.id == id) it.copy(unread = false) else it }
                } else cur.threads
            )
        }
        if (_state.value.isLiveMode) {
            scope.launch {
                // Clear unread before fetching detail so quickly peeking and backing out
                // still marks the thread read and the subsequent fetch sees unread=false.
                if (wasUnread) {
                    setThreadUnread(id, false, rollbackTo = true)
                }
                loadThreadDetailIfLive(id, opened = true)
            }
        }
    }

    fun closeThread() {
        _state.update { it.copy(activeThreadId = null) }
    }

    fun handleDeepLink(rawUri: String) {
        if (!rawUri.startsWith("mycode://")) return
        when {
            rawUri.startsWith("mycode://pair") -> {
                _state.update { it.copy(activeTab = RootTab.HOST) }
                scope.launch { pairHost(rawUri) }
            }
            rawUri.startsWith("mycode://thread/") -> {
                val rest = rawUri.removePrefix("mycode://thread/")
                val tid = rest.substringBefore('?')
                val wantDiff = rest.contains("tab=diff")
                if (_state.value.thread(tid) != null) {
                    _state.update { it.copy(activeTab = RootTab.INBOX) }
                    openThread(tid, if (wantDiff) DetailTab.DIFF else DetailTab.CHAT)
                }
            }
            rawUri.startsWith("mycode://tab/") -> {
                val tabName = rawUri.removePrefix("mycode://tab/").substringBefore('?')
                val target = when (tabName) {
                    "projects" -> RootTab.PROJECTS
                    "host" -> RootTab.HOST
                    else -> RootTab.INBOX
                }
                _state.update { it.copy(activeThreadId = null, activeTab = target) }
            }
        }
    }

    // MARK: - Settings

    fun setThemeMode(mode: AppThemeMode) {
        prefs.themeMode = mode
        _state.update { it.copy(themeMode = mode) }
    }

    fun setLanguage(lang: AppLanguage) {
        prefs.language = lang
        _state.update { it.copy(language = lang) }
    }

    fun setNotifyApprovals(enabled: Boolean) {
        prefs.notifyApprovals = enabled
        _state.update { it.copy(notifyApprovals = enabled) }
    }

    fun setRequireBiometrics(enabled: Boolean) {
        prefs.requireBiometrics = enabled
        _state.update { it.copy(requireBiometrics = enabled) }
    }

    fun setPermissionMode(mode: PermissionMode) {
        prefs.permissionMode = mode
        _state.update { it.copy(permissionMode = mode) }
    }

    // MARK: - Directory & Repo Registration

    suspend fun listDirectory(path: String = ""): HostDirListing {
        val activeClient = client ?: throw MyCodeRemoteException.NotConnected()
        return activeClient.listDirectory(path)
    }

    suspend fun registerRepo(path: String): HostRepo {
        val activeClient = client ?: throw MyCodeRemoteException.NotConnected()
        val repo = activeClient.registerRepo(path)
        _state.update { cur ->
            if (cur.repos.any { it.path == repo.path }) cur else cur.copy(repos = cur.repos + repo)
        }
        return repo
    }

    // MARK: - Approvals (with Biometric Guard)

    suspend fun resolveApprovalWithAuth(id: String, decision: ApprovalDecision) {
        if (_state.value.requireBiometrics && decision != ApprovalDecision.DENIED) {
            val ok = authenticator.authenticate(l10n.t("toast.authCancelledTitle"), l10n.t("auth.reasonApproval"))
            if (!ok) {
                showToast(l10n.t("toast.authCancelledTitle"), l10n.t("toast.authCancelledDesc"))
                return
            }
        }
        resolveApproval(id, decision)
    }

    fun resolveApproval(id: String, decision: ApprovalDecision) {
        val gate = _state.value.approvals.firstOrNull { it.id == id } ?: return
        val allowed = decision != ApprovalDecision.DENIED
        _state.update { cur ->
            cur.copy(
                approvals = cur.approvals.map { if (it.id == id) it.copy(decision = decision) else it },
                threads = cur.threads.map { th ->
                    if (th.id != gate.threadID) th
                    else th.copy(
                        status = if (allowed) ThreadStatus.RUNNING else ThreadStatus.READY,
                        snippet = if (allowed) l10n.t("toast.approvalResumed") else l10n.t("toast.approvalPaused")
                    )
                }
            )
        }
        val title = when (decision) {
            ApprovalDecision.ALWAYS_ALLOWED -> l10n.t("toast.approvalAlways")
            ApprovalDecision.APPROVED -> l10n.t("toast.approvalAllowed")
            ApprovalDecision.DENIED -> l10n.t("toast.approvalDenied")
        }
        showToast(title, if (allowed) l10n.t("toast.approvalResumed") else l10n.t("toast.approvalPaused"))
        client?.let { activeClient ->
            scope.launch {
                try {
                    activeClient.resolveApproval(id, decision)
                } catch (e: CancellationException) {
                    throw e
                } catch (_: Exception) {
                }
            }
        }
    }

    // MARK: - Composer, Chips, Stop, Model Switch, Delete

    fun quoteFileInChat(file: DiffFile) {
        _state.update { cur ->
            val exists = cur.composerChips.any { it.label == file.path && it.kind == ComposerChip.Kind.FILE }
            val nextChips = if (exists) cur.composerChips else cur.composerChips + ComposerChip(label = file.path, kind = ComposerChip.Kind.FILE)
            cur.copy(composerChips = nextChips, detailTab = DetailTab.CHAT)
        }
        showToast(l10n.t("toast.quotedTitle"), l10n.tf("toast.quotedDesc", mapOf("path" to file.path)))
    }

    fun addAttachment(threadId: String, name: String, data: ByteArray, isImage: Boolean) {
        val state = _state.value
        if (state.activeThreadId != threadId || threadId in state.sendingAttachmentThreadIds) return
        val uploads = state.chipsFor(threadId).mapNotNull { it.attachmentData }
        if (data.isEmpty() || uploads.size >= 10 || data.size + uploads.sumOf { it.size } > ComposerChip.MAX_ATTACHMENT_BYTES) {
            showToast(l10n.t("detail.attach"), l10n.t("detail.attachmentLimit"))
            return
        }
        val chip = ComposerChip(
            label = name,
            kind = if (isImage) ComposerChip.Kind.IMAGE else ComposerChip.Kind.FILE,
            attachmentData = data,
            attachmentThreadId = threadId
        )
        _state.update { it.copy(composerChips = it.composerChips + chip) }
    }

    fun removeChip(id: String) {
        _state.update { cur -> cur.copy(composerChips = cur.composerChips.filterNot { it.id == id }) }
    }

    suspend fun answerQuestion(threadId: String, questionId: String, answers: List<AgentQuestionAnswer>?) {
        val activeClient = client ?: run {
            showToast(l10n.t("toast.notConnectedTitle"), l10n.t("toast.notConnectedDesc"))
            return
        }
        try {
            activeClient.answerQuestion(threadId, questionId, answers)
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (e: Exception) {
            showToast(l10n.t("toast.sendFailTitle"), e.message.orEmpty())
        }
        loadThreadMessagesOnlyIfLive(threadId)
    }

    fun submitComposerMessage(threadId: String) {
        scope.launch { sendComposerMessage(threadId) }
    }

    suspend fun sendComposerMessage(threadId: String) {
        val activeClient = client ?: run {
            showToast(l10n.t("toast.notConnectedTitle"), l10n.t("toast.notConnectedDesc"))
            return
        }
        val state = _state.value
        val thread = state.thread(threadId) ?: return
        val trimmed = state.composerText.trim()
        val chips = state.chipsFor(threadId)
        val hasUploads = chips.any { it.attachmentData != null }
        if ((trimmed.isEmpty() && !hasUploads) || thread.hasPendingQuestion || threadId in state.sendingAttachmentThreadIds) return

        val waitsForHost = liveClient != null && thread.status != ThreadStatus.READY
        val summary = if (chips.isEmpty()) null else chips.joinToString(" · ") { it.summaryLabel }
        val userTurn = ChatTurn(role = ChatTurn.Role.USER, text = trimmed, attachedSummary = summary)
        val assistantId = UUID.randomUUID().toString()
        val placeholder = ChatTurn(id = assistantId, role = ChatTurn.Role.ASSISTANT, text = "", isStreaming = true)

        _state.update { cur ->
            cur.copy(
                composerText = "",
                composerChips = cur.composerChips.filterNot { it.attachmentThreadId == null || it.attachmentThreadId == threadId },
                sendingAttachmentThreadIds = if (hasUploads) cur.sendingAttachmentThreadIds + threadId else cur.sendingAttachmentThreadIds,
                threads = cur.threads.map { th ->
                    if (th.id != threadId || waitsForHost) th
                    else th.copy(status = ThreadStatus.RUNNING, messages = th.messages + userTurn + placeholder)
                }
            )
        }

        try {
            val mode = state.composerPermission(thread)
            val reply = activeClient.sendMessage(threadId, trimmed, chips, mode)
            _state.update { cur ->
                if (cur.threadPermissionOverrides[threadId] != mode.key) cur
                else cur.copy(
                    threadPermissionOverrides = cur.threadPermissionOverrides - threadId,
                    threads = cur.threads.map { if (it.id == threadId) it.copy(hostPermissionMode = mode.wireValue) else it }
                )
            }
            if (reply.isNotEmpty()) {
                _state.update { cur ->
                    cur.copy(threads = cur.threads.map { th ->
                        if (th.id != threadId) th
                        else th.copy(
                            snippet = reply,
                            messages = th.messages.map { m ->
                                if (m.id == assistantId) m.copy(text = reply, isStreaming = false) else m
                            }
                        )
                    })
                }
            } else {
                loadThreadMessagesOnlyIfLive(threadId)
            }
        } catch (e: Exception) {
            if (e is CancellationException && !hasUploads) throw e
            val questionPending = e is MyCodeRemoteException.HttpError && e.code == 409
            val restore = questionPending || hasUploads || waitsForHost
            _state.update { cur ->
                val active = cur.activeThreadId == threadId
                val restoreDraft = restore && active
                val restoredChips = if (restore && cur.thread(threadId) != null) chips.filter {
                    (it.attachmentData != null || active) && cur.composerChips.none { existing -> existing.id == it.id }
                } else emptyList()
                cur.copy(
                    composerText = if (restoreDraft && cur.composerText.isEmpty()) state.composerText else cur.composerText,
                    composerChips = cur.composerChips + restoredChips,
                    threads = cur.threads.map { th ->
                        if (th.id != threadId || th.messages.none { it.id == assistantId }) th
                        else th.copy(
                            status = if (restore) thread.status else ThreadStatus.READY,
                            messages = th.messages.filterNot { it.id == assistantId || restore && it.id == userTurn.id }
                        )
                    }
                )
            }
            if (e is CancellationException) throw e
            if (questionPending) loadThreadMessagesOnlyIfLive(threadId)
            showToast(l10n.t("toast.sendFailTitle"), e.message.orEmpty())
        } finally {
            if (hasUploads) _state.update { it.copy(sendingAttachmentThreadIds = it.sendingAttachmentThreadIds - threadId) }
        }
    }

    internal suspend fun updateQueue(threadId: String, messageId: String, action: QueueAction) {
        val live = client as? LiveMyCodeServeClient ?: return
        try {
            live.updateQueue(threadId, messageId, action)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            showToast(l10n.t("toast.queueActionFailed"), e.message.orEmpty())
        }
        loadThreadMessagesOnlyIfLive(threadId)
    }

    suspend fun cancelThread(threadId: String) {
        val activeClient = client ?: return
        try {
            activeClient.cancelThread(threadId)
            _state.update { cur ->
                cur.copy(threads = cur.threads.map { th ->
                    if (th.id != threadId) th
                    else th.copy(
                        status = ThreadStatus.READY,
                        messages = th.messages.mapIndexed { idx, m ->
                            if (idx == th.messages.lastIndex) m.copy(isStreaming = false) else m
                        }
                    )
                })
            }
            showToast(l10n.t("toast.stoppedTitle"), _state.value.thread(threadId)?.title.orEmpty())
            loadThreadDetailIfLive(threadId)
        } catch (e: Exception) {
            showToast(l10n.t("toast.stopFail"), e.message.orEmpty())
        }
    }

    fun rememberPermission(mode: PermissionMode, provider: AgentProvider) {
        prefs.saveTaskPermission(provider, mode.key)
        _state.update { it.copy(taskPermissions = it.taskPermissions + (provider to mode.key)) }
    }

    fun selectComposerPermission(mode: PermissionMode, thread: AgentThread) {
        if (_state.value.permissionChoices(thread.provider, legacy = true) == PermissionMode.entries) {
            setPermissionMode(mode)
        } else {
            // A remembered default for new tasks must never override another existing thread.
            _state.update { cur ->
                val overrides = cur.threadPermissionOverrides
                cur.copy(threadPermissionOverrides = if (mode == PermissionMode.HOST) overrides - thread.id else overrides + (thread.id to mode.key))
            }
            rememberPermission(mode, thread.provider)
        }
    }

    fun newTaskDraft(): NewTaskDraft {
        val current = _state.value
        val savedRepo = prefs.lastTaskRepoPath
        val savedAgent = prefs.lastTaskAgent
        val repo = current.repos.firstOrNull { it.path == savedRepo } ?: current.repos.firstOrNull()
        val options = current.enabledAgents
        val agent = options.firstOrNull { it.provider.apiId == savedAgent } ?: options.firstOrNull()
        val provider = agent?.provider ?: AgentProvider.CLAUDE
        return NewTaskDraft(
            repoName = repo?.name.orEmpty(),
            repoPath = repo?.path.orEmpty(),
            baseBranch = repo?.baseBranch ?: "main",
            provider = provider,
            permissionMode = current.permissionSelection(provider)
        )
    }

    fun rememberTaskRepo(path: String) {
        prefs.lastTaskRepoPath = path
    }

    fun rememberTaskAgent(provider: AgentProvider) {
        prefs.lastTaskAgent = provider.apiId
    }

    suspend fun createNewTask(draft: NewTaskDraft) {
        val activeClient = client ?: run {
            showToast(l10n.t("toast.notConnectedTitle"), l10n.t("toast.notConnectedDesc"))
            return
        }
        try {
            val permission = _state.value.permissionChoices(draft.provider)
                .firstOrNull { it.key == draft.permissionMode.key } ?: PermissionMode.HOST
            val created = activeClient.createThread(draft.copy(permissionMode = permission))
            _state.update { cur ->
                cur.copy(
                    threads = listOf(created) + cur.threads,
                    showNewTaskSheet = false
                )
            }
            val hasPrompt = draft.prompt.trim().isNotEmpty()
            showToast(
                if (hasPrompt) l10n.t("toast.taskStarted") else l10n.t("toast.sessionCreated"),
                "${created.repoName} · ${created.provider.displayName}"
            )
            openThread(created.id)
        } catch (e: Exception) {
            showToast(l10n.t("toast.createFail"), e.message.orEmpty())
        }
    }

    suspend fun updateThreadModel(threadId: String, modelId: String, modelLabel: String, effort: String) {
        val activeClient = client ?: return
        _state.update { cur ->
            cur.copy(threads = cur.threads.map { th ->
                if (th.id != threadId) th
                else th.copy(modelID = modelId, model = modelLabel.ifEmpty { th.provider.defaultModel }, effort = effort)
            })
        }
        try {
            val updated = activeClient.updateThreadModel(threadId, modelId, modelLabel, effort)
            _state.update { cur ->
                cur.copy(threads = cur.threads.map { th ->
                    if (th.id != threadId) th
                    else updated.copy(
                        messages = if (updated.messages.isEmpty()) th.messages else updated.messages,
                        queuedMessages = updated.queuedMessages ?: th.queuedMessages,
                        diffs = if (updated.diffs.all { it.lines.isEmpty() } && th.diffs.isNotEmpty()) th.diffs else updated.diffs
                    )
                })
            }
            val suffix = if (effort.isEmpty()) "" else " · $effort"
            showToast(l10n.t("toast.modelSwitched"), "$modelLabel$suffix")
        } catch (e: Exception) {
            showToast(l10n.t("toast.modelSwitchFail"), e.message.orEmpty())
        }
    }

    suspend fun deleteThread(threadId: String, removeWorktree: Boolean, discardIgnored: Boolean = false): Int? {
        val activeClient = client ?: return null
        val title = _state.value.thread(threadId)?.title.orEmpty()
        try {
            activeClient.deleteThread(threadId, removeWorktree, discardIgnored)
            _state.update { cur ->
                cur.copy(
                    threads = cur.threads.filterNot { it.id == threadId },
                    composerChips = cur.composerChips.filterNot { it.attachmentThreadId == threadId },

                    threadPermissionOverrides = cur.threadPermissionOverrides - threadId,
                    approvals = cur.approvals.filterNot { it.threadID == threadId },
                    activeThreadId = if (cur.activeThreadId == threadId) null else cur.activeThreadId
                )
            }
            showToast(
                if (removeWorktree) l10n.t("toast.deletedWorktree") else l10n.t("toast.deletedSession"),
                title
            )
        } catch (e: Exception) {
            if (e is MyCodeRemoteException.WorktreeIgnored && removeWorktree && !discardIgnored) return e.count
            showToast(l10n.t("toast.deleteFail"), e.message.orEmpty())
        }
        return null
    }

    // MARK: - Pairing, Devices & Test Notification

    suspend fun pairWithLANHost(rawHost: String, code: String) {
        _state.update { it.copy(pairingErrorMessage = null, isPairingInProgress = true) }
        try {
            val previous = prefs.loadCredentials()
            val deviceName = readableAndroidDeviceName()
            val clientId = prefs.getOrCreateClientId()
            val (creds, pairedHost) = LiveMyCodeServeClient.pair(
                rawHost = rawHost,
                code = code,
                deviceName = deviceName,
                clientID = clientId
            )
            val live = LiveMyCodeServeClient(creds)
            prefs.saveCredentials(creds)
            lastEventSeq = 0L
            _state.update { it.copy(host = pairedHost) }
            attachLiveClient(live)
            refreshSnapshot(silent = true, forceDiffs = true)
            runCatching { live.devicesAfterPairing(creds, previous) }.getOrNull()?.let { devices ->
                if (liveClient === live) _state.update { it.copy(pairedDevices = devices) }
            }
            _state.update { it.copy(showQRPairingSheet = false, isPairingInProgress = false) }
            showToast(
                l10n.t("toast.pairedTitle"),
                l10n.tf("toast.pairedDesc", mapOf("name" to pairedHost.name, "ms" to "${pairedHost.latencyMs}"))
            )
        } catch (e: Exception) {
            _state.update { it.copy(isPairingInProgress = false, pairingErrorMessage = e.message ?: "Pairing failed") }
        }
    }

    suspend fun pairHost(qrPayload: String) {
        val parsed = LiveMyCodeServeClient.parsePairingUri(qrPayload)
        if (parsed != null) {
            pairWithLANHost(parsed.first, parsed.second)
        } else {
            _state.update { it.copy(pairingErrorMessage = MyCodeRemoteException.InvalidPairingInput().message) }
        }
    }

    fun disconnectHost() {
        sseJob?.cancel(); sseJob = null
        sseSyncJob?.cancel(); sseSyncJob = null
        liveClient = null
        client = null
        lastEventSeq = 0L
        pendingAckThreadIds.clear()
        notifiedApprovalIds.clear()
        prefs.clearCredentials()
        _state.update {
            it.copy(
                isLiveMode = false,
                host = null,
                repos = emptyList(),
                agents = emptyList(),
                threads = emptyList(),
                threadPermissionOverrides = emptyMap(),
                approvals = emptyList(),
                pairedDevices = emptyList(),
                composerChips = it.composerChips.filter { chip -> chip.attachmentData == null },
                activeThreadId = null
            )
        }
        showToast(l10n.t("toast.disconnectedTitle"), l10n.t("toast.disconnectedDesc"))
    }

    suspend fun refreshDevices() {
        val activeClient = client ?: return
        runCatching { activeClient.fetchDevices() }.getOrNull()?.let { list ->
            _state.update { it.copy(pairedDevices = list) }
        }
    }

    suspend fun revokeDevice(id: String) {
        val activeClient = client ?: return
        val target = _state.value.pairedDevices.firstOrNull { it.id == id }
        try {
            activeClient.revokeDevice(id)
            if (target?.isCurrentDevice == true) {
                disconnectHost()
                return
            }
            _state.update { cur -> cur.copy(pairedDevices = cur.pairedDevices.filterNot { it.id == id }) }
            showToast(l10n.t("toast.deviceRevokedTitle"), target?.name ?: id)
        } catch (e: Exception) {
            showToast(l10n.t("toast.deviceRevokeFail"), e.message.orEmpty())
        }
    }

    fun triggerTestNotification() {
        if (!notifier.hasPermission()) {
            showToast(l10n.t("toast.notifDeniedTitle"), l10n.t("toast.notifDeniedDesc"))
            return
        }
        val gate = _state.value.pendingApprovals.firstOrNull()
        if (gate != null) {
            notifier.notify(
                id = gate.id.hashCode(),
                title = "${gate.provider.displayName} · ${gate.toolName}",
                body = "$ ${gate.command}",
                threadId = gate.threadID
            )
        } else {
            notifier.notify(
                id = 9001,
                title = l10n.t("notif.testTitle"),
                body = l10n.t("notif.testBody"),
                threadId = _state.value.threads.firstOrNull()?.id
            )
        }
        showToast(l10n.t("toast.testPushTitle"), l10n.t("toast.testPushDesc"))
    }

    // MARK: - In-App Software Updates

    suspend fun checkForAppUpdate(manual: Boolean = true) {
        if (_state.value.updateState is AppUpdateState.Checking || _state.value.updateState is AppUpdateState.Downloading) {
            return
        }
        _state.update { it.copy(updateState = AppUpdateState.Checking) }
        try {
            val found = updater.checkForUpdate(_state.value.appVersion)
            if (found != null) {
                _state.update { it.copy(updateState = AppUpdateState.Available(found)) }
                if (manual) {
                    showToast(l10n.tf("update.availableTitle", mapOf("version" to found.version)), found.tag)
                }
            } else {
                _state.update { it.copy(updateState = AppUpdateState.UpToDate(_state.value.appVersion)) }
                if (manual) {
                    showToast(l10n.t("update.upToDate"), "v${_state.value.appVersion}")
                }
            }
        } catch (e: Exception) {
            val msg = e.message ?: l10n.t("update.checkFail")
            _state.update { it.copy(updateState = AppUpdateState.Error(msg)) }
            if (manual) {
                showToast(l10n.t("update.checkFail"), msg)
            }
        }
    }

    suspend fun downloadAppUpdate(release: AppReleaseInfo): java.io.File? {
        _state.update { it.copy(updateState = AppUpdateState.Downloading(release, 0f)) }
        return try {
            val file = updater.downloadAndVerify(release, updatesDirProvider()) { pct ->
                _state.update { it.copy(updateState = AppUpdateState.Downloading(release, pct)) }
            }
            _state.update { it.copy(updateState = AppUpdateState.ReadyToInstall(release, file)) }
            file
        } catch (e: Exception) {
            val msg = e.message ?: l10n.t("update.checkFail")
            _state.update { it.copy(updateState = AppUpdateState.Error(msg)) }
            showToast(l10n.t("update.checkFail"), msg)
            null
        }
    }

    fun showToast(title: String, subtitle: String, targetThreadId: String? = null) {
        val banner = ToastBanner(title = title, subtitle = subtitle, targetThreadID = targetThreadId)
        _state.update { it.copy(toast = banner) }
        toastJob?.cancel()
        toastJob = scope.launch {
            delay(2600)
            _state.update { cur -> if (cur.toast?.id == banner.id) cur.copy(toast = null) else cur }
        }
    }

    private fun readableAndroidDeviceName(): String {
        val mfg = Build.MANUFACTURER?.trim().orEmpty()
        val model = Build.MODEL?.trim().orEmpty()
        return when {
            model.isEmpty() -> "Android"
            mfg.isNotEmpty() && !model.startsWith(mfg, ignoreCase = true) ->
                "${mfg.replaceFirstChar { it.uppercase() }} $model"
            else -> model
        }
    }
}
