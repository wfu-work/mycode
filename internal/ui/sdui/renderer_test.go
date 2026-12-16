package sdui

import (
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mycode/internal/components"
	contractsdui "mycode/internal/contract/sdui"

	s "github.com/egoist/mygo/style"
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

func TestFileExplorerSDUIPrimitivesAndActions(t *testing.T) {
	pal := components.NewPalette(false)
	var actions []string
	root := &contractsdui.UINode{
		ID:   "fe-root",
		Kind: contractsdui.NodeColumn,
		Children: []contractsdui.UINode{
			{
				ID:   "fe-hdr",
				Kind: contractsdui.NodeRow,
				Props: map[string]any{
					"justify": "between",
					"align":   "center",
				},
				Children: []contractsdui.UINode{
					{
						ID:   "fe-root-name",
						Kind: contractsdui.NodeText,
						Props: map[string]any{
							"text":   "mymail",
							"icon":   "folder_tree",
							"size":   13.0,
							"weight": "semibold",
						},
					},
					{
						ID:   "fe-branch",
						Kind: contractsdui.NodeBadge,
						Props: map[string]any{
							"label": "main",
							"icon":  "git_branch",
						},
					},
					{
						ID:       "fe-refresh",
						Kind:     contractsdui.NodeButton,
						ActionID: "refresh_files",
						Props: map[string]any{
							"variant": "icon",
							"icon":    "refresh",
							"tooltip": "Refresh",
						},
					},
				},
			},
			{
				ID:       "fe-search",
				Kind:     contractsdui.NodeInput,
				BindKey:  "filter_query",
				ActionID: "apply_filter",
				Props: map[string]any{
					"variant":         "search",
					"placeholder":     "Search files…",
					"value":           "chat",
					"clear_action_id": "clear_filter",
				},
			},
			{
				ID:       "fe-dir",
				Kind:     contractsdui.NodeListItem,
				ActionID: "toggle_dir:internal",
				Props: map[string]any{
					"title":       "internal",
					"dense":       true,
					"chevron":     "down",
					"icon":        "folder_open",
					"dot_tone":    "warning",
					"tree_guides": true,
					"depth":       0,
				},
			},
			{
				ID:       "fe-file",
				Kind:     contractsdui.NodeListItem,
				ActionID: "open_file:internal/chat.go",
				Tone:     contractsdui.ToneWarning,
				Props: map[string]any{
					"title":               "chat.go",
					"dense":               true,
					"chevron":             "spacer",
					"icon":                "file_go",
					"title_weight":        "regular",
					"selected":            true,
					"meta":                "M",
					"meta_badge":          true,
					"depth":               1,
					"tree_guides":         true,
					"hover_actions":       true,
					"tertiary_action_id":  "copy_path:internal/chat.go",
					"tertiary_icon":       "copy",
					"tertiary_label":      "Copy path",
					"secondary_action_id": "quote_file:internal/chat.go",
					"secondary_label":     "@",
				},
			},
		},
	}

	vs := NewViewState("inspector:fe", "mycode-file-explorer", "inspector:files")
	tester := ui.NewTester(func() {
		ui.Current().SetTheme(components.UITheme(pal))
		RenderNode(RenderOptions{
			Palette:  pal,
			Locale:   "zh-Hans",
			ScopeKey: "inspector:fe",
			PluginID: "mycode-file-explorer",
			ViewID:   "inspector:files",
			State:    vs,
			OnAction: func(actionID string, _ map[string]any) {
				actions = append(actions, actionID)
			},
		}, root)
	}, 340, 560)

	if !tester.HasText("mymail") || !tester.HasText("main") || !tester.HasText("chat.go") || !tester.HasText("M") {
		t.Fatalf("expected file explorer tree nodes rendered, texts=%q", tester.Texts())
	}
	if err := tester.Click("Refresh"); err != nil {
		t.Fatalf("click icon refresh button: %v", err)
	}
	if err := tester.Click("Clear search"); err != nil {
		t.Fatalf("click search clear button: %v", err)
	}
	if err := tester.Click("chat.go"); err != nil {
		t.Fatalf("click file row: %v", err)
	}
	if err := tester.Click("@"); err != nil {
		t.Fatalf("click hover @ quote button: %v", err)
	}
	if err := tester.Click("Copy path"); err != nil {
		t.Fatalf("click hover copy path button: %v", err)
	}

	want := []string{"refresh_files", "clear_filter", "open_file:internal/chat.go", "quote_file:internal/chat.go", "copy_path:internal/chat.go"}
	if len(actions) != len(want) {
		t.Fatalf("actions=%v, want %v", actions, want)
	}
	for i := range want {
		if actions[i] != want[i] {
			t.Fatalf("action[%d]=%q, want %q (all=%v)", i, actions[i], want[i], actions)
		}
	}
}

func TestFileExplorerVisualSnapshot(t *testing.T) {
	outDir := strings.TrimSpace(os.Getenv("MYCODE_VISUAL_OUT"))
	root := &contractsdui.UINode{
		ID:    "fe-root",
		Kind:  contractsdui.NodeColumn,
		Props: map[string]any{"gap": 7.0},
		Children: []contractsdui.UINode{
			{
				ID:    "fe-hdr",
				Kind:  contractsdui.NodeRow,
				Props: map[string]any{"gap": 6.0, "justify": "between", "align": "center"},
				Children: []contractsdui.UINode{
					{
						ID:    "fe-hdr-left",
						Kind:  contractsdui.NodeRow,
						Props: map[string]any{"gap": 6.0, "align": "center", "grow": true},
						Children: []contractsdui.UINode{
							{ID: "fe-root-name", Kind: contractsdui.NodeText, Props: map[string]any{"text": "mymail", "icon": "folder_tree", "size": 13.0, "weight": "semibold", "single_line": true}},
							{ID: "fe-branch", Kind: contractsdui.NodeBadge, Props: map[string]any{"label": "main", "icon": "git_branch"}},
						},
					},
					{
						ID:    "fe-hdr-acts",
						Kind:  contractsdui.NodeRow,
						Props: map[string]any{"gap": 2.0, "align": "center", "fit_content": true},
						Children: []contractsdui.UINode{
							{ID: "fe-eye", Kind: contractsdui.NodeButton, ActionID: "toggle_hidden", Props: map[string]any{"variant": "icon", "icon": "eye"}},
							{ID: "fe-sort", Kind: contractsdui.NodeButton, ActionID: "cycle_sort", Props: map[string]any{"variant": "icon", "icon": "sort"}},
							{ID: "fe-col", Kind: contractsdui.NodeButton, ActionID: "collapse_all", Props: map[string]any{"variant": "icon", "icon": "collapse_all"}},
							{ID: "fe-ref", Kind: contractsdui.NodeButton, ActionID: "refresh_files", Props: map[string]any{"variant": "icon", "icon": "refresh"}},
						},
					},
				},
			},
			{
				ID:       "fe-search",
				Kind:     contractsdui.NodeInput,
				BindKey:  "filter_query",
				ActionID: "apply_filter",
				Props:    map[string]any{"variant": "search", "placeholder": "搜索文件名或路径（回车）…"},
			},
			{
				ID:       "fe-seg",
				Kind:     contractsdui.NodeSegmented,
				BindKey:  "view_mode",
				ActionID: "toggle_mode",
				Props:    map[string]any{"options": []string{"全部文件", "已修改 (2)"}, "selected": 0, "stretch": true},
			},
			{
				ID:    "fe-summary",
				Kind:  contractsdui.NodeRow,
				Props: map[string]any{"justify": "between", "align": "center", "padding": 2.0},
				Children: []contractsdui.UINode{
					{ID: "fe-sum-txt", Kind: contractsdui.NodeText, Props: map[string]any{"text": "7 目录 · 10 文件", "size": 11.0, "muted": true, "single_line": true}},
				},
			},
			{
				ID:    "fe-list",
				Kind:  contractsdui.NodeColumn,
				Props: map[string]any{"gap": 1.0},
				Children: []contractsdui.UINode{
					{ID: "i0", Kind: contractsdui.NodeListItem, ActionID: "toggle_dir:.github", Props: map[string]any{"title": ".github", "dense": true, "chevron": "right", "icon": "folder_muted", "title_weight": "medium", "muted_title": true, "depth": 0, "tree_guides": true, "hover_actions": true, "secondary_action_id": "q", "secondary_label": "@", "tertiary_action_id": "c", "tertiary_icon": "copy"}},
					{ID: "i1", Kind: contractsdui.NodeListItem, ActionID: "toggle_dir:cmd", Props: map[string]any{"title": "cmd", "dense": true, "chevron": "right", "icon": "folder", "title_weight": "medium", "depth": 0, "tree_guides": true, "hover_actions": true, "secondary_action_id": "q", "secondary_label": "@", "tertiary_action_id": "c", "tertiary_icon": "copy"}},
					{ID: "i2", Kind: contractsdui.NodeListItem, ActionID: "toggle_dir:internal", Props: map[string]any{"title": "internal", "dense": true, "chevron": "down", "icon": "folder_open", "title_weight": "medium", "dot_tone": "warning", "depth": 0, "tree_guides": true, "hover_actions": true, "secondary_action_id": "q", "secondary_label": "@", "tertiary_action_id": "c", "tertiary_icon": "copy"}},
					{ID: "i3", Kind: contractsdui.NodeListItem, ActionID: "toggle_dir:internal/ui", Props: map[string]any{"title": "ui", "dense": true, "chevron": "down", "icon": "folder_open", "title_weight": "medium", "dot_tone": "warning", "depth": 1, "tree_guides": true, "hover_actions": true, "secondary_action_id": "q", "secondary_label": "@", "tertiary_action_id": "c", "tertiary_icon": "copy"}},
					{ID: "i4", Kind: contractsdui.NodeListItem, ActionID: "open_file:internal/ui/chat.go", Tone: contractsdui.ToneWarning, Props: map[string]any{"title": "chat.go", "dense": true, "chevron": "spacer", "icon": "file_go", "title_weight": "regular", "selected": true, "meta": "M", "meta_badge": true, "depth": 2, "tree_guides": true, "hover_actions": true, "secondary_action_id": "q", "secondary_label": "@", "tertiary_action_id": "c", "tertiary_icon": "copy"}},
					{ID: "i5", Kind: contractsdui.NodeListItem, ActionID: "open_file:internal/ui/new.go", Tone: contractsdui.ToneSuccess, Props: map[string]any{"title": "new_panel.go", "dense": true, "chevron": "spacer", "icon": "file_go", "title_weight": "regular", "meta": "A", "meta_badge": true, "depth": 2, "tree_guides": true, "hover_actions": true, "secondary_action_id": "q", "secondary_label": "@", "tertiary_action_id": "c", "tertiary_icon": "copy"}},
					{ID: "i6", Kind: contractsdui.NodeListItem, ActionID: "open_file:.gitignore", Props: map[string]any{"title": ".gitignore", "dense": true, "chevron": "spacer", "icon": "file_git", "title_weight": "regular", "muted_title": true, "depth": 0, "tree_guides": true, "hover_actions": true, "secondary_action_id": "q", "secondary_label": "@", "tertiary_action_id": "c", "tertiary_icon": "copy"}},
					{ID: "i7", Kind: contractsdui.NodeListItem, ActionID: "open_file:AGENTS.md", Props: map[string]any{"title": "AGENTS.md", "dense": true, "chevron": "spacer", "icon": "file_md", "title_weight": "regular", "depth": 0, "tree_guides": true, "hover_actions": true, "secondary_action_id": "q", "secondary_label": "@", "tertiary_action_id": "c", "tertiary_icon": "copy"}},
					{ID: "i8", Kind: contractsdui.NodeListItem, ActionID: "open_file:go.mod", Props: map[string]any{"title": "go.mod", "dense": true, "chevron": "spacer", "icon": "file_go", "title_weight": "regular", "depth": 0, "tree_guides": true, "hover_actions": true, "secondary_action_id": "q", "secondary_label": "@", "tertiary_action_id": "c", "tertiary_icon": "copy"}},
					{ID: "i9", Kind: contractsdui.NodeListItem, ActionID: "open_file:go.sum", Props: map[string]any{"title": "go.sum", "dense": true, "chevron": "spacer", "icon": "file_lock", "title_weight": "regular", "muted_title": true, "depth": 0, "tree_guides": true, "hover_actions": true, "secondary_action_id": "q", "secondary_label": "@", "tertiary_action_id": "c", "tertiary_icon": "copy"}},
					{ID: "i10", Kind: contractsdui.NodeListItem, ActionID: "open_file:Makefile", Props: map[string]any{"title": "Makefile", "dense": true, "chevron": "spacer", "icon": "file_shell", "title_weight": "regular", "depth": 0, "tree_guides": true, "hover_actions": true, "secondary_action_id": "q", "secondary_label": "@", "tertiary_action_id": "c", "tertiary_icon": "copy"}},
					{ID: "i11", Kind: contractsdui.NodeListItem, ActionID: "open_file:mygo.json", Props: map[string]any{"title": "mygo.json", "dense": true, "chevron": "spacer", "icon": "file_json", "title_weight": "regular", "depth": 0, "tree_guides": true, "hover_actions": true, "secondary_action_id": "q", "secondary_label": "@", "tertiary_action_id": "c", "tertiary_icon": "copy"}},
					{ID: "i12", Kind: contractsdui.NodeListItem, ActionID: "open_file:README.md", Props: map[string]any{"title": "README.md", "dense": true, "chevron": "spacer", "icon": "file_md", "title_weight": "regular", "depth": 0, "tree_guides": true, "hover_actions": true, "secondary_action_id": "q", "secondary_label": "@", "tertiary_action_id": "c", "tertiary_icon": "copy"}},
				},
			},
		},
	}

	for _, tc := range []struct {
		name string
		dark bool
	}{
		{"light", false},
		{"dark", true},
	} {
		pal := components.NewPalette(tc.dark)
		vs := NewViewState("visual:"+tc.name, "mycode-file-explorer", "inspector:files")
		tester := ui.NewTester(func() {
			ui.Current().SetTheme(components.UITheme(pal))
			ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.Surface), s.Padding(10)).Children(func() {
				RenderNode(RenderOptions{
					Palette:  pal,
					Locale:   "zh-Hans",
					ScopeKey: "visual:" + tc.name,
					PluginID: "mycode-file-explorer",
					ViewID:   "inspector:files",
					State:    vs,
				}, root)
			})
		}, 320, 620)
		if !tester.HasText("mymail") || !tester.HasText("chat.go") || !tester.HasText("mygo.json") {
			t.Fatalf("%s: expected rendered tree text, got %q", tc.name, tester.Texts())
		}
		if outDir != "" {
			if err := os.MkdirAll(outDir, 0o755); err != nil {
				t.Fatalf("mkdir %s: %v", outDir, err)
			}
			f, err := os.Create(filepath.Join(outDir, "file-explorer-"+tc.name+".png"))
			if err != nil {
				t.Fatalf("create png: %v", err)
			}
			if err := png.Encode(f, tester.Image()); err != nil {
				_ = f.Close()
				t.Fatalf("encode png: %v", err)
			}
			_ = f.Close()
		}
	}
}

func TestSDUIIMChannelsPrimitives(t *testing.T) {
	pal := components.NewPalette(false)
	for _, iconKey := range []string{
		"im_wechat", "im_feishu", "im_dingtalk", "im_wecom", "im_qq",
		"im_slack", "im_telegram", "im_discord", "im_whatsapp",
		"qr_code", "key", "settings", "shield", "send", "plug", "trash", "power", "check_circle",
	} {
		if svg, _, ok := resolveSDUIIcon(iconKey, pal); !ok || svg == nil {
			t.Fatalf("expected SDUI icon %q to resolve", iconKey)
		}
	}

	var pickedAction string
	var pickedDir any
	vs := NewViewState("im-prim", "mycode-im-channels", "settings:channels")
	root := &contractsdui.UINode{
		ID:   "im-split",
		Kind: contractsdui.NodeSplitPane,
		Props: map[string]any{
			"left_width": 176.0,
			"gap":        16.0,
		},
		Children: []contractsdui.UINode{
			{
				ID:    "im-rail",
				Kind:  contractsdui.NodeColumn,
				Props: map[string]any{"gap": 6.0},
				Children: []contractsdui.UINode{
					{ID: "ch-feishu", Kind: contractsdui.NodeListItem, ActionID: "select:feishu", Props: map[string]any{"title": "飞书", "icon": "im_feishu", "variant": "channel_pill", "selected": true, "meta": "2", "meta_badge": true}},
					{ID: "ch-wechat", Kind: contractsdui.NodeListItem, ActionID: "select:wechat", Props: map[string]any{"title": "微信", "icon": "im_wechat", "variant": "channel_pill", "selected": false}},
				},
			},
			{
				ID:    "im-body",
				Kind:  contractsdui.NodeColumn,
				Props: map[string]any{"gap": 10.0},
				Children: []contractsdui.UINode{
					{
						ID:    "im-actions",
						Kind:  contractsdui.NodeRow,
						Props: map[string]any{"gap": 8.0, "align": "center"},
						Children: []contractsdui.UINode{
							{ID: "btn-qr", Kind: contractsdui.NodeButton, ActionID: "open_qr", Props: map[string]any{"label": "扫码接入机器人", "variant": "accent", "icon": "qr_code"}},
							{ID: "btn-manual", Kind: contractsdui.NodeButton, ActionID: "open_manual", Props: map[string]any{"label": "手动接入", "variant": "secondary", "icon": "key"}},
						},
					},
					{
						ID:   "bot-card",
						Kind: contractsdui.NodeCard,
						Props: map[string]any{
							"variant":       "tonal",
							"title":         "飞书助手",
							"subtitle":      "cli_aaf4••••dcdd",
							"subtitle_mono": true,
							"icon":          "im_feishu",
							"icon_size":     32.0,
							"badge":         "运行正常",
							"badge_tone":    "success",
							"badge_dot":     true,
						},
						Children: []contractsdui.UINode{
							{
								ID:       "btn-pick-ws",
								Kind:     contractsdui.NodeButton,
								ActionID: "set_ws:bot-1",
								BindKey:  "ws_bot_1",
								Props:    map[string]any{"label": "选择目录", "variant": "link", "picker": "folder"},
							},
							{
								ID:       "btn-rm",
								Kind:     contractsdui.NodeButton,
								ActionID: "remove:bot-1",
								Props:    map[string]any{"label": "移除接入", "variant": "danger_outline"},
							},
						},
					},
				},
			},
		},
	}

	tester := ui.NewTester(func() {
		ui.Current().SetTheme(components.UITheme(pal))
		RenderNode(RenderOptions{
			Palette:  pal,
			Locale:   "zh-Hans",
			ScopeKey: "im-prim",
			PluginID: "mycode-im-channels",
			ViewID:   "settings:channels",
			State:    vs,
			OnPickFolder: func(_ string, done func(string)) {
				done("/Users/demo/mycode")
			},
			OnAction: func(actionID string, formValues map[string]any) {
				pickedAction = actionID
				pickedDir = formValues["ws_bot_1"]
			},
		}, root)
	}, 760, 520)

	for _, want := range []string{"飞书", "微信", "扫码接入机器人", "手动接入", "飞书助手", "运行正常", "选择目录", "移除接入"} {
		if !tester.HasText(want) {
			t.Fatalf("missing rendered text %q; got %v", want, tester.Texts())
		}
	}
	if err := tester.Click("选择目录"); err != nil {
		t.Fatalf("click 选择目录: %v", err)
	}
	if pickedAction != "set_ws:bot-1" || pickedDir != "/Users/demo/mycode" {
		t.Fatalf("expected set_ws:bot-1 with /Users/demo/mycode, got action=%q dir=%v", pickedAction, pickedDir)
	}

	if outDir := os.Getenv("MYCODE_SDUI_VISUAL_DIR"); outDir != "" {
		showcase := &contractsdui.UINode{
			ID:    "im-vis-root",
			Kind:  contractsdui.NodeColumn,
			Props: map[string]any{"gap": 14.0},
			Children: []contractsdui.UINode{
				{
					ID:    "im-vis-split",
					Kind:  contractsdui.NodeSplitPane,
					Props: map[string]any{"left_width": 176.0, "gap": 16.0},
					Children: []contractsdui.UINode{
						{
							ID:    "im-vis-rail",
							Kind:  contractsdui.NodeColumn,
							Props: map[string]any{"gap": 7.0},
							Children: []contractsdui.UINode{
								{ID: "p-wx", Kind: contractsdui.NodeListItem, ActionID: "s:wx", Props: map[string]any{"title": "微信", "icon": "im_wechat", "variant": "channel_pill"}},
								{ID: "p-fs", Kind: contractsdui.NodeListItem, ActionID: "s:fs", Tone: contractsdui.ToneAccent, Props: map[string]any{"title": "飞书", "icon": "im_feishu", "variant": "channel_pill", "selected": true, "meta": "2", "meta_badge": true}},
								{ID: "p-dt", Kind: contractsdui.NodeListItem, ActionID: "s:dt", Props: map[string]any{"title": "钉钉", "icon": "im_dingtalk", "variant": "channel_pill"}},
								{ID: "p-wc", Kind: contractsdui.NodeListItem, ActionID: "s:wc", Props: map[string]any{"title": "企业微信", "icon": "im_wecom", "variant": "channel_pill"}},
								{ID: "p-qq", Kind: contractsdui.NodeListItem, ActionID: "s:qq", Props: map[string]any{"title": "QQ", "icon": "im_qq", "variant": "channel_pill"}},
								{ID: "p-sl", Kind: contractsdui.NodeListItem, ActionID: "s:sl", Props: map[string]any{"title": "Slack", "icon": "im_slack", "variant": "channel_pill"}},
								{ID: "p-tg", Kind: contractsdui.NodeListItem, ActionID: "s:tg", Tone: contractsdui.ToneAccent, Props: map[string]any{"title": "Telegram", "icon": "im_telegram", "variant": "channel_pill", "meta": "1", "meta_badge": true}},
								{ID: "p-dc", Kind: contractsdui.NodeListItem, ActionID: "s:dc", Props: map[string]any{"title": "Discord", "icon": "im_discord", "variant": "channel_pill"}},
								{ID: "p-wa", Kind: contractsdui.NodeListItem, ActionID: "s:wa", Props: map[string]any{"title": "WhatsApp", "icon": "im_whatsapp", "variant": "channel_pill"}},
							},
						},
						{
							ID:    "im-vis-right",
							Kind:  contractsdui.NodeColumn,
							Props: map[string]any{"gap": 12.0},
							Children: []contractsdui.UINode{
								{
									ID:    "im-vis-bar",
									Kind:  contractsdui.NodeRow,
									Props: map[string]any{"gap": 8.0, "justify": "space-between", "align": "center"},
									Children: []contractsdui.UINode{
										{
											ID:    "im-vis-btns",
											Kind:  contractsdui.NodeRow,
											Props: map[string]any{"gap": 8.0, "align": "center"},
											Children: []contractsdui.UINode{
												{ID: "b-qr", Kind: contractsdui.NodeButton, ActionID: "qr", Props: map[string]any{"label": "扫码接入机器人", "variant": "accent", "icon": "qr_code"}},
												{ID: "b-man", Kind: contractsdui.NodeButton, ActionID: "man", Props: map[string]any{"label": "手动接入", "variant": "secondary", "icon": "key"}},
											},
										},
										{ID: "b-stat", Kind: contractsdui.NodeStatusPill, Tone: contractsdui.ToneSuccess, Props: map[string]any{"label": "3 / 3 在线"}},
									},
								},
								{ID: "im-vis-h", Kind: contractsdui.NodeText, Props: map[string]any{"text": "已接入的机器人", "size": 13.5, "weight": "semibold"}},
								{
									ID:   "im-vis-bot1",
									Kind: contractsdui.NodeCard,
									Props: map[string]any{
										"variant": "tonal", "icon": "im_feishu", "icon_size": 34.0,
										"title": "研发代码助手", "subtitle": "cli_aaf4••••dcdd", "subtitle_mono": true,
										"badge": "运行正常", "badge_tone": "success", "badge_dot": true,
									},
									Children: []contractsdui.UINode{
										{
											ID: "im-vis-g1", Kind: contractsdui.NodeGrid, Props: map[string]any{"columns": 2.0, "gap": 10.0},
											Children: []contractsdui.UINode{
												{ID: "g1a", Kind: contractsdui.NodeInset, Children: []contractsdui.UINode{
													{ID: "g1a-l", Kind: contractsdui.NodeText, Props: map[string]any{"text": "消息通道", "size": 11.0, "muted": true}},
													{ID: "g1a-v", Kind: contractsdui.NodeText, Props: map[string]any{"text": "长连接", "size": 13.0, "weight": "semibold"}},
												}},
												{ID: "g1b", Kind: contractsdui.NodeInset, Children: []contractsdui.UINode{
													{ID: "g1b-l", Kind: contractsdui.NodeText, Props: map[string]any{"text": "最近检查", "size": 11.0, "muted": true}},
													{ID: "g1b-v", Kind: contractsdui.NodeText, Props: map[string]any{"text": "14:52:08", "size": 13.0, "weight": "semibold", "mono": true}},
												}},
											},
										},
										{
											ID: "im-vis-ws1", Kind: contractsdui.NodeInset, Children: []contractsdui.UINode{
												{ID: "ws1-r", Kind: contractsdui.NodeRow, Props: map[string]any{"justify": "space-between", "align": "center"}, Children: []contractsdui.UINode{
													{ID: "ws1-l", Kind: contractsdui.NodeText, Props: map[string]any{"text": "当前工作区", "size": 11.0, "muted": true}},
													{ID: "ws1-p", Kind: contractsdui.NodeButton, ActionID: "pick", Props: map[string]any{"label": "选择目录", "variant": "link", "picker": "folder"}},
												}},
												{ID: "ws1-v", Kind: contractsdui.NodeText, Props: map[string]any{"text": "/Users/wfu/Documents/GPT/mycode", "size": 12.5, "weight": "medium", "mono": true}},
											},
										},
										{
											ID: "im-vis-ft1", Kind: contractsdui.NodeRow, Props: map[string]any{"justify": "space-between", "align": "center"},
											Children: []contractsdui.UINode{
												{ID: "ft1-l", Kind: contractsdui.NodeRow, Props: map[string]any{"gap": 6.0}, Children: []contractsdui.UINode{
													{ID: "ft1-cfg", Kind: contractsdui.NodeButton, ActionID: "cfg", Props: map[string]any{"label": "更多设置", "variant": "ghost", "icon": "settings"}},
													{ID: "ft1-run", Kind: contractsdui.NodeButton, ActionID: "run", Props: map[string]any{"label": "暂停", "variant": "ghost", "icon": "power"}},
												}},
												{ID: "ft1-r", Kind: contractsdui.NodeRow, Props: map[string]any{"gap": 8.0}, Children: []contractsdui.UINode{
													{ID: "ft1-chk", Kind: contractsdui.NodeButton, ActionID: "chk", Props: map[string]any{"label": "检查连接", "variant": "secondary"}},
													{ID: "ft1-rm", Kind: contractsdui.NodeButton, ActionID: "rm", Props: map[string]any{"label": "移除接入", "variant": "danger_outline"}},
												}},
											},
										},
									},
								},
							},
						},
					},
				},
			},
		}
		for _, mode := range []struct {
			name string
			dark bool
		}{{"light", false}, {"dark", true}} {
			p := components.NewPalette(mode.dark)
			vss := NewViewState("im-vis-"+mode.name, "mycode-im-channels", "settings:channels")
			tt := ui.NewTester(func() {
				ui.Current().SetTheme(components.UITheme(p))
				ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Surface), s.Padding(18)).Children(func() {
					RenderNode(RenderOptions{Palette: p, Locale: "zh-Hans", ScopeKey: "im-vis-" + mode.name, PluginID: "mycode-im-channels", ViewID: "settings:channels", State: vss}, showcase)
				})
			}, 760, 560)
			_ = os.MkdirAll(outDir, 0o755)
			f, err := os.Create(filepath.Join(outDir, "im-channels-"+mode.name+".png"))
			if err == nil {
				_ = png.Encode(f, tt.Image())
				_ = f.Close()
			}
		}
	}
}

func TestSDUIPromptLibraryPrimitivesAndFlexSpacer(t *testing.T) {
	pal := components.NewPalette(false)
	for _, iconName := range []string{"plus", "edit", "star", "star_filled", "grid", "list"} {
		if svg, _, ok := resolveSDUIIcon(iconName, pal); !ok || svg == nil {
			t.Fatalf("expected SDUI icon %q to resolve cleanly", iconName)
		}
	}

	vs := NewViewState("prompt-lib-test", "mycode-prompt-library", "settings:manage")
	var lastAction string
	var lastMode any

	root := &contractsdui.UINode{
		ID:    "prompt-root",
		Kind:  contractsdui.NodeColumn,
		Props: map[string]any{"gap": 12.0},
		Children: []contractsdui.UINode{
			{
				ID:    "prompt-toolbar",
				Kind:  contractsdui.NodeRow,
				Props: map[string]any{"justify": "space-between", "align": "center", "gap": 10.0},
				Children: []contractsdui.UINode{
					{
						ID:       "prompt-view-seg",
						Kind:     contractsdui.NodeSegmented,
						BindKey:  "view_mode",
						ActionID: "set_view_mode",
						Props: map[string]any{
							"options":  []any{map[string]any{"zh-Hans": "卡片", "en": "Cards"}, map[string]any{"zh-Hans": "列表", "en": "List"}},
							"selected": 0,
						},
					},
					{
						ID:       "btn-new",
						Kind:     contractsdui.NodeButton,
						ActionID: "toggle_editor",
						Props:    map[string]any{"label": "新建模板", "variant": "primary", "icon": "plus"},
					},
				},
			},
			{
				ID:    "prompt-grid",
				Kind:  contractsdui.NodeGrid,
				Props: map[string]any{"columns": 2.0, "gap": 12.0},
				Children: []contractsdui.UINode{
					{
						ID:   "c1",
						Kind: contractsdui.NodeCard,
						Props: map[string]any{
							"title": "PR 代码评审", "subtitle": "内置模板 · 96 字",
							"badge": "评审", "badge_tone": "accent",
							"icon": "shield", "icon_size": 18.0, "fill_height": true, "header_divider": true,
						},
						Children: []contractsdui.UINode{
							{ID: "c1-desc", Kind: contractsdui.NodeText, Props: map[string]any{"text": "全面审查当前 git diff 改动。", "size": 12.0, "muted": true}},
							{ID: "c1-sp", Kind: contractsdui.NodeSpacer, Props: map[string]any{"grow": true}},
							{
								ID: "c1-acts", Kind: contractsdui.NodeRow, Props: map[string]any{"justify": "space-between", "align": "center"},
								Children: []contractsdui.UINode{
									{ID: "c1-fav", Kind: contractsdui.NodeButton, ActionID: "fav:c1", Tone: contractsdui.ToneWarning, Props: map[string]any{"variant": "icon", "icon": "star_filled", "tooltip": "取消收藏"}},
									{ID: "c1-ins", Kind: contractsdui.NodeButton, ActionID: "insert:c1", Props: map[string]any{"label": "插入", "variant": "primary", "icon": "send"}},
								},
							},
						},
					},
					{
						ID:   "c2",
						Kind: contractsdui.NodeCard,
						Props: map[string]any{
							"title": "单元测试生成", "subtitle": "内置模板 · 108 字",
							"badge": "测试", "badge_tone": "success",
							"icon": "check_circle", "icon_size": 18.0, "fill_height": true, "header_divider": true,
						},
						Children: []contractsdui.UINode{
							{ID: "c2-desc", Kind: contractsdui.NodeText, Props: map[string]any{"text": "按表驱动结构编写覆盖主流程、边界输入与错误分支的高质量测试代码，确保测试隔离且可重复运行。", "size": 12.0, "muted": true}},
							{ID: "c2-sp", Kind: contractsdui.NodeSpacer, Props: map[string]any{"grow": true}},
							{
								ID: "c2-acts", Kind: contractsdui.NodeRow, Props: map[string]any{"justify": "space-between", "align": "center"},
								Children: []contractsdui.UINode{
									{ID: "c2-fav", Kind: contractsdui.NodeButton, ActionID: "fav:c2", Props: map[string]any{"variant": "icon", "icon": "star", "tooltip": "加入收藏"}},
									{ID: "c2-ins", Kind: contractsdui.NodeButton, ActionID: "insert:c2", Props: map[string]any{"label": "插入", "variant": "primary", "icon": "send"}},
								},
							},
						},
					},
				},
			},
		},
	}

	tester := ui.NewTester(func() {
		ui.Current().SetTheme(components.UITheme(pal))
		RenderNode(RenderOptions{
			Palette:  pal,
			Locale:   "zh-Hans",
			ScopeKey: "prompt-lib-test",
			PluginID: "mycode-prompt-library",
			ViewID:   "settings:manage",
			State:    vs,
			OnAction: func(actionID string, formValues map[string]any) {
				lastAction = actionID
				lastMode = formValues["view_mode"]
			},
		}, root)
	}, 760, 480)

	for _, want := range []string{"卡片", "列表", "新建模板", "PR 代码评审", "单元测试生成", "插入"} {
		if !tester.HasText(want) {
			t.Fatalf("missing rendered text %q; got %v", want, tester.Texts())
		}
	}
	if err := tester.Click("列表"); err != nil {
		t.Fatalf("click 列表 segmented option: %v", err)
	}
	if lastAction != "set_view_mode" || lastMode != 1 {
		t.Fatalf("expected set_view_mode with view_mode=1, got action=%q mode=%v", lastAction, lastMode)
	}
}

func TestScheduledTasksSixQuietCardsButtonAlignment(t *testing.T) {
	dumpPath := os.Getenv("MYCODE_LOAD_SCHED_SDUI")
	if dumpPath == "" {
		t.Skip("MYCODE_LOAD_SCHED_SDUI not set")
	}
	raw, err := os.ReadFile(dumpPath)
	if err != nil {
		t.Fatalf("read dumped SDUI: %v", err)
	}
	var resp contractsdui.UIResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal dumped SDUI: %v", err)
	}

	renderTheme := func(dark bool, outName string) {
		pal := components.NewPalette(dark)
		vs := NewViewState("sched-qa", "mycode-scheduled-tasks", "page:tasks")
		tester := ui.NewTester(func() {
			ui.Current().SetTheme(components.UITheme(pal))
			ui.ScrollView().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.Background), s.Padding(20, 24)).Children(func() {
				RenderNode(RenderOptions{
					Palette:  pal,
					Locale:   "zh-Hans",
					ScopeKey: "sched-qa",
					PluginID: "mycode-scheduled-tasks",
					ViewID:   "page:tasks",
					State:    vs,
				}, resp.Root)
			})
		}, 1080, 1060)
		tester.SetDark(dark)
		tester.Frame()

		// Verify all 6 template titles render without missing entries.
		for _, want := range []string{
			"每日代码巡检与晨报",
			"核心测试与静态检查巡检",
			"依赖安全与过时版本审计",
			"PR、分支与 Worktree 清理提醒",
			"周报与 Changelog 自动草拟",
			"单次延时复查与验收提醒",
		} {
			if !tester.HasText(want) {
				t.Fatalf("missing template title %q in rendered scheduled-tasks page", want)
			}
		}

		// Verify all 6 "一键创建" and "套用编辑" buttons exist.
		createCnt, editCnt := 0, 0
		for _, txt := range tester.Texts() {
			if txt == "一键创建" {
				createCnt++
			}
			if txt == "套用编辑" {
				editCnt++
			}
		}
		if createCnt != 6 || editCnt != 6 {
			t.Fatalf("expected 6 一键创建 and 6 套用编辑 buttons, got %d and %d", createCnt, editCnt)
		}

		if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
			f, err := os.Create(filepath.Join(dir, outName))
			if err != nil {
				t.Fatalf("create screenshot: %v", err)
			}
			_ = png.Encode(f, tester.Image())
			_ = f.Close()
		}
	}

	renderTheme(false, "scheduled-tasks-templates-light.png")
	renderTheme(true, "scheduled-tasks-templates-dark.png")
}

func TestCapsuleBreathingDotPulse(t *testing.T) {
	pal := components.NewPalette(false)

	buildTester := func(node *contractsdui.UINode, claimed map[string]bool) *ui.Tester {
		return ui.NewTester(func() {
			ui.Current().SetTheme(components.UITheme(pal))
			ui.Current().SetMotion(ui.MotionFull)
			RenderNode(RenderOptions{
				Palette:        pal,
				Locale:         "zh-Hans",
				ScopeKey:       "slot:pulse-test",
				PluginID:       "mycode-live-tasks",
				ViewID:         "slot:topbar.right.actions",
				ClaimedMetrics: claimed,
			}, node)
		}, 320, 64)
	}

	// 1. Idle capsule (dot_pulse=false): no active animation loop.
	idleNode := &contractsdui.UINode{
		ID:       "lt-topbar-cap",
		Kind:     contractsdui.NodeButton,
		ActionID: "toggle_popover",
		Props: map[string]any{
			"label":      "0 运行",
			"variant":    "capsule",
			"dot_tone":   "neutral",
			"metric_key": contractsdui.MetricKeyRunningCount,
		},
	}
	idleTester := buildTester(idleNode, nil)
	if idleTester.Animating() {
		t.Fatalf("expected idle capsule dot not to run breathing animation loop")
	}

	// 2. Running capsule (dot_pulse=true): active GPU breathing loop runs.
	runNode := &contractsdui.UINode{
		ID:       "lt-topbar-cap",
		Kind:     contractsdui.NodeButton,
		ActionID: "toggle_popover",
		Tone:     contractsdui.ToneWarning,
		Props: map[string]any{
			"label":      "1 运行",
			"variant":    "capsule",
			"dot_tone":   "warning",
			"dot_pulse":  true,
			"metric_key": contractsdui.MetricKeyRunningCount,
		},
	}
	runTester := buildTester(runNode, nil)
	if !runTester.Animating() {
		t.Fatalf("expected running capsule with dot_pulse=true to drive breathing animation")
	}

	// 3. Segmented capsule: breathes when standalone, stops breathing when running_count is deduplicated.
	segNode := &contractsdui.UINode{
		ID:       "su-topbar-cap",
		Kind:     contractsdui.NodeButton,
		ActionID: "toggle_steps_popover",
		Props: map[string]any{
			"label":   "1 运行 · 180.4 t/s",
			"variant": "capsule",
			"segments": []any{
				map[string]any{
					"text":       "1 运行",
					"metric_key": contractsdui.MetricKeyRunningCount,
					"dot_color":  "#F59E0B",
					"dot_pulse":  true,
				},
				map[string]any{
					"text":       "180.4 t/s",
					"metric_key": contractsdui.MetricKeyStepSpeed,
					"tone":       "success",
				},
			},
		},
	}
	segStandalone := buildTester(segNode, nil)
	if !segStandalone.Animating() {
		t.Fatalf("expected standalone segmented running dot to breathe")
	}
	segDedup := buildTester(segNode, map[string]bool{contractsdui.MetricKeyRunningCount: true})
	if segDedup.Animating() {
		t.Fatalf("expected deduplicated segmented capsule without running dot not to animate")
	}
}

func TestKeyValueRowCopyableIcon(t *testing.T) {
	pal := components.NewPalette(true)
	var copied []string
	root := &contractsdui.UINode{
		ID:   "kv-copy-root",
		Kind: contractsdui.NodeColumn,
		Children: []contractsdui.UINode{
			{
				ID:   "kv-url",
				Kind: contractsdui.NodeKeyValueRow,
				Tone: contractsdui.ToneAccent,
				Props: map[string]any{
					"label":     "当前连接地址",
					"value":     "https://mycode.navfirst.com/h/host-123",
					"mono":      true,
					"copyable":  true,
					"copy_text": "https://mycode.navfirst.com/h/host-123",
				},
			},
			{
				ID:   "kv-lan",
				Kind: contractsdui.NodeKeyValueRow,
				Tone: contractsdui.ToneSuccess,
				Props: map[string]any{
					"label":    "局域网实时同步",
					"value":    "http://172.20.10.5:8420",
					"pill":     true,
					"copyable": true,
				},
			},
			{
				ID:   "kv-empty",
				Kind: contractsdui.NodeKeyValueRow,
				Props: map[string]any{
					"label":    "中转主机标识",
					"value":    "—",
					"copyable": true,
				},
			},
		},
	}

	tester := ui.NewTester(func() {
		ui.Current().SetTheme(components.UITheme(pal))
		RenderNode(RenderOptions{
			Palette:   pal,
			Locale:    "zh-Hans",
			ScopeKey:  "kv-copy-test",
			PluginID:  "mycode-mobile-sync",
			ViewID:    "settings:mobile",
			CopyLabel: "复制",
			OnCopyText: func(text string) {
				copied = append(copied, text)
			},
		}, root)
	}, 620, 240)

	if err := tester.Click("复制 当前连接地址"); err != nil {
		t.Fatalf("click copy url icon: %v", err)
	}
	if err := tester.Click("复制 局域网实时同步"); err != nil {
		t.Fatalf("click copy lan pill icon: %v", err)
	}
	if _, ok := tester.Find("复制 中转主机标识"); ok {
		t.Fatalf("expected placeholder \"—\" row not to mount copy button")
	}
	if len(copied) != 2 || copied[0] != "https://mycode.navfirst.com/h/host-123" || copied[1] != "http://172.20.10.5:8420" {
		t.Fatalf("unexpected copied values: %q", copied)
	}
}

func TestRenderNodeDragTopHeaderAndRowProp(t *testing.T) {
	pal := components.NewPalette(false)
	var actions []string
	root := &contractsdui.UINode{
		ID:    "drag-root",
		Kind:  contractsdui.NodeColumn,
		Props: map[string]any{"gap": 12},
		Children: []contractsdui.UINode{
			{
				ID:    "top-hdr",
				Kind:  contractsdui.NodeRow,
				Props: map[string]any{"justify": "between", "align": "center"},
				Children: []contractsdui.UINode{
					{ID: "hdr-title", Kind: contractsdui.NodeText, Props: map[string]any{"text": "顶部标题"}},
					{ID: "hdr-btn", Kind: contractsdui.NodeButton, ActionID: "hdr_click", Props: map[string]any{"label": "操作按钮"}},
				},
			},
			{
				ID:    "body-row",
				Kind:  contractsdui.NodeRow,
				Props: map[string]any{"justify": "between", "align": "center"},
				Children: []contractsdui.UINode{
					{ID: "body-txt", Kind: contractsdui.NodeText, Props: map[string]any{"text": "普通内容行"}},
				},
			},
			{
				ID:    "explicit-drag-row",
				Kind:  contractsdui.NodeRow,
				Props: map[string]any{"drag_window": true},
				Children: []contractsdui.UINode{
					{ID: "explicit-txt", Kind: contractsdui.NodeText, Props: map[string]any{"text": "显式可拖行"}},
				},
			},
		},
	}

	tester := ui.NewTester(func() {
		ui.Current().SetTheme(components.UITheme(pal))
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12)).Children(func() {
			RenderNode(RenderOptions{
				Palette:       pal,
				Locale:        "zh-Hans",
				ScopeKey:      "drag-header-test",
				PluginID:      "demo",
				ViewID:        "page:main",
				DragTopHeader: true,
				OnAction: func(actionID string, _ map[string]any) {
					actions = append(actions, actionID)
				},
			}, root)
		})
	}, 600, 240)
	tester.Frame()

	titleRect, ok := tester.Find("顶部标题")
	if !ok {
		t.Fatalf("missing 顶部标题")
	}
	btnRect, ok := tester.Find("操作按钮")
	if !ok {
		t.Fatalf("missing 操作按钮")
	}
	midHeader := ui.Point{X: (titleRect.X + titleRect.W + btnRect.X) / 2, Y: titleRect.Center().Y}
	if !tester.DragRegionAt(midHeader) {
		t.Fatalf("expected DragRegionAt(%v)=true for DragTopHeader row", midHeader)
	}
	tester.ClickAt(midHeader)
	if tester.WindowDrags() != 1 {
		t.Fatalf("expected 1 WindowDrag on top header empty space, got %d", tester.WindowDrags())
	}

	tester.ClickAt(btnRect.Center())
	if tester.WindowDrags() != 1 {
		t.Fatalf("button inside draggable header must not trigger WindowDrag, got %d", tester.WindowDrags())
	}
	if len(actions) != 1 || actions[0] != "hdr_click" {
		t.Fatalf("expected hdr_click action, got %q", actions)
	}

	bodyRect, ok := tester.Find("普通内容行")
	if !ok {
		t.Fatalf("missing 普通内容行")
	}
	if tester.DragRegionAt(bodyRect.Center()) {
		t.Fatalf("ordinary second row must not be a drag region")
	}
	tester.ClickAt(bodyRect.Center())
	if tester.WindowDrags() != 1 {
		t.Fatalf("clicking ordinary second row must not trigger WindowDrag, got %d", tester.WindowDrags())
	}

	explicitRect, ok := tester.Find("显式可拖行")
	if !ok {
		t.Fatalf("missing 显式可拖行")
	}
	if !tester.DragRegionAt(explicitRect.Center()) {
		t.Fatalf("row with drag_window=true must be a drag region")
	}
	tester.ClickAt(explicitRect.Center())
	if tester.WindowDrags() != 2 {
		t.Fatalf("expected WindowDrag=2 after clicking explicit drag row, got %d", tester.WindowDrags())
	}
}

func TestWorkflowPreviewIconsAndOptionalRender(t *testing.T) {
	pal := components.NewPalette(false)
	for _, name := range []string{"arrow_left", "arrow_down", "clock", "layers", "code", "workflow", "bot", "git_branch"} {
		if svg, _, ok := resolveSDUIIcon(name, pal); !ok || svg == nil {
			t.Fatalf("expected SDUI icon %q to resolve", name)
		}
	}
	inDir := strings.TrimSpace(os.Getenv("MYCODE_PREVIEW_JSON_DIR"))
	outDir := strings.TrimSpace(os.Getenv("MYCODE_PREVIEW_OUT_DIR"))
	if inDir == "" || outDir == "" {
		return
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", outDir, err)
	}
	cases := []struct {
		file string
		name string
		w, h float32
		dark bool
	}{
		{"embedded_triad.json", "embedded_triad_light.png", 1080, 1220, false},
		{"embedded_diamond.json", "embedded_diamond_dark.png", 1080, 1580, true},
		{"settings_triad.json", "settings_triad_light.png", 800, 1620, false},
	}
	for _, tc := range cases {
		raw, err := os.ReadFile(filepath.Join(inDir, tc.file))
		if err != nil {
			t.Fatalf("read %s: %v", tc.file, err)
		}
		var root contractsdui.UINode
		if err := json.Unmarshal(raw, &root); err != nil {
			t.Fatalf("unmarshal %s: %v", tc.file, err)
		}
		p := components.NewPalette(tc.dark)
		vs := NewViewState("wf-qa:"+tc.name, "mycode-workflow-templates", "settings:embedded")
		tester := ui.NewTester(func() {
			ui.Current().SetTheme(components.UITheme(p))
			ui.ScrollView().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Background), s.Padding(20, 24)).Children(func() {
				RenderNode(RenderOptions{
					Palette:  p,
					Locale:   "zh-Hans",
					ScopeKey: "wf-qa:" + tc.name,
					PluginID: "mycode-workflow-templates",
					ViewID:   "settings:embedded",
					State:    vs,
				}, &root)
			})
		}, tc.w, tc.h)
		tester.Frame()
		f, err := os.Create(filepath.Join(outDir, tc.name))
		if err != nil {
			t.Fatalf("create %s: %v", tc.name, err)
		}
		if err := png.Encode(f, tester.Image()); err != nil {
			_ = f.Close()
			t.Fatalf("encode %s: %v", tc.name, err)
		}
		_ = f.Close()
	}
}
