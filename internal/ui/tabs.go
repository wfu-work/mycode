package mycodeui

import (
	"slices"
	"strings"

	"mycode/internal/agent"
	"mycode/internal/components"
	"mycode/internal/contract/sdui"
	"mycode/internal/core"
	"mycode/internal/git"
	"mycode/internal/i18n"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// SplitDirection determines where a tab is moved when splitting a chat pane.
type SplitDirection int

const (
	SplitRight SplitDirection = iota
	SplitLeft
	SplitDown
	SplitUp
)

// tabColorKeys maps swatch index -> i18n key + color.
var tabColorKeys = []struct {
	key   string
	color s.Color
}{
	{"color.none", s.Transparent},
	{"color.blue", s.Hex("#3B82F6")},
	{"color.purple", s.Hex("#A855F7")},
	{"color.pink", s.Hex("#EC4899")},
	{"color.red", s.Hex("#EF4444")},
	{"color.orange", s.Hex("#F97316")},
	{"color.yellow", s.Hex("#EAB308")},
	{"color.green", s.Hex("#22C55E")},
	{"color.teal", s.Hex("#14B8A6")},
	{"color.slate", s.Hex("#94A3B8")},
}

func localizedTabColors(locale string) []components.Swatch {
	out := make([]components.Swatch, len(tabColorKeys))
	for i, item := range tabColorKeys {
		out[i] = components.Swatch{
			Name:  i18n.T(locale, item.key),
			Color: item.color,
		}
	}
	return out
}

func tabColorAt(idx int) s.Color {
	if idx > 0 && idx < len(tabColorKeys) {
		return tabColorKeys[idx].color
	}
	return s.Transparent
}

// NewSessionMode determines where a blank "New Chat" tab will launch its session.
type NewSessionMode int

const (
	NewSessionMainRepo NewSessionMode = iota // Run directly in the selected project directory
	NewSessionQuick                          // Lightweight conversation with no project directory
)

// ChatTab represents a single open tab inside a ChatPane. When ThreadID is
// empty, the tab renders the "New Chat / Worktree" composer canvas.
type ChatTab struct {
	goalExpanded      bool
	pendingSwitch     *handoffInput
	edit              *messageEdit
	ID                string
	ThreadID          string
	PluginID          string // Non-empty for native plugin page tabs
	PluginRoute       string
	CustomTitle       string
	Pinned            bool
	ColorIdx          int
	ComposerInput     string
	ComposerCaret     int // >= 0 sets caret rune offset on next frame after Cmd+Enter newline
	ComposerSelStart  int
	MentionChips      []AttachedMention
	ComposerSelEnd    int
	ComposerLastLen   int
	QuotedRefs        []string
	Attachments       []Attachment
	slashMenuForced   bool
	ShowTray          bool
	TrayInput         string
	ViewMode          int // 0 = Chat, 1 = Interactive TUI
	ChatScroll        *ui.ScrollState
	TrayScroll        *ui.ScrollState
	LastTrayLines     int
	ForceScrollBottom bool
	searchMessageID   string
	questionTargets   map[*QuestionCardState]ui.Element
	jumpQuestion      *QuestionCardState

	// Per-tab draft state when ThreadID == "" (New Chat canvas).
	NewSessionMode    NewSessionMode
	NewSessionPersona *sdui.NewSessionTarget // Non-nil for plugin-launched zero-warmup persona blank canvas
	NewPrompt         string
	NewPromptCaret    int
	NewSelStart       int
	NewSelEnd         int
	NewLastLen        int
	NewRepoIdx        int
	NewBranchIdx      int
	NewProvider       Provider
	NewModelID        string
	NewEffort         string
	NewServiceTier    string
	NewMode           agent.PermissionMode

	// Optional existing worktree binding when user selects an existing worktree
	// in the New Chat canvas or clicks "+" on a worktree in the sidebar.
	TargetRepoID       string
	TargetBranch       string
	TargetBaseBranch   string
	TargetWorktreePath string
	TargetIsDemo       bool

	// Retained 1.0 signals synced with tab draft/tray fields so inputs stay
	// mounted without losing focus, selection, or IME composition.
	pageScroll       *ui.ScrollState
	composerSig      *ui.Signal[string]
	nextPrompt       *ui.Signal[*core.NextPrompt]
	trayInputSig     *ui.Signal[string]
	newPromptSig     *ui.Signal[string]
	showTraySig      *ui.Signal[bool]
	viewModeSig      *ui.Signal[int]
	editorPickerOpen *ui.Signal[bool]
	branchPickerOpen *ui.Signal[bool]
	branchQuery      *ui.Signal[string]
	sessionLinkOpen  *ui.Signal[bool]
	sessionLinkDraft *ui.Signal[string]
}

func (t *ChatTab) isPluginTab() bool {
	return t != nil && t.PluginID != "" && t.PluginRoute != ""
}

func (t *ChatTab) chatScroll() *ui.ScrollState {
	if t.ChatScroll == nil {
		t.ChatScroll = ui.NewScrollState()
	}
	return t.ChatScroll
}

func (t *ChatTab) ensurePageScroll() *ui.ScrollState {
	if t.pageScroll == nil {
		t.pageScroll = ui.NewScrollState()
	}
	return t.pageScroll
}

func (t *ChatTab) trayScroll() *ui.ScrollState {
	if t.TrayScroll == nil {
		t.TrayScroll = ui.NewScrollState()
	}
	return t.TrayScroll
}

func (t *ChatTab) ensureComposerSig() *ui.Signal[string] {
	if t.composerSig == nil {
		t.composerSig = ui.NewSignal(t.ComposerInput)
	}
	return t.composerSig
}

func (t *ChatTab) ensureTrayInputSig() *ui.Signal[string] {
	if t.trayInputSig == nil {
		t.trayInputSig = ui.NewSignal(t.TrayInput)
	}
	return t.trayInputSig
}

func (t *ChatTab) ensureNewPromptSig() *ui.Signal[string] {
	if t.newPromptSig == nil {
		t.newPromptSig = ui.NewSignal(t.NewPrompt)
	}
	return t.newPromptSig
}

func (t *ChatTab) ensureShowTraySig() *ui.Signal[bool] {
	if t.showTraySig == nil {
		t.showTraySig = ui.NewSignal(t.ShowTray)
	}
	return t.showTraySig
}

// ViewMode records the user's choice. Keep the chat mounted for streaming,
// approvals and questions until the last queued turn releases the session.
func (t *ChatTab) showTUI(th *Thread) bool {
	if t.ViewMode != 1 {
		return false
	}
	busy, _ := threadActiveRun(th)
	return !busy
}

func (t *ChatTab) ensureViewModeSig() *ui.Signal[int] {
	if t.viewModeSig == nil {
		t.viewModeSig = ui.NewSignal(t.ViewMode)
	}
	return t.viewModeSig
}

func (t *ChatTab) ensureEditorPickerOpenSig() *ui.Signal[bool] {
	if t.editorPickerOpen == nil {
		t.editorPickerOpen = ui.NewSignal(false)
	}
	return t.editorPickerOpen
}

func (t *ChatTab) syncSignals() {
	if t.ComposerInput != "" {
		t.clearNextPrompt()
	}
	if t.composerSig != nil && t.composerSig.Peek() != t.ComposerInput {
		t.composerSig.Set(t.ComposerInput)
	}
	if t.trayInputSig != nil && t.trayInputSig.Peek() != t.TrayInput {
		t.trayInputSig.Set(t.TrayInput)
	}
	if t.newPromptSig != nil && t.newPromptSig.Peek() != t.NewPrompt {
		t.newPromptSig.Set(t.NewPrompt)
	}
	if t.showTraySig != nil && t.showTraySig.Peek() != t.ShowTray {
		t.showTraySig.Set(t.ShowTray)
	}
	if t.viewModeSig != nil && t.viewModeSig.Peek() != t.ViewMode {
		t.viewModeSig.Set(t.ViewMode)
	}
}

// ChatPane is one chat column with its own tab strip and active tab index.
type ChatPane struct {
	activeTabKey *ui.Signal[string]
	ID           string
	Tabs         []*ChatTab
	ActiveTab    int
	TabScroll    *ui.ScrollState
	LastTabCount int
	tabEls       []ui.Element
	chatList     *ui.ListElement[*Message, string]
}

func (p *ChatPane) tabScroll() *ui.ScrollState {
	if p.TabScroll == nil {
		p.TabScroll = ui.NewScrollState()
	}
	return p.TabScroll
}

// tabDragPayload identifies the tab currently being dragged within the window.
type tabDragPayload struct {
	PaneID string
	TabID  string
}

// paneDropZone identifies which docking region of a chat pane body a dragged tab targets.
type paneDropZone int

const (
	dropZoneNone paneDropZone = iota
	dropZoneSplitRight
	dropZoneSplitLeft
	dropZoneSplitDown
	dropZoneSplitUp
	dropZoneCenter
)

// tabDropAction queues a tab reorder, cross-pane move, or split-docking drop to
// execute after renderChatPanes finishes so Panes/Tabs are never mutated mid-pass.
type tabDropAction struct {
	SrcPaneID string
	SrcTabID  string
	DstPaneID string
	InsertIdx int // >= 0 for tab-bar insertion; -1 for pane-body Zone drop
	Zone      paneDropZone
}

// TabContextMenuState holds the open floating right-click menu for a tab.
type TabContextMenuState struct {
	Open             bool
	PaneID           string
	TabID            string
	X, Y             float32
	ShowSplitSubmenu bool
}

// RenameTabState holds the open rename modal state triggered by "更改标题" / ⌘R
// or the sidebar session context menu.
type RenameTabState struct {
	Open     bool
	PaneID   string
	TabID    string
	ThreadID string
	Draft    string
}

// InlineTitleEditState holds active top-bar click-to-edit state for a tab/thread title.
type InlineTitleEditState struct {
	Active   bool
	PaneID   string
	TabID    string
	ThreadID string
	Draft    string
	Original string
}

// CommitModalState holds the editable Commit / Commit & Push confirmation modal.
type CommitModalState struct {
	Open      bool
	ThreadID  string
	Branch    string
	FileCount int
	Message   string
	Push      bool
}

// CreateProjectModalState holds the "Create Project" / "Edit Project" dialog
// state where the user names a project and picks a local source folder.
type CreateProjectModalState struct {
	Open       bool
	EditRepoID string
	Name       string
	Folder     string
	Info       *git.RepoInfo
	ErrorMsg   string
}

// FolderImportModalState holds the dialog shown when the user picks a non-Git
// folder that contains one or more child Git repositories, letting them either
// open the parent folder as a single multi-repo workspace or batch-import
// selected child Git repositories individually.
type FolderImportModalState struct {
	Open     bool
	Root     string
	Name     string
	SubRepos []git.RepoInfo
	Selected map[string]bool
}

func (p *ChatPane) currentTab() *ChatTab {
	if len(p.Tabs) == 0 {
		return nil
	}
	if p.ActiveTab < 0 {
		p.ActiveTab = 0
	}
	if p.ActiveTab >= len(p.Tabs) {
		p.ActiveTab = len(p.Tabs) - 1
	}
	return p.Tabs[p.ActiveTab]
}

// A name chosen on a blank tab belongs to the session once the first prompt is sent.
func (tab *ChatTab) bindThread(th *Thread) {
	tab.ThreadID = th.ID
	th.CustomTitle = tab.CustomTitle
	tab.CustomTitle = ""
}

func (a *App) tabTitle(locale string, tab *ChatTab) string {
	if tab == nil {
		return i18n.T(locale, "tab.newChat")
	}
	if tab.CustomTitle != "" {
		return tab.CustomTitle
	}
	if tab.isPluginTab() {
		return a.pluginTabTitle(locale, tab)
	}
	if tab.ThreadID != "" {
		if th := a.threadByID(tab.ThreadID); th != nil {
			return th.displayTitle()
		}
	}
	if tab.NewSessionPersona != nil && strings.TrimSpace(tab.NewSessionPersona.Title) != "" {
		return strings.TrimSpace(tab.NewSessionPersona.Title)
	}
	return i18n.T(locale, "tab.newChat")
}

func (a *App) focusedPane() *ChatPane {
	if len(a.Panes) == 0 {
		p := &ChatPane{
			ID:   a.nextID("pane"),
			Tabs: []*ChatTab{a.newBlankTab()},
		}
		a.chatLayout = &paneLayout{pane: p}
		a.Panes = []*ChatPane{p}
		a.FocusedPane = 0
		return p
	}
	if a.FocusedPane < 0 || a.FocusedPane >= len(a.Panes) {
		a.FocusedPane = 0
	}
	return a.Panes[a.FocusedPane]
}

func (a *App) paneIndex(p *ChatPane) int {
	for i, cand := range a.Panes {
		if cand == p {
			return i
		}
	}
	return 0
}

func (a *App) findPaneAndTab(paneID, tabID string) (*ChatPane, int, *ChatTab) {
	for _, p := range a.Panes {
		if p.ID != paneID {
			continue
		}
		for i, tab := range p.Tabs {
			if tab.ID == tabID {
				return p, i, tab
			}
		}
	}
	return nil, -1, nil
}

func (a *App) focusPane(p *ChatPane) {
	prevFocused := a.FocusedPane
	nextFocused := a.paneIndex(p)
	a.FocusedPane = nextFocused
	if tab := p.currentTab(); tab != nil && tab.ThreadID != "" {
		a.ActiveThreadID = tab.ThreadID
		a.ActiveFileIdx = 0
		a.recordNav(tab.ThreadID)
		if nextFocused != prevFocused {
			a.setThreadUnread(a.threadByID(tab.ThreadID), false)
		}
	}
	a.markTabs()
	a.markSidebar()
	a.markDiff()
}

func (p *ChatPane) threadTabIndex(threadID string) int {
	return slices.IndexFunc(p.Tabs, func(tab *ChatTab) bool { return tab.ThreadID == threadID })
}

// openThreadInPane focuses an existing tab for threadID in pane, or replaces
// an untouched blank tab, or appends a new tab.
func (a *App) openThreadInPane(p *ChatPane, threadID string) {
	if a.InlineTitleEdit.Active && a.InlineTitleEdit.ThreadID != threadID {
		a.commitInlineRenameTopBar()
	}
	if a.ActiveThreadID != threadID && a.pluginUI.popover.Open && a.pluginUI.popover.Anchor != "sidebar" {
		a.ClosePluginPopover()
	}
	a.ShowPluginCenter = false
	a.closeWorkflowPage()
	a.FocusedPane = a.paneIndex(p)
	a.ActiveThreadID = threadID
	a.ActiveFileIdx = 0
	a.recordNav(threadID)
	if th := a.threadByID(threadID); th != nil {
		a.setThreadUnread(th, false)
	}

	if i := p.threadTabIndex(threadID); i >= 0 {
		p.ActiveTab = i
		a.Sync()
		return
	}
	if cur := p.currentTab(); cur != nil && !cur.isPluginTab() && cur.NewSessionPersona == nil && cur.ThreadID == "" && cur.NewPrompt == "" && cur.CustomTitle == "" {
		oldBlankScope := ""
		if !cur.isPluginTab() && cur.ID != "" {
			oldBlankScope = "tab:" + cur.ID
		}
		cur.ThreadID = threadID
		a.syncRightPanelSessionScope()
		if oldBlankScope != "" {
			a.disposeRightPanelScope(oldBlankScope)
		}
		a.Sync()
		return
	}
	p.Tabs = append(p.Tabs, &ChatTab{
		ID:       a.nextID("tab"),
		ThreadID: threadID,
	})
	p.ActiveTab = len(p.Tabs) - 1
	a.Sync()
}

func (a *App) newBlankTab() *ChatTab {
	prov := a.preferredAgent(a.selectableAgents()).Provider
	mode := NewSessionMainRepo
	repoIdx := 0
	if len(a.Repos) == 0 {
		mode = NewSessionQuick
	} else if th := a.activeThread(); th != nil && th.RepoID != "" {
		if idx := a.repoIndexByID(th.RepoID); idx >= 0 {
			repoIdx = idx
		}
	}
	return &ChatTab{
		ID:             a.nextID("tab"),
		NewSessionMode: mode,
		NewRepoIdx:     repoIdx,
		NewProvider:    prov,
		NewModelID:     a.defaultModelIDFor(prov),
		NewEffort:      a.defaultEffortFor(prov),
		NewMode:        a.defaultModeFor(prov),
	}
}

func (tab *ChatTab) clearWorktreeTarget() {
	if tab == nil {
		return
	}
	tab.TargetRepoID = ""
	tab.TargetBranch = ""
	tab.TargetBaseBranch = ""
	tab.TargetWorktreePath = ""
	tab.TargetIsDemo = false
}

func (a *App) openBlankTabInMode(p *ChatPane, mode NewSessionMode) *ChatTab {
	tab := a.openBlankTab(p)
	tab.NewSessionMode = mode
	tab.clearWorktreeTarget()
	return tab
}

func (a *App) openOrReuseBlankTabInMode(p *ChatPane, mode NewSessionMode) *ChatTab {
	tab := a.openOrReuseBlankTab(p)
	tab.NewSessionMode = mode
	tab.clearWorktreeTarget()
	return tab
}

// openBlankTab appends and activates a fresh "New Chat" tab inside pane.
func (a *App) openBlankTab(p *ChatPane) *ChatTab {
	if a.InlineTitleEdit.Active {
		a.commitInlineRenameTopBar()
	}
	a.ShowPluginCenter = false
	a.closeWorkflowPage()
	a.FocusedPane = a.paneIndex(p)
	tab := a.newBlankTab()
	p.Tabs = append(p.Tabs, tab)
	p.ActiveTab = len(p.Tabs) - 1
	a.markScreen()
	a.markSidebar()
	a.markTabs()
	return tab
}

// openOrReuseBlankTab focuses an existing untouched "New Chat" tab in pane when
// present, or creates a fresh one — preventing repeated "+ New Chat" clicks from
// piling up duplicate empty sessions.
func (a *App) openOrReuseBlankTab(p *ChatPane) *ChatTab {
	a.ShowPluginCenter = false
	a.closeWorkflowPage()
	a.FocusedPane = a.paneIndex(p)
	activeRepoIdx := -1
	if th := a.activeThread(); th != nil && th.RepoID != "" {
		activeRepoIdx = a.repoIndexByID(th.RepoID)
	}
	if cur := p.currentTab(); cur != nil && cur.ThreadID == "" && !cur.isPluginTab() && cur.NewSessionPersona == nil && cur.NewPrompt == "" && cur.CustomTitle == "" {
		a.markScreen()
		a.markSidebar()
		a.markTabs()
		return cur
	}
	for i, t := range p.Tabs {
		if t != nil && t.ThreadID == "" && !t.isPluginTab() && t.NewSessionPersona == nil && t.NewPrompt == "" && t.CustomTitle == "" {
			if activeRepoIdx >= 0 {
				t.NewRepoIdx = activeRepoIdx
				t.NewSessionMode = NewSessionMainRepo
			} else if len(a.Repos) == 0 {
				t.NewSessionMode = NewSessionQuick
			}
			p.ActiveTab = i
			a.markScreen()
			a.markSidebar()
			a.markTabs()
			return t
		}
	}
	return a.openBlankTab(p)
}

// closeTab removes tabIdx from pane. Closing the last tab of a split pane
// collapses that split pane; closing the last tab of the only pane leaves a
// clean blank "New Chat" tab.
func (a *App) closeTab(p *ChatPane, tabIdx int) {
	if tabIdx < 0 || tabIdx >= len(p.Tabs) {
		return
	}
	if a.InlineTitleEdit.Active && a.InlineTitleEdit.PaneID == p.ID && a.InlineTitleEdit.TabID == p.Tabs[tabIdx].ID {
		a.cancelInlineRenameTopBar()
	}
	closedTab := p.Tabs[tabIdx]
	prevThreadID := a.ActiveThreadID
	p.removeTab(tabIdx)
	if len(p.Tabs) == 0 {
		if len(a.Panes) > 1 {
			a.removePane(p)
		} else {
			p.Tabs = []*ChatTab{a.newBlankTab()}
		}
	}
	if a.paneIndex(p) == a.FocusedPane {
		a.syncActiveThreadFromFocus()
	}
	a.syncRightPanelSessionScope()
	if closedTab != nil && closedTab.ThreadID == "" && !closedTab.isPluginTab() && closedTab.ID != "" {
		a.disposeRightPanelScope("tab:" + closedTab.ID)
	}
	if a.ActiveThreadID != "" && a.ActiveThreadID != prevThreadID {
		a.setThreadUnread(a.threadByID(a.ActiveThreadID), false)
	}
	a.Sync()
}

// closeOtherTabs closes all unpinned tabs in pane except keepIdx.
func (a *App) closeOtherTabs(p *ChatPane, keepIdx int) {
	if keepIdx < 0 || keepIdx >= len(p.Tabs) {
		return
	}
	keep := p.Tabs[keepIdx]
	var remaining []*ChatTab
	var closedBlankScopes []string
	newActive := 0
	for i, tab := range p.Tabs {
		if i == keepIdx || tab.Pinned {
			if tab == keep {
				newActive = len(remaining)
			}
			remaining = append(remaining, tab)
		} else if tab != nil && tab.ThreadID == "" && !tab.isPluginTab() && tab.ID != "" {
			closedBlankScopes = append(closedBlankScopes, "tab:"+tab.ID)
		}
	}
	p.Tabs = remaining
	p.ActiveTab = newActive
	a.focusPane(p)
	for _, scope := range closedBlankScopes {
		a.disposeRightPanelScope(scope)
	}
}

// togglePinTab pins or unpins tabIdx and keeps pinned tabs grouped at the left
// edge of the tab bar while preserving the active selection.
func (a *App) togglePinTab(p *ChatPane, tabIdx int) {
	if tabIdx < 0 || tabIdx >= len(p.Tabs) {
		return
	}
	active := p.currentTab()
	p.Tabs[tabIdx].Pinned = !p.Tabs[tabIdx].Pinned

	var pinned, normal []*ChatTab
	for _, tab := range p.Tabs {
		if tab.Pinned {
			pinned = append(pinned, tab)
		} else {
			normal = append(normal, tab)
		}
	}
	p.Tabs = append(pinned, normal...)
	for i, tab := range p.Tabs {
		if tab == active {
			p.ActiveTab = i
			break
		}
	}
	a.markTabs()
}

// moveTabToSplit splits the tab's own pane in the selected direction.
func (a *App) moveTabToSplit(srcPane *ChatPane, tabIdx int, dir SplitDirection) {
	a.splitTabBeside(srcPane, tabIdx, srcPane, dir)
}

func (p *ChatPane) removeTab(idx int) *ChatTab {
	tab := p.Tabs[idx]
	p.Tabs = slices.Delete(p.Tabs, idx, idx+1)
	if idx < p.ActiveTab {
		p.ActiveTab--
	}
	p.ActiveTab = max(0, min(p.ActiveTab, len(p.Tabs)-1))
	if len(p.Tabs) == 1 && p.TabScroll != nil {
		// The previous scroll offset can hide the last tab in a narrow pane.
		p.TabScroll.ScrollTo(0, 0)
	}
	return tab
}

func (a *App) splitTabBeside(src *ChatPane, tabIdx int, dst *ChatPane, dir SplitDirection) {
	if src == nil || tabIdx < 0 || tabIdx >= len(src.Tabs) {
		return
	}
	if src != dst && len(src.Tabs) == 1 {
		// Reparent the whole pane when the dragged tab already fills it.
		a.removePane(src)
		a.splitPane(dst, src, dir)
		return
	}
	tab := src.removeTab(tabIdx)
	if len(src.Tabs) == 0 {
		src.Tabs = []*ChatTab{a.newBlankTab()}
	}
	a.splitPane(dst, &ChatPane{ID: a.nextID("pane"), Tabs: []*ChatTab{tab}}, dir)
}

func (a *App) openTabContextMenu(p *ChatPane, tab *ChatTab, anchor ui.Rect) {
	a.closeTopBarMenu()
	a.closeRepoMenu()
	a.closeSessionMenu()
	a.TabMenu = TabContextMenuState{
		Open:             true,
		PaneID:           p.ID,
		TabID:            tab.ID,
		X:                anchor.X,
		Y:                anchor.Y + anchor.H + 4,
		ShowSplitSubmenu: false,
	}
	a.markOverlays()
}

func (a *App) closeTabContextMenu() {
	a.TabMenu.Open = false
	a.TabMenu.ShowSplitSubmenu = false
	a.markOverlays()
}

func (a *App) applyCustomTitle(th *Thread, tab *ChatTab, title string) {
	trimmed := strings.TrimSpace(title)
	if th != nil {
		th.CustomTitle = trimmed
		bumpSig(th.sessionRev)
		a.events().ThreadUpdated(th.ID)
		a.markSidebar()
	} else if tab != nil {
		tab.CustomTitle = trimmed
	}
	a.SaveSettings()
	a.markTabs()
}

func (a *App) startRenameThread(th *Thread) {
	if th == nil {
		return
	}
	a.cancelInlineRenameTopBar()
	a.closeSessionMenu()
	a.closeTabContextMenu()
	a.closeTopBarMenu()
	a.RenameTab = RenameTabState{
		Open:     true,
		ThreadID: th.ID,
		Draft:    th.displayTitle(),
	}
	a.markOverlays()
}

func (a *App) startRenameTab(locale string, p *ChatPane, tab *ChatTab) {
	if p == nil || tab == nil {
		return
	}
	a.cancelInlineRenameTopBar()
	a.closeTabContextMenu()
	a.closeSessionMenu()
	a.RenameTab = RenameTabState{
		Open:     true,
		PaneID:   p.ID,
		TabID:    tab.ID,
		ThreadID: tab.ThreadID,
		Draft:    a.tabTitle(locale, tab),
	}
	a.markOverlays()
}

func (a *App) commitRenameTab() {
	if !a.RenameTab.Open {
		return
	}
	var (
		tab *ChatTab
		th  *Thread
	)
	if a.RenameTab.PaneID != "" && a.RenameTab.TabID != "" {
		_, _, tab = a.findPaneAndTab(a.RenameTab.PaneID, a.RenameTab.TabID)
	}
	if a.RenameTab.ThreadID != "" {
		th = a.threadByID(a.RenameTab.ThreadID)
	}
	if th == nil && tab != nil && tab.ThreadID != "" {
		th = a.threadByID(tab.ThreadID)
	}
	if th != nil || tab != nil {
		a.applyCustomTitle(th, tab, a.RenameTab.Draft)
	}
	a.RenameTab.Open = false
	a.markTabs()
	a.markOverlays()
}

func (a *App) isInlineEditingTopBar(p *ChatPane, tab *ChatTab) bool {
	return a.InlineTitleEdit.Active && p != nil && tab != nil &&
		a.InlineTitleEdit.PaneID == p.ID && a.InlineTitleEdit.TabID == tab.ID
}

func (a *App) startInlineRenameTopBar(p *ChatPane, tab *ChatTab) {
	if p == nil || tab == nil || tab.isPluginTab() {
		return
	}
	a.closeTabContextMenu()
	a.closeSessionMenu()
	a.closeTopBarMenu()

	cur := a.tabTitle(a.lang(), tab)
	draft := cur
	if tab.ThreadID == "" && tab.CustomTitle == "" {
		draft = ""
	}
	a.InlineTitleEdit = InlineTitleEditState{
		Active:   true,
		PaneID:   p.ID,
		TabID:    tab.ID,
		ThreadID: tab.ThreadID,
		Draft:    draft,
		Original: cur,
	}
	if a.sig.inlineTitleDraft != nil {
		a.sig.inlineTitleDraft.Set(draft)
	}
	if a.sig.inlineTitleActive != nil {
		a.sig.inlineTitleActive.Set(true)
	}
	a.markTabs()
}

func (a *App) commitInlineRenameTopBar() {
	if !a.InlineTitleEdit.Active {
		return
	}
	st := a.InlineTitleEdit
	raw := st.Draft
	if a.sig.inlineTitleDraft != nil {
		raw = a.sig.inlineTitleDraft.Peek()
	}
	a.InlineTitleEdit = InlineTitleEditState{}
	if a.sig.inlineTitleActive != nil {
		a.sig.inlineTitleActive.Set(false)
	}

	trimmed := strings.TrimSpace(raw)
	if trimmed != "" && trimmed != st.Original {
		var (
			tab *ChatTab
			th  *Thread
		)
		if st.PaneID != "" && st.TabID != "" {
			_, _, tab = a.findPaneAndTab(st.PaneID, st.TabID)
		}
		if st.ThreadID != "" {
			th = a.threadByID(st.ThreadID)
		}
		if th == nil && tab != nil && tab.ThreadID != "" {
			th = a.threadByID(tab.ThreadID)
		}
		if th != nil || tab != nil {
			a.applyCustomTitle(th, tab, trimmed)
		}
	}
	a.markTabs()
}

func (a *App) cancelInlineRenameTopBar() {
	if !a.InlineTitleEdit.Active {
		return
	}
	a.InlineTitleEdit = InlineTitleEditState{}
	if a.sig.inlineTitleActive != nil {
		a.sig.inlineTitleActive.Set(false)
	}
	a.markTabs()
}

func (a *App) syncActiveThreadFromFocus() {
	p := a.focusedPane()
	if tab := p.currentTab(); tab != nil && tab.ThreadID != "" {
		a.ActiveThreadID = tab.ThreadID
		a.ActiveFileIdx = 0
	}
}

func (a *App) setThreadUnread(th *Thread, unread bool) {
	if th == nil {
		return
	}
	if th.Unread == unread {
		if unread {
			th.manualUnread = true
		} else {
			th.manualUnread = false
		}
		return
	}
	th.Unread = unread
	th.manualUnread = unread
	// Bump only the thread's turn signal so fine-grained unread watchers update
	// without rebuilding the sidebar or tab strip mid-click.
	bumpSig(th.turnRev)
	a.syncDockBadge()
	if !th.IsDemo {
		a.SaveSettings()
	}
	a.events().ThreadUpdated(th.ID)
}

// markThreadUnreadAuto flags a background thread as unread when it is not
// currently visible, preserving any explicit manual unread flag.
func (a *App) markThreadUnreadAuto(th *Thread, persist, publish bool) {
	if th == nil || a.threadIsVisible(th.ID) {
		return
	}
	if th.Unread {
		return
	}
	th.Unread = true
	th.manualUnread = false
	bumpSig(th.turnRev)
	a.syncDockBadge()
	if persist && !th.IsDemo {
		// Background approvals and questions change the reply as well as the unread flag.
		a.saveThreads(th)
	}
	if publish {
		a.events().ThreadUpdated(th.ID)
	}
}

// clearAutoUnreadVisibleThreads clears background-generated unread badges on
// tabs currently visible in the foreground while preserving explicit manual
// "Mark as unread" flags.
func (a *App) clearAutoUnreadVisibleThreads() {
	if a.windowActive == nil || !a.windowActive.Get() || a.ShowSettings || a.ShowOnboarding {
		return
	}
	for _, pane := range a.Panes {
		tab := pane.currentTab()
		if tab == nil || tab.ThreadID == "" {
			continue
		}
		if th := a.threadByID(tab.ThreadID); th != nil && th.Unread && !th.manualUnread {
			a.setThreadUnread(th, false)
		}
	}
}

func (a *App) threadIsVisible(id string) bool {
	if a.windowActive == nil || !a.windowActive.Get() || a.ShowSettings || a.ShowOnboarding {
		return false
	}
	for _, pane := range a.Panes {
		if tab := pane.currentTab(); tab != nil && tab.ThreadID == id {
			return true
		}
	}
	return false
}

func (a *App) threadByID(id string) *Thread {
	for _, t := range a.Threads {
		if t.ID == id {
			return t
		}
	}
	return nil
}

func (a *App) activeTab() *ChatTab {
	return a.focusedPane().currentTab()
}

func (a *App) findPaneByID(paneID string) *ChatPane {
	for _, p := range a.Panes {
		if p.ID == paneID {
			return p
		}
	}
	return nil
}

// paneDropZoneFor maps normalized pointer coordinates (0..1) inside a chat pane
// body to a 4-direction split edge or center pane move. Using minimum edge
// distance gives deterministic diagonal tie-breaking at all four corners.
func paneDropZoneFor(nx, ny float32, canDropCenter bool) paneDropZone {
	if nx < 0 || nx > 1 || ny < 0 || ny > 1 {
		return dropZoneNone
	}
	const edgeBand float32 = 0.28
	dLeft := nx
	dRight := 1 - nx
	dTop := ny
	dBottom := 1 - ny

	minD := dRight
	zone := dropZoneSplitRight
	if dLeft < minD {
		minD = dLeft
		zone = dropZoneSplitLeft
	}
	if dBottom < minD {
		minD = dBottom
		zone = dropZoneSplitDown
	}
	if dTop < minD {
		minD = dTop
		zone = dropZoneSplitUp
	}
	if minD < edgeBand {
		return zone
	}
	if canDropCenter {
		return dropZoneCenter
	}
	return dropZoneNone
}

// resolveTabInsertIndex clamps rawIdx to the pinned/unpinned group boundary in
// dstPane so drag-reordering never interleaves pinned and normal tabs, and
// reports whether dropping at rawIdx would leave the tab unchanged.
func (a *App) resolveTabInsertIndex(dstPane *ChatPane, srcPaneID, srcTabID string, rawIdx int) (int, bool) {
	if dstPane == nil {
		return 0, true
	}
	srcPane, srcIdx, srcTab := a.findPaneAndTab(srcPaneID, srcTabID)
	if srcPane == nil || srcTab == nil {
		return 0, true
	}

	pinnedCount := 0
	for _, tab := range dstPane.Tabs {
		if tab.Pinned {
			pinnedCount++
		}
	}
	idx := max(0, min(rawIdx, len(dstPane.Tabs)))
	if srcTab.Pinned {
		idx = min(idx, pinnedCount)
	} else {
		idx = max(idx, pinnedCount)
	}

	if srcPane == dstPane && (idx == srcIdx || idx == srcIdx+1) {
		return idx, true
	}
	return idx, false
}

// moveTabToPaneAt reorders a tab within its pane or moves it into another pane
// at rawIdx, collapsing the source split pane if it becomes empty.
func (a *App) moveTabToPaneAt(srcPaneID, srcTabID, dstPaneID string, rawIdx int) {
	dstPane := a.findPaneByID(dstPaneID)
	srcPane, srcIdx, srcTab := a.findPaneAndTab(srcPaneID, srcTabID)
	if dstPane == nil || srcPane == nil || srcTab == nil {
		return
	}
	finalIdx, noOp := a.resolveTabInsertIndex(dstPane, srcPaneID, srcTabID, rawIdx)
	if noOp {
		return
	}

	if srcPane == dstPane {
		targetIdx := finalIdx
		if srcIdx < targetIdx {
			targetIdx--
		}
		dstPane.Tabs = slices.Delete(dstPane.Tabs, srcIdx, srcIdx+1)
		dstPane.Tabs = slices.Insert(dstPane.Tabs, targetIdx, srcTab)
		dstPane.ActiveTab = targetIdx
		a.focusPane(dstPane)
		return
	}

	srcPane.removeTab(srcIdx)
	dstPane.Tabs = slices.Insert(dstPane.Tabs, finalIdx, srcTab)
	dstPane.ActiveTab = finalIdx
	if finalIdx < len(dstPane.Tabs)-1 {
		// Prevent renderTabBar from auto-scrolling to the far right when inserting
		// a cross-pane tab before the end of an overflowing tab strip.
		dstPane.LastTabCount = len(dstPane.Tabs)
	}

	if len(srcPane.Tabs) == 0 {
		a.removePane(srcPane)
	}
	a.focusPane(dstPane)
	a.Sync()
}

func (a *App) isPaneDropNoOp(srcPaneID, srcTabID string, dstPane *ChatPane, zone paneDropZone) bool {
	if dstPane == nil || zone == dropZoneNone {
		return true
	}
	srcPane, _, srcTab := a.findPaneAndTab(srcPaneID, srcTabID)
	if srcPane == nil || srcTab == nil {
		return true
	}
	if zone == dropZoneCenter {
		return srcPane == dstPane
	}
	if srcPane == dstPane || len(srcPane.Tabs) != 1 {
		return false
	}
	// Dropping a whole pane back onto its own divider preserves the resized ratio.
	first, second := dstPane, srcPane
	if zone == dropZoneSplitLeft || zone == dropZoneSplitUp {
		first, second = second, first
	}
	return a.chatLayout.separates(first, second, zone == dropZoneSplitUp || zone == dropZoneSplitDown)
}

func (a *App) dropTabOnPane(srcPaneID, srcTabID string, dstPane *ChatPane, zone paneDropZone) {
	if a.isPaneDropNoOp(srcPaneID, srcTabID, dstPane, zone) {
		return
	}
	if zone == dropZoneCenter {
		a.moveTabToPaneAt(srcPaneID, srcTabID, dstPane.ID, len(dstPane.Tabs))
		return
	}
	srcPane, srcIdx, _ := a.findPaneAndTab(srcPaneID, srcTabID)
	if srcPane == nil {
		return
	}

	var dir SplitDirection
	switch zone {
	case dropZoneSplitRight:
		dir = SplitRight
	case dropZoneSplitLeft:
		dir = SplitLeft
	case dropZoneSplitDown:
		dir = SplitDown
	case dropZoneSplitUp:
		dir = SplitUp
	default:
		return
	}

	a.splitTabBeside(srcPane, srcIdx, dstPane, dir)
}

func (a *App) applyTabDrop(act tabDropAction) {
	if act.InsertIdx >= 0 {
		a.moveTabToPaneAt(act.SrcPaneID, act.SrcTabID, act.DstPaneID, act.InsertIdx)
		a.Sync()
		return
	}
	dstPane := a.findPaneByID(act.DstPaneID)
	a.dropTabOnPane(act.SrcPaneID, act.SrcTabID, dstPane, act.Zone)
	a.Sync()
}

// removeThreadFromTabs cleans up tabs referencing a deleted worktree thread.
func (a *App) removeThreadFromTabs(threadID string) {
	for i := len(a.Panes) - 1; i >= 0; i-- {
		p := a.Panes[i]
		for j := len(p.Tabs) - 1; j >= 0; j-- {
			if p.Tabs[j].ThreadID == threadID {
				a.closeTab(p, j)
				if i >= len(a.Panes) {
					break
				}
			}
		}
	}
	if threadID != "" {
		a.disposeRightPanelScope("thread:" + threadID)
	}
}
