package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sessionlog"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

const (
	maxLogScanFiles   = 1500
	maxLogFileBytes   = 32 << 20
	maxJSONLLineBytes = 4 << 20
)

// StepRecord is one row in the per-step token & latency table ("调用明细").
type StepRecord struct {
	StepNumber     int     `json:"step_number"`
	StepID         string  `json:"step_id,omitempty"`
	AgentRole      string  `json:"agent_role"` // "main" | "subagent"
	AgentLabel     string  `json:"agent_label"`
	Model          string  `json:"model"`
	ShortModel     string  `json:"short_model"`
	TokensPerSec   float64 `json:"tokens_per_sec"`
	TTFTMs         int64   `json:"ttft_ms"`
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

// ModelStepSummary aggregates per-model metrics for the "总汇总" view.
type ModelStepSummary struct {
	Model        string  `json:"model"`
	ShortModel   string  `json:"short_model"`
	StepCount    int     `json:"step_count"`
	AvgTPS       float64 `json:"avg_tps"`
	AvgTTFTMs    int64   `json:"avg_ttft_ms"`
	TotalInput   int     `json:"total_input"`
	TotalCached  int     `json:"total_cached"`
	TotalOutput  int     `json:"total_output"`
	CacheHitPct  float64 `json:"cache_hit_pct"`
	TotalCostUSD float64 `json:"total_cost_usd"`
}

// StepSessionSummary holds session-wide aggregate metrics.
type StepSessionSummary struct {
	StepCount       int                `json:"step_count"`
	MainStepCount   int                `json:"main_step_count"`
	SubStepCount    int                `json:"sub_step_count"`
	SlowTTFTCount   int                `json:"slow_ttft_count"`
	LowCacheCount   int                `json:"low_cache_count"`
	CompactCount    int                `json:"compact_count"`
	AvgTPS          float64            `json:"avg_tps"`
	AvgTTFTMs       int64              `json:"avg_ttft_ms"`
	TotalInput      int                `json:"total_input"`
	TotalCached     int                `json:"total_cached"`
	TotalThinking   int                `json:"total_thinking"`
	TotalOutput     int                `json:"total_output"`
	PeakContext     int                `json:"peak_context"`
	CacheHitPct     float64            `json:"cache_hit_pct"`
	TotalCostUSD    float64            `json:"total_cost_usd"`
	CacheSavingsUSD float64            `json:"cache_savings_usd"`
	ByModel         []ModelStepSummary `json:"by_model,omitempty"`
}

// StepReport is the complete per-step usage report for the active thread.
type StepReport struct {
	HasSession     bool               `json:"has_session"`
	ThreadID       string             `json:"thread_id"`
	Title          string             `json:"title"`
	Provider       string             `json:"provider"`
	Model          string             `json:"model"`
	Status         string             `json:"status"`
	RunningThreads int                `json:"running_threads"`
	RunningSubs    int                `json:"running_subs"`
	Steps          []StepRecord       `json:"steps"`
	Summary        StepSessionSummary `json:"summary"`
	LatestTPS      float64            `json:"latest_tps"`
	LatestTTFTMs   int64              `json:"latest_ttft_ms"`
	SourceQuality  string             `json:"source_quality"`
	UpdatedAt      time.Time          `json:"updated_at"`
}

type cachedStepLog struct {
	key     dbCacheKey
	quality string
	steps   []StepRecord
}

type StepCollector struct {
	home  string
	mu    sync.Mutex
	cache map[string]cachedStepLog
	paths *sessionlog.PathCache
}

func newStepCollector(home string) *StepCollector {
	return &StepCollector{
		home:  home,
		cache: make(map[string]cachedStepLog),
		paths: sessionlog.NewPathCache(),
	}
}

func (c *StepCollector) Collect(ctx context.Context, snap *sidecar.SessionSnapshot) StepReport {
	rep := StepReport{UpdatedAt: time.Now()}
	if snap == nil || (strings.TrimSpace(snap.ThreadID) == "" && len(snap.Steps) == 0 && snap.ContextUsed == 0) {
		if snap != nil {
			rep.RunningThreads = snap.RunningThreads
		}
		return rep
	}

	rep.HasSession = true
	rep.ThreadID = snap.ThreadID
	rep.Title = firstNonEmpty(snap.Title, "当前会话")
	rep.Provider = strings.ToLower(strings.TrimSpace(snap.Provider))
	rep.Model = firstNonEmpty(snap.ModelID, snap.ModelLabel)
	rep.Status = strings.ToLower(firstNonEmpty(snap.Status, "ready"))
	rep.RunningThreads = snap.RunningThreads
	for _, sub := range snap.Subagents {
		if strings.EqualFold(sub.Status, "running") {
			rep.RunningSubs++
		}
	}

	hostSteps := buildHostStepRecords(snap)
	var logSteps []StepRecord
	quality := "宿主实时每步采集"

	if c != nil && c.home != "" && strings.TrimSpace(snap.SessionID) != "" {
		switch rep.Provider {
		case "antigravity":
			if steps, q := c.loadAntigravitySteps(ctx, snap.SessionID, rep.Model); len(steps) > 0 {
				logSteps = steps
				quality = q
			}
		case "claude":
			if steps, q := c.loadClaudeSteps(snap.SessionID, rep.Model); len(steps) > 0 {
				logSteps = steps
				quality = q
			}
		case "codex":
			if steps, q := c.loadCodexSteps(snap.SessionID, rep.Model); len(steps) > 0 {
				logSteps = steps
				quality = q
			}
		}
	}

	if len(logSteps) > 0 {
		rep.Steps = mergeLogStepsWithHost(logSteps, hostSteps, snap.Steps)
		if hasHostSubSteps(snap) {
			quality += " + 宿主首字对齐"
		}
	} else {
		rep.Steps = hostSteps
		if !hasHostSubSteps(snap) && len(hostSteps) > 0 {
			quality = "宿主轮次用量记录"
		}
	}

	rep.Summary, rep.LatestTPS, rep.LatestTTFTMs = summarizeStepRecords(rep.Steps)
	rep.SourceQuality = quality
	return rep
}

func hasHostSubSteps(snap *sidecar.SessionSnapshot) bool {
	if snap == nil {
		return false
	}
	for _, st := range snap.Steps {
		if st.IsSubStep || st.StepID != "" {
			return true
		}
	}
	return false
}

func (c *StepCollector) getCached(path string, key dbCacheKey) (cachedStepLog, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ent, ok := c.cache[path]
	if !ok || ent.key != key {
		return cachedStepLog{}, false
	}
	cp := cachedStepLog{
		key:     ent.key,
		quality: ent.quality,
		steps:   append([]StepRecord(nil), ent.steps...),
	}
	return cp, true
}

func (c *StepCollector) putCached(path string, ent cachedStepLog) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.cache) > 64 {
		c.cache = make(map[string]cachedStepLog)
	}
	c.cache[path] = cachedStepLog{
		key:     ent.key,
		quality: ent.quality,
		steps:   append([]StepRecord(nil), ent.steps...),
	}
}

// ---------------------------------------------------------------------------
// Tier 1: Antigravity SQLite conversations/<id>.db + transcript.jsonl fallback
// ---------------------------------------------------------------------------

func (c *StepCollector) loadAntigravitySteps(ctx context.Context, sessionID, fallbackModel string) ([]StepRecord, string) {
	if dbPath := findAntigravityConversationDB(c.home, sessionID); dbPath != "" {
		if key, ok := statAntigravityDB(dbPath); ok {
			if cached, hit := c.getCached(dbPath, key); hit {
				return cached.steps, cached.quality
			}
			if dbSnap, ok := queryAntigravitySQLite(ctx, dbPath); ok {
				steps, _ := parseAntigravityGenRows(sessionID, fallbackModel, dbSnap)
				if len(steps) > 0 {
					q := "Antigravity SQLite 轨迹精确解析"
					c.putCached(dbPath, cachedStepLog{key: key, quality: q, steps: steps})
					return steps, q
				}
			}
		}
	}

	// Fallback: scan brain/<sessionID>/.system_generated/logs/transcript*.jsonl
	for _, p := range sessionlog.AntigravityTranscriptCandidates(c.home, sessionID) {
		info, err := os.Stat(p)
		if err != nil || info.IsDir() || info.Size() <= 0 || info.Size() > maxLogFileBytes {
			continue
		}
		key := dbCacheKey{modTime: info.ModTime(), size: info.Size()}
		if cached, hit := c.getCached(p, key); hit {
			return cached.steps, cached.quality
		}
		steps := parseAntigravityTranscriptSteps(p, fallbackModel)
		if len(steps) > 0 {
			q := "Antigravity 轨迹日志解析"
			c.putCached(p, cachedStepLog{key: key, quality: q, steps: steps})
			return steps, q
		}
	}
	return nil, ""
}

func parseAntigravityTranscriptSteps(path, fallbackModel string) []StepRecord {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	var steps []StepRecord
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 32*1024), maxJSONLLineBytes)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var obj map[string]any
		if json.Unmarshal([]byte(line), &obj) != nil {
			continue
		}
		um := extractUsageMap(obj)
		if um == nil {
			continue
		}
		inTok := intField(um, "promptTokenCount", "input_tokens", "inputTokens")
		outTok := intField(um, "candidatesTokenCount", "output_tokens", "outputTokens")
		cachedTok := intField(um, "cachedContentTokenCount", "cache_read_input_tokens", "cachedTokens")
		thinkTok := intField(um, "thoughtsTokenCount", "thinking_tokens", "thinkingTokens")
		if inTok+outTok+cachedTok+thinkTok <= 0 {
			continue
		}
		ctxUsed := inTok
		if ctxUsed < cachedTok {
			ctxUsed = inTok + cachedTok
		}
		uncached := max(0, ctxUsed-cachedTok)
		model := firstNonEmpty(strField(obj, "model"), strField(obj, "modelId"), fallbackModel)
		tps := floatField(obj, "tokensPerSec", "tokens_per_sec", "tps")
		ttftMs := int64(intField(obj, "ttftMs", "ttft_ms"))
		durMs := int64(intField(obj, "durationMs", "duration_ms"))
		cost := floatField(obj, "costUsd", "cost_usd")
		if cost <= 0 {
			cost = estimateCostUSD(model, int64(uncached), int64(outTok+thinkTok), int64(cachedTok), 0)
		}
		stepNum := intField(obj, "stepIndex", "step_index")
		if stepNum <= 0 {
			stepNum = len(steps) + 1
		}
		steps = append(steps, StepRecord{
			StepNumber:     stepNum,
			AgentRole:      "main",
			AgentLabel:     "主",
			Model:          model,
			ShortModel:     formatShortModel(model),
			TokensPerSec:   tps,
			TTFTMs:         ttftMs,
			DurationMs:     durMs,
			ContextUsed:    ctxUsed,
			InputTokens:    uncached,
			CachedTokens:   cachedTok,
			ThinkingTokens: thinkTok,
			OutputTokens:   outTok,
			CachePct:       calcPct(cachedTok, ctxUsed),
			CostUSD:        cost,
			SourceTag:      "Antigravity Transcript",
		})
	}
	return steps
}

// ---------------------------------------------------------------------------
// Tier 2: Claude Code session JSONL + subagents/*.jsonl
// ---------------------------------------------------------------------------

func (c *StepCollector) loadClaudeSteps(sessionID, fallbackModel string) ([]StepRecord, string) {
	foundPath := sessionlog.FindClaudeSession(context.Background(), c.home, sessionID, maxLogScanFiles, c.paths)
	if foundPath == "" {
		return nil, ""
	}
	info, err := os.Stat(foundPath)
	if err != nil || info.IsDir() || info.Size() <= 0 || info.Size() > maxLogFileBytes {
		return nil, ""
	}
	key := dbCacheKey{modTime: info.ModTime(), size: info.Size()}
	// Fold subagents directory mtime into cache key when present.
	subDir := sessionlog.ClaudeSubagentsDir(foundPath)
	if sInfo, sErr := os.Stat(subDir); sErr == nil && sInfo.IsDir() {
		key.walModTime = sInfo.ModTime()
	}
	if cached, hit := c.getCached(foundPath, key); hit {
		return cached.steps, cached.quality
	}

	steps := parseClaudeJSONLSteps(foundPath, fallbackModel, "main", "主")
	if entries, err := os.ReadDir(subDir); err == nil {
		subIdx := 0
		for _, de := range entries {
			if de.IsDir() || !strings.HasSuffix(de.Name(), ".jsonl") {
				continue
			}
			subIdx++
			subSteps := parseClaudeJSONLSteps(filepath.Join(subDir, de.Name()), fallbackModel, "subagent", fmt.Sprintf("子%d", subIdx))
			steps = append(steps, subSteps...)
			if subIdx >= 12 {
				break
			}
		}
	}
	if len(steps) == 0 {
		return nil, ""
	}
	// Re-number sequentially for display after appending subagent steps.
	for i := range steps {
		steps[i].StepNumber = i + 1
	}
	q := "Claude 每步会话日志"
	c.putCached(foundPath, cachedStepLog{key: key, quality: q, steps: steps})
	return steps, q
}

func parseClaudeJSONLSteps(path, fallbackModel, agentRole, agentLabel string) []StepRecord {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	var steps []StepRecord
	seenMsg := make(map[string]int)
	var prevTS time.Time
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 32*1024), maxJSONLLineBytes)

	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rec struct {
			Subtype   string  `json:"subtype"`
			Timestamp string  `json:"timestamp"`
			RequestID string  `json:"requestId"`
			CostUSD   float64 `json:"costUSD"`
			IsCompact bool    `json:"isCompactSummary"`
			Message   *struct {
				ID      string          `json:"id"`
				Model   string          `json:"model"`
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
		if rec.Message != nil && rec.Message.Usage != nil {
			u := rec.Message.Usage
			ctxUsed := u.InputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens
			if ctxUsed+u.OutputTokens > 0 {
				model := firstNonEmpty(rec.Message.Model, fallbackModel)
				cost := rec.CostUSD
				if cost <= 0 {
					cost = estimateCostUSD(model, int64(u.InputTokens), int64(u.OutputTokens), int64(u.CacheReadInputTokens), int64(u.CacheCreationInputTokens))
				}
				thinkEst, respEst := splitClaudeOutputTokens(rec.Message.Content, u.OutputTokens)
				var durMs int64
				var tps float64
				if !ts.IsZero() && !prevTS.IsZero() && ts.After(prevTS) {
					d := ts.Sub(prevTS)
					if d >= 50*time.Millisecond && d < 10*time.Minute {
						durMs = d.Milliseconds()
						if u.OutputTokens > 0 {
							tps = float64(u.OutputTokens) / d.Seconds()
						}
					}
				}
				stepID := firstNonEmpty(rec.Message.ID, rec.RequestID)
				step := StepRecord{
					StepID:         stepID,
					AgentRole:      agentRole,
					AgentLabel:     agentLabel,
					Model:          model,
					ShortModel:     formatShortModel(model),
					TokensPerSec:   tps,
					DurationMs:     durMs,
					ContextUsed:    ctxUsed,
					InputTokens:    u.InputTokens + u.CacheCreationInputTokens,
					CachedTokens:   u.CacheReadInputTokens,
					ThinkingTokens: thinkEst,
					OutputTokens:   respEst,
					CachePct:       calcPct(u.CacheReadInputTokens, ctxUsed),
					CostUSD:        cost,
					IsCompact:      rec.IsCompact || rec.Subtype == "compact_boundary",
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

// splitClaudeOutputTokens separates thinking vs response tokens proportionally when
// Claude emits thinking content blocks alongside total output_tokens.
func splitClaudeOutputTokens(rawContent json.RawMessage, totalOut int) (thinking, response int) {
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

// ---------------------------------------------------------------------------
// Tier 3: Codex session JSONL
// ---------------------------------------------------------------------------

func (c *StepCollector) loadCodexSteps(sessionID, fallbackModel string) ([]StepRecord, string) {
	foundPath := sessionlog.FindCodexSession(context.Background(), c.home, sessionID, maxLogScanFiles, c.paths)
	if foundPath == "" {
		return nil, ""
	}
	info, err := os.Stat(foundPath)
	if err != nil || info.IsDir() || info.Size() <= 0 || info.Size() > maxLogFileBytes {
		return nil, ""
	}
	key := dbCacheKey{modTime: info.ModTime(), size: info.Size()}
	if cached, hit := c.getCached(foundPath, key); hit {
		return cached.steps, cached.quality
	}
	steps := parseCodexJSONLSteps(foundPath, fallbackModel)
	if len(steps) == 0 {
		return nil, ""
	}
	q := "Codex 每步会话日志"
	c.putCached(foundPath, cachedStepLog{key: key, quality: q, steps: steps})
	return steps, q
}

func parseCodexJSONLSteps(path, fallbackModel string) []StepRecord {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	currentModel := firstNonEmpty(fallbackModel, "gpt-5-codex")
	var steps []StepRecord
	var prevTS time.Time
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 32*1024), maxJSONLLineBytes)

	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rec struct {
			Timestamp string `json:"timestamp"`
			Payload   struct {
				Model string `json:"model"`
				Info  *struct {
					LastTokenUsage *struct {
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
		if rec.Payload.Model != "" {
			currentModel = rec.Payload.Model
		}
		if rec.Payload.Info != nil && rec.Payload.Info.LastTokenUsage != nil {
			u := rec.Payload.Info.LastTokenUsage
			ctxUsed := u.InputTokens
			if ctxUsed < u.CachedInputTokens {
				ctxUsed = u.InputTokens + u.CachedInputTokens
			}
			uncached := max(0, ctxUsed-u.CachedInputTokens)
			outTotal := u.OutputTokens + u.ReasoningOutputTokens
			if ctxUsed+outTotal > 0 {
				var durMs int64
				var tps float64
				if !ts.IsZero() && !prevTS.IsZero() && ts.After(prevTS) {
					d := ts.Sub(prevTS)
					if d >= 50*time.Millisecond && d < 10*time.Minute {
						durMs = d.Milliseconds()
						if outTotal > 0 {
							tps = float64(outTotal) / d.Seconds()
						}
					}
				}
				cost := estimateCostUSD(currentModel, int64(uncached), int64(outTotal), int64(u.CachedInputTokens), int64(u.CacheWriteInputTokens))
				steps = append(steps, StepRecord{
					StepNumber:     len(steps) + 1,
					AgentRole:      "main",
					AgentLabel:     "主",
					Model:          currentModel,
					ShortModel:     formatShortModel(currentModel),
					TokensPerSec:   tps,
					DurationMs:     durMs,
					ContextUsed:    ctxUsed,
					InputTokens:    uncached,
					CachedTokens:   u.CachedInputTokens,
					ThinkingTokens: u.ReasoningOutputTokens,
					OutputTokens:   u.OutputTokens,
					CachePct:       calcPct(u.CachedInputTokens, ctxUsed),
					CostUSD:        cost,
					SourceTag:      "Codex JSONL",
				})
			}
		}
		if !ts.IsZero() {
			prevTS = ts
		}
	}
	return steps
}

// ---------------------------------------------------------------------------
// Tier 4: Host SessionSnapshot Steps & Exact StepID Merge
// ---------------------------------------------------------------------------

func buildHostStepRecords(snap *sidecar.SessionSnapshot) []StepRecord {
	if snap == nil {
		return nil
	}
	var out []StepRecord
	for _, st := range snap.Steps {
		if st.Role != "assistant" {
			continue
		}
		ctxUsed := st.ContextUsed
		if ctxUsed <= 0 && st.InputTokens+st.CachedTokens > 0 {
			ctxUsed = st.InputTokens + st.CachedTokens
		}
		if ctxUsed <= 0 && st.OutputTokens <= 0 && st.ThinkingTokens <= 0 && st.TotalTokens <= 0 && st.CostUSD <= 0 {
			continue
		}
		model := firstNonEmpty(st.Model, snap.ModelID, snap.ModelLabel)
		cost := st.CostUSD
		if cost <= 0 && (st.InputTokens+st.OutputTokens+st.CachedTokens+st.ThinkingTokens) > 0 {
			uncached := st.InputTokens
			if uncached == 0 && ctxUsed > st.CachedTokens {
				uncached = ctxUsed - st.CachedTokens
			}
			cost = estimateCostUSD(model, int64(uncached), int64(st.OutputTokens+st.ThinkingTokens), int64(st.CachedTokens), 0)
		}
		tps := st.TokensPerSec
		if tps <= 0 && st.DurationMs >= 100 && (st.OutputTokens+st.ThinkingTokens) > 0 {
			genMs := st.DurationMs
			if st.TTFTMs > 0 && st.DurationMs > st.TTFTMs+50 {
				genMs = st.DurationMs - st.TTFTMs
			}
			tps = float64(st.OutputTokens+st.ThinkingTokens) / (float64(genMs) / 1000.0)
		}
		role := firstNonEmpty(st.AgentRole, "main")
		lbl := "主"
		if role == "subagent" {
			lbl = "子"
		}
		out = append(out, StepRecord{
			StepNumber:     len(out) + 1,
			StepID:         st.StepID,
			AgentRole:      role,
			AgentLabel:     lbl,
			Model:          model,
			ShortModel:     formatShortModel(model),
			TokensPerSec:   tps,
			TTFTMs:         st.TTFTMs,
			DurationMs:     st.DurationMs,
			ContextUsed:    ctxUsed,
			InputTokens:    max(0, ctxUsed-st.CachedTokens),
			CachedTokens:   st.CachedTokens,
			ThinkingTokens: st.ThinkingTokens,
			OutputTokens:   st.OutputTokens,
			CachePct:       calcPct(st.CachedTokens, ctxUsed),
			CostUSD:        cost,
			IsCompact:      st.IsCompact,
			SourceTag:      "宿主实时采集",
		})
	}
	return out
}

// mergeLogStepsWithHost aligns host-captured streaming TTFT/TPS onto disk log steps,
// matching by exact StepID first and falling back to tail alignment for older steps.
func mergeLogStepsWithHost(logSteps, hostSteps []StepRecord, rawHostSteps []sidecar.SessionUsageStep) []StepRecord {
	merged := make([]StepRecord, len(logSteps))
	copy(merged, logSteps)
	if len(hostSteps) == 0 && len(rawHostSteps) == 0 {
		return merged
	}
	byID := make(map[string]StepRecord, len(hostSteps)+len(rawHostSteps))
	for _, rs := range rawHostSteps {
		if rs.StepID != "" && (rs.TTFTMs > 0 || rs.TokensPerSec > 0 || rs.DurationMs > 0) {
			byID[rs.StepID] = StepRecord{
				StepID:       rs.StepID,
				TTFTMs:       rs.TTFTMs,
				TokensPerSec: rs.TokensPerSec,
				DurationMs:   rs.DurationMs,
			}
		}
	}
	for _, hs := range hostSteps {
		if hs.StepID != "" {
			byID[hs.StepID] = hs
		}
	}
	matched := make([]bool, len(merged))
	for i := range merged {
		if merged[i].StepID != "" {
			if hs, ok := byID[merged[i].StepID]; ok {
				applyHostTiming(&merged[i], hs, true)
				matched[i] = true
			}
		}
	}
	// Fallback tail alignment for unmatched main-agent steps.
	hi := len(hostSteps) - 1
	for li := len(merged) - 1; li >= 0 && hi >= 0; li-- {
		if matched[li] || merged[li].AgentRole == "subagent" {
			continue
		}
		applyHostTiming(&merged[li], hostSteps[hi], false)
		hi--
	}
	return merged
}

func applyHostTiming(dst *StepRecord, hs StepRecord, exactMatch bool) {
	if dst.TTFTMs <= 0 && hs.TTFTMs > 0 {
		dst.TTFTMs = hs.TTFTMs
	}
	// For exact StepID matches on JSONL logs (which lack native TTFT), prefer host streaming TPS.
	if hs.TokensPerSec > 0 && (dst.TokensPerSec <= 0 || (exactMatch && dst.StreamingMs == 0)) {
		dst.TokensPerSec = hs.TokensPerSec
	}
	if dst.DurationMs <= 0 && hs.DurationMs > 0 {
		dst.DurationMs = hs.DurationMs
	}
}

func summarizeStepRecords(steps []StepRecord) (StepSessionSummary, float64, int64) {
	var sum StepSessionSummary
	sum.StepCount = len(steps)

	type modelAcc struct {
		short     string
		count     int
		tpsSum    float64
		tpsN      int
		ttftSum   int64
		ttftN     int
		inTok     int
		cachedTok int
		outTok    int
		ctxSum    int
		cost      float64
	}
	byModel := make(map[string]*modelAcc)

	var tpsSum float64
	var tpsN int
	var ttftSum int64
	var ttftN int
	var totalCtx int
	var latestTPS float64
	var latestTTFT int64

	for _, st := range steps {
		if st.AgentRole == "subagent" {
			sum.SubStepCount++
		} else {
			sum.MainStepCount++
		}
		if st.TTFTMs >= 10000 {
			sum.SlowTTFTCount++
		}
		if st.ContextUsed > 0 && st.CachePct < 60 {
			sum.LowCacheCount++
		}
		if st.IsCompact {
			sum.CompactCount++
		}

		sum.TotalInput += st.InputTokens
		sum.TotalCached += st.CachedTokens
		sum.TotalThinking += st.ThinkingTokens
		sum.TotalOutput += st.OutputTokens
		sum.TotalCostUSD += st.CostUSD
		sum.CacheSavingsUSD += estimateCacheSavingsUSD(st.Model, int64(st.CachedTokens))
		if st.ContextUsed > sum.PeakContext {
			sum.PeakContext = st.ContextUsed
		}
		if st.ContextUsed > 0 {
			totalCtx += st.ContextUsed
		}
		if !st.IsCompact && st.TokensPerSec > 0 {
			tpsSum += st.TokensPerSec
			tpsN++
			latestTPS = st.TokensPerSec
		}
		if !st.IsCompact && st.TTFTMs > 0 {
			ttftSum += st.TTFTMs
			ttftN++
			latestTTFT = st.TTFTMs
		}

		mKey := firstNonEmpty(st.Model, "unknown")
		acc := byModel[mKey]
		if acc == nil {
			acc = &modelAcc{short: firstNonEmpty(st.ShortModel, formatShortModel(mKey))}
			byModel[mKey] = acc
		}
		acc.count++
		acc.inTok += st.InputTokens
		acc.cachedTok += st.CachedTokens
		acc.outTok += st.OutputTokens + st.ThinkingTokens
		acc.ctxSum += st.ContextUsed
		acc.cost += st.CostUSD
		if !st.IsCompact && st.TokensPerSec > 0 {
			acc.tpsSum += st.TokensPerSec
			acc.tpsN++
		}
		if !st.IsCompact && st.TTFTMs > 0 {
			acc.ttftSum += st.TTFTMs
			acc.ttftN++
		}
	}

	if tpsN > 0 {
		sum.AvgTPS = tpsSum / float64(tpsN)
	}
	if ttftN > 0 {
		sum.AvgTTFTMs = ttftSum / int64(ttftN)
	}
	if totalCtx > 0 {
		sum.CacheHitPct = calcPct(sum.TotalCached, totalCtx)
	}

	models := make([]ModelStepSummary, 0, len(byModel))
	for mName, acc := range byModel {
		ms := ModelStepSummary{
			Model:        mName,
			ShortModel:   acc.short,
			StepCount:    acc.count,
			TotalInput:   acc.inTok,
			TotalCached:  acc.cachedTok,
			TotalOutput:  acc.outTok,
			CacheHitPct:  calcPct(acc.cachedTok, acc.ctxSum),
			TotalCostUSD: acc.cost,
		}
		if acc.tpsN > 0 {
			ms.AvgTPS = acc.tpsSum / float64(acc.tpsN)
		}
		if acc.ttftN > 0 {
			ms.AvgTTFTMs = acc.ttftSum / int64(acc.ttftN)
		}
		models = append(models, ms)
	}
	sort.Slice(models, func(i, j int) bool {
		if models[i].TotalCostUSD != models[j].TotalCostUSD {
			return models[i].TotalCostUSD > models[j].TotalCostUSD
		}
		return models[i].StepCount > models[j].StepCount
	})
	sum.ByModel = models

	return sum, latestTPS, latestTTFT
}

// ---------------------------------------------------------------------------
// Generic JSON map helpers for transcript fallback
// ---------------------------------------------------------------------------

func extractUsageMap(obj map[string]any) map[string]any {
	for _, k := range []string{"usageMetadata", "usage", "tokenUsage"} {
		if m, ok := obj[k].(map[string]any); ok {
			return m
		}
	}
	if resp, ok := obj["response"].(map[string]any); ok {
		for _, k := range []string{"usageMetadata", "usage"} {
			if m, ok := resp[k].(map[string]any); ok {
				return m
			}
		}
	}
	return nil
}

func strField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func intField(m map[string]any, keys ...string) int {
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
		}
	}
	return 0
}

func floatField(m map[string]any, keys ...string) float64 {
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
