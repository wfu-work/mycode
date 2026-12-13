package mycodeui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mycode/internal/agent"
)

func TestFeedWorkerActivity(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	th := a.activeThread()
	m := &Message{ID: "mock-worker-turn", ThinkingLive: true}
	th.Messages = []*Message{m}
	for _, e := range []agent.Event{
		{Kind: agent.EventToolStart, ToolID: "worker", ToolKind: "subagent", ToolAction: agent.ToolActionSubagent, ToolTarget: "Mock worker"},
		{Kind: agent.EventToolUpdate, ToolID: "worker", ToolKind: "subagent", ToolDetail: "Mock worker stream"},
		{Kind: agent.EventToolEnd, ToolID: "nested", ToolParentID: "worker", ToolKind: "command", ToolCommand: "mock-check", ToolTarget: "mock-check", ToolAction: agent.ToolActionCommand},
		{Kind: agent.EventToolEnd, ToolID: "worker", ToolDetail: "Mock worker result"},
	} {
		a.applyAgentEvent(th, m, e, nil, false)
	}
	a.Sync()
	tester.Advance(time.Second)
	if !strings.Contains(m.Tools.Items[0].Detail, "Mock worker stream") || tester.HasText("mock-check") {
		t.Errorf("worker detail %q, child visible %v", m.Tools.Items[0].Detail, tester.HasText("mock-check"))
	}
	m.Tools.Items[0].Open = true
	a.markChat()
	tester.Advance(time.Second)
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "subagent.png"), tester.Image())
	}
	if !tester.HasText("mock-check") {
		t.Error("child command missing when worker is expanded")
	}
}

func TestWorkerFinalErrorAfterLongStream(t *testing.T) {
	a, _ := newHeadlessApp(false, "en")
	th := a.activeThread()
	m := &Message{ID: "mock-turn", ThinkingLive: true}
	th.Messages = []*Message{m}
	for _, ev := range []agent.Event{
		{Kind: agent.EventToolStart, ToolID: "mock-worker", ToolKind: "subagent"},
		{Kind: agent.EventToolUpdate, ToolID: "mock-worker", ToolDetail: strings.Repeat("界", 6000)},
		{Kind: agent.EventToolEnd, ToolID: "mock-worker", ToolDetail: "mock final error", ToolError: true},
	} {
		a.applyAgentEvent(th, m, ev, nil, false)
	}
	item := m.Tools.Items[0]
	if !item.Failed || !strings.HasSuffix(item.Detail, "mock final error") || len([]rune(item.Detail)) > 6000 {
		t.Fatalf("worker failure missing from bounded preview, length %d", len([]rune(item.Detail)))
	}
}
