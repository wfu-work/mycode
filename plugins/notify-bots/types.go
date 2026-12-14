package main

import (
	"net/url"
	"strings"
	"time"
)

type channelKind string

const (
	channelFeishu   channelKind = "feishu"
	channelDingTalk channelKind = "dingtalk"
	channelWeCom    channelKind = "wecom"
	channelSlack    channelKind = "slack"
	channelDiscord  channelKind = "discord"
)

type channelMeta struct {
	ID           channelKind
	NameZH       string
	NameEN       string
	Icon         string
	FormatZH     string
	FormatEN     string
	Hosts        []string
	HostSummary  string
	Placeholder  string
	SupportsSign bool
	GuideZH      []string
	GuideEN      []string
}

var allChannels = []channelMeta{
	{
		ID:           channelFeishu,
		NameZH:       "飞书 / Lark",
		NameEN:       "Feishu / Lark",
		Icon:         "im_feishu",
		FormatZH:     "飞书交互卡片",
		FormatEN:     "Interactive Card",
		Hosts:        []string{"open.feishu.cn", "open.larksuite.com"},
		HostSummary:  "open.feishu.cn",
		Placeholder:  "https://open.feishu.cn/open-apis/bot/v2/hook/...",
		SupportsSign: true,
		GuideZH: []string{
			"1. 在飞书群右上角点击「设置 → 群机器人 → 添加机器人 → 自定义机器人」。",
			"2. 复制生成的 Webhook 地址；如需签名校验，勾选「签名校验」并复制密钥。",
			"3. 粘贴至上方输入框，点击「保存并测试」即可收到结构化测试卡片。",
		},
		GuideEN: []string{
			"1. Open Feishu/Lark group Settings → Bots → Add Custom Bot.",
			"2. Copy the Webhook URL (and optional Signing Secret if signature check is enabled).",
			"3. Paste above and click Save & Test to verify interactive card delivery.",
		},
	},
	{
		ID:           channelDingTalk,
		NameZH:       "钉钉机器人",
		NameEN:       "DingTalk",
		Icon:         "im_dingtalk",
		FormatZH:     "钉钉 Markdown",
		FormatEN:     "Markdown Card",
		Hosts:        []string{"oapi.dingtalk.com"},
		HostSummary:  "oapi.dingtalk.com",
		Placeholder:  "https://oapi.dingtalk.com/robot/send?access_token=...",
		SupportsSign: true,
		GuideZH: []string{
			"1. 在钉钉群设置中选择「机器人 → 添加机器人 → 自定义（Webhook）」。",
			"2. 安全设置推荐勾选「加签」并复制 SEC 开头的密钥（或设置关键词包含 MyCode）。",
			"3. 粘贴 Webhook 地址与密钥后点击「保存并测试」验证连通性。",
		},
		GuideEN: []string{
			"1. Open DingTalk group Settings → Group Assistant → Add Custom Webhook Bot.",
			"2. Enable Additional Signature (SEC...) or add keyword 'MyCode'.",
			"3. Paste the URL and optional secret above, then click Save & Test.",
		},
	},
	{
		ID:           channelWeCom,
		NameZH:       "企业微信",
		NameEN:       "WeCom",
		Icon:         "im_wecom",
		FormatZH:     "企微 Markdown",
		FormatEN:     "Markdown Message",
		Hosts:        []string{"qyapi.weixin.qq.com"},
		HostSummary:  "qyapi.weixin.qq.com",
		Placeholder:  "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=...",
		SupportsSign: false,
		GuideZH: []string{
			"1. 在企业微信内部群右键点击群名，选择「添加群机器人 → 新创建一个机器人」。",
			"2. 复制生成的 Webhook 地址（含 key 参数）。",
			"3. 粘贴至上方输入框，点击「保存并测试」验证 Markdown 通知送达。",
		},
		GuideEN: []string{
			"1. Right-click a WeCom group → Add Group Robot → Create New Robot.",
			"2. Copy the generated Webhook URL containing the key query parameter.",
			"3. Paste above and click Save & Test to verify delivery.",
		},
	},
	{
		ID:           channelSlack,
		NameZH:       "Slack",
		NameEN:       "Slack",
		Icon:         "im_slack",
		FormatZH:     "Slack Block Kit",
		FormatEN:     "Block Kit",
		Hosts:        []string{"hooks.slack.com"},
		HostSummary:  "hooks.slack.com",
		Placeholder:  "https://hooks.slack.com/services/T00000000/B00000000/...",
		SupportsSign: false,
		GuideZH: []string{
			"1. 前往 api.slack.com/apps 创建或选择应用，启用「Incoming Webhooks」。",
			"2. 点击「Add New Webhook to Workspace」选择目标频道并复制 Webhook URL。",
			"3. 粘贴至上方输入框，点击「保存并测试」接收 Block Kit 富文本卡片。",
		},
		GuideEN: []string{
			"1. Open api.slack.com/apps, enable Incoming Webhooks on your app.",
			"2. Click Add New Webhook to Workspace, choose a channel, and copy the URL.",
			"3. Paste above and click Save & Test to receive a Block Kit alert.",
		},
	},
	{
		ID:           channelDiscord,
		NameZH:       "Discord",
		NameEN:       "Discord",
		Icon:         "im_discord",
		FormatZH:     "Discord Embed",
		FormatEN:     "Rich Embed",
		Hosts:        []string{"discord.com", "discordapp.com"},
		HostSummary:  "discord.com",
		Placeholder:  "https://discord.com/api/webhooks/0000000000/...",
		SupportsSign: false,
		GuideZH: []string{
			"1. 打开 Discord 频道设置 →「整合（Integrations）→ Webhooks → 新建 Webhook」。",
			"2. 自定义机器人头像与名称后，点击「复制 Webhook URL」。",
			"3. 粘贴至上方输入框，点击「保存并测试」查看彩色 Embed 通知卡片。",
		},
		GuideEN: []string{
			"1. Open Discord Channel Settings → Integrations → Webhooks → New Webhook.",
			"2. Copy the Webhook URL for the target channel.",
			"3. Paste above and click Save & Test to verify Rich Embed delivery.",
		},
	},
}

func channelMetaByID(k channelKind) channelMeta {
	for _, m := range allChannels {
		if m.ID == k {
			return m
		}
	}
	return allChannels[0]
}

func isValidChannel(k channelKind) bool {
	for _, m := range allChannels {
		if m.ID == k {
			return true
		}
	}
	return false
}

type channelConfig struct {
	WebhookURL string    `json:"webhook_url,omitempty"`
	Secret     string    `json:"secret,omitempty"`
	Enabled    bool      `json:"enabled"`
	UpdatedAt  time.Time `json:"updated_at,omitempty"`
	LastSentAt time.Time `json:"last_sent_at,omitempty"`
	LastStatus string    `json:"last_status,omitempty"` // "ok" | "error" | ""
	LastError  string    `json:"last_error,omitempty"`
}

func (c channelConfig) isConfigured() bool {
	return strings.TrimSpace(c.WebhookURL) != ""
}

func (c channelConfig) isActive() bool {
	return c.isConfigured() && c.Enabled
}

type triggerConfig struct {
	NotifyOnTurn bool   `json:"notify_on_turn"`
	OnlyOnError  bool   `json:"only_on_error"`
	NotifyOnPR   bool   `json:"notify_on_pr"`
	TitlePrefix  string `json:"title_prefix,omitempty"`
	RepoFilter   string `json:"repo_filter,omitempty"`
}

type deliveryStats struct {
	Sent   int    `json:"sent"`
	Failed int    `json:"failed"`
	Last   string `json:"last,omitempty"`
}

type deliveryRecord struct {
	Time       time.Time   `json:"time"`
	Channel    channelKind `json:"channel"`
	Title      string      `json:"title"`
	OK         bool        `json:"ok"`
	StatusCode int         `json:"status_code,omitempty"`
	Detail     string      `json:"detail,omitempty"`
	LatencyMs  int64       `json:"latency_ms,omitempty"`
}

type persistedState struct {
	Channels map[channelKind]channelConfig `json:"channels"`
	Triggers triggerConfig                 `json:"triggers"`
	Stats    deliveryStats                 `json:"stats"`
	History  []deliveryRecord              `json:"history,omitempty"`
}

type uiState struct {
	ActiveTab       int         // 0=channels, 1=triggers, 2=history
	SelectedChannel channelKind // active left-rail platform
	EditingChannel  channelKind // non-empty when editing an already-configured channel
}

// maskWebhookURL masks the secret token segment of a webhook URL while keeping host visibility.
func maskWebhookURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		if len(raw) <= 12 {
			return "••••••••"
		}
		return raw[:6] + "••••" + raw[len(raw)-4:]
	}
	tail := ""
	if q := u.RawQuery; q != "" {
		if len(q) > 4 {
			tail = "?••••" + q[len(q)-4:]
		} else {
			tail = "?••••"
		}
		return u.Scheme + "://" + u.Host + u.Path + tail
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) > 0 {
		last := parts[len(parts)-1]
		if len(last) > 4 {
			parts[len(parts)-1] = "••••" + last[len(last)-4:]
		} else {
			parts[len(parts)-1] = "••••"
		}
		return u.Scheme + "://" + u.Host + "/" + strings.Join(parts, "/")
	}
	return u.Scheme + "://" + u.Host + "/••••"
}

func truncateRunes(s string, maxLen int) string {
	r := []rune(strings.TrimSpace(s))
	if maxLen <= 0 || len(r) <= maxLen {
		return string(r)
	}
	if maxLen <= 1 {
		return string(r[:maxLen])
	}
	return string(r[:maxLen-1]) + "…"
}
