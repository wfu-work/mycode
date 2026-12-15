package usage

import (
	"testing"
	"time"
)

func TestAggregateProjectAndProviderScopes(t *testing.T) {
	now := time.Date(2026, 12, 15, 17, 13, 0, 0, time.FixedZone("UTC+8", 8*3600))
	records := []Record[string]{
		{Timestamp: now, Provider: "a", SessionKey: "first", Model: " model ", RepoID: "project", FromMyCode: true, CostUSD: 3, UncachedIn: 15, CachedRead: 80, CacheWrite: 5, OutputTok: 8},
		{Timestamp: now.UTC(), Provider: "a", SessionKey: "first", Model: "model", RepoID: "project", FromMyCode: true, CostUSD: 1, OutputTok: 2},
		{Timestamp: now, Provider: "b", SessionKey: "second", RepoID: "project", FromMyCode: true, CostUSD: 5, OutputTok: 9},
		{Timestamp: now.AddDate(0, 0, -8), Provider: "a", RepoID: "project", FromMyCode: true, CostUSD: 16},
		{Timestamp: now, Provider: "a", SessionKey: "local", RepoID: "project", CostUSD: 100},
		{Timestamp: now, Provider: "a", IsQuick: true, FromMyCode: true, CostUSD: 8},
	}
	rep := Aggregate(now, records, Filter[string]{RangeIdx: Range7d, ScopeRepoID: "project", SelectedAgent: "a"})
	if rep.TotalCostUSD != 4 || rep.TotalTokens != 110 || rep.CacheHitPct != 80 || rep.SessionCount != 1 || rep.TodayCostUSD != 9 || rep.ThirtyDayCost != 25 {
		t.Fatalf("wrong filtered usage: %+v", rep)
	}
	if len(rep.Models) != 1 || rep.Models[0].Model != "model" || rep.Models[0].Calls != 2 || rep.Models[0].CacheHitPct != 80 || rep.Models[0].TotalTokens != 110 {
		t.Fatalf("wrong models: %+v", rep.Models)
	}
	if len(rep.ByProvider) != 2 || rep.ByProvider["b"].CostUSD != 5 || rep.ByProvider["a"].Sessions != 1 {
		t.Fatalf("provider totals: %+v", rep.ByProvider)
	}
	if got := Aggregate(now, records, Filter[string]{ScopeRepoID: ScopeQuick}); got.TotalCostUSD != 8 {
		t.Fatalf("quick total: %v", got.TotalCostUSD)
	}
	if got := Aggregate(now, records, Filter[string]{}); got.TotalCostUSD != 117 {
		t.Fatalf("all projects total: %v", got.TotalCostUSD)
	}
	for metric, expected := range []string{"b", "a"} {
		result := Aggregate(now, records, Filter[string]{RangeIdx: Range7d, MetricIdx: metric, ScopeRepoID: "project"})
		last := result.Buckets[6]
		if last.ActiveProv != expected || last.TotalToks != 119 || len(last.Segments) != 2 || last.Segments[0].Provider != "b" {
			t.Fatalf("metric %d: %+v", metric, last)
		}
	}
}

func TestAggregateWindowBoundaries(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 30, 0, 0, time.UTC)
	for _, tc := range []struct {
		index, count int
		last         string
	}{
		{Range24h, 24, "12-15 12:00"},
		{Range7d, 7, "2026-12-15"},
		{Range30d, 30, "2026-12-15"},
		{Range90d, 30, "12/13 – 12/15"},
		{-1, 24, "12-15 12:00"},
	} {
		filter := Filter[string]{RangeIdx: tc.index, MetricIdx: -1}
		blank := Aggregate(now, nil, filter)
		if len(blank.Buckets) != tc.count || blank.Buckets[tc.count-1].FullLabel != tc.last || blank.MetricIdx != MetricCost {
			t.Fatalf("invalid time buckets for %d: %+v", tc.index, blank.Buckets)
		}
		start := blank.Buckets[0].Start
		got := Aggregate(now, []Record[string]{{Timestamp: start.Add(-time.Nanosecond), CostUSD: 10}, {Timestamp: start, CostUSD: 2}, {Timestamp: now, CostUSD: 3}}, filter)
		if got.TotalCostUSD != 5 || got.Buckets[0].TotalCost != 2 || got.Buckets[tc.count-1].TotalCost != 3 {
			t.Fatalf("invalid cutoff for %d: %+v", tc.index, got.Buckets)
		}
	}
}

func TestUncachedInput(t *testing.T) {
	if UncachedInput(100, 80, 10, 110) != 20 || UncachedInput(20, 80, 10, 110) != 20 || UncachedInput(-1, 0, 0, 0) != 0 {
		t.Fatal("cached input counted more than once")
	}
}
