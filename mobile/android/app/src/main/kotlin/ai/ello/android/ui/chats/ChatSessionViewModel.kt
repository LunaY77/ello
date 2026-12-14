package ai.ello.android.ui.chats

import ai.ello.android.core.database.BotEntity
import ai.ello.android.core.database.SessionRecordEntity
import ai.ello.android.core.model.ElloJson
import ai.ello.android.core.model.HostProfile
import ai.ello.android.core.model.SessionCursorTracker
import ai.ello.android.core.model.SessionEventType
import ai.ello.android.core.model.SessionRecordParser
import ai.ello.android.core.model.SessionStreamEvent
import ai.ello.android.core.model.SyncConnectionState
import ai.ello.android.core.network.ElloHttpException
import ai.ello.android.data.ActiveHostCoordinator
import ai.ello.android.data.ChatRepository
import ai.ello.android.data.SessionStreamUpdate
import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import dagger.hilt.android.lifecycle.HiltViewModel
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharingStarted
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.stateIn
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.jsonPrimitive
import javax.inject.Inject

/** Rendered chat item representing either a user message or an assistant response + tool traces. */
data class ChatMessageUi(
    val id: String,
    val isUser: Boolean,
    val markdownText: String,
    val thinkingText: String = "",
    val toolTraces: List<ToolTraceItem> = emptyList(),
    val isStreaming: Boolean = false,
)

/** Single tool call step rendered inside the collapsible `ProcessTrace` vertical-bar block. */
data class ToolTraceItem(
    val callId: String,
    val toolName: String,
    val summary: String,
    val output: String = "",
    val finished: Boolean = false,
)

data class ChatSessionUiState(
    val botId: String = "",
    val botName: String = "",
    val sessionId: String? = null,
    val isRunning: Boolean = false,
    val isOffline: Boolean = false,
    val isLoading: Boolean = true,
    val messages: List<ChatMessageUi> = emptyList(),
    val streamingThinking: String = "",
    val streamingTools: List<ToolTraceItem> = emptyList(),
    val streamingText: String = "",
    val composerText: String = "",
    val errorBanner: String? = null,
)

/**
 * Manages a single Bot chat session: loads cached & remote records, streams live
 * `/v1/sessions/{sid}/stream` SSE events with `Last-Event-ID` & `resync_required` recovery,
 * and handles idempotent message submission and run stop.
 */
@HiltViewModel
class ChatSessionViewModel @Inject constructor(
    private val hostCoordinator: ActiveHostCoordinator,
    private val chatRepository: ChatRepository,
) : ViewModel() {

    private val _uiState = MutableStateFlow(ChatSessionUiState())
    val uiState: StateFlow<ChatSessionUiState> = _uiState.asStateFlow()

    val availableBots: StateFlow<List<BotEntity>> = hostCoordinator.bots.stateIn(
        scope = viewModelScope,
        started = SharingStarted.WhileSubscribed(5_000),
        initialValue = emptyList(),
    )

    private var streamJob: Job? = null
    private var recordsJob: Job? = null
    private var boundBotId: String? = null
    private val cursorTracker = SessionCursorTracker()
    private var latestRenderedRecordSeq: Long = 0L
    private var pendingClearStreamingAtSeq: Long? = null

    init {
        viewModelScope.launch {
            hostCoordinator.connectionState.collect { conn ->
                _uiState.update {
                    it.copy(isOffline = conn is SyncConnectionState.OfflineReconnecting || conn is SyncConnectionState.Unauthorized401)
                }
            }
        }
    }

    fun bind(botId: String, botName: String) {
        if (boundBotId == botId && _uiState.value.sessionId != null) return
        boundBotId = botId
        cursorTracker.reset()
        latestRenderedRecordSeq = 0L
        pendingClearStreamingAtSeq = null
        _uiState.update {
            it.copy(
                botId = botId,
                botName = botName.removePrefix("@"),
                isLoading = true,
                errorBanner = null,
            )
        }

        val host = hostCoordinator.activeHost.value ?: run {
            _uiState.update { it.copy(isLoading = false, errorBanner = "未连接主脑") }
            return
        }

        viewModelScope.launch {
            runCatching {
                val session = chatRepository.resolveOrCreateBotSession(host, botId)
                _uiState.update {
                    it.copy(
                        sessionId = session.id,
                        isRunning = session.activeRunStatus == "running" || session.activeRunStatus == "queued",
                    )
                }
                observeCachedRecords(host.id, session.id)
                val syncResult = chatRepository.syncRecords(host, session.id)
                cursorTracker.onRecordsSynced(syncResult.latestRecordSeq)
                _uiState.update { it.copy(isLoading = false) }
                // Initial Session SSE connects with lastSseEventSeq = 0 (never DAG record seq).
                startSessionStream(host, session.id)
            }.onFailure { err ->
                if (err is CancellationException) throw err
                if (err is ElloHttpException && err.isUnauthorized) {
                    hostCoordinator.handleUnauthorized401(host.id)
                }
                _uiState.update {
                    it.copy(
                        isLoading = false,
                        errorBanner = err.message ?: "无法加载对话",
                    )
                }
            }
        }
    }

    fun updateComposerText(text: String) {
        _uiState.update { it.copy(composerText = text) }
    }

    fun appendMention(botName: String) {
        val pureName = botName.removePrefix("@")
        _uiState.update { state ->
            val current = state.composerText
            val atIndex = current.lastIndexOf('@')
            val updated = if (atIndex >= 0) {
                current.substring(0, atIndex) + "@$pureName "
            } else {
                "$current@$pureName "
            }
            state.copy(composerText = updated)
        }
    }

    fun appendVoiceTranscript(transcript: String) {
        val cleaned = transcript.trim()
        if (cleaned.isEmpty()) return
        _uiState.update { state ->
            val prefix = if (state.composerText.isBlank()) "" else "${state.composerText.trimEnd()} "
            state.copy(composerText = prefix + cleaned)
        }
    }

    fun sendMessage() {
        val host = hostCoordinator.activeHost.value ?: return
        val sessionId = _uiState.value.sessionId ?: return
        val text = _uiState.value.composerText.trim()
        if (text.isEmpty() || _uiState.value.isOffline) return

        _uiState.update { it.copy(composerText = "", isRunning = true, errorBanner = null) }
        viewModelScope.launch {
            val botsMap = availableBots.value.associate { it.name.removePrefix("@") to it.id }
            runCatching {
                chatRepository.sendMessage(host, sessionId, text, botsMap)
                val syncResult = chatRepository.syncRecords(host, sessionId, afterSeq = cursorTracker.lastRecordSeq)
                cursorTracker.onRecordsSynced(syncResult.latestRecordSeq)
            }.onFailure { err ->
                if (err is CancellationException) throw err
                if (err is ElloHttpException && err.isUnauthorized) {
                    hostCoordinator.handleUnauthorized401(host.id)
                }
                _uiState.update {
                    it.copy(
                        composerText = text,
                        isRunning = false,
                        errorBanner = err.message ?: "发送失败",
                    )
                }
            }
        }
    }

    fun stopGeneration() {
        val host = hostCoordinator.activeHost.value ?: return
        val sessionId = _uiState.value.sessionId ?: return
        viewModelScope.launch {
            runCatching { chatRepository.stopGeneration(host, sessionId) }.onFailure { err ->
                if (err is CancellationException) throw err
                if (err is ElloHttpException && err.isUnauthorized) {
                    hostCoordinator.handleUnauthorized401(host.id)
                }
            }
            _uiState.update { it.copy(isRunning = false) }
        }
    }

    private fun observeCachedRecords(hostProfileId: String, sessionId: String) {
        recordsJob?.cancel()
        recordsJob = viewModelScope.launch {
            chatRepository.observeCachedRecords(hostProfileId, sessionId).collect { entities ->
                val maxEntitySeq = entities.maxOfOrNull { it.seq } ?: 0L
                if (maxEntitySeq > latestRenderedRecordSeq) {
                    latestRenderedRecordSeq = maxEntitySeq
                }
                val rendered = entities.mapNotNull { mapRecordEntityToUi(it) }
                _uiState.update { state ->
                    val targetClearSeq = pendingClearStreamingAtSeq
                    if (targetClearSeq != null && maxEntitySeq >= targetClearSeq) {
                        pendingClearStreamingAtSeq = null
                        state.copy(
                            messages = rendered,
                            streamingText = "",
                            streamingThinking = "",
                            streamingTools = emptyList(),
                        )
                    } else {
                        state.copy(messages = rendered)
                    }
                }
            }
        }
    }

    private fun startSessionStream(host: HostProfile, sessionId: String) {
        streamJob?.cancel()
        streamJob = viewModelScope.launch {
            var backoffMs = 1_000L
            while (true) {
                var stopLoop = false
                try {
                    chatRepository.streamSession(host, sessionId, cursorTracker.lastSseEventSeq).collect { update ->
                        when (update) {
                            SessionStreamUpdate.Connected -> {
                                backoffMs = 1_000L
                            }
                            is SessionStreamUpdate.ResyncRequired -> {
                                // Re-align ONLY the ephemeral SSE cursor to SessionResyncEvent.latest_seq
                                // and recover missed persistent DAG records using lastRecordSeq.
                                cursorTracker.onSseResyncRequired(update.event?.latestSeq)
                                val prevRecordSeq = cursorTracker.lastRecordSeq
                                val syncResult = chatRepository.syncRecords(
                                    host = host,
                                    sessionId = sessionId,
                                    afterSeq = prevRecordSeq,
                                )
                                reconcileStreamingAfterRecordSync(prevRecordSeq, syncResult.latestRecordSeq, syncResult.fetchedCount)
                            }
                            is SessionStreamUpdate.Event -> {
                                handleSessionEvent(host, sessionId, update.event)
                            }
                            is SessionStreamUpdate.Disconnected -> {
                                if (update.httpStatusCode == 401) {
                                    hostCoordinator.handleUnauthorized401(host.id)
                                    stopLoop = true
                                }
                            }
                        }
                    }
                } catch (e: CancellationException) {
                    throw e
                } catch (e: ElloHttpException) {
                    if (e.isUnauthorized) {
                        hostCoordinator.handleUnauthorized401(host.id)
                        stopLoop = true
                    }
                } catch (_: Exception) {
                    // Retry below with bounded backoff
                }
                if (stopLoop) break
                delay(backoffMs)
                backoffMs = (backoffMs * 2).coerceAtMost(15_000L)
            }
        }
    }

    private suspend fun handleSessionEvent(
        host: HostProfile,
        sessionId: String,
        event: SessionStreamEvent,
    ) {
        // Track SessionEventBus frame seq separately; never overwrite lastRecordSeq.
        cursorTracker.onSseEvent(event.seq)
        when (event.event) {
            SessionEventType.RUN_STATE -> {
                val status = event.payload["status"]?.jsonPrimitive?.contentOrNull.orEmpty()
                val active = status == "running" || status == "queued"
                if (active) {
                    pendingClearStreamingAtSeq = null
                }
                _uiState.update { it.copy(isRunning = active) }
                if (!active) {
                    val prevRecordSeq = cursorTracker.lastRecordSeq
                    val syncResult = runCatching {
                        chatRepository.syncRecords(host, sessionId, afterSeq = prevRecordSeq)
                    }
                    val err = syncResult.exceptionOrNull()
                    if (err is CancellationException) throw err
                    if (err is ElloHttpException && err.isUnauthorized) {
                        hostCoordinator.handleUnauthorized401(host.id)
                        throw err
                    }
                    syncResult.getOrNull()?.let { res ->
                        reconcileStreamingAfterRecordSync(prevRecordSeq, res.latestRecordSeq, res.fetchedCount)
                    }
                }
            }
            SessionEventType.TEXT_DELTA -> {
                val delta = event.payload["delta"]?.jsonPrimitive?.contentOrNull
                    ?: event.payload["text"]?.jsonPrimitive?.contentOrNull
                    ?: ""
                if (delta.isNotEmpty()) {
                    _uiState.update { it.copy(isRunning = true, streamingText = it.streamingText + delta) }
                }
            }
            SessionEventType.THINKING_DELTA -> {
                val delta = event.payload["delta"]?.jsonPrimitive?.contentOrNull
                    ?: event.payload["text"]?.jsonPrimitive?.contentOrNull
                    ?: ""
                if (delta.isNotEmpty()) {
                    _uiState.update { it.copy(isRunning = true, streamingThinking = it.streamingThinking + delta) }
                }
            }
            SessionEventType.TOOL_STARTED -> {
                val callId = event.payload["call_id"]?.jsonPrimitive?.contentOrNull ?: event.seq.toString()
                val toolName = event.payload["tool_name"]?.jsonPrimitive?.contentOrNull
                    ?: event.payload["name"]?.jsonPrimitive?.contentOrNull
                    ?: "tool"
                val summary = event.payload["summary"]?.jsonPrimitive?.contentOrNull
                    ?: event.payload["command"]?.jsonPrimitive?.contentOrNull
                    ?: ""
                _uiState.update { state ->
                    val updated = state.streamingTools.filterNot { it.callId == callId } +
                        ToolTraceItem(callId = callId, toolName = toolName, summary = summary)
                    state.copy(isRunning = true, streamingTools = updated)
                }
            }
            SessionEventType.TOOL_DELTA -> {
                val callId = event.payload["call_id"]?.jsonPrimitive?.contentOrNull ?: return
                val chunk = event.payload["delta"]?.jsonPrimitive?.contentOrNull
                    ?: event.payload["output"]?.jsonPrimitive?.contentOrNull
                    ?: ""
                if (chunk.isNotEmpty()) {
                    _uiState.update { state ->
                        val updated = state.streamingTools.map { trace ->
                            if (trace.callId == callId) trace.copy(output = trace.output + chunk) else trace
                        }
                        state.copy(streamingTools = updated)
                    }
                }
            }
            SessionEventType.TOOL_FINISHED -> {
                val callId = event.payload["call_id"]?.jsonPrimitive?.contentOrNull ?: return
                val output = event.payload["output"]?.jsonPrimitive?.contentOrNull
                _uiState.update { state ->
                    val updated = state.streamingTools.map { trace ->
                        if (trace.callId == callId) {
                            trace.copy(
                                finished = true,
                                output = output ?: trace.output,
                            )
                        } else {
                            trace
                        }
                    }
                    state.copy(streamingTools = updated)
                }
            }
            SessionEventType.ERROR -> {
                val message = event.payload["message"]?.jsonPrimitive?.contentOrNull ?: "执行出错"
                _uiState.update { it.copy(isRunning = false, errorBanner = message) }
            }
            else -> Unit
        }
    }

    /**
     * Clears live streaming buffers ONLY after confirming new persisted records arrived from
     * `/v1/sessions/{sid}/records` and entered the observed Room list, preventing freshly
     * streamed assistant replies from vanishing before persistence is rendered.
     */
    private fun reconcileStreamingAfterRecordSync(
        prevRecordSeq: Long,
        latestRecordSeq: Long,
        fetchedCount: Int,
    ) {
        val advanced = cursorTracker.onRecordsSynced(latestRecordSeq)
        if (advanced || fetchedCount > 0) {
            if (latestRenderedRecordSeq >= latestRecordSeq) {
                pendingClearStreamingAtSeq = null
                clearStreamingBuffers()
            } else {
                pendingClearStreamingAtSeq = latestRecordSeq
            }
        } else if (latestRecordSeq == prevRecordSeq && _uiState.value.streamingText.isBlank()) {
            // No streamed text to preserve (e.g. tool-only or already-empty turn): clear metadata.
            clearStreamingBuffers()
        }
    }

    private fun clearStreamingBuffers() {
        _uiState.update {
            it.copy(
                streamingText = "",
                streamingThinking = "",
                streamingTools = emptyList(),
            )
        }
    }

    override fun onCleared() {
        streamJob?.cancel()
        recordsJob?.cancel()
        super.onCleared()
    }

    private fun mapRecordEntityToUi(entity: SessionRecordEntity): ChatMessageUi? {
        val dataObj = runCatching {
            ElloJson.decodeFromString(JsonObject.serializer(), entity.dataJson)
        }.getOrNull() ?: return null

        val parsed = SessionRecordParser.parse(
            kind = entity.kind,
            role = entity.role,
            data = dataObj,
        ) ?: return null

        return ChatMessageUi(
            id = entity.nodeId,
            isUser = parsed.isUser,
            markdownText = parsed.markdownText,
            thinkingText = parsed.thinkingText,
        )
    }
}
