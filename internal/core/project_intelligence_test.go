package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"mycode/internal/agent"
	"mycode/internal/contract/task"
	"mycode/internal/core/workflow"
)

type assistHost struct {
	WorkspaceBackend
	snap Snapshot
	th   Thread
}

func (h assistHost) Snapshot() Snapshot                { return h.snap }
func (h assistHost) ThreadByID(string) (Thread, error) { return h.th, nil }

const planSample = `{"title":"Offline queue","tasks":[{"id":"design","provider":"claude","title":"Design","prompt":"Check queue storage","depends_on":[]},{"id":"implement","provider":"codex","title":"Implement","prompt":"Add queue tests","depends_on":["design"]}]}`

func TestIntelligentDraftAndMemory(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	h := assistHost{snap: Snapshot{Repos: []Repo{{Name: "Offline", ID: "repo", Path: dir}}, Agents: []AgentInfo{{ID: "codex", Installed: true, Enabled: true}, {ID: "claude", Installed: true, Enabled: true}}}, th: Thread{ID: "th", RepoID: "repo", WorktreePath: dir, ProfilePath: dir + "/prefs", Provider: "codex", Messages: []Message{
		{ID: "1", Role: "user", Text: "Always test on Android."},
		{ID: "2", Role: "assistant", Text: "Prefer HTTPS. API_KEY=PRIVATE"},
		{ID: "3", Role: "user", Text: "这次不要改桌面端"},
		{ID: "4", Role: "assistant", Text: "~~~\nnever parse code\n~~~"},
		{ID: "5", Role: "assistant", Text: "不要写入未完成的消息", IsStreaming: true},
		{ID: "6", Role: "assistant", Text: "Always test on Android."},
		{ID: "7", Role: "user", Text: "本项目优先使用 Go 测试"},
	}}}
	first, err := ProjectRules(ctx, h, "th", RuleCommand{})
	if err != nil || first.Planner != "codex" || !first.CanCross || len(first.Suggestions) != 2 || len(first.Rules) != 0 || first.Suggestions[0].SourceMessage != "7" {
		t.Fatal(first, err)
	}
	in := RuleCommand{Action: "extract", Revision: first.Revision, Planner: first.Planner, Source: "7", Text: first.Suggestions[0].Text}
	calls := 0
	assist := func(_ context.Context, p, prompt string) (string, error) {
		calls++
		if p != "codex" || strings.Contains(prompt, "PRIVATE") || strings.Contains(prompt, "Always test") || strings.Contains(prompt, "git diff") {
			t.Fatal(prompt)
		}
		if calls == 1 {
			return `{"text":"使用 Go 测试","keywords":"Go"}`, nil
		}
		if !strings.Contains(prompt, "使用 Go 测试") {
			t.Fatal(prompt)
		}
		return planSample, nil
	}
	got, err := projectRules(ctx, h, "th", in, assist)
	if err != nil || got.Suggestion == nil || got.Suggestion.SourceMessage != "7" || len(got.Rules) > 0 || got.Revision != first.Revision {
		t.Fatal(got, err)
	}
	saved, err := ProjectRules(ctx, h, "th", RuleCommand{Revision: first.Revision, Action: "save", Source: "7", Text: got.Suggestion.Text, Keywords: got.Suggestion.Keywords, Scope: "project"})
	if err != nil || len(saved.Rules) != 1 {
		t.Fatal(err, saved)
	}
	in = RuleCommand{Action: "plan", Revision: saved.Revision, Planner: "codex", Query: "Go offline mode, reduce token use", Check: "git diff --check", Selected: []string{saved.Rules[0].ID}, CrossReview: true}
	page, err := projectRules(ctx, h, "th", in, assist)
	if err != nil || page.Draft == nil || len(page.Draft.Nodes) != 6 || page.Draft.Nodes[2].Provider != "claude" || !page.Draft.Nodes[1].IncludeContext || page.Draft.Nodes[5].Check != in.Check || calls != 2 {
		t.Fatal(err, page)
	}
	for _, bad := range []string{"not json", strings.Replace(planSample, `"provider":"claude"`, `"provider":"unknown","provider":"claude"`, 1), strings.Replace(planSample, "claude", "unavailable", 1), strings.Replace(planSample, `["design"]`, "[]", 1), strings.Replace(planSample, `"id":"design"`, `"id":"design","check":"untrusted"`, 1)} {
		if _, err := projectRules(ctx, h, "th", in, func(context.Context, string, string) (string, error) { return bad, nil }); !errors.Is(err, ErrProjectAssist) {
			t.Fatal(bad, err)
		}
	}
	secret := in
	secret.Query = "Go API_KEY=PRIVATE"
	if _, err := projectRules(ctx, h, "th", secret, assist); !errors.Is(err, ErrRuleInvalid) || calls != 2 {
		t.Fatal("credential sent", err)
	}
	_, err = projectRules(ctx, h, "th", in, func(context.Context, string, string) (string, error) {
		_, err := ProjectRules(ctx, h, "th", RuleCommand{Revision: saved.Revision, Action: "delete", ID: saved.Rules[0].ID})
		if err != nil {
			t.Fatal(err)
		}
		return planSample, nil
	})
	if !errors.Is(err, ErrRuleConflict) {
		t.Fatal("stale proposal", err)
	}
}

const cleanDecision = `{"verdict":"pass","findings":[]}`
const defectDecision = `{"verdict":"changes_requested","findings":["feature.txt:1 incorrect value"]}`

func TestCrossReviewWorktrees(t *testing.T) {
	for _, mode := range []string{"clean", "repair", "unresolved", "invalid", "no change", "tamper"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("MYCODE_HOME", t.TempDir())
			dir := t.TempDir()
			initTempGitRepo(t, dir)
			var paths []string
			runner := funcRunner{func(ctx context.Context, req agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
				if slices.Contains(paths, req.WorktreePath) {
					t.Error("reused checkout")
				}
				paths = append(paths, req.WorktreePath)
				file := filepath.Join(req.WorktreePath, "feature.txt")
				n := len(paths)
				reply := "done"
				if n > 1 {
					want := "initial"
					if n > 3 {
						want = "fixed"
					}
					if b, err := os.ReadFile(file); err != nil || string(b) != want {
						t.Errorf("turn %d, input %q %v", n, b, err)
					}
				}
				switch n {
				case 1:
					if err := os.WriteFile(file, []byte("initial"), 0644); err != nil {
						t.Error(err)
					}
				case 2, 4:
					if !strings.Contains(req.Prompt, "verdict") {
						t.Error(req.Prompt)
					}
					reply = cleanDecision
					if n == 2 && mode != "clean" || mode == "unresolved" {
						reply = "internal prose\n" + defectDecision
					}
					if mode == "invalid" {
						reply = "Looks fine."
					}
				case 3:
					if mode != "clean" {
						if !strings.Contains(req.Prompt, "incorrect value") || strings.Contains(req.Prompt, "internal prose") {
							t.Error(req.Prompt)
						}
						if mode != "no change" {
							if err := os.WriteFile(file, []byte("fixed"), 0644); err != nil {
								t.Error(err)
							}
						}
					}
				case 5:
					if mode == "tamper" {
						if err := os.WriteFile(filepath.Join(paths[0], "feature.txt"), []byte("later edit"), 0644); err != nil {
							t.Error(err)
						}
					}
				}
				emit(agent.Event{Kind: agent.EventText, Text: reply})
				emit(agent.Event{Kind: agent.EventDone})
				done := make(chan struct{})
				close(done)
				return agent.NewRunHandle(nil, done), nil
			}}
			e, err := NewEngine(Options{PrefsPath: filepath.Join(t.TempDir(), "prefs.json"), Runner: runner, DisableHookServer: true})
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			project, err := e.RegisterRepo(t.Context(), dir)
			if err != nil {
				t.Fatal(err)
			}
			spec, err := DeliveryDraft(project.ID, "codex", "Implement feature", "", false)
			if err != nil {
				t.Fatal(err)
			}
			if err := addCrossReview(&spec, false); err != nil {
				t.Fatal(err)
			}
			g, err := e.Workflows().Start(t.Context(), spec)
			if err != nil {
				t.Fatal(err)
			}
			end := waitForGraph(t, e, g.ID)
			wantCalls := map[string]int{"clean": 3, "repair": 5, "unresolved": 4, "invalid": 2, "no change": 3, "tamper": 5}[mode]
			if (end.Status == task.Succeeded) != (mode == "clean" || mode == "repair") || len(paths) != wantCalls {
				t.Fatalf("calls %d status %s reason %s nodes %+v", len(paths), end.Status, end.Reason, end.Nodes)
			}
			if mode == "repair" || mode == "clean" {
				for _, node := range end.Nodes {
					if node.ThreadID == "" {
						continue
					}
					page, err := ReviewTurn(t.Context(), e, node.ThreadID, ReviewCommand{Action: "list"})
					if err != nil || len(page.Turns) != 1 || (page.Turns[0].State == "review") != (node.Stage == workflow.Verify) || page.Turns[0].Stale {
						t.Fatalf("unexpected acceptance state for %s: %+v, %v", node.ID, page.Turns, err)
					}
				}
				if err := os.WriteFile(filepath.Join(paths[0], "feature.txt"), []byte("later edit"), 0644); err != nil {
					t.Fatal(err)
				}
				page, err := ReviewTurn(t.Context(), e, end.Nodes[4].ThreadID, ReviewCommand{Action: "list"})
				if err != nil || len(page.Turns) != 1 || !page.Turns[0].Stale {
					t.Fatal("changed ancestor must invalidate final acceptance", err)
				}
			}
			if mode == "clean" && (end.Nodes[4].UsedCodeFrom != "implement" || end.Nodes[2].Reason != workflow.AlreadyPassed || end.Nodes[3].Attempts != 0 || end.Nodes[4].InputVersion != end.Nodes[1].InputVersion) {
				t.Error(end)
			}
			if mode == "repair" && (end.Nodes[3].InputVersion != end.Nodes[4].InputVersion || end.Nodes[1].InputVersion == end.Nodes[3].InputVersion) {
				t.Error(end)
			}
		})
	}
}

func TestCrossReviewResume(t *testing.T) {
	spec, _ := DeliveryDraft("repo", "claude", "goal", "", true)
	if err := addCrossReview(&spec, true); err != nil {
		t.Fatal(err)
	}
	calls := 0
	run := func(_ context.Context, a workflow.Attempt, _ func(workflow.Progress)) workflow.Result {
		calls++
		if a.Node.Stage == workflow.Verify && a.Number == 1 {
			return workflow.Result{Progress: workflow.Progress{Status: task.Failed}, Reason: "check_failed"}
		}
		return workflow.Result{Progress: workflow.Progress{Status: task.Succeeded}, Reply: cleanDecision}
	}
	cp := workflow.RunCheckpoint(t.Context(), spec, workflow.Checkpoint{Snapshot: workflow.Initial(spec)}, run, nil)
	queued, err := workflow.PrepareResume(spec, cp)
	if err != nil {
		t.Fatal(err)
	}
	end := workflow.RunCheckpoint(t.Context(), spec, queued, run, nil)
	if end.Snapshot.Status != task.Succeeded || calls != 4 || workflow.ValidateCheckpoint(spec, end) != nil {
		t.Fatal(end)
	}
	end.Snapshot.Nodes[1].Verdict = workflow.Changes
	if workflow.ValidateCheckpoint(spec, end) == nil {
		t.Error("forged skip")
	}
	spec.Nodes[1].Provider = "claude"
	if workflow.Validate(spec) == nil {
		t.Error("same provider accepted")
	}
}
