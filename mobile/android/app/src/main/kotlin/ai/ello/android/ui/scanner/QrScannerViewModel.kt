package ai.ello.android.ui.scanner

import ai.ello.android.core.model.Base64UrlCodec
import ai.ello.android.core.model.PairingTransportHint
import ai.ello.android.core.model.PairingUriException
import ai.ello.android.core.model.ParsedPairingUri
import ai.ello.android.core.network.ConnectivityObserver
import ai.ello.android.data.PairingDataSource
import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import dagger.hilt.android.lifecycle.HiltViewModel
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import java.net.URI
import javax.inject.Inject

/** Immutable UI state for offline QR scanning and `13-pairing-verify` fingerprint verification. */
data class QrScannerUiState(
    val pendingConfirmation: ParsedPairingUri? = null,
    val isOnline: Boolean = true,
    val isSubmitting: Boolean = false,
    val isLoopbackBlocked: Boolean = false,
    val errorMessage: String? = null,
    val verifyErrorMessage: String? = null,
    val pairedSuccessfully: Boolean = false,
)

/**
 * ViewModel for the offline QR scanner and dedicated `13-pairing-verify` screen.
 *
 * Enforces:
 * - Zero network requests during QR / album image / manual URI parsing;
 * - Immediate local interception of `127.0.0.1` / `localhost` / `::1` loopback pairing URIs;
 * - Live connectivity observation so disabling airplane mode clears the offline hint immediately;
 * - Keeping the user on `PairingVerifyScreen` with an inline red error + `重新扫码` action if
 *   Ed25519 signature verification, role validation, or pairing code expiry fails during handshake.
 */
@HiltViewModel
class QrScannerViewModel @Inject constructor(
    private val pairingDataSource: PairingDataSource,
    private val connectivityObserver: ConnectivityObserver,
) : ViewModel() {

    private val _uiState = MutableStateFlow(
        QrScannerUiState(isOnline = connectivityObserver.isOnline.value),
    )
    val uiState: StateFlow<QrScannerUiState> = _uiState.asStateFlow()

    init {
        viewModelScope.launch {
            connectivityObserver.isOnline.collect { online ->
                _uiState.update { it.copy(isOnline = online) }
            }
        }
    }

    /** Parses scanned, album-decoded, or pasted `ello://pair?v=1&...` locally without network I/O. */
    fun onRawUriReceived(rawUri: String) {
        if (_uiState.value.pendingConfirmation != null || _uiState.value.isSubmitting) return
        val result = pairingDataSource.parseForConfirmation(rawUri)
        result.onSuccess { parsed ->
            _uiState.update {
                it.copy(
                    pendingConfirmation = parsed,
                    isLoopbackBlocked = false,
                    errorMessage = null,
                    verifyErrorMessage = null,
                )
            }
        }.onFailure { err ->
            val isLoopback = err is PairingUriException.LoopbackEndpointNotReachable
            val cleanMessage = if (isLoopback) {
                LOOPBACK_BLOCKED_COPY
            } else {
                err.message ?: "无效的配对二维码，请确认扫描 Ello 桌面端生成的配对码"
            }
            _uiState.update {
                it.copy(
                    isLoopbackBlocked = isLoopback,
                    errorMessage = cleanMessage,
                )
            }
        }
    }

    /** Constructs and locally validates a pairing URI from manually entered host parameters. */
    fun onManualInputSubmitted(
        endpoint: String,
        code: String,
        fingerprint: String,
        nowEpochSeconds: Long = System.currentTimeMillis() / 1000L,
    ) {
        val cleanEndpoint = endpoint.trim().trimEnd('/')
        val encodedEndpoint = Base64UrlCodec.encodeNoPad(cleanEndpoint.toByteArray(Charsets.UTF_8))
        val futureExp = nowEpochSeconds + 300L
        val uri = "ello://pair?v=1&e=$encodedEndpoint&c=${code.trim()}&fp=${fingerprint.trim()}&r=u&x=$futureExp"
        onRawUriReceived(uri)
    }

    /** Surfaces a quiet scanner prompt when an album image does not contain a valid Ello pairing QR. */
    fun onAlbumDecodeError(message: String) {
        _uiState.update {
            it.copy(
                isLoopbackBlocked = false,
                errorMessage = message,
            )
        }
    }

    /** Leaves `PairingVerifyScreen` and returns to the live camera scanner (`取消` / `重新扫码`). */
    fun dismissConfirmation() {
        if (_uiState.value.isSubmitting) return
        _uiState.update {
            it.copy(
                pendingConfirmation = null,
                isLoopbackBlocked = false,
                errorMessage = null,
                verifyErrorMessage = null,
            )
        }
    }

    fun clearError() {
        _uiState.update { it.copy(isLoopbackBlocked = false, errorMessage = null) }
    }

    /**
     * Executes `POST /v1/pairing/exchange` + Tink Ed25519 signature & `ui_client` role verification.
     *
     * On failure, stays on `PairingVerifyScreen` with an inline red error so the user clearly
     * understands the cause and can retry or tap `重新扫码`.
     */
    fun confirmPairing() {
        val parsed = _uiState.value.pendingConfirmation ?: return
        if (_uiState.value.isSubmitting) return

        _uiState.update { it.copy(isSubmitting = true, verifyErrorMessage = null) }
        viewModelScope.launch {
            val result = pairingDataSource.completePairing(parsed)
            result.onSuccess {
                _uiState.update {
                    it.copy(
                        isSubmitting = false,
                        pendingConfirmation = null,
                        verifyErrorMessage = null,
                        pairedSuccessfully = true,
                    )
                }
            }.onFailure { err ->
                _uiState.update {
                    it.copy(
                        isSubmitting = false,
                        verifyErrorMessage = err.message ?: "主机身份核验或握手失败，请重新扫码重试",
                    )
                }
            }
        }
    }

    companion object {
        const val LOOPBACK_BLOCKED_COPY =
            "当前二维码指向桌面本机地址，手机无法直连。请在桌面端切换局域网或 Tailscale 地址后重新生成。"

        fun formatTransportChannel(parsed: ParsedPairingUri): String = when {
            parsed.transportHint == PairingTransportHint.RELAY -> "Relay 中继"
            parsed.endpoint.contains(".ts.net", ignoreCase = true) || parsed.endpoint.contains("://100.") -> "Tailscale 直连"
            parsed.endpoint.startsWith("https://", ignoreCase = true) -> "HTTPS 直连"
            else -> "局域网直连"
        }

        fun formatEndpointAddress(endpoint: String): String =
            endpoint.removePrefix("https://").removePrefix("http://").trimEnd('/')

        fun deriveHostDisplayTitle(endpoint: String): String {
            val host = runCatching { URI(endpoint).host }.getOrNull()?.trim().orEmpty()
            if (host.isBlank()) return "Ello 主机"
            val isIpLiteral = host.all { it.isDigit() || it == '.' || it == ':' }
            if (isIpLiteral) return "Ello 主机"
            val label = host.substringBefore('.')
            return label.takeIf { it.isNotBlank() } ?: host
        }
    }
}
