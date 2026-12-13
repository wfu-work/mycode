package core

import (
	"context"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"mycode/internal/agent"
	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
)

type syntheticThirdPartyProvider struct {
	desc agent.ProviderDescriptor
}

func (p *syntheticThirdPartyProvider) Descriptor() agent.ProviderDescriptor { return p.desc }
func (p *syntheticThirdPartyProvider) DetectCLI(_ context.Context, _ func(string) (string, error)) (agent.CLIStatus, error) {
	return agent.CLIStatus{Provider: p.desc.ID, Binary: p.desc.Binary, Path: "/usr/local/bin/" + p.desc.Binary, Installed: true}, nil
}
func (p *syntheticThirdPartyProvider) ProbeAuth(context.Context) (agent.AuthStatus, error) {
	return agent.AuthStatus{Provider: p.desc.ID, State: agent.AuthStateAuthenticated, Source: "acme-vault"}, nil
}
func (p *syntheticThirdPartyProvider) DefaultModels() []agent.ModelChoice {
	return p.desc.DefaultModels
}
func (p *syntheticThirdPartyProvider) UsesWorkspaceModels() bool { return false }
func (p *syntheticThirdPartyProvider) FetchModels(context.Context, agent.CLIStatus, string) ([]agent.ModelChoice, error) {
	return p.desc.DefaultModels, nil
}
func (p *syntheticThirdPartyProvider) ListSlashCommands(context.Context, agent.CLIStatus, string, string) ([]agent.SlashCommand, error) {
	return nil, nil
}
func (p *syntheticThirdPartyProvider) PermissionChoices() []agent.PermissionOption {
	return p.desc.Permissions
}
func (p *syntheticThirdPartyProvider) NormalizePermissionMode(mode agent.PermissionMode) agent.PermissionMode {
	for _, opt := range p.desc.Permissions {
		if opt.ID == mode {
			return opt.ID
		}
	}
	return p.desc.Permissions[0].ID
}
func (p *syntheticThirdPartyProvider) BuildInteractiveCommand(req agent.RunRequest, _ agent.CLIStatus, _ bool) (agent.InteractiveSpec, error) {
	return agent.InteractiveSpec{
		Command: []string{p.desc.Binary, "--mode", string(p.NormalizePermissionMode(req.Mode))},
		Display: p.desc.Binary + " --mode " + string(p.NormalizePermissionMode(req.Mode)),
	}, nil
}
func (p *syntheticThirdPartyProvider) Start(context.Context, agent.CLIStatus, agent.RunRequest, func(agent.Event)) (*agent.RunHandle, error) {
	return nil, nil
}
func (p *syntheticThirdPartyProvider) ProbeQuota(context.Context, agent.CLIStatus) (agent.Quota, error) {
	return agent.Quota{}, agent.ErrQuotaUnavailable
}

type capturingRunner struct {
	mu   sync.Mutex
	reqs []agent.RunRequest
}

func (r *capturingRunner) Start(_ context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	r.mu.Lock()
	r.reqs = append(r.reqs, req)
	r.mu.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		if onEvent != nil {
			onEvent(agent.Event{Kind: agent.EventText, Text: "ok"})
			onEvent(agent.Event{Kind: agent.EventDone})
		}
	}()
	return agent.NewRunHandle(func() {}, done), nil
}

func (r *capturingRunner) CloseThread(string) {}
func (r *capturingRunner) Close()             {}

func TestEngineIsolatedRegistryThirdPartyProviderNoSplitBrain(t *testing.T) {
	const customID = agent.Provider("acme-coder")
	if _, exists := agent.DefaultRegistry().Get(customID); exists {
		t.Fatalf("precondition failed: %q must not exist in DefaultRegistry", customID)
	}

	reg := agent.NewCoreRegistry()
	prov := &syntheticThirdPartyProvider{
		desc: agent.ProviderDescriptor{
			ID:       customID,
			PluginID: "thirdparty-acme-coder",
			Name:     "Acme",
			Label:    "Acme Coder CLI",
			Binary:   "acme-coder",
			DefaultModels: []agent.ModelChoice{
				{ID: "acme-v1", Label: "Acme v1", IconKind: string(customID)},
			},
			Permissions: []agent.PermissionOption{
				{ID: "acme_safe", LabelText: map[string]string{"en": "Acme Safe"}},
				{ID: "acme_auto", LabelText: map[string]string{"en": "Acme Auto"}},
			},
			Capabilities: plugin.AgentCapabilities{SupportsInteractive: true},
			Description:  sdui.LocalizedText{"en": "Third-party Acme agent"},
		},
	}
	if err := reg.Register(prov); err != nil {
		t.Fatalf("register custom provider: %v", err)
	}

	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	runner := &capturingRunner{}
	eng, err := NewEngine(Options{
		PrefsPath:         prefsPath,
		Registry:          reg,
		Runner:            runner,
		DisableHookServer: true,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	snap := eng.Snapshot()
	idx := slices.IndexFunc(snap.Agents, func(a AgentInfo) bool { return a.ID == string(customID) })
	if idx < 0 {
		t.Fatalf("expected %q in Engine.Snapshot().Agents", customID)
	}
	if len(snap.Agents[idx].Permissions) != 2 || snap.Agents[idx].Permissions[0].ID != "acme_safe" {
		t.Fatalf("unexpected custom permissions in snapshot: %+v", snap.Agents[idx].Permissions)
	}

	th, err := eng.CreateThread(context.Background(), CreateThreadInput{
		WorkspaceMode: "quick",
		Provider:      string(customID),
	})
	if err != nil {
		t.Fatalf("CreateThread: %v", err)
	}
	if th.PermissionMode != "acme_safe" {
		t.Fatalf("expected default custom mode acme_safe from isolated registry, got %q", th.PermissionMode)
	}

	if _, err := eng.SendMessage(context.Background(), th.ID, SendMessageInput{
		Text:           "hello acme",
		PermissionMode: "acme_auto",
	}); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	runner.mu.Lock()
	defer runner.mu.Unlock()
	if len(runner.reqs) != 1 || runner.reqs[0].Mode != "acme_auto" {
		t.Fatalf("expected dispatched RunRequest.Mode=acme_auto, got %+v", runner.reqs)
	}

	// Reload persisted preferences into a fresh Engine sharing the same isolated registry.
	eng2, err := NewEngine(Options{
		PrefsPath:         prefsPath,
		Registry:          reg,
		Runner:            &capturingRunner{},
		DisableHookServer: true,
	})
	if err != nil {
		t.Fatalf("NewEngine reload: %v", err)
	}
	defer eng2.Close()

	reloaded, err := eng2.ThreadByID(th.ID)
	if err != nil {
		t.Fatalf("ThreadByID after reload: %v", err)
	}
	if reloaded.PermissionMode != "acme_auto" {
		t.Fatalf("expected hydrated custom mode acme_auto, got %q", reloaded.PermissionMode)
	}
}
