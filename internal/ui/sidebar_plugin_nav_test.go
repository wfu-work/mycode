package mycodeui

import (
	"context"
	"testing"
	"time"

	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/pluginhost"

	"github.com/egoist/mygo/ui"
)

func TestSidebarNavPluginPageAppearsBelowNewChatAndHidesWhenDisabled(t *testing.T) {
	ctx := context.Background()
	app := NewApp()
	app.DisableLiveTerminal()
	app.LocaleOverride = "zh-Hans"

	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir:        t.TempDir(),
		Role:           plugin.RoleDesktop,
		TaskDispatcher: app.DispatchScheduledTask,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close(ctx) })

	mf := plugin.Manifest{
		ID:      "mycode-scheduled-tasks",
		Name:    sdui.LocalizedText{"en": "Scheduled Tasks", "zh-Hans": "定时任务"},
		Version: "1.0.2",
		Runtime: plugin.RuntimeInProcess,
		Permissions: []plugin.Permission{
			plugin.PermUISlot,
			plugin.PermCronTask,
		},
		Pages: []sdui.PageDeclaration{
			{
				ID:         "tasks",
				Route:      "tasks",
				Title:      sdui.LocalizedText{"en": "Scheduled Tasks", "zh-Hans": "定时任务"},
				Icon:       "clock",
				SidebarNav: true,
				Priority:   10,
			},
		},
	}
	if err := mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:                 mf.ID,
		CurrentVersion:     mf.Version,
		Enabled:            true,
		Verified:           true,
		State:              plugin.StateRunning,
		Source:             "official",
		Manifest:           mf,
		GrantedPermissions: mf.Permissions,
	}, &pluginhost.InProcessHandler{
		RenderView: func(_ context.Context, _ pluginhost.ViewRequest) (*sdui.UIResponse, error) {
			root := sdui.UINode{
				ID:   "sched-test-root",
				Kind: sdui.NodeText,
				Props: map[string]any{
					"text": "定时任务工作台已打开",
				},
			}
			return &sdui.UIResponse{Root: &root}, nil
		},
	}); err != nil {
		t.Fatalf("RegisterInProcessPlugin: %v", err)
	}

	app.AttachPluginManager(mgr)
	app.RefreshPluginUI()

	tester := ui.NewTester(app.View, 1280, 760)
	tester.Frame()

	newChatRect, ok := tester.Find("新对话")
	if !ok {
		t.Fatalf("missing 新对话 in sidebar; texts=%q", tester.Texts())
	}
	schedRect, ok := tester.Find("定时任务")
	if !ok {
		t.Fatalf("expected 定时任务 menu in sidebar when plugin enabled; texts=%q", tester.Texts())
	}
	centerRect, ok := tester.Find("插件中心")
	if !ok {
		t.Fatalf("missing 插件中心 in sidebar; texts=%q", tester.Texts())
	}
	if !(schedRect.Y > newChatRect.Y && schedRect.Y < centerRect.Y) {
		t.Fatalf("expected 定时任务 (Y=%.1f) directly below 新对话 (Y=%.1f) and above 插件中心 (Y=%.1f)", schedRect.Y, newChatRect.Y, centerRect.Y)
	}

	// Clicking 定时任务 opens its native plugin page tab and highlights the sidebar item.
	tester.Click("定时任务")
	tester.Frame()
	if !app.isPluginPageActive("mycode-scheduled-tasks", "tasks") {
		t.Fatalf("expected mycode-scheduled-tasks/tasks plugin tab to be active after click")
	}
	if !tester.HasText("定时任务工作台已打开") {
		t.Fatalf("expected scheduled tasks page body rendered")
	}
	// Sidebar-nav plugin pages must NOT display the chat top status/telemetry bar.
	for _, forbidden := range []string{
		app.t("quota.title"),
		app.t("overview.title"),
		app.t("tab.moreActions"),
		app.t("diff.refresh"),
	} {
		if _, found := tester.Find(forbidden); found {
			t.Fatalf("expected chat top status bar control %q hidden on Scheduled Tasks page", forbidden)
		}
	}

	// Verify top title alignment matches Plugin Center pixel-for-pixel in floating-card mode.
	schedBodyRect, ok := tester.Find("定时任务工作台已打开")
	if !ok {
		t.Fatalf("missing scheduled tasks body rect")
	}
	tester.Click("插件中心")
	tester.Frame()
	var centerHeaderRect ui.Rect
	foundHeader := false
	for _, info := range tester.AccessAll() {
		if info.Name == app.t("plugins.centerHeaderTitle") && info.Bounds.X >= 200 {
			centerHeaderRect = info.Bounds
			foundHeader = true
			break
		}
	}
	if !foundHeader {
		t.Fatalf("missing plugin center header title %q in main content pane", app.t("plugins.centerHeaderTitle"))
	}
	dy := schedBodyRect.Y - centerHeaderRect.Y
	if dy < 0 {
		dy = -dy
	}
	if dy > 1.5 {
		t.Fatalf("expected Scheduled Tasks (Y=%.1f) and Plugin Center (Y=%.1f) top title spacing to match within 1.5px", schedBodyRect.Y, centerHeaderRect.Y)
	}
	if schedBodyRect.Y < 20 || schedBodyRect.Y > 36 {
		t.Fatalf("expected balanced top spacing in floating card (20..36px), got Y=%.1f", schedBodyRect.Y)
	}
	// Leave Plugin Center before checking sidebar visibility so the plugin's
	// installed-list card title does not shadow sidebar assertions.
	app.ShowPluginCenter = false
	app.markScreen()
	tester.Frame()

	// Disabling the plugin must immediately remove 定时任务 from the sidebar.
	if err := mgr.SetEnabled(ctx, "mycode-scheduled-tasks", false); err != nil {
		t.Fatalf("SetEnabled(false): %v", err)
	}
	app.RefreshPluginUI()
	tester.Frame()
	if _, stillPresent := tester.Find("定时任务"); stillPresent {
		t.Fatalf("expected 定时任务 to disappear from sidebar when plugin is disabled")
	}

	// Re-enable and verify native TaskDispatch permission gate & desktop thread creation.
	if err := mgr.SetEnabled(ctx, "mycode-scheduled-tasks", true); err != nil {
		t.Fatalf("SetEnabled(true): %v", err)
	}
	res, err := mgr.HostCallbacks().TaskDispatch(ctx, "mycode-scheduled-tasks", plugin.TaskDispatchRequest{
		Agent:  "claude",
		Prompt: "运行定时巡检",
	})
	if err != nil {
		t.Fatalf("TaskDispatch: %v", err)
	}
	if res == nil || res.ThreadID == "" {
		t.Fatalf("expected dispatched thread ID, got %+v", res)
	}
	if _, err := mgr.HostCallbacks().TaskDispatch(ctx, "unknown-plugin", plugin.TaskDispatchRequest{Prompt: "hi"}); err == nil {
		t.Fatalf("expected unknown plugin to be denied TaskDispatch")
	}
}

func TestPureCardViewsSupportWindowDragging(t *testing.T) {
	ctx := context.Background()
	app := NewApp()
	app.DisableLiveTerminal()
	defer app.Close()
	app.LocaleOverride = "zh-Hans"
	app.FloatingCanvas = true
	app.SidebarHidden = false

	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir:        t.TempDir(),
		Role:           plugin.RoleDesktop,
		TaskDispatcher: app.DispatchScheduledTask,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close(ctx) })

	actionCh := make(chan string, 4)
	buildSchedPage := func() *sdui.UIResponse {
		root := sdui.UINode{
			ID:    "sched-root",
			Kind:  sdui.NodeColumn,
			Props: map[string]any{"gap": 16},
			Children: []sdui.UINode{
				{
					ID:    "sched-hdr",
					Kind:  sdui.NodeRow,
					Props: map[string]any{"justify": "between", "align": "center", "gap": 12, "wrap": true},
					Children: []sdui.UINode{
						{
							ID:    "sched-hdr-titles",
							Kind:  sdui.NodeColumn,
							Props: map[string]any{"grow": true, "gap": 3},
							Children: []sdui.UINode{
								{ID: "sched-hdr-title", Kind: sdui.NodeText, Props: map[string]any{"text": "定时任务", "size": 18, "weight": "semibold"}},
								{ID: "sched-hdr-sub", Kind: sdui.NodeText, Props: map[string]any{"text": "定时自动唤醒 Agent 执行任务", "size": 12, "muted": true}},
							},
						},
						{
							ID:    "sched-hdr-actions",
							Kind:  sdui.NodeRow,
							Props: map[string]any{"gap": 8, "align": "center", "fit_content": true},
							Children: []sdui.UINode{
								{ID: "sched-new-btn", Kind: sdui.NodeButton, ActionID: "new_task", Props: map[string]any{"label": "+ 新建定时任务", "variant": "primary"}},
							},
						},
					},
				},
				{
					ID:    "sched-body-card",
					Kind:  sdui.NodeCard,
					Props: map[string]any{"title": "任务列表卡片"},
					Children: []sdui.UINode{
						{ID: "sched-body-txt", Kind: sdui.NodeText, Props: map[string]any{"text": "定时任务正文区域不可误触拖动"}},
					},
				},
			},
		}
		return &sdui.UIResponse{Root: &root}
	}

	mf := plugin.Manifest{
		ID:      "mycode-scheduled-tasks",
		Name:    sdui.LocalizedText{"en": "Scheduled Tasks", "zh-Hans": "定时任务"},
		Version: "1.0.2",
		Runtime: plugin.RuntimeInProcess,
		Permissions: []plugin.Permission{
			plugin.PermUISlot,
			plugin.PermCronTask,
		},
		Pages: []sdui.PageDeclaration{
			{
				ID:         "tasks",
				Route:      "tasks",
				Title:      sdui.LocalizedText{"en": "Scheduled Tasks", "zh-Hans": "定时任务"},
				Icon:       "clock",
				SidebarNav: true,
				Priority:   10,
			},
		},
	}
	if err := mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:                 mf.ID,
		CurrentVersion:     mf.Version,
		Enabled:            true,
		Verified:           true,
		State:              plugin.StateRunning,
		Source:             "official",
		Manifest:           mf,
		GrantedPermissions: mf.Permissions,
	}, &pluginhost.InProcessHandler{
		RenderView: func(_ context.Context, _ pluginhost.ViewRequest) (*sdui.UIResponse, error) {
			return buildSchedPage(), nil
		},
		HandleEvent: func(_ context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			actionCh <- ev.ActionID
			return buildSchedPage(), nil
		},
	}); err != nil {
		t.Fatalf("RegisterInProcessPlugin: %v", err)
	}

	app.AttachPluginManager(mgr)
	app.RefreshPluginUI()

	tester := ui.NewTester(app.View, 1280, 760)
	tester.Frame()

	// 1. Open sidebar-nav pure-card page (Scheduled Tasks).
	if err := tester.Click("定时任务"); err != nil {
		t.Fatalf("click 定时任务: %v", err)
	}
	tester.Frame()

	// Top stage gutter (y=3) and seamless 24px card strip (y=18) must report DragRegionAt=true.
	for _, pt := range []ui.Point{{X: 640, Y: 3}, {X: 640, Y: 18}} {
		if !tester.DragRegionAt(pt) {
			t.Fatalf("scheduled tasks: expected DragRegionAt(%v)=true", pt)
		}
	}
	beforeDrags := tester.WindowDrags()
	tester.ClickAt(ui.Point{X: 640, Y: 18})
	if got := tester.WindowDrags(); got != beforeDrags+1 {
		t.Fatalf("scheduled tasks top card strip: WindowDrags=%d, want %d", got, beforeDrags+1)
	}

	// Empty space in the PageHeader row (between title and right button) must also drag the window.
	var titleRect ui.Rect
	foundTitle := false
	for _, info := range tester.AccessAll() {
		if info.Name == "定时任务" && info.Bounds.X >= 250 {
			titleRect = info.Bounds
			foundTitle = true
			break
		}
	}
	if !foundTitle {
		t.Fatalf("missing right-pane PageHeader title 定时任务; texts=%q", tester.Texts())
	}
	btnRect, ok := tester.Find("+ 新建定时任务")
	if !ok {
		t.Fatalf("missing PageHeader action button + 新建定时任务")
	}
	headerMid := ui.Point{X: (titleRect.X + titleRect.W + btnRect.X) / 2, Y: titleRect.Center().Y}
	beforeDrags = tester.WindowDrags()
	tester.ClickAt(headerMid)
	if got := tester.WindowDrags(); got != beforeDrags+1 {
		t.Fatalf("scheduled tasks PageHeader empty space (%v): WindowDrags=%d, want %d", headerMid, got, beforeDrags+1)
	}

	// Clicking the PageHeader action button must fire its plugin action without dragging the window.
	beforeDrags = tester.WindowDrags()
	tester.ClickAt(btnRect.Center())
	if got := tester.WindowDrags(); got != beforeDrags {
		t.Fatalf("clicking + 新建定时任务 button triggered unexpected WindowDrag: got %d, want %d", got, beforeDrags)
	}
	select {
	case act := <-actionCh:
		if act != "new_task" {
			t.Fatalf("unexpected plugin action %q, want new_task", act)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for new_task action after clicking header button")
	}

	// Clicking body content below the header must NOT drag the window.
	bodyRect, ok := tester.Find("定时任务正文区域不可误触拖动")
	if !ok {
		t.Fatalf("missing scheduled tasks body card text")
	}
	beforeDrags = tester.WindowDrags()
	tester.ClickAt(bodyRect.Center())
	if got := tester.WindowDrags(); got != beforeDrags {
		t.Fatalf("clicking scheduled tasks body text triggered unexpected WindowDrag: got %d, want %d", got, beforeDrags)
	}

	// 2. Switch to Plugin Center pure-card page.
	if err := tester.Click("插件中心"); err != nil {
		t.Fatalf("click 插件中心: %v", err)
	}
	tester.Frame()

	for _, pt := range []ui.Point{{X: 640, Y: 3}, {X: 640, Y: 18}} {
		if !tester.DragRegionAt(pt) {
			t.Fatalf("plugin center: expected DragRegionAt(%v)=true", pt)
		}
	}
	beforeDrags = tester.WindowDrags()
	tester.ClickAt(ui.Point{X: 640, Y: 18})
	if got := tester.WindowDrags(); got != beforeDrags+1 {
		t.Fatalf("plugin center top card strip: WindowDrags=%d, want %d", got, beforeDrags+1)
	}

	var pcTitleRect ui.Rect
	foundPCTitle := false
	for _, info := range tester.AccessAll() {
		if info.Name == app.t("plugins.centerHeaderTitle") && info.Bounds.X >= 250 {
			pcTitleRect = info.Bounds
			foundPCTitle = true
			break
		}
	}
	if !foundPCTitle {
		t.Fatalf("missing Plugin Center hero header %q", app.t("plugins.centerHeaderTitle"))
	}
	refreshRect, ok := tester.Find(app.t("plugins.refresh"))
	if !ok {
		t.Fatalf("missing Plugin Center refresh button %q", app.t("plugins.refresh"))
	}
	rightAnchorX := refreshRect.X
	if guideRect, ok := tester.Find(app.t("plugins.devGuideEntry")); ok && guideRect.X < rightAnchorX {
		rightAnchorX = guideRect.X
	}
	pcHeaderMid := ui.Point{X: (pcTitleRect.X + pcTitleRect.W + rightAnchorX) / 2, Y: pcTitleRect.Center().Y}
	beforeDrags = tester.WindowDrags()
	tester.ClickAt(pcHeaderMid)
	if got := tester.WindowDrags(); got != beforeDrags+1 {
		t.Fatalf("plugin center hero header empty space (%v): WindowDrags=%d, want %d", pcHeaderMid, got, beforeDrags+1)
	}

	// Clicking Refresh button inside the Plugin Center header must NOT trigger a window drag.
	beforeDrags = tester.WindowDrags()
	tester.ClickAt(refreshRect.Center())
	if got := tester.WindowDrags(); got != beforeDrags {
		t.Fatalf("clicking Plugin Center refresh button triggered unexpected WindowDrag: got %d, want %d", got, beforeDrags)
	}

	// Clicking lower body content in Plugin Center must NOT drag the window.
	beforeDrags = tester.WindowDrags()
	tester.ClickAt(ui.Point{X: 640, Y: 300})
	if got := tester.WindowDrags(); got != beforeDrags {
		t.Fatalf("clicking Plugin Center body triggered unexpected WindowDrag: got %d, want %d", got, beforeDrags)
	}

	// 3. Switch directly from Plugin Center to Workflow pure-card page via sidebar.
	if err := tester.Click(app.t("workflow.title")); err != nil {
		t.Fatalf("click %s in sidebar: %v", app.t("workflow.title"), err)
	}
	tester.Frame()
	if !app.isWorkflowPageActive() || app.isPluginCenterActive() {
		t.Fatalf("expected workflow pure-card page active and Plugin Center inactive")
	}

	// Verify top title alignment matches Plugin Center pixel-for-pixel in floating-card mode.
	var wfTitleRect ui.Rect
	foundWFTitle := false
	for _, info := range tester.AccessAll() {
		if info.Name == app.t("workflow.title") && info.Bounds.X >= 250 {
			wfTitleRect = info.Bounds
			foundWFTitle = true
			break
		}
	}
	if !foundWFTitle {
		t.Fatalf("missing Workflow pure-card hero header %q", app.t("workflow.title"))
	}
	dy := wfTitleRect.Y - pcTitleRect.Y
	if dy < 0 {
		dy = -dy
	}
	if dy > 1.5 {
		t.Fatalf("expected Workflow hero title (Y=%.1f) to align with Plugin Center (Y=%.1f) within 1.5px", wfTitleRect.Y, pcTitleRect.Y)
	}

	for _, pt := range []ui.Point{{X: 640, Y: 3}, {X: 640, Y: 18}} {
		if !tester.DragRegionAt(pt) {
			t.Fatalf("workflow page: expected DragRegionAt(%v)=true", pt)
		}
	}
	beforeDrags = tester.WindowDrags()
	tester.ClickAt(ui.Point{X: 640, Y: 18})
	if got := tester.WindowDrags(); got != beforeDrags+1 {
		t.Fatalf("workflow page top card strip: WindowDrags=%d, want %d", got, beforeDrags+1)
	}

	tplBtnRect, ok := tester.Find(app.t("workflow.templates"))
	if !ok {
		t.Fatalf("missing Workflow header button %q", app.t("workflow.templates"))
	}
	wfHeaderMid := ui.Point{X: (wfTitleRect.X + wfTitleRect.W + tplBtnRect.X) / 2, Y: wfTitleRect.Center().Y}
	beforeDrags = tester.WindowDrags()
	tester.ClickAt(wfHeaderMid)
	if got := tester.WindowDrags(); got != beforeDrags+1 {
		t.Fatalf("workflow hero header empty space (%v): WindowDrags=%d, want %d", wfHeaderMid, got, beforeDrags+1)
	}

	// Clicking Templates header button switches to templates view without triggering a window drag.
	beforeDrags = tester.WindowDrags()
	tester.ClickAt(tplBtnRect.Center())
	tester.Frame()
	if got := tester.WindowDrags(); got != beforeDrags {
		t.Fatalf("clicking Workflow templates button triggered unexpected WindowDrag: got %d, want %d", got, beforeDrags)
	}
	if !app.workflows.library.manage {
		t.Fatalf("expected Workflow templates subview active after clicking header button")
	}

	// Clicking lower body content in Workflow page must NOT drag the window.
	beforeDrags = tester.WindowDrags()
	tester.ClickAt(ui.Point{X: 640, Y: 300})
	if got := tester.WindowDrags(); got != beforeDrags {
		t.Fatalf("clicking Workflow body triggered unexpected WindowDrag: got %d, want %d", got, beforeDrags)
	}

	// Sidebar remains live (not dimmed/blocked by a modal) so switching straight to Plugin Center works.
	if err := tester.Click("插件中心"); err != nil {
		t.Fatalf("switch from Workflow page to 插件中心 via sidebar: %v", err)
	}
	tester.Frame()
	if !app.isPluginCenterActive() || app.isWorkflowPageActive() {
		t.Fatalf("expected Plugin Center active and Workflow page closed after sidebar switch")
	}
}
