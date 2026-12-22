package mycodeui

import (
	"fmt"
	"path/filepath"
	"strings"

	"mycode/internal/git"

	"github.com/egoist/mygo/ui"
)

// RightPanelKind identifies the panel hosted inside a RightPanelTab.
type RightPanelKind string

const (
	RightPanelBrowser  RightPanelKind = "browser"
	RightPanelTerminal RightPanelKind = "terminal"
	RightPanelFiles    RightPanelKind = "files"
	RightPanelDevice   RightPanelKind = "device"
	RightPanelDiff     RightPanelKind = "diff"
	RightPanelPR       RightPanelKind = "pr"
	RightPanelPreview  RightPanelKind = "preview"
	RightPanelPlugin   RightPanelKind = "plugin"
)

// RightPanelTab represents a single open tab inside MyCode's right-hand panel host.
type RightPanelTab struct {
	ID              string
	Kind            RightPanelKind
	Title           string
	InstanceNum     int
	PluginID        string
	PluginPanelID   string
	PRURL           string
	PRThreadID      string
	FilePath        string
	RelPath         string
	PreviewFile     *DiffFile
	Preview         *rightPreviewState
	Activity        *browserPreviewRef
	activityChatPct float32
	MarkdownMode    bool

	Browser *rightBrowserTabState
	Term    *rightTerminalTabState
	Device  *rightDeviceTabState
}

type closedRightPanelTab struct {
	Kind          RightPanelKind
	URL           string
	FilePath      string
	RelPath       string
	PluginID      string
	PluginPanelID string
}

// rightPanelSession stores the per-session right-hand panel state bound to a
// single thread, blank new-chat tab, or plugin page tab so switching sessions
// isolates panel visibility and open tabs cleanly.
type rightPanelSession struct {
	Visible            bool
	Expanded           bool
	ShowLauncher       bool
	Tabs               []*RightPanelTab
	ActiveTabID        string
	ClosedStack        []closedRightPanelTab
	ShowDiff           bool
	ActiveInspectorKey string
}

func (s *rightPanelSession) isEmpty() bool {
	return s == nil || (!s.Visible && !s.Expanded && !s.ShowLauncher && len(s.Tabs) == 0 && len(s.ClosedStack) == 0 && !s.ShowDiff && s.ActiveInspectorKey == "")
}

// RightPanelState holds the shell state for the collapsible, expandable right sidebar.
type RightPanelState struct {
	Visible      bool
	Expanded     bool
	ShowLauncher bool
	Tabs         []*RightPanelTab
	ActiveTabID  string
	ClosedStack  []closedRightPanelTab

	AddMenuOpen   bool
	AddMenuAnchor ui.Rect
	TabMenuOpen   bool
	TabMenuTabID  string
	TabMenuAnchor ui.Rect

	tabScroll *ui.ScrollState
	nextSeq   int

	// Per-session right panel binding: switching conversations saves the outgoing
	// session's panel state and restores the incoming session's panel state.
	activeScope string
	sessions    map[string]*rightPanelSession

	// Bridge tracking so legacy direct mutations of App.ShowDiff / prs.panel /
	// pluginUI.activeInspectorKey stay seamlessly synchronized with RightPanelState.
	lastSyncedShowDiff        bool
	lastSyncedActiveInspector string
	lastSyncedPRURL           string
	deviceMirrorVisible       bool
}

func (a *App) rightPanelScopeKey() string {
	if tab := a.activeTab(); tab != nil {
		if tab.ThreadID != "" {
			return "thread:" + tab.ThreadID
		}
		if tab.isPluginTab() {
			return "plugin:" + tab.PluginID + ":" + tab.PluginRoute
		}
		if tab.ID != "" {
			return "tab:" + tab.ID
		}
	}
	if a.ActiveThreadID != "" {
		return "thread:" + a.ActiveThreadID
	}
	return "default"
}

func (a *App) captureCurrentRightPanelSession() *rightPanelSession {
	return &rightPanelSession{
		Visible:            a.RightPanel.Visible,
		Expanded:           a.RightPanel.Expanded,
		ShowLauncher:       a.RightPanel.ShowLauncher,
		Tabs:               a.RightPanel.Tabs,
		ActiveTabID:        a.RightPanel.ActiveTabID,
		ClosedStack:        a.RightPanel.ClosedStack,
		ShowDiff:           a.RightPanel.lastSyncedShowDiff,
		ActiveInspectorKey: a.RightPanel.lastSyncedActiveInspector,
	}
}

func (a *App) disposeRightPanelSessionTabs(tabs []*RightPanelTab) {
	for _, tab := range tabs {
		a.destroyRightBrowserTab(tab)
		a.destroyRightTerminalTab(tab)
	}
}

// syncRightPanelSessionScope binds RightPanelState to the currently focused
// conversation session. When the active session changes, the outgoing session's
// open panels are snapshotted and the incoming session's panels are restored.
func (a *App) syncRightPanelSessionScope() {
	curScope := a.rightPanelScopeKey()
	prevScope := a.RightPanel.activeScope
	if prevScope == "" {
		a.RightPanel.activeScope = curScope
		return
	}
	if prevScope == curScope {
		return
	}
	if a.RightPanel.sessions == nil {
		a.RightPanel.sessions = make(map[string]*rightPanelSession)
	}

	// Snapshot the outgoing session using last-synced ShowDiff/Inspector so any
	// pending external ShowDiff mutation made alongside switching threads applies
	// to the incoming session rather than leaking onto the outgoing one.
	prevSnap := a.captureCurrentRightPanelSession()
	if prevSnap.isEmpty() {
		delete(a.RightPanel.sessions, prevScope)
	} else {
		a.RightPanel.sessions[prevScope] = prevSnap
	}

	menusWereOpen := a.RightPanel.AddMenuOpen || a.RightPanel.TabMenuOpen
	a.RightPanel.AddMenuOpen = false
	a.RightPanel.TabMenuOpen = false
	a.RightPanel.TabMenuTabID = ""

	showDiffPending := a.ShowDiff != a.RightPanel.lastSyncedShowDiff
	inspectorPending := a.pluginUI.activeInspectorKey != a.RightPanel.lastSyncedActiveInspector

	next := a.RightPanel.sessions[curScope]
	delete(a.RightPanel.sessions, curScope)
	if next == nil {
		next = &rightPanelSession{}
	}

	a.RightPanel.Visible = next.Visible
	a.RightPanel.Expanded = next.Expanded
	a.RightPanel.ShowLauncher = next.ShowLauncher
	a.RightPanel.Tabs = next.Tabs
	a.RightPanel.ActiveTabID = next.ActiveTabID
	a.RightPanel.ClosedStack = next.ClosedStack
	a.RightPanel.activeScope = curScope

	if !showDiffPending {
		a.ShowDiff = next.ShowDiff
	}
	if !inspectorPending {
		a.pluginUI.activeInspectorKey = next.ActiveInspectorKey
	}
	a.RightPanel.lastSyncedShowDiff = next.ShowDiff
	a.RightPanel.lastSyncedActiveInspector = next.ActiveInspectorKey
	a.RightPanel.lastSyncedPRURL = ""

	a.syncActiveTabShowTray()
	a.syncDeviceMirrorVisibility()
	if a.canSyncSignals() {
		bumpSig(a.sig.rightPanelRev)
		bumpSig(a.sig.diffRev)
		if menusWereOpen {
			bumpSig(a.sig.overlayRev)
		}
	}
}

// migrateRightPanelScope transfers a blank tab's right panel state to the newly
// created thread when the user sends their first prompt from that tab.
func (a *App) migrateRightPanelScope(fromScope, toScope string) {
	if fromScope == "" || toScope == "" || fromScope == toScope {
		return
	}
	if a.RightPanel.activeScope == fromScope {
		a.RightPanel.activeScope = toScope
		if a.RightPanel.sessions != nil {
			delete(a.RightPanel.sessions, fromScope)
			if stale, ok := a.RightPanel.sessions[toScope]; ok {
				a.disposeRightPanelSessionTabs(stale.Tabs)
				delete(a.RightPanel.sessions, toScope)
			}
		}
		return
	}
	if a.RightPanel.sessions != nil {
		if snap, ok := a.RightPanel.sessions[fromScope]; ok {
			delete(a.RightPanel.sessions, fromScope)
			if stale, exists := a.RightPanel.sessions[toScope]; exists {
				a.disposeRightPanelSessionTabs(stale.Tabs)
			}
			if !snap.isEmpty() {
				a.RightPanel.sessions[toScope] = snap
			} else {
				delete(a.RightPanel.sessions, toScope)
			}
		}
	}
}

// disposeRightPanelScope tears down live resources (WebViews, PTYs) and removes
// stored right panel state for a deleted thread or discarded blank tab.
func (a *App) disposeRightPanelScope(scope string) {
	if scope == "" {
		return
	}
	if a.RightPanel.activeScope == scope {
		a.disposeRightPanelSessionTabs(a.RightPanel.Tabs)
		a.RightPanel.Visible = false
		a.RightPanel.Expanded = false
		a.RightPanel.ShowLauncher = false
		a.RightPanel.Tabs = nil
		a.RightPanel.ActiveTabID = ""
		a.RightPanel.ClosedStack = nil
		a.ShowDiff = false
		a.pluginUI.activeInspectorKey = ""
		a.RightPanel.lastSyncedShowDiff = false
		a.RightPanel.lastSyncedActiveInspector = ""
		a.RightPanel.lastSyncedPRURL = ""
		a.RightPanel.activeScope = a.rightPanelScopeKey()
		a.syncDeviceMirrorVisibility()
		if a.canSyncSignals() {
			bumpSig(a.sig.rightPanelRev)
			bumpSig(a.sig.diffRev)
		}
		return
	}
	if a.RightPanel.sessions != nil {
		if snap, ok := a.RightPanel.sessions[scope]; ok {
			a.disposeRightPanelSessionTabs(snap.Tabs)
			delete(a.RightPanel.sessions, scope)
		}
	}
}

func (a *App) ensureRightPanelScroll() *ui.ScrollState {
	if a.RightPanel.tabScroll == nil {
		a.RightPanel.tabScroll = ui.NewScrollState()
	}
	return a.RightPanel.tabScroll
}

func (a *App) nextRightPanelTabID(kind RightPanelKind) string {
	a.RightPanel.nextSeq++
	return fmt.Sprintf("rp-%s-%d", kind, a.RightPanel.nextSeq)
}

func (a *App) isRightPanelVisible() bool {
	return a.RightPanel.Visible
}

func (a *App) isRightPanelExpanded() bool {
	return a.RightPanel.Visible && a.RightPanel.Expanded
}

func (a *App) isRightPanelLauncherVisible() bool {
	return a.RightPanel.Visible && (a.RightPanel.ShowLauncher || len(a.RightPanel.Tabs) == 0)
}

func (a *App) activeRightPanelTab() *RightPanelTab {
	if a.RightPanel.ActiveTabID != "" {
		for _, t := range a.RightPanel.Tabs {
			if t.ID == a.RightPanel.ActiveTabID {
				return t
			}
		}
	}
	if len(a.RightPanel.Tabs) > 0 {
		a.RightPanel.ActiveTabID = a.RightPanel.Tabs[0].ID
		return a.RightPanel.Tabs[0]
	}
	return nil
}

func (a *App) findRightPanelTab(id string) *RightPanelTab {
	for _, t := range a.RightPanel.Tabs {
		if t.ID == id {
			return t
		}
	}
	return nil
}

func (a *App) findRightPanelTabByKind(kind RightPanelKind) *RightPanelTab {
	for _, t := range a.RightPanel.Tabs {
		if t.Kind == kind {
			return t
		}
	}
	return nil
}

func (a *App) hasRightPanelKind(kind RightPanelKind) bool {
	if kind == RightPanelFiles {
		for _, t := range a.RightPanel.Tabs {
			if t.Kind == RightPanelFiles || a.isFileExplorerPluginTab(t) {
				return true
			}
		}
		return false
	}
	if kind == RightPanelDevice {
		for _, t := range a.RightPanel.Tabs {
			if t.Kind == RightPanelDevice || a.isDeviceMirrorPluginTab(t) {
				return true
			}
		}
		return false
	}
	return a.findRightPanelTabByKind(kind) != nil
}

func (a *App) nextRightPanelInstanceNum(kind RightPanelKind) int {
	used := make(map[int]bool)
	for _, t := range a.RightPanel.Tabs {
		if t.Kind == kind {
			n := t.InstanceNum
			if n <= 0 {
				n = 1
			}
			used[n] = true
		}
	}
	for n := 1; ; n++ {
		if !used[n] {
			return n
		}
	}
}

func (a *App) rightPanelTabIcon(tab *RightPanelTab) *ui.SVG {
	if a.isFileExplorerPluginTab(tab) {
		return icons.folderTree
	}
	if a.isDeviceMirrorPluginTab(tab) {
		return icons.smartphone
	}
	if tab == nil {
		return icons.panelRight
	}
	return a.rightPanelKindIcon(tab.Kind)
}

func (a *App) rightPanelKindIcon(kind RightPanelKind) *ui.SVG {
	switch kind {
	case RightPanelBrowser:
		return icons.globe
	case RightPanelTerminal:
		return icons.terminalBox
	case RightPanelFiles:
		return icons.folderTree
	case RightPanelDevice:
		return icons.smartphone
	case RightPanelDiff:
		return icons.file
	case RightPanelPR:
		return icons.pullRequest
	case RightPanelPreview:
		return icons.fileCode
	case RightPanelPlugin:
		return icons.sparkles
	default:
		return icons.panelRight
	}
}

func (a *App) rightPanelTabTitle(tab *RightPanelTab) string {
	if tab == nil {
		return ""
	}
	switch tab.Kind {
	case RightPanelBrowser:
		if tab.Browser != nil && strings.TrimSpace(tab.Browser.PageTitle) != "" {
			return strings.TrimSpace(tab.Browser.PageTitle)
		}
		base := a.t("rightPanel.browser")
		if tab.InstanceNum > 1 {
			return fmt.Sprintf("%s %d", base, tab.InstanceNum)
		}
		return base
	case RightPanelTerminal:
		base := a.t("rightPanel.terminal")
		if tab.InstanceNum > 1 {
			return fmt.Sprintf("%s %d", base, tab.InstanceNum)
		}
		return base
	case RightPanelFiles:
		return a.t("rightPanel.files")
	case RightPanelDevice:
		return a.t("rightPanel.device")
	case RightPanelDiff:
		th := a.activeThread()
		if th != nil && !a.threadHasGitDiffs(th) && a.activePreviewFile() != nil {
			return a.t("diff.preview")
		}
		return a.t("diff.changes")
	case RightPanelPR:
		if _, num, ok := git.ParseGitHubPR(tab.PRURL); ok && num != "" {
			return "PR #" + num
		}
		return a.t("rightPanel.pr")
	case RightPanelPreview:
		if tab.Activity != nil {
			return a.t("browser.title")
		}
		if tab.Title != "" {
			return tab.Title
		}
		if tab.FilePath != "" {
			return filepath.Base(tab.FilePath)
		}
		return a.t("diff.preview")
	case RightPanelPlugin:
		if p := a.findInspectorPanelByKey(inspectorPanelKey(tab.PluginID, tab.PluginPanelID)); p != nil {
			return p.Title.Resolve(a.lang(), p.ID)
		}
		if tab.Title != "" {
			return tab.Title
		}
		return tab.PluginPanelID
	default:
		return tab.Title
	}
}

func (a *App) markRightPanel() {
	a.syncActiveTabShowTray()
	a.syncDeviceMirrorVisibility()
	if !a.canSyncSignals() {
		return
	}
	a.syncScalarSignals()
	bumpSig(a.sig.rightPanelRev)
	bumpSig(a.sig.tabsRev)
	bumpSig(a.sig.diffRev)
}

func (a *App) closeRightPanelMenus() {
	changed := a.RightPanel.AddMenuOpen || a.RightPanel.TabMenuOpen
	a.RightPanel.AddMenuOpen = false
	a.RightPanel.TabMenuOpen = false
	a.RightPanel.TabMenuTabID = ""
	if changed {
		a.markOverlays()
	}
}

// ToggleRightPanel toggles visibility of the right-hand panel host (⌘⇧B).
func (a *App) ToggleRightPanel() {
	if a.ShowOnboarding {
		return
	}
	if a.ShowSettings {
		a.closeSettings()
	}
	a.syncRightPanelSessionScope()
	a.closeRightPanelMenus()
	if a.RightPanel.Visible {
		a.RightPanel.Visible = false
		a.RightPanel.Expanded = false
		a.RightPanel.ShowLauncher = false
		if active := a.activeRightPanelTab(); active != nil && (active.Kind == RightPanelDiff || active.Kind == RightPanelPR || active.Kind == RightPanelPlugin) {
			a.ShowDiff = false
			a.RightPanel.lastSyncedShowDiff = false
		}
	} else {
		a.RightPanel.Visible = true
		if len(a.RightPanel.Tabs) == 0 {
			a.RightPanel.ShowLauncher = true
		} else {
			a.RightPanel.ShowLauncher = false
			if active := a.activeRightPanelTab(); active != nil {
				a.syncShowDiffForActiveTab(active)
			}
		}
	}
	a.markRightPanel()
	a.markScreen()
}

// ShowRightPanelLauncher reveals the right sidebar on the 4-item empty-state launcher (⌥⌘T).
func (a *App) ShowRightPanelLauncher() {
	if a.ShowOnboarding {
		return
	}
	if a.ShowSettings {
		a.closeSettings()
	}
	a.syncRightPanelSessionScope()
	a.closeRightPanelMenus()
	a.RightPanel.Visible = true
	a.RightPanel.ShowLauncher = true
	a.markRightPanel()
	a.markScreen()
}

// SetRightPanelVisible explicitly shows or hides the right panel host.
func (a *App) SetRightPanelVisible(visible bool) {
	if a.RightPanel.Visible == visible {
		return
	}
	a.ToggleRightPanel()
}

// ToggleRightPanelExpanded switches between side-by-side split and full-width expanded mode.
func (a *App) ToggleRightPanelExpanded() {
	a.syncRightPanelSessionScope()
	if !a.RightPanel.Visible {
		return
	}
	a.closeRightPanelMenus()
	a.RightPanel.Expanded = !a.RightPanel.Expanded
	a.markRightPanel()
	a.markScreen()
}

// OpenRightPanel activates an existing panel of kind (if present) or creates a new one.
func (a *App) OpenRightPanel(kind RightPanelKind) *RightPanelTab {
	if a.ShowOnboarding {
		return nil
	}
	if a.ShowSettings {
		a.closeSettings()
	}
	a.syncRightPanelSessionScope()
	a.closeRightPanelMenus()
	if kind == RightPanelTerminal && a.isBottomTerminalMode() {
		if a.isRightPanelLauncherVisible() && len(a.RightPanel.Tabs) == 0 {
			a.RightPanel.Visible = false
			a.RightPanel.ShowLauncher = false
			a.markRightPanel()
		}
		return a.OpenBottomTerminal()
	}
	a.RightPanel.Visible = true
	a.RightPanel.ShowLauncher = false

	if kind == RightPanelFiles && a.hasActiveFileExplorerPlugin() {
		return a.openRightPanelPlugin(fileExplorerPluginID, fileExplorerPanelID)
	}
	if kind == RightPanelDevice && a.hasActiveDeviceMirrorPlugin() {
		return a.openRightPanelPlugin(deviceMirrorPluginID, deviceMirrorPanelID)
	}
	if existing := a.findRightPanelTabByKind(kind); existing != nil {
		a.activateRightPanelTab(existing.ID)
		return existing
	}
	return a.OpenNewRightPanel(kind)
}

// OpenNewRightPanel creates a fresh tab for multi-instance kinds (Browser, Terminal)
// or activates/creates singleton kinds (Files, Device, Diff).
func (a *App) OpenNewRightPanel(kind RightPanelKind) *RightPanelTab {
	if a.ShowOnboarding {
		return nil
	}
	if a.ShowSettings {
		a.closeSettings()
	}
	a.syncRightPanelSessionScope()
	a.closeRightPanelMenus()
	if kind == RightPanelTerminal && a.isBottomTerminalMode() {
		if a.isRightPanelLauncherVisible() && len(a.RightPanel.Tabs) == 0 {
			a.RightPanel.Visible = false
			a.RightPanel.ShowLauncher = false
			a.markRightPanel()
		}
		return a.OpenNewBottomTerminal()
	}
	a.RightPanel.Visible = true
	a.RightPanel.ShowLauncher = false

	switch kind {
	case RightPanelFiles:
		if a.hasActiveFileExplorerPlugin() {
			return a.openRightPanelPlugin(fileExplorerPluginID, fileExplorerPanelID)
		}
		if existing := a.findRightPanelTabByKind(kind); existing != nil {
			a.activateRightPanelTab(existing.ID)
			return existing
		}
	case RightPanelDevice:
		if a.hasActiveDeviceMirrorPlugin() {
			return a.openRightPanelPlugin(deviceMirrorPluginID, deviceMirrorPanelID)
		}
		if existing := a.findRightPanelTabByKind(kind); existing != nil {
			a.activateRightPanelTab(existing.ID)
			return existing
		}
	case RightPanelDiff:
		if existing := a.findRightPanelTabByKind(kind); existing != nil {
			a.activateRightPanelTab(existing.ID)
			return existing
		}
	}

	tab := &RightPanelTab{
		ID:          a.nextRightPanelTabID(kind),
		Kind:        kind,
		InstanceNum: a.nextRightPanelInstanceNum(kind),
	}
	switch kind {
	case RightPanelBrowser:
		tab.Browser = &rightBrowserTabState{}
	case RightPanelTerminal:
		a.initRightTerminalTab(tab)
	case RightPanelDevice:
		tab.Device = &rightDeviceTabState{}
		a.refreshRightDeviceTab(tab, false)
	}

	a.RightPanel.Tabs = append(a.RightPanel.Tabs, tab)
	a.RightPanel.ActiveTabID = tab.ID
	a.syncShowDiffForActiveTab(tab)
	a.markRightPanel()
	a.markScreen()
	return tab
}

func (a *App) openRightPanelDiff() *RightPanelTab {
	a.syncRightPanelSessionScope()
	a.pluginUI.activeInspectorKey = ""
	a.RightPanel.lastSyncedActiveInspector = ""
	a.RightPanel.Visible = true
	a.RightPanel.ShowLauncher = false
	tab := a.findRightPanelTabByKind(RightPanelDiff)
	if tab == nil {
		tab = &RightPanelTab{
			ID:   a.nextRightPanelTabID(RightPanelDiff),
			Kind: RightPanelDiff,
		}
		a.RightPanel.Tabs = append(a.RightPanel.Tabs, tab)
	}
	a.RightPanel.ActiveTabID = tab.ID
	a.ShowDiff = true
	a.RightPanel.lastSyncedShowDiff = true
	a.markRightPanel()
	a.markScreen()
	return tab
}

func (a *App) openRightPanelPR(th *Thread, rawURL string) *RightPanelTab {
	if th == nil || strings.TrimSpace(rawURL) == "" {
		return nil
	}
	a.syncRightPanelSessionScope()
	a.RightPanel.Visible = true
	a.RightPanel.ShowLauncher = false
	tab := a.findRightPanelTabByKind(RightPanelPR)
	if tab == nil {
		tab = &RightPanelTab{
			ID:   a.nextRightPanelTabID(RightPanelPR),
			Kind: RightPanelPR,
		}
		a.RightPanel.Tabs = append(a.RightPanel.Tabs, tab)
	}
	tab.PRURL = rawURL
	tab.PRThreadID = th.ID
	a.RightPanel.ActiveTabID = tab.ID
	a.RightPanel.lastSyncedPRURL = rawURL
	a.ShowDiff = true
	a.RightPanel.lastSyncedShowDiff = true
	a.markRightPanel()
	a.markScreen()
	return tab
}

func (a *App) openRightPanelPlugin(pluginID, panelID string) *RightPanelTab {
	a.syncRightPanelSessionScope()
	a.RightPanel.Visible = true
	a.RightPanel.ShowLauncher = false
	for _, existing := range a.RightPanel.Tabs {
		if existing.Kind == RightPanelPlugin && existing.PluginID == pluginID && existing.PluginPanelID == panelID {
			a.RightPanel.ActiveTabID = existing.ID
			a.pluginUI.activeInspectorKey = inspectorPanelKey(pluginID, panelID)
			a.RightPanel.lastSyncedActiveInspector = a.pluginUI.activeInspectorKey
			a.ShowDiff = true
			a.RightPanel.lastSyncedShowDiff = true
			a.markRightPanel()
			a.markScreen()
			return existing
		}
	}
	tab := &RightPanelTab{
		ID:            a.nextRightPanelTabID(RightPanelPlugin),
		Kind:          RightPanelPlugin,
		PluginID:      pluginID,
		PluginPanelID: panelID,
	}
	a.RightPanel.Tabs = append(a.RightPanel.Tabs, tab)
	a.RightPanel.ActiveTabID = tab.ID
	a.pluginUI.activeInspectorKey = inspectorPanelKey(pluginID, panelID)
	a.RightPanel.lastSyncedActiveInspector = a.pluginUI.activeInspectorKey
	a.ShowDiff = true
	a.RightPanel.lastSyncedShowDiff = true
	a.markRightPanel()
	a.markScreen()
	return tab
}

func (a *App) activateRightPanelTab(id string) {
	tab := a.findRightPanelTab(id)
	if tab == nil {
		return
	}
	a.closeRightPanelMenus()
	a.RightPanel.Visible = true
	a.RightPanel.ShowLauncher = false
	a.RightPanel.ActiveTabID = tab.ID
	if tab.Kind == RightPanelDevice && tab.Device != nil && !tab.Device.Scanned {
		a.refreshRightDeviceTab(tab, false)
	}
	a.syncShowDiffForActiveTab(tab)
	a.markRightPanel()
}

func (a *App) syncShowDiffForActiveTab(tab *RightPanelTab) {
	if tab == nil {
		return
	}
	switch tab.Kind {
	case RightPanelDiff:
		a.pluginUI.activeInspectorKey = ""
		a.RightPanel.lastSyncedActiveInspector = ""
		a.ShowDiff = true
		a.RightPanel.lastSyncedShowDiff = true
	case RightPanelPR:
		a.ShowDiff = true
		a.RightPanel.lastSyncedShowDiff = true
	case RightPanelPlugin:
		a.pluginUI.activeInspectorKey = inspectorPanelKey(tab.PluginID, tab.PluginPanelID)
		a.RightPanel.lastSyncedActiveInspector = a.pluginUI.activeInspectorKey
		a.ShowDiff = true
		a.RightPanel.lastSyncedShowDiff = true
	}
}

func (a *App) pushClosedRightPanelTab(tab *RightPanelTab) {
	if tab == nil {
		return
	}
	if tab.Activity != nil {
		return
	}
	rec := closedRightPanelTab{
		Kind:          tab.Kind,
		FilePath:      tab.FilePath,
		RelPath:       tab.RelPath,
		PluginID:      tab.PluginID,
		PluginPanelID: tab.PluginPanelID,
	}
	if tab.Browser != nil {
		if tab.Browser.html != nil {
			if tab.FilePath == "" {
				return
			}
			rec.Kind = RightPanelPreview
		} else {
			rec.URL = tab.Browser.URL
		}
	}
	a.RightPanel.ClosedStack = append(a.RightPanel.ClosedStack, rec)
	if len(a.RightPanel.ClosedStack) > 12 {
		a.RightPanel.ClosedStack = a.RightPanel.ClosedStack[len(a.RightPanel.ClosedStack)-12:]
	}
}

func (a *App) disposeRightPanelTab(tab *RightPanelTab) {
	if tab == nil {
		return
	}
	switch tab.Kind {
	case RightPanelBrowser:
		a.destroyRightBrowserTab(tab)
	case RightPanelTerminal:
		a.destroyRightTerminalTab(tab)
	case RightPanelPR:
		a.closePRPanel()
		a.RightPanel.lastSyncedPRURL = ""
	case RightPanelDiff:
		a.clearPreviewFile()
	case RightPanelPlugin:
		if a.pluginUI.activeInspectorKey == inspectorPanelKey(tab.PluginID, tab.PluginPanelID) {
			a.pluginUI.activeInspectorKey = ""
			a.RightPanel.lastSyncedActiveInspector = ""
		}
	}
}

func (a *App) removeRightPanelTabAt(idx int, recordClosed bool) {
	if idx < 0 || idx >= len(a.RightPanel.Tabs) {
		return
	}
	tab := a.RightPanel.Tabs[idx]
	wasActive := a.RightPanel.ActiveTabID == tab.ID
	if recordClosed {
		a.pushClosedRightPanelTab(tab)
	}
	a.disposeRightPanelTab(tab)
	a.RightPanel.Tabs = append(a.RightPanel.Tabs[:idx], a.RightPanel.Tabs[idx+1:]...)

	if len(a.RightPanel.Tabs) == 0 {
		a.RightPanel.ActiveTabID = ""
		a.RightPanel.Visible = false
		a.RightPanel.Expanded = false
		a.RightPanel.ShowLauncher = false
		a.ShowDiff = false
		a.RightPanel.lastSyncedShowDiff = false
		return
	}
	if wasActive {
		nextIdx := idx
		if nextIdx >= len(a.RightPanel.Tabs) {
			nextIdx = len(a.RightPanel.Tabs) - 1
		}
		next := a.RightPanel.Tabs[nextIdx]
		a.RightPanel.ActiveTabID = next.ID
		if next.Kind != RightPanelDiff && next.Kind != RightPanelPR && next.Kind != RightPanelPlugin {
			a.ShowDiff = false
			a.RightPanel.lastSyncedShowDiff = false
		} else {
			a.syncShowDiffForActiveTab(next)
		}
	}
}

// CloseRightPanelTab closes a single tab and collapses the right sidebar when none remain.
func (a *App) CloseRightPanelTab(id string) {
	a.syncRightPanelSessionScope()
	a.closeRightPanelMenus()
	for i, t := range a.RightPanel.Tabs {
		if t.ID == id {
			a.removeRightPanelTabAt(i, true)
			a.markRightPanel()
			if !a.RightPanel.Visible {
				a.markScreen()
			}
			return
		}
	}
}

// CloseOtherRightPanelTabs closes all right-panel tabs except the given one.
func (a *App) CloseOtherRightPanelTabs(id string) {
	a.closeRightPanelMenus()
	if a.findRightPanelTab(id) == nil {
		return
	}
	for i := len(a.RightPanel.Tabs) - 1; i >= 0; i-- {
		if a.RightPanel.Tabs[i].ID != id {
			a.removeRightPanelTabAt(i, true)
		}
	}
	a.RightPanel.ActiveTabID = id
	a.RightPanel.ShowLauncher = false
	if tab := a.findRightPanelTab(id); tab != nil {
		a.syncShowDiffForActiveTab(tab)
	}
	a.markRightPanel()
}

// CloseRightPanelTabsToRight closes all right-panel tabs positioned to the right of id.
func (a *App) CloseRightPanelTabsToRight(id string) {
	a.closeRightPanelMenus()
	anchorIdx := -1
	for i, t := range a.RightPanel.Tabs {
		if t.ID == id {
			anchorIdx = i
			break
		}
	}
	if anchorIdx < 0 || anchorIdx >= len(a.RightPanel.Tabs)-1 {
		return
	}
	for i := len(a.RightPanel.Tabs) - 1; i > anchorIdx; i-- {
		a.removeRightPanelTabAt(i, true)
	}
	a.markRightPanel()
}

// ReopenClosedRightPanelTab restores the most recently closed right-panel tab.
func (a *App) ReopenClosedRightPanelTab() {
	a.syncRightPanelSessionScope()
	a.closeRightPanelMenus()
	if len(a.RightPanel.ClosedStack) == 0 {
		return
	}
	last := a.RightPanel.ClosedStack[len(a.RightPanel.ClosedStack)-1]
	a.RightPanel.ClosedStack = a.RightPanel.ClosedStack[:len(a.RightPanel.ClosedStack)-1]

	switch last.Kind {
	case RightPanelBrowser:
		tab := a.OpenNewRightPanel(RightPanelBrowser)
		if tab != nil && last.URL != "" {
			a.navigateBrowserTab(tab, last.URL)
		}
	case RightPanelPreview:
		if last.FilePath != "" {
			a.OpenFileInPreviewPanel(last.FilePath, last.RelPath)
		}
	case RightPanelPlugin:
		if last.PluginPanelID != "" {
			a.OpenPluginInspector(last.PluginID, last.PluginPanelID)
		}
	case RightPanelDiff:
		a.openRightPanelDiff()
	default:
		a.OpenNewRightPanel(last.Kind)
	}
}

func (a *App) closeRightPanelResources() {
	a.disposeRightPanelSessionTabs(a.RightPanel.Tabs)
	for scope, snap := range a.RightPanel.sessions {
		a.disposeRightPanelSessionTabs(snap.Tabs)
		delete(a.RightPanel.sessions, scope)
	}
	a.closeBottomTerminalResources()
}

func (a *App) syncActiveTabShowTray() {
	termActive := a.isBottomTerminalVisible()
	if !termActive && a.RightPanel.Visible && !a.isRightPanelLauncherVisible() {
		cur := a.activeRightPanelTab()
		termActive = cur != nil && cur.Kind == RightPanelTerminal
	}
	if tab := a.activeTab(); tab != nil {
		tab.ShowTray = termActive
		if tab.showTraySig != nil && tab.showTraySig.Peek() != termActive {
			tab.showTraySig.Set(termActive)
		}
	}
}

// syncRightPanelBridge runs inside syncScalarSignals to keep legacy App.ShowDiff,
// App.prs.panel, and App.pluginUI.activeInspectorKey seamlessly unified with RightPanelState.
func (a *App) syncRightPanelBridge() {
	a.syncRightPanelSessionScope()

	// 1. Validate PR panel scope (a blank tab or unrelated thread closes the PR panel).
	if p := a.prs.panel; p != nil {
		tab := a.activeTab()
		if !a.ShowDiff || tab == nil || tab.ThreadID != p.threadID || a.ActiveThreadID != p.threadID || !a.matchesPRPanel(p, a.activeThread()) {
			a.closePRPanel()
			a.RightPanel.lastSyncedPRURL = ""
			for i := len(a.RightPanel.Tabs) - 1; i >= 0; i-- {
				if a.RightPanel.Tabs[i].Kind == RightPanelPR {
					a.RightPanel.Tabs = append(a.RightPanel.Tabs[:i], a.RightPanel.Tabs[i+1:]...)
				}
			}
			a.ShowDiff = false
			if len(a.RightPanel.Tabs) == 0 {
				a.RightPanel.ActiveTabID = ""
				a.RightPanel.Visible = false
				a.RightPanel.Expanded = false
				a.RightPanel.ShowLauncher = false
			} else if a.findRightPanelTab(a.RightPanel.ActiveTabID) == nil {
				a.RightPanel.ActiveTabID = a.RightPanel.Tabs[0].ID
			}
		}
	} else {
		// Remove stale PR tab if closePRPanel was called directly.
		removedPR := false
		for i := len(a.RightPanel.Tabs) - 1; i >= 0; i-- {
			if a.RightPanel.Tabs[i].Kind == RightPanelPR {
				removedPR = true
				wasActive := a.RightPanel.ActiveTabID == a.RightPanel.Tabs[i].ID
				a.RightPanel.Tabs = append(a.RightPanel.Tabs[:i], a.RightPanel.Tabs[i+1:]...)
				if wasActive {
					if len(a.RightPanel.Tabs) > 0 {
						a.RightPanel.ActiveTabID = a.RightPanel.Tabs[0].ID
					} else {
						a.RightPanel.ActiveTabID = ""
					}
				}
			}
		}
		if removedPR && len(a.RightPanel.Tabs) == 0 && !a.RightPanel.ShowLauncher {
			a.RightPanel.Visible = false
			a.RightPanel.Expanded = false
			a.ShowDiff = false
		}
	}

	// 2. Detect external ShowDiff transitions (e.g. a.ShowDiff = true / false in tests or tool clicks).
	if a.ShowDiff && !a.RightPanel.lastSyncedShowDiff {
		if a.shouldShowDiffPanel() {
			a.RightPanel.Visible = true
			a.RightPanel.ShowLauncher = false
			switch {
			case a.prs.panel != nil:
				a.ensureBridgePRTab(a.prs.panel.threadID, a.prs.panel.url)
			case a.pluginUI.activeInspectorKey != "":
				if panel := a.findInspectorPanelByKey(a.pluginUI.activeInspectorKey); panel != nil {
					a.ensureBridgePluginTab(panel.PluginID, panel.ID)
				} else {
					a.ensureBridgeDiffTab()
				}
			default:
				a.ensureBridgeDiffTab()
			}
		}
	} else if !a.ShowDiff && a.RightPanel.lastSyncedShowDiff {
		// External code explicitly turned ShowDiff off (e.g. splitPane or tests).
		// Close Diff/PR/Plugin tabs; if no other panels remain, collapse RightPanel.
		for i := len(a.RightPanel.Tabs) - 1; i >= 0; i-- {
			k := a.RightPanel.Tabs[i].Kind
			if k == RightPanelDiff || k == RightPanelPR || k == RightPanelPlugin {
				a.RightPanel.Tabs = append(a.RightPanel.Tabs[:i], a.RightPanel.Tabs[i+1:]...)
			}
		}
		if len(a.RightPanel.Tabs) == 0 {
			a.RightPanel.ActiveTabID = ""
			a.RightPanel.Visible = false
			a.RightPanel.Expanded = false
			a.RightPanel.ShowLauncher = false
		} else if a.findRightPanelTab(a.RightPanel.ActiveTabID) == nil {
			a.RightPanel.ActiveTabID = a.RightPanel.Tabs[0].ID
		}
	} else if a.ShowDiff {
		// Still ShowDiff=true: check if PR or Plugin Inspector target changed underneath.
		curPRURL := ""
		if a.prs.panel != nil {
			curPRURL = a.prs.panel.url
		}
		if curPRURL != "" && curPRURL != a.RightPanel.lastSyncedPRURL {
			a.RightPanel.Visible = true
			a.RightPanel.ShowLauncher = false
			a.ensureBridgePRTab(a.prs.panel.threadID, curPRURL)
		} else if a.pluginUI.activeInspectorKey != a.RightPanel.lastSyncedActiveInspector {
			if a.pluginUI.activeInspectorKey != "" {
				if panel := a.findInspectorPanelByKey(a.pluginUI.activeInspectorKey); panel != nil {
					a.RightPanel.Visible = true
					a.RightPanel.ShowLauncher = false
					a.ensureBridgePluginTab(panel.PluginID, panel.ID)
				}
			} else if a.shouldShowDiffPanel() {
				a.ensureBridgeDiffTab()
			}
		} else if curPRURL == "" && a.RightPanel.lastSyncedPRURL != "" && a.shouldShowDiffPanel() {
			// PR was closed while ShowDiff remained true (e.g. Cmd+D switching PR -> Diff).
			a.RightPanel.Visible = true
			a.RightPanel.ShowLauncher = false
			a.ensureBridgeDiffTab()
		}
	}

	a.RightPanel.lastSyncedShowDiff = a.ShowDiff
	a.RightPanel.lastSyncedActiveInspector = a.pluginUI.activeInspectorKey
	if a.prs.panel != nil {
		a.RightPanel.lastSyncedPRURL = a.prs.panel.url
	} else {
		a.RightPanel.lastSyncedPRURL = ""
	}
	a.syncActiveTabShowTray()
}

func (a *App) ensureBridgeDiffTab() {
	tab := a.findRightPanelTabByKind(RightPanelDiff)
	if tab == nil {
		tab = &RightPanelTab{
			ID:   a.nextRightPanelTabID(RightPanelDiff),
			Kind: RightPanelDiff,
		}
		a.RightPanel.Tabs = append(a.RightPanel.Tabs, tab)
	}
	a.RightPanel.ActiveTabID = tab.ID
}

func (a *App) ensureBridgePRTab(threadID, rawURL string) {
	tab := a.findRightPanelTabByKind(RightPanelPR)
	if tab == nil {
		tab = &RightPanelTab{
			ID:   a.nextRightPanelTabID(RightPanelPR),
			Kind: RightPanelPR,
		}
		a.RightPanel.Tabs = append(a.RightPanel.Tabs, tab)
	}
	tab.PRThreadID = threadID
	tab.PRURL = rawURL
	a.RightPanel.ActiveTabID = tab.ID
}

func (a *App) ensureBridgePluginTab(pluginID, panelID string) {
	for _, existing := range a.RightPanel.Tabs {
		if existing.Kind == RightPanelPlugin && existing.PluginID == pluginID && existing.PluginPanelID == panelID {
			a.RightPanel.ActiveTabID = existing.ID
			return
		}
	}
	tab := &RightPanelTab{
		ID:            a.nextRightPanelTabID(RightPanelPlugin),
		Kind:          RightPanelPlugin,
		PluginID:      pluginID,
		PluginPanelID: panelID,
	}
	a.RightPanel.Tabs = append(a.RightPanel.Tabs, tab)
	a.RightPanel.ActiveTabID = tab.ID
}
