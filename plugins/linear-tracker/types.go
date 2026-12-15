package main

import (
	"strings"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
)

type sourceKind string

const (
	sourceLinear sourceKind = "linear"
	sourceGitHub sourceKind = "github"
	sourceGitLab sourceKind = "gitlab"
	sourceLocal  sourceKind = "local"
)

type sourceMeta struct {
	ID                sourceKind
	NameZH            string
	NameEN            string
	TaglineZH         string
	TaglineEN         string
	Icon              string
	Host              string
	DescZH            string
	DescEN            string
	TargetLabelZH     string
	TargetLabelEN     string
	TargetPlaceholder string
	TargetHelpZH      string
	TargetHelpEN      string
	TokenOptional     bool
	TokenLabelZH      string
	TokenLabelEN      string
	TokenPlaceholder  string
	GuideTitleZH      string
	GuideTitleEN      string
	GuideStepsZH      []string
	GuideStepsEN      []string
}

var allSources = []sourceMeta{
	{
		ID:                sourceLinear,
		NameZH:            "Linear",
		NameEN:            "Linear",
		TaglineZH:         "GraphQL · @issue",
		TaglineEN:         "GraphQL · @issue",
		Icon:              "tracker_linear",
		Host:              "api.linear.app",
		DescZH:            "通过 Linear GraphQL API 同步团队未关闭工单，支持在对话中通过 @issue 直接引用需求详情与优先级。",
		DescEN:            "Sync open team issues from Linear GraphQL API and reference them via @issue in any chat.",
		TargetLabelZH:     "团队标识（Team Key，可选）",
		TargetLabelEN:     "Team Key (Optional)",
		TargetPlaceholder: "例如：ENG（留空拉取所有团队）",
		TargetHelpZH:      "填写 Linear 团队前缀（如 ENG、CORE）可只同步该团队工单；留空则同步当前账号可见的全部未完成工单。",
		TargetHelpEN:      "Filter by team prefix such as ENG or CORE, or leave blank to fetch across all teams.",
		TokenOptional:     false,
		TokenLabelZH:      "Linear API Key",
		TokenLabelEN:      "Linear API Key",
		TokenPlaceholder:  "lin_api_xxxxxxxxxxxxxxxx",
		GuideTitleZH:      "Linear 接入指引",
		GuideTitleEN:      "Linear Setup Guide",
		GuideStepsZH: []string{
			"1. 打开 Linear 左上角工作区菜单 → Settings → Security & access → Personal API keys。",
			"2. 点击 New API key，填写备注（如 MyCode）并复制以 lin_api_ 开头的密钥。",
			"3. 粘贴到上方输入框，填写团队标识（可选）后点击「测试连接」或「保存并同步」。",
		},
		GuideStepsEN: []string{
			"1. Open Linear Settings → Security & access → Personal API keys.",
			"2. Create a Personal API key (starts with lin_api_).",
			"3. Paste it above, optionally enter a Team Key, and click Test or Save & Sync.",
		},
	},
	{
		ID:                sourceGitHub,
		NameZH:            "GitHub",
		NameEN:            "GitHub",
		TaglineZH:         "Issues · @pr",
		TaglineEN:         "Issues · @pr",
		Icon:              "tracker_github",
		Host:              "api.github.com",
		DescZH:            "同时同步指定仓库的 Issues（@issue）与 Pull Requests（@pr）；公开仓库可免 Token 直接拉取，私有仓库填写 PAT 即可。",
		DescEN:            "Sync repository Issues (@issue) and Pull Requests (@pr). Public repos work without a token; private repos use a PAT.",
		TargetLabelZH:     "仓库路径（owner/repo）",
		TargetLabelEN:     "Repository (owner/repo)",
		TargetPlaceholder: "例如：vercel/next.js 或 your-org/my-app",
		TargetHelpZH:      "必填，格式为「所有者/仓库名」，同步时会自动拆分普通 Issue 与开放中的 Pull Request。",
		TargetHelpEN:      "Required in owner/repo format. Sync automatically separates Issues (@issue) and Pull Requests (@pr).",
		TokenOptional:     true,
		TokenLabelZH:      "GitHub Personal Access Token（公开仓库可选）",
		TokenLabelEN:      "GitHub PAT (Optional for Public Repos)",
		TokenPlaceholder:  "ghp_xxxxxxxx 或 github_pat_xxxxxxxx",
		GuideTitleZH:      "GitHub 接入指引",
		GuideTitleEN:      "GitHub Setup Guide",
		GuideStepsZH: []string{
			"1. 公开仓库：直接填写 owner/repo 后点击「保存并同步」即可体验（免 Token）。",
			"2. 私有仓库或提升速率上限：在 GitHub → Settings → Developer settings → Personal access tokens 创建只读令牌（勾选 repo 或 Issues/PR Read）。",
			"3. 同步完成后，在聊天框输入 @issue 或 @pr 即可直接引用对应 Issue 与 PR。",
		},
		GuideStepsEN: []string{
			"1. Public repo: simply enter owner/repo and click Save & Sync (no token needed).",
			"2. Private repo / higher rate limits: create a Fine-grained or Classic PAT with Issues & Pull requests read access.",
			"3. Once synced, type @issue or @pr in the chat composer to attach rich context.",
		},
	},
	{
		ID:                sourceGitLab,
		NameZH:            "GitLab",
		NameEN:            "GitLab",
		TaglineZH:         "Issues · MR",
		TaglineEN:         "Issues · MR",
		Icon:              "tracker_gitlab",
		Host:              "gitlab.com",
		DescZH:            "通过 GitLab REST v4 API 同步项目 Issues（@issue）与 Merge Requests（@pr），支持项目路径或数字 Project ID。",
		DescEN:            "Sync GitLab Issues (@issue) and Merge Requests (@pr) via REST v4 API using project path or numeric ID.",
		TargetLabelZH:     "项目路径或 Project ID",
		TargetLabelEN:     "Project Path or ID",
		TargetPlaceholder: "例如：gitlab-org/gitlab 或 278964",
		TargetHelpZH:      "填写 group/project 路径（自动 URL 编码）或项目数字 ID，公开项目可不填 Token。",
		TargetHelpEN:      "Enter group/project path (auto URL-encoded) or numeric project ID. Public projects work without a token.",
		TokenOptional:     true,
		TokenLabelZH:      "GitLab Personal Access Token（公开项目可选）",
		TokenLabelEN:      "GitLab PAT (Optional for Public Projects)",
		TokenPlaceholder:  "glpat-xxxxxxxxxxxxxxxx",
		GuideTitleZH:      "GitLab 接入指引",
		GuideTitleEN:      "GitLab Setup Guide",
		GuideStepsZH: []string{
			"1. 打开 gitlab.com → Preferences → Access Tokens 创建具有 read_api 权限的个人令牌。",
			"2. 填写项目路径（如 my-group/my-repo）或项目主页的 Project ID。",
			"3. 点击「保存并同步」后即可自动拉取开放中的 Issue 与 Merge Request。",
		},
		GuideStepsEN: []string{
			"1. Go to gitlab.com → Preferences → Access Tokens and create a token with read_api scope.",
			"2. Enter your group/project path or numeric Project ID.",
			"3. Click Save & Sync to fetch open Issues and Merge Requests.",
		},
	},
	{
		ID:                sourceLocal,
		NameZH:            "本地工单库",
		NameEN:            "Local Tickets",
		TaglineZH:         "离线免配置",
		TaglineEN:         "Offline Ready",
		Icon:              "tracker_local",
		Host:              "local",
		DescZH:            "零配置离线工单库：无需任何外部账号与网络，直接在「工单列表」新建需求单/Bug 单，即刻支持 @issue 引用与右侧面板快捷插入。",
		DescEN:            "Zero-config offline ticket board stored locally in encrypted KV. Create issues/PR notes directly and quote via @issue.",
		TargetLabelZH:     "默认编号前缀",
		TargetLabelEN:     "Default Ticket Prefix",
		TargetPlaceholder: "例如：LOCAL 或 TASK",
		TargetHelpZH:      "新建本地工单未手动填写编号时，将自动按「前缀-序号」（如 LOCAL-1）递增生成。",
		TargetHelpEN:      "Auto-generates sequential IDs like LOCAL-1 when creating local tickets without a custom ID.",
		TokenOptional:     true,
		GuideTitleZH:      "本地工单库适用场景",
		GuideTitleEN:      "When to Use Local Tickets",
		GuideStepsZH: []string{
			"1. 个人项目、离线环境或暂未接入 Linear/GitHub/GitLab 时，随时把待办需求与 Bug 记录为结构化工单。",
			"2. 切换到上方「工单列表」页签点击「新建本地工单」，填写标题、优先级与需求描述即可保存。",
			"3. 回到对话输入框输入 @issue 即可秒搜并挂载到本地工单上下文，或在右侧「工单」面板一键插入任务指令。",
		},
		GuideStepsEN: []string{
			"1. Great for solo projects, offline environments, or quick task briefs without external accounts.",
			"2. Open the Issues List tab and click New Local Ticket to add structured tasks or bugs.",
			"3. Reference them anywhere using @issue or insert from the right-hand Issues Inspector panel.",
		},
	},
}

func sourceMetaByID(id sourceKind) sourceMeta {
	for _, m := range allSources {
		if m.ID == id {
			return m
		}
	}
	return allSources[0]
}

func isValidSource(id sourceKind) bool {
	for _, m := range allSources {
		if m.ID == id {
			return true
		}
	}
	return false
}

type trackerRecord struct {
	Kind        string     `json:"kind"` // "issue" | "pr"
	ID          string     `json:"id"`
	Title       string     `json:"title"`
	Status      string     `json:"status"`
	Priority    string     `json:"priority"`
	Assignee    string     `json:"assignee,omitempty"`
	Description string     `json:"description,omitempty"`
	URL         string     `json:"url,omitempty"`
	Source      sourceKind `json:"source"`
	IsDemo      bool       `json:"is_demo,omitempty"`
	UpdatedAt   time.Time  `json:"updated_at,omitempty"`
}

type sourceConfig struct {
	Enabled       bool      `json:"enabled"`
	APIToken      string    `json:"api_token,omitempty"`
	Target        string    `json:"target,omitempty"`
	IncludeClosed bool      `json:"include_closed,omitempty"`
	Limit         int       `json:"limit,omitempty"`
	LastSyncAt    time.Time `json:"last_sync_at,omitempty"`
	LastStatus    string    `json:"last_status,omitempty"` // "ok" | "error"
	LastError     string    `json:"last_error,omitempty"`
	LastCount     int       `json:"last_count,omitempty"`
	AccountInfo   string    `json:"account_info,omitempty"`
}

func (c sourceConfig) isConfigured(kind sourceKind) bool {
	switch kind {
	case sourceLocal:
		return true
	case sourceLinear:
		return strings.TrimSpace(c.APIToken) != ""
	case sourceGitHub, sourceGitLab:
		return strings.TrimSpace(c.Target) != ""
	default:
		return false
	}
}

func (c sourceConfig) effectiveLimit() int {
	if c.Limit <= 0 {
		return 25
	}
	if c.Limit > 100 {
		return 100
	}
	return c.Limit
}

type featureConfig struct {
	EnableIssueMention bool   `json:"enable_issue_mention"`
	EnablePRMention    bool   `json:"enable_pr_mention"`
	PromptStyle        string `json:"prompt_style"` // "detailed" | "concise" | "checklist"
	RenderTestReports  bool   `json:"render_test_reports"`
	RenderSQLTables    bool   `json:"render_sql_tables"`
	RenderJSONTables   bool   `json:"render_json_tables"`
}

func defaultFeatureConfig() featureConfig {
	return featureConfig{
		EnableIssueMention: true,
		EnablePRMention:    true,
		PromptStyle:        "detailed",
		RenderTestReports:  true,
		RenderSQLTables:    true,
		RenderJSONTables:   true,
	}
}

type uiState struct {
	ActiveTab       int
	SelectedSource  sourceKind
	EditingSource   sourceKind
	ListFilter      string // "all" | "issue" | "pr" | "active"
	SearchQuery     string
	InspectorFilter string // "all" | "issue" | "pr" | "active"
	ShowCreateForm  bool
	CreateKindIdx   int // 0=issue, 1=pr
	CreatePrioIdx   int // 0=High, 1=Medium, 2=Low
	LastNotice      string
	LastNoticeTone  sdui.Tone
}

type persistedState struct {
	Sources       map[sourceKind]sourceConfig    `json:"sources,omitempty"`
	RemoteRecords map[sourceKind][]trackerRecord `json:"remote_records,omitempty"`
	LocalRecords  []trackerRecord                `json:"local_records,omitempty"`
	LocalSeq      int                            `json:"local_seq,omitempty"`
	HideDemos     bool                           `json:"hide_demos,omitempty"`
	Features      featureConfig                  `json:"features"`
}

func defaultDemoRecords() []trackerRecord {
	return []trackerRecord{
		{
			Kind:        "issue",
			ID:          "ENG-142",
			Title:       "Fix concurrent JWT refresh race condition",
			Status:      "In Progress",
			Priority:    "High",
			Assignee:    "alice",
			Description: "Coalesce simultaneous refresh token exchanges behind a single-flight mutex and preserve 401 retry idempotency.",
			Source:      sourceLinear,
			IsDemo:      true,
		},
		{
			Kind:        "issue",
			ID:          "ENG-156",
			Title:       "Add rate limiting headers to public webhook API",
			Status:      "Todo",
			Priority:    "Medium",
			Assignee:    "bob",
			Description: "Emit X-RateLimit-Remaining and Retry-After headers with sliding window counters per API key.",
			Source:      sourceLinear,
			IsDemo:      true,
		},
		{
			Kind:        "pr",
			ID:          "88",
			Title:       "feat(auth): singleflight token refresh guard",
			Status:      "Open",
			Priority:    "Review",
			Assignee:    "alice",
			Description: "Adds per-account singleflight guard and unit tests under internal/auth/refresh_test.go.",
			Source:      sourceGitHub,
			IsDemo:      true,
		},
	}
}

func isActiveStatus(status string) bool {
	low := strings.ToLower(strings.TrimSpace(status))
	switch low {
	case "in progress", "open", "in review", "review", "active", "doing", "opened":
		return true
	default:
		return false
	}
}

func nextCycledStatus(kind, cur string) string {
	low := strings.ToLower(strings.TrimSpace(cur))
	if kind == "pr" {
		if low == "open" || low == "opened" {
			return "Merged"
		}
		return "Open"
	}
	switch low {
	case "todo", "backlog", "open", "opened":
		return "In Progress"
	case "in progress", "doing", "active":
		return "Done"
	default:
		return "Todo"
	}
}

func sourceLabelZH(kind sourceKind, isDemo bool) string {
	if isDemo {
		return "示例"
	}
	switch kind {
	case sourceLinear:
		return "Linear"
	case sourceGitHub:
		return "GitHub"
	case sourceGitLab:
		return "GitLab"
	case sourceLocal:
		return "本地"
	default:
		return string(kind)
	}
}

func maskSecret(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if len(v) <= 8 {
		return "••••••••"
	}
	return v[:4] + "••••••" + v[len(v)-4:]
}
