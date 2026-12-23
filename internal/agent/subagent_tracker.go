package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

var (
	reSubagentConvID      = regexp.MustCompile(`"conversation(?:Id|_id)"\s*:\s*"([^"]+)"`)
	reSystemMessageSender = regexp.MustCompile(`sender=([A-Za-z0-9][A-Za-z0-9._-]*)`)
)

type bgSubagent struct {
	toolID    string
	childID   string
	target    string
	summary   string
	label     string
	detail    string
	startedAt time.Time
}

// bgSubagentTracker keeps background subagent launches (e.g. Antigravity's
// invoke_subagent) marked Running=true until the spawned child actually reports
// back, is killed/idle in manage_subagents, or the parent turn finishes.
type bgSubagentTracker struct {
	mu               sync.Mutex
	sessionID        string
	transcriptPath   string
	transcriptOffset int64
	claimedChildren  map[string]bool
	active           map[string]*bgSubagent // keyed by childID (or toolID fallback)
	history          map[string]*bgSubagent // keyed by childID for send_message re-activation
	watcherRunning   bool
	stopCh           chan struct{}
	closed           bool
	pollInterval     time.Duration
}

func (t *bgSubagentTracker) bindSession(sid string) {
	sid = strings.TrimSpace(sid)
	if sid == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.sessionID == sid && t.transcriptPath != "" {
		return
	}
	t.sessionID = sid
	if logDir := findAgyTranscriptDir(sid); logDir != "" {
		p := filepath.Join(logDir, "transcript.jsonl")
		t.transcriptPath = p
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			t.transcriptOffset = st.Size()
		}
	}
}

func (t *bgSubagentTracker) setTranscriptPathForTest(path string, startOffset int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.transcriptPath = path
	t.transcriptOffset = startOffset
}

func isBackgroundSubagentSpawner(toolName string) bool {
	switch strings.ToLower(strings.TrimSpace(toolName)) {
	case "invoke_subagent":
		return true
	default:
		return false
	}
}

func extractSubagentConvID(rawOut json.RawMessage, detail string) string {
	for _, text := range []string{string(rawOut), detail} {
		if m := reSubagentConvID.FindStringSubmatch(text); len(m) == 2 && strings.TrimSpace(m[1]) != "" {
			return strings.TrimSpace(m[1])
		}
	}
	return ""
}

func isManageSubagentStateRunning(state string) bool {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "running", "active", "working", "starting", "pending", "in_progress":
		return true
	default:
		return false
	}
}

// onToolComplete intercepts background subagent lifecycle tools and returns
// keptRunning=true when the caller should suppress EventToolEnd because the
// spawned subagent is still running asynchronously.
func (t *bgSubagentTracker) onToolComplete(
	ctx context.Context,
	toolName string,
	rawIn, rawOut json.RawMessage,
	toolID, target, summary, label, detail string,
	failed bool,
	emit func(Event),
) bool {
	lower := strings.ToLower(strings.TrimSpace(toolName))

	if isBackgroundSubagentSpawner(lower) {
		if failed {
			return false
		}
		childID := extractSubagentConvID(rawOut, detail)
		t.mu.Lock()
		if t.closed {
			t.mu.Unlock()
			return false
		}
		if t.active == nil {
			t.active = map[string]*bgSubagent{}
		}
		if t.history == nil {
			t.history = map[string]*bgSubagent{}
		}
		if t.claimedChildren == nil {
			t.claimedChildren = map[string]bool{}
		}
		// Resolve transcript path lazily if the session folder appeared after init.
		t.ensureTranscriptLocked()
		if childID == "" && t.transcriptPath != "" {
			childID = t.discoverCreatedChildLocked()
		}
		key := firstNonEmpty(childID, toolID)
		sub := &bgSubagent{
			toolID:    toolID,
			childID:   childID,
			target:    target,
			summary:   summary,
			label:     label,
			detail:    detail,
			startedAt: time.Now(),
		}
		t.active[key] = sub
		if childID != "" {
			t.history[childID] = sub
			t.claimedChildren[childID] = true
		}
		startWatcher := ctx != nil && childID != "" && !t.watcherRunning
		if startWatcher {
			t.watcherRunning = true
			if t.stopCh == nil {
				t.stopCh = make(chan struct{})
			}
		}
		stopCh := t.stopCh
		interval := t.pollInterval
		if interval <= 0 {
			interval = 1200 * time.Millisecond
		}
		t.mu.Unlock()

		emit(Event{
			Kind:        EventToolUpdate,
			ToolID:      toolID,
			ToolKind:    "subagent",
			ToolAction:  ToolActionSubagent,
			ToolTarget:  target,
			ToolSummary: summary,
			ToolLabel:   label,
			ToolDetail:  detail,
		})
		if startWatcher {
			go t.watchLoop(ctx, stopCh, interval, emit)
		}
		return true
	}

	switch lower {
	case "manage_subagents":
		t.handleManageSubagents(rawIn, rawOut, detail, emit)
	case "send_message":
		if !failed {
			t.handleSendMessage(ctx, rawIn, emit)
		}
	default:
		t.pollTranscript(emit)
	}
	return false
}

func (t *bgSubagentTracker) handleManageSubagents(rawIn, rawOut json.RawMessage, detail string, emit func(Event)) {
	var in struct {
		Action          string   `json:"Action"`
		ActionLower     string   `json:"action"`
		ConversationIDs []string `json:"ConversationIds"`
		ConversationIDsL []string `json:"conversation_ids"`
	}
	_ = json.Unmarshal(rawIn, &in)
	action := strings.ToLower(strings.TrimSpace(firstNonEmpty(in.Action, in.ActionLower)))
	if action == "kill_all" {
		t.closeAllActive(emit, true)
		return
	}
	if action == "kill" {
		ids := append([]string(nil), in.ConversationIDs...)
		ids = append(ids, in.ConversationIDsL...)
		for _, id := range ids {
			t.closeChild(strings.TrimSpace(id), false, "stopped", "", emit)
		}
		return
	}

	// Parse `manage_subagents(action="list")` JSON array output when present.
	for _, text := range []string{detail, string(rawOut)} {
		start := strings.IndexByte(text, '[')
		end := strings.LastIndexByte(text, ']')
		if start < 0 || end <= start {
			continue
		}
		var list []struct {
			ConversationID string `json:"conversationId"`
			State          string `json:"state"`
		}
		if json.Unmarshal([]byte(text[start:end+1]), &list) != nil || len(list) == 0 {
			continue
		}
		for _, entry := range list {
			id := strings.TrimSpace(entry.ConversationID)
			if id == "" || isManageSubagentStateRunning(entry.State) {
				continue
			}
			state := strings.ToLower(strings.TrimSpace(entry.State))
			meta := ""
			failed := state == "error" || state == "failed"
			if state == "killed" || state == "stopped" || state == "cancelled" {
				meta = "stopped"
			}
			t.closeChild(id, failed, meta, "", emit)
		}
		break
	}
}

func (t *bgSubagentTracker) handleSendMessage(ctx context.Context, rawIn json.RawMessage, emit func(Event)) {
	var in struct {
		Recipient      string `json:"Recipient"`
		RecipientLower string `json:"recipient"`
	}
	if json.Unmarshal(rawIn, &in) != nil {
		return
	}
	recipient := strings.TrimSpace(firstNonEmpty(in.Recipient, in.RecipientLower))
	if recipient == "" {
		return
	}

	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	if _, already := t.active[recipient]; already {
		t.mu.Unlock()
		return
	}
	prev := t.history[recipient]
	if prev == nil {
		t.mu.Unlock()
		return
	}
	restarted := *prev
	restarted.startedAt = time.Now()
	if t.active == nil {
		t.active = map[string]*bgSubagent{}
	}
	t.active[recipient] = &restarted
	startWatcher := ctx != nil && !t.watcherRunning
	if startWatcher {
		t.watcherRunning = true
		if t.stopCh == nil {
			t.stopCh = make(chan struct{})
		}
	}
	stopCh := t.stopCh
	interval := t.pollInterval
	if interval <= 0 {
		interval = 1200 * time.Millisecond
	}
	t.mu.Unlock()

	emit(Event{
		Kind:        EventToolStart,
		ToolID:      restarted.toolID,
		ToolKind:    "subagent",
		ToolAction:  ToolActionSubagent,
		ToolTarget:  restarted.target,
		ToolSummary: restarted.summary,
		ToolLabel:   restarted.label,
		ToolDetail:  restarted.detail,
	})
	if startWatcher {
		go t.watchLoop(ctx, stopCh, interval, emit)
	}
}

func (t *bgSubagentTracker) onSubagentStepDone(childID string, failed bool, detail string, emit func(Event)) bool {
	return t.closeChild(strings.TrimSpace(childID), failed, "", detail, emit)
}

func (t *bgSubagentTracker) closeChild(childID string, failed bool, meta, detail string, emit func(Event)) bool {
	if childID == "" {
		return false
	}
	t.mu.Lock()
	sub := t.active[childID]
	if sub == nil {
		t.mu.Unlock()
		return false
	}
	delete(t.active, childID)
	t.mu.Unlock()

	t.emitEnd(sub, failed, meta, detail, emit)
	return true
}

func (t *bgSubagentTracker) closeAllActive(emit func(Event), stopped bool) {
	t.mu.Lock()
	if len(t.active) == 0 {
		t.mu.Unlock()
		return
	}
	subs := make([]*bgSubagent, 0, len(t.active))
	for k, sub := range t.active {
		subs = append(subs, sub)
		delete(t.active, k)
	}
	t.mu.Unlock()

	meta := ""
	if stopped {
		meta = "stopped"
	}
	for _, sub := range subs {
		t.emitEnd(sub, false, meta, "", emit)
	}
}

func (t *bgSubagentTracker) finishAll(emit func(Event), stopped bool) {
	t.mu.Lock()
	t.closed = true
	if t.stopCh != nil {
		close(t.stopCh)
		t.stopCh = nil
	}
	subs := make([]*bgSubagent, 0, len(t.active))
	for k, sub := range t.active {
		subs = append(subs, sub)
		delete(t.active, k)
	}
	t.mu.Unlock()

	meta := ""
	if stopped {
		meta = "stopped"
	}
	for _, sub := range subs {
		t.emitEnd(sub, false, meta, "", emit)
	}
}

func (t *bgSubagentTracker) emitEnd(sub *bgSubagent, failed bool, meta, detail string, emit func(Event)) {
	if sub == nil || emit == nil {
		return
	}
	if meta == "" && !sub.startedAt.IsZero() {
		if ms := time.Since(sub.startedAt).Milliseconds(); ms > 0 {
			meta = formatToolDurationMs(ms)
		}
	}
	emit(Event{
		Kind:        EventToolEnd,
		ToolID:      sub.toolID,
		ToolKind:    "subagent",
		ToolAction:  ToolActionSubagent,
		ToolTarget:  sub.target,
		ToolSummary: sub.summary,
		ToolLabel:   sub.label,
		ToolMeta:    meta,
		ToolDetail:  firstNonEmpty(detail, sub.detail),
		ToolError:   failed,
	})
}

func (t *bgSubagentTracker) watchLoop(ctx context.Context, stopCh <-chan struct{}, interval time.Duration, emit func(Event)) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	defer func() {
		t.mu.Lock()
		t.watcherRunning = false
		t.mu.Unlock()
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case <-stopCh:
			return
		case <-ticker.C:
			t.pollTranscript(emit)
			t.mu.Lock()
			empty := len(t.active) == 0 || t.closed
			t.mu.Unlock()
			if empty {
				return
			}
		}
	}
}

func (t *bgSubagentTracker) ensureTranscriptLocked() {
	if t.transcriptPath != "" || t.sessionID == "" {
		return
	}
	if logDir := findAgyTranscriptDir(t.sessionID); logDir != "" {
		p := filepath.Join(logDir, "transcript.jsonl")
		t.transcriptPath = p
	}
}

func (t *bgSubagentTracker) discoverCreatedChildLocked() string {
	f, err := os.Open(t.transcriptPath)
	if err != nil {
		return ""
	}
	defer f.Close()
	if t.transcriptOffset > 0 {
		if _, err := f.Seek(t.transcriptOffset, io.SeekStart); err != nil {
			return ""
		}
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 32*1024), 4*1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if !strings.Contains(line, "Created the following subagent") {
			continue
		}
		var entry struct {
			Content string `json:"content"`
		}
		if json.Unmarshal([]byte(line), &entry) != nil {
			continue
		}
		if id := extractSubagentConvID(nil, entry.Content); id != "" && !t.claimedChildren[id] {
			return id
		}
	}
	return ""
}

func (t *bgSubagentTracker) pollTranscript(emit func(Event)) {
	t.mu.Lock()
	if len(t.active) == 0 || t.closed {
		t.mu.Unlock()
		return
	}
	t.ensureTranscriptLocked()
	path := t.transcriptPath
	offset := t.transcriptOffset
	t.mu.Unlock()
	if path == "" {
		return
	}

	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() <= offset {
		return
	}
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return
		}
	}
	var finished []string
	var consumed int64
	reader := bufio.NewReaderSize(f, 64*1024)
	for {
		line, err := reader.ReadString('\n')
		if len(line) > 0 && (err == nil || strings.HasSuffix(line, "\n")) {
			consumed += int64(len(line))
			if strings.Contains(line, "sender=") && (strings.Contains(line, "SYSTEM_MESSAGE") || strings.Contains(line, "<SYSTEM_MESSAGE>")) {
				var entry struct {
					Content string `json:"content"`
				}
				src := line
				if json.Unmarshal([]byte(line), &entry) == nil && entry.Content != "" {
					src = entry.Content
				}
				for _, m := range reSystemMessageSender.FindAllStringSubmatch(src, -1) {
					if len(m) == 2 && m[1] != "" {
						finished = append(finished, m[1])
					}
				}
			}
		}
		if err != nil {
			break
		}
	}
	if consumed > 0 {
		t.mu.Lock()
		if offset+consumed > t.transcriptOffset {
			t.transcriptOffset = offset + consumed
		}
		t.mu.Unlock()
	}
	for _, senderID := range finished {
		t.closeChild(senderID, false, "", "", emit)
	}
}

type codexTrackedCollab struct {
	toolID    string
	target    string
	label     string
	startedAt time.Time
}

// codexCollabTracker keeps Codex background collabAgentToolCall / spawn_agent
// subagents Running=true while agentsStates reports active statuses, closing
// them when wait_agent/close_agent reports terminal states or the turn ends.
type codexCollabTracker struct {
	mu     sync.Mutex
	active map[string]*codexTrackedCollab // agentID -> spawn tool metadata
}

func isCodexSpawnTool(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "spawn_agent", "spawn":
		return true
	default:
		return false
	}
}

func isCodexAgentActiveStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "", "running", "pending_init", "pending", "in_progress", "queued", "starting":
		return true
	default:
		return false
	}
}

func isCodexAgentTerminalStatus(status string) (terminal, failed, stopped bool) {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "completed", "done", "succeeded":
		return true, false, false
	case "errored", "failed", "error":
		return true, true, false
	case "shutdown", "closed", "cancelled", "canceled", "interrupted", "not_found":
		return true, false, true
	default:
		return false, false, false
	}
}

func (c *codexCollabTracker) process(item *codexItem, kind EventKind, ev Event, emit func(Event)) {
	if item == nil || item.Type != "collab_tool_call" {
		emit(ev)
		return
	}
	var states map[string]struct {
		Status  string `json:"status"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(item.AgentsStates, &states)

	if kind == EventToolEnd {
		var toClose []struct {
			sub     *codexTrackedCollab
			failed  bool
			stopped bool
			msg     string
		}
		var keptRunning bool

		c.mu.Lock()
		for agentID, st := range states {
			if term, failed, stopped := isCodexAgentTerminalStatus(st.Status); term {
				if tracked := c.active[agentID]; tracked != nil && tracked.toolID != item.ID {
					delete(c.active, agentID)
					toClose = append(toClose, struct {
						sub     *codexTrackedCollab
						failed  bool
						stopped bool
						msg     string
					}{sub: tracked, failed: failed, stopped: stopped, msg: strings.TrimSpace(st.Message)})
				}
			}
		}
		if !ev.ToolError && isCodexSpawnTool(item.Tool) {
			for agentID, st := range states {
				if isCodexAgentActiveStatus(st.Status) {
					if c.active == nil {
						c.active = map[string]*codexTrackedCollab{}
					}
					c.active[agentID] = &codexTrackedCollab{
						toolID:    item.ID,
						target:    ev.ToolTarget,
						label:     ev.ToolLabel,
						startedAt: time.Now(),
					}
					keptRunning = true
				}
			}
		}
		c.mu.Unlock()

		for _, cl := range toClose {
			meta := ""
			if cl.stopped {
				meta = "stopped"
			} else if !cl.sub.startedAt.IsZero() {
				if ms := time.Since(cl.sub.startedAt).Milliseconds(); ms > 0 {
					meta = formatToolDurationMs(ms)
				}
			}
			emit(Event{
				Kind:       EventToolEnd,
				ToolID:     cl.sub.toolID,
				ToolKind:   "subagent",
				ToolAction: ToolActionSubagent,
				ToolTarget: cl.sub.target,
				ToolLabel:  cl.sub.label,
				ToolMeta:   meta,
				ToolDetail: cl.msg,
				ToolError:  cl.failed,
			})
		}

		if keptRunning {
			ev.Kind = EventToolUpdate
			emit(ev)
			return
		}
	}

	emit(ev)
}

func (c *codexCollabTracker) finishAll(emit func(Event), stopped bool) {
	c.mu.Lock()
	if len(c.active) == 0 {
		c.mu.Unlock()
		return
	}
	seen := map[string]bool{}
	subs := make([]*codexTrackedCollab, 0, len(c.active))
	for k, sub := range c.active {
		delete(c.active, k)
		if !seen[sub.toolID] {
			seen[sub.toolID] = true
			subs = append(subs, sub)
		}
	}
	c.mu.Unlock()

	for _, sub := range subs {
		meta := ""
		if stopped {
			meta = "stopped"
		} else if !sub.startedAt.IsZero() {
			if ms := time.Since(sub.startedAt).Milliseconds(); ms > 0 {
				meta = formatToolDurationMs(ms)
			}
		}
		emit(Event{
			Kind:       EventToolEnd,
			ToolID:     sub.toolID,
			ToolKind:   "subagent",
			ToolAction: ToolActionSubagent,
			ToolTarget: sub.target,
			ToolLabel:  sub.label,
			ToolMeta:   meta,
		})
	}
}
