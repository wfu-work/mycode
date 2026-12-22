package core

import (
	"encoding/json"
	"reflect"
	"testing"

	"mycode/internal/agent"
)

func TestStageTitlePriorityAndEvidence(t *testing.T) {
	code := 2
	tool := ToolCall{Kind: "command", Action: agent.ToolActionCommand, Command: "go test ./...", Output: "all tests passed", IsRunning: true, Summary: "Check billing retries"}
	reason := ToolCall{Kind: "reasoning", Output: "**Check invoice duplication**", PublicSummary: true}
	const prose = "订单和容量预留已经接入。下一步会验证支付重试是否会重复创建云盘。"
	check := func(prose string, want, source, state string) {
		t.Helper()
		s := SummarizeActivity(prose, []ToolCall{reason, tool}, true, false)
		if s == nil || s.Title != want || s.Source != source || s.State != state {
			t.Fatalf("%+v, want %q %s %s", s, want, source, state)
		}
	}
	reason.StagePlan = "Verify idempotency"
	check(prose, "Verify idempotency", "plan", "running")
	reason.StagePlan = ""
	check(prose, "验证支付重试是否会重复创建云盘", "progress", "running")
	check("Done.", "Check invoice duplication", "summary", "running")
	reason.PublicSummary = false
	check("Done.", "Check billing retries", "tool", "running")
	tool.Summary = ""
	check("Done.", "go test", "action", "running")
	if s := SummarizeActivity(prose, []ToolCall{tool}, true, true); s.State != "waiting" {
		t.Fatal(s)
	}
	tool.IsRunning = false
	tool.ExitCode = &code
	check("", "go test", "action", "failed")
	code = 0
	check("", "go test", "action", "done")
	tool.Command = "cat config.txt"
	if s := SummarizeActivity("", []ToolCall{reason, tool}, true, false); s != nil {
		t.Fatalf("promoted private text or invented success: %+v", s)
	}
	if s := SummarizeActivity("", []ToolCall{{Kind: "status", Retry: true, IsRunning: true}}, true, false); s == nil || s.State != "retrying" {
		t.Fatal(s)
	}
	for _, input := range []string{"Authorization: Bearer test", "Open https://example.org/?token=demo", "Read /Users/alice/private", "password=sample"} {
		if StageTitle(input) != "" {
			t.Errorf("unsafe title for %q", input)
		}
	}
}

func TestProgressTitleSelectsExplicitGoal(t *testing.T) {
	for prose, want := range map[string]string{
		"我会先检查订单处理代码，重点确认支付重试是否会重复扣费。": "确认支付重试是否会重复扣费",
		"我先核对订单和回调，确认它是否已生效。":          "核对订单和回调，确认它是否已生效",
		"已检查订单处理逻辑，确认订单可以单独续费。":        "",
		"I’m checking the callback.":   "Checking the callback",
		"We are ready to release.":     "",
		"I’ll first verify retries.":   "Verify retries",
	} {
		if got := progressTitle(prose); got != want {
			t.Errorf("%q: got %q, want %q", prose, got, want)
		}
	}
}

func TestStagePlanAndSummarySurviveHistory(t *testing.T) {
	m := Message{ID: "msg", Role: "assistant", Text: "Checking."}
	r := &activeRun{}
	m.PlanSteps = []PlanStep{{Status: "in_progress", Title: "Review orders"}}
	r.applyTool(&m, agent.Event{Kind: agent.EventToolEnd, ToolID: "a", ToolKind: "command"})
	m.PlanSteps[0].Title = "Test retries"
	r.applyTool(&m, agent.Event{Kind: agent.EventToolEnd, ToolID: "b", ToolKind: "command"})
	m.PlanSteps[0].Status = "done"
	r.applyReasoning(&m, agent.Event{Kind: agent.EventThinking, SummaryID: "s1", Text: "Check"})
	r.applyReasoning(&m, agent.Event{Kind: agent.EventThinking, SummaryID: "s1", Text: " "})
	r.applyReasoning(&m, agent.Event{Kind: agent.EventThinking, SummaryID: "s1", Text: "snapshot"})
	r.applyReasoning(&m, agent.Event{Kind: agent.EventThinking, SummaryID: "s2", Text: "Next section"})
	r.applyReasoning(&m, agent.Event{Kind: agent.EventThinking, SummaryID: "s1", Text: "Check snapshots", ReplaceBlock: true})
	if !reflect.DeepEqual(m.ReasoningSteps, []string{"Check snapshots", "Next section"}) {
		t.Fatal(m.ReasoningSteps)
	}
	r.applyTool(&m, agent.Event{Kind: agent.EventToolEnd, ToolID: "c", ToolKind: "command"})
	for _, snapshot := range []Message{m, HydrateSavedMessage(ExportWorkspaceRow(&m))} {
		presentMessage(&snapshot)
		b, err := json.Marshal(snapshot)
		if err != nil {
			t.Fatal(err)
		}
		var restored Message
		if err := json.Unmarshal(b, &restored); err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, entry := range restored.Timeline {
			if entry.Stage != nil {
				got = append(got, entry.Stage.Title)
			}
		}
		if !reflect.DeepEqual(got, []string{"Review orders", "Test retries", "Check snapshots"}) {
			t.Fatalf("wrong stages %q: %s", got, b)
		}
	}
}

func TestLiveStageUsesCompleteSummary(t *testing.T) {
	var r activeRun
	var m Message
	emit := func(text string, replace bool) *ActivityStage {
		r.applyReasoning(&m, agent.Event{Kind: agent.EventThinking, SummaryID: "section", Text: text, ReplaceBlock: replace})
		return SummarizeActivity("", m.Tools, true, false)
	}
	if s := emit("核对订", false); s != nil {
		t.Fatalf("partial summary leaked into heading: %+v", s)
	}
	if s := emit("单计费。正在确认", false); s == nil || s.Title != "核对订单计费" {
		t.Fatalf("missing complete sentence: %+v", s)
	}
	if s := emit("确认订单计费", true); s == nil || s.Title != "确认订单计费" {
		t.Fatalf("missing final correction: %+v", s)
	}
	if action, subject := commandStage("npm run build -- --mode test"); action != "build" || subject != "npm run build" {
		t.Fatalf("wrong build title: %s %s", action, subject)
	}
	if action, _ := commandStage("go run test"); action != "" {
		t.Fatal("inferred tests from a program name")
	}
}

func TestParallelStageApprovals(t *testing.T) {
	m := Message{ID: "answer", Role: "assistant", IsStreaming: true, TimelineRecorded: true,
		Tools: []ToolCall{
			{ID: "a", Kind: "command", StagePlan: "Check orders", IsRunning: true},
			{ID: "b", Kind: "command", StagePlan: "Check disks", IsRunning: true},
		},
		pendingApprovals: []MessageApproval{{ID: "ap", ToolID: "a"}, {ID: "bp", ToolID: "b"}},
	}
	check := func(m Message, want ...string) {
		t.Helper()
		presentMessage(&m)
		data, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		var got Message
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatal(err)
		}
		var states []string
		for _, e := range got.Timeline {
			if e.Stage != nil {
				states = append(states, e.Stage.State)
			}
		}
		if !reflect.DeepEqual(states, want) {
			t.Fatalf("got %q, want %q", states, want)
		}
	}
	check(m, "waiting", "waiting")
	m.resolveStageApproval("bp", "approved")
	check(m, "waiting", "running")
	m.resolveStageApproval("ap", "denied")
	check(m, "denied", "running")
	m.Tools[1].IsRunning = false
	m.Tools[1].DurationText = "stopped"
	m.IsStreaming = false
	check(HydrateSavedMessage(ExportWorkspaceRow(&m)), "denied", "stopped")
}
