package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wfu/mycode/sdk/plugin-go/plugintest"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

type memKV struct {
	data map[string][]byte
}

func (m *memKV) KVGet(_ context.Context, col, key string) ([]byte, int64, bool, error) {
	v, ok := m.data[col+"/"+key]
	return v, 1, ok, nil
}

func (m *memKV) KVPut(_ context.Context, col, key string, val []byte, _ *int64, _ int64) (int64, error) {
	if m.data == nil {
		m.data = map[string][]byte{}
	}
	m.data[col+"/"+key] = append([]byte(nil), val...)
	return 1, nil
}

func TestBuiltinWorkflowTemplatesValidAndRoundTripJSON(t *testing.T) {
	if len(builtinTemplates) < 16 {
		t.Fatalf("expected at least 16 built-in templates, got %d", len(builtinTemplates))
	}
	seenIDs := map[string]bool{}
	foundDiamond := false
	for _, tpl := range builtinTemplates {
		if tpl.ID == "" || seenIDs[tpl.ID] {
			t.Fatalf("duplicate or empty template ID: %q", tpl.ID)
		}
		seenIDs[tpl.ID] = true
		if err := validateWorkflowSpec(tpl.Spec); err != nil {
			t.Fatalf("built-in template %s invalid spec: %v", tpl.ID, err)
		}
		topo := buildPipelinePreview(tpl.Spec.Nodes)
		if !strings.Contains(topo, "→") {
			t.Fatalf("expected multi-stage pipeline preview for %s, got %q", tpl.ID, topo)
		}
		if tpl.ID == "builtin-feature-diamond" {
			foundDiamond = true
			if layers := computePipelineLayers(tpl.Spec.Nodes); len(layers) != 3 || len(layers[0]) != 1 || len(layers[1]) != 2 || len(layers[2]) != 1 {
				t.Fatalf("expected 1->2->1 diamond layers for builtin-feature-diamond, got %d layers", len(layers))
			}
		}
		rendered := renderSpecWithVariables(tpl, nil, true)
		if err := validateWorkflowSpec(rendered); err != nil {
			t.Fatalf("rendered built-in template %s invalid: %v", tpl.ID, err)
		}
		raw, err := marshalSpecJSON(rendered)
		if err != nil {
			t.Fatalf("marshal %s: %v", tpl.ID, err)
		}
		if _, err := parseImportedWorkflowJSON(raw); err != nil {
			t.Fatalf("re-parse %s JSON failed: %v", tpl.ID, err)
		}
	}
	if !foundDiamond {
		t.Fatalf("expected builtin-feature-diamond template to be present")
	}
}

func TestValidateWorkflowSpecRejectsCyclesAndInvalid(t *testing.T) {
	cases := []struct {
		name string
		spec WorkflowSpec
	}{
		{
			name: "empty nodes",
			spec: WorkflowSpec{Title: "Empty"},
		},
		{
			name: "cycle",
			spec: WorkflowSpec{
				Title: "Cycle",
				Nodes: []WorkflowNode{
					{ID: "a", Provider: "claude", Prompt: "p1", DependsOn: []string{"b"}},
					{ID: "b", Provider: "codex", Prompt: "p2", DependsOn: []string{"a"}},
				},
			},
		},
		{
			name: "self dependency",
			spec: WorkflowSpec{
				Title: "Self",
				Nodes: []WorkflowNode{
					{ID: "a", Provider: "claude", Prompt: "p1", DependsOn: []string{"a"}},
				},
			},
		},
		{
			name: "unknown dependency",
			spec: WorkflowSpec{
				Title: "MissingDep",
				Nodes: []WorkflowNode{
					{ID: "a", Provider: "claude", Prompt: "p1", DependsOn: []string{"ghost"}},
				},
			},
		},
		{
			name: "duplicate id",
			spec: WorkflowSpec{
				Title: "DupID",
				Nodes: []WorkflowNode{
					{ID: "a", Provider: "claude", Prompt: "p1"},
					{ID: "a", Provider: "codex", Prompt: "p2"},
				},
			},
		},
		{
			name: "parallelism too high",
			spec: WorkflowSpec{
				Title:       "TooParallel",
				Parallelism: 99,
				Nodes:       []WorkflowNode{{ID: "a", Provider: "claude", Prompt: "p1"}},
			},
		},
	}
	for _, tc := range cases {
		if err := validateWorkflowSpec(tc.spec); err == nil {
			t.Errorf("%s: expected validation error, got nil", tc.name)
		}
	}
}

func TestWorkflowTemplatesSidecarLifecycleAndActions(t *testing.T) {
	plugintest.ValidateManifestFile(t, "manifest.json")

	kv := &memKV{}
	h := plugintest.StartPipeHarness(t, pluginID, func(in io.Reader, out io.Writer) *sidecar.Server {
		return buildServer(in, out, kv)
	})

	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "settings:library", Kind: "settings"})
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "settings:embedded", Kind: "settings"})

	// Embedded mode inside Task Orchestration omits KPI strip and duplicate import/new toolbar buttons.
	var embResp sdui.UIResponse
	if err := h.Call("ui.render_view", sdui.ViewRequest{ViewID: "settings:embedded", Kind: "settings"}, &embResp); err != nil {
		t.Fatalf("render embedded: %v", err)
	}
	rawEmb, _ := json.Marshal(embResp.Root)
	if strings.Contains(string(rawEmb), "wf-kpi-strip") || strings.Contains(string(rawEmb), "btn-toolbar-import") {
		t.Fatalf("expected embedded view to omit KPI strip and duplicate import toolbar buttons")
	}
	if !strings.Contains(string(rawEmb), "wf-card-grid") {
		t.Fatalf("expected embedded view to render built-in template card grid")
	}

	callEvt := func(action string, vals map[string]any) sdui.UIResponse {
		t.Helper()
		var resp sdui.UIResponse
		if err := h.Call("ui.handle_event", sdui.UIEvent{
			PluginID:   pluginID,
			ViewID:     "settings:library",
			ActionID:   action,
			FormValues: vals,
		}, &resp); err != nil {
			t.Fatalf("event %q: %v", action, err)
		}
		if resp.Root != nil {
			if err := sdui.ValidateTree(resp.Root); err != nil {
				t.Fatalf("event %q produced invalid SDUI tree: %v", action, err)
			}
		}
		return resp
	}

	// 1. Default view is 2-column Card Grid; switch to List and verify KV persistence.
	var initResp sdui.UIResponse
	if err := h.Call("ui.render_view", sdui.ViewRequest{ViewID: "settings:library", Kind: "settings"}, &initResp); err != nil {
		t.Fatalf("render_view: %v", err)
	}
	rawInit, _ := json.Marshal(initResp.Root)
	if !strings.Contains(string(rawInit), "wf-card-grid") {
		t.Fatalf("expected default card grid view")
	}

	listResp := callEvt("set_view_mode", map[string]any{"view_mode": 1})
	rawList, _ := json.Marshal(listResp.Root)
	if !strings.Contains(string(rawList), "wf-list-card") {
		t.Fatalf("expected list view after switching")
	}

	// 2. Favorite toggle & dedicated full-page preview detail view.
	favResp := callEvt("fav:builtin-code-review-triad", nil)
	if favResp.Toast == nil {
		t.Fatalf("expected favorite toast")
	}
	prevResp := callEvt("preview:builtin-code-review-triad", nil)
	if prevResp.Root == nil || prevResp.Root.ID != "wf-detail-root" {
		t.Fatalf("expected dedicated preview page root wf-detail-root, got %+v", prevResp.Root)
	}
	rawPrev, _ := json.Marshal(prevResp.Root)
	prevStr := string(rawPrev)
	if !strings.Contains(prevStr, "wf-preview-card") || !strings.Contains(prevStr, "wf-detail-nav") || !strings.Contains(prevStr, "wf-detail-vars") || !strings.Contains(prevStr, "wf-det-stage-0") || !strings.Contains(prevStr, "wf-det-json-code") {
		t.Fatalf("expected full preview page sections (nav, hero, vars, stages, json)")
	}
	if strings.Contains(prevStr, "wf-card-grid") || strings.Contains(prevStr, "wf-list-card") || strings.Contains(prevStr, "wf-search") {
		t.Fatalf("expected preview detail page to replace gallery list instead of stacking inline")
	}

	// Diamond 1->2->1 template renders 3 stages cleanly in preview page.
	diamondResp := callEvt("preview:builtin-feature-diamond", nil)
	rawDiamond, _ := json.Marshal(diamondResp.Root)
	if !strings.Contains(string(rawDiamond), "wf-det-stage-2") || !strings.Contains(string(rawDiamond), "菱形编排") {
		t.Fatalf("expected diamond template preview to show 3 stages and diamond topology badge")
	}

	if dumpDir := strings.TrimSpace(os.Getenv("MYCODE_DUMP_PREVIEW_JSON_DIR")); dumpDir != "" {
		_ = os.MkdirAll(dumpDir, 0o755)
		_ = os.WriteFile(filepath.Join(dumpDir, "settings_triad.json"), rawPrev, 0o644)
		// Also capture embedded (Task Orchestration) preview trees for triad & diamond.
		var embTriad, embDiamond sdui.UIResponse
		_ = h.Call("ui.handle_event", sdui.UIEvent{PluginID: pluginID, ViewID: "settings:embedded", ActionID: "preview:builtin-code-review-triad"}, &embTriad)
		if b, err := json.Marshal(embTriad.Root); err == nil {
			_ = os.WriteFile(filepath.Join(dumpDir, "embedded_triad.json"), b, 0o644)
		}
		_ = h.Call("ui.handle_event", sdui.UIEvent{PluginID: pluginID, ViewID: "settings:embedded", ActionID: "preview:builtin-feature-diamond"}, &embDiamond)
		if b, err := json.Marshal(embDiamond.Root); err == nil {
			_ = os.WriteFile(filepath.Join(dumpDir, "embedded_diamond.json"), b, 0o644)
		}
	}

	// Direct load from preview page substitutes preview_var_* values and returns to gallery root.
	prevLoadResp := callEvt("preview_load:builtin-code-review-triad", map[string]any{"preview_var_target_scope": "internal/ui 预览模块"})
	if prevLoadResp.LoadWorkflowDraftJSON == "" {
		t.Fatalf("expected LoadWorkflowDraftJSON from preview_load")
	}
	if !strings.Contains(prevLoadResp.LoadWorkflowDraftJSON, "internal/ui 预览模块") {
		t.Fatalf("expected preview_load to inject preview_var_target_scope into draft JSON")
	}
	if prevLoadResp.Root == nil || prevLoadResp.Root.ID != "wf-page-root" {
		t.Fatalf("expected preview_load to return to gallery root wf-page-root")
	}

	// Re-open preview and verify close_preview returns cleanly to gallery.
	callEvt("preview:builtin-code-review-triad", nil)
	closedResp := callEvt("close_preview", nil)
	if closedResp.Root == nil || closedResp.Root.ID != "wf-page-root" {
		t.Fatalf("expected close_preview to return to wf-page-root, got %+v", closedResp.Root)
	}

	// 3. Use parameterized template -> opens dedicated variable fill page -> apply_fill emits LoadWorkflowDraftJSON.
	useResp := callEvt("use:builtin-code-review-triad", nil)
	if useResp.Root == nil || useResp.Root.ID != "wf-fill-root" {
		t.Fatalf("expected dedicated variable fill page root wf-fill-root, got %+v", useResp.Root)
	}
	rawUse, _ := json.Marshal(useResp.Root)
	if !strings.Contains(string(rawUse), "wf-fill-card") {
		t.Fatalf("expected variable fill card for parameterized template")
	}
	if strings.Contains(string(rawUse), "wf-card-grid") || strings.Contains(string(rawUse), "wf-list-card") {
		t.Fatalf("expected variable fill page to replace gallery list")
	}
	if useResp.LoadWorkflowDraftJSON != "" {
		t.Fatalf("expected variable prompt step before emitting LoadWorkflowDraftJSON")
	}

	applyResp := callEvt("apply_fill", map[string]any{"var_target_scope": "internal/auth 认证模块"})
	if applyResp.LoadWorkflowDraftJSON == "" {
		t.Fatalf("expected LoadWorkflowDraftJSON after apply_fill")
	}
	var loaded WorkflowSpec
	if err := json.Unmarshal([]byte(applyResp.LoadWorkflowDraftJSON), &loaded); err != nil {
		t.Fatalf("unmarshal LoadWorkflowDraftJSON: %v", err)
	}
	if !strings.Contains(loaded.Title, "internal/auth 认证模块") {
		t.Fatalf("expected substituted variable in workflow title, got %q", loaded.Title)
	}
	if len(loaded.Nodes) != 4 || !strings.Contains(loaded.Nodes[0].Prompt, "internal/auth 认证模块") {
		t.Fatalf("expected substituted variable in node prompt, got %+v", loaded.Nodes)
	}

	// 4. Copy JSON returns valid workflow.Spec JSON.
	copyResp := callEvt("copy_json:builtin-design-review", nil)
	if _, err := parseImportedWorkflowJSON(copyResp.CopyText); err != nil {
		t.Fatalf("copy_json emitted invalid workflow JSON: %v", err)
	}

	// 5. Fork built-in -> add node -> save custom -> verify KV persistence -> delete.
	forkResp := callEvt("fork:builtin-design-review", nil)
	rawFork, _ := json.Marshal(forkResp.Root)
	if !strings.Contains(string(rawFork), "wf-editor-card") {
		t.Fatalf("expected editor card open after fork")
	}
	callEvt("editor_add_node", map[string]any{
		"tpl_title": "自定义三阶段流",
	})
	saveResp := callEvt("save_template", map[string]any{
		"tpl_title":     "自定义三阶段流",
		"tpl_category":  "架构",
		"tpl_desc":      "团队定制编排",
		"tpl_parallel":  "2",
		"node_0_id":     "n1",
		"node_0_title":  "分析",
		"node_0_prompt": "分析模块",
		"node_1_id":     "n2",
		"node_1_title":  "审查",
		"node_1_prompt": "审查测试",
		"node_2_id":     "n3",
		"node_2_title":  "汇总",
		"node_2_deps":   "n1, n2",
		"node_2_ctx":    true,
		"node_2_prompt": "汇总上游结论",
		"node_3_id":     "n4",
		"node_3_title":  "复核",
		"node_3_deps":   "n3",
		"node_3_ctx":    true,
		"node_3_prompt": "最终复核",
	})
	if saveResp.Toast == nil || saveResp.Toast.Tone != sdui.ToneSuccess {
		t.Fatalf("expected success toast saving custom template, got %+v", saveResp.Toast)
	}
	rawCustom, _, ok, _ := kv.KVGet(context.Background(), kvCollection, kvCustomListKey)
	if !ok || !strings.Contains(string(rawCustom), "自定义三阶段流") {
		t.Fatalf("expected custom template saved to KV, got %q", string(rawCustom))
	}

	// 6. JSON Import rejects cyclic graph, accepts standard parallel-review JSON.
	callEvt("toggle_import", nil)
	badImport := callEvt("import_save", map[string]any{
		"import_json": `{"title":"Bad","nodes":[{"id":"a","provider":"claude","prompt":"x","depends_on":["a"]}]}`,
	})
	if badImport.Toast == nil || badImport.Toast.Tone != sdui.ToneDanger {
		t.Fatalf("expected danger toast for cyclic JSON import, got %+v", badImport.Toast)
	}

	goodJSON := `{
	  "title": "离线草稿功能评审",
	  "parallelism": 2,
	  "token_budget": 24000,
	  "cost_budget_usd": 2.5,
	  "nodes": [
	    {"id": "design", "title": "设计评审", "provider": "claude", "prompt": "设计离线草稿"},
	    {"id": "tests", "title": "异常场景", "provider": "codex", "prompt": "列出异常场景"},
	    {"id": "summary", "title": "汇总评审", "provider": "codex", "depends_on": ["design", "tests"], "include_context": true, "prompt": "汇总"}
	  ]
	}`
	impSave := callEvt("import_save", map[string]any{
		"import_category": "评审",
		"import_json":     goodJSON,
	})
	if impSave.Toast == nil || impSave.Toast.Tone != sdui.ToneSuccess {
		t.Fatalf("expected success toast importing valid JSON, got %+v", impSave.Toast)
	}

	impLoad := callEvt("import_load", map[string]any{
		"import_json": goodJSON,
	})
	if impLoad.LoadWorkflowDraftJSON == "" {
		t.Fatalf("expected LoadWorkflowDraftJSON from import_load")
	}
}
