package com.xiaoxi.mycode.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.*
import androidx.compose.material3.*
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.xiaoxi.mycode.model.*
import com.xiaoxi.mycode.store.MyCodeStore
import com.xiaoxi.mycode.store.MyCodeUiState
import com.xiaoxi.mycode.ui.components.*
import com.xiaoxi.mycode.ui.theme.LocalMyCodeL10n
import com.xiaoxi.mycode.ui.theme.LocalMyCodePalette
import kotlinx.coroutines.launch

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun InboxScreen(
    store: MyCodeStore,
    state: MyCodeUiState
) {
    val pal = LocalMyCodePalette.current
    val l10n = LocalMyCodeL10n.current
    val scope = rememberCoroutineScope()
    var pendingDelete by remember { mutableStateOf<AgentThread?>(null) }
    var pendingIgnoredDelete by remember { mutableStateOf<Pair<String, Int>?>(null) }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(pal.stage)
    ) {
        // Header bar: Large Title + unified 3-state Host status pill
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .statusBarsPadding()
                .padding(horizontal = 18.dp, vertical = 12.dp),
            verticalAlignment = Alignment.CenterVertically
        ) {
            Text(
                text = l10n.t("inbox.title"),
                fontSize = 28.sp,
                fontWeight = FontWeight.Bold,
                letterSpacing = (-0.6).sp,
                color = pal.text
            )
            Spacer(Modifier.weight(1f))
            HostStatusPill(
                state = state,
                onClick = {
                    when (state.connectionState) {
                        HostConnectionState.DISCONNECTED -> store.setShowQRPairingSheet(true)
                        HostConnectionState.RECONNECTING, HostConnectionState.OFFLINE ->
                            scope.launch { store.reconnectNow() }
                        HostConnectionState.LIVE -> store.setActiveTab(RootTab.HOST)
                    }
                }
            )
        }

        // Pinned segmented filter stays fixed while scrolling threads
        if (state.isLiveMode) {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(pal.stage)
                    .padding(horizontal = 16.dp)
                    .padding(bottom = 10.dp)
            ) {
                MyCodeSegmented(
                    options = InboxFilter.entries,
                    selected = state.inboxFilter,
                    onSelect = { store.setInboxFilter(it) },
                    labelOf = { filter ->
                        when (filter) {
                            InboxFilter.ALL -> l10n.tf("inbox.filterAll", mapOf("count" to "${state.threads.size}"))
                            InboxFilter.ACTIVE -> l10n.tf("inbox.filterActive", mapOf("count" to "${state.runningThreadCount}"))
                            InboxFilter.READY -> l10n.tf("inbox.filterReady", mapOf("count" to "${state.readyThreadCount}"))
                        }
                    }
                )
            }
            HorizontalDivider(thickness = 1.dp, color = pal.borderSubtle)
        }

        PullToRefreshBox(
            isRefreshing = state.isSyncing,
            onRefresh = { scope.launch { store.refreshSnapshot(forceDiffs = true) } },
            modifier = Modifier.weight(1f)
        ) {
            LazyColumn(
                modifier = Modifier.fillMaxSize(),
                contentPadding = PaddingValues(start = 16.dp, end = 16.dp, top = 12.dp, bottom = 112.dp),
                verticalArrangement = Arrangement.spacedBy(10.dp)
            ) {
                if (!state.isLiveMode) {
                    item(key = "unpaired") {
                        UnpairedHeroCard(onConnect = { store.setShowQRPairingSheet(true) })
                    }
                } else {
                    val pending = state.pendingApprovals
                    if (pending.isNotEmpty()) {
                        item(key = "approvals-hdr") {
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .padding(horizontal = 4.dp),
                                verticalAlignment = Alignment.CenterVertically
                            ) {
                                Text(
                                    text = l10n.t("inbox.approvalsTitle"),
                                    fontSize = 12.sp,
                                    fontWeight = FontWeight.SemiBold,
                                    color = pal.textMuted
                                )
                                Spacer(Modifier.weight(1f))
                                Row(
                                    modifier = Modifier
                                        .clip(CircleShape)
                                        .background(pal.warningBg)
                                        .padding(horizontal = 8.dp, vertical = 3.dp),
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(4.dp)
                                ) {
                                    Icon(Icons.Rounded.PanTool, null, tint = pal.warning, modifier = Modifier.size(11.dp))
                                    Text(
                                        text = l10n.tf("inbox.approvalsBlocked", mapOf("count" to "${pending.size}")),
                                        fontSize = 11.sp,
                                        fontWeight = FontWeight.SemiBold,
                                        color = pal.warning
                                    )
                                }
                            }
                        }
                        itemsIndexed(pending, key = { _, g -> "ap-${g.id}" }) { _, gate ->
                            ApprovalGateHeroCard(
                                gate = gate,
                                onDecision = { dec -> scope.launch { store.resolveApprovalWithAuth(gate.id, dec) } }
                            )
                        }
                    } else {
                        val resolved = state.approvals.firstOrNull { !it.isPending }
                        if (resolved != null) {
                            item(key = "ap-resolved-${resolved.id}") {
                                ResolvedApprovalBar(gate = resolved)
                            }
                        }
                    }

                    val active = state.filteredActiveThreads
                    if (active.isNotEmpty()) {
                        item(key = "hdr-active") {
                            SectionHeader(l10n.t("inbox.sectionActive"), active.size)
                        }
                        itemsIndexed(active, key = { _, t -> "act-${t.id}" }) { idx, thread ->
                            SwipeDeleteThreadCard(
                                thread = thread,
                                isFirst = idx == 0,
                                isLast = idx == active.lastIndex,
                                onTap = { store.openThread(thread.id) },
                                onToggleUnread = { scope.launch { store.setThreadUnread(thread.id, !thread.unread) } },
                                onRequestDelete = { pendingDelete = thread }
                            )
                        }
                    }

                    val ready = state.filteredReadyThreads
                    if (ready.isNotEmpty()) {
                        item(key = "hdr-ready") {
                            SectionHeader(l10n.t("inbox.sectionReady"), ready.size)
                        }
                        itemsIndexed(ready, key = { _, t -> "rdy-${t.id}" }) { idx, thread ->
                            SwipeDeleteThreadCard(
                                thread = thread,
                                isFirst = idx == 0,
                                isLast = idx == ready.lastIndex,
                                onTap = { store.openThread(thread.id) },
                                onToggleUnread = { scope.launch { store.setThreadUnread(thread.id, !thread.unread) } },
                                onRequestDelete = { pendingDelete = thread }
                            )
                        }
                    }

                    if (active.isEmpty() && ready.isEmpty()) {
                        item(key = "empty-threads") {
                            EmptyInboxCard(onCreate = { store.setShowNewTaskSheet(true) })
                        }
                    }
                }
            }
        }
    }

    // Centered native AlertDialog for deleting a session (and optionally its Git worktree)
    pendingDelete?.let { target ->
        AlertDialog(
            onDismissRequest = { pendingDelete = null },
            containerColor = pal.surface,
            titleContentColor = pal.text,
            textContentColor = pal.textSecondary,
            title = {
                Text(
                    text = l10n.tf("inbox.deleteConfirmTitle", mapOf("title" to target.title)),
                    fontSize = 16.sp,
                    fontWeight = FontWeight.SemiBold
                )
            },
            text = {
                Text(
                    text = if (target.workspace == "worktree") l10n.t("inbox.deleteWorktreeMsg") else l10n.t("inbox.deleteSessionMsg"),
                    fontSize = 13.sp
                )
            },
            confirmButton = {
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    if (target.workspace == "worktree") {
                        TextButton(onClick = {
                            val tid = target.id
                            pendingDelete = null
                            scope.launch {
                                store.deleteThread(tid, removeWorktree = true)?.let { count ->
                                    pendingIgnoredDelete = tid to count
                                }
                            }
                        }) {
                            Text(l10n.t("inbox.deleteWithWorktree"), color = pal.danger, fontWeight = FontWeight.SemiBold)
                        }
                    }
                    TextButton(onClick = {
                        val tid = target.id
                        pendingDelete = null
                        scope.launch { store.deleteThread(tid, removeWorktree = false) }
                    }) {
                        Text(l10n.t("inbox.deleteSessionOnly"), color = pal.danger, fontWeight = FontWeight.SemiBold)
                    }
                }
            },
            dismissButton = {
                TextButton(onClick = { pendingDelete = null }) {
                    Text(l10n.t("common.cancel"), color = pal.textSecondary)
                }
            }
        )
    }
    pendingIgnoredDelete?.let { (threadId, count) ->
        AlertDialog(
            onDismissRequest = { pendingIgnoredDelete = null },
            containerColor = pal.surface,
            titleContentColor = pal.text,
            textContentColor = pal.textSecondary,
            title = { Text(l10n.t("confirm.deleteWorktreeTitle")) },
            text = { Text(l10n.tf("confirm.worktreeIgnored", mapOf("count" to count.toString()))) },
            confirmButton = {
                TextButton(onClick = {
                    pendingIgnoredDelete = null
                    scope.launch { store.deleteThread(threadId, removeWorktree = true, discardIgnored = true) }
                }) {
                    Text(l10n.t("confirm.worktreeDeleteAnyway"), color = pal.danger, fontWeight = FontWeight.SemiBold)
                }
            },
            dismissButton = {
                TextButton(onClick = { pendingIgnoredDelete = null }) {
                    Text(l10n.t("common.cancel"), color = pal.textSecondary)
                }
            }
        )
    }
}

@Composable
private fun HostStatusPill(state: MyCodeUiState, onClick: () -> Unit) {
    val pal = LocalMyCodePalette.current
    val l10n = LocalMyCodeL10n.current
    val conn = state.connectionState
    val dot = when (conn) {
        HostConnectionState.LIVE -> pal.success
        HostConnectionState.RECONNECTING -> pal.warning
        HostConnectionState.OFFLINE -> pal.danger
        HostConnectionState.DISCONNECTED -> pal.borderStrong
    }
    val text = when (conn) {
        HostConnectionState.LIVE -> state.host?.let { "${it.name} · ${it.latencyMs}ms" } ?: l10n.t("conn.connectedFallback")
        HostConnectionState.RECONNECTING -> l10n.t("conn.reconnecting")
        HostConnectionState.OFFLINE -> l10n.t("conn.offline")
        HostConnectionState.DISCONNECTED -> l10n.t("conn.unpairedPill")
    }
    val fg = when (conn) {
        HostConnectionState.RECONNECTING -> pal.warning
        HostConnectionState.OFFLINE -> pal.danger
        else -> pal.textSecondary
    }
    val borderCol = if (conn == HostConnectionState.RECONNECTING) pal.warningBorder else pal.border

    Row(
        modifier = Modifier
            .clip(CircleShape)
            .background(pal.surface)
            .border(1.dp, borderCol, CircleShape)
            .clickable { onClick() }
            .padding(horizontal = 11.dp, vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(6.dp)
    ) {
        Box(modifier = Modifier.size(7.dp).clip(CircleShape).background(dot))
        Text(
            text = text,
            fontSize = 11.5.sp,
            fontWeight = FontWeight.Medium,
            fontFamily = FontFamily.Monospace,
            color = fg,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis
        )
    }
}

@Composable
private fun SectionHeader(title: String, count: Int) {
    val pal = LocalMyCodePalette.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .padding(horizontal = 4.dp, vertical = 4.dp),
        verticalAlignment = Alignment.CenterVertically
    ) {
        Text(title, fontSize = 12.sp, fontWeight = FontWeight.SemiBold, color = pal.textMuted)
        Spacer(Modifier.weight(1f))
        Text("$count", fontSize = 11.5.sp, fontFamily = FontFamily.Monospace, color = pal.textMuted)
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun SwipeDeleteThreadCard(
    thread: AgentThread,
    isFirst: Boolean,
    isLast: Boolean,
    onTap: () -> Unit,
    onToggleUnread: () -> Unit,
    onRequestDelete: () -> Unit
) {
    val pal = LocalMyCodePalette.current
    val l10n = LocalMyCodeL10n.current
    val shape = RoundedCornerShape(
        topStart = if (isFirst) 18.dp else 10.dp,
        topEnd = if (isFirst) 18.dp else 10.dp,
        bottomStart = if (isLast) 18.dp else 10.dp,
        bottomEnd = if (isLast) 18.dp else 10.dp
    )

    val scope = rememberCoroutineScope()
    var showMenu by remember { mutableStateOf(false) }
    val dismissState = rememberSwipeToDismissBoxState()

    // Strictly right-swipe only (StartToEnd) matching iOS behavior.
    SwipeToDismissBox(
        state = dismissState,
        enableDismissFromStartToEnd = true,
        enableDismissFromEndToStart = false,
        onDismiss = { value ->
            if (value == SwipeToDismissBoxValue.StartToEnd) {
                onRequestDelete()
            }
            // Snap back so confirmation dialog governs actual removal
            scope.launch { dismissState.reset() }
        },
        modifier = Modifier.clip(shape),
        backgroundContent = {
            Row(
                modifier = Modifier
                    .fillMaxSize()
                    .background(pal.danger)
                    .padding(horizontal = 20.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp)
            ) {
                Icon(Icons.Rounded.Delete, contentDescription = null, tint = Color.White, modifier = Modifier.size(20.dp))
                Text(l10n.t("inbox.delete"), color = Color.White, fontWeight = FontWeight.SemiBold, fontSize = 13.sp)
            }
        }
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .clip(shape)
                .background(pal.surface)
                .border(1.dp, pal.border, shape)
                .combinedClickable(onClick = onTap, onLongClick = { showMenu = true })
                .padding(horizontal = 14.dp, vertical = 13.dp),
            verticalAlignment = Alignment.Top,
            horizontalArrangement = Arrangement.spacedBy(11.dp)
        ) {
            Box {
                ProviderAvatarBadge(provider = thread.provider, status = thread.status, size = 34.dp)
                DropdownMenu(expanded = showMenu, onDismissRequest = { showMenu = false }) {
                    DropdownMenuItem(
                        text = { Text(l10n.t(if (thread.unread) "inbox.markRead" else "inbox.markUnread")) },
                        onClick = {
                            showMenu = false
                            onToggleUnread()
                        }
                    )
                }
            }

            Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    if (thread.unread) {
                        val label = l10n.t("inbox.unread")
                        Box(Modifier.size(8.dp).background(pal.unread, CircleShape).semantics { contentDescription = label })
                    }
                    Text(
                        text = thread.title,
                        fontSize = 14.5.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = pal.text,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.weight(1f)
                    )
                    if (thread.timeLabel.isNotBlank()) {
                        Text(
                            text = thread.timeLabel,
                            fontSize = 11.sp,
                            fontFamily = FontFamily.Monospace,
                            color = pal.textMuted
                        )
                    }
                }

                if (thread.snippet.isNotBlank()) {
                    Text(
                        text = thread.snippet,
                        fontSize = 12.sp,
                        color = if (thread.status == ThreadStatus.RUNNING) pal.text else pal.textSecondary,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis
                    )
                }

                Row(
                    modifier = Modifier.padding(top = 2.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp)
                ) {
                    Text(
                        text = "${thread.repoName} / ${thread.branch}",
                        fontSize = 10.5.sp,
                        fontFamily = FontFamily.Monospace,
                        color = pal.textSecondary,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier
                            .weight(1f, fill = false)
                            .clip(RoundedCornerShape(6.dp))
                            .background(pal.surfaceMuted)
                            .padding(horizontal = 7.dp, vertical = 3.dp)
                    )
                    Spacer(Modifier.weight(1f))
                    if (thread.added > 0 || thread.deleted > 0) {
                        Row(horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                            Text("+${thread.added}", fontSize = 11.sp, fontWeight = FontWeight.SemiBold, fontFamily = FontFamily.Monospace, color = pal.success)
                            Text("-${thread.deleted}", fontSize = 11.sp, fontWeight = FontWeight.SemiBold, fontFamily = FontFamily.Monospace, color = pal.danger)
                        }
                    }
                    if (thread.status != ThreadStatus.READY || thread.prNumber != null) {
                        MyCodeStatusPill(status = thread.status, prNumber = thread.prNumber)
                    }
                }
            }
        }
    }
}

@Composable
fun ApprovalGateHeroCard(
    gate: ApprovalGate,
    onDecision: (ApprovalDecision) -> Unit
) {
    val pal = LocalMyCodePalette.current
    val l10n = LocalMyCodeL10n.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(20.dp))
            .background(pal.surface)
            .border(1.dp, pal.warningBorder, RoundedCornerShape(20.dp))
            .padding(15.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp)
    ) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            ProviderBrandIcon(provider = gate.provider, size = 16.dp)
            Text(
                text = "${gate.provider.displayName} · ${gate.toolName}",
                fontSize = 13.sp,
                fontWeight = FontWeight.SemiBold,
                color = pal.text
            )
            Spacer(Modifier.weight(1f))
            Text(gate.timestampText, fontSize = 11.sp, fontFamily = FontFamily.Monospace, color = pal.textMuted)
        }

        Text(
            text = "${gate.repoName} · ${gate.branch}",
            fontSize = 11.5.sp,
            fontFamily = FontFamily.Monospace,
            color = pal.textMuted
        )

        Text(
            text = "$ ${gate.command}",
            fontSize = 12.sp,
            fontFamily = FontFamily.Monospace,
            color = pal.text,
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(12.dp))
                .background(pal.codeBg)
                .border(1.dp, pal.borderSubtle, RoundedCornerShape(12.dp))
                .padding(horizontal = 11.dp, vertical = 9.dp)
        )

        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            MyCodeSecondaryButton(l10n.t("approval.deny"), modifier = Modifier.weight(1f), minHeight = 40.dp) {
                onDecision(ApprovalDecision.DENIED)
            }
            MyCodeSecondaryButton(l10n.t("approval.always"), modifier = Modifier.weight(1f), minHeight = 40.dp) {
                onDecision(ApprovalDecision.ALWAYS_ALLOWED)
            }
            MyCodePrimaryButton(l10n.t("approval.allow"), icon = Icons.Rounded.Check, modifier = Modifier.weight(1f), minHeight = 40.dp) {
                onDecision(ApprovalDecision.APPROVED)
            }
        }
    }
}

@Composable
fun ResolvedApprovalBar(gate: ApprovalGate) {
    val pal = LocalMyCodePalette.current
    val l10n = LocalMyCodeL10n.current
    val isDenied = gate.decision == ApprovalDecision.DENIED
    val label = when (gate.decision) {
        ApprovalDecision.ALWAYS_ALLOWED -> l10n.t("approval.badgeAlways")
        ApprovalDecision.DENIED -> l10n.t("approval.badgeDenied")
        else -> l10n.t("approval.badgeAllowed")
    }
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(14.dp))
            .background(pal.surface)
            .border(1.dp, pal.border, RoundedCornerShape(14.dp))
            .padding(horizontal = 13.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp)
    ) {
        Text(
            text = label,
            fontSize = 11.sp,
            fontWeight = FontWeight.SemiBold,
            color = if (isDenied) pal.danger else pal.success,
            modifier = Modifier
                .clip(CircleShape)
                .background(if (isDenied) pal.dangerBg else pal.successBg)
                .padding(horizontal = 8.dp, vertical = 3.dp)
        )
        Text(
            text = gate.command,
            fontSize = 11.5.sp,
            fontFamily = FontFamily.Monospace,
            color = pal.textSecondary,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f)
        )
    }
}

@Composable
private fun UnpairedHeroCard(onConnect: () -> Unit) {
    val pal = LocalMyCodePalette.current
    val l10n = LocalMyCodeL10n.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(20.dp))
            .background(pal.surface)
            .border(1.dp, pal.border, RoundedCornerShape(20.dp))
            .padding(horizontal = 22.dp, vertical = 28.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(12.dp)
    ) {
        MyCodeLogoMark(size = 44.dp)
        Text(l10n.t("inbox.unpairedTitle"), fontSize = 17.sp, fontWeight = FontWeight.Bold, color = pal.text)
        Text(
            text = l10n.t("inbox.unpairedDesc"),
            fontSize = 13.sp,
            color = pal.textSecondary,
            textAlign = TextAlign.Center,
            lineHeight = 19.sp
        )
        MyCodePrimaryButton(
            text = l10n.t("inbox.connectCTA"),
            icon = Icons.Rounded.QrCodeScanner,
            modifier = Modifier.fillMaxWidth().padding(top = 4.dp),
            minHeight = 46.dp,
            onClick = onConnect
        )
    }
}

@Composable
private fun EmptyInboxCard(onCreate: () -> Unit) {
    val pal = LocalMyCodePalette.current
    val l10n = LocalMyCodeL10n.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(18.dp))
            .background(pal.surface)
            .border(1.dp, pal.border, RoundedCornerShape(18.dp))
            .padding(horizontal = 20.dp, vertical = 28.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(10.dp)
    ) {
        Icon(Icons.Rounded.Inbox, null, tint = pal.textMuted, modifier = Modifier.size(30.dp))
        Text(l10n.t("inbox.emptyTitle"), fontSize = 15.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
        Text(l10n.t("inbox.emptyDesc"), fontSize = 12.5.sp, color = pal.textSecondary, textAlign = TextAlign.Center)
        MyCodeSecondaryButton(l10n.t("newTask.title"), icon = Icons.Rounded.Add, onClick = onCreate)
    }
}
