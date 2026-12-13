package com.xiaoxi.mycode.data

import com.xiaoxi.mycode.model.*

data class WorkspaceSnapshot(
    val host: HostProfile,
    val repos: List<HostRepo>,
    val agents: List<HostAgent>,
    val threads: List<AgentThread>,
    val approvals: List<ApprovalGate>
)

interface MyCodeBackendClient {
    suspend fun fetchSnapshot(refreshDiffs: Boolean = false): WorkspaceSnapshot
    suspend fun fetchThread(id: String): AgentThread
    suspend fun fetchThreadDiffs(id: String): List<DiffFile>
    suspend fun listDirectory(path: String = ""): HostDirListing
    suspend fun registerRepo(path: String): HostRepo
    suspend fun answerQuestion(threadID: String, questionID: String, answers: List<AgentQuestionAnswer>?)
    suspend fun resolveApproval(id: String, decision: ApprovalDecision)
    suspend fun sendMessage(
        threadID: String,
        text: String,
        chips: List<ComposerChip>,
        mode: PermissionMode
    ): String

    suspend fun cancelThread(threadID: String) {}
    suspend fun createThread(draft: NewTaskDraft): AgentThread
    suspend fun updateThreadModel(
        threadID: String,
        modelID: String,
        modelLabel: String,
        effort: String
    ): AgentThread

    suspend fun deleteThread(threadID: String, removeWorktree: Boolean, discardIgnored: Boolean = false)
    suspend fun fetchDevices(): List<PairedDeviceInfo> = emptyList()
    suspend fun revokeDevice(id: String) {}
}

internal suspend fun MyCodeBackendClient.devicesAfterPairing(
    current: PairedHostCredentials,
    previous: PairedHostCredentials?
): List<PairedDeviceInfo> {
    val devices = fetchDevices()
    // Older pairings may have no client ID. Only retire the exact local credential on this host.
    if (previous == null || previous.baseURL != current.baseURL || previous.deviceID == current.deviceID ||
        devices.none { it.id == previous.deviceID && !it.isCurrentDevice }
    ) return devices
    return try {
        revokeDevice(previous.deviceID)
        devices.filterNot { it.id == previous.deviceID }
    } catch (e: kotlinx.coroutines.CancellationException) {
        throw e
    } catch (_: Exception) {
        devices
    }
}
