package ai.ello.android.ui.deck

import ai.ello.android.core.database.BotEntity
import ai.ello.android.core.database.InboxItemEntity
import ai.ello.android.core.model.CalmConnectionState
import ai.ello.android.core.model.ElloJson
import ai.ello.android.core.model.InboxBotOfferDetails
import ai.ello.android.core.model.InboxChoiceDetails
import ai.ello.android.core.model.InboxDecidedVia
import ai.ello.android.core.model.InboxItemView
import ai.ello.android.core.model.InboxKind
import ai.ello.android.core.model.InboxPayloadExtractor
import ai.ello.android.core.model.InboxResolveRequest
import ai.ello.android.core.model.InboxReviewDetails
import ai.ello.android.core.model.InboxReviewField
import ai.ello.android.core.model.InboxState
import ai.ello.android.data.HostStateSource
import ai.ello.android.data.InboxActionResult
import ai.ello.android.data.InboxActionSource
import ai.ello.android.data.WorkItemDataSource
import ai.ello.android.ui.common.ElloUiFormatters
import ai.ello.android.ui.common.ElloUiFormatters.toViewOrNull
import androidx.lifecycle.SavedStateHandle
import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import dagger.hilt.android.lifecycle.HiltViewModel
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharingStarted
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.stateIn
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import kotlinx.serialization.builtins.ListSerializer
import kotlinx.serialization.builtins.MapSerializer
import kotlinx.serialization.builtins.serializer
import java.util.Locale
import java.util.UUID
import javax.inject.Inject

/** Semantic presentation mapping for all 8 canonical [InboxState] values + [InboxState.UNKNOWN_READONLY]. */
data class InboxStatePresentation(
    val state: InboxState,
    val label: String,
    val countsInNeedsYouBadge: Boolean,
    val isActionableInDeck: Boolean,
    val isPositiveReceipt: Boolean,
)

/** Explicit connector authorization row displayed on `10-deck-bot-offer`. */
data class DeckConnectorGrant(
    val id: String,
    val displayName: String,
    val scopeDescription: String,
)

/** Uploaded image screenshot attached to a `09-deck-needs-you` choice draft. */
class StagedDeckAttachment(
    val filename: String,
    val uri: String,
    val previewBytes: ByteArray? = null,
)

/** Per-card draft state for `choice` (`09-deck-needs-you`), preserved across `409` retries and Process Death. */
data class ChoiceCardDraft(
    val selectedOptionIds: Set<String> = emptySet(),
    val noteText: String = "",
    val plainMode: Boolean = false,
    val attachments: List<StagedDeckAttachment> = emptyList(),
    val isUploadingAttachment: Boolean = false,
)

/** Per-card inline edit state for `memory_candidate`. */
data class MemoryEditDraft(
    val isEditing: Boolean = false,
    val editedBody: String = "",
)

/** Temporary green single-line receipt displayed for `~600ms` on `409 AlreadyResolvedElsewhere`. */
data class DeckSettledReceipt(
    val itemId: String,
    val text: String,
)

/** Complete view projection for a single Mobile Deck card across all 9 kinds + read-only fallback. */
data class DeckCardModel(
    val item: InboxItemView,
    val botName: String,
    val botAvatarRef: String?,
    val relativeTime: String,
    val reviewDetails: InboxReviewDetails,
    val botOfferFields: List<InboxReviewField> = emptyList(),
    val botOfferConnectors: List<DeckConnectorGrant> = emptyList(),
    val statePresentation: InboxStatePresentation,
    val canSubmit: Boolean,
    val isUnknownReadOnly: Boolean,
    val needsRefresh: Boolean,
)

/** Immutable UI state for `MobileDeckScreen` (screens `09-deck-needs-you`, `10-deck-bot-offer`, `11-deck-soul-diff` + all 9 kinds). */
data class MobileDeckUiState(
    val cards: List<DeckCardModel> = emptyList(),
    val currentCard: DeckCardModel? = null,
    val currentIndex: Int = 1,
    val totalCount: Int = 0,
    val calmConnectionState: CalmConnectionState = CalmConnectionState.Connecting,
    val isOffline: Boolean = false,
    val submittingCardId: String? = null,
    val choiceDrafts: Map<String, ChoiceCardDraft> = emptyMap(),
    val botOfferRejectReasons: Map<String, String> = emptyMap(),
    val memoryDrafts: Map<String, MemoryEditDraft> = emptyMap(),
    val inlineNoticeByCardId: Map<String, String> = emptyMap(),
    val positiveNoticeByCardId: Map<String, String> = emptyMap(),
    val settledReceipt: DeckSettledReceipt? = null,
) {
    val activeChoiceDraft: ChoiceCardDraft
        get() = currentCard?.let { choiceDrafts[it.item.id] } ?: ChoiceCardDraft()

    val activeBotOfferRejectReason: String
        get() = currentCard?.let { botOfferRejectReasons[it.item.id] }.orEmpty()

    val activeMemoryDraft: MemoryEditDraft
        get() = currentCard?.let { memoryDrafts[it.item.id] } ?: MemoryEditDraft()

    val activeInlineNotice: String?
        get() = currentCard?.let { inlineNoticeByCardId[it.item.id] }

    val activePositiveNotice: String?
        get() = currentCard?.let { positiveNoticeByCardId[it.item.id] }
}

/**
 * ViewModel driving the immersive single-card Mobile Deck across all 9 [InboxKind]s,
 * all 8 [InboxState]s + read-only `UNKNOWN` / `UNKNOWN_READONLY` safety fallback,
 * `PickVisualMedia` attachment upload for `choice`, plain non-interrupting supplemental notes,
 * queue skip-to-tail progression, and the exact RFC 9457 three-way `409` state machine.
 */
@HiltViewModel
class MobileDeckViewModel @Inject constructor(
    private val hostState: HostStateSource,
    private val inboxActions: InboxActionSource,
    private val workItemData: WorkItemDataSource,
    private val savedStateHandle: SavedStateHandle,
) : ViewModel() {

    private data class DeckLocalState(
        val submittingCardId: String? = null,
        val choiceDrafts: Map<String, ChoiceCardDraft> = emptyMap(),
        val botOfferRejectReasons: Map<String, String> = emptyMap(),
        val memoryDrafts: Map<String, MemoryEditDraft> = emptyMap(),
        val inlineNoticeByCardId: Map<String, String> = emptyMap(),
        val positiveNoticeByCardId: Map<String, String> = emptyMap(),
        val settledReceipt: DeckSettledReceipt? = null,
        val focusedItemId: String? = null,
        val idempotencyKeysByCardId: Map<String, String> = emptyMap(),
    )

    private val localState = MutableStateFlow(restoreLocalState(savedStateHandle))

    val uiState: StateFlow<MobileDeckUiState> = combine(
        hostState.pendingInbox,
        hostState.bots,
        hostState.calmConnectionState,
        inboxActions.skippedToTailIds,
        inboxActions.needsRefreshCardIds,
        localState,
    ) { values ->
        @Suppress("UNCHECKED_CAST")
        val rawInbox = values[0] as List<InboxItemEntity>
        @Suppress("UNCHECKED_CAST")
        val bots = values[1] as List<BotEntity>
        val calm = values[2] as CalmConnectionState
        @Suppress("UNCHECKED_CAST")
        val needsRefreshIds = values[4] as Set<String>
        val local = values[5] as DeckLocalState

        val botById = bots.associateBy { it.id }

        // Security invariant: ONLY genuine PENDING items enter the deck; UNKNOWN_READONLY or
        // terminal states MUST NEVER fall back to PENDING or open submission buttons.
        val parsedPending = rawInbox
            .mapNotNull { it.toViewOrNull() }
            .filter { it.state.isActionablePending }

        val ordered = inboxActions.applyDeckQueueOrdering(parsedPending)
        val cardModels = ordered.map { item ->
            val bot = botById[item.botId]
            val pureBotName = (bot?.name ?: item.botId).removePrefix("@")
            buildDeckCardModel(
                item = item,
                botName = pureBotName,
                botAvatarRef = bot?.avatarRef,
                relativeTime = ElloUiFormatters.formatRelativeTime(item.createdAt),
                needsRefresh = item.id in needsRefreshIds,
            )
        }

        val total = cardModels.size
        val current = local.focusedItemId
            ?.let { targetId -> cardModels.firstOrNull { it.item.id == targetId } }
            ?: cardModels.firstOrNull()
        val displayIndex = if (total == 0 || current == null) {
            0
        } else {
            val canonicalIdx = parsedPending.indexOfFirst { it.id == current.item.id }
            if (canonicalIdx >= 0) canonicalIdx + 1 else 1
        }
        val offline = calm is CalmConnectionState.OfflineCached || calm is CalmConnectionState.Unauthorized401

        MobileDeckUiState(
            cards = cardModels,
            currentCard = current,
            currentIndex = displayIndex,
            totalCount = total,
            calmConnectionState = calm,
            isOffline = offline,
            submittingCardId = local.submittingCardId,
            choiceDrafts = local.choiceDrafts,
            botOfferRejectReasons = local.botOfferRejectReasons,
            memoryDrafts = local.memoryDrafts,
            inlineNoticeByCardId = local.inlineNoticeByCardId,
            positiveNoticeByCardId = local.positiveNoticeByCardId,
            settledReceipt = local.settledReceipt,
        )
    }.stateIn(
        scope = viewModelScope,
        started = SharingStarted.WhileSubscribed(5_000),
        initialValue = MobileDeckUiState(),
    )

    fun retrySync() = hostState.retrySync()

    /** Focuses a specific pending inbox card (e.g. from notification deep link or Process Death restore). */
    fun focusItem(itemId: String?) {
        val clean = itemId?.trim()?.takeIf { it.isNotEmpty() } ?: return
        updateLocalState { it.copy(focusedItemId = clean) }
    }

    /** Moves the current card smoothly to the tail of the Mobile Deck queue (`跳过`) with stable index progression. */
    fun skipCurrentCard() {
        val snapshot = uiState.value
        val current = snapshot.currentCard ?: return
        if (snapshot.totalCount <= 1) return
        val currentPos = snapshot.cards.indexOfFirst { it.item.id == current.item.id }
        val nextCard = snapshot.cards.getOrNull(currentPos + 1)
            ?: snapshot.cards.firstOrNull { it.item.id != current.item.id }
        inboxActions.skipCardToTail(current.item.id)
        updateLocalState { state ->
            state.copy(
                focusedItemId = nextCard?.item?.id,
                inlineNoticeByCardId = state.inlineNoticeByCardId - current.item.id,
            )
        }
    }

    /** Refreshes the locked current card after a `409` parameter/base change so the user re-reviews it. */
    fun refreshCurrentCard() {
        val host = hostState.activeHost.value ?: return
        val current = uiState.value.currentCard ?: return
        val itemId = current.item.id
        if (localState.value.submittingCardId == itemId) return

        localState.update { it.copy(submittingCardId = itemId) }
        viewModelScope.launch {
            val result = inboxActions.refreshSingleItem(host, itemId)
            result.onSuccess { refreshed ->
                localState.update { state ->
                    state.copy(
                        submittingCardId = null,
                        inlineNoticeByCardId = state.inlineNoticeByCardId - itemId,
                        idempotencyKeysByCardId = state.idempotencyKeysByCardId - itemId,
                    )
                }
                if (refreshed == null) {
                    showAlreadyResolvedAndAdvance(itemId)
                } else {
                    hostState.refreshAll()
                }
            }.onFailure {
                localState.update { state ->
                    state.copy(
                        submittingCardId = null,
                        inlineNoticeByCardId = state.inlineNoticeByCardId + (itemId to "无法刷新最新内容，请检查网络连接后重试"),
                    )
                }
            }
        }
    }

    // ---- Choice (`09-deck-needs-you`) draft & attachment mutations ----

    fun toggleChoiceOption(cardId: String, optionId: String, multiSelect: Boolean) {
        updateLocalState { state ->
            val currentDraft = state.choiceDrafts[cardId] ?: ChoiceCardDraft()
            val updatedSelection = if (multiSelect) {
                if (optionId in currentDraft.selectedOptionIds) {
                    currentDraft.selectedOptionIds - optionId
                } else {
                    currentDraft.selectedOptionIds + optionId
                }
            } else {
                setOf(optionId)
            }
            state.copy(
                choiceDrafts = state.choiceDrafts + (cardId to currentDraft.copy(selectedOptionIds = updatedSelection)),
                inlineNoticeByCardId = state.inlineNoticeByCardId - cardId,
            )
        }
    }

    fun updateChoiceNote(cardId: String, text: String) {
        updateLocalState { state ->
            val currentDraft = state.choiceDrafts[cardId] ?: ChoiceCardDraft()
            state.copy(
                choiceDrafts = state.choiceDrafts + (cardId to currentDraft.copy(noteText = text)),
                inlineNoticeByCardId = state.inlineNoticeByCardId - cardId,
            )
        }
    }

    fun toggleChoicePlainMode(cardId: String) {
        updateLocalState { state ->
            val currentDraft = state.choiceDrafts[cardId] ?: ChoiceCardDraft()
            state.copy(
                choiceDrafts = state.choiceDrafts + (cardId to currentDraft.copy(plainMode = !currentDraft.plainMode)),
            )
        }
    }

    fun updateBotOfferRejectReason(cardId: String, reason: String) {
        updateLocalState { state ->
            val updated = if (reason.isEmpty()) {
                state.botOfferRejectReasons - cardId
            } else {
                state.botOfferRejectReasons + (cardId to reason)
            }
            state.copy(
                botOfferRejectReasons = updated,
                inlineNoticeByCardId = state.inlineNoticeByCardId - cardId,
            )
        }
    }

    fun attachChoiceImage(
        cardId: String,
        workItemId: String?,
        filename: String,
        contentType: String,
        rawBytes: ByteArray,
    ) {
        val host = hostState.activeHost.value ?: return
        if (rawBytes.isEmpty()) return
        if (workItemId.isNullOrBlank()) {
            localState.update { state ->
                state.copy(
                    inlineNoticeByCardId = state.inlineNoticeByCardId + (cardId to "当前拍板未关联工作项，暂不支持上传截图"),
                )
            }
            return
        }

        val safeName = sanitizeAttachmentFilename(filename)
        localState.update { state ->
            val currentDraft = state.choiceDrafts[cardId] ?: ChoiceCardDraft()
            state.copy(
                choiceDrafts = state.choiceDrafts + (cardId to currentDraft.copy(isUploadingAttachment = true)),
                inlineNoticeByCardId = state.inlineNoticeByCardId - cardId,
            )
        }

        viewModelScope.launch {
            val result = workItemData.uploadAttachment(
                host = host,
                itemId = workItemId,
                filename = safeName,
                contentType = contentType.ifBlank { "image/jpeg" },
                rawBytes = rawBytes,
            )
            result.onSuccess { uploaded ->
                localState.update { state ->
                    val currentDraft = state.choiceDrafts[cardId] ?: ChoiceCardDraft()
                    val staged = StagedDeckAttachment(
                        filename = uploaded.filename,
                        uri = uploaded.uri,
                        previewBytes = rawBytes,
                    )
                    val deduped = currentDraft.attachments.filterNot { it.filename == uploaded.filename } + staged
                    state.copy(
                        choiceDrafts = state.choiceDrafts + (
                            cardId to currentDraft.copy(
                                attachments = deduped,
                                isUploadingAttachment = false,
                            )
                            ),
                    )
                }
            }.onFailure { err ->
                localState.update { state ->
                    val currentDraft = state.choiceDrafts[cardId] ?: ChoiceCardDraft()
                    state.copy(
                        choiceDrafts = state.choiceDrafts + (cardId to currentDraft.copy(isUploadingAttachment = false)),
                        inlineNoticeByCardId = state.inlineNoticeByCardId + (
                            cardId to (err.message ?: "截图上传失败，请稍后重试")
                            ),
                    )
                }
            }
        }
    }

    fun removeChoiceAttachment(cardId: String, filename: String) {
        localState.update { state ->
            val currentDraft = state.choiceDrafts[cardId] ?: return@update state
            state.copy(
                choiceDrafts = state.choiceDrafts + (
                    cardId to currentDraft.copy(
                        attachments = currentDraft.attachments.filterNot { it.filename == filename },
                    )
                    ),
            )
        }
    }

    fun submitChoice(item: InboxItemView) {
        val details = InboxPayloadExtractor.extractChoiceDetails(item)
        val draft = localState.value.choiceDrafts[item.id] ?: ChoiceCardDraft()
        if (
            !isChoiceSubmitEnabled(
                choice = details,
                draft = draft,
                isOffline = uiState.value.isOffline,
                isSubmitting = localState.value.submittingCardId == item.id,
                isActionable = item.isActionable,
            )
        ) {
            return
        }

        // Preserve canonical option order matching backend validation.
        val canonicalSelection = details.options
            .map { it.id }
            .filter { it in draft.selectedOptionIds }
        val attachmentRefs = draft.attachments.map { it.filename }.takeIf { it.isNotEmpty() }
        val cleanNote = draft.noteText.trim().takeIf { it.isNotEmpty() }

        submitResolve(
            item = item,
            request = InboxResolveRequest.Choice(
                decision = "selected",
                selectedOptionIds = canonicalSelection,
                attachments = attachmentRefs,
                decidedVia = InboxDecidedVia.APP,
                expectedRevision = item.revision,
                expectedArgsHash = item.argsHash,
                note = cleanNote,
            ),
        )
    }

    /** Sends a non-interrupting `plain = true` supplemental note on the bound WorkItem. */
    fun submitChoicePlainSupplementalNote(item: InboxItemView) {
        val host = hostState.activeHost.value ?: return
        val details = InboxPayloadExtractor.extractChoiceDetails(item)
        val workItemId = details.workItemId
        val draft = localState.value.choiceDrafts[item.id] ?: ChoiceCardDraft()
        val body = draft.noteText.trim()

        if (workItemId.isNullOrBlank()) {
            localState.update { state ->
                state.copy(
                    inlineNoticeByCardId = state.inlineNoticeByCardId + (item.id to "该拍板未关联工作项，请直接提交回答"),
                )
            }
            return
        }
        if (body.isEmpty() && draft.attachments.isEmpty()) {
            localState.update { state ->
                state.copy(
                    inlineNoticeByCardId = state.inlineNoticeByCardId + (item.id to "请先填写补充说明后再发送"),
                )
            }
            return
        }
        if (localState.value.submittingCardId == item.id) return

        localState.update { it.copy(submittingCardId = item.id, inlineNoticeByCardId = it.inlineNoticeByCardId - item.id) }
        viewModelScope.launch {
            val result = workItemData.addComment(
                host = host,
                itemId = workItemId,
                body = body.ifBlank { "[附图补充]" },
                plain = true,
                attachments = draft.attachments.map { it.filename }.takeIf { it.isNotEmpty() },
            )
            result.onSuccess {
                updateLocalState { state ->
                    val updatedDraft = (state.choiceDrafts[item.id] ?: ChoiceCardDraft()).copy(
                        noteText = "",
                        attachments = emptyList(),
                    )
                    state.copy(
                        submittingCardId = null,
                        choiceDrafts = state.choiceDrafts + (item.id to updatedDraft),
                        positiveNoticeByCardId = state.positiveNoticeByCardId + (item.id to "已补充说明，任务未被打断"),
                    )
                }
            }.onFailure { err ->
                localState.update { state ->
                    state.copy(
                        submittingCardId = null,
                        inlineNoticeByCardId = state.inlineNoticeByCardId + (
                            item.id to (err.message ?: "补充说明发送失败，请稍后重试")
                            ),
                    )
                }
            }
        }
    }

    // ---- Memory candidate inline edit controls ----

    fun startEditingMemory(cardId: String, initialProposedDiff: String) {
        updateLocalState { state ->
            val existing = state.memoryDrafts[cardId]
            val seed = existing?.editedBody?.takeIf { it.isNotBlank() } ?: initialProposedDiff
            state.copy(
                memoryDrafts = state.memoryDrafts + (cardId to MemoryEditDraft(isEditing = true, editedBody = seed)),
                inlineNoticeByCardId = state.inlineNoticeByCardId - cardId,
            )
        }
    }

    fun updateMemoryDraft(cardId: String, text: String) {
        updateLocalState { state ->
            val current = state.memoryDrafts[cardId] ?: MemoryEditDraft(isEditing = true)
            state.copy(
                memoryDrafts = state.memoryDrafts + (cardId to current.copy(editedBody = text)),
                inlineNoticeByCardId = state.inlineNoticeByCardId - cardId,
            )
        }
    }

    fun cancelEditingMemory(cardId: String) {
        updateLocalState { state ->
            val current = state.memoryDrafts[cardId] ?: return@updateLocalState state
            state.copy(memoryDrafts = state.memoryDrafts + (cardId to current.copy(isEditing = false)))
        }
    }

    // ---- Resolution entry points for the remaining 8 canonical InboxKinds ----

    fun resolveBotOffer(item: InboxItemView, approve: Boolean, note: String? = null) {
        val effectiveNote = if (!approve) {
            (note ?: localState.value.botOfferRejectReasons[item.id])?.trim()?.takeIf { it.isNotEmpty() }
        } else {
            note?.trim()?.takeIf { it.isNotEmpty() }
        }
        submitResolve(
            item = item,
            request = InboxResolveRequest.BotOffer(
                decision = if (approve) "allow" else "deny",
                action = if (approve) "approve" else "reject",
                decidedVia = InboxDecidedVia.APP,
                expectedRevision = item.revision,
                expectedArgsHash = item.argsHash,
                note = effectiveNote,
            ),
        )
    }

    fun resolveSoulEdit(item: InboxItemView, approve: Boolean, note: String? = null) {
        submitResolve(
            item = item,
            request = InboxResolveRequest.SoulEdit(
                decision = if (approve) "allow" else "deny",
                decidedVia = InboxDecidedVia.APP,
                expectedRevision = item.revision,
                expectedArgsHash = item.argsHash,
                note = note?.trim()?.takeIf { it.isNotEmpty() },
            ),
        )
    }

    fun resolveCmd(item: InboxItemView, allow: Boolean, rememberScope: String = "once") {
        submitResolve(
            item = item,
            request = InboxResolveRequest.Cmd(
                decision = if (allow) "allow" else "deny",
                rememberScope = rememberScope,
                decidedVia = InboxDecidedVia.APP,
                expectedRevision = item.revision,
                expectedArgsHash = item.argsHash,
            ),
        )
    }

    fun resolveBrowserHandoff(item: InboxItemView, completed: Boolean) {
        submitResolve(
            item = item,
            request = InboxResolveRequest.BrowserHandoff(
                action = if (completed) "completed" else "cancel",
                decidedVia = InboxDecidedVia.APP,
                expectedRevision = item.revision,
                expectedArgsHash = item.argsHash,
            ),
        )
    }

    fun resolveBrowserWrite(item: InboxItemView, allow: Boolean) {
        submitResolve(
            item = item,
            request = InboxResolveRequest.BrowserWrite(
                decision = if (allow) "allow" else "deny",
                decidedVia = InboxDecidedVia.APP,
                expectedRevision = item.revision,
                expectedArgsHash = item.argsHash,
            ),
        )
    }

    fun resolveComputerForeground(item: InboxItemView, allow: Boolean) {
        submitResolve(
            item = item,
            request = InboxResolveRequest.ComputerForeground(
                decision = if (allow) "allow" else "deny",
                decidedVia = InboxDecidedVia.APP,
                expectedRevision = item.revision,
                expectedArgsHash = item.argsHash,
            ),
        )
    }

    fun resolveMemoryCandidate(item: InboxItemView, action: String) {
        val draft = localState.value.memoryDrafts[item.id]
        val edited = if (action == "edit_accept") draft?.editedBody?.trim() else null
        if (action == "edit_accept" && edited.isNullOrBlank()) {
            localState.update { state ->
                state.copy(
                    inlineNoticeByCardId = state.inlineNoticeByCardId + (item.id to "请先填写记忆正文后再写入"),
                )
            }
            return
        }
        submitResolve(
            item = item,
            request = InboxResolveRequest.MemoryCandidate(
                action = action,
                editedBody = edited,
                decidedVia = InboxDecidedVia.APP,
                expectedRevision = item.revision,
                expectedArgsHash = item.argsHash,
            ),
        )
    }

    fun resolveFail(item: InboxItemView, retry: Boolean) {
        submitResolve(
            item = item,
            request = InboxResolveRequest.Fail(
                action = if (retry) "retry" else "ignore",
                decidedVia = InboxDecidedVia.APP,
                expectedRevision = item.revision,
                expectedArgsHash = item.argsHash,
            ),
        )
    }

    private fun submitResolve(item: InboxItemView, request: InboxResolveRequest) {
        val host = hostState.activeHost.value ?: return
        // Security invariant: UNKNOWN kind or non-PENDING / UNKNOWN_READONLY state NEVER submits.
        if (!item.isActionable || uiState.value.isOffline) return
        if (localState.value.submittingCardId == item.id) return

        val keyToUse = localState.value.idempotencyKeysByCardId[item.id] ?: UUID.randomUUID().toString()
        localState.update { state ->
            state.copy(
                submittingCardId = item.id,
                inlineNoticeByCardId = state.inlineNoticeByCardId - item.id,
                positiveNoticeByCardId = state.positiveNoticeByCardId - item.id,
                idempotencyKeysByCardId = state.idempotencyKeysByCardId + (item.id to keyToUse),
            )
        }

        viewModelScope.launch {
            when (val result = inboxActions.resolve(host, item.id, request, idempotencyKey = keyToUse)) {
                is InboxActionResult.Resolved -> {
                    updateLocalState { state ->
                        state.copy(
                            submittingCardId = null,
                            choiceDrafts = state.choiceDrafts - item.id,
                            botOfferRejectReasons = state.botOfferRejectReasons - item.id,
                            memoryDrafts = state.memoryDrafts - item.id,
                            inlineNoticeByCardId = state.inlineNoticeByCardId - item.id,
                            positiveNoticeByCardId = state.positiveNoticeByCardId - item.id,
                            idempotencyKeysByCardId = state.idempotencyKeysByCardId - item.id,
                            focusedItemId = if (state.focusedItemId == item.id) null else state.focusedItemId,
                        )
                    }
                    hostState.refreshAll()
                }

                InboxActionResult.AlreadyResolvedElsewhere -> {
                    // 409 State B: zero red error; fold quietly into green receipt for ~600ms then advance.
                    showAlreadyResolvedAndAdvance(item.id)
                }

                is InboxActionResult.ParameterChangedNeedsRefresh -> {
                    // 409 State A: never delete card; lock position and switch CTA to "刷新最新内容".
                    localState.update { state ->
                        state.copy(
                            submittingCardId = null,
                            inlineNoticeByCardId = state.inlineNoticeByCardId + (item.id to result.userMessage),
                            idempotencyKeysByCardId = state.idempotencyKeysByCardId - item.id,
                        )
                    }
                }

                is InboxActionResult.IdempotencyConflictRetryable -> {
                    // 409 State C: regenerate a brand-new idempotency key and preserve ALL drafts for retry.
                    val freshKey = UUID.randomUUID().toString()
                    localState.update { state ->
                        state.copy(
                            submittingCardId = null,
                            inlineNoticeByCardId = state.inlineNoticeByCardId + (item.id to result.userMessage),
                            idempotencyKeysByCardId = state.idempotencyKeysByCardId + (item.id to freshKey),
                        )
                    }
                }

                InboxActionResult.Unauthorized -> {
                    localState.update { it.copy(submittingCardId = null) }
                }

                is InboxActionResult.Failed -> {
                    localState.update { state ->
                        state.copy(
                            submittingCardId = null,
                            inlineNoticeByCardId = state.inlineNoticeByCardId + (item.id to result.message),
                        )
                    }
                }
            }
        }
    }

    private fun showAlreadyResolvedAndAdvance(itemId: String) {
        updateLocalState { state ->
            state.copy(
                submittingCardId = null,
                inlineNoticeByCardId = state.inlineNoticeByCardId - itemId,
                choiceDrafts = state.choiceDrafts - itemId,
                botOfferRejectReasons = state.botOfferRejectReasons - itemId,
                memoryDrafts = state.memoryDrafts - itemId,
                idempotencyKeysByCardId = state.idempotencyKeysByCardId - itemId,
                focusedItemId = if (state.focusedItemId == itemId) null else state.focusedItemId,
                settledReceipt = DeckSettledReceipt(
                    itemId = itemId,
                    text = "已在其他设备处理",
                ),
            )
        }
        viewModelScope.launch {
            delay(ALREADY_RESOLVED_SETTLE_MS)
            localState.update { state ->
                if (state.settledReceipt?.itemId == itemId) {
                    state.copy(settledReceipt = null)
                } else {
                    state
                }
            }
            hostState.refreshAll()
        }
    }

    private fun updateLocalState(transform: (DeckLocalState) -> DeckLocalState) {
        var nextSnapshot: DeckLocalState? = null
        localState.update { current ->
            val updated = transform(current)
            nextSnapshot = updated
            updated
        }
        nextSnapshot?.let(::persistToSavedState)
    }

    private fun persistToSavedState(state: DeckLocalState) {
        savedStateHandle[KEY_FOCUSED_ITEM_ID] = state.focusedItemId
        val selections = state.choiceDrafts
            .mapValues { it.value.selectedOptionIds.toList() }
            .filterValues { it.isNotEmpty() }
        val notes = state.choiceDrafts
            .mapValues { it.value.noteText }
            .filterValues { it.isNotEmpty() }
        val plainModes = state.choiceDrafts
            .mapValues { it.value.plainMode }
            .filterValues { it }
        val memoryBodies = state.memoryDrafts
            .mapValues { it.value.editedBody }
            .filterValues { it.isNotEmpty() }

        savedStateHandle[KEY_CHOICE_SELECTIONS] =
            ElloJson.encodeToString(stringListMapSerializer, selections)
        savedStateHandle[KEY_CHOICE_NOTES] =
            ElloJson.encodeToString(stringMapSerializer, notes)
        savedStateHandle[KEY_CHOICE_PLAIN_MODES] =
            ElloJson.encodeToString(booleanMapSerializer, plainModes)
        savedStateHandle[KEY_BOT_OFFER_REJECT_REASONS] =
            ElloJson.encodeToString(stringMapSerializer, state.botOfferRejectReasons)
        savedStateHandle[KEY_MEMORY_DRAFTS] =
            ElloJson.encodeToString(stringMapSerializer, memoryBodies)
    }

    private fun restoreLocalState(handle: SavedStateHandle): DeckLocalState {
        val focused = handle.get<String>(KEY_FOCUSED_ITEM_ID)?.takeIf { it.isNotBlank() }
        val selections = handle.get<String>(KEY_CHOICE_SELECTIONS)?.let { raw ->
            runCatching { ElloJson.decodeFromString(stringListMapSerializer, raw) }.getOrNull()
        }.orEmpty()
        val notes = handle.get<String>(KEY_CHOICE_NOTES)?.let { raw ->
            runCatching { ElloJson.decodeFromString(stringMapSerializer, raw) }.getOrNull()
        }.orEmpty()
        val plainModes = handle.get<String>(KEY_CHOICE_PLAIN_MODES)?.let { raw ->
            runCatching { ElloJson.decodeFromString(booleanMapSerializer, raw) }.getOrNull()
        }.orEmpty()
        val rejectReasons = handle.get<String>(KEY_BOT_OFFER_REJECT_REASONS)?.let { raw ->
            runCatching { ElloJson.decodeFromString(stringMapSerializer, raw) }.getOrNull()
        }.orEmpty()
        val memoryBodies = handle.get<String>(KEY_MEMORY_DRAFTS)?.let { raw ->
            runCatching { ElloJson.decodeFromString(stringMapSerializer, raw) }.getOrNull()
        }.orEmpty()

        val allChoiceIds = (selections.keys + notes.keys + plainModes.keys).toSet()
        val restoredChoices = allChoiceIds.associateWith { id ->
            ChoiceCardDraft(
                selectedOptionIds = selections[id].orEmpty().toSet(),
                noteText = notes[id].orEmpty(),
                plainMode = plainModes[id] ?: false,
            )
        }
        val restoredMemories = memoryBodies.mapValues { (_, body) ->
            MemoryEditDraft(isEditing = true, editedBody = body)
        }
        return DeckLocalState(
            choiceDrafts = restoredChoices,
            botOfferRejectReasons = rejectReasons,
            memoryDrafts = restoredMemories,
            focusedItemId = focused,
        )
    }

    companion object {
        const val ALREADY_RESOLVED_SETTLE_MS = 600L

        private const val KEY_FOCUSED_ITEM_ID = "deck_focused_item_id"
        private const val KEY_CHOICE_SELECTIONS = "deck_choice_selections"
        private const val KEY_CHOICE_NOTES = "deck_choice_notes"
        private const val KEY_CHOICE_PLAIN_MODES = "deck_choice_plain_modes"
        private const val KEY_BOT_OFFER_REJECT_REASONS = "deck_bot_offer_reject_reasons"
        private const val KEY_MEMORY_DRAFTS = "deck_memory_drafts"

        private val stringMapSerializer = MapSerializer(String.serializer(), String.serializer())
        private val stringListMapSerializer = MapSerializer(String.serializer(), ListSerializer(String.serializer()))
        private val booleanMapSerializer = MapSerializer(String.serializer(), Boolean.serializer())

        /** Maps all 8 canonical [InboxState] values + [InboxState.UNKNOWN_READONLY] cleanly. */
        fun describeInboxState(state: InboxState): InboxStatePresentation = when (state) {
            InboxState.PENDING -> InboxStatePresentation(
                state = state,
                label = "待处理",
                countsInNeedsYouBadge = true,
                isActionableInDeck = true,
                isPositiveReceipt = false,
            )

            InboxState.RESOLVED -> InboxStatePresentation(
                state = state,
                label = "已处理",
                countsInNeedsYouBadge = false,
                isActionableInDeck = false,
                isPositiveReceipt = true,
            )

            InboxState.APPROVED -> InboxStatePresentation(
                state = state,
                label = "已批准",
                countsInNeedsYouBadge = false,
                isActionableInDeck = false,
                isPositiveReceipt = true,
            )

            InboxState.REJECTED -> InboxStatePresentation(
                state = state,
                label = "已拒绝",
                countsInNeedsYouBadge = false,
                isActionableInDeck = false,
                isPositiveReceipt = false,
            )

            InboxState.CANCELLED -> InboxStatePresentation(
                state = state,
                label = "已取消",
                countsInNeedsYouBadge = false,
                isActionableInDeck = false,
                isPositiveReceipt = false,
            )

            InboxState.SUPERSEDED -> InboxStatePresentation(
                state = state,
                label = "已更新替代",
                countsInNeedsYouBadge = false,
                isActionableInDeck = false,
                isPositiveReceipt = false,
            )

            InboxState.IGNORED -> InboxStatePresentation(
                state = state,
                label = "已忽略",
                countsInNeedsYouBadge = false,
                isActionableInDeck = false,
                isPositiveReceipt = false,
            )

            InboxState.EXPIRED -> InboxStatePresentation(
                state = state,
                label = "已过期",
                countsInNeedsYouBadge = false,
                isActionableInDeck = false,
                isPositiveReceipt = false,
            )

            InboxState.UNKNOWN_READONLY -> InboxStatePresentation(
                state = state,
                label = "只读状态",
                countsInNeedsYouBadge = false,
                isActionableInDeck = false,
                isPositiveReceipt = false,
            )
        }

        /** Projects an [InboxItemView] into a [DeckCardModel] covering all 9 kinds + read-only safety. */
        fun buildDeckCardModel(
            item: InboxItemView,
            botName: String,
            botAvatarRef: String? = null,
            relativeTime: String = "",
            needsRefresh: Boolean = false,
        ): DeckCardModel {
            val statePresentation = describeInboxState(item.state)
            val details = InboxPayloadExtractor.extractReviewDetails(item)
            val isUnknownReadOnly = item.kind == InboxKind.UNKNOWN || item.state == InboxState.UNKNOWN_READONLY
            val canSubmit = statePresentation.isActionableInDeck && !isUnknownReadOnly

            val botOfferDetails = details.botOfferDetails
            val offerFields = if (botOfferDetails != null) {
                buildBotOfferFields(botOfferDetails)
            } else {
                emptyList()
            }
            val offerConnectors = botOfferDetails?.connectorIds.orEmpty().map(::mapConnectorGrant)

            return DeckCardModel(
                item = item,
                botName = botName.removePrefix("@"),
                botAvatarRef = botAvatarRef,
                relativeTime = relativeTime,
                reviewDetails = details,
                botOfferFields = offerFields,
                botOfferConnectors = offerConnectors,
                statePresentation = statePresentation,
                canSubmit = canSubmit,
                isUnknownReadOnly = isUnknownReadOnly,
                needsRefresh = needsRefresh,
            )
        }

        fun isChoiceSubmitEnabled(
            choice: InboxChoiceDetails,
            draft: ChoiceCardDraft,
            isOffline: Boolean,
            isSubmitting: Boolean,
            isActionable: Boolean,
        ): Boolean {
            if (!isActionable || isOffline || isSubmitting || draft.isUploadingAttachment) return false
            val hasSelection = draft.selectedOptionIds.isNotEmpty() && choice.options.isNotEmpty()
            val hasNote = draft.noteText.isNotBlank()
            val hasAttachment = draft.attachments.isNotEmpty()
            return hasSelection || hasNote || hasAttachment
        }

        fun buildChoiceSubmitLabel(
            choice: InboxChoiceDetails,
            draft: ChoiceCardDraft,
            isSubmitting: Boolean,
        ): String {
            if (isSubmitting) return "正在提交…"
            if (choice.options.isEmpty() || draft.selectedOptionIds.isEmpty()) return "提交回答"
            return "提交选择 (${draft.selectedOptionIds.size})"
        }

        private fun buildBotOfferFields(offer: InboxBotOfferDetails): List<InboxReviewField> {
            val modelLabel = offer.defaultModel?.takeIf { it.isNotBlank() } ?: offer.defaultHarnessId
            val permLabel = when (offer.defaultPermissionMode.lowercase(Locale.ROOT)) {
                "read_only", "readonly" -> "仅读取"
                "smart_auto" -> "智能放行"
                "ask" -> "逐次确认"
                "full", "write" -> "读写执行"
                else -> offer.defaultPermissionMode
            }
            return buildList {
                add(InboxReviewField("运行模型", modelLabel))
                add(InboxReviewField("仓库权限", permLabel))
                if (offer.projectIds.isNotEmpty()) {
                    add(InboxReviewField("工作目录", offer.projectIds.joinToString(", "), monospace = true))
                }
            }
        }

        fun mapConnectorGrant(connectorId: String): DeckConnectorGrant {
            val clean = connectorId.trim()
            return when (clean.lowercase(Locale.ROOT)) {
                "github" -> DeckConnectorGrant(clean, "GitHub", "读取代码与评审")
                "linear" -> DeckConnectorGrant(clean, "Linear", "读取与评论任务")
                "slack" -> DeckConnectorGrant(clean, "Slack", "读取与发送消息")
                "google" -> DeckConnectorGrant(clean, "Google", "读取与协作文档")
                "notion" -> DeckConnectorGrant(clean, "Notion", "读取与更新页面")
                else -> DeckConnectorGrant(
                    id = clean,
                    displayName = clean.replaceFirstChar { it.titlecase(Locale.ROOT) },
                    scopeDescription = "外部连接器权限",
                )
            }
        }

        fun sanitizeAttachmentFilename(raw: String): String {
            val cleaned = raw.trim().replace(Regex("[^A-Za-z0-9._-]"), "_")
            return cleaned.takeIf { it.isNotBlank() && it != "." && it != ".." }
                ?: "screenshot_${System.currentTimeMillis()}.jpg"
        }
    }
}
