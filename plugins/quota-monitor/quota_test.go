package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wfu/mycode/sdk/plugin-go/plugintest"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

func findNodeByID(root *sdui.UINode, id string) *sdui.UINode {
	if root == nil {
		return nil
	}
	if root.ID == id {
		return root
	}
	for i := range root.Children {
		if found := findNodeByID(&root.Children[i], id); found != nil {
			return found
		}
	}
	return nil
}

func TestQuotaMonitorManifestAndUICompliance(t *testing.T) {
	plugintest.ValidateManifestFile(t, "manifest.json")

	home := t.TempDir()
	_ = os.MkdirAll(filepath.Join(home, ".codex"), 0o755)
	_ = os.WriteFile(filepath.Join(home, ".codex", "auth.json"), []byte(`{"token":"ok"}`), 0o600)

	// Seed a Claude usage file so Overview chart, KPIs, and Models tab exercise real data.
	claudeFile := filepath.Join(home, ".claude", "projects", "demo", "session1.jsonl")
	_ = os.MkdirAll(filepath.Dir(claudeFile), 0o755)
	_ = os.WriteFile(claudeFile, []byte(`{"timestamp":"2026-12-13T16:00:00Z","message":{"id":"msg_q1","model":"claude-sonnet-4-5","usage":{"input_tokens":10000,"output_tokens":2000,"cache_read_input_tokens":50000,"cache_creation_input_tokens":1000}}}`+"\n"), 0o600)

	env := probeEnv{
		home: home,
		getenv: func(k string) string {
			if k == "ANTHROPIC_API_KEY" {
				return "test-key"
			}
			return ""
		},
		lookPath: func(bin string) (string, error) {
			if bin == "claude" || bin == "codex" {
				return "/usr/local/bin/" + bin, nil
			}
			return "", os.ErrNotExist
		},
	}

	h := plugintest.StartPipeHarness(t, "mycode-quota-monitor", func(in io.Reader, out io.Writer) *sidecar.Server {
		return buildServer(in, out, env)
	})

	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "slot:sidebar.footer.widgets", Kind: "slot", SlotID: sdui.SlotSidebarFooterWidgets})
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "inspector:quota_panel", Kind: "inspector", PanelID: "quota_panel"})
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "page:quota", Kind: "page", Route: "quota"})

	// 1. Refresh updates full root + toast
	var evResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-quota-monitor",
		ViewID:   "page:quota",
		ActionID: "refresh_quota",
	}, &evResp); err != nil {
		t.Fatalf("ui.handle_event refresh_quota: %v", err)
	}
	if evResp.Root == nil || evResp.Root.ID != "quota-page-root" || evResp.Toast == nil {
		t.Fatalf("unexpected refresh_quota response: %+v", evResp)
	}
	if findNodeByID(evResp.Root, "quota-daily-chart") == nil {
		t.Fatalf("expected Overview daily chart on default tab")
	}

	// 2. Switch to Tab 1 (Models & Ledger) + switch time range to All
	var tab1Resp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID:   "mycode-quota-monitor",
		ViewID:     "page:quota",
		ActionID:   "set_view_tab",
		FormValues: map[string]any{"view_tab": 1, "time_range": 3},
	}, &tab1Resp); err != nil {
		t.Fatalf("switch to models tab: %v", err)
	}
	if findNodeByID(tab1Resp.Root, "usage-model-table") == nil || findNodeByID(tab1Resp.Root, "usage-daily-table") == nil {
		t.Fatalf("expected model and daily ledger tables on Tab 1")
	}

	// 3. Switch to Tab 2 (Credentials & Diagnostics) and toggle only_installed
	var tab2Resp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID:   "mycode-quota-monitor",
		ViewID:     "page:quota",
		ActionID:   "toggle_only_installed",
		FormValues: map[string]any{"view_tab": 2, "only_installed": true},
	}, &tab2Resp); err != nil {
		t.Fatalf("switch to credentials tab: %v", err)
	}
	tbl := findNodeByID(tab2Resp.Root, "quota-table")
	if tbl == nil {
		t.Fatalf("expected quota-table on Tab 2")
	}
	if rows, ok := tbl.Props["rows"].([]any); !ok || len(rows) != 2 {
		t.Fatalf("expected 2 filtered installed/authed agents, got %d (%+v)", len(rows), tbl.Props["rows"])
	}

	// 4. Copy Markdown report
	var copyResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-quota-monitor",
		ViewID:   "page:quota",
		ActionID: "copy_report",
	}, &copyResp); err != nil {
		t.Fatalf("copy_report: %v", err)
	}
	if !strings.Contains(copyResp.CopyText, "MyCode Agent 配额与成本报表") || copyResp.Toast == nil {
		t.Fatalf("unexpected copy_report response: %+v", copyResp)
	}

	// 5. Open full page from Inspector
	var openResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-quota-monitor",
		ViewID:   "inspector:quota_panel",
		ActionID: "open_full_page",
	}, &openResp); err != nil {
		t.Fatalf("open_full_page: %v", err)
	}
	if openResp.OpenPluginTab == nil || openResp.OpenPluginTab.PluginID != "mycode-quota-monitor" || openResp.OpenPluginTab.Route != "quota" {
		t.Fatalf("unexpected open_full_page response: %+v", openResp)
	}

	// 6. Dynamic budget config update
	var cfgResp map[string]any
	if err := h.Call("plugin.config_updated", map[string]any{
		"config": map[string]any{"daily_budget_usd": 50, "monthly_budget_usd": 500, "alert_threshold_pct": 75, "scan_local_logs": true},
	}, &cfgResp); err != nil {
		t.Fatalf("plugin.config_updated: %v", err)
	}

	// 7. Settings tab SDUI view passes full compliance & renders KPI overview, budget guardrails, and open_usage_modal button.
	setResp := plugintest.RunUICompliance(t, h, sdui.ViewRequest{
		Kind:   "settings",
		ViewID: "settings:quota_settings",
	})
	if setResp == nil || setResp.Root == nil || findNodeByID(setResp.Root, "quota-set-open-modal") == nil || findNodeByID(setResp.Root, "quota-set-budget-card") == nil {
		t.Fatalf("expected quota settings hero & budget cards, got %+v", setResp)
	}

	// 8. open_usage_modal emits OpenModal="usage_quota" host action.
	var modalResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-quota-monitor",
		ViewID:   "settings:quota_settings",
		ActionID: "open_usage_modal",
	}, &modalResp); err != nil {
		t.Fatalf("open_usage_modal: %v", err)
	}
	if modalResp.OpenModal != "usage_quota" {
		t.Fatalf("expected OpenModal=usage_quota, got %q", modalResp.OpenModal)
	}

	// 9. Cold-start slot render returns immediately without blocking on full log scan.
	hCold := plugintest.StartPipeHarness(t, "mycode-quota-monitor-cold", func(in io.Reader, out io.Writer) *sidecar.Server {
		return buildServer(in, out, env)
	})
	var slotResp sdui.UIResponse
	if err := hCold.Call("ui.render_view", sdui.ViewRequest{
		ViewID: "slot:sidebar.footer.widgets",
		Kind:   "slot",
		SlotID: sdui.SlotSidebarFooterWidgets,
	}, &slotResp); err != nil {
		t.Fatalf("cold slot render_view: %v", err)
	}
	if slotResp.Root == nil || slotResp.Root.ID != "quota-footer-pill" {
		t.Fatalf("expected quota-footer-pill from cold slot render, got %+v", slotResp.Root)
	}
}
