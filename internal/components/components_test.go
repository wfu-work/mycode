package components

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func checkCleanSignals(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("static effects: %v", se)
	}
	if ow := tt.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("owned writes: %v", ow)
	}
}

func TestSegmentedAndButtons(t *testing.T) {
	selected := ui.NewSignal(0)
	primaryClicks := 0
	secondaryClicks := 0
	chipRemoved := ui.NewSignal(false)

	pal := NewPalette(false)
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(UITheme(pal))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Gap(12)).Children(func() {
			Segmented(pal, selected, false, "Unified", "Split")
			PrimaryButton(pal, "Confirm", nil).OnClick(func() { primaryClicks++ })
			SecondaryButton(pal, "Cancel", nil).OnClick(func() { secondaryClicks++ })
			ui.Show(func() bool { return !chipRemoved.Get() }, func() {
				RemovableChip(pal, "chip-1", "@file.go", nil).OnClick(func() { chipRemoved.Set(true) })
			})
		})
	}, 480, 320)

	if err := tester.Click("Split"); err != nil {
		t.Fatalf("click Split: %v", err)
	}
	if selected.Peek() != 1 {
		t.Fatalf("expected selected 1, got %d", selected.Peek())
	}

	if err := tester.Click("Confirm"); err != nil {
		t.Fatalf("click Confirm: %v", err)
	}
	if primaryClicks != 1 {
		t.Fatalf("expected 1 primary click, got %d", primaryClicks)
	}

	if err := tester.Click("Cancel"); err != nil {
		t.Fatalf("click Cancel: %v", err)
	}
	if secondaryClicks != 1 {
		t.Fatalf("expected 1 secondary click, got %d", secondaryClicks)
	}

	if err := tester.Click("Remove @file.go"); err != nil {
		t.Fatalf("click removable chip: %v", err)
	}
	if !chipRemoved.Peek() {
		t.Fatalf("expected chipRemoved true")
	}
	checkCleanSignals(t, tester)
}

func TestMenuSubmenuAndColorSwatches(t *testing.T) {
	subOpen := ui.NewSignal(false)
	colorIdx := ui.NewSignal(0)
	swatches := []Swatch{
		{Name: "None", Color: s.Transparent},
		{Name: "Blue", Color: s.Hex("#3B82F6")},
		{Name: "Green", Color: s.Hex("#22C55E")},
	}
	pal := NewPalette(true)

	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(UITheme(pal))
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.Background)).Children(func() {
			MenuCard(pal, "m", 16, 16, 220, 100).Children(func() {
				MenuSubmenuTrigger(pal, "sub", nil, nil, "More options", subOpen)
				MenuDivider(pal)
				ColorSwatches(pal, "Color", swatches, colorIdx.Get, nil, func(picked int) {
					colorIdx.Set(picked)
				})
			})
		})
	}, 480, 320)

	if err := tester.Click("More options"); err != nil {
		t.Fatalf("click submenu trigger: %v", err)
	}
	if !subOpen.Peek() {
		t.Fatalf("expected submenu open")
	}

	if err := tester.Click("Color Green"); err != nil {
		t.Fatalf("click green swatch: %v", err)
	}
	if colorIdx.Peek() != 2 {
		t.Fatalf("expected colorIdx 2, got %d", colorIdx.Peek())
	}
	checkCleanSignals(t, tester)
}

func TestClampPosition(t *testing.T) {
	bounds := ui.Rect{W: 800, H: 600}
	x, y := ClampPosition(750, 520, 240, 300, 12, bounds)
	if x != 548 || y != 288 {
		t.Fatalf("expected clamped (548, 288), got (%v, %v)", x, y)
	}
}

func TestEmbeddedInterFontRegistered(t *testing.T) {
	found := false
	for _, f := range ui.FontFamilies() {
		if f.Name == "Inter" && f.Registered {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected embedded Inter font family to be registered")
	}
	th := UITheme(NewPalette(false))
	if th.Font != UIFont {
		t.Fatalf("expected UITheme.Font=%q, got %q", UIFont, th.Font)
	}
}

func TestComposeFontStackAndPaletteFonts(t *testing.T) {
	if got := ComposeFontStack("", UIFont); got != UIFont {
		t.Fatalf("ComposeFontStack empty = %q, want %q", got, UIFont)
	}
	if got := ComposeFontStack("   ", MonoFont); got != MonoFont {
		t.Fatalf("ComposeFontStack whitespace = %q, want %q", got, MonoFont)
	}
	if got := ComposeFontStack("Georgia", UIFont); got != "Georgia, "+UIFont {
		t.Fatalf("ComposeFontStack custom = %q, want %q", got, "Georgia, "+UIFont)
	}
	// Avoid duplicating fallback when the caller passes an already-composed stack.
	if got := ComposeFontStack(UIFont, UIFont); got != UIFont {
		t.Fatalf("ComposeFontStack idempotent = %q, want %q", got, UIFont)
	}

	pal := NewPalette(false)
	pal.UIFont = ComposeFontStack("Georgia", UIFont)
	pal.MonoFont = ComposeFontStack("JetBrains Mono", MonoFont)
	if pal.EffectiveUIFont() != "Georgia, "+UIFont {
		t.Fatalf("EffectiveUIFont = %q", pal.EffectiveUIFont())
	}
	if pal.EffectiveMonoFont() != "JetBrains Mono, "+MonoFont {
		t.Fatalf("EffectiveMonoFont = %q", pal.EffectiveMonoFont())
	}
	if th := UITheme(pal); th.Font != pal.EffectiveUIFont() {
		t.Fatalf("UITheme.Font = %q, want %q", th.Font, pal.EffectiveUIFont())
	}

	// Zero-value Palette safely falls back to package defaults.
	var zero Palette
	if zero.EffectiveUIFont() != UIFont || zero.EffectiveMonoFont() != MonoFont {
		t.Fatalf("zero Palette fallbacks broken: ui=%q mono=%q", zero.EffectiveUIFont(), zero.EffectiveMonoFont())
	}
}

func TestSwitchAndNavItem(t *testing.T) {
	enabled := ui.NewSignal(false)
	activeNav := ui.NewSignal("general")
	pal := NewPalette(false)

	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(UITheme(pal))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Gap(10)).Children(func() {
			NavItem(pal, "nav-gen", nil, "General", func() bool { return activeNav.Get() == "general" }).
				OnClick(func() { activeNav.Set("general") })
			NavItem(pal, "nav-app", nil, "Appearance", func() bool { return activeNav.Get() == "appearance" }).
				OnClick(func() { activeNav.Set("appearance") })
			SettingRow(pal, "Enable alerts", "Notify when an agent pauses.", func() {
				Switch(pal, "sw-alerts", enabled, "Toggle alerts")
			})
		})
	}, 520, 320)

	if err := tester.Click("Appearance"); err != nil {
		t.Fatalf("click nav Appearance: %v", err)
	}
	if activeNav.Peek() != "appearance" {
		t.Fatalf("expected activeNav appearance, got %q", activeNav.Peek())
	}

	if err := tester.Click("Toggle alerts"); err != nil {
		t.Fatalf("click switch: %v", err)
	}
	if !enabled.Peek() {
		t.Fatalf("expected switch toggled true")
	}
	// Advance frames across spring animation to verify smooth settling without panics.
	tester.Advance(60 * time.Millisecond)
	tester.Advance(250 * time.Millisecond)
	checkCleanSignals(t, tester)
}

func TestSearchInputClearButton(t *testing.T) {
	query := ui.NewSignal("rate-limit")
	pal := NewPalette(false)

	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(UITheme(pal))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16)).Children(func() {
			SearchInput(pal, query, "Search...", nil)
		})
	}, 420, 140)

	if err := tester.Click("Clear search"); err != nil {
		t.Fatalf("click Clear search: %v", err)
	}
	if query.Peek() != "" {
		t.Fatalf("expected query cleared, got %q", query.Peek())
	}
	if err := tester.Click("Clear search"); err == nil {
		t.Fatalf("expected Clear search button hidden when query is empty")
	}
	checkCleanSignals(t, tester)
}

func TestSegmentedAndNavItemSlidingThumbNeverOccludesText(t *testing.T) {
	selected := ui.NewSignal(0)
	activeNav := ui.NewSignal("General")
	pal := NewPalette(false)

	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(UITheme(pal))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.Stage), s.Padding(16), s.Gap(16)).Children(func() {
			Segmented(pal, selected, true, "All", "Waiting", "Running")
			ui.Column().Style(s.Width(200), s.Gap(4)).Children(func() {
				for _, name := range []string{"General", "Appearance", "Agents"} {
					n := name
					NavItem(pal, "nav-"+n, nil, n, func() bool { return activeNav.Get() == n }).
						OnClick(func() { activeNav.Set(n) })
				}
			})
		})
	}, 360, 260)

	// Measure contrast against the track so antialiased muted labels count
	// across rasterizers, while the thumb's surface and shadow stay above it.
	inkThreshold := (int(pal.TextMuted.R) + int(pal.SurfaceMuted.R)) / 2
	assertHasVisibleDarkText := func(label, phase string) {
		t.Helper()
		r, ok := tester.Find(label)
		if !ok {
			t.Fatalf("%s: could not find %q", phase, label)
		}
		img := tester.Image()
		darkPixels := 0
		x0 := max(img.Bounds().Min.X, int(r.X)+3)
		x1 := min(img.Bounds().Max.X, int(r.X+r.W)-3)
		y0 := max(img.Bounds().Min.Y, int(r.Y)+3)
		y1 := min(img.Bounds().Max.Y, int(r.Y+r.H)-3)
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				px := img.RGBAAt(x, y)
				if (int(px.R)+int(px.G)+int(px.B))/3 < inkThreshold {
					darkPixels++
				}
			}
		}
		if darkPixels < 8 {
			t.Fatalf("%s: label %q appears occluded (only %d dark text pixels inside %+v)", phase, label, darkPixels, r)
		}
	}

	assertHasVisibleDarkText("All", "initial")
	assertHasVisibleDarkText("General", "initial")

	if err := tester.Click("Waiting"); err != nil {
		t.Fatalf("click Waiting: %v", err)
	}
	tester.Advance(60 * time.Millisecond)
	assertHasVisibleDarkText("All", "seg-mid-flight")
	assertHasVisibleDarkText("Waiting", "seg-mid-flight")

	tester.Advance(300 * time.Millisecond)
	assertHasVisibleDarkText("Waiting", "seg-settled-waiting")

	if err := tester.Click("All"); err != nil {
		t.Fatalf("click All: %v", err)
	}
	tester.Advance(300 * time.Millisecond)
	assertHasVisibleDarkText("All", "seg-settled-back-all")

	if err := tester.Click("Agents"); err != nil {
		t.Fatalf("click Agents: %v", err)
	}
	tester.Advance(60 * time.Millisecond)
	assertHasVisibleDarkText("General", "nav-mid-flight")
	assertHasVisibleDarkText("Appearance", "nav-mid-flight")
	assertHasVisibleDarkText("Agents", "nav-mid-flight")

	tester.Advance(300 * time.Millisecond)
	assertHasVisibleDarkText("Agents", "nav-settled-agents")
	checkCleanSignals(t, tester)
}

func TestTextShimmerSweepsHighlightAcrossFrames(t *testing.T) {
	pal := NewPalette(true)
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(UITheme(pal))
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.Background), s.Padding(16)).Children(func() {
			TextShimmer(pal, "run_command go test ./internal/...", true, 12, 400)
		})
	}, 420, 64)

	tester.Advance(250 * time.Millisecond)
	imgA := tester.Image()
	tester.Advance(700 * time.Millisecond)
	imgB := tester.Image()

	diffPixels := 0
	b := imgA.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if imgA.At(x, y) != imgB.At(x, y) {
				diffPixels++
			}
		}
	}
	if diffPixels < 20 {
		t.Fatalf("expected TextShimmer gradient sweep to animate glyph brightness across frames, got only %d changed pixels", diffPixels)
	}
	checkCleanSignals(t, tester)
}

func TestMenuItemPreservesShortcutWidth(t *testing.T) {
	for _, dark := range []bool{false, true} {
		pal := NewPalette(dark)
		width := func(label string) float32 {
			tt := ui.NewTester(func() {
				ui.Current().SetTheme(UITheme(pal))
				ui.Column().Style(s.Width(240)).Children(func() {
					MenuItem(pal, "sample", nil, label, "Ctrl+Shift+T", nil)
				})
			}, 240, 80)
			r, ok := tt.Find("Ctrl+Shift+T")
			if !ok {
				t.Fatal("missing shortcut")
			}
			return r.W
		}
		want := width("Short")
		if got := width("A very long example menu label that must truncate"); got != want {
			t.Errorf("shortcut width shrank from %v to %v", want, got)
		}
	}
}

func TestDesignSystemTypographyAndPaletteTokens(t *testing.T) {
	if UIFont != "system-ui" {
		t.Fatalf("UIFont = %q, want %q", UIFont, "system-ui")
	}
	if WeightRegular != s.Regular || WeightMedium != s.Medium || WeightSemibold != s.Semibold {
		t.Fatalf("unexpected weight triad: regular=%v medium=%v semibold=%v", WeightRegular, WeightMedium, WeightSemibold)
	}
	if TrackingBody != 0 || TrackingHeading != -0.15 {
		t.Fatalf("unexpected tracking tokens: body=%v heading=%v", TrackingBody, TrackingHeading)
	}
	for _, tc := range []struct {
		in, want string
	}{
		{"zh-Hans", "zh-Hans"},
		{"zh-Hant", "zh-Hant"},
		{"zh-TW", "zh-Hant"},
		{"ja", "ja"},
		{"ko", "ko"},
		{"de", "de"},
		{"es", "es"},
		{"fr", "fr"},
		{"en", "en"},
		{"", "en"},
	} {
		if got := UILangTag(tc.in); got != tc.want {
			t.Fatalf("UILangTag(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	for _, dark := range []bool{false, true} {
		pal := NewPalette(dark)
		if !pal.IconMuted.IsSet() {
			t.Fatalf("NewPalette(dark=%v).IconMuted must be set", dark)
		}
	}
}

func TestGroupedSettingsNoticeAndSteppers(t *testing.T) {
	pal := NewPalette(false)
	swOn := false
	segVal := 0
	appliedVal := ""
	stepVal := 13
	textSig := ui.NewSignal("initial")

	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(UITheme(pal))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12), s.Gap(10)).Children(func() {
			MetricStrip(pal, "kpi", []MetricCard{
				{Key: "m1", Bg: pal.SuccessBg, Fg: pal.Success, Label: "Status", Value: "Active", Sub: "3/3"},
			})
			NoticeBanner(pal, "banner-1", NoticeWarning, nil, "Conflict detected", "Choose action", s.Color{}, func() {
				PrimaryButton(pal, "Resolve", nil)
			})
			NoticeCard(pal, "card-1", NoticeInfo, func() {
				KeycapRow(pal, []string{"⌘", "K"}, true, false)
				CopyButton(pal, "cp-subtle", "Copy", "Copied", nil, nil, false, CopyButtonSubtle)
				CopyButton(pal, "cp-outline", "Copy JSON", "Copied", nil, nil, true, CopyButtonOutlined)
				CopyIconButton(pal, "cp-icon", "Copy command", nil, nil, true)
			})
			GroupedSettings(pal, "grp-1", "System", "", func(g *SettingGroup) {
				g.SwitchRow("sw-1", "Background", "Keep running", swOn, func(on bool) { swOn = on })
				g.SegmentedRow("Recovery", "Restart behavior", segVal, func(v int) { segVal = v }, "Prompt", "Auto", "Off")
				g.TextApplyRow("in-1", "apply-1", "Custom", "Command", textSig, "cmd", 160, "Apply", func(v string) { appliedVal = v })
				g.Row("Font size", "Scale", func() {
					NumericStepper(pal, "fs", "13 px", "Decrease", "Increase", nil, nil, true, true,
						func() { stepVal-- }, func() { stepVal++ })
				})
			})
		})
	}, 640, 560)

	if err := tester.Click("Auto"); err != nil {
		t.Fatalf("click Auto segment: %v", err)
	}
	if segVal != 1 {
		t.Fatalf("expected segVal=1, got %d", segVal)
	}
	if err := tester.Click("Apply"); err != nil {
		t.Fatalf("click Apply: %v", err)
	}
	if appliedVal != "initial" {
		t.Fatalf("expected appliedVal=initial, got %q", appliedVal)
	}
	if err := tester.Click("Increase"); err != nil {
		t.Fatalf("click Increase: %v", err)
	}
	if stepVal != 14 {
		t.Fatalf("expected stepVal=14, got %d", stepVal)
	}
	if !tester.HasText("Conflict detected") || !tester.HasText("⌘") {
		t.Fatal("expected NoticeBanner and KeycapRow rendered")
	}
	checkCleanSignals(t, tester)
}

func TestCircularSpinnerAnimationAndBounds(t *testing.T) {
	pal := NewPalette(false)
	var spinEl ui.Element
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(UITheme(pal))
		ui.Row().Style(s.Padding(12), s.Gap(8), s.Align(s.Center)).Children(func() {
			spinEl = Spinner(13.5, pal.IconMuted).Label("Loading thread")
			StatusPill(pal.SurfaceMuted, pal.TextMuted, nil, true, "Running")
		})
	}, 320, 120)

	tester.Frame()
	bounds := spinEl.Bounds()
	if bounds.W != 13.5 || bounds.H != 13.5 {
		t.Fatalf("expected 13.5x13.5 spinner bounds, got %.1fx%.1f", bounds.W, bounds.H)
	}
	// Advance across multiple frames to verify continuous circular arc painting without signal churn.
	tester.Advance(100 * time.Millisecond)
	tester.Advance(380 * time.Millisecond)
	tester.Advance(760 * time.Millisecond)
	checkCleanSignals(t, tester)

	// Verify variable-length breathing sweep expands and contracts smoothly with zero seam across cycles.
	_, s0, e0 := spinnerFrameState(0, false)
	_, sMid, eMid := spinnerFrameState(spinnerCycleMs*0.5, false)
	_, sEnd, eEnd := spinnerFrameState(spinnerCycleMs-0.01, false)
	len0, lenMid, lenEnd := e0-s0, eMid-sMid, eEnd-sEnd
	if !(len0 < 0.12 && lenMid > 0.70 && lenEnd < 0.12) {
		t.Fatalf("expected breathing arc sweep (short->long->short), got lengths %.3f -> %.3f -> %.3f", len0, lenMid, lenEnd)
	}
	rotBefore, sb, eb := spinnerFrameState(spinnerCycleMs-0.001, false)
	rotAfter, sa, ea := spinnerFrameState(spinnerCycleMs+0.001, false)
	normDeg := func(d float32) float32 {
		for d < 0 {
			d += 360
		}
		for d >= 360 {
			d -= 360
		}
		return d
	}
	angDiff := func(a, b float32) float32 {
		d := normDeg(a) - normDeg(b)
		if d < -180 {
			d += 360
		}
		if d > 180 {
			d -= 360
		}
		if d < 0 {
			d = -d
		}
		return d
	}
	if d := angDiff(rotBefore+sb*360, rotAfter+sa*360); d > 0.5 {
		t.Fatalf("tail seam across cycle boundary: delta=%.3f deg", d)
	}
	if d := angDiff(rotBefore+eb*360, rotAfter+ea*360); d > 0.5 {
		t.Fatalf("head seam across cycle boundary: delta=%.3f deg", d)
	}
}

func TestLiveScrollToBottomAnimations(t *testing.T) {
	pal := NewPalette(false)
	arrowSVG, err := ui.ParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M12 5v14M19 12l-7 7-7-7"/></svg>`))
	if err != nil {
		t.Fatal(err)
	}
	dyRest, opRest := liveScrollArrowFrame(liveScrollArrowPeriodMs*0.8, false)
	dyPeak, opPeak := liveScrollArrowFrame(liveScrollArrowPeriodMs*0.31, false)
	if !(dyPeak > dyRest+2.0 && opPeak > opRest) {
		t.Fatalf("expected live scroll arrow downward bounce, got rest=(%.2f,%.2f) peak=(%.2f,%.2f)", dyRest, opRest, dyPeak, opPeak)
	}
	if dyRM, opRM := liveScrollArrowFrame(liveScrollArrowPeriodMs*0.31, true); dyRM != 0 || opRM != 1 {
		t.Fatalf("expected static arrow under ReduceMotion, got (%.2f,%.2f)", dyRM, opRM)
	}
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(UITheme(pal))
		ui.Box().Style(s.Padding(12)).Children(func() {
			btn := ui.ButtonBase().Style(
				s.Padding(5, 12),
				s.Radius(RadiusPill),
				s.Background(pal.Surface),
				s.Gap(6),
				s.Align(s.Center),
			).Label("Scroll to bottom")
			btn.Children(func() {
				LivePillBorderSheen("test-sheen", pal.Link)
				LiveScrollDownIcon(arrowSVG, 12, pal.Link)
				TextShimmer(pal, "Scroll to bottom", false, 11.5, int(WeightMedium))
				BreathingDot("test-dot", pal.Link, 5)
			})
		})
	}, 260, 80)
	tester.Frame()
	tester.Advance(250 * time.Millisecond)
	tester.Advance(650 * time.Millisecond)
	checkCleanSignals(t, tester)
}
