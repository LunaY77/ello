package ai.ello.android.core.designsystem

import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Typography
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.sp

/**
 * Extended monochrome design tokens aligned 1:1 with `DESIGN.md` and
 * `rfc-3b-android-design-spec.md`.
 *
 * 95% achromatic grayscale palette; chromatic accents are restricted strictly to
 * `7dp` status dots, links/recommended stars, and `<= 18dp` pending-decision micro-pills.
 */
@Immutable
data class ElloExtendedColors(
    val secondarySurface: Color,
    val mutedSurface: Color,
    val accentSurface: Color,
    val link: Color,
    val dotRunning: Color,
    val dotSuccess: Color,
    val dotWarning: Color,
    val dotError: Color,
    val dotIdle: Color,
    val secBg: Color,
    val secBorder: Color,
    val secCodeBg: Color,
    val secOptionBg: Color,
    val pendingPillBg: Color,
    val pendingPillText: Color,
)

private val LightExtendedColors = ElloExtendedColors(
    secondarySurface = Color(0xFFF0F0F2),
    mutedSurface = Color(0xFFF2F2F4),
    accentSurface = Color(0xFFE9E9EC),
    link = Color(0xFF1F55A6),
    dotRunning = Color(0xFF2563EB),
    dotSuccess = Color(0xFF16A34A),
    dotWarning = Color(0xFFD97706),
    dotError = Color(0xFFDC2626),
    dotIdle = Color(0xFFA1A1AA),
    secBg = Color(0xFFFFFFFF),
    secBorder = Color(0xFFE2E2E6),
    secCodeBg = Color(0xFFF5F5F7),
    secOptionBg = Color(0xFFF4F4F6),
    pendingPillBg = Color(0xFFFEF3C7),
    pendingPillText = Color(0xFFB45309),
)

private val DarkExtendedColors = ElloExtendedColors(
    secondarySurface = Color(0xFF1E1E22),
    mutedSurface = Color(0xFF1B1B1F),
    accentSurface = Color(0xFF26262B),
    link = Color(0xFF82B6F6),
    dotRunning = Color(0xFF60A5FA),
    dotSuccess = Color(0xFF4ADE80),
    dotWarning = Color(0xFFFBBF24),
    dotError = Color(0xFFF87171),
    dotIdle = Color(0xFF52525B),
    secBg = Color(0xFF16161A),
    secBorder = Color(0xFF2C2C33),
    secCodeBg = Color(0xFF0F0F12),
    secOptionBg = Color(0xFF1E1E23),
    pendingPillBg = Color(0xFF2B2110),
    pendingPillText = Color(0xFFFBBF24),
)

private val ElloLightColorScheme = lightColorScheme(
    primary = Color(0xFF17171A),
    onPrimary = Color(0xFFFAFAFA),
    secondary = Color(0xFFF0F0F2),
    onSecondary = Color(0xFF0F1012),
    background = Color(0xFFFFFFFF),
    onBackground = Color(0xFF0F1012),
    surface = Color(0xFFFFFFFF),
    onSurface = Color(0xFF0F1012),
    surfaceVariant = Color(0xFFF2F2F4),
    onSurfaceVariant = Color(0xFF56585F),
    surfaceContainer = Color(0xFFF5F5F6),
    surfaceContainerLow = Color(0xFFFAFAFA),
    surfaceContainerHigh = Color(0xFFFFFFFF),
    outline = Color(0xFFD4D4D8),
    outlineVariant = Color(0xFFE4E4E7),
    error = Color(0xFFDC2626),
    onError = Color(0xFFFFFFFF),
)

private val ElloDarkColorScheme = darkColorScheme(
    primary = Color(0xFFEDEDEF),
    onPrimary = Color(0xFF141416),
    secondary = Color(0xFF1E1E22),
    onSecondary = Color(0xFFEDEDEF),
    background = Color(0xFF0A0A0B),
    onBackground = Color(0xFFEDEDEF),
    surface = Color(0xFF0A0A0B),
    onSurface = Color(0xFFEDEDEF),
    surfaceVariant = Color(0xFF1B1B1F),
    onSurfaceVariant = Color(0xFF9C9EA6),
    surfaceContainer = Color(0xFF141416),
    surfaceContainerLow = Color(0xFF17171A),
    surfaceContainerHigh = Color(0xFF1C1C20),
    outline = Color(0xFF3F3F46),
    outlineVariant = Color(0xFF27272C),
    error = Color(0xFFF87171),
    onError = Color(0xFF141416),
)

private val ElloTypography = Typography(
    titleLarge = TextStyle(
        fontFamily = FontFamily.Default,
        fontWeight = FontWeight.SemiBold,
        fontSize = 17.sp,
        lineHeight = 24.sp,
        fontFeatureSettings = "tnum",
    ),
    titleMedium = TextStyle(
        fontFamily = FontFamily.Default,
        fontWeight = FontWeight.SemiBold,
        fontSize = 16.sp,
        lineHeight = 22.sp,
        fontFeatureSettings = "tnum",
    ),
    titleSmall = TextStyle(
        fontFamily = FontFamily.Default,
        fontWeight = FontWeight.SemiBold,
        fontSize = 13.5.sp,
        lineHeight = 20.sp,
        fontFeatureSettings = "tnum",
    ),
    bodyLarge = TextStyle(
        fontFamily = FontFamily.Default,
        fontWeight = FontWeight.Normal,
        fontSize = 14.sp,
        lineHeight = 22.sp,
        fontFeatureSettings = "tnum",
    ),
    bodyMedium = TextStyle(
        fontFamily = FontFamily.Default,
        fontWeight = FontWeight.Normal,
        fontSize = 13.5.sp,
        lineHeight = 20.sp,
        fontFeatureSettings = "tnum",
    ),
    bodySmall = TextStyle(
        fontFamily = FontFamily.Default,
        fontWeight = FontWeight.Normal,
        fontSize = 12.sp,
        lineHeight = 18.sp,
        fontFeatureSettings = "tnum",
    ),
    labelMedium = TextStyle(
        fontFamily = FontFamily.Default,
        fontWeight = FontWeight.Medium,
        fontSize = 12.sp,
        lineHeight = 18.sp,
        fontFeatureSettings = "tnum",
    ),
    labelSmall = TextStyle(
        fontFamily = FontFamily.Default,
        fontWeight = FontWeight.Medium,
        fontSize = 11.sp,
        lineHeight = 14.sp,
        fontFeatureSettings = "tnum",
    ),
)

val LocalElloColors = staticCompositionLocalOf { DarkExtendedColors }

object ElloTheme {
    val colors: ElloExtendedColors
        @Composable
        get() = LocalElloColors.current
}

/** Root Material 3 monochrome theme supporting Light, Dark, and System modes equally. */
@Composable
fun ElloAppTheme(
    darkTheme: Boolean = isSystemInDarkTheme(),
    content: @Composable () -> Unit,
) {
    val colorScheme = if (darkTheme) ElloDarkColorScheme else ElloLightColorScheme
    val extendedColors = if (darkTheme) DarkExtendedColors else LightExtendedColors

    CompositionLocalProvider(LocalElloColors provides extendedColors) {
        MaterialTheme(
            colorScheme = colorScheme,
            typography = ElloTypography,
            content = content,
        )
    }
}
