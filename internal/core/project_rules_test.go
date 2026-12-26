package core

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/contract/task"
)

func TestRulesScopeSelectionAndConflict(t *testing.T) {
	repo := Repo{ID: "r", Name: "demo", Path: t.TempDir(), SubRepos: []string{"desktop", "app"}, ProjectMemory: "keep notes"}
	th := Thread{ID: "t", RepoID: repo.ID, ProfilePath: filepath.Join(t.TempDir(), "prefs"), WorktreePath: repo.Path, Branch: "main", Provider: "codex"}
	ctx, now := t.Context(), time.Now()
	load := func(c RuleCommand) RulePage {
		t.Helper()
		p, err := editRules(ctx, repo, th, c, now)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	page := load(RuleCommand{})
	save := func(scope, keys string, days int) {
		page = load(RuleCommand{Action: "save", Revision: page.Revision, Scope: scope, Text: "Build " + scope, Keywords: keys, Source: "m", Days: days})
	}
	save("project", "build,编译", 7)
	old := page
	save("worktree", "", 0)
	save("child:app", "apk", 0)
	if _, err := editRules(ctx, repo, th, RuleCommand{Action: "delete", ID: old.Rules[0].ID, Revision: old.Revision}, now); !errors.Is(err, ErrRuleConflict) {
		t.Fatal("stale delete")
	}
	page = load(RuleCommand{Query: "BUILD apk"})
	if !page.Rules[0].Matched || !page.Rules[1].Matched || page.Rules[2].Matched || page.Rules[0].SourceMessage != "m" {
		t.Fatal(page)
	}
	app := load(RuleCommand{Query: "apk", Target: "app"})
	if !app.Rules[2].Matched || app.Rules[0].Matched {
		t.Fatal("wrong child scope")
	}
	cmd := RuleCommand{Action: "apply", Query: "编译", Selected: []string{page.Rules[0].ID}, Revision: page.Revision}
	result := load(cmd)
	if strings.Contains(result.Context, "worktree") || !strings.Contains(result.Context, "Build project") {
		t.Fatal(result)
	}
	cmd.Action = "draft"
	plan := load(cmd)
	if plan.Draft == nil || len(plan.Draft.Nodes) != 3 || plan.Draft.Nodes[2].CodeFrom != "implement" {
		t.Fatal(plan)
	}
	orig := th
	th.WorktreePath = t.TempDir()
	if len(load(RuleCommand{}).Rules) != 2 {
		t.Fatal("worktree leaked")
	}
	th = orig
	th.ProfilePath = filepath.Join(t.TempDir(), "prefs")
	if len(load(RuleCommand{}).Rules) != 0 {
		t.Fatal("host leaked")
	}
	th = orig
	path := repo.Path
	repo.Path = t.TempDir()
	if len(load(RuleCommand{}).Rules) != 0 {
		t.Fatal("same name leaked")
	}
	repo.Path = path
	now = now.AddDate(0, 0, 8)
	if _, err := editRules(ctx, repo, th, cmd, now); !errors.Is(err, ErrRuleConflict) {
		t.Fatal("expired rule applied")
	}
	page = load(RuleCommand{Action: "save", Revision: page.Revision, ID: page.Rules[0].ID, Scope: "project", Text: "updated", Days: 0})
	if page.Rules[0].Expired || page.Rules[0].SourceMessage != "m" {
		t.Fatal(page)
	}
	page = load(RuleCommand{Action: "delete", Revision: page.Revision, ID: page.Rules[0].ID})
	if len(page.Rules) != 2 || repo.ProjectMemory != "keep notes" {
		t.Fatal(page)
	}
}

func TestDeliveryDraftUsesImplementationTwice(t *testing.T) {
	for _, mode := range []string{"success", "missing check", "review changed"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("MYCODE_HOME", t.TempDir())
			repo := t.TempDir()
			initTempGitRepo(t, repo)
			calls := make(chan string, 4)
			runner := funcRunner{func(ctx context.Context, req agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
				file := filepath.Join(req.WorktreePath, "feature.txt")
				calls <- req.WorktreePath
				switch len(calls) {
				case 1:
					if err := os.WriteFile(file, []byte("implementation\n"), 0644); err != nil {
						t.Error(err)
					}
				case 2, 3, 4:
					b, err := os.ReadFile(file)
					if err != nil || string(b) != "implementation\n" {
						t.Errorf("wrong input: %q %v", b, err)
					}
					if len(calls) == 2 && mode == "review changed" {
						_ = os.WriteFile(file, []byte("unexpected edit"), 0644)
					}
					if len(calls) == 3 && (!strings.Contains(req.Prompt, "git diff --check") || strings.Contains(req.Prompt, "obsolete check")) {
						t.Error("edited check missing or stale command included")
					}
					if len(calls) == 4 || len(calls) == 3 && mode != "missing check" {
						cmd := exec.CommandContext(ctx, "git", "diff", "--check")
						cmd.Dir = req.WorktreePath
						if err := cmd.Run(); err != nil {
							t.Error(err)
						}
						code := 0
						emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "c", ToolCommand: "/bin/zsh -lc 'git diff --check'", ToolExitCode: &code})
					}
				}
				emit(agent.Event{Kind: agent.EventText, Text: "done"})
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
			project, err := e.RegisterRepo(t.Context(), repo)
			if err != nil {
				t.Fatal(err)
			}
			spec, err := DeliveryDraft(project.ID, "codex", "Implement feature", "obsolete check", false)
			if err != nil || len(calls) != 0 {
				t.Fatal("draft started a run", err)
			}
			spec.Nodes[2].Check = "git diff --check"
			g, err := e.Workflows().Start(t.Context(), spec)
			if err != nil {
				t.Fatal(err)
			}
			end := waitForGraph(t, e, g.ID)
			if mode != "success" {
				if end.Status == task.Succeeded || mode == "review changed" && len(calls) != 2 || mode == "missing check" && end.Nodes[2].Reason != "check_failed" {
					t.Fatal(end)
				}
				if mode == "missing check" {
					if _, err := e.Workflows().Resume(t.Context(), g.ID); err != nil {
						t.Fatal(err)
					}
					again := waitForGraph(t, e, g.ID)
					if again.Status != task.Succeeded || len(calls) != 4 || again.Nodes[2].Attempts != 2 ||
						again.Nodes[2].RunID == end.Nodes[2].RunID || again.Nodes[2].InputVersion != end.Nodes[2].InputVersion {
						t.Fatalf("failed to recheck the original input: %+v", again)
					}
				}
				return
			}
			if end.Status != task.Succeeded || len(calls) != 3 || end.Nodes[1].InputVersion == "" || end.Nodes[2].InputVersion != end.Nodes[1].InputVersion {
				t.Fatalf("bad delivery: %+v", end)
			}
			one, two, three := <-calls, <-calls, <-calls
			if one == two || one == three || two == three {
				t.Fatal("shared tree")
			}
			if _, err := os.Stat(filepath.Join(repo, "feature.txt")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("original changed")
			}
			v := end.Nodes[2]
			page, err := ReviewTurn(t.Context(), e, v.ThreadID, ReviewCommand{Action: "list"})
			if err != nil || len(page.Turns) != 1 || page.Turns[0].State != "review" || page.Turns[0].Stale {
				t.Fatalf("expected current result: %+v %v", page.Turns, err)
			}
			row := page.Turns[0]
			if err := os.WriteFile(filepath.Join(one, "feature.txt"), []byte("later edit"), 0644); err != nil {
				t.Fatal(err)
			}
			page, err = ReviewTurn(t.Context(), e, v.ThreadID, ReviewCommand{Action: "list"})
			if err != nil || len(page.Turns) != 1 || !page.Turns[0].Stale {
				t.Fatalf("source edit not detected: %+v %v", page.Turns, err)
			}
			if _, err = ReviewTurn(t.Context(), e, v.ThreadID, ReviewCommand{Action: "accept", RunID: row.RunID, Version: row.Version}); err == nil {
				t.Fatal("accepted stale implementation")
			}
		})
	}
}
