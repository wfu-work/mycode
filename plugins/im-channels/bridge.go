package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

type imPlatform string

const (
	platformTelegram imPlatform = "telegram"
	platformFeishu   imPlatform = "feishu"
	platformWeChat   imPlatform = "wechat"
)

const (
	defaultMaxBubbleChars = 3800
	defaultTypingInterval = 4 * time.Second
)

// bridgeConfig holds runtime channel credentials and routing options.
type bridgeConfig struct {
	MyCodeServerURL  string
	MyCodeToken      string
	DefaultAgent     string
	TelegramToken    string
	TelegramBaseURL  string // overridable in tests; defaults to https://api.telegram.org
	FeishuEndpoint   string
	WeChatBridgeURL  string
	WeChatToken      string
	MaxBubbleChars   int
	ForwardApprovals bool
}

// InboundMessage represents one incoming user turn from WeChat, Telegram, or Feishu.
type InboundMessage struct {
	Channel     imPlatform `json:"channel"`
	ChatID      string     `json:"chat_id"`
	SenderName  string     `json:"sender_name,omitempty"`
	Text        string     `json:"text"`
	Project     string     `json:"project,omitempty"`
	Agent       string     `json:"agent,omitempty"`
	Attachments []string   `json:"attachments,omitempty"`
}

// ActiveRoute binds a single IM (channel, chat_id) to a MyCode thread_id so
// desktop-initiated threads never leak into external IM chats.
type ActiveRoute struct {
	Channel         imPlatform `json:"channel"`
	ChatID          string     `json:"chat_id"`
	ThreadID        string     `json:"thread_id"`
	PendingApproval string     `json:"pending_approval,omitempty"`
	BoundAt         time.Time  `json:"bound_at"`
	LastActivity    time.Time  `json:"last_activity"`
}

type bridgeStats struct {
	InboundCount  int
	OutboundCount int
	SkippedLocal  int
	Errors        int
	LastEvent     string
}

type imBridge struct {
	mu               sync.RWMutex
	cfg              bridgeConfig
	routesByThread   map[string]*ActiveRoute
	routesByChat     map[string]*ActiveRoute
	typingCancels    map[string]context.CancelFunc
	stats            bridgeStats
	client           *http.Client
	typingInterval   time.Duration
	allowCustomHosts bool
}

func newIMBridge() *imBridge {
	return &imBridge{
		cfg: bridgeConfig{
			MyCodeServerURL:  "http://127.0.0.1:9420",
			DefaultAgent:     "claude",
			TelegramBaseURL:  "https://api.telegram.org",
			MaxBubbleChars:   defaultMaxBubbleChars,
			ForwardApprovals: true,
		},
		routesByThread: make(map[string]*ActiveRoute),
		routesByChat:   make(map[string]*ActiveRoute),
		typingCancels:  make(map[string]context.CancelFunc),
		client:         &http.Client{Timeout: 10 * time.Second},
		typingInterval: defaultTypingInterval,
	}
}

func (b *imBridge) applyConfig(raw map[string]any) {
	b.mu.Lock()
	defer b.mu.Unlock()
	cfg := b.cfg
	str := func(k string) (string, bool) {
		if raw == nil {
			return "", false
		}
		v, ok := raw[k].(string)
		return strings.TrimSpace(v), ok
	}
	if v, ok := str("mycode_server_url"); ok && v != "" {
		cfg.MyCodeServerURL = strings.TrimRight(v, "/")
	}
	if v, ok := str("mycode_token"); ok {
		cfg.MyCodeToken = v
	}
	if v, ok := str("default_agent"); ok && v != "" {
		cfg.DefaultAgent = v
	}
	if v, ok := str("telegram_bot_token"); ok {
		cfg.TelegramToken = v
	}
	if v, ok := str("feishu_webhook_or_api"); ok {
		cfg.FeishuEndpoint = v
	}
	if v, ok := str("wechat_bridge_url"); ok {
		cfg.WeChatBridgeURL = strings.TrimRight(v, "/")
	}
	if v, ok := str("wechat_bridge_token"); ok {
		cfg.WeChatToken = v
	}
	if raw != nil {
		if n, ok := raw["max_bubble_chars"].(float64); ok && int(n) >= 200 {
			cfg.MaxBubbleChars = int(n)
		}
		if f, ok := raw["forward_approvals"].(bool); ok {
			cfg.ForwardApprovals = f
		}
	}
	b.cfg = cfg
}

func chatRouteKey(ch imPlatform, chatID string) string {
	return strings.ToLower(string(ch)) + ":" + strings.TrimSpace(chatID)
}

func (b *imBridge) bindRoute(ch imPlatform, chatID, threadID string) ActiveRoute {
	now := time.Now().UTC()
	route := &ActiveRoute{
		Channel:      ch,
		ChatID:       strings.TrimSpace(chatID),
		ThreadID:     strings.TrimSpace(threadID),
		BoundAt:      now,
		LastActivity: now,
	}
	b.mu.Lock()
	if old := b.routesByChat[chatRouteKey(ch, chatID)]; old != nil && old.ThreadID != route.ThreadID {
		delete(b.routesByThread, old.ThreadID)
	}
	b.routesByThread[route.ThreadID] = route
	b.routesByChat[chatRouteKey(ch, chatID)] = route
	b.mu.Unlock()
	return *route
}

func (b *imBridge) unbindThread(threadID string) bool {
	b.stopTyping(threadID)
	b.mu.Lock()
	defer b.mu.Unlock()
	r, ok := b.routesByThread[threadID]
	if !ok {
		return false
	}
	delete(b.routesByThread, threadID)
	delete(b.routesByChat, chatRouteKey(r.Channel, r.ChatID))
	return true
}

func (b *imBridge) routeForThread(threadID string) (ActiveRoute, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	r, ok := b.routesByThread[strings.TrimSpace(threadID)]
	if !ok || r == nil {
		return ActiveRoute{}, false
	}
	return *r, true
}

func (b *imBridge) listActiveRoutes() []ActiveRoute {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make([]ActiveRoute, 0, len(b.routesByThread))
	for _, r := range b.routesByThread {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].LastActivity.After(out[j].LastActivity)
	})
	return out
}

// HandleInbound routes an incoming IM message to a bound or newly created MyCode
// thread via /api/v1/desktop/rpc, maintaining ACTIVE_ROUTES and a typing heartbeat.
func (b *imBridge) HandleInbound(ctx context.Context, msg InboundMessage) (ActiveRoute, error) {
	msg.ChatID = strings.TrimSpace(msg.ChatID)
	msg.Text = strings.TrimSpace(msg.Text)
	if msg.Channel == "" || msg.ChatID == "" || msg.Text == "" {
		return ActiveRoute{}, errors.New("channel, chat_id, and text are required")
	}

	b.mu.RLock()
	existing := b.routesByChat[chatRouteKey(msg.Channel, msg.ChatID)]
	cfg := b.cfg
	b.mu.RUnlock()

	// Support inline approval commands (`approve` / `deny`) when a tool approval is pending.
	lower := strings.ToLower(msg.Text)
	if existing != nil && existing.PendingApproval != "" && (lower == "approve" || lower == "allow" || lower == "deny" || lower == "reject") {
		decision := "approved"
		if lower == "deny" || lower == "reject" {
			decision = "denied"
		}
		if err := b.callMyCodeRPC(ctx, "approval.resolve", map[string]any{
			"id":       existing.PendingApproval,
			"decision": decision,
		}, nil); err != nil {
			b.recordError("approval.resolve: " + err.Error())
			return *existing, err
		}
		b.mu.Lock()
		existing.PendingApproval = ""
		existing.LastActivity = time.Now().UTC()
		b.stats.InboundCount++
		b.stats.LastEvent = fmt.Sprintf("%s approval %s", msg.Channel, decision)
		b.mu.Unlock()
		_ = b.sendOutbound(ctx, *existing, fmt.Sprintf("Tool approval %s.", decision), nil)
		return *existing, nil
	}

	var threadID string
	if existing != nil && existing.ThreadID != "" {
		threadID = existing.ThreadID
		if err := b.callMyCodeRPC(ctx, "thread.send", map[string]any{
			"thread_id": threadID,
			"text":      msg.Text,
		}, nil); err != nil {
			b.recordError("thread.send: " + err.Error())
			return ActiveRoute{}, err
		}
	} else {
		agentID := strings.TrimSpace(msg.Agent)
		if agentID == "" {
			agentID = cfg.DefaultAgent
		}
		mode := "quick"
		params := map[string]any{
			"workspace_mode": mode,
			"provider":       agentID,
			"prompt":         msg.Text,
		}
		if proj := strings.TrimSpace(msg.Project); proj != "" {
			params["workspace_mode"] = "worktree"
			params["repo_name"] = proj
		}
		var created struct {
			ID string `json:"id"`
		}
		if err := b.callMyCodeRPC(ctx, "thread.create", params, &created); err != nil {
			b.recordError("thread.create: " + err.Error())
			return ActiveRoute{}, err
		}
		if created.ID == "" {
			return ActiveRoute{}, errors.New("mycode server returned empty thread id")
		}
		threadID = created.ID
	}

	route := b.bindRoute(msg.Channel, msg.ChatID, threadID)
	b.mu.Lock()
	b.stats.InboundCount++
	b.stats.LastEvent = fmt.Sprintf("Inbound %s -> %s", msg.Channel, threadID)
	b.mu.Unlock()

	b.startTypingHeartbeat(route)
	return route, nil
}

// ConsumeSSE consumes an inbound SSE stream (e.g. WeChat / custom IM bridge)
// and dispatches each `message` event through HandleInbound.
func (b *imBridge) ConsumeSSE(ctx context.Context, r io.Reader) (int, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 32*1024), 4<<20)
	var eventName string
	var dataLines []string
	processed := 0

	flush := func() error {
		if len(dataLines) == 0 {
			eventName = ""
			return nil
		}
		payload := strings.Join(dataLines, "\n")
		ev := eventName
		eventName = ""
		dataLines = nil
		if ev != "" && ev != "message" {
			return nil
		}
		var msg InboundMessage
		if err := json.Unmarshal([]byte(payload), &msg); err != nil {
			return nil
		}
		if _, err := b.HandleInbound(ctx, msg); err != nil {
			return err
		}
		processed++
		return nil
	}

	for sc.Scan() {
		if ctx.Err() != nil {
			return processed, ctx.Err()
		}
		line := sc.Text()
		if line == "" {
			if err := flush(); err != nil {
				return processed, err
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if rest, ok := strings.CutPrefix(line, "event:"); ok {
			eventName = strings.TrimSpace(rest)
		} else if rest, ok := strings.CutPrefix(line, "data:"); ok {
			dataLines = append(dataLines, strings.TrimSpace(rest))
		}
	}
	if err := flush(); err != nil {
		return processed, err
	}
	return processed, sc.Err()
}

// HandleTurnCompleted delivers the assistant's reply ONLY when threadID is
// present in ACTIVE_ROUTES (strictly isolating desktop-initiated sessions).
func (b *imBridge) HandleTurnCompleted(ctx context.Context, threadID, replyText string, attachments []string) (delivered bool, err error) {
	route, ok := b.routeForThread(threadID)
	if !ok {
		b.mu.Lock()
		b.stats.SkippedLocal++
		b.mu.Unlock()
		return false, nil
	}
	b.stopTyping(threadID)
	if strings.TrimSpace(replyText) == "" && len(attachments) == 0 {
		return false, nil
	}
	if err := b.sendOutbound(ctx, route, replyText, attachments); err != nil {
		b.recordError("outbound: " + err.Error())
		return false, err
	}
	return true, nil
}

// HandleApprovalPrompt relays a tool-approval notice to the bound IM chat if enabled.
func (b *imBridge) HandleApprovalPrompt(ctx context.Context, threadID, approvalID, toolName, command string) (bool, error) {
	b.mu.Lock()
	route, ok := b.routesByThread[strings.TrimSpace(threadID)]
	forward := b.cfg.ForwardApprovals
	if ok && route != nil && approvalID != "" {
		route.PendingApproval = approvalID
		route.LastActivity = time.Now().UTC()
	}
	b.mu.Unlock()

	if !ok || route == nil || !forward {
		return false, nil
	}
	prompt := fmt.Sprintf("[Approval Needed] Tool `%s`\nCommand: `%s`\nReply `approve` or `deny`.", toolName, command)
	if err := b.sendOutbound(ctx, *route, prompt, nil); err != nil {
		b.recordError("approval prompt: " + err.Error())
		return false, err
	}
	return true, nil
}

func (b *imBridge) startTypingHeartbeat(route ActiveRoute) {
	b.stopTyping(route.ThreadID)
	ctx, cancel := context.WithCancel(context.Background())
	b.mu.Lock()
	b.typingCancels[route.ThreadID] = cancel
	interval := b.typingInterval
	if interval <= 0 {
		interval = defaultTypingInterval
	}
	b.mu.Unlock()

	go func() {
		// Send an immediate typing signal, then refresh until cancelled or max 3 minutes.
		_ = b.sendTyping(ctx, route)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		deadline := time.NewTimer(3 * time.Minute)
		defer deadline.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-deadline.C:
				return
			case <-ticker.C:
				_ = b.sendTyping(ctx, route)
			}
		}
	}()
}

func (b *imBridge) stopTyping(threadID string) {
	b.mu.Lock()
	cancel := b.typingCancels[threadID]
	delete(b.typingCancels, threadID)
	b.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (b *imBridge) sendTyping(ctx context.Context, route ActiveRoute) error {
	b.mu.RLock()
	cfg := b.cfg
	b.mu.RUnlock()

	switch route.Channel {
	case platformTelegram:
		if cfg.TelegramToken == "" {
			return nil
		}
		endpoint := fmt.Sprintf("%s/bot%s/sendChatAction", strings.TrimRight(cfg.TelegramBaseURL, "/"), cfg.TelegramToken)
		return b.postJSON(ctx, endpoint, "", map[string]any{
			"chat_id": route.ChatID,
			"action":  "typing",
		})
	case platformWeChat:
		if cfg.WeChatBridgeURL == "" {
			return nil
		}
		return b.postJSON(ctx, cfg.WeChatBridgeURL+"/typing", cfg.WeChatToken, map[string]any{
			"chat_id": route.ChatID,
		})
	default:
		return nil
	}
}

func (b *imBridge) sendOutbound(ctx context.Context, route ActiveRoute, text string, attachments []string) error {
	b.mu.RLock()
	cfg := b.cfg
	b.mu.RUnlock()

	limit := cfg.MaxBubbleChars
	if limit < 200 {
		limit = defaultMaxBubbleChars
	}
	bubbles := splitBubbles(text, limit)
	if len(bubbles) == 0 && len(attachments) > 0 {
		bubbles = []string{"[Attachment]"}
	}

	for idx, chunk := range bubbles {
		var chunkAtts []string
		if idx == len(bubbles)-1 {
			chunkAtts = attachments
		}
		var err error
		switch route.Channel {
		case platformTelegram:
			if cfg.TelegramToken == "" {
				return errors.New("telegram_bot_token not configured")
			}
			endpoint := fmt.Sprintf("%s/bot%s/sendMessage", strings.TrimRight(cfg.TelegramBaseURL, "/"), cfg.TelegramToken)
			body := chunk
			if len(chunkAtts) > 0 {
				body += "\n" + strings.Join(chunkAtts, "\n")
			}
			err = b.postJSON(ctx, endpoint, "", map[string]any{
				"chat_id": route.ChatID,
				"text":    body,
			})
		case platformFeishu:
			if cfg.FeishuEndpoint == "" {
				return errors.New("feishu_webhook_or_api not configured")
			}
			err = b.postJSON(ctx, cfg.FeishuEndpoint, "", map[string]any{
				"msg_type": "interactive",
				"chat_id":  route.ChatID,
				"card": map[string]any{
					"header": map[string]any{
						"title":    map[string]any{"tag": "plain_text", "content": "MyCode Reply"},
						"template": "blue",
					},
					"elements": []any{
						map[string]any{"tag": "markdown", "content": chunk},
					},
				},
				"attachments": chunkAtts,
			})
		case platformWeChat:
			if cfg.WeChatBridgeURL == "" {
				return errors.New("wechat_bridge_url not configured")
			}
			err = b.postJSON(ctx, cfg.WeChatBridgeURL+"/send", cfg.WeChatToken, map[string]any{
				"chat_id":     route.ChatID,
				"text":        chunk,
				"attachments": chunkAtts,
			})
		default:
			err = fmt.Errorf("unsupported IM channel %q", route.Channel)
		}
		if err != nil {
			return err
		}
	}

	b.mu.Lock()
	b.stats.OutboundCount += len(bubbles)
	b.stats.LastEvent = fmt.Sprintf("Sent %d bubble(s) -> %s:%s", len(bubbles), route.Channel, route.ChatID)
	if r := b.routesByThread[route.ThreadID]; r != nil {
		r.LastActivity = time.Now().UTC()
	}
	b.mu.Unlock()
	return nil
}

func (b *imBridge) callMyCodeRPC(ctx context.Context, method string, params any, out any) error {
	b.mu.RLock()
	baseURL := b.cfg.MyCodeServerURL
	token := b.cfg.MyCodeToken
	client := b.client
	b.mu.RUnlock()

	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      time.Now().UnixNano(),
		"method":  method,
		"params":  params,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(baseURL, "/")+"/api/v1/desktop/rpc", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("mycode rpc HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var rpcResp struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &rpcResp); err != nil {
		return err
	}
	if rpcResp.Error != nil {
		return errors.New(rpcResp.Error.Message)
	}
	if out != nil && len(rpcResp.Result) > 0 {
		return json.Unmarshal(rpcResp.Result, out)
	}
	return nil
}

var allowedIMHosts = map[string]bool{
	"api.telegram.org":   true,
	"open.feishu.cn":     true,
	"open.larksuite.com": true,
	"127.0.0.1":          true,
	"localhost":          true,
}

func (b *imBridge) postJSON(ctx context.Context, rawURL, bearer string, body any) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return fmt.Errorf("invalid endpoint url %q", rawURL)
	}
	host := strings.ToLower(u.Hostname())
	if !b.allowCustomHosts && !allowedIMHosts[host] {
		return fmt.Errorf("outbound host %q not in allowlist", host)
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d from %s", resp.StatusCode, host)
	}
	return nil
}

func (b *imBridge) recordError(msg string) {
	b.mu.Lock()
	b.stats.Errors++
	b.stats.LastEvent = "Error: " + msg
	b.mu.Unlock()
}

// splitBubbles splits long assistant replies into clean chat bubbles preferring
// paragraph (\n\n) then newline (\n) boundaries so Markdown blocks stay readable.
func splitBubbles(text string, maxRunes int) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	if maxRunes <= 0 {
		maxRunes = defaultMaxBubbleChars
	}
	runes := []rune(text)
	if len(runes) <= maxRunes {
		return []string{text}
	}
	var out []string
	for len(runes) > 0 {
		if len(runes) <= maxRunes {
			out = append(out, strings.TrimSpace(string(runes)))
			break
		}
		cut := maxRunes
		window := string(runes[:maxRunes])
		if idx := strings.LastIndex(window, "\n\n"); idx > maxRunes/2 {
			cut = len([]rune(window[:idx]))
		} else if idx := strings.LastIndex(window, "\n"); idx > maxRunes/2 {
			cut = len([]rune(window[:idx]))
		}
		chunk := strings.TrimSpace(string(runes[:cut]))
		if chunk != "" {
			out = append(out, chunk)
		}
		runes = []rune(strings.TrimLeft(string(runes[cut:]), "\n "))
	}
	return out
}
