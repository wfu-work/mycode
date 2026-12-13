package mycodeui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"mycode/internal/agent"
)

func TestTaskOverviewFloatingPopoverAndActions(t *testing.T) {
	wtDir := t.TempDir()
	planPath := filepath.Join(wtDir, "mycode_right_sidebar_plan.md")
	logoPath := filepath.Join(wtDir, "mycode_logo_concepts.md")
	archPath := filepath.Join(wtDir, "mycode_architecture_analysis.md")
	_ = os.WriteFile(planPath, []byte("# MyCode Right Sidebar Plan\n\nDetails here.\n"), 0o600)
	_ = os.WriteFile(logoPath, []byte("# MyCode Logo Concepts\n"), 0o600)
	_ = os.WriteFile(archPath, []byte("# MyCode Architecture Analysis\n"), 0o600)

	app, tester := newHeadlessApp(true, "zh-Hans")
	app.LocaleOverride = "zh-Hans"
	app.Repos = []Repo{{ID: "repo-1", Name: "mycode", Path: wtDir}}
	th := &Thread{
		ID:           "th-ov-1",
		RepoID:       "repo-1",
		Title:        "Mycode 工程全面分析",
		Branch:       "main",
		WorktreePath: wtDir,
		Workspace:    WorkspaceMainRepo,
		Provider:     ProviderAntigravity,
		Status:       StatusRunning,
		Files: []*DiffFile{
			{Path: "mycode_right_sidebar_plan.md", Name: "mycode_right_sidebar_plan.md", Added: 84},
			{Path: "mycode_logo_concepts.md", Name: "mycode_logo_concepts.md", Added: 42},
			{Path: "mycode_architecture_analysis.md", Name: "mycode_architecture_analysis.md", Added: 120},
			{Path: "internal/ui/task_overview.go", Name: "task_overview.go", Added: 310, Deleted: 12},
		},
		tasks: []agent.BackgroundTask{
			{ID: "task-767", Label: "Start Pixel_6 Android emulator"},
		},
		Messages: []*Message{
			{
				ID:     "m-1",
				IsUser: true,
				Text:   "好好分析 mycode 工程",
			},
			{
				ID:     "m-2",
				IsUser: false,
				Text:   "已完成架构分析与插件中心性能优化。",
				PlanSteps: []PlanStep{
					{Title: "分析核心架构与目录结构", Status: "done"},
					{Title: "实现右上角任务概览浮层", Status: "in_progress"},
					{Title: "执行全量门禁校验", Status: "pending"},
				},
				Tools: &ToolCallGroup{
					ID:    "tg-1",
					Label: "已运行 4 项工具",
					Items: []*ToolCallItem{
						{ID: "sub-1", Kind: "subagent", Summary: "MyCode Core & Desktop Analyst", Meta: "done"},
						{ID: "sub-2", Kind: "subagent", Summary: "Settings Visual QA Auditor", Meta: "done"},
						{ID: "cmd-1", Kind: "command", Summary: "Run full make gate", Running: false},
						{ID: "cmd-2", Kind: "command", Summary: "Build MyCode.app", Running: false},
					},
				},
			},
		},
	}
	app.Threads = []*Thread{th}
	app.Panes = []*ChatPane{{
		ID:        "pane-1",
		Tabs:      []*ChatTab{{ID: "tab-1", ThreadID: th.ID}},
		ActiveTab: 0,
	}}
	app.ActiveThreadID = th.ID
	app.Sync()
	tester.Frame()

	// 1. Click top-right Overview trigger button to open the floating card.
	if err := tester.Click(app.t("overview.title")); err != nil {
		t.Fatalf("click top-right Overview trigger: %v", err)
	}
	tester.Frame()
	if !app.TaskOverview.Open {
		t.Fatal("expected TaskOverview.Open true after clicking trigger")
	}
	if !tester.HasText("Start Pixel_6 Android emulator") {
		t.Fatal("expected live background task visible in floating Overview popover")
	}
	if !tester.HasText("Mycode Right Sidebar Plan") {
		t.Fatal("expected Markdown artifact visible in floating Overview popover")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(240 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "task-overview-dark-zh.png"), tester.Image())
	}

	// 2. Expand Plugins submenu inline & verify "Open Plugin Center" link appears.
	if err := tester.Click(app.t("overview.plugins")); err != nil {
		t.Fatalf("click Plugins row inside Overview: %v", err)
	}
	tester.Frame()
	if !app.TaskOverview.PluginsExpanded || !tester.HasText(app.t("overview.openPluginCenter")) {
		t.Fatal("expected Plugins inline submenu to expand with Open Plugin Center action")
	}

	// Capture Light English screenshot with Plugins expanded too.
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		app.ThemeMode = 1
		app.LocaleOverride = "en"
		app.Sync()
		tester.Frame()
		tester.Advance(240 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "task-overview-light-en.png"), tester.Image())
		app.ThemeMode = 2
		app.LocaleOverride = "zh-Hans"
		app.Sync()
		tester.Frame()
	}

	// 3. Click a Markdown artifact -> opens right-panel preview tab and closes floating popover.
	if err := tester.Click("Mycode Right Sidebar Plan"); err != nil {
		t.Fatalf("click artifact row: %v", err)
	}
	tester.Frame()
	if app.TaskOverview.Open {
		t.Fatal("expected floating Overview popover to close after opening artifact")
	}
	if !app.RightPanel.Visible {
		t.Fatal("expected right panel to open with artifact preview")
	}
	activeTab := app.activeRightPanelTab()
	if activeTab == nil || activeTab.Kind != RightPanelPreview || activeTab.FilePath != planPath {
		t.Fatalf("expected active RightPanelPreview for %s, got %+v", planPath, activeTab)
	}

	// 4. Trigger button stays accessible in the right panel header when right panel is open!
	if err := tester.Click(app.t("overview.title")); err != nil {
		t.Fatalf("re-open Overview from right-panel header trigger: %v", err)
	}
	tester.Frame()
	if !app.TaskOverview.Open {
		t.Fatal("expected TaskOverview.Open true from right-panel header trigger")
	}

	// 5. Clicking Open Plugin Center switches cleanly to standalone Plugin Center page.
	if err := tester.Click(app.t("overview.openPluginCenter")); err != nil {
		t.Fatalf("click Open Plugin Center: %v", err)
	}
	tester.Frame()
	if app.TaskOverview.Open || !app.isPluginCenterActive() {
		t.Fatalf("expected Plugin Center active and Overview closed, open=%v pc=%v", app.TaskOverview.Open, app.isPluginCenterActive())
	}
}
