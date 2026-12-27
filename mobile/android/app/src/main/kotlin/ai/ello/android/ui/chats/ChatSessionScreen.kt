package ai.ello.android.ui.chats

import ai.ello.android.core.database.BotEntity
import ai.ello.android.core.designsystem.BorderlessAvatar
import ai.ello.android.core.designsystem.BorderlessListGroup
import ai.ello.android.core.designsystem.ElloTheme
import ai.ello.android.core.designsystem.FloatingPillComposer
import ai.ello.android.core.designsystem.HairlineIndents
import ai.ello.android.core.designsystem.IndentedHairlineDivider
import ai.ello.android.core.designsystem.OfflineStatusBanner
import ai.ello.android.core.designsystem.StatusDot
import ai.ello.android.core.designsystem.StatusDotKind
import ai.ello.android.core.designsystem.ToolCallDetailSheet
import ai.ello.android.core.model.ParsedToolCallStep
import android.app.Activity
import android.content.Intent
import android.speech.RecognizerIntent
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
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
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.rounded.ArrowBack
import androidx.compose.material.icons.rounded.ChevronRight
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
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.hilt.navigation.compose.hiltViewModel
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.mikepenz.markdown.m3.Markdown
import com.mikepenz.markdown.m3.markdownColor
import com.mikepenz.markdown.m3.markdownTypography

private data class ActiveToolSheetPayload(
    val title: String,
    val thinking: String,
    val steps: List<ParsedToolCallStep>,
)

/**
 * Single-Bot pure conversation stream (`ChatSessionScreen`) using `chatCanvas` background,
 * borderless top bar, Paseo `60%/95%` `ToolCallDetailSheet`, and `56.dp` `FloatingPillComposer`.
 */
@Composable
fun ChatSessionScreen(
    botId: String,
    botName: String,
    onBack: () -> Unit,
    onRetrySync: () -> Unit,
    modifier: Modifier = Modifier,
    viewModel: ChatSessionViewModel = hiltViewModel(),
) {
    LaunchedEffect(botId, botName) {
        viewModel.bind(botId, botName)
    }

    val state by viewModel.uiState.collectAsStateWithLifecycle()
    val bots by viewModel.availableBots.collectAsStateWithLifecycle()
    val elloColors = ElloTheme.colors
    val context = LocalContext.current
    val listState = rememberLazyListState()
    var activeToolSheet by remember { mutableStateOf<ActiveToolSheetPayload?>(null) }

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

    val activeMentionFilter = remember(state.composerText) {
        val lastAt = state.composerText.lastIndexOf('@')
        if (lastAt >= 0 && !state.composerText.substring(lastAt + 1).contains(' ')) {
            state.composerText.substring(lastAt + 1).lowercase()
        } else {
            null
        }
    }
    val mentionCandidates = remember(activeMentionFilter, bots) {
        if (activeMentionFilter == null) {
            emptyList()
        } else {
            bots.filter { it.name.removePrefix("@").lowercase().contains(activeMentionFilter) }.take(5)
        }
    }

    val currentBot = remember(state.botId, bots) {
        bots.firstOrNull { it.id == state.botId }
    }

    val hasLiveStreamBlock = state.streamingText.isNotEmpty() ||
        state.streamingThinking.isNotEmpty() ||
        state.streamingTools.isNotEmpty()

    LaunchedEffect(state.messages.size, state.streamingText.length) {
        val total = state.messages.size + if (hasLiveStreamBlock) 1 else 0
        if (total > 0) {
            listState.animateScrollToItem(total - 1)
        }
    }

    Column(
        modifier = modifier
            .fillMaxSize()
            .background(elloColors.chatCanvas)
            .imePadding()
            .navigationBarsPadding(),
    ) {
        // Transparent borderless top bar: Back + 34dp BorderlessAvatar + pure Bot name + running dot
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .height(54.dp)
                .padding(horizontal = 8.dp),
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
                    statusDot = if (state.isRunning) StatusDotKind.RUNNING else null,
                    statusRingColor = elloColors.chatCanvas,
                )
                Spacer(Modifier.width(10.dp))
                Text(
                    text = state.botName.removePrefix("@"),
                    style = MaterialTheme.typography.titleMedium,
                    color = MaterialTheme.colorScheme.onSurface,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }

        if (state.isOffline) {
            OfflineStatusBanner(onRetry = onRetrySync)
        }

        state.errorBanner?.let { errText ->
            BorderlessListGroup(
                containerColor = elloColors.insetSurface,
                contentPadding = PaddingValues(horizontal = 14.dp, vertical = 10.dp),
                modifier = Modifier.padding(horizontal = 16.dp, vertical = 4.dp),
            ) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    StatusDot(kind = StatusDotKind.ERROR)
                    Spacer(Modifier.width(8.dp))
                    Text(
                        text = errText,
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurface,
                    )
                }
            }
        }

        LazyColumn(
            state = listState,
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth(),
            contentPadding = PaddingValues(horizontal = 16.dp, vertical = 14.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            if (state.messages.isEmpty() && !hasLiveStreamBlock && !state.isLoading) {
                item(key = "empty") {
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .padding(top = 72.dp),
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
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .padding(vertical = 4.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            StatusDot(kind = StatusDotKind.WARNING)
                            Spacer(Modifier.width(8.dp))
                            Text(
                                text = "需要你 · ${msg.markdownText}",
                                style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                                color = MaterialTheme.colorScheme.onSurface,
                            )
                        }
                    }

                    msg.isUser -> UserMessageBubble(text = msg.markdownText)

                    else -> AssistantMessageBlock(
                        markdown = msg.markdownText,
                        processSummary = msg.processSummary,
                        thinkingText = msg.thinkingText,
                        toolSteps = msg.toolTraces,
                        onOpenToolSheet = { summary, thinking, steps ->
                            activeToolSheet = ActiveToolSheetPayload(summary, thinking, steps)
                        },
                    )
                }
            }

            if (hasLiveStreamBlock) {
                item(key = "live_streaming_block") {
                    val liveSteps = remember(state.streamingTools) {
                        state.streamingTools.map { t ->
                            ParsedToolCallStep(
                                callId = t.callId,
                                toolName = t.toolName,
                                actionTitle = t.summary.ifBlank { t.toolName },
                                output = t.output,
                                finished = t.finished,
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
                        onOpenToolSheet = { summary, thinking, steps ->
                            activeToolSheet = ActiveToolSheetPayload(summary, thinking, steps)
                        },
                    )
                }
            }
        }

        AnimatedVisibility(visible = mentionCandidates.isNotEmpty()) {
            MentionSuggestionBar(
                bots = mentionCandidates,
                onSelect = { viewModel.appendMention(it.name) },
            )
        }

        FloatingPillComposer(
            value = state.composerText,
            onValueChange = viewModel::updateComposerText,
            onSend = viewModel::sendMessage,
            placeholder = if (state.isOffline) "离线只读状态" else "发消息…",
            enabled = !state.isOffline,
            isRunning = state.isRunning,
            onStartVoice = {
                val intent = Intent(RecognizerIntent.ACTION_RECOGNIZE_SPEECH).apply {
                    putExtra(RecognizerIntent.EXTRA_LANGUAGE_MODEL, RecognizerIntent.LANGUAGE_MODEL_FREE_FORM)
                }
                if (intent.resolveActivity(context.packageManager) != null) {
                    runCatching { speechLauncher.launch(intent) }
                } else {
                    viewModel.reportVoiceUnavailable()
                }
            },
            onStopGeneration = viewModel::stopGeneration,
            modifier = Modifier.padding(horizontal = 16.dp, vertical = 10.dp),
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

@Composable
private fun UserMessageBubble(text: String) {
    val elloColors = ElloTheme.colors
    Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.End,
    ) {
        Surface(
            shape = RoundedCornerShape(18.dp),
            color = elloColors.chatUserBg,
            border = BorderStroke(0.5.dp, elloColors.hairline),
            tonalElevation = 0.dp,
            shadowElevation = 0.dp,
            modifier = Modifier.widthIn(max = 304.dp),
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

@Composable
private fun AssistantMessageBlock(
    markdown: String,
    processSummary: String,
    thinkingText: String,
    toolSteps: List<ParsedToolCallStep>,
    onOpenToolSheet: (summary: String, thinking: String, steps: List<ParsedToolCallStep>) -> Unit,
) {
    val elloColors = ElloTheme.colors
    val hasProcess = processSummary.isNotBlank() || thinkingText.isNotBlank() || toolSteps.isNotEmpty()

    Column(modifier = Modifier.fillMaxWidth()) {
        if (hasProcess) {
            val label = processSummary.ifBlank {
                if (toolSteps.isNotEmpty()) "执行了 ${toolSteps.size} 项操作" else "已思考"
            }
            Row(
                modifier = Modifier
                    .clip(RoundedCornerShape(8.dp))
                    .clickable { onOpenToolSheet(label, thinkingText, toolSteps) }
                    .padding(vertical = 4.dp, horizontal = 2.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Icon(
                    imageVector = Icons.Rounded.ChevronRight,
                    contentDescription = "查看过程详情",
                    tint = elloColors.textMuted,
                    modifier = Modifier.size(16.dp),
                )
                Spacer(Modifier.width(4.dp))
                Text(
                    text = label,
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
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
                )
            }
        }
    }
}
