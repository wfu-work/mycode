package components

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Swatch describes one circular color option in a ColorSwatches picker.
// A transparent Color represents "no color" and renders noneIcon instead.
type Swatch struct {
	Name  string
	Color s.Color
}

// ClampX keeps a floating overlay of width w inside container bounds
// horizontally with pad DIPs of breathing room on both sides.
func ClampX(x, w, pad float32, container ui.Rect) float32 {
	if container.W > 0 && x+w+pad > container.W {
		x = max(pad, container.W-w-pad)
	}
	return max(pad, x)
}

// ClampPosition keeps a floating overlay of size (w, h) inside container bounds
// with pad DIPs of breathing room on all sides.
func ClampPosition(x, y, w, h, pad float32, container ui.Rect) (float32, float32) {
	x = ClampX(x, w, pad, container)
	if container.H > 0 && y+h+pad > container.H {
		y = max(pad, container.H-h-pad)
	}
	return x, max(pad, y)
}

// MenuBackdrop renders a full-window transparent click-away layer behind a
// floating menu. Calls onDismiss when left-clicked or right-clicked.
func MenuBackdrop(key string, zIndex int, onDismiss func()) ui.Element {
	return ui.ButtonBase().Key(key).Label("Dismiss menu").Style(
		s.Position(s.Absolute),
		s.Left(0),
		s.Top(0),
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.ZIndex(zIndex),
	).OnClick(func() {
		if onDismiss != nil {
			onDismiss()
		}
	}).OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerPress && ev.Button == 1 && onDismiss != nil {
			onDismiss()
		}
	})
}

// MenuSurface styles a floating menu or popover independently of its placement.
func MenuSurface(pal Palette) s.Attr {
	return s.Of(
		s.Radius(14),
		s.Background(pal.Surface),
		s.BorderWidth(1),
		s.BorderColor(pal.Border),
		s.Shadow(s.BoxShadow{Y: 12, Blur: 32, Color: pal.ShadowSoft}),
	)
}

// MenuCard creates a positioned floating context-menu container.
func MenuCard(pal Palette, key string, x, y, width float32, zIndex int) ui.Element {
	return ui.Column().Key(key).Style(
		s.Position(s.Absolute),
		s.Left(x),
		s.Top(y),
		s.Width(width),
		s.Padding(6),
		MenuSurface(pal),
		s.ZIndex(zIndex),
		PopoverDownTransition,
	)
}

// MenuCardBottom creates a bottom-anchored floating menu container whose bottom
// edge sits `bottom` DIPs above the window bottom. Leaving Top unset lets
// MyGo measure intrinsic content height so upward popovers stay flush above
// their trigger even as row counts change.
func MenuCardBottom(pal Palette, key string, x, bottom, width float32, zIndex int) ui.Element {
	return ui.Column().Key(key).Style(
		s.Position(s.Absolute),
		s.Left(x),
		s.Bottom(bottom),
		s.Width(width),
		s.Padding(6),
		MenuSurface(pal),
		s.ZIndex(zIndex),
		PopoverUpTransition,
	)
}

// MenuItem renders a standard context menu row with leading icon, label, and
// optional right-aligned shortcut hint. If onHover is non-nil it fires when
// the pointer enters the row (useful to close sibling submenus).
func MenuItem(pal Palette, key string, icon *ui.SVG, label, shortcut string, onHover func()) ui.Element {
	row := ui.ButtonBase().Group().Key(key).Label(label).Style(
		s.Width(s.Fill),
		s.Padding(7, 10),
		s.Radius(8),
		s.Justify(s.SpaceBetween),
		s.Gap(6),
		s.Align(s.Center),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(pal.SurfaceHover)),
		PressScale(0.985),
		HoverTransition,
	)
	if onHover != nil {
		row.OnHover(func(in bool) {
			if in {
				onHover()
			}
		})
	}
	row.Children(func() {
		ui.Row().Style(s.Gap(10), s.Align(s.Center), s.MinWidth(0)).Children(func() {
			if icon != nil {
				ui.Icon(icon).Style(s.FontSize(14), s.NoShrink(true), s.TextColor(pal.TextSecondary), IconHoverAttr(icon))
			}
			ui.Text(label).Style(s.FontSize(13), s.TextColor(pal.Text), s.SingleLine(true), s.MinWidth(0))
		})
		if shortcut != "" {
			ui.Text(shortcut).Style(s.FontSize(12), s.TextColor(pal.TextMuted), s.SingleLine(true), s.NoShrink(true))
		}
	})
	return row
}

// MenuDangerItem renders a destructive context menu row with danger-toned text
// and icon. When armed is true it highlights with a solid danger fill to confirm
// a two-step destructive action inline without closing the menu.
func MenuDangerItem(pal Palette, key string, icon *ui.SVG, label string, armed bool, onHover func()) ui.Element {
	bg := s.Transparent
	hoverBg := pal.Danger.Alpha(0.10)
	fg := pal.Danger
	weight := WeightRegular
	if armed {
		bg = pal.Danger
		hoverBg = pal.Danger
		fg = pal.DangerText
		weight = WeightMedium
	}
	row := ui.ButtonBase().Group().Key(key).Label(label).Style(
		s.Width(s.Fill),
		s.Padding(7, 10),
		s.Radius(8),
		s.Justify(s.Start),
		s.Gap(10),
		s.Align(s.Center),
		s.Background(bg),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(hoverBg)),
		PressScale(0.985),
		HoverTransition,
	)
	if onHover != nil {
		row.OnHover(func(in bool) {
			if in {
				onHover()
			}
		})
	}
	row.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(s.FontSize(14), s.NoShrink(true), s.TextColor(fg), IconHoverAttr(icon))
		}
		ui.Text(label).Style(s.FontSize(13), s.FontWeight(weight), s.TextColor(fg), s.SingleLine(true), s.MinWidth(0))
	})
	return row
}

// MenuSubmenuTrigger renders a menu row with a trailing chevron that opens a
// child submenu on hover or click.
func MenuSubmenuTrigger(pal Palette, key string, icon, chevron *ui.SVG, label string, open *ui.Signal[bool]) ui.Element {
	row := ui.ButtonBase().Key(key).Label(label).Style(
		s.Width(s.Fill),
		s.Padding(7, 10),
		s.Radius(8),
		s.Justify(s.SpaceBetween),
		s.Align(s.Center),
		s.Cursor(s.CursorPointer),
		s.Background(func() s.Color {
			if open.Get() {
				return pal.SurfaceActive
			}
			return s.Transparent
		}),
		s.Hover(s.Background(pal.SurfaceActive)),
		HoverTransition,
	).OnHover(func(in bool) {
		if in {
			open.Set(true)
		}
	}).OnClick(func() {
		// Keep open on click rather than toggling: pointer entry fires OnHover(true)
		// immediately before OnClick, so toggling here would close a submenu just opened by hover.
		open.Set(true)
	})
	row.Children(func() {
		ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
			if icon != nil {
				ui.Icon(icon).Style(s.FontSize(14), s.TextColor(pal.TextSecondary))
			}
			ui.Text(label).Style(s.FontSize(13), s.TextColor(pal.Text), s.SingleLine(true))
		})
		if chevron != nil {
			ui.Icon(chevron).Style(s.FontSize(13), s.TextColor(pal.TextMuted))
		}
	})
	return row
}

// MenuDivider renders a 1px hairline separator spaced for menu sections.
func MenuDivider(pal Palette) {
	Divider(pal).Style(s.Margin(4, 2))
}

// ColorSwatches renders a titled horizontal row of circular color swatches and
// calls onPick with the selected index when clicked.
func ColorSwatches(pal Palette, title string, swatches []Swatch, selected func() int, noneIcon *ui.SVG, onPick func(int)) {
	ui.Column().Style(s.Width(s.Fill), s.Padding(4, 8, 6, 8), s.Gap(8)).Children(func() {
		if title != "" {
			ui.Text(title).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.Padding(2, 2, 0, 2))
		}
		ui.Row().Style(s.Width(s.Fill), s.Gap(4), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
			for i, spec := range swatches {
				idx := i
				sp := spec
				isSel := func() bool {
					return selected != nil && selected() == idx
				}
				sw := ui.ButtonBase().Key("swatch-"+sp.Name).Label(title+" "+sp.Name).Style(
					s.Width(20),
					s.Height(20),
					s.Radius(RadiusPill),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Cursor(s.CursorPointer),
					s.BorderWidth(func() float32 {
						if isSel() {
							return 1.5
						}
						return 0
					}),
					s.BorderColor(func() s.Color {
						if isSel() {
							return pal.Text
						}
						return s.Transparent
					}),
					s.Hover(s.BorderWidth(1.5), s.BorderColor(pal.BorderStrong), s.Scale(1.12)),
					s.Pressed(s.Scale(0.92)),
					ui.Animate(&ui.Transition{Animation: AnimSpring, Colors: true, Pose: true}),
				).OnClick(func() {
					if onPick != nil {
						onPick(idx)
					}
				})
				sw.Children(func() {
					if !sp.Color.IsSet() || sp.Color == s.Transparent {
						if noneIcon != nil {
							ui.Icon(noneIcon).Style(s.FontSize(14), s.TextColor(pal.TextMuted))
						}
					} else {
						dotSize := func() s.Length {
							if isSel() {
								return s.Px(12)
							}
							return s.Px(14)
						}
						ui.Box().Style(s.Width(dotSize), s.Height(dotSize), s.Radius(RadiusPill), s.Background(sp.Color))
					}
				})
			}
		})
	})
}
