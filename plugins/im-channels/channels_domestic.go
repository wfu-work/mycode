package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ==================== 1. WECHAT (iLink QR + Long Poll + Custom SSE Bridge) ====================

const (
	defaultWeChatILinkBase = "https://ilinkai.weixin.qq.com"
	weixinProtocolVersion  = "2.4.6"
	weixinClientVersion    = "132102" // (2 << 16) | (4 << 8) | 6
)

func weixinBaseInfo() map[string]any {
	return map[string]any{
		"channel_version": weixinProtocolVersion,
		"bot_agent":       "MyCode/2.0.1",
	}
}

func weixinCommonHeaders() map[string]string {
	return map[string]string{
		"Accept":                  "application/json",
		"iLink-App-Id":            "bot",
		"iLink-App-ClientVersion": weixinClientVersion,
	}
}

func weixinAuthHeaders(token string) map[string]string {
	var uinRaw [4]byte
	_, _ = rand.Read(uinRaw[:])
	uin := base64.StdEncoding.EncodeToString([]byte(strconv.FormatUint(uint64(binary.BigEndian.Uint32(uinRaw[:])), 10)))
	h := weixinCommonHeaders()
	h["Content-Type"] = "application/json"
	h["AuthorizationType"] = "ilink_bot_token"
	h["X-WECHAT-UIN"] = uin
	if tok := strings.TrimSpace(token); tok != "" {
		h["Authorization"] = "Bearer " + tok
	}
	return h
}

func isWeChatILinkEndpoint(base string, bot *BotConfig) bool {
	low := strings.ToLower(strings.TrimSpace(base))
	if strings.Contains(low, "ilinkai.weixin.qq.com") || strings.Contains(low, "weixin.qq.com") || strings.Contains(low, "ilink") {
		return true
	}
	if bot != nil && (strings.Contains(bot.Transport, "iLink") || strings.HasSuffix(bot.BotUserID, "@im.bot")) {
		return true
	}
	return false
}

// checkWeChatILinkRejection inspects WeChat iLink JSON `ret` and `errcode` fields.
// iLink often returns HTTP 200 with a non-zero `ret` or `errcode` (e.g. -14 = stale token).
func checkWeChatILinkRejection(raw []byte) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	var env map[string]any
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil
	}
	errMsg, _ := env["errmsg"].(string)
	for _, field := range []string{"errcode", "ret"} {
		v, ok := env[field]
		if !ok || v == nil {
			continue
		}
		codeStr := strings.TrimSpace(fmt.Sprintf("%v", v))
		if codeStr == "" || codeStr == "0" || codeStr == "0.0" {
			continue
		}
		if codeStr == "-14" {
			return errors.New("微信登录凭据已失效（-14），请移除机器人后重新扫码接入")
		}
		if errMsg != "" {
			return fmt.Errorf("微信 iLink 拒绝请求 (%s=%s): %s", field, codeStr, errMsg)
		}
		return fmt.Errorf("微信 iLink 拒绝请求 (%s=%s)", field, codeStr)
	}
	return nil
}

func isTimeoutErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), "timeout")
}

func (b *imBridge) doJSONWithClient(ctx context.Context, cli *http.Client, method, rawURL string, headers map[string]string, payload any) ([]byte, error) {
	if err := b.validateOutboundURL(rawURL); err != nil {
		return nil, err
	}
	if cli == nil {
		cli = b.client
	}
	var bodyReader io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, bodyReader)
	if err != nil {
		return nil, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := cli.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode >= 300 {
		return respBody, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	return respBody, nil
}

func wxCtxKey(botID, userID string) string {
	return strings.TrimSpace(botID) + "|" + strings.TrimSpace(userID)
}

func (b *imBridge) setWeChatContextToken(ctx context.Context, botID, userID, token string) {
	tok := strings.TrimSpace(token)
	if tok == "" || strings.TrimSpace(userID) == "" {
		return
	}
	b.mu.Lock()
	b.wxContextTokens[wxCtxKey(botID, userID)] = tok
	b.wxContextTokens[wxCtxKey("", userID)] = tok
	b.mu.Unlock()
	b.saveWeChatState(ctx)
}

func (b *imBridge) getWeChatContextToken(botID, userID string) string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if tok := b.wxContextTokens[wxCtxKey(botID, userID)]; tok != "" {
		return tok
	}
	return b.wxContextTokens[wxCtxKey("", userID)]
}

func (b *imBridge) markWeChatMsgSeen(msgID string) bool {
	id := strings.TrimSpace(msgID)
	if id == "" {
		return false
	}
	now := time.Now().UTC()
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, exists := b.wxSeenMsgIDs[id]; exists {
		return true
	}
	b.wxSeenMsgIDs[id] = now
	if len(b.wxSeenMsgIDs) > 1000 {
		cutoff := now.Add(-15 * time.Minute)
		for k, ts := range b.wxSeenMsgIDs {
			if ts.Before(cutoff) {
				delete(b.wxSeenMsgIDs, k)
			}
		}
	}
	return false
}

func (b *imBridge) startWeChatQR(ctx context.Context, sess *QRSession) error {
	base := b.platformBaseURL(platformWeChat, defaultWeChatILinkBase)
	raw, err := b.doJSON(ctx, http.MethodGet, base+"/ilink/bot/get_bot_qrcode?bot_type=3", weixinCommonHeaders(), nil)
	if err != nil {
		return fmt.Errorf("获取微信扫码会话失败: %w", err)
	}
	if err := checkWeChatILinkRejection(raw); err != nil {
		return err
	}
	var resp struct {
		QRCode           string `json:"qrcode"`
		QRCodeImgContent string `json:"qrcode_img_content"`
		ErrMsg           string `json:"errmsg"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return fmt.Errorf("解析微信二维码响应失败: %w", err)
	}
	content := strings.TrimSpace(resp.QRCodeImgContent)
	if content == "" {
		content = strings.TrimSpace(resp.QRCode)
	}
	if content == "" {
		if resp.ErrMsg != "" {
			return errors.New(resp.ErrMsg)
		}
		return errors.New("微信 iLink 未返回有效二维码内容")
	}
	dataURI, err := encodeQRPNGDataURI(content)
	if err != nil {
		return err
	}
	sess.State = "qr_ready"
	sess.QRURL = content
	sess.QRDataURI = dataURI
	sess.SessionToken = resp.QRCode
	sess.PollEndpoint = base + "/ilink/bot/get_qrcode_status?qrcode=" + url.QueryEscape(resp.QRCode)
	sess.StatusMessage = "请使用微信扫一扫下方二维码并确认登录"
	sess.ExpiresAt = time.Now().UTC().Add(5 * time.Minute)
	return nil
}

func (b *imBridge) pollWeChatQRStep(ctx context.Context, sess *QRSession) (done bool, bot *BotConfig, err error) {
	raw, err := b.doJSON(ctx, http.MethodGet, sess.PollEndpoint, weixinCommonHeaders(), nil)
	if err != nil {
		return false, nil, err
	}
	var resp struct {
		Status   string `json:"status"`
		BotToken string `json:"bot_token"`
		BaseURL  string `json:"baseurl"`
		BotID    string `json:"ilink_bot_id"`
		UserID   string `json:"ilink_user_id"`
		BotName  string `json:"bot_name"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return false, nil, err
	}
	switch strings.ToLower(strings.TrimSpace(resp.Status)) {
	case "scaned", "scanned":
		sess.State = "scanned"
		sess.StatusMessage = "已扫码，请在手机微信上点击确认登录…"
		return false, nil, nil
	case "confirmed":
		name := strings.TrimSpace(resp.BotName)
		if name == "" {
			name = "微信机器人"
		}
		endpoint := strings.TrimRight(strings.TrimSpace(resp.BaseURL), "/")
		if endpoint == "" {
			endpoint = defaultWeChatILinkBase
		}
		created := BotConfig{
			Platform:         platformWeChat,
			Name:             name,
			Enabled:          true,
			AppID:            endpoint,
			Secret:           strings.TrimSpace(resp.BotToken),
			BotUserID:        strings.TrimSpace(resp.BotID),
			Transport:        "iLink 长轮询",
			ForwardApprovals: true,
			Access:           defaultAccessPolicy(platformWeChat),
		}
		if resp.UserID != "" {
			created.Access.DMAllowlist = []string{resp.UserID}
		}
		return true, &created, nil
	case "expired":
		sess.State = "expired"
		sess.StatusMessage = "二维码已过期，请点击刷新二维码重试"
		return true, nil, errors.New("qr expired")
	default:
		return false, nil, nil
	}
}

func (b *imBridge) checkWeChatConnection(ctx context.Context, bot BotConfig) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(bot.AppID), "/")
	if base == "" {
		base = b.platformBaseURL(platformWeChat, defaultWeChatILinkBase)
	}
	if isWeChatILinkEndpoint(base, &bot) {
		if strings.TrimSpace(bot.Secret) == "" {
			return "", errors.New("缺少微信 iLink Bot Token，请扫码接入")
		}
		raw, err := b.doJSON(ctx, http.MethodPost, base+"/ilink/bot/msg/notifystart", weixinAuthHeaders(bot.Secret), map[string]any{
			"base_info": weixinBaseInfo(),
		})
		if err != nil {
			return "", err
		}
		if err := checkWeChatILinkRejection(raw); err != nil {
			return "", err
		}
		id := strings.TrimSpace(bot.BotUserID)
		if id != "" {
			return "微信 iLink 长轮询正常 · " + id, nil
		}
		return "微信 iLink 长轮询正常", nil
	}
	headers := map[string]string{"Accept": "application/json"}
	if bot.Secret != "" {
		headers["Authorization"] = "Bearer " + bot.Secret
	}
	_, err := b.doJSON(ctx, http.MethodGet, base+"/health", headers, nil)
	if err != nil {
		return "", err
	}
	return "微信桥接服务连通正常", nil
}

func (b *imBridge) runWeChatLoop(ctx context.Context, bot BotConfig) {
	base := strings.TrimRight(strings.TrimSpace(bot.AppID), "/")
	if base == "" {
		base = b.platformBaseURL(platformWeChat, defaultWeChatILinkBase)
	}
	if isWeChatILinkEndpoint(base, &bot) {
		b.runWeChatILinkLoop(ctx, bot, base)
		return
	}

	// Custom SSE bridge mode (e.g. local bridge exposing /events).
	backoff := 2 * time.Second
	for ctx.Err() == nil {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/events", nil)
		if err != nil {
			b.setBotStatus(bot.ID, "error", err.Error(), "")
			return
		}
		req.Header.Set("Accept", "text/event-stream")
		if bot.Secret != "" {
			req.Header.Set("Authorization", "Bearer "+bot.Secret)
		}
		resp, err := b.client.Do(req)
		if err != nil {
			b.setBotStatus(bot.ID, "error", err.Error(), "")
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		backoff = 2 * time.Second
		b.setBotStatus(bot.ID, "running", "", bot.Name)
		_, _ = b.ConsumeSSE(ctx, resp.Body)
		_ = resp.Body.Close()
		if !sleepCtx(ctx, 2*time.Second) {
			return
		}
	}
}

func (b *imBridge) runWeChatILinkLoop(ctx context.Context, bot BotConfig, base string) {
	// 1. Activate iLink message routing via notifystart.
	if raw, err := b.doJSON(ctx, http.MethodPost, base+"/ilink/bot/msg/notifystart", weixinAuthHeaders(bot.Secret), map[string]any{
		"base_info": weixinBaseInfo(),
	}); err != nil {
		b.setBotStatus(bot.ID, "error", "notifystart: "+err.Error(), "")
	} else if err := checkWeChatILinkRejection(raw); err != nil {
		b.setBotStatus(bot.ID, "error", err.Error(), "")
	} else {
		b.setBotStatus(bot.ID, "running", "", bot.BotUserID)
	}

	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = b.doJSON(stopCtx, http.MethodPost, base+"/ilink/bot/msg/notifystop", weixinAuthHeaders(bot.Secret), map[string]any{
			"base_info": weixinBaseInfo(),
		})
	}()

	b.mu.RLock()
	cursor := b.wxCursors[bot.ID]
	b.mu.RUnlock()

	backoff := 2 * time.Second
	for ctx.Err() == nil {
		raw, err := b.doJSONWithClient(ctx, b.longPollClient, http.MethodPost, base+"/ilink/bot/getupdates", weixinAuthHeaders(bot.Secret), map[string]any{
			"get_updates_buf": cursor,
			"base_info":       weixinBaseInfo(),
		})
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			// Normal 35s long-poll idle timeout returns empty batch without error backoff.
			if isTimeoutErr(err) {
				b.setBotStatus(bot.ID, "running", "", bot.BotUserID)
				continue
			}
			b.setBotStatus(bot.ID, "error", err.Error(), "")
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		if err := checkWeChatILinkRejection(raw); err != nil {
			b.setBotStatus(bot.ID, "error", err.Error(), "")
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}

		backoff = 2 * time.Second
		b.setBotStatus(bot.ID, "running", "", bot.BotUserID)

		var resp struct {
			GetUpdatesBuf string `json:"get_updates_buf"`
			Msgs          []struct {
				MessageID    any    `json:"message_id"`
				ClientID     string `json:"client_id"`
				FromUserID   string `json:"from_user_id"`
				MessageType  int    `json:"message_type"`
				ContextToken string `json:"context_token"`
				ItemList     []struct {
					Type     int `json:"type"`
					TextItem *struct {
						Text string `json:"text"`
					} `json:"text_item"`
					VoiceItem *struct {
						Text string `json:"text"`
					} `json:"voice_item"`
				} `json:"item_list"`
			} `json:"msgs"`
		}
		if json.Unmarshal(raw, &resp) == nil {
			if resp.GetUpdatesBuf != "" && resp.GetUpdatesBuf != cursor {
				cursor = resp.GetUpdatesBuf
				b.mu.Lock()
				b.wxCursors[bot.ID] = cursor
				b.mu.Unlock()
				b.saveWeChatState(ctx)
			}
			for _, m := range resp.Msgs {
				// Skip outbound bot echoes (message_type == 2).
				if m.MessageType == 2 {
					continue
				}
				fromUser := strings.TrimSpace(m.FromUserID)
				if fromUser == "" {
					continue
				}
				msgKey := strings.TrimSpace(fmt.Sprintf("%v", m.MessageID))
				if msgKey == "" || msgKey == "<nil>" {
					msgKey = strings.TrimSpace(m.ClientID)
				}
				if msgKey != "" && b.markWeChatMsgSeen(bot.ID+":"+msgKey) {
					continue
				}
				if m.ContextToken != "" {
					b.setWeChatContextToken(ctx, bot.ID, fromUser, m.ContextToken)
				}
				var texts []string
				for _, it := range m.ItemList {
					if it.TextItem != nil && strings.TrimSpace(it.TextItem.Text) != "" {
						texts = append(texts, strings.TrimSpace(it.TextItem.Text))
					} else if it.VoiceItem != nil && strings.TrimSpace(it.VoiceItem.Text) != "" {
						texts = append(texts, strings.TrimSpace(it.VoiceItem.Text))
					}
				}
				if len(texts) == 0 {
					continue
				}
				// Dispatch asynchronously so long-running turns never block getupdates polling.
				inbound := InboundMessage{
					BotID:    bot.ID,
					Channel:  platformWeChat,
					ChatID:   fromUser,
					SenderID: fromUser,
					Text:     strings.Join(texts, "\n"),
				}
				go func(im InboundMessage) {
					_, _ = b.HandleInbound(ctx, im)
				}(inbound)
			}
		}
	}
}

func (b *imBridge) sendWeChatTyping(ctx context.Context, bot *BotConfig, toUserID string, status int) error {
	if bot == nil || strings.TrimSpace(toUserID) == "" {
		return nil
	}
	base := strings.TrimRight(strings.TrimSpace(bot.AppID), "/")
	if base == "" {
		base = b.platformBaseURL(platformWeChat, defaultWeChatILinkBase)
	}
	if !isWeChatILinkEndpoint(base, bot) || strings.TrimSpace(bot.Secret) == "" {
		return nil
	}
	tKey := wxCtxKey(bot.ID, toUserID)
	b.mu.RLock()
	ticket := b.wxTypingTickets[tKey]
	b.mu.RUnlock()
	if ticket == "" {
		cfgBody := map[string]any{
			"ilink_user_id": toUserID,
			"base_info":     weixinBaseInfo(),
		}
		if ct := b.getWeChatContextToken(bot.ID, toUserID); ct != "" {
			cfgBody["context_token"] = ct
		}
		raw, err := b.doJSON(ctx, http.MethodPost, base+"/ilink/bot/getconfig", weixinAuthHeaders(bot.Secret), cfgBody)
		if err != nil {
			return err
		}
		var resp struct {
			TypingTicket string `json:"typing_ticket"`
		}
		if json.Unmarshal(raw, &resp) == nil && strings.TrimSpace(resp.TypingTicket) != "" {
			ticket = strings.TrimSpace(resp.TypingTicket)
			b.mu.Lock()
			b.wxTypingTickets[tKey] = ticket
			b.mu.Unlock()
		}
	}
	if ticket == "" {
		return nil
	}
	_, err := b.doJSON(ctx, http.MethodPost, base+"/ilink/bot/sendtyping", weixinAuthHeaders(bot.Secret), map[string]any{
		"ilink_user_id": toUserID,
		"typing_ticket": ticket,
		"status":        status,
		"base_info":     weixinBaseInfo(),
	})
	return err
}

func (b *imBridge) sendWeChatText(ctx context.Context, bot *BotConfig, chatID, text string) error {
	base := ""
	tok := ""
	botID := ""
	if bot != nil {
		botID = bot.ID
		base = strings.TrimRight(strings.TrimSpace(bot.AppID), "/")
		tok = strings.TrimSpace(bot.Secret)
	}
	if base == "" {
		b.mu.RLock()
		base = b.cfg.WeChatBridgeURL
		if tok == "" {
			tok = b.cfg.WeChatToken
		}
		b.mu.RUnlock()
	}
	if base == "" {
		return errors.New("wechat bridge/iLink endpoint is not configured")
	}
	if isWeChatILinkEndpoint(base, bot) {
		msgObj := map[string]any{
			"from_user_id":  "",
			"to_user_id":    chatID,
			"client_id":     "mycode-" + newShortID("wx"),
			"message_type":  2,
			"message_state": 2,
			"item_list": []map[string]any{
				{"type": 1, "text_item": map[string]any{"text": text}},
			},
		}
		if ct := b.getWeChatContextToken(botID, chatID); ct != "" {
			msgObj["context_token"] = ct
		}
		raw, err := b.doJSON(ctx, http.MethodPost, base+"/ilink/bot/sendmessage", weixinAuthHeaders(tok), map[string]any{
			"msg":       msgObj,
			"base_info": weixinBaseInfo(),
		})
		if err != nil {
			return err
		}
		return checkWeChatILinkRejection(raw)
	}
	headers := map[string]string{}
	if tok != "" {
		headers["Authorization"] = "Bearer " + tok
	}
	return b.postJSON(ctx, base+"/send", headers, map[string]any{
		"chat_id": chatID,
		"text":    text,
	})
}

// ==================== 2. FEISHU / LARK (QR Registration + WS Long Connection + Cards) ====================

func (b *imBridge) feishuDomain(bot *BotConfig) string {
	if bot != nil && strings.TrimSpace(bot.Extra) != "" {
		return strings.TrimRight(strings.TrimSpace(bot.Extra), "/")
	}
	return b.platformBaseURL(platformFeishu, "https://open.feishu.cn")
}

func (b *imBridge) feishuAccountsDomain(bot *BotConfig) string {
	dom := b.feishuDomain(bot)
	if strings.Contains(dom, "larksuite.com") {
		return "https://accounts.larksuite.com"
	}
	if strings.Contains(dom, "open.feishu.cn") {
		return "https://accounts.feishu.cn"
	}
	return dom // mock server in tests
}

func (b *imBridge) startFeishuQR(ctx context.Context, sess *QRSession) error {
	accBase := b.feishuAccountsDomain(nil)
	form := url.Values{
		"action": {"init"},
	}
	if err := b.validateOutboundURL(accBase + "/oauth/v1/app/registration"); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, accBase+"/oauth/v1/app/registration", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := b.client.Do(req)
	if err != nil {
		return fmt.Errorf("初始化飞书扫码建应用失败: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("飞书扫码注册接口返回 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var out struct {
		DeviceCode              string `json:"device_code"`
		VerificationURIComplete string `json:"verification_uri_complete"`
		VerificationURI         string `json:"verification_uri"`
		ExpiresIn               int    `json:"expires_in"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	qrTarget := strings.TrimSpace(out.VerificationURIComplete)
	if qrTarget == "" {
		qrTarget = strings.TrimSpace(out.VerificationURI)
	}
	if qrTarget == "" || out.DeviceCode == "" {
		return errors.New("飞书开放平台未返回有效扫码链接")
	}
	dataURI, err := encodeQRPNGDataURI(qrTarget)
	if err != nil {
		return err
	}
	ttl := 300
	if out.ExpiresIn > 0 {
		ttl = out.ExpiresIn
	}
	sess.State = "qr_ready"
	sess.QRURL = qrTarget
	sess.QRDataURI = dataURI
	sess.SessionToken = out.DeviceCode
	sess.PollEndpoint = accBase + "/oauth/v1/app/registration"
	sess.StatusMessage = "请使用飞书 App 扫码确认创建并授权机器人应用"
	sess.ExpiresAt = time.Now().UTC().Add(time.Duration(ttl) * time.Second)
	return nil
}

func (b *imBridge) pollFeishuQRStep(ctx context.Context, sess *QRSession) (done bool, bot *BotConfig, err error) {
	form := url.Values{
		"action":      {"poll"},
		"device_code": {sess.SessionToken},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sess.PollEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return false, nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := b.client.Do(req)
	if err != nil {
		return false, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out struct {
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
		AppName      string `json:"app_name"`
		Error        string `json:"error"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return false, nil, err
	}
	if out.ClientID != "" && out.ClientSecret != "" {
		name := strings.TrimSpace(out.AppName)
		if name == "" {
			name = "飞书机器人"
		}
		created := BotConfig{
			Platform:         platformFeishu,
			Name:             name,
			Enabled:          true,
			AppID:            out.ClientID,
			Secret:           out.ClientSecret,
			Extra:            b.feishuDomain(nil),
			Transport:        "长连接",
			ForwardApprovals: true,
			Access:           defaultAccessPolicy(platformFeishu),
		}
		return true, &created, nil
	}
	switch strings.ToLower(strings.TrimSpace(out.Error)) {
	case "authorization_pending", "slow_down", "":
		return false, nil, nil
	case "expired_token":
		sess.State = "expired"
		sess.StatusMessage = "飞书二维码已过期，请点击刷新"
		return true, nil, errors.New("expired_token")
	case "access_denied":
		sess.State = "error"
		sess.StatusMessage = "已取消飞书应用授权"
		return true, nil, errors.New("access_denied")
	default:
		return false, nil, errors.New(out.Error)
	}
}

func (b *imBridge) feishuTenantToken(ctx context.Context, bot *BotConfig) (string, error) {
	if bot == nil || strings.TrimSpace(bot.AppID) == "" || strings.TrimSpace(bot.Secret) == "" {
		return "", errors.New("飞书 App ID 和 App Secret 不能为空")
	}
	dom := b.feishuDomain(bot)
	raw, err := b.doJSON(ctx, http.MethodPost, dom+"/open-apis/auth/v3/tenant_access_token/internal", nil, map[string]any{
		"app_id":     bot.AppID,
		"app_secret": bot.Secret,
	})
	if err != nil {
		return "", err
	}
	var resp struct {
		Code              int    `json:"code"`
		Msg               string `json:"msg"`
		TenantAccessToken string `json:"tenant_access_token"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return "", err
	}
	if resp.Code != 0 || resp.TenantAccessToken == "" {
		return "", fmt.Errorf("飞书鉴权失败 (%d): %s", resp.Code, resp.Msg)
	}
	return resp.TenantAccessToken, nil
}

func (b *imBridge) checkFeishuConnection(ctx context.Context, bot BotConfig) (string, error) {
	if strings.HasPrefix(bot.AppID, "http://") || strings.HasPrefix(bot.AppID, "https://") {
		if err := b.validateOutboundURL(bot.AppID); err != nil {
			return "", err
		}
		return "飞书 Webhook 地址已就绪", nil
	}
	tok, err := b.feishuTenantToken(ctx, &bot)
	if err != nil {
		return "", err
	}
	dom := b.feishuDomain(&bot)
	raw, err := b.doJSON(ctx, http.MethodGet, dom+"/open-apis/bot/v3/info/", map[string]string{
		"Authorization": "Bearer " + tok,
	}, nil)
	if err == nil {
		var info struct {
			Bot struct {
				AppName string `json:"app_name"`
				OpenID  string `json:"open_id"`
			} `json:"bot"`
		}
		if json.Unmarshal(raw, &info) == nil && info.Bot.AppName != "" {
			return "飞书长连接就绪 · " + info.Bot.AppName, nil
		}
	}
	return "飞书应用凭据校验通过", nil
}

func (b *imBridge) runFeishuLoop(ctx context.Context, bot BotConfig) {
	if strings.HasPrefix(bot.AppID, "http://") || strings.HasPrefix(bot.AppID, "https://") {
		b.setBotStatus(bot.ID, "running", "", "Webhook")
		<-ctx.Done()
		return
	}
	backoff := 2 * time.Second
	for ctx.Err() == nil {
		dom := b.feishuDomain(&bot)
		raw, err := b.doJSON(ctx, http.MethodPost, dom+"/callback/ws/endpoint", nil, map[string]any{
			"AppID":     bot.AppID,
			"AppSecret": bot.Secret,
		})
		if err != nil {
			b.setBotStatus(bot.ID, "error", err.Error(), "")
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		var ep struct {
			Code int    `json:"code"`
			Msg  string `json:"msg"`
			Data struct {
				URL string `json:"URL"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &ep); err != nil || ep.Code != 0 || ep.Data.URL == "" {
			msg := ep.Msg
			if msg == "" {
				msg = "未返回飞书 WS 端点"
			}
			b.setBotStatus(bot.ID, "error", msg, "")
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}

		ws, err := dialWebSocket(ctx, ep.Data.URL, nil)
		if err != nil {
			b.setBotStatus(bot.ID, "error", err.Error(), "")
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		backoff = 2 * time.Second
		b.setBotStatus(bot.ID, "running", "", bot.Name)

		pingDone := make(chan struct{})
		go func() {
			tk := time.NewTicker(45 * time.Second)
			defer tk.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-pingDone:
					return
				case <-tk.C:
					_ = ws.WritePing(nil)
				}
			}
		}()

		for ctx.Err() == nil {
			op, data, err := ws.ReadMessage(ctx)
			if err != nil {
				break
			}
			// Handle either JSON event envelopes (mock/text) or binary Feishu protobuf frames.
			payload := data
			if op == wsOpBinary {
				if extracted := extractJSONFromProtobufFrame(data); len(extracted) > 0 {
					payload = extracted
				}
			}
			b.handleFeishuEventPayload(ctx, bot, payload)
		}
		close(pingDone)
		_ = ws.Close()
		if !sleepCtx(ctx, 2*time.Second) {
			return
		}
	}
}

// extractJSONFromProtobufFrame locates the UTF-8 JSON payload field embedded inside a
// Feishu binary pbbp2.Frame without requiring external protobuf codegen dependencies.
func extractJSONFromProtobufFrame(raw []byte) []byte {
	start := bytes.IndexByte(raw, '{')
	end := bytes.LastIndexByte(raw, '}')
	if start >= 0 && end > start {
		cand := raw[start : end+1]
		if json.Valid(cand) {
			return cand
		}
	}
	return nil
}

func (b *imBridge) handleFeishuEventPayload(ctx context.Context, bot BotConfig, payload []byte) {
	var ev struct {
		Header struct {
			EventType string `json:"event_type"`
		} `json:"header"`
		Event struct {
			Sender struct {
				SenderID struct {
					OpenID string `json:"open_id"`
				} `json:"sender_id"`
				SenderType string `json:"sender_type"`
			} `json:"sender"`
			Message struct {
				ChatID      string `json:"chat_id"`
				ChatType    string `json:"chat_type"`
				MessageType string `json:"message_type"`
				Content     string `json:"content"`
				Mentions    []struct {
					Key string `json:"key"`
				} `json:"mentions"`
			} `json:"message"`
		} `json:"event"`
	}
	if json.Unmarshal(payload, &ev) != nil || ev.Event.Message.ChatID == "" {
		return
	}
	text := ev.Event.Message.Content
	var textContent struct {
		Text string `json:"text"`
	}
	if json.Unmarshal([]byte(ev.Event.Message.Content), &textContent) == nil && textContent.Text != "" {
		text = textContent.Text
	}
	for _, m := range ev.Event.Message.Mentions {
		if m.Key != "" {
			text = strings.ReplaceAll(text, m.Key, "")
		}
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	_, _ = b.HandleInbound(ctx, InboundMessage{
		BotID:       bot.ID,
		Channel:     platformFeishu,
		ChatID:      ev.Event.Message.ChatID,
		SenderID:    ev.Event.Sender.SenderID.OpenID,
		IsGroup:     ev.Event.Message.ChatType == "group",
		IsMentioned: len(ev.Event.Message.Mentions) > 0,
		IsFromBot:   ev.Event.Sender.SenderType == "app",
		Text:        text,
	})
}

func (b *imBridge) sendFeishuText(ctx context.Context, bot *BotConfig, chatID, text string) error {
	endpoint := ""
	if bot != nil {
		endpoint = strings.TrimSpace(bot.AppID)
	}
	if endpoint == "" {
		b.mu.RLock()
		endpoint = b.cfg.FeishuEndpoint
		b.mu.RUnlock()
	}
	if endpoint == "" {
		return errors.New("feishu bot app_id / webhook is not configured")
	}
	// Legacy / Webhook mode
	if strings.HasPrefix(endpoint, "http://") || strings.HasPrefix(endpoint, "https://") {
		payload := map[string]any{
			"msg_type": "interactive",
			"chat_id":  chatID,
			"card": map[string]any{
				"config": map[string]any{"wide_screen_mode": true},
				"header": map[string]any{
					"title":    map[string]any{"tag": "plain_text", "content": "MyCode Reply"},
					"template": "blue",
				},
				"elements": []map[string]any{
					{"tag": "markdown", "content": text},
				},
			},
		}
		return b.postJSON(ctx, endpoint, nil, payload)
	}

	tok, err := b.feishuTenantToken(ctx, bot)
	if err != nil {
		return err
	}
	dom := b.feishuDomain(bot)
	contentBytes, _ := json.Marshal(map[string]any{
		"config": map[string]any{"wide_screen_mode": true},
		"elements": []map[string]any{
			{"tag": "markdown", "content": text},
		},
	})
	return b.postJSON(ctx, dom+"/open-apis/im/v1/messages?receive_id_type=chat_id", map[string]string{
		"Authorization": "Bearer " + tok,
	}, map[string]any{
		"receive_id": chatID,
		"msg_type":   "interactive",
		"content":    string(contentBytes),
	})
}

func (b *imBridge) sendFeishuAttachment(ctx context.Context, bot *BotConfig, chatID, filePath string) error {
	if bot == nil || strings.HasPrefix(bot.AppID, "http") {
		return errors.New("feishu attachment upload requires App ID + App Secret")
	}
	tok, err := b.feishuTenantToken(ctx, bot)
	if err != nil {
		return err
	}
	dom := b.feishuDomain(bot)
	headers := map[string]string{"Authorization": "Bearer " + tok}
	if isImageFile(filePath) {
		return b.postMultipartFile(ctx, dom+"/open-apis/im/v1/images", headers, map[string]string{"image_type": "message"}, "image", filePath)
	}
	return b.postMultipartFile(ctx, dom+"/open-apis/im/v1/files", headers, map[string]string{"file_type": "stream", "file_name": filepath.Base(filePath)}, "file", filePath)
}

// ==================== 3. DINGTALK (Stream WebSocket + Client ID/Secret) ====================

func (b *imBridge) dingTalkToken(ctx context.Context, bot *BotConfig) (string, error) {
	if bot == nil || strings.TrimSpace(bot.AppID) == "" || strings.TrimSpace(bot.Secret) == "" {
		return "", errors.New("钉钉 Client ID 和 Client Secret 不能为空")
	}
	base := b.platformBaseURL(platformDingTalk, "https://api.dingtalk.com")
	raw, err := b.doJSON(ctx, http.MethodPost, base+"/v1.0/oauth2/accessToken", nil, map[string]any{
		"appKey":    bot.AppID,
		"appSecret": bot.Secret,
	})
	if err != nil {
		return "", err
	}
	var resp struct {
		AccessToken string `json:"accessToken"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil || resp.AccessToken == "" {
		return "", errors.New("钉钉未返回有效 accessToken")
	}
	return resp.AccessToken, nil
}

func (b *imBridge) checkDingTalkConnection(ctx context.Context, bot BotConfig) (string, error) {
	if _, err := b.dingTalkToken(ctx, &bot); err != nil {
		return "", err
	}
	return "钉钉 Stream 凭据校验通过", nil
}

func (b *imBridge) runDingTalkLoop(ctx context.Context, bot BotConfig) {
	backoff := 2 * time.Second
	base := b.platformBaseURL(platformDingTalk, "https://api.dingtalk.com")
	for ctx.Err() == nil {
		raw, err := b.doJSON(ctx, http.MethodPost, base+"/v1.0/gateway/connections/open", nil, map[string]any{
			"clientId":     bot.AppID,
			"clientSecret": bot.Secret,
			"subscriptions": []map[string]any{
				{"type": "CALLBACK", "topic": "/v1.0/im/bot/messages/get"},
			},
			"ua": "mycode-im-channels/2.0.0",
		})
		if err != nil {
			b.setBotStatus(bot.ID, "error", err.Error(), "")
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		var connInfo struct {
			Endpoint string `json:"endpoint"`
			Ticket   string `json:"ticket"`
		}
		if json.Unmarshal(raw, &connInfo) != nil || connInfo.Endpoint == "" {
			b.setBotStatus(bot.ID, "error", "钉钉未返回 Stream 网关地址", "")
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		wsURL := connInfo.Endpoint
		if connInfo.Ticket != "" {
			sep := "?"
			if strings.Contains(wsURL, "?") {
				sep = "&"
			}
			wsURL += sep + "ticket=" + url.QueryEscape(connInfo.Ticket)
		}
		ws, err := dialWebSocket(ctx, wsURL, nil)
		if err != nil {
			b.setBotStatus(bot.ID, "error", err.Error(), "")
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		backoff = 2 * time.Second
		b.setBotStatus(bot.ID, "running", "", bot.Name)

		for ctx.Err() == nil {
			_, data, err := ws.ReadMessage(ctx)
			if err != nil {
				break
			}
			var frame struct {
				Type    string `json:"type"`
				Headers struct {
					MessageID string `json:"messageId"`
					Topic     string `json:"topic"`
				} `json:"headers"`
				Data string `json:"data"`
			}
			if json.Unmarshal(data, &frame) != nil {
				continue
			}
			// Always ACK Stream frames (ping and callback).
			ack, _ := json.Marshal(map[string]any{
				"code":    200,
				"headers": map[string]any{"contentType": "application/json", "messageId": frame.Headers.MessageID},
				"message": "OK",
				"data":    frame.Data,
			})
			_ = ws.WriteText(ack)
			if frame.Type == "CALLBACK" && frame.Data != "" {
				var msg struct {
					ConversationID   string `json:"conversationId"`
					ConversationType string `json:"conversationType"`
					SenderStaffID    string `json:"senderStaffId"`
					SenderNick       string `json:"senderNick"`
					Text             struct {
						Content string `json:"content"`
					} `json:"text"`
				}
				if json.Unmarshal([]byte(frame.Data), &msg) == nil && strings.TrimSpace(msg.Text.Content) != "" {
					_, _ = b.HandleInbound(ctx, InboundMessage{
						BotID:       bot.ID,
						Channel:     platformDingTalk,
						ChatID:      msg.ConversationID,
						SenderID:    msg.SenderStaffID,
						SenderName:  msg.SenderNick,
						IsGroup:     msg.ConversationType == "2",
						IsMentioned: true,
						Text:        msg.Text.Content,
					})
				}
			}
		}
		_ = ws.Close()
		if !sleepCtx(ctx, 2*time.Second) {
			return
		}
	}
}

func (b *imBridge) sendDingTalkText(ctx context.Context, bot *BotConfig, chatID, text string) error {
	tok, err := b.dingTalkToken(ctx, bot)
	if err != nil {
		return err
	}
	base := b.platformBaseURL(platformDingTalk, "https://api.dingtalk.com")
	robotCode := strings.TrimSpace(bot.Extra)
	if robotCode == "" {
		robotCode = bot.AppID
	}
	msgParam, _ := json.Marshal(map[string]string{"title": "MyCode", "text": text})
	return b.postJSON(ctx, base+"/v1.0/robot/groupMessages/send", map[string]string{
		"x-acs-dingtalk-access-token": tok,
	}, map[string]any{
		"robotCode":          robotCode,
		"openConversationId": chatID,
		"msgKey":             "sampleMarkdown",
		"msgParam":           string(msgParam),
	})
}

// ==================== 4. WECOM (AI Bot QR Auth + WebSocket + App API) ====================

const defaultWeComQRBase = "https://work.weixin.qq.com"

func (b *imBridge) startWeComQR(ctx context.Context, sess *QRSession) error {
	base := b.platformBaseURL(platformWeCom, defaultWeComQRBase)
	raw, err := b.doJSON(ctx, http.MethodGet, base+"/ai/qc/generate?source=mycode&plat=1", map[string]string{
		"Accept": "application/json",
	}, nil)
	if err != nil {
		return fmt.Errorf("获取企业微信扫码会话失败: %w", err)
	}
	var resp struct {
		Data struct {
			SCode string `json:"scode"`
			URL   string `json:"url"`
		} `json:"data"`
		SCode string `json:"scode"`
		URL   string `json:"url"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return err
	}
	scode := strings.TrimSpace(resp.Data.SCode)
	if scode == "" {
		scode = strings.TrimSpace(resp.SCode)
	}
	qrURL := strings.TrimSpace(resp.Data.URL)
	if qrURL == "" {
		qrURL = strings.TrimSpace(resp.URL)
	}
	if scode == "" || qrURL == "" {
		return errors.New("企业微信未返回有效扫码链接")
	}
	dataURI, err := encodeQRPNGDataURI(qrURL)
	if err != nil {
		return err
	}
	sess.State = "qr_ready"
	sess.QRURL = qrURL
	sess.QRDataURI = dataURI
	sess.SessionToken = scode
	sess.PollEndpoint = base + "/ai/qc/query_result?scode=" + url.QueryEscape(scode)
	sess.StatusMessage = "请使用企业微信 App 扫码一键创建智能机器人"
	sess.ExpiresAt = time.Now().UTC().Add(5 * time.Minute)
	return nil
}

func (b *imBridge) pollWeComQRStep(ctx context.Context, sess *QRSession) (done bool, bot *BotConfig, err error) {
	raw, err := b.doJSON(ctx, http.MethodGet, sess.PollEndpoint, map[string]string{"Accept": "application/json"}, nil)
	if err != nil {
		return false, nil, err
	}
	var resp struct {
		Data struct {
			Status  string `json:"status"`
			BotInfo struct {
				BotID   string `json:"botid"`
				Secret  string `json:"secret"`
				BotName string `json:"name"`
			} `json:"bot_info"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return false, nil, err
	}
	switch strings.ToLower(strings.TrimSpace(resp.Data.Status)) {
	case "scanned":
		sess.State = "scanned"
		sess.StatusMessage = "已扫码，请在企业微信中确认授权…"
		return false, nil, nil
	case "success", "confirmed":
		name := strings.TrimSpace(resp.Data.BotInfo.BotName)
		if name == "" {
			name = "企业微信智能机器人"
		}
		created := BotConfig{
			Platform:         platformWeCom,
			Name:             name,
			Enabled:          true,
			AppID:            strings.TrimSpace(resp.Data.BotInfo.BotID),
			Secret:           strings.TrimSpace(resp.Data.BotInfo.Secret),
			Transport:        "WebSocket 长连接",
			ForwardApprovals: true,
			Access:           defaultAccessPolicy(platformWeCom),
		}
		return true, &created, nil
	case "expired":
		sess.State = "expired"
		sess.StatusMessage = "企业微信二维码已过期，请点击刷新"
		return true, nil, errors.New("expired")
	default:
		return false, nil, nil
	}
}

func (b *imBridge) checkWeComConnection(ctx context.Context, bot BotConfig) (string, error) {
	if strings.TrimSpace(bot.AppID) == "" || strings.TrimSpace(bot.Secret) == "" {
		return "", errors.New("企业微信 Bot ID 和 Secret 不能为空")
	}
	if strings.HasPrefix(bot.Extra, "http://") || strings.HasPrefix(bot.Extra, "https://") {
		return "企业微信 Webhook / 回调模式就绪", nil
	}
	base := b.platformBaseURL(platformWeCom, "https://qyapi.weixin.qq.com")
	raw, err := b.doJSON(ctx, http.MethodGet, fmt.Sprintf("%s/cgi-bin/gettoken?corpid=%s&corpsecret=%s", base, url.QueryEscape(bot.AppID), url.QueryEscape(bot.Secret)), nil, nil)
	if err != nil {
		return "", err
	}
	var resp struct {
		ErrCode     int    `json:"errcode"`
		ErrMsg      string `json:"errmsg"`
		AccessToken string `json:"access_token"`
	}
	if json.Unmarshal(raw, &resp) == nil && resp.ErrCode == 0 && resp.AccessToken != "" {
		return "企业微信应用凭据校验通过", nil
	}
	if resp.ErrMsg != "" {
		return "", fmt.Errorf("企业微信鉴权失败: %s", resp.ErrMsg)
	}
	return "企业微信智能机器人凭据已配置", nil
}

func (b *imBridge) sendWeComText(ctx context.Context, bot *BotConfig, chatID, text string) error {
	if bot == nil {
		return errors.New("wecom bot not configured")
	}
	if strings.HasPrefix(bot.Extra, "http://") || strings.HasPrefix(bot.Extra, "https://") {
		return b.postJSON(ctx, bot.Extra, nil, map[string]any{
			"msgtype":  "markdown",
			"markdown": map[string]string{"content": text},
		})
	}
	base := b.platformBaseURL(platformWeCom, "https://qyapi.weixin.qq.com")
	raw, err := b.doJSON(ctx, http.MethodGet, fmt.Sprintf("%s/cgi-bin/gettoken?corpid=%s&corpsecret=%s", base, url.QueryEscape(bot.AppID), url.QueryEscape(bot.Secret)), nil, nil)
	if err != nil {
		return err
	}
	var tk struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(raw, &tk); err != nil || tk.AccessToken == "" {
		return errors.New("无法获取企业微信 access_token")
	}
	return b.postJSON(ctx, base+"/cgi-bin/message/send?access_token="+url.QueryEscape(tk.AccessToken), nil, map[string]any{
		"touser":  chatID,
		"msgtype": "markdown",
		"agentid": bot.Extra,
		"markdown": map[string]string{
			"content": text,
		},
	})
}

// ==================== 5. QQ BOT (Gateway v2 WebSocket + AppID/AppSecret) ====================

func (b *imBridge) qqAccessToken(ctx context.Context, bot *BotConfig) (string, error) {
	if bot == nil || strings.TrimSpace(bot.AppID) == "" || strings.TrimSpace(bot.Secret) == "" {
		return "", errors.New("QQ AppID 和 AppSecret 不能为空")
	}
	authURL := b.platformBaseURL(platformQQ, "https://bots.qq.com") + "/app/getAppAccessToken"
	raw, err := b.doJSON(ctx, http.MethodPost, authURL, nil, map[string]any{
		"appId":        bot.AppID,
		"clientSecret": bot.Secret,
	})
	if err != nil {
		return "", err
	}
	var resp struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil || resp.AccessToken == "" {
		return "", errors.New("QQ 开放平台未返回有效 access_token")
	}
	return resp.AccessToken, nil
}

func (b *imBridge) checkQQConnection(ctx context.Context, bot BotConfig) (string, error) {
	tok, err := b.qqAccessToken(ctx, &bot)
	if err != nil {
		return "", err
	}
	apiBase := b.platformBaseURL(platformQQ, "https://api.sgroup.qq.com")
	_, err = b.doJSON(ctx, http.MethodGet, apiBase+"/gateway", map[string]string{
		"Authorization": "QQBot " + tok,
	}, nil)
	if err != nil {
		return "", err
	}
	return "QQ Gateway v2 长连接就绪", nil
}

func (b *imBridge) runQQLoop(ctx context.Context, bot BotConfig) {
	backoff := 2 * time.Second
	for ctx.Err() == nil {
		tok, err := b.qqAccessToken(ctx, &bot)
		if err != nil {
			b.setBotStatus(bot.ID, "error", err.Error(), "")
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		apiBase := b.platformBaseURL(platformQQ, "https://api.sgroup.qq.com")
		raw, err := b.doJSON(ctx, http.MethodGet, apiBase+"/gateway", map[string]string{
			"Authorization": "QQBot " + tok,
		}, nil)
		if err != nil {
			b.setBotStatus(bot.ID, "error", err.Error(), "")
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		var gw struct {
			URL string `json:"url"`
		}
		if json.Unmarshal(raw, &gw) != nil || gw.URL == "" {
			if !sleepCtx(ctx, backoff) {
				return
			}
			continue
		}
		ws, err := dialWebSocket(ctx, gw.URL, nil)
		if err != nil {
			b.setBotStatus(bot.ID, "error", err.Error(), "")
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		backoff = 2 * time.Second
		b.setBotStatus(bot.ID, "running", "", bot.Name)

		var lastSeq int64
		for ctx.Err() == nil {
			_, data, err := ws.ReadMessage(ctx)
			if err != nil {
				break
			}
			var pkt struct {
				Op int             `json:"op"`
				S  int64           `json:"s"`
				T  string          `json:"t"`
				D  json.RawMessage `json:"d"`
			}
			if json.Unmarshal(data, &pkt) != nil {
				continue
			}
			if pkt.S > 0 {
				lastSeq = pkt.S
			}
			switch pkt.Op {
			case 10: // Hello -> send Identify (Op 2)
				idPayload, _ := json.Marshal(map[string]any{
					"op": 2,
					"d": map[string]any{
						"token":   "QQBot " + tok,
						"intents": 1 << 25, // GROUP_AND_C2C_EVENT
					},
				})
				_ = ws.WriteText(idPayload)
			case 1: // Heartbeat request
				hb, _ := json.Marshal(map[string]any{"op": 1, "d": lastSeq})
				_ = ws.WriteText(hb)
			case 0: // Dispatch
				if pkt.T == "C2C_MESSAGE_CREATE" || pkt.T == "GROUP_AT_MESSAGE_CREATE" {
					var ev struct {
						GroupOpenID string `json:"group_openid"`
						Author      struct {
							UserOpenID   string `json:"user_openid"`
							MemberOpenID string `json:"member_openid"`
						} `json:"author"`
						Content string `json:"content"`
					}
					if json.Unmarshal(pkt.D, &ev) == nil && strings.TrimSpace(ev.Content) != "" {
						isGroup := pkt.T == "GROUP_AT_MESSAGE_CREATE"
						chatID := ev.Author.UserOpenID
						senderID := ev.Author.UserOpenID
						if isGroup {
							chatID = "group:" + ev.GroupOpenID
							senderID = ev.Author.MemberOpenID
						}
						_, _ = b.HandleInbound(ctx, InboundMessage{
							BotID:       bot.ID,
							Channel:     platformQQ,
							ChatID:      chatID,
							SenderID:    senderID,
							IsGroup:     isGroup,
							IsMentioned: isGroup,
							Text:        ev.Content,
						})
					}
				}
			}
		}
		_ = ws.Close()
		if !sleepCtx(ctx, 2*time.Second) {
			return
		}
	}
}

func (b *imBridge) sendQQText(ctx context.Context, bot *BotConfig, chatID, text string) error {
	tok, err := b.qqAccessToken(ctx, bot)
	if err != nil {
		return err
	}
	apiBase := b.platformBaseURL(platformQQ, "https://api.sgroup.qq.com")
	endpoint := fmt.Sprintf("%s/v2/users/%s/messages", apiBase, url.PathEscape(chatID))
	if grpID, ok := strings.CutPrefix(chatID, "group:"); ok {
		endpoint = fmt.Sprintf("%s/v2/groups/%s/messages", apiBase, url.PathEscape(grpID))
	}
	return b.postJSON(ctx, endpoint, map[string]string{
		"Authorization": "QQBot " + tok,
	}, map[string]any{
		"content":  text,
		"msg_type": 0,
	})
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// Unused import guard for os when domestic file uploads expand.
var _ = os.Stat
