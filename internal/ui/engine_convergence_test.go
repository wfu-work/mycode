package mycodeui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/core"
	"mycode/internal/pluginhost"
	"mycode/internal/remote"
	"mycode/internal/storage"
)

func TestDesktopAppSharesEngineEventBusAndPluginRemoteAPI(t *testing.T) {
	ctx := context.Background()
	reg := agent.NewCoreRegistry()
	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: t.TempDir(),
		Role:    plugin.RoleDesktop,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}

	app := NewApp()
	app.DisableLiveTerminal()
	app.Registry = reg
	app.AttachPluginManager(mgr)
	defer app.Close()

	if app.Engine == nil {
		t.Fatal("expected NewApp to attach an embedded core.Engine")
	}
	if app.ensureRemoteBus() != app.Engine.Bus() {
		t.Fatal("expected desktop remote bus and Engine.Bus() to be the exact same EventBus")
	}

	auth, err := remote.NewAuthStore(filepath.Join(t.TempDir(), "remote-devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	code := auth.CreatePairingCode(5 * time.Minute)
	_, token, err := auth.ExchangePairingCode(code, "Test Phone")
	if err != nil {
		t.Fatal(err)
	}

	// Verify /api/v1/plugins is served via desktopRemoteAdapter.Plugins() -> app.Engine.Plugins().
	req := httptest.NewRequest(http.MethodGet, "/api/v1/plugins", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	app.RemoteHandler(auth).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/plugins status=%d body=%s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Role string `json:"role"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode /api/v1/plugins: %v", err)
	}
	if payload.Role != string(plugin.RoleDesktop) {
		t.Fatalf("expected desktop plugin role %q, got %q", plugin.RoleDesktop, payload.Role)
	}
}

func TestDesktopAppRepoAndWorkspaceSnapshotConvergeOnEngine(t *testing.T) {
	dir := t.TempDir()
	runSyntheticGit(t, dir, "init", "-b", "main")
	runSyntheticGit(t, dir, "commit", "--allow-empty", "-m", "init")

	app := NewApp()
	app.DisableLiveTerminal()
	defer app.Close()

	repo, err := app.AddLocalRepo(dir)
	if err != nil {
		t.Fatalf("AddLocalRepo: %v", err)
	}
	engRepos := app.Engine.Repos()
	if len(engRepos) != 1 || engRepos[0].ID != repo.ID || filepath.Clean(engRepos[0].Path) != filepath.Clean(repo.Path) {
		t.Fatalf("expected Engine.Repos() to mirror registered repo, got %+v", engRepos)
	}

	wsSnap, err := app.WorkspaceSnapshot(context.Background())
	if err != nil {
		t.Fatalf("WorkspaceSnapshot: %v", err)
	}
	if len(wsSnap.Repos) != 1 || wsSnap.Repos[0].ID != repo.ID {
		t.Fatalf("unexpected WorkspaceSnapshot: %+v", wsSnap.Repos)
	}

	app.removeRepo(repo.ID)
	if len(app.Engine.Repos()) != 0 {
		t.Fatalf("expected Engine.Repos() to be empty after removeRepo, got %+v", app.Engine.Repos())
	}
}

func TestDesktopAppWorktreeRemovalLockConvergesOnEngine(t *testing.T) {
	app := NewApp()
	app.DisableLiveTerminal()
	defer app.Close()

	th := &Thread{
		ID:           "th-lock",
		RepoID:       "r1",
		Branch:       "feat/lock",
		WorktreePath: "/tmp/wt-lock",
		Workspace:    WorkspaceWorktree,
		Provider:     ProviderClaude,
		Status:       StatusReady,
		IsDemo:       false,
	}
	app.Threads = []*Thread{th}

	key := threadWorktreeKey(th)
	release, ok := app.Engine.BeginWorktreeRemoval(key)
	if !ok {
		t.Fatal("expected BeginWorktreeRemoval to succeed")
	}
	if !app.isRemovingWorktree(th) {
		t.Fatal("expected App.isRemovingWorktree to reflect Engine's removal lock")
	}
	adapter := &desktopRemoteAdapter{app: app}
	if _, err := adapter.SendMessage(context.Background(), th.ID, core.SendMessageInput{Text: "hi"}); !errors.Is(err, core.ErrWorktreeBusy) {
		t.Fatalf("expected ErrWorktreeBusy while Engine holds worktree lock, got %v", err)
	}
	release()
	if app.isRemovingWorktree(th) {
		t.Fatal("expected App.isRemovingWorktree to clear after Engine lock release")
	}
}

func TestDesktopRemoteCommitAndPRHooksConvergeOnEngine(t *testing.T) {
	ctx := context.Background()
	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: t.TempDir(),
		Role:    plugin.RoleDesktop,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	mf := plugin.Manifest{
		ID:          "test-git-guard",
		Name:        sdui.LocalizedText{"en": "Git Guard"},
		Version:     "1.0.0",
		Runtime:     plugin.RuntimeInProcess,
		FailClosed:  true,
		Permissions: []plugin.Permission{plugin.PermWorkspaceHook},
		Hooks:       []plugin.HookStage{plugin.HookPreCommit, plugin.HookPreCreatePR},
	}
	err = mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:                 mf.ID,
		Enabled:            true,
		Verified:           true,
		Source:             "builtin",
		Manifest:           mf,
		GrantedPermissions: mf.Permissions,
	}, &pluginhost.InProcessHandler{
		HookStages: mf.Hooks,
		EvaluateHook: func(_ context.Context, req plugin.HookRequest) (*plugin.HookDecision, error) {
			switch req.Stage {
			case plugin.HookPreCommit:
				return &plugin.HookDecision{Allow: false, BlockReason: "blocked commit via engine"}, nil
			case plugin.HookPreCreatePR:
				return &plugin.HookDecision{Allow: false, BlockReason: "blocked pr via engine"}, nil
			}
			return &plugin.HookDecision{Allow: true}, nil
		},
	})
	if err != nil {
		t.Fatalf("RegisterInProcessPlugin: %v", err)
	}

	dir := t.TempDir()
	runSyntheticGit(t, dir, "init", "-b", "main")
	runSyntheticGit(t, dir, "commit", "--allow-empty", "-m", "init")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	app := NewApp()
	app.DisableLiveTerminal()
	app.AttachPluginManager(mgr)
	defer app.Close()

	app.Repos = []Repo{{ID: "r1", Name: "demo", Path: dir, BaseBranch: "main"}}
	app.Threads = []*Thread{{
		ID:           "th-git",
		RepoID:       "r1",
		Branch:       "main",
		BaseBranch:   "main",
		WorktreePath: dir,
		Workspace:    WorkspaceMainRepo,
		Provider:     ProviderClaude,
		Status:       StatusReady,
	}}

	adapter := &desktopRemoteAdapter{app: app}
	if _, err := adapter.CommitAndPush(ctx, "th-git", "wip"); err == nil || !strings.Contains(err.Error(), "blocked commit via engine") {
		t.Fatalf("expected Engine pre_commit block, got %v", err)
	}
	if _, err := adapter.CreatePR(ctx, "th-git", "title", "body"); err == nil || !strings.Contains(err.Error(), "blocked pr via engine") {
		t.Fatalf("expected Engine pre_create_pr block, got %v", err)
	}
}

func TestDesktopEngineRuntimePointersNotOverwrittenByEnsureEngine(t *testing.T) {
	ctx := context.Background()
	app := NewApp()
	app.DisableLiveTerminal()
	defer app.Close()

	// Mutating Engine directly must NOT be clobbered by subsequent ensureEngine() calls.
	customReg := agent.NewCoreRegistry()
	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: t.TempDir(),
		Role:    plugin.RoleDesktop,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close(context.Background()) })

	fakeRunner := agent.NewExecRunnerWithRegistry(customReg)
	app.Engine.SetRegistry(customReg)
	app.Engine.SetRunner(fakeRunner)
	app.Engine.SetPluginManager(mgr)

	// Calling ensureEngine() must preserve Engine as single source of truth.
	eng := app.ensureEngine()
	if eng.Registry() != customReg {
		t.Fatalf("ensureEngine clobbered Engine.Registry()")
	}
	if eng.Runner() != fakeRunner {
		t.Fatalf("ensureEngine clobbered Engine.Runner()")
	}
	if eng.Plugins() != mgr {
		t.Fatalf("ensureEngine clobbered Engine.Plugins()")
	}
}

func TestDesktopRealRepoUpsertEditAndDemoIsolation(t *testing.T) {
	app := NewApp()
	app.DisableLiveTerminal()
	defer app.Close()

	// Seeded demo repos must never leak into core.Engine.
	if got := app.Engine.Repos(); len(got) != 0 {
		t.Fatalf("expected Engine.Repos() empty while only demo repos exist, got %+v", got)
	}

	dir1 := t.TempDir()
	runSyntheticGit(t, dir1, "init", "-b", "main")
	runSyntheticGit(t, dir1, "commit", "--allow-empty", "-m", "init")
	dir2 := t.TempDir()
	runSyntheticGit(t, dir2, "init", "-b", "develop")
	runSyntheticGit(t, dir2, "commit", "--allow-empty", "-m", "init")

	repo1, err := app.AddLocalRepo(dir1)
	if err != nil {
		t.Fatalf("AddLocalRepo(dir1): %v", err)
	}
	// Registering the same path again must upsert in place with the same ID.
	repo1Again, err := app.AddLocalRepo(dir1)
	if err != nil {
		t.Fatalf("AddLocalRepo(dir1 again): %v", err)
	}
	if repo1Again.ID != repo1.ID {
		t.Fatalf("expected idempotent upsert ID %q, got %q", repo1.ID, repo1Again.ID)
	}
	if got := app.Engine.Repos(); len(got) != 1 || got[0].ID != repo1.ID {
		t.Fatalf("expected 1 repo in Engine after idempotent upsert, got %+v", got)
	}

	// Edit project name and path via confirmEditProject -> Engine must stay in sync with no stale path.
	app.CreateProject = CreateProjectModalState{
		Open:       true,
		EditRepoID: repo1.ID,
		Name:       "Renamed Project",
		Folder:     dir2,
	}
	app.confirmEditProject()
	engRepos := app.Engine.Repos()
	if len(engRepos) != 1 {
		t.Fatalf("expected 1 repo in Engine after edit, got %+v", engRepos)
	}
	wantDir2 := dir2
	if eval, err := filepath.EvalSymlinks(dir2); err == nil {
		wantDir2 = eval
	}
	gotPath := engRepos[0].Path
	if eval, err := filepath.EvalSymlinks(gotPath); err == nil {
		gotPath = eval
	}
	if engRepos[0].ID != repo1.ID || engRepos[0].Name != "Renamed Project" || filepath.Clean(gotPath) != filepath.Clean(wantDir2) {
		t.Fatalf("unexpected Engine repo after confirmEditProject: %+v (want path %q)", engRepos[0], wantDir2)
	}
	// Verify SetRegistry / SetRunner update Engine once cleanly.
	app.SetRegistry(agent.NewCoreRegistry())
	if app.Engine.Registry() != app.Registry {
		t.Fatalf("expected SetRegistry to sync Engine.Registry()")
	}
	r := agent.NewExecRunnerWithRegistry(app.Registry)
	app.SetRunner(r)
	if app.Engine.Runner() != r || app.runner() != r {
		t.Fatalf("expected SetRunner to sync Engine.Runner()")
	}
}

func TestDesktopAndHeadlessProduceIdenticalSavedThreadAndMessages(t *testing.T) {
	startedAt := time.Date(2026, 6, 15, 9, 30, 0, 0, time.UTC)
	finishedAt := startedAt.Add(14 * time.Second)
	exitCode := 0

	qBytes, err := json.Marshal([]savedQuestion{{
		ID:        "q-1",
		Items:     []agent.QuestionItem{{Prompt: "Proceed?", Options: []agent.QuestionOption{{Label: "Yes"}}}},
		Answers:   []agent.QuestionAnswer{{Selected: []int{0}}},
		Submitted: true,
	}})
	if err != nil {
		t.Fatal(err)
	}

	inputPrefs := config.Preferences{
		Onboarded: true,
		Repos: []config.SavedRepo{{
			ID:         "r-parity",
			Name:       "acme/parity",
			Path:       t.TempDir(),
			BaseBranch: "main",
			RemoteHost: "github.com",
			RemoteSlug: "acme/parity",
			AvatarPath: "/tmp/avatar.png",
		}},
		Threads: []config.SavedThread{{
			ID:              "th-parity",
			RepoID:          "r-parity",
			Title:           "Unified persistence check",
			CustomTitle:     "Parity Pin",
			Branch:          "quick",
			BaseBranch:      "main",
			Workspace:       "quick",
			Provider:        "claude",
			ModelID:         "claude-sonnet-4",
			Effort:          "high",
			ServiceTier:     "fast",
			ModeKey:         string(agent.ModeAuto),
			ModelLabel:      "Claude Sonnet 4",
			SessionID:       "sess-parity",
			Unread:          true,
			Pinned:          true,
			Goal:            &config.SavedGoal{Objective: "verify parity", Status: "active"},
			HandoffSource:   "codex",
			HandoffGoal:     "keep going",
			ContextWindowID: "1m",
			LastActiveUnix:  finishedAt.Unix(),
			ReviewNotes: []config.SavedReviewNote{{
				ID:     "rn-1",
				Anchor: config.SavedReviewAnchor{Path: "main.go", Start: 12, End: 15},
				Text:   "looks good",
			}},
			Messages: []config.SavedMessage{
				{
					ID:          "m-u-1",
					IsUser:      true,
					Text:        "Verify persistence parity",
					SentAt:      startedAt,
					HandoffFrom: "codex",
					HandoffTo:   "claude",
					AutoHandoff: true,
				},
				{
					ID:                "m-a-1",
					IsUser:            false,
					Text:              "All checks green.",
					SentAt:            startedAt,
					FinishedAt:        finishedAt,
					Outcome:           "completed",
					WorkDuration:      "14s",
					TimelineRecorded:  true,
					ReasoningDuration: "3s",
					ReasoningSteps:    []string{"Checked serializer", "Verified fingerprint"},
					Plan: []config.SavedPlanStep{
						{Title: "Hydrate", Status: "done"},
						{Title: "Export", Status: "done"},
					},
					ChangedFiles: []config.SavedChangedFile{
						{Name: "persistence.go", Path: "internal/core/persistence.go", ChangeKind: "A", Added: 120, Deleted: 0},
					},
					Questions: qBytes,
					Usage: &config.SavedUsage{
						InputTokens:    1200,
						OutputTokens:   300,
						CachedTokens:   4800,
						ThinkingTokens: 90,
						TotalTokens:    6390,
						ContextUsed:    18000,
						ContextWindow:  200000,
						CostUSD:        0.025,
						DurationMs:     14000,
						TTFTMs:         820,
						TokensPerSec:   45.2,
					},
					UsageSteps: []config.SavedUsageStep{{
						StepID:        "st-1",
						Model:         "claude-sonnet-4",
						StartedAtUnix: startedAt.Unix(),
						DurationMs:    14000,
						TTFTMs:        820,
						TokensPerSec:  45.2,
						InputTokens:   1200,
						OutputTokens:  300,
						CachedTokens:  4800,
						TotalTokens:   6390,
						ContextUsed:   18000,
						ContextWindow: 200000,
						CostUSD:       0.025,
						IsCompact:     false,
					}},
					Approvals: []config.SavedApproval{{
						ToolID:   "tc-1",
						Headline: "Run go test ./...",
						Decision: "approved",
					}},
					CreatedPR: &config.SavedPRBadge{
						Repo:   "acme/parity",
						Number: "#99",
						Title:  "Unify persistence",
						URL:    "https://github.com/acme/parity/pull/99",
					},
					CI: []config.SavedCI{{
						Started: startedAt.Unix(),
						Branch:  "feat/parity",
						Head:    "deadbeef",
						URL:     "https://ci.example/99",
						Result:  "pass",
					}},
					BackgroundRun: &config.SavedAgentRun{
						ID:        "bg-1",
						StartedAt: startedAt,
					},
					Recovery: &config.SavedTurnRecovery{
						Prompt:          "Verify persistence parity",
						Images:          []string{"/tmp/shot.png"},
						Files:           []string{"main.go"},
						SessionID:       "sess-parity",
						StartedAt:       startedAt,
						InterruptedAt:   finishedAt,
						Reason:          "restart",
						AutoResumeCount: 1,
					},
					Tools: []config.SavedToolItem{{
						ID:         "tc-1",
						ParentID:   "tc-parent",
						Kind:       "command",
						Action:     "command",
						Target:     "go test ./...",
						Summary:    "Run tests",
						Command:    "go test ./...",
						Label:      "Bash",
						HookName:   "PreToolUse",
						Meta:       "1.1s",
						Detail:     "PASS",
						Images:     []string{"/tmp/chart.png"},
						ExitCode:   &exitCode,
						Failed:     false,
						Approval:   "approved",
						TextOffset: 5,
					}},
				},
			},
		}},
	}

	// 1. Hydrate & persist through Desktop App.
	desktopPrefsPath := filepath.Join(t.TempDir(), "preferences.json")
	app := NewApp()
	app.DisableLiveTerminal()
	defer app.Close()
	app.ApplyPreferences(desktopPrefsPath, inputPrefs)
	app.SavePreferences()

	desktopLoaded, err := storage.Load(desktopPrefsPath)
	if err != nil {
		t.Fatalf("load desktop preferences: %v", err)
	}

	// 2. Hydrate & export through Headless core.Engine.
	headlessPrefsPath := filepath.Join(t.TempDir(), "preferences.json")
	eng, err := core.NewEngine(core.Options{
		PrefsPath:            headlessPrefsPath,
		DisableAutoLoad:      true,
		DisableHookServer:    true,
		DisableRegistryWatch: true,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()
	eng.HydrateFromPreferences(inputPrefs)
	headlessRepos, headlessThreads, headlessMsgs := eng.ExportWorkspace()

	if len(desktopLoaded.Repos) != 1 || len(headlessRepos) != 1 {
		t.Fatalf("repo count mismatch: desktop=%d headless=%d", len(desktopLoaded.Repos), len(headlessRepos))
	}
	if len(desktopLoaded.Threads) != 1 || len(headlessThreads) != 1 {
		t.Fatalf("thread count mismatch: desktop=%d headless=%d", len(desktopLoaded.Threads), len(headlessThreads))
	}

	// Compare SavedThread index entries (clearing inline Messages so index schemas match 1:1).
	dt := desktopLoaded.Threads[0]
	desktopMsgs := dt.Messages
	dt.Messages = nil
	ht := headlessThreads[0]
	dtJSON, _ := json.Marshal(dt)
	htJSON, _ := json.Marshal(ht)
	if string(dtJSON) != string(htJSON) {
		t.Fatalf("Desktop and Headless SavedThread differ:\ndesktop : %s\nheadless: %s", dtJSON, htJSON)
	}

	// Compare SavedMessages byte-for-byte.
	dmJSON, _ := json.Marshal(desktopMsgs)
	hmJSON, _ := json.Marshal(headlessMsgs["th-parity"])
	if string(dmJSON) != string(hmJSON) {
		t.Fatalf("Desktop and Headless SavedMessages differ:\ndesktop : %s\nheadless: %s", dmJSON, hmJSON)
	}
	if core.SavedMessagesFingerprint(desktopMsgs) != core.SavedMessagesFingerprint(headlessMsgs["th-parity"]) {
		t.Fatalf("Desktop and Headless SavedMessagesFingerprint differ")
	}
}

func TestDesktopEngineBusSyncInvalidatesUISignals(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()

	app.StartEngineBusSync()
	defer app.StopEngineBusSync()

	beforeDiff := app.sig.diffRev.Peek()
	beforeSide := app.sig.sidebarRev.Peek()
	beforeChat := app.sig.chatRev.Peek()
	beforeSet := app.sig.settingsRev.Peek()

	app.Engine.Bus().Publish("diff.updated", map[string]any{"thread_id": "th-1"})
	app.Engine.Bus().Publish("thread.status", map[string]any{"thread_id": "th-1", "status": "ready"})
	app.Engine.Bus().Publish("agents.changed", map[string]any{"ts": 1})

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tester.Frame()
		if app.sig.diffRev.Peek() > beforeDiff &&
			app.sig.sidebarRev.Peek() > beforeSide &&
			app.sig.chatRev.Peek() > beforeChat &&
			app.sig.settingsRev.Peek() > beforeSet {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("expected Engine.Bus() events to bump UI signal revisions (diff %d->%d, side %d->%d, chat %d->%d, set %d->%d)",
		beforeDiff, app.sig.diffRev.Peek(),
		beforeSide, app.sig.sidebarRev.Peek(),
		beforeChat, app.sig.chatRev.Peek(),
		beforeSet, app.sig.settingsRev.Peek())
}
