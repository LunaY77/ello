package ai.ello.android.ui.scanner

import ai.ello.android.core.designsystem.BorderlessListGroup
import ai.ello.android.core.designsystem.ElloPrimaryButton
import ai.ello.android.core.designsystem.ElloRadii
import ai.ello.android.core.designsystem.ElloTextActionButton
import ai.ello.android.core.designsystem.ElloTheme
import ai.ello.android.core.designsystem.StatusDot
import ai.ello.android.core.designsystem.StatusDotKind
import android.Manifest
import android.content.pm.PackageManager
import android.util.Size
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.PickVisualMediaRequest
import androidx.activity.result.contract.ActivityResultContracts
import androidx.annotation.OptIn
import androidx.camera.core.Camera
import androidx.camera.core.CameraSelector
import androidx.camera.core.ExperimentalGetImage
import androidx.camera.core.ImageAnalysis
import androidx.camera.core.Preview
import androidx.camera.core.resolutionselector.ResolutionSelector
import androidx.camera.core.resolutionselector.ResolutionStrategy
import androidx.camera.lifecycle.ProcessCameraProvider
import androidx.camera.view.PreviewView
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.rounded.ArrowBack
import androidx.compose.material.icons.rounded.FlashlightOff
import androidx.compose.material.icons.rounded.FlashlightOn
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.material3.TextField
import androidx.compose.material3.TextFieldDefaults
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.core.content.ContextCompat
import androidx.hilt.navigation.compose.hiltViewModel
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.google.mlkit.vision.barcode.BarcodeScannerOptions
import com.google.mlkit.vision.barcode.BarcodeScanning
import com.google.mlkit.vision.barcode.common.Barcode
import com.google.mlkit.vision.common.InputImage
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicBoolean

private enum class ManualEntryMode {
    PASTE_URI,
    FIELDS,
}

/**
 * Full-screen offline QR scanner powered by CameraX + bundled ML Kit Barcode Scanning
 * (`com.google.mlkit:barcode-scanning:17.3.0`, zero Google Play Services dependency).
 *
 * Features:
 * - Centered `248.dp` borderless four-corner bracket reticle over a dark viewfinder;
 * - Local `127.0.0.1` / `localhost` / `::1` loopback QR interception with zero network traffic;
 * - Bottom lightweight entries for `相册选图` (offline ML Kit QR decoding) and `手动输入`;
 * - Clean handoff into dedicated [PairingVerifyScreen] (`13-pairing-verify`) on valid parse.
 */
@kotlin.OptIn(ExperimentalMaterial3Api::class)
@Composable
fun QrScannerScreen(
    openPasteImmediately: Boolean = false,
    onBack: () -> Unit,
    onPairedSuccess: () -> Unit,
    modifier: Modifier = Modifier,
    viewModel: QrScannerViewModel = hiltViewModel(),
) {
    val state by viewModel.uiState.collectAsStateWithLifecycle()
    val context = LocalContext.current
    val clipboard = LocalClipboardManager.current
    val elloColors = ElloTheme.colors

    var hasCameraPermission by remember {
        mutableStateOf(
            ContextCompat.checkSelfPermission(context, Manifest.permission.CAMERA) ==
                PackageManager.PERMISSION_GRANTED,
        )
    }
    val permissionLauncher = rememberLauncherForActivityResult(
        contract = ActivityResultContracts.RequestPermission(),
    ) { granted ->
        hasCameraPermission = granted
    }

    val albumBarcodeScanner = remember {
        val options = BarcodeScannerOptions.Builder()
            .setBarcodeFormats(Barcode.FORMAT_QR_CODE)
            .build()
        BarcodeScanning.getClient(options)
    }
    DisposableEffect(Unit) {
        onDispose { albumBarcodeScanner.close() }
    }

    val albumPicker = rememberLauncherForActivityResult(
        contract = ActivityResultContracts.PickVisualMedia(),
    ) { uri ->
        if (uri != null) {
            val imageResult = runCatching { InputImage.fromFilePath(context, uri) }
            val inputImage = imageResult.getOrNull()
            if (inputImage == null) {
                viewModel.onAlbumDecodeError("无法读取所选图片，请重新选择包含配对二维码的图片")
                return@rememberLauncherForActivityResult
            }
            albumBarcodeScanner.process(inputImage)
                .addOnSuccessListener { barcodes ->
                    val pairUri = barcodes.firstNotNullOfOrNull { it.rawValue }
                        ?.takeIf { it.trim().startsWith("ello://pair") }
                    if (pairUri != null) {
                        viewModel.onRawUriReceived(pairUri)
                    } else {
                        viewModel.onAlbumDecodeError("图片中未识别到 Ello 配对二维码，请确认截图完整清晰")
                    }
                }
                .addOnFailureListener {
                    viewModel.onAlbumDecodeError("二维码识别失败，请重试或改用手动输入")
                }
        }
    }

    var torchEnabled by remember { mutableStateOf(false) }
    var boundCamera by remember { mutableStateOf<Camera?>(null) }
    var showManualSheet by remember { mutableStateOf(openPasteImmediately) }
    var manualEntryMode by remember {
        mutableStateOf(if (openPasteImmediately) ManualEntryMode.PASTE_URI else ManualEntryMode.FIELDS)
    }

    LaunchedEffect(Unit) {
        if (!hasCameraPermission && !openPasteImmediately) {
            permissionLauncher.launch(Manifest.permission.CAMERA)
        }
    }

    LaunchedEffect(state.pairedSuccessfully) {
        if (state.pairedSuccessfully) {
            onPairedSuccess()
        }
    }

    // Validated QR transitions cleanly into the dedicated single-purpose fingerprint screen (`13-pairing-verify`)
    state.pendingConfirmation?.let { parsed ->
        PairingVerifyScreen(
            parsed = parsed,
            isOnline = state.isOnline,
            isSubmitting = state.isSubmitting,
            errorMessage = state.verifyErrorMessage,
            onCancel = viewModel::dismissConfirmation,
            onRescan = viewModel::dismissConfirmation,
            onConfirm = viewModel::confirmPairing,
            modifier = modifier,
        )
        return
    }

    Box(
        modifier = modifier
            .fillMaxSize()
            .background(Color(0xFF0A0A0B)),
    ) {
        if (hasCameraPermission) {
            CameraQrPreview(
                torchEnabled = torchEnabled,
                onCameraBound = { boundCamera = it },
                onQrDetected = { raw -> viewModel.onRawUriReceived(raw) },
                modifier = Modifier.fillMaxSize(),
            )
        }

        // Top transparent bar: Back + Title + Torch toggle
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .statusBarsPadding()
                .height(54.dp)
                .padding(horizontal = 8.dp)
                .align(Alignment.TopCenter),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            IconButton(onClick = onBack, modifier = Modifier.size(44.dp)) {
                Icon(
                    imageVector = Icons.AutoMirrored.Rounded.ArrowBack,
                    contentDescription = "返回",
                    tint = Color(0xFFF4F4F6),
                )
            }
            Text(
                text = "扫码配对新主机",
                style = MaterialTheme.typography.titleMedium,
                color = Color(0xFFF4F4F6),
            )
            IconButton(
                onClick = {
                    val next = !torchEnabled
                    torchEnabled = next
                    boundCamera?.cameraControl?.enableTorch(next)
                },
                modifier = Modifier.size(44.dp),
            ) {
                Icon(
                    imageVector = if (torchEnabled) Icons.Rounded.FlashlightOn else Icons.Rounded.FlashlightOff,
                    contentDescription = "手电筒",
                    tint = Color(0xFFF4F4F6),
                )
            }
        }

        // Centered 248dp borderless four-corner bracket reticle
        BorderlessFourCornerReticle(
            modifier = Modifier
                .size(248.dp)
                .align(Alignment.Center),
        )

        // Quiet borderless paper-and-ink prompt bar below viewfinder on loopback or invalid QR
        state.errorMessage?.let { err ->
            BorderlessListGroup(
                containerColor = elloColors.surfaceFloating,
                contentPadding = PaddingValues(start = 16.dp, end = 10.dp, top = 14.dp, bottom = 8.dp),
                modifier = Modifier
                    .align(Alignment.BottomCenter)
                    .navigationBarsPadding()
                    .padding(bottom = 86.dp, start = 16.dp, end = 16.dp),
            ) {
                Row(verticalAlignment = Alignment.Top) {
                    StatusDot(
                        kind = StatusDotKind.WARNING,
                        modifier = Modifier.padding(top = 6.dp),
                    )
                    Spacer(Modifier.width(10.dp))
                    Text(
                        text = err,
                        style = MaterialTheme.typography.bodyMedium,
                        color = MaterialTheme.colorScheme.onSurface,
                        modifier = Modifier.weight(1f),
                    )
                }
                Spacer(Modifier.height(4.dp))
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.End,
                ) {
                    ElloTextActionButton(
                        text = "重新扫码",
                        onClick = viewModel::clearError,
                        color = elloColors.link,
                    )
                }
            }
        }

        // Bottom lightweight entry actions over dark camera canvas: `相册选图` & `手动输入`
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .align(Alignment.BottomCenter)
                .navigationBarsPadding()
                .padding(horizontal = 16.dp, vertical = 18.dp),
            horizontalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            CameraOverlayActionButton(
                label = "相册选图",
                onClick = {
                    albumPicker.launch(
                        PickVisualMediaRequest(ActivityResultContracts.PickVisualMedia.ImageOnly),
                    )
                },
                modifier = Modifier.weight(1f),
            )
            CameraOverlayActionButton(
                label = "手动输入",
                onClick = {
                    manualEntryMode = ManualEntryMode.PASTE_URI
                    showManualSheet = true
                },
                modifier = Modifier.weight(1f),
            )
        }
    }

    if (showManualSheet) {
        var uriInput by remember {
            mutableStateOf(
                clipboard.getText()?.text?.trim()?.takeIf { it.startsWith("ello://pair") }.orEmpty(),
            )
        }
        var endpoint by remember { mutableStateOf("http://") }
        var code by remember { mutableStateOf("") }
        var fingerprint by remember { mutableStateOf("") }

        val borderlessFieldColors = TextFieldDefaults.colors(
            focusedContainerColor = elloColors.wellSurface,
            unfocusedContainerColor = elloColors.wellSurface,
            focusedIndicatorColor = Color.Transparent,
            unfocusedIndicatorColor = Color.Transparent,
            disabledIndicatorColor = Color.Transparent,
        )

        ModalBottomSheet(
            onDismissRequest = { showManualSheet = false },
            containerColor = elloColors.surfaceFloating,
            scrimColor = MaterialTheme.colorScheme.scrim,
            tonalElevation = 0.dp,
            shape = RoundedCornerShape(
                topStart = ElloRadii.ModalAndDeckCard,
                topEnd = ElloRadii.ModalAndDeckCard,
            ),
        ) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .navigationBarsPadding()
                    .padding(horizontal = 18.dp, vertical = 8.dp),
                verticalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                Text(
                    text = "手动配对主机",
                    style = MaterialTheme.typography.titleMedium,
                    color = MaterialTheme.colorScheme.onSurface,
                )

                // Clean borderless segment switch: `粘贴链接` / `分项输入`
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(10.dp))
                        .background(elloColors.wellSurface)
                        .padding(3.dp),
                ) {
                    SheetModeTab(
                        label = "粘贴链接",
                        selected = manualEntryMode == ManualEntryMode.PASTE_URI,
                        onClick = { manualEntryMode = ManualEntryMode.PASTE_URI },
                        modifier = Modifier.weight(1f),
                    )
                    SheetModeTab(
                        label = "分项输入",
                        selected = manualEntryMode == ManualEntryMode.FIELDS,
                        onClick = { manualEntryMode = ManualEntryMode.FIELDS },
                        modifier = Modifier.weight(1f),
                    )
                }

                when (manualEntryMode) {
                    ManualEntryMode.PASTE_URI -> {
                        TextField(
                            value = uriInput,
                            onValueChange = { uriInput = it },
                            placeholder = {
                                Text(
                                    text = "ello://pair?v=1&e=...&c=...&fp=...&r=u&x=...",
                                    style = ElloTheme.monospaceCodeStyle,
                                    color = elloColors.textMuted,
                                )
                            },
                            textStyle = ElloTheme.monospaceCodeStyle.copy(
                                color = MaterialTheme.colorScheme.onSurface,
                            ),
                            maxLines = 4,
                            shape = RoundedCornerShape(ElloRadii.InsetWell),
                            colors = borderlessFieldColors,
                            modifier = Modifier.fillMaxWidth(),
                        )
                        ElloPrimaryButton(
                            text = "继续核验",
                            onClick = {
                                showManualSheet = false
                                viewModel.onRawUriReceived(uriInput)
                            },
                            enabled = uriInput.isNotBlank(),
                            modifier = Modifier.fillMaxWidth(),
                        )
                    }

                    ManualEntryMode.FIELDS -> {
                        TextField(
                            value = endpoint,
                            onValueChange = { endpoint = it },
                            placeholder = {
                                Text(
                                    text = "主机地址（局域网 / Tailscale / HTTPS）",
                                    style = MaterialTheme.typography.bodyMedium,
                                    color = elloColors.textMuted,
                                )
                            },
                            singleLine = true,
                            shape = RoundedCornerShape(ElloRadii.InsetWell),
                            colors = borderlessFieldColors,
                            modifier = Modifier.fillMaxWidth(),
                        )
                        TextField(
                            value = code,
                            onValueChange = { code = it },
                            placeholder = {
                                Text(
                                    text = "一次性配对码（22 位）",
                                    style = MaterialTheme.typography.bodyMedium,
                                    color = elloColors.textMuted,
                                )
                            },
                            singleLine = true,
                            shape = RoundedCornerShape(ElloRadii.InsetWell),
                            colors = borderlessFieldColors,
                            modifier = Modifier.fillMaxWidth(),
                        )
                        TextField(
                            value = fingerprint,
                            onValueChange = { fingerprint = it },
                            placeholder = {
                                Text(
                                    text = "主机公钥指纹（11 位）",
                                    style = MaterialTheme.typography.bodyMedium,
                                    color = elloColors.textMuted,
                                )
                            },
                            singleLine = true,
                            shape = RoundedCornerShape(ElloRadii.InsetWell),
                            colors = borderlessFieldColors,
                            modifier = Modifier.fillMaxWidth(),
                        )
                        ElloPrimaryButton(
                            text = "继续核验",
                            onClick = {
                                showManualSheet = false
                                viewModel.onManualInputSubmitted(endpoint, code, fingerprint)
                            },
                            enabled = endpoint.isNotBlank() && code.isNotBlank() && fingerprint.isNotBlank(),
                            modifier = Modifier.fillMaxWidth(),
                        )
                    }
                }
                Spacer(Modifier.height(14.dp))
            }
        }
    }
}

@Composable
private fun CameraOverlayActionButton(
    label: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    Box(
        modifier = modifier
            .height(48.dp)
            .clip(RoundedCornerShape(ElloRadii.ActionButton))
            .background(Color(0x33FFFFFF))
            .clickable(onClick = onClick),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            text = label,
            style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.Medium),
            color = Color(0xFFF4F4F6),
        )
    }
}

@Composable
private fun SheetModeTab(
    label: String,
    selected: Boolean,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val elloColors = ElloTheme.colors
    Box(
        modifier = modifier
            .height(36.dp)
            .clip(RoundedCornerShape(8.dp))
            .background(if (selected) elloColors.surfaceFloating else Color.Transparent)
            .clickable(onClick = onClick),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            text = label,
            style = MaterialTheme.typography.labelLarge.copy(
                fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
            ),
            color = if (selected) {
                MaterialTheme.colorScheme.onSurface
            } else {
                MaterialTheme.colorScheme.onSurfaceVariant
            },
        )
    }
}

/** Borderless four-corner bracket reticle (`248.dp`) without an enclosing hard box border. */
@Composable
private fun BorderlessFourCornerReticle(
    modifier: Modifier = Modifier,
) {
    Canvas(modifier = modifier) {
        val strokePx = 3.dp.toPx()
        val arm = 30.dp.toPx()
        val corner = 18.dp.toPx()
        val color = Color(0xD9F4F4F6)
        val stroke = Stroke(width = strokePx, cap = StrokeCap.Round, join = StrokeJoin.Round)
        val w = size.width
        val h = size.height

        // Top-left corner
        val tl = Path().apply {
            moveTo(0f, arm)
            lineTo(0f, corner)
            quadraticTo(0f, 0f, corner, 0f)
            lineTo(arm, 0f)
        }
        // Top-right corner
        val tr = Path().apply {
            moveTo(w - arm, 0f)
            lineTo(w - corner, 0f)
            quadraticTo(w, 0f, w, corner)
            lineTo(w, arm)
        }
        // Bottom-right corner
        val br = Path().apply {
            moveTo(w, h - arm)
            lineTo(w, h - corner)
            quadraticTo(w, h, w - corner, h)
            lineTo(w - arm, h)
        }
        // Bottom-left corner
        val bl = Path().apply {
            moveTo(arm, h)
            lineTo(corner, h)
            quadraticTo(0f, h, 0f, h - corner)
            lineTo(0f, h - arm)
        }

        drawPath(tl, color = color, style = stroke)
        drawPath(tr, color = color, style = stroke)
        drawPath(br, color = color, style = stroke)
        drawPath(bl, color = color, style = stroke)
    }
}

@OptIn(ExperimentalGetImage::class)
@Composable
private fun CameraQrPreview(
    torchEnabled: Boolean,
    onCameraBound: (Camera) -> Unit,
    onQrDetected: (String) -> Unit,
    modifier: Modifier = Modifier,
) {
    val lifecycleOwner = LocalLifecycleOwner.current
    val isDisposed = remember { AtomicBoolean(false) }
    val analysisExecutor = remember { Executors.newSingleThreadExecutor() }
    val barcodeScanner = remember {
        val options = BarcodeScannerOptions.Builder()
            .setBarcodeFormats(Barcode.FORMAT_QR_CODE)
            .build()
        BarcodeScanning.getClient(options)
    }
    var boundProvider by remember { mutableStateOf<ProcessCameraProvider?>(null) }
    var boundAnalysis by remember { mutableStateOf<ImageAnalysis?>(null) }

    DisposableEffect(Unit) {
        onDispose {
            // Strict teardown sequence: stop new bindings/callbacks, detach analyzer & unbind camera
            // before closing ML Kit scanner and shutting down the analysis executor.
            isDisposed.set(true)
            runCatching { boundAnalysis?.clearAnalyzer() }
            runCatching { boundProvider?.unbindAll() }
            boundAnalysis = null
            boundProvider = null
            runCatching { barcodeScanner.close() }
            runCatching { analysisExecutor.shutdown() }
        }
    }

    AndroidView(
        modifier = modifier,
        factory = { ctx ->
            val previewView = PreviewView(ctx)
            val cameraProviderFuture = ProcessCameraProvider.getInstance(ctx)
            cameraProviderFuture.addListener(
                {
                    val cameraProvider = runCatching { cameraProviderFuture.get() }.getOrNull()
                        ?: return@addListener
                    if (isDisposed.get()) {
                        runCatching { cameraProvider.unbindAll() }
                        return@addListener
                    }

                    val preview = Preview.Builder().build().also {
                        it.surfaceProvider = previewView.surfaceProvider
                    }
                    val resolutionSelector = ResolutionSelector.Builder()
                        .setResolutionStrategy(
                            ResolutionStrategy(
                                Size(1280, 720),
                                ResolutionStrategy.FALLBACK_RULE_CLOSEST_HIGHER_THEN_LOWER,
                            ),
                        )
                        .build()
                    val analysis = ImageAnalysis.Builder()
                        .setResolutionSelector(resolutionSelector)
                        .setBackpressureStrategy(ImageAnalysis.STRATEGY_KEEP_ONLY_LATEST)
                        .build()
                    analysis.setAnalyzer(analysisExecutor) { imageProxy ->
                        if (isDisposed.get()) {
                            imageProxy.close()
                            return@setAnalyzer
                        }
                        val mediaImage = imageProxy.image
                        if (mediaImage != null) {
                            val inputImage = InputImage.fromMediaImage(
                                mediaImage,
                                imageProxy.imageInfo.rotationDegrees,
                            )
                            runCatching {
                                barcodeScanner.process(inputImage)
                                    .addOnSuccessListener { barcodes ->
                                        if (isDisposed.get()) return@addOnSuccessListener
                                        val pairUri = barcodes.firstNotNullOfOrNull { it.rawValue }
                                            ?.takeIf { it.startsWith("ello://pair") }
                                        if (pairUri != null) {
                                            onQrDetected(pairUri)
                                        }
                                    }
                                    .addOnCompleteListener {
                                        imageProxy.close()
                                    }
                            }.onFailure {
                                imageProxy.close()
                            }
                        } else {
                            imageProxy.close()
                        }
                    }

                    runCatching {
                        if (isDisposed.get()) {
                            analysis.clearAnalyzer()
                            cameraProvider.unbindAll()
                            return@runCatching
                        }
                        boundProvider = cameraProvider
                        boundAnalysis = analysis
                        cameraProvider.unbindAll()
                        val camera = cameraProvider.bindToLifecycle(
                            lifecycleOwner,
                            CameraSelector.DEFAULT_BACK_CAMERA,
                            preview,
                            analysis,
                        )
                        camera.cameraControl.enableTorch(torchEnabled)
                        onCameraBound(camera)
                    }
                },
                ContextCompat.getMainExecutor(ctx),
            )
            previewView
        },
    )
}
