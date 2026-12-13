package main

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/wfu/mycode/sdk/plugin-go/plugintest"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

func TestQuotaMonitorManifestAndUICompliance(t *testing.T) {
	plugintest.ValidateManifestFile(t, "manifest.json")

	home := t.TempDir()
	_ = os.MkdirAll(filepath.Join(home, ".codex"), 0o755)
	_ = os.WriteFile(filepath.Join(home, ".codex", "auth.json"), []byte(`{"token":"ok"}`), 0o600)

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

	var evResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-quota-monitor",
		ViewID:   "page:quota",
		ActionID: "refresh_quota",
	}, &evResp); err != nil {
		t.Fatalf("ui.handle_event refresh_quota: %v", err)
	}
	if len(evResp.Deltas) != 1 || evResp.Deltas[0].TargetNodeID != "quota-table" || evResp.Toast == nil {
		t.Fatalf("unexpected refresh_quota response: %+v", evResp)
	}
}
