package ai.ello.android.ui.inbox

import ai.ello.android.core.database.WorkItemEntity
import ai.ello.android.core.designsystem.ElloCard
import ai.ello.android.core.designsystem.ElloPrimaryButton
import ai.ello.android.core.designsystem.ElloSecondaryButton
import ai.ello.android.core.designsystem.ElloTagPill
import ai.ello.android.core.designsystem.ElloTheme
import ai.ello.android.core.designsystem.OfflineStatusBanner
import ai.ello.android.core.designsystem.SecuritySurfaceCard
import ai.ello.android.core.designsystem.StatusDot
import ai.ello.android.core.designsystem.StatusDotKind
import ai.ello.android.core.model.InboxItemView
import ai.ello.android.core.model.InboxKind
import ai.ello.android.core.model.InboxPayloadExtractor
import ai.ello.android.core.model.InboxReviewDetails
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
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.Refresh
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Snackbar
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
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

/**
 * Tab 2 — Pending Approvals & Read-Only Work Items (`InboxHubScreen`).
 *
 * Strictly uses monochrome `SecuritySurfaceCard` + `7dp` status dot (zero amber background fills)
 * and renders pure Bot names without `@` prefix.
 */
@Composable
fun InboxHubScreen(
    modifier: Modifier = Modifier,
    viewModel: InboxViewModel = hiltViewModel(),
) {
    val state by viewModel.uiState.collectAsStateWithLifecycle()
    val snackbarHostState = remember { SnackbarHostState() }
    val elloColors = ElloTheme.colors

    LaunchedEffect(Unit) {
        viewModel.snackbarEvents.collect { msg ->
            snackbarHostState.showSnackbar(msg)
        }
    }

    Scaffold(
        modifier = modifier.fillMaxSize(),
        containerColor = MaterialTheme.colorScheme.background,
        snackbarHost = {
            SnackbarHost(hostState = snackbarHostState) { data ->
                Snackbar(
                    snackbarData = data,
                    containerColor = MaterialTheme.colorScheme.surfaceContainerHigh,
                    contentColor = MaterialTheme.colorScheme.onBackground,
                    shape = RoundedCornerShape(10.dp),
                )
            }
        },
    ) { innerPadding ->
        Column(
            modifier = Modifier
                .fillMaxSize()
                .padding(innerPadding),
        ) {
            // 52dp TopAppBar
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .height(52.dp)
                    .padding(horizontal = 14.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Text(
                    text = "待我处理",
                    style = MaterialTheme.typography.titleMedium,
                    color = MaterialTheme.colorScheme.onBackground,
                )
                IconButton(onClick = viewModel::refresh, modifier = Modifier.size(44.dp)) {
                    Icon(
                        imageVector = Icons.Rounded.Refresh,
                        contentDescription = "刷新",
                        tint = MaterialTheme.colorScheme.onSurfaceVariant,
                        modifier = Modifier.size(20.dp),
                    )
                }
            }
            HorizontalDivider(thickness = 1.dp, color = MaterialTheme.colorScheme.outlineVariant)

            if (state.isOffline) {
                OfflineStatusBanner(onRetry = viewModel::retrySync)
            }

            // Full-width 2-segment control: 待审批 (N) | 工作项
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 14.dp, vertical = 12.dp)
                    .clip(RoundedCornerShape(10.dp))
                    .background(elloColors.mutedSurface)
                    .padding(3.dp),
            ) {
                SegmentTabButton(
                    label = "待审批 (${state.pendingItems.size})",
                    selected = state.selectedSegment == InboxHubSegment.APPROVALS,
                    onClick = { viewModel.selectSegment(InboxHubSegment.APPROVALS) },
                    modifier = Modifier.weight(1f),
                )
                SegmentTabButton(
                    label = "工作项",
                    selected = state.selectedSegment == InboxHubSegment.WORK_ITEMS,
                    onClick = { viewModel.selectSegment(InboxHubSegment.WORK_ITEMS) },
                    modifier = Modifier.weight(1f),
                )
            }

            when (state.selectedSegment) {
                InboxHubSegment.APPROVALS -> {
                    if (state.pendingItems.isEmpty()) {
                        Box(
                            modifier = Modifier.fillMaxSize(),
                            contentAlignment = Alignment.Center,
                        ) {
                            Text(
                                text = "暂无待处理审批",
                                style = MaterialTheme.typography.bodyMedium,
                                color = MaterialTheme.colorScheme.onSurfaceVariant,
                            )
                        }
                    } else {
                        LazyColumn(
                            modifier = Modifier.fillMaxSize(),
                            contentPadding = PaddingValues(horizontal = 14.dp, vertical = 4.dp),
                            verticalArrangement = Arrangement.spacedBy(12.dp),
                        ) {
                            items(items = state.pendingItems, key = { it.id }) { item ->
                                val botName = state.botNameById[item.botId] ?: item.botId
                                val enabled = !state.isOffline && item.id !in state.resolvingIds
                                InboxApprovalCard(
                                    item = item,
                                    botName = botName,
                                    enabled = enabled,
                                    onSelectChoice = { optId -> viewModel.resolveChoice(item, optId) },
                                    onCmdDecision = { allow, scope -> viewModel.resolveCmd(item, allow, scope) },
                                    onBrowserWrite = { allow -> viewModel.resolveBrowserWrite(item, allow) },
                                    onComputerForeground = { allow -> viewModel.resolveComputerForeground(item, allow) },
                                    onBrowserHandoff = { done -> viewModel.resolveBrowserHandoff(item, done) },
                                    onFailAction = { action -> viewModel.resolveFail(item, action) },
                                    onMemoryDecision = { accept -> viewModel.resolveMemoryCandidate(item, accept) },
                                )
                            }
                            item { Spacer(Modifier.height(12.dp)) }
                        }
                    }
                }
                InboxHubSegment.WORK_ITEMS -> {
                    WorkItemFilterRow(
                        selectedStatus = state.selectedWorkItemFilter,
                        onSelect = viewModel::selectWorkItemFilter,
                    )
                    if (state.workItems.isEmpty()) {
                        Box(
                            modifier = Modifier.fillMaxSize(),
                            contentAlignment = Alignment.Center,
                        ) {
                            Text(
                                text = "暂无工作项",
                                style = MaterialTheme.typography.bodyMedium,
                                color = MaterialTheme.colorScheme.onSurfaceVariant,
                            )
                        }
                    } else {
                        LazyColumn(
                            modifier = Modifier.fillMaxSize(),
                            contentPadding = PaddingValues(horizontal = 14.dp, vertical = 8.dp),
                            verticalArrangement = Arrangement.spacedBy(10.dp),
                        ) {
                            items(items = state.workItems, key = { "${it.hostProfileId}_${it.id}" }) { workItem ->
                                ReadOnlyWorkItemRow(item = workItem)
                            }
                            item { Spacer(Modifier.height(12.dp)) }
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun SegmentTabButton(
    label: String,
    selected: Boolean,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    Box(
        modifier = modifier
            .height(34.dp)
            .clip(RoundedCornerShape(8.dp))
            .background(
                if (selected) MaterialTheme.colorScheme.surfaceContainerHigh else androidx.compose.ui.graphics.Color.Transparent,
            )
            .clickable(onClick = onClick),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            text = label,
            style = MaterialTheme.typography.titleSmall,
            color = if (selected) {
                MaterialTheme.colorScheme.onBackground
            } else {
                MaterialTheme.colorScheme.onSurfaceVariant
            },
        )
    }
}

@Composable
private fun InboxApprovalCard(
    item: InboxItemView,
    botName: String,
    enabled: Boolean,
    onSelectChoice: (String) -> Unit,
    onCmdDecision: (allow: Boolean, rememberScope: String) -> Unit,
    onBrowserWrite: (allow: Boolean) -> Unit,
    onComputerForeground: (allow: Boolean) -> Unit,
    onBrowserHandoff: (completed: Boolean) -> Unit,
    onFailAction: (String) -> Unit,
    onMemoryDecision: (accept: Boolean) -> Unit,
) {
    val elloColors = ElloTheme.colors
    SecuritySurfaceCard {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.weight(1f)) {
                StatusDot(kind = StatusDotKind.WARNING)
                Spacer(Modifier.width(8.dp))
                Text(
                    text = item.title,
                    style = MaterialTheme.typography.titleSmall.copy(fontSize = 14.sp),
                    color = MaterialTheme.colorScheme.onBackground,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            Spacer(Modifier.width(8.dp))
            Text(
                text = botName.removePrefix("@"),
                style = MaterialTheme.typography.labelSmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
        }

        Spacer(Modifier.height(10.dp))

        when (item.kind) {
            InboxKind.CHOICE -> {
                val question = InboxPayloadExtractor.extractChoiceQuestion(item)
                val options = InboxPayloadExtractor.extractChoiceOptions(item)
                Text(
                    text = question,
                    style = MaterialTheme.typography.bodyMedium,
                    color = MaterialTheme.colorScheme.onBackground,
                )
                Spacer(Modifier.height(10.dp))
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    options.forEachIndexed { idx, option ->
                        Surface(
                            onClick = { onSelectChoice(option.id) },
                            enabled = enabled,
                            shape = RoundedCornerShape(9.dp),
                            color = elloColors.secOptionBg,
                            border = BorderStroke(1.dp, MaterialTheme.colorScheme.outlineVariant),
                            modifier = Modifier.fillMaxWidth(),
                        ) {
                            Row(
                                modifier = Modifier.padding(horizontal = 12.dp, vertical = 10.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.SpaceBetween,
                            ) {
                                Row(
                                    verticalAlignment = Alignment.CenterVertically,
                                    modifier = Modifier.weight(1f),
                                ) {
                                    Box(
                                        modifier = Modifier
                                            .size(20.dp)
                                            .clip(RoundedCornerShape(5.dp))
                                            .background(elloColors.secondarySurface),
                                        contentAlignment = Alignment.Center,
                                    ) {
                                        Text(
                                            text = (idx + 1).toString(),
                                            style = MaterialTheme.typography.labelSmall,
                                            color = MaterialTheme.colorScheme.onSurfaceVariant,
                                        )
                                    }
                                    Spacer(Modifier.width(10.dp))
                                    Text(
                                        text = option.label,
                                        style = MaterialTheme.typography.bodyMedium,
                                        color = MaterialTheme.colorScheme.onBackground,
                                    )
                                }
                                if (option.recommended) {
                                    Spacer(Modifier.width(8.dp))
                                    Text(
                                        text = "★ 推荐",
                                        style = MaterialTheme.typography.labelSmall.copy(
                                            color = elloColors.link,
                                            fontWeight = FontWeight.SemiBold,
                                        ),
                                    )
                                }
                            }
                        }
                    }
                }
            }

            InboxKind.CMD -> {
                val details = InboxPayloadExtractor.extractReviewDetails(item)
                InboxReviewDetailsBlock(details = details)
                Spacer(Modifier.height(12.dp))
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    ElloSecondaryButton(
                        text = "拒绝",
                        onClick = { onCmdDecision(false, "once") },
                        enabled = enabled,
                        destructiveText = true,
                    )
                    ElloSecondaryButton(
                        text = "允许一次",
                        onClick = { onCmdDecision(true, "once") },
                        enabled = enabled,
                        modifier = Modifier.weight(1f),
                    )
                    ElloPrimaryButton(
                        text = "本会话允许",
                        onClick = { onCmdDecision(true, "session") },
                        enabled = enabled,
                        modifier = Modifier.weight(1f),
                    )
                }
            }

            InboxKind.BROWSER_HANDOFF -> {
                val details = InboxPayloadExtractor.extractReviewDetails(item)
                InboxReviewDetailsBlock(details = details)
                Spacer(Modifier.height(12.dp))
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    ElloSecondaryButton(
                        text = "取消",
                        onClick = { onBrowserHandoff(false) },
                        enabled = enabled,
                        modifier = Modifier.weight(1f),
                    )
                    ElloPrimaryButton(
                        text = "标记完成",
                        onClick = { onBrowserHandoff(true) },
                        enabled = enabled,
                        modifier = Modifier.weight(1f),
                    )
                }
            }

            InboxKind.BROWSER_WRITE, InboxKind.COMPUTER_FOREGROUND -> {
                val details = InboxPayloadExtractor.extractReviewDetails(item)
                InboxReviewDetailsBlock(details = details)
                Spacer(Modifier.height(12.dp))
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    ElloSecondaryButton(
                        text = "拒绝",
                        onClick = {
                            if (item.kind == InboxKind.BROWSER_WRITE) onBrowserWrite(false) else onComputerForeground(false)
                        },
                        enabled = enabled,
                        destructiveText = true,
                        modifier = Modifier.weight(1f),
                    )
                    ElloPrimaryButton(
                        text = "允许",
                        onClick = {
                            if (item.kind == InboxKind.BROWSER_WRITE) onBrowserWrite(true) else onComputerForeground(true)
                        },
                        enabled = enabled,
                        modifier = Modifier.weight(1f),
                    )
                }
            }

            InboxKind.FAIL -> {
                val details = InboxPayloadExtractor.extractReviewDetails(item)
                InboxReviewDetailsBlock(details = details)
                Spacer(Modifier.height(12.dp))
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    ElloSecondaryButton(
                        text = "忽略",
                        onClick = { onFailAction("ignore") },
                        enabled = enabled,
                        modifier = Modifier.weight(1f),
                    )
                    ElloPrimaryButton(
                        text = "重试",
                        onClick = { onFailAction("retry") },
                        enabled = enabled,
                        modifier = Modifier.weight(1f),
                    )
                }
            }

            InboxKind.MEMORY_CANDIDATE -> {
                val details = InboxPayloadExtractor.extractReviewDetails(item)
                InboxReviewDetailsBlock(details = details)
                Spacer(Modifier.height(12.dp))
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    ElloSecondaryButton(
                        text = "拒绝",
                        onClick = { onMemoryDecision(false) },
                        enabled = enabled,
                        modifier = Modifier.weight(1f),
                    )
                    ElloPrimaryButton(
                        text = "采纳",
                        onClick = { onMemoryDecision(true) },
                        enabled = enabled,
                        modifier = Modifier.weight(1f),
                    )
                }
            }
        }
    }
}

/** Renders structured security-review metadata and optional monospace command/diff/args block. */
@Composable
private fun InboxReviewDetailsBlock(details: InboxReviewDetails) {
    val elloColors = ElloTheme.colors
    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
        for (field in details.fields) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.Top,
            ) {
                Text(
                    text = field.label,
                    style = MaterialTheme.typography.labelSmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
                Spacer(Modifier.width(12.dp))
                Text(
                    text = field.value,
                    style = if (field.monospace) {
                        MaterialTheme.typography.labelSmall.copy(fontFamily = FontFamily.Monospace)
                    } else {
                        MaterialTheme.typography.labelSmall
                    },
                    color = MaterialTheme.colorScheme.onBackground,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }

        if (details.primaryText.isNotBlank()) {
            Text(
                text = details.primaryText,
                style = MaterialTheme.typography.bodyMedium,
                color = MaterialTheme.colorScheme.onBackground,
            )
        }

        val code = details.codeBlock
        if (!code.isNullOrBlank()) {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(8.dp))
                    .background(elloColors.secCodeBg)
                    .padding(horizontal = 10.dp, vertical = 9.dp)
                    .horizontalScroll(rememberScrollState()),
            ) {
                Text(
                    text = code,
                    style = MaterialTheme.typography.bodySmall.copy(fontFamily = FontFamily.Monospace),
                    color = MaterialTheme.colorScheme.onBackground,
                )
            }
        }
    }
}

@Composable
private fun WorkItemFilterRow(
    selectedStatus: String?,
    onSelect: (String?) -> Unit,
) {
    val filters = listOf(
        null to "全部",
        "needs_you" to "需我处理",
        "in_progress" to "进行中",
        "waiting" to "等待中",
        "done" to "已完成",
    )
    LazyRow(
        contentPadding = PaddingValues(horizontal = 14.dp, vertical = 4.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        items(filters, key = { it.first ?: "all" }) { (statusKey, label) ->
            val selected = selectedStatus == statusKey
            Surface(
                onClick = { onSelect(statusKey) },
                shape = RoundedCornerShape(7.dp),
                color = if (selected) ElloTheme.colors.accentSurface else MaterialTheme.colorScheme.surfaceContainerLow,
                border = BorderStroke(1.dp, MaterialTheme.colorScheme.outlineVariant),
            ) {
                Text(
                    text = label,
                    style = MaterialTheme.typography.labelMedium,
                    color = if (selected) {
                        MaterialTheme.colorScheme.onBackground
                    } else {
                        MaterialTheme.colorScheme.onSurfaceVariant
                    },
                    modifier = Modifier.padding(horizontal = 10.dp, vertical = 5.dp),
                )
            }
        }
    }
}

/** Read-only WorkItem triage row (never mutates WorkItem status inline). */
@Composable
private fun ReadOnlyWorkItemRow(item: WorkItemEntity) {
    val indentDp = (item.depth.coerceIn(0, 3) * 14).dp
    val dotKind = when (item.status) {
        "in_progress" -> StatusDotKind.RUNNING
        "needs_you" -> StatusDotKind.WARNING
        "done" -> StatusDotKind.SUCCESS
        "cancelled" -> StatusDotKind.ERROR
        else -> StatusDotKind.IDLE
    }
    ElloCard(
        modifier = Modifier.padding(start = indentDp),
        contentPadding = PaddingValues(12.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.weight(1f)) {
                StatusDot(kind = dotKind)
                Spacer(Modifier.width(8.dp))
                Text(
                    text = item.title,
                    style = MaterialTheme.typography.titleSmall,
                    color = MaterialTheme.colorScheme.onBackground,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            item.prNumber?.let { prNum ->
                Spacer(Modifier.width(8.dp))
                ElloTagPill(text = "#$prNum", monospace = true)
            }
        }
        Spacer(Modifier.height(6.dp))
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                text = item.ownerBotName.removePrefix("@"),
                style = MaterialTheme.typography.labelSmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
            ElloTagPill(text = statusLabel(item.status))
        }
    }
}

private fun statusLabel(raw: String): String = when (raw) {
    "needs_you" -> "需我处理"
    "in_progress" -> "进行中"
    "waiting" -> "等待中"
    "done" -> "已完成"
    "cancelled" -> "已取消"
    else -> "计划中"
}
