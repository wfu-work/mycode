package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

func TestTimingLegendParity(t *testing.T) {
	for _, tag := range []string{"de", "en", "es", "fr", "ja", "ko", "zh-Hans", "zh-Hant"} {
		raw, err := os.ReadFile(filepath.Join("..", "..", "internal", "i18n", "locales", tag+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var catalog map[string]string
		if err := json.Unmarshal(raw, &catalog); err != nil {
			t.Fatal(err)
		}
		if timingLegend[tag] == "" || timingLegend[tag] != catalog["stepUsage.timingLegend"] {
			t.Fatalf("update the plugin timing legend for %s", tag)
		}
	}
}

func TestCodexTimingMergeAndDisplay(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".codex", "sessions")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	data := strings.Join([]string{
		`{"timestamp":"2026-12-18T00:00:00Z","payload":{"type":"task_started"}}`,
		`{"timestamp":"2026-12-18T00:00:03Z","payload":{"type":"item_started","item":{"type":"Reasoning"}}}`,
		`{"timestamp":"2026-12-18T00:00:09.998Z","payload":{"type":"custom_tool_call_output","output":[]}}`,
		`{"timestamp":"2026-12-18T00:00:10Z","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":1000,"cached_input_tokens":900,"output_tokens":300,"reasoning_output_tokens":20}}}}`,
		`{"timestamp":"2026-12-18T00:00:13Z","payload":{"type":"custom_tool_call"}}`,
		`{"timestamp":"2026-12-18T00:00:18Z","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":1400,"output_tokens":80}}}}`,
	}, "\n")
	if err := os.WriteFile(filepath.Join(dir, "rollout-timing.jsonl"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	snap := &sidecar.SessionSnapshot{ThreadID: "th", SessionID: "timing", Provider: "codex", ModelID: "gpt-5", Steps: []sidecar.SessionUsageStep{
		{Role: "assistant", StepID: "codex-step-1", ContextUsed: 1000, CachedTokens: 900, OutputTokens: 300, ThinkingTokens: 20, TTFTMs: 4395, DurationMs: 10173, TokensPerSec: 55.9},
		{Role: "assistant", StepID: "codex-step-2", ContextUsed: 1400, OutputTokens: 80, DurationMs: 10000, TokensPerSec: 8},
		// The latest host step has not been flushed into the JSONL yet.
		{Role: "assistant", StepID: "codex-step-3", ContextUsed: 1500, OutputTokens: 80, TTFTMs: 500, TokensPerSec: 123},
	}}
	c := newStepCollector(home)
	r := c.Collect(context.Background(), snap)
	if len(r.Steps) != 2 {
		t.Fatal(r.Steps)
	}
	first, last := r.Steps[0], r.Steps[1]
	if first.TTFTMs != 4395 || first.TokensPerSec != 55.9 || first.DurationMs != 10173 || first.EstimatedTTFT || first.EstimatedTPS || first.BufferedBurst {
		t.Fatalf("lost measured timing: %+v", first)
	}
	if last.TTFTMs != 3000 || last.TokensPerSec != 8 || !last.EstimatedTTFT || !last.EstimatedTPS || last.DurationMs != 10000 {
		t.Fatalf("expected historical first activity and whole-step rate: %+v", last)
	}
	sum := r.Summary
	if sum.ValidTPSStepCount != 1 || sum.ValidTTFTStepCount != 1 || sum.EstimatedTPSCount != 1 || sum.EstimatedTTFTCount != 1 || sum.AvgTTFTMs != 4395 || sum.AvgTPS < 55.89 || sum.AvgTPS > 55.91 || len(sum.ByModel) != 1 || sum.ByModel[0].AvgTTFTMs != 4395 || sum.ByModel[0].AvgTPS != sum.AvgTPS {
		t.Fatalf("estimates diluted measured averages: %+v", sum)
	}
	for _, node := range []any{renderTopBarSlot(r), renderSummaryTab(r), buildStepTooltip(last)} {
		b, err := json.Marshal(node)
		if err != nil || !strings.Contains(string(b), "≈8.0 t/s") || !strings.Contains(string(b), "≈3.0s") || strings.Contains(string(b), "≈55.9") {
			t.Errorf("unexpected estimate markers: %s (%v)", b, err)
		}
	}
	for _, node := range []any{renderPanelRoot(r, newStepViewPrefs(), "th", false), renderPanelRoot(r, newStepViewPrefs(), "th", true), renderPageRoot(r, newStepViewPrefs(), "th")} {
		b, err := json.Marshal(node)
		if err != nil {
			t.Fatal(err)
		}
		// Match cell text exactly, independently of the estimates in the hover details.
		for _, want := range []string{`"text":"8.0 t/s"`, `"text":"3.0s"`, `"text":"55.9 t/s"`, `"text":"4.4s"`} {
			if !strings.Contains(string(b), want) {
				t.Errorf("missing plain timing cell %s", want)
			}
		}
	}
	// Do not mutate cached JSONL data or borrow timing from a turn aggregate.
	snap.Steps = snap.Steps[:1]
	snap.Steps[0].StepID = ""
	r = c.Collect(context.Background(), snap)
	if r.Steps[0].TTFTMs != 3000 || !r.Steps[0].EstimatedTTFT || r.Steps[0].TokensPerSec != 32 || r.Summary.AvgTPS != 0 || r.Summary.AvgTTFTMs != 0 {
		t.Fatalf("contaminated log-only data: %+v", r.Steps)
	}
}

func TestCodexHostOnlyFirstItemAndAmbiguity(t *testing.T) {
	snap := &sidecar.SessionSnapshot{Provider: "codex", ThreadID: "th", Steps: []sidecar.SessionUsageStep{
		{Role: "assistant", IsSubStep: true, ContextUsed: 2000, DurationMs: 15000, FirstItemMs: 12000, OutputTokens: 150},
	}}
	r := newStepCollector("").Collect(context.Background(), snap)
	if len(r.Steps) != 1 || r.LatestTTFTMs != 12000 || r.LatestTPS != 10 || !r.Summary.LatestTPSEstimated || !r.Summary.LatestTTFTEstimated || r.Summary.SlowTTFTCount != 0 || len(filterSteps(r.Steps, "slow_ttft")) != 0 {
		t.Fatalf("item time used as measured TTFT or subtracted from rate: %+v", r)
	}
	st := StepRecord{ContextUsed: 2000, OutputTokens: 150}
	if mergeCodexTimings([]StepRecord{st, st}, r.Steps) || mergeCodexTimings([]StepRecord{st}, []StepRecord{r.Steps[0], r.Steps[0]}) {
		t.Fatal("duplicate usage samples must not be aligned by position")
	}
}
