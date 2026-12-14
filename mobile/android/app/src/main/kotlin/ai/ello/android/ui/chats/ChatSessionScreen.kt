package ai.ello.android.ui.chats

import ai.ello.android.core.database.BotEntity
import ai.ello.android.core.designsystem.ElloTheme
import ai.ello.android.core.designsystem.OfflineStatusBanner
import ai.ello.android.core.designsystem.SecuritySurfaceCard
import ai.ello.android.core.designsystem.StatusDot
import ai.ello.android.core.designsystem.StatusDotKind
import android.app.Activity
import android.content.Intent
import android.speech.RecognizerIntent
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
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
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.rounded.ArrowBack
import androidx.compose.material.icons.rounded.ArrowUpward
import androidx.compose.material.icons.rounded.ExpandLess
import androidx.compose.material.icons.rounded.ExpandMore
import androidx.compose.material.icons.rounded.Mic
import androidx.compose.material.icons.rounded.Stop
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.OutlinedTextFieldDefaults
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
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.hilt.navigation.compose.hiltViewModel
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.mikepenz.markdown.m3.Markdown
import com.mikepenz.markdown.m3.markdownColor
import com.mikepenz.markdown.m3.markdownTypography

/**
 * Tab 1 detail screen — Real-time streaming Bot conversation (`ChatSessionScreen`).
 *
 * - Full-width bubble-free Assistant Markdown rendering via `multiplatform-markdown-renderer-m3`
 * - Collapsible `ProcessTrace` vertical-line card for thinking & tool execution steps
 * - Right-aligned muted User message bubbles
 * - Composer with `@` Bot mention popup, system voice input (`ACTION_RECOGNIZE_SPEECH`), and Stop button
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
    val listState = rememberLazyListState()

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
            .background(MaterialTheme.colorScheme.background)
            .imePadding()
            .navigationBarsPadding(),
    ) {
        // 52dp TopAppBar: Back + 7dp status dot + Pure Bot name + Stop pill (only when running)
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .height(52.dp)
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
                        tint = MaterialTheme.colorScheme.onBackground,
                    )
                }
                StatusDot(
                    kind = when {
                        state.isOffline -> StatusDotKind.ERROR
                        state.isRunning -> StatusDotKind.RUNNING
                        else -> StatusDotKind.SUCCESS
                    },
                )
                Spacer(Modifier.width(8.dp))
                Text(
                    text = state.botName.removePrefix("@"),
                    style = MaterialTheme.typography.titleMedium,
                    color = MaterialTheme.colorScheme.onBackground,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }

            if (state.isRunning) {
                Surface(
                    onClick = viewModel::stopGeneration,
                    shape = RoundedCornerShape(8.dp),
                    color = elloColors.secondarySurface,
                    border = BorderStroke(1.dp, MaterialTheme.colorScheme.outlineVariant),
                    modifier = Modifier.padding(end = 8.dp),
                ) {
                    Row(
                        modifier = Modifier.padding(horizontal = 10.dp, vertical = 6.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Icon(
                            imageVector = Icons.Rounded.Stop,
                            contentDescription = "停止",
                            tint = elloColors.dotError,
                            modifier = Modifier.size(14.dp),
                        )
                        Spacer(Modifier.width(4.dp))
                        Text(
                            text = "停止",
                            style = MaterialTheme.typography.labelMedium,
                            color = MaterialTheme.colorScheme.onBackground,
                        )
                    }
                }
            }
        }
        HorizontalDivider(thickness = 1.dp, color = MaterialTheme.colorScheme.outlineVariant)

        if (state.isOffline) {
            OfflineStatusBanner(onRetry = onRetrySync)
        }

        state.errorBanner?.let { errText ->
            SecuritySurfaceCard(
                modifier = Modifier.padding(horizontal = 14.dp, vertical = 6.dp),
                contentPadding = PaddingValues(horizontal = 12.dp, vertical = 8.dp),
            ) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    StatusDot(kind = StatusDotKind.ERROR)
                    Spacer(Modifier.width(8.dp))
                    Text(
                        text = errText,
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onBackground,
                    )
                }
            }
        }

        // Message stream
        LazyColumn(
            state = listState,
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth(),
            contentPadding = PaddingValues(horizontal = 14.dp, vertical = 14.dp),
            verticalArrangement = Arrangement.spacedBy(14.dp),
        ) {
            if (state.messages.isEmpty() && !hasLiveStreamBlock && !state.isLoading) {
                item(key = "empty") {
                    Box(
                        modifier = Modifier
                            .fillMaxWidth()
                            .padding(top = 80.dp),
                        contentAlignment = Alignment.Center,
                    ) {
                        Text(
                            text = "开始与 ${state.botName.removePrefix("@")} 对话",
                            style = MaterialTheme.typography.bodyMedium,
                            color = MaterialTheme.colorScheme.onSurfaceVariant,
                        )
                    }
                }
            }

            items(items = state.messages, key = { it.id }) { msg ->
                if (msg.isUser) {
                    UserMessageBubble(text = msg.markdownText)
                } else {
                    AssistantMessageBlock(
                        markdown = msg.markdownText,
                        thinkingText = msg.thinkingText,
                        tools = msg.toolTraces,
                    )
                }
            }

            if (hasLiveStreamBlock) {
                item(key = "live_streaming_block") {
                    AssistantMessageBlock(
                        markdown = state.streamingText,
                        thinkingText = state.streamingThinking,
                        tools = state.streamingTools,
                    )
                }
            }
        }

        // Floating `@` Bot mention popup directly above composer
        AnimatedVisibility(visible = mentionCandidates.isNotEmpty()) {
            MentionSuggestionBar(
                bots = mentionCandidates,
                onSelect = { viewModel.appendMention(it.name) },
            )
        }

        HorizontalDivider(thickness = 1.dp, color = MaterialTheme.colorScheme.outlineVariant)

        // Bottom composer bar: Voice input + Text input + Primary Send button
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .background(MaterialTheme.colorScheme.background)
                .padding(horizontal = 10.dp, vertical = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            IconButton(
                onClick = {
                    val intent = Intent(RecognizerIntent.ACTION_RECOGNIZE_SPEECH).apply {
                        putExtra(RecognizerIntent.EXTRA_LANGUAGE_MODEL, RecognizerIntent.LANGUAGE_MODEL_FREE_FORM)
                    }
                    runCatching { speechLauncher.launch(intent) }
                },
                enabled = !state.isOffline,
                modifier = Modifier.size(40.dp),
            ) {
                Icon(
                    imageVector = Icons.Rounded.Mic,
                    contentDescription = "语音输入",
                    tint = MaterialTheme.colorScheme.onSurfaceVariant,
                    modifier = Modifier.size(20.dp),
                )
            }

            OutlinedTextField(
                value = state.composerText,
                onValueChange = viewModel::updateComposerText,
                enabled = !state.isOffline,
                placeholder = {
                    Text(
                        text = "发消息，输入 @ 提及 Bot",
                        style = MaterialTheme.typography.bodyLarge,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                    )
                },
                maxLines = 4,
                shape = RoundedCornerShape(14.dp),
                colors = OutlinedTextFieldDefaults.colors(
                    focusedContainerColor = MaterialTheme.colorScheme.surfaceContainerLow,
                    unfocusedContainerColor = MaterialTheme.colorScheme.surfaceContainerLow,
                    focusedBorderColor = MaterialTheme.colorScheme.outline,
                    unfocusedBorderColor = MaterialTheme.colorScheme.outlineVariant,
                ),
                modifier = Modifier.weight(1f),
            )

            Spacer(Modifier.width(8.dp))

            val canSend = state.composerText.isNotBlank() && !state.isOffline
            Surface(
                onClick = viewModel::sendMessage,
                enabled = canSend,
                shape = RoundedCornerShape(10.dp),
                color = if (canSend) MaterialTheme.colorScheme.primary else elloColors.secondarySurface,
                modifier = Modifier.size(40.dp),
            ) {
                Box(contentAlignment = Alignment.Center) {
                    Icon(
                        imageVector = Icons.Rounded.ArrowUpward,
                        contentDescription = "发送",
                        tint = if (canSend) {
                            MaterialTheme.colorScheme.onPrimary
                        } else {
                            MaterialTheme.colorScheme.onSurfaceVariant
                        },
                        modifier = Modifier.size(20.dp),
                    )
                }
            }
        }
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
            shape = RoundedCornerShape(14.dp),
            color = elloColors.mutedSurface,
            border = BorderStroke(1.dp, MaterialTheme.colorScheme.outlineVariant),
            modifier = Modifier.widthIn(max = 300.dp),
        ) {
            Text(
                text = text,
                style = MaterialTheme.typography.bodyLarge,
                color = MaterialTheme.colorScheme.onBackground,
                modifier = Modifier.padding(horizontal = 13.dp, vertical = 9.dp),
            )
        }
    }
}

@Composable
private fun AssistantMessageBlock(
    markdown: String,
    thinkingText: String,
    tools: List<ToolTraceItem>,
) {
    val elloColors = ElloTheme.colors
    Column(modifier = Modifier.fillMaxWidth()) {
        if (thinkingText.isNotBlank() || tools.isNotEmpty()) {
            ProcessTraceBlock(thinkingText = thinkingText, tools = tools)
            Spacer(Modifier.height(10.dp))
        }

        if (markdown.isNotBlank()) {
            Markdown(
                content = markdown,
                colors = markdownColor(
                    text = MaterialTheme.colorScheme.onBackground,
                    codeText = MaterialTheme.colorScheme.onBackground,
                    inlineCodeText = MaterialTheme.colorScheme.onBackground,
                    linkText = elloColors.link,
                    codeBackground = elloColors.secCodeBg,
                    inlineCodeBackground = elloColors.secondarySurface,
                    dividerColor = MaterialTheme.colorScheme.outlineVariant,
                ),
                typography = markdownTypography(
                    text = MaterialTheme.typography.bodyLarge,
                    paragraph = MaterialTheme.typography.bodyLarge,
                    code = MaterialTheme.typography.bodySmall.copy(fontFamily = FontFamily.Monospace),
                    inlineCode = MaterialTheme.typography.bodySmall.copy(fontFamily = FontFamily.Monospace),
                ),
                modifier = Modifier.fillMaxWidth(),
            )
        }
    }
}

/** Collapsible `1.5dp` left-bar trace block for thinking text and tool execution output. */
@Composable
private fun ProcessTraceBlock(
    thinkingText: String,
    tools: List<ToolTraceItem>,
) {
    var expanded by remember { mutableStateOf(false) }
    val elloColors = ElloTheme.colors
    val headerLabel = when {
        tools.isNotEmpty() -> "已执行 ${tools.size} 个步骤"
        else -> "思考过程"
    }

    Row(modifier = Modifier.fillMaxWidth()) {
        Box(
            modifier = Modifier
                .width(1.5.dp)
                .height(if (expanded) 120.dp else 24.dp)
                .background(MaterialTheme.colorScheme.outlineVariant),
        )
        Spacer(Modifier.width(10.dp))
        Column(modifier = Modifier.weight(1f)) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clickable { expanded = !expanded }
                    .padding(vertical = 2.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Icon(
                    imageVector = if (expanded) Icons.Rounded.ExpandLess else Icons.Rounded.ExpandMore,
                    contentDescription = null,
                    tint = MaterialTheme.colorScheme.onSurfaceVariant,
                    modifier = Modifier.size(16.dp),
                )
                Spacer(Modifier.width(4.dp))
                Text(
                    text = headerLabel,
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }

            AnimatedVisibility(visible = expanded) {
                Column(
                    modifier = Modifier.padding(top = 6.dp),
                    verticalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    if (thinkingText.isNotBlank()) {
                        Text(
                            text = thinkingText,
                            style = MaterialTheme.typography.bodySmall,
                            color = MaterialTheme.colorScheme.onSurfaceVariant,
                        )
                    }
                    tools.forEach { trace ->
                        Column(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(8.dp))
                                .background(elloColors.secCodeBg)
                                .padding(8.dp),
                        ) {
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                horizontalArrangement = Arrangement.SpaceBetween,
                            ) {
                                Text(
                                    text = trace.toolName,
                                    style = MaterialTheme.typography.labelMedium.copy(
                                        fontFamily = FontFamily.Monospace,
                                        fontWeight = FontWeight.SemiBold,
                                    ),
                                    color = MaterialTheme.colorScheme.onBackground,
                                )
                                Text(
                                    text = if (trace.finished) "完成" else "运行中",
                                    style = MaterialTheme.typography.labelSmall,
                                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                                )
                            }
                            if (trace.summary.isNotBlank()) {
                                Text(
                                    text = trace.summary,
                                    style = MaterialTheme.typography.bodySmall.copy(fontFamily = FontFamily.Monospace),
                                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                                    maxLines = 2,
                                    overflow = TextOverflow.Ellipsis,
                                )
                            }
                            if (trace.output.isNotBlank()) {
                                Spacer(Modifier.height(4.dp))
                                Text(
                                    text = trace.output.take(800),
                                    style = MaterialTheme.typography.labelSmall.copy(
                                        fontFamily = FontFamily.Monospace,
                                        fontSize = 11.sp,
                                    ),
                                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                                    modifier = Modifier.horizontalScroll(rememberScrollState()),
                                )
                            }
                        }
                    }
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
    Surface(
        modifier = Modifier
            .fillMaxWidth()
            .padding(horizontal = 12.dp, vertical = 4.dp),
        shape = RoundedCornerShape(10.dp),
        color = MaterialTheme.colorScheme.surfaceContainerHigh,
        border = BorderStroke(1.dp, MaterialTheme.colorScheme.outlineVariant),
    ) {
        Column {
            bots.forEach { bot ->
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clickable { onSelect(bot) }
                        .padding(horizontal = 12.dp, vertical = 9.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    Text(
                        text = "@${bot.name.removePrefix("@")}",
                        style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                        color = MaterialTheme.colorScheme.onBackground,
                    )
                    Text(
                        text = bot.role,
                        style = MaterialTheme.typography.labelSmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                    )
                }
            }
        }
    }
}
