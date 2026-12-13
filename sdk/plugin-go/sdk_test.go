package plugingosdk_test

import (
	"context"
	"encoding/json"
	"io"
	"testing"

	"github.com/wfu/mycode/sdk/plugin-go/agentkit"
	"github.com/wfu/mycode/sdk/plugin-go/plugintest"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

type demoAgent struct {
	agentkit.BaseAgent
}

func (d *demoAgent) Run(_ context.Context, req agentkit.RunRequest, emit func(agentkit.Event), _ func(*agentkit.RunControl)) error {
	emit(agentkit.Event{Kind: "session", SessionID: "sess-demo"})
	emit(agentkit.Event{Kind: "text", Text: "Echo: " + req.Prompt})
	emit(agentkit.Event{Kind: "done"})
	return nil
}

func TestSDUIBuildersAndGuardrails(t *testing.T) {
	tree := sdui.Column("root", 10,
		sdui.Row("hdr", 8, "between", "center",
			sdui.Text("title", "Dashboard", 14, false),
			sdui.StatusPill("status", "Healthy", sdui.ToneSuccess),
		),
		sdui.Card("card", "Metrics", "Live",
			sdui.KpiMetric("kpi", "Usage", "42%", "5h window", sdui.ToneAccent),
			sdui.Progress("prog", "Tokens", 42, sdui.ToneSuccess),
		),
	)
	if err := sdui.ValidateTree(&tree); err != nil {
		t.Fatalf("expected valid tree: %v", err)
	}

	bad := sdui.Text("security:approval_gate", "spoof", 12, false)
	if err := sdui.ValidateTree(&bad); err == nil {
		t.Fatal("expected protected surface node to be rejected")
	}
	if err := sdui.ValidatePatch(sdui.UIPatch{ID: "p1", Target: "security:plugin_permission_review", Op: sdui.PatchHideItem}); err == nil {
		t.Fatal("expected protected surface patch to be rejected")
	}
}

func TestSidecarAgentAndUICompliance(t *testing.T) {
	h := plugintest.StartPipeHarness(t, "sdk-demo", func(in io.Reader, out io.Writer) *sidecar.Server {
		srv := sidecar.NewServer(in, out)
		agentkit.MountAgent(srv, &demoAgent{
			BaseAgent: agentkit.BaseAgent{
				Desc: agentkit.Descriptor{ProviderID: "demo", DisplayName: "Demo Agent", Binary: "demo-cli"},
			},
		})
		srv.HandleUI(func(_ context.Context, req sdui.ViewRequest) (*sdui.UIResponse, error) {
			root := sdui.Card("demo-card", "Demo", req.ViewID, sdui.Badge("b1", "SDK", sdui.ToneAccent))
			return &sdui.UIResponse{Root: &root}, nil
		}, nil)
		return srv
	})

	desc := plugintest.RunAgentCompliance(t, h)
	if desc.ProviderID != "demo" {
		t.Fatalf("unexpected provider: %+v", desc)
	}

	frames, err := h.CallStream("agent.run_start", map[string]any{
		"run_id":   "r1",
		"provider": "demo",
		"prompt":   "hello sdk",
	})
	if err != nil {
		t.Fatalf("agent.run_start: %v", err)
	}
	if len(frames) != 3 {
		t.Fatalf("expected 3 agent.event frames, got %d", len(frames))
	}
	var txtEv agentkit.Event
	if err := json.Unmarshal(frames[1], &txtEv); err != nil || txtEv.Text != "Echo: hello sdk" {
		t.Fatalf("unexpected text frame: %s (%v)", string(frames[1]), err)
	}

	resp := plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "page:demo", Kind: "page", Route: "demo"})
	if resp.Root == nil || resp.Root.ID != "demo-card" {
		t.Fatalf("unexpected UI response: %+v", resp)
	}
}
