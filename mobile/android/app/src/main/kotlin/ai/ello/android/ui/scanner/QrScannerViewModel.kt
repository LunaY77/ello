package ai.ello.android.ui.scanner

import ai.ello.android.core.model.Base64UrlCodec
import ai.ello.android.core.model.ParsedPairingUri
import ai.ello.android.core.network.PairingService
import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import dagger.hilt.android.lifecycle.HiltViewModel
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import javax.inject.Inject

data class QrScannerUiState(
    val pendingConfirmation: ParsedPairingUri? = null,
    val isSubmitting: Boolean = false,
    val errorMessage: String? = null,
    val pairedSuccessfully: Boolean = false,
)

@HiltViewModel
class QrScannerViewModel @Inject constructor(
    private val pairingService: PairingService,
) : ViewModel() {

    private val _uiState = MutableStateFlow(QrScannerUiState())
    val uiState: StateFlow<QrScannerUiState> = _uiState.asStateFlow()

    /** Parses scanned or pasted `ello://pair?v=1&...` locally before requesting user confirmation. */
    fun onRawUriReceived(rawUri: String) {
        if (_uiState.value.pendingConfirmation != null || _uiState.value.isSubmitting) return
        val result = pairingService.parseForConfirmation(rawUri)
        result.onSuccess { parsed ->
            _uiState.update { it.copy(pendingConfirmation = parsed, errorMessage = null) }
        }.onFailure { err ->
            _uiState.update { it.copy(errorMessage = err.message ?: "无效的配对二维码") }
        }
    }

    /** Constructs and validates a pairing URI from manually entered endpoint, code, and fingerprint. */
    fun onManualInputSubmitted(endpoint: String, code: String, fingerprint: String) {
        val cleanEndpoint = endpoint.trim().trimEnd('/')
        val encodedEndpoint = Base64UrlCodec.encodeNoPad(cleanEndpoint.toByteArray(Charsets.UTF_8))
        val futureExp = (System.currentTimeMillis() / 1000L) + 300L
        val uri = "ello://pair?v=1&e=$encodedEndpoint&c=${code.trim()}&fp=${fingerprint.trim()}&r=u&x=$futureExp"
        onRawUriReceived(uri)
    }

    fun dismissConfirmation() {
        _uiState.update { it.copy(pendingConfirmation = null, errorMessage = null) }
    }

    fun clearError() {
        _uiState.update { it.copy(errorMessage = null) }
    }

    /** Executes `POST /v1/pairing/exchange` + Tink Ed25519 verification and stores credentials on success. */
    fun confirmPairing() {
        val parsed = _uiState.value.pendingConfirmation ?: return
        if (_uiState.value.isSubmitting) return

        _uiState.update { it.copy(isSubmitting = true, errorMessage = null) }
        viewModelScope.launch {
            val result = pairingService.completePairing(parsed)
            result.onSuccess {
                _uiState.update {
                    it.copy(
                        isSubmitting = false,
                        pendingConfirmation = null,
                        pairedSuccessfully = true,
                    )
                }
            }.onFailure { err ->
                _uiState.update {
                    it.copy(
                        isSubmitting = false,
                        pendingConfirmation = null,
                        errorMessage = err.message ?: "配对失败，请重试",
                    )
                }
            }
        }
    }
}
