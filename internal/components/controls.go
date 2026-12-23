package components

import (
	"math"
	"sync"
	"time"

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
// Uses concentric radii (10px track / 3px inset / 7px elevated thumb), tactile
// 0.97 press scale, and MyMail-matched ui.Snappy Magic Move spring sliding.
func SegmentedOnChange(pal Palette, selected *ui.Signal[int], stretch bool, onChange func(int), labels ...string) {
	tok := MesoSettingsTokens()
	rowAttrs := []s.Attr{
		s.Padding(3),
		s.Gap(2),
		s.Radius(10),
		s.Background(tok.ControlBg),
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
				s.Radius(7),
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
					return pal.TextSecondary
				}),
				s.Hover(s.Background(pal.SurfaceHover.Alpha(0.45)), s.TextColor(pal.Text)),
				PressScale(0.97),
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
					// Concentric 7px radius inside 10px track (3px inset), borderless elevated
					// surface with soft shadow, and ui.Snappy spring glide matching MyMail.
					ui.Box().Key("seg-thumb").PassThrough(true).Style(
						s.Position(s.Absolute),
						s.Left(0),
						s.Top(0),
						s.Right(0),
						s.Bottom(0),
						s.ZIndex(-1),
						s.Radius(7),
						s.Background(tok.SegThumbBg),
						s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Color: pal.ShadowThumb}),
						MatchPillTransition(segmentedMatch{sig: selected}),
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
			Spinner(11.5, fg)
		} else if icon != nil {
			ui.Icon(icon).ContentTransition(ui.ContentTransition{}).Style(s.FontSize(12), s.TextColor(fg))
		}
		txtAttrs := []s.Attr{s.FontSize(12), s.FontWeight(WeightMedium), s.TextColor(fg), s.SingleLine(true)}
		if spinning {
			txtAttrs = append(txtAttrs, ui.LiveOpacity(LivePulseOpacity()))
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

const (
	spinnerCycleMs    = 1350.0 // One full stretch + contract breath cycle.
	spinnerBaseTurnMs = 1950.0 // Continuous forward drift for silky motion.
	spinnerMinArc     = 0.10   // Minimum arc length (~36 deg) at peak contraction.
	spinnerSweepSpan  = 0.62   // Expansion span (peaks at ~259 deg).
)

func spinnerEaseInOut(x float64) float64 {
	if x <= 0 {
		return 0
	}
	if x >= 1 {
		return 1
	}
	if x < 0.5 {
		return 4 * x * x * x
	}
	t := -2*x + 2
	return 1 - (t*t*t)/2
}

// spinnerFrameState computes the continuous rotation angle and smoothly
// expanding/contracting arc bounds for the ChatGPT-style indeterminate ring.
func spinnerFrameState(nowMs float64, reduceMotion bool) (rotDeg, trimStart, trimEnd float32) {
	if reduceMotion {
		step := math.Floor(math.Mod(math.Abs(nowMs), 1200.0) / 200.0)
		return float32(step * 60.0), 0, 0.30
	}
	baseFrac := math.Mod(nowMs, spinnerBaseTurnMs) / spinnerBaseTurnMs
	if baseFrac < 0 {
		baseFrac += 1
	}
	cycleIdx := math.Floor(nowMs / spinnerCycleMs)
	u := (nowMs - cycleIdx*spinnerCycleMs) / spinnerCycleMs
	phaseFrac := math.Mod(cycleIdx*spinnerSweepSpan, 1.0)
	if phaseFrac < 0 {
		phaseFrac += 1
	}
	rotFrac := math.Mod(baseFrac+phaseFrac, 1.0)
	if rotFrac < 0 {
		rotFrac += 1
	}
	var start, end float64
	if u < 0.5 {
		start = 0
		end = spinnerMinArc + spinnerSweepSpan*spinnerEaseInOut(u*2.0)
	} else {
		start = spinnerSweepSpan * spinnerEaseInOut((u-0.5)*2.0)
		end = spinnerMinArc + spinnerSweepSpan
	}
	return float32(rotFrac * 360.0), float32(start), float32(end)
}

// Spinner renders a refined ChatGPT-style circular indeterminate spinner: a
// slender translucent full-circle track with a rounded-cap active arc that
// smoothly stretches and contracts as it rotates inside the ring.
// It animates via Painter.AnimationFrameRate(60) only while visible, incurring
// zero layout churn and zero idle CPU usage when unmounted.
func Spinner(size float32, fg s.Color) ui.Element {
	if size <= 0 {
		size = 12
	}
	stroke := max(float32(1.1), min(float32(1.55), size*0.10))
	trackColor := fg.Alpha(0.18)
	arcColor := fg.Alpha(0.78)
	return ui.Box().
		Role(ui.RoleProgress).
		Range(0, 1, -1).
		Style(s.Width(size), s.Height(size), s.NoShrink(true)).
		Draw(func(p *ui.Painter, r ui.Rect) {
			center := r.Center()
			diameter := min(r.W, r.H)
			radius := max(float32(1), (diameter-stroke)/2-0.25)

			nowMs := float64(p.Now().UnixNano()) / float64(time.Millisecond)
			reduceMotion := p.ReduceMotion()
			if reduceMotion {
				p.AnimationFrameRate(6)
			} else {
				p.AnimationFrameRate(30)
			}
			rotDeg, trimStart, trimEnd := spinnerFrameState(nowMs, reduceMotion)

			// 1. Delicate translucent full-circle track ring.
			track := new(ui.Path).Circle(center.X, center.Y, radius)
			p.StrokePath(track, stroke, trackColor)

			// 2. Variable-length rounded-cap arc gliding smoothly inside the track.
			arc := new(ui.Path).Circle(center.X, center.Y, radius).Trim(trimStart, trimEnd).Cap(ui.RoundCap)
			p.Transform(ui.Rotation(rotDeg-90).Around(center.X, center.Y), func() {
				p.StrokePath(arc, stroke, arcColor)
			})
		})
}

const (
	liveScrollArrowPeriodMs = 1350.0
	livePillSheenPeriodMs   = 2200.0
)

func liveScrollArrowFrame(nowMs float64, reduceMotion bool) (dy, opacity float32) {
	if reduceMotion {
		return 0, 1
	}
	u := math.Mod(nowMs, liveScrollArrowPeriodMs) / liveScrollArrowPeriodMs
	if u < 0 {
		u += 1
	}
	// Smooth downward nudge over the first 62% of the cycle, followed by a calm rest.
	const activeSpan = 0.62
	if u >= activeSpan {
		return -0.5, 0.78
	}
	wave := math.Sin(math.Pi * (u / activeSpan))
	shaped := math.Pow(wave, 1.5)
	return float32(-0.5 + 2.7*shaped), float32(0.78 + 0.22*shaped)
}

func roundedPillPath(r ui.Rect) *ui.Path {
	if r.W <= 0 || r.H <= 0 {
		return new(ui.Path)
	}
	rad := min(r.W, r.H) / 2
	const kappa = 0.55228475
	k := rad * kappa
	x0, y0 := r.X, r.Y
	x1, y1 := r.X+r.W, r.Y+r.H
	p := new(ui.Path)
	p.MoveTo(x0+rad, y0)
	p.LineTo(x1-rad, y0)
	p.CubeTo(x1-rad+k, y0, x1, y0+rad-k, x1, y0+rad)
	p.CubeTo(x1, y1-rad+k, x1-rad+k, y1, x1-rad, y1)
	p.LineTo(x0+rad, y1)
	p.CubeTo(x0+rad-k, y1, x0, y1-rad+k, x0, y1-rad)
	p.CubeTo(x0, y0+rad-k, x0+rad-k, y0, x0+rad, y0)
	p.Close()
	return p
}

// LiveScrollDownIcon paints a subtly bouncing downward arrow to signal live
// streaming content below the viewport. Animates at 60fps only while mounted.
func LiveScrollDownIcon(icon *ui.SVG, size float32, fg s.Color) ui.Element {
	if size <= 0 {
		size = 12
	}
	return ui.Box().Style(s.Width(size), s.Height(size+3), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
		if icon == nil {
			return
		}
		reduceMotion := p.ReduceMotion()
		if !reduceMotion {
			p.AnimationFrameRate(30)
		}
		nowMs := float64(p.Now().UnixNano()) / float64(time.Millisecond)
		dy, op := liveScrollArrowFrame(nowMs, reduceMotion)
		iconRect := ui.Rect{
			X: r.X + (r.W-size)/2,
			Y: r.Y + (r.H-size)/2,
			W: size,
			H: size,
		}
		p.Transform(ui.Translation(0, dy), func() {
			p.Icon(icon, iconRect, fg.Alpha(op))
		})
	})
}

// LivePillBorderSheen renders a PassThrough luminous light arc gliding around
// a pill button's perimeter while a live task is running. Zero idle CPU when unmounted.
func LivePillBorderSheen(key string, accent s.Color) ui.Element {
	return ui.Box().Key(key).PassThrough(true).Style(
		s.Position(s.Absolute),
		s.Left(0),
		s.Top(0),
		s.Right(0),
		s.Bottom(0),
		s.Radius(RadiusPill),
	).Draw(func(p *ui.Painter, r ui.Rect) {
		if r.W <= 2 || r.H <= 2 {
			return
		}
		inset := ui.Rect{X: r.X + 0.65, Y: r.Y + 0.65, W: r.W - 1.3, H: r.H - 1.3}
		pill := roundedPillPath(inset)
		if p.ReduceMotion() {
			p.StrokePath(pill, 1.25, accent.Alpha(0.38))
			return
		}
		p.AnimationFrameRate(30)
		nowMs := float64(p.Now().UnixNano()) / float64(time.Millisecond)
		frac := math.Mod(nowMs, livePillSheenPeriodMs) / livePillSheenPeriodMs
		if frac < 0 {
			frac += 1
		}
		stops := [6]ui.GradientStop{
			{At: 0.00, Color: accent.Alpha(0.06)},
			{At: 0.16, Color: accent.Alpha(0.10)},
			{At: 0.34, Color: accent.Alpha(0.72)},
			{At: 0.46, Color: accent.Alpha(0.16)},
			{At: 0.72, Color: accent.Alpha(0.06)},
			{At: 1.00, Color: accent.Alpha(0.06)},
		}
		grad := ui.ConicGradient{
			Angle: float32(frac * 360.0),
			Stops: stops[:],
		}
		p.StrokePathConicGradient(pill, 1.35, grad)
	})
}

// ProgressRing draws a clockwise percentage meter, leaving room for a centered label.
func ProgressRing(size float32, percent int, fg, track s.Color) ui.Element {
	percent = min(100, max(0, percent))
	return ui.Box().Role(ui.RoleMeter).Range(0, 100, float64(percent)).
		Style(s.Width(size), s.Height(size), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
		Draw(func(p *ui.Painter, r ui.Rect) {
			center := r.Center()
			diameter := min(r.W, r.H)
			width := diameter * 0.08
			circle := new(ui.Path).Circle(center.X, center.Y, diameter*0.42)
			if percent < 100 {
				p.StrokePath(circle, width, track)
			}
			if percent > 0 {
				// Circle starts at three o'clock. Start the fill at twelve.
				p.Transform(ui.Rotation(-90).Around(center.X, center.Y), func() {
					p.StrokePath(circle.Trim(0, float32(percent)/100), width, fg)
				})
			}
		})
}

// Keycap renders a tactile Retina keyboard hint matching macOS desktop keycaps.
func Keycap(pal Palette, text string, inverted bool) {
	bg := s.LightDark(pal.Background, pal.SurfaceHover)
	fg := pal.TextMuted
	bd := pal.Border
	shadow := s.BoxShadow{X: 0, Y: 0.75, Blur: 1.5, Color: pal.ShadowSoft}
	if inverted {
		bg = pal.PrimaryText.Alpha(0.14)
		fg = pal.PrimaryText
		bd = pal.PrimaryText.Alpha(0.24)
		shadow = s.BoxShadow{}
	}
	ui.Box().Style(
		s.Padding(2, 5.5),
		s.Radius(5),
		s.Background(bg),
		s.BorderWidth(0.5),
		s.BorderColor(bd),
		s.Shadow(shadow),
	).Children(func() {
		ui.Text(text).Style(
			s.FontSize(10.5),
			s.FontWeight(WeightMedium),
			s.LetterSpacing(0.4),
			s.TextColor(fg),
			s.SingleLine(true),
		)
	})
}

// KeycapCompact renders a sleek macOS-style tactile shortcut badge for sidebar
// navigation rows and compact search inputs (e.g. "New Chat" ⌘ N, Settings ⌘ K),
// keeping modifier glyphs optically spaced and crisp against Stage/SearchBg.
func KeycapCompact(pal Palette, caps []string) {
	if len(caps) == 0 {
		return
	}
	bg := s.LightDark(pal.Background, pal.SurfaceHover)
	bd := s.LightDark(pal.Border, pal.Border.Alpha(0.85))
	ui.Row().Style(
		s.Height(19),
		s.MinWidth(24),
		s.Padding(0, 5.5),
		s.Radius(5),
		s.Background(bg),
		s.BorderWidth(0.5),
		s.BorderColor(bd),
		s.Shadow(s.BoxShadow{X: 0, Y: 0.75, Blur: 1.5, Color: pal.ShadowSoft}),
		s.Gap(2),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.NoShrink(true),
		s.GroupHover(s.BorderColor(pal.BorderStrong)),
		HoverTransition,
	).Children(func() {
		for _, capText := range caps {
			ui.Text(capText).Style(
				s.FontSize(10.5),
				s.FontWeight(WeightMedium),
				s.TextColor(pal.TextMuted),
				s.GroupHover(s.TextColor(pal.TextSecondary)),
				s.SingleLine(true),
				HoverTransition,
			)
		}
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
		SearchFieldSurface(pal),
		s.Align(s.Center),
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
		InputFieldSurface(pal),
		s.FontSize(13),
		s.TextColor(pal.Text),
		s.Width(s.Fill),
	)
}

// Switch renders a macOS-native Meso pill toggle switch (#007AFF light / #3D8BFF dark ON)
// with a compact desktop proportion and Arc-style press-stretch thumb:
// 32x18 track, 14x14 thumb stretching to 18x14 while pressed, anchored to its active
// edge, dual soft shadow, and zero idle CPU once settled.
func Switch(pal Palette, key string, value *ui.Signal[bool], label string, onToggle ...func(bool)) ui.Element {
	onBg := MesoSettingsTokens().AccentSolid
	trackHoverOff := s.LightDark(s.Hex("#C5C5CA"), s.Hex("#4B4B50"))
	pressed := ui.NewSignal(false)
	hovered := ui.NewSignal(false)
	btn := ui.ButtonBase().Key(key).Label(label).Style(
		s.Width(32),
		s.Height(18),
		s.Padding(2),
		s.Radius(RadiusPill),
		s.Background(func() s.Color {
			if value.Get() {
				return onBg
			}
			if hovered.Get() {
				return trackHoverOff
			}
			return pal.ControlTrack
		}),
		s.Align(s.Center),
		s.Justify(s.Start),
		s.NoShrink(true),
		s.Cursor(s.CursorPointer),
		s.Disabled(s.Cursor(s.CursorDefault)),
		SwitchTransition,
	).OnPointer(func(ev ui.PointerEvent) {
		switch ev.Kind {
		case ui.PointerPress:
			pressed.Set(true)
		case ui.PointerRelease, ui.PointerCancel:
			pressed.Set(false)
		}
	}).OnHover(func(in bool) {
		hovered.Set(in)
		if !in && pressed.Peek() {
			pressed.Set(false)
		}
	}).OnClick(func() {
		pressed.Set(false)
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
			s.Width(func() s.Length {
				if pressed.Get() {
					return s.Px(18)
				}
				return s.Px(14)
			}),
			s.Height(14),
			s.Radius(RadiusPill),
			s.Background(func() s.Color {
				if value.Get() {
					return pal.ControlThumbOn
				}
				return pal.ControlThumb
			}),
			s.Shadow(
				s.BoxShadow{X: 0, Y: 1, Blur: 1.5, Color: pal.ShadowThumb},
				s.BoxShadow{X: 0, Y: 1.5, Blur: 4, Color: pal.ShadowSoft},
			),
			s.X(func() float32 {
				on := value.Get()
				if pressed.Get() {
					if on {
						// ON + pressed: anchor right edge, stretch 4px leftward (32 - 4 - 18 = 10).
						return 10
					}
					// OFF + pressed: anchor left edge, stretch 4px rightward.
					return 0
				}
				if on {
					// ON + rest: 32 - 4 - 14 = 14.
					return 14
				}
				return 0
			}),
			SwitchTransition,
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
			return pal.Text.Alpha(0.86)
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
				s.Right(0),
				s.Bottom(0),
				s.ZIndex(-1),
				s.Radius(8),
				s.Background(activePillBg),
				MatchPillTransition(navItemMatch{}),
			)
		})
		if icon != nil {
			activeIconCol := MesoSettingsTokens().ActiveIcon
			ui.Box().Style(s.ZIndex(1), s.Width(20), s.Height(20), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
				ui.Icon(icon).Style(s.FontSize(16), s.TextColor(func() s.Color {
					if isActive() {
						return activeIconCol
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
	ShellBg          s.Color
	NavActiveBg      s.Color
	ActiveIcon       s.Color
	SearchBg         s.Color
	InputBg          s.Color
	InputHoverBg     s.Color
	InputFocusBg     s.Color
	InputBorder      s.Color
	InputHoverBorder s.Color
	InputFocusBorder s.Color
	GroupBg          s.Color
	GroupRim         s.Color
	SectionLabel     s.Color
	ControlBg        s.Color
	SegThumbBg       s.Color
	NestedCardBg     s.Color
	AccentSolid      s.Color
	AccentTint       s.Color
	RadioIdleRim     s.Color
	FrameRim         s.Color
	Indigo           s.Color
	IndigoBg         s.Color
}

var (
	settingsTokensOnce sync.Once
	settingsTokensVal  SettingsTokens

	accentOverrideMu    sync.RWMutex
	accentOverrideLight string
	accentOverrideDark  string
)

func parseHexRGB(raw string) (uint8, uint8, uint8, bool) {
	if len(raw) != 7 || raw[0] != '#' {
		return 0, 0, 0, false
	}
	hexNib := func(c byte) (uint8, bool) {
		switch {
		case c >= '0' && c <= '9':
			return c - '0', true
		case c >= 'a' && c <= 'f':
			return 10 + (c - 'a'), true
		case c >= 'A' && c <= 'F':
			return 10 + (c - 'A'), true
		default:
			return 0, false
		}
	}
	pair := func(hi, lo byte) (uint8, bool) {
		a, ok1 := hexNib(hi)
		b, ok2 := hexNib(lo)
		return (a << 4) | b, ok1 && ok2
	}
	r, okR := pair(raw[1], raw[2])
	g, okG := pair(raw[3], raw[4])
	b, okB := pair(raw[5], raw[6])
	return r, g, b, okR && okG && okB
}

// SetAccentOverride installs or clears a plugin-provided brand accent override
// (empty strings restore MyCode's default Apple-blue accent tokens).
func SetAccentOverride(lightHex, darkHex string) {
	accentOverrideMu.Lock()
	if _, _, _, ok := parseHexRGB(lightHex); ok {
		accentOverrideLight = lightHex
	} else {
		accentOverrideLight = ""
	}
	if _, _, _, ok := parseHexRGB(darkHex); ok {
		accentOverrideDark = darkHex
	} else {
		accentOverrideDark = ""
	}
	accentOverrideMu.Unlock()
}

// MesoSettingsTokens returns the adaptive Light/Dark token set aligned
// 1-to-1 with mgso's Meso Studio chrome, grouped cards, controls, and surfaces,
// applying any active plugin accent override while preserving contrast guardrails.
func MesoSettingsTokens() SettingsTokens {
	settingsTokensOnce.Do(func() {
		settingsTokensVal = SettingsTokens{
			ShellBg:          s.LightDark(s.Hex("#F1F1F4"), s.Hex("#252627")),
			NavActiveBg:      s.LightDark(s.Hex("#E4E4E9"), s.Hex("#3B3C3D")),
			ActiveIcon:       s.LightDark(s.Hex("#36363A"), s.Hex("#F2F2F5")),
			SearchBg:         s.LightDark(s.RGBA(0, 0, 0, 0.042), s.Hex("#2E2E30")),
			InputBg:          s.LightDark(s.Hex("#FAFAFC"), s.Hex("#242426")),
			InputHoverBg:     s.LightDark(s.Hex("#FFFFFF"), s.Hex("#28282B")),
			InputFocusBg:     s.LightDark(s.Hex("#FFFFFF"), s.Hex("#222224")),
			InputBorder:      s.LightDark(s.RGBA(0, 0, 0, 0.095), s.RGBA(255, 255, 255, 0.095)),
			InputHoverBorder: s.LightDark(s.RGBA(0, 0, 0, 0.17), s.RGBA(255, 255, 255, 0.17)),
			InputFocusBorder: s.LightDark(s.RGBA(0, 122, 255, 0.55), s.RGBA(61, 139, 255, 0.62)),
			GroupBg:          s.LightDark(s.Hex("#FFFFFF"), s.Hex("#2A2A2C")),
			GroupRim:         s.LightDark(s.RGBA(0, 0, 0, 0.052), s.RGBA(255, 255, 255, 0.062)),
			SectionLabel:     s.LightDark(s.Hex("#636366"), s.Hex("#A1A1A6")),
			ControlBg:        s.LightDark(s.Hex("#ECECF0"), s.Hex("#303032")),
			SegThumbBg:       s.LightDark(s.Hex("#FFFFFF"), s.Hex("#45464B")),
			NestedCardBg:     s.LightDark(s.Hex("#FFFFFF"), s.Hex("#232325")),
			AccentSolid:      s.LightDark(s.Hex("#007AFF"), s.Hex("#3D8BFF")),
			AccentTint:       s.LightDark(s.RGBA(0, 122, 255, 0.10), s.Hex("#202A3E")),
			RadioIdleRim:     s.LightDark(s.RGBA(0, 0, 0, 0.22), s.RGBA(255, 255, 255, 0.30)),
			FrameRim:         s.LightDark(s.RGBA(0, 0, 0, 0.052), s.RGBA(255, 255, 255, 0.072)),
			Indigo:           s.LightDark(s.Hex("#5E5CE6"), s.Hex("#8086F7")),
			IndigoBg:         s.LightDark(s.RGBA(94, 92, 230, 0.12), s.RGBA(128, 134, 247, 0.18)),
		}
	})
	tok := settingsTokensVal
	accentOverrideMu.RLock()
	lHex, dHex := accentOverrideLight, accentOverrideDark
	accentOverrideMu.RUnlock()
	if lHex != "" || dHex != "" {
		if lHex == "" {
			lHex = "#007AFF"
		}
		if dHex == "" {
			dHex = lHex
		}
		lr, lg, lb, okL := parseHexRGB(lHex)
		dr, dg, db, okD := parseHexRGB(dHex)
		if okL && okD {
			tok.AccentSolid = s.LightDark(s.Hex(lHex), s.Hex(dHex))
			tok.AccentTint = s.LightDark(s.RGBA(lr, lg, lb, 0.11), s.RGBA(dr, dg, db, 0.22))
			tok.InputFocusBorder = s.LightDark(s.RGBA(lr, lg, lb, 0.55), s.RGBA(dr, dg, db, 0.62))
		}
	}
	return tok
}

// SettingsGroupBg returns the adaptive fill for Meso grouped settings cards.
func SettingsGroupBg(_ Palette) s.Color {
	return MesoSettingsTokens().GroupBg
}

// SettingsGroupSurface applies the unified pure-white (light) / elevated-graphite (dark)
// card background paired with a crisp 1px hairline border.
func SettingsGroupSurface(_ Palette) s.Attr {
	tok := MesoSettingsTokens()
	return s.Of(
		s.Background(tok.GroupBg),
		s.BorderWidth(0.5),
		s.BorderColor(tok.GroupRim),
	)
}

// GroupedSection renders a Meso-style grouped settings card with an optional
// header title and bottom caption on a calm tonal surface with subtle rim.
func GroupedSection(pal Palette, key, title, footer string, fn func()) {
	tok := MesoSettingsTokens()
	col := ui.Column().Style(s.Width(s.Fill), s.Gap(6))
	if key != "" {
		col.Key(key)
	}
	col.Children(func() {
		if title != "" {
			ui.Row().Style(s.Width(s.Fill), s.Padding(0, 4)).Children(func() {
				ui.Text(title).Style(
					s.FontSize(12),
					s.FontWeight(WeightSemibold),
					s.TextColor(tok.SectionLabel),
					s.SingleLine(true),
				)
			})
		}
		ui.Column().Style(
			s.Width(s.Fill),
			s.Padding(2, 16),
			s.Radius(13),
			s.Background(tok.GroupBg),
			s.BorderWidth(0.5),
			s.BorderColor(tok.GroupRim),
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
			s.Height(0.5),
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

// InputFieldSurface applies the unified light-pearl (light) / recessed-graphite (dark)
// input background and crisp hairline border with hover lift and accent focus ring.
func InputFieldSurface(_ Palette) s.Attr {
	tok := MesoSettingsTokens()
	return s.Of(
		s.Background(tok.InputBg),
		s.BorderWidth(1),
		s.BorderColor(tok.InputBorder),
		s.Hover(s.Background(tok.InputHoverBg), s.BorderColor(tok.InputHoverBorder)),
		s.Focused(s.Background(tok.InputFocusBg), s.BorderColor(tok.InputFocusBorder)),
		HoverTransition,
	)
}

// SearchFieldSurface applies the same unified input surface to composite search
// container rows (using FocusWithin so child TextInput focus elevates the whole pill).
func SearchFieldSurface(_ Palette) s.Attr {
	tok := MesoSettingsTokens()
	return s.Of(
		s.Background(tok.InputBg),
		s.BorderWidth(1),
		s.BorderColor(tok.InputBorder),
		s.Hover(s.Background(tok.InputHoverBg), s.BorderColor(tok.InputHoverBorder)),
		s.FocusWithin(s.Background(tok.InputFocusBg), s.BorderColor(tok.InputFocusBorder)),
		HoverTransition,
	)
}

// ImmersiveTextField renders a clean unified single-line input for Settings and Plugin cards.
func ImmersiveTextField(pal Palette, key string, value *ui.Signal[string], placeholder string) *ui.TextInputElement {
	in := ui.TextInputBase(value).Placeholder(placeholder)
	in.Key(key).Style(
		s.PlaceholderColor(pal.TextMuted),
		s.Padding(7, 10),
		s.Radius(8),
		InputFieldSurface(pal),
		s.FontSize(12.5),
		s.TextColor(pal.Text),
		s.Width(s.Fill),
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
		s.BorderWidth(0, 0, 0.5, 0),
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
