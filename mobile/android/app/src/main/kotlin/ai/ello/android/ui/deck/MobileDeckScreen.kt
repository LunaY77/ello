package ai.ello.android.ui.deck

import ai.ello.android.core.designsystem.BorderlessAvatar
import ai.ello.android.core.designsystem.BorderlessListGroup
import ai.ello.android.core.designsystem.CompactUnifiedDiffView
import ai.ello.android.core.designsystem.ElloMotion
import ai.ello.android.core.designsystem.ElloPrimaryButton
import ai.ello.android.core.designsystem.ElloRadii
import ai.ello.android.core.designsystem.ElloSecondaryButton
import ai.ello.android.core.designsystem.ElloTextActionButton
import ai.ello.android.core.designsystem.ElloTheme
import ai.ello.android.core.designsystem.HairlineIndents
import ai.ello.android.core.designsystem.IndentedHairlineDivider
import ai.ello.android.core.designsystem.InsetKeyValueGroup
import ai.ello.android.core.designsystem.MobileDeckScaffold
import ai.ello.android.core.designsystem.OfflineStatusBanner
import ai.ello.android.core.designsystem.StatusDot
import ai.ello.android.core.designsystem.StatusDotKind
import ai.ello.android.core.designsystem.rememberReducedMotionEnabled
import ai.ello.android.core.model.CalmConnectionState
import ai.ello.android.core.model.InboxChoiceDetails
import ai.ello.android.core.model.InboxChoiceOption
import ai.ello.android.core.model.InboxKind
import ai.ello.android.core.model.InboxPayloadExtractor
import ai.ello.android.core.model.InboxSoulEditDetails
import ai.ello.android.ui.common.ElloMediaSupport
import ai.ello.android.ui.common.ElloUiFormatters
import ai.ello.android.ui.common.rememberDownsampledImageBitmap
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.PickVisualMediaRequest
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInHorizontally
import androidx.compose.animation.slideOutHorizontally
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.rounded.ArrowBack
import androidx.compose.material.icons.outlined.AccountTree
import androidx.compose.material.icons.outlined.AttachFile
import androidx.compose.material.icons.outlined.Cloud
import androidx.compose.material.icons.outlined.Forum
import androidx.compose.material.icons.outlined.Image
import androidx.compose.material.icons.outlined.Layers
import androidx.compose.material.icons.outlined.Link
import androidx.compose.material.icons.rounded.Check
import androidx.compose.material.icons.rounded.Close
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.hilt.navigation.compose.hiltViewModel
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import kotlinx.coroutines.launch
import java.util.Locale

/**
 * Immersive single-card Mobile Deck approval screen covering `09-deck-needs-you`,
 * `10-deck-bot-offer`, `11-deck-soul-diff`, all 9 [InboxKind]s, read-only `UNKNOWN` /
 * `UNKNOWN_READONLY` safety fallback, full-screen Unified Diff review, and RFC 9457 `409` routing.
 */
@Composable
fun MobileDeckScreen(
    onBack: () -> Unit,
    onOpenSourceChat: (botId: String, botName: String, sessionId: String?) -> Unit,
    modifier: Modifier = Modifier,
    focusItemId: String? = null,
    viewModel: MobileDeckViewModel = hiltViewModel(),
) {
    LaunchedEffect(focusItemId) {
        if (!focusItemId.isNullOrBlank()) {
            viewModel.focusItem(focusItemId)
        }
    }

    val state by viewModel.uiState.collectAsStateWithLifecycle()
    val elloColors = ElloTheme.colors
    val context = LocalContext.current
    val reducedMotion = rememberReducedMotionEnabled()
    val coroutineScope = rememberCoroutineScope()

    var fullScreenDiffCardId by rememberSaveable { mutableStateOf<String?>(null) }
    var imagePickerTarget by remember { mutableStateOf<Pair<String, String?>?>(null) }

    val imagePicker = rememberLauncherForActivityResult(
        contract = ActivityResultContracts.PickVisualMedia(),
    ) { uri ->
        val target = imagePickerTarget
        imagePickerTarget = null
        if (uri != null && target != null) {
            coroutineScope.launch {
                val loaded = ElloMediaSupport.readBoundedUriImage(
                    context = context,
                    uri = uri,
                    fallbackPrefix = "screenshot",
                )
                if (loaded != null) {
                    viewModel.attachChoiceImage(
                        cardId = target.first,
                        workItemId = target.second,
                        filename = loaded.filename,
                        contentType = loaded.contentType,
                        rawBytes = loaded.bytes,
                    )
                }
            }
        }
    }

    val currentCard = state.currentCard
    LaunchedEffect(currentCard?.item?.id) {
        if (fullScreenDiffCardId != null && currentCard?.item?.id != fullScreenDiffCardId) {
            fullScreenDiffCardId = null
        }
    }

    // Full-screen Unified Diff comparison overlay (`11-deck-soul-diff` -> `全屏对比`)
    val activeSoulDetails = currentCard?.reviewDetails?.soulEditDetails
    if (
        fullScreenDiffCardId != null &&
        currentCard != null &&
        currentCard.item.id == fullScreenDiffCardId &&
        activeSoulDetails != null
    ) {
        FullScreenSoulDiffOverlay(
            card = currentCard,
            soul = activeSoulDetails,
            isOffline = state.isOffline,
            isSubmitting = state.submittingCardId == currentCard.item.id,
            inlineNotice = state.activeInlineNotice,
            onClose = { fullScreenDiffCardId = null },
            onRefreshLatest = viewModel::refreshCurrentCard,
            onApprove = { viewModel.resolveSoulEdit(currentCard.item, approve = true) },
            onReject = { viewModel.resolveSoulEdit(currentCard.item, approve = false) },
            modifier = modifier,
        )
        return
    }

    val settledReceipt = state.settledReceipt

    // Empty queue calm completion state (only once any 600ms settled receipt finishes)
    if (currentCard == null && settledReceipt == null) {
        MobileDeckEmptyState(
            calmState = state.calmConnectionState,
            settledReceipt = null,
            onRetrySync = viewModel::retrySync,
            onBack = onBack,
            modifier = modifier,
        )
        return
    }

    val isSubmitting = currentCard != null && state.submittingCardId == currentCard.item.id

    MobileDeckScaffold(
        currentIndex = if (state.totalCount > 0) state.currentIndex else 1,
        totalCount = state.totalCount.coerceAtLeast(if (settledReceipt != null) 1 else 0),
        onBack = onBack,
        onSkip = if (state.totalCount > 1 && !isSubmitting && settledReceipt == null) {
            viewModel::skipCurrentCard
        } else {
            null
        },
        modifier = modifier,
        cardContent = {
            val calm = state.calmConnectionState
            if (calm is CalmConnectionState.OfflineCached) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(bottom = 12.dp)
                        .clip(RoundedCornerShape(ElloRadii.InsetWell))
                        .background(elloColors.insetSurface)
                        .padding(start = 12.dp, end = 4.dp, top = 4.dp, bottom = 4.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        modifier = Modifier.weight(1f),
                    ) {
                        StatusDot(kind = StatusDotKind.IDLE)
                        Spacer(Modifier.width(8.dp))
                        Text(
                            text = ElloUiFormatters.offlineBannerMessage(calm),
                            style = MaterialTheme.typography.bodySmall,
                            color = MaterialTheme.colorScheme.onSurfaceVariant,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                    ElloTextActionButton(
                        text = "重试",
                        onClick = viewModel::retrySync,
                        color = elloColors.link,
                    )
                }
            }

            if (settledReceipt != null) {
                SettledReceiptInlineView(text = settledReceipt.text)
            } else if (currentCard != null) {
                AnimatedContent(
                    targetState = currentCard,
                    contentKey = { "${it.item.id}:${it.item.revision}:${it.needsRefresh}" },
                    transitionSpec = {
                        if (reducedMotion) {
                            fadeIn(tween(ElloMotion.ReducedMotionFadeMillis)) togetherWith
                                fadeOut(tween(ElloMotion.ReducedMotionFadeMillis))
                        } else {
                            (
                                fadeIn(tween(ElloMotion.DeckAdvanceInMillis)) +
                                    slideInHorizontally(tween(ElloMotion.DeckAdvanceInMillis)) { it / 16 }
                                ) togetherWith (
                                fadeOut(tween(ElloMotion.DeckAdvanceOutMillis)) +
                                    slideOutHorizontally(tween(ElloMotion.DeckAdvanceOutMillis)) { -24 }
                                )
                        }
                    },
                    label = "mobile_deck_card_transition",
                ) { card ->
                    DeckCardBody(
                        card = card,
                        choiceDraft = state.choiceDrafts[card.item.id] ?: ChoiceCardDraft(),
                        botOfferRejectReason = state.botOfferRejectReasons[card.item.id].orEmpty(),
                        memoryDraft = state.memoryDrafts[card.item.id] ?: MemoryEditDraft(),
                        enabled = !state.isOffline && !isSubmitting && card.canSubmit && !card.needsRefresh,
                        onOpenSource = {
                            onOpenSourceChat(card.item.botId, card.botName, card.item.sessionId)
                        },
                        onToggleChoiceOption = { optionId, multiSelect ->
                            viewModel.toggleChoiceOption(card.item.id, optionId, multiSelect)
                        },
                        onChoiceNoteChange = { text -> viewModel.updateChoiceNote(card.item.id, text) },
                        onBotOfferRejectReasonChange = { reason ->
                            viewModel.updateBotOfferRejectReason(card.item.id, reason)
                        },
                        onPickChoiceScreenshot = { workItemId ->
                            imagePickerTarget = card.item.id to workItemId
                            imagePicker.launch(
                                PickVisualMediaRequest(ActivityResultContracts.PickVisualMedia.ImageOnly),
                            )
                        },
                        onRemoveChoiceAttachment = { filename ->
                            viewModel.removeChoiceAttachment(card.item.id, filename)
                        },
                        onOpenFullDiff = { fullScreenDiffCardId = card.item.id },
                        onStartEditMemory = { proposed ->
                            viewModel.startEditingMemory(card.item.id, proposed)
                        },
                        onUpdateMemoryDraft = { text ->
                            viewModel.updateMemoryDraft(card.item.id, text)
                        },
                    )
                }
            }
        },
        bottomActions = {
            if (settledReceipt != null || currentCard == null) return@MobileDeckScaffold

            val positiveNotice = state.activePositiveNotice
            val inlineNotice = state.activeInlineNotice
            if (currentCard.needsRefresh) {
                Text(
                    text = inlineNotice ?: "提案内容已更新，请核对最新内容后再确认",
                    style = MaterialTheme.typography.bodySmall,
                    color = elloColors.dotWarning,
                    modifier = Modifier.padding(horizontal = 4.dp, vertical = 2.dp),
                )
                ElloPrimaryButton(
                    text = if (isSubmitting) "正在刷新…" else "刷新最新内容",
                    onClick = viewModel::refreshCurrentCard,
                    enabled = !state.isOffline && !isSubmitting,
                    modifier = Modifier.fillMaxWidth(),
                )
                return@MobileDeckScaffold
            }

            if (!inlineNotice.isNullOrBlank()) {
                Text(
                    text = inlineNotice,
                    style = MaterialTheme.typography.bodySmall,
                    color = elloColors.dotWarning,
                    modifier = Modifier.padding(horizontal = 4.dp, vertical = 2.dp),
                )
            } else if (!positiveNotice.isNullOrBlank()) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    modifier = Modifier.padding(horizontal = 4.dp, vertical = 2.dp),
                ) {
                    Icon(
                        imageVector = Icons.Rounded.Check,
                        contentDescription = null,
                        tint = elloColors.dotSuccess,
                        modifier = Modifier.size(16.dp),
                    )
                    Spacer(Modifier.width(6.dp))
                    Text(
                        text = positiveNotice,
                        style = MaterialTheme.typography.bodySmall,
                        color = elloColors.dotSuccess,
                    )
                }
            }

            DeckBottomActionStack(
                card = currentCard,
                choiceDraft = state.activeChoiceDraft,
                memoryDraft = state.activeMemoryDraft,
                isOffline = state.isOffline,
                isSubmitting = isSubmitting,
                hasMultipleCards = state.totalCount > 1,
                onSkip = viewModel::skipCurrentCard,
                onOpenSource = {
                    onOpenSourceChat(currentCard.item.botId, currentCard.botName, currentCard.item.sessionId)
                },
                onSubmitChoice = { viewModel.submitChoice(currentCard.item) },
                onSubmitChoicePlainNote = { viewModel.submitChoicePlainSupplementalNote(currentCard.item) },
                onBotOfferDecision = { approve -> viewModel.resolveBotOffer(currentCard.item, approve) },
                onSoulEditDecision = { approve -> viewModel.resolveSoulEdit(currentCard.item, approve) },
                onCmdDecision = { allow, scope -> viewModel.resolveCmd(currentCard.item, allow, scope) },
                onBrowserHandoffDecision = { completed -> viewModel.resolveBrowserHandoff(currentCard.item, completed) },
                onBrowserWriteDecision = { allow -> viewModel.resolveBrowserWrite(currentCard.item, allow) },
                onComputerForegroundDecision = { allow -> viewModel.resolveComputerForeground(currentCard.item, allow) },
                onMemoryAction = { action -> viewModel.resolveMemoryCandidate(currentCard.item, action) },
                onStartMemoryEdit = {
                    val proposed = currentCard.reviewDetails.codeBlock.orEmpty()
                    viewModel.startEditingMemory(currentCard.item.id, proposed)
                },
                onCancelMemoryEdit = { viewModel.cancelEditingMemory(currentCard.item.id) },
                onFailDecision = { retry -> viewModel.resolveFail(currentCard.item, retry) },
            )
        },
    )
}

@Composable
private fun DeckCardBody(
    card: DeckCardModel,
    choiceDraft: ChoiceCardDraft,
    botOfferRejectReason: String,
    memoryDraft: MemoryEditDraft,
    enabled: Boolean,
    onOpenSource: () -> Unit,
    onToggleChoiceOption: (optionId: String, multiSelect: Boolean) -> Unit,
    onChoiceNoteChange: (String) -> Unit,
    onBotOfferRejectReasonChange: (String) -> Unit,
    onPickChoiceScreenshot: (workItemId: String?) -> Unit,
    onRemoveChoiceAttachment: (filename: String) -> Unit,
    onOpenFullDiff: () -> Unit,
    onStartEditMemory: (initialBody: String) -> Unit,
    onUpdateMemoryDraft: (String) -> Unit,
) {
    if (card.isUnknownReadOnly) {
        UnknownReadOnlyDeckBody(card = card, onOpenSource = onOpenSource)
        return
    }

    when (card.item.kind) {
        InboxKind.CHOICE -> ChoiceDeckBody(
            card = card,
            choice = card.reviewDetails.choiceDetails ?: InboxPayloadExtractor.extractChoiceDetails(card.item),
            draft = choiceDraft,
            enabled = enabled,
            onOpenSource = onOpenSource,
            onToggleOption = onToggleChoiceOption,
            onNoteChange = onChoiceNoteChange,
            onPickScreenshot = onPickChoiceScreenshot,
            onRemoveAttachment = onRemoveChoiceAttachment,
        )

        InboxKind.BOT_OFFER -> BotOfferDeckBody(
            card = card,
            rejectReason = botOfferRejectReason,
            enabled = enabled,
            onRejectReasonChange = onBotOfferRejectReasonChange,
        )

        InboxKind.SOUL_EDIT -> SoulEditDeckBody(
            card = card,
            soul = card.reviewDetails.soulEditDetails ?: InboxPayloadExtractor.extractSoulEditDetails(card.item),
            onOpenSource = onOpenSource,
            onOpenFullDiff = onOpenFullDiff,
        )

        InboxKind.CMD -> StandardApprovalDeckBody(
            card = card,
            headerLabel = "命令执行审批",
            onOpenSource = onOpenSource,
            showCodeBlock = true,
            showPrimaryText = false,
        )

        InboxKind.BROWSER_HANDOFF -> StandardApprovalDeckBody(
            card = card,
            headerLabel = "桌面浏览器接力",
            onOpenSource = onOpenSource,
            showCodeBlock = false,
            showPrimaryText = true,
        )

        InboxKind.BROWSER_WRITE -> StandardApprovalDeckBody(
            card = card,
            headerLabel = "浏览器写操作审批",
            onOpenSource = onOpenSource,
            showCodeBlock = true,
            showPrimaryText = true,
        )

        InboxKind.COMPUTER_FOREGROUND -> StandardApprovalDeckBody(
            card = card,
            headerLabel = "桌面应用操作审批",
            onOpenSource = onOpenSource,
            showCodeBlock = true,
            showPrimaryText = true,
        )

        InboxKind.MEMORY_CANDIDATE -> MemoryCandidateDeckBody(
            card = card,
            draft = memoryDraft,
            enabled = enabled,
            onOpenSource = onOpenSource,
            onStartEdit = onStartEditMemory,
            onUpdateDraft = onUpdateMemoryDraft,
        )

        InboxKind.FAIL -> StandardApprovalDeckBody(
            card = card,
            headerLabel = "运行异常需处理",
            onOpenSource = onOpenSource,
            showCodeBlock = false,
            showPrimaryText = true,
        )

        InboxKind.UNKNOWN -> UnknownReadOnlyDeckBody(card = card, onOpenSource = onOpenSource)
    }
}

/** `09-deck-needs-you`: Choice card supporting multi-select, single-select, empty-options open answer, and screenshots. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun ChoiceDeckBody(
    card: DeckCardModel,
    choice: InboxChoiceDetails,
    draft: ChoiceCardDraft,
    enabled: Boolean,
    onOpenSource: () -> Unit,
    onToggleOption: (optionId: String, multiSelect: Boolean) -> Unit,
    onNoteChange: (String) -> Unit,
    onPickScreenshot: (workItemId: String?) -> Unit,
    onRemoveAttachment: (filename: String) -> Unit,
) {
    val elloColors = ElloTheme.colors

    // Top initiator Bot avatar + pure name + relative time + right blue `原话 ↗`
    Row(
        modifier = Modifier.fillMaxWidth(),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            modifier = Modifier.weight(1f),
        ) {
            BorderlessAvatar(
                name = card.botName,
                avatarRef = card.botAvatarRef,
                size = 34.dp,
            )
            Spacer(Modifier.width(10.dp))
            Text(
                text = card.botName,
                style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                color = MaterialTheme.colorScheme.onSurface,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            if (card.relativeTime.isNotBlank()) {
                Text(
                    text = " · ${card.relativeTime}",
                    style = MaterialTheme.typography.bodySmall,
                    color = elloColors.textMuted,
                    maxLines = 1,
                )
            }
        }
        SourceChatLink(onClick = onOpenSource)
    }

    Spacer(Modifier.height(16.dp))

    Text(
        text = choice.question,
        style = MaterialTheme.typography.titleLarge,
        color = MaterialTheme.colorScheme.onSurface,
    )

    val scopeText = choice.context?.takeIf { it.isNotBlank() }
    if (scopeText != null) {
        Spacer(Modifier.height(6.dp))
        Text(
            text = scopeText,
            style = MaterialTheme.typography.bodyMedium,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
    }

    if (choice.options.isNotEmpty()) {
        Spacer(Modifier.height(16.dp))
        BorderlessListGroup(containerColor = elloColors.insetSurface) {
            choice.options.forEachIndexed { index, option ->
                if (index > 0) {
                    IndentedHairlineDivider(startIndent = 52.dp)
                }
                ChoiceOptionRow(
                    option = option,
                    selected = option.id in draft.selectedOptionIds,
                    multiSelect = choice.multiSelect,
                    enabled = enabled,
                    onClick = { onToggleOption(option.id, choice.multiSelect) },
                )
            }
        }
    }

    if (choice.allowNote || choice.options.isEmpty()) {
        Spacer(Modifier.height(14.dp))
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(ElloRadii.ListGroup))
                .background(elloColors.insetSurface)
                .padding(horizontal = 14.dp, vertical = 12.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.Top,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Box(
                    modifier = Modifier
                        .weight(1f)
                        .defaultMinSize(minHeight = if (choice.options.isEmpty()) 88.dp else 44.dp),
                ) {
                    if (draft.noteText.isEmpty()) {
                        Text(
                            text = if (choice.options.isEmpty()) {
                                "输入你的回答或决定…"
                            } else {
                                "补充说明或输入其他决定…"
                            },
                            style = MaterialTheme.typography.bodyMedium,
                            color = elloColors.textMuted,
                        )
                    }
                    BasicTextField(
                        value = draft.noteText,
                        onValueChange = onNoteChange,
                        enabled = enabled,
                        minLines = if (choice.options.isEmpty()) 3 else 1,
                        maxLines = 6,
                        textStyle = MaterialTheme.typography.bodyMedium.copy(
                            color = MaterialTheme.colorScheme.onSurface,
                        ),
                        cursorBrush = SolidColor(elloColors.dotRunning),
                        modifier = Modifier.fillMaxWidth(),
                    )
                }

                Box(
                    modifier = Modifier
                        .size(36.dp)
                        .clip(CircleShape)
                        .clickable(enabled = enabled && !draft.isUploadingAttachment) {
                            onPickScreenshot(choice.workItemId)
                        },
                    contentAlignment = Alignment.Center,
                ) {
                    Icon(
                        imageVector = Icons.Outlined.AttachFile,
                        contentDescription = "添加截图附件",
                        tint = MaterialTheme.colorScheme.onSurfaceVariant,
                        modifier = Modifier.size(20.dp),
                    )
                }
            }

            if (draft.isUploadingAttachment) {
                Text(
                    text = "正在上传截图…",
                    style = MaterialTheme.typography.bodySmall,
                    color = elloColors.textMuted,
                )
            }

            if (draft.attachments.isNotEmpty()) {
                FlowRow(
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    draft.attachments.forEach { attachment ->
                        ChoiceAttachmentChip(
                            attachment = attachment,
                            enabled = enabled,
                            onRemove = { onRemoveAttachment(attachment.filename) },
                        )
                    }
                }
            }
        }
    }
}

@Composable
private fun ChoiceOptionRow(
    option: InboxChoiceOption,
    selected: Boolean,
    multiSelect: Boolean,
    enabled: Boolean,
    onClick: () -> Unit,
) {
    val elloColors = ElloTheme.colors
    val indicatorShape = if (multiSelect) RoundedCornerShape(6.dp) else CircleShape

    Row(
        modifier = Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 56.dp)
            .clickable(enabled = enabled, onClick = onClick)
            .padding(horizontal = 14.dp, vertical = 12.dp),
        verticalAlignment = Alignment.Top,
    ) {
        Box(
            modifier = Modifier
                .padding(top = 1.dp)
                .size(22.dp)
                .clip(indicatorShape)
                .then(
                    if (selected) {
                        Modifier.background(MaterialTheme.colorScheme.primary)
                    } else {
                        Modifier.border(
                            width = 1.5.dp,
                            color = elloColors.textMuted.copy(alpha = 0.55f),
                            shape = indicatorShape,
                        )
                    },
                ),
            contentAlignment = Alignment.Center,
        ) {
            if (selected) {
                Icon(
                    imageVector = Icons.Rounded.Check,
                    contentDescription = "已选中",
                    tint = MaterialTheme.colorScheme.onPrimary,
                    modifier = Modifier.size(15.dp),
                )
            }
        }

        Spacer(Modifier.width(14.dp))

        Column(modifier = Modifier.weight(1f)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text(
                    text = option.label,
                    style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                    color = MaterialTheme.colorScheme.onSurface,
                    modifier = Modifier.weight(1f, fill = false),
                )
                if (option.recommended) {
                    Spacer(Modifier.width(8.dp))
                    Text(
                        text = "推荐",
                        style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                        color = elloColors.link,
                    )
                }
            }
            val desc = option.description?.takeIf { it.isNotBlank() }
            if (desc != null) {
                Spacer(Modifier.height(3.dp))
                Text(
                    text = desc,
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
        }
    }
}

@Composable
private fun ChoiceAttachmentChip(
    attachment: StagedDeckAttachment,
    enabled: Boolean,
    onRemove: () -> Unit,
) {
    val elloColors = ElloTheme.colors
    val thumbnail = rememberDownsampledImageBitmap(
        cacheKey = attachment.filename to attachment.previewBytes?.size,
        maxDimensionPx = 96,
    ) {
        attachment.previewBytes
    }

    Row(
        modifier = Modifier
            .clip(RoundedCornerShape(10.dp))
            .background(elloColors.surfaceGroup)
            .padding(start = 8.dp, end = 6.dp, top = 6.dp, bottom = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        if (thumbnail != null) {
            Image(
                bitmap = thumbnail,
                contentDescription = attachment.filename,
                contentScale = ContentScale.Crop,
                modifier = Modifier
                    .size(22.dp)
                    .clip(RoundedCornerShape(5.dp)),
            )
        } else {
            Icon(
                imageVector = Icons.Outlined.Image,
                contentDescription = null,
                tint = MaterialTheme.colorScheme.onSurfaceVariant,
                modifier = Modifier.size(18.dp),
            )
        }
        Text(
            text = attachment.filename,
            style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurface,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
        Box(
            modifier = Modifier
                .size(22.dp)
                .clip(CircleShape)
                .clickable(enabled = enabled, onClick = onRemove),
            contentAlignment = Alignment.Center,
        ) {
            Icon(
                imageVector = Icons.Rounded.Close,
                contentDescription = "移除附件",
                tint = elloColors.textMuted,
                modifier = Modifier.size(14.dp),
            )
        }
    }
}

/** `10-deck-bot-offer`: Candidate Bot card with mandatory explicit connector authorization list and optional reject reason. */
@Composable
private fun BotOfferDeckBody(
    card: DeckCardModel,
    rejectReason: String,
    enabled: Boolean,
    onRejectReasonChange: (String) -> Unit,
) {
    val elloColors = ElloTheme.colors
    val offer = card.reviewDetails.botOfferDetails ?: InboxPayloadExtractor.extractBotOfferDetails(card.item)

    Row(
        modifier = Modifier.fillMaxWidth(),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            StatusDot(kind = StatusDotKind.WARNING)
            Spacer(Modifier.width(8.dp))
            Text(
                text = "新建 Bot 提案",
                style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                color = MaterialTheme.colorScheme.onSurface,
            )
        }
        Text(
            text = "${offer.proposerBotName} 提议",
            style = MaterialTheme.typography.bodySmall,
            color = elloColors.textMuted,
        )
    }

    Spacer(Modifier.height(16.dp))

    Row(verticalAlignment = Alignment.CenterVertically) {
        BorderlessAvatar(
            name = offer.candidateName,
            avatarRef = offer.candidateAvatarRef,
            size = 48.dp,
        )
        Spacer(Modifier.width(14.dp))
        Column(modifier = Modifier.weight(1f)) {
            Text(
                text = offer.candidateName,
                style = MaterialTheme.typography.headlineSmall,
                color = MaterialTheme.colorScheme.onSurface,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            if (offer.candidateRole.isNotBlank()) {
                Spacer(Modifier.height(2.dp))
                Text(
                    text = offer.candidateRole,
                    style = MaterialTheme.typography.bodyMedium,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }
    }

    Spacer(Modifier.height(16.dp))
    InsetKeyValueGroup(fields = card.botOfferFields)

    Spacer(Modifier.height(18.dp))
    Text(
        text = "将同时授权以下连接器",
        style = MaterialTheme.typography.labelLarge,
        color = MaterialTheme.colorScheme.onSurfaceVariant,
    )
    Spacer(Modifier.height(8.dp))

    BorderlessListGroup(containerColor = elloColors.insetSurface) {
        if (card.botOfferConnectors.isEmpty()) {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .defaultMinSize(minHeight = 48.dp)
                    .padding(horizontal = 14.dp, vertical = 12.dp),
                contentAlignment = Alignment.CenterStart,
            ) {
                Text(
                    text = "不申请外部连接器权限",
                    style = MaterialTheme.typography.bodyMedium,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
        } else {
            card.botOfferConnectors.forEachIndexed { idx, grant ->
                if (idx > 0) {
                    IndentedHairlineDivider(startIndent = HairlineIndents.Icon22)
                }
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .defaultMinSize(minHeight = 52.dp)
                        .padding(horizontal = 14.dp, vertical = 12.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Icon(
                            imageVector = connectorMonochromeIcon(grant.id),
                            contentDescription = null,
                            tint = MaterialTheme.colorScheme.onSurfaceVariant,
                            modifier = Modifier.size(20.dp),
                        )
                        Spacer(Modifier.width(12.dp))
                        Text(
                            text = grant.displayName,
                            style = MaterialTheme.typography.titleSmall,
                            color = MaterialTheme.colorScheme.onSurface,
                        )
                    }
                    Spacer(Modifier.width(12.dp))
                    Text(
                        text = grant.scopeDescription,
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }
        }
    }

    Spacer(Modifier.height(14.dp))
    Box(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(ElloRadii.ListGroup))
            .background(elloColors.insetSurface)
            .padding(horizontal = 14.dp, vertical = 12.dp),
    ) {
        if (rejectReason.isEmpty()) {
            Text(
                text = "拒绝原因（可选）",
                style = MaterialTheme.typography.bodyMedium,
                color = elloColors.textMuted,
            )
        }
        BasicTextField(
            value = rejectReason,
            onValueChange = onRejectReasonChange,
            enabled = enabled,
            minLines = 1,
            maxLines = 4,
            textStyle = MaterialTheme.typography.bodyMedium.copy(
                color = MaterialTheme.colorScheme.onSurface,
            ),
            cursorBrush = SolidColor(elloColors.dotRunning),
            modifier = Modifier.fillMaxWidth(),
        )
    }
}

/** `11-deck-soul-diff`: Compact Unified Diff review card with `+N / -M` and `全屏对比`. */
@Composable
private fun SoulEditDeckBody(
    card: DeckCardModel,
    soul: InboxSoulEditDetails,
    onOpenSource: () -> Unit,
    onOpenFullDiff: () -> Unit,
) {
    val elloColors = ElloTheme.colors

    Row(
        modifier = Modifier.fillMaxWidth(),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            modifier = Modifier.weight(1f),
        ) {
            StatusDot(kind = StatusDotKind.WARNING)
            Spacer(Modifier.width(8.dp))
            Text(
                text = "人设修改 · ${soul.botName}",
                style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                color = MaterialTheme.colorScheme.onSurface,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
        Spacer(Modifier.width(8.dp))
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text(
                text = "+${soul.addedLines}",
                style = ElloTheme.monospaceCodeStyle.copy(fontWeight = FontWeight.SemiBold),
                color = elloColors.dotSuccess,
            )
            Text(
                text = " / ",
                style = ElloTheme.monospaceCodeStyle,
                color = elloColors.textMuted,
            )
            Text(
                text = "-${soul.removedLines}",
                style = ElloTheme.monospaceCodeStyle.copy(fontWeight = FontWeight.SemiBold),
                color = elloColors.dotError,
            )
        }
    }

    Spacer(Modifier.height(12.dp))

    Row(
        modifier = Modifier.fillMaxWidth(),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            modifier = Modifier.weight(1f),
        ) {
            BorderlessAvatar(
                name = card.botName,
                avatarRef = card.botAvatarRef,
                size = 24.dp,
            )
            Spacer(Modifier.width(8.dp))
            val meta = if (card.relativeTime.isNotBlank()) {
                "${card.botName} 提议 · ${card.relativeTime}"
            } else {
                "${card.botName} 提议"
            }
            Text(
                text = meta,
                style = MaterialTheme.typography.bodySmall,
                color = elloColors.textMuted,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
        SourceChatLink(onClick = onOpenSource)
    }

    val reason = soul.reason?.takeIf { it.isNotBlank() }
    if (reason != null) {
        Spacer(Modifier.height(12.dp))
        Text(
            text = reason,
            style = MaterialTheme.typography.bodyMedium,
            color = MaterialTheme.colorScheme.onSurface,
        )
    }

    Spacer(Modifier.height(14.dp))
    CompactUnifiedDiffView(
        unifiedDiff = soul.unifiedDiff.ifBlank { "（无差异内容）" },
        fileName = "SOUL.md",
        addedLines = null,
        removedLines = null,
        maxHeightDp = 280,
        onOpenFullDiff = onOpenFullDiff,
    )
}

/** Shared body for `cmd`, `browser_handoff`, `browser_write`, `computer_foreground`, and `fail`. */
@Composable
private fun StandardApprovalDeckBody(
    card: DeckCardModel,
    headerLabel: String,
    onOpenSource: () -> Unit,
    showCodeBlock: Boolean,
    showPrimaryText: Boolean,
) {
    val elloColors = ElloTheme.colors
    val details = card.reviewDetails

    Row(
        modifier = Modifier.fillMaxWidth(),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            modifier = Modifier.weight(1f),
        ) {
            StatusDot(kind = StatusDotKind.WARNING)
            Spacer(Modifier.width(8.dp))
            Text(
                text = headerLabel,
                style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                color = MaterialTheme.colorScheme.onSurface,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
        SourceChatLink(onClick = onOpenSource)
    }

    Spacer(Modifier.height(12.dp))

    Row(verticalAlignment = Alignment.CenterVertically) {
        BorderlessAvatar(
            name = card.botName,
            avatarRef = card.botAvatarRef,
            size = 24.dp,
        )
        Spacer(Modifier.width(8.dp))
        Text(
            text = if (card.relativeTime.isNotBlank()) "${card.botName} · ${card.relativeTime}" else card.botName,
            style = MaterialTheme.typography.bodySmall,
            color = elloColors.textMuted,
        )
    }

    if (showPrimaryText && details.primaryText.isNotBlank()) {
        Spacer(Modifier.height(14.dp))
        Text(
            text = details.primaryText,
            style = MaterialTheme.typography.bodyLarge,
            color = MaterialTheme.colorScheme.onSurface,
        )
    }

    val codeBlock = details.codeBlock
    if (showCodeBlock && !codeBlock.isNullOrBlank()) {
        Spacer(Modifier.height(14.dp))
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(max = 220.dp)
                .clip(RoundedCornerShape(ElloRadii.InsetWell))
                .background(elloColors.codeWellBg)
                .padding(horizontal = 14.dp, vertical = 12.dp)
                .horizontalScroll(rememberScrollState())
                .verticalScroll(rememberScrollState()),
        ) {
            Text(
                text = codeBlock,
                style = ElloTheme.monospaceCodeStyle,
                color = MaterialTheme.colorScheme.onSurface,
            )
        }
    }

    if (details.fields.isNotEmpty()) {
        Spacer(Modifier.height(14.dp))
        InsetKeyValueGroup(fields = details.fields)
    }
}

/** `memory_candidate` card with topic, confidence %, recessed diff preview, and inline editing. */
@Composable
private fun MemoryCandidateDeckBody(
    card: DeckCardModel,
    draft: MemoryEditDraft,
    enabled: Boolean,
    onOpenSource: () -> Unit,
    onStartEdit: (initialBody: String) -> Unit,
    onUpdateDraft: (String) -> Unit,
) {
    val elloColors = ElloTheme.colors
    val details = card.reviewDetails
    val proposed = details.codeBlock ?: details.primaryText

    Row(
        modifier = Modifier.fillMaxWidth(),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            StatusDot(kind = StatusDotKind.WARNING)
            Spacer(Modifier.width(8.dp))
            Text(
                text = "长期记忆入库审批",
                style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                color = MaterialTheme.colorScheme.onSurface,
            )
        }
        SourceChatLink(onClick = onOpenSource)
    }

    Spacer(Modifier.height(12.dp))

    Row(verticalAlignment = Alignment.CenterVertically) {
        BorderlessAvatar(
            name = card.botName,
            avatarRef = card.botAvatarRef,
            size = 24.dp,
        )
        Spacer(Modifier.width(8.dp))
        Text(
            text = if (card.relativeTime.isNotBlank()) "${card.botName} · ${card.relativeTime}" else card.botName,
            style = MaterialTheme.typography.bodySmall,
            color = elloColors.textMuted,
        )
    }

    if (details.fields.isNotEmpty()) {
        Spacer(Modifier.height(14.dp))
        InsetKeyValueGroup(fields = details.fields)
    }

    Spacer(Modifier.height(14.dp))

    if (draft.isEditing) {
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = 120.dp, max = 260.dp)
                .clip(RoundedCornerShape(ElloRadii.InsetWell))
                .background(elloColors.insetSurface)
                .padding(14.dp),
        ) {
            BasicTextField(
                value = draft.editedBody,
                onValueChange = onUpdateDraft,
                enabled = enabled,
                textStyle = ElloTheme.monospaceCodeStyle.copy(color = MaterialTheme.colorScheme.onSurface),
                cursorBrush = SolidColor(elloColors.dotRunning),
                modifier = Modifier.fillMaxWidth(),
            )
        }
    } else if (proposed.isNotBlank()) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(ElloRadii.InsetWell))
                .background(elloColors.insetSurface)
                .clickable(enabled = enabled) { onStartEdit(proposed) }
                .padding(14.dp),
            verticalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            Text(
                text = proposed,
                style = ElloTheme.monospaceCodeStyle,
                color = MaterialTheme.colorScheme.onSurface,
            )
        }
    }
}

/** Strict read-only safety card for unrecognized `InboxKind.UNKNOWN` or `InboxState.UNKNOWN_READONLY`. */
@Composable
private fun UnknownReadOnlyDeckBody(
    card: DeckCardModel,
    onOpenSource: () -> Unit,
) {
    val elloColors = ElloTheme.colors

    Row(
        modifier = Modifier.fillMaxWidth(),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            StatusDot(kind = StatusDotKind.IDLE)
            Spacer(Modifier.width(8.dp))
            Text(
                text = card.item.title.ifBlank { "只读审批通知" },
                style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                color = MaterialTheme.colorScheme.onSurface,
            )
        }
        SourceChatLink(onClick = onOpenSource)
    }

    Spacer(Modifier.height(14.dp))

    if (card.item.summary.isNotBlank()) {
        Text(
            text = card.item.summary,
            style = MaterialTheme.typography.bodyMedium,
            color = MaterialTheme.colorScheme.onSurface,
        )
        Spacer(Modifier.height(14.dp))
    }

    Box(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(ElloRadii.InsetWell))
            .background(elloColors.insetSurface)
            .padding(14.dp),
    ) {
        Text(
            text = "当前客户端暂不支持直接操作此审批类型，请在桌面端处理或更新应用",
            style = MaterialTheme.typography.bodyMedium,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
    }
}

@Composable
private fun DeckBottomActionStack(
    card: DeckCardModel,
    choiceDraft: ChoiceCardDraft,
    memoryDraft: MemoryEditDraft,
    isOffline: Boolean,
    isSubmitting: Boolean,
    hasMultipleCards: Boolean,
    onSkip: () -> Unit,
    onOpenSource: () -> Unit,
    onSubmitChoice: () -> Unit,
    onSubmitChoicePlainNote: () -> Unit,
    onBotOfferDecision: (approve: Boolean) -> Unit,
    onSoulEditDecision: (approve: Boolean) -> Unit,
    onCmdDecision: (allow: Boolean, rememberScope: String) -> Unit,
    onBrowserHandoffDecision: (completed: Boolean) -> Unit,
    onBrowserWriteDecision: (allow: Boolean) -> Unit,
    onComputerForegroundDecision: (allow: Boolean) -> Unit,
    onMemoryAction: (action: String) -> Unit,
    onStartMemoryEdit: () -> Unit,
    onCancelMemoryEdit: () -> Unit,
    onFailDecision: (retry: Boolean) -> Unit,
) {
    val elloColors = ElloTheme.colors
    val enabled = !isOffline && !isSubmitting && card.canSubmit

    // Unknown kind / state NEVER renders any submission button.
    if (card.isUnknownReadOnly || !card.canSubmit) {
        if (hasMultipleCards) {
            ElloSecondaryButton(
                text = "跳过",
                onClick = onSkip,
                modifier = Modifier.fillMaxWidth(),
            )
        }
        ElloTextActionButton(
            text = "查看原话",
            onClick = onOpenSource,
            color = elloColors.link,
            modifier = Modifier.fillMaxWidth(),
        )
        return
    }

    when (card.item.kind) {
        InboxKind.CHOICE -> {
            val choice = card.reviewDetails.choiceDetails ?: InboxPayloadExtractor.extractChoiceDetails(card.item)
            val canSubmit = MobileDeckViewModel.isChoiceSubmitEnabled(
                choice = choice,
                draft = choiceDraft,
                isOffline = isOffline,
                isSubmitting = isSubmitting,
                isActionable = card.item.isActionable,
            )
            val submitLabel = MobileDeckViewModel.buildChoiceSubmitLabel(
                choice = choice,
                draft = choiceDraft,
                isSubmitting = isSubmitting,
            )
            ElloPrimaryButton(
                text = submitLabel,
                onClick = onSubmitChoice,
                enabled = canSubmit,
                modifier = Modifier.fillMaxWidth(),
            )
            ElloTextActionButton(
                text = "仅补充说明（不打断任务）",
                onClick = onSubmitChoicePlainNote,
                enabled = enabled && (choiceDraft.noteText.isNotBlank() || choiceDraft.attachments.isNotEmpty()),
                color = MaterialTheme.colorScheme.onSurfaceVariant,
                modifier = Modifier.fillMaxWidth(),
            )
        }

        InboxKind.BOT_OFFER -> {
            ElloPrimaryButton(
                text = if (isSubmitting) "正在创建…" else "批准创建并授权",
                onClick = { onBotOfferDecision(true) },
                enabled = enabled,
                modifier = Modifier.fillMaxWidth(),
            )
            ElloSecondaryButton(
                text = "拒绝",
                onClick = { onBotOfferDecision(false) },
                enabled = enabled,
                destructiveText = true,
                modifier = Modifier.fillMaxWidth(),
            )
        }

        InboxKind.SOUL_EDIT -> {
            ElloPrimaryButton(
                text = if (isSubmitting) "正在提交…" else "批准修改",
                onClick = { onSoulEditDecision(true) },
                enabled = enabled,
                modifier = Modifier.fillMaxWidth(),
            )
            ElloSecondaryButton(
                text = "拒绝",
                onClick = { onSoulEditDecision(false) },
                enabled = enabled,
                destructiveText = true,
                modifier = Modifier.fillMaxWidth(),
            )
        }

        InboxKind.CMD -> {
            ElloPrimaryButton(
                text = if (isSubmitting) "正在提交…" else "允许一次",
                onClick = { onCmdDecision(true, "once") },
                enabled = enabled,
                modifier = Modifier.fillMaxWidth(),
            )
            ElloSecondaryButton(
                text = "本会话允许同类命令",
                onClick = { onCmdDecision(true, "session") },
                enabled = enabled,
                modifier = Modifier.fillMaxWidth(),
            )
            ElloTextActionButton(
                text = "拒绝",
                onClick = { onCmdDecision(false, "once") },
                enabled = enabled,
                color = elloColors.dotError,
                modifier = Modifier.fillMaxWidth(),
            )
        }

        InboxKind.BROWSER_HANDOFF -> {
            ElloPrimaryButton(
                text = if (isSubmitting) "正在继续…" else "已在桌面端完成",
                onClick = { onBrowserHandoffDecision(true) },
                enabled = enabled,
                modifier = Modifier.fillMaxWidth(),
            )
            ElloSecondaryButton(
                text = "取消本次接力",
                onClick = { onBrowserHandoffDecision(false) },
                enabled = enabled,
                modifier = Modifier.fillMaxWidth(),
            )
        }

        InboxKind.BROWSER_WRITE -> {
            ElloPrimaryButton(
                text = if (isSubmitting) "正在提交…" else "允许本次操作",
                onClick = { onBrowserWriteDecision(true) },
                enabled = enabled,
                modifier = Modifier.fillMaxWidth(),
            )
            ElloSecondaryButton(
                text = "拒绝",
                onClick = { onBrowserWriteDecision(false) },
                enabled = enabled,
                destructiveText = true,
                modifier = Modifier.fillMaxWidth(),
            )
        }

        InboxKind.COMPUTER_FOREGROUND -> {
            ElloPrimaryButton(
                text = if (isSubmitting) "正在提交…" else "允许执行",
                onClick = { onComputerForegroundDecision(true) },
                enabled = enabled,
                modifier = Modifier.fillMaxWidth(),
            )
            ElloSecondaryButton(
                text = "拒绝",
                onClick = { onComputerForegroundDecision(false) },
                enabled = enabled,
                destructiveText = true,
                modifier = Modifier.fillMaxWidth(),
            )
        }

        InboxKind.MEMORY_CANDIDATE -> {
            if (memoryDraft.isEditing) {
                ElloPrimaryButton(
                    text = if (isSubmitting) "正在写入…" else "编辑后写入",
                    onClick = { onMemoryAction("edit_accept") },
                    enabled = enabled && memoryDraft.editedBody.isNotBlank(),
                    modifier = Modifier.fillMaxWidth(),
                )
                ElloSecondaryButton(
                    text = "取消编辑",
                    onClick = onCancelMemoryEdit,
                    enabled = !isSubmitting,
                    modifier = Modifier.fillMaxWidth(),
                )
            } else {
                ElloPrimaryButton(
                    text = if (isSubmitting) "正在写入…" else "批准写入记忆",
                    onClick = { onMemoryAction("accept") },
                    enabled = enabled,
                    modifier = Modifier.fillMaxWidth(),
                )
                ElloSecondaryButton(
                    text = "编辑后写入",
                    onClick = onStartMemoryEdit,
                    enabled = enabled,
                    modifier = Modifier.fillMaxWidth(),
                )
                ElloTextActionButton(
                    text = "忽略",
                    onClick = { onMemoryAction("reject") },
                    enabled = enabled,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                    modifier = Modifier.fillMaxWidth(),
                )
            }
        }

        InboxKind.FAIL -> {
            ElloPrimaryButton(
                text = if (isSubmitting) "正在重试…" else "重新尝试",
                onClick = { onFailDecision(true) },
                enabled = enabled,
                modifier = Modifier.fillMaxWidth(),
            )
            ElloSecondaryButton(
                text = "忽略并结束",
                onClick = { onFailDecision(false) },
                enabled = enabled,
                modifier = Modifier.fillMaxWidth(),
            )
        }

        InboxKind.UNKNOWN -> Unit
    }
}

/** Full-screen scrollable Unified Diff reader pushed from `11-deck-soul-diff` (`全屏对比`). */
@Composable
private fun FullScreenSoulDiffOverlay(
    card: DeckCardModel,
    soul: InboxSoulEditDetails,
    isOffline: Boolean,
    isSubmitting: Boolean,
    inlineNotice: String?,
    onClose: () -> Unit,
    onRefreshLatest: () -> Unit,
    onApprove: () -> Unit,
    onReject: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val elloColors = ElloTheme.colors
    val lines = remember(soul.unifiedDiff) { soul.unifiedDiff.lines() }
    val enabled = !isOffline && !isSubmitting && card.canSubmit

    Column(
        modifier = modifier
            .fillMaxSize()
            .background(elloColors.groupedPage)
            .statusBarsPadding()
            .navigationBarsPadding(),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .height(54.dp)
                .padding(horizontal = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                IconButton(onClick = onClose, modifier = Modifier.size(44.dp)) {
                    Icon(
                        imageVector = Icons.AutoMirrored.Rounded.ArrowBack,
                        contentDescription = "返回",
                        tint = MaterialTheme.colorScheme.onSurface,
                    )
                }
                Text(
                    text = "SOUL.md · ${soul.botName}",
                    style = MaterialTheme.typography.titleMedium,
                    color = MaterialTheme.colorScheme.onSurface,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            Row(
                verticalAlignment = Alignment.CenterVertically,
                modifier = Modifier.padding(end = 10.dp),
            ) {
                Text(
                    text = "+${soul.addedLines}",
                    style = ElloTheme.monospaceCodeStyle.copy(fontWeight = FontWeight.SemiBold),
                    color = elloColors.dotSuccess,
                )
                Text(
                    text = " / ",
                    style = ElloTheme.monospaceCodeStyle,
                    color = elloColors.textMuted,
                )
                Text(
                    text = "-${soul.removedLines}",
                    style = ElloTheme.monospaceCodeStyle.copy(fontWeight = FontWeight.SemiBold),
                    color = elloColors.dotError,
                )
            }
        }

        Column(
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth()
                .padding(horizontal = 16.dp, vertical = 6.dp)
                .clip(RoundedCornerShape(ElloRadii.ListGroup))
                .background(elloColors.surfaceGroup)
                .verticalScroll(rememberScrollState())
                .horizontalScroll(rememberScrollState())
                .padding(vertical = 10.dp),
        ) {
            lines.forEach { line ->
                val isAdd = line.startsWith('+') && !line.startsWith("+++")
                val isDel = line.startsWith('-') && !line.startsWith("---")
                val bg = when {
                    isAdd -> elloColors.diffAddBg
                    isDel -> elloColors.diffDelBg
                    else -> Color.Transparent
                }
                val fg = when {
                    isAdd -> elloColors.diffAddFg
                    isDel -> elloColors.diffDelFg
                    line.startsWith("@@") -> elloColors.textMuted
                    else -> MaterialTheme.colorScheme.onSurfaceVariant
                }
                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .background(bg)
                        .padding(horizontal = 14.dp, vertical = 2.dp),
                ) {
                    Text(
                        text = line.ifEmpty { " " },
                        style = ElloTheme.monospaceCodeStyle,
                        color = fg,
                        softWrap = false,
                    )
                }
            }
        }

        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 16.dp, vertical = 12.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            if (card.needsRefresh) {
                Text(
                    text = inlineNotice ?: "提案内容已更新，请核对最新内容后再确认",
                    style = MaterialTheme.typography.bodySmall,
                    color = elloColors.dotWarning,
                )
                ElloPrimaryButton(
                    text = if (isSubmitting) "正在刷新…" else "刷新最新内容",
                    onClick = onRefreshLatest,
                    enabled = !isOffline && !isSubmitting,
                    modifier = Modifier.fillMaxWidth(),
                )
            } else {
                if (!inlineNotice.isNullOrBlank()) {
                    Text(
                        text = inlineNotice,
                        style = MaterialTheme.typography.bodySmall,
                        color = elloColors.dotWarning,
                    )
                }
                ElloPrimaryButton(
                    text = if (isSubmitting) "正在提交…" else "批准修改",
                    onClick = onApprove,
                    enabled = enabled,
                    modifier = Modifier.fillMaxWidth(),
                )
                ElloSecondaryButton(
                    text = "拒绝",
                    onClick = onReject,
                    enabled = enabled,
                    destructiveText = true,
                    modifier = Modifier.fillMaxWidth(),
                )
            }
        }
    }
}

@Composable
private fun SettledReceiptInlineView(text: String) {
    val elloColors = ElloTheme.colors
    Box(
        modifier = Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 200.dp),
        contentAlignment = Alignment.Center,
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Icon(
                imageVector = Icons.Rounded.Check,
                contentDescription = null,
                tint = elloColors.dotSuccess,
                modifier = Modifier.size(20.dp),
            )
            Text(
                text = text,
                style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                color = elloColors.dotSuccess,
            )
        }
    }
}

@Composable
private fun MobileDeckEmptyState(
    calmState: CalmConnectionState,
    settledReceipt: DeckSettledReceipt?,
    onRetrySync: () -> Unit,
    onBack: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val elloColors = ElloTheme.colors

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
                .height(52.dp)
                .padding(horizontal = 8.dp),
        ) {
            IconButton(
                onClick = onBack,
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
        }

        if (calmState is CalmConnectionState.OfflineCached) {
            OfflineStatusBanner(
                onRetry = onRetrySync,
                message = ElloUiFormatters.offlineBannerMessage(calmState),
            )
        }

        Column(
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth()
                .padding(horizontal = 28.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
            verticalArrangement = Arrangement.Center,
        ) {
            Box(
                modifier = Modifier
                    .size(56.dp)
                    .clip(CircleShape)
                    .background(elloColors.surfaceGroup),
                contentAlignment = Alignment.Center,
            ) {
                Icon(
                    imageVector = Icons.Rounded.Check,
                    contentDescription = null,
                    tint = elloColors.dotSuccess,
                    modifier = Modifier.size(26.dp),
                )
            }
            Spacer(Modifier.height(16.dp))
            Text(
                text = settledReceipt?.text ?: "全部待处理已清零",
                style = MaterialTheme.typography.titleMedium,
                color = MaterialTheme.colorScheme.onSurface,
            )
            Spacer(Modifier.height(24.dp))
            ElloSecondaryButton(
                text = "返回此刻",
                onClick = onBack,
                modifier = Modifier.fillMaxWidth(0.62f),
            )
        }
    }
}

@Composable
private fun SourceChatLink(onClick: () -> Unit) {
    val elloColors = ElloTheme.colors
    Text(
        text = "原话 ↗",
        style = MaterialTheme.typography.labelLarge,
        color = elloColors.link,
        modifier = Modifier
            .clip(RoundedCornerShape(8.dp))
            .clickable(onClick = onClick)
            .padding(horizontal = 8.dp, vertical = 6.dp),
    )
}

private fun connectorMonochromeIcon(connectorId: String): ImageVector =
    when (connectorId.trim().lowercase(Locale.ROOT)) {
        "github" -> Icons.Outlined.AccountTree
        "linear" -> Icons.Outlined.Layers
        "slack" -> Icons.Outlined.Forum
        "google" -> Icons.Outlined.Cloud
        else -> Icons.Outlined.Link
    }
