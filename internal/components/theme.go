// Package components provides reusable, domain-agnostic Arc UI (uiarc.dev) Pro
// foundation tokens and low-level interactive components built on MyGo's
// native ui package.
package components

import (
	"strings"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Palette holds Arc UI Pro OKLCH tokens for light and dark appearances:
// calm monochrome neutrality, crisp hairlines, and surgical semantic tones.
type Palette struct {
	Dark bool

	Stage         s.Color // subtle canvas behind cards and sidebars
	Background    s.Color // primary content background
	Surface       s.Color // elevated card / composer / menu surface
	SurfaceMuted  s.Color // inset blocks, segmented tracks, user bubbles
	SurfaceHover  s.Color
	SurfaceActive s.Color

	Border       s.Color
	BorderSubtle s.Color
	BorderStrong s.Color

	Text          s.Color
	TextSecondary s.Color
	TextMuted     s.Color
	IconMuted     s.Color
	Link          s.Color
	Unread        s.Color

	PrimaryBg   s.Color // solid monochrome CTA fill
	PrimaryText s.Color

	// Selection-control tokens matching Arc UI's --control-* roles so toggle
	// tracks remain subtle and thumbs stay high-contrast in both light and dark.
	ControlTrack   s.Color
	ControlThumb   s.Color
	ControlThumbOn s.Color

	Success    s.Color
	SuccessBg  s.Color
	Warning    s.Color
	WarningBg  s.Color
	Danger     s.Color
	DangerBg   s.Color
	DangerText s.Color

	ClaudeBrand s.Color
	GeminiBrand s.Color
	ShadowSoft  s.Color
	ShadowThumb s.Color

	UIFont   string // effective UI font stack; empty falls back to UIFont
	MonoFont string // effective monospace font stack; empty falls back to MonoFont
}

// EffectiveUIFont returns the palette's UI font stack or the package default.
func (p Palette) EffectiveUIFont() string {
	if f := strings.TrimSpace(p.UIFont); f != "" {
		return f
	}
	return UIFont
}

// EffectiveMonoFont returns the palette's monospace font stack or the package default.
func (p Palette) EffectiveMonoFont() string {
	if f := strings.TrimSpace(p.MonoFont); f != "" {
		return f
	}
	return MonoFont
}

// ComposeFontStack prepends a user-chosen primary family ahead of fallback so
// CJK, symbol, and platform system fallbacks remain intact.
func ComposeFontStack(primary, fallback string) string {
	p := strings.TrimSpace(primary)
	if p == "" || p == fallback {
		return fallback
	}
	if fallback == "" {
		return p
	}
	return p + ", " + fallback
}

// UILangTag returns the BCP-47 language tag passed to MyGo's text engine so
// pure "system-ui" always resolves the right CJK + Latin optical cascade
// (e.g. SF Pro + genuine .PingFangSC 400/500/600 on macOS).
func UILangTag(lang string) string {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "zh-hant", "zh-tw", "zh-hk":
		return "zh-Hant"
	case "zh", "zh-hans", "zh-cn", "zh-sg":
		return "zh-Hans"
	case "ja", "ja-jp":
		return "ja"
	case "ko", "ko-kr":
		return "ko"
	case "de", "de-de":
		return "de"
	case "es", "es-es":
		return "es"
	case "fr", "fr-fr":
		return "fr"
	default:
		return "en"
	}
}

// Structural design tokens aligned with Apple macOS HIG / mytoken Meso optical
// typography for SF Pro + PingFang SC. Weights are strictly limited to
// 400 / 500 / 600 (never 700), paired with pure "system-ui" and explicit
// BCP-47 Lang tags so CoreText resolves genuine Regular, Medium, and Semibold
// CJK + Latin faces without falling back to Hiragino Sans GB.
const (
	RadiusControl   float32  = 10
	RadiusPanel     float32  = 16
	RadiusSurface   float32  = 20
	RadiusPill      float32  = 999
	WeightRegular   s.Weight = s.Regular
	WeightMedium    s.Weight = s.Medium
	WeightSemibold  s.Weight = s.Semibold
	TrackingBody    float32  = 0
	TrackingHeading float32  = -0.15
	TabularNums              = "tnum"
	UIFont                   = "system-ui"
	MonoFont                 = "SF Mono, Menlo, Monaco, Consolas, monospace"

	// BaseFontSize is the 100% zoom body size used to convert absolute
	// Appearance sizes to MyGo content zoom.
	BaseFontSize float32 = 13
)

// NewPalette returns the Arc UI Pro neutral OKLCH palette for light or dark mode.
func NewPalette(dark bool) Palette {
	if dark {
		bg := s.Oklch(0.19, 0, 0)
		surface := s.Oklch(0.215, 0, 0)
		muted := s.Oklch(0.255, 0, 0)
		fg := s.Hex("#F2F2F5")
		succ := s.Oklch(0.79, 0.14, 162)
		warn := s.Oklch(0.83, 0.12, 78)
		errC := s.Oklch(0.71, 0.155, 8)
		return Palette{
			Dark:           true,
			Stage:          s.Oklch(0.165, 0, 0),
			Background:     bg,
			Surface:        surface,
			SurfaceMuted:   muted,
			SurfaceHover:   fg.Alpha(0.055),
			SurfaceActive:  fg.Alpha(0.095),
			Border:         fg.Alpha(0.09),
			BorderSubtle:   fg.Alpha(0.045),
			BorderStrong:   fg.Alpha(0.19),
			Text:           fg,
			TextSecondary:  s.Hex("#AEAEB2"),
			TextMuted:      s.Hex("#86868D"),
			IconMuted:      s.Hex("#8E8E93"),
			Link:           s.Oklch(0.76, 0.09, 250),
			Unread:         s.Hex("#75B8FF"),
			PrimaryBg:      s.Oklch(0.93, 0, 0),
			PrimaryText:    bg,
			ControlTrack:   s.Oklch(0.33, 0, 0),
			ControlThumb:   s.Oklch(0.97, 0, 0),
			ControlThumbOn: bg,
			Success:        succ,
			SuccessBg:      succ.Alpha(0.14),
			Warning:        warn,
			WarningBg:      warn.Alpha(0.14),
			Danger:         errC,
			DangerBg:       errC.Alpha(0.14),
			DangerText:     s.Oklch(1.0, 0, 0),
			ClaudeBrand:    s.Oklch(0.72, 0.14, 38),
			GeminiBrand:    s.Oklch(0.74, 0.14, 245),
			ShadowSoft:     s.RGBA(0, 0, 0, 0.24),
			ShadowThumb:    s.RGBA(0, 0, 0, 0.28),
			UIFont:         UIFont,
			MonoFont:       MonoFont,
		}
	}

	bg := s.Oklch(1.0, 0, 0)
	fg := s.Hex("#1D1D1F")
	succ := s.Oklch(0.50, 0.12, 162)
	warn := s.Oklch(0.55, 0.12, 68)
	errC := s.Oklch(0.53, 0.18, 10)
	return Palette{
		Dark:           false,
		Stage:          s.Oklch(0.978, 0, 0),
		Background:     bg,
		Surface:        bg,
		SurfaceMuted:   s.Oklch(0.962, 0, 0),
		SurfaceHover:   fg.Alpha(0.045),
		SurfaceActive:  fg.Alpha(0.08),
		Border:         fg.Alpha(0.085),
		BorderSubtle:   fg.Alpha(0.045),
		BorderStrong:   fg.Alpha(0.17),
		Text:           fg,
		TextSecondary:  s.Hex("#5E5E63"),
		TextMuted:      s.Hex("#8E8E93"),
		IconMuted:      s.Hex("#6E6E73"),
		Link:           s.Oklch(0.49, 0.11, 255),
		Unread:         s.Hex("#005FCC"),
		PrimaryBg:      s.Oklch(0.22, 0, 0),
		PrimaryText:    bg,
		ControlTrack:   s.Oklch(0.895, 0, 0),
		ControlThumb:   bg,
		ControlThumbOn: bg,
		Success:        succ,
		SuccessBg:      succ.Alpha(0.11),
		Warning:        warn,
		WarningBg:      warn.Alpha(0.12),
		Danger:         errC,
		DangerBg:       errC.Alpha(0.11),
		DangerText:     bg,
		ClaudeBrand:    s.Oklch(0.64, 0.14, 38),
		GeminiBrand:    s.Oklch(0.58, 0.15, 245),
		ShadowSoft:     s.RGBA(0, 0, 0, 0.055),
		ShadowThumb:    s.RGBA(0, 0, 0, 0.075),
		UIFont:         UIFont,
		MonoFont:       MonoFont,
	}
}

var (
	adaptivePaletteOnce sync.Once
	adaptivePaletteVal  Palette
)

// AdaptivePalette returns a Palette whose tokens use style.LightDark so every
// element follows the window's light/dark theme at paint time without bindings
// or remounting. Cached once so style.LightDark registers each token pair once.
func AdaptivePalette() Palette {
	adaptivePaletteOnce.Do(func() {
		l := NewPalette(false)
		d := NewPalette(true)
		adaptivePaletteVal = Palette{
			Stage:          s.LightDark(l.Stage, d.Stage),
			Background:     s.LightDark(l.Background, d.Background),
			Surface:        s.LightDark(l.Surface, d.Surface),
			SurfaceMuted:   s.LightDark(l.SurfaceMuted, d.SurfaceMuted),
			SurfaceHover:   s.LightDark(l.SurfaceHover, d.SurfaceHover),
			SurfaceActive:  s.LightDark(l.SurfaceActive, d.SurfaceActive),
			Border:         s.LightDark(l.Border, d.Border),
			BorderSubtle:   s.LightDark(l.BorderSubtle, d.BorderSubtle),
			BorderStrong:   s.LightDark(l.BorderStrong, d.BorderStrong),
			Text:           s.LightDark(l.Text, d.Text),
			TextSecondary:  s.LightDark(l.TextSecondary, d.TextSecondary),
			TextMuted:      s.LightDark(l.TextMuted, d.TextMuted),
			IconMuted:      s.LightDark(l.IconMuted, d.IconMuted),
			Link:           s.LightDark(l.Link, d.Link),
			Unread:         s.LightDark(l.Unread, d.Unread),
			PrimaryBg:      s.LightDark(l.PrimaryBg, d.PrimaryBg),
			PrimaryText:    s.LightDark(l.PrimaryText, d.PrimaryText),
			ControlTrack:   s.LightDark(l.ControlTrack, d.ControlTrack),
			ControlThumb:   s.LightDark(l.ControlThumb, d.ControlThumb),
			ControlThumbOn: s.LightDark(l.ControlThumbOn, d.ControlThumbOn),
			Success:        s.LightDark(l.Success, d.Success),
			SuccessBg:      s.LightDark(l.SuccessBg, d.SuccessBg),
			Warning:        s.LightDark(l.Warning, d.Warning),
			WarningBg:      s.LightDark(l.WarningBg, d.WarningBg),
			Danger:         s.LightDark(l.Danger, d.Danger),
			DangerBg:       s.LightDark(l.DangerBg, d.DangerBg),
			DangerText:     s.LightDark(l.DangerText, d.DangerText),
			ClaudeBrand:    s.LightDark(l.ClaudeBrand, d.ClaudeBrand),
			GeminiBrand:    s.LightDark(l.GeminiBrand, d.GeminiBrand),
			ShadowSoft:     s.LightDark(l.ShadowSoft, d.ShadowSoft),
			ShadowThumb:    s.LightDark(l.ShadowThumb, d.ShadowThumb),
			UIFont:         UIFont,
			MonoFont:       MonoFont,
		}
	})
	return adaptivePaletteVal
}

// UITheme adapts MyGo's native ui.Theme so built-in widgets (editor.DiffView,
// markdown.View, scrollbars, focus rings) stay cohesive with Palette.
func UITheme(p Palette) *ui.Theme {
	var base *ui.Theme
	if p.Dark {
		base = ui.DarkTheme()
	} else {
		base = ui.LightTheme()
	}
	base.Background = p.Background
	base.Surface = p.SurfaceMuted
	base.SurfaceHover = p.SurfaceHover
	base.SurfacePressed = p.SurfaceActive
	base.Border = p.BorderSubtle
	base.Text = p.Text
	base.TextMuted = p.TextMuted
	base.Accent = p.PrimaryBg
	base.AccentHover = p.PrimaryBg.Alpha(0.88)
	base.AccentPressed = p.PrimaryBg.Alpha(0.78)
	base.AccentText = p.PrimaryText
	base.Danger = p.Danger
	base.Warning = p.Warning
	base.Success = p.Success
	base.Focus = p.Text.Alpha(0.32)
	base.Radius = RadiusControl
	base.Font = p.EffectiveUIFont()
	base.FontSize = BaseFontSize
	return base
}
