package mycodeui

import (
	"testing"

	"mycode/internal/agent"
	"mycode/internal/config"
)

func TestExtractReasoningPreviewStripsMarkdownAndTruncates(t *testing.T) {
	raw := "\n### **Inspect** `MyPush.app` and [Dock API](file:///tmp/dock.go)\nSecond line ignored"
	got := extractReasoningPreview(raw, 44)
	want := "Inspect MyPush.app and Dock API"
	if got != want {
		t.Fatalf("extractReasoningPreview() = %q, want %q", got, want)
	}

	long := "- 第一步检查 macOS Dock 栏图标与所有原生渲染管线的兼容性，并确认没有回归问题"
	trunc := extractReasoningPreview(long, 16)
	if trunc != "第一步检查 macOS Dock…" {
		t.Fatalf("truncated preview = %q", trunc)
	}
}

func TestCompactToolRailEntriesConciseVsDetailed(t *testing.T) {
	items := []*ToolCallItem{
		{ID: "r1", Kind: "reasoning", Detail: "First think"},
		{ID: "m1", Kind: "read", Action: agent.ToolActionMCP, Label: "MCP batch_search"},
		{ID: "rd1", Kind: "read", Action: agent.ToolActionRead, Label: "Read main.go"},
		{ID: "rd2", Kind: "read", Action: agent.ToolActionRead, Label: "Read app.go"},
		{ID: "r2", Kind: "reasoning", Detail: "Second think"},
		{ID: "ed1", Kind: "edit", Action: agent.ToolActionEdit, Label: "Edited main.go"},
		{ID: "c1", Kind: "command", Action: agent.ToolActionCommand, Label: "Ran go test"},
		{ID: "c2", Kind: "command", Action: agent.ToolActionCommand, Label: "Ran go vet"},
		{ID: "c3", Kind: "command", Action: agent.ToolActionCommand, Label: "Ran make gate", Failed: true},
		{ID: "w1", Kind: "web", Action: agent.ToolActionWebSearch, Label: "Web search a"},
		{ID: "w2", Kind: "web", Action: agent.ToolActionWebSearch, Label: "Web search b"},
	}

	detailed := compactToolRailEntries(items, config.ThinkingDisplayDetailed)
	if len(detailed) != len(items) {
		t.Fatalf("detailed len = %d, want %d", len(detailed), len(items))
	}

	concise := compactToolRailEntries(items, config.ThinkingDisplayConcise)
	// Expected order in concise mode:
	// 0: consolidated reasoning (2 steps)
	// 1: explore cluster [m1, rd1, rd2] (3 items)
	// 2: standalone edit [ed1]
	// 3: explore cluster [c1, c2] (2 items)
	// 4: standalone failed command [c3]
	// 5: web cluster [w1, w2] (2 items)
	if len(concise) != 6 {
		t.Fatalf("concise len = %d, want 6 (%+v)", len(concise), concise)
	}
	if concise[0].kind != compactRailReasoningSummary || len(concise[0].items) != 2 {
		t.Fatalf("concise[0] = %+v, want consolidated 2-step reasoning", concise[0])
	}
	if concise[1].kind != compactRailToolCluster || len(concise[1].items) != 3 {
		t.Fatalf("concise[1] = %+v, want 3-item explore cluster", concise[1])
	}
	if concise[2].kind != compactRailSingle || concise[2].items[0].ID != "ed1" {
		t.Fatalf("concise[2] = %+v, want standalone edit ed1", concise[2])
	}
	if concise[3].kind != compactRailToolCluster || len(concise[3].items) != 2 {
		t.Fatalf("concise[3] = %+v, want 2-item command cluster", concise[3])
	}
	if concise[4].kind != compactRailSingle || concise[4].items[0].ID != "c3" {
		t.Fatalf("concise[4] = %+v, want standalone failed command c3", concise[4])
	}
	if concise[5].kind != compactRailToolCluster || len(concise[5].items) != 2 {
		t.Fatalf("concise[5] = %+v, want 2-item web cluster", concise[5])
	}
}

func TestThinkingDisplayModeNormalization(t *testing.T) {
	if got := config.NormalizeThinkingDisplayMode(""); got != config.ThinkingDisplayConcise {
		t.Fatalf("empty mode = %q, want concise", got)
	}
	if got := config.NormalizeThinkingDisplayMode("DETAILED"); got != config.ThinkingDisplayDetailed {
		t.Fatalf("DETAILED = %q, want detailed", got)
	}
	if got := config.NormalizeThinkingDisplayMode(" minimal "); got != config.ThinkingDisplayMinimal {
		t.Fatalf("minimal = %q, want minimal", got)
	}
}

func TestLiveWorkLogDisclosureByMode(t *testing.T) {
	for _, mode := range []string{config.ThinkingDisplayConcise, config.ThinkingDisplayDetailed, config.ThinkingDisplayMinimal} {
		t.Run(mode, func(t *testing.T) {
			a, tester := newHeadlessAppWithMode(false, "zh-Hans", mode)
			defer a.Close()
			th := a.activeThread()
			msg := &Message{ID: "mode-test", ThinkingLive: true}
			th.Status = StatusRunning
			th.Messages = []*Message{msg}
			a.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventToolStart, ToolID: "test-command", ToolKind: "command", ToolLabel: "run_command git status"}, nil, false)
			tester.Frame()
			for i := 0; i < 3; i++ {
				want := (mode != config.ThinkingDisplayMinimal) == (i%2 == 0)
				if got := tester.HasText("正在调用 1 个工具"); got != want {
					t.Fatalf("after %d toggles: tool rail visible=%v want %v", i, got, want)
				}
				if i < 2 {
					if err := tester.Click("正在思考1秒"); err != nil {
						t.Fatal(err)
					}
				}
			}
		})
	}
}
