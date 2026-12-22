package agent

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"mycode/internal/process"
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
				ID: "claude-opus-5-5-medium", Label: "Claude Opus 5.5", IconKind: "claude", DefaultEffort: "medium",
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
	case ProviderClaude:
		return []ModelChoice{
			{ID: "", Label: "Default (CLI)", IconKind: "claude"},
			{ID: "opus", Label: "Claude Opus", IconKind: "claude", DefaultEffort: "high", Efforts: claudeEfforts(true)},
			{ID: "sonnet", Label: "Claude Sonnet", IconKind: "claude", DefaultEffort: "medium", Efforts: claudeEfforts(true)},
			{ID: "fable", Label: "Claude Fable", IconKind: "claude", DefaultEffort: "high", Efforts: claudeEfforts(true)},
			{ID: "haiku", Label: "Claude Haiku", IconKind: "claude", DefaultEffort: "low", Efforts: standardEfforts(false)},
		}
	default:
		icon := string(p)
		if icon == "" {
			icon = "claude"
		}
		return []ModelChoice{{Label: "Default (CLI)", IconKind: icon}}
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
func readCodexModelsCache() ([]byte, error) {
	codexHome := strings.TrimSpace(os.Getenv("CODEX_HOME"))
	if codexHome == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		codexHome = filepath.Join(home, ".codex")
	}
	return os.ReadFile(filepath.Join(codexHome, "models_cache.json"))
}

func FetchCodexModels() ([]ModelChoice, error) {
	raw, err := readCodexModelsCache()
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
	SupportedSummaries      *bool         `json:"supports_reasoning_summaries"`
	DefaultSummary          string        `json:"default_reasoning_summary"`
	DefaultReasoningLevel   string        `json:"default_reasoning_level"`
	SupportedReasoningLevel []struct {
		Effort string `json:"effort"`
	} `json:"supported_reasoning_levels"`
}

// Models without cached capabilities retain the provider's own settings.
func codexSummaryEnabled(model string) bool {
	if model == "" {
		return false
	}
	raw, err := readCodexModelsCache()
	if err != nil {
		return false
	}
	var cache codexModelsCacheFile
	if json.Unmarshal(raw, &cache) != nil {
		return false
	}
	for _, m := range cache.Models {
		if m.Slug == model {
			if m.SupportedSummaries != nil {
				return *m.SupportedSummaries
			}
			// Some CLI versions advertise a default ("none" included) but no
			// explicit capability bit. Ask for the model-selected summary level
			// only when the model also advertises reasoning effort levels.
			return m.DefaultSummary != "" && len(m.SupportedReasoningLevel) > 0
		}
	}
	return false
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

// FetchAntigravityModels queries `agy models` to discover live models and
// groups effort variants into clean families with Thinking effort submenus.
func FetchAntigravityModels(ctx context.Context) ([]ModelChoice, error) {
	bin, err := ResolveCLI("agy")
	if err != nil {
		return nil, err
	}
	runCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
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
			// Some CLIs (e.g. `agy models` for Claude Opus/Sonnet) emit `-low` first;
			// prefer `medium` over `low` as the inline default tier when available.
			if strings.EqualFold(g.DefaultEffort, "low") {
				for _, opt := range g.Efforts {
					if strings.EqualFold(opt.Level, "medium") {
						g.DefaultEffort = opt.Level
						if opt.ModelID != "" {
							g.ID = opt.ModelID
						}
						break
					}
				}
			}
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
