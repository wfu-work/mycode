import Foundation
import SwiftUI

/// Supported iOS app languages aligned 1:1 with Desktop MyCode's 8 bundled locales.
public enum AppLanguage: String, CaseIterable, Identifiable, Codable, Sendable {
    case system
    case en
    case zhHans = "zh-Hans"
    case zhHant = "zh-Hant"
    case ja
    case ko
    case es
    case fr
    case de

    public var id: String { rawValue }

    /// All concrete bundled locale codes (excluding `.system`).
    public static var bundledLocales: [AppLanguage] {
        [.en, .zhHans, .zhHant, .ja, .ko, .es, .fr, .de]
    }

    public var nativeName: String {
        switch self {
        case .system: "System"
        case .en: "English"
        case .zhHans: "简体中文"
        case .zhHant: "繁體中文"
        case .ja: "日本語"
        case .ko: "한국어"
        case .es: "Español"
        case .fr: "Français"
        case .de: "Deutsch"
        }
    }
}

/// Lightweight bundled catalog translator with zero restart required when switching languages.
public struct MyCodeL10n: Equatable, Sendable {
    public let locale: AppLanguage
    private let table: [String: String]
    private let fallback: [String: String]

    public init(language: AppLanguage, preferredLanguages: [String] = Locale.preferredLanguages) {
        let resolved = Self.resolveLocale(override: language, preferredLanguages: preferredLanguages)
        self.locale = resolved
        self.fallback = Self.loadCatalog(for: .en)
        self.table = (resolved == .en) ? self.fallback : Self.loadCatalog(for: resolved)
    }

    public func t(_ key: String) -> String {
        table[key] ?? fallback[key] ?? key
    }

    public func tf(_ key: String, _ args: [String: String]) -> String {
        var result = t(key)
        for (k, v) in args {
            result = result.replacingOccurrences(of: "{\(k)}", with: v)
        }
        return result
    }

    /// Normalizes a user override or BCP 47 `Locale.preferredLanguages` list to one of the 8 bundled locales.
    public static func resolveLocale(
        override: AppLanguage,
        preferredLanguages: [String] = Locale.preferredLanguages
    ) -> AppLanguage {
        if override != .system {
            return override
        }
        for raw in preferredLanguages {
            if let matched = normalizeTag(raw) {
                return matched
            }
        }
        return .en
    }

    public static func normalizeTag(_ raw: String) -> AppLanguage? {
        let tag = raw.lowercased().replacingOccurrences(of: "_", with: "-")
        if tag.hasPrefix("zh-hant") || tag.hasPrefix("zh-tw") || tag.hasPrefix("zh-hk") || tag.hasPrefix("zh-mo") {
            return .zhHant
        }
        if tag.hasPrefix("zh") {
            return .zhHans
        }
        if tag.hasPrefix("ja") { return .ja }
        if tag.hasPrefix("ko") { return .ko }
        if tag.hasPrefix("es") { return .es }
        if tag.hasPrefix("fr") { return .fr }
        if tag.hasPrefix("de") { return .de }
        if tag.hasPrefix("en") { return .en }
        return nil
    }

    public static func loadCatalog(for locale: AppLanguage) -> [String: String] {
        let code = (locale == .system) ? AppLanguage.en.rawValue : locale.rawValue
        let resourceName = "mycode-locale-\(code)"
        let bundles = [Bundle.main, Bundle(for: BundleFinder.self)]
        for bundle in bundles {
            if let url = bundle.url(forResource: resourceName, withExtension: "json"),
               let data = try? Data(contentsOf: url),
               let dict = try? JSONDecoder().decode([String: String].self, from: data) {
                return dict
            }
        }
        return [:]
    }
}

private final class BundleFinder {}

private struct MyCodeL10nEnvironmentKey: EnvironmentKey {
    static let defaultValue = MyCodeL10n(language: .system)
}

public extension EnvironmentValues {
    var mycodeL10n: MyCodeL10n {
        get { self[MyCodeL10nEnvironmentKey.self] }
        set { self[MyCodeL10nEnvironmentKey.self] = newValue }
    }
}
