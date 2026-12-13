package agent

import "strings"

// PermissionMode identifies a provider-native permission / sandbox mode passed
// directly to the underlying local CLI (claude, codex, or agy).
type PermissionMode string

// Semantic cross-provider aliases (normalized per provider via NormalizePermissionMode).
const (
	ModeAuto PermissionMode = "auto"
	ModeAsk  PermissionMode = "ask"
	ModePlan PermissionMode = "plan"
)

// Pi determines tool execution policy through its own configuration and extensions.
const ModePiDefault PermissionMode = "pi-default"

const ModeMiMoCodeBuild PermissionMode = "build"

const ModeCursorAgent PermissionMode = "agent"

const ModeOhMyPiStandard PermissionMode = "default"

const (
	ModeCodeBuddyManual      PermissionMode = "default"
	ModeCodeBuddyAcceptEdits PermissionMode = "acceptEdits"
)

// Native Claude Code CLI (`claude --permission-mode <mode>`) modes.
const (
	ModeClaudeAuto        PermissionMode = "auto"
	ModeClaudeAcceptEdits PermissionMode = "acceptEdits"
	ModeClaudeManual      PermissionMode = "manual"
	ModeClaudePlan        PermissionMode = "plan"
	ModeClaudeDontAsk     PermissionMode = "dontAsk"
	ModeClaudeBypass      PermissionMode = "bypassPermissions"
)

// Native OpenAI Codex CLI (`codex` / `codex exec`) sandbox & approval modes.
const (
	ModeCodexApproveForMe   PermissionMode = "approve-for-me"
	ModeCodexWorkspaceWrite PermissionMode = "workspace-write"
	ModeCodexReadOnly       PermissionMode = "read-only"
	ModeCodexFullAccess     PermissionMode = "danger-full-access"
	ModeCodexBypass         PermissionMode = "bypass"
)

// Native Antigravity CLI (`agy --mode <mode>` / `--dangerously-skip-permissions`) modes.
const (
	ModeAgyAuto        PermissionMode = "auto"
	ModeAgyAcceptEdits PermissionMode = "accept-edits"
	ModeAgyPlan        PermissionMode = "plan"
	ModeAgyBypass      PermissionMode = "bypass"
)

// Native OpenCode CLI (`opencode acp` / `--agent <mode>` / `OPENCODE_PERMISSION`) modes.
const (
	ModeOpenCodeBuild    PermissionMode = "build"
	ModeOpenCodePlan     PermissionMode = "plan"
	ModeOpenCodeAllowAll PermissionMode = "allow-all"
)

// Native Hermes Agent CLI (`hermes acp` session modes + `HERMES_YOLO_MODE=1`) modes.
const (
	ModeHermesAcceptEdits PermissionMode = "accept_edits"
	ModeHermesDefault     PermissionMode = "default"
	ModeHermesDontAsk     PermissionMode = "dont_ask"
	ModeHermesYolo        PermissionMode = "yolo"
)

// Native ZCode CLI (`zcode --mode <mode>` / `app-server --stdio`) modes.
const (
	ModeZCodeBuild   PermissionMode = "build"
	ModeZCodeEdit    PermissionMode = "edit"
	ModeZCodePlan    PermissionMode = "plan"
	ModeZCodeGuarded PermissionMode = "guarded"
	ModeZCodeYolo    PermissionMode = "yolo"
)

// Native Kimi Code CLI (`kimi acp` / `--yolo` / `--plan` / `--auto`) modes.
// ModeKimiNeverAsk uses a distinct MyCode ID instead of "auto" so cross-provider
// ModeAuto maps safely to ModeKimiYolo (Ask When Needed) without escalating.
const (
	ModeKimiYolo     PermissionMode = "yolo"
	ModeKimiDefault  PermissionMode = "default"
	ModeKimiPlan     PermissionMode = "plan"
	ModeKimiNeverAsk PermissionMode = "full-auto"
)

// Native Factory Droid CLI (`droid exec --output-format acp` / `--auto` / `--use-spec`) modes.
const (
	ModeDroidAutoMedium PermissionMode = "auto-medium"
	ModeDroidAutoLow    PermissionMode = "auto-low"
	ModeDroidNormal     PermissionMode = "normal"
	ModeDroidSpec       PermissionMode = "spec"
	ModeDroidAutoHigh   PermissionMode = "auto-high"
)

// PermissionOption describes one selectable native permission mode for a CLI provider.
type PermissionOption struct {
	ID        PermissionMode
	FlagHint  string
	LabelKey  string
	DescKey   string
	LabelText map[string]string // Optional localized fallback for external plugins without host i18n keys
	DescText  map[string]string
	Danger    bool
}

// PermissionChoices returns the native permission / sandbox modes supported by p.
func PermissionChoices(p Provider) []PermissionOption {
	if prov, ok := DefaultRegistry().Get(p); ok && isExternalProvider(prov) {
		return prov.PermissionChoices()
	}
	return builtinPermissionChoices(p)
}

func builtinPermissionChoices(p Provider) []PermissionOption {
	switch p {
	case ProviderPi:
		return []PermissionOption{{ID: ModePiDefault, LabelKey: "perm.pi.default", DescKey: "perm.pi.defaultDesc"}}
	case ProviderCodex:
		return []PermissionOption{
			{
				ID:       ModeCodexApproveForMe,
				FlagHint: "--approve-for-me",
				LabelKey: "perm.codex.approveForMe",
				DescKey:  "perm.codex.approveForMeDesc",
			},
			{
				ID:       ModeCodexWorkspaceWrite,
				FlagHint: "-s workspace-write",
				LabelKey: "perm.codex.workspaceWrite",
				DescKey:  "perm.codex.workspaceWriteDesc",
			},
			{
				ID:       ModeCodexReadOnly,
				FlagHint: "-s read-only",
				LabelKey: "perm.codex.readOnly",
				DescKey:  "perm.codex.readOnlyDesc",
			},
			{
				ID:       ModeCodexFullAccess,
				FlagHint: "-s danger-full-access",
				LabelKey: "perm.codex.fullAccess",
				DescKey:  "perm.codex.fullAccessDesc",
				Danger:   true,
			},
			{
				ID:       ModeCodexBypass,
				FlagHint: "--yolo",
				LabelKey: "perm.codex.bypass",
				DescKey:  "perm.codex.bypassDesc",
				Danger:   true,
			},
		}
	case ProviderAntigravity:
		return []PermissionOption{
			{
				ID:       ModeAgyAuto,
				FlagHint: "--mode auto",
				LabelKey: "perm.agy.auto",
				DescKey:  "perm.agy.autoDesc",
			},
			{
				ID:       ModeAgyAcceptEdits,
				FlagHint: "--mode accept-edits",
				LabelKey: "perm.agy.acceptEdits",
				DescKey:  "perm.agy.acceptEditsDesc",
			},
			{
				ID:       ModeAgyPlan,
				FlagHint: "--mode plan",
				LabelKey: "perm.agy.plan",
				DescKey:  "perm.agy.planDesc",
			},
			{
				ID:       ModeAgyBypass,
				FlagHint: "--dangerously-skip-permissions",
				LabelKey: "perm.agy.bypass",
				DescKey:  "perm.agy.bypassDesc",
				Danger:   true,
			},
		}
	case ProviderOpenCode:
		return []PermissionOption{
			{
				ID:       ModeOpenCodeBuild,
				FlagHint: "--agent build",
				LabelKey: "perm.opencode.build",
				DescKey:  "perm.opencode.buildDesc",
			},
			{
				ID:       ModeOpenCodePlan,
				FlagHint: "--agent plan",
				LabelKey: "perm.opencode.plan",
				DescKey:  "perm.opencode.planDesc",
			},
			{
				ID:       ModeOpenCodeAllowAll,
				FlagHint: `OPENCODE_PERMISSION`,
				LabelKey: "perm.opencode.allowAll",
				DescKey:  "perm.opencode.allowAllDesc",
				Danger:   true,
			},
		}
	case ProviderMiMoCode:
		return []PermissionOption{
			{ID: ModeMiMoCodeBuild, FlagHint: "--agent build", LabelKey: "perm.opencode.build", DescKey: "perm.mimocode.buildDesc"},
			{ID: ModePlan, FlagHint: "--agent plan", LabelKey: "perm.opencode.plan", DescKey: "perm.opencode.planDesc"},
		}
	case ProviderHermes:
		return []PermissionOption{
			{
				ID:       ModeHermesAcceptEdits,
				FlagHint: "accept_edits",
				LabelKey: "perm.hermes.acceptEdits",
				DescKey:  "perm.hermes.acceptEditsDesc",
			},
			{
				ID:       ModeHermesDefault,
				FlagHint: "default",
				LabelKey: "perm.hermes.default",
				DescKey:  "perm.hermes.defaultDesc",
			},
			{
				ID:       ModeHermesDontAsk,
				FlagHint: "dont_ask",
				LabelKey: "perm.hermes.dontAsk",
				DescKey:  "perm.hermes.dontAskDesc",
			},
			{
				ID:       ModeHermesYolo,
				FlagHint: "--yolo",
				LabelKey: "perm.hermes.yolo",
				DescKey:  "perm.hermes.yoloDesc",
				Danger:   true,
			},
		}
	case ProviderZCode:
		return []PermissionOption{
			{
				ID:       ModeZCodeBuild,
				FlagHint: "--mode build",
				LabelKey: "perm.zcode.build",
				DescKey:  "perm.zcode.buildDesc",
			},
			{
				ID:       ModeZCodeEdit,
				FlagHint: "--mode edit",
				LabelKey: "perm.zcode.edit",
				DescKey:  "perm.zcode.editDesc",
			},
			{
				ID:       ModeZCodePlan,
				FlagHint: "--mode plan",
				LabelKey: "perm.zcode.plan",
				DescKey:  "perm.zcode.planDesc",
			},
			{
				ID:       ModeZCodeGuarded,
				FlagHint: "--mode guarded",
				LabelKey: "perm.zcode.guarded",
				DescKey:  "perm.zcode.guardedDesc",
			},
			{
				ID:       ModeZCodeYolo,
				FlagHint: "--mode yolo",
				LabelKey: "perm.zcode.yolo",
				DescKey:  "perm.zcode.yoloDesc",
				Danger:   true,
			},
		}
	case ProviderCopilot, ProviderQwen, ProviderKiro, ProviderCline:
		return []PermissionOption{{ID: ModeAsk, LabelKey: "model.default", DescKey: "perm.cli.defaultDesc"}}
	case ProviderCursor:
		return []PermissionOption{
			{ID: ModeCursorAgent, LabelKey: "perm.cursor.agent", DescKey: "perm.cli.defaultDesc"},
			{ID: ModeAsk, FlagHint: "--mode ask", LabelKey: "perm.cursor.ask", DescKey: "perm.cursor.askDesc"},
			{ID: ModePlan, FlagHint: "--mode plan", LabelKey: "perm.cli.plan", DescKey: "perm.cursor.planDesc"},
		}
	case ProviderGrok:
		return []PermissionOption{{ID: ModeAsk, LabelKey: "perm.grok.default", DescKey: "perm.grok.defaultDesc"}}
	case ProviderKimi:
		return []PermissionOption{
			{
				ID:       ModeKimiYolo,
				FlagHint: "--yolo",
				LabelKey: "perm.kimi.yolo",
				DescKey:  "perm.kimi.yoloDesc",
			},
			{
				ID:       ModeKimiDefault,
				FlagHint: "default",
				LabelKey: "perm.kimi.default",
				DescKey:  "perm.kimi.defaultDesc",
			},
			{
				ID:       ModeKimiPlan,
				FlagHint: "--plan",
				LabelKey: "perm.kimi.plan",
				DescKey:  "perm.kimi.planDesc",
			},
			{
				ID:       ModeKimiNeverAsk,
				FlagHint: "--auto",
				LabelKey: "perm.kimi.auto",
				DescKey:  "perm.kimi.autoDesc",
				Danger:   true,
			},
		}
	case ProviderDSH:
		return []PermissionOption{{ID: ModeAsk, LabelKey: "perm.dsh.default", DescKey: "perm.dsh.defaultDesc"}}
	case ProviderOhMyPi:
		return []PermissionOption{
			{ID: ModeAsk, LabelKey: "model.default", DescKey: "perm.cli.defaultDesc"},
			{ID: ModeOhMyPiStandard, LabelKey: "perm.ohmypi.standard", DescKey: "perm.ohmypi.standardDesc"},
			{ID: ModePlan, LabelKey: "perm.cli.plan", DescKey: "perm.ohmypi.planDesc"},
		}
	case ProviderCodeBuddy:
		return []PermissionOption{
			{ID: ModeAsk, LabelKey: "model.default", DescKey: "perm.cli.defaultDesc"},
			{ID: ModeCodeBuddyManual, FlagHint: "--permission-mode default", LabelKey: "perm.codebuddy.manual", DescKey: "perm.codebuddy.manualDesc"},
			{ID: ModeCodeBuddyAcceptEdits, FlagHint: "--permission-mode acceptEdits", LabelKey: "perm.codebuddy.acceptEdits", DescKey: "perm.codebuddy.acceptEditsDesc"},
			{ID: ModePlan, FlagHint: "--permission-mode plan", LabelKey: "perm.cli.plan", DescKey: "perm.codebuddy.planDesc"},
		}
	case ProviderDroid:
		return []PermissionOption{
			{
				ID:       ModeDroidAutoMedium,
				FlagHint: "--auto medium",
				LabelKey: "perm.droid.autoMedium",
				DescKey:  "perm.droid.autoMediumDesc",
			},
			{
				ID:       ModeDroidAutoLow,
				FlagHint: "--auto low",
				LabelKey: "perm.droid.autoLow",
				DescKey:  "perm.droid.autoLowDesc",
			},
			{
				ID:       ModeDroidNormal,
				FlagHint: "normal",
				LabelKey: "perm.droid.normal",
				DescKey:  "perm.droid.normalDesc",
			},
			{
				ID:       ModeDroidSpec,
				FlagHint: "--use-spec",
				LabelKey: "perm.droid.spec",
				DescKey:  "perm.droid.specDesc",
			},
			{
				ID:       ModeDroidAutoHigh,
				FlagHint: "--auto high",
				LabelKey: "perm.droid.autoHigh",
				DescKey:  "perm.droid.autoHighDesc",
				Danger:   true,
			},
		}
	default: // ProviderClaude
		return []PermissionOption{
			{
				ID:       ModeClaudeAuto,
				FlagHint: "--permission-mode auto",
				LabelKey: "perm.claude.auto",
				DescKey:  "perm.claude.autoDesc",
			},
			{
				ID:       ModeClaudeAcceptEdits,
				FlagHint: "--permission-mode acceptEdits",
				LabelKey: "perm.claude.acceptEdits",
				DescKey:  "perm.claude.acceptEditsDesc",
			},
			{
				ID:       ModeClaudeManual,
				FlagHint: "--permission-mode manual",
				LabelKey: "perm.claude.manual",
				DescKey:  "perm.claude.manualDesc",
			},
			{
				ID:       ModeClaudePlan,
				FlagHint: "--permission-mode plan",
				LabelKey: "perm.claude.plan",
				DescKey:  "perm.claude.planDesc",
			},
			{
				ID:       ModeClaudeDontAsk,
				FlagHint: "--permission-mode dontAsk",
				LabelKey: "perm.claude.dontAsk",
				DescKey:  "perm.claude.dontAskDesc",
			},
			{
				ID:       ModeClaudeBypass,
				FlagHint: "--permission-mode bypassPermissions",
				LabelKey: "perm.claude.bypass",
				DescKey:  "perm.claude.bypassDesc",
				Danger:   true,
			},
		}
	}
}

// DefaultPermissionMode returns the recommended default mode for provider p.
func DefaultPermissionMode(p Provider) PermissionMode {
	choices := PermissionChoices(p)
	if len(choices) > 0 {
		return choices[0].ID
	}
	return ModeAuto
}

// NormalizePermissionMode ensures mode is a valid native value for provider p,
// translating cross-provider aliases (e.g. when switching vendors on a blank tab
// or handing off a worktree) into the closest native mode.
func NormalizePermissionMode(p Provider, mode PermissionMode) PermissionMode {
	if prov, ok := DefaultRegistry().Get(p); ok && isExternalProvider(prov) {
		return prov.NormalizePermissionMode(mode)
	}
	return builtinNormalizePermissionMode(p, mode)
}

func builtinNormalizePermissionMode(p Provider, mode PermissionMode) PermissionMode {
	raw := strings.TrimSpace(string(mode))
	for _, opt := range PermissionChoices(p) {
		if strings.EqualFold(raw, string(opt.ID)) {
			return opt.ID
		}
	}
	low := strings.ToLower(raw)
	switch p {
	case ProviderPi:
		return ModePiDefault
	case ProviderCodex:
		switch low {
		case "plan", "read-only", "readonly":
			return ModeCodexReadOnly
		case "ask", "manual", "accept-edits", "acceptedits", "accept_edits", "workspace-write":
			return ModeCodexWorkspaceWrite
		case "full-access", "danger-full-access", "fullaccess":
			return ModeCodexFullAccess
		case "bypass", "bypasspermissions", "yolo", "allow-all", "allowall":
			return ModeCodexBypass
		default:
			return ModeCodexApproveForMe
		}
	case ProviderAntigravity:
		switch low {
		case "plan", "read-only", "readonly":
			return ModeAgyPlan
		case "ask", "manual", "acceptedits", "accept-edits", "accept_edits", "workspace-write":
			return ModeAgyAcceptEdits
		case "bypass", "bypasspermissions", "yolo", "allow-all", "allowall":
			return ModeAgyBypass
		default:
			return ModeAgyAuto
		}
	case ProviderOpenCode:
		switch low {
		case "plan", "read-only", "readonly":
			return ModeOpenCodePlan
		case "bypass", "bypasspermissions", "yolo", "allow-all", "allowall":
			return ModeOpenCodeAllowAll
		default:
			return ModeOpenCodeBuild
		}
	case ProviderMiMoCode:
		switch low {
		case "read-only", "readonly":
			return ModePlan
		default:
			return ModeMiMoCodeBuild
		}
	case ProviderHermes:
		switch low {
		case "ask", "manual", "plan", "read-only", "readonly", "default", "guarded":
			return ModeHermesDefault
		case "dontask", "dont_ask":
			return ModeHermesDontAsk
		case "bypass", "bypasspermissions", "yolo", "allow-all", "allowall":
			return ModeHermesYolo
		default:
			return ModeHermesAcceptEdits
		}
	case ProviderZCode:
		switch low {
		case "plan", "read-only", "readonly":
			return ModeZCodePlan
		case "edit", "accept-edits", "acceptedits", "accept_edits", "workspace-write":
			return ModeZCodeEdit
		case "ask", "manual", "default", "guarded":
			return ModeZCodeGuarded
		case "bypass", "bypasspermissions", "yolo", "allow-all", "allowall", "dontask", "dont_ask":
			return ModeZCodeYolo
		default:
			return ModeZCodeBuild
		}
	case ProviderCursor:
		if low == "read-only" || low == "readonly" {
			return ModeAsk
		}
		return ModeCursorAgent
	case ProviderGrok, ProviderDSH, ProviderCopilot, ProviderQwen, ProviderKiro, ProviderCline:
		return ModeAsk
	case ProviderOhMyPi:
		if low == "read-only" || low == "readonly" {
			return ModePlan
		}
		return ModeAsk
	case ProviderCodeBuddy:
		switch low {
		case "manual":
			return ModeCodeBuddyManual
		case "accept-edits", "accept_edits":
			return ModeCodeBuddyAcceptEdits
		default:
			return ModeAsk
		}
	case ProviderKimi:
		switch low {
		case "plan", "read-only", "readonly":
			return ModeKimiPlan
		case "ask", "manual", "default", "guarded":
			return ModeKimiDefault
		case "bypass", "bypasspermissions", "allow-all", "allowall", "dontask", "dont_ask", "never-ask", "never_ask":
			return ModeKimiNeverAsk
		default:
			return ModeKimiYolo
		}
	case ProviderDroid:
		switch low {
		case "spec", "plan", "read-only", "readonly", "use-spec":
			return ModeDroidSpec
		case "normal", "ask", "manual", "default", "guarded", "off":
			return ModeDroidNormal
		case "auto-low", "auto_low", "low", "accept-edits", "acceptedits", "accept_edits", "workspace-write", "edit":
			return ModeDroidAutoLow
		case "auto-high", "auto_high", "high", "bypass", "bypasspermissions", "yolo", "allow-all", "allowall", "dontask", "dont_ask", "full-access", "danger-full-access":
			return ModeDroidAutoHigh
		default:
			return ModeDroidAutoMedium
		}
	default: // ProviderClaude
		switch low {
		case "plan", "read-only", "readonly":
			return ModeClaudePlan
		case "ask", "manual", "default", "guarded":
			return ModeClaudeManual
		case "accept-edits", "acceptedits", "accept_edits", "workspace-write", "edit":
			return ModeClaudeAcceptEdits
		case "dontask", "dont_ask":
			return ModeClaudeDontAsk
		case "bypass", "bypasspermissions", "yolo", "allow-all", "allowall":
			return ModeClaudeBypass
		default:
			return ModeClaudeAuto
		}
	}
}

// PermissionOptionFor resolves mode for provider p and returns its full metadata.
func PermissionOptionFor(p Provider, mode PermissionMode) PermissionOption {
	norm := NormalizePermissionMode(p, mode)
	for _, opt := range PermissionChoices(p) {
		if opt.ID == norm {
			return opt
		}
	}
	return PermissionChoices(p)[0]
}

// PermissionModeFromLegacyInt maps MyCode's older 0/1/2 integer mode encoding
// into provider-native PermissionMode values when loading old preference files.
func PermissionModeFromLegacyInt(p Provider, legacy int) PermissionMode {
	switch legacy {
	case 1:
		return NormalizePermissionMode(p, ModeAsk)
	case 2:
		return NormalizePermissionMode(p, ModePlan)
	default:
		return DefaultPermissionMode(p)
	}
}
