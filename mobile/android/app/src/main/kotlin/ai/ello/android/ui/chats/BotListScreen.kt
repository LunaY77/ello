package ai.ello.android.ui.chats

import ai.ello.android.core.database.BotEntity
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
import androidx.compose.material.icons.rounded.Close
import androidx.compose.material.icons.rounded.KeyboardArrowDown
import androidx.compose.material.icons.rounded.Search
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextField
import androidx.compose.material3.TextFieldDefaults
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
 * Team Bots directory screen (`BotListScreen`) rendered with borderless `16.dp` paper-and-ink
 * `ListGroup` containers, circular `BorderlessAvatar`, `66.dp` indented hairlines, and `Needs you`
 * warm amber numeric badges.
 */
@Composable
fun BotListScreen(
    onOpenHostSwitcher: () -> Unit,
    onOpenBotChat: (botId: String, botName: String) -> Unit,
    modifier: Modifier = Modifier,
    viewModel: BotListViewModel = hiltViewModel(),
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
        // Borderless top bar: large title + multi-host subtitle (only when >= 2 hosts) + search
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(start = 16.dp, end = 8.dp, top = 8.dp, bottom = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Column(modifier = Modifier.weight(1f)) {
                Text(
                    text = "Bot",
                    style = MaterialTheme.typography.headlineMedium,
                    color = MaterialTheme.colorScheme.onSurface,
                )
                if (state.hosts.size >= 2 || state.activeHost != null) {
                    Row(
                        modifier = Modifier
                            .clip(RoundedCornerShape(8.dp))
                            .then(
                                if (state.hosts.size >= 2) {
                                    Modifier.clickable(onClick = onOpenHostSwitcher)
                                } else {
                                    Modifier
                                },
                            )
                            .padding(vertical = 3.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        StatusDot(kind = hostDotKind)
                        Spacer(Modifier.width(7.dp))
                        Text(
                            text = state.activeHost?.serverName ?: "未连接主机",
                            style = MaterialTheme.typography.bodySmall,
                            color = MaterialTheme.colorScheme.onSurfaceVariant,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                        if (state.hosts.size >= 2) {
                            Spacer(Modifier.width(3.dp))
                            Icon(
                                imageVector = Icons.Rounded.KeyboardArrowDown,
                                contentDescription = "切换主机",
                                tint = MaterialTheme.colorScheme.onSurfaceVariant,
                                modifier = Modifier.size(16.dp),
                            )
                        }
                    }
                }
            }

            IconButton(
                onClick = viewModel::toggleSearch,
                modifier = Modifier.size(44.dp),
            ) {
                Icon(
                    imageVector = if (state.searchExpanded) Icons.Rounded.Close else Icons.Rounded.Search,
                    contentDescription = "搜索",
                    tint = MaterialTheme.colorScheme.onSurfaceVariant,
                    modifier = Modifier.size(21.dp),
                )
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
            val syncedLabel = calm.lastSyncedLabel
            val msg = if (syncedLabel != null) {
                "已离线 · 显示缓存于 $syncedLabel"
            } else {
                "已离线 · 显示本地缓存"
            }
            OfflineStatusBanner(
                onRetry = viewModel::retrySync,
                message = msg,
            )
        }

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
                                .clickable { viewModel.updateSearchQuery("") }
                                .padding(horizontal = 10.dp, vertical = 6.dp),
                        )
                    }
                }
            }
        } else {
            LazyColumn(
                modifier = Modifier.fillMaxSize(),
                contentPadding = PaddingValues(start = 16.dp, end = 16.dp, bottom = 24.dp),
            ) {
                state.sections.forEachIndexed { sectionIndex, section ->
                    item(key = "header_${section.id}") {
                        SectionHeader(
                            title = section.title,
                            isFirst = sectionIndex == 0,
                            trailingText = section.bots.size.toString(),
                            onClick = { viewModel.toggleFolder(section.id) },
                        )
                    }
                    if (!section.collapsed) {
                        item(key = "group_${section.id}") {
                            BorderlessListGroup {
                                section.bots.forEachIndexed { botIdx, bot ->
                                    if (botIdx > 0) {
                                        IndentedHairlineDivider(startIndent = HairlineIndents.Avatar38)
                                    }
                                    BotListRow(
                                        bot = bot,
                                        onClick = { onOpenBotChat(bot.id, bot.name) },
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
private fun BotListRow(
    bot: BotEntity,
    onClick: () -> Unit,
) {
    val elloColors = ElloTheme.colors
    val statusDot = if (bot.activeRunCount > 0) StatusDotKind.RUNNING else null
    val pureName = bot.name.removePrefix("@")
    val previewText = when {
        bot.currentActivity.isNotBlank() -> bot.currentActivity
        bot.lastPreview.isNotBlank() -> bot.lastPreview
        bot.role.isNotBlank() -> bot.role
        else -> bot.defaultHarnessId
    }

    Row(
        modifier = Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 64.dp)
            .clickable(onClick = onClick)
            .padding(horizontal = 16.dp, vertical = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        BorderlessAvatar(
            name = pureName,
            avatarRef = bot.avatarRef,
            size = 38.dp,
            paused = bot.paused,
            statusDot = statusDot,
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
                    text = pureName,
                    style = MaterialTheme.typography.titleSmall,
                    color = MaterialTheme.colorScheme.onSurface,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                val trailingMeta = when {
                    bot.paused -> "已暂停"
                    bot.lastActivityAt.isNotBlank() -> bot.lastActivityAt
                    else -> ""
                }
                if (trailingMeta.isNotEmpty()) {
                    Spacer(Modifier.width(8.dp))
                    Text(
                        text = trailingMeta,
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
                    text = previewText,
                    style = MaterialTheme.typography.bodyMedium,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )

                // Unread priority: NeedsYouNumericBadge > plain unread number > none
                when {
                    bot.pendingInboxCount > 0 -> {
                        Spacer(Modifier.width(8.dp))
                        NeedsYouNumericBadge(count = bot.pendingInboxCount)
                    }
                    bot.unreadSessionCount > 0 -> {
                        Spacer(Modifier.width(8.dp))
                        Text(
                            text = bot.unreadSessionCount.toString(),
                            style = MaterialTheme.typography.labelMedium,
                            color = if (bot.muted) elloColors.textMuted else MaterialTheme.colorScheme.onSurfaceVariant,
                        )
                    }
                }
            }
        }
    }
}
