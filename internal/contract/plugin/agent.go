package plugin

import (
	"errors"
	"fmt"
	"strings"

	"mycode/internal/contract/sdui"
)

// AgentCapabilities declares optional protocol features supported by an AgentProvider.
type AgentCapabilities struct {
	SupportsResume      bool `json:"supports_resume,omitempty"`
	SupportsFork        bool `json:"supports_fork,omitempty"`
	SupportsSteer       bool `json:"supports_steer,omitempty"`
	SupportsInteractive bool `json:"supports_interactive,omitempty"`
	SupportsGoals       bool `json:"supports_goals,omitempty"`
	SupportsTasks       bool `json:"supports_tasks,omitempty"`
	SupportsQuota       bool `json:"supports_quota,omitempty"`
	SupportsSlashCmds   bool `json:"supports_slash_cmds,omitempty"`
	SupportsWebSearch   bool `json:"supports_web_search,omitempty"`
	SupportsAddDirs     bool `json:"supports_add_dirs,omitempty"`
}

// EffortOptionSpec describes one selectable reasoning effort tier.
type EffortOptionSpec struct {
	Level   string `json:"level"`
	Label   string `json:"label"`
	ModelID string `json:"model_id,omitempty"`
}

// ModelChoiceSpec describes one default or discovered LLM model choice for an agent.
type ModelChoiceSpec struct {
	ID              string             `json:"id"`
	Label           string             `json:"label"`
	TokenMultiplier float64            `json:"token_multiplier,omitempty"`
	IconKind        string             `json:"icon_kind,omitempty"`
	DefaultEffort   string             `json:"default_effort,omitempty"`
	Efforts         []EffortOptionSpec `json:"efforts,omitempty"`
}

// PermissionChoiceSpec describes one selectable native permission/sandbox mode.
type PermissionChoiceSpec struct {
	ID          string             `json:"id"`
	FlagHint    string             `json:"flag_hint,omitempty"`
	Label       sdui.LocalizedText `json:"label,omitempty"`
	Description sdui.LocalizedText `json:"description,omitempty"`
	LabelKey    string             `json:"label_key,omitempty"` // Optional host i18n key for Core built-ins
	DescKey     string             `json:"desc_key,omitempty"`
	Danger      bool               `json:"danger,omitempty"`
}

// WindowsNPMEntry lets the host invoke a Node/Bun entrypoint directly on Windows
// instead of passing arguments through cmd.exe .cmd/.bat wrappers.
type WindowsNPMEntry struct {
	Runtime string `json:"runtime"` // "node" | "bun"
	Package string `json:"package"` // e.g. "@github/copilot"
	Entry   string `json:"entry"`   // e.g. "npm-loader.js"
}

// ACPSpec declaratively configures MyCode's built-in ACP engine for zero-binary
// `acp_spec` coding agent plugins.
type ACPSpec struct {
	Args            []string            `json:"args"`
	Label           string              `json:"label,omitempty"`
	ExtraEnv        []string            `json:"extra_env,omitempty"`
	ModeEnv         map[string][]string `json:"mode_env,omitempty"` // normalized mode ID -> extra env KEY=VAL entries
	SendAddDirs     bool                `json:"send_add_dirs,omitempty"`
	AuthMethod      string              `json:"auth_method,omitempty"`
	ModePerTurn     bool                `json:"mode_per_turn,omitempty"`
	DefaultModeID   string              `json:"default_mode_id,omitempty"`
	ModeMap         map[string]string   `json:"mode_map,omitempty"` // canonical ("auto","ask","plan") -> native mode ID
	WindowsNPMEntry *WindowsNPMEntry    `json:"windows_npm_entry,omitempty"`
}

// InteractiveFlagSpec describes how to launch a CLI agent in interactive TUI mode inside libghostty-vt.
type InteractiveFlagSpec struct {
	BaseArgs       []string            `json:"base_args,omitempty"`
	ResumeFlag     string              `json:"resume_flag,omitempty"`     // e.g. "--resume", "--resume-id", "--id"
	ModelFlag      string              `json:"model_flag,omitempty"`      // e.g. "--model", "-m"
	EffortFlag     string              `json:"effort_flag,omitempty"`     // e.g. "--effort"
	EffortInModel  string              `json:"effort_in_model,omitempty"` // e.g. ":" to produce "model:effort"
	AddDirFlag     string              `json:"add_dir_flag,omitempty"`    // e.g. "--add-dir"
	ModeFlag       string              `json:"mode_flag,omitempty"`       // e.g. "--mode", "--permission-mode"
	ModeArgs       map[string][]string `json:"mode_args,omitempty"`       // normalized mode ID -> custom argv flags
	ModeEnv        map[string][]string `json:"mode_env,omitempty"`        // normalized mode ID -> extra env entries
	SkipModeValues []string            `json:"skip_mode_values,omitempty"`
	ExtraEnv       []string            `json:"extra_env,omitempty"`
}

// InstallRecipe declares non-interactive local CLI install strategies per OS.
type InstallRecipe struct {
	PosixScript   string   `json:"posix_script,omitempty"`
	PosixShell    string   `json:"posix_shell,omitempty"` // "bash" | "sh"
	PosixEnv      []string `json:"posix_env,omitempty"`
	PosixDisplay  string   `json:"posix_display,omitempty"`
	WindowsScript string   `json:"windows_script,omitempty"`
	WindowsEnv    []string `json:"windows_env,omitempty"`
	NPMPkg        string   `json:"npm_pkg,omitempty"`
	PreferBun     bool     `json:"prefer_bun,omitempty"`
	BrewFormula   string   `json:"brew_formula,omitempty"`
	BrewCask      string   `json:"brew_cask,omitempty"`
}

// UpdateRecipe declares how CLIUpdater checks latest upstream versions.
type UpdateRecipe struct {
	VersionArgs []string `json:"version_args,omitempty"` // default ["--version"]
	NPMPkg      string   `json:"npm_pkg,omitempty"`
	GitHubRepo  string   `json:"github_repo,omitempty"`
	LatestURL   string   `json:"latest_url,omitempty"`
	ReleaseURL  string   `json:"release_url,omitempty"`
}

// AuthProbeSpec declares fast, offline local credential indicators (env vars & files).
type AuthProbeSpec struct {
	EnvKeys []string `json:"env_keys,omitempty"`
	Files   []string `json:"files,omitempty"` // "~/" expanded to user home dir
}

// AgentManifestSpec describes a Coding Agent contributed by an `agent.provider` plugin.
type AgentManifestSpec struct {
	ProviderID      string                 `json:"provider_id"`
	DisplayName     string                 `json:"display_name"`
	Label           string                 `json:"label,omitempty"`
	Description     sdui.LocalizedText     `json:"description,omitempty"`
	Binary          string                 `json:"binary"`
	SortOrder       int                    `json:"sort_order,omitempty"`
	BrandSVGFile    string                 `json:"brand_svg_file,omitempty"` // Relative path inside .mcpkg
	BrandSVG        string                 `json:"brand_svg,omitempty"`      // Optional inline SVG
	BrandMonochrome bool                   `json:"brand_monochrome,omitempty"`
	Capabilities    AgentCapabilities      `json:"capabilities,omitempty"`
	DefaultModels   []ModelChoiceSpec      `json:"default_models,omitempty"`
	Permissions     []PermissionChoiceSpec `json:"permissions,omitempty"`
	ACP             *ACPSpec               `json:"acp,omitempty"`
	Interactive     *InteractiveFlagSpec   `json:"interactive,omitempty"`
	Install         *InstallRecipe         `json:"install,omitempty"`
	Update          *UpdateRecipe          `json:"update,omitempty"`
	AuthProbe       *AuthProbeSpec         `json:"auth_probe,omitempty"`
}

// ValidateAgentSpec verifies required fields on an AgentManifestSpec.
func ValidateAgentSpec(spec AgentManifestSpec, requireACP bool) error {
	pid := strings.TrimSpace(spec.ProviderID)
	if pid == "" {
		return errors.New("agent.provider_id is required")
	}
	if strings.ContainsAny(pid, `/\ `) || strings.Contains(pid, "..") {
		return fmt.Errorf("agent.provider_id %q contains invalid characters", pid)
	}
	if strings.TrimSpace(spec.Binary) == "" {
		return fmt.Errorf("agent %q binary is required", pid)
	}
	if requireACP {
		if spec.ACP == nil || len(spec.ACP.Args) == 0 {
			return fmt.Errorf("agent %q requires acp.args for acp_spec runtime", pid)
		}
	}
	return nil
}

// QuotaWindow represents one rolling quota window (e.g. 5h or 7d limit) reported by a provider.
type QuotaWindow struct {
	Label          string  `json:"label"`
	UsedPercent    float64 `json:"used_percent"`
	ResetAtRFC3339 string  `json:"reset_at,omitempty"`
	Detail         string  `json:"detail,omitempty"`
}

// QuotaSnapshot is a normalized subscription/balance telemetry payload from an AgentProvider.
type QuotaSnapshot struct {
	ProviderID  string        `json:"provider_id"`
	Plan        string        `json:"plan,omitempty"`
	BalanceText string        `json:"balance_text,omitempty"`
	Windows     []QuotaWindow `json:"windows,omitempty"`
	Error       string        `json:"error,omitempty"`
}
