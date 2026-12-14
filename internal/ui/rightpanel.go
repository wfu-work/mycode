package mycodeui

import (
	"fmt"
	"path/filepath"
	"strings"

	"mycode/internal/components"
	"mycode/internal/contract/sdui"
	"mycode/internal/git"

	s "github.com/egoist/mygo/style"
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
	ID            string
	Kind          RightPanelKind
	Title         string
	InstanceNum   int
	PluginID      string
	PluginPanelID string
	PRURL         string
	PRThreadID    string
	FilePath      string
	RelPath       string
	PreviewFile   *DiffFile
	Preview       *rightPreviewState
	MarkdownMode  bool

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

	// Bridge tracking so legacy direct mutations of App.ShowDiff / prs.panel /
	// pluginUI.activeInspectorKey stay seamlessly synchronized with RightPanelState.
	lastSyncedShowDiff        bool
	lastSyncedActiveInspector string
	lastSyncedPRURL           string
	deviceMirrorVisible       bool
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
	a.closeRightPanelMenus()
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
	a.closeRightPanelMenus()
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
	rec := closedRightPanelTab{
		Kind:          tab.Kind,
		FilePath:      tab.FilePath,
		RelPath:       tab.RelPath,
		PluginID:      tab.PluginID,
		PluginPanelID: tab.PluginPanelID,
	}
	if tab.Browser != nil {
		rec.URL = tab.Browser.URL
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
		a.RightPanel.ShowLauncher = true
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

// CloseRightPanelTab closes a single tab and falls back to the launcher when none remain.
func (a *App) CloseRightPanelTab(id string) {
	a.closeRightPanelMenus()
	for i, t := range a.RightPanel.Tabs {
		if t.ID == id {
			a.removeRightPanelTabAt(i, true)
			a.markRightPanel()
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
	for _, tab := range a.RightPanel.Tabs {
		a.destroyRightBrowserTab(tab)
		a.destroyRightTerminalTab(tab)
	}
}

func (a *App) syncActiveTabShowTray() {
	termActive := a.RightPanel.Visible && !a.isRightPanelLauncherVisible()
	if termActive {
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
		for i := len(a.RightPanel.Tabs) - 1; i >= 0; i-- {
			if a.RightPanel.Tabs[i].Kind == RightPanelPR {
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

// renderRightPanel renders the unified right sidebar host: top drag header
// (with tab strip, [+], [⛶], [◧]), empty-state 4-item launcher, or active panel body.
func (a *App) renderRightPanel(pal components.Palette) {
	ui.Column().Key("right-panel-host").Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(pal.Surface),
		s.Dynamic(func() s.Attr {
			if a.sig.rightPanelExpanded.Get() {
				return s.BorderWidth(0)
			}
			return s.BorderWidth(0, 0, 0, 1)
		}),
		s.BorderColor(pal.BorderSubtle),
		components.SidePanelRightTransition,
	).Children(func() {
		ui.Dynamic(func() {
			_ = a.sig.rightPanelRev.Get()
			_ = a.sig.rightPanelExpanded.Get()
			_ = a.sig.sidebarHidden.Get()
			_ = a.sig.locale.Get()
			_ = a.sig.diffRev.Get()

			showLauncher := a.isRightPanelLauncherVisible()
			a.renderRightPanelHeader(pal, showLauncher)

			if showLauncher {
				a.renderRightPanelLauncher(pal)
				return
			}
			active := a.activeRightPanelTab()
			if active == nil {
				a.renderRightPanelLauncher(pal)
				return
			}
			a.renderRightPanelBody(pal, active)
		})
	})
}

func (a *App) renderRightPanelHeader(pal components.Palette, showLauncher bool) {
	c := ui.Current()
	bar := c.TitleBar().Get()
	barH := max(float32(40), bar.Height)

	padL := float32(8)
	if a.RightPanel.Expanded && a.SidebarHidden && bar.Left > 0 {
		padL = bar.Left + 8
	}
	padR := max(float32(8), bar.Right+8)

	headerAttrs := []s.Attr{
		s.Height(barH),
		s.Width(s.Fill),
		s.Padding(0, padR, 0, padL),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Gap(6),
		s.NoShrink(true),
	}
	if showLauncher {
		headerAttrs = append(headerAttrs, s.Background(pal.Surface))
	} else {
		headerAttrs = append(headerAttrs,
			s.Background(pal.Stage),
			s.BorderWidth(0, 0, 1, 0),
			s.BorderColor(pal.BorderSubtle),
		)
	}

	ui.Row().Key("rp-header").DragWindow().Style(headerAttrs...).Children(func() {
		// Left side: expanded window navigation chrome + scrollable tab strip + [+] button.
		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(4), s.Align(s.Center)).Children(func() {
			if a.RightPanel.Expanded {
				if a.SidebarHidden {
					components.IconButton(pal, a.t("tab.toggleSidebarLabel"), icons.panelLeft, false).
						Key("rp-show-sidebar").
						OnClick(func() {
							a.SidebarHidden = false
							a.markRightPanel()
							a.markSidebar()
						})
				}
				canBack := a.canNavBack()
				backBtn := components.IconButton(pal, a.t("sidebar.navBack"), icons.chevronL, false).Key("rp-nav-back")
				if !canBack {
					backBtn.Disabled(true).Style(s.Opacity(0.35))
				} else {
					backBtn.OnClick(func() {
						a.navBack()
						a.markRightPanel()
					})
				}
				canFwd := a.canNavForward()
				fwdBtn := components.IconButton(pal, a.t("sidebar.navForward"), icons.chevronR, false).Key("rp-nav-fwd")
				if !canFwd {
					fwdBtn.Disabled(true).Style(s.Opacity(0.35))
				} else {
					fwdBtn.OnClick(func() {
						a.navForward()
						a.markRightPanel()
					})
				}
			}

			if !showLauncher && len(a.RightPanel.Tabs) > 0 {
				ui.ScrollView().
					Key("rp-tab-scroll").
					TrackScroll(a.ensureRightPanelScroll()).
					Scrollbars(false).
					Style(s.Direction(s.Horizontal), s.Overflow(s.ScrollX), s.Grow(1), s.MinWidth(0)).
					Children(func() {
						ui.Row().Style(s.Gap(3), s.Align(s.Center)).Children(func() {
							for _, tab := range a.RightPanel.Tabs {
								a.renderRightPanelTabPill(pal, tab, tab.ID == a.RightPanel.ActiveTabID)
							}
						})
					})

				var addBtn ui.Element
				addBtn = ui.ButtonBase().Key("rp-add-btn").
					Label(a.t("rightPanel.addPanel")).
					Tooltip(a.t("rightPanel.addPanel")).
					Style(
						s.Width(26),
						s.Height(26),
						s.Radius(7),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.Cursor(s.CursorPointer),
						s.NoShrink(true),
						s.Hover(s.Background(pal.SurfaceHover)),
						components.HoverTransition,
						components.PressScale(0.92),
					).
					OnClick(func() {
						a.RightPanel.TabMenuOpen = false
						a.RightPanel.AddMenuAnchor = addBtn.Bounds()
						a.RightPanel.AddMenuOpen = !a.RightPanel.AddMenuOpen
						a.markOverlays()
					})
				addBtn.Children(func() {
					ui.Icon(icons.plus).Style(s.FontSize(13), s.TextColor(pal.TextMuted))
				})
			}
		})

		// Right side: fixed [⛶ / ◱] expand-restore and [◧] hide buttons.
		ui.Row().Style(s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			expandIcon := icons.maximize
			expandLabel := a.t("rightPanel.expand")
			if a.RightPanel.Expanded {
				expandIcon = icons.minimize
				expandLabel = a.t("rightPanel.restore")
			}
			components.IconButton(pal, expandLabel, expandIcon, a.RightPanel.Expanded).
				Key("rp-expand-btn").
				Tooltip(expandLabel).
				OnClick(func() {
					a.ToggleRightPanelExpanded()
				})

			hideLabel := a.t("rightPanel.hide")
			a.renderPluginSlotInline(pal, sdui.SlotTopBarRightActions, "topbar-right", a.ActiveThreadID)
			a.renderTaskOverviewTrigger(pal, "rp-task-overview-btn")
			components.IconButton(pal, hideLabel, icons.panelRight, true).
				Key("rp-hide-btn").
				Tooltip(a.t("rightPanel.toggleShortcut")).
				OnClick(func() {
					a.ToggleRightPanel()
				})
		})
	})
}

func (a *App) renderRightPanelTabPill(pal components.Palette, tab *RightPanelTab, active bool) {
	title := a.rightPanelTabTitle(tab)
	attrs := []s.Attr{
		s.Height(28),
		s.Padding(0, 6, 0, 8),
		s.Radius(7),
		s.Gap(5),
		s.Align(s.Center),
		s.NoShrink(true),
		s.BorderWidth(1),
		components.HoverTransition,
	}
	fg := pal.TextMuted
	if active {
		attrs = append(attrs, s.Background(pal.Surface), s.BorderColor(pal.Border))
		fg = pal.Text
	} else {
		attrs = append(attrs, s.BorderColor(s.Transparent), s.Hover(s.Background(pal.SurfaceHover)))
	}

	pill := ui.Row().Key("rp-tab-" + tab.ID).Group().Style(attrs...)
	pill.Children(func() {
		sel := ui.ButtonBase().
			Key("rp-tab-sel-"+tab.ID).
			Label(title).
			Style(
				s.Gap(5),
				s.Align(s.Center),
				s.Cursor(s.CursorPointer),
				s.MaxWidth(156),
			).
			OnClick(func() {
				a.activateRightPanelTab(tab.ID)
			}).
			OnPointer(func(ev ui.PointerEvent) {
				if ev.Kind != ui.PointerPress {
					return
				}
				switch ev.Button {
				case 1:
					a.RightPanel.AddMenuOpen = false
					a.RightPanel.TabMenuTabID = tab.ID
					a.RightPanel.TabMenuAnchor = pill.Bounds()
					a.RightPanel.TabMenuOpen = true
					a.markOverlays()
				case 2:
					a.CloseRightPanelTab(tab.ID)
				}
			})
		sel.Children(func() {
			ui.Icon(a.rightPanelTabIcon(tab)).Style(s.FontSize(12), s.TextColor(fg), s.NoShrink(true))
			ui.Text(title).Style(
				s.FontSize(12),
				s.FontWeight(components.WeightMedium),
				s.TextColor(fg),
				s.SingleLine(true),
				s.MinWidth(0),
			)
		})

		closeAttrs := []s.Attr{
			s.Width(18),
			s.Height(18),
			s.Radius(5),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Cursor(s.CursorPointer),
			s.NoShrink(true),
			s.Hover(s.Background(pal.SurfaceActive)),
		}
		if !active {
			closeAttrs = append(closeAttrs, s.Opacity(0), s.GroupHover(s.Opacity(1)))
		}
		closeBtn := ui.ButtonBase().
			Key("rp-tab-close-" + tab.ID).
			Label(a.tf("rightPanel.closeTabLabel", map[string]any{"title": title})).
			Style(closeAttrs...).
			OnClick(func() {
				a.CloseRightPanelTab(tab.ID)
			})
		closeBtn.Children(func() {
			ui.Icon(icons.closeX).Style(s.FontSize(10), s.TextColor(pal.TextMuted))
		})
	})
}

func (a *App) renderRightPanelLauncher(pal components.Palette) {
	// Single-key shortcuts (B, T, F, M) are active ONLY while the launcher is
	// mounted and MyGo automatically ignores them whenever a TextInput has focus.
	canRunShortcut := func() bool {
		return !a.ShowOnboarding && !a.ShowSettings && !a.CommandPalette.Open &&
			!a.RightPanel.AddMenuOpen && !a.RightPanel.TabMenuOpen &&
			a.isRightPanelLauncherVisible()
	}
	ui.Shortcut(0, ui.KeyB, func() {
		if canRunShortcut() {
			a.OpenRightPanel(RightPanelBrowser)
		}
	})
	ui.Shortcut(0, ui.KeyT, func() {
		if canRunShortcut() {
			a.OpenRightPanel(RightPanelTerminal)
		}
	})
	ui.Shortcut(0, ui.KeyF, func() {
		if canRunShortcut() {
			a.OpenRightPanel(RightPanelFiles)
		}
	})
	ui.Shortcut(0, ui.KeyM, func() {
		if canRunShortcut() {
			a.OpenRightPanel(RightPanelDevice)
		}
	})

	type launcherEntry struct {
		kind     RightPanelKind
		icon     *ui.SVG
		labelKey string
		shortcut string
	}
	entries := []launcherEntry{
		{RightPanelBrowser, icons.globe, "rightPanel.browser", "B"},
		{RightPanelTerminal, icons.terminalBox, "rightPanel.terminal", "T"},
		{RightPanelFiles, icons.folderTree, "rightPanel.files", "F"},
		{RightPanelDevice, icons.smartphone, "rightPanel.device", "M"},
	}

	ui.Column().Key("rp-launcher").Style(
		s.Grow(1),
		s.Width(s.Fill),
		s.Padding(12, 16, 16, 16),
		s.Gap(4),
	).Children(func() {
		ui.Text(a.t("rightPanel.openPanel")).Style(
			s.FontSize(12),
			s.FontWeight(components.WeightMedium),
			s.TextColor(pal.TextMuted),
			s.Padding(0, 6, 8, 6),
		)

		for _, item := range entries {
			entry := item
			label := a.t(entry.labelKey)
			isOpen := a.hasRightPanelKind(entry.kind)
			row := ui.ButtonBase().
				Key("rp-launch-"+string(entry.kind)).
				Group().
				Label(label).
				Style(
					s.Width(s.Fill),
					s.Padding(8, 8),
					s.Radius(8),
					s.Align(s.Center),
					s.Justify(s.SpaceBetween),
					s.Gap(10),
					s.Cursor(s.CursorPointer),
					s.Hover(s.Background(pal.SurfaceHover)),
					components.HoverTransition,
					components.PressScale(0.985),
				).
				OnClick(func() {
					a.OpenRightPanel(entry.kind)
				})
			row.Children(func() {
				ui.Row().Style(s.Gap(10), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
					ui.Icon(entry.icon).Style(
						s.FontSize(15),
						s.TextColor(pal.TextSecondary),
						s.GroupHover(s.TextColor(pal.Text)),
						s.NoShrink(true),
					)
					ui.Text(label).Style(
						s.FontSize(13),
						s.FontWeight(components.WeightMedium),
						s.TextColor(pal.Text),
						s.SingleLine(true),
					)
				})
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					if isOpen {
						ui.Box().Style(
							s.Width(6),
							s.Height(6),
							s.Radius(components.RadiusPill),
							s.Background(pal.Link),
						)
					}
					ui.Box().Style(
						s.Width(22),
						s.Height(22),
						s.Radius(5),
						s.Background(pal.SurfaceMuted),
						s.BorderWidth(1),
						s.BorderColor(pal.BorderSubtle),
						s.Align(s.Center),
						s.Justify(s.Center),
					).Children(func() {
						ui.Text(entry.shortcut).Style(
							s.Font(pal.EffectiveMonoFont()),
							s.FontSize(11),
							s.FontWeight(components.WeightMedium),
							s.TextColor(pal.TextMuted),
							s.SingleLine(true),
						)
					})
				})
			})
		}

		if len(a.RightPanel.Tabs) > 0 {
			ui.Box().Style(s.Padding(12, 4, 0, 4)).Children(func() {
				components.GhostButton(pal, a.t("rightPanel.backToActive"), icons.arrowLeft, pal.TextMuted, false).
					Key("rp-launcher-back").
					OnClick(func() {
						a.RightPanel.ShowLauncher = false
						a.markRightPanel()
					})
			})
		}
	})
}

func (a *App) renderRightPanelBody(pal components.Palette, tab *RightPanelTab) {
	if tab == nil {
		return
	}
	switch tab.Kind {
	case RightPanelBrowser:
		a.renderRightBrowserPanel(pal, tab)
	case RightPanelTerminal:
		a.renderRightTerminalPanel(pal, tab)
	case RightPanelFiles:
		a.renderRightFilesPluginPrompt(pal, tab)
	case RightPanelDevice:
		a.renderRightDevicePanel(pal, tab)
	case RightPanelDiff:
		a.renderDiffPanelBody(pal)
	case RightPanelPR:
		a.renderPRPanelBody(pal)
	case RightPanelPreview:
		a.renderRightPreviewPanel(pal, tab)
	case RightPanelPlugin:
		a.renderRightPluginPanel(pal, tab)
	}
}

func (a *App) renderRightPluginPanel(pal components.Palette, tab *RightPanelTab) {
	panel := a.findInspectorPanelByKey(inspectorPanelKey(tab.PluginID, tab.PluginPanelID))
	isFileExplorer := a.isFileExplorerPluginTab(tab)
	isDeviceMirror := a.isDeviceMirrorPluginTab(tab)
	isFirstClass := isFileExplorer || isDeviceMirror
	ui.Column().Key("rp-plugin-"+tab.ID).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).Children(func() {
		if !isFirstClass {
			a.renderInspectorPanelTabs(pal)
		}
		if panel == nil {
			if isFileExplorer {
				a.renderRightFilesPluginPrompt(pal, tab)
				return
			}
			if isDeviceMirror {
				a.renderRightDevicePanel(pal, tab)
				return
			}
			ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
				ui.Text(a.t("diff.emptyTitle")).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
			})
			return
		}
		if !isFirstClass {
			ui.Row().Style(
				s.Padding(6, 12),
				s.BorderWidth(0, 0, 1, 0),
				s.BorderColor(pal.BorderSubtle),
				s.Align(s.Center),
				s.Justify(s.SpaceBetween),
				s.Gap(8),
				s.NoShrink(true),
			).Children(func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.MinWidth(0)).Children(func() {
					ui.Text(panel.Title.Resolve(a.lang(), panel.ID)).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
					components.Badge(pal.SurfaceMuted, pal.TextMuted, panel.PluginID)
				})
				scopeKey := "inspector:" + panel.PluginID + ":" + panel.ID + ":" + a.ActiveThreadID
				components.IconButton(pal, a.t("diff.refresh"), icons.refresh, false).
					Key("inspector-panel-refresh-" + panel.PluginID + "-" + panel.ID).
					OnClick(func() {
						a.reloadPluginView(scopeKey)
					})
			})
		}
		a.renderPluginInspectorBody(pal, panel)
	})
}

func (a *App) renderRightPanelAddMenu(pal components.Palette) {
	ui.Show(func() bool { return a.sig.rightPanelAddMenuOpen.Get() }, func() {
		ui.Dynamic(func() {
			_ = a.sig.overlayRev.Get()
			_ = a.sig.locale.Get()
			winBounds := a.currentWinBounds()
			const cardW float32 = 220
			const estH float32 = 300
			anchor := a.RightPanel.AddMenuAnchor
			rawX := anchor.X
			if anchor.W > 0 && winBounds.W > 0 && anchor.X+cardW+12 > winBounds.W {
				rawX = anchor.X + anchor.W - cardW
			}
			rawY := anchor.Y + anchor.H + 6
			if rawY < 12 {
				rawY = 44
			}
			px, py := components.ClampPosition(rawX, rawY, cardW, estH, 12, winBounds)

			ui.Overlay(func() {
				components.MenuBackdrop("rp-add-menu-backdrop", 115, func() {
					a.closeRightPanelMenus()
				})
				components.MenuCard(pal, "rp-add-menu-card", px, py, cardW, 116).Children(func() {
					renderMenuRow := func(key string, icon *ui.SVG, label, shortcut string, onClick func()) {
						btn := ui.ButtonBase().Key("rp-add-opt-"+key).Label(label).Style(
							s.Width(s.Fill),
							s.Padding(7, 10),
							s.Radius(8),
							s.Justify(s.SpaceBetween),
							s.Align(s.Center),
							s.Gap(8),
							s.Cursor(s.CursorPointer),
							s.Hover(s.Background(pal.SurfaceHover)),
							components.HoverTransition,
						).OnClick(func() {
							a.closeRightPanelMenus()
							onClick()
						})
						btn.Children(func() {
							ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
								ui.Icon(icon).Style(s.FontSize(13), s.TextColor(pal.TextSecondary), s.NoShrink(true))
								ui.Text(label).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
							})
							if shortcut != "" {
								ui.Text(shortcut).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(10), s.TextColor(pal.TextMuted), s.NoShrink(true))
							}
						})
					}

					renderMenuRow("browser", icons.globe, a.t("rightPanel.browser"), "B", func() {
						a.OpenNewRightPanel(RightPanelBrowser)
					})
					renderMenuRow("terminal", icons.terminalBox, a.t("rightPanel.terminal"), "T", func() {
						a.OpenNewRightPanel(RightPanelTerminal)
					})
					renderMenuRow("files", icons.folderTree, a.t("rightPanel.files"), "F", func() {
						a.OpenRightPanel(RightPanelFiles)
					})
					renderMenuRow("device", icons.smartphone, a.t("rightPanel.device"), "M", func() {
						a.OpenRightPanel(RightPanelDevice)
					})

					components.MenuDivider(pal)

					renderMenuRow("diff", icons.file, a.t("diff.changes"), "⌘D", func() {
						a.openRightPanelDiff()
					})

					if th := a.activeThread(); th != nil {
						if pr := a.currentPR(th); pr != nil {
							prURL := pr.URL
							prLbl := "PR #" + pr.Number
							renderMenuRow("pr", icons.pullRequest, prLbl, "", func() {
								a.openPRPanel(th, prURL)
							})
						}
					}

					for _, panel := range a.inspectorPanels() {
						p := panel
						if (p.PluginID == fileExplorerPluginID && p.ID == fileExplorerPanelID) ||
							(p.PluginID == deviceMirrorPluginID && p.ID == deviceMirrorPanelID) {
							continue
						}
						renderMenuRow("plug-"+p.PluginID+"-"+p.ID, icons.sparkles, p.Title.Resolve(a.lang(), p.ID), "", func() {
							a.OpenPluginInspector(p.PluginID, p.ID)
						})
					}

					if len(a.RightPanel.ClosedStack) > 0 {
						components.MenuDivider(pal)
						renderMenuRow("reopen", icons.refresh, a.t("rightPanel.reopenClosed"), "", func() {
							a.ReopenClosedRightPanelTab()
						})
					}
				})
			})
		})
	})
}

func (a *App) renderRightPanelTabMenu(pal components.Palette) {
	ui.Show(func() bool { return a.sig.rightPanelTabMenuOpen.Get() }, func() {
		ui.Dynamic(func() {
			_ = a.sig.overlayRev.Get()
			_ = a.sig.locale.Get()
			tabID := a.RightPanel.TabMenuTabID
			tabIdx := -1
			for i, t := range a.RightPanel.Tabs {
				if t.ID == tabID {
					tabIdx = i
					break
				}
			}
			if tabIdx < 0 {
				return
			}
			winBounds := a.currentWinBounds()
			const cardW float32 = 200
			const estH float32 = 160
			anchor := a.RightPanel.TabMenuAnchor
			px, py := components.ClampPosition(anchor.X, anchor.Y+anchor.H+4, cardW, estH, 12, winBounds)

			ui.Overlay(func() {
				components.MenuBackdrop("rp-tab-menu-backdrop", 115, func() {
					a.closeRightPanelMenus()
				})
				components.MenuCard(pal, "rp-tab-menu-card", px, py, cardW, 116).Children(func() {
					row := func(key, label string, enabled bool, onClick func()) {
						attrs := []s.Attr{
							s.Width(s.Fill),
							s.Padding(7, 10),
							s.Radius(8),
							s.Align(s.Center),
							s.Justify(s.Start),
						}
						fg := pal.Text
						if enabled {
							attrs = append(attrs, s.Cursor(s.CursorPointer), s.Hover(s.Background(pal.SurfaceHover)), components.HoverTransition)
						} else {
							fg = pal.TextMuted
							attrs = append(attrs, s.Opacity(0.5))
						}
						btn := ui.ButtonBase().Key("rp-tmenu-" + key).Label(label).Style(attrs...)
						if !enabled {
							btn.Disabled(true)
						} else {
							btn.OnClick(func() {
								a.closeRightPanelMenus()
								onClick()
							})
						}
						btn.Children(func() {
							ui.Text(label).Style(s.FontSize(12), s.TextColor(fg), s.SingleLine(true))
						})
					}

					row("close", a.t("rightPanel.closeTab"), true, func() {
						a.CloseRightPanelTab(tabID)
					})
					row("close-others", a.t("rightPanel.closeOtherTabs"), len(a.RightPanel.Tabs) > 1, func() {
						a.CloseOtherRightPanelTabs(tabID)
					})
					row("close-right", a.t("rightPanel.closeTabsRight"), tabIdx < len(a.RightPanel.Tabs)-1, func() {
						a.CloseRightPanelTabsToRight(tabID)
					})
					if len(a.RightPanel.ClosedStack) > 0 {
						components.MenuDivider(pal)
						row("reopen", a.t("rightPanel.reopenClosed"), true, func() {
							a.ReopenClosedRightPanelTab()
						})
					}
				})
			})
		})
	})
}
