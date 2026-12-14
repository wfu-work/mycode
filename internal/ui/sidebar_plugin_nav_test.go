package mycodeui

import (
	"context"
	"testing"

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
