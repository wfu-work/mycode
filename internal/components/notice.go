package components

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// NoticeTone selects semantic accent colors for banners and inline alert cards.
type NoticeTone int

const (
	NoticeInfo NoticeTone = iota
	NoticeWarning
	NoticeDanger
	NoticeSuccess
)

func noticeColors(pal Palette, tone NoticeTone) (bg, border, iconFg s.Color) {
	tok := MesoSettingsTokens()
	switch tone {
	case NoticeWarning:
		return pal.WarningBg, pal.Warning.Alpha(0.45), pal.Warning
	case NoticeDanger:
		return pal.DangerBg, pal.Danger.Alpha(0.45), pal.Danger
	case NoticeSuccess:
		return pal.SuccessBg, pal.Success.Alpha(0.35), pal.Success
	default:
		return tok.AccentTint, pal.Link.Alpha(0.35), pal.Link
	}
}

// NoticeBanner renders a single-row tinted alert/status banner with an optional
// leading icon, title, subtitle, and right-aligned action buttons.
func NoticeBanner(pal Palette, key string, tone NoticeTone, icon *ui.SVG, title, desc string, descColor s.Color, actions func()) {
	bg, border, iconFg := noticeColors(pal, tone)
	if descColor == (s.Color{}) {
		descColor = pal.TextSecondary
	}
	row := ui.Row().Style(
		s.Width(s.Fill),
		s.Padding(10, 14),
		s.Radius(12),
		s.Background(bg),
		s.BorderWidth(1),
		s.BorderColor(border),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Gap(12),
		DisclosureTransition,
	)
	if key != "" {
		row.Key(key)
	}
	row.Children(func() {
		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(8), s.Align(s.Center)).Children(func() {
			if icon != nil {
				ui.Icon(icon).Style(s.FontSize(16), s.TextColor(iconFg), s.NoShrink(true))
			}
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text(title).Style(
					s.FontSize(12.5),
					s.FontWeight(WeightMedium),
					s.TextColor(pal.Text),
				)
				if desc != "" {
					ui.Text(desc).Style(s.FontSize(11.5), s.TextColor(descColor))
				}
			})
		})
		if actions != nil {
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(actions)
		}
	})
}

// NoticeCard renders a rounded bordered card accented with a semantic tone
// (used for inline chat recovery cards and structured status callouts).
func NoticeCard(pal Palette, key string, tone NoticeTone, fn func()) {
	_, _, accent := noticeColors(pal, tone)
	col := ui.Column().Style(
		s.Width(s.Fill),
		s.Margin(6, 0, 2, 0),
		s.Padding(12, 14),
		s.Gap(6),
		s.Radius(12),
		s.Background(pal.Surface),
		s.BorderWidth(1),
		s.BorderColor(accent),
		DisclosureTransition,
	)
	if key != "" {
		col.Key(key)
	}
	col.Children(fn)
}

// KeycapRow renders a horizontal strip of tactile monospace keycaps (e.g.
// keyboard shortcuts in Settings or tooltips).
func KeycapRow(pal Palette, caps []string, accent, muted bool) {
	tok := MesoSettingsTokens()
	ui.Row().Style(s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		bg := tok.NestedCardBg
		fg := pal.Text
		bd := pal.Border
		if accent {
			bg = tok.AccentTint
			fg = pal.Link
			bd = pal.Link.Alpha(0.35)
		} else if muted {
			bg = tok.ControlBg
			fg = pal.TextSecondary
			bd = pal.BorderSubtle
		}
		for _, capText := range caps {
			ui.Box().Style(
				s.MinWidth(22),
				s.Height(22),
				s.Padding(0, 6),
				s.Radius(6),
				s.Background(bg),
				s.BorderWidth(1),
				s.BorderColor(bd),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.NoShrink(true),
			).Children(func() {
				ui.Text(capText).Style(
					s.Font(pal.EffectiveMonoFont()),
					s.FontSize(11.5),
					s.FontWeight(WeightMedium),
					s.TextColor(fg),
					s.SingleLine(true),
				)
			})
		}
	})
}

// NumericStepper renders a tonal decrement/value/increment pill control used
// for bounded numeric preferences such as base font size.
func NumericStepper(pal Palette, keyPrefix, valueText, decLabel, incLabel string, decIcon, incIcon *ui.SVG, canDec, canInc bool, onDec, onInc func()) {
	renderStepBtn := func(key, label string, icon *ui.SVG, enabled bool, onClick func()) {
		attrs := []s.Attr{
			s.Width(26),
			s.Height(26),
			s.Radius(6),
			s.Align(s.Center),
			s.Justify(s.Center),
		}
		if enabled {
			attrs = append(attrs,
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceActive)),
				HoverTransition,
				PressScale(0.94),
			)
		}
		btn := ui.ButtonBase().Key(key).Label(label).Disabled(!enabled).Style(attrs...)
		if enabled && onClick != nil {
			btn.OnClick(onClick)
		}
		btn.Children(func() {
			fg := pal.Text
			if !enabled {
				fg = pal.TextMuted.Alpha(0.45)
			}
			if icon != nil {
				ui.Icon(icon).Style(s.FontSize(12), s.TextColor(fg))
			}
		})
	}

	ui.Row().Style(
		s.Padding(2),
		s.Gap(2),
		s.Radius(8),
		s.Background(MesoSettingsTokens().ControlBg),
		s.Align(s.Center),
	).Children(func() {
		renderStepBtn(keyPrefix+"-dec", decLabel, decIcon, canDec, onDec)
		ui.Box().Style(s.MinWidth(48), s.Align(s.Center), s.Justify(s.Center), s.Padding(0, 4)).Children(func() {
			ui.Text(valueText).ContentTransition(ui.ContentTransition{Numeric: true}).Style(
				s.FontSize(12),
				s.FontWeight(WeightMedium),
				s.FontFeatures(TabularNums),
				s.TextColor(pal.Text),
				s.SingleLine(true),
			)
		})
		renderStepBtn(keyPrefix+"-inc", incLabel, incIcon, canInc, onInc)
	})
}
