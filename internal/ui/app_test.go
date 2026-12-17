package mycodeui

import (
	"context"
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"mycode/internal/agent"
	"mycode/internal/components"
	"mycode/internal/config"
	"mycode/internal/i18n"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func newHeadlessApp(dark bool, locale string) (*App, *ui.Tester) {
	app := NewApp()
	app.DisableLiveTerminal()
	if dark {
		app.ThemeMode = 2
	} else {
		app.ThemeMode = 1
	}
	tester := ui.NewTester(app.View, 1320, 840)
	if locale != "" {
		tester.SetLocale(locale)
	}
	return app, tester
}

func frameUntil(t *testing.T, tester *ui.Tester, description string, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", description)
		}
		if tester.FrameRequested() {
			tester.Frame()
		} else {
			runtime.Gosched()
		}
	}
}

func TestRunOnUIAppliesCallbacksDuringFrame(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	posted := make(chan struct{})
	go func() {
		app.runOnUI(func() { app.ThemeMode = 2 })
		close(posted)
	}()
	<-posted

	if app.ThemeMode != 1 {
		t.Fatal("background callback changed app state before the tester frame")
	}
	tester.Frame()
	if app.ThemeMode != 2 || app.sig.themeMode.Peek() != 2 {
		t.Fatal("tester frame did not apply the callback and synchronize its signals")
	}
}

func TestInitialMultiTabRenderLightAndDark(t *testing.T) {
	for _, tc := range []struct {
		name   string
		dark   bool
		locale string
	}{
		{name: "light-en", dark: false, locale: "en"},
		{name: "dark-en", dark: true, locale: "en"},
		{name: "light-zh", dark: false, locale: "zh-Hans"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, tc.locale)
			if len(app.Panes) != 1 || len(app.Panes[0].Tabs) != 2 {
				t.Fatalf("expected 1 pane with 2 seeded tabs, got %d panes", len(app.Panes))
			}
			img := tester.Image()
			if img == nil || img.Bounds().Dx() != 1320 || img.Bounds().Dy() != 840 {
				t.Fatalf("unexpected frame bounds: %v", img)
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "mycode-i18n-"+tc.name+".png"), img)
			}
		})
	}
}

func TestLiveLanguageToggle(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")

	// Top-right bar no longer hosts language/theme quick controls; switching
	// language lives in Settings -> General -> Language.
	if err := tester.Click("Settings"); err != nil {
		t.Fatalf("open Settings: %v", err)
	}
	if !app.ShowSettings {
		t.Fatalf("expected ShowSettings true after clicking Settings")
	}

	if err := tester.Click("Language System (English)"); err != nil {
		t.Fatalf("click Language System (English): %v", err)
	}
	if !app.LangPicker.Open {
		t.Fatalf("expected LangPicker.Open true after clicking Language dropdown")
	}
	tester.Advance(260 * time.Millisecond)
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-lang-picker-en.png"), tester.Image())
	}

	if err := tester.Click("简体中文"); err != nil {
		t.Fatalf("pick 简体中文 from language popover: %v", err)
	}
	if app.LocaleOverride != "zh-Hans" || app.LangPicker.Open {
		t.Fatalf("expected LocaleOverride zh-Hans and picker closed, got locale=%q open=%v", app.LocaleOverride, app.LangPicker.Open)
	}

	// Now labels are in Chinese: open popover again and switch to Japanese.
	if err := tester.Click(app.t("settings.general.language") + " 简体中文"); err != nil {
		t.Fatalf("click Chinese language trigger: %v", err)
	}
	if err := tester.Click("日本語"); err != nil {
		t.Fatalf("pick 日本語 from language popover: %v", err)
	}
	if app.LocaleOverride != "ja" {
		t.Fatalf("expected LocaleOverride ja, got %q", app.LocaleOverride)
	}

	// Now labels are in Japanese: switch back to English.
	if err := tester.Click(app.t("settings.general.language") + " 日本語"); err != nil {
		t.Fatalf("click Japanese language trigger: %v", err)
	}
	if err := tester.Click("English"); err != nil {
		t.Fatalf("pick English from language popover: %v", err)
	}
	if app.LocaleOverride != "en" {
		t.Fatalf("expected LocaleOverride en, got %q", app.LocaleOverride)
	}
}

func TestMultiTabOpenSwitchAndClose(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")

	// Single-session top header hides inactive tabs and the legacy top-bar "+" button.
	if _, found := tester.Find("Tab Fix concurrent JWT refresh race condition"); found {
		t.Fatal("expected inactive tab to be omitted from the single-session top header")
	}
	if _, found := tester.Find("New tab"); found {
		t.Fatal("expected legacy top-bar New tab (+) button to be removed")
	}
	if _, found := tester.Find("Tab Add rate limiting to the public API"); !found {
		t.Fatal("expected active session title in top header")
	}

	// Switch session from the sidebar -> top header updates to the newly selected thread.
	if err := tester.Click("Fix concurrent JWT refresh race condition"); err != nil {
		t.Fatalf("click second session in sidebar: %v", err)
	}
	if app.Panes[0].ActiveTab != 1 || app.ActiveThreadID != "th-2" {
		t.Fatalf("expected active tab 1 (th-2), got tab=%d thread=%q", app.Panes[0].ActiveTab, app.ActiveThreadID)
	}
	if _, found := tester.Find("Tab Fix concurrent JWT refresh race condition"); !found {
		t.Fatal("expected top header to display newly selected session")
	}

	// Clicking sidebar New Chat opens a blank session, and repeated clicks reuse it instead of piling up duplicates.
	if err := tester.Click("New Chat"); err != nil {
		t.Fatalf("click sidebar New Chat: %v", err)
	}
	if len(app.Panes[0].Tabs) != 3 || app.activeTab().ThreadID != "" {
		t.Fatalf("expected 3 tabs with active blank tab, got %d tabs (thread=%q)", len(app.Panes[0].Tabs), app.activeTab().ThreadID)
	}
	if err := tester.Click("New Chat"); err != nil {
		t.Fatalf("second click sidebar New Chat: %v", err)
	}
	if len(app.Panes[0].Tabs) != 3 {
		t.Fatalf("expected repeated New Chat clicks to reuse untouched blank tab, got %d tabs", len(app.Panes[0].Tabs))
	}

	app.closeTab(app.Panes[0], app.Panes[0].ActiveTab)
	tester.Frame()
	if len(app.Panes[0].Tabs) != 2 {
		t.Fatalf("expected 2 tabs after closing blank tab, got %d", len(app.Panes[0].Tabs))
	}
}

func TestSwitchToLongChat(t *testing.T) {
	app := NewApp()
	app.DisableLiveTerminal()
	app.ThemeMode = 1
	pane := app.focusedPane()
	pane.Tabs[0].CustomTitle = "Short chat"
	if shortThread := app.threadByID(pane.Tabs[0].ThreadID); shortThread != nil {
		shortThread.Title = "Short chat"
	}
	longTab := pane.Tabs[1]
	longTab.CustomTitle = "Long chat"
	thread := app.threadByID(longTab.ThreadID)
	thread.Title = "Long chat"
	thread.Messages = nil
	for i := range 60 {
		thread.Messages = append(thread.Messages, &Message{
			ID:   app.nextID("msg"),
			Text: fmt.Sprintf("Message %d\n\n", i) + strings.Repeat("- Synthetic **result** with `code`\n", 8+i%5),
		})
	}
	approval := &ApprovalCard{ID: "synthetic-approval", Headline: "Confirm synthetic action", State: ApprovalPending}
	thread.Messages[0].Approvals = []*ApprovalCard{approval}
	tester := ui.NewTester(app.View, 1320, 840)

	before := tester.Stats().Made
	if err := tester.Click("Long chat"); err != nil {
		t.Fatal(err)
	}
	if _, ok := tester.Find("Message 59"); !ok {
		t.Fatal("latest message missing after switching to long chat")
	}
	scroll := longTab.chatScroll()
	if scroll.MaxY() <= 0 || scroll.Y() < scroll.MaxY()-1 {
		t.Fatalf("expected long chat to open at the bottom, Y=%v MaxY=%v", scroll.Y(), scroll.MaxY())
	}
	if made := tester.Stats().Made - before; made > 1200 {
		t.Errorf("switching to long chat made %d UI nodes, want at most 1200", made)
	} else {
		t.Logf("switching to long chat made %d UI nodes", made)
	}

	scroll.ScrollTo(0, 0)
	tester.Frame()
	if err := tester.Click("Short chat"); err != nil {
		t.Fatal(err)
	}
	if err := tester.Click("Long chat"); err != nil {
		t.Fatal(err)
	}
	if _, ok := tester.Find("Message 0"); !ok || scroll.Y() > 1 {
		t.Fatalf("expected to return to the start of long chat, Y=%v", scroll.Y())
	}
	if err := tester.Click("Scroll to bottom"); err != nil {
		t.Fatal(err)
	}
	tester.Key(ui.Cmd, ui.KeyEnter)
	if approval.State != ApprovalApproved {
		t.Fatal("approval shortcut stopped working when its message left the viewport")
	}
}

func TestSplitChatSideBySide(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{name: "light", dark: false},
		{name: "dark", dark: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, "en")

			for _, lbl := range []string{"More actions", "Split", "Split right"} {
				if err := tester.Click(lbl); err != nil {
					t.Fatalf("click %s: %v", lbl, err)
				}
				tester.Frame()
			}
			if len(app.Panes) != 2 {
				t.Fatalf("expected 2 split panes, got %d", len(app.Panes))
			}

			if err := tester.Click("Close split"); err != nil {
				t.Fatalf("close split pane: %v", err)
			}
			if len(app.Panes) != 1 {
				t.Fatalf("expected split pane to collapse to 1 pane, got %d", len(app.Panes))
			}
		})
	}
}

func TestInlineBlocksAndTerminalTray(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	th := app.activeThread()
	if th == nil || len(th.Messages) < 2 {
		t.Fatalf("expected seeded messages")
	}
	assistant := th.Messages[1]

	// Chat threads open scrolled to the latest message at bottom; scroll to top to interact with the first turn's reasoning block.
	app.activeTab().chatScroll().ScrollTo(0, 0)
	tester.Frame()

	// Expand the unified "Completed in 4s" work-log, then expand the nested "Reasoning" item inside the vertical rail.
	if err := tester.Click("Completed in 4s"); err != nil {
		t.Fatalf("click Completed in 4s toggle: %v", err)
	}
	if !assistant.WorkOpen {
		t.Fatalf("expected work-log expanded after clicking Completed in 4s")
	}
	if err := tester.Click("Reasoning"); err != nil {
		t.Fatalf("click nested Reasoning item: %v", err)
	}
	if !assistant.Reasoning.Open {
		t.Fatalf("expected reasoning block open")
	}

	// Scroll back to bottom so the changed-files card below the expanded work-log is visible.
	app.activeTab().ForceScrollBottom = true
	app.Sync()
	tester.Frame()
	if err := tester.Click("internal/api/"); err != nil {
		t.Fatalf("click routes.go changed-files row: %v", err)
	}
	if assistant.InlineDiff.Active != 1 || !app.ShowDiff || app.ActiveFileIdx != 1 {
		t.Fatalf("expected changed-files row 1 selected and Diff panel open, got active=%d show=%v idx=%d", assistant.InlineDiff.Active, app.ShowDiff, app.ActiveFileIdx)
	}

	if err := tester.Click("Terminal"); err != nil {
		t.Fatalf("click Terminal tray button: %v", err)
	}
	if !app.activeTab().ShowTray {
		t.Fatalf("expected active tab ShowTray true")
	}
}

func TestNewWorktreeInTabAndSend(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")

	if err := tester.Click("新对话"); err != nil {
		t.Fatalf("click sidebar 新对话 button: %v", err)
	}
	if app.activeTab().ThreadID != "" {
		t.Fatalf("expected blank tab active")
	}

	if err := tester.Click("重构支付回调验签逻辑并补齐单测"); err != nil {
		t.Fatalf("click suggestion card: %v", err)
	}
	if err := tester.Click("开始对话"); err != nil {
		t.Fatalf("click 开始对话: %v", err)
	}
	if app.activeTab().ThreadID == "" {
		t.Fatalf("expected new thread bound to tab")
	}
	if len(app.Threads) != 4 {
		t.Fatalf("expected 4 threads after creation, got %d", len(app.Threads))
	}
}

func TestQuoteAndSendMessageInTab(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	before := len(app.activeThread().Messages)

	if err := tester.Click("Add context"); err != nil {
		t.Fatalf("click Add context button: %v", err)
	}
	if err := tester.Click("Git diff"); err != nil {
		t.Fatalf("click Git diff in context menu: %v", err)
	}
	if got := app.activeTab().QuotedRefs; len(got) != 1 || got[0] != "git-diff" {
		t.Fatalf("expected quoted ref git-diff, got %v", got)
	}

	app.activeTab().ComposerInput = "Add timeout fallback"
	if err := tester.Click("Send"); err != nil {
		t.Fatalf("click Send: %v", err)
	}
	if got := len(app.activeThread().Messages); got != before+2 {
		t.Fatalf("expected %d messages after send, got %d", before+2, got)
	}
}

func TestTabContextMenuAndSubmenuBothLocales(t *testing.T) {
	for _, tc := range []struct {
		name      string
		locale    string
		splitLbl  string
		splitDown string
	}{
		{name: "zh-Hans", locale: "zh-Hans", splitLbl: "将标签页移至拆分", splitDown: "移至拆分 下"},
		{name: "en", locale: "en", splitLbl: "Move tab to split", splitDown: "Move to split Down"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(false, tc.locale)

			if err := tester.RightClick("Tab Add rate limiting to the public API"); err != nil {
				t.Fatalf("right-click tab: %v", err)
			}
			if !app.TabMenu.Open {
				t.Fatalf("expected TabMenu open after right-click")
			}

			if err := tester.Click(tc.splitLbl); err != nil {
				t.Fatalf("click split submenu trigger: %v", err)
			}
			if !app.TabMenu.ShowSplitSubmenu {
				t.Fatalf("expected split submenu open")
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				tester.Advance(260 * time.Millisecond)
				savePNG(t, filepath.Join(dir, "mycode-ctxmenu-"+tc.name+".png"), tester.Image())
			}

			if err := tester.Click(tc.splitDown); err != nil {
				t.Fatalf("click split down: %v", err)
			}
			if len(app.Panes) != 2 || !app.chatLayout.vertical {
				t.Fatalf("expected 2 vertical split panes, got panes=%d vertical=%v", len(app.Panes), app.chatLayout.vertical)
			}
		})
	}
}

func TestTabContextMenuPinColorCopyRenameCloseOthers(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")

	if err := tester.RightClick("Tab Add rate limiting to the public API"); err != nil {
		t.Fatalf("right-click tab for color: %v", err)
	}
	firstSw, ok1 := tester.Find("标签颜色 无颜色")
	lastSw, ok2 := tester.Find("标签颜色 青色")
	if !ok1 || !ok2 {
		t.Fatalf("expected first and last color swatches in tab context menu")
	}
	if span := (lastSw.X + lastSw.W) - firstSw.X; span > tabMenuWidth-24 {
		t.Fatalf("color swatches overflow tab menu width %.1f (span=%.1f)", tabMenuWidth, span)
	}
	if err := tester.Click("标签颜色 蓝色"); err != nil {
		t.Fatalf("click blue swatch: %v", err)
	}
	if app.Panes[0].Tabs[0].ColorIdx != 1 {
		t.Fatalf("expected ColorIdx 1 (blue), got %d", app.Panes[0].Tabs[0].ColorIdx)
	}

	app.openThreadInPane(app.Panes[0], "th-2")
	tester.Frame()
	if err := tester.RightClick("Tab Fix concurrent JWT refresh race condition"); err != nil {
		t.Fatalf("right-click second tab for pin: %v", err)
	}
	if err := tester.Click("固定标签"); err != nil {
		t.Fatalf("click pin: %v", err)
	}
	if !app.Panes[0].Tabs[0].Pinned || app.Panes[0].Tabs[0].ThreadID != "th-2" {
		t.Fatalf("expected pinned th-2 at index 0, got pinned=%v id=%q", app.Panes[0].Tabs[0].Pinned, app.Panes[0].Tabs[0].ThreadID)
	}

	if err := tester.RightClick("Tab Fix concurrent JWT refresh race condition"); err != nil {
		t.Fatalf("right-click for copy id: %v", err)
	}
	if err := tester.Click("复制标签页 ID"); err != nil {
		t.Fatalf("click copy id: %v", err)
	}

	app.openThreadInPane(app.Panes[0], "th-1")
	tester.Frame()
	if err := tester.RightClick("Tab Add rate limiting to the public API"); err != nil {
		t.Fatalf("right-click for rename: %v", err)
	}
	if err := tester.Click("更改标题"); err != nil {
		t.Fatalf("click rename: %v", err)
	}
	if !app.RenameTab.Open {
		t.Fatalf("expected rename modal open")
	}
	app.RenameTab.Draft = "限流改造"
	app.Sync()
	if err := tester.Click("保存"); err != nil {
		t.Fatalf("click save rename: %v", err)
	}
	if got := app.tabTitle("zh-Hans", app.Panes[0].Tabs[1]); got != "限流改造" {
		t.Fatalf("expected renamed title 限流改造, got %q", got)
	}

	app.openBlankTab(app.Panes[0])
	app.openThreadInPane(app.Panes[0], "th-1")
	tester.Frame()
	if err := tester.RightClick("Tab 限流改造"); err != nil {
		t.Fatalf("right-click renamed tab: %v", err)
	}
	if err := tester.Click("关闭其他"); err != nil {
		t.Fatalf("click close others: %v", err)
	}
	if len(app.Panes[0].Tabs) != 2 {
		t.Fatalf("expected 2 tabs remaining (pinned + kept), got %d", len(app.Panes[0].Tabs))
	}
}

func TestFirstLaunchOnboardingFlow(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "mycode", "preferences.json")
	prefs, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("load default prefs: %v", err)
	}

	app := NewApp()
	app.DisableLiveTerminal()
	t.Cleanup(app.Close)
	app.ThemeMode = 1
	app.ApplyPreferences(prefsPath, prefs)

	if !app.ShowOnboarding || app.OnboardingStep != 0 || app.LocaleOverride != "" {
		t.Fatalf("expected initial onboarding step 0 with follow-system locale, got show=%v step=%d locale=%q", app.ShowOnboarding, app.OnboardingStep, app.LocaleOverride)
	}

	tester := ui.NewTester(app.View, 1320, 840)
	tester.SetLocale("zh-Hans")

	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-onboarding-step1-zh.png"), tester.Image())
	}

	// Switch explicitly to Japanese and English on Step 1 and verify live UI update.
	if err := tester.Click("日本語"); err != nil {
		t.Fatalf("click 日本語 option: %v", err)
	}
	if app.LocaleOverride != "ja" {
		t.Fatalf("expected LocaleOverride ja, got %q", app.LocaleOverride)
	}
	if err := tester.Click("English"); err != nil {
		t.Fatalf("click English option: %v", err)
	}
	if app.LocaleOverride != "en" {
		t.Fatalf("expected LocaleOverride en, got %q", app.LocaleOverride)
	}

	// Switch back to Follow System (default) before advancing.
	if err := tester.Click("Follow System"); err != nil {
		t.Fatalf("click Follow System: %v", err)
	}
	if app.LocaleOverride != "" {
		t.Fatalf("expected LocaleOverride empty (follow system), got %q", app.LocaleOverride)
	}

	// Advance to Step 2 (Agent multi-select).
	if err := tester.Click("继续"); err != nil {
		t.Fatalf("click 继续: %v", err)
	}
	if app.OnboardingStep != 1 {
		t.Fatalf("expected OnboardingStep 1, got %d", app.OnboardingStep)
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-onboarding-step2-zh.png"), tester.Image())
		app.ThemeMode = 2
		_ = tester.Click("Codex") // toggle off Codex to show partial multi-select in dark mode
		savePNG(t, filepath.Join(dir, "mycode-onboarding-step2-dark.png"), tester.Image())
	} else {
		if err := tester.Click("Codex"); err != nil {
			t.Fatalf("toggle Codex off: %v", err)
		}
	}

	// Remaining Core Top-3 agents (Claude + Antigravity) stay enabled after toggling off Codex.
	if app.EnabledAgents[ProviderCodex] || !app.EnabledAgents[ProviderClaude] || !app.EnabledAgents[ProviderAntigravity] {
		t.Fatalf("unexpected enabled agents map: %+v", app.EnabledAgents)
	}

	// Finish onboarding and verify workspace opens + preferences persisted.
	if err := tester.Click("进入 MyCode (2)"); err != nil {
		t.Fatalf("click 进入 MyCode (2): %v", err)
	}
	if app.ShowOnboarding {
		t.Fatalf("expected ShowOnboarding false after completion")
	}
	if got := len(app.enabledModels()); got != 2 {
		t.Fatalf("expected 2 enabled models, got %d", got)
	}

	saved, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("reload saved prefs: %v", err)
	}
	if !saved.Onboarded || saved.Locale != "" || len(saved.EnabledAgents) != 2 {
		t.Fatalf("unexpected persisted prefs: %+v", saved)
	}
}

func TestSettingsPageNavigationAndPersistence(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "mycode", "preferences.json")
	app, tester := newHeadlessApp(false, "en")
	app.PrefsPath = prefsPath
	initialEnabled := app.enabledAgentCount()

	// Open Settings from sidebar footer gear button.
	if err := tester.Click("Settings"); err != nil {
		t.Fatalf("click Settings button: %v", err)
	}
	if !app.ShowSettings {
		t.Fatalf("expected ShowSettings true")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-settings-light-en.png"), tester.Image())
	}

	// Switch to Appearance section and select Dark theme.
	if err := tester.Click("Appearance"); err != nil {
		t.Fatalf("click Appearance nav item: %v", err)
	}
	if err := tester.Click("Dark"); err != nil {
		t.Fatalf("click Dark theme segment: %v", err)
	}
	if app.ThemeMode != 2 {
		t.Fatalf("expected ThemeMode 2 (Dark), got %d", app.ThemeMode)
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(260 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-settings-dark-en.png"), tester.Image())
	}

	// Switch to Agents section and toggle Codex off.
	if err := tester.Click("Agents"); err != nil {
		t.Fatalf("click Agents nav item: %v", err)
	}
	if app.SettingsSection != settingsSecAgents {
		t.Fatalf("expected SettingsSection Agents, got %d", app.SettingsSection)
	}
	if err := tester.Click("Toggle Codex"); err != nil {
		t.Fatalf("toggle Codex switch: %v", err)
	}
	if app.EnabledAgents[ProviderCodex] {
		t.Fatalf("expected Codex disabled after switch click")
	}

	// Verify persisted preferences on disk.
	saved, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("load persisted settings: %v", err)
	}
	if saved.ThemeMode != 2 || len(saved.EnabledAgents) != initialEnabled-1 {
		t.Fatalf("unexpected saved settings: %+v", saved)
	}

	// Switch to Chinese via the Settings language dropdown and render screenshots.
	if err := tester.Click("General"); err != nil {
		t.Fatalf("click General nav: %v", err)
	}
	if err := tester.Click("Language System (English)"); err != nil {
		t.Fatalf("open Settings language dropdown: %v", err)
	}
	tester.Advance(260 * time.Millisecond)
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-settings-lang-picker.png"), tester.Image())
	}
	if err := tester.Click("简体中文"); err != nil {
		t.Fatalf("click 简体中文 option: %v", err)
	}
	if err := tester.Click("外观"); err != nil {
		t.Fatalf("click 外观 nav: %v", err)
	}
	app.ThemeMode = 1
	if err := tester.Click("浅色"); err != nil {
		t.Fatalf("click 浅色 to re-render: %v", err)
	}
	tester.Advance(260 * time.Millisecond)
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-settings-light-zh.png"), tester.Image())
	}

	// Return to workspace via Back button.
	if err := tester.Click("返回"); err != nil {
		t.Fatalf("click 返回: %v", err)
	}
	if app.ShowSettings {
		t.Fatalf("expected ShowSettings false after clicking Back")
	}
}

func TestSettingsAgentAvailability(t *testing.T) {
	mockCLIPath(t, ProviderCodex)
	app, tester := newHeadlessApp(false, "en")
	app.EnabledAgents[ProviderClaude] = false
	app.RefreshCLIStatus()
	app.OpenSettings()
	app.SettingsSection = settingsSecAgents
	app.Sync()
	tester.Frame()
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(260 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-settings-agent-availability-light.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		tester.Advance(260 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-settings-agent-availability-dark.png"), tester.Image())
	}

	for _, tc := range []struct {
		label    string
		provider Provider
		enabled  bool
	}{
		{"Toggle Claude", ProviderClaude, false},
		{"Toggle Antigravity", ProviderAntigravity, true},
	} {
		toggle, ok := tester.Find(tc.label)
		if !ok {
			t.Fatalf("expected switch %q to be shown", tc.label)
		}
		tester.ClickAt(ui.Point{X: toggle.X + toggle.W/2, Y: toggle.Y + toggle.H/2})
		if app.EnabledAgents[tc.provider] != tc.enabled {
			t.Fatalf("clicking a missing Agent changed the %s preference", tc.provider)
		}
	}
	if err := tester.Click("Toggle Codex"); err != nil {
		t.Fatalf("click the last available Agent switch: %v", err)
	}
	if !app.EnabledAgents[ProviderCodex] {
		t.Fatal("expected the last available Agent to remain enabled")
	}

	mockCLIPath(t, ProviderCodex, ProviderClaude)
	if err := tester.Click("Re-detect"); err != nil {
		t.Fatalf("re-detect Agent CLIs: %v", err)
	}
	tester.SetLocale("zh-Hans")
	if err := tester.Click("切换 Claude 启用状态"); err != nil {
		t.Fatalf("toggle Claude after detection: %v", err)
	}
	if !app.EnabledAgents[ProviderClaude] {
		t.Fatal("expected to enable Claude after detection")
	}
}

type mockAgentRunner struct {
	mu       sync.Mutex
	requests []agent.RunRequest
	doneCh   chan struct{}
}

func (m *mockAgentRunner) Start(_ context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	m.mu.Lock()
	m.requests = append(m.requests, req)
	turn := len(m.requests)
	m.mu.Unlock()

	done := make(chan struct{})
	go func() {
		defer close(done)
		onEvent(agent.Event{Kind: agent.EventSession, SessionID: "mock-session-77"})
		onEvent(agent.Event{Kind: agent.EventThinking, Text: "Reviewing repository files."})
		onEvent(agent.Event{Kind: agent.EventToolStart, ToolID: "t1", ToolKind: "edit", ToolLabel: "Edit hello.go"})
		if req.WorktreePath != "" {
			_ = os.WriteFile(filepath.Join(req.WorktreePath, "hello.go"), []byte("package demo\n\nconst Updated = true\n"), 0o644)
		}
		onEvent(agent.Event{Kind: agent.EventToolEnd, ToolID: "t1", ToolDetail: "Updated hello.go"})
		if turn == 1 {
			onEvent(agent.Event{Kind: agent.EventText, Text: "Implemented initial task."})
		} else {
			onEvent(agent.Event{Kind: agent.EventText, Text: "Applied follow-up in resumed session."})
		}
		onEvent(agent.Event{Kind: agent.EventDone})
		if m.doneCh != nil {
			select {
			case m.doneCh <- struct{}{}:
			default:
			}
		}
	}()
	return &agent.RunHandle{}, nil
}

func TestRealRepoWorktreeAndStreamingAgentSession(t *testing.T) {
	repoDir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=MyCode Test",
			"GIT_AUTHOR_EMAIL=test@mycode.local",
			"GIT_COMMITTER_NAME=MyCode Test",
			"GIT_COMMITTER_EMAIL=test@mycode.local",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repoDir, "hello.go"), []byte("package demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "hello.go")
	runGit("commit", "-m", "init")

	runner := &mockAgentRunner{doneCh: make(chan struct{}, 4)}
	app := NewApp()
	app.DisableLiveTerminal()
	t.Cleanup(app.Close)
	app.ThemeMode = 1
	app.Runner = runner
	app.WorktreeRoot = t.TempDir()
	app.CLIStatus = map[agent.Provider]agent.CLIStatus{
		agent.ProviderClaude:      {Provider: agent.ProviderClaude, Binary: "claude", Installed: true},
		agent.ProviderCodex:       {Provider: agent.ProviderCodex, Binary: "codex", Installed: true},
		agent.ProviderAntigravity: {Provider: agent.ProviderAntigravity, Binary: "agy", Installed: false},
	}

	repo, err := app.AddLocalRepo(repoDir)
	if err != nil {
		t.Fatalf("AddLocalRepo failed: %v", err)
	}
	if repo.IsDemo || len(app.Repos) != 1 {
		t.Fatalf("expected demo repos replaced by 1 real repo, got %+v", app.Repos)
	}

	tester := ui.NewTester(app.View, 1320, 840)
	tester.SetLocale("en")

	// Pick Plan permission mode from Claude's native permission popover.
	if err := tester.Click("Auto ▾"); err != nil {
		t.Fatalf("open permission popover: %v", err)
	}
	if err := tester.Click("Plan"); err != nil {
		t.Fatalf("select Plan mode: %v", err)
	}

	// Start a new project session directly on the real repo with Plan permission mode.
	tab := app.activeTab()
	tab.NewPrompt = "Add hello constant"
	if err := tester.Click("Start chat"); err != nil {
		t.Fatalf("click Start chat: %v", err)
	}

	frameUntil(t, tester, "first mock agent turn", func() bool { return len(runner.doneCh) > 0 })
	<-runner.doneCh
	tester.Frame()

	th := app.activeThread()
	if th == nil || th.IsDemo {
		t.Fatalf("expected real thread active, got %+v", th)
	}
	if th.SessionID != "mock-session-77" {
		t.Fatalf("expected captured SessionID mock-session-77, got %q", th.SessionID)
	}
	if th.Status != StatusReady {
		t.Fatalf("expected StatusReady after turn completion, got %v", th.Status)
	}
	if len(th.Messages) < 2 || th.Messages[1].Tools == nil || countRealTools(th.Messages[1].Tools) != 1 {
		t.Fatalf("expected 1 streamed tool call in assistant message, got %+v", th.Messages)
	}

	// Send follow-up message and verify session ID & permission mode are forwarded.
	tab.ComposerInput = "Now add unit test"
	// Re-render frame after async EventDone switched Stop back to Send.
	tester.SetLocale("en")
	if err := tester.Click("Send"); err != nil {
		t.Fatalf("click Send follow-up: %v", err)
	}

	frameUntil(t, tester, "second mock agent turn", func() bool { return len(runner.doneCh) > 0 })
	<-runner.doneCh
	tester.Frame()

	runner.mu.Lock()
	reqs := append([]agent.RunRequest(nil), runner.requests...)
	runner.mu.Unlock()
	if len(reqs) != 2 {
		t.Fatalf("expected 2 runner requests, got %d", len(reqs))
	}
	if reqs[0].Mode != agent.ModePlan {
		t.Fatalf("expected ModePlan on turn 1, got %v", reqs[0].Mode)
	}
	if reqs[1].SessionID != "mock-session-77" {
		t.Fatalf("expected resumed SessionID mock-session-77 on turn 2, got %q", reqs[1].SessionID)
	}

	// Render updated workspace and Settings -> Agents with CLI status badges.
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		// Trigger a fresh frame after async turn completion.
		tester.SetLocale("en")
		savePNG(t, filepath.Join(dir, "mycode-live-agent-en.png"), tester.Image())
		_ = tester.Click("Settings")
		_ = tester.Click("Agents")
		savePNG(t, filepath.Join(dir, "mycode-settings-agents-cli.png"), tester.Image())
	}
}

func TestTerminalSessionHookBindsToItsLaunch(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	th := app.activeThread()
	th.agentTermToken = "mock-current-launch"
	for _, incoming := range []struct {
		threadID string
		token    string
		session  string
		want     string
	}{
		{"mock-other-thread", "mock-current-launch", "mock-wrong-thread", ""},
		{th.ID, "mock-stale-launch", "mock-stale-session", ""},
		{th.ID, th.agentTermToken, "mock-terminal-session", "mock-terminal-session"},
		{th.ID, th.agentTermToken, "", "mock-terminal-session"},
	} {
		app.handleHookEvent(agent.HookEvent{
			ThreadID: incoming.threadID, EventName: "Stop",
			SessionID: incoming.session, SessionToken: incoming.token,
		})
		tester.Frame()
		if th.SessionID != incoming.want {
			t.Fatalf("session ID = %q, want %q", th.SessionID, incoming.want)
		}
	}
	app.ensureAgentTUI(th, true)
	if !strings.Contains(th.AgentTermCmd, "--resume mock-terminal-session") {
		t.Fatalf("expected restart to reuse terminal session, got %q", th.AgentTermCmd)
	}
}

func TestTerminalCanLinkSessionIDForResume(t *testing.T) {
	for _, dark := range []bool{false, true} {
		app, tester := newHeadlessApp(dark, "en")
		th := app.activeThread()
		th.SessionID = ""
		if err := tester.Click("TUI"); err != nil {
			t.Fatal(err)
		}
		if err := tester.Click("Link session"); err != nil {
			t.Fatal(err)
		}
		tester.Advance(260 * time.Millisecond)
		if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
			theme := "light"
			if dark {
				theme = "dark"
			}
			savePNG(t, filepath.Join(dir, "mycode-terminal-link-"+theme+".png"), tester.Image())
		}
		tester.Type("ses_synthetic")
		tester.Key(0, ui.KeyEnter)
		if th.SessionID != "ses_synthetic" {
			t.Fatalf("linked session ID = %q", th.SessionID)
		}
		if err := tester.Click("Restart"); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(th.AgentTermCmd, "--resume ses_synthetic") {
			t.Fatalf("restart did not use the linked session: %q", th.AgentTermCmd)
		}
	}
}

func TestTUIWaitsForChatSession(t *testing.T) {
	mockCLIPath(t, ProviderClaude)
	for _, tc := range []struct {
		name, locale     string
		background, back bool
	}{
		{"foreground", "en", false, false},
		{"background", "zh-Hans", true, false},
		{"cancel switch", "en", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.background, tc.locale)
			th := app.activeThread()
			msg := &Message{ID: "mock-response", ThinkingLive: true, Text: "Synthetic response"}
			th.Messages = []*Message{{ID: "mock-input", Text: "Synthetic request", IsUser: true}, msg}
			th.Status, th.runningMessage = StatusRunning, msg
			cancelled := false
			handle := agent.NewRunHandle(func() { cancelled = true }, make(chan struct{}))
			th.RunHandle = handle
			if tc.background {
				th.background = &backgroundRun{}
			}
			commands := make(chan string, 3)
			app.openAgentTerminal = func(_ string, command, _ []string) (*terminal.Terminal, error) {
				commands <- strings.Join(command, " ")
				return nil, fmt.Errorf("mock PTY")
			}
			app.Sync()
			tester.Frame()
			if err := tester.Click("TUI"); err != nil {
				t.Fatal(err)
			}

			if cancelled || th.RunHandle != handle || !msg.ThinkingLive || th.cancelTUIStart != nil || len(commands) != 0 {
				t.Fatalf("switch interrupted chat or launched early: cancelled=%v commands=%d", cancelled, len(commands))
			}
			if !tester.HasText(app.t("chat.tuiWaiting")) || !tester.HasText(app.t("chat.stop")) {
				t.Fatal("pending switch should keep chat controls visible")
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" && !tc.back {
				tester.Advance(300 * time.Millisecond)
				savePNG(t, filepath.Join(dir, "mycode-tui-wait-"+tc.locale+".png"), tester.Image())
			}
			if tc.back {
				if err := tester.Click("Chat"); err != nil {
					t.Fatal(err)
				}
			}
			app.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventSession, SessionID: "mock-final-session"}, nil, false)
			app.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventTurnCompleted}, nil, false)
			tester.Frame()

			if th.cancelTUIStart != nil || len(commands) != 0 {
				t.Fatal("terminal launched before the final event")
			}
			done := agent.Event{Kind: agent.EventDone}
			if tc.background {
				app.finishBackgroundRun(th, msg, th.background, turnDiffBaseline{}, done)
			} else {
				app.applyAgentEvent(th, msg, done, nil, false)
			}
			tester.Frame()
			if tc.back {
				if th.cancelTUIStart != nil || len(commands) != 0 || app.activeTab().ViewMode != 0 {
					t.Fatal("returning to chat did not cancel the pending switch")
				}
				return
			}
			frameUntil(t, tester, "resume after chat", func() bool { return th.AgentTermErr != "" })
			if len(commands) != 1 || !strings.Contains(<-commands, "--resume mock-final-session") {
				t.Fatalf("expected one resume after completion, got %q", th.AgentTermCmd)
			}
		})
	}
}

func TestTUIWaitsForQueuedTurns(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	runner := make(streamRunner, 2)
	app.Runner = runner
	th, tab := app.activeThread(), app.activeTab()
	th.IsDemo, th.Workspace, th.WorktreePath = false, WorkspaceQuick, ""
	th.Messages = nil
	th.AgentTermCmd = "stale preview"
	app.sendOrQueuePrompt(tab, th, "First prompt", nil, nil)
	app.sendOrQueuePrompt(tab, th, "Queued prompt", nil, nil)
	app.Sync()
	tester.Frame()
	frameUntil(t, tester, "first turn", func() bool { return len(runner) > 0 })
	first := <-runner
	if err := tester.Click("TUI"); err != nil {
		t.Fatal(err)
	}
	first(agent.Event{Kind: agent.EventSession, SessionID: "mock-first"})
	first(agent.Event{Kind: agent.EventDone})
	frameUntil(t, tester, "queued turn", func() bool { return len(runner) > 0 })
	if th.AgentTermCmd != "" || !tester.HasText(app.t("chat.tuiWaiting")) {
		t.Fatal("TUI took over between queued turns")
	}
	second := <-runner
	second(agent.Event{Kind: agent.EventSession, SessionID: "mock-second"})
	second(agent.Event{Kind: agent.EventDone})
	tester.Frame()
	if !strings.Contains(th.AgentTermCmd, "--resume mock-second") {
		t.Fatalf("expected the final session after queued turns, got %q", th.AgentTermCmd)
	}
}

func TestTUIRequiresSessionForChatHistory(t *testing.T) {
	mockCLIPath(t, ProviderCodex)
	for _, link := range []bool{true, false} {
		app, tester := newHeadlessApp(!link, "en")
		th := app.activeThread()
		th.IsDemo, th.Provider, th.Workspace = false, ProviderCodex, WorkspaceQuick
		th.Status, th.WorktreePath, th.RepoID = StatusReady, "", ""
		th.Messages = []*Message{{ID: "mock-input", IsUser: true, Text: "Synthetic request"}}
		commands := make(chan string, 2)
		app.openAgentTerminal = func(_ string, command, _ []string) (*terminal.Terminal, error) {
			commands <- strings.Join(command, " ")
			return nil, fmt.Errorf("mock PTY")
		}
		app.Sync()
		tester.Frame()
		if err := tester.Click("TUI"); err != nil {
			t.Fatal(err)
		}
		if th.cancelTUIStart != nil || len(commands) != 0 || !tester.HasText(app.t("chat.tuiMissingSession")) {
			t.Fatal("existing chat started a fresh terminal without a session ID")
		}
		if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
			if !link {
				tester.SetLocale("zh-Hans")
			}
			tester.Advance(300 * time.Millisecond)
			savePNG(t, filepath.Join(dir, "mycode-tui-missing-"+app.lang()+".png"), tester.Image())
		}
		if link {
			if err := tester.Click("Link session"); err != nil {
				t.Fatal(err)
			}
			tester.Advance(260 * time.Millisecond)
			tester.Type("mock-session")
			tester.Key(0, ui.KeyEnter)
		} else if err := tester.Click(app.t("chat.tuiNewSession")); err != nil {
			t.Fatal(err)
		}
		frameUntil(t, tester, "chosen terminal launch", func() bool { return th.AgentTermErr != "" })
		if len(commands) != 1 {
			t.Fatalf("expected one launch, got %d", len(commands))
		}
		cmd := <-commands
		if strings.Contains(cmd, " resume ") != link || strings.Contains(cmd, "mock-session") != link {
			t.Fatalf("unexpected command after session choice: %q", cmd)
		}
	}
}

func TestTUIWaitsForStoppedChatToExit(t *testing.T) {
	mockCLIPath(t, ProviderClaude)
	synctest.Test(t, func(t *testing.T) {
		app := NewApp()
		app.DisableLiveTerminal()
		th := app.activeThread()
		th.SessionID = "mock-stopping"
		done := make(chan struct{})
		th.RunHandle = agent.NewRunHandle(nil, done)
		launches := 0
		app.openAgentTerminal = func(string, []string, []string) (*terminal.Terminal, error) {
			launches++
			return nil, fmt.Errorf("mock PTY")
		}
		app.stopThreadRun(th, nil)
		app.ensureAgentTUI(th, false)
		synctest.Wait()
		if launches != 0 {
			t.Fatal("terminal resumed a session still owned by the stopped chat")
		}
		app.ensureAgentTUI(th, true)
		close(done)
		synctest.Wait()
		if launches != 1 {
			t.Fatalf("expected a single resume after exit, got %d", launches)
		}
	})
}

func TestTUIDoesNotResumeParentOfPendingFork(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	parent := app.activeThread()
	parent.SessionID = "mock-parent"
	fork := app.forkThreadToNewTab(app.focusedPane(), parent)
	tester.Frame()
	if err := tester.Click("TUI"); err != nil {
		t.Fatal(err)
	}
	if fork.AgentTermCmd != "" || !tester.HasText(app.t("chat.tuiPendingFork")) {
		t.Fatalf("pending fork offered the parent session: %q", fork.AgentTermCmd)
	}
}

func TestChatToTUISwitcherAndSessionResume(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	th := app.activeThread()
	th.SessionID = "sess-claude-88"

	// Switch from Chat to TUI via the subheader segmented control.
	if err := tester.Click("TUI"); err != nil {
		t.Fatalf("click TUI segment: %v", err)
	}
	if app.activeTab().ViewMode != 1 {
		t.Fatalf("expected ViewMode 1 (TUI), got %d", app.activeTab().ViewMode)
	}
	wantCmd := "claude --resume sess-claude-88 --permission-mode auto"
	if th.AgentTermCmd != wantCmd {
		t.Fatalf("expected AgentTermCmd %q, got %q", wantCmd, th.AgentTermCmd)
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-tui-mode-en.png"), tester.Image())
	}

	// Click Restart inside TUI toolbar after changing permission mode to Plan.
	th.Mode = agent.ModePlan
	if err := tester.Click("Restart"); err != nil {
		t.Fatalf("click Restart button: %v", err)
	}
	wantPlanCmd := "claude --resume sess-claude-88 --permission-mode plan"
	if th.AgentTermCmd != wantPlanCmd {
		t.Fatalf("expected updated AgentTermCmd %q, got %q", wantPlanCmd, th.AgentTermCmd)
	}

	// Verify Chinese locale rendering in TUI mode as well.
	tester.SetLocale("zh-Hans")
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		_ = tester.Click("重启")
		savePNG(t, filepath.Join(dir, "mycode-tui-mode-zh.png"), tester.Image())
	}

	// Switch back to Chat view via the subheader segmented button ("对话" is also
	// a sidebar section title, so target the button role explicitly).
	chatSeg, ok := tester.AccessByRole(ui.RoleButton, "对话")
	if !ok {
		t.Fatal("expected 对话 segment button in subheader")
	}
	tester.ClickAt(ui.Point{X: chatSeg.Bounds.X + chatSeg.Bounds.W/2, Y: chatSeg.Bounds.Y + chatSeg.Bounds.H/2})
	if app.activeTab().ViewMode != 0 {
		t.Fatalf("expected ViewMode 0 (Chat), got %d", app.activeTab().ViewMode)
	}
}

func TestLiveRuntimeStripsMockDataAndShowsEmptyState(t *testing.T) {
	mockCLIPath(t)
	app := NewApp()
	app.DisableLiveTerminal()
	t.Cleanup(app.Close)
	app.ThemeMode = 1
	app.HookPort = "0"
	app.EnableLiveRuntime()
	defer app.Close()

	if len(app.Repos) != 0 || len(app.Threads) != 0 {
		t.Fatalf("expected zero mock repos/threads after EnableLiveRuntime, got repos=%d threads=%d", len(app.Repos), len(app.Threads))
	}

	tester := ui.NewTester(app.View, 1320, 840)
	tester.SetLocale("zh-Hans")
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-live-empty-zh.png"), tester.Image())
	}
	// Sim Hook button must not be shown in live desktop runtime.
	if err := tester.Click("模拟 Hook"); err == nil {
		t.Fatalf("expected 模拟 Hook button to be hidden in live runtime")
	}
}

func TestEmptyWorkspaceSubtitleCentersWrappedText(t *testing.T) {
	for _, tc := range []struct {
		name   string
		locale string
		dark   bool
	}{
		{name: "light-en", locale: "en"},
		{name: "dark-en", locale: "en", dark: true},
		{name: "light-zh", locale: "zh-Hans"},
		{name: "dark-zh", locale: "zh-Hans", dark: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, tc.locale)
			app.clearDemoData()
			tester.Frame()
			frame := tester.Image()
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "mycode-empty-"+tc.name+".png"), frame)
			}
			subtitle := i18n.T(tc.locale, "blank.noRepoSubtitle")
			bounds, ok := tester.Find(subtitle)
			if !ok {
				t.Fatal("empty workspace subtitle was not rendered")
			}

			// Use the same fonts and geometry so fallback glyphs cannot skew an estimated center.
			pal := components.NewPalette(tc.dark)
			zoom := app.uiCtx.Zoom()
			reference := func(align style.Alignment) *image.RGBA {
				ref := ui.NewTester(func() {
					c := ui.Current()
					c.SetTheme(components.UITheme(pal))
					c.SetZoom(zoom)
					ui.Box().Lang(components.UILangTag(tc.locale)).Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(pal.Background), style.Font(components.UIFont), style.FontWeight(components.WeightRegular), style.LetterSpacing(components.TrackingBody)).Children(func() {
						// Find returns window DIPs. Style lengths use content DIPs.
						ui.Text(subtitle).Style(style.Position(style.Absolute), style.Left(bounds.X/zoom), style.Top(bounds.Y/zoom), style.Width(bounds.W/zoom), style.FontSize(12.5), style.TextColor(pal.TextMuted), style.TextAlign(align))
					})
				}, float32(frame.Bounds().Dx()), float32(frame.Bounds().Dy()))
				ref.SetLocale(tc.locale)
				return ref.Image()
			}
			region := image.Rect(int(bounds.X), int(bounds.Y), int(bounds.X+bounds.W), int(bounds.Y+bounds.H))
			centered, start := reference(style.Center), reference(style.Start)
			matches := func(a, b *image.RGBA) bool {
				for y := region.Min.Y; y < region.Max.Y; y++ {
					for x := region.Min.X; x < region.Max.X; x++ {
						if a.RGBAAt(x, y) != b.RGBAAt(x, y) {
							return false
						}
					}
				}
				return true
			}
			if matches(centered, start) {
				t.Fatal("expected visibly different centered and start-aligned subtitles")
			}
			if !matches(frame, centered) {
				t.Error("subtitle does not match the centered render")
			}
		})
	}
}

func TestModelPickerPopoverAndPropagation(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	origThread := app.activeThread()
	origThread.SessionID = "claude-sess-orig"

	// 1. Active session is bound to Claude: clicking "Claude ▾" shows Claude models
	//    with Thinking effort submenu + handoff row.
	if err := tester.Click("Claude ▾"); err != nil {
		t.Fatalf("click composer model pill: %v", err)
	}
	if !app.ModelPicker.Open {
		t.Fatalf("expected ModelPicker popover open")
	}

	// Click "Claude Opus" to open the cascading Thinking effort side submenu, then pick "极高" (xhigh).
	if err := tester.Click("Claude Opus"); err != nil {
		t.Fatalf("click Claude Opus row to open effort submenu: %v", err)
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-model-picker-bound-zh.png"), tester.Image())
	}
	if err := tester.Click("极高"); err != nil {
		t.Fatalf("click 极高 thinking effort: %v", err)
	}
	if origThread.Provider != ProviderClaude || origThread.ModelID != "opus" || origThread.Effort != "xhigh" {
		t.Fatalf("expected bound Claude thread with opus / xhigh, got %s / %q / %q", origThread.Provider, origThread.ModelID, origThread.Effort)
	}

	// 2. Reopen picker and hand off the same worktree to Antigravity in a new session tab.
	if err := tester.Click("Claude Opus · 极高 ▾"); err != nil {
		t.Fatalf("reopen model pill: %v", err)
	}
	if err := tester.Click(app.t("model.newAgentChat")); err != nil {
		t.Fatal(err)
	}
	if err := tester.Click("Antigravity"); err != nil {
		t.Fatalf("click Antigravity handoff button: %v", err)
	}
	handoff := app.activeThread()
	if handoff.ID == origThread.ID {
		t.Fatalf("expected handoff to create a new thread, got same ID %s", handoff.ID)
	}
	if handoff.Provider != ProviderAntigravity || handoff.WorktreePath != origThread.WorktreePath || handoff.Branch != origThread.Branch {
		t.Fatalf("unexpected handoff thread: %+v", handoff)
	}
	if handoff.SessionID != "" || origThread.SessionID != "claude-sess-orig" {
		t.Fatalf("expected fresh handoff SessionID and preserved original SessionID")
	}

	// 3. In a fresh blank tab (English), switch to Antigravity -> Gemini 4 Neon -> High (concrete agy model ID).
	app2, tester2 := newHeadlessApp(false, "en")
	if err := tester2.Click("New Chat"); err != nil {
		t.Fatalf("click New Chat: %v", err)
	}
	if err := tester2.Click("Claude ▾"); err != nil {
		t.Fatalf("click blank tab model pill: %v", err)
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		if err := tester2.Click("Codex ›"); err != nil {
			t.Fatal(err)
		}
		tester2.Advance(300 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-codex-picker-en.png"), tester2.Image())
	}
	if err := tester2.Click("Antigravity ›"); err != nil {
		t.Fatalf("select Antigravity in blank picker: %v", err)
	}
	if err := tester2.Click("Gemini 4 Neon"); err != nil {
		t.Fatalf("click Gemini 4 Neon to open Thinking effort submenu: %v", err)
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-thinking-effort-en.png"), tester2.Image())
	}
	if err := tester2.Click("Extra High"); err != nil {
		t.Fatalf("select Extra High in Thinking effort submenu: %v", err)
	}
	if gotID, gotEff := app2.activeTab().NewModelID, app2.activeTab().NewEffort; gotID != "gemini-4-neon-xhigh" || gotEff != "xhigh" {
		t.Fatalf("expected blank tab gemini-4-neon-xhigh / xhigh, got %q / %q", gotID, gotEff)
	}
}

func TestComposerEnterSendsAndCmdEnterInsertsNewline(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	before := len(app.activeThread().Messages)

	// Focus the active chat composer textarea, type line 1, press Cmd+Enter for newline,
	// type line 2, then press plain Enter to send.
	if err := tester.Click("Message the agent in this project, or request changes…"); err != nil {
		t.Fatalf("focus composer textarea: %v", err)
	}
	tester.Type("line one")
	tester.Key(ui.Cmd, ui.KeyEnter)
	if len(app.activeThread().Messages) != before {
		t.Fatalf("Cmd+Enter must insert a newline instead of sending")
	}
	tester.Type("line two")
	if got := app.activeTab().ComposerInput; got != "line one\nline two" {
		t.Fatalf("expected multiline draft %q, got %q", "line one\nline two", got)
	}

	tester.Key(0, ui.KeyEnter)
	if len(app.activeThread().Messages) != before+2 {
		t.Fatalf("Enter must send the message; expected %d messages, got %d", before+2, len(app.activeThread().Messages))
	}
	if got := app.activeTab().ComposerInput; got != "" {
		t.Fatalf("expected composer cleared after Enter send, got %q", got)
	}
}

func TestLiveThinkingIndicatorAndComposerStopButton(t *testing.T) {
	app, tester := newHeadlessApp(true, "zh-Hans")
	// Switch to th-2 which starts with ThinkingLive: true.
	if err := tester.Click("Fix concurrent JWT refresh race condition"); err != nil {
		t.Fatalf("select running thread: %v", err)
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-thinking-dark-zh.png"), tester.Image())
	}
	if err := tester.Click("停止"); err != nil {
		t.Fatalf("click composer 停止 button: %v", err)
	}
	th := app.activeThread()
	if th.Status != StatusReady || th.Messages[len(th.Messages)-1].ThinkingLive {
		t.Fatalf("expected thread stopped and ThinkingLive cleared, status=%v", th.Status)
	}
}

func TestChatAutoScrollsToBottomOnNewContent(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	// Start on th-2 whose initial messages fit in viewport (user is at bottom).
	if err := tester.Click("Fix concurrent JWT refresh race condition"); err != nil {
		t.Fatalf("select th-2: %v", err)
	}
	th := app.activeThread()
	tab := app.activeTab()

	// Append enough messages to overflow the chat viewport so MaxY > 0.
	for i := 0; i < 8; i++ {
		th.Messages = append(th.Messages, &Message{
			ID:   app.nextID("msg-long"),
			Text: "Streaming paragraph line 1\n\nStreaming paragraph line 2\n\nStreaming paragraph line 3",
		})
	}
	app.Sync()
	tester.SetLocale("en") // render frame with newly appended messages
	if tab.chatScroll().MaxY() <= 0 {
		t.Fatalf("expected scrollable chat overflow (MaxY > 0), got %v", tab.chatScroll().MaxY())
	}
	if tab.chatScroll().Y() < tab.chatScroll().MaxY()-1 {
		t.Fatalf("expected auto-scroll to follow bottom (Y=%.1f, MaxY=%.1f)", tab.chatScroll().Y(), tab.chatScroll().MaxY())
	}

	// Simulate user manually scrolling back near the top; streaming more text must
	// respect the user's position instead of yanking them down.
	tab.chatScroll().ScrollTo(0, 0)
	tester.Frame()
	beforeY, beforeMaxY := tab.chatScroll().Y(), tab.chatScroll().MaxY()
	if beforeY >= beforeMaxY/2 {
		t.Fatalf("expected manual scroll-up near top, got Y=%.1f MaxY=%.1f", beforeY, beforeMaxY)
	}
	th.Messages[len(th.Messages)-1].Text += "\n\nMore streamed output"
	app.Sync()
	tester.SetLocale("en")
	afterY, afterMaxY := tab.chatScroll().Y(), tab.chatScroll().MaxY()
	if afterMaxY <= beforeMaxY {
		t.Fatalf("expected streamed output to grow scroll height (before=%.1f, after=%.1f)", beforeMaxY, afterMaxY)
	}
	if afterY < beforeY-1 || afterY > beforeY+1 {
		t.Fatalf("expected manual scroll-up position preserved while reading, before=%.1f after=%.1f (MaxY=%.1f)", beforeY, afterY, afterMaxY)
	}

	// Stop the active turn then send a fresh user message -> forces snap back to bottom.
	if err := tester.Click("Stop"); err != nil {
		t.Fatalf("click Stop: %v", err)
	}
	tab.ComposerInput = "Follow-up question"
	app.Sync()
	tester.Frame()
	if err := tester.Click("Send"); err != nil {
		t.Fatalf("click Send: %v", err)
	}
	if tab.chatScroll().Y() < tab.chatScroll().MaxY()-1 {
		t.Fatalf("expected sending a message to snap back to bottom (Y=%.1f, MaxY=%.1f)", tab.chatScroll().Y(), tab.chatScroll().MaxY())
	}
}

func TestCloseFirstOfMultipleTabsDoesNotPanic(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	pane := app.focusedPane()
	if len(pane.Tabs) != 2 {
		t.Fatalf("expected 2 initial tabs, got %d", len(pane.Tabs))
	}

	// Closing tab 0 while tab 1 follows in pane.Tabs previously panicked when
	// slices.Delete zeroed the tail slot mid-range.
	tester.Key(ui.Cmd, ui.KeyW)
	tester.Frame()
	if len(pane.Tabs) != 1 {
		t.Fatalf("expected 1 tab remaining after close, got %d", len(pane.Tabs))
	}
}

func TestSidebarProjectSessionsAndCollapse(t *testing.T) {
	app, tester := newHeadlessApp(true, "zh-Hans")

	// Click "+" on acme/api-server to start a new direct session under the project.
	if err := tester.Click("在 acme/api-server 中新建会话"); err != nil {
		t.Fatalf("click project + button: %v", err)
	}
	tab := app.activeTab()
	if tab.ThreadID != "" || tab.NewSessionMode != NewSessionMainRepo {
		t.Fatalf("expected blank tab in NewSessionMainRepo, got %+v", tab)
	}

	// Switch agent to Codex and start a review session directly under the project.
	tab.NewProvider = ProviderCodex
	tab.NewModelID = "gpt-5.4"
	tab.NewPrompt = "审查限流中间件边界条件"
	if err := tester.Click("开始对话"); err != nil {
		t.Fatalf("click 开始对话: %v", err)
	}

	// Verify sessions sit directly under the project row (2-level tree) and collapse/expand via the project header.
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-sidebar-nested-expanded-zh.png"), tester.Image())
	}
	if err := tester.Click("acme/api-server"); err != nil {
		t.Fatalf("click project header to collapse: %v", err)
	}
	if !app.RepoCollapsed["repo-1"] {
		t.Fatalf("expected project repo-1 collapsed after clicking header")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-sidebar-nested-collapsed-zh.png"), tester.Image())
	}
	if err := tester.Click("acme/api-server"); err != nil {
		t.Fatalf("click project header to re-expand: %v", err)
	}
	if app.RepoCollapsed["repo-1"] {
		t.Fatalf("expected project repo-1 expanded after second click")
	}

	// Sessions whose title still matches the branch name must display
	// the agent/model name instead of repeating the branch name verbatim.
	dupTitle, dupTag := sessionDisplayLabel(&Thread{
		Title:      "bright-pier",
		Branch:     "feat/bright-pier",
		Provider:   ProviderAntigravity,
		ModelID:    "gemini-4-neon-high",
		ModelLabel: "Gemini 4 Neon",
	}, "bright-pier")
	if dupTitle == "bright-pier" || dupTitle != "Gemini 4 Neon" {
		t.Fatalf("expected deduplicated model label for untitled worktree session, got title=%q tag=%q", dupTitle, dupTag)
	}
	claudeTitle, claudeTag := sessionDisplayLabel(&Thread{
		Title:      "bright-pier",
		Branch:     "feat/bright-pier",
		Provider:   ProviderClaude,
		ModelLabel: "Claude",
	}, "bright-pier")
	if claudeTitle != "Claude" || claudeTag != "" {
		t.Fatalf("expected Claude with no duplicate right-side tag, got title=%q tag=%q", claudeTitle, claudeTag)
	}
	promptTitle, promptTag := sessionDisplayLabel(&Thread{
		Title:      "审查限流中间件边界条件",
		Branch:     "feat/api-rate-limit",
		Provider:   ProviderCodex,
		ModelID:    "gpt-5.4",
		ModelLabel: "GPT-5.4",
	}, "api-rate-limit")
	if promptTitle != "审查限流中间件边界条件" || promptTag != "gpt-5.4" {
		t.Fatalf("expected prompt title + model tag preserved, got title=%q tag=%q", promptTitle, promptTag)
	}
}

func TestDeleteWorktreeConfirmModalAndRemoveRepo(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	beforeThreads := len(app.Threads)

	// Clear files on active thread and open the Diff panel to verify Delete Worktree footer stays visible even at 0 files.
	app.activeThread().Files = nil
	tester.SetLocale("zh-Hans")
	if err := tester.Click("Diff 0"); err != nil {
		t.Fatalf("open Diff panel with 0 files: %v", err)
	}

	if err := tester.Click("删除 Worktree"); err != nil {
		t.Fatalf("click 删除 Worktree with 0 files: %v", err)
	}
	if !app.ConfirmDelete.Open || len(app.Threads) != beforeThreads {
		t.Fatalf("expected confirmation modal open before deleting thread")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(260 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-confirm-delete-zh.png"), tester.Image())
	}

	if err := tester.Click("确认删除"); err != nil {
		t.Fatalf("click 确认删除: %v", err)
	}
	if app.ConfirmDelete.Open || len(app.Threads) != beforeThreads-1 {
		t.Fatalf("expected thread deleted after confirmation, got %d threads", len(app.Threads))
	}

	// Remove a repository via the "..." project options menu (2-step Confirm morph: 1st click arms, 2nd click removes).
	if err := tester.Click("acme/web-console 的项目选项"); err != nil {
		t.Fatalf("open acme/web-console project options: %v", err)
	}
	if err := tester.Click("移除项目"); err != nil {
		t.Fatalf("arm 移除项目: %v", err)
	}
	if len(app.Repos) != 2 {
		t.Fatalf("first click on 移除项目 must only arm confirm morph, got %d repos", len(app.Repos))
	}
	if err := tester.Click("再次点击确认移除"); err != nil {
		t.Fatalf("confirm 移除项目: %v", err)
	}
	if len(app.Repos) != 1 {
		t.Fatalf("expected 1 repo remaining after confirmed removal, got %d", len(app.Repos))
	}
}

func TestRepoAndBranchDropdownPickersAndLocalizedTools(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")

	// Chat threads start scrolled to bottom; scroll to top to inspect the first turn's tool group header.
	app.activeTab().chatScroll().ScrollTo(0, 0)
	tester.Frame()

	// Expand unified Chinese work-log -> verify categorized tool summary & nested 推理 + multiline tool output.
	if err := tester.Click("已完成4秒"); err != nil {
		t.Fatalf("expected localized Chinese work-log header 已完成4秒: %v", err)
	}
	if err := tester.Click("推理"); err != nil {
		t.Fatalf("expand 推理 inside work-log: %v", err)
	}
	if err := tester.Click("读取了文件、搜索了代码 · 2 项"); err != nil {
		t.Fatalf("expand concise exploration cluster inside work-log: %v", err)
	}
	if err := tester.Click("读取 routes.go detail"); err != nil {
		t.Fatalf("expand 读取 routes.go multiline output card: %v", err)
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-worklog-expanded-zh.png"), tester.Image())
	}
	if err := tester.Click("已读取 1 个文件、已搜索 1 次、已编辑 2 个文件"); err != nil {
		t.Fatalf("expected categorized Chinese tool summary: %v", err)
	}
	if err := tester.Click("Diff 2"); err != nil {
		t.Fatalf("open Diff panel: %v", err)
	}
	openEditorLabel := app.tf("header.editorOpenWith", map[string]any{"name": app.editorDisplayName(app.activeSelectedEditor())})
	if err := tester.Click(openEditorLabel); err != nil {
		t.Fatalf("expected compact IDE icon button %q visible while Diff is open: %v", openEditorLabel, err)
	}
	if err := tester.Click("Diff 2"); err != nil {
		t.Fatalf("close Diff panel: %v", err)
	}

	// Open blank tab and select project or Quick Chat via floating project picker.
	if err := tester.Click("新对话"); err != nil {
		t.Fatalf("click 新对话: %v", err)
	}
	if err := tester.Click("acme/api-server ▾"); err != nil {
		t.Fatalf("open repo dropdown: %v", err)
	}
	if err := tester.Click("acme/web-console"); err != nil {
		t.Fatalf("pick acme/web-console from repo dropdown: %v", err)
	}
	if app.activeTab().NewRepoIdx != 1 || app.activeTab().NewSessionMode != NewSessionMainRepo {
		t.Fatalf("expected NewRepoIdx 1 in NewSessionMainRepo, got idx=%d mode=%v", app.activeTab().NewRepoIdx, app.activeTab().NewSessionMode)
	}
	if err := tester.Click("acme/web-console ▾"); err != nil {
		t.Fatalf("reopen repo dropdown: %v", err)
	}
	if err := tester.Click("轻量对话"); err != nil {
		t.Fatalf("pick 轻量对话 from project dropdown: %v", err)
	}
	if app.activeTab().NewSessionMode != NewSessionQuick {
		t.Fatalf("expected NewSessionQuick after picking 轻量对话, got %v", app.activeTab().NewSessionMode)
	}
}

func TestBrandIconsUseSupportedSVG(t *testing.T) {
	brands := map[string]*ui.SVG{
		"mycode":      icons.logo,
		"mycode-mono": icons.logoMono,
		"gemini":      icons.gemini,
	}
	for _, model := range availableModels {
		brands[string(model.Provider)] = providerIcon(model.Provider)
	}
	for name, svg := range brands {
		if svg == nil {
			t.Fatalf("brand icon %q is nil", name)
		}
		if unsupported := svg.Unsupported(); len(unsupported) > 0 {
			t.Fatalf("brand icon %q uses unsupported SVG features: %v", name, unsupported)
		}
	}
}

func TestProviderBrandColors(t *testing.T) {
	for _, dark := range []bool{false, true} {
		pal := components.NewPalette(dark)
		colors := map[Provider]style.Color{
			ProviderCodex:   style.Hex("#7A9DFF"), // Center stop of the gradient.
			ProviderDSH:     style.Hex("#4D6BFE"),
			ProviderCopilot: style.Hex("#8534F3"),
			ProviderQwen:    style.Hex("#082DFF"),
			ProviderKiro:    style.Hex("#9046FF"),
			ProviderCline:   style.Hex("#323B43"),
		}
		if dark {
			colors[ProviderCline] = pal.Text
			colors[ProviderCopilot] = style.Hex("#A467F6")
			colors[ProviderQwen] = style.Hex("#4662FF")
		}
		for p, want := range colors {
			t.Run(fmt.Sprintf("%s/dark=%t", p, dark), func(t *testing.T) {
				bg := style.Hex("#163B2B")
				tester := ui.NewTester(func() {
					ui.Current().SetTheme(components.UITheme(pal))
					ui.Box().Style(style.Background(bg), style.Width(22), style.Height(22)).Children(func() {
						renderProviderIcon(p, 22, pal)
					})
				}, 22, 22)
				img := tester.Image()
				switch p {
				case ProviderCodex, ProviderQwen, ProviderCopilot:
					if c := img.RGBAAt(2, 2); c.R != bg.R || c.G != bg.G || c.B != bg.B {
						t.Error("expected the row background to show through around the mark")
					}
				}
				// A gradient stop may lie between adjacent pixels at UI sizes.
				near := func(a, b uint8) bool { return max(a, b)-min(a, b) <= 10 }
				for y := range img.Bounds().Dy() {
					for x := range img.Bounds().Dx() {
						c := img.RGBAAt(x, y)
						if c.A == 255 && near(c.R, want.R) && near(c.G, want.G) && near(c.B, want.B) {
							return
						}
					}
				}
				t.Errorf("missing brand color #%02x%02x%02x", want.R, want.G, want.B)
			})
		}
	}
}

func TestAgentsUseDistinctBrandIcons(t *testing.T) {
	seen := make(map[*ui.SVG]Provider)
	pal := components.NewPalette(false)
	for _, model := range availableModels {
		p := model.Provider
		t.Run(string(p), func(t *testing.T) {
			icon := providerIcon(p)
			if icon == nil || icon == icons.terminal {
				t.Error("agent has no brand icon")
			}
			if other, exists := seen[icon]; exists {
				t.Errorf("agent shares its icon with %s", other)
			}
			seen[icon] = p
			if modelIcon, _ := modelIconAndColor(string(p), pal); modelIcon != icon {
				t.Error("default model uses a different icon from its agent")
			}
		})
	}
}

func TestCommitModalAndSingleSessionDelete(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")

	// Open Diff panel, then open Commit modal from its footer.
	if err := tester.Click("Diff 2"); err != nil {
		t.Fatalf("open Diff panel: %v", err)
	}
	if err := tester.Click("提交并推送"); err != nil {
		t.Fatalf("open commit modal: %v", err)
	}
	if !app.CommitModal.Open || app.CommitModal.Message == "" || !app.CommitModal.Push {
		t.Fatalf("expected commit modal open with default message and push=true, got %+v", app.CommitModal)
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-commit-modal-zh.png"), tester.Image())
	}

	// Toggle Push off -> CTA switches to 仅提交 and closes modal cleanly.
	if err := tester.Click("提交后自动推送到远端"); err != nil {
		t.Fatalf("toggle push off: %v", err)
	}
	if app.CommitModal.Push {
		t.Fatalf("expected Push=false after toggling switch")
	}
	app.CommitModal.Message = "feat: add rate limiting middleware"
	if err := tester.Click("仅提交"); err != nil {
		t.Fatalf("click 仅提交: %v", err)
	}
	if app.CommitModal.Open {
		t.Fatalf("expected commit modal closed after submit")
	}

	// Add a 2nd session to acme/api-server, then remove ONLY that single session
	// without deleting the original sibling session in the same project.
	before := len(app.Threads)
	if err := tester.Click("在 acme/api-server 中新建会话"); err != nil {
		t.Fatalf("open sibling session tab: %v", err)
	}
	tab := app.activeTab()
	tab.NewPrompt = "补充单元测试"
	if err := tester.Click("开始对话"); err != nil {
		t.Fatalf("start sibling session: %v", err)
	}
	if len(app.Threads) != before+1 {
		t.Fatalf("expected %d threads, got %d", before+1, len(app.Threads))
	}
	// 2-step Confirm morph on removing a single sibling session.
	if err := tester.Click("移除会话 补充单元测试"); err != nil {
		t.Fatalf("arm remove single sibling session: %v", err)
	}
	if len(app.Threads) != before+1 {
		t.Fatalf("first click on remove session must only arm confirm morph, got %d", len(app.Threads))
	}
	if err := tester.Click("移除会话 补充单元测试"); err != nil {
		t.Fatalf("confirm remove single sibling session: %v", err)
	}
	if len(app.Threads) != before {
		t.Fatalf("expected only single session removed (%d remaining), got %d", before, len(app.Threads))
	}
	if app.threadByID("th-1") == nil {
		t.Fatalf("expected original worktree session th-1 to remain intact")
	}
}

func TestChatCopyRetryAndScrollToBottomButton(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	if err := tester.Click("Align DataTable hairlines to Arc foundation"); err != nil {
		t.Fatalf("select th-3: %v", err)
	}
	th := app.activeThread()
	tab := app.activeTab()
	initialMsgs := len(th.Messages)

	// Opening an existing thread starts at the bottom, so the floating 回到底部 button must be hidden initially.
	if _, ok := tester.Find("回到底部"); ok {
		t.Fatalf("expected 回到底部 hidden when thread initially opens at bottom")
	}

	// Copy response action should work without error.
	if err := tester.Click("复制"); err != nil {
		t.Fatalf("click 复制: %v", err)
	}

	// Retry last user prompt appends a new turn.
	if err := tester.Click("重试"); err != nil {
		t.Fatalf("click 重试: %v", err)
	}
	if len(th.Messages) <= initialMsgs {
		t.Fatalf("expected retry to append a new turn, msgs=%d (was %d)", len(th.Messages), initialMsgs)
	}

	// Overflow chat and scroll to top -> floating 回到底部 button appears and snaps back.
	for i := 0; i < 8; i++ {
		th.Messages = append(th.Messages, &Message{
			ID:   app.nextID("msg-extra"),
			Text: "Paragraph one.\n\nParagraph two.\n\nParagraph three.",
		})
	}
	app.Sync()
	tester.Frame()
	tab.chatScroll().ScrollTo(0, 0)
	tester.Frame()
	tester.Frame()

	if err := tester.Click("回到底部"); err != nil {
		t.Fatalf("expected floating 回到底部 button when scrolled up: %v", err)
	}
	if tab.chatScroll().Y() < tab.chatScroll().MaxY()-1 {
		t.Fatalf("expected 回到底部 to snap to bottom (Y=%.1f, MaxY=%.1f)", tab.chatScroll().Y(), tab.chatScroll().MaxY())
	}
}

func TestSettingsAutoSaveAndHookConfigCopy(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "prefs.json")
	app, tester := newHeadlessApp(false, "zh-Hans")
	app.PrefsPath = prefsPath
	app.OpenSettings()
	tester.SetLocale("zh-Hans")

	// The redundant "通知与 Hook" nav item was consolidated into "消息通知" and "对话".
	if err := tester.Click("通知与 Hook"); err == nil {
		t.Fatalf("expected redundant 通知与 Hook settings nav item to be removed")
	}

	// Edit workspace name without pressing Enter, then navigate to Chat & copy Hook JSON.
	app.WorkspaceName = "My Custom MyCode"
	if err := tester.Click("对话"); err != nil {
		t.Fatalf("open chat section: %v", err)
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-settings-chat-hooks-zh.png"), tester.Image())
	}
	if err := tester.Click("复制 JSON"); err != nil {
		t.Fatalf("click 复制 JSON: %v", err)
	}

	// Clicking Back must auto-save WorkspaceName without needing Enter.
	if err := tester.Click("返回"); err != nil {
		t.Fatalf("click 返回: %v", err)
	}
	loaded, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("load saved prefs: %v", err)
	}
	if loaded.WorkspaceName != "My Custom MyCode" {
		t.Fatalf("expected auto-saved WorkspaceName %q, got %q", "My Custom MyCode", loaded.WorkspaceName)
	}
}

func TestPerAgentPermissionPickerPopover(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")

	// Active thread 1 is Claude: open its native permission popover and pick 跳过权限 (bypassPermissions).
	if err := tester.Click("自动审批 ▾"); err != nil {
		t.Fatalf("open Claude permission popover: %v", err)
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-perm-claude-zh.png"), tester.Image())
	}
	if err := tester.Click("跳过权限"); err != nil {
		t.Fatalf("select Claude bypassPermissions: %v", err)
	}
	if app.activeThread().Mode != agent.ModeClaudeBypass {
		t.Fatalf("expected ModeClaudeBypass, got %q", app.activeThread().Mode)
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-toast-top-center-zh.png"), tester.Image())
	}

	// Switch to thread 2 (Codex): popover must show Codex's native sandbox/approval modes.
	if err := tester.Click("Fix concurrent JWT refresh race condition"); err != nil {
		t.Fatalf("select Codex thread: %v", err)
	}
	if err := tester.Click("自动审核 ▾"); err != nil {
		t.Fatalf("open Codex permission popover: %v", err)
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-perm-codex-zh.png"), tester.Image())
	}
	if err := tester.Click("只读沙箱"); err != nil {
		t.Fatalf("select Codex read-only sandbox: %v", err)
	}
	if app.activeThread().Mode != agent.ModeCodexReadOnly {
		t.Fatalf("expected ModeCodexReadOnly, got %q", app.activeThread().Mode)
	}
}

func TestHiddenTitleBarLayout(t *testing.T) {
	app, tester := newHeadlessApp(true, "zh-Hans")
	tester.SetTitleBar(ui.TitleBar{Height: 38, Left: 78})
	tester.SetLocale("zh-Hans")
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-hidden-titlebar-dark-zh.png"), tester.Image())
	}
	app.OpenSettings()
	tester.SetLocale("zh-Hans")
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-hidden-titlebar-settings-zh.png"), tester.Image())
	}
}

func TestSidebarRepoCollapseAndExpand(t *testing.T) {
	app, tester := newHeadlessApp(true, "zh-Hans")

	// Clicking the repository header collapses its worktrees.
	if err := tester.Click("acme/api-server"); err != nil {
		t.Fatalf("click acme/api-server to collapse: %v", err)
	}
	if !app.RepoCollapsed["repo-1"] {
		t.Fatalf("expected repo-1 collapsed after clicking header")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-sidebar-repo-collapsed-zh.png"), tester.Image())
	}

	// Clicking again expands it back.
	if err := tester.Click("acme/api-server"); err != nil {
		t.Fatalf("click acme/api-server to expand: %v", err)
	}
	if app.RepoCollapsed["repo-1"] {
		t.Fatalf("expected repo-1 expanded after second click")
	}

	// Clicking the sidebar toggle collapses the entire left workspace panel and clears traffic lights.
	tester.SetTitleBar(ui.TitleBar{Height: 38, Left: 78})
	tester.SetLocale("zh-Hans")
	if err := tester.Click("切换侧边栏"); err != nil {
		t.Fatalf("collapse sidebar panel: %v", err)
	}
	if !app.SidebarHidden {
		t.Fatalf("expected SidebarHidden=true after clicking 切换侧边栏")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-sidebar-hidden-zh.png"), tester.Image())
	}
	if err := tester.Click("切换侧边栏"); err != nil {
		t.Fatalf("expand sidebar panel: %v", err)
	}
	if app.SidebarHidden {
		t.Fatalf("expected SidebarHidden=false after second click")
	}
}

func TestRepoDirectNewSessionAndNavHistory(t *testing.T) {
	app, tester := newHeadlessApp(true, "zh-Hans")
	tester.SetTitleBar(ui.TitleBar{Height: 38, Left: 78})
	tester.SetLocale("zh-Hans")

	// Navigate th-1 -> th-2, then test Back & Forward titlebar arrows.
	if err := tester.Click("Fix concurrent JWT refresh race condition"); err != nil {
		t.Fatalf("select th-2: %v", err)
	}
	if app.ActiveThreadID != "th-2" {
		t.Fatalf("expected ActiveThreadID th-2, got %q", app.ActiveThreadID)
	}
	if err := tester.Click("后退"); err != nil {
		t.Fatalf("click 后退: %v", err)
	}
	if app.ActiveThreadID != "th-1" {
		t.Fatalf("expected ActiveThreadID th-1 after Back, got %q", app.ActiveThreadID)
	}
	if err := tester.Click("前进"); err != nil {
		t.Fatalf("click 前进: %v", err)
	}
	if app.ActiveThreadID != "th-2" {
		t.Fatalf("expected ActiveThreadID th-2 after Forward, got %q", app.ActiveThreadID)
	}

	// Click acme/web-console's "+" button -> opens a direct blank session bound to repo-2 (no modal).
	before := len(app.Threads)
	if err := tester.Click("在 acme/web-console 中新建会话"); err != nil {
		t.Fatalf("click repo + button: %v", err)
	}
	blank := app.activeTab()
	if blank == nil || blank.ThreadID != "" || blank.NewSessionMode != NewSessionMainRepo {
		t.Fatalf("expected blank tab in NewSessionMainRepo for repo-2, got %+v", blank)
	}
	if app.Repos[blank.NewRepoIdx%len(app.Repos)].ID != "repo-2" {
		t.Fatalf("expected blank tab bound to repo-2, got %q", app.Repos[blank.NewRepoIdx%len(app.Repos)].ID)
	}

	// Pick Antigravity -> Gemini 4 Neon -> XHigh via the blank canvas model picker, then submit.
	if err := tester.Click("Claude ▾"); err != nil {
		t.Fatalf("open blank canvas model picker: %v", err)
	}
	if err := tester.Click("Antigravity ›"); err != nil {
		t.Fatalf("switch vendor tab to Antigravity: %v", err)
	}
	if err := tester.Click("Gemini 4 Neon"); err != nil {
		t.Fatalf("pick Gemini 4 Neon: %v", err)
	}
	if err := tester.Click("极高"); err != nil {
		t.Fatalf("pick 极高 effort: %v", err)
	}
	tester.Key(0, ui.KeyEscape)

	blank.NewPrompt = "检查控制台布局并修复告警"
	if err := tester.Click("开始对话"); err != nil {
		t.Fatalf("click 开始对话: %v", err)
	}
	if len(app.Threads) != before+1 {
		t.Fatalf("expected 1 new project thread created, got %d", len(app.Threads))
	}
	created := app.activeThread()
	if created == nil || created.RepoID != "repo-2" || !created.isMainRepo() || created.WorktreePath != app.repoByID("repo-2").Path || created.Provider != ProviderAntigravity || created.ModelID != "gemini-4-neon-xhigh" || created.Effort != "xhigh" {
		t.Fatalf("unexpected created project thread: %+v", created)
	}
}

func TestComposerPopoversAnchorTightlyAboveTrigger(t *testing.T) {
	app, tester := newHeadlessApp(true, "zh-Hans")
	if err := tester.Click("新对话"); err != nil {
		t.Fatalf("click 新对话: %v", err)
	}

	// 1–2. The two-column picker has a fixed height even with a short model list.
	modelTrig, ok := tester.Find("Claude ▾")
	if !ok {
		t.Fatal("missing Claude trigger")
	}
	for _, label := range []string{"Claude ▾", "Codex ›"} {
		if err := tester.Click(label); err != nil {
			t.Fatal(err)
		}
		tester.Advance(300 * time.Millisecond)
		card, ok := tester.Find(app.t("model.pickerTitle"))
		if !ok {
			t.Fatal("missing model picker")
		}
		if gap := modelTrig.Y - (card.Y + card.H); gap < 2 || gap > 12 {
			t.Fatalf("expected picker just above the trigger after %q, got gap %.1f", label, gap)
		}
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-model-picker-blank-dark-zh.png"), tester.Image())
	}
	tester.Key(0, ui.KeyEscape)

	// 3. Project simple picker must also anchor tightly above its trigger.
	repoTrig, ok := tester.Find("acme/api-server ▾")
	if !ok {
		t.Fatalf("expected project trigger button")
	}
	if err := tester.Click("acme/api-server ▾"); err != nil {
		t.Fatalf("open project picker: %v", err)
	}
	addRow, ok := tester.Find("添加文件夹或 Git 仓库")
	if !ok {
		t.Fatalf("expected add folder row in project picker")
	}
	repoGap := repoTrig.Y - (addRow.Y + addRow.H)
	if repoGap < 8 || repoGap > 40 {
		t.Fatalf("expected project picker bottom row 8..40px above trigger, got %.1fpx (rowBottom=%.1f, trigY=%.1f)", repoGap, addRow.Y+addRow.H, repoTrig.Y)
	}
	tester.Key(0, ui.KeyEscape)

	// 4. Switch to an active chat session via sidebar and verify the permission mode picker anchors tightly above "自动审批 ▾".
	if err := tester.Click("Add rate limiting to the public API"); err != nil {
		t.Fatalf("switch to active chat session: %v", err)
	}
	modeTrig, ok := tester.Find("自动审批 ▾")
	if !ok {
		t.Fatalf("expected 自动审批 ▾ trigger button")
	}
	if err := tester.Click("自动审批 ▾"); err != nil {
		t.Fatalf("open mode picker: %v", err)
	}
	bypassRow, ok := tester.Find("跳过权限")
	if !ok {
		t.Fatalf("expected 跳过权限 row in mode picker")
	}
	modeGap := modeTrig.Y - (bypassRow.Y + bypassRow.H)
	if modeGap < 8 || modeGap > 48 {
		t.Fatalf("expected mode picker bottom row 8..48px above trigger, got %.1fpx (rowBottom=%.1f, trigY=%.1f)", modeGap, bypassRow.Y+bypassRow.H, modeTrig.Y)
	}
}

func TestDiffPanelHiddenByDefault(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	if app.ShowDiff {
		t.Fatalf("expected Diff panel hidden by default")
	}
	if _, ok := tester.Find("提交并推送"); ok {
		t.Fatalf("expected Diff panel footer hidden before opening Diff")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-default-no-diff-zh.png"), tester.Image())
	}

	// Clicking the Diff pill opens the panel; Cmd+D hides it again.
	if err := tester.Click("Diff 2"); err != nil {
		t.Fatalf("click Diff 2 to open Diff panel: %v", err)
	}
	if !app.ShowDiff {
		t.Fatalf("expected ShowDiff=true after clicking Diff 2")
	}
	if _, ok := tester.Find("提交并推送"); !ok {
		t.Fatalf("expected Diff panel footer visible after opening Diff")
	}
	tester.Key(ui.Cmd, ui.KeyD)
	if app.ShowDiff {
		t.Fatalf("expected Cmd+D to hide Diff panel again")
	}
}

func TestMainDirectoryTerminalDoesNotBlockUI(t *testing.T) {
	mockCLIPath(t, ProviderMiMoCode)
	synctest.Test(t, func(t *testing.T) {
		app := NewApp()
		app.DisableLiveTerminal()
		registerOfficialTestAgentPlugins(t, app, ProviderMiMoCode)
		app.ShowOnboarding = false
		app.LastProvider = ProviderMiMoCode
		repo := Repo{ID: "sample", Name: "org/sample", Path: "/mock/sample", BaseBranch: "main", IsDemo: true}
		app.Repos = []Repo{repo}
		app.Threads = nil
		app.resetChatPanes()

		unblock := make(chan struct{})
		release := sync.OnceFunc(func() { close(unblock) })
		// A synchronous opener stalls the click until fake time advances.
		timeout := time.AfterFunc(time.Second, release)
		defer timeout.Stop()
		defer release()
		var dirs []string
		app.openAgentTerminal = func(dir string, command, env []string) (*terminal.Terminal, error) {
			dirs = append(dirs, dir)
			<-unblock
			return nil, fmt.Errorf("mock terminal initialization failed")
		}

		tester := ui.NewTester(app.View, 1280, 820)
		tester.SetLocale("zh-Hans")
		if err := tester.Click("在 org/sample 中新建会话"); err != nil {
			t.Fatal(err)
		}
		blank := app.activeTab()
		blank.NewPrompt = "Launch interactive terminal"
		app.createThreadInTab(app.focusedPane(), blank)
		app.Sync()
		tester.Frame()
		if err := tester.Click("TUI"); err != nil {
			t.Fatal(err)
		}
		if !timeout.Stop() {
			t.Fatal("opening a main-directory terminal waited for initialization on the UI thread")
		}
		synctest.Wait()
		th := app.activeThread()
		if th == nil || th.Workspace != WorkspaceMainRepo || app.activeTab().ViewMode != 1 {
			t.Fatal("expected the main-directory terminal tab to open while initialization is blocked")
		}
		app.ensureAgentTUI(th, false)
		synctest.Wait()
		if len(dirs) != 1 || dirs[0] != repo.Path {
			t.Fatalf("terminal opened in %v, want one launch in %q", dirs, repo.Path)
		}
		release()
		synctest.Wait()
		tester.Frame()
		if !tester.HasText("✕ mock terminal initialization failed") {
			t.Fatal("expected initialization failure in the terminal tab")
		}
	})
}

func TestAgentTerminalDiscardsSupersededLaunch(t *testing.T) {
	mockCLIPath(t, ProviderClaude)
	for _, action := range []string{"restart", "delete", "close"} {
		t.Run(action, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				app := NewApp()
				app.DisableLiveTerminal()
				th := app.activeThread()
				unblock := make(chan struct{})
				release := sync.OnceFunc(func() { close(unblock) })
				defer release()
				app.openAgentTerminal = func(string, []string, []string) (*terminal.Terminal, error) {
					<-unblock
					return nil, fmt.Errorf("mock cancelled launch")
				}
				app.ensureAgentTUI(th, false)
				synctest.Wait()

				wantErr := ""
				switch action {
				case "restart":
					wantErr = "mock replacement launch failed"
					app.openAgentTerminal = func(string, []string, []string) (*terminal.Terminal, error) {
						return nil, fmt.Errorf("mock replacement launch failed")
					}
					app.ensureAgentTUI(th, true)
				case "delete":
					app.deleteSessionOnly(th.ID)
				case "close":
					app.Close()
				}
				synctest.Wait()
				release()
				synctest.Wait()
				if th.AgentTermErr != wantErr {
					t.Fatalf("terminal error after %s = %q, want %q", action, th.AgentTermErr, wantErr)
				}
			})
		})
	}
}

func TestDSHTerminalShowsResolvedProfile(t *testing.T) {
	mockCLIPath(t, ProviderDSH)
	synctest.Test(t, func(t *testing.T) {
		app, tester := newHeadlessApp(false, "en")
		registerOfficialTestAgentPlugins(t, app, ProviderDSH)
		th := app.activeThread()
		th.Provider = ProviderDSH
		th.SessionID = "mock-session"
		unblock := make(chan struct{})
		release := sync.OnceFunc(func() { close(unblock) })
		defer release()
		app.openAgentTerminal = func(string, []string, []string) (*terminal.Terminal, error) {
			<-unblock
			return nil, fmt.Errorf("mock terminal initialization failed")
		}
		if err := tester.Click("TUI"); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if !strings.HasPrefix(th.AgentTermCmd, "dsh") {
			t.Fatalf("pending command = %q, want dsh prefix", th.AgentTermCmd)
		}
		release()
		synctest.Wait()
		tester.Frame()
		if !tester.HasText("$ dsh --profile tui --resume mock-session") {
			t.Fatalf("terminal did not show resolved command, got %q", th.AgentTermCmd)
		}
	})
}

func TestStandaloneNewWorktreeCreatesAtConfiguredPathAndDefersTUI(t *testing.T) {
	gitPath := os.Getenv("PATH")
	mockCLIPath(t, ProviderClaude)
	t.Setenv("PATH", os.Getenv("PATH")+string(os.PathListSeparator)+gitPath)

	repoDir := filepath.Join(t.TempDir(), "sample-repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	runGit("config", "user.name", "Test")
	runGit("config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# sample\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "README.md")
	runGit("commit", "-m", "init")

	wtRoot := filepath.Join(t.TempDir(), "wt-root")
	app := NewApp()
	app.DisableLiveTerminal()
	app.ShowOnboarding = false
	app.WorktreeRoot = wtRoot
	app.Repos = []Repo{{ID: "r-real", Name: "org/sample-repo", Path: repoDir, BaseBranch: "main", Branches: []string{"main"}}}
	app.Threads = nil
	app.resetChatPanes()

	var (
		mu          sync.Mutex
		openedDir   string
		existedWhen bool
		tuiDone     = make(chan struct{}, 1)
	)
	app.openAgentTerminal = func(dir string, command []string, env []string) (*terminal.Terminal, error) {
		st, err := os.Stat(dir)
		mu.Lock()
		openedDir = dir
		existedWhen = err == nil && st.IsDir()
		mu.Unlock()
		select {
		case tuiDone <- struct{}{}:
		default:
		}
		return nil, nil
	}

	tester := ui.NewTester(app.View, 1280, 820)
	tester.SetLocale("zh-Hans")
	if err := tester.Click("在 org/sample-repo 中新建会话"); err != nil {
		t.Fatalf("open direct project session: %v", err)
	}
	blank := app.activeTab()
	blank.NewPrompt = "Launch interactive TUI directly in project"
	app.createThreadInTab(app.focusedPane(), blank)
	if th := app.activeThread(); th != nil {
		th.SessionID = "sess-direct-tui"
	}
	app.Sync()
	tester.Frame()
	if err := tester.Click("TUI"); err != nil {
		t.Fatalf("switch to TUI view: %v", err)
	}

	frameUntil(t, tester, "direct project TUI launch", func() bool { return len(tuiDone) > 0 })
	mu.Lock()
	gotDir := openedDir
	gotExisted := existedWhen
	mu.Unlock()

	th := app.activeThread()
	if th == nil || !th.isMainRepo() {
		t.Fatalf("expected active direct project thread, got %+v", th)
	}
	if th.WorktreePath != repoDir {
		t.Fatalf("expected project directory %s, got %q", repoDir, th.WorktreePath)
	}
	if !gotExisted {
		t.Fatalf("expected project directory %q to exist on disk BEFORE launching TUI (openedDir=%q)", th.WorktreePath, gotDir)
	}
	if gotDir != repoDir {
		t.Fatalf("expected TUI opened in %q, got %q", repoDir, gotDir)
	}
	if _, err := os.Stat(filepath.Join(repoDir, "main")); err == nil {
		t.Fatalf("regression: stray relative directory <repo>/main was created")
	}
	_ = wtRoot
}

func TestApplyPreferencesPreservesSeqAndDeduplicatesThreadIDs(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "mycode", "preferences.json")
	app := NewApp()
	app.DisableLiveTerminal()
	t.Cleanup(app.Close)

	// Simulate a persisted preferences.json from an earlier launch where two threads
	// under different repos collided on "th-105", plus another thread at "th-120".
	p := config.DefaultPreferences()
	p.Onboarded = true
	p.Repos = []config.SavedRepo{
		{ID: "repo-101", Name: "org/repo-a", Path: "/tmp/repo-a", BaseBranch: "main"},
		{ID: "repo-102", Name: "org/repo-b", Path: "/tmp/repo-b", BaseBranch: "main"},
	}
	wtAlpha := filepath.Join(t.TempDir(), "alpha")
	wtBeta := filepath.Join(t.TempDir(), "beta")
	wtGamma := filepath.Join(t.TempDir(), "gamma")
	for _, d := range []string{wtAlpha, wtBeta, wtGamma} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	p.Threads = []config.SavedThread{
		{ID: "th-105", RepoID: "repo-101", Title: "alpha-task", Branch: "feat/alpha", WorktreePath: wtAlpha, Provider: "claude", ModelLabel: "Claude"},
		{ID: "th-105", RepoID: "repo-102", Title: "beta-task", Branch: "feat/beta", WorktreePath: wtBeta, Provider: "codex", ModelLabel: "Codex"},
		{ID: "th-120", RepoID: "repo-102", Title: "gamma-task", Branch: "feat/gamma", WorktreePath: wtGamma, Provider: "antigravity", ModelLabel: "Antigravity"},
	}
	app.ApplyPreferences(prefsPath, p)

	if len(app.Threads) != 3 {
		t.Fatalf("expected 3 restored threads, got %d", len(app.Threads))
	}
	seen := map[string]bool{}
	for _, th := range app.Threads {
		if th.ID == "" {
			t.Fatalf("expected non-empty thread ID")
		}
		if seen[th.ID] {
			t.Fatalf("duplicate thread ID %q survived ApplyPreferences", th.ID)
		}
		seen[th.ID] = true
	}

	// Next generated IDs must never collide with restored IDs (including th-120).
	for i := 0; i < 30; i++ {
		id := app.nextID("th")
		if seen[id] {
			t.Fatalf("nextID generated colliding thread ID %q", id)
		}
		seen[id] = true
	}

	// Selecting the second thread must mark ONLY its own worktree group active.
	betaID := app.Threads[1].ID
	groupsA := app.groupThreadsByWorktree(app.Repos[0], []*Thread{app.Threads[0]}, betaID)
	groupsB := app.groupThreadsByWorktree(app.Repos[1], []*Thread{app.Threads[1]}, betaID)
	if groupsA[0].containsActive {
		t.Fatalf("expected repo-a worktree NOT active when repo-b thread %q is selected", betaID)
	}
	if !groupsB[0].containsActive {
		t.Fatalf("expected repo-b worktree active when its thread %q is selected", betaID)
	}
}

type scriptedAgentRunner struct {
	mu     sync.Mutex
	onTurn func(req agent.RunRequest, onEvent func(agent.Event))
	doneCh chan struct{}
}

func (s *scriptedAgentRunner) Start(_ context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	go func() {
		s.mu.Lock()
		fn := s.onTurn
		s.mu.Unlock()
		if fn != nil {
			fn(req, onEvent)
		}
		onEvent(agent.Event{Kind: agent.EventDone})
		if s.doneCh != nil {
			s.doneCh <- struct{}{}
		}
	}()
	return &agent.RunHandle{}, nil
}

func TestInlineDiffOnlyAttachesToTurnsThatModifyFiles(t *testing.T) {
	repoDir := t.TempDir()
	runGit := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=MyCode Test",
			"GIT_AUTHOR_EMAIL=test@mycode.local",
			"GIT_COMMITTER_NAME=MyCode Test",
			"GIT_COMMITTER_EMAIL=test@mycode.local",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v in %s: %v\n%s", args, dir, err, string(out))
		}
	}
	runGit(repoDir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repoDir, "existing.go"), []byte("package demo\n\nconst V = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "notes.md"), []byte("# Notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(repoDir, "add", "existing.go", "notes.md")
	runGit(repoDir, "commit", "-m", "init")

	wtDir := filepath.Join(t.TempDir(), "wt-existing")
	runGit(repoDir, "worktree", "add", "-b", "feat/pre-existing", wtDir, "main")

	// Pre-existing modification in the worktree BEFORE the user runs a read-only turn.
	if err := os.WriteFile(filepath.Join(wtDir, "existing.go"), []byte("package demo\n\nconst V = 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	runner := &scriptedAgentRunner{doneCh: make(chan struct{}, 4)}
	app := NewApp()
	app.DisableLiveTerminal()
	t.Cleanup(app.Close)
	app.Runner = runner

	repo, err := app.AddLocalRepo(repoDir)
	if err != nil {
		t.Fatalf("AddLocalRepo failed: %v", err)
	}

	// Simulate an agent thread on the dirty worktree whose th.Files has NOT even been
	// populated yet (matching a newly opened agent session in an existing worktree).
	th := &Thread{
		ID:           app.nextID("th"),
		RepoID:       repo.ID,
		Title:        "feat/pre-existing",
		Branch:       "feat/pre-existing",
		BaseBranch:   "main",
		WorktreePath: wtDir,
		Provider:     ProviderCodex,
		ModelLabel:   "Codex",
		Status:       StatusReady,
		IsDemo:       false,
	}
	app.Threads = []*Thread{th}
	app.ActiveThreadID = th.ID
	app.Panes[0].Tabs[0].ThreadID = th.ID

	// Turn 1: strictly read-only Q&A (0 files edited).
	runner.onTurn = func(req agent.RunRequest, onEvent func(agent.Event)) {
		onEvent(agent.Event{Kind: agent.EventToolStart, ToolID: "c1", ToolKind: "command", ToolLabel: `Run sed -n '1,10p' notes.md`})
		onEvent(agent.Event{Kind: agent.EventToolEnd, ToolID: "c1", ToolDetail: "# Notes"})
		onEvent(agent.Event{Kind: agent.EventText, Text: "This is a demo project."})
	}
	reply1 := &Message{ID: app.nextID("msg-a"), ThinkingLive: true}
	th.Messages = append(th.Messages, &Message{ID: app.nextID("msg-u"), IsUser: true, Text: "What is this project?"}, reply1)
	app.launchAgentTurn(th, reply1, "What is this project?")

	select {
	case <-runner.doneCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for read-only turn")
	}

	// Wait for post-turn refreshThreadDiffsAsync to finish updating th.Files.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		app.testMu.Lock()
		n := len(th.Files)
		app.testMu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	app.testMu.Lock()
	fileCountAfterReadOnly := len(th.Files)
	inlineAfterReadOnly := reply1.InlineDiff
	app.testMu.Unlock()

	if fileCountAfterReadOnly != 1 {
		t.Fatalf("expected worktree inspector th.Files to still track 1 pre-existing file, got %d", fileCountAfterReadOnly)
	}
	if inlineAfterReadOnly != nil {
		t.Fatalf("read-only turn must NOT attach InlineDiff card for pre-existing worktree changes, got %+v", inlineAfterReadOnly)
	}

	// Turn 2: modifies notes.md -> must attach InlineDiff scoped ONLY to notes.md.
	runner.mu.Lock()
	runner.onTurn = func(req agent.RunRequest, onEvent func(agent.Event)) {
		_ = os.WriteFile(filepath.Join(req.WorktreePath, "notes.md"), []byte("# Notes\n\nAdded by turn 2.\n"), 0o644)
		onEvent(agent.Event{Kind: agent.EventText, Text: "Updated notes.md."})
	}
	runner.mu.Unlock()

	reply2 := &Message{ID: app.nextID("msg-a"), ThinkingLive: true}
	th.Messages = append(th.Messages, &Message{ID: app.nextID("msg-u"), IsUser: true, Text: "Update notes.md"}, reply2)
	app.launchAgentTurn(th, reply2, "Update notes.md")

	select {
	case <-runner.doneCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for editing turn")
	}

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		app.testMu.Lock()
		ready := len(th.Files) == 2 && reply2.InlineDiff != nil
		app.testMu.Unlock()
		if ready {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	app.testMu.Lock()
	inlineAfterEdit := reply2.InlineDiff
	totalFiles := len(th.Files)
	app.testMu.Unlock()

	if totalFiles != 2 {
		t.Fatalf("expected 2 total worktree diff files after turn 2, got %d", totalFiles)
	}
	if inlineAfterEdit == nil {
		t.Fatalf("expected editing turn to attach InlineDiff")
	}
	scoped := inlineDiffFiles(th, inlineAfterEdit)
	if len(scoped) != 1 || scoped[0].Path != "notes.md" {
		t.Fatalf("expected turn 2 inline diff card to show ONLY notes.md, got %+v", scoped)
	}
}

func TestWorkspaceKeyboardShortcutsAndMicroInteractions(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")

	// 1. Cmd+2 switches to second tab; Cmd+1 returns to first tab.
	pane := app.focusedPane()
	if len(pane.Tabs) < 2 {
		t.Fatalf("expected at least 2 seeded tabs, got %d", len(pane.Tabs))
	}
	tester.Key(ui.Cmd, ui.Key2)
	if pane.ActiveTab != 1 {
		t.Fatalf("expected Cmd+2 to switch to tab 1, got %d", pane.ActiveTab)
	}
	tester.Key(ui.Cmd, ui.Key1)
	if pane.ActiveTab != 0 {
		t.Fatalf("expected Cmd+1 to switch back to tab 0, got %d", pane.ActiveTab)
	}

	// 2. Cmd+[ / Cmd+] navigates Back / Forward across thread history.
	if err := tester.Click("Fix concurrent JWT refresh race condition"); err != nil {
		t.Fatalf("select second thread: %v", err)
	}
	secondID := app.ActiveThreadID
	tester.Key(ui.Cmd, ui.KeyBracketLeft)
	if app.ActiveThreadID == secondID {
		t.Fatalf("expected Cmd+[ to navigate back from %q", secondID)
	}
	tester.Key(ui.Cmd, ui.KeyBracketRight)
	if app.ActiveThreadID != secondID {
		t.Fatalf("expected Cmd+] to navigate forward to %q, got %q", secondID, app.ActiveThreadID)
	}

	// 3. Clicking the subheader branch pill copies the branch name to clipboard.
	curBranch := app.activeThread().Branch
	if err := tester.Click("Copy branch " + curBranch); err != nil {
		t.Fatalf("click subheader branch pill: %v", err)
	}
	if got := tester.Clipboard(); got != curBranch {
		t.Fatalf("expected clipboard %q after clicking branch pill, got %q", curBranch, got)
	}

	// 4. Esc in Settings clears search first, then exits Settings on second Esc.
	app.OpenSettings()
	app.SettingsSearch = "tmux"
	tester.Frame()
	tester.Key(0, ui.KeyEscape)
	if !app.ShowSettings || app.SettingsSearch != "" {
		t.Fatalf("expected first Esc to clear SettingsSearch while keeping Settings open, ShowSettings=%v search=%q", app.ShowSettings, app.SettingsSearch)
	}
	tester.Key(0, ui.KeyEscape)
	if app.ShowSettings {
		t.Fatalf("expected second Esc to close Settings")
	}

	// 5. Advance animation clock to confirm transitions settle cleanly.
	tester.Advance(300 * time.Millisecond)
}

func TestArcUIInteractionsCommandPaletteCopyConfirmAndApprovalKey(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")

	// 1. Global Cmd+K opens Command Palette; filtering + clicking jumps straight to Settings -> Appearance.
	tester.Key(ui.Cmd, ui.KeyK)
	if !app.CommandPalette.Open {
		t.Fatalf("expected Cmd+K to open Command Palette")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(260 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-command-palette-zh.png"), tester.Image())
	}
	app.CommandPalette.Query = "外观"
	app.Sync()
	tester.Frame()
	if err := tester.Click("设置 · 外观"); err != nil {
		t.Fatalf("click filtered Command Palette item: %v", err)
	}
	if app.CommandPalette.Open {
		t.Fatalf("expected Command Palette closed after running command")
	}
	if !app.ShowSettings || app.SettingsSection != settingsSecAppearance {
		t.Fatalf("expected Settings -> Appearance open, ShowSettings=%v sec=%d", app.ShowSettings, app.SettingsSection)
	}
	tester.Key(0, ui.KeyEscape)
	if app.ShowSettings {
		t.Fatalf("expected Settings closed on Esc")
	}

	// 2. Copy morph: clicking branch pill sets copied state and auto-resets after 1.6s.
	curBranch := app.activeThread().Branch
	branchKey := "branch-" + app.activeThread().ID
	if err := tester.Click("Copy branch " + curBranch); err != nil {
		t.Fatalf("click branch pill: %v", err)
	}
	if _, ok := app.copiedUntil[branchKey]; !ok {
		t.Fatalf("expected inline Copy morph timer armed for %q", branchKey)
	}
	tester.Advance(1700 * time.Millisecond)
	if _, ok := app.copiedUntil[branchKey]; ok {
		t.Fatalf("expected Copy morph state to auto-reset after 1.6s")
	}

	// 3. Confirm morph timeout: arming repo removal in "..." menu auto-disarms after 3s without deleting.
	if err := tester.Click("acme/web-console 的项目选项"); err != nil {
		t.Fatalf("open repo options menu: %v", err)
	}
	if err := tester.Click("移除项目"); err != nil {
		t.Fatalf("arm repo confirm morph: %v", err)
	}
	if len(app.Repos) != 2 {
		t.Fatalf("expected repo not removed on first click")
	}
	tester.Advance(3200 * time.Millisecond)
	if len(app.Repos) != 2 {
		t.Fatalf("expected repo still present after confirm timeout")
	}
	if err := tester.Click("移除项目"); err != nil {
		t.Fatalf("re-arm repo confirm morph after timeout: %v", err)
	}
	if len(app.Repos) != 2 {
		t.Fatalf("expected re-arm after 3s timeout, not immediate delete")
	}
	tester.Key(0, ui.KeyEscape)

	// 4. Pending ApprovalCard approves immediately on Cmd+Enter when no text input is focused.
	var pending *ApprovalCard
	for _, m := range app.activeThread().Messages {
		if ap := m.pendingApproval(); ap != nil {
			pending = ap
			break
		}
	}
	if pending == nil {
		t.Fatalf("expected seeded pending ApprovalCard on active thread")
	}
	tester.Key(ui.Cmd, ui.KeyEnter)
	if pending.State != ApprovalApproved {
		t.Fatalf("expected Cmd+Enter shortcut to approve pending ApprovalCard, got state=%v", pending.State)
	}
}

func TestEmptyThreadCanvasDisplaysAndFillsComposer(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	th := app.activeThread()
	th.Messages = nil
	app.Sync()
	tester.Frame()
	tester.Advance(220 * time.Millisecond)

	if !tester.HasText("在 api-rate-limit 开始对话") {
		t.Fatalf("expected empty worktree canvas heading to be visible")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-empty-thread-light-zh.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		tester.Advance(260 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-empty-thread-dark-zh.png"), tester.Image())
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
	}

	wantPrompt := "了解这个项目的架构、目录结构和核心入口"
	if err := tester.Click(wantPrompt); err != nil {
		t.Fatalf("click quick-start prompt card: %v", err)
	}
	if got := app.activeTab().ComposerInput; got != wantPrompt {
		t.Fatalf("expected ComposerInput %q after clicking quick prompt, got %q", wantPrompt, got)
	}
}

func TestLiveWorkLogCanCollapseAndReExpandDuringExecution(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	th := app.activeThread()
	msg := &Message{
		ID:           "m-live-collapse",
		ThinkingLive: true,
	}
	th.Status = StatusRunning
	th.Messages = []*Message{
		{ID: "m-live-u", IsUser: true, Text: "Inspect issue 810"},
		msg,
	}

	// Simulate streaming reasoning + tool/command events while the turn is still running.
	app.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventThinking, Text: "Reasoning body while running"}, nil, false)
	app.applyAgentEvent(th, msg, agent.Event{
		Kind:       agent.EventToolStart,
		ToolID:     "tc-live-1",
		ToolKind:   "command",
		ToolLabel:  "run_command gh issue view 810",
		ToolDetail: "issue details output",
	}, nil, false)
	app.applyAgentEvent(th, msg, agent.Event{
		Kind:       agent.EventToolStart,
		ToolID:     "tc-live-2",
		ToolKind:   "file",
		ToolLabel:  "read_file README.md",
		ToolDetail: "# README",
	}, nil, false)
	tester.Frame()

	// Outer work-log and tool rail start expanded during live execution; nested Reasoning defaults collapsed.
	if !tester.HasExactText(shortModelTag(th)) {
		t.Error("the session row should restore its model tag when the waiting badge clears")
	}
	if tester.HasText("Reasoning body while running") {
		t.Fatalf("expected live reasoning body collapsed by default")
	}
	if !tester.HasText("正在运行 gh issue view 810") {
		t.Fatalf("expected live semantic tool row visible initially")
	}

	// 1. Expand and re-collapse nested Reasoning while still running.
	if err := tester.Click("推理"); err != nil {
		t.Fatalf("click 推理 to expand during execution: %v", err)
	}
	if !tester.HasText("Reasoning body while running") {
		t.Fatalf("expected reasoning body expanded after clicking 推理 during execution")
	}
	if err := tester.Click("推理"); err != nil {
		t.Fatalf("click 推理 to re-collapse during execution: %v", err)
	}
	if tester.HasText("Reasoning body while running") {
		t.Fatalf("expected reasoning body re-collapsed after second click")
	}

	// 2. Collapse Level-1 tool group while still running, stream another tool, verify it stays collapsed.
	groupSummary := "正在调用 2 个工具"
	if err := tester.Click(groupSummary); err != nil {
		t.Fatalf("click tool summary header to collapse during execution: %v", err)
	}
	if msg.Tools.Open || tester.HasText("正在运行 gh issue view 810") {
		t.Fatalf("expected tool rail collapsed after clicking %q during execution (Open=%v)", groupSummary, msg.Tools.Open)
	}
	app.applyAgentEvent(th, msg, agent.Event{
		Kind:      agent.EventToolStart,
		ToolID:    "tc-live-3",
		ToolKind:  "command",
		ToolLabel: "run_command git status --short && go test ./internal/...",
	}, nil, false)
	tester.Frame()
	if msg.Tools.Open || tester.HasText("正在运行 gh issue view 810") {
		t.Fatalf("expected user-collapsed tool rail to stay collapsed as new tools stream in")
	}
	// While collapsed, the actively running command previews right beside the summary header.
	if !tester.HasText("正在运行 git status --short && go test ./internal/...") {
		t.Fatalf("expected live active command preview beside collapsed summary header")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		app.ThemeMode = 2
		tester.Frame()
		tester.Advance(650 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-live-shimmer-collapsed-dark-zh.png"), tester.Image())
		app.ThemeMode = 1
		tester.Frame()
		tester.Advance(400 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-live-shimmer-collapsed-light-zh.png"), tester.Image())
	}

	// Re-expand Level-1 tool group by clicking the right-hand shimmering command preview (verifies full-row hit target).
	updatedSummary := "正在调用 3 个工具"
	if err := tester.Click("正在运行 git status --short && go test ./internal/..."); err != nil {
		t.Fatalf("click live preview on right side of full-width header to re-expand: %v", err)
	}
	if !msg.Tools.Open || !tester.HasText("正在运行 gh issue view 810") {
		t.Fatalf("expected tool rail re-expanded after clicking right side of header")
	}

	// 3. Collapse and re-expand outer Level-0 "正在思考1s..." header while still running.
	clickDuringOutput(t, tester, "正在思考1s...", func() {
		app.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventToolUpdate, ToolID: "tc-live-3", ToolDetail: "Sample output"}, nil, false)
	})
	if tester.HasText(updatedSummary) {
		t.Fatalf("expected outer live work-log collapsed after clicking 正在思考1s...")
	}
	if err := tester.Click("正在思考1s..."); err != nil {
		t.Fatalf("click 正在思考1s... to re-expand outer live work-log: %v", err)
	}
	if !tester.HasText(updatedSummary) {
		t.Fatalf("expected outer live work-log re-expanded after second click")
	}
}

func TestChangedFilesCardDisplaysSummaryAndOpensDiffPanel(t *testing.T) {
	app, tester := newHeadlessApp(true, "zh-Hans")
	tester.Frame()
	tester.Advance(260 * time.Millisecond)

	// Compact changed-files card must show file count header, directory, and extension badge (no fake approval UI).
	if tester.HasText("批准前不会合并任何改动。") || tester.HasText("退回") {
		t.Fatalf("expected obsolete inline diff approval footer to be removed")
	}
	if !tester.HasText("2 个已更改的文件") {
		t.Fatalf("expected changed files count header '2 个已更改的文件'")
	}
	if !tester.HasText("internal/middleware") || !tester.HasText("internal/api") || !tester.HasText("routes.go") || !tester.HasText("· GO") {
		t.Fatalf("expected project-relative paths and uppercase extension badges on changed-files rows")
	}
	if dirRect, ok := tester.Find("internal/api"); ok {
		if rowRect, ok2 := tester.Find("routes.go"); ok2 {
			if dirRect.X < rowRect.X || dirRect.X > rowRect.X+60 {
				t.Fatalf("expected project-relative dir prefix directly after icon on left, got dir.X=%.1f row.X=%.1f", dirRect.X, rowRect.X)
			}
		}
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-changed-files-card-dark-zh.png"), tester.Image())
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
		tester.Advance(260 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-changed-files-card-light-zh.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		tester.Advance(260 * time.Millisecond)
	}

	// Clicking routes.go opens the right-hand Diff drawer directly on routes.go (index 1).
	if err := tester.Click("routes.go"); err != nil {
		t.Fatalf("click routes.go changed-file row: %v", err)
	}
	if !app.ShowDiff || app.ActiveFileIdx != 1 {
		t.Fatalf("expected ShowDiff=true and ActiveFileIdx=1, got show=%v idx=%d", app.ShowDiff, app.ActiveFileIdx)
	}
}

func TestChangedFilesCardPreservesFullFilenameAndStripsProjectRoot(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	defer app.Close()

	th := app.activeThread()
	if th == nil {
		t.Fatalf("expected active thread")
	}
	th.WorktreePath = "/Users/dev/workspace/myproj"

	// Unit-check root stripping: README.md, docs/plan.md, and deep relative paths.
	cases := []struct {
		rawPath  string
		wantDir  string
		wantBase string
		wantFull string
	}{
		{"/Users/dev/workspace/myproj/README.md", "", "README.md", "README.md"},
		{"/Users/dev/workspace/myproj/docs/plan.md", "docs", "plan.md", "docs/plan.md"},
		{"./docs/plan.md", "docs", "plan.md", "docs/plan.md"},
		{"mycode/mycode-app/android/app/src/main/java/com/xiaoxi/mycode/ui/screens/ThreadDetailScreen.kt",
			"mycode/mycode-app/android/app/src/main/java/com/xiaoxi/mycode/ui/screens",
			"ThreadDetailScreen.kt",
			"mycode/mycode-app/android/app/src/main/java/com/xiaoxi/mycode/ui/screens/ThreadDetailScreen.kt"},
	}
	for _, tc := range cases {
		dir, base, full := app.changedFileProjectRelPath(th, &DiffFile{Name: filepath.Base(tc.rawPath), Path: tc.rawPath})
		if dir != tc.wantDir || base != tc.wantBase || full != tc.wantFull {
			t.Fatalf("changedFileProjectRelPath(%q) = (%q, %q, %q), want (%q, %q, %q)",
				tc.rawPath, dir, base, full, tc.wantDir, tc.wantBase, tc.wantFull)
		}
	}

	// Render a very deep Java/Kotlin path in a compact window and ensure the filename is never crushed to "T...".
	deepPath := "mycode/mycode-app/android/app/src/main/java/com/xiaoxi/mycode/ui/screens/ThreadDetailScreen.kt"
	deepFile := &DiffFile{Name: "ThreadDetailScreen.kt", Path: deepPath, Added: 90, Deleted: 34}
	rootFile := &DiffFile{Name: "README.md", Path: "/Users/dev/workspace/myproj/README.md", Added: 5, Deleted: 1}
	th.Files = []*DiffFile{deepFile, rootFile}
	th.Messages = []*Message{
		{ID: "u-deep", IsUser: true, Text: "check paths"},
		{ID: "a-deep", Text: "done", InlineDiff: &InlineDiffBlock{Paths: []string{deepPath, rootFile.Path}, Files: []*DiffFile{deepFile, rootFile}}},
	}
	app.markChat()
	tester.Resize(900, 720)
	tester.Frame()

	dirRect, ok := tester.Find("mycode/mycode-app/android/app/src/main/java/com/xiaoxi/mycode/ui/screens")
	if !ok {
		t.Fatalf("expected deep relative directory prefix rendered")
	}
	plusRect, ok := tester.Find("+90")
	if !ok {
		t.Fatalf("expected +90 diff stat rendered")
	}
	// The space between dir end and +90 must leave ample room for the full "ThreadDetailScreen.kt" filename (~135px),
	// proving the directory prefix shrunk while the filename stayed NoShrink.
	availForName := plusRect.X - (dirRect.X + dirRect.W)
	if availForName < 110 {
		t.Fatalf("expected full untruncated width (>=110px) for ThreadDetailScreen.kt between dir end (%.1f) and +90 (%.1f), got %.1f",
			dirRect.X+dirRect.W, plusRect.X, availForName)
	}
	if !tester.HasText("README.md") || tester.HasText("/Users/dev/workspace/myproj") {
		t.Fatalf("expected README.md without project root prefix")
	}
}

func TestChangedFilesCardBoundsHeightAndScrollsOverflow(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	th := app.activeThread()
	if th == nil {
		t.Fatalf("expected active thread")
	}

	const fileCount = 22
	files := make([]*DiffFile, 0, fileCount)
	paths := make([]string, 0, fileCount)
	for i := 0; i < fileCount; i++ {
		name := fmt.Sprintf("file-%02d.go", i)
		relPath := fmt.Sprintf("internal/pkg/%s", name)
		paths = append(paths, relPath)
		df := newDiffFile(name, relPath, "M", "package pkg\n", fmt.Sprintf("package pkg\n// edit %d\n", i))
		df.Added = i + 1
		df.Deleted = 1
		files = append(files, df)
	}
	th.Files = files
	th.Messages = []*Message{
		{
			ID:     "m-many-files",
			IsUser: false,
			Text:   "Updated 22 files.",
			InlineDiff: &InlineDiffBlock{
				Paths: paths,
				Files: files,
			},
		},
		{
			ID:     "m-after-card",
			IsUser: true,
			Text:   "AFTER_CHANGED_FILES",
		},
	}

	app.Sync()
	tester.Frame()
	tester.Advance(260 * time.Millisecond)

	hdrRect, ok := tester.Find("22 个已更改的文件")
	if !ok {
		t.Fatalf("expected header '22 个已更改的文件' rendered")
	}
	afterRect, ok := tester.Find("AFTER_CHANGED_FILES")
	if !ok {
		t.Fatalf("expected trailing marker message rendered")
	}
	cardSpan := afterRect.Y - hdrRect.Y
	if cardSpan > 320 {
		t.Fatalf("expected changed-files card height to be bounded for %d files, got header-to-next-message span %.1f", fileCount, cardSpan)
	}

	// Overflowing rows below the bounded viewport must be clipped until scrolled.
	if err := tester.Click("file-21.go"); err == nil {
		t.Fatalf("expected file-21.go to be clipped outside the initial scroll viewport before scrolling")
	}

	// Scroll inside the changed-files list down to reveal the last file while keeping the header pinned.
	firstRect, ok := tester.Find("file-00.go")
	if !ok {
		t.Fatalf("expected file-00.go rendered")
	}
	scrollX := firstRect.X + firstRect.W/2
	scrollY := firstRect.Y + firstRect.H/2
	tester.Scroll(ui.Point{X: scrollX, Y: scrollY}, 0, 900)
	if _, mounted := tester.Find("file-21.go"); !mounted {
		t.Fatal("expected the last row to mount after scrolling")
	}
	if _, mounted := tester.Find("file-00.go"); mounted {
		t.Fatal("expected the first row to leave the virtualized viewport")
	}

	hdrAfterScroll, ok := tester.Find("22 个已更改的文件")
	if !ok || hdrAfterScroll.Y != hdrRect.Y {
		t.Fatalf("expected changed-files header to stay pinned while scrolling list (before=%.1f, after=%.1f)", hdrRect.Y, hdrAfterScroll.Y)
	}

	if err := tester.Click("file-21.go"); err != nil {
		t.Fatalf("expected file-21.go to be clickable after scrolling list: %v", err)
	}
	if !app.ShowDiff || app.ActiveFileIdx != fileCount-1 {
		t.Fatalf("expected ShowDiff=true and ActiveFileIdx=%d after clicking scrolled file-21.go, got show=%v idx=%d", fileCount-1, app.ShowDiff, app.ActiveFileIdx)
	}
	// Opening the Diff drawer reparents the chat area; TrackScroll must keep the scrolled list offset intact.
	paneID := app.focusedPane().ID
	if gotY := th.Messages[0].InlineDiff.scrollState(paneID).Y(); gotY <= 0 {
		t.Fatalf("expected changed-files scroll offset preserved after opening Diff drawer, got Y=%.1f", gotY)
	}

	// Capture Light & Dark PNG snapshots when MYCODE_SCREENSHOT_DIR is set (show both scrolled and top views).
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		app.ShowDiff = false
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
		tester.Advance(260 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-changed-files-scroll-light-zh.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		tester.Advance(260 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-changed-files-scroll-dark-zh.png"), tester.Image())
	}

	// Verify split-pane rendering with the same thread does not cause duplicate widget keys.
	app.ToggleSplit()
	tester.Frame()
}

func TestBlankCanvasProjectAndModelPickerSearchInputsWork(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	if err := tester.Click("在 acme/web-console 中新建会话"); err != nil {
		t.Fatalf("open direct blank session for acme/web-console: %v", err)
	}
	tester.Advance(260 * time.Millisecond)

	// 1. Open Project picker and verify switching between projects and Quick Chat.
	if err := tester.Click("acme/web-console ▾"); err != nil {
		t.Fatalf("open project picker: %v", err)
	}
	if err := tester.Click("acme/api-server"); err != nil {
		t.Fatalf("pick acme/api-server: %v", err)
	}
	if app.Repos[app.activeTab().NewRepoIdx%len(app.Repos)].Name != "acme/api-server" {
		t.Fatalf("expected selected project acme/api-server")
	}

	// 2. Open Agent & Model dropdown, switch vendor tab to Antigravity, verify Gemini 4 Neon, then Escape to close.
	if err := tester.Click("Claude ▾"); err != nil {
		t.Fatalf("open model picker: %v", err)
	}
	tester.Advance(260 * time.Millisecond)
	if !app.ModelPicker.Open {
		t.Fatalf("expected ModelPicker open")
	}
	if err := tester.Click("Antigravity ›"); err != nil {
		t.Fatalf("switch vendor tab to Antigravity: %v", err)
	}
	if !tester.HasText("Gemini 4 Neon") {
		t.Fatalf("expected Antigravity models showing Gemini 4 Neon")
	}
	tester.Key(0, ui.KeyEscape)
	if app.ModelPicker.Open {
		t.Fatalf("expected Escape to close model picker")
	}
}

type mockInteractiveApprovalRunner struct {
	mu           sync.Mutex
	gotDecisions []agent.ApprovalDecision
}

func (r *mockInteractiveApprovalRunner) Start(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	done := make(chan struct{})
	decisionCh := make(chan agent.ApprovalDecision, 1)
	cancelCtx, cancel := context.WithCancel(ctx)

	go func() {
		defer close(done)
		onEvent(agent.Event{
			Kind:       agent.EventToolStart,
			ToolID:     "call-pr-1",
			ToolKind:   "search",
			ToolLabel:  "run_command gh pr create --repo demo/repo",
			ToolDetail: `{"CommandLine":"gh pr create --repo demo/repo"}`,
		})
		onEvent(agent.Event{
			Kind:             agent.EventApproval,
			ToolID:           "call-pr-1",
			ApprovalID:       "acp-ap-1",
			ApprovalRisk:     "high",
			ApprovalHeadline: "Run gh pr create --repo demo/repo",
			ApprovalNote:     "Create pull request",
			ApprovalParams: []agent.ApprovalParam{
				{Key: "Tool", Value: "run_command"},
				{Key: "Command", Value: "gh pr create --repo demo/repo"},
			},
		})
		select {
		case dec := <-decisionCh:
			r.mu.Lock()
			r.gotDecisions = append(r.gotDecisions, dec)
			r.mu.Unlock()
			code := 0
			if dec == agent.ApprovalDeny {
				code = 1
			}
			onEvent(agent.Event{
				Kind:         agent.EventToolEnd,
				ToolID:       "call-pr-1",
				ToolExitCode: &code,
				ToolDetail:   "Command exited with code 0",
			})
			onEvent(agent.Event{Kind: agent.EventText, Text: "PR created after approval."})
		case <-cancelCtx.Done():
		}
		onEvent(agent.Event{Kind: agent.EventDone})
	}()

	return agent.NewInteractiveRunHandle(cancel, done, func(approvalID string, decision agent.ApprovalDecision) bool {
		if approvalID != "acp-ap-1" {
			return false
		}
		select {
		case decisionCh <- decision:
			return true
		default:
			return false
		}
	}), nil
}

func TestInteractiveRunnerApprovalCardResolvesRunHandle(t *testing.T) {
	app, tester := newHeadlessApp(true, "zh-Hans")
	runner := &mockInteractiveApprovalRunner{}
	app.Runner = runner

	th := app.activeThread()
	if th == nil {
		t.Fatal("expected active thread")
	}
	th.Messages = nil
	msg := &Message{ID: "msg-live-ap", ThinkingLive: true}
	th.Messages = append(th.Messages, msg)

	app.launchAgentTurn(th, msg, "open PR")

	frameUntil(t, tester, "pending approval", func() bool {
		return msg.pendingApproval() != nil && th.Status == StatusWaiting
	})

	tester.Frame()
	if !tester.HasText("运行 gh pr create --repo demo/repo") {
		t.Fatalf("expected localized semantic ApprovalCard headline to be visible")
	}

	if err := tester.Click("批准工具调用"); err != nil {
		t.Fatalf("click approve button on ApprovalCard: %v", err)
	}

	frameUntil(t, tester, "approved turn completion", func() bool {
		return th.Status == StatusReady && strings.Contains(msg.Text, "PR created after approval.")
	})

	tester.Advance(260 * time.Millisecond)
	runner.mu.Lock()
	defer runner.mu.Unlock()
	if len(runner.gotDecisions) != 1 || runner.gotDecisions[0] != agent.ApprovalAllowOnce {
		t.Fatalf("expected runner to receive ApprovalAllowOnce, got %v", runner.gotDecisions)
	}
	if !tester.HasText("PR created after approval.") {
		t.Fatalf("expected post-approval reply text to render, got msg.Text=%q", msg.Text)
	}
	// Resolved approval pill must NOT linger below the final answer when a Work Log exists;
	// instead it is recorded cleanly on the matching tool row inside the Work Log.
	if tester.HasText("Run gh pr create --repo demo/repo") {
		t.Fatalf("expected resolved ApprovalCard to be dismissed from below the final answer")
	}
	if msg.Tools == nil || len(msg.Tools.Items) == 0 || msg.Tools.Items[0].Approval != "approved" {
		t.Fatalf("expected approval outcome recorded on work-log tool item, got %+v", msg.Tools)
	}
	msg.WorkOpen = true
	msg.Tools.Open = true
	app.Sync()
	tester.Frame()
	if !tester.HasText("✓ 已批准") {
		t.Fatalf("expected '✓ 已批准' badge inside expanded work-log tool row")
	}
}

func TestStreamingTextChunksDoNotInjectSpuriousNewlines(t *testing.T) {
	app, _ := newHeadlessApp(true, "zh-Hans")
	t.Cleanup(app.Close)
	th := app.activeThread()
	msg := &Message{ID: "msg-stream-chunks", ThinkingLive: true}

	chunks := []string{
		"PR",
		" 已成功创建：https://example.com/pr/814",
		"\n- **分支",
		"**: `feat/demo` → `v2`",
		"\n- **标题**：`fix",
		"(editor): keep caret after checkbox`",
	}
	for _, ch := range chunks {
		app.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventText, Text: ch}, nil, false)
	}

	want := "PR 已成功创建：https://example.com/pr/814\n- **分支**: `feat/demo` → `v2`\n- **标题**：`fix(editor): keep caret after checkbox`"
	if msg.Text != want {
		t.Fatalf("unexpected streamed text:\ngot:  %q\nwant: %q", msg.Text, want)
	}

	// Only when a tool phase intervenes between two text blocks should a paragraph break be inserted.
	app.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventToolStart, ToolID: "t1", ToolLabel: "run_command git status"}, nil, false)
	app.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventText, Text: "Follow-up after tool."}, nil, false)
	if !strings.HasSuffix(msg.Text, "\n\nFollow-up after tool.") {
		t.Fatalf("expected paragraph break after tool phase, got %q", msg.Text)
	}
}

func TestRemembersLastSelectedModelAcrossBlankTabAndRestart(t *testing.T) {
	app, tester := newHeadlessApp(true, "zh-Hans")
	prefsPath := filepath.Join(t.TempDir(), "prefs.json")
	app.PrefsPath = prefsPath
	for i := range app.Repos {
		if app.Repos[i].ID == "repo-2" {
			app.Repos[i].IsDemo = false
		}
	}

	// 1. Open blank session for acme/web-console and pick Antigravity Gemini 4 Neon (High).
	if err := tester.Click("在 acme/web-console 中新建会话"); err != nil {
		t.Fatalf("open blank session for repo-2: %v", err)
	}
	tester.Advance(260 * time.Millisecond)
	if err := tester.Click("Claude ▾"); err != nil {
		t.Fatalf("open model picker: %v", err)
	}
	if err := tester.Click("Antigravity ›"); err != nil {
		t.Fatalf("select Antigravity provider: %v", err)
	}
	if err := tester.Click("Gemini 4 Neon"); err != nil {
		t.Fatalf("select Gemini 4 Neon: %v", err)
	}
	if err := tester.Click("极高"); err != nil {
		t.Fatalf("select 极高 effort: %v", err)
	}
	app.activeTab().NewPrompt = "persist model choice"
	app.createThreadInTab(app.focusedPane(), app.activeTab())
	app.Sync()

	// 2. Opening a new blank tab inherits the remembered provider & model.
	blank := app.openBlankTab(app.focusedPane())
	if blank.NewProvider != ProviderAntigravity || blank.NewModelID != "gemini-4-neon-xhigh" {
		t.Fatalf("expected blank tab to inherit Antigravity gemini-4-neon-xhigh, got provider=%q model=%q", blank.NewProvider, blank.NewModelID)
	}

	// 3. Reload preferences into a fresh App (simulating restart) and verify persistence.
	loaded, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	app2 := NewApp()
	app2.DisableLiveTerminal()
	app2.ApplyPreferences(prefsPath, loaded)
	blank2 := app2.newBlankTab()
	if blank2.NewProvider != ProviderAntigravity || blank2.NewModelID != "gemini-4-neon-xhigh" {
		t.Fatalf("expected persisted provider/model after restart, got prov=%q model=%q", blank2.NewProvider, blank2.NewModelID)
	}
}

func TestLiveReasoningDefaultsCollapsedAndExpandsOnClick(t *testing.T) {
	app, tester := newHeadlessApp(true, "zh-Hans")
	th := app.activeThread()
	th.Messages = nil
	msg := &Message{ID: "msg-rs-def", ThinkingLive: true}
	th.Messages = append(th.Messages, msg)

	app.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventThinking, Text: "Detailed internal thought prose."}, nil, false)
	app.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventToolStart, ToolID: "c1", ToolLabel: "run_command go test ./..."}, nil, false)

	tester.Frame()
	if msg.Reasoning.Open || msg.Tools.Items[0].Open {
		t.Fatalf("expected reasoning block and interleaved reasoning item collapsed by default")
	}
	if tester.HasText("Detailed internal thought prose.") {
		t.Fatalf("expected reasoning prose hidden while collapsed by default")
	}
	if err := tester.Click("推理"); err != nil {
		t.Fatalf("click 推理 row to expand: %v", err)
	}
	if !msg.Tools.Items[0].Open || !tester.HasText("Detailed internal thought prose.") {
		t.Fatalf("expected reasoning prose visible after clicking 推理")
	}
}

func TestStreamRichFeaturesPlanUsageErrorSubagentAndCreatedPR(t *testing.T) {
	app, tester := newHeadlessApp(true, "zh-Hans")
	var openedURL string
	app.openURLFunc = func(u string) { openedURL = u }

	th := app.activeThread()
	if th == nil {
		t.Fatal("expected active thread")
	}
	th.Messages = nil
	msg := &Message{ID: "msg-rich-1", ThinkingLive: true}
	th.Messages = append(th.Messages, msg)

	app.applyAgentEvent(th, msg, agent.Event{
		Kind: agent.EventPlan,
		PlanSteps: []agent.PlanStep{
			{Title: "Inspect stream parsers", Status: "done"},
			{Title: "Open pull request", Status: "in_progress"},
		},
	}, nil, false)
	app.applyAgentEvent(th, msg, agent.Event{
		Kind:      agent.EventToolStart,
		ToolID:    "sub-1",
		ToolKind:  "subagent",
		ToolLabel: "subagent · Codebase Researcher",
	}, nil, false)
	app.applyAgentEvent(th, msg, agent.Event{
		Kind:         agent.EventToolStart,
		ToolID:       "edit-fail-1",
		ToolParentID: "sub-1",
		ToolKind:     "edit",
		ToolLabel:    "edit_file readonly.go",
	}, nil, false)
	app.applyAgentEvent(th, msg, agent.Event{
		Kind:       agent.EventToolEnd,
		ToolID:     "edit-fail-1",
		ToolError:  true,
		ToolDetail: "PermissionError: file is read-only",
	}, nil, false)
	app.applyAgentEvent(th, msg, agent.Event{
		Kind:        agent.EventToolStart,
		ToolID:      "pr-1",
		ToolKind:    "search",
		ToolLabel:   "Run gh pr create",
		ToolCommand: `/bin/zsh -lc 'gh pr create --title "Synthetic update"'`,
	}, nil, false)
	tester.Frame()
	zero := 0
	app.applyAgentEvent(th, msg, agent.Event{
		Kind:         agent.EventToolEnd,
		ToolID:       "pr-1",
		ToolExitCode: &zero,
		ToolDetail:   "https://github.com/example-owner/example-project/pull/42\nCommand exited with code 0.",
	}, nil, false)
	tester.Frame()
	if !tester.HasText("已创建 example-project#42 · Synthetic update") {
		t.Error("expected the PR link in the reply as soon as the tool finishes")
	}
	app.applyAgentEvent(th, msg, agent.Event{
		Kind: agent.EventStatus,
		Text: "Context compacted",
	}, nil, false)
	app.applyAgentEvent(th, msg, agent.Event{
		Kind:       agent.EventStatus,
		StatusKey:  "chat.grok.subagentFinished",
		ToolDetail: "Checked fixture",
	}, nil, false)
	app.applyAgentEvent(th, msg, agent.Event{
		Kind: agent.EventText,
		Text: "All changes pushed",
	}, nil, false)
	tester.Advance(300 * time.Millisecond)
	clickDuringOutput(t, tester, "已创建 example-project#42 · Synthetic update", func() {
		app.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventText, Text: " and PR opened."}, nil, false)
	})
	if openedURL != "https://github.com/example-owner/example-project/pull/42" {
		t.Error("expected the PR link to work while the reply streams")
	}
	openedURL = ""
	app.applyAgentEvent(th, msg, agent.Event{
		Kind: agent.EventUsage,
		Usage: &agent.UsageStats{
			InputTokens:  12000,
			OutputTokens: 2200,
			TotalTokens:  14200,
			CostUSD:      0.04,
		},
	}, nil, false)
	app.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventDone}, nil, false)
	// Expand work-log so we can also assert failed tool badge and subagent row render.
	msg.WorkOpen = true
	msg.Tools.Open = true
	app.Sync()

	tester.Frame()
	tester.Advance(time.Second)

	if !tester.HasText("任务步骤") || !tester.HasText("1/2") || !tester.HasText("Inspect stream parsers") {
		t.Fatalf("expected live Plan checklist card to render")
	}
	if !tester.HasText("失败") {
		t.Fatalf("expected failed non-shell tool to display red '失败' badge")
	}
	if !tester.HasText("子 Agent") || !tester.HasText("Codebase Researcher") || !tester.HasText("上下文已压缩") {
		t.Fatalf("expected localized semantic subagent and lifecycle status rows in work-log")
	}
	if !tester.HasText("子代理已结束") || msg.Tools.Items[len(msg.Tools.Items)-1].Detail != "Checked fixture" {
		t.Fatal("expected localized Grok status and its detail in the work-log")
	}
	wantUsage := "总计 14.2k · 输入 12.0k · 输出 2.2k · 缓存 0 (利用率 0%) · $0.04"
	if !tester.HasText(wantUsage) {
		t.Fatalf("expected formatted token & cost summary %q in footer", wantUsage)
	}
	if !tester.HasText("已创建 example-project#42 · Synthetic update") {
		t.Fatalf("expected Created PR summary row to render")
	}

	if err := tester.Click("已创建 example-project#42 · Synthetic update"); err != nil {
		t.Fatalf("click Created PR row: %v", err)
	}
	if openedURL != "https://github.com/example-owner/example-project/pull/42" {
		t.Fatalf("expected clicking Created PR row to open PR URL, got %q", openedURL)
	}
}

type committingTurnRunner struct {
	repoDir string
}

func (r *committingTurnRunner) Start(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		// Modify a tracked file and commit it inside the same turn (making `git status` clean).
		_ = os.WriteFile(filepath.Join(r.repoDir, "main.go"), []byte("package main\n\nfunc main() { println(\"updated\") }\n"), 0o644)
		for _, args := range [][]string{
			{"add", "main.go"},
			{"commit", "-m", "feat: update main"},
		} {
			cmd := exec.Command("git", args...)
			cmd.Dir = r.repoDir
			_ = cmd.Run()
		}
		onEvent(agent.Event{Kind: agent.EventText, Text: "Committed changes to main.go."})
		onEvent(agent.Event{Kind: agent.EventDone})
	}()
	return agent.NewRunHandle(func() {}, done), nil
}

func TestChangedFilesCardSurvivesAgentCommitAndRestart(t *testing.T) {
	repoDir := t.TempDir()
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "Test"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, string(out))
		}
	}
	if err := os.WriteFile(filepath.Join(repoDir, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "main.go"}, {"commit", "-m", "init"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, string(out))
		}
	}

	app, tester := newHeadlessApp(true, "zh-Hans")
	prefsPath := filepath.Join(t.TempDir(), "prefs.json")
	app.PrefsPath = prefsPath
	app.Runner = &committingTurnRunner{repoDir: repoDir}

	th := app.activeThread()
	th.IsDemo = false
	th.WorktreePath = repoDir
	th.BaseBranch = "main"
	th.Files = nil
	th.Messages = nil
	for i := range app.Repos {
		if app.Repos[i].ID == th.RepoID {
			app.Repos[i].IsDemo = false
			app.Repos[i].Path = repoDir
		}
	}

	msg := &Message{ID: "msg-commit-turn", ThinkingLive: true}
	th.Messages = append(th.Messages, msg)
	app.launchAgentTurn(th, msg, "edit and commit main.go")

	frameUntil(t, tester, "completed turn with committed changes", func() bool {
		return msg.InlineDiff != nil && len(msg.InlineDiff.Files) > 0 && th.Status == StatusReady
	})
	if msg.InlineDiff == nil || len(msg.InlineDiff.Files) != 1 || msg.InlineDiff.Files[0].Path != "main.go" {
		t.Fatalf("expected Changed Files card attached even after agent ran git commit, got %+v", msg.InlineDiff)
	}

	tester.Frame()
	if !tester.HasText("1 个已更改的文件") || !tester.HasText("main.go") {
		t.Fatalf("expected changed files card with 'main.go' rendered after commit")
	}

	if saved := msg.InlineDiff.Files[0]; saved.PanelDiff != nil || saved.InlineDiff != nil {
		t.Error("historical summary retained live editor buffers")
	}
	// Clicking main.go opens the right-hand Diff drawer even though git status is clean.
	if err := tester.Click("main.go"); err != nil {
		t.Fatalf("click committed main.go row: %v", err)
	}
	if !app.ShowDiff {
		t.Fatalf("expected clicking committed changed-file row to open Diff drawer")
	}

	frameUntil(t, tester, "restored turn preview", func() bool { return app.activePreviewFile() != nil })
	if file := app.activePreviewFile(); !strings.Contains(file.PanelDiff.New.String(), "updated") || strings.Contains(file.PanelDiff.Old.String(), "updated") {
		t.Fatal("historical preview did not restore both sides of the edit")
	}

	// Clicking header collapses the changed-files list cleanly.
	if err := tester.Click("1 个已更改的文件"); err != nil {
		t.Fatalf("click changed-files header to collapse: %v", err)
	}
	if !msg.InlineDiff.Collapsed {
		t.Fatalf("expected changed-files card collapsed after clicking header")
	}

	// Simulate app restart and confirm the Changed Files card is restored from preferences.json.
	loaded, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	app2, tester2 := newHeadlessApp(true, "zh-Hans")
	app2.ApplyPreferences(prefsPath, loaded)
	tester2.Frame()
	if !tester2.HasText("1 个已更改的文件") || !tester2.HasText("main.go") {
		t.Fatalf("expected Changed Files card to persist across restart")
	}
}

type actionTurnRunner struct {
	run func()
}

func (r *actionTurnRunner) Start(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		if r.run != nil {
			r.run()
		}
		onEvent(agent.Event{Kind: agent.EventText, Text: "Done."})
		onEvent(agent.Event{Kind: agent.EventDone})
	}()
	return agent.NewRunHandle(func() {}, done), nil
}

func runSyntheticGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v (%s)", args, dir, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func setupRepoWithUpstreamCommit(t *testing.T) (workDir, otherDir string) {
	t.Helper()
	tmp := t.TempDir()
	remoteDir := filepath.Join(tmp, "remote.git")
	workDir = filepath.Join(tmp, "work")
	otherDir = filepath.Join(tmp, "other")

	runSyntheticGit(t, tmp, "init", "--bare", "-b", "main", remoteDir)
	runSyntheticGit(t, tmp, "clone", remoteDir, workDir)
	if err := os.WriteFile(filepath.Join(workDir, "base.go"), []byte("package demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runSyntheticGit(t, workDir, "add", "base.go")
	runSyntheticGit(t, workDir, "commit", "-m", "init")
	runSyntheticGit(t, workDir, "push", "-u", "origin", "main")

	// Simulate another contributor pushing upstream changes to origin/main.
	runSyntheticGit(t, tmp, "clone", remoteDir, otherDir)
	if err := os.WriteFile(filepath.Join(otherDir, "upstream_a.go"), []byte("package demo\n\nfunc A() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(otherDir, "upstream_b.go"), []byte("package demo\n\nfunc B() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runSyntheticGit(t, otherDir, "add", "upstream_a.go", "upstream_b.go")
	runSyntheticGit(t, otherDir, "commit", "-m", "upstream release")
	runSyntheticGit(t, otherDir, "push", "origin", "main")
	return workDir, otherDir
}

func runHeadlessTurnOnRepo(t *testing.T, repoDir string, action func()) *Message {
	t.Helper()
	app, tester := newHeadlessApp(true, "zh-Hans")
	t.Cleanup(app.Close)
	app.PrefsPath = filepath.Join(t.TempDir(), "prefs.json")
	app.Runner = &actionTurnRunner{run: action}
	diffDone := make(chan struct{}, 4)
	app.onDiffRefreshDone = func() {
		select {
		case diffDone <- struct{}{}:
		default:
		}
	}

	th := app.activeThread()
	th.IsDemo = false
	th.WorktreePath = repoDir
	th.BaseBranch = "main"
	th.Files = nil
	th.Messages = nil
	for i := range app.Repos {
		if app.Repos[i].ID == th.RepoID {
			app.Repos[i].IsDemo = false
			app.Repos[i].Path = repoDir
		}
	}

	msg := &Message{ID: "msg-turn", ThinkingLive: true}
	th.Messages = append(th.Messages, msg)
	app.launchAgentTurn(th, msg, "run git action")

	frameUntil(t, tester, "post-turn diff refresh", func() bool { return len(diffDone) > 0 })
	return msg
}

func TestChangedFilesCardIgnoresUpstreamFastForwardMerge(t *testing.T) {
	workDir, _ := setupRepoWithUpstreamCommit(t)

	// Reproduces fetching and fast-forwarding to origin/main without making local edits.
	msg := runHeadlessTurnOnRepo(t, workDir, func() {
		runSyntheticGit(t, workDir, "fetch", "origin")
		runSyntheticGit(t, workDir, "merge", "--ff-only", "origin/main")
	})

	if msg.InlineDiff != nil {
		t.Fatalf("expected no Changed Files card for upstream fast-forward merge, got %+v", msg.InlineDiff.Paths)
	}
}

func TestChangedFilesCardScopesToLocalEditsAfterPull(t *testing.T) {
	t.Run("uncommitted edit after pull", func(t *testing.T) {
		workDir, _ := setupRepoWithUpstreamCommit(t)
		msg := runHeadlessTurnOnRepo(t, workDir, func() {
			runSyntheticGit(t, workDir, "fetch", "origin")
			runSyntheticGit(t, workDir, "merge", "--ff-only", "origin/main")
			if err := os.WriteFile(filepath.Join(workDir, "local_only.go"), []byte("package demo\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		})
		if msg.InlineDiff == nil || len(msg.InlineDiff.Files) != 1 || msg.InlineDiff.Files[0].Path != "local_only.go" {
			t.Fatalf("expected Changed Files card scoped strictly to local_only.go, got %+v", msg.InlineDiff)
		}
	})

	t.Run("committed edit after pull", func(t *testing.T) {
		workDir, _ := setupRepoWithUpstreamCommit(t)
		msg := runHeadlessTurnOnRepo(t, workDir, func() {
			runSyntheticGit(t, workDir, "fetch", "origin")
			runSyntheticGit(t, workDir, "merge", "--ff-only", "origin/main")
			if err := os.WriteFile(filepath.Join(workDir, "local_commit.go"), []byte("package demo\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			runSyntheticGit(t, workDir, "add", "local_commit.go")
			runSyntheticGit(t, workDir, "commit", "-m", "feat: add local_commit.go")
		})
		if msg.InlineDiff == nil || len(msg.InlineDiff.Files) != 1 || msg.InlineDiff.Files[0].Path != "local_commit.go" {
			t.Fatalf("expected Changed Files card scoped strictly to local_commit.go, got %+v", msg.InlineDiff)
		}
	})
}

func TestChangedFilesCardIgnoresBranchSwitch(t *testing.T) {
	workDir, _ := setupRepoWithUpstreamCommit(t)
	runSyntheticGit(t, workDir, "fetch", "origin")

	msg := runHeadlessTurnOnRepo(t, workDir, func() {
		runSyntheticGit(t, workDir, "checkout", "-b", "inspect-upstream", "origin/main")
	})

	if msg.InlineDiff != nil {
		t.Fatalf("expected no Changed Files card for branch switch, got %+v", msg.InlineDiff.Paths)
	}
}

func TestChangedFilesCardCapturesLocalCommitFollowedByUpstreamMerge(t *testing.T) {
	workDir, _ := setupRepoWithUpstreamCommit(t)

	msg := runHeadlessTurnOnRepo(t, workDir, func() {
		if err := os.WriteFile(filepath.Join(workDir, "my_fix.go"), []byte("package demo\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runSyntheticGit(t, workDir, "add", "my_fix.go")
		runSyntheticGit(t, workDir, "commit", "-m", "fix: add my_fix.go")
		runSyntheticGit(t, workDir, "fetch", "origin")
		runSyntheticGit(t, workDir, "merge", "--no-edit", "origin/main")
	})

	if msg.InlineDiff == nil || len(msg.InlineDiff.Files) != 1 || msg.InlineDiff.Files[0].Path != "my_fix.go" {
		t.Fatalf("expected Changed Files card scoped strictly to my_fix.go, got %+v", msg.InlineDiff)
	}
}

func TestChangedFilesCardAmendAndPreexistingDirtyIsolation(t *testing.T) {
	t.Run("message-only amend produces no changed files", func(t *testing.T) {
		workDir, _ := setupRepoWithUpstreamCommit(t)
		msg := runHeadlessTurnOnRepo(t, workDir, func() {
			runSyntheticGit(t, workDir, "commit", "--amend", "-m", "reword init")
		})
		if msg.InlineDiff != nil {
			t.Fatalf("expected no Changed Files card for message-only amend, got %+v", msg.InlineDiff.Paths)
		}
	})

	t.Run("amend with file edit reports only newly edited file", func(t *testing.T) {
		workDir, _ := setupRepoWithUpstreamCommit(t)
		msg := runHeadlessTurnOnRepo(t, workDir, func() {
			if err := os.WriteFile(filepath.Join(workDir, "amended.go"), []byte("package demo\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			runSyntheticGit(t, workDir, "add", "amended.go")
			runSyntheticGit(t, workDir, "commit", "--amend", "--no-edit")
		})
		if msg.InlineDiff == nil || len(msg.InlineDiff.Files) != 1 || msg.InlineDiff.Files[0].Path != "amended.go" {
			t.Fatalf("expected Changed Files card scoped strictly to amended.go, got %+v", msg.InlineDiff)
		}
	})

	t.Run("untouched preexisting dirty file stays excluded on commit turn", func(t *testing.T) {
		workDir, _ := setupRepoWithUpstreamCommit(t)
		if err := os.WriteFile(filepath.Join(workDir, "preexisting.go"), []byte("package demo\n// dirty before turn\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		msg := runHeadlessTurnOnRepo(t, workDir, func() {
			if err := os.WriteFile(filepath.Join(workDir, "turn_edit.go"), []byte("package demo\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			runSyntheticGit(t, workDir, "add", "turn_edit.go")
			runSyntheticGit(t, workDir, "commit", "-m", "feat: turn edit")
		})
		if msg.InlineDiff == nil || len(msg.InlineDiff.Files) != 1 || msg.InlineDiff.Files[0].Path != "turn_edit.go" {
			t.Fatalf("expected Changed Files card scoped strictly to turn_edit.go, got %+v", msg.InlineDiff)
		}
	})

	t.Run("reflog disabled fallback ignores older upstream commit", func(t *testing.T) {
		workDir, otherDir := setupRepoWithUpstreamCommit(t)
		// Create an older upstream commit (backdated) and disable reflogs in workDir.
		if err := os.WriteFile(filepath.Join(otherDir, "old_upstream.go"), []byte("package demo\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("git", "add", "old_upstream.go")
		cmd.Dir = otherDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git add: %v (%s)", err, string(out))
		}
		cmd = exec.Command("git", "commit", "-m", "old upstream")
		cmd.Dir = otherDir
		oldDate := time.Now().Add(-2 * time.Hour).Format(time.RFC3339)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
			"GIT_AUTHOR_DATE="+oldDate,
			"GIT_COMMITTER_DATE="+oldDate,
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git commit: %v (%s)", err, string(out))
		}
		runSyntheticGit(t, otherDir, "push", "origin", "main")
		runSyntheticGit(t, workDir, "config", "core.logAllRefUpdates", "false")

		msg := runHeadlessTurnOnRepo(t, workDir, func() {
			runSyntheticGit(t, workDir, "fetch", "origin")
			runSyntheticGit(t, workDir, "merge", "--ff-only", "origin/main")
		})
		if msg.InlineDiff != nil {
			t.Fatalf("expected no Changed Files card with reflog disabled on older upstream pull, got %+v", msg.InlineDiff.Paths)
		}
	})
}

type controllableTurn struct {
	prompt    string
	release   chan struct{}
	cancelled chan struct{}
	done      chan struct{}
}

type mockQueueRunner struct {
	mu      sync.Mutex
	turns   []*controllableTurn
	started chan *controllableTurn
}

func (r *mockQueueRunner) Start(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	ct := &controllableTurn{
		prompt:    req.Prompt,
		release:   make(chan struct{}),
		cancelled: make(chan struct{}),
		done:      make(chan struct{}),
	}
	r.mu.Lock()
	r.turns = append(r.turns, ct)
	r.mu.Unlock()

	var cancelOnce sync.Once
	cancelFn := func() {
		cancelOnce.Do(func() { close(ct.cancelled) })
	}

	go func() {
		defer close(ct.done)
		r.started <- ct
		select {
		case <-ct.release:
			onEvent(agent.Event{Kind: agent.EventText, Text: "Finished: " + req.Prompt})
			onEvent(agent.Event{Kind: agent.EventDone})
		case <-ct.cancelled:
			// Simulate a slight teardown delay so stale EventDone arrives after a steered turn starts.
			time.Sleep(15 * time.Millisecond)
			onEvent(agent.Event{Kind: agent.EventDone})
		case <-ctx.Done():
			onEvent(agent.Event{Kind: agent.EventDone})
		}
	}()

	return agent.NewRunHandle(cancelFn, ct.done), nil
}

func waitTurnStart(t *testing.T, tester *ui.Tester, ch <-chan *controllableTurn) *controllableTurn {
	t.Helper()
	frameUntil(t, tester, "mock turn to start", func() bool { return len(ch) > 0 })
	return <-ch
}

func TestMessageQueueAutoDrainPromoteEditAndRemove(t *testing.T) {
	app, tester := newHeadlessApp(true, "zh-Hans")
	runner := &mockQueueRunner{started: make(chan *controllableTurn, 8)}
	app.Runner = runner

	th := app.activeThread()
	th.IsDemo = false
	th.WorktreePath = t.TempDir()
	th.Messages = nil
	tab := app.activeTab()

	// 1. Start Turn 1.
	tab.ComposerInput = "first task"
	app.Sync()
	tester.Frame()
	if err := tester.Click("发送"); err != nil {
		t.Fatalf("send first task: %v", err)
	}
	turn1 := waitTurnStart(t, tester, runner.started)
	if turn1.prompt != "first task" {
		t.Fatalf("expected turn1 prompt 'first task', got %q", turn1.prompt)
	}

	// 2. While Turn 1 is running, queue two follow-up prompts (no cancellation).
	tab.ComposerInput = "second task"
	app.Sync()
	tester.Frame()
	if err := tester.Click("排队"); err != nil {
		t.Fatalf("queue second task: %v", err)
	}
	tab.ComposerInput = "third task"
	app.Sync()
	tester.Frame()
	if err := tester.Click("排队"); err != nil {
		t.Fatalf("queue third task: %v", err)
	}
	tester.Frame()
	if len(th.Queue) != 2 {
		t.Fatalf("expected 2 queued messages, got %d", len(th.Queue))
	}
	if !tester.HasText("待发送队列 (2)") || !tester.HasText("second task") || !tester.HasText("third task") {
		t.Fatalf("expected queue strip with both queued prompts visible")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		tab.ComposerInput = "顺便把单测覆盖率也补一下"
		tester.Frame()
		tester.Advance(260 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-queue-steer-dark-zh.png"), tester.Image())
		app.ThemeMode = 1
		tester.Frame()
		tester.Advance(260 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-queue-steer-light-zh.png"), tester.Image())
		app.ThemeMode = 2
		tab.ComposerInput = ""
		tester.Frame()
		tester.Advance(260 * time.Millisecond)
	}

	// 3. Drag-and-drop "third task" onto "second task" to reorder the queue.
	src, ok := tester.Find("third task")
	if !ok {
		t.Fatal("expected to locate 'third task' row bounds for drag reorder")
	}
	dst, ok := tester.Find("second task")
	if !ok {
		t.Fatal("expected to locate 'second task' row bounds for drag reorder")
	}
	sx, sy := src.X+src.W/2, src.Y+src.H/2
	dx, dy := dst.X+dst.W/2, dst.Y+dst.H/2
	tester.Press(ui.Point{X: sx, Y: sy}, 0)
	tester.MoveTo(ui.Point{X: sx, Y: sy - 8})
	tester.MoveTo(ui.Point{X: dx, Y: dy})
	tester.Release(ui.Point{X: dx, Y: dy})
	tester.Frame()
	if th.Queue[0].Text != "third task" || th.Queue[1].Text != "second task" {
		t.Fatalf("expected drag-reordered queue [third task, second task], got %+v", th.Queue)
	}

	// 4. Edit index 1 ("second task") back into composer, then re-queue it.
	app.editQueuedMessage(tab, th, 1)
	if tab.ComposerInput != "second task" || len(th.Queue) != 1 {
		t.Fatalf("expected editQueuedMessage to restore draft into composer, draft=%q queue=%d", tab.ComposerInput, len(th.Queue))
	}
	tester.Frame()
	if err := tester.Click("排队"); err != nil {
		t.Fatalf("re-queue second task: %v", err)
	}
	if len(th.Queue) != 2 {
		t.Fatalf("expected 2 queued items after re-queue, got %d", len(th.Queue))
	}

	// 5. Complete Turn 1 -> auto-drains "third task" -> complete -> auto-drains "second task".
	close(turn1.release)
	turn2 := waitTurnStart(t, tester, runner.started)
	if turn2.prompt != "third task" {
		t.Fatalf("expected auto-drained turn2 'third task', got %q", turn2.prompt)
	}
	close(turn2.release)
	turn3 := waitTurnStart(t, tester, runner.started)
	if turn3.prompt != "second task" {
		t.Fatalf("expected auto-drained turn3 'second task', got %q", turn3.prompt)
	}
	close(turn3.release)

	frameUntil(t, tester, "queue to drain", func() bool {
		return th.Status == StatusReady && len(th.Queue) == 0 && th.RunHandle == nil
	})
	if th.Status != StatusReady || len(th.Queue) != 0 {
		t.Fatalf("expected thread idle with empty queue after drain, status=%v queue=%d", th.Status, len(th.Queue))
	}
}

func TestMessageSteerInterruptsTurnAndStopPreservesQueue(t *testing.T) {
	app, tester := newHeadlessApp(true, "zh-Hans")
	runner := &mockQueueRunner{started: make(chan *controllableTurn, 8)}
	app.Runner = runner

	th := app.activeThread()
	th.IsDemo = false
	th.WorktreePath = t.TempDir()
	th.Messages = nil
	tab := app.activeTab()

	// 1. Start Turn 1.
	tab.ComposerInput = "slow refactor"
	app.Sync()
	tester.Frame()
	if err := tester.Click("发送"); err != nil {
		t.Fatalf("send slow refactor: %v", err)
	}
	turn1 := waitTurnStart(t, tester, runner.started)

	// 2. Steer directly from composer -> cancels Turn 1 and immediately starts Turn 2.
	tab.ComposerInput = "urgent hotfix"
	app.Sync()
	tester.Frame()
	if err := tester.Click("插队"); err != nil {
		t.Fatalf("steer urgent hotfix: %v", err)
	}
	select {
	case <-turn1.cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("expected turn1 to be cancelled by steer")
	}
	turn2 := waitTurnStart(t, tester, runner.started)
	if turn2.prompt != "urgent hotfix" {
		t.Fatalf("expected steered turn2 'urgent hotfix', got %q", turn2.prompt)
	}
	// Wait for turn1's stale EventDone to flush and confirm turn2 stays active.
	<-turn1.done
	tester.Frame()
	stillRunning := th.Status == StatusRunning && th.RunHandle != nil
	if !stillRunning {
		t.Fatalf("stale EventDone from cancelled turn1 must not clobber active steered turn2 (status=%v handle=%v)", th.Status, th.RunHandle)
	}

	// 3. Queue another prompt, then click Stop -> Turn 2 stops and queued item stays waiting (no auto-drain on explicit Stop).
	tab.ComposerInput = "later cleanup"
	app.Sync()
	tester.Frame()
	if err := tester.Click("排队"); err != nil {
		t.Fatalf("queue later cleanup: %v", err)
	}
	tester.Frame()
	if err := tester.Click("停止"); err != nil {
		t.Fatalf("click stop while queue non-empty: %v", err)
	}
	<-turn2.done
	tester.Frame()
	if th.Status != StatusReady || len(th.Queue) != 1 || th.Queue[0].Text != "later cleanup" {
		t.Fatalf("expected Stop to preserve queued prompt without auto-starting it, status=%v queue=%+v", th.Status, th.Queue)
	}

	// 4. Clicking "立即发送" on the remaining queued prompt dispatches it cleanly.
	tester.Frame()
	if err := tester.Click("立即发送"); err != nil {
		t.Fatalf("click send now on queued prompt: %v", err)
	}
	turn3 := waitTurnStart(t, tester, runner.started)
	if turn3.prompt != "later cleanup" {
		t.Fatalf("expected turn3 'later cleanup', got %q", turn3.prompt)
	}
	close(turn3.release)
	<-turn3.done
	tester.Frame()
}

func TestSplitStorageMigratesLegacyPrefsAndCleansDeletedThreads(t *testing.T) {
	baseDir := t.TempDir()
	prefsPath := filepath.Join(baseDir, "mycode", "preferences.json")
	repoDir := filepath.Join(baseDir, "demo")
	wt1 := filepath.Join(baseDir, "demo-1")
	wt2 := filepath.Join(baseDir, "demo-2")
	for _, d := range []string{filepath.Dir(prefsPath), repoDir, wt1, wt2} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Write a legacy monolithic preferences.json with inline messages and no threads/ directory.
	legacyJSON := fmt.Sprintf(`{
  "onboarded": true,
  "enabled_agents": ["claude"],
  "repos": [{"id":"repo-1","name":"demo/repo","path":%q,"base_branch":"main"}],
  "threads": [
    {"id":"th-10","repo_id":"repo-1","title":"One","branch":"feat/one","worktree_path":%q,"provider":"claude","messages":[{"id":"m-1","is_user":true,"text":"FIRST_THREAD_BODY"}]},
    {"id":"th-20","repo_id":"repo-1","title":"Two","branch":"feat/two","worktree_path":%q,"provider":"claude","messages":[{"id":"m-2","is_user":true,"text":"SECOND_THREAD_BODY"}]}
  ]
}`, repoDir, wt1, wt2)
	if err := os.WriteFile(prefsPath, []byte(legacyJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	loaded, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("config.Load legacy: %v", err)
	}
	app := NewApp()
	app.DisableLiveTerminal()
	t.Cleanup(app.Close)
	app.ApplyPreferences(prefsPath, loaded)

	// ApplyPreferences must automatically split legacy inline messages out into threads/<id>.json.
	if !config.HasThreadMessagesFile(prefsPath, "th-10") || !config.HasThreadMessagesFile(prefsPath, "th-20") {
		t.Fatalf("expected legacy inline messages migrated to per-thread files")
	}
	indexBytes, err := os.ReadFile(prefsPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(indexBytes), "FIRST_THREAD_BODY") || strings.Contains(string(indexBytes), "SECOND_THREAD_BODY") {
		t.Fatalf("expected migrated preferences.json to strip inline messages")
	}

	// Changing a global setting must not rewrite untouched thread message files.
	th10Path := config.ThreadFilePath(prefsPath, "th-10")
	past := time.Now().Add(-2 * time.Minute)
	if err := os.Chtimes(th10Path, past, past); err != nil {
		t.Fatal(err)
	}
	beforeInfo, err := os.Stat(th10Path)
	if err != nil {
		t.Fatal(err)
	}
	app.ThemeMode = 1
	app.savePreferences()
	afterInfo, err := os.Stat(th10Path)
	if err != nil {
		t.Fatal(err)
	}
	if !afterInfo.ModTime().Equal(beforeInfo.ModTime()) {
		t.Fatalf("expected untouched threads/th-10.json not rewritten on unrelated preference save")
	}

	// Deleting th-20 removes threads/th-20.json automatically while keeping threads/th-10.json intact.
	app.deleteSessionOnly("th-20")
	if config.HasThreadMessagesFile(prefsPath, "th-20") {
		t.Fatalf("expected deleted session file threads/th-20.json to be removed")
	}
	if !config.HasThreadMessagesFile(prefsPath, "th-10") {
		t.Fatalf("expected remaining session file threads/th-10.json preserved")
	}
}

func TestOpenCodeModelPickerModeAndHandoff(t *testing.T) {
	// 1. Blank tab: select OpenCode provider + model + permission mode in Light and Dark themes.
	app, tester := newHeadlessApp(false, "en")
	registerOfficialTestAgentPlugins(t, app, ProviderOpenCode)
	app.Sync()
	tester.Frame()
	if err := tester.Click("New Chat"); err != nil {
		t.Fatalf("click New Chat: %v", err)
	}
	if err := tester.Click("Claude ▾"); err != nil {
		t.Fatalf("open blank model picker: %v", err)
	}
	tester.Advance(300 * time.Millisecond)
	if err := tester.Click("OpenCode ›"); err != nil {
		t.Fatalf("select OpenCode agent: %v", err)
	}
	tester.Advance(300 * time.Millisecond)
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-opencode-picker-light.png"), tester.Image())
	}
	if err := tester.Click("DeepSeek Reasoner"); err != nil {
		t.Fatalf("pick DeepSeek Reasoner: %v", err)
	}
	pane := app.focusedPane()
	tab := pane.Tabs[pane.ActiveTab]
	if tab.NewProvider != ProviderOpenCode {
		t.Fatalf("expected blank tab provider OpenCode, got %s", tab.NewProvider)
	}
	if tab.NewModelID != "deepseek/deepseek-reasoner" {
		t.Fatalf("expected blank tab model deepseek/deepseek-reasoner, got %q", tab.NewModelID)
	}
	if tab.NewMode != agent.ModeOpenCodeBuild {
		t.Fatalf("expected normalized default OpenCode mode build, got %q", tab.NewMode)
	}

	// Open OpenCode permission mode picker in Dark mode and choose Plan.
	app.ThemeMode = 2
	tester.Advance(300 * time.Millisecond)
	if err := tester.Click("Build ▾"); err != nil {
		t.Fatalf("open OpenCode mode picker: %v", err)
	}
	tester.Advance(300 * time.Millisecond)
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-opencode-mode-dark.png"), tester.Image())
	}
	if err := tester.Click("Plan"); err != nil {
		t.Fatalf("select OpenCode Plan mode: %v", err)
	}
	if tab.NewMode != agent.ModeOpenCodePlan {
		t.Fatalf("expected OpenCode mode plan, got %q", tab.NewMode)
	}

	// 2. Handoff an active Claude thread to OpenCode in the same worktree.
	app2, tester2 := newHeadlessApp(false, "en")
	registerOfficialTestAgentPlugins(t, app2, ProviderOpenCode)
	app2.Sync()
	tester2.Frame()
	orig := app2.activeThread()
	if err := tester2.Click("Claude ▾"); err != nil {
		t.Fatalf("open bound model picker: %v", err)
	}
	if err := tester2.Click(app2.t("model.newAgentChat")); err != nil {
		t.Fatal(err)
	}
	if err := tester2.Click("OpenCode"); err != nil {
		t.Fatalf("click OpenCode handoff button: %v", err)
	}
	handoff := app2.activeThread()
	if handoff.ID == orig.ID || handoff.Provider != ProviderOpenCode {
		t.Fatalf("expected OpenCode handoff thread, got id=%s provider=%s", handoff.ID, handoff.Provider)
	}
	if handoff.WorktreePath != orig.WorktreePath || handoff.Branch != orig.Branch {
		t.Fatalf("expected handoff to preserve worktree/branch, got %s / %s", handoff.WorktreePath, handoff.Branch)
	}
	if tag := shortModelTag(&Thread{Provider: ProviderOpenCode, ModelID: "deepseek/deepseek-reasoner"}); tag != "deepseek…" {
		t.Fatalf("expected shortModelTag to strip provider prefix, got %q", tag)
	}
}

func TestHermesModelPickerModeAndHandoff(t *testing.T) {
	// 1. Blank tab: select Hermes provider + model + permission mode in Light and Dark themes.
	app, tester := newHeadlessApp(false, "en")
	registerOfficialTestAgentPlugins(t, app, ProviderHermes)
	app.Sync()
	tester.Frame()
	if err := tester.Click("New Chat"); err != nil {
		t.Fatalf("click New Chat: %v", err)
	}
	if err := tester.Click("Claude ▾"); err != nil {
		t.Fatalf("open blank model picker: %v", err)
	}
	tester.Advance(300 * time.Millisecond)
	if err := tester.Click("Hermes ›"); err != nil {
		t.Fatalf("select Hermes agent: %v", err)
	}
	tester.Advance(300 * time.Millisecond)
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-hermes-picker-light.png"), tester.Image())
	}
	if err := tester.Click("Hermes 4 405B"); err != nil {
		t.Fatalf("pick Hermes 4 405B: %v", err)
	}
	pane := app.focusedPane()
	tab := pane.Tabs[pane.ActiveTab]
	if tab.NewProvider != ProviderHermes {
		t.Fatalf("expected blank tab provider Hermes, got %s", tab.NewProvider)
	}
	if tab.NewModelID != "nousresearch/hermes-4-405b" {
		t.Fatalf("expected blank tab model nousresearch/hermes-4-405b, got %q", tab.NewModelID)
	}
	if tab.NewMode != agent.ModeHermesAcceptEdits {
		t.Fatalf("expected normalized default Hermes mode accept_edits, got %q", tab.NewMode)
	}

	// Open Hermes permission mode picker in Dark mode and choose Don't Ask.
	app.ThemeMode = 2
	tester.Advance(300 * time.Millisecond)
	if err := tester.Click("Accept Edits ▾"); err != nil {
		t.Fatalf("open Hermes mode picker: %v", err)
	}
	tester.Advance(300 * time.Millisecond)
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-hermes-mode-dark.png"), tester.Image())
	}
	if err := tester.Click("Don't Ask"); err != nil {
		t.Fatalf("select Hermes Don't Ask mode: %v", err)
	}
	if tab.NewMode != agent.ModeHermesDontAsk {
		t.Fatalf("expected Hermes mode dont_ask, got %q", tab.NewMode)
	}

	// 2. Handoff an active Claude thread to Hermes in the same worktree.
	app2, tester2 := newHeadlessApp(false, "en")
	registerOfficialTestAgentPlugins(t, app2, ProviderHermes)
	app2.Sync()
	tester2.Frame()
	orig := app2.activeThread()
	if err := tester2.Click("Claude ▾"); err != nil {
		t.Fatalf("open bound model picker: %v", err)
	}
	if err := tester2.Click(app2.t("model.newAgentChat")); err != nil {
		t.Fatal(err)
	}
	if err := tester2.Click("Hermes"); err != nil {
		t.Fatalf("click Hermes handoff button: %v", err)
	}
	handoff := app2.activeThread()
	if handoff.ID == orig.ID || handoff.Provider != ProviderHermes {
		t.Fatalf("expected Hermes handoff thread, got id=%s provider=%s", handoff.ID, handoff.Provider)
	}
	if handoff.WorktreePath != orig.WorktreePath || handoff.Branch != orig.Branch {
		t.Fatalf("expected handoff to preserve worktree/branch, got %s / %s", handoff.WorktreePath, handoff.Branch)
	}
	if tag := shortModelTag(&Thread{Provider: ProviderHermes, ModelID: "nousresearch/hermes-4-405b"}); tag != "hermes-4…" {
		t.Fatalf("expected shortModelTag to strip provider prefix, got %q", tag)
	}
}

func TestZCodeModelPickerModeAndHandoff(t *testing.T) {
	// 1. Blank tab: select ZCode provider + model + permission mode in Light and Dark themes.
	app, tester := newHeadlessApp(false, "en")
	registerOfficialTestAgentPlugins(t, app, ProviderZCode)
	app.Sync()
	tester.Frame()
	if err := tester.Click("New Chat"); err != nil {
		t.Fatalf("click New Chat: %v", err)
	}
	if err := tester.Click("Claude ▾"); err != nil {
		t.Fatalf("open blank model picker: %v", err)
	}
	tester.Advance(300 * time.Millisecond)
	if err := tester.Click("ZCode ›"); err != nil {
		t.Fatalf("select ZCode agent: %v", err)
	}
	tester.Advance(300 * time.Millisecond)
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-zcode-picker-light.png"), tester.Image())
	}
	if err := tester.Click("GLM-5.3"); err != nil {
		t.Fatalf("pick GLM-5.3: %v", err)
	}
	pane := app.focusedPane()
	tab := pane.Tabs[pane.ActiveTab]
	if tab.NewProvider != ProviderZCode {
		t.Fatalf("expected blank tab provider ZCode, got %s", tab.NewProvider)
	}
	if tab.NewModelID != "GLM-5.3" {
		t.Fatalf("expected blank tab model GLM-5.3, got %q", tab.NewModelID)
	}
	if tab.NewMode != agent.ModeZCodeBuild {
		t.Fatalf("expected normalized default ZCode mode build, got %q", tab.NewMode)
	}

	// Open ZCode permission mode picker in Dark mode and choose Guarded.
	app.ThemeMode = 2
	tester.Advance(300 * time.Millisecond)
	if err := tester.Click("Build (Default) ▾"); err != nil {
		t.Fatalf("open ZCode mode picker: %v", err)
	}
	tester.Advance(300 * time.Millisecond)
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-zcode-mode-dark.png"), tester.Image())
	}
	if err := tester.Click("Guarded"); err != nil {
		t.Fatalf("select ZCode Guarded mode: %v", err)
	}
	if tab.NewMode != agent.ModeZCodeGuarded {
		t.Fatalf("expected ZCode mode guarded, got %q", tab.NewMode)
	}

	// 2. Handoff an active Claude thread to ZCode in the same worktree.
	app2, tester2 := newHeadlessApp(false, "en")
	registerOfficialTestAgentPlugins(t, app2, ProviderZCode)
	app2.Sync()
	tester2.Frame()
	orig := app2.activeThread()
	if err := tester2.Click("Claude ▾"); err != nil {
		t.Fatalf("open bound model picker: %v", err)
	}
	if err := tester2.Click(app2.t("model.newAgentChat")); err != nil {
		t.Fatal(err)
	}
	if err := tester2.Click("ZCode"); err != nil {
		t.Fatalf("click ZCode handoff button: %v", err)
	}
	handoff := app2.activeThread()
	if handoff.ID == orig.ID || handoff.Provider != ProviderZCode {
		t.Fatalf("expected ZCode handoff thread, got id=%s provider=%s", handoff.ID, handoff.Provider)
	}
	if handoff.WorktreePath != orig.WorktreePath || handoff.Branch != orig.Branch {
		t.Fatalf("expected handoff to preserve worktree/branch, got %s / %s", handoff.WorktreePath, handoff.Branch)
	}
	if tag := shortModelTag(&Thread{Provider: ProviderZCode, ModelID: "account:zai::GLM-5.3"}); tag != "glm-5.3" {
		t.Fatalf("expected shortModelTag to strip provider:: prefix, got %q", tag)
	}
}

type zcodeTestRunnerFunc func(context.Context, agent.RunRequest, func(agent.Event)) (*agent.RunHandle, error)

func (f zcodeTestRunnerFunc) Start(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	return f(ctx, req, onEvent)
}

func TestZCodeLiveUserInputAndSteerUI(t *testing.T) {
	mockCLIPath(t, ProviderZCode)
	app, tester := newHeadlessApp(false, "en")
	registerOfficialTestAgentPlugins(t, app, ProviderZCode)
	app.RefreshCLIStatus()

	th := app.activeThread()
	th.IsDemo = false
	th.Provider = ProviderZCode
	th.WorktreePath = t.TempDir()
	th.Messages = nil

	var (
		cancelled  bool
		gotQID     string
		gotAnswer  string
		gotSteer   string
		emitEvent  func(agent.Event)
		startedCh  = make(chan struct{})
		turnDoneCh = make(chan struct{})
	)
	app.Runner = zcodeTestRunnerFunc(func(_ context.Context, _ agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
		emitEvent = onEvent
		h := agent.NewInteractiveRunHandle(func() {
			cancelled = true
		}, turnDoneCh, nil).WithUserInputResolver(func(qid, ans string) bool {
			gotQID = qid
			gotAnswer = ans
			return true
		}).WithSteer(func(prompt string, _ []string) bool {
			gotSteer = prompt
			return true
		})
		close(startedCh)
		return h, nil
	})

	pane := app.focusedPane()
	tab := pane.Tabs[pane.ActiveTab]
	app.dispatchPromptToThread(tab, th, "Design the API", nil, nil)

	select {
	case <-startedCh:
	case <-time.After(3 * time.Second):
		t.Fatal("expected mock runner Start to be invoked")
	}

	// 1. Live reverse RPC question card resolves directly on RunHandle without queueing.
	emitEvent(agent.Event{
		Kind:       agent.EventQuestions,
		QuestionID: "zcode-q-1",
		Questions: []agent.QuestionItem{
			{
				Prompt: "Pick transport",
				Options: []agent.QuestionOption{
					{Number: 1, Label: "NDJSON stdio"},
					{Number: 2, Label: "WebSocket"},
				},
			},
		},
	})
	app.Sync()
	tester.Frame()

	liveMsg := th.runningMessage
	if liveMsg == nil || liveMsg.Questions == nil || liveMsg.Questions.QuestionID != "zcode-q-1" {
		t.Fatalf("expected live QuestionCard with QuestionID zcode-q-1, got %+v", liveMsg)
	}
	if th.Status != StatusWaiting {
		t.Fatalf("expected StatusWaiting on interactive question, got %v", th.Status)
	}
	// Verify the live QuestionCard is actually clickable in the rendered UI while
	// ThinkingLive is still true (guards against interactive-mode deadlock).
	if err := tester.Click("NDJSON stdio"); err != nil {
		t.Fatalf("click live QuestionCard option: %v", err)
	}
	if err := tester.Click("Submit answers"); err != nil {
		t.Fatalf("click live QuestionCard submit button: %v", err)
	}
	if gotQID != "zcode-q-1" || !strings.Contains(gotAnswer, "NDJSON stdio") {
		t.Fatalf("expected ResolveUserInput(zcode-q-1, NDJSON stdio), got qid=%q ans=%q", gotQID, gotAnswer)
	}
	if len(th.Queue) != 0 || cancelled {
		t.Fatalf("expected live input resolution without queueing or cancelling (queue=%d cancelled=%v)", len(th.Queue), cancelled)
	}
	if th.Status != StatusRunning {
		t.Fatalf("expected StatusRunning after answering live question, got %v", th.Status)
	}

	// 2. Mid-flight steering invokes RunHandle.Steer without cancelling the live process
	//    and routes subsequent streamed text into the new post-steer assistant message.
	emitEvent(agent.Event{Kind: agent.EventText, Text: "Initial draft"})
	tester.Frame()
	tab.ComposerInput = "Switch to Go tests"
	app.steerMessageInTab(pane, tab)

	if cancelled {
		t.Fatal("expected native in-flight steer to avoid cancelling active process")
	}
	if gotSteer != "Switch to Go tests" {
		t.Fatalf("expected Steer prompt 'Switch to Go tests', got %q", gotSteer)
	}
	emitEvent(agent.Event{Kind: agent.EventText, Text: "Updated with Go tests"})
	emitEvent(agent.Event{Kind: agent.EventDone})
	close(turnDoneCh)
	tester.Frame()

	if len(th.Messages) != 4 {
		t.Fatalf("expected 4 chronological messages [user1, assistant1, userSteer, assistant2], got %d", len(th.Messages))
	}
	if th.Messages[1].Text != "Initial draft" || th.Messages[2].Text != "Switch to Go tests" || th.Messages[3].Text != "Updated with Go tests" {
		t.Fatalf("unexpected chronological messages: %q | %q | %q", th.Messages[1].Text, th.Messages[2].Text, th.Messages[3].Text)
	}
}

func TestToolRailItemRendersOpenCodeArgsAndOutput(t *testing.T) {
	app, tester := newHeadlessApp(true, "zh-Hans")
	th := app.activeThread()
	th.Provider = ProviderOpenCode
	th.Messages = []*Message{
		{ID: "u-tool-io", IsUser: true, Text: "检查仓库状态"},
		{ID: "a-tool-io", ThinkingLive: true},
	}
	msg := th.Messages[1]

	// 1. Live shell tool starts as bare "shell", then updates to the actual command while still running.
	app.applyAgentEvent(th, msg, agent.Event{
		Kind:      agent.EventToolStart,
		ToolID:    "oc-sh-1",
		ToolKind:  "command",
		ToolLabel: "shell",
	}, nil, false)
	tester.Frame()
	if !tester.HasText("正在运行命令") {
		t.Fatalf("expected initial semantic running shell label")
	}

	app.applyAgentEvent(th, msg, agent.Event{
		Kind:        agent.EventToolUpdate,
		ToolID:      "oc-sh-1",
		ToolKind:    "command",
		ToolLabel:   "git status --short",
		ToolCommand: "git status --short",
		ToolDetail:  "command: git status --short",
	}, nil, false)
	tester.Frame()
	if !tester.HasText("正在运行 git status --short") {
		t.Fatalf("expected live semantic shell label update while running")
	}

	exitZero := 0
	app.applyAgentEvent(th, msg, agent.Event{
		Kind:         agent.EventToolEnd,
		ToolID:       "oc-sh-1",
		ToolKind:     "command",
		ToolLabel:    "git status --short",
		ToolCommand:  "git status --short",
		ToolDetail:   "M internal/agent/acp.go\nM internal/ui/chat.go",
		ToolExitCode: &exitZero,
		ToolMeta:     "0.4s",
	}, nil, false)

	// 2. Grep tool shows pattern + scope on the row and clean output inside the single expanded box.
	app.applyAgentEvent(th, msg, agent.Event{
		Kind:       agent.EventToolStart,
		ToolID:     "oc-grep-1",
		ToolKind:   "search",
		ToolLabel:  "grep TODO · internal/ui",
		ToolDetail: "pattern: TODO\npath: internal/ui",
	}, nil, false)
	app.applyAgentEvent(th, msg, agent.Event{
		Kind:       agent.EventToolEnd,
		ToolID:     "oc-grep-1",
		ToolKind:   "search",
		ToolLabel:  "grep TODO · internal/ui",
		ToolDetail: "internal/ui/chat.go:10: // TODO: synthetic\ninternal/ui/runtime.go:42: // TODO: follow-up",
		ToolMeta:   "0.6s",
	}, nil, false)

	// 3. Failing shell command with non-zero exit code.
	exitFail := 1
	app.applyAgentEvent(th, msg, agent.Event{
		Kind:        agent.EventToolStart,
		ToolID:      "oc-sh-2",
		ToolKind:    "command",
		ToolLabel:   "CGO_ENABLED=0 go test ./internal/ui",
		ToolCommand: "CGO_ENABLED=0 go test ./internal/ui",
	}, nil, false)
	app.applyAgentEvent(th, msg, agent.Event{
		Kind:         agent.EventToolEnd,
		ToolID:       "oc-sh-2",
		ToolKind:     "command",
		ToolLabel:    "CGO_ENABLED=0 go test ./internal/ui",
		ToolCommand:  "CGO_ENABLED=0 go test ./internal/ui",
		ToolDetail:   "FAIL\tcove/internal/ui\t0.8s",
		ToolExitCode: &exitFail,
		ToolError:    true,
		ToolMeta:     "0.8s",
	}, nil, false)

	msg.ThinkingLive = false
	msg.WorkOpen = true
	msg.Tools.Open = true
	app.Sync()
	tester.Frame()

	// Verify OpenCode execute tools count as commands ("已运行 2 条命令").
	if !tester.HasText("已运行 2 条命令") {
		t.Fatalf("expected OpenCode execute tools to count as commands in work-log summary")
	}

	// Click grep row to expand and verify the single clean output box renders without extra section chrome.
	if err := tester.Click("搜索 TODO · internal/ui"); err != nil {
		t.Fatalf("click grep tool row: %v", err)
	}
	tester.Advance(250 * time.Millisecond)
	if !tester.HasText("internal/ui/chat.go:10: // TODO: synthetic") {
		t.Fatalf("expected grep return output rendered inside single output box")
	}

	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		app.ThemeMode = 1
		tester.Advance(250 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-tool-io-light.png"), tester.Image())
		app.ThemeMode = 2
		tester.Advance(250 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-tool-io-dark.png"), tester.Image())
	}
}

func TestSettingsPerAgentDefaultModel(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "mycode", "preferences.json")
	app, tester := newHeadlessApp(false, "en")
	registerOfficialTestAgentPlugins(t, app, ProviderOpenCode, ProviderHermes, ProviderZCode)
	app.PrefsPath = prefsPath
	app.LastProvider = ProviderClaude

	// Open a blank tab before visiting Settings so we can verify live sync of
	// untouched blank tabs when their provider's default model changes.
	blankTab := app.openBlankTab(app.focusedPane())
	tester.Frame()
	if blankTab.NewModelID != "" || blankTab.NewEffort != "" {
		t.Fatalf("expected initial blank tab default empty, got model=%q effort=%q", blankTab.NewModelID, blankTab.NewEffort)
	}

	// Open Settings -> Agents.
	if err := tester.Click("Settings"); err != nil {
		t.Fatalf("click Settings: %v", err)
	}
	if err := tester.Click("Agents"); err != nil {
		t.Fatalf("click Agents nav: %v", err)
	}

	// 1. Configure Claude default model -> Claude Opus · Extra High.
	if err := tester.Click("Claude Default model"); err != nil {
		t.Fatalf("open Claude default model picker: %v", err)
	}
	if !app.ModelPicker.Open || !app.ModelPicker.ForSettings || app.ModelPicker.Provider != ProviderClaude {
		t.Fatalf("expected Settings model picker open for Claude, got %+v", app.ModelPicker)
	}
	if err := tester.Click("Claude Opus"); err != nil {
		t.Fatalf("click Claude Opus: %v", err)
	}
	tester.Advance(260 * time.Millisecond)
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-settings-agent-model-picker-en.png"), tester.Image())
	}
	if err := tester.Click("Extra High"); err != nil {
		t.Fatalf("click Extra High effort: %v", err)
	}
	if app.ModelPicker.Open {
		t.Fatalf("expected Settings model picker closed after selecting effort")
	}
	if app.DefaultModels[ProviderClaude] != "opus" || app.DefaultEfforts[ProviderClaude] != "xhigh" {
		t.Fatalf("expected Claude default opus/xhigh, got %q/%q", app.DefaultModels[ProviderClaude], app.DefaultEfforts[ProviderClaude])
	}
	if blankTab.NewModelID != "opus" || blankTab.NewEffort != "xhigh" {
		t.Fatalf("expected open blank tab to sync to Claude default opus/xhigh, got %q/%q", blankTab.NewModelID, blankTab.NewEffort)
	}

	// 2. Configure Codex default model -> GPT-5.4 · Low.
	if err := tester.Click("Codex Default model"); err != nil {
		t.Fatalf("open Codex default model picker: %v", err)
	}
	if err := tester.Click("GPT-5.4"); err != nil {
		t.Fatalf("click GPT-5.4: %v", err)
	}
	if err := tester.Click("Low"); err != nil {
		t.Fatalf("click Low: %v", err)
	}
	if app.DefaultModels[ProviderCodex] != "gpt-5.4" || app.DefaultEfforts[ProviderCodex] != "low" {
		t.Fatalf("expected Codex default gpt-5.4/low, got %q/%q", app.DefaultModels[ProviderCodex], app.DefaultEfforts[ProviderCodex])
	}

	// 3. Configure Antigravity default model -> Gemini 4 Neon · Extra High (concrete ID).
	if err := tester.Click("Antigravity Default model"); err != nil {
		t.Fatalf("open Antigravity default model picker: %v", err)
	}
	if err := tester.Click("Gemini 4 Neon"); err != nil {
		t.Fatalf("click Gemini 4 Neon: %v", err)
	}
	if err := tester.Click("Extra High"); err != nil {
		t.Fatalf("click Extra High for Antigravity: %v", err)
	}
	if app.DefaultModels[ProviderAntigravity] != "gemini-4-neon-xhigh" || app.DefaultEfforts[ProviderAntigravity] != "xhigh" {
		t.Fatalf("expected Antigravity default gemini-4-neon-xhigh/xhigh, got %q/%q",
			app.DefaultModels[ProviderAntigravity], app.DefaultEfforts[ProviderAntigravity])
	}

	// 4. Configure OpenCode default model -> DeepSeek Reasoner (deepseek/deepseek-reasoner).
	if err := tester.Click("OpenCode Default model"); err != nil {
		t.Fatalf("open OpenCode default model picker: %v", err)
	}
	tester.Advance(260 * time.Millisecond)
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-settings-opencode-picker-en.png"), tester.Image())
	}
	if err := tester.Click("DeepSeek Reasoner"); err != nil {
		t.Fatalf("click OpenCode model DeepSeek Reasoner: %v", err)
	}
	if app.DefaultModels[ProviderOpenCode] != "deepseek/deepseek-reasoner" || app.DefaultEfforts[ProviderOpenCode] != "" {
		t.Fatalf("expected OpenCode default deepseek/deepseek-reasoner, got %q/%q",
			app.DefaultModels[ProviderOpenCode], app.DefaultEfforts[ProviderOpenCode])
	}

	// 4b. Configure Hermes default model -> Hermes 4 405B (nousresearch/hermes-4-405b).
	tester.Scroll(ui.Point{X: 700, Y: 400}, 0, 500)
	tester.Frame()
	if err := tester.Click("Hermes Default model"); err != nil {
		t.Fatalf("open Hermes default model picker: %v", err)
	}
	tester.Advance(260 * time.Millisecond)
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-settings-hermes-picker-en.png"), tester.Image())
	}
	if err := tester.Click("Hermes 4 405B"); err != nil {
		t.Fatalf("click Hermes model Hermes 4 405B: %v", err)
	}
	if app.DefaultModels[ProviderHermes] != "nousresearch/hermes-4-405b" || app.DefaultEfforts[ProviderHermes] != "" {
		t.Fatalf("expected Hermes default nousresearch/hermes-4-405b, got %q/%q",
			app.DefaultModels[ProviderHermes], app.DefaultEfforts[ProviderHermes])
	}

	// Configuring other agents in Settings must not overwrite LastProvider.
	if app.LastProvider != ProviderClaude {
		t.Fatalf("expected LastProvider preserved as Claude, got %q", app.LastProvider)
	}

	tester.Advance(260 * time.Millisecond)
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-settings-agents-models-light-en.png"), tester.Image())
	}

	// 5. Verify Escape dismisses open Settings model picker without closing Settings.
	tester.Scroll(ui.Point{X: 700, Y: 400}, 0, -500)
	tester.Frame()
	if err := tester.Click("Claude Default model"); err != nil {
		t.Fatalf("reopen Claude default model picker: %v", err)
	}
	tester.Key(0, ui.KeyEscape)
	if app.ModelPicker.Open || !app.ShowSettings {
		t.Fatalf("expected Escape to close only Settings model picker, open=%v showSettings=%v", app.ModelPicker.Open, app.ShowSettings)
	}

	// 6. Verify persistence on disk and reload into a fresh App instance.
	saved, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("load preferences: %v", err)
	}
	if saved.DefaultModels["claude"] != "opus" || saved.DefaultEfforts["claude"] != "xhigh" ||
		saved.DefaultModels["codex"] != "gpt-5.4" || saved.DefaultEfforts["codex"] != "low" ||
		saved.DefaultModels["antigravity"] != "gemini-4-neon-xhigh" || saved.DefaultEfforts["antigravity"] != "xhigh" ||
		saved.DefaultModels["opencode"] != "deepseek/deepseek-reasoner" ||
		saved.DefaultModels["hermes"] != "nousresearch/hermes-4-405b" {
		t.Fatalf("unexpected persisted defaults: models=%+v efforts=%+v", saved.DefaultModels, saved.DefaultEfforts)
	}

	reloaded := NewApp()
	reloaded.DisableLiveTerminal()
	reloaded.ApplyPreferences(prefsPath, saved)
	if reloaded.defaultModelIDFor(ProviderClaude) != "opus" || reloaded.defaultEffortFor(ProviderClaude) != "xhigh" ||
		reloaded.defaultModelIDFor(ProviderCodex) != "gpt-5.4" || reloaded.defaultEffortFor(ProviderCodex) != "low" ||
		reloaded.defaultModelIDFor(ProviderAntigravity) != "gemini-4-neon-xhigh" || reloaded.defaultEffortFor(ProviderAntigravity) != "xhigh" ||
		reloaded.defaultModelIDFor(ProviderOpenCode) != "deepseek/deepseek-reasoner" ||
		reloaded.defaultModelIDFor(ProviderHermes) != "nousresearch/hermes-4-405b" {
		t.Fatalf("unexpected reloaded defaults: models=%+v efforts=%+v", reloaded.DefaultModels, reloaded.DefaultEfforts)
	}

	// New blank tab inherits the persisted defaults.
	reloadedTab := reloaded.newBlankTab()
	if reloadedTab.NewModelID != "opus" || reloadedTab.NewEffort != "xhigh" {
		t.Fatalf("expected reloaded blank tab opus/xhigh, got %q/%q", reloadedTab.NewModelID, reloadedTab.NewEffort)
	}

	// 7. Verify resetting Codex back to Default (CLI) clears persisted entry.
	if err := tester.Click("Codex Default model"); err != nil {
		t.Fatalf("reopen Codex default model picker: %v", err)
	}
	if err := tester.Click("Default (CLI)"); err != nil {
		t.Fatalf("click Default (CLI): %v", err)
	}
	if app.defaultModelIDFor(ProviderCodex) != "" || app.defaultEffortFor(ProviderCodex) != "" {
		t.Fatalf("expected Codex reset to empty default, got %q/%q", app.defaultModelIDFor(ProviderCodex), app.defaultEffortFor(ProviderCodex))
	}
	saved2, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("reload preferences after reset: %v", err)
	}
	if saved2.DefaultModels["codex"] != "" || saved2.DefaultEfforts["codex"] != "" {
		t.Fatalf("expected Codex removed from persisted defaults, got models=%+v efforts=%+v", saved2.DefaultModels, saved2.DefaultEfforts)
	}

	// 8. Missing CLI disables the Default model trigger so it cannot open the picker.
	mockCLIPath(t, ProviderClaude, ProviderAntigravity, ProviderOpenCode, ProviderHermes, ProviderZCode)
	app.RefreshCLIStatus()
	app.Sync()
	tester.Frame()
	if rect, ok := tester.Find("Codex Default model"); ok {
		tester.ClickAt(ui.Point{X: rect.X + rect.W/2, Y: rect.Y + rect.H/2})
	}
	if app.ModelPicker.Open {
		t.Fatalf("expected missing Codex CLI default model trigger to stay disabled")
	}
	app.CLIStatus = nil

	// 9. Render Dark + zh-Hans Settings -> Agents view and verify search matches "默认模型".
	app.ThemeMode = 2
	app.SetLocale("zh-Hans")
	tester.SetLocale("zh-Hans")
	tester.Advance(260 * time.Millisecond)
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-settings-agents-models-dark-zh.png"), tester.Image())
	}
	app.SettingsSearch = "默认模型"
	tester.Frame()
	if !tester.HasText("Claude") || !tester.HasText("Codex") || !tester.HasText("Antigravity") || !tester.HasText("OpenCode") || !tester.HasText("Hermes") || !tester.HasText("ZCode") {
		t.Fatalf("expected searching '默认模型' in Settings to match all 6 agents")
	}
}

func TestTypographySettingsFontSizeAndPickers(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	app := NewApp()
	app.DisableLiveTerminal()
	app.ThemeMode = 1
	app.ApplyPreferences(prefsPath, config.Preferences{
		Onboarded: true,
		Locale:    "en",
		ThemeMode: 1,
	})
	app.listFontFamiliesFunc = func() []ui.FontFamily {
		return []ui.FontFamily{
			{Name: ".SF NS"}, // internal system family should be filtered out
			{Name: "Inter", Registered: true},
			{Name: "Georgia"},
			{Name: "Helvetica Neue"},
			{Name: "JetBrains Mono", Monospaced: true},
			{Name: "SF Mono", Monospaced: true},
			{Name: "Fira Code", Monospaced: true},
		}
	}
	app.SettingsSection = settingsSecAppearance
	app.OpenSettings()

	tester := ui.NewTester(app.View, 1320, 840)
	tester.SetLocale("en")
	tester.Frame()

	// 1. The default renders 14 px body text and hides the Reset button.
	if got := app.EffectiveFontSize(); got != 14 {
		t.Fatalf("expected default font size 14, got %d", got)
	}
	wantZoom := float32(14) / 13
	if gotZoom := app.uiCtx.Zoom(); gotZoom < wantZoom-0.01 || gotZoom > wantZoom+0.01 {
		t.Fatalf("expected initial zoom ~%v, got %v", wantZoom, gotZoom)
	}
	if !tester.HasText("14 px") {
		t.Fatalf("expected '14 px' readout in Appearance settings")
	}
	if _, ok := tester.Find("Reset"); ok {
		t.Fatalf("expected Reset button hidden at default font size")
	}

	// 2. Increase / decrease / reset via Appearance stepper controls.
	if err := tester.Click("Increase font size"); err != nil {
		t.Fatalf("click increase font size: %v", err)
	}
	if err := tester.Click("Increase font size"); err != nil {
		t.Fatalf("click increase font size 2nd time: %v", err)
	}
	tester.Frame()
	if app.EffectiveFontSize() != 16 {
		t.Fatalf("expected font size 16, got %d", app.EffectiveFontSize())
	}
	wantZoom = float32(16) / 13
	if gotZoom := app.uiCtx.Zoom(); gotZoom < wantZoom-0.01 || gotZoom > wantZoom+0.01 {
		t.Fatalf("expected zoom ~%v, got %v", wantZoom, gotZoom)
	}
	if !tester.HasText("16 px") {
		t.Fatalf("expected '16 px' readout in Appearance settings")
	}
	if err := tester.Click("Decrease font size"); err != nil {
		t.Fatalf("click decrease font size: %v", err)
	}
	if app.EffectiveFontSize() != 15 {
		t.Fatalf("expected font size 15 after decrease, got %d", app.EffectiveFontSize())
	}
	if err := tester.Click("Reset"); err != nil {
		t.Fatalf("click Reset: %v", err)
	}
	if app.EffectiveFontSize() != config.DefaultFontSize {
		t.Fatalf("expected font size reset to %d, got %d", config.DefaultFontSize, app.EffectiveFontSize())
	}

	// 3. Global Cmd+= / Cmd+- / Cmd+0 shortcuts adjust and reset font size.
	tester.Key(ui.Cmd, ui.KeyEqual)
	tester.Key(ui.Cmd, ui.KeyEqual)
	if app.EffectiveFontSize() != 16 {
		t.Fatalf("expected Cmd+= twice -> 16, got %d", app.EffectiveFontSize())
	}
	tester.Key(ui.Cmd, ui.KeyMinus)
	if app.EffectiveFontSize() != 15 {
		t.Fatalf("expected Cmd+- -> 15, got %d", app.EffectiveFontSize())
	}
	tester.Key(ui.Cmd, ui.Key0)
	if app.EffectiveFontSize() != config.DefaultFontSize {
		t.Fatalf("expected Cmd+0 -> %d, got %d", config.DefaultFontSize, app.EffectiveFontSize())
	}

	// 4. Interface font picker: hidden dot-prefixed fonts filtered, search works, selection applies.
	if err := tester.Click("Interface font Default"); err != nil {
		t.Fatalf("open interface font picker: %v", err)
	}
	if !app.FontPicker.Open || app.FontPicker.MonospacedOnly {
		t.Fatalf("expected UI font picker open (MonospacedOnly=false), got %+v", app.FontPicker)
	}
	if tester.HasText(".SF NS") {
		t.Fatalf("expected internal .SF NS font filtered from picker")
	}
	tester.Advance(260 * time.Millisecond)
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-settings-appearance-font-picker-light.png"), tester.Image())
	}
	app.FontPicker.Query = "geor"
	app.Sync()
	tester.Frame()
	if !tester.HasText("Georgia") || tester.HasText("Helvetica Neue") {
		t.Fatalf("expected font search 'geor' to filter down to Georgia")
	}
	if err := tester.Click("Georgia"); err != nil {
		t.Fatalf("pick Georgia: %v", err)
	}
	if app.UIFont != "Georgia" || app.FontPicker.Open {
		t.Fatalf("expected UIFont=Georgia and picker closed, got ui=%q open=%v", app.UIFont, app.FontPicker.Open)
	}
	tester.Frame()
	if !strings.HasPrefix(app.MarkdownOpts.Theme.Font, "Georgia, ") {
		t.Fatalf("expected MarkdownOpts.Theme.Font to start with Georgia, got %q", app.MarkdownOpts.Theme.Font)
	}

	// 5. Code font picker: only monospaced fonts listed; selection updates Markdown + DiffView.
	if err := tester.Click("Code font Default"); err != nil {
		t.Fatalf("open code font picker: %v", err)
	}
	if !app.FontPicker.Open || !app.FontPicker.MonospacedOnly {
		t.Fatalf("expected code font picker open (MonospacedOnly=true), got %+v", app.FontPicker)
	}
	if tester.HasText("Helvetica Neue") {
		t.Fatalf("expected proportional font Helvetica Neue excluded from code font picker")
	}
	if !tester.HasText("JetBrains Mono") || !tester.HasText("Fira Code") {
		t.Fatalf("expected monospaced fonts visible in code font picker")
	}
	if err := tester.Click("JetBrains Mono"); err != nil {
		t.Fatalf("pick JetBrains Mono: %v", err)
	}
	if app.MonoFont != "JetBrains Mono" || app.FontPicker.Open {
		t.Fatalf("expected MonoFont=JetBrains Mono and picker closed, got mono=%q open=%v", app.MonoFont, app.FontPicker.Open)
	}
	tester.Frame()
	if !strings.HasPrefix(app.MarkdownOpts.Theme.CodeFont, "JetBrains Mono, ") {
		t.Fatalf("expected MarkdownOpts.Theme.CodeFont to start with JetBrains Mono, got %q", app.MarkdownOpts.Theme.CodeFont)
	}

	// 6. Set font size to 15 and verify persistence round-trip and DiffView font propagation.
	app.SetFontSize(15)
	app.persistWG.Wait()
	saved, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("load preferences: %v", err)
	}
	if saved.FontSize != 15 || saved.UIFont != "Georgia" || saved.MonoFont != "JetBrains Mono" {
		t.Fatalf("unexpected persisted typography: size=%d ui=%q mono=%q", saved.FontSize, saved.UIFont, saved.MonoFont)
	}
	reloaded := NewApp()
	reloaded.DisableLiveTerminal()
	reloaded.ApplyPreferences(prefsPath, saved)
	if reloaded.EffectiveFontSize() != 15 || reloaded.UIFont != "Georgia" || reloaded.MonoFont != "JetBrains Mono" {
		t.Fatalf("unexpected reloaded typography: size=%d ui=%q mono=%q", reloaded.EffectiveFontSize(), reloaded.UIFont, reloaded.MonoFont)
	}

	// Verify DiffView picks up the selected CodeFont when workspace is rendered.
	app.closeSettings()
	app.ShowDiff = true
	app.Sync()
	tester.Frame()
	if th := app.activeThread(); th != nil && len(th.Files) > 0 {
		if !strings.HasPrefix(th.Files[0].PanelDiff.Font.Family, "JetBrains Mono, ") {
			t.Fatalf("expected DiffView Font.Family to start with JetBrains Mono, got %q", th.Files[0].PanelDiff.Font.Family)
		}
		if vh := th.Files[0].PanelDiff.ViewportHeight(); vh <= 0 {
			n, ok := tester.Find("New text")
			t.Fatalf("expected DiffView ViewportHeight > 0, got %v (hunks=%d comparing=%v findNewText=%v bounds=%+v)", vh, len(th.Files[0].PanelDiff.Hunks()), th.Files[0].PanelDiff.Comparing(), ok, n)
		}
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(260 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-workspace-font15-light.png"), tester.Image())
	}

	// 7. Dark + zh-Hans Settings -> Appearance snapshot & search filtering.
	app.ThemeMode = 2
	app.SetLocale("zh-Hans")
	tester.SetLocale("zh-Hans")
	app.SettingsSection = settingsSecAppearance
	app.OpenSettings()
	app.Sync()
	tester.Advance(260 * time.Millisecond)
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-settings-appearance-typography-dark-zh.png"), tester.Image())
	}
	app.SettingsSearch = "字号"
	app.Sync()
	tester.Frame()
	if !tester.HasText("15 px") {
		t.Fatalf("expected searching '字号' to keep Font size row visible")
	}

	// 8. Reset Interface font and Code font back to Default clears saved overrides.
	app.SettingsSearch = ""
	app.Sync()
	tester.Frame()
	if err := tester.Click("界面字体 Georgia"); err != nil {
		t.Fatalf("reopen UI font picker: %v", err)
	}
	if err := tester.Click("系统默认"); err != nil {
		t.Fatalf("reset UI font to default: %v", err)
	}
	if app.UIFont != "" {
		t.Fatalf("expected UIFont cleared, got %q", app.UIFont)
	}
	if err := tester.Click("代码字体 JetBrains Mono"); err != nil {
		t.Fatalf("reopen Code font picker: %v", err)
	}
	if err := tester.Click("系统默认"); err != nil {
		t.Fatalf("reset Code font to default: %v", err)
	}
	if app.MonoFont != "" {
		t.Fatalf("expected MonoFont cleared, got %q", app.MonoFont)
	}
}

func TestPermissionModeMemoryPersistsAcrossNewTabsWorktreesAndRestart(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	app.PrefsPath = prefsPath

	// 1. Picking a permission mode on a bound Claude thread remembers it for Claude
	//    and persists it to preferences.json.
	if err := tester.Click("自动审批 ▾"); err != nil {
		t.Fatalf("open Claude permission popover: %v", err)
	}
	if err := tester.Click("跳过权限"); err != nil {
		t.Fatalf("select Claude bypassPermissions: %v", err)
	}
	if app.activeThread().Mode != agent.ModeClaudeBypass {
		t.Fatalf("expected Claude thread ModeClaudeBypass, got %q", app.activeThread().Mode)
	}

	// 2. Picking a permission mode on a bound Antigravity thread remembers it for Antigravity
	//    independently without overwriting Claude's remembered mode.
	if err := tester.Click("Align DataTable hairlines to Arc foundation"); err != nil {
		t.Fatalf("select Antigravity thread: %v", err)
	}
	if err := tester.Click("自动模式 ▾"); err != nil {
		t.Fatalf("open Antigravity permission popover: %v", err)
	}
	if err := tester.Click("跳过权限"); err != nil {
		t.Fatalf("select Antigravity bypass: %v", err)
	}
	if app.activeThread().Mode != agent.ModeAgyBypass {
		t.Fatalf("expected Antigravity thread ModeAgyBypass, got %q", app.activeThread().Mode)
	}

	// 3. Opening a fresh blank tab inherits Claude's remembered mode (since LastProvider defaults to Claude).
	blank := app.openBlankTab(app.focusedPane())
	if blank.NewProvider != ProviderClaude || blank.NewMode != agent.ModeClaudeBypass {
		t.Fatalf("expected blank tab to inherit Claude ModeClaudeBypass, got prov=%q mode=%q", blank.NewProvider, blank.NewMode)
	}
	tester.Frame()

	// 4. Switching the blank tab to Antigravity picks Antigravity's remembered mode;
	//    picking a different mode on the blank tab updates & persists Antigravity's memory.
	if err := tester.Click("Claude ▾"); err != nil {
		t.Fatalf("open blank tab model picker: %v", err)
	}
	if err := tester.Click("Antigravity ›"); err != nil {
		t.Fatalf("switch blank picker to Antigravity: %v", err)
	}
	if err := tester.Click("Gemini 4 Neon"); err != nil {
		t.Fatalf("open Gemini 4 Neon effort submenu: %v", err)
	}
	if err := tester.Click("极高"); err != nil {
		t.Fatalf("pick Extra High effort: %v", err)
	}
	if blank.NewProvider != ProviderAntigravity || blank.NewMode != agent.ModeAgyBypass {
		t.Fatalf("expected blank tab switched to Antigravity to inherit ModeAgyBypass, got prov=%q mode=%q", blank.NewProvider, blank.NewMode)
	}
	if err := tester.Click("跳过权限 ▾"); err != nil {
		t.Fatalf("open blank Antigravity permission popover: %v", err)
	}
	if err := tester.Click("自动改文件"); err != nil {
		t.Fatalf("select Antigravity accept-edits on blank tab: %v", err)
	}
	if blank.NewMode != agent.ModeAgyAcceptEdits {
		t.Fatalf("expected blank tab ModeAgyAcceptEdits, got %q", blank.NewMode)
	}

	// 5. Creating a new project session via the sidebar "+" button inherits the remembered mode
	//    for the selected provider (Antigravity -> accept-edits) instead of resetting to auto.
	if err := tester.Click("在 acme/api-server 中新建会话"); err != nil {
		t.Fatalf("open direct project session: %v", err)
	}
	app.activeTab().NewPrompt = "verify mode memory"
	if err := tester.Click("开始对话"); err != nil {
		t.Fatalf("start direct project session: %v", err)
	}
	created := app.activeThread()
	if created == nil || created.Provider != ProviderAntigravity || created.Mode != agent.ModeAgyAcceptEdits {
		t.Fatalf("expected new project thread to inherit Antigravity accept-edits, got %+v", created)
	}

	// 6. Reloading preferences into a fresh App (simulating app restart) preserves
	//    per-provider permission mode memory for both new tabs and new worktrees.
	loaded, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if loaded.DefaultModes["claude"] != string(agent.ModeClaudeBypass) ||
		loaded.DefaultModes["antigravity"] != string(agent.ModeAgyAcceptEdits) {
		t.Fatalf("unexpected persisted DefaultModes: %+v", loaded.DefaultModes)
	}
	reloaded := NewApp()
	reloaded.DisableLiveTerminal()
	reloaded.ApplyPreferences(prefsPath, loaded)
	reloadedTab := reloaded.newBlankTab()
	if reloadedTab.NewProvider != ProviderAntigravity || reloadedTab.NewMode != agent.ModeAgyAcceptEdits {
		t.Fatalf("expected reloaded blank tab Antigravity accept-edits, got prov=%q mode=%q", reloadedTab.NewProvider, reloadedTab.NewMode)
	}
	if got := reloaded.defaultModeFor(ProviderClaude); got != agent.ModeClaudeBypass {
		t.Fatalf("expected reloaded Claude default mode bypassPermissions, got %q", got)
	}
}

func savePNG(t *testing.T, path string, img image.Image) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create %s: %v", path, err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatalf("encode %s: %v", path, err)
	}
}

func TestThreadUnreadMenuAndBackgroundCompletion(t *testing.T) {
	for _, theme := range []struct {
		name string
		dark bool
	}{{"light", false}, {"dark", true}} {
		t.Run(theme.name, func(t *testing.T) {
			app, tester := newHeadlessApp(theme.dark, "en")
			defer app.Close()
			const tabLabel = "Tab Add rate limiting to the public API"

			if err := tester.RightClick(tabLabel); err != nil {
				t.Fatal(err)
			}
			if err := tester.Click("Mark as unread"); err != nil {
				t.Fatal(err)
			}
			thread := app.activeThread()
			if !thread.Unread {
				t.Fatal("manual unread should remain set while the tab stays open")
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				tester.Advance(260 * time.Millisecond)
				savePNG(t, filepath.Join(dir, "mycode-unread-"+theme.name+".png"), tester.Image())
			}
			if err := tester.Click(tabLabel); err != nil {
				t.Fatal(err)
			}
			if thread.Unread {
				t.Fatal("opening the tab should clear unread")
			}

			result := &Message{ID: "synthetic-result"}
			thread.Messages = []*Message{result}
			thread.Status = StatusRunning
			if err := tester.RightClick(tabLabel); err != nil {
				t.Fatal(err)
			}
			tester.SetWindowActive(false)
			app.applyAgentEvent(thread, result, agent.Event{Kind: agent.EventDone}, nil, false)
			tester.Frame()
			if _, ok := tester.Find(app.t("menu.markRead")); !ok {
				t.Fatal("open menu did not reflect the newly unread response")
			}
			if !thread.Unread || thread.Status != StatusReady {
				t.Fatalf("background completion = unread %v, status %v", thread.Unread, thread.Status)
			}
		})
	}
}

func TestThreadUnreadLifecycleAndSidebarUX(t *testing.T) {
	for _, theme := range []struct {
		name string
		dark bool
	}{{"light", false}, {"dark", true}} {
		t.Run(theme.name, func(t *testing.T) {
			app, tester := newHeadlessApp(theme.dark, "en")
			defer app.Close()

			th1 := app.threadByID("th-1")
			th2 := app.threadByID("th-2")
			if th1 == nil || th2 == nil {
				t.Fatal("expected seeded th-1 and th-2")
			}

			// 1. Auto-unread clears when window returns to foreground; manual unread stays.
			res1 := &Message{ID: "syn-1"}
			th1.Messages = []*Message{res1}
			th1.Status = StatusRunning
			tester.SetWindowActive(false)
			app.applyAgentEvent(th1, res1, agent.Event{Kind: agent.EventDone}, nil, false)
			if !th1.Unread {
				t.Fatal("background completion should set unread")
			}
			tester.SetWindowActive(true)
			tester.Frame()
			if th1.Unread {
				t.Fatal("returning window to foreground should clear auto-unread on visible tab")
			}

			// Manual unread survives a background/foreground round-trip.
			const tab1Label = "Tab Add rate limiting to the public API"
			if err := tester.RightClick(tab1Label); err != nil {
				t.Fatal(err)
			}
			if err := tester.Click("Mark as unread"); err != nil {
				t.Fatal(err)
			}
			if !th1.Unread {
				t.Fatal("manual unread should be set")
			}
			tester.SetWindowActive(false)
			tester.Frame()
			tester.SetWindowActive(true)
			tester.Frame()
			if !th1.Unread {
				t.Fatal("manual unread should survive window focus round-trip")
			}

			// Sending a message clears even manual unread.
			app.Panes[0].currentTab().ComposerInput = "Follow-up synthetic message"
			app.sendMessageInTab(app.Panes[0], app.Panes[0].currentTab())
			tester.Frame()
			if th1.Unread {
				t.Fatal("sending a message should clear unread")
			}

			// 2. Cancelled turn must not mark unread, while approval and question do.
			tester.SetWindowActive(false)
			resCancel := &Message{ID: "syn-cancel"}
			th1.Messages = append(th1.Messages, resCancel)
			th1.Status = StatusRunning
			app.applyAgentEvent(th1, resCancel, agent.Event{Kind: agent.EventDone, Outcome: agent.TurnCancelled}, nil, false)
			if th1.Unread {
				t.Fatal("cancelled turn should not mark thread unread")
			}

			resWait := &Message{ID: "syn-wait"}
			th1.Messages = append(th1.Messages, resWait)
			th1.Status = StatusRunning
			app.applyAgentEvent(th1, resWait, agent.Event{Kind: agent.EventApproval, ApprovalID: "ap-syn", ApprovalHeadline: "Run synthetic tool"}, nil, false)
			if !th1.Unread {
				t.Fatal("background approval should mark thread unread")
			}
			tester.SetWindowActive(true)
			tester.Frame()
			if th1.Unread {
				t.Fatal("returning to foreground should clear approval auto-unread")
			}

			// 3. Settings overlay completion clears when closing Settings.
			app.OpenSettings()
			tester.Frame()
			resSettings := &Message{ID: "syn-settings"}
			th1.Messages = append(th1.Messages, resSettings)
			th1.Status = StatusRunning
			app.applyAgentEvent(th1, resSettings, agent.Event{Kind: agent.EventDone}, nil, false)
			if !th1.Unread {
				t.Fatal("completion while Settings is open should mark thread unread")
			}
			app.closeSettings()
			tester.Frame()
			if th1.Unread {
				t.Fatal("closing Settings should clear auto-unread on visible tab")
			}

			// 4. Right-clicking an inactive session in the sidebar keeps the active session intact and marks it unread.
			if app.Panes[0].ActiveTab != 0 {
				t.Fatalf("expected ActiveTab 0, got %d", app.Panes[0].ActiveTab)
			}
			if err := tester.RightClick("Fix concurrent JWT refresh race condition"); err != nil {
				t.Fatal(err)
			}
			if app.Panes[0].ActiveTab != 0 {
				t.Fatalf("right-clicking inactive sidebar session switched ActiveTab to %d", app.Panes[0].ActiveTab)
			}
			if err := tester.Click("Mark as unread"); err != nil {
				t.Fatal(err)
			}
			if !th2.Unread || app.Panes[0].ActiveTab != 0 {
				t.Fatalf("after marking inactive session unread: th2.Unread=%v ActiveTab=%d", th2.Unread, app.Panes[0].ActiveTab)
			}

			// 5. Sidebar session right-click marks read/unread without switching tabs.
			if err := tester.RightClick("Fix concurrent JWT refresh race condition · Unread"); err != nil {
				t.Fatalf("right-click sidebar unread session: %v", err)
			}
			if err := tester.Click("Mark as read"); err != nil {
				t.Fatalf("click Mark as read in sidebar menu: %v", err)
			}
			if th2.Unread || app.ActiveThreadID != "th-1" {
				t.Fatalf("sidebar Mark as read: th2.Unread=%v ActiveThreadID=%q", th2.Unread, app.ActiveThreadID)
			}
			if err := tester.RightClick("Fix concurrent JWT refresh race condition"); err != nil {
				t.Fatalf("right-click sidebar read session: %v", err)
			}
			if err := tester.Click("Mark as unread"); err != nil {
				t.Fatalf("click Mark as unread in sidebar menu: %v", err)
			}
			if !th2.Unread || app.ActiveThreadID != "th-1" {
				t.Fatalf("sidebar Mark as unread: th2.Unread=%v ActiveThreadID=%q", th2.Unread, app.ActiveThreadID)
			}

			// 6. Collapsed repo header propagates unread state.
			app.RepoCollapsed[th2.RepoID] = true
			app.markSidebar()
			tester.Frame()
			if _, ok := tester.Find("acme/api-server · Unread"); !ok {
				t.Fatal("collapsed repo header should expose unread state")
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				tester.Advance(260 * time.Millisecond)
				savePNG(t, filepath.Join(dir, "mycode-unread-ux-"+theme.name+".png"), tester.Image())
			}
			app.RepoCollapsed[th2.RepoID] = false
			app.markSidebar()
			tester.Frame()

			// 7. Clicking an unread sibling session directly under the repo selects it and clears unread.
			th2Sib := &Thread{
				ID:           "th-2-sib",
				RepoID:       th2.RepoID,
				Title:        "Sibling unread check",
				Branch:       th2.Branch,
				BaseBranch:   th2.BaseBranch,
				WorktreePath: th2.WorktreePath,
				Provider:     ProviderCodex,
				Status:       StatusReady,
				Unread:       true,
				IsDemo:       true,
			}
			th2.Unread = false
			app.Threads = append(app.Threads, th2Sib)
			app.markSidebar()
			tester.Frame()
			if err := tester.Click("Sibling unread check · Unread"); err != nil {
				t.Fatalf("click unread sibling session: %v", err)
			}
			if app.ActiveThreadID != th2Sib.ID || th2Sib.Unread {
				t.Fatalf("clicking unread sibling selected %q (unread=%v), want %q (unread=false)", app.ActiveThreadID, th2Sib.Unread, th2Sib.ID)
			}

			// 8. Closing active tab reveals unread tab and clears its unread.
			app.setThreadUnread(th1, true)
			app.selectThread(th2.ID)
			tester.Frame()
			// Close tab for th2Sib if open, then close th2 to reveal th1.
			p := app.Panes[0]
			for i := len(p.Tabs) - 1; i >= 0; i-- {
				if p.Tabs[i].ThreadID == th2Sib.ID {
					app.closeTab(p, i)
				}
			}
			app.selectThread(th2.ID)
			app.setThreadUnread(th1, true)
			tester.Frame()
			app.closeTab(p, p.ActiveTab)
			tester.Frame()
			if app.ActiveThreadID != th1.ID || th1.Unread {
				t.Fatalf("closing active tab landed on %q (unread=%v), want %q (unread=false)", app.ActiveThreadID, th1.Unread, th1.ID)
			}
		})
	}
}

func TestWorkspacePanelCommandsCloseSettings(t *testing.T) {
	for _, action := range []string{"act-toggle-sidebar", "act-toggle-diff"} {
		t.Run(action, func(t *testing.T) {
			a, tt := newHeadlessApp(false, "en")
			defer a.Close()
			a.ShowDiff = true
			a.setPreviewFile(a.activeThread().ID, newDiffFile("sample.md", "sample.md", "", "", "sample"))
			a.OpenSettings()
			a.LangPicker.Open = true
			a.Sync()
			tt.Frame()
			for _, item := range a.buildCommandPaletteItems() {
				if item.id != action {
					continue
				}
				item.run()
				tt.Frame()
				if a.ShowSettings || a.LangPicker.Open || !a.chatWrapEl.Valid() {
					t.Error("panel command did not close settings and its picker")
				}
				if action == "act-toggle-sidebar" {
					if !a.SidebarHidden || a.PreviewFile == nil {
						t.Error("sidebar toggle changed the preview or left the sidebar open")
					}
				} else if a.ShowDiff || a.PreviewFile != nil || a.PreviewThreadID != "" {
					t.Error("closed diff retained the file preview")
				}
				return
			}
			t.Fatal("missing panel command")
		})
	}
}
