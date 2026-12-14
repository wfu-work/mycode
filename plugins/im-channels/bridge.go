package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

const (
	defaultMaxBubbleChars = 3800
	defaultTypingInterval = 4 * time.Second
)

// bridgeConfig preserves legacy flat config compatibility for existing RPC & tests.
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

// InboundMessage represents one incoming user turn from any of the 9 IM channels.
type InboundMessage struct {
	BotID       string     `json:"bot_id,omitempty"`
	Channel     imPlatform `json:"channel"`
	ChatID      string     `json:"chat_id"`
	SenderID    string     `json:"sender_id,omitempty"`
	SenderName  string     `json:"sender_name,omitempty"`
	IsGroup     bool       `json:"is_group,omitempty"`
	IsMentioned bool       `json:"is_mentioned,omitempty"`
	IsFromBot   bool       `json:"is_from_bot,omitempty"`
	IsSelfChat  bool       `json:"is_self_chat,omitempty"`
	ReplyToID   string     `json:"reply_to_id,omitempty"`
	Text        string     `json:"text"`
	Project     string     `json:"project,omitempty"`
	Agent       string     `json:"agent,omitempty"`
	Attachments []string   `json:"attachments,omitempty"`
}

// ActiveRoute binds a single IM (bot_id, channel, chat_id) to a MyCode thread_id so
// desktop-initiated threads never leak into external IM chats.
type ActiveRoute struct {
	BotID           string     `json:"bot_id,omitempty"`
	Channel         imPlatform `json:"channel"`
	ChatID          string     `json:"chat_id"`
	ThreadID        string     `json:"thread_id"`
	PendingApproval string     `json:"pending_approval,omitempty"`
	PlaceholderMsg  string     `json:"placeholder_msg,omitempty"` // Message ID for edit-in-place streaming updates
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

type uiState struct {
	SelectedPlatform imPlatform
	ActiveTab        string // "bots" | "routes" | "history" | "global"
	OpenDrawer       string // "" | "qr" | "manual"
	ExpandedBotID    string
	ConfirmRemoveID  string
	ActiveQR         *QRSession
	ManualAlias      string
	ManualAppID      string
	ManualSecret     string
	ManualExtra      string
	ManualWorkspace  string
}

type imBridge struct {
	mu               sync.RWMutex
	cfg              bridgeConfig
	global           GlobalSettings
	bots             map[string]*BotConfig
	botStatuses      map[string]*BotStatus
	botCancels       map[string]context.CancelFunc
	qrCancels        map[string]context.CancelFunc
	routesByThread   map[string]*ActiveRoute
	routesByChat     map[string]*ActiveRoute
	typingCancels    map[string]context.CancelFunc
	groupHistory     []GroupMessageRecord
	deferred         map[string]*DeferredDelivery
	wxCursors        map[string]string
	wxContextTokens  map[string]string
	wxTypingTickets  map[string]string
	wxSeenMsgIDs     map[string]time.Time
	stats            bridgeStats
	ui               uiState
	client           *http.Client
	longPollClient   *http.Client
	typingInterval   time.Duration
	allowCustomHosts bool

	// Host integration hooks (zero-config on desktop; nil-safe in standalone tests).
	kv            kvBackend
	host          *sidecar.HostClient
	notifyUIDelta func()

	// Overridable base URLs for mock-server unit testing across all 9 platforms.
	baseURLs map[imPlatform]string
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
		global:          defaultGlobalSettings(),
		bots:            make(map[string]*BotConfig),
		botStatuses:     make(map[string]*BotStatus),
		botCancels:      make(map[string]context.CancelFunc),
		qrCancels:       make(map[string]context.CancelFunc),
		routesByThread:  make(map[string]*ActiveRoute),
		routesByChat:    make(map[string]*ActiveRoute),
		typingCancels:   make(map[string]context.CancelFunc),
		deferred:        make(map[string]*DeferredDelivery),
		wxCursors:       make(map[string]string),
		wxContextTokens: make(map[string]string),
		wxTypingTickets: make(map[string]string),
		wxSeenMsgIDs:    make(map[string]time.Time),
		ui: uiState{
			SelectedPlatform: platformFeishu,
			ActiveTab:        "bots",
		},
		client:         &http.Client{Timeout: 15 * time.Second},
		longPollClient: &http.Client{Timeout: 45 * time.Second},
		typingInterval: defaultTypingInterval,
		baseURLs:       make(map[imPlatform]string),
	}
}

func (b *imBridge) attachHost(h *sidecar.HostClient) {
	b.host = h
	if h != nil {
		b.kv = h
	}
}

func (b *imBridge) syncLegacyCfgLocked() {
	if b.global.MyCodeServerURL != "" {
		b.cfg.MyCodeServerURL = strings.TrimRight(b.global.MyCodeServerURL, "/")
	}
	if b.global.MyCodeToken != "" {
		b.cfg.MyCodeToken = b.global.MyCodeToken
	}
	if b.global.DefaultAgent != "" {
		b.cfg.DefaultAgent = b.global.DefaultAgent
	}
	if b.global.MaxBubbleChars >= 200 {
		b.cfg.MaxBubbleChars = b.global.MaxBubbleChars
	}
	b.cfg.ForwardApprovals = b.global.ForwardApprovals
}

func (b *imBridge) applyConfig(raw map[string]any) {
	b.mu.Lock()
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
		b.global.MyCodeServerURL = cfg.MyCodeServerURL
	}
	if v, ok := str("mycode_token"); ok {
		cfg.MyCodeToken = v
		b.global.MyCodeToken = v
	}
	if v, ok := str("default_agent"); ok && v != "" {
		cfg.DefaultAgent = v
		b.global.DefaultAgent = v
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
			b.global.MaxBubbleChars = int(n)
		}
		if f, ok := raw["forward_approvals"].(bool); ok {
			cfg.ForwardApprovals = f
			b.global.ForwardApprovals = f
		}
	}
	b.cfg = cfg

	// Seamlessly migrate legacy single-channel config entries into BotConfig cards if none exist yet.
	hasPlatform := func(p imPlatform) bool {
		for _, bt := range b.bots {
			if bt.Platform == p {
				return true
			}
		}
		return false
	}
	var migrated []BotConfig
	if cfg.TelegramToken != "" && !hasPlatform(platformTelegram) {
		migrated = append(migrated, BotConfig{
			ID:               "legacy-telegram",
			Platform:         platformTelegram,
			Name:             "Telegram Bot",
			Enabled:          true,
			Secret:           cfg.TelegramToken,
			Transport:        "Bot API 长轮询",
			Agent:            cfg.DefaultAgent,
			ForwardApprovals: cfg.ForwardApprovals,
			Access:           BotAccessPolicy{DMMode: "open", GroupMode: "mention"},
			CreatedAt:        time.Now().UTC(),
		})
	}
	if cfg.FeishuEndpoint != "" && !hasPlatform(platformFeishu) {
		migrated = append(migrated, BotConfig{
			ID:               "legacy-feishu",
			Platform:         platformFeishu,
			Name:             "飞书机器人",
			Enabled:          true,
			AppID:            cfg.FeishuEndpoint,
			Transport:        "Webhook",
			Agent:            cfg.DefaultAgent,
			ForwardApprovals: cfg.ForwardApprovals,
			Access:           defaultAccessPolicy(platformFeishu),
			CreatedAt:        time.Now().UTC(),
		})
	}
	if cfg.WeChatBridgeURL != "" && !hasPlatform(platformWeChat) {
		migrated = append(migrated, BotConfig{
			ID:               "legacy-wechat",
			Platform:         platformWeChat,
			Name:             "微信桥接机器人",
			Enabled:          true,
			AppID:            cfg.WeChatBridgeURL,
			Secret:           cfg.WeChatToken,
			Transport:        "SSE 桥接",
			Agent:            cfg.DefaultAgent,
			ForwardApprovals: cfg.ForwardApprovals,
			Access:           defaultAccessPolicy(platformWeChat),
			CreatedAt:        time.Now().UTC(),
		})
	}
	for i := range migrated {
		cp := migrated[i]
		b.bots[cp.ID] = &cp
		b.botStatuses[cp.ID] = &BotStatus{
			State:       "running",
			Transport:   cp.Transport,
			LastChecked: time.Now().UTC(),
		}
	}
	b.mu.Unlock()
}

func chatRouteKey(botID string, ch imPlatform, chatID string) string {
	return strings.TrimSpace(botID) + "|" + strings.ToLower(string(ch)) + ":" + strings.TrimSpace(chatID)
}

func (b *imBridge) bindRoute(ch imPlatform, chatID, threadID string) ActiveRoute {
	return b.bindRouteForBot("", ch, chatID, threadID)
}

func (b *imBridge) bindRouteForBot(botID string, ch imPlatform, chatID, threadID string) ActiveRoute {
	now := time.Now().UTC()
	route := &ActiveRoute{
		BotID:        strings.TrimSpace(botID),
		Channel:      ch,
		ChatID:       strings.TrimSpace(chatID),
		ThreadID:     strings.TrimSpace(threadID),
		BoundAt:      now,
		LastActivity: now,
	}
	b.mu.Lock()
	k := chatRouteKey(route.BotID, ch, chatID)
	if old := b.routesByChat[k]; old != nil && old.ThreadID != route.ThreadID {
		delete(b.routesByThread, old.ThreadID)
	}
	b.routesByThread[route.ThreadID] = route
	b.routesByChat[k] = route
	if route.BotID != "" {
		b.routesByChat[chatRouteKey("", ch, chatID)] = route
	}
	b.mu.Unlock()
	b.saveRoutes(context.Background())
	return *route
}

func (b *imBridge) unbindThread(threadID string) bool {
	b.stopTyping(threadID)
	b.mu.Lock()
	r, ok := b.routesByThread[threadID]
	if ok {
		delete(b.routesByThread, threadID)
		delete(b.routesByChat, chatRouteKey(r.BotID, r.Channel, r.ChatID))
		delete(b.routesByChat, chatRouteKey("", r.Channel, r.ChatID))
	}
	b.mu.Unlock()
	if ok {
		b.saveRoutes(context.Background())
	}
	return ok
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

func (b *imBridge) resolveBotForMessage(botID string, ch imPlatform) *BotConfig {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if strings.TrimSpace(botID) != "" {
		if bt, ok := b.bots[botID]; ok && bt != nil {
			cp := *bt
			return &cp
		}
	}
	for _, bt := range b.bots {
		if bt.Platform == ch && bt.Enabled {
			cp := *bt
			return &cp
		}
	}
	for _, bt := range b.bots {
		if bt.Platform == ch {
			cp := *bt
			return &cp
		}
	}
	return nil
}

func (b *imBridge) effectiveDefaultAgent(bot *BotConfig) string {
	if bot != nil && strings.TrimSpace(bot.Agent) != "" {
		return strings.TrimSpace(bot.Agent)
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	if strings.TrimSpace(b.global.DefaultAgent) != "" {
		return strings.TrimSpace(b.global.DefaultAgent)
	}
	return "claude"
}

func (b *imBridge) currentServerURL() string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.cfg.MyCodeServerURL != "" {
		return b.cfg.MyCodeServerURL
	}
	return b.global.MyCodeServerURL
}

// evaluateAccess checks per-bot DM allowlist and group @mention policies.
// Returns (allowed, rejectionReply). When allowed is false and rejectionReply is empty,
// the message is silently ignored (e.g. unmentioned group chatter, still recorded in group history).
func (b *imBridge) evaluateAccess(bot *BotConfig, msg InboundMessage) (bool, string) {
	if bot == nil {
		return true, ""
	}
	pol := bot.Access
	if msg.IsGroup {
		if msg.IsFromBot && !(pol.AllowBotMentions && msg.IsMentioned) {
			return false, ""
		}
		switch strings.ToLower(strings.TrimSpace(pol.GroupMode)) {
		case "disabled":
			return false, ""
		case "all":
			// allowed unless group allowlist restricts it
		default: // "mention"
			if !msg.IsMentioned {
				return false, ""
			}
		}
		if len(pol.GroupAllowlist) > 0 && !containsIgnoreCase(pol.GroupAllowlist, msg.ChatID) {
			return false, ""
		}
		return true, ""
	}

	// Direct message (DM) policy
	if msg.IsFromBot {
		return false, ""
	}
	sender := strings.TrimSpace(msg.SenderID)
	if sender == "" {
		sender = strings.TrimSpace(msg.ChatID)
	}
	switch strings.ToLower(strings.TrimSpace(pol.DMMode)) {
	case "self_only":
		if msg.IsSelfChat || containsIgnoreCase(pol.DMAllowlist, sender) {
			return true, ""
		}
		return false, ""
	case "allowlist":
		if containsIgnoreCase(pol.DMAllowlist, sender) || containsIgnoreCase(pol.DMAllowlist, msg.ChatID) {
			return true, ""
		}
		return false, fmt.Sprintf(
			"当前机器人已开启私聊白名单保护。\n你的用户 ID：`%s`\n请在 MyCode「设置 → IM 渠道 → 更多设置」中将该 ID 加入私聊白名单后再试。",
			sender,
		)
	default: // "open"
		return true, ""
	}
}

func containsIgnoreCase(list []string, target string) bool {
	t := strings.TrimSpace(target)
	if t == "" {
		return false
	}
	for _, item := range list {
		if strings.EqualFold(strings.TrimSpace(item), t) {
			return true
		}
	}
	return false
}

// HandleInbound routes an incoming IM message through group-history capture, access policy,
// slash commands, approval commands, and finally MyCode thread dispatch (Host TaskDispatch
// first, falling back to /api/v1/desktop/rpc).
func (b *imBridge) HandleInbound(ctx context.Context, msg InboundMessage) (ActiveRoute, error) {
	msg.ChatID = strings.TrimSpace(msg.ChatID)
	msg.Text = strings.TrimSpace(msg.Text)
	if msg.Channel == "" || msg.ChatID == "" || (msg.Text == "" && len(msg.Attachments) == 0) {
		return ActiveRoute{}, errors.New("channel, chat_id, and text are required")
	}

	bot := b.resolveBotForMessage(msg.BotID, msg.Channel)
	botID := msg.BotID
	if botID == "" && bot != nil {
		botID = bot.ID
	}

	// Phase 3: Always capture received group messages in rolling history (even unmentioned ones)
	// so @mention queries can summarize recent group context on demand.
	if msg.IsGroup {
		b.recordGroupMessage(ctx, GroupMessageRecord{
			Platform:    msg.Channel,
			BotID:       botID,
			GroupID:     msg.ChatID,
			SenderID:    msg.SenderID,
			SenderName:  msg.SenderName,
			Text:        msg.Text,
			Attachments: msg.Attachments,
			Timestamp:   time.Now().UTC(),
		})
	}

	// Enforce per-bot DM allowlist & group @mention access policy.
	if allowed, rejectMsg := b.evaluateAccess(bot, msg); !allowed {
		if rejectMsg != "" {
			tempRoute := ActiveRoute{BotID: botID, Channel: msg.Channel, ChatID: msg.ChatID}
			_ = b.sendOutbound(ctx, tempRoute, rejectMsg, nil)
		}
		return ActiveRoute{}, nil
	}

	b.mu.RLock()
	existing := b.routesByChat[chatRouteKey(botID, msg.Channel, msg.ChatID)]
	if existing == nil && botID != "" {
		existing = b.routesByChat[chatRouteKey("", msg.Channel, msg.ChatID)]
	}
	var existingCopy *ActiveRoute
	if existing != nil {
		cp := *existing
		existingCopy = &cp
	}
	b.mu.RUnlock()

	// Unified slash command engine (/帮助, /状态, /新建, /停止, /项目, /智能体, /会话, /续接, /历史, /群消息, /诊断, /解绑, plus English aliases).
	if handled, reply := b.handleSlashCommand(ctx, bot, msg, existingCopy); handled {
		tempRoute := ActiveRoute{BotID: botID, Channel: msg.Channel, ChatID: msg.ChatID}
		if existingCopy != nil {
			tempRoute = *existingCopy
		}
		if reply != "" {
			_ = b.sendOutbound(ctx, tempRoute, reply, nil)
		}
		b.recordInboundStat(botID, fmt.Sprintf("%s cmd %s", msg.Channel, truncateText(msg.Text, 24)))
		return tempRoute, nil
	}

	// Support inline approval commands (`同意` / `拒绝`, plus `approve` / `deny`) when a tool approval is pending.
	if decision, ok := parseApprovalReply(msg.Text); ok && existingCopy != nil && existingCopy.PendingApproval != "" {
		if err := b.callMyCodeRPC(ctx, "approval.resolve", map[string]any{
			"id":       existingCopy.PendingApproval,
			"decision": decision,
		}, nil); err != nil {
			b.recordError("approval.resolve: " + err.Error())
			return *existingCopy, err
		}
		b.mu.Lock()
		if cur := b.routesByThread[existingCopy.ThreadID]; cur != nil {
			cur.PendingApproval = ""
			cur.LastActivity = time.Now().UTC()
		}
		b.mu.Unlock()
		b.recordInboundStat(botID, fmt.Sprintf("%s approval %s", msg.Channel, decision))
		replyText := "已批准该工具调用，智能体将继续执行。"
		if decision == "denied" {
			replyText = "已拒绝该工具调用。"
		}
		_ = b.sendOutbound(ctx, *existingCopy, replyText, nil)
		return *existingCopy, nil
	}

	// Assemble prompt text (include attachment links & optional group context for @mentions).
	promptText := msg.Text
	if len(msg.Attachments) > 0 {
		promptText += "\n\n[Attachments]\n" + strings.Join(msg.Attachments, "\n")
	}

	// Resolve effective project / workspace directory and agent.
	project := strings.TrimSpace(msg.Project)
	if project == "" && bot != nil {
		project = strings.TrimSpace(bot.WorkspaceDir)
	}
	if project == "" {
		b.mu.RLock()
		project = strings.TrimSpace(b.global.DefaultWorkspace)
		b.mu.RUnlock()
	}
	agentID := strings.TrimSpace(msg.Agent)
	if agentID == "" {
		agentID = b.effectiveDefaultAgent(bot)
	}

	var threadID string
	if existingCopy != nil && existingCopy.ThreadID != "" {
		threadID = existingCopy.ThreadID
		if err := b.dispatchToThread(ctx, threadID, promptText); err != nil {
			b.recordError("thread.send: " + err.Error())
			// If the previously bound desktop thread was closed or removed, transparently
			// recreate a fresh thread so the IM chat never gets stuck on a stale ThreadID.
			b.unbindThread(threadID)
			createdID, createErr := b.createThread(ctx, project, agentID, promptText)
			if createErr != nil {
				b.recordError("thread.create: " + createErr.Error())
				_ = b.sendOutbound(ctx, ActiveRoute{BotID: botID, Channel: msg.Channel, ChatID: msg.ChatID},
					fmt.Sprintf("⚠️ 消息派发到 MyCode 失败：%v", createErr), nil)
				return ActiveRoute{}, createErr
			}
			threadID = createdID
		}
	} else {
		createdID, err := b.createThread(ctx, project, agentID, promptText)
		if err != nil {
			b.recordError("thread.create: " + err.Error())
			_ = b.sendOutbound(ctx, ActiveRoute{BotID: botID, Channel: msg.Channel, ChatID: msg.ChatID},
				fmt.Sprintf("⚠️ 消息派发到 MyCode 失败：%v", err), nil)
			return ActiveRoute{}, err
		}
		threadID = createdID
	}

	route := b.bindRouteForBot(botID, msg.Channel, msg.ChatID, threadID)
	b.recordInboundStat(botID, fmt.Sprintf("Inbound %s -> %s", msg.Channel, threadID))

	// Send initial streaming placeholder for platforms supporting edit-in-place progress updates.
	if bot != nil && bot.ReplyFormat == "stream" && (msg.Channel == platformTelegram || msg.Channel == platformDiscord) {
		if msgID, err := b.sendStreamingPlaceholder(ctx, bot, route.ChatID); err == nil && msgID != "" {
			b.mu.Lock()
			if r := b.routesByThread[route.ThreadID]; r != nil {
				r.PlaceholderMsg = msgID
			}
			b.mu.Unlock()
		}
	}

	b.startTypingHeartbeat(route)
	return route, nil
}

func (b *imBridge) dispatchToThread(ctx context.Context, threadID, text string) error {
	if b.host != nil {
		hctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		_, err := b.host.TaskDispatch(hctx, sidecar.TaskDispatchRequest{
			ThreadID: threadID,
			Prompt:   text,
		})
		cancel()
		if err == nil {
			return nil
		}
	}
	return b.callMyCodeRPC(ctx, "thread.send", map[string]any{
		"thread_id": threadID,
		"text":      text,
	}, nil)
}

func (b *imBridge) createThread(ctx context.Context, project, agentID, prompt string) (string, error) {
	if b.host != nil {
		hctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		res, err := b.host.TaskDispatch(hctx, sidecar.TaskDispatchRequest{
			Project: project,
			Agent:   agentID,
			Prompt:  prompt,
		})
		cancel()
		if err == nil && res != nil && strings.TrimSpace(res.ThreadID) != "" {
			return strings.TrimSpace(res.ThreadID), nil
		}
	}
	mode := "quick"
	params := map[string]any{
		"workspace_mode": mode,
		"provider":       agentID,
		"prompt":         prompt,
	}
	if project != "" {
		params["workspace_mode"] = "main"
		params["repo_name"] = project
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := b.callMyCodeRPC(ctx, "thread.create", params, &created); err != nil {
		return "", err
	}
	if created.ID == "" {
		return "", errors.New("mycode server returned empty thread id")
	}
	return created.ID, nil
}

func (b *imBridge) recordInboundStat(botID, event string) {
	b.mu.Lock()
	b.stats.InboundCount++
	b.stats.LastEvent = event
	if botID != "" {
		if st := b.botStatuses[botID]; st != nil {
			st.Inbound++
		}
	}
	b.mu.Unlock()
}

// ConsumeSSE consumes an inbound SSE stream (WeChat / WhatsApp / custom IM bridge)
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

var toolCallBlockRe = regexp.MustCompile(`(?s)<(run_code|function_calls|tool_call|invoke|antml:function_calls)[^>]*>.*?</(run_code|function_calls|tool_call|invoke|antml:function_calls)>`)

// sanitizeOutgoingReply hides raw tool-call XML tags that accidentally leak into model text.
func sanitizeOutgoingReply(text string, enabled bool) string {
	if !enabled || !strings.Contains(text, "<") {
		return text
	}
	return strings.TrimSpace(toolCallBlockRe.ReplaceAllString(text, "[已隐藏内部工具调用片段]"))
}

// HandleTurnCompleted delivers replies ONLY for threads present in ACTIVE_ROUTES.
// Desktop-originated threads are silently skipped so external IM chats are never spammed.
// Failed outbound sends are enqueued into the Phase 3 deferred-delivery outbox for retry.
func (b *imBridge) HandleTurnCompleted(ctx context.Context, threadID, reply string, attachments []string) (bool, error) {
	route, ok := b.routeForThread(threadID)
	if !ok {
		b.mu.Lock()
		b.stats.SkippedLocal++
		b.mu.Unlock()
		return false, nil
	}
	b.stopTyping(threadID)

	b.mu.RLock()
	hideTags := b.global.HideToolCallTags
	b.mu.RUnlock()
	cleanReply := sanitizeOutgoingReply(reply, hideTags)

	if err := b.sendOutbound(ctx, route, cleanReply, attachments); err != nil {
		b.recordError("outbound " + string(route.Channel) + ": " + err.Error())
		b.enqueueDeferred(ctx, DeferredDelivery{
			BotID:       route.BotID,
			Platform:    route.Channel,
			ChatID:      route.ChatID,
			ThreadID:    route.ThreadID,
			Text:        cleanReply,
			Attachments: attachments,
			Attempts:    1,
			State:       "pending",
			LastError:   err.Error(),
			NextRetryAt: time.Now().UTC().Add(5 * time.Second),
		})
		return true, err
	}

	b.mu.Lock()
	if cur := b.routesByThread[threadID]; cur != nil {
		cur.LastActivity = time.Now().UTC()
		cur.PlaceholderMsg = ""
	}
	b.stats.OutboundCount++
	b.stats.LastEvent = fmt.Sprintf("Delivered %s reply (%d chars)", route.Channel, len(cleanReply))
	if route.BotID != "" {
		if st := b.botStatuses[route.BotID]; st != nil {
			st.Outbound++
		}
	}
	b.mu.Unlock()
	return true, nil
}

// sweepDeferredRetries attempts to re-deliver pending deferred replies up to MaxAttempts.
func (b *imBridge) sweepDeferredRetries(ctx context.Context) int {
	now := time.Now().UTC()
	items := b.listDeferred()
	delivered := 0
	for _, item := range items {
		if item.State != "pending" || now.Before(item.NextRetryAt) {
			continue
		}
		// Skip stale deferred reply if the chat switched away from that thread.
		if cur, ok := b.routeForThread(item.ThreadID); !ok || cur.ChatID != item.ChatID {
			b.mu.Lock()
			if d := b.deferred[item.ID]; d != nil {
				d.State = "failed"
				d.LastError = "chat switched session; cancelled deferred delivery"
			}
			b.mu.Unlock()
			continue
		}
		route := ActiveRoute{BotID: item.BotID, Channel: item.Platform, ChatID: item.ChatID, ThreadID: item.ThreadID}
		err := b.sendOutbound(ctx, route, item.Text, item.Attachments)
		b.mu.Lock()
		if d := b.deferred[item.ID]; d != nil {
			d.Attempts++
			if err == nil {
				d.State = "delivered"
				d.LastError = ""
				delivered++
			} else if d.Attempts >= d.MaxAttempts {
				d.State = "failed"
				d.LastError = err.Error()
			} else {
				d.LastError = err.Error()
				d.NextRetryAt = now.Add(time.Duration(d.Attempts*10) * time.Second)
			}
		}
		b.mu.Unlock()
	}
	if delivered > 0 || len(items) > 0 {
		b.saveDeferred(ctx)
	}
	return delivered
}

// HandleApprovalPrompt forwards a pending tool approval request to the bound IM chat.
func (b *imBridge) HandleApprovalPrompt(ctx context.Context, threadID, approvalID, toolName, command string) (bool, error) {
	route, ok := b.routeForThread(threadID)
	if !ok {
		return false, nil
	}
	bot := b.resolveBotForMessage(route.BotID, route.Channel)
	b.mu.RLock()
	forward := b.cfg.ForwardApprovals
	b.mu.RUnlock()
	if bot != nil {
		forward = bot.ForwardApprovals
	}
	if !forward {
		return false, nil
	}

	b.mu.Lock()
	if cur := b.routesByThread[threadID]; cur != nil {
		cur.PendingApproval = approvalID
		cur.LastActivity = time.Now().UTC()
	}
	b.mu.Unlock()

	msg := fmt.Sprintf("待确认工具审批（%s）：\n`%s`\n\n请回复 `同意` 放行，或 `拒绝` 拒绝（亦兼容 approve / deny）。", toolName, command)
	if err := b.sendOutbound(ctx, route, msg, nil); err != nil {
		b.recordError("approval prompt: " + err.Error())
		return true, err
	}
	return true, nil
}

func (b *imBridge) startTypingHeartbeat(route ActiveRoute) {
	b.stopTyping(route.ThreadID)
	ctx, cancel := context.WithCancel(context.Background())
	b.mu.Lock()
	b.typingCancels[route.ThreadID] = cancel
	interval := b.typingInterval
	b.mu.Unlock()

	go func() {
		_ = b.sendTypingOnce(ctx, route)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_ = b.sendTypingOnce(ctx, route)
			}
		}
	}()
}

func (b *imBridge) stopTyping(threadID string) {
	b.mu.Lock()
	cancel, ok := b.typingCancels[threadID]
	if ok {
		delete(b.typingCancels, threadID)
	}
	b.mu.Unlock()
	if ok && cancel != nil {
		cancel()
	}
}

func (b *imBridge) sendTypingOnce(ctx context.Context, route ActiveRoute) error {
	bot := b.resolveBotForMessage(route.BotID, route.Channel)
	switch route.Channel {
	case platformWeChat:
		return b.sendWeChatTyping(ctx, bot, route.ChatID, 1)
	case platformTelegram:
		tok := b.telegramToken(bot)
		if tok == "" {
			return nil
		}
		endpoint := fmt.Sprintf("%s/bot%s/sendChatAction", b.platformBaseURL(platformTelegram, "https://api.telegram.org"), tok)
		return b.postJSON(ctx, endpoint, nil, map[string]any{"chat_id": route.ChatID, "action": "typing"})
	case platformDiscord:
		if bot == nil || bot.Secret == "" {
			return nil
		}
		endpoint := fmt.Sprintf("%s/api/v10/channels/%s/typing", b.platformBaseURL(platformDiscord, "https://discord.com"), route.ChatID)
		return b.postJSON(ctx, endpoint, map[string]string{"Authorization": "Bot " + bot.Secret}, map[string]any{})
	default:
		return nil
	}
}

func (b *imBridge) sendOutbound(ctx context.Context, route ActiveRoute, text string, attachments []string) error {
	bot := b.resolveBotForMessage(route.BotID, route.Channel)
	meta := platformMetaByID(route.Channel)

	b.mu.RLock()
	maxChars := b.cfg.MaxBubbleChars
	b.mu.RUnlock()
	if meta.MaxChars > 0 && (maxChars <= 0 || meta.MaxChars < maxChars) {
		maxChars = meta.MaxChars
	}

	// Separate local file paths (eligible for native attachment upload) from URLs.
	var localFiles []string
	var urlLinks []string
	for _, att := range attachments {
		a := strings.TrimSpace(att)
		if a == "" {
			continue
		}
		if strings.HasPrefix(a, "http://") || strings.HasPrefix(a, "https://") {
			urlLinks = append(urlLinks, a)
			continue
		}
		if info, err := os.Stat(a); err == nil && !info.IsDir() && info.Size() > 0 {
			localFiles = append(localFiles, a)
		} else {
			urlLinks = append(urlLinks, a)
		}
	}

	fullText := strings.TrimSpace(text)
	if len(urlLinks) > 0 {
		fullText = strings.TrimSpace(fullText + "\n\nAttachments:\n" + strings.Join(urlLinks, "\n"))
	}
	if fullText == "" && len(localFiles) == 0 {
		return nil
	}

	chunks := splitSmartBubbles(fullText, maxChars)
	for i, chunk := range chunks {
		// On first chunk, try edit-in-place if a streaming placeholder message exists.
		if i == 0 && route.PlaceholderMsg != "" && bot != nil {
			if err := b.editStreamingMessage(ctx, bot, route.ChatID, route.PlaceholderMsg, chunk); err == nil {
				continue
			}
		}
		if err := b.sendPlatformText(ctx, bot, route.Channel, route.ChatID, chunk); err != nil {
			return err
		}
	}

	// Phase 3: Native result image/file upload with safe fallback to link/path notice.
	for _, path := range localFiles {
		if err := b.sendPlatformAttachment(ctx, bot, route.Channel, route.ChatID, path); err != nil {
			fallback := fmt.Sprintf("附件文件：`%s`（原生回传失败：%v）", filepath.Base(path), err)
			_ = b.sendPlatformText(ctx, bot, route.Channel, route.ChatID, fallback)
		}
	}
	return nil
}

func (b *imBridge) telegramToken(bot *BotConfig) string {
	if bot != nil && strings.TrimSpace(bot.Secret) != "" {
		return strings.TrimSpace(bot.Secret)
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	return strings.TrimSpace(b.cfg.TelegramToken)
}

func (b *imBridge) platformBaseURL(p imPlatform, fallback string) string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if u := strings.TrimRight(b.baseURLs[p], "/"); u != "" {
		return u
	}
	if p == platformTelegram && b.cfg.TelegramBaseURL != "" {
		return strings.TrimRight(b.cfg.TelegramBaseURL, "/")
	}
	return strings.TrimRight(fallback, "/")
}

func isImageFile(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif":
		return true
	default:
		return false
	}
}

// postMultipartFile uploads a local image or document file to a platform multipart API.
func (b *imBridge) postMultipartFile(ctx context.Context, rawURL string, headers map[string]string, fields map[string]string, fileField, filePath string) error {
	if err := b.validateOutboundURL(rawURL); err != nil {
		return err
	}
	data, err := os.ReadFile(filePath)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	fw, err := mw.CreateFormFile(fileField, filepath.Base(filePath))
	if err != nil {
		return err
	}
	if _, err := fw.Write(data); err != nil {
		return err
	}
	_ = mw.Close()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, &buf)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

// splitSmartBubbles splits long replies into chat-friendly bubbles respecting paragraph,
// newline, and word boundaries without exceeding maxChars runes per bubble.
func splitSmartBubbles(text string, maxChars int) []string {
	if maxChars < 200 {
		maxChars = defaultMaxBubbleChars
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil
	}
	runes := []rune(trimmed)
	if len(runes) <= maxChars {
		return []string{trimmed}
	}
	var out []string
	for len(runes) > maxChars {
		cut := maxChars
		window := string(runes[:maxChars])
		if idx := strings.LastIndex(window, "\n\n"); idx > maxChars/2 {
			cut = len([]rune(window[:idx]))
		} else if idx := strings.LastIndex(window, "\n"); idx > maxChars/2 {
			cut = len([]rune(window[:idx]))
		} else if idx := strings.LastIndex(window, " "); idx > maxChars/2 {
			cut = len([]rune(window[:idx]))
		}
		chunk := strings.TrimSpace(string(runes[:cut]))
		if chunk != "" {
			out = append(out, chunk)
		}
		runes = []rune(strings.TrimLeft(string(runes[cut:]), " \n\t"))
	}
	if tail := strings.TrimSpace(string(runes)); tail != "" {
		out = append(out, tail)
	}
	return out
}

func (b *imBridge) callMyCodeRPC(ctx context.Context, method string, params any, out any) error {
	b.mu.RLock()
	baseURL := b.cfg.MyCodeServerURL
	token := b.cfg.MyCodeToken
	b.mu.RUnlock()

	if baseURL == "" {
		return errors.New("mycode_server_url is not configured")
	}
	payload := map[string]any{
		"jsonrpc": "2.0",
		"id":      time.Now().UnixNano(),
		"method":  method,
		"params":  params,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v1/desktop/rpc", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("mycode rpc HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if out == nil {
		return nil
	}
	var rpcResp struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&rpcResp); err != nil {
		return err
	}
	if rpcResp.Error != nil {
		return errors.New(rpcResp.Error.Message)
	}
	if len(rpcResp.Result) > 0 {
		return json.Unmarshal(rpcResp.Result, out)
	}
	return nil
}

func (b *imBridge) validateOutboundURL(rawURL string) error {
	if b.allowCustomHosts {
		return nil
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return err
	}
	host := strings.ToLower(u.Hostname())
	allowed := []string{
		"ilinkai.weixin.qq.com", "novac2c.cdn.weixin.qq.com",
		"open.feishu.cn", "accounts.feishu.cn", "open.larksuite.com", "accounts.larksuite.com",
		"api.dingtalk.com", "oapi.dingtalk.com",
		"work.weixin.qq.com", "qyapi.weixin.qq.com",
		"bots.qq.com", "api.sgroup.qq.com", "api.q.qq.com",
		"slack.com", "wss-primary.slack.com", "wss-backup.slack.com",
		"api.telegram.org",
		"discord.com", "gateway.discord.gg",
		"web.whatsapp.com",
		"127.0.0.1", "localhost", "::1",
	}
	for _, a := range allowed {
		if host == a {
			return nil
		}
	}
	return fmt.Errorf("host %q is outside IM plugin allowed_hosts", host)
}

func (b *imBridge) postJSON(ctx context.Context, rawURL string, headers map[string]string, payload any) error {
	_, err := b.doJSON(ctx, http.MethodPost, rawURL, headers, payload)
	return err
}

func (b *imBridge) doJSON(ctx context.Context, method, rawURL string, headers map[string]string, payload any) ([]byte, error) {
	if err := b.validateOutboundURL(rawURL); err != nil {
		return nil, err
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
	resp, err := b.client.Do(req)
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

func (b *imBridge) recordError(msg string) {
	b.mu.Lock()
	b.stats.Errors++
	b.stats.LastEvent = msg
	b.mu.Unlock()
}
