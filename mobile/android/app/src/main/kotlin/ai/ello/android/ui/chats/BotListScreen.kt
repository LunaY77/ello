package ai.ello.android.ui.chats

import ai.ello.android.core.database.BotEntity
import ai.ello.android.core.designsystem.ElloTheme
import ai.ello.android.core.designsystem.OfflineStatusBanner
import ai.ello.android.core.designsystem.PendingDecisionMicroPill
import ai.ello.android.core.designsystem.StatusDot
import ai.ello.android.core.designsystem.StatusDotKind
import ai.ello.android.core.model.SyncConnectionState
import androidx.compose.animation.AnimatedVisibility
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
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.Close
import androidx.compose.material.icons.rounded.ExpandLess
import androidx.compose.material.icons.rounded.ExpandMore
import androidx.compose.material.icons.rounded.KeyboardArrowDown
import androidx.compose.material.icons.rounded.Search
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.OutlinedTextFieldDefaults
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.hilt.navigation.compose.hiltViewModel
import androidx.lifecycle.compose.collectAsStateWithLifecycle

/**
 * Tab 1 — Default Chats landing screen (`BotListScreen`).
 *
 * Displays pure Bot names (strictly no `@` prefix) grouped by single-level folders,
 * top host-switcher trigger, inline search, and 3-tier unread indicators.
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

    val hostDotKind = when (state.connectionState) {
        SyncConnectionState.Connected -> StatusDotKind.SUCCESS
        SyncConnectionState.Connecting -> StatusDotKind.RUNNING
        is SyncConnectionState.OfflineReconnecting,
        is SyncConnectionState.Unauthorized401,
        -> StatusDotKind.ERROR
        SyncConnectionState.Idle -> StatusDotKind.IDLE
    }

    Column(
        modifier = modifier
            .fillMaxSize()
            .background(MaterialTheme.colorScheme.background),
    ) {
        // 52dp TopAppBar: [7dp dot + Host Name + chevron] on left, Search icon on right
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .height(52.dp)
                .padding(horizontal = 14.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Row(
                modifier = Modifier
                    .clip(RoundedCornerShape(8.dp))
                    .clickable(onClick = onOpenHostSwitcher)
                    .padding(horizontal = 4.dp, vertical = 6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                StatusDot(kind = hostDotKind)
                Spacer(Modifier.width(8.dp))
                Text(
                    text = state.activeHost?.serverName ?: "未连接主脑",
                    style = MaterialTheme.typography.titleMedium,
                    color = MaterialTheme.colorScheme.onBackground,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                Spacer(Modifier.width(4.dp))
                Icon(
                    imageVector = Icons.Rounded.KeyboardArrowDown,
                    contentDescription = "切换主脑",
                    tint = MaterialTheme.colorScheme.onSurfaceVariant,
                    modifier = Modifier.size(18.dp),
                )
            }

            IconButton(
                onClick = viewModel::toggleSearch,
                modifier = Modifier.size(44.dp),
            ) {
                Icon(
                    imageVector = if (state.searchExpanded) Icons.Rounded.Close else Icons.Rounded.Search,
                    contentDescription = "搜索",
                    tint = MaterialTheme.colorScheme.onSurfaceVariant,
                    modifier = Modifier.size(20.dp),
                )
            }
        }
        HorizontalDivider(thickness = 1.dp, color = MaterialTheme.colorScheme.outlineVariant)

        AnimatedVisibility(visible = state.searchExpanded) {
            OutlinedTextField(
                value = state.searchQuery,
                onValueChange = viewModel::updateSearchQuery,
                placeholder = {
                    Text(
                        text = "搜索 Bot 或角色",
                        style = MaterialTheme.typography.bodyMedium,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                    )
                },
                singleLine = true,
                shape = RoundedCornerShape(10.dp),
                colors = OutlinedTextFieldDefaults.colors(
                    focusedContainerColor = elloColors.mutedSurface,
                    unfocusedContainerColor = elloColors.mutedSurface,
                    focusedBorderColor = MaterialTheme.colorScheme.outline,
                    unfocusedBorderColor = MaterialTheme.colorScheme.outlineVariant,
                ),
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 14.dp, vertical = 8.dp),
            )
        }

        if (state.connectionState is SyncConnectionState.OfflineReconnecting) {
            OfflineStatusBanner(onRetry = viewModel::retrySync)
        }

        if (state.sections.isEmpty()) {
            Box(
                modifier = Modifier.fillMaxSize(),
                contentAlignment = Alignment.Center,
            ) {
                Text(
                    text = if (state.searchQuery.isNotBlank()) "无匹配 Bot" else "暂无可用 Bot",
                    style = MaterialTheme.typography.bodyMedium,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
        } else {
            LazyColumn(
                modifier = Modifier.fillMaxSize(),
                contentPadding = PaddingValues(bottom = 16.dp),
            ) {
                state.sections.forEach { section ->
                    item(key = "header_${section.id}") {
                        FolderSectionHeader(
                            title = section.title,
                            count = section.bots.size,
                            collapsed = section.collapsed,
                            onClick = { viewModel.toggleFolder(section.id) },
                        )
                    }
                    if (!section.collapsed) {
                        items(
                            items = section.bots,
                            key = { "bot_${it.hostProfileId}_${it.id}" },
                        ) { bot ->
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

@Composable
private fun FolderSectionHeader(
    title: String,
    count: Int,
    collapsed: Boolean,
    onClick: () -> Unit,
) {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clickable(onClick = onClick)
            .padding(horizontal = 14.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Icon(
                imageVector = if (collapsed) Icons.Rounded.ExpandMore else Icons.Rounded.ExpandLess,
                contentDescription = null,
                tint = MaterialTheme.colorScheme.onSurfaceVariant,
                modifier = Modifier.size(16.dp),
            )
            Spacer(Modifier.width(6.dp))
            Text(
                text = title,
                style = MaterialTheme.typography.labelMedium,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
        }
        Text(
            text = count.toString(),
            style = MaterialTheme.typography.labelMedium,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
    }
}

@Composable
private fun BotListRow(
    bot: BotEntity,
    onClick: () -> Unit,
) {
    val elloColors = ElloTheme.colors
    val dotKind = when {
        bot.activeRunCount > 0 -> StatusDotKind.RUNNING
        bot.pendingInboxCount > 0 -> StatusDotKind.WARNING
        bot.paused -> StatusDotKind.IDLE
        else -> StatusDotKind.IDLE
    }
    // Strictly pure Bot name without '@' prefix
    val pureName = bot.name.removePrefix("@")
    val monogram = pureName.take(2).uppercase()

    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clickable(onClick = onClick)
            .padding(horizontal = 14.dp, vertical = 11.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Box(modifier = Modifier.size(38.dp)) {
            Box(
                modifier = Modifier
                    .size(38.dp)
                    .clip(RoundedCornerShape(10.dp))
                    .background(elloColors.secondarySurface),
                contentAlignment = Alignment.Center,
            ) {
                Text(
                    text = monogram,
                    style = MaterialTheme.typography.labelMedium.copy(
                        fontWeight = FontWeight.SemiBold,
                        color = MaterialTheme.colorScheme.onBackground,
                    ),
                )
            }
            StatusDot(
                kind = dotKind,
                size = 7.dp,
                ringColor = MaterialTheme.colorScheme.background,
                modifier = Modifier.align(Alignment.BottomEnd),
            )
        }

        Spacer(Modifier.width(12.dp))

        Column(modifier = Modifier.weight(1f)) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Text(
                    text = pureName,
                    style = MaterialTheme.typography.titleSmall.copy(fontSize = 14.sp),
                    color = MaterialTheme.colorScheme.onBackground,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                if (bot.lastActivityAt.isNotBlank()) {
                    Spacer(Modifier.width(8.dp))
                    Text(
                        text = bot.lastActivityAt,
                        style = MaterialTheme.typography.labelSmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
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
                    text = bot.lastPreview.ifBlank { bot.role.ifBlank { bot.defaultHarnessId } },
                    style = MaterialTheme.typography.bodyMedium,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )

                // 3-tier unread priority: PendingDecisionMicroPill > high-contrast unread > muted unread
                when {
                    bot.pendingInboxCount > 0 -> {
                        Spacer(Modifier.width(8.dp))
                        PendingDecisionMicroPill(count = bot.pendingInboxCount)
                    }
                    bot.unreadSessionCount > 0 -> {
                        Spacer(Modifier.width(8.dp))
                        Box(
                            modifier = Modifier
                                .height(18.dp)
                                .clip(CircleShape)
                                .background(
                                    if (bot.muted) elloColors.secondarySurface else MaterialTheme.colorScheme.primary,
                                )
                                .padding(horizontal = 6.dp),
                            contentAlignment = Alignment.Center,
                        ) {
                            Text(
                                text = bot.unreadSessionCount.toString(),
                                style = MaterialTheme.typography.labelSmall.copy(
                                    fontSize = 10.5.sp,
                                    color = if (bot.muted) {
                                        MaterialTheme.colorScheme.onSurfaceVariant
                                    } else {
                                        MaterialTheme.colorScheme.onPrimary
                                    },
                                ),
                            )
                        }
                    }
                }
            }
        }
    }
}
