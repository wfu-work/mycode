package mycodeui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"mycode/internal/components"
	"mycode/internal/config"
	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/pluginhost"
	"mycode/internal/storage"

	"github.com/egoist/mygo/ui"
)

func TestRightPanelTopBarToggleAndFourItemLauncher(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")

	// Top-right quick language & theme buttons must be removed.
	if _, found := tester.Find(app.t("tab.toggleLangLabel")); found {
		t.Fatal("expected top-right language switcher button to be removed")
	}
	if _, found := tester.Find(app.t("tab.toggleThemeLabel")); found {
		t.Fatal("expected top-right theme toggle button to be removed")
	}

	// Top-right Right Sidebar toggle button should be visible when collapsed.
	if err := tester.Click(app.t("rightPanel.toggle")); err != nil {
		t.Fatalf("click right sidebar toggle: %v", err)
	}
	tester.Advance(260 * time.Millisecond)

	if !app.isRightPanelVisible() || !app.isRightPanelLauncherVisible() {
		t.Fatalf("expected right panel visible on empty-state launcher, visible=%v launcher=%v",
			app.isRightPanelVisible(), app.isRightPanelLauncherVisible())
	}

	// Verify the exact 4 launcher items + header.
	for _, want := range []string{"打开面板", "浏览器", "终端", "文件", "设备"} {
		if !tester.HasText(want) {
			t.Fatalf("expected launcher text %q in %q", want, tester.Texts())
		}
	}

	// Expand to full width and restore back to split view.
	if err := tester.Click(app.t("rightPanel.expand")); err != nil {
		t.Fatalf("click expand panel: %v", err)
	}
	if !app.isRightPanelExpanded() {
		t.Fatal("expected RightPanel.Expanded true after clicking expand")
	}
	if err := tester.Click(app.t("rightPanel.restore")); err != nil {
		t.Fatalf("click restore split view: %v", err)
	}
	if app.isRightPanelExpanded() {
		t.Fatal("expected RightPanel.Expanded false after clicking restore")
	}

	// Hide right panel via top-right [◧] button.
	if err := tester.Click(app.t("rightPanel.hide")); err != nil {
		t.Fatalf("click hide right sidebar: %v", err)
	}
	if app.isRightPanelVisible() {
		t.Fatal("expected RightPanel.Visible false after clicking hide")
	}
}

func TestRightPanelBrowserURLNormalizationAndNavigation(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"localhost:3000", "http://localhost:3000"},
		{"0.0.0.0:5173/app", "http://127.0.0.1:5173/app"},
		{"http://[::]:8080/health", "http://127.0.0.1:8080/health"},
		{":8421", "http://127.0.0.1:8421"},
		{"example.com/docs", "https://example.com/docs"},
		{"https://mycode.dev", "https://mycode.dev"},
		{"   ", ""},
	}
	for _, tc := range cases {
		if got := normalizeBrowserURL(tc.in); got != tc.want {
			t.Errorf("normalizeBrowserURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	app, tester := newHeadlessApp(false, "en")
	app.OpenURLInBrowserPanel("0.0.0.0:5173/demo")
	tester.Frame()

	tab := app.activeRightPanelTab()
	if tab == nil || tab.Kind != RightPanelBrowser {
		t.Fatalf("expected active browser tab, got %+v", tab)
	}
	if tab.Browser.URL != "http://127.0.0.1:5173/demo" {
		t.Fatalf("expected normalized URL, got %q", tab.Browser.URL)
	}
	if !tester.HasText("http://127.0.0.1:5173/demo") {
		t.Fatalf("expected headless browser view to render URL, texts=%q", tester.Texts())
	}
}

func TestRightPanelMultiTerminalAndCtrlBackquote(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")

	// Ctrl+` opens the Right Sidebar Terminal instead of a bottom tray.
	tester.Key(ui.Ctrl, ui.KeyBackquote)
	tester.Frame()

	if !app.isRightPanelVisible() {
		t.Fatal("expected Ctrl+` to open right sidebar")
	}
	tab1 := app.activeRightPanelTab()
	if tab1 == nil || tab1.Kind != RightPanelTerminal {
		t.Fatalf("expected active right panel tab to be Terminal, got %+v", tab1)
	}
	if !app.activeTab().ShowTray {
		t.Fatal("expected active chat tab ShowTray synced true while Right Sidebar Terminal is active")
	}

	// Open a second terminal instance -> titled "Terminal 2".
	if err := tester.Click(app.t("rightPanel.newTerminal")); err != nil {
		t.Fatalf("click new terminal: %v", err)
	}
	tester.Frame()
	if len(app.RightPanel.Tabs) != 2 {
		t.Fatalf("expected 2 terminal tabs, got %d", len(app.RightPanel.Tabs))
	}
	if got := app.rightPanelTabTitle(app.RightPanel.Tabs[1]); got != "Terminal 2" {
		t.Fatalf("expected second terminal tab title %q, got %q", "Terminal 2", got)
	}

	// Close tabs: closing the last remaining tab must collapse the entire right sidebar
	// rather than leaving an empty launcher open; reopening restores the sidebar & tab.
	app.CloseRightPanelTab(app.RightPanel.Tabs[1].ID)
	app.CloseRightPanelTab(app.RightPanel.Tabs[0].ID)
	tester.Frame()
	if app.isRightPanelVisible() || app.isRightPanelExpanded() || app.isRightPanelLauncherVisible() {
		t.Fatalf("expected right sidebar fully closed after closing last tab, visible=%v expanded=%v launcher=%v",
			app.isRightPanelVisible(), app.isRightPanelExpanded(), app.isRightPanelLauncherVisible())
	}
	app.ReopenClosedRightPanelTab()
	tester.Frame()
	if !app.isRightPanelVisible() || len(app.RightPanel.Tabs) != 1 || app.RightPanel.Tabs[0].Kind != RightPanelTerminal {
		t.Fatalf("expected reopened terminal tab with visible sidebar, visible=%v tabs=%+v", app.isRightPanelVisible(), app.RightPanel.Tabs)
	}

	// Pressing Ctrl+` while Terminal is active collapses the right sidebar.
	tester.Key(ui.Ctrl, ui.KeyBackquote)
	tester.Frame()
	if app.isRightPanelVisible() || app.activeTab().ShowTray {
		t.Fatalf("expected Ctrl+` to collapse right sidebar terminal, visible=%v showTray=%v",
			app.isRightPanelVisible(), app.activeTab().ShowTray)
	}
}

func TestRightPanelFilesPluginHostIntegrationAndDeviceDetector(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Hello MyCode\n\nPreview body."), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pkg", "hello.go"), []byte("package pkg\n\nfunc Hello() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	app, tester := newHeadlessApp(false, "en")
	th := app.activeThread()
	th.WorktreePath = dir
	app.detectDevicesFunc = func() []detectedDevice {
		return []detectedDevice{
			{ID: "emulator-5554", Name: "Pixel 6", Platform: "android", State: "device"},
			{ID: "SIM-UDID-1", Name: "iPhone 16 Pro", Platform: "ios", State: "booted"},
		}
	}

	// 1. Without the plugin installed, opening Files (F) shows the clean install prompt.
	app.OpenRightPanel(RightPanelFiles)
	tester.Frame()
	if !tester.HasText(app.t("rightPanel.filesPluginMissingTitle")) {
		t.Fatalf("expected missing plugin prompt when mycode-file-explorer is not installed, texts=%q", tester.Texts())
	}

	// 2. Attach a real PluginHost with sandboxed ListWorkspaceDir & mycode-file-explorer registered.
	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir:           t.TempDir(),
		Role:              plugin.RoleDesktop,
		WorkspaceProvider: app.WorkspaceSnapshot,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()

	cb := mgr.HostCallbacks()
	if err := mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:                 fileExplorerPluginID,
		Enabled:            true,
		GrantedPermissions: []plugin.Permission{plugin.PermUISlot, plugin.PermWorkspaceRead},
		Manifest: plugin.Manifest{
			ID:          fileExplorerPluginID,
			Name:        sdui.LocalizedText{"en": "File Explorer"},
			Version:     "1.0.0",
			Runtime:     plugin.RuntimeInProcess,
			Permissions: []plugin.Permission{plugin.PermUISlot, plugin.PermWorkspaceRead},
			InspectorPanels: []sdui.InspectorPanelDeclaration{
				{ID: fileExplorerPanelID, Title: sdui.LocalizedText{"en": "Files"}, Priority: 10},
			},
		},
	}, &pluginhost.InProcessHandler{
		RenderView: func(callCtx context.Context, _ pluginhost.ViewRequest) (*sdui.UIResponse, error) {
			snap, snapErr := cb.WorkspaceInfo(callCtx, fileExplorerPluginID)
			if snapErr != nil {
				return nil, snapErr
			}
			entries, listErr := cb.ListWorkspaceDir(callCtx, fileExplorerPluginID, snap.ActiveWorktreePath, "")
			if listErr != nil {
				return nil, listErr
			}
			var children []sdui.UINode
			for i, e := range entries {
				node := sdui.UINode{
					ID:   "item-" + string(rune('a'+i)),
					Kind: sdui.NodeListItem,
					Props: map[string]any{
						"title": e.Name,
						"dense": true,
					},
				}
				if !e.IsDir {
					node.ActionID = "open_file:" + e.RelPath
					node.Props["secondary_action_id"] = "quote_file:" + e.RelPath
					node.Props["secondary_label"] = "@"
				}
				children = append(children, node)
			}
			root := sdui.UINode{ID: "fe-test-root", Kind: sdui.NodeColumn, Children: children}
			return &sdui.UIResponse{Root: &root}, nil
		},
		HandleEvent: func(_ context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			switch {
			case strings.HasPrefix(ev.ActionID, "open_file:"):
				rel := strings.TrimPrefix(ev.ActionID, "open_file:")
				return &sdui.UIResponse{
					OpenFilePreview: &sdui.FilePreviewTarget{Path: filepath.Join(dir, rel)},
				}, nil
			case strings.HasPrefix(ev.ActionID, "quote_file:"):
				return &sdui.UIResponse{QuoteFile: strings.TrimPrefix(ev.ActionID, "quote_file:")}, nil
			}
			return &sdui.UIResponse{}, nil
		},
	}); err != nil {
		t.Fatalf("RegisterInProcessPlugin: %v", err)
	}

	app.AttachPluginManager(mgr)
	app.CloseRightPanelTab(app.activeRightPanelTab().ID)
	app.OpenRightPanel(RightPanelFiles)
	tester.Frame()

	active := app.activeRightPanelTab()
	if !app.isFileExplorerPluginTab(active) {
		t.Fatalf("expected Files (F) to launch mycode-file-explorer plugin tab, got %+v", active)
	}
	if !tester.HasText("README.md") || !tester.HasText("pkg") {
		t.Fatalf("expected sandboxed plugin file entries README.md and pkg, got %q", tester.Texts())
	}

	// Click '@' quote action on README.md -> adds quote ref to composer.
	if err := tester.Click("@"); err != nil {
		t.Fatalf("click @ quote button in plugin file tree: %v", err)
	}
	if !slices.Contains(app.activeTab().QuotedRefs, "README.md") {
		t.Fatalf("expected README.md quoted in active tab, got %v", app.activeTab().QuotedRefs)
	}

	// Click README.md -> plugin emits OpenFilePreview -> opens dedicated RightPanelPreview tab.
	if err := tester.Click("README.md"); err != nil {
		t.Fatalf("click README.md in plugin file tree: %v", err)
	}
	tester.Frame()
	active = app.activeRightPanelTab()
	if active == nil || active.Kind != RightPanelPreview || active.RelPath != "README.md" {
		t.Fatalf("expected active preview tab for README.md, got %+v", active)
	}
	if !tester.HasText("Hello MyCode") {
		t.Fatalf("expected rendered markdown preview content, got %q", tester.Texts())
	}

	// 3. Open Device panel via launcher shortcut (⌥⌘T -> M).
	tester.Key(ui.Alt|ui.Cmd, ui.KeyT)
	tester.Frame()
	if !app.isRightPanelLauncherVisible() {
		t.Fatal("expected Alt+Cmd+T to open right-panel launcher")
	}
	tester.Key(0, ui.KeyM)
	tester.Frame()
	if active := app.activeRightPanelTab(); active == nil || active.Kind != RightPanelDevice {
		t.Fatalf("expected pressing M in launcher to open Device panel, got %+v", active)
	}
	if !tester.HasText("Pixel 6") || !tester.HasText("iPhone 16 Pro") {
		t.Fatalf("expected detected Android & iOS devices rendered, got %q", tester.Texts())
	}
}

func TestRightPanelDeviceMirrorPluginIntegrationAndVisibility(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")

	ctx := context.Background()
	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: t.TempDir(),
		Role:    plugin.RoleDesktop,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()

	var visEvents []bool
	if err := mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:                 deviceMirrorPluginID,
		Enabled:            true,
		GrantedPermissions: []plugin.Permission{plugin.PermUISlot, plugin.PermDeviceBridge},
		Manifest: plugin.Manifest{
			ID:          deviceMirrorPluginID,
			Name:        sdui.LocalizedText{"en": "Device Mirror", "zh-Hans": "手机镜像"},
			Version:     "1.0.0",
			Runtime:     plugin.RuntimeInProcess,
			Permissions: []plugin.Permission{plugin.PermUISlot, plugin.PermDeviceBridge},
			InspectorPanels: []sdui.InspectorPanelDeclaration{
				{ID: deviceMirrorPanelID, Title: sdui.LocalizedText{"en": "Device", "zh-Hans": "设备"}, Priority: 12},
			},
		},
	}, &pluginhost.InProcessHandler{
		RenderView: func(_ context.Context, _ pluginhost.ViewRequest) (*sdui.UIResponse, error) {
			root := sdui.UINode{
				ID:   "dm-root",
				Kind: sdui.NodeColumn,
				Children: []sdui.UINode{
					{ID: "mirror-status-pill", Kind: sdui.NodeStatusPill, Tone: sdui.ToneSuccess, Props: map[string]any{"label": "实时 · 2.5 fps"}},
					{ID: "mirror-screen", Kind: sdui.NodeImage, Props: map[string]any{"alt": "Waiting frame", "caption": "Pixel 6 Live"}},
				},
			}
			return &sdui.UIResponse{Root: &root}, nil
		},
		HandleEvent: func(_ context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			if ev.ActionID == "__host.visibility" {
				if vis, ok := ev.FormValues["visible"].(bool); ok {
					visEvents = append(visEvents, vis)
				}
			}
			return &sdui.UIResponse{}, nil
		},
	}); err != nil {
		t.Fatalf("RegisterInProcessPlugin: %v", err)
	}

	app.AttachPluginManager(mgr)

	// Opening Device (M) routes directly to the official mycode-device-mirror plugin tab.
	app.OpenRightPanel(RightPanelDevice)
	tester.Frame()
	active := app.activeRightPanelTab()
	if !app.isDeviceMirrorPluginTab(active) {
		t.Fatalf("expected Device tab to delegate to mycode-device-mirror plugin, got %+v", active)
	}
	if !tester.HasText("Pixel 6 Live") || !tester.HasText("实时 · 2.5 fps") {
		t.Fatalf("expected device mirror SDUI content, got %v", tester.Texts())
	}

	// Unsolicited live ui_delta updates the status pill seamlessly.
	updatedPill := sdui.UINode{
		ID:    "mirror-status-pill",
		Kind:  sdui.NodeStatusPill,
		Tone:  sdui.ToneSuccess,
		Props: map[string]any{"label": "实时 · 3.1 fps"},
	}
	app.handlePluginUIDelta(deviceMirrorPluginID, sdui.NodeDelta{
		TargetNodeID: "mirror-status-pill",
		Op:           "replace",
		Node:         &updatedPill,
	})
	tester.Frame()
	if !tester.HasText("实时 · 3.1 fps") {
		t.Fatalf("expected live delta status pill update, got %v", tester.Texts())
	}

	// Collapsing the right panel notifies the plugin visible=false, reopening notifies visible=true.
	app.ToggleRightPanel()
	tester.Frame()
	app.ToggleRightPanel()
	tester.Frame()
	if len(visEvents) < 3 || !visEvents[0] || visEvents[1] || !visEvents[2] {
		t.Fatalf("expected visibility sequence [true false true], got %v", visEvents)
	}
}

func TestTerminalPositionSettingAndBottomDockMigration(t *testing.T) {
	dir := t.TempDir()
	prefsPath := filepath.Join(dir, "preferences.json")

	app, tester := newHeadlessApp(false, "zh-Hans")
	app.ApplyPreferences(prefsPath, config.Preferences{
		Onboarded: true,
		Locale:    "zh-Hans",
		ThemeMode: 1,
	})
	tester.Frame()

	// 1. Default position is right panel.
	if app.isBottomTerminalMode() {
		t.Fatal("expected default terminal position to be right panel")
	}

	// Open a terminal in right panel + add a log marker to prove live session migration.
	rt := app.OpenRightPanel(RightPanelTerminal)
	if rt == nil || !app.RightPanel.Visible || app.isBottomTerminalVisible() {
		t.Fatalf("expected terminal in right panel by default, rpVis=%v btVis=%v", app.RightPanel.Visible, app.isBottomTerminalVisible())
	}
	rt.Term.Logs = append(rt.Term.Logs, "$ echo live-pty-preserved")

	// 2. Open Settings -> General and switch "内置终端位置" to "底部面板".
	app.ShowSettings = true
	app.SettingsSection = settingsSecGeneral
	app.Sync()
	tester.Frame()

	if !tester.HasText(app.t("settings.general.terminalPosition")) {
		t.Fatalf("expected terminal position setting in General settings, got %v", tester.Texts())
	}
	if err := tester.Click(app.t("settings.general.terminalPosBottom")); err != nil {
		t.Fatalf("click bottom panel option: %v", err)
	}
	tester.Frame()
	if !app.isBottomTerminalMode() {
		t.Fatalf("expected TerminalPosition=bottom after clicking setting, got %q", app.TerminalPosition)
	}
	// Verify persistence round-trip.
	app.persistWG.Wait()
	loaded, err := storage.Load(prefsPath)
	if err != nil {
		t.Fatalf("storage.Load: %v", err)
	}
	if loaded.TerminalPosition != config.TerminalPositionBottom {
		t.Fatalf("persisted terminal_position=%q, want bottom", loaded.TerminalPosition)
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		settleTesterSpring(tester)
		savePNG(t, filepath.Join(dir, "settings-terminal-pos-light.png"), tester.Image())
	}

	// 3. Existing right-panel terminal must have migrated seamlessly to bottom dock with logs intact.
	app.closeSettings()
	tester.Frame()
	if !app.isBottomTerminalVisible() || len(app.BottomTerminal.Tabs) != 1 {
		t.Fatalf("expected migrated bottom terminal visible with 1 tab, vis=%v tabs=%d", app.isBottomTerminalVisible(), len(app.BottomTerminal.Tabs))
	}
	if app.RightPanel.Visible {
		t.Fatalf("expected empty right panel to close after migrating its only terminal tab")
	}
	if !slices.Contains(app.BottomTerminal.Tabs[0].Term.Logs, "$ echo live-pty-preserved") {
		t.Fatalf("expected terminal session logs preserved across migration, got %v", app.BottomTerminal.Tabs[0].Term.Logs)
	}

	// Open a second terminal tab in bottom dock + verify multi-tab & toggle behavior.
	app.OpenNewRightPanel(RightPanelTerminal)
	tester.Frame()
	if len(app.BottomTerminal.Tabs) != 2 {
		t.Fatalf("expected OpenNewRightPanel(Terminal) in bottom mode to add 2nd bottom tab, got %d", len(app.BottomTerminal.Tabs))
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		settleTesterSpring(tester)
		savePNG(t, filepath.Join(dir, "bottom-terminal-light.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		settleTesterSpring(tester)
		savePNG(t, filepath.Join(dir, "bottom-terminal-dark.png"), tester.Image())
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
	}

	// Composer toggle hides & reopens bottom terminal without losing tabs.
	tab := app.activeTab()
	app.toggleTerminalTrayForTab(tab)
	tester.Frame()
	if app.isBottomTerminalVisible() || tab.ShowTray {
		t.Fatalf("expected toggle to hide bottom terminal and clear ShowTray")
	}
	app.toggleTerminalTrayForTab(tab)
	tester.Frame()
	if !app.isBottomTerminalVisible() || !tab.ShowTray {
		t.Fatalf("expected second toggle to restore bottom terminal and set ShowTray")
	}

	// 4. Switch back to right panel via quick-dock button -> both tabs migrate back seamlessly!
	app.SetTerminalPosition(config.TerminalPositionRight)
	tester.Frame()
	if app.isBottomTerminalVisible() || !app.RightPanel.Visible || len(app.RightPanel.Tabs) != 2 {
		t.Fatalf("expected both terminal tabs migrated back to right panel, btVis=%v rpVis=%v rpTabs=%d", app.isBottomTerminalVisible(), app.RightPanel.Visible, len(app.RightPanel.Tabs))
	}
}

func TestFileExplorerInspectorUsesSlimScrollbar(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	defer app.Close()

	ctx := context.Background()
	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: t.TempDir(),
		Role:    plugin.RoleDesktop,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()

	if err := mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:                 fileExplorerPluginID,
		Enabled:            true,
		GrantedPermissions: []plugin.Permission{plugin.PermUISlot},
		Manifest: plugin.Manifest{
			ID:          fileExplorerPluginID,
			Name:        sdui.LocalizedText{"zh-Hans": "文件", "en": "Files"},
			Version:     "1.0.0",
			Runtime:     plugin.RuntimeInProcess,
			Permissions: []plugin.Permission{plugin.PermUISlot},
			InspectorPanels: []sdui.InspectorPanelDeclaration{
				{ID: fileExplorerPanelID, Title: sdui.LocalizedText{"zh-Hans": "文件", "en": "Files"}, Priority: 10},
			},
		},
	}, &pluginhost.InProcessHandler{
		RenderView: func(_ context.Context, _ pluginhost.ViewRequest) (*sdui.UIResponse, error) {
			items := make([]sdui.UINode, 0, 60)
			for i := range 60 {
				items = append(items, sdui.UINode{
					ID:   fmt.Sprintf("fe-row-%d", i),
					Kind: sdui.NodeListItem,
					Props: map[string]any{
						"title": fmt.Sprintf("folder-%02d", i),
						"dense": true,
					},
				})
			}
			root := sdui.UINode{ID: "fe-root", Kind: sdui.NodeColumn, Children: items}
			return &sdui.UIResponse{Root: &root}, nil
		},
	}); err != nil {
		t.Fatalf("RegisterInProcessPlugin: %v", err)
	}

	app.AttachPluginManager(mgr)
	app.OpenRightPanel(RightPanelFiles)
	tester.Frame()
	tester.Frame()

	scopeKey := "inspector:" + fileExplorerPluginID + ":" + fileExplorerPanelID + ":" + app.ActiveThreadID + ":" + app.activeWorkspaceRoot()
	vs := app.pluginUI.views[scopeKey]
	if vs == nil {
		t.Fatalf("expected retained ViewState for file explorer scope %q", scopeKey)
	}
	st := vs.ScrollState()
	if st.MaxY() <= 0 {
		t.Fatalf("expected overflowing file explorer list (MaxY=%v)", st.MaxY())
	}

	// Verify the slim thumb geometry stays compact (<= 48 DIP) for the overflowed file tree.
	_, thumbH, _, ok := components.SlimThumbGeometry(700, st.MaxY(), st.Y())
	if !ok || thumbH > 48 {
		t.Fatalf("expected compact slim thumb height <= 48 DIP, got ok=%v h=%v", ok, thumbH)
	}

	// Clicking along the right-edge slim scrollbar track must scroll the file list downward.
	winW := float32(tester.Image().Bounds().Dx())
	winH := float32(tester.Image().Bounds().Dy())
	clickX := winW - 6
	if app.FloatingCanvas {
		clickX = winW - floatingCardInset - 6
	}
	clickY := winH * 0.72
	tester.Press(ui.Point{X: clickX, Y: clickY}, 0)
	tester.Release(ui.Point{X: clickX, Y: clickY})
	tester.Frame()
	if st.Y() <= 0 {
		t.Fatalf("expected clicking slim scrollbar track at (%.1f, %.1f) to scroll file tree downward, got Y=%v (MaxY=%v)", clickX, clickY, st.Y(), st.MaxY())
	}
	scrolledY := st.Y()

	// Unrelated diffRev refresh must preserve scroll position via retained ViewState.ScrollState.
	app.markDiff()
	tester.Frame()
	if st.Y() != scrolledY {
		t.Fatalf("expected diffRev refresh to preserve file tree scroll Y=%v, got %v", scrolledY, st.Y())
	}
}

func TestRightPanelBoundPerSession(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	defer app.Close()

	if len(app.Threads) < 2 {
		t.Fatalf("expected at least 2 seeded threads, got %d", len(app.Threads))
	}
	th1 := app.Threads[0]
	th2 := app.Threads[1]

	// 1. Open Files right panel while focused on Session 1.
	app.selectThread(th1.ID)
	tester.Frame()
	app.OpenRightPanel(RightPanelFiles)
	tester.Frame()
	if !app.isRightPanelVisible() || !app.sig.rightPanelVisible.Peek() {
		t.Fatalf("expected right panel visible on session 1, visible=%v sig=%v", app.isRightPanelVisible(), app.sig.rightPanelVisible.Peek())
	}
	if cur := app.activeRightPanelTab(); cur == nil || cur.Kind != RightPanelFiles {
		t.Fatalf("expected Files tab on session 1, got %+v", cur)
	}

	// 2. Switch to Session 2 -> right panel must automatically hide because it belongs to Session 1.
	app.selectThread(th2.ID)
	tester.Frame()
	if app.isRightPanelVisible() || app.sig.rightPanelVisible.Peek() || len(app.RightPanel.Tabs) != 0 {
		t.Fatalf("expected right panel hidden on untouched session 2, visible=%v sig=%v tabs=%d",
			app.isRightPanelVisible(), app.sig.rightPanelVisible.Peek(), len(app.RightPanel.Tabs))
	}

	// 3. Open a different panel (Terminal) on Session 2 -> stays isolated to Session 2.
	app.OpenRightPanel(RightPanelTerminal)
	tester.Frame()
	if !app.isRightPanelVisible() {
		t.Fatal("expected right panel visible after opening Terminal on session 2")
	}
	if cur := app.activeRightPanelTab(); cur == nil || cur.Kind != RightPanelTerminal {
		t.Fatalf("expected Terminal tab on session 2, got %+v", cur)
	}

	// 4. Switch back to Session 1 -> Session 1's Files panel restores cleanly.
	app.selectThread(th1.ID)
	tester.Frame()
	if !app.isRightPanelVisible() || !app.sig.rightPanelVisible.Peek() {
		t.Fatalf("expected session 1 right panel restored, visible=%v sig=%v", app.isRightPanelVisible(), app.sig.rightPanelVisible.Peek())
	}
	if cur := app.activeRightPanelTab(); cur == nil || cur.Kind != RightPanelFiles {
		t.Fatalf("expected session 1 Files tab restored, got %+v", cur)
	}

	// 5. Open a blank "New Chat" tab -> right panel hides cleanly.
	blankTab := app.openBlankTab(app.focusedPane())
	tester.Frame()
	if app.isRightPanelVisible() || app.sig.rightPanelVisible.Peek() {
		t.Fatalf("expected right panel hidden on blank New Chat tab, visible=%v sig=%v", app.isRightPanelVisible(), app.sig.rightPanelVisible.Peek())
	}

	// 6. Open Browser on the blank tab, then launch a new session from it -> Browser migrates to the new thread.
	app.OpenURLInBrowserPanel("https://example.com")
	tester.Frame()
	if cur := app.activeRightPanelTab(); cur == nil || cur.Kind != RightPanelBrowser {
		t.Fatalf("expected Browser tab on blank tab, got %+v", cur)
	}
	blankTab.NewPrompt = "Hello from new session"
	app.createThreadInTab(app.focusedPane(), blankTab)
	tester.Frame()
	if blankTab.ThreadID == "" {
		t.Fatal("expected launchFromTab to bind a new thread ID")
	}
	newThreadID := blankTab.ThreadID
	if !app.isRightPanelVisible() {
		t.Fatal("expected Browser right panel to stay open after blank tab becomes a new thread")
	}
	if cur := app.activeRightPanelTab(); cur == nil || cur.Kind != RightPanelBrowser {
		t.Fatalf("expected Browser tab migrated to new thread %q, got %+v", newThreadID, cur)
	}

	// 7. Switching away from the new thread to Session 2 restores Session 2's Terminal, and deleting Session 2 disposes its panel.
	app.selectThread(th2.ID)
	tester.Frame()
	if !app.isRightPanelVisible() || app.activeRightPanelTab() == nil || app.activeRightPanelTab().Kind != RightPanelTerminal {
		t.Fatalf("expected session 2 Terminal restored, visible=%v active=%+v", app.isRightPanelVisible(), app.activeRightPanelTab())
	}
	app.removeThreadFromTabs(th2.ID)
	tester.Frame()
	if _, leaked := app.RightPanel.sessions["thread:"+th2.ID]; leaked {
		t.Fatalf("expected deleted session %q right panel snapshot to be disposed", th2.ID)
	}

	// Switching back to the newly created thread still restores its migrated Browser panel.
	app.selectThread(newThreadID)
	tester.Frame()
	if !app.isRightPanelVisible() || app.activeRightPanelTab() == nil || app.activeRightPanelTab().Kind != RightPanelBrowser {
		t.Fatalf("expected migrated Browser panel restored for %q, visible=%v active=%+v", newThreadID, app.isRightPanelVisible(), app.activeRightPanelTab())
	}
}
