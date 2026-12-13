package com.xiaoxi.mycode

import com.xiaoxi.mycode.data.*
import com.xiaoxi.mycode.i18n.MyCodeL10n
import com.xiaoxi.mycode.model.*
import com.xiaoxi.mycode.store.MyCodeStore
import com.xiaoxi.mycode.ui.components.MyCodeMarkdownBlock
import com.xiaoxi.mycode.ui.components.MyCodeMarkdownParser
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.runTest
import okhttp3.OkHttpClient
import okhttp3.Protocol
import okhttp3.Response
import okhttp3.ResponseBody.Companion.toResponseBody
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.MediaType.Companion.toMediaType
import org.junit.Assert.*
import org.junit.Test
import java.io.File
import java.util.Locale

private class SyntheticBackend(
    private val question: AgentQuestionnaire? = null,
    private val rejectSend: Boolean = false,
    private val failUpload: Boolean = false
) : MyCodeBackendClient {
    val cancelledIds = mutableListOf<String>()
    val revokedIds = mutableListOf<String>()

    private val diff = DiffFile(
        id = "d1",
        name = "sample.go",
        path = "pkg/sample.go",
        changeKind = "M",
        added = 12,
        deleted = 3,
        hunkHeader = "@@ -1,3 +1,5 @@",
        lines = listOf(DiffLine(kind = DiffLine.Kind.ADDITION, lineNumber = 1, text = "package sample"))
    )

    private val threads = mutableListOf(
        AgentThread(
            id = "t1",
            title = "Fix SSE reconnect",
            snippet = "Waiting for approval",
            repoName = "sample-repo",
            branch = "fix/sse",
            baseBranch = "main",
            workspace = "worktree",
            provider = AgentProvider.CLAUDE,
            model = "Claude Code",
            status = ThreadStatus.WAITING,
            timeLabel = "刚刚",
            added = 12,
            deleted = 3,
            messages = listOf(ChatTurn(role = ChatTurn.Role.USER, text = "Fix SSE")),
            diffs = listOf(diff)
        ),
        AgentThread(
            id = "t2",
            title = "Refactor parser",
            snippet = "Running tests",
            repoName = "sample-repo",
            branch = "feat/parser",
            baseBranch = "main",
            workspace = "worktree",
            provider = AgentProvider.CODEX,
            model = "Codex",
            status = ThreadStatus.RUNNING,
            timeLabel = "1m 前",
            added = 4,
            deleted = 1
        )
    )

    private val approvals = listOf(
        ApprovalGate(
            id = "ap-1",
            threadID = "t1",
            repoName = "sample-repo",
            branch = "fix/sse",
            worktreeRelativePath = ".worktrees/fix-sse",
            provider = AgentProvider.CLAUDE,
            toolName = "Bash",
            command = "git push origin fix/sse",
            timestampText = "刚刚"
        )
    )

    override suspend fun fetchSnapshot(refreshDiffs: Boolean) = WorkspaceSnapshot(
        host = HostProfile("h1", "Synthetic-Mac", "http://192.168.1.25:8420", 14, true, true, "dev", listOf(14.0)),
        repos = listOf(HostRepo("r1", "sample-repo", "/synthetic/sample-repo", "main")),
        agents = listOf(
            HostAgent(
                id = "claude",
                provider = AgentProvider.CLAUDE,
                name = "Claude",
                label = "Claude Code",
                enabled = true,
                installed = true,
                defaultModel = "Claude Code",
                models = listOf(HostModelOption("claude-opus-4-6", "Claude Opus 4.6", "high", listOf("low", "high", "max")))
            )
        ),
        threads = threads.map { thread ->
            if (thread.id == "t1" && question != null) {
                thread.copy(messages = thread.messages + ChatTurn(role = ChatTurn.Role.ASSISTANT, text = "", isStreaming = true, questions = listOf(question)))
            } else thread
        },
        approvals = approvals
    )

    override suspend fun fetchThread(id: String) = threads.first { it.id == id }
    override suspend fun fetchThreadDiffs(id: String) = listOf(diff)
    override suspend fun listDirectory(path: String) = HostDirListing(
        currentPath = path.ifEmpty { "/synthetic" },
        parentPath = "/",
        isGitRepo = false,
        entries = listOf(HostDirEntry("sample-repo", "/synthetic/sample-repo", true))
    )

    override suspend fun registerRepo(path: String) = HostRepo("r-new", "new-repo", path, "main")
    override suspend fun answerQuestion(threadID: String, questionID: String, answers: List<AgentQuestionAnswer>?) {}

    override suspend fun resolveApproval(id: String, decision: ApprovalDecision) {}
    override suspend fun sendMessage(threadID: String, text: String, chips: List<ComposerChip>, mode: PermissionMode): String {
        if (failUpload) throw MyCodeRemoteException.HttpError(503, "Synthetic failure")
        if (rejectSend) throw MyCodeRemoteException.HttpError(409, "Question pending")
        return "synthetic reply (${mode.wireValue})"
    }

    override suspend fun cancelThread(threadID: String) {
        cancelledIds.add(threadID)
        val idx = threads.indexOfFirst { it.id == threadID }
        if (idx >= 0) threads[idx] = threads[idx].copy(status = ThreadStatus.READY)
    }
    override suspend fun createThread(draft: NewTaskDraft) = AgentThread(
        id = "t-new",
        title = draft.prompt.ifBlank { "New session" },
        snippet = if (draft.prompt.isBlank()) "Ready" else "Starting",
        repoName = draft.repoName.ifBlank { "Quick" },
        branch = draft.baseBranch,
        baseBranch = draft.baseBranch,
        workspace = draft.workspaceMode.apiValue,
        provider = draft.provider,
        model = draft.provider.defaultModel,
        status = if (draft.prompt.isBlank()) ThreadStatus.READY else ThreadStatus.RUNNING,
        timeLabel = "刚刚",
        added = 0,
        deleted = 0
    )

    override suspend fun updateThreadModel(threadID: String, modelID: String, modelLabel: String, effort: String) =
        threads.first { it.id == threadID }.copy(modelID = modelID, model = modelLabel, effort = effort)

    override suspend fun deleteThread(threadID: String, removeWorktree: Boolean, discardIgnored: Boolean) {}
    override suspend fun fetchDevices() = listOf(
        PairedDeviceInfo("dev-self", "Pixel 9 Pro", "刚刚", "刚刚", isCurrentDevice = true),
        PairedDeviceInfo("dev-old", "Old Phone", "昨天", "昨天", isCurrentDevice = false)
    )

    override suspend fun revokeDevice(id: String) { revokedIds.add(id) }
}

private class StubBiometric(private val allow: Boolean) : MyCodeBiometricAuthenticator {
    override suspend fun authenticate(title: String, subtitle: String): Boolean = allow
}

@OptIn(ExperimentalCoroutinesApi::class)
class MyCodeMobileUnitTests {
    @Test fun replaceOnlyPreviousPairingOnSameHost() = runTest {
        val backend = SyntheticBackend()
        val current = PairedHostCredentials("https://host.test", "new", "dev-self", "test")
        val old = current.copy(deviceID = "dev-old")
        assertEquals(2, backend.devicesAfterPairing(current, old.copy(baseURL = "https://other.test")).size)
        assertEquals(2, backend.devicesAfterPairing(current, current).size)
        assertTrue(backend.revokedIds.isEmpty())
        assertEquals(listOf("dev-self"), backend.devicesAfterPairing(current, old).map { it.id })
        assertEquals(listOf("dev-old"), backend.revokedIds)
    }

    @Test fun pairingIdentitySurvivesPreferenceReset() {
        val first = pairingClientId(null, "synthetic-a")
        assertEquals(first, pairingClientId(null, "synthetic-a"))
        assertNotEquals(first, pairingClientId(null, "synthetic-b"))
        assertFalse(first.contains("synthetic-a"))
        assertEquals("legacy", pairingClientId("legacy", "synthetic-a"))
        val fallback = pairingClientId(null, null)
        assertTrue(fallback.isNotBlank())
        assertEquals(fallback, pairingClientId(fallback, "synthetic-a"))
    }

    @Test fun markdownImageKeepsItsPosition() {
        val image = ChatImage("img", "mock", markdown = "![mock](a.png)")
        val raw = "Before `![mock](a.png)`\n![mock](a.png)\nAfter"
        assertEquals(listOf(
            MyCodeMarkdownBlock.Paragraph("Before `![mock](a.png)`"),
            MyCodeMarkdownBlock.Image(image),
            MyCodeMarkdownBlock.Paragraph("After")
        ), MyCodeMarkdownParser.parse(raw, listOf(image)))
        val escaped = "\\![mock](a.png)"
        assertEquals(listOf(MyCodeMarkdownBlock.Paragraph(escaped)), MyCodeMarkdownParser.parse(escaped, listOf(image)))
        val web = ChatImage("web", "", "https://example.test/sample", "![](https://example.test/sample)")
        assertEquals(listOf(MyCodeMarkdownBlock.Image(web)), MyCodeMarkdownParser.parse(web.markdown!!, listOf(web)))
    }

    @Test
    fun mapsMiMoCodeProvider() {
        assertEquals("mimocode", AgentProvider.fromApiId("mimocode").apiId)
    }

    @Test
    fun mapsOhMyPiAndCodeBuddyProviders() {
        assertEquals("ohmypi", AgentProvider.fromApiId("omp").apiId)
        assertEquals("ohmypi", AgentProvider.fromApiId("ohmypi").apiId)
        assertEquals("cursor", AgentProvider.fromApiId("cursor-agent").apiId)
        assertEquals("copilot", AgentProvider.fromApiId("GitHub Copilot CLI").apiId)
        assertEquals("qwen", AgentProvider.fromApiId("Qwen Code").apiId)
        assertEquals("kiro", AgentProvider.fromApiId("kiro-cli").apiId)
        assertEquals("cline", AgentProvider.fromApiId("Cline").apiId)
        assertEquals("codebuddy", AgentProvider.fromApiId("codebuddy").apiId)
    }

    @Test
    fun remoteTimelineReplacesLegacyAssistantProse() = runTest {
        val raw = """
            {
              "id": "mock-thread",
              "messages": [
                {"id": "mock-turn",
                 "text": "Aggregate prose for older clients", "is_streaming": true,
                 "images": [{"id": "mock-image", "alt": "Mock preview"}],
                 "timeline": [
                   {"id": "mock-text-1", "kind": "text", "text": "Before tools"},
                   {"id": "mock-group", "kind": "activity",
                    "tools": [
                      {"id": "mock-reasoning", "kind": "reasoning", "output": "Inspect the sample"},
                      {"id": "mock-status", "kind": "status", "label": "Updating", "hook_name": "MockEvent", "output": "Sample progress"},
                      {"id": "mock-tool", "kind": "read", "label": "sample.txt", "failed": true},
                      {"id": "mock-file", "kind": "file", "label": "another-sample.txt"},
                      {"id": "mock-write", "kind": "write", "label": "notes.txt"},
                      {"id": "mock-delete", "kind": "delete", "label": "temporary.txt"}
                    ]},
                   {"id": "mock-question-anchor", "kind": "question", "question_id": "mock-question"},
                   {"id": "mock-text-2", "kind": "text", "text": "After tools"}
                 ],
                 "questions": [
                   {"id": "mock-question", "items": [], "can_cancel": true},
                   {"id": "mock-unplaced", "items": [], "can_cancel": true}
                 ]},
                {"id": "mock-legacy", "text": "Legacy prose"},
                {"id": "mock-empty", "text": "Empty timeline prose", "timeline": []}
              ]
            }
        """.trimIndent()
        val httpClient = OkHttpClient.Builder().addInterceptor { chain ->
            val request = chain.request()
            val imageRequest = request.url.encodedPath == "/api/v1/threads/mock-thread/messages/mock-turn/images/mock-image"
            if (imageRequest) assertEquals("Bearer mock-token", request.header("Authorization"))
            Response.Builder()
                .request(chain.request())
                .protocol(Protocol.HTTP_1_1)
                .code(200)
                .message("OK")
                .body(if (imageRequest) "mock bytes".toResponseBody("image/png".toMediaType()) else raw.toResponseBody())
                .build()
        }.build()
        val credentials = PairedHostCredentials("http://example.test", "mock-token", "mock-device", "Mock Host")
        val client = LiveMyCodeServeClient(credentials, httpClient)
        val (turn, legacy, empty) = client.fetchThread("mock-thread").messages
        val image = turn.images.single()
        assertEquals("Mock preview", image.alt)
        assertEquals("mock bytes", client.fetchMessageImage("mock-thread", turn.id, image).decodeToString())
        assertTrue(legacy.images.isEmpty())

        assertEquals("", turn.assistantProse)
        assertEquals(
            listOf("mock-text-1", "mock-group", "mock-question-anchor", "mock-text-2"),
            turn.timeline.map { it.id }
        )
        assertEquals(
            listOf("Before tools", "After tools"),
            turn.timeline.filterIsInstance<ChatTimelineEntry.Text>().map { it.text }
        )
        val tools = turn.timeline.filterIsInstance<ChatTimelineEntry.Activity>().single().tools
        assertEquals(
            listOf(
                ToolCallRecord.Kind.REASONING, ToolCallRecord.Kind.STATUS, ToolCallRecord.Kind.READ,
                ToolCallRecord.Kind.READ, ToolCallRecord.Kind.EDIT, ToolCallRecord.Kind.EDIT
            ),
            tools.map { it.kind }
        )
        assertEquals("Inspect the sample", tools[0].output)
        assertEquals("Updating", tools[1].label)
        assertEquals("Sample progress", tools[1].output)
        val hook = tools[1]
        assertEquals("MockEvent", hook.hookName)
        assertNull(tools[0].hookName)
        val rows = listOf(hook, hook.copy(id = "mock-hook-2"), tools[0], hook).groupedHookRuns()
        assertEquals(listOf(2, 1, 1), rows.map { it.size })
        assertEquals("mock-hook-2", rows.first().last().id)
        assertTrue(tools[2].failed)
        assertEquals("mock-question", turn.timeline.filterIsInstance<ChatTimelineEntry.Question>().single().questionId)
        assertEquals(listOf("mock-unplaced"), turn.unplacedQuestions.map { it.id })
        assertNull(turn.pendingTimelineQuestionId)
        val anchored = turn.copy(questions = listOf(turn.questions.first()))
        assertEquals("mock-question", anchored.pendingTimelineQuestionId)
        assertNull(anchored.copy(isStreaming = false).pendingTimelineQuestionId)
        assertEquals("Legacy prose", legacy.assistantProse)
        assertEquals("Empty timeline prose", empty.assistantProse)
    }

    @Test
    fun timelineDisclosureKeepsManualChoicesWhenStreamingAddsGroups() {
        val command = ToolCallRecord("mock-tool", ToolCallRecord.Kind.COMMAND, "sample command", "")
        val first = ChatTimelineEntry.Activity("mock-first", listOf(command))
        val second = ChatTimelineEntry.Activity("mock-second", listOf(command))
        val turn = ChatTurn(id = "mock-turn", role = ChatTurn.Role.ASSISTANT, text = "", timeline = listOf(first, second))

        assertFalse(turn.isActivityExpanded(first.id, emptyMap()))
        assertTrue(turn.isActivityExpanded(second.id, emptyMap()))
        val overrides = mapOf((turn.id to first.id) to true, (turn.id to second.id) to false)
        val third = ChatTimelineEntry.Activity("mock-third", listOf(command.copy(output = "sample result")))
        val refreshed = turn.copy(timeline = turn.timeline + third + ChatTimelineEntry.Text("mock-tail", "After tools"))

        assertFalse(refreshed.isActivityExpanded(second.id, emptyMap()))
        assertTrue(refreshed.isActivityExpanded(first.id, overrides))
        assertFalse(turn.isActivityExpanded(second.id, overrides))
        assertFalse(refreshed.isActivityExpanded(second.id, overrides))
        assertTrue(refreshed.isActivityExpanded(third.id, overrides))
        assertFalse(refreshed.copy(id = "mock-other-turn").isActivityExpanded(first.id, overrides))
    }

    @Test
    fun remoteQuestionDecodingAndRequiredAnswers() {
        val raw = """{"id":"mock-q","can_cancel":true,"before_text":"","after_text":"Thanks.","items":[{"prompt":"Which color?","multi_select":false,"has_other":false,"required":true,"is_secret":true,"options":null}]}"""
        val questionnaire = kotlinx.serialization.json.Json.decodeFromString(AgentQuestionnaire.serializer(), raw)
        assertNull(questionnaire.items.single().options)
        assertTrue(questionnaire.items.single().isSecret)
        assertEquals("Thanks.", questionnaire.afterText)
        assertEquals("", ChatTurn(role = ChatTurn.Role.ASSISTANT, text = "Full transcript", questions = listOf(questionnaire)).assistantProse)
        assertFalse(questionnaire.canSubmit(listOf(AgentQuestionAnswer())))
        assertTrue(questionnaire.canSubmit(listOf(AgentQuestionAnswer(other = "Blue"))))
    }

    @Test
    fun asyncQuestionAllowsFollowUps() = runTest {
        val raw = """{"id":"mock-async","async":true,"can_cancel":true,"items":[]}"""
        val question = kotlinx.serialization.json.Json.decodeFromString(AgentQuestionnaire.serializer(), raw)
        val thread = SyntheticBackend(question).fetchSnapshot(false).threads.first { it.id == "t1" }
        assertFalse(thread.hasPendingQuestion)
    }

    @Test
    fun liveQuestionKeepsComposerDraft() = runTest {
        val question = AgentQuestionnaire(
            "mock-q", listOf(AgentQuestion("Which color?", multiSelect = false, hasOther = false, required = true)),
            canCancel = true
        )
        val store = makeStore(client = SyntheticBackend(question))
        store.refreshSnapshot(silent = true)
        store.setComposerText("Keep this draft")
        store.sendComposerMessage("t1")
        assertEquals("Keep this draft", store.state.value.composerText)
        assertEquals(listOf(question), store.state.value.thread("t1")?.messages?.lastOrNull()?.questions)
    }

    @Test
    fun questionConflictRestoresDraftAndRemovesUnsentTurn() = runTest {
        val store = makeStore(client = SyntheticBackend(rejectSend = true))
        store.refreshSnapshot(silent = true)
        store.openThread("t1")
        val thread = checkNotNull(store.state.value.thread("t1"))
        store.quoteFileInChat(thread.diffs.first())
        val chips = store.state.value.composerChips
        store.setComposerText("  Keep this draft  ")
        store.sendComposerMessage("t1")

        val state = store.state.value
        assertEquals("  Keep this draft  ", state.composerText)
        assertEquals(chips, state.composerChips)
        assertEquals(thread.messages, state.thread("t1")?.messages)
    }


    @Test
    fun failedAttachmentOnlySendRestoresDraft() = runTest {
        val store = makeStore(client = SyntheticBackend(failUpload = true))
        store.refreshSnapshot(silent = true)
        store.openThread("t1")
        store.addAttachment("t1", "trace.log", byteArrayOf(1), isImage = false)
        val original = store.state.value.thread("t1")?.messages
        store.sendComposerMessage("t1")
        assertArrayEquals(byteArrayOf(1), store.state.value.chipsFor("t1").single().attachmentData)
        assertEquals(original, store.state.value.thread("t1")?.messages)
        assertNotNull(store.state.value.toast)
    }

    private fun localesDir(): File {
        val candidates = listOf(
            File("src/main/assets/locales"),
            File("app/src/main/assets/locales")
        )
        return candidates.first { it.isDirectory }
    }

    private fun makeStore(
        client: MyCodeBackendClient? = SyntheticBackend(),
        prefs: MyCodePrefsStore = InMemoryPrefsStore(),
        allowAuth: Boolean = true
    ): MyCodeStore {
        val dir = localesDir()
        val dispatcher = UnconfinedTestDispatcher()
        return MyCodeStore(
            client = client,
            prefs = prefs,
            authenticator = StubBiometric(allowAuth),
            notifier = NoOpNotifier(),
            l10nFactory = { lang -> MyCodeL10n.fromDirectory(dir, lang) },
            scope = CoroutineScope(SupervisorJob() + dispatcher)
        )
    }

    @Test
    fun newTaskRestoresSelectionsAndFallsBackWhenUnavailable() = runTest {
        val prefs = InMemoryPrefsStore()
        val backend = SyntheticBackend()
        val recent = HostRepo("r2", "recent", "/synthetic/recent", "develop")
        val original = makeStore(prefs = prefs)
        original.rememberTaskRepo(recent.path)
        original.rememberTaskAgent(AgentProvider.CODEX)
        val readOnly = PermissionMode.native("read-only", "Read only")
        original.rememberPermission(readOnly, AgentProvider.CODEX)

        val reopened = makeStore(
            client = object : MyCodeBackendClient by backend {
                override suspend fun fetchSnapshot(refreshDiffs: Boolean): WorkspaceSnapshot {
                    val snapshot = backend.fetchSnapshot(refreshDiffs)
                    val codex = snapshot.agents.first().copy(
                        id = "codex", provider = AgentProvider.CODEX, permissions = listOf(readOnly)
                    )
                    return snapshot.copy(repos = snapshot.repos + recent, agents = snapshot.agents + codex)
                }
            },
            prefs = prefs
        )
        reopened.refreshSnapshot()
        val draft = reopened.newTaskDraft()
        assertEquals(recent.path, draft.repoPath)
        assertEquals(recent.name, draft.repoName)
        assertEquals("develop", draft.baseBranch)
        assertEquals(AgentProvider.CODEX, draft.provider)
        assertEquals(readOnly, draft.permissionMode)

        val fallback = makeStore(prefs = prefs)
        fallback.refreshSnapshot()
        assertEquals("/synthetic/sample-repo", fallback.newTaskDraft().repoPath)
        assertEquals(AgentProvider.CLAUDE, fallback.newTaskDraft().provider)
        assertEquals(PermissionMode.HOST, fallback.newTaskDraft().permissionMode)
    }

    @Test
    fun sseByteParserEmitsFramesAcrossBlankLineDelimiters() {
        val wire = ": connected\n\nid: 7\nevent: message.delta\ndata: {\"thread_id\":\"t1\"}\n\n" +
            "id: 8\r\nevent: thread.finished\r\ndata: {\"thread_id\":\"t1\"}\r\n\r\n"
        val parser = MyCodeSSEParser()
        val frames = mutableListOf<MyCodeSSEFrame>()
        for (b in wire.toByteArray(Charsets.UTF_8)) {
            parser.feed(b.toInt() and 0xFF)?.let { frames.add(it) }
        }
        assertEquals(2, frames.size)
        assertEquals(7L, frames[0].seq)
        assertEquals("message.delta", frames[0].event)
        assertEquals("{\"thread_id\":\"t1\"}", frames[0].data)
        assertEquals(8L, frames[1].seq)
        assertEquals("thread.finished", frames[1].event)
    }

    @Test
    fun markdownParserHandlesBlocksTablesTasksAndStreamingFences() {
        val sample = """
            ## Summary

            Paragraph with `inline.kt` and **bold** text.

            - [x] Done item
            - [ ] Todo item
              - Nested bullet

            1. Step one
            2. Step two

            > Quoted note

            | File | Status | Lines |
            | :--- | :---: | ---: |
            | `app.kt` | Ready | +10 |

            ---

            ```kotlin
            val url = "http://localhost:8420" // comment
            fun hello() = 42
            ```

            ```go
            func unclosedStream() {
        """.trimIndent()

        val blocks = MyCodeMarkdownParser.parse(sample)
        assertEquals(9, blocks.size)
        assertEquals(MyCodeMarkdownBlock.Heading(2, "Summary"), blocks[0])
        assertEquals(MyCodeMarkdownBlock.Paragraph("Paragraph with `inline.kt` and **bold** text."), blocks[1])
        assertEquals(
            MyCodeMarkdownBlock.UnorderedList(
                listOf(
                    MyCodeMarkdownBlock.ListItem(0, true, "Done item"),
                    MyCodeMarkdownBlock.ListItem(0, false, "Todo item"),
                    MyCodeMarkdownBlock.ListItem(1, null, "Nested bullet")
                )
            ),
            blocks[2]
        )
        assertEquals(
            MyCodeMarkdownBlock.OrderedList(
                listOf(
                    MyCodeMarkdownBlock.OrderedItem(0, "1", "Step one"),
                    MyCodeMarkdownBlock.OrderedItem(0, "2", "Step two")
                )
            ),
            blocks[3]
        )
        assertEquals(MyCodeMarkdownBlock.Blockquote(listOf("Quoted note")), blocks[4])
        assertEquals(
            MyCodeMarkdownBlock.Table(
                headers = listOf("File", "Status", "Lines"),
                alignments = listOf(
                    MyCodeMarkdownBlock.TableAlignment.LEADING,
                    MyCodeMarkdownBlock.TableAlignment.CENTER,
                    MyCodeMarkdownBlock.TableAlignment.TRAILING
                ),
                rows = listOf(listOf("`app.kt`", "Ready", "+10"))
            ),
            blocks[5]
        )
        assertEquals(MyCodeMarkdownBlock.ThematicBreak, blocks[6])
        assertEquals(
            MyCodeMarkdownBlock.CodeBlock(
                "kotlin",
                "val url = \"http://localhost:8420\" // comment\nfun hello() = 42",
                true
            ),
            blocks[7]
        )
        assertEquals(
            MyCodeMarkdownBlock.CodeBlock("go", "func unclosedStream() {", false),
            blocks[8]
        )
    }

    @Test
    fun lanUrlNormalizationAndPairingUriParsing() {
        assertEquals("http://192.168.1.25:8420/", LiveMyCodeServeClient.normalizeBaseUrl("192.168.1.25:8420/")?.toString())
        val parsed = LiveMyCodeServeClient.parsePairingUri("mycode://pair?host=http%3A%2F%2F192.168.1.25%3A8420&code=AB12CD34")
        assertNotNull(parsed)
        assertEquals("http://192.168.1.25:8420", parsed?.first)
        assertEquals("AB12CD34", parsed?.second)
        assertNull(LiveMyCodeServeClient.parsePairingUri("https://example.com"))
    }

    @Test
    fun l10nCatalogsHaveFullParityAcrossAllEightLocales() {
        val dir = localesDir()
        val enRaw = File(dir, "mycode-locale-en.json").readText(Charsets.UTF_8)
        val enKeys = MyCodeL10n.parseCatalog(enRaw).keys
        assertTrue(enKeys.size >= 220)

        for (lang in AppLanguage.bundledLocales) {
            val raw = File(dir, "mycode-locale-${lang.tag}.json").readText(Charsets.UTF_8)
            val keys = MyCodeL10n.parseCatalog(raw).keys
            assertEquals("Key mismatch for ${lang.tag}", enKeys, keys)
        }

        assertEquals(AppLanguage.ZH_HANS, MyCodeL10n.resolveLocale(AppLanguage.SYSTEM, Locale.forLanguageTag("zh-CN")))
        assertEquals(AppLanguage.ZH_HANT, MyCodeL10n.resolveLocale(AppLanguage.SYSTEM, Locale.forLanguageTag("zh-TW")))
        assertEquals(AppLanguage.JA, MyCodeL10n.resolveLocale(AppLanguage.SYSTEM, Locale.JAPAN))
        assertEquals(AppLanguage.EN, MyCodeL10n.resolveLocale(AppLanguage.SYSTEM, Locale.forLanguageTag("pt-BR")))
    }

    @Test
    fun settingsPersistAcrossStoreInstances() {
        val prefs = InMemoryPrefsStore()
        val s1 = makeStore(client = null, prefs = prefs)
        s1.setThemeMode(AppThemeMode.DARK)
        s1.setLanguage(AppLanguage.JA)
        s1.setNotifyApprovals(false)
        s1.setRequireBiometrics(false)
        s1.setPermissionMode(PermissionMode.AUTO_EDIT)

        val s2 = makeStore(client = null, prefs = prefs)
        val st = s2.state.value
        assertEquals(AppThemeMode.DARK, st.themeMode)
        assertEquals(AppLanguage.JA, st.language)
        assertFalse(st.notifyApprovals)
        assertFalse(st.requireBiometrics)
        assertEquals(PermissionMode.AUTO_EDIT, st.permissionMode)
    }

    @Test
    fun biometricGateProtectsApprovals() = runTest {
        val blocked = makeStore(allowAuth = false)
        blocked.refreshSnapshot(silent = true)
        blocked.setRequireBiometrics(true)

        blocked.resolveApprovalWithAuth("ap-1", ApprovalDecision.APPROVED)
        assertNull(blocked.state.value.approvals.first { it.id == "ap-1" }.decision)

        // Safe deny works without biometric confirmation
        blocked.resolveApprovalWithAuth("ap-1", ApprovalDecision.DENIED)
        assertEquals(ApprovalDecision.DENIED, blocked.state.value.approvals.first { it.id == "ap-1" }.decision)

        val allowed = makeStore(allowAuth = true)
        allowed.refreshSnapshot(silent = true)
        allowed.setRequireBiometrics(true)
        allowed.resolveApprovalWithAuth("ap-1", ApprovalDecision.APPROVED)
        assertEquals(ApprovalDecision.APPROVED, allowed.state.value.approvals.first { it.id == "ap-1" }.decision)    }

    @Test
    fun cancelModelSwitchCreateDeleteAndDevicesFlows() = runTest {
        val backend = SyntheticBackend()
        val store = makeStore(client = backend)
        store.refreshSnapshot(silent = true)

        assertEquals(HostConnectionState.LIVE, store.state.value.connectionState)
        assertEquals(2, store.state.value.threads.size)

        // Cancel running thread t2
        store.cancelThread("t2")
        assertEquals(listOf("t2"), backend.cancelledIds)
        assertEquals(ThreadStatus.READY, store.state.value.thread("t2")?.status)

        // Switch model
        store.updateThreadModel("t1", "claude-opus-4-6", "Claude Opus 4.6", "max")
        assertEquals("Claude Opus 4.6", store.state.value.thread("t1")?.model)
        assertEquals("max", store.state.value.thread("t1")?.effort)

        // Create empty session (optional prompt) & delete it
        store.createNewTask(NewTaskDraft(repoName = "sample-repo", repoPath = "/synthetic/sample-repo", prompt = ""))
        assertEquals("t-new", store.state.value.activeThreadId)
        assertEquals(ThreadStatus.READY, store.state.value.thread("t-new")?.status)
        store.deleteThread("t-new", removeWorktree = false)
        assertNull(store.state.value.thread("t-new"))
        assertNull(store.state.value.activeThreadId)

        // Devices fetch & revoke
        store.refreshDevices()
        assertEquals(2, store.state.value.pairedDevices.size)
        store.revokeDevice("dev-old")
        assertEquals(1, store.state.value.pairedDevices.size)
        assertEquals(listOf("dev-old"), backend.revokedIds)
    }

    @Test
    fun liveClientPairsWithMockWebServerAndSendsClientId() = runTest {
        val server = MockWebServer()
        server.enqueue(
            MockResponse()
                .setResponseCode(200)
                .setBody(
                    """
                    {
                      "device_id": "dev-99",
                      "device_name": "Pixel 9 Pro",
                      "token": "mycode_test_token",
                      "host": {
                        "id": "host-1",
                        "name": "Test-Mac",
                        "tailscale_host": "192.168.1.25:8420",
                        "version": "v0.2.0",
                        "online": true
                      }
                    }
                    """.trimIndent()
                )
        )
        server.start()
        try {
            val baseUrl = server.url("/").toString()
            val (creds, host) = LiveMyCodeServeClient.pair(
                rawHost = baseUrl,
                code = "ABCD1234",
                deviceName = "Pixel 9 Pro",
                clientID = "android-client-uuid-1"
            )
            assertEquals("dev-99", creds.deviceID)
            assertEquals("mycode_test_token", creds.token)
            assertEquals("Test-Mac", host.name)

            val recorded = server.takeRequest()
            val body = recorded.body.readUtf8()
            assertTrue(body.contains("android-client-uuid-1"))
            assertTrue(body.contains("ABCD1234"))
        } finally {
            server.shutdown()
        }
    }

    @Test
    fun snapshotRefreshReplacesQueueAndPreservesTranscript() = runTest {
        MockWebServer().use { server ->
            server.start()
            val client = LiveMyCodeServeClient(PairedHostCredentials(server.url("/").toString(), "mock-token", "mock-device", "Mock host"))
            val store = makeStore(client = client)
            server.enqueue(MockResponse().setBody("""
                {"threads":[{"id":"sample","messages":[{"id":"active","role":"assistant","text":"Working"}],
                "queued_messages":[{"id":"q1","role":"user","text":"First follow-up"}]}]}
            """.trimIndent()))
            server.enqueue(MockResponse().setBody("""{"threads":[{"id":"sample"}]}"""))
            server.enqueue(MockResponse().setBody("""{"threads":[{"id":"sample","queued_messages":[]}]}"""))

            store.refreshSnapshot(silent = true)
            assertEquals(listOf("q1"), store.state.value.thread("sample")?.queuedMessages?.map { it.id })
            store.refreshSnapshot(silent = true)
            assertEquals(listOf("q1"), store.state.value.thread("sample")?.queuedMessages?.map { it.id })
            store.refreshSnapshot(silent = true)
            assertEquals(emptyList<ChatTurn>(), store.state.value.thread("sample")?.queuedMessages)
            assertEquals(listOf("active"), store.state.value.thread("sample")?.messages?.map { it.id })
        }
    }

    @Test
    fun remoteThreadDecodesQueueSeparatelyFromTranscript() = runTest {
        val server = MockWebServer()
        server.start()
        try {
            val client = LiveMyCodeServeClient(PairedHostCredentials(server.url("/").toString(), "mock-token", "mock-device", "Mock host"))
            server.enqueue(MockResponse().setBody("""
                {
                  "id":"sample",
                  "messages":[{"id":"active","role":"assistant","text":"","is_streaming":true}],
                  "queued_messages":[{"id":"q1","role":"user","text":"First follow-up"},{"id":"q2","role":"user","text":"Second follow-up"}]
                }
            """.trimIndent()))
            server.enqueue(MockResponse().setBody("""{"id":"sample","queued_messages":[],"messages":[{"id":"q1","role":"user","text":"First follow-up"}]}"""))
            server.enqueue(MockResponse().setBody("""{"id":"sample"}"""))

            val active = client.fetchThread("sample")
            assertEquals(listOf("active"), active.messages.map { it.id })
            assertEquals(listOf("q1", "q2"), active.queuedMessages?.map { it.id })
            assertEquals(emptyList<ChatTurn>(), client.fetchThread("sample").queuedMessages)
            assertNull(client.fetchThread("sample").queuedMessages)
        } finally {
            server.shutdown()
        }
    }

    @Test
    fun appUpdaterSelectsHighestApkReleaseAndVerifiesSha256() = runTest {
        assertTrue(MyCodeSemVer.isNewer("v0.2.0", "0.1.0"))
        assertTrue(MyCodeSemVer.isNewer("android-v0.2.5", "0.2.0"))
        assertTrue(MyCodeSemVer.isNewer("mobile-v0.3.0", "0.3.0-rc.1"))
        assertFalse(MyCodeSemVer.isNewer("v0.2.0-beta.1", "0.2.0"))

        val fakeApkBytes = "synthetic-apk-payload-v0.2.5".toByteArray(Charsets.UTF_8)
        val expectedSha = java.security.MessageDigest.getInstance("SHA-256")
            .digest(fakeApkBytes)
            .joinToString("") { "%02x".format(it) }

        val server = MockWebServer()
        server.start()
        try {
            val base = server.url("/").toString().trimEnd('/')
            // 1. Releases listing: includes desktop-only v0.3.0 (no APK), prerelease v0.4.0-rc.1,
            //    bundled v0.2.0, and standalone android-v0.2.5 -> updater MUST pick android-v0.2.5!
            server.enqueue(
                MockResponse().setResponseCode(200).setBody(
                    """
                    [
                      {
                        "tag_name": "v0.4.0-rc.1",
                        "prerelease": true,
                        "assets": [{"name": "MyCode-v0.4.0-rc.1-android.apk", "size": 10, "browser_download_url": "$base/pre.apk"}]
                      },
                      {
                        "tag_name": "v0.3.0",
                        "prerelease": false,
                        "assets": [{"name": "MyCode-v0.3.0-macos-arm64.zip", "size": 10, "browser_download_url": "$base/mac.zip"}]
                      },
                      {
                        "tag_name": "android-v0.2.5",
                        "prerelease": false,
                        "body": "Android fix",
                        "html_url": "https://example.com/rel/android-v0.2.5",
                        "assets": [
                          {"name": "MyCode-android-v0.2.5-android.apk", "size": ${fakeApkBytes.size}, "browser_download_url": "$base/dl/android-v0.2.5.apk"},
                          {"name": "SHA256SUMS.txt", "size": 90, "browser_download_url": "$base/dl/SHA256SUMS.txt"}
                        ]
                      },
                      {
                        "tag_name": "v0.2.0",
                        "prerelease": false,
                        "assets": [{"name": "MyCode-v0.2.0-android.apk", "size": 10, "browser_download_url": "$base/old.apk"}]
                      }
                    ]
                    """.trimIndent()
                )
            )
            // 2. Valid SHA256SUMS.txt + valid APK download
            server.enqueue(MockResponse().setResponseCode(200).setBody("$expectedSha  MyCode-android-v0.2.5-android.apk\n"))
            server.enqueue(MockResponse().setResponseCode(200).setBody(okio.Buffer().write(fakeApkBytes)))
            // 3. Mismatched SHA256SUMS.txt + APK download -> must throw SecurityException
            server.enqueue(MockResponse().setResponseCode(200).setBody("${"0".repeat(64)}  MyCode-android-v0.2.5-android.apk\n"))
            server.enqueue(MockResponse().setResponseCode(200).setBody(okio.Buffer().write(fakeApkBytes)))

            val updater = MyCodeAppUpdater(repoSlug = "synthetic/mycode", apiBaseUrl = base)
            val found = updater.checkForUpdate("0.1.0")
            assertNotNull(found)
            assertEquals("android-v0.2.5", found!!.tag)
            assertEquals("0.2.5", found.version)

            val tmpDir = kotlin.io.path.createTempDirectory("mycode-upd-test").toFile()
            try {
                var lastPct = 0f
                val apkFile = updater.downloadAndVerify(found, tmpDir) { lastPct = it }
                assertTrue(apkFile.exists())
                assertEquals(1f, lastPct, 0.001f)
                assertArrayEquals(fakeApkBytes, apkFile.readBytes())

                var failedWithSecurity = false
                try {
                    updater.downloadAndVerify(found, tmpDir) {}
                } catch (_: SecurityException) {
                    failedWithSecurity = true
                }
                assertTrue("Expected SHA-256 mismatch to throw SecurityException", failedWithSecurity)
            } finally {
                tmpDir.deleteRecursively()
            }
        } finally {
            server.shutdown()
        }
    }

    @Test
    fun appUpdaterPaginatesPastDesktopOnlyReleases() = runTest {
        val server = MockWebServer()
        server.start()
        try {
            val base = server.url("").toString().trimEnd('/')
            // Page 1: full page of desktop-only releases (no .apk assets).
            server.enqueue(
                MockResponse().setResponseCode(200).setBody(
                    """
                    [
                      {"tag_name": "v0.15.0", "prerelease": false, "assets": [{"name": "MyCode-v0.15.0-macos-arm64.zip", "size": 10, "browser_download_url": "$base/m15.zip"}]},
                      {"tag_name": "v0.14.0", "prerelease": false, "assets": [{"name": "MyCode-v0.14.0-macos-arm64.zip", "size": 10, "browser_download_url": "$base/m14.zip"}]}
                    ]
                    """.trimIndent()
                )
            )
            // Page 2: standalone Android release discovered past the desktop releases.
            server.enqueue(
                MockResponse().setResponseCode(200).setBody(
                    """
                    [
                      {"tag_name": "android-v0.2.0", "prerelease": false, "assets": [{"name": "MyCode-android-v0.2.0-android.apk", "size": 42, "browser_download_url": "$base/a020.apk"}]}
                    ]
                    """.trimIndent()
                )
            )

            val updater = MyCodeAppUpdater(repoSlug = "synthetic/mycode", apiBaseUrl = base, perPage = 2, maxPages = 3)
            val found = updater.checkForUpdate("0.1.0")
            assertNotNull(found)
            assertEquals("android-v0.2.0", found!!.tag)
            assertEquals("0.2.0", found.version)
            assertEquals(2, server.requestCount)
        } finally {
            server.shutdown()
        }
    }
}
