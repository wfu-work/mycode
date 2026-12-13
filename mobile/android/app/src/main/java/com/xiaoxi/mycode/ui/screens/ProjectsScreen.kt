package com.xiaoxi.mycode.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.Add
import androidx.compose.material.icons.rounded.Folder
import androidx.compose.material.icons.rounded.QrCodeScanner
import androidx.compose.material3.*
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.xiaoxi.mycode.model.AgentThread
import com.xiaoxi.mycode.store.MyCodeStore
import com.xiaoxi.mycode.store.MyCodeUiState
import com.xiaoxi.mycode.ui.components.MyCodePrimaryButton
import com.xiaoxi.mycode.ui.components.ProviderAvatarBadge
import com.xiaoxi.mycode.ui.theme.LocalMyCodeL10n
import com.xiaoxi.mycode.ui.theme.LocalMyCodePalette
import kotlinx.coroutines.launch

private data class RepoGroup(
    val name: String,
    val baseBranch: String,
    val path: String?,
    val threads: List<AgentThread>
)

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ProjectsScreen(
    store: MyCodeStore,
    state: MyCodeUiState
) {
    val pal = LocalMyCodePalette.current
    val l10n = LocalMyCodeL10n.current
    val scope = rememberCoroutineScope()

    val groups = remember(state.repos, state.threads) {
        val order = mutableListOf<String>()
        val byName = mutableMapOf<String, MutableList<AgentThread>>()
        val metaByName = state.repos.associateBy { it.name }
        state.repos.forEach { if (it.name !in order) order.add(it.name) }
        state.threads.forEach { th ->
            if (th.repoName !in order) order.add(th.repoName)
            byName.getOrPut(th.repoName) { mutableListOf() }.add(th)
        }
        order.map { name ->
            val meta = metaByName[name]
            val list = byName[name].orEmpty()
            RepoGroup(
                name = name,
                baseBranch = meta?.baseBranch ?: list.firstOrNull()?.baseBranch ?: "main",
                path = meta?.path,
                threads = list
            )
        }
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(pal.stage)
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .statusBarsPadding()
                .padding(horizontal = 18.dp, vertical = 12.dp),
            verticalAlignment = Alignment.CenterVertically
        ) {
            Text(
                text = l10n.t("projects.title"),
                fontSize = 28.sp,
                fontWeight = FontWeight.Bold,
                letterSpacing = (-0.6).sp,
                color = pal.text
            )
            Spacer(Modifier.weight(1f))
            Box(
                modifier = Modifier
                    .size(36.dp)
                    .clip(RoundedCornerShape(10.dp))
                    .background(pal.surface)
                    .border(1.dp, pal.border, RoundedCornerShape(10.dp))
                    .clickable {
                        if (state.isLiveMode) store.setShowNewTaskSheet(true)
                        else store.setShowQRPairingSheet(true)
                    },
                contentAlignment = Alignment.Center
            ) {
                Icon(Icons.Rounded.Add, contentDescription = l10n.t("projects.newWorktree"), tint = pal.text, modifier = Modifier.size(18.dp))
            }
        }

        PullToRefreshBox(
            isRefreshing = state.isSyncing,
            onRefresh = { scope.launch { store.refreshSnapshot(forceDiffs = true) } },
            modifier = Modifier.weight(1f)
        ) {
            LazyColumn(
                modifier = Modifier.fillMaxSize(),
                contentPadding = PaddingValues(start = 16.dp, end = 16.dp, top = 6.dp, bottom = 112.dp),
                verticalArrangement = Arrangement.spacedBy(12.dp)
            ) {
                if (!state.isLiveMode) {
                    item {
                        Column(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(18.dp))
                                .background(pal.surface)
                                .border(1.dp, pal.border, RoundedCornerShape(18.dp))
                                .padding(horizontal = 22.dp, vertical = 30.dp),
                            horizontalAlignment = Alignment.CenterHorizontally,
                            verticalArrangement = Arrangement.spacedBy(10.dp)
                        ) {
                            Icon(Icons.Rounded.Folder, null, tint = pal.textMuted, modifier = Modifier.size(30.dp))
                            Text(l10n.t("projects.unpairedTitle"), fontSize = 15.5.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
                            Text(l10n.t("projects.unpairedDesc"), fontSize = 12.5.sp, color = pal.textSecondary, textAlign = TextAlign.Center)
                            MyCodePrimaryButton(l10n.t("inbox.connectCTA"), icon = Icons.Rounded.QrCodeScanner) {
                                store.setShowQRPairingSheet(true)
                            }
                        }
                    }
                } else if (groups.isEmpty()) {
                    item {
                        Column(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(18.dp))
                                .background(pal.surface)
                                .border(1.dp, pal.border, RoundedCornerShape(18.dp))
                                .padding(horizontal = 20.dp, vertical = 32.dp),
                            horizontalAlignment = Alignment.CenterHorizontally,
                            verticalArrangement = Arrangement.spacedBy(8.dp)
                        ) {
                            Icon(Icons.Rounded.Folder, null, tint = pal.textMuted, modifier = Modifier.size(28.dp))
                            Text(l10n.t("projects.emptyTitle"), fontSize = 15.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
                            Text(l10n.t("projects.emptyDesc"), fontSize = 12.5.sp, color = pal.textSecondary, textAlign = TextAlign.Center)
                        }
                    }
                } else {
                    groups.forEach { group ->
                        item(key = "repo-${group.name}") {
                            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                                Row(
                                    modifier = Modifier.fillMaxWidth().padding(horizontal = 4.dp),
                                    verticalAlignment = Alignment.CenterVertically
                                ) {
                                    Text(group.name, fontSize = 13.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
                                    Spacer(Modifier.weight(1f))
                                    Text(
                                        text = l10n.tf("projects.sessionsCount", mapOf("branch" to group.baseBranch, "count" to "${group.threads.size}")),
                                        fontSize = 11.5.sp,
                                        fontFamily = FontFamily.Monospace,
                                        color = pal.textMuted
                                    )
                                }

                                Column(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .clip(RoundedCornerShape(18.dp))
                                        .background(pal.surface)
                                        .border(1.dp, pal.border, RoundedCornerShape(18.dp))
                                ) {
                                    if (group.threads.isEmpty()) {
                                        Row(
                                            modifier = Modifier.fillMaxWidth().padding(horizontal = 14.dp, vertical = 13.dp),
                                            verticalAlignment = Alignment.CenterVertically,
                                            horizontalArrangement = Arrangement.spacedBy(10.dp)
                                        ) {
                                            Icon(Icons.Rounded.Folder, null, tint = pal.textMuted, modifier = Modifier.size(16.dp))
                                            Text(
                                                text = group.path ?: l10n.t("projects.noSessions"),
                                                fontSize = 11.5.sp,
                                                fontFamily = FontFamily.Monospace,
                                                color = pal.textMuted,
                                                maxLines = 1,
                                                overflow = TextOverflow.Ellipsis
                                            )
                                        }
                                    } else {
                                        group.threads.forEachIndexed { idx, thread ->
                                            Row(
                                                modifier = Modifier
                                                    .fillMaxWidth()
                                                    .clickable { store.openThread(thread.id) }
                                                    .padding(horizontal = 14.dp, vertical = 12.dp),
                                                verticalAlignment = Alignment.CenterVertically,
                                                horizontalArrangement = Arrangement.spacedBy(11.dp)
                                            ) {
                                                ProviderAvatarBadge(thread.provider, thread.status, size = 30.dp)
                                                Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                                                    Row(
                                                        verticalAlignment = Alignment.CenterVertically,
                                                        horizontalArrangement = Arrangement.spacedBy(6.dp)
                                                    ) {
                                                        if (thread.unread) {
                                                            val label = l10n.t("inbox.unread")
                                                            Box(
                                                                Modifier
                                                                    .size(8.dp)
                                                                    .background(pal.unread, CircleShape)
                                                                    .semantics { contentDescription = label }
                                                            )
                                                        }
                                                        Text(
                                                            text = thread.branch,
                                                            fontSize = 12.5.sp,
                                                            fontWeight = FontWeight.SemiBold,
                                                            fontFamily = FontFamily.Monospace,
                                                            color = pal.text,
                                                            maxLines = 1,
                                                            overflow = TextOverflow.Ellipsis
                                                        )
                                                    }
                                                    Text(
                                                        text = thread.title,
                                                        fontSize = 12.sp,
                                                        color = if (thread.unread) pal.text else pal.textSecondary,
                                                        maxLines = 1,
                                                        overflow = TextOverflow.Ellipsis
                                                    )
                                                }
                                                if (thread.added > 0 || thread.deleted > 0) {
                                                    Row(horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                                                        Text("+${thread.added}", fontSize = 11.sp, fontWeight = FontWeight.SemiBold, fontFamily = FontFamily.Monospace, color = pal.success)
                                                        Text("-${thread.deleted}", fontSize = 11.sp, fontWeight = FontWeight.SemiBold, fontFamily = FontFamily.Monospace, color = pal.danger)
                                                    }
                                                }
                                            }
                                            if (idx < group.threads.lastIndex) {
                                                HorizontalDivider(
                                                    modifier = Modifier.padding(start = 54.dp, end = 14.dp),
                                                    thickness = 1.dp,
                                                    color = pal.borderSubtle
                                                )
                                            }
                                        }
                                    }
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}
