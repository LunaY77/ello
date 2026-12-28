package ai.ello.android.core.designsystem

import android.annotation.SuppressLint
import android.graphics.BitmapFactory
import android.util.Base64
import androidx.annotation.DrawableRes
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ColorFilter
import androidx.compose.ui.graphics.ColorMatrix
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import java.util.Locale
import kotlin.math.abs

/**
 * Exact hairline left-indent constants aligned with leading text x-coordinates (design spec §3.4).
 */
object HairlineIndents {
    val Avatar38 = 66.dp // 16 + 38 + 12
    val ArtifactIcon34 = 62.dp // 16 + 34 + 12
    val Icon22 = 50.dp // 16 + 22 + 12
    val StatusDot7 = 35.dp // 16 + 7 + 12
    val KeyValue = 16.dp
}

/**
 * Group-external section title (`13.sp` `labelLarge` `onSurfaceVariant`, `20.dp` top / `8.dp` bottom).
 */
@Composable
fun SectionHeader(
    title: String,
    modifier: Modifier = Modifier,
    isFirst: Boolean = false,
    trailingText: String? = null,
    onClick: (() -> Unit)? = null,
) {
    Row(
        modifier = modifier
            .fillMaxWidth()
            .then(if (onClick != null) Modifier.clickable(onClick = onClick) else Modifier)
            .padding(
                start = 18.dp,
                end = 18.dp,
                top = if (isFirst) 6.dp else 20.dp,
                bottom = 8.dp,
            ),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        Text(
            text = title,
            style = MaterialTheme.typography.labelLarge,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
        if (!trailingText.isNullOrBlank()) {
            Spacer(Modifier.width(8.dp))
            Text(
                text = trailingText,
                style = MaterialTheme.typography.bodySmall,
                color = ElloTheme.colors.textMuted,
                maxLines = 1,
            )
        }
    }
}

/**
 * Borderless `16.dp` paper-and-ink grouped container (`surfaceGroup`, zero border, zero shadow).
 */
@Composable
fun BorderlessListGroup(
    modifier: Modifier = Modifier,
    containerColor: Color = ElloTheme.colors.surfaceGroup,
    contentPadding: PaddingValues = PaddingValues(0.dp),
    content: @Composable ColumnScope.() -> Unit,
) {
    Surface(
        modifier = modifier.fillMaxWidth(),
        shape = RoundedCornerShape(ElloRadii.ListGroup),
        color = containerColor,
        tonalElevation = 0.dp,
        shadowElevation = 0.dp,
    ) {
        Column(
            modifier = Modifier.padding(contentPadding),
            content = content,
        )
    }
}

/**
 * `0.5.dp` algorithmic translucent hairline divider indented to align with text leading edge.
 */
@Composable
fun IndentedHairlineDivider(
    modifier: Modifier = Modifier,
    startIndent: Dp = HairlineIndents.KeyValue,
    endIndent: Dp = 0.dp,
) {
    Box(
        modifier = modifier
            .fillMaxWidth()
            .padding(start = startIndent, end = endIndent)
            .height(0.5.dp)
            .background(ElloTheme.colors.hairline),
    )
}

/**
 * The ONLY saturated solid badge in the entire app (`#F97316` warm amber circle + `#0A0A0B` bold
 * `tnum` numerals). Automatically omits rendering when [count] <= 0.
 */
@Composable
fun NeedsYouNumericBadge(
    count: Int,
    modifier: Modifier = Modifier,
    large: Boolean = false,
) {
    if (count <= 0) return
    val elloColors = ElloTheme.colors
    val height = if (large) 28.dp else 22.dp
    val fontSize = if (large) 13.5.sp else 12.sp
    val label = if (count > 99) "99+" else count.toString()

    Box(
        modifier = modifier
            .defaultMinSize(minWidth = height, minHeight = height)
            .height(height)
            .clip(CircleShape)
            .background(elloColors.amberBadgeBg)
            .padding(horizontal = if (label.length > 1) 7.dp else 0.dp),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            text = label,
            style = MaterialTheme.typography.labelMedium.copy(
                fontSize = fontSize,
                fontWeight = FontWeight.Bold,
                color = elloColors.amberBadgeFg,
            ),
            maxLines = 1,
        )
    }
}

/**
 * Maps `preset:*` avatar references (and common Bot role names) to bundled `drawable-nodpi`
 * raster resource names, while strictly scrubbing unsafe URIs (such as `data:image/svg+xml`).
 */
object BotAvatarResolver {
    private val safeRasterDataUrlRegex =
        Regex("^data:image/(png|jpeg|jpg|webp|gif);base64,([A-Za-z0-9+/=\\s]+)$", RegexOption.IGNORE_CASE)

    private val presetDrawableByKey: Map<String, String> = mapOf(
        "01" to "avatar_01_lead",
        "1" to "avatar_01_lead",
        "lead" to "avatar_01_lead",
        "owl" to "avatar_01_lead",
        "02" to "avatar_02_researcher",
        "2" to "avatar_02_researcher",
        "researcher" to "avatar_02_researcher",
        "fox" to "avatar_02_researcher",
        "03" to "avatar_03_designer",
        "3" to "avatar_03_designer",
        "designer" to "avatar_03_designer",
        "cat" to "avatar_03_designer",
        "04" to "avatar_04_acceptance",
        "4" to "avatar_04_acceptance",
        "acceptance" to "avatar_04_acceptance",
        "qa" to "avatar_04_acceptance",
        "shiba" to "avatar_04_acceptance",
        "05" to "avatar_05_ops",
        "5" to "avatar_05_ops",
        "ops" to "avatar_05_ops",
        "turtle" to "avatar_05_ops",
        "06" to "avatar_06_backend",
        "6" to "avatar_06_backend",
        "backend" to "avatar_06_backend",
        "developer" to "avatar_06_backend",
        "robot" to "avatar_06_backend",
        "07" to "avatar_07_frontend",
        "7" to "avatar_07_frontend",
        "frontend" to "avatar_07_frontend",
        "panda" to "avatar_07_frontend",
        "08" to "avatar_08_reviewer",
        "8" to "avatar_08_reviewer",
        "reviewer" to "avatar_08_reviewer",
        "backend-reviewer" to "avatar_08_reviewer",
        "frontend-reviewer" to "avatar_08_reviewer",
        "09" to "avatar_09_security",
        "9" to "avatar_09_security",
        "security" to "avatar_09_security",
        "10" to "avatar_10_studio",
        "studio" to "avatar_10_studio",
        "astronaut" to "avatar_10_studio",
    )

    fun resolvePresetDrawableName(avatarRef: String?, botName: String): String? {
        val cleanRef = avatarRef?.trim().orEmpty()
        if (cleanRef.startsWith("preset:", ignoreCase = true)) {
            val key = cleanRef.substringAfter(':').trim().lowercase(Locale.ROOT)
            presetDrawableByKey[key]?.let { return it }
            // Deterministic bucket fallback for custom preset:<name> keys
            if (key.isNotEmpty() && key.all { it.isLetterOrDigit() || it == '-' || it == '_' }) {
                val allDrawables = presetDrawableByKey.values.distinct()
                return allDrawables[abs(key.hashCode()) % allDrawables.size]
            }
        }
        val cleanName = botName.removePrefix("@").trim().lowercase(Locale.ROOT)
        val baseRole = cleanName.substringBefore('-')
        return presetDrawableByKey[cleanName] ?: presetDrawableByKey[baseRole]
    }

    fun decodeSafeRasterDataUrl(avatarRef: String?): ByteArray? {
        val clean = avatarRef?.trim().orEmpty()
        if (!clean.startsWith("data:image/", ignoreCase = true)) return null
        val match = safeRasterDataUrlRegex.matchEntire(clean) ?: return null
        return runCatching {
            Base64.decode(match.groupValues[2], Base64.DEFAULT)
        }.getOrNull()?.takeIf { it.isNotEmpty() && it.size <= 4 * 1024 * 1024 }
    }

    fun computeMonogram(name: String): String {
        val pure = name.removePrefix("@").trim()
        if (pure.isEmpty()) return "B"
        val firstCodePoint = pure.codePointAt(0)
        val isCjk = Character.UnicodeScript.of(firstCodePoint) == Character.UnicodeScript.HAN
        return if (isCjk) {
            String(Character.toChars(firstCodePoint))
        } else {
            val parts = pure.split(Regex("[\\s_-]+")).filter { it.isNotEmpty() }
            if (parts.size >= 2) {
                "${parts[0].first()}${parts[1].first()}".uppercase(Locale.ROOT)
            } else {
                pure.take(2).uppercase(Locale.ROOT)
            }
        }
    }
}

/**
 * 100% circular borderless Bot avatar (`22/34/36/38/48.dp`).
 *
 * - Automatically resolves `preset:*` drawables from `drawable-nodpi`, safe raster `data:image`
 *   data URLs (`png`, `jpeg`, `webp`, `gif`), or deterministic circular monograms;
 * - Applies `0.92f` luminance/saturation calming matrix in Dark theme;
 * - Applies `0.62f` opacity when [paused] is true;
 * - Overlays optional [statusDot] at bottom-right with [statusRingColor] cutout.
 */
@SuppressLint("DiscouragedApi")
@Composable
fun BorderlessAvatar(
    name: String,
    modifier: Modifier = Modifier,
    size: Dp = 38.dp,
    avatarRef: String? = null,
    @DrawableRes avatarResId: Int? = null,
    paused: Boolean = false,
    statusDot: StatusDotKind? = null,
    statusRingColor: Color = ElloTheme.colors.surfaceGroup,
) {
    val context = LocalContext.current
    val elloColors = ElloTheme.colors
    val pureName = remember(name) { name.removePrefix("@").trim() }

    val resolvedResId = remember(avatarResId, avatarRef, pureName, context) {
        if (avatarResId != null && avatarResId != 0) {
            avatarResId
        } else {
            val drawableName = BotAvatarResolver.resolvePresetDrawableName(avatarRef, pureName)
            if (drawableName != null) {
                context.resources.getIdentifier(drawableName, "drawable", context.packageName)
                    .takeIf { it != 0 }
            } else {
                null
            }
        }
    }

    val decodedBitmap = remember(avatarRef) {
        val bytes = BotAvatarResolver.decodeSafeRasterDataUrl(avatarRef) ?: return@remember null
        runCatching {
            val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
            BitmapFactory.decodeByteArray(bytes, 0, bytes.size, bounds)
            var sample = 1
            val maxSide = maxOf(bounds.outWidth, bounds.outHeight)
            if (maxSide > 192) {
                val half = maxSide / 2
                while (half / sample >= 192) sample *= 2
            }
            val opts = BitmapFactory.Options().apply { inSampleSize = sample }
            BitmapFactory.decodeByteArray(bytes, 0, bytes.size, opts)?.asImageBitmap()
        }.getOrNull()
    }

    val darkImageFilter = remember(elloColors.isDark) {
        if (!elloColors.isDark) {
            null
        } else {
            val satMatrix = ColorMatrix().apply { setToSaturation(0.92f) }
            val scaleMatrix = ColorMatrix(
                floatArrayOf(
                    0.92f, 0f, 0f, 0f, 0f,
                    0f, 0.92f, 0f, 0f, 0f,
                    0f, 0f, 0.92f, 0f, 0f,
                    0f, 0f, 0f, 1f, 0f,
                ),
            )
            satMatrix.timesAssign(scaleMatrix)
            ColorFilter.colorMatrix(satMatrix)
        }
    }

    val avatarAlpha = if (paused) 0.62f else 1f

    Box(modifier = modifier.size(size)) {
        when {
            decodedBitmap != null -> {
                Image(
                    bitmap = decodedBitmap,
                    contentDescription = pureName,
                    contentScale = ContentScale.Crop,
                    colorFilter = darkImageFilter,
                    modifier = Modifier
                        .size(size)
                        .alpha(avatarAlpha)
                        .clip(CircleShape),
                )
            }

            resolvedResId != null -> {
                Image(
                    painter = painterResource(id = resolvedResId),
                    contentDescription = pureName,
                    contentScale = ContentScale.Crop,
                    colorFilter = darkImageFilter,
                    modifier = Modifier
                        .size(size)
                        .alpha(avatarAlpha)
                        .clip(CircleShape),
                )
            }

            else -> {
                val monogram = remember(pureName) { BotAvatarResolver.computeMonogram(pureName) }
                val fontSize = when {
                    size >= 46.dp -> 17.sp
                    size >= 34.dp -> 13.5.sp
                    else -> 12.sp
                }
                Box(
                    modifier = Modifier
                        .size(size)
                        .alpha(avatarAlpha)
                        .clip(CircleShape)
                        .background(elloColors.translucentFill),
                    contentAlignment = Alignment.Center,
                ) {
                    Text(
                        text = monogram,
                        style = MaterialTheme.typography.labelLarge.copy(
                            fontSize = fontSize,
                            fontWeight = FontWeight.SemiBold,
                            color = MaterialTheme.colorScheme.onSurface,
                        ),
                        maxLines = 1,
                    )
                }
            }
        }

        if (statusDot != null) {
            StatusDot(
                kind = statusDot,
                size = 7.dp,
                ringColor = statusRingColor,
                modifier = Modifier.align(Alignment.BottomEnd),
            )
        }
    }
}
