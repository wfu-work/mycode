package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

type channelKind string

const (
	channelFeishu   channelKind = "feishu"
	channelDingTalk channelKind = "dingtalk"
	channelSlack    channelKind = "slack"
	channelDiscord  channelKind = "discord"
)

type botConfig struct {
	Webhooks     map[channelKind]string
	NotifyOnTurn bool
	NotifyOnPR   bool
}

type deliveryStats struct {
	Sent   int
	Failed int
	Last   string
}

type notifyPlugin struct {
	mu               sync.RWMutex
	cfg              botConfig
	stats            deliveryStats
	client           *http.Client
	allowCustomHosts bool
}

func newNotifyPlugin() *notifyPlugin {
	return &notifyPlugin{
		cfg: botConfig{
			Webhooks:     make(map[channelKind]string),
			NotifyOnTurn: true,
			NotifyOnPR:   true,
		},
		client: &http.Client{Timeout: 6 * time.Second},
	}
}

func (n *notifyPlugin) applyConfig(raw map[string]any) {
	n.mu.Lock()
	defer n.mu.Unlock()
	cfg := botConfig{
		Webhooks:     make(map[channelKind]string),
		NotifyOnTurn: true,
		NotifyOnPR:   true,
	}
	if raw != nil {
		setHook := func(k channelKind, key string) {
			if s, ok := raw[key].(string); ok && strings.TrimSpace(s) != "" {
				cfg.Webhooks[k] = strings.TrimSpace(s)
			}
		}
		setHook(channelFeishu, "feishu_webhook")
		setHook(channelDingTalk, "dingtalk_webhook")
		setHook(channelSlack, "slack_webhook")
		setHook(channelDiscord, "discord_webhook")
		if b, ok := raw["notify_on_turn_completed"].(bool); ok {
			cfg.NotifyOnTurn = b
		}
		if b, ok := raw["notify_on_pr"].(bool); ok {
			cfg.NotifyOnPR = b
		}
	}
	n.cfg = cfg
}

var allowedBotHosts = map[string]bool{
	"open.feishu.cn":    true,
	"oapi.dingtalk.com": true,
	"hooks.slack.com":   true,
	"discord.com":       true,
	"discordapp.com":    true,
}

func (n *notifyPlugin) validateWebhookURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "https" && (!n.allowCustomHosts || u.Scheme != "http")) {
		return fmt.Errorf("invalid webhook scheme")
	}
	host := strings.ToLower(u.Hostname())
	if !n.allowCustomHosts && !allowedBotHosts[host] {
		return fmt.Errorf("webhook host %q not in allowlist", host)
	}
	return nil
}

// buildChannelPayload formats native rich card / markdown / Block Kit / Embed payloads.
func buildChannelPayload(kind channelKind, title, summary, branch, provider string) (map[string]any, error) {
	meta := fmt.Sprintf("Branch: `%s` | Agent: `%s`", fallback(branch, "main"), fallback(provider, "mycode"))
	switch kind {
	case channelFeishu:
		return map[string]any{
			"msg_type": "interactive",
			"card": map[string]any{
				"header": map[string]any{
					"title":    map[string]any{"tag": "plain_text", "content": title},
					"template": "blue",
				},
				"elements": []any{
					map[string]any{"tag": "markdown", "content": summary + "\n" + meta},
				},
			},
		}, nil
	case channelDingTalk:
		return map[string]any{
			"msgtype": "markdown",
			"markdown": map[string]any{
				"title": title,
				"text":  fmt.Sprintf("### %s\n\n%s\n\n> %s", title, summary, meta),
			},
		}, nil
	case channelSlack:
		return map[string]any{
			"text": title + " — " + summary,
			"blocks": []any{
				map[string]any{"type": "header", "text": map[string]any{"type": "plain_text", "text": title}},
				map[string]any{"type": "section", "text": map[string]any{"type": "mrkdwn", "text": summary + "\n" + meta}},
			},
		}, nil
	case channelDiscord:
		return map[string]any{
			"content": title,
			"embeds": []any{
				map[string]any{
					"title":       title,
					"description": summary + "\n" + meta,
					"color":       0x2563EB,
				},
			},
		}, nil
	default:
		return nil, fmt.Errorf("unsupported channel %q", kind)
	}
}

func fallback(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return strings.TrimSpace(v)
}

func (n *notifyPlugin) dispatchAlert(ctx context.Context, title, summary, branch, provider string) (sent, failed int) {
	n.mu.RLock()
	hooks := make(map[channelKind]string, len(n.cfg.Webhooks))
	for k, v := range n.cfg.Webhooks {
		hooks[k] = v
	}
	client := n.client
	n.mu.RUnlock()

	for kind, targetURL := range hooks {
		if err := n.validateWebhookURL(targetURL); err != nil {
			failed++
			continue
		}
		payload, err := buildChannelPayload(kind, title, summary, branch, provider)
		if err != nil {
			failed++
			continue
		}
		body, _ := json.Marshal(payload)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(body))
		if err != nil {
			failed++
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			failed++
			continue
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			sent++
		} else {
			failed++
		}
	}

	n.mu.Lock()
	n.stats.Sent += sent
	n.stats.Failed += failed
	if sent > 0 {
		n.stats.Last = fmt.Sprintf("%s (%d channel(s))", title, sent)
	}
	n.mu.Unlock()
	return sent, failed
}

func (n *notifyPlugin) handleHook(ctx context.Context, req sidecar.HookRequest) (*sidecar.HookDecision, error) {
	n.mu.RLock()
	onTurn := n.cfg.NotifyOnTurn
	onPR := n.cfg.NotifyOnPR
	hasHooks := len(n.cfg.Webhooks) > 0
	n.mu.RUnlock()

	if !hasHooks {
		return &sidecar.HookDecision{Allow: true}, nil
	}

	switch req.Stage {
	case "on_turn_completed":
		if onTurn {
			outcome := fallback(req.Outcome, "completed")
			title := fmt.Sprintf("MyCode Turn %s", strings.Title(outcome))
			summary := fmt.Sprintf("Worktree `%s` finished turn (%s).", fallback(req.RepoName, req.ThreadID), outcome)
			n.dispatchAlert(ctx, title, summary, req.Branch, req.Provider)
		}
	case "pre_create_pr":
		if onPR {
			title := "MyCode Pull Request Ready"
			summary := fmt.Sprintf("Creating PR for `%s` targeting `%s`.", fallback(req.RepoName, req.Branch), fallback(req.BaseBranch, "main"))
			n.dispatchAlert(ctx, title, summary, req.Branch, req.Provider)
		}
	}
	return &sidecar.HookDecision{Allow: true}, nil
}

func (n *notifyPlugin) renderSettings() *sdui.UIResponse {
	n.mu.RLock()
	cfg := n.cfg
	st := n.stats
	n.mu.RUnlock()

	rows := [][]string{
		{"Feishu / Lark", configuredLabel(cfg.Webhooks[channelFeishu]), "open.feishu.cn"},
		{"DingTalk", configuredLabel(cfg.Webhooks[channelDingTalk]), "oapi.dingtalk.com"},
		{"Slack", configuredLabel(cfg.Webhooks[channelSlack]), "hooks.slack.com"},
		{"Discord", configuredLabel(cfg.Webhooks[channelDiscord]), "discord.com"},
	}

	root := sdui.Column("notify-bots-root", 14,
		sdui.Row("notify-hdr", 8, "between", "center",
			sdui.Text("notify-title", "Team Notify Bots", 15, false),
			sdui.Button("notify-test-btn", "Send Test Alert", "primary", "send_test_alert"),
		),
		sdui.Grid("notify-kpis", 3, 10,
			sdui.KpiMetric("notify-kpi-ch", "Active Channels", fmt.Sprintf("%d / 4", len(cfg.Webhooks)), "Configured webhooks", sdui.ToneAccent),
			sdui.KpiMetric("notify-kpi-sent", "Delivered", fmt.Sprintf("%d", st.Sent), fallback(st.Last, "No alerts sent yet"), sdui.ToneSuccess),
			sdui.KpiMetric("notify-kpi-fail", "Failures", fmt.Sprintf("%d", st.Failed), "Allowlist & HTTP status", sdui.ToneNeutral),
		),
		sdui.Card("notify-ch-card", "Webhook Channels", "Configure webhook URLs under Settings -> Plugins -> Team Notify Bots",
			sdui.DataTable("notify-ch-table", []string{"Platform", "Status", "Allowed Host"}, rows),
		),
	)
	return &sdui.UIResponse{Root: &root}
}

func configuredLabel(v string) string {
	if strings.TrimSpace(v) != "" {
		return "Configured"
	}
	return "Not configured"
}

func buildServer(in io.Reader, out io.Writer, impl *notifyPlugin) *sidecar.Server {
	if impl == nil {
		impl = newNotifyPlugin()
	}
	srv := sidecar.NewServer(in, out)
	srv.OnInit(func(_ context.Context, init sidecar.InitParams) error {
		impl.applyConfig(init.Config)
		return nil
	})
	srv.HandleHook(impl.handleHook)
	srv.HandleUI(
		func(_ context.Context, _ sdui.ViewRequest) (*sdui.UIResponse, error) {
			return impl.renderSettings(), nil
		},
		func(ctx context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			if ev.ActionID == "send_test_alert" {
				sent, failed := impl.dispatchAlert(ctx, "MyCode Test Alert", "Webhook connectivity verified from Notify Bots plugin.", "main", "mycode")
				tone := sdui.ToneSuccess
				msg := fmt.Sprintf("Sent test alert to %d channel(s).", sent)
				if sent == 0 {
					tone = sdui.ToneWarning
					msg = fmt.Sprintf("No alerts delivered (%d failed; configure a webhook first).", failed)
				}
				resp := impl.renderSettings()
				resp.Toast = &sdui.ToastMessage{Text: msg, Tone: tone}
				return resp, nil
			}
			return &sdui.UIResponse{}, nil
		},
	)
	return srv
}

func main() {
	srv := buildServer(os.Stdin, os.Stdout, newNotifyPlugin())
	_ = srv.Serve(context.Background())
}
