package ai.ello.android.core.designsystem

import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxHeight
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
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp

/** Semantic status for the `7dp` Ello status dot. */
enum class StatusDotKind {
    RUNNING,
    SUCCESS,
    WARNING,
    ERROR,
    IDLE,
}

/**
 * Standard `7dp` borderless status indicator dot.
 *
 * Uses a restrained `2200ms` breathing alpha cycle (`1.0f <-> 0.42f`) exclusively when
 * [kind] is [StatusDotKind.RUNNING] and system [reducedMotion] is false.
 */
@Composable
fun StatusDot(
    kind: StatusDotKind,
    modifier: Modifier = Modifier,
    size: Dp = 7.dp,
    ringColor: Color? = null,
    reducedMotion: Boolean = rememberReducedMotionEnabled(),
) {
    val elloColors = ElloTheme.colors
    val dotColor = when (kind) {
        StatusDotKind.RUNNING -> elloColors.dotRunning
        StatusDotKind.SUCCESS -> elloColors.dotSuccess
        StatusDotKind.WARNING -> elloColors.dotWarning
        StatusDotKind.ERROR -> elloColors.dotError
        StatusDotKind.IDLE -> elloColors.dotIdle
    }

    val pulseAlpha = if (kind == StatusDotKind.RUNNING && !reducedMotion) {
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
 * Borderless single-line offline cache banner (`16.dp` `surfaceGroup` container + `7dp` status dot
 * + cache timestamp copy + borderless `重试` text action with `44.dp` minimum touch target).
 */
@Composable
fun OfflineStatusBanner(
    onRetry: () -> Unit,
    modifier: Modifier = Modifier,
    message: String = "已离线 · 显示本地缓存",
) {
    val elloColors = ElloTheme.colors
    Surface(
        modifier = modifier
            .fillMaxWidth()
            .padding(horizontal = 16.dp, vertical = 6.dp),
        shape = RoundedCornerShape(ElloRadii.ListGroup),
        color = elloColors.surfaceGroup,
        tonalElevation = 0.dp,
        shadowElevation = 0.dp,
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .defaultMinSize(minHeight = 46.dp)
                .padding(start = 14.dp, end = 6.dp, top = 4.dp, bottom = 4.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                modifier = Modifier.weight(1f),
            ) {
                StatusDot(kind = StatusDotKind.IDLE)
                Spacer(Modifier.width(10.dp))
                Text(
                    text = message,
                    style = MaterialTheme.typography.bodyMedium,
                    color = MaterialTheme.colorScheme.onSurface,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            ElloTextActionButton(
                text = "重试",
                onClick = onRetry,
                color = elloColors.link,
            )
        }
    }
}

/**
 * Single-screen primary high-contrast action button (`48.dp` height, `14.dp` radius,
 * physical `scale(0.97f)` press feedback).
 */
@Composable
fun ElloPrimaryButton(
    text: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
) {
    val interactionSource = remember { MutableInteractionSource() }
    val isPressed by interactionSource.collectIsPressedAsState()
    val reducedMotion = rememberReducedMotionEnabled()

    val scale by animateFloatAsState(
        targetValue = if (isPressed && enabled && !reducedMotion) 0.97f else 1f,
        animationSpec = tween(
            durationMillis = ElloMotion.PressDurationMillis,
            easing = ElloMotion.PressEasing,
        ),
        label = "primary_btn_scale",
    )

    Button(
        onClick = onClick,
        enabled = enabled,
        interactionSource = interactionSource,
        modifier = modifier
            .height(48.dp)
            .graphicsLayer {
                scaleX = scale
                scaleY = scale
                alpha = if (enabled) 1f else 0.38f
            },
        shape = RoundedCornerShape(ElloRadii.ActionButton),
        colors = ButtonDefaults.buttonColors(
            containerColor = MaterialTheme.colorScheme.primary,
            contentColor = MaterialTheme.colorScheme.onPrimary,
            disabledContainerColor = MaterialTheme.colorScheme.primary,
            disabledContentColor = MaterialTheme.colorScheme.onPrimary,
        ),
        elevation = ButtonDefaults.buttonElevation(0.dp, 0.dp, 0.dp, 0.dp, 0.dp),
        contentPadding = PaddingValues(horizontal = 18.dp, vertical = 10.dp),
    ) {
        Text(
            text = text,
            style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

/**
 * Borderless secondary action button (`48.dp` height, `14.dp` radius, `translucentFill` container,
 * zero border stroke, optional [destructiveText] red tint).
 */
@Composable
fun ElloSecondaryButton(
    text: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
    destructiveText: Boolean = false,
) {
    val elloColors = ElloTheme.colors
    val interactionSource = remember { MutableInteractionSource() }
    val isPressed by interactionSource.collectIsPressedAsState()
    val reducedMotion = rememberReducedMotionEnabled()

    val scale by animateFloatAsState(
        targetValue = if (isPressed && enabled && !reducedMotion) 0.97f else 1f,
        animationSpec = tween(
            durationMillis = ElloMotion.PressDurationMillis,
            easing = ElloMotion.PressEasing,
        ),
        label = "secondary_btn_scale",
    )
    val contentColor = if (destructiveText) elloColors.dotError else MaterialTheme.colorScheme.onSurface

    Button(
        onClick = onClick,
        enabled = enabled,
        interactionSource = interactionSource,
        modifier = modifier
            .height(48.dp)
            .graphicsLayer {
                scaleX = scale
                scaleY = scale
                alpha = if (enabled) 1f else 0.38f
            },
        shape = RoundedCornerShape(ElloRadii.ActionButton),
        colors = ButtonDefaults.buttonColors(
            containerColor = elloColors.translucentFill,
            contentColor = contentColor,
            disabledContainerColor = elloColors.translucentFill,
            disabledContentColor = contentColor,
        ),
        elevation = ButtonDefaults.buttonElevation(0.dp, 0.dp, 0.dp, 0.dp, 0.dp),
        contentPadding = PaddingValues(horizontal = 16.dp, vertical = 10.dp),
    ) {
        Text(
            text = text,
            style = MaterialTheme.typography.titleSmall,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

/**
 * Slender `5.dp` rounded progress track bar used in `12-hosts-usage-settings` multi-engine usage rows.
 */
@Composable
fun ProgressTrackBar(
    fraction: Float,
    modifier: Modifier = Modifier,
    fillColor: Color = MaterialTheme.colorScheme.primary,
) {
    val elloColors = ElloTheme.colors
    Box(
        modifier = modifier
            .fillMaxWidth()
            .height(5.dp)
            .clip(RoundedCornerShape(3.dp))
            .background(elloColors.translucentFill),
    ) {
        Box(
            modifier = Modifier
                .fillMaxHeight()
                .fillMaxWidth(fraction = fraction.coerceIn(0f, 1f))
                .clip(RoundedCornerShape(3.dp))
                .background(fillColor),
        )
    }
}

/**
 * Borderless text-only action button enforcing a `44.dp × 44.dp` minimum touch target.
 */
@Composable
fun ElloTextActionButton(
    text: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
    color: Color = ElloTheme.colors.link,
) {
    Box(
        modifier = modifier
            .defaultMinSize(minWidth = 44.dp, minHeight = 44.dp)
            .clip(RoundedCornerShape(10.dp))
            .clickable(enabled = enabled, onClick = onClick)
            .padding(horizontal = 10.dp, vertical = 8.dp)
            .alpha(if (enabled) 1f else 0.38f),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            text = text,
            style = MaterialTheme.typography.labelLarge,
            color = color,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}
