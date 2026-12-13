package components

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// PrimaryButton renders Arc UI's signature solid monochrome primary CTA.
func PrimaryButton(pal Palette, label string, icon *ui.SVG) ui.Element {
	btn := ui.ButtonBase().Label(label).Style(
		s.Padding(6, 13),
		s.Radius(RadiusControl),
		s.Background(pal.PrimaryBg),
		s.TextColor(pal.PrimaryText),
		s.Gap(6),
		s.Align(s.Center),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(pal.PrimaryBg.Alpha(0.88)), s.Shadow(s.BoxShadow{Y: 1, Blur: 2, Color: pal.ShadowSoft})),
		PressScale(0.97),
		HoverTransition,
	)
	btn.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(s.FontSize(13), s.TextColor(pal.PrimaryText))
		}
		ui.Text(label).Style(s.FontSize(12), s.FontWeight(WeightMedium), s.TextColor(pal.PrimaryText), s.SingleLine(true))
	})
	return btn
}

// PrimaryKeycapButton renders a primary CTA with an embedded trailing keycap
// hint (e.g. "Approve ↵"). accessibleLabel overrides label for testing/a11y
// when multiple "Approve" buttons coexist.
func PrimaryKeycapButton(pal Palette, label, keycap, accessibleLabel string) ui.Element {
	if accessibleLabel == "" {
		accessibleLabel = label
	}
	btn := ui.ButtonBase().Label(accessibleLabel).Style(
		s.Padding(6, 13),
		s.Radius(RadiusControl),
		s.Background(pal.PrimaryBg),
		s.TextColor(pal.PrimaryText),
		s.Gap(8),
		s.Align(s.Center),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(pal.PrimaryBg.Alpha(0.88)), s.Shadow(s.BoxShadow{Y: 1, Blur: 2, Color: pal.ShadowSoft})),
		PressScale(0.97),
		HoverTransition,
	)
	btn.Children(func() {
		ui.Text(label).Style(s.FontSize(12), s.FontWeight(WeightMedium), s.TextColor(pal.PrimaryText), s.SingleLine(true))
		Keycap(pal, keycap, true)
	})
	return btn
}

// SecondaryButton renders an elevated neutral button with a 1px hairline border.
func SecondaryButton(pal Palette, label string, icon *ui.SVG) ui.Element {
	btn := ui.ButtonBase().Label(label).Style(
		s.Padding(6, 11),
		s.Radius(RadiusControl),
		s.Background(pal.Surface),
		s.BorderWidth(1),
		s.BorderColor(pal.Border),
		s.TextColor(pal.Text),
		s.Gap(6),
		s.Align(s.Center),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(pal.SurfaceMuted), s.BorderColor(pal.BorderStrong), s.Shadow(s.BoxShadow{Y: 1, Blur: 2, Color: pal.ShadowSoft})),
		PressScale(0.975),
		HoverTransition,
	)
	btn.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(s.FontSize(13), s.TextColor(pal.TextMuted))
		}
		ui.Text(label).Style(s.FontSize(12), s.FontWeight(WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
	})
	return btn
}

// GhostButton renders a quiet button that reveals a subtle fill on hover or
// when active is true.
func GhostButton(pal Palette, label string, icon *ui.SVG, textColor s.Color, active bool) ui.Element {
	if !textColor.IsSet() || textColor == s.Transparent {
		textColor = pal.TextMuted
	}
	fg := textColor
	hoverFg := textColor
	if active {
		fg = pal.Text
		hoverFg = pal.Text
	} else if textColor == pal.TextMuted {
		hoverFg = pal.Text
	}
	attrs := []s.Attr{
		s.Padding(5, 9),
		s.Radius(RadiusControl),
		s.Gap(5),
		s.Align(s.Center),
		s.Cursor(s.CursorPointer),
		s.TextColor(fg),
		PressScale(0.97),
		HoverTransition,
	}
	if active {
		attrs = append(attrs, s.Background(pal.SurfaceActive))
	} else {
		attrs = append(attrs, s.Hover(s.Background(pal.SurfaceHover), s.TextColor(hoverFg)))
	}
	btn := ui.ButtonBase().Label(label).Style(attrs...)
	btn.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(s.FontSize(13))
		}
		if label != "" {
			w := WeightRegular
			if active {
				w = WeightMedium
			}
			ui.Text(label).Style(s.FontSize(12), s.FontWeight(w), s.SingleLine(true))
		}
	})
	return btn
}

// IconButton renders a square icon-only ghost button with an explicit
// accessibility label, aligned to mytoken's 28×28 optical hitbox & 15.5pt glyph grid.
func IconButton(pal Palette, label string, icon *ui.SVG, active bool) ui.Element {
	fg := pal.IconMuted
	if !fg.IsSet() {
		fg = pal.TextMuted
	}
	attrs := []s.Attr{
		s.Width(28),
		s.Height(28),
		s.Radius(6),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Cursor(s.CursorPointer),
		s.NoShrink(true),
		PressScale(0.94),
		HoverTransition,
	}
	if active {
		fg = pal.Text
		attrs = append(attrs, s.Background(pal.SurfaceActive), s.TextColor(fg))
	} else {
		attrs = append(attrs, s.TextColor(fg), s.Hover(s.Background(pal.SurfaceHover), s.TextColor(pal.Text)))
	}
	btn := ui.ButtonBase().Label(label).Style(attrs...)
	btn.Children(func() {
		ui.Icon(icon).ContentTransition(ui.ContentTransition{}).Style(s.FontSize(15.5))
	})
	return btn
}
