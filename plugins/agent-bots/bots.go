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
)

const (
	DefaultMaxBotHops = 4
	MinRoomMembers    = 2
	MaxRoomMembers    = 6
	MaxTopicTurns     = 30
	MaxTopicTokens    = 120_000
	TopicIdleRotation = 24 * time.Hour
)

// TopicArchive stores a searchable condensed summary of a rotated 1-on-1 bot topic.
type TopicArchive struct {
	TopicSeq  int       `json:"topic_seq"`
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
	SystemPrompt   string         `json:"system_prompt"`
	Provider       string         `json:"provider"`
	Model          string         `json:"model,omitempty"`
	WorkDir        string         `json:"work_dir,omitempty"`
	TopicSeq       int            `json:"topic_seq"`
	TurnCount      int            `json:"turn_count"`
	EstTokens      int            `json:"est_tokens"`
	ActiveSnippets []string       `json:"active_snippets,omitempty"`
	ArchivedTopics []TopicArchive `json:"archived_topics,omitempty"`
	LastActiveAt   time.Time      `json:"last_active_at"`
}

// RoomMessage records one human or bot utterance inside a multi-bot group room.
type RoomMessage struct {
	ID        string    `json:"id"`
	Sender    string    `json:"sender"` // "user" or bot handle
	Text      string    `json:"text"`
	Hop       int       `json:"hop"`
	Timestamp time.Time `json:"timestamp"`
}

// GroupRoom orchestrates 2 to 6 persona bots collaborating via @mention routing.
type GroupRoom struct {
	ID        string        `json:"id"`
	Name      string        `json:"name"`
	MemberIDs []string      `json:"member_ids"`
	Messages  []RoomMessage `json:"messages"`
	PassCount int           `json:"pass_count"`
	CreatedAt time.Time     `json:"created_at"`
}

// BotResponder executes one prompt turn for a bot persona and returns its reply text.
type BotResponder func(ctx context.Context, bot BotPersona, prompt string) (string, error)

type botManager struct {
	mu          sync.RWMutex
	bots        map[string]*BotPersona
	rooms       map[string]*GroupRoom
	serverURL   string
	token       string
	maxBotHops  int
	client      *http.Client
	nowFn       func() time.Time
	responderFn BotResponder
	seq         int
}

func newBotManager() *botManager {
	m := &botManager{
		bots:       make(map[string]*BotPersona),
		rooms:      make(map[string]*GroupRoom),
		serverURL:  "http://127.0.0.1:9420",
		maxBotHops: DefaultMaxBotHops,
		client:     &http.Client{Timeout: 30 * time.Second},
		nowFn:      time.Now,
	}
	m.seedDefaults()
	return m
}

func (m *botManager) seedDefaults() {
	now := m.now().UTC()
	defaults := []BotPersona{
		{
			ID:           "bot-architect",
			Handle:       "architect",
			Name:         "System Architect",
			Avatar:       "ARC",
			Provider:     "claude",
			Model:        "claude-opus-4",
			SystemPrompt: "Focus on modular architecture, clean package boundaries, invariants, failure modes, and zero unnecessary dependencies.",
			TopicSeq:     1,
			LastActiveAt: now,
		},
		{
			ID:           "bot-security",
			Handle:       "security",
			Name:         "Security Auditor",
			Avatar:       "SEC",
			Provider:     "codex",
			Model:        "gpt-5-codex",
			SystemPrompt: "Audit input validation, injection vectors, secret handling, authentication boundaries, and least-privilege policies.",
			TopicSeq:     1,
			LastActiveAt: now,
		},
		{
			ID:           "bot-frontend",
			Handle:       "frontend",
			Name:         "UI/UX Specialist",
			Avatar:       "UI",
			Provider:     "antigravity",
			Model:        "gemini-4-neon",
			SystemPrompt: "Design crisp native layouts, clear visual hierarchy, responsive interaction states, and accessible typography.",
			TopicSeq:     1,
			LastActiveAt: now,
		},
		{
			ID:           "bot-reviewer",
			Handle:       "reviewer",
			Name:         "PR Reviewer",
			Avatar:       "PR",
			Provider:     "claude",
			Model:        "claude-sonnet-4",
			SystemPrompt: "Review diffs for correctness bugs, race conditions, missing edge-case tests, and backwards compatibility.",
			TopicSeq:     1,
			LastActiveAt: now,
		},
	}
	for _, b := range defaults {
		cp := b
		m.bots[cp.ID] = &cp
	}
}

func (m *botManager) applyConfig(raw map[string]any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if raw == nil {
		return
	}
	if v, ok := raw["mycode_server_url"].(string); ok && strings.TrimSpace(v) != "" {
		m.serverURL = strings.TrimRight(strings.TrimSpace(v), "/")
	}
	if v, ok := raw["mycode_token"].(string); ok {
		m.token = strings.TrimSpace(v)
	}
	if n, ok := raw["max_bot_hops"].(float64); ok && int(n) >= 1 && int(n) <= 12 {
		m.maxBotHops = int(n)
	}
}

func (m *botManager) now() time.Time {
	if m.nowFn != nil {
		return m.nowFn()
	}
	return time.Now()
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
		return BotPersona{}, errors.New("valid handle is required")
	}
	in.Handle = handle
	if strings.TrimSpace(in.Provider) == "" {
		in.Provider = "claude"
	}
	if strings.TrimSpace(in.Avatar) == "" {
		in.Avatar = strings.ToUpper(handle[:min(3, len(handle))])
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	for _, existing := range m.bots {
		if existing.Handle == in.Handle {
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
	return cp, nil
}

func (m *botManager) DeleteBot(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.bots[id]; !ok {
		return false
	}
	delete(m.bots, id)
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

// RecordBotTurn updates a bot's 1-on-1 session metrics and rotates to a fresh Topic
// when context becomes cold (>24h idle) or bloated (>=30 turns or >=120k est tokens).
func (m *botManager) RecordBotTurn(botID, userPrompt, assistantReply string) (rotated bool, topicSeq int, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	bot, ok := m.bots[botID]
	if !ok {
		return false, 0, errors.New("bot not found")
	}
	now := m.now().UTC()

	// Check cold/bloat rotation before recording the next turn.
	reason := ""
	switch {
	case !bot.LastActiveAt.IsZero() && now.Sub(bot.LastActiveAt) >= TopicIdleRotation && bot.TurnCount > 0:
		reason = "idle_timeout_24h"
	case bot.TurnCount >= MaxTopicTurns:
		reason = "max_turns_reached"
	case bot.EstTokens >= MaxTopicTokens:
		reason = "token_budget_reached"
	}
	if reason != "" {
		summary := fmt.Sprintf("Topic #%d (%d turns, ~%d tokens): %s", bot.TopicSeq, bot.TurnCount, bot.EstTokens, strings.Join(lastN(bot.ActiveSnippets, 3), " | "))
		bot.ArchivedTopics = append(bot.ArchivedTopics, TopicArchive{
			TopicSeq:  bot.TopicSeq,
			Turns:     bot.TurnCount,
			EstTokens: bot.EstTokens,
			Reason:    reason,
			Summary:   summary,
			Snippets:  append([]string(nil), bot.ActiveSnippets...),
			ClosedAt:  now,
		})
		bot.TopicSeq++
		bot.TurnCount = 0
		bot.EstTokens = 0
		bot.ActiveSnippets = nil
		rotated = true
	}

	est := max(1, (len(userPrompt)+len(assistantReply))/4)
	bot.TurnCount++
	bot.EstTokens += est
	bot.LastActiveAt = now
	snippet := strings.TrimSpace(userPrompt)
	if len(snippet) > 120 {
		snippet = snippet[:120] + "…"
	}
	if snippet != "" {
		bot.ActiveSnippets = append(bot.ActiveSnippets, snippet)
		if len(bot.ActiveSnippets) > 20 {
			bot.ActiveSnippets = bot.ActiveSnippets[len(bot.ActiveSnippets)-20:]
		}
	}
	return rotated, bot.TopicSeq, nil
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
			if q == "" || strings.Contains(strings.ToLower(arc.Summary), q) {
				matches = append(matches, arc)
				continue
			}
			for _, sn := range arc.Snippets {
				if strings.Contains(strings.ToLower(sn), q) {
					matches = append(matches, arc)
					break
				}
			}
		}
	}
	return matches
}

// CreateRoom creates a multi-bot group collaboration room enforcing 2..6 members.
func (m *botManager) CreateRoom(name string, memberIDs []string) (GroupRoom, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return GroupRoom{}, errors.New("room name is required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()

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
			return GroupRoom{}, fmt.Errorf("unknown bot member %q", raw)
		}
		if !seen[foundID] {
			seen[foundID] = true
			resolved = append(resolved, foundID)
		}
	}
	if len(resolved) < MinRoomMembers || len(resolved) > MaxRoomMembers {
		return GroupRoom{}, fmt.Errorf("group room requires %d..%d distinct bots, got %d", MinRoomMembers, MaxRoomMembers, len(resolved))
	}

	m.seq++
	room := &GroupRoom{
		ID:        fmt.Sprintf("room-%d", m.seq),
		Name:      name,
		MemberIDs: resolved,
		CreatedAt: m.now().UTC(),
	}
	m.rooms[room.ID] = room
	return *room, nil
}

func (m *botManager) ListRooms() []GroupRoom {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]GroupRoom, 0, len(m.rooms))
	for _, r := range m.rooms {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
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

// PostRoomMessage appends a user message and orchestrates @mention-driven bot turns
// up to maxBotHops, suppressing silent PASS replies without cascading further hops.
func (m *botManager) PostRoomMessage(ctx context.Context, roomID, text string) ([]RoomMessage, error) {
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
		ID:        fmt.Sprintf("rm-%d", len(room.Messages)+1),
		Sender:    "user",
		Text:      text,
		Hop:       0,
		Timestamp: now,
	}
	room.Messages = append(room.Messages, userMsg)
	m.mu.Unlock()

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
		// Broadcast to all room members at hop 1; non-relevant bots may reply PASS.
		for _, bot := range members {
			queue = append(queue, hopTask{bot: bot, hop: 1})
		}
	}

	var delivered []RoomMessage
	totalBotTurns := 0

	for len(queue) > 0 {
		task := queue[0]
		queue = queue[1:]
		if task.hop > maxHops || totalBotTurns >= maxHops*len(members) {
			continue
		}
		totalBotTurns++

		prompt := m.buildRoomPrompt(roomID, task.bot)
		reply, err := m.invokeBot(ctx, task.bot, prompt)
		if err != nil {
			return delivered, err
		}
		if isPassReply(reply) {
			m.mu.Lock()
			if r := m.rooms[roomID]; r != nil {
				r.PassCount++
			}
			m.mu.Unlock()
			continue
		}

		msg := RoomMessage{
			ID:        fmt.Sprintf("rm-%d", time.Now().UnixNano()),
			Sender:    task.bot.Handle,
			Text:      strings.TrimSpace(reply),
			Hop:       task.hop,
			Timestamp: m.now().UTC(),
		}
		m.mu.Lock()
		if r := m.rooms[roomID]; r != nil {
			r.Messages = append(r.Messages, msg)
		}
		m.mu.Unlock()
		delivered = append(delivered, msg)

		// Route any @mentions emitted by this bot to sibling room members (strictly <= maxHops).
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

func (m *botManager) buildRoomPrompt(roomID string, bot BotPersona) string {
	m.mu.RLock()
	room := m.rooms[roomID]
	var lines []string
	if room != nil {
		start := max(0, len(room.Messages)-12)
		for _, msg := range room.Messages[start:] {
			lines = append(lines, fmt.Sprintf("[%s]: %s", msg.Sender, msg.Text))
		}
	}
	m.mu.RUnlock()
	return fmt.Sprintf("Persona: %s (@%s)\nInstructions: %s\n\nIf you have nothing essential to add, reply with exactly PASS.\n\nRoom Transcript:\n%s",
		bot.Name, bot.Handle, bot.SystemPrompt, strings.Join(lines, "\n"))
}

func (m *botManager) invokeBot(ctx context.Context, bot BotPersona, prompt string) (string, error) {
	m.mu.RLock()
	fn := m.responderFn
	baseURL := m.serverURL
	token := m.token
	hc := m.client
	m.mu.RUnlock()

	if fn != nil {
		return fn(ctx, bot, prompt)
	}

	// Default: dispatch via MyCode server /api/v1/desktop/rpc thread.create.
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
	resp, err := hc.Do(req)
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

func lastN(items []string, n int) []string {
	if len(items) <= n {
		return items
	}
	return items[len(items)-n:]
}
