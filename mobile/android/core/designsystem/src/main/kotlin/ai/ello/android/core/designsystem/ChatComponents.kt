package ai.ello.android.core.designsystem

import ai.ello.android.core.model.ParsedToolCallStep
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.AccountTree
import androidx.compose.material.icons.outlined.Build
import androidx.compose.material.icons.outlined.ChatBubbleOutline
import androidx.compose.material.icons.outlined.Description
import androidx.compose.material.icons.outlined.Schedule
import androidx.compose.material.icons.outlined.Terminal
import androidx.compose.material.icons.rounded.Check
import androidx.compose.material.icons.rounded.Close
import androidx.compose.material.icons.rounded.OpenInFull
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import java.util.Locale

/** Monochrome icon group type inside [SessionSwitcherBottomSheet] (`07-session-switcher-sheet`). */
enum class SessionSwitcherSectionKind {
    HOME,
    DELEGATED,
    RECENT,
}

/** Single session entry rendered inside [SessionSwitcherBottomSheet]. */
data class SessionSwitcherEntry(
    val sessionId: String,
    val title: String,
    val subtitle: String,
    val kind: SessionSwitcherSectionKind,
    val isCurrent: Boolean = false,
    val isRunning: Boolean = false,
    val needsYouCount: Int = 0,
    val trailingStatusText: String? = null,
)

/**
 * `24.dp` top-rounded half-screen session & delegation switcher (`07-session-switcher-sheet`).
 *
 * Visual invariant: uses strictly monochrome line icons inside the drawer (speech bubble = Home,
 * branch = Delegated, clock = Recent) and NEVER mixes colored avatars of other Bots.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun SessionSwitcherBottomSheet(
    botName: String,
    botAvatarRef: String?,
    homeSessions: List<SessionSwitcherEntry>,
    delegatedSessions: List<SessionSwitcherEntry>,
    recentSessions: List<SessionSwitcherEntry>,
    onSelectSession: (String) -> Unit,
    onCreateNewSession: () -> Unit,
    onDismiss: () -> Unit,
) {
    val elloColors = ElloTheme.colors
    val pureBotName = remember(botName) { botName.removePrefix("@").trim() }
    val sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = false)

    ModalBottomSheet(
        onDismissRequest = onDismiss,
        sheetState = sheetState,
        containerColor = elloColors.surfaceFloating,
        scrimColor = MaterialTheme.colorScheme.scrim,
        shape = RoundedCornerShape(
            topStart = ElloRadii.ModalAndDeckCard,
            topEnd = ElloRadii.ModalAndDeckCard,
        ),
        tonalElevation = 0.dp,
        dragHandle = { ElloSheetDragHandle() },
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .fillMaxHeight(0.68f)
                .navigationBarsPadding()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 16.dp, vertical = 6.dp),
        ) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 2.dp, vertical = 6.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    BorderlessAvatar(
                        name = pureBotName,
                        avatarRef = botAvatarRef,
                        size = 34.dp,
                    )
                    Spacer(Modifier.width(10.dp))
                    Text(
                        text = "${pureBotName}的会话",
                        style = MaterialTheme.typography.titleMedium,
                        color = MaterialTheme.colorScheme.onSurface,
                    )
                }

                ElloTextActionButton(
                    text = "+ 新建会话",
                    onClick = onCreateNewSession,
                    color = elloColors.link,
                )
            }

            if (homeSessions.isNotEmpty()) {
                SectionHeader(title = "主会话", isFirst = true)
                SessionSwitcherWellGroup(
                    entries = homeSessions,
                    onSelectSession = onSelectSession,
                )
            }

            if (delegatedSessions.isNotEmpty()) {
                SectionHeader(title = "委派子会话", isFirst = homeSessions.isEmpty())
                SessionSwitcherWellGroup(
                    entries = delegatedSessions,
                    onSelectSession = onSelectSession,
                )
            }

            if (recentSessions.isNotEmpty()) {
                SectionHeader(
                    title = "最近对话",
                    isFirst = homeSessions.isEmpty() && delegatedSessions.isEmpty(),
                )
                SessionSwitcherWellGroup(
                    entries = recentSessions,
                    onSelectSession = onSelectSession,
                )
            }

            Spacer(Modifier.height(20.dp))
        }
    }
}

@Composable
private fun SessionSwitcherWellGroup(
    entries: List<SessionSwitcherEntry>,
    onSelectSession: (String) -> Unit,
) {
    val elloColors = ElloTheme.colors
    BorderlessListGroup(containerColor = elloColors.wellSurface) {
        entries.forEachIndexed { index, entry ->
            if (index > 0) {
                IndentedHairlineDivider(startIndent = HairlineIndents.Icon22)
            }
            val icon = when (entry.kind) {
                SessionSwitcherSectionKind.HOME -> Icons.Outlined.ChatBubbleOutline
                SessionSwitcherSectionKind.DELEGATED -> Icons.Outlined.AccountTree
                SessionSwitcherSectionKind.RECENT -> Icons.Outlined.Schedule
            }
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .defaultMinSize(minHeight = 56.dp)
                    .clickable { onSelectSession(entry.sessionId) }
                    .padding(horizontal = 16.dp, vertical = 10.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Icon(
                    imageVector = icon,
                    contentDescription = null,
                    tint = if (entry.isCurrent) elloColors.link else MaterialTheme.colorScheme.onSurfaceVariant,
                    modifier = Modifier.size(22.dp),
                )
                Spacer(Modifier.width(12.dp))
                Column(modifier = Modifier.weight(1f)) {
                    Text(
                        text = entry.title,
                        style = MaterialTheme.typography.titleSmall.copy(
                            fontWeight = if (entry.isCurrent) FontWeight.SemiBold else FontWeight.Medium,
                        ),
                        color = MaterialTheme.colorScheme.onSurface,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    if (entry.subtitle.isNotBlank()) {
                        Spacer(Modifier.height(2.dp))
                        Text(
                            text = entry.subtitle,
                            style = MaterialTheme.typography.bodySmall,
                            color = MaterialTheme.colorScheme.onSurfaceVariant,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                }
                Spacer(Modifier.width(8.dp))
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    when {
                        entry.needsYouCount > 0 -> NeedsYouNumericBadge(count = entry.needsYouCount)
                        entry.isRunning -> StatusDot(kind = StatusDotKind.RUNNING)
                        !entry.trailingStatusText.isNullOrBlank() -> Text(
                            text = entry.trailingStatusText,
                            style = MaterialTheme.typography.bodySmall,
                            color = elloColors.textMuted,
                        )
                    }
                    if (entry.isCurrent) {
                        Icon(
                            imageVector = Icons.Rounded.Check,
                            contentDescription = "当前会话",
                            tint = elloColors.link,
                            modifier = Modifier.size(18.dp),
                        )
                    }
                }
            }
        }
    }
}

/**
 * Paseo-style `60% / 95%` two-detent tool execution detail BottomSheet (design spec §5.4).
 *
 * Displays chronological tool execution steps in a recessed `wellSurface` group with `tnum`
 * durations and expandable `codeWellBg` output blocks with one-tap `复制`.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ToolCallDetailSheet(
    summaryTitle: String,
    steps: List<ParsedToolCallStep>,
    onDismiss: () -> Unit,
    thinkingSummary: String = "",
    totalDurationSeconds: Double? = null,
) {
    val elloColors = ElloTheme.colors
    val clipboard = LocalClipboardManager.current
    var expandedFullHeight by remember { mutableStateOf(false) }
    var expandedStepIds by remember { mutableStateOf<Set<String>>(emptySet()) }
    val sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true)

    val totalDurationLabel = remember(totalDurationSeconds, steps) {
        val sum = totalDurationSeconds ?: steps.mapNotNull { it.durationSeconds }.takeIf { it.isNotEmpty() }?.sum()
        sum?.let { String.format(Locale.US, "%.1fs", it) }
    }

    ModalBottomSheet(
        onDismissRequest = onDismiss,
        sheetState = sheetState,
        containerColor = elloColors.surfaceFloating,
        scrimColor = MaterialTheme.colorScheme.scrim,
        shape = RoundedCornerShape(
            topStart = ElloRadii.ModalAndDeckCard,
            topEnd = ElloRadii.ModalAndDeckCard,
        ),
        tonalElevation = 0.dp,
        dragHandle = { ElloSheetDragHandle() },
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .fillMaxHeight(if (expandedFullHeight) 0.95f else 0.60f)
                .navigationBarsPadding()
                .padding(horizontal = 16.dp),
        ) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(bottom = 12.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Column(modifier = Modifier.weight(1f)) {
                    Text(
                        text = summaryTitle.ifBlank { "执行了 ${steps.size} 项步骤" },
                        style = MaterialTheme.typography.titleMedium,
                        color = MaterialTheme.colorScheme.onSurface,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    if (totalDurationLabel != null) {
                        Text(
                            text = "共 ${steps.size} 步 · $totalDurationLabel",
                            style = MaterialTheme.typography.bodySmall,
                            color = elloColors.textMuted,
                        )
                    }
                }
                Box(
                    modifier = Modifier
                        .defaultMinSize(minWidth = 44.dp, minHeight = 44.dp)
                        .clip(RoundedCornerShape(10.dp))
                        .clickable { expandedFullHeight = !expandedFullHeight }
                        .padding(horizontal = 8.dp),
                    contentAlignment = Alignment.Center,
                ) {
                    Icon(
                        imageVector = Icons.Rounded.OpenInFull,
                        contentDescription = if (expandedFullHeight) "收起至半屏" else "展开至全屏",
                        tint = MaterialTheme.colorScheme.onSurfaceVariant,
                        modifier = Modifier.size(18.dp),
                    )
                }
            }

            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .verticalScroll(rememberScrollState()),
                verticalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                if (thinkingSummary.isNotBlank()) {
                    Box(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(ElloRadii.ListGroup))
                            .background(elloColors.wellSurface)
                            .padding(14.dp),
                    ) {
                        Text(
                            text = thinkingSummary,
                            style = MaterialTheme.typography.bodyMedium,
                            color = MaterialTheme.colorScheme.onSurfaceVariant,
                        )
                    }
                }

                if (steps.isNotEmpty()) {
                    BorderlessListGroup(containerColor = elloColors.wellSurface) {
                        steps.forEachIndexed { index, step ->
                            if (index > 0) {
                                IndentedHairlineDivider(startIndent = HairlineIndents.Icon22)
                            }
                            val isExpanded = step.callId in expandedStepIds
                            val toolIcon = when (step.toolName.lowercase(Locale.ROOT)) {
                                "read", "read_file", "view_file", "glob", "grep", "search", "find" ->
                                    Icons.Outlined.Description
                                "bash", "shell", "run_command", "exec" ->
                                    Icons.Outlined.Terminal
                                else -> Icons.Outlined.Build
                            }

                            Column(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clickable {
                                        expandedStepIds = if (isExpanded) {
                                            expandedStepIds - step.callId
                                        } else {
                                            expandedStepIds + step.callId
                                        }
                                    }
                                    .padding(horizontal = 16.dp, vertical = 12.dp),
                            ) {
                                Row(
                                    modifier = Modifier.fillMaxWidth(),
                                    verticalAlignment = Alignment.CenterVertically,
                                ) {
                                    Icon(
                                        imageVector = toolIcon,
                                        contentDescription = null,
                                        tint = MaterialTheme.colorScheme.onSurfaceVariant,
                                        modifier = Modifier.size(20.dp),
                                    )
                                    Spacer(Modifier.width(12.dp))
                                    Text(
                                        text = step.actionTitle.ifBlank { step.toolName },
                                        style = MaterialTheme.typography.titleSmall,
                                        color = MaterialTheme.colorScheme.onSurface,
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis,
                                        modifier = Modifier.weight(1f),
                                    )
                                    step.durationSeconds?.let { sec ->
                                        Spacer(Modifier.width(8.dp))
                                        Text(
                                            text = String.format(Locale.US, "%.1fs", sec),
                                            style = MaterialTheme.typography.bodySmall,
                                            color = elloColors.textMuted,
                                        )
                                    }
                                    Spacer(Modifier.width(8.dp))
                                    when {
                                        !step.finished -> StatusDot(kind = StatusDotKind.RUNNING)
                                        step.isError -> Icon(
                                            imageVector = Icons.Rounded.Close,
                                            contentDescription = "执行失败",
                                            tint = elloColors.dotError,
                                            modifier = Modifier.size(16.dp),
                                        )
                                        else -> Icon(
                                            imageVector = Icons.Rounded.Check,
                                            contentDescription = "已完成",
                                            tint = elloColors.dotSuccess,
                                            modifier = Modifier.size(16.dp),
                                        )
                                    }
                                }

                                val combinedLog = remember(step.argumentsJson, step.output) {
                                    buildString {
                                        if (step.argumentsJson.isNotBlank() && step.argumentsJson != "{}") {
                                            append(step.argumentsJson)
                                        }
                                        if (step.output.isNotBlank()) {
                                            if (isNotEmpty()) append("\n\n")
                                            append(step.output)
                                        }
                                    }
                                }

                                AnimatedVisibility(visible = isExpanded && combinedLog.isNotBlank()) {
                                    Column(
                                        modifier = Modifier
                                            .fillMaxWidth()
                                            .padding(top = 10.dp)
                                            .clip(RoundedCornerShape(ElloRadii.InsetWell))
                                            .background(elloColors.codeWellBg)
                                            .padding(12.dp),
                                    ) {
                                        Row(
                                            modifier = Modifier.fillMaxWidth(),
                                            horizontalArrangement = Arrangement.End,
                                        ) {
                                            Text(
                                                text = "复制",
                                                style = MaterialTheme.typography.labelLarge,
                                                color = elloColors.link,
                                                modifier = Modifier
                                                    .clip(RoundedCornerShape(6.dp))
                                                    .clickable {
                                                        clipboard.setText(AnnotatedString(combinedLog))
                                                    }
                                                    .padding(horizontal = 8.dp, vertical = 4.dp),
                                            )
                                        }
                                        Box(
                                            modifier = Modifier
                                                .fillMaxWidth()
                                                .then(
                                                    if (expandedFullHeight) {
                                                        Modifier
                                                    } else {
                                                        Modifier.heightIn(max = 240.dp)
                                                    },
                                                )
                                                .verticalScroll(rememberScrollState())
                                                .horizontalScroll(rememberScrollState()),
                                        ) {
                                            Text(
                                                text = combinedLog,
                                                style = ElloTheme.monospaceCodeStyle,
                                                color = MaterialTheme.colorScheme.onSurface,
                                            )
                                        }
                                    }
                                }
                            }
                        }
                    }
                }

                Spacer(Modifier.height(20.dp))
            }
        }
    }
}

@Composable
private fun ElloSheetDragHandle() {
    Box(
        modifier = Modifier
            .fillMaxWidth()
            .padding(top = 10.dp, bottom = 6.dp),
        contentAlignment = Alignment.Center,
    ) {
        Box(
            modifier = Modifier
                .width(36.dp)
                .height(4.dp)
                .clip(CircleShape)
                .background(ElloTheme.colors.translucentFill),
        )
    }
}
