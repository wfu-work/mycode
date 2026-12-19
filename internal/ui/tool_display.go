package mycodeui

import (
	"os"
	"strings"
	"sync"

	"mycode/internal/agent"
	"mycode/internal/i18n"

	"github.com/egoist/mygo/ui"
)

var (
	cachedHomeOnce sync.Once
	cachedHomeDir  string
)

func userHomeDir() string {
	cachedHomeOnce.Do(func() {
		if h, err := os.UserHomeDir(); err == nil {
			cachedHomeDir = h
		}
	})
	return cachedHomeDir
}

// resolvedToolDisplay carries the localized semantic verb, cleaned target,
// typography hints, and expanded detail content for one ToolCallItem row.
type resolvedToolDisplay struct {
	Action          agent.ToolAction
	Kind            string
	Verb            string
	Target          string
	FileRef         *toolFileRef
	TargetMono      bool
	TargetPrimary   bool
	AccessibleLabel string
	ExpandedDetail  string
}

func resolveToolSemantic(item *ToolCallItem) agent.SemanticTool {
	if item == nil {
		return agent.SemanticTool{Action: agent.ToolActionTool, Kind: "file"}
	}
	if item.Action != "" {
		return agent.SemanticTool{
			Action:  item.Action,
			Kind:    agent.KindForAction(item.Action, item.Kind),
			Target:  strings.TrimSpace(item.Target),
			Summary: strings.TrimSpace(item.Summary),
			Label:   strings.TrimSpace(item.Label),
		}
	}
	return agent.ParseSemanticTool(item.Kind, item.Label, item.command)
}

// Providers send "Context compacted". StatusKey events can also be saved as
// the localized string, even if the user has since switched languages.
var contextCompactionLabels = sync.OnceValue(func() map[string]bool {
	labels := make(map[string]bool, len(i18n.Supported))
	for _, locale := range i18n.Supported {
		labels[strings.ToLower(i18n.T(locale, "chat.statusContextCompacted"))] = true
	}
	return labels
})

func isContextCompaction(item *ToolCallItem) bool {
	return item != nil && item.Kind == "status" && item.ParentID == "" && hookName(item) == "" &&
		contextCompactionLabels()[strings.ToLower(strings.TrimSpace(item.Label))]
}

func (a *App) localizeAgentStatus(raw string) string {
	trimmed := strings.TrimSpace(raw)
	switch strings.ToLower(trimmed) {
	case "context compacted":
		return a.t("chat.statusContextCompacted")
	case "checkpoint saved":
		return a.t("chat.statusCheckpointSaved")
	case "reconnecting…", "reconnecting...":
		return a.t("chat.statusReconnecting")
	default:
		return trimmed
	}
}

func (a *App) localizedActionVerb(action agent.ToolAction, running, emptyTarget bool) string {
	switch action {
	case agent.ToolActionRead:
		if running {
			return a.t("tool.reading")
		}
		return a.t("tool.read")
	case agent.ToolActionEdit:
		if running {
			return a.t("tool.editing")
		}
		return a.t("tool.edit")
	case agent.ToolActionWrite:
		if running {
			return a.t("tool.writing")
		}
		return a.t("tool.write")
	case agent.ToolActionDelete:
		if running {
			return a.t("tool.deleting")
		}
		return a.t("tool.delete")
	case agent.ToolActionSearch:
		if running {
			return a.t("tool.searching")
		}
		return a.t("tool.search")
	case agent.ToolActionFind:
		if running {
			return a.t("tool.finding")
		}
		return a.t("tool.find")
	case agent.ToolActionCommand:
		if emptyTarget {
			if running {
				return a.t("tool.runningCommandEmpty")
			}
			return a.t("tool.commandEmpty")
		}
		if running {
			return a.t("tool.runningCommand")
		}
		return a.t("tool.command")
	case agent.ToolActionWebSearch:
		if running {
			return a.t("tool.searchingWeb")
		}
		return a.t("tool.webSearch")
	case agent.ToolActionWebFetch:
		if running {
			return a.t("tool.fetchingWeb")
		}
		return a.t("tool.webFetch")
	case agent.ToolActionSubagent:
		if running {
			return a.t("tool.runningSubagent")
		}
		return a.t("tool.subagent")
	case agent.ToolActionPlan:
		if running {
			return a.t("tool.updatingPlan")
		}
		return a.t("tool.plan")
	case agent.ToolActionMCP:
		if running {
			return a.t("tool.callingMCP")
		}
		return a.t("tool.mcp")
	case agent.ToolActionAsk:
		if running {
			return a.t("tool.asking")
		}
		return a.t("tool.ask")
	default:
		return ""
	}
}

func (a *App) resolveToolDisplay(item *ToolCallItem) resolvedToolDisplay {
	if item == nil {
		return resolvedToolDisplay{Kind: "file"}
	}
	detail := strings.TrimSpace(item.Detail)

	if item.Kind == "status" {
		lbl := a.localizeAgentStatus(item.Label)
		return resolvedToolDisplay{
			Kind:            "status",
			Target:          lbl,
			AccessibleLabel: lbl,
			ExpandedDetail:  detail,
		}
	}

	sem := resolveToolSemantic(item)
	target := sem.Target
	summary := sem.Summary

	switch sem.Action {
	case agent.ToolActionRead, agent.ToolActionEdit, agent.ToolActionWrite, agent.ToolActionDelete:
		target = agent.RecoverTruncatedPath(target, detail)
		target = agent.RelativizeToolTarget(target, expandHome(a.renderingWorktreePath), userHomeDir())
	case agent.ToolActionSearch, agent.ToolActionFind:
		target = agent.RelativizeToolTarget(target, expandHome(a.renderingWorktreePath), userHomeDir())
	}

	disp := resolvedToolDisplay{
		Action:         sem.Action,
		Kind:           sem.Kind,
		ExpandedDetail: detail,
	}

	switch sem.Action {
	case agent.ToolActionCommand:
		// When the agent supplies an explicit human summary (e.g. Antigravity
		// toolSummary or Claude Bash description), display it as the semantic row
		// title while preserving the exact command inside the expandable detail box.
		rawCmd := strings.TrimSpace(agent.UnwrapShellCommand(item.command))
		if rawCmd == "" {
			rawCmd = target
		}
		if summary != "" {
			disp.Target = summary
			disp.TargetMono = false
			disp.TargetPrimary = true
			if rawCmd != "" {
				cmdLine := "$ " + rawCmd
				if detail == "" {
					disp.ExpandedDetail = cmdLine
				} else if !strings.HasPrefix(detail, cmdLine) && !strings.HasPrefix(detail, rawCmd) && !strings.HasPrefix(detail, "command: "+rawCmd) && !strings.HasPrefix(detail, "CommandLine: "+rawCmd) {
					disp.ExpandedDetail = cmdLine + "\n\n" + detail
				}
			}
		} else {
			disp.Target = target
			disp.TargetMono = true
			disp.TargetPrimary = true
		}
		disp.Verb = a.localizedActionVerb(sem.Action, item.Running, disp.Target == "")

	case agent.ToolActionTool:
		disp.Target = target
		if disp.Target == "" {
			disp.Target = strings.TrimSpace(item.Label)
		}
		if disp.Target == "" {
			disp.Target = a.t("chat.toolCall")
		}

	default:
		disp.Target = target
		disp.Verb = a.localizedActionVerb(sem.Action, item.Running, disp.Target == "")
		switch sem.Action {
		case agent.ToolActionRead, agent.ToolActionEdit, agent.ToolActionWrite, agent.ToolActionDelete:
			if ref, ok := parseToolFileRef(target); ok {
				disp.FileRef = &ref
				disp.Target = ref.headline()
			} else {
				disp.TargetMono = true
			}
			if sem.Action != agent.ToolActionRead {
				disp.TargetPrimary = true
			}
		case agent.ToolActionSearch, agent.ToolActionFind,
			agent.ToolActionWebFetch, agent.ToolActionMCP:
			disp.TargetMono = true
		}
	}

	switch {
	case disp.Verb != "" && disp.Target != "":
		disp.AccessibleLabel = disp.Verb + " " + disp.Target
	case disp.Verb != "":
		disp.AccessibleLabel = disp.Verb
	default:
		disp.AccessibleLabel = disp.Target
	}
	return disp
}

func (a *App) localizedApprovalHeadline(ap *ApprovalCard) string {
	if ap == nil {
		return ""
	}
	raw := strings.TrimSpace(ap.Headline)
	if raw == "" {
		return ""
	}
	sem := agent.ParseSemanticTool("", raw, "")
	if sem.Action == agent.ToolActionTool {
		return raw
	}
	target := sem.Target
	switch sem.Action {
	case agent.ToolActionRead, agent.ToolActionEdit, agent.ToolActionWrite,
		agent.ToolActionDelete, agent.ToolActionSearch, agent.ToolActionFind:
		target = agent.RelativizeToolTarget(target, expandHome(a.renderingWorktreePath), userHomeDir())
	}
	var verb string
	switch sem.Action {
	case agent.ToolActionCommand:
		verb = a.t("approval.run")
	case agent.ToolActionEdit:
		verb = a.t("approval.edit")
	case agent.ToolActionWrite:
		verb = a.t("approval.write")
	case agent.ToolActionDelete:
		verb = a.t("approval.delete")
	default:
		verb = a.localizedActionVerb(sem.Action, false, target == "")
	}
	if verb == "" {
		return raw
	}
	if target != "" {
		return verb + " " + target
	}
	return verb
}

func toolIconFor(kind string, action agent.ToolAction) *ui.SVG {
	switch {
	case kind == "status" || action == agent.ToolActionAsk:
		return icons.workStatus
	case kind == "subagent" || action == agent.ToolActionSubagent:
		return icons.workSubagent
	case kind == "command" || action == agent.ToolActionCommand:
		return icons.workTerminal
	case kind == "web" || action == agent.ToolActionWebSearch || action == agent.ToolActionWebFetch:
		return icons.workWeb
	case kind == "plan" || action == agent.ToolActionPlan:
		return icons.workPlan
	case kind == "delete" || action == agent.ToolActionDelete:
		return icons.workDelete
	case kind == "edit" || action == agent.ToolActionEdit || action == agent.ToolActionWrite:
		return icons.workEdit
	case kind == "find" || action == agent.ToolActionFind:
		return icons.workFind
	case kind == "search" || action == agent.ToolActionSearch:
		return icons.workSearch
	case kind == "mcp" || action == agent.ToolActionMCP:
		return icons.workMcp
	case kind == "file" || action == agent.ToolActionRead:
		return icons.workRead
	default:
		return icons.workTools
	}
}

func capitalizeLeadingASCII(s string) string {
	if len(s) == 0 {
		return s
	}
	if s[0] >= 'a' && s[0] <= 'z' {
		return string(s[0]-'a'+'A') + s[1:]
	}
	return s
}

func cleanRelPath(p string) string {
	s := strings.TrimSpace(strings.ReplaceAll(p, "\\", "/"))
	s = strings.TrimPrefix(s, "./")
	s = strings.TrimSuffix(s, "/")
	return s
}

// findDiffFileIndex locates relPath in files using exact normalized path matching
// first, falling back to a unique trailing-path match when a tool only reported a
// basename or partial subpath.
func findDiffFileIndex(files []*DiffFile, relPath string) int {
	target := cleanRelPath(relPath)
	if target == "" || len(files) == 0 {
		return -1
	}
	for i, f := range files {
		if f != nil && cleanRelPath(f.Path) == target {
			return i
		}
	}
	suffix := "/" + target
	matchIdx := -1
	for i, f := range files {
		if f == nil {
			continue
		}
		fp := cleanRelPath(f.Path)
		if fp == target || strings.HasSuffix(fp, suffix) {
			if matchIdx >= 0 {
				return -1 // ambiguous basename across multiple directories
			}
			matchIdx = i
		}
	}
	return matchIdx
}

func findToolDiffFile(t *Thread, m *Message, relPath string) (threadIdx int, file *DiffFile) {
	if t != nil {
		if idx := findDiffFileIndex(t.Files, relPath); idx >= 0 {
			return idx, t.Files[idx]
		}
	}
	if m != nil && m.InlineDiff != nil && len(m.InlineDiff.Files) > 0 {
		if idx := findDiffFileIndex(m.InlineDiff.Files, relPath); idx >= 0 {
			return -1, m.InlineDiff.Files[idx]
		}
	}
	return -1, nil
}

// openToolFileDiff opens the right-hand Changes & Diff inspector focused on
// the file referenced by ref. Resolution order:
//  1. Live uncommitted diff already in t.Files -> select in-place.
//  2. Turn snapshot diff in m.InlineDiff.Files -> show via PreviewFile without polluting t.Files.
//  3. Real Git worktree -> open drawer immediately and resolve asynchronously:
//     live git.StatusAndDiffs -> committed branch diff (merge-base) -> read-only disk preview.
//  4. Non-git or local disk file -> read-only disk preview via PreviewFile.
func (a *App) openToolFileDiff(pane *ChatPane, t *Thread, m *Message, ref *toolFileRef) bool {
	if t == nil || ref == nil || strings.TrimSpace(ref.RelPath) == "" {
		return false
	}
	relPath := ref.RelPath
	threadIdx, df := findToolDiffFile(t, m, relPath)
	if pane != nil {
		a.focusPane(pane)
	}
	if threadIdx >= 0 {
		a.ActiveThreadID = t.ID
		a.clearPreviewFile()
		a.ShowDiff = true
		a.ActiveFileIdx = threadIdx
		a.Sync()
		return true
	}
	if df != nil && (df.PanelDiff != nil || df.snapshot != nil) {
		a.ActiveThreadID = t.ID
		a.ShowDiff = true
		a.openTurnDiff(t, df)
		a.Sync()
		return true
	}
	if !t.IsDemo && a.threadHasGitDiffs(t) && strings.TrimSpace(t.WorktreePath) != "" {
		a.ActiveThreadID = t.ID
		a.ShowDiff = true
		a.Sync()
		a.openToolFileInRightPanelAsync(t, *ref)
		return true
	}
	// Non-git workspace or local file outside git (e.g. quick chat / local temp file):
	// load read-only preview directly when the file exists on disk.
	if absPath := resolveToolFilePath(t.WorktreePath, ref); absPath != "" {
		if preview := readLocalPreviewFile(absPath, relPath); preview != nil {
			a.ActiveThreadID = t.ID
			a.setPreviewFile(t.ID, preview)
			a.ShowDiff = true
			a.Sync()
			return true
		}
	}
	return false
}

// openToolFile opens a file referenced by a tool row: local images open inside
// MyCode's Lightbox (with thread-wide image navigation), editable code files open
// in the configured external editor at the #L start line, and other local files
// (PDFs, documents, media) open in the OS default application.
func (a *App) openToolFile(t *Thread, ref *toolFileRef) bool {
	if ref == nil {
		return false
	}
	wt := ""
	if t != nil {
		wt = t.WorktreePath
	}
	absPath := resolveToolFilePath(wt, ref)
	if absPath == "" {
		return false
	}
	st, err := os.Stat(absPath)
	if err != nil || st.IsDir() {
		return false
	}
	if isSupportedImageExt(absPath) && st.Size() > 0 && st.Size() <= maxLocalImageBytes {
		a.openImageLightboxWithList(collectThreadImages(t), absPath)
		a.markOverlays()
		return true
	}
	startLine := parseFileStartLine(ref.LineAnchor)
	if !isExternalDocumentExt(absPath) && (startLine > 0 || isEditableCodeExt(absPath)) {
		a.openLocalFileInEditor(absPath, startLine, 0)
		return true
	}
	a.openExternalURL(absPath)
	return true
}
