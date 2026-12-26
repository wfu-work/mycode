package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/wfu/mycode/sdk/plugin-go/plugintest"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

type memKV struct {
	mu   sync.Mutex
	data map[string][]byte
}

func (m *memKV) KVGet(_ context.Context, col, key string) ([]byte, int64, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.data[col+":"+key]
	if !ok {
		return nil, 0, false, nil
	}
	return append([]byte(nil), v...), 1, true, nil
}

func (m *memKV) KVPut(_ context.Context, col, key string, value []byte, _ *int64, _ int64) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.data == nil {
		m.data = make(map[string][]byte)
	}
	m.data[col+":"+key] = append([]byte(nil), value...)
	return 1, nil
}

type stubLiveReader struct {
	snap *sidecar.LiveSessionsSnapshot
}

func (s *stubLiveReader) ListLiveSessions(_ context.Context) (*sidecar.LiveSessionsSnapshot, error) {
	return s.snap, nil
}

func sampleRunningSnapshot() *sidecar.LiveSessionsSnapshot {
	return &sidecar.LiveSessionsSnapshot{
		ActiveThreadID:   "th-1",
		RunningThreads:   2,
		WaitingThreads:   1,
		RunningSubagents: 2,
		TotalSubagents:   3,
		Sessions: []sidecar.LiveSessionSummary{
			{
				ThreadID:        "th-1",
				RepoName:        "mycode",
				Title:           "Desktop Plugin Architecture Planning",
				IsActive:        true,
				Provider:        "antigravity",
				ModelLabel:      "Gemini 4",
				Status:          "running",
				ElapsedSec:      36,
				ActivityKind:    "command",
				ActivitySummary: "go test ./internal/ui/...",
				TokensPerSec:    23.7,
				ContextPct:      31,
				Subagents: []sidecar.LiveSubagentSummary{
					{ID: "sub-1", Index: 1, Label: "Codebase Researcher", Status: "running", Detail: "Inspecting pluginhost", ElapsedSec: 18},
					{ID: "sub-2", Index: 2, Label: "Visual QA", Status: "done", Meta: "3.2s"},
				},
			},
			{
				ThreadID:        "th-2",
				RepoName:        "mycode",
				Title:           "项目分析与评估",
				Status:          "running",
				ElapsedSec:      1809,
				ActivityKind:    "reasoning",
				ActivitySummary: "Repository analysis confirms zero-CGO pure Go...",
				TokensPerSec:    33.1,
				ContextPct:      12,
				Subagents: []sidecar.LiveSubagentSummary{
					{ID: "sub-3", Index: 1, Label: "Image Generator", Status: "running", Detail: "Generating icon assets", ElapsedSec: 45},
				},
			},
			{
				ThreadID:         "th-3",
				RepoName:         "mymail",
				Title:            "Release Verification",
				Status:           "waiting",
				PendingApprovals: 1,
				ElapsedSec:       125,
				ActivityKind:     "waiting_approval",
				ActivitySummary:  "Run git push origin main",
			},
			{
				ThreadID:        "th-4",
				RepoName:        "mycode",
				Title:           "Completed Cleanup",
				Status:          "ready",
				ElapsedSec:      14,
				ActivityKind:    "idle",
				ActivitySummary: "All checks passed.",
			},
		},
	}
}

func collectNodeTexts(n *sdui.UINode) string {
	if n == nil {
		return ""
	}
	var b strings.Builder
	for _, key := range []string{"label", "text", "title", "subtitle", "value", "caption"} {
		if v, ok := n.Props[key]; ok {
			switch tv := v.(type) {
			case string:
				b.WriteString(tv)
				b.WriteByte(' ')
			case map[string]any:
				for _, lv := range tv {
					if ls, ok := lv.(string); ok {
						b.WriteString(ls)
						b.WriteByte(' ')
					}
				}
			case sdui.LocalizedText:
				for _, ls := range tv {
					b.WriteString(ls)
					b.WriteByte(' ')
				}
			}
		}
	}
	for i := range n.Children {
		b.WriteString(collectNodeTexts(&n.Children[i]))
	}
	return b.String()
}

func TestLiveTasksPluginIdleRunningAndActions(t *testing.T) {
	plugintest.ValidateManifestFile(t, "manifest.json")

	reader := &stubLiveReader{snap: &sidecar.LiveSessionsSnapshot{}}
	h := plugintest.StartPipeHarness(t, pluginID, func(in io.Reader, out io.Writer) *sidecar.Server {
		return buildServer(in, out, reader)
	})

	// 1. Default idle mode shows soft "0 运行" capsule (not hidden).
	var slotResp sdui.UIResponse
	if err := h.Call("ui.render_view", sdui.ViewRequest{ViewID: "slot:topbar.right.actions", Kind: "slot", SlotID: sdui.SlotTopBarRightActions}, &slotResp); err != nil {
		t.Fatalf("render idle slot: %v", err)
	}
	if slotResp.Root == nil || !strings.Contains(collectNodeTexts(slotResp.Root), "0 运行") {
		t.Fatalf("expected soft idle label '0 运行', got %+v", slotResp.Root)
	}
	if hidden, _ := slotResp.Root.Props["hidden"].(bool); hidden {
		t.Fatalf("expected default idle capsule visible, got hidden=true")
	}

	// 2. Enabling hide_when_idle marks the idle capsule hidden.
	if err := h.Call("plugin.config_updated", map[string]any{"config": map[string]any{"hide_when_idle": true}}, nil); err != nil {
		t.Fatalf("config_updated hide_when_idle: %v", err)
	}
	slotResp = sdui.UIResponse{}
	if err := h.Call("ui.render_view", sdui.ViewRequest{ViewID: "slot:topbar.right.actions", Kind: "slot", SlotID: sdui.SlotTopBarRightActions}, &slotResp); err != nil {
		t.Fatalf("render hidden idle slot: %v", err)
	}
	if hidden, _ := slotResp.Root.Props["hidden"].(bool); !hidden {
		t.Fatalf("expected hidden=true when hide_when_idle=true, got %+v", slotResp.Root)
	}

	// 3. Switch to active running + waiting + subagents snapshot and run full UI compliance.
	reader.snap = sampleRunningSnapshot()
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "slot:topbar.right.actions", Kind: "slot", SlotID: sdui.SlotTopBarRightActions})
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: popoverViewID, Kind: "popover", Route: popoverViewID})
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "inspector:live_tasks_panel", Kind: "inspector", PanelID: "live_tasks_panel"})
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "page:monitor", Kind: "page", Route: "monitor"})

	slotResp = sdui.UIResponse{}
	if err := h.Call("ui.render_view", sdui.ViewRequest{ViewID: "slot:topbar.right.actions", Kind: "slot", SlotID: sdui.SlotTopBarRightActions}, &slotResp); err != nil {
		t.Fatalf("render running slot: %v", err)
	}
	txt := collectNodeTexts(slotResp.Root)
	if !strings.Contains(txt, "2 运行 · 2 子") {
		t.Fatalf("expected running+subagent capsule text, got %q", txt)
	}

	// 4. Clicking capsule opens the floating popover.
	var evResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{PluginID: pluginID, ViewID: "slot:topbar.right.actions", ActionID: "toggle_popover"}, &evResp); err != nil {
		t.Fatalf("toggle_popover: %v", err)
	}
	if evResp.OpenPopover == nil || evResp.OpenPopover.ViewID != popoverViewID {
		t.Fatalf("expected OpenPopover %q, got %+v", popoverViewID, evResp.OpenPopover)
	}

	// 5. Render popover: shows live sessions, expanded subagents, telemetry, and stop buttons.
	var popResp sdui.UIResponse
	if err := h.Call("ui.render_view", sdui.ViewRequest{ViewID: popoverViewID, Kind: "popover", Route: popoverViewID}, &popResp); err != nil {
		t.Fatalf("render popover: %v", err)
	}
	popTxt := collectNodeTexts(popResp.Root)
	for _, want := range []string{"Desktop Plugin Architecture Planning", "23.7 t/s · 31%", "Codebase Researcher", "子代理 1/2 ∨", "停止", "Release Verification"} {
		if !strings.Contains(popTxt, want) {
			t.Fatalf("expected %q in popover text, got %q", want, popTxt)
		}
	}
	// Completed session should be hidden in default "live" filter.
	if strings.Contains(popTxt, "Completed Cleanup") {
		t.Fatalf("expected completed session excluded from default live filter")
	}

	// 6. Collapse subagents for th-1 -> subagent detail disappears & pill switches to ›.
	evResp = sdui.UIResponse{}
	if err := h.Call("ui.handle_event", sdui.UIEvent{PluginID: pluginID, ViewID: popoverViewID, ActionID: "toggle_sub:th-1"}, &evResp); err != nil {
		t.Fatalf("toggle_sub: %v", err)
	}
	collapsedTxt := collectNodeTexts(evResp.Root)
	if strings.Contains(collapsedTxt, "Codebase Researcher") || !strings.Contains(collapsedTxt, "子代理 1/2 ›") {
		t.Fatalf("expected th-1 subagents collapsed, got %q", collapsedTxt)
	}

	// 7. Filter to "all" reveals completed session too.
	evResp = sdui.UIResponse{}
	if err := h.Call("ui.handle_event", sdui.UIEvent{PluginID: pluginID, ViewID: popoverViewID, ActionID: "filter:all"}, &evResp); err != nil {
		t.Fatalf("filter:all: %v", err)
	}
	if !strings.Contains(collectNodeTexts(evResp.Root), "Completed Cleanup") {
		t.Fatalf("expected completed session visible under filter:all")
	}

	// 8. Click open_thread -> returns OpenThreadID + ClosePopover.
	evResp = sdui.UIResponse{}
	if err := h.Call("ui.handle_event", sdui.UIEvent{PluginID: pluginID, ViewID: popoverViewID, ActionID: "open_thread:th-2"}, &evResp); err != nil {
		t.Fatalf("open_thread: %v", err)
	}
	if evResp.OpenThreadID != "th-2" || !evResp.ClosePopover {
		t.Fatalf("expected OpenThreadID=th-2 & ClosePopover=true, got %+v", evResp)
	}

	// 9. Click stop_thread -> returns StopThreadID + warning toast.
	evResp = sdui.UIResponse{}
	if err := h.Call("ui.handle_event", sdui.UIEvent{PluginID: pluginID, ViewID: popoverViewID, ActionID: "stop_thread:th-2"}, &evResp); err != nil {
		t.Fatalf("stop_thread: %v", err)
	}
	if evResp.StopThreadID != "th-2" || evResp.Toast == nil {
		t.Fatalf("expected StopThreadID=th-2 with toast, got %+v", evResp)
	}

	// 10. Full-screen monitor page renders KPIs & session cards.
	var pageResp sdui.UIResponse
	if err := h.Call("ui.render_view", sdui.ViewRequest{ViewID: "page:monitor", Kind: "page", Route: "monitor"}, &pageResp); err != nil {
		t.Fatalf("render monitor page: %v", err)
	}
	pageTxt := collectNodeTexts(pageResp.Root)
	if !strings.Contains(pageTxt, "运行中主会话") || !strings.Contains(pageTxt, "运行中子代理") {
		t.Fatalf("expected monitor page KPIs, got %q", pageTxt)
	}
}

func TestLiveTasksSettingsTabsAlertsSortingAndKVPersistence(t *testing.T) {
	plugintest.ValidateManifestFile(t, "manifest.json")

	snap := sampleRunningSnapshot()
	snap.Sessions[0].ContextPct = 86 // triggers 80% high-context alert!
	reader := &stubLiveReader{snap: snap}
	kv := &memKV{}

	h := plugintest.StartPipeHarness(t, pluginID, func(in io.Reader, out io.Writer) *sidecar.Server {
		return buildServerWithKV(in, out, reader, kv)
	})

	// 1. Render all 3 settings tabs and validate SDUI trees.
	for tabIdx := 0; tabIdx < 3; tabIdx++ {
		var resp sdui.UIResponse
		if err := h.Call("ui.handle_event", sdui.UIEvent{
			PluginID:   pluginID,
			ViewID:     "settings:live_tasks",
			ActionID:   "settings_switch_tab",
			FormValues: map[string]any{"lt_settings_tab": tabIdx},
		}, &resp); err != nil {
			t.Fatalf("settings_switch_tab %d: %v", tabIdx, err)
		}
		if err := sdui.ValidateTree(resp.Root); err != nil {
			t.Fatalf("settings tab %d invalid tree: %v", tabIdx, err)
		}
	}

	// Optional dump of all 3 settings tabs with rich running+waiting+alert snapshot for desktop Visual QA.
	if dumpDir := os.Getenv("MYCODE_DUMP_LIVE_TASKS_SETTINGS_DIR"); dumpDir != "" {
		_ = os.MkdirAll(dumpDir, 0o755)
		for tabIdx := 0; tabIdx < 3; tabIdx++ {
			var resp sdui.UIResponse
			if err := h.Call("ui.handle_event", sdui.UIEvent{
				PluginID:   pluginID,
				ViewID:     "settings:live_tasks",
				ActionID:   "settings_switch_tab",
				FormValues: map[string]any{"lt_settings_tab": tabIdx},
			}, &resp); err != nil {
				t.Fatalf("dump tab %d: %v", tabIdx, err)
			}
			b, _ := json.Marshal(resp)
			_ = os.WriteFile(filepath.Join(dumpDir, fmt.Sprintf("settings_tab%d.json", tabIdx)), b, 0o644)
		}
	}

	// 2. Save Tab 0 settings (idle_text, hide subagent count, pulse off, width=540, default filter=all).
	var evResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: pluginID,
		ViewID:   "settings:live_tasks",
		ActionID: "save_settings_capsule",
		FormValues: map[string]any{
			"lt_idle_mode_idx":  1, // idle_text
			"lt_show_sub_cnt":   false,
			"lt_show_wait_cnt":  true,
			"lt_pulse_running":  false,
			"lt_pop_width_idx":  2, // 540
			"lt_def_filter_idx": 2, // all
		},
	}, &evResp); err != nil {
		t.Fatalf("save_settings_capsule: %v", err)
	}
	if len(evResp.RefreshHost) == 0 || evResp.RefreshHost[0] != "topbar" {
		t.Fatalf("expected RefreshHost=[topbar], got %+v", evResp.RefreshHost)
	}

	// Verify capsule reflects no subagent count + dot_pulse=false + danger tone (waiting > 0 + highlight_waiting_red=true).
	var slotResp sdui.UIResponse
	if err := h.Call("ui.render_view", sdui.ViewRequest{ViewID: "slot:topbar.right.actions", Kind: "slot", SlotID: sdui.SlotTopBarRightActions}, &slotResp); err != nil {
		t.Fatalf("render topbar slot: %v", err)
	}
	slotTxt := collectNodeTexts(slotResp.Root)
	if strings.Contains(slotTxt, "子") || !strings.Contains(slotTxt, "2 运行 · 1 待审批") {
		t.Fatalf("expected subagent count hidden in capsule, got %q", slotTxt)
	}
	if pulse, _ := slotResp.Root.Props["dot_pulse"].(bool); pulse {
		t.Fatalf("expected dot_pulse=false when disabled, got %+v", slotResp.Root.Props)
	}
	if slotResp.Root.Tone != sdui.ToneDanger {
		t.Fatalf("expected danger tone with waiting>0 and highlight_waiting_red=true, got %q", slotResp.Root.Tone)
	}

	// Verify toggle_popover respects PopoverWidth=540.
	evResp = sdui.UIResponse{}
	if err := h.Call("ui.handle_event", sdui.UIEvent{PluginID: pluginID, ViewID: "slot:topbar.right.actions", ActionID: "toggle_popover"}, &evResp); err != nil {
		t.Fatalf("toggle_popover: %v", err)
	}
	if evResp.OpenPopover == nil || evResp.OpenPopover.Width != 540 {
		t.Fatalf("expected popover width=540, got %+v", evResp.OpenPopover)
	}

	// 3. Save Tab 1 settings (elapsed_desc sort, running_subs_only=true, show_stop=false, show_telemetry=false).
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: pluginID,
		ViewID:   "settings:live_tasks",
		ActionID: "save_settings_cards",
		FormValues: map[string]any{
			"lt_sort_order_idx":    1, // elapsed_desc
			"lt_recent_limit_idx":  2, // 12
			"lt_show_telemetry":    false,
			"lt_show_elapsed":      true,
			"lt_show_stop":         false,
			"lt_expand_subs":       true,
			"lt_running_subs_only": true,
		},
	}, &evResp); err != nil {
		t.Fatalf("save_settings_cards: %v", err)
	}

	var popResp sdui.UIResponse
	if err := h.Call("ui.render_view", sdui.ViewRequest{ViewID: popoverViewID, Kind: "popover", Route: popoverViewID}, &popResp); err != nil {
		t.Fatalf("render popover after card settings: %v", err)
	}
	popTxt := collectNodeTexts(popResp.Root)
	// th-2 (1809s) must appear BEFORE th-1 (36s), and must show slow alert badge "超时风险"!
	if strings.Index(popTxt, "项目分析与评估") > strings.Index(popTxt, "Desktop Plugin Architecture Planning") {
		t.Fatalf("expected elapsed_desc to sort th-2 before th-1, got %q", popTxt)
	}
	if !strings.Contains(popTxt, "超时风险") || !strings.Contains(popTxt, "上下文 86%") {
		t.Fatalf("expected slow-run and high-context alert badges in popover, got %q", popTxt)
	}
	// Completed subagent "Visual QA" must be hidden when running_subs_only=true; "停止" hidden in popover!
	if strings.Contains(popTxt, "Visual QA") || !strings.Contains(popTxt, "Codebase Researcher") {
		t.Fatalf("expected running_subs_only to hide finished subagent, got %q", popTxt)
	}
	if strings.Contains(popTxt, "停止") || strings.Contains(popTxt, "23.7 t/s") {
		t.Fatalf("expected stop button and t/s telemetry hidden on popover card, got %q", popTxt)
	}

	// Full-screen monitor page STILL keeps the Stop button even when popover quick-stop is disabled.
	var pageResp sdui.UIResponse
	if err := h.Call("ui.render_view", sdui.ViewRequest{ViewID: "page:monitor", Kind: "page", Route: "monitor"}, &pageResp); err != nil {
		t.Fatalf("render monitor page: %v", err)
	}
	if !strings.Contains(collectNodeTexts(pageResp.Root), "停止") {
		t.Fatalf("expected full-screen monitor page to retain Stop button")
	}

	// 4. Export config JSON & verify KV reload across restart.
	evResp = sdui.UIResponse{}
	if err := h.Call("ui.handle_event", sdui.UIEvent{PluginID: pluginID, ViewID: "settings:live_tasks", ActionID: "settings_export_config"}, &evResp); err != nil {
		t.Fatalf("settings_export_config: %v", err)
	}
	if !strings.Contains(evResp.CopyText, `"popover_width": 540`) {
		t.Fatalf("expected exported JSON to contain popover_width=540, got %s", evResp.CopyText)
	}

	// Restart sidecar backed by same KV -> settings must persist!
	reader.snap = &sidecar.LiveSessionsSnapshot{} // idle
	h2 := plugintest.StartPipeHarness(t, pluginID, func(in io.Reader, out io.Writer) *sidecar.Server {
		return buildServerWithKV(in, out, reader, kv)
	})
	slotResp = sdui.UIResponse{}
	if err := h2.Call("ui.render_view", sdui.ViewRequest{ViewID: "slot:topbar.right.actions", Kind: "slot", SlotID: sdui.SlotTopBarRightActions}, &slotResp); err != nil {
		t.Fatalf("render idle slot after restart: %v", err)
	}
	if !strings.Contains(collectNodeTexts(slotResp.Root), "空闲") {
		t.Fatalf("expected persisted idle_text='空闲' after restart, got %q", collectNodeTexts(slotResp.Root))
	}

	// 5. Reset defaults restores "0 运行".
	evResp = sdui.UIResponse{}
	if err := h2.Call("ui.handle_event", sdui.UIEvent{PluginID: pluginID, ViewID: "settings:live_tasks", ActionID: "settings_reset_defaults"}, &evResp); err != nil {
		t.Fatalf("settings_reset_defaults: %v", err)
	}
	slotResp = sdui.UIResponse{}
	if err := h2.Call("ui.render_view", sdui.ViewRequest{ViewID: "slot:topbar.right.actions", Kind: "slot", SlotID: sdui.SlotTopBarRightActions}, &slotResp); err != nil {
		t.Fatalf("render idle slot after reset: %v", err)
	}
	if !strings.Contains(collectNodeTexts(slotResp.Root), "0 运行") {
		t.Fatalf("expected default '0 运行' after reset, got %q", collectNodeTexts(slotResp.Root))
	}
}

func TestAttentionOnlyIncludesPendingTrackedSessions(t *testing.T) {
	all := []sidecar.LiveSessionSummary{
		{ThreadID: "ordinary", Status: "waiting", PendingApprovals: 1},
		{ThreadID: "done", ReviewState: "review"},
		{ThreadID: "busy", ReviewState: "tracked", Status: "running"},
		{ThreadID: "broken", ReviewState: "failed"},
		{ThreadID: "blocked", ReviewState: "waiting"},
	}
	snap := &sidecar.LiveSessionsSnapshot{Sessions: all}
	if zh, _, hidden := topBarCapsulePreviewText(snap, pluginConfig{IdleDisplayMode: "hide"}); hidden || zh != "3 待处理" {
		t.Fatal("pending reviews hidden when no agents running")
	}
	got := visibleSessions(all, "attention", pluginConfig{RecentFinishedLimit: 1})
	if len(got) != 3 || got[0].ThreadID != "blocked" || got[1].ThreadID != "broken" || got[2].ThreadID != "done" {
		t.Fatalf("attention order: %+v", got)
	}
}
