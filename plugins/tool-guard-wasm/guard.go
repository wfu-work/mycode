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
	Text     string            `json:"text"`
	TextI18n map[string]string `json:"text_i18n,omitempty"`
	Tone     string            `json:"tone,omitempty"`
}

func bi(zh, en string) map[string]string {
	return map[string]string{
		"zh-Hans": zh,
		"en":      en,
	}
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
		statusLabel := bi("安全守卫 · 保护中", "Tool Guard · Active")
		tone := "success"
		if !cfg.BlockDestructive && !cfg.BlockSecrets && len(cfg.CustomDenyPatterns) == 0 {
			statusLabel = bi("安全守卫 · 仅监控", "Tool Guard · Monitor")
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

	ruleBadge := func(enabled bool, zh, en string) map[string]any {
		if enabled {
			return map[string]any{"text": bi(zh, en), "badge": true, "tone": "danger"}
		}
		return map[string]any{"text": bi("已关闭", "Disabled"), "badge": true, "tone": "neutral"}
	}
	customTone := "neutral"
	if len(cfg.CustomDenyPatterns) > 0 {
		customTone = "accent"
	}

	statusRows := [][]any{
		{
			map[string]any{"text": bi("破坏性命令拦截", "Destructive Shell Guard"), "weight": "medium"},
			map[string]any{"text": "pre_tool_use", "mono": true, "muted": true},
			ruleBadge(cfg.BlockDestructive, "拦截 (Fail-Closed)", "Block (Fail-Closed)"),
		},
		{
			map[string]any{"text": bi("凭据与密钥防泄漏", "Credential & Secret Leak Guard"), "weight": "medium"},
			map[string]any{"text": "pre_tool_use, pre_prompt", "mono": true, "muted": true},
			ruleBadge(cfg.BlockSecrets, "拦截 (Fail-Closed)", "Block (Fail-Closed)"),
		},
		{
			map[string]any{"text": bi("高风险操作审批批注", "Elevated Risk Annotations"), "weight": "medium"},
			map[string]any{"text": "pre_tool_use", "mono": true, "muted": true},
			map[string]any{"text": bi("标记审批卡片", "Annotate Approval Card"), "badge": true, "tone": "warning"},
		},
		{
			map[string]any{"text": bi("自定义拒绝规则", "Custom Deny Patterns"), "weight": "medium"},
			map[string]any{"text": "pre_tool_use, pre_prompt", "mono": true, "muted": true},
			map[string]any{"text": bi(fmt.Sprintf("%d 条规则", len(cfg.CustomDenyPatterns)), fmt.Sprintf("%d rule(s)", len(cfg.CustomDenyPatterns))), "badge": true, "tone": customTone},
		},
	}

	var children []UINode
	if req.Kind != "settings" {
		children = append(children, UINode{
			ID:   "tool-guard-header",
			Kind: "row",
			Props: map[string]any{
				"justify": "between",
				"align":   "center",
				"gap":     12,
				"wrap":    true,
			},
			Children: []UINode{
				{
					ID:   "tool-guard-titles",
					Kind: "column",
					Props: map[string]any{
						"grow": true,
						"gap":  3,
					},
					Children: []UINode{
						{
							ID:   "tool-guard-title",
							Kind: "text",
							Props: map[string]any{
								"text":   bi("安全守卫策略中心", "Tool Guard Security Policy"),
								"size":   18,
								"weight": "semibold",
							},
						},
						{
							ID:   "tool-guard-sub",
							Kind: "text",
							Props: map[string]any{
								"text":  bi("运行于 L1 Wasm 零权限沙箱中，在命令与提示词执行前强制拦截高危破坏与密钥泄漏", "Runs inside an isolated L1 Wasm sandbox to block destructive commands and secret leaks pre-execution"),
								"size":  12,
								"muted": true,
							},
						},
					},
				},
				{
					ID:   "tool-guard-pill",
					Kind: "status_pill",
					Tone: "success",
					Props: map[string]any{
						"label": bi("Fail-Closed · 32 MiB Wasm", "Fail-Closed · 32 MiB Wasm"),
					},
				},
			},
		})
	}
	children = append(children,
		UINode{
			ID:   "tool-guard-kpis",
			Kind: "grid",
			Props: map[string]any{
				"columns": 3,
				"gap":     12,
			},
			Children: []UINode{
				{
					ID:   "kpi-sets",
					Kind: "kpi_metric",
					Tone: "accent",
					Props: map[string]any{
						"label":   bi("已启用规则集", "Active Rulesets"),
						"value":   fmt.Sprintf("%d", activeSets),
						"caption": bi("每次调用执行前即时评估", "Evaluated before execution"),
					},
				},
				{
					ID:   "kpi-policy",
					Kind: "kpi_metric",
					Tone: "success",
					Props: map[string]any{
						"label":   bi("故障安全模式", "Failure Mode"),
						"value":   "Fail-Closed",
						"caption": bi("绝不绕过人工审批闸门", "Human approval never bypassed"),
					},
				},
				{
					ID:   "kpi-sandbox",
					Kind: "kpi_metric",
					Tone: "neutral",
					Props: map[string]any{
						"label":   bi("隔离沙箱运行时", "Sandbox Runtime"),
						"value":   "L1 Wasm",
						"caption": bi("零文件系统 · 零环境变量泄露", "Zero FS · Zero ambient env"),
					},
				},
			},
		},
		UINode{
			ID:   "tool-guard-tester-card",
			Kind: "card",
			Props: map[string]any{
				"title":    bi("策略预演模拟器", "Policy Dry-Run Simulator"),
				"subtitle": bi("在 Agent 实际执行前，输入任意 Shell 命令或提示词片段测试守卫拦截结果", "Test how Tool Guard classifies a shell command before an agent runs it."),
				"gap":      10,
			},
			Children: []UINode{
				{
					ID:      "test-command-input",
					Kind:    "input",
					BindKey: "test_command",
					Props: map[string]any{
						"label":       bi("待测命令或提示词片段", "Command or prompt snippet"),
						"placeholder": bi("例如：rm -rf / 或 git reset --hard", "e.g. rm -rf / or git reset --hard"),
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
								"label":   bi("评估策略", "Evaluate Policy"),
								"variant": "primary",
							},
						},
						{
							ID:       "test-sample-danger-btn",
							Kind:     "button",
							ActionID: "sample_destructive",
							Props: map[string]any{
								"label":   bi("试测高危样例", "Try Destructive Sample"),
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
								"text":  bi("在上方输入命令后点击「评估策略」即可查看钩子决策结果。", "Enter a command above and click Evaluate Policy to inspect the hook decision."),
								"size":  12,
								"muted": true,
							},
						},
					},
				},
			},
		},
		UINode{
			ID:   "tool-guard-rules-card",
			Kind: "card",
			Props: map[string]any{
				"title":      bi("当前生效策略矩阵", "Active Policy Matrix"),
				"subtitle":   bi("在下方「参数配置与加密凭证」中可随时开关各项规则或添加自定义拒绝词", "Configure toggles and custom deny tokens in Configuration & Secrets below."),
				"badge":      fmt.Sprintf("%d", activeSets),
				"badge_tone": "accent",
				"gap":        8,
			},
			Children: []UINode{
				{
					ID:   "tool-guard-table",
					Kind: "data_table",
					Props: map[string]any{
						"columns":        []any{bi("策略规则", "Policy"), bi("触发阶段", "Hook Stage"), bi("处置动作", "Action")},
						"rows":           statusRows,
						"column_weights": []float64{1.4, 1.1, 1.0},
						"column_aligns":  []string{"left", "left", "right"},
					},
				},
			},
		},
	)
	return UIResponse{
		Root: &UINode{
			ID:   "tool-guard-root",
			Kind: "column",
			Props: map[string]any{
				"gap": 16,
			},
			Children: children,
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
			Toast: &ToastMessage{
				Text:     "Tool Guard policy is active.",
				TextI18n: bi("安全守卫策略运行中。", "Tool Guard policy is active."),
				Tone:     "neutral",
			},
		}
	}

	sample = strings.TrimSpace(sample)
	if sample == "" {
		return UIResponse{
			Toast: &ToastMessage{
				Text:     "Enter a command to evaluate.",
				TextI18n: bi("请先输入待评估的命令。", "Enter a command to evaluate."),
				Tone:     "warning",
			},
		}
	}

	dec := EvaluateHook(HookRequest{
		Stage:       "pre_tool_use",
		ToolName:    "bash",
		ToolCommand: sample,
	}, cfg)

	pillLabel := bi("已放行", "Allowed")
	pillTextEN := "Allowed"
	pillTextZH := "已放行"
	pillTone := "success"
	var detail any = bi("未检测到策略违规，将按常规人工审批策略继续执行。", "No policy violation detected. Normal ApprovalGate policy applies.")
	detailEN := "No policy violation detected. Normal ApprovalGate policy applies."
	detailZH := "未检测到策略违规，将按常规人工审批策略继续执行。"
	if !dec.Allow {
		pillTextEN = "Blocked · " + dec.BlockCode
		pillTextZH = "已拦截 · " + dec.BlockCode
		pillLabel = bi(pillTextZH, pillTextEN)
		pillTone = "danger"
		detail = dec.BlockReason
		detailEN = dec.BlockReason
		detailZH = dec.BlockReason
	} else if len(dec.Annotations) > 0 {
		pillTextEN = "Annotated Risk"
		pillTextZH = "风险批注"
		pillLabel = bi(pillTextZH, pillTextEN)
		pillTone = "warning"
		detail = strings.Join(dec.Annotations, " | ")
		detailEN = strings.Join(dec.Annotations, " | ")
		detailZH = detailEN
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
			Text:     fmt.Sprintf("%s: %s", pillTextEN, detailEN),
			TextI18n: bi(fmt.Sprintf("%s：%s", pillTextZH, detailZH), fmt.Sprintf("%s: %s", pillTextEN, detailEN)),
			Tone:     pillTone,
		},
	}
}
