package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wfu/mycode/sdk/plugin-go/plugintest"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

type stubSessionReader struct {
	snap *sidecar.SessionSnapshot
}

func (s *stubSessionReader) SessionInfo(_ context.Context, _ string) (*sidecar.SessionSnapshot, error) {
	return s.snap, nil
}

func sampleMultiStepSnapshot() *sidecar.SessionSnapshot {
	return &sidecar.SessionSnapshot{
		ThreadID:       "th-steps-1",
		Title:          "开发上下文窗口状态栏插件",
		Provider:       "antigravity",
		SessionID:      "sess-steps-demo",
		ModelID:        "gemini-4-neon-xhigh",
		ModelLabel:     "Gemini 4 Neon",
		Status:         "running",
		ContextUsed:    153700,
		ContextWindow:  512000,
		RunningThreads: 7,
		Steps: []sidecar.SessionUsageStep{
			{
				Index: 1, Role: "user", TextBytes: 2400,
			},
			{
				Index: 2, StepID: "st-1", Role: "assistant", AgentRole: "main", IsSubStep: true,
				Model: "gemini-4-neon-xhigh", TTFTMs: 17400, DurationMs: 26000, TokensPerSec: 52.4,
				InputTokens: 25500, CachedTokens: 0, ThinkingTokens: 987, OutputTokens: 268,
				ContextUsed: 25500, ContextWindow: 512000, CostUSD: 0.091,
			},
			{
				Index: 3, StepID: "st-2", Role: "assistant", AgentRole: "main", IsSubStep: true,
				Model: "gemini-4-neon-xhigh", TTFTMs: 5800, DurationMs: 12000, TokensPerSec: 41.1,
				InputTokens: 15245, CachedTokens: 24455, ThinkingTokens: 206, OutputTokens: 193,
				ContextUsed: 39700, ContextWindow: 512000, CostUSD: 0.055,
			},
			{
				Index: 4, StepID: "st-3", Role: "assistant", AgentRole: "main", IsSubStep: true,
				Model: "gemini-4-neon-xhigh", TTFTMs: 5600, DurationMs: 15000, TokensPerSec: 84.1,
				InputTokens: 10924, CachedTokens: 45676, ThinkingTokens: 511, OutputTokens: 281,
				ContextUsed: 56600, ContextWindow: 512000, CostUSD: 0.051, IsCompact: true,
			},
			{
				Index: 5, StepID: "st-4", Role: "assistant", AgentRole: "main", IsSubStep: true,
				Model: "gemini-4-neon-xhigh", TTFTMs: 6100, DurationMs: 13400, TokensPerSec: 47.9,
				InputTokens: 4457, CachedTokens: 149243, ThinkingTokens: 133, OutputTokens: 217,
				ContextUsed: 153700, ContextWindow: 512000, CostUSD: 0.041,
			},
		},
		Subagents: []sidecar.SessionSubagentSummary{
			{ID: "sub-1", Label: "Researcher 1", Status: "running"},
			{ID: "sub-2", Label: "Researcher 2", Status: "running"},
			{ID: "sub-3", Label: "Researcher 3", Status: "running"},
			{ID: "sub-4", Label: "Researcher 4", Status: "running"},
			{ID: "sub-5", Label: "Researcher 5", Status: "running"},
		},
	}
}

func TestComplianceTopBarCapsulePopoverAndFilters(t *testing.T) {
	plugintest.ValidateManifestFile(t, "manifest.json")

	home := t.TempDir()
	reader := &stubSessionReader{snap: sampleMultiStepSnapshot()}

	h := plugintest.StartPipeHarness(t, pluginID, func(in io.Reader, out io.Writer) *sidecar.Server {
		return buildServer(in, out, home, reader)
	})

	// 1. Validate SDUI compliance across all 4 surfaces.
	for _, req := range []sdui.ViewRequest{
		{ViewID: "slot:topbar.right.actions", Kind: "slot", SlotID: sdui.SlotTopBarRightActions, ContextID: "th-steps-1"},
		{ViewID: popoverViewID, Kind: "popover", Route: popoverViewID, ContextID: "th-steps-1"},
		{ViewID: "inspector:step_usage_panel", Kind: "inspector", PanelID: "step_usage_panel", ContextID: "th-steps-1"},
		{ViewID: "page:steps", Kind: "page", Route: "steps", ContextID: "th-steps-1"},
	} {
		plugintest.RunUICompliance(t, h, req)
	}

	// 2. Top-right capsule shows running + subagent counts, latest TPS, and TTFT.
	var slotResp sdui.UIResponse
	if err := h.Call("ui.render_view", sdui.ViewRequest{
		ViewID: "slot:topbar.right.actions", Kind: "slot", SlotID: sdui.SlotTopBarRightActions, ContextID: "th-steps-1",
	}, &slotResp); err != nil {
		t.Fatalf("render topbar slot: %v", err)
	}
	rawSlot, _ := json.Marshal(slotResp.Root)
	for _, want := range []string{"7 运行 · 5 子", "47.9 t/s", "6.1s", "toggle_steps_popover"} {
		if !strings.Contains(string(rawSlot), want) {
			t.Fatalf("expected topbar slot to contain %q, got %s", want, string(rawSlot))
		}
	}

	// 3. Clicking capsule returns OpenPopover targeting popover:steps.
	var clickResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: pluginID, ViewID: "slot:topbar.right.actions", ActionID: "toggle_steps_popover", ContextID: "th-steps-1",
	}, &clickResp); err != nil {
		t.Fatalf("toggle_steps_popover: %v", err)
	}
	if clickResp.OpenPopover == nil || clickResp.OpenPopover.ViewID != popoverViewID || clickResp.OpenPopover.Width < 540 {
		t.Fatalf("unexpected OpenPopover: %+v", clickResp.OpenPopover)
	}

	// 4. Popover shows reverse-chronological 7-col step table with 4-tier cache colors and tooltips.
	var popResp sdui.UIResponse
	if err := h.Call("ui.render_view", sdui.ViewRequest{
		ViewID: popoverViewID, Kind: "popover", Route: popoverViewID, ContextID: "th-steps-1",
	}, &popResp); err != nil {
		t.Fatalf("render popover: %v", err)
	}
	rawPop, _ := json.Marshal(popResp.Root)
	for _, want := range []string{
		"按步查看 (4)", "总汇总", "su-steps-table",
		"Gemini 4 Neon · 极高", "47.9 t/s", "6.1s", "153.7k / 133 / 217", "97.1%", "$0.041",
		"17.4s", "80.7%", "61.6%", "0%", "tooltip",
	} {
		if !strings.Contains(string(rawPop), want) {
			t.Fatalf("expected popover step table to contain %q, got %s", want, string(rawPop))
		}
	}

	// 5. Filter by slow_ttft narrows rows cleanly.
	var filterResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: pluginID, ViewID: popoverViewID, ActionID: "filter:slow_ttft", ContextID: "th-steps-1",
	}, &filterResp); err != nil {
		t.Fatalf("filter:slow_ttft: %v", err)
	}
	rawFiltered, _ := json.Marshal(filterResp.Root)
	if !strings.Contains(string(rawFiltered), "17.4s") || strings.Contains(string(rawFiltered), "153.7k / 133 / 217") {
		t.Fatalf("expected slow_ttft filter to keep only >=10s TTFT steps, got %s", string(rawFiltered))
	}

	// 6. Switch to tab 1 ("总汇总") renders KPIs, stacked bar, and per-model summary table.
	var sumResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: pluginID, ViewID: popoverViewID, ActionID: "switch_tab", ContextID: "th-steps-1",
		FormValues: map[string]any{"su-tab": 1},
	}, &sumResp); err != nil {
		t.Fatalf("switch_tab summary: %v", err)
	}
	if err := sdui.ValidateTree(sumResp.Root); err != nil {
		t.Fatalf("invalid summary tree: %v", err)
	}
	rawSum, _ := json.Marshal(sumResp.Root)
	for _, want := range []string{"su-sum-bar", "su-model-table", "平均输出速度", "按模型汇总"} {
		if !strings.Contains(string(rawSum), want) {
			t.Fatalf("expected summary view to contain %q, got %s", want, string(rawSum))
		}
	}
}

// ---------------------------------------------------------------------------
// Protobuf wire encoder helpers for deterministic Antigravity SQLite tests
// ---------------------------------------------------------------------------

func pbAppendVarint(b []byte, v uint64) []byte {
	for v >= 0x80 {
		b = append(b, byte(v)|0x80)
		v >>= 7
	}
	return append(b, byte(v))
}

func pbTag(fn uint64, wt uint64) []byte {
	return pbAppendVarint(nil, (fn<<3)|wt)
}

func pbFieldVarint(fn uint64, v uint64) []byte {
	out := pbTag(fn, 0)
	return pbAppendVarint(out, v)
}

func pbFieldBytes(fn uint64, data []byte) []byte {
	out := pbTag(fn, 2)
	out = pbAppendVarint(out, uint64(len(data)))
	return append(out, data...)
}

func pbDuration(sec int64, nanos int32) []byte {
	var b []byte
	if sec > 0 {
		b = append(b, pbFieldVarint(1, uint64(sec))...)
	}
	if nanos > 0 {
		b = append(b, pbFieldVarint(2, uint64(nanos))...)
	}
	return b
}

func pbMapEntry(k, v string) []byte {
	var b []byte
	b = append(b, pbFieldBytes(1, []byte(k))...)
	b = append(b, pbFieldBytes(2, []byte(v))...)
	return b
}

func buildSyntheticAntigravityGenBlob(cascadeID string, stepIdx int, model string, inTok, cacheTok, thinkTok, respTok int, ttftSec int64, ttftNanos int32, streamSec int64, streamNanos int32) []byte {
	var usage []byte
	usage = append(usage, pbFieldBytes(1, []byte(model))...)
	usage = append(usage, pbFieldVarint(2, uint64(inTok))...)
	usage = append(usage, pbFieldVarint(3, uint64(thinkTok+respTok))...)
	usage = append(usage, pbFieldVarint(5, uint64(cacheTok))...)
	usage = append(usage, pbFieldVarint(9, uint64(thinkTok))...)
	usage = append(usage, pbFieldVarint(10, uint64(respTok))...)

	var chat []byte
	chat = append(chat, pbFieldBytes(4, usage)...)
	chat = append(chat, pbFieldBytes(11, pbDuration(ttftSec, ttftNanos))...)
	chat = append(chat, pbFieldBytes(12, pbDuration(streamSec, streamNanos))...)
	chat = append(chat, pbFieldBytes(19, []byte(model))...)
	if cascadeID != "" {
		chat = append(chat, pbFieldBytes(20, pbMapEntry("cascade_id", cascadeID))...)
	}

	var gen []byte
	gen = append(gen, pbFieldBytes(1, chat)...)
	gen = append(gen, pbFieldVarint(2, uint64(stepIdx))...)
	return gen
}

func TestAntigravityProtobufAndSQLiteParsing(t *testing.T) {
	own1 := buildSyntheticAntigravityGenBlob("conv-main", 1, "gemini-4-neon-xhigh", 25500, 0, 987, 268, 17, 400_000_000, 23, 950_000_000)
	// Cloned step from parent conversation must be filtered out.
	foreign := buildSyntheticAntigravityGenBlob("conv-parent", 0, "gemini-4-neon-xhigh", 99999, 50000, 100, 100, 2, 0, 2, 0)
	compact := buildSyntheticAntigravityGenBlob("conv-main", 70, "gemini-4-neon-xhigh", 149300, 142580, 243, 236, 18, 100_000_000, 20, 900_000_000)
	own2 := buildSyntheticAntigravityGenBlob("conv-main", 74, "gemini-4-neon-xhigh", 153700, 149243, 133, 217, 6, 100_000_000, 7, 300_000_000)

	snap := &antigravityDBSnapshot{
		GenRows: []antigravityRawGenRow{
			{Idx: 0, Data: foreign},
			{Idx: 1, Data: own1},
			{Idx: 2, Data: compact},
			{Idx: 3, Data: own2},
		},
		CheckpointSteps: map[int]bool{70: true},
	}

	steps, _ := parseAntigravityGenRows("conv-main", "gemini-4-neon-xhigh", snap)
	if len(steps) != 3 {
		t.Fatalf("expected 3 own steps (filtering cloned parent step), got %d: %+v", len(steps), steps)
	}
	if steps[0].StepNumber != 2 || steps[0].TTFTMs != 17400 || steps[0].ThinkingTokens != 987 || steps[0].OutputTokens != 268 {
		t.Fatalf("unexpected step 0: %+v", steps[0])
	}
	if steps[1].StepNumber != 71 || !steps[1].IsCompact {
		t.Fatalf("expected step 1 to be compact #71, got %+v", steps[1])
	}
	if steps[2].StepNumber != 75 || steps[2].IsCompact || steps[2].TTFTMs != 6100 || steps[2].ContextUsed != 153700 || steps[2].CachedTokens != 149243 {
		t.Fatalf("unexpected step 2: %+v", steps[2])
	}
	if steps[2].TokensPerSec < 47.0 || steps[2].TokensPerSec > 49.0 {
		t.Fatalf("expected step 2 TPS ~47.9, got %.2f", steps[2].TokensPerSec)
	}

	// End-to-end read-only SQLite query verification when sqlite3 CLI is available.
	if sqliteBin, err := exec.LookPath("sqlite3"); err == nil && sqliteBin != "" {
		home := t.TempDir()
		convDir := filepath.Join(home, ".gemini", "antigravity-cli", "conversations")
		if err := os.MkdirAll(convDir, 0o755); err != nil {
			t.Fatal(err)
		}
		dbPath := filepath.Join(convDir, "conv-main.db")
		sql := fmt.Sprintf(`
CREATE TABLE steps (idx INTEGER PRIMARY KEY, step_type INTEGER, status INTEGER);
CREATE TABLE gen_metadata (idx INTEGER PRIMARY KEY, data BLOB);
INSERT INTO steps(idx, step_type, status) VALUES (1, 15, 3), (70, 23, 3), (74, 15, 3);
INSERT INTO gen_metadata(idx, data) VALUES (0, X'%s'), (1, X'%s'), (2, X'%s'), (3, X'%s');
`, hex.EncodeToString(foreign), hex.EncodeToString(own1), hex.EncodeToString(compact), hex.EncodeToString(own2))
		cmd := exec.Command(sqliteBin, dbPath)
		cmd.Stdin = strings.NewReader(sql)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("seed sqlite db: %v (%s)", err, string(out))
		}

		col := newStepCollector(home)
		rep := col.Collect(context.Background(), &sidecar.SessionSnapshot{
			ThreadID:  "th-ag-sql",
			Title:     "SQLite Trajectory Test",
			Provider:  "antigravity",
			SessionID: "conv-main",
			ModelID:   "gemini-4-neon-xhigh",
		})
		if len(rep.Steps) != 3 || rep.Steps[2].StepNumber != 75 || rep.Summary.CompactCount != 1 || !strings.Contains(rep.SourceQuality, "SQLite") {
			t.Fatalf("expected SQLite trajectory steps with #75 + 1 compact, got quality=%q steps=%+v", rep.SourceQuality, rep.Steps)
		}
		if rep.LatestTTFTMs != 6100 {
			t.Fatalf("expected LatestTTFTMs=6100, got %d", rep.LatestTTFTMs)
		}
	}
}

func TestClaudeAndCodexPerStepMerge(t *testing.T) {
	home := t.TempDir()

	// 1. Claude main JSONL + subagent JSONL + exact StepID host TTFT alignment.
	claudeDir := filepath.Join(home, ".claude", "projects", "demo")
	subDir := filepath.Join(claudeDir, "cl-sess-1", "subagents")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mainJSONL := strings.Join([]string{
		`{"timestamp":"2026-12-14T00:00:00Z","message":{"role":"user","content":"audit repo"}}`,
		`{"timestamp":"2026-12-14T00:00:05Z","message":{"id":"msg_01","role":"assistant","model":"claude-sonnet-4","content":[{"type":"thinking","thinking":"analyzing files carefully"},{"type":"text","text":"Running search"}],"usage":{"input_tokens":2000,"cache_read_input_tokens":48000,"cache_creation_input_tokens":0,"output_tokens":300}}}`,
		`{"timestamp":"2026-12-14T00:00:12Z","message":{"id":"msg_02","role":"assistant","model":"claude-sonnet-4","content":[{"type":"text","text":"Done"}],"usage":{"input_tokens":1000,"cache_read_input_tokens":54000,"cache_creation_input_tokens":0,"output_tokens":200}}}`,
	}, "\n")
	if err := os.WriteFile(filepath.Join(claudeDir, "cl-sess-1.jsonl"), []byte(mainJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	subJSONL := `{"timestamp":"2026-12-14T00:00:08Z","message":{"id":"sub_m1","role":"assistant","model":"claude-haiku-4","content":[{"type":"text","text":"sub done"}],"usage":{"input_tokens":500,"cache_read_input_tokens":9500,"output_tokens":120}}}`
	if err := os.WriteFile(filepath.Join(subDir, "agent-1.jsonl"), []byte(subJSONL), 0o644); err != nil {
		t.Fatal(err)
	}

	col := newStepCollector(home)
	clRep := col.Collect(context.Background(), &sidecar.SessionSnapshot{
		ThreadID:  "th-cl",
		Provider:  "claude",
		SessionID: "cl-sess-1",
		ModelID:   "claude-sonnet-4",
		Steps: []sidecar.SessionUsageStep{
			{Index: 1, StepID: "msg_01", Role: "assistant", IsSubStep: true, TTFTMs: 1850, TokensPerSec: 64.2},
			{Index: 2, StepID: "msg_02", Role: "assistant", IsSubStep: true, TTFTMs: 2400, TokensPerSec: 71.5},
		},
	})
	if len(clRep.Steps) != 3 {
		t.Fatalf("expected 2 main + 1 subagent Claude steps, got %d: %+v", len(clRep.Steps), clRep.Steps)
	}
	if clRep.Steps[0].TTFTMs != 1850 || clRep.Steps[0].ThinkingTokens <= 0 || clRep.Steps[1].TTFTMs != 2400 {
		t.Fatalf("expected exact StepID TTFT alignment + thinking split, got %+v", clRep.Steps)
	}
	if clRep.Steps[2].AgentRole != "subagent" || clRep.Summary.SubStepCount != 1 {
		t.Fatalf("expected 1 subagent step, got %+v", clRep.Steps[2])
	}

	// 2. Codex multi-step JSONL.
	codexDir := filepath.Join(home, ".codex", "sessions", "2026", "12", "14")
	if err := os.MkdirAll(codexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	codexJSONL := strings.Join([]string{
		`{"timestamp":"2026-12-14T00:00:00Z","payload":{"model":"gpt-5.3-codex"}}`,
		`{"timestamp":"2026-12-14T00:00:04Z","payload":{"info":{"last_token_usage":{"input_tokens":32000,"cached_input_tokens":28000,"output_tokens":180,"reasoning_output_tokens":90}}}}`,
		`{"timestamp":"2026-12-14T00:00:10Z","payload":{"info":{"last_token_usage":{"input_tokens":45000,"cached_input_tokens":42000,"output_tokens":240,"reasoning_output_tokens":120}}}}`,
	}, "\n")
	if err := os.WriteFile(filepath.Join(codexDir, "rollout-cx-sess-1.jsonl"), []byte(codexJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	cxRep := col.Collect(context.Background(), &sidecar.SessionSnapshot{
		ThreadID:  "th-cx",
		Provider:  "codex",
		SessionID: "cx-sess-1",
		ModelID:   "gpt-5.3-codex",
	})
	if len(cxRep.Steps) != 2 || cxRep.Steps[1].ThinkingTokens != 120 || cxRep.Steps[1].CachePct < 90 {
		t.Fatalf("unexpected Codex multi-step report: %+v", cxRep.Steps)
	}
}

func TestIdleWALAntigravitySQLiteAndTurnMergeAndThreadPrefsIsolation(t *testing.T) {
	// 1. Idle WAL-mode SQLite DB (no -wal/-shm sidecars after writer closes) must NOT degrade to turn-level fallback.
	if sqliteBin, err := exec.LookPath("sqlite3"); err == nil && sqliteBin != "" {
		home := t.TempDir()
		convDir := filepath.Join(home, ".gemini", "antigravity-cli", "conversations")
		if err := os.MkdirAll(convDir, 0o755); err != nil {
			t.Fatal(err)
		}
		dbPath := filepath.Join(convDir, "conv-wal.db")
		// Step 1 has TTFT=0 and Stream=0 to prove turn-level host steps are NOT merged into per-step SQLite records.
		s1 := buildSyntheticAntigravityGenBlob("conv-wal", 1, "gemini-4-neon-xhigh", 30000, 10000, 500, 200, 0, 0, 0, 0)
		s2 := buildSyntheticAntigravityGenBlob("conv-wal", 2, "gemini-4-neon-xhigh", 45000, 40000, 300, 150, 3, 200_000_000, 5, 0)
		sql := fmt.Sprintf(`
PRAGMA journal_mode = WAL;
CREATE TABLE steps (idx INTEGER PRIMARY KEY, step_type INTEGER, status INTEGER);
CREATE TABLE gen_metadata (idx INTEGER PRIMARY KEY, data BLOB);
INSERT INTO steps(idx, step_type, status) VALUES (1, 15, 3), (2, 15, 3);
INSERT INTO gen_metadata(idx, data) VALUES (0, X'%s'), (1, X'%s');
PRAGMA wal_checkpoint(TRUNCATE);
`, hex.EncodeToString(s1), hex.EncodeToString(s2))
		cmd := exec.Command(sqliteBin, dbPath)
		cmd.Stdin = strings.NewReader(sql)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("seed WAL sqlite db: %v (%s)", err, string(out))
		}
		// Ensure sidecar files are absent just like an idle closed Antigravity conversation DB.
		_ = os.Remove(dbPath + "-wal")
		_ = os.Remove(dbPath + "-shm")

		col := newStepCollector(home)
		rep := col.Collect(context.Background(), &sidecar.SessionSnapshot{
			ThreadID:  "th-wal",
			Title:     "Idle WAL Conversation",
			Provider:  "antigravity",
			SessionID: "conv-wal",
			ModelID:   "gemini-4-neon-xhigh",
			// Turn-level host record (IsSubStep=false, StepID="") must NOT pollute per-step SQLite timing.
			Steps: []sidecar.SessionUsageStep{
				{
					Index: 1, Role: "assistant", IsSubStep: false,
					TTFTMs: 952000, DurationMs: 952000, TokensPerSec: 999.0,
					InputTokens: 43700, ContextUsed: 43700,
				},
			},
		})
		if len(rep.Steps) != 2 || !strings.Contains(rep.SourceQuality, "SQLite") {
			t.Fatalf("expected 2 SQLite steps from idle WAL DB, got quality=%q steps=%+v", rep.SourceQuality, rep.Steps)
		}
		if rep.Steps[0].TTFTMs != 0 || rep.Steps[0].TokensPerSec != 0 {
			t.Fatalf("expected turn-level host timing NOT to contaminate per-step SQLite row 0, got %+v", rep.Steps[0])
		}
		if rep.Steps[1].TTFTMs != 3200 {
			t.Fatalf("expected step 1 SQLite TTFTMs=3200, got %+v", rep.Steps[1])
		}
		// Verify immutable read did not create stray -shm/-wal files.
		if _, err := os.Stat(dbPath + "-shm"); !os.IsNotExist(err) {
			t.Fatalf("expected read-only immutable WAL query not to create -shm file")
		}
	}

	// 2. Filter and activeTab preferences must be isolated per thread.
	prefs := newStepViewPrefs()
	prefs.setFilter("th-a", "slow_ttft")
	prefs.setTab("th-a", 1)

	tabA, filterA := prefs.snapshot("th-a")
	if tabA != 1 || filterA != "slow_ttft" {
		t.Fatalf("unexpected prefs for th-a: tab=%d filter=%q", tabA, filterA)
	}
	tabB, filterB := prefs.snapshot("th-b")
	if tabB != 0 || filterB != "all" {
		t.Fatalf("expected th-b to stay isolated with default tab=0 filter=all, got tab=%d filter=%q", tabB, filterB)
	}
}

func TestBufferedBurstFilteringWeightedAvgAndPlanAUI(t *testing.T) {
	// Mirror real Antigravity neon-4 session:
	// #169: 2200+11300=13500 tok over 72.0s  -> 187.5 t/s (valid)
	// #171: 54+66=120 tok over 72ms          -> buffered burst (0, —)
	// #173: 3100+62=3162 tok over 20.413s    -> 154.9 t/s (valid)
	// #175: 38+62=100 tok over 65ms          -> buffered burst (0, —)
	// #177: 192+5000=5192 tok over 2.011s    -> multi-chunk burst >600 t/s (0, —)
	s169 := buildSyntheticAntigravityGenBlob("conv-plan-a", 168, "gemini-4-neon", 225600, 220400, 2200, 11300, 8, 900_000_000, 72, 0)
	s171 := buildSyntheticAntigravityGenBlob("conv-plan-a", 170, "gemini-4-neon", 239200, 225600, 54, 66, 8, 60_000_000, 0, 72_000_000)
	s173 := buildSyntheticAntigravityGenBlob("conv-plan-a", 172, "gemini-4-neon", 239400, 237000, 3100, 62, 8, 200_000_000, 20, 413_000_000)
	s175 := buildSyntheticAntigravityGenBlob("conv-plan-a", 174, "gemini-4-neon", 243000, 239400, 38, 62, 7, 860_000_000, 0, 65_000_000)
	s177 := buildSyntheticAntigravityGenBlob("conv-plan-a", 176, "gemini-4-neon", 245000, 240000, 192, 5000, 30, 637_000_000, 2, 11_000_000)

	steps, _ := parseAntigravityGenRows("conv-plan-a", "gemini-4-neon", &antigravityDBSnapshot{
		GenRows: []antigravityRawGenRow{
			{Idx: 0, Data: s169},
			{Idx: 1, Data: s171},
			{Idx: 2, Data: s173},
			{Idx: 3, Data: s175},
			{Idx: 4, Data: s177},
		},
	})
	if len(steps) != 5 {
		t.Fatalf("expected 5 steps, got %d", len(steps))
	}

	// Merging host sub-steps (even with exact StepID or tail-align) must NEVER
	// overwrite server-confirmed buffered burst rows with host TPS.
	merged := mergeLogStepsWithHost(steps, nil, []sidecar.SessionUsageStep{
		{Index: 1, StepID: "ag-gen-1", Role: "assistant", IsSubStep: true, TTFTMs: 8060, TokensPerSec: 1666.7},
		{Index: 2, StepID: "ag-gen-3", Role: "assistant", IsSubStep: true, TTFTMs: 7860, TokensPerSec: 95.0},
		{Index: 3, StepID: "ag-gen-4", Role: "assistant", IsSubStep: true, TTFTMs: 30637, TokensPerSec: 2581.8},
	}, true)

	if merged[1].TokensPerSec != 0 || !merged[1].BufferedBurst {
		t.Fatalf("#171 buffered burst must stay suppressed after host merge, got %+v", merged[1])
	}
	if merged[3].TokensPerSec != 0 || !merged[3].BufferedBurst {
		t.Fatalf("#175 buffered burst must not be overwritten by host TPS 95.0, got %+v", merged[3])
	}
	if merged[4].TokensPerSec != 0 || !merged[4].BufferedBurst {
		t.Fatalf("#177 multi-chunk burst must stay suppressed, got %+v", merged[4])
	}

	sum, latestTPS, latestTTFT := summarizeStepRecords(merged)
	// Token/time-weighted AvgTPS = (13500 + 3162) / (72.0 + 20.413) = 180.299 t/s
	// (vs unweighted arithmetic average (187.5 + 154.9)/2 = 171.2 t/s).
	if sum.AvgTPS < 180.1 || sum.AvgTPS > 180.5 {
		t.Fatalf("expected token-weighted AvgTPS ~180.3, got %.2f", sum.AvgTPS)
	}
	if len(sum.ByModel) != 1 || sum.ByModel[0].AvgTPS < 180.1 || sum.ByModel[0].AvgTPS > 180.5 {
		t.Fatalf("expected per-model weighted AvgTPS ~180.3, got %+v", sum.ByModel)
	}
	if sum.ValidTPSStepCount != 2 || sum.BufferedBurstCount != 3 {
		t.Fatalf("expected ValidTPSStepCount=2 BufferedBurstCount=3, got valid=%d burst=%d", sum.ValidTPSStepCount, sum.BufferedBurstCount)
	}
	// Topbar latest TPS must skip trailing buffered steps (#175, #177) and hold #173's 154.9 t/s.
	if latestTPS < 154.8 || latestTPS > 155.0 {
		t.Fatalf("expected stabilized latestTPS ~154.9, got %.2f", latestTPS)
	}
	// Latest TTFT still reflects the newest step (#177 = 30637ms).
	if latestTTFT != 30637 {
		t.Fatalf("expected latestTTFT=30637, got %d", latestTTFT)
	}

	rep := StepReport{
		HasSession:    true,
		ThreadID:      "th-plan-a",
		Title:         "Plan A Burst Check",
		Provider:      "antigravity",
		Model:         "gemini-4-neon",
		Status:        "ready",
		Steps:         merged,
		Summary:       sum,
		LatestTPS:     latestTPS,
		LatestTTFTMs:  latestTTFT,
		SourceQuality: "Antigravity SQLite",
	}

	// Topbar capsule shows stabilized 154.9 t/s and never leaks 1538/1666/2581.
	topRaw, _ := json.Marshal(renderTopBarSlot(rep))
	if !strings.Contains(string(topRaw), "154.9 t/s") {
		t.Fatalf("expected topbar capsule to show stabilized 154.9 t/s, got %s", string(topRaw))
	}

	// Steps table renders "缓冲" for buffered bursts and detailed streaming breakdown in tooltips.
	prefs := newStepViewPrefs()
	stepsRaw, _ := json.Marshal(renderPanelRoot(rep, prefs, "th-plan-a", false))
	stepsJSON := string(stepsRaw)
	for _, want := range []string{
		`"text":"缓冲"`,
		"缓冲返回，不计入流式速率",
		"流式 72ms",
		"流式 65ms",
		"流式 20.4s",
		"154.9 t/s",
		"187.5 t/s",
	} {
		if !strings.Contains(stepsJSON, want) {
			t.Fatalf("expected Plan A steps UI to contain %q, got %s", want, stepsJSON)
		}
	}
	for _, forbidden := range []string{"1538.5", "1666.7", "2581.8"} {
		if strings.Contains(stepsJSON, forbidden) {
			t.Fatalf("steps UI must not contain inflated burst TPS %q: %s", forbidden, stepsJSON)
		}
	}

	// Verify short-window recovery (456ms fast tool call), short-output sample label ("短输出"),
	// and missing-timing fallback ("—") in stepTPSCell.
	shortValidCell := stepTPSCell(StepRecord{TokensPerSec: 146.9, StreamingMs: 456, ThinkingTokens: 17, OutputTokens: 50}, "")
	if shortValidCell["text"] != "146.9 t/s" {
		t.Fatalf("expected valid short-window step to show 146.9 t/s, got %+v", shortValidCell)
	}
	shortSampleCell := stepTPSCell(StepRecord{BufferedBurst: true, StreamingMs: 800, ThinkingTokens: 10, OutputTokens: 10}, "")
	if shortSampleCell["text"] != "短输出" || shortSampleCell["muted"] != true {
		t.Fatalf("expected small output sample to show muted 短输出, got %+v", shortSampleCell)
	}
	missingTimingCell := stepTPSCell(StepRecord{TokensPerSec: 0, BufferedBurst: false}, "")
	if missingTimingCell["text"] != "—" || missingTimingCell["muted"] != true {
		t.Fatalf("expected missing timing step to show muted —, got %+v", missingTimingCell)
	}

	// Summary tab shows weighted AvgTPS and effective step count.
	sumRaw, _ := json.Marshal(renderSummaryTab(rep))
	sumJSON := string(sumRaw)
	for _, want := range []string{"180.3 t/s", "有效 2/5 步（加权）"} {
		if !strings.Contains(sumJSON, want) {
			t.Fatalf("expected summary tab to contain %q, got %s", want, sumJSON)
		}
	}
}

func TestModelDisplayNameEffortAndSummaryGrouping(t *testing.T) {
	// 1. Mixed effort tiers of the same base model merge into ONE canonical row in summary,
	// while each step row displays "真实模型名 · 推理等级" with proportional font and rich tooltip.
	home := t.TempDir()
	col := newStepCollector(home)
	rep := col.Collect(context.Background(), &sidecar.SessionSnapshot{
		ThreadID:   "th-effort-merge",
		Title:      "Effort Merge Test",
		Provider:   "antigravity",
		ModelID:    "gemini-4-neon-xhigh",
		ModelLabel: "Gemini 4 Neon",
		Effort:     "xhigh",
		Status:     "ready",
		Steps: []sidecar.SessionUsageStep{
			{
				Index: 1, StepID: "s1", Role: "assistant", AgentRole: "main", IsSubStep: true,
				Model: "gemini-4-neon-high", Effort: "high",
				InputTokens: 2000, CachedTokens: 18000, OutputTokens: 200, ContextUsed: 20000,
				TTFTMs: 3000, DurationMs: 6000, TokensPerSec: 120.0, CostUSD: 0.020,
			},
			{
				Index: 2, StepID: "s2", Role: "assistant", AgentRole: "main", IsSubStep: true,
				Model: "gemini-4-neon", // bare response model without effort suffix -> inherits session xhigh
				InputTokens: 1000, CachedTokens: 24000, OutputTokens: 300, ContextUsed: 25000,
				TTFTMs: 4000, DurationMs: 7000, TokensPerSec: 150.0, CostUSD: 0.025,
			},
			{
				Index: 3, StepID: "s3", Role: "assistant", AgentRole: "subagent", IsSubStep: true,
				Model: "claude-haiku-4-5-20251001", // different model subagent must NOT inherit session xhigh
				InputTokens: 500, CachedTokens: 4500, OutputTokens: 100, ContextUsed: 5000,
				TTFTMs: 1200, DurationMs: 2500, TokensPerSec: 90.0, CostUSD: 0.002,
			},
		},
	})

	if rep.DisplayModel != "Gemini 4 Neon" || rep.Effort != "xhigh" {
		t.Fatalf("unexpected header model/effort: display=%q effort=%q", rep.DisplayModel, rep.Effort)
	}
	if len(rep.Steps) != 3 {
		t.Fatalf("expected 3 steps, got %d", len(rep.Steps))
	}
	if rep.Steps[0].DisplayModel != "Gemini 4 Neon" || rep.Steps[0].Effort != "high" {
		t.Fatalf("step 0 should keep explicit high effort: %+v", rep.Steps[0])
	}
	if rep.Steps[1].DisplayModel != "Gemini 4 Neon" || rep.Steps[1].Effort != "xhigh" {
		t.Fatalf("step 1 bare gemini-4-neon should inherit session xhigh effort: %+v", rep.Steps[1])
	}
	if rep.Steps[2].DisplayModel != "Claude Haiku 4.5" || rep.Steps[2].Effort != "" {
		t.Fatalf("step 2 subagent haiku must NOT inherit session xhigh effort: %+v", rep.Steps[2])
	}

	// Summary merges s1 (high) + s2 (xhigh) into ONE "Gemini 4 Neon" row, plus 1 "Claude Haiku 4.5" row.
	if len(rep.Summary.ByModel) != 2 {
		t.Fatalf("expected 2 merged model rows in summary, got %d: %+v", len(rep.Summary.ByModel), rep.Summary.ByModel)
	}
	if rep.Summary.ByModel[0].DisplayModel != "Gemini 4 Neon" || rep.Summary.ByModel[0].StepCount != 2 {
		t.Fatalf("expected merged Gemini 4 Neon row with StepCount=2, got %+v", rep.Summary.ByModel[0])
	}
	if rep.Summary.ByModel[1].DisplayModel != "Claude Haiku 4.5" || rep.Summary.ByModel[1].StepCount != 1 {
		t.Fatalf("expected Claude Haiku 4.5 row with StepCount=1, got %+v", rep.Summary.ByModel[1])
	}

	// Verify rendered Plan A popover steps UI & merged summary UI.
	prefs := newStepViewPrefs()
	stepsRaw, _ := json.Marshal(renderPanelRoot(rep, prefs, "th-effort-merge", false))
	stepsJSON := string(stepsRaw)
	for _, want := range []string{
		"Gemini 4 Neon · 极高",
		"Gemini 4 Neon · 高",
		`"text":"Claude Haiku 4.5"`,
		"Gemini 4 Neon（推理等级：极高）",
		"原始模型: gemini-4-neon",
	} {
		if !strings.Contains(stepsJSON, want) {
			t.Fatalf("expected steps UI to contain %q, got %s", want, stepsJSON)
		}
	}
	if strings.Contains(stepsJSON, "neon-4") {
		t.Fatalf("steps UI must no longer display legacy neon-4 shorthand: %s", stepsJSON)
	}
	if strings.Contains(stepsJSON, "Claude Haiku 4.5 · 极高") {
		t.Fatalf("subagent Claude Haiku 4.5 must not display inherited 极高 effort: %s", stepsJSON)
	}

	sumRaw, _ := json.Marshal(renderSummaryTab(rep))
	sumJSON := string(sumRaw)
	if !strings.Contains(sumJSON, `"text":"Gemini 4 Neon"`) || strings.Contains(sumJSON, "Gemini 4 Neon ·") {
		t.Fatalf("expected merged clean base model name in summary table, got %s", sumJSON)
	}

	// 2. Codex JSONL turn_context reasoning_effort parsing.
	codexDir := filepath.Join(home, ".codex", "sessions", "2026", "12", "18")
	if err := os.MkdirAll(codexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	codexJSONL := strings.Join([]string{
		`{"timestamp":"2026-12-18T00:00:00Z","type":"turn_context","payload":{"model":"gpt-5.3-codex","effort":"xhigh"}}`,
		`{"timestamp":"2026-12-18T00:00:05Z","payload":{"info":{"last_token_usage":{"input_tokens":20000,"cached_input_tokens":16000,"output_tokens":240,"reasoning_output_tokens":120}}}}`,
	}, "\n")
	if err := os.WriteFile(filepath.Join(codexDir, "rollout-cx-eff.jsonl"), []byte(codexJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	cxRep := col.Collect(context.Background(), &sidecar.SessionSnapshot{
		ThreadID:  "th-cx-eff",
		Provider:  "codex",
		SessionID: "cx-eff",
		ModelID:   "gpt-5.3-codex",
	})
	if len(cxRep.Steps) != 1 || cxRep.Steps[0].DisplayModel != "GPT-5.3 Codex" || cxRep.Steps[0].Effort != "xhigh" {
		t.Fatalf("expected Codex step to resolve GPT-5.3 Codex + xhigh, got %+v", cxRep.Steps)
	}
}
