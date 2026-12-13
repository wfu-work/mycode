package com.xiaoxi.mycode.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.CheckCircleOutline
import androidx.compose.material.icons.rounded.Refresh
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.xiaoxi.mycode.model.AgentThread
import com.xiaoxi.mycode.model.DiffLine
import com.xiaoxi.mycode.store.MyCodeStore
import com.xiaoxi.mycode.store.MyCodeUiState
import com.xiaoxi.mycode.ui.components.*
import com.xiaoxi.mycode.ui.theme.LocalMyCodeL10n
import com.xiaoxi.mycode.ui.theme.LocalMyCodePalette
import kotlinx.coroutines.launch

@Composable
fun DiffReviewView(
    store: MyCodeStore,
    state: MyCodeUiState,
    thread: AgentThread
) {
    val pal = LocalMyCodePalette.current
    val l10n = LocalMyCodeL10n.current
    val scope = rememberCoroutineScope()
    val activeFile = state.selectedDiffFile(thread)

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(pal.background)
            .navigationBarsPadding()
    ) {
        // Toolbar: stats + quote in chat + wrap lines
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 14.dp, vertical = 9.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp)
        ) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                Text(l10n.tf("diff.filesCount", mapOf("count" to "${thread.diffs.size}")), fontSize = 12.sp, fontWeight = FontWeight.Medium, color = pal.textSecondary)
                Text("+${thread.added}", fontSize = 12.sp, fontWeight = FontWeight.SemiBold, fontFamily = FontFamily.Monospace, color = pal.success)
                Text("-${thread.deleted}", fontSize = 12.sp, fontWeight = FontWeight.SemiBold, fontFamily = FontFamily.Monospace, color = pal.danger)
                MyCodeDiffSquares(thread.added, thread.deleted)
            }
            Spacer(Modifier.weight(1f))
            if (activeFile != null) {
                Text(
                    text = l10n.t("diff.quoteInChat"),
                    fontSize = 11.sp,
                    fontWeight = FontWeight.Medium,
                    color = pal.text,
                    modifier = Modifier
                        .clip(CircleShape)
                        .background(pal.surface)
                        .border(1.dp, pal.border, CircleShape)
                        .clickable { store.quoteFileInChat(activeFile) }
                        .padding(horizontal = 10.dp, vertical = 5.dp)
                )
                Text(
                    text = if (state.diffWrapLines) l10n.t("diff.wrapOn") else l10n.t("diff.wrapOff"),
                    fontSize = 11.sp,
                    fontWeight = FontWeight.Medium,
                    color = pal.textSecondary,
                    modifier = Modifier
                        .clip(CircleShape)
                        .background(pal.surface)
                        .border(1.dp, pal.border, CircleShape)
                        .clickable { store.toggleDiffWrapLines() }
                        .padding(horizontal = 10.dp, vertical = 5.dp)
                )
            }
        }

        if (thread.diffs.isNotEmpty()) {
            LazyRow(
                contentPadding = PaddingValues(horizontal = 14.dp, vertical = 6.dp),
                horizontalArrangement = Arrangement.spacedBy(6.dp)
            ) {
                items(thread.diffs, key = { it.id }) { file ->
                    val selected = file.id == activeFile?.id
                    val kindBg = when {
                        selected -> Color.White.copy(alpha = 0.18f)
                        file.changeKind == "A" -> pal.successBg
                        else -> pal.warningBg
                    }
                    val kindFg = when {
                        selected -> pal.primaryText
                        file.changeKind == "A" -> pal.success
                        else -> pal.warning
                    }
                    Row(
                        modifier = Modifier
                            .clip(CircleShape)
                            .background(if (selected) pal.primaryBg else pal.surface)
                            .border(1.dp, if (selected) Color.Transparent else pal.border, CircleShape)
                            .clickable { store.selectDiffFile(thread.id, file.id) }
                            .padding(horizontal = 11.dp, vertical = 6.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(6.dp)
                    ) {
                        Box(
                            modifier = Modifier
                                .size(16.dp)
                                .clip(RoundedCornerShape(4.dp))
                                .background(kindBg),
                            contentAlignment = Alignment.Center
                        ) {
                            Text(file.changeKind, fontSize = 10.sp, fontWeight = FontWeight.Bold, fontFamily = FontFamily.Monospace, color = kindFg)
                        }
                        Text(file.name, fontSize = 11.5.sp, fontWeight = FontWeight.Medium, fontFamily = FontFamily.Monospace, color = if (selected) pal.primaryText else pal.textSecondary)
                        Text("+${file.added} -${file.deleted}", fontSize = 11.sp, fontFamily = FontFamily.Monospace, color = (if (selected) pal.primaryText else pal.textSecondary).copy(alpha = 0.72f))
                    }
                }
            }
        }
        HorizontalDivider(thickness = 1.dp, color = pal.borderSubtle)

        // Diff viewport or full-height empty state
        Box(modifier = Modifier.weight(1f).fillMaxWidth()) {
            if (activeFile != null) {
                val ext = activeFile.name.substringAfterLast('.', "go")
                val hScroll = rememberScrollState()
                SelectionContainer {
                    LazyColumn(
                        modifier = Modifier
                            .fillMaxSize()
                            .then(if (!state.diffWrapLines) Modifier.horizontalScroll(hScroll) else Modifier),
                        contentPadding = PaddingValues(bottom = 16.dp)
                    ) {
                        item(key = "hunk-${activeFile.id}") {
                            Text(
                                text = "${activeFile.path} · ${activeFile.hunkHeader}",
                                fontSize = 11.sp,
                                fontFamily = FontFamily.Monospace,
                                color = pal.textMuted,
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .background(pal.diffHunkBg)
                                    .padding(horizontal = 12.dp, vertical = 7.dp)
                            )
                            HorizontalDivider(thickness = 1.dp, color = pal.borderSubtle)
                        }
                        items(activeFile.lines, key = { it.id }) { line ->
                            val (sign, bg, signColor) = when (line.kind) {
                                DiffLine.Kind.ADDITION -> Triple("+", pal.diffAddBg, pal.success)
                                DiffLine.Kind.DELETION -> Triple("-", pal.diffDelBg, pal.danger)
                                DiffLine.Kind.CONTEXT -> Triple(" ", Color.Transparent, pal.textMuted)
                            }
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .background(bg)
                                    .padding(horizontal = 8.dp, vertical = 2.dp),
                                verticalAlignment = Alignment.Top
                            ) {
                                Text(
                                    text = "${line.lineNumber}",
                                    fontSize = 11.sp,
                                    fontFamily = FontFamily.Monospace,
                                    color = pal.textMuted.copy(alpha = 0.65f),
                                    textAlign = TextAlign.End,
                                    modifier = Modifier.width(34.dp).padding(end = 8.dp)
                                )
                                Text(
                                    text = sign,
                                    fontSize = 11.5.sp,
                                    fontWeight = FontWeight.Bold,
                                    fontFamily = FontFamily.Monospace,
                                    color = signColor,
                                    modifier = Modifier.width(14.dp)
                                )
                                Text(
                                    text = MyCodeSyntaxHighlighter.highlightLine(line.text, ext, pal),
                                    fontSize = 11.5.sp,
                                    fontFamily = FontFamily.Monospace,
                                    softWrap = state.diffWrapLines
                                )
                            }
                        }
                    }
                }
            } else {
                Column(
                    modifier = Modifier.fillMaxSize().padding(28.dp),
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.Center
                ) {
                    Icon(Icons.Rounded.CheckCircleOutline, null, tint = pal.textMuted, modifier = Modifier.size(34.dp))
                    Spacer(Modifier.height(10.dp))
                    Text(l10n.t("diff.emptyTitle"), fontSize = 15.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
                    Spacer(Modifier.height(4.dp))
                    Text(l10n.t("diff.emptyDesc"), fontSize = 12.5.sp, color = pal.textSecondary, textAlign = TextAlign.Center)
                    Spacer(Modifier.height(14.dp))
                    MyCodeSecondaryButton(l10n.t("diff.refreshStatus"), icon = Icons.Rounded.Refresh) {
                        scope.launch { store.loadThreadDetailIfLive(thread.id) }
                    }
                }
            }
        }
    }
}
