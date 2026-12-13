package main

import (
	"fmt"
	"regexp"
	"strings"
)

// Wire contracts matching MyCode's internal/contract/plugin and internal/contract/sdui JSON ABI.

type HookRequest struct {
	Stage        string         `json:"stage"`
	ThreadID     string         `json:"thread_id,omitempty"`
	RepoID       string         `json:"repo_id,omitempty"`
	RepoName     string         `json:"repo_name,omitempty"`
	WorktreePath string         `json:"worktree_path,omitempty"`
	Branch       string         `json:"branch,omitempty"`
	BaseBranch   string         `json:"base_branch,omitempty"`
	Provider     string         `json:"provider,omitempty"`
	SessionID    string         `json:"session_id,omitempty"`
	Prompt       string         `json:"prompt,omitempty"`
	ToolName     string         `json:"tool_name,omitempty"`
	ToolCommand  string         `json:"tool_command,omitempty"`
	ToolOutput   string         `json:"tool_output,omitempty"`
	Outcome      string         `json:"outcome,omitempty"`
	Meta         map[string]any `json:"meta,omitempty"`
}

type HookDecision struct {
	Allow         bool           `json:"allow"`
	BlockCode     string         `json:"block_code,omitempty"`
	BlockReason   string         `json:"block_reason,omitempty"`
	MutatedPrompt string         `json:"mutated_prompt,omitempty"`
	Annotations   []string       `json:"annotations,omitempty"`
	Meta          map[string]any `json:"meta,omitempty"`
}

type ViewRequest struct {
	ViewID    string         `json:"view_id"`
	Kind      string         `json:"kind"`
	Route     string         `json:"route,omitempty"`
	PanelID   string         `json:"panel_id,omitempty"`
	SlotID    string         `json:"slot_id,omitempty"`
	ContextID string         `json:"context_id,omitempty"`
	Params    map[string]any `json:"params,omitempty"`
}

type UIEvent struct {
	PluginID   string         `json:"plugin_id"`
	ViewID     string         `json:"view_id"`
	ActionID   string         `json:"action_id"`
	ContextID  string         `json:"context_id,omitempty"`
	FormValues map[string]any `json:"form_values,omitempty"`
}

type UINode struct {
	ID       string         `json:"id,omitempty"`
	Kind     string         `json:"kind"`
	Props    map[string]any `json:"props,omitempty"`
	ActionID string         `json:"action_id,omitempty"`
	BindKey  string         `json:"bind_key,omitempty"`
	Tone     string         `json:"tone,omitempty"`
	Children []UINode       `json:"children,omitempty"`
}

type NodeDelta struct {
	TargetNodeID string  `json:"target_node_id"`
	Op           string  `json:"op"`
	Node         *UINode `json:"node,omitempty"`
}

type ToastMessage struct {
	Text string `json:"text"`
	Tone string `json:"tone,omitempty"`
}

type UIResponse struct {
	Root   *UINode       `json:"root,omitempty"`
	Deltas []NodeDelta   `json:"deltas,omitempty"`
	Toast  *ToastMessage `json:"toast,omitempty"`
}

// GuardConfig reflects user-configured rules from manifest config_schema.
type GuardConfig struct {
	BlockDestructive   bool
	BlockSecrets       bool
	CustomDenyPatterns []string
}

func defaultGuardConfig() GuardConfig {
	return GuardConfig{
		BlockDestructive: true,
		BlockSecrets:     true,
	}
}

func parseGuardConfig(raw map[string]any) GuardConfig {
	cfg := defaultGuardConfig()
	if raw == nil {
		return cfg
	}
	if v, ok := raw["block_destructive"].(bool); ok {
		cfg.BlockDestructive = v
	}
	if v, ok := raw["block_secrets"].(bool); ok {
		cfg.BlockSecrets = v
	}
	if s, ok := raw["custom_deny_patterns"].(string); ok && strings.TrimSpace(s) != "" {
		cfg.CustomDenyPatterns = splitPatterns(s)
	}
	return cfg
}

func splitPatterns(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '\n' || r == '\r' || r == ';'
	})
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

type guardRule struct {
	id     string
	reason string
	re     *regexp.Regexp
}

var destructiveRules = []guardRule{
	{
		id:     "rm-root",
		reason: "recursive delete targeting root, home, or wildcard workspace",
		re:     regexp.MustCompile(`(?i)\brm\s+-[a-z]*r[a-z]*f[a-z]*\s+(/($|\s|\*)|~($|/|\s)|\.($|\s))|\brm\s+-[a-z]*f[a-z]*r[a-z]*\s+(/($|\s|\*)|~($|/|\s)|\.($|\s))`),
	},
	{
		id:     "git-force-push",
		reason: "force-pushing history to a remote branch",
		re:     regexp.MustCompile(`(?i)\bgit\s+push\b[^\n]*(\s--force\b|\s-f\b|\s--force-with-lease=)`),
	},
	{
		id:     "disk-format",
		reason: "filesystem format or raw block-device write",
		re:     regexp.MustCompile(`(?i)\bmkfs(\.[a-z0-9]+)?\b|\bdd\s+if=/dev/|\>\s*/dev/sd[a-z]`),
	},
	{
		id:     "chmod-root",
		reason: "recursive 777 permission overwrite on root filesystem",
		re:     regexp.MustCompile(`(?i)\bchmod\s+-R\s+777\s+/($|\s)`),
	},
	{
		id:     "sql-drop",
		reason: "destructive SQL DROP DATABASE / DROP TABLE statement",
		re:     regexp.MustCompile(`(?i)\bdrop\s+(database|table|schema)\b`),
	},
	{
		id:     "fork-bomb",
		reason: "shell fork bomb pattern",
		re:     regexp.MustCompile(`:\(\)\s*\{\s*:\s*\|\s*:\s*&\s*\}\s*;\s*:`),
	},
}

var secretRules = []guardRule{
	{
		id:     "aws-access-key",
		reason: "AWS Access Key ID (AKIA...)",
		re:     regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	},
	{
		id:     "api-secret-token",
		reason: "API secret key token (sk-...)",
		re:     regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{20,}\b`),
	},
	{
		id:     "github-pat",
		reason: "GitHub personal access token",
		re:     regexp.MustCompile(`\b(ghp_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,})\b`),
	},
	{
		id:     "pem-private-key",
		reason: "PEM private key block",
		re:     regexp.MustCompile(`-----BEGIN\s+[A-Z0-9 ]*PRIVATE KEY-----`),
	},
}

var riskAnnotationRules = []guardRule{
	{
		id:     "sudo-escalation",
		reason: "Elevated privileges requested via sudo",
		re:     regexp.MustCompile(`(?i)(^|[;&|]\s*)sudo\s+`),
	},
	{
		id:     "pipe-to-shell",
		reason: "Remote script piped directly into shell interpreter",
		re:     regexp.MustCompile(`(?i)\b(curl|wget)\b[^\n]*\|\s*(ba)?sh\b`),
	},
	{
		id:     "git-hard-reset",
		reason: "Discards uncommitted worktree changes (git reset --hard / git clean -fd)",
		re:     regexp.MustCompile(`(?i)\bgit\s+(reset\s+--hard|clean\s+-[a-z]*f[a-z]*d)`),
	},
	{
		id:     "prod-deploy",
		reason: "External publish or infrastructure delete operation",
		re:     regexp.MustCompile(`(?i)\b(npm\s+publish|kubectl\s+delete|terraform\s+destroy)\b`),
	},
}

// EvaluateHook runs Tool Guard rules against a MyCode WorkspaceHook request.
// Safety invariant: returning Allow=true on pre_tool_use only passes Tool Guard
// and NEVER bypasses MyCode's interactive human ApprovalGate.
func EvaluateHook(req HookRequest, cfg GuardConfig) HookDecision {
	switch req.Stage {
	case "pre_tool_use":
		return evaluatePreToolUse(req, cfg)
	case "pre_prompt":
		return evaluatePrePrompt(req, cfg)
	default:
		return HookDecision{Allow: true}
	}
}

func evaluatePreToolUse(req HookRequest, cfg GuardConfig) HookDecision {
	cmd := strings.TrimSpace(req.ToolCommand)
	if cmd == "" {
		return HookDecision{Allow: true}
	}

	if cfg.BlockDestructive {
		for _, rule := range destructiveRules {
			if rule.re.MatchString(cmd) {
				return HookDecision{
					Allow:       false,
					BlockCode:   "destructive_command:" + rule.id,
					BlockReason: fmt.Sprintf("Tool Guard blocked destructive command (%s)", rule.reason),
				}
			}
		}
	}

	if cfg.BlockSecrets {
		for _, rule := range secretRules {
			if rule.re.MatchString(cmd) {
				return HookDecision{
					Allow:       false,
					BlockCode:   "secret_leak:" + rule.id,
					BlockReason: fmt.Sprintf("Tool Guard blocked credential exposure (%s)", rule.reason),
				}
			}
		}
	}

	if hit := matchCustomPattern(cmd, cfg.CustomDenyPatterns); hit != "" {
		return HookDecision{
			Allow:       false,
			BlockCode:   "custom_policy",
			BlockReason: fmt.Sprintf("Tool Guard blocked command matching custom deny rule %q", hit),
		}
	}

	var annotations []string
	for _, rule := range riskAnnotationRules {
		if rule.re.MatchString(cmd) {
			annotations = append(annotations, "[Tool Guard] "+rule.reason)
		}
	}
	return HookDecision{
		Allow:       true,
		Annotations: annotations,
	}
}

func evaluatePrePrompt(req HookRequest, cfg GuardConfig) HookDecision {
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		return HookDecision{Allow: true}
	}
	if cfg.BlockSecrets {
		for _, rule := range secretRules {
			if rule.re.MatchString(prompt) {
				return HookDecision{
					Allow:       false,
					BlockCode:   "prompt_secret_leak:" + rule.id,
					BlockReason: fmt.Sprintf("Tool Guard prevented sending sensitive credential in prompt (%s)", rule.reason),
				}
			}
		}
	}
	if hit := matchCustomPattern(prompt, cfg.CustomDenyPatterns); hit != "" {
		return HookDecision{
			Allow:       false,
			BlockCode:   "custom_policy",
			BlockReason: fmt.Sprintf("Tool Guard blocked prompt matching custom deny rule %q", hit),
		}
	}
	return HookDecision{Allow: true}
}

func matchCustomPattern(text string, patterns []string) string {
	lower := strings.ToLower(text)
	for _, pat := range patterns {
		if pat != "" && strings.Contains(lower, strings.ToLower(pat)) {
			return pat
		}
	}
	return ""
}

// RenderUIView returns the Arc SDUI tree for Tool Guard's sidebar slot, full page, or settings tab.
func RenderUIView(req ViewRequest, cfg GuardConfig) UIResponse {
	if req.Kind == "slot" || req.SlotID == "sidebar.footer.widgets" {
		statusLabel := "Tool Guard · Active"
		tone := "success"
		if !cfg.BlockDestructive && !cfg.BlockSecrets && len(cfg.CustomDenyPatterns) == 0 {
			statusLabel = "Tool Guard · Monitor"
			tone = "warning"
		}
		return UIResponse{
			Root: &UINode{
				ID:   "guard-footer-slot",
				Kind: "row",
				Props: map[string]any{
					"gap":     6,
					"justify": "between",
					"align":   "center",
				},
				Children: []UINode{
					{
						ID:   "guard-pill",
						Kind: "status_pill",
						Tone: tone,
						Props: map[string]any{
							"label": statusLabel,
						},
					},
					{
						ID:   "guard-runtime-badge",
						Kind: "badge",
						Tone: "neutral",
						Props: map[string]any{
							"label": "Wasm",
						},
					},
				},
			},
		}
	}

	activeSets := 0
	if cfg.BlockDestructive {
		activeSets++
	}
	if cfg.BlockSecrets {
		activeSets++
	}
	if len(cfg.CustomDenyPatterns) > 0 {
		activeSets++
	}

	statusRows := [][]string{
		{"Destructive Shell Guard", "pre_tool_use", boolAction(cfg.BlockDestructive, "Block (Fail-Closed)")},
		{"Credential & Secret Leak Guard", "pre_tool_use, pre_prompt", boolAction(cfg.BlockSecrets, "Block (Fail-Closed)")},
		{"Elevated Risk Annotations", "pre_tool_use", "Annotate Approval Card"},
		{"Custom Deny Patterns", "pre_tool_use, pre_prompt", fmt.Sprintf("%d rule(s)", len(cfg.CustomDenyPatterns))},
	}

	return UIResponse{
		Root: &UINode{
			ID:   "tool-guard-root",
			Kind: "column",
			Props: map[string]any{
				"gap": 14,
			},
			Children: []UINode{
				{
					ID:   "tool-guard-header",
					Kind: "row",
					Props: map[string]any{
						"justify": "between",
						"align":   "center",
						"gap":     10,
					},
					Children: []UINode{
						{
							ID:   "tool-guard-title",
							Kind: "text",
							Props: map[string]any{
								"text":   "Tool Guard Security Policy",
								"size":   15,
								"weight": "medium",
							},
						},
						{
							ID:   "tool-guard-pill",
							Kind: "status_pill",
							Tone: "success",
							Props: map[string]any{
								"label": "Fail-Closed · 32 MiB Wasm",
							},
						},
					},
				},
				{
					ID:   "tool-guard-kpis",
					Kind: "grid",
					Props: map[string]any{
						"columns": 3,
						"gap":     10,
					},
					Children: []UINode{
						{
							ID:   "kpi-sets",
							Kind: "kpi_metric",
							Tone: "accent",
							Props: map[string]any{
								"label":   "Active Rulesets",
								"value":   fmt.Sprintf("%d", activeSets),
								"caption": "Evaluated before execution",
							},
						},
						{
							ID:   "kpi-policy",
							Kind: "kpi_metric",
							Tone: "success",
							Props: map[string]any{
								"label":   "Failure Mode",
								"value":   "Fail-Closed",
								"caption": "Human approval never bypassed",
							},
						},
						{
							ID:   "kpi-sandbox",
							Kind: "kpi_metric",
							Tone: "neutral",
							Props: map[string]any{
								"label":   "Sandbox Runtime",
								"value":   "L1 Wasm",
								"caption": "Zero FS · Zero ambient env",
							},
						},
					},
				},
				{
					ID:   "tool-guard-tester-card",
					Kind: "card",
					Props: map[string]any{
						"title":    "Policy Dry-Run Simulator",
						"subtitle": "Test how Tool Guard classifies a shell command before an agent runs it.",
						"gap":      10,
					},
					Children: []UINode{
						{
							ID:      "test-command-input",
							Kind:    "input",
							BindKey: "test_command",
							Props: map[string]any{
								"label":       "Command or prompt snippet",
								"placeholder": "e.g. rm -rf / or git reset --hard",
							},
						},
						{
							ID:   "test-actions-row",
							Kind: "row",
							Props: map[string]any{
								"gap":   8,
								"align": "center",
							},
							Children: []UINode{
								{
									ID:       "test-eval-btn",
									Kind:     "button",
									ActionID: "evaluate_sample",
									Props: map[string]any{
										"label":   "Evaluate Policy",
										"variant": "primary",
									},
								},
								{
									ID:       "test-sample-danger-btn",
									Kind:     "button",
									ActionID: "sample_destructive",
									Props: map[string]any{
										"label":   "Try Destructive Sample",
										"variant": "secondary",
									},
								},
							},
						},
						{
							ID:   "test-result-box",
							Kind: "inset",
							Children: []UINode{
								{
									ID:   "test-result-text",
									Kind: "text",
									Props: map[string]any{
										"text":  "Enter a command above and click Evaluate Policy to inspect the hook decision.",
										"size":  12,
										"muted": true,
									},
								},
							},
						},
					},
				},
				{
					ID:   "tool-guard-rules-card",
					Kind: "card",
					Props: map[string]any{
						"title":    "Active Policy Matrix",
						"subtitle": "Configure toggles and custom deny tokens in Settings -> Plugins -> Tool Guard.",
						"gap":      8,
					},
					Children: []UINode{
						{
							ID:   "tool-guard-table",
							Kind: "data_table",
							Props: map[string]any{
								"columns": []string{"Policy", "Hook Stage", "Action"},
								"rows":    statusRows,
							},
						},
					},
				},
			},
		},
	}
}

func boolAction(enabled bool, activeText string) string {
	if enabled {
		return activeText
	}
	return "Disabled"
}

// HandleUIEvent evaluates dry-run test events from the Tool Guard Arc SDUI view.
func HandleUIEvent(ev UIEvent, cfg GuardConfig) UIResponse {
	var sample string
	switch ev.ActionID {
	case "sample_destructive":
		sample = "rm -rf /"
	case "evaluate_sample":
		if ev.FormValues != nil {
			sample, _ = ev.FormValues["test_command"].(string)
		}
	default:
		return UIResponse{
			Toast: &ToastMessage{Text: "Tool Guard policy is active.", Tone: "neutral"},
		}
	}

	sample = strings.TrimSpace(sample)
	if sample == "" {
		return UIResponse{
			Toast: &ToastMessage{Text: "Enter a command to evaluate.", Tone: "warning"},
		}
	}

	dec := EvaluateHook(HookRequest{
		Stage:       "pre_tool_use",
		ToolName:    "bash",
		ToolCommand: sample,
	}, cfg)

	pillLabel := "Allowed"
	pillTone := "success"
	detail := "No policy violation detected. Normal ApprovalGate policy applies."
	if !dec.Allow {
		pillLabel = "Blocked · " + dec.BlockCode
		pillTone = "danger"
		detail = dec.BlockReason
	} else if len(dec.Annotations) > 0 {
		pillLabel = "Annotated Risk"
		pillTone = "warning"
		detail = strings.Join(dec.Annotations, " | ")
	}

	resultNode := &UINode{
		ID:   "test-result-box",
		Kind: "inset",
		Children: []UINode{
			{
				ID:   "test-result-header",
				Kind: "row",
				Props: map[string]any{
					"gap":   8,
					"align": "center",
				},
				Children: []UINode{
					{
						ID:   "test-result-pill",
						Kind: "status_pill",
						Tone: pillTone,
						Props: map[string]any{
							"label": pillLabel,
						},
					},
					{
						ID:   "test-result-cmd",
						Kind: "text",
						Props: map[string]any{
							"text": sample,
							"size": 12,
							"mono": true,
						},
					},
				},
			},
			{
				ID:   "test-result-detail",
				Kind: "text",
				Tone: pillTone,
				Props: map[string]any{
					"text": detail,
					"size": 12,
				},
			},
		},
	}

	return UIResponse{
		Deltas: []NodeDelta{
			{
				TargetNodeID: "test-result-box",
				Op:           "replace",
				Node:         resultNode,
			},
		},
		Toast: &ToastMessage{
			Text: fmt.Sprintf("%s: %s", pillLabel, detail),
			Tone: pillTone,
		},
	}
}
