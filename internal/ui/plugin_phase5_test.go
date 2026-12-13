package mycodeui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/pluginhost"
)

func TestPhase5ComposerMentionsStructuredToolCardsAndEcosystemViews(t *testing.T) {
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

	trackerMf := plugin.Manifest{
		ID:          "mycode-linear-tracker",
		Name:        sdui.LocalizedText{"en": "Linear Tracker"},
		Version:     "1.0.0",
		Runtime:     plugin.RuntimeInProcess,
		Permissions: []plugin.Permission{plugin.PermComposerExt, plugin.PermUISlot},
		InspectorPanels: []sdui.InspectorPanelDeclaration{
			{ID: "issues", Title: sdui.LocalizedText{"en": "Issues"}, Priority: 10},
		},
		MentionSources: []plugin.MentionProviderSpec{
			{Prefix: "issue", Title: sdui.LocalizedText{"en": "Issues"}},
			{Prefix: "pr", Title: sdui.LocalizedText{"en": "PRs"}},
		},
		ToolRenderers: []plugin.ToolRendererSpec{
			{ID: "test-report", ToolNames: []string{"bash", "go test"}, Priority: 10},
		},
		ComposerCmds: []plugin.ComposerCommandSpec{
			{Name: "mcp", Description: sdui.LocalizedText{"en": "Open MCP Hub"}},
		},
		Pages: []sdui.PageDeclaration{
			{ID: "hub", Route: "hub", Title: sdui.LocalizedText{"en": "MCP Hub"}, Priority: 10},
		},
	}

	err = mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:                 trackerMf.ID,
		Enabled:            true,
		Verified:           true,
		Source:             "official",
		Manifest:           trackerMf,
		GrantedPermissions: trackerMf.Permissions,
	}, &pluginhost.InProcessHandler{
		SearchMentions: func(_ context.Context, req plugin.MentionSearchRequest) ([]plugin.MentionItem, error) {
			if req.Prefix == "" || req.Prefix == "issue" {
				return []plugin.MentionItem{
					{
						ID:              "ENG-142",
						Prefix:          "issue",
						Token:           "issue:ENG-142",
						Label:           "Fix concurrent JWT refresh race condition",
						Subtitle:        "High · alice",
						Badge:           "In Progress",
						ContextMarkdown: "### [ENG-142] Fix concurrent JWT refresh race condition\nCoalesce refresh calls behind a single-flight mutex.",
					},
				}, nil
			}
			return nil, nil
		},
		RenderToolOutput: func(_ context.Context, req plugin.ToolOutputRenderRequest) (*plugin.ToolOutputRenderResponse, error) {
			if !strings.Contains(req.Output, "--- PASS:") {
				return &plugin.ToolOutputRenderResponse{Handled: false}, nil
			}
			return &plugin.ToolOutputRenderResponse{
				Handled: true,
				Title:   "Test Report",
				Root: &sdui.UINode{
					ID:    "tr-root",
					Kind:  sdui.NodeColumn,
					Props: map[string]any{"gap": 8},
					Children: []sdui.UINode{
						{
							ID:    "tr-kpis",
							Kind:  sdui.NodeGrid,
							Props: map[string]any{"columns": 3, "gap": 8},
							Children: []sdui.UINode{
								{ID: "tr-p", Kind: sdui.NodeKpiMetric, Tone: sdui.ToneSuccess, Props: map[string]any{"label": "Passed", "value": "12"}},
								{ID: "tr-f", Kind: sdui.NodeKpiMetric, Tone: sdui.ToneDanger, Props: map[string]any{"label": "Failed", "value": "1"}},
								{ID: "tr-s", Kind: sdui.NodeKpiMetric, Tone: sdui.ToneNeutral, Props: map[string]any{"label": "Skipped", "value": "0"}},
							},
						},
						{ID: "tr-prog", Kind: sdui.NodeProgress, Tone: sdui.ToneWarning, Props: map[string]any{"label": "Pass Rate (12/13)", "value": 92.3}},
						{
							ID:   "tr-tbl",
							Kind: sdui.NodeDataTable,
							Props: map[string]any{
								"columns": []string{"Test", "Status", "Duration"},
								"rows": [][]string{
									{"TestJWTPass", "PASS", "0.01s"},
									{"TestJWTRace", "FAIL", "0.03s"},
								},
							},
						},
					},
				},
			}, nil
		},
		RenderView: func(_ context.Context, req pluginhost.ViewRequest) (*sdui.UIResponse, error) {
			return &sdui.UIResponse{
				Root: &sdui.UINode{
					ID:    "hub-card",
					Kind:  sdui.NodeCard,
					Props: map[string]any{"title": "MCP Server Hub", "subtitle": "2 local MCP servers ready"},
				},
			}, nil
		},
		InvokeComposerCmd: func(_ context.Context, req plugin.ComposerCommandInvokeRequest) (*plugin.ComposerCommandInvokeResponse, error) {
			if req.Name == "mcp" {
				return &plugin.ComposerCommandInvokeResponse{
					Handled:       true,
					OpenPluginTab: &sdui.PluginTabTarget{PluginID: trackerMf.ID, Route: "hub"},
				}, nil
			}
			return &plugin.ComposerCommandInvokeResponse{}, nil
		},
	})
	if err != nil {
		t.Fatalf("RegisterInProcessPlugin: %v", err)
	}

	app, tester := newHeadlessApp(false, "en")
	app.AttachPluginManager(mgr)
	tab := app.activeTab()
	th := app.activeThread()
	if tab == nil || th == nil {
		t.Fatal("expected active tab and thread")
	}

	// A. Type "@issue:JWT" into composer -> mention popover opens -> click item -> chip attaches!
	tab.ComposerInput = "Investigate @issue:JWT"
	tab.ensureComposerSig().Set(tab.ComposerInput)
	app.markChat()
	tester.Frame()

	if !tester.HasText(app.t("chat.mentionsTitle")) || !tester.HasText("Fix concurrent JWT refresh race condition") {
		t.Fatal("expected Context Mentions popover displaying @issue:ENG-142 result")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(300 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "phase5-mentions-popover-light.png"), tester.Image())
	}

	if err := tester.Click("@issue:ENG-142 Fix concurrent JWT refresh race condition"); err != nil {
		t.Fatalf("click mention result row: %v", err)
	}
	tester.Frame()
	if len(tab.MentionChips) != 1 || tab.MentionChips[0].Token != "issue:ENG-142" {
		t.Fatalf("expected attached @issue:ENG-142 chip, got %+v", tab.MentionChips)
	}

	// Send message and verify expanded <context ref="@issue:ENG-142"> reaches synthetic agent Runner!
	var (
		mu       sync.Mutex
		gotInput string
	)
	app.Runner = zcodeTestRunnerFunc(func(_ context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
		mu.Lock()
		gotInput = req.Prompt
		mu.Unlock()
		onEvent(agent.Event{Kind: agent.EventText, Text: "Investigating ENG-142."})
		onEvent(agent.Event{Kind: agent.EventDone})
		return &agent.RunHandle{}, nil
	})
	th.IsDemo = false
	th.WorktreePath = t.TempDir()
	th.Provider = ProviderClaude

	app.sendMessageInTab(app.focusedPane(), tab)
	frameUntil(t, tester, "mention-expanded turn completes", func() bool {
		return th.RunHandle == nil
	})
	mu.Lock()
	sentPrompt := gotInput
	mu.Unlock()
	if !strings.Contains(sentPrompt, `<context ref="@issue:ENG-142">`) || !strings.Contains(sentPrompt, "single-flight mutex") {
		t.Fatalf("expected expanded mention context in prompt sent to runner, got %q", sentPrompt)
	}

	// B. Add an expanded `go test` tool call -> structured Arc SDUI Test Report card renders + Raw toggle works!
	toolMsg := &Message{
		ID:       app.nextID("m-tool"),
		Text:     "Executed test suite.",
		WorkOpen: true,
		Tools: &ToolCallGroup{
			Open: true,
			Items: []*ToolCallItem{
				{
					ID:      "tc-gotest-1",
					Kind:    "bash",
					Action:  agent.ToolActionCommand,
					Label:   "bash",
					Target:  "go test ./...",
					command: "go test ./...",
					Detail:  "=== RUN   TestJWTPass\n--- PASS: TestJWTPass (0.01s)\n=== RUN   TestJWTRace\n--- FAIL: TestJWTRace (0.03s)\nFAIL",
					Open:    true,
					Failed:  true,
				},
			},
		},
	}
	th.Messages = append(th.Messages, toolMsg)
	tab.ForceScrollBottom = true
	app.markChat()
	tester.Frame()

	if !tester.HasText("Test Report") || !tester.HasText("Pass Rate (12/13)") || !tester.HasText(app.t("chat.toolRaw")) {
		t.Fatal("expected structured Arc SDUI Test Report card inside expanded tool call")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(300 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "phase5-tool-report-light.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		tester.Advance(300 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "phase5-tool-report-dark.png"), tester.Image())
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
		tester.Advance(300 * time.Millisecond)
	}

	// Toggle Raw view -> raw stdout appears and button flips to "Formatted".
	if err := tester.Click(app.t("chat.toolRaw")); err != nil {
		t.Fatalf("click Raw toggle: %v", err)
	}
	tester.Frame()
	if !tester.HasText(app.t("chat.toolFormatted")) {
		t.Fatal("expected Formatted toggle after switching to Raw output")
	}

	// C. Invoke plugin "/" composer command (/mcp) -> opens MCP Hub PluginTab!
	tab.ComposerInput = "/mcp"
	app.sendMessageInTab(app.focusedPane(), tab)
	app.Sync()
	tester.Frame()
	if cur := app.activeTab(); cur == nil || !cur.isPluginTab() || cur.PluginRoute != "hub" {
		t.Fatalf("expected /mcp composer command to open MCP Hub PluginTab, got %+v", cur)
	}
}
