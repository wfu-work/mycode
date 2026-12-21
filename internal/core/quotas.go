package core

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"mycode/internal/agent"
)

const engineQuotaCacheTTL = 15 * time.Minute

// AccountQuotasSnapshot is the wire DTO returned by GET /api/v1/quotas,
// exposing MyCode's built-in Account Usage telemetry to mobile clients.
type AccountQuotasSnapshot struct {
	Providers []AccountQuotaProvider `json:"providers"`
	TopBar    *QuotaTopBar           `json:"top_bar,omitempty"`
}

// QuotaTopBar lets a companion choose the same periods and metric for its
// own active session. Omitted by hosts without display preferences.
type QuotaTopBar struct {
	Periods []string `json:"periods"`
	Metric  string   `json:"metric"`
}

// AccountQuotaProvider describes one tracked agent provider's live quota state.
type AccountQuotaProvider struct {
	Provider  string               `json:"provider"`
	Name      string               `json:"name"`
	Installed bool                 `json:"installed"`
	Tracked   bool                 `json:"tracked"`
	Status    string               `json:"status"` // "ok", "loading", "unavailable", "failed", "rate_limited"
	Plan      string               `json:"plan,omitempty"`
	CheckedAt *time.Time           `json:"checked_at,omitempty"`
	RetryAt   *time.Time           `json:"retry_at,omitempty"`
	Windows   []AccountQuotaWindow `json:"windows,omitempty"`
	Details   []string             `json:"details,omitempty"`
}

// AccountQuotaWindow describes one usage quota window (e.g. 5h, daily, weekly, monthly).
type AccountQuotaWindow struct {
	Name        string     `json:"name,omitempty"`
	Minutes     int        `json:"minutes,omitempty"`
	UsedPercent float64    `json:"used_percent"`
	ResetsAt    *time.Time `json:"resets_at,omitempty"`
}

type engineQuotaEntry struct {
	cliPath   string
	reading   agent.Quota
	checkedAt time.Time
	err       error
}

// ConvertQuotaWindows converts agent.QuotaWindow slices into wire-safe DTOs.
func ConvertQuotaWindows(src []agent.QuotaWindow) []AccountQuotaWindow {
	if len(src) == 0 {
		return nil
	}
	out := make([]AccountQuotaWindow, 0, len(src))
	for _, w := range src {
		used := w.UsedPercent
		if math.IsNaN(used) || math.IsInf(used, 0) {
			used = 0
		}
		used = math.Max(0, math.Min(100, used))
		var resetPtr *time.Time
		if !w.ResetsAt.IsZero() {
			t := w.ResetsAt.UTC()
			resetPtr = &t
		}
		out = append(out, AccountQuotaWindow{
			Name:        w.Name,
			Minutes:     w.Minutes,
			UsedPercent: used,
			ResetsAt:    resetPtr,
		})
	}
	return out
}

// AccountQuotas reads cached or freshly probed account usage telemetry for all
// tracked providers configured in workspace settings (used by headless `mycode serve`).
func (e *Engine) AccountQuotas(ctx context.Context, refresh bool) AccountQuotasSnapshot {
	if ctx == nil {
		ctx = context.Background()
	}
	e.mu.RLock()
	trackedList := slices.Clone(e.prefs.QuotaAgents)
	reg := e.registryLocked()
	e.mu.RUnlock()

	if len(trackedList) == 0 {
		return AccountQuotasSnapshot{Providers: []AccountQuotaProvider{}}
	}
	tracked := make(map[agent.Provider]bool, len(trackedList))
	for _, raw := range trackedList {
		if id := strings.ToLower(strings.TrimSpace(raw)); id != "" {
			tracked[agent.Provider(id)] = true
		}
	}
	if len(tracked) == 0 {
		return AccountQuotasSnapshot{Providers: []AccountQuotaProvider{}}
	}

	cliMap := reg.DetectLocalCLIs(ctx)
	descs := reg.Descriptors()
	now := time.Now()

	type probeTask struct {
		provider agent.Provider
		cli      agent.CLIStatus
	}
	var toProbe []probeTask

	e.quotaMu.Lock()
	if e.quotaEntries == nil {
		e.quotaEntries = make(map[agent.Provider]*engineQuotaEntry)
	}
	if e.quotaRetryAt == nil {
		e.quotaRetryAt = make(map[agent.Provider]time.Time)
	}
	for _, d := range descs {
		if !tracked[d.ID] {
			continue
		}
		cli := cliMap[d.ID]
		if !cli.Installed || !reg.SupportsQuota(d.ID) {
			continue
		}
		retryAt := e.quotaRetryAt[d.ID]
		if retryAt.After(now) {
			continue
		}
		entry := e.quotaEntries[d.ID]
		stale := entry == nil || entry.cliPath != cli.Path || now.Sub(entry.checkedAt) >= engineQuotaCacheTTL
		if refresh || stale {
			cli.Provider = d.ID
			toProbe = append(toProbe, probeTask{provider: d.ID, cli: cli})
		}
	}
	e.quotaMu.Unlock()

	if len(toProbe) > 0 {
		probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		var wg sync.WaitGroup
		for _, task := range toProbe {
			wg.Add(1)
			go func(t probeTask) {
				defer wg.Done()
				reading, err := reg.ReadQuota(probeCtx, t.cli)
				checkedAt := time.Now()
				e.quotaMu.Lock()
				defer e.quotaMu.Unlock()
				var limited *agent.QuotaRateLimit
				if errors.As(err, &limited) {
					e.quotaRetryAt[t.provider] = limited.RetryAt
				} else {
					delete(e.quotaRetryAt, t.provider)
				}
				prev := e.quotaEntries[t.provider]
				next := &engineQuotaEntry{
					cliPath:   t.cli.Path,
					reading:   reading,
					checkedAt: checkedAt,
					err:       err,
				}
				if err != nil && prev != nil && (len(prev.reading.Windows) > 0 || len(prev.reading.Details) > 0) {
					next.reading = prev.reading
				}
				e.quotaEntries[t.provider] = next
			}(task)
		}
		wg.Wait()
	}

	now = time.Now()
	e.quotaMu.Lock()
	defer e.quotaMu.Unlock()

	providers := make([]AccountQuotaProvider, 0, len(tracked))
	for _, d := range descs {
		if !tracked[d.ID] {
			continue
		}
		cli := cliMap[d.ID]
		item := AccountQuotaProvider{
			Provider:  string(d.ID),
			Name:      d.Name,
			Installed: cli.Installed,
			Tracked:   true,
			Status:    "unavailable",
		}
		if !cli.Installed {
			providers = append(providers, item)
			continue
		}
		entry := e.quotaEntries[d.ID]
		retryAt := e.quotaRetryAt[d.ID]
		switch {
		case retryAt.After(now):
			item.Status = "rate_limited"
			rt := retryAt.UTC()
			item.RetryAt = &rt
		case entry == nil:
			item.Status = "loading"
		case errors.Is(entry.err, agent.ErrQuotaUnavailable):
			item.Status = "unavailable"
		case entry.err != nil:
			item.Status = "failed"
		default:
			item.Status = "ok"
		}
		if entry != nil {
			if !entry.checkedAt.IsZero() {
				ct := entry.checkedAt.UTC()
				item.CheckedAt = &ct
			}
			if len(entry.reading.Windows) > 0 || len(entry.reading.Details) > 0 {
				item.Plan = entry.reading.Plan
				item.Windows = ConvertQuotaWindows(entry.reading.Windows)
				item.Details = slices.Clone(entry.reading.Details)
			}
		}
		providers = append(providers, item)
	}
	return AccountQuotasSnapshot{Providers: providers}
}
