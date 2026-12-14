package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

const (
	maxLogScanFiles   = 1500
	maxLogFileBytes   = 32 << 20
	maxJSONLLineBytes = 4 << 20
)

// BucketKey identifies one of the 10 canonical context window categories.
type BucketKey string

const (
	BucketAssistant    BucketKey = "assistant"
	BucketToolResults  BucketKey = "tool_results"
	BucketSubagent     BucketKey = "subagent"
	BucketCheckpoint   BucketKey = "checkpoint"
	BucketSystemTools  BucketKey = "system_tools"
	BucketSystemPrompt BucketKey = "system_prompt"
	BucketMCPTools     BucketKey = "mcp_tools"
	BucketSkills       BucketKey = "skills"
	BucketUserMessages BucketKey = "user_messages"
	BucketUserRules    BucketKey = "user_rules"
)

type bucketMeta struct {
	Key        BucketKey
	LabelZH    string
	LabelEN    string
	Color      string
	HasChannel bool // Whether this category shows dotted hover details when details exist
}

var canonicalBuckets = []bucketMeta{
	{Key: BucketAssistant, LabelZH: "模型回复", LabelEN: "Model Replies", Color: "#7B93C9"},
	{Key: BucketToolResults, LabelZH: "工具结果", LabelEN: "Tool Results", Color: "#2DD4BF"},
	{Key: BucketSubagent, LabelZH: "子代理通知", LabelEN: "Subagent Notices", Color: "#C084FC"},
	{Key: BucketCheckpoint, LabelZH: "压缩摘要", LabelEN: "Compact Summary", Color: "#FACC15"},
	{Key: BucketSystemTools, LabelZH: "系统工具", LabelEN: "System Tools", Color: "#FB923C", HasChannel: true},
	{Key: BucketSystemPrompt, LabelZH: "系统提示词", LabelEN: "System Prompt", Color: "#94A3B8", HasChannel: true},
	{Key: BucketMCPTools, LabelZH: "MCP 工具", LabelEN: "MCP Tools", Color: "#F472B6", HasChannel: true},
	{Key: BucketSkills, LabelZH: "Skill", LabelEN: "Skills", Color: "#34D399", HasChannel: true},
	{Key: BucketUserMessages, LabelZH: "用户消息", LabelEN: "User Messages", Color: "#A78BFA"},
	{Key: BucketUserRules, LabelZH: "用户规则", LabelEN: "User Rules", Color: "#F87171", HasChannel: true},
}

// ContextBucket is one rendered row/segment in the context window breakdown.
type ContextBucket struct {
	Key        BucketKey `json:"key"`
	LabelZH    string    `json:"label_zh"`
	LabelEN    string    `json:"label_en"`
	Color      string    `json:"color"`
	Tokens     int       `json:"tokens"`
	HasChannel bool      `json:"has_channel"`
	Details    []string  `json:"details,omitempty"`
}

// AgentContextReport holds context composition for either the main agent or one subagent.
type AgentContextReport struct {
	ID            string          `json:"id"` // "main" or "sub-1", ...
	ShortLabel    string          `json:"short_label"`
	RoleBadge     string          `json:"role_badge"`
	Status        string          `json:"status"`
	UsedTokens    int             `json:"used_tokens"`
	LimitTokens   int             `json:"limit_tokens"`
	Percent       float64         `json:"percent"`
	Buckets       []ContextBucket `json:"buckets"`
	SourceQuality string          `json:"source_quality"`
}

// StepRecord is one row in the per-step token & latency table ("调用明细").
type StepRecord struct {
	StepNumber     int     `json:"step_number"`
	Model          string  `json:"model"`
	ShortModel     string  `json:"short_model"`
	TokensPerSec   float64 `json:"tokens_per_sec"`
	TTFTMs         int64   `json:"ttft_ms"`
	DurationMs     int64   `json:"duration_ms"`
	ContextUsed    int     `json:"context_used"`
	InputTokens    int     `json:"input_tokens"`
	CachedTokens   int     `json:"cached_tokens"`
	ThinkingTokens int     `json:"thinking_tokens"`
	OutputTokens   int     `json:"output_tokens"`
	CachePct       float64 `json:"cache_pct"`
	CostUSD        float64 `json:"cost_usd"`
	IsCompact      bool    `json:"is_compact,omitempty"`
}

// SessionSummary aggregates totals across all recorded steps in the active thread.
type SessionSummary struct {
	StepCount       int     `json:"step_count"`
	AvgTPS          float64 `json:"avg_tps"`
	AvgTTFTMs       int64   `json:"avg_ttft_ms"`
	TotalInput      int     `json:"total_input"`
	TotalCached     int     `json:"total_cached"`
	TotalThinking   int     `json:"total_thinking"`
	TotalOutput     int     `json:"total_output"`
	PeakContext     int     `json:"peak_context"`
	CacheHitPct     float64 `json:"cache_hit_pct"`
	TotalCostUSD    float64 `json:"total_cost_usd"`
	CacheSavingsUSD float64 `json:"cache_savings_usd"`
}

// SessionReport is the complete context window + per-step report for the active thread.
type SessionReport struct {
	HasSession     bool                 `json:"has_session"`
	ThreadID       string               `json:"thread_id"`
	Title          string               `json:"title"`
	Provider       string               `json:"provider"`
	Model          string               `json:"model"`
	Status         string               `json:"status"`
	RunningThreads int                  `json:"running_threads"`
	RunningSubs    int                  `json:"running_subs"`
	Agents         []AgentContextReport `json:"agents"`
	Steps          []StepRecord         `json:"steps"`
	Summary        SessionSummary       `json:"summary"`
	LatestTPS      float64              `json:"latest_tps"`
	LatestTTFTMs   int64                `json:"latest_ttft_ms"`
	UpdatedAt      time.Time            `json:"updated_at"`
}

type parsedSessionLog struct {
	modTime   time.Time
	size      int64
	provider  string
	quality   string
	usedTok   int
	limitTok  int
	buckets   map[BucketKey]int
	details   map[BucketKey][]string
	steps     []StepRecord
	subagents []AgentContextReport
}

type SessionAnalyzer struct {
	home  string
	mu    sync.Mutex
	cache map[string]parsedSessionLog
}

func newSessionAnalyzer(home string) *SessionAnalyzer {
	return &SessionAnalyzer{
		home:  home,
		cache: make(map[string]parsedSessionLog),
	}
}

// Analyze merges host SessionSnapshot data with local provider trajectory/JSONL logs
// (Antigravity, Claude Code, Codex) to produce both 10-category context breakdown and
// per-step token/speed/TTFT/cache/cost records.
func (a *SessionAnalyzer) Analyze(snap *sidecar.SessionSnapshot) SessionReport {
	rep := SessionReport{UpdatedAt: time.Now()}
	if snap == nil || (strings.TrimSpace(snap.ThreadID) == "" && len(snap.Steps) == 0 && snap.ContextUsed == 0) {
		if snap != nil {
			rep.RunningThreads = snap.RunningThreads
		}
		return rep
	}

	rep.HasSession = true
	rep.ThreadID = snap.ThreadID
	rep.Title = strings.TrimSpace(snap.Title)
	if rep.Title == "" {
		rep.Title = "当前会话"
	}
	rep.Provider = strings.ToLower(strings.TrimSpace(snap.Provider))
	rep.Model = firstNonEmpty(snap.ModelID, snap.ModelLabel)
	rep.Status = strings.ToLower(strings.TrimSpace(snap.Status))
	if rep.Status == "" {
		rep.Status = "ready"
	}
	rep.RunningThreads = snap.RunningThreads

	for _, sub := range snap.Subagents {
		if strings.EqualFold(sub.Status, "running") {
			rep.RunningSubs++
		}
	}

	// Attempt Tier 1–3 local provider log parsing when sessionID is known.
	var logData *parsedSessionLog
	if a != nil && a.home != "" && strings.TrimSpace(snap.SessionID) != "" {
		logData = a.loadProviderLog(rep.Provider, snap.SessionID, rep.Model, snap.WorktreePath)
	}

	// Build per-step records: prefer local log's rich per-API-call steps, enriched with
	// host-measured TTFT/TPS when missing; otherwise build directly from host Steps.
	hostSteps := buildHostSteps(snap)
	if logData != nil && len(logData.steps) > 0 {
		rep.Steps = mergeStepsWithHostTiming(logData.steps, hostSteps)
	} else {
		rep.Steps = hostSteps
	}

	// Compute aggregate summary & latest metrics.
	rep.Summary, rep.LatestTPS, rep.LatestTTFTMs = summarizeSteps(rep.Steps)

	// Determine effective main-agent context usage & limit.
	usedTok := snap.ContextUsed
	limitTok := snap.ContextWindow
	if logData != nil {
		if logData.usedTok > 0 && (usedTok == 0 || logData.usedTok > usedTok) {
			usedTok = logData.usedTok
		}
		if limitTok == 0 && logData.limitTok > 0 {
			limitTok = logData.limitTok
		}
	}
	if usedTok == 0 && len(rep.Steps) > 0 {
		usedTok = rep.Steps[len(rep.Steps)-1].ContextUsed
	}
	if limitTok <= 0 {
		limitTok = defaultContextWindow(rep.Provider, rep.Model)
	}

	// Build 10-category buckets for main agent.
	var bucketMap map[BucketKey]int
	var detailMap map[BucketKey][]string
	quality := "实时会话估算"
	if logData != nil && sumBucketMap(logData.buckets) > 0 {
		bucketMap = cloneBucketMap(logData.buckets)
		detailMap = cloneDetailsMap(logData.details)
		quality = logData.quality
		// Calibrate total to match latest observed ContextUsed when available.
		if usedTok > 0 {
			reconcileBucketsToTotal(bucketMap, detailMap, usedTok, snap.WorktreePath, a.home)
		} else {
			usedTok = sumBucketMap(bucketMap)
		}
	} else {
		bucketMap, detailMap = estimateBucketsFromHost(snap, usedTok, a.home)
		if usedTok == 0 {
			usedTok = sumBucketMap(bucketMap)
		}
		if snap.ContextUsed > 0 {
			quality = "实时会话用量 + 分项估算"
		}
	}

	mainPct := calcPct(usedTok, limitTok)
	mainAgent := AgentContextReport{
		ID:            "main",
		ShortLabel:    "主",
		RoleBadge:     "主代理",
		Status:        rep.Status,
		UsedTokens:    usedTok,
		LimitTokens:   limitTok,
		Percent:       mainPct,
		Buckets:       finalizeBuckets(bucketMap),
		SourceQuality: quality,
	}
	attachBucketDetails(mainAgent.Buckets, detailMap)
	rep.Agents = append(rep.Agents, mainAgent)

	// Append subagents: combine log-discovered subagents (exact tokens) with host subagents.
	seenSub := make(map[string]bool)
	subIdx := 0
	if logData != nil {
		for _, sub := range logData.subagents {
			subIdx++
			if sub.ID == "" {
				sub.ID = fmt.Sprintf("sub-%d", subIdx)
			}
			if sub.ShortLabel == "" {
				sub.ShortLabel = fmt.Sprintf("子%d", subIdx)
			}
			if sub.RoleBadge == "" {
				sub.RoleBadge = fmt.Sprintf("子代理 %d", subIdx)
			}
			if sub.LimitTokens <= 0 {
				sub.LimitTokens = limitTok
			}
			sub.Percent = calcPct(sub.UsedTokens, sub.LimitTokens)
			seenSub[sub.ID] = true
			if sub.Status == "running" {
				rep.RunningSubs++
			}
			rep.Agents = append(rep.Agents, sub)
		}
	}
	for _, hsub := range snap.Subagents {
		if seenSub[hsub.ID] {
			continue
		}
		subIdx++
		subUsed := hsub.ContextUsed
		if subUsed <= 0 && hsub.OutputBytes > 0 {
			subUsed = max(200, hsub.OutputBytes/3)
		}
		subLim := hsub.ContextWindow
		if subLim <= 0 {
			subLim = limitTok
		}
		sbMap := map[BucketKey]int{
			BucketAssistant:    subUsed * 45 / 100,
			BucketToolResults:  subUsed * 30 / 100,
			BucketSystemPrompt: subUsed * 12 / 100,
			BucketSystemTools:  subUsed * 8 / 100,
			BucketUserMessages: max(0, subUsed-(subUsed*45/100+subUsed*30/100+subUsed*12/100+subUsed*8/100)),
		}
		rep.Agents = append(rep.Agents, AgentContextReport{
			ID:            firstNonEmpty(hsub.ID, fmt.Sprintf("sub-%d", subIdx)),
			ShortLabel:    fmt.Sprintf("子%d", subIdx),
			RoleBadge:     truncateRunes(firstNonEmpty(hsub.Label, fmt.Sprintf("子代理 %d", subIdx)), 20),
			Status:        hsub.Status,
			UsedTokens:    subUsed,
			LimitTokens:   subLim,
			Percent:       calcPct(subUsed, subLim),
			Buckets:       finalizeBuckets(sbMap),
			SourceQuality: "宿主子代理摘要估算",
		})
	}

	return rep
}

func (a *SessionAnalyzer) loadProviderLog(provider, sessionID, fallbackModel, worktree string) *parsedSessionLog {
	switch provider {
	case "antigravity":
		return a.loadAntigravitySession(sessionID, fallbackModel)
	case "claude":
		return a.loadClaudeSession(sessionID, fallbackModel, worktree)
	case "codex":
		return a.loadCodexSession(sessionID, fallbackModel)
	default:
		return nil
	}
}

// ---------------------------------------------------------------------------
// Tier 1: Antigravity local transcript / trajectory logs
// ---------------------------------------------------------------------------

func (a *SessionAnalyzer) loadAntigravitySession(sessionID, fallbackModel string) *parsedSessionLog {
	candidates := []string{
		filepath.Join(a.home, ".gemini", "antigravity-cli", "brain", sessionID, ".system_generated", "logs", "transcript_full.jsonl"),
		filepath.Join(a.home, ".gemini", "antigravity-cli", "brain", sessionID, ".system_generated", "logs", "transcript.jsonl"),
		filepath.Join(a.home, ".gemini", "antigravity", "brain", sessionID, ".system_generated", "logs", "transcript_full.jsonl"),
		filepath.Join(a.home, ".gemini", "antigravity", "brain", sessionID, ".system_generated", "logs", "transcript.jsonl"),
	}
	for _, p := range candidates {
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

// ---------------------------------------------------------------------------
// Tier 2: Claude Code session JSONL + subagents/*.jsonl
// ---------------------------------------------------------------------------

func (a *SessionAnalyzer) loadClaudeSession(sessionID, fallbackModel, worktree string) *parsedSessionLog {
	root := filepath.Join(a.home, ".claude", "projects")
	targetName := sessionID + ".jsonl"
	var foundPath string
	scanned := 0
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		scanned++
		if scanned > maxLogScanFiles {
			return filepath.SkipAll
		}
		if d.Name() == targetName {
			foundPath = p
			return filepath.SkipAll
		}
		return nil
	})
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
	root := filepath.Join(a.home, ".codex", "sessions")
	var foundPath string
	scanned := 0
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		scanned++
		if scanned > maxLogScanFiles {
			return filepath.SkipAll
		}
		if strings.HasSuffix(d.Name(), ".jsonl") && strings.Contains(d.Name(), sessionID) {
			foundPath = p
			return filepath.SkipAll
		}
		return nil
	})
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

// ---------------------------------------------------------------------------
// Tier 4: Universal Host Snapshot Fallback & Calibration
// ---------------------------------------------------------------------------

func buildHostSteps(snap *sidecar.SessionSnapshot) []StepRecord {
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
		if ctxUsed <= 0 && st.OutputTokens <= 0 && st.TotalTokens <= 0 && st.CostUSD <= 0 {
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
		out = append(out, StepRecord{
			StepNumber:     len(out) + 1,
			Model:          model,
			ShortModel:     formatShortModel(model),
			TokensPerSec:   tps,
			TTFTMs:         st.TTFTMs,
			DurationMs:     st.DurationMs,
			ContextUsed:    ctxUsed,
			InputTokens:    st.InputTokens,
			CachedTokens:   st.CachedTokens,
			ThinkingTokens: st.ThinkingTokens,
			OutputTokens:   st.OutputTokens,
			CachePct:       calcPct(st.CachedTokens, ctxUsed),
			CostUSD:        cost,
			IsCompact:      st.IsCompact,
		})
	}
	return out
}

func mergeStepsWithHostTiming(logSteps, hostSteps []StepRecord) []StepRecord {
	merged := make([]StepRecord, len(logSteps))
	copy(merged, logSteps)
	// Align tail host measurements (TTFT / TPS) onto matching recent log steps when missing.
	hi := len(hostSteps) - 1
	for li := len(merged) - 1; li >= 0 && hi >= 0; li-- {
		if merged[li].TTFTMs == 0 && hostSteps[hi].TTFTMs > 0 {
			merged[li].TTFTMs = hostSteps[hi].TTFTMs
		}
		if merged[li].TokensPerSec <= 0 && hostSteps[hi].TokensPerSec > 0 {
			merged[li].TokensPerSec = hostSteps[hi].TokensPerSec
		}
		hi--
	}
	return merged
}

func summarizeSteps(steps []StepRecord) (SessionSummary, float64, int64) {
	var sum SessionSummary
	sum.StepCount = len(steps)
	var tpsSum float64
	var tpsCount int
	var ttftSum int64
	var ttftCount int
	var totalCtx int
	var latestTPS float64
	var latestTTFT int64

	for _, st := range steps {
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
			tpsCount++
			latestTPS = st.TokensPerSec
		}
		if !st.IsCompact && st.TTFTMs > 0 {
			ttftSum += st.TTFTMs
			ttftCount++
			latestTTFT = st.TTFTMs
		}
	}
	if tpsCount > 0 {
		sum.AvgTPS = tpsSum / float64(tpsCount)
	}
	if ttftCount > 0 {
		sum.AvgTTFTMs = ttftSum / int64(ttftCount)
	}
	if totalCtx > 0 {
		sum.CacheHitPct = calcPct(sum.TotalCached, totalCtx)
	}
	return sum, latestTPS, latestTTFT
}

func estimateBucketsFromHost(snap *sidecar.SessionSnapshot, targetTotal int, home string) (map[BucketKey]int, map[BucketKey][]string) {
	buckets := make(map[BucketKey]int)
	details := make(map[BucketKey][]string)
	mcpToolsSeen := 0
	sysToolsSeen := 0

	for _, st := range snap.Steps {
		if st.IsCompact {
			buckets[BucketCheckpoint] += max(200, st.TextBytes/3)
			continue
		}
		if st.Role == "user" {
			buckets[BucketUserMessages] += max(0, st.TextBytes/3)
			continue
		}
		outEst := st.OutputTokens + st.ThinkingTokens
		if outEst <= 0 {
			outEst = (st.TextBytes + st.ThinkingBytes) / 3
		}
		buckets[BucketAssistant] += outEst
		buckets[BucketToolResults] += st.ToolBytes / 3
		buckets[BucketSubagent] += st.SubagentBytes / 3
		mcpToolsSeen += st.MCPToolCount
		sysToolsSeen += max(0, st.ToolCount-st.MCPToolCount)
	}

	if mcpToolsSeen > 0 {
		appendDetail(details, BucketMCPTools, fmt.Sprintf("会话已调用 MCP 工具 %d 次", mcpToolsSeen))
	}
	if sysToolsSeen > 0 {
		appendDetail(details, BucketSystemTools, fmt.Sprintf("会话已调用内置工具 %d 次", sysToolsSeen))
	}
	enrichLocalInjectedChannels(details, snap.WorktreePath, home)

	if targetTotal > 0 {
		reconcileBucketsToTotal(buckets, details, targetTotal, snap.WorktreePath, home)
	}
	return buckets, details
}

func reconcileBucketsToTotal(buckets map[BucketKey]int, details map[BucketKey][]string, targetTotal int, worktree, home string) {
	if targetTotal <= 0 {
		return
	}
	chatSum := buckets[BucketAssistant] + buckets[BucketToolResults] + buckets[BucketSubagent] +
		buckets[BucketCheckpoint] + buckets[BucketUserMessages]
	sysSum := buckets[BucketSystemTools] + buckets[BucketSystemPrompt] + buckets[BucketMCPTools] +
		buckets[BucketSkills] + buckets[BucketUserRules]

	totalNow := chatSum + sysSum
	if totalNow == 0 {
		buckets[BucketSystemPrompt] = targetTotal * 40 / 100
		buckets[BucketSystemTools] = targetTotal * 35 / 100
		buckets[BucketMCPTools] = targetTotal * 10 / 100
		buckets[BucketSkills] = targetTotal * 10 / 100
		buckets[BucketUserRules] = max(0, targetTotal-(buckets[BucketSystemPrompt]+buckets[BucketSystemTools]+buckets[BucketMCPTools]+buckets[BucketSkills]))
		return
	}

	if sysSum == 0 && targetTotal > chatSum {
		// Distribute baseline system overhead across the 5 system/injected channels.
		residual := targetTotal - chatSum
		ruleHint := estimateRulesFileTokens(worktree, home)
		if ruleHint > residual*20/100 {
			ruleHint = residual * 20 / 100
		}
		if ruleHint == 0 && residual > 1000 {
			ruleHint = residual * 8 / 100
		}
		rem := residual - ruleHint
		buckets[BucketUserRules] = ruleHint
		buckets[BucketSystemTools] = rem * 36 / 100
		buckets[BucketSystemPrompt] = rem * 30 / 100
		buckets[BucketMCPTools] = rem * 18 / 100
		buckets[BucketSkills] = max(0, rem-(buckets[BucketSystemTools]+buckets[BucketSystemPrompt]+buckets[BucketMCPTools]))
		return
	}

	// Scale proportionally if current sum drifts from authoritative targetTotal.
	if totalNow > 0 && math.Abs(float64(totalNow-targetTotal))/float64(targetTotal) > 0.04 {
		ratio := float64(targetTotal) / float64(totalNow)
		allocated := 0
		var maxKey BucketKey
		maxVal := -1
		for _, meta := range canonicalBuckets {
			v := int(math.Round(float64(buckets[meta.Key]) * ratio))
			buckets[meta.Key] = v
			allocated += v
			if v > maxVal {
				maxVal = v
				maxKey = meta.Key
			}
		}
		if diff := targetTotal - allocated; diff != 0 && maxKey != "" {
			buckets[maxKey] = max(0, buckets[maxKey]+diff)
		}
	}
}

func finalizeBuckets(m map[BucketKey]int) []ContextBucket {
	out := make([]ContextBucket, 0, len(canonicalBuckets))
	for _, meta := range canonicalBuckets {
		out = append(out, ContextBucket{
			Key:        meta.Key,
			LabelZH:    meta.LabelZH,
			LabelEN:    meta.LabelEN,
			Color:      meta.Color,
			Tokens:     max(0, m[meta.Key]),
			HasChannel: meta.HasChannel,
		})
	}
	// Sort descending by tokens (matching Antigravity's visual order), keeping canonical tie-break.
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Tokens > out[j].Tokens
	})
	return out
}

func attachBucketDetails(buckets []ContextBucket, details map[BucketKey][]string) {
	for i := range buckets {
		if d := details[buckets[i].Key]; len(d) > 0 {
			buckets[i].Details = d
		}
	}
}

func estimateRulesFileTokens(worktree, home string) int {
	total := 0
	checkFiles := []string{}
	if strings.TrimSpace(worktree) != "" {
		checkFiles = append(checkFiles,
			filepath.Join(worktree, "AGENTS.md"),
			filepath.Join(worktree, "CLAUDE.md"),
			filepath.Join(worktree, "GEMINI.md"),
		)
	}
	if strings.TrimSpace(home) != "" {
		checkFiles = append(checkFiles,
			filepath.Join(home, ".claude", "CLAUDE.md"),
			filepath.Join(home, ".gemini", "GEMINI.md"),
		)
	}
	for _, p := range checkFiles {
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Size() > 0 && st.Size() < 256*1024 {
			total += int(st.Size()) / 3
		}
	}
	return total
}

func enrichLocalInjectedChannels(details map[BucketKey][]string, worktree, home string) {
	if len(details[BucketUserRules]) == 0 {
		candidates := []string{}
		if worktree != "" {
			candidates = append(candidates,
				filepath.Join(worktree, "AGENTS.md"),
				filepath.Join(worktree, "CLAUDE.md"),
				filepath.Join(worktree, "GEMINI.md"),
			)
		}
		if home != "" {
			candidates = append(candidates, filepath.Join(home, ".claude", "CLAUDE.md"))
		}
		for _, p := range candidates {
			if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Size() > 0 {
				appendDetail(details, BucketUserRules, fmt.Sprintf("%s (~%s)", filepath.Base(p), formatCompactTokens(int(st.Size()/3))))
			}
		}
	}
	if len(details[BucketSkills]) == 0 && home != "" {
		if entries, err := os.ReadDir(filepath.Join(home, ".agents", "skills")); err == nil {
			for _, de := range entries {
				if de.IsDir() && len(details[BucketSkills]) < 8 {
					appendDetail(details, BucketSkills, de.Name())
				}
			}
		}
	}
}

func (a *SessionAnalyzer) getCached(path string, info os.FileInfo) (parsedSessionLog, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	c, ok := a.cache[path]
	if ok && c.size == info.Size() && c.modTime.Equal(info.ModTime()) {
		return c, true
	}
	return parsedSessionLog{}, false
}

func (a *SessionAnalyzer) putCached(path string, val parsedSessionLog) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.cache) > 64 {
		a.cache = make(map[string]parsedSessionLog)
	}
	a.cache[path] = val
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func estimateUTF8Tokens(s string) int {
	n := len(strings.TrimSpace(s))
	if n == 0 {
		return 0
	}
	// Pragmatic CJK/Latin hybrid estimator (~3.2 bytes/token).
	return max(1, (n*10)/32)
}

func calcPct(used, limit int) float64 {
	if used <= 0 || limit <= 0 {
		return 0
	}
	pct := float64(used) * 100.0 / float64(limit)
	if pct > 100 {
		return 100
	}
	return pct
}

func sumBucketMap(m map[BucketKey]int) int {
	sum := 0
	for _, v := range m {
		if v > 0 {
			sum += v
		}
	}
	return sum
}

func cloneBucketMap(m map[BucketKey]int) map[BucketKey]int {
	out := make(map[BucketKey]int, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func cloneDetailsMap(m map[BucketKey][]string) map[BucketKey][]string {
	out := make(map[BucketKey][]string, len(m))
	for k, v := range m {
		cp := make([]string, len(v))
		copy(cp, v)
		out[k] = cp
	}
	return out
}

func appendDetail(details map[BucketKey][]string, key BucketKey, item string) {
	item = strings.TrimSpace(item)
	if item == "" || len(details[key]) >= 12 {
		return
	}
	for _, ex := range details[key] {
		if ex == item {
			return
		}
	}
	details[key] = append(details[key], item)
}

func collectChildDetails(children []any, details map[BucketKey][]string, key BucketKey) {
	for _, raw := range children {
		cm, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		name := strField(cm, "name", "title")
		tok := intField(cm, "tokens", "tokenCount", "count")
		if name != "" {
			if tok > 0 {
				appendDetail(details, key, fmt.Sprintf("%s (%s)", name, formatCompactTokens(tok)))
			} else {
				appendDetail(details, key, name)
			}
		}
	}
}

func isMCPToolName(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	return strings.HasPrefix(n, "mcp_") || strings.HasPrefix(n, "mcp-") ||
		n == "call_mcp_tool" || n == "list_mcp_resources" || n == "read_mcp_resource"
}

func classifySystemTextIntoBuckets(text string, buckets map[BucketKey]int, details map[BucketKey][]string) {
	lower := strings.ToLower(text)
	tok := estimateUTF8Tokens(text)
	switch {
	case strings.Contains(lower, "<skills>") || strings.Contains(lower, "available skills:"):
		buckets[BucketSkills] += tok
	case strings.Contains(lower, "<user_rules>") || strings.Contains(lower, "agents.md"):
		buckets[BucketUserRules] += tok
	case strings.Contains(lower, "<mcp_servers>") || strings.Contains(lower, "mcp_"):
		buckets[BucketMCPTools] += tok
	default:
		buckets[BucketSystemPrompt] += tok
	}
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

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes-1]) + "…"
}
