package ai.ello.android.ui.chats

import ai.ello.android.core.database.BotEntity
import ai.ello.android.core.designsystem.BorderlessAvatar
import ai.ello.android.core.designsystem.BorderlessListGroup
import ai.ello.android.core.designsystem.BotAvatarResolver
import ai.ello.android.core.designsystem.ChatFloatingApprovalCard
import ai.ello.android.core.designsystem.ElloMotion
import ai.ello.android.core.designsystem.ElloTheme
import ai.ello.android.core.designsystem.FloatingPillComposer
import ai.ello.android.core.designsystem.HairlineIndents
import ai.ello.android.core.designsystem.IndentedHairlineDivider
import ai.ello.android.core.designsystem.OfflineStatusBanner
import ai.ello.android.core.designsystem.SessionSwitcherBottomSheet
import ai.ello.android.core.designsystem.StatusDot
import ai.ello.android.core.designsystem.StatusDotKind
import ai.ello.android.core.designsystem.ToolCallDetailSheet
import ai.ello.android.core.designsystem.rememberReducedMotionEnabled
import ai.ello.android.core.model.CalmConnectionState
import ai.ello.android.core.model.InboxItemView
import ai.ello.android.core.model.InboxKind
import ai.ello.android.core.model.ParsedImageAttachment
import ai.ello.android.core.model.ParsedToolCallStep
import ai.ello.android.ui.common.ElloMediaSupport
import ai.ello.android.ui.common.ElloUiFormatters
import ai.ello.android.ui.common.rememberDownsampledImageBitmap
import ai.ello.android.ui.voice.SpeechCapability
import ai.ello.android.ui.voice.VoiceSpeechSupport
import android.app.Activity
import android.speech.RecognizerIntent
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.PickVisualMediaRequest
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.rounded.ArrowBack
import androidx.compose.material.icons.rounded.Check
import androidx.compose.material.icons.rounded.Checklist
import androidx.compose.material.icons.rounded.ChevronRight
import androidx.compose.material.icons.rounded.Close
import androidx.compose.material.icons.rounded.KeyboardArrowDown
import androidx.compose.material.icons.rounded.Refresh
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.hilt.navigation.compose.hiltViewModel
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.mikepenz.markdown.m3.Markdown
import com.mikepenz.markdown.m3.markdownColor
import com.mikepenz.markdown.m3.markdownTypography
import kotlinx.coroutines.launch
import java.util.Locale

private data class ActiveToolSheetPayload(
    val title: String,
    val thinking: String,
    val steps: List<ParsedToolCallStep>,
)

/**
 * Single-Bot pure conversation stream (`05-chat-stream`), in-chat floating approval card
 * (`06-chat-floating-approval`), monochrome session & delegation switcher (`07-session-switcher-sheet`),
 * and Paseo `60% / 95%` `ToolCallDetailSheet`.
 */
@Composable
fun ChatSessionScreen(
    botId: String,
    botName: String,
    onBack: () -> Unit,
    onRetrySync: () -> Unit,
    onOpenDeck: () -> Unit,
    onOpenBotTasks: (botId: String) -> Unit,
    modifier: Modifier = Modifier,
    initialSessionId: String? = null,
    aroundSeq: Long? = null,
    initialDraft: String? = null,
    viewModel: ChatSessionViewModel = hiltViewModel(),
) {
    LaunchedEffect(botId, botName, initialSessionId, aroundSeq, initialDraft) {
        viewModel.bind(
            botId = botId,
            botName = botName,
            initialSessionId = initialSessionId,
            aroundSeq = aroundSeq,
            initialDraft = initialDraft,
        )
    }

    val state by viewModel.uiState.collectAsStateWithLifecycle()
    val bots by viewModel.availableBots.collectAsStateWithLifecycle()
    val elloColors = ElloTheme.colors
    val context = LocalContext.current
    val clipboard = LocalClipboardManager.current
    val reducedMotion = rememberReducedMotionEnabled()
    val listState = rememberLazyListState()
    val coroutineScope = rememberCoroutineScope()

    var activeToolSheet by remember { mutableStateOf<ActiveToolSheetPayload?>(null) }
    var showSessionSwitcher by remember { mutableStateOf(false) }

    val speechLauncher = rememberLauncherForActivityResult(
        contract = ActivityResultContracts.StartActivityForResult(),
    ) { result ->
        if (result.resultCode == Activity.RESULT_OK) {
            val matches = result.data?.getStringArrayListExtra(RecognizerIntent.EXTRA_RESULTS)
            val transcript = matches?.firstOrNull().orEmpty()
            if (transcript.isNotBlank()) {
                viewModel.appendVoiceTranscript(transcript)
            }
        }
    }

    val imagePicker = rememberLauncherForActivityResult(
        contract = ActivityResultContracts.PickVisualMedia(),
    ) { uri ->
        if (uri != null) {
            coroutineScope.launch {
                val loaded = ElloMediaSupport.readBoundedUriImage(
                    context = context,
                    uri = uri,
                    fallbackPrefix = "img",
                )
                if (loaded != null) {
                    viewModel.addStagedImage(loaded.filename, loaded.contentType, loaded.bytes)
                }
            }
        }
    }

    val activeMentionFilter = remember(state.composerText) {
        val lastAt = state.composerText.lastIndexOf('@')
        if (lastAt >= 0 && !state.composerText.substring(lastAt + 1).contains(' ')) {
            state.composerText.substring(lastAt + 1).lowercase(Locale.ROOT)
        } else {
            null
        }
    }
    val mentionCandidates = remember(activeMentionFilter, bots) {
        if (activeMentionFilter == null) {
            emptyList()
        } else {
            bots.filter { it.name.removePrefix("@").lowercase(Locale.ROOT).contains(activeMentionFilter) }.take(5)
        }
    }

    val currentBot = remember(state.botId, bots) {
        bots.firstOrNull { it.id == state.botId }
    }

    val hasLiveStreamBlock = state.streamingText.isNotEmpty() ||
        state.streamingThinking.isNotEmpty() ||
        state.streamingTools.isNotEmpty()

    // Anchor scroll when deep-linked via `查看原话 ↗` (`around_seq`), else follow latest messages
    LaunchedEffect(state.messages.size, state.anchorSeq) {
        val targetSeq = state.anchorSeq
        if (targetSeq != null && targetSeq > 0L && state.messages.isNotEmpty()) {
            val idx = state.messages.indexOfFirst { it.seq >= targetSeq }
            if (idx >= 0) {
                listState.scrollToItem(idx)
                return@LaunchedEffect
            }
        }
        val total = state.messages.size + state.sessionReceipts.size + state.failedMessages.size +
            if (hasLiveStreamBlock) 1 else 0
        if (total > 0) {
            listState.animateScrollToItem(total - 1)
        }
    }

    LaunchedEffect(state.streamingText.length) {
        if (hasLiveStreamBlock) {
            val total = state.messages.size + state.sessionReceipts.size + state.failedMessages.size + 1
            if (total > 0) {
                listState.animateScrollToItem(total - 1)
            }
        }
    }

    Column(
        modifier = modifier
            .fillMaxSize()
            .background(elloColors.chatCanvas)
            .imePadding()
            .navigationBarsPadding(),
    ) {
        // Transparent borderless top bar: Back + 34dp Avatar + pure Bot name + running dot + `主会话 ⌄` + tasks icon
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .height(54.dp)
                .padding(horizontal = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                modifier = Modifier.weight(1f),
            ) {
                IconButton(onClick = onBack, modifier = Modifier.size(44.dp)) {
                    Icon(
                        imageVector = Icons.AutoMirrored.Rounded.ArrowBack,
                        contentDescription = "返回",
                        tint = MaterialTheme.colorScheme.onSurface,
                    )
                }
                BorderlessAvatar(
                    name = state.botName,
                    avatarRef = currentBot?.avatarRef,
                    size = 34.dp,
                )
                Spacer(Modifier.width(10.dp))
                Text(
                    text = state.botName.removePrefix("@"),
                    style = MaterialTheme.typography.titleMedium,
                    color = MaterialTheme.colorScheme.onSurface,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                if (state.isRunning) {
                    Spacer(Modifier.width(7.dp))
                    StatusDot(kind = StatusDotKind.RUNNING)
                }
            }

            Row(verticalAlignment = Alignment.CenterVertically) {
                Row(
                    modifier = Modifier
                        .height(44.dp)
                        .clip(RoundedCornerShape(10.dp))
                        .clickable {
                            viewModel.refreshSessionSwitcher()
                            showSessionSwitcher = true
                        }
                        .padding(horizontal = 8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(
                        text = state.currentSessionLabel,
                        style = MaterialTheme.typography.bodyMedium,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.widthIn(max = 96.dp),
                    )
                    Icon(
                        imageVector = Icons.Rounded.KeyboardArrowDown,
                        contentDescription = "切换会话",
                        tint = MaterialTheme.colorScheme.onSurfaceVariant,
                        modifier = Modifier.size(16.dp),
                    )
                }

                Box(
                    modifier = Modifier
                        .size(44.dp)
                        .clip(CircleShape)
                        .clickable { onOpenBotTasks(state.botId) },
                    contentAlignment = Alignment.Center,
                ) {
                    Icon(
                        imageVector = Icons.Rounded.Checklist,
                        contentDescription = "Bot 任务清单",
                        tint = MaterialTheme.colorScheme.onSurface,
                        modifier = Modifier.size(21.dp),
                    )
                    if (state.hasBotNeedsYouTasks) {
                        StatusDot(
                            kind = StatusDotKind.WARNING,
                            size = 6.dp,
                            modifier = Modifier
                                .align(Alignment.TopEnd)
                                .padding(top = 10.dp, end = 9.dp),
                        )
                    }
                }
            }
        }

        val calm = state.calmConnectionState
        if (calm is CalmConnectionState.OfflineCached) {
            OfflineStatusBanner(
                onRetry = onRetrySync,
                message = ElloUiFormatters.offlineBannerMessage(calm),
            )
        }

        state.errorBanner?.let { errText ->
            BorderlessListGroup(
                containerColor = elloColors.insetSurface,
                contentPadding = PaddingValues(horizontal = 14.dp, vertical = 10.dp),
                modifier = Modifier.padding(horizontal = 16.dp, vertical = 4.dp),
            ) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.weight(1f)) {
                        StatusDot(kind = StatusDotKind.ERROR)
                        Spacer(Modifier.width(8.dp))
                        Text(
                            text = errText,
                            style = MaterialTheme.typography.bodySmall,
                            color = MaterialTheme.colorScheme.onSurface,
                        )
                    }
                    IconButton(onClick = viewModel::clearErrorBanner, modifier = Modifier.size(30.dp)) {
                        Icon(
                            imageVector = Icons.Rounded.Close,
                            contentDescription = "关闭提示",
                            tint = elloColors.textMuted,
                            modifier = Modifier.size(15.dp),
                        )
                    }
                }
            }
        }

        // Message stream + soft bottom gradient fade above floating composer/approval card
        Box(
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth(),
        ) {
            LazyColumn(
                state = listState,
                modifier = Modifier.fillMaxSize(),
                contentPadding = PaddingValues(horizontal = 16.dp, vertical = 14.dp),
                verticalArrangement = Arrangement.spacedBy(16.dp),
            ) {
                if (
                    state.messages.isEmpty() &&
                    state.sessionReceipts.isEmpty() &&
                    state.failedMessages.isEmpty() &&
                    !hasLiveStreamBlock &&
                    !state.isLoading
                ) {
                    item(key = "empty") {
                        Column(
                            modifier = Modifier
                                .fillMaxWidth()
                                .padding(top = 76.dp),
                            horizontalAlignment = Alignment.CenterHorizontally,
                            verticalArrangement = Arrangement.spacedBy(10.dp),
                        ) {
                            BorderlessAvatar(
                                name = state.botName,
                                avatarRef = currentBot?.avatarRef,
                                size = 48.dp,
                            )
                            Text(
                                text = state.botName.removePrefix("@"),
                                style = MaterialTheme.typography.titleMedium,
                                color = MaterialTheme.colorScheme.onSurface,
                            )
                            val roleText = currentBot?.role.orEmpty()
                            if (roleText.isNotBlank()) {
                                Text(
                                    text = roleText,
                                    style = MaterialTheme.typography.bodyMedium,
                                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                                )
                            }
                        }
                    }
                }

                items(items = state.messages, key = { it.id }) { msg ->
                    when {
                        msg.isNeedsYouAnchor -> {
                            NeedsYouChatAnchorBar(
                                title = msg.markdownText,
                                onClick = {
                                    if (state.deferredApproval != null) {
                                        viewModel.reopenDeferredApproval()
                                    } else {
                                        onOpenDeck()
                                    }
                                },
                            )
                        }

                        msg.isUser -> UserMessageBubble(
                            text = msg.markdownText,
                            images = msg.images,
                            onLongCopy = {
                                if (msg.markdownText.isNotBlank()) {
                                    clipboard.setText(AnnotatedString(msg.markdownText))
                                }
                            },
                        )

                        else -> AssistantMessageBlock(
                            markdown = msg.markdownText,
                            processSummary = msg.processSummary,
                            thinkingText = msg.thinkingText,
                            toolSteps = msg.toolTraces,
                            showStreamingCursor = false,
                            onLongCopy = {
                                if (msg.markdownText.isNotBlank()) {
                                    clipboard.setText(AnnotatedString(msg.markdownText))
                                }
                            },
                            onOpenToolSheet = { summary, thinking, steps ->
                                activeToolSheet = ActiveToolSheetPayload(summary, thinking, steps)
                            },
                        )
                    }
                }

                items(items = state.sessionReceipts, key = { it.id }) { receipt ->
                    ApprovalReceiptLine(receipt = receipt)
                }

                items(items = state.failedMessages, key = { it.id }) { failed ->
                    FailedUserMessageRow(
                        failed = failed,
                        onRetry = { viewModel.retryFailedMessage(failed.id) },
                    )
                }

                if (hasLiveStreamBlock) {
                    item(key = "live_streaming_block") {
                        val liveSteps = remember(state.streamingTools) {
                            state.streamingTools.map { t ->
                                ParsedToolCallStep(
                                    callId = t.callId,
                                    toolName = t.toolName,
                                    actionTitle = t.summary.ifBlank { t.toolName },
                                    argumentsJson = t.argumentsJson,
                                    output = t.output,
                                    finished = t.finished,
                                    isError = t.isError,
                                )
                            }
                        }
                        val liveSummary = when {
                            liveSteps.isNotEmpty() -> "正在执行 ${liveSteps.size} 项步骤"
                            state.streamingThinking.isNotBlank() -> "正在思考…"
                            else -> ""
                        }
                        AssistantMessageBlock(
                            markdown = state.streamingText,
                            processSummary = liveSummary,
                            thinkingText = state.streamingThinking,
                            toolSteps = liveSteps,
                            showStreamingCursor = state.isRunning,
                            onLongCopy = {
                                if (state.streamingText.isNotBlank()) {
                                    clipboard.setText(AnnotatedString(state.streamingText))
                                }
                            },
                            onOpenToolSheet = { summary, thinking, steps ->
                                activeToolSheet = ActiveToolSheetPayload(summary, thinking, steps)
                            },
                        )
                    }
                }
            }

            // Soft bottom fade so chat messages melt cleanly into the floating bar
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .height(22.dp)
                    .align(Alignment.BottomCenter)
                    .background(
                        Brush.verticalGradient(
                            colors = listOf(Color.Transparent, elloColors.chatCanvas),
                        ),
                    ),
            )
        }

        // 06-chat-floating-approval: smoothly slides up 24dp card and auto-hides FloatingPillComposer
        val floatingApproval = state.activeFloatingApproval
        var renderedApproval by remember { mutableStateOf<InboxItemView?>(null) }
        if (floatingApproval != null) {
            renderedApproval = floatingApproval
        }
        AnimatedVisibility(
            visible = floatingApproval != null,
            enter = if (reducedMotion) {
                fadeIn(tween(ElloMotion.ReducedMotionFadeMillis))
            } else {
                slideInVertically(
                    animationSpec = tween(ElloMotion.SheetEnterMillis, easing = ElloMotion.SheetEasing),
                    initialOffsetY = { it / 2 },
                ) + fadeIn(tween(ElloMotion.SheetEnterMillis))
            },
            exit = if (reducedMotion) {
                fadeOut(tween(ElloMotion.ReducedMotionFadeMillis))
            } else {
                slideOutVertically(
                    animationSpec = tween(ElloMotion.SheetExitMillis, easing = ElloMotion.SheetEasing),
                    targetOffsetY = { it / 2 },
                ) + fadeOut(tween(ElloMotion.SheetExitMillis))
            },
        ) {
            val cardItem = floatingApproval ?: renderedApproval
            if (cardItem != null) {
                ChatFloatingApprovalCard(
                    item = cardItem,
                    onAllowOnce = { viewModel.resolveFloatingApproval(allow = true, rememberScope = "once") },
                    onAllowSession = if (cardItem.kind == InboxKind.CMD) {
                        { viewModel.resolveFloatingApproval(allow = true, rememberScope = "session") }
                    } else {
                        null
                    },
                    onDeny = { viewModel.resolveFloatingApproval(allow = false, rememberScope = "once") },
                    onDeferLater = viewModel::deferFloatingApproval,
                    enabled = !state.isOffline && floatingApproval != null,
                    isSubmitting = state.floatingApprovalSubmitting,
                    needsRefresh = state.floatingApprovalNeedsRefresh,
                    onRefreshLatest = viewModel::refreshFloatingApproval,
                )
            }
        }

        // Composer section — strictly hidden while floating approval card is expanded!
        if (floatingApproval == null) {
            state.deferredApproval?.let { deferred ->
                NeedsYouChatAnchorBar(
                    title = deferred.title.ifBlank { "命令执行审批待确认" },
                    onClick = viewModel::reopenDeferredApproval,
                    modifier = Modifier.padding(horizontal = 16.dp, vertical = 4.dp),
                )
            }

            AnimatedVisibility(visible = mentionCandidates.isNotEmpty()) {
                MentionSuggestionBar(
                    bots = mentionCandidates,
                    onSelect = { viewModel.appendMention(it.name) },
                )
            }

            if (state.stagedImages.isNotEmpty()) {
                StagedImageRow(
                    images = state.stagedImages,
                    onRemove = viewModel::removeStagedImage,
                )
            }

            FloatingPillComposer(
                value = state.composerText,
                onValueChange = viewModel::updateComposerText,
                onSend = viewModel::sendMessage,
                placeholder = if (state.isOffline) "离线只读状态" else "发消息给 ${state.botName}...",
                enabled = !state.isOffline,
                hasAttachment = state.stagedImages.isNotEmpty(),
                isRunning = state.isRunning,
                onAddAttachment = {
                    imagePicker.launch(PickVisualMediaRequest(ActivityResultContracts.PickVisualMedia.ImageOnly))
                },
                onStartVoice = {
                    when (VoiceSpeechSupport.detectCapability(context)) {
                        SpeechCapability.LIVE_RECOGNIZER,
                        SpeechCapability.INTENT_FALLBACK,
                        -> {
                            val intent = VoiceSpeechSupport.buildRecognizerIntent()
                            if (intent.resolveActivity(context.packageManager) != null) {
                                runCatching { speechLauncher.launch(intent) }
                                    .onFailure { viewModel.reportVoiceUnavailable() }
                            } else {
                                viewModel.reportVoiceUnavailable()
                            }
                        }
                        SpeechCapability.UNAVAILABLE -> viewModel.reportVoiceUnavailable()
                    }
                },
                onStopGeneration = viewModel::stopGeneration,
                modifier = Modifier.padding(horizontal = 16.dp, vertical = 10.dp),
            )
        }
    }

    if (showSessionSwitcher) {
        SessionSwitcherBottomSheet(
            botName = state.botName,
            botAvatarRef = currentBot?.avatarRef,
            homeSessions = state.sessionSwitcher.homeSessions,
            delegatedSessions = state.sessionSwitcher.delegatedSessions,
            recentSessions = state.sessionSwitcher.recentSessions,
            onSelectSession = { sid ->
                showSessionSwitcher = false
                viewModel.switchSession(sid)
            },
            onCreateNewSession = {
                showSessionSwitcher = false
                viewModel.createNewSession()
            },
            onDismiss = { showSessionSwitcher = false },
        )
    }

    activeToolSheet?.let { sheet ->
        ToolCallDetailSheet(
            summaryTitle = sheet.title,
            steps = sheet.steps,
            thinkingSummary = sheet.thinking,
            onDismiss = { activeToolSheet = null },
        )
    }
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun UserMessageBubble(
    text: String,
    images: List<ParsedImageAttachment>,
    onLongCopy: () -> Unit,
) {
    val elloColors = ElloTheme.colors
    Column(
        modifier = Modifier.fillMaxWidth(),
        horizontalAlignment = Alignment.End,
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        if (images.isNotEmpty()) {
            Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                images.take(3).forEach { img ->
                    val bitmap = rememberDownsampledImageBitmap(
                        cacheKey = img.imageUrl,
                        maxDimensionPx = 384,
                    ) {
                        BotAvatarResolver.decodeSafeRasterDataUrl(img.imageUrl)
                    }
                    if (bitmap != null) {
                        Image(
                            bitmap = bitmap,
                            contentDescription = img.filename ?: "图片",
                            contentScale = ContentScale.Crop,
                            modifier = Modifier
                                .size(96.dp)
                                .clip(RoundedCornerShape(14.dp)),
                        )
                    }
                }
            }
        }
        if (text.isNotBlank()) {
            Surface(
                shape = RoundedCornerShape(18.dp),
                color = elloColors.chatUserBg,
                border = BorderStroke(0.5.dp, elloColors.hairline),
                tonalElevation = 0.dp,
                shadowElevation = 0.dp,
                modifier = Modifier
                    .widthIn(max = 304.dp)
                    .combinedClickable(onClick = {}, onLongClick = onLongCopy),
            ) {
                Text(
                    text = text,
                    style = MaterialTheme.typography.bodyLarge,
                    color = MaterialTheme.colorScheme.onSurface,
                    modifier = Modifier.padding(horizontal = 14.dp, vertical = 10.dp),
                )
            }
        }
    }
}

@Composable
private fun FailedUserMessageRow(
    failed: FailedOutgoingMessage,
    onRetry: () -> Unit,
) {
    val elloColors = ElloTheme.colors
    Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.End,
        verticalAlignment = Alignment.CenterVertically,
    ) {
        IconButton(
            onClick = onRetry,
            modifier = Modifier.size(36.dp),
        ) {
            Icon(
                imageVector = Icons.Rounded.Refresh,
                contentDescription = "重发消息",
                tint = elloColors.dotError,
                modifier = Modifier.size(18.dp),
            )
        }
        Spacer(Modifier.width(4.dp))
        Surface(
            shape = RoundedCornerShape(18.dp),
            color = elloColors.chatUserBg,
            border = BorderStroke(0.5.dp, elloColors.dotError.copy(alpha = 0.45f)),
            tonalElevation = 0.dp,
            shadowElevation = 0.dp,
            modifier = Modifier.widthIn(max = 270.dp),
        ) {
            Text(
                text = failed.text,
                style = MaterialTheme.typography.bodyLarge,
                color = MaterialTheme.colorScheme.onSurface,
                modifier = Modifier.padding(horizontal = 14.dp, vertical = 10.dp),
            )
        }
    }
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun AssistantMessageBlock(
    markdown: String,
    processSummary: String,
    thinkingText: String,
    toolSteps: List<ParsedToolCallStep>,
    showStreamingCursor: Boolean,
    onLongCopy: () -> Unit,
    onOpenToolSheet: (summary: String, thinking: String, steps: List<ParsedToolCallStep>) -> Unit,
) {
    val elloColors = ElloTheme.colors
    val reducedMotion = rememberReducedMotionEnabled()
    val hasProcess = processSummary.isNotBlank() || thinkingText.isNotBlank() || toolSteps.isNotEmpty()
    val totalDurationLabel = remember(toolSteps) {
        val sum = toolSteps.mapNotNull { it.durationSeconds }.takeIf { it.isNotEmpty() }?.sum()
        sum?.let { String.format(Locale.US, "%.1fs", it) }
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .combinedClickable(onClick = {}, onLongClick = onLongCopy),
    ) {
        if (hasProcess) {
            val label = processSummary.ifBlank {
                if (toolSteps.isNotEmpty()) "执行了 ${toolSteps.size} 项操作" else "已思考"
            }
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(8.dp))
                    .clickable { onOpenToolSheet(label, thinkingText, toolSteps) }
                    .padding(vertical = 4.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    modifier = Modifier.weight(1f),
                ) {
                    Box(
                        modifier = Modifier.width(24.dp),
                        contentAlignment = Alignment.CenterStart,
                    ) {
                        Icon(
                            imageVector = Icons.Rounded.ChevronRight,
                            contentDescription = "查看过程详情",
                            tint = elloColors.textMuted,
                            modifier = Modifier.size(16.dp),
                        )
                    }
                    Text(
                        text = label,
                        style = MaterialTheme.typography.bodyMedium,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
                if (totalDurationLabel != null) {
                    Spacer(Modifier.width(8.dp))
                    Text(
                        text = totalDurationLabel,
                        style = MaterialTheme.typography.bodySmall,
                        color = elloColors.textMuted,
                    )
                }
            }
            if (markdown.isNotBlank()) {
                Spacer(Modifier.height(8.dp))
            }
        }

        if (markdown.isNotBlank()) {
            Markdown(
                content = markdown,
                colors = markdownColor(
                    text = elloColors.chatText,
                    codeText = MaterialTheme.colorScheme.onSurface,
                    inlineCodeText = MaterialTheme.colorScheme.onSurface,
                    linkText = elloColors.link,
                    codeBackground = elloColors.codeWellBg,
                    inlineCodeBackground = elloColors.translucentFill,
                    dividerColor = elloColors.hairline,
                ),
                typography = markdownTypography(
                    text = MaterialTheme.typography.bodyLarge,
                    paragraph = MaterialTheme.typography.bodyLarge,
                    code = ElloTheme.monospaceCodeStyle,
                    inlineCode = ElloTheme.monospaceCodeStyle,
                ),
                modifier = Modifier.fillMaxWidth(),
            )
        }

        if (showStreamingCursor) {
            val cursorAlpha = if (reducedMotion) {
                1f
            } else {
                val transition = rememberInfiniteTransition(label = "stream_cursor")
                val anim by transition.animateFloat(
                    initialValue = 1f,
                    targetValue = 0.25f,
                    animationSpec = infiniteRepeatable(tween(550), RepeatMode.Reverse),
                    label = "stream_cursor_alpha",
                )
                anim
            }
            Spacer(Modifier.height(4.dp))
            Box(
                modifier = Modifier
                    .width(2.5.dp)
                    .height(18.dp)
                    .alpha(cursorAlpha)
                    .clip(RoundedCornerShape(1.5.dp))
                    .background(elloColors.dotRunning),
            )
        }
    }
}

@Composable
private fun ApprovalReceiptLine(receipt: ChatApprovalReceipt) {
    val elloColors = ElloTheme.colors
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .padding(vertical = 2.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Icon(
            imageVector = if (receipt.isPositive) Icons.Rounded.Check else Icons.Rounded.Close,
            contentDescription = null,
            tint = if (receipt.isPositive) elloColors.dotSuccess else elloColors.dotError,
            modifier = Modifier.size(16.dp),
        )
        Spacer(Modifier.width(8.dp))
        Text(
            text = receipt.text,
            style = MaterialTheme.typography.bodyMedium,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

@Composable
private fun NeedsYouChatAnchorBar(
    title: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val elloColors = ElloTheme.colors
    Row(
        modifier = modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(14.dp))
            .background(elloColors.insetSurface)
            .clickable(onClick = onClick)
            .padding(horizontal = 14.dp, vertical = 12.dp),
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
                text = "需要你",
                style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                color = elloColors.dotWarning,
            )
            Spacer(Modifier.width(8.dp))
            Text(
                text = title,
                style = MaterialTheme.typography.titleSmall,
                color = MaterialTheme.colorScheme.onSurface,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
        Spacer(Modifier.width(8.dp))
        Icon(
            imageVector = Icons.Rounded.ChevronRight,
            contentDescription = "处理待拍板项",
            tint = elloColors.textMuted,
            modifier = Modifier.size(18.dp),
        )
    }
}

@Composable
private fun StagedImageRow(
    images: List<StagedComposerImage>,
    onRemove: (String) -> Unit,
) {
    LazyRow(
        contentPadding = PaddingValues(horizontal = 16.dp, vertical = 4.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        items(images, key = { it.id }) { img ->
            val bitmap = rememberDownsampledImageBitmap(
                cacheKey = img.id,
                maxDimensionPx = 224,
            ) {
                img.rawBytes
            }
            Box(modifier = Modifier.size(56.dp)) {
                if (bitmap != null) {
                    Image(
                        bitmap = bitmap,
                        contentDescription = img.filename,
                        contentScale = ContentScale.Crop,
                        modifier = Modifier
                            .fillMaxSize()
                            .clip(RoundedCornerShape(10.dp)),
                    )
                }
                Box(
                    modifier = Modifier
                        .size(20.dp)
                        .align(Alignment.TopEnd)
                        .clip(CircleShape)
                        .background(Color(0xB80A0A0B))
                        .clickable { onRemove(img.id) },
                    contentAlignment = Alignment.Center,
                ) {
                    Icon(
                        imageVector = Icons.Rounded.Close,
                        contentDescription = "移除图片",
                        tint = Color.White,
                        modifier = Modifier.size(13.dp),
                    )
                }
            }
        }
    }
}

@Composable
private fun MentionSuggestionBar(
    bots: List<BotEntity>,
    onSelect: (BotEntity) -> Unit,
) {
    BorderlessListGroup(
        containerColor = ElloTheme.colors.surfaceFloating,
        modifier = Modifier.padding(horizontal = 16.dp, vertical = 4.dp),
    ) {
        bots.forEachIndexed { idx, bot ->
            if (idx > 0) {
                IndentedHairlineDivider(startIndent = HairlineIndents.KeyValue)
            }
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clickable { onSelect(bot) }
                    .padding(horizontal = 14.dp, vertical = 10.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Text(
                    text = bot.name.removePrefix("@"),
                    style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                    color = MaterialTheme.colorScheme.onSurface,
                )
                Text(
                    text = bot.role,
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }
    }
}
