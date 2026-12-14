package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

var allowedBotHosts = map[string]bool{
	"open.feishu.cn":      true,
	"open.larksuite.com":  true,
	"oapi.dingtalk.com":   true,
	"qyapi.weixin.qq.com": true,
	"hooks.slack.com":     true,
	"discord.com":         true,
	"discordapp.com":      true,
}

func (n *notifyPlugin) validateWebhookURL(kind channelKind, raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fmt.Errorf("Webhook 地址不能为空")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && (!n.allowCustomHosts || u.Scheme != "http")) {
		return fmt.Errorf("Webhook 必须使用 https:// 协议")
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return fmt.Errorf("Webhook 缺少合法域名")
	}
	if n.allowCustomHosts {
		return nil
	}
	if !allowedBotHosts[host] {
		return fmt.Errorf("域名 %q 不在允许白名单中", host)
	}
	meta := channelMetaByID(kind)
	if len(meta.Hosts) > 0 {
		matched := false
		for _, h := range meta.Hosts {
			if host == h {
				matched = true
				break
			}
		}
		if !matched {
			return fmt.Errorf("该地址域名 %q 与「%s」不匹配（期望 %s）", host, meta.NameZH, strings.Join(meta.Hosts, " / "))
		}
	}
	return nil
}

// signFeishu computes Feishu custom bot webhook HMAC-SHA256 signature.
// Official spec: HMAC-SHA256(key = timestamp + "\n" + secret, data = ""), base64-encoded.
func signFeishu(timestampSec int64, secret string) (string, string) {
	ts := strconv.FormatInt(timestampSec, 10)
	key := ts + "\n" + secret
	mac := hmac.New(sha256.New, []byte(key))
	return ts, base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// signDingTalk computes DingTalk custom bot webhook timestamp & HMAC-SHA256 query signature.
// Official spec: HMAC-SHA256(key = secret, data = timestampMs + "\n" + secret), base64 + URL query escaped.
func signDingTalk(timestampMs int64, secret string) (string, string) {
	ts := strconv.FormatInt(timestampMs, 10)
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(ts + "\n" + secret))
	sig := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	return ts, sig
}

// buildChannelPayload formats native interactive card / markdown / Block Kit / Embed payloads.
func buildChannelPayload(kind channelKind, title, summary, branch, provider, secret string) (map[string]any, error) {
	meta := fmt.Sprintf("Branch: `%s` | Agent: `%s`", fallback(branch, "main"), fallback(provider, "mycode"))
	switch kind {
	case channelFeishu:
		payload := map[string]any{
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
		}
		if strings.TrimSpace(secret) != "" {
			ts, sig := signFeishu(time.Now().Unix(), strings.TrimSpace(secret))
			payload["timestamp"] = ts
			payload["sign"] = sig
		}
		return payload, nil

	case channelDingTalk:
		return map[string]any{
			"msgtype": "markdown",
			"markdown": map[string]any{
				"title": title,
				"text":  fmt.Sprintf("### %s\n\n%s\n\n> %s", title, summary, meta),
			},
		}, nil

	case channelWeCom:
		return map[string]any{
			"msgtype": "markdown",
			"markdown": map[string]any{
				"content": fmt.Sprintf("### %s\n%s\n> %s", title, summary, meta),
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

func appendDingTalkSign(rawURL, secret string) string {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return rawURL
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	ts, sig := signDingTalk(time.Now().UnixMilli(), secret)
	q := u.Query()
	q.Set("timestamp", ts)
	q.Set("sign", sig)
	u.RawQuery = q.Encode()
	return u.String()
}

func (n *notifyPlugin) sendToChannel(ctx context.Context, kind channelKind, title, summary, branch, provider string) deliveryRecord {
	start := time.Now()
	n.mu.RLock()
	chCfg := n.channels[kind]
	client := n.client
	n.mu.RUnlock()

	rec := deliveryRecord{
		Time:    start.UTC(),
		Channel: kind,
		Title:   title,
	}

	if err := n.validateWebhookURL(kind, chCfg.WebhookURL); err != nil {
		rec.Detail = err.Error()
		n.recordDelivery(ctx, rec)
		return rec
	}
	payload, err := buildChannelPayload(kind, title, summary, branch, provider, chCfg.Secret)
	if err != nil {
		rec.Detail = err.Error()
		n.recordDelivery(ctx, rec)
		return rec
	}

	targetURL := strings.TrimSpace(chCfg.WebhookURL)
	if kind == channelDingTalk && strings.TrimSpace(chCfg.Secret) != "" {
		targetURL = appendDingTalkSign(targetURL, chCfg.Secret)
	}

	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		rec.Detail = err.Error()
		n.recordDelivery(ctx, rec)
		return rec
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	rec.LatencyMs = time.Since(start).Milliseconds()
	if err != nil {
		rec.Detail = truncateRunes(err.Error(), 72)
		n.recordDelivery(ctx, rec)
		return rec
	}
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	rec.StatusCode = resp.StatusCode

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		// Check platform-level JSON error codes (Feishu/DingTalk/WeCom return HTTP 200 with non-zero code/errcode).
		if apiErr := inspectPlatformAPIError(kind, respBody); apiErr != "" {
			rec.OK = false
			rec.Detail = apiErr
		} else {
			rec.OK = true
			rec.Detail = fmt.Sprintf("HTTP %d · %dms", resp.StatusCode, rec.LatencyMs)
		}
	} else {
		rec.OK = false
		rec.Detail = fmt.Sprintf("HTTP %d", resp.StatusCode)
	}

	n.recordDelivery(ctx, rec)
	return rec
}

func inspectPlatformAPIError(kind channelKind, body []byte) string {
	if len(body) == 0 || (kind != channelFeishu && kind != channelDingTalk && kind != channelWeCom) {
		return ""
	}
	var res struct {
		Code    int    `json:"code"`
		Msg     string `json:"msg"`
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if json.Unmarshal(body, &res) != nil {
		return ""
	}
	if res.Code != 0 {
		return fmt.Sprintf("code %d: %s", res.Code, truncateRunes(res.Msg, 48))
	}
	if res.ErrCode != 0 {
		return fmt.Sprintf("errcode %d: %s", res.ErrCode, truncateRunes(res.ErrMsg, 48))
	}
	return ""
}

func (n *notifyPlugin) recordDelivery(ctx context.Context, rec deliveryRecord) {
	n.mu.Lock()
	if rec.OK {
		n.stats.Sent++
		n.stats.Last = fmt.Sprintf("%s · %s", channelMetaByID(rec.Channel).NameZH, truncateRunes(rec.Title, 24))
	} else {
		n.stats.Failed++
	}
	if ch, ok := n.channels[rec.Channel]; ok {
		ch.LastSentAt = rec.Time
		if rec.OK {
			ch.LastStatus = "ok"
			ch.LastError = ""
		} else {
			ch.LastStatus = "error"
			ch.LastError = rec.Detail
		}
		n.channels[rec.Channel] = ch
	}
	n.history = append([]deliveryRecord{rec}, n.history...)
	if len(n.history) > maxHistoryRecords {
		n.history = n.history[:maxHistoryRecords]
	}
	n.mu.Unlock()
	n.savePersisted(ctx)
}

func (n *notifyPlugin) dispatchAlert(ctx context.Context, title, summary, branch, provider string) (sent, failed int) {
	n.mu.RLock()
	active := make([]channelKind, 0, len(allChannels))
	for _, meta := range allChannels {
		if ch, ok := n.channels[meta.ID]; ok && ch.isActive() {
			active = append(active, meta.ID)
		}
	}
	prefix := strings.TrimSpace(n.triggers.TitlePrefix)
	n.mu.RUnlock()

	if prefix != "" && !strings.HasPrefix(title, prefix) {
		title = prefix + " " + title
	}
	for _, kind := range active {
		rec := n.sendToChannel(ctx, kind, title, summary, branch, provider)
		if rec.OK {
			sent++
		} else {
			failed++
		}
	}
	return sent, failed
}

func matchesRepoFilter(repoName, filter string) bool {
	filter = strings.TrimSpace(filter)
	if filter == "" {
		return true
	}
	repoLower := strings.ToLower(strings.TrimSpace(repoName))
	if repoLower == "" {
		return false
	}
	for _, part := range strings.FieldsFunc(filter, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == '\n'
	}) {
		tok := strings.ToLower(strings.TrimSpace(part))
		if tok != "" && strings.Contains(repoLower, tok) {
			return true
		}
	}
	return false
}

func isErrorOutcome(outcome string) bool {
	o := strings.ToLower(strings.TrimSpace(outcome))
	return strings.Contains(o, "err") || strings.Contains(o, "fail") || strings.Contains(o, "cancel") || strings.Contains(o, "abort") || strings.Contains(o, "timeout")
}

func (n *notifyPlugin) handleHook(ctx context.Context, req sidecar.HookRequest) (*sidecar.HookDecision, error) {
	n.mu.RLock()
	trig := n.triggers
	activeCount := 0
	for _, ch := range n.channels {
		if ch.isActive() {
			activeCount++
		}
	}
	n.mu.RUnlock()

	if activeCount == 0 {
		return &sidecar.HookDecision{Allow: true}, nil
	}
	if !matchesRepoFilter(fallback(req.RepoName, req.ThreadID), trig.RepoFilter) {
		return &sidecar.HookDecision{Allow: true}, nil
	}

	switch req.Stage {
	case "on_turn_completed":
		if trig.NotifyOnTurn {
			outcome := fallback(req.Outcome, "completed")
			if trig.OnlyOnError && !isErrorOutcome(outcome) {
				return &sidecar.HookDecision{Allow: true}, nil
			}
			title := fmt.Sprintf("Turn %s", titleWord(outcome))
			summary := fmt.Sprintf("Worktree `%s` finished turn (%s).", fallback(req.RepoName, req.ThreadID), outcome)
			n.dispatchAlert(ctx, title, summary, req.Branch, req.Provider)
		}
	case "pre_create_pr":
		if trig.NotifyOnPR {
			title := "Pull Request Ready"
			summary := fmt.Sprintf("Creating PR for `%s` targeting `%s`.", fallback(req.RepoName, req.Branch), fallback(req.BaseBranch, "main"))
			n.dispatchAlert(ctx, title, summary, req.Branch, req.Provider)
		}
	}
	return &sidecar.HookDecision{Allow: true}, nil
}

func fallback(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return strings.TrimSpace(v)
}

func titleWord(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
