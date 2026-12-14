package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/wfu/mycode/sdk/plugin-go/sessionlog"
)

// ---------------------------------------------------------------------------
// Tier 1: Antigravity local transcript / trajectory logs
// ---------------------------------------------------------------------------

func (a *SessionAnalyzer) loadAntigravitySession(sessionID, fallbackModel string) *parsedSessionLog {
	for _, p := range sessionlog.AntigravityTranscriptCandidates(a.home, sessionID) {
		info, err := os.Stat(p)
		if err != nil || info.IsDir() || info.Size() <= 0 || info.Size() > maxLogFileBytes {
			continue
		}
		if cached, ok := a.getCached(p, info); ok {
			return &cached
		}
		parsed := parseAntigravityTranscript(p, fallbackModel, a.home)
		parsed.modTime = info.ModTime()
		parsed.size = info.Size()
		a.putCached(p, parsed)
		return &parsed
	}
	return nil
}

func parseAntigravityTranscript(path, fallbackModel, home string) parsedSessionLog {
	res := parsedSessionLog{
		provider: "antigravity",
		quality:  "Antigravity 轨迹解析",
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
	stepNo := 0
	var subConvIDs []string
	seenSubID := make(map[string]bool)

	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var obj map[string]any
		if json.Unmarshal([]byte(line), &obj) != nil {
			continue
		}
		// 1. Check native tokenBreakdown structure (exact 10-category groups).
		if tb := extractNestedMap(obj, "chatStartMetadata", "contextWindowMetadata", "tokenBreakdown"); tb != nil {
			applyAntigravityTokenBreakdown(tb, res.buckets, res.details)
			res.quality = "Antigravity 原生精确拆解"
		} else if tb := extractNestedMap(obj, "contextWindowMetadata", "tokenBreakdown"); tb != nil {
			applyAntigravityTokenBreakdown(tb, res.buckets, res.details)
			res.quality = "Antigravity 原生精确拆解"
		} else if tb := extractNestedMap(obj, "tokenBreakdown"); tb != nil {
			applyAntigravityTokenBreakdown(tb, res.buckets, res.details)
			res.quality = "Antigravity 原生精确拆解"
		}

		// 2. Check usageMetadata / tokenUsage for per-step table.
		model := firstNonEmpty(strField(obj, "model"), strField(obj, "modelId"), fallbackModel)
		if um := extractUsageMap(obj); um != nil {
			inTok := intField(um, "promptTokenCount", "input_tokens", "inputTokens")
			outTok := intField(um, "candidatesTokenCount", "output_tokens", "outputTokens")
			cachedTok := intField(um, "cachedContentTokenCount", "cache_read_input_tokens", "cachedTokens")
			thinkTok := intField(um, "thoughtsTokenCount", "thinking_tokens", "thinkingTokens")
			ctxWin := intField(um, "contextWindow", "context_window", "maxContextTokens")
			if inTok+outTok+cachedTok+thinkTok > 0 {
				stepNo++
				ctxUsed := inTok
				if ctxUsed < cachedTok {
					ctxUsed = inTok + cachedTok
				}
				if ctxUsed > res.usedTok {
					res.usedTok = ctxUsed
				}
				if ctxWin > res.limitTok {
					res.limitTok = ctxWin
				}
				tps := floatField(obj, "tokensPerSec", "tokens_per_sec", "tps")
				ttftMs := int64(intField(obj, "ttftMs", "ttft_ms"))
				durMs := int64(intField(obj, "durationMs", "duration_ms"))
				cost := floatField(obj, "costUsd", "cost_usd")
				if cost <= 0 {
					uncached := max(0, ctxUsed-cachedTok)
					cost = estimateCostUSD(model, int64(uncached), int64(outTok+thinkTok), int64(cachedTok), 0)
				}
				res.steps = append(res.steps, StepRecord{
					StepNumber:     stepNo,
					Model:          model,
					ShortModel:     formatShortModel(model),
					TokensPerSec:   tps,
					TTFTMs:         ttftMs,
					DurationMs:     durMs,
					ContextUsed:    ctxUsed,
					InputTokens:    max(0, ctxUsed-cachedTok),
					CachedTokens:   cachedTok,
					ThinkingTokens: thinkTok,
					OutputTokens:   outTok,
					CachePct:       calcPct(cachedTok, ctxUsed),
					CostUSD:        cost,
				})
			}
		}

		// 3. Classify transcript messages/tool outputs when native tokenBreakdown is absent.
		role := strings.ToLower(firstNonEmpty(strField(obj, "role"), strField(obj, "type"), strField(obj, "kind")))
		text := extractTextPayload(obj)
		estTok := estimateUTF8Tokens(text)
		if estTok > 0 {
			switch {
			case strings.Contains(text, "<CONTEXT_SUMMARY>"):
				res.buckets[BucketCheckpoint] += estTok
			case strings.Contains(text, "<SYSTEM_MESSAGE>") || strings.Contains(role, "subagent"):
				res.buckets[BucketSubagent] += estTok
			case strings.Contains(role, "tool") || strings.Contains(role, "function"):
				res.buckets[BucketToolResults] += estTok
			case role == "user" || role == "human" || strings.Contains(role, "user_input"):
				res.buckets[BucketUserMessages] += estTok
			case role == "model" || role == "assistant" || strings.Contains(role, "planner"):
				res.buckets[BucketAssistant] += estTok
			case strings.Contains(role, "system"):
				classifySystemTextIntoBuckets(text, res.buckets, res.details)
			}
		}

		// Discover child subagent conversation IDs.
		if strings.Contains(line, "invoke_subagent") || strings.Contains(line, "conversationId") {
			if cid := findSubagentConvID(obj); cid != "" && !seenSubID[cid] {
				seenSubID[cid] = true
				subConvIDs = append(subConvIDs, cid)
			}
		}
	}

	// Load up to 16 child subagent transcripts (non-recursive).
	if len(subConvIDs) > 16 {
		subConvIDs = subConvIDs[:16]
	}
	baseBrain := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(path))))
	for idx, cid := range subConvIDs {
		subPath := filepath.Join(baseBrain, cid, ".system_generated", "logs", "transcript.jsonl")
		if info, err := os.Stat(subPath); err == nil && !info.IsDir() && info.Size() > 0 && info.Size() <= maxLogFileBytes {
			subParsed := parseAntigravitySubagentLight(subPath, fallbackModel)
			subLim := subParsed.limitTok
			if subLim <= 0 {
				subLim = res.limitTok
			}
			if subLim <= 0 {
				subLim = defaultContextWindow("antigravity", fallbackModel)
			}
			subUsed := subParsed.usedTok
			if subUsed <= 0 {
				subUsed = sumBucketMap(subParsed.buckets)
			}
			rep := AgentContextReport{
				ID:            cid,
				ShortLabel:    fmt.Sprintf("子%d", idx+1),
				RoleBadge:     fmt.Sprintf("子代理 %d", idx+1),
				Status:        "done",
				UsedTokens:    subUsed,
				LimitTokens:   subLim,
				Percent:       calcPct(subUsed, subLim),
				Buckets:       finalizeBuckets(subParsed.buckets),
				SourceQuality: "Antigravity 子代理轨迹",
			}
			res.subagents = append(res.subagents, rep)
		}
	}

	// Populate default Antigravity skills/rules details if channels had none.
	enrichLocalInjectedChannels(res.details, "", home)
	return res
}

func parseAntigravitySubagentLight(path, fallbackModel string) parsedSessionLog {
	res := parsedSessionLog{
		provider: "antigravity",
		buckets:  make(map[BucketKey]int),
		details:  make(map[BucketKey][]string),
	}
	f, err := os.Open(path)
	if err != nil {
		return res
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 16*1024), maxJSONLLineBytes)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var obj map[string]any
		if json.Unmarshal([]byte(line), &obj) != nil {
			continue
		}
		if tb := extractNestedMap(obj, "chatStartMetadata", "contextWindowMetadata", "tokenBreakdown"); tb != nil {
			applyAntigravityTokenBreakdown(tb, res.buckets, res.details)
		}
		if um := extractUsageMap(obj); um != nil {
			inTok := intField(um, "promptTokenCount", "input_tokens", "inputTokens")
			if inTok > res.usedTok {
				res.usedTok = inTok
			}
			if cw := intField(um, "contextWindow", "context_window"); cw > res.limitTok {
				res.limitTok = cw
			}
		}
		text := extractTextPayload(obj)
		role := strings.ToLower(firstNonEmpty(strField(obj, "role"), strField(obj, "type")))
		est := estimateUTF8Tokens(text)
		if est > 0 {
			switch {
			case strings.Contains(role, "tool"):
				res.buckets[BucketToolResults] += est
			case role == "user":
				res.buckets[BucketUserMessages] += est
			default:
				res.buckets[BucketAssistant] += est
			}
		}
	}
	if res.limitTok == 0 {
		res.limitTok = defaultContextWindow("antigravity", fallbackModel)
	}
	return res
}

func applyAntigravityTokenBreakdown(tb map[string]any, buckets map[BucketKey]int, details map[BucketKey][]string) {
	groups, ok := tb["groups"].([]any)
	if !ok || len(groups) == 0 {
		return
	}
	// Reset before applying latest authoritative snapshot.
	for k := range buckets {
		delete(buckets, k)
	}
	for _, rawG := range groups {
		g, ok := rawG.(map[string]any)
		if !ok {
			continue
		}
		gType := strings.ToUpper(strField(g, "type", "tokenType"))
		gName := strings.ToLower(strField(g, "name", "title"))
		toks := intField(g, "tokens", "tokenCount", "count")
		children, _ := g["children"].([]any)

		switch {
		case gType == "TOKEN_TYPE_SKILLS" || gName == "skills" || gName == "skill":
			buckets[BucketSkills] += toks
			collectChildDetails(children, details, BucketSkills)
		case gType == "TOKEN_TYPE_RULES" || gType == "TOKEN_TYPE_USER_RULES" || strings.Contains(gName, "rule"):
			buckets[BucketUserRules] += toks
			collectChildDetails(children, details, BucketUserRules)
		case gType == "TOKEN_TYPE_MCP_TOOLS" || strings.Contains(gName, "mcp"):
			buckets[BucketMCPTools] += toks
			collectChildDetails(children, details, BucketMCPTools)
		case gType == "TOKEN_TYPE_TOOLS" || gName == "tools":
			if len(children) > 0 {
				for _, rawC := range children {
					cm, ok := rawC.(map[string]any)
					if !ok {
						continue
					}
					cn := strField(cm, "name", "title")
					ct := intField(cm, "tokens", "tokenCount", "count")
					if isMCPToolName(cn) {
						buckets[BucketMCPTools] += ct
						appendDetail(details, BucketMCPTools, fmt.Sprintf("%s (%s)", cn, formatCompactTokens(ct)))
					} else {
						buckets[BucketSystemTools] += ct
						appendDetail(details, BucketSystemTools, fmt.Sprintf("%s (%s)", cn, formatCompactTokens(ct)))
					}
				}
			} else {
				buckets[BucketSystemTools] += toks
			}
		case gType == "TOKEN_TYPE_SYSTEM_PROMPT" || gName == "system prompt":
			buckets[BucketSystemPrompt] += toks
			collectChildDetails(children, details, BucketSystemPrompt)
		case gType == "TOKEN_TYPE_CHAT_MESSAGES" || strings.Contains(gName, "chat"):
			if len(children) > 0 {
				for _, rawC := range children {
					cm, ok := rawC.(map[string]any)
					if !ok {
						continue
					}
					cn := strings.ToUpper(strField(cm, "name", "type"))
					ct := intField(cm, "tokens", "tokenCount", "count")
					switch {
					case strings.Contains(cn, "CHECKPOINT") || strings.Contains(cn, "SUMMARY"):
						buckets[BucketCheckpoint] += ct
					case strings.Contains(cn, "PLANNER_RESPONSE") || strings.Contains(cn, "ASSISTANT") || strings.Contains(cn, "MODEL"):
						buckets[BucketAssistant] += ct
					case strings.Contains(cn, "SYSTEM_MESSAGE") || strings.Contains(cn, "SUBAGENT"):
						buckets[BucketSubagent] += ct
					case strings.Contains(cn, "USER_INPUT") || cn == "USER":
						buckets[BucketUserMessages] += ct
					default:
						buckets[BucketToolResults] += ct
					}
				}
			} else {
				buckets[BucketAssistant] += toks
			}
		default:
			buckets[BucketSystemPrompt] += toks
		}
	}
}
