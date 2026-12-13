package com.xiaoxi.mycode.ui.components

import android.graphics.BitmapFactory
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.foundation.Image
import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.*
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.*
import androidx.compose.material3.*
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.runtime.produceState
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.xiaoxi.mycode.model.*
import com.xiaoxi.mycode.ui.theme.LocalMyCodeL10n
import com.xiaoxi.mycode.ui.theme.LocalMyCodePalette
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

// MARK: - MyCode Worktree Fork Logo & 5 Agent Brand Marks

@Composable
fun MyCodeLogoMark(size: Dp = 32.dp, modifier: Modifier = Modifier) {
    Canvas(modifier = modifier.size(size)) {
        val w = this.size.width
        val h = this.size.height
        val s = w / 64f

        drawRoundRect(
            brush = Brush.linearGradient(
                colors = listOf(Color(0xFF1E222D), Color(0xFF11131A), Color(0xFF090A0F)),
                start = Offset(8 * s, 2 * s),
                end = Offset(56 * s, 62 * s)
            ),
            topLeft = Offset(2 * s, 2 * s),
            size = Size(60 * s, 60 * s),
            cornerRadius = CornerRadius(15 * s, 15 * s)
        )
        drawRoundRect(
            color = Color.White.copy(alpha = 0.14f),
            topLeft = Offset(2.6f * s, 2.6f * s),
            size = Size(58.8f * s, 58.8f * s),
            cornerRadius = CornerRadius(14.4f * s, 14.4f * s),
            style = Stroke(width = 1.2f * s)
        )

        val topPath = Path().apply {
            moveTo(18 * s, 32 * s)
            cubicTo(18 * s, 22.5f * s, 23.5f * s, 18 * s, 33 * s, 18 * s)
            lineTo(45 * s, 18 * s)
        }
        drawPath(
            path = topPath,
            brush = Brush.linearGradient(listOf(Color.White, Color(0xFF67D4FA), Color(0xFF29B6F6))),
            style = Stroke(width = 4.4f * s, cap = StrokeCap.Round)
        )
        drawCircle(Color(0xFF29B6F6), radius = 3.5f * s, center = Offset(45 * s, 18 * s))

        val botPath = Path().apply {
            moveTo(18 * s, 32 * s)
            cubicTo(18 * s, 41.5f * s, 23.5f * s, 46 * s, 33 * s, 46 * s)
            lineTo(45 * s, 46 * s)
        }
        drawPath(
            path = botPath,
            brush = Brush.linearGradient(listOf(Color.White, Color(0xFFC4B5FD), Color(0xFF9B7AF5))),
            style = Stroke(width = 4.4f * s, cap = StrokeCap.Round)
        )
        drawCircle(Color(0xFF9B7AF5), radius = 3.5f * s, center = Offset(45 * s, 46 * s))

        drawLine(
            brush = Brush.linearGradient(listOf(Color(0xFF38BDF8), Color(0xFF2DD4BF), Color(0xFF34D399))),
            start = Offset(29.5f * s, 32 * s),
            end = Offset(46.5f * s, 32 * s),
            strokeWidth = 4.4f * s,
            cap = StrokeCap.Round
        )
        drawCircle(Color(0xFF34D399), radius = 3.5f * s, center = Offset(46.5f * s, 32 * s))
        drawCircle(Color.White, radius = 4.6f * s, center = Offset(18 * s, 32 * s))
    }
}

@Composable
fun ProviderBrandIcon(provider: AgentProvider, size: Dp = 18.dp, tint: Color? = null) {
    val pal = LocalMyCodePalette.current
    val fg = tint ?: pal.text
    Canvas(modifier = Modifier.size(size)) {
        val w = this.size.width
        val c = Offset(w / 2f, w / 2f)
        val r = w * 0.42f
        when (provider) {
            AgentProvider.CLAUDE -> {
                // Warm Anthropic starburst rays
                val col = pal.claudeBrand
                for (i in 0 until 8) {
                    val angle = i * (Math.PI / 4.0)
                    val inner = w * 0.12f
                    val outer = if (i % 2 == 0) w * 0.46f else w * 0.36f
                    drawLine(
                        color = col,
                        start = Offset(c.x + (kotlin.math.cos(angle) * inner).toFloat(), c.y + (kotlin.math.sin(angle) * inner).toFloat()),
                        end = Offset(c.x + (kotlin.math.cos(angle) * outer).toFloat(), c.y + (kotlin.math.sin(angle) * outer).toFloat()),
                        strokeWidth = w * 0.12f,
                        cap = StrokeCap.Round
                    )
                }
                drawCircle(col, radius = w * 0.14f, center = c)
            }
            AgentProvider.CODEX -> {
                // Crisp OpenAI-inspired hexagonal knot mark
                val stroke = Stroke(width = w * 0.105f, cap = StrokeCap.Round, join = StrokeJoin.Round)
                drawCircle(fg, radius = r * 0.88f, center = c, style = stroke)
                for (i in 0 until 6) {
                    val a = Math.toRadians(i * 60.0 - 30.0)
                    val p1 = Offset(c.x + (kotlin.math.cos(a) * r * 0.36f).toFloat(), c.y + (kotlin.math.sin(a) * r * 0.36f).toFloat())
                    val a2 = Math.toRadians(i * 60.0 + 30.0)
                    val p2 = Offset(c.x + (kotlin.math.cos(a2) * r * 0.85f).toFloat(), c.y + (kotlin.math.sin(a2) * r * 0.85f).toFloat())
                    drawLine(fg, p1, p2, strokeWidth = w * 0.095f, cap = StrokeCap.Round)
                }
            }
            AgentProvider.ANTIGRAVITY -> {
                // Vivid cyan-blue-violet A-arch emblem matching desktop Antigravity icon
                val p = Path().apply {
                    moveTo(w * 0.16f, w * 0.82f)
                    cubicTo(w * 0.30f, w * 0.16f, w * 0.70f, w * 0.16f, w * 0.84f, w * 0.82f)
                }
                drawPath(
                    p,
                    brush = Brush.linearGradient(listOf(Color(0xFF38BDF8), pal.antigravityBrand, Color(0xFF8B5CF6))),
                    style = Stroke(width = w * 0.16f, cap = StrokeCap.Round)
                )
                drawCircle(Color(0xFF38BDF8), radius = w * 0.10f, center = Offset(w * 0.50f, w * 0.58f))
            }
            AgentProvider.OPENCODE -> {
                // Nested geometric frame matching OpenCode desktop emblem
                val outer = w * 0.14f
                drawRoundRect(
                    color = fg,
                    topLeft = Offset(outer, outer),
                    size = Size(w - outer * 2, w - outer * 2),
                    cornerRadius = CornerRadius(w * 0.14f, w * 0.14f),
                    style = Stroke(width = w * 0.11f)
                )
                drawRoundRect(
                    color = fg.copy(alpha = 0.55f),
                    topLeft = Offset(w * 0.34f, w * 0.34f),
                    size = Size(w * 0.32f, w * 0.32f),
                    cornerRadius = CornerRadius(w * 0.06f, w * 0.06f)
                )
            }
            AgentProvider.HERMES -> {
                // Winged chevron / caduceus minimal glyph
                val p = Path().apply {
                    moveTo(w * 0.18f, w * 0.34f)
                    lineTo(w * 0.50f, w * 0.62f)
                    lineTo(w * 0.82f, w * 0.34f)
                }
                drawPath(p, color = fg, style = Stroke(width = w * 0.12f, cap = StrokeCap.Round, join = StrokeJoin.Round))
                drawLine(fg, Offset(w * 0.50f, w * 0.22f), Offset(w * 0.50f, w * 0.82f), strokeWidth = w * 0.11f, cap = StrokeCap.Round)
            }
            AgentProvider.KIMI -> {
                val stroke = w * 0.13f
                drawLine(fg, Offset(w * 0.25f, w * 0.18f), Offset(w * 0.25f, w * 0.82f), strokeWidth = stroke, cap = StrokeCap.Round)
                drawLine(fg, Offset(w * 0.72f, w * 0.20f), Offset(w * 0.29f, w * 0.52f), strokeWidth = stroke, cap = StrokeCap.Round)
                drawLine(fg, Offset(w * 0.36f, w * 0.47f), Offset(w * 0.76f, w * 0.82f), strokeWidth = stroke, cap = StrokeCap.Round)
                drawCircle(fg.copy(alpha = 0.45f), radius = w * 0.085f, center = Offset(w * 0.77f, w * 0.24f))
            }
            AgentProvider.DSH -> {
                val stroke = w * 0.13f
                val dPath = Path().apply {
                    moveTo(w * 0.22f, w * 0.22f)
                    lineTo(w * 0.50f, w * 0.22f)
                    cubicTo(w * 0.76f, w * 0.22f, w * 0.82f, w * 0.36f, w * 0.82f, w * 0.50f)
                    cubicTo(w * 0.82f, w * 0.64f, w * 0.76f, w * 0.78f, w * 0.50f, w * 0.78f)
                    lineTo(w * 0.22f, w * 0.78f)
                    close()
                }
                drawPath(dPath, color = fg, style = Stroke(width = stroke, cap = StrokeCap.Round, join = StrokeJoin.Round))
                drawRoundRect(
                    color = fg.copy(alpha = 0.42f),
                    topLeft = Offset(w * 0.40f, w * 0.43f),
                    size = Size(w * 0.22f, w * 0.14f),
                    cornerRadius = CornerRadius(w * 0.07f, w * 0.07f)
                )
            }
            AgentProvider.DROID -> {
                val stroke = w * 0.11f
                drawLine(fg, Offset(w * 0.50f, w * 0.14f), Offset(w * 0.50f, w * 0.28f), strokeWidth = stroke, cap = StrokeCap.Round)
                drawRoundRect(
                    color = fg,
                    topLeft = Offset(w * 0.16f, w * 0.28f),
                    size = Size(w * 0.68f, w * 0.54f),
                    cornerRadius = CornerRadius(w * 0.14f, w * 0.14f),
                    style = Stroke(width = stroke, cap = StrokeCap.Round, join = StrokeJoin.Round)
                )
                drawRoundRect(
                    color = fg.copy(alpha = 0.28f),
                    topLeft = Offset(w * 0.29f, w * 0.45f),
                    size = Size(w * 0.42f, w * 0.19f),
                    cornerRadius = CornerRadius(w * 0.095f, w * 0.095f)
                )
                drawCircle(fg, radius = w * 0.055f, center = Offset(w * 0.40f, w * 0.545f))
                drawCircle(fg, radius = w * 0.055f, center = Offset(w * 0.60f, w * 0.545f))
            }
            AgentProvider.ZCODE, AgentProvider.PI, AgentProvider.GROK, AgentProvider.MIMOCODE,
            AgentProvider.OH_MY_PI, AgentProvider.CODEBUDDY, AgentProvider.CURSOR,
            AgentProvider.COPILOT, AgentProvider.QWEN, AgentProvider.KIRO, AgentProvider.CLINE -> {
                val prompt = Path().apply {
                    moveTo(w * 0.20f, w * 0.25f)
                    lineTo(w * 0.48f, w * 0.50f)
                    lineTo(w * 0.20f, w * 0.75f)
                    moveTo(w * 0.55f, w * 0.75f)
                    lineTo(w * 0.82f, w * 0.75f)
                }
                drawPath(prompt, color = fg, style = Stroke(width = w * 0.10f, cap = StrokeCap.Round, join = StrokeJoin.Round))
            }
        }
    }
}

@Composable
fun ProviderAvatarBadge(
    provider: AgentProvider,
    status: ThreadStatus,
    size: Dp = 32.dp
) {
    val pal = LocalMyCodePalette.current
    val pulse = rememberInfiniteTransition(label = "pulse")
    val alpha by pulse.animateFloat(
        initialValue = 1f,
        targetValue = 0.35f,
        animationSpec = infiniteRepeatable(tween(900), RepeatMode.Reverse),
        label = "dotAlpha"
    )
    val dotColor = when (status) {
        ThreadStatus.WAITING -> pal.warning
        ThreadStatus.RUNNING -> pal.success
        ThreadStatus.READY -> Color.Transparent
    }

    Box(modifier = Modifier.size(size)) {
        Box(
            modifier = Modifier
                .fillMaxSize()
                .clip(RoundedCornerShape(9.dp))
                .background(pal.surfaceMuted)
                .border(1.dp, pal.borderSubtle, RoundedCornerShape(9.dp)),
            contentAlignment = Alignment.Center
        ) {
            ProviderBrandIcon(provider = provider, size = size * 0.56f)
        }
        if (status != ThreadStatus.READY) {
            Box(
                modifier = Modifier
                    .align(Alignment.BottomEnd)
                    .offset(x = 2.dp, y = 2.dp)
                    .size(10.dp)
                    .clip(CircleShape)
                    .background(pal.surface)
                    .padding(1.5.dp)
                    .clip(CircleShape)
                    .background(dotColor.copy(alpha = if (status == ThreadStatus.RUNNING) alpha else 1f))
            )
        }
    }
}

// MARK: - Buttons & Segmented Controls

@Composable
fun MyCodePrimaryButton(
    text: String,
    modifier: Modifier = Modifier,
    icon: ImageVector? = null,
    enabled: Boolean = true,
    minHeight: Dp = 42.dp,
    onClick: () -> Unit
) {
    val pal = LocalMyCodePalette.current
    Button(
        onClick = onClick,
        enabled = enabled,
        modifier = modifier.heightIn(min = minHeight),
        shape = RoundedCornerShape(12.dp),
        colors = ButtonDefaults.buttonColors(
            containerColor = pal.primaryBg,
            contentColor = pal.primaryText,
            disabledContainerColor = pal.primaryBg.copy(alpha = 0.42f),
            disabledContentColor = pal.primaryText.copy(alpha = 0.65f)
        ),
        contentPadding = PaddingValues(horizontal = 14.dp, vertical = 8.dp),
        elevation = ButtonDefaults.buttonElevation(0.dp, 0.dp, 0.dp)
    ) {
        if (icon != null) {
            Icon(icon, contentDescription = null, modifier = Modifier.size(16.dp))
            Spacer(Modifier.width(6.dp))
        }
        Text(
            text = text,
            fontSize = 13.5.sp,
            fontWeight = FontWeight.SemiBold,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis
        )
    }
}

@Composable
fun MyCodeSecondaryButton(
    text: String,
    modifier: Modifier = Modifier,
    icon: ImageVector? = null,
    enabled: Boolean = true,
    minHeight: Dp = 42.dp,
    onClick: () -> Unit
) {
    val pal = LocalMyCodePalette.current
    OutlinedButton(
        onClick = onClick,
        enabled = enabled,
        modifier = modifier.heightIn(min = minHeight),
        shape = RoundedCornerShape(12.dp),
        border = BorderStroke(1.dp, pal.border),
        colors = ButtonDefaults.outlinedButtonColors(
            containerColor = pal.surface,
            contentColor = pal.text
        ),
        contentPadding = PaddingValues(horizontal = 14.dp, vertical = 8.dp)
    ) {
        if (icon != null) {
            Icon(icon, contentDescription = null, modifier = Modifier.size(16.dp))
            Spacer(Modifier.width(6.dp))
        }
        Text(
            text = text,
            fontSize = 13.5.sp,
            fontWeight = FontWeight.Medium,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis
        )
    }
}

@Composable
fun <T> MyCodeSegmented(
    options: List<T>,
    selected: T,
    onSelect: (T) -> Unit,
    labelOf: (T) -> String,
    modifier: Modifier = Modifier
) {
    val pal = LocalMyCodePalette.current
    Row(
        modifier = modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(12.dp))
            .background(pal.surfaceMuted)
            .border(1.dp, pal.borderSubtle, RoundedCornerShape(12.dp))
            .padding(3.dp),
        horizontalArrangement = Arrangement.spacedBy(3.dp)
    ) {
        options.forEach { option ->
            val isSelected = option == selected
            val bg by animateColorAsState(
                targetValue = if (isSelected) pal.surface else Color.Transparent,
                animationSpec = tween(180),
                label = "segBg"
            )
            Box(
                modifier = Modifier
                    .weight(1f)
                    .height(34.dp)
                    .clip(RoundedCornerShape(9.dp))
                    .background(bg)
                    .then(
                        if (isSelected) Modifier.border(1.dp, pal.borderSubtle, RoundedCornerShape(9.dp))
                        else Modifier
                    )
                    .clickable(
                        interactionSource = remember { MutableInteractionSource() },
                        indication = null
                    ) { onSelect(option) },
                contentAlignment = Alignment.Center
            ) {
                Text(
                    text = labelOf(option),
                    fontSize = 12.5.sp,
                    fontWeight = if (isSelected) FontWeight.SemiBold else FontWeight.Medium,
                    color = if (isSelected) pal.text else pal.textSecondary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis
                )
            }
        }
    }
}

// MARK: - Status Pill, Diff Squares, Connection Banner, Toast

@Composable
fun MyCodeStatusPill(status: ThreadStatus, prNumber: String? = null) {
    val pal = LocalMyCodePalette.current
    val l10n = LocalMyCodeL10n.current
    val (label, fg, bg) = when {
        prNumber != null -> Triple("PR $prNumber", pal.success, pal.successBg)
        status == ThreadStatus.WAITING -> Triple(l10n.t("status.waiting"), pal.warning, pal.warningBg)
        status == ThreadStatus.RUNNING -> Triple(l10n.t("status.running"), pal.success, pal.successBg)
        else -> Triple(l10n.t("status.ready"), pal.textMuted, pal.surfaceMuted)
    }
    Row(
        modifier = Modifier
            .clip(CircleShape)
            .background(bg)
            .padding(horizontal = 8.dp, vertical = 3.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(4.dp)
    ) {
        if (status == ThreadStatus.RUNNING && prNumber == null) {
            CircularProgressIndicator(
                modifier = Modifier.size(9.dp),
                strokeWidth = 1.5.dp,
                color = fg
            )
        }
        Text(
            text = label,
            fontSize = 10.5.sp,
            fontWeight = FontWeight.SemiBold,
            color = fg,
            maxLines = 1
        )
    }
}

@Composable
fun MyCodeDiffSquares(added: Int, deleted: Int) {
    val pal = LocalMyCodePalette.current
    val total = added + deleted
    val greenCount = if (total == 0) 0 else ((added.toFloat() / total) * 5).toInt().coerceIn(if (added > 0) 1 else 0, 5)
    val redCount = if (total == 0) 0 else (5 - greenCount).coerceAtMost(if (deleted > 0) 5 else 0)
    Row(horizontalArrangement = Arrangement.spacedBy(2.dp), verticalAlignment = Alignment.CenterVertically) {
        repeat(5) { idx ->
            val col = when {
                idx < greenCount -> pal.success
                idx < greenCount + redCount -> pal.danger
                else -> pal.border
            }
            Box(
                modifier = Modifier
                    .size(6.dp)
                    .clip(RoundedCornerShape(1.5.dp))
                    .background(col)
            )
        }
    }
}

@Composable
fun MyCodeConnectionBanner(
    state: HostConnectionState,
    onRetry: () -> Unit
) {
    val pal = LocalMyCodePalette.current
    val l10n = LocalMyCodeL10n.current
    val visible = state == HostConnectionState.RECONNECTING || state == HostConnectionState.OFFLINE
    AnimatedVisibility(
        visible = visible,
        enter = expandVertically() + fadeIn(),
        exit = shrinkVertically() + fadeOut()
    ) {
        val accent = if (state == HostConnectionState.RECONNECTING) pal.warning else pal.danger
        val bg = if (state == HostConnectionState.RECONNECTING) pal.warningBg else pal.dangerBg
        val msg = if (state == HostConnectionState.RECONNECTING) {
            l10n.t("conn.bannerReconnecting")
        } else {
            l10n.t("conn.bannerOffline")
        }
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .background(bg)
                .padding(horizontal = 14.dp, vertical = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp)
        ) {
            Box(
                modifier = Modifier
                    .size(7.dp)
                    .clip(CircleShape)
                    .background(accent)
            )
            Text(
                text = msg,
                fontSize = 12.sp,
                fontWeight = FontWeight.Medium,
                color = accent,
                modifier = Modifier.weight(1f),
                maxLines = 1,
                overflow = TextOverflow.Ellipsis
            )
            Text(
                text = l10n.t("conn.retry"),
                fontSize = 11.5.sp,
                fontWeight = FontWeight.SemiBold,
                color = pal.text,
                modifier = Modifier
                    .clip(CircleShape)
                    .background(pal.surface)
                    .border(1.dp, pal.border, CircleShape)
                    .clickable { onRetry() }
                    .padding(horizontal = 10.dp, vertical = 4.dp)
            )
        }
    }
}

@Composable
fun MyCodeRemovableChip(chip: ComposerChip, onRemove: () -> Unit) {
    val pal = LocalMyCodePalette.current
    val l10n = LocalMyCodeL10n.current
    val thumbnail by produceState<ImageBitmap?>(null, chip.id) {
        val data = chip.attachmentData
        if (chip.kind != ComposerChip.Kind.IMAGE || data == null) return@produceState
        value = withContext(Dispatchers.IO) {
            val options = BitmapFactory.Options().apply { inJustDecodeBounds = true }
            BitmapFactory.decodeByteArray(data, 0, data.size, options)
            var sample = 1
            while (maxOf(options.outWidth, options.outHeight) / sample > 160) sample *= 2
            options.inSampleSize = sample
            options.inJustDecodeBounds = false
            BitmapFactory.decodeByteArray(data, 0, data.size, options)?.asImageBitmap()
        }
    }
    Row(
        modifier = Modifier
            .clip(CircleShape)
            .background(pal.surfaceMuted)
            .border(1.dp, pal.border, CircleShape)
            .padding(start = 9.dp, end = 5.dp, top = 4.dp, bottom = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(5.dp)
    ) {
        thumbnail?.let {
            Image(
                bitmap = it, contentDescription = null, contentScale = ContentScale.Crop,
                modifier = Modifier.size(20.dp).clip(RoundedCornerShape(4.dp))
            )
        }
        Text(
            text = if (chip.kind == ComposerChip.Kind.FILE && chip.attachmentData == null) "@${chip.label}" else chip.label,
            fontSize = 11.sp,
            fontFamily = FontFamily.Monospace,
            color = pal.textSecondary,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis
        )
        Icon(
            imageVector = Icons.Rounded.Close,
            contentDescription = l10n.tf("detail.removeAttachment", mapOf("name" to chip.label)),
            tint = pal.textMuted,
            modifier = Modifier
                .size(14.dp)
                .clip(CircleShape)
                .clickable { onRemove() }
        )
    }
}

@Composable
fun MyCodeToastOverlay(toast: ToastBanner?, onTap: (String) -> Unit) {
    val pal = LocalMyCodePalette.current
    AnimatedVisibility(
        visible = toast != null,
        enter = fadeIn() + expandVertically(),
        exit = fadeOut() + shrinkVertically()
    ) {
        if (toast != null) {
            Row(
                modifier = Modifier
                    .padding(horizontal = 16.dp, vertical = 8.dp)
                    .fillMaxWidth()
                    .shadow(10.dp, RoundedCornerShape(16.dp))
                    .clip(RoundedCornerShape(16.dp))
                    .background(pal.surface)
                    .border(1.dp, pal.border, RoundedCornerShape(16.dp))
                    .clickable(enabled = toast.targetThreadID != null) {
                        toast.targetThreadID?.let(onTap)
                    }
                    .padding(horizontal = 14.dp, vertical = 11.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp)
            ) {
                Box(
                    modifier = Modifier
                        .size(8.dp)
                        .clip(CircleShape)
                        .background(pal.success)
                )
                Column(modifier = Modifier.weight(1f)) {
                    Text(
                        text = toast.title,
                        fontSize = 13.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = pal.text,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis
                    )
                    if (toast.subtitle.isNotBlank()) {
                        Text(
                            text = toast.subtitle,
                            fontSize = 11.5.sp,
                            color = pal.textSecondary,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis
                        )
                    }
                }
            }
        }
    }
}
