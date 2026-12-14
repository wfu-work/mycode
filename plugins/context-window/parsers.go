package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sessionlog"
)

// ---------------------------------------------------------------------------
// Tier 2: Claude Code session JSONL + subagents/*.jsonl
// ---------------------------------------------------------------------------

func (a *SessionAnalyzer) loadClaudeSession(sessionID, fallbackModel, worktree string) *parsedSessionLog {
	foundPath := sessionlog.FindClaudeSession(context.Background(), a.home, sessionID, maxLogScanFiles, a.paths)
	if foundPath == "" {
		return nil
	}
	info, err := os.Stat(foundPath)
	if err != nil || info.IsDir() || info.Size() <= 0 || info.Size() > maxLogFileBytes {
		return nil
	}
	if cached, ok := a.getCached(foundPath, info); ok {
		return &cached
	}
	parsed := parseClaudeSessionJSONL(foundPath, fallbackModel, worktree, a.home)
	parsed.modTime = info.ModTime()
	parsed.size = info.Size()
	a.putCached(foundPath, parsed)
	return &parsed
}

func parseClaudeSessionJSONL(path, fallbackModel, worktree, home string) parsedSessionLog {
	res := parsedSessionLog{
		provider: "claude",
		quality:  "Claude 会话日志 + 估算",
		buckets:  make(map[BucketKey]int),
		details:  make(map[BucketKey][]string),
	}
	f, err := os.Open(path)
	if err != nil {
		return res
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 32*1024), maxJSONLLineBytes)
	seenMsg := make(map[string]int) // dedup key -> index in res.steps
	var prevTS time.Time

	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rec struct {
			Type      string  `json:"type"`
			Subtype   string  `json:"subtype"`
			Timestamp string  `json:"timestamp"`
			RequestID string  `json:"requestId"`
			CostUSD   float64 `json:"costUSD"`
			IsCompact bool    `json:"isCompactSummary"`
			Message   *struct {
				ID      string          `json:"id"`
				Role    string          `json:"role"`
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

		// Content classification for context breakdown.
		if rec.Message != nil && len(rec.Message.Content) > 0 {
			classifyClaudeContent(rec.Message.Role, rec.IsCompact || rec.Subtype == "compact_boundary", rec.Message.Content, res.buckets)
		}

		// Per-step usage extraction.
		if rec.Message != nil && rec.Message.Usage != nil {
			u := rec.Message.Usage
			ctxUsed := u.InputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens
			if ctxUsed+u.OutputTokens > 0 {
				model := firstNonEmpty(rec.Message.Model, fallbackModel)
				cost := rec.CostUSD
				if cost <= 0 {
					cost = estimateCostUSD(model, int64(u.InputTokens), int64(u.OutputTokens), int64(u.CacheReadInputTokens), int64(u.CacheCreationInputTokens))
				}
				var durMs int64
				var tps float64
				if !ts.IsZero() && !prevTS.IsZero() && ts.After(prevTS) {
					d := ts.Sub(prevTS)
					if d > 50*time.Millisecond && d < 10*time.Minute {
						durMs = d.Milliseconds()
						if u.OutputTokens > 0 {
							tps = float64(u.OutputTokens) / d.Seconds()
						}
					}
				}
				step := StepRecord{
					Model:        model,
					ShortModel:   formatShortModel(model),
					TokensPerSec: tps,
					DurationMs:   durMs,
					ContextUsed:  ctxUsed,
					InputTokens:  u.InputTokens,
					CachedTokens: u.CacheReadInputTokens,
					OutputTokens: u.OutputTokens,
					CachePct:     calcPct(u.CacheReadInputTokens, ctxUsed),
					CostUSD:      cost,
					IsCompact:    rec.IsCompact,
				}
				dedup := firstNonEmpty(rec.Message.ID, rec.RequestID)
				if dedup != "" {
					if idx, exists := seenMsg[dedup]; exists {
						step.StepNumber = res.steps[idx].StepNumber
						res.steps[idx] = step
					} else {
						step.StepNumber = len(res.steps) + 1
						seenMsg[dedup] = len(res.steps)
						res.steps = append(res.steps, step)
					}
				} else {
					step.StepNumber = len(res.steps) + 1
					res.steps = append(res.steps, step)
				}
				if ctxUsed > 0 {
					res.usedTok = ctxUsed
				}
				if res.limitTok == 0 {
					res.limitTok = defaultContextWindow("claude", model)
				}
			}
		}
		if !ts.IsZero() {
			prevTS = ts
		}
	}

	// Scan Claude subagent transcripts if present under <dir>/<sessionID>/subagents/*.jsonl
	subDir := filepath.Join(filepath.Dir(path), strings.TrimSuffix(filepath.Base(path), ".jsonl"), "subagents")
	if entries, err := os.ReadDir(subDir); err == nil {
		idx := 0
		for _, de := range entries {
			if de.IsDir() || !strings.HasSuffix(de.Name(), ".jsonl") {
				continue
			}
			idx++
			subParsed := parseClaudeSubagentLight(filepath.Join(subDir, de.Name()), fallbackModel)
			subLim := subParsed.limitTok
			if subLim <= 0 {
				subLim = defaultContextWindow("claude", fallbackModel)
			}
			res.subagents = append(res.subagents, AgentContextReport{
				ID:            strings.TrimSuffix(de.Name(), ".jsonl"),
				ShortLabel:    fmt.Sprintf("子%d", idx),
				RoleBadge:     fmt.Sprintf("子代理 %d", idx),
				Status:        "done",
				UsedTokens:    subParsed.usedTok,
				LimitTokens:   subLim,
				Percent:       calcPct(subParsed.usedTok, subLim),
				Buckets:       finalizeBuckets(subParsed.buckets),
				SourceQuality: "Claude 子代理日志",
			})
			if idx >= 16 {
				break
			}
		}
	}

	enrichLocalInjectedChannels(res.details, worktree, home)
	return res
}

func parseClaudeSubagentLight(path, fallbackModel string) parsedSessionLog {
	res := parsedSessionLog{provider: "claude", buckets: make(map[BucketKey]int)}
	f, err := os.Open(path)
	if err != nil {
		return res
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 16*1024), maxJSONLLineBytes)
	for sc.Scan() {
		var rec struct {
			Message *struct {
				Role    string          `json:"role"`
				Model   string          `json:"model"`
				Content json.RawMessage `json:"content"`
				Usage   *struct {
					InputTokens              int `json:"input_tokens"`
					CacheReadInputTokens     int `json:"cache_read_input_tokens"`
					CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
				} `json:"usage"`
			} `json:"message"`
		}
		if json.Unmarshal(sc.Bytes(), &rec) != nil || rec.Message == nil {
			continue
		}
		if len(rec.Message.Content) > 0 {
			classifyClaudeContent(rec.Message.Role, false, rec.Message.Content, res.buckets)
		}
		if rec.Message.Usage != nil {
			ctx := rec.Message.Usage.InputTokens + rec.Message.Usage.CacheReadInputTokens + rec.Message.Usage.CacheCreationInputTokens
			if ctx > 0 {
				res.usedTok = ctx
			}
			if res.limitTok == 0 {
				res.limitTok = defaultContextWindow("claude", firstNonEmpty(rec.Message.Model, fallbackModel))
			}
		}
	}
	return res
}

func classifyClaudeContent(role string, isCompact bool, raw json.RawMessage, buckets map[BucketKey]int) {
	if isCompact {
		buckets[BucketCheckpoint] += estimateUTF8Tokens(string(raw))
		return
	}
	var str string
	if json.Unmarshal(raw, &str) == nil {
		tok := estimateUTF8Tokens(str)
		if role == "user" {
			buckets[BucketUserMessages] += tok
		} else {
			buckets[BucketAssistant] += tok
		}
		return
	}
	var blocks []struct {
		Type    string          `json:"type"`
		Name    string          `json:"name"`
		Text    string          `json:"text"`
		Content json.RawMessage `json:"content"`
		Input   json.RawMessage `json:"input"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return
	}
	for _, b := range blocks {
		switch b.Type {
		case "tool_result":
			tok := estimateUTF8Tokens(string(b.Content))
			if strings.Contains(string(b.Content), "agentId") || strings.Contains(string(b.Content), "subagent") {
				buckets[BucketSubagent] += tok
			} else {
				buckets[BucketToolResults] += tok
			}
		case "tool_use":
			tok := estimateUTF8Tokens(string(b.Input)) + estimateUTF8Tokens(b.Name)
			buckets[BucketAssistant] += tok
		case "thinking", "text":
			tok := estimateUTF8Tokens(b.Text)
			if role == "user" {
				buckets[BucketUserMessages] += tok
			} else {
				buckets[BucketAssistant] += tok
			}
		}
	}
}

// ---------------------------------------------------------------------------
// Tier 3: Codex session JSONL
// ---------------------------------------------------------------------------

func (a *SessionAnalyzer) loadCodexSession(sessionID, fallbackModel string) *parsedSessionLog {
	foundPath := sessionlog.FindCodexSession(context.Background(), a.home, sessionID, maxLogScanFiles, a.paths)
	if foundPath == "" {
		return nil
	}
	info, err := os.Stat(foundPath)
	if err != nil || info.IsDir() || info.Size() <= 0 || info.Size() > maxLogFileBytes {
		return nil
	}
	if cached, ok := a.getCached(foundPath, info); ok {
		return &cached
	}
	parsed := parseCodexSessionJSONL(foundPath, fallbackModel, a.home)
	parsed.modTime = info.ModTime()
	parsed.size = info.Size()
	a.putCached(foundPath, parsed)
	return &parsed
}

func parseCodexSessionJSONL(path, fallbackModel, home string) parsedSessionLog {
	res := parsedSessionLog{
		provider: "codex",
		quality:  "Codex 会话日志 + 估算",
		buckets:  make(map[BucketKey]int),
		details:  make(map[BucketKey][]string),
	}
	f, err := os.Open(path)
	if err != nil {
		return res
	}
	defer f.Close()

	currentModel := firstNonEmpty(fallbackModel, "gpt-5-codex")
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 32*1024), maxJSONLLineBytes)
	var prevTS time.Time

	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rec struct {
			Timestamp string `json:"timestamp"`
			Type      string `json:"type"`
			Payload   struct {
				Type    string          `json:"type"`
				Role    string          `json:"role"`
				Model   string          `json:"model"`
				Content json.RawMessage `json:"content"`
				Output  string          `json:"output"`
				Info    *struct {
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
		if rec.Payload.Model != "" {
			currentModel = rec.Payload.Model
		}
		switch rec.Payload.Type {
		case "function_call_output", "custom_tool_call_output":
			res.buckets[BucketToolResults] += estimateUTF8Tokens(rec.Payload.Output)
		case "message":
			tok := estimateUTF8Tokens(string(rec.Payload.Content))
			switch rec.Payload.Role {
			case "user":
				res.buckets[BucketUserMessages] += tok
			case "developer", "system":
				res.buckets[BucketSystemPrompt] += tok
			default:
				res.buckets[BucketAssistant] += tok
			}
		}

		if rec.Payload.Info != nil && rec.Payload.Info.LastTokenUsage != nil {
			u := rec.Payload.Info.LastTokenUsage
			if rec.Payload.Info.ModelContextWindow > 0 {
				res.limitTok = rec.Payload.Info.ModelContextWindow
			}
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
					if d > 50*time.Millisecond && d < 10*time.Minute {
						durMs = d.Milliseconds()
						if outTotal > 0 {
							tps = float64(outTotal) / d.Seconds()
						}
					}
				}
				cost := estimateCostUSD(currentModel, int64(uncached), int64(outTotal), int64(u.CachedInputTokens), int64(u.CacheWriteInputTokens))
				res.steps = append(res.steps, StepRecord{
					StepNumber:     len(res.steps) + 1,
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
				})
				if ctxUsed > 0 {
					res.usedTok = ctxUsed
				}
			}
		}
		if !ts.IsZero() {
			prevTS = ts
		}
	}
	if res.limitTok == 0 {
		res.limitTok = defaultContextWindow("codex", currentModel)
	}
	enrichLocalInjectedChannels(res.details, "", home)
	return res
}

func extractNestedMap(m map[string]any, keys ...string) map[string]any {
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

func extractUsageMap(m map[string]any) map[string]any {
	for _, k := range []string{"usageMetadata", "usage_metadata", "tokenUsage", "usage"} {
		if sub, ok := m[k].(map[string]any); ok {
			return sub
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
		if v, ok := m[k]; ok {
			switch x := v.(type) {
			case float64:
				return int(x)
			case int:
				return x
			case int64:
				return int(x)
			}
		}
	}
	return 0
}

func floatField(m map[string]any, keys ...string) float64 {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			switch x := v.(type) {
			case float64:
				return x
			case int:
				return float64(x)
			}
		}
	}
	return 0
}

func extractTextPayload(m map[string]any) string {
	for _, k := range []string{"text", "content", "output", "prompt", "message"} {
		switch x := m[k].(type) {
		case string:
			if x != "" {
				return x
			}
		}
	}
	return ""
}

func findSubagentConvID(m map[string]any) string {
	if cid := strField(m, "conversationId", "conversation_id"); cid != "" {
		return cid
	}
	for _, v := range m {
		if sub, ok := v.(map[string]any); ok {
			if cid := findSubagentConvID(sub); cid != "" {
				return cid
			}
		}
	}
	return ""
}
