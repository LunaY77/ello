package ai.ello.android.ui.inbox

import ai.ello.android.core.database.WorkItemEntity
import ai.ello.android.core.designsystem.BorderlessAvatar
import ai.ello.android.core.designsystem.BorderlessListGroup
import ai.ello.android.core.designsystem.CompactUnifiedDiffView
import ai.ello.android.core.designsystem.ElloPrimaryButton
import ai.ello.android.core.designsystem.ElloRadii
import ai.ello.android.core.designsystem.ElloSecondaryButton
import ai.ello.android.core.designsystem.ElloTextActionButton
import ai.ello.android.core.designsystem.ElloTheme
import ai.ello.android.core.designsystem.HairlineIndents
import ai.ello.android.core.designsystem.IndentedHairlineDivider
import ai.ello.android.core.designsystem.InsetKeyValueGroup
import ai.ello.android.core.designsystem.NeedsYouNumericBadge
import ai.ello.android.core.designsystem.OfflineStatusBanner
import ai.ello.android.core.designsystem.StatusDot
import ai.ello.android.core.designsystem.StatusDotKind
import ai.ello.android.core.model.InboxItemView
import ai.ello.android.core.model.InboxKind
import ai.ello.android.core.model.InboxPayloadExtractor
import ai.ello.android.core.model.InboxReviewDetails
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
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.rounded.ArrowBack
import androidx.compose.material.icons.rounded.Check
import androidx.compose.material.icons.rounded.Refresh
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
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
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
 * Pending Approvals (all 9 kinds + read-only unknown fallback) & Flat Work Items screen.
 */
@Composable
fun InboxHubScreen(
    modifier: Modifier = Modifier,
    onBack: (() -> Unit)? = null,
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
        containerColor = elloColors.groupedPage,
        snackbarHost = {
            SnackbarHost(hostState = snackbarHostState) { data ->
                Snackbar(
                    snackbarData = data,
                    containerColor = elloColors.surfaceFloating,
                    contentColor = MaterialTheme.colorScheme.onSurface,
                    shape = RoundedCornerShape(ElloRadii.ActionButton),
                )
            }
        },
    ) { innerPadding ->
        Column(
            modifier = Modifier
                .fillMaxSize()
                .padding(innerPadding),
        ) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(start = if (onBack != null) 6.dp else 16.dp, end = 8.dp, top = 8.dp, bottom = 4.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    if (onBack != null) {
                        IconButton(onClick = onBack, modifier = Modifier.size(44.dp)) {
                            Icon(
                                imageVector = Icons.AutoMirrored.Rounded.ArrowBack,
                                contentDescription = "返回",
                                tint = MaterialTheme.colorScheme.onSurface,
                            )
                        }
                    }
                    Text(
                        text = if (state.selectedSegment == InboxHubSegment.APPROVALS) "待你处理" else "任务",
                        style = if (onBack != null) {
                            MaterialTheme.typography.titleMedium
                        } else {
                            MaterialTheme.typography.headlineMedium
                        },
                        color = MaterialTheme.colorScheme.onSurface,
                    )
                }
                IconButton(onClick = viewModel::refresh, modifier = Modifier.size(44.dp)) {
                    Icon(
                        imageVector = Icons.Rounded.Refresh,
                        contentDescription = "刷新",
                        tint = MaterialTheme.colorScheme.onSurfaceVariant,
                        modifier = Modifier.size(21.dp),
                    )
                }
            }

            if (state.isOffline) {
                OfflineStatusBanner(onRetry = viewModel::retrySync)
            }

            // Borderless segment bar: 待你处理 | 任务
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 16.dp, vertical = 8.dp)
                    .clip(RoundedCornerShape(12.dp))
                    .background(elloColors.insetSurface)
                    .padding(3.dp),
            ) {
                SegmentTabButton(
                    label = "待你处理 (${state.pendingItems.size})",
                    selected = state.selectedSegment == InboxHubSegment.APPROVALS,
                    onClick = { viewModel.selectSegment(InboxHubSegment.APPROVALS) },
                    modifier = Modifier.weight(1f),
                )
                SegmentTabButton(
                    label = "任务",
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
                                text = "全部待处理已清零",
                                style = MaterialTheme.typography.bodyMedium,
                                color = MaterialTheme.colorScheme.onSurfaceVariant,
                            )
                        }
                    } else {
                        LazyColumn(
                            modifier = Modifier.fillMaxSize(),
                            contentPadding = PaddingValues(horizontal = 16.dp, vertical = 6.dp),
                            verticalArrangement = Arrangement.spacedBy(12.dp),
                        ) {
                            items(items = state.pendingItems, key = { it.id }) { item ->
                                val botName = state.botNameById[item.botId] ?: item.botId
                                val enabled = !state.isOffline && item.id !in state.resolvingIds && item.isActionable
                                val needsRefresh = item.id in state.needsRefreshIds
                                InboxApprovalCard(
                                    item = item,
                                    botName = botName,
                                    enabled = enabled,
                                    needsRefresh = needsRefresh,
                                    onRefreshLatest = { viewModel.refreshSingleCard(item.id) },
                                    onSkip = { viewModel.skipCard(item.id) },
                                    onSelectChoices = { optIds -> viewModel.resolveChoice(item, optIds) },
                                    onCmdDecision = { allow, scope -> viewModel.resolveCmd(item, allow, scope) },
                                    onBotOfferDecision = { approve -> viewModel.resolveBotOffer(item, approve) },
                                    onSoulEditDecision = { approve -> viewModel.resolveSoulEdit(item, approve) },
                                    onBrowserWrite = { allow -> viewModel.resolveBrowserWrite(item, allow) },
                                    onComputerForeground = { allow -> viewModel.resolveComputerForeground(item, allow) },
                                    onBrowserHandoff = { done -> viewModel.resolveBrowserHandoff(item, done) },
                                    onFailAction = { action -> viewModel.resolveFail(item, action) },
                                    onMemoryDecision = { accept -> viewModel.resolveMemoryCandidate(item, accept) },
                                )
                            }
                            item { Spacer(Modifier.height(16.dp)) }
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
                                text = "当前筛选下暂无任务",
                                style = MaterialTheme.typography.bodyMedium,
                                color = MaterialTheme.colorScheme.onSurfaceVariant,
                            )
                        }
                    } else {
                        LazyColumn(
                            modifier = Modifier.fillMaxSize(),
                            contentPadding = PaddingValues(horizontal = 16.dp, vertical = 8.dp),
                        ) {
                            item(key = "flat_work_items_group") {
                                BorderlessListGroup {
                                    state.workItems.forEachIndexed { idx, workItem ->
                                        if (idx > 0) {
                                            IndentedHairlineDivider(startIndent = HairlineIndents.StatusDot7)
                                        }
                                        FlatWorkItemRow(item = workItem)
                                    }
                                }
                            }
                            item { Spacer(Modifier.height(16.dp)) }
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
    val elloColors = ElloTheme.colors
    Box(
        modifier = modifier
            .height(36.dp)
            .clip(RoundedCornerShape(9.dp))
            .background(if (selected) elloColors.surfaceGroup else Color.Transparent)
            .clickable(onClick = onClick),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            text = label,
            style = MaterialTheme.typography.labelLarge.copy(
                fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
            ),
            color = if (selected) {
                MaterialTheme.colorScheme.onSurface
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
    needsRefresh: Boolean,
    onRefreshLatest: () -> Unit,
    onSkip: () -> Unit,
    onSelectChoices: (List<String>) -> Unit,
    onCmdDecision: (allow: Boolean, rememberScope: String) -> Unit,
    onBotOfferDecision: (approve: Boolean) -> Unit,
    onSoulEditDecision: (approve: Boolean) -> Unit,
    onBrowserWrite: (allow: Boolean) -> Unit,
    onComputerForeground: (allow: Boolean) -> Unit,
    onBrowserHandoff: (completed: Boolean) -> Unit,
    onFailAction: (String) -> Unit,
    onMemoryDecision: (accept: Boolean) -> Unit,
) {
    val elloColors = ElloTheme.colors
    val details = remember(item) { InboxPayloadExtractor.extractReviewDetails(item) }

    BorderlessListGroup(
        contentPadding = PaddingValues(18.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.weight(1f)) {
                StatusDot(kind = StatusDotKind.WARNING)
                Spacer(Modifier.width(8.dp))
                Text(
                    text = details.headerBadgeLabel.ifBlank { item.title },
                    style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                    color = MaterialTheme.colorScheme.onSurface,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            Spacer(Modifier.width(8.dp))
            Text(
                text = botName.removePrefix("@"),
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
        }

        Spacer(Modifier.height(12.dp))

        if (needsRefresh) {
            Text(
                text = "提案内容已更新，请核对最新内容后再确认",
                style = MaterialTheme.typography.bodySmall,
                color = elloColors.dotWarning,
            )
            Spacer(Modifier.height(8.dp))
            ElloPrimaryButton(
                text = "刷新最新内容",
                onClick = onRefreshLatest,
                modifier = Modifier.fillMaxWidth(),
            )
            return@BorderlessListGroup
        }

        when (item.kind) {
            InboxKind.CHOICE -> {
                val choice = details.choiceDetails ?: InboxPayloadExtractor.extractChoiceDetails(item)
                var selectedIds by remember(item.id, item.revision) { mutableStateOf<Set<String>>(emptySet()) }

                Text(
                    text = choice.question,
                    style = MaterialTheme.typography.titleLarge,
                    color = MaterialTheme.colorScheme.onSurface,
                )
                val choiceContext = choice.context
                if (!choiceContext.isNullOrBlank()) {
                    Spacer(Modifier.height(4.dp))
                    Text(
                        text = choiceContext,
                        style = MaterialTheme.typography.bodyMedium,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                    )
                }
                Spacer(Modifier.height(12.dp))

                if (choice.options.isNotEmpty()) {
                    BorderlessListGroup(containerColor = elloColors.insetSurface) {
                        choice.options.forEachIndexed { idx, option ->
                            if (idx > 0) {
                                IndentedHairlineDivider(startIndent = HairlineIndents.KeyValue)
                            }
                            val picked = option.id in selectedIds
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .defaultMinSize(minHeight = 48.dp)
                                    .clickable(enabled = enabled) {
                                        selectedIds = if (choice.multiSelect) {
                                            if (picked) selectedIds - option.id else selectedIds + option.id
                                        } else {
                                            setOf(option.id)
                                        }
                                    }
                                    .padding(horizontal = 14.dp, vertical = 10.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.SpaceBetween,
                            ) {
                                Column(modifier = Modifier.weight(1f)) {
                                    Row(verticalAlignment = Alignment.CenterVertically) {
                                        Text(
                                            text = option.label,
                                            style = MaterialTheme.typography.titleSmall,
                                            color = MaterialTheme.colorScheme.onSurface,
                                        )
                                        if (option.recommended) {
                                            Spacer(Modifier.width(6.dp))
                                            Text(
                                                text = "推荐",
                                                style = MaterialTheme.typography.bodySmall.copy(
                                                    color = elloColors.link,
                                                    fontWeight = FontWeight.SemiBold,
                                                ),
                                            )
                                        }
                                    }
                                    val optionDescription = option.description
                                    if (!optionDescription.isNullOrBlank()) {
                                        Spacer(Modifier.height(2.dp))
                                        Text(
                                            text = optionDescription,
                                            style = MaterialTheme.typography.bodySmall,
                                            color = MaterialTheme.colorScheme.onSurfaceVariant,
                                        )
                                    }
                                }
                                if (picked) {
                                    Spacer(Modifier.width(8.dp))
                                    Icon(
                                        imageVector = Icons.Rounded.Check,
                                        contentDescription = "已选",
                                        tint = elloColors.link,
                                    )
                                }
                            }
                        }
                    }
                    Spacer(Modifier.height(12.dp))
                }

                val submitLabel = if (selectedIds.size > 1) {
                    "提交选择 (${selectedIds.size})"
                } else {
                    "提交选择"
                }
                ElloPrimaryButton(
                    text = submitLabel,
                    onClick = { onSelectChoices(selectedIds.toList()) },
                    enabled = enabled && selectedIds.isNotEmpty(),
                    modifier = Modifier.fillMaxWidth(),
                )
            }

            InboxKind.BOT_OFFER -> {
                val offer = details.botOfferDetails ?: InboxPayloadExtractor.extractBotOfferDetails(item)
                Row(verticalAlignment = Alignment.CenterVertically) {
                    BorderlessAvatar(
                        name = offer.candidateName,
                        avatarRef = offer.candidateAvatarRef,
                        size = 48.dp,
                    )
                    Spacer(Modifier.width(12.dp))
                    Column(modifier = Modifier.weight(1f)) {
                        Text(
                            text = offer.candidateName,
                            style = MaterialTheme.typography.titleMedium,
                            color = MaterialTheme.colorScheme.onSurface,
                        )
                        if (offer.candidateRole.isNotBlank()) {
                            Text(
                                text = offer.candidateRole,
                                style = MaterialTheme.typography.bodyMedium,
                                color = MaterialTheme.colorScheme.onSurfaceVariant,
                            )
                        }
                    }
                }
                Spacer(Modifier.height(12.dp))
                InsetKeyValueGroup(fields = details.fields)
                Spacer(Modifier.height(12.dp))
                Text(
                    text = "将同时授权以下连接器",
                    style = MaterialTheme.typography.labelLarge,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
                Spacer(Modifier.height(6.dp))
                BorderlessListGroup(
                    containerColor = elloColors.insetSurface,
                    contentPadding = PaddingValues(horizontal = 14.dp, vertical = 10.dp),
                ) {
                    if (offer.connectorIds.isEmpty()) {
                        Text(
                            text = "不申请外部连接器权限",
                            style = MaterialTheme.typography.bodyMedium,
                            color = MaterialTheme.colorScheme.onSurfaceVariant,
                        )
                    } else {
                        offer.connectorIds.forEachIndexed { idx, connId ->
                            if (idx > 0) {
                                IndentedHairlineDivider(startIndent = 0.dp, modifier = Modifier.padding(vertical = 6.dp))
                            }
                            Text(
                                text = connId,
                                style = MaterialTheme.typography.titleSmall,
                                color = MaterialTheme.colorScheme.onSurface,
                            )
                        }
                    }
                }
                Spacer(Modifier.height(14.dp))
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    ElloPrimaryButton(
                        text = "批准创建并授权",
                        onClick = { onBotOfferDecision(true) },
                        enabled = enabled,
                        modifier = Modifier.fillMaxWidth(),
                    )
                    ElloSecondaryButton(
                        text = "拒绝",
                        onClick = { onBotOfferDecision(false) },
                        enabled = enabled,
                        destructiveText = true,
                        modifier = Modifier.fillMaxWidth(),
                    )
                }
            }

            InboxKind.SOUL_EDIT -> {
                val soul = details.soulEditDetails ?: InboxPayloadExtractor.extractSoulEditDetails(item)
                val soulReason = soul.reason
                if (!soulReason.isNullOrBlank()) {
                    Text(
                        text = soulReason,
                        style = MaterialTheme.typography.bodyMedium,
                        color = MaterialTheme.colorScheme.onSurface,
                    )
                    Spacer(Modifier.height(10.dp))
                }
                CompactUnifiedDiffView(
                    unifiedDiff = soul.unifiedDiff,
                    addedLines = soul.addedLines,
                    removedLines = soul.removedLines,
                )
                Spacer(Modifier.height(14.dp))
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    ElloPrimaryButton(
                        text = "批准修改",
                        onClick = { onSoulEditDecision(true) },
                        enabled = enabled,
                        modifier = Modifier.fillMaxWidth(),
                    )
                    ElloSecondaryButton(
                        text = "拒绝",
                        onClick = { onSoulEditDecision(false) },
                        enabled = enabled,
                        destructiveText = true,
                        modifier = Modifier.fillMaxWidth(),
                    )
                }
            }

            InboxKind.CMD -> {
                InboxReviewDetailsBlock(details = details)
                Spacer(Modifier.height(14.dp))
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    ElloPrimaryButton(
                        text = "允许一次",
                        onClick = { onCmdDecision(true, "once") },
                        enabled = enabled,
                        modifier = Modifier.fillMaxWidth(),
                    )
                    ElloSecondaryButton(
                        text = "本会话允许同类命令",
                        onClick = { onCmdDecision(true, "session") },
                        enabled = enabled,
                        modifier = Modifier.fillMaxWidth(),
                    )
                    ElloTextActionButton(
                        text = "拒绝",
                        onClick = { onCmdDecision(false, "once") },
                        enabled = enabled,
                        color = elloColors.dotError,
                        modifier = Modifier.fillMaxWidth(),
                    )
                }
            }

            InboxKind.BROWSER_HANDOFF -> {
                InboxReviewDetailsBlock(details = details)
                Spacer(Modifier.height(14.dp))
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    ElloPrimaryButton(
                        text = "已在桌面端完成",
                        onClick = { onBrowserHandoff(true) },
                        enabled = enabled,
                        modifier = Modifier.fillMaxWidth(),
                    )
                    ElloSecondaryButton(
                        text = "取消本次接力",
                        onClick = { onBrowserHandoff(false) },
                        enabled = enabled,
                        modifier = Modifier.fillMaxWidth(),
                    )
                }
            }

            InboxKind.BROWSER_WRITE, InboxKind.COMPUTER_FOREGROUND -> {
                InboxReviewDetailsBlock(details = details)
                Spacer(Modifier.height(14.dp))
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    ElloPrimaryButton(
                        text = if (item.kind == InboxKind.BROWSER_WRITE) "允许本次操作" else "允许执行",
                        onClick = {
                            if (item.kind == InboxKind.BROWSER_WRITE) onBrowserWrite(true) else onComputerForeground(true)
                        },
                        enabled = enabled,
                        modifier = Modifier.fillMaxWidth(),
                    )
                    ElloSecondaryButton(
                        text = "拒绝",
                        onClick = {
                            if (item.kind == InboxKind.BROWSER_WRITE) onBrowserWrite(false) else onComputerForeground(false)
                        },
                        enabled = enabled,
                        destructiveText = true,
                        modifier = Modifier.fillMaxWidth(),
                    )
                }
            }

            InboxKind.FAIL -> {
                InboxReviewDetailsBlock(details = details)
                Spacer(Modifier.height(14.dp))
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    ElloPrimaryButton(
                        text = "重新尝试",
                        onClick = { onFailAction("retry") },
                        enabled = enabled,
                        modifier = Modifier.fillMaxWidth(),
                    )
                    ElloSecondaryButton(
                        text = "忽略并结束",
                        onClick = { onFailAction("ignore") },
                        enabled = enabled,
                        modifier = Modifier.fillMaxWidth(),
                    )
                }
            }

            InboxKind.MEMORY_CANDIDATE -> {
                InboxReviewDetailsBlock(details = details)
                Spacer(Modifier.height(14.dp))
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    ElloPrimaryButton(
                        text = "批准写入记忆",
                        onClick = { onMemoryDecision(true) },
                        enabled = enabled,
                        modifier = Modifier.fillMaxWidth(),
                    )
                    ElloSecondaryButton(
                        text = "忽略",
                        onClick = { onMemoryDecision(false) },
                        enabled = enabled,
                        modifier = Modifier.fillMaxWidth(),
                    )
                }
            }

            InboxKind.UNKNOWN -> {
                Text(
                    text = details.primaryText,
                    style = MaterialTheme.typography.bodyMedium,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
                Spacer(Modifier.height(12.dp))
                ElloSecondaryButton(
                    text = "跳过",
                    onClick = onSkip,
                    modifier = Modifier.fillMaxWidth(),
                )
            }
        }
    }
}

@Composable
private fun InboxReviewDetailsBlock(details: InboxReviewDetails) {
    val elloColors = ElloTheme.colors
    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
        val codeBlock = details.codeBlock
        if (!codeBlock.isNullOrBlank()) {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(ElloRadii.InsetWell))
                    .background(elloColors.codeWellBg)
                    .padding(horizontal = 14.dp, vertical = 12.dp)
                    .horizontalScroll(rememberScrollState()),
            ) {
                Text(
                    text = codeBlock,
                    style = ElloTheme.monospaceCodeStyle,
                    color = MaterialTheme.colorScheme.onSurface,
                )
            }
        }

        if (details.primaryText.isNotBlank()) {
            Text(
                text = details.primaryText,
                style = MaterialTheme.typography.bodyMedium,
                color = MaterialTheme.colorScheme.onSurface,
            )
        }

        InsetKeyValueGroup(fields = details.fields)
    }
}

@Composable
private fun WorkItemFilterRow(
    selectedStatus: String?,
    onSelect: (String?) -> Unit,
) {
    val elloColors = ElloTheme.colors
    val filters = listOf(
        null to "全部",
        "needs_you" to "待拍板",
        "in_progress" to "进行中",
        "done" to "已完成",
    )
    LazyRow(
        contentPadding = PaddingValues(horizontal = 16.dp, vertical = 4.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        items(filters, key = { it.first ?: "all" }) { (statusKey, label) ->
            val selected = selectedStatus == statusKey
            Surface(
                onClick = { onSelect(statusKey) },
                shape = RoundedCornerShape(10.dp),
                color = if (selected) elloColors.translucentFill else Color.Transparent,
                tonalElevation = 0.dp,
                shadowElevation = 0.dp,
            ) {
                Text(
                    text = label,
                    style = MaterialTheme.typography.labelLarge.copy(
                        fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
                    ),
                    color = if (selected) {
                        MaterialTheme.colorScheme.onSurface
                    } else {
                        MaterialTheme.colorScheme.onSurfaceVariant
                    },
                    modifier = Modifier.padding(horizontal = 12.dp, vertical = 7.dp),
                )
            }
        }
    }
}

/** Strictly flat 100% left-aligned WorkItem row (zero hierarchy indentation, zero bordered pills). */
@Composable
private fun FlatWorkItemRow(item: WorkItemEntity) {
    val elloColors = ElloTheme.colors
    val dotKind = when (item.status) {
        "in_progress" -> StatusDotKind.RUNNING
        "needs_you" -> StatusDotKind.WARNING
        "done" -> StatusDotKind.SUCCESS
        "cancelled" -> StatusDotKind.ERROR
        else -> StatusDotKind.IDLE
    }

    val metaSegments = buildList {
        add(item.ownerBotName.removePrefix("@"))
        if (item.artifactCount > 0) add("${item.artifactCount} 份产物")
        item.prNumber?.let { add("PR #$it") }
    }.joinToString(" · ")

    Row(
        modifier = Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 64.dp)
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
                    text = item.title,
                    style = MaterialTheme.typography.titleSmall,
                    color = MaterialTheme.colorScheme.onSurface,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                )
                Spacer(Modifier.height(3.dp))
                Text(
                    text = metaSegments,
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }

        Spacer(Modifier.width(10.dp))

        val progressPct = item.progressPercent
        when {
            item.pendingInboxCount > 0 -> NeedsYouNumericBadge(count = item.pendingInboxCount)
            item.status == "done" -> Icon(
                imageVector = Icons.Rounded.Check,
                contentDescription = "已完成",
                tint = elloColors.dotSuccess,
                modifier = Modifier.size(18.dp),
            )
            progressPct != null -> Text(
                text = "${progressPct}%",
                style = MaterialTheme.typography.labelLarge,
                color = elloColors.link,
            )
            else -> Text(
                text = statusLabel(item.status),
                style = MaterialTheme.typography.bodySmall,
                color = elloColors.textMuted,
            )
        }
    }
}

private fun statusLabel(raw: String): String = when (raw) {
    "needs_you" -> "待拍板"
    "in_progress" -> "进行中"
    "waiting" -> "等待中"
    "done" -> "已完成"
    "cancelled" -> "已取消"
    else -> "计划中"
}
