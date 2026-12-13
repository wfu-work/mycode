package com.xiaoxi.mycode.ui.sheets

import android.Manifest
import android.content.pm.PackageManager
import android.os.SystemClock
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.camera.core.CameraSelector
import androidx.camera.core.ImageAnalysis
import androidx.camera.core.ImageProxy
import androidx.camera.core.Preview
import androidx.camera.lifecycle.ProcessCameraProvider
import androidx.camera.view.PreviewView
import androidx.compose.animation.core.*
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.CameraAlt
import androidx.compose.material.icons.rounded.Warning
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.geometry.RoundRect
import androidx.compose.ui.graphics.*
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.core.content.ContextCompat
import androidx.lifecycle.compose.LocalLifecycleOwner
import com.google.zxing.*
import com.google.zxing.common.HybridBinarizer
import com.xiaoxi.mycode.store.MyCodeStore
import com.xiaoxi.mycode.store.MyCodeUiState
import com.xiaoxi.mycode.ui.components.MyCodePrimaryButton
import com.xiaoxi.mycode.ui.components.MyCodeSegmented
import com.xiaoxi.mycode.ui.theme.LocalMyCodeL10n
import com.xiaoxi.mycode.ui.theme.LocalMyCodePalette
import kotlinx.coroutines.launch
import java.util.concurrent.Executors

private enum class PairMode { MANUAL, SCAN }

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun QRPairingSheet(
    store: MyCodeStore,
    state: MyCodeUiState,
    onDismiss: () -> Unit
) {
    val pal = LocalMyCodePalette.current
    val l10n = LocalMyCodeL10n.current
    val scope = rememberCoroutineScope()
    var mode by remember { mutableStateOf(PairMode.MANUAL) }
    var hostInput by remember { mutableStateOf("") }
    var codeInput by remember { mutableStateOf("") }

    ModalBottomSheet(
        onDismissRequest = onDismiss,
        containerColor = pal.surface,
        contentColor = pal.text,
        shape = RoundedCornerShape(topStart = 28.dp, topEnd = 28.dp)
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .imePadding()
                .navigationBarsPadding()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 18.dp)
                .padding(bottom = 22.dp),
            verticalArrangement = Arrangement.spacedBy(14.dp)
        ) {
            Text(l10n.t("pair.title"), fontSize = 18.sp, fontWeight = FontWeight.Bold, color = pal.text)

            MyCodeSegmented(
                options = PairMode.entries,
                selected = mode,
                onSelect = { mode = it },
                labelOf = { if (it == PairMode.MANUAL) l10n.t("pair.tabManual") else l10n.t("pair.tabScan") }
            )

            if (mode == PairMode.MANUAL) {
                Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
                    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        Text(l10n.t("pair.hostLabel"), fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold, color = pal.textMuted)
                        OutlinedTextField(
                            value = hostInput,
                            onValueChange = { hostInput = it },
                            placeholder = { Text("http://192.168.1.10:8420", fontFamily = FontFamily.Monospace, fontSize = 13.sp, color = pal.textMuted) },
                            singleLine = true,
                            textStyle = LocalTextStyle.current.copy(fontFamily = FontFamily.Monospace, fontSize = 13.5.sp, color = pal.text),
                            shape = RoundedCornerShape(12.dp),
                            colors = OutlinedTextFieldDefaults.colors(
                                focusedContainerColor = pal.background,
                                unfocusedContainerColor = pal.background,
                                focusedBorderColor = pal.borderStrong,
                                unfocusedBorderColor = pal.border
                            ),
                            modifier = Modifier.fillMaxWidth()
                        )
                    }
                    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        Text(l10n.t("pair.codeLabel"), fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold, color = pal.textMuted)
                        OutlinedTextField(
                            value = codeInput,
                            onValueChange = { codeInput = it.uppercase() },
                            placeholder = { Text(l10n.t("pair.codePlaceholder"), fontFamily = FontFamily.Monospace, fontSize = 13.sp, color = pal.textMuted) },
                            singleLine = true,
                            textStyle = LocalTextStyle.current.copy(fontFamily = FontFamily.Monospace, fontWeight = FontWeight.SemiBold, fontSize = 14.sp, color = pal.text),
                            shape = RoundedCornerShape(12.dp),
                            colors = OutlinedTextFieldDefaults.colors(
                                focusedContainerColor = pal.background,
                                unfocusedContainerColor = pal.background,
                                focusedBorderColor = pal.borderStrong,
                                unfocusedBorderColor = pal.border
                            ),
                            modifier = Modifier.fillMaxWidth()
                        )
                    }
                    Text(l10n.t("pair.manualHint"), fontSize = 11.5.sp, color = pal.textMuted, lineHeight = 16.sp)
                }
            } else {
                SquareQRScannerSection(
                    onScanned = { payload, onFinished ->
                        scope.launch {
                            try {
                                if (!store.state.value.isPairingInProgress && store.state.value.showQRPairingSheet) {
                                    store.pairHost(payload)
                                }
                            } finally {
                                onFinished()
                            }
                        }
                    }
                )
            }

            state.pairingErrorMessage?.let { err ->
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(11.dp))
                        .background(pal.dangerBg)
                        .padding(horizontal = 12.dp, vertical = 9.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp)
                ) {
                    Icon(Icons.Rounded.Warning, null, tint = pal.danger, modifier = Modifier.size(15.dp))
                    Text(err, fontSize = 12.sp, color = pal.danger)
                }
            }

            if (mode == PairMode.MANUAL) {
                val ready = !state.isPairingInProgress && hostInput.isNotBlank() && codeInput.isNotBlank()
                MyCodePrimaryButton(
                    text = if (state.isPairingInProgress) l10n.t("pair.pairing") else l10n.t("pair.connect"),
                    enabled = ready,
                    minHeight = 48.dp,
                    modifier = Modifier.fillMaxWidth()
                ) {
                    scope.launch { store.pairWithLANHost(hostInput, codeInput) }
                }
            }
        }
    }
}

@Composable
private fun SquareQRScannerSection(onScanned: (String, () -> Unit) -> Unit) {
    val pal = LocalMyCodePalette.current
    val l10n = LocalMyCodeL10n.current
    val context = LocalContext.current
    var hasCameraPerm by remember {
        mutableStateOf(
            ContextCompat.checkSelfPermission(context, Manifest.permission.CAMERA) == PackageManager.PERMISSION_GRANTED
        )
    }
    val permLauncher = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
        hasCameraPerm = granted
    }
    LaunchedEffect(Unit) {
        if (!hasCameraPerm) permLauncher.launch(Manifest.permission.CAMERA)
    }

    val laserAnim = rememberInfiniteTransition(label = "laser")
    val laserProgress by laserAnim.animateFloat(
        initialValue = 0f,
        targetValue = 1f,
        animationSpec = infiniteRepeatable(tween(2000, easing = FastOutSlowInEasing), RepeatMode.Reverse),
        label = "laserY"
    )

    Column(
        modifier = Modifier.fillMaxWidth(),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(12.dp)
    ) {
        // Strictly 1:1 square viewfinder (264dp x 264dp) with 200dp square corner reticle
        Box(
            modifier = Modifier
                .size(264.dp)
                .clip(RoundedCornerShape(24.dp))
                .background(Color(0xFF0E1016))
                .border(1.dp, pal.border, RoundedCornerShape(24.dp)),
            contentAlignment = Alignment.Center
        ) {
            if (hasCameraPerm) {
                CameraXQRPreview(onScanned = onScanned)
            } else {
                Column(horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    Icon(Icons.Rounded.CameraAlt, null, tint = Color.White.copy(alpha = 0.65f), modifier = Modifier.size(30.dp))
                    MyCodePrimaryButton(l10n.t("pair.tabScan")) { permLauncher.launch(Manifest.permission.CAMERA) }
                }
            }

            // Even-odd dimmed surround + 4 white rounded corner brackets + emerald scan line
            Canvas(modifier = Modifier.fillMaxSize()) {
                val cutout = 200.dp.toPx()
                val left = (size.width - cutout) / 2f
                val top = (size.height - cutout) / 2f
                val right = left + cutout
                val bottom = top + cutout
                val cr = 16.dp.toPx()

                val maskPath = Path().apply {
                    fillType = PathFillType.EvenOdd
                    addRect(Rect(0f, 0f, size.width, size.height))
                    addRoundRect(RoundRect(left, top, right, bottom, CornerRadius(cr, cr)))
                }
                drawPath(maskPath, color = Color.Black.copy(alpha = 0.36f))

                // 4 corner L-brackets
                val arm = 24.dp.toPx()
                val stroke = Stroke(width = 2.5.dp.toPx(), cap = StrokeCap.Round, join = StrokeJoin.Round)
                val bracketColor = Color.White.copy(alpha = 0.92f)
                val corners = Path().apply {
                    // Top-left
                    moveTo(left, top + arm); lineTo(left, top + cr)
                    quadraticTo(left, top, left + cr, top); lineTo(left + arm, top)
                    // Top-right
                    moveTo(right - arm, top); lineTo(right - cr, top)
                    quadraticTo(right, top, right, top + cr); lineTo(right, top + arm)
                    // Bottom-right
                    moveTo(right, bottom - arm); lineTo(right, bottom - cr)
                    quadraticTo(right, bottom, right - cr, bottom); lineTo(right - arm, bottom)
                    // Bottom-left
                    moveTo(left + arm, bottom); lineTo(left + cr, bottom)
                    quadraticTo(left, bottom, left, bottom - cr); lineTo(left, bottom - arm)
                }
                drawPath(corners, color = bracketColor, style = stroke)

                // Emerald scanning beam inside the square
                val pad = 16.dp.toPx()
                val beamY = top + pad + (cutout - pad * 2) * laserProgress
                drawLine(
                    brush = Brush.horizontalGradient(
                        listOf(Color.Transparent, Color(0xFF34D399), Color.Transparent),
                        startX = left + 12.dp.toPx(),
                        endX = right - 12.dp.toPx()
                    ),
                    start = Offset(left + 12.dp.toPx(), beamY),
                    end = Offset(right - 12.dp.toPx(), beamY),
                    strokeWidth = 2.2.dp.toPx(),
                    cap = StrokeCap.Round
                )
            }
        }

        Text(
            text = l10n.t("pair.scanHint"),
            fontSize = 11.5.sp,
            color = pal.textMuted,
            textAlign = TextAlign.Center
        )
    }
}

internal class QRScanGate {
    private var isPairing = false
    private var lastPayload: String? = null
    private var lastSeen = 0L

    fun begin(payload: String, now: Long): Boolean {
        if (payload == lastPayload) {
            val stillVisible = now - lastSeen < 1_000
            lastSeen = now
            // A code held in front of the camera must not keep retrying.
            if (stillVisible) return false
        }
        if (isPairing) return false
        isPairing = true
        lastPayload = payload
        lastSeen = now
        return true
    }

    fun finish() {
        isPairing = false
    }
}

@Composable
private fun CameraXQRPreview(onScanned: (String, () -> Unit) -> Unit) {
    val context = LocalContext.current
    val lifecycleOwner = LocalLifecycleOwner.current
    val executor = remember { Executors.newSingleThreadExecutor() }
    val scan = remember { QRScanGate() }
    val currentOnScanned by rememberUpdatedState(onScanned)

    DisposableEffect(Unit) {
        onDispose { executor.shutdown() }
    }

    AndroidView(
        modifier = Modifier.fillMaxSize(),
        factory = { ctx ->
            val previewView = PreviewView(ctx).apply {
                scaleType = PreviewView.ScaleType.FILL_CENTER
            }
            val providerFuture = ProcessCameraProvider.getInstance(ctx)
            providerFuture.addListener({
                val provider = runCatching { providerFuture.get() }.getOrNull() ?: return@addListener
                val preview = Preview.Builder().build().also { it.surfaceProvider = previewView.surfaceProvider }
                val analysis = ImageAnalysis.Builder()
                    .setBackpressureStrategy(ImageAnalysis.STRATEGY_KEEP_ONLY_LATEST)
                    .build()
                val reader = MultiFormatReader().apply {
                    setHints(mapOf(DecodeHintType.POSSIBLE_FORMATS to listOf(BarcodeFormat.QR_CODE)))
                }
                analysis.setAnalyzer(executor) { image ->
                    decodeQRFromImage(image, reader)?.let { raw ->
                        if (raw.startsWith("mycode://pair")) {
                            val seenAt = SystemClock.elapsedRealtime()
                            ContextCompat.getMainExecutor(ctx).execute {
                                if (!executor.isShutdown && scan.begin(raw, seenAt)) {
                                    currentOnScanned(raw, scan::finish)
                                }
                            }
                        }
                    }
                    image.close()
                }
                try {
                    provider.unbindAll()
                    provider.bindToLifecycle(lifecycleOwner, CameraSelector.DEFAULT_BACK_CAMERA, preview, analysis)
                } catch (_: Exception) {
                }
            }, ContextCompat.getMainExecutor(ctx))
            previewView
        }
    )
}

private fun decodeQRFromImage(image: ImageProxy, reader: MultiFormatReader): String? {
    val plane = image.planes.firstOrNull() ?: return null
    val buffer = plane.buffer
    val data = ByteArray(buffer.remaining())
    buffer.get(data)
    val source = PlanarYUVLuminanceSource(
        data,
        plane.rowStride,
        image.height,
        0,
        0,
        image.width,
        image.height,
        false
    )
    val bitmap = BinaryBitmap(HybridBinarizer(source))
    return runCatching { reader.decodeWithState(bitmap).text }.getOrNull()
        .also { reader.reset() }
}
