package core

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"

	"mycode/internal/agent"
	"mycode/internal/git"
)

func TestWorkspaceServiceOwnsOrderedCatalog(t *testing.T) {
	e := &Engine{}
	repos := []Repo{
		{ID: "one", Name: "two", Path: "first", Branches: []string{"main"}, SubRepos: []string{"demo"}, AvatarPath: "first.png"},
		{ID: "two", Name: "project", Path: "second"},
	}
	e.SyncRepos(repos)
	before := e.Workspaces()
	repos[0].Branches[0] = "changed"
	repos[0].SubRepos[0] = "changed"
	if before.Matches(repos) {
		t.Fatal("input aliases catalog")
	}
	snapshot := before.Repos()
	snapshot[0].Branches[0] = "other"
	got, err := before.Resolve("")
	if err != nil || got.ID != "one" || got.Branches[0] != "main" || got.SubRepos[0] != "demo" {
		t.Fatalf("default = %+v, %v", got, err)
	}
	for _, name := range []string{"two", "PROJECT", "second"} {
		if got, err := before.Resolve(name); err != nil || got.ID != "two" {
			t.Fatalf("lookup %q = %+v, %v", name, got, err)
		}
	}
	reversed := before.Repos()
	slices.Reverse(reversed)
	if before.Matches(reversed) {
		t.Fatal("order changes the default project")
	}
	e.SyncRepos(reversed)
	if got, _ := e.Workspaces().Resolve(""); got.ID != "two" {
		t.Fatalf("wrong default: %+v", got)
	}
	next, r, added := before.withRepo(git.RepoInfo{Root: "first", Name: "updated"}, "two")
	if added || r.ID != "one" || r.AvatarPath != "first.png" {
		t.Fatalf("refresh changed identity: %+v", r)
	}
	next, r, added = next.withRepo(git.RepoInfo{Root: "third"}, "two")
	if !added || r.ID == "" || r.ID == "two" {
		t.Fatalf("duplicate ID: %+v", r)
	}
	next, ok := next.withoutRepo("one")
	if _, err := next.Resolve("one"); !ok || !errors.Is(err, ErrRepoNotFound) {
		t.Fatal("removed repository is still resolvable")
	}
	if got, _ := before.Resolve("one"); got.Name != "two" || len(before.Snapshot().Repos) != 2 {
		t.Fatal("replacement mutated an old snapshot")
	}
}

func TestWorkspaceServicePlansWithoutGit(t *testing.T) {
	w := WorkspaceService{repos: []Repo{{ID: "dev", Name: "app", Path: "src", BaseBranch: "trunk"}, {ID: "folder", Path: "docs", NonGit: true}}}
	in := CreateThreadInput{WorkspaceMode: "worktree"}
	defaults := ThreadDefaults{BranchSlug: "test"}
	th := &Thread{Provider: "codex"}
	plan, err := w.planThread(t.Context(), th, in, defaults, "trees")
	if err != nil || plan == nil || plan.Branch != "feat/test" || plan.BaseBranch != "trunk" || plan.WorktreePath != filepath.Join("trees", "src", "test") || plan.RepoID != "dev" {
		t.Fatalf("worktree plan = %+v, %v", plan, err)
	}
	in.RepoName = "folder"
	th = &Thread{}
	plan, err = w.planThread(t.Context(), th, in, defaults, "trees")
	if err != nil || plan != nil || th.Workspace != "main" || th.WorktreePath != "docs" {
		t.Fatalf("plain folder: %+v, %v", th, err)
	}
}

func TestWorkspaceEventsOnlyThrottleHints(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		bus := NewEventBus(10)
		w := bus.Events()
		w.Thread("thread.created", "one")
		w.AgentChange("one", agent.EventText, nil)
		w.AgentChange("one", agent.EventThinking, nil)
		w.AgentChange("two", agent.EventText, nil)
		w.AgentChange("one", agent.EventText, "delta")
		w.AgentChange("one", agent.EventThinking, "thought")
		r := TurnReport{ThreadID: "one", RunID: "turn", Status: "ready", Outcome: agent.TurnFailed}
		w.Finish(r)
		w.AgentChange("one", agent.EventText, nil)
		events, resync, _, unsub := bus.Subscribe(1)
		defer unsub()
		want := []string{"message.delta", "message.delta", "message.delta", "message.thinking", "thread.finished", "message.delta"}
		if resync || len(events) != len(want) {
			t.Fatalf("unexpected replay: %+v", events)
		}
		for i, ev := range events {
			if ev.Kind != want[i] {
				t.Fatalf("event %d = %+v", i, ev)
			}
		}
		if events[2].Payload != "delta" || events[3].Payload != "thought" || events[4].Payload.(map[string]string)["run_id"] != r.Hook().Meta["run_id"] {
			t.Fatal("lost payload or inconsistent run ID")
		}
	})
}
