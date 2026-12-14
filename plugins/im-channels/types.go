package main

import (
	"crypto/rand"
	"encoding/hex"
	"strings"
	"time"
)

type imPlatform string

const (
	platformWeChat   imPlatform = "wechat"
	platformFeishu   imPlatform = "feishu"
	platformDingTalk imPlatform = "dingtalk"
	platformWeCom    imPlatform = "wecom"
	platformQQ       imPlatform = "qq"
	platformSlack    imPlatform = "slack"
	platformTelegram imPlatform = "telegram"
	platformDiscord  imPlatform = "discord"
	platformWhatsApp imPlatform = "whatsapp"
)

// PlatformMeta describes each of the 9 supported IM channels for UI rendering,
// onboarding flows, transport labeling, and message chunk sizing.
type PlatformMeta struct {
	ID            imPlatform
	Icon          string
	NameZH        string
	NameEN        string
	TransportZH   string
	TransportEN   string
	SupportsQR    bool
	QRLabelZH     string
	QRLabelEN     string
	GuideURL      string
	MaxChars      int
	SupportsFiles bool
	SupportsGroup bool
	IDLabelZH     string
	IDLabelEN     string
	IDPlaceholder string
	SecretLabelZH string
	SecretLabelEN string
	ExtraLabelZH  string
	ExtraLabelEN  string
	ExtraHint     string
	DefaultDomain string
}

var allPlatforms = []PlatformMeta{
	{
		ID:            platformWeChat,
		Icon:          "im_wechat",
		NameZH:        "微信",
		NameEN:        "WeChat",
		TransportZH:   "iLink 长轮询",
		TransportEN:   "iLink Long Poll",
		SupportsQR:    true,
		QRLabelZH:     "扫码接入机器人",
		QRLabelEN:     "Scan QR to Connect",
		GuideURL:      "https://ilinkai.weixin.qq.com",
		MaxChars:      1800,
		SupportsFiles: true,
		SupportsGroup: false,
		IDLabelZH:     "微信桥接地址 / iLink 节点",
		IDLabelEN:     "WeChat Bridge / iLink URL",
		IDPlaceholder: "https://ilinkai.weixin.qq.com 或自建桥接地址",
		SecretLabelZH: "访问令牌 / Bot Token",
		SecretLabelEN: "Bot Token / Bridge Secret",
	},
	{
		ID:            platformFeishu,
		Icon:          "im_feishu",
		NameZH:        "飞书",
		NameEN:        "Feishu / Lark",
		TransportZH:   "长连接",
		TransportEN:   "Long Connection",
		SupportsQR:    true,
		QRLabelZH:     "扫码接入机器人",
		QRLabelEN:     "Scan QR to Connect",
		GuideURL:      "https://open.feishu.cn/app",
		MaxChars:      4000,
		SupportsFiles: true,
		SupportsGroup: true,
		IDLabelZH:     "App ID（或 Webhook URL）",
		IDLabelEN:     "App ID (or Webhook URL)",
		IDPlaceholder: "cli_a8xxxxxxxxxxxx",
		SecretLabelZH: "App Secret（长连接必填）",
		SecretLabelEN: "App Secret (Required for WS)",
		ExtraLabelZH:  "开放平台域名（可选）",
		ExtraLabelEN:  "Platform Domain (Optional)",
		ExtraHint:     "https://open.feishu.cn（国际版填 https://open.larksuite.com）",
		DefaultDomain: "https://open.feishu.cn",
	},
	{
		ID:            platformDingTalk,
		Icon:          "im_dingtalk",
		NameZH:        "钉钉",
		NameEN:        "DingTalk",
		TransportZH:   "Stream 长连接",
		TransportEN:   "Stream WS",
		SupportsQR:    true,
		QRLabelZH:     "扫码接入机器人",
		QRLabelEN:     "Scan QR to Connect",
		GuideURL:      "https://open-dev.dingtalk.com",
		MaxChars:      3800,
		SupportsFiles: true,
		SupportsGroup: true,
		IDLabelZH:     "Client ID (AppKey)",
		IDLabelEN:     "Client ID (AppKey)",
		IDPlaceholder: "dingxxxxxxxxxxxx",
		SecretLabelZH: "Client Secret (AppSecret)",
		SecretLabelEN: "Client Secret (AppSecret)",
		ExtraLabelZH:  "Robot Code（可选，默认同 Client ID）",
		ExtraLabelEN:  "Robot Code (Optional)",
		ExtraHint:     "留空默认复用 Client ID",
	},
	{
		ID:            platformWeCom,
		Icon:          "im_wecom",
		NameZH:        "企业微信",
		NameEN:        "WeCom",
		TransportZH:   "WebSocket 长连接",
		TransportEN:   "WebSocket",
		SupportsQR:    true,
		QRLabelZH:     "扫码接入机器人",
		QRLabelEN:     "Scan QR to Connect",
		GuideURL:      "https://work.weixin.qq.com",
		MaxChars:      3800,
		SupportsFiles: true,
		SupportsGroup: true,
		IDLabelZH:     "Bot ID / Corp ID",
		IDLabelEN:     "Bot ID / Corp ID",
		IDPlaceholder: "wwxxxxxxxxxxxxxxxx 或智能机器人 Bot ID",
		SecretLabelZH: "Bot Secret / 应用 Secret",
		SecretLabelEN: "Bot Secret",
		ExtraLabelZH:  "Agent ID / Webhook（可选）",
		ExtraLabelEN:  "Agent ID / Webhook (Optional)",
		ExtraHint:     "自建应用可填 Agent ID，或留空使用智能机器人长连接",
	},
	{
		ID:            platformQQ,
		Icon:          "im_qq",
		NameZH:        "QQ",
		NameEN:        "QQ",
		TransportZH:   "WebSocket 长连接",
		TransportEN:   "Gateway v2 WS",
		SupportsQR:    true,
		QRLabelZH:     "扫码接入机器人",
		QRLabelEN:     "Scan QR to Connect",
		GuideURL:      "https://q.qq.com",
		MaxChars:      3000,
		SupportsFiles: true,
		SupportsGroup: true,
		IDLabelZH:     "AppID",
		IDLabelEN:     "AppID",
		IDPlaceholder: "102xxxxxxxx",
		SecretLabelZH: "AppSecret (ClientSecret)",
		SecretLabelEN: "AppSecret (ClientSecret)",
	},
	{
		ID:            platformSlack,
		Icon:          "im_slack",
		NameZH:        "Slack",
		NameEN:        "Slack",
		TransportZH:   "Socket Mode 长连接",
		TransportEN:   "Socket Mode",
		SupportsQR:    true,
		QRLabelZH:     "Manifest 一键创建",
		QRLabelEN:     "App Manifest Setup",
		GuideURL:      "https://api.slack.com/apps?new_app=1",
		MaxChars:      3800,
		SupportsFiles: true,
		SupportsGroup: true,
		IDLabelZH:     "App Token (xapp-...)",
		IDLabelEN:     "App-Level Token (xapp-...)",
		IDPlaceholder: "xapp-1-A0...",
		SecretLabelZH: "Bot Token (xoxb-...)",
		SecretLabelEN: "Bot User OAuth Token (xoxb-...)",
	},
	{
		ID:            platformTelegram,
		Icon:          "im_telegram",
		NameZH:        "Telegram",
		NameEN:        "Telegram",
		TransportZH:   "Bot API 长轮询",
		TransportEN:   "Bot API Long Poll",
		SupportsQR:    true,
		QRLabelZH:     "扫码唤起 BotFather",
		QRLabelEN:     "Scan for BotFather",
		GuideURL:      "https://t.me/BotFather",
		MaxChars:      4000,
		SupportsFiles: true,
		SupportsGroup: true,
		IDLabelZH:     "机器人备注名（留空自动读取）",
		IDLabelEN:     "Bot Alias (Auto from getMe)",
		IDPlaceholder: "留空自动获取 @username",
		SecretLabelZH: "Bot Token",
		SecretLabelEN: "Bot Token",
	},
	{
		ID:            platformDiscord,
		Icon:          "im_discord",
		NameZH:        "Discord",
		NameEN:        "Discord",
		TransportZH:   "Gateway v10 长连接",
		TransportEN:   "Gateway v10 WS",
		SupportsQR:    true,
		QRLabelZH:     "扫码打开开发者后台",
		QRLabelEN:     "Developer Portal QR",
		GuideURL:      "https://discord.com/developers/applications",
		MaxChars:      1950,
		SupportsFiles: true,
		SupportsGroup: true,
		IDLabelZH:     "Application ID（可选）",
		IDLabelEN:     "Application ID (Optional)",
		IDPlaceholder: "123456789012345678",
		SecretLabelZH: "Bot Token",
		SecretLabelEN: "Bot Token",
	},
	{
		ID:            platformWhatsApp,
		Icon:          "im_whatsapp",
		NameZH:        "WhatsApp",
		NameEN:        "WhatsApp",
		TransportZH:   "Web 长连接",
		TransportEN:   "Web Socket / Bridge",
		SupportsQR:    true,
		QRLabelZH:     "扫码关联设备",
		QRLabelEN:     "Link Device via QR",
		GuideURL:      "https://web.whatsapp.com",
		MaxChars:      3500,
		SupportsFiles: true,
		SupportsGroup: true,
		IDLabelZH:     "账号 JID / 桥接服务地址",
		IDLabelEN:     "Account JID / Bridge URL",
		IDPlaceholder: "http://127.0.0.1:8787 或 +86138...",
		SecretLabelZH: "桥接密钥 / Session Token",
		SecretLabelEN: "Bridge Secret / Session Token",
	},
}

func platformMetaByID(id imPlatform) PlatformMeta {
	for _, p := range allPlatforms {
		if p.ID == id {
			return p
		}
	}
	return allPlatforms[1] // Feishu fallback
}

func isValidPlatform(id imPlatform) bool {
	for _, p := range allPlatforms {
		if p.ID == id {
			return true
		}
	}
	return false
}

// BotAccessPolicy controls DM allowlists, group mention policy, and command access per bot.
type BotAccessPolicy struct {
	DMMode           string   `json:"dm_mode"`                      // "allowlist" | "open" | "self_only"
	DMAllowlist      []string `json:"dm_allowlist,omitempty"`       // Allowed user IDs / open_ids / JIDs
	GroupMode        string   `json:"group_mode"`                   // "mention" | "all" | "disabled"
	GroupAllowlist   []string `json:"group_allowlist,omitempty"`    // Empty = all groups when group_mode != disabled
	CommandAllowlist []string `json:"command_allowlist,omitempty"`  // Empty = all commands for authorized users
	AllowBotMentions bool     `json:"allow_bot_mentions,omitempty"` // Feishu: accept explicit @ from other bots
}

func defaultAccessPolicy(p imPlatform) BotAccessPolicy {
	switch p {
	case platformTelegram:
		return BotAccessPolicy{DMMode: "allowlist", GroupMode: "mention"}
	case platformWhatsApp:
		return BotAccessPolicy{DMMode: "self_only", GroupMode: "mention"}
	case platformFeishu:
		return BotAccessPolicy{DMMode: "open", GroupMode: "mention", AllowBotMentions: true}
	default:
		return BotAccessPolicy{DMMode: "open", GroupMode: "mention"}
	}
}

// BotConfig represents one independently configured IM bot instance.
type BotConfig struct {
	ID               string          `json:"id"`
	Platform         imPlatform      `json:"platform"`
	Name             string          `json:"name"`
	Enabled          bool            `json:"enabled"`
	AppID            string          `json:"app_id,omitempty"`      // Feishu AppID, DingTalk ClientID, QQ AppID, Slack xapp-, WeCom BotID, WeChat URL
	Secret           string          `json:"secret,omitempty"`      // AppSecret, BotToken (Telegram/Discord/Slack xoxb-), BridgeToken
	Extra            string          `json:"extra,omitempty"`       // Domain (Feishu/Lark), RobotCode (DingTalk), AgentID (WeCom), Webhook fallback
	BotUserID        string          `json:"bot_user_id,omitempty"` // Resolved bot username / open_id / numeric id
	Transport        string          `json:"transport,omitempty"`   // "长连接" / "长轮询" / "Webhook" etc.
	WorkspaceDir     string          `json:"workspace_dir,omitempty"`
	Agent            string          `json:"agent,omitempty"`        // claude | codex | antigravity | gemini
	Model            string          `json:"model,omitempty"`        // Optional model override
	ReplyFormat      string          `json:"reply_format,omitempty"` // "stream" | "card" | "text"
	ForwardApprovals bool            `json:"forward_approvals"`      // Forward pre_tool_use approvals to IM
	Access           BotAccessPolicy `json:"access"`
	CreatedAt        time.Time       `json:"created_at"`
}

// BotStatus is the live runtime health snapshot for one bot (never persisted).
type BotStatus struct {
	State       string    `json:"state"` // "running" | "connecting" | "stopped" | "error"
	Transport   string    `json:"transport"`
	LastChecked time.Time `json:"last_checked"`
	LastError   string    `json:"last_error,omitempty"`
	BotIdentity string    `json:"bot_identity,omitempty"`
	Inbound     int       `json:"inbound"`
	Outbound    int       `json:"outbound"`
}

// QRSession tracks an active in-flight QR onboarding flow for a platform.
type QRSession struct {
	ID            string     `json:"id"`
	Platform      imPlatform `json:"platform"`
	State         string     `json:"state"` // "loading" | "qr_ready" | "scanned" | "confirmed" | "expired" | "error"
	QRURL         string     `json:"qr_url,omitempty"`
	QRDataURI     string     `json:"qr_data_uri,omitempty"`
	StatusMessage string     `json:"status_message,omitempty"`
	SessionToken  string     `json:"session_token,omitempty"` // device_code / qrcode token / scode
	PollEndpoint  string     `json:"poll_endpoint,omitempty"`
	ExpiresAt     time.Time  `json:"expires_at"`
	CreatedAt     time.Time  `json:"created_at"`
	CreatedBotID  string     `json:"created_bot_id,omitempty"`
	ManualMode    bool       `json:"manual_mode,omitempty"` // True when QR opens a creation portal (BotFather / Developer Portal / Manifest)
	ManifestJSON  string     `json:"manifest_json,omitempty"`
}

// GlobalSettings stores plugin-wide defaults shared across all bots.
type GlobalSettings struct {
	DefaultAgent        string `json:"default_agent"`
	DefaultWorkspace    string `json:"default_workspace,omitempty"`
	MaxBubbleChars      int    `json:"max_bubble_chars"`
	ForwardApprovals    bool   `json:"forward_approvals"`
	HideToolCallTags    bool   `json:"hide_tool_call_tags"`
	GroupHistoryEnabled bool   `json:"group_history_enabled"`
	GroupHistoryDays    int    `json:"group_history_days"`
	DeferredRetryMax    int    `json:"deferred_retry_max"`
	MyCodeServerURL     string `json:"mycode_server_url,omitempty"` // Optional override for remote mycode-serve
	MyCodeToken         string `json:"mycode_token,omitempty"`
}

func defaultGlobalSettings() GlobalSettings {
	return GlobalSettings{
		DefaultAgent:        "claude",
		MaxBubbleChars:      defaultMaxBubbleChars,
		ForwardApprovals:    true,
		HideToolCallTags:    true,
		GroupHistoryEnabled: true,
		GroupHistoryDays:    14,
		DeferredRetryMax:    3,
		MyCodeServerURL:     "http://127.0.0.1:9420",
	}
}

// GroupMessageRecord captures received group messages and attachments for on-demand @mention context.
type GroupMessageRecord struct {
	ID          string     `json:"id"`
	Platform    imPlatform `json:"platform"`
	BotID       string     `json:"bot_id"`
	GroupID     string     `json:"group_id"`
	SenderID    string     `json:"sender_id"`
	SenderName  string     `json:"sender_name,omitempty"`
	Text        string     `json:"text"`
	Attachments []string   `json:"attachments,omitempty"`
	Timestamp   time.Time  `json:"timestamp"`
}

// DeferredDelivery tracks timed-out or failed replies so the background sweeper
// retries delivery reliably without duplicate messages once uncertain.
type DeferredDelivery struct {
	ID          string     `json:"id"`
	BotID       string     `json:"bot_id"`
	Platform    imPlatform `json:"platform"`
	ChatID      string     `json:"chat_id"`
	ThreadID    string     `json:"thread_id"`
	Text        string     `json:"text"`
	Attachments []string   `json:"attachments,omitempty"`
	Attempts    int        `json:"attempts"`
	MaxAttempts int        `json:"max_attempts"`
	State       string     `json:"state"` // "pending" | "delivered" | "failed" | "uncertain"
	LastError   string     `json:"last_error,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	NextRetryAt time.Time  `json:"next_retry_at"`
}

// AttachmentFile describes a file or image prepared for native IM upload or download.
type AttachmentFile struct {
	Path     string `json:"path,omitempty"`
	URL      string `json:"url,omitempty"`
	Filename string `json:"filename,omitempty"`
	MimeType string `json:"mime_type,omitempty"`
	IsImage  bool   `json:"is_image,omitempty"`
}

func newShortID(prefix string) string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return prefix + "-" + hex.EncodeToString(b[:])
}

// maskCredential masks an App ID or Bot Token like `cli_aaf4••••dcdd` for safe UI display.
func maskCredential(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "—"
	}
	if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
		if len(s) <= 32 {
			return s
		}
		return s[:22] + "••••" + s[len(s)-6:]
	}
	runes := []rune(s)
	if len(runes) <= 8 {
		return "••••" + string(runes[max(0, len(runes)-2):])
	}
	head := 8
	if len(runes) < 14 {
		head = 4
	}
	return string(runes[:head]) + "••••" + string(runes[len(runes)-4:])
}
