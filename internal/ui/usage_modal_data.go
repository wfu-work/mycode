package mycodeui

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"mycode/internal/agent"
	"mycode/internal/ui/usage"

	"github.com/egoist/mygo/ui"
	"github.com/wfu/mycode/sdk/plugin-go/sessionlog"
)

const (
	quotaMonitorPluginID  = "mycode-quota-monitor"
	quotaMonitorPageRoute = "quota"
	providerGeminiCLI     = Provider("gemini")
	usageScopeAll         = usage.ScopeAll
	usageScopeQuick       = usage.ScopeQuick
	usageRange24h         = usage.Range24h
	usageRange7d          = usage.Range7d
	usageRange30d         = usage.Range30d
	usageRange90d         = usage.Range90d
	usageMetricCost       = usage.MetricCost
	usageMetricTokens     = usage.MetricTokens

	maxLocalUsageFiles = 1200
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

type localUsageFileCache = sessionlog.CachedUsageFile

type usageRecord = usage.Record[Provider]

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

type usageBudgetSettings struct {
	DailyUSD        float64
	MonthlyUSD      float64
	AlertThresholdP float64
	ScanLocalLogs   bool
}

type usageModalReport struct {
	usage.Report[Provider]
	Budget        usageBudgetSettings
	Agents        []usageAgentRow
	QuotaCards    []usageQuotaCard
	NoQuotaAgents []string
	IsUpdating    bool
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

// refreshUsageModalLocalScan retrieves local CLI usage records off the UI thread,
// delegating to mycode-quota-monitor's cached `usage.scan` RPC when active to avoid
// redundant dual-process disk scans, and safely falling back to shared sessionlog
// scanning when the plugin is unavailable or a test home override is configured.
func (a *App) refreshUsageModalLocalScan(force bool) {
	budget := a.quotaMonitorBudgetSettings()
	if !budget.ScanLocalLogs {
		a.UsageModal.scanMu.Lock()
		a.UsageModal.localEvents = nil
		a.UsageModal.localScanned = true
		a.UsageModal.scanMu.Unlock()
		return
	}
	homeHook := strings.TrimSpace(a.UsageModal.localHomeHook)
	usePluginRPC := homeHook == "" && a.pluginManager() != nil && a.pluginManager().HasActivePlugin(quotaMonitorPluginID)
	home := homeHook
	if home == "" && a.Win != nil {
		home, _ = os.UserHomeDir()
	}
	if !usePluginRPC && home == "" {
		// Headless tests without a home override or plugin RPC stay fast and isolated.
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
		var events []usageRecord
		nextCache := prevCache
		scanned := false
		if usePluginRPC {
			if rpcEvents, ok := a.fetchLocalUsageFromQuotaPlugin(force); ok {
				events = rpcEvents
				scanned = true
			}
		}
		if !scanned && home != "" {
			events, nextCache = scanLocalCLIUsageLogs(home, prevCache)
			scanned = true
		}
		a.UsageModal.scanMu.Lock()
		if scanned {
			a.UsageModal.localEvents = events
			a.UsageModal.localCache = nextCache
			a.UsageModal.localScanned = true
		}
		a.UsageModal.localScanning = false
		a.UsageModal.scanMu.Unlock()
		finish := func() {
			a.UsageModal.ScanningLocal = false
			if scanned {
				a.UsageModal.LastUpdated = time.Now()
				a.markUsageModal()
			}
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

func (a *App) fetchLocalUsageFromQuotaPlugin(force bool) ([]usageRecord, bool) {
	pm := a.pluginManager()
	if pm == nil || !pm.HasActivePlugin(quotaMonitorPluginID) {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	raw, err := pm.CallPluginRPC(ctx, quotaMonitorPluginID, "usage.scan", map[string]any{"force": force})
	if err != nil || len(raw) == 0 {
		return nil, false
	}
	var resp struct {
		Events []sessionlog.UsageEvent `json:"events"`
	}
	if json.Unmarshal(raw, &resp) != nil {
		return nil, false
	}
	return usageRecordsFromSessionEvents(resp.Events), true
}

func (a *App) buildUsageModalReport(now time.Time) usageModalReport {
	budget := a.quotaMonitorBudgetSettings()
	records := a.collectAllUsageRecords(now, budget.ScanLocalLogs)
	selected := a.UsageModal.SelectedAgent
	rep := usageModalReport{
		Report: usage.Aggregate(now, records, usage.Filter[Provider]{
			RangeIdx:      a.UsageModal.RangeIdx,
			MetricIdx:     a.UsageModal.MetricIdx,
			ScopeRepoID:   a.UsageModal.ScopeRepoID,
			SelectedAgent: selected,
		}),
		Budget:     budget,
		IsUpdating: a.UsageModal.ScanningLocal,
	}
	agentMap := rep.ByProvider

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
			row.CostUSD = acc.CostUSD
			row.TotalTokens = acc.TotalTokens
			row.Sessions = acc.Sessions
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

		for _, msg := range usageMessages(th) {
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
					uncached := usage.UncachedInput(inTok, cachedTok, outTok, totalTok)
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
			uncached := usage.UncachedInput(inTok, cachedTok, outTok, totalTok)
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

func scanLocalCLIUsageLogs(home string, prev map[string]localUsageFileCache) ([]usageRecord, map[string]localUsageFileCache) {
	events, next, _ := sessionlog.ScanLocalUsageLogs(home, prev, maxLocalUsageFiles)
	return usageRecordsFromSessionEvents(events), next
}

func usageRecordsFromSessionEvents(events []sessionlog.UsageEvent) []usageRecord {
	if len(events) == 0 {
		return nil
	}
	out := make([]usageRecord, 0, len(events))
	seen := make(map[string]bool, len(events))
	for _, ev := range events {
		if ev.DedupKey != "" {
			if seen[ev.DedupKey] {
				continue
			}
			seen[ev.DedupKey] = true
		}
		prov := Provider(strings.ToLower(strings.TrimSpace(ev.Provider)))
		switch prov {
		case "claude":
			prov = ProviderClaude
		case "codex":
			prov = ProviderCodex
		case "gemini":
			prov = providerGeminiCLI
		}
		uncached := ev.Input
		if prov == providerGeminiCLI && ev.CacheRead > 0 {
			uncached = max(int64(0), ev.Input-ev.CacheRead)
		}
		cost := ev.CostUSD
		if cost <= 0 {
			cost = usageEstimateCostUSD(ev.Model, uncached, ev.Output, ev.CacheRead, ev.CacheWrite)
		}
		out = append(out, usageRecord{
			Timestamp:   ev.Timestamp,
			Provider:    prov,
			Model:       strings.TrimSpace(ev.Model),
			SessionKey:  strings.TrimSpace(ev.SessionID),
			UncachedIn:  uncached,
			CachedRead:  ev.CacheRead,
			CacheWrite:  ev.CacheWrite,
			OutputTok:   ev.Output,
			CostUSD:     cost,
			CacheSaveUS: usageEstimateCacheSavingsUSD(ev.Model, ev.CacheRead),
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
