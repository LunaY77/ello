package ai.ello.android.core.designsystem

import ai.ello.android.core.model.ThemeMode
import android.provider.Settings
import androidx.compose.animation.core.CubicBezierEasing
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Typography
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.remember
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.em
import androidx.compose.ui.unit.sp

/**
 * Concentric corner radius scale following R_inner = max(12.dp, R_outer - Padding_eff).
 */
object ElloRadii {
    val ModalAndDeckCard = 24.dp
    val ListGroup = 16.dp
    val InsetWell = 15.dp
    val ActionButton = 14.dp
    val FloatingComposer = 28.dp
    val CapsuleDock = 29.dp
    val CapsuleDockItem = 24.dp
    val VoiceOverlayBar = 26.dp
}

/**
 * Physical motion curves and durations with automatic system reduced-motion fallback.
 */
object ElloMotion {
    val PressEasing = CubicBezierEasing(0.23f, 1f, 0.32f, 1f)
    val SheetEasing = CubicBezierEasing(0.32f, 0.72f, 0f, 1f)
    const val PressDurationMillis = 140
    const val SheetEnterMillis = 260
    const val SheetExitMillis = 200
    const val ModalEnterMillis = 200
    const val DeckAdvanceOutMillis = 180
    const val DeckAdvanceInMillis = 220
    const val ReducedMotionFadeMillis = 150
}

/**
 * Returns `true` when the user enabled system reduced motion (`ANIMATOR_DURATION_SCALE == 0f`).
 */
@Composable
fun rememberReducedMotionEnabled(): Boolean {
    val context = LocalContext.current
    return remember(context) {
        runCatching {
            Settings.Global.getFloat(
                context.contentResolver,
                Settings.Global.ANIMATOR_DURATION_SCALE,
                1f,
            ) == 0f
        }.getOrDefault(false)
    }
}

/**
 * Borderless paper-and-ink semantic color tokens (95% achromatic paper & ink + single warm amber
 * `Needs you` numeric badge).
 */
@Immutable
data class ElloExtendedColors(
    val isDark: Boolean,
    val groupedPage: Color,
    val surfaceGroup: Color,
    val surfaceFloating: Color,
    val insetSurface: Color,
    val wellSurface: Color,
    val codeWellBg: Color,
    val chatCanvas: Color,
    val chatUserBg: Color,
    val chatText: Color,
    val textMuted: Color,
    val dockSurface: Color,
    val dockActiveFill: Color,
    val composerBg: Color,
    val translucentFill: Color,
    val hairline: Color,
    val voiceFabBg: Color,
    val voiceFabFg: Color,
    val link: Color,
    val dotRunning: Color,
    val amberBadgeBg: Color,
    val amberBadgeFg: Color,
    val dotWarning: Color,
    val dotSuccess: Color,
    val dotError: Color,
    val dotIdle: Color,
    val diffAddBg: Color,
    val diffAddFg: Color,
    val diffDelBg: Color,
    val diffDelFg: Color,
)

val LightExtendedColors = ElloExtendedColors(
    isDark = false,
    groupedPage = Color(0xFFF5F5F5),
    surfaceGroup = Color(0xFFFFFFFF),
    surfaceFloating = Color(0xFFFFFFFF),
    insetSurface = Color(0xFFF3F3F5),
    wellSurface = Color(0xFFF3F3F5),
    codeWellBg = Color(0xFFF3F3F5),
    chatCanvas = Color(0xFFFFFFFF),
    chatUserBg = Color(0xFFF3F3F5),
    chatText = Color(0xFF1E1E1E),
    textMuted = Color(0xFF71717A),
    dockSurface = Color(0xE0FFFFFF), // #FFFFFF @ 88%
    dockActiveFill = Color(0x120F1012), // #0F1012 @ 7%
    composerBg = Color(0xFFFFFFFF),
    translucentFill = Color(0x1F787880), // #787880 @ 12%
    hairline = Color(0x140F1012), // #0F1012 @ 8%
    voiceFabBg = Color(0xFF17171A),
    voiceFabFg = Color(0xFFFAFAFA),
    link = Color(0xFF225BE3),
    dotRunning = Color(0xFF2563EB),
    amberBadgeBg = Color(0xFFF97316),
    amberBadgeFg = Color(0xFF0A0A0B),
    dotWarning = Color(0xFFEA580C),
    dotSuccess = Color(0xFF16A34A),
    dotError = Color(0xFFDC2626),
    dotIdle = Color(0xFFA1A1AA),
    diffAddBg = Color(0x1A16A34A), // #16A34A @ 10%
    diffAddFg = Color(0xFF15803D),
    diffDelBg = Color(0x17DC2626), // #DC2626 @ 9%
    diffDelFg = Color(0xFFB91C1C),
)

val DarkExtendedColors = ElloExtendedColors(
    isDark = true,
    groupedPage = Color(0xFF0A0A0B),
    surfaceGroup = Color(0xFF18181B),
    surfaceFloating = Color(0xFF222226),
    insetSurface = Color(0xFF242429),
    wellSurface = Color(0xFF2B2B30),
    codeWellBg = Color(0xFF161619),
    chatCanvas = Color(0xFF141416),
    chatUserBg = Color(0xFF242429),
    chatText = Color(0xFFE3E3E3),
    textMuted = Color(0xFF8B8B94),
    dockSurface = Color(0xE0222226), // #222226 @ 88%
    dockActiveFill = Color(0x1AFFFFFF), // #FFFFFF @ 10%
    composerBg = Color(0xFF1F1F22),
    translucentFill = Color(0x33787880), // #787880 @ 20%
    hairline = Color(0x0FFFFFFF), // #FFFFFF @ 6%
    voiceFabBg = Color(0xFF3276F2),
    voiceFabFg = Color(0xFFFFFFFF),
    link = Color(0xFF60A5FA),
    dotRunning = Color(0xFF60A5FA),
    amberBadgeBg = Color(0xFFF97316),
    amberBadgeFg = Color(0xFF0A0A0B),
    dotWarning = Color(0xFFF97316),
    dotSuccess = Color(0xFF34D399),
    dotError = Color(0xFFF87171),
    dotIdle = Color(0xFF63636B),
    diffAddBg = Color(0x1F34D399), // #34D399 @ 12%
    diffAddFg = Color(0xFF6EE7B7),
    diffDelBg = Color(0x1FF87171), // #F87171 @ 12%
    diffDelFg = Color(0xFFFCA5A5),
)

val ElloLightColorScheme = lightColorScheme(
    primary = Color(0xFF17171A),
    onPrimary = Color(0xFFFAFAFA),
    secondary = Color(0xFFF3F3F5),
    onSecondary = Color(0xFF0F1012),
    background = Color(0xFFF5F5F5),
    onBackground = Color(0xFF0F1012),
    surface = Color(0xFFFFFFFF),
    onSurface = Color(0xFF0F1012),
    surfaceVariant = Color(0xFFF3F3F5),
    onSurfaceVariant = Color(0xFF52525B),
    surfaceContainer = Color(0xFFF5F5F5),
    surfaceContainerLow = Color(0xFFFFFFFF),
    surfaceContainerHigh = Color(0xFFFFFFFF),
    outline = Color(0xFFD4D4D8),
    outlineVariant = Color(0x140F1012),
    error = Color(0xFFDC2626),
    onError = Color(0xFFFFFFFF),
    scrim = Color(0x660F1012),
)

val ElloDarkColorScheme = darkColorScheme(
    primary = Color(0xFFE4E4E7),
    onPrimary = Color(0xFF111113),
    secondary = Color(0xFF242429),
    onSecondary = Color(0xFFF4F4F6),
    background = Color(0xFF0A0A0B),
    onBackground = Color(0xFFF4F4F6),
    surface = Color(0xFF18181B),
    onSurface = Color(0xFFF4F4F6),
    surfaceVariant = Color(0xFF242429),
    onSurfaceVariant = Color(0xFFA1A1AA),
    surfaceContainer = Color(0xFF141416),
    surfaceContainerLow = Color(0xFF18181B),
    surfaceContainerHigh = Color(0xFF222226),
    outline = Color(0xFF3F3F46),
    outlineVariant = Color(0x0FFFFFFF),
    error = Color(0xFFF87171),
    onError = Color(0xFF111113),
    scrim = Color(0xA3000000),
)

/**
 * Native mobile typography scale with `fontFeatureSettings = "tnum"` across all roles.
 * Strictly eliminates `< 11.5sp` micro-text.
 */
val ElloTypography = Typography(
    headlineMedium = TextStyle(
        fontFamily = FontFamily.Default,
        fontWeight = FontWeight.Bold,
        fontSize = 26.sp,
        lineHeight = 32.sp,
        letterSpacing = (-0.025).em,
        fontFeatureSettings = "tnum",
    ),
    headlineSmall = TextStyle(
        fontFamily = FontFamily.Default,
        fontWeight = FontWeight.Bold,
        fontSize = 20.sp,
        lineHeight = 27.sp,
        letterSpacing = (-0.02).em,
        fontFeatureSettings = "tnum",
    ),
    titleLarge = TextStyle(
        fontFamily = FontFamily.Default,
        fontWeight = FontWeight.SemiBold,
        fontSize = 19.sp,
        lineHeight = 26.sp,
        letterSpacing = (-0.015).em,
        fontFeatureSettings = "tnum",
    ),
    titleMedium = TextStyle(
        fontFamily = FontFamily.Default,
        fontWeight = FontWeight.SemiBold,
        fontSize = 17.sp,
        lineHeight = 22.sp,
        letterSpacing = (-0.015).em,
        fontFeatureSettings = "tnum",
    ),
    titleSmall = TextStyle(
        fontFamily = FontFamily.Default,
        fontWeight = FontWeight.Medium,
        fontSize = 15.5.sp,
        lineHeight = 21.sp,
        letterSpacing = (-0.01).em,
        fontFeatureSettings = "tnum",
    ),
    bodyLarge = TextStyle(
        fontFamily = FontFamily.Default,
        fontWeight = FontWeight.Normal,
        fontSize = 16.sp,
        lineHeight = 24.sp,
        letterSpacing = 0.em,
        fontFeatureSettings = "tnum",
    ),
    bodyMedium = TextStyle(
        fontFamily = FontFamily.Default,
        fontWeight = FontWeight.Normal,
        fontSize = 13.5.sp,
        lineHeight = 19.sp,
        letterSpacing = 0.em,
        fontFeatureSettings = "tnum",
    ),
    bodySmall = TextStyle(
        fontFamily = FontFamily.Default,
        fontWeight = FontWeight.Normal,
        fontSize = 12.sp,
        lineHeight = 16.sp,
        letterSpacing = 0.em,
        fontFeatureSettings = "tnum",
    ),
    labelLarge = TextStyle(
        fontFamily = FontFamily.Default,
        fontWeight = FontWeight.Medium,
        fontSize = 13.sp,
        lineHeight = 18.sp,
        letterSpacing = 0.em,
        fontFeatureSettings = "tnum",
    ),
    labelMedium = TextStyle(
        fontFamily = FontFamily.Default,
        fontWeight = FontWeight.Medium,
        fontSize = 12.sp,
        lineHeight = 16.sp,
        letterSpacing = 0.em,
        fontFeatureSettings = "tnum",
    ),
    labelSmall = TextStyle(
        fontFamily = FontFamily.Default,
        fontWeight = FontWeight.Medium,
        fontSize = 12.sp,
        lineHeight = 16.sp,
        letterSpacing = 0.em,
        fontFeatureSettings = "tnum",
    ),
)

val LocalElloColors = staticCompositionLocalOf { DarkExtendedColors }

object ElloTheme {
    val colors: ElloExtendedColors
        @Composable
        get() = LocalElloColors.current

    val monospaceCodeStyle: TextStyle = TextStyle(
        fontFamily = FontFamily.Monospace,
        fontWeight = FontWeight.Normal,
        fontSize = 13.sp,
        lineHeight = 19.sp,
        letterSpacing = 0.em,
        fontFeatureSettings = "tnum",
    )

    val fingerprintDisplayStyle: TextStyle = TextStyle(
        fontFamily = FontFamily.Monospace,
        fontWeight = FontWeight.Bold,
        fontSize = 22.sp,
        lineHeight = 28.sp,
        letterSpacing = 0.04.em,
        fontFeatureSettings = "tnum",
    )
}

/**
 * Root Material 3 borderless paper-and-ink theme supporting [ThemeMode.SYSTEM],
 * [ThemeMode.LIGHT], and [ThemeMode.DARK].
 */
@Composable
fun ElloAppTheme(
    themeMode: ThemeMode,
    content: @Composable () -> Unit,
) {
    val darkTheme = when (themeMode) {
        ThemeMode.LIGHT -> false
        ThemeMode.DARK -> true
        ThemeMode.SYSTEM -> isSystemInDarkTheme()
    }
    ElloAppTheme(darkTheme = darkTheme, content = content)
}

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
