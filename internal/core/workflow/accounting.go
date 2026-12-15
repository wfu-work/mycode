package workflow

import (
	"math"

	"mycode/internal/contract/task"
)

// Reports are cumulative within one attempt. Keep a high-water mark per
// metric so repeated or incomplete frames never double charge or refund
// earlier work. Cached and thinking tokens can be subsets of other totals.
func (s *scheduler) account(i int, u task.Usage) {
	current := &s.slots[i].current
	keepMaximum(current, u)
	usage := *current
	if usage.TotalTokens == 0 {
		usage.TotalTokens = sum(usage.InputTokens, usage.OutputTokens)
	}
	// A late, incomplete total must not reduce an input+output estimate
	// already present in a durable checkpoint.
	next := combined(s.slots[i].previous, usage)
	next.TotalTokens = max(next.TotalTokens, s.state.Nodes[i].Usage.TotalTokens)
	s.state.Nodes[i].Usage = next
	s.state.recount()
}

func keepMaximum(current *task.Usage, u task.Usage) {
	if math.IsNaN(u.CostUSD) || math.IsInf(u.CostUSD, 0) {
		u.CostUSD = 0
	}
	current.InputTokens = max(current.InputTokens, u.InputTokens)
	current.OutputTokens = max(current.OutputTokens, u.OutputTokens)
	current.CachedTokens = max(current.CachedTokens, u.CachedTokens)
	current.ThinkingTokens = max(current.ThinkingTokens, u.ThinkingTokens)
	current.TotalTokens = max(current.TotalTokens, u.TotalTokens)
	current.CostUSD = max(current.CostUSD, u.CostUSD)
	current.DurationMs = max(current.DurationMs, u.DurationMs)
}

func (g *Snapshot) recount() {
	var total task.Usage
	for _, n := range g.Nodes {
		total = combined(total, n.Usage)
	}
	g.Usage = total
}

func combined(a, b task.Usage) task.Usage {
	return task.Usage{
		InputTokens:    sum(a.InputTokens, b.InputTokens),
		OutputTokens:   sum(a.OutputTokens, b.OutputTokens),
		TotalTokens:    sum(a.TotalTokens, b.TotalTokens),
		CachedTokens:   sum(a.CachedTokens, b.CachedTokens),
		ThinkingTokens: sum(a.ThinkingTokens, b.ThinkingTokens),
		CostUSD:        min(math.MaxFloat64, a.CostUSD+b.CostUSD),
		DurationMs:     a.DurationMs + min(b.DurationMs, math.MaxInt64-a.DurationMs),
	}
}

// Values are non-negative. Never wrap reported usage below a budget.
func sum(a, b int) int {
	return a + min(b, math.MaxInt-a)
}

// Sums such as ten $0.10 charges can fall just below the decimal limit.
// Allow one float64 relative rounding unit for each addition along the
// longest path (attempts into a node, then nodes into the graph). Do not
// round to cents or modify the provider's reported amounts.
func costLimitReached(total, limit float64) bool {
	const tolerance = (MaxNodes + MaxRetries) * 0x1p-52
	return limit > 0 && limit-total <= limit*tolerance
}
