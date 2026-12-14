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

func collectListNodes(n *sdui.UINode) []sdui.UINode {
	if n == nil {
		return nil
	}
	var out []sdui.UINode
	if n.Kind == sdui.NodeListItem {
		out = append(out, *n)
	}
	for i := range n.Children {
		out = append(out, collectListNodes(&n.Children[i])...)
	}
	return out
}

func findNodeByID(n *sdui.UINode, id string) *sdui.UINode {
	if n == nil {
		return nil
	}
	if n.ID == id {
		return n
	}
	for i := range n.Children {
		if found := findNodeByID(&n.Children[i], id); found != nil {
			return found
		}
	}
	return nil
}

func findListItemByTitle(nodes []sdui.UINode, title string) *sdui.UINode {
	for i := range nodes {
		if t, _ := nodes[i].Props["title"].(string); t == title {
			return &nodes[i]
		}
	}
	return nil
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
				{Name: ".github", RelPath: ".github", IsDir: true},
				{Name: "pkg", RelPath: "pkg", IsDir: true},
				{Name: ".gitignore", RelPath: ".gitignore", IsDir: false, Size: 64},
				{Name: "README.md", RelPath: "README.md", IsDir: false, Size: 1200},
				{Name: "go.mod", RelPath: "go.mod", IsDir: false, Size: 240},
			},
			"/ws/mycode::pkg": {
				{Name: "hello.go", RelPath: "pkg/hello.go", IsDir: false, Size: 4096},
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
	if branch := findNodeByID(initial.Root, "fe-branch-badge"); branch == nil || branch.Props["label"] != "main" {
		t.Fatalf("expected branch badge 'main', got %+v", branch)
	}
	if searchIn := findNodeByID(initial.Root, "fe-filter-input"); searchIn == nil || searchIn.Props["variant"] != "search" {
		t.Fatalf("expected integrated search input variant, got %+v", searchIn)
	}
	if findNodeByID(initial.Root, "fe-filter-btn") != nil {
		t.Fatalf("expected legacy standalone filter button removed")
	}

	items := collectListNodes(initial.Root)
	pkgNode := findListItemByTitle(items, "pkg")
	if pkgNode == nil {
		t.Fatalf("expected root directory entry 'pkg', got %+v", items)
	}
	if pkgNode.Props["chevron"] != "right" || pkgNode.Props["icon"] != "folder" {
		t.Fatalf("expected folder chevron=right icon=folder, got %+v", pkgNode.Props)
	}
	if pkgNode.Props["dot_tone"] != string(sdui.ToneWarning) {
		t.Fatalf("expected ancestor dirty dot warning on pkg, got %+v", pkgNode.Props["dot_tone"])
	}
	readmeNode := findListItemByTitle(items, "README.md")
	if readmeNode == nil || readmeNode.Props["icon"] != "file_md" {
		t.Fatalf("expected README.md with file_md icon, got %+v", readmeNode)
	}

	// Recursive search finds nested pkg/hello.go even while pkg is still collapsed!
	var recSearch sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID:   "mycode-file-explorer",
		ViewID:     "inspector:files",
		ActionID:   "apply_filter",
		FormValues: map[string]any{"filter_query": "hello"},
	}, &recSearch); err != nil {
		t.Fatalf("recursive search: %v", err)
	}
	searchItems := collectListNodes(recSearch.Root)
	helloSearch := findListItemByTitle(searchItems, "hello.go")
	if helloSearch == nil || helloSearch.Props["subtitle"] != "pkg" || helloSearch.Props["icon"] != "file_go" {
		t.Fatalf("expected recursive search hit hello.go (subtitle=pkg, icon=file_go), got %+v", searchItems)
	}

	// Clear filter restores full tree.
	var clearResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-file-explorer",
		ViewID:   "inspector:files",
		ActionID: "clear_filter",
	}, &clearResp); err != nil {
		t.Fatalf("clear_filter: %v", err)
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
	expItems := collectListNodes(expResp.Root)
	pkgExp := findListItemByTitle(expItems, "pkg")
	helloExp := findListItemByTitle(expItems, "hello.go")
	if pkgExp == nil || pkgExp.Props["chevron"] != "down" || pkgExp.Props["icon"] != "folder_open" {
		t.Fatalf("expected expanded pkg folder, got %+v", pkgExp)
	}
	if helloExp == nil || helloExp.Props["meta"] != "M" || helloExp.Props["meta_badge"] != true {
		t.Fatalf("expected expanded hello.go with M git badge, got %+v", helloExp)
	}

	// Collapse all collapses pkg cleanly.
	var collapseResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-file-explorer",
		ViewID:   "inspector:files",
		ActionID: "collapse_all",
	}, &collapseResp); err != nil {
		t.Fatalf("collapse_all: %v", err)
	}
	if findListItemByTitle(collectListNodes(collapseResp.Root), "hello.go") != nil {
		t.Fatalf("expected hello.go hidden after collapse_all")
	}

	// Toggle hidden dotfiles hides .github and .gitignore.
	var hideResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-file-explorer",
		ViewID:   "inspector:files",
		ActionID: "toggle_hidden",
	}, &hideResp); err != nil {
		t.Fatalf("toggle_hidden: %v", err)
	}
	hideItems := collectListNodes(hideResp.Root)
	if findListItemByTitle(hideItems, ".github") != nil || findListItemByTitle(hideItems, ".gitignore") != nil {
		t.Fatalf("expected dotfiles hidden after toggle_hidden, got %+v", hideItems)
	}

	// Cycle sort twice: name -> type -> size (displays compact file sizes).
	var sortResp sdui.UIResponse
	for range 2 {
		if err := h.Call("ui.handle_event", sdui.UIEvent{
			PluginID: "mycode-file-explorer",
			ViewID:   "inspector:files",
			ActionID: "cycle_sort",
		}, &sortResp); err != nil {
			t.Fatalf("cycle_sort: %v", err)
		}
	}
	sizeItems := collectListNodes(sortResp.Root)
	readmeSized := findListItemByTitle(sizeItems, "README.md")
	if readmeSized == nil || readmeSized.Props["meta"] != "1.2K" {
		t.Fatalf("expected README.md size meta '1.2K' in size sort mode, got %+v", readmeSized)
	}

	// Open file emits OpenFilePreview pointing into active worktree and marks row selected.
	var openResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-file-explorer",
		ViewID:   "inspector:files",
		ActionID: "open_file:README.md",
	}, &openResp); err != nil {
		t.Fatalf("open_file: %v", err)
	}
	wantPath := filepath.Join("/ws/mycode", "README.md")
	if openResp.OpenFilePreview == nil || openResp.OpenFilePreview.Path != wantPath {
		t.Fatalf("expected OpenFilePreview %q, got %+v", wantPath, openResp.OpenFilePreview)
	}
	selReadme := findListItemByTitle(collectListNodes(openResp.Root), "README.md")
	if selReadme == nil || selReadme.Props["selected"] != true {
		t.Fatalf("expected opened README.md marked selected=true, got %+v", selReadme)
	}

	// Copy path emits CopyText.
	var copyResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-file-explorer",
		ViewID:   "inspector:files",
		ActionID: "copy_path:pkg/hello.go",
	}, &copyResp); err != nil {
		t.Fatalf("copy_path: %v", err)
	}
	if copyResp.CopyText != "pkg/hello.go" {
		t.Fatalf("expected CopyText pkg/hello.go, got %q", copyResp.CopyText)
	}

	// Quote file emits QuoteFile + bilingual toast.
	var quoteResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-file-explorer",
		ViewID:   "inspector:files",
		ActionID: "quote_file:pkg/hello.go",
	}, &quoteResp); err != nil {
		t.Fatalf("quote_file: %v", err)
	}
	if quoteResp.QuoteFile != "pkg/hello.go" || quoteResp.Toast == nil {
		t.Fatalf("expected QuoteFile pkg/hello.go with toast, got %+v", quoteResp)
	}
}
