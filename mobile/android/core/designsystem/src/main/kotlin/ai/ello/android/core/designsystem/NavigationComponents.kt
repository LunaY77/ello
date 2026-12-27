package ai.ello.android.core.designsystem

import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.ChatBubbleOutline
import androidx.compose.material.icons.outlined.WatchLater
import androidx.compose.material.icons.rounded.Add
import androidx.compose.material.icons.rounded.ArrowUpward
import androidx.compose.material.icons.rounded.Checklist
import androidx.compose.material.icons.rounded.Close
import androidx.compose.material.icons.rounded.Edit
import androidx.compose.material.icons.rounded.KeyboardArrowDown
import androidx.compose.material.icons.rounded.Mic
import androidx.compose.material.icons.rounded.Stop
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import java.util.Locale

/** Primary 3-Tab navigation domains (`此刻` · `Bot` · `任务`). */
enum class ElloPrimaryTab(
    val label: String,
    val icon: ImageVector,
) {
    NOW("此刻", Icons.Outlined.WatchLater),
    BOTS("Bot", Icons.Outlined.ChatBubbleOutline),
    TASKS("任务", Icons.Rounded.Checklist),
}

/**
 * `58.dp` floating translucent 3-key capsule Dock (`29.dp` outer radius, `5.dp` padding,
 * `24.dp` concentric active pill).
 */
@Composable
fun FloatingCapsuleDock(
    selectedTab: ElloPrimaryTab,
    onSelectTab: (ElloPrimaryTab) -> Unit,
    modifier: Modifier = Modifier,
    needsYouCount: Int = 0,
) {
    val elloColors = ElloTheme.colors
    Surface(
        modifier = modifier.height(58.dp),
        shape = RoundedCornerShape(ElloRadii.CapsuleDock),
        color = elloColors.dockSurface,
        tonalElevation = 0.dp,
        shadowElevation = 0.dp,
    ) {
        Row(
            modifier = Modifier
                .fillMaxHeight()
                .padding(5.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(4.dp),
        ) {
            ElloPrimaryTab.entries.forEach { tab ->
                val selected = tab == selectedTab
                val contentColor = if (selected) {
                    MaterialTheme.colorScheme.onSurface
                } else {
                    MaterialTheme.colorScheme.onSurfaceVariant
                }
                Box(
                    modifier = Modifier
                        .weight(1f)
                        .fillMaxHeight()
                        .clip(RoundedCornerShape(ElloRadii.CapsuleDockItem))
                        .background(if (selected) elloColors.dockActiveFill else Color.Transparent)
                        .clickable { onSelectTab(tab) }
                        .padding(horizontal = 6.dp),
                    contentAlignment = Alignment.Center,
                ) {
                    Column(
                        horizontalAlignment = Alignment.CenterHorizontally,
                        verticalArrangement = Arrangement.Center,
                    ) {
                        Box {
                            Icon(
                                imageVector = tab.icon,
                                contentDescription = tab.label,
                                tint = contentColor,
                                modifier = Modifier.size(20.dp),
                            )
                            if (tab == ElloPrimaryTab.NOW && needsYouCount > 0 && !selected) {
                                StatusDot(
                                    kind = StatusDotKind.WARNING,
                                    size = 5.dp,
                                    modifier = Modifier.align(Alignment.TopEnd),
                                )
                            }
                        }
                        Spacer(Modifier.height(2.dp))
                        Text(
                            text = tab.label,
                            style = MaterialTheme.typography.labelMedium.copy(
                                fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
                            ),
                            color = contentColor,
                            maxLines = 1,
                        )
                    }
                }
            }
        }
    }
}

/**
 * `56.dp` standalone circular voice dispatch button (`#17171A` Light / `#3276F2` Dark).
 *
 * Supports dual modality:
 * - Short tap invokes [onShortClick] (immediate dictation to primary Bot);
 * - Long press (`>= 300ms` + haptic feedback) invokes [onLongPress] (quick-pick recent 3 Bots).
 */
@Composable
fun QuickVoiceFab(
    onShortClick: () -> Unit,
    onLongPress: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val elloColors = ElloTheme.colors
    val haptic = LocalHapticFeedback.current
    val reducedMotion = rememberReducedMotionEnabled()
    var isPressed by remember { mutableStateOf(false) }

    val scale by animateFloatAsState(
        targetValue = if (isPressed && !reducedMotion) 0.94f else 1f,
        animationSpec = tween(
            durationMillis = ElloMotion.PressDurationMillis,
            easing = ElloMotion.PressEasing,
        ),
        label = "voice_fab_scale",
    )

    Box(
        modifier = modifier
            .size(56.dp)
            .graphicsLayer {
                scaleX = scale
                scaleY = scale
            }
            .clip(CircleShape)
            .background(elloColors.voiceFabBg)
            .pointerInput(onShortClick, onLongPress) {
                detectTapGestures(
                    onPress = {
                        isPressed = true
                        tryAwaitRelease()
                        isPressed = false
                    },
                    onTap = { onShortClick() },
                    onLongPress = {
                        haptic.performHapticFeedback(HapticFeedbackType.LongPress)
                        onLongPress()
                    },
                )
            },
        contentAlignment = Alignment.Center,
    ) {
        Icon(
            imageVector = Icons.Rounded.Mic,
            contentDescription = "语音派活",
            tint = elloColors.voiceFabFg,
            modifier = Modifier.size(24.dp),
        )
    }
}

/** Candidate Bot option inside [PaseoVoiceOverlayBar]. */
data class VoiceTargetBotOption(
    val id: String,
    val name: String,
    val avatarRef: String? = null,
)

/**
 * Paseo-style `75.dp` full-width live dictation overlay bar (`08-voice-quick-dispatch`)
 * paired with a floating target-switcher bubble for the 3 most recent Bots.
 */
@Composable
fun PaseoVoiceOverlayBar(
    targetBot: VoiceTargetBotOption,
    recentBots: List<VoiceTargetBotOption>,
    elapsedSeconds: Int,
    transcriptPreview: String,
    onSelectTargetBot: (VoiceTargetBotOption) -> Unit,
    onExpandAllBots: () -> Unit,
    onCancel: () -> Unit,
    onEditTranscript: () -> Unit,
    onDirectSend: () -> Unit,
    modifier: Modifier = Modifier,
    isListening: Boolean = true,
    canDirectSend: Boolean = true,
    placeholderText: String = "正在聆听…",
    onRetryListening: (() -> Unit)? = null,
) {
    val elloColors = ElloTheme.colors
    val reducedMotion = rememberReducedMotionEnabled()
    val timerText = remember(elapsedSeconds) {
        val mins = (elapsedSeconds.coerceAtLeast(0)) / 60
        val secs = (elapsedSeconds.coerceAtLeast(0)) % 60
        String.format(Locale.US, "%02d:%02d", mins, secs)
    }

    Column(
        modifier = modifier
            .fillMaxWidth()
            .padding(horizontal = 16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        // Floating target switcher + recent 3 Bots + recessed live transcript well
        Surface(
            modifier = Modifier.fillMaxWidth(),
            shape = RoundedCornerShape(ElloRadii.ModalAndDeckCard),
            color = elloColors.surfaceFloating,
            tonalElevation = 0.dp,
            shadowElevation = 0.dp,
        ) {
            Column(
                modifier = Modifier.padding(16.dp),
                verticalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                Row(
                    modifier = Modifier
                        .clip(RoundedCornerShape(10.dp))
                        .clickable(onClick = onExpandAllBots)
                        .padding(vertical = 2.dp, horizontal = 2.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(
                        text = "发送给 ",
                        style = MaterialTheme.typography.labelLarge,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                    )
                    Text(
                        text = targetBot.name.removePrefix("@"),
                        style = MaterialTheme.typography.labelLarge.copy(fontWeight = FontWeight.SemiBold),
                        color = MaterialTheme.colorScheme.onSurface,
                    )
                    Spacer(Modifier.width(2.dp))
                    Icon(
                        imageVector = Icons.Rounded.KeyboardArrowDown,
                        contentDescription = "切换目标 Bot",
                        tint = MaterialTheme.colorScheme.onSurfaceVariant,
                        modifier = Modifier.size(16.dp),
                    )
                }

                if (recentBots.isNotEmpty()) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        recentBots.take(3).forEach { candidate ->
                            val isCurrent = candidate.id == targetBot.id
                            Column(
                                modifier = Modifier
                                    .weight(1f)
                                    .clip(RoundedCornerShape(ElloRadii.InsetWell))
                                    .background(if (isCurrent) elloColors.wellSurface else Color.Transparent)
                                    .clickable { onSelectTargetBot(candidate) }
                                    .padding(vertical = 10.dp, horizontal = 6.dp),
                                horizontalAlignment = Alignment.CenterHorizontally,
                                verticalArrangement = Arrangement.spacedBy(6.dp),
                            ) {
                                BorderlessAvatar(
                                    name = candidate.name,
                                    avatarRef = candidate.avatarRef,
                                    size = 38.dp,
                                )
                                Text(
                                    text = candidate.name.removePrefix("@"),
                                    style = MaterialTheme.typography.labelMedium.copy(
                                        fontWeight = if (isCurrent) FontWeight.SemiBold else FontWeight.Normal,
                                    ),
                                    color = if (isCurrent) {
                                        MaterialTheme.colorScheme.onSurface
                                    } else {
                                        MaterialTheme.colorScheme.onSurfaceVariant
                                    },
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                )
                            }
                        }
                    }
                }

                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(ElloRadii.InsetWell))
                        .background(elloColors.wellSurface)
                        .padding(horizontal = 14.dp, vertical = 12.dp),
                ) {
                    Text(
                        text = transcriptPreview.ifBlank { placeholderText },
                        style = MaterialTheme.typography.bodyMedium,
                        color = if (transcriptPreview.isBlank()) {
                            elloColors.textMuted
                        } else {
                            MaterialTheme.colorScheme.onSurface
                        },
                        maxLines = 4,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }
        }

        // 75dp Paseo voice waveform bar
        Surface(
            modifier = Modifier
                .fillMaxWidth()
                .height(75.dp),
            shape = RoundedCornerShape(ElloRadii.VoiceOverlayBar),
            color = elloColors.surfaceFloating,
            tonalElevation = 0.dp,
            shadowElevation = 0.dp,
        ) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 14.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                // Left 46dp Cancel circle button
                Box(
                    modifier = Modifier
                        .size(46.dp)
                        .clip(CircleShape)
                        .background(elloColors.translucentFill)
                        .clickable(onClick = onCancel),
                    contentAlignment = Alignment.Center,
                ) {
                    Icon(
                        imageVector = Icons.Rounded.Close,
                        contentDescription = "取消口述",
                        tint = MaterialTheme.colorScheme.onSurface,
                        modifier = Modifier.size(20.dp),
                    )
                }

                // Center: live 3-bar waveform + timer while actively recording; honest one-tap mic retry when stopped
                if (isListening) {
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        ThreeBarVoiceWaveform(reducedMotion = reducedMotion)
                        Text(
                            text = timerText,
                            style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                            color = MaterialTheme.colorScheme.onSurface,
                        )
                    }
                } else if (onRetryListening != null) {
                    Row(
                        modifier = Modifier
                            .defaultMinSize(minHeight = 44.dp)
                            .clip(RoundedCornerShape(22.dp))
                            .background(elloColors.translucentFill)
                            .clickable(onClick = onRetryListening)
                            .padding(horizontal = 14.dp, vertical = 10.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        Icon(
                            imageVector = Icons.Rounded.Mic,
                            contentDescription = "点击麦克风再说一次",
                            tint = elloColors.link,
                            modifier = Modifier.size(18.dp),
                        )
                        Text(
                            text = "再说一次",
                            style = MaterialTheme.typography.labelLarge.copy(fontWeight = FontWeight.SemiBold),
                            color = MaterialTheme.colorScheme.onSurface,
                        )
                    }
                } else {
                    Text(
                        text = timerText,
                        style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                    )
                }

                // Right Edit + Direct Send 46dp circle buttons
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Box(
                        modifier = Modifier
                            .size(46.dp)
                            .clip(CircleShape)
                            .background(elloColors.translucentFill)
                            .clickable(onClick = onEditTranscript),
                        contentAlignment = Alignment.Center,
                    ) {
                        Icon(
                            imageVector = Icons.Rounded.Edit,
                            contentDescription = "转文字编辑",
                            tint = MaterialTheme.colorScheme.onSurface,
                            modifier = Modifier.size(19.dp),
                        )
                    }

                    Box(
                        modifier = Modifier
                            .size(46.dp)
                            .clip(CircleShape)
                            .background(elloColors.voiceFabBg)
                            .alpha(if (canDirectSend) 1f else 0.38f)
                            .clickable(enabled = canDirectSend, onClick = onDirectSend),
                        contentAlignment = Alignment.Center,
                    ) {
                        Icon(
                            imageVector = Icons.Rounded.ArrowUpward,
                            contentDescription = "直接发送",
                            tint = elloColors.voiceFabFg,
                            modifier = Modifier.size(21.dp),
                        )
                    }
                }
            }
        }
    }
}

@Composable
private fun ThreeBarVoiceWaveform(reducedMotion: Boolean) {
    val elloColors = ElloTheme.colors
    val heights = if (reducedMotion) {
        listOf(12.dp, 20.dp, 14.dp)
    } else {
        val transition = rememberInfiniteTransition(label = "voice_wave")
        val h1 by transition.animateFloat(
            initialValue = 9f,
            targetValue = 22f,
            animationSpec = infiniteRepeatable(tween(420), RepeatMode.Reverse),
            label = "wave_1",
        )
        val h2 by transition.animateFloat(
            initialValue = 22f,
            targetValue = 10f,
            animationSpec = infiniteRepeatable(tween(360), RepeatMode.Reverse),
            label = "wave_2",
        )
        val h3 by transition.animateFloat(
            initialValue = 12f,
            targetValue = 24f,
            animationSpec = infiniteRepeatable(tween(480), RepeatMode.Reverse),
            label = "wave_3",
        )
        listOf(h1.dp, h2.dp, h3.dp)
    }

    Row(
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(3.5.dp),
        modifier = Modifier.height(26.dp),
    ) {
        heights.forEach { barHeight ->
            Box(
                modifier = Modifier
                    .width(3.5.dp)
                    .height(barHeight)
                    .clip(CircleShape)
                    .background(elloColors.dotRunning),
            )
        }
    }
}

/**
 * `56.dp` full-pill (`28.dp` radius) floating composer bar (`04-task-detail`, `05-chat-stream`):
 * left `+` attachment button, center borderless input, right dynamic Voice / Send / Stop action.
 */
@Composable
fun FloatingPillComposer(
    value: String,
    onValueChange: (String) -> Unit,
    onSend: () -> Unit,
    modifier: Modifier = Modifier,
    placeholder: String = "发消息…",
    enabled: Boolean = true,
    hasAttachment: Boolean = false,
    isRunning: Boolean = false,
    onAddAttachment: (() -> Unit)? = null,
    onStartVoice: (() -> Unit)? = null,
    onStopGeneration: (() -> Unit)? = null,
) {
    val elloColors = ElloTheme.colors
    val canSend = enabled && (value.isNotBlank() || hasAttachment)

    Surface(
        modifier = modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 56.dp),
        shape = RoundedCornerShape(ElloRadii.FloatingComposer),
        color = elloColors.composerBg,
        tonalElevation = 0.dp,
        shadowElevation = 0.dp,
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 8.dp, vertical = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            if (onAddAttachment != null) {
                Box(
                    modifier = Modifier
                        .size(40.dp)
                        .clip(CircleShape)
                        .background(elloColors.translucentFill)
                        .alpha(if (enabled) 1f else 0.38f)
                        .clickable(enabled = enabled, onClick = onAddAttachment),
                    contentAlignment = Alignment.Center,
                ) {
                    Icon(
                        imageVector = Icons.Rounded.Add,
                        contentDescription = "添加附件",
                        tint = MaterialTheme.colorScheme.onSurface,
                        modifier = Modifier.size(20.dp),
                    )
                }
            } else {
                Spacer(Modifier.width(6.dp))
            }

            Box(
                modifier = Modifier
                    .weight(1f)
                    .padding(vertical = 4.dp),
                contentAlignment = Alignment.CenterStart,
            ) {
                if (value.isEmpty()) {
                    Text(
                        text = placeholder,
                        style = MaterialTheme.typography.bodyLarge,
                        color = elloColors.textMuted,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
                BasicTextField(
                    value = value,
                    onValueChange = onValueChange,
                    enabled = enabled,
                    maxLines = 5,
                    textStyle = MaterialTheme.typography.bodyLarge.copy(
                        color = MaterialTheme.colorScheme.onSurface,
                    ),
                    cursorBrush = SolidColor(elloColors.dotRunning),
                    modifier = Modifier.fillMaxWidth(),
                )
            }

            when {
                isRunning && onStopGeneration != null && value.isBlank() -> {
                    Box(
                        modifier = Modifier
                            .size(40.dp)
                            .clip(CircleShape)
                            .background(elloColors.translucentFill)
                            .clickable(onClick = onStopGeneration),
                        contentAlignment = Alignment.Center,
                    ) {
                        Icon(
                            imageVector = Icons.Rounded.Stop,
                            contentDescription = "停止生成",
                            tint = MaterialTheme.colorScheme.onSurface,
                            modifier = Modifier.size(18.dp),
                        )
                    }
                }

                canSend -> {
                    Box(
                        modifier = Modifier
                            .size(40.dp)
                            .clip(CircleShape)
                            .background(elloColors.voiceFabBg)
                            .clickable(onClick = onSend),
                        contentAlignment = Alignment.Center,
                    ) {
                        Icon(
                            imageVector = Icons.Rounded.ArrowUpward,
                            contentDescription = "发送",
                            tint = elloColors.voiceFabFg,
                            modifier = Modifier.size(20.dp),
                        )
                    }
                }

                onStartVoice != null -> {
                    Box(
                        modifier = Modifier
                            .size(40.dp)
                            .clip(CircleShape)
                            .background(if (enabled) elloColors.voiceFabBg else elloColors.translucentFill)
                            .alpha(if (enabled) 1f else 0.38f)
                            .clickable(enabled = enabled, onClick = onStartVoice),
                        contentAlignment = Alignment.Center,
                    ) {
                        Icon(
                            imageVector = Icons.Rounded.Mic,
                            contentDescription = "语音输入",
                            tint = if (enabled) elloColors.voiceFabFg else MaterialTheme.colorScheme.onSurface,
                            modifier = Modifier.size(20.dp),
                        )
                    }
                }

                else -> {
                    Box(
                        modifier = Modifier
                            .size(40.dp)
                            .clip(CircleShape)
                            .background(elloColors.translucentFill)
                            .alpha(0.38f),
                        contentAlignment = Alignment.Center,
                    ) {
                        Icon(
                            imageVector = Icons.Rounded.ArrowUpward,
                            contentDescription = "发送",
                            tint = MaterialTheme.colorScheme.onSurfaceVariant,
                            modifier = Modifier.size(20.dp),
                        )
                    }
                }
            }
        }
    }
}
