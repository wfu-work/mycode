package agent

import (
	"context"
	"errors"
	"os"

	"mycode/internal/contract/plugin"
)

// ErrProviderNotInstalled is returned when a RunRequest targets a provider
// that is not currently registered in ProviderRegistry (e.g. a migrated plugin
// that has not yet been installed or enabled).
var ErrProviderNotInstalled = errors.New("agent: provider is not installed")

// builtinProvider adapts an in-tree built-in Coding Agent to AgentProvider.
// Core Top-3 providers (claude, codex, antigravity) have Core=true; remaining
// legacy built-ins have Core=false and are scheduled to migrate to official
// .mcpkg plugins in Phase 4.
type builtinProvider struct {
	desc ProviderDescriptor
}

func (b *builtinProvider) Descriptor() ProviderDescriptor {
	d := b.desc
	d.DefaultModels = b.DefaultModels()
	d.Permissions = b.PermissionChoices()
	return d
}

func (b *builtinProvider) DetectCLI(_ context.Context, resolve func(string) (string, error)) (CLIStatus, error) {
	if resolve == nil {
		resolve = ResolveCLI
	}
	bin := b.desc.Binary
	p, err := resolve(bin)
	return CLIStatus{
		Provider:  b.desc.ID,
		Binary:    bin,
		Installed: err == nil && p != "",
		Path:      p,
	}, nil
}

func (b *builtinProvider) ProbeAuth(_ context.Context) (AuthStatus, error) {
	home, _ := os.UserHomeDir()
	return probeAuthStatusWithEnv(b.desc.ID, home, os.Getenv), nil
}

func (b *builtinProvider) DefaultModels() []ModelChoice {
	return builtinDefaultModels(b.desc.ID)
}

func (b *builtinProvider) UsesWorkspaceModels() bool {
	return builtinUsesWorkspaceModels(b.desc.ID)
}

func (b *builtinProvider) FetchModels(ctx context.Context, cli CLIStatus, workDir string) ([]ModelChoice, error) {
	return builtinFetchWorkspaceModels(ctx, b.desc.ID, cli.Path, workDir)
}

func (b *builtinProvider) ListSlashCommands(_ context.Context, _ CLIStatus, _, _ string) ([]SlashCommand, error) {
	return nil, nil
}

func (b *builtinProvider) PermissionChoices() []PermissionOption {
	return builtinPermissionChoices(b.desc.ID)
}

func (b *builtinProvider) NormalizePermissionMode(mode PermissionMode) PermissionMode {
	return builtinNormalizePermissionMode(b.desc.ID, mode)
}

func (b *builtinProvider) BuildInteractiveCommand(req RunRequest, cli CLIStatus, resolvePath bool) (InteractiveSpec, error) {
	return builtinBuildInteractiveCommand(req, cli, resolvePath)
}

func (b *builtinProvider) Start(ctx context.Context, cli CLIStatus, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
	return b.startWithPool(ctx, nil, cli, req, onEvent)
}

func (b *builtinProvider) startWithPool(ctx context.Context, pool *acpSessionPool, cli CLIStatus, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
	return builtinStartProvider(ctx, pool, cli, req, onEvent)
}

func (b *builtinProvider) ProbeQuota(ctx context.Context, cli CLIStatus) (Quota, error) {
	return builtinReadQuota(ctx, cli)
}

func isExternalProvider(p AgentProvider) bool {
	if p == nil {
		return false
	}
	_, isBuiltin := p.(*builtinProvider)
	return !isBuiltin
}

type builtinDef struct {
	id      Provider
	core    bool
	name    string
	label   string
	descKey string
	order   int
	caps    plugin.AgentCapabilities
}

var builtinCatalogDefs = []builtinDef{
	// Core Top 3 (permanently retained in Core as L0 built-ins)
	{
		id: ProviderClaude, core: true, name: "Claude", label: "Claude Code", descKey: "onboarding.agentClaudeDesc", order: 10,
		caps: plugin.AgentCapabilities{SupportsResume: true, SupportsFork: true, SupportsInteractive: true, SupportsGoals: true, SupportsTasks: true, SupportsQuota: true, SupportsSlashCmds: true, SupportsAddDirs: true},
	},
	{
		id: ProviderCodex, core: true, name: "Codex", label: "Codex CLI", descKey: "onboarding.agentCodexDesc", order: 20,
		caps: plugin.AgentCapabilities{SupportsResume: true, SupportsInteractive: true, SupportsQuota: true, SupportsSlashCmds: true, SupportsWebSearch: true, SupportsAddDirs: true},
	},
	{
		id: ProviderAntigravity, core: true, name: "Antigravity", label: "Antigravity", descKey: "onboarding.agentAntigravityDesc", order: 30,
		caps: plugin.AgentCapabilities{SupportsResume: true, SupportsFork: true, SupportsInteractive: true, SupportsGoals: true, SupportsQuota: true, SupportsSlashCmds: true, SupportsAddDirs: true},
	},
	// Legacy built-ins (slated for 3-wave migration to official .mcpkg plugins in Phase 4)
	{id: ProviderOpenCode, name: "OpenCode", label: "OpenCode", descKey: "onboarding.agentOpenCodeDesc", order: 40, caps: plugin.AgentCapabilities{SupportsResume: true, SupportsInteractive: true, SupportsQuota: true, SupportsSlashCmds: true}},
	{id: ProviderHermes, name: "Hermes", label: "Hermes", descKey: "onboarding.agentHermesDesc", order: 50, caps: plugin.AgentCapabilities{SupportsResume: true, SupportsInteractive: true, SupportsQuota: true, SupportsSlashCmds: true}},
	{id: ProviderZCode, name: "ZCode", label: "ZCode", descKey: "onboarding.agentZCodeDesc", order: 60, caps: plugin.AgentCapabilities{SupportsResume: true, SupportsSteer: true, SupportsInteractive: true, SupportsQuota: true, SupportsSlashCmds: true}},
	{id: ProviderPi, name: "Pi", label: "Pi", descKey: "onboarding.agentPiDesc", order: 70, caps: plugin.AgentCapabilities{SupportsResume: true, SupportsInteractive: true, SupportsQuota: true, SupportsSlashCmds: true}},
	{id: ProviderGrok, name: "Grok Build", label: "Grok Build", descKey: "onboarding.agentGrokDesc", order: 80, caps: plugin.AgentCapabilities{SupportsResume: true, SupportsInteractive: true, SupportsQuota: true, SupportsSlashCmds: true}},
	{id: ProviderMiMoCode, name: "MiMo Code", label: "MiMo Code", descKey: "onboarding.agentMiMoCodeDesc", order: 90, caps: plugin.AgentCapabilities{SupportsResume: true, SupportsInteractive: true, SupportsSlashCmds: true}},
	{id: ProviderKimi, name: "Kimi", label: "Kimi Code", descKey: "onboarding.agentKimiDesc", order: 100, caps: plugin.AgentCapabilities{SupportsResume: true, SupportsInteractive: true, SupportsQuota: true, SupportsSlashCmds: true}},
	{id: ProviderDSH, name: "DSH", label: "DeepSeek Harness", descKey: "onboarding.agentDSHDesc", order: 110, caps: plugin.AgentCapabilities{SupportsResume: true, SupportsInteractive: true, SupportsQuota: true, SupportsSlashCmds: true}},
	{id: ProviderDroid, name: "Droid", label: "Factory Droid", descKey: "onboarding.agentDroidDesc", order: 120, caps: plugin.AgentCapabilities{SupportsResume: true, SupportsInteractive: true, SupportsQuota: true, SupportsSlashCmds: true}},
	{id: ProviderOhMyPi, name: "Oh My Pi", label: "Oh My Pi", descKey: "onboarding.agentOhMyPiDesc", order: 130, caps: plugin.AgentCapabilities{SupportsResume: true, SupportsInteractive: true, SupportsSlashCmds: true}},
	{id: ProviderCodeBuddy, name: "CodeBuddy", label: "CodeBuddy", descKey: "onboarding.agentCodeBuddyDesc", order: 140, caps: plugin.AgentCapabilities{SupportsResume: true, SupportsInteractive: true, SupportsSlashCmds: true}},
	{id: ProviderCursor, name: "Cursor Agent", label: "Cursor Agent", descKey: "onboarding.agentCursorDesc", order: 150, caps: plugin.AgentCapabilities{SupportsResume: true, SupportsInteractive: true, SupportsSlashCmds: true}},
	{id: ProviderCopilot, name: "GitHub Copilot CLI", label: "GitHub Copilot CLI", descKey: "onboarding.agentCopilotDesc", order: 160, caps: plugin.AgentCapabilities{SupportsResume: true, SupportsInteractive: true, SupportsSlashCmds: true}},
	{id: ProviderQwen, name: "Qwen Code", label: "Qwen Code", descKey: "onboarding.agentQwenDesc", order: 170, caps: plugin.AgentCapabilities{SupportsResume: true, SupportsInteractive: true, SupportsSlashCmds: true}},
	{id: ProviderKiro, name: "Kiro", label: "Kiro", descKey: "onboarding.agentKiroDesc", order: 180, caps: plugin.AgentCapabilities{SupportsResume: true, SupportsInteractive: true, SupportsSlashCmds: true}},
	{id: ProviderCline, name: "Cline", label: "Cline", descKey: "onboarding.agentClineDesc", order: 190, caps: plugin.AgentCapabilities{SupportsResume: true, SupportsInteractive: true, SupportsSlashCmds: true}},
}

func registerBuiltinProviders(r *ProviderRegistry) {
	for _, def := range builtinCatalogDefs {
		registerBuiltinDef(r, def)
	}
}

func registerCoreBuiltinProviders(r *ProviderRegistry) {
	for _, def := range builtinCatalogDefs {
		if def.core {
			registerBuiltinDef(r, def)
		}
	}
}

func registerBuiltinDef(r *ProviderRegistry, def builtinDef) {
	_ = r.Register(&builtinProvider{
		desc: ProviderDescriptor{
			ID:           def.id,
			BuiltIn:      true,
			Core:         def.core,
			Name:         def.name,
			Label:        def.label,
			DescKey:      def.descKey,
			Binary:       builtinBinaryName(def.id),
			SortOrder:    def.order,
			Capabilities: def.caps,
		},
	})
}

// OfficialMigratedAgent describes one of the 16 long-tail coding agents
// migrated out of Core into official .mcpkg plugins (Waves A, B, and C).
// Lightweight metadata stays in Core solely for legacy upgrade detection and
// one-click plugin recovery when an existing workspace references the provider.
type OfficialMigratedAgent struct {
	Provider    Provider
	PluginID    string
	DisplayName string
	Binary      string
	Runtime     plugin.RuntimeKind
	Wave        string // "A" | "B" | "C"
}

var officialMigratedAgents = []OfficialMigratedAgent{
	// Wave A: 8 zero-binary declarative acp_spec plugins
	{Provider: ProviderCopilot, PluginID: "mycode-agent-copilot", DisplayName: "GitHub Copilot CLI", Binary: "copilot", Runtime: plugin.RuntimeACPSpec, Wave: "A"},
	{Provider: ProviderQwen, PluginID: "mycode-agent-qwen", DisplayName: "Qwen Code", Binary: "qwen", Runtime: plugin.RuntimeACPSpec, Wave: "A"},
	{Provider: ProviderKiro, PluginID: "mycode-agent-kiro", DisplayName: "Kiro", Binary: "kiro-cli", Runtime: plugin.RuntimeACPSpec, Wave: "A"},
	{Provider: ProviderCline, PluginID: "mycode-agent-cline", DisplayName: "Cline", Binary: "cline", Runtime: plugin.RuntimeACPSpec, Wave: "A"},
	{Provider: ProviderCursor, PluginID: "mycode-agent-cursor", DisplayName: "Cursor Agent", Binary: "cursor-agent", Runtime: plugin.RuntimeACPSpec, Wave: "A"},
	{Provider: ProviderOhMyPi, PluginID: "mycode-agent-ohmypi", DisplayName: "Oh My Pi", Binary: "omp", Runtime: plugin.RuntimeACPSpec, Wave: "A"},
	{Provider: ProviderCodeBuddy, PluginID: "mycode-agent-codebuddy", DisplayName: "CodeBuddy", Binary: "codebuddy", Runtime: plugin.RuntimeACPSpec, Wave: "A"},
	{Provider: ProviderMiMoCode, PluginID: "mycode-agent-mimocode", DisplayName: "MiMo Code", Binary: "mimo", Runtime: plugin.RuntimeACPSpec, Wave: "A"},
	// Wave B: 6 enhanced acp_spec plugins
	{Provider: ProviderOpenCode, PluginID: "mycode-agent-opencode", DisplayName: "OpenCode", Binary: "opencode", Runtime: plugin.RuntimeACPSpec, Wave: "B"},
	{Provider: ProviderHermes, PluginID: "mycode-agent-hermes", DisplayName: "Hermes", Binary: "hermes", Runtime: plugin.RuntimeACPSpec, Wave: "B"},
	{Provider: ProviderGrok, PluginID: "mycode-agent-grok", DisplayName: "Grok Build", Binary: "grok", Runtime: plugin.RuntimeACPSpec, Wave: "B"},
	{Provider: ProviderKimi, PluginID: "mycode-agent-kimi", DisplayName: "Kimi Code", Binary: "kimi", Runtime: plugin.RuntimeACPSpec, Wave: "B"},
	{Provider: ProviderDSH, PluginID: "mycode-agent-dsh", DisplayName: "DeepSeek Harness", Binary: "dsh", Runtime: plugin.RuntimeACPSpec, Wave: "B"},
	{Provider: ProviderDroid, PluginID: "mycode-agent-droid", DisplayName: "Factory Droid", Binary: "droid", Runtime: plugin.RuntimeACPSpec, Wave: "B"},
	// Wave C: 2 custom-protocol L2 Sidecar plugins
	{Provider: ProviderZCode, PluginID: "mycode-agent-zcode", DisplayName: "ZCode", Binary: "zcode", Runtime: plugin.RuntimeSidecar, Wave: "C"},
	{Provider: ProviderPi, PluginID: "mycode-agent-pi", DisplayName: "Pi", Binary: "pi", Runtime: plugin.RuntimeSidecar, Wave: "C"},
}

// OfficialMigratedAgents returns a copy of the 16 official migrated agent descriptors.
func OfficialMigratedAgents() []OfficialMigratedAgent {
	return append([]OfficialMigratedAgent(nil), officialMigratedAgents...)
}

// LookupOfficialMigratedAgent returns official plugin recovery metadata for p, if migrated.
func LookupOfficialMigratedAgent(p Provider) (OfficialMigratedAgent, bool) {
	for _, m := range officialMigratedAgents {
		if m.Provider == p {
			return m, true
		}
	}
	return OfficialMigratedAgent{}, false
}
