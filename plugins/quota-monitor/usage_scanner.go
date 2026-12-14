package main

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sessionlog"
)

const maxUsageScanFiles = 2000

type (
	usageEvent      = sessionlog.UsageEvent
	cachedUsageFile = sessionlog.CachedUsageFile
)

// ModelUsageRow summarizes aggregated token counts and estimated USD spend for one model.
type ModelUsageRow struct {
	Provider        string  `json:"provider"`
	Model           string  `json:"model"`
	Input           int64   `json:"input_tokens"`
	Output          int64   `json:"output_tokens"`
	CacheRead       int64   `json:"cache_read_tokens"`
	CacheWrite      int64   `json:"cache_write_tokens"`
	Cached          int64   `json:"cached_tokens"`
	TotalTokens     int64   `json:"total_tokens"`
	CostUSD         float64 `json:"cost_usd"`
	CacheSavingsUSD float64 `json:"cache_savings_usd"`
	Turns           int     `json:"turns"`
}

// ProviderUsageRow summarizes aggregated usage across one agent provider.
type ProviderUsageRow struct {
	Provider        string    `json:"provider"`
	Input           int64     `json:"input_tokens"`
	Output          int64     `json:"output_tokens"`
	CacheRead       int64     `json:"cache_read_tokens"`
	CacheWrite      int64     `json:"cache_write_tokens"`
	TotalTokens     int64     `json:"total_tokens"`
	CostUSD         float64   `json:"cost_usd"`
	CacheSavingsUSD float64   `json:"cache_savings_usd"`
	Turns           int       `json:"turns"`
	LastActive      time.Time `json:"last_active,omitempty"`
}

// DailyUsageRow summarizes one calendar day's aggregate token and cost activity.
type DailyUsageRow struct {
	Date        string  `json:"date"`
	Input       int64   `json:"input_tokens"`
	Output      int64   `json:"output_tokens"`
	Cached      int64   `json:"cached_tokens"`
	TotalTokens int64   `json:"total_tokens"`
	CostUSD     float64 `json:"cost_usd"`
	Turns       int     `json:"turns"`
}

// UsageSnapshot holds the aggregated offline multi-agent usage report.
type UsageSnapshot struct {
	ScannedAt       time.Time          `json:"scanned_at"`
	ScanDurationMs  int64              `json:"scan_duration_ms"`
	TodayTokens     int64              `json:"today_tokens"`
	TodayCost       float64            `json:"today_cost_usd"`
	WeekTokens      int64              `json:"week_tokens"`
	WeekCost        float64            `json:"week_cost_usd"`
	MonthTokens     int64              `json:"month_tokens"`
	MonthCost       float64            `json:"month_cost_usd"`
	TotalTokens     int64              `json:"total_tokens"`
	TotalCost       float64            `json:"total_cost_usd"`
	CacheSavingsUSD float64            `json:"cache_savings_usd"`
	TotalTurns      int                `json:"total_turns"`
	ByModel         []ModelUsageRow    `json:"by_model"`
	ByProvider      []ProviderUsageRow `json:"by_provider"`
	Daily           []DailyUsageRow    `json:"daily"`
	FilesParsed     int                `json:"files_parsed"`
	CacheHits       int                `json:"cache_hits"`
	TotalFiles      int                `json:"total_files"`
	events          []usageEvent
	now             time.Time
}

// WindowReport holds filtered analytics for one selected time range and optional provider.
type WindowReport struct {
	WindowKey        string
	ProviderFilter   string
	Turns            int
	InputTokens      int64
	OutputTokens     int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	TotalTokens      int64
	CostUSD          float64
	CacheSavingsUSD  float64
	CacheHitPct      float64
	AvgCostPerTurn   float64
	ActiveDays       int
	PeakDate         string
	PeakCostUSD      float64
	PeakTokens       int64
	PeakTurns        int
	AvgDailyCostUSD  float64
	AvgDailyTokens   int64
	ByModel          []ModelUsageRow
	ByProvider       []ProviderUsageRow
	ChartDays        []DailyUsageRow // Continuous calendar days oldest -> newest
	DailyTable       []DailyUsageRow // Active days newest -> oldest
}

// UsageScanner incrementally scans local Claude, Codex, and Gemini/Antigravity
// session logs using an in-memory (mtime, size) cache so historical files are
// never re-parsed unless modified.
type UsageScanner struct {
	mu    sync.Mutex
	home  string
	nowFn func() time.Time
	cache map[string]cachedUsageFile
	last  UsageSnapshot
}

func newUsageScanner(home string) *UsageScanner {
	return &UsageScanner{
		home:  home,
		nowFn: time.Now,
		cache: make(map[string]cachedUsageFile),
	}
}

func (s *UsageScanner) Scan() UsageSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()

	started := time.Now()
	now := time.Now()
	if s.nowFn != nil {
		now = s.nowFn()
	}
	allEvents, nextCache, stats := sessionlog.ScanLocalUsageLogs(s.home, s.cache, maxUsageScanFiles)
	s.cache = nextCache

	snap := aggregateUsage(allEvents, now)
	snap.FilesParsed = stats.FilesParsed
	snap.CacheHits = stats.CacheHits
	snap.TotalFiles = stats.TotalFiles
	snap.ScanDurationMs = time.Since(started).Milliseconds()
	s.last = snap
	return snap
}

func aggregateUsage(events []usageEvent, now time.Time) UsageSnapshot {
	snap := UsageSnapshot{ScannedAt: now.UTC(), now: now}
	todayKey := now.Format("2006-01-02")
	weekCutoff := now.AddDate(0, 0, -6)
	weekCutoff = time.Date(weekCutoff.Year(), weekCutoff.Month(), weekCutoff.Day(), 0, 0, 0, 0, now.Location())
	monthCutoff := now.AddDate(0, 0, -29)
	monthCutoff = time.Date(monthCutoff.Year(), monthCutoff.Month(), monthCutoff.Day(), 0, 0, 0, 0, now.Location())

	dedup := make(map[string]bool)
	modelMap := make(map[string]*ModelUsageRow)
	provMap := make(map[string]*ProviderUsageRow)
	dailyMap := make(map[string]*DailyUsageRow)
	deduped := make([]usageEvent, 0, len(events))

	for _, ev := range events {
		if ev.DedupKey != "" {
			if dedup[ev.DedupKey] {
				continue
			}
			dedup[ev.DedupKey] = true
		}
		tot := ev.Input + ev.Output + ev.CacheRead + ev.CacheWrite
		if tot <= 0 {
			continue
		}
		cost := ev.CostUSD
		if cost <= 0 {
			cost = estimateCostUSD(ev.Model, ev.Input, ev.Output, ev.CacheRead, ev.CacheWrite)
		}
		ev.CostUSD = cost
		savings := estimateCacheSavingsUSD(ev.Model, ev.CacheRead)

		ts := ev.Timestamp
		if ts.IsZero() {
			ts = now
		}
		ev.Timestamp = ts
		deduped = append(deduped, ev)

		snap.TotalTokens += tot
		snap.TotalCost += cost
		snap.CacheSavingsUSD += savings
		snap.TotalTurns++

		localTS := ts.In(now.Location())
		dayKey := localTS.Format("2006-01-02")
		if dayKey == todayKey {
			snap.TodayTokens += tot
			snap.TodayCost += cost
		}
		if !localTS.Before(weekCutoff) {
			snap.WeekTokens += tot
			snap.WeekCost += cost
			dr := dailyMap[dayKey]
			if dr == nil {
				dr = &DailyUsageRow{Date: dayKey}
				dailyMap[dayKey] = dr
			}
			dr.Input += ev.Input
			dr.Output += ev.Output
			dr.Cached += ev.CacheRead + ev.CacheWrite
			dr.TotalTokens += tot
			dr.CostUSD += cost
			dr.Turns++
		}
		if !localTS.Before(monthCutoff) {
			snap.MonthTokens += tot
			snap.MonthCost += cost
		}

		modelName := strings.TrimSpace(ev.Model)
		if modelName == "" {
			modelName = ev.Provider + "/default"
		}
		mKey := ev.Provider + "|" + modelName
		mr := modelMap[mKey]
		if mr == nil {
			mr = &ModelUsageRow{Provider: ev.Provider, Model: modelName}
			modelMap[mKey] = mr
		}
		mr.Input += ev.Input
		mr.Output += ev.Output
		mr.CacheRead += ev.CacheRead
		mr.CacheWrite += ev.CacheWrite
		mr.Cached += ev.CacheRead + ev.CacheWrite
		mr.TotalTokens += tot
		mr.CostUSD += cost
		mr.CacheSavingsUSD += savings
		mr.Turns++

		pr := provMap[ev.Provider]
		if pr == nil {
			pr = &ProviderUsageRow{Provider: ev.Provider}
			provMap[ev.Provider] = pr
		}
		pr.Input += ev.Input
		pr.Output += ev.Output
		pr.CacheRead += ev.CacheRead
		pr.CacheWrite += ev.CacheWrite
		pr.TotalTokens += tot
		pr.CostUSD += cost
		pr.CacheSavingsUSD += savings
		pr.Turns++
		if ts.After(pr.LastActive) {
			pr.LastActive = ts
		}
	}

	snap.events = deduped
	for _, mr := range modelMap {
		snap.ByModel = append(snap.ByModel, *mr)
	}
	sort.Slice(snap.ByModel, func(i, j int) bool {
		if snap.ByModel[i].CostUSD != snap.ByModel[j].CostUSD {
			return snap.ByModel[i].CostUSD > snap.ByModel[j].CostUSD
		}
		return snap.ByModel[i].TotalTokens > snap.ByModel[j].TotalTokens
	})

	for _, pr := range provMap {
		snap.ByProvider = append(snap.ByProvider, *pr)
	}
	sort.Slice(snap.ByProvider, func(i, j int) bool {
		if snap.ByProvider[i].CostUSD != snap.ByProvider[j].CostUSD {
			return snap.ByProvider[i].CostUSD > snap.ByProvider[j].CostUSD
		}
		return snap.ByProvider[i].TotalTokens > snap.ByProvider[j].TotalTokens
	})

	for _, dr := range dailyMap {
		snap.Daily = append(snap.Daily, *dr)
	}
	sort.Slice(snap.Daily, func(i, j int) bool {
		return snap.Daily[i].Date > snap.Daily[j].Date
	})
	return snap
}

// BuildWindowReport filters deduplicated usage events into a time-scoped and
// provider-scoped analytics view with continuous zero-filled daily chart buckets.
func (snap UsageSnapshot) BuildWindowReport(windowKey, providerFilter string) WindowReport {
	now := snap.now
	if now.IsZero() {
		now = time.Now()
	}
	loc := now.Location()
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	var cutoff time.Time
	chartSpanDays := 7
	switch windowKey {
	case "today":
		cutoff = todayStart
		chartSpanDays = 7
	case "30d":
		cutoff = todayStart.AddDate(0, 0, -29)
		chartSpanDays = 14
	case "all":
		cutoff = time.Time{}
		chartSpanDays = 14
	default:
		windowKey = "7d"
		cutoff = todayStart.AddDate(0, 0, -6)
		chartSpanDays = 7
	}

	provFilter := strings.ToLower(strings.TrimSpace(providerFilter))
	rep := WindowReport{
		WindowKey:      windowKey,
		ProviderFilter: provFilter,
	}

	modelMap := make(map[string]*ModelUsageRow)
	provMap := make(map[string]*ProviderUsageRow)
	dailyMap := make(map[string]*DailyUsageRow)
	chartDailyMap := make(map[string]*DailyUsageRow)
	chartStart := todayStart.AddDate(0, 0, -(chartSpanDays - 1))

	for _, ev := range snap.events {
		if provFilter != "" && !strings.EqualFold(ev.Provider, provFilter) {
			continue
		}
		localTS := ev.Timestamp.In(loc)
		dayKey := localTS.Format("2006-01-02")
		tot := ev.Input + ev.Output + ev.CacheRead + ev.CacheWrite
		cost := ev.CostUSD
		savings := estimateCacheSavingsUSD(ev.Model, ev.CacheRead)

		if !localTS.Before(chartStart) {
			cdr := chartDailyMap[dayKey]
			if cdr == nil {
				cdr = &DailyUsageRow{Date: dayKey}
				chartDailyMap[dayKey] = cdr
			}
			cdr.Input += ev.Input
			cdr.Output += ev.Output
			cdr.Cached += ev.CacheRead + ev.CacheWrite
			cdr.TotalTokens += tot
			cdr.CostUSD += cost
			cdr.Turns++
		}

		if !cutoff.IsZero() && localTS.Before(cutoff) {
			continue
		}

		rep.Turns++
		rep.InputTokens += ev.Input
		rep.OutputTokens += ev.Output
		rep.CacheReadTokens += ev.CacheRead
		rep.CacheWriteTokens += ev.CacheWrite
		rep.TotalTokens += tot
		rep.CostUSD += cost
		rep.CacheSavingsUSD += savings

		dr := dailyMap[dayKey]
		if dr == nil {
			dr = &DailyUsageRow{Date: dayKey}
			dailyMap[dayKey] = dr
		}
		dr.Input += ev.Input
		dr.Output += ev.Output
		dr.Cached += ev.CacheRead + ev.CacheWrite
		dr.TotalTokens += tot
		dr.CostUSD += cost
		dr.Turns++

		modelName := strings.TrimSpace(ev.Model)
		if modelName == "" {
			modelName = ev.Provider + "/default"
		}
		mKey := ev.Provider + "|" + modelName
		mr := modelMap[mKey]
		if mr == nil {
			mr = &ModelUsageRow{Provider: ev.Provider, Model: modelName}
			modelMap[mKey] = mr
		}
		mr.Input += ev.Input
		mr.Output += ev.Output
		mr.CacheRead += ev.CacheRead
		mr.CacheWrite += ev.CacheWrite
		mr.Cached += ev.CacheRead + ev.CacheWrite
		mr.TotalTokens += tot
		mr.CostUSD += cost
		mr.CacheSavingsUSD += savings
		mr.Turns++

		pr := provMap[ev.Provider]
		if pr == nil {
			pr = &ProviderUsageRow{Provider: ev.Provider}
			provMap[ev.Provider] = pr
		}
		pr.Input += ev.Input
		pr.Output += ev.Output
		pr.CacheRead += ev.CacheRead
		pr.CacheWrite += ev.CacheWrite
		pr.TotalTokens += tot
		pr.CostUSD += cost
		pr.CacheSavingsUSD += savings
		pr.Turns++
		if ev.Timestamp.After(pr.LastActive) {
			pr.LastActive = ev.Timestamp
		}
	}

	if ctxDenom := rep.InputTokens + rep.CacheReadTokens + rep.CacheWriteTokens; ctxDenom > 0 {
		rep.CacheHitPct = float64(rep.CacheReadTokens) * 100 / float64(ctxDenom)
	}
	if rep.Turns > 0 {
		rep.AvgCostPerTurn = rep.CostUSD / float64(rep.Turns)
	}

	for _, mr := range modelMap {
		rep.ByModel = append(rep.ByModel, *mr)
	}
	sort.Slice(rep.ByModel, func(i, j int) bool {
		if rep.ByModel[i].CostUSD != rep.ByModel[j].CostUSD {
			return rep.ByModel[i].CostUSD > rep.ByModel[j].CostUSD
		}
		return rep.ByModel[i].TotalTokens > rep.ByModel[j].TotalTokens
	})

	for _, pr := range provMap {
		rep.ByProvider = append(rep.ByProvider, *pr)
	}
	sort.Slice(rep.ByProvider, func(i, j int) bool {
		if rep.ByProvider[i].CostUSD != rep.ByProvider[j].CostUSD {
			return rep.ByProvider[i].CostUSD > rep.ByProvider[j].CostUSD
		}
		return rep.ByProvider[i].TotalTokens > rep.ByProvider[j].TotalTokens
	})

	for _, dr := range dailyMap {
		rep.DailyTable = append(rep.DailyTable, *dr)
	}
	sort.Slice(rep.DailyTable, func(i, j int) bool {
		return rep.DailyTable[i].Date > rep.DailyTable[j].Date
	})

	// Build continuous zero-filled daily buckets for the vertical chart.
	if windowKey == "all" && len(rep.DailyTable) > 0 {
		// For "all", show up to the most recent 14 active days chronologically if history is sparse,
		// otherwise the trailing 14-day calendar window.
		limit := min(len(rep.DailyTable), 14)
		recent := make([]DailyUsageRow, limit)
		for i := 0; i < limit; i++ {
			recent[limit-1-i] = rep.DailyTable[i]
		}
		rep.ChartDays = recent
	} else {
		rep.ChartDays = make([]DailyUsageRow, 0, chartSpanDays)
		for i := 0; i < chartSpanDays; i++ {
			dayKey := chartStart.AddDate(0, 0, i).Format("2006-01-02")
			if dr, ok := chartDailyMap[dayKey]; ok {
				rep.ChartDays = append(rep.ChartDays, *dr)
			} else {
				rep.ChartDays = append(rep.ChartDays, DailyUsageRow{Date: dayKey})
			}
		}
	}

	var chartCostSum float64
	var chartTokSum int64
	for _, d := range rep.ChartDays {
		if d.Turns > 0 || d.TotalTokens > 0 {
			rep.ActiveDays++
			chartCostSum += d.CostUSD
			chartTokSum += d.TotalTokens
		}
		if d.CostUSD > rep.PeakCostUSD || (d.CostUSD == rep.PeakCostUSD && d.TotalTokens > rep.PeakTokens) {
			rep.PeakCostUSD = d.CostUSD
			rep.PeakTokens = d.TotalTokens
			rep.PeakTurns = d.Turns
			rep.PeakDate = d.Date
		}
	}
	if rep.ActiveDays > 0 {
		rep.AvgDailyCostUSD = chartCostSum / float64(rep.ActiveDays)
		rep.AvgDailyTokens = chartTokSum / int64(rep.ActiveDays)
	}
	return rep
}

func formatCompactTokens(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.2fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fK", float64(n)/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}

func formatUSD(v float64) string {
	if v < 0.01 && v > 0 {
		return fmt.Sprintf("$%.4f", v)
	}
	return fmt.Sprintf("$%.2f", v)
}
