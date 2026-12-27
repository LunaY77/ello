package ai.ello.android.ui.scanner

import ai.ello.android.core.designsystem.BorderlessListGroup
import ai.ello.android.core.designsystem.Ed25519FingerprintBox
import ai.ello.android.core.designsystem.ElloPrimaryButton
import ai.ello.android.core.designsystem.ElloRadii
import ai.ello.android.core.designsystem.ElloSecondaryButton
import ai.ello.android.core.designsystem.ElloTextActionButton
import ai.ello.android.core.designsystem.ElloTheme
import ai.ello.android.core.designsystem.InsetKeyValueGroup
import ai.ello.android.core.designsystem.StatusDot
import ai.ello.android.core.designsystem.StatusDotKind
import ai.ello.android.core.model.InboxReviewField
import ai.ello.android.core.model.PairingTransportHint
import ai.ello.android.core.model.ParsedPairingUri
import android.Manifest
import android.content.pm.PackageManager
import android.util.Size
import androidx.activity.compose.rememberLauncherForActivityResult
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
import androidx.compose.foundation.background
import androidx.compose.foundation.border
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
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.style.TextAlign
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

/**
 * Full-screen offline QR scanner powered by CameraX + bundled ML Kit Barcode Scanning
 * (`com.google.mlkit:barcode-scanning:17.3.0`, zero Google Play Services dependency),
 * with loopback endpoint interception and borderless Ed25519 fingerprint verification.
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

    var torchEnabled by remember { mutableStateOf(false) }
    var boundCamera by remember { mutableStateOf<Camera?>(null) }
    var showPasteSheet by remember { mutableStateOf(openPasteImmediately) }
    var showManualSheet by remember { mutableStateOf(false) }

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

    // If a valid QR was decoded, show the dedicated single-purpose Ed25519 fingerprint verification screen
    state.pendingConfirmation?.let { parsed ->
        PairingIdentityVerifyView(
            parsed = parsed,
            isSubmitting = state.isSubmitting,
            errorMessage = state.errorMessage,
            onCancel = viewModel::dismissConfirmation,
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

        // Centered 248dp reticle
        Box(
            modifier = Modifier
                .size(248.dp)
                .align(Alignment.Center)
                .border(1.5.dp, Color(0x88F4F4F6), RoundedCornerShape(22.dp)),
        )

        // Quiet paper-and-ink prompt bar below viewfinder when loopback or invalid QR is scanned
        state.errorMessage?.let { err ->
            BorderlessListGroup(
                containerColor = elloColors.surfaceFloating,
                contentPadding = PaddingValues(horizontal = 16.dp, vertical = 14.dp),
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
                Spacer(Modifier.height(6.dp))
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

        // Bottom dual lightweight entry actions
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .align(Alignment.BottomCenter)
                .navigationBarsPadding()
                .padding(horizontal = 16.dp, vertical = 18.dp),
            horizontalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            ElloSecondaryButton(
                text = "粘贴链接",
                onClick = { showPasteSheet = true },
                modifier = Modifier.weight(1f),
            )
            ElloSecondaryButton(
                text = "手动输入",
                onClick = { showManualSheet = true },
                modifier = Modifier.weight(1f),
            )
        }
    }

    if (showPasteSheet) {
        var uriInput by remember {
            mutableStateOf(
                clipboard.getText()?.text?.trim()?.takeIf { it.startsWith("ello://pair") }.orEmpty(),
            )
        }
        ModalBottomSheet(
            onDismissRequest = { showPasteSheet = false },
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
            ) {
                Text(
                    text = "粘贴配对链接",
                    style = MaterialTheme.typography.titleMedium,
                    color = MaterialTheme.colorScheme.onSurface,
                )
                Spacer(Modifier.height(12.dp))
                OutlinedTextField(
                    value = uriInput,
                    onValueChange = { uriInput = it },
                    placeholder = {
                        Text(
                            text = "ello://pair?v=1&e=...&c=...&fp=...&r=u&x=...",
                            style = ElloTheme.monospaceCodeStyle,
                        )
                    },
                    maxLines = 4,
                    modifier = Modifier.fillMaxWidth(),
                )
                Spacer(Modifier.height(14.dp))
                ElloPrimaryButton(
                    text = "继续核验",
                    onClick = {
                        showPasteSheet = false
                        viewModel.onRawUriReceived(uriInput)
                    },
                    enabled = uriInput.isNotBlank(),
                    modifier = Modifier.fillMaxWidth(),
                )
                Spacer(Modifier.height(20.dp))
            }
        }
    }

    if (showManualSheet) {
        var endpoint by remember { mutableStateOf("http://") }
        var code by remember { mutableStateOf("") }
        var fingerprint by remember { mutableStateOf("") }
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
                verticalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Text(
                    text = "手动输入主机信息",
                    style = MaterialTheme.typography.titleMedium,
                    color = MaterialTheme.colorScheme.onSurface,
                )
                OutlinedTextField(
                    value = endpoint,
                    onValueChange = { endpoint = it },
                    label = { Text("主机地址 (局域网 / Tailscale / HTTPS)") },
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth(),
                )
                OutlinedTextField(
                    value = code,
                    onValueChange = { code = it },
                    label = { Text("一次性配对码 (22 位)") },
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth(),
                )
                OutlinedTextField(
                    value = fingerprint,
                    onValueChange = { fingerprint = it },
                    label = { Text("公钥指纹 (11 位)") },
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth(),
                )
                Spacer(Modifier.height(4.dp))
                ElloPrimaryButton(
                    text = "继续核验",
                    onClick = {
                        showManualSheet = false
                        viewModel.onManualInputSubmitted(endpoint, code, fingerprint)
                    },
                    enabled = endpoint.isNotBlank() && code.isNotBlank() && fingerprint.isNotBlank(),
                    modifier = Modifier.fillMaxWidth(),
                )
                Spacer(Modifier.height(20.dp))
            }
        }
    }
}

/**
 * Single-purpose Ed25519 host identity & 11-character public-key fingerprint verification view
 * (`13-pairing-verify`).
 */
@Composable
private fun PairingIdentityVerifyView(
    parsed: ParsedPairingUri,
    isSubmitting: Boolean,
    errorMessage: String?,
    onCancel: () -> Unit,
    onConfirm: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val elloColors = ElloTheme.colors
    val transportLabel = when {
        parsed.transportHint == PairingTransportHint.RELAY -> "Relay"
        parsed.endpoint.contains(".ts.net") || parsed.endpoint.contains("://100.") -> "Tailscale"
        parsed.endpoint.startsWith("https://") -> "HTTPS 直连"
        else -> "局域网直连"
    }

    Column(
        modifier = modifier
            .fillMaxSize()
            .background(elloColors.groupedPage)
            .statusBarsPadding()
            .navigationBarsPadding(),
    ) {
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .height(54.dp)
                .padding(horizontal = 8.dp),
        ) {
            IconButton(
                onClick = onCancel,
                enabled = !isSubmitting,
                modifier = Modifier
                    .size(44.dp)
                    .align(Alignment.CenterStart),
            ) {
                Icon(
                    imageVector = Icons.AutoMirrored.Rounded.ArrowBack,
                    contentDescription = "返回",
                    tint = MaterialTheme.colorScheme.onSurface,
                )
            }
            Text(
                text = "核验主机身份",
                style = MaterialTheme.typography.titleMedium,
                color = MaterialTheme.colorScheme.onSurface,
                modifier = Modifier.align(Alignment.Center),
            )
        }

        Column(
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth()
                .padding(horizontal = 16.dp),
            verticalArrangement = Arrangement.Center,
        ) {
            Surface(
                modifier = Modifier.fillMaxWidth(),
                shape = RoundedCornerShape(ElloRadii.ModalAndDeckCard),
                color = elloColors.surfaceGroup,
                tonalElevation = 0.dp,
                shadowElevation = 0.dp,
            ) {
                Column(
                    modifier = Modifier.padding(22.dp),
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.spacedBy(14.dp),
                ) {
                    Text(
                        text = "Ello 主机",
                        style = MaterialTheme.typography.headlineSmall,
                        color = MaterialTheme.colorScheme.onSurface,
                        textAlign = TextAlign.Center,
                    )
                    Text(
                        text = parsed.endpoint,
                        style = ElloTheme.monospaceCodeStyle,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                        textAlign = TextAlign.Center,
                    )

                    InsetKeyValueGroup(
                        fields = listOf(
                            InboxReviewField("连接通道", transportLabel),
                            InboxReviewField("设备角色", "移动伴侣客户端"),
                        ),
                    )

                    Ed25519FingerprintBox(fingerprint = parsed.fingerprint)

                    if (!errorMessage.isNullOrBlank()) {
                        Text(
                            text = errorMessage,
                            style = MaterialTheme.typography.bodySmall,
                            color = elloColors.dotError,
                            textAlign = TextAlign.Center,
                        )
                    }
                }
            }
        }

        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 16.dp, vertical = 14.dp),
            verticalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            ElloPrimaryButton(
                text = if (isSubmitting) "正在验证签名…" else "确认并完成配对",
                onClick = onConfirm,
                enabled = !isSubmitting,
                modifier = Modifier.fillMaxWidth(),
            )
            ElloTextActionButton(
                text = "取消",
                onClick = onCancel,
                enabled = !isSubmitting,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
                modifier = Modifier.fillMaxWidth(),
            )
        }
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
    val analysisExecutor = remember { Executors.newSingleThreadExecutor() }
    val barcodeScanner = remember {
        val options = BarcodeScannerOptions.Builder()
            .setBarcodeFormats(Barcode.FORMAT_QR_CODE)
            .build()
        BarcodeScanning.getClient(options)
    }

    DisposableEffect(Unit) {
        onDispose {
            barcodeScanner.close()
            analysisExecutor.shutdown()
        }
    }

    AndroidView(
        modifier = modifier,
        factory = { ctx ->
            val previewView = PreviewView(ctx)
            val cameraProviderFuture = ProcessCameraProvider.getInstance(ctx)
            cameraProviderFuture.addListener(
                {
                    val cameraProvider = cameraProviderFuture.get()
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
                        val mediaImage = imageProxy.image
                        if (mediaImage != null) {
                            val inputImage = InputImage.fromMediaImage(
                                mediaImage,
                                imageProxy.imageInfo.rotationDegrees,
                            )
                            barcodeScanner.process(inputImage)
                                .addOnSuccessListener { barcodes ->
                                    val pairUri = barcodes.firstNotNullOfOrNull { it.rawValue }
                                        ?.takeIf { it.startsWith("ello://pair") }
                                    if (pairUri != null) {
                                        onQrDetected(pairUri)
                                    }
                                }
                                .addOnCompleteListener {
                                    imageProxy.close()
                                }
                        } else {
                            imageProxy.close()
                        }
                    }

                    runCatching {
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
