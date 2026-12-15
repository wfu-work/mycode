package mycodeui

import (
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/core"
)

// Exercise the production desktop adapter and headless dispatch with a private
// provider that cannot be resolved through the process-wide registry.
func TestAgentServiceBothHosts(t *testing.T) {
	const provider = "agent-service-test"
	for _, host := range []string{"desktop", "headless"} {
		t.Run(host, func(t *testing.T) {
			t.Setenv("MYCODE_HOME", t.TempDir())
			reg := agent.NewProviderRegistry()
			if err := reg.Register(&isolatedTestProvider{desc: agent.ProviderDescriptor{
				ID: provider, PluginID: "test-plugin", Name: "Synthetic", Label: "Synthetic CLI", Binary: "synthetic",
				Permissions:   []agent.PermissionOption{{ID: "custom-default"}, {ID: "auto_edit"}},
				DefaultModels: []agent.ModelChoice{{ID: "private-model", Label: "Model"}},
			}}); err != nil {
				t.Fatal(err)
			}
			finished := make(chan struct{}, 1)
			runner := &captureRunner{finished: finished}
			var backend core.Workspace
			if host == "desktop" {
				a := NewApp()
				a.DisableLiveTerminal()
				defer a.Close()
				a.SetRegistry(reg)
				a.SetRunner(runner)
				a.DefaultModels[provider] = "private-model"
				a.CLIStatus = map[agent.Provider]agent.CLIStatus{provider: {Provider: provider, Installed: true}}
				backend = &desktopRemoteAdapter{app: a}
			} else {
				e, err := core.NewEngine(core.Options{Registry: reg, Runner: runner, DisableHookServer: true, DisableAutoLoad: true, DisablePersist: true})
				if err != nil {
					t.Fatal(err)
				}
				defer e.Close()
				backend = e
			}
			catalog := backend.Snapshot().Agents
			if len(catalog) != 1 || catalog[0].ID != provider || len(catalog[0].Permissions) != 2 || !catalog[0].Installed || len(catalog[0].Models) != 1 || catalog[0].Models[0].ID != "private-model" {
				t.Fatalf("incorrect catalog: %+v", catalog)
			}
			if host == "desktop" && catalog[0].DefaultModel != "private-model" {
				t.Fatalf("default model %q", catalog[0].DefaultModel)
			}
			modelID := " private-model "
			th, err := backend.CreateThread(t.Context(), core.CreateThreadInput{Provider: provider, WorkspaceMode: "quick", Model: "old", ModelID: &modelID, Effort: " high "})
			if err != nil {
				t.Fatal(err)
			}
			if th.PermissionMode != "custom-default" || th.ModelID != "private-model" || th.Effort != "high" {
				t.Fatalf("settings: %+v", th)
			}
			if _, err := backend.SendMessage(t.Context(), th.ID, core.SendMessageInput{Text: "synthetic request", PermissionMode: " auto_edit "}); err != nil {
				t.Fatal(err)
			}
			select {
			case <-finished:
			case <-time.After(5 * time.Second):
				t.Fatal("runner not invoked")
			}
			req, ok := runner.lastRequest()
			if !ok || req.ThreadID != th.ID || req.Provider != provider || req.Model != "private-model" || req.Effort != "high" || req.Mode != "auto_edit" || req.Prompt != "synthetic request" || req.MonitorTasks != (host == "desktop") {
				t.Fatalf("wrong dispatch settings: %+v", req)
			}
		})
	}
}

func TestAgentServiceRegistrySwapKeepsExistingLaunch(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	oldReg, newReg := agent.NewProviderRegistry(), agent.NewProviderRegistry()
	a.SetRegistry(oldReg)
	a.SetRunner(agent.NewExecRunnerWithRegistry(oldReg))
	launch := a.agentService()
	a.SetRegistry(newReg)
	for _, s := range []core.AgentService{a.agentService(), a.ensureEngine().Agents()} {
		if s.Registry != newReg || s.Runner.(*agent.ExecRunner).Registry() != newReg || s.Runner != a.Runner {
			t.Fatal("registry swap left the runner bound to a different provider catalog")
		}
	}
	if launch.Registry != oldReg || launch.Runner.(*agent.ExecRunner).Registry() != oldReg {
		t.Fatal("new registry changed a captured launch")
	}
}
