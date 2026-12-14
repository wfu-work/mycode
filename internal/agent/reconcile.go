package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	maxReconcileFileBytes = 64 << 20 // 64 MiB safety cap
	maxReconcileLineBytes = 8 << 20  // 8 MiB per JSONL line
	maxReconcileScanFiles = 4000
)

// ReconcileRequest identifies an interrupted turn to check against an upstream
// provider's local session transcript on disk.
type ReconcileRequest struct {
	Provider     Provider
	SessionID    string
	WorktreePath string
	Prompt       string
	StartedAt    time.Time
	// HomeDir overrides os.UserHomeDir() for deterministic unit tests.
	HomeDir string
}

// ReconcileResult describes a completed turn recovered from an upstream
// provider's local transcript log.
type ReconcileResult struct {
	Completed    bool
	ReplyText    string
	WorkDuration string
	Usage        *UsageStats
	Source       string
}

// ReconcileSession inspects read-only local session transcripts for Claude,
// Codex, and Antigravity to verify whether an interrupted turn actually
// finished upstream. It is strictly conservative: partial, mid-tool, or
// truncated replies return Completed=false so callers fall back to resume UX.
func ReconcileSession(ctx context.Context, req ReconcileRequest) (ReconcileResult, bool) {
	sid := strings.TrimSpace(req.SessionID)
	if !isSafeSessionID(sid) {
		return ReconcileResult{}, false
	}
	home := strings.TrimSpace(req.HomeDir)
	if home == "" {
		var err error
		home, err = os.UserHomeDir()
		if err != nil || home == "" {
			return ReconcileResult{}, false
		}
	}
	req.SessionID = sid
	req.HomeDir = home

	switch req.Provider {
	case ProviderClaude:
		return reconcileClaudeSession(ctx, req)
	case ProviderCodex:
		return reconcileCodexSession(ctx, req)
	case ProviderAntigravity:
		return reconcileAntigravitySession(ctx, req)
	default:
		return ReconcileResult{}, false
	}
}

func isSafeSessionID(sid string) bool {
	if sid == "" || len(sid) > 256 {
		return false
	}
	if strings.ContainsAny(sid, "/\\\x00") || strings.Contains(sid, "..") {
		return false
	}
	return true
}

type parsedTurn struct {
	prompt    string
	startedAt time.Time
	lastTS    time.Time
	replyText string
	completed bool
	usage     *UsageStats
}

func selectMatchingTurn(turns []parsedTurn, req ReconcileRequest) (parsedTurn, bool) {
	if len(turns) == 0 {
		return parsedTurn{}, false
	}
	wantPrompt := normalizeReconcilePrompt(req.Prompt)
	if wantPrompt != "" {
		var minPromptTS time.Time
		if !req.StartedAt.IsZero() {
			minPromptTS = req.StartedAt.Add(-2 * time.Minute)
		}
		for i := len(turns) - 1; i >= 0; i-- {
			t := turns[i]
			if !promptsRoughlyMatch(wantPrompt, normalizeReconcilePrompt(t.prompt)) {
				continue
			}
			if !minPromptTS.IsZero() && !t.startedAt.IsZero() && t.startedAt.Before(minPromptTS) && (t.lastTS.IsZero() || t.lastTS.Before(minPromptTS)) {
				continue
			}
			return t, true
		}
	}
	if !req.StartedAt.IsZero() {
		minTS := req.StartedAt.Add(-15 * time.Second)
		for i := len(turns) - 1; i >= 0; i-- {
			t := turns[i]
			if (!t.startedAt.IsZero() && !t.startedAt.Before(minTS)) || (!t.lastTS.IsZero() && !t.lastTS.Before(minTS)) {
				return t, true
			}
		}
		return parsedTurn{}, false
	}
	if wantPrompt == "" {
		return turns[len(turns)-1], true
	}
	return parsedTurn{}, false
}

func normalizeReconcilePrompt(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	fields := strings.Fields(s)
	return strings.ToLower(strings.Join(fields, " "))
}

func promptsRoughlyMatch(want, got string) bool {
	if want == "" || got == "" {
		return false
	}
	if want == got {
		return true
	}
	if len(want) >= 12 && (strings.Contains(got, want) || strings.Contains(want, got)) {
		return true
	}
	return false
}

func formatReconcileDuration(start, end time.Time) string {
	if start.IsZero() || end.IsZero() || !end.After(start) {
		return ""
	}
	sec := max(1, int(end.Sub(start).Seconds()))
	if sec >= 60 {
		return fmt.Sprintf("%dm %ds", sec/60, sec%60)
	}
	return fmt.Sprintf("%ds", sec)
}

func parseFlexibleTimestamp(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	if ts, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return ts
	}
	if ts, err := time.Parse(time.RFC3339, raw); err == nil {
		return ts
	}
	return time.Time{}
}

func findSessionLogFile(ctx context.Context, root string, matchName func(name string) bool) string {
	var found string
	scanned := 0
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return filepath.SkipAll
		}
		if err != nil || d.IsDir() {
			return nil
		}
		scanned++
		if scanned > maxReconcileScanFiles {
			return filepath.SkipAll
		}
		if matchName(d.Name()) {
			found = p
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

func scanJSONLFile(ctx context.Context, path string, onLine func(line []byte)) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || info.IsDir() || info.Size() <= 0 || info.Size() > maxReconcileFileBytes {
		return false
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 32*1024), maxReconcileLineBytes)
	for sc.Scan() {
		if ctx.Err() != nil {
			return false
		}
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		onLine([]byte(line))
	}
	return ctx.Err() == nil
}

func finalizeReconciledTurn(turns []parsedTurn, req ReconcileRequest, source string) (ReconcileResult, bool) {
	turn, ok := selectMatchingTurn(turns, req)
	if !ok || !turn.completed || strings.TrimSpace(turn.replyText) == "" {
		return ReconcileResult{}, false
	}
	start := turn.startedAt
	if start.IsZero() {
		start = req.StartedAt
	}
	return ReconcileResult{
		Completed:    true,
		ReplyText:    strings.TrimSpace(turn.replyText),
		WorkDuration: formatReconcileDuration(start, turn.lastTS),
		Usage:        turn.usage,
		Source:       source,
	}, true
}

// ---------------------------------------------------------------------------
// Claude Code (~/.claude/projects/*/<sessionID>.jsonl)
// ---------------------------------------------------------------------------

func reconcileClaudeSession(ctx context.Context, req ReconcileRequest) (ReconcileResult, bool) {
	target := req.SessionID + ".jsonl"
	projectsRoot := filepath.Join(req.HomeDir, ".claude", "projects")
	path := ""
	// Fast O(1) lookup via Claude's canonical project-directory encoding before WalkDir.
	if wt := strings.TrimSpace(req.WorktreePath); wt != "" {
		encoded := strings.NewReplacer("/", "-", "\\", "-", "_", "-", ":", "-").Replace(filepath.Clean(wt))
		candidate := filepath.Join(projectsRoot, encoded, target)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			path = candidate
		}
	}
	if path == "" {
		path = findSessionLogFile(ctx, projectsRoot, func(name string) bool {
			return name == target
		})
	}
	if path == "" {
		return ReconcileResult{}, false
	}

	var turns []parsedTurn
	var cur *parsedTurn
	if !scanJSONLFile(ctx, path, func(line []byte) {
		var rec struct {
			Type      string  `json:"type"`
			Subtype   string  `json:"subtype"`
			Timestamp string  `json:"timestamp"`
			IsError   bool    `json:"is_error"`
			Result    string  `json:"result"`
			CostUSD   float64 `json:"costUSD"`
			Message   *struct {
				Role       string          `json:"role"`
				StopReason string          `json:"stop_reason"`
				Content    json.RawMessage `json:"content"`
				Usage      *struct {
					InputTokens              int `json:"input_tokens"`
					OutputTokens             int `json:"output_tokens"`
					CacheReadInputTokens     int `json:"cache_read_input_tokens"`
					CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
				} `json:"usage"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &rec) != nil {
			return
		}
		ts := parseFlexibleTimestamp(rec.Timestamp)

		if rec.Type == "result" {
			if cur != nil {
				if !ts.IsZero() {
					cur.lastTS = ts
				}
				if !rec.IsError && (rec.Subtype == "" || rec.Subtype == "success") {
					if txt := strings.TrimSpace(rec.Result); txt != "" {
						cur.replyText = txt
						cur.completed = true
					}
				}
			}
			return
		}

		if rec.Message == nil {
			return
		}
		switch rec.Message.Role {
		case "user":
			prompt, isToolResult := extractClaudeUserContent(rec.Message.Content)
			if isToolResult {
				if cur != nil && !ts.IsZero() {
					cur.lastTS = ts
				}
				return
			}
			turns = append(turns, parsedTurn{
				prompt:    prompt,
				startedAt: ts,
				lastTS:    ts,
			})
			cur = &turns[len(turns)-1]
		case "assistant":
			if cur == nil {
				turns = append(turns, parsedTurn{startedAt: ts, lastTS: ts})
				cur = &turns[len(turns)-1]
			}
			if !ts.IsZero() {
				cur.lastTS = ts
			}
			text, hasToolUse := extractClaudeAssistantContent(rec.Message.Content)
			if rec.Message.Usage != nil {
				u := rec.Message.Usage
				ctxUsed := u.InputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens
				cur.usage = &UsageStats{
					InputTokens:  u.InputTokens + u.CacheCreationInputTokens,
					OutputTokens: u.OutputTokens,
					CachedTokens: u.CacheReadInputTokens,
					TotalTokens:  ctxUsed + u.OutputTokens,
					ContextUsed:  ctxUsed,
					CostUSD:      rec.CostUSD,
				}
			}
			if hasToolUse {
				cur.replyText = ""
				cur.completed = false
				return
			}
			stopReason := strings.TrimSpace(rec.Message.StopReason)
			if strings.TrimSpace(text) != "" && (stopReason == "end_turn" || stopReason == "stop_sequence") {
				cur.replyText = strings.TrimSpace(text)
				cur.completed = true
			} else if strings.TrimSpace(text) != "" {
				cur.replyText = strings.TrimSpace(text)
				cur.completed = false
			}
		}
	}) {
		return ReconcileResult{}, false
	}
	return finalizeReconciledTurn(turns, req, "claude_jsonl")
}

func extractClaudeUserContent(raw json.RawMessage) (prompt string, isToolResult bool) {
	if len(raw) == 0 {
		return "", false
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s), false
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return "", false
	}
	var texts []string
	for _, b := range blocks {
		if b.Type == "tool_result" {
			return "", true
		}
		if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
			texts = append(texts, strings.TrimSpace(b.Text))
		}
	}
	return strings.Join(texts, "\n"), false
}

func extractClaudeAssistantContent(raw json.RawMessage) (text string, hasToolUse bool) {
	if len(raw) == 0 {
		return "", false
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s), false
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return "", false
	}
	var parts []string
	for _, b := range blocks {
		switch b.Type {
		case "tool_use", "server_tool_use":
			hasToolUse = true
		case "text":
			if strings.TrimSpace(b.Text) != "" {
				parts = append(parts, strings.TrimSpace(b.Text))
			}
		}
	}
	return strings.Join(parts, "\n\n"), hasToolUse
}

// ---------------------------------------------------------------------------
// Codex (~/.codex/sessions/**/*<sessionID>*.jsonl)
// ---------------------------------------------------------------------------

func reconcileCodexSession(ctx context.Context, req ReconcileRequest) (ReconcileResult, bool) {
	path := findSessionLogFile(ctx, filepath.Join(req.HomeDir, ".codex", "sessions"), func(name string) bool {
		return strings.HasSuffix(name, ".jsonl") && strings.Contains(name, req.SessionID)
	})
	if path == "" {
		return ReconcileResult{}, false
	}

	var turns []parsedTurn
	var cur *parsedTurn
	if !scanJSONLFile(ctx, path, func(line []byte) {
		var rec struct {
			Type      string          `json:"type"`
			Timestamp string          `json:"timestamp"`
			Payload   json.RawMessage `json:"payload"`
		}
		if json.Unmarshal(line, &rec) != nil || len(rec.Payload) == 0 {
			return
		}
		ts := parseFlexibleTimestamp(rec.Timestamp)

		switch rec.Type {
		case "event_msg":
			var p struct {
				Type             string `json:"type"`
				Message          string `json:"message"`
				LastAgentMessage string `json:"last_agent_message"`
				Phase            string `json:"phase"`
				Info             *struct {
					LastTokenUsage *struct {
						InputTokens           int `json:"input_tokens"`
						CachedInputTokens     int `json:"cached_input_tokens"`
						OutputTokens          int `json:"output_tokens"`
						ReasoningOutputTokens int `json:"reasoning_output_tokens"`
						TotalTokens           int `json:"total_tokens"`
					} `json:"last_token_usage"`
				} `json:"info"`
			}
			if json.Unmarshal(rec.Payload, &p) != nil {
				return
			}
			switch p.Type {
			case "user_message":
				turns = append(turns, parsedTurn{
					prompt:    strings.TrimSpace(p.Message),
					startedAt: ts,
					lastTS:    ts,
				})
				cur = &turns[len(turns)-1]
			case "agent_message":
				if cur == nil {
					turns = append(turns, parsedTurn{startedAt: ts, lastTS: ts})
					cur = &turns[len(turns)-1]
				}
				if !ts.IsZero() {
					cur.lastTS = ts
				}
				if txt := strings.TrimSpace(p.Message); txt != "" {
					cur.replyText = txt
					if p.Phase == "final_answer" {
						cur.completed = true
					}
				}
			case "task_complete":
				if cur == nil {
					turns = append(turns, parsedTurn{startedAt: ts, lastTS: ts})
					cur = &turns[len(turns)-1]
				}
				if !ts.IsZero() {
					cur.lastTS = ts
				}
				if txt := strings.TrimSpace(p.LastAgentMessage); txt != "" {
					cur.replyText = txt
				}
				if strings.TrimSpace(cur.replyText) != "" {
					cur.completed = true
				}
			case "token_count":
				if cur != nil && p.Info != nil && p.Info.LastTokenUsage != nil {
					u := p.Info.LastTokenUsage
					total := u.TotalTokens
					if total <= 0 {
						total = u.InputTokens + u.OutputTokens
					}
					cur.usage = &UsageStats{
						InputTokens:    max(0, u.InputTokens-u.CachedInputTokens),
						CachedTokens:   u.CachedInputTokens,
						OutputTokens:   u.OutputTokens,
						ThinkingTokens: u.ReasoningOutputTokens,
						TotalTokens:    total,
						ContextUsed:    u.InputTokens,
					}
				}
			}

		case "response_item":
			var p struct {
				Type    string `json:"type"`
				Role    string `json:"role"`
				Phase   string `json:"phase"`
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			}
			if json.Unmarshal(rec.Payload, &p) != nil {
				return
			}
			switch p.Type {
			case "function_call", "custom_tool_call", "local_shell_call":
				if cur != nil {
					if !ts.IsZero() {
						cur.lastTS = ts
					}
					cur.completed = false
				}
			case "message":
				var parts []string
				for _, c := range p.Content {
					if strings.TrimSpace(c.Text) != "" {
						parts = append(parts, strings.TrimSpace(c.Text))
					}
				}
				text := strings.Join(parts, "\n\n")
				if p.Role == "user" {
					// Avoid creating a duplicate turn when user_message already started it.
					if cur != nil && promptsRoughlyMatch(normalizeReconcilePrompt(cur.prompt), normalizeReconcilePrompt(text)) &&
						(cur.startedAt.IsZero() || ts.IsZero() || ts.Sub(cur.startedAt).Abs() <= 5*time.Second) {
						return
					}
					turns = append(turns, parsedTurn{
						prompt:    text,
						startedAt: ts,
						lastTS:    ts,
					})
					cur = &turns[len(turns)-1]
				} else if p.Role == "assistant" {
					if cur == nil {
						turns = append(turns, parsedTurn{startedAt: ts, lastTS: ts})
						cur = &turns[len(turns)-1]
					}
					if !ts.IsZero() {
						cur.lastTS = ts
					}
					if text != "" {
						cur.replyText = text
						if p.Phase == "final_answer" {
							cur.completed = true
						}
					}
				}
			}
		}
	}) {
		return ReconcileResult{}, false
	}
	return finalizeReconciledTurn(turns, req, "codex_jsonl")
}

// ---------------------------------------------------------------------------
// Antigravity (~/.gemini/antigravity{-cli,}/brain/<sessionID>/.system_generated/logs/transcript*.jsonl)
// ---------------------------------------------------------------------------

func reconcileAntigravitySession(ctx context.Context, req ReconcileRequest) (ReconcileResult, bool) {
	candidates := []string{
		filepath.Join(req.HomeDir, ".gemini", "antigravity-cli", "brain", req.SessionID, ".system_generated", "logs", "transcript_full.jsonl"),
		filepath.Join(req.HomeDir, ".gemini", "antigravity", "brain", req.SessionID, ".system_generated", "logs", "transcript_full.jsonl"),
		filepath.Join(req.HomeDir, ".gemini", "antigravity-cli", "brain", req.SessionID, ".system_generated", "logs", "transcript.jsonl"),
		filepath.Join(req.HomeDir, ".gemini", "antigravity", "brain", req.SessionID, ".system_generated", "logs", "transcript.jsonl"),
	}
	for _, p := range candidates {
		if ctx.Err() != nil {
			return ReconcileResult{}, false
		}
		info, err := os.Stat(p)
		if err != nil || info.IsDir() || info.Size() <= 0 || info.Size() > maxReconcileFileBytes {
			continue
		}
		if res, ok := parseAntigravityTranscriptForTurn(ctx, p, req); ok {
			return res, true
		}
	}
	return ReconcileResult{}, false
}

func parseAntigravityTranscriptForTurn(ctx context.Context, path string, req ReconcileRequest) (ReconcileResult, bool) {
	var turns []parsedTurn
	var cur *parsedTurn
	if !scanJSONLFile(ctx, path, func(line []byte) {
		var rec struct {
			Source          string            `json:"source"`
			Type            string            `json:"type"`
			Status          string            `json:"status"`
			CreatedAt       string            `json:"created_at"`
			Content         string            `json:"content"`
			InputTokens     int               `json:"input_tokens"`
			CacheReadTokens int               `json:"cache_read_tokens"`
			OutputTokens    int               `json:"output_tokens"`
			ToolCalls       []json.RawMessage `json:"tool_calls"`
			TruncatedFields []string          `json:"truncated_fields"`
		}
		if json.Unmarshal(line, &rec) != nil {
			return
		}
		ts := parseFlexibleTimestamp(rec.CreatedAt)

		switch rec.Type {
		case "USER_INPUT":
			prompt := extractAntigravityUserPrompt(rec.Content)
			turns = append(turns, parsedTurn{
				prompt:    prompt,
				startedAt: ts,
				lastTS:    ts,
			})
			cur = &turns[len(turns)-1]
		case "PLANNER_RESPONSE":
			if cur == nil {
				turns = append(turns, parsedTurn{startedAt: ts, lastTS: ts})
				cur = &turns[len(turns)-1]
			}
			if !ts.IsZero() {
				cur.lastTS = ts
			}
			if rec.InputTokens+rec.CacheReadTokens+rec.OutputTokens > 0 {
				ctxUsed := rec.InputTokens + rec.CacheReadTokens
				cur.usage = &UsageStats{
					InputTokens:  rec.InputTokens,
					CachedTokens: rec.CacheReadTokens,
					OutputTokens: rec.OutputTokens,
					TotalTokens:  ctxUsed + rec.OutputTokens,
					ContextUsed:  ctxUsed,
				}
			}
			if len(rec.ToolCalls) > 0 {
				// Model emitted tool calls; turn is still mid-flight.
				cur.replyText = ""
				cur.completed = false
				return
			}
			contentTruncated := slices.Contains(rec.TruncatedFields, "content")
			if strings.EqualFold(rec.Status, "DONE") && strings.TrimSpace(rec.Content) != "" && !contentTruncated {
				cur.replyText = strings.TrimSpace(rec.Content)
				cur.completed = true
			} else {
				cur.completed = false
			}
		default:
			if cur != nil && !ts.IsZero() {
				cur.lastTS = ts
			}
		}
	}) {
		return ReconcileResult{}, false
	}
	return finalizeReconciledTurn(turns, req, "antigravity_transcript")
}

func extractAntigravityUserPrompt(raw string) string {
	const openTag = "<USER_REQUEST>"
	const closeTag = "</USER_REQUEST>"
	if i := strings.Index(raw, openTag); i >= 0 {
		rest := raw[i+len(openTag):]
		if j := strings.Index(rest, closeTag); j >= 0 {
			return strings.TrimSpace(rest[:j])
		}
	}
	return strings.TrimSpace(raw)
}
