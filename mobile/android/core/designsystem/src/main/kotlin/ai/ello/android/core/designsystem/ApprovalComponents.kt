package ai.ello.android.core.designsystem

import ai.ello.android.core.model.InboxItemView
import ai.ello.android.core.model.InboxKind
import ai.ello.android.core.model.InboxPayloadExtractor
import ai.ello.android.core.model.InboxReviewField
import ai.ello.android.core.model.formatEd25519FingerprintGroups
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.rounded.ArrowBack
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties

/**
 * Borderless recessed key-value metadata well (`15.dp` concentric radius, `16.dp` indented hairlines).
 */
@Composable
fun InsetKeyValueGroup(
    fields: List<InboxReviewField>,
    modifier: Modifier = Modifier,
    containerColor: Color = ElloTheme.colors.insetSurface,
) {
    if (fields.isEmpty()) return
    Column(
        modifier = modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(ElloRadii.InsetWell))
            .background(containerColor),
    ) {
        fields.forEachIndexed { index, field ->
            if (index > 0) {
                IndentedHairlineDivider(startIndent = HairlineIndents.KeyValue)
            }
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .defaultMinSize(minHeight = 44.dp)
                    .padding(horizontal = 14.dp, vertical = 10.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Text(
                    text = field.label,
                    style = MaterialTheme.typography.bodyMedium,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
                Spacer(Modifier.width(14.dp))
                Text(
                    text = field.value,
                    style = if (field.monospace) {
                        ElloTheme.monospaceCodeStyle
                    } else {
                        MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium)
                    },
                    color = MaterialTheme.colorScheme.onSurface,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                    textAlign = TextAlign.End,
                )
            }
        }
    }
}

/**
 * `24.dp` concentric floating approval card that slides up inside the chat stream
 * (`06-chat-floating-approval`), hiding the bottom composer while preserving unsent drafts
 * when folded via `稍后`.
 */
@Composable
fun ChatFloatingApprovalCard(
    item: InboxItemView,
    onAllowOnce: () -> Unit,
    onAllowSession: (() -> Unit)?,
    onDeny: () -> Unit,
    onDeferLater: () -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
    isSubmitting: Boolean = false,
    needsRefresh: Boolean = false,
    onRefreshLatest: (() -> Unit)? = null,
) {
    val elloColors = ElloTheme.colors
    val details = remember(item) { InboxPayloadExtractor.extractReviewDetails(item) }
    val primaryLabel = if (isSubmitting) {
        "正在提交…"
    } else {
        when (item.kind) {
            InboxKind.CMD -> "允许一次"
            InboxKind.BROWSER_WRITE -> "允许本次操作"
            InboxKind.COMPUTER_FOREGROUND -> "允许执行"
            InboxKind.BROWSER_HANDOFF -> "已在桌面端完成"
            else -> "允许执行"
        }
    }

    Surface(
        modifier = modifier
            .fillMaxWidth()
            .padding(horizontal = 12.dp, vertical = 8.dp),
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
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    StatusDot(kind = StatusDotKind.WARNING)
                    Spacer(Modifier.width(8.dp))
                    Text(
                        text = details.headerBadgeLabel.ifBlank { "命令执行审批" },
                        style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                        color = MaterialTheme.colorScheme.onSurface,
                    )
                }
                ElloTextActionButton(
                    text = "稍后",
                    onClick = onDeferLater,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }

            if (details.primaryText.isNotBlank()) {
                Text(
                    text = details.primaryText,
                    style = MaterialTheme.typography.bodyMedium,
                    color = MaterialTheme.colorScheme.onSurface,
                )
            }

            val codeBlock = details.codeBlock
            if (!codeBlock.isNullOrBlank()) {
                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .heightIn(max = 160.dp)
                        .clip(RoundedCornerShape(ElloRadii.InsetWell))
                        .background(elloColors.codeWellBg)
                        .padding(horizontal = 14.dp, vertical = 12.dp)
                        .horizontalScroll(rememberScrollState())
                        .verticalScroll(rememberScrollState()),
                ) {
                    Text(
                        text = codeBlock,
                        style = ElloTheme.monospaceCodeStyle,
                        color = MaterialTheme.colorScheme.onSurface,
                    )
                }
            }

            InsetKeyValueGroup(
                fields = details.fields,
                containerColor = elloColors.wellSurface,
            )

            if (needsRefresh && onRefreshLatest != null) {
                Text(
                    text = "提案内容已更新，请核对最新内容后再确认",
                    style = MaterialTheme.typography.bodySmall,
                    color = elloColors.dotWarning,
                )
                ElloPrimaryButton(
                    text = "刷新最新内容",
                    onClick = onRefreshLatest,
                    modifier = Modifier.fillMaxWidth(),
                )
            } else {
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    ElloPrimaryButton(
                        text = primaryLabel,
                        onClick = onAllowOnce,
                        enabled = enabled && !isSubmitting && item.isActionable,
                        modifier = Modifier.fillMaxWidth(),
                    )
                    if (item.kind == InboxKind.CMD && onAllowSession != null) {
                        ElloSecondaryButton(
                            text = "本会话允许同类命令",
                            onClick = onAllowSession,
                            enabled = enabled && !isSubmitting && item.isActionable,
                            modifier = Modifier.fillMaxWidth(),
                        )
                    }
                    ElloTextActionButton(
                        text = if (item.kind == InboxKind.BROWSER_HANDOFF) "取消本次接力" else "拒绝",
                        onClick = onDeny,
                        enabled = enabled && !isSubmitting && item.isActionable,
                        color = elloColors.dotError,
                        modifier = Modifier.fillMaxWidth(),
                    )
                }
            }
        }
    }
}

/**
 * Immersive single-card Mobile Deck scaffold (`09-deck-needs-you`, `10-deck-bot-offer`,
 * `11-deck-soul-diff`) featuring optically centered `k / N` progress, `跳过` action,
 * `24.dp` borderless card with subtle lower stack depth hint, and thumb-zone bottom action stack.
 */
@Composable
fun MobileDeckScaffold(
    currentIndex: Int,
    totalCount: Int,
    onBack: () -> Unit,
    onSkip: (() -> Unit)?,
    cardContent: @Composable ColumnScope.() -> Unit,
    bottomActions: @Composable ColumnScope.() -> Unit,
    modifier: Modifier = Modifier,
) {
    val elloColors = ElloTheme.colors
    val hasNextCard = totalCount > 1

    Column(
        modifier = modifier
            .fillMaxSize()
            .background(elloColors.groupedPage)
            .statusBarsPadding()
            .navigationBarsPadding(),
    ) {
        // Transparent borderless top bar with optically centered k / N counter
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .height(52.dp)
                .padding(horizontal = 8.dp),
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

            if (totalCount > 0) {
                Text(
                    text = "${currentIndex.coerceIn(1, totalCount)} / $totalCount",
                    style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                    color = MaterialTheme.colorScheme.onSurface,
                    modifier = Modifier.align(Alignment.Center),
                )
            }

            if (onSkip != null && totalCount > 1) {
                ElloTextActionButton(
                    text = "跳过",
                    onClick = onSkip,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                    modifier = Modifier.align(Alignment.CenterEnd),
                )
            }
        }

        // Focused 24.dp single card + 10.dp soft under-card stack hint
        Box(
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth()
                .padding(horizontal = 16.dp, vertical = 6.dp),
        ) {
            if (hasNextCard) {
                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(horizontal = 14.dp)
                        .height(24.dp)
                        .align(Alignment.BottomCenter)
                        .clip(RoundedCornerShape(ElloRadii.ModalAndDeckCard))
                        .background(elloColors.surfaceGroup.copy(alpha = if (elloColors.isDark) 0.55f else 0.72f)),
                )
            }

            Surface(
                modifier = Modifier
                    .fillMaxSize()
                    .padding(bottom = if (hasNextCard) 10.dp else 0.dp),
                shape = RoundedCornerShape(ElloRadii.ModalAndDeckCard),
                color = elloColors.surfaceGroup,
                tonalElevation = 0.dp,
                shadowElevation = 0.dp,
            ) {
                Column(
                    modifier = Modifier
                        .fillMaxSize()
                        .verticalScroll(rememberScrollState())
                        .padding(18.dp),
                    content = cardContent,
                )
            }
        }

        // Pinned single-hand thumb action stack
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 16.dp, vertical = 12.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp),
            content = bottomActions,
        )
    }
}

/**
 * Borderless recessed Unified Diff viewport (`11-deck-soul-diff`) with `SOUL.md` header,
 * `+N / -M` `tnum` diff counts, semantic green/red line highlights, and `全屏对比` trigger.
 */
@Composable
fun CompactUnifiedDiffView(
    unifiedDiff: String,
    modifier: Modifier = Modifier,
    fileName: String = "SOUL.md",
    addedLines: Int? = null,
    removedLines: Int? = null,
    maxHeightDp: Int = 260,
    onOpenFullDiff: (() -> Unit)? = null,
) {
    val elloColors = ElloTheme.colors
    val lines = remember(unifiedDiff) { unifiedDiff.lines() }

    Column(
        modifier = modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(ElloRadii.InsetWell))
            .background(elloColors.insetSurface),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 14.dp, vertical = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text(
                    text = fileName,
                    style = ElloTheme.monospaceCodeStyle.copy(fontWeight = FontWeight.SemiBold),
                    color = MaterialTheme.colorScheme.onSurface,
                )
                if (addedLines != null || removedLines != null) {
                    Spacer(Modifier.width(10.dp))
                    Text(
                        text = "+${addedLines ?: 0}",
                        style = ElloTheme.monospaceCodeStyle.copy(fontWeight = FontWeight.Medium),
                        color = elloColors.dotSuccess,
                    )
                    Spacer(Modifier.width(4.dp))
                    Text(
                        text = "-${removedLines ?: 0}",
                        style = ElloTheme.monospaceCodeStyle.copy(fontWeight = FontWeight.Medium),
                        color = elloColors.dotError,
                    )
                }
            }
            if (onOpenFullDiff != null) {
                Text(
                    text = "全屏对比",
                    style = MaterialTheme.typography.labelLarge,
                    color = elloColors.link,
                    modifier = Modifier
                        .clip(RoundedCornerShape(6.dp))
                        .clickable(onClick = onOpenFullDiff)
                        .padding(horizontal = 6.dp, vertical = 4.dp),
                )
            }
        }

        IndentedHairlineDivider(startIndent = 0.dp)

        Column(
            modifier = Modifier
                .fillMaxWidth()
                .then(if (maxHeightDp > 0) Modifier.heightIn(max = maxHeightDp.dp) else Modifier)
                .verticalScroll(rememberScrollState())
                .horizontalScroll(rememberScrollState())
                .padding(vertical = 6.dp),
        ) {
            lines.forEach { line ->
                val isAdd = line.startsWith('+') && !line.startsWith("+++")
                val isDel = line.startsWith('-') && !line.startsWith("---")
                val bg = when {
                    isAdd -> elloColors.diffAddBg
                    isDel -> elloColors.diffDelBg
                    else -> Color.Transparent
                }
                val fg = when {
                    isAdd -> elloColors.diffAddFg
                    isDel -> elloColors.diffDelFg
                    line.startsWith("@@") -> elloColors.textMuted
                    else -> MaterialTheme.colorScheme.onSurfaceVariant
                }
                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .background(bg)
                        .padding(horizontal = 14.dp, vertical = 1.5.dp),
                ) {
                    Text(
                        text = line.ifEmpty { " " },
                        style = ElloTheme.monospaceCodeStyle,
                        color = fg,
                        softWrap = false,
                    )
                }
            }
        }
    }
}

/**
 * Centered recessed `16.dp` fingerprint verification box (`13-pairing-verify`), rendering the
 * 11-character Base64URL Ed25519 host public-key fingerprint as `XXXX · XXXX · XXX`.
 */
@Composable
fun Ed25519FingerprintBox(
    fingerprint: String,
    modifier: Modifier = Modifier,
    headerLabel: String = "Ed25519 主机公钥指纹",
    caption: String = "",
) {
    val elloColors = ElloTheme.colors
    val grouped = remember(fingerprint) { formatEd25519FingerprintGroups(fingerprint) }

    Column(
        modifier = modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(ElloRadii.ListGroup))
            .background(elloColors.insetSurface)
            .padding(horizontal = 16.dp, vertical = 18.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        if (headerLabel.isNotBlank()) {
            Text(
                text = headerLabel,
                style = MaterialTheme.typography.bodySmall,
                color = elloColors.textMuted,
                textAlign = TextAlign.Center,
            )
        }
        Text(
            text = grouped,
            style = ElloTheme.fingerprintDisplayStyle,
            color = MaterialTheme.colorScheme.onSurface,
            textAlign = TextAlign.Center,
            maxLines = 1,
        )
        if (caption.isNotBlank()) {
            Text(
                text = caption,
                style = MaterialTheme.typography.bodySmall,
                color = elloColors.textMuted,
                textAlign = TextAlign.Center,
            )
        }
    }
}

/**
 * Full-screen scrim + centered `24.dp` borderless paper-and-ink modal (`14-auth-401-modal`)
 * dedicated to single-host HTTP `401` credential isolation recovery.
 *
 * Uses [DialogProperties] (`dismissOnBackPress = false`, `dismissOnClickOutside = false`) so
 * neither outside taps nor the Android system Back key can bypass recovery.
 */
@Composable
fun HostAuthInvalidDialog(
    hostName: String,
    hasOtherHosts: Boolean,
    onRescanQr: () -> Unit,
    onSecondaryAction: () -> Unit,
    modifier: Modifier = Modifier,
    secondaryLabelOverride: String? = null,
) {
    val elloColors = ElloTheme.colors
    val interceptClicks = remember { MutableInteractionSource() }
    val secondaryLabel = secondaryLabelOverride ?: if (hasOtherHosts) "切换到其他主机" else "暂时离线查看缓存"

    Dialog(
        onDismissRequest = {},
        properties = DialogProperties(
            dismissOnBackPress = false,
            dismissOnClickOutside = false,
            usePlatformDefaultWidth = false,
        ),
    ) {
        Box(
            modifier = modifier
                .fillMaxSize()
                .background(MaterialTheme.colorScheme.scrim)
                .clickable(
                    interactionSource = interceptClicks,
                    indication = null,
                    onClick = {},
                )
                .padding(horizontal = 24.dp),
            contentAlignment = Alignment.Center,
        ) {
            Surface(
                modifier = Modifier.fillMaxWidth(),
                shape = RoundedCornerShape(ElloRadii.ModalAndDeckCard),
                color = elloColors.surfaceFloating,
                tonalElevation = 0.dp,
                shadowElevation = 0.dp,
            ) {
                Column(
                    modifier = Modifier.padding(22.dp),
                    verticalArrangement = Arrangement.spacedBy(14.dp),
                ) {
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        StatusDot(kind = StatusDotKind.ERROR)
                        Spacer(Modifier.width(9.dp))
                        Text(
                            text = "$hostName 凭据已失效",
                            style = MaterialTheme.typography.titleLarge,
                            color = MaterialTheme.colorScheme.onSurface,
                        )
                    }

                    Text(
                        text = "该主机的访问权限已被撤销或已过期。当前仅停用这台主机并清除本机凭据，其余已配对主机不受影响。",
                        style = MaterialTheme.typography.bodyMedium,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                    )

                    Spacer(Modifier.height(4.dp))

                    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                        ElloPrimaryButton(
                            text = "重新扫码配对",
                            onClick = onRescanQr,
                            modifier = Modifier.fillMaxWidth(),
                        )
                        ElloSecondaryButton(
                            text = secondaryLabel,
                            onClick = onSecondaryAction,
                            modifier = Modifier.fillMaxWidth(),
                        )
                    }
                }
            }
        }
    }
}
