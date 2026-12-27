package ai.ello.android.ui.scanner

import ai.ello.android.core.designsystem.BorderlessListGroup
import ai.ello.android.core.designsystem.Ed25519FingerprintBox
import ai.ello.android.core.designsystem.ElloPrimaryButton
import ai.ello.android.core.designsystem.ElloRadii
import ai.ello.android.core.designsystem.ElloTextActionButton
import ai.ello.android.core.designsystem.ElloTheme
import ai.ello.android.core.designsystem.InsetKeyValueGroup
import ai.ello.android.core.designsystem.StatusDot
import ai.ello.android.core.designsystem.StatusDotKind
import ai.ello.android.core.model.InboxReviewField
import ai.ello.android.core.model.ParsedPairingUri
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import androidx.compose.foundation.background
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
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.rounded.ArrowBack
import androidx.compose.material.icons.outlined.DesktopWindows
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

/**
 * Dedicated single-purpose host identity & 11-character Ed25519 public-key fingerprint
 * verification screen (`13-pairing-verify`).
 *
 * Entered strictly after offline QR / album / manual URI validation passes. Performs the
 * `POST /v1/pairing/exchange` handshake, Ed25519 challenge signature check, and `ui_client` role
 * check before writing any credentials into Tink AEAD + Android Keystore storage.
 */
@Composable
fun PairingVerifyScreen(
    parsed: ParsedPairingUri,
    isSubmitting: Boolean,
    errorMessage: String?,
    onCancel: () -> Unit,
    onRescan: () -> Unit,
    onConfirm: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val elloColors = ElloTheme.colors
    val context = LocalContext.current

    val isDeviceOffline = remember(context, isSubmitting, errorMessage) {
        val cm = context.getSystemService(ConnectivityManager::class.java)
        val caps = cm?.getNetworkCapabilities(cm.activeNetwork)
        caps?.hasCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET) != true
    }

    val hostTitle = remember(parsed.endpoint) { QrScannerViewModel.deriveHostDisplayTitle(parsed.endpoint) }
    val addressText = remember(parsed.endpoint) { QrScannerViewModel.formatEndpointAddress(parsed.endpoint) }
    val transportLabel = remember(parsed) { QrScannerViewModel.formatTransportChannel(parsed) }

    Column(
        modifier = modifier
            .fillMaxSize()
            .background(elloColors.groupedPage)
            .statusBarsPadding()
            .navigationBarsPadding(),
    ) {
        // Transparent borderless top bar: Back + optically centered `核验主机身份`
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

        if (isDeviceOffline) {
            BorderlessListGroup(
                containerColor = elloColors.surfaceGroup,
                contentPadding = PaddingValues(horizontal = 14.dp, vertical = 12.dp),
                modifier = Modifier.padding(horizontal = 16.dp, vertical = 4.dp),
            ) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    StatusDot(kind = StatusDotKind.IDLE)
                    Spacer(Modifier.width(10.dp))
                    Text(
                        text = "当前未连接网络，连网后点击确认即可完成绑定",
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                    )
                }
            }
        }

        Column(
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 16.dp, vertical = 12.dp),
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
                    modifier = Modifier.padding(horizontal = 20.dp, vertical = 26.dp),
                    horizontalAlignment = Alignment.CenterHorizontally,
                ) {
                    // Circular monochrome host icon badge
                    Box(
                        modifier = Modifier
                            .size(56.dp)
                            .clip(CircleShape)
                            .background(elloColors.insetSurface),
                        contentAlignment = Alignment.Center,
                    ) {
                        Icon(
                            imageVector = Icons.Outlined.DesktopWindows,
                            contentDescription = null,
                            tint = MaterialTheme.colorScheme.onSurface,
                            modifier = Modifier.size(26.dp),
                        )
                    }

                    Spacer(Modifier.height(16.dp))

                    Text(
                        text = hostTitle,
                        style = MaterialTheme.typography.headlineSmall.copy(
                            fontSize = 21.sp,
                            fontWeight = FontWeight.Bold,
                        ),
                        color = MaterialTheme.colorScheme.onSurface,
                        textAlign = TextAlign.Center,
                    )

                    Spacer(Modifier.height(4.dp))

                    Text(
                        text = addressText,
                        style = ElloTheme.monospaceCodeStyle,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                        textAlign = TextAlign.Center,
                    )

                    Spacer(Modifier.height(20.dp))

                    InsetKeyValueGroup(
                        fields = listOf(
                            InboxReviewField("连接通道", transportLabel),
                            InboxReviewField("设备角色", "移动客户端"),
                        ),
                    )

                    Spacer(Modifier.height(14.dp))

                    Ed25519FingerprintBox(
                        fingerprint = parsed.fingerprint,
                        headerLabel = "Ed25519 主机公钥指纹",
                        caption = "",
                    )

                    Spacer(Modifier.height(14.dp))

                    Text(
                        text = "请核对桌面端配对窗口中的指纹，确认完全一致后再完成绑定。",
                        style = MaterialTheme.typography.bodySmall,
                        color = elloColors.textMuted,
                        textAlign = TextAlign.Center,
                    )

                    if (!errorMessage.isNullOrBlank()) {
                        Spacer(Modifier.height(14.dp))
                        Text(
                            text = errorMessage,
                            style = MaterialTheme.typography.bodySmall,
                            color = elloColors.dotError,
                            textAlign = TextAlign.Center,
                        )
                        Spacer(Modifier.height(4.dp))
                        ElloTextActionButton(
                            text = "重新扫码",
                            onClick = onRescan,
                            enabled = !isSubmitting,
                            color = elloColors.link,
                        )
                    }
                }
            }
        }

        // Fixed single-hand thumb action stack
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
