package core

import (
	"cmp"
	"context"
	"errors"
	"strings"

	"mycode/internal/agent"
	"mycode/internal/config"
)

// AgentService captures one host's provider registry and launch dependencies.
// Capture once during dispatch so a later runner or registry replacement cannot
// redirect a turn that has already been admitted. The host owns their lifetime.
type AgentService struct {
	Registry   *agent.ProviderRegistry
	Runner     agent.Runner
	HookServer *agent.HookServer
}

func (e *Engine) Agents() AgentService {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.agentsLocked()
}

func (e *Engine) agentsLocked() AgentService {
	agents := e.agents
	agents.Registry = e.registryLocked()
	return agents
}

// WithRegistry keeps the built-in runner and catalog on the same registry.
// Explicitly independent runners keep the dependencies supplied by their host.
func (s AgentService) WithRegistry(reg *agent.ProviderRegistry) AgentService {
	if reg == nil {
		reg = agent.DefaultRegistry()
	}
	if reg != s.Registry {
		if runner, ok := s.Runner.(*agent.ExecRunner); ok && runner.Registry() == s.Registry {
			s.Runner = runner.WithRegistry(reg)
		}
		s.Registry = reg
	}
	return s
}

// Permission resolves a wire override, a provider-specific saved preference
// or the provider's advertised default, in that order. Native plugin mode IDs
// are not aliases and must reach the provider unchanged.
func (s AgentService) Permission(provider agent.Provider, saved agent.PermissionMode, override string) agent.PermissionMode {
	if raw := strings.TrimSpace(override); raw != "" {
		saved = ParsePermissionMode(raw)
		if string(saved) != raw {
			for _, choice := range s.Registry.PermissionChoices(provider) {
				if string(choice.ID) == raw {
					saved = choice.ID
					break
				}
			}
		}
	}
	if saved == "" {
		return s.Registry.DefaultPermissionMode(provider)
	}
	return s.Registry.NormalizePermissionMode(provider, saved)
}

// ConfigureThread initializes the agent fields independently of how a host
// chooses its workspace, assigns identifiers or persists the thread.
func (s AgentService) ConfigureThread(th *Thread, in CreateThreadInput, fallback agent.PermissionMode) {
	provider := NormalizeProvider(in.Provider)
	modelID := in.Model
	if in.ModelID != nil {
		// An explicitly empty model_id selects the CLI default.
		modelID = *in.ModelID
	}
	th.Provider = string(provider)
	th.ModelID = strings.TrimSpace(modelID)
	th.Model = cmp.Or(strings.TrimSpace(in.ModelLabel), th.ModelID)
	th.Effort = strings.TrimSpace(in.Effort)
	th.PermissionMode = s.Permission(provider, fallback, in.PermissionMode)
}

// ModelLabel returns a display fallback without changing the actual model ID.
// Providers may be installed only in this host's registry.
func (s AgentService) ModelLabel(provider agent.Provider, modelID, explicitLabel string) string {
	if label := cmp.Or(strings.TrimSpace(explicitLabel), strings.TrimSpace(modelID)); label != "" {
		return label
	}
	if p, ok := s.Registry.Get(provider); ok {
		return strings.TrimSpace(p.Descriptor().Label)
	}
	return ""
}

// RunRequest builds the common runner request from a read-only session view.
// Hosts retain control of prompt decoration, background monitoring and MCP.
func (s AgentService) RunRequest(th *Thread, prompt string, images, files []string, permissionOverride string) agent.RunRequest {
	provider := NormalizeProvider(th.Provider)
	return agent.RunRequest{
		Provider:     provider,
		WorktreePath: th.WorktreePath,
		Prompt:       prompt,
		Images:       images,
		Files:        files,
		SessionID:    th.SessionID,
		Model:        th.ModelID,
		Effort:       th.Effort,
		ServiceTier:  th.ServiceTier,
		Mode:         s.Permission(provider, th.PermissionMode, permissionOverride),
		ThreadID:     th.ID,
		HookURL:      s.HookServer.ThreadURL(th.ID),
	}
}

// Start uses the runner selected for this turn. A detached embedded engine may
// have no runner, in which case the host can use its normal launch-error path.
func (s AgentService) Start(ctx context.Context, req agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
	if s.Runner == nil {
		return nil, errors.New("agent runner unavailable")
	}
	return s.Runner.Start(ctx, req, emit)
}

// SavedPermission also supports sessions written before permission mode IDs.
func (s AgentService) SavedPermission(th config.SavedThread) agent.PermissionMode {
	provider := NormalizeProvider(th.Provider)
	if th.ModeKey != "" {
		return s.Permission(provider, agent.PermissionMode(th.ModeKey), "")
	}
	return s.Registry.PermissionModeFromLegacyInt(provider, th.Mode)
}

func NormalizeProvider(raw string) agent.Provider {
	norm := strings.ToLower(strings.TrimSpace(raw))
	switch norm {
	case "", "claude":
		return agent.ProviderClaude
	case "codex":
		return agent.ProviderCodex
	case "antigravity", "agy":
		return agent.ProviderAntigravity
	case "opencode":
		return agent.ProviderOpenCode
	case "hermes":
		return agent.ProviderHermes
	case "zcode":
		return agent.ProviderZCode
	case "pi":
		return agent.ProviderPi
	case "grok":
		return agent.ProviderGrok
	case "mimocode", "mimo":
		return agent.ProviderMiMoCode
	case "kimi", "kimi-code", "kimicode":
		return agent.ProviderKimi
	case "dsh", "deepseek", "deepseek-harness":
		return agent.ProviderDSH
	case "droid", "factory", "factory-droid", "factorydroid":
		return agent.ProviderDroid
	case "ohmypi", "oh-my-pi", "oh my pi", "omp":
		return agent.ProviderOhMyPi
	case "codebuddy", "codebuddy-code", "cbc":
		return agent.ProviderCodeBuddy
	case "cursor", "cursor-agent", "cursor agent":
		return agent.ProviderCursor
	case "copilot", "github copilot", "github copilot cli", "github-copilot":
		return agent.ProviderCopilot
	case "qwen", "qwen code", "qwen-code", "qwencode":
		return agent.ProviderQwen
	case "kiro", "kiro-cli", "kiro cli":
		return agent.ProviderKiro
	case "cline":
		return agent.ProviderCline
	default:
		return agent.Provider(norm)
	}
}

func ParsePermissionMode(raw string) agent.PermissionMode {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "auto_edit", "autoedit", "auto":
		return agent.ModeAuto
	case "plan_only", "plan":
		return agent.ModePlan
	case "ask":
		return agent.ModeAsk
	default:
		return agent.PermissionMode(strings.TrimSpace(raw))
	}
}
