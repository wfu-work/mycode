package core

import (
	"cmp"
	"context"
	"math"
	"slices"
	"strings"

	"github.com/wfu/mycode/sdk/plugin-go/pricing"
	"mycode/internal/contract/task"
	"mycode/internal/core/workflow"
)

// Scopes stay separate: a workflow can execute several turns for one node.
// Never add its accounting to the same turns in a session report.
type ModelReport struct {
	Scope   string       `json:"scope"`
	Sources int          `json:"sources"`
	Partial bool         `json:"partial"`
	Total   ModelStats   `json:"total"`
	Models  []ModelStats `json:"models"`
}
type ModelStats struct {
	Provider   string  `json:"provider"`
	Model      string  `json:"model"`
	Completed  int     `json:"completed"`
	Succeeded  int     `json:"succeeded"`
	Failed     int     `json:"failed"`
	Stopped    int     `json:"stopped"`
	Pending    int     `json:"pending"`
	Skipped    int     `json:"skipped"`
	Tokens     int64   `json:"tokens"`
	Metered    int     `json:"metered"`
	DurationMS int64   `json:"duration_ms"`
	Timed      int     `json:"timed"`
	Cost       float64 `json:"cost_usd"`
	Priced     int     `json:"priced"`
	Estimated  int     `json:"estimated"`
}

type modelKey struct{ provider, model string }
type analysisCollector struct {
	ModelReport
	groups map[modelKey]*ModelStats
}

func taskAnalysis(ctx context.Context, h WorkspaceBackend, id, scope string) (*ModelReport, error) {
	if scope == "" {
		scope = "session"
	}
	a := analysisCollector{ModelReport: ModelReport{Scope: scope, Models: []ModelStats{}}, groups: map[modelKey]*ModelStats{}}
	limit := 0
	if scope != "session" {
		limit = 1
	}
	th, err := insightThread(ctx, h, id, limit)
	if err != nil {
		return nil, err
	}
	if id == "" || th.ID != id {
		return nil, ErrThreadNotFound
	}
	switch scope {
	case "session":
		a.thread(th)
	case "project":
		if th.RepoID == "" {
			return nil, ErrInsightInvalid
		}
		threads := h.Snapshot().Threads
		threads = slices.Clone(threads)
		slices.SortStableFunc(threads, func(a, b Thread) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
		seen := map[string]bool{}
		for _, ref := range threads {
			if ref.RepoID != th.RepoID || seen[ref.ID] || ref.HiddenFromSidebar {
				continue
			}
			if a.Sources >= 30 {
				a.Partial = true
				break
			}
			seen[ref.ID] = true
			row, e := insightThread(ctx, h, ref.ID, 200)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if e != nil || row.ProfilePath != th.ProfilePath || row.RepoID != th.RepoID || row.ID != ref.ID {
				a.Partial = true
				continue
			}
			a.Partial = a.Partial || row.HasOlderMessages
			a.thread(row)
		}
	case "workflows":
		backend, ok := h.(WorkflowBackend)
		if !ok || th.RepoID == "" {
			return nil, ErrInsightInvalid
		}
		svc := backend.Workflows()
		if svc == nil || svc.WaitReady(ctx) != nil {
			return nil, ErrInsightInvalid
		}
		for _, g := range svc.List() {
			if g.RepoID == th.RepoID {
				a.graph(g)
			}
		}
	default:
		return nil, ErrInsightInvalid
	}
	for _, row := range a.groups {
		a.Models = append(a.Models, *row)
	}
	slices.SortFunc(a.Models, func(x, y ModelStats) int {
		return cmp.Or(cmp.Compare(y.Completed, x.Completed), cmp.Compare(y.Cost, x.Cost), cmp.Compare(x.Provider, y.Provider), cmp.Compare(x.Model, y.Model))
	})
	return &a.ModelReport, ctx.Err()
}

func (a *analysisCollector) graph(g workflow.Snapshot) {
	a.Sources++
	for _, n := range g.Nodes {
		u := n.Usage
		elapsed := n.FinishedAt.Sub(n.StartedAt).Milliseconds()
		if !n.StartedAt.IsZero() && elapsed > 0 {
			u.DurationMs = elapsed
		}
		a.record(modelKey{n.Provider, cmp.Or(n.UsedModel, n.Model)}, n.Status, u)
	}
}

// Keep one completion per task even when the CLI switches models mid-turn.
func measuredModel(steps []UsageStep) string {
	model := ""
	for _, step := range steps {
		name := strings.TrimSpace(step.Model)
		if name == "" || step.IsCompact {
			continue
		}
		if model != "" && model != name {
			model = "mixed"
			break
		}
		model = name
	}
	return model
}

// On resume Codex can replay the previous call, followed by thread-wide
// counters. Subtract only when both the replay and the following step totals
// corroborate the same baseline. Resets and ordinary per-turn data pass through.
func analysisUsage(provider string, prev, m *Message) (task.Usage, []UsageStep) {
	steps := m.UsageSteps
	u := executionUsage(m.Usage, steps, nil)
	if provider != "codex" || prev == nil || prev.Usage == nil || m.Usage == nil ||
		len(prev.UsageSteps) == 0 || len(steps) == 0 || steps[0].StepID != "codex-step-1" {
		return u, steps
	}
	last, first := prev.UsageSteps[len(prev.UsageSteps)-1], steps[0]
	if first.TotalTokens <= 0 || first.TotalTokens != last.TotalTokens || first.InputTokens != last.InputTokens ||
		first.CachedTokens != last.CachedTokens || first.OutputTokens != last.OutputTokens || first.ThinkingTokens != last.ThinkingTokens {
		return u, steps
	}
	base := prev.Usage
	rest := executionUsage(nil, steps[1:], nil)
	if base.TotalTokens <= 0 || m.Usage.TotalTokens != base.TotalTokens+rest.TotalTokens ||
		m.Usage.InputTokens != base.InputTokens+rest.InputTokens+rest.CachedTokens ||
		m.Usage.OutputTokens != base.OutputTokens+rest.OutputTokens ||
		m.Usage.CachedTokens != base.CachedTokens+rest.CachedTokens {
		return u, steps
	}
	rest.DurationMs = u.DurationMs
	rest.CostUSD = cmp.Or(m.Usage.CostUSD, rest.CostUSD)
	return rest, steps[1:]
}

func (a *analysisCollector) thread(th Thread) {
	a.Sources++
	var previousCodex *Message
	for i := range th.Messages {
		m := &th.Messages[i]
		if m.Role != "assistant" {
			continue
		}
		status := runStatus(m, th.Status, i == len(th.Messages)-1)
		provider := cmp.Or(m.Execution.Provider, th.Provider)
		u, steps := analysisUsage(provider, previousCodex, m)
		if provider == "codex" {
			previousCodex = m
		}
		model := cmp.Or(measuredModel(steps), m.Execution.Model)
		if ms := m.FinishedAt.Sub(m.StartedAt).Milliseconds(); !m.StartedAt.IsZero() && ms > 0 {
			u.DurationMs = ms
		}
		a.record(modelKey{provider, model}, status, u)
	}
}

func (a *analysisCollector) record(k modelKey, status task.Status, u task.Usage) {
	row := a.groups[k]
	if row == nil {
		row = &ModelStats{Provider: k.provider, Model: k.model}
		a.groups[k] = row
	}
	for _, stat := range []*ModelStats{row, &a.Total} {
		switch status {
		case task.Succeeded:
			stat.Succeeded++
		case task.Failed:
			stat.Failed++
		case task.Interrupted, task.Cancelled:
			stat.Stopped++
		case task.Skipped:
			stat.Skipped++
			continue
		default:
			stat.Pending++
			continue
		}
		stat.Completed++
		if u.DurationMs > 0 {
			stat.DurationMS += u.DurationMs
			stat.Timed++
		}
		tokens := u.TotalTokens
		if tokens <= 0 {
			tokens = max(0, u.InputTokens) + max(0, u.OutputTokens)
		}
		if tokens > 0 {
			stat.Tokens += int64(tokens)
			stat.Metered++
		}
	}
	cost := u.CostUSD
	estimated := false
	switch status {
	case task.Succeeded, task.Failed, task.Cancelled, task.Interrupted:
	default:
		return
	}
	if cost == 0 && (u.InputTokens > 0 || u.OutputTokens > 0) && k.model != "" && k.model != "mixed" {
		// Unknown models have a generic fallback price. Do not pretend to know
		// their costs. Match the usage dashboard's inclusive cache convention.
		p := pricing.Lookup(k.model)
		if p.Match != "" {
			in, out, cache := max(0, u.InputTokens), max(0, u.OutputTokens), max(0, u.CachedTokens)
			if u.TotalTokens > 0 && in+out == u.TotalTokens && in >= cache {
				in -= cache
			}
			cost = pricing.EstimateCostUSD(k.model, int64(in), int64(out), int64(cache), 0)
			estimated = true
		}
	}
	if cost <= 0 || math.IsInf(cost, 0) || math.IsNaN(cost) {
		return
	}
	for _, stat := range []*ModelStats{row, &a.Total} {
		stat.Cost += cost
		stat.Priced++
		if estimated {
			stat.Estimated++
		}
	}
}
