package core

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/git"
	"mycode/internal/pluginhost"
)

func newHookPluginManager(t *testing.T, stages []plugin.HookStage, eval func(context.Context, plugin.HookRequest) (*plugin.HookDecision, error)) *pluginhost.Manager {
	t.Helper()
	ctx := context.Background()
	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: t.TempDir(),
		Role:    plugin.RoleDesktop,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close(context.Background()) })
	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	mf := plugin.Manifest{
		ID:          "test-convergence-hook",
		Name:        sdui.LocalizedText{"en": "Convergence Hook"},
		Version:     "1.0.0",
		Runtime:     plugin.RuntimeInProcess,
		FailClosed:  true,
		Permissions: []plugin.Permission{plugin.PermWorkspaceHook},
		Hooks:       stages,
	}
	err = mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:                 mf.ID,
		Enabled:            true,
		Verified:           true,
		Source:             "builtin",
		Manifest:           mf,
		GrantedPermissions: mf.Permissions,
	}, &pluginhost.InProcessHandler{
		HookStages:   stages,
		EvaluateHook: eval,
	})
	if err != nil {
		t.Fatalf("RegisterInProcessPlugin: %v", err)
	}
	return mgr
}

func TestEngineEmbeddedModeSkipsAutoLoadHooksAndPersist(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	eng, err := NewEngine(Options{
		PrefsPath:            prefsPath,
		HostName:             "Desktop Embedded",
		DisableAutoLoad:      true,
		DisableHookServer:    true,
		DisablePersist:       true,
		DisableRegistryWatch: true,
	})
	if err != nil {
		t.Fatalf("NewEngine embedded: %v", err)
	}
	defer eng.Close()

	if eng.HookServer() != nil {
		t.Fatalf("expected nil HookServer when DisableHookServer is set")
	}
	if eng.Runner() != nil {
		t.Fatalf("expected nil Runner when DisableAutoLoad is set and no Runner provided")
	}

	eng.SyncRepos([]Repo{{
		ID:         "r1",
		Name:       "alpha",
		Path:       "/tmp/alpha",
		BaseBranch: "main",
		RemoteHost: "github.com",
		RemoteSlug: "acme/alpha",
	}})
	snap := eng.WorkspaceSnapshot()
	if len(snap.Repos) != 1 || snap.Repos[0].ID != "r1" || snap.Repos[0].Name != "alpha" {
		t.Fatalf("unexpected WorkspaceSnapshot: %+v", snap.Repos)
	}
	if !eng.RemoveRepo("r1") || len(eng.Repos()) != 0 {
		t.Fatalf("expected RemoveRepo to remove r1")
	}
	if _, err := os.Stat(prefsPath); !os.IsNotExist(err) {
		t.Fatalf("expected DisablePersist to avoid writing %s, got err=%v", prefsPath, err)
	}
}

type funcRunner struct {
	start func(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error)
}

func (f funcRunner) Start(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	return f.start(ctx, req, onEvent)
}

func TestEngineUpdateQueuePromoteRemoveAndSend(t *testing.T) {
	gate := make(chan struct{})
	var (
		mu      sync.Mutex
		prompts []string
	)
	runner := funcRunner{
		start: func(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
			mu.Lock()
			prompts = append(prompts, req.Prompt)
			idx := len(prompts)
			mu.Unlock()
			done := make(chan struct{})
			cancel := make(chan struct{})
			go func() {
				defer close(done)
				if idx == 1 {
					select {
					case <-gate:
					case <-cancel:
						onEvent(agent.Event{Kind: agent.EventDone, Outcome: agent.TurnCancelled})
						return
					case <-ctx.Done():
						return
					}
				}
				onEvent(agent.Event{Kind: agent.EventText, Text: "reply:" + req.Prompt})
				onEvent(agent.Event{Kind: agent.EventDone})
			}()
			var once sync.Once
			return agent.NewRunHandle(func() { once.Do(func() { close(cancel) }) }, done), nil
		},
	}

	eng, err := NewEngine(Options{
		PrefsPath:         filepath.Join(t.TempDir(), "preferences.json"),
		DisableHookServer: true,
		Runner:            runner,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	th, err := eng.CreateThread(context.Background(), CreateThreadInput{
		WorkspaceMode: "quick",
		Provider:      "claude",
		Prompt:        "first",
	})
	if err != nil {
		t.Fatalf("CreateThread: %v", err)
	}
	m2, err := eng.SendMessage(context.Background(), th.ID, SendMessageInput{Text: "second"})
	if err != nil {
		t.Fatalf("queue second: %v", err)
	}
	m3, err := eng.SendMessage(context.Background(), th.ID, SendMessageInput{Text: "third"})
	if err != nil {
		t.Fatalf("queue third: %v", err)
	}

	// Promote third ahead of second.
	found, err := eng.UpdateQueue(context.Background(), th.ID, m3.ID, "promote")
	if err != nil || !found {
		t.Fatalf("promote failed: found=%v err=%v", found, err)
	}
	detail, err := eng.ThreadByID(th.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !detail.CanManageQueue || len(detail.QueuedMessages) != 2 || detail.QueuedMessages[0].ID != m3.ID || detail.QueuedMessages[1].ID != m2.ID {
		t.Fatalf("unexpected queue after promote: canManage=%v queue=%+v", detail.CanManageQueue, detail.QueuedMessages)
	}

	// Remove second.
	found, err = eng.UpdateQueue(context.Background(), th.ID, m2.ID, "remove")
	if err != nil || !found {
		t.Fatalf("remove failed: found=%v err=%v", found, err)
	}

	// Immediately send third (cancels first and dispatches third).
	found, err = eng.UpdateQueue(context.Background(), th.ID, m3.ID, "send")
	if err != nil || !found {
		t.Fatalf("send failed: found=%v err=%v", found, err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		cur, err := eng.ThreadByID(th.ID)
		if err == nil && cur.Status == "ready" && len(cur.QueuedMessages) == 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	mu.Lock()
	gotPrompts := append([]string(nil), prompts...)
	mu.Unlock()
	if len(gotPrompts) != 2 || gotPrompts[0] != "first" || gotPrompts[1] != "third" {
		t.Fatalf("expected prompts [first third], got %v", gotPrompts)
	}
}

func TestEngineEvaluatePreToolUseAndPrePrompt(t *testing.T) {
	mgr := newHookPluginManager(t, []plugin.HookStage{plugin.HookPrePrompt, plugin.HookPreToolUse}, func(_ context.Context, req plugin.HookRequest) (*plugin.HookDecision, error) {
		switch req.Stage {
		case plugin.HookPrePrompt:
			if strings.Contains(req.Prompt, "SECRET") {
				return &plugin.HookDecision{Allow: false, BlockReason: "no secrets"}, nil
			}
			return &plugin.HookDecision{Allow: true, MutatedPrompt: "clean:" + req.Prompt}, nil
		case plugin.HookPreToolUse:
			if strings.Contains(req.ToolCommand, "rm -rf") {
				return &plugin.HookDecision{Allow: false, BlockCode: "rm_block", BlockReason: "destructive command"}, nil
			}
			return &plugin.HookDecision{Allow: true, Annotations: []string{"audited"}}, nil
		}
		return &plugin.HookDecision{Allow: true}, nil
	})

	eng, err := NewEngine(Options{
		DisableAutoLoad:   true,
		DisableHookServer: true,
		DisablePersist:    true,
		PluginManager:     mgr,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	_, allowed, reason := eng.EvaluatePrePrompt(context.Background(), plugin.HookRequest{Prompt: "leak SECRET"})
	if allowed || reason != "no secrets" {
		t.Fatalf("expected pre_prompt block, got allowed=%v reason=%q", allowed, reason)
	}
	mutated, allowed, _ := eng.EvaluatePrePrompt(context.Background(), plugin.HookRequest{Prompt: "hello"})
	if !allowed || mutated != "clean:hello" {
		t.Fatalf("expected mutated prompt, got allowed=%v mutated=%q", allowed, mutated)
	}

	_, _, ch, unsub := eng.Bus().Subscribe(0)
	defer unsub()

	blocked := eng.EvaluatePreToolUse(context.Background(), agent.HookEvent{
		ThreadID: "th-1",
		ToolName: "bash",
		Command:  "rm -rf /",
	})
	if blocked.Allowed || blocked.BlockReason != "destructive command" || blocked.BlockCode != "rm_block" {
		t.Fatalf("unexpected PreToolUse block result: %+v", blocked)
	}
	select {
	case ev := <-ch:
		if ev.Kind != "hook.blocked" {
			t.Fatalf("expected hook.blocked event, got %q", ev.Kind)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for hook.blocked event")
	}

	annotated := eng.EvaluatePreToolUse(context.Background(), agent.HookEvent{
		ThreadID: "th-1",
		ToolName: "bash",
		Command:  "git status",
	})
	if !annotated.Allowed || len(annotated.Annotations) != 1 || annotated.Annotations[0] != "audited" {
		t.Fatalf("unexpected PreToolUse annotate result: %+v", annotated)
	}
}

func TestEngineCommitWorktreePRAndWorktreeLifecycleHooks(t *testing.T) {
	var (
		mu           sync.Mutex
		hookStages   []plugin.HookStage
		blockCommits = true
		blockPRs     = true
	)
	mgr := newHookPluginManager(t, []plugin.HookStage{
		plugin.HookPreCommit,
		plugin.HookPreCreatePR,
		plugin.HookOnWorktreeCreate,
		plugin.HookOnWorktreeRemove,
	}, func(_ context.Context, req plugin.HookRequest) (*plugin.HookDecision, error) {
		mu.Lock()
		hookStages = append(hookStages, req.Stage)
		bc, bp := blockCommits, blockPRs
		mu.Unlock()
		if req.Stage == plugin.HookPreCommit && bc {
			return &plugin.HookDecision{Allow: false, BlockReason: "commit policy blocked"}, nil
		}
		if req.Stage == plugin.HookPreCreatePR && bp {
			return &plugin.HookDecision{Allow: false, BlockReason: "pr policy blocked"}, nil
		}
		return &plugin.HookDecision{Allow: true}, nil
	})

	repoDir := filepath.Join(t.TempDir(), "repo")
	initTempGitRepo(t, repoDir)

	eng, err := NewEngine(Options{
		DisableAutoLoad:   true,
		DisableHookServer: true,
		DisablePersist:    true,
		PluginManager:     mgr,
		CreatePRFunc: func(_ context.Context, _, _, title, _ string) (PRResult, error) {
			return PRResult{Number: "#42", URL: "https://example.test/pr/42"}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	// Worktree create + lock + remove.
	wtTarget := filepath.Join(t.TempDir(), "wt-task")
	runSetup := false
	branch, wtPath, _, err := eng.CreateWorktree(context.Background(), CreateWorktreeRequest{
		RepoID:         "r1",
		RepoName:       "repo",
		RepoPath:       repoDir,
		WorktreePath:   wtTarget,
		Branch:         "feat/convergence",
		BaseBranch:     "main",
		RunSetupScript: &runSetup,
	})
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}

	// PreCommit block -> then allow.
	if err := os.WriteFile(filepath.Join(wtPath, "note.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := eng.CommitWorktree(context.Background(), CommitWorktreeRequest{
		WorktreePath: wtPath,
		Branch:       branch,
		Message:      "test commit",
	}); err == nil || !strings.Contains(err.Error(), "commit policy blocked") {
		t.Fatalf("expected pre_commit block error, got %v", err)
	}
	mu.Lock()
	blockCommits = false
	mu.Unlock()
	if _, _, err := eng.CommitWorktree(context.Background(), CommitWorktreeRequest{
		WorktreePath: wtPath,
		Branch:       branch,
		Message:      "test commit",
	}); err != nil {
		t.Fatalf("CommitWorktree allowed failed: %v", err)
	}

	// PreCreatePR block -> then allow.
	if _, err := eng.CreateWorktreePR(context.Background(), CreatePRRequest{
		WorktreePath: wtPath,
		BaseBranch:   "main",
		Title:        "Converge",
	}); err == nil || !strings.Contains(err.Error(), "pr policy blocked") {
		t.Fatalf("expected pre_create_pr block error, got %v", err)
	}
	mu.Lock()
	blockPRs = false
	mu.Unlock()
	pr, err := eng.CreateWorktreePR(context.Background(), CreatePRRequest{
		WorktreePath: wtPath,
		BaseBranch:   "main",
		Title:        "Converge",
	})
	if err != nil || pr.Number != "#42" {
		t.Fatalf("CreateWorktreePR allowed failed: pr=%+v err=%v", pr, err)
	}

	// Exclusive worktree removal lock.
	release, ok := eng.BeginWorktreeRemoval("k1")
	if !ok || !eng.IsRemovingWorktree("k1") {
		t.Fatal("expected BeginWorktreeRemoval to claim lock")
	}
	if _, second := eng.BeginWorktreeRemoval("k1"); second {
		t.Fatal("expected duplicate BeginWorktreeRemoval to fail")
	}
	release()
	if eng.IsRemovingWorktree("k1") {
		t.Fatal("expected release to clear removingWorktrees lock")
	}

	if _, err := eng.RemoveWorktree(context.Background(), RemoveWorktreeRequest{
		RepoPath:     repoDir,
		WorktreePath: wtPath,
		Branch:       branch,
		BaseBranch:   "main",
	}); err != nil {
		t.Fatalf("RemoveWorktree: %v", err)
	}
}

func TestTurnDiffBaselineAndComputeTurnChanges(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "repo")
	initTempGitRepo(t, dir)

	// Pre-existing dirty file before the turn starts.
	if err := os.WriteFile(filepath.Join(dir, "preexisting.txt"), []byte("before\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	base := CaptureTurnDiffBaseline(context.Background(), dir, "main", false, nil, time.Now())
	if !base.Valid {
		t.Fatal("expected valid TurnDiffBaseline")
	}

	// Turn creates and commits a new file without touching preexisting.txt.
	if err := os.WriteFile(filepath.Join(dir, "authored.txt"), []byte("during turn\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"add", "authored.txt"},
		{"commit", "-m", "turn work"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s (%v)", args, out, err)
		}
	}

	afterChanges, err := git.StatusAndDiffs(context.Background(), dir, "main")
	if err != nil {
		t.Fatalf("StatusAndDiffs: %v", err)
	}
	turnChanges := ComputeTurnChanges(context.Background(), dir, base, afterChanges)
	if len(turnChanges) != 1 || turnChanges[0].Path != "authored.txt" {
		t.Fatalf("expected only authored.txt in turnChanges, got %+v", turnChanges)
	}
}

func TestEngineLosslessPreferencesPersistenceRoundTrip(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	initial := config.Preferences{
		Repos: []config.SavedRepo{{
			ID:         "r-1",
			Name:       "mycode",
			Path:       "/tmp/mycode",
			BaseBranch: "main",
			RemoteHost: "github.com",
			RemoteSlug: "acme/mycode",
			AvatarPath: "/tmp/avatar.png",
		}},
		Threads: []config.SavedThread{{
			ID:              "th-1",
			RepoID:          "r-1",
			Title:           "Converge",
			Workspace:       "quick",
			Provider:        "claude",
			Pinned:          true,
			Goal:            &config.SavedGoal{Objective: "ship", Status: "active"},
			HandoffSource:   "codex",
			HandoffGoal:     "continue",
			ContextWindowID: "1m",
		}},
	}
	if err := config.SaveIndex(prefsPath, initial); err != nil {
		t.Fatalf("SaveIndex: %v", err)
	}

	eng, err := NewEngine(Options{
		PrefsPath:         prefsPath,
		DisableHookServer: true,
		Runner:            &fakeRunner{},
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	// Trigger persistLocked via UpdateThread.
	unread := true
	if _, err := eng.UpdateThread(context.Background(), "th-1", UpdateThreadInput{Unread: &unread}); err != nil {
		t.Fatalf("UpdateThread: %v", err)
	}

	reloaded, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if len(reloaded.Repos) != 1 || reloaded.Repos[0].RemoteHost != "github.com" || reloaded.Repos[0].RemoteSlug != "acme/mycode" || reloaded.Repos[0].AvatarPath != "/tmp/avatar.png" {
		t.Fatalf("repo metadata lost on round-trip: %+v", reloaded.Repos)
	}
	if len(reloaded.Threads) != 1 {
		t.Fatalf("expected 1 thread, got %d", len(reloaded.Threads))
	}
	rt := reloaded.Threads[0]
	if !rt.Pinned || rt.Goal == nil || rt.Goal.Objective != "ship" || rt.HandoffSource != "codex" || rt.HandoffGoal != "continue" || rt.ContextWindowID != "1m" {
		t.Fatalf("thread desktop metadata lost on round-trip: %+v", rt)
	}
}
