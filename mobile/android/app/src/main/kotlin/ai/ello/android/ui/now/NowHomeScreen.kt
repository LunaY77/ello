package ai.ello.android.ui.now

import ai.ello.android.core.designsystem.BorderlessAvatar
import ai.ello.android.core.designsystem.BorderlessListGroup
import ai.ello.android.core.designsystem.ElloRadii
import ai.ello.android.core.designsystem.ElloTheme
import ai.ello.android.core.designsystem.HairlineIndents
import ai.ello.android.core.designsystem.IndentedHairlineDivider
import ai.ello.android.core.designsystem.NeedsYouNumericBadge
import ai.ello.android.core.designsystem.OfflineStatusBanner
import ai.ello.android.core.designsystem.SectionHeader
import ai.ello.android.core.designsystem.StatusDot
import ai.ello.android.core.designsystem.StatusDotKind
import ai.ello.android.core.model.CalmConnectionState
import ai.ello.android.ui.common.ElloUiFormatters
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.DesktopWindows
import androidx.compose.material.icons.rounded.ChevronRight
import androidx.compose.material.icons.rounded.Close
import androidx.compose.material.icons.rounded.KeyboardArrowDown
import androidx.compose.material.icons.rounded.Search
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextField
import androidx.compose.material3.TextFieldDefaults
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.hilt.navigation.compose.hiltViewModel
import androidx.lifecycle.compose.collectAsStateWithLifecycle

/**
 * Primary Tab 1 (`01-now-home`): borderless paper-and-ink home screen displaying the multi-host
 * subtitle (only when >= 2 hosts are paired), auto-hiding `待你处理` entry, `进行中` live runs,
 * and the flat `团队 Bot` group.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun NowHomeScreen(
    onOpenDeck: () -> Unit,
    onOpenHostSwitcher: () -> Unit,
    onOpenHostsSettings: () -> Unit,
    onOpenBotChat: (botId: String, botName: String, sessionId: String?) -> Unit,
    modifier: Modifier = Modifier,
    viewModel: NowHomeViewModel = hiltViewModel(),
) {
    val state by viewModel.uiState.collectAsStateWithLifecycle()
    val elloColors = ElloTheme.colors

    val hostDotKind = when (state.calmConnectionState) {
        CalmConnectionState.Connected -> StatusDotKind.SUCCESS
        CalmConnectionState.Connecting -> StatusDotKind.RUNNING
        is CalmConnectionState.OfflineCached -> StatusDotKind.IDLE
        is CalmConnectionState.Unauthorized401 -> StatusDotKind.ERROR
    }

    Column(
        modifier = modifier
            .fillMaxSize()
            .background(elloColors.groupedPage),
    ) {
        // Borderless top bar: `此刻` (26sp Bold) + multi-host subtitle (only when >= 2 hosts) + search & host icons
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(start = 16.dp, end = 6.dp, top = 8.dp, bottom = 4.dp),
            verticalAlignment = Alignment.Top,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Column(modifier = Modifier.weight(1f)) {
                Text(
                    text = "此刻",
                    style = MaterialTheme.typography.headlineMedium,
                    color = MaterialTheme.colorScheme.onSurface,
                )
                val activeHost = state.activeHost
                if (state.showMultiHostSwitch && activeHost != null) {
                    Row(
                        modifier = Modifier
                            .clip(RoundedCornerShape(8.dp))
                            .clickable(onClick = onOpenHostSwitcher)
                            .padding(vertical = 4.dp, horizontal = 2.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        StatusDot(kind = hostDotKind)
                        Spacer(Modifier.width(7.dp))
                        Text(
                            text = activeHost.serverName,
                            style = MaterialTheme.typography.bodyMedium,
                            color = MaterialTheme.colorScheme.onSurfaceVariant,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                        Spacer(Modifier.width(2.dp))
                        Icon(
                            imageVector = Icons.Rounded.KeyboardArrowDown,
                            contentDescription = "切换主机",
                            tint = MaterialTheme.colorScheme.onSurfaceVariant,
                            modifier = Modifier.size(16.dp),
                        )
                    }
                }
            }

            Row(verticalAlignment = Alignment.CenterVertically) {
                IconButton(
                    onClick = viewModel::toggleSearch,
                    modifier = Modifier.size(44.dp),
                ) {
                    Icon(
                        imageVector = if (state.searchExpanded) Icons.Rounded.Close else Icons.Rounded.Search,
                        contentDescription = "搜索",
                        tint = MaterialTheme.colorScheme.onSurface,
                        modifier = Modifier.size(22.dp),
                    )
                }
                IconButton(
                    onClick = onOpenHostsSettings,
                    modifier = Modifier.size(44.dp),
                ) {
                    Icon(
                        imageVector = Icons.Outlined.DesktopWindows,
                        contentDescription = "主机与设置",
                        tint = MaterialTheme.colorScheme.onSurface,
                        modifier = Modifier.size(21.dp),
                    )
                }
            }
        }

        AnimatedVisibility(visible = state.searchExpanded) {
            TextField(
                value = state.searchQuery,
                onValueChange = viewModel::updateSearchQuery,
                placeholder = {
                    Text(
                        text = "搜索进行中任务或 Bot",
                        style = MaterialTheme.typography.bodyMedium,
                        color = elloColors.textMuted,
                    )
                },
                singleLine = true,
                shape = RoundedCornerShape(ElloRadii.ActionButton),
                colors = TextFieldDefaults.colors(
                    focusedContainerColor = elloColors.surfaceGroup,
                    unfocusedContainerColor = elloColors.surfaceGroup,
                    focusedIndicatorColor = Color.Transparent,
                    unfocusedIndicatorColor = Color.Transparent,
                    disabledIndicatorColor = Color.Transparent,
                ),
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 16.dp, vertical = 6.dp),
            )
        }

        val calm = state.calmConnectionState
        if (calm is CalmConnectionState.OfflineCached) {
            OfflineStatusBanner(
                onRetry = viewModel::retrySync,
                message = ElloUiFormatters.offlineBannerMessage(calm),
            )
        }

        PullToRefreshBox(
            isRefreshing = state.isRefreshing,
            onRefresh = viewModel::refresh,
            modifier = Modifier.weight(1f),
        ) {
            if (state.showColdStartSkeleton) {
                ColdStartSkeletonList()
            } else {
                LazyColumn(
                    modifier = Modifier.fillMaxSize(),
                    contentPadding = PaddingValues(start = 16.dp, end = 16.dp, top = 8.dp, bottom = 104.dp),
                ) {
                    // Auto-hiding top borderless `待你处理` entry card
                    if (state.pendingNeedsYouCount > 0 && state.searchQuery.isBlank()) {
                        item(key = "needs_you_entry") {
                            BorderlessListGroup {
                                Row(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .defaultMinSize(minHeight = 68.dp)
                                        .clickable(onClick = onOpenDeck)
                                        .padding(horizontal = 16.dp, vertical = 14.dp),
                                    verticalAlignment = Alignment.CenterVertically,
                                ) {
                                    NeedsYouNumericBadge(
                                        count = state.pendingNeedsYouCount,
                                        large = true,
                                    )
                                    Spacer(Modifier.width(14.dp))
                                    Column(modifier = Modifier.weight(1f)) {
                                        Text(
                                            text = "待你处理",
                                            style = MaterialTheme.typography.titleSmall.copy(
                                                fontWeight = FontWeight.SemiBold,
                                            ),
                                            color = MaterialTheme.colorScheme.onSurface,
                                            maxLines = 1,
                                        )
                                        val summary = state.latestNeedsYouSummary
                                        if (!summary.isNullOrBlank()) {
                                            Spacer(Modifier.height(2.dp))
                                            Text(
                                                text = summary,
                                                style = MaterialTheme.typography.bodyMedium,
                                                color = MaterialTheme.colorScheme.onSurfaceVariant,
                                                maxLines = 1,
                                                overflow = TextOverflow.Ellipsis,
                                            )
                                        }
                                    }
                                    Spacer(Modifier.width(8.dp))
                                    Icon(
                                        imageVector = Icons.Rounded.ChevronRight,
                                        contentDescription = "进入移动一叠",
                                        tint = elloColors.textMuted,
                                        modifier = Modifier.size(20.dp),
                                    )
                                }
                            }
                        }
                    }

                    // Auto-collapsing `进行中` group
                    if (state.inProgressRows.isNotEmpty()) {
                        item(key = "header_in_progress") {
                            SectionHeader(
                                title = "进行中",
                                isFirst = state.pendingNeedsYouCount == 0 || state.searchQuery.isNotBlank(),
                            )
                        }
                        item(key = "group_in_progress") {
                            BorderlessListGroup {
                                state.inProgressRows.forEachIndexed { idx, row ->
                                    if (idx > 0) {
                                        IndentedHairlineDivider(startIndent = HairlineIndents.Avatar38)
                                    }
                                    NowInProgressItemRow(
                                        row = row,
                                        onClick = { onOpenBotChat(row.botId, row.botName, row.sessionId) },
                                    )
                                }
                            }
                        }
                    }

                    // `团队 Bot` group
                    if (state.teamBotRows.isNotEmpty()) {
                        item(key = "header_team_bots") {
                            SectionHeader(
                                title = "团队 Bot",
                                isFirst = state.inProgressRows.isEmpty() &&
                                    (state.pendingNeedsYouCount == 0 || state.searchQuery.isNotBlank()),
                            )
                        }
                        item(key = "group_team_bots") {
                            BorderlessListGroup {
                                state.teamBotRows.forEachIndexed { idx, bot ->
                                    if (idx > 0) {
                                        IndentedHairlineDivider(startIndent = HairlineIndents.Avatar38)
                                    }
                                    NowTeamBotItemRow(
                                        bot = bot,
                                        onClick = { onOpenBotChat(bot.botId, bot.botName, null) },
                                    )
                                }
                            }
                        }
                    } else if (state.inProgressRows.isEmpty()) {
                        item(key = "empty_now") {
                            Column(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .padding(top = 80.dp),
                                horizontalAlignment = Alignment.CenterHorizontally,
                                verticalArrangement = Arrangement.spacedBy(8.dp),
                            ) {
                                Text(
                                    text = if (state.searchQuery.isNotBlank()) "未找到匹配的内容" else "当前暂无团队 Bot",
                                    style = MaterialTheme.typography.bodyMedium,
                                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                                )
                                if (state.searchQuery.isNotBlank()) {
                                    Text(
                                        text = "清除筛选",
                                        style = MaterialTheme.typography.labelLarge,
                                        color = elloColors.link,
                                        modifier = Modifier
                                            .clip(RoundedCornerShape(8.dp))
                                            .clickable(onClick = viewModel::clearSearch)
                                            .padding(horizontal = 10.dp, vertical = 6.dp),
                                    )
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun NowInProgressItemRow(
    row: NowInProgressRow,
    onClick: () -> Unit,
) {
    val elloColors = ElloTheme.colors
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 64.dp)
            .clickable(onClick = onClick)
            .padding(horizontal = 16.dp, vertical = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        BorderlessAvatar(
            name = row.botName,
            avatarRef = row.avatarRef,
            size = 38.dp,
            statusDot = StatusDotKind.RUNNING,
            statusRingColor = elloColors.surfaceGroup,
        )
        Spacer(Modifier.width(12.dp))
        Column(modifier = Modifier.weight(1f)) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Text(
                    text = row.botName,
                    style = MaterialTheme.typography.titleSmall,
                    color = MaterialTheme.colorScheme.onSurface,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                if (row.timeLabel.isNotBlank()) {
                    Spacer(Modifier.width(8.dp))
                    Text(
                        text = row.timeLabel,
                        style = MaterialTheme.typography.bodySmall,
                        color = elloColors.textMuted,
                    )
                }
            }
            Spacer(Modifier.height(3.dp))
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Text(
                    text = row.activityText,
                    style = MaterialTheme.typography.bodyMedium,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                val progress = row.progressLabel
                if (!progress.isNullOrBlank()) {
                    Spacer(Modifier.width(8.dp))
                    Text(
                        text = progress,
                        style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                        color = elloColors.link,
                    )
                }
            }
        }
    }
}

@Composable
private fun NowTeamBotItemRow(
    bot: NowTeamBotRow,
    onClick: () -> Unit,
) {
    val elloColors = ElloTheme.colors
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 64.dp)
            .clickable(onClick = onClick)
            .padding(horizontal = 16.dp, vertical = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        BorderlessAvatar(
            name = bot.botName,
            avatarRef = bot.avatarRef,
            size = 38.dp,
            paused = bot.isPaused,
            statusDot = if (bot.isRunning) StatusDotKind.RUNNING else null,
            statusRingColor = elloColors.surfaceGroup,
        )
        Spacer(Modifier.width(12.dp))
        Column(modifier = Modifier.weight(1f)) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Text(
                    text = bot.botName,
                    style = MaterialTheme.typography.titleSmall,
                    color = MaterialTheme.colorScheme.onSurface,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                if (bot.timeLabel.isNotBlank()) {
                    Spacer(Modifier.width(8.dp))
                    Text(
                        text = bot.timeLabel,
                        style = MaterialTheme.typography.bodySmall,
                        color = elloColors.textMuted,
                    )
                }
            }
            Spacer(Modifier.height(3.dp))
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Text(
                    text = bot.previewText,
                    style = MaterialTheme.typography.bodyMedium,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                if (bot.pendingNeedsYouCount > 0) {
                    Spacer(Modifier.width(8.dp))
                    NeedsYouNumericBadge(count = bot.pendingNeedsYouCount)
                }
            }
        }
    }
}

@Composable
private fun ColdStartSkeletonList() {
    val elloColors = ElloTheme.colors
    Column(
        modifier = Modifier
            .fillMaxSize()
            .padding(horizontal = 16.dp, vertical = 12.dp),
        verticalArrangement = Arrangement.spacedBy(16.dp),
    ) {
        BorderlessListGroup {
            repeat(4) { idx ->
                if (idx > 0) {
                    IndentedHairlineDivider(startIndent = HairlineIndents.Avatar38)
                }
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .height(64.dp)
                        .padding(horizontal = 16.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Box(
                        modifier = Modifier
                            .size(38.dp)
                            .clip(CircleShape)
                            .background(elloColors.translucentFill),
                    )
                    Spacer(Modifier.width(12.dp))
                    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                        Box(
                            modifier = Modifier
                                .width(110.dp)
                                .height(13.dp)
                                .clip(RoundedCornerShape(6.dp))
                                .background(elloColors.translucentFill),
                        )
                        Box(
                            modifier = Modifier
                                .width(200.dp)
                                .height(11.dp)
                                .clip(RoundedCornerShape(6.dp))
                                .background(elloColors.translucentFill),
                        )
                    }
                }
            }
        }
    }
}
