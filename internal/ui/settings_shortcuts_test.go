package mycodeui

import (
	"path/filepath"
	"slices"
	"testing"

	"mycode/internal/config"
	"mycode/internal/storage"

	"github.com/egoist/mygo/ui"
)

func TestShortcutChordCodecAndKeycaps(t *testing.T) {
	for _, tc := range []struct {
		chord   string
		macCaps []string
		pcCaps  []string
		accel   string
	}{
		{"Cmd+K", []string{"⌘", "K"}, []string{"Ctrl", "K"}, "CmdOrCtrl+K"},
		{"Shift+Cmd+B", []string{"⇧", "⌘", "B"}, []string{"Shift", "Ctrl", "B"}, "Shift+CmdOrCtrl+B"},
		{"Alt+Cmd+T", []string{"⌥", "⌘", "T"}, []string{"Alt", "Ctrl", "T"}, "Alt+CmdOrCtrl+T"},
		{"Ctrl+Backquote", []string{"⌃", "`"}, []string{"Ctrl", "`"}, "Ctrl+`"},
		{"Cmd+Comma", []string{"⌘", ","}, []string{"Ctrl", ","}, "CmdOrCtrl+,"},
		{"Cmd+Equal", []string{"⌘", "+"}, []string{"Ctrl", "+"}, "CmdOrCtrl+="},
		{"Cmd+Backslash", []string{"⌘", `\`}, []string{"Ctrl", `\`}, `CmdOrCtrl+\`},
	} {
		mods, key, ok := parseShortcutChord(tc.chord)
		if !ok {
			t.Fatalf("parseShortcutChord(%q) failed", tc.chord)
		}
		if got := shortcutKeycaps(tc.chord, true); !slices.Equal(got, tc.macCaps) {
			t.Fatalf("mac keycaps(%q) = %v, want %v", tc.chord, got, tc.macCaps)
		}
		if got := shortcutKeycaps(tc.chord, false); !slices.Equal(got, tc.pcCaps) {
			t.Fatalf("pc keycaps(%q) = %v, want %v", tc.chord, got, tc.pcCaps)
		}
		if got := shortcutAccelerator(tc.chord); got != tc.accel {
			t.Fatalf("shortcutAccelerator(%q) = %q, want %q", tc.chord, got, tc.accel)
		}
		if formatted := formatShortcutChord(mods, key); formatted == "" {
			t.Fatalf("formatShortcutChord(%v, %v) returned empty", mods, key)
		}
	}

	if _, ok := validateRecordedShortcut(0, ui.KeyA); ok {
		t.Fatalf("expected bare letter A rejected")
	}
	if _, ok := validateRecordedShortcut(ui.Shift, ui.KeyA); ok {
		t.Fatalf("expected Shift+A without primary modifier rejected")
	}
	if chord, ok := validateRecordedShortcut(0, ui.KeyF6); !ok || chord != "F6" {
		t.Fatalf("expected F6 accepted, got chord=%q ok=%v", chord, ok)
	}
	if chord, ok := validateRecordedShortcut(ui.Cmd|ui.Shift, ui.KeyS); !ok || chord != "Shift+Cmd+S" {
		t.Fatalf("expected Shift+Cmd+S accepted, got chord=%q ok=%v", chord, ok)
	}
}

func TestShortcutsSettingsPageAndLiveRebinding(t *testing.T) {
	for _, tc := range []struct {
		name      string
		locale    string
		themeMode int
	}{
		{"dark-zh", "zh-Hans", 2},
		{"light-en", "en", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prefsPath := filepath.Join(t.TempDir(), "mycode", "preferences.json")
			app := NewApp()
			app.DisableLiveTerminal()
			app.ApplyPreferences(prefsPath, config.Preferences{
				Onboarded: true,
				Locale:    tc.locale,
				ThemeMode: tc.themeMode,
			})
			defer app.Close()

			shortcutNotifyCount := 0
			app.OnShortcutsChanged = func() { shortcutNotifyCount++ }
			app.ShowSettings = true
			app.SettingsSection = settingsSecGeneral

			tester := ui.NewTester(app.View, 1280, 1400)

			// 1. Navigate to Shortcuts from Preferences group in Settings sidebar.
			if err := tester.Click(app.t("settings.nav.shortcuts")); err != nil {
				t.Fatalf("click Shortcuts nav item: %v", err)
			}
			if app.SettingsSection != settingsSecShortcuts {
				t.Fatalf("expected SettingsSection=%d, got %d", settingsSecShortcuts, app.SettingsSection)
			}
			for _, want := range []string{
				app.t("settings.shortcuts.catGlobal"),
				app.t("settings.shortcuts.catTabs"),
				app.t("settings.shortcuts.catPanels"),
				app.t("settings.shortcuts.catChat"),
				app.t("settings.shortcuts.catView"),
			} {
				if !tester.HasText(want) {
					t.Fatalf("missing shortcut category %q among %q", want, tester.Texts())
				}
			}

			// 2. Category tab filter scopes visible sections cleanly.
			if err := tester.Click(app.t("settings.shortcuts.tabPanels")); err != nil {
				t.Fatalf("click Panels category tab: %v", err)
			}
			if !tester.HasText(app.t("settings.shortcuts.catPanels")) {
				t.Fatalf("expected Panels category visible")
			}
			if tester.HasText(app.t("settings.shortcuts.catTabs")) {
				t.Fatalf("expected Tabs category hidden when filtered to Panels")
			}

			// 3. Record a new shortcut for Toggle Sidebar (rejects bare key, accepts Cmd+Shift+S).
			editSidebarLabel := app.tf("settings.shortcuts.editAria", map[string]any{
				"action": app.t("settings.shortcuts.toggleSidebar"),
			})
			if err := tester.Click(editSidebarLabel); err != nil {
				t.Fatalf("click toggle sidebar keycap: %v", err)
			}
			if app.shortcutRecordingID != shortcutToggleSidebar {
				t.Fatalf("expected recording %q, got %q", shortcutToggleSidebar, app.shortcutRecordingID)
			}
			if !tester.HasText(app.t("settings.shortcuts.recordingInput")) {
				t.Fatalf("expected recording prompt visible")
			}

			// Bare letter 's' is rejected with guidance while staying in recording mode.
			tester.Key(0, ui.KeyS)
			if app.shortcutRecordingID != shortcutToggleSidebar || app.shortcutRecordError == "" {
				t.Fatalf("expected bare key rejected with error, recording=%q err=%q", app.shortcutRecordingID, app.shortcutRecordError)
			}

			// Press Cmd+Shift+S -> binds live, persists, and fires OnShortcutsChanged.
			tester.Key(ui.Cmd|ui.Shift, ui.KeyS)
			if app.shortcutRecordingID != "" {
				t.Fatalf("expected recording ended after valid chord")
			}
			if got := app.effectiveShortcut(shortcutToggleSidebar); got != "Shift+Cmd+S" {
				t.Fatalf("expected toggle_sidebar rebound to Shift+Cmd+S, got %q", got)
			}
			if shortcutNotifyCount != 1 {
				t.Fatalf("expected OnShortcutsChanged called once, got %d", shortcutNotifyCount)
			}

			// Verify persisted to preferences.json and reloadable into a fresh App.
			loaded, err := storage.Load(prefsPath)
			if err != nil {
				t.Fatalf("load prefs: %v", err)
			}
			if loaded.Shortcuts[shortcutToggleSidebar] != "Shift+Cmd+S" {
				t.Fatalf("expected persisted shortcut override, got %+v", loaded.Shortcuts)
			}

			// 4. Close settings and verify the NEW shortcut works LIVE while old Cmd+B does not.
			app.closeSettings()
			tester.Frame()
			beforeHidden := app.SidebarHidden
			tester.Key(ui.Cmd, ui.KeyB) // old binding should no longer toggle sidebar
			if app.SidebarHidden != beforeHidden {
				t.Fatalf("expected old Cmd+B binding inactive after rebinding")
			}
			tester.Key(ui.Cmd|ui.Shift, ui.KeyS) // new binding toggles sidebar immediately!
			if app.SidebarHidden == beforeHidden {
				t.Fatalf("expected rebound Cmd+Shift+S to toggle sidebar live")
			}

			// 5. Reopen Shortcuts and trigger conflict detection + Replace & unbind.
			app.OpenSettingsSection(settingsSecShortcuts)
			tester.Frame()
			editDiffLabel := app.tf("settings.shortcuts.editAria", map[string]any{
				"action": app.t("settings.shortcuts.toggleDiff"),
			})
			if err := tester.Click(editDiffLabel); err != nil {
				t.Fatalf("click toggle diff keycap: %v", err)
			}
			tester.Key(ui.Cmd|ui.Shift, ui.KeyS)
			if app.shortcutConflict == nil || app.shortcutConflict.ConflictID != shortcutToggleSidebar {
				t.Fatalf("expected conflict with toggle_sidebar, got %+v", app.shortcutConflict)
			}
			if err := tester.Click(app.t("settings.shortcuts.conflictReplace")); err != nil {
				t.Fatalf("click conflict replace: %v", err)
			}
			if app.effectiveShortcut(shortcutToggleDiff) != "Shift+Cmd+S" {
				t.Fatalf("expected toggle_diff rebound to Shift+Cmd+S, got %q", app.effectiveShortcut(shortcutToggleDiff))
			}
			if app.effectiveShortcut(shortcutToggleSidebar) != "" {
				t.Fatalf("expected toggle_sidebar unbound after conflict replace, got %q", app.effectiveShortcut(shortcutToggleSidebar))
			}

			// 6. Reset single shortcut, then Reset all restores defaults cleanly.
			resetDiffLabel := app.tf("settings.shortcuts.resetOne", map[string]any{
				"action": app.t("settings.shortcuts.toggleDiff"),
			})
			if err := tester.Click(resetDiffLabel); err != nil {
				t.Fatalf("click single reset for diff: %v", err)
			}
			if app.effectiveShortcut(shortcutToggleDiff) != "Cmd+D" {
				t.Fatalf("expected toggle_diff restored to Cmd+D, got %q", app.effectiveShortcut(shortcutToggleDiff))
			}

			if err := tester.Click(app.t("settings.shortcuts.resetAll")); err != nil {
				t.Fatalf("click reset all shortcuts: %v", err)
			}
			if app.customizedShortcutCount() != 0 || app.effectiveShortcut(shortcutToggleSidebar) != "Cmd+B" {
				t.Fatalf("expected all shortcuts reset to defaults, customCount=%d sidebar=%q", app.customizedShortcutCount(), app.effectiveShortcut(shortcutToggleSidebar))
			}
		})
	}
}
