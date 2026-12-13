package main

import (
	"context"
	"io"
	"path/filepath"
	"testing"

	"github.com/wfu/mycode/sdk/plugin-go/plugintest"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

type stubReader struct {
	snap *sidecar.WorkspaceSnapshot
	dirs map[string][]sidecar.WorkspaceDirEntry
}

func (s *stubReader) WorkspaceInfo(_ context.Context) (*sidecar.WorkspaceSnapshot, error) {
	return s.snap, nil
}

func (s *stubReader) ListWorkspaceDir(_ context.Context, root, relDir string) ([]sidecar.WorkspaceDirEntry, error) {
	return s.dirs[root+"::"+relDir], nil
}

func collectTitles(n *sdui.UINode) []string {
	if n == nil {
		return nil
	}
	var out []string
	if title, ok := n.Props["title"].(string); ok && title != "" {
		out = append(out, title)
	}
	for i := range n.Children {
		out = append(out, collectTitles(&n.Children[i])...)
	}
	return out
}

func containsStr(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

func TestFileExplorerManifestTreeFilterAndActions(t *testing.T) {
	plugintest.ValidateManifestFile(t, "manifest.json")

	rd := &stubReader{
		snap: &sidecar.WorkspaceSnapshot{
			ActiveThreadID:     "th-1",
			ActiveWorktreePath: "/ws/mycode",
			ActiveChangedFiles: map[string]string{
				"pkg/hello.go": "M",
			},
			Repos: []sidecar.RepoSummary{
				{ID: "r1", Name: "mycode", Path: "/ws/mycode", BaseBranch: "main"},
			},
		},
		dirs: map[string][]sidecar.WorkspaceDirEntry{
			"/ws/mycode::": {
				{Name: "pkg", RelPath: "pkg", IsDir: true},
				{Name: "README.md", RelPath: "README.md", IsDir: false},
			},
			"/ws/mycode::pkg": {
				{Name: "hello.go", RelPath: "pkg/hello.go", IsDir: false},
			},
		},
	}

	h := plugintest.StartPipeHarness(t, "mycode-file-explorer", func(in io.Reader, out io.Writer) *sidecar.Server {
		return buildServer(in, out, rd)
	})

	initial := plugintest.RunUICompliance(t, h, sdui.ViewRequest{
		ViewID:  "inspector:files",
		Kind:    "inspector",
		PanelID: "files",
	})
	titles := collectTitles(initial.Root)
	if !containsStr(titles, "▸ pkg") || !containsStr(titles, "README.md") {
		t.Fatalf("expected root directory entries, got %v", titles)
	}

	// Expand pkg/ directory.
	var expResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-file-explorer",
		ViewID:   "inspector:files",
		ActionID: "toggle_dir:pkg",
	}, &expResp); err != nil {
		t.Fatalf("toggle_dir: %v", err)
	}
	expTitles := collectTitles(expResp.Root)
	if !containsStr(expTitles, "▾ pkg") || !containsStr(expTitles, "hello.go") {
		t.Fatalf("expected expanded pkg/hello.go, got %v", expTitles)
	}

	// Filter to "readme".
	var filterResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID:   "mycode-file-explorer",
		ViewID:     "inspector:files",
		ActionID:   "apply_filter",
		FormValues: map[string]any{"filter_query": "readme"},
	}, &filterResp); err != nil {
		t.Fatalf("apply_filter: %v", err)
	}
	fTitles := collectTitles(filterResp.Root)
	if !containsStr(fTitles, "README.md") || containsStr(fTitles, "hello.go") {
		t.Fatalf("expected filtered results containing only README.md, got %v", fTitles)
	}

	// Open file emits OpenFilePreview pointing into active worktree.
	var openResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-file-explorer",
		ViewID:   "inspector:files",
		ActionID: "open_file:pkg/hello.go",
	}, &openResp); err != nil {
		t.Fatalf("open_file: %v", err)
	}
	wantPath := filepath.Join("/ws/mycode", "pkg", "hello.go")
	if openResp.OpenFilePreview == nil || openResp.OpenFilePreview.Path != wantPath {
		t.Fatalf("expected OpenFilePreview %q, got %+v", wantPath, openResp.OpenFilePreview)
	}

	// Quote file emits QuoteFile.
	var quoteResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-file-explorer",
		ViewID:   "inspector:files",
		ActionID: "quote_file:pkg/hello.go",
	}, &quoteResp); err != nil {
		t.Fatalf("quote_file: %v", err)
	}
	if quoteResp.QuoteFile != "pkg/hello.go" {
		t.Fatalf("expected QuoteFile pkg/hello.go, got %q", quoteResp.QuoteFile)
	}
}
