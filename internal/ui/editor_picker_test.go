package mycodeui

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"mycode/internal/git"
	"mycode/internal/storage"

	"github.com/egoist/mygo/ui"
)

func writeTinyEditorIconPNG(t *testing.T, dir, name string) string {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 32, 32))
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 0, G: 122, B: 255, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("WriteFile(%s): %v", p, err)
	}
	return p
}

func TestEditorDropdownDefaultsToSettingsAndOpensChosenEditor(t *testing.T) {
	iconDir := t.TempDir()
	vsIcon := writeTinyEditorIconPNG(t, iconDir, "vscode.png")
	glIcon := writeTinyEditorIconPNG(t, iconDir, "goland.png")

	app := NewApp()
	app.ExternalEditor = 0 // System Settings: VS Code
	app.discoverEditorsFunc = func() []git.InstalledEditor {
		return []git.InstalledEditor{
			{ID: "vscode", Name: "Visual Studio Code", AppPath: "/Applications/Visual Studio Code.app", IconPath: vsIcon, PresetIdx: 0},
			{ID: "goland", Name: "GoLand", AppPath: "/Applications/GoLand.app", IconPath: glIcon, PresetIdx: -1},
			{ID: "antigravity", Name: "Antigravity", AppPath: "/Applications/Antigravity.app", PresetIdx: -1},
		}
	}
	var openedEd git.InstalledEditor
	var openedPath string
	app.openInstalledEditorFunc = func(ed git.InstalledEditor, path string) error {
		openedEd = ed
		openedPath = path
		return nil
	}

	app.ensureInstalledEditorsLoaded()

	// 1. Default selection matches System Settings (VS Code) and decodes its real icon bitmap.
	sel := app.activeSelectedEditor()
	if sel.ID != "vscode" || sel.Name != "Visual Studio Code" {
		t.Fatalf("expected default selected editor vscode, got %+v", sel)
	}
	if app.editorIconBitmap(vsIcon) == nil || app.editorIconBitmap(glIcon) == nil {
		t.Fatalf("expected preloaded real icon bitmaps for discovered editors")
	}

	// 2. Selecting GoLand opens the workspace in GoLand and updates the dropdown selection.
	th := &Thread{ID: "th-1", WorktreePath: "/tmp/demo-repo"}
	items := app.editorDropdownItems()
	if len(items) != 3 {
		t.Fatalf("expected 3 discovered editors, got %d", len(items))
	}
	app.setSelectedEditorID(items[1].ID)
	app.openThreadInInstalledEditor(th, items[1])
	if openedEd.ID != "goland" || openedPath != "/tmp/demo-repo" {
		t.Fatalf("expected GoLand open on /tmp/demo-repo, got (%+v, %q)", openedEd, openedPath)
	}
	if got := app.activeSelectedEditor(); got.ID != "goland" {
		t.Fatalf("expected selected editor to switch to goland, got %+v", got)
	}

	// 3. Changing System Settings resets the default selection to match Settings.
	app.ExternalEditor = 3
	app.SetCustomEditorCmd("idea {path}")
	if got := app.activeSelectedEditor(); got.ID != "custom" || got.Name != "idea" {
		t.Fatalf("expected Settings custom editor default, got %+v", got)
	}
}

func TestSettingsExternalEditorDropdownSyncsWithHeaderAndPersistence(t *testing.T) {
	iconDir := t.TempDir()
	vsIcon := writeTinyEditorIconPNG(t, iconDir, "vscode.png")
	glIcon := writeTinyEditorIconPNG(t, iconDir, "goland.png")

	app := NewApp()
	app.LocaleOverride = "zh-Hans"
	app.PrefsPath = filepath.Join(t.TempDir(), "prefs.json")
	app.discoverEditorsFunc = func() []git.InstalledEditor {
		return []git.InstalledEditor{
			{ID: "vscode", Name: "Visual Studio Code", AppPath: "/Applications/Visual Studio Code.app", IconPath: vsIcon, PresetIdx: 0},
			{ID: "goland", Name: "GoLand", AppPath: "/Applications/GoLand.app", IconPath: glIcon, PresetIdx: -1},
		}
	}
	app.ShowSettings = true
	app.SettingsSection = settingsSecGeneral
	app.Sync()

	tester := ui.NewTester(app.View, 1280, 1200)
	tester.Frame()

	// 1. Default trigger in Settings shows Visual Studio Code.
	if err := tester.Click("Visual Studio Code"); err != nil {
		t.Fatalf("open Settings external editor dropdown: %v", err)
	}
	tester.Frame()

	// 2. Selecting GoLand persists ExternalEditorID="goland" and updates header default.
	if err := tester.Click("GoLand"); err != nil {
		t.Fatalf("select GoLand in Settings dropdown: %v", err)
	}
	tester.Frame()
	if app.ExternalEditorID != "goland" {
		t.Fatalf("expected ExternalEditorID=goland, got %q", app.ExternalEditorID)
	}
	if sel := app.activeSelectedEditor(); sel.ID != "goland" || sel.Name != "GoLand" {
		t.Fatalf("expected chat header default editor to sync to GoLand, got %+v", sel)
	}

	// 3. Preferences persistence round-trips ExternalEditorID cleanly.
	loaded, err := storage.Load(app.PrefsPath)
	if err != nil {
		t.Fatalf("storage.Load: %v", err)
	}
	if loaded.ExternalEditorID != "goland" {
		t.Fatalf("expected persisted ExternalEditorID=goland, got %q", loaded.ExternalEditorID)
	}

	// 4. Selecting Custom in Settings dropdown reveals custom command input row.
	if err := tester.Click("GoLand"); err != nil {
		t.Fatalf("reopen Settings external editor dropdown: %v", err)
	}
	tester.Frame()
	if err := tester.Click(app.t("settings.general.editorCustom")); err != nil {
		t.Fatalf("select Custom in Settings dropdown: %v", err)
	}
	tester.Frame()
	if app.ExternalEditorID != "custom" || app.ExternalEditor != 3 {
		t.Fatalf("expected custom editor mode (id=%q idx=%d)", app.ExternalEditorID, app.ExternalEditor)
	}
	if !tester.HasText(app.t("settings.general.customEditorCmd")) {
		t.Fatalf("expected custom editor command row to become visible")
	}
}

func TestChatHeaderSplitEditorButtonLeftOpensRightDropdownWithFinder(t *testing.T) {
	iconDir := t.TempDir()
	vsIcon := writeTinyEditorIconPNG(t, iconDir, "vscode.png")
	glIcon := writeTinyEditorIconPNG(t, iconDir, "goland.png")

	app := NewApp()
	app.LocaleOverride = "zh-Hans"
	app.ExternalEditor = 0
	app.discoverEditorsFunc = func() []git.InstalledEditor {
		return []git.InstalledEditor{
			{ID: "vscode", Name: "Visual Studio Code", AppPath: "/Applications/Visual Studio Code.app", IconPath: vsIcon, PresetIdx: 0},
			{ID: "goland", Name: "GoLand", AppPath: "/Applications/GoLand.app", IconPath: glIcon, PresetIdx: -1},
		}
	}
	var opened []git.InstalledEditor
	app.openInstalledEditorFunc = func(ed git.InstalledEditor, path string) error {
		opened = append(opened, ed)
		return nil
	}

	wsDir := t.TempDir()
	repo := Repo{ID: "repo-1", Name: "demo", Path: wsDir}
	th := &Thread{ID: "th-split-1", RepoID: repo.ID, Title: "Split Test", WorktreePath: wsDir, Status: StatusReady}
	app.Repos = []Repo{repo}
	app.Threads = []*Thread{th}
	app.ActiveThreadID = th.ID
	app.Panes[0].Tabs = []*ChatTab{{ID: "tab-split-1", ThreadID: th.ID}}
	app.Panes[0].ActiveTab = 0
	app.Sync()

	tester := ui.NewTester(app.View, 1280, 900)
	tester.Frame()

	// 1. Clicking left icon launches the default editor immediately WITHOUT opening the dropdown.
	launchLabel := app.tf("header.editorOpenWith", map[string]any{"name": "Visual Studio Code"})
	if err := tester.Click(launchLabel); err != nil {
		t.Fatalf("click left split icon (%q): %v", launchLabel, err)
	}
	tester.Frame()
	if len(opened) != 1 || opened[0].ID != "vscode" {
		t.Fatalf("expected immediate 1-click launch in vscode, got %+v", opened)
	}
	if app.Panes[0].Tabs[0].ensureEditorPickerOpenSig().Peek() {
		t.Fatalf("expected dropdown to remain closed on left icon click")
	}

	// 2. Clicking right chevron opens the dropdown containing both installed editors and Finder.
	if err := tester.Click(app.t("header.editorSwitchMenu")); err != nil {
		t.Fatalf("click right chevron: %v", err)
	}
	tester.Frame()
	if !app.Panes[0].Tabs[0].ensureEditorPickerOpenSig().Peek() {
		t.Fatalf("expected dropdown to open on right chevron click")
	}
	finderLabel := app.editorDisplayName(git.SystemFileManagerEditor())
	if !tester.HasText("GoLand") || !tester.HasText(finderLabel) {
		t.Fatalf("expected dropdown to list GoLand and %q among %q", finderLabel, tester.Texts())
	}

	// 3. Picking Finder opens folder in Finder, updates active selection, and next left click launches Finder directly.
	if err := tester.Click(finderLabel); err != nil {
		t.Fatalf("click Finder option (%q): %v", finderLabel, err)
	}
	tester.Frame()
	if len(opened) != 2 || opened[1].ID != "finder" {
		t.Fatalf("expected Finder open on dropdown selection, got %+v", opened)
	}
	if app.Panes[0].Tabs[0].ensureEditorPickerOpenSig().Peek() {
		t.Fatalf("expected dropdown to close after picking Finder")
	}
	finderLaunchLabel := app.tf("header.editorOpenWith", map[string]any{"name": finderLabel})
	if err := tester.Click(finderLaunchLabel); err != nil {
		t.Fatalf("second left click with Finder selected (%q): %v", finderLaunchLabel, err)
	}
	tester.Frame()
	if len(opened) != 3 || opened[2].ID != "finder" {
		t.Fatalf("expected direct 1-click Finder relaunch, got %+v", opened)
	}
}
