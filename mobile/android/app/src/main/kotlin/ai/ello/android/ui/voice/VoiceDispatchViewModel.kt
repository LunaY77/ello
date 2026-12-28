package ai.ello.android.ui.voice

import ai.ello.android.core.database.BotEntity
import ai.ello.android.core.designsystem.VoiceTargetBotOption
import ai.ello.android.core.model.CalmConnectionState
import ai.ello.android.core.model.GlobalRunActivityPayload
import ai.ello.android.core.network.ApiHttpException
import ai.ello.android.data.ChatDataSource
import ai.ello.android.data.HostStateSource
import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import dagger.hilt.android.lifecycle.HiltViewModel
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharingStarted
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.stateIn
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import javax.inject.Inject

/** Immutable UI state for `08-voice-quick-dispatch`. */
data class VoiceDispatchUiState(
    val isOpen: Boolean = false,
    val isOffline: Boolean = false,
    val targetBot: VoiceTargetBotOption? = null,
    val recentBots: List<VoiceTargetBotOption> = emptyList(),
    val allBots: List<VoiceTargetBotOption> = emptyList(),
    val transcript: String = "",
    val elapsedSeconds: Int = 0,
    val isListening: Boolean = false,
    val isSending: Boolean = false,
    val showAllBotsSheet: Boolean = false,
    val placeholderText: String = "正在聆听…",
)

private data class VoiceLocalState(
    val isOpen: Boolean = false,
    val selectedBotId: String? = null,
    val committedTranscript: String = "",
    val partialTranscript: String = "",
    val elapsedSeconds: Int = 0,
    val isListening: Boolean = false,
    val isSending: Boolean = false,
    val showAllBotsSheet: Boolean = false,
    val placeholderText: String = "正在聆听…",
)

/**
 * ViewModel for `08-voice-quick-dispatch`: manages Paseo-style live dictation overlay,
 * recent-3 Bot target switching (short press default primary Bot, long press quick-pick),
 * real-time transcript preview, offline draft handoff, and direct message dispatch.
 */
@HiltViewModel
class VoiceDispatchViewModel @Inject constructor(
    private val hostState: HostStateSource,
    private val chatData: ChatDataSource,
) : ViewModel() {

    private val localState = MutableStateFlow(VoiceLocalState())
    private var timerJob: Job? = null

    val uiState: StateFlow<VoiceDispatchUiState> = combine(
        hostState.calmConnectionState,
        hostState.bots,
        hostState.liveRunActivities,
        localState,
    ) { calm, bots, liveRuns, local ->
        val enabled = bots.filter { it.enabled }
        val ranked = rankRecentBots(enabled, liveRuns)
        val allOptions = ranked.map { bot ->
            VoiceTargetBotOption(
                id = bot.id,
                name = bot.name.removePrefix("@"),
                avatarRef = bot.avatarRef,
            )
        }
        val recentOptions = allOptions.take(3)
        val selectedTarget = local.selectedBotId?.let { id ->
            allOptions.firstOrNull { it.id == id }
        } ?: recentOptions.firstOrNull()

        val combinedText = buildString {
            if (local.committedTranscript.isNotBlank()) append(local.committedTranscript.trim())
            if (local.partialTranscript.isNotBlank()) {
                if (isNotEmpty()) append(' ')
                append(local.partialTranscript.trim())
            }
        }

        VoiceDispatchUiState(
            isOpen = local.isOpen,
            isOffline = calm is CalmConnectionState.OfflineCached ||
                calm is CalmConnectionState.Unauthorized401,
            targetBot = selectedTarget,
            recentBots = recentOptions,
            allBots = allOptions,
            transcript = combinedText,
            elapsedSeconds = local.elapsedSeconds,
            isListening = local.isListening,
            isSending = local.isSending,
            showAllBotsSheet = local.showAllBotsSheet,
            placeholderText = local.placeholderText,
        )
    }.stateIn(
        scope = viewModelScope,
        started = SharingStarted.WhileSubscribed(5_000),
        initialValue = VoiceDispatchUiState(),
    )

    fun open(
        initialBotId: String? = null,
        openAllBotsImmediately: Boolean = false,
    ) {
        stopTimer()
        localState.value = VoiceLocalState(
            isOpen = true,
            selectedBotId = initialBotId ?: localState.value.selectedBotId,
            committedTranscript = "",
            partialTranscript = "",
            elapsedSeconds = 0,
            isListening = true,
            isSending = false,
            showAllBotsSheet = openAllBotsImmediately,
            placeholderText = "正在聆听…",
        )
        startTimer()
    }

    fun dismiss() {
        stopTimer()
        localState.update {
            it.copy(
                isOpen = false,
                isListening = false,
                isSending = false,
                showAllBotsSheet = false,
                committedTranscript = "",
                partialTranscript = "",
                elapsedSeconds = 0,
            )
        }
    }

    fun selectTargetBot(bot: VoiceTargetBotOption) {
        localState.update { it.copy(selectedBotId = bot.id, showAllBotsSheet = false) }
    }

    fun openAllBotsPicker() {
        localState.update { it.copy(showAllBotsSheet = true) }
    }

    fun dismissAllBotsPicker() {
        localState.update { it.copy(showAllBotsSheet = false) }
    }

    fun onListeningStarted() {
        localState.update { it.copy(isListening = true, placeholderText = "正在聆听…") }
        startTimer()
    }

    /** Restarts live voice listening after silence/no-match timeout without losing committed text. */
    fun onRestartListening() {
        stopTimer()
        localState.update {
            it.copy(
                isListening = true,
                placeholderText = "正在聆听…",
            )
        }
        startTimer()
    }

    fun onPartialTranscript(partial: String) {
        localState.update { it.copy(partialTranscript = partial) }
    }

    fun onFinalTranscript(finalText: String) {
        val cleaned = finalText.trim()
        if (cleaned.isEmpty()) return
        localState.update { state ->
            val merged = if (state.committedTranscript.isBlank()) {
                cleaned
            } else {
                "${state.committedTranscript.trimEnd()} $cleaned"
            }
            state.copy(committedTranscript = merged, partialTranscript = "")
        }
    }

    fun onRecognitionNotice(message: String, listeningActive: Boolean = false) {
        if (!listeningActive) stopTimer()
        localState.update {
            it.copy(
                isListening = listeningActive,
                placeholderText = message,
            )
        }
    }

    fun directSend(
        onDispatched: (botId: String, botName: String, sessionId: String) -> Unit,
        onOfflineDraftFallback: (botId: String, botName: String, draft: String) -> Unit,
    ) {
        val snapshot = uiState.value
        val target = snapshot.targetBot ?: return
        val text = snapshot.transcript.trim()
        if (text.isEmpty() || snapshot.isSending) return

        if (snapshot.isOffline) {
            dismiss()
            onOfflineDraftFallback(target.id, target.name, text)
            return
        }

        val host = hostState.activeHost.value ?: run {
            dismiss()
            onOfflineDraftFallback(target.id, target.name, text)
            return
        }

        stopTimer()
        localState.update { it.copy(isListening = false, isSending = true) }
        viewModelScope.launch {
            runCatching {
                val session = chatData.resolveOrCreateBotSession(host, target.id)
                val botsByName = snapshot.allBots.associate { it.name.removePrefix("@") to it.id }
                chatData.sendMessage(host, session.id, text, botsByName)
                session.id
            }.onSuccess { sessionId ->
                dismiss()
                onDispatched(target.id, target.name, sessionId)
            }.onFailure { err ->
                if (err is CancellationException) throw err
                if (err is ApiHttpException && err.isUnauthorized) {
                    hostState.handleUnauthorized401(host.id)
                }
                dismiss()
                onOfflineDraftFallback(target.id, target.name, text)
            }
        }
    }

    private fun startTimer() {
        if (timerJob?.isActive == true) return
        timerJob = viewModelScope.launch {
            while (localState.value.isOpen && localState.value.isListening) {
                delay(1_000L)
                if (localState.value.isOpen && localState.value.isListening) {
                    localState.update { it.copy(elapsedSeconds = it.elapsedSeconds + 1) }
                }
            }
        }
    }

    private fun stopTimer() {
        timerJob?.cancel()
        timerJob = null
    }

    override fun onCleared() {
        stopTimer()
        super.onCleared()
    }

    companion object {
        /** Ranks Bots for quick voice targeting: running -> pending -> non-paused -> recent activity. */
        fun rankRecentBots(
            bots: List<BotEntity>,
            liveRuns: Map<String, GlobalRunActivityPayload>,
        ): List<BotEntity> {
            val activeBotIds = liveRuns.values.filter { it.isActiveRun }.map { it.botId }.toSet()
            return bots.sortedWith(
                compareBy<BotEntity> { it.paused }
                    .thenByDescending { it.id in activeBotIds || it.activeRunCount > 0 }
                    .thenByDescending { it.pendingInboxCount }
                    .thenByDescending { it.lastActivityAt },
            )
        }
    }
}
