package mycodeui

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mycode/internal/agent"
	"mycode/internal/contract/plugin"
)

// testManifestSidecarProvider is a lightweight in-memory AgentProvider backed by
// an official sidecar plugin's real manifest.json (zcode, pi) for headless UI tests.
type testManifestSidecarProvider struct {
	desc        agent.ProviderDescriptor
	spec        plugin.AgentManifestSpec
	models      []agent.ModelChoice
	permissions []agent.PermissionOption
}

func (p *testManifestSidecarProvider) Descriptor() agent.ProviderDescriptor { return p.desc }
func (p *testManifestSidecarProvider) DefaultModels() []agent.ModelChoice {
	return append([]agent.ModelChoice(nil), p.models...)
}
func (p *testManifestSidecarProvider) UsesWorkspaceModels() bool { return false }
func (p *testManifestSidecarProvider) FetchModels(_ context.Context, _ agent.CLIStatus, _ string) ([]agent.ModelChoice, error) {
	return p.DefaultModels(), nil
}
func (p *testManifestSidecarProvider) ListSlashCommands(_ context.Context, _ agent.CLIStatus, _, _ string) ([]agent.SlashCommand, error) {
	return nil, nil
}
func (p *testManifestSidecarProvider) PermissionChoices() []agent.PermissionOption {
	return append([]agent.PermissionOption(nil), p.permissions...)
}
func (p *testManifestSidecarProvider) NormalizePermissionMode(mode agent.PermissionMode) agent.PermissionMode {
	raw := strings.TrimSpace(string(mode))
	for _, opt := range p.permissions {
		if strings.EqualFold(raw, string(opt.ID)) {
			return opt.ID
		}
	}
	low := strings.ToLower(raw)
	if p.desc.ID == agent.ProviderZCode {
		switch low {
		case "plan", "read-only", "readonly":
			return agent.ModeZCodePlan
		case "edit", "accept-edits", "acceptedits", "accept_edits", "workspace-write":
			return agent.ModeZCodeEdit
		case "ask", "manual", "default", "guarded":
			return agent.ModeZCodeGuarded
		case "bypass", "bypasspermissions", "yolo", "allow-all", "allowall":
			return agent.ModeZCodeYolo
		}
	}
	if len(p.permissions) > 0 {
		return p.permissions[0].ID
	}
	return agent.ModeAsk
}
func (p *testManifestSidecarProvider) DetectCLI(_ context.Context, resolve func(string) (string, error)) (agent.CLIStatus, error) {
	if resolve == nil {
		resolve = agent.ResolveCLI
	}
	path, err := resolve(p.desc.Binary)
	return agent.CLIStatus{Provider: p.desc.ID, Binary: p.desc.Binary, Installed: err == nil && path != "", Path: path}, nil
}
func (p *testManifestSidecarProvider) ProbeAuth(_ context.Context) (agent.AuthStatus, error) {
	home, _ := os.UserHomeDir()
	return agent.ProbeAuthFromSpec(p.desc.ID, p.spec.AuthProbe, home, os.Getenv), nil
}
func (p *testManifestSidecarProvider) BuildInteractiveCommand(req agent.RunRequest, cli agent.CLIStatus, resolvePath bool) (agent.InteractiveSpec, error) {
	return agent.BuildInteractiveFromSpec(p.spec.Interactive, p.desc.Binary, req, cli, resolvePath, p.NormalizePermissionMode)
}
func (p *testManifestSidecarProvider) Start(_ context.Context, _ agent.CLIStatus, _ agent.RunRequest, _ func(agent.Event)) (*agent.RunHandle, error) {
	return nil, agent.ErrProviderNotInstalled
}
func (p *testManifestSidecarProvider) ProbeQuota(_ context.Context, _ agent.CLIStatus) (agent.Quota, error) {
	return agent.Quota{}, agent.ErrQuotaUnavailable
}

// registerOfficialTestAgentPlugins loads real official plugin manifests from
// ../../plugins/agent-<provider>/manifest.json into app.Registry (isolated per test)
// and marks them enabled in app.EnabledAgents.
func registerOfficialTestAgentPlugins(t *testing.T, app *App, providers ...Provider) {
	t.Helper()
	if app.Registry == nil {
		app.Registry = agent.NewCoreRegistry()
	}
	if app.EnabledAgents == nil {
		app.EnabledAgents = map[Provider]bool{}
	}
	for _, p := range providers {
		dir := filepath.Join("..", "..", "plugins", "agent-"+string(p))
		raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
		if err != nil {
			t.Fatalf("read official plugin manifest for %s: %v", p, err)
		}
		var mf plugin.Manifest
		if err := json.Unmarshal(raw, &mf); err != nil {
			t.Fatalf("parse official plugin manifest for %s: %v", p, err)
		}
		if mf.Agent == nil {
			t.Fatalf("official plugin %s missing agent spec", p)
		}
		var prov agent.AgentProvider
		if mf.Runtime == plugin.RuntimeACPSpec {
			prov, err = agent.NewACPSpecProvider(mf.ID, *mf.Agent, "")
			if err != nil {
				t.Fatalf("NewACPSpecProvider(%s): %v", p, err)
			}
		} else {
			if f := mf.Agent.BrandSVGFile; f != "" && p == "universal" {
				svg, err := os.ReadFile(filepath.Join(dir, f))
				if err != nil {
					t.Fatal(err)
				}
				mf.Agent.BrandSVG = string(svg)
			}
			models := agent.ConvertModelSpecs(mf.Agent.DefaultModels, mf.Agent.ProviderID)
			perms := agent.ConvertPermissionSpecs(mf.Agent.Permissions)
			desc := agent.ProviderDescriptor{
				ID:              agent.Provider(mf.Agent.ProviderID),
				BrandSVG:        mf.Agent.BrandSVG,
				PluginID:        mf.ID,
				Name:            mf.Agent.DisplayName,
				Label:           mf.Agent.Label,
				Description:     mf.Agent.Description,
				Binary:          mf.Agent.Binary,
				SortOrder:       mf.Agent.SortOrder,
				BrandMonochrome: mf.Agent.BrandMonochrome,
				Capabilities:    mf.Agent.Capabilities,
				DefaultModels:   models,
				Permissions:     perms,
				InstallSpec:     mf.Agent.Install,
				UpdateSpec:      mf.Agent.Update,
				AuthProbe:       mf.Agent.AuthProbe,
			}
			prov = &testManifestSidecarProvider{desc: desc, spec: *mf.Agent, models: models, permissions: perms}
		}
		if err := app.Registry.Register(prov); err != nil {
			t.Fatalf("register official plugin %s: %v", p, err)
		}
		app.EnabledAgents[p] = true
		if app.ProviderModels != nil {
			app.ProviderModels[p] = prov.DefaultModels()
		}
	}
}
