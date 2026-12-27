package ai.ello.android.ui.bots

import ai.ello.android.core.designsystem.BorderlessAvatar
import ai.ello.android.core.designsystem.BorderlessListGroup
import ai.ello.android.core.designsystem.ElloRadii
import ai.ello.android.core.designsystem.ElloTheme
import ai.ello.android.core.designsystem.HairlineIndents
import ai.ello.android.core.designsystem.IndentedHairlineDivider
import ai.ello.android.core.designsystem.NeedsYouNumericBadge
import ai.ello.android.core.designsystem.OfflineStatusBanner
import ai.ello.android.core.designsystem.SectionHeader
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
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.DesktopWindows
import androidx.compose.material.icons.rounded.Close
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
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.hilt.navigation.compose.hiltViewModel
import androidx.lifecycle.compose.collectAsStateWithLifecycle

/**
 * Primary Tab 2 (`02-bots-directory`): folder-grouped borderless directory of all enabled Bots,
 * with collapsible folder headers, inline search, quiet `已暂停` text (62% avatar opacity),
 * and 3-tier unread indicators (amber badge > plain unread count > none).
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun BotsDirectoryScreen(
    onOpenHostsSettings: () -> Unit,
    onOpenBotChat: (botId: String, botName: String) -> Unit,
    modifier: Modifier = Modifier,
    viewModel: BotsDirectoryViewModel = hiltViewModel(),
) {
    val state by viewModel.uiState.collectAsStateWithLifecycle()
    val elloColors = ElloTheme.colors

    Column(
        modifier = modifier
            .fillMaxSize()
            .background(elloColors.groupedPage),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(start = 16.dp, end = 6.dp, top = 8.dp, bottom = 4.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Text(
                text = "Bot",
                style = MaterialTheme.typography.headlineMedium,
                color = MaterialTheme.colorScheme.onSurface,
            )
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
                        text = "搜索 Bot 名称或职责",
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
            if (state.sections.isEmpty()) {
                Box(
                    modifier = Modifier.fillMaxSize(),
                    contentAlignment = Alignment.Center,
                ) {
                    Column(horizontalAlignment = Alignment.CenterHorizontally) {
                        Text(
                            text = if (state.searchQuery.isNotBlank()) "未找到匹配的 Bot" else "暂无可用 Bot",
                            style = MaterialTheme.typography.bodyMedium,
                            color = MaterialTheme.colorScheme.onSurfaceVariant,
                        )
                        if (state.searchQuery.isNotBlank()) {
                            Spacer(Modifier.height(6.dp))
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
            } else {
                LazyColumn(
                    modifier = Modifier.fillMaxSize(),
                    contentPadding = PaddingValues(start = 16.dp, end = 16.dp, bottom = 104.dp),
                ) {
                    state.sections.forEachIndexed { sectionIdx, section ->
                        item(key = "folder_header_${section.id}") {
                            SectionHeader(
                                title = section.title,
                                isFirst = sectionIdx == 0,
                                trailingText = section.totalCount.toString(),
                                onClick = { viewModel.toggleFolder(section.id) },
                            )
                        }
                        if (!section.collapsed) {
                            item(key = "folder_group_${section.id}") {
                                BorderlessListGroup {
                                    section.items.forEachIndexed { rowIdx, item ->
                                        if (rowIdx > 0) {
                                            IndentedHairlineDivider(startIndent = HairlineIndents.Avatar38)
                                        }
                                        BotsDirectoryRow(
                                            item = item,
                                            onClick = { onOpenBotChat(item.botId, item.pureName) },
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
}

@Composable
private fun BotsDirectoryRow(
    item: BotsDirectoryItem,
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
            name = item.pureName,
            avatarRef = item.avatarRef,
            size = 38.dp,
            paused = item.isPaused,
            statusDot = if (item.isRunning) StatusDotKind.RUNNING else null,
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
                    text = item.pureName,
                    style = MaterialTheme.typography.titleSmall,
                    color = MaterialTheme.colorScheme.onSurface,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                if (item.timeLabel.isNotBlank()) {
                    Spacer(Modifier.width(8.dp))
                    Text(
                        text = item.timeLabel,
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
                    text = item.previewText,
                    style = MaterialTheme.typography.bodyMedium,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                when (val unread = item.unreadIndicator) {
                    is BotUnreadIndicator.NeedsYou -> {
                        Spacer(Modifier.width(8.dp))
                        NeedsYouNumericBadge(count = unread.count)
                    }
                    is BotUnreadIndicator.PlainUnread -> {
                        Spacer(Modifier.width(8.dp))
                        Text(
                            text = unread.count.toString(),
                            style = MaterialTheme.typography.labelMedium,
                            color = if (unread.muted) {
                                elloColors.textMuted
                            } else {
                                MaterialTheme.colorScheme.onSurfaceVariant
                            },
                        )
                    }
                    BotUnreadIndicator.None -> Unit
                }
            }
        }
    }
}
