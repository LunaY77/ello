package ai.ello.android.ui.chats

import ai.ello.android.core.database.BotEntity
import ai.ello.android.core.database.InboxItemEntity
import ai.ello.android.core.database.SessionDelegationEntity
import ai.ello.android.core.database.SessionEntity
import ai.ello.android.core.database.SessionRecordEntity
import ai.ello.android.core.designsystem.SessionSwitcherEntry
import ai.ello.android.core.designsystem.SessionSwitcherSectionKind
import ai.ello.android.core.model.CalmConnectionState
import ai.ello.android.core.model.ElloJson
import ai.ello.android.core.model.HostProfile
import ai.ello.android.core.model.InboxDecidedVia
import ai.ello.android.core.model.InboxItemView
import ai.ello.android.core.model.InboxKind
import ai.ello.android.core.model.InboxResolveRequest
import ai.ello.android.core.model.ParsedImageAttachment
import ai.ello.android.core.model.ParsedToolCallStep
import ai.ello.android.core.model.RunStatus
import ai.ello.android.core.model.SessionCursorTracker
import ai.ello.android.core.model.SessionEventType
import ai.ello.android.core.model.SessionRecordParser
import ai.ello.android.core.model.SessionSseEventParser
import ai.ello.android.core.model.SessionStreamEvent
import ai.ello.android.core.network.ApiHttpException
import ai.ello.android.data.ChatDataSource
import ai.ello.android.data.HostStateSource
import ai.ello.android.data.InboxActionResult
import ai.ello.android.data.InboxActionSource
import ai.ello.android.data.OutgoingChatImage
import ai.ello.android.data.SessionStreamUpdate
import ai.ello.android.ui.common.ElloUiFormatters
import ai.ello.android.ui.common.ElloUiFormatters.toViewOrNull
import androidx.lifecycle.SavedStateHandle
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
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.stateIn
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import kotlinx.serialization.json.JsonObject
import java.util.UUID
import javax.inject.Inject

/** Rendered chat item representing a clean user message, folded assistant turn, or `Needs you` anchor. */
data class ChatMessageUi(
    val id: String,
    val seq: Long = 0L,
    val isUser: Boolean,
    val markdownText: String,
    val thinkingText: String = "",
    val processSummary: String = "",
    val toolTraces: List<ParsedToolCallStep> = emptyList(),
    val images: List<ParsedImageAttachment> = emptyList(),
    val isNeedsYouAnchor: Boolean = false,
    val isStreaming: Boolean = false,
)

/** Live streaming tool call step accumulated from `tool.started` / `tool.delta` / `tool.finished`. */
data class ToolTraceItem(
    val callId: String,
    val toolName: String,
    val summary: String,
    val argumentsJson: String = "",
    val output: String = "",
    val finished: Boolean = false,
    val isError: Boolean = false,
)

/** Single-line borderless approval resolution receipt rendered inside the chat stream. */
data class ChatApprovalReceipt(
    val id: String,
    val text: String,
    val isPositive: Boolean = true,
)

/** Outgoing user message that failed to send and exposes a one-tap retry action. */
data class FailedOutgoingMessage(
    val id: String,
    val text: String,
    val images: List<OutgoingChatImage> = emptyList(),
)

/** Staged image thumbnail waiting in `FloatingPillComposer` before send. */
class StagedComposerImage(
    val id: String,
    val filename: String,
    val mimeType: String,
    val rawBytes: ByteArray,
)

/** Grouped session switcher state for `07-session-switcher-sheet`. */
data class SessionSwitcherUiState(
    val homeSessions: List<SessionSwitcherEntry> = emptyList(),
    val delegatedSessions: List<SessionSwitcherEntry> = emptyList(),
    val recentSessions: List<SessionSwitcherEntry> = emptyList(),
)

data class ChatSessionUiState(
    val botId: String = "",
    val botName: String = "",
    val sessionId: String? = null,
    val currentSessionLabel: String = "主会话",
    val isRunning: Boolean = false,
    val isOffline: Boolean = false,
    val calmConnectionState: CalmConnectionState = CalmConnectionState.Connecting,
    val isLoading: Boolean = true,
    val hasBotNeedsYouTasks: Boolean = false,
    val messages: List<ChatMessageUi> = emptyList(),
    val anchorSeq: Long? = null,
    val sessionReceipts: List<ChatApprovalReceipt> = emptyList(),
    val failedMessages: List<FailedOutgoingMessage> = emptyList(),
    val streamingThinking: String = "",
    val streamingTools: List<ToolTraceItem> = emptyList(),
    val streamingText: String = "",
    val composerText: String = "",
    val stagedImages: List<StagedComposerImage> = emptyList(),
    val activeFloatingApproval: InboxItemView? = null,
    val deferredApproval: InboxItemView? = null,
    val floatingApprovalSubmitting: Boolean = false,
    val floatingApprovalNeedsRefresh: Boolean = false,
    val sessionSwitcher: SessionSwitcherUiState = SessionSwitcherUiState(),
    val errorBanner: String? = null,
)

/**
 * Manages a single Bot chat session (`05-chat-stream`, `06-chat-floating-approval`, and
 * `07-session-switcher-sheet`): loads cached & remote records via [SessionRecordParser]
 * (preserving folded `function_call` / `function_call_output` steps for Paseo `ToolCallDetailSheet`),
 * supports `around_seq` deep-link anchoring (`查看原话 ↗`), streams live `/v1/sessions/{sid}/stream`
 * SSE events, drives in-chat `24.dp` floating approval cards with `稍后` draft preservation and
 * three-way `409` handling, and powers monochrome session & delegation switching.
 */
@HiltViewModel
class ChatSessionViewModel @Inject constructor(
    private val hostState: HostStateSource,
    private val chatData: ChatDataSource,
    private val inboxActions: InboxActionSource,
    private val savedStateHandle: SavedStateHandle,
) : ViewModel() {

    private val _uiState = MutableStateFlow(
        ChatSessionUiState(
            composerText = savedStateHandle.get<String>(KEY_COMPOSER_TEXT).orEmpty(),
        ),
    )
    val uiState: StateFlow<ChatSessionUiState> = _uiState.asStateFlow()

    val availableBots: StateFlow<List<BotEntity>> = hostState.bots.stateIn(
        scope = viewModelScope,
        started = SharingStarted.WhileSubscribed(5_000),
        initialValue = emptyList(),
    )

    private var streamJob: Job? = null
    private var recordsJob: Job? = null
    private var switcherJob: Job? = null
    private var approvalJob: Job? = null
    private var boundKey: String? = null
    private val cursorTracker = SessionCursorTracker()
    private var latestRenderedRecordSeq: Long = 0L
    private var pendingClearStreamingAtSeq: Long? = null

    init {
        viewModelScope.launch {
            hostState.calmConnectionState.collect { calm ->
                _uiState.update {
                    it.copy(
                        calmConnectionState = calm,
                        isOffline = calm is CalmConnectionState.OfflineCached ||
                            calm is CalmConnectionState.Unauthorized401,
                    )
                }
            }
        }
        viewModelScope.launch {
            hostState.workItems.collect { items ->
                _uiState.update { state ->
                    if (state.botId.isBlank()) {
                        state
                    } else {
                        val hasPending = items.any {
                            it.ownerBotId == state.botId &&
                                (it.status == "needs_you" || it.pendingInboxCount > 0)
                        }
                        state.copy(hasBotNeedsYouTasks = hasPending)
                    }
                }
            }
        }
    }

    fun bind(
        botId: String,
        botName: String,
        initialSessionId: String? = null,
        aroundSeq: Long? = null,
        initialDraft: String? = null,
    ) {
        val cleanSessionArg = initialSessionId?.trim()?.takeIf { it.isNotEmpty() }
        val key = "$botId|${cleanSessionArg.orEmpty()}|${aroundSeq ?: 0L}"
        if (boundKey == key && _uiState.value.sessionId != null) {
            if (!initialDraft.isNullOrBlank()) {
                appendVoiceTranscript(initialDraft)
            }
            return
        }
        boundKey = key
        cursorTracker.reset()
        latestRenderedRecordSeq = 0L
        pendingClearStreamingAtSeq = null

        val pureName = botName.removePrefix("@")
        val savedBotId = savedStateHandle.get<String>(KEY_BOT_ID)
        val restoredSessionId = if (cleanSessionArg == null && savedBotId == botId) {
            savedStateHandle.get<String>(KEY_ACTIVE_SESSION_ID)?.takeIf { it.isNotBlank() }
        } else {
            null
        }
        val restoredDraft = if (savedBotId == null || savedBotId == botId) {
            _uiState.value.composerText
        } else {
            ""
        }
        val draftAlreadyApplied = savedStateHandle.get<Boolean>(KEY_INITIAL_DRAFT_APPLIED) == true
        val effectiveDraft = if (!initialDraft.isNullOrBlank() && !draftAlreadyApplied) {
            savedStateHandle[KEY_INITIAL_DRAFT_APPLIED] = true
            if (restoredDraft.isBlank()) initialDraft.trim() else "${restoredDraft.trimEnd()} ${initialDraft.trim()}"
        } else {
            restoredDraft
        }
        savedStateHandle[KEY_BOT_ID] = botId
        savedStateHandle[KEY_COMPOSER_TEXT] = effectiveDraft

        _uiState.update { state ->
            state.copy(
                botId = botId,
                botName = pureName,
                isLoading = true,
                anchorSeq = aroundSeq?.takeIf { it > 0L },
                composerText = effectiveDraft,
                errorBanner = null,
            )
        }

        val host = hostState.activeHost.value ?: run {
            _uiState.update { it.copy(isLoading = false, errorBanner = "未连接主机") }
            return
        }

        viewModelScope.launch {
            runCatching {
                val targetSessionId: String
                val initialRunning: Boolean
                val requestedSessionId = cleanSessionArg ?: restoredSessionId
                if (requestedSessionId != null) {
                    targetSessionId = requestedSessionId
                    val refreshed = runCatching { chatData.refreshBotSessions(host, botId) }
                        .onFailure { if (it is CancellationException) throw it }
                        .getOrDefault(emptyList())
                    val matched = refreshed.firstOrNull { it.id == targetSessionId }
                    initialRunning = RunStatus.isActiveWireStatus(matched?.activeRunStatus)
                } else {
                    val resolved = chatData.resolveOrCreateBotSession(host, botId)
                    targetSessionId = resolved.id
                    initialRunning = RunStatus.isActiveWireStatus(resolved.activeRunStatus)
                }

                activateSession(
                    host = host,
                    botId = botId,
                    sessionId = targetSessionId,
                    initialRunning = initialRunning,
                    aroundSeq = aroundSeq?.takeIf { it > 0L },
                )
            }.onFailure { err ->
                if (err is CancellationException) throw err
                if (err is ApiHttpException && err.isUnauthorized) {
                    hostState.handleUnauthorized401(host.id)
                }
                _uiState.update {
                    it.copy(
                        isLoading = false,
                        errorBanner = (err as? ApiHttpException)?.userMessage ?: "无法加载对话",
                    )
                }
            }
        }
    }

    fun switchSession(targetSessionId: String) {
        val host = hostState.activeHost.value ?: return
        val botId = _uiState.value.botId
        if (botId.isBlank() || targetSessionId == _uiState.value.sessionId) return

        cursorTracker.reset()
        latestRenderedRecordSeq = 0L
        pendingClearStreamingAtSeq = null
        _uiState.update {
            it.copy(
                isLoading = true,
                anchorSeq = null,
                streamingText = "",
                streamingThinking = "",
                streamingTools = emptyList(),
                errorBanner = null,
            )
        }

        viewModelScope.launch {
            runCatching {
                activateSession(
                    host = host,
                    botId = botId,
                    sessionId = targetSessionId,
                    initialRunning = false,
                    aroundSeq = null,
                )
            }.onFailure { err ->
                if (err is CancellationException) throw err
                if (err is ApiHttpException && err.isUnauthorized) {
                    hostState.handleUnauthorized401(host.id)
                }
                _uiState.update {
                    it.copy(
                        isLoading = false,
                        errorBanner = (err as? ApiHttpException)?.userMessage ?: "无法切换会话",
                    )
                }
            }
        }
    }

    fun createNewSession() {
        val host = hostState.activeHost.value ?: return
        val botId = _uiState.value.botId
        if (botId.isBlank() || _uiState.value.isOffline) return

        viewModelScope.launch {
            runCatching {
                val created = chatData.createNewChatSession(host, botId)
                activateSession(
                    host = host,
                    botId = botId,
                    sessionId = created.id,
                    initialRunning = false,
                    aroundSeq = null,
                )
            }.onFailure { err ->
                if (err is CancellationException) throw err
                if (err is ApiHttpException && err.isUnauthorized) {
                    hostState.handleUnauthorized401(host.id)
                }
                _uiState.update {
                    it.copy(errorBanner = (err as? ApiHttpException)?.userMessage ?: "新建会话失败")
                }
            }
        }
    }

    fun refreshSessionSwitcher() {
        val host = hostState.activeHost.value ?: return
        val botId = _uiState.value.botId
        val sessionId = _uiState.value.sessionId ?: return
        if (botId.isBlank()) return
        viewModelScope.launch {
            runCatching { chatData.refreshBotSessions(host, botId) }
                .onFailure { if (it is CancellationException) throw it }
            runCatching { chatData.refreshDelegations(host, sessionId) }
                .onFailure { if (it is CancellationException) throw it }
        }
    }

    fun updateComposerText(text: String) {
        savedStateHandle[KEY_COMPOSER_TEXT] = text
        _uiState.update { it.copy(composerText = text) }
    }

    fun addStagedImage(filename: String, mimeType: String, rawBytes: ByteArray) {
        if (rawBytes.isEmpty()) return
        val staged = StagedComposerImage(
            id = UUID.randomUUID().toString(),
            filename = filename.ifBlank { "image.jpg" },
            mimeType = mimeType.ifBlank { "image/jpeg" },
            rawBytes = rawBytes,
        )
        _uiState.update { state ->
            state.copy(stagedImages = (state.stagedImages + staged).takeLast(4))
        }
    }

    fun removeStagedImage(imageId: String) {
        _uiState.update { state ->
            state.copy(stagedImages = state.stagedImages.filterNot { it.id == imageId })
        }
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
            savedStateHandle[KEY_COMPOSER_TEXT] = updated
            state.copy(composerText = updated)
        }
    }

    fun appendVoiceTranscript(transcript: String) {
        val cleaned = transcript.trim()
        if (cleaned.isEmpty()) return
        _uiState.update { state ->
            val prefix = if (state.composerText.isBlank()) "" else "${state.composerText.trimEnd()} "
            val updated = prefix + cleaned
            savedStateHandle[KEY_COMPOSER_TEXT] = updated
            state.copy(composerText = updated)
        }
    }

    fun reportVoiceUnavailable() {
        _uiState.update { it.copy(errorBanner = "当前设备未提供系统语音识别服务，请使用键盘听写或文字输入") }
    }

    fun clearErrorBanner() {
        _uiState.update { it.copy(errorBanner = null) }
    }

    fun sendMessage() {
        val host = hostState.activeHost.value ?: return
        val sessionId = _uiState.value.sessionId ?: return
        val text = _uiState.value.composerText.trim()
        val staged = _uiState.value.stagedImages
        if ((text.isEmpty() && staged.isEmpty()) || _uiState.value.isOffline) return

        val outgoingImages = staged.map {
            OutgoingChatImage(
                filename = it.filename,
                rawBytes = it.rawBytes,
                mimeTypeHint = it.mimeType,
            )
        }

        savedStateHandle[KEY_COMPOSER_TEXT] = ""
        _uiState.update {
            it.copy(
                composerText = "",
                stagedImages = emptyList(),
                isRunning = true,
                errorBanner = null,
            )
        }

        submitMessageInternal(host, sessionId, text, outgoingImages)
    }

    fun retryFailedMessage(failedId: String) {
        val host = hostState.activeHost.value ?: return
        val sessionId = _uiState.value.sessionId ?: return
        val failed = _uiState.value.failedMessages.firstOrNull { it.id == failedId } ?: return
        if (_uiState.value.isOffline) return

        _uiState.update { state ->
            state.copy(
                failedMessages = state.failedMessages.filterNot { it.id == failedId },
                isRunning = true,
                errorBanner = null,
            )
        }
        submitMessageInternal(host, sessionId, failed.text, failed.images)
    }

    fun stopGeneration() {
        val host = hostState.activeHost.value ?: return
        val sessionId = _uiState.value.sessionId ?: return
        viewModelScope.launch {
            runCatching { chatData.stopGeneration(host, sessionId) }.onFailure { err ->
                if (err is CancellationException) throw err
                if (err is ApiHttpException && err.isUnauthorized) {
                    hostState.handleUnauthorized401(host.id)
                }
            }
            _uiState.update { it.copy(isRunning = false) }
        }
    }

    /** Collapses the in-chat floating approval card via `稍后`, restoring composer & preserving draft. */
    fun deferFloatingApproval() {
        val active = _uiState.value.activeFloatingApproval ?: return
        inboxActions.deferChatApproval(active.id)
    }

    /** Re-expands a deferred in-chat floating approval card from the bottom reminder bar. */
    fun reopenDeferredApproval() {
        val deferred = _uiState.value.deferredApproval ?: return
        inboxActions.reopenDeferredChatApproval(deferred.id)
    }

    /** Refreshes the in-chat approval card in place after a `409 ParameterChangedNeedsRefresh`. */
    fun refreshFloatingApproval() {
        val host = hostState.activeHost.value ?: return
        val item = _uiState.value.activeFloatingApproval ?: return
        viewModelScope.launch {
            _uiState.update { it.copy(floatingApprovalSubmitting = true, errorBanner = null) }
            inboxActions.refreshSingleItem(host, item.id)
                .onSuccess { refreshed ->
                    if (refreshed == null) {
                        val receiptId = "rcpt_${item.id}"
                        _uiState.update { state ->
                            val updatedReceipts = if (state.sessionReceipts.any { it.id == receiptId }) {
                                state.sessionReceipts
                            } else {
                                state.sessionReceipts + ChatApprovalReceipt(
                                    id = receiptId,
                                    text = "已在其他设备处理",
                                    isPositive = true,
                                )
                            }
                            state.copy(
                                floatingApprovalSubmitting = false,
                                floatingApprovalNeedsRefresh = false,
                                sessionReceipts = updatedReceipts,
                            )
                        }
                        hostState.refreshAll()
                    } else {
                        _uiState.update {
                            it.copy(
                                floatingApprovalSubmitting = false,
                                floatingApprovalNeedsRefresh = false,
                            )
                        }
                    }
                }
                .onFailure { err ->
                    if (err is CancellationException) throw err
                    if (err is ApiHttpException && err.isUnauthorized) {
                        hostState.handleUnauthorized401(host.id)
                    }
                    _uiState.update {
                        it.copy(
                            floatingApprovalSubmitting = false,
                            errorBanner = (err as? ApiHttpException)?.userMessage
                                ?: "无法刷新最新内容，请检查网络连接后重试",
                        )
                    }
                }
        }
    }

    /** Resolves the active in-chat floating approval (`允许一次` / `本会话允许同类命令` / `拒绝`). */
    fun resolveFloatingApproval(allow: Boolean, rememberScope: String = "once") {
        val host = hostState.activeHost.value ?: return
        val item = _uiState.value.activeFloatingApproval ?: return
        if (_uiState.value.floatingApprovalSubmitting || _uiState.value.isOffline || !item.isActionable) return

        val request: InboxResolveRequest = when (item.kind) {
            InboxKind.CMD -> InboxResolveRequest.Cmd(
                decision = if (allow) "allow" else "deny",
                rememberScope = rememberScope,
                decidedVia = InboxDecidedVia.APP,
                expectedRevision = item.revision,
                expectedArgsHash = item.argsHash,
            )
            InboxKind.BROWSER_WRITE -> InboxResolveRequest.BrowserWrite(
                decision = if (allow) "allow" else "deny",
                decidedVia = InboxDecidedVia.APP,
                expectedRevision = item.revision,
                expectedArgsHash = item.argsHash,
            )
            InboxKind.COMPUTER_FOREGROUND -> InboxResolveRequest.ComputerForeground(
                decision = if (allow) "allow" else "deny",
                decidedVia = InboxDecidedVia.APP,
                expectedRevision = item.revision,
                expectedArgsHash = item.argsHash,
            )
            InboxKind.BROWSER_HANDOFF -> InboxResolveRequest.BrowserHandoff(
                action = if (allow) "completed" else "cancel",
                decidedVia = InboxDecidedVia.APP,
                expectedRevision = item.revision,
                expectedArgsHash = item.argsHash,
            )
            else -> return
        }

        _uiState.update { it.copy(floatingApprovalSubmitting = true, errorBanner = null) }
        viewModelScope.launch {
            when (val result = inboxActions.resolve(host, item.id, request)) {
                is InboxActionResult.Resolved -> {
                    val receiptText = if (allow) {
                        val scopeLabel = if (item.kind == InboxKind.CMD && rememberScope == "session") {
                            "已本会话放行"
                        } else {
                            "已放行"
                        }
                        "$scopeLabel · ${item.title}"
                    } else {
                        "已拒绝 · ${item.title}"
                    }
                    _uiState.update { state ->
                        state.copy(
                            floatingApprovalSubmitting = false,
                            sessionReceipts = state.sessionReceipts + ChatApprovalReceipt(
                                id = "rcpt_${item.id}",
                                text = receiptText,
                                isPositive = allow,
                            ),
                        )
                    }
                    hostState.refreshAll()
                }

                InboxActionResult.AlreadyResolvedElsewhere -> {
                    // Silent fold into a quiet single-line receipt — zero error dialog
                    _uiState.update { state ->
                        state.copy(
                            floatingApprovalSubmitting = false,
                            sessionReceipts = state.sessionReceipts + ChatApprovalReceipt(
                                id = "rcpt_${item.id}",
                                text = "已在其他设备处理",
                                isPositive = true,
                            ),
                        )
                    }
                    hostState.refreshAll()
                }

                is InboxActionResult.ParameterChangedNeedsRefresh -> {
                    // Keep floating card open in place; `needsRefreshCardIds` updates to show "刷新最新内容"
                    _uiState.update {
                        it.copy(
                            floatingApprovalSubmitting = false,
                            floatingApprovalNeedsRefresh = true,
                        )
                    }
                }

                InboxActionResult.Unauthorized -> {
                    _uiState.update { it.copy(floatingApprovalSubmitting = false) }
                }

                is InboxActionResult.IdempotencyConflictRetryable -> {
                    _uiState.update {
                        it.copy(
                            floatingApprovalSubmitting = false,
                            errorBanner = result.userMessage,
                        )
                    }
                }

                is InboxActionResult.Failed -> {
                    _uiState.update {
                        it.copy(
                            floatingApprovalSubmitting = false,
                            errorBanner = result.message,
                        )
                    }
                }
            }
        }
    }

    private fun submitMessageInternal(
        host: HostProfile,
        sessionId: String,
        text: String,
        images: List<OutgoingChatImage>,
    ) {
        viewModelScope.launch {
            val botsMap = availableBots.value.associate { it.name.removePrefix("@") to it.id }
            runCatching {
                chatData.sendMessage(host, sessionId, text, botsMap, images)
                val syncResult = chatData.syncRecords(host, sessionId, afterSeq = cursorTracker.lastRecordSeq)
                cursorTracker.onRecordsSynced(syncResult.latestRecordSeq)
            }.onFailure { err ->
                if (err is CancellationException) throw err
                if (err is ApiHttpException && err.isUnauthorized) {
                    hostState.handleUnauthorized401(host.id)
                }
                _uiState.update { state ->
                    state.copy(
                        isRunning = false,
                        failedMessages = state.failedMessages + FailedOutgoingMessage(
                            id = UUID.randomUUID().toString(),
                            text = text.ifBlank { "[图片附件]" },
                            images = images,
                        ),
                        errorBanner = (err as? ApiHttpException)?.userMessage ?: "发送失败，点消息旁重试图标可重发",
                    )
                }
            }
        }
    }

    private suspend fun activateSession(
        host: HostProfile,
        botId: String,
        sessionId: String,
        initialRunning: Boolean,
        aroundSeq: Long?,
    ) {
        savedStateHandle[KEY_BOT_ID] = botId
        savedStateHandle[KEY_ACTIVE_SESSION_ID] = sessionId
        _uiState.update {
            it.copy(
                sessionId = sessionId,
                isRunning = initialRunning,
            )
        }
        observeCachedRecords(host.id, sessionId)
        observeSessionSwitcher(host.id, botId, sessionId)
        observeSessionApprovals(botId, sessionId)

        val syncResult = if (aroundSeq != null && aroundSeq > 0L) {
            chatData.syncRecords(host, sessionId, aroundSeq = aroundSeq)
        } else {
            chatData.syncRecords(host, sessionId)
        }
        cursorTracker.onRecordsSynced(syncResult.latestRecordSeq)
        runCatching { chatData.refreshDelegations(host, sessionId) }
            .onFailure { if (it is CancellationException) throw it }
        _uiState.update { it.copy(isLoading = false) }
        startSessionStream(host, sessionId)
    }

    private fun observeSessionApprovals(botId: String, sessionId: String) {
        approvalJob?.cancel()
        approvalJob = viewModelScope.launch {
            combine(
                hostState.pendingInbox,
                inboxActions.deferredChatCardIds,
                inboxActions.needsRefreshCardIds,
            ) { rawItems, deferredIds, refreshIds ->
                Triple(rawItems, deferredIds, refreshIds)
            }.collect { (rawItems, deferredIds, refreshIds) ->
                val matching = selectSessionFloatingApprovals(rawItems, botId, sessionId)
                val primary = matching.firstOrNull { it.id !in deferredIds }
                val deferred = if (primary == null) matching.firstOrNull { it.id in deferredIds } else null
                _uiState.update { state ->
                    state.copy(
                        activeFloatingApproval = primary,
                        deferredApproval = deferred,
                        floatingApprovalNeedsRefresh = primary != null && primary.id in refreshIds,
                    )
                }
            }
        }
    }

    private fun observeSessionSwitcher(hostProfileId: String, botId: String, currentSessionId: String) {
        switcherJob?.cancel()
        switcherJob = viewModelScope.launch {
            combine(
                chatData.observeSessionsForBot(hostProfileId, botId),
                chatData.observeDelegations(hostProfileId, currentSessionId),
            ) { sessions, delegations ->
                buildSessionSwitcherState(sessions, delegations, currentSessionId)
            }.collect { (switcherState, currentTitle) ->
                _uiState.update {
                    it.copy(
                        sessionSwitcher = switcherState,
                        currentSessionLabel = currentTitle,
                    )
                }
            }
        }
    }

    private fun observeCachedRecords(hostProfileId: String, sessionId: String) {
        recordsJob?.cancel()
        recordsJob = viewModelScope.launch {
            chatData.observeCachedRecords(hostProfileId, sessionId).collect { entities ->
                val maxEntitySeq = entities.maxOfOrNull { it.seq } ?: 0L
                if (maxEntitySeq > latestRenderedRecordSeq) {
                    latestRenderedRecordSeq = maxEntitySeq
                }
                val rendered = mapRecordEntitiesToCleanTranscript(entities)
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
                    chatData.streamSession(host, sessionId, cursorTracker.lastSseEventSeq).collect { update ->
                        when (update) {
                            SessionStreamUpdate.Connected -> {
                                backoffMs = 1_000L
                            }
                            is SessionStreamUpdate.ResyncRequired -> {
                                cursorTracker.onSseResyncRequired(update.event?.latestSeq)
                                val prevRecordSeq = cursorTracker.lastRecordSeq
                                val syncResult = chatData.syncRecords(
                                    host = host,
                                    sessionId = sessionId,
                                    afterSeq = prevRecordSeq,
                                )
                                reconcileStreamingAfterRecordSync(
                                    prevRecordSeq,
                                    syncResult.latestRecordSeq,
                                    syncResult.fetchedCount,
                                )
                            }
                            is SessionStreamUpdate.Event -> {
                                handleSessionEvent(host, sessionId, update.event)
                            }
                            is SessionStreamUpdate.Disconnected -> {
                                if (update.httpStatusCode == 401) {
                                    hostState.handleUnauthorized401(host.id)
                                    stopLoop = true
                                }
                            }
                        }
                    }
                } catch (e: CancellationException) {
                    throw e
                } catch (e: ApiHttpException) {
                    if (e.isUnauthorized) {
                        hostState.handleUnauthorized401(host.id)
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
        cursorTracker.onSseEvent(event.seq)
        when (event.event) {
            SessionEventType.RUN_STATE -> {
                val parsed = SessionSseEventParser.parseRunState(event.payload)
                if (parsed.isActive) {
                    pendingClearStreamingAtSeq = null
                }
                _uiState.update { it.copy(isRunning = parsed.isActive) }
                if (parsed.isTerminal || !parsed.isActive) {
                    val prevRecordSeq = cursorTracker.lastRecordSeq
                    val syncResult = runCatching {
                        chatData.syncRecords(host, sessionId, afterSeq = prevRecordSeq)
                    }
                    val err = syncResult.exceptionOrNull()
                    if (err is CancellationException) throw err
                    if (err is ApiHttpException && err.isUnauthorized) {
                        hostState.handleUnauthorized401(host.id)
                        throw err
                    }
                    syncResult.getOrNull()?.let { res ->
                        reconcileStreamingAfterRecordSync(prevRecordSeq, res.latestRecordSeq, res.fetchedCount)
                    }
                }
            }
            SessionEventType.TEXT_DELTA -> {
                val delta = SessionSseEventParser.parseDeltaText(event.payload)
                if (delta.isNotEmpty()) {
                    _uiState.update { it.copy(isRunning = true, streamingText = it.streamingText + delta) }
                }
            }
            SessionEventType.THINKING_DELTA -> {
                val delta = SessionSseEventParser.parseDeltaText(event.payload)
                if (delta.isNotEmpty()) {
                    _uiState.update { it.copy(isRunning = true, streamingThinking = it.streamingThinking + delta) }
                }
            }
            SessionEventType.TOOL_STARTED -> {
                val parsed = SessionSseEventParser.parseToolStarted(event)
                if (SessionRecordParser.isWorkItemToolCallName(parsed.toolName)) return
                _uiState.update { state ->
                    val updated = state.streamingTools.filterNot { it.callId == parsed.callId } +
                        ToolTraceItem(
                            callId = parsed.callId,
                            toolName = parsed.toolName,
                            summary = parsed.summary,
                            argumentsJson = parsed.argumentsJson,
                        )
                    state.copy(isRunning = true, streamingTools = updated)
                }
            }
            SessionEventType.TOOL_DELTA -> {
                val parsed = SessionSseEventParser.parseToolDelta(event.payload) ?: return
                if (parsed.chunk.isNotEmpty()) {
                    _uiState.update { state ->
                        val updated = state.streamingTools.map { trace ->
                            if (trace.callId == parsed.callId) {
                                trace.copy(output = trace.output + parsed.chunk)
                            } else {
                                trace
                            }
                        }
                        state.copy(streamingTools = updated)
                    }
                }
            }
            SessionEventType.TOOL_FINISHED -> {
                val parsed = SessionSseEventParser.parseToolFinished(event.payload) ?: return
                _uiState.update { state ->
                    val updated = state.streamingTools.map { trace ->
                        if (trace.callId == parsed.callId) {
                            trace.copy(
                                finished = true,
                                isError = parsed.isError,
                                summary = parsed.summary ?: trace.summary,
                                output = parsed.outputText ?: trace.output,
                            )
                        } else {
                            trace
                        }
                    }
                    state.copy(streamingTools = updated)
                }
            }
            SessionEventType.APPROVAL_REQUESTED -> {
                runCatching { hostState.refreshInbox(host) }
                    .onFailure { if (it is CancellationException) throw it }
            }
            SessionEventType.APPROVAL_RESOLVED -> {
                val parsed = SessionSseEventParser.parseApprovalResolved(event)
                parsed.inboxItemId?.let { resolvedInboxId ->
                    hostState.onApprovalResolved(host.id, resolvedInboxId)
                }
                _uiState.update { state ->
                    val alreadyHas = state.sessionReceipts.any { it.id == parsed.receiptId }
                    if (alreadyHas) {
                        state
                    } else {
                        state.copy(
                            sessionReceipts = state.sessionReceipts + ChatApprovalReceipt(
                                id = parsed.receiptId,
                                text = parsed.receiptText,
                                isPositive = parsed.approved,
                            ),
                        )
                    }
                }
                runCatching { hostState.refreshInbox(host) }
                    .onFailure { if (it is CancellationException) throw it }
            }
            SessionEventType.ERROR -> {
                val message = SessionSseEventParser.parseErrorMessage(event.payload)
                _uiState.update { it.copy(isRunning = false, errorBanner = message) }
            }
            else -> Unit
        }
    }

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
        switcherJob?.cancel()
        approvalJob?.cancel()
        super.onCleared()
    }

    companion object {
        private const val KEY_BOT_ID = "chat_bot_id"
        private const val KEY_ACTIVE_SESSION_ID = "chat_active_session_id"
        private const val KEY_COMPOSER_TEXT = "chat_composer_text"
        private const val KEY_INITIAL_DRAFT_APPLIED = "chat_initial_draft_applied"

        /**
         * Selects pending in-chat floating approval candidates for `(botId, sessionId)`,
         * strictly prioritizing high-risk command / browser / GUI approvals bound to this session.
         */
        fun selectSessionFloatingApprovals(
            rawItems: List<InboxItemEntity>,
            botId: String,
            sessionId: String,
        ): List<InboxItemView> {
            return rawItems
                .mapNotNull { it.toViewOrNull() }
                .filter { view ->
                    view.isActionable &&
                        (view.kind.isHighRiskCommandOrGui || view.kind == InboxKind.BROWSER_HANDOFF) &&
                        (view.sessionId == sessionId || (view.sessionId == null && view.botId == botId))
                }
                .sortedWith(
                    compareByDescending<InboxItemView> { it.sessionId == sessionId }
                        .thenByDescending { it.kind == InboxKind.CMD },
                )
        }

        /**
         * Maps cached sessions and delegations into the monochrome 3-group model for
         * `SessionSwitcherBottomSheet` (`主会话` / `委派子会话` / `最近对话`), plus current bar label.
         */
        fun buildSessionSwitcherState(
            sessions: List<SessionEntity>,
            delegations: List<SessionDelegationEntity>,
            currentSessionId: String,
        ): Pair<SessionSwitcherUiState, String> {
            val homeEntries = sessions
                .filter { it.sessionKind == "home" }
                .map { s ->
                    SessionSwitcherEntry(
                        sessionId = s.id,
                        title = "主会话",
                        subtitle = s.lastMessagePreview.ifBlank { ElloUiFormatters.formatRelativeTime(s.updatedAt) },
                        kind = SessionSwitcherSectionKind.HOME,
                        isCurrent = s.id == currentSessionId,
                        isRunning = RunStatus.isActiveWireStatus(s.activeRunStatus),
                        needsYouCount = s.pendingInboxCount,
                    )
                }

            val delegationSessionIds = HashSet<String>()
            val delegationEntries = buildList {
                delegations.forEach { del ->
                    delegationSessionIds += del.sessionId
                    val origin = (del.originBotName ?: del.botName).removePrefix("@")
                    val timeLabel = ElloUiFormatters.formatRelativeTime(del.startedAt)
                    val subtitle = buildList {
                        if (origin.isNotBlank()) add("来自 $origin")
                        if (timeLabel.isNotBlank()) add(timeLabel)
                    }.joinToString(" · ")
                    add(
                        SessionSwitcherEntry(
                            sessionId = del.sessionId,
                            title = del.title.ifBlank { "委派子会话" },
                            subtitle = subtitle,
                            kind = SessionSwitcherSectionKind.DELEGATED,
                            isCurrent = del.sessionId == currentSessionId,
                            isRunning = RunStatus.isActiveWireStatus(del.status),
                            needsYouCount = if (del.status == "needs_you" || !del.pendingInboxItemId.isNullOrBlank()) 1 else 0,
                            trailingStatusText = if (del.status == "completed") "已完成" else null,
                        ),
                    )
                }
                sessions
                    .filter { it.sessionKind == "delegation" && it.id !in delegationSessionIds }
                    .forEach { s ->
                        val origin = (s.originBotName ?: s.botName).removePrefix("@")
                        val timeLabel = ElloUiFormatters.formatRelativeTime(s.updatedAt)
                        val subtitle = buildList {
                            if (origin.isNotBlank()) add("来自 $origin")
                            if (timeLabel.isNotBlank()) add(timeLabel)
                        }.joinToString(" · ")
                        add(
                            SessionSwitcherEntry(
                                sessionId = s.id,
                                title = s.title.ifBlank { "委派子会话" },
                                subtitle = subtitle,
                                kind = SessionSwitcherSectionKind.DELEGATED,
                                isCurrent = s.id == currentSessionId,
                                isRunning = RunStatus.isActiveWireStatus(s.activeRunStatus),
                                needsYouCount = s.pendingInboxCount,
                            ),
                        )
                    }
            }

            val recentEntries = sessions
                .filter { it.sessionKind != "home" && it.sessionKind != "delegation" && it.id !in delegationSessionIds }
                .map { s ->
                    SessionSwitcherEntry(
                        sessionId = s.id,
                        title = s.title.ifBlank { s.lastMessagePreview.ifBlank { "最近对话" } },
                        subtitle = ElloUiFormatters.formatRelativeTime(s.updatedAt),
                        kind = SessionSwitcherSectionKind.RECENT,
                        isCurrent = s.id == currentSessionId,
                        isRunning = RunStatus.isActiveWireStatus(s.activeRunStatus),
                        needsYouCount = s.pendingInboxCount,
                    )
                }

            val activeSession = sessions.firstOrNull { it.id == currentSessionId }
            val currentLabel = when {
                activeSession == null -> {
                    delegations.firstOrNull { it.sessionId == currentSessionId }?.title?.take(12) ?: "主会话"
                }
                activeSession.sessionKind == "home" -> "主会话"
                activeSession.title.isNotBlank() -> activeSession.title.take(12)
                else -> "边聊会话"
            }

            return SessionSwitcherUiState(
                homeSessions = homeEntries,
                delegatedSessions = delegationEntries,
                recentSessions = recentEntries,
            ) to currentLabel
        }

        /** Maps raw Room [SessionRecordEntity] rows into pure transcript UI items via [SessionRecordParser]. */
        fun mapRecordEntitiesToCleanTranscript(entities: List<SessionRecordEntity>): List<ChatMessageUi> {
            val rawInputs = entities.mapNotNull { entity ->
                val dataObj = runCatching {
                    ElloJson.decodeFromString(JsonObject.serializer(), entity.dataJson)
                }.getOrNull() ?: return@mapNotNull null
                SessionRecordParser.RawRecordInput(
                    nodeId = entity.nodeId,
                    seq = entity.seq,
                    kind = entity.kind,
                    role = entity.role,
                    runId = entity.runId,
                    sourceKind = entity.sourceKind,
                    data = dataObj,
                )
            }

            return SessionRecordParser.parseTranscript(rawInputs).map { parsed ->
                ChatMessageUi(
                    id = parsed.id.ifBlank { "seq_${parsed.seq}" },
                    seq = parsed.seq,
                    isUser = parsed.isUser,
                    markdownText = parsed.markdownText,
                    thinkingText = parsed.thinkingText,
                    processSummary = parsed.processSummary,
                    toolTraces = parsed.toolSteps,
                    images = parsed.images,
                    isNeedsYouAnchor = parsed.isNeedsYouAnchor,
                )
            }
        }
    }
}
