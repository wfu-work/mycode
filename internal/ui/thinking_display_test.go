package mycodeui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
)

func TestCommandGroupOpensDirectlyToCommands(t *testing.T) {
	commands := []string{
		"git status --short", "git branch --show-current", "git remote",
		"git fetch origin", "git log -1", "git diff --stat",
		"git pull --ff-only", "git rev-parse HEAD", "git status --branch",
	}
	for _, tc := range []struct {
		mode, locale, header, nested, first string
		dark                                bool
	}{
		{config.ThinkingDisplayConcise, "zh-Hans", "已完成 Git 操作，执行了 9 条命令", "运行了命令 · 9 项", "已运行 git status --short", false},
		{config.ThinkingDisplayMinimal, "en", "Ran Git operations · 9 commands", "Ran commands · 9", "Ran git status --short", true},
		{config.ThinkingDisplayDetailed, "en", "Ran Git operations · 9 commands", "Ran commands · 9", "Ran git status --short", false},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			a, tester := newHeadlessAppWithMode(tc.dark, tc.locale, tc.mode)
			defer a.Close()
			th := a.activeThread()
			th.Provider, th.Status = ProviderCodex, StatusRunning
			msg := &Message{ID: "command-group", ThinkingLive: true}
			th.Messages = []*Message{msg}
			emit := func(ev agent.Event) { a.applyAgentEvent(th, msg, ev, nil, false) }
			emit(agent.Event{Kind: agent.EventText, Text: "检查各仓库的分支和本地改动。"})
			for _, cmd := range commands {
				ev := agent.Event{Kind: agent.EventToolStart, ToolID: cmd, ToolAction: agent.ToolActionCommand, ToolTarget: cmd}
				emit(ev)
				ev.Kind, ev.ToolDetail = agent.EventToolEnd, "Output for "+cmd
				emit(ev)
			}
			emit(agent.Event{Kind: agent.EventText, Text: "已完成检查。"})
			emit(agent.Event{Kind: agent.EventTurnCompleted})
			emit(agent.Event{Kind: agent.EventDone})
			tester.Advance(260 * time.Millisecond)
			if !tester.HasExactText(tc.header) || tester.HasExactText(commands[0]) {
				t.Fatal("completed commands should start collapsed")
			}
			if err := tester.Click(tc.header); err != nil {
				t.Fatal(err)
			}
			tester.Advance(260 * time.Millisecond)
			if tester.HasExactText(tc.nested) {
				t.Fatal("the only cluster repeats the activity header")
			}
			for _, cmd := range commands {
				if !tester.HasExactText(cmd) {
					t.Fatalf("missing command after one click: %s", cmd)
				}
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "command-group-"+tc.mode+".png"), tester.Image())
			}
			if err := tester.Click(tc.first); err != nil {
				t.Fatal(err)
			}
			tester.Advance(260 * time.Millisecond)
			if !tester.HasExactText("Output for "+commands[0]) || tester.HasExactText("Output for "+commands[1]) {
				t.Fatal("each command should still disclose only its own output")
			}
		})
	}
}

func TestLiveCommandGroupDisclosure(t *testing.T) {
	for _, layout := range []string{"work-log", "timeline"} {
		t.Run(layout, func(t *testing.T) {
			a, tester := newHeadlessApp(false, "en")
			defer a.Close()
			th := a.activeThread()
			msg := &Message{ID: "live-group", ThinkingLive: true}
			th.Status, th.Messages = StatusRunning, []*Message{msg}
			emit := func(ev agent.Event) { a.applyAgentEvent(th, msg, ev, nil, false) }
			if layout == "timeline" {
				emit(agent.Event{Kind: agent.EventText, Text: "Checking the project."})
			}
			for _, id := range []string{"check-one", "check-two"} {
				emit(agent.Event{Kind: agent.EventToolEnd, ToolID: id, ToolAction: agent.ToolActionCommand, ToolTarget: id})
			}
			tester.Frame()
			if tester.HasExactText("check-one") || tester.HasExactText("Ran commands · 2") {
				t.Fatal("a live batch should stay compact without a second summary")
			}
			if err := tester.Click("Ran 2 commands"); err != nil {
				t.Fatal(err)
			}
			tester.Advance(260 * time.Millisecond)
			if !tester.HasExactText("check-one") || !tester.HasExactText("check-two") {
				t.Fatal("one click should reveal the completed batch during streaming")
			}
			emit(agent.Event{Kind: agent.EventToolStart, ToolID: "third", ToolAction: agent.ToolActionCommand, ToolTarget: "check-three"})
			tester.Advance(260 * time.Millisecond)
			if !tester.HasText("Running check-three") {
				t.Fatal("the running command should remain visible")
			}
			emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "third"})
			tester.Advance(260 * time.Millisecond)
			if !tester.HasExactText("check-one") || !tester.HasExactText("check-three") {
				t.Fatal("finishing a command should preserve manual expansion")
			}
			emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "failed", ToolAction: agent.ToolActionCommand, ToolTarget: "failed-check", ToolError: true})
			tester.Advance(260 * time.Millisecond)
			if !tester.HasExactText("Ran commands · 3") || !tester.HasExactText("failed-check") || !tester.HasExactText("Failed") {
				t.Fatal("a failed command should remain separate from the completed batch")
			}
		})
	}
}

func TestSingleToolClusterPreservesRows(t *testing.T) {
	for _, action := range []agent.ToolAction{agent.ToolActionRead, agent.ToolActionSearch, agent.ToolActionWebSearch} {
		items := []*ToolCallItem{{ID: "one", Action: action}, {ID: "two", Action: action}}
		rows := compactToolRailEntries(items, config.ThinkingDisplayConcise)
		if len(rows) != len(items) {
			t.Fatalf("%s: got %d rows, want %d", action, len(rows), len(items))
		}
		for i, row := range rows {
			if row.kind != compactRailSingle || len(row.items) != 1 || row.items[0] != items[i] {
				t.Fatalf("%s: row %d lost the original tool", action, i)
			}
		}
	}
}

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
				if got := tester.HasText("正在运行命令"); got != want {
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
