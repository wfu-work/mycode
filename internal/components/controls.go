package components

import (
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type segmentedMatch struct {
	sig *ui.Signal[int]
}

type navItemMatch struct{}

// Segmented renders Arc UI's muted pill track with a spring-animated sliding
// raised thumb (via MyGo's Match layoutId transition). Set stretch=true to fill
// the available width evenly, or stretch=false to hug labels without truncating.
func Segmented(pal Palette, selected *ui.Signal[int], stretch bool, labels ...string) {
	SegmentedOnChange(pal, selected, stretch, nil, labels...)
}

// SegmentedOnChange is like Segmented and invokes onChange strictly on user
// click when the selected index changes (never during initial mount/re-render).
func SegmentedOnChange(pal Palette, selected *ui.Signal[int], stretch bool, onChange func(int), labels ...string) {
	rowAttrs := []s.Attr{
		s.Padding(3),
		s.Gap(2),
		s.Radius(11),
		s.Background(pal.SurfaceMuted),
		s.BorderWidth(1),
		s.BorderColor(pal.BorderSubtle),
		s.Align(s.Center),
		s.NoShrink(true),
	}
	if stretch {
		rowAttrs = append(rowAttrs, s.Width(s.Fill))
	}
	ui.Row().Style(rowAttrs...).Children(func() {
		for idx, lbl := range labels {
			i := idx
			label := lbl
			isActive := func() bool { return selected.Get() == i }
			btnAttrs := []s.Attr{
				s.Padding(4, 10),
				s.Radius(8),
				s.Justify(s.Center),
				s.Align(s.Center),
				s.Cursor(s.CursorPointer),
				s.NoShrink(true),
				// Keep inactive segment labels at ZIndex(1) so the sliding thumb
				// glides cleanly behind sibling text without ever occluding it.
				s.ZIndex(func() int {
					if isActive() {
						return 0
					}
					return 1
				}),
				s.TextColor(func() s.Color {
					if isActive() {
						return pal.Text
					}
					return pal.TextMuted
				}),
				s.Hover(s.Background(pal.SurfaceHover.Alpha(0.55)), s.TextColor(pal.Text)),
				HoverTransition,
			}
			if stretch {
				btnAttrs = append(btnAttrs, s.Grow(1))
			}
			btn := ui.ButtonBase().Key(label).Label(label).Style(btnAttrs...).OnClick(func() {
				prev := selected.Peek()
				selected.Set(i)
				if onChange != nil && i != prev {
					onChange(i)
				}
			})
			btn.Children(func() {
				ui.Show(isActive, func() {
					// Sliding raised thumb matched across siblings via the selected signal.
					// PassThrough prevents pointer interception; ZIndex(-1) guarantees it
					// always paints under the label text (still above the track background).
					ui.Box().Key("seg-thumb").PassThrough(true).Style(
						s.Position(s.Absolute),
						s.Left(0),
						s.Top(0),
						s.Width(s.Fill),
						s.Height(s.Fill),
						s.ZIndex(-1),
						s.Radius(8),
						s.Background(pal.Surface),
						s.BorderWidth(1),
						s.BorderColor(pal.BorderSubtle),
						s.Shadow(s.BoxShadow{Y: 1, Blur: 2, Color: pal.ShadowThumb}),
						ui.Animate(&ui.Transition{
							Animation: AnimSpring,
							Position:  true,
							Size:      true,
							Match:     segmentedMatch{sig: selected},
						}),
					)
				})
				// Keep weight constant across active/inactive segments per Arc UI so
				// only the sliding highlight and text color move without width jitter.
				ui.Text(label).Style(
					s.ZIndex(1),
					s.FontSize(12),
					s.FontWeight(WeightMedium),
					s.SingleLine(true),
				)
			})
		}
	})
}

// StatusPill renders a compact rounded pill badge that smoothly morphs its
// size, tint, icon, and label across live agent state transitions.
func StatusPill[T ui.StringValue](bg, fg s.Color, icon *ui.SVG, spinning bool, label T) {
	ui.Row().Style(
		s.Padding(4, 9),
		s.Gap(5),
		s.Radius(RadiusPill),
		s.Background(bg),
		s.Align(s.Center),
		s.NoShrink(true),
		StatusMorphTransition,
	).Children(func() {
		if spinning {
			ui.Spinner().Style(s.FontSize(11), s.TextColor(fg))
		} else if icon != nil {
			ui.Icon(icon).ContentTransition(ui.ContentTransition{}).Style(s.FontSize(12), s.TextColor(fg))
		}
		txtAttrs := []s.Attr{s.FontSize(12), s.FontWeight(WeightMedium), s.TextColor(fg), s.SingleLine(true)}
		if spinning {
			txtAttrs = append(txtAttrs, s.Opacity(LivePulseOpacity()))
		}
		ui.Text(label).Style(txtAttrs...)
	})
}

// Badge renders a tiny tinted pill label (such as a compact status tag).
func Badge(bg, fg s.Color, label string) {
	ui.Box().Style(
		s.Padding(2, 7),
		s.Radius(RadiusPill),
		s.Background(bg),
		s.NoShrink(true),
	).Children(func() {
		ui.Text(label).Style(s.FontSize(11), s.FontWeight(WeightMedium), s.FontFeatures(TabularNums), s.TextColor(fg), s.SingleLine(true))
	})
}

// Keycap renders a tiny tactile keyboard hint matching Arc UI's Approvals and Composer.
func Keycap(pal Palette, text string, inverted bool) {
	bg := pal.Surface
	fg := pal.TextMuted
	bd := pal.Border
	if inverted {
		bg = pal.PrimaryText.Alpha(0.14)
		fg = pal.PrimaryText
		bd = pal.PrimaryText.Alpha(0.24)
	}
	ui.Box().Style(
		s.Padding(2, 5),
		s.Radius(5),
		s.Background(bg),
		s.BorderWidth(1),
		s.BorderColor(bd),
	).Children(func() {
		ui.Text(text).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(fg), s.SingleLine(true))
	})
}

// RemovableChip renders a dismissible monospace pill (e.g. quoted @file tags).
func RemovableChip(pal Palette, key, text string, closeIcon *ui.SVG) ui.Element {
	chip := ui.ButtonBase().Key(key).Label("Remove "+text).Style(
		s.Padding(3, 9),
		s.Radius(RadiusPill),
		s.Background(pal.Surface),
		s.BorderWidth(1),
		s.BorderColor(pal.Border),
		s.Gap(6),
		s.Align(s.Center),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(pal.SurfaceMuted), s.BorderColor(pal.BorderStrong)),
		PressScale(0.96),
		ChipTransition,
	)
	chip.Children(func() {
		ui.Text(text).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.Text), s.SingleLine(true))
		if closeIcon != nil {
			ui.Icon(closeIcon).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
		}
	})
	return chip
}

// SearchInput renders an elevated single-line search field with a leading icon,
// subtle focus border elevation, and a 1-click clear button when non-empty.
func SearchInput(pal Palette, value *ui.Signal[string], placeholder string, searchIcon *ui.SVG) *ui.TextInputElement {
	var in *ui.TextInputElement
	box := ui.Row().Group().Style(
		s.Padding(6, 10),
		s.Gap(7),
		s.Radius(RadiusControl),
		s.Background(pal.Surface),
		s.BorderWidth(1),
		s.BorderColor(pal.Border),
		s.Align(s.Center),
		s.Hover(s.BorderColor(pal.BorderStrong)),
		s.FocusWithin(s.BorderColor(pal.BorderStrong)),
		HoverTransition,
	)
	box.Children(func() {
		if searchIcon != nil {
			ui.Icon(searchIcon).Style(
				s.FontSize(13),
				s.TextColor(pal.TextMuted),
				s.GroupFocusWithin(s.TextColor(pal.TextSecondary)),
			)
		}
		in = ui.TextInputBase(value).Placeholder(placeholder)
		in.Style(
			s.PlaceholderColor(pal.TextMuted),
			s.FontSize(12),
			s.TextColor(pal.Text),
			s.Grow(1),
		)
		ui.Show(func() bool { return value != nil && value.Get() != "" }, func() {
			clearBtn := ui.ButtonBase().Key("search-clear").Label("Clear search").Style(
				s.Width(16),
				s.Height(16),
				s.Radius(RadiusPill),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.Background(pal.SurfaceMuted),
				s.Cursor(s.CursorPointer),
				s.NoShrink(true),
				s.Hover(s.Background(pal.SurfaceActive)),
				PressScale(0.9),
				HoverTransition,
			).OnClick(func() {
				value.Set("")
			})
			clearBtn.Children(func() {
				ui.Text("×").Style(s.FontSize(11), s.FontWeight(WeightMedium), s.TextColor(pal.TextMuted), s.SingleLine(true))
			})
		})
	})
	return in
}

// TextField renders a crisp Arc-styled single-line text input suitable for
// dialogs and settings forms with smooth focus ring elevation.
func TextField(pal Palette, key string, value *ui.Signal[string], placeholder string) *ui.TextInputElement {
	in := ui.TextInputBase(value).Placeholder(placeholder)
	in.Key(key).Style(textFieldStyle(pal))
	return in
}

func TextArea(pal Palette, key string, value *ui.Signal[string], placeholder string) *ui.TextAreaElement {
	in := ui.TextAreaBase(value).Placeholder(placeholder).Lines(3, 7)
	in.Key(key).Style(textFieldStyle(pal))
	return in
}

func textFieldStyle(pal Palette) s.Attr {
	return s.Of(
		s.PlaceholderColor(pal.TextMuted),
		s.Padding(8, 11),
		s.Radius(RadiusControl),
		s.Background(pal.Background),
		s.BorderWidth(1),
		s.BorderColor(pal.Border),
		s.FontSize(13),
		s.TextColor(pal.Text),
		s.Width(s.Fill),
		s.Hover(s.BorderColor(pal.BorderStrong)),
		s.Focused(s.BorderColor(pal.BorderStrong)),
		HoverTransition,
	)
}

// Switch renders a calm monochrome pill toggle switch with a spring-animated
// sliding thumb and smooth track color interpolation.
func Switch(pal Palette, key string, value *ui.Signal[bool], label string, onToggle ...func(bool)) ui.Element {
	btn := ui.ButtonBase().Key(key).Label(label).Style(
		s.Width(40),
		s.Height(22),
		s.Padding(3),
		s.Radius(RadiusPill),
		s.Background(func() s.Color {
			if value.Get() {
				return pal.PrimaryBg
			}
			return pal.ControlTrack
		}),
		s.Align(s.Center),
		s.Justify(s.Start),
		s.NoShrink(true),
		s.Cursor(s.CursorPointer),
		s.Disabled(s.Cursor(s.CursorDefault)),
		PressScale(0.95),
		HoverTransition,
	).OnClick(func() {
		next := !value.Peek()
		value.Set(next)
		for _, fn := range onToggle {
			if fn != nil {
				fn(next)
			}
		}
	})
	btn.Children(func() {
		ui.Box().Style(
			s.Width(16),
			s.Height(16),
			s.Radius(RadiusPill),
			s.Background(func() s.Color {
				if value.Get() {
					return pal.ControlThumbOn
				}
				return pal.ControlThumb
			}),
			s.Shadow(s.BoxShadow{Y: 1, Blur: 2, Color: pal.ShadowThumb}),
			s.X(func() float32 {
				if value.Get() {
					return 18
				}
				return 0
			}),
			ui.Animate(&ui.Transition{Animation: AnimSpring, Colors: true, Pose: true}),
		)
	})
	return btn
}

// NavItem renders a settings-sidebar navigation row with an immersive,
// borderless spring-sliding tonal pill surface when active.
func NavItem[B ui.BoolValue](pal Palette, key string, icon *ui.SVG, label string, active B) ui.Element {
	var isActive func() bool
	switch v := any(active).(type) {
	case bool:
		isActive = func() bool { return v }
	case func() bool:
		isActive = v
	case *ui.Signal[bool]:
		isActive = v.Get
	case *ui.Memo[bool]:
		isActive = v.Get
	}

	activePillBg := MesoSettingsTokens().NavActiveBg

	btn := ui.ButtonBase().Key(key).Label(label).Style(
		s.Width(s.Fill),
		s.Height(30),
		s.Padding(0, 8),
		s.Radius(8),
		s.Gap(8),
		s.Align(s.Center),
		s.Justify(s.Start),
		s.Cursor(s.CursorPointer),
		// Keep inactive nav labels above ZIndex(0) so the sliding active pill
		// glides smoothly behind sibling text rather than painting over it.
		s.ZIndex(func() int {
			if isActive() {
				return 0
			}
			return 1
		}),
		s.TextColor(func() s.Color {
			if isActive() {
				return pal.Text
			}
			return pal.TextSecondary
		}),
		s.Hover(s.Background(pal.SurfaceHover), s.TextColor(pal.Text)),
		PressScale(0.985),
		HoverTransition,
	)
	btn.Children(func() {
		ui.Show(isActive, func() {
			ui.Box().Key("nav-pill").PassThrough(true).Style(
				s.Position(s.Absolute),
				s.Left(0),
				s.Top(0),
				s.Width(s.Fill),
				s.Height(s.Fill),
				s.ZIndex(-1),
				s.Radius(8),
				s.Background(activePillBg),
				ui.Animate(&ui.Transition{
					Animation: AnimSpring,
					Position:  true,
					Size:      true,
					Match:     navItemMatch{},
				}),
			)
		})
		if icon != nil {
			ui.Box().Style(s.ZIndex(1), s.Width(20), s.Height(20), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
				ui.Icon(icon).Style(s.FontSize(16), s.TextColor(func() s.Color {
					if isActive() {
						return pal.Text
					}
					if pal.IconMuted.IsSet() {
						return pal.IconMuted
					}
					return pal.TextMuted
				}))
			})
		}
		ui.Text(label).Style(
			s.ZIndex(1),
			s.FontSize(12.5),
			s.FontWeight(func() s.Weight {
				if isActive() {
					return WeightMedium
				}
				return WeightRegular
			}),
			s.SingleLine(true), s.MinWidth(0),
		)
	})
	return btn
}

// SettingsTokens holds cached s.LightDark color pairs for Meso-style Settings
// surfaces so light/dark theme transitions repaint every surface immediately
// without remounting the Settings tree.
type SettingsTokens struct {
	ShellBg      s.Color
	NavActiveBg  s.Color
	SearchBg     s.Color
	GroupBg      s.Color
	ControlBg    s.Color
	NestedCardBg s.Color
	AccentTint   s.Color
	RadioIdleRim s.Color
	FrameRim     s.Color
	Indigo       s.Color
	IndigoBg     s.Color
}

var (
	settingsTokensOnce sync.Once
	settingsTokensVal  SettingsTokens
)

// MesoSettingsTokens returns the singleton adaptive Light/Dark token set used
// across Meso-styled Settings shells, grouped cards, inputs, and previews.
func MesoSettingsTokens() SettingsTokens {
	settingsTokensOnce.Do(func() {
		darkPal := NewPalette(true)
		settingsTokensVal = SettingsTokens{
			ShellBg:      s.LightDark(s.Hex("#F5F5F7"), darkPal.Stage),
			NavActiveBg:  s.LightDark(s.Hex("#E5E5EA"), s.RGBA(255, 255, 255, 0.11)),
			SearchBg:     s.LightDark(s.RGBA(0, 0, 0, 0.055), s.RGBA(255, 255, 255, 0.075)),
			GroupBg:      s.LightDark(s.Hex("#F7F7F8"), s.Oklch(0.228, 0, 0)),
			ControlBg:    s.LightDark(s.RGBA(0, 0, 0, 0.048), s.RGBA(255, 255, 255, 0.075)),
			NestedCardBg: s.LightDark(s.Hex("#FFFFFF"), s.Oklch(0.195, 0, 0)),
			AccentTint:   s.LightDark(s.RGBA(0, 122, 255, 0.09), s.RGBA(110, 168, 254, 0.16)),
			RadioIdleRim: s.LightDark(s.RGBA(0, 0, 0, 0.22), s.RGBA(255, 255, 255, 0.30)),
			FrameRim:     s.LightDark(s.RGBA(0, 0, 0, 0.08), s.RGBA(255, 255, 255, 0.11)),
			Indigo:       s.LightDark(s.Hex("#5E5CE6"), s.Hex("#8086F7")),
			IndigoBg:     s.LightDark(s.RGBA(94, 92, 230, 0.12), s.RGBA(128, 134, 247, 0.18)),
		}
	})
	return settingsTokensVal
}

// SettingsGroupBg returns the soft adaptive tonal fill for Meso grouped settings cards.
func SettingsGroupBg(_ Palette) s.Color {
	return MesoSettingsTokens().GroupBg
}

// GroupedSection renders a Meso-style grouped settings card with an optional
// header title and bottom caption on a calm borderless tonal surface.
func GroupedSection(pal Palette, key, title, footer string, fn func()) {
	col := ui.Column().Style(s.Width(s.Fill), s.Gap(5))
	if key != "" {
		col.Key(key)
	}
	col.Children(func() {
		if title != "" {
			ui.Row().Style(s.Width(s.Fill), s.Padding(0, 4)).Children(func() {
				ui.Text(title).Style(
					s.FontSize(12.5),
					s.FontWeight(WeightSemibold),
					s.TextColor(pal.Text),
					s.SingleLine(true),
				)
			})
		}
		ui.Column().Style(
			s.Width(s.Fill),
			s.Padding(2, 16),
			s.Radius(13),
			s.Background(SettingsGroupBg(pal)),
		).Children(fn)
		if footer != "" {
			ui.Row().Style(s.Width(s.Fill), s.Padding(2, 4, 4, 4)).Children(func() {
				ui.Text(footer).Style(
					s.FontSize(11.5),
					s.TextColor(pal.TextMuted),
				)
			})
		}
	})
}

// InsetSettingRow renders a row inside a Meso GroupedSection with an optional
// hairline divider above it.
func InsetSettingRow(pal Palette, dividerAbove bool, title, description string, control func()) {
	if dividerAbove {
		ui.Box().Style(
			s.Width(s.Fill),
			s.Height(1),
			s.Background(pal.BorderSubtle),
			s.NoShrink(true),
		)
	}
	ui.Row().Style(
		s.Width(s.Fill),
		s.Padding(8, 0),
		s.Gap(16),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
	).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(title).Style(s.FontSize(13), s.FontWeight(WeightMedium), s.TextColor(pal.Text))
			if description != "" {
				ui.Text(description).Style(s.FontSize(11.5), s.TextColor(pal.TextMuted))
			}
		})
		if control != nil {
			ui.Row().Style(s.Align(s.Center), s.Gap(8), s.NoShrink(true)).Children(control)
		}
	})
}

// AppIconTile renders a macOS-style tinted rounded icon badge used in KPI strips and hero cards.
func AppIconTile(icon *ui.SVG, bg, fg s.Color, size float32) {
	if size <= 0 {
		size = 26
	}
	rad := size * 0.27
	iconSize := size * 0.52
	ui.Box().Style(
		s.Width(size),
		s.Height(size),
		s.Radius(rad),
		s.Background(bg),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.NoShrink(true),
	).Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(s.FontSize(iconSize), s.TextColor(fg))
		}
	})
}

// ImmersiveTextField renders a calm borderless tonal single-line input for Settings cards.
func ImmersiveTextField(pal Palette, key string, value *ui.Signal[string], placeholder string) *ui.TextInputElement {
	in := ui.TextInputBase(value).Placeholder(placeholder)
	in.Key(key).Style(
		s.PlaceholderColor(pal.TextMuted),
		s.Padding(7, 10),
		s.Radius(8),
		s.Background(MesoSettingsTokens().ControlBg),
		s.FontSize(12.5),
		s.TextColor(pal.Text),
		s.Width(s.Fill),
		s.Hover(s.Background(pal.SurfaceActive)),
		s.Focused(s.Background(pal.SurfaceActive)),
		HoverTransition,
	)
	return in
}

// SettingRow renders the two-column Arc Settings row: title + muted description
// on the left, control slot on the right, separated by a 1px bottom hairline.
func SettingRow(pal Palette, title, description string, control func()) {
	ui.Row().Style(
		s.Width(s.Fill),
		s.Padding(16, 0),
		s.Gap(24),
		s.BorderWidth(0, 0, 1, 0),
		s.BorderColor(pal.BorderSubtle),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
	).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
			ui.Text(title).Style(s.FontSize(13), s.FontWeight(WeightMedium), s.TextColor(pal.Text))
			if description != "" {
				ui.Text(description).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
			}
		})
		ui.Row().Style(s.Align(s.Center), s.NoShrink(true)).Children(control)
	})
}

// SelectionIndicator renders a calm monochrome radio (single-select) or
// checkbox (multi-select) indicator matching DESIGN.md contrast tokens.
func SelectionIndicator(pal Palette, selected, multi bool, checkIcon *ui.SVG) {
	radius := float32(8)
	if multi {
		radius = 4
	}
	attrs := []s.Attr{
		s.Width(15),
		s.Height(15),
		s.Radius(radius),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.NoShrink(true),
		HoverTransition,
	}
	if selected {
		attrs = append(attrs, s.Background(pal.PrimaryBg))
	} else {
		attrs = append(attrs, s.BorderWidth(1.5), s.BorderColor(pal.BorderStrong))
	}
	ui.Box().Style(attrs...).Children(func() {
		if !selected {
			return
		}
		if multi && checkIcon != nil {
			ui.Icon(checkIcon).Style(s.FontSize(10), s.TextColor(pal.PrimaryText))
			return
		}
		ui.Box().Style(s.Width(5), s.Height(5), s.Radius(3), s.Background(pal.PrimaryText))
	})
}
