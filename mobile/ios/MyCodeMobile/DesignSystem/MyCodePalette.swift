import SwiftUI

/// MyCode's Calm Monochrome Precision palette calibrated to `DESIGN.md` OKLCH tiers.
/// Feature views read semantic colors from `MyCodePalette` and never hardcode hex values.
public struct MyCodePalette: Sendable {
    public let isDark: Bool

    public let stage: Color
    public let background: Color
    public let surface: Color
    public let surfaceMuted: Color
    public let surfaceHover: Color
    public let border: Color
    public let borderSubtle: Color
    public let borderStrong: Color

    public let text: Color
    public let textSecondary: Color
    public let textMuted: Color
    public let unread: Color

    public let primaryBg: Color
    public let primaryText: Color

    public let success: Color
    public let successBg: Color
    public let warning: Color
    public let warningBg: Color
    public let warningBorder: Color
    public let danger: Color
    public let dangerBg: Color

    public let claudeBrand: Color
    public let antigravityBrand: Color

    public let codeBg: Color
    public let diffAddBg: Color
    public let diffDelBg: Color
    public let diffHunkBg: Color

    public let syntaxKeyword: Color
    public let syntaxString: Color
    public let syntaxFunction: Color
    public let syntaxComment: Color
    public let syntaxNumber: Color

    public init(colorScheme: ColorScheme) {
        self.init(isDark: colorScheme == .dark)
    }

    public init(isDark: Bool) {
        self.isDark = isDark
        if isDark {
            stage = Color(hex: 0x0E0E10)
            background = Color(hex: 0x151518)
            surface = Color(hex: 0x1C1C20)
            surfaceMuted = Color(hex: 0x25252A)
            surfaceHover = Color.white.opacity(0.055)
            border = Color(hex: 0x2F2F36)
            borderSubtle = Color(hex: 0x26262C)
            borderStrong = Color(hex: 0x4A4A53)

            text = Color(hex: 0xF4F4F6)
            textSecondary = Color(hex: 0xB4B4BE)
            textMuted = Color(hex: 0x868692)

            unread = Color(hex: 0x75B8FF)
            primaryBg = Color(hex: 0xEFEFF2)
            primaryText = Color(hex: 0x141416)

            success = Color(hex: 0x52D69A)
            successBg = Color(hex: 0x52D69A).opacity(0.14)
            warning = Color(hex: 0xE8B854)
            warningBg = Color(hex: 0xE8B854).opacity(0.14)
            warningBorder = Color(hex: 0xE8B854).opacity(0.32)
            danger = Color(hex: 0xF06A72)
            dangerBg = Color(hex: 0xF06A72).opacity(0.15)

            claudeBrand = Color(hex: 0xE58768)
            antigravityBrand = Color(hex: 0x589EFF)

            codeBg = Color(hex: 0x121215)
            diffAddBg = Color(hex: 0x52D69A).opacity(0.13)
            diffDelBg = Color(hex: 0xF06A72).opacity(0.13)
            diffHunkBg = Color(hex: 0x202025)

            syntaxKeyword = Color(hex: 0xC49BFF)
            syntaxString = Color(hex: 0x6FDAA5)
            syntaxFunction = Color(hex: 0x7EB4FF)
            syntaxComment = Color(hex: 0x7A7A86)
            syntaxNumber = Color(hex: 0xF0BA68)
        } else {
            stage = Color(hex: 0xF6F6F7)
            background = Color(hex: 0xFFFFFF)
            surface = Color(hex: 0xFFFFFF)
            surfaceMuted = Color(hex: 0xF1F1F3)
            surfaceHover = Color.black.opacity(0.045)
            border = Color(hex: 0xE3E3E7)
            borderSubtle = Color(hex: 0xECECF0)
            borderStrong = Color(hex: 0xC2C2C9)

            text = Color(hex: 0x141416)
            textSecondary = Color(hex: 0x5A5A63)
            textMuted = Color(hex: 0x7B7B85)

            unread = Color(hex: 0x005FCC)
            primaryBg = Color(hex: 0x1A1A1D)
            primaryText = Color(hex: 0xFFFFFF)

            success = Color(hex: 0x1A8A5C)
            successBg = Color(hex: 0x1A8A5C).opacity(0.11)
            warning = Color(hex: 0xA86B10)
            warningBg = Color(hex: 0xA86B10).opacity(0.11)
            warningBorder = Color(hex: 0xC2821E).opacity(0.35)
            danger = Color(hex: 0xC9323B)
            dangerBg = Color(hex: 0xC9323B).opacity(0.10)

            claudeBrand = Color(hex: 0xD97757)
            antigravityBrand = Color(hex: 0x3186FF)

            codeBg = Color(hex: 0xF5F5F7)
            diffAddBg = Color(hex: 0x1A8A5C).opacity(0.10)
            diffDelBg = Color(hex: 0xC9323B).opacity(0.095)
            diffHunkBg = Color(hex: 0xF3F3F5)

            syntaxKeyword = Color(hex: 0x6E42C1)
            syntaxString = Color(hex: 0x1A7F55)
            syntaxFunction = Color(hex: 0x1D65C1)
            syntaxComment = Color(hex: 0x7E7E89)
            syntaxNumber = Color(hex: 0xA55E14)
        }
    }
}

public extension Color {
    init(hex: UInt32, opacity: Double = 1.0) {
        let r = Double((hex >> 16) & 0xFF) / 255.0
        let g = Double((hex >> 8) & 0xFF) / 255.0
        let b = Double(hex & 0xFF) / 255.0
        self.init(.sRGB, red: r, green: g, blue: b, opacity: opacity)
    }
}

private struct MyCodePaletteKey: EnvironmentKey {
    static let defaultValue = MyCodePalette(isDark: false)
}

public extension EnvironmentValues {
    var mycodePalette: MyCodePalette {
        get { self[MyCodePaletteKey.self] }
        set { self[MyCodePaletteKey.self] = newValue }
    }
}
