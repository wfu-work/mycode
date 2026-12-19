package mycodeui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"testing"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/core"
	"mycode/internal/remote"
	"mycode/internal/storage"
)

type scopedModelProvider struct {
	*isolatedTestProvider
	fail bool
}

func (*scopedModelProvider) UsesWorkspaceModels() bool { return true }

func (p *scopedModelProvider) FetchModels(_ context.Context, _ agent.CLIStatus, dir string) ([]agent.ModelChoice, error) {
	if p.fail {
		return p.DefaultModels(), errors.New("synthetic probe failure")
	}
	id := "global"
	if dir != "" {
		id = filepath.Base(dir)
	}
	return []agent.ModelChoice{{Label: "Default (CLI)"}, {ID: id, Label: "Live " + id, DefaultEffort: "high", Efforts: []agent.EffortOption{{Level: "high", ModelID: id + "-high"}}}}, nil
}

func TestRemoteModelsUseHostWorkspace(t *testing.T) {
	for _, host := range []string{"desktop", "headless"} {
		t.Run(host, func(t *testing.T) {
			reg := agent.NewCoreRegistry()
			provider := &scopedModelProvider{isolatedTestProvider: &isolatedTestProvider{desc: agent.ProviderDescriptor{
				ID: agent.ProviderCodex, Binary: "codex", Name: "Codex", BuiltIn: true, DefaultModels: agent.DefaultModels(agent.ProviderCodex),
			}}}
			if err := reg.Register(provider); err != nil {
				t.Fatal(err)
			}
			root := t.TempDir()
			repo, worktree := filepath.Join(root, "project"), filepath.Join(root, "worktree")
			var backend core.Workspace
			var app *App
			if host == "desktop" {
				app = NewApp()
				app.DisableLiveTerminal()
				defer app.Close()
				app.SetRegistry(reg)
				app.Repos = []Repo{{ID: "r1", Path: repo}}
				app.Threads = []*Thread{{ID: "t1", RepoID: "r1", Provider: ProviderCodex, WorktreePath: worktree}}
				st, _ := provider.DetectCLI(t.Context(), nil)
				app.CLIStatus = map[agent.Provider]agent.CLIStatus{agent.ProviderCodex: st}
				backend = &desktopRemoteAdapter{app: app}
			} else {
				path := filepath.Join(root, "prefs.json")
				prefs := config.DefaultPreferences()
				prefs.Repos = []config.SavedRepo{{ID: "r1", Path: repo, Name: "project"}}
				prefs.Threads = []config.SavedThread{{ID: "t1", RepoID: "r1", Provider: "codex", WorktreePath: worktree, Workspace: "worktree"}}
				if err := storage.SaveSettings(path, prefs); err != nil {
					t.Fatal(err)
				}
				eng, err := core.NewEngine(core.Options{Registry: reg, PrefsPath: path, DisableHookServer: true, DisablePersist: true})
				if err != nil {
					t.Fatal(err)
				}
				defer eng.Close()
				backend = eng
			}
			auth, err := remote.NewAuthStore("")
			if err != nil {
				t.Fatal(err)
			}
			token := auth.MintEphemeralToken("fixture")
			server := remote.NewServer(backend, auth)
			get := func(query string, code int) []core.ModelOption {
				t.Helper()
				req := httptest.NewRequest(http.MethodGet, "/api/v1/models?"+query, nil)
				if code != 401 {
					req.Header.Set("Authorization", "Bearer "+token)
				}
				rec := httptest.NewRecorder()
				server.ServeHTTP(rec, req)
				if rec.Code != code {
					t.Fatalf("%s: expected %d got %d (%s)", query, code, rec.Code, rec.Body)
				}
				if code != 200 {
					return nil
				}
				var items []core.ModelOption
				if err := json.Unmarshal(rec.Body.Bytes(), &items); err != nil || len(items) != 2 {
					t.Fatalf("models %v (%v)", items, err)
				}
				return items
			}
			get("provider=codex", 401)
			get("thread_id=t1", 400)
			get("provider=codex&thread_id=t1&repo_id=r1", 400)
			get("provider=codex&repo_id=project", 404)
			get("provider=codex&thread_id=unknown", 404)
			get("provider=claude&thread_id=t1", 404)
			get("provider=missing", 503)
			const threadQuery = "provider=codex&thread_id=t1"
			models := get(threadQuery, 200)
			if models[1].ID != "worktree" || models[1].DefaultEffort != "high" || models[1].EffortModels["high"] != "worktree-high" {
				t.Fatalf("missing worktree models/efforts: %+v", models)
			}
			if get("provider=codex&repo_id=r1", 200)[1].ID != "project" || get("provider=codex", 200)[1].ID != "global" {
				t.Fatal("draft or quick chat used the wrong scope")
			}
			provider.fail = true
			if app == nil {
				get(threadQuery, 503)
				return
			}
			if !reflect.DeepEqual(models, core.ConvertAgentModels(app.modelsForWorkspace(ProviderCodex, worktree))) ||
				!reflect.DeepEqual(models, get(threadQuery, 200)) {
				t.Fatal("mobile and desktop must retain the same last successful workspace result")
			}
			if app.modelsForProvider(ProviderCodex)[1].ID != "global" {
				t.Fatal("worktree polluted global snapshot")
			}
		})
	}
}

func TestDesktopModelsPublishChangesOnlyOnce(t *testing.T) {
	app := NewApp()
	app.DisableLiveTerminal()
	defer app.Close()
	reg := agent.NewCoreRegistry()
	p := &scopedModelProvider{isolatedTestProvider: &isolatedTestProvider{desc: agent.ProviderDescriptor{ID: agent.ProviderCodex, Binary: "codex"}}}
	if err := reg.Register(p); err != nil {
		t.Fatal(err)
	}
	app.SetRegistry(reg)
	st, _ := p.DetectCLI(t.Context(), nil)
	app.CLIStatus = map[agent.Provider]agent.CLIStatus{agent.ProviderCodex: st}
	bus := app.ensureRemoteBus()
	_, _, events, unsubscribe := bus.Subscribe(bus.Seq())
	defer unsubscribe()
	for range 2 {
		var probe *modelProbe
		if err := app.runOnUISync(t.Context(), false, func() {
			probe = app.startModelProbe(ProviderCodex, "", true)
			if app.startModelProbe(ProviderCodex, "", false) != probe {
				t.Error("duplicate probe")
			}
		}); err != nil {
			t.Fatal(err)
		}
		<-probe.done
	}
	select {
	case ev := <-events:
		if ev.Kind != "models.changed" {
			t.Fatalf("unexpected event: %v", ev)
		}
	default:
		t.Fatal("missing catalog refresh hint")
	}
	select {
	case ev := <-events:
		t.Fatalf("unchanged models sent a second event: %v", ev)
	default:
	}
}
