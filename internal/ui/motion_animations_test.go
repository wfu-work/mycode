package mycodeui

import (
	"context"
	"image"
	"os"
	"path/filepath"
	"testing"
	"time"

	"mycode/internal/config"
	"mycode/internal/contract/plugin"
	"mycode/internal/pluginhost"
	"mycode/internal/storage"

	"github.com/egoist/mygo/ui"
)

func TestAppearanceMotionSettingPersistsAndAnimationFlows(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	app, tester := newHeadlessApp(false, "zh-Hans")
	app.PrefsPath = prefsPath
	app.ShowSettings = true
	app.SettingsSection = settingsSecAppearance
	app.Sync()
	tester.Frame()

	// 1. Settings -> Appearance shows the 3-option "动效与过渡" segmented row.
	for _, want := range []string{"动效与过渡", "跟随系统", "完整动效", "减弱动效"} {
		if !tester.HasText(want) {
			t.Fatalf("expected appearance motion control text %q visible, texts=%v", want, tester.Texts())
		}
	}

	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(260 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "motion-settings-appearance-light-zh.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		tester.Advance(260 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "motion-settings-appearance-dark-zh.png"), tester.Image())
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
		tester.Advance(260 * time.Millisecond)
	}

	// 2. Click "减弱动效" -> updates App.MotionMode & persists to preferences.json.
	if err := tester.Click("减弱动效"); err != nil {
		t.Fatalf("click 减弱动效: %v", err)
	}
	tester.Frame()
	if app.MotionMode != config.MotionModeReduced {
		t.Fatalf("expected MotionMode=%d (Reduced), got %d", config.MotionModeReduced, app.MotionMode)
	}
	loaded, err := storage.Load(prefsPath)
	if err != nil {
		t.Fatalf("storage.Load: %v", err)
	}
	if loaded.MotionMode != config.MotionModeReduced {
		t.Fatalf("expected persisted MotionMode=%d, got %d", config.MotionModeReduced, loaded.MotionMode)
	}

	// Switch back to "完整动效" and verify persistence.
	if err := tester.Click("完整动效"); err != nil {
		t.Fatalf("click 完整动效: %v", err)
	}
	tester.Frame()
	if app.MotionMode != config.MotionModeFull {
		t.Fatalf("expected MotionMode=%d (Full), got %d", config.MotionModeFull, app.MotionMode)
	}

	// 3. Plugin Center: spin-once Refresh (+360°) + Magic Move Card/List view mode toggle.
	ctx := context.Background()
	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: t.TempDir(),
		Role:    plugin.RoleDesktop,
	})
	if err != nil {
		t.Fatalf("pluginhost.NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()
	app.AttachPluginManager(mgr)

	app.ShowSettings = false
	app.OpenPluginCenter()
	app.Sync()
	tester.Frame()
	st := app.ensurePluginCenterState()
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(260 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "motion-plugin-center-light-zh.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		tester.Advance(260 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "motion-plugin-center-dark-zh.png"), tester.Image())
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
		tester.Advance(260 * time.Millisecond)
	}
	if err := tester.Click(app.t("plugins.refresh")); err != nil {
		t.Fatalf("click plugins refresh button: %v", err)
	}
	tester.Advance(560 * time.Millisecond)
	if got := st.refreshAngleSig.Peek(); got != 360 {
		t.Fatalf("expected refreshAngleSig=360 after bounded spin click, got %.1f", got)
	}
	if err := tester.Click(app.t("plugins.viewList")); err != nil {
		t.Fatalf("click list view mode toggle: %v", err)
	}
	tester.Advance(240 * time.Millisecond)
	if st.viewModeSig.Peek() != 1 {
		t.Fatalf("expected plugin center viewModeSig=1 after click, got %d", st.viewModeSig.Peek())
	}

	// 4. Composer `/` slash menu opens cleanly with PopoverUpTransition.
	app.ClosePluginCenter()
	app.Sync()
	tester.Frame()
	tab := app.activeTab()
	if tab == nil {
		t.Fatal("expected active tab")
	}
	tab.ComposerInput = "/"
	tab.ensureComposerSig().Set("/")
	app.markChat()
	tester.Frame()
	if !tester.HasText(app.t("chat.slashCommands")) {
		t.Fatalf("expected slash commands popover visible")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(240 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "motion-composer-slash-light-zh.png"), tester.Image())
	}

	// 5. Interactive icon hover micro-animations: sidebar Settings gear (45° + lifted pill)
	// and composer "+" button (90° hover / 45° open).
	tab.ComposerInput = ""
	tab.ensureComposerSig().Set("")
	app.markChat()
	tester.Frame()

	settingsRect, ok := tester.Find(app.t("settings.title"))
	if !ok {
		t.Fatalf("expected sidebar settings button rendered")
	}
	tester.MoveTo(settingsRect.Center())
	tester.Frame()
	tester.Advance(240 * time.Millisecond)
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "icon-hover-settings-light-zh.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		tester.MoveTo(settingsRect.Center())
		tester.Frame()
		tester.Advance(240 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "icon-hover-settings-dark-zh.png"), tester.Image())
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
		tester.Advance(240 * time.Millisecond)
	}

	addCtxRect, ok := tester.Find(app.t("chat.addContext"))
	if !ok {
		t.Fatalf("expected composer + add context button rendered")
	}
	tester.MoveTo(addCtxRect.Center())
	tester.Frame()
	tester.Advance(240 * time.Millisecond)
	if err := tester.Click(app.t("chat.addContext")); err != nil {
		t.Fatalf("click composer + button: %v", err)
	}
	tester.Frame()
	tester.Advance(240 * time.Millisecond)
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "icon-hover-composer-plus-open-light-zh.png"), tester.Image())
	}
}

func cloneRGBAImage(src *image.RGBA) *image.RGBA {
	dst := image.NewRGBA(src.Bounds())
	copy(dst.Pix, src.Pix)
	return dst
}

func countRectPixelDiffs(a, b *image.RGBA, x0, y0, x1, y1 int) int {
	ab := a.Bounds()
	x0 = max(ab.Min.X, x0)
	y0 = max(ab.Min.Y, y0)
	x1 = min(ab.Max.X, x1)
	y1 = min(ab.Max.Y, y1)
	diffs := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			ca := a.RGBAAt(x, y)
			cb := b.RGBAAt(x, y)
			if ca != cb {
				diffs++
			}
		}
	}
	return diffs
}

func TestSettingsTabSwitchAndArcSwitchNoFlicker(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	app := NewApp()
	app.DisableLiveTerminal()
	boolTrue := true
	app.ApplyPreferences(prefsPath, config.Preferences{
		Onboarded:        true,
		Locale:           "zh-Hans",
		ThemeMode:        1,
		MotionMode:       config.MotionModeFull,
		KeepInMenuBar:    &boolTrue,
		PreventSleep:     false,
		ConfirmOnQuit:    false,
		DockBadgeEnabled: &boolTrue,
		NotifyComplete:   true,
		NotifyApproval:   true,
	})
	defer app.Close()

	app.ShowSettings = true
	app.SettingsSection = settingsSecGeneral
	app.Sync()

	tester := ui.NewTester(app.View, 1280, 960)
	tester.Frame()
	tester.Advance(320 * time.Millisecond)

	swLabel := app.t("settings.general.preventSleep")
	swInfo, ok := tester.AccessByRole(ui.RoleButton, swLabel)
	if !ok {
		t.Fatalf("expected switch button %q to be rendered", swLabel)
	}
	swRect := swInfo.Bounds
	if swRect.W < 30 || swRect.W > 38 || swRect.H < 16 || swRect.H > 22 {
		t.Fatalf("expected compact 32x18 desktop switch bounds, got %.1fx%.1f", swRect.W, swRect.H)
	}

	beforeImg := cloneRGBAImage(tester.Image())

	// Hover the OFF switch -> verifies subtle OFF hover tint renders cleanly without touching upper page cards.
	tester.MoveTo(swRect.Center())
	tester.Frame()
	tester.Advance(140 * time.Millisecond)
	hoverImg := cloneRGBAImage(tester.Image())

	// AccessInfo.Bounds is already in window DIPs (= 1:1 with tester.Image() pixels at 1x scale).
	imgB := beforeImg.Bounds()
	swX0 := int(swRect.X) - 8
	swY0 := int(swRect.Y) - 8
	swX1 := int(swRect.X+swRect.W) + 8
	swY1 := int(swRect.Y+swRect.H) + 8

	if hoverDiffs := countRectPixelDiffs(beforeImg, hoverImg, swX0, swY0, swX1, swY1); hoverDiffs == 0 {
		totalDiffs := countRectPixelDiffs(beforeImg, hoverImg, 0, 0, imgB.Dx(), imgB.Dy())
		t.Fatalf("expected OFF switch hover tint to change switch track pixels (swRect=%+v imgB=%+v totalDiffs=%d)", swRect, imgB, totalDiffs)
	}

	// Press and hold -> verifies Arc press-stretch elongation (18 -> 23px) BEFORE release!
	tester.Press(swRect.Center(), 0)
	tester.Frame()
	tester.Advance(80 * time.Millisecond)
	pressedImg := cloneRGBAImage(tester.Image())
	if pressDiffs := countRectPixelDiffs(hoverImg, pressedImg, swX0, swY0, swX1, swY1); pressDiffs == 0 {
		totalDiffs := countRectPixelDiffs(hoverImg, pressedImg, 0, 0, imgB.Dx(), imgB.Dy())
		t.Fatalf("expected Arc press-stretch thumb elongation while pointer held down (totalDiffs=%d)", totalDiffs)
	}
	if app.PreventSleep {
		t.Fatalf("expected PreventSleep to remain false until release")
	}

	// Release to toggle ON -> verify smooth mid-transition travel AND zero page-wide flicker above the switch.
	tester.Release(swRect.Center())
	tester.Frame()
	if !app.PreventSleep {
		t.Fatalf("expected PreventSleep=true immediately after release")
	}
	tester.Advance(45 * time.Millisecond)
	if !tester.Animating() {
		t.Fatalf("expected switch transition to still be actively animating at 45ms")
	}
	midImg := cloneRGBAImage(tester.Image())

	// Upper header + Workspace card region must stay 100% pixel-identical (zero page teardown/flicker).
	if pageFlicker := countRectPixelDiffs(beforeImg, midImg, 270, 0, imgB.Dx()-20, 260); pageFlicker != 0 {
		t.Fatalf("expected zero pixel flicker in upper Settings pane while toggling switch, got %d differing pixels", pageFlicker)
	}

	// Step through 60 frames (~960ms) so critically damped ui.Smooth spring fully reaches rest.
	for range 60 {
		tester.Advance(16 * time.Millisecond)
	}
	settledImg := cloneRGBAImage(tester.Image())
	if tester.Animating() {
		t.Fatalf("expected switch animation to settle cleanly to 0%% idle CPU")
	}

	// Verify the Arc Switch genuinely interpolated across frames instead of remounting pre-toggled.
	if dStart := countRectPixelDiffs(pressedImg, midImg, swX0, swY0, swX1, swY1); dStart == 0 {
		t.Fatalf("expected switch mid-transition frame to differ from pressed frame")
	}
	if dEnd := countRectPixelDiffs(midImg, settledImg, swX0, swY0, swX1, swY1); dEnd == 0 {
		t.Fatalf("expected switch mid-transition frame to differ from settled frame (proving smooth travel instead of instant remount)")
	}

	// Capture Light & Dark General Settings screenshots showing ON & OFF 42x24 Arc switches.
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		tester.MoveTo(ui.Point{X: 10, Y: 10})
		tester.Advance(240 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "settings-switches-general-light-zh.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		tester.Advance(240 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "settings-switches-general-dark-zh.png"), tester.Image())
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
		tester.Advance(240 * time.Millisecond)
	}

	// Toggle the switch OFF again to verify persistent signal round-trip.
	if err := tester.Click(swLabel); err != nil {
		t.Fatalf("second click on switch %q: %v", swLabel, err)
	}
	tester.Advance(320 * time.Millisecond)
	if app.PreventSleep {
		t.Fatalf("expected PreventSleep=false after second toggle")
	}

	// Verify Segmented control toggles back to its initial option cleanly without parent remount.
	if err := tester.Click("zsh"); err != nil {
		t.Fatalf("click zsh segmented option: %v", err)
	}
	tester.Advance(200 * time.Millisecond)
	if app.TerminalShell != "zsh" {
		t.Fatalf("expected TerminalShell=zsh after clicking zsh, got %q", app.TerminalShell)
	}
	if err := tester.Click("bash"); err != nil {
		t.Fatalf("click bash segmented option: %v", err)
	}
	tester.Advance(200 * time.Millisecond)
	if app.TerminalShell != "bash" {
		t.Fatalf("expected TerminalShell=bash after clicking bash, got %q", app.TerminalShell)
	}

	// Verify rapid tab switching updates immediately with zero blank opacity-0 frame.
	tabChecks := []struct {
		navKey     string
		sec        int
		expectText string
	}{
		{"settings.nav.appearance", settingsSecAppearance, app.t("settings.appearance.motion")},
		{"settings.nav.messageNotifications", settingsSecMsgNotify, app.t("settings.msgNotify.dockBadge")},
		{"settings.nav.shortcuts", settingsSecShortcuts, app.t("settings.shortcuts.tabAll")},
		{"settings.nav.agents", settingsSecAgents, app.t("settings.agents.checkUpdates")},
		{"settings.nav.about", settingsSecAbout, app.t("update.checkNow")},
		{"settings.nav.general", settingsSecGeneral, app.t("settings.general.groupWorkspace")},
	}
	for _, tc := range tabChecks {
		navLabel := app.t(tc.navKey)
		if err := tester.Click(navLabel); err != nil {
			t.Fatalf("click settings tab %q: %v", navLabel, err)
		}
		tester.Frame()
		if app.SettingsSection != tc.sec || app.sig.settingsSection.Peek() != tc.sec {
			t.Fatalf("tab %q: expected section %d, got field=%d sig=%d", navLabel, tc.sec, app.SettingsSection, app.sig.settingsSection.Peek())
		}
		if !tester.HasText(tc.expectText) {
			t.Fatalf("tab %q: expected immediate content %q on frame 0 without flicker, texts=%v", navLabel, tc.expectText, tester.Texts())
		}
		if tc.sec == settingsSecMsgNotify && os.Getenv("MYCODE_SCREENSHOT_DIR") != "" {
			tester.Advance(260 * time.Millisecond)
			savePNG(t, filepath.Join(os.Getenv("MYCODE_SCREENSHOT_DIR"), "settings-switches-notify-light-zh.png"), tester.Image())
			app.ThemeMode = 2
			app.Sync()
			tester.Frame()
			tester.Advance(260 * time.Millisecond)
			savePNG(t, filepath.Join(os.Getenv("MYCODE_SCREENSHOT_DIR"), "settings-switches-notify-dark-zh.png"), tester.Image())
			app.ThemeMode = 1
			app.Sync()
			tester.Frame()
			tester.Advance(240 * time.Millisecond)
		}
	}
}

func settleTesterSpring(tester *ui.Tester) {
	for range 75 {
		tester.Advance(16 * time.Millisecond)
	}
}

func TestTabSwitchSnappyMagicMoveAnimation(t *testing.T) {
	ctx := context.Background()
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	app := NewApp()
	app.DisableLiveTerminal()
	app.ApplyPreferences(prefsPath, config.Preferences{
		Onboarded:  true,
		Locale:     "zh-Hans",
		ThemeMode:  1,
		MotionMode: config.MotionModeFull,
	})
	defer app.Close()

	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: t.TempDir(),
		Role:    plugin.RoleDesktop,
	})
	if err != nil {
		t.Fatalf("pluginhost.NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()
	app.AttachPluginManager(mgr)

	// 1. Settings Segmented Control + Left Nav Pill Magic Move (ui.Snappy).
	app.ShowSettings = true
	app.SettingsSection = settingsSecGeneral
	app.Sync()
	tester := ui.NewTester(app.View, 1280, 900)
	tester.Frame()
	settleTesterSpring(tester)

	zshInfo, ok := tester.AccessByRole(ui.RoleButton, "zsh")
	if !ok {
		t.Fatalf("missing zsh segment button")
	}
	fishInfo, ok := tester.AccessByRole(ui.RoleButton, "fish")
	if !ok {
		t.Fatalf("missing fish segment button")
	}
	segX0 := int(zshInfo.Bounds.X) - 6
	segY0 := int(zshInfo.Bounds.Y) - 6
	segX1 := int(fishInfo.Bounds.X+fishInfo.Bounds.W) + 6
	segY1 := int(fishInfo.Bounds.Y+fishInfo.Bounds.H) + 6

	segBefore := cloneRGBAImage(tester.Image())
	if err := tester.Click("fish"); err != nil {
		t.Fatalf("click fish segment: %v", err)
	}
	tester.Frame()
	tester.Advance(55 * time.Millisecond)
	if !tester.Animating() {
		t.Fatalf("expected Segmented thumb to be actively sliding with ui.Snappy at 55ms")
	}
	segMid := cloneRGBAImage(tester.Image())
	settleTesterSpring(tester)
	if tester.Animating() {
		t.Fatalf("expected Segmented ui.Snappy spring to settle to 0%% idle CPU")
	}
	segAfter := cloneRGBAImage(tester.Image())
	if countRectPixelDiffs(segBefore, segMid, segX0, segY0, segX1, segY1) == 0 {
		t.Fatalf("expected Segmented mid-flight frame to differ from initial frame")
	}
	if countRectPixelDiffs(segMid, segAfter, segX0, segY0, segX1, segY1) == 0 {
		t.Fatalf("expected Segmented mid-flight frame to differ from settled frame (genuine sliding thumb)")
	}

	// Settings left-nav Magic Move pill slide (通用 -> 快捷键).
	navBefore := cloneRGBAImage(tester.Image())
	if err := tester.Click(app.t("settings.nav.shortcuts")); err != nil {
		t.Fatalf("click shortcuts nav tab: %v", err)
	}
	tester.Frame()
	tester.Advance(55 * time.Millisecond)
	if !tester.Animating() {
		t.Fatalf("expected Settings NavItem pill to be actively sliding at 55ms")
	}
	navMid := cloneRGBAImage(tester.Image())
	settleTesterSpring(tester)
	if tester.Animating() {
		t.Fatalf("expected Settings NavItem pill to settle to 0%% idle CPU")
	}
	navAfter := cloneRGBAImage(tester.Image())
	if countRectPixelDiffs(navBefore, navMid, 0, 80, 240, 420) == 0 ||
		countRectPixelDiffs(navMid, navAfter, 0, 80, 240, 420) == 0 {
		t.Fatalf("expected Settings left-nav pill to interpolate across mid-flight frames")
	}

	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "tab-slide-settings-shortcuts-light-zh.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		settleTesterSpring(tester)
		savePNG(t, filepath.Join(dir, "tab-slide-settings-shortcuts-dark-zh.png"), tester.Image())
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
		settleTesterSpring(tester)
	}

	// 2. Plugin Center: View Tabs + Catalog Category Tabs stay mounted and slide smoothly.
	app.ShowSettings = false
	app.OpenPluginCenter()
	app.Sync()
	tester.Frame()
	settleTesterSpring(tester)

	st := app.ensurePluginCenterState()
	st.viewTabSig.Set(1) // Catalog view
	tester.Frame()
	settleTesterSpring(tester)

	catAllLabel := app.tf("plugins.catAll", map[string]any{"count": len(app.cachedCatalogPlugins())})
	catUILabel := app.t("plugins.catUI")
	catAllInfo, ok := tester.AccessByRole(ui.RoleButton, catAllLabel)
	if !ok {
		t.Fatalf("missing Plugin Center catalog category %q", catAllLabel)
	}
	catUIInfo, ok := tester.AccessByRole(ui.RoleButton, catUILabel)
	if !ok {
		t.Fatalf("missing Plugin Center catalog category %q", catUILabel)
	}
	catX0 := int(catAllInfo.Bounds.X) - 6
	catY0 := int(catAllInfo.Bounds.Y) - 6
	catX1 := int(catUIInfo.Bounds.X+catUIInfo.Bounds.W) + 6
	catY1 := int(catUIInfo.Bounds.Y+catUIInfo.Bounds.H) + 6

	catBefore := cloneRGBAImage(tester.Image())
	if err := tester.Click(catUILabel); err != nil {
		t.Fatalf("click catalog category %q: %v", catUILabel, err)
	}
	tester.Frame()
	tester.Advance(55 * time.Millisecond)
	if !tester.Animating() {
		t.Fatalf("expected Plugin Center catalog category pill to actively slide at 55ms")
	}
	catMid := cloneRGBAImage(tester.Image())
	settleTesterSpring(tester)
	catAfter := cloneRGBAImage(tester.Image())
	if countRectPixelDiffs(catBefore, catMid, catX0, catY0, catX1, catY1) == 0 ||
		countRectPixelDiffs(catMid, catAfter, catX0, catY0, catX1, catY1) == 0 {
		t.Fatalf("expected Plugin Center catalog category thumb to glide smoothly across frames instead of snapping")
	}

	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "tab-slide-plugin-catalog-light-zh.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		settleTesterSpring(tester)
		savePNG(t, filepath.Join(dir, "tab-slide-plugin-catalog-dark-zh.png"), tester.Image())
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
		settleTesterSpring(tester)
	}

	// 3. Usage Modal: Range & Metric segmented pill switchers glide smoothly with ui.Snappy.
	app.ClosePluginCenter()
	app.OpenUsageModal()
	app.Sync()
	tester.Frame()
	settleTesterSpring(tester)

	r24Info, ok := tester.AccessByRole(ui.RoleButton, app.t("usageModal.range24h"))
	if !ok {
		t.Fatalf("missing Usage Modal range 24h button")
	}
	r90Info, ok := tester.AccessByRole(ui.RoleButton, app.t("usageModal.range90d"))
	if !ok {
		t.Fatalf("missing Usage Modal range 90d button")
	}
	rX0 := int(r24Info.Bounds.X) - 6
	rY0 := int(r24Info.Bounds.Y) - 6
	rX1 := int(r90Info.Bounds.X+r90Info.Bounds.W) + 6
	rY1 := int(r90Info.Bounds.Y+r90Info.Bounds.H) + 6

	rBefore := cloneRGBAImage(tester.Image())
	if err := tester.Click(app.t("usageModal.range90d")); err != nil {
		t.Fatalf("click Usage Modal 90d range tab: %v", err)
	}
	tester.Frame()
	tester.Advance(55 * time.Millisecond)
	rMid := cloneRGBAImage(tester.Image())
	settleTesterSpring(tester)
	rAfter := cloneRGBAImage(tester.Image())
	if countRectPixelDiffs(rBefore, rMid, rX0, rY0, rX1, rY1) == 0 ||
		countRectPixelDiffs(rMid, rAfter, rX0, rY0, rX1, rY1) == 0 {
		t.Fatalf("expected Usage Modal range pill switcher to glide smoothly across mid-flight frames")
	}

	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "tab-slide-usage-modal-light-zh.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		settleTesterSpring(tester)
		savePNG(t, filepath.Join(dir, "tab-slide-usage-modal-dark-zh.png"), tester.Image())
	}
}

func TestSettingsPaneDirectionalSlideAnimation(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	app := NewApp()
	app.DisableLiveTerminal()
	app.ApplyPreferences(prefsPath, config.Preferences{
		Onboarded:  true,
		Locale:     "zh-Hans",
		ThemeMode:  1,
		MotionMode: config.MotionModeFull,
	})
	defer app.Close()

	app.ShowSettings = true
	app.SettingsSection = settingsSecGeneral
	app.Sync()

	tester := ui.NewTester(app.View, 1280, 900)
	tester.Frame()
	settleTesterSpring(tester)

	// Measure pixel motion inside the right Settings content card (excluding left nav rail).
	x0, y0, x1, y1 := 300, 70, 1180, 620

	// 1. Move downward (General -> Appearance): immediate text visibility + smooth mid-flight glide -> crisp settle.
	if err := tester.Click(app.t("settings.nav.appearance")); err != nil {
		t.Fatalf("click Appearance: %v", err)
	}
	tester.Frame()
	if !tester.HasText(app.t("settings.appearance.motion")) {
		t.Fatalf("expected Appearance content immediately visible on frame 0")
	}
	downFrame0 := cloneRGBAImage(tester.Image())
	tester.Advance(45 * time.Millisecond)
	downMid := cloneRGBAImage(tester.Image())
	settleTesterSpring(tester)
	downSettled := cloneRGBAImage(tester.Image())
	tester.Advance(100 * time.Millisecond)
	downIdle := cloneRGBAImage(tester.Image())

	if countRectPixelDiffs(downFrame0, downMid, x0, y0, x1, y1) == 0 ||
		countRectPixelDiffs(downMid, downSettled, x0, y0, x1, y1) == 0 {
		t.Fatalf("expected downward Settings pane switch to glide smoothly across mid-flight frames")
	}
	if d := countRectPixelDiffs(downSettled, downIdle, x0, y0, x1, y1); d != 0 {
		t.Fatalf("expected Settings pane animation to settle cleanly with zero idle repaints, got %d diff pixels", d)
	}

	// 2. Move upward (Appearance -> General): smooth reverse glide -> crisp settle.
	if err := tester.Click(app.t("settings.nav.general")); err != nil {
		t.Fatalf("click General: %v", err)
	}
	tester.Frame()
	if !tester.HasText(app.t("settings.general.groupWorkspace")) {
		t.Fatalf("expected General content immediately visible on frame 0")
	}
	upFrame0 := cloneRGBAImage(tester.Image())
	tester.Advance(45 * time.Millisecond)
	upMid := cloneRGBAImage(tester.Image())
	settleTesterSpring(tester)
	upSettled := cloneRGBAImage(tester.Image())
	if countRectPixelDiffs(upFrame0, upMid, x0, y0, x1, y1) == 0 ||
		countRectPixelDiffs(upMid, upSettled, x0, y0, x1, y1) == 0 {
		t.Fatalf("expected upward Settings pane switch to glide smoothly across mid-flight frames")
	}
}
