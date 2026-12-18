package main

import (
	"context"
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
	maxLogScanFiles = sessionlog.DefaultMaxScanFiles
	maxLogFileBytes = 64 << 20
)

// StepRecord is one row in the per-step token & latency table ("调用明细").
type StepRecord = sessionlog.StepRecord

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
	StepCount          int                `json:"step_count"`
	MainStepCount      int                `json:"main_step_count"`
	SubStepCount       int                `json:"sub_step_count"`
	SlowTTFTCount      int                `json:"slow_ttft_count"`
	LowCacheCount      int                `json:"low_cache_count"`
	CompactCount       int                `json:"compact_count"`
	ValidTPSStepCount  int                `json:"valid_tps_step_count,omitempty"`
	BufferedBurstCount int                `json:"buffered_burst_count,omitempty"`
	AvgTPS             float64            `json:"avg_tps"`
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
		hasSub := hasHostSubSteps(snap)
		rep.Steps = mergeLogStepsWithHost(logSteps, hostSteps, snap.Steps, hasSub)
		if hasSub {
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
	return cachedStepLog{
		key:     ent.key,
		quality: ent.quality,
		steps:   append([]StepRecord(nil), ent.steps...),
	}, true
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

// Tier 1: Antigravity SQLite conversations/<id>.db + transcript.jsonl fallback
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
	for _, p := range sessionlog.AntigravityTranscriptCandidates(c.home, sessionID) {
		info, err := os.Stat(p)
		if err != nil || info.IsDir() || info.Size() <= 0 || info.Size() > maxLogFileBytes {
			continue
		}
		key := dbCacheKey{ModTime: info.ModTime(), Size: info.Size()}
		if cached, hit := c.getCached(p, key); hit {
			return cached.steps, cached.quality
		}
		steps, _, _ := sessionlog.ParseAntigravityTranscriptSteps(p, fallbackModel, nil)
		if len(steps) > 0 {
			q := "Antigravity 轨迹日志解析"
			c.putCached(p, cachedStepLog{key: key, quality: q, steps: steps})
			return steps, q
		}
	}
	return nil, ""
}

// Tier 2: Claude Code session JSONL + subagents/*.jsonl
func (c *StepCollector) loadClaudeSteps(sessionID, fallbackModel string) ([]StepRecord, string) {
	foundPath := sessionlog.FindClaudeSession(context.Background(), c.home, sessionID, maxLogScanFiles, c.paths)
	if foundPath == "" {
		return nil, ""
	}
	info, err := os.Stat(foundPath)
	if err != nil || info.IsDir() || info.Size() <= 0 || info.Size() > maxLogFileBytes {
		return nil, ""
	}
	key := dbCacheKey{ModTime: info.ModTime(), Size: info.Size()}
	subDir := sessionlog.ClaudeSubagentsDir(foundPath)
	if sInfo, sErr := os.Stat(subDir); sErr == nil && sInfo.IsDir() {
		key.WalModTime = sInfo.ModTime()
	}
	if cached, hit := c.getCached(foundPath, key); hit {
		return cached.steps, cached.quality
	}

	steps := sessionlog.ParseClaudeJSONLSteps(foundPath, fallbackModel, "main", "主", nil)
	if entries, err := os.ReadDir(subDir); err == nil {
		subIdx := 0
		for _, de := range entries {
			if de.IsDir() || !strings.HasSuffix(de.Name(), ".jsonl") {
				continue
			}
			subIdx++
			subSteps := sessionlog.ParseClaudeJSONLSteps(filepath.Join(subDir, de.Name()), fallbackModel, "subagent", fmt.Sprintf("子%d", subIdx), nil)
			steps = append(steps, subSteps...)
			if subIdx >= 12 {
				break
			}
		}
	}
	if len(steps) == 0 {
		return nil, ""
	}
	for i := range steps {
		steps[i].StepNumber = i + 1
	}
	q := "Claude 每步会话日志"
	c.putCached(foundPath, cachedStepLog{key: key, quality: q, steps: steps})
	return steps, q
}

// Tier 3: Codex session JSONL
func (c *StepCollector) loadCodexSteps(sessionID, fallbackModel string) ([]StepRecord, string) {
	foundPath := sessionlog.FindCodexSession(context.Background(), c.home, sessionID, maxLogScanFiles, c.paths)
	if foundPath == "" {
		return nil, ""
	}
	info, err := os.Stat(foundPath)
	if err != nil || info.IsDir() || info.Size() <= 0 || info.Size() > maxLogFileBytes {
		return nil, ""
	}
	key := dbCacheKey{ModTime: info.ModTime(), Size: info.Size()}
	if cached, hit := c.getCached(foundPath, key); hit {
		return cached.steps, cached.quality
	}
	steps, _, _ := sessionlog.ParseCodexJSONLSteps(foundPath, fallbackModel, nil)
	if len(steps) == 0 {
		return nil, ""
	}
	q := "Codex 每步会话日志"
	c.putCached(foundPath, cachedStepLog{key: key, quality: q, steps: steps})
	return steps, q
}

// Tier 4: Host SessionSnapshot Steps & Exact StepID Merge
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
			BufferedBurst:  bufferedBurst,
			TTFTMs:         st.TTFTMs,
			StreamingMs:    streamingMs,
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

func mergeLogStepsWithHost(logSteps, hostSteps []StepRecord, rawHostSteps []sidecar.SessionUsageStep, allowTailAlign bool) []StepRecord {
	merged := make([]StepRecord, len(logSteps))
	copy(merged, logSteps)
	if len(hostSteps) == 0 && len(rawHostSteps) == 0 {
		return merged
	}
	byID := make(map[string]StepRecord, len(hostSteps)+len(rawHostSteps))
	var subHostSteps []StepRecord
	for _, rs := range rawHostSteps {
		if rs.Role != "assistant" {
			continue
		}
		hostTPS := rs.TokensPerSec
		if hostTPS > sessionlog.MaxPlausibleStreamingTPS {
			hostTPS = 0
		}
		if rs.StepID != "" && (rs.TTFTMs > 0 || hostTPS > 0 || rs.DurationMs > 0) {
			byID[rs.StepID] = StepRecord{
				StepID:       rs.StepID,
				TTFTMs:       rs.TTFTMs,
				TokensPerSec: hostTPS,
				DurationMs:   rs.DurationMs,
			}
		}
		if rs.IsSubStep || rs.StepID != "" {
			if rs.TTFTMs > 0 || hostTPS > 0 || rs.DurationMs > 0 {
				subHostSteps = append(subHostSteps, StepRecord{
					StepID:       rs.StepID,
					TTFTMs:       rs.TTFTMs,
					TokensPerSec: hostTPS,
					DurationMs:   rs.DurationMs,
				})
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
	// Never align coarse turn-level host aggregates onto fine-grained per-step log rows;
	// only align real per-step host telemetry when the host captured sub-steps.
	if !allowTailAlign || len(subHostSteps) == 0 {
		return merged
	}
	hi := len(subHostSteps) - 1
	for li := len(merged) - 1; li >= 0 && hi >= 0; li-- {
		if matched[li] || merged[li].AgentRole == "subagent" {
			continue
		}
		applyHostTiming(&merged[li], subHostSteps[hi], false)
		hi--
	}
	return merged
}

func applyHostTiming(dst *StepRecord, hs StepRecord, exactMatch bool) {
	if dst.TTFTMs <= 0 && hs.TTFTMs > 0 {
		dst.TTFTMs = hs.TTFTMs
	}
	if hs.TokensPerSec > 0 && hs.TokensPerSec <= sessionlog.MaxPlausibleStreamingTPS {
		// Exact StepID host telemetry may refine coarse JSONL wall-clock deltas (StreamingMs == 0),
		// but never overwrite an authoritative server-reported buffered burst (StreamingMs > 0).
		if (exactMatch && dst.StreamingMs == 0) || (!dst.BufferedBurst && dst.TokensPerSec <= 0) {
			dst.TokensPerSec = hs.TokensPerSec
			dst.BufferedBurst = false
		}
	}
	if dst.DurationMs <= 0 && hs.DurationMs > 0 {
		dst.DurationMs = hs.DurationMs
	}
}

// stepWeightedTPSContribution returns (outputTokens, streamingSeconds) for
// token/time-weighted throughput averaging across non-compact valid streaming steps.
func stepWeightedTPSContribution(st StepRecord) (outTok float64, durSec float64, ok bool) {
	if st.IsCompact || st.TokensPerSec <= 0 || st.TokensPerSec > sessionlog.MaxPlausibleStreamingTPS {
		return 0, 0, false
	}
	out := st.ThinkingTokens + st.OutputTokens
	if out > 0 {
		return float64(out), float64(out) / st.TokensPerSec, true
	}
	if st.StreamingMs > 0 {
		sec := float64(st.StreamingMs) / 1000.0
		return st.TokensPerSec * sec, sec, true
	}
	return st.TokensPerSec, 1.0, true
}

func summarizeStepRecords(steps []StepRecord) (StepSessionSummary, float64, int64) {
	var sum StepSessionSummary
	sum.StepCount = len(steps)

	type modelAcc struct {
		short     string
		count     int
		tpsOutSum float64
		tpsSecSum float64
		ttftSum   int64
		ttftN     int
		inTok     int
		cachedTok int
		outTok    int
		ctxSum    int
		cost      float64
	}
	byModel := make(map[string]*modelAcc)

	var tpsOutSum float64
	var tpsSecSum float64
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
		if !st.IsCompact && st.BufferedBurst {
			sum.BufferedBurstCount++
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
		outW, secW, validTPS := stepWeightedTPSContribution(st)
		if validTPS {
			tpsOutSum += outW
			tpsSecSum += secW
			sum.ValidTPSStepCount++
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
		if validTPS {
			acc.tpsOutSum += outW
			acc.tpsSecSum += secW
		}
		if !st.IsCompact && st.TTFTMs > 0 {
			acc.ttftSum += st.TTFTMs
			acc.ttftN++
		}
	}

	if tpsSecSum > 0 {
		sum.AvgTPS = tpsOutSum / tpsSecSum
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
		if acc.tpsSecSum > 0 {
			ms.AvgTPS = acc.tpsOutSum / acc.tpsSecSum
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
