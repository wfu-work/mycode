package mycodeui

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/pluginhost"

	"github.com/egoist/mygo/ui"
)

func TestTopBarOverflowMenuActionsAndSplit(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	defer app.Close()

	th := app.activeThread()
	if th == nil {
		t.Fatalf("expected active thread")
	}
	th.Messages = []*Message{
		{ID: "u1", IsUser: true, Text: "Hello topbar menu"},
		{ID: "a1", Text: "Ready to split and fork"},
	}
	app.Sync()
	tester.Frame()

	// Standalone split button must be gone; three-dot button must sit left of Task Overview.
	if _, ok := tester.Find(app.t("tab.splitChatLabel")); ok {
		t.Fatalf("expected standalone split button removed from top bar")
	}
	moreBounds, ok := tester.Find(app.t("topbar.moreActions"))
	if !ok {
		t.Fatalf("expected top-bar more actions button (⋮)")
	}
	if ovBounds, ok := tester.Find(app.t("overview.title")); ok && moreBounds.X >= ovBounds.X {
		t.Fatalf("expected more menu button left of overview trigger (moreX=%.1f, ovX=%.1f)", moreBounds.X, ovBounds.X)
	}

	click := func(label string) {
		t.Helper()
		if err := tester.Click(label); err != nil {
			t.Fatalf("click %q: %v", label, err)
		}
		tester.Frame()
	}

	// Open menu and verify top-level groups exist.
	click(app.t("topbar.moreActions"))
	if !app.TopBarMenu.Open {
		t.Fatalf("expected TopBarMenu open after clicking ⋮")
	}
	for _, key := range []string{"topbar.rename", "topbar.pin", "menu.markUnread", "topbar.closeChat", "topbar.remoteControl", "topbar.split", "topbar.copy", "topbar.derive", "topbar.plugins"} {
		if _, found := tester.Find(app.t(key)); !found {
			t.Fatalf("expected menu item %q (%s) rendered", key, app.t(key))
		}
	}

	// Pinning updates thread pinned state and closes the menu.
	click(app.t("topbar.pin"))
	if !th.Pinned {
		t.Fatalf("expected active thread pinned after clicking topbar.pin")
	}
	if app.TopBarMenu.Open {
		t.Fatalf("expected TopBarMenu closed after action")
	}

	// Re-open -> Unpin label is shown; Esc closes menu cleanly.
	click(app.t("topbar.moreActions"))
	if _, found := tester.Find(app.t("topbar.unpin")); !found {
		t.Fatalf("expected topbar.unpin after pinning thread")
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if app.TopBarMenu.Open {
		t.Fatalf("expected Esc to close TopBarMenu")
	}

	// Split right & split down from cascading Split submenu.
	click(app.t("topbar.moreActions"))
	click(app.t("topbar.split"))
	splitSub, ok := tester.Find(app.t("topbar.splitRight"))
	if !ok {
		t.Fatalf("expected split submenu item topbar.splitRight")
	}
	menuItemBounds, _ := tester.Find(app.t("topbar.split"))
	if splitSub.X >= menuItemBounds.X {
		t.Fatalf("expected cascading submenu to open to the left of main menu (subX=%.1f, menuX=%.1f)", splitSub.X, menuItemBounds.X)
	}
	click(app.t("topbar.splitRight"))
	if len(app.Panes) != 2 {
		t.Fatalf("expected 2 panes after split right, got %d", len(app.Panes))
	}

	click(app.t("topbar.moreActions"))
	click(app.t("topbar.split"))
	click(app.t("topbar.splitDown"))
	if len(app.Panes) != 3 {
		t.Fatalf("expected 3 panes after split down, got %d", len(app.Panes))
	}

	// Close split appears when >1 pane and merges active pane back.
	click(app.t("topbar.moreActions"))
	click(app.t("topbar.split"))
	click(app.t("tab.closeSplitLabel"))
	if len(app.Panes) != 2 {
		t.Fatalf("expected 2 panes after closing split, got %d", len(app.Panes))
	}

	// Replace with new item swaps current tab to a fresh blank tab.
	click(app.t("topbar.moreActions"))
	click(app.t("topbar.split"))
	click(app.t("topbar.replaceWithNew"))
	if tab := app.activeTab(); tab == nil || tab.ThreadID != "" {
		t.Fatalf("expected blank tab after replaceWithNew, got %+v", tab)
	}

	// Mutual exclusion: opening TaskOverview closes TopBarMenu.
	click(app.t("topbar.moreActions"))
	if !app.TopBarMenu.Open {
		t.Fatalf("expected TopBarMenu open")
	}
	app.ToggleTaskOverview()
	tester.Frame()
	if app.TopBarMenu.Open {
		t.Fatalf("expected TopBarMenu closed when TaskOverview opens")
	}
	app.CloseTaskOverview()
	tester.Frame()
}

func TestTopBarOverflowMenuCopyDeriveAndInstalledPlugins(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	defer app.Close()

	// Seed active thread with messages so Fork is available and repo metadata is present.
	th := app.activeThread()
	if th == nil {
		t.Fatalf("expected active thread")
	}
	if len(app.Repos) > 0 {
		th.RepoID = app.Repos[0].ID
		th.Workspace = WorkspaceMainRepo
	}
	th.Messages = []*Message{
		{ID: "u1", IsUser: true, Text: "Analyze architecture"},
		{ID: "a1", Text: "Here is the analysis"},
	}

	// Wire a real pluginhost.Manager with enabled page, enabled inspector, and disabled plugins.
	ctx := context.Background()
	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: t.TempDir(),
		Role:    plugin.RoleDesktop,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()

	reg := func(pl plugin.InstalledPlugin) {
		t.Helper()
		if err := mgr.RegisterInProcessPlugin(ctx, pl, &pluginhost.InProcessHandler{
			RenderView: func(_ context.Context, _ pluginhost.ViewRequest) (*sdui.UIResponse, error) {
				return &sdui.UIResponse{Root: &sdui.UINode{ID: "root", Kind: sdui.NodeColumn}}, nil
			},
		}); err != nil {
			t.Fatalf("register %s: %v", pl.ID, err)
		}
	}
	reg(plugin.InstalledPlugin{
		ID:             "demo-disabled",
		CurrentVersion: "1.0.0",
		Enabled:        false,
		Verified:       true,
		State:          plugin.StateDisabled,
		Source:         "builtin",
		Manifest: plugin.Manifest{
			ID:      "demo-disabled",
			Version: "1.0.0",
			Name:    sdui.LocalizedText{"zh-Hans": "已停用插件", "en": "Disabled Plugin"},
			Runtime: plugin.RuntimeInProcess,
		},
	})
	reg(plugin.InstalledPlugin{
		ID:                 "demo-page",
		CurrentVersion:     "1.0.0",
		Enabled:            true,
		Verified:           true,
		State:              plugin.StateRunning,
		Source:             "builtin",
		GrantedPermissions: []plugin.Permission{plugin.PermUISlot},
		Manifest: plugin.Manifest{
			ID:          "demo-page",
			Version:     "1.0.0",
			Name:        sdui.LocalizedText{"zh-Hans": "定时任务测试", "en": "Demo Page"},
			Runtime:     plugin.RuntimeInProcess,
			Permissions: []plugin.Permission{plugin.PermUISlot},
			Pages: []sdui.PageDeclaration{
				{ID: "tasks", Route: "tasks", Title: sdui.LocalizedText{"zh-Hans": "定时任务测试"}},
			},
		},
	})
	reg(plugin.InstalledPlugin{
		ID:                 "demo-inspector",
		CurrentVersion:     "1.0.0",
		Enabled:            true,
		Verified:           true,
		State:              plugin.StateSleeping,
		Source:             "builtin",
		GrantedPermissions: []plugin.Permission{plugin.PermUISlot},
		Manifest: plugin.Manifest{
			ID:          "demo-inspector",
			Version:     "1.0.0",
			Name:        sdui.LocalizedText{"zh-Hans": "检视器插件", "en": "Inspector Plugin"},
			Runtime:     plugin.RuntimeInProcess,
			Permissions: []plugin.Permission{plugin.PermUISlot},
			InspectorPanels: []sdui.InspectorPanelDeclaration{
				{ID: "panel1", Title: sdui.LocalizedText{"zh-Hans": "检视面板"}},
			},
		},
	})
	app.Plugins = mgr
	app.RefreshPluginUI()
	app.Sync()
	tester.Frame()

	click := func(label string) {
		t.Helper()
		if err := tester.Click(label); err != nil {
			t.Fatalf("click %q: %v", label, err)
		}
		tester.Frame()
	}

	// Copy submenu exposes conversation name, ID, and project name/path.
	click(app.t("topbar.moreActions"))
	click(app.t("topbar.copy"))
	for _, key := range []string{"topbar.copyTitle", "topbar.copyID", "topbar.copyProjectName", "topbar.copyProjectPath"} {
		if _, found := tester.Find(app.t(key)); !found {
			t.Fatalf("expected copy submenu item %q (%s)", key, app.t(key))
		}
	}
	click(app.t("topbar.copyID"))
	if app.TopBarMenu.Open {
		t.Fatalf("expected menu closed after copyID")
	}

	// Derive submenu exposes Fork and Handoff; Fork creates a new thread tab.
	beforeThreads := len(app.Threads)
	click(app.t("topbar.moreActions"))
	click(app.t("topbar.derive"))
	if _, found := tester.Find(app.t("topbar.handoffConversation")); !found {
		t.Fatalf("expected handoff item in derive submenu")
	}
	click(app.t("topbar.forkConversation"))
	if len(app.Threads) != beforeThreads+1 {
		t.Fatalf("expected forked thread created (%d -> %d)", beforeThreads, len(app.Threads))
	}

	// Plugins submenu lists all installed plugins (enabled sorted before disabled) + Plugin Center link.
	click(app.t("topbar.moreActions"))
	click(app.t("topbar.plugins"))
	pageBounds, okPage := tester.Find("定时任务测试")
	inspBounds, okInsp := tester.Find("检视器插件")
	disBounds, okDis := tester.Find("已停用插件")
	if !okPage || !okInsp || !okDis {
		t.Fatalf("expected all installed plugins listed (page=%v, insp=%v, dis=%v)", okPage, okInsp, okDis)
	}
	if disBounds.Y <= pageBounds.Y || disBounds.Y <= inspBounds.Y {
		t.Fatalf("expected enabled plugins sorted above disabled plugin (pageY=%.1f, inspY=%.1f, disY=%.1f)", pageBounds.Y, inspBounds.Y, disBounds.Y)
	}
	if _, ok := tester.Find(app.t("overview.openPluginCenter")); !ok {
		t.Fatalf("expected Open Plugin Center entry at bottom of plugins submenu")
	}

	// Clicking an enabled page plugin opens its plugin tab.
	click("定时任务测试")
	if tab := app.activeTab(); tab == nil || !tab.isPluginTab() || tab.PluginID != "demo-page" || tab.PluginRoute != "tasks" {
		t.Fatalf("expected demo-page plugin tab active, got %+v", tab)
	}

	// Clicking an enabled inspector-only plugin opens its right-panel inspector.
	click(app.t("topbar.moreActions"))
	click(app.t("topbar.plugins"))
	click("检视器插件")
	if !app.RightPanel.Visible || app.pluginUI.activeInspectorKey != inspectorPanelKey("demo-inspector", "panel1") {
		t.Fatalf("expected inspector %q active, got visible=%v key=%q", inspectorPanelKey("demo-inspector", "panel1"), app.RightPanel.Visible, app.pluginUI.activeInspectorKey)
	}

	// Clicking a disabled plugin jumps straight to Plugin Center detail view for that plugin.
	click(app.t("topbar.moreActions"))
	click(app.t("topbar.plugins"))
	click("已停用插件")
	if !app.ShowPluginCenter {
		t.Fatalf("expected Plugin Center opened for disabled plugin")
	}
	if got := app.ensurePluginCenterState().detailModeSig.Peek(); got != "installed:demo-disabled" {
		t.Fatalf("expected detail mode installed:demo-disabled, got %q", got)
	}
}

func TestThreadSubheaderScrollShadow(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	defer app.Close()

	th := app.activeThread()
	tab := app.activeTab()
	if th == nil || tab == nil {
		t.Fatalf("expected active thread and tab")
	}
	msgs := make([]*Message, 0, 24)
	for i := 0; i < 12; i++ {
		msgs = append(msgs,
			&Message{ID: fmt.Sprintf("u%d", i), IsUser: true, Text: fmt.Sprintf("Question %d", i)},
			&Message{ID: fmt.Sprintf("a%d", i), Text: strings.Repeat("Long response line for scroll shadow verification.\n", 4)},
		)
	}
	th.Messages = msgs
	th.Status = StatusReady
	app.Sync()
	tester.Frame()

	// Find subheader bottom edge via the unique "TUI" segment button inside renderThreadSubheader.
	tuiBtn, ok := tester.Find(app.t("chat.modeTUI"))
	if !ok {
		t.Fatalf("expected subheader modeTUI button")
	}
	// Subheader has Height(36) centered vertically around the 28px segmented control;
	// sample empty canvas x left of the right-aligned segmented control.
	subCenterY := int(tuiBtn.Y + tuiBtn.H/2)
	subBottom := subCenterY + 18
	sampleX := int(tuiBtn.X) - 120

	// Scroll to top -> no shadow (pure white background 255).
	tab.chatScroll().ScrollTo(0, 0)
	tester.Advance(300 * time.Millisecond)
	imgTop := tester.Image()
	atTop := imgTop.RGBAAt(sampleX, subBottom+2)
	aboveSubTop := imgTop.RGBAAt(sampleX, subBottom-36-2)

	// Scroll down past threshold -> soft shadow feathers smoothly below subheader without any hard border.
	tab.chatScroll().ScrollTo(0, 180)
	tester.Advance(300 * time.Millisecond)
	imgScrolled := tester.Image()
	aboveSub := imgScrolled.RGBAAt(sampleX, subBottom-36-2)
	near := imgScrolled.RGBAAt(sampleX, subBottom+2)
	far := imgScrolled.RGBAAt(sampleX, subBottom+9)
	t.Logf("subBottom=%d sampleX=%d topR=%d aboveSubTop=%+v aboveSub=%+v scrolled=[+2:%d +9:%d]", subBottom, sampleX, atTop.R, aboveSubTop, aboveSub, near.R, far.R)
	if atTop.R < 254 {
		t.Fatalf("expected clean white below subheader at scroll top, got rgba=%+v", atTop)
	}
	if aboveSub != aboveSubTop {
		t.Fatalf("expected no upward shadow bleed onto tabBar, got aboveSub=%+v want=%+v", aboveSub, aboveSubTop)
	}
	if near.R >= atTop.R {
		t.Fatalf("expected soft shadow below subheader when scrolled (topR=%d, nearR=%d, farR=%d)", atTop.R, near.R, far.R)
	}
	if near.R < 244 {
		t.Fatalf("expected whisper-light soft shadow, got nearR=%d", near.R)
	}
	if far.R <= near.R {
		t.Fatalf("expected shadow to feather smoothly downward (nearR=%d, farR=%d)", near.R, far.R)
	}
}
