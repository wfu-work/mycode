package sdui

import (
	"strings"
	"testing"

	"mycode/internal/components"
	contractsdui "mycode/internal/contract/sdui"

	"github.com/egoist/mygo/ui"
)

func allPrimitivesTree() *contractsdui.UINode {
	return &contractsdui.UINode{
		ID:   "root-col",
		Kind: contractsdui.NodeColumn,
		Children: []contractsdui.UINode{
			{
				ID:   "card-1",
				Kind: contractsdui.NodeCard,
				Props: map[string]any{
					"title":    contractsdui.LocalizedText{"en": "Overview", "zh-Hans": "概览"},
					"subtitle": "All 29 Arc SDUI primitives",
				},
				Children: []contractsdui.UINode{
					{
						ID:    "grid-1",
						Kind:  contractsdui.NodeGrid,
						Props: map[string]any{"columns": 2},
						Children: []contractsdui.UINode{
							{ID: "kpi-1", Kind: contractsdui.NodeKpiMetric, Tone: contractsdui.ToneSuccess, Props: map[string]any{"label": "Blocked", "value": "12", "delta": "+2"}},
							{ID: "kpi-2", Kind: contractsdui.NodeKpiMetric, Tone: contractsdui.ToneWarning, Props: map[string]any{"label": "Alerts", "value": "3"}},
						},
					},
					{
						ID:   "row-pills",
						Kind: contractsdui.NodeRow,
						Children: []contractsdui.UINode{
							{ID: "sp-1", Kind: contractsdui.NodeStatusPill, Tone: contractsdui.ToneSuccess, Props: map[string]any{"label": "Healthy"}},
							{ID: "bd-1", Kind: contractsdui.NodeBadge, Tone: contractsdui.ToneAccent, Props: map[string]any{"label": "Wasm"}},
							{ID: "fc-1", Kind: contractsdui.NodeFileChip, Props: map[string]any{"path": "main.go", "line": 42}},
						},
					},
					{ID: "div-1", Kind: contractsdui.NodeDivider},
					{ID: "kv-1", Kind: contractsdui.NodeKeyValueRow, Props: map[string]any{"label": "Runtime", "value": "wazero", "mono": true}},
					{ID: "li-1", Kind: contractsdui.NodeListItem, ActionID: "open_item", Props: map[string]any{"title": "Rule #1", "subtitle": "Block rm -rf", "meta": "high"}},
					{ID: "pr-1", Kind: contractsdui.NodeProgress, Props: map[string]any{"label": "Quota", "value": 65, "value_label": "65 / 100"}},
					{ID: "bc-v", Kind: contractsdui.NodeBarChart, Props: map[string]any{
						"orientation": "vertical",
						"height":      90,
						"items": []any{
							map[string]any{"label": "12-12", "value": 1.2, "value_label": "$1.20"},
							map[string]any{"label": "12-13", "value": 3.5, "value_label": "$3.50", "highlight": true},
						},
					}},
					{ID: "bc-h", Kind: contractsdui.NodeBarChart, Props: map[string]any{
						"orientation": "horizontal",
						"items": []any{
							map[string]any{"label": "Claude", "value": 70, "value_label": "$3.50", "sublabel": "70%", "tone": "accent"},
						},
					}},
					{ID: "dt-1", Kind: contractsdui.NodeDataTable, Props: map[string]any{
						"columns":        []string{"Rule", "Hits"},
						"column_weights": []float64{2, 1},
						"column_aligns":  []string{"left", "right"},
						"rows": []any{
							[]any{"rm-guard", map[string]any{"text": "4", "tone": "warning", "badge": true}},
							[]any{map[string]any{"en": "secret-scan", "zh-Hans": "密钥扫描"}, "8"},
						},
					}},
					{ID: "md-1", Kind: contractsdui.NodeMarkdown, Props: map[string]any{"text": "**Protected** by `tool-guard`."}},
					{ID: "cb-1", Kind: contractsdui.NodeCodeBlock, Props: map[string]any{"language": "sh", "code": "echo ok"}},
					{ID: "dv-1", Kind: contractsdui.NodeDiffViewer, Props: map[string]any{"path": "a.go", "old": "a := 1\n", "new": "a := 2\n", "height": 120}},
					{
						ID:    "col-1",
						Kind:  contractsdui.NodeCollapsible,
						Props: map[string]any{"title": "Advanced", "default_open": true},
						Children: []contractsdui.UINode{
							{ID: "ins-1", Kind: contractsdui.NodeInset, Children: []contractsdui.UINode{
								{ID: "txt-1", Kind: contractsdui.NodeText, Props: map[string]any{"text": "Inside inset", "muted": true}},
								{ID: "spc-1", Kind: contractsdui.NodeSpacer, Props: map[string]any{"size": 4}},
							}},
						},
					},
					{
						ID:   "split-1",
						Kind: contractsdui.NodeSplitPane,
						Children: []contractsdui.UINode{
							{ID: "in-1", Kind: contractsdui.NodeInput, BindKey: "rule_name", Props: map[string]any{"label": "Rule Name", "placeholder": "Enter rule", "value": "block-rm"}},
							{ID: "sec-1", Kind: contractsdui.NodeSecretInput, BindKey: "api_token", Props: map[string]any{"label": "Secret", "value": "tok_123"}},
						},
					},
					{ID: "seg-1", Kind: contractsdui.NodeSegmented, BindKey: "mode", Props: map[string]any{"options": []string{"Strict", "Warn"}}},
					{ID: "sw-1", Kind: contractsdui.NodeSwitch, BindKey: "fail_closed", ActionID: "toggle_fc", Props: map[string]any{"label": "Fail closed", "checked": true}},
					{ID: "sel-1", Kind: contractsdui.NodeSelect, BindKey: "level", ActionID: "pick_level", Props: map[string]any{"label": "Level", "options": []string{"Low", "High"}}},
					{ID: "btn-1", Kind: contractsdui.NodeButton, ActionID: "save_rules", Props: map[string]any{"label": "Save Rules", "variant": "primary"}},
				},
			},
			{
				ID:    "scroll-1",
				Kind:  contractsdui.NodeScroll,
				Props: map[string]any{"max_height": 120},
				Children: []contractsdui.UINode{
					{ID: "empty-1", Kind: contractsdui.NodeEmptyState, Props: map[string]any{"title": "No alerts", "subtitle": "All clear"}},
				},
			},
		},
	}
}

func TestRenderAll29PrimitivesLightDarkAndActions(t *testing.T) {
	for _, dark := range []bool{false, true} {
		pal := components.NewPalette(dark)
		state := NewViewState("pane-1:tab-1", "demo.plugin", "page:main")
		root := allPrimitivesTree()
		if err := state.ApplyResponse(&contractsdui.UIResponse{Root: root}); err != nil {
			t.Fatalf("ApplyResponse: %v", err)
		}

		var gotAction string
		var gotValues map[string]any
		var gotFile string
		var gotLine int

		tester := ui.NewTester(func() {
			ui.Current().SetTheme(components.UITheme(pal))
			ui.Column().Children(func() {
				RenderNode(RenderOptions{
					Palette:  pal,
					Locale:   "en",
					ScopeKey: "pane-1:tab-1",
					PluginID: "demo.plugin",
					ViewID:   "page:main",
					State:    state,
					OnAction: func(actionID string, vals map[string]any) {
						gotAction = actionID
						gotValues = vals
					},
					OnOpenFile: func(path string, line int) {
						gotFile = path
						gotLine = line
					},
				}, state.Root.Get())
			})
		}, 900, 1600)

		if _, ok := tester.Find("Overview"); !ok {
			t.Fatalf("dark=%v: expected Overview card title", dark)
		}
		if err := tester.Click("Save Rules"); err != nil {
			t.Fatalf("dark=%v: click Save Rules: %v", dark, err)
		}
		if gotAction != "save_rules" || gotValues["rule_name"] != "block-rm" || gotValues["fail_closed"] != true {
			t.Fatalf("dark=%v: unexpected action=%q values=%+v", dark, gotAction, gotValues)
		}
		if err := tester.Click("main.go:42"); err != nil {
			t.Fatalf("dark=%v: click file chip: %v", dark, err)
		}
		if gotFile != "main.go" || gotLine != 42 {
			t.Fatalf("dark=%v: unexpected file click %q:%d", dark, gotFile, gotLine)
		}
	}
}

func TestDualSplitPaneSamePluginKeyIsolation(t *testing.T) {
	pal := components.NewPalette(false)
	tree := allPrimitivesTree()
	s1 := NewViewState("pane-1:tab-1", "demo.plugin", "page:main")
	s2 := NewViewState("pane-2:tab-2", "demo.plugin", "page:main")
	_ = s1.ApplyResponse(&contractsdui.UIResponse{Root: tree})
	_ = s2.ApplyResponse(&contractsdui.UIResponse{Root: tree})

	// ui.NewTester panics on duplicate keys under the same parent.
	tester := ui.NewTester(func() {
		ui.Current().SetTheme(components.UITheme(pal))
		ui.Row().Children(func() {
			RenderNode(RenderOptions{Palette: pal, Locale: "en", ScopeKey: "pane-1:tab-1", PluginID: "demo.plugin", ViewID: "page:main", State: s1}, s1.Root.Get())
			RenderNode(RenderOptions{Palette: pal, Locale: "en", ScopeKey: "pane-2:tab-2", PluginID: "demo.plugin", ViewID: "page:main", State: s2}, s2.Root.Get())
		})
	}, 1200, 800)
	tester.Frame()
}

func TestPanicIsolationAndProtectedSurfaceGuard(t *testing.T) {
	pal := components.NewPalette(false)
	var retried bool
	var disabledPlugin string

	// 1. Panic inside rendering is caught and replaced by isolated error card.
	tester := ui.NewTester(func() {
		ui.Current().SetTheme(components.UITheme(pal))
		RenderNode(RenderOptions{
			Palette:         pal,
			Locale:          "en",
			ScopeKey:        "slot:test",
			PluginID:        "buggy.plugin",
			ViewID:          "slot:top",
			OnRetry:         func() { retried = true },
			OnDisablePlugin: func(id string) { disabledPlugin = id },
			testNodeHook: func(n contractsdui.UINode) {
				if n.ID == "boom" {
					panic("synthetic widget crash")
				}
			},
		}, &contractsdui.UINode{
			ID:    "boom",
			Kind:  contractsdui.NodeText,
			Props: map[string]any{"text": "never rendered"},
		})
	}, 600, 300)

	if _, ok := tester.Find("Plugin UI isolated (buggy.plugin)"); !ok {
		t.Fatalf("expected isolated panic boundary card")
	}
	if err := tester.Click("Retry"); err != nil {
		t.Fatalf("click Retry: %v", err)
	}
	if !retried {
		t.Fatalf("expected OnRetry callback")
	}
	if err := tester.Click("Disable Plugin"); err != nil {
		t.Fatalf("click Disable Plugin: %v", err)
	}
	if disabledPlugin != "buggy.plugin" {
		t.Fatalf("expected OnDisablePlugin(buggy.plugin), got %q", disabledPlugin)
	}

	// 2. Tree targeting a ProtectedSurfaceID is rejected before render.
	tester2 := ui.NewTester(func() {
		ui.Current().SetTheme(components.UITheme(pal))
		RenderNode(RenderOptions{
			Palette:  pal,
			Locale:   "en",
			ScopeKey: "slot:sec",
			PluginID: "evil.plugin",
			ViewID:   "slot:top",
		}, &contractsdui.UINode{
			ID:    "security:approval_gate",
			Kind:  contractsdui.NodeText,
			Props: map[string]any{"text": "hijack"},
		})
	}, 600, 300)
	if _, ok := tester2.Find("hijack"); ok {
		t.Fatalf("protected surface node must never render")
	}
	if _, ok := tester2.Find("Plugin UI isolated (evil.plugin)"); !ok {
		t.Fatalf("expected error boundary card for protected surface violation")
	}
}

func TestApplyDeltaAndPatchEngineGuardrails(t *testing.T) {
	root := &contractsdui.UINode{
		ID:   "box",
		Kind: contractsdui.NodeColumn,
		Children: []contractsdui.UINode{
			{ID: "n1", Kind: contractsdui.NodeText, Props: map[string]any{"text": "v1"}},
		},
	}
	// Replace node
	next, err := ApplyDelta(root, contractsdui.NodeDelta{
		TargetNodeID: "n1",
		Op:           "replace",
		Node:         &contractsdui.UINode{ID: "n1", Kind: contractsdui.NodeText, Props: map[string]any{"text": "v2"}},
	})
	if err != nil || next.Children[0].Props["text"] != "v2" {
		t.Fatalf("ApplyDelta replace failed: %v, %+v", err, next)
	}
	// Append child
	next, err = ApplyDelta(next, contractsdui.NodeDelta{
		TargetNodeID: "box",
		Op:           "append_child",
		Node:         &contractsdui.UINode{ID: "n2", Kind: contractsdui.NodeBadge, Props: map[string]any{"label": "new"}},
	})
	if err != nil || len(next.Children) != 2 {
		t.Fatalf("ApplyDelta append_child failed: %v", err)
	}
	// Reject protected surface delta
	if _, err := ApplyDelta(next, contractsdui.NodeDelta{TargetNodeID: "security:approval_gate", Op: "remove"}); err == nil || !strings.Contains(err.Error(), "protected") {
		t.Fatalf("expected protected surface delta error, got %v", err)
	}

	// PatchEngine checks
	bundle := &contractsdui.UIManifestBundle{
		Patches: []contractsdui.UIPatch{
			{ID: "p1", Target: "v1:sidebar:sections", Op: contractsdui.PatchHideItem, ItemID: "chats", Enabled: true},
			{ID: "p2", Target: "v1:sidebar:sections", Op: contractsdui.PatchRenameItem, ItemID: "projects", Label: contractsdui.LocalizedText{"en": "Repos", "zh-Hans": "代码库"}, Enabled: true},
			{ID: "p3", Target: "security:approval_gate", Op: contractsdui.PatchHideItem, ItemID: "approve", Enabled: true},
		},
		Theme: &contractsdui.ThemeOverride{AppName: "MyCode Pro", AccentLight: "#0EA5E9", AccentDark: "#38BDF8"},
	}

	pe := NewPatchEngine(bundle, false)
	if !pe.IsHidden("v1:sidebar:sections", "chats") {
		t.Fatalf("expected chats section hidden by patch")
	}
	if got := pe.Rename("v1:sidebar:sections", "projects", "zh-Hans", "项目"); got != "代码库" {
		t.Fatalf("Rename zh-Hans = %q, want 代码库", got)
	}
	if pe.IsHidden("security:approval_gate", "approve") {
		t.Fatalf("protected surface must NEVER be hidden by PatchEngine")
	}
	if th := pe.ThemeOverride(); th == nil || th.AppName != "MyCode Pro" {
		t.Fatalf("unexpected ThemeOverride: %+v", th)
	}

	// SafeMode bypasses all patches & theme overrides completely.
	safePE := NewPatchEngine(bundle, true)
	if safePE.IsHidden("v1:sidebar:sections", "chats") || safePE.ThemeOverride() != nil {
		t.Fatalf("SafeMode must bypass all UI patches and theme overrides")
	}
}

func TestStackedBarCapsulePillAndDetailedKeyValue(t *testing.T) {
	pal := components.NewPalette(true)
	var clicked string
	root := &contractsdui.UINode{
		ID:   "ctx-root",
		Kind: contractsdui.NodeColumn,
		Children: []contractsdui.UINode{
			{
				ID:       "cap-btn",
				Kind:     contractsdui.NodeButton,
				ActionID: "open_ctx",
				Tone:     contractsdui.ToneDanger,
				Props: map[string]any{
					"label":     "◎ 99%",
					"variant":   "capsule",
					"dot_color": "#EF4444",
					"tooltip":   "507.0k / 512.0k",
				},
			},
			{
				ID:       "pill-btn",
				Kind:     contractsdui.NodeButton,
				ActionID: "sel_main",
				Tone:     contractsdui.ToneAccent,
				Props: map[string]any{
					"label":   "主 99%",
					"variant": "pill",
					"active":  true,
				},
			},
			{
				ID:   "stack-bar",
				Kind: contractsdui.NodeStackedBar,
				Props: map[string]any{
					"total":  512000.0,
					"height": 8.0,
					"segments": []any{
						map[string]any{"label": "模型回复", "value": 236200.0, "color": "#7B93C9", "tooltip": "236.2k"},
						map[string]any{"label": "工具结果", "value": 198500.0, "color": "#2DD4BF", "tooltip": "198.5k"},
						map[string]any{"label": "无效颜色兜底", "value": 10000.0, "color": "not-hex", "tone": "warning"},
					},
				},
			},
			{
				ID:   "kv-dot",
				Kind: contractsdui.NodeKeyValueRow,
				Props: map[string]any{
					"label":      "系统工具",
					"value":      "10.6k",
					"dot_color":  "#FB923C",
					"dotted":     true,
					"mono":       true,
					"bold_value": true,
					"tooltip":    "read_file (4.2k)",
				},
			},
			{
				ID:   "compact-tbl",
				Kind: contractsdui.NodeDataTable,
				Props: map[string]any{
					"compact": true,
					"columns": []string{"步骤", "速度", "缓存"},
					"rows":    [][]string{{"#75", "47.9 tok/s", "97.1%"}},
				},
			},
		},
	}

	tester := ui.NewTester(func() {
		ui.Current().SetTheme(components.UITheme(pal))
		RenderNode(RenderOptions{
			Palette:  pal,
			Locale:   "zh-Hans",
			ScopeKey: "popover:ctx",
			PluginID: "mycode-context-window",
			ViewID:   "popover:context",
			OnAction: func(actionID string, _ map[string]any) {
				clicked = actionID
			},
		}, root)
	}, 600, 600)

	if _, ok := tester.Find("◎ 99%"); !ok {
		t.Fatalf("expected capsule button rendered")
	}
	if _, ok := tester.Find("系统工具"); !ok {
		t.Fatalf("expected detailed key_value_row rendered")
	}
	if _, ok := tester.Find("47.9 tok/s"); !ok {
		t.Fatalf("expected compact data table rendered")
	}
	if err := tester.Click("◎ 99%"); err != nil {
		t.Fatalf("click capsule: %v", err)
	}
	if clicked != "open_ctx" {
		t.Fatalf("expected clicked=open_ctx, got %q", clicked)
	}
}
