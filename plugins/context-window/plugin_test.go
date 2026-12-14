package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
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

func sampleSnapshot() *sidecar.SessionSnapshot {
	return &sidecar.SessionSnapshot{
		ThreadID:       "th-1",
		Title:          "开发上下文窗口状态栏插件",
		Provider:       "antigravity",
		SessionID:      "sess-demo",
		ModelID:        "gemini-4-neon-xhigh",
		ModelLabel:     "Gemini 4 Neon",
		Status:         "running",
		ContextUsed:    153700,
		ContextWindow:  512000,
		RunningThreads: 2,
		Steps: []sidecar.SessionUsageStep{
			{Index: 1, Role: "user", TextBytes: 6000},
			{
				Index:          2,
				Role:           "assistant",
				Model:          "gemini-4-neon-xhigh",
				DurationMs:     12000,
				TTFTMs:         6100,
				TokensPerSec:   47.9,
				InputTokens:    4500,
				CachedTokens:   149200,
				ThinkingTokens: 133,
				OutputTokens:   217,
				TotalTokens:    154050,
				ContextUsed:    153700,
				ContextWindow:  512000,
				CostUSD:        0.041,
				TextBytes:      14000,
				ToolBytes:      28000,
				ToolCount:      5,
				MCPToolCount:   2,
				SubagentCount:  1,
				SubagentBytes:  4200,
			},
		},
		Subagents: []sidecar.SessionSubagentSummary{
			{ID: "sub-1", Label: "Codebase Researcher", Status: "done", OutputBytes: 4200, ContextUsed: 482800, ContextWindow: 512000},
		},
	}
}

func TestComplianceAndTopBarPopoverFlow(t *testing.T) {
	plugintest.ValidateManifestFile(t, "manifest.json")

	home := t.TempDir()
	reader := &stubSessionReader{snap: sampleSnapshot()}

	h := plugintest.StartPipeHarness(t, pluginID, func(in io.Reader, out io.Writer) *sidecar.Server {
		return buildServer(in, out, home, reader)
	})

	// 1. Compliance across top-bar slot, popover, inspector, and full page.
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{
		ViewID:    "slot:topbar.right.actions",
		Kind:      "slot",
		SlotID:    sdui.SlotTopBarRightActions,
		ContextID: "th-1",
	})
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{
		ViewID:    popoverViewID,
		Kind:      "popover",
		Route:     popoverViewID,
		ContextID: "th-1",
	})
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{
		ViewID:    "inspector:context_panel",
		Kind:      "inspector",
		PanelID:   "context_panel",
		ContextID: "th-1",
	})
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{
		ViewID:    "page:context",
		Kind:      "page",
		Route:     "context",
		ContextID: "th-1",
	})

	var slotResp sdui.UIResponse
	if err := h.Call("ui.render_view", sdui.ViewRequest{
		ViewID:    "slot:topbar.right.actions",
		Kind:      "slot",
		SlotID:    sdui.SlotTopBarRightActions,
		ContextID: "th-1",
	}, &slotResp); err != nil {
		t.Fatalf("render topbar slot failed: %v", err)
	}
	rawSlot, _ := json.Marshal(slotResp.Root)
	if !strings.Contains(string(rawSlot), "30%") || !strings.Contains(string(rawSlot), "toggle_popover") {
		t.Fatalf("expected topbar context capsule with 30%%, got: %s", string(rawSlot))
	}

	// 2. Clicking top-bar capsule returns OpenPopover targeting popover:context.
	var evResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID:  pluginID,
		ViewID:    "slot:topbar.right.actions",
		ActionID:  "toggle_popover",
		ContextID: "th-1",
	}, &evResp); err != nil {
		t.Fatalf("toggle_popover event failed: %v", err)
	}
	if evResp.OpenPopover == nil || evResp.OpenPopover.ViewID != popoverViewID {
		t.Fatalf("expected OpenPopover=%q, got %+v", popoverViewID, evResp.OpenPopover)
	}
	if evResp.OpenPopover.Width != 336 {
		t.Fatalf("expected compact popover width 336, got %d", evResp.OpenPopover.Width)
	}

	// 3. Rendering popover shows ONLY Context Window data (stacked_bar + subagent pills),
	// without redundant "调用明细" or "总汇总" tabs.
	var popResp sdui.UIResponse
	if err := h.Call("ui.render_view", sdui.ViewRequest{
		ViewID:    popoverViewID,
		Kind:      "popover",
		Route:     popoverViewID,
		ContextID: "th-1",
	}, &popResp); err != nil {
		t.Fatalf("render popover failed: %v", err)
	}
	rawPop, _ := json.Marshal(popResp.Root)
	for _, want := range []string{"stacked_bar", "上下文窗口", "模型回复", "工具结果", "子1 94.3%", "cw-refresh-btn"} {
		if !strings.Contains(string(rawPop), want) {
			t.Fatalf("expected popover context view to contain %q, got: %s", want, string(rawPop))
		}
	}
	for _, forbidden := range []string{"cw-tab-seg", "调用明细", "总汇总", "cw-steps-table", "cw-top-strip", "cw-provider-badge"} {
		if strings.Contains(string(rawPop), forbidden) {
			t.Fatalf("expected popover context view NOT to contain %q, got: %s", forbidden, string(rawPop))
		}
	}

	// 4. Selecting subagent pill switches context breakdown to subagent 1.
	var subEvResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID:  pluginID,
		ViewID:    popoverViewID,
		ActionID:  "select_agent:sub-1",
		ContextID: "th-1",
	}, &subEvResp); err != nil {
		t.Fatalf("select_agent event failed: %v", err)
	}
	if err := sdui.ValidateTree(subEvResp.Root); err != nil {
		t.Fatalf("invalid subagent tree: %v", err)
	}
	rawSub, _ := json.Marshal(subEvResp.Root)
	if !strings.Contains(string(rawSub), "94.3%") {
		t.Fatalf("expected subagent 1 context view to show 94.3%%, got: %s", string(rawSub))
	}

	// 5. Refreshing popover returns updated context window tree and success toast.
	var refEvResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID:  pluginID,
		ViewID:    popoverViewID,
		ActionID:  "refresh",
		ContextID: "th-1",
	}, &refEvResp); err != nil {
		t.Fatalf("refresh event failed: %v", err)
	}
	if err := sdui.ValidateTree(refEvResp.Root); err != nil {
		t.Fatalf("invalid refresh tree: %v", err)
	}
	if refEvResp.Toast == nil || !strings.Contains(refEvResp.Toast.Text, "上下文窗口") {
		t.Fatalf("expected context window refresh toast, got: %+v", refEvResp.Toast)
	}
}

func TestAnalyzerAntigravityNativeTokenBreakdownAndSubagents(t *testing.T) {
	home := t.TempDir()
	logDir := filepath.Join(home, ".gemini", "antigravity-cli", "brain", "ag-main", ".system_generated", "logs")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		t.Fatal(err)
	}
	subDir := filepath.Join(home, ".gemini", "antigravity-cli", "brain", "ag-sub-1", ".system_generated", "logs")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}

	mainTranscript := strings.Join([]string{
		`{"model":"gemini-4-neon-xhigh","tokensPerSec":52.4,"ttftMs":17400,"usageMetadata":{"promptTokenCount":507000,"candidatesTokenCount":217,"thoughtsTokenCount":133,"cachedContentTokenCount":492000,"contextWindow":512000},"chatStartMetadata":{"contextWindowMetadata":{"tokenBreakdown":{"groups":[{"type":"TOKEN_TYPE_SYSTEM_PROMPT","tokens":8200,"children":[{"name":"core_identity","tokens":8200}]},{"type":"TOKEN_TYPE_TOOLS","tokens":17400,"children":[{"name":"read_file","tokens":10600},{"name":"mcp_github_search","tokens":6800}]},{"type":"TOKEN_TYPE_SKILLS","tokens":5700,"children":[{"name":"plugin","tokens":5700}]},{"type":"TOKEN_TYPE_USER_RULES","tokens":2500,"children":[{"name":"AGENTS.md","tokens":2500}]},{"type":"TOKEN_TYPE_CHAT_MESSAGES","tokens":473200,"children":[{"name":"1: PLANNER_RESPONSE","tokens":236200},{"name":"2: VIEW_FILE","tokens":198500},{"name":"3: SYSTEM_MESSAGE","tokens":17600},{"name":"4: CHECKPOINT","tokens":16700},{"name":"5: USER_INPUT","tokens":4200}]}]}}}}`,
		`{"tool":"invoke_subagent","result":{"conversationId":"ag-sub-1"}}`,
	}, "\n")
	if err := os.WriteFile(filepath.Join(logDir, "transcript.jsonl"), []byte(mainTranscript), 0o644); err != nil {
		t.Fatal(err)
	}
	subTranscript := `{"usageMetadata":{"promptTokenCount":482800,"contextWindow":512000},"role":"assistant","text":"subagent work"}`
	if err := os.WriteFile(filepath.Join(subDir, "transcript.jsonl"), []byte(subTranscript), 0o644); err != nil {
		t.Fatal(err)
	}

	an := newSessionAnalyzer(home)
	rep := an.Analyze(&sidecar.SessionSnapshot{
		ThreadID:      "th-ag",
		Title:         "AG Session",
		Provider:      "antigravity",
		SessionID:     "ag-main",
		ModelID:       "gemini-4-neon-xhigh",
		ContextUsed:   507000,
		ContextWindow: 512000,
	})
	if len(rep.Agents) < 2 {
		t.Fatalf("expected main + child subagent, got %d agents", len(rep.Agents))
	}
	mainAg := rep.Agents[0]
	if mainAg.UsedTokens != 507000 || mainAg.LimitTokens != 512000 {
		t.Fatalf("unexpected main context: %d/%d", mainAg.UsedTokens, mainAg.LimitTokens)
	}
	byKey := make(map[BucketKey]ContextBucket)
	for _, b := range mainAg.Buckets {
		byKey[b.Key] = b
	}
	if byKey[BucketAssistant].Tokens != 236200 || byKey[BucketToolResults].Tokens != 198500 || byKey[BucketMCPTools].Tokens != 6800 || byKey[BucketSkills].Tokens != 5700 {
		t.Fatalf("unexpected exact Antigravity buckets: %+v", byKey)
	}
	if len(byKey[BucketSkills].Details) == 0 {
		t.Fatalf("expected skill hover details populated")
	}
	if len(rep.Steps) != 1 || rep.Steps[0].TokensPerSec != 52.4 || rep.Steps[0].TTFTMs != 17400 {
		t.Fatalf("unexpected parsed step: %+v", rep.Steps)
	}
}

func TestAnalyzerClaudeAndCodexLogs(t *testing.T) {
	home := t.TempDir()
	claudeDir := filepath.Join(home, ".claude", "projects", "demo")
	if err := os.MkdirAll(claudeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	claudeJSONL := strings.Join([]string{
		`{"timestamp":"2026-12-14T00:00:00Z","message":{"role":"user","content":"Analyze repo"}}`,
		`{"timestamp":"2026-12-14T00:00:04Z","requestId":"r1","message":{"id":"m1","role":"assistant","model":"claude-sonnet-4","content":[{"type":"text","text":"Looking into files"}],"usage":{"input_tokens":2000,"cache_read_input_tokens":48000,"cache_creation_input_tokens":5000,"output_tokens":400}}}`,
	}, "\n")
	if err := os.WriteFile(filepath.Join(claudeDir, "claude-s1.jsonl"), []byte(claudeJSONL), 0o644); err != nil {
		t.Fatal(err)
	}

	an := newSessionAnalyzer(home)
	rep := an.Analyze(&sidecar.SessionSnapshot{
		ThreadID:  "th-cl",
		Provider:  "claude",
		SessionID: "claude-s1",
		ModelID:   "claude-sonnet-4",
	})
	if !rep.HasSession || len(rep.Steps) != 1 {
		t.Fatalf("expected 1 claude step, got %+v", rep.Steps)
	}
	if rep.Steps[0].ContextUsed != 55000 || rep.Steps[0].CachedTokens != 48000 {
		t.Fatalf("unexpected claude step usage: %+v", rep.Steps[0])
	}

	codexDir := filepath.Join(home, ".codex", "sessions", "2026")
	if err := os.MkdirAll(codexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	codexJSONL := `{"timestamp":"2026-12-14T00:01:00Z","payload":{"type":"token_count","model":"gpt-5.3-codex","info":{"model_context_window":272000,"last_token_usage":{"input_tokens":90000,"cached_input_tokens":81000,"output_tokens":500,"reasoning_output_tokens":200}}}}`
	if err := os.WriteFile(filepath.Join(codexDir, "rollout-codex-s1.jsonl"), []byte(codexJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	repCx := an.Analyze(&sidecar.SessionSnapshot{
		ThreadID:  "th-cx",
		Provider:  "codex",
		SessionID: "codex-s1",
		ModelID:   "gpt-5.3-codex",
	})
	if len(repCx.Steps) != 1 || repCx.Agents[0].LimitTokens != 272000 || repCx.Steps[0].ThinkingTokens != 200 {
		t.Fatalf("unexpected codex report: steps=%+v agents=%+v", repCx.Steps, repCx.Agents)
	}
}
