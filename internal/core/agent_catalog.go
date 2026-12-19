package core

import (
	"context"
	"errors"
	"maps"
	"strings"

	"mycode/internal/agent"
	"mycode/internal/contract/sdui"
	"mycode/internal/i18n"
)

// AgentCatalogOptions parameterizes BuildAgentCatalog for callers (such as
// desktop UI) that supply live model catalogs, localized labels, or custom
// enabled-agent maps.
type AgentCatalogOptions struct {
	CLIStatus     map[agent.Provider]agent.CLIStatus
	Enabled       map[string]bool
	DefaultModels map[string]string
	Locale        string
	Translate     func(string) string
	ModelsFor     func(agent.Provider) []agent.ModelChoice
}

// BuildAgentCatalog projects the Engine's ProviderRegistry into sorted AgentInfo
// DTOs shared by headless mycode serve and desktop remote snapshots.
func (e *Engine) BuildAgentCatalog(opts AgentCatalogOptions) []AgentInfo {
	return e.Agents().Catalog(opts)
}

// Take a consistent snapshot before calling provider code. In particular a
// provider may consult its host while fetching model or permission choices.
func (e *Engine) agentCatalog(ctx context.Context) []AgentInfo {
	e.mu.RLock()
	agents := e.agentsLocked()
	opts := AgentCatalogOptions{
		Enabled:       make(map[string]bool, len(e.prefs.EnabledAgents)),
		DefaultModels: maps.Clone(e.prefs.DefaultModels),
		Locale:        e.prefs.Locale,
	}
	for _, id := range e.prefs.EnabledAgents {
		opts.Enabled[strings.ToLower(strings.TrimSpace(id))] = true
	}
	e.mu.RUnlock()

	opts.CLIStatus = agents.Registry.DetectLocalCLIs(ctx)
	return agents.Catalog(opts)
}

// Catalog combines provider capabilities with host preferences and optional
// live model catalogs. It never performs CLI discovery on the desktop frame.
func (s AgentService) Catalog(opts AgentCatalogOptions) []AgentInfo {
	reg := s.Registry
	descs := reg.Descriptors()
	locale := opts.Locale
	translate := opts.Translate
	if translate == nil {
		translate = func(key string) string { return i18n.T(locale, key) }
	}

	out := make([]AgentInfo, 0, len(descs))
	for _, d := range descs {
		idStr := string(d.ID)
		enabled := !d.BuiltIn || len(opts.Enabled) == 0
		if v, exists := opts.Enabled[idStr]; exists {
			enabled = v
		}
		installed := opts.CLIStatus[d.ID].Installed
		defModel := ""
		if opts.DefaultModels != nil {
			defModel = opts.DefaultModels[idStr]
		}
		var models []agent.ModelChoice
		if opts.ModelsFor != nil {
			models = opts.ModelsFor(d.ID)
		}
		if len(models) == 0 {
			models = d.DefaultModels
		}
		if len(models) == 0 {
			models = reg.DefaultModels(d.ID)
		}
		perms := d.Permissions
		if len(perms) == 0 {
			perms = reg.PermissionChoices(d.ID)
		}
		descText := d.Description.Resolve(locale, "")
		if descText == "" && d.DescKey != "" {
			descText = translate(d.DescKey)
		}
		out = append(out, AgentInfo{
			ID:           idStr,
			PluginID:     d.PluginID,
			BuiltIn:      d.BuiltIn,
			Core:         d.Core,
			Name:         d.Name,
			Label:        d.Label,
			Description:  descText,
			Enabled:      enabled,
			Installed:    installed,
			DefaultModel: defModel,
			Models:       ConvertAgentModels(models),
			Permissions:  convertPermissionOptions(perms, locale, translate),
		})
	}
	return out
}

// ConvertPermissionChoices uses the same choices as the desktop composer.
func ConvertPermissionChoices(provider agent.Provider, translate func(string) string) []PermissionOption {
	return convertPermissionOptions(agent.PermissionChoices(provider), "en", translate)
}

// ConvertPermissionChoicesWithRegistry resolves permission choices from reg
// (supporting both built-in and dynamically loaded plugin agent providers).
func ConvertPermissionChoicesWithRegistry(reg *agent.ProviderRegistry, provider agent.Provider, locale string, translate func(string) string) []PermissionOption {
	if reg == nil {
		reg = agent.DefaultRegistry()
	}
	choices := reg.PermissionChoices(provider)
	if len(choices) == 0 {
		choices = agent.PermissionChoices(provider)
	}
	return convertPermissionOptions(choices, locale, translate)
}

func convertPermissionOptions(choices []agent.PermissionOption, locale string, translate func(string) string) []PermissionOption {
	out := make([]PermissionOption, 0, len(choices))
	for _, choice := range choices {
		label := ""
		if choice.LabelKey != "" && translate != nil {
			label = translate(choice.LabelKey)
		}
		if label == "" && len(choice.LabelText) > 0 {
			label = sdui.LocalizedText(choice.LabelText).Resolve(locale, string(choice.ID))
		}
		if label == "" {
			label = string(choice.ID)
		}
		out = append(out, PermissionOption{ID: choice.ID, Label: label})
	}
	return out
}

// ConvertAgentModels maps internal/agent.ModelChoice entries to mobile-friendly ModelOption DTOs.
func ConvertAgentModels(choices []agent.ModelChoice) []ModelOption {
	out := make([]ModelOption, 0, len(choices))
	for _, ch := range choices {
		var efforts []string
		var effortModels map[string]string
		for _, ef := range ch.Efforts {
			if ef.Level != "" {
				efforts = append(efforts, ef.Level)
				if ef.ModelID != "" {
					if effortModels == nil {
						effortModels = make(map[string]string, len(ch.Efforts))
					}
					effortModels[ef.Level] = ef.ModelID
				}
			}
		}
		out = append(out, ModelOption{
			ID:            ch.ID,
			Label:         ch.Label,
			IconKind:      ch.IconKind,
			DefaultEffort: ch.DefaultEffort,
			Efforts:       efforts,
			EffortModels:  effortModels,
		})
	}
	return out
}

// ModelQuery identifies a host-owned directory. A quick chat has neither ID.
// Never accept a client-supplied working directory for CLI discovery.
type ModelQuery struct {
	Provider string
	ThreadID string
	RepoID   string
}

var ErrModelsUnavailable = errors.New("model catalog unavailable")

func (e *Engine) modelWorkDir(q ModelQuery) (string, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if q.ThreadID != "" {
		th := e.findThreadLocked(q.ThreadID)
		if th == nil || th.Provider != q.Provider {
			return "", ErrThreadNotFound
		}
		return th.WorktreePath, nil
	}
	if q.RepoID != "" {
		repo, err := e.workspace.Resolve(q.RepoID)
		if err != nil || repo.ID != q.RepoID {
			return "", ErrRepoNotFound
		}
		return repo.Path, nil
	}
	return "", nil
}

// Models probes only the requested provider, outside the engine lock. A
// failed probe must not replace the client's last good result with defaults.
func (e *Engine) Models(ctx context.Context, q ModelQuery) ([]ModelOption, error) {
	dir, err := e.modelWorkDir(q)
	if err != nil {
		return nil, err
	}
	provider, ok := e.Registry().Get(agent.Provider(q.Provider))
	if !ok {
		return nil, ErrModelsUnavailable
	}
	cli, err := provider.DetectCLI(ctx, agent.ResolveCLI)
	if err != nil || !cli.Installed || cli.InWSL() {
		return nil, ErrModelsUnavailable
	}
	if !provider.UsesWorkspaceModels() {
		dir = ""
	}
	choices, err := provider.FetchModels(ctx, cli, dir)
	if err != nil || len(choices) == 0 {
		return nil, ErrModelsUnavailable
	}
	return ConvertAgentModels(choices), nil
}
