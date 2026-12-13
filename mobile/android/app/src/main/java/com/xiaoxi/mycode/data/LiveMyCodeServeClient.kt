package com.xiaoxi.mycode.data

import com.xiaoxi.mycode.model.*
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.channels.awaitClose
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.callbackFlow
import kotlinx.coroutines.withContext
import kotlinx.coroutines.suspendCancellableCoroutine
import okhttp3.Call
import okhttp3.Callback
import okhttp3.Response
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonArray
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import okhttp3.HttpUrl
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import java.io.IOException
import java.net.Proxy
import java.net.URLDecoder
import java.time.Duration
import java.time.Instant
import java.time.OffsetDateTime
import java.time.ZoneId
import java.util.concurrent.TimeUnit

sealed class MyCodeRemoteException(message: String) : Exception(message) {
    class InvalidUrl : MyCodeRemoteException("Invalid host address")
    class InvalidPairingInput : MyCodeRemoteException("Invalid pairing QR or code")
    class NotConnected : MyCodeRemoteException("Host not connected")
    class Unauthorized : MyCodeRemoteException("Device authorization expired")
    class WorktreeIgnored(val count: Int, message: String) : MyCodeRemoteException(message)
    class HttpError(val code: Int, val body: String) : MyCodeRemoteException("Host error ($code): $body")
}

class LiveMyCodeServeClient(
    val credentials: PairedHostCredentials,
    private val httpClient: OkHttpClient = defaultHttpClient(),
    private val sseClient: OkHttpClient = defaultSSEClient()
) : MyCodeBackendClient {

    private val baseUrl: HttpUrl = normalizeBaseUrl(credentials.baseURL)
        ?: throw MyCodeRemoteException.InvalidUrl()

    companion object {
        private val jsonMedia = "application/json; charset=utf-8".toMediaType()
        val json = Json {
            ignoreUnknownKeys = true
            coerceInputValues = true
            isLenient = true
        }

        // Bypass system HTTP proxy (e.g. Clash/Surge on phone or emulator) so direct
        // LAN and Tailscale connections never get routed to an unreachable proxy or buffered.
        fun defaultHttpClient(): OkHttpClient = OkHttpClient.Builder()
            .proxy(Proxy.NO_PROXY)
            .connectTimeout(10, TimeUnit.SECONDS)
            .readTimeout(25, TimeUnit.SECONDS)
            .writeTimeout(25, TimeUnit.SECONDS)
            .build()

        fun defaultSSEClient(): OkHttpClient = OkHttpClient.Builder()
            .proxy(Proxy.NO_PROXY)
            .connectTimeout(10, TimeUnit.SECONDS)
            .readTimeout(0, TimeUnit.MILLISECONDS) // Long-lived SSE stream
            .retryOnConnectionFailure(true)
            .build()

        fun normalizeBaseUrl(raw: String): HttpUrl? {
            var trimmed = raw.trim()
            if (trimmed.isEmpty()) return null
            if (!trimmed.startsWith("http://") && !trimmed.startsWith("https://")) {
                trimmed = "http://$trimmed"
            }
            while (trimmed.endsWith("/")) {
                trimmed = trimmed.dropLast(1)
            }
            val parsed = trimmed.toHttpUrlOrNull() ?: return null
            return if (parsed.host.isNotBlank()) parsed else null
        }

        fun parsePairingUri(raw: String): Pair<String, String>? {
            val trimmed = raw.trim()
            if (!trimmed.startsWith("mycode://pair")) return null
            val qIdx = trimmed.indexOf('?')
            if (qIdx < 0 || qIdx + 1 >= trimmed.length) return null
            var host = ""
            var code = ""
            for (part in trimmed.substring(qIdx + 1).split('&')) {
                val eq = part.indexOf('=')
                if (eq <= 0) continue
                val k = URLDecoder.decode(part.substring(0, eq), "UTF-8")
                val v = URLDecoder.decode(part.substring(eq + 1), "UTF-8").trim()
                when (k) {
                    "host" -> host = v
                    "code" -> code = v
                }
            }
            return if (host.isNotEmpty() && code.isNotEmpty()) host to code else null
        }

        suspend fun pair(
            rawHost: String,
            code: String,
            deviceName: String,
            clientID: String = "",
            httpClient: OkHttpClient = defaultHttpClient()
        ): Pair<PairedHostCredentials, HostProfile> = withContext(Dispatchers.IO) {
            val base = normalizeBaseUrl(rawHost) ?: throw MyCodeRemoteException.InvalidUrl()
            val cleanCode = code.trim()
            if (cleanCode.isEmpty()) throw MyCodeRemoteException.InvalidPairingInput()

            val payload = buildJsonObject {
                put("code", cleanCode)
                put("device_name", deviceName)
                if (clientID.isNotEmpty()) put("client_id", clientID)
            }.toString()

            val url = base.newBuilder().addPathSegments("api/v1/pair").build()
            val req = Request.Builder()
                .url(url)
                .post(payload.toRequestBody(jsonMedia))
                .build()

            val startNs = System.nanoTime()
            httpClient.newCall(req).execute().use { resp ->
                val bodyStr = resp.body.string()
                val latencyMs = maxOf(1, ((System.nanoTime() - startNs) / 1_000_000L).toInt())
                validateResponse(resp.code, bodyStr)
                val dto = json.decodeFromString(PairResponseDTO.serializer(), bodyStr)
                val creds = PairedHostCredentials(
                    baseURL = base.toString().trimEnd('/'),
                    token = dto.token,
                    deviceID = dto.deviceId,
                    hostName = dto.host.name
                )
                val profile = HostProfile(
                    id = dto.host.id,
                    name = dto.host.name,
                    tailscaleHost = dto.host.tailscaleHost.ifEmpty { creds.baseURL },
                    latencyMs = latencyMs,
                    isOnline = true,
                    sseConnected = true,
                    version = dto.host.version,
                    latencyHistory = List(10) { latencyMs.toDouble() }
                )
                creds to profile
            }
        }

        private fun validateResponse(code: Int, bodyStr: String) {
            if (code == 401) throw MyCodeRemoteException.Unauthorized()
            if (code !in 200..299) {
                val error = runCatching { json.decodeFromString(ErrorDTO.serializer(), bodyStr) }.getOrNull()
                val errMsg = error?.error?.takeIf { it.isNotBlank() } ?: bodyStr.ifBlank { "HTTP $code" }
                val ignored = error?.ignoredPaths ?: 0
                if (code == 409 && ignored > 0) throw MyCodeRemoteException.WorktreeIgnored(ignored, errMsg)
                throw MyCodeRemoteException.HttpError(code, errMsg)
            }
        }
    }

    override suspend fun fetchSnapshot(refreshDiffs: Boolean): WorkspaceSnapshot = withContext(Dispatchers.IO) {
        val startNs = System.nanoTime()
        val query = if (refreshDiffs) mapOf("refresh" to "1") else emptyMap()
        val body = send("GET", "api/v1/snapshot", query, null)
        val latencyMs = maxOf(1, ((System.nanoTime() - startNs) / 1_000_000L).toInt())
        val dto = json.decodeFromString(SnapshotDTO.serializer(), body)
        dto.toDomain(baseUrl.toString().trimEnd('/'), latencyMs)
    }

    override suspend fun fetchThread(id: String): AgentThread = withContext(Dispatchers.IO) {
        val body = send("GET", "api/v1/threads/$id", emptyMap(), null)
        json.decodeFromString(ThreadDTO.serializer(), body).toDomain()
    }

    internal suspend fun fetchMessageImage(threadID: String, messageID: String, image: ChatImage): ByteArray =
        suspendCancellableCoroutine { continuation ->
            val limit = 10L * 1024 * 1024
            val request = Request.Builder()
            if (image.url != null) {
                val url = image.url.toHttpUrlOrNull()
                if (url == null || !url.isHttps) {
                    continuation.resumeWith(Result.failure(IOException("Invalid image URL")))
                    return@suspendCancellableCoroutine
                }
                request.url(url)
            } else {
                request.url(baseUrl.newBuilder().addPathSegments("api/v1/threads")
                    .addPathSegment(threadID).addPathSegment("messages")
                    .addPathSegment(messageID).addPathSegment("images")
                    .addPathSegment(image.id).build())
                    .header("Authorization", "Bearer ${credentials.token}")
            }
            val call = httpClient.newCall(request.build())
            continuation.invokeOnCancellation { call.cancel() }
            call.enqueue(object : Callback {
                override fun onFailure(call: Call, e: IOException) {
                    continuation.resumeWith(Result.failure(e))
                }

                override fun onResponse(call: Call, response: Response) {
                    continuation.resumeWith(runCatching {
                        response.use {
                            val body = it.body
                            if (!it.isSuccessful || body.contentType()?.type != "image") {
                                throw IOException("Image unavailable")
                            }
                            val source = body.source()
                            if (source.request(limit + 1)) throw IOException("Image too large")
                            source.readByteArray()
                        }
                    })
                }
            })
        }

    override suspend fun fetchThreadDiffs(id: String): List<DiffFile> = withContext(Dispatchers.IO) {
        val body = send("GET", "api/v1/threads/$id/diff", emptyMap(), null)
        json.decodeFromString(DiffListDTO.serializer(), body).files.map { it.toDomain() }
    }

    override suspend fun listDirectory(path: String): HostDirListing = withContext(Dispatchers.IO) {
        val query = if (path.isNotEmpty()) mapOf("path" to path) else emptyMap()
        val body = send("GET", "api/v1/fs/list", query, null)
        json.decodeFromString(DirListingDTO.serializer(), body).toDomain()
    }

    override suspend fun registerRepo(path: String): HostRepo = withContext(Dispatchers.IO) {
        val payload = buildJsonObject { put("path", path) }
        val body = send("POST", "api/v1/repos", emptyMap(), payload)
        json.decodeFromString(RepoDTO.serializer(), body).toDomain()
    }

    override suspend fun answerQuestion(threadID: String, questionID: String, answers: List<AgentQuestionAnswer>?) {
        withContext(Dispatchers.IO) {
            val payload = buildJsonObject {
                put("cancel", answers == null)
                put("answers", buildJsonArray {
                    for (answer in answers.orEmpty()) {
                        add(buildJsonObject {
                            put("selected", buildJsonArray { answer.selected.forEach { add(JsonPrimitive(it)) } })
                            put("other", answer.other)
                        })
                    }
                })
            }
            send("POST", "api/v1/threads/$threadID/questions/$questionID", emptyMap(), payload)
        }
    }

    override suspend fun resolveApproval(id: String, decision: ApprovalDecision) {
        withContext(Dispatchers.IO) {
            val payload = buildJsonObject { put("decision", decision.wireValue) }
            send("POST", "api/v1/approvals/$id", emptyMap(), payload)
        }
    }

    override suspend fun sendMessage(
        threadID: String,
        text: String,
        chips: List<ComposerChip>,
        mode: PermissionMode
    ): String = withContext(Dispatchers.IO) {
        val quoted = chips.filter { it.kind == ComposerChip.Kind.FILE && it.attachmentData == null }.map { it.label }
        val attachedSummary = if (chips.isEmpty()) "" else chips.joinToString(" · ") { it.summaryLabel }
        val attachments = chips.filter { it.attachmentData != null }
        val payload = buildJsonObject {
            put("text", text)
            put("attached_summary", attachedSummary)
            put("quoted_files", buildJsonArray { quoted.forEach { add(JsonPrimitive(it)) } })
            put("permission_mode", mode.wireValue)
            if (attachments.isNotEmpty()) put("attachments", buildJsonArray {
                attachments.forEach { chip ->
                    add(buildJsonObject {
                        put("name", chip.label)
                        put("data", java.util.Base64.getEncoder().encodeToString(checkNotNull(chip.attachmentData)))
                    })
                }
            })
        }
        val suffix = if (attachments.isEmpty()) "" else "/attachments"
        send("POST", "api/v1/threads/$threadID/messages$suffix", emptyMap(), payload)
        ""
    }

    internal suspend fun updateQueue(threadId: String, messageId: String, action: QueueAction) {
        withContext(Dispatchers.IO) {
            send("POST", "api/v1/threads/$threadId/queue/$messageId/${action.wireValue}", emptyMap(), null)
        }
    }

    override suspend fun cancelThread(threadID: String) {
        withContext(Dispatchers.IO) {
            send("POST", "api/v1/threads/$threadID/cancel", emptyMap(), buildJsonObject {})
        }
    }

    override suspend fun createThread(draft: NewTaskDraft): AgentThread = withContext(Dispatchers.IO) {
        val payload = buildJsonObject {
            put("workspace_mode", draft.workspaceMode.apiValue)
            put("base_branch", draft.baseBranch)
            put("provider", draft.provider.apiId)
            put("prompt", draft.prompt)
            if (draft.permissionMode.wireValue.isNotEmpty()) put("permission_mode", draft.permissionMode.wireValue)
            draft.model?.let { model ->
                put("model_label", model.label)
                put("model_id", model.id)
                put("effort", model.defaultEffort)
            }
            if (draft.repoPath.isNotEmpty()) put("repo_path", draft.repoPath)
            if (draft.repoName.isNotEmpty()) put("repo_name", draft.repoName)
        }
        val body = send("POST", "api/v1/threads", emptyMap(), payload)
        json.decodeFromString(ThreadDTO.serializer(), body).toDomain()
    }

    suspend fun setThreadUnread(threadId: String, unread: Boolean) {
        withContext(Dispatchers.IO) {
            val payload = buildJsonObject { put("unread", unread) }
            send("PUT", "api/v1/threads/$threadId/unread", emptyMap(), payload)
        }
    }

    override suspend fun updateThreadModel(
        threadID: String,
        modelID: String,
        modelLabel: String,
        effort: String
    ): AgentThread = withContext(Dispatchers.IO) {
        val payload = buildJsonObject {
            put("model_id", modelID)
            put("model_label", modelLabel)
            put("effort", effort)
        }
        val body = send("PATCH", "api/v1/threads/$threadID", emptyMap(), payload)
        json.decodeFromString(ThreadDTO.serializer(), body).toDomain()
    }

    override suspend fun deleteThread(threadID: String, removeWorktree: Boolean, discardIgnored: Boolean) {
        withContext(Dispatchers.IO) {
            val query = buildMap {
                if (removeWorktree) put("remove_worktree", "1")
                if (removeWorktree && discardIgnored) put("discard_ignored", "1")
            }
            send("DELETE", "api/v1/threads/$threadID", query, null)
        }
    }

    override suspend fun fetchDevices(): List<PairedDeviceInfo> = withContext(Dispatchers.IO) {
        val body = send("GET", "api/v1/devices", emptyMap(), null)
        val dto = json.decodeFromString(DevicesListDTO.serializer(), body)
        dto.devices.orEmpty().map { it.toDomain(credentials.deviceID) }
    }

    override suspend fun revokeDevice(id: String) {
        withContext(Dispatchers.IO) {
            send("DELETE", "api/v1/devices/$id", emptyMap(), null)
        }
    }

    fun streamEvents(sinceSeq: Long, onConnected: () -> Unit): Flow<MyCodeSSEFrame> = callbackFlow {
        val urlBuilder = baseUrl.newBuilder().addPathSegments("api/v1/events")
        if (sinceSeq > 0) {
            urlBuilder.addQueryParameter("since", sinceSeq.toString())
        }
        val req = Request.Builder()
            .url(urlBuilder.build())
            .header("Authorization", "Bearer ${credentials.token}")
            .header("Accept", "text/event-stream")
            .header("Cache-Control", "no-cache")
            .get()
            .build()

        val call = sseClient.newCall(req)
        val readerThread = Thread {
            try {
                call.execute().use { resp ->
                    if (resp.code == 401) {
                        close(MyCodeRemoteException.Unauthorized())
                        return@use
                    }
                    if (resp.code !in 200..299) {
                        close(MyCodeRemoteException.HttpError(resp.code, "SSE connect failed"))
                        return@use
                    }
                    onConnected()
                    val stream = resp.body.byteStream()
                    val parser = MyCodeSSEParser(initialSeq = sinceSeq)
                    val buf = ByteArray(1024)
                    while (!Thread.currentThread().isInterrupted) {
                        val read = stream.read(buf)
                        if (read < 0) break
                        for (i in 0 until read) {
                            val frame = parser.feed(buf[i].toInt() and 0xFF)
                            if (frame != null) {
                                trySend(frame)
                            }
                        }
                    }
                    close()
                }
            } catch (e: IOException) {
                close(e)
            } catch (e: Exception) {
                close(e)
            }
        }
        readerThread.isDaemon = true
        readerThread.start()

        awaitClose {
            call.cancel()
            readerThread.interrupt()
        }
    }

    private fun send(
        method: String,
        path: String,
        query: Map<String, String>,
        body: JsonObject?
    ): String {
        val ub = baseUrl.newBuilder().addPathSegments(path.trimStart('/'))
        query.forEach { (k, v) -> ub.addQueryParameter(k, v) }
        val rb = Request.Builder()
            .url(ub.build())
            .header("Authorization", "Bearer ${credentials.token}")

        when (method) {
            "GET" -> rb.get()
            "DELETE" -> if (body != null) rb.delete(body.toString().toRequestBody(jsonMedia)) else rb.delete()
            "POST" -> rb.post((body?.toString() ?: "{}").toRequestBody(jsonMedia))
            "PATCH" -> rb.patch((body?.toString() ?: "{}").toRequestBody(jsonMedia))
            else -> rb.method(method, body?.toString()?.toRequestBody(jsonMedia))
        }

        httpClient.newCall(rb.build()).execute().use { resp ->
            val str = resp.body.string()
            validateResponse(resp.code, str)
            return str
        }
    }
}

// MARK: - Relative Time Formatter

internal object RelativeTimeFormatter {
    fun format(isoString: String?): String {
        if (isoString.isNullOrBlank()) return ""
        val instant = runCatching { Instant.parse(isoString) }.getOrNull()
            ?: runCatching { OffsetDateTime.parse(isoString).toInstant() }.getOrNull()
            ?: return ""
        val elapsedSec = Duration.between(instant, Instant.now()).seconds
        return when {
            elapsedSec < 60 -> "刚刚"
            elapsedSec < 3600 -> "${elapsedSec / 60}m 前"
            elapsedSec < 86_400 -> "${elapsedSec / 3600}h 前"
            elapsedSec < 172_800 -> "昨天"
            elapsedSec < 604_800 -> "${elapsedSec / 86_400}天前"
            else -> {
                val zdt = instant.atZone(ZoneId.systemDefault())
                "${zdt.monthValue}/${zdt.dayOfMonth}"
            }
        }
    }
}

// MARK: - Wire DTOs aligned 1:1 with internal/core/types.go

@Serializable
private data class ErrorDTO(
    val error: String = "",
    @SerialName("ignored_paths") val ignoredPaths: Int = 0
)

@Serializable
private data class HostInfoDTO(
    val id: String = "",
    val name: String = "",
    @SerialName("tailscale_host") val tailscaleHost: String = "",
    val version: String = "",
    val online: Boolean = true
)

@Serializable
private data class PairResponseDTO(
    @SerialName("device_id") val deviceId: String = "",
    @SerialName("device_name") val deviceName: String = "",
    val token: String = "",
    val host: HostInfoDTO = HostInfoDTO()
)

@Serializable
private data class RepoDTO(
    val id: String = "",
    val name: String = "",
    val path: String = "",
    @SerialName("base_branch") val baseBranch: String = "main",
    val branches: List<String>? = null
) {
    fun toDomain() = HostRepo(
        id = id,
        name = name,
        path = path,
        baseBranch = baseBranch.ifEmpty { "main" },
        branches = branches.orEmpty()
    )
}

@Serializable
private data class ModelOptionDTO(
    val id: String = "",
    val label: String = "",
    @SerialName("default_effort") val defaultEffort: String = "",
    val efforts: List<String>? = null
) {
    fun toDomain() = HostModelOption(
        id = id,
        label = label.ifEmpty { id },
        defaultEffort = defaultEffort,
        efforts = efforts.orEmpty()
    )
}

@Serializable
private data class PermissionOptionDTO(val id: String, val label: String) {
    fun toDomain() = PermissionMode.native(id, label)
}

@Serializable
private data class AgentInfoDTO(
    val id: String = "",
    val name: String = "",
    val label: String = "",
    val enabled: Boolean = true,
    val installed: Boolean = false,
    @SerialName("default_model") val defaultModel: String = "",
    val models: List<ModelOptionDTO>? = null,
    val permissions: List<PermissionOptionDTO>? = null
) {
    fun toDomain(): HostAgent {
        val prov = AgentProvider.fromApiId(id)
        return HostAgent(
            id = id,
            provider = prov,
            name = name.ifEmpty { prov.displayName },
            label = label.ifEmpty { prov.displayName },
            enabled = enabled,
            installed = installed,
            defaultModel = defaultModel.ifEmpty { prov.defaultModel },
            models = models.orEmpty().map { it.toDomain() },
            permissions = permissions?.map { it.toDomain() }
        )
    }
}

@Serializable
private data class DirEntryDTO(
    val name: String = "",
    val path: String = "",
    @SerialName("is_git_repo") val isGitRepo: Boolean = false
)

@Serializable
private data class DirListingDTO(
    @SerialName("current_path") val currentPath: String = "",
    @SerialName("parent_path") val parentPath: String = "",
    @SerialName("is_git_repo") val isGitRepo: Boolean = false,
    val entries: List<DirEntryDTO>? = null
) {
    fun toDomain() = HostDirListing(
        currentPath = currentPath,
        parentPath = parentPath,
        isGitRepo = isGitRepo,
        entries = entries.orEmpty().map { HostDirEntry(it.name, it.path, it.isGitRepo) }
    )
}

@Serializable
private data class PlanStepDTO(
    val id: String = "",
    val title: String = "",
    val status: String = "pending"
) {
    fun toDomain() = PlanStep(
        id = id.ifEmpty { title },
        title = title,
        status = when (status.lowercase()) {
            "done", "completed" -> PlanStep.Status.DONE
            "in_progress", "running" -> PlanStep.Status.IN_PROGRESS
            else -> PlanStep.Status.PENDING
        }
    )
}

@Serializable
private data class ToolCallDTO(
    val id: String = "",
    val kind: String = "command",
    val label: String = "",
    @SerialName("duration_text") val durationText: String = "",
    @SerialName("is_running") val isRunning: Boolean = false,
    val output: String = "",
    val failed: Boolean = false,
    @SerialName("hook_name") val hookName: String? = null
) {
    fun toDomain() = ToolCallRecord(
        id = id.ifEmpty { label },
        kind = when (kind.lowercase()) {
            "read", "file" -> ToolCallRecord.Kind.READ
            "edit", "write", "delete" -> ToolCallRecord.Kind.EDIT
            "reasoning" -> ToolCallRecord.Kind.REASONING
            "status" -> ToolCallRecord.Kind.STATUS
            else -> ToolCallRecord.Kind.COMMAND
        },
        label = label,
        durationText = durationText,
        isRunning = isRunning,
        output = output,
        failed = failed,
        hookName = hookName
    )
}

@Serializable
private data class TimelineEntryDTO(
    val id: String,
    val kind: String,
    val text: String = "",
    val tools: List<ToolCallDTO>? = null,
    @SerialName("question_id") val questionId: String = ""
) {
    fun toDomain(): ChatTimelineEntry? = when (kind) {
        "text" -> ChatTimelineEntry.Text(id, text)
        "activity" -> ChatTimelineEntry.Activity(id, tools.orEmpty().map { it.toDomain() })
        "question" -> ChatTimelineEntry.Question(id, questionId)
        else -> null
    }
}

@Serializable
private data class MessageDTO(
    val id: String = "",
    val role: String = "assistant",
    val text: String = "",
    @SerialName("attached_summary") val attachedSummary: String = "",
    @SerialName("reasoning_duration") val reasoningDuration: String = "",
    @SerialName("reasoning_steps") val reasoningSteps: List<String>? = null,
    @SerialName("plan_steps") val planSteps: List<PlanStepDTO>? = null,
    val tools: List<ToolCallDTO>? = null,
    @SerialName("is_streaming") val isStreaming: Boolean = false,
    val questions: List<AgentQuestionnaire>? = null,
    val timeline: List<TimelineEntryDTO>? = null,
    val images: List<ChatImage>? = null,
    @SerialName("changed_files") val changedFiles: List<DiffFileDTO>? = null
) {
    fun toDomain() = ChatTurn(
        id = id.ifEmpty { java.util.UUID.randomUUID().toString() },
        role = if (role.equals("user", ignoreCase = true)) ChatTurn.Role.USER else ChatTurn.Role.ASSISTANT,
        text = text,
        attachedSummary = attachedSummary.ifEmpty { null },
        reasoningDuration = reasoningDuration.ifEmpty { null },
        reasoningSteps = reasoningSteps.orEmpty(),
        planSteps = planSteps.orEmpty().map { it.toDomain() },
        tools = tools.orEmpty().map { it.toDomain() },
        isStreaming = isStreaming,
        questions = questions.orEmpty(),
        timeline = timeline.orEmpty().mapNotNull { it.toDomain() },
        images = images.orEmpty(),
        changedFiles = changedFiles.orEmpty().map { it.toDomain() }
    )
}

@Serializable
private data class DiffLineDTO(
    val kind: String = "context",
    @SerialName("line_number") val lineNumber: Int = 0,
    val text: String = ""
) {
    fun toDomain() = DiffLine(
        id = "$lineNumber-$kind-${text.hashCode()}",
        kind = when (kind.lowercase()) {
            "addition", "add", "+" -> DiffLine.Kind.ADDITION
            "deletion", "del", "-" -> DiffLine.Kind.DELETION
            else -> DiffLine.Kind.CONTEXT
        },
        lineNumber = lineNumber,
        text = text
    )
}

@Serializable
private data class DiffFileDTO(
    val id: String = "",
    val name: String = "",
    val path: String = "",
    @SerialName("change_kind") val changeKind: String = "M",
    val added: Int = 0,
    val deleted: Int = 0,
    @SerialName("hunk_header") val hunkHeader: String = "",
    val lines: List<DiffLineDTO>? = null
) {
    fun toDomain() = DiffFile(
        id = id.ifEmpty { path.ifEmpty { name } },
        name = name.ifEmpty { path.substringAfterLast('/') },
        path = path.ifEmpty { name },
        changeKind = changeKind.ifEmpty { "M" },
        added = added,
        deleted = deleted,
        hunkHeader = hunkHeader,
        lines = lines.orEmpty().map { it.toDomain() }
    )
}

@Serializable
private data class DiffListDTO(val files: List<DiffFileDTO> = emptyList())

@Serializable
private data class ThreadDTO(
    val id: String = "",
    val title: String = "",
    val snippet: String = "",
    @SerialName("repo_name") val repoName: String = "",
    val branch: String = "",
    @SerialName("base_branch") val baseBranch: String = "main",
    val workspace: String = "worktree",
    val provider: String = "claude",
    @SerialName("model_id") val modelId: String = "",
    val model: String = "",
    val effort: String = "",
    @SerialName("permission_mode") val permissionMode: String? = null,
    val status: String = "ready",
    @SerialName("updated_at") val updatedAt: String = "",
    val added: Int = 0,
    val deleted: Int = 0,
    @SerialName("pr_number") val prNumber: String = "",
    val messages: List<MessageDTO>? = null,
    @SerialName("queued_messages") val queuedMessages: List<MessageDTO>? = null,
    @SerialName("can_manage_queue") val canManageQueue: Boolean = false,
    val diffs: List<DiffFileDTO>? = null,
    val unread: Boolean = false
) {
    fun toDomain(): AgentThread {
        val prov = AgentProvider.fromApiId(provider)
        val ts = RelativeTimeFormatter.format(updatedAt)
        return AgentThread(
            id = id,
            title = title.ifEmpty { branch.ifEmpty { prov.displayName } },
            snippet = snippet,
            repoName = repoName,
            branch = branch,
            baseBranch = baseBranch.ifEmpty { "main" },
            workspace = workspace.ifEmpty { "worktree" },
            provider = prov,
            modelID = modelId,
            model = model.ifEmpty { prov.defaultModel },
            effort = effort,
            hostPermissionMode = permissionMode,
            status = ThreadStatus.fromApi(status),
            timeLabel = ts,
            added = added,
            deleted = deleted,
            prNumber = prNumber.ifEmpty { null },
            messages = messages.orEmpty().map { it.toDomain() },
            diffs = diffs.orEmpty().map { it.toDomain() },
            queuedMessages = queuedMessages?.map { it.toDomain() },
            canManageQueue = canManageQueue,
            unread = unread
        )
    }
}

@Serializable
private data class ApprovalDTO(
    val id: String = "",
    @SerialName("thread_id") val threadId: String = "",
    @SerialName("repo_name") val repoName: String = "",
    val branch: String = "",
    @SerialName("worktree_relative_path") val worktreeRelativePath: String = "",
    val provider: String = "claude",
    @SerialName("tool_name") val toolName: String = "PreToolUse",
    val command: String = "",
    @SerialName("created_at") val createdAt: String = "",
    val decision: String? = null
) {
    fun toDomain() = ApprovalGate(
        id = id,
        threadID = threadId,
        repoName = repoName,
        branch = branch,
        worktreeRelativePath = worktreeRelativePath,
        provider = AgentProvider.fromApiId(provider),
        toolName = toolName.ifEmpty { "PreToolUse" },
        command = command,
        timestampText = RelativeTimeFormatter.format(createdAt).ifEmpty { "刚刚" },
        decision = ApprovalDecision.fromApi(decision)
    )
}

@Serializable
private data class SnapshotDTO(
    val host: HostInfoDTO = HostInfoDTO(),
    val repos: List<RepoDTO>? = null,
    val agents: List<AgentInfoDTO>? = null,
    val threads: List<ThreadDTO>? = null,
    val approvals: List<ApprovalDTO>? = null
) {
    fun toDomain(baseUrl: String, latencyMs: Int): WorkspaceSnapshot {
        val profile = HostProfile(
            id = host.id,
            name = host.name,
            tailscaleHost = host.tailscaleHost.ifEmpty { baseUrl },
            latencyMs = latencyMs,
            isOnline = host.online,
            sseConnected = true,
            version = host.version,
            latencyHistory = List(10) { latencyMs.toDouble() }
        )
        return WorkspaceSnapshot(
            host = profile,
            repos = repos.orEmpty().map { it.toDomain() },
            agents = agents.orEmpty().map { it.toDomain() },
            threads = threads.orEmpty().map { it.toDomain() },
            approvals = approvals.orEmpty().map { it.toDomain() }
        )
    }
}

@Serializable
private data class DevicesListDTO(val devices: List<PairedDeviceDTO>? = null)

@Serializable
private data class PairedDeviceDTO(
    val id: String = "",
    val name: String = "",
    @SerialName("paired_at") val pairedAt: String = "",
    @SerialName("last_seen_at") val lastSeenAt: String = ""
) {
    fun toDomain(currentDeviceId: String) = PairedDeviceInfo(
        id = id,
        name = name.ifEmpty { id },
        pairedAtText = RelativeTimeFormatter.format(pairedAt),
        lastSeenText = RelativeTimeFormatter.format(lastSeenAt),
        isCurrentDevice = id == currentDeviceId
    )
}
