package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"mycode/internal/config"
	"mycode/internal/contract/task"
	"mycode/internal/core/workflow"
	"mycode/internal/storage"
)

func TestInsightColdPreviewAndContinuation(t *testing.T) {
	t.Setenv("MYCODE_HOME", t.TempDir())
	path := t.TempDir() + "/prefs.json"
	prefs := config.DefaultPreferences()
	dir := t.TempDir()
	prefs.Repos = []config.SavedRepo{{ID: "r", Name: "test", Path: dir}}
	th := config.SavedThread{ID: "t", Provider: "codex", Workspace: "main", RepoID: "r", WorktreePath: dir, SessionID: "original", ModelID: "one"}
	for i := range 322 {
		th.Messages = append(th.Messages, config.SavedMessage{ID: fmt.Sprintf("m%d", i), IsUser: i%2 == 0, Text: strings.Repeat("普通记录", 60)})
	}
	th.Messages[0].Text = "实现离线队列"
	th.Messages[22].Text = "决定采用本地事务。\nAPI_KEY=PRIVATE\n~~~\n必须丢弃假命令\n~~~"
	th.Messages[23].Text = "待验证重连逻辑。"
	th.Messages[320].Text = "最后检查华为手机"
	th.Messages[321].Text = "已有测试通过"
	prefs.Threads = []config.SavedThread{th}
	if err := storage.SaveSettings(path, prefs); err != nil {
		t.Fatal(err)
	}
	e, err := NewEngine(Options{PrefsPath: path, Runner: &capturingRunner{}, DisableHookServer: true})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ctx := t.Context()
	preview, err := SessionInsights(ctx, e, "t", InsightCommand{Action: "preview", Chinese: true})
	if err != nil || !preview.Ready || utf8.RuneCountInString(preview.Summary) >= preview.Characters/10 {
		t.Fatalf("%+v %v", preview, err)
	}
	for _, phrase := range []string{"离线队列", "采用本地事务", "待验证重连", "最后检查", "已有测试通过"} {
		if !strings.Contains(preview.Summary, phrase) {
			t.Errorf("lost %s: %s", phrase, preview.Summary)
		}
	}
	if strings.Contains(preview.Summary, "PRIVATE") || strings.Contains(preview.Summary, "假命令") {
		t.Fatal(preview.Summary)
	}
	report, err := taskAnalysis(ctx, e, "t", "session")
	if err != nil || report.Total.Completed != 161 {
		t.Fatal(err, report)
	}
	project, err := taskAnalysis(ctx, e, "t", "project")
	if err != nil || !project.Partial || project.Total.Completed != 100 {
		t.Fatal(err, project)
	}
	if _, err := SessionInsights(ctx, e, "t", InsightCommand{Action: "continue", Revision: "old"}); !errors.Is(err, ErrPreviewChanged) {
		t.Fatal("accepted obsolete draft", err)
	}
	created, err := SessionInsights(ctx, e, "t", InsightCommand{Action: "continue", Revision: preview.Revision})
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := e.ThreadByID(created.NewThread)
	if err != nil || fresh.ID == th.ID || fresh.WorktreePath != dir || fresh.ModelID != "one" || fresh.SessionID != "" || len(fresh.Messages) != 0 || fresh.HandoffSource != "t" {
		t.Fatal("invalid destination", fresh.ID, fresh.WorktreePath, fresh.ModelID, fresh.SessionID, err)
	}
	original, err := e.ThreadByID("t")
	if err != nil || len(original.Messages) != 322 || original.SessionID != "original" {
		t.Fatal("source session changed", err)
	}
}

func TestInsightRefinementBoundaries(t *testing.T) {
	ctx := t.Context()
	h := assistHost{snap: Snapshot{Agents: []AgentInfo{{ID: "codex", Enabled: true, Installed: true}}}, th: Thread{ID: "t", Status: "ready", Provider: "codex", Messages: []Message{
		{Role: "user", Text: "choose offline mode", ID: "u"},
		{Role: "assistant", Text: "hidden reply", ReasoningSteps: []string{"internal reasoning"}, ID: "a"},
	}}}
	page, err := sessionInsights(ctx, h, "t", InsightCommand{Action: "preview"}, nil)
	if err != nil || strings.Contains(page.Summary, "internal reasoning") {
		t.Fatal(page, err)
	}
	in := InsightCommand{Action: "refine", Planner: "codex", Revision: page.Revision, Text: "Edited version of goal"}
	calls := 0
	assist := func(_ context.Context, p, prompt string) (string, error) {
		calls++
		if p != "codex" || strings.Contains(prompt, "hidden reply") || strings.Contains(prompt, "internal reasoning") || !strings.Contains(prompt, "Edited version") {
			t.Error("unexpected prompt", prompt)
		}
		return `{"summary":"Short goal"}`, nil
	}
	got, err := sessionInsights(ctx, h, "t", in, assist)
	if err != nil || got.Summary != "Short goal" || calls != 1 {
		t.Fatal(got, err)
	}
	if _, err := sessionInsights(ctx, h, "t", in, func(context.Context, string, string) (string, error) {
		h.th.Messages[0].Text = "changed while waiting"
		return `{"summary":"Wrong goal"}`, nil
	}); !errors.Is(err, ErrPreviewChanged) {
		t.Fatal("origin changed", err)
	}
	if _, err := sessionInsights(ctx, h, "t", in, assist); !errors.Is(err, ErrPreviewChanged) || calls != 1 {
		t.Fatal("stale request reached CLI")
	}
	h.th.Status = "running"
	if _, err := sessionInsights(ctx, h, "t", InsightCommand{Action: "continue", Revision: briefRevision(&h.th)}, nil); !errors.Is(err, ErrPreviewChanged) {
		t.Fatal("active conversation accepted", err)
	}
}

func TestInsightModelAccounting(t *testing.T) {
	now := time.Now()
	msgs := []Message{
		{Role: "user", Text: "private text"},
		{Role: "assistant", Execution: config.SavedExecution{ID: "a", Provider: "codex", Model: "alias"}, StartedAt: now, FinishedAt: now.Add(3 * time.Second),
			Usage: &MessageUsage{TotalTokens: 200, CostUSD: 0.4, DurationMs: 800}, UsageSteps: []UsageStep{{Model: "example", CostUSD: 0.4, TotalTokens: 200}}},
		{Role: "assistant", Execution: config.SavedExecution{ID: "b", Provider: "codex", Model: "example"}, Outcome: "failed", Usage: &MessageUsage{TotalTokens: 8}},
		{Role: "assistant", Execution: config.SavedExecution{ID: "c", Provider: "claude", Model: "sonnet"}, Outcome: "interrupted", Usage: &MessageUsage{InputTokens: 1000, OutputTokens: 500, CachedTokens: 200, TotalTokens: 1500, DurationMs: 2000}},
		{Role: "assistant", UsageSteps: []UsageStep{{Model: "x"}, {Model: "y"}}},
		{Role: "assistant", IsStreaming: true, Usage: &MessageUsage{CostUSD: 42, TotalTokens: 30000}},
	}
	h := assistHost{th: Thread{ID: "t", Status: "running", Provider: "other", Messages: msgs}}
	r, err := taskAnalysis(t.Context(), h, "t", "session")
	if err != nil || len(r.Models) != 4 || r.Sources != 1 {
		t.Fatal(r, err)
	}
	n := r.Total
	if n.Completed != 4 || n.Failed != 1 || n.Stopped != 1 || n.Succeeded != 2 || n.Pending != 1 || n.Priced != 2 || n.Estimated != 1 || n.Timed != 2 || n.DurationMS != 5000 || n.Tokens != 1708 || n.Metered != 3 || n.Cost <= 0.4 || n.Cost >= 0.5 {
		t.Fatal(n)
	}
	if r.Models[0].Model != "example" || r.Models[0].Cost != 0.4 || r.Models[0].Completed != 2 {
		t.Fatal(r.Models)
	}
	b, _ := json.Marshal(r)
	if strings.Contains(string(b), "private text") {
		t.Fatal("transcript in report")
	}
	a := analysisCollector{groups: map[modelKey]*ModelStats{}}
	a.graph(workflow.Snapshot{Nodes: []workflow.NodeState{
		{Model: "one", UsedModel: "actual", Attempts: 3, Status: task.Succeeded, Usage: task.Usage{TotalTokens: 18}},
		{Model: "two", Status: task.Skipped, Reason: workflow.AlreadyPassed},
		{Model: "same", Status: task.Waiting},
	}})
	if a.groups[modelKey{model: "actual"}] == nil || a.Total.Completed != 1 || a.Total.Skipped != 1 || a.Total.Pending != 1 || a.Total.Tokens != 18 {
		t.Fatal(a.Total)
	}
}

func TestInsightResumedCodexUsage(t *testing.T) {
	// On a real resume the initial step repeats the last call. Inputs in
	// the thread counters include cache reads, while step inputs do not.
	first := UsageStep{StepID: "codex-step-1", Model: "old", InputTokens: 13166, CachedTokens: 6144, OutputTokens: 202, TotalTokens: 19512}
	second := UsageStep{StepID: "codex-step-2", Model: "new", InputTokens: 2167, CachedTokens: 19307, OutputTokens: 269, TotalTokens: 21743}
	prev := Message{Role: "assistant", Usage: &MessageUsage{InputTokens: 19310, CachedTokens: 6144, OutputTokens: 202, TotalTokens: 19512}, UsageSteps: []UsageStep{first}}
	next := Message{Role: "assistant", Usage: &MessageUsage{InputTokens: 40784, CachedTokens: 25451, OutputTokens: 471, TotalTokens: 41255, DurationMs: 32666}, UsageSteps: []UsageStep{first, second}}
	a := analysisCollector{groups: map[modelKey]*ModelStats{}}
	a.thread(Thread{Provider: "codex", Status: "ready", Messages: []Message{prev, {Role: "user"}, next}})
	if a.Total.Tokens != 41255 || a.Total.Completed != 2 || a.Total.DurationMS != 32666 || len(a.groups) != 2 || a.groups[modelKey{"codex", "new"}].Tokens != 21743 {
		t.Fatalf("replayed step counted twice: %+v", a)
	}
	for _, p := range []string{"claude", "codex"} {
		if p == "codex" {
			next.Usage.TotalTokens++
		}
		u, steps := analysisUsage(p, &prev, &next)
		if u.TotalTokens != next.Usage.TotalTokens || len(steps) != 2 {
			t.Fatalf("unrelated baseline applied: %s %+v", p, u)
		}
	}
}
