package sessionlog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func pbVarint(b []byte, v uint64) []byte {
	for v >= 0x80 {
		b = append(b, byte(v)|0x80)
		v >>= 7
	}
	return append(b, byte(v))
}

func pbVarField(fn, v uint64) []byte {
	return pbVarint(pbVarint(nil, (fn<<3)|0), v)
}

func pbBytesField(fn uint64, data []byte) []byte {
	out := pbVarint(pbVarint(nil, (fn<<3)|2), uint64(len(data)))
	return append(out, data...)
}

func TestScanLocalUsageLogsAndIncrementalCache(t *testing.T) {
	home := t.TempDir()

	claudeFile := filepath.Join(home, ".claude", "projects", "p1", "sess-c1.jsonl")
	if err := os.MkdirAll(filepath.Dir(claudeFile), 0o755); err != nil {
		t.Fatal(err)
	}
	claudeBody := `{"timestamp":"2026-12-13T16:00:00Z","sessionId":"cl-1","message":{"id":"m1","model":"claude-sonnet-4","usage":{"input_tokens":1000,"output_tokens":300,"cache_read_input_tokens":4000,"cache_creation_input_tokens":200}}}` + "\n"
	if err := os.WriteFile(claudeFile, []byte(claudeBody), 0o600); err != nil {
		t.Fatal(err)
	}

	codexFile := filepath.Join(home, ".codex", "sessions", "2026", "cx.jsonl")
	if err := os.MkdirAll(filepath.Dir(codexFile), 0o755); err != nil {
		t.Fatal(err)
	}
	codexBody := `{"timestamp":"2026-12-13T15:00:00Z","type":"session_meta","payload":{"id":"cx-1","model":"gpt-5.3-codex"}}` + "\n" +
		`{"timestamp":"2026-12-13T15:01:00Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":10000,"cached_input_tokens":6000,"output_tokens":500,"reasoning_output_tokens":100}}}}` + "\n"
	if err := os.WriteFile(codexFile, []byte(codexBody), 0o600); err != nil {
		t.Fatal(err)
	}

	geminiJSON := filepath.Join(home, ".gemini", "tmp", "chats", "g1.json")
	if err := os.MkdirAll(filepath.Dir(geminiJSON), 0o755); err != nil {
		t.Fatal(err)
	}
	geminiJSONBody := `{"sessionId":"gem-1","messages":[{"id":"gm1","model":"gemini-2.5-pro","timestamp":"2026-12-12T10:00:00Z","usageMetadata":{"promptTokenCount":5000,"candidatesTokenCount":800,"cachedContentTokenCount":2000}}]}`
	if err := os.WriteFile(geminiJSON, []byte(geminiJSONBody), 0o600); err != nil {
		t.Fatal(err)
	}

	geminiJSONL := filepath.Join(home, ".gemini", "tmp", "chats", "g2.jsonl")
	geminiJSONLBody := `{"sessionId":"gem-2"}` + "\n" +
		`{"id":"gm2","model":"gemini-3-flash","timestamp":"2026-12-13T12:00:00Z","tokens":{"input":3000,"output":400,"thoughts":100,"cached":1500}}` + "\n"
	if err := os.WriteFile(geminiJSONL, []byte(geminiJSONLBody), 0o600); err != nil {
		t.Fatal(err)
	}

	evs1, cache1, stats1 := ScanLocalUsageLogs(home, nil, 0)
	if stats1.FilesParsed != 4 || stats1.CacheHits != 0 || len(evs1) != 4 {
		t.Fatalf("first scan mismatch: stats=%+v events=%d", stats1, len(evs1))
	}
	// Verify session IDs and token normalization.
	byProv := map[string]UsageEvent{}
	for _, ev := range evs1 {
		byProv[ev.Provider+":"+ev.SessionID] = ev
	}
	if cl := byProv["claude:cl-1"]; cl.Input != 1000 || cl.CacheRead != 4000 || cl.CacheWrite != 200 || cl.Output != 300 {
		t.Fatalf("unexpected claude usage event: %+v", cl)
	}
	if cx := byProv["codex:cx-1"]; cx.Input != 4000 || cx.CacheRead != 6000 || cx.Output != 600 || cx.Model != "gpt-5.3-codex" {
		t.Fatalf("unexpected codex usage event: %+v", cx)
	}
	if g1 := byProv["gemini:gem-1"]; g1.Input != 5000 || g1.Output != 800 || g1.CacheRead != 2000 {
		t.Fatalf("unexpected gemini json event: %+v", g1)
	}
	if g2 := byProv["gemini:gem-2"]; g2.Input != 3000 || g2.Output != 500 || g2.CacheRead != 1500 {
		t.Fatalf("unexpected gemini jsonl event: %+v", g2)
	}

	// Second scan must hit cache for all 4 files.
	evs2, cache2, stats2 := ScanLocalUsageLogs(home, cache1, 0)
	if stats2.FilesParsed != 0 || stats2.CacheHits != 4 || len(evs2) != 4 {
		t.Fatalf("cached scan mismatch: stats=%+v events=%d", stats2, len(evs2))
	}

	// Removing one file prunes it from next cache.
	_ = os.Remove(geminiJSONL)
	evs3, cache3, stats3 := ScanLocalUsageLogs(home, cache2, 0)
	if stats3.FilesParsed != 0 || stats3.CacheHits != 3 || len(evs3) != 3 || len(cache3) != 3 {
		t.Fatalf("pruned scan mismatch: stats=%+v events=%d cache=%d", stats3, len(evs3), len(cache3))
	}
}

func TestParseClaudeCodexAndAntigravitySteps(t *testing.T) {
	dir := t.TempDir()

	// Claude step parsing with thinking split + callback.
	claudePath := filepath.Join(dir, "claude.jsonl")
	claudeData := strings.Join([]string{
		`{"timestamp":"2026-12-14T00:00:00Z","message":{"role":"user","content":"hi"}}`,
		`{"timestamp":"2026-12-14T00:00:04Z","message":{"id":"m1","role":"assistant","model":"claude-sonnet-4","content":[{"type":"thinking","thinking":"deep reasoning"},{"type":"text","text":"ok"}],"usage":{"input_tokens":1000,"cache_read_input_tokens":9000,"output_tokens":200}}}`,
	}, "\n")
	if err := os.WriteFile(claudePath, []byte(claudeData), 0o600); err != nil {
		t.Fatal(err)
	}
	linesSeen := 0
	clSteps := ParseClaudeJSONLSteps(claudePath, "claude-sonnet-4", "main", "主", func(ClaudeLine) { linesSeen++ })
	if len(clSteps) != 1 || linesSeen != 2 || clSteps[0].ContextUsed != 10000 || clSteps[0].ThinkingTokens <= 0 || clSteps[0].OutputTokens <= 0 {
		t.Fatalf("unexpected claude steps: lines=%d steps=%+v", linesSeen, clSteps)
	}

	// Codex step parsing with model_context_window.
	codexPath := filepath.Join(dir, "codex.jsonl")
	codexData := `{"timestamp":"2026-12-14T00:01:00Z","payload":{"type":"token_count","model":"gpt-5.3-codex","info":{"model_context_window":272000,"last_token_usage":{"input_tokens":40000,"cached_input_tokens":36000,"output_tokens":300,"reasoning_output_tokens":100}}}}`
	if err := os.WriteFile(codexPath, []byte(codexData), 0o600); err != nil {
		t.Fatal(err)
	}
	cxSteps, ctxWin, finalModel := ParseCodexJSONLSteps(codexPath, "", nil)
	if len(cxSteps) != 1 || ctxWin != 272000 || finalModel != "gpt-5.3-codex" || cxSteps[0].ThinkingTokens != 100 || cxSteps[0].InputTokens != 4000 {
		t.Fatalf("unexpected codex steps: win=%d model=%q steps=%+v", ctxWin, finalModel, cxSteps)
	}

	// Antigravity Protobuf wire decoder & ParseAntigravityGenRows.
	var usage []byte
	usage = append(usage, pbBytesField(1, []byte("gemini-4-neon"))...)
	usage = append(usage, pbVarField(2, 50000)...)
	usage = append(usage, pbVarField(3, 500)...)
	usage = append(usage, pbVarField(5, 45000)...)
	usage = append(usage, pbVarField(9, 200)...)
	usage = append(usage, pbVarField(10, 300)...)
	var ttft, stream []byte
	ttft = append(ttft, pbVarField(1, 2)...)
	stream = append(stream, pbVarField(1, 5)...)
	var mapEnt []byte
	mapEnt = append(mapEnt, pbBytesField(1, []byte("cascade_id"))...)
	mapEnt = append(mapEnt, pbBytesField(2, []byte("conv-1"))...)
	var chat []byte
	chat = append(chat, pbBytesField(4, usage)...)
	chat = append(chat, pbBytesField(11, ttft)...)
	chat = append(chat, pbBytesField(12, stream)...)
	chat = append(chat, pbBytesField(19, []byte("gemini-4-neon"))...)
	chat = append(chat, pbBytesField(20, mapEnt)...)
	var gen []byte
	gen = append(gen, pbBytesField(1, chat)...)
	gen = append(gen, pbVarField(2, 9)...)

	agSteps, _ := ParseAntigravityGenRows("conv-1", "", &AntigravityDBSnapshot{
		GenRows:         []AntigravityRawGenRow{{Idx: 1, Data: gen}},
		CheckpointSteps: map[int]bool{9: true},
	})
	if len(agSteps) != 1 || agSteps[0].StepNumber != 10 || !agSteps[0].IsCompact || agSteps[0].TTFTMs != 2000 || agSteps[0].TokensPerSec != 100 {
		t.Fatalf("unexpected antigravity proto step: %+v", agSteps)
	}
}

func TestComputeStreamingTPSAndAntigravityBurstGuard(t *testing.T) {
	// Direct helper checks.
	if tps, buf := ComputeStreamingTPS(0, 1000); tps != 0 || buf {
		t.Fatalf("zero tokens should return (0, false), got (%.2f, %v)", tps, buf)
	}
	if tps, buf := ComputeStreamingTPS(120, 0); tps != 0 || buf {
		t.Fatalf("zero stream duration should return (0, false), got (%.2f, %v)", tps, buf)
	}
	if tps, buf := ComputeStreamingTPS(120, 72); tps != 0 || !buf {
		t.Fatalf("72ms buffered burst should return (0, true), got (%.2f, %v)", tps, buf)
	}
	if tps, buf := ComputeStreamingTPS(101, 225); tps != 0 || !buf {
		t.Fatalf("225ms buffered burst (<250ms) should return (0, true), got (%.2f, %v)", tps, buf)
	}
	if tps, buf := ComputeStreamingTPS(150, 300); tps != 0 || !buf {
		t.Fatalf("short-window burst (500 t/s over 300ms > 400 cap) should return (0, true), got (%.2f, %v)", tps, buf)
	}
	if tps, buf := ComputeStreamingTPS(20, 800); tps != 0 || !buf {
		t.Fatalf("small output sample (<30 tok) should return (0, true), got (%.2f, %v)", tps, buf)
	}
	if tps, buf := ComputeStreamingTPS(5192, 2011); tps != 0 || !buf {
		t.Fatalf("multi-chunk burst (>600 t/s) should return (0, true), got (%.2f, %v)", tps, buf)
	}
	if tps, buf := ComputeStreamingTPS(30, 250); buf || tps < 119.9 || tps > 120.1 {
		t.Fatalf("short-window boundary (30 tok / 250ms) should return (120.0, false), got (%.2f, %v)", tps, buf)
	}
	if tps, buf := ComputeStreamingTPS(67, 456); buf || tps < 146.8 || tps > 147.0 {
		t.Fatalf("valid short fast tool-call (67 tok / 456ms) should return (~146.9, false), got (%.2f, %v)", tps, buf)
	}
	if tps, buf := ComputeStreamingTPS(83, 416); buf || tps < 199.4 || tps > 199.6 {
		t.Fatalf("valid short fast tool-call (83 tok / 416ms) should return (~199.5, false), got (%.2f, %v)", tps, buf)
	}
	if tps, buf := ComputeStreamingTPS(30, 500); buf || tps < 59.9 || tps > 60.1 {
		t.Fatalf("boundary (30 tok / 500ms) should return (60.0, false), got (%.2f, %v)", tps, buf)
	}
	if tps, buf := ComputeStreamingTPS(9572, 21986); buf || tps < 435.0 || tps > 436.0 {
		t.Fatalf("valid long fast stream should return (~435.4, false), got (%.2f, %v)", tps, buf)
	}

	buildGen := func(stepIdx, think, resp int, ttftSec, ttftNanos, streamSec, streamNanos uint64) []byte {
		var usage []byte
		usage = append(usage, pbBytesField(1, []byte("gemini-4-neon"))...)
		usage = append(usage, pbVarField(2, 240000)...)
		usage = append(usage, pbVarField(3, uint64(think+resp))...)
		usage = append(usage, pbVarField(5, 225000)...)
		usage = append(usage, pbVarField(9, uint64(think))...)
		usage = append(usage, pbVarField(10, uint64(resp))...)
		var ttft, stream []byte
		if ttftSec > 0 {
			ttft = append(ttft, pbVarField(1, ttftSec)...)
		}
		if ttftNanos > 0 {
			ttft = append(ttft, pbVarField(2, ttftNanos)...)
		}
		if streamSec > 0 {
			stream = append(stream, pbVarField(1, streamSec)...)
		}
		if streamNanos > 0 {
			stream = append(stream, pbVarField(2, streamNanos)...)
		}
		var mapEnt []byte
		mapEnt = append(mapEnt, pbBytesField(1, []byte("cascade_id"))...)
		mapEnt = append(mapEnt, pbBytesField(2, []byte("conv-burst"))...)
		var chat []byte
		chat = append(chat, pbBytesField(4, usage)...)
		chat = append(chat, pbBytesField(11, ttft)...)
		chat = append(chat, pbBytesField(12, stream)...)
		chat = append(chat, pbBytesField(19, []byte("gemini-4-neon"))...)
		chat = append(chat, pbBytesField(20, mapEnt)...)
		var gen []byte
		gen = append(gen, pbBytesField(1, chat)...)
		gen = append(gen, pbVarField(2, uint64(stepIdx))...)
		return gen
	}

	steps, _ := ParseAntigravityGenRows("conv-burst", "", &AntigravityDBSnapshot{
		GenRows: []AntigravityRawGenRow{
			{Idx: 1, Data: buildGen(168, 2200, 11300, 8, 900_000_000, 72, 0)},
			{Idx: 2, Data: buildGen(170, 54, 66, 8, 60_000_000, 0, 72_000_000)},
			{Idx: 3, Data: buildGen(819, 192, 5000, 30, 637_000_000, 2, 11_000_000)},
			{Idx: 4, Data: buildGen(324, 17, 50, 5, 591_000_000, 0, 456_000_000)},
		},
	})
	if len(steps) != 4 {
		t.Fatalf("expected 4 steps, got %d", len(steps))
	}
	if steps[0].BufferedBurst || steps[0].TokensPerSec < 187.0 || steps[0].TokensPerSec > 188.0 {
		t.Fatalf("step 0 should preserve valid streaming TPS ~187.5, got %+v", steps[0])
	}
	if !steps[1].BufferedBurst || steps[1].TokensPerSec != 0 || steps[1].StreamingMs != 72 || steps[1].TTFTMs != 8060 {
		t.Fatalf("step 1 (72ms burst) should suppress TPS and flag BufferedBurst, got %+v", steps[1])
	}
	if !steps[2].BufferedBurst || steps[2].TokensPerSec != 0 || steps[2].StreamingMs != 2011 {
		t.Fatalf("step 2 (2581 t/s multi-chunk burst) should suppress TPS and flag BufferedBurst, got %+v", steps[2])
	}
	if steps[3].BufferedBurst || steps[3].TokensPerSec < 146.8 || steps[3].TokensPerSec > 147.0 || steps[3].StreamingMs != 456 {
		t.Fatalf("step 3 (456ms short fast tool-call) should preserve ~146.9 t/s, got %+v", steps[3])
	}
}

func TestCodexStepClockIgnoresAdjacentLogRows(t *testing.T) {
	const usage = `"payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":1000,"output_tokens":100}}}}`
	data := strings.Join([]string{
		`{"timestamp":"2023-11-14T22:13:20Z","payload":{"type":"task_started"}}`,
		`{"timestamp":"2023-11-14T22:13:23Z","payload":{"type":"item_completed","item":{"type":"Reasoning"},"started_at_ms":1700000002000}}`,
		`{"timestamp":"2023-11-14T22:13:24Z","payload":{"type":"custom_tool_call"}}`,
		`{"timestamp":"2023-11-14T22:13:24.998Z","payload":{"type":"custom_tool_call_output","output":[{"text":"ok"}]}}`,
		`{"timestamp":"2023-11-14T22:13:25Z",` + usage,
		// An old background tool completing after a step boundary is not first activity.
		`{"timestamp":"2023-11-14T22:13:26Z","payload":{"type":"item_completed","item":{"type":"CommandExecution"},"started_at_ms":1700000001000}}`,
		`{"timestamp":"2023-11-14T22:13:28Z","payload":{"type":"function_call"}}`,
		`{"timestamp":"2023-11-14T22:13:33Z","payload":{"type":"function_call_output","output":"plain"}}`,
		`{"timestamp":"2023-11-14T22:13:33Z",` + usage,
		`{"timestamp":"2023-11-14T22:13:34Z","payload":{"type":"task_complete"}}`,
		`{"timestamp":"2023-11-14T22:14:20Z","payload":{"type":"custom_tool_call_output","output":[]}}`,
		`{"timestamp":"2023-11-14T22:14:21Z",` + usage,
		`{"timestamp":"2023-11-14T22:14:22Z","payload":{"type":"task_started"}}`,
		`{"timestamp":"2023-11-14T22:14:22.002Z",` + usage,
	}, "\n")
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	var outputs []string
	steps, _, _ := ParseCodexJSONLSteps(path, "", func(l CodexLine) {
		if l.Output != "" {
			outputs = append(outputs, l.Output)
		}
	})
	if len(outputs) != 3 || !strings.Contains(outputs[0], "ok") || outputs[1] != "plain" {
		t.Fatalf("unexpected string/array tool outputs %q", outputs)
	}
	if len(steps) != 4 || steps[0].DurationMs != 5000 || steps[0].TTFTMs != 2000 || steps[0].TokensPerSec != 20 || !steps[0].EstimatedTPS || !steps[0].EstimatedTTFT || steps[0].BufferedBurst {
		t.Fatalf("wrong timing for reasoning + tool: %+v", steps)
	}
	if steps[1].DurationMs != 8000 || steps[1].TTFTMs != 3000 || !steps[1].EstimatedTTFT || steps[1].TokensPerSec != 12.5 {
		t.Fatalf("wrong timing for tool only: %+v", steps[1])
	}
	for _, st := range steps[2:] {
		if st.TTFTMs != 0 || st.TokensPerSec != 0 || st.BufferedBurst || st.EstimatedTTFT || st.EstimatedTPS {
			t.Fatalf("missing or too-short windows must not imply streaming: %+v", st)
		}
	}
}
