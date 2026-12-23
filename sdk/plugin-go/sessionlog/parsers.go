package sessionlog

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/pricing"
)

const (
	// DefaultMaxUsageScanFiles bounds local CLI usage log walks.
	DefaultMaxUsageScanFiles = 2000
	// DefaultMaxUsageFileBytes skips abnormally huge log files.
	DefaultMaxUsageFileBytes = 32 << 20
	// DefaultMaxJSONLLineBytes is the per-line bufio.Scanner cap for JSONL logs.
	DefaultMaxJSONLLineBytes = 4 << 20

	// MinStreamingTPSWindowMs is the minimum measured streaming window (ms)
	// required before reporting a step's streaming decode throughput (t/s).
	// Shorter windows are typically server-buffered bursts whose actual decode
	// time was absorbed into TTFT before flushing over the wire.
	MinStreamingTPSWindowMs int64 = 250
	// ShortStreamingTPSWindowMs is the upper bound (ms) of the short streaming
	// window band [MinStreamingTPSWindowMs, ShortStreamingTPSWindowMs) where a
	// stricter throughput cap applies so fast short tool calls (~150-260 t/s)
	// remain visible while thinking-buffered bursts (>400 t/s) stay suppressed.
	ShortStreamingTPSWindowMs int64 = 500
	// MinStreamingTPSOutputTokens is the minimum combined output+thinking tokens
	// required to avoid tiny-sample discretization noise in tokens/sec.
	MinStreamingTPSOutputTokens = 30
	// MaxShortWindowStreamingTPS caps plausible real-time streaming decode
	// throughput within [MinStreamingTPSWindowMs, ShortStreamingTPSWindowMs).
	MaxShortWindowStreamingTPS = 400.0
	// MaxPlausibleStreamingTPS caps physically plausible real-time streaming
	// decode throughput; higher readings indicate buffered multi-chunk bursts
	// flushed rapidly after server-side generation completed during TTFT.
	MaxPlausibleStreamingTPS = 600.0
)

// ComputeStreamingTPS derives a streaming decode speed (tokens/sec) from
// combined output+thinking tokens and the measured streaming window.
// It returns (0, true) when output was observed over a positive window that is
// too short, too small, or exceeds the plausible streaming cap (buffered burst),
// and (0, false) when output or timing data is absent.
func ComputeStreamingTPS(outTokens int, streamingMs int64) (tps float64, buffered bool) {
	if outTokens <= 0 || streamingMs <= 0 {
		return 0, false
	}
	if streamingMs < MinStreamingTPSWindowMs || outTokens < MinStreamingTPSOutputTokens {
		return 0, true
	}
	raw := float64(outTokens) / (float64(streamingMs) / 1000.0)
	maxTPS := MaxPlausibleStreamingTPS
	if streamingMs < ShortStreamingTPSWindowMs {
		maxTPS = MaxShortWindowStreamingTPS
	}
	if raw > maxTPS {
		return 0, true
	}
	return raw, false
}

// StepRecord is the canonical per-API-call telemetry record shared across
// step-usage, context-window, and future telemetry plugins.
type StepRecord struct {
	StepNumber     int     `json:"step_number"`
	StepID         string  `json:"step_id,omitempty"`
	AgentRole      string  `json:"agent_role,omitempty"` // "main" | "subagent"
	AgentLabel     string  `json:"agent_label,omitempty"`
	Model          string  `json:"model"`
	ShortModel     string  `json:"short_model"`
	DisplayModel   string  `json:"display_model,omitempty"`
	Effort         string  `json:"effort,omitempty"`
	TokensPerSec   float64 `json:"tokens_per_sec"`
	EstimatedTPS   bool    `json:"estimated_tps,omitempty"` // Whole-step rate, including waits.
	BufferedBurst  bool    `json:"buffered_burst,omitempty"`
	TTFTMs         int64   `json:"ttft_ms"`
	EstimatedTTFT  bool    `json:"estimated_ttft,omitempty"` // First observed item, not a text delta.
	StreamingMs    int64   `json:"streaming_ms,omitempty"`
	DurationMs     int64   `json:"duration_ms"`
	ContextUsed    int     `json:"context_used"`
	InputTokens    int     `json:"input_tokens"`
	CachedTokens   int     `json:"cached_tokens"`
	ThinkingTokens int     `json:"thinking_tokens"`
	OutputTokens   int     `json:"output_tokens"`
	CachePct       float64 `json:"cache_pct"`
	CostUSD        float64 `json:"cost_usd"`
	IsCompact      bool    `json:"is_compact,omitempty"`
	RetryCount     int     `json:"retry_count,omitempty"`
	SourceTag      string  `json:"source_tag,omitempty"`
}

// UsageEvent represents one normalized token/cost event scanned from local CLI logs.
type UsageEvent struct {
	Provider   string    `json:"provider"`
	Model      string    `json:"model"`
	SessionID  string    `json:"session_id,omitempty"`
	Timestamp  time.Time `json:"timestamp"`
	Input      int64     `json:"input_tokens"`
	Output     int64     `json:"output_tokens"`
	CacheRead  int64     `json:"cache_read_tokens"`
	CacheWrite int64     `json:"cache_write_tokens"`
	CostUSD    float64   `json:"cost_usd,omitempty"`
	DedupKey   string    `json:"dedup_key,omitempty"`
}

// CachedUsageFile stores cached parse output for one log file keyed by (ModTime, Size).
type CachedUsageFile struct {
	ModTime time.Time
	Size    int64
	Events  []UsageEvent
}

// ScanStats summarizes incremental cache efficiency for ScanLocalUsageLogs.
type ScanStats struct {
	FilesParsed int
	CacheHits   int
	TotalFiles  int
}

// ScanLocalUsageLogs incrementally scans local Claude, Codex, and Gemini CLI
// session logs under home using an (mtime, size) cache so unchanged historical
// logs are never re-parsed.
func ScanLocalUsageLogs(home string, prev map[string]CachedUsageFile, maxFiles int) ([]UsageEvent, map[string]CachedUsageFile, ScanStats) {
	if maxFiles <= 0 {
		maxFiles = DefaultMaxUsageScanFiles
	}
	next := make(map[string]CachedUsageFile, len(prev))
	var all []UsageEvent
	var stats ScanStats
	if strings.TrimSpace(home) == "" {
		return nil, next, stats
	}

	scanRoot := func(dir string, match func(string) bool, parse func(string) []UsageEvent) {
		if dir == "" {
			return
		}
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			return
		}
		_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if stats.TotalFiles >= maxFiles {
				return filepath.SkipAll
			}
			if !match(strings.ToLower(d.Name())) {
				return nil
			}
			info, statErr := d.Info()
			if statErr != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > DefaultMaxUsageFileBytes {
				return nil
			}
			stats.TotalFiles++
			if cached, ok := prev[path]; ok && cached.Size == info.Size() && cached.ModTime.Equal(info.ModTime()) {
				stats.CacheHits++
				next[path] = cached
				all = append(all, cached.Events...)
				return nil
			}
			events := parse(path)
			next[path] = CachedUsageFile{
				ModTime: info.ModTime(),
				Size:    info.Size(),
				Events:  events,
			}
			stats.FilesParsed++
			all = append(all, events...)
			return nil
		})
	}

	scanRoot(filepath.Join(home, ".claude", "projects"),
		func(n string) bool { return strings.HasSuffix(n, ".jsonl") }, ParseClaudeJSONLUsage)
	scanRoot(filepath.Join(home, ".codex", "sessions"),
		func(n string) bool { return strings.HasSuffix(n, ".jsonl") }, ParseCodexJSONLUsage)
	scanRoot(filepath.Join(home, ".gemini"),
		func(n string) bool { return strings.HasSuffix(n, ".json") || strings.HasSuffix(n, ".jsonl") }, ParseGeminiLogUsage)

	return all, next, stats
}

// ParseClaudeJSONLUsage extracts UsageEvents from one Claude Code session JSONL file.
func ParseClaudeJSONLUsage(path string) []UsageEvent {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	fallbackTS := fileModTimeOrNow(f)
	fileSession := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))

	var out []UsageEvent
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 32*1024), DefaultMaxJSONLLineBytes)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || !strings.Contains(line, `"usage"`) {
			continue
		}
		var rec struct {
			Timestamp string  `json:"timestamp"`
			SessionID string  `json:"sessionId"`
			RequestID string  `json:"requestId"`
			CostUSD   float64 `json:"costUSD"`
			Message   *struct {
				ID    string `json:"id"`
				Model string `json:"model"`
				Usage *struct {
					InputTokens              int64 `json:"input_tokens"`
					OutputTokens             int64 `json:"output_tokens"`
					CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
					CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
				} `json:"usage"`
			} `json:"message"`
		}
		if json.Unmarshal([]byte(line), &rec) != nil || rec.Message == nil || rec.Message.Usage == nil {
			continue
		}
		u := rec.Message.Usage
		if u.InputTokens+u.OutputTokens+u.CacheReadInputTokens+u.CacheCreationInputTokens <= 0 {
			continue
		}
		ts := parseTimestampOrFallback(rec.Timestamp, fallbackTS)
		sid := pricing.FirstNonEmpty(rec.SessionID, fileSession)
		dedup := ""
		if rec.Message.ID != "" {
			dedup = "claude:" + rec.Message.ID
		} else if rec.RequestID != "" {
			dedup = "claude:" + rec.RequestID
		}
		out = append(out, UsageEvent{
			Provider:   "claude",
			Model:      strings.TrimSpace(rec.Message.Model),
			SessionID:  sid,
			Timestamp:  ts,
			Input:      u.InputTokens,
			Output:     u.OutputTokens,
			CacheRead:  u.CacheReadInputTokens,
			CacheWrite: u.CacheCreationInputTokens,
			CostUSD:    rec.CostUSD,
			DedupKey:   dedup,
		})
	}
	return out
}

// ParseCodexJSONLUsage extracts UsageEvents from one OpenAI Codex session JSONL file.
func ParseCodexJSONLUsage(path string) []UsageEvent {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	fallbackTS := fileModTimeOrNow(f)
	sessKey := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))

	var out []UsageEvent
	currentModel := "gpt-5-codex"
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 32*1024), DefaultMaxJSONLLineBytes)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rec struct {
			Timestamp string `json:"timestamp"`
			Type      string `json:"type"`
			Payload   struct {
				Type  string `json:"type"`
				ID    string `json:"id"`
				Model string `json:"model"`
				Info  *struct {
					LastTokenUsage *struct {
						InputTokens           int64 `json:"input_tokens"`
						CachedInputTokens     int64 `json:"cached_input_tokens"`
						CacheWriteInputTokens int64 `json:"cache_write_input_tokens"`
						OutputTokens          int64 `json:"output_tokens"`
						ReasoningOutputTokens int64 `json:"reasoning_output_tokens"`
					} `json:"last_token_usage"`
				} `json:"info"`
			} `json:"payload"`
		}
		if json.Unmarshal([]byte(line), &rec) != nil {
			continue
		}
		if m := strings.TrimSpace(rec.Payload.Model); m != "" {
			currentModel = m
		}
		if id := strings.TrimSpace(rec.Payload.ID); id != "" && (rec.Type == "session_meta" || rec.Type == "turn_context") {
			sessKey = id
		}
		if rec.Payload.Info == nil || rec.Payload.Info.LastTokenUsage == nil {
			continue
		}
		u := rec.Payload.Info.LastTokenUsage
		inTok := max(int64(0), u.InputTokens-u.CachedInputTokens)
		outTok := u.OutputTokens + u.ReasoningOutputTokens
		if inTok+outTok+u.CachedInputTokens+u.CacheWriteInputTokens <= 0 {
			continue
		}
		ts := parseTimestampOrFallback(rec.Timestamp, fallbackTS)
		out = append(out, UsageEvent{
			Provider:   "codex",
			Model:      currentModel,
			SessionID:  sessKey,
			Timestamp:  ts,
			Input:      inTok,
			Output:     outTok,
			CacheRead:  u.CachedInputTokens,
			CacheWrite: u.CacheWriteInputTokens,
			DedupKey:   fmt.Sprintf("codex:%s:%d", filepath.Base(path), lineNo),
		})
	}
	return out
}

type geminiUsageMessage struct {
	ID        string `json:"id"`
	Model     string `json:"model"`
	Timestamp string `json:"timestamp"`
	Tokens    *struct {
		Input    int64 `json:"input"`
		Output   int64 `json:"output"`
		Cached   int64 `json:"cached"`
		Thoughts int64 `json:"thoughts"`
	} `json:"tokens"`
	UsageMetadata *struct {
		PromptTokenCount        int64 `json:"promptTokenCount"`
		CandidatesTokenCount    int64 `json:"candidatesTokenCount"`
		CachedContentTokenCount int64 `json:"cachedContentTokenCount"`
		ThoughtsTokenCount      int64 `json:"thoughtsTokenCount"`
	} `json:"usageMetadata"`
}

func (m geminiUsageMessage) toUsageEvent(path, sessionID string, idx int, fallbackTS time.Time) (UsageEvent, bool) {
	var inTok, outTok, cached int64
	if m.Tokens != nil {
		inTok = m.Tokens.Input
		outTok = m.Tokens.Output + m.Tokens.Thoughts
		cached = m.Tokens.Cached
	} else if m.UsageMetadata != nil {
		inTok = m.UsageMetadata.PromptTokenCount
		outTok = m.UsageMetadata.CandidatesTokenCount + m.UsageMetadata.ThoughtsTokenCount
		cached = m.UsageMetadata.CachedContentTokenCount
	}
	if inTok+outTok+cached <= 0 {
		return UsageEvent{}, false
	}
	model := pricing.FirstNonEmpty(m.Model, "gemini-2.5-pro")
	key := m.ID
	if key == "" {
		key = fmt.Sprintf("%s:%d", filepath.Base(path), idx)
	}
	return UsageEvent{
		Provider:  "gemini",
		Model:     model,
		SessionID: sessionID,
		Timestamp: parseTimestampOrFallback(m.Timestamp, fallbackTS),
		Input:     inTok,
		Output:    outTok,
		CacheRead: cached,
		DedupKey:  "gemini:" + key,
	}, true
}

// ParseGeminiLogUsage extracts UsageEvents from Gemini CLI chat JSON or JSONL logs.
func ParseGeminiLogUsage(path string) []UsageEvent {
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return nil
	}
	text := string(raw)
	if !strings.Contains(text, `"tokens"`) && !strings.Contains(text, `"usageMetadata"`) {
		return nil
	}
	fallbackTS := time.Now()
	if info, statErr := os.Stat(path); statErr == nil {
		fallbackTS = info.ModTime()
	}
	sessKey := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))

	var chatDoc struct {
		SessionID string               `json:"sessionId"`
		Messages  []geminiUsageMessage `json:"messages"`
	}
	if json.Unmarshal(raw, &chatDoc) == nil && len(chatDoc.Messages) > 0 {
		sid := pricing.FirstNonEmpty(chatDoc.SessionID, sessKey)
		var out []UsageEvent
		for idx, m := range chatDoc.Messages {
			if ev, ok := m.toUsageEvent(path, sid, idx, fallbackTS); ok {
				out = append(out, ev)
			}
		}
		return out
	}

	if strings.HasSuffix(strings.ToLower(path), ".jsonl") {
		var out []UsageEvent
		sid := sessKey
		for idx, line := range strings.Split(text, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			if strings.Contains(line, `"sessionId"`) {
				var hdr struct {
					SessionID string `json:"sessionId"`
				}
				if json.Unmarshal([]byte(line), &hdr) == nil && strings.TrimSpace(hdr.SessionID) != "" {
					sid = strings.TrimSpace(hdr.SessionID)
				}
			}
			if !strings.Contains(line, `"tokens"`) && !strings.Contains(line, `"usageMetadata"`) {
				continue
			}
			var m geminiUsageMessage
			if json.Unmarshal([]byte(line), &m) != nil {
				continue
			}
			if ev, ok := m.toUsageEvent(path, sid, idx, fallbackTS); ok {
				out = append(out, ev)
			}
		}
		return out
	}
	return nil
}

// ClaudeLine exposes decoded metadata for callers (like context-window) that
// classify message content during the same single-pass JSONL scan.
type ClaudeLine struct {
	Type      string
	Subtype   string
	Role      string
	Model     string
	IsCompact bool
	Content   json.RawMessage
}

// ParseClaudeJSONLSteps parses per-step token/latency records from a Claude Code JSONL log.
func ParseClaudeJSONLSteps(path, fallbackModel, agentRole, agentLabel string, onLine func(ClaudeLine)) []StepRecord {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	var steps []StepRecord
	seenMsg := make(map[string]int)
	var prevTS time.Time
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 32*1024), DefaultMaxJSONLLineBytes)

	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rec struct {
			Type            string  `json:"type"`
			Subtype         string  `json:"subtype"`
			Timestamp       string  `json:"timestamp"`
			RequestID       string  `json:"requestId"`
			CostUSD         float64 `json:"costUSD"`
			IsCompact       bool    `json:"isCompactSummary"`
			Effort          string  `json:"effort"`
			ReasoningEffort string  `json:"reasoning_effort"`
			Message         *struct {
				ID      string          `json:"id"`
				Role    string          `json:"role"`
				Model   string          `json:"model"`
				Effort  string          `json:"effort"`
				Content json.RawMessage `json:"content"`
				Usage   *struct {
					InputTokens              int `json:"input_tokens"`
					OutputTokens             int `json:"output_tokens"`
					CacheReadInputTokens     int `json:"cache_read_input_tokens"`
					CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
				} `json:"usage"`
			} `json:"message"`
		}
		if json.Unmarshal([]byte(line), &rec) != nil {
			continue
		}
		ts, _ := time.Parse(time.RFC3339Nano, rec.Timestamp)
		isCompact := rec.IsCompact || rec.Subtype == "compact_boundary"
		if onLine != nil && rec.Message != nil {
			onLine(ClaudeLine{
				Type:      rec.Type,
				Subtype:   rec.Subtype,
				Role:      rec.Message.Role,
				Model:     rec.Message.Model,
				IsCompact: isCompact,
				Content:   rec.Message.Content,
			})
		}
		if rec.Message != nil && rec.Message.Usage != nil {
			u := rec.Message.Usage
			ctxUsed := u.InputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens
			if ctxUsed+u.OutputTokens > 0 {
				model := pricing.FirstNonEmpty(rec.Message.Model, fallbackModel)
				cost := rec.CostUSD
				if cost <= 0 {
					cost = pricing.EstimateCostUSD(model, int64(u.InputTokens), int64(u.OutputTokens), int64(u.CacheReadInputTokens), int64(u.CacheCreationInputTokens))
				}
				thinkEst, respEst := SplitClaudeOutputTokens(rec.Message.Content, u.OutputTokens)
				var durMs int64
				var tps float64
				var bufferedBurst bool
				if !ts.IsZero() && !prevTS.IsZero() && ts.After(prevTS) {
					d := ts.Sub(prevTS)
					if d > 0 && d < 10*time.Minute {
						durMs = d.Milliseconds()
						tps, bufferedBurst = ComputeStreamingTPS(u.OutputTokens, durMs)
					}
				}
				stepID := pricing.FirstNonEmpty(rec.Message.ID, rec.RequestID)
				_, effort := pricing.SplitModelAndEffort(model, pricing.FirstNonEmpty(rec.Message.Effort, rec.Effort, rec.ReasoningEffort))
				if effort == "" && agentRole != "subagent" && pricing.SameModelFamily(model, fallbackModel) {
					_, effort = pricing.SplitModelAndEffort(fallbackModel, "")
				}
				step := StepRecord{
					StepID:         stepID,
					AgentRole:      agentRole,
					AgentLabel:     agentLabel,
					Model:          model,
					ShortModel:     pricing.FormatShortModel(model),
					DisplayModel:   pricing.FormatDisplayModel(model),
					Effort:         effort,
					TokensPerSec:   tps,
					BufferedBurst:  bufferedBurst,
					DurationMs:     durMs,
					ContextUsed:    ctxUsed,
					InputTokens:    u.InputTokens + u.CacheCreationInputTokens,
					CachedTokens:   u.CacheReadInputTokens,
					ThinkingTokens: thinkEst,
					OutputTokens:   respEst,
					CachePct:       pricing.CalcPercent(u.CacheReadInputTokens, ctxUsed),
					CostUSD:        cost,
					IsCompact:      isCompact,
					SourceTag:      "Claude JSONL",
				}
				if stepID != "" {
					if idx, exists := seenMsg[stepID]; exists {
						step.StepNumber = steps[idx].StepNumber
						steps[idx] = step
					} else {
						step.StepNumber = len(steps) + 1
						seenMsg[stepID] = len(steps)
						steps = append(steps, step)
					}
				} else {
					step.StepNumber = len(steps) + 1
					steps = append(steps, step)
				}
			}
		}
		if !ts.IsZero() {
			prevTS = ts
		}
	}
	return steps
}

// SplitClaudeOutputTokens separates thinking vs response tokens proportionally when
// Claude emits thinking content blocks alongside total output_tokens.
func SplitClaudeOutputTokens(rawContent json.RawMessage, totalOut int) (thinking, response int) {
	if totalOut <= 0 || len(rawContent) == 0 {
		return 0, max(0, totalOut)
	}
	var blocks []struct {
		Type     string          `json:"type"`
		Text     string          `json:"text"`
		Thinking string          `json:"thinking"`
		Input    json.RawMessage `json:"input"`
	}
	if json.Unmarshal(rawContent, &blocks) != nil || len(blocks) == 0 {
		return 0, totalOut
	}
	var thinkBytes, otherBytes int
	for _, b := range blocks {
		switch b.Type {
		case "thinking":
			thinkBytes += len(b.Thinking) + len(b.Text)
		case "text":
			otherBytes += len(b.Text)
		case "tool_use":
			otherBytes += len(b.Input) + 16
		}
	}
	if thinkBytes <= 0 {
		return 0, totalOut
	}
	if otherBytes <= 0 {
		return totalOut, 0
	}
	thinking = (totalOut * thinkBytes) / (thinkBytes + otherBytes)
	return thinking, max(0, totalOut-thinking)
}

// CodexLine exposes decoded payload fields for callers that classify message content.
type CodexLine struct {
	PayloadType string
	Role        string
	Model       string
	Content     json.RawMessage
	Output      string
}

// Codex writes several bookkeeping and tool rows between model output and
// token_count. Only a turn start or a prior usage boundary can start a step.
type codexStepClock struct {
	start, firstItem time.Time
}

func (c *codexStepClock) observe(kind, item string, startedMs int64, ts time.Time) {
	switch kind {
	case "task_started", "turn_started":
		*c = codexStepClock{start: ts}
	case "task_complete", "turn_aborted", "turn_completed":
		*c = codexStepClock{}
	case "item_started", "item_completed":
		switch strings.ToLower(item) {
		case "reasoning", "agentmessage", "commandexecution", "filechange", "mcptoolcall",
			"websearch", "collabagenttoolcall", "dynamictoolcall", "imagegeneration":
			if startedMs > 0 {
				at := time.UnixMilli(startedMs)
				if !at.After(ts) {
					c.observeItem(at)
				}
			} else if kind == "item_started" {
				c.observeItem(ts)
			}
		}
	case "custom_tool_call", "function_call":
		// A completed call is only an upper bound on the first activity.
		c.observeItem(ts)
	}
}

func (c *codexStepClock) observeItem(at time.Time) {
	// Background tools may finish several steps after they started.
	if !c.start.IsZero() && at.After(c.start) && (c.firstItem.IsZero() || at.Before(c.firstItem)) {
		c.firstItem = at
	}
}

func (c *codexStepClock) finish(ts time.Time, st *StepRecord) {
	if d := ts.Sub(c.start); !c.start.IsZero() && d > 0 && d < 10*time.Minute {
		st.DurationMs = d.Milliseconds()
		st.TokensPerSec, _ = ComputeStreamingTPS(st.OutputTokens+st.ThinkingTokens, st.DurationMs)
		st.EstimatedTPS = st.TokensPerSec > 0
		if !c.firstItem.IsZero() && !c.firstItem.After(ts) {
			st.TTFTMs = c.firstItem.Sub(c.start).Milliseconds()
			st.EstimatedTTFT = st.TTFTMs > 0
		}
	}
	*c = codexStepClock{start: ts}
}

// ParseCodexJSONLSteps parses per-step token/latency records from a Codex session JSONL log.
func ParseCodexJSONLSteps(path, fallbackModel string, onLine func(CodexLine)) (steps []StepRecord, contextWindow int, finalModel string) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, fallbackModel
	}
	defer f.Close()

	currentModel := pricing.FirstNonEmpty(fallbackModel, "gpt-5-codex")
	_, currentEffort := pricing.SplitModelAndEffort(currentModel, "")
	var clock codexStepClock
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 32*1024), DefaultMaxJSONLLineBytes)

	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rec struct {
			Timestamp       string `json:"timestamp"`
			Type            string `json:"type"`
			Effort          string `json:"effort"`
			ReasoningEffort string `json:"reasoning_effort"`
			Payload         struct {
				Type            string          `json:"type"`
				Role            string          `json:"role"`
				Model           string          `json:"model"`
				Effort          string          `json:"effort"`
				ReasoningEffort string          `json:"reasoning_effort"`
				Content         json.RawMessage `json:"content"`
				Output          json.RawMessage `json:"output"`
				StartedAtMs     int64           `json:"started_at_ms"`
				Item            struct {
					Type string `json:"type"`
				} `json:"item"`
				Info *struct {
					ModelContextWindow int `json:"model_context_window"`
					LastTokenUsage     *struct {
						InputTokens           int `json:"input_tokens"`
						CachedInputTokens     int `json:"cached_input_tokens"`
						CacheWriteInputTokens int `json:"cache_write_input_tokens"`
						OutputTokens          int `json:"output_tokens"`
						ReasoningOutputTokens int `json:"reasoning_output_tokens"`
					} `json:"last_token_usage"`
				} `json:"info"`
			} `json:"payload"`
		}
		if json.Unmarshal([]byte(line), &rec) != nil {
			continue
		}
		ts, _ := time.Parse(time.RFC3339Nano, rec.Timestamp)
		clock.observe(rec.Payload.Type, rec.Payload.Item.Type, rec.Payload.StartedAtMs, ts)
		if rec.Payload.Model != "" {
			currentModel = rec.Payload.Model
			if _, eff := pricing.SplitModelAndEffort(currentModel, ""); eff != "" {
				currentEffort = eff
			}
		}
		if eff := pricing.NormalizeEffort(pricing.FirstNonEmpty(rec.Payload.Effort, rec.Payload.ReasoningEffort, rec.Effort, rec.ReasoningEffort)); eff != "" {
			currentEffort = eff
		}
		if onLine != nil {
			var output string
			if len(rec.Payload.Output) > 0 && json.Unmarshal(rec.Payload.Output, &output) != nil {
				// Newer Codex versions also send arrays of content blocks.
				output = string(rec.Payload.Output)
			}
			onLine(CodexLine{
				PayloadType: rec.Payload.Type,
				Role:        rec.Payload.Role,
				Model:       currentModel,
				Content:     rec.Payload.Content,
				Output:      output,
			})
		}
		if rec.Payload.Info != nil && rec.Payload.Info.LastTokenUsage != nil {
			if rec.Payload.Info.ModelContextWindow > 0 {
				contextWindow = rec.Payload.Info.ModelContextWindow
			}
			u := rec.Payload.Info.LastTokenUsage
			ctxUsed := u.InputTokens
			if ctxUsed < u.CachedInputTokens {
				ctxUsed = u.InputTokens + u.CachedInputTokens
			}
			uncached := max(0, ctxUsed-u.CachedInputTokens)
			outTotal := u.OutputTokens + u.ReasoningOutputTokens
			if ctxUsed+outTotal > 0 {
				cost := pricing.EstimateCostUSD(currentModel, int64(uncached), int64(outTotal), int64(u.CachedInputTokens), int64(u.CacheWriteInputTokens))
				_, stepEffort := pricing.SplitModelAndEffort(currentModel, currentEffort)
				st := StepRecord{
					StepNumber:     len(steps) + 1,
					AgentRole:      "main",
					AgentLabel:     "主",
					Model:          currentModel,
					ShortModel:     pricing.FormatShortModel(currentModel),
					DisplayModel:   pricing.FormatDisplayModel(currentModel),
					Effort:         stepEffort,
					ContextUsed:    ctxUsed,
					InputTokens:    uncached,
					CachedTokens:   u.CachedInputTokens,
					ThinkingTokens: u.ReasoningOutputTokens,
					OutputTokens:   u.OutputTokens,
					CachePct:       pricing.CalcPercent(u.CachedInputTokens, ctxUsed),
					CostUSD:        cost,
					SourceTag:      "Codex JSONL",
				}
				clock.finish(ts, &st)
				steps = append(steps, st)
			}
		}
	}
	return steps, contextWindow, currentModel
}

// ParseAntigravityTranscriptSteps parses per-step usage from an Antigravity JSONL
// transcript file and optionally invokes onObj for each decoded JSON object.
func ParseAntigravityTranscriptSteps(path, fallbackModel string, onObj func(obj map[string]any, rawLine string)) (steps []StepRecord, maxUsed int, maxCtxWin int) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, 0
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 32*1024), DefaultMaxJSONLLineBytes)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var obj map[string]any
		if json.Unmarshal([]byte(line), &obj) != nil {
			continue
		}
		if onObj != nil {
			onObj(obj, line)
		}
		um := ExtractUsageMap(obj)
		if um == nil {
			continue
		}
		inTok := IntField(um, "promptTokenCount", "input_tokens", "inputTokens")
		outTok := IntField(um, "candidatesTokenCount", "output_tokens", "outputTokens")
		cachedTok := IntField(um, "cachedContentTokenCount", "cache_read_input_tokens", "cachedTokens")
		thinkTok := IntField(um, "thoughtsTokenCount", "thinking_tokens", "thinkingTokens")
		ctxWin := IntField(um, "contextWindow", "context_window", "maxContextTokens")
		if inTok+outTok+cachedTok+thinkTok <= 0 {
			continue
		}
		ctxUsed := inTok
		if ctxUsed < cachedTok {
			ctxUsed = inTok + cachedTok
		}
		if ctxUsed > maxUsed {
			maxUsed = ctxUsed
		}
		if ctxWin > maxCtxWin {
			maxCtxWin = ctxWin
		}
		uncached := max(0, ctxUsed-cachedTok)
		model := pricing.FirstNonEmpty(StrField(obj, "model"), StrField(obj, "modelId"), fallbackModel)
		tps := FloatField(obj, "tokensPerSec", "tokens_per_sec", "tps")
		var bufferedBurst bool
		if tps > MaxPlausibleStreamingTPS {
			tps = 0
			bufferedBurst = true
		}
		ttftMs := int64(IntField(obj, "ttftMs", "ttft_ms"))
		durMs := int64(IntField(obj, "durationMs", "duration_ms"))
		cost := FloatField(obj, "costUsd", "cost_usd")
		if cost <= 0 {
			cost = pricing.EstimateCostUSD(model, int64(uncached), int64(outTok+thinkTok), int64(cachedTok), 0)
		}
		stepNum := IntField(obj, "stepIndex", "step_index")
		if stepNum <= 0 {
			stepNum = len(steps) + 1
		}
		_, stepEffort := pricing.SplitModelAndEffort(model, StrField(obj, "effort", "reasoningEffort", "reasoning_effort", "thinkingLevel", "thinking_level"))
		if stepEffort == "" && pricing.SameModelFamily(model, fallbackModel) {
			_, stepEffort = pricing.SplitModelAndEffort(fallbackModel, "")
		}
		steps = append(steps, StepRecord{
			StepNumber:     stepNum,
			AgentRole:      "main",
			AgentLabel:     "主",
			Model:          model,
			ShortModel:     pricing.FormatShortModel(model),
			DisplayModel:   pricing.FormatDisplayModel(model),
			Effort:         stepEffort,
			TokensPerSec:   tps,
			BufferedBurst:  bufferedBurst,
			TTFTMs:         ttftMs,
			DurationMs:     durMs,
			ContextUsed:    ctxUsed,
			InputTokens:    uncached,
			CachedTokens:   cachedTok,
			ThinkingTokens: thinkTok,
			OutputTokens:   outTok,
			CachePct:       pricing.CalcPercent(cachedTok, ctxUsed),
			CostUSD:        cost,
			SourceTag:      "Antigravity Transcript",
		})
	}
	return steps, maxUsed, maxCtxWin
}

// ExtractNestedMap walks nested JSON object keys and returns the leaf map or nil.
func ExtractNestedMap(m map[string]any, keys ...string) map[string]any {
	cur := m
	for _, k := range keys {
		if cur == nil {
			return nil
		}
		next, ok := cur[k].(map[string]any)
		if !ok {
			return nil
		}
		cur = next
	}
	return cur
}

// ExtractUsageMap extracts a usageMetadata / usage_metadata / tokenUsage / usage
// sub-map from obj (or obj["response"]).
func ExtractUsageMap(obj map[string]any) map[string]any {
	for _, k := range []string{"usageMetadata", "usage_metadata", "tokenUsage", "usage"} {
		if m, ok := obj[k].(map[string]any); ok {
			return m
		}
	}
	if resp, ok := obj["response"].(map[string]any); ok {
		for _, k := range []string{"usageMetadata", "usage_metadata", "usage"} {
			if m, ok := resp[k].(map[string]any); ok {
				return m
			}
		}
	}
	return nil
}

// StrField returns the first non-empty trimmed string value for keys in m.
func StrField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// IntField returns the first non-zero integer value for keys in m.
func IntField(m map[string]any, keys ...string) int {
	for _, k := range keys {
		switch v := m[k].(type) {
		case float64:
			if v != 0 {
				return int(v)
			}
		case int:
			if v != 0 {
				return v
			}
		case int64:
			if v != 0 {
				return int(v)
			}
		}
	}
	return 0
}

// FloatField returns the first non-zero float64 value for keys in m.
func FloatField(m map[string]any, keys ...string) float64 {
	for _, k := range keys {
		switch v := m[k].(type) {
		case float64:
			if v != 0 {
				return v
			}
		case int:
			if v != 0 {
				return float64(v)
			}
		}
	}
	return 0
}

func fileModTimeOrNow(f *os.File) time.Time {
	if info, err := f.Stat(); err == nil && info != nil {
		return info.ModTime()
	}
	return time.Now()
}

func parseTimestampOrFallback(raw string, fallback time.Time) time.Time {
	if ts, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(raw)); err == nil {
		return ts
	}
	return fallback
}
