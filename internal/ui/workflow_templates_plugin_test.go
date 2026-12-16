package mycodeui

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"mycode/internal/agent"
	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/core/workflow"
	"mycode/internal/pluginhost"

	"github.com/egoist/mygo/ui"
)

func TestWorkflowTemplatesPluginEntryPointsAndDraftLoad(t *testing.T) {
	ctx := context.Background()
	app := NewApp()
	app.DisableLiveTerminal()
	defer app.Close()
	app.LocaleOverride = "zh-Hans"
	app.PrefsPath = filepath.Join(t.TempDir(), "prefs.json")

	// Only Claude is installed; Codex is NOT installed. Host must transparently
	// fall back unavailable providers when loading a multi-agent workflow template.
	app.CLIStatus = map[agent.Provider]agent.CLIStatus{
		agent.ProviderClaude: {Installed: true},
		agent.ProviderCodex:  {Installed: false},
	}

	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: t.TempDir(),
		Role:    plugin.RoleDesktop,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close(ctx) })

	sampleSpec := workflow.Spec{
		Title:         "多视角代码审查 · internal/auth",
		Parallelism:   3,
		TokenBudget:   48000,
		CostBudgetUSD: 3.0,
		Nodes: []workflow.Node{
			{ID: "security", Title: "安全审计", Provider: "claude", Prompt: "检查安全"},
			{ID: "arch", Title: "架构审查", Provider: "codex", Prompt: "检查架构"},
			{ID: "summary", Title: "汇总结论", Provider: "codex", DependsOn: []string{"security", "arch"}, IncludeContext: true, Prompt: "汇总"},
		},
	}
	sampleJSON, err := json.Marshal(sampleSpec)
	if err != nil {
		t.Fatalf("marshal sampleSpec: %v", err)
	}

	mf := plugin.Manifest{
		ID:      workflowTemplatesPluginID,
		Name:    sdui.LocalizedText{"en": "Workflow Templates", "zh-Hans": "工作流模板"},
		Version: "1.0.0",
		Runtime: plugin.RuntimeInProcess,
		Permissions: []plugin.Permission{
			plugin.PermUISlot,
			plugin.PermKVStorage,
			plugin.PermCommandPalette,
		},
		SettingsTabs: []sdui.SettingsTabDeclaration{
			{
				ID:       "library",
				Title:    sdui.LocalizedText{"en": "Workflow Templates", "zh-Hans": "工作流模板"},
				Icon:     "workflow",
				Keywords: "workflow templates 工作流 编排 模板",
				Priority: 16,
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
				ID:   "wf-tpl-root",
				Kind: sdui.NodeColumn,
				Children: []sdui.UINode{
					{ID: "wf-tpl-title", Kind: sdui.NodeText, Props: map[string]any{"text": "多视角代码审查流水线"}},
					{ID: "wf-tpl-load-btn", Kind: sdui.NodeButton, ActionID: "load_sample", Props: map[string]any{"label": "载入到任务编排", "variant": "primary"}},
				},
			}
			return &sdui.UIResponse{Root: &root}, nil
		},
		HandleEvent: func(_ context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			if ev.ActionID == "load_sample" {
				return &sdui.UIResponse{
					LoadWorkflowDraftJSON: string(sampleJSON),
					Toast:                 &sdui.ToastMessage{Text: "Loaded"},
				}, nil
			}
			return &sdui.UIResponse{}, nil
		},
	}); err != nil {
		t.Fatalf("RegisterInProcessPlugin: %v", err)
	}

	app.AttachPluginManager(mgr)
	app.RefreshPluginUI()

	tester := ui.NewTester(app.View, 1280, 760)
	tester.Frame()

	// 1. Must NOT appear in main left sidebar navigation (settings + workflow jump + command palette only).
	if _, inSidebar := tester.Find("工作流模板"); inSidebar {
		t.Fatalf("expected 工作流模板 NOT to clutter main left sidebar nav")
	}

	// 2. Command Palette surfaces 插件设置 · 工作流模板 when searching "工作流模板".
	app.CommandPalette.Open = true
	app.CommandPalette.Query = "工作流模板"
	items := app.buildCommandPaletteItems()
	foundCmd := false
	for _, it := range items {
		if strings.Contains(it.label, "工作流模板") && it.meta == workflowTemplatesPluginID {
			foundCmd = true
			break
		}
	}
	if !foundCmd {
		t.Fatalf("expected Command Palette to include workflow templates settings entry, got %d items", len(items))
	}
	app.CommandPalette.Open = false
	app.CommandPalette.Query = ""

	// 3. Open native Workflow Page -> click Templates -> plugin templates render INLINE under "内置模板"
	//    without navigating away to Settings, and users can toggle between "内置模板" and "手动模板".
	if err := tester.Click(app.t("workflow.title")); err != nil {
		t.Fatalf("click workflow sidebar button: %v", err)
	}
	tester.Frame()
	if err := tester.Click(app.t("workflow.templates")); err != nil {
		t.Fatalf("click workflow templates tab: %v", err)
	}
	tester.Frame()

	if app.ShowSettings {
		t.Fatalf("expected Workflow Templates to stay inside Workflow page, not jump to Settings")
	}
	if _, ok := tester.Find(app.t("workflow.templatesBuiltin")); !ok {
		t.Fatalf("expected %q segmented tab inside Workflow Templates view", app.t("workflow.templatesBuiltin"))
	}
	if _, ok := tester.Find(app.t("workflow.templatesManual")); !ok {
		t.Fatalf("expected %q segmented tab inside Workflow Templates view", app.t("workflow.templatesManual"))
	}
	if !tester.HasText("多视角代码审查流水线") {
		t.Fatalf("expected workflow templates plugin gallery injected directly inline")
	}

	// Switch to Manual templates tab and verify manual local empty state & JSON import/export buttons appear.
	if err := tester.Click(app.t("workflow.templatesManual")); err != nil {
		t.Fatalf("click manual templates tab: %v", err)
	}
	tester.Frame()
	if _, ok := tester.Find(app.t("workflow.importJSON")); !ok {
		t.Fatalf("expected %q button visible in manual templates tab", app.t("workflow.importJSON"))
	}
	if !tester.HasText(app.t("workflow.noTemplates")) {
		t.Fatalf("expected empty manual templates hint in manual tab")
	}

	// Switch back to Built-in templates tab and click "载入到任务编排" inline.
	if err := tester.Click(app.t("workflow.templatesBuiltin")); err != nil {
		t.Fatalf("click built-in templates tab: %v", err)
	}
	tester.Frame()
	if !tester.HasText("多视角代码审查流水线") {
		t.Fatalf("expected built-in plugin templates visible after switching back")
	}

	// 4. Click "载入到任务编排" inline -> stays in Workflow Page, exits Templates to Draft DAG with draft loaded.
	if err := tester.Click("载入到任务编排"); err != nil {
		t.Fatalf("click load template button: %v", err)
	}
	tester.Frame()

	if app.ShowSettings {
		t.Fatalf("expected Settings to remain closed after inline draft load")
	}
	if app.workflows.open == nil || !app.workflows.open.Peek() {
		t.Fatalf("expected Workflow Page open after loading draft from template")
	}
	if app.workflows.library.manage {
		t.Fatalf("expected Workflow Templates view to return to Draft DAG after loading template")
	}
	if app.workflows.run.Peek() != "" {
		t.Fatalf("expected Workflow Panel in draft mode (not auto-running), run=%q", app.workflows.run.Peek())
	}
	if got := app.workflows.draft.title.Peek(); got != sampleSpec.Title {
		t.Fatalf("draft title=%q, want %q", got, sampleSpec.Title)
	}
	if len(app.workflows.draft.nodes) != 3 {
		t.Fatalf("expected 3 draft nodes, got %d", len(app.workflows.draft.nodes))
	}
	// Node "arch" requested unavailable provider "codex"; host must normalize it to installed "claude".
	if got := app.workflows.draft.nodes[1].provider.Peek(); got != string(ProviderClaude) {
		t.Fatalf("expected unavailable provider codex normalized to claude, got %q", got)
	}
	if !app.workflows.draft.nodes[2].share.Peek() || len(app.workflows.draft.nodes[2].deps) != 2 {
		t.Fatalf("expected summary node to preserve deps and include_context, got deps=%v share=%v", app.workflows.draft.nodes[2].deps, app.workflows.draft.nodes[2].share.Peek())
	}
}
