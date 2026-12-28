package ai.ello.android.ui.tasks

import ai.ello.android.core.designsystem.BorderlessAvatar
import ai.ello.android.core.designsystem.BorderlessListGroup
import ai.ello.android.core.designsystem.ElloRadii
import ai.ello.android.core.designsystem.ElloTheme
import ai.ello.android.core.designsystem.HairlineIndents
import ai.ello.android.core.designsystem.IndentedHairlineDivider
import ai.ello.android.core.designsystem.NeedsYouNumericBadge
import ai.ello.android.core.designsystem.OfflineStatusBanner
import ai.ello.android.core.designsystem.StatusDot
import ai.ello.android.core.designsystem.StatusDotKind
import ai.ello.android.core.model.CalmConnectionState
import ai.ello.android.ui.common.ElloUiFormatters
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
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
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.DesktopWindows
import androidx.compose.material.icons.rounded.Check
import androidx.compose.material.icons.rounded.Close
import androidx.compose.material.icons.rounded.KeyboardArrowDown
import androidx.compose.material.icons.rounded.Search
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.material3.TextField
import androidx.compose.material3.TextFieldDefaults
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.hilt.navigation.compose.hiltViewModel
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import kotlinx.coroutines.flow.distinctUntilChanged

/**
 * Primary Tab 3 (`03-tasks-flat-list`): 100% flat left-aligned task list with a lightweight
 * single-row filter bar (`全部` / `待拍板` / `进行中` / `已完成` + `Bot ▾` bottom picker) and
 * zero hierarchy indentation, zero short codes, and zero bordered pills.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun TasksListScreen(
    onOpenHostsSettings: () -> Unit,
    onOpenTaskDetail: (itemId: String, siblingIds: List<String>) -> Unit,
    modifier: Modifier = Modifier,
    initialBotFilterId: String? = null,
    viewModel: TasksListViewModel = hiltViewModel(),
) {
    val state by viewModel.uiState.collectAsStateWithLifecycle()
    val elloColors = ElloTheme.colors
    var showBotPickerSheet by remember { mutableStateOf(false) }

    LaunchedEffect(initialBotFilterId) {
        if (!initialBotFilterId.isNullOrBlank()) {
            viewModel.selectBot(initialBotFilterId)
        }
    }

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
                text = "任务",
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
                        text = "搜索任务标题或负责 Bot",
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

        // Single-row lightweight filter bar (active item uses translucentFill; right plain-text `Bot ▾`)
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(start = 16.dp, end = 12.dp, top = 4.dp, bottom = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Row(
                modifier = Modifier
                    .weight(1f)
                    .horizontalScroll(rememberScrollState()),
                horizontalArrangement = Arrangement.spacedBy(4.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                TaskStatusFilter.entries.forEach { filter ->
                    val selected = state.selectedStatus == filter
                    Box(
                        modifier = Modifier
                            .clip(RoundedCornerShape(18.dp))
                            .background(if (selected) elloColors.translucentFill else Color.Transparent)
                            .clickable { viewModel.selectStatus(filter) }
                            .padding(horizontal = 13.dp, vertical = 7.dp),
                        contentAlignment = Alignment.Center,
                    ) {
                        Text(
                            text = filter.label,
                            style = MaterialTheme.typography.labelLarge.copy(
                                fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
                            ),
                            color = if (selected) {
                                MaterialTheme.colorScheme.onSurface
                            } else {
                                MaterialTheme.colorScheme.onSurfaceVariant
                            },
                            maxLines = 1,
                        )
                    }
                }
            }

            Spacer(Modifier.width(8.dp))

            Row(
                modifier = Modifier
                    .defaultMinSize(minHeight = 36.dp)
                    .clip(RoundedCornerShape(10.dp))
                    .clickable { showBotPickerSheet = true }
                    .padding(horizontal = 8.dp, vertical = 6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(
                    text = state.selectedBotName ?: "Bot",
                    style = MaterialTheme.typography.labelLarge.copy(
                        fontWeight = if (state.selectedBotId != null) FontWeight.SemiBold else FontWeight.Medium,
                    ),
                    color = if (state.selectedBotId != null) {
                        elloColors.link
                    } else {
                        MaterialTheme.colorScheme.onSurfaceVariant
                    },
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                Icon(
                    imageVector = Icons.Rounded.KeyboardArrowDown,
                    contentDescription = "按 Bot 筛选",
                    tint = if (state.selectedBotId != null) {
                        elloColors.link
                    } else {
                        MaterialTheme.colorScheme.onSurfaceVariant
                    },
                    modifier = Modifier.size(16.dp),
                )
            }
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
            if (state.items.isEmpty()) {
                Box(
                    modifier = Modifier.fillMaxSize(),
                    contentAlignment = Alignment.Center,
                ) {
                    Column(horizontalAlignment = Alignment.CenterHorizontally) {
                        Text(
                            text = "当前筛选下暂无任务",
                            style = MaterialTheme.typography.bodyMedium,
                            color = MaterialTheme.colorScheme.onSurfaceVariant,
                        )
                        if (
                            state.selectedStatus != TaskStatusFilter.ALL ||
                            state.selectedBotId != null ||
                            state.searchQuery.isNotBlank()
                        ) {
                            Spacer(Modifier.height(6.dp))
                            Text(
                                text = "查看全部",
                                style = MaterialTheme.typography.labelLarge,
                                color = elloColors.link,
                                modifier = Modifier
                                    .clip(RoundedCornerShape(8.dp))
                                    .clickable(onClick = viewModel::clearAllFilters)
                                    .padding(horizontal = 10.dp, vertical = 6.dp),
                            )
                        }
                    }
                }
            } else {
                val listState = rememberLazyListState()
                val lastIdx = state.items.lastIndex

                LaunchedEffect(listState) {
                    snapshotFlow {
                        val layout = listState.layoutInfo
                        val lastVisible = layout.visibleItemsInfo.lastOrNull()?.index ?: -1
                        lastVisible to layout.totalItemsCount
                    }
                        .distinctUntilChanged()
                        .collect { (lastVisible, totalCount) ->
                            if (totalCount > 0 && lastVisible >= totalCount - 4) {
                                viewModel.loadNextPage()
                            }
                        }
                }

                LazyColumn(
                    state = listState,
                    modifier = Modifier.fillMaxSize(),
                    contentPadding = PaddingValues(start = 16.dp, end = 16.dp, top = 4.dp, bottom = 104.dp),
                ) {
                    itemsIndexed(items = state.items, key = { _, row -> row.id }) { idx, row ->
                        val shape = RoundedCornerShape(
                            topStart = if (idx == 0) ElloRadii.ListGroup else 0.dp,
                            topEnd = if (idx == 0) ElloRadii.ListGroup else 0.dp,
                            bottomStart = if (idx == lastIdx) ElloRadii.ListGroup else 0.dp,
                            bottomEnd = if (idx == lastIdx) ElloRadii.ListGroup else 0.dp,
                        )
                        Column(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(shape)
                                .background(elloColors.surfaceGroup),
                        ) {
                            if (idx > 0) {
                                IndentedHairlineDivider(startIndent = HairlineIndents.StatusDot7)
                            }
                            FlatTaskListRow(
                                row = row,
                                onClick = { onOpenTaskDetail(row.id, state.filteredItemIds) },
                            )
                        }
                    }

                    if (state.isLoadingMore) {
                        item(key = "tasks_loading_more") {
                            Box(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .padding(vertical = 16.dp),
                                contentAlignment = Alignment.Center,
                            ) {
                                CircularProgressIndicator(
                                    color = elloColors.dotRunning,
                                    strokeWidth = 2.dp,
                                    modifier = Modifier.size(20.dp),
                                )
                            }
                        }
                    }
                }
            }
        }
    }

    if (showBotPickerSheet) {
        ModalBottomSheet(
            onDismissRequest = { showBotPickerSheet = false },
            containerColor = elloColors.surfaceFloating,
            scrimColor = MaterialTheme.colorScheme.scrim,
            tonalElevation = 0.dp,
            shape = RoundedCornerShape(
                topStart = ElloRadii.ModalAndDeckCard,
                topEnd = ElloRadii.ModalAndDeckCard,
            ),
        ) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .navigationBarsPadding()
                    .verticalScroll(rememberScrollState())
                    .padding(horizontal = 16.dp, vertical = 8.dp),
            ) {
                Text(
                    text = "按负责 Bot 筛选",
                    style = MaterialTheme.typography.titleMedium,
                    color = MaterialTheme.colorScheme.onSurface,
                    modifier = Modifier.padding(horizontal = 4.dp, vertical = 6.dp),
                )
                Spacer(Modifier.height(8.dp))
                BorderlessListGroup(containerColor = elloColors.wellSurface) {
                    BotFilterOptionRow(
                        label = "全部 Bot",
                        avatarRef = null,
                        showAvatar = false,
                        selected = state.selectedBotId == null,
                        onClick = {
                            showBotPickerSheet = false
                            viewModel.selectBot(null)
                        },
                    )
                    state.botFilterOptions.forEach { option ->
                        IndentedHairlineDivider(startIndent = HairlineIndents.KeyValue)
                        BotFilterOptionRow(
                            label = option.name,
                            avatarRef = option.avatarRef,
                            showAvatar = true,
                            selected = state.selectedBotId == option.id,
                            onClick = {
                                showBotPickerSheet = false
                                viewModel.selectBot(option.id)
                            },
                        )
                    }
                }
                Spacer(Modifier.height(20.dp))
            }
        }
    }
}

@Composable
private fun FlatTaskListRow(
    row: FlatTaskRowUi,
    onClick: () -> Unit,
) {
    val elloColors = ElloTheme.colors
    val dotKind = when (row.status) {
        "needs_you" -> StatusDotKind.WARNING
        "in_progress" -> StatusDotKind.RUNNING
        "done" -> StatusDotKind.SUCCESS
        "cancelled" -> StatusDotKind.ERROR
        else -> StatusDotKind.IDLE
    }

    Row(
        modifier = Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 66.dp)
            .clickable(onClick = onClick)
            .padding(horizontal = 16.dp, vertical = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        Row(
            verticalAlignment = Alignment.Top,
            modifier = Modifier.weight(1f),
        ) {
            StatusDot(
                kind = dotKind,
                modifier = Modifier.padding(top = 7.dp),
            )
            Spacer(Modifier.width(12.dp))
            Column {
                Text(
                    text = row.title,
                    style = MaterialTheme.typography.titleSmall,
                    color = MaterialTheme.colorScheme.onSurface,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                )
                if (row.metaLine.isNotBlank()) {
                    Spacer(Modifier.height(3.dp))
                    Text(
                        text = row.metaLine,
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }
        }

        Spacer(Modifier.width(10.dp))

        when {
            row.status == "needs_you" || row.pendingInboxCount > 0 -> {
                NeedsYouNumericBadge(count = row.pendingInboxCount.coerceAtLeast(1))
            }
            row.status == "in_progress" && row.progressPercent != null -> {
                Text(
                    text = "${row.progressPercent.coerceIn(0, 100)}%",
                    style = MaterialTheme.typography.labelLarge.copy(fontWeight = FontWeight.SemiBold),
                    color = elloColors.link,
                )
            }
            row.status == "done" -> {
                Icon(
                    imageVector = Icons.Rounded.Check,
                    contentDescription = "已完成",
                    tint = elloColors.dotSuccess,
                    modifier = Modifier.size(18.dp),
                )
            }
            row.status == "waiting" -> {
                Text(
                    text = "等待中",
                    style = MaterialTheme.typography.bodySmall,
                    color = elloColors.textMuted,
                )
            }
            row.status == "cancelled" -> {
                Text(
                    text = "已取消",
                    style = MaterialTheme.typography.bodySmall,
                    color = elloColors.textMuted,
                )
            }
        }
    }
}

@Composable
private fun BotFilterOptionRow(
    label: String,
    avatarRef: String?,
    showAvatar: Boolean,
    selected: Boolean,
    onClick: () -> Unit,
) {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 52.dp)
            .clickable(onClick = onClick)
            .padding(horizontal = 16.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            if (showAvatar) {
                BorderlessAvatar(
                    name = label,
                    avatarRef = avatarRef,
                    size = 28.dp,
                )
                Spacer(Modifier.width(12.dp))
            }
            Text(
                text = label,
                style = MaterialTheme.typography.titleSmall.copy(
                    fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
                ),
                color = MaterialTheme.colorScheme.onSurface,
            )
        }
        if (selected) {
            Icon(
                imageVector = Icons.Rounded.Check,
                contentDescription = "已选中",
                tint = ElloTheme.colors.link,
                modifier = Modifier.size(18.dp),
            )
        }
    }
}
