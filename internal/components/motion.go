package components

import (
	"math"
	"sync"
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

	// AnimNumeric drives silky odometer-style digit rolling and circular ring
	// sweeps for live telemetry counters (top-bar tasks, speed, context %, diff
	// counts, quota %) using a critically damped spring with zero bounce.
	AnimNumeric = ui.Animation{
		Spring: ui.SpringOptions{
			Duration: 280 * time.Millisecond,
			Bounce:   0,
		},
	}

	// NumericContentTransition is the shared SwiftUI-style rolling digit
	// transition for live counters; unchanged characters stay rock-solid while
	// changed digits roll smoothly up or down, degrading to fade under ReduceMotion.
	NumericContentTransition = ui.ContentTransition{
		Numeric:   true,
		Animation: AnimNumeric,
	}

	// ColorTransition smoothly crossfades text, icon, and indicator fills when
	// metric thresholds shift (e.g. healthy -> warning -> danger) without remounting.
	ColorTransition = ui.Animate(&ui.Transition{
		Animation: AnimFast,
		Colors:    true,
	})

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
	// Flip automatically mirrors the pose when MyGo flips the overlay above its anchor.
	PopoverDownTransition = s.Of(
		s.Enter(s.Y(-6), s.Scale(0.97), s.Opacity(0)),
		s.Exit(s.Y(-4), s.Scale(0.98), s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Animation:    AnimPanel,
			ExitDuration: 100 * time.Millisecond,
			ExitEase:     ui.EaseIn,
			Pose:         true,
			Opacity:      true,
			Flip:         true,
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
			Flip:         true,
		}),
	)

	// ToastTransition slides floating toast notifications smoothly from the right edge.
	ToastTransition = s.Of(
		s.Enter(s.X(24), s.Scale(0.97), s.Opacity(0)),
		s.Exit(s.X(18), s.Scale(0.97), s.Opacity(0)),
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

	// ExpandPanelTransition smoothly glides collapsible trees, voice strips,
	// and expandable inline sections in and out while animating height changes
	// with zero idle CPU once settled.
	ExpandPanelTransition = s.Of(
		s.Enter(s.Y(-4), s.Opacity(0)),
		s.Exit(s.Y(-4), s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Animation:    ui.Smooth,
			Height:       true,
			Opacity:      true,
			Pose:         true,
			ExitDuration: 150 * time.Millisecond,
			ExitEase:     ui.EaseIn,
		}),
	)

	// PageEnterTransition gives view/section switches (Settings panes, Plugin Detail,
	// Onboarding steps) a calm horizontal glide without stacking delayed exits.
	PageEnterTransition = s.Of(
		s.Enter(s.X(8), s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Animation: ui.Snappy,
			Opacity:   true,
			Pose:      true,
		}),
	)

	// ContentEnterTransition gently lifts newly mounted content (chat messages,
	// empty states, detail blocks) into place with finite ease-out timing.
	ContentEnterTransition = s.Of(
		s.Enter(s.Y(6), s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Animation: AnimFast,
			Opacity:   true,
			Pose:      true,
		}),
	)

	// TooltipTransition fades and subtly scales floating tooltips so they never pop abruptly.
	TooltipTransition = s.Of(
		s.Enter(s.Y(-3), s.Scale(0.96), s.Opacity(0)),
		s.Exit(s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Animation:    ui.Animation{Duration: 120 * time.Millisecond, Ease: ui.EaseOut},
			ExitDuration: 90 * time.Millisecond,
			ExitEase:     ui.EaseIn,
			Opacity:      true,
			Pose:         true,
		}),
	)

	// SwitchTransition drives the Arc press-stretch switch thumb elongation and
	// critically damped travel across the track (zero idle CPU).
	SwitchTransition = ui.Animate(&ui.Transition{
		Animation: ui.Smooth,
		Width:     true,
		Colors:    true,
		Pose:      true,
	})

	// ProgressTransition smoothly damps progress bar and quota meter width changes.
	ProgressTransition = ui.Animate(&ui.Transition{
		Animation: ui.Animation{Duration: 260 * time.Millisecond, Ease: ui.EaseOut},
		Width:     true,
		Colors:    true,
		Opacity:   true,
	})

	// SpinOnceTransition animates bounded 360° refresh-icon rotations that settle cleanly.
	SpinOnceTransition = ui.Animate(&ui.Transition{
		Animation: ui.Animation{Duration: 520 * time.Millisecond, Ease: ui.EaseInOut},
		Pose:      true,
	})

	// WaveformBarTransition smoothly interpolates live microphone equalizer bar heights.
	WaveformBarTransition = ui.Animate(&ui.Transition{
		Animation: ui.Animation{Duration: 95 * time.Millisecond, Ease: ui.EaseOut},
		Height:    true,
	})

	// IconHoverTransition drives smooth, spring-settled icon micro-motions
	// (rotate/scale/nudge) when hovering a parent .Group() action button (0% idle CPU).
	IconHoverTransition = ui.Animate(&ui.Transition{
		Animation: AnimSpring,
		Pose:      true,
		Colors:    true,
	})
)

var (
	iconHoverMu       sync.RWMutex
	iconHoverRegistry = map[*ui.SVG]s.Attr{}
)

// IconHoverScale subtly pops an icon inside a .Group() button on hover.
func IconHoverScale(scale float32) s.Attr {
	return s.Of(
		s.GroupHover(s.Scale(scale)),
		IconHoverTransition,
	)
}

// IconHoverRotate smoothly rotates and scales an icon inside a .Group() button
// on hover (e.g. 45° for settings gear, 90° for +/×, -8° for compose pen).
func IconHoverRotate(deg, scale float32) s.Attr {
	if scale <= 0 {
		scale = 1
	}
	return s.Of(
		s.GroupHover(s.Rotate(deg), s.Scale(scale)),
		IconHoverTransition,
	)
}

// IconHoverNudge smoothly shifts an icon along (dx, dy) inside a .Group()
// button on hover (e.g. (-2, 0) for Back, (0, -1.5) for Send ↑).
func IconHoverNudge(dx, dy, scale float32) s.Attr {
	if scale <= 0 {
		scale = 1
	}
	return s.Of(
		s.GroupHover(s.X(dx), s.Y(dy), s.Scale(scale)),
		IconHoverTransition,
	)
}

// RegisterIconHoverMotion binds a semantic GroupHover micro-motion to an SVG
// icon once at startup so every button rendering that icon automatically
// animates on hover with zero per-frame allocations and zero idle CPU.
func RegisterIconHoverMotion(svg *ui.SVG, attr s.Attr) {
	if svg == nil {
		return
	}
	iconHoverMu.Lock()
	iconHoverRegistry[svg] = attr
	iconHoverMu.Unlock()
}

// SettingsPaneEnterTransition glides a newly selected Settings content pane
// smoothly in the direction of left-rail navigation (dir > 0 lifts gently from
// +12px when moving down the menu; dir < 0 glides from -12px when moving up).
// Starting at 0.22 opacity avoids a blank white flash on frame 0 while pairing
// with the left-rail ui.Snappy Magic Move pill and using zero idle CPU once settled.
func SettingsPaneEnterTransition(dir int) s.Attr {
	offsetY := float32(12)
	if dir < 0 {
		offsetY = -12
	} else if dir == 0 {
		offsetY = 6
	}
	return s.Of(
		s.Enter(s.Y(offsetY), s.Opacity(0.22)),
		ui.Animate(&ui.Transition{
			Animation: ui.Snappy,
			Opacity:   true,
			Pose:      true,
		}),
	)
}

// IconHoverAttr returns the registered hover micro-motion for svg, falling back
// to a gentle scale pop for any unregistered interactive icon.
func IconHoverAttr(svg *ui.SVG) s.Attr {
	if svg == nil {
		return s.Attr{}
	}
	iconHoverMu.RLock()
	attr, ok := iconHoverRegistry[svg]
	iconHoverMu.RUnlock()
	if ok {
		return attr
	}
	return IconHoverScale(1.08)
}

// PressScale returns a pressed-state scale attribute. Pair with HoverTransition
// (which already animates Pose) or another Pose transition.
func PressScale(pressedScale float32) s.Attr {
	return s.Pressed(s.Scale(pressedScale))
}

// TactilePress returns a pressed-state scale + 0.5dp micro depression matching
// tactile desktop button physics. Pair with HoverTransition.
func TactilePress(pressedScale float32) s.Attr {
	return s.Pressed(s.Scale(pressedScale), s.Y(0.5))
}

// MatchPillTransition returns a shared-element Magic Move transition for sliding
// active pills/tabs across sibling elements using a unique matchKey type.
// Uses ui.Snappy (matching MyMail's trSegThumb / trNavPill / trSettingsNavPill:
// lively 0.15-bounce spring glide that settles cleanly to 0% idle CPU).
func MatchPillTransition(matchKey any) s.Attr {
	return ui.Animate(&ui.Transition{
		Animation: ui.Snappy,
		Position:  true,
		Size:      true,
		Radius:    true,
		Colors:    true,
		Shadow:    true,
		Match:     matchKey,
	})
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

// BreathingDot renders a circular status dot with a smooth GPU-composited
// breathing animation (synchronized core scale/opacity pulse + soft expanding
// halo ripple). Under MotionReduced, ui.Loop rests at 1.0 where the halo is
// fully transparent and the core rests crisply at full size/opacity.
func BreathingDot(key string, color s.Color, size float32) {
	if size <= 0 {
		size = 6
	}
	loop := ui.Loop(1700*time.Millisecond, ui.Linear)
	ui.Box().Key(key).Style(
		s.Width(size),
		s.Height(size),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.NoShrink(true),
	).Children(func() {
		ui.Box().Key(key+"-halo").PassThrough(true).Style(
			s.Position(s.Absolute),
			s.Width(size),
			s.Height(size),
			s.Radius(RadiusPill),
			s.Background(color),
			ui.LivePose(func() s.Transform {
				t := float64(loop.Get())
				if t >= 0.78 {
					return s.Transform{Scale: 1.0}
				}
				p := t / 0.78
				eased := 1 - (1-p)*(1-p)
				return s.Transform{Scale: float32(1.0 + 1.15*eased)}
			}),
			ui.LiveOpacity(func() float32 {
				t := float64(loop.Get())
				if t <= 0.0 || t >= 0.78 {
					return 0
				}
				if t < 0.10 {
					return float32(0.46 * (t / 0.10))
				}
				p := (t - 0.10) / 0.68
				return float32(0.46 * (1 - p) * (1 - p))
			}),
		)
		ui.Box().Key(key+"-core").PassThrough(true).Style(
			s.Width(size),
			s.Height(size),
			s.Radius(RadiusPill),
			s.Background(color),
			ui.LivePose(func() s.Transform {
				wave := 0.5 * (1 + math.Cos(float64(loop.Get())*2*math.Pi))
				return s.Transform{Scale: float32(0.86 + 0.14*wave)}
			}),
			ui.LiveOpacity(func() float32 {
				wave := 0.5 * (1 + math.Cos(float64(loop.Get())*2*math.Pi))
				return float32(0.62 + 0.38*wave)
			}),
		)
	})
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
		const shimmerSteps = 57 // ~30 mask updates/sec over the 1.9s sweep period
		lastStep := -1
		var stopsBuf [2][9]ui.GradientStop
		bufIdx := 0
		ui.Effect(func() {
			p := phase.Get()
			step := int(p * shimmerSteps)
			if step == lastStep {
				return
			}
			lastStep = step
			bufIdx ^= 1
			stops := stopsBuf[bufIdx][:]
			center := -halfBand + p*(1+2*halfBand)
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

// AnimatedDropdownChevron renders a downward-pointing chevron SVG that smoothly
// flips 0° (closed) <-> 180° (open) on dropdown triggers.
func AnimatedDropdownChevron[B ui.BoolValue](chevronDown *ui.SVG, open B, size float32, color s.Color) ui.Element {
	var rotAttr s.Attr
	switch v := any(open).(type) {
	case bool:
		deg := float32(0)
		if v {
			deg = 180
		}
		rotAttr = s.Rotate(deg)
	case func() bool:
		rotAttr = s.Rotate(func() float32 {
			if v() {
				return 180
			}
			return 0
		})
	case *ui.Signal[bool]:
		rotAttr = s.Rotate(func() float32 {
			if v.Get() {
				return 180
			}
			return 0
		})
	case *ui.Memo[bool]:
		rotAttr = s.Rotate(func() float32 {
			if v.Get() {
				return 180
			}
			return 0
		})
	}
	return ui.Icon(chevronDown).Style(
		s.FontSize(size),
		s.TextColor(color),
		rotAttr,
		ui.Animate(&ui.Transition{Animation: AnimSpring, Pose: true}),
	)
}
