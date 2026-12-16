package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

// BotResponder executes one prompt turn for a bot persona and returns its reply text.
type BotResponder func(ctx context.Context, bot BotPersona, prompt string) (string, error)

type botManager struct {
	mu                sync.RWMutex
	bots              map[string]*BotPersona
	rooms             map[string]*GroupRoom
	threadBotBindings map[string]string
	pendingTurns      map[string]chan turnResult
	roomCancels       map[string]context.CancelFunc
	cachedAgents      []sidecar.EnabledAgentSummary
	settings          BotsSettings
	ui                UIState
	serverURL         string
	token             string
	maxBotHops        int
	host              botHostClient
	onChange          func()
	client            *http.Client
	nowFn             func() time.Time
	responderFn       BotResponder
	turnTimeout       time.Duration
	seq               int
}

func newBotManager() *botManager {
	def := defaultBotsSettings()
	m := &botManager{
		bots:              make(map[string]*BotPersona),
		rooms:             make(map[string]*GroupRoom),
		threadBotBindings: make(map[string]string),
		pendingTurns:      make(map[string]chan turnResult),
		roomCancels:       make(map[string]context.CancelFunc),
		settings:          def,
		ui: UIState{
			DraftRoomMembers: make(map[string]bool),
			DraftRoomMode:    def.DefaultRoomMode,
		},
		serverURL:   def.ServerURL,
		maxBotHops:  def.MaxBotHops,
		client:      &http.Client{Timeout: 30 * time.Second},
		nowFn:       time.Now,
		turnTimeout: DefaultTurnWaitTimeout,
	}
	m.seedDefaults()
	m.ensureSelectionsLocked()
	return m
}

func (m *botManager) SetHost(hc botHostClient) {
	m.mu.Lock()
	m.host = hc
	m.mu.Unlock()
}

func (m *botManager) SetOnChange(fn func()) {
	m.mu.Lock()
	m.onChange = fn
	m.mu.Unlock()
}

func (m *botManager) emitChange() {
	m.mu.RLock()
	fn := m.onChange
	m.mu.RUnlock()
	if fn != nil {
		fn()
	}
}

func builtInPersonas(now time.Time) []BotPersona {
	return []BotPersona{
		{
			ID:           "bot-architect",
			Handle:       "architect",
			Name:         "系统架构师",
			Avatar:       "ARC",
			Tag:          "架构",
			Provider:     "antigravity",
			Model:        "gemini-4-neon",
			SystemPrompt: "专注模块化架构设计、包边界划分、状态不变量、并发安全性与可扩展演进方案；避免过度设计，所有建议给出清晰取舍与落地路径。",
			BuiltIn:      true,
			TopicSeq:     1,
			LastActiveAt: now,
		},
		{
			ID:           "bot-security",
			Handle:       "security",
			Name:         "安全审计专家",
			Avatar:       "SEC",
			Tag:          "安全",
			Provider:     "codex",
			Model:        "gpt-5-codex",
			SystemPrompt: "专注输入校验、命令与 SQL 注入面、SSRF/路径穿越、密钥与凭证保护、最小权限边界和鉴权缺陷审计，按风险等级给出可验证的修复方案。",
			BuiltIn:      true,
			TopicSeq:     1,
			LastActiveAt: now,
		},
		{
			ID:           "bot-frontend",
			Handle:       "frontend",
			Name:         "UI/UX 体验专家",
			Avatar:       "UI",
			Tag:          "前端",
			Provider:     "antigravity",
			Model:        "gemini-4-neon",
			SystemPrompt: "专注桌面原生视觉层级、克制的留白与卡片结构、清晰的交互反馈、浅色/深色对比度一致性以及无障碍易用性打磨。",
			BuiltIn:      true,
			TopicSeq:     1,
			LastActiveAt: now,
		},
		{
			ID:           "bot-reviewer",
			Handle:       "reviewer",
			Name:         "代码评审专家",
			Avatar:       "PR",
			Tag:          "评审",
			Provider:     "claude",
			Model:        "claude-sonnet-4",
			SystemPrompt: "专注 Diff 正确性审查、并发竞态、资源泄漏、边界条件缺失、向后兼容性与回归测试覆盖度，优先指出高影响问题。",
			BuiltIn:      true,
			TopicSeq:     1,
			LastActiveAt: now,
		},
		{
			ID:           "bot-qa",
			Handle:       "qa",
			Name:         "测试工程专家",
			Avatar:       "QA",
			Tag:          "测试",
			Provider:     "codex",
			Model:        "gpt-5-codex",
			SystemPrompt: "专注单元测试设计、异常分支与故障注入覆盖、并发竞态复现及端到端验证矩阵，确保关键路径具备确定性回归用例。",
			BuiltIn:      true,
			TopicSeq:     1,
			LastActiveAt: now,
		},
		{
			ID:           "bot-dba",
			Handle:       "dba",
			Name:         "数据库调优专家",
			Avatar:       "DBA",
			Tag:          "数据",
			Provider:     "claude",
			Model:        "claude-sonnet-4",
			SystemPrompt: "专注 SQLite / Postgres 表结构演进、复合索引策略、WAL 并发锁竞争、查询执行计划分析与零停机数据迁移方案。",
			BuiltIn:      true,
			TopicSeq:     1,
			LastActiveAt: now,
		},
	}
}

func (m *botManager) seedDefaults() {
	now := m.now().UTC()
	for _, b := range builtInPersonas(now) {
		cp := b
		m.bots[cp.ID] = &cp
	}
}

func (m *botManager) RestoreDefaultBots(ctx context.Context) int {
	m.mu.Lock()
	now := m.now().UTC()
	added := 0
	for _, b := range builtInPersonas(now) {
		if _, exists := m.bots[b.ID]; !exists {
			cp := b
			m.bots[cp.ID] = &cp
			added++
		}
	}
	m.ensureSelectionsLocked()
	m.mu.Unlock()
	if added > 0 {
		m.saveState(ctx)
	}
	return added
}

func (m *botManager) SeedStarterRoomIfEmpty(ctx context.Context) {
	m.mu.Lock()
	if len(m.rooms) > 0 {
		m.ensureSelectionsLocked()
		m.mu.Unlock()
		return
	}
	m.mu.Unlock()
	_, _ = m.CreateRoomFromTemplate(ctx, "arch-council", "")
}

func (m *botManager) applyConfig(raw map[string]any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if raw == nil {
		return
	}
	if v, ok := raw["mycode_server_url"].(string); ok && strings.TrimSpace(v) != "" {
		m.serverURL = strings.TrimRight(strings.TrimSpace(v), "/")
		m.settings.ServerURL = m.serverURL
	}
	if v, ok := raw["mycode_token"].(string); ok {
		m.token = strings.TrimSpace(v)
		m.settings.Token = m.token
	}
	if n, ok := raw["max_bot_hops"].(float64); ok && int(n) >= 1 && int(n) <= 12 {
		m.maxBotHops = int(n)
		m.settings.MaxBotHops = int(n)
	}
	if mode, ok := raw["default_room_mode"].(string); ok && strings.TrimSpace(mode) != "" {
		m.settings.DefaultRoomMode = normalizeRoomMode(mode)
	}
	if b, ok := raw["allow_pass"].(bool); ok {
		m.settings.AllowPass = b
	}
	if n, ok := raw["max_topic_turns"].(float64); ok && int(n) >= 5 && int(n) <= 500 {
		m.settings.MaxTopicTurns = int(n)
	}
	if n, ok := raw["max_topic_tokens"].(float64); ok && int(n) >= 10_000 && int(n) <= 2_000_000 {
		m.settings.MaxTopicTokens = int(n)
	}
	if n, ok := raw["topic_idle_hours"].(float64); ok && int(n) >= 1 && int(n) <= 720 {
		m.settings.TopicIdleHours = int(n)
	}
}

func (m *botManager) UpdateSettings(ctx context.Context, next BotsSettings) BotsSettings {
	norm := normalizeSettings(next)
	m.mu.Lock()
	m.settings = norm
	m.maxBotHops = norm.MaxBotHops
	m.turnTimeout = time.Duration(norm.TurnTimeoutSec) * time.Second
	m.serverURL = strings.TrimRight(strings.TrimSpace(norm.ServerURL), "/")
	m.token = strings.TrimSpace(norm.Token)
	m.mu.Unlock()
	m.saveState(ctx)
	return norm
}

func replyLanguageDirective(lang string) string {
	switch strings.TrimSpace(lang) {
	case "zh-Hans":
		return "\n请始终使用简体中文回复。"
	case "en":
		return "\nPlease reply strictly in English."
	default:
		return ""
	}
}

func (m *botManager) BulkApplyAgent(ctx context.Context, provider, model string) (int, error) {
	prov := strings.TrimSpace(provider)
	if prov == "" {
		return 0, errors.New("agent provider is required")
	}
	mod := strings.TrimSpace(model)
	m.mu.Lock()
	count := 0
	for _, b := range m.bots {
		b.Provider = prov
		if mod != "" {
			b.Model = mod
		}
		count++
	}
	m.mu.Unlock()
	m.saveState(ctx)
	return count, nil
}

func (m *botManager) AddAllExtraTemplates(ctx context.Context) int {
	existing := make(map[string]bool)
	for _, b := range m.ListBots() {
		existing[strings.ToLower(b.Handle)] = true
	}
	added := 0
	for _, tpl := range extraBotTemplates {
		if existing[strings.ToLower(tpl.Handle)] {
			continue
		}
		if _, err := m.CreateBot(BotPersona{
			Handle:       tpl.Handle,
			Name:         tpl.Name,
			Avatar:       tpl.Avatar,
			Tag:          tpl.Tag,
			Provider:     tpl.Provider,
			Model:        tpl.Model,
			SystemPrompt: tpl.SystemPrompt,
		}); err == nil {
			added++
		}
	}
	if added > 0 {
		m.saveState(ctx)
	}
	return added
}

func (m *botManager) ClearAllArchives(ctx context.Context) int {
	m.mu.Lock()
	cleared := 0
	for _, b := range m.bots {
		cleared += len(b.ArchivedTopics)
		b.ArchivedTopics = nil
	}
	m.mu.Unlock()
	if cleared > 0 {
		m.saveState(ctx)
	}
	return cleared
}

type exportedBotsBundle struct {
	Version    int          `json:"version"`
	ExportedAt time.Time    `json:"exported_at"`
	Settings   BotsSettings `json:"settings"`
	Bots       []BotPersona `json:"bots"`
}

func (m *botManager) ExportBotsJSON() (string, error) {
	bundle := exportedBotsBundle{
		Version:    3,
		ExportedAt: m.now().UTC(),
		Settings:   m.Settings(),
		Bots:       m.ListBots(),
	}
	// Strip sensitive token before clipboard export.
	bundle.Settings.Token = ""
	raw, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func (m *botManager) ImportBotsJSON(ctx context.Context, raw string) (added int, skipped int, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, 0, errors.New("请先粘贴需要导入的角色 JSON 数据")
	}
	var incoming []BotPersona
	if strings.HasPrefix(trimmed, "[") {
		if err := json.Unmarshal([]byte(trimmed), &incoming); err != nil {
			return 0, 0, fmt.Errorf("JSON 数组解析失败: %w", err)
		}
	} else {
		var bundle struct {
			Bots []BotPersona `json:"bots"`
		}
		if err := json.Unmarshal([]byte(trimmed), &bundle); err != nil {
			return 0, 0, fmt.Errorf("JSON 解析失败: %w", err)
		}
		incoming = bundle.Bots
	}
	if len(incoming) == 0 {
		return 0, 0, errors.New("未在 JSON 中找到有效的 bots 角色条目")
	}
	existing := make(map[string]bool)
	for _, b := range m.ListBots() {
		existing[strings.ToLower(b.Handle)] = true
	}
	for _, cand := range incoming {
		h := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(cand.Handle), "@"))
		if h == "" || existing[h] {
			skipped++
			continue
		}
		if _, cerr := m.CreateBot(BotPersona{
			Name:         cand.Name,
			Handle:       h,
			Avatar:       cand.Avatar,
			Tag:          cand.Tag,
			Provider:     cand.Provider,
			Model:        cand.Model,
			WorkDir:      cand.WorkDir,
			SystemPrompt: cand.SystemPrompt,
		}); cerr != nil {
			skipped++
			continue
		}
		existing[h] = true
		added++
	}
	if added > 0 {
		m.saveState(ctx)
	}
	return added, skipped, nil
}

func (m *botManager) TestRemoteConnection(ctx context.Context) (time.Duration, error) {
	m.mu.RLock()
	baseURL := strings.TrimRight(strings.TrimSpace(m.serverURL), "/")
	token := strings.TrimSpace(m.token)
	cli := m.client
	m.mu.RUnlock()
	if baseURL == "" {
		return 0, errors.New("未配置远程服务地址")
	}
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	start := time.Now()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, baseURL+"/healthz", nil)
	if err != nil {
		return 0, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := cli.Do(req)
	elapsed := time.Since(start)
	if err != nil {
		return elapsed, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 500 {
		return elapsed, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return elapsed, nil
}

func (m *botManager) Settings() BotsSettings {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.settings
}

func (m *botManager) HasNativeHost() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.host != nil
}

func (m *botManager) now() time.Time {
	if m.nowFn != nil {
		return m.nowFn()
	}
	return time.Now()
}

func (m *botManager) ensureSelectionsLocked() {
	if m.ui.DraftRoomMembers == nil {
		m.ui.DraftRoomMembers = make(map[string]bool)
	}
	if m.ui.SelectedBotID != "" {
		if _, ok := m.bots[m.ui.SelectedBotID]; !ok {
			m.ui.SelectedBotID = ""
		}
	}
	if m.ui.SelectedBotID == "" && len(m.bots) > 0 {
		ids := make([]string, 0, len(m.bots))
		for id := range m.bots {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		m.ui.SelectedBotID = ids[0]
	}
	if m.ui.SelectedRoomID != "" {
		if _, ok := m.rooms[m.ui.SelectedRoomID]; !ok {
			m.ui.SelectedRoomID = ""
		}
	}
	if m.ui.SelectedRoomID == "" && len(m.rooms) > 0 {
		ids := make([]string, 0, len(m.rooms))
		for id := range m.rooms {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		m.ui.SelectedRoomID = ids[0]
	}
}

func normalizeHandle(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func (m *botManager) CreateBot(in BotPersona) (BotPersona, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.SystemPrompt = strings.TrimSpace(in.SystemPrompt)
	if in.Name == "" || in.SystemPrompt == "" {
		return BotPersona{}, errors.New("name and system_prompt are required")
	}
	handle := normalizeHandle(in.Handle)
	if handle == "" {
		handle = normalizeHandle(in.Name)
	}
	if handle == "" {
		return BotPersona{}, errors.New("valid handle (a-z, 0-9, -, _) is required")
	}
	in.Handle = handle
	if strings.TrimSpace(in.Provider) == "" {
		in.Provider = "antigravity"
	} else {
		in.Provider = strings.ToLower(strings.TrimSpace(in.Provider))
	}
	in.Model = strings.TrimSpace(in.Model)
	in.WorkDir = strings.TrimSpace(in.WorkDir)
	in.Tag = strings.TrimSpace(in.Tag)
	if strings.TrimSpace(in.Avatar) == "" {
		in.Avatar = strings.ToUpper(handle[:min(3, len(handle))])
	} else {
		in.Avatar = strings.ToUpper(strings.TrimSpace(in.Avatar))
		if len([]rune(in.Avatar)) > 4 {
			in.Avatar = string([]rune(in.Avatar)[:4])
		}
	}

	m.mu.Lock()
	for _, existing := range m.bots {
		if existing.Handle == in.Handle {
			m.mu.Unlock()
			return BotPersona{}, fmt.Errorf("bot handle @%s already exists", in.Handle)
		}
	}
	if strings.TrimSpace(in.ID) == "" {
		in.ID = "bot-" + in.Handle
	}
	in.TopicSeq = 1
	in.LastActiveAt = m.now().UTC()
	cp := in
	m.bots[cp.ID] = &cp
	m.ui.SelectedBotID = cp.ID
	m.mu.Unlock()

	m.saveState(context.Background())
	return cp, nil
}

func (m *botManager) UpdateBot(id string, patch BotPersona) (BotPersona, error) {
	patch.Name = strings.TrimSpace(patch.Name)
	patch.SystemPrompt = strings.TrimSpace(patch.SystemPrompt)
	if patch.Name == "" || patch.SystemPrompt == "" {
		return BotPersona{}, errors.New("name and system_prompt are required")
	}
	handle := normalizeHandle(patch.Handle)
	if handle == "" {
		return BotPersona{}, errors.New("valid handle (a-z, 0-9, -, _) is required")
	}

	m.mu.Lock()
	cur, ok := m.bots[id]
	if !ok {
		m.mu.Unlock()
		return BotPersona{}, errors.New("bot not found")
	}
	for otherID, existing := range m.bots {
		if otherID != id && existing.Handle == handle {
			m.mu.Unlock()
			return BotPersona{}, fmt.Errorf("bot handle @%s already exists", handle)
		}
	}
	cur.Name = patch.Name
	cur.Handle = handle
	cur.SystemPrompt = patch.SystemPrompt
	if p := strings.ToLower(strings.TrimSpace(patch.Provider)); p != "" {
		cur.Provider = p
	}
	cur.Model = strings.TrimSpace(patch.Model)
	cur.WorkDir = strings.TrimSpace(patch.WorkDir)
	cur.Tag = strings.TrimSpace(patch.Tag)
	if av := strings.ToUpper(strings.TrimSpace(patch.Avatar)); av != "" {
		if len([]rune(av)) > 4 {
			av = string([]rune(av)[:4])
		}
		cur.Avatar = av
	} else {
		cur.Avatar = strings.ToUpper(handle[:min(3, len(handle))])
	}
	cp := *cur
	m.mu.Unlock()

	m.saveState(context.Background())
	return cp, nil
}

func (m *botManager) DuplicateBot(id string) (BotPersona, error) {
	m.mu.RLock()
	src, ok := m.bots[id]
	if !ok {
		m.mu.RUnlock()
		return BotPersona{}, errors.New("bot not found")
	}
	cp := *src
	existingHandles := make(map[string]bool, len(m.bots))
	for _, b := range m.bots {
		existingHandles[b.Handle] = true
	}
	m.mu.RUnlock()

	base := cp.Handle + "-copy"
	cand := base
	for i := 2; existingHandles[cand]; i++ {
		cand = fmt.Sprintf("%s-%d", cp.Handle, i)
	}
	cp.ID = ""
	cp.Handle = cand
	cp.Name = cp.Name + " 副本"
	cp.BuiltIn = false
	cp.ActiveThreadID = ""
	cp.TurnCount = 0
	cp.EstTokens = 0
	cp.ActiveSnippets = nil
	cp.ArchivedTopics = nil
	return m.CreateBot(cp)
}

func (m *botManager) DeleteBot(id string) bool {
	m.mu.Lock()
	if _, ok := m.bots[id]; !ok {
		m.mu.Unlock()
		return false
	}
	delete(m.bots, id)
	for _, r := range m.rooms {
		filtered := r.MemberIDs[:0]
		for _, mid := range r.MemberIDs {
			if mid != id {
				filtered = append(filtered, mid)
			}
		}
		r.MemberIDs = filtered
	}
	if m.ui.SelectedBotID == id {
		m.ui.SelectedBotID = ""
	}
	if m.ui.EditingBotID == id {
		m.ui.EditingBotID = ""
	}
	m.ensureSelectionsLocked()
	m.mu.Unlock()
	m.saveState(context.Background())
	return true
}

func (m *botManager) ListBots() []BotPersona {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]BotPersona, 0, len(m.bots))
	for _, b := range m.bots {
		out = append(out, *b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Handle < out[j].Handle })
	return out
}

func (m *botManager) FindByHandleOrID(key string) (BotPersona, bool) {
	norm := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(key), "@"))
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, b := range m.bots {
		if strings.EqualFold(b.ID, norm) || strings.EqualFold(b.Handle, norm) {
			return *b, true
		}
	}
	return BotPersona{}, false
}

// RotateBotTopic explicitly archives the bot's active topic and starts a fresh topic sequence.
func (m *botManager) RotateBotTopic(botID, reason string) (TopicArchive, int, error) {
	m.mu.Lock()
	bot, ok := m.bots[botID]
	if !ok {
		m.mu.Unlock()
		return TopicArchive{}, 0, errors.New("bot not found")
	}
	if reason == "" {
		reason = "manual_rotation"
	}
	now := m.now().UTC()
	arc := m.archiveActiveTopicLocked(bot, reason, now)
	seq := bot.TopicSeq
	m.mu.Unlock()
	m.saveState(context.Background())
	return arc, seq, nil
}

func (m *botManager) archiveActiveTopicLocked(bot *BotPersona, reason string, now time.Time) TopicArchive {
	snippetPreview := strings.Join(lastN(bot.ActiveSnippets, 3), " | ")
	if snippetPreview == "" {
		snippetPreview = "无对话摘要片段"
	}
	summary := fmt.Sprintf("Topic #%d (%d turns, ~%d tokens): %s", bot.TopicSeq, bot.TurnCount, bot.EstTokens, snippetPreview)
	arc := TopicArchive{
		TopicSeq:  bot.TopicSeq,
		BotID:     bot.ID,
		BotHandle: bot.Handle,
		BotName:   bot.Name,
		Turns:     bot.TurnCount,
		EstTokens: bot.EstTokens,
		Reason:    reason,
		Summary:   summary,
		Snippets:  append([]string(nil), bot.ActiveSnippets...),
		ClosedAt:  now,
	}
	bot.ArchivedTopics = append(bot.ArchivedTopics, arc)
	maxArch := m.settings.MaxArchivedTopics
	if maxArch <= 0 {
		maxArch = MaxArchivedTopicsPerBot
	}
	if len(bot.ArchivedTopics) > maxArch {
		bot.ArchivedTopics = bot.ArchivedTopics[len(bot.ArchivedTopics)-maxArch:]
	}
	bot.TopicSeq++
	bot.TurnCount = 0
	bot.EstTokens = 0
	bot.ActiveSnippets = nil
	bot.ActiveThreadID = ""
	bot.LastActiveAt = now
	return arc
}

// RecordBotTurn updates a bot's 1-on-1 session metrics and rotates to a fresh Topic
// when context becomes cold (>idle hours) or bloated (>=max turns or >=max tokens).
func (m *botManager) RecordBotTurn(botID, userPrompt, assistantReply string) (rotated bool, topicSeq int, err error) {
	m.mu.Lock()
	bot, ok := m.bots[botID]
	if !ok {
		m.mu.Unlock()
		return false, 0, errors.New("bot not found")
	}
	now := m.now().UTC()
	maxTurns := m.settings.MaxTopicTurns
	if maxTurns <= 0 {
		maxTurns = MaxTopicTurns
	}
	maxTokens := m.settings.MaxTopicTokens
	if maxTokens <= 0 {
		maxTokens = MaxTopicTokens
	}
	idleDur := time.Duration(m.settings.TopicIdleHours) * time.Hour
	if idleDur <= 0 {
		idleDur = TopicIdleRotation
	}

	reason := ""
	if m.settings.AutoRotateEnabled {
		switch {
		case !bot.LastActiveAt.IsZero() && now.Sub(bot.LastActiveAt) >= idleDur && bot.TurnCount > 0:
			reason = "idle_timeout_24h"
		case bot.TurnCount >= maxTurns:
			reason = "max_turns_reached"
		case bot.EstTokens >= maxTokens:
			reason = "token_budget_reached"
		}
	}
	if reason != "" {
		m.archiveActiveTopicLocked(bot, reason, now)
		rotated = true
	}

	est := max(1, (len(userPrompt)+len(assistantReply))/4)
	bot.TurnCount++
	bot.EstTokens += est
	bot.LastActiveAt = now
	snippet := strings.TrimSpace(userPrompt)
	if snippet == "" {
		snippet = strings.TrimSpace(assistantReply)
	}
	if len([]rune(snippet)) > 120 {
		snippet = string([]rune(snippet)[:120]) + "…"
	}
	if snippet != "" {
		bot.ActiveSnippets = append(bot.ActiveSnippets, snippet)
		if len(bot.ActiveSnippets) > 20 {
			bot.ActiveSnippets = bot.ActiveSnippets[len(bot.ActiveSnippets)-20:]
		}
	}
	seq := bot.TopicSeq
	m.mu.Unlock()

	m.saveState(context.Background())
	return rotated, seq, nil
}

// SearchArchivedTranscripts searches rotated topic archives for a bot (or all bots if botID=="").
func (m *botManager) SearchArchivedTranscripts(botID, query string) []TopicArchive {
	q := strings.ToLower(strings.TrimSpace(query))
	m.mu.RLock()
	defer m.mu.RUnlock()

	var matches []TopicArchive
	for _, bot := range m.bots {
		if botID != "" && bot.ID != botID && bot.Handle != botID {
			continue
		}
		for _, arc := range bot.ArchivedTopics {
			enriched := arc
			if enriched.BotID == "" {
				enriched.BotID = bot.ID
			}
			if enriched.BotHandle == "" {
				enriched.BotHandle = bot.Handle
			}
			if enriched.BotName == "" {
				enriched.BotName = bot.Name
			}
			if q == "" || strings.Contains(strings.ToLower(enriched.Summary), q) ||
				strings.Contains(strings.ToLower(enriched.BotHandle), q) ||
				strings.Contains(strings.ToLower(enriched.BotName), q) {
				matches = append(matches, enriched)
				continue
			}
			for _, sn := range enriched.Snippets {
				if strings.Contains(strings.ToLower(sn), q) {
					matches = append(matches, enriched)
					break
				}
			}
		}
	}
	sort.Slice(matches, func(i, j int) bool {
		return matches[i].ClosedAt.After(matches[j].ClosedAt)
	})
	return matches
}

// LaunchBotOneOnOne starts (or continues) a real native desktop conversation with
// the bot's persona instructions, preferred Agent, and workspace binding.
func (m *botManager) LaunchBotOneOnOne(ctx context.Context, botID, userPrompt, workDir string) (string, error) {
	bot, ok := m.FindByHandleOrID(botID)
	if !ok {
		return "", errors.New("bot not found")
	}
	m.mu.RLock()
	hc := m.host
	m.mu.RUnlock()
	if hc == nil {
		return "", errors.New("desktop host dispatcher unavailable")
	}
	prompt := strings.TrimSpace(userPrompt)
	if prompt == "" {
		prompt = fmt.Sprintf("你好 @%s，请以「%s」的身份做好准备，并简短说明你能在本项目中提供的核心帮助。", bot.Handle, bot.Name)
	}
	sysPrompt := formatBotContextMarkdown(bot) + replyLanguageDirective(m.Settings().ReplyLanguage)
	if m.Settings().CarryArchiveSummary && len(bot.ArchivedTopics) > 0 {
		last := bot.ArchivedTopics[len(bot.ArchivedTopics)-1]
		sysPrompt += "\n\n[Previous Topic Summary]\n" + last.Summary
	}
	fullPrompt := fmt.Sprintf("%s\n\n---\n%s", sysPrompt, prompt)
	proj := strings.TrimSpace(workDir)
	if proj == "" {
		proj = strings.TrimSpace(bot.WorkDir)
	}

	dispatchCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	res, err := hc.TaskDispatch(dispatchCtx, sidecar.TaskDispatchRequest{
		Project:         proj,
		Agent:           bot.Provider,
		Prompt:          fullPrompt,
		Title:           bot.Name,
		GroupKey:        "bot",
		Badge:           "@" + bot.Handle,
		SourcePlugin:    "mycode-agent-bots",
		PersonaEntityID: bot.ID,
	})
	if err != nil {
		return "", err
	}
	if res == nil || strings.TrimSpace(res.ThreadID) == "" {
		return "", errors.New("empty thread_id returned by host")
	}
	tid := strings.TrimSpace(res.ThreadID)
	m.mu.Lock()
	if cur, exists := m.bots[bot.ID]; exists {
		cur.ActiveThreadID = tid
		cur.LastActiveAt = m.now().UTC()
	}
	m.threadBotBindings[tid] = bot.ID
	m.mu.Unlock()
	m.saveState(ctx)
	return tid, nil
}

// CreateRoom creates a multi-bot group collaboration room enforcing 2..6 members.
func (m *botManager) CreateRoom(name string, memberIDs []string) (GroupRoom, error) {
	m.mu.RLock()
	defMode := m.settings.DefaultRoomMode
	m.mu.RUnlock()
	return m.CreateRoomWithOptions(name, "", defMode, "", memberIDs)
}

func (m *botManager) CreateRoomWithOptions(name, description string, mode RoomMode, workDir string, memberIDs []string) (GroupRoom, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return GroupRoom{}, errors.New("room name is required")
	}
	m.mu.Lock()
	seen := make(map[string]bool)
	resolved := make([]string, 0, len(memberIDs))
	for _, raw := range memberIDs {
		norm := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(raw), "@"))
		var foundID string
		for _, b := range m.bots {
			if strings.EqualFold(b.ID, norm) || strings.EqualFold(b.Handle, norm) {
				foundID = b.ID
				break
			}
		}
		if foundID == "" {
			m.mu.Unlock()
			return GroupRoom{}, fmt.Errorf("unknown bot member %q", raw)
		}
		if !seen[foundID] {
			seen[foundID] = true
			resolved = append(resolved, foundID)
		}
	}
	if len(resolved) < MinRoomMembers || len(resolved) > MaxRoomMembers {
		m.mu.Unlock()
		return GroupRoom{}, fmt.Errorf("group room requires %d..%d distinct bots, got %d", MinRoomMembers, MaxRoomMembers, len(resolved))
	}

	m.seq++
	now := m.now().UTC()
	room := &GroupRoom{
		ID:          fmt.Sprintf("room-%d", m.seq),
		Name:        name,
		Description: strings.TrimSpace(description),
		Mode:        normalizeRoomMode(string(mode)),
		WorkDir:     strings.TrimSpace(workDir),
		MemberIDs:   resolved,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	m.rooms[room.ID] = room
	m.ui.SelectedRoomID = room.ID
	cp := *room
	m.mu.Unlock()

	m.saveState(context.Background())
	return cp, nil
}

func (m *botManager) CreateRoomFromTemplate(ctx context.Context, tplID, workDir string) (GroupRoom, error) {
	var found *RoomTemplate
	for i := range builtInRoomTemplates {
		if builtInRoomTemplates[i].ID == tplID {
			found = &builtInRoomTemplates[i]
			break
		}
	}
	if found == nil {
		return GroupRoom{}, fmt.Errorf("unknown room template %q", tplID)
	}
	// Ensure default personas exist before building template rooms.
	m.RestoreDefaultBots(ctx)
	room, err := m.CreateRoomWithOptions(found.NameZH, found.DescZH, found.Mode, workDir, found.MemberHandles)
	if err != nil {
		return GroupRoom{}, err
	}
	m.mu.Lock()
	m.ui.SelectedRoomID = room.ID
	m.ui.CreatingRoom = false
	m.ui.RoomInputSeed = found.SamplePrompt
	m.ui.RoomInputNonce++
	m.mu.Unlock()
	return room, nil
}

func (m *botManager) SetRoomMode(roomID string, mode RoomMode) error {
	m.mu.Lock()
	room, ok := m.rooms[roomID]
	if !ok {
		m.mu.Unlock()
		return errors.New("room not found")
	}
	room.Mode = normalizeRoomMode(string(mode))
	room.UpdatedAt = m.now().UTC()
	m.mu.Unlock()
	m.saveState(context.Background())
	return nil
}

func (m *botManager) SetRoomWorkDir(roomID, workDir string) error {
	m.mu.Lock()
	room, ok := m.rooms[roomID]
	if !ok {
		m.mu.Unlock()
		return errors.New("room not found")
	}
	room.WorkDir = strings.TrimSpace(workDir)
	room.UpdatedAt = m.now().UTC()
	m.mu.Unlock()
	m.saveState(context.Background())
	return nil
}

func (m *botManager) ToggleRoomMember(roomID, botID string) (bool, error) {
	m.mu.Lock()
	room, ok := m.rooms[roomID]
	if !ok {
		m.mu.Unlock()
		return false, errors.New("room not found")
	}
	if _, exists := m.bots[botID]; !exists {
		m.mu.Unlock()
		return false, errors.New("bot not found")
	}
	idx := -1
	for i, mid := range room.MemberIDs {
		if mid == botID {
			idx = i
			break
		}
	}
	added := false
	if idx >= 0 {
		if len(room.MemberIDs) <= MinRoomMembers {
			m.mu.Unlock()
			return false, fmt.Errorf("房间至少需要保留 %d 名角色成员", MinRoomMembers)
		}
		room.MemberIDs = append(room.MemberIDs[:idx], room.MemberIDs[idx+1:]...)
	} else {
		if len(room.MemberIDs) >= MaxRoomMembers {
			m.mu.Unlock()
			return false, fmt.Errorf("房间最多容纳 %d 名角色成员", MaxRoomMembers)
		}
		room.MemberIDs = append(room.MemberIDs, botID)
		added = true
	}
	room.UpdatedAt = m.now().UTC()
	m.mu.Unlock()
	m.saveState(context.Background())
	return added, nil
}

func (m *botManager) ClearRoomMessages(roomID string) bool {
	m.StopRoom(roomID)
	m.mu.Lock()
	room, ok := m.rooms[roomID]
	if !ok {
		m.mu.Unlock()
		return false
	}
	room.Messages = nil
	room.PassCount = 0
	room.LastError = ""
	room.UpdatedAt = m.now().UTC()
	m.mu.Unlock()
	m.saveState(context.Background())
	return true
}

func (m *botManager) DeleteRoom(roomID string) bool {
	m.StopRoom(roomID)
	m.mu.Lock()
	if _, ok := m.rooms[roomID]; !ok {
		m.mu.Unlock()
		return false
	}
	delete(m.rooms, roomID)
	if m.ui.SelectedRoomID == roomID {
		m.ui.SelectedRoomID = ""
	}
	m.ensureSelectionsLocked()
	m.mu.Unlock()
	m.saveState(context.Background())
	return true
}

func (m *botManager) GetRoom(roomID string) (GroupRoom, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	r, ok := m.rooms[roomID]
	if !ok {
		return GroupRoom{}, false
	}
	cp := *r
	cp.MemberIDs = append([]string(nil), r.MemberIDs...)
	cp.Messages = append([]RoomMessage(nil), r.Messages...)
	return cp, true
}

func (m *botManager) ListRooms() []GroupRoom {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]GroupRoom, 0, len(m.rooms))
	for _, r := range m.rooms {
		cp := *r
		cp.MemberIDs = append([]string(nil), r.MemberIDs...)
		cp.Messages = append([]RoomMessage(nil), r.Messages...)
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (m *botManager) StopRoom(roomID string) bool {
	m.mu.Lock()
	cancel, running := m.roomCancels[roomID]
	delete(m.roomCancels, roomID)
	if r := m.rooms[roomID]; r != nil {
		r.Running = false
		r.ActiveSpeaker = ""
		r.ActiveHop = 0
	}
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if running {
		m.emitChange()
	}
	return running
}

// BuildNewSessionTarget prepares a zero-warmup native blank chat canvas target
// bound to a persona bot so the user's first real prompt applies system instructions
// transparently and files the thread under the left sidebar's "Bot" section.
func (m *botManager) BuildNewSessionTarget(botID string) (*sdui.NewSessionTarget, error) {
	bot, ok := m.FindByHandleOrID(botID)
	if !ok {
		return nil, fmt.Errorf("bot %q not found", botID)
	}
	cfg := m.Settings()
	sysPrompt := formatBotContextMarkdown(bot) + replyLanguageDirective(cfg.ReplyLanguage)
	if cfg.CarryArchiveSummary && len(bot.ArchivedTopics) > 0 {
		last := bot.ArchivedTopics[len(bot.ArchivedTopics)-1]
		sysPrompt += "\n\n[Previous Topic Summary]\n" + last.Summary
	}
	wd := bot.WorkDir
	if cfg.OneOnOneWorkspacePolicy == "quick" {
		wd = ""
	}
	return &sdui.NewSessionTarget{
		GroupKey:     "bot",
		PluginID:     "mycode-agent-bots",
		EntityID:     bot.ID,
		Title:        bot.Name,
		Badge:        "@" + bot.Handle,
		Avatar:       bot.Avatar,
		Subtitle:     bot.SystemPrompt,
		SystemPrompt: sysPrompt,
		Provider:     bot.Provider,
		ModelID:      bot.Model,
		WorkDir:      wd,
		Suggestions:  personaSuggestions(bot.Handle),
	}, nil
}

// HandleTurnCompleted bridges host `on_turn_completed` events back into pending
// multi-bot room orchestration turns and 1-on-1 bot topic rotation counters.
func (m *botManager) HandleTurnCompleted(threadID, prompt, reply, outcome string) bool {
	return m.HandleTurnCompletedWithPersona(threadID, "", prompt, reply, outcome)
}

// HandleTurnCompletedWithPersona additionally auto-binds native 1-on-1 persona
// threads launched via zero-warmup blank canvases carrying persona_entity_id.
func (m *botManager) HandleTurnCompletedWithPersona(threadID, personaEntityID, prompt, reply, outcome string) bool {
	tid := strings.TrimSpace(threadID)
	if tid == "" {
		return false
	}
	m.mu.Lock()
	ch, isPending := m.pendingTurns[tid]
	if isPending {
		delete(m.pendingTurns, tid)
	}
	botID, isBound := m.threadBotBindings[tid]
	if !isBound && strings.TrimSpace(personaEntityID) != "" {
		pid := strings.TrimSpace(personaEntityID)
		if b, exists := m.bots[pid]; exists {
			botID = b.ID
			isBound = true
			m.threadBotBindings[tid] = b.ID
			b.ActiveThreadID = tid
		}
	}
	m.mu.Unlock()

	if isPending && ch != nil {
		select {
		case ch <- turnResult{reply: strings.TrimSpace(reply), outcome: outcome}:
		default:
		}
		return true
	}
	if isBound && botID != "" {
		_, _, _ = m.RecordBotTurn(botID, prompt, reply)
		m.emitChange()
		return true
	}
	return false
}

var mentionRe = regexp.MustCompile(`@([a-zA-Z0-9_-]{1,32})`)

func extractMentions(text string) []string {
	matches := mentionRe.FindAllStringSubmatch(text, -1)
	seen := make(map[string]bool)
	var out []string
	for _, sub := range matches {
		h := strings.ToLower(sub[1])
		if !seen[h] {
			seen[h] = true
			out = append(out, h)
		}
	}
	return out
}

func isPassReply(reply string) bool {
	norm := strings.ToUpper(strings.TrimSpace(reply))
	return norm == "PASS" || norm == "[PASS]" || norm == "`PASS`"
}

// StartRoomTurnAsync kicks off non-blocking room orchestration so the UI stays responsive
// and streams live status updates as each bot speaks.
func (m *botManager) StartRoomTurnAsync(roomID, text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return errors.New("message text is required")
	}
	m.mu.Lock()
	room, ok := m.rooms[roomID]
	if !ok {
		m.mu.Unlock()
		return errors.New("room not found")
	}
	if room.Running {
		m.mu.Unlock()
		return errors.New("当前房间正在进行多角色讨论，请等待完成或先点击停止")
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.roomCancels[roomID] = cancel
	room.Running = true
	room.LastError = ""
	roomName := room.Name
	m.mu.Unlock()

	go func() {
		defer func() {
			cancel()
			m.mu.Lock()
			delete(m.roomCancels, roomID)
			if r := m.rooms[roomID]; r != nil {
				r.Running = false
				r.ActiveSpeaker = ""
				r.ActiveHop = 0
			}
			m.mu.Unlock()
			m.saveState(context.Background())
			m.emitChange()
		}()
		delivered, err := m.postRoomMessageInternal(ctx, roomID, text, true)
		if err != nil && !errors.Is(err, context.Canceled) {
			m.mu.Lock()
			if r := m.rooms[roomID]; r != nil {
				r.LastError = err.Error()
				r.Messages = append(r.Messages, RoomMessage{
					ID:         fmt.Sprintf("rm-err-%d", m.now().UnixNano()),
					Sender:     "system",
					SenderName: "系统提示",
					Avatar:     "SYS",
					Text:       "执行失败：" + err.Error(),
					IsError:    true,
					Timestamp:  m.now().UTC(),
				})
			}
			m.mu.Unlock()
		} else if len(delivered) > 0 {
			m.mu.RLock()
			hc := m.host
			notify := m.settings.NotifyOnRoomComplete
			m.mu.RUnlock()
			if hc != nil && notify {
				nc, ncancel := context.WithTimeout(context.Background(), 3*time.Second)
				_ = hc.Notify(nc, "角色协作完成 · "+roomName, fmt.Sprintf("本轮共产生 %d 条角色回复", len(delivered)), sdui.ToneSuccess)
				ncancel()
			}
		}
	}()
	return nil
}

// PostRoomMessage appends a user message and orchestrates bot turns according to the
// room's collaboration mode (mention / roundtable / pipeline).
func (m *botManager) PostRoomMessage(ctx context.Context, roomID, text string) ([]RoomMessage, error) {
	return m.postRoomMessageInternal(ctx, roomID, text, false)
}

func (m *botManager) postRoomMessageInternal(ctx context.Context, roomID, text string, liveUI bool) ([]RoomMessage, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, errors.New("message text is required")
	}

	m.mu.Lock()
	room, ok := m.rooms[roomID]
	if !ok {
		m.mu.Unlock()
		return nil, errors.New("room not found")
	}
	maxHops := m.maxBotHops
	if maxHops <= 0 {
		maxHops = DefaultMaxBotHops
	}
	allowPass := m.settings.AllowPass
	mode := normalizeRoomMode(string(room.Mode))
	roomWorkDir := room.WorkDir
	members := make([]BotPersona, 0, len(room.MemberIDs))
	memberByHandle := make(map[string]BotPersona, len(room.MemberIDs))
	for _, mid := range room.MemberIDs {
		if b, exists := m.bots[mid]; exists {
			members = append(members, *b)
			memberByHandle[b.Handle] = *b
		}
	}
	now := m.now().UTC()
	userMsg := RoomMessage{
		ID:         fmt.Sprintf("rm-%d-%d", now.UnixNano(), len(room.Messages)+1),
		Sender:     "user",
		SenderName: "你",
		Avatar:     "YOU",
		Text:       text,
		Hop:        0,
		Mode:       mode,
		Timestamp:  now,
	}
	room.Messages = append(room.Messages, userMsg)
	room.UpdatedAt = now
	m.mu.Unlock()
	if liveUI {
		m.emitChange()
	}

	switch mode {
	case RoomModeRoundtable:
		return m.runRoundtable(ctx, roomID, roomWorkDir, text, members, memberByHandle, allowPass, liveUI)
	case RoomModePipeline:
		return m.runPipeline(ctx, roomID, roomWorkDir, members, allowPass, liveUI)
	default:
		return m.runMentionRouting(ctx, roomID, roomWorkDir, text, members, memberByHandle, maxHops, allowPass, liveUI)
	}
}

func (m *botManager) setActiveSpeaker(roomID, speaker string, hop int, liveUI bool) {
	m.mu.Lock()
	if r := m.rooms[roomID]; r != nil {
		r.ActiveSpeaker = speaker
		r.ActiveHop = hop
	}
	m.mu.Unlock()
	if liveUI {
		m.emitChange()
	}
}

func (m *botManager) appendRoomBotReply(roomID string, bot BotPersona, reply string, hop int, mode RoomMode, liveUI bool) RoomMessage {
	msg := RoomMessage{
		ID:         fmt.Sprintf("rm-%d-%s", m.now().UnixNano(), bot.Handle),
		Sender:     bot.Handle,
		SenderName: bot.Name,
		Avatar:     bot.Avatar,
		Provider:   bot.Provider,
		Text:       strings.TrimSpace(reply),
		Hop:        hop,
		Mode:       mode,
		Timestamp:  m.now().UTC(),
	}
	m.mu.Lock()
	if r := m.rooms[roomID]; r != nil {
		r.Messages = append(r.Messages, msg)
		maxRoomMsgs := m.settings.MaxRoomMessages
		if maxRoomMsgs <= 0 {
			maxRoomMsgs = MaxRoomMessagesRetained
		}
		if len(r.Messages) > maxRoomMsgs {
			r.Messages = r.Messages[len(r.Messages)-maxRoomMsgs:]
		}
		r.UpdatedAt = msg.Timestamp
	}
	m.mu.Unlock()
	if liveUI {
		m.emitChange()
	}
	return msg
}

func (m *botManager) runMentionRouting(ctx context.Context, roomID, roomWorkDir, text string, members []BotPersona, memberByHandle map[string]BotPersona, maxHops int, allowPass, liveUI bool) ([]RoomMessage, error) {
	type hopTask struct {
		bot BotPersona
		hop int
	}
	var queue []hopTask
	initialMentions := extractMentions(text)
	if len(initialMentions) > 0 {
		for _, h := range initialMentions {
			if bot, ok := memberByHandle[h]; ok {
				queue = append(queue, hopTask{bot: bot, hop: 1})
			}
		}
	} else {
		for _, bot := range members {
			queue = append(queue, hopTask{bot: bot, hop: 1})
		}
	}

	var delivered []RoomMessage
	totalBotTurns := 0

	for len(queue) > 0 {
		if err := ctx.Err(); err != nil {
			return delivered, err
		}
		task := queue[0]
		queue = queue[1:]
		if task.hop > maxHops || totalBotTurns >= maxHops*max(1, len(members)) {
			continue
		}
		totalBotTurns++
		m.setActiveSpeaker(roomID, "@"+task.bot.Handle, task.hop, liveUI)

		prompt := m.buildRoomPrompt(roomID, task.bot, RoomModeMention, members, allowPass)
		reply, err := m.invokeBot(ctx, task.bot, roomWorkDir, prompt)
		if err != nil {
			return delivered, err
		}
		if allowPass && isPassReply(reply) {
			m.mu.Lock()
			if r := m.rooms[roomID]; r != nil {
				r.PassCount++
			}
			m.mu.Unlock()
			if liveUI {
				m.emitChange()
			}
			continue
		}

		msg := m.appendRoomBotReply(roomID, task.bot, reply, task.hop, RoomModeMention, liveUI)
		delivered = append(delivered, msg)

		if task.hop < maxHops {
			for _, h := range extractMentions(reply) {
				if h == task.bot.Handle {
					continue
				}
				if target, ok := memberByHandle[h]; ok {
					queue = append(queue, hopTask{bot: target, hop: task.hop + 1})
				}
			}
		}
	}
	return delivered, nil
}

func (m *botManager) runRoundtable(ctx context.Context, roomID, roomWorkDir, text string, members []BotPersona, memberByHandle map[string]BotPersona, allowPass, liveUI bool) ([]RoomMessage, error) {
	targets := members
	if mentions := extractMentions(text); len(mentions) > 0 {
		var filtered []BotPersona
		for _, h := range mentions {
			if bot, ok := memberByHandle[h]; ok {
				filtered = append(filtered, bot)
			}
		}
		if len(filtered) > 0 {
			targets = filtered
		}
	}
	if len(targets) == 0 {
		return nil, nil
	}
	m.setActiveSpeaker(roomID, fmt.Sprintf("%d 位专家并发评审", len(targets)), 1, liveUI)

	type rtRes struct {
		bot   BotPersona
		reply string
		err   error
	}
	results := make([]rtRes, len(targets))
	var wg sync.WaitGroup
	for i, bot := range targets {
		wg.Add(1)
		go func(idx int, b BotPersona) {
			defer wg.Done()
			prompt := m.buildRoomPrompt(roomID, b, RoomModeRoundtable, members, allowPass)
			rep, err := m.invokeBot(ctx, b, roomWorkDir, prompt)
			results[idx] = rtRes{bot: b, reply: rep, err: err}
		}(i, bot)
	}
	wg.Wait()

	var delivered []RoomMessage
	var firstErr error
	for _, r := range results {
		if r.err != nil {
			if firstErr == nil {
				firstErr = r.err
			}
			continue
		}
		if allowPass && isPassReply(r.reply) {
			m.mu.Lock()
			if rm := m.rooms[roomID]; rm != nil {
				rm.PassCount++
			}
			m.mu.Unlock()
			continue
		}
		msg := m.appendRoomBotReply(roomID, r.bot, r.reply, 1, RoomModeRoundtable, liveUI)
		delivered = append(delivered, msg)
	}
	return delivered, firstErr
}

func (m *botManager) runPipeline(ctx context.Context, roomID, roomWorkDir string, members []BotPersona, allowPass, liveUI bool) ([]RoomMessage, error) {
	var delivered []RoomMessage
	for idx, bot := range members {
		if err := ctx.Err(); err != nil {
			return delivered, err
		}
		step := idx + 1
		m.setActiveSpeaker(roomID, fmt.Sprintf("@%s (%d/%d)", bot.Handle, step, len(members)), step, liveUI)
		prompt := m.buildRoomPrompt(roomID, bot, RoomModePipeline, members, allowPass)
		reply, err := m.invokeBot(ctx, bot, roomWorkDir, prompt)
		if err != nil {
			return delivered, err
		}
		if allowPass && isPassReply(reply) {
			m.mu.Lock()
			if rm := m.rooms[roomID]; rm != nil {
				rm.PassCount++
			}
			m.mu.Unlock()
			continue
		}
		msg := m.appendRoomBotReply(roomID, bot, reply, step, RoomModePipeline, liveUI)
		delivered = append(delivered, msg)
	}
	return delivered, nil
}

func (m *botManager) buildRoomPrompt(roomID string, bot BotPersona, mode RoomMode, members []BotPersona, allowPass bool) string {
	m.mu.RLock()
	room := m.rooms[roomID]
	histLimit := m.settings.RoomHistoryLimit
	if histLimit <= 0 {
		histLimit = 20
	}
	replyLang := m.settings.ReplyLanguage
	var lines []string
	if room != nil {
		start := max(0, len(room.Messages)-histLimit)
		for _, msg := range room.Messages[start:] {
			if msg.IsError {
				continue
			}
			lines = append(lines, fmt.Sprintf("[%s]: %s", msg.Sender, msg.Text))
		}
	}
	m.mu.RUnlock()

	var peers []string
	for _, mem := range members {
		if mem.Handle != bot.Handle {
			peers = append(peers, fmt.Sprintf("@%s (%s)", mem.Handle, mem.Name))
		}
	}
	modeHint := "协作模式：@提及路由。若需要其他专家补充，请在回复中直接 @对应句柄。"
	switch mode {
	case RoomModeRoundtable:
		modeHint = "协作模式：圆桌并发评审。请直接从你的专业视角给出独立、结构化的评估意见，无需等待或点名其他成员。"
	case RoomModePipeline:
		modeHint = "协作模式：顺序流水线。请承接前序专家的结论，补充你所在领域的具体方案与关键细节。"
	}
	passRule := ""
	if allowPass {
		passRule = "\n若本问题与你职责无关或无实质补充，请仅回复 PASS。"
	}
	langRule := replyLanguageDirective(replyLang)
	return fmt.Sprintf("Persona: %s (@%s)\nInstructions: %s\nTeammates: %s\n%s%s%s\n\nRoom Transcript:\n%s",
		bot.Name, bot.Handle, bot.SystemPrompt, strings.Join(peers, ", "), modeHint, passRule, langRule, strings.Join(lines, "\n"))
}

func (m *botManager) invokeBot(ctx context.Context, bot BotPersona, roomWorkDir, prompt string) (string, error) {
	m.mu.RLock()
	fn := m.responderFn
	hc := m.host
	baseURL := m.serverURL
	token := m.token
	httpCli := m.client
	waitTimeout := m.turnTimeout
	m.mu.RUnlock()

	if fn != nil {
		return fn(ctx, bot, prompt)
	}

	// Primary zero-config native desktop dispatch: launch real local Agent turn and
	// wait for its actual reply delivered via host `on_turn_completed` hook!
	if hc != nil {
		proj := strings.TrimSpace(roomWorkDir)
		if proj == "" {
			proj = strings.TrimSpace(bot.WorkDir)
		}
		dispatchCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		res, err := hc.TaskDispatch(dispatchCtx, sidecar.TaskDispatchRequest{
			Project:           proj,
			Agent:             bot.Provider,
			Prompt:            prompt,
			GroupKey:          "bot",
			Badge:             "@" + bot.Handle,
			SourcePlugin:      "mycode-agent-bots",
			PersonaEntityID:   bot.ID,
			HiddenFromSidebar: true,
		})
		cancel()
		if err == nil && res != nil && strings.TrimSpace(res.ThreadID) != "" {
			tid := strings.TrimSpace(res.ThreadID)
			ch := make(chan turnResult, 1)
			m.mu.Lock()
			m.pendingTurns[tid] = ch
			m.mu.Unlock()
			defer func() {
				m.mu.Lock()
				delete(m.pendingTurns, tid)
				m.mu.Unlock()
			}()

			if waitTimeout <= 0 {
				waitTimeout = DefaultTurnWaitTimeout
			}
			timer := time.NewTimer(waitTimeout)
			defer timer.Stop()
			select {
			case out := <-ch:
				if out.err != nil {
					return "", out.err
				}
				if strings.TrimSpace(out.reply) == "" {
					return fmt.Sprintf("（@%s 已完成会话 %s，无文本输出）", bot.Handle, tid), nil
				}
				return out.reply, nil
			case <-ctx.Done():
				return "", ctx.Err()
			case <-timer.C:
				return "", fmt.Errorf("@%s 等待回复超时（会话 %s）", bot.Handle, tid)
			}
		}
		if err != nil && strings.TrimSpace(baseURL) == "" {
			return "", err
		}
	}

	// Fallback: optional remote MyCode server RPC.
	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      time.Now().UnixNano(),
		"method":  "thread.create",
		"params": map[string]any{
			"workspace_mode": "quick",
			"provider":       bot.Provider,
			"model":          bot.Model,
			"prompt":         prompt,
		},
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(baseURL, "/")+"/api/v1/desktop/rpc", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := httpCli.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("bot dispatch HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var rpcResp struct {
		Result struct {
			ID       string `json:"id"`
			Messages []struct {
				Role string `json:"role"`
				Text string `json:"text"`
			} `json:"messages"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &rpcResp); err != nil {
		return "", err
	}
	if rpcResp.Error != nil {
		return "", errors.New(rpcResp.Error.Message)
	}
	for i := len(rpcResp.Result.Messages) - 1; i >= 0; i-- {
		if rpcResp.Result.Messages[i].Role == "assistant" {
			return rpcResp.Result.Messages[i].Text, nil
		}
	}
	return fmt.Sprintf("Dispatched to thread %s", rpcResp.Result.ID), nil
}

func (m *botManager) WorkspaceProjects(ctx context.Context) []string {
	projects, _ := m.WorkspaceSnapshotData(ctx)
	return projects
}

// WorkspaceSnapshotData fetches registered workspace project names and the
// host's currently enabled & installed local coding Agents (with their real
// selectable models) in a single reverse RPC call.
func (m *botManager) WorkspaceSnapshotData(ctx context.Context) ([]string, []sidecar.EnabledAgentSummary) {
	m.mu.RLock()
	hc := m.host
	cached := append([]sidecar.EnabledAgentSummary(nil), m.cachedAgents...)
	m.mu.RUnlock()
	if hc == nil {
		return nil, fallbackEnabledAgents(cached)
	}
	wctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	snap, err := hc.WorkspaceInfo(wctx)
	if err != nil || snap == nil {
		return nil, fallbackEnabledAgents(cached)
	}
	seen := make(map[string]bool)
	var out []string
	for _, repo := range snap.Repos {
		name := strings.TrimSpace(repo.Name)
		if name == "" {
			name = strings.TrimSpace(repo.Path)
		}
		if name != "" && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	agents := snap.EnabledAgents
	if len(agents) > 0 {
		m.mu.Lock()
		m.cachedAgents = append([]sidecar.EnabledAgentSummary(nil), agents...)
		m.mu.Unlock()
	} else {
		agents = fallbackEnabledAgents(cached)
	}
	return out, agents
}

func (m *botManager) EnabledAgents(ctx context.Context) []sidecar.EnabledAgentSummary {
	_, agents := m.WorkspaceSnapshotData(ctx)
	return agents
}

func fallbackEnabledAgents(cached []sidecar.EnabledAgentSummary) []sidecar.EnabledAgentSummary {
	if len(cached) > 0 {
		return cached
	}
	out := make([]sidecar.EnabledAgentSummary, 0, len(selectableProviders))
	for _, p := range selectableProviders {
		out = append(out, sidecar.EnabledAgentSummary{
			ID:   p,
			Name: p,
		})
	}
	return out
}

func buildAgentSelectOptions(agents []sidecar.EnabledAgentSummary, currentProvider string, includeUnenabledCurrent bool) (ids []string, labels []any, selectedIdx int) {
	cur := strings.TrimSpace(currentProvider)
	selectedIdx = -1
	for _, a := range agents {
		aid := strings.TrimSpace(a.ID)
		if aid == "" {
			continue
		}
		lbl := strings.TrimSpace(a.Name)
		if lbl == "" {
			lbl = aid
		}
		if strings.EqualFold(aid, cur) {
			selectedIdx = len(ids)
		}
		ids = append(ids, aid)
		labels = append(labels, lbl)
	}
	if selectedIdx < 0 && includeUnenabledCurrent && cur != "" {
		selectedIdx = len(ids)
		ids = append(ids, cur)
		labels = append(labels, sdui.Bi(cur+"（当前未启用）", cur+" (disabled)"))
	}
	if selectedIdx < 0 {
		selectedIdx = 0
	}
	return ids, labels, selectedIdx
}

func buildModelDropdownOptions(agents []sidecar.EnabledAgentSummary, providerID, currentModel string, defaultLabel sdui.LocalizedText) (ids []string, labels []any, selectedIdx int) {
	prov := strings.TrimSpace(providerID)
	curMod := strings.TrimSpace(currentModel)

	var matched *sidecar.EnabledAgentSummary
	for i := range agents {
		if strings.EqualFold(strings.TrimSpace(agents[i].ID), prov) {
			matched = &agents[i]
			break
		}
	}

	defLbl := defaultLabel
	if matched != nil && strings.TrimSpace(matched.DefaultModel) != "" {
		defLbl = sdui.Bi(
			fmt.Sprintf("%s (%s)", defaultLabel["zh-Hans"], matched.DefaultModel),
			fmt.Sprintf("%s (%s)", defaultLabel["en"], matched.DefaultModel),
		)
	}
	ids = append(ids, "")
	labels = append(labels, defLbl)
	selectedIdx = 0

	if matched != nil {
		for _, m := range matched.Models {
			mid := strings.TrimSpace(m.ID)
			if mid == "" {
				continue
			}
			lbl := strings.TrimSpace(m.Label)
			if lbl == "" {
				lbl = mid
			}
			if strings.EqualFold(mid, curMod) {
				selectedIdx = len(ids)
			}
			ids = append(ids, mid)
			labels = append(labels, lbl)
		}
	}
	if curMod != "" && selectedIdx == 0 {
		selectedIdx = len(ids)
		ids = append(ids, curMod)
		labels = append(labels, curMod)
	}
	return ids, labels, selectedIdx
}

func lastN(items []string, n int) []string {
	if len(items) <= n {
		return items
	}
	return items[len(items)-n:]
}
