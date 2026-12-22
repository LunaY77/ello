package ai.ello.android.core.designsystem

import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

/** Semantic status for the `7dp` Ello status dot. */
enum class StatusDotKind {
    RUNNING,
    SUCCESS,
    WARNING,
    ERROR,
    IDLE,
}

/**
 * Standard `7dp` status indicator dot.
 *
 * Uses a restrained 2.2s breathing alpha cycle exclusively when [kind] is [StatusDotKind.RUNNING].
 */
@Composable
fun StatusDot(
    kind: StatusDotKind,
    modifier: Modifier = Modifier,
    size: Dp = 7.dp,
    ringColor: Color? = null,
) {
    val elloColors = ElloTheme.colors
    val dotColor = when (kind) {
        StatusDotKind.RUNNING -> elloColors.dotRunning
        StatusDotKind.SUCCESS -> elloColors.dotSuccess
        StatusDotKind.WARNING -> elloColors.dotWarning
        StatusDotKind.ERROR -> elloColors.dotError
        StatusDotKind.IDLE -> elloColors.dotIdle
    }

    val pulseAlpha = if (kind == StatusDotKind.RUNNING) {
        val transition = rememberInfiniteTransition(label = "running_dot")
        val anim by transition.animateFloat(
            initialValue = 1.0f,
            targetValue = 0.42f,
            animationSpec = infiniteRepeatable(
                animation = tween(durationMillis = 1100),
                repeatMode = RepeatMode.Reverse,
            ),
            label = "running_dot_alpha",
        )
        anim
    } else {
        1.0f
    }

    Box(
        modifier = modifier
            .size(if (ringColor != null) size + 3.dp else size)
            .then(
                if (ringColor != null) {
                    Modifier
                        .clip(CircleShape)
                        .background(ringColor)
                        .padding(1.5.dp)
                } else {
                    Modifier
                },
            )
            .alpha(pulseAlpha)
            .clip(CircleShape)
            .background(dotColor),
    )
}

/**
 * Monochrome 1dp-bordered card used for all approvals, offline banners, 401 modals,
 * and pairing confirmation surfaces. Never uses large amber or red fills.
 */
@Composable
fun SecuritySurfaceCard(
    modifier: Modifier = Modifier,
    contentPadding: PaddingValues = PaddingValues(14.dp),
    content: @Composable ColumnScope.() -> Unit,
) {
    val elloColors = ElloTheme.colors
    Surface(
        modifier = modifier.fillMaxWidth(),
        shape = RoundedCornerShape(12.dp),
        color = elloColors.secBg,
        border = BorderStroke(1.dp, elloColors.secBorder),
    ) {
        Column(
            modifier = Modifier.padding(contentPadding),
            content = content,
        )
    }
}

/** Standard neutral dashboard card (`surfaceContainerLow` + `1dp` `outlineVariant`). */
@Composable
fun ElloCard(
    modifier: Modifier = Modifier,
    contentPadding: PaddingValues = PaddingValues(14.dp),
    content: @Composable ColumnScope.() -> Unit,
) {
    Surface(
        modifier = modifier.fillMaxWidth(),
        shape = RoundedCornerShape(12.dp),
        color = MaterialTheme.colorScheme.surfaceContainerLow,
        border = BorderStroke(1.dp, MaterialTheme.colorScheme.outlineVariant),
    ) {
        Column(
            modifier = Modifier.padding(contentPadding),
            content = content,
        )
    }
}

/**
 * Compact `<= 18dp` pending-decision micro-pill (`待拍板 N`).
 * The only surface permitted to use a subtle amber tint per DESIGN.md redlines.
 */
@Composable
fun PendingDecisionMicroPill(
    count: Int,
    modifier: Modifier = Modifier,
) {
    val elloColors = ElloTheme.colors
    Box(
        modifier = modifier
            .height(18.dp)
            .clip(RoundedCornerShape(5.dp))
            .background(elloColors.pendingPillBg)
            .padding(horizontal = 6.dp),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            text = "待拍板 $count",
            style = MaterialTheme.typography.labelSmall.copy(
                fontSize = 10.5.sp,
                fontWeight = FontWeight.SemiBold,
                color = elloColors.pendingPillText,
            ),
            maxLines = 1,
        )
    }
}

/** Compact monochrome pill tag (e.g. `当前`, `401`, `Tailscale`, capability badges). */
@Composable
fun ElloTagPill(
    text: String,
    modifier: Modifier = Modifier,
    monospace: Boolean = false,
) {
    val elloColors = ElloTheme.colors
    Box(
        modifier = modifier
            .clip(RoundedCornerShape(5.dp))
            .background(elloColors.secondarySurface)
            .border(1.dp, MaterialTheme.colorScheme.outlineVariant, RoundedCornerShape(5.dp))
            .padding(horizontal = 7.dp, vertical = 2.dp),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            text = text,
            style = MaterialTheme.typography.labelSmall.copy(
                fontFamily = if (monospace) FontFamily.Monospace else FontFamily.Default,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
            ),
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

/**
 * Single-line monochrome offline banner (`7dp` red dot + status + Retry button).
 * Strictly obeys the no-large-amber/red-background redline.
 */
@Composable
fun OfflineStatusBanner(
    onRetry: () -> Unit,
    modifier: Modifier = Modifier,
    message: String = "已离线，正在重连",
) {
    SecuritySurfaceCard(
        modifier = modifier.padding(horizontal = 14.dp, vertical = 8.dp),
        contentPadding = PaddingValues(horizontal = 12.dp, vertical = 9.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                modifier = Modifier.weight(1f),
            ) {
                StatusDot(kind = StatusDotKind.ERROR)
                Spacer(Modifier.width(9.dp))
                Text(
                    text = message,
                    style = MaterialTheme.typography.bodyMedium,
                    color = MaterialTheme.colorScheme.onBackground,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            Spacer(Modifier.width(8.dp))
            OutlinedButton(
                onClick = onRetry,
                shape = RoundedCornerShape(7.dp),
                border = BorderStroke(1.dp, MaterialTheme.colorScheme.outlineVariant),
                contentPadding = PaddingValues(horizontal = 12.dp, vertical = 4.dp),
                modifier = Modifier.height(30.dp),
            ) {
                Text(
                    text = "重试",
                    style = MaterialTheme.typography.labelMedium,
                    color = MaterialTheme.colorScheme.onBackground,
                )
            }
        }
    }
}

/** Primary high-contrast monochrome action button (`#17171A` Light / `#EDEDEF` Dark). */
@Composable
fun ElloPrimaryButton(
    text: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
) {
    Button(
        onClick = onClick,
        enabled = enabled,
        modifier = modifier.height(42.dp),
        shape = RoundedCornerShape(8.dp),
        colors = ButtonDefaults.buttonColors(
            containerColor = MaterialTheme.colorScheme.primary,
            contentColor = MaterialTheme.colorScheme.onPrimary,
        ),
        contentPadding = PaddingValues(horizontal = 16.dp, vertical = 8.dp),
    ) {
        Text(
            text = text,
            style = MaterialTheme.typography.titleSmall,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

/** Secondary subtle monochrome action button. */
@Composable
fun ElloSecondaryButton(
    text: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
    destructiveText: Boolean = false,
) {
    val elloColors = ElloTheme.colors
    Button(
        onClick = onClick,
        enabled = enabled,
        modifier = modifier.height(42.dp),
        shape = RoundedCornerShape(8.dp),
        colors = ButtonDefaults.buttonColors(
            containerColor = elloColors.secondarySurface,
            contentColor = if (destructiveText) elloColors.dotError else MaterialTheme.colorScheme.onBackground,
        ),
        border = BorderStroke(1.dp, MaterialTheme.colorScheme.outlineVariant),
        contentPadding = PaddingValues(horizontal = 14.dp, vertical = 8.dp),
    ) {
        Text(
            text = text,
            style = MaterialTheme.typography.titleSmall,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}
