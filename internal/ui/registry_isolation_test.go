package mycodeui

import (
	"context"
	"os"
	"testing"

	"mycode/internal/agent"
	"mycode/internal/components"
	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
)

type isolatedTestProvider struct {
	desc agent.ProviderDescriptor
}

func (p *isolatedTestProvider) Descriptor() agent.ProviderDescriptor { return p.desc }
func (p *isolatedTestProvider) DetectCLI(_ context.Context, _ func(string) (string, error)) (agent.CLIStatus, error) {
	return agent.CLIStatus{Provider: p.desc.ID, Binary: p.desc.Binary, Path: "/usr/local/bin/" + p.desc.Binary, Installed: true}, nil
}
func (p *isolatedTestProvider) ProbeAuth(context.Context) (agent.AuthStatus, error) {
	return agent.AuthStatus{Provider: p.desc.ID, State: agent.AuthStateAuthenticated, Source: "acme-keychain"}, nil
}
func (p *isolatedTestProvider) DefaultModels() []agent.ModelChoice { return p.desc.DefaultModels }
func (p *isolatedTestProvider) UsesWorkspaceModels() bool          { return false }
func (p *isolatedTestProvider) FetchModels(context.Context, agent.CLIStatus, string) ([]agent.ModelChoice, error) {
	return p.desc.DefaultModels, nil
}
func (p *isolatedTestProvider) ListSlashCommands(context.Context, agent.CLIStatus, string, string) ([]agent.SlashCommand, error) {
	return nil, nil
}
func (p *isolatedTestProvider) PermissionChoices() []agent.PermissionOption {
	return p.desc.Permissions
}
func (p *isolatedTestProvider) NormalizePermissionMode(mode agent.PermissionMode) agent.PermissionMode {
	for _, opt := range p.desc.Permissions {
		if opt.ID == mode {
			return opt.ID
		}
	}
	return p.desc.Permissions[0].ID
}
func (p *isolatedTestProvider) BuildInteractiveCommand(req agent.RunRequest, _ agent.CLIStatus, _ bool) (agent.InteractiveSpec, error) {
	return agent.InteractiveSpec{
		Command: []string{p.desc.Binary, "--mode", string(p.NormalizePermissionMode(req.Mode))},
		Display: p.desc.Binary + " --mode " + string(p.NormalizePermissionMode(req.Mode)),
	}, nil
}
func (p *isolatedTestProvider) Start(context.Context, agent.CLIStatus, agent.RunRequest, func(agent.Event)) (*agent.RunHandle, error) {
	return nil, nil
}
func (p *isolatedTestProvider) ProbeQuota(context.Context, agent.CLIStatus) (agent.Quota, error) {
	return agent.Quota{Plan: "Acme Pro"}, nil
}

func TestAppIsolatedRegistryThirdPartyProviderNoSplitBrain(t *testing.T) {
	const customProv = Provider("acme-coder")
	const customAgentProv = agent.Provider("acme-coder")
	if _, exists := agent.DefaultRegistry().Get(customAgentProv); exists {
		t.Fatalf("precondition failed: %q must not exist in DefaultRegistry", customAgentProv)
	}

	const customSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><circle cx="8" cy="8" r="6" fill="#4f46e5"/></svg>`
	reg := agent.NewCoreRegistry()
	if err := reg.Register(&isolatedTestProvider{
		desc: agent.ProviderDescriptor{
			ID:       customAgentProv,
			PluginID: "thirdparty-acme-coder",
			Name:     "Acme",
			Label:    "Acme Coder CLI",
			Binary:   "acme-coder",
			BrandSVG: customSVG,
			DefaultModels: []agent.ModelChoice{
				{ID: "acme-v1", Label: "Acme v1", IconKind: string(customProv)},
			},
			Permissions: []agent.PermissionOption{
				{ID: "acme_safe", LabelText: map[string]string{"en": "Acme Safe"}},
				{ID: "acme_auto", LabelText: map[string]string{"en": "Acme Auto"}},
			},
			Capabilities: plugin.AgentCapabilities{
				SupportsInteractive: true,
				SupportsQuota:       true,
			},
			InstallSpec: &plugin.InstallRecipe{NPMPkg: "@acme/coder-cli"},
			Description: sdui.LocalizedText{"en": "Third-party Acme agent"},
		},
	}); err != nil {
		t.Fatalf("register custom provider: %v", err)
	}

	app := NewApp()
	app.DisableLiveTerminal()
	defer app.Close()
	app.Registry = reg
	app.syncCatalogFromRegistry()

	if got := app.providerDisplayName(customProv); got != "Acme" {
		t.Fatalf("providerDisplayName = %q, want Acme", got)
	}
	if got := app.modelLabelFor(customProv); got != "Acme Coder CLI" {
		t.Fatalf("modelLabelFor = %q, want Acme Coder CLI", got)
	}
	if got := app.defaultModeFor(customProv); got != "acme_safe" {
		t.Fatalf("defaultModeFor = %q, want acme_safe", got)
	}
	if opt := app.permissionModeOption(customProv, "acme_auto"); opt.ID != "acme_auto" {
		t.Fatalf("permissionModeOption = %+v, want acme_auto", opt)
	}
	if models := app.modelsForProvider(customProv); len(models) != 1 || models[0].ID != "acme-v1" {
		t.Fatalf("modelsForProvider = %+v, want acme-v1", models)
	}
	if title, _ := app.sessionDisplayLabel(&Thread{Provider: customProv}, ""); title != "Acme" {
		t.Fatalf("sessionDisplayLabel = %q, want Acme", title)
	}

	pal := components.Palette{}
	ic, _ := app.modelIconAndColor(string(customProv), pal)
	if ic == nil || ic == icons.antigravity || ic == icons.terminal {
		t.Fatalf("expected custom plugin brand SVG resolved from app.Registry, got fallback icon")
	}

	updater := app.agentUpdater()
	if updater.Registry != reg {
		t.Fatalf("expected agentUpdater bound to isolated app.Registry")
	}
	plan, err := reg.ResolveInstallPlan(customAgentProv, func(bin string) (string, error) {
		if bin == "npm" {
			return "/usr/local/bin/npm", nil
		}
		return "", os.ErrNotExist
	})
	if err != nil || len(plan.Command) == 0 {
		t.Fatalf("ResolveInstallPlan for isolated provider failed: plan=%+v err=%v", plan, err)
	}
}
