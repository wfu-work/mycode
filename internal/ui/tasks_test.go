package mycodeui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"mycode/internal/agent"
)

func TestAgentTaskPanel(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	th := a.activeThread()
	th.IsDemo, th.Provider, th.Status = false, ProviderCodex, StatusRunning
	m := &Message{ID: "mock-turn", ThinkingLive: true}
	th.Messages, th.runningMessage = []*Message{{ID: "mock-prompt", IsUser: true, Text: "Start the mock preview and keep it running."}, m}, m
	stopped := make(chan string, 1)
	th.RunHandle = agent.NewRunHandle(func() {}, make(chan struct{})).WithTaskStop(func(id string) bool { stopped <- id; return true })
	for _, e := range []agent.Event{
		{Kind: agent.EventToolStart, ToolKind: "command", ToolID: "mock-item", ToolTarget: "mock-server", ToolCommand: "mock-server"},
		{Kind: agent.EventToolUpdate, ToolID: "mock-item", ToolDetail: "mock log"},
		{Kind: agent.EventText, Text: "The mock preview is running. You can inspect its output or stop it from the task list."},
		{Kind: agent.EventTurnCompleted},
		{Kind: agent.EventBackgroundTasks, Tasks: []agent.BackgroundTask{{ID: "mock-pid", ToolID: "mock-item", Label: "mock-server"}}},
	} {
		a.applyAgentEvent(th, m, e, nil, false)
	}
	a.Sync()
	tester.Advance(time.Second)
	if err := tester.Click("Background tasks · 1"); err != nil {
		t.Fatal(err)
	}
	tester.Advance(time.Second)
	if !tester.HasText("mock log") {
		t.Fatal("task output missing")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "tasks.png"), tester.Image())
	}
	if err := tester.Click("Stop task"); err != nil {
		t.Fatal(err)
	}
	frameUntil(t, tester, "task stop", func() bool { return len(stopped) > 0 })
	if id := <-stopped; id != "mock-pid" {
		t.Fatalf("wrong stop target %s", id)
	}
	a.applyAgentEvent(th, m, agent.Event{Kind: agent.EventBackgroundTasks}, nil, false)
	tester.Advance(time.Second)
	if tester.HasText("Stop task") {
		t.Fatal("obsolete stop action remained visible")
	}
	m.finishOutput()
	if item := m.Tools.Items[0]; item.Running || item.Meta == "stopped" {
		t.Fatalf("task disappearance alone should not imply interruption: %+v", item)
	}
}

func TestAgentTaskFollowUp(t *testing.T) {
	a, _ := newHeadlessApp(false, "en")
	th := a.activeThread()
	th.IsDemo, th.Provider, th.Status = false, ProviderCodex, StatusRunning
	m := &Message{ID: "mock-turn", ThinkingLive: true}
	th.Messages, th.runningMessage = []*Message{m}, m
	sent := ""
	th.RunHandle = agent.NewRunHandle(func() { t.Fatal("cancelled terminal") }, make(chan struct{})).WithSteer(func(s string, _ []string) bool { sent = s; return true })
	task := agent.BackgroundTask{ID: "mock-process", ToolID: "mock-item"}
	a.applyAgentEvent(th, m, agent.Event{Kind: agent.EventToolStart, ToolKind: "command", ToolID: task.ToolID, ToolDetail: "mock first"}, nil, false)
	a.applyAgentEvent(th, m, agent.Event{Kind: agent.EventTurnCompleted}, nil, false)
	a.applyAgentEvent(th, m, agent.Event{Kind: agent.EventBackgroundTasks, Tasks: []agent.BackgroundTask{task}}, nil, false)
	a.sendOrQueuePrompt(nil, th, "mock follow-up", nil, nil)
	if sent != "mock follow-up" || len(th.Queue) != 0 || len(th.Messages) != 3 {
		t.Fatalf("delivery %q, queue %v", sent, th.Queue)
	}
	a.applyAgentEvent(th, th.runningMessage, agent.Event{Kind: agent.EventToolUpdate, ToolID: task.ToolID, ToolDetail: "mock latest"}, nil, false)
	if got := th.taskOutput(task); got != "mock latest" {
		t.Errorf("stale output after follow-up: %q", got)
	}
	a.applyAgentEvent(th, th.runningMessage, agent.Event{Kind: agent.EventToolEnd, ToolID: task.ToolID, ToolDetail: "mock exit", ToolError: true}, nil, false)
	if item := m.Tools.Items[0]; !item.Failed || item.Detail != "mock exit" || th.runningMessage.Tools != nil {
		t.Fatal("task completion should update the original tool without adding it to the follow-up")
	}
}

func TestAgentTaskQueue(t *testing.T) {
	a, _ := newHeadlessApp(false, "en")
	th := a.activeThread()
	th.IsDemo, th.Provider, th.Status = false, ProviderCodex, StatusRunning
	m := &Message{ID: "mock-turn", ThinkingLive: true}
	th.Messages, th.runningMessage = []*Message{m}, m
	sent := ""
	th.RunHandle = agent.NewRunHandle(func() { t.Fatal("cancelled terminal") }, make(chan struct{})).WithSteer(func(s string, _ []string) bool { sent = s; return true })
	th.Queue = []QueuedMessage{{ID: "mock-queue", Text: "mock follow-up"}}
	a.applyAgentEvent(th, m, agent.Event{Kind: agent.EventTurnCompleted}, nil, false)
	a.applyAgentEvent(th, m, agent.Event{Kind: agent.EventBackgroundTasks, Tasks: []agent.BackgroundTask{{ID: "mock-process"}}}, nil, false)
	if sent != "mock follow-up" || len(th.Queue) != 0 || len(th.Messages) != 3 {
		t.Fatalf("delivery %q, queue %v", sent, th.Queue)
	}
}
