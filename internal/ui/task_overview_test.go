package mycodeui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"mycode/internal/agent"
)

func TestTaskOverviewFloatingPopoverAndActions(t *testing.T) {
	homeDir := t.TempDir()
	t.Setenv("MYCODE_HOME", t.TempDir())
	t.Setenv("HOME", homeDir)
	overviewProviderExtCache.mu.Lock()
	overviewProviderExtCache.entries = make(map[string]cachedProviderExtEntry)
	overviewProviderExtCache.mu.Unlock()

	// Seed isolated Antigravity plugin, skill, and MCP server fixtures under temp HOME.
	agyPlugDir := filepath.Join(homeDir, ".gemini", "config", "plugins", "agy-fast")
	_ = os.MkdirAll(agyPlugDir, 0o755)
	_ = os.WriteFile(filepath.Join(agyPlugDir, "plugin.json"), []byte(`{"name":"agy-fast","displayName":"agy-fast","version":"0.3.4"}`), 0o600)
	_ = os.WriteFile(filepath.Join(agyPlugDir, "mcp_config.json"), []byte(`{"mcpServers":{"agy-fast-mcp":{"command":"node"}}}`), 0o600)

	skillDir := filepath.Join(homeDir, ".agents", "skills", "hyperframes")
	_ = os.MkdirAll(skillDir, 0o755)
	skillPath := filepath.Join(skillDir, "SKILL.md")
	_ = os.WriteFile(skillPath, []byte("# HyperFrames Skill\n"), 0o600)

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
		AvailableCommands: []agent.SlashCommand{
			{Name: "review-pr", Description: "Review current pull request"},
		},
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
					Label: "已运行 6 项工具",
					Items: []*ToolCallItem{
						{ID: "sub-1", Kind: "subagent", Summary: "MyCode Core & Desktop Analyst", Meta: "done"},
						{ID: "sub-2", Kind: "subagent", Summary: "Settings Visual QA Auditor", Meta: "done"},
						{ID: "cmd-1", Kind: "command", Summary: "Run full make gate", Running: false},
						{ID: "cmd-2", Kind: "command", Summary: "Build MyCode.app", Running: false},
						{ID: "mcp-1", Kind: "mcp", Action: agent.ToolActionMCP, Target: "mcp_context7_context7_query-docs"},
						{ID: "mcp-2", Kind: "mcp", Action: agent.ToolActionMCP, Target: "mcp_context7_context7_query-docs"},
						{ID: "sk-1", Kind: "file", Action: agent.ToolActionRead, Target: skillPath},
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

	if !tester.HasText(app.t("overview.diagnostics")) {
		t.Fatal("missing diagnostics")
	}
	if err := tester.Click(app.t("overview.memory")); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !tester.HasText(app.t("overview.memoryHint")) {
		t.Fatal("missing editor")
	}
	app.TaskOverview.memoryDraft.Set("运行测试后再交接")
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		for _, mode := range []int{1, 2} {
			app.ThemeMode = mode
			app.Sync()
			tester.Frame()
			tester.Advance(300 * time.Millisecond)
			tester.Frame()
			savePNG(t, filepath.Join(dir, []string{"", "overview-light.png", "overview-dark.png"}[mode]), tester.Image())
		}
	}
	if err := tester.Click(app.t("overview.memory")); err != nil {
		t.Fatal(err)
	}
	tester.Frame()

	// 2. Expand session AI Skills & Plugins submenu -> shows invoked MCP/Skills + provider AI plugins/skills/MCP,
	//    and must NOT show system Plugin Center entries ("打开插件中心").
	if err := tester.Click(app.t("overview.plugins")); err != nil {
		t.Fatalf("click Skills & Plugins row inside Overview: %v", err)
	}
	tester.Frame()
	if !app.TaskOverview.PluginsExpanded {
		t.Fatal("expected Skills & Plugins inline submenu to expand")
	}
	if tester.HasText(app.t("overview.openPluginCenter")) {
		t.Fatal("Task Overview must NOT display system Plugin Center entry")
	}
	for _, want := range []string{"context7 · query-docs", "hyperframes", "agy-fast", "review-pr", "agy-fast-mcp"} {
		if !tester.HasText(want) {
			t.Fatalf("expected AI session extension %q visible in Overview submenu, got texts: %v", want, tester.Texts())
		}
	}

	// 3. Clicking a session slash-command skill inserts it into the composer and closes Overview.
	if err := tester.Click("review-pr"); err != nil {
		t.Fatalf("click session skill review-pr: %v", err)
	}
	tester.Frame()
	if app.TaskOverview.Open {
		t.Fatal("expected Overview closed after clicking session skill")
	}
	if got := app.activeTab().ComposerInput; got != "/review-pr " {
		t.Fatalf("expected composer filled with '/review-pr ', got %q", got)
	}

	// 4. Reopen Overview, collapse Skills & Plugins, then click a Markdown artifact -> opens right-panel preview.
	if err := tester.Click(app.t("overview.title")); err != nil {
		t.Fatalf("re-open Overview: %v", err)
	}
	tester.Frame()
	if err := tester.Click(app.t("overview.plugins")); err != nil {
		t.Fatalf("collapse Skills & Plugins submenu: %v", err)
	}
	tester.Frame()
	if app.TaskOverview.PluginsExpanded {
		t.Fatal("expected Skills & Plugins submenu collapsed")
	}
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

	// 5. Trigger button stays accessible in the right panel header when right panel is open!
	if err := tester.Click(app.t("overview.title")); err != nil {
		t.Fatalf("re-open Overview from right-panel header trigger: %v", err)
	}
	tester.Frame()
	if !app.TaskOverview.Open {
		t.Fatal("expected TaskOverview.Open true from right-panel header trigger")
	}
}

func TestDiscoverProviderAIExtensionsClaudeAndCodex(t *testing.T) {
	home := t.TempDir()
	wt := t.TempDir()

	// Claude plugins (one enabled, one disabled), MCP server, and project .mcp.json.
	claudePlugDir := filepath.Join(home, ".claude", "plugins")
	_ = os.MkdirAll(claudePlugDir, 0o755)
	_ = os.WriteFile(filepath.Join(home, ".claude", "settings.json"), []byte(`{"enabledPlugins":{"disabled-plug@official":false}}`), 0o600)
	_ = os.WriteFile(filepath.Join(claudePlugDir, "installed_plugins.json"), []byte(`{"version":2,"plugins":{"rust-analyzer@official":[{"version":"1.0.0"}],"disabled-plug@official":[{"version":"0.1.0"}]}}`), 0o600)
	_ = os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{"mcpServers":{"claude-mem":{"command":"npx"}}}`), 0o600)
	_ = os.WriteFile(filepath.Join(wt, ".mcp.json"), []byte(`{"mcpServers":{"proj-db":{"command":"uvx"}}}`), 0o600)

	cPlugs, _, cMCPs := discoverProviderAIExtensions(home, ProviderClaude, wt)
	if len(cPlugs) != 1 || cPlugs[0].Name != "rust-analyzer" {
		t.Fatalf("expected only enabled Claude plugin rust-analyzer, got %+v", cPlugs)
	}
	if len(cMCPs) != 2 {
		t.Fatalf("expected 2 Claude+project MCP servers, got %+v", cMCPs)
	}

	// Codex skills + config.toml [mcp_servers.*] (skipping sub-tables like .env).
	codexSkillDir := filepath.Join(home, ".codex", "skills", "playwright")
	_ = os.MkdirAll(codexSkillDir, 0o755)
	_ = os.WriteFile(filepath.Join(codexSkillDir, "SKILL.md"), []byte("# Playwright"), 0o600)
	_ = os.WriteFile(filepath.Join(home, ".codex", "config.toml"), []byte("[mcp_servers.aosplab]\ncommand = \"aosplab\"\n[mcp_servers.aosplab.env]\nFOO = \"bar\"\n[mcp_servers.termax]\ncommand = \"termax\"\n"), 0o600)

	_, xSkills, xMCPs := discoverProviderAIExtensions(home, ProviderCodex, wt)
	if len(xSkills) != 1 || xSkills[0].Name != "playwright" {
		t.Fatalf("expected Codex skill playwright, got %+v", xSkills)
	}
	if len(xMCPs) != 3 { // aosplab + termax + proj-db
		t.Fatalf("expected 3 Codex+project MCP servers (excluding .env sub-table), got %+v", xMCPs)
	}
}
