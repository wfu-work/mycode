package mycodeui

import (
	"context"
	"errors"
	"time"

	"mycode/internal/agent"
)

const quotaPollInterval = 15 * time.Minute

const (
	quotaPeriodWeekly  = "weekly"
	quotaPeriod5h      = "5h"
	quotaPeriodDaily   = "daily"
	quotaPeriodMonthly = "monthly"

	quotaMetricRemaining = "remaining"
	quotaMetricUsed      = "used"
)

var quotaTopBarPeriodOrder = []string{
	quotaPeriodWeekly,
	quotaPeriod5h,
	quotaPeriodDaily,
	quotaPeriodMonthly,
}

type quotaEntry struct {
	cliPath   string
	reading   agent.Quota
	checkedAt time.Time
	err       error
	cancel    context.CancelFunc
}

type quotaState struct {
	tracked          map[Provider]bool
	entries          map[Provider]*quotaEntry
	retryAt          map[Provider]time.Time
	topBarWindows    []string
	topBarWindowsSet bool
	topBarMetric     string
	read             func(context.Context, agent.CLIStatus) (agent.Quota, error)
	timer            *time.Timer
	timerRevision    uint64
	closed           bool
}

func normalizeQuotaTopBarWindows(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	want := make(map[string]bool, len(raw))
	for _, k := range raw {
		want[k] = true
	}
	out := make([]string, 0, len(want))
	for _, k := range quotaTopBarPeriodOrder {
		if want[k] {
			out = append(out, k)
		}
	}
	return out
}

func normalizeQuotaTopBarMetric(raw string) string {
	if raw == quotaMetricUsed {
		return quotaMetricUsed
	}
	return quotaMetricRemaining
}

// effectiveQuotaTopBarWindows returns the ordered list of quota periods shown
// beside the top-bar gauge icon. Defaults to Weekly until the user customizes it.
func (a *App) effectiveQuotaTopBarWindows() []string {
	if !a.quota.topBarWindowsSet && len(a.quota.topBarWindows) == 0 {
		return []string{quotaPeriodWeekly}
	}
	return normalizeQuotaTopBarWindows(a.quota.topBarWindows)
}

func (a *App) isQuotaTopBarWindowSelected(period string) bool {
	for _, k := range a.effectiveQuotaTopBarWindows() {
		if k == period {
			return true
		}
	}
	return false
}

func (a *App) toggleQuotaTopBarWindow(period string) {
	cur := a.effectiveQuotaTopBarWindows()
	nextMap := make(map[string]bool, len(cur)+1)
	for _, k := range cur {
		nextMap[k] = true
	}
	if nextMap[period] {
		delete(nextMap, period)
	} else {
		nextMap[period] = true
	}
	next := make([]string, 0, len(nextMap))
	for _, k := range quotaTopBarPeriodOrder {
		if nextMap[k] {
			next = append(next, k)
		}
	}
	a.quota.topBarWindows = next
	a.quota.topBarWindowsSet = true
	a.events().Publish("quotas.updated", nil)
	a.SaveSettings()
	a.markSettings()
	a.markTabs()
}

func (a *App) effectiveQuotaTopBarMetric() string {
	return normalizeQuotaTopBarMetric(a.quota.topBarMetric)
}

func (a *App) setQuotaTopBarMetric(metric string) {
	norm := normalizeQuotaTopBarMetric(metric)
	if a.effectiveQuotaTopBarMetric() == norm && a.quota.topBarMetric == norm {
		return
	}
	a.quota.topBarMetric = norm
	a.events().Publish("quotas.updated", nil)
	a.SaveSettings()
	a.markSettings()
	a.markTabs()
}

// StartQuotaPolling loads readings for opted-in agents after the main window is able to receive updates.
func (a *App) StartQuotaPolling() {
	a.refreshAgentQuotas(false)
}

func (a *App) setAgentQuotaTracking(provider Provider, enabled bool) {
	if enabled == a.quota.tracked[provider] || a.quota.closed || (enabled && !a.providerRegistry().SupportsQuota(agent.Provider(provider))) {
		return
	}
	if enabled {
		if a.quota.tracked == nil {
			a.quota.tracked = make(map[Provider]bool)
		}
		a.quota.tracked[provider] = true
	} else {
		delete(a.quota.tracked, provider)
		a.clearAgentQuota(provider)
	}
	a.SaveSettings()
	a.refreshAgentQuotas(false)
	a.markSettings()
	a.markChat()
	a.events().Publish("quotas.updated", nil)
}

func (a *App) clearAgentQuota(provider Provider) {
	entry := a.quota.entries[provider]
	if entry != nil && entry.cancel != nil {
		entry.cancel()
	}
	delete(a.quota.entries, provider)
	if provider == ProviderCodex {
		for _, th := range a.Threads {
			th.resumeOnQuota = false
		}
	}
}

func (a *App) resolveQuotaReader() func(context.Context, agent.CLIStatus) (agent.Quota, error) {
	if a.quota.closed {
		return nil
	}
	if a.quota.read != nil {
		return a.quota.read
	}
	if a.Win == nil {
		return nil
	}
	return a.providerRegistry().ReadQuota
}

func (a *App) maybeProbeAgentQuota(
	p Provider,
	force bool,
	now time.Time,
	read func(context.Context, agent.CLIStatus) (agent.Quota, error),
) (started bool, nextDue time.Time) {
	status := a.CLIStatus[agent.Provider(p)]
	entry := a.quota.entries[p]
	eligible := a.quota.tracked[p] && status.Installed
	if entry != nil && (!eligible || entry.cliPath != status.Path) {
		a.clearAgentQuota(p)
		entry = nil
	}
	if !eligible || (entry != nil && entry.cancel != nil) {
		return false, time.Time{}
	}

	due := a.quota.retryAt[p]
	if !force && entry != nil {
		if regular := entry.checkedAt.Add(quotaPollInterval); regular.After(due) {
			due = regular
		}
	}
	if due.After(now) {
		return false, due
	}

	delete(a.quota.retryAt, p)
	status.Provider = agent.Provider(p)
	a.probeAgentQuota(status, entry, read)
	return true, time.Time{}
}

func (a *App) refreshAgentQuota(p Provider, force bool) {
	read := a.resolveQuotaReader()
	if read == nil {
		return
	}
	if started, _ := a.maybeProbeAgentQuota(p, force, time.Now(), read); started {
		a.markSettings()
	}
}

func (a *App) refreshAgentQuotas(force bool) {
	read := a.resolveQuotaReader()
	if read == nil {
		return
	}
	now := time.Now()
	var soonest time.Time
	started := false
	for _, model := range a.providerCatalog() {
		ok, due := a.maybeProbeAgentQuota(model.Provider, force, now, read)
		if ok {
			started = true
		} else if !due.IsZero() && (soonest.IsZero() || due.Before(soonest)) {
			soonest = due
		}
	}
	a.scheduleQuotaPoll(soonest)
	if started {
		a.markSettings()
	}
}

func (a *App) probeAgentQuota(status agent.CLIStatus, previous *quotaEntry, read func(context.Context, agent.CLIStatus) (agent.Quota, error)) {
	p := Provider(status.Provider)
	ctx, cancel := context.WithTimeout(context.Background(), 32*time.Second)
	entry := &quotaEntry{cliPath: status.Path, cancel: cancel}
	if previous != nil {
		entry.reading = previous.reading
		entry.checkedAt = previous.checkedAt
	}
	if a.quota.entries == nil {
		a.quota.entries = make(map[Provider]*quotaEntry)
	}
	a.quota.entries[p] = entry
	go func() {
		reading, err := read(ctx, status)
		cancel()
		a.postOnUI(func() {
			// A disabled agent may be re-enabled before its canceled request returns.
			if a.quota.entries[p] != entry {
				return
			}
			entry.cancel = nil
			entry.reading = reading
			entry.err = err
			entry.checkedAt = time.Now()
			if p == ProviderCodex && err == nil {
				a.resumeLimitedGoals(reading)
			}
			var limited *agent.QuotaRateLimit
			if errors.As(err, &limited) {
				if a.quota.retryAt == nil {
					a.quota.retryAt = make(map[Provider]time.Time)
				}
				// Keep cooldowns even while tracking is disabled.
				a.quota.retryAt[p] = limited.RetryAt
			}
			a.refreshAgentQuotas(false)
			a.markSettings()
			a.events().Publish("quotas.updated", nil)
		})
	}()
}

func (a *App) scheduleQuotaPoll(next time.Time) {
	a.quota.timerRevision++
	if a.quota.timer != nil {
		a.quota.timer.Stop()
		a.quota.timer = nil
	}
	if next.IsZero() {
		return
	}
	// A timer that already posted to the UI can outlive Stop.
	revision := a.quota.timerRevision
	a.quota.timer = time.AfterFunc(time.Until(next), func() {
		a.postOnUI(func() {
			if a.quota.timerRevision == revision {
				a.refreshAgentQuotas(false)
			}
		})
	})
}

func (a *App) closeQuotaPolling() {
	a.quota.closed = true
	a.scheduleQuotaPoll(time.Time{})
	for p := range a.quota.entries {
		a.clearAgentQuota(p)
	}
}
