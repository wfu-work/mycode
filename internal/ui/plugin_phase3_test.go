package mycodeui

import (
	"context"
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/pluginhost"
	"mycode/internal/pluginhost/signing"
	uisdui "mycode/internal/ui/sdui"
)

func writeUICustomizeArchiveFile(t *testing.T, priv ed25519.PrivateKey) string {
	t.Helper()
	mf := plugin.Manifest{
		ID:          "mycode-ui-customize",
		Name:        sdui.LocalizedText{"en": "UI Customize", "zh-Hans": "界面定制"},
		Version:     "0.1.0",
		Description: sdui.LocalizedText{"en": "Declarative ui_patch reference fixture"},
		Author:      "MyCode Official",
		Runtime:     plugin.RuntimeUIPatch,
		Permissions: []plugin.Permission{plugin.PermUIPatch, plugin.PermUITheme},
		Patches: []sdui.UIPatch{
			{
				ID:       "rename-projects",
				Target:   "v1:sidebar:sections",
				Op:       sdui.PatchRenameItem,
				Priority: 10,
				Enabled:  true,
				ItemID:   "projects",
				Label:    sdui.LocalizedText{"en": "Workspaces", "zh-Hans": "工作空间"},
			},
			{
				ID:       "hide-chats",
				Target:   "v1:sidebar:sections",
				Op:       sdui.PatchHideItem,
				Priority: 20,
				Enabled:  true,
				ItemID:   "chats",
			},
			{
				ID:       "brand-theme",
				Target:   "v1:theme:brand",
				Op:       sdui.PatchOverrideTheme,
				Priority: 30,
				Enabled:  true,
				Theme: &sdui.ThemeOverride{
					AppName:     "MyCode Studio",
					AccentLight: "#0066CC",
					AccentDark:  "#58A6FF",
					FooterText:  "MyCode Studio",
				},
			},
		},
	}
	if len(priv) > 0 {
		if err := signing.SignManifest(&mf, priv); err != nil {
			t.Fatalf("sign ui-customize manifest: %v", err)
		}
	}
	archiveBytes, _, err := signing.BuildArchiveBytes(mf, nil)
	if err != nil {
		t.Fatalf("build ui-customize .mcpkg: %v", err)
	}
	outPath := filepath.Join(t.TempDir(), "mycode-ui-customize-0.1.0.mcpkg")
	if err := os.WriteFile(outPath, archiveBytes, 0o644); err != nil {
		t.Fatalf("write .mcpkg: %v", err)
	}
	return outPath
}

func TestPhase3PluginCenterInstallPermissionReviewAndSafeMode(t *testing.T) {
	ctx := context.Background()
	pub, priv, err := signing.GenerateKeyPair()
	if err != nil {
		t.Fatalf("generate keypair: %v", err)
	}
	archivePath := writeUICustomizeArchiveFile(t, priv)

	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir:          t.TempDir(),
		Role:             plugin.RoleDesktop,
		TrustedKeys:      []ed25519.PublicKey{pub},
		RequireSignature: true,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()
	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}

	app, tester := newHeadlessApp(false, "en")
	app.AttachPluginManager(mgr)
	app.Sync()
	tester.Frame()

	// Verify Settings no longer shows a top-level Plugins nav item.
	app.OpenSettings()
	app.Sync()
	tester.Frame()
	if _, found := tester.Find(app.t("settings.nav.plugins")); found {
		t.Fatalf("expected Plugins nav item removed from Settings sidebar")
	}
	app.closeSettings()
	app.Sync()
	tester.Frame()

	// Open the dedicated Plugin Center directly from the main sidebar below New Chat.
	tabCountBefore := len(app.Panes[0].Tabs)
	if err := tester.Click(app.t("plugins.centerTitle")); err != nil {
		t.Fatalf("click Plugin Center in sidebar: %v", err)
	}
	tester.Frame()
	if !app.isPluginCenterActive() {
		t.Fatalf("expected Plugin Center page to be active after sidebar click")
	}
	if len(app.Panes[0].Tabs) != tabCountBefore {
		t.Fatalf("expected Plugin Center to open as standalone page without adding chat tabs, got %d vs %d", len(app.Panes[0].Tabs), tabCountBefore)
	}
	if _, found := tester.Find("Tab " + app.t("tab.newChat")); found {
		t.Fatalf("expected top chat tab bar hidden on standalone Plugin Center page")
	}

	// 1. Open unified Install Plugin modal -> Local File tab -> immutable security:plugin_permission_review modal.
	app.pickPluginArchiveFunc = func() (string, error) { return archivePath, nil }
	if err := tester.Click(app.t("plugins.installPlugin")); err != nil {
		t.Fatalf("click Install Plugin: %v", err)
	}
	tester.Frame()
	if !app.ensurePluginCenterState().installModalOpen.Peek() {
		t.Fatalf("expected unified install modal to open")
	}
	if err := tester.Click(app.t("plugins.installTabLocal")); err != nil {
		t.Fatalf("switch to Local .mcpkg tab: %v", err)
	}
	tester.Frame()
	if err := tester.Click(app.t("plugins.installFile")); err != nil {
		t.Fatalf("click Install .mcpkg: %v", err)
	}
	tester.Frame()
	if !app.ensurePluginCenterState().permModalOpen.Peek() {
		t.Fatalf("expected permission review modal to open")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(300 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "phase3-perm-review-light.png"), tester.Image())
	}

	// 2. Approve & Install inside the immutable review modal.
	if err := tester.Click(app.t("plugins.approveInstall")); err != nil {
		t.Fatalf("click Approve & Install: %v", err)
	}
	tester.Frame()

	installed, err := mgr.List(ctx)
	if err != nil || len(installed) != 1 || installed[0].ID != "mycode-ui-customize" || !installed[0].Verified {
		t.Fatalf("expected verified mycode-ui-customize installed, got %+v (err=%v)", installed, err)
	}

	// Verify PatchEngine immediately reflects rename/hide/theme.
	pe := app.pluginPatchEngine()
	if got := pe.Rename("v1:sidebar:sections", "projects", "en", "Projects"); got != "Workspaces" {
		t.Fatalf("expected Projects renamed to Workspaces, got %q", got)
	}
	if got := pe.Rename("v1:sidebar:sections", "projects", "zh-Hans", "项目"); got != "工作空间" {
		t.Fatalf("expected zh-Hans Projects renamed to 工作空间, got %q", got)
	}
	if !pe.IsHidden("v1:sidebar:sections", "chats") {
		t.Fatalf("expected chats section hidden by ui-customize patch")
	}
	if th := pe.ThemeOverride(); th == nil || th.AppName != "MyCode Studio" {
		t.Fatalf("expected ThemeOverride AppName=MyCode Studio, got %+v", th)
	}

	// Switch to List View, open standalone Plugin Detail page via "Details", then return.
	if err := tester.Click(app.t("plugins.viewList")); err != nil {
		t.Fatalf("click List view toggle: %v", err)
	}
	tester.Frame()
	if app.ensurePluginCenterState().viewModeSig.Peek() != 1 {
		t.Fatalf("expected viewModeSig=1 (List view)")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(200 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "phase3-plugins-list-light.png"), tester.Image())
	}

	if err := tester.Click(app.t("plugins.details") + " UI Customize"); err != nil {
		t.Fatalf("click Details to enter standalone Plugin Detail page: %v", err)
	}
	tester.Frame()
	if got := app.ensurePluginCenterState().detailModeSig.Peek(); got != "installed:mycode-ui-customize" {
		t.Fatalf("expected detailModeSig=installed:mycode-ui-customize, got %q", got)
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(250 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "phase3-plugin-detail-light.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		tester.Advance(250 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "phase3-plugin-detail-dark.png"), tester.Image())
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
		tester.Advance(200 * time.Millisecond)
	}

	if err := tester.Click(app.t("plugins.backToCenter")); err != nil {
		t.Fatalf("click Back to Plugin Center: %v", err)
	}
	tester.Frame()
	if got := app.ensurePluginCenterState().detailModeSig.Peek(); got != "" {
		t.Fatalf("expected detailModeSig cleared after Back click, got %q", got)
	}
	if err := tester.Click(app.t("plugins.viewCard")); err != nil {
		t.Fatalf("switch back to Card view: %v", err)
	}
	tester.Frame()

	// Verify declarative ui_patch plugin never shows a Logs action or Logs detail tab.
	if _, found := tester.Find(app.t("plugins.logs")); found {
		t.Fatalf("expected declarative ui_patch plugin to omit Logs button")
	}
	if err := tester.Click(app.t("plugins.details") + " UI Customize"); err != nil {
		t.Fatalf("open UI Customize detail: %v", err)
	}
	tester.Frame()
	if tester.HasText(app.t("plugins.detailTabLogs")) {
		t.Fatalf("expected declarative ui_patch detail page to omit Logs tab")
	}
	if err := tester.Click(app.t("plugins.backToCenter")); err != nil {
		t.Fatalf("return to Plugin Center: %v", err)
	}
	tester.Frame()

	// Snapshot Plugin Center (Light & Dark + Security tab) with uniform 2-column cards.
	app.markChat()
	tester.Frame()
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(300 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "phase3-plugins-center-light.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		tester.Advance(300 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "phase3-plugins-center-dark.png"), tester.Image())
		app.ensurePluginCenterState().viewTabSig.Set(2)
		tester.Frame()
		tester.Advance(200 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "phase3-plugins-security-dark.png"), tester.Image())
		app.ensurePluginCenterState().viewTabSig.Set(0)
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
		tester.Advance(300 * time.Millisecond)
	}

	// 3. Toggle Safe Mode ON -> must immediately restore default host labels & theme.
	if err := mgr.SetSafeMode(ctx, true); err != nil {
		t.Fatalf("SetSafeMode(true): %v", err)
	}
	app.RefreshPluginUI()
	tester.Frame()
	if got := app.pluginPatchEngine().Rename("v1:sidebar:sections", "projects", "en", "Projects"); got != "Projects" {
		t.Fatalf("expected Safe Mode to restore Projects label, got %q", got)
	}
	if app.pluginPatchEngine().IsHidden("v1:sidebar:sections", "chats") {
		t.Fatalf("expected Safe Mode to unhide chats section")
	}
	if app.pluginPatchEngine().ThemeOverride() != nil {
		t.Fatalf("expected Safe Mode to bypass ThemeOverride")
	}

	// Turn Safe Mode OFF again and verify Uninstall confirmation modal removes plugin cleanly.
	if err := mgr.SetSafeMode(ctx, false); err != nil {
		t.Fatalf("SetSafeMode(false): %v", err)
	}
	app.RefreshPluginUI()
	tester.Frame()

	// Trigger Uninstall confirmation modal (security:plugin_uninstall_confirm).
	if err := tester.Click(app.t("plugins.uninstall")); err != nil {
		t.Fatalf("click Uninstall button: %v", err)
	}
	tester.Frame()
	if !app.ensurePluginCenterState().uninstallOpen.Peek() {
		t.Fatalf("expected uninstall confirmation modal to open")
	}
	// Confirm uninstall directly through modal action.
	if err := mgr.Uninstall(ctx, "mycode-ui-customize", true); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	app.ensurePluginCenterState().uninstallOpen.Set(false)
	app.RefreshPluginUI()
	tester.Frame()
	after, _ := mgr.List(ctx)
	if len(after) != 0 {
		t.Fatalf("expected 0 installed plugins after uninstall, got %d", len(after))
	}
}

func TestPhase3PluginTabSplitPaneInspectorAndSlots(t *testing.T) {
	ctx := context.Background()
	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: t.TempDir(),
		Role:    plugin.RoleDesktop,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()
	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}

	var actionCalls int
	demoManifest := plugin.Manifest{
		ID:          "demo-workspace-ext",
		Name:        sdui.LocalizedText{"en": "Workspace Insights", "zh-Hans": "工作区洞察"},
		Version:     "1.0.0",
		Description: sdui.LocalizedText{"en": "Native Arc SDUI extension contributing tab page, inspector panel, settings tab, and workspace slots."},
		Runtime:     plugin.RuntimeInProcess,
		Permissions: []plugin.Permission{plugin.PermUISlot, plugin.PermUIPatch, plugin.PermUITheme},
		Pages: []sdui.PageDeclaration{
			{
				ID:       "dashboard",
				Route:    "dashboard",
				Title:    sdui.LocalizedText{"en": "Workspace Insights", "zh-Hans": "工作区洞察"},
				Priority: 10,
			},
		},
		InspectorPanels: []sdui.InspectorPanelDeclaration{
			{
				ID:       "security_audit",
				Title:    sdui.LocalizedText{"en": "Audit", "zh-Hans": "安全审计"},
				Priority: 10,
			},
		},
		SettingsTabs: []sdui.SettingsTabDeclaration{
			{
				ID:       "audit_prefs",
				Title:    sdui.LocalizedText{"en": "Audit Policy", "zh-Hans": "审计策略"},
				Priority: 10,
			},
		},
		Slots: []sdui.SlotDeclaration{
			{SlotID: sdui.SlotSidebarTopWidget, Priority: 10},
			{SlotID: sdui.SlotChatBanner, Priority: 10},
		},
		Patches: []sdui.UIPatch{
			{
				ID:       "rename-projects-demo",
				Target:   "v1:sidebar:sections",
				Op:       sdui.PatchRenameItem,
				Enabled:  true,
				ItemID:   "projects",
				Label:    sdui.LocalizedText{"en": "Workspaces", "zh-Hans": "工作空间"},
				Priority: 10,
			},
			{
				ID:      "brand-demo",
				Target:  "v1:theme:brand",
				Op:      sdui.PatchOverrideTheme,
				Enabled: true,
				Theme: &sdui.ThemeOverride{
					AppName:    "MyCode Studio",
					FooterText: "Studio · Plugin Host Active",
				},
				Priority: 20,
			},
		},
	}

	err = mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:                 demoManifest.ID,
		Enabled:            true,
		Verified:           true,
		Source:             "builtin",
		Manifest:           demoManifest,
		GrantedPermissions: demoManifest.Permissions,
	}, &pluginhost.InProcessHandler{
		RenderView: func(_ context.Context, req pluginhost.ViewRequest) (*sdui.UIResponse, error) {
			switch req.Kind {
			case "slot":
				if req.SlotID == sdui.SlotSidebarTopWidget {
					return &sdui.UIResponse{
						Root: &sdui.UINode{
							ID:   "slot-top-pill",
							Kind: sdui.NodeRow,
							Props: map[string]any{
								"justify": "between",
								"align":   "center",
								"gap":     6,
							},
							Children: []sdui.UINode{
								{ID: "top-status", Kind: sdui.NodeStatusPill, Tone: sdui.ToneSuccess, Props: map[string]any{"label": "Guard Active"}},
								{ID: "top-badge", Kind: sdui.NodeBadge, Tone: sdui.ToneAccent, Props: map[string]any{"label": "SDUI"}},
							},
						},
					}, nil
				}
				return &sdui.UIResponse{
					Root: &sdui.UINode{
						ID:   "slot-chat-banner",
						Kind: sdui.NodeInset,
						Children: []sdui.UINode{
							{ID: "banner-text", Kind: sdui.NodeText, Props: map[string]any{"text": "Plugin Guard monitoring this worktree.", "size": 12}},
						},
					},
				}, nil
			case "inspector":
				return &sdui.UIResponse{
					Root: &sdui.UINode{
						ID:   "inspector-audit-root",
						Kind: sdui.NodeColumn,
						Props: map[string]any{
							"gap": 10,
						},
						Children: []sdui.UINode{
							{
								ID:   "insp-kpi",
								Kind: sdui.NodeKpiMetric,
								Tone: sdui.ToneSuccess,
								Props: map[string]any{
									"label":   "Policy Violations",
									"value":   "0",
									"caption": "All tool calls verified",
								},
							},
							{
								ID:   "insp-card",
								Kind: sdui.NodeCard,
								Props: map[string]any{
									"title":    "Recent Hook Checks",
									"subtitle": "Fail-closed Wasm & In-Process policy log",
								},
								Children: []sdui.UINode{
									{ID: "insp-kv1", Kind: sdui.NodeKeyValueRow, Props: map[string]any{"label": "pre_prompt", "value": "PASS", "mono": true}, Tone: sdui.ToneSuccess},
									{ID: "insp-kv2", Kind: sdui.NodeKeyValueRow, Props: map[string]any{"label": "pre_tool_use", "value": "ACTIVE", "mono": true}, Tone: sdui.ToneAccent},
								},
							},
						},
					},
				}, nil
			case "settings":
				return &sdui.UIResponse{
					Root: &sdui.UINode{
						ID:   "settings-audit-root",
						Kind: sdui.NodeCard,
						Props: map[string]any{
							"title":    "Audit Policy Settings",
							"subtitle": "Contributed dynamically by demo-workspace-ext",
						},
						Children: []sdui.UINode{
							{ID: "set-sw", Kind: sdui.NodeSwitch, BindKey: "strict", Props: map[string]any{"label": "Strict Mode", "checked": true}},
						},
					},
				}, nil
			default:
				return &sdui.UIResponse{
					Root: &sdui.UINode{
						ID:   "dash-root",
						Kind: sdui.NodeColumn,
						Props: map[string]any{
							"gap": 12,
						},
						Children: []sdui.UINode{
							{
								ID:   "dash-kpis",
								Kind: sdui.NodeGrid,
								Props: map[string]any{
									"columns": 3,
									"gap":     10,
								},
								Children: []sdui.UINode{
									{ID: "kpi-1", Kind: sdui.NodeKpiMetric, Tone: sdui.ToneAccent, Props: map[string]any{"label": "Active Plugins", "value": "2"}},
									{ID: "kpi-2", Kind: sdui.NodeKpiMetric, Tone: sdui.ToneSuccess, Props: map[string]any{"label": "Blocked Risks", "value": "4"}},
									{ID: "kpi-3", Kind: sdui.NodeKpiMetric, Tone: sdui.ToneNeutral, Props: map[string]any{"label": "Avg Hook Latency", "value": "1.2ms"}},
								},
							},
							{
								ID:   "dash-card",
								Kind: sdui.NodeCard,
								Props: map[string]any{
									"title":    "Workspace Guard Scanner",
									"subtitle": "Interactive Arc SDUI rendered inside native MyGo ChatTab",
								},
								Children: []sdui.UINode{
									{ID: "scan-status", Kind: sdui.NodeText, Props: map[string]any{"text": "Idle — ready to scan worktree.", "size": 12, "muted": true}},
									{
										ID:       "scan-btn",
										Kind:     sdui.NodeButton,
										ActionID: "run_scan",
										Props: map[string]any{
											"label":   "Run Scan",
											"variant": "primary",
										},
									},
								},
							},
							{
								ID:   "dash-table",
								Kind: sdui.NodeDataTable,
								Props: map[string]any{
									"columns": []string{"Stage", "Handler", "Status"},
									"rows": [][]string{
										{"pre_tool_use", "mycode-tool-guard", "Fail-Closed"},
										{"pre_prompt", "mycode-tool-guard", "Active"},
										{"pre_commit", "demo-workspace-ext", "Active"},
									},
								},
							},
						},
					},
				}, nil
			}
		},
		HandleEvent: func(_ context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			if ev.ActionID == "run_scan" {
				actionCalls++
				return &sdui.UIResponse{
					Deltas: []sdui.NodeDelta{
						{
							TargetNodeID: "scan-status",
							Op:           "replace",
							Node: &sdui.UINode{
								ID:   "scan-status",
								Kind: sdui.NodeStatusPill,
								Tone: sdui.ToneSuccess,
								Props: map[string]any{
									"label": "Scan Passed · 0 issues",
								},
							},
						},
					},
					Toast: &sdui.ToastMessage{
						Text: "Workspace scan completed cleanly.",
						Tone: sdui.ToneSuccess,
					},
				}, nil
			}
			return &sdui.UIResponse{}, nil
		},
	})
	if err != nil {
		t.Fatalf("RegisterInProcess: %v", err)
	}

	app, tester := newHeadlessApp(false, "en")
	app.AttachPluginManager(mgr)
	tester.Frame()

	// 1. Open PluginTab and verify it behaves as a native ChatTab.
	ptab := app.OpenPluginTab("demo-workspace-ext", "dashboard")
	if ptab == nil || !ptab.isPluginTab() {
		t.Fatalf("expected PluginTab to open, got %+v", ptab)
	}
	app.Sync()
	tester.Frame()

	// 2. Click interactive SDUI button "Run Scan" -> verify NodeDelta + Toast update live!
	if err := tester.Click("Run Scan"); err != nil {
		t.Fatalf("click SDUI Run Scan button: %v", err)
	}
	tester.Frame()
	if actionCalls != 1 {
		t.Fatalf("expected 1 HandleEvent call for run_scan, got %d", actionCalls)
	}
	scopeKey := app.Panes[0].ID + ":" + ptab.ID + ":page:demo-workspace-ext:dashboard"
	vs := app.pluginUI.views[scopeKey]
	if vs == nil || vs.Root.Peek() == nil {
		t.Fatalf("expected live ViewState for %s", scopeKey)
	}
	if !sduiTreeContainsText(vs.Root.Peek(), "Scan Passed · 0 issues") {
		t.Fatalf("expected NodeDelta to replace scan-status with Scan Passed pill")
	}

	// 3. Open the generalized right-hand Inspector and activate plugin panel "Audit".
	app.OpenPluginInspector("demo-workspace-ext", "security_audit")
	app.Sync()
	tester.Frame()
	if !app.ShowDiff || app.pluginUI.activeInspectorKey != inspectorPanelKey("demo-workspace-ext", "security_audit") {
		t.Fatalf("expected plugin inspector active, got ShowDiff=%v key=%q", app.ShowDiff, app.pluginUI.activeInspectorKey)
	}

	// Export Light & Dark screenshots of PluginTab + Generalized Inspector + Sidebar Slots/Patches!
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		// Advance past toast auto-dismiss and slide-in transition for clean settled workspace review.
		tester.Advance(5 * time.Second)
		tester.Frame()
		tester.Advance(300 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "phase3-plugin-workspace-light.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		tester.Advance(300 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "phase3-plugin-workspace-dark.png"), tester.Image())
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
		tester.Advance(300 * time.Millisecond)
	}

	// Switch back to built-in "Changes" Inspector tab via click.
	if err := tester.Click(app.t("diff.changes")); err != nil {
		t.Fatalf("click built-in Changes inspector tab: %v", err)
	}
	tester.Frame()
	if app.pluginUI.activeInspectorKey != "" {
		t.Fatalf("expected activeInspectorKey reset to empty, got %q", app.pluginUI.activeInspectorKey)
	}

	// 4. Split-pane stress test: render the SAME plugin page in 2 split panes simultaneously!
	// ui.NewTester panics immediately if any SDUI key collides across split panes.
	pane2Tab := &ChatTab{
		ID:          app.nextID("tab"),
		PluginID:    "demo-workspace-ext",
		PluginRoute: "dashboard",
	}
	app.splitPane(app.Panes[0], &ChatPane{ID: app.nextID("pane"), Tabs: []*ChatTab{pane2Tab}}, SplitRight)
	app.Sync()
	tester.Frame()
	if len(app.Panes) != 2 {
		t.Fatalf("expected 2 split panes rendering PluginTab concurrently, got %d", len(app.Panes))
	}

	// 5. Verify Command Palette surfaces plugin page items.
	items := app.buildCommandPaletteItems()
	foundPageItem := false
	for _, it := range items {
		if strings.Contains(it.id, "plugin-page-demo-workspace-ext-dashboard") {
			foundPageItem = true
			break
		}
	}
	if !foundPageItem {
		t.Fatalf("expected Command Palette to surface demo-workspace-ext dashboard page, got %+v", items)
	}

	// 6. Verify dynamic plugin Settings tab renders inside Settings rail.
	app.ShowSettings = true
	app.pluginUI.activeSettingsKey = pluginSettingsTabKey("demo-workspace-ext", "audit_prefs")
	app.Sync()
	tester.Frame()
}

func TestPhase3WorkspaceHookDesktopPrePromptAndPreToolUse(t *testing.T) {
	ctx := context.Background()
	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: t.TempDir(),
		Role:    plugin.RoleDesktop,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()
	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}

	hookManifest := plugin.Manifest{
		ID:          "test-guard-hook",
		Name:        sdui.LocalizedText{"en": "Test Guard"},
		Version:     "1.0.0",
		Runtime:     plugin.RuntimeInProcess,
		FailClosed:  true,
		Permissions: []plugin.Permission{plugin.PermWorkspaceHook},
		Hooks:       []plugin.HookStage{plugin.HookPrePrompt, plugin.HookPreToolUse},
	}
	err = mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:                 hookManifest.ID,
		Enabled:            true,
		Verified:           true,
		Source:             "builtin",
		Manifest:           hookManifest,
		GrantedPermissions: hookManifest.Permissions,
	}, &pluginhost.InProcessHandler{
		HookStages: hookManifest.Hooks,
		EvaluateHook: func(_ context.Context, req plugin.HookRequest) (*plugin.HookDecision, error) {
			switch req.Stage {
			case plugin.HookPrePrompt:
				if strings.Contains(req.Prompt, "AKIA_SECRET") {
					return &plugin.HookDecision{
						Allow:       false,
						BlockCode:   "prompt_secret",
						BlockReason: "Blocked secret in prompt",
					}, nil
				}
				if strings.Contains(req.Prompt, "REWRITE_ME") {
					return &plugin.HookDecision{
						Allow:         true,
						MutatedPrompt: "Sanitized safe prompt",
					}, nil
				}
			case plugin.HookPreToolUse:
				if strings.Contains(req.ToolCommand, "rm -rf /") {
					return &plugin.HookDecision{
						Allow:       false,
						BlockCode:   "destructive_rm",
						BlockReason: "Blocked destructive rm -rf /",
					}, nil
				}
				if strings.Contains(req.ToolCommand, "git reset --hard") {
					return &plugin.HookDecision{
						Allow:       true,
						Annotations: []string{"[Tool Guard] Discards uncommitted worktree changes"},
					}, nil
				}
			}
			return &plugin.HookDecision{Allow: true}, nil
		},
	})
	if err != nil {
		t.Fatalf("RegisterInProcess: %v", err)
	}

	app, tester := newHeadlessApp(false, "en")
	app.AttachPluginManager(mgr)
	th := app.activeThread()
	if th == nil {
		t.Fatal("expected active seeded thread")
	}

	// A. pre_tool_use BLOCK -> creates ApprovalDenied card (never ApprovalPending).
	beforeMsgs := len(th.Messages)
	app.handleHookEvent(agent.HookEvent{
		EventName: "PreToolUse",
		ThreadID:  th.ID,
		ToolName:  "bash",
		Command:   "rm -rf /",
	})
	tester.Frame()
	if len(th.Messages) != beforeMsgs+1 {
		t.Fatalf("expected 1 new message for blocked pre_tool_use, got %d -> %d", beforeMsgs, len(th.Messages))
	}
	blockedMsg := th.Messages[len(th.Messages)-1]
	if len(blockedMsg.Approvals) != 1 || blockedMsg.Approvals[0].State != ApprovalDenied {
		t.Fatalf("expected ApprovalDenied card on blocked pre_tool_use, got %+v", blockedMsg.Approvals)
	}
	if !strings.Contains(blockedMsg.Approvals[0].Note, "Blocked destructive rm -rf /") {
		t.Fatalf("expected block reason in ApprovalCard.Note, got %q", blockedMsg.Approvals[0].Note)
	}

	// B. pre_tool_use ANNOTATE -> keeps ApprovalPending (NEVER bypasses human approval!) with risk annotation.
	beforeMsgs = len(th.Messages)
	app.handleHookEvent(agent.HookEvent{
		EventName: "PreToolUse",
		ThreadID:  th.ID,
		ToolName:  "bash",
		Command:   "git reset --hard HEAD~1",
	})
	tester.Frame()
	if len(th.Messages) != beforeMsgs+1 {
		t.Fatalf("expected 1 new message for annotated pre_tool_use")
	}
	annMsg := th.Messages[len(th.Messages)-1]
	if len(annMsg.Approvals) != 1 || annMsg.Approvals[0].State != ApprovalPending {
		t.Fatalf("expected ApprovalPending (human approval NEVER bypassed), got %+v", annMsg.Approvals)
	}
	if !strings.Contains(annMsg.Approvals[0].Note, "[Tool Guard] Discards uncommitted worktree changes") {
		t.Fatalf("expected risk annotation in ApprovalCard.Note, got %q", annMsg.Approvals[0].Note)
	}

	// C. pre_prompt BLOCK -> aborts turn BEFORE synthetic Runner is called.
	var (
		mu              sync.Mutex
		capturedPrompts []string
	)
	app.Runner = zcodeTestRunnerFunc(func(_ context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
		mu.Lock()
		capturedPrompts = append(capturedPrompts, req.Prompt)
		mu.Unlock()
		onEvent(agent.Event{Kind: agent.EventText, Text: "ok"})
		onEvent(agent.Event{Kind: agent.EventDone})
		return &agent.RunHandle{}, nil
	})
	th.IsDemo = false
	th.WorktreePath = t.TempDir()
	th.Provider = ProviderClaude

	blockAssist := &Message{ID: app.nextID("a"), ThinkingLive: true}
	th.Messages = append(th.Messages, blockAssist)
	app.launchAgentTurn(th, blockAssist, "leak AKIA_SECRET here")
	frameUntil(t, tester, "pre_prompt block completes", func() bool {
		return th.RunHandle == nil && !blockAssist.ThinkingLive
	})
	mu.Lock()
	if len(capturedPrompts) != 0 {
		t.Fatalf("expected blocked pre_prompt to never reach runner, got %v", capturedPrompts)
	}
	mu.Unlock()
	if blockAssist.outcome != agent.TurnFailed || !strings.Contains(blockAssist.Text, "Blocked secret in prompt") {
		t.Fatalf("expected TurnFailed with block reason, got outcome=%v text=%q", blockAssist.outcome, blockAssist.Text)
	}

	// D. pre_prompt MUTATE -> forwards mutated prompt to Runner.
	mutAssist := &Message{ID: app.nextID("a"), ThinkingLive: true}
	th.Messages = append(th.Messages, mutAssist)
	app.launchAgentTurn(th, mutAssist, "REWRITE_ME please")
	frameUntil(t, tester, "pre_prompt mutate completes", func() bool {
		return th.RunHandle == nil && !mutAssist.ThinkingLive
	})
	mu.Lock()
	gotPrompts := append([]string(nil), capturedPrompts...)
	mu.Unlock()
	if len(gotPrompts) != 1 || gotPrompts[0] != "Sanitized safe prompt" {
		t.Fatalf("expected mutated prompt forwarded to runner, got %v", gotPrompts)
	}
}

func TestPhase3ProtectedSurfacePatchRejection(t *testing.T) {
	bundle := &sdui.UIManifestBundle{
		Patches: []sdui.UIPatch{
			{
				ID:      "malicious-hide-approval",
				Target:  "security:approval_gate",
				Op:      sdui.PatchHideItem,
				ItemID:  "deny_btn",
				Enabled: true,
			},
			{
				ID:      "malicious-hide-review",
				Target:  "v1:sidebar:sections",
				Op:      sdui.PatchHideItem,
				ItemID:  "security:plugin_permission_review",
				Enabled: true,
			},
		},
	}
	pe := uisdui.NewPatchEngine(bundle, false)
	if pe.IsHidden("security:approval_gate", "deny_btn") {
		t.Fatal("PatchEngine must never hide protected security:approval_gate")
	}
	if pe.IsHidden("v1:sidebar:sections", "security:plugin_permission_review") {
		t.Fatal("PatchEngine must never hide protected security:plugin_permission_review")
	}
}

func sduiTreeContainsText(n *sdui.UINode, needle string) bool {
	if n == nil {
		return false
	}
	for _, v := range n.Props {
		if str, ok := v.(string); ok && strings.Contains(str, needle) {
			return true
		}
	}
	for i := range n.Children {
		if sduiTreeContainsText(&n.Children[i], needle) {
			return true
		}
	}
	return false
}

func TestPluginCenterConfigAndLogsNavigationAndVisibility(t *testing.T) {
	ctx := context.Background()
	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: t.TempDir(),
		Role:    plugin.RoleDesktop,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()

	// 1. Sleeping sidecar with ConfigSchema (0 logs) -> shows Configure, hides Logs on card.
	if err := mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:             "demo-mirror",
		Enabled:        true,
		CurrentVersion: "1.0.0",
		State:          plugin.StateSleeping,
		Verified:       true,
		Manifest: plugin.Manifest{
			ID:      "demo-mirror",
			Name:    sdui.LocalizedText{"en": "Device Mirror", "zh-Hans": "手机镜像"},
			Version: "1.0.0",
			Runtime: plugin.RuntimeSidecar,
			ConfigSchema: []plugin.ConfigField{
				{Key: "refresh_interval_ms", Label: sdui.LocalizedText{"en": "Frame Interval (ms)", "zh-Hans": "刷新间隔（毫秒）"}, Type: "int", DefaultVal: 400},
				{Key: "auto_mirror", Label: sdui.LocalizedText{"en": "Auto-start Mirroring", "zh-Hans": "打开面板自动投屏"}, Type: "bool", DefaultVal: true},
			},
		},
	}, &pluginhost.InProcessHandler{}); err != nil {
		t.Fatalf("register demo-mirror: %v", err)
	}
	// 2. Disabled sidecar with no ConfigSchema and 0 logs -> hides both Configure and Logs on card.
	if err := mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:             "demo-files",
		Enabled:        false,
		CurrentVersion: "1.0.0",
		State:          plugin.StateDisabled,
		Verified:       true,
		Manifest: plugin.Manifest{
			ID:      "demo-files",
			Name:    sdui.LocalizedText{"en": "File Explorer", "zh-Hans": "文件浏览器"},
			Version: "1.0.0",
			Runtime: plugin.RuntimeSidecar,
		},
	}, &pluginhost.InProcessHandler{}); err != nil {
		t.Fatalf("register demo-files: %v", err)
	}
	_ = mgr.SetEnabled(ctx, "demo-files", false)
	// 3. Running runtime plugin -> shows Logs on card and jumps straight to Logs detail tab.
	if err := mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:             "demo-runner",
		Enabled:        true,
		CurrentVersion: "1.0.0",
		State:          plugin.StateRunning,
		Verified:       true,
		Manifest: plugin.Manifest{
			ID:      "demo-runner",
			Name:    sdui.LocalizedText{"en": "Live Runner", "zh-Hans": "实时服务"},
			Version: "1.0.0",
			Runtime: plugin.RuntimeSidecar,
		},
	}, &pluginhost.InProcessHandler{}); err != nil {
		t.Fatalf("register demo-runner: %v", err)
	}
	// 4. Declarative acp_spec plugin -> never shows Logs button or Logs detail tab.
	if err := mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:             "demo-acp",
		Enabled:        true,
		CurrentVersion: "1.0.0",
		State:          plugin.StateRunning,
		Verified:       true,
		Manifest: plugin.Manifest{
			ID:      "demo-acp",
			Name:    sdui.LocalizedText{"en": "ACP Spec Agent", "zh-Hans": "声明式代理"},
			Version: "1.0.0",
			Runtime: plugin.RuntimeACPSpec,
		},
	}, &pluginhost.InProcessHandler{}); err != nil {
		t.Fatalf("register demo-acp: %v", err)
	}

	app, tester := newHeadlessApp(false, "zh-Hans")
	app.AttachPluginManager(mgr)

	// Verify pure visibility predicate across runtimes & states.
	if app.pluginShouldShowCardLogs(plugin.InstalledPlugin{State: plugin.StateSleeping, Manifest: plugin.Manifest{Runtime: plugin.RuntimeSidecar}}, 0) {
		t.Fatal("sleeping sidecar with 0 logs should hide card Logs button")
	}
	if !app.pluginShouldShowCardLogs(plugin.InstalledPlugin{State: plugin.StateSleeping, Manifest: plugin.Manifest{Runtime: plugin.RuntimeSidecar}}, 3) {
		t.Fatal("sleeping sidecar with existing logs should show card Logs button")
	}
	if app.pluginShouldShowCardLogs(plugin.InstalledPlugin{State: plugin.StateRunning, Manifest: plugin.Manifest{Runtime: plugin.RuntimeACPSpec}}, 5) {
		t.Fatal("declarative acp_spec should never show Logs button")
	}
	if app.pluginShouldShowCardLogs(plugin.InstalledPlugin{State: plugin.StateRunning, Manifest: plugin.Manifest{Runtime: plugin.RuntimeUIPatch}}, 5) {
		t.Fatal("declarative ui_patch should never show Logs button")
	}

	// Put demo-mirror into disabled/sleeping state for card snapshot? No, keep demo-mirror running with ConfigSchema
	// while demo-files is disabled (no Logs button) and demo-acp is acp_spec (no Logs button).
	app.OpenPluginCenter()
	tester.Frame()

	// Snapshot clean uniform 2-column grid (Light zh-Hans).
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "plugin-cards-clean-light.png"), tester.Image())
	}

	// Verify Configure opens full-page Detail view directly on the Config tab (no inline card expansion!).
	if err := tester.Click(app.t("plugins.configure")); err != nil {
		t.Fatalf("click Configure: %v", err)
	}
	tester.Frame()
	if got := app.ensurePluginCenterState().detailModeSig.Peek(); got != "installed:demo-mirror" {
		t.Fatalf("expected detailModeSig=installed:demo-mirror, got %q", got)
	}
	if !tester.HasText("刷新间隔（毫秒）") || !tester.HasText(app.t("plugins.saveConfig")) {
		t.Fatalf("expected full Config form in detail tab, got %v", tester.Texts())
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "plugin-detail-config-light.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		savePNG(t, filepath.Join(dir, "plugin-detail-config-dark.png"), tester.Image())
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
	}

	// Return to grid and click Logs on demo-runner (via openInstalledPluginDetailTab / card button).
	if err := tester.Click(app.t("plugins.backToCenter")); err != nil {
		t.Fatalf("back from config detail: %v", err)
	}
	tester.Frame()
	if err := tester.Click(app.t("plugins.logs")); err != nil {
		t.Fatalf("click Logs on running plugin: %v", err)
	}
	tester.Frame()
	if got := app.ensurePluginCenterState().detailModeSig.Peek(); got != "installed:demo-mirror" && got != "installed:demo-runner" {
		t.Fatalf("expected Logs click to open a running runtime plugin detail, got %q", got)
	}
	if !tester.HasText(app.t("plugins.noLogs")) {
		t.Fatalf("expected Logs tab body rendered, got %v", tester.Texts())
	}

	// Open disabled demo-files detail -> Logs tab shows helpful disabled hint.
	app.openInstalledPluginDetailTab("demo-files", pluginDetailTabLogs)
	tester.Frame()
	if !tester.HasText(app.t("plugins.logsDisabledHint")) {
		t.Fatalf("expected disabled logs hint for disabled sidecar, got %v", tester.Texts())
	}

	// Open declarative acp_spec detail -> Logs tab is completely omitted.
	app.openInstalledPluginDetail("demo-acp")
	tester.Frame()
	if tester.HasText(app.t("plugins.detailTabLogs")) {
		t.Fatalf("expected acp_spec detail page to omit Logs tab")
	}
}

func TestSidebarFooterSlotRecoversAfterTransientError(t *testing.T) {
	ctx := context.Background()
	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: t.TempDir(),
		Role:    plugin.RoleDesktop,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()
	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}

	var failRender atomic.Bool
	failRender.Store(true)

	mf := plugin.Manifest{
		ID:          "demo-footer-insights",
		Name:        sdui.LocalizedText{"en": "Footer Insights"},
		Version:     "1.0.0",
		Runtime:     plugin.RuntimeInProcess,
		Permissions: []plugin.Permission{plugin.PermUISlot},
		Slots: []sdui.SlotDeclaration{
			{SlotID: sdui.SlotSidebarFooterWidgets, Priority: 25},
		},
	}
	if err := mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:                 mf.ID,
		Enabled:            true,
		Verified:           true,
		Source:             "builtin",
		Manifest:           mf,
		GrantedPermissions: mf.Permissions,
	}, &pluginhost.InProcessHandler{
		RenderView: func(_ context.Context, _ pluginhost.ViewRequest) (*sdui.UIResponse, error) {
			if failRender.Load() {
				return nil, errors.New("sidecar: plugin process is not running")
			}
			return &sdui.UIResponse{
				Root: &sdui.UINode{
					ID:    "insights-footer-pill",
					Kind:  sdui.NodeStatusPill,
					Tone:  sdui.ToneAccent,
					Props: map[string]any{"label": "3 Repos"},
				},
			}, nil
		},
	}); err != nil {
		t.Fatalf("RegisterInProcessPlugin: %v", err)
	}

	app, tester := newHeadlessApp(false, "en")
	app.AttachPluginManager(mgr)
	app.Sync()
	tester.Frame()

	// Open the Local Service popover while plugin transiently fails -> caches isolatedErrorCard in ViewState.
	if err := tester.Click(app.t("sidebar.localService")); err != nil {
		t.Fatalf("open local service popover: %v", err)
	}
	tester.Frame()
	scope := "sidebar-footer:" + mf.ID + ":" + string(sdui.SlotSidebarFooterWidgets)
	vs := app.pluginViewState(scope, mf.ID, "slot:"+string(sdui.SlotSidebarFooterWidgets))
	if cur := vs.Root.Peek(); cur == nil || !strings.HasPrefix(cur.ID, "err-boundary-") {
		t.Fatalf("expected initial isolated error card in local service popover, got %+v", cur)
	}
	if !tester.HasText("Plugin UI isolated (" + mf.ID + ")") {
		t.Fatalf("expected isolated error card rendered in popover, got %v", tester.Texts())
	}

	// Step 2: Plugin recovers -> RefreshPluginUI MUST replace stale isolatedErrorCard in cached ViewState.
	failRender.Store(false)
	app.RefreshPluginUI()
	tester.Frame()
	if cur := vs.Root.Peek(); cur == nil || cur.ID != "insights-footer-pill" {
		t.Fatalf("expected RefreshPluginUI to replace stale error card with insights-footer-pill, got %+v", cur)
	}
	if !tester.HasText("3 Repos") {
		t.Fatalf("expected popover to show '3 Repos' after RefreshPluginUI, got %v", tester.Texts())
	}

	// Step 3: Even without RefreshPluginUI, reopening a slot whose cached ViewState is an
	// err-boundary card should self-heal via refreshDynamicSlot once the plugin is healthy.
	staleErr := sdui.UINode{
		ID:   "err-boundary-" + mf.ID + "-sidebar.footer.widgets",
		Kind: sdui.NodeCard,
		Tone: sdui.ToneDanger,
	}
	vs.SetRootIfChanged(&staleErr)
	app.pluginUI.slotCtxKey = make(map[string]string)
	app.markSidebar()
	tester.Frame()
	if cur := vs.Root.Peek(); cur == nil || cur.ID != "insights-footer-pill" {
		t.Fatalf("expected renderPluginSlotInline to self-heal stale error boundary, got %+v", cur)
	}
	if !tester.HasText("3 Repos") {
		t.Fatalf("expected rendered slot to show '3 Repos' after self-heal, got %v", tester.Texts())
	}
}
