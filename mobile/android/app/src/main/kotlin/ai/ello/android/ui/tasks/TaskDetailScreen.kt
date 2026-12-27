package ai.ello.android.ui.tasks

import ai.ello.android.core.designsystem.BorderlessAvatar
import ai.ello.android.core.designsystem.BorderlessListGroup
import ai.ello.android.core.designsystem.ElloTheme
import ai.ello.android.core.designsystem.FloatingPillComposer
import ai.ello.android.core.designsystem.HairlineIndents
import ai.ello.android.core.designsystem.IndentedHairlineDivider
import ai.ello.android.core.designsystem.OfflineStatusBanner
import ai.ello.android.core.designsystem.SectionHeader
import ai.ello.android.core.designsystem.StatusDot
import ai.ello.android.core.designsystem.StatusDotKind
import ai.ello.android.core.model.CalmConnectionState
import ai.ello.android.core.model.GitHubLinkSnapshotView
import ai.ello.android.core.model.WorkItemArtifactView
import ai.ello.android.core.model.WorkItemCommentView
import ai.ello.android.ui.common.ArtifactDisplayKind
import ai.ello.android.ui.common.ElloMediaSupport
import ai.ello.android.ui.common.ElloUiFormatters
import ai.ello.android.ui.common.rememberDownsampledImageBitmap
import android.content.Intent
import android.net.Uri
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.PickVisualMediaRequest
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.detectTransformGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.rounded.ArrowBack
import androidx.compose.material.icons.outlined.AccountTree
import androidx.compose.material.icons.outlined.AttachFile
import androidx.compose.material.icons.outlined.Description
import androidx.compose.material.icons.outlined.Image
import androidx.compose.material.icons.rounded.Check
import androidx.compose.material.icons.rounded.ChevronRight
import androidx.compose.material.icons.rounded.Close
import androidx.compose.material.icons.rounded.ContentCopy
import androidx.compose.material.icons.rounded.Download
import androidx.compose.material.icons.rounded.KeyboardArrowDown
import androidx.compose.material.icons.rounded.KeyboardArrowUp
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.core.content.FileProvider
import androidx.hilt.navigation.compose.hiltViewModel
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.mikepenz.markdown.m3.Markdown
import com.mikepenz.markdown.m3.markdownColor
import com.mikepenz.markdown.m3.markdownTypography
import kotlinx.coroutines.launch

/**
 * Flat WorkItem detail & shared artifacts screen (`04-task-detail-artifacts`):
 * borderless top bar with optically centered `k / N` + `↑ / ↓` paging, `查看原话 ↗` deep link,
 * `完成标准`, `共享产物` (Markdown reader / zoomable lightbox / system share), `动态` timeline,
 * and `56.dp` `FloatingPillComposer`.
 */
@Composable
fun TaskDetailScreen(
    itemId: String,
    siblingIds: List<String>,
    onBack: () -> Unit,
    onOpenSourceChat: (botId: String, botName: String, sessionId: String, aroundSeq: Long?) -> Unit,
    modifier: Modifier = Modifier,
    viewModel: TaskDetailViewModel = hiltViewModel(),
) {
    LaunchedEffect(itemId, siblingIds) {
        viewModel.bind(itemId, siblingIds)
    }

    val state by viewModel.uiState.collectAsStateWithLifecycle()
    val elloColors = ElloTheme.colors
    val context = LocalContext.current
    val coroutineScope = rememberCoroutineScope()

    LaunchedEffect(Unit) {
        viewModel.downloadEvents.collect { event ->
            runCatching {
                val safeName = event.filename.replace(Regex("[^A-Za-z0-9._-]"), "_").ifBlank { "artifact.bin" }
                val target = ElloMediaSupport.writeCacheShareFile(
                    context = context,
                    subdir = "shared_artifacts",
                    safeFilename = safeName,
                    bytes = event.bytes,
                )
                val uri = FileProvider.getUriForFile(context, "${context.packageName}.fileprovider", target)
                val shareIntent = Intent(Intent.ACTION_SEND).apply {
                    type = event.contentType.ifBlank { "application/octet-stream" }
                    putExtra(Intent.EXTRA_STREAM, uri)
                    addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
                }
                context.startActivity(Intent.createChooser(shareIntent, event.filename))
            }
        }
    }

    val imagePicker = rememberLauncherForActivityResult(
        contract = ActivityResultContracts.PickVisualMedia(),
    ) { uri ->
        if (uri != null) {
            coroutineScope.launch {
                val loaded = ElloMediaSupport.readBoundedUriImage(
                    context = context,
                    uri = uri,
                    fallbackPrefix = "photo",
                )
                if (loaded != null) {
                    viewModel.uploadImageAttachment(loaded.filename, loaded.contentType, loaded.bytes)
                }
            }
        }
    }

    Box(modifier = modifier.fillMaxSize()) {
        Column(
            modifier = Modifier
                .fillMaxSize()
                .background(elloColors.groupedPage)
                .imePadding()
                .navigationBarsPadding(),
        ) {
            // Transparent borderless top bar: Back + optically centered k / N + ↑ / ↓ paging
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .height(54.dp)
                    .padding(horizontal = 6.dp),
            ) {
                IconButton(
                    onClick = onBack,
                    modifier = Modifier
                        .size(44.dp)
                        .align(Alignment.CenterStart),
                ) {
                    Icon(
                        imageVector = Icons.AutoMirrored.Rounded.ArrowBack,
                        contentDescription = "返回",
                        tint = MaterialTheme.colorScheme.onSurface,
                    )
                }

                if (state.totalCount > 0) {
                    Text(
                        text = "${state.currentIndex} / ${state.totalCount}",
                        style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                        color = MaterialTheme.colorScheme.onSurface,
                        modifier = Modifier.align(Alignment.Center),
                    )
                }

                Row(
                    modifier = Modifier.align(Alignment.CenterEnd),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    IconButton(
                        onClick = viewModel::navigatePrevious,
                        enabled = state.canGoPrevious,
                        modifier = Modifier
                            .size(44.dp)
                            .alpha(if (state.canGoPrevious) 1f else 0.35f),
                    ) {
                        Icon(
                            imageVector = Icons.Rounded.KeyboardArrowUp,
                            contentDescription = "上一条任务",
                            tint = MaterialTheme.colorScheme.onSurface,
                        )
                    }
                    IconButton(
                        onClick = viewModel::navigateNext,
                        enabled = state.canGoNext,
                        modifier = Modifier
                            .size(44.dp)
                            .alpha(if (state.canGoNext) 1f else 0.35f),
                    ) {
                        Icon(
                            imageVector = Icons.Rounded.KeyboardArrowDown,
                            contentDescription = "下一条任务",
                            tint = MaterialTheme.colorScheme.onSurface,
                        )
                    }
                }
            }

            val calm = state.calmConnectionState
            if (calm is CalmConnectionState.OfflineCached) {
                OfflineStatusBanner(
                    onRetry = viewModel::retrySync,
                    message = ElloUiFormatters.offlineBannerMessage(calm),
                )
            }

            state.errorMessage?.let { err ->
                BorderlessListGroup(
                    containerColor = elloColors.insetSurface,
                    contentPadding = PaddingValues(horizontal = 14.dp, vertical = 10.dp),
                    modifier = Modifier.padding(horizontal = 16.dp, vertical = 4.dp),
                ) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.SpaceBetween,
                    ) {
                        Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.weight(1f)) {
                            StatusDot(kind = StatusDotKind.ERROR)
                            Spacer(Modifier.width(8.dp))
                            Text(
                                text = err,
                                style = MaterialTheme.typography.bodySmall,
                                color = MaterialTheme.colorScheme.onSurface,
                            )
                        }
                        IconButton(onClick = viewModel::clearError, modifier = Modifier.size(32.dp)) {
                            Icon(
                                imageVector = Icons.Rounded.Close,
                                contentDescription = "关闭提示",
                                tint = elloColors.textMuted,
                                modifier = Modifier.size(16.dp),
                            )
                        }
                    }
                }
            }

            val detail = state.detail
            if (state.isLoading && detail == null) {
                Box(
                    modifier = Modifier
                        .weight(1f)
                        .fillMaxWidth(),
                    contentAlignment = Alignment.Center,
                ) {
                    CircularProgressIndicator(
                        color = elloColors.dotRunning,
                        strokeWidth = 2.dp,
                        modifier = Modifier.size(28.dp),
                    )
                }
            } else if (detail != null) {
                val pureOwnerName = detail.ownerBotName.removePrefix("@")
                val ownerAvatarRef = state.botAvatarById[detail.ownerBotId]
                val sourceSessionId = detail.source?.sessionId ?: detail.sessionId
                val sourceSeq = detail.source?.seq?.takeIf { it > 0L }

                LazyColumn(
                    modifier = Modifier
                        .weight(1f)
                        .fillMaxWidth(),
                    contentPadding = PaddingValues(start = 16.dp, end = 16.dp, top = 6.dp, bottom = 20.dp),
                ) {
                    // Flat 20sp Bold title + owner Bot + `查看原话 ↗` + flat PR status row
                    item(key = "header_block") {
                        Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                            Text(
                                text = detail.title,
                                style = MaterialTheme.typography.headlineSmall,
                                color = MaterialTheme.colorScheme.onSurface,
                            )

                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.SpaceBetween,
                            ) {
                                Row(
                                    verticalAlignment = Alignment.CenterVertically,
                                    modifier = Modifier.weight(1f),
                                ) {
                                    BorderlessAvatar(
                                        name = pureOwnerName,
                                        avatarRef = ownerAvatarRef,
                                        size = 24.dp,
                                    )
                                    Spacer(Modifier.width(8.dp))
                                    Text(
                                        text = "$pureOwnerName · ${ElloUiFormatters.workItemStatusLabel(detail.status)}",
                                        style = MaterialTheme.typography.bodyMedium,
                                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis,
                                    )
                                }

                                if (!sourceSessionId.isNullOrBlank()) {
                                    Text(
                                        text = "查看原话 ↗",
                                        style = MaterialTheme.typography.labelLarge.copy(fontWeight = FontWeight.Medium),
                                        color = elloColors.link,
                                        modifier = Modifier
                                            .clip(RoundedCornerShape(8.dp))
                                            .clickable {
                                                onOpenSourceChat(
                                                    detail.ownerBotId,
                                                    pureOwnerName,
                                                    sourceSessionId,
                                                    sourceSeq,
                                                )
                                            }
                                            .padding(horizontal = 6.dp, vertical = 6.dp),
                                    )
                                }
                            }

                            detail.resolveGitHubPrDisplay()?.let { pr ->
                                FlatPrStatusLine(
                                    pr = pr,
                                    onClick = {
                                        if (pr.url.startsWith("https://")) {
                                            runCatching {
                                                context.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(pr.url)))
                                            }
                                        }
                                    },
                                )
                            }
                        }
                    }

                    // `完成标准` borderless group (omitted when empty)
                    if (detail.doneMeans.isNotBlank()) {
                        item(key = "done_means_header") {
                            SectionHeader(title = "完成标准")
                        }
                        item(key = "done_means_group") {
                            BorderlessListGroup(
                                contentPadding = PaddingValues(16.dp),
                            ) {
                                Text(
                                    text = detail.doneMeans,
                                    style = MaterialTheme.typography.bodyMedium.copy(
                                        lineHeight = MaterialTheme.typography.bodyLarge.lineHeight,
                                    ),
                                    color = MaterialTheme.colorScheme.onSurface,
                                )
                            }
                        }
                    }

                    // `共享产物` borderless group (62dp indented hairlines)
                    if (detail.artifacts.isNotEmpty()) {
                        item(key = "artifacts_header") {
                            SectionHeader(
                                title = "共享产物",
                                trailingText = "${detail.artifacts.size} 份",
                            )
                        }
                        item(key = "artifacts_group") {
                            BorderlessListGroup {
                                detail.artifacts.forEachIndexed { idx, artifact ->
                                    if (idx > 0) {
                                        IndentedHairlineDivider(startIndent = HairlineIndents.ArtifactIcon34)
                                    }
                                    SharedArtifactRow(
                                        artifact = artifact,
                                        onClick = {
                                            when (ElloUiFormatters.classifyArtifact(artifact.contentType, artifact.filename)) {
                                                ArtifactDisplayKind.MARKDOWN -> viewModel.openMarkdownArtifact(artifact)
                                                ArtifactDisplayKind.IMAGE -> viewModel.openImageArtifact(artifact)
                                                ArtifactDisplayKind.ATTACHMENT -> viewModel.downloadAndShareArtifact(artifact)
                                            }
                                        },
                                    )
                                }
                            }
                        }
                    }

                    // `动态` timeline: progress & answer receipts flat on canvas; comments in 16dp surfaceGroup
                    if (detail.comments.isNotEmpty()) {
                        item(key = "activity_header") {
                            SectionHeader(title = "动态")
                        }
                        detail.comments.forEach { comment ->
                            item(key = "comment_${comment.id}") {
                                WorkItemTimelineEntry(
                                    comment = comment,
                                    botAvatarById = state.botAvatarById,
                                    botNameById = state.botNameById,
                                    defaultBotName = pureOwnerName,
                                    defaultBotAvatarRef = ownerAvatarRef,
                                )
                                Spacer(Modifier.height(10.dp))
                            }
                        }
                    }
                }

                // Optional subtle `仅补充说明` switch bar only when typing
                if (state.composerText.isNotBlank()) {
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .padding(horizontal = 20.dp, vertical = 2.dp),
                        horizontalArrangement = Arrangement.End,
                    ) {
                        Text(
                            text = if (state.plainSupplementalMode) "仅补充说明（不打断任务）· 已开启" else "切换为仅补充说明（不打断）",
                            style = MaterialTheme.typography.bodySmall,
                            color = if (state.plainSupplementalMode) elloColors.link else elloColors.textMuted,
                            modifier = Modifier
                                .clip(RoundedCornerShape(8.dp))
                                .clickable(onClick = viewModel::togglePlainSupplementalMode)
                                .padding(horizontal = 6.dp, vertical = 4.dp),
                        )
                    }
                }

                FloatingPillComposer(
                    value = state.composerText,
                    onValueChange = viewModel::updateComposerText,
                    onSend = viewModel::submitComment,
                    placeholder = if (state.isOffline) {
                        "离线状态下暂不可补充评论"
                    } else {
                        "补充说明或回复 $pureOwnerName..."
                    },
                    enabled = !state.isOffline && !state.isSubmittingComment,
                    onAddAttachment = {
                        imagePicker.launch(PickVisualMediaRequest(ActivityResultContracts.PickVisualMedia.ImageOnly))
                    },
                    modifier = Modifier.padding(horizontal = 16.dp, vertical = 10.dp),
                )
            } else {
                Box(
                    modifier = Modifier
                        .weight(1f)
                        .fillMaxWidth(),
                    contentAlignment = Alignment.Center,
                ) {
                    Text(
                        text = "暂无任务详情",
                        style = MaterialTheme.typography.bodyMedium,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                    )
                }
            }
        }

        // Full-screen Markdown / Image Artifact Viewer overlay
        state.artifactPreview?.let { preview ->
            ArtifactPreviewOverlay(
                preview = preview,
                onDismiss = viewModel::dismissArtifactPreview,
            )
        }
    }
}

@Composable
private fun FlatPrStatusLine(
    pr: GitHubLinkSnapshotView,
    onClick: () -> Unit,
) {
    val label = buildList {
        if (pr.number > 0) add("PR #${pr.number}")
        if (pr.title.isNotBlank()) add(pr.title)
        val ci = pr.ciSummary.ifBlank {
            when (pr.ciStatus) {
                "passed", "success" -> "全部检查通过"
                "failed", "failure" -> "检查未通过"
                "pending", "running" -> "检查进行中"
                else -> ""
            }
        }
        if (ci.isNotBlank()) add(ci)
    }.joinToString(" · ")

    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(8.dp))
            .clickable(enabled = pr.url.startsWith("https://"), onClick = onClick)
            .padding(vertical = 2.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Icon(
            imageVector = Icons.Outlined.AccountTree,
            contentDescription = null,
            tint = MaterialTheme.colorScheme.onSurfaceVariant,
            modifier = Modifier.size(16.dp),
        )
        Spacer(Modifier.width(7.dp))
        Text(
            text = label,
            style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

@Composable
private fun SharedArtifactRow(
    artifact: WorkItemArtifactView,
    onClick: () -> Unit,
) {
    val elloColors = ElloTheme.colors
    val kind = remember(artifact.contentType, artifact.filename) {
        ElloUiFormatters.classifyArtifact(artifact.contentType, artifact.filename)
    }
    val icon = when (kind) {
        ArtifactDisplayKind.MARKDOWN -> Icons.Outlined.Description
        ArtifactDisplayKind.IMAGE -> Icons.Outlined.Image
        ArtifactDisplayKind.ATTACHMENT -> Icons.Outlined.AttachFile
    }
    val typeLabel = when (kind) {
        ArtifactDisplayKind.MARKDOWN -> "Markdown 报告"
        ArtifactDisplayKind.IMAGE -> "屏幕截图"
        ArtifactDisplayKind.ATTACHMENT -> "附件"
    }
    val sizeStr = ElloUiFormatters.formatFileSize(artifact.sizeBytes)

    Row(
        modifier = Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 60.dp)
            .clickable(onClick = onClick)
            .padding(horizontal = 16.dp, vertical = 11.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Box(
            modifier = Modifier
                .size(34.dp)
                .clip(RoundedCornerShape(9.dp))
                .background(elloColors.insetSurface),
            contentAlignment = Alignment.Center,
        ) {
            Icon(
                imageVector = icon,
                contentDescription = null,
                tint = MaterialTheme.colorScheme.onSurfaceVariant,
                modifier = Modifier.size(18.dp),
            )
        }
        Spacer(Modifier.width(12.dp))
        Column(modifier = Modifier.weight(1f)) {
            Text(
                text = artifact.filename,
                style = MaterialTheme.typography.titleSmall,
                color = MaterialTheme.colorScheme.onSurface,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            Spacer(Modifier.height(2.dp))
            Text(
                text = "$typeLabel · $sizeStr",
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
                maxLines = 1,
            )
        }
        Spacer(Modifier.width(8.dp))
        Icon(
            imageVector = if (kind == ArtifactDisplayKind.ATTACHMENT) {
                Icons.Rounded.Download
            } else {
                Icons.Rounded.ChevronRight
            },
            contentDescription = null,
            tint = elloColors.textMuted,
            modifier = Modifier.size(18.dp),
        )
    }
}

@Composable
private fun WorkItemTimelineEntry(
    comment: WorkItemCommentView,
    botAvatarById: Map<String, String?>,
    botNameById: Map<String, String>,
    defaultBotName: String,
    defaultBotAvatarRef: String?,
) {
    val elloColors = ElloTheme.colors
    val progressPayload = comment.progress
    when {
        comment.kind == "progress" && progressPayload != null -> {
            val rawPercent = progressPayload.percent
            val label = progressPayload.note?.takeIf { it.isNotBlank() }
                ?: comment.body.ifBlank { "执行进度" }
            if (rawPercent == null) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(horizontal = 2.dp, vertical = 4.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    StatusDot(kind = StatusDotKind.RUNNING)
                    Spacer(Modifier.width(8.dp))
                    Text(
                        text = label,
                        style = MaterialTheme.typography.bodyMedium,
                        color = MaterialTheme.colorScheme.onSurface,
                    )
                }
            } else {
                val pct = rawPercent.coerceIn(0, 100)
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(horizontal = 2.dp, vertical = 4.dp),
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Text(
                            text = label,
                            style = MaterialTheme.typography.bodyMedium,
                            color = MaterialTheme.colorScheme.onSurface,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                            modifier = Modifier.weight(1f),
                        )
                        Spacer(Modifier.width(8.dp))
                        Text(
                            text = "$pct%",
                            style = MaterialTheme.typography.labelLarge.copy(fontWeight = FontWeight.SemiBold),
                            color = elloColors.link,
                        )
                    }
                    Box(
                        modifier = Modifier
                            .fillMaxWidth()
                            .height(5.dp)
                            .clip(RoundedCornerShape(3.dp))
                            .background(elloColors.translucentFill),
                    ) {
                        Box(
                            modifier = Modifier
                                .fillMaxHeight()
                                .fillMaxWidth(pct / 100f)
                                .clip(RoundedCornerShape(3.dp))
                                .background(elloColors.dotRunning),
                        )
                    }
                }
            }
        }

        comment.kind == "answer" || comment.kind == "ask_answer" || comment.replyToCommentId != null -> {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 2.dp, vertical = 4.dp),
                verticalAlignment = Alignment.Top,
            ) {
                Icon(
                    imageVector = Icons.Rounded.Check,
                    contentDescription = "已回答",
                    tint = elloColors.dotSuccess,
                    modifier = Modifier
                        .padding(top = 2.dp)
                        .size(16.dp),
                )
                Spacer(Modifier.width(8.dp))
                Text(
                    text = if (comment.body.isNotBlank()) "已回答 · ${comment.body}" else "已回答",
                    style = MaterialTheme.typography.bodyMedium,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
        }

        else -> {
            val isBot = comment.authorKind == "bot" || !comment.authorBotId.isNullOrBlank()
            val authorName = if (isBot) {
                comment.authorBotId?.let { botNameById[it] } ?: defaultBotName
            } else {
                "你"
            }
            val avatarRef = if (isBot) {
                comment.authorBotId?.let { botAvatarById[it] } ?: defaultBotAvatarRef
            } else {
                null
            }
            val timeStr = ElloUiFormatters.formatRelativeTime(comment.createdAt)

            BorderlessListGroup(
                contentPadding = PaddingValues(16.dp),
            ) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        BorderlessAvatar(
                            name = authorName,
                            avatarRef = avatarRef,
                            size = 26.dp,
                        )
                        Spacer(Modifier.width(8.dp))
                        Text(
                            text = authorName,
                            style = MaterialTheme.typography.titleSmall,
                            color = MaterialTheme.colorScheme.onSurface,
                        )
                    }
                    if (timeStr.isNotBlank()) {
                        Text(
                            text = timeStr,
                            style = MaterialTheme.typography.bodySmall,
                            color = elloColors.textMuted,
                        )
                    }
                }
                if (comment.body.isNotBlank()) {
                    Spacer(Modifier.height(8.dp))
                    Text(
                        text = comment.body,
                        style = MaterialTheme.typography.bodyMedium.copy(
                            lineHeight = MaterialTheme.typography.bodyLarge.lineHeight,
                        ),
                        color = MaterialTheme.colorScheme.onSurface,
                    )
                }
            }
        }
    }
}

@Composable
private fun ArtifactPreviewOverlay(
    preview: ArtifactPreviewState,
    onDismiss: () -> Unit,
) {
    val elloColors = ElloTheme.colors
    val clipboard = LocalClipboardManager.current

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(
                when (preview) {
                    is ArtifactPreviewState.Image -> Color(0xFF0A0A0B)
                    else -> elloColors.chatCanvas
                },
            )
            .statusBarsPadding()
            .navigationBarsPadding(),
    ) {
        val headerTint = if (preview is ArtifactPreviewState.Image) {
            Color(0xFFF4F4F6)
        } else {
            MaterialTheme.colorScheme.onSurface
        }
        val title = when (preview) {
            is ArtifactPreviewState.Loading -> preview.filename
            is ArtifactPreviewState.Markdown -> preview.filename
            is ArtifactPreviewState.Image -> preview.filename
        }

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .height(54.dp)
                .padding(horizontal = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                modifier = Modifier.weight(1f),
            ) {
                IconButton(onClick = onDismiss, modifier = Modifier.size(44.dp)) {
                    Icon(
                        imageVector = Icons.AutoMirrored.Rounded.ArrowBack,
                        contentDescription = "关闭预览",
                        tint = headerTint,
                    )
                }
                Text(
                    text = title,
                    style = MaterialTheme.typography.titleMedium,
                    color = headerTint,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }

            if (preview is ArtifactPreviewState.Markdown) {
                IconButton(
                    onClick = { clipboard.setText(AnnotatedString(preview.content)) },
                    modifier = Modifier.size(44.dp),
                ) {
                    Icon(
                        imageVector = Icons.Rounded.ContentCopy,
                        contentDescription = "复制全文",
                        tint = headerTint,
                        modifier = Modifier.size(20.dp),
                    )
                }
            }
        }

        when (preview) {
            is ArtifactPreviewState.Loading -> {
                Box(
                    modifier = Modifier.fillMaxSize(),
                    contentAlignment = Alignment.Center,
                ) {
                    CircularProgressIndicator(
                        color = elloColors.dotRunning,
                        strokeWidth = 2.dp,
                        modifier = Modifier.size(28.dp),
                    )
                }
            }

            is ArtifactPreviewState.Markdown -> {
                Column(
                    modifier = Modifier
                        .fillMaxSize()
                        .verticalScroll(rememberScrollState())
                        .padding(horizontal = 16.dp, vertical = 12.dp),
                ) {
                    Markdown(
                        content = preview.content,
                        colors = markdownColor(
                            text = elloColors.chatText,
                            codeText = MaterialTheme.colorScheme.onSurface,
                            inlineCodeText = MaterialTheme.colorScheme.onSurface,
                            linkText = elloColors.link,
                            codeBackground = elloColors.codeWellBg,
                            inlineCodeBackground = elloColors.translucentFill,
                            dividerColor = elloColors.hairline,
                        ),
                        typography = markdownTypography(
                            text = MaterialTheme.typography.bodyLarge,
                            paragraph = MaterialTheme.typography.bodyLarge,
                            code = ElloTheme.monospaceCodeStyle,
                            inlineCode = ElloTheme.monospaceCodeStyle,
                        ),
                        modifier = Modifier.fillMaxWidth(),
                    )
                    Spacer(Modifier.height(24.dp))
                }
            }

            is ArtifactPreviewState.Image -> {
                val bitmap = rememberDownsampledImageBitmap(
                    cacheKey = preview.filename to preview.bytes.size,
                    maxDimensionPx = 2048,
                ) {
                    preview.bytes
                }
                var scale by remember { mutableFloatStateOf(1f) }
                var offset by remember { mutableStateOf(Offset.Zero) }

                Box(
                    modifier = Modifier
                        .fillMaxSize()
                        .pointerInput(Unit) {
                            detectTransformGestures { _, pan, zoom, _ ->
                                val nextScale = (scale * zoom).coerceIn(1f, 4f)
                                scale = nextScale
                                offset = if (nextScale > 1f) offset + pan else Offset.Zero
                            }
                        },
                    contentAlignment = Alignment.Center,
                ) {
                    if (bitmap != null) {
                        Image(
                            bitmap = bitmap,
                            contentDescription = preview.filename,
                            contentScale = ContentScale.Fit,
                            modifier = Modifier
                                .fillMaxSize()
                                .graphicsLayer {
                                    scaleX = scale
                                    scaleY = scale
                                    translationX = offset.x
                                    translationY = offset.y
                                },
                        )
                    } else {
                        Text(
                            text = "无法解析该图片",
                            style = MaterialTheme.typography.bodyMedium,
                            color = Color(0xFFA1A1AA),
                        )
                    }
                }
            }
        }
    }
}
