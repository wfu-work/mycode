package com.xiaoxi.mycode.ui.screens

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.*
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.xiaoxi.mycode.model.ToolCallRecord
import com.xiaoxi.mycode.model.groupedHookRuns
import com.xiaoxi.mycode.ui.components.MyCodeMarkdownView
import com.xiaoxi.mycode.ui.theme.LocalMyCodeL10n
import com.xiaoxi.mycode.ui.theme.LocalMyCodePalette

@Composable
internal fun ChatActivity(
    turnId: String,
    tools: List<ToolCallRecord>,
    expandedTools: MutableMap<Triple<String, String?, String>, Boolean>,
    activityId: String? = null,
    expanded: Boolean = true,
    onExpandedChange: ((Boolean) -> Unit)? = null
) {
    val pal = LocalMyCodePalette.current
    val l10n = LocalMyCodeL10n.current
    val shape = RoundedCornerShape(15.dp)
    val expandedHooks = remember(turnId, activityId) { mutableStateMapOf<String, Boolean>() }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(pal.surface)
            .border(1.dp, pal.border, shape)
    ) {
        if (onExpandedChange != null) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .heightIn(min = 48.dp)
                    .toggleable(value = expanded, role = Role.Button, onValueChange = onExpandedChange)
                    .padding(horizontal = 12.dp, vertical = 10.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp)
            ) {
                Text(
                    text = l10n.t("detail.activity"),
                    fontSize = 12.sp,
                    fontWeight = FontWeight.Medium,
                    color = pal.text,
                    modifier = Modifier.weight(1f)
                )
                if (tools.any { it.isRunning }) {
                    CircularProgressIndicator(modifier = Modifier.size(12.dp), strokeWidth = 1.5.dp, color = pal.textMuted)
                }
                Text(tools.size.toString(), fontSize = 11.sp, fontFamily = FontFamily.Monospace, color = pal.textMuted)
                Icon(
                    if (expanded) Icons.Rounded.ExpandMore else Icons.Rounded.ChevronRight,
                    null, tint = pal.textMuted, modifier = Modifier.size(16.dp)
                )
            }
        }
        AnimatedVisibility(visible = expanded) {
            Column {
                if (onExpandedChange != null) HorizontalDivider(thickness = 1.dp, color = pal.borderSubtle)
                val rows = tools.groupedHookRuns()
                rows.forEachIndexed { index, runs ->
                    val first = runs.first()
                    key(first.id) {
                        if (runs.size > 1) {
                            val open = expandedHooks[first.id] == true
                            HookGroup(runs, open, { expandedHooks[first.id] = it }) { run ->
                                val toolKey = Triple(turnId, activityId, run.id)
                                val detailOpen = expandedTools[toolKey] == true
                                ToolRow(run, detailOpen) { expandedTools[toolKey] = !detailOpen }
                            }
                        } else if (first.kind == ToolCallRecord.Kind.REASONING) {
                            ReasoningRow(first.output.ifBlank { first.label })
                        } else {
                            val toolKey = Triple(turnId, activityId, first.id)
                            val open = expandedTools[toolKey] == true
                            ToolRow(first, open) { expandedTools[toolKey] = !open }
                        }
                        if (index < rows.lastIndex) HorizontalDivider(thickness = 1.dp, color = pal.borderSubtle)
                    }
                }
            }
        }
    }
}

@Composable
private fun HookGroup(
    runs: List<ToolCallRecord>,
    expanded: Boolean,
    onExpandedChange: (Boolean) -> Unit,
    runContent: @Composable (ToolCallRecord) -> Unit
) {
    val pal = LocalMyCodePalette.current
    val l10n = LocalMyCodeL10n.current
    Row(
        modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp)
            .toggleable(value = expanded, role = Role.Button, onValueChange = onExpandedChange)
            .padding(horizontal = 12.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp)
    ) {
        Icon(Icons.Rounded.Info, null, tint = pal.textSecondary, modifier = Modifier.size(14.dp))
        Text(
            runs.first().hookName.orEmpty(), color = pal.text, fontSize = 12.sp,
            maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f)
        )
        Text(runs.size.toString(), color = pal.textMuted, fontSize = 11.sp)
        if (runs.any { it.isRunning }) {
            CircularProgressIndicator(modifier = Modifier.size(12.dp), strokeWidth = 1.5.dp, color = pal.textMuted)
        }
        if (runs.any { it.failed }) {
            Text(l10n.t("detail.toolFailed"), color = pal.danger, fontSize = 11.sp)
        }
        Icon(
            if (expanded) Icons.Rounded.ExpandMore else Icons.Rounded.ChevronRight,
            null, tint = pal.textMuted, modifier = Modifier.size(16.dp)
        )
    }
    AnimatedVisibility(visible = expanded) {
        Column {
            runs.forEach { run ->
                key(run.id) {
                    HorizontalDivider(thickness = 1.dp, color = pal.borderSubtle)
                    runContent(run)
                }
            }
        }
    }
}

@Composable
private fun ReasoningRow(summary: String) {
    val pal = LocalMyCodePalette.current
    val l10n = LocalMyCodeL10n.current

    Column(
        modifier = Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 9.dp),
        verticalArrangement = Arrangement.spacedBy(4.dp)
    ) {
        Text(l10n.t("detail.reasoning"), fontSize = 12.sp, fontWeight = FontWeight.Medium, color = pal.textSecondary)
        if (summary.isNotBlank()) MyCodeMarkdownView(summary, baseFontSize = 12.sp, compact = true)
    }
}

@Composable
private fun ToolRow(tool: ToolCallRecord, expanded: Boolean, onToggle: () -> Unit) {
    val pal = LocalMyCodePalette.current
    val l10n = LocalMyCodeL10n.current
    val isStatus = tool.kind == ToolCallRecord.Kind.STATUS
    val hasDisclosure = !isStatus || (tool.output.isNotBlank() && tool.output != tool.label)
    val title = if (isStatus) tool.label.ifBlank { tool.output.lineSequence().first() } else tool.label

    Row(
        modifier = Modifier
            .fillMaxWidth()
            .then(if (hasDisclosure) Modifier.clickable(onClick = onToggle) else Modifier)
            .padding(horizontal = 12.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp)
    ) {
        if (tool.isRunning) {
            CircularProgressIndicator(modifier = Modifier.size(12.dp), strokeWidth = 1.5.dp, color = pal.textMuted)
        } else {
            val icon = when (tool.kind) {
                ToolCallRecord.Kind.READ -> Icons.Rounded.Description
                ToolCallRecord.Kind.EDIT -> Icons.Rounded.Edit
                ToolCallRecord.Kind.STATUS -> Icons.Rounded.Info
                else -> Icons.Rounded.Terminal
            }
            Icon(icon, null, tint = pal.textSecondary, modifier = Modifier.size(14.dp))
        }
        Text(
            text = title,
            fontSize = 11.5.sp,
            fontWeight = FontWeight.Medium,
            fontFamily = if (isStatus) FontFamily.Default else FontFamily.Monospace,
            color = if (isStatus) pal.textSecondary else pal.text,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f)
        )
        if (!isStatus || !tool.hookName.isNullOrEmpty()) {
            val (label, color) = when {
                tool.isRunning -> l10n.t("detail.toolRunning") to pal.textMuted
                tool.failed -> l10n.t("detail.toolFailed") to pal.danger
                tool.hookName != null && tool.durationText in listOf("denied", "stopped") ->
                    tool.durationText to pal.textMuted
                else -> "${tool.durationText} ✓" to pal.success
            }
            Text(label, fontSize = 11.sp, fontFamily = FontFamily.Monospace, color = color)
        }
        if (hasDisclosure) {
            Icon(
                if (expanded) Icons.Rounded.ExpandMore else Icons.Rounded.ChevronRight,
                null, tint = pal.textMuted, modifier = Modifier.size(15.dp)
            )
        }
    }
    AnimatedVisibility(visible = hasDisclosure && expanded && tool.output.isNotBlank()) {
        Text(
            text = tool.output,
            fontSize = 11.sp,
            fontFamily = FontFamily.Monospace,
            color = pal.textSecondary,
            modifier = Modifier
                .fillMaxWidth()
                .background(pal.codeBg)
                .padding(horizontal = 12.dp, vertical = 9.dp)
        )
    }
}
