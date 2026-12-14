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
	maxSearchDepth       = 6
	maxSearchDirs        = 140
	maxExpandTopDirs     = 16
)

const (
	sortByName = "name"
	sortByType = "type"
	sortBySize = "size"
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
	Size      int64
	GitStatus string
	DirtyTone sdui.Tone
}

type treeSnapshot struct {
	RootDir       string
	Branch        string
	Nodes         []treeNode
	ChangedCount  int
	ChangedAdded  int
	ChangedMod    int
	ChangedDel    int
	DirCount      int
	FileCount     int
	HiddenSkipped int
	Truncated     bool
	ErrMsg        string
}

type explorerState struct {
	mu          sync.Mutex
	lastRoot    string
	expanded    map[string]bool
	filterQuery string
	filterRev   int
	changedOnly bool
	showHidden  bool
	sortMode    string
	selectedRel string
}

func newExplorerState() *explorerState {
	return &explorerState{
		expanded:   make(map[string]bool),
		showHidden: true,
		sortMode:   sortByName,
	}
}

func (st *explorerState) resolveRootAndBranch(snap *sidecar.WorkspaceSnapshot) (rootDir, branch string) {
	if snap == nil {
		return "", ""
	}
	if wt := strings.TrimSpace(snap.ActiveWorktreePath); wt != "" {
		rootDir = wt
	} else {
		for _, r := range snap.Repos {
			if p := strings.TrimSpace(r.Path); p != "" {
				rootDir = p
				break
			}
		}
	}
	if rootDir == "" {
		return "", ""
	}
	cleanRoot := filepath.Clean(rootDir)
	for _, r := range snap.Repos {
		rp := strings.TrimSpace(r.Path)
		if rp == "" || r.NonGit {
			continue
		}
		cleanRepo := filepath.Clean(rp)
		if cleanRoot == cleanRepo || strings.HasPrefix(cleanRoot, cleanRepo+string(filepath.Separator)) {
			branch = strings.TrimSpace(r.BaseBranch)
			break
		}
	}
	return rootDir, branch
}

func normalizeGitStatus(raw string) string {
	s := strings.ToUpper(strings.TrimSpace(raw))
	switch s {
	case "A", "ADDED", "NEW":
		return "A"
	case "D", "DELETED", "REMOVED":
		return "D"
	case "M", "MODIFIED":
		return "M"
	case "R", "RENAMED":
		return "R"
	case "?", "??", "UNTRACKED":
		return "?"
	default:
		if len(s) > 2 {
			return s[:1]
		}
		return s
	}
}

func statusTone(st string) sdui.Tone {
	switch normalizeGitStatus(st) {
	case "A", "?":
		return sdui.ToneSuccess
	case "D":
		return sdui.ToneDanger
	case "M", "R":
		return sdui.ToneWarning
	default:
		return sdui.ToneNeutral
	}
}

func dirtyTonePriority(t sdui.Tone) int {
	switch t {
	case sdui.ToneDanger:
		return 3
	case sdui.ToneWarning:
		return 2
	case sdui.ToneSuccess:
		return 1
	default:
		return 0
	}
}

func buildAncestorDirtyTones(statuses map[string]string) map[string]sdui.Tone {
	out := make(map[string]sdui.Tone)
	for rel, st := range statuses {
		tone := statusTone(st)
		if tone == sdui.ToneNeutral {
			continue
		}
		dir := path.Dir(rel)
		for dir != "" && dir != "." && dir != "/" {
			if dirtyTonePriority(tone) > dirtyTonePriority(out[dir]) {
				out[dir] = tone
			}
			next := path.Dir(dir)
			if next == dir {
				break
			}
			dir = next
		}
	}
	return out
}

func sortEntries(entries []sidecar.WorkspaceDirEntry, mode string) []sidecar.WorkspaceDirEntry {
	out := make([]sidecar.WorkspaceDirEntry, len(entries))
	copy(out, entries)
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.IsDir != b.IsDir {
			return a.IsDir
		}
		if !a.IsDir {
			switch mode {
			case sortBySize:
				if a.Size != b.Size {
					return a.Size > b.Size
				}
			case sortByType:
				ea := strings.ToLower(path.Ext(a.Name))
				eb := strings.ToLower(path.Ext(b.Name))
				if ea != eb {
					if ea == "" {
						return false
					}
					if eb == "" {
						return true
					}
					return ea < eb
				}
			}
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
	return out
}

func matchesTokens(relLower string, tokens []string) bool {
	for _, tok := range tokens {
		if !strings.Contains(relLower, tok) {
			return false
		}
	}
	return true
}

func (st *explorerState) collectTree(ctx context.Context, rd workspaceReader) treeSnapshot {
	var res treeSnapshot
	if rd == nil {
		res.ErrMsg = "Workspace service unavailable."
		return res
	}
	snap, err := rd.WorkspaceInfo(ctx)
	if err != nil {
		res.ErrMsg = err.Error()
		return res
	}
	res.RootDir, res.Branch = st.resolveRootAndBranch(snap)
	if res.RootDir == "" {
		return res
	}

	st.mu.Lock()
	if st.lastRoot != res.RootDir {
		st.lastRoot = res.RootDir
		st.expanded = make(map[string]bool)
		st.filterQuery = ""
		st.filterRev++
		st.changedOnly = false
		st.selectedRel = ""
	}
	expandedSnap := make(map[string]bool, len(st.expanded))
	for k, v := range st.expanded {
		expandedSnap[k] = v
	}
	rawQuery := strings.TrimSpace(st.filterQuery)
	changedOnly := st.changedOnly
	showHidden := st.showHidden
	sortMode := st.sortMode
	st.mu.Unlock()

	statuses := map[string]string{}
	if snap != nil && len(snap.ActiveChangedFiles) > 0 {
		for k, v := range snap.ActiveChangedFiles {
			clean := path.Clean(strings.ReplaceAll(k, "\\", "/"))
			norm := normalizeGitStatus(v)
			statuses[clean] = norm
			switch norm {
			case "A", "?":
				res.ChangedAdded++
			case "D":
				res.ChangedDel++
			default:
				res.ChangedMod++
			}
		}
	}
	res.ChangedCount = len(statuses)
	dirDirty := buildAncestorDirtyTones(statuses)

	tokens := strings.Fields(strings.ToLower(rawQuery))
	queryHasDot := strings.Contains(rawQuery, ".")

	// Mode 1: Changed files flat list (sorted by path, optional token filter).
	if changedOnly && res.ChangedCount > 0 {
		keys := make([]string, 0, len(statuses))
		for k := range statuses {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, rel := range keys {
			if len(res.Nodes) >= maxRenderedTreeItems {
				res.Truncated = true
				break
			}
			if len(tokens) > 0 && !matchesTokens(strings.ToLower(rel), tokens) {
				continue
			}
			res.Nodes = append(res.Nodes, treeNode{
				Name:      path.Base(rel),
				RelPath:   rel,
				IsDir:     false,
				Depth:     0,
				GitStatus: statuses[rel],
			})
			res.FileCount++
		}
		return res
	}

	// Mode 2: Recursive bounded search when a filter query is active.
	if len(tokens) > 0 {
		visitedDirs := 0
		var searchWalk func(relDir string, depth int)
		searchWalk = func(relDir string, depth int) {
			if visitedDirs >= maxSearchDirs || len(res.Nodes) >= maxRenderedTreeItems {
				res.Truncated = true
				return
			}
			visitedDirs++
			entries, listErr := rd.ListWorkspaceDir(ctx, res.RootDir, relDir)
			if listErr != nil {
				return
			}
			for _, ent := range sortEntries(entries, sortMode) {
				if len(res.Nodes) >= maxRenderedTreeItems {
					res.Truncated = true
					return
				}
				isDot := strings.HasPrefix(ent.Name, ".")
				if isDot && !showHidden && !queryHasDot {
					res.HiddenSkipped++
					continue
				}
				rel := path.Clean(strings.ReplaceAll(ent.RelPath, "\\", "/"))
				if matchesTokens(strings.ToLower(rel), tokens) {
					res.Nodes = append(res.Nodes, treeNode{
						Name:      ent.Name,
						RelPath:   rel,
						IsDir:     ent.IsDir,
						Depth:     0,
						Size:      ent.Size,
						GitStatus: statuses[rel],
						DirtyTone: dirDirty[rel],
					})
					if ent.IsDir {
						res.DirCount++
					} else {
						res.FileCount++
					}
				}
				if ent.IsDir && depth < maxSearchDepth {
					searchWalk(rel, depth+1)
				}
			}
		}
		searchWalk("", 0)

		// Rank basename matches ahead of deep path-only matches.
		firstTok := tokens[0]
		sort.SliceStable(res.Nodes, func(i, j int) bool {
			ai := strings.Contains(strings.ToLower(res.Nodes[i].Name), firstTok)
			aj := strings.Contains(strings.ToLower(res.Nodes[j].Name), firstTok)
			if ai != aj {
				return ai
			}
			if res.Nodes[i].IsDir != res.Nodes[j].IsDir {
				return !res.Nodes[i].IsDir
			}
			return strings.ToLower(res.Nodes[i].RelPath) < strings.ToLower(res.Nodes[j].RelPath)
		})
		return res
	}

	// Mode 3: Hierarchical lazy directory tree.
	var walk func(relDir string, depth int) error
	walk = func(relDir string, depth int) error {
		entries, listErr := rd.ListWorkspaceDir(ctx, res.RootDir, relDir)
		if listErr != nil {
			return listErr
		}
		for _, ent := range sortEntries(entries, sortMode) {
			if len(res.Nodes) >= maxRenderedTreeItems {
				res.Truncated = true
				return nil
			}
			if !showHidden && strings.HasPrefix(ent.Name, ".") {
				res.HiddenSkipped++
				continue
			}
			rel := path.Clean(strings.ReplaceAll(ent.RelPath, "\\", "/"))
			res.Nodes = append(res.Nodes, treeNode{
				Name:      ent.Name,
				RelPath:   rel,
				IsDir:     ent.IsDir,
				Depth:     depth,
				Size:      ent.Size,
				GitStatus: statuses[rel],
				DirtyTone: dirDirty[rel],
			})
			if ent.IsDir {
				res.DirCount++
				if expandedSnap[rel] && depth < maxExpansionDepth {
					_ = walk(rel, depth+1)
				}
			} else {
				res.FileCount++
			}
		}
		return nil
	}

	if err := walk("", 0); err != nil {
		res.ErrMsg = err.Error()
		res.Nodes = nil
	}
	return res
}

func fileTypeIcon(name string) string {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch lower {
	case "makefile", "dockerfile", "containerfile", "justfile", "procfile", "vagrantfile":
		return "file_shell"
	case ".gitignore", ".gitattributes", ".gitmodules":
		return "file_git"
	case "go.mod":
		return "file_go"
	case "go.sum", "package-lock.json", "pnpm-lock.yaml", "yarn.lock", "cargo.lock", "poetry.lock", "gemfile.lock", "license", "license.md", "license.txt":
		return "file_lock"
	case ".env", ".env.local", ".env.example", ".editorconfig", ".npmrc", ".prettierrc", ".eslintrc":
		return "file_config"
	}
	if strings.HasPrefix(lower, ".env.") || strings.HasPrefix(lower, "license.") {
		if strings.HasPrefix(lower, "license.") {
			return "file_lock"
		}
		return "file_config"
	}
	ext := strings.ToLower(path.Ext(lower))
	switch ext {
	case ".go":
		return "file_go"
	case ".ts", ".tsx", ".mts", ".cts":
		return "file_ts"
	case ".js", ".jsx", ".mjs", ".cjs":
		return "file_js"
	case ".py", ".pyi":
		return "file_py"
	case ".rs":
		return "file_rust"
	case ".html", ".htm", ".css", ".scss", ".sass", ".less", ".vue", ".svelte":
		return "file_web"
	case ".json", ".jsonc", ".yaml", ".yml", ".toml", ".xml", ".plist", ".har":
		return "file_json"
	case ".md", ".mdx", ".rst", ".txt", ".adoc":
		return "file_md"
	case ".sh", ".bash", ".zsh", ".fish", ".ps1", ".bat", ".cmd", ".mk":
		return "file_shell"
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg", ".ico", ".icns", ".bmp", ".pdf":
		return "file_image"
	case ".sql", ".sqlite", ".db", ".graphql", ".gql", ".prisma":
		return "file_db"
	case ".ini", ".conf", ".cfg", ".properties", ".env":
		return "file_config"
	case ".lock", ".sum":
		return "file_lock"
	case ".c", ".cc", ".cpp", ".h", ".hpp", ".swift", ".kt", ".kts", ".java", ".cs", ".rb", ".php", ".dart", ".lua", ".zig", ".proto":
		return "file_code"
	default:
		return "file"
	}
}

func isSubtleFile(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if strings.HasPrefix(lower, ".") {
		return true
	}
	switch lower {
	case "go.sum", "package-lock.json", "pnpm-lock.yaml", "yarn.lock", "cargo.lock", "license", "license.md", "license.txt":
		return true
	}
	return strings.HasSuffix(lower, ".lock")
}

func formatBytesCompact(n int64) string {
	switch {
	case n < 0:
		return ""
	case n < 1024:
		return fmt.Sprintf("%dB", n)
	case n < 1024*1024:
		kb := float64(n) / 1024.0
		if kb >= 10 {
			return fmt.Sprintf("%.0fK", kb)
		}
		return fmt.Sprintf("%.1fK", kb)
	default:
		mb := float64(n) / (1024.0 * 1024.0)
		return fmt.Sprintf("%.1fM", mb)
	}
}

func buildNodeTooltip(n treeNode) string {
	parts := []string{n.RelPath}
	if !n.IsDir && n.Size > 0 {
		parts = append(parts, formatBytesCompact(n.Size))
	}
	if n.GitStatus != "" {
		parts = append(parts, "Git "+n.GitStatus)
	}
	return strings.Join(parts, " · ")
}

func sortModeLabel(mode string) sdui.LocalizedText {
	switch mode {
	case sortByType:
		return sdui.Bi("按类型", "By type")
	case sortBySize:
		return sdui.Bi("按大小", "By size")
	default:
		return sdui.Bi("按名称", "By name")
	}
}

func sortButtonTooltip(mode string) sdui.LocalizedText {
	switch mode {
	case sortByType:
		return sdui.Bi("当前：按类型排序（点击切至按大小）", "Sort: By type (click for size)")
	case sortBySize:
		return sdui.Bi("当前：按大小排序（点击切至按名称）", "Sort: By size (click for name)")
	default:
		return sdui.Bi("当前：按名称排序（点击切至按类型）", "Sort: By name (click for type)")
	}
}

func iconBtn(id, iconName, actionID string, active, disabled bool, tooltip sdui.LocalizedText) sdui.UINode {
	props := map[string]any{
		"variant": "icon",
		"icon":    iconName,
		"tooltip": tooltip,
	}
	if active {
		props["active"] = true
	}
	if disabled {
		props["disabled"] = true
	}
	return sdui.UINode{
		ID:       id,
		Kind:     sdui.NodeButton,
		ActionID: actionID,
		Props:    props,
	}
}

func (st *explorerState) renderView(ctx context.Context, rd workspaceReader) *sdui.UIResponse {
	snap := st.collectTree(ctx, rd)

	st.mu.Lock()
	expandedSnap := make(map[string]bool, len(st.expanded))
	expandedCount := 0
	for k, v := range st.expanded {
		expandedSnap[k] = v
		if v {
			expandedCount++
		}
	}
	filterQuery := st.filterQuery
	filterRev := st.filterRev
	changedOnly := st.changedOnly
	showHidden := st.showHidden
	sortMode := st.sortMode
	selectedRel := st.selectedRel
	st.mu.Unlock()

	if snap.RootDir == "" && snap.ErrMsg == "" {
		root := sdui.Column("fe-root", 10,
			sdui.EmptyState(
				"fe-empty-ws",
				sdui.Bi("未绑定本地工作目录", "No local workspace"),
				sdui.Bi("在项目仓库或 Worktree 会话中即可浏览工作区文件。", "Open a repository or worktree session to browse files."),
			),
		)
		return &sdui.UIResponse{Root: &root}
	}

	rootName := filepath.Base(snap.RootDir)
	if rootName == "" || rootName == "." {
		rootName = snap.RootDir
	}

	children := make([]sdui.UINode, 0, len(snap.Nodes)+8)

	// 1. Compact IDE workspace header: workspace name + branch badge + 4 icon actions.
	hdrLeft := []sdui.UINode{
		{
			ID:   "fe-root-name",
			Kind: sdui.NodeText,
			Props: map[string]any{
				"text":        rootName,
				"icon":        "folder_tree",
				"size":        13,
				"weight":      "semibold",
				"single_line": true,
			},
		},
	}
	if snap.Branch != "" {
		hdrLeft = append(hdrLeft, sdui.UINode{
			ID:   "fe-branch-badge",
			Kind: sdui.NodeBadge,
			Tone: sdui.ToneNeutral,
			Props: map[string]any{
				"label": snap.Branch,
				"icon":  "git_branch",
			},
		})
	}

	hiddenIcon := "eye"
	hiddenTip := sdui.Bi("隐藏点文件（如 .github、.gitignore）", "Hide dotfiles (.github, .gitignore)")
	if !showHidden {
		hiddenIcon = "eye_off"
		hiddenTip = sdui.Bi("显示点文件", "Show dotfiles")
	}

	foldBtn := iconBtn(
		"fe-expand-btn",
		"expand_all",
		"expand_top",
		false,
		false,
		sdui.Bi("展开一级目录", "Expand top-level folders"),
	)
	if expandedCount > 0 {
		foldBtn = iconBtn(
			"fe-collapse-btn",
			"collapse_all",
			"collapse_all",
			false,
			false,
			sdui.Bi("折叠全部目录", "Collapse all folders"),
		)
	}

	hdrActions := sdui.UINode{
		ID:   "fe-hdr-actions",
		Kind: sdui.NodeRow,
		Props: map[string]any{
			"gap":         2,
			"align":       "center",
			"fit_content": true,
		},
		Children: []sdui.UINode{
			iconBtn("fe-hidden-btn", hiddenIcon, "toggle_hidden", !showHidden, false, hiddenTip),
			iconBtn("fe-sort-btn", "sort", "cycle_sort", sortMode != sortByName, false, sortButtonTooltip(sortMode)),
			foldBtn,
			iconBtn("fe-refresh-btn", "refresh", "refresh_files", false, false, sdui.Bi("刷新文件树", "Refresh file tree")),
		},
	}

	children = append(children, sdui.Row("fe-hdr", 6, "between", "center",
		sdui.UINode{
			ID:       "fe-hdr-left",
			Kind:     sdui.NodeRow,
			Props:    map[string]any{"gap": 6, "align": "center", "grow": true},
			Children: hdrLeft,
		},
		hdrActions,
	))

	// 2. Integrated search bar (magnifying glass + Enter/inline apply + 1-click clear).
	filterProps := map[string]any{
		"variant":         "search",
		"placeholder":     sdui.Bi("搜索文件名或路径（回车）…", "Search files or paths (Enter)…"),
		"value":           filterQuery,
		"clear_action_id": "clear_filter",
	}
	if filterRev > 0 {
		filterProps["value_rev"] = filterRev
	}
	children = append(children, sdui.UINode{
		ID:       "fe-filter-input",
		Kind:     sdui.NodeInput,
		BindKey:  "filter_query",
		ActionID: "apply_filter",
		Props:    filterProps,
	})

	// 3. Adaptive All / Changed segmented switcher when the active thread has Git diffs.
	if snap.ChangedCount > 0 {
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
				"options": []any{
					sdui.Bi("全部文件", "All files"),
					sdui.Bi(fmt.Sprintf("已修改 (%d)", snap.ChangedCount), fmt.Sprintf("Changed (%d)", snap.ChangedCount)),
				},
				"selected": sel,
				"stretch":  true,
			},
		})
	}

	// 4. Subtle 1-line summary micro-bar.
	isSearching := strings.TrimSpace(filterQuery) != ""
	var summaryLeft sdui.LocalizedText
	switch {
	case changedOnly && snap.ChangedCount > 0:
		zhParts := []string{fmt.Sprintf("%d 处变更", len(snap.Nodes))}
		enParts := []string{fmt.Sprintf("%d changed", len(snap.Nodes))}
		if snap.ChangedAdded > 0 {
			zhParts = append(zhParts, fmt.Sprintf("+%d 新增", snap.ChangedAdded))
			enParts = append(enParts, fmt.Sprintf("+%d added", snap.ChangedAdded))
		}
		if snap.ChangedMod > 0 {
			zhParts = append(zhParts, fmt.Sprintf("%d 修改", snap.ChangedMod))
			enParts = append(enParts, fmt.Sprintf("%d mod", snap.ChangedMod))
		}
		if snap.ChangedDel > 0 {
			zhParts = append(zhParts, fmt.Sprintf("-%d 删除", snap.ChangedDel))
			enParts = append(enParts, fmt.Sprintf("-%d del", snap.ChangedDel))
		}
		summaryLeft = sdui.Bi(strings.Join(zhParts, " · "), strings.Join(enParts, " · "))
	case isSearching:
		summaryLeft = sdui.Bi(
			fmt.Sprintf("找到 %d 项匹配", len(snap.Nodes)),
			fmt.Sprintf("%d matches", len(snap.Nodes)),
		)
	default:
		zh := fmt.Sprintf("%d 目录 · %d 文件", snap.DirCount, snap.FileCount)
		en := fmt.Sprintf("%d dirs · %d files", snap.DirCount, snap.FileCount)
		if !showHidden && snap.HiddenSkipped > 0 {
			zh += fmt.Sprintf(" · 已隐藏 %d", snap.HiddenSkipped)
			en += fmt.Sprintf(" · %d hidden", snap.HiddenSkipped)
		}
		summaryLeft = sdui.Bi(zh, en)
	}

	summaryChildren := []sdui.UINode{
		{
			ID:   "fe-summary-count",
			Kind: sdui.NodeText,
			Props: map[string]any{
				"text":        summaryLeft,
				"size":        11,
				"muted":       true,
				"single_line": true,
				"grow":        true,
			},
		},
	}
	if sortMode != sortByName && !changedOnly {
		summaryChildren = append(summaryChildren, sdui.UINode{
			ID:   "fe-summary-sort",
			Kind: sdui.NodeText,
			Props: map[string]any{
				"text":        sortModeLabel(sortMode),
				"size":        10.5,
				"muted":       true,
				"single_line": true,
				"no_shrink":   true,
			},
		})
	}
	children = append(children, sdui.UINode{
		ID:   "fe-summary-bar",
		Kind: sdui.NodeRow,
		Props: map[string]any{
			"justify": "between",
			"align":   "center",
			"gap":     6,
			"padding": 2,
		},
		Children: summaryChildren,
	})

	// 5. Tree / Search / Changed File List.
	if snap.ErrMsg != "" {
		children = append(children, sdui.TextL("fe-err-text", snap.ErrMsg, 12, "", false, sdui.ToneDanger))
	} else if len(snap.Nodes) == 0 {
		var emptyActions []sdui.UINode
		if isSearching {
			emptyActions = append(emptyActions, sdui.ButtonL("fe-empty-clear", sdui.Bi("清除搜索", "Clear search"), "secondary", "clear_filter"))
		} else if !showHidden && snap.HiddenSkipped > 0 {
			emptyActions = append(emptyActions, sdui.ButtonL("fe-empty-show-hidden", sdui.Bi("显示点文件", "Show dotfiles"), "secondary", "toggle_hidden"))
		}
		children = append(children, sdui.EmptyState(
			"fe-no-matches",
			sdui.Bi("未找到匹配文件", "No matching files"),
			sdui.Bi("尝试调整搜索关键词，或展开隐藏文件查看。", "Try another keyword or toggle hidden files."),
			emptyActions...,
		))
	} else {
		flatMode := isSearching || changedOnly
		listChildren := make([]sdui.UINode, 0, len(snap.Nodes))
		for i, n := range snap.Nodes {
			id := fmt.Sprintf("fe-item-%d", i)
			if n.IsDir {
				isExp := expandedSnap[n.RelPath]
				isDot := strings.HasPrefix(n.Name, ".")
				chev := "right"
				icon := "folder"
				if isExp {
					chev = "down"
					icon = "folder_open"
				}
				if isDot {
					icon += "_muted"
				}
				props := map[string]any{
					"title":               n.Name,
					"dense":               true,
					"icon":                icon,
					"title_weight":        "medium",
					"muted_title":         isDot,
					"tooltip":             buildNodeTooltip(n),
					"hover_actions":       true,
					"tertiary_action_id":  "copy_path:" + n.RelPath,
					"tertiary_icon":       "copy",
					"tertiary_tooltip":    sdui.Bi("复制相对路径", "Copy relative path"),
					"secondary_action_id": "quote_file:" + n.RelPath,
					"secondary_label":     "@",
					"secondary_tooltip":   sdui.Bi("引用目录到对话 (@)", "Quote folder (@)"),
				}
				if !flatMode {
					props["chevron"] = chev
					props["depth"] = n.Depth
					props["tree_guides"] = true
				} else {
					if parent := path.Dir(n.RelPath); parent != "." && parent != "" {
						props["subtitle"] = parent
					}
				}
				if n.DirtyTone != "" && n.DirtyTone != sdui.ToneNeutral {
					props["dot_tone"] = string(n.DirtyTone)
				}
				listChildren = append(listChildren, sdui.UINode{
					ID:       id,
					Kind:     sdui.NodeListItem,
					ActionID: "toggle_dir:" + n.RelPath,
					Props:    props,
				})
				continue
			}

			props := map[string]any{
				"title":               n.Name,
				"dense":               true,
				"icon":                fileTypeIcon(n.Name),
				"title_weight":        "regular",
				"muted_title":         isSubtleFile(n.Name),
				"selected":            selectedRel != "" && selectedRel == n.RelPath,
				"tooltip":             buildNodeTooltip(n),
				"hover_actions":       true,
				"tertiary_action_id":  "copy_path:" + n.RelPath,
				"tertiary_icon":       "copy",
				"tertiary_tooltip":    sdui.Bi("复制相对路径", "Copy relative path"),
				"secondary_action_id": "quote_file:" + n.RelPath,
				"secondary_label":     "@",
				"secondary_tooltip":   sdui.Bi("引用到对话 (@)", "Quote in chat (@)"),
			}
			if flatMode {
				if parent := path.Dir(n.RelPath); parent != "." && parent != "" {
					props["subtitle"] = parent
				}
			} else {
				props["chevron"] = "spacer"
				props["depth"] = n.Depth
				props["tree_guides"] = true
			}
			if n.GitStatus != "" {
				props["meta"] = n.GitStatus
				props["meta_badge"] = true
			} else if sortMode == sortBySize && n.Size > 0 {
				props["meta"] = formatBytesCompact(n.Size)
			}

			listChildren = append(listChildren, sdui.UINode{
				ID:       id,
				Kind:     sdui.NodeListItem,
				ActionID: "open_file:" + n.RelPath,
				Tone:     statusTone(n.GitStatus),
				Props:    props,
			})
		}
		children = append(children, sdui.Column("fe-tree-list", 1, listChildren...))
	}

	if snap.Truncated {
		children = append(children, sdui.TextL(
			"fe-truncated-note",
			sdui.Bi(
				fmt.Sprintf("已展示前 %d 项，可输入关键词精准搜索。", maxRenderedTreeItems),
				fmt.Sprintf("Showing first %d entries. Refine with search.", maxRenderedTreeItems),
			),
			11,
			"",
			true,
			sdui.ToneNeutral,
		))
	}

	root := sdui.Column("fe-root", 7, children...)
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
		st.filterRev++
		st.mu.Unlock()
		return st.renderView(ctx, rd)

	case action == "toggle_hidden":
		st.mu.Lock()
		st.showHidden = !st.showHidden
		st.mu.Unlock()
		return st.renderView(ctx, rd)

	case action == "cycle_sort":
		st.mu.Lock()
		switch st.sortMode {
		case sortByName:
			st.sortMode = sortByType
		case sortByType:
			st.sortMode = sortBySize
		default:
			st.sortMode = sortByName
		}
		st.mu.Unlock()
		return st.renderView(ctx, rd)

	case action == "collapse_all":
		st.mu.Lock()
		st.expanded = make(map[string]bool)
		st.mu.Unlock()
		return st.renderView(ctx, rd)

	case action == "expand_top":
		if rd != nil {
			if snap, err := rd.WorkspaceInfo(ctx); err == nil {
				rootDir, _ := st.resolveRootAndBranch(snap)
				if rootDir != "" {
					if entries, listErr := rd.ListWorkspaceDir(ctx, rootDir, ""); listErr == nil {
						st.mu.Lock()
						showHidden := st.showHidden
						count := 0
						for _, ent := range entries {
							if !ent.IsDir {
								continue
							}
							if !showHidden && strings.HasPrefix(ent.Name, ".") {
								continue
							}
							rel := path.Clean(strings.ReplaceAll(ent.RelPath, "\\", "/"))
							st.expanded[rel] = true
							count++
							if count >= maxExpandTopDirs {
								break
							}
						}
						st.mu.Unlock()
					}
				}
			}
		}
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
			if st.filterQuery != "" {
				// Clicking a directory in search results reveals it inside the full tree.
				st.filterQuery = ""
				st.filterRev++
				parts := strings.Split(rel, "/")
				acc := ""
				for _, p := range parts {
					if acc == "" {
						acc = p
					} else {
						acc += "/" + p
					}
					st.expanded[acc] = true
				}
			} else {
				st.expanded[rel] = !st.expanded[rel]
			}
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
		st.selectedRel = rel
		st.mu.Unlock()
		targetPath := rel
		if rootDir != "" {
			targetPath = filepath.Join(rootDir, filepath.FromSlash(rel))
		}
		resp := st.renderView(ctx, rd)
		resp.OpenFilePreview = &sdui.FilePreviewTarget{Path: targetPath}
		return resp

	case strings.HasPrefix(action, "quote_file:"):
		rel := strings.TrimPrefix(action, "quote_file:")
		if rel == "" {
			return &sdui.UIResponse{}
		}
		base := path.Base(rel)
		return &sdui.UIResponse{
			QuoteFile: rel,
			Toast:     sdui.ToastBi("已引用 "+base+" 到对话", "Quoted "+base, sdui.ToneSuccess),
		}

	case strings.HasPrefix(action, "copy_path:"):
		rel := strings.TrimPrefix(action, "copy_path:")
		if rel == "" {
			return &sdui.UIResponse{}
		}
		return &sdui.UIResponse{
			CopyText: rel,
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
