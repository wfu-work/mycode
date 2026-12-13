package agent

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"mycode/internal/process"

	"go.yaml.in/yaml/v3"
)

// EffortOption represents one selectable thinking-effort tier (or variant)
// inside a model's cascading side submenu.
type EffortOption struct {
	Level   string // Canonical level: "low", "medium", "high", "xhigh", "max" (or variant key)
	Label   string // Display label: "Low", "Medium", "High", "Extra High"
	ModelID string // Concrete CLI model ID when effort is encoded in the ID (e.g. agy)
}

// ModelChoice describes one grouped LLM model family for a local CLI provider.
// An empty ID means "use the CLI's configured default model".
type ModelChoice struct {
	ServiceTiers    []ServiceTier
	ConfiguredTier  string
	ID              string         // Base or default CLI model ID
	Label           string         // Clean display name (e.g. "Gemini 4 Neon", "Claude Opus 5.5")
	TokenMultiplier float64        // Relative token usage reported by the CLI, zero when unavailable.
	IconKind        string         // "gemini", "claude", "codex", "antigravity"
	DefaultEffort   string         // Default effort level shown inline (e.g. "high", "medium")
	Efforts         []EffortOption // Optional thinking-effort submenu choices
}

// Standard effort tiers shared across Claude, Codex, OpenCode, and Hermes models.
func standardEfforts(includeXHigh bool) []EffortOption {
	out := []EffortOption{
		{Level: "low", Label: "Low"},
		{Level: "medium", Label: "Medium"},
		{Level: "high", Label: "High"},
	}
	if includeXHigh {
		out = append(out, EffortOption{Level: "xhigh", Label: "Extra High"})
	}
	return out
}

// claudeEfforts returns Claude Code's supported --effort tiers (including max).
func claudeEfforts(includeMax bool) []EffortOption {
	out := standardEfforts(true)
	if includeMax {
		out = append(out, EffortOption{Level: "max", Label: "Max"})
	}
	return out
}

// dshEfforts returns DeepSeek CLI (dsh) ACP's supported reasoning_effort levels
// (low/medium/high/max; dsh rejects "xhigh").
func dshEfforts() []EffortOption {
	return []EffortOption{
		{Level: "low", Label: "Low"},
		{Level: "medium", Label: "Medium"},
		{Level: "high", Label: "High"},
		{Level: "max", Label: "Max"},
	}
}

// EffortDisplayLabel returns the human-readable English label for a canonical effort level.
func EffortDisplayLabel(level string) string {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "low":
		return "Low"
	case "medium":
		return "Medium"
	case "high":
		return "High"
	case "xhigh", "extra_high", "extra-high":
		return "Extra High"
	case "max":
		return "Max"
	case "ultra":
		return "Ultra"
	default:
		return level
	}
}

// DefaultModels returns grouped built-in model families with thinking-effort
// tiers for each supported local CLI provider or registered plugin provider.
func DefaultModels(p Provider) []ModelChoice {
	if prov, ok := DefaultRegistry().Get(p); ok && isExternalProvider(prov) {
		return prov.DefaultModels()
	}
	return builtinDefaultModels(p)
}

func builtinDefaultModels(p Provider) []ModelChoice {
	if p == ProviderPi || isBuiltinACPCLISession(p) {
		return []ModelChoice{{Label: "Default (CLI)", IconKind: string(p)}}
	}
	switch p {
	case ProviderCodex:
		return []ModelChoice{
			{ID: "", Label: "Default (CLI)", IconKind: "codex"},
			{ID: "gpt-5.4", Label: "GPT-5.4", IconKind: "codex", DefaultEffort: "high", Efforts: standardEfforts(true)},
			{ID: "gpt-5.3-codex", Label: "GPT-5.3 Codex", IconKind: "codex", DefaultEffort: "high", Efforts: standardEfforts(true)},
			{ID: "gpt-5-codex", Label: "GPT-5 Codex", IconKind: "codex", DefaultEffort: "medium", Efforts: standardEfforts(false)},
			{ID: "o3", Label: "o3", IconKind: "codex", DefaultEffort: "high", Efforts: standardEfforts(false)},
		}
	case ProviderAntigravity:
		return []ModelChoice{
			{ID: "", Label: "Default (CLI)", IconKind: "antigravity"},
			{
				ID: "gemini-4-neon-high", Label: "Gemini 4 Neon", IconKind: "gemini", DefaultEffort: "high",
				Efforts: []EffortOption{
					{Level: "low", Label: "Low", ModelID: "gemini-4-neon-low"},
					{Level: "medium", Label: "Medium", ModelID: "gemini-4-neon-medium"},
					{Level: "high", Label: "High", ModelID: "gemini-4-neon-high"},
					{Level: "xhigh", Label: "Extra High", ModelID: "gemini-4-neon-xhigh"},
				},
			},
			{
				ID: "gemini-4-carbon-medium", Label: "Gemini 4 Carbon", IconKind: "gemini", DefaultEffort: "medium",
				Efforts: []EffortOption{
					{Level: "low", Label: "Low", ModelID: "gemini-4-carbon-low"},
					{Level: "medium", Label: "Medium", ModelID: "gemini-4-carbon-medium"},
					{Level: "high", Label: "High", ModelID: "gemini-4-carbon-high"},
				},
			},
			{
				ID: "gemini-4-hydrogen-medium", Label: "Gemini 4 Hydrogen", IconKind: "gemini", DefaultEffort: "medium",
				Efforts: []EffortOption{
					{Level: "low", Label: "Low", ModelID: "gemini-4-hydrogen-low"},
					{Level: "medium", Label: "Medium", ModelID: "gemini-4-hydrogen-medium"},
					{Level: "high", Label: "High", ModelID: "gemini-4-hydrogen-high"},
					{Level: "xhigh", Label: "Extra High", ModelID: "gemini-4-hydrogen-xhigh"},
				},
			},
			{
				ID: "claude-opus-5-5-high", Label: "Claude Opus 5.5", IconKind: "claude", DefaultEffort: "high",
				Efforts: []EffortOption{
					{Level: "low", Label: "Low", ModelID: "claude-opus-5-5-low"},
					{Level: "medium", Label: "Medium", ModelID: "claude-opus-5-5-medium"},
					{Level: "high", Label: "High", ModelID: "claude-opus-5-5-high"},
				},
			},
			{
				ID: "claude-sonnet-5-5-medium", Label: "Claude Sonnet 5.5", IconKind: "claude", DefaultEffort: "medium",
				Efforts: []EffortOption{
					{Level: "low", Label: "Low", ModelID: "claude-sonnet-5-5-low"},
					{Level: "medium", Label: "Medium", ModelID: "claude-sonnet-5-5-medium"},
					{Level: "high", Label: "High", ModelID: "claude-sonnet-5-5-high"},
				},
			},
		}
	case ProviderOpenCode:
		return []ModelChoice{
			{ID: "", Label: "Default (CLI)", IconKind: "opencode"},
			{ID: "anthropic/claude-sonnet-4-5", Label: "Claude Sonnet 4.5", IconKind: "claude", Efforts: standardEfforts(false)},
			{ID: "openai/gpt-5", Label: "GPT-5", IconKind: "codex", Efforts: standardEfforts(true)},
			{ID: "google/gemini-2.5-pro", Label: "Gemini 2.5 Pro", IconKind: "gemini", Efforts: standardEfforts(false)},
			{ID: "deepseek/deepseek-reasoner", Label: "DeepSeek Reasoner", IconKind: "opencode", Efforts: standardEfforts(false)},
		}
	case ProviderHermes:
		return []ModelChoice{
			{ID: "", Label: "Default (CLI)", IconKind: "hermes"},
			{ID: "anthropic/claude-sonnet-4-6", Label: "Claude Sonnet 4.6", IconKind: "claude", Efforts: standardEfforts(true)},
			{ID: "openai/gpt-5", Label: "GPT-5", IconKind: "codex", Efforts: standardEfforts(true)},
			{ID: "google/gemini-2.5-pro", Label: "Gemini 2.5 Pro", IconKind: "gemini", Efforts: standardEfforts(false)},
			{ID: "deepseek/deepseek-reasoner", Label: "DeepSeek Reasoner", IconKind: "hermes", Efforts: standardEfforts(false)},
			{ID: "nousresearch/hermes-4-405b", Label: "Hermes 4 405B", IconKind: "hermes", Efforts: standardEfforts(true)},
		}
	case ProviderZCode:
		return []ModelChoice{
			{ID: "", Label: "Default (CLI)", IconKind: "zcode"},
			{ID: "GLM-5.3", Label: "GLM-5.3", IconKind: "zcode"},
			{ID: "GLM-5.3-Flash", Label: "GLM-5.3 Flash", IconKind: "zcode"},
			{ID: "GLM-5.1", Label: "GLM-5.1", IconKind: "zcode"},
			{ID: "GLM-5", Label: "GLM-5", IconKind: "zcode"},
			{ID: "GLM-5-Turbo", Label: "GLM-5 Turbo", IconKind: "zcode"},
			{ID: "GLM-4.7", Label: "GLM-4.7", IconKind: "zcode"},
			{ID: "GLM-4.7-Flash", Label: "GLM-4.7 Flash", IconKind: "zcode"},
		}
	case ProviderGrok:
		return []ModelChoice{{Label: "Default (CLI)", IconKind: "grok"}}
	case ProviderMiMoCode:
		return []ModelChoice{{Label: "Default (CLI)", IconKind: "mimocode"}}
	case ProviderKimi:
		// Only the ACP probe advertises effort tiers for Kimi models.
		return []ModelChoice{
			{ID: "", Label: "Default (CLI)", IconKind: "kimi"},
			{ID: "kimi-for-coding", Label: "Kimi for Coding", IconKind: "kimi"},
		}
	case ProviderDSH:
		return []ModelChoice{
			{ID: "", Label: "Default (CLI)", IconKind: "dsh"},
			{ID: "deepseek-v4-pro", Label: "DeepSeek V4 Pro", IconKind: "dsh", DefaultEffort: "high", Efforts: dshEfforts()},
			{ID: "deepseek-v4-flash", Label: "DeepSeek V4 Flash", IconKind: "dsh", DefaultEffort: "medium", Efforts: standardEfforts(false)},
			{ID: "deepseek-reasoner", Label: "DeepSeek Reasoner", IconKind: "dsh", DefaultEffort: "high", Efforts: standardEfforts(false)},
			{ID: "deepseek-chat", Label: "DeepSeek Chat", IconKind: "dsh"},
		}
	case ProviderDroid:
		return []ModelChoice{
			{ID: "", Label: "Default (CLI)", IconKind: "droid"},
		}
	default: // ProviderClaude
		return []ModelChoice{
			{ID: "", Label: "Default (CLI)", IconKind: "claude"},
			{ID: "opus", Label: "Claude Opus", IconKind: "claude", DefaultEffort: "high", Efforts: claudeEfforts(true)},
			{ID: "sonnet", Label: "Claude Sonnet", IconKind: "claude", DefaultEffort: "medium", Efforts: claudeEfforts(true)},
			{ID: "fable", Label: "Claude Fable", IconKind: "claude", DefaultEffort: "high", Efforts: claudeEfforts(true)},
			{ID: "haiku", Label: "Claude Haiku", IconKind: "claude", DefaultEffort: "low", Efforts: standardEfforts(false)},
		}
	}
}

// FetchClaudeModels reads Claude Code's local settings.json (from
// $CLAUDE_CONFIG_DIR or ~/.claude) and merges any user-configured model IDs
// ahead of the curated built-in aliases (opus, sonnet, fable, haiku).
func FetchClaudeModels() ([]ModelChoice, error) {
	return fetchClaudeModels("")
}

func fetchClaudeModels(workDir string) ([]ModelChoice, error) {
	cfgDir := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR"))
	if cfgDir == "" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return nil, err
		}
		cfgDir = filepath.Join(home, ".claude")
	}
	var paths []string
	if workDir != "" && filepath.Clean(filepath.Join(workDir, ".claude")) != filepath.Clean(cfgDir) {
		projectConfig := filepath.Join(workDir, ".claude")
		paths = append(paths, filepath.Join(projectConfig, "settings.local.json"), filepath.Join(projectConfig, "settings.json"))
	}
	paths = append(paths, filepath.Join(cfgDir, "settings.json"))
	var parsed []ModelChoice
	var allowed []string
	var hasAllowlist bool
	var userErr error
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err == nil {
			var settings claudeModelSettings
			if json.Unmarshal(raw, &settings) == nil {
				parsed = append(parsed, settings.models()...)
				if settings.AvailableModels != nil {
					hasAllowlist = true
					allowed = append(allowed, settings.AvailableModels...)
				}
			}
		}
		userErr = err
	}
	if len(parsed) == 0 && !hasAllowlist {
		return nil, userErr
	}
	models := mergeModelChoices(ProviderClaude, "claude", parsed)
	if hasAllowlist {
		// The local settings lists merge across scopes. Claude enforces managed settings itself.
		models = slices.DeleteFunc(models, func(model ModelChoice) bool {
			return model.ID != "" && !claudeModelAllowed(model.ID, allowed)
		})
	}
	return models, nil
}

func claudeModelAllowed(id string, allowed []string) bool {
	id = strings.ToLower(id)
	for _, entry := range allowed {
		entry = strings.ToLower(strings.TrimSpace(entry))
		if entry != "" && (id == entry || strings.HasPrefix(id, entry+"-")) {
			return true
		}
		if claudeFamilyAlias(entry) && strings.HasPrefix(id, "claude-"+entry+"-") ||
			claudeFamilyAlias(id) && strings.HasPrefix(entry, "claude-"+id+"-") {
			return true
		}
	}
	return false
}

func claudeFamilyAlias(id string) bool {
	switch id {
	case "opus", "sonnet", "haiku", "fable":
		return true
	}
	return false
}

type claudeModelSettings struct {
	Model           string            `json:"model"`
	AvailableModels []string          `json:"availableModels"`
	Env             map[string]string `json:"env"`
}

// ParseClaudeSettingsModels extracts custom model IDs configured in Claude
// Code's settings.json (`model`, `availableModels`, and `env.ANTHROPIC_MODEL`).
func ParseClaudeSettingsModels(raw []byte) []ModelChoice {
	var doc claudeModelSettings
	if json.Unmarshal(raw, &doc) != nil {
		return nil
	}
	return doc.models()
}

func (doc claudeModelSettings) models() []ModelChoice {
	seen := map[string]bool{}
	var out []ModelChoice
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			return
		}
		// Skip built-in aliases so they retain their curated labels/defaults.
		if claudeFamilyAlias(strings.ToLower(id)) || strings.EqualFold(id, "default") {
			return
		}
		seen[id] = true
		out = append(out, ModelChoice{
			ID:       id,
			Label:    id,
			IconKind: inferIconKindWithFallback(id, id, "claude"),
			Efforts:  claudeEfforts(true),
		})
	}
	add(doc.Model)
	if doc.Env != nil {
		add(doc.Env["ANTHROPIC_MODEL"])
		add(doc.Env["ANTHROPIC_DEFAULT_OPUS_MODEL"])
		add(doc.Env["ANTHROPIC_DEFAULT_SONNET_MODEL"])
		add(doc.Env["ANTHROPIC_DEFAULT_HAIKU_MODEL"])
	}
	for _, m := range doc.AvailableModels {
		add(m)
	}
	return out
}

// FetchCodexModels reads Codex CLI's local models_cache.json (from $CODEX_HOME
// or ~/.codex) so MyCode shows the exact models and reasoning effort tiers
// available to the user's installed Codex CLI.
func FetchCodexModels() ([]ModelChoice, error) {
	codexHome := strings.TrimSpace(os.Getenv("CODEX_HOME"))
	if codexHome == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		codexHome = filepath.Join(home, ".codex")
	}
	raw, err := os.ReadFile(filepath.Join(codexHome, "models_cache.json"))
	if err != nil {
		return nil, err
	}
	parsed, err := ParseCodexModelsCache(raw)
	if err != nil || len(parsed) == 0 {
		return nil, err
	}
	return append([]ModelChoice{{ID: "", Label: "Default (CLI)", IconKind: "codex"}}, parsed...), nil
}

type codexModelsCacheFile struct {
	Models []codexCacheModel `json:"models"`
}

type codexCacheModel struct {
	ServiceTiers            []ServiceTier `json:"service_tiers"`
	AdditionalSpeedTiers    []string      `json:"additional_speed_tiers"`
	Slug                    string        `json:"slug"`
	DisplayName             string        `json:"display_name"`
	Visibility              string        `json:"visibility"`
	Priority                int           `json:"priority"`
	DefaultReasoningLevel   string        `json:"default_reasoning_level"`
	SupportedReasoningLevel []struct {
		Effort string `json:"effort"`
	} `json:"supported_reasoning_levels"`
}

// ParseCodexModelsCache parses Codex CLI's models_cache.json payload into
// priority-ordered ModelChoices, filtering out hidden internal models.
func ParseCodexModelsCache(raw []byte) ([]ModelChoice, error) {
	var doc codexModelsCacheFile
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	var visible []codexCacheModel
	for _, m := range doc.Models {
		if m.Slug == "" {
			continue
		}
		if m.Visibility != "" && m.Visibility != "list" {
			continue
		}
		visible = append(visible, m)
	}
	sort.SliceStable(visible, func(i, j int) bool {
		return visible[i].Priority < visible[j].Priority
	})

	out := make([]ModelChoice, 0, len(visible))
	for _, m := range visible {
		lbl := strings.TrimSpace(m.DisplayName)
		if lbl == "" {
			lbl = m.Slug
		}
		var efforts []EffortOption
		for _, rl := range m.SupportedReasoningLevel {
			lvl := strings.TrimSpace(rl.Effort)
			if lvl == "" {
				continue
			}
			efforts = append(efforts, EffortOption{
				Level: lvl,
				Label: EffortDisplayLabel(lvl),
			})
		}
		if len(efforts) > 1 {
			sort.SliceStable(efforts, func(i, j int) bool {
				return effortRank(efforts[i].Level) < effortRank(efforts[j].Level)
			})
		}
		out = append(out, ModelChoice{
			ID:            m.Slug,
			ServiceTiers:  codexServiceTiers(m.ServiceTiers, m.AdditionalSpeedTiers),
			Label:         lbl,
			IconKind:      "codex",
			DefaultEffort: m.DefaultReasoningLevel,
			Efforts:       efforts,
		})
	}
	return out, nil
}

// FetchHermesModels reads Hermes Agent's local config.yaml (from $HERMES_HOME,
// ~/.hermes, or %LOCALAPPDATA%\hermes on Windows) and prepends the user's
// configured primary and fallback models ahead of the curated built-in defaults.
func FetchHermesModels() ([]ModelChoice, error) {
	var candidates []string
	if hermesHome := strings.TrimSpace(os.Getenv("HERMES_HOME")); hermesHome != "" {
		candidates = append(candidates, filepath.Join(hermesHome, "config.yaml"))
	} else {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			candidates = append(candidates, filepath.Join(home, ".hermes", "config.yaml"))
		}
		if runtime.GOOS == "windows" {
			if localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localAppData != "" {
				candidates = append(candidates, filepath.Join(localAppData, "hermes", "config.yaml"))
			}
		}
	}

	var raw []byte
	var lastErr error
	for _, path := range candidates {
		b, err := os.ReadFile(path)
		if err == nil {
			raw = b
			lastErr = nil
			break
		}
		lastErr = err
	}
	if len(raw) == 0 {
		return nil, lastErr
	}
	parsed := ParseHermesConfigModels(raw)
	if len(parsed) == 0 {
		return nil, nil
	}

	defaults := DefaultModels(ProviderHermes)
	out := make([]ModelChoice, 0, len(parsed)+len(defaults))
	out = append(out, ModelChoice{ID: "", Label: "Default (CLI)", IconKind: "hermes"})
	seen := map[string]bool{"": true}
	for _, m := range parsed {
		if m.ID == "" || seen[m.ID] {
			continue
		}
		seen[m.ID] = true
		out = append(out, m)
	}
	for _, m := range defaults {
		if seen[m.ID] {
			continue
		}
		seen[m.ID] = true
		out = append(out, m)
	}
	return out, nil
}

// FetchZCodeModels reads ZCode's local provider_config.json / config.json
// (from $ZCODE_HOME or ~/.zcode) and prepends the user's configured default
// and personal models ahead of the built-in GLM defaults.
func FetchZCodeModels() ([]ModelChoice, error) {
	var baseDirs []string
	if zcodeHome := strings.TrimSpace(os.Getenv("ZCODE_HOME")); zcodeHome != "" {
		baseDirs = append(baseDirs, zcodeHome)
	} else if home, err := os.UserHomeDir(); err == nil && home != "" {
		baseDirs = append(baseDirs, filepath.Join(home, ".zcode"))
	}

	var parsed []ModelChoice
	seen := map[string]bool{}
	var lastErr error
	foundAny := false
	for _, base := range baseDirs {
		for _, rel := range []string{
			filepath.Join("v2", "provider_config.json"),
			filepath.Join("v2", "config.json"),
			filepath.Join("cli", "config.json"),
		} {
			raw, err := os.ReadFile(filepath.Join(base, rel))
			if err != nil {
				lastErr = err
				continue
			}
			foundAny = true
			for _, m := range ParseZCodeConfigModels(raw) {
				if m.ID == "" || seen[m.ID] {
					continue
				}
				seen[m.ID] = true
				parsed = append(parsed, m)
			}
		}
	}
	if !foundAny {
		return nil, lastErr
	}
	if len(parsed) == 0 {
		return nil, nil
	}

	defaults := DefaultModels(ProviderZCode)
	out := make([]ModelChoice, 0, len(parsed)+len(defaults))
	out = append(out, ModelChoice{ID: "", Label: "Default (CLI)", IconKind: "zcode"})
	outSeen := map[string]bool{"": true}
	for _, m := range parsed {
		if outSeen[m.ID] {
			continue
		}
		outSeen[m.ID] = true
		out = append(out, m)
	}
	for _, m := range defaults {
		if outSeen[m.ID] {
			continue
		}
		outSeen[m.ID] = true
		out = append(out, m)
	}
	return out, nil
}

// ParseZCodeConfigModels extracts configured model IDs from ZCode's v2
// provider_config.json / config.json and legacy cli/config.json files.
func ParseZCodeConfigModels(raw []byte) []ModelChoice {
	if len(raw) == 0 {
		return nil
	}
	var doc struct {
		Config *struct {
			DefaultModelSelection *struct {
				ProviderID string `json:"providerId"`
				ModelID    string `json:"modelId"`
			} `json:"defaultModelSelection"`
			ProviderConfigRules *struct {
				ProviderRules []struct {
					ProviderID string `json:"providerId"`
					Config     *struct {
						PersonalModelIDs []string `json:"personalModelIds"`
						ModelIDs         []string `json:"modelIds"`
					} `json:"config"`
				} `json:"providerRules"`
			} `json:"providerConfigRules"`
		} `json:"config"`
		DefaultModelSelection *struct {
			ProviderID string `json:"providerId"`
			ModelID    string `json:"modelId"`
		} `json:"defaultModelSelection"`
		Model *struct {
			Main    string `json:"main"`
			Default string `json:"default"`
		} `json:"model"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return nil
	}

	seen := map[string]bool{}
	var out []ModelChoice
	addModel := func(providerID, modelID string) {
		id := strings.TrimSpace(modelID)
		if id == "" {
			return
		}
		key := id
		if prov := strings.TrimSpace(providerID); prov != "" && !strings.Contains(id, "::") {
			key = prov + "::" + id
		}
		if seen[key] || seen[id] {
			return
		}
		seen[key] = true
		seen[id] = true
		out = append(out, ModelChoice{
			ID:       key,
			Label:    id,
			IconKind: inferIconKindWithFallback(id, id, "zcode"),
		})
	}

	if doc.Config != nil {
		if sel := doc.Config.DefaultModelSelection; sel != nil {
			addModel(sel.ProviderID, sel.ModelID)
		}
		if rules := doc.Config.ProviderConfigRules; rules != nil {
			for _, rule := range rules.ProviderRules {
				if rule.Config == nil {
					continue
				}
				for _, mid := range rule.Config.PersonalModelIDs {
					addModel(rule.ProviderID, mid)
				}
				for _, mid := range rule.Config.ModelIDs {
					addModel(rule.ProviderID, mid)
				}
			}
		}
	}
	if sel := doc.DefaultModelSelection; sel != nil {
		addModel(sel.ProviderID, sel.ModelID)
	}
	if doc.Model != nil {
		addModel("", doc.Model.Main)
		addModel("", doc.Model.Default)
	}
	return out
}

type hermesProviderModels struct {
	Name         string    `yaml:"name"`
	Model        string    `yaml:"model"`
	DefaultModel string    `yaml:"default_model"`
	Models       yaml.Node `yaml:"models"`
	Enabled      *bool     `yaml:"enabled"`
	API          string    `yaml:"api"`
	BaseURL      string    `yaml:"base_url"`
	URL          string    `yaml:"url"`
}

// ParseHermesConfigModels extracts the primary and fallback models and the
// catalogs declared by configured providers in Hermes's config.yaml.
func ParseHermesConfigModels(raw []byte) []ModelChoice {
	var doc struct {
		Model     yaml.Node              `yaml:"model"`
		Providers yaml.Node              `yaml:"providers"`
		Legacy    []hermesProviderModels `yaml:"custom_providers"`
		Fallbacks []struct {
			Model string `yaml:"model"`
		} `yaml:"fallback_providers"`
	}
	if yaml.Unmarshal(raw, &doc) != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []ModelChoice
	addModel := func(id, label string, efforts []EffortOption) {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		out = append(out, ModelChoice{
			ID:       id,
			Label:    strings.TrimSpace(label),
			IconKind: inferIconKindWithFallback(id, label, "hermes"),
			Efforts:  efforts,
		})
	}
	addPrimary := func(model string) { addModel(model, model, standardEfforts(true)) }
	var primary string
	if doc.Model.Decode(&primary) == nil {
		addPrimary(primary)
	} else {
		var model struct {
			Default string `yaml:"default"`
			ID      string `yaml:"model"`
		}
		if doc.Model.Decode(&model) == nil {
			addPrimary(firstNonEmpty(model.Default, model.ID))
		}
	}
	for _, fallback := range doc.Fallbacks {
		addPrimary(fallback.Model)
	}

	addProvider := func(identity string, provider hermesProviderModels, custom bool) {
		if provider.Enabled != nil && !*provider.Enabled {
			return
		}
		slug := strings.ToLower(strings.TrimSpace(identity))
		if slug == "" {
			return
		}
		if custom && !strings.HasPrefix(slug, "custom:") {
			slug = "custom:" + strings.ReplaceAll(slug, " ", "-")
		}
		add := func(model string) {
			model = strings.TrimSpace(model)
			if model == "" || model == "__explicit_model_allowlist__" || model == "__discovered_model_catalog__" {
				return
			}
			// Hermes selection IDs include the provider to distinguish identical IDs across endpoints.
			addModel(slug+":"+model, model+" ("+firstNonEmpty(provider.Name, identity)+")", nil)
		}
		add(firstNonEmpty(provider.DefaultModel, provider.Model))
		switch provider.Models.Kind {
		case yaml.MappingNode:
			for i := 0; i < len(provider.Models.Content); i += 2 {
				add(provider.Models.Content[i].Value)
			}
		case yaml.SequenceNode:
			for _, node := range provider.Models.Content {
				var id string
				if node.Decode(&id) != nil {
					var entry struct {
						ID   string `yaml:"id"`
						Name string `yaml:"name"`
					}
					if node.Decode(&entry) == nil {
						id = firstNonEmpty(entry.ID, entry.Name)
					}
				}
				add(id)
			}
		case yaml.ScalarNode:
			add(provider.Models.Value)
		}
	}
	if doc.Providers.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(doc.Providers.Content); i += 2 {
			key, node := doc.Providers.Content[i], doc.Providers.Content[i+1]
			var provider hermesProviderModels
			if node.Decode(&provider) == nil {
				addProvider(key.Value, provider, firstNonEmpty(provider.API, provider.BaseURL, provider.URL) != "")
			}
		}
	}
	for _, provider := range doc.Legacy {
		addProvider(provider.Name, provider, true)
	}
	return out
}

// FetchOpenCodeModels queries `opencode models` to discover live provider/model
// identifiers configured in the user's OpenCode installation.
func FetchOpenCodeModels(ctx context.Context) ([]ModelChoice, error) {
	return fetchCLIModels(ctx, ProviderOpenCode, "", "", standardEfforts(false))
}

func fetchCLIModels(ctx context.Context, provider Provider, bin, workDir string, defaultEfforts []EffortOption) ([]ModelChoice, error) {
	if bin == "" {
		var err error
		bin, err = ResolveCLI(BinaryName(provider))
		if err != nil {
			return nil, err
		}
	}
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, bin, "models")
	cmd.Dir = workDir
	process.HideConsoleWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	parsed := parseCLIModels(string(out), string(provider), defaultEfforts)
	if len(parsed) == 0 {
		return nil, nil
	}
	return append([]ModelChoice{{Label: "Default (CLI)", IconKind: string(provider)}}, parsed...), nil
}

// ParseOpenCodeModels parses `provider/model` (and optional `#variant`) lines
// emitted by `opencode models` into deduplicated ModelChoices while ignoring
// blank lines or non-model chatter.
func ParseOpenCodeModels(raw string) []ModelChoice {
	return parseCLIModels(raw, "opencode", standardEfforts(false))
}

func parseCLIModels(raw, icon string, defaultEfforts []EffortOption) []ModelChoice {
	seen := map[string]bool{}
	var order []string
	groups := map[string]*ModelChoice{}

	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) == 0 {
			continue
		}
		id := fields[0]
		if !strings.Contains(id, "/") || strings.HasPrefix(id, "-") || seen[id] {
			continue
		}
		seen[id] = true
		if base, variant, hasVariant := strings.Cut(id, "#"); hasVariant && strings.TrimSpace(base) != "" && strings.TrimSpace(variant) != "" {
			g, ok := groups[base]
			if !ok {
				g = &ModelChoice{
					ID:       base,
					Label:    base,
					IconKind: inferIconKindWithFallback(base, base, icon),
				}
				groups[base] = g
				order = append(order, base)
			}
			v := strings.TrimSpace(variant)
			g.Efforts = append(g.Efforts, EffortOption{
				Level:   strings.ToLower(v),
				Label:   EffortDisplayLabel(v),
				ModelID: id,
			})
			continue
		}
		if _, ok := groups[id]; !ok {
			groups[id] = &ModelChoice{
				ID:       id,
				Label:    id,
				IconKind: inferIconKindWithFallback(id, id, icon),
			}
			order = append(order, id)
		}
	}

	out := make([]ModelChoice, 0, len(order))
	for _, key := range order {
		g := groups[key]
		// A bare model may precede its #variants in the CLI output.
		if len(g.Efforts) == 0 {
			g.Efforts = slices.Clone(defaultEfforts)
		}
		if len(g.Efforts) > 1 {
			sort.SliceStable(g.Efforts, func(i, j int) bool {
				return effortRank(g.Efforts[i].Level) < effortRank(g.Efforts[j].Level)
			})
		}
		out = append(out, *g)
	}
	return out
}

// FetchAntigravityModels queries `agy models` to discover live models and
// groups effort variants into clean families with Thinking effort submenus.
func FetchAntigravityModels(ctx context.Context) ([]ModelChoice, error) {
	bin, err := ResolveCLI("agy")
	if err != nil {
		return nil, err
	}
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, bin, "models")
	process.HideConsoleWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	parsed := ParseTabModels(string(out))
	if len(parsed) == 0 {
		return nil, nil
	}
	return append([]ModelChoice{{ID: "", Label: "Default (CLI)", IconKind: "antigravity"}}, parsed...), nil
}

// ParseTabModels parses `<model-id>\t<Display Label>` lines emitted by
// `agy models` and groups effort suffixes (`-low`, `-medium`, `-high`,
// `-xhigh`, `-max`) into single model families with ordered EffortOptions.
func ParseTabModels(raw string) []ModelChoice {
	type rawEntry struct {
		id    string
		label string
	}
	var entries []rawEntry
	seen := map[string]bool{}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.Contains(line, "\t") {
			continue
		}
		parts := strings.SplitN(line, "\t", 2)
		id := strings.TrimSpace(parts[0])
		lbl := strings.TrimSpace(parts[1])
		if id == "" || seen[id] {
			continue
		}
		if lbl == "" {
			lbl = id
		}
		seen[id] = true
		entries = append(entries, rawEntry{id: id, label: lbl})
	}

	var order []string
	groups := map[string]*ModelChoice{}

	for _, e := range entries {
		baseID, level := splitEffortSuffix(e.id)
		cleanLabel := stripParenSuffix(e.label)
		iconKind := inferIconKind(e.id, cleanLabel)

		if level == "" {
			// Group orchestrator variants under a single "Orchestrator" row when present.
			if strings.HasPrefix(e.id, "gemini-pro-orchestrator") {
				key := "gemini-pro-orchestrator"
				g, ok := groups[key]
				if !ok {
					g = &ModelChoice{
						ID:            e.id,
						Label:         "Orchestrator",
						IconKind:      "antigravity",
						DefaultEffort: variantLabelFromParen(e.label),
					}
					groups[key] = g
					order = append(order, key)
				}
				vLbl := variantLabelFromParen(e.label)
				g.Efforts = append(g.Efforts, EffortOption{
					Level:   strings.ToLower(vLbl),
					Label:   vLbl,
					ModelID: e.id,
				})
				continue
			}

			groups[e.id] = &ModelChoice{
				ID:       e.id,
				Label:    e.label,
				IconKind: iconKind,
			}
			order = append(order, e.id)
			continue
		}

		g, ok := groups[baseID]
		if !ok {
			g = &ModelChoice{
				ID:            e.id,
				Label:         cleanLabel,
				IconKind:      iconKind,
				DefaultEffort: level,
			}
			groups[baseID] = g
			order = append(order, baseID)
		}
		g.Efforts = append(g.Efforts, EffortOption{
			Level:   level,
			Label:   EffortDisplayLabel(level),
			ModelID: e.id,
		})
	}

	out := make([]ModelChoice, 0, len(order))
	for _, key := range order {
		g := groups[key]
		if len(g.Efforts) > 1 {
			sort.SliceStable(g.Efforts, func(i, j int) bool {
				return effortRank(g.Efforts[i].Level) < effortRank(g.Efforts[j].Level)
			})
		}
		out = append(out, *g)
	}
	return out
}

func splitEffortSuffix(id string) (base, level string) {
	for _, suf := range []string{"-xhigh", "-high", "-medium", "-low", "-max"} {
		if strings.HasSuffix(id, suf) {
			return strings.TrimSuffix(id, suf), strings.TrimPrefix(suf, "-")
		}
	}
	return id, ""
}

func effortRank(level string) int {
	switch strings.ToLower(level) {
	case "low":
		return 1
	case "medium":
		return 2
	case "high":
		return 3
	case "xhigh":
		return 4
	case "max":
		return 5
	case "ultra":
		return 6
	default:
		return 10
	}
}

func stripParenSuffix(label string) string {
	if idx := strings.LastIndex(label, " ("); idx > 0 && strings.HasSuffix(label, ")") {
		return strings.TrimSpace(label[:idx])
	}
	return label
}

func variantLabelFromParen(label string) string {
	if idx := strings.LastIndex(label, "("); idx >= 0 && strings.HasSuffix(label, ")") {
		return strings.TrimSpace(label[idx+1 : len(label)-1])
	}
	return label
}

func inferIconKind(id, label string) string {
	return inferIconKindWithFallback(id, label, "antigravity")
}

func inferIconKindWithFallback(id, label, fallback string) string {
	low := strings.ToLower(id + " " + label)
	switch {
	case strings.Contains(low, "claude"):
		return "claude"
	case strings.Contains(low, "gemini"):
		return "gemini"
	case strings.Contains(low, "gpt") || strings.Contains(low, "codex") || strings.HasPrefix(low, "o3") || strings.Contains(low, "/o3") || strings.Contains(low, "/o4"):
		return "codex"
	case strings.Contains(low, "glm") || strings.Contains(low, "zcode"):
		return "zcode"
	case strings.Contains(low, "kimi") || strings.Contains(low, "moonshot"):
		return "kimi"
	case strings.Contains(low, "droid") || strings.Contains(low, "factory"):
		return "droid"
	default:
		return fallback
	}
}

// FetchKimiModels discovers models from a live `kimi acp` probe (when installed)
// plus Kimi Code CLI's local config.toml (from $KIMI_CODE_HOME, ~/.kimi-code, or
// legacy ~/.kimi) and merges them ahead of the built-in defaults.
func FetchKimiModels(ctx context.Context) ([]ModelChoice, error) {
	bin, _ := ResolveCLI("kimi")
	return fetchKimiModels(ctx, bin, "")
}

func fetchKimiModels(ctx context.Context, bin, workDir string) ([]ModelChoice, error) {
	var discovered []ModelChoice
	if bin != "" {
		if probed, err := probeACPModelsInDir(ctx, bin, buildKimiACPArgs(RunRequest{}), "kimi", workDir, nil); err == nil {
			discovered = append(discovered, probed...)
		}
	}

	var candidates []string
	if kimiHome := strings.TrimSpace(os.Getenv("KIMI_CODE_HOME")); kimiHome != "" {
		candidates = append(candidates, filepath.Join(kimiHome, "config.toml"))
	} else if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates,
			filepath.Join(home, ".kimi-code", "config.toml"),
			filepath.Join(home, ".kimi", "config.toml"),
		)
	}
	var lastErr error
	for _, p := range candidates {
		b, err := os.ReadFile(p)
		if err == nil {
			discovered = append(discovered, ParseKimiConfigModels(b)...)
			lastErr = nil
			break
		}
		lastErr = err
	}
	if len(discovered) == 0 {
		return nil, lastErr
	}
	return mergeModelChoices(ProviderKimi, "kimi", discovered), nil
}

// ParseKimiConfigModels extracts `default_model` and `[models.<alias>]` entries
// (with optional `display_name`) from Kimi Code CLI's `config.toml`.
func ParseKimiConfigModels(raw []byte) []ModelChoice {
	if len(raw) == 0 {
		return nil
	}
	var defaultModel string
	var order []string
	labels := map[string]string{}
	curModel := ""

	unquote := func(s string) string {
		s = strings.TrimSpace(s)
		if idx := strings.Index(s, " #"); idx >= 0 {
			s = strings.TrimSpace(s[:idx])
		}
		return strings.Trim(s, `"'`)
	}

	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			header := strings.TrimSpace(trimmed[1 : len(trimmed)-1])
			curModel = ""
			if rest, ok := strings.CutPrefix(header, "models."); ok {
				alias := unquote(rest)
				if alias != "" && !strings.Contains(alias, " ") {
					curModel = alias
					if _, exists := labels[alias]; !exists {
						labels[alias] = alias
						order = append(order, alias)
					}
				}
			}
			continue
		}
		key, val, ok := strings.Cut(trimmed, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		v := unquote(val)
		if curModel == "" && key == "default_model" && v != "" {
			defaultModel = v
		} else if curModel != "" && key == "display_name" && v != "" {
			labels[curModel] = v
		}
	}

	if defaultModel != "" {
		if _, exists := labels[defaultModel]; !exists {
			labels[defaultModel] = defaultModel
			order = append([]string{defaultModel}, order...)
		} else if len(order) > 0 && order[0] != defaultModel {
			reordered := make([]string, 0, len(order))
			reordered = append(reordered, defaultModel)
			for _, id := range order {
				if id != defaultModel {
					reordered = append(reordered, id)
				}
			}
			order = reordered
		}
	}

	out := make([]ModelChoice, 0, len(order))
	for _, id := range order {
		lbl := labels[id]
		if lbl == "" {
			lbl = id
		}
		out = append(out, ModelChoice{
			ID:       id,
			Label:    lbl,
			IconKind: inferIconKindWithFallback(id, lbl, "kimi"),
		})
	}
	return out
}

// FetchDSHModels discovers models from a live `dsh --profile acp` probe (when
// installed) plus DeepSeek Harness's local settings.yaml and profile patch
// layers ($DSH_HOME/profiles/*/*.{yaml,yml}), merging ahead of built-in defaults.
func FetchDSHModels(ctx context.Context) ([]ModelChoice, error) {
	bin, _ := ResolveCLI("dsh")
	return fetchDSHModels(ctx, bin, "")
}

func fetchDSHModels(ctx context.Context, bin, workDir string) ([]ModelChoice, error) {
	var discovered []ModelChoice
	if bin != "" {
		if probed, err := probeACPModelsInDir(ctx, bin, buildDSHACPArgs(RunRequest{}), "dsh", workDir, nil); err == nil {
			discovered = append(discovered, probed...)
		}
	}

	dshHome := strings.TrimSpace(os.Getenv("DSH_HOME"))
	if dshHome == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			dshHome = filepath.Join(home, ".dsh")
		}
	}
	var lastErr error
	if dshHome != "" {
		if b, err := os.ReadFile(filepath.Join(dshHome, "settings.yaml")); err == nil {
			discovered = append(discovered, ParseDSHSettingsModels(b)...)
		} else {
			lastErr = err
		}
		for _, pattern := range []string{
			filepath.Join(dshHome, "profiles", "*", "*.yaml"),
			filepath.Join(dshHome, "profiles", "*", "*.yml"),
			filepath.Join(dshHome, "profiles", "*.yaml"),
			filepath.Join(dshHome, "profiles", "*.yml"),
		} {
			matches, _ := filepath.Glob(pattern)
			sort.Strings(matches)
			for _, p := range matches {
				if b, err := os.ReadFile(p); err == nil {
					discovered = append(discovered, ParseDSHSettingsModels(b)...)
				}
			}
		}
	}
	if len(discovered) == 0 {
		return nil, lastErr
	}
	return mergeModelChoices(ProviderDSH, "dsh", discovered), nil
}

// ParseDSHSettingsModels extracts `agent-default-model.model` and model list
// entries (`- id: ...` / `name: ...`) from DeepSeek Harness's `settings.yaml`.
func ParseDSHSettingsModels(raw []byte) []ModelChoice {
	if len(raw) == 0 {
		return nil
	}
	var order []string
	labels := map[string]string{}
	add := func(id, label string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if _, exists := labels[id]; !exists {
			order = append(order, id)
		}
		if strings.TrimSpace(label) != "" {
			labels[id] = strings.TrimSpace(label)
		} else if labels[id] == "" {
			labels[id] = id
		}
	}
	cleanYAMLVal := func(s string) string {
		s = strings.TrimSpace(s)
		if idx := strings.Index(s, " #"); idx >= 0 {
			s = strings.TrimSpace(s[:idx])
		}
		return strings.Trim(s, `"'`)
	}

	inDefault := false
	inModels := false
	modelsIndent := -1
	lastItemID := ""

	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		if indent == 0 {
			inDefault = strings.HasPrefix(trimmed, "agent-default-model:")
			inModels = false
			modelsIndent = -1
			lastItemID = ""
			continue
		}
		if inDefault {
			if rest, ok := strings.CutPrefix(trimmed, "model:"); ok {
				add(cleanYAMLVal(rest), "")
			}
			continue
		}
		if trimmed == "models:" {
			inModels = true
			modelsIndent = indent
			lastItemID = ""
			continue
		}
		if inModels && indent <= modelsIndent {
			inModels = false
			modelsIndent = -1
			lastItemID = ""
		}
		if !inModels {
			continue
		}
		if rest, ok := strings.CutPrefix(trimmed, "- id:"); ok {
			lastItemID = cleanYAMLVal(rest)
			add(lastItemID, "")
		} else if rest, ok := strings.CutPrefix(trimmed, "id:"); ok {
			lastItemID = cleanYAMLVal(rest)
			add(lastItemID, "")
		} else if rest, ok := strings.CutPrefix(trimmed, "name:"); ok && lastItemID != "" {
			add(lastItemID, cleanYAMLVal(rest))
		}
	}

	out := make([]ModelChoice, 0, len(order))
	for _, id := range order {
		lbl := labels[id]
		if lbl == "" {
			lbl = id
		}
		var efforts []EffortOption
		if !strings.EqualFold(id, "deepseek-chat") {
			efforts = dshEfforts()
		}
		out = append(out, ModelChoice{
			ID:       id,
			Label:    lbl,
			IconKind: inferIconKindWithFallback(id, lbl, "dsh"),
			Efforts:  efforts,
		})
	}
	return out
}

// FetchDroidModels discovers models from Droid's catalog (falling back to ACP)
// plus Factory Droid's local settings files
// (`$FACTORY_HOME` or `~/.factory`: `settings.local.json`, `settings.json`),
// merging them ahead of the built-in defaults.
func FetchDroidModels(ctx context.Context) ([]ModelChoice, error) {
	bin, _ := ResolveCLI("droid")
	return fetchDroidModels(ctx, bin, "")
}

func fetchDroidModels(ctx context.Context, bin, workDir string) ([]ModelChoice, error) {
	var discovered []ModelChoice
	if bin != "" {
		discovered, _ = probeDroidModels(ctx, bin, workDir)
		if len(discovered) == 0 {
			discovered, _ = probeACPModelsInDir(ctx, bin, buildDroidACPArgs(RunRequest{}), ProviderDroid, workDir, nil)
		}
	}

	factoryHome := strings.TrimSpace(os.Getenv("FACTORY_HOME"))
	if factoryHome == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			factoryHome = filepath.Join(home, ".factory")
		}
	}
	var lastErr error
	if factoryHome != "" {
		for _, name := range []string{"settings.local.json", "settings.json"} {
			b, err := os.ReadFile(filepath.Join(factoryHome, name))
			if err == nil {
				discovered = append(discovered, ParseDroidSettingsModels(b)...)
				lastErr = nil
			} else if lastErr == nil {
				lastErr = err
			}
		}
	}
	if len(discovered) == 0 {
		return nil, lastErr
	}
	return mergeModelChoices(ProviderDroid, "droid", discovered), nil
}

// ParseDroidSettingsModels extracts the configured default `model` and any BYOK
// `customModels` entries from Factory Droid's `settings.json` / `settings.local.json`.
// Only the CLI catalog or ACP can confirm which reasoning efforts a model supports.
func ParseDroidSettingsModels(raw []byte) []ModelChoice {
	if len(raw) == 0 {
		return nil
	}
	var doc struct {
		Model        string `json:"model"`
		CustomModels []struct {
			ID          string `json:"id"`
			Model       string `json:"model"`
			DisplayName string `json:"displayName"`
			Provider    string `json:"provider"`
		} `json:"customModels"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil
	}

	var out []ModelChoice
	seen := map[string]bool{}
	add := func(id, label, provider string) {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		label = strings.TrimSpace(label)
		if label == "" {
			label = id
		}
		icon := inferIconKindWithFallback(id+" "+provider, label, "droid")
		out = append(out, ModelChoice{
			ID:       id,
			Label:    label,
			IconKind: icon,
		})
	}
	if m := strings.TrimSpace(doc.Model); m != "" {
		add(m, m, "")
	}
	for _, cm := range doc.CustomModels {
		id := strings.TrimSpace(cm.ID)
		if id == "" {
			id = strings.TrimSpace(cm.Model)
		}
		label := strings.TrimSpace(cm.DisplayName)
		if label == "" {
			label = strings.TrimSpace(cm.Model)
		}
		add(id, label, cm.Provider)
	}
	return out
}

func mergeModelChoices(p Provider, iconKind string, parsed []ModelChoice) []ModelChoice {
	defaults := DefaultModels(p)
	out := make([]ModelChoice, 0, len(parsed)+len(defaults))
	out = append(out, ModelChoice{ID: "", Label: "Default (CLI)", IconKind: iconKind})
	seen := map[string]bool{"": true}
	for _, m := range parsed {
		if m.ID == "" || seen[m.ID] {
			continue
		}
		seen[m.ID] = true
		out = append(out, m)
	}
	for _, m := range defaults {
		if seen[m.ID] {
			continue
		}
		seen[m.ID] = true
		out = append(out, m)
	}
	return out
}

// MatchesModel checks whether (modelID, effort) selects this ModelChoice and
// returns the matching active effort level (or DefaultEffort if unspecified).
func (m ModelChoice) MatchesModel(modelID, effort string) (matched bool, activeLevel string) {
	if modelID == "" {
		return m.ID == "", ""
	}
	for _, e := range m.Efforts {
		if e.ModelID != "" && e.ModelID == modelID {
			return true, e.Level
		}
	}
	if m.ID == modelID {
		if effort != "" {
			return true, effort
		}
		return true, m.DefaultEffort
	}
	return false, ""
}
