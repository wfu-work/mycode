package main

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/wfu/mycode/sdk/plugin-go/plugintest"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

type stubReader struct {
	snap  *sidecar.WorkspaceSnapshot
	files map[string][]byte
}

func (s *stubReader) WorkspaceInfo(_ context.Context) (*sidecar.WorkspaceSnapshot, error) {
	return s.snap, nil
}

func (s *stubReader) ReadWorkspaceFile(_ context.Context, root, relPath string, _ int64) ([]byte, error) {
	if data, ok := s.files[root+"/"+relPath]; ok {
		return data, nil
	}
	return nil, os.ErrNotExist
}

func TestWorkspaceInsightsManifestAndCompliance(t *testing.T) {
	plugintest.ValidateManifestFile(t, "manifest.json")

	rd := &stubReader{
		snap: &sidecar.WorkspaceSnapshot{
			ActiveThreadID: "th-42",
			Repos: []sidecar.RepoSummary{
				{ID: "r1", Name: "mycode", Path: "/ws/mycode", BaseBranch: "main"},
				{ID: "r2", Name: "notes", Path: "/ws/notes", NonGit: true},
			},
		},
		files: map[string][]byte{
			"/ws/mycode/go.mod":   []byte("module mycode"),
			"/ws/mycode/Makefile": []byte("all:"),
		},
	}

	h := plugintest.StartPipeHarness(t, "mycode-workspace-insights", func(in io.Reader, out io.Writer) *sidecar.Server {
		return buildServer(in, out, rd)
	})

	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "slot:sidebar.footer.widgets", Kind: "slot", SlotID: sdui.SlotSidebarFooterWidgets})
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "inspector:insights_panel", Kind: "inspector", PanelID: "insights_panel"})
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "page:insights", Kind: "page", Route: "insights"})

	var evResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-workspace-insights",
		ViewID:   "page:insights",
		ActionID: "refresh_insights",
	}, &evResp); err != nil {
		t.Fatalf("refresh_insights: %v", err)
	}
	if len(evResp.Deltas) != 1 || evResp.Deltas[0].TargetNodeID != "insights-repo-table" {
		t.Fatalf("unexpected refresh deltas: %+v", evResp.Deltas)
	}
	if evResp.Toast == nil || !strings.Contains(evResp.Toast.Text, "2 projects") {
		t.Fatalf("unexpected refresh toast: %+v", evResp.Toast)
	}
}
