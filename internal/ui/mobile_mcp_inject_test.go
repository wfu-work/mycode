package mycodeui

import (
	"context"
	"testing"

	"mycode/internal/agent"
	"mycode/internal/contract/plugin"
	"mycode/internal/pluginhost"
)

func TestDesktopSessionMCPInjectionForMobileUsePlugin(t *testing.T) {
	ctx := context.Background()
	app, _ := newHeadlessApp(false, "zh-Hans")

	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: t.TempDir(),
		Role:    plugin.RoleDesktop,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()

	if err := mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:                 deviceMirrorPluginID,
		Enabled:            true,
		GrantedPermissions: []plugin.Permission{plugin.PermUISlot, plugin.PermDeviceBridge},
		Manifest: plugin.Manifest{
			ID:          deviceMirrorPluginID,
			Version:     "2.0.0",
			Runtime:     plugin.RuntimeInProcess,
			Permissions: []plugin.Permission{plugin.PermUISlot, plugin.PermDeviceBridge},
		},
	}, &pluginhost.InProcessHandler{}); err != nil {
		t.Fatalf("RegisterInProcessPlugin: %v", err)
	}

	app.AttachPluginManager(mgr)

	// Without a started local bridge in headless test mode, returns nil (no stray sockets).
	if cfg := app.buildSessionMCPConfig(ctx, false, "th-1", agent.ProviderClaude, agent.ModeClaudeAuto); cfg != nil {
		t.Fatalf("expected nil SessionMCP before local bridge starts in headless mode, got %+v", cfg)
	}

	// Once local core bridge is active, SessionMCP auto-injects WithMobile=true.
	ep, err := app.EnsureLocalCoreBridge(ctx)
	if err != nil {
		t.Fatalf("EnsureLocalCoreBridge: %v", err)
	}
	defer app.StopLocalCoreBridge()

	cfg := app.buildSessionMCPConfig(ctx, false, "th-1", agent.ProviderCodex, agent.ModeCodexWorkspaceWrite)
	if cfg == nil || !cfg.Enabled || !cfg.WithMobile || cfg.ServerURL != ep.BaseURL || cfg.Token != ep.Token {
		t.Fatalf("unexpected desktop SessionMCP config: %+v", cfg)
	}

	if err := mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID: "mycode-browser-use", Enabled: true,
		Manifest: plugin.Manifest{ID: "mycode-browser-use", Version: "1.0.0", Runtime: plugin.RuntimeInProcess},
	}, &pluginhost.InProcessHandler{}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MYCODE_WITH_BROWSER", "0")
	if cfg := app.buildSessionMCPConfig(ctx, false, "th-1", agent.ProviderCodex, agent.ModeCodexWorkspaceWrite); cfg == nil || cfg.WithBrowser {
		t.Fatal("browser controls should be opt-in")
	}
	t.Setenv("MYCODE_WITH_BROWSER", "1")
	if cfg := app.buildSessionMCPConfig(ctx, false, "th-1", agent.ProviderCodex, agent.ModeCodexWorkspaceWrite); cfg == nil || !cfg.WithBrowser || !cfg.WithMobile {
		t.Fatal("missing scoped browser tools")
	}

	if cfg := app.buildSessionMCPConfig(ctx, false, "th-1", agent.ProviderCodex, agent.ModeCodexReadOnly); cfg == nil || cfg.WithBrowser {
		t.Fatal("browser controls exposed in read-only mode")
	}

	// Demo threads and SafeMode never receive SessionMCP injection.
	if cfg := app.buildSessionMCPConfig(ctx, true, "th-demo", agent.ProviderClaude, agent.ModeClaudeAuto); cfg != nil {
		t.Fatalf("expected nil SessionMCP for demo thread, got %+v", cfg)
	}
	if err := mgr.SetSafeMode(ctx, true); err != nil {
		t.Fatalf("SetSafeMode: %v", err)
	}
	if cfg := app.buildSessionMCPConfig(ctx, false, "th-1", agent.ProviderClaude, agent.ModeClaudeAuto); cfg != nil {
		t.Fatalf("expected nil SessionMCP under SafeMode, got %+v", cfg)
	}
}
