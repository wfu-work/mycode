package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
)

type stubAgentProvider struct {
	desc        ProviderDescriptor
	closedIDs   []string
	lastReq     RunRequest
	emitEvents  []Event
	returnError error
}

func (s *stubAgentProvider) Descriptor() ProviderDescriptor { return s.desc }

func (s *stubAgentProvider) DetectCLI(_ context.Context, _ func(string) (string, error)) (CLIStatus, error) {
	return CLIStatus{Provider: s.desc.ID, Binary: s.desc.Binary, Installed: true, Path: "/usr/local/bin/" + s.desc.Binary}, nil
}

func (s *stubAgentProvider) ProbeAuth(_ context.Context) (AuthStatus, error) {
	return AuthStatus{Provider: s.desc.ID, State: AuthStateAuthenticated, Source: "stub"}, nil
}

func (s *stubAgentProvider) DefaultModels() []ModelChoice {
	return s.desc.DefaultModels
}

func (s *stubAgentProvider) UsesWorkspaceModels() bool { return false }

func (s *stubAgentProvider) FetchModels(_ context.Context, _ CLIStatus, _ string) ([]ModelChoice, error) {
	return s.desc.DefaultModels, nil
}

func (s *stubAgentProvider) ListSlashCommands(_ context.Context, _ CLIStatus, _, _ string) ([]SlashCommand, error) {
	return []SlashCommand{{Name: "review", Description: "Review changes"}}, nil
}

func (s *stubAgentProvider) PermissionChoices() []PermissionOption {
	return s.desc.Permissions
}

func (s *stubAgentProvider) NormalizePermissionMode(mode PermissionMode) PermissionMode {
	if mode == "" {
		return ModeAsk
	}
	return mode
}

func (s *stubAgentProvider) BuildInteractiveCommand(req RunRequest, _ CLIStatus, _ bool) (InteractiveSpec, error) {
	return InteractiveSpec{
		Command: []string{s.desc.Binary, "--session", req.SessionID},
		Display: s.desc.Binary + " --session " + req.SessionID,
	}, nil
}

func (s *stubAgentProvider) Start(_ context.Context, _ CLIStatus, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
	s.lastReq = req
	if s.returnError != nil {
		return nil, s.returnError
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, ev := range s.emitEvents {
			if onEvent != nil {
				onEvent(ev)
			}
		}
	}()
	return NewRunHandle(func() {}, done), nil
}

func (s *stubAgentProvider) ProbeQuota(_ context.Context, _ CLIStatus) (Quota, error) {
	return Quota{}, ErrQuotaUnavailable
}

func (s *stubAgentProvider) CloseThread(threadID string) {
	s.closedIDs = append(s.closedIDs, threadID)
}

func TestDefaultRegistryBuiltinsAndCoreMarkers(t *testing.T) {
	reg := NewDefaultRegistry()
	descs := reg.Descriptors()
	if len(descs) != len(builtinCatalogDefs) {
		t.Fatalf("expected %d builtin providers, got %d", len(builtinCatalogDefs), len(descs))
	}

	coreIDs := map[Provider]bool{}
	prevOrder := -1
	for _, d := range descs {
		if d.SortOrder < prevOrder {
			t.Errorf("descriptors not sorted by SortOrder: %s (%d) after %d", d.ID, d.SortOrder, prevOrder)
		}
		prevOrder = d.SortOrder
		if !d.BuiltIn {
			t.Errorf("builtin %s should have BuiltIn=true", d.ID)
		}
		if d.Core {
			coreIDs[d.ID] = true
		}
	}
	wantCore := []Provider{ProviderClaude, ProviderCodex, ProviderAntigravity}
	if len(coreIDs) != len(wantCore) {
		t.Fatalf("expected %d Core providers, got %v", len(wantCore), coreIDs)
	}
	for _, id := range wantCore {
		if !coreIDs[id] {
			t.Errorf("expected %s to be marked Core=true", id)
		}
	}
}

func TestProviderRegistryRegisterUnregisterAndSubscribe(t *testing.T) {
	reg := NewProviderRegistry()
	var calls atomic.Int32
	unsub := reg.Subscribe(func() {
		calls.Add(1)
	})

	stub := &stubAgentProvider{
		desc: ProviderDescriptor{
			ID:       Provider("acme-agent"),
			PluginID: "com.acme.agent",
			Name:     "Acme Agent",
			Label:    "Acme Agent",
			Binary:   "acme",
		},
	}
	if err := reg.Register(stub); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 1 subscriber notification after Register, got %d", calls.Load())
	}
	if got, ok := reg.Get("acme-agent"); !ok || got.Descriptor().PluginID != "com.acme.agent" {
		t.Fatalf("Get(acme-agent) = %v, %v", got, ok)
	}

	reg.UnregisterByPlugin("com.acme.agent")
	if calls.Load() != 2 {
		t.Fatalf("expected 2 subscriber notifications after UnregisterByPlugin, got %d", calls.Load())
	}
	if _, ok := reg.Get("acme-agent"); ok {
		t.Fatalf("expected acme-agent to be removed after UnregisterByPlugin")
	}

	unsub()
	if err := reg.Register(stub); err != nil {
		t.Fatalf("Register after unsub: %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected unsubscribed listener not to be invoked, got %d", calls.Load())
	}
}

func TestACPSpecProviderLifecycle(t *testing.T) {
	tmp := t.TempDir()
	authFile := filepath.Join(tmp, "token.json")
	if err := os.WriteFile(authFile, []byte(`{"token":"ok"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	spec := plugin.AgentManifestSpec{
		ProviderID:  "demo-acp",
		DisplayName: "Demo ACP",
		Description: sdui.LocalizedText{"en": "Demo ACP coding agent", "zh-Hans": "演示 ACP 编程助手"},
		Binary:      "demo-acp-cli",
		SortOrder:   300,
		Capabilities: plugin.AgentCapabilities{
			SupportsResume:      true,
			SupportsInteractive: true,
			SupportsSlashCmds:   true,
		},
		ACP: &plugin.ACPSpec{
			Args:       []string{"--acp"},
			Label:      "demo-acp --acp",
			AuthMethod: "auto",
		},
		DefaultModels: []plugin.ModelChoiceSpec{
			{ID: "", Label: "Default (CLI)", IconKind: "demo-acp"},
			{ID: "demo-pro", Label: "Demo Pro", DefaultEffort: "high", Efforts: []plugin.EffortOptionSpec{{Level: "high", Label: "High"}}},
		},
		Permissions: []plugin.PermissionChoiceSpec{
			{ID: "ask", Label: sdui.LocalizedText{"en": "Ask First", "zh-Hans": "先询问"}},
			{ID: "auto", Label: sdui.LocalizedText{"en": "Auto Approve"}},
		},
		AuthProbe: &plugin.AuthProbeSpec{
			EnvKeys: []string{"DEMO_ACP_TEST_KEY"},
			Files:   []string{authFile},
		},
		Interactive: &plugin.InteractiveFlagSpec{
			BaseArgs:       []string{"tui"},
			ResumeFlag:     "--resume",
			ModelFlag:      "--model",
			ModeFlag:       "--mode",
			SkipModeValues: []string{"ask"},
		},
		Install: &plugin.InstallRecipe{
			NPMPkg: "@acme/demo-acp",
		},
	}

	prov, err := NewACPSpecProvider("com.acme.demo-acp", spec, `<svg viewBox="0 0 24 24"></svg>`)
	if err != nil {
		t.Fatalf("NewACPSpecProvider: %v", err)
	}

	desc := prov.Descriptor()
	if desc.ID != "demo-acp" || desc.PluginID != "com.acme.demo-acp" || desc.BuiltIn || desc.Core {
		t.Fatalf("unexpected descriptor: %+v", desc)
	}
	if desc.BrandSVG == "" {
		t.Fatalf("expected BrandSVG to be populated")
	}
	if !prov.UsesWorkspaceModels() {
		t.Fatalf("expected ACP spec provider to use workspace models")
	}
	if got := prov.NormalizePermissionMode("invalid"); got != PermissionMode("ask") {
		t.Fatalf("NormalizePermissionMode(invalid) = %q, want ask", got)
	}
	if got := prov.NormalizePermissionMode("auto"); got != PermissionMode("auto") {
		t.Fatalf("NormalizePermissionMode(auto) = %q, want auto", got)
	}

	auth, err := prov.ProbeAuth(context.Background())
	if err != nil || auth.State != AuthStateAuthenticated {
		t.Fatalf("ProbeAuth = %+v, %v; want authenticated via file", auth, err)
	}

	cmdSpec, err := prov.BuildInteractiveCommand(RunRequest{
		Provider:  "demo-acp",
		SessionID: "sess-1",
		Model:     "demo-pro",
		Mode:      PermissionMode("auto"),
	}, CLIStatus{}, false)
	if err != nil {
		t.Fatalf("BuildInteractiveCommand: %v", err)
	}
	wantDisplay := "demo-acp-cli tui --resume sess-1 --model demo-pro --mode auto"
	if cmdSpec.Display != wantDisplay {
		t.Fatalf("interactive Display = %q, want %q", cmdSpec.Display, wantDisplay)
	}

	// Register into DefaultRegistry temporarily to verify global package helpers delegate cleanly.
	if err := DefaultRegistry().Register(prov); err != nil {
		t.Fatalf("DefaultRegistry().Register: %v", err)
	}
	t.Cleanup(func() { DefaultRegistry().Unregister("demo-acp") })

	if BinaryName("demo-acp") != "demo-acp-cli" {
		t.Fatalf("BinaryName(demo-acp) = %q", BinaryName("demo-acp"))
	}
	if !supportsACPCLISessions("demo-acp") {
		t.Fatalf("expected supportsACPCLISessions(demo-acp) to be true")
	}
	plan, err := ResolveInstallPlan("demo-acp", func(bin string) (string, error) {
		if bin == "npm" {
			return "/usr/local/bin/npm", nil
		}
		return "", errors.New("not found")
	})
	if err != nil || !strings.Contains(plan.DisplayCommand, "@acme/demo-acp") {
		t.Fatalf("ResolveInstallPlan(demo-acp) = %+v, %v", plan, err)
	}
}

func TestExecRunnerDispatchesCustomProviderAndMissingError(t *testing.T) {
	reg := NewProviderRegistry()
	stub := &stubAgentProvider{
		desc: ProviderDescriptor{
			ID:       Provider("sidecar-bot"),
			PluginID: "com.acme.sidecar-bot",
			Name:     "Sidecar Bot",
			Label:    "Sidecar Bot",
		},
		emitEvents: []Event{
			{Kind: EventCommands, Commands: []SlashCommand{{Name: "plan", Description: "Create plan"}}},
			{Kind: EventText, Text: "hello from plugin"},
			{Kind: EventDone},
		},
	}
	if err := reg.Register(stub); err != nil {
		t.Fatalf("Register: %v", err)
	}

	runner := NewExecRunnerWithRegistry(reg)
	defer runner.Close()

	// Unregistered provider must return ErrProviderNotInstalled.
	if _, err := runner.Start(context.Background(), RunRequest{Provider: "missing-agent"}, nil); !errors.Is(err, ErrProviderNotInstalled) {
		t.Fatalf("expected ErrProviderNotInstalled, got %v", err)
	}

	var received []Event
	handle, err := runner.Start(context.Background(), RunRequest{
		Provider: "sidecar-bot",
		Prompt:   "ping",
		ThreadID: "thr-1",
	}, func(ev Event) {
		received = append(received, ev)
	})
	if err != nil {
		t.Fatalf("Start(sidecar-bot): %v", err)
	}
	<-handle.Done()

	if len(received) != 3 || received[0].Kind != EventCommands || received[1].Text != "hello from plugin" || received[2].Kind != EventDone {
		t.Fatalf("unexpected streamed events: %+v", received)
	}

	runner.CloseThread("thr-1")
	if len(stub.closedIDs) != 1 || stub.closedIDs[0] != "thr-1" {
		t.Fatalf("expected CloseThread to propagate to plugin provider, got %v", stub.closedIDs)
	}
}

func TestProviderRegistrySyncPluginProvidersBatchesNotifications(t *testing.T) {
	reg := NewProviderRegistry()
	notifyCount := 0
	unsub := reg.Subscribe(func() { notifyCount++ })
	defer unsub()

	p1 := &stubAgentProvider{desc: ProviderDescriptor{ID: "p-one", PluginID: "plug-1", Name: "One"}}
	p2 := &stubAgentProvider{desc: ProviderDescriptor{ID: "p-two", PluginID: "plug-2", Name: "Two"}}
	p3 := &stubAgentProvider{desc: ProviderDescriptor{ID: "p-three", PluginID: "plug-3", Name: "Three"}}

	if errs := reg.SyncPluginProviders(nil, []AgentProvider{p1, p2, p3}); len(errs) != 0 {
		t.Fatalf("SyncPluginProviders errors: %v", errs)
	}
	if notifyCount != 1 {
		t.Fatalf("expected 1 batched notification for 3 providers, got %d", notifyCount)
	}
	if len(reg.List()) != 3 {
		t.Fatalf("expected 3 registered providers, got %d", len(reg.List()))
	}

	// No-op removal should not trigger a notification.
	if errs := reg.SyncPluginProviders([]string{"nonexistent"}, nil); len(errs) != 0 {
		t.Fatalf("unexpected errors on no-op sync: %v", errs)
	}
	if notifyCount != 1 {
		t.Fatalf("expected no notification on no-op sync, got %d", notifyCount)
	}

	// Removing 2 plugins and replacing 1 should fire exactly 1 notification.
	p4 := &stubAgentProvider{desc: ProviderDescriptor{ID: "p-four", PluginID: "plug-4", Name: "Four"}}
	if errs := reg.SyncPluginProviders([]string{"plug-1", "plug-2"}, []AgentProvider{p4}); len(errs) != 0 {
		t.Fatalf("SyncPluginProviders replace errors: %v", errs)
	}
	if notifyCount != 2 {
		t.Fatalf("expected 2 total notifications after batch replace, got %d", notifyCount)
	}
	if _, ok := reg.Get("p-one"); ok {
		t.Fatalf("expected p-one to be removed")
	}
	if _, ok := reg.Get("p-four"); !ok {
		t.Fatalf("expected p-four to be registered")
	}
}
