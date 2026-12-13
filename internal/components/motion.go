package components

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Restrained desktop motion timings calibrated for 60-120Hz native macOS UI:
// crisp, immediate response with zero sluggishness or exaggerated bounce.
var (
	// AnimFast drives color, border, opacity, and subtle press feedback.
	AnimFast = ui.Animation{
		Duration: 130 * time.Millisecond,
		Ease:     ui.EaseOut,
	}

	// AnimFade drives non-positional opacity fades (still animates under ReduceMotion).
	AnimFade = ui.Animation{
		Duration:  140 * time.Millisecond,
		Ease:      ui.EaseOut,
		NonMotion: true,
	}

	// AnimSpring drives tactile micro-interactions (chevron rotation, switch thumb, sliding pill).
	// Critically damped (Bounce: 0) per Arc UI's snappy/morph presets so indicators settle without overshoot.
	AnimSpring = ui.Animation{
		Spring: ui.SpringOptions{
			Duration: 200 * time.Millisecond,
			Bounce:   0,
		},
	}

	// AnimPanel drives smooth enter/exit transitions for overlays and drawers
	// using a critically damped spring with zero bounce.
	AnimPanel = ui.Animation{
		Spring: ui.SpringOptions{
			Duration: 220 * time.Millisecond,
			Bounce:   0,
		},
	}

	// HoverTransition smoothly interpolates background, border, elevation shadows,
	// and press scale across hover/active/pressed states without shifting layout.
	HoverTransition = ui.Animate(&ui.Transition{
		Animation: AnimFast,
		Colors:    true,
		Shadow:    true,
		Pose:      true,
	})

	// ModalBackdropTransition fades modal backdrops in and out gently.
	ModalBackdropTransition = s.Of(
		s.Enter(s.Opacity(0)),
		s.Exit(s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Animation:    ui.Animation{Duration: 150 * time.Millisecond, Ease: ui.EaseOut},
			ExitDuration: 110 * time.Millisecond,
			Opacity:      true,
		}),
	)

	// ModalPanelTransition springs centered dialogs into focus with subtle lift and scale.
	ModalPanelTransition = s.Of(
		s.Enter(s.Y(8), s.Scale(0.97), s.Opacity(0)),
		s.Exit(s.Y(6), s.Scale(0.98), s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Animation:    AnimPanel,
			ExitDuration: 110 * time.Millisecond,
			ExitEase:     ui.EaseIn,
			Pose:         true,
			Opacity:      true,
		}),
	)

	// PopoverDownTransition animates menus and dropdowns opening downward from a trigger.
	PopoverDownTransition = s.Of(
		s.Enter(s.Y(-6), s.Scale(0.97), s.Opacity(0)),
		s.Exit(s.Y(-4), s.Scale(0.98), s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Animation:    AnimPanel,
			ExitDuration: 100 * time.Millisecond,
			ExitEase:     ui.EaseIn,
			Pose:         true,
			Opacity:      true,
		}),
	)

	// PopoverUpTransition animates composer popovers opening upward above a trigger.
	PopoverUpTransition = s.Of(
		s.Enter(s.Y(6), s.Scale(0.97), s.Opacity(0)),
		s.Exit(s.Y(4), s.Scale(0.98), s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Animation:    AnimPanel,
			ExitDuration: 100 * time.Millisecond,
			ExitEase:     ui.EaseIn,
			Pose:         true,
			Opacity:      true,
		}),
	)

	// ToastTransition drops floating toast banners smoothly from the top edge.
	ToastTransition = s.Of(
		s.Enter(s.Y(-10), s.Scale(0.96), s.Opacity(0)),
		s.Exit(s.Y(-8), s.Scale(0.96), s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Animation:    AnimPanel,
			ExitDuration: 130 * time.Millisecond,
			ExitEase:     ui.EaseIn,
			Pose:         true,
			Opacity:      true,
		}),
	)

	// FloatingPillTransition lifts floating overlays like the "Scroll to bottom" pill.
	FloatingPillTransition = s.Of(
		s.Enter(s.Y(8), s.Scale(0.94), s.Opacity(0)),
		s.Exit(s.Y(6), s.Scale(0.95), s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Animation:    AnimPanel,
			ExitDuration: 120 * time.Millisecond,
			ExitEase:     ui.EaseIn,
			Pose:         true,
			Opacity:      true,
		}),
	)

	// DisclosureTransition smoothly reveals collapsible content without zero-height
	// clipping on frame 0 so immediate clicks in keyboard workflows and headless tests
	// remain responsive while still gliding gently in live frames.
	DisclosureTransition = s.Of(
		s.Enter(s.Y(-4), s.Opacity(0)),
		s.Exit(s.Y(-3), s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Animation:    ui.Animation{Duration: 160 * time.Millisecond, Ease: ui.EaseOut},
			ExitDuration: 110 * time.Millisecond,
			Pose:         true,
			Opacity:      true,
		}),
	)

	// TrayTransition slides bottom drawers (like the Ghostty terminal tray) cleanly up/down.
	TrayTransition = s.Of(
		s.Enter(s.Y(16), s.Opacity(0)),
		s.Exit(s.Y(16), s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Animation:    AnimPanel,
			ExitDuration: 130 * time.Millisecond,
			ExitEase:     ui.EaseIn,
			Pose:         true,
			Opacity:      true,
		}),
	)

	// ChipTransition animates removable chips (e.g. @file tags) entering and leaving.
	ChipTransition = s.Of(
		s.Enter(s.Scale(0.92), s.Opacity(0)),
		s.Exit(s.Scale(0.92), s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Animation:    ui.Animation{Duration: 140 * time.Millisecond, Ease: ui.EaseOut},
			ExitDuration: 100 * time.Millisecond,
			Colors:       true,
			Pose:         true,
			Opacity:      true,
		}),
	)

	// SidePanelLeftTransition glides the left sidebar in and out smoothly on Cmd+B.
	SidePanelLeftTransition = s.Of(
		s.Enter(s.X(-20), s.Opacity(0)),
		s.Exit(s.X(-20), s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Animation:    AnimPanel,
			ExitDuration: 140 * time.Millisecond,
			ExitEase:     ui.EaseIn,
			Pose:         true,
			Opacity:      true,
		}),
	)

	// SidePanelRightTransition glides the right Diff drawer in and out smoothly on Cmd+D.
	SidePanelRightTransition = s.Of(
		s.Enter(s.X(24), s.Opacity(0)),
		s.Exit(s.X(24), s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Animation:    AnimPanel,
			ExitDuration: 140 * time.Millisecond,
			ExitEase:     ui.EaseIn,
			Pose:         true,
			Opacity:      true,
		}),
	)

	// StatusMorphTransition smoothly morphs pill semantic colors and shadows
	// across Ready, Running, and Waiting states without mid-transition text clipping.
	StatusMorphTransition = ui.Animate(&ui.Transition{
		Animation: AnimSpring,
		Colors:    true,
		Shadow:    true,
	})
)

// PressScale returns a pressed-state scale attribute. Pair with HoverTransition
// (which already animates Pose) or another Pose transition.
func PressScale(pressedScale float32) s.Attr {
	return s.Pressed(s.Scale(pressedScale))
}

// LivePulseOpacity creates a gentle breathing opacity (0.48..1.0) binding for
// active streaming/running labels, driven by MyGo's retained animation loop.
func LivePulseOpacity() func() float32 {
	loop := ui.Loop(1480*time.Millisecond, ui.Linear)
	return func() float32 {
		wave := 0.5 * (1 + math.Cos(float64(loop.Get())*2*math.Pi))
		return float32(0.48 + 0.52*wave)
	}
}

// TextShimmer renders single-line text with an Arc UI metallic light-sweep
// shimmer traveling continuously left-to-right across the glyphs. A muted base
// text layer preserves full legibility while an overlaid highlight copy is
// revealed through a GPU LinearGradient alpha mask driven by ui.Loop.
func TextShimmer[T ui.StringValue](pal Palette, text T, mono bool, fontSize float32, fontWeight int) ui.Element {
	const period = 1900 * time.Millisecond
	const halfBand float32 = 0.24
	phase := ui.Loop(period, ui.Linear)

	baseCol := pal.TextMuted
	hiCol := s.LightDark(NewPalette(false).Text, s.Hex("#FFFFFF"))
	if !pal.Text.Themed() {
		if pal.Dark {
			hiCol = s.Hex("#FFFFFF")
		} else {
			hiCol = pal.Text
		}
	}

	textStyle := func(col s.Color) s.Attr {
		attrs := []s.Attr{s.FontSize(fontSize), s.TextColor(col), s.SingleLine(true)}
		if mono {
			attrs = append(attrs, s.Font(pal.EffectiveMonoFont()))
		}
		if fontWeight > 0 {
			attrs = append(attrs, s.FontWeight(s.Weight(fontWeight)))
		}
		return s.Of(attrs...)
	}

	wrap := ui.Box().Style(s.MinWidth(0))
	wrap.Children(func() {
		ui.Text(text).Style(textStyle(baseCol))

		// PassThrough prevents the shimmer overlay from intercepting clicks on
		// parent disclosure buttons (e.g. "工作中…" or tool rows).
		shine := ui.Box().PassThrough(true).Style(
			s.Position(s.Absolute),
			s.Left(0),
			s.Top(0),
			s.Right(0),
			s.Bottom(0),
		)
		shine.Children(func() {
			ui.Text(text).Style(textStyle(hiCol))
		})
		ui.Effect(func() {
			p := phase.Get()
			center := -halfBand + p*(1+2*halfBand)
			stops := make([]ui.GradientStop, 11)
			for i := range stops {
				pos := float32(i) / float32(len(stops)-1)
				var alpha float32
				dist := float32(math.Abs(float64(pos - center)))
				if dist < halfBand {
					alpha = float32(0.5 * (1 + math.Cos(math.Pi*float64(dist/halfBand))))
				}
				stops[i] = ui.GradientStop{
					Color: s.RGBA(255, 255, 255, alpha),
					At:    pos,
				}
			}
			shine.Mask(ui.Mask{
				Image: ui.LinearGradient{
					Angle: 105,
					Stops: stops,
				},
			})
		})
	})
	return wrap
}

// AnimatedChevron renders a right-pointing chevron SVG that smoothly rotates
// 0° (collapsed) <-> 90° (expanded) with a crisp spring instead of snapping.
func AnimatedChevron[B ui.BoolValue](chevronRight *ui.SVG, expanded B, size float32, color s.Color) ui.Element {
	var rotAttr s.Attr
	switch v := any(expanded).(type) {
	case bool:
		deg := float32(0)
		if v {
			deg = 90
		}
		rotAttr = s.Rotate(deg)
	case func() bool:
		rotAttr = s.Rotate(func() float32 {
			if v() {
				return 90
			}
			return 0
		})
	case *ui.Signal[bool]:
		rotAttr = s.Rotate(func() float32 {
			if v.Get() {
				return 90
			}
			return 0
		})
	case *ui.Memo[bool]:
		rotAttr = s.Rotate(func() float32 {
			if v.Get() {
				return 90
			}
			return 0
		})
	}
	return ui.Icon(chevronRight).Style(
		s.FontSize(size),
		s.TextColor(color),
		rotAttr,
		ui.Animate(&ui.Transition{Animation: AnimSpring, Pose: true}),
	)
}
