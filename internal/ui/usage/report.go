// Package usage computes quota dashboard statistics from normalized session
// records. It has no access to the UI, the plugin manager or the filesystem.
package usage

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

const (
	ScopeAll   = ""
	ScopeQuick = "__quick__"

	Range24h = 0
	Range7d  = 1
	Range30d = 2
	Range90d = 3

	MetricCost   = 0
	MetricTokens = 1
)

// Record describes one metered operation. FromMyCode distinguishes app
// sessions with a project association from unscoped local CLI logs.
type Record[Provider ~string] struct {
	Timestamp   time.Time
	Provider    Provider
	Model       string
	SessionKey  string
	RepoID      string
	IsQuick     bool
	FromMyCode  bool
	UncachedIn  int64
	CachedRead  int64
	CacheWrite  int64
	OutputTok   int64
	CostUSD     float64
	CacheSaveUS float64
}

type BucketSegment[Provider ~string] struct {
	Provider Provider
	CostUSD  float64
	Tokens   int64
}

type TimeBucket[Provider ~string] struct {
	Start      time.Time
	Label      string
	FullLabel  string
	TotalCost  float64
	TotalToks  int64
	Segments   []BucketSegment[Provider]
	ActiveProv Provider
}

type ModelSummary[Provider ~string] struct {
	Model        string
	Provider     Provider
	Calls        int
	UncachedIn   int64
	CachedRead   int64
	OutputTok    int64
	TotalTokens  int64
	CacheHitPct  float64
	CostUSD      float64
	CacheSavings float64
}

type Filter[Provider ~string] struct {
	RangeIdx      int
	MetricIdx     int
	ScopeRepoID   string
	SelectedAgent Provider
}

type ProviderSummary struct {
	CostUSD     float64
	TotalTokens int64
	Sessions    int
}

type Report[Provider ~string] struct {
	Filter[Provider]
	TotalCostUSD   float64
	TotalTokens    int64
	SessionCount   int
	UncachedIn     int64
	CachedRead     int64
	OutputTok      int64
	CacheHitPct    float64
	CacheSavingsUS float64
	TodayCostUSD   float64
	ThirtyDayCost  float64
	ActiveLegend   []Provider
	Buckets        []TimeBucket[Provider]
	Models         []ModelSummary[Provider]
	ByProvider     map[Provider]*ProviderSummary
}

// Aggregate computes the filtered chart and model totals. Budget totals
// include all providers for the project, and each provider row shows the
// full selected time range even when a single provider is selected.
func Aggregate[Provider ~string](now time.Time, records []Record[Provider], filter Filter[Provider]) Report[Provider] {
	if filter.RangeIdx < Range24h || filter.RangeIdx > Range90d {
		filter.RangeIdx = Range24h
	}
	if filter.MetricIdx != MetricTokens {
		filter.MetricIdx = MetricCost
	}
	rep := Report[Provider]{Filter: filter, ByProvider: make(map[Provider]*ProviderSummary)}
	rangeIdx, metricIdx := filter.RangeIdx, filter.MetricIdx
	scope, selected := filter.ScopeRepoID, filter.SelectedAgent

	loc := now.Location()
	buckets := makeBuckets[Provider](now, rangeIdx)
	cutoff := buckets[0].Start
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	thirtyStart := todayStart.AddDate(0, 0, -29)

	providerSessions := make(map[Provider]map[string]bool)

	// Selected view accumulators.
	selectedSessions := make(map[string]bool)
	stack := make([]map[Provider]BucketSegment[Provider], len(buckets))
	legendSeen := make(map[Provider]float64)
	type modelKey struct {
		provider Provider
		name     string
	}
	modelMap := make(map[modelKey]*ModelSummary[Provider])

	matchesScope := func(r Record[Provider]) bool {
		switch scope {
		case ScopeAll:
			return true
		case ScopeQuick:
			return r.FromMyCode && r.IsQuick
		default:
			return r.FromMyCode && r.RepoID == scope
		}
	}

	for _, r := range records {
		if !matchesScope(r) {
			continue
		}
		localTS := r.Timestamp.In(loc)
		if !localTS.Before(todayStart) {
			rep.TodayCostUSD += r.CostUSD
		}
		if !localTS.Before(thirtyStart) {
			rep.ThirtyDayCost += r.CostUSD
		}
		if localTS.Before(cutoff) {
			continue
		}
		recToks := r.UncachedIn + r.CachedRead + r.CacheWrite + r.OutputTok

		acc := rep.ByProvider[r.Provider]
		if acc == nil {
			acc = &ProviderSummary{}
			rep.ByProvider[r.Provider] = acc
			providerSessions[r.Provider] = make(map[string]bool)
		}
		acc.CostUSD += r.CostUSD
		acc.TotalTokens += recToks
		if r.SessionKey != "" {
			providerSessions[r.Provider][r.SessionKey] = true
			acc.Sessions = len(providerSessions[r.Provider])
		}

		if selected != "" && r.Provider != selected {
			continue
		}

		rep.TotalCostUSD += r.CostUSD
		rep.TotalTokens += recToks
		rep.UncachedIn += r.UncachedIn + r.CacheWrite
		rep.CachedRead += r.CachedRead
		rep.OutputTok += r.OutputTok
		rep.CacheSavingsUS += r.CacheSaveUS
		if r.SessionKey != "" {
			selectedSessions[r.SessionKey] = true
		}
		legendSeen[r.Provider] += r.CostUSD + float64(recToks)*1e-9

		idx := bucketIndex(localTS, cutoff, rangeIdx, len(buckets))
		if idx >= 0 && idx < len(buckets) {
			buckets[idx].TotalCost += r.CostUSD
			buckets[idx].TotalToks += recToks
			if stack[idx] == nil {
				stack[idx] = make(map[Provider]BucketSegment[Provider])
			}
			segment := stack[idx][r.Provider]
			segment.Provider = r.Provider
			segment.CostUSD += r.CostUSD
			segment.Tokens += recToks
			stack[idx][r.Provider] = segment
		}

		// Model breakdown.
		mName := strings.TrimSpace(r.Model)
		if mName == "" {
			mName = string(r.Provider)
		}
		mKey := modelKey{r.Provider, mName}
		ma := modelMap[mKey]
		if ma == nil {
			ma = &ModelSummary[Provider]{Model: mName, Provider: r.Provider}
			modelMap[mKey] = ma
		}
		ma.Calls++
		ma.UncachedIn += r.UncachedIn + r.CacheWrite
		ma.CachedRead += r.CachedRead
		ma.OutputTok += r.OutputTok
		ma.TotalTokens += recToks
		ma.CostUSD += r.CostUSD
		ma.CacheSavings += r.CacheSaveUS
	}

	rep.SessionCount = len(selectedSessions)
	if denom := rep.CachedRead + rep.UncachedIn; denom > 0 {
		rep.CacheHitPct = float64(rep.CachedRead) / float64(denom) * 100
	}

	// Build provider legend order (highest spend first).
	for p := range legendSeen {
		rep.ActiveLegend = append(rep.ActiveLegend, p)
	}
	sort.SliceStable(rep.ActiveLegend, func(i, j int) bool {
		if legendSeen[rep.ActiveLegend[i]] != legendSeen[rep.ActiveLegend[j]] {
			return legendSeen[rep.ActiveLegend[i]] > legendSeen[rep.ActiveLegend[j]]
		}
		return rep.ActiveLegend[i] < rep.ActiveLegend[j]
	})

	// Materialize bucket stacked segments in stable legend order.
	for i := range buckets {
		if len(stack[i]) == 0 {
			continue
		}
		var topProv Provider
		var topScore float64
		for _, p := range rep.ActiveLegend {
			segment := stack[i][p]
			if segment.CostUSD > 0 || segment.Tokens > 0 {
				buckets[i].Segments = append(buckets[i].Segments, segment)
				sc := segment.CostUSD
				if metricIdx == MetricTokens {
					sc = float64(segment.Tokens)
				}
				if sc > topScore {
					topScore = sc
					topProv = p
				}
			}
		}
		buckets[i].ActiveProv = topProv
	}
	rep.Buckets = buckets

	// Build sorted model rows.
	for _, ma := range modelMap {
		ms := *ma
		if denom := ms.CachedRead + ms.UncachedIn; denom > 0 {
			ms.CacheHitPct = float64(ms.CachedRead) / float64(denom) * 100
		}
		rep.Models = append(rep.Models, ms)
	}
	sort.SliceStable(rep.Models, func(i, j int) bool {
		if rep.Models[i].CostUSD != rep.Models[j].CostUSD {
			return rep.Models[i].CostUSD > rep.Models[j].CostUSD
		}
		if rep.Models[i].TotalTokens != rep.Models[j].TotalTokens {
			return rep.Models[i].TotalTokens > rep.Models[j].TotalTokens
		}
		return rep.Models[i].Model < rep.Models[j].Model
	})

	return rep
}

func makeBuckets[Provider ~string](now time.Time, rangeIdx int) []TimeBucket[Provider] {
	loc := now.Location()
	if rangeIdx == Range24h {
		endHour := time.Date(now.Year(), now.Month(), now.Day(), now.Hour(), 0, 0, 0, loc)
		cutoff := endHour.Add(-23 * time.Hour)
		buckets := make([]TimeBucket[Provider], 24)
		for i := range buckets {
			ts := cutoff.Add(time.Duration(i) * time.Hour)
			buckets[i] = TimeBucket[Provider]{Start: ts, Label: formatHourAxisLabel(ts), FullLabel: ts.Format("01-02 15:00")}
		}
		return buckets
	}
	days, step := 7, 1
	switch rangeIdx {
	case Range30d:
		days = 30
	case Range90d:
		days, step = 90, 3
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	cutoff := today.AddDate(0, 0, 1-days)
	buckets := make([]TimeBucket[Provider], days/step)
	for i := range buckets {
		ts := cutoff.AddDate(0, 0, i*step)
		full := ts.Format("2006-01-02")
		if step > 1 {
			full = ts.Format("01/02") + " – " + ts.AddDate(0, 0, step-1).Format("01/02")
		}
		buckets[i] = TimeBucket[Provider]{Start: ts, Label: ts.Format("01/02"), FullLabel: full}
	}
	return buckets
}

func bucketIndex(ts, cutoff time.Time, rangeIdx, count int) int {
	if rangeIdx == Range24h {
		return int(ts.Sub(cutoff) / time.Hour)
	}
	day := time.Date(ts.Year(), ts.Month(), ts.Day(), 0, 0, 0, 0, ts.Location())
	index := int(day.Sub(cutoff) / (24 * time.Hour))
	if rangeIdx == Range90d {
		return min(index/3, count-1)
	}
	return index
}

func formatHourAxisLabel(ts time.Time) string {
	h := ts.Hour()
	switch {
	case h == 0:
		return "12 AM"
	case h < 12:
		return fmt.Sprintf("%d AM", h)
	case h == 12:
		return "12 PM"
	default:
		return fmt.Sprintf("%d PM", h-12)
	}
}

// UncachedInput subtracts cached input only when the provider included it
// in the total input count. Other providers report it separately.
func UncachedInput(inTok, cachedTok, outTok, totalTok int64) int64 {
	uncached := inTok
	if totalTok > 0 && inTok+outTok == totalTok && cachedTok > 0 && inTok >= cachedTok {
		uncached = inTok - cachedTok
	}
	if uncached < 0 {
		return 0
	}
	return uncached
}
