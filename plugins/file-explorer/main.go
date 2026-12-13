package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

const (
	maxRenderedTreeItems = 260
	maxExpansionDepth    = 6
)

type workspaceReader interface {
	WorkspaceInfo(ctx context.Context) (*sidecar.WorkspaceSnapshot, error)
	ListWorkspaceDir(ctx context.Context, root, relDir string) ([]sidecar.WorkspaceDirEntry, error)
}

type treeNode struct {
	Name      string
	RelPath   string
	IsDir     bool
	Depth     int
	GitStatus string
}

type explorerState struct {
	mu          sync.Mutex
	lastRoot    string
	expanded    map[string]bool
	filterQuery string
	changedOnly bool
}

func newExplorerState() *explorerState {
	return &explorerState{
		expanded: make(map[string]bool),
	}
}

func (st *explorerState) resolveRoot(snap *sidecar.WorkspaceSnapshot) string {
	if snap == nil {
		return ""
	}
	if wt := strings.TrimSpace(snap.ActiveWorktreePath); wt != "" {
		return wt
	}
	for _, r := range snap.Repos {
		if p := strings.TrimSpace(r.Path); p != "" {
			return p
		}
	}
	return ""
}

func (st *explorerState) collectTree(ctx context.Context, rd workspaceReader) (rootDir string, nodes []treeNode, changedCount int, errMsg string) {
	if rd == nil {
		return "", nil, 0, "Workspace service unavailable."
	}
	snap, err := rd.WorkspaceInfo(ctx)
	if err != nil {
		return "", nil, 0, err.Error()
	}
	rootDir = st.resolveRoot(snap)
	if rootDir == "" {
		return "", nil, 0, ""
	}

	st.mu.Lock()
	if st.lastRoot != rootDir {
		st.lastRoot = rootDir
		st.expanded = make(map[string]bool)
		st.filterQuery = ""
		st.changedOnly = false
	}
	expandedSnap := make(map[string]bool, len(st.expanded))
	for k, v := range st.expanded {
		expandedSnap[k] = v
	}
	filterQ := strings.ToLower(strings.TrimSpace(st.filterQuery))
	changedOnly := st.changedOnly
	st.mu.Unlock()

	statuses := map[string]string{}
	if snap != nil && len(snap.ActiveChangedFiles) > 0 {
		for k, v := range snap.ActiveChangedFiles {
			statuses[path.Clean(strings.ReplaceAll(k, "\\", "/"))] = v
		}
	}
	changedCount = len(statuses)

	if changedOnly && changedCount > 0 {
		keys := make([]string, 0, len(statuses))
		for k := range statuses {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, rel := range keys {
			if len(nodes) >= maxRenderedTreeItems {
				break
			}
			if filterQ != "" && !strings.Contains(strings.ToLower(rel), filterQ) {
				continue
			}
			nodes = append(nodes, treeNode{
				Name:      rel,
				RelPath:   rel,
				IsDir:     false,
				Depth:     0,
				GitStatus: statuses[rel],
			})
		}
		return rootDir, nodes, changedCount, ""
	}

	var walk func(relDir string, depth int) error
	walk = func(relDir string, depth int) error {
		entries, listErr := rd.ListWorkspaceDir(ctx, rootDir, relDir)
		if listErr != nil {
			return listErr
		}
		for _, ent := range entries {
			if len(nodes) >= maxRenderedTreeItems {
				return nil
			}
			rel := path.Clean(strings.ReplaceAll(ent.RelPath, "\\", "/"))
			if filterQ == "" || strings.Contains(strings.ToLower(rel), filterQ) {
				nodes = append(nodes, treeNode{
					Name:      ent.Name,
					RelPath:   rel,
					IsDir:     ent.IsDir,
					Depth:     depth,
					GitStatus: statuses[rel],
				})
			}
			if ent.IsDir && expandedSnap[rel] && depth < maxExpansionDepth {
				_ = walk(rel, depth+1)
			}
		}
		return nil
	}

	if err := walk("", 0); err != nil {
		return rootDir, nil, changedCount, err.Error()
	}
	return rootDir, nodes, changedCount, ""
}

func statusTone(st string) sdui.Tone {
	switch st {
	case "A":
		return sdui.ToneSuccess
	case "D":
		return sdui.ToneDanger
	case "M":
		return sdui.ToneWarning
	default:
		return sdui.ToneNeutral
	}
}

func (st *explorerState) renderView(ctx context.Context, rd workspaceReader) *sdui.UIResponse {
	rootDir, nodes, changedCount, errMsg := st.collectTree(ctx, rd)

	st.mu.Lock()
	expandedSnap := make(map[string]bool, len(st.expanded))
	for k, v := range st.expanded {
		expandedSnap[k] = v
	}
	filterQuery := st.filterQuery
	changedOnly := st.changedOnly
	st.mu.Unlock()

	if rootDir == "" && errMsg == "" {
		root := sdui.Column("fe-root", 10,
			sdui.UINode{
				ID:   "fe-empty-ws",
				Kind: sdui.NodeEmptyState,
				Props: map[string]any{
					"title": sdui.LocalizedText{
						"en":      "No local workspace",
						"zh-Hans": "未绑定本地工作目录",
					},
					"subtitle": sdui.LocalizedText{
						"en":      "Open a repository or worktree session to browse files.",
						"zh-Hans": "在项目仓库或 Worktree 会话中即可浏览工作区文件。",
					},
				},
			},
		)
		return &sdui.UIResponse{Root: &root}
	}

	rootName := filepath.Base(rootDir)
	if rootName == "" || rootName == "." {
		rootName = rootDir
	}

	children := make([]sdui.UINode, 0, len(nodes)+6)

	// Header row: workspace basename + refresh button.
	children = append(children, sdui.Row("fe-hdr", 8, "between", "center",
		sdui.Row("fe-hdr-left", 6, "start", "center",
			sdui.Text("fe-root-name", rootName, 12, false),
			sdui.Badge("fe-node-count", fmt.Sprintf("%d", len(nodes)), sdui.ToneNeutral),
		),
		sdui.Button("fe-refresh-btn", "↻", "ghost", "refresh_files"),
	))

	// Filter input row (press Enter or click Filter; Clear resets query).
	filterInput := sdui.UINode{
		ID:       "fe-filter-input",
		Kind:     sdui.NodeInput,
		BindKey:  "filter_query",
		ActionID: "apply_filter",
		Props: map[string]any{
			"placeholder": sdui.LocalizedText{
				"en":      "Filter files (Enter)…",
				"zh-Hans": "筛选文件（回车应用）…",
			},
			"value": filterQuery,
		},
	}
	filterButtons := []sdui.UINode{
		sdui.Button("fe-filter-btn", "Filter", "secondary", "apply_filter"),
	}
	if strings.TrimSpace(filterQuery) != "" {
		filterButtons = append(filterButtons, sdui.Button("fe-clear-btn", "Clear", "ghost", "clear_filter"))
	}
	children = append(children, sdui.Column("fe-filter-box", 6,
		filterInput,
		sdui.Row("fe-filter-actions", 6, "start", "center", filterButtons...),
	))

	// Optional All / Changed toggle when the active thread has Git diffs.
	if changedCount > 0 {
		sel := 0
		if changedOnly {
			sel = 1
		}
		children = append(children, sdui.UINode{
			ID:       "fe-mode-seg",
			Kind:     sdui.NodeSegmented,
			BindKey:  "view_mode",
			ActionID: "toggle_mode",
			Props: map[string]any{
				"options": []string{
					"All",
					fmt.Sprintf("Changed (%d)", changedCount),
				},
				"selected": sel,
				"stretch":  true,
			},
		})
	}

	if errMsg != "" {
		children = append(children, sdui.Text("fe-err-text", errMsg, 12, true))
	} else if len(nodes) == 0 {
		children = append(children, sdui.Text("fe-no-matches", "No matching files", 12, true))
	} else {
		listChildren := make([]sdui.UINode, 0, len(nodes))
		for i, n := range nodes {
			id := fmt.Sprintf("fe-item-%d", i)
			if n.IsDir {
				prefix := "▸ "
				if expandedSnap[n.RelPath] {
					prefix = "▾ "
				}
				listChildren = append(listChildren, sdui.UINode{
					ID:       id,
					Kind:     sdui.NodeListItem,
					ActionID: "toggle_dir:" + n.RelPath,
					Props: map[string]any{
						"title":  prefix + n.Name,
						"dense":  true,
						"indent": float64(n.Depth * 14),
					},
				})
				continue
			}

			displayTitle := n.Name
			if filterQuery != "" {
				displayTitle = n.RelPath
			}
			indent := float64(n.Depth*14 + 10)
			if filterQuery != "" || changedOnly {
				indent = 4
			}
			listChildren = append(listChildren, sdui.UINode{
				ID:       id,
				Kind:     sdui.NodeListItem,
				ActionID: "open_file:" + n.RelPath,
				Tone:     statusTone(n.GitStatus),
				Props: map[string]any{
					"title":               displayTitle,
					"meta":                n.GitStatus,
					"dense":               true,
					"indent":              indent,
					"secondary_action_id": "quote_file:" + n.RelPath,
					"secondary_label":     "@",
				},
			})
		}
		children = append(children, sdui.Column("fe-tree-list", 1, listChildren...))
	}

	root := sdui.Column("fe-root", 8, children...)
	return &sdui.UIResponse{Root: &root}
}

func (st *explorerState) handleEvent(ctx context.Context, rd workspaceReader, ev sdui.UIEvent) *sdui.UIResponse {
	action := strings.TrimSpace(ev.ActionID)
	switch {
	case action == "refresh_files":
		return st.renderView(ctx, rd)

	case action == "apply_filter":
		q := ""
		if ev.FormValues != nil {
			if raw, ok := ev.FormValues["filter_query"]; ok {
				q = strings.TrimSpace(fmt.Sprint(raw))
			}
		}
		st.mu.Lock()
		st.filterQuery = q
		st.mu.Unlock()
		return st.renderView(ctx, rd)

	case action == "clear_filter":
		st.mu.Lock()
		st.filterQuery = ""
		st.mu.Unlock()
		return st.renderView(ctx, rd)

	case action == "toggle_mode":
		changedOnly := false
		if ev.FormValues != nil {
			switch v := ev.FormValues["view_mode"].(type) {
			case float64:
				changedOnly = int(v) == 1
			case int:
				changedOnly = v == 1
			}
		}
		st.mu.Lock()
		st.changedOnly = changedOnly
		st.mu.Unlock()
		return st.renderView(ctx, rd)

	case strings.HasPrefix(action, "toggle_dir:"):
		rel := strings.TrimPrefix(action, "toggle_dir:")
		if rel != "" {
			st.mu.Lock()
			st.expanded[rel] = !st.expanded[rel]
			st.mu.Unlock()
		}
		return st.renderView(ctx, rd)

	case strings.HasPrefix(action, "open_file:"):
		rel := strings.TrimPrefix(action, "open_file:")
		if rel == "" {
			return &sdui.UIResponse{}
		}
		st.mu.Lock()
		rootDir := st.lastRoot
		st.mu.Unlock()
		targetPath := rel
		if rootDir != "" {
			targetPath = filepath.Join(rootDir, filepath.FromSlash(rel))
		}
		return &sdui.UIResponse{
			OpenFilePreview: &sdui.FilePreviewTarget{Path: targetPath},
		}

	case strings.HasPrefix(action, "quote_file:"):
		rel := strings.TrimPrefix(action, "quote_file:")
		if rel == "" {
			return &sdui.UIResponse{}
		}
		return &sdui.UIResponse{
			QuoteFile: rel,
		}
	}
	return &sdui.UIResponse{}
}

func buildServer(in io.Reader, out io.Writer, readerOverride workspaceReader) *sidecar.Server {
	srv := sidecar.NewServer(in, out)
	var rd workspaceReader = srv.Host()
	if readerOverride != nil {
		rd = readerOverride
	}
	state := newExplorerState()

	srv.HandleUI(
		func(ctx context.Context, _ sdui.ViewRequest) (*sdui.UIResponse, error) {
			return state.renderView(ctx, rd), nil
		},
		func(ctx context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			return state.handleEvent(ctx, rd, ev), nil
		},
	)
	return srv
}

func main() {
	srv := buildServer(os.Stdin, os.Stdout, nil)
	_ = srv.Serve(context.Background())
}
