package components

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type testMatchKey struct{}

func TestMotionPresetsSwitchMorphButtonAndDropdownChevron(t *testing.T) {
	pal := AdaptivePalette()
	swVal := ui.NewSignal(false)
	openSig := ui.NewSignal(false)
	morphSig := ui.NewSignal(ActionIdle)
	stepVal := ui.NewSignal(14)
	activeTab := ui.NewSignal(0)
	spinAngle := ui.NewSignal(float32(0))
	pctSig := ui.NewSignal(float32(35))
	barH := ui.NewSignal(float32(6))
	motionSig := ui.NewSignal(ui.MotionFull)

	chev, err := ui.ParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="m6 9 6 6 6-6"/></svg>`))
	if err != nil {
		t.Fatalf("ParseSVG chev: %v", err)
	}
	okIcon, err := ui.ParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M20 6 9 17l-5-5"/></svg>`))
	if err != nil {
		t.Fatalf("ParseSVG okIcon: %v", err)
	}

	var toggled []bool
	var morphClicks int

	view := func() {
		c := ui.Current()
		c.SetMotion(motionSig.Get())
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Gap(12), s.Background(pal.Background)).Children(func() {
			Switch(pal, "test-sw", swVal, "Test Switch", func(on bool) {
				toggled = append(toggled, on)
			})

			ui.Dynamic(func() {
				ActionMorphButton(pal, ActionMorphSpec{
					Key:          "test-morph",
					State:        morphSig.Get(),
					Primary:      true,
					IdleIcon:     okIcon,
					SuccessIcon:  okIcon,
					ErrorIcon:    okIcon,
					IdleLabel:    "Run Check",
					PendingLabel: "Checking…",
					SuccessLabel: "Passed",
					ErrorLabel:   "Failed",
					OnClick:      func() { morphClicks++ },
				})
			})

			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				AnimatedDropdownChevron(chev, openSig, 14, pal.TextMuted)
				ui.Icon(okIcon).Style(s.FontSize(14), s.Rotate(spinAngle), SpinOnceTransition)
			})

			ui.Dynamic(func() {
				v := stepVal.Get()
				NumericStepper(pal, "test-step", string(rune('0'+v%10))+" px", "Dec", "Inc", chev, okIcon, v > 10, v < 20,
					func() { stepVal.Set(v - 1) },
					func() { stepVal.Set(v + 1) },
				)
			})

			// Magic Move shared indicator tabs
			ui.Row().Style(s.Gap(4)).Children(func() {
				for idx, lbl := range []string{"Tab A", "Tab B"} {
					i := idx
					isSel := func() bool { return activeTab.Get() == i }
					ui.ButtonBase().Key("mtab-"+lbl).Label(lbl).Style(s.Padding(4, 10), s.Radius(8)).OnClick(func() {
						activeTab.Set(i)
					}).Children(func() {
						ui.Show(isSel, func() {
							ui.Box().Key("mtab-pill").PassThrough(true).Style(
								s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
								s.Radius(8), s.Background(pal.SurfaceActive),
								MatchPillTransition(testMatchKey{}),
							)
						})
						ui.Text(lbl).Style(s.FontSize(12), s.TextColor(pal.Text))
					})
				}
			})

			// Progress bar + live waveform bar + expandable panel + page enter
			ui.Box().Style(s.Width(200), s.Height(6), s.Radius(RadiusPill), s.Background(pal.SurfaceMuted)).Children(func() {
				ui.Box().Style(s.Width(func() s.Length { return s.Percent(pctSig.Get()) }), s.Height(s.Fill), s.Background(pal.PrimaryBg), ProgressTransition)
			})
			ui.Box().Style(s.Width(3), s.Height(func() s.Length { return s.Px(barH.Get()) }), s.Background(pal.Danger), WaveformBarTransition)

			ui.Show(openSig, func() {
				ui.Column().Key("exp-panel").Style(s.Padding(8), s.Background(pal.SurfaceMuted), ExpandPanelTransition).Children(func() {
					ui.Text("Expanded Body").Style(s.FontSize(12), s.TextColor(pal.Text))
				})
			})
			ui.Column().Key("page-enter-box").Style(PageEnterTransition).Children(func() {
				ui.Text("Page Content").Style(s.FontSize(12), s.TextColor(pal.Text))
			})
		})
	}

	tester := ui.NewTester(view, 520, 400)
	tester.Frame()

	// 1. Arc press-stretch switch toggles cleanly on click and settles.
	if err := tester.Click("Test Switch"); err != nil {
		t.Fatalf("click Test Switch: %v", err)
	}
	tester.Advance(240 * time.Millisecond)
	if !swVal.Peek() || len(toggled) != 1 || !toggled[0] {
		t.Fatalf("expected switch toggled true, val=%v toggled=%v", swVal.Peek(), toggled)
	}

	// 2. ActionMorphButton accepts clicks in Idle, ignores clicks while Pending, and updates labels.
	if err := tester.Click("Run Check"); err != nil {
		t.Fatalf("click Run Check: %v", err)
	}
	if morphClicks != 1 {
		t.Fatalf("expected morphClicks=1, got %d", morphClicks)
	}
	morphSig.Set(ActionPending)
	tester.Frame()
	if !tester.HasText("Checking…") {
		t.Fatalf("expected Checking… label in ActionPending state")
	}
	_ = tester.Click("Checking…")
	if morphClicks != 1 {
		t.Fatalf("expected Pending morph button to ignore clicks, got %d", morphClicks)
	}
	morphSig.Set(ActionSuccess)
	tester.Frame()
	if !tester.HasText("Passed") {
		t.Fatalf("expected Passed label in ActionSuccess state")
	}

	// 3. Magic Move tab, dropdown expand, progress, spin, waveform settle cleanly under MotionFull & MotionReduced.
	if err := tester.Click("Tab B"); err != nil {
		t.Fatalf("click Tab B: %v", err)
	}
	openSig.Set(true)
	spinAngle.Set(360)
	pctSig.Set(80)
	barH.Set(14)
	tester.Frame()
	tester.Advance(600 * time.Millisecond)
	if !tester.HasText("Expanded Body") {
		t.Fatalf("expected Expanded Body visible")
	}

	motionSig.Set(ui.MotionReduced)
	openSig.Set(false)
	tester.Frame()
	tester.Advance(200 * time.Millisecond)
	if tester.HasText("Expanded Body") {
		t.Fatalf("expected Expanded Body removed after collapse")
	}
}

func TestIconHoverMotionRegistryAndNestedGroupHover(t *testing.T) {
	gear, err := ui.ParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><circle cx="12" cy="12" r="4"/></svg>`))
	if err != nil {
		t.Fatalf("ParseSVG gear: %v", err)
	}
	RegisterIconHoverMotion(gear, IconHoverRotate(45, 1.06))
	if IconHoverAttr(gear) == (s.Attr{}) {
		t.Fatalf("expected registered IconHoverAttr for gear")
	}

	pal := AdaptivePalette()
	clicked := false
	view := func() {
		ui.Row().Group().Key("outer-row").Style(s.Padding(12), s.Gap(8), s.Background(pal.Background)).Children(func() {
			ui.Text("Row Title").Style(s.FontSize(12), s.TextColor(pal.Text))
			IconButton(pal, "Gear Action", gear, false).
				Style(s.Opacity(0), s.GroupHover(s.Opacity(1)), s.Hover(s.Opacity(1))).
				OnClick(func() { clicked = true })
		})
	}
	tester := ui.NewTester(view, 320, 120)
	tester.Frame()

	btnRect, ok := tester.Find("Gear Action")
	if !ok {
		t.Fatalf("expected Gear Action IconButton rendered")
	}
	// Moving pointer onto the nested IconButton must keep it interactive and clickable.
	tester.MoveTo(btnRect.Center())
	tester.Frame()
	tester.Advance(240 * time.Millisecond)
	if err := tester.Click("Gear Action"); err != nil {
		t.Fatalf("click nested Group IconButton: %v", err)
	}
	if !clicked {
		t.Fatalf("expected Gear Action OnClick fired")
	}
}
