package sdui

import (
	"testing"

	"mycode/internal/components"
	contractsdui "mycode/internal/contract/sdui"

	"github.com/egoist/mygo/ui"
)

func TestViewStateControlledValueRevSync(t *testing.T) {
	vs := NewViewState("scope-1", "mycode-scheduled-tasks", "page:tasks")

	makeRoot := func(nameVal string, kindIdx int, enabled bool, rev int) *contractsdui.UINode {
		return &contractsdui.UINode{
			ID:   "root",
			Kind: contractsdui.NodeColumn,
			Children: []contractsdui.UINode{
				{
					ID:      "in-name",
					Kind:    contractsdui.NodeInput,
					BindKey: "name",
					Props:   map[string]any{"value": nameVal, "value_rev": rev},
				},
				{
					ID:      "seg-kind",
					Kind:    contractsdui.NodeSegmented,
					BindKey: "kind_idx",
					Props:   map[string]any{"options": []any{"Cron", "Every", "At"}, "selected": kindIdx, "value_rev": rev},
				},
				{
					ID:      "sw-en",
					Kind:    contractsdui.NodeSwitch,
					BindKey: "enabled",
					Props:   map[string]any{"label": "Enabled", "checked": enabled, "value_rev": rev},
				},
			},
		}
	}

	if err := vs.ApplyResponse(&contractsdui.UIResponse{Root: makeRoot("初始任务", 0, true, 1)}); err != nil {
		t.Fatalf("ApplyResponse rev 1: %v", err)
	}
	vals := vs.SnapshotFormValues()
	if vals["name"] != "初始任务" || vals["kind_idx"] != 0 || vals["enabled"] != true {
		t.Fatalf("unexpected rev 1 values: %+v", vals)
	}

	// Simulate user typing into the bound signal; re-rendering with the SAME value_rev must NOT overwrite user input.
	vs.StringSignal("name", "").Set("用户手动输入")
	if err := vs.ApplyResponse(&contractsdui.UIResponse{Root: makeRoot("初始任务", 0, true, 1)}); err != nil {
		t.Fatalf("ApplyResponse same rev: %v", err)
	}
	if got := vs.SnapshotFormValues()["name"]; got != "用户手动输入" {
		t.Fatalf("same value_rev overwrote user input: got %v", got)
	}

	// Bumping value_rev (e.g. clicking a template button) must overwrite cleanly.
	if err := vs.ApplyResponse(&contractsdui.UIResponse{Root: makeRoot("每日代码巡检", 1, false, 2)}); err != nil {
		t.Fatalf("ApplyResponse rev 2: %v", err)
	}
	vals = vs.SnapshotFormValues()
	if vals["name"] != "每日代码巡检" || vals["kind_idx"] != 1 || vals["enabled"] != false {
		t.Fatalf("expected rev 2 synced values, got %+v", vals)
	}
}

func TestSDUIFolderPickerAndDateTimePicker(t *testing.T) {
	vs := NewViewState("scope-pickers", "mycode-scheduled-tasks", "page:tasks")

	makeTree := func(runAt string, rev int) *contractsdui.UINode {
		return &contractsdui.UINode{
			ID:   "root",
			Kind: contractsdui.NodeColumn,
			Children: []contractsdui.UINode{
				{
					ID:       "proj",
					Kind:     contractsdui.NodeInput,
					BindKey:  "project",
					ActionID: "project_changed",
					Props: map[string]any{
						"label":        "目标项目 / 工作区目录",
						"picker":       "folder",
						"browse_label": "选择文件夹",
						"value":        "",
						"value_rev":    rev,
					},
				},
				{
					ID:      "run-at",
					Kind:    contractsdui.NodeInput,
					BindKey: "run_at",
					Props: map[string]any{
						"label":     "单次触发日期与时间",
						"picker":    "datetime",
						"value":     runAt,
						"timezone":  "Asia/Shanghai",
						"value_rev": rev,
					},
				},
			},
		}
	}

	if err := vs.ApplyResponse(&contractsdui.UIResponse{Root: makeTree("2026-12-15 09:30", 1)}); err != nil {
		t.Fatalf("ApplyResponse rev 1: %v", err)
	}

	var gotAction string
	var gotProject any
	pal := components.NewPalette(false)
	tester := ui.NewTester(func() {
		ui.Current().SetTheme(components.UITheme(pal))
		RenderNode(RenderOptions{
			Palette:  pal,
			Locale:   "zh-Hans",
			ScopeKey: "scope-pickers",
			PluginID: "mycode-scheduled-tasks",
			ViewID:   "page:tasks",
			State:    vs,
			OnPickFolder: func(_ string, onPicked func(path string)) {
				onPicked("/Users/demo/workspace-a")
			},
			OnAction: func(actionID string, vals map[string]any) {
				gotAction = actionID
				gotProject = vals["project"]
			},
		}, vs.Root.Get())
	}, 720, 420)
	tester.Frame()

	// Verify initial datetime value is captured cleanly.
	if got := vs.SnapshotFormValues()["run_at"]; got != "2026-12-15 09:30" {
		t.Fatalf("expected run_at=2026-12-15 09:30, got %v", got)
	}

	// Clicking "选择文件夹" invokes OnPickFolder, fills bound field, and fires ActionID.
	tester.Click("选择文件夹")
	tester.Frame()
	if gotAction != "project_changed" || gotProject != "/Users/demo/workspace-a" {
		t.Fatalf("expected folder pick action project_changed with /Users/demo/workspace-a, got action=%q project=%v", gotAction, gotProject)
	}
	if got := vs.SnapshotFormValues()["project"]; got != "/Users/demo/workspace-a" {
		t.Fatalf("expected stored project=/Users/demo/workspace-a, got %v", got)
	}

	// Bumping value_rev updates the datetime picker signal cleanly.
	if err := vs.ApplyResponse(&contractsdui.UIResponse{Root: makeTree("2026-12-20 18:15", 2)}); err != nil {
		t.Fatalf("ApplyResponse rev 2: %v", err)
	}
	if got := vs.SnapshotFormValues()["run_at"]; got != "2026-12-20 18:15" {
		t.Fatalf("expected updated run_at=2026-12-20 18:15, got %v", got)
	}
}

func TestViewStateSetRootIfChanged(t *testing.T) {
	vs := NewViewState("scope-eq", "mycode-step-usage", "popover:steps")
	makeNode := func(text string) *contractsdui.UINode {
		return &contractsdui.UINode{
			ID:   "root",
			Kind: contractsdui.NodeColumn,
			Children: []contractsdui.UINode{
				{ID: "lbl", Kind: contractsdui.NodeText, Props: map[string]any{"text": text}},
			},
		}
	}
	if !vs.SetRootIfChanged(makeNode("v1")) {
		t.Fatal("expected initial SetRootIfChanged to report changed")
	}
	firstPtr := vs.Root.Peek()
	if vs.SetRootIfChanged(makeNode("v1")) {
		t.Fatal("expected structurally identical tree to be deduplicated")
	}
	if vs.Root.Peek() != firstPtr {
		t.Fatal("expected identical tree to keep existing Root signal pointer")
	}
	if !vs.SetRootIfChanged(makeNode("v2")) {
		t.Fatal("expected changed tree to update Root signal")
	}
	if vs.Root.Peek() == firstPtr {
		t.Fatal("expected changed tree to replace Root signal pointer")
	}
}
