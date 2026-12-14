package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/plugintest"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

func TestUsageScannerMultiAgentIncrementalCacheAndPricing(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)

	// 1. Claude JSONL fixture
	claudeFile := filepath.Join(home, ".claude", "projects", "demo", "session1.jsonl")
	if err := os.MkdirAll(filepath.Dir(claudeFile), 0o755); err != nil {
		t.Fatal(err)
	}
	claudeLine := `{"timestamp":"2026-12-13T16:00:00Z","message":{"id":"msg_1","model":"claude-sonnet-4-5","usage":{"input_tokens":10000,"output_tokens":2000,"cache_read_input_tokens":50000,"cache_creation_input_tokens":1000}}}` + "\n"
	if err := os.WriteFile(claudeFile, []byte(claudeLine), 0o600); err != nil {
		t.Fatal(err)
	}

	// 2. Codex JSONL fixture
	codexFile := filepath.Join(home, ".codex", "sessions", "2026", "12", "13", "run.jsonl")
	if err := os.MkdirAll(filepath.Dir(codexFile), 0o755); err != nil {
		t.Fatal(err)
	}
	codexBody := `{"timestamp":"2026-12-13T15:00:00Z","type":"turn_context","payload":{"model":"gpt-5-codex"}}` + "\n" +
		`{"timestamp":"2026-12-13T15:01:00Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":20000,"cached_input_tokens":5000,"output_tokens":4000,"reasoning_output_tokens":1000}}}}` + "\n"
	if err := os.WriteFile(codexFile, []byte(codexBody), 0o600); err != nil {
		t.Fatal(err)
	}

	// 3. Gemini JSON chat fixture (yesterday -> included in 7-day & 30-day, not today)
	geminiFile := filepath.Join(home, ".gemini", "tmp", "chats", "chat1.json")
	if err := os.MkdirAll(filepath.Dir(geminiFile), 0o755); err != nil {
		t.Fatal(err)
	}
	geminiBody := `{"messages":[{"id":"g1","model":"gemini-2.5-pro","timestamp":"2026-12-12T10:00:00Z","usageMetadata":{"promptTokenCount":8000,"candidatesTokenCount":2000,"cachedContentTokenCount":4000}}]}`
	if err := os.WriteFile(geminiFile, []byte(geminiBody), 0o600); err != nil {
		t.Fatal(err)
	}

	scanner := newUsageScanner(home)
	scanner.nowFn = func() time.Time { return now }

	// First scan parses all 3 files with 0 cache hits.
	snap1 := scanner.Scan()
	if snap1.FilesParsed != 3 || snap1.CacheHits != 0 {
		t.Fatalf("first scan FilesParsed=%d CacheHits=%d, want 3 / 0", snap1.FilesParsed, snap1.CacheHits)
	}
	if len(snap1.ByModel) != 3 {
		t.Fatalf("expected 3 models aggregated, got %d: %+v", len(snap1.ByModel), snap1.ByModel)
	}
	if snap1.TodayTokens != (63000+25000) || snap1.WeekTokens != (63000+25000+14000) {
		t.Fatalf("unexpected token totals: today=%d week=%d", snap1.TodayTokens, snap1.WeekTokens)
	}
	if snap1.TotalCost <= 0 {
		t.Fatalf("expected positive USD cost estimate, got %.6f", snap1.TotalCost)
	}

	// Second scan hits (mtime, size) cache for all 3 files without re-parsing.
	snap2 := scanner.Scan()
	if snap2.FilesParsed != 0 || snap2.CacheHits != 3 {
		t.Fatalf("second scan FilesParsed=%d CacheHits=%d, want 0 / 3", snap2.FilesParsed, snap2.CacheHits)
	}

	// Appending to Claude JSONL invalidates only that 1 file.
	claudeLine2 := `{"timestamp":"2026-12-13T17:00:00Z","message":{"id":"msg_2","model":"claude-sonnet-4-5","usage":{"input_tokens":5000,"output_tokens":1000}}}` + "\n"
	if err := os.WriteFile(claudeFile, []byte(claudeLine+claudeLine2), 0o600); err != nil {
		t.Fatal(err)
	}
	snap3 := scanner.Scan()
	if snap3.FilesParsed != 1 || snap3.CacheHits != 2 {
		t.Fatalf("incremental scan FilesParsed=%d CacheHits=%d, want 1 / 2", snap3.FilesParsed, snap3.CacheHits)
	}
	if snap3.TodayTokens != (63000 + 25000 + 6000) {
		t.Fatalf("expected updated today tokens, got %d", snap3.TodayTokens)
	}

	// Verify RPC task.cron + usage.summary over PipeHarness.
	env := probeEnv{home: home}
	h := plugintest.StartPipeHarness(t, "mycode-quota-monitor", func(in io.Reader, out io.Writer) *sidecar.Server {
		return buildServer(in, out, env)
	})
	var cronResp map[string]any
	if err := h.Call("task.cron", map[string]any{"name": "scan_usage"}, &cronResp); err != nil {
		t.Fatalf("task.cron scan_usage: %v", err)
	}
	var rawSnap json.RawMessage
	if err := h.Call("usage.summary", map[string]any{}, &rawSnap); err != nil {
		t.Fatalf("usage.summary: %v", err)
	}
	var got UsageSnapshot
	if err := json.Unmarshal(rawSnap, &got); err != nil || got.TotalTokens == 0 {
		t.Fatalf("unexpected usage.summary payload: %s (%v)", string(rawSnap), err)
	}

	var scanResp struct {
		FilesParsed int          `json:"files_parsed"`
		CacheHits   int          `json:"cache_hits"`
		TotalFiles  int          `json:"total_files"`
		Events      []usageEvent `json:"events"`
	}
	if err := h.Call("usage.scan", map[string]any{"force": false}, &scanResp); err != nil {
		t.Fatalf("usage.scan: %v", err)
	}
	if scanResp.TotalFiles != 3 || len(scanResp.Events) != 4 {
		t.Fatalf("unexpected usage.scan payload: total=%d events=%d", scanResp.TotalFiles, len(scanResp.Events))
	}

	// Verify BuildWindowReport continuous calendar chart buckets, provider filtering, and cache savings.
	rep7d := snap3.BuildWindowReport("7d", "")
	if len(rep7d.ChartDays) != 7 || rep7d.ActiveDays != 2 || rep7d.CacheSavingsUSD <= 0 || rep7d.CacheHitPct <= 0 {
		t.Fatalf("unexpected 7d window report: days=%d active=%d savings=%.4f hit=%.1f",
			len(rep7d.ChartDays), rep7d.ActiveDays, rep7d.CacheSavingsUSD, rep7d.CacheHitPct)
	}
	repClaude := snap3.BuildWindowReport("today", "claude")
	if len(repClaude.ByProvider) != 1 || repClaude.ByProvider[0].Provider != "claude" || repClaude.Turns != 2 {
		t.Fatalf("unexpected claude-only today report: %+v", repClaude)
	}
}

func TestParseGeminiJSONLSessions(t *testing.T) {
	home := t.TempDir()
	p := filepath.Join(home, ".gemini", "tmp", "demo", "chats", "session-1.jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"sessionId":"s1"}` + "\n" +
		`{"id":"m1","model":"gemini-3-flash","timestamp":"2026-12-13T12:00:00Z","tokens":{"input":4000,"output":1200,"cached":2000}}` + "\n"
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	sc := newUsageScanner(home)
	sc.nowFn = func() time.Time { return time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC) }
	snap := sc.Scan()
	if snap.TotalTokens != 7200 || snap.TodayTokens != 7200 || len(snap.ByModel) != 1 {
		t.Fatalf("expected Gemini JSONL tokens=7200, got %+v", snap)
	}
}
