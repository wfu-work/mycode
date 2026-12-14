package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/wfu/mycode/sdk/plugin-go/sessionlog"
)

// Tier 2: Claude Code session JSONL + subagents/*.jsonl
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
	steps := sessionlog.ParseClaudeJSONLSteps(path, fallbackModel, "main", "主", func(line sessionlog.ClaudeLine) {
		if len(line.Content) > 0 {
			classifyClaudeContent(line.Role, line.IsCompact, line.Content, res.buckets)
		}
	})
	res.steps = steps
	for _, st := range steps {
		if st.ContextUsed > 0 {
			res.usedTok = st.ContextUsed
		}
		if res.limitTok == 0 && st.Model != "" {
			res.limitTok = defaultContextWindow("claude", st.Model)
		}
	}

	subDir := sessionlog.ClaudeSubagentsDir(path)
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
	steps := sessionlog.ParseClaudeJSONLSteps(path, fallbackModel, "subagent", "子", func(line sessionlog.ClaudeLine) {
		if len(line.Content) > 0 {
			classifyClaudeContent(line.Role, false, line.Content, res.buckets)
		}
	})
	for _, st := range steps {
		if st.ContextUsed > 0 {
			res.usedTok = st.ContextUsed
		}
		if res.limitTok == 0 {
			res.limitTok = defaultContextWindow("claude", firstNonEmpty(st.Model, fallbackModel))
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
			buckets[BucketAssistant] += estimateUTF8Tokens(string(b.Input)) + estimateUTF8Tokens(b.Name)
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

// Tier 3: Codex session JSONL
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
	steps, ctxWin, finalModel := sessionlog.ParseCodexJSONLSteps(path, fallbackModel, func(line sessionlog.CodexLine) {
		switch line.PayloadType {
		case "function_call_output", "custom_tool_call_output":
			res.buckets[BucketToolResults] += estimateUTF8Tokens(line.Output)
		case "message":
			tok := estimateUTF8Tokens(string(line.Content))
			switch line.Role {
			case "user":
				res.buckets[BucketUserMessages] += tok
			case "developer", "system":
				res.buckets[BucketSystemPrompt] += tok
			default:
				res.buckets[BucketAssistant] += tok
			}
		}
	})
	res.steps = steps
	for _, st := range steps {
		if st.ContextUsed > 0 {
			res.usedTok = st.ContextUsed
		}
	}
	res.limitTok = ctxWin
	if res.limitTok == 0 {
		res.limitTok = defaultContextWindow("codex", finalModel)
	}
	enrichLocalInjectedChannels(res.details, "", home)
	return res
}

func extractNestedMap(m map[string]any, keys ...string) map[string]any {
	return sessionlog.ExtractNestedMap(m, keys...)
}

func strField(m map[string]any, keys ...string) string { return sessionlog.StrField(m, keys...) }
func intField(m map[string]any, keys ...string) int    { return sessionlog.IntField(m, keys...) }

func extractTextPayload(m map[string]any) string {
	for _, k := range []string{"text", "content", "output", "prompt", "message"} {
		if s, ok := m[k].(string); ok && s != "" {
			return s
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
