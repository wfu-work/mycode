// Package i18n embeds MyCode's ARB/ICU message catalogs and integrates them
// with MyGo's CLDR-backed i18n runtime (github.com/egoist/mygo/i18n).
package i18n

import (
	"embed"
	"io/fs"

	mygoi18n "github.com/egoist/mygo/i18n"
	_ "github.com/egoist/mygo/locales/ja"
	_ "github.com/egoist/mygo/locales/zh-Hans"
	_ "github.com/egoist/mygo/locales/zh-Hant"
)

//go:embed locales/*.json
var localeFiles embed.FS

// LocaleInfo describes a bundled display language in its native script.
type LocaleInfo struct {
	Tag        string
	NativeName string
	ShortLabel string
	NativeDesc string
}

// Locales lists all display languages bundled with MyCode in presentation order.
var Locales = []LocaleInfo{
	{Tag: "en", NativeName: "English", ShortLabel: "EN", NativeDesc: "Display MyCode in English"},
	{Tag: "zh-Hans", NativeName: "简体中文", ShortLabel: "中文", NativeDesc: "使用简体中文显示全部界面"},
	{Tag: "zh-Hant", NativeName: "繁體中文", ShortLabel: "繁體", NativeDesc: "使用繁體中文顯示全部介面"},
	{Tag: "ja", NativeName: "日本語", ShortLabel: "日本語", NativeDesc: "MyCode を日本語で表示"},
	{Tag: "ko", NativeName: "한국어", ShortLabel: "한국어", NativeDesc: "MyCode 인터페이스를 한국어로 표시"},
	{Tag: "es", NativeName: "Español", ShortLabel: "ES", NativeDesc: "Mostrar MyCode en español"},
	{Tag: "fr", NativeName: "Français", ShortLabel: "FR", NativeDesc: "Afficher MyCode en français"},
	{Tag: "de", NativeName: "Deutsch", ShortLabel: "DE", NativeDesc: "MyCode auf Deutsch anzeigen"},
}

// Supported lists the canonical BCP 47 locales bundled with MyCode.
var Supported = []string{"en", "zh-Hans", "zh-Hant", "ja", "ko", "es", "fr", "de"}

var catalog *mygoi18n.Catalog

func init() {
	sub, err := fs.Sub(localeFiles, "locales")
	if err != nil {
		panic("mycode/internal/i18n: sub locales: " + err.Error())
	}
	cat, err := mygoi18n.NewCatalog(sub, "en")
	if err != nil {
		panic("mycode/internal/i18n: load catalog: " + err.Error())
	}
	catalog = cat
	mygoi18n.Register(cat)
}

// AllLocales returns metadata for every bundled display language.
func AllLocales() []LocaleInfo {
	return Locales
}

// InfoFor returns the LocaleInfo for tag (normalized), defaulting to English.
func InfoFor(tag string) LocaleInfo {
	norm := Normalize(tag)
	for _, l := range Locales {
		if l.Tag == norm {
			return l
		}
	}
	return Locales[0]
}

// NativeName returns the native display name for tag (e.g. "日本語", "简体中文").
func NativeName(tag string) string {
	return InfoFor(tag).NativeName
}

// Normalize resolves any BCP 47 / POSIX locale tag (such as "zh-CN", "zh-TW",
// "ja_JP.UTF-8", or "en-US") to one of MyCode's Supported locales using CLDR matching.
func Normalize(tag string) string {
	norm := mygoi18n.Normalize(tag)
	if norm == "" {
		return "en"
	}
	if matched := mygoi18n.Match([]string{norm}, Supported); matched != "" {
		return matched
	}
	return "en"
}

// T formats a message with no placeholders in the given locale.
func T(locale, key string) string {
	return catalog.Format(Normalize(locale), key, nil)
}

// Tf formats an ICU MessageFormat message with placeholder arguments in locale.
func Tf(locale, key string, args map[string]any) string {
	return catalog.Format(Normalize(locale), key, args)
}

// NextLocale advances to the next bundled language in Locales order.
func NextLocale(current string) string {
	norm := Normalize(current)
	for i, tag := range Supported {
		if tag == norm {
			return Supported[(i+1)%len(Supported)]
		}
	}
	return Supported[0]
}

// ShortLabel returns the compact button indicator for the active locale.
func ShortLabel(locale string) string {
	return InfoFor(locale).ShortLabel
}
