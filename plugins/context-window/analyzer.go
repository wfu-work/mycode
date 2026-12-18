package main

import (
	"fmt"
	"math"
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
type StepRecord = sessionlog.StepRecord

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
	paths *sessionlog.PathCache
}

func newSessionAnalyzer(home string) *SessionAnalyzer {
	return &SessionAnalyzer{
		home:  home,
		cache: make(map[string]parsedSessionLog),
		paths: sessionlog.NewPathCache(),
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
		outTok := st.OutputTokens + st.ThinkingTokens
		tps := st.TokensPerSec
		var streamingMs int64
		var bufferedBurst bool
		if tps > sessionlog.MaxPlausibleStreamingTPS {
			tps = 0
			bufferedBurst = true
		} else if tps <= 0 && outTok > 0 {
			var genMs int64
			if st.TTFTMs > 0 && st.DurationMs > st.TTFTMs {
				genMs = st.DurationMs - st.TTFTMs
				streamingMs = genMs
			} else if st.DurationMs > 0 {
				genMs = st.DurationMs
			}
			if genMs > 0 {
				tps, bufferedBurst = sessionlog.ComputeStreamingTPS(outTok, genMs)
			}
		}
		out = append(out, StepRecord{
			StepNumber:     len(out) + 1,
			Model:          model,
			ShortModel:     formatShortModel(model),
			TokensPerSec:   tps,
			BufferedBurst:  bufferedBurst,
			TTFTMs:         st.TTFTMs,
			StreamingMs:    streamingMs,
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
		if !merged[li].BufferedBurst && merged[li].TokensPerSec <= 0 && hostSteps[hi].TokensPerSec > 0 && hostSteps[hi].TokensPerSec <= sessionlog.MaxPlausibleStreamingTPS {
			merged[li].TokensPerSec = hostSteps[hi].TokensPerSec
		}
		hi--
	}
	return merged
}

func summarizeSteps(steps []StepRecord) (SessionSummary, float64, int64) {
	var sum SessionSummary
	sum.StepCount = len(steps)
	var tpsOutSum float64
	var tpsSecSum float64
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
		if !st.IsCompact && st.TokensPerSec > 0 && st.TokensPerSec <= sessionlog.MaxPlausibleStreamingTPS {
			out := st.ThinkingTokens + st.OutputTokens
			if out > 0 {
				tpsOutSum += float64(out)
				tpsSecSum += float64(out) / st.TokensPerSec
			} else if st.StreamingMs > 0 {
				sec := float64(st.StreamingMs) / 1000.0
				tpsOutSum += st.TokensPerSec * sec
				tpsSecSum += sec
			} else {
				tpsOutSum += st.TokensPerSec
				tpsSecSum += 1.0
			}
			latestTPS = st.TokensPerSec
		}
		if !st.IsCompact && st.TTFTMs > 0 {
			ttftSum += st.TTFTMs
			ttftCount++
			latestTTFT = st.TTFTMs
		}
	}
	if tpsSecSum > 0 {
		sum.AvgTPS = tpsOutSum / tpsSecSum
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
