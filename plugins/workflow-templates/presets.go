package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxWorkflowNodes   = 32
	maxParallelism     = 8
	minPriority        = -10
	maxPriority        = 10
	maxRetries         = 3
	maxTimeoutSeconds  = 86400
	maxPromptBytes     = 64 << 10
	maxCustomTemplates = 64
)

// WorkflowSpec mirrors MyCode's native internal/core/workflow.Spec JSON wire schema
// 1:1 so exported/imported templates interoperate directly with Task Orchestration,
// mycode workflow CLI, and mobile/web clients.
type WorkflowSpec struct {
	Title         string         `json:"title"`
	RepoID        string         `json:"repo_id,omitempty"`
	Priority      int            `json:"priority,omitempty"`
	Parallelism   int            `json:"parallelism,omitempty"`
	TokenBudget   int            `json:"token_budget,omitempty"`
	CostBudgetUSD float64        `json:"cost_budget_usd,omitempty"`
	Nodes         []WorkflowNode `json:"nodes"`
}

type WorkflowNode struct {
	ID             string   `json:"id"`
	Title          string   `json:"title,omitempty"`
	Provider       string   `json:"provider"`
	Model          string   `json:"model,omitempty"`
	Prompt         string   `json:"prompt"`
	DependsOn      []string `json:"depends_on,omitempty"`
	IncludeContext bool     `json:"include_context,omitempty"`
	Retries        int      `json:"retries,omitempty"`
	TimeoutSeconds int      `json:"timeout_seconds,omitempty"`
}

type TemplateVariable struct {
	Key          string `json:"key"`
	Label        string `json:"label"`
	LabelEN      string `json:"label_en,omitempty"`
	Placeholder  string `json:"placeholder,omitempty"`
	DefaultValue string `json:"default_value,omitempty"`
}

type WorkflowTemplate struct {
	ID            string             `json:"id"`
	Title         string             `json:"title"`
	TitleEN       string             `json:"title_en,omitempty"`
	Category      string             `json:"category"`
	CategoryEN    string             `json:"category_en,omitempty"`
	Description   string             `json:"description,omitempty"`
	DescriptionEN string             `json:"description_en,omitempty"`
	Spec          WorkflowSpec       `json:"spec"`
	Variables     []TemplateVariable `json:"variables,omitempty"`
	BuiltIn       bool               `json:"built_in,omitempty"`
	UpdatedAt     int64              `json:"updated_at,omitempty"`
}

type libraryPrefs struct {
	ViewMode  string          `json:"view_mode,omitempty"` // "card" | "list"
	Favorites map[string]bool `json:"favorites,omitempty"`
	UseCount  map[string]int  `json:"use_count,omitempty"`
}

type editorNodeDraft struct {
	ID             string
	Title          string
	Provider       string
	DependsOn      string
	IncludeContext bool
	Retries        string
	TimeoutSeconds string
	Prompt         string
}

type libraryUIState struct {
	viewMode    int    // 0 = card, 1 = list
	scope       string // "all", "favorites", "custom", or "cat:<category>"
	searchQuery string

	// Dedicated preview detail page
	previewID        string
	previewVarValues map[string]string
	previewVarRev    int

	// Variable fill sheet before loading into Task Orchestration
	fillTemplateID string
	fillValues     map[string]string
	fillRev        int

	// JSON import sheet
	importOpen bool
	importCat  string
	importJSON string
	importRev  int

	// Custom template multi-node editor
	editorOpen     bool
	editingID      string
	draftTitle     string
	draftCat       string
	draftDesc      string
	draftParallel  string
	draftTokenBudg string
	draftCostBudg  string
	draftNodes     []editorNodeDraft
	formRev        int

	searchRev int
	viewRev   int
}

var categoryPresets = []struct {
	zh string
	en string
}{
	{"评审", "Review"},
	{"排障", "Debug"},
	{"架构", "Architecture"},
	{"开发", "Feature"},
	{"发布", "Release"},
	{"安全", "Security"},
	{"测试", "Testing"},
	{"重构", "Refactor"},
	{"迁移", "Migration"},
	{"性能", "Performance"},
	{"导读", "Onboarding"},
	{"体验", "UX"},
	{"协作", "Sync"},
	{"文档", "Docs"},
}

var builtinTemplates = []WorkflowTemplate{
	{
		ID:            "builtin-code-review-triad",
		Title:         "多视角代码审查流水线",
		TitleEN:       "Multi-Perspective Code Review",
		Category:      "评审",
		CategoryEN:    "Review",
		Description:   "安全、架构与测试三个节点并行审查改动，最后由汇总节点整合为按严重程度排序的修复清单。",
		DescriptionEN: "Run security, architecture, and test audits in parallel, then synthesize a prioritized fix list.",
		BuiltIn:       true,
		Variables: []TemplateVariable{
			{
				Key:          "target_scope",
				Label:        "审查范围（模块 / 分支 / 近期改动）",
				LabelEN:      "Review scope (module, branch, or recent diff)",
				Placeholder:  "例如：当前工作区未提交改动 / internal/auth 模块",
				DefaultValue: "当前工作区最近改动",
			},
		},
		Spec: WorkflowSpec{
			Title:         "多视角代码审查 · {{target_scope}}",
			Parallelism:   3,
			TokenBudget:   48000,
			CostBudgetUSD: 3.0,
			Nodes: []WorkflowNode{
				{
					ID:             "security",
					Title:          "安全审计",
					Provider:       "claude",
					Prompt:         "请针对「{{target_scope}}」进行安全审计，重点检查权限校验、输入验证、注入风险、敏感凭据处理与并发竞态。按严重级别给出精确文件路径与修复建议。",
					TimeoutSeconds: 240,
				},
				{
					ID:             "architecture",
					Title:          "架构与逻辑审查",
					Provider:       "codex",
					Prompt:         "请针对「{{target_scope}}」审查业务逻辑正确性、模块职责边界、错误处理完整性与可维护性。列出关键缺陷与精简重构建议。",
					TimeoutSeconds: 240,
				},
				{
					ID:             "tests",
					Title:          "测试与边界检查",
					Provider:       "claude",
					Prompt:         "请针对「{{target_scope}}」排查遗漏的边界条件、异常分支、回归风险与缺失的单元测试用例，列出高价值测试清单。",
					TimeoutSeconds: 240,
				},
				{
					ID:             "summary",
					Title:          "汇总审查结论",
					Provider:       "claude",
					DependsOn:      []string{"security", "architecture", "tests"},
					IncludeContext: true,
					Prompt:         "请综合上游安全审计、架构审查与测试检查三份结论，去重并按 P0/P1/P2 严重级别输出统一行动清单，给出是否建议放行合并的明确判断。",
					TimeoutSeconds: 180,
				},
			},
		},
	},
	{
		ID:            "builtin-bugfix-loop",
		Title:         "Bug 根因定位与修复闭环",
		TitleEN:       "Bug Root-Cause & Fix Loop",
		Category:      "排障",
		CategoryEN:    "Debug",
		Description:   "先做根因复现与影响面排查，再推进最小修复与回归测试，最后由独立节点复核改动质量。",
		DescriptionEN: "Reproduce root cause first, apply the smallest safe fix with tests, then run an independent audit.",
		BuiltIn:       true,
		Variables: []TemplateVariable{
			{
				Key:          "bug_symptom",
				Label:        "故障现象或报错信息",
				LabelEN:      "Bug symptom or error message",
				Placeholder:  "例如：重启后未读角标归零 / 接口超时 504",
				DefaultValue: "请描述当前待排查的问题现象",
			},
		},
		Spec: WorkflowSpec{
			Title:         "Bug 定位修复闭环 · {{bug_symptom}}",
			Parallelism:   2,
			TokenBudget:   45000,
			CostBudgetUSD: 3.0,
			Nodes: []WorkflowNode{
				{
					ID:             "reproduce",
					Title:          "根因追踪",
					Provider:       "claude",
					Prompt:         "请在不修改业务代码的前提下，围绕问题「{{bug_symptom}}」梳理触发条件、精确调用链路与根本原因，并指出最小可行修复点。",
					TimeoutSeconds: 240,
				},
				{
					ID:             "edge_impact",
					Title:          "影响面分析",
					Provider:       "codex",
					Prompt:         "请围绕问题「{{bug_symptom}}」检索相关调用方、并发状态与持久层边界，列出修复时必须守护的不变量与回归测试场景。",
					TimeoutSeconds: 240,
				},
				{
					ID:             "fix_and_verify",
					Title:          "修复与回归验证",
					Provider:       "claude",
					DependsOn:      []string{"reproduce", "edge_impact"},
					IncludeContext: true,
					Prompt:         "请结合上游根因定位与影响面分析，实施影响面最小的修复方案，补齐确定性回归单元测试并运行验证，输出修复摘要与验证命令结果。",
					TimeoutSeconds: 360,
				},
			},
		},
	},
	{
		ID:            "builtin-design-review",
		Title:         "需求方案双 Agent 对审",
		TitleEN:       "Dual-Agent Design Review",
		Category:      "架构",
		CategoryEN:    "Architecture",
		Description:   "两个 Agent 并行分别输出架构取舍方案与异常验收场景，下游汇总节点产出遗漏风险与落地计划。",
		DescriptionEN: "One agent evaluates architecture trade-offs while another enumerates failure modes; a third synthesizes a plan.",
		BuiltIn:       true,
		Variables: []TemplateVariable{
			{
				Key:          "feature_topic",
				Label:        "需求或功能主题",
				LabelEN:      "Feature or design topic",
				Placeholder:  "例如：离线草稿同步与冲突合并机制",
				DefaultValue: "新功能技术方案评审",
			},
		},
		Spec: WorkflowSpec{
			Title:         "方案对审 · {{feature_topic}}",
			Parallelism:   2,
			TokenBudget:   32000,
			CostBudgetUSD: 2.5,
			Nodes: []WorkflowNode{
				{
					ID:             "design",
					Title:          "架构与取舍评审",
					Provider:       "claude",
					Prompt:         "请针对「{{feature_topic}}」设计清晰的技术方案：明确数据模型、模块边界、核心状态流转，并列出三项关键架构取舍及理由。",
					TimeoutSeconds: 240,
				},
				{
					ID:             "edge_cases",
					Title:          "异常场景与验收标准",
					Provider:       "codex",
					Prompt:         "请针对「{{feature_topic}}」列出至少五个高风险异常场景（并发、断网、重启恢复、脏数据、权限越界）及对应的可验证验收条件。",
					Retries:        1,
					TimeoutSeconds: 240,
				},
				{
					ID:             "summary",
					Title:          "综合评审与落地清单",
					Provider:       "codex",
					DependsOn:      []string{"design", "edge_cases"},
					IncludeContext: true,
					Prompt:         "请对照上游架构设计与异常场景清单，指出两者之间的遗漏冲突点，输出按优先级排序的分阶段落地任务与验收清单。",
					TimeoutSeconds: 240,
				},
			},
		},
	},
	{
		ID:            "builtin-pr-release-gate",
		Title:         "发版前全面质量巡检",
		TitleEN:       "Pre-Release Quality Gate",
		Category:      "发布",
		CategoryEN:    "Release",
		Description:   "发版或合入主干前，并行检查代码回归、构建测试与文档变更日志，汇总出具 Go / No-Go 放行结论。",
		DescriptionEN: "Parallel regression, build/test, and release-notes verification producing a Go/No-Go readiness verdict.",
		BuiltIn:       true,
		Variables: []TemplateVariable{
			{
				Key:          "release_target",
				Label:        "目标版本或 PR 名称",
				LabelEN:      "Release version or PR name",
				Placeholder:  "例如：v1.5.0 / feat/workflow-templates",
				DefaultValue: "当前待发布分支",
			},
		},
		Spec: WorkflowSpec{
			Title:         "发版质量巡检 · {{release_target}}",
			Parallelism:   3,
			TokenBudget:   48000,
			CostBudgetUSD: 3.5,
			Nodes: []WorkflowNode{
				{
					ID:             "diff_audit",
					Title:          "变更回归检查",
					Provider:       "claude",
					Prompt:         "请检查「{{release_target}}」的近期代码变更，识别破坏性改动、配置兼容性问题、遗留调试代码与潜在空指针/并发隐患。",
					TimeoutSeconds: 240,
				},
				{
					ID:             "build_tests",
					Title:          "测试与构建核验",
					Provider:       "codex",
					Prompt:         "请针对「{{release_target}}」检查核心构建、静态检查与关键单测执行状态，汇报失败项、不稳定用例与缺失覆盖点。",
					TimeoutSeconds: 300,
				},
				{
					ID:             "release_notes",
					Title:          "文档与变更日志核对",
					Provider:       "claude",
					Prompt:         "请核对「{{release_target}}」的 README、配置文档与关键用户可见改动，起草结构化的中英文版本变更说明与升级注意事项。",
					TimeoutSeconds: 180,
				},
				{
					ID:             "gate_verdict",
					Title:          "放行结论汇总",
					Provider:       "claude",
					DependsOn:      []string{"diff_audit", "build_tests", "release_notes"},
					IncludeContext: true,
					Prompt:         "请综合上游变更回归、测试构建与文档核对结果，给出明确的 Go / No-Go 放行建议、阻塞项列表与最终精简版发版摘要。",
					TimeoutSeconds: 180,
				},
			},
		},
	},
	{
		ID:            "builtin-refactor-test",
		Title:         "渐进式重构与单测护栏",
		TitleEN:       "Incremental Refactor & Test Guard",
		Category:      "重构",
		CategoryEN:    "Refactor",
		Description:   "并行完成耦合拆解分析与行为回归基线测试设计，汇总输出可分步安全提交的重构执行路线。",
		DescriptionEN: "Analyze coupling boundaries alongside baseline regression test coverage, then synthesize an incremental plan.",
		BuiltIn:       true,
		Variables: []TemplateVariable{
			{
				Key:          "module_path",
				Label:        "目标模块路径",
				LabelEN:      "Target module path",
				Placeholder:  "例如：internal/ui/chat.go 或 internal/core",
				DefaultValue: "当前核心模块",
			},
		},
		Spec: WorkflowSpec{
			Title:         "安全重构路线 · {{module_path}}",
			Parallelism:   2,
			TokenBudget:   40000,
			CostBudgetUSD: 2.5,
			Nodes: []WorkflowNode{
				{
					ID:             "coupling_audit",
					Title:          "耦合与边界拆解",
					Provider:       "claude",
					Prompt:         "请分析「{{module_path}}」的职责耦合、重复逻辑与状态依赖，提出保持外部接口稳定的渐进式拆分结构。",
					TimeoutSeconds: 240,
				},
				{
					ID:             "baseline_tests",
					Title:          "基线回归测试设计",
					Provider:       "codex",
					Prompt:         "请针对「{{module_path}}」设计重构前必须补齐的特征测试与表驱动单元测试，确保重构每一步都能快速验证行为等价。",
					TimeoutSeconds: 240,
				},
				{
					ID:             "refactor_plan",
					Title:          "分步执行计划",
					Provider:       "claude",
					DependsOn:      []string{"coupling_audit", "baseline_tests"},
					IncludeContext: true,
					Prompt:         "请融合上游拆解结构与回归测试护栏，输出 3~5 步可独立提交与回滚的重构执行清单，每步写明涉及文件、核心改动与验证命令。",
					TimeoutSeconds: 240,
				},
			},
		},
	},
	{
		ID:            "builtin-perf-audit",
		Title:         "性能瓶颈并发审计",
		TitleEN:       "Performance Bottleneck Audit",
		Category:      "性能",
		CategoryEN:    "Performance",
		Description:   "从内存分配/锁竞争与 I/O/渲染两条主线并行剖析性能热点，汇总输出按投入产出比排序的优化路线。",
		DescriptionEN: "Audit CPU/memory/locking and I/O/rendering paths in parallel, then rank optimizations by ROI.",
		BuiltIn:       true,
		Variables: []TemplateVariable{
			{
				Key:          "hotspot_area",
				Label:        "性能场景或热点模块",
				LabelEN:      "Hotspot flow or module",
				Placeholder:  "例如：长对话滚动卡顿 / 列表加载慢",
				DefaultValue: "核心高频交互链路",
			},
		},
		Spec: WorkflowSpec{
			Title:         "性能瓶颈审计 · {{hotspot_area}}",
			Parallelism:   2,
			TokenBudget:   38000,
			CostBudgetUSD: 2.5,
			Nodes: []WorkflowNode{
				{
					ID:             "cpu_mem",
					Title:          "CPU / 内存与锁审计",
					Provider:       "claude",
					Prompt:         "请分析「{{hotspot_area}}」中的高频内存分配、重复计算、锁粒度过大与 goroutine/线程调度开销，指出精确位置。",
					TimeoutSeconds: 240,
				},
				{
					ID:             "io_render",
					Title:          "I/O 与渲染链路审计",
					Provider:       "codex",
					Prompt:         "请分析「{{hotspot_area}}」中的同步磁盘/网络阻塞、多余重绘、大列表未虚拟化或缓存失效问题，评估延迟贡献。",
					TimeoutSeconds: 240,
				},
				{
					ID:             "perf_roadmap",
					Title:          "ROI 优化路线图",
					Provider:       "claude",
					DependsOn:      []string{"cpu_mem", "io_render"},
					IncludeContext: true,
					Prompt:         "请整合上游两条性能审计结果，按「收益高/风险低」优先级给出可落地的优化顺序，并为每项优化附上前后基准测试指标设计。",
					TimeoutSeconds: 180,
				},
			},
		},
	},
	{
		ID:            "builtin-cross-stack-sync",
		Title:         "跨端契约与功能对齐核查",
		TitleEN:       "Cross-Platform Contract Parity",
		Category:      "协作",
		CategoryEN:    "Sync",
		Description:   "并行核对服务端协议契约与桌面/移动端功能实现，快速定位字段遗漏、交互差异与补齐任务。",
		DescriptionEN: "Compare API/schema contracts and client implementations in parallel to pinpoint parity gaps.",
		BuiltIn:       true,
		Variables: []TemplateVariable{
			{
				Key:          "feature_scope",
				Label:        "待核对的功能模块",
				LabelEN:      "Feature area to audit",
				Placeholder:  "例如：工作流状态同步 / 通知提醒配置",
				DefaultValue: "近期跨端同步功能",
			},
		},
		Spec: WorkflowSpec{
			Title:         "跨端一致性核查 · {{feature_scope}}",
			Parallelism:   2,
			TokenBudget:   42000,
			CostBudgetUSD: 3.0,
			Nodes: []WorkflowNode{
				{
					ID:             "contract_check",
					Title:          "协议与数据模型核对",
					Provider:       "claude",
					Prompt:         "请检查「{{feature_scope}}」相关的接口定义、JSON 字段、事件类型与错误码，整理权威契约清单并标记潜在不兼容项。",
					TimeoutSeconds: 240,
				},
				{
					ID:             "client_parity",
					Title:          "多端实现与交互核对",
					Provider:       "codex",
					Prompt:         "请对照检查「{{feature_scope}}」在各端（桌面、Web 或移动端）的交互入口、文案、边界状态与降级处理差异。",
					TimeoutSeconds: 240,
				},
				{
					ID:             "sync_report",
					Title:          "差异清单与补齐计划",
					Provider:       "claude",
					DependsOn:      []string{"contract_check", "client_parity"},
					IncludeContext: true,
					Prompt:         "请汇总上游协议核对与各端交互核对结果，形成清晰的差异对照表与按端拆分的最小补齐任务清单。",
					TimeoutSeconds: 180,
				},
			},
		},
	},
	{
		ID:            "builtin-docs-pipeline",
		Title:         "技术文档提炼与校对流水线",
		TitleEN:       "Developer Docs & Examples Pipeline",
		Category:      "文档",
		CategoryEN:    "Docs",
		Description:   "并行提炼代码配置项说明与可运行示例，最后由汇总节点整合并对照源码校验准确性。",
		DescriptionEN: "Extract configuration references and runnable examples in parallel, then polish and fact-check against code.",
		BuiltIn:       true,
		Variables: []TemplateVariable{
			{
				Key:          "doc_subject",
				Label:        "文档主题或代码目录",
				LabelEN:      "Documentation subject or package path",
				Placeholder:  "例如：plugins/workflow-templates / 多 Agent 任务编排",
				DefaultValue: "当前模块开发与使用指南",
			},
		},
		Spec: WorkflowSpec{
			Title:         "文档提炼与校对 · {{doc_subject}}",
			Parallelism:   2,
			TokenBudget:   30000,
			CostBudgetUSD: 2.0,
			Nodes: []WorkflowNode{
				{
					ID:             "api_extract",
					Title:          "能力与配置项提炼",
					Provider:       "claude",
					Prompt:         "请基于源码梳理「{{doc_subject}}」的核心能力、架构职责、配置项/参数表格及限制边界，确保所有名称与实际代码一致。",
					TimeoutSeconds: 240,
				},
				{
					ID:             "examples_draft",
					Title:          "示例与排障编写",
					Provider:       "codex",
					Prompt:         "请为「{{doc_subject}}」编写最小可运行示例、典型使用路径以及常见报错与排查步骤。",
					TimeoutSeconds: 240,
				},
				{
					ID:             "docs_polish",
					Title:          "整合排版与准确性校对",
					Provider:       "claude",
					DependsOn:      []string{"api_extract", "examples_draft"},
					IncludeContext: true,
					Prompt:         "请将上游的能力配置说明与示例排障材料整合为结构清晰的 Markdown 文档，去除重复表述，确保术语统一、步骤可直接跟随执行。",
					TimeoutSeconds: 180,
				},
			},
		},
	},
	{
		ID:            "builtin-red-blue-decision",
		Title:         "红蓝对抗技术选型决策",
		TitleEN:       "Red-Team vs Blue-Team Tech Decision",
		Category:      "架构",
		CategoryEN:    "Architecture",
		Description:   "方案 A、方案 B 正方论证与红队极限挑刺三路并行，由中立仲裁节点产出客观决策矩阵与推荐路线。",
		DescriptionEN: "Advocate Option A, advocate Option B, and red-team failure modes in parallel, then synthesize a neutral decision matrix.",
		BuiltIn:       true,
		Variables: []TemplateVariable{
			{
				Key:          "decision_topic",
				Label:        "选型主题（含备选方案 A 与 B）",
				LabelEN:      "Decision topic (including Option A vs Option B)",
				Placeholder:  "例如：任务编排内置内核 vs 拆分为外置插件",
				DefaultValue: "核心技术路线方案 A 与方案 B 对比选型",
			},
		},
		Spec: WorkflowSpec{
			Title:         "红蓝对抗选型 · {{decision_topic}}",
			Parallelism:   3,
			TokenBudget:   48000,
			CostBudgetUSD: 3.0,
			Nodes: []WorkflowNode{
				{
					ID:             "option_a",
					Title:          "方案 A 正方论证",
					Provider:       "claude",
					Prompt:         "请围绕「{{decision_topic}}」站在方案 A 正方立场，结合当前代码库现状系统论证方案 A 的核心收益、工程可行性、演进弹性与成本优势，避免空泛套话。",
					TimeoutSeconds: 240,
				},
				{
					ID:             "option_b",
					Title:          "方案 B 正方论证",
					Provider:       "codex",
					Prompt:         "请围绕「{{decision_topic}}」站在方案 B 正方立场，结合当前代码库现状系统论证方案 B 的核心收益、工程可行性、长期维护优势与风险隔离能力。",
					TimeoutSeconds: 240,
				},
				{
					ID:             "red_team",
					Title:          "红队挑刺与最坏推演",
					Provider:       "claude",
					Prompt:         "请围绕「{{decision_topic}}」扮演严苛红队审查官，分别指出方案 A 与方案 B 在规模增长、故障恢复、团队维护成本与隐性耦合下的最坏失效场景。",
					TimeoutSeconds: 240,
				},
				{
					ID:             "verdict",
					Title:          "中立决策矩阵与建议",
					Provider:       "claude",
					DependsOn:      []string{"option_a", "option_b", "red_team"},
					IncludeContext: true,
					Prompt:         "请综合上游三份报告，输出结构化的对比决策矩阵（复杂度、扩展性、性能、回退成本、长期维护），给出明确推荐结论、前提假设以及反悔触发条件。",
					TimeoutSeconds: 240,
				},
			},
		},
	},
	{
		ID:            "builtin-feature-diamond",
		Title:         "菱形需求拆解与并行实现流",
		TitleEN:       "Diamond Feature Spec & Parallel Build",
		Category:      "开发",
		CategoryEN:    "Feature",
		Description:   "经典 1→2→1 菱形流水线：先冻结接口契约，再在隔离 Worktree 并行实现核心逻辑与界面交互，最后联调验收。",
		DescriptionEN: "Classic 1->2->1 diamond DAG: freeze contract first, implement core & UI in parallel worktrees, then verify end-to-end.",
		BuiltIn:       true,
		Variables: []TemplateVariable{
			{
				Key:          "feature_goal",
				Label:        "需求目标与范围",
				LabelEN:      "Feature goal and scope",
				Placeholder:  "例如：新增离线草稿自动保存与冲突恢复提示",
				DefaultValue: "新功能需求拆解与并行落地",
			},
		},
		Spec: WorkflowSpec{
			Title:         "菱形并行开发 · {{feature_goal}}",
			Parallelism:   2,
			TokenBudget:   64000,
			CostBudgetUSD: 4.5,
			Nodes: []WorkflowNode{
				{
					ID:             "contract",
					Title:          "契约与拆分定稿",
					Provider:       "claude",
					Prompt:         "请围绕「{{feature_goal}}」梳理清晰的接口数据结构、状态字段与测试验收边界，将改动明确拆分为「核心逻辑」与「界面交互」两份无文件冲突的子任务契约。",
					TimeoutSeconds: 240,
				},
				{
					ID:             "core_impl",
					Title:          "核心逻辑实现",
					Provider:       "codex",
					DependsOn:      []string{"contract"},
					IncludeContext: true,
					Prompt:         "请严格按照上游契约实施「{{feature_goal}}」的核心数据与业务逻辑改动，补齐核心单元测试并确保编译与测试全部通过。",
					TimeoutSeconds: 360,
				},
				{
					ID:             "ui_impl",
					Title:          "界面与交互实现",
					Provider:       "claude",
					DependsOn:      []string{"contract"},
					IncludeContext: true,
					Prompt:         "请严格按照上游契约实施「{{feature_goal}}」的前端/界面渲染、交互状态、多语言文案与界面回归测试，保证深浅色一致性。",
					TimeoutSeconds: 360,
				},
				{
					ID:             "integration_check",
					Title:          "联调与合并验收",
					Provider:       "claude",
					DependsOn:      []string{"core_impl", "ui_impl"},
					IncludeContext: true,
					Prompt:         "请综合上游核心逻辑与界面交互两份实现摘要，核对契约一致性、潜在合并冲突点、遗漏边界与完整端到端验证步骤，输出合并前检查清单。",
					TimeoutSeconds: 240,
				},
			},
		},
	},
	{
		ID:            "builtin-repo-onboarding",
		Title:         "陌生仓库深度上手导读",
		TitleEN:       "Repository Deep Onboarding Guide",
		Category:      "导读",
		CategoryEN:    "Onboarding",
		Description:   "三路并行拆解目录启动链路、核心数据状态流与构建测试体系，汇总产出可直接照着上手的架构地图与避坑指南。",
		DescriptionEN: "Explore entrypoints, core data/state flow, and build/test tooling in parallel, then compile a crisp onboarding map.",
		BuiltIn:       true,
		Variables: []TemplateVariable{
			{
				Key:          "repo_target",
				Label:        "目标仓库或子系统目录",
				LabelEN:      "Target repository or subsystem path",
				Placeholder:  "例如：整个仓库 / internal/pluginhost",
				DefaultValue: "当前工作区核心代码",
			},
		},
		Spec: WorkflowSpec{
			Title:         "代码库深度导读 · {{repo_target}}",
			Parallelism:   3,
			TokenBudget:   48000,
			CostBudgetUSD: 3.0,
			Nodes: []WorkflowNode{
				{
					ID:             "entrypoints",
					Title:          "目录与启动入口",
					Provider:       "claude",
					Prompt:         "请梳理「{{repo_target}}」的目录职责分层、进程启动入口、配置加载路径与核心扩展边界，列出必读的 5~8 个关键文件。",
					TimeoutSeconds: 240,
				},
				{
					ID:             "data_flow",
					Title:          "核心数据与状态流",
					Provider:       "codex",
					Prompt:         "请追踪「{{repo_target}}」最核心的业务请求链路、状态存储/持久化机制、并发模型与关键不变量。",
					TimeoutSeconds: 240,
				},
				{
					ID:             "build_test",
					Title:          "构建测试与依赖体系",
					Provider:       "claude",
					Prompt:         "请梳理「{{repo_target}}」的本地开发命令、编译打包流程、测试分层、静态检查门禁及关键第三方依赖。",
					TimeoutSeconds: 240,
				},
				{
					ID:             "onboarding_map",
					Title:          "汇总上手地图与坑点",
					Provider:       "claude",
					DependsOn:      []string{"entrypoints", "data_flow", "build_test"},
					IncludeContext: true,
					Prompt:         "请将上游三份调研汇总成一份结构紧凑的开发者上手手册：包含架构总览、推荐阅读顺序、首次改代码验证步骤与最易踩的 5 个隐藏坑点。",
					TimeoutSeconds: 240,
				},
			},
		},
	},
	{
		ID:            "builtin-oss-adaptation",
		Title:         "开源项目借鉴与融合落地",
		TitleEN:       "OSS Reference Analysis & Adaptation",
		Category:      "架构",
		CategoryEN:    "Architecture",
		Description:   "一边拆解参考项目的核心机制与设计取舍，一边盘点本项目现状与约束，汇总产出贴合本架构的融合改造计划。",
		DescriptionEN: "Dissect a reference project's design alongside your repo's constraints, then produce an idiomatic adaptation plan.",
		BuiltIn:       true,
		Variables: []TemplateVariable{
			{
				Key:          "reference_source",
				Label:        "参考项目或目标能力",
				LabelEN:      "Reference project or capability to adapt",
				Placeholder:  "例如：参考 mytoken 的卡片布局与配额交互",
				DefaultValue: "目标参考方案的核心交互与架构机制",
			},
		},
		Spec: WorkflowSpec{
			Title:         "开源借鉴落地 · {{reference_source}}",
			Parallelism:   2,
			TokenBudget:   42000,
			CostBudgetUSD: 3.0,
			Nodes: []WorkflowNode{
				{
					ID:             "ref_dissect",
					Title:          "参考方案机制拆解",
					Provider:       "claude",
					Prompt:         "请围绕「{{reference_source}}」提炼真正值得借鉴的核心机制、交互细节与背后设计原则，区分「本质亮点」与「特定环境妥协」。",
					TimeoutSeconds: 240,
				},
				{
					ID:             "local_gap",
					Title:          "本项目现状与约束分析",
					Provider:       "codex",
					Prompt:         "请盘点当前项目与「{{reference_source}}」对应的现有实现、可复用组件、架构边界与必须遵守的兼容性约束。",
					TimeoutSeconds: 240,
				},
				{
					ID:             "adapt_plan",
					Title:          "融合改造方案与排期",
					Provider:       "claude",
					DependsOn:      []string{"ref_dissect", "local_gap"},
					IncludeContext: true,
					Prompt:         "请结合上游参考拆解与本项目约束，产出不照搬、原生契合本项目风格的融合改造方案：明确保留项、舍弃项、涉及文件与分阶段实施清单。",
					TimeoutSeconds: 240,
				},
			},
		},
	},
	{
		ID:            "builtin-security-supplychain",
		Title:         "全仓安全与供应链专项体检",
		TitleEN:       "Full-Repo Security & Supply-Chain Audit",
		Category:      "安全",
		CategoryEN:    "Security",
		Description:   "发版或开源前专项体检：并行执行密钥敏感信息扫描、鉴权注入面审计与依赖权限边界核查，汇总风险分级修复方案。",
		DescriptionEN: "Pre-release deep security sweep across secrets, auth/injection surfaces, and dependency/permission boundaries.",
		BuiltIn:       true,
		Variables: []TemplateVariable{
			{
				Key:          "audit_scope",
				Label:        "体检范围（全仓或指定服务/插件）",
				LabelEN:      "Audit scope (full repo or specific services/plugins)",
				Placeholder:  "例如：全仓开源发布前体检 / internal/remote 与 plugins",
				DefaultValue: "当前仓库全部核心模块与插件",
			},
		},
		Spec: WorkflowSpec{
			Title:         "安全与供应链体检 · {{audit_scope}}",
			Parallelism:   3,
			TokenBudget:   52000,
			CostBudgetUSD: 3.5,
			Nodes: []WorkflowNode{
				{
					ID:             "secrets_scan",
					Title:          "密钥与敏感信息扫描",
					Provider:       "claude",
					Prompt:         "请扫描「{{audit_scope}}」中的硬编码 Token、私密路径、日志脱敏遗漏、配置文件权限（如 0600）与加密存储实现，列出精确位置。",
					TimeoutSeconds: 240,
				},
				{
					ID:             "auth_injection",
					Title:          "鉴权与注入面审计",
					Provider:       "codex",
					Prompt:         "请审计「{{audit_scope}}」的认证授权校验、命令/路径/SQL 注入面、SSRF/CSRF 边界与并发竞态导致的权限绕过风险。",
					TimeoutSeconds: 240,
				},
				{
					ID:             "deps_sandbox",
					Title:          "依赖与权限边界核查",
					Provider:       "claude",
					Prompt:         "请核查「{{audit_scope}}」的外部依赖清单、插件/子进程沙箱权限声明最小化原则、签名校验流程与默认监听端口暴露面。",
					TimeoutSeconds: 240,
				},
				{
					ID:             "sec_report",
					Title:          "风险分级与修复清单",
					Provider:       "claude",
					DependsOn:      []string{"secrets_scan", "auth_injection", "deps_sandbox"},
					IncludeContext: true,
					Prompt:         "请去重汇总上游三项安全审计发现，按 Critical / High / Medium / Low 分级输出修复清单、最小加固代码建议与复测方法。",
					TimeoutSeconds: 240,
				},
			},
		},
	},
	{
		ID:            "builtin-dep-migration",
		Title:         "依赖升级与框架迁移评估",
		TitleEN:       "Dependency Upgrade & Migration Plan",
		Category:      "迁移",
		CategoryEN:    "Migration",
		Description:   "并行扫描 Breaking Changes 调用点与设计兼容回滚预案，输出可分阶段零风险落地的升级迁移清单。",
		DescriptionEN: "Scan breaking API usages and design compatibility/rollback guardrails in parallel to build a safe migration plan.",
		BuiltIn:       true,
		Variables: []TemplateVariable{
			{
				Key:          "migration_target",
				Label:        "待升级依赖或目标版本",
				LabelEN:      "Dependency or framework upgrade target",
				Placeholder:  "例如：升级 Go 1.26 / 迁移 mygo 到最新 beta 版本",
				DefaultValue: "核心依赖版本升级与 API 迁移",
			},
		},
		Spec: WorkflowSpec{
			Title:         "依赖迁移评估 · {{migration_target}}",
			Parallelism:   2,
			TokenBudget:   42000,
			CostBudgetUSD: 3.0,
			Nodes: []WorkflowNode{
				{
					ID:             "breaking_scan",
					Title:          "破坏性变更调用点扫描",
					Provider:       "claude",
					Prompt:         "请针对「{{migration_target}}」扫描当前代码库中所有受影响的 API 调用、配置项、构建脚本与平台差异点，按影响面分组列出文件清单。",
					TimeoutSeconds: 240,
				},
				{
					ID:             "rollback_compat",
					Title:          "兼容层与回滚预案",
					Provider:       "codex",
					Prompt:         "请针对「{{migration_target}}」设计渐进式适配/兼容层策略、数据格式向下兼容要求、灰度验证指标及一键回滚路径。",
					TimeoutSeconds: 240,
				},
				{
					ID:             "migration_steps",
					Title:          "分阶段迁移执行清单",
					Provider:       "claude",
					DependsOn:      []string{"breaking_scan", "rollback_compat"},
					IncludeContext: true,
					Prompt:         "请整合上游影响扫描与回滚预案，输出按顺序执行的迁移 checklist（准备、改造、回归验证、清理），标注高风险步骤与验收门槛。",
					TimeoutSeconds: 240,
				},
			},
		},
	},
	{
		ID:            "builtin-test-hardening",
		Title:         "高价值测试补强与边界设计",
		TitleEN:       "High-Value Test Coverage Hardening",
		Category:      "测试",
		CategoryEN:    "Testing",
		Description:   "先盘点高危未覆盖分支并设计并发/边界用例，再集中落地确定性表驱动单元测试并跑通验证。",
		DescriptionEN: "Identify high-risk uncovered branches and concurrency edge cases in parallel, then implement deterministic table-driven tests.",
		BuiltIn:       true,
		Variables: []TemplateVariable{
			{
				Key:          "test_package",
				Label:        "目标包或核心模块路径",
				LabelEN:      "Target package or module path",
				Placeholder:  "例如：internal/core/workflow 或 internal/ui",
				DefaultValue: "当前核心业务包",
			},
		},
		Spec: WorkflowSpec{
			Title:         "测试补强 · {{test_package}}",
			Parallelism:   2,
			TokenBudget:   48000,
			CostBudgetUSD: 3.0,
			Nodes: []WorkflowNode{
				{
					ID:             "gap_audit",
					Title:          "高危未覆盖路径盘点",
					Provider:       "claude",
					Prompt:         "请审查「{{test_package}}」的现有测试与核心分支，找出真正高风险但缺少测试守护的逻辑（错误恢复、状态机转换、持久层损坏、权限边界），拒绝低价值水测试。",
					TimeoutSeconds: 240,
				},
				{
					ID:             "edge_design",
					Title:          "边界与并发用例设计",
					Provider:       "codex",
					Prompt:         "请针对「{{test_package}}」设计确定性表驱动测试用例规格：覆盖空值/超限输入、并发竞争、取消超时与重入边界，确保不依赖网络或脆弱 sleep。",
					TimeoutSeconds: 240,
				},
				{
					ID:             "write_verify",
					Title:          "落地测试并验证稳定",
					Provider:       "claude",
					DependsOn:      []string{"gap_audit", "edge_design"},
					IncludeContext: true,
					Prompt:         "请依据上游缺口清单与用例规格，为「{{test_package}}」编写精炼稳定的单元测试并运行验证（含重复执行检查无偶发失败），汇总新增用例与测试结果。",
					TimeoutSeconds: 360,
				},
			},
		},
	},
	{
		ID:            "builtin-uiux-polish",
		Title:         "UI 视觉一致性与边界态走查",
		TitleEN:       "UI Consistency & Edge-State Polish Audit",
		Category:      "体验",
		CategoryEN:    "UX",
		Description:   "并行核查深浅色视觉层级与空态/报错/小窗/键盘等交互边界，汇总输出按体验收益排序的界面打磨清单。",
		DescriptionEN: "Audit visual hierarchy/dark-mode contrast and empty/error/compact/keyboard edge states in parallel for a prioritized polish list.",
		BuiltIn:       true,
		Variables: []TemplateVariable{
			{
				Key:          "ui_surface",
				Label:        "待走查页面或组件名称",
				LabelEN:      "Target screen or UI surface",
				Placeholder:  "例如：任务编排页面 / 插件中心 / 设置界面",
				DefaultValue: "当前重点迭代界面",
			},
		},
		Spec: WorkflowSpec{
			Title:         "UI 体验走查 · {{ui_surface}}",
			Parallelism:   2,
			TokenBudget:   38000,
			CostBudgetUSD: 2.5,
			Nodes: []WorkflowNode{
				{
					ID:             "visual_audit",
					Title:          "视觉层级与深浅色走查",
					Provider:       "claude",
					Prompt:         "请检查「{{ui_surface}}」的排版层级、间距节奏、卡片圆角与描边一致性、图标对齐以及亮暗主题下的对比度与可读性问题。",
					TimeoutSeconds: 240,
				},
				{
					ID:             "edge_states",
					Title:          "空态/小窗与键盘交互核查",
					Provider:       "codex",
					Prompt:         "请检查「{{ui_surface}}」的空态引导、加载中/报错恢复、窄窗口或长文案截断、窗口拖动热区、Esc/键盘焦点以及中英文多语种溢出的边界体验。",
					TimeoutSeconds: 240,
				},
				{
					ID:             "polish_list",
					Title:          "优先级打磨清单",
					Provider:       "claude",
					DependsOn:      []string{"visual_audit", "edge_states"},
					IncludeContext: true,
					Prompt:         "请汇总上游视觉与边界交互走查结论，按「用户感知最明显 / 改动最小」排序输出具体可执行的 UI 打磨清单，附上精确文件与改进建议。",
					TimeoutSeconds: 180,
				},
			},
		},
	},
}

var placeholderRegex = regexp.MustCompile(`\{\{\s*([a-zA-Z0-9_\-\.]+)\s*\}\}`)

// extractTemplateVariables returns declared variables plus any undeclared
// {{key}} placeholders found in the workflow title or node prompts.
func extractTemplateVariables(tpl WorkflowTemplate) []TemplateVariable {
	var out []TemplateVariable
	seen := map[string]bool{}
	for _, v := range tpl.Variables {
		k := strings.TrimSpace(v.Key)
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, v)
	}
	scan := func(text string) {
		for _, m := range placeholderRegex.FindAllStringSubmatch(text, -1) {
			k := strings.TrimSpace(m[1])
			if k == "" || seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, TemplateVariable{
				Key:     k,
				Label:   k,
				LabelEN: k,
			})
		}
	}
	scan(tpl.Spec.Title)
	for _, n := range tpl.Spec.Nodes {
		scan(n.Title)
		scan(n.Prompt)
	}
	return out
}

// renderSpecWithVariables clones spec and replaces {{key}} placeholders using
// values (falling back to each variable's DefaultValue when empty).
func renderSpecWithVariables(tpl WorkflowTemplate, values map[string]string, applyDefaults bool) WorkflowSpec {
	vars := extractTemplateVariables(tpl)
	replacements := make(map[string]string, len(vars))
	for _, v := range vars {
		val := strings.TrimSpace(values[v.Key])
		if val == "" && applyDefaults {
			val = strings.TrimSpace(v.DefaultValue)
		}
		if val != "" {
			replacements[v.Key] = val
		}
	}
	replaceText := func(src string) string {
		if len(replacements) == 0 {
			return src
		}
		return placeholderRegex.ReplaceAllStringFunc(src, func(tok string) string {
			sub := placeholderRegex.FindStringSubmatch(tok)
			if len(sub) < 2 {
				return tok
			}
			if val, ok := replacements[strings.TrimSpace(sub[1])]; ok {
				return val
			}
			return tok
		})
	}

	out := tpl.Spec
	out.Title = replaceText(out.Title)
	if strings.TrimSpace(out.Title) == "" {
		out.Title = tpl.Title
	}
	out.Nodes = make([]WorkflowNode, len(tpl.Spec.Nodes))
	for i, n := range tpl.Spec.Nodes {
		cp := n
		cp.Title = replaceText(n.Title)
		cp.Prompt = replaceText(n.Prompt)
		cp.DependsOn = slices.Clone(n.DependsOn)
		out.Nodes[i] = cp
	}
	return out
}

func marshalSpecJSON(spec WorkflowSpec) (string, error) {
	raw, err := json.MarshalIndent(spec, "", "  ")
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// computePipelineLayers groups workflow nodes into topological execution stages
// (same layer = runs concurrently up to parallelism; subsequent layers depend on earlier ones).
func computePipelineLayers(nodes []WorkflowNode) [][]WorkflowNode {
	if len(nodes) == 0 {
		return nil
	}
	level := make(map[string]int, len(nodes))
	for range nodes {
		changed := false
		for _, n := range nodes {
			for _, dep := range n.DependsOn {
				if d := level[dep] + 1; d > level[n.ID] {
					level[n.ID] = d
					changed = true
				}
			}
		}
		if !changed {
			break
		}
	}
	maxLvl := 0
	for _, n := range nodes {
		if l := level[n.ID]; l > maxLvl {
			maxLvl = l
		}
	}
	layers := make([][]WorkflowNode, maxLvl+1)
	for _, n := range nodes {
		l := level[n.ID]
		layers[l] = append(layers[l], n)
	}
	return layers
}

// buildPipelinePreview renders a compact visual topology string such as:
// "安全审计 ∥ 架构审查 ∥ 测试检查 → 汇总审查结论"
func buildPipelinePreview(nodes []WorkflowNode) string {
	layers := computePipelineLayers(nodes)
	if len(layers) == 0 {
		return ""
	}
	stageParts := make([]string, 0, len(layers))
	for _, stage := range layers {
		if len(stage) == 0 {
			continue
		}
		names := make([]string, 0, len(stage))
		for _, n := range stage {
			lbl := strings.TrimSpace(n.Title)
			if lbl == "" {
				lbl = n.ID
			}
			names = append(names, lbl)
		}
		stageParts = append(stageParts, strings.Join(names, " ∥ "))
	}
	return strings.Join(stageParts, " → ")
}

func validLabel(value string, limit int) bool {
	return len(value) <= limit && utf8.ValidString(value) && strings.IndexFunc(value, unicode.IsControl) < 0
}

// validateWorkflowSpec enforces the exact same structural and DAG invariants as
// MyCode's native internal/core/workflow.Validate.
func validateWorkflowSpec(spec WorkflowSpec) error {
	if len(spec.Nodes) == 0 || len(spec.Nodes) > maxWorkflowNodes {
		return fmt.Errorf("节点数量必须在 1~%d 之间", maxWorkflowNodes)
	}
	if spec.Parallelism < 0 || spec.Parallelism > maxParallelism {
		return fmt.Errorf("并行度必须在 1~%d 之间", maxParallelism)
	}
	if spec.Priority < minPriority || spec.Priority > maxPriority {
		return fmt.Errorf("优先级必须在 %d~%d 之间", minPriority, maxPriority)
	}
	if spec.TokenBudget < 0 || spec.CostBudgetUSD < 0 || math.IsNaN(spec.CostBudgetUSD) || math.IsInf(spec.CostBudgetUSD, 0) {
		return errors.New("Token 或美元预算必须为非负有效数值")
	}
	if !validLabel(spec.Title, 512) || !validLabel(spec.RepoID, 512) || strings.TrimSpace(spec.RepoID) != spec.RepoID {
		return errors.New("工作流标题或项目 ID 包含非法字符")
	}

	index := make(map[string]int, len(spec.Nodes))
	for i, n := range spec.Nodes {
		switch {
		case n.ID == "" || strings.TrimSpace(n.ID) != n.ID || !validLabel(n.ID, 128):
			return fmt.Errorf("第 %d 个节点的 ID 不能为空或包含空白字符", i+1)
		case n.Provider == "" || strings.TrimSpace(n.Provider) != n.Provider || !validLabel(n.Provider, 128):
			return fmt.Errorf("节点 %q 必须指定 Agent Provider", n.ID)
		case !validLabel(n.Title, 512) || !validLabel(n.Model, 512):
			return fmt.Errorf("节点 %q 的标题或模型名无效", n.ID)
		case len(n.Prompt) > maxPromptBytes || strings.TrimSpace(n.Prompt) == "" || !utf8.ValidString(n.Prompt):
			return fmt.Errorf("节点 %q 的任务指令不能为空且不能超过 64 KiB", n.ID)
		case n.Retries < 0 || n.Retries > maxRetries:
			return fmt.Errorf("节点 %q 的重试次数必须在 0~%d 之间", n.ID, maxRetries)
		case n.TimeoutSeconds < 0 || n.TimeoutSeconds > maxTimeoutSeconds:
			return fmt.Errorf("节点 %q 的超时时间必须在 0~%d 秒之间", n.ID, maxTimeoutSeconds)
		}
		if _, dup := index[n.ID]; dup {
			return fmt.Errorf("节点 ID %q 重复", n.ID)
		}
		index[n.ID] = i
	}

	parents := make([][]int, len(spec.Nodes))
	for i, n := range spec.Nodes {
		seen := make([]bool, len(spec.Nodes))
		for _, dep := range n.DependsOn {
			j, ok := index[dep]
			if !ok {
				return fmt.Errorf("节点 %q 引用了不存在的前置节点 %q", n.ID, dep)
			}
			if j == i {
				return fmt.Errorf("节点 %q 不能依赖自身", n.ID)
			}
			if seen[j] {
				return fmt.Errorf("节点 %q 重复依赖了 %q", n.ID, dep)
			}
			seen[j] = true
			parents[i] = append(parents[i], j)
		}
	}

	visiting := make([]bool, len(spec.Nodes))
	visited := make([]bool, len(spec.Nodes))
	var hasCycle func(int) bool
	hasCycle = func(i int) bool {
		if visited[i] {
			return false
		}
		if visiting[i] {
			return true
		}
		visiting[i] = true
		for _, p := range parents[i] {
			if hasCycle(p) {
				return true
			}
		}
		visiting[i] = false
		visited[i] = true
		return false
	}
	for i := range spec.Nodes {
		if hasCycle(i) {
			return errors.New("节点依赖关系存在循环（必须为有向无环图 DAG）")
		}
	}
	return nil
}

func defaultEditorNodes() []editorNodeDraft {
	return []editorNodeDraft{
		{
			ID:             "step1",
			Title:          "分析与拆分",
			Provider:       "claude",
			Retries:        "0",
			TimeoutSeconds: "240",
			Prompt:         "请分析目标任务的核心问题、现状与约束条件，输出结构化发现。",
		},
		{
			ID:             "step2",
			Title:          "并行补充视角",
			Provider:       "codex",
			Retries:        "0",
			TimeoutSeconds: "240",
			Prompt:         "请从边界条件、异常场景与测试验证角度补充风险点。",
		},
		{
			ID:             "summary",
			Title:          "汇总结论",
			Provider:       "claude",
			DependsOn:      "step1, step2",
			IncludeContext: true,
			Retries:        "0",
			TimeoutSeconds: "180",
			Prompt:         "请结合上游两个节点的最终回复，整理优先级明确的行动清单。",
		},
	}
}
