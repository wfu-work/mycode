package mycodeui

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"

	"github.com/egoist/mygo/ui"
)

func mockCLIPath(t *testing.T, providers ...Provider) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	ext := ""
	if runtime.GOOS == "windows" {
		t.Setenv("NoDefaultCurrentDirectoryInExePath", "1")
		t.Setenv("PATHEXT", ".EXE")
		t.Setenv("LOCALAPPDATA", dir)
		t.Setenv("CODEX_HOME", dir)
		t.Setenv("CODEX_INSTALL_DIR", "")
		ext = ".exe"
	}
	for _, provider := range providers {
		name := agent.BinaryName(agent.Provider(provider)) + ext
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o700); err != nil {
			t.Fatalf("create test CLI %s: %v", name, err)
		}
	}
}

func TestOnboardingSelectsDetectedCLIs(t *testing.T) {
	mockCLIPath(t, ProviderCodex)
	app := NewApp()
	app.DisableLiveTerminal()
	app.ApplyPreferences("", config.DefaultPreferences())
	app.RefreshCLIStatus()

	tester := ui.NewTester(app.View, 1320, 840)
	tester.SetLocale("zh-Hans")
	if err := tester.Click("继续"); err != nil {
		t.Fatalf("open Agent selection: %v", err)
	}
	if !app.EnabledAgents[ProviderCodex] || app.EnabledAgents[ProviderClaude] || app.EnabledAgents[ProviderAntigravity] || app.EnabledAgents[ProviderOpenCode] || app.EnabledAgents[ProviderHermes] || app.EnabledAgents[ProviderZCode] || app.EnabledAgents[ProviderPi] {
		t.Fatalf("expected only the detected Codex CLI to be selected, got %v", app.EnabledAgents)
	}
	if !tester.HasText("已选 1 项") {
		t.Fatal("expected onboarding to show one selected Agent")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
		tester.Advance(260 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-onboarding-detected-light-zh.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		tester.Advance(260 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-onboarding-detected-dark-zh.png"), tester.Image())
	}

	missing, ok := tester.Find("Claude")
	if !ok {
		t.Fatal("expected missing Claude CLI to be shown")
	}
	tester.ClickAt(ui.Point{X: missing.X + missing.W/2, Y: missing.Y + missing.H/2})
	if app.EnabledAgents[ProviderClaude] {
		t.Fatal("clicking a missing Agent must not select it")
	}

	mockCLIPath(t, ProviderCodex, ProviderClaude)
	app.RefreshCLIStatus()
	app.Sync()
	tester.Frame()
	if err := tester.Click("Claude"); err != nil {
		t.Fatalf("select Claude after detection: %v", err)
	}
	app.RefreshCLIStatus()
	if !app.EnabledAgents[ProviderClaude] {
		t.Fatal("expected re-detection to preserve the manual selection")
	}
}

func TestOnboardingWithoutDetectedCLIs(t *testing.T) {
	mockCLIPath(t)
	app := NewApp()
	app.DisableLiveTerminal()
	app.ApplyPreferences("", config.DefaultPreferences())
	app.RefreshCLIStatus()
	if count := app.enabledAgentCount(); count != 0 {
		t.Fatalf("expected zero default selections, got %d", count)
	}

	tester := ui.NewTester(app.View, 1320, 840)
	tester.SetLocale("en")
	if err := tester.Click("Continue"); err != nil {
		t.Fatalf("open Agent selection: %v", err)
	}
	if err := tester.Click("Get started (0)"); err != nil {
		t.Fatalf("finish onboarding without installed Agents: %v", err)
	}
	if app.ShowOnboarding {
		t.Fatal("expected onboarding to finish when no CLI can be selected")
	}
}

func TestOnboardingGrokBuild(t *testing.T) {
	const grok Provider = "grok"
	mockCLIPath(t, grok)
	app := NewApp()
	app.DisableLiveTerminal()
	registerOfficialTestAgentPlugins(t, app, grok)
	app.ApplyPreferences("", config.DefaultPreferences())
	app.RefreshCLIStatus()

	tester := ui.NewTester(app.View, 880, 580)
	tester.SetLocale("en")
	if err := tester.Click("Continue"); err != nil {
		t.Fatal(err)
	}
	if !tester.HasText("Grok Build") || !app.canSelectAgent(grok) {
		t.Fatalf("expected detected Grok Build to be selected, got %v", app.EnabledAgents)
	}
	if bounds, ok := tester.Find("Get started (1)"); !ok || bounds.Y < 24 || bounds.Y+bounds.H > 556 {
		t.Fatalf("onboarding button is outside the minimum window: %+v", bounds)
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-onboarding-grok-compact-en.png"), tester.Image())
	}
	if err := tester.Click("Get started (1)"); err != nil {
		t.Fatal(err)
	}
	tab := &ChatTab{}
	if opt := app.syncBlankAgent(tab); opt.Provider != grok || opt.CLI != "grok" {
		t.Fatalf("new session picked %+v; want Grok Build", opt)
	}
}

func TestOnboardingKimiAndDSH(t *testing.T) {
	mockCLIPath(t, ProviderKimi, ProviderDSH)
	app := NewApp()
	app.DisableLiveTerminal()
	registerOfficialTestAgentPlugins(t, app, ProviderKimi, ProviderDSH)
	app.ApplyPreferences("", config.DefaultPreferences())
	app.RefreshCLIStatus()

	tester := ui.NewTester(app.View, 1080, 720)
	tester.SetLocale("en")
	if err := tester.Click("Continue"); err != nil {
		t.Fatal(err)
	}
	if !app.canSelectAgent(ProviderKimi) || !app.canSelectAgent(ProviderDSH) {
		t.Fatalf("expected detected Kimi and DSH to be selected, got %v", app.EnabledAgents)
	}
	if !tester.HasText("Kimi") || !tester.HasText("DSH") {
		t.Fatalf("expected Kimi and DSH rows in onboarding")
	}
	if err := tester.Click("Get started (2)"); err != nil {
		t.Fatal(err)
	}
	tab := &ChatTab{}
	if opt := app.syncBlankAgent(tab); opt.Provider != ProviderKimi || opt.CLI != "kimi" {
		t.Fatalf("new session picked %+v; want Kimi", opt)
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		app.OpenSettings()
		app.SettingsSection = settingsSecAgents
		app.SettingsSearch = "kimi"
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
		savePNG(t, filepath.Join(dir, "mycode-settings-kimi-light.png"), tester.Image())
		app.SettingsSearch = "dsh"
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		savePNG(t, filepath.Join(dir, "mycode-settings-dsh-dark.png"), tester.Image())
	}
	app.EnabledAgents[ProviderKimi] = false
	tab2 := &ChatTab{}
	if opt := app.syncBlankAgent(tab2); opt.Provider != ProviderDSH || opt.CLI != "dsh" {
		t.Fatalf("new session picked %+v; want DSH", opt)
	}
}

func TestOnboardingDroid(t *testing.T) {
	mockCLIPath(t, ProviderDroid)
	app := NewApp()
	app.DisableLiveTerminal()
	registerOfficialTestAgentPlugins(t, app, ProviderDroid)
	app.ApplyPreferences("", config.DefaultPreferences())
	app.RefreshCLIStatus()

	tester := ui.NewTester(app.View, 1080, 720)
	tester.SetLocale("en")
	if err := tester.Click("Continue"); err != nil {
		t.Fatal(err)
	}
	if !app.canSelectAgent(ProviderDroid) {
		t.Fatalf("expected detected Droid to be selected, got %v", app.EnabledAgents)
	}
	if !tester.HasText("Droid") {
		t.Fatalf("expected Droid row in onboarding")
	}
	if err := tester.Click("Get started (1)"); err != nil {
		t.Fatal(err)
	}
	tab := &ChatTab{}
	if opt := app.syncBlankAgent(tab); opt.Provider != ProviderDroid || opt.CLI != "droid" {
		t.Fatalf("new session picked %+v; want Droid", opt)
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		app.OpenSettings()
		app.SettingsSection = settingsSecAgents
		app.SettingsSearch = "droid"
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
		savePNG(t, filepath.Join(dir, "mycode-settings-droid-light.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		savePNG(t, filepath.Join(dir, "mycode-settings-droid-dark.png"), tester.Image())
	}
}

func TestCLIStatusPreservesSavedAgentPreferences(t *testing.T) {
	mockCLIPath(t, ProviderCodex)
	app := NewApp()
	app.DisableLiveTerminal()
	prefs := config.DefaultPreferences()
	prefs.Onboarded = true
	prefs.EnabledAgents = []string{string(ProviderClaude)}
	app.ApplyPreferences("", prefs)
	app.RefreshCLIStatus()
	if !app.EnabledAgents[ProviderClaude] || app.EnabledAgents[ProviderCodex] {
		t.Fatalf("expected only the saved Agent to be enabled, got %v", app.EnabledAgents)
	}
}

func TestOnboardingMiMoCode(t *testing.T) {
	const provider Provider = "mimocode"
	mockCLIPath(t, provider)
	app := NewApp()
	app.DisableLiveTerminal()
	registerOfficialTestAgentPlugins(t, app, provider)
	app.ApplyPreferences("", config.DefaultPreferences())
	app.RefreshCLIStatus()

	tester := ui.NewTester(app.View, 880, 580)
	tester.SetLocale("zh-Hans")
	if err := tester.Click("继续"); err != nil {
		t.Fatal(err)
	}
	if count := app.enabledAgentCount(); count != 1 || !app.canSelectAgent(provider) {
		t.Fatalf("expected only MiMo Code to be available and selected, got %v", app.EnabledAgents)
	}
	centerCard := func() {
		card, ok := tester.Find("MiMo Code")
		if !ok {
			t.Fatal("MiMo Code card missing")
		}
		tester.Scroll(ui.Point{X: 440, Y: 315}, 0, card.Y+card.H/2-315)
		tester.Advance(260 * time.Millisecond)
	}
	centerCard()
	if bounds, ok := tester.Find("MiMo Code"); !ok || bounds.Y < 180 || bounds.Y+bounds.H > 475 {
		t.Fatalf("MiMo Code card is outside the minimum window after scrolling: %+v", bounds)
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-onboarding-mimocode-light.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		centerCard()
		savePNG(t, filepath.Join(dir, "mycode-onboarding-mimocode-dark.png"), tester.Image())
	}
	if err := tester.Click("进入 MyCode (1)"); err != nil {
		t.Fatal(err)
	}
	if opt := app.syncBlankAgent(&ChatTab{}); opt.Provider != provider || opt.CLI != "mimo" {
		t.Fatalf("new session picked %+v, want MiMo Code", opt)
	}
}

func TestOnboardingACPAgents(t *testing.T) {
	const omp, codebuddy, cursor Provider = "ohmypi", "codebuddy", "cursor"
	mockCLIPath(t, omp, codebuddy, cursor, "copilot", "qwen", "kiro", "cline")
	app := NewApp()
	app.DisableLiveTerminal()
	registerOfficialTestAgentPlugins(t, app, omp, codebuddy, cursor, ProviderCopilot, ProviderQwen, ProviderKiro, ProviderCline)
	app.ApplyPreferences("", config.DefaultPreferences())
	app.RefreshCLIStatus()

	tester := ui.NewTester(app.View, 880, 580)
	tester.SetLocale("en")
	if err := tester.Click("Continue"); err != nil {
		t.Fatal(err)
	}
	if !app.canSelectAgent(omp) || !app.canSelectAgent(codebuddy) || !app.canSelectAgent(cursor) || app.enabledAgentCount() != 7 {
		t.Fatalf("expected detected Agents to be available and selected, got %v", app.EnabledAgents)
	}
	if card, ok := tester.Find("CodeBuddy"); ok {
		tester.Scroll(ui.Point{X: 440, Y: 315}, 0, card.Y+card.H/2-315)
		tester.Advance(260 * time.Millisecond)
	}
	for _, label := range []string{"Oh My Pi", "CodeBuddy", "Cursor Agent"} {
		if bounds, ok := tester.Find(label); !ok || bounds.Y < 0 || bounds.Y+bounds.H > 540 {
			t.Fatalf("%s card outside window: %+v", label, bounds)
		}
	}
	tester.Scroll(ui.Point{X: 440, Y: 315}, 0, 1500)
	tester.Advance(260 * time.Millisecond)
	for _, label := range []string{"GitHub Copilot CLI", "Qwen Code", "Kiro", "Cline"} {
		if bounds, ok := tester.Find(label); !ok || bounds.Y < 0 || bounds.Y+bounds.H > 540 {
			t.Fatalf("%s card is outside the minimum window after scrolling: %+v", label, bounds)
		}
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-onboarding-new-agents-light.png"), tester.Image())
	}
	if err := tester.Click("Get started (7)"); err != nil {
		t.Fatal(err)
	}
	for p, bin := range map[Provider]string{omp: "omp", codebuddy: "codebuddy", cursor: "cursor-agent", "copilot": "copilot", "qwen": "qwen", "kiro": "kiro-cli", "cline": "cline"} {
		if opt := app.syncBlankAgent(&ChatTab{NewProvider: p}); opt.Provider != p || opt.CLI != bin {
			t.Fatalf("new session picked %+v, want %s", opt, p)
		}
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		app.OpenSettings()
		app.SettingsSection = settingsSecAgents
		app.SettingsSearch = "codebuddy"
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		savePNG(t, filepath.Join(dir, "mycode-settings-codebuddy-dark.png"), tester.Image())
		app.SettingsSearch = "cursor"
		app.LocaleOverride = "zh-Hans"
		tester.SetLocale("zh-Hans")
		app.Sync()
		tester.Frame()
		savePNG(t, filepath.Join(dir, "mycode-settings-cursor-zh-dark.png"), tester.Image())
		app.SettingsSearch = "copilot"
		app.Sync()
		tester.Frame()
		savePNG(t, filepath.Join(dir, "mycode-settings-copilot-zh-dark.png"), tester.Image())
	}
}
