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
	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/core"
	"mycode/internal/pluginhost"
	"mycode/internal/remote"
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
