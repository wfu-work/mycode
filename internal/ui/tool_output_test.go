package mycodeui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mycode/internal/agent"
)

func TestToolOutcomeSummary(t *testing.T) {
	a, _ := newHeadlessApp(false, "en")
	g := &ToolCallGroup{Items: []*ToolCallItem{{Kind: "command", Failed: true}, {Kind: "command"}, {Kind: "command", Meta: "stopped"}}}
	if s := a.localizedToolGroupLabel(g); !strings.Contains(s, "1 failed") || !strings.Contains(s, "1 interrupted") {
		t.Errorf("missing outcomes %q", s)
	}
	g.Items[1].Running = true
	if s := a.localizedToolGroupLabel(g); strings.Contains(s, "3 tools") {
		t.Errorf("overstated active count %q", s)
	}
}

func TestFeedRetryAndRecovery(t *testing.T) {
	a, _ := newHeadlessApp(false, "en")
	th := a.activeThread()
	m := &Message{ID: "mock-retry", ThinkingLive: true}
	th.Messages = []*Message{m}
	for i := 1; i < 3; i++ {
		a.applyAgentEvent(th, m, agent.Event{Kind: agent.EventStatus, StatusKey: "pi.status.retry", StatusArgs: map[string]any{"attempt": i, "max": 3, "delay": "1s"}}, nil, false)
	}
	if len(m.Tools.Items) != 1 || !strings.Contains(m.Tools.Items[0].Label, "2/3") {
		t.Fatal("retries should update a single row")
	}
	a.applyAgentEvent(th, m, agent.Event{Kind: agent.EventText, Text: "mock partial reply"}, nil, false)
	if !m.Tools.Items[0].Running {
		t.Error("partial output settled a Pi retry")
	}
	a.applyAgentEvent(th, m, agent.Event{Kind: agent.EventStatus, StatusKey: "pi.status.retryRecovered"}, nil, false)
	if len(m.Tools.Items) != 1 || m.Tools.Items[0].Running || m.Tools.Items[0].Label != a.t("pi.status.retryRecovered") {
		t.Fatal("retry did not settle")
	}
}

func TestFeedFullOutput(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	th := a.activeThread()
	m := &Message{ID: "mock-output", ThinkingLive: true}
	th.Messages = []*Message{m}
	a.applyAgentEvent(th, m, agent.Event{Kind: agent.EventToolEnd, ToolID: "mock", ToolKind: "command", ToolCommand: "mock-check", ToolDetail: "start\n…\nend", ToolFullOutput: "start\nmock-middle\nend"}, nil, false)
	m.Tools.Items[0].Open = true
	a.Sync()
	tester.Advance(time.Second)
	if err := tester.Click("Show full output"); err != nil {
		t.Fatal(err)
	}
	tester.Advance(time.Second)
	if !tester.HasText("start\nmock-middle\nend") {
		t.Fatal("did not reveal full output")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "tool_output.png"), tester.Image())
	}
	raw, _ := json.Marshal(buildSavedMessages(th))
	if strings.Contains(string(raw), "mock-middle") {
		t.Fatal("full log saved to chat history")
	}
}

func TestPiRetryFailureAfterOutput(t *testing.T) {
	a, _ := newHeadlessApp(false, "en")
	th := a.activeThread()
	m := &Message{ID: "mock-turn", ThinkingLive: true}
	th.Messages = []*Message{m}
	for _, ev := range []agent.Event{
		{Kind: agent.EventStatus, StatusKey: "pi.status.retry", StatusArgs: map[string]any{"attempt": 1, "max": 2, "delay": "1s"}},
		{Kind: agent.EventThinking, Text: "mock progress"},
		{Kind: agent.EventText, Text: "mock fragment"},
		{Kind: agent.EventStatus, StatusKey: "pi.status.retryFailed", ToolDetail: "mock error"},
	} {
		a.applyAgentEvent(th, m, ev, nil, false)
	}
	row := m.Tools.Items[0]
	if len(m.Tools.Items) != 2 || row.Running || !row.Failed || row.Detail != "mock error" || row.Label != a.t("pi.status.retryFailed") {
		t.Fatalf("expected one failed retry and one reasoning row, got %d rows, retry %+v", len(m.Tools.Items), row)
	}
}
