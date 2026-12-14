package components

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// PrimaryButton renders Arc UI's signature solid monochrome primary CTA.
func PrimaryButton(pal Palette, label string, icon *ui.SVG) ui.Element {
	btn := ui.ButtonBase().Group().Label(label).Style(
		s.Padding(6, 13),
		s.Radius(RadiusControl),
		s.Background(pal.PrimaryBg),
		s.TextColor(pal.PrimaryText),
		s.Gap(6),
		s.Align(s.Center),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(pal.PrimaryBg.Alpha(0.88)), s.Y(-0.5), s.Shadow(s.BoxShadow{Y: 2, Blur: 5, Color: pal.ShadowSoft})),
		TactilePress(0.96),
		HoverTransition,
	)
	btn.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(s.FontSize(13), s.TextColor(pal.PrimaryText), IconHoverAttr(icon))
		}
		ui.Text(label).Style(s.FontSize(12), s.FontWeight(WeightMedium), s.TextColor(pal.PrimaryText), s.SingleLine(true))
	})
	return btn
}

// CirclePrimaryIconButton renders a 28×28 circular icon-only primary CTA
// (used for composer send, queue, and stop actions). When muted is true (e.g.
// empty draft), it uses a calm neutral circular fill that transitions to solid
// primary once draft text or context is present.
func CirclePrimaryIconButton(pal Palette, label string, icon *ui.SVG, muted bool) ui.Element {
	attrs := []s.Attr{
		s.Width(28),
		s.Height(28),
		s.Radius(RadiusPill),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.NoShrink(true),
		s.Cursor(s.CursorPointer),
		TactilePress(0.93),
		HoverTransition,
	}
	fg := pal.PrimaryText
	if muted {
		fg = pal.TextMuted
		attrs = append(attrs,
			s.Background(pal.SurfaceActive),
			s.TextColor(fg),
			s.Hover(s.Background(pal.PrimaryBg.Alpha(0.18)), s.TextColor(pal.Text)),
		)
	} else {
		attrs = append(attrs,
			s.Background(pal.PrimaryBg),
			s.TextColor(fg),
			s.Hover(s.Background(pal.PrimaryBg.Alpha(0.86)), s.Y(-0.5), s.Shadow(s.BoxShadow{Y: 2, Blur: 6, Color: pal.ShadowSoft})),
		)
	}
	btn := ui.ButtonBase().Group().Label(label).Tooltip(label).Style(attrs...)
	btn.Children(func() {
		if icon != nil {
			icAttrs := []s.Attr{s.FontSize(14), s.TextColor(fg)}
			if !muted {
				icAttrs = append(icAttrs, IconHoverAttr(icon))
			} else {
				icAttrs = append(icAttrs, IconHoverScale(1.05))
			}
			ui.Icon(icon).ContentTransition(ui.ContentTransition{}).Style(icAttrs...)
		}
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
		s.Hover(s.Background(pal.PrimaryBg.Alpha(0.88)), s.Y(-0.5), s.Shadow(s.BoxShadow{Y: 2, Blur: 5, Color: pal.ShadowSoft})),
		TactilePress(0.96),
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
	btn := ui.ButtonBase().Group().Label(label).Style(
		s.Padding(6, 11),
		s.Radius(RadiusControl),
		s.Background(pal.Surface),
		s.BorderWidth(1),
		s.BorderColor(pal.Border),
		s.TextColor(pal.Text),
		s.Gap(6),
		s.Align(s.Center),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(pal.SurfaceMuted), s.BorderColor(pal.BorderStrong), s.Y(-0.5), s.Shadow(s.BoxShadow{Y: 2, Blur: 5, Color: pal.ShadowSoft})),
		TactilePress(0.97),
		HoverTransition,
	)
	btn.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(s.FontSize(13), s.TextColor(pal.TextMuted), IconHoverAttr(icon))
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
	btn := ui.ButtonBase().Group().Label(label).Style(attrs...)
	btn.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(s.FontSize(13), IconHoverAttr(icon))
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
		PressScale(0.92),
		HoverTransition,
	}
	if active {
		fg = pal.Text
		attrs = append(attrs, s.Background(pal.SurfaceActive), s.TextColor(fg), s.Hover(s.Scale(1.04)))
	} else {
		attrs = append(attrs, s.TextColor(fg), s.Hover(s.Background(pal.SurfaceHover), s.TextColor(pal.Text), s.Scale(1.04)))
	}
	btn := ui.ButtonBase().Group().Label(label).Style(attrs...)
	btn.Children(func() {
		ui.Icon(icon).ContentTransition(ui.ContentTransition{}).Style(s.FontSize(15.5), IconHoverAttr(icon))
	})
	return btn
}

// CopyButtonVariant selects visual chrome for CopyButton.
type CopyButtonVariant int

const (
	// CopyButtonSubtle renders a compact ghost copy pill (chat action bars).
	CopyButtonSubtle CopyButtonVariant = iota
	// CopyButtonOutlined renders a bordered copy CTA (settings cards).
	CopyButtonOutlined
)

// CopyButton renders a clipboard action button that smoothly morphs into a
// green checked state while copied is true.
func CopyButton(pal Palette, key, label, copiedLabel string, copyIcon, checkIcon *ui.SVG, copied bool, variant CopyButtonVariant) ui.Element {
	var attrs []s.Attr
	var iconSize, fontSize float32
	fontWeight := WeightRegular
	ic, fg, icCol, disp := copyIcon, pal.TextMuted, pal.TextMuted, label

	if variant == CopyButtonOutlined {
		iconSize, fontSize, fontWeight = 13, 12, WeightMedium
		fg = pal.Text
		attrs = []s.Attr{
			s.Padding(6, 11),
			s.Radius(8),
			s.BorderWidth(1),
			s.Gap(6),
			s.Align(s.Center),
			s.Cursor(s.CursorPointer),
			PressScale(0.97),
			StatusMorphTransition,
		}
		if copied {
			attrs = append(attrs, s.Background(pal.SuccessBg), s.BorderColor(pal.Success.Alpha(0.35)))
		} else {
			attrs = append(attrs, s.Background(pal.Background), s.BorderColor(pal.Border), s.Hover(s.Background(pal.SurfaceHover), s.BorderColor(pal.BorderStrong)))
		}
	} else {
		iconSize, fontSize, fontWeight = 11, 11, WeightRegular
		attrs = []s.Attr{
			s.Padding(3, 7),
			s.Radius(7),
			s.Gap(5),
			s.Align(s.Center),
			s.Cursor(s.CursorPointer),
			HoverTransition,
			PressScale(0.96),
		}
		if copied {
			attrs = append(attrs, s.Background(pal.SuccessBg))
		} else {
			attrs = append(attrs, s.Hover(s.Background(pal.SurfaceHover)))
		}
	}
	if copied {
		ic, fg, icCol, disp = checkIcon, pal.Success, pal.Success, copiedLabel
	}
	btn := ui.ButtonBase().Group().Key(key).Label(label).Style(attrs...)
	btn.Children(func() {
		if ic != nil {
			ui.Icon(ic).ContentTransition(ui.ContentTransition{}).Style(s.FontSize(iconSize), s.TextColor(icCol), IconHoverAttr(ic))
		}
		ui.Text(disp).Style(s.FontSize(fontSize), s.FontWeight(fontWeight), s.TextColor(fg), s.SingleLine(true))
	})
	return btn
}

// CopyIconButton renders a compact 24x24 icon-only copy button that morphs to
// a green checkmark while copied is true.
func CopyIconButton(pal Palette, key, label string, copyIcon, checkIcon *ui.SVG, copied bool) ui.Element {
	btn := ui.ButtonBase().Group().Key(key).Label(label).Style(
		s.Width(24),
		s.Height(24),
		s.Radius(7),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(pal.SurfaceHover), s.Scale(1.05)),
		PressScale(0.92),
		HoverTransition,
	)
	btn.Children(func() {
		ic, col := copyIcon, pal.TextMuted
		if copied {
			ic, col = checkIcon, pal.Success
		}
		if ic != nil {
			ui.Icon(ic).ContentTransition(ui.ContentTransition{}).Style(s.FontSize(12), s.TextColor(col), IconHoverAttr(ic))
		}
	})
	return btn
}

// ActionMorphState describes the finite state machine of ActionMorphButton
// (Idle -> Pending Spinner -> Success / Error) with zero idle CPU usage.
type ActionMorphState int

const (
	ActionIdle ActionMorphState = iota
	ActionPending
	ActionSuccess
	ActionError
)

// ActionMorphSpec configures a multi-state morphing CTA button inspired by
// Arc's process pill: mounts ui.Spinner strictly while Pending and morphs
// colors, border, and icon smoothly across completion states.
type ActionMorphSpec struct {
	Key          string
	State        ActionMorphState
	Primary      bool
	IdleIcon     *ui.SVG
	SuccessIcon  *ui.SVG
	ErrorIcon    *ui.SVG
	IdleLabel    string
	PendingLabel string
	SuccessLabel string
	ErrorLabel   string
	Tooltip      string
	OnClick      func()
}

// ActionMorphButton renders a tactile action button that smoothly morphs across
// Idle, Pending (with live Spinner), Success, and Error states.
func ActionMorphButton(pal Palette, spec ActionMorphSpec) ui.Element {
	bg, border, fg := pal.Surface, pal.Border, pal.Text
	hoverBg, hoverBorder := pal.SurfaceMuted, pal.BorderStrong
	if spec.Primary {
		bg, border, fg = pal.PrimaryBg, pal.PrimaryBg, pal.PrimaryText
		hoverBg, hoverBorder = pal.PrimaryBg.Alpha(0.88), pal.PrimaryBg.Alpha(0.88)
	}
	label := spec.IdleLabel
	icon := spec.IdleIcon
	cursor := s.CursorPointer

	switch spec.State {
	case ActionPending:
		bg, border, fg = pal.SurfaceMuted, pal.Border, pal.TextSecondary
		hoverBg, hoverBorder = bg, border
		if spec.PendingLabel != "" {
			label = spec.PendingLabel
		}
		cursor = s.CursorProgress
	case ActionSuccess:
		bg, border, fg = pal.SuccessBg, pal.Success.Alpha(0.40), pal.Success
		hoverBg, hoverBorder = bg, border
		if spec.SuccessLabel != "" {
			label = spec.SuccessLabel
		}
		icon = spec.SuccessIcon
	case ActionError:
		bg, border, fg = pal.DangerBg, pal.Danger.Alpha(0.42), pal.Danger
		hoverBg, hoverBorder = bg, border
		if spec.ErrorLabel != "" {
			label = spec.ErrorLabel
		}
		icon = spec.ErrorIcon
	}

	attrs := []s.Attr{
		s.Padding(6, 12),
		s.Radius(RadiusControl),
		s.Background(bg),
		s.BorderWidth(1),
		s.BorderColor(border),
		s.TextColor(fg),
		s.Gap(6),
		s.Align(s.Center),
		s.NoShrink(true),
		s.Cursor(cursor),
		ui.Animate(&ui.Transition{
			Animation: ui.Animation{Duration: 170 * time.Millisecond, Ease: ui.EaseOut},
			Colors:    true,
			Shadow:    true,
			Opacity:   true,
			Pose:      true,
		}),
	}
	if spec.State == ActionIdle {
		attrs = append(attrs,
			s.Hover(s.Background(hoverBg), s.BorderColor(hoverBorder), s.Y(-0.5), s.Shadow(s.BoxShadow{Y: 2, Blur: 5, Color: pal.ShadowSoft})),
			TactilePress(0.96),
		)
	}

	btn := ui.ButtonBase().Group().Label(label).Style(attrs...)
	if spec.Key != "" {
		btn.Key(spec.Key)
	}
	if spec.Tooltip != "" {
		btn.Tooltip(spec.Tooltip)
	}
	if spec.State != ActionPending && spec.OnClick != nil {
		btn.OnClick(spec.OnClick)
	}
	btn.Children(func() {
		if spec.State == ActionPending {
			ui.Spinner().Style(s.FontSize(12), s.TextColor(fg), s.NoShrink(true))
		} else if icon != nil {
			ui.Icon(icon).ContentTransition(ui.ContentTransition{}).Style(s.FontSize(13), s.TextColor(fg), s.NoShrink(true), IconHoverAttr(icon))
		}
		ui.Text(label).Style(s.FontSize(12), s.FontWeight(WeightMedium), s.TextColor(fg), s.SingleLine(true))
	})
	return btn
}
