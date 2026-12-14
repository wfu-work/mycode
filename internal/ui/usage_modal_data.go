package mycodeui

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"mycode/internal/agent"

	"github.com/egoist/mygo/ui"
)

const (
	quotaMonitorPluginID  = "mycode-quota-monitor"
	quotaMonitorPageRoute = "quota"
	providerGeminiCLI     = Provider("gemini")
	usageScopeAll         = ""
	usageScopeQuick       = "__quick__"

	usageRange24h = 0
	usageRange7d  = 1
	usageRange30d = 2
	usageRange90d = 3

	usageMetricCost   = 0
	usageMetricTokens = 1

	maxLocalUsageFiles     = 1200
	maxLocalUsageFileBytes = 24 << 20
)

// UsageModalState stores state and cached incremental local scan snapshots for
// the centered Quota & Usage analytics modal.
type UsageModalState struct {
	Open          bool
	RangeIdx      int      // 0=24h, 1=7d, 2=30d, 3=90d
	MetricIdx     int      // 0=Cost USD, 1=Tokens
	SelectedAgent Provider // "" = Overview, else specific provider
	ScopeRepoID   string   // "" = All projects, "__quick__" = Quick chats, else Repo.ID
	ScopeMenuOpen bool
	HoverBucket   int // -1 = none
	ScanningLocal bool
	LastUpdated   time.Time

	scanMu        sync.Mutex
	localCache    map[string]localUsageFileCache
	localEvents   []usageRecord
	localScanned  bool
	localScanning bool
	localHomeHook string // optional override for tests

	// Retained scroll/signal state so scrolling and chart hover never remount the
	// modal sheet or its ScrollViews.
	mainScroll     *ui.ScrollState
	railScroll     *ui.ScrollState
	hoverBucketSig *ui.Signal[int]
	dataRevSig     *ui.Signal[int]

	reportCacheValid bool
	reportCacheKey   usageModalReportCacheKey
	reportCacheVal   usageModalReport
}

type usageModalReportCacheKey struct {
	dataRev       int
	settingsRev   int
	rangeIdx      int
	metricIdx     int
	scopeRepoID   string
	selectedAgent Provider
	threadCount   int
}

func (s *UsageModalState) ensureMainScroll() *ui.ScrollState {
	if s.mainScroll == nil {
		s.mainScroll = ui.NewScrollState()
	}
	return s.mainScroll
}

func (s *UsageModalState) ensureRailScroll() *ui.ScrollState {
	if s.railScroll == nil {
		s.railScroll = ui.NewScrollState()
	}
	return s.railScroll
}

func (s *UsageModalState) ensureHoverBucketSig() *ui.Signal[int] {
	if s.hoverBucketSig == nil {
		s.hoverBucketSig = ui.NewSignal(-1)
	}
	return s.hoverBucketSig
}

func (s *UsageModalState) ensureDataRevSig() *ui.Signal[int] {
	if s.dataRevSig == nil {
		s.dataRevSig = ui.NewSignal(0)
	}
	return s.dataRevSig
}

func (a *App) markUsageModal() {
	a.UsageModal.reportCacheValid = false
	sig := a.UsageModal.ensureDataRevSig()
	sig.Set(sig.Peek() + 1)
}

func (a *App) cachedUsageModalReport() usageModalReport {
	dataRev := a.UsageModal.ensureDataRevSig().Peek()
	settingsRev := 0
	if a.sig.settingsRev != nil {
		settingsRev = a.sig.settingsRev.Peek()
	}
	key := usageModalReportCacheKey{
		dataRev:       dataRev,
		settingsRev:   settingsRev,
		rangeIdx:      a.UsageModal.RangeIdx,
		metricIdx:     a.UsageModal.MetricIdx,
		scopeRepoID:   a.UsageModal.ScopeRepoID,
		selectedAgent: a.UsageModal.SelectedAgent,
		threadCount:   len(a.Threads),
	}
	if a.UsageModal.reportCacheValid && a.UsageModal.reportCacheKey == key {
		return a.UsageModal.reportCacheVal
	}
	rep := a.buildUsageModalReport(time.Now())
	a.UsageModal.reportCacheKey = key
	a.UsageModal.reportCacheVal = rep
	a.UsageModal.reportCacheValid = true
	return rep
}

type localUsageFileCache struct {
	modTime time.Time
	size    int64
	events  []usageRecord
}

type usageRecord struct {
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

type usageModelPrice struct {
	match          string
	inputPer1M     float64
	outputPer1M    float64
	cacheReadPer1M float64
	cacheWrite1M   float64
}

var usagePricingTable = []usageModelPrice{
	{match: "claude-opus-5", inputPer1M: 15.0, outputPer1M: 75.0, cacheReadPer1M: 1.5, cacheWrite1M: 18.75},
	{match: "claude-sonnet-5", inputPer1M: 3.0, outputPer1M: 15.0, cacheReadPer1M: 0.3, cacheWrite1M: 3.75},
	{match: "claude-opus-4", inputPer1M: 15.0, outputPer1M: 75.0, cacheReadPer1M: 1.5, cacheWrite1M: 18.75},
	{match: "claude-fable", inputPer1M: 3.0, outputPer1M: 15.0, cacheReadPer1M: 0.3, cacheWrite1M: 3.75},
	{match: "claude-sonnet-4", inputPer1M: 3.0, outputPer1M: 15.0, cacheReadPer1M: 0.3, cacheWrite1M: 3.75},
	{match: "claude-3-7-sonnet", inputPer1M: 3.0, outputPer1M: 15.0, cacheReadPer1M: 0.3, cacheWrite1M: 3.75},
	{match: "claude-3-5-sonnet", inputPer1M: 3.0, outputPer1M: 15.0, cacheReadPer1M: 0.3, cacheWrite1M: 3.75},
	{match: "claude-haiku-4", inputPer1M: 0.8, outputPer1M: 4.0, cacheReadPer1M: 0.08, cacheWrite1M: 1.0},
	{match: "claude-3-5-haiku", inputPer1M: 0.8, outputPer1M: 4.0, cacheReadPer1M: 0.08, cacheWrite1M: 1.0},
	{match: "opus", inputPer1M: 15.0, outputPer1M: 75.0, cacheReadPer1M: 1.5, cacheWrite1M: 18.75},
	{match: "sonnet", inputPer1M: 3.0, outputPer1M: 15.0, cacheReadPer1M: 0.3, cacheWrite1M: 3.75},
	{match: "haiku", inputPer1M: 0.8, outputPer1M: 4.0, cacheReadPer1M: 0.08, cacheWrite1M: 1.0},
	{match: "gpt-5.4", inputPer1M: 2.0, outputPer1M: 12.0, cacheReadPer1M: 0.2, cacheWrite1M: 2.0},
	{match: "gpt-5-mini", inputPer1M: 0.25, outputPer1M: 2.0, cacheReadPer1M: 0.025, cacheWrite1M: 0.25},
	{match: "gpt-5.3-codex", inputPer1M: 1.75, outputPer1M: 14.0, cacheReadPer1M: 0.175, cacheWrite1M: 1.75},
	{match: "gpt-5.2-codex", inputPer1M: 1.75, outputPer1M: 14.0, cacheReadPer1M: 0.175, cacheWrite1M: 1.75},
	{match: "gpt-5", inputPer1M: 1.25, outputPer1M: 10.0, cacheReadPer1M: 0.125, cacheWrite1M: 1.25},
	{match: "codex-mini", inputPer1M: 1.5, outputPer1M: 6.0, cacheReadPer1M: 0.375, cacheWrite1M: 1.5},
	{match: "codex", inputPer1M: 2.0, outputPer1M: 8.0, cacheReadPer1M: 0.5, cacheWrite1M: 2.0},
	{match: "o4-mini", inputPer1M: 1.1, outputPer1M: 4.4, cacheReadPer1M: 0.275, cacheWrite1M: 1.1},
	{match: "o3", inputPer1M: 2.0, outputPer1M: 8.0, cacheReadPer1M: 0.5, cacheWrite1M: 2.0},
	{match: "gpt-4.1-mini", inputPer1M: 0.4, outputPer1M: 1.6, cacheReadPer1M: 0.1, cacheWrite1M: 0.4},
	{match: "gpt-4.1", inputPer1M: 2.0, outputPer1M: 8.0, cacheReadPer1M: 0.5, cacheWrite1M: 2.0},
	{match: "neon", inputPer1M: 2.5, outputPer1M: 12.0, cacheReadPer1M: 0.25, cacheWrite1M: 2.5},
	{match: "carbon", inputPer1M: 1.25, outputPer1M: 8.0, cacheReadPer1M: 0.15, cacheWrite1M: 1.25},
	{match: "hydrogen", inputPer1M: 0.5, outputPer1M: 2.5, cacheReadPer1M: 0.06, cacheWrite1M: 0.5},
	{match: "argon", inputPer1M: 2.5, outputPer1M: 12.0, cacheReadPer1M: 0.25, cacheWrite1M: 2.5},
	{match: "gemini-4", inputPer1M: 2.5, outputPer1M: 12.0, cacheReadPer1M: 0.25, cacheWrite1M: 2.5},
	{match: "gemini-3-flash", inputPer1M: 0.25, outputPer1M: 1.0, cacheReadPer1M: 0.06, cacheWrite1M: 0.25},
	{match: "gemini-3", inputPer1M: 1.25, outputPer1M: 10.0, cacheReadPer1M: 0.31, cacheWrite1M: 1.25},
	{match: "gemini-2.5-pro", inputPer1M: 1.25, outputPer1M: 10.0, cacheReadPer1M: 0.31, cacheWrite1M: 1.25},
	{match: "gemini-2.5-flash", inputPer1M: 0.15, outputPer1M: 0.6, cacheReadPer1M: 0.0375, cacheWrite1M: 0.15},
	{match: "gemini", inputPer1M: 0.5, outputPer1M: 2.5, cacheReadPer1M: 0.1, cacheWrite1M: 0.5},
	{match: "deepseek-r1", inputPer1M: 0.55, outputPer1M: 2.19, cacheReadPer1M: 0.14, cacheWrite1M: 0.55},
	{match: "deepseek", inputPer1M: 0.27, outputPer1M: 1.10, cacheReadPer1M: 0.07, cacheWrite1M: 0.27},
	{match: "kimi", inputPer1M: 0.6, outputPer1M: 2.5, cacheReadPer1M: 0.15, cacheWrite1M: 0.6},
	{match: "glm", inputPer1M: 0.5, outputPer1M: 2.0, cacheReadPer1M: 0.1, cacheWrite1M: 0.5},
}

func usageLookupPrice(model string) usageModelPrice {
	if cached, ok := usageLookupCachedCatalogPrice(model); ok {
		return cached
	}
	norm := strings.ToLower(strings.TrimSpace(model))
	for _, p := range usagePricingTable {
		if strings.Contains(norm, p.match) {
			return p
		}
	}
	return usageModelPrice{inputPer1M: 1.0, outputPer1M: 4.0, cacheReadPer1M: 0.1, cacheWrite1M: 1.0}
}

func usageEstimateCostUSD(model string, uncachedIn, outTok, cacheRead, cacheWrite int64) float64 {
	p := usageLookupPrice(model)
	cost := (float64(uncachedIn)*p.inputPer1M +
		float64(outTok)*p.outputPer1M +
		float64(cacheRead)*p.cacheReadPer1M +
		float64(cacheWrite)*p.cacheWrite1M) / 1_000_000
	if cost < 0 || math.IsNaN(cost) || math.IsInf(cost, 0) {
		return 0
	}
	return cost
}

func usageEstimateCacheSavingsUSD(model string, cacheRead int64) float64 {
	if cacheRead <= 0 {
		return 0
	}
	p := usageLookupPrice(model)
	diff := p.inputPer1M - p.cacheReadPer1M
	if diff <= 0 {
		return 0
	}
	return float64(cacheRead) * diff / 1_000_000
}

type usageQuotaCard struct {
	Key          string
	Provider     Provider
	Title        string
	RemainingPct int
	PaceKey      string // "plenty" | "steady" | "fast" | "low"
	ResetText    string
	Tone         string // "success" | "warning" | "danger"
}

type usageAgentRow struct {
	Provider       Provider
	Name           string
	Installed      bool
	CostUSD        float64
	TotalTokens    int64
	Sessions       int
	HasLiveQuota   bool
	MinRemainingPc int
	QuotaTone      string
}

type usageBucketSegment struct {
	Provider Provider
	CostUSD  float64
	Tokens   int64
}

type usageTimeBucket struct {
	Start      time.Time
	Label      string
	FullLabel  string
	TotalCost  float64
	TotalToks  int64
	Segments   []usageBucketSegment
	ActiveProv Provider
}

type usageModelSummary struct {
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

type usageBudgetSettings struct {
	DailyUSD        float64
	MonthlyUSD      float64
	AlertThresholdP float64
	ScanLocalLogs   bool
}

type usageModalReport struct {
	RangeIdx       int
	MetricIdx      int
	ScopeRepoID    string
	SelectedAgent  Provider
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
	Budget         usageBudgetSettings
	Agents         []usageAgentRow
	ActiveLegend   []Provider
	Buckets        []usageTimeBucket
	Models         []usageModelSummary
	QuotaCards     []usageQuotaCard
	NoQuotaAgents  []string
	IsUpdating     bool
}

// isQuotaMonitorPluginEnabled reports whether the official Quota & Cost plugin
// is installed, enabled, and not suppressed by Safe Mode.
func (a *App) isQuotaMonitorPluginEnabled() bool {
	if a == nil || a.Plugins == nil || a.cachedPluginSafeMode() {
		return false
	}
	for _, pl := range a.cachedInstalledPlugins() {
		if pl.ID == quotaMonitorPluginID && pl.Enabled {
			return true
		}
	}
	return false
}

func (a *App) quotaMonitorBudgetSettings() usageBudgetSettings {
	cfg := usageBudgetSettings{
		DailyUSD:        20,
		MonthlyUSD:      300,
		AlertThresholdP: 80,
		ScanLocalLogs:   true,
	}
	if a == nil || a.Plugins == nil {
		return cfg
	}
	for _, pl := range a.cachedInstalledPlugins() {
		if pl.ID != quotaMonitorPluginID {
			continue
		}
		if pl.ConfigPlain == nil {
			break
		}
		if v, ok := anyToFloat64(pl.ConfigPlain["daily_budget_usd"]); ok && v >= 0 {
			cfg.DailyUSD = v
		}
		if v, ok := anyToFloat64(pl.ConfigPlain["monthly_budget_usd"]); ok && v >= 0 {
			cfg.MonthlyUSD = v
		}
		if v, ok := anyToFloat64(pl.ConfigPlain["alert_threshold_pct"]); ok && v > 0 && v <= 100 {
			cfg.AlertThresholdP = v
		}
		if b, ok := pl.ConfigPlain["scan_local_logs"].(bool); ok {
			cfg.ScanLocalLogs = b
		}
		break
	}
	return cfg
}

func anyToFloat64(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
		return f, err == nil
	default:
		return 0, false
	}
}

// probeUsageModalQuotas triggers live quota refreshes for installed quota-capable
// providers (Antigravity, Codex, Claude) when the Usage & Quota modal opens or
// the user clicks refresh. Safe in headless tests (no-op when Win==nil && read==nil).
func (a *App) probeUsageModalQuotas(force bool) {
	if a.quota.closed {
		return
	}
	read := a.quota.read
	if read == nil {
		if a.Win == nil {
			return
		}
		read = a.providerRegistry().ReadQuota
	}
	now := time.Now()
	started := false
	for _, model := range a.providerCatalog() {
		p := model.Provider
		status := a.CLIStatus[agent.Provider(p)]
		if !status.Installed || !a.providerRegistry().SupportsQuota(agent.Provider(p)) {
			continue
		}
		entry := a.quota.entries[p]
		if entry != nil && entry.cancel != nil {
			continue
		}
		if !force && entry != nil && entry.err == nil && now.Sub(entry.checkedAt) < 5*time.Minute {
			continue
		}
		if a.quota.retryAt[p].After(now) {
			continue
		}
		status.Provider = agent.Provider(p)
		a.probeAgentQuota(status, entry, read)
		started = true
	}
	if started {
		a.markUsageModal()
	}
}

// refreshUsageModalLocalScan incrementally parses local CLI logs off the UI thread.
func (a *App) refreshUsageModalLocalScan(force bool) {
	budget := a.quotaMonitorBudgetSettings()
	if !budget.ScanLocalLogs {
		a.UsageModal.scanMu.Lock()
		a.UsageModal.localEvents = nil
		a.UsageModal.localScanned = true
		a.UsageModal.scanMu.Unlock()
		return
	}
	home := strings.TrimSpace(a.UsageModal.localHomeHook)
	if home == "" {
		if a.Win == nil {
			// Headless tests stay fast and isolated from developer's real ~/.claude logs.
			return
		}
		home, _ = os.UserHomeDir()
	}
	if home == "" {
		return
	}

	a.UsageModal.scanMu.Lock()
	if a.UsageModal.localScanning || (!force && a.UsageModal.localScanned && time.Since(a.UsageModal.LastUpdated) < 2*time.Minute) {
		a.UsageModal.scanMu.Unlock()
		return
	}
	a.UsageModal.localScanning = true
	a.UsageModal.ScanningLocal = true
	prevCache := make(map[string]localUsageFileCache, len(a.UsageModal.localCache))
	for k, v := range a.UsageModal.localCache {
		prevCache[k] = v
	}
	a.UsageModal.scanMu.Unlock()

	runScan := func() {
		events, nextCache := scanLocalCLIUsageLogs(home, prevCache)
		a.UsageModal.scanMu.Lock()
		a.UsageModal.localEvents = events
		a.UsageModal.localCache = nextCache
		a.UsageModal.localScanned = true
		a.UsageModal.localScanning = false
		a.UsageModal.scanMu.Unlock()
		finish := func() {
			a.UsageModal.ScanningLocal = false
			a.UsageModal.LastUpdated = time.Now()
			a.markUsageModal()
		}
		if a.Win != nil {
			a.postOnUI(finish)
		} else {
			finish()
		}
	}

	if a.Win != nil {
		go runScan()
	} else {
		runScan()
	}
}

func (a *App) buildUsageModalReport(now time.Time) usageModalReport {
	rangeIdx := a.UsageModal.RangeIdx
	if rangeIdx < usageRange24h || rangeIdx > usageRange90d {
		rangeIdx = usageRange24h
	}
	metricIdx := a.UsageModal.MetricIdx
	if metricIdx != usageMetricTokens {
		metricIdx = usageMetricCost
	}
	scope := a.UsageModal.ScopeRepoID
	selected := a.UsageModal.SelectedAgent

	budget := a.quotaMonitorBudgetSettings()
	rep := usageModalReport{
		RangeIdx:      rangeIdx,
		MetricIdx:     metricIdx,
		ScopeRepoID:   scope,
		SelectedAgent: selected,
		Budget:        budget,
		IsUpdating:    a.UsageModal.ScanningLocal,
	}

	// Collect events from MyCode threads + local CLI logs (deduplicated by session key when overlapping).
	records := a.collectAllUsageRecords(now, budget.ScanLocalLogs)

	// Window start & buckets.
	var cutoff time.Time
	var buckets []usageTimeBucket
	loc := now.Location()
	switch rangeIdx {
	case usageRange24h:
		endHour := time.Date(now.Year(), now.Month(), now.Day(), now.Hour(), 0, 0, 0, loc)
		cutoff = endHour.Add(-23 * time.Hour)
		buckets = make([]usageTimeBucket, 24)
		for i := range buckets {
			ts := cutoff.Add(time.Duration(i) * time.Hour)
			buckets[i] = usageTimeBucket{
				Start:     ts,
				Label:     formatHourAxisLabel(ts),
				FullLabel: ts.Format("01-02 15:00"),
			}
		}
	case usageRange7d:
		today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
		cutoff = today.AddDate(0, 0, -6)
		buckets = make([]usageTimeBucket, 7)
		for i := range buckets {
			ts := cutoff.AddDate(0, 0, i)
			buckets[i] = usageTimeBucket{
				Start:     ts,
				Label:     ts.Format("01/02"),
				FullLabel: ts.Format("2006-01-02"),
			}
		}
	case usageRange30d:
		today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
		cutoff = today.AddDate(0, 0, -29)
		buckets = make([]usageTimeBucket, 30)
		for i := range buckets {
			ts := cutoff.AddDate(0, 0, i)
			buckets[i] = usageTimeBucket{
				Start:     ts,
				Label:     ts.Format("01/02"),
				FullLabel: ts.Format("2006-01-02"),
			}
		}
	default: // usageRange90d: 30 buckets of 3 days each for clean visual density
		today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
		cutoff = today.AddDate(0, 0, -89)
		buckets = make([]usageTimeBucket, 30)
		for i := range buckets {
			ts := cutoff.AddDate(0, 0, i*3)
			buckets[i] = usageTimeBucket{
				Start:     ts,
				Label:     ts.Format("01/02"),
				FullLabel: ts.Format("01/02") + " – " + ts.AddDate(0, 0, 2).Format("01/02"),
			}
		}
	}

	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	thirtyStart := todayStart.AddDate(0, 0, -29)

	// Per-agent accumulators (for left sidebar rail — always scoped by project & timeframe, independent of SelectedAgent).
	type agentAcc struct {
		cost     float64
		tokens   int64
		sessions map[string]bool
	}
	agentMap := make(map[Provider]*agentAcc)
	ensureAgentAcc := func(p Provider) *agentAcc {
		if acc, ok := agentMap[p]; ok {
			return acc
		}
		acc := &agentAcc{sessions: make(map[string]bool)}
		agentMap[p] = acc
		return acc
	}

	// Selected view accumulators.
	selectedSessions := make(map[string]bool)
	bucketProvCost := make([]map[Provider]float64, len(buckets))
	bucketProvToks := make([]map[Provider]int64, len(buckets))
	legendSeen := make(map[Provider]float64)
	type modelAcc struct {
		summary usageModelSummary
	}
	modelMap := make(map[string]*modelAcc)

	matchesScope := func(r usageRecord) bool {
		switch scope {
		case usageScopeAll:
			return true
		case usageScopeQuick:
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

		acc := ensureAgentAcc(r.Provider)
		acc.cost += r.CostUSD
		acc.tokens += recToks
		if r.SessionKey != "" {
			acc.sessions[r.SessionKey] = true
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

		// Assign to time bucket.
		bIdx := -1
		switch rangeIdx {
		case usageRange24h:
			h := int(localTS.Sub(cutoff) / time.Hour)
			if h >= 0 && h < len(buckets) {
				bIdx = h
			}
		case usageRange7d, usageRange30d:
			d := int(time.Date(localTS.Year(), localTS.Month(), localTS.Day(), 0, 0, 0, 0, loc).Sub(cutoff) / (24 * time.Hour))
			if d >= 0 && d < len(buckets) {
				bIdx = d
			}
		default: // 90d grouped in 3-day buckets
			d := int(time.Date(localTS.Year(), localTS.Month(), localTS.Day(), 0, 0, 0, 0, loc).Sub(cutoff) / (24 * time.Hour))
			if d >= 0 {
				bIdx = d / 3
				if bIdx >= len(buckets) {
					bIdx = len(buckets) - 1
				}
			}
		}
		if bIdx >= 0 && bIdx < len(buckets) {
			buckets[bIdx].TotalCost += r.CostUSD
			buckets[bIdx].TotalToks += recToks
			if bucketProvCost[bIdx] == nil {
				bucketProvCost[bIdx] = make(map[Provider]float64)
				bucketProvToks[bIdx] = make(map[Provider]int64)
			}
			bucketProvCost[bIdx][r.Provider] += r.CostUSD
			bucketProvToks[bIdx][r.Provider] += recToks
		}

		// Model breakdown.
		mName := strings.TrimSpace(r.Model)
		if mName == "" {
			mName = string(r.Provider)
		}
		mKey := string(r.Provider) + "\x00" + mName
		ma, ok := modelMap[mKey]
		if !ok {
			ma = &modelAcc{summary: usageModelSummary{Model: mName, Provider: r.Provider}}
			modelMap[mKey] = ma
		}
		ma.summary.Calls++
		ma.summary.UncachedIn += r.UncachedIn + r.CacheWrite
		ma.summary.CachedRead += r.CachedRead
		ma.summary.OutputTok += r.OutputTok
		ma.summary.TotalTokens += recToks
		ma.summary.CostUSD += r.CostUSD
		ma.summary.CacheSavings += r.CacheSaveUS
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
		if len(bucketProvCost[i]) == 0 {
			continue
		}
		var topProv Provider
		var topScore float64
		for _, p := range rep.ActiveLegend {
			c := bucketProvCost[i][p]
			t := bucketProvToks[i][p]
			if c > 0 || t > 0 {
				buckets[i].Segments = append(buckets[i].Segments, usageBucketSegment{
					Provider: p,
					CostUSD:  c,
					Tokens:   t,
				})
				sc := c
				if metricIdx == usageMetricTokens {
					sc = float64(t)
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
		ms := ma.summary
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

	// Build Agent rail list + Live Quota cards.
	coreOrder := []Provider{ProviderCodex, ProviderClaude, providerGeminiCLI, ProviderAntigravity}
	seenProviders := make(map[Provider]bool)
	orderedProviders := make([]Provider, 0, len(coreOrder)+len(agentMap))
	for _, p := range coreOrder {
		if a.CLIStatus[agent.Provider(p)].Installed || agentMap[p] != nil || a.quota.entries[p] != nil || a.quota.tracked[p] {
			orderedProviders = append(orderedProviders, p)
			seenProviders[p] = true
		}
	}
	for _, opt := range a.providerCatalog() {
		p := opt.Provider
		if seenProviders[p] {
			continue
		}
		if a.CLIStatus[agent.Provider(p)].Installed || agentMap[p] != nil || a.quota.entries[p] != nil {
			orderedProviders = append(orderedProviders, p)
			seenProviders[p] = true
		}
	}
	// Guarantee the 4 primary agents appear if nothing is installed/scanned yet so the modal stays informative.
	if len(orderedProviders) == 0 {
		orderedProviders = append(orderedProviders, coreOrder...)
	}

	for _, p := range orderedProviders {
		name := a.providerDisplayName(p)
		if p == providerGeminiCLI {
			name = "Gemini CLI"
		}
		if strings.TrimSpace(name) == "" {
			name = string(p)
		}
		row := usageAgentRow{
			Provider:  p,
			Name:      name,
			Installed: a.CLIStatus[agent.Provider(p)].Installed,
		}
		if acc := agentMap[p]; acc != nil {
			row.CostUSD = acc.cost
			row.TotalTokens = acc.tokens
			row.Sessions = len(acc.sessions)
		}
		entry := a.quota.entries[p]
		if entry != nil && entry.cancel != nil {
			rep.IsUpdating = true
		}
		if entry != nil && entry.err == nil && len(entry.reading.Windows) > 0 {
			row.HasLiveQuota = true
			minRem := 100
			for wi, w := range entry.reading.Windows {
				card := a.buildUsageQuotaCard(p, name, wi, w, now)
				if card.RemainingPct < minRem {
					minRem = card.RemainingPct
				}
				if selected == "" || selected == p {
					rep.QuotaCards = append(rep.QuotaCards, card)
				}
			}
			row.MinRemainingPc = minRem
			row.QuotaTone = quotaRemainingTone(minRem)
		} else if selected == "" || selected == p {
			rep.NoQuotaAgents = append(rep.NoQuotaAgents, name)
		}
		rep.Agents = append(rep.Agents, row)
	}

	return rep
}

func (a *App) buildUsageQuotaCard(p Provider, providerName string, idx int, w agent.QuotaWindow, now time.Time) usageQuotaCard {
	remFloat := math.Max(0, math.Min(100, 100-w.UsedPercent))
	remPct := int(math.Round(remFloat))
	period := usageShortPeriodLabel(a, w.Minutes)

	title := providerName
	if period != "" && strings.TrimSpace(w.Name) != "" {
		title = fmt.Sprintf("%s · %s · %s", providerName, period, strings.TrimSpace(w.Name))
	} else if period != "" {
		title = fmt.Sprintf("%s · %s", providerName, period)
	} else if strings.TrimSpace(w.Name) != "" {
		title = fmt.Sprintf("%s · %s", providerName, strings.TrimSpace(w.Name))
	}

	paceKey := "steady"
	switch {
	case remPct >= 95:
		paceKey = "plenty"
	case remPct < 15:
		paceKey = "low"
	default:
		if !w.ResetsAt.IsZero() && w.Minutes > 0 {
			leftMins := w.ResetsAt.Sub(now).Minutes()
			if leftMins > 0 {
				expectedRem := (leftMins / float64(w.Minutes)) * 100
				if float64(remPct) < expectedRem-18 {
					paceKey = "fast"
				}
			}
		} else if remPct < 45 {
			paceKey = "fast"
		}
	}

	resetText := ""
	if !w.ResetsAt.IsZero() {
		resetText = formatQuotaCountdown(a, w.ResetsAt.Sub(now))
	}

	return usageQuotaCard{
		Key:          fmt.Sprintf("uqc-%s-%d", p, idx),
		Provider:     p,
		Title:        title,
		RemainingPct: remPct,
		PaceKey:      paceKey,
		ResetText:    resetText,
		Tone:         quotaRemainingTone(remPct),
	}
}

func quotaRemainingTone(remPct int) string {
	switch {
	case remPct < 20:
		return "danger"
	case remPct < 50:
		return "warning"
	default:
		return "success"
	}
}

func usageShortPeriodLabel(a *App, minutes int) string {
	switch minutes {
	case 5 * 60:
		return "5h"
	case 24 * 60:
		return a.t("usageModal.periodDaily")
	case 7 * 24 * 60:
		return "Weekly"
	case 30 * 24 * 60:
		return a.t("usageModal.periodMonthly")
	case 0:
		return ""
	default:
		if minutes%60 == 0 {
			return fmt.Sprintf("%dh", minutes/60)
		}
		return fmt.Sprintf("%dm", minutes)
	}
}

func formatQuotaCountdown(a *App, d time.Duration) string {
	if d <= 5*time.Minute {
		return a.t("usageModal.resettingSoon")
	}
	totalMins := int(d.Minutes())
	days := totalMins / (60 * 24)
	hours := (totalMins % (60 * 24)) / 60
	mins := totalMins % 60
	switch {
	case days > 0:
		return fmt.Sprintf("%dd %dh", days, hours)
	case hours > 0:
		return fmt.Sprintf("%dh %dm", hours, mins)
	default:
		return fmt.Sprintf("%dm", mins)
	}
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

func (a *App) collectAllUsageRecords(now time.Time, includeLocalLogs bool) []usageRecord {
	var out []usageRecord
	mycodeSessionIDs := make(map[string]bool)

	for _, th := range a.Threads {
		if th == nil {
			continue
		}
		p := th.Provider
		if p == "" {
			p = ProviderClaude
		}
		if sid := strings.TrimSpace(th.SessionID); sid != "" {
			mycodeSessionIDs[sid] = true
		}
		threadTS := th.LastActiveAt
		if threadTS.IsZero() {
			threadTS = th.StartedAt
		}
		if threadTS.IsZero() {
			threadTS = now
		}
		isQuick := th.isQuickChat()

		for _, msg := range th.Messages {
			if msg == nil || msg.IsUser {
				continue
			}
			msgTS := msg.finishedAt
			if msgTS.IsZero() {
				msgTS = msg.startedAt
			}
			if msgTS.IsZero() {
				msgTS = threadTS
			}
			if len(msg.UsageSteps) > 0 {
				for _, st := range msg.UsageSteps {
					ts := msgTS
					if st.StartedAtUnix > 0 {
						ts = time.Unix(st.StartedAtUnix, 0)
					}
					mName := firstNonEmptyStr(st.Model, th.ModelID, th.ModelLabel)
					inTok := int64(max(0, st.InputTokens))
					cachedTok := int64(max(0, st.CachedTokens))
					outTok := int64(max(0, st.OutputTokens) + max(0, st.ThinkingTokens))
					totalTok := int64(max(0, st.TotalTokens))
					uncached := normalizeUncachedInput(inTok, cachedTok, outTok, totalTok)
					cost := st.CostUSD
					if cost <= 0 && (uncached > 0 || cachedTok > 0 || outTok > 0) {
						cost = usageEstimateCostUSD(mName, uncached, outTok, cachedTok, 0)
					}
					out = append(out, usageRecord{
						Timestamp:   ts,
						Provider:    p,
						Model:       mName,
						SessionKey:  th.ID,
						RepoID:      th.RepoID,
						IsQuick:     isQuick,
						FromMyCode:  true,
						UncachedIn:  uncached,
						CachedRead:  cachedTok,
						OutputTok:   outTok,
						CostUSD:     cost,
						CacheSaveUS: usageEstimateCacheSavingsUSD(mName, cachedTok),
					})
				}
				continue
			}
			if msg.Usage == nil {
				continue
			}
			u := msg.Usage
			if u.InputTokens <= 0 && u.OutputTokens <= 0 && u.CachedTokens <= 0 && u.ThinkingTokens <= 0 && u.TotalTokens <= 0 && u.CostUSD <= 0 {
				continue
			}
			mName := firstNonEmptyStr(th.ModelID, th.ModelLabel)
			inTok := int64(max(0, u.InputTokens))
			cachedTok := int64(max(0, u.CachedTokens))
			outTok := int64(max(0, u.OutputTokens) + max(0, u.ThinkingTokens))
			totalTok := int64(max(0, u.TotalTokens))
			uncached := normalizeUncachedInput(inTok, cachedTok, outTok, totalTok)
			cost := u.CostUSD
			if cost <= 0 && (uncached > 0 || cachedTok > 0 || outTok > 0) {
				cost = usageEstimateCostUSD(mName, uncached, outTok, cachedTok, 0)
			}
			out = append(out, usageRecord{
				Timestamp:   msgTS,
				Provider:    p,
				Model:       mName,
				SessionKey:  th.ID,
				RepoID:      th.RepoID,
				IsQuick:     isQuick,
				FromMyCode:  true,
				UncachedIn:  uncached,
				CachedRead:  cachedTok,
				OutputTok:   outTok,
				CostUSD:     cost,
				CacheSaveUS: usageEstimateCacheSavingsUSD(mName, cachedTok),
			})
		}
	}

	if includeLocalLogs {
		a.UsageModal.scanMu.Lock()
		local := append([]usageRecord(nil), a.UsageModal.localEvents...)
		a.UsageModal.scanMu.Unlock()
		for _, r := range local {
			if r.SessionKey != "" && mycodeSessionIDs[r.SessionKey] {
				continue
			}
			out = append(out, r)
		}
	}

	return out
}

func normalizeUncachedInput(inTok, cachedTok, outTok, totalTok int64) int64 {
	uncached := inTok
	if totalTok > 0 && inTok+outTok == totalTok && cachedTok > 0 && inTok >= cachedTok {
		uncached = inTok - cachedTok
	}
	if uncached < 0 {
		return 0
	}
	return uncached
}

func scanLocalCLIUsageLogs(home string, prev map[string]localUsageFileCache) ([]usageRecord, map[string]localUsageFileCache) {
	next := make(map[string]localUsageFileCache, len(prev))
	var all []usageRecord
	totalFiles := 0

	scanRoot := func(dir string, match func(string) bool, parse func(string) []usageRecord) {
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
			if totalFiles >= maxLocalUsageFiles {
				return filepath.SkipAll
			}
			if !match(strings.ToLower(d.Name())) {
				return nil
			}
			info, statErr := d.Info()
			if statErr != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxLocalUsageFileBytes {
				return nil
			}
			totalFiles++
			if cached, ok := prev[path]; ok && cached.size == info.Size() && cached.modTime.Equal(info.ModTime()) {
				next[path] = cached
				all = append(all, cached.events...)
				return nil
			}
			evs := parse(path)
			next[path] = localUsageFileCache{
				modTime: info.ModTime(),
				size:    info.Size(),
				events:  evs,
			}
			all = append(all, evs...)
			return nil
		})
	}

	scanRoot(filepath.Join(home, ".claude", "projects"),
		func(n string) bool { return strings.HasSuffix(n, ".jsonl") }, parseLocalClaudeJSONL)
	scanRoot(filepath.Join(home, ".codex", "sessions"),
		func(n string) bool { return strings.HasSuffix(n, ".jsonl") }, parseLocalCodexJSONL)
	scanRoot(filepath.Join(home, ".gemini"),
		func(n string) bool { return strings.HasSuffix(n, ".json") || strings.HasSuffix(n, ".jsonl") }, parseLocalGeminiLog)

	return all, next
}

func parseLocalClaudeJSONL(path string) []usageRecord {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	info, _ := f.Stat()
	fallbackTS := time.Now()
	if info != nil {
		fallbackTS = info.ModTime()
	}
	sessKey := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))

	var out []usageRecord
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.Contains(line, `"usage"`) {
			continue
		}
		var rec struct {
			Timestamp string `json:"timestamp"`
			SessionID string `json:"sessionId"`
			Message   struct {
				Model string `json:"model"`
				Usage struct {
					InputTokens  int64 `json:"input_tokens"`
					OutputTokens int64 `json:"output_tokens"`
					CacheCreate  int64 `json:"cache_creation_input_tokens"`
					CacheRead    int64 `json:"cache_read_input_tokens"`
				} `json:"usage"`
			} `json:"message"`
		}
		if json.Unmarshal([]byte(line), &rec) != nil {
			continue
		}
		u := rec.Message.Usage
		if u.InputTokens <= 0 && u.OutputTokens <= 0 && u.CacheRead <= 0 && u.CacheCreate <= 0 {
			continue
		}
		ts := fallbackTS
		if parsed, err := time.Parse(time.RFC3339Nano, rec.Timestamp); err == nil {
			ts = parsed
		}
		sid := sessKey
		if strings.TrimSpace(rec.SessionID) != "" {
			sid = strings.TrimSpace(rec.SessionID)
		}
		m := strings.TrimSpace(rec.Message.Model)
		out = append(out, usageRecord{
			Timestamp:   ts,
			Provider:    ProviderClaude,
			Model:       m,
			SessionKey:  sid,
			UncachedIn:  u.InputTokens,
			CachedRead:  u.CacheRead,
			CacheWrite:  u.CacheCreate,
			OutputTok:   u.OutputTokens,
			CostUSD:     usageEstimateCostUSD(m, u.InputTokens, u.OutputTokens, u.CacheRead, u.CacheCreate),
			CacheSaveUS: usageEstimateCacheSavingsUSD(m, u.CacheRead),
		})
	}
	return out
}

func parseLocalCodexJSONL(path string) []usageRecord {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	info, _ := f.Stat()
	fallbackTS := time.Now()
	if info != nil {
		fallbackTS = info.ModTime()
	}
	sessKey := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))

	var out []usageRecord
	currentModel := "gpt-5.3-codex"
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if strings.Contains(line, `"turn_context"`) || strings.Contains(line, `"session_meta"`) {
			var meta struct {
				Payload struct {
					Model string `json:"model"`
					ID    string `json:"id"`
				} `json:"payload"`
			}
			if json.Unmarshal([]byte(line), &meta) == nil {
				if strings.TrimSpace(meta.Payload.Model) != "" {
					currentModel = strings.TrimSpace(meta.Payload.Model)
				}
				if strings.TrimSpace(meta.Payload.ID) != "" {
					sessKey = strings.TrimSpace(meta.Payload.ID)
				}
			}
		}
		if !strings.Contains(line, `"token_count"`) {
			continue
		}
		var rec struct {
			Timestamp string `json:"timestamp"`
			Payload   struct {
				Type string `json:"type"`
				Info struct {
					LastTokenUsage struct {
						InputTokens  int64 `json:"input_tokens"`
						CachedTokens int64 `json:"cached_input_tokens"`
						OutputTokens int64 `json:"output_tokens"`
						ReasonTokens int64 `json:"reasoning_output_tokens"`
					} `json:"last_token_usage"`
				} `json:"info"`
			} `json:"payload"`
		}
		if json.Unmarshal([]byte(line), &rec) != nil || rec.Payload.Type != "token_count" {
			continue
		}
		u := rec.Payload.Info.LastTokenUsage
		if u.InputTokens <= 0 && u.OutputTokens <= 0 && u.CachedTokens <= 0 {
			continue
		}
		ts := fallbackTS
		if parsed, err := time.Parse(time.RFC3339Nano, rec.Timestamp); err == nil {
			ts = parsed
		}
		uncached := u.InputTokens - u.CachedTokens
		if uncached < 0 {
			uncached = 0
		}
		outTok := u.OutputTokens + u.ReasonTokens
		out = append(out, usageRecord{
			Timestamp:   ts,
			Provider:    ProviderCodex,
			Model:       currentModel,
			SessionKey:  sessKey,
			UncachedIn:  uncached,
			CachedRead:  u.CachedTokens,
			OutputTok:   outTok,
			CostUSD:     usageEstimateCostUSD(currentModel, uncached, outTok, u.CachedTokens, 0),
			CacheSaveUS: usageEstimateCacheSavingsUSD(currentModel, u.CachedTokens),
		})
	}
	return out
}

func parseLocalGeminiLog(path string) []usageRecord {
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		return nil
	}
	if !strings.Contains(string(data), "tokens") && !strings.Contains(string(data), "usageMetadata") {
		return nil
	}
	info, _ := os.Stat(path)
	fallbackTS := time.Now()
	if info != nil {
		fallbackTS = info.ModTime()
	}
	sessKey := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))

	var doc struct {
		SessionID string `json:"sessionId"`
		Messages  []struct {
			Timestamp string `json:"timestamp"`
			Model     string `json:"model"`
			Tokens    *struct {
				Input    int64 `json:"input"`
				Output   int64 `json:"output"`
				Cached   int64 `json:"cached"`
				Thoughts int64 `json:"thoughts"`
			} `json:"tokens"`
		} `json:"messages"`
	}
	if json.Unmarshal(data, &doc) != nil || len(doc.Messages) == 0 {
		return nil
	}
	if strings.TrimSpace(doc.SessionID) != "" {
		sessKey = strings.TrimSpace(doc.SessionID)
	}
	var out []usageRecord
	for _, m := range doc.Messages {
		if m.Tokens == nil {
			continue
		}
		if m.Tokens.Input <= 0 && m.Tokens.Output <= 0 && m.Tokens.Cached <= 0 {
			continue
		}
		ts := fallbackTS
		if parsed, err := time.Parse(time.RFC3339Nano, m.Timestamp); err == nil {
			ts = parsed
		}
		uncached := m.Tokens.Input - m.Tokens.Cached
		if uncached < 0 {
			uncached = 0
		}
		outTok := m.Tokens.Output + m.Tokens.Thoughts
		model := firstNonEmptyStr(m.Model, "gemini-2.5-pro")
		out = append(out, usageRecord{
			Timestamp:   ts,
			Provider:    providerGeminiCLI,
			Model:       model,
			SessionKey:  sessKey,
			UncachedIn:  uncached,
			CachedRead:  m.Tokens.Cached,
			OutputTok:   outTok,
			CostUSD:     usageEstimateCostUSD(model, uncached, outTok, m.Tokens.Cached, 0),
			CacheSaveUS: usageEstimateCacheSavingsUSD(model, m.Tokens.Cached),
		})
	}
	return out
}

func formatUsageCompactTokens(n int64) string {
	switch {
	case n >= 1_000_000_000:
		return fmt.Sprintf("%.2fB", float64(n)/1_000_000_000)
	case n >= 100_000_000:
		return fmt.Sprintf("%.0fM", float64(n)/1_000_000)
	case n >= 10_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000_000:
		return fmt.Sprintf("%.2fM", float64(n)/1_000_000)
	case n >= 10_000:
		return fmt.Sprintf("%.1fK", float64(n)/1_000)
	case n >= 1_000:
		return fmt.Sprintf("%.2fK", float64(n)/1_000)
	default:
		if n < 0 {
			n = 0
		}
		return fmt.Sprintf("%d", n)
	}
}

func formatUsageUSD(v float64) string {
	if v <= 0 {
		return "$0.00"
	}
	if v < 0.01 {
		return fmt.Sprintf("$%.4f", v)
	}
	if v >= 1000 {
		// Comma-grouped thousands (e.g., $1,338.78) matching Screenshot 3!
		whole := int64(v)
		frac := fmt.Sprintf("%.2f", v-float64(whole))
		if len(frac) > 1 {
			frac = frac[1:] // ".78"
		}
		return "$" + formatCommaInt(whole) + frac
	}
	return fmt.Sprintf("$%.2f", v)
}

func formatCommaInt(n int64) string {
	s := strconv.FormatInt(n, 10)
	if len(s) <= 3 {
		return s
	}
	var b strings.Builder
	rem := len(s) % 3
	if rem > 0 {
		b.WriteString(s[:rem])
		if len(s) > rem {
			b.WriteByte(',')
		}
	}
	for i := rem; i < len(s); i += 3 {
		if i > rem {
			b.WriteByte(',')
		}
		b.WriteString(s[i : i+3])
	}
	return b.String()
}
