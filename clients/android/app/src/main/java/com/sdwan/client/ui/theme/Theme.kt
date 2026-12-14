package com.sdwan.client.ui.theme

import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Typography
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

/**
 * 设计变量：与《前端 UI 与交互开发规范》的 --ds-* 一一对应。
 * 规则：组件只引用这里的语义变量，禁止写死色值/间距/圆角。
 */
object DsColor {
    // 浅色
    val LightBgBase = Color(0xFFF6F7F9)
    val LightSurface = Color(0xFFFFFFFF)
    val LightSurfaceSubtle = Color(0xFFF9FAFB)
    val LightTextPrimary = Color(0xFF171A1F)
    val LightTextSecondary = Color(0xFF5F6672)
    val LightTextMuted = Color(0xFF8A919D)
    val LightBorder = Color(0xFFE3E6EA)
    val LightBorderStrong = Color(0xFFD4D8DE)
    val LightAccent = Color(0xFF1688F8)
    val LightAccentSoft = Color(0xFFEAF4FF)

    // 深色
    val DarkBgBase = Color(0xFF121418)
    val DarkSurface = Color(0xFF1B1E24)
    val DarkSurfaceSubtle = Color(0xFF252931)
    val DarkTextPrimary = Color(0xFFE6E8EC)
    val DarkTextSecondary = Color(0xFFAEB4BE)
    val DarkTextMuted = Color(0xFF8A919D)
    val DarkBorder = Color(0xFF2B3038)
    val DarkBorderStrong = Color(0xFF363C46)
    val DarkAccent = Color(0xFF3A9AFF)
    val DarkAccentSoft = Color(0xFF142A41)

    // 状态色：仅用于状态语义，不作装饰
    val Success = Color(0xFF1F8A5B)
    val Danger = Color(0xFFC0392B)
}

/** 间距刻度（4/8/12/16/24/32/40/48）。 */
object DsSpace {
    val s1 = 4.dp
    val s2 = 8.dp
    val s3 = 12.dp
    val s4 = 16.dp
    val s6 = 24.dp
    val s8 = 32.dp
    val s10 = 40.dp
    val s12 = 48.dp
}

/** 圆角只允许 4/8/12/16。 */
object DsRadius {
    val r1 = 4.dp
    val r2 = 8.dp
    val r3 = 12.dp
    val r4 = 16.dp
}

/** 尺寸令牌。 */
object DsSize {
    val hitAreaMin = 44.dp
    val controlHeight = 40.dp
    val icon = 16.dp
    val iconLarge = 24.dp
}

/** 当前主题的语义色集合，供组件在非 @Composable 上下文中取用。 */
data class SdwanColors(
    val bgBase: Color,
    val surface: Color,
    val surfaceSubtle: Color,
    val textPrimary: Color,
    val textSecondary: Color,
    val textMuted: Color,
    val border: Color,
    val borderStrong: Color,
    val accent: Color,
    val accentSoft: Color,
    val success: Color,
    val danger: Color,
    val isDark: Boolean,
)

val mdTypography = Typography(
    displaySmall = TextStyle(
        fontFamily = FontFamily.SansSerif,
        fontWeight = FontWeight.SemiBold,
        fontSize = 32.sp,
        lineHeight = 40.sp,
    ),
    titleLarge = TextStyle(
        fontFamily = FontFamily.SansSerif,
        fontWeight = FontWeight.SemiBold,
        fontSize = 20.sp,
        lineHeight = 28.sp,
    ),
    titleMedium = TextStyle(
        fontFamily = FontFamily.SansSerif,
        fontWeight = FontWeight.Medium,
        fontSize = 16.sp,
        lineHeight = 24.sp,
    ),
    bodyMedium = TextStyle(
        fontFamily = FontFamily.SansSerif,
        fontSize = 14.sp,
        lineHeight = 20.sp,
    ),
    bodySmall = TextStyle(
        fontFamily = FontFamily.SansSerif,
        fontSize = 12.sp,
        lineHeight = 16.sp,
    ),
    labelLarge = TextStyle(
        fontFamily = FontFamily.SansSerif,
        fontWeight = FontWeight.Medium,
        fontSize = 14.sp,
        lineHeight = 20.sp,
    ),
)

/** 数字统一使用等宽字体，避免刷新时宽度跳动。 */
val NumericStyle = TextStyle(
    fontFamily = FontFamily.Monospace,
    fontSize = 14.sp,
    lineHeight = 20.sp,
)

/** 主题令牌通过 CompositionLocal 下发，组件不直接读全局对象。 */
val LocalSdwanColors = androidx.compose.runtime.staticCompositionLocalOf<SdwanColors> {
    error("SdwanColors 未提供：请在 SdwanTheme 内使用")
}

@Composable
fun SdwanTheme(
    darkTheme: Boolean = isSystemInDarkTheme(),
    content: @Composable () -> Unit,
) {
    val colors = if (darkTheme) {
        SdwanColors(
            bgBase = DsColor.DarkBgBase,
            surface = DsColor.DarkSurface,
            surfaceSubtle = DsColor.DarkSurfaceSubtle,
            textPrimary = DsColor.DarkTextPrimary,
            textSecondary = DsColor.DarkTextSecondary,
            textMuted = DsColor.DarkTextMuted,
            border = DsColor.DarkBorder,
            borderStrong = DsColor.DarkBorderStrong,
            accent = DsColor.DarkAccent,
            accentSoft = DsColor.DarkAccentSoft,
            success = DsColor.Success,
            danger = DsColor.Danger,
            isDark = true,
        )
    } else {
        SdwanColors(
            bgBase = DsColor.LightBgBase,
            surface = DsColor.LightSurface,
            surfaceSubtle = DsColor.LightSurfaceSubtle,
            textPrimary = DsColor.LightTextPrimary,
            textSecondary = DsColor.LightTextSecondary,
            textMuted = DsColor.LightTextMuted,
            border = DsColor.LightBorder,
            borderStrong = DsColor.LightBorderStrong,
            accent = DsColor.LightAccent,
            accentSoft = DsColor.LightAccentSoft,
            success = DsColor.Success,
            danger = DsColor.Danger,
            isDark = false,
        )
    }

    val scheme = if (darkTheme) {
        darkColorScheme(
            primary = colors.accent,
            onPrimary = Color.White,
            primaryContainer = colors.accentSoft,
            onPrimaryContainer = colors.accent,
            background = colors.bgBase,
            onBackground = colors.textPrimary,
            surface = colors.surface,
            onSurface = colors.textPrimary,
            surfaceVariant = colors.surfaceSubtle,
            onSurfaceVariant = colors.textSecondary,
            outline = colors.border,
            error = colors.danger,
        )
    } else {
        lightColorScheme(
            primary = colors.accent,
            onPrimary = Color.White,
            primaryContainer = colors.accentSoft,
            onPrimaryContainer = colors.accent,
            background = colors.bgBase,
            onBackground = colors.textPrimary,
            surface = colors.surface,
            onSurface = colors.textPrimary,
            surfaceVariant = colors.surfaceSubtle,
            onSurfaceVariant = colors.textSecondary,
            outline = colors.border,
            error = colors.danger,
        )
    }

    androidx.compose.runtime.CompositionLocalProvider(
        LocalSdwanColors provides colors,
    ) {
        MaterialTheme(colorScheme = scheme, typography = mdTypography, content = content)
    }
}
