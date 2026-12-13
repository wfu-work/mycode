package com.xiaoxi.mycode.ui.theme

import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.graphics.Color
import com.xiaoxi.mycode.i18n.MyCodeL10n
import com.xiaoxi.mycode.model.AppLanguage
import com.xiaoxi.mycode.model.AppThemeMode

/**
 * Calm Monochrome Precision palette calibrated 1:1 with DESIGN.md and iOS MyCodePalette.
 */
@Immutable
data class MyCodePalette(
    val isDark: Boolean,
    val stage: Color,
    val background: Color,
    val surface: Color,
    val surfaceMuted: Color,
    val border: Color,
    val borderSubtle: Color,
    val borderStrong: Color,

    val text: Color,
    val textSecondary: Color,
    val textMuted: Color,
    val unread: Color,

    val primaryBg: Color,
    val primaryText: Color,

    val success: Color,
    val successBg: Color,
    val warning: Color,
    val warningBg: Color,
    val warningBorder: Color,
    val danger: Color,
    val dangerBg: Color,

    val claudeBrand: Color,
    val antigravityBrand: Color,

    val codeBg: Color,
    val diffAddBg: Color,
    val diffDelBg: Color,
    val diffHunkBg: Color,

    val syntaxKeyword: Color,
    val syntaxString: Color,
    val syntaxFunction: Color,
    val syntaxComment: Color,
    val syntaxNumber: Color
)

val MyCodeLightPalette = MyCodePalette(
    isDark = false,
    stage = Color(0xFFF6F6F7),
    background = Color(0xFFFFFFFF),
    surface = Color(0xFFFFFFFF),
    surfaceMuted = Color(0xFFF1F1F3),
    border = Color(0xFFE4E4E7),
    borderSubtle = Color(0xFFECECEF),
    borderStrong = Color(0xFFD0D0D6),

    text = Color(0xFF141416),
    textSecondary = Color(0xFF52525B),
    textMuted = Color(0xFF83838D),

    unread = Color(0xFF005FCC),
    primaryBg = Color(0xFF16161A),
    primaryText = Color(0xFFFFFFFF),

    success = Color(0xFF138A5B),
    successBg = Color(0x18138A5B),
    warning = Color(0xFFB87400),
    warningBg = Color(0x18B87400),
    warningBorder = Color(0x45B87400),
    danger = Color(0xFFD0303B),
    dangerBg = Color(0x18D0303B),

    claudeBrand = Color(0xFFD97757),
    antigravityBrand = Color(0xFF3B82F6),

    codeBg = Color(0xFFF7F7F9),
    diffAddBg = Color(0x18138A5B),
    diffDelBg = Color(0x18D0303B),
    diffHunkBg = Color(0xFFF2F2F5),

    syntaxKeyword = Color(0xFF7C3AED),
    syntaxString = Color(0xFF0E7C52),
    syntaxFunction = Color(0xFF2563EB),
    syntaxComment = Color(0xFF8B8B96),
    syntaxNumber = Color(0xFFC26A00)
)

val MyCodeDarkPalette = MyCodePalette(
    isDark = true,
    stage = Color(0xFF0E0E10),
    background = Color(0xFF151518),
    surface = Color(0xFF1C1C20),
    surfaceMuted = Color(0xFF25252A),
    border = Color(0xFF2F2F36),
    borderSubtle = Color(0xFF26262C),
    borderStrong = Color(0xFF4A4A53),

    text = Color(0xFFF4F4F6),
    textSecondary = Color(0xFFB4B4BE),
    textMuted = Color(0xFF868692),

    unread = Color(0xFF75B8FF),
    primaryBg = Color(0xFFEFEFF2),
    primaryText = Color(0xFF141416),

    success = Color(0xFF52D69A),
    successBg = Color(0x2452D69A),
    warning = Color(0xFFE8B854),
    warningBg = Color(0x24E8B854),
    warningBorder = Color(0x52E8B854),
    danger = Color(0xFFF06A72),
    dangerBg = Color(0x26F06A72),

    claudeBrand = Color(0xFFE58768),
    antigravityBrand = Color(0xFF589EFF),

    codeBg = Color(0xFF121215),
    diffAddBg = Color(0x2152D69A),
    diffDelBg = Color(0x21F06A72),
    diffHunkBg = Color(0xFF202025),

    syntaxKeyword = Color(0xFFC49BFF),
    syntaxString = Color(0xFF6FDAA5),
    syntaxFunction = Color(0xFF7EB4FF),
    syntaxComment = Color(0xFF7A7A86),
    syntaxNumber = Color(0xFFF0BA68)
)

val LocalMyCodePalette = staticCompositionLocalOf { MyCodeLightPalette }
val LocalMyCodeL10n = staticCompositionLocalOf {
    MyCodeL10n(AppLanguage.EN) { emptyMap() }
}

@Composable
fun MyCodeTheme(
    themeMode: AppThemeMode,
    l10n: MyCodeL10n,
    content: @Composable () -> Unit
) {
    val dark = when (themeMode) {
        AppThemeMode.SYSTEM -> isSystemInDarkTheme()
        AppThemeMode.LIGHT -> false
        AppThemeMode.DARK -> true
    }
    val pal = if (dark) MyCodeDarkPalette else MyCodeLightPalette
    val colorScheme = if (dark) {
        darkColorScheme(
            primary = pal.primaryBg,
            onPrimary = pal.primaryText,
            background = pal.background,
            onBackground = pal.text,
            surface = pal.surface,
            onSurface = pal.text,
            surfaceVariant = pal.surfaceMuted,
            onSurfaceVariant = pal.textSecondary,
            outline = pal.border,
            error = pal.danger
        )
    } else {
        lightColorScheme(
            primary = pal.primaryBg,
            onPrimary = pal.primaryText,
            background = pal.background,
            onBackground = pal.text,
            surface = pal.surface,
            onSurface = pal.text,
            surfaceVariant = pal.surfaceMuted,
            onSurfaceVariant = pal.textSecondary,
            outline = pal.border,
            error = pal.danger
        )
    }

    CompositionLocalProvider(
        LocalMyCodePalette provides pal,
        LocalMyCodeL10n provides l10n
    ) {
        MaterialTheme(
            colorScheme = colorScheme,
            content = content
        )
    }
}
