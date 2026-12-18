package mycodeui

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"mycode/internal/config"
	"mycode/internal/git"
	"mycode/internal/process"
	"mycode/internal/storage"

	"github.com/egoist/mygo/ui"
)

func TestGeneralSettingsFullFlow(t *testing.T) {
	for _, tc := range []struct {
		name      string
		locale    string
		themeMode int
	}{
		{"dark-zh", "zh-Hans", 2},
		{"light-en", "en", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dataDir := filepath.Join(t.TempDir(), "mycode")
			prefsPath := filepath.Join(dataDir, "preferences.json")
			cacheFile := filepath.Join(dataDir, "cache", "avatar.bin")
			if err := os.MkdirAll(filepath.Dir(cacheFile), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(cacheFile, make([]byte, 4096), 0o600); err != nil {
				t.Fatal(err)
			}

			app := NewApp()
			app.DisableLiveTerminal()
			app.ApplyPreferences(prefsPath, config.Preferences{
				Onboarded: true,
				Locale:    tc.locale,
				ThemeMode: tc.themeMode,
			})
			defer app.Close()

			var (
				launchState   bool
				launchCalls   int
				sleepStarts   atomic.Int32
				sleepStops    atomic.Int32
				revealedPath  string
				cliInstalled  bool
				cliInstallHit int
				cliRemoveHit  int
				extTermID     string
				extTermDir    string
				quitCalls     int
			)
			app.setLaunchAtLoginFunc = func(on bool) error {
				launchCalls++
				launchState = on
				return nil
			}
			app.sleepInhibitor = process.NewSleepInhibitorWithHook(func() (func(), error) {
				sleepStarts.Add(1)
				return func() { sleepStops.Add(1) }, nil
			})
			app.revealFileFunc = func(p string) { revealedPath = p }
			app.openExternalTermFunc = func(termID, dir string) error {
				extTermID = termID
				extTermDir = dir
				return nil
			}
			app.cliInstallStatusFunc = func() process.CLIInstallStatus {
				if cliInstalled {
					return process.CLIInstallStatus{Installed: true, LinkPath: "/usr/local/bin/mycode", InPATH: true}
				}
				return process.CLIInstallStatus{}
			}
			app.installCLIFunc = func() (string, error) {
				cliInstallHit++
				cliInstalled = true
				return "/usr/local/bin/mycode", nil
			}
			app.uninstallCLIFunc = func() error {
				cliRemoveHit++
				cliInstalled = false
				return nil
			}
			app.quitAppFunc = func() { quitCalls++ }

			exportPath := filepath.Join(t.TempDir(), "backup.json")
			app.saveFileFunc = func(string) (string, error) { return exportPath, nil }
			app.pickFilesFunc = func() ([]string, error) { return []string{exportPath}, nil }

			app.ShowSettings = true
			app.SettingsSection = settingsSecGeneral
			tester := ui.NewTester(app.View, 1280, 1800)

			// 1. All 4 grouped sections render cleanly.
			for _, want := range []string{
				app.t("settings.general.groupWorkspace"),
				app.t("settings.general.groupTools"),
				app.t("settings.general.groupSystem"),
				app.t("settings.general.groupNetworkData"),
			} {
				if !tester.HasText(want) {
					t.Fatalf("missing General settings section %q among %q", want, tester.Texts())
				}
			}

			// 2. Tools & Terminal: custom editor command, shell, and external terminal.
			app.ExternalEditor = 3
			app.SetCustomEditorCmd("idea {path}:{line}")
			app.SetTerminalShell("fish")
			tester.Frame()
			if cmd := git.ResolveTerminalShellCommand(app.TerminalShell); len(cmd) == 0 || !strings.Contains(cmd[0], "fish") {
				t.Fatalf("unexpected resolved fish shell command: %v", cmd)
			}
			if err := tester.Click("Ghostty"); err != nil {
				r, ok := tester.Find("Ghostty")
				t.Fatalf("click Ghostty external terminal (find=%v rect=%+v): %v", ok, r, err)
			}
			if app.ExternalTerminal != "ghostty" {
				t.Fatalf("expected ExternalTerminal=ghostty, got %q", app.ExternalTerminal)
			}
			app.openInExternalTerminal("/tmp/demo")
			if extTermID != "ghostty" || extTermDir != "/tmp/demo" {
				t.Fatalf("expected external terminal hook called with ghostty /tmp/demo, got %q %q", extTermID, extTermDir)
			}

			// 3. System & Background: Launch at Login, Startup Behavior, Prevent Sleep, Confirm on Quit.
			if err := tester.Click(app.t("settings.general.launchAtLogin")); err != nil {
				t.Fatalf("toggle launch at login: %v", err)
			}
			if launchCalls != 1 || !launchState || !app.LaunchAtLogin {
				t.Fatalf("expected launch at login enabled, calls=%d state=%v app=%v", launchCalls, launchState, app.LaunchAtLogin)
			}

			if err := tester.Click(app.t("settings.general.startupFresh")); err != nil {
				t.Fatalf("select startup fresh: %v", err)
			}
			if app.StartupBehavior != 1 {
				t.Fatalf("expected StartupBehavior=1, got %d", app.StartupBehavior)
			}

			// Prevent sleep engages when an agent thread is running and releases once ready.
			th := &Thread{ID: "th-run", Title: "Running task", Status: StatusRunning, IsDemo: false}
			app.Threads = append(app.Threads, th)
			if err := tester.Click(app.t("settings.general.preventSleep")); err != nil {
				t.Fatalf("toggle prevent sleep: %v", err)
			}
			if !app.PreventSleep || !app.sleepInhibitor.Active() || sleepStarts.Load() != 1 {
				t.Fatalf("expected sleep inhibitor active while running, active=%v starts=%d", app.sleepInhibitor.Active(), sleepStarts.Load())
			}

			// Confirm on Quit guard + modal flow.
			if err := tester.Click(app.t("settings.general.confirmOnQuit")); err != nil {
				t.Fatalf("toggle confirm on quit: %v", err)
			}
			if !app.ShouldPromptBeforeQuit() {
				t.Fatalf("expected ShouldPromptBeforeQuit=true while running agent exists")
			}
			app.OpenConfirmQuitModal()
			tester.Frame()
			if err := tester.Click(app.t("confirm.quitCancel")); err != nil {
				t.Fatalf("click keep running: %v", err)
			}
			if app.confirmQuitOpen || quitCalls != 0 {
				t.Fatalf("expected cancel to dismiss quit modal without quitting")
			}
			app.OpenConfirmQuitModal()
			tester.Frame()
			if err := tester.Click(app.t("confirm.quitAnyway")); err != nil {
				t.Fatalf("click quit anyway: %v", err)
			}
			if quitCalls != 1 {
				t.Fatalf("expected quitAppFunc invoked once, got %d", quitCalls)
			}

			// Finishing the running thread releases sleep inhibitor on Sync.
			th.Status = StatusReady
			app.Sync()
			if app.sleepInhibitor.Active() || sleepStops.Load() != 1 {
				t.Fatalf("expected sleep inhibitor released once thread became ready")
			}

			// 4. Network Proxy validation & save.
			if err := app.SetProxyConfig(config.ProxyModeCustom, "ftp://bad", ""); err == nil {
				t.Fatalf("expected invalid proxy URL rejected")
			}
			if err := app.SetProxyConfig(config.ProxyModeCustom, "http://127.0.0.1:7890", "localhost,127.0.0.1"); err != nil {
				t.Fatalf("set valid custom proxy: %v", err)
			}
			tester.Frame()
			if app.ProxyMode != config.ProxyModeCustom || app.ProxyURL != "http://127.0.0.1:7890" {
				t.Fatalf("unexpected proxy state: mode=%d url=%q", app.ProxyMode, app.ProxyURL)
			}

			// 5. Data directory copy/open, Export/Import round-trip, Clear cache, and CLI install/uninstall.
			if err := tester.Click(app.t("settings.general.copyPath")); err != nil {
				t.Fatalf("click copy data dir: %v", err)
			}
			if got := tester.Clipboard(); got != dataDir {
				t.Fatalf("expected clipboard %q, got %q", dataDir, got)
			}
			if err := tester.Click(app.t("settings.general.openDir")); err != nil {
				t.Fatalf("click open data dir: %v", err)
			}
			if revealedPath != dataDir {
				t.Fatalf("expected revealed data dir %q, got %q", dataDir, revealedPath)
			}

			if err := tester.Click(app.t("settings.general.exportConfig")); err != nil {
				t.Fatalf("click export config: %v", err)
			}
			if _, err := os.Stat(exportPath); err != nil {
				t.Fatalf("expected exported config file at %s: %v", exportPath, err)
			}
			app.ExternalTerminal = "warp"
			if err := tester.Click(app.t("settings.general.importConfig")); err != nil {
				t.Fatalf("click import config: %v", err)
			}
			if app.ExternalTerminal != "ghostty" {
				t.Fatalf("expected import to restore ExternalTerminal=ghostty, got %q", app.ExternalTerminal)
			}

			if err := tester.Click(app.t("settings.general.clearCache")); err != nil {
				t.Fatalf("click clear cache: %v", err)
			}
			if _, err := os.Stat(cacheFile); !os.IsNotExist(err) {
				t.Fatalf("expected cache file removed, stat err=%v", err)
			}
			if app.cacheSizeBytes != 0 {
				t.Fatalf("expected cacheSizeBytes=0 after clear, got %d", app.cacheSizeBytes)
			}

			if err := tester.Click(app.t("settings.general.cliInstall")); err != nil {
				t.Fatalf("click install CLI: %v", err)
			}
			if cliInstallHit != 1 || !app.cliStatus.Installed {
				t.Fatalf("expected CLI installed, hits=%d status=%+v", cliInstallHit, app.cliStatus)
			}
			if err := tester.Click(app.t("settings.general.cliUninstall")); err != nil {
				t.Fatalf("click uninstall CLI: %v", err)
			}
			if cliRemoveHit != 1 || app.cliStatus.Installed {
				t.Fatalf("expected CLI uninstalled, hits=%d status=%+v", cliRemoveHit, app.cliStatus)
			}

			// 6. StartupBehavior == 1 skips restoring previous ChatLayout on next launch.
			loaded, err := storage.Load(prefsPath)
			if err != nil {
				t.Fatalf("load persisted prefs: %v", err)
			}
			loaded.ChatLayout = &config.SavedPane{
				Tabs: []config.SavedTab{
					{ThreadID: "th-run"},
				},
			}
			restarted := NewApp()
			restarted.DisableLiveTerminal()
			restarted.ApplyPreferences(prefsPath, loaded)
			defer restarted.Close()
			if restarted.StartupBehavior != 1 {
				t.Fatalf("expected persisted StartupBehavior=1, got %d", restarted.StartupBehavior)
			}
			if cur := restarted.activeTab(); cur != nil && cur.ThreadID == "th-run" {
				t.Fatalf("expected StartupBehavior=1 to open fresh chat instead of restoring old thread tab")
			}
		})
	}
}
