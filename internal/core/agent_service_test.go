package core

import (
	"testing"

	"mycode/internal/agent"
	"mycode/internal/config"
)

func TestAgentServicePermissionAndSessionDefaults(t *testing.T) {
	const id = agent.Provider("private-test")
	reg := agent.NewProviderRegistry()
	if err := reg.Register(&syntheticThirdPartyProvider{desc: agent.ProviderDescriptor{
		ID: id, Name: "Private test", Label: "Private Label",
		Permissions: []agent.PermissionOption{{ID: "private-safe"}, {ID: "auto_edit"}, {ID: agent.ModePlan}},
	}}); err != nil {
		t.Fatal(err)
	}
	agents := AgentService{Registry: reg}
	empty := " "
	th := &Thread{ID: "t", WorktreePath: "work", SessionID: "s", ServiceTier: "fast"}
	agents.ConfigureThread(th, CreateThreadInput{Provider: " PRIVATE-TEST ", ModelID: &empty, Model: "legacy", Effort: " high "}, "")
	if th.Provider != string(id) || th.ModelID != "" || th.Model != "" || th.Effort != "high" || th.PermissionMode != "private-safe" {
		t.Fatalf("configuration: %+v", th)
	}
	if label := agents.ModelLabel(id, th.ModelID, th.Model); label != "Private Label" {
		t.Fatalf("private label %q", label)
	}
	if label := agents.ModelLabel(id, " model ", " named "); label != "named" {
		t.Fatalf("explicit label %q", label)
	}
	// A declared plugin-native ID must take priority over a legacy alias.
	req := agents.RunRequest(th, "prompt", []string{"image"}, []string{"file"}, " auto_edit ")
	if req.Provider != id || req.Mode != "auto_edit" || req.ThreadID != "t" || req.WorktreePath != "work" || req.SessionID != "s" ||
		req.Model != "" || req.Effort != "high" || req.ServiceTier != "fast" || req.Prompt != "prompt" || len(req.Images) != 1 || req.Images[0] != "image" || len(req.Files) != 1 || req.Files[0] != "file" || req.HookURL != "" {
		t.Fatalf("run request: %+v", req)
	}
	if th.PermissionMode != "private-safe" {
		t.Fatal("building an override mutated session state")
	}
	if got := agents.Permission(id, "", "plan_only"); got != agent.ModePlan {
		t.Fatalf("legacy alias %q", got)
	}
	for _, item := range []struct {
		legacy   int
		key      string
		expected agent.PermissionMode
	}{
		{0, "", "private-safe"}, {2, "", agent.ModePlan}, {0, "auto_edit", "auto_edit"}, {0, "unknown", "private-safe"},
	} {
		got := HydrateSavedThread(config.SavedThread{ID: "saved", Workspace: "quick", Provider: string(id), Mode: item.legacy, ModeKey: item.key}, "", "", reg)
		if got.PermissionMode != item.expected {
			t.Fatalf("saved mode %+v became %q", item, got.PermissionMode)
		}
	}
}

func TestAgentServiceSnapshotsRunnerAndRegistry(t *testing.T) {
	first, second := &capturingRunner{}, &capturingRunner{}
	oldReg, newReg := agent.NewProviderRegistry(), agent.NewCoreRegistry()
	e, err := NewEngine(Options{Registry: oldReg, Runner: first, DisableHookServer: true, DisablePersist: true, DisableAutoLoad: true})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	previous := e.Agents()
	e.SetRegistry(newReg)
	e.SetRunner(second)
	current := e.Agents()
	if previous.Registry != oldReg || current.Registry != newReg || previous.Runner != first || current.Runner != second {
		t.Fatal("agent replacement changed a captured turn")
	}
	for _, service := range []AgentService{previous, current} {
		handle, err := service.Start(t.Context(), agent.RunRequest{ThreadID: "t"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		<-handle.Done()
	}
	if len(first.reqs) != 1 || len(second.reqs) != 1 {
		t.Fatal("wrong runner dispatch")
	}
	e.SetRunner(nil)
	if _, err := e.Agents().Start(t.Context(), agent.RunRequest{}, nil); err == nil {
		t.Fatal("unavailable runner accepted")
	}
}

type catalogProvider struct {
	*syntheticThirdPartyProvider
	check func()
}

func (p *catalogProvider) DefaultModels() []agent.ModelChoice {
	p.check()
	return []agent.ModelChoice{{ID: "dynamic", Label: "Dynamic"}}
}

func TestAgentCatalogRunsPluginCallbacksOutsideEngineLock(t *testing.T) {
	reg := agent.NewProviderRegistry()
	engine, err := NewEngine(Options{Registry: reg, DisableHookServer: true, DisableAutoLoad: true, DisablePersist: true})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	checked := false
	provider := &catalogProvider{
		syntheticThirdPartyProvider: &syntheticThirdPartyProvider{desc: agent.ProviderDescriptor{ID: "test-plugin", Name: "Plugin", Binary: "test-plugin"}},
		check: func() {
			if !engine.mu.TryLock() {
				t.Fatal("provider called with host lock held")
			}
			engine.mu.Unlock()
			checked = true
		},
	}
	if err := reg.Register(provider); err != nil {
		t.Fatal(err)
	}
	items := engine.agentCatalog(t.Context())
	if !checked || len(items) != 1 || len(items[0].Models) != 1 || items[0].Models[0].ID != "dynamic" || !items[0].Installed {
		t.Fatalf("provider catalog: %+v", items)
	}
}
