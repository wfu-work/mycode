package main

import (
	"context"
	"strings"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

const (
	DefaultMaxBotHops        = 4
	MinRoomMembers           = 2
	MaxRoomMembers           = 6
	MaxTopicTurns            = 30
	MaxTopicTokens           = 120_000
	TopicIdleRotation        = 24 * time.Hour
	MaxRoomMessagesRetained  = 120
	MaxArchivedTopicsPerBot  = 40
	DefaultTurnWaitTimeout   = 3 * time.Minute
	kvCollection             = "agent_bots"
	kvStateKey               = "state_v2"
)

// RoomMode controls how a multi-bot group room orchestrates turns.
type RoomMode string

const (
	RoomModeMention    RoomMode = "mention"    // @mention driven routing + PASS suppression + hop guard
	RoomModeRoundtable RoomMode = "roundtable" // Parallel independent perspectives from all room members
	RoomModePipeline   RoomMode = "pipeline"   // Sequential specialist handoff in member order
)

func normalizeRoomMode(raw string) RoomMode {
	switch RoomMode(raw) {
	case RoomModeRoundtable, RoomModePipeline:
		return RoomMode(raw)
	default:
		return RoomModeMention
	}
}

func roomModeIndex(m RoomMode) int {
	switch normalizeRoomMode(string(m)) {
	case RoomModeRoundtable:
		return 1
	case RoomModePipeline:
		return 2
	default:
		return 0
	}
}

func roomModeFromIndex(idx int) RoomMode {
	switch idx {
	case 1:
		return RoomModeRoundtable
	case 2:
		return RoomModePipeline
	default:
		return RoomModeMention
	}
}

// Available underlying Agent providers selectable in Bot editor.
var selectableProviders = []string{
	"antigravity",
	"claude",
	"codex",
	"opencode",
	"kimi",
	"cursor",
	"gemini",
}

func providerIndex(provider string) int {
	for i, p := range selectableProviders {
		if p == provider {
			return i
		}
	}
	return 0
}

// TopicArchive stores a searchable condensed summary of a rotated 1-on-1 bot topic.
type TopicArchive struct {
	TopicSeq  int       `json:"topic_seq"`
	BotID     string    `json:"bot_id,omitempty"`
	BotHandle string    `json:"bot_handle,omitempty"`
	BotName   string    `json:"bot_name,omitempty"`
	Turns     int       `json:"turns"`
	EstTokens int       `json:"est_tokens"`
	Reason    string    `json:"reason"`
	Summary   string    `json:"summary"`
	Snippets  []string  `json:"snippets,omitempty"`
	ClosedAt  time.Time `json:"closed_at"`
}

// BotPersona defines a persistent specialized AI persona with independent defaults and topic history.
type BotPersona struct {
	ID             string         `json:"id"`
	Handle         string         `json:"handle"`
	Name           string         `json:"name"`
	Avatar         string         `json:"avatar,omitempty"`
	Tag            string         `json:"tag,omitempty"`
	SystemPrompt   string         `json:"system_prompt"`
	Provider       string         `json:"provider"`
	Model          string         `json:"model,omitempty"`
	WorkDir        string         `json:"work_dir,omitempty"`
	BuiltIn        bool           `json:"built_in,omitempty"`
	ActiveThreadID string         `json:"active_thread_id,omitempty"`
	TopicSeq       int            `json:"topic_seq"`
	TurnCount      int            `json:"turn_count"`
	EstTokens      int            `json:"est_tokens"`
	ActiveSnippets []string       `json:"active_snippets,omitempty"`
	ArchivedTopics []TopicArchive `json:"archived_topics,omitempty"`
	LastActiveAt   time.Time      `json:"last_active_at"`
}

// RoomMessage records one human or bot utterance inside a multi-bot group room.
type RoomMessage struct {
	ID         string    `json:"id"`
	Sender     string    `json:"sender"` // "user" or bot handle
	SenderName string    `json:"sender_name,omitempty"`
	Avatar     string    `json:"avatar,omitempty"`
	Provider   string    `json:"provider,omitempty"`
	Text       string    `json:"text"`
	Hop        int       `json:"hop"`
	Mode       RoomMode  `json:"mode,omitempty"`
	IsError    bool      `json:"is_error,omitempty"`
	Timestamp  time.Time `json:"timestamp"`
}

// GroupRoom orchestrates 2 to 6 persona bots collaborating via mention, roundtable, or pipeline modes.
type GroupRoom struct {
	ID            string        `json:"id"`
	Name          string        `json:"name"`
	Description   string        `json:"description,omitempty"`
	Mode          RoomMode      `json:"mode,omitempty"`
	WorkDir       string        `json:"work_dir,omitempty"`
	MemberIDs     []string      `json:"member_ids"`
	Messages      []RoomMessage `json:"messages"`
	PassCount     int           `json:"pass_count"`
	Running       bool          `json:"-"`
	ActiveSpeaker string        `json:"-"`
	ActiveHop     int           `json:"-"`
	LastError     string        `json:"-"`
	CreatedAt     time.Time     `json:"created_at"`
	UpdatedAt     time.Time     `json:"updated_at,omitempty"`
}

// BotsSettings holds configurable guardrails, rotation budgets, preferences, and optional remote fallback.
type BotsSettings struct {
	MaxBotHops              int      `json:"max_bot_hops"`
	DefaultRoomMode         RoomMode `json:"default_room_mode"`
	AllowPass               bool     `json:"allow_pass"`
	TurnTimeoutSec          int      `json:"turn_timeout_sec"`
	RoomHistoryLimit        int      `json:"room_history_limit"`
	NotifyOnRoomComplete    bool     `json:"notify_on_room_complete"`
	ReplyLanguage           string   `json:"reply_language"`
	OneOnOneWorkspacePolicy string   `json:"one_on_one_workspace_policy"`
	ShowInSidebar           bool     `json:"show_in_sidebar"`
	ShowRoomsInSidebar      bool     `json:"show_rooms_in_sidebar"`
	AutoRotateEnabled       bool     `json:"auto_rotate_enabled"`
	MaxTopicTurns           int      `json:"max_topic_turns"`
	MaxTopicTokens          int      `json:"max_topic_tokens"`
	TopicIdleHours          int      `json:"topic_idle_hours"`
	CarryArchiveSummary     bool     `json:"carry_archive_summary"`
	MaxRoomMessages         int      `json:"max_room_messages"`
	MaxArchivedTopics       int      `json:"max_archived_topics"`
	ServerURL               string   `json:"mycode_server_url,omitempty"`
	Token                   string   `json:"mycode_token,omitempty"`
}

func defaultBotsSettings() BotsSettings {
	return BotsSettings{
		MaxBotHops:              DefaultMaxBotHops,
		DefaultRoomMode:         RoomModeMention,
		AllowPass:               true,
		TurnTimeoutSec:          int(DefaultTurnWaitTimeout / time.Second),
		RoomHistoryLimit:        20,
		NotifyOnRoomComplete:    true,
		ReplyLanguage:           "auto",
		OneOnOneWorkspacePolicy: "active_project",
		ShowInSidebar:           true,
		ShowRoomsInSidebar:      true,
		AutoRotateEnabled:       true,
		MaxTopicTurns:           MaxTopicTurns,
		MaxTopicTokens:          MaxTopicTokens,
		TopicIdleHours:          int(TopicIdleRotation / time.Hour),
		CarryArchiveSummary:     true,
		MaxRoomMessages:         MaxRoomMessagesRetained,
		MaxArchivedTopics:       MaxArchivedTopicsPerBot,
		ServerURL:               "http://127.0.0.1:9420",
	}
}

// persistedState is stored atomically in the plugin's scoped KV bucket.
type persistedState struct {
	Version           int                 `json:"version"`
	Seq               int                 `json:"seq"`
	Settings          BotsSettings        `json:"settings"`
	Bots              []BotPersona        `json:"bots"`
	Rooms             []GroupRoom         `json:"rooms"`
	ThreadBotBindings map[string]string   `json:"thread_bot_bindings,omitempty"`
}

// UIState tracks ephemeral Workbench & Settings view selections.
type UIState struct {
	ActiveTab           int // 0=Group Rooms, 1=Personas, 2=Topic Archives
	SettingsTab         int // 0=Collaboration & Guardrails, 1=Topic Rotation, 2=Advanced Connection
	SelectedRoomID      string
	SelectedBotID       string
	CreatingBot          bool
	EditingBotID         string
	DraftBotProvider     string
	DraftBotModel        string
	BulkAgentProvider    string
	BulkAgentModel       string
	CreatingRoom         bool
	DraftRoomMembers    map[string]bool
	DraftRoomMode       RoomMode
	ManagingRoomMembers bool
	RoomInputNonce      int
	RoomInputSeed       string
	BotSearch            string
	NewBotMenuSearch     string
	DirectRoomID         string
	ArchiveBotFilter     string
	ArchiveQuery         string
	ConfirmClearArchives bool
	RemoteTestStatus     string
	RemoteTestTone       sdui.Tone
}

// RoomTemplate provides 1-click collaboration scenarios.
type RoomTemplate struct {
	ID            string
	NameZH        string
	NameEN        string
	DescZH        string
	DescEN        string
	Mode          RoomMode
	MemberHandles []string
	SamplePrompt  string
}

// BotTemplate provides 1-click specialist persona presets.
type BotTemplate struct {
	Handle       string
	Name         string
	Avatar       string
	Tag          string
	Provider     string
	Model        string
	SystemPrompt string
}

// botHostClient abstracts the reverse HostClient methods used by agent-bots
// so both live desktop sidecars and isolated unit tests share the exact path.
type botHostClient interface {
	KVGet(ctx context.Context, collection, key string) ([]byte, int64, bool, error)
	KVPut(ctx context.Context, collection, key string, value []byte, expectedVer *int64, ttlSeconds int64) (int64, error)
	WorkspaceInfo(ctx context.Context) (*sidecar.WorkspaceSnapshot, error)
	TaskDispatch(ctx context.Context, req sidecar.TaskDispatchRequest) (*sidecar.TaskDispatchResult, error)
	Notify(ctx context.Context, title, body string, tone sdui.Tone) error
}

type turnResult struct {
	reply   string
	outcome string
	err     error
}

var builtInRoomTemplates = []RoomTemplate{
	{
		ID:            "arch-council",
		NameZH:        "架构评审会",
		NameEN:        "Architecture Council",
		DescZH:        "架构师主审边界与演进，安全专家查漏，代码评审把关边界条件",
		DescEN:        "Architect designs boundaries, Security audits risks, Reviewer checks edge cases",
		Mode:          RoomModeMention,
		MemberHandles: []string{"architect", "security", "reviewer"},
		SamplePrompt:  "@architect 评审当前模块的目录边界与并发设计，需要时请联动 @security 和 @reviewer。",
	},
	{
		ID:            "code-review-squad",
		NameZH:        "圆桌代码审查",
		NameEN:        "Roundtable Code Review",
		DescZH:        "并发从正确性、安全漏洞与测试覆盖三个视角独立审查同一改动",
		DescEN:        "Parallel review from correctness, security, and QA perspectives",
		Mode:          RoomModeRoundtable,
		MemberHandles: []string{"reviewer", "security", "qa"},
		SamplePrompt:  "请各自从专业视角审查最近的改动：指出潜在竞态、安全隐患以及需要补充的单测用例。",
	},
	{
		ID:            "fullstack-pipeline",
		NameZH:        "全栈方案流水线",
		NameEN:        "Full-Stack Pipeline",
		DescZH:        "按序接力：架构设计 → 数据库建模 → 前端交互 → 测试验收",
		DescEN:        "Sequential handoff: Architecture → Database → UI/UX → QA",
		Mode:          RoomModePipeline,
		MemberHandles: []string{"architect", "dba", "frontend", "qa"},
		SamplePrompt:  "为新功能设计端到端落地方案，每位专家基于上一位结论补充本领域设计。",
	},
}

var extraBotTemplates = []BotTemplate{
	{
		Handle:       "product",
		Name:         "产品经理 (PM)",
		Avatar:       "PM",
		Tag:          "产品",
		Provider:     "claude",
		Model:        "claude-sonnet-4",
		SystemPrompt: "专注需求拆解、用户旅程、边界场景取舍与清晰验收标准（AC），避免过度工程化。",
	},
	{
		Handle:       "devops",
		Name:         "DevOps / 发布专家",
		Avatar:       "OPS",
		Tag:          "运维",
		Provider:     "codex",
		Model:        "gpt-5-codex",
		SystemPrompt: "专注 CI/CD 流水线、零停机发布、容器与构建优化、可观测性指标与故障回滚预案。",
	},
	{
		Handle:       "perf",
		Name:         "性能调优专家",
		Avatar:       "PRF",
		Tag:          "性能",
		Provider:     "antigravity",
		Model:        "gemini-4-neon",
		SystemPrompt: "专注 CPU/内存剖析、首帧延迟、锁竞争消除、缓存命中率优化与量化基准对比。",
	},
}

func personaSuggestions(handle string) []string {
	switch strings.ToLower(strings.TrimSpace(handle)) {
	case "architect":
		return []string{
			"评估当前核心模块的边界划分与解耦演进方案",
			"排查关键状态流转中的潜在竞态与一致性风险",
			"为即将开发的新功能规划清晰的数据结构与接口契约",
			"识别当前架构中的技术债并给出分阶段重构路径",
		}
	case "security":
		return []string{
			"审计当前改动涉及的权限边界、鉴权校验与输入过滤",
			"检查敏感凭证存储、日志脱敏与外网白名单控制",
			"排查并发与跨进程调用中可能存在的越权或注入面",
			"给出一份高风险项清单及最小化安全修复补丁",
		}
	case "reviewer":
		return []string{
			"对当前工作区改动执行严格的生产级代码评审",
			"重点检查错误处理吞咽、边界条件与资源泄漏问题",
			"梳理核心调用链中的隐藏耦合与可读性优化点",
			"指出缺失的关键边界测试并给出改进建议",
		}
	case "dba":
		return []string{
			"评审当前存储结构、索引选择性与并发读写性能",
			"设计向后兼容的持久化数据迁移与安全回滚方案",
			"分析高频状态写入是否存在锁竞争或磁盘 I/O 放大",
			"优化查询路径并给出可量化的性能对比指标",
		}
	case "frontend":
		return []string{
			"走查当前界面的视觉层级、留白节奏与浅深色对比度",
			"评审高频交互路径是否冗余并提出精简动线建议",
			"优化弹窗、菜单与状态切换的微动效和焦点反馈",
			"排查窄屏、长文本截断与异常空态下的布局表现",
		}
	case "qa":
		return []string{
			"为本次核心改动补充单元测试与竞态检测用例",
			"梳理高风险用户路径并设计端到端无头回归测试",
			"列出容易遗漏的极端输入、重启恢复与并发边界场景",
			"评估现有测试覆盖盲区并生成验收检查清单",
		}
	default:
		return []string{
			"结合当前项目背景帮我拆解核心任务与实施步骤",
			"审查最近的改动并指出最值得优先处理的风险",
			"给我一份可直接落地的方案对比与取舍建议",
			"检查当前实现是否符合最佳实践并补充验证项",
		}
	}
}
