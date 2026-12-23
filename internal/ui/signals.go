package mycodeui

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"mycode/internal/agent"
	"mycode/internal/components"
	"mycode/internal/config"

	"github.com/egoist/mygo/ui"
)

// appSignals holds retained MyGo 1.0 signals synchronized with App's domain
// fields so interactive inputs, splits, dialogs, terminals, and diff viewers
// stay mounted across updates without losing focus or state.
type appSignals struct {
	inited         bool
	streamFrame    *ui.FrameLoop
	streamMessages map[*Message]streamUpdate

	// Section revision signals for scoped ui.Dynamic regions.
	screenRev     *ui.Signal[int]
	sidebarRev    *ui.Signal[int]
	prRev         *ui.Signal[int]
	overlapRev    *ui.Signal[int]
	panesRev      *ui.Signal[int]
	tabsRev       *ui.Signal[int]
	chatRev       *ui.Signal[int]
	localImageRev *ui.Signal[int]
	diffRev       *ui.Signal[int]
	rightPanelRev *ui.Signal[int]
	bottomTermRev *ui.Signal[int]
	overlayRev    *ui.Signal[int]
	settingsRev   *ui.Signal[int]
	onboardingRev *ui.Signal[int]
	shortcutsRev  *ui.Signal[int]

	// Top-level screen & layout signals.
	themeMode          *ui.Signal[int]
	fontSize           *ui.Signal[int]
	uiFont             *ui.Signal[string]
	monoFont           *ui.Signal[string]
	locale             *ui.Signal[string]
	showOnboarding     *ui.Signal[bool]
	showSettings       *ui.Signal[bool]
	showPluginCenter   *ui.Signal[bool]
	sidebarHidden      *ui.Signal[bool]
	showDiff           *ui.Signal[bool]
	showPR             *ui.Signal[bool]
	rightPanelVisible  *ui.Signal[bool]
	rightPanelExpanded *ui.Signal[bool]
	bottomTermVisible  *ui.Signal[bool]
	sidebarWidth       *ui.Signal[float32]
	diffChatPct        *ui.Signal[float32]
	bottomTermPct      *ui.Signal[float32]
	chatLayout         *ui.Signal[*paneLayout]
	diffFileKey        *ui.Signal[string]

	// Sidebar & diff controls.
	sidebarSearchOpen   *ui.Signal[bool]
	projectSortOpen     *ui.Signal[bool]
	projectFilterSearch *ui.Signal[string]
	quotaPopoverOpen    *ui.Signal[bool]
	searchQuery         *ui.Signal[string]
	statusFilter        *ui.Signal[int]
	diffLayout          *ui.Signal[int]

	// Settings controls.
	settingsSearch           *ui.Signal[string]
	settingsSection          *ui.Signal[int]
	activePluginSettingsKey  *ui.Signal[string]
	externalEditor           *ui.Signal[int]
	settingsEditorPickerOpen *ui.Signal[bool]
	customEditorCmd          *ui.Signal[string]
	terminalShell            *ui.Signal[string]
	terminalPosition         *ui.Signal[string]
	proxyURL                 *ui.Signal[string]
	noProxy                  *ui.Signal[string]
	compactDensity           *ui.Signal[bool]
	floatingCanvas           *ui.Signal[bool]
	motionMode               *ui.Signal[int]
	runSetupScript           *ui.Signal[bool]
	tmuxPersist              *ui.Signal[bool]
	notifyApproval           *ui.Signal[bool]
	notifyComplete           *ui.Signal[bool]
	notifyQuietStart         *ui.Signal[string]
	notifyQuietEnd           *ui.Signal[string]
	disableAutoUpdate        *ui.Signal[bool]
	mobileSyncEnabled        *ui.Signal[bool]
	customSyncURL            *ui.Signal[string]
	relayURL                 *ui.Signal[string]
	relaySecret              *ui.Signal[string]
	relayPairCode            *ui.Signal[string]
	workspaceName            *ui.Signal[string]
	worktreeRoot             *ui.Signal[string]
	defaultBaseBranch        *ui.Signal[string]
	hookPort                 *ui.Signal[string]
	thinkingDisplayMode      *ui.Signal[string]

	// Modals, command palette, and floating pickers.
	cmdPaletteOpen        *ui.Signal[bool]
	cmdPaletteQuery       *ui.Signal[string]
	cmdPaletteSelected    *ui.Signal[int]
	renameOpen            *ui.Signal[bool]
	renameDraft           *ui.Signal[string]
	inlineTitleActive     *ui.Signal[bool]
	inlineTitleDraft      *ui.Signal[string]
	confirmDeleteOpen     *ui.Signal[bool]
	confirmQuitOpen       *ui.Signal[bool]
	commitOpen            *ui.Signal[bool]
	commitMsg             *ui.Signal[string]
	createProjectOpen     *ui.Signal[bool]
	createProjectName     *ui.Signal[string]
	folderImportOpen      *ui.Signal[bool]
	updateModalOpen       *ui.Signal[bool]
	mobileQRModalOpen     *ui.Signal[bool]
	usageModalOpen        *ui.Signal[bool]
	tabMenuOpen           *ui.Signal[bool]
	tabMenuSubmenu        *ui.Signal[bool]
	topBarMenuOpen        *ui.Signal[bool]
	topBarMenuSub         *ui.Signal[string]
	rightPanelAddMenuOpen *ui.Signal[bool]
	rightPanelTabMenuOpen *ui.Signal[bool]
	taskOverviewOpen      *ui.Signal[bool]
	modelPickerOpen       *ui.Signal[bool]
	simplePickerOpen      *ui.Signal[bool]
	langPickerOpen        *ui.Signal[bool]
	fontPickerOpen        *ui.Signal[bool]
	fontPickerSearch      *ui.Signal[string]
	lightboxOpen          *ui.Signal[bool]
}

func (a *App) ensureSignals() {
	if a.sig.inited {
		return
	}
	a.sig.inited = true

	a.sig.screenRev = ui.NewSignal(0)
	a.sig.sidebarRev = ui.NewSignal(0)
	a.sig.prRev = ui.NewSignal(0)
	a.sig.overlapRev = ui.NewSignal(0)
	a.sig.panesRev = ui.NewSignal(0)
	a.sig.tabsRev = ui.NewSignal(0)
	a.sig.chatRev = ui.NewSignal(0)
	a.sig.localImageRev = ui.NewSignal(0)
	a.sig.diffRev = ui.NewSignal(0)
	a.sig.rightPanelRev = ui.NewSignal(0)
	a.sig.bottomTermRev = ui.NewSignal(0)
	a.sig.overlayRev = ui.NewSignal(0)
	a.sig.settingsRev = ui.NewSignal(0)
	a.sig.onboardingRev = ui.NewSignal(0)
	a.sig.shortcutsRev = ui.NewSignal(0)

	a.sig.themeMode = ui.NewSignal(a.ThemeMode)
	a.sig.fontSize = ui.NewSignal(a.EffectiveFontSize())
	a.sig.uiFont = ui.NewSignal(a.EffectiveUIFont())
	a.sig.monoFont = ui.NewSignal(a.EffectiveMonoFont())
	a.sig.locale = ui.NewSignal(a.LocaleOverride)
	a.sig.showOnboarding = ui.NewSignal(a.ShowOnboarding)
	a.sig.showSettings = ui.NewSignal(a.ShowSettings)
	a.sig.showPluginCenter = ui.NewSignal(a.ShowPluginCenter)
	a.sig.sidebarHidden = ui.NewSignal(a.SidebarHidden)
	a.syncRightPanelBridge()
	a.sig.showDiff = ui.NewSignal(a.shouldShowDiffPanel())
	a.sig.showPR = ui.NewSignal(a.prs.panel != nil)
	a.sig.rightPanelVisible = ui.NewSignal(a.isRightPanelVisible())
	a.sig.rightPanelExpanded = ui.NewSignal(a.isRightPanelExpanded())
	a.sig.bottomTermVisible = ui.NewSignal(a.isBottomTerminalVisible())
	a.SidebarWidth = clampSidebarWidth(a.SidebarWidth)
	a.sig.sidebarWidth = ui.NewSignal(a.SidebarWidth)
	a.sig.diffChatPct = ui.NewSignal(a.diffPctFromWidth())
	a.sig.bottomTermPct = ui.NewSignal(defaultBottomTermSplitPct)
	a.sig.chatLayout = ui.NewSignal(a.chatLayout)
	a.sig.diffFileKey = ui.NewSignal(a.activeDiffFileKey())

	a.sig.sidebarSearchOpen = ui.NewSignal(a.SidebarSearchOpen)
	a.sig.projectSortOpen = ui.NewSignal(false)
	a.sig.projectFilterSearch = ui.NewSignal("")
	a.sig.quotaPopoverOpen = ui.NewSignal(false)
	a.sig.searchQuery = ui.NewSignal(a.SearchQuery)
	a.sig.statusFilter = ui.NewSignal(a.StatusFilter)
	a.sig.diffLayout = ui.NewSignal(a.DiffLayout)

	a.sig.settingsSearch = ui.NewSignal(a.SettingsSearch)
	a.sig.settingsSection = ui.NewSignal(a.SettingsSection)
	a.sig.activePluginSettingsKey = ui.NewSignal(a.pluginUI.activeSettingsKey)
	a.sig.externalEditor = ui.NewSignal(a.ExternalEditor)
	a.sig.settingsEditorPickerOpen = ui.NewSignal(false)
	a.sig.customEditorCmd = ui.NewSignal(a.CustomEditorCmd)
	a.sig.terminalShell = ui.NewSignal(a.TerminalShell)
	a.sig.terminalPosition = ui.NewSignal(config.NormalizeTerminalPosition(a.TerminalPosition))
	a.sig.proxyURL = ui.NewSignal(a.ProxyURL)
	a.sig.noProxy = ui.NewSignal(a.NoProxy)
	a.sig.compactDensity = ui.NewSignal(a.CompactDensity)
	a.sig.floatingCanvas = ui.NewSignal(a.FloatingCanvas)
	a.sig.motionMode = ui.NewSignal(config.NormalizeMotionMode(a.MotionMode))
	a.sig.runSetupScript = ui.NewSignal(a.RunSetupScript)
	a.sig.tmuxPersist = ui.NewSignal(a.TmuxPersist)
	a.sig.notifyApproval = ui.NewSignal(a.NotifyApproval)
	a.sig.notifyComplete = ui.NewSignal(a.NotifyComplete)
	a.sig.notifyQuietStart = ui.NewSignal(a.NotifyQuietStart)
	a.sig.notifyQuietEnd = ui.NewSignal(a.NotifyQuietEnd)
	a.sig.disableAutoUpdate = ui.NewSignal(a.DisableAutoUpdate)
	a.sig.mobileSyncEnabled = ui.NewSignal(a.MobileSyncEnabled)
	a.sig.customSyncURL = ui.NewSignal(a.CustomSyncURL)
	a.sig.relayURL = ui.NewSignal(a.RelayURL)
	a.sig.relaySecret = ui.NewSignal(a.RelaySecret)
	a.sig.relayPairCode = ui.NewSignal(a.RelayPairCode)
	a.sig.workspaceName = ui.NewSignal(a.WorkspaceName)
	a.sig.worktreeRoot = ui.NewSignal(a.WorktreeRoot)
	a.sig.defaultBaseBranch = ui.NewSignal(a.DefaultBaseBranch)
	a.sig.hookPort = ui.NewSignal(a.HookPort)
	a.sig.thinkingDisplayMode = ui.NewSignal(config.NormalizeThinkingDisplayMode(a.ThinkingDisplayMode))

	a.sig.cmdPaletteOpen = ui.NewSignal(a.CommandPalette.Open)
	a.sig.cmdPaletteQuery = ui.NewSignal(a.CommandPalette.Query)
	a.sig.cmdPaletteSelected = ui.NewSignal(a.CommandPalette.Selected)
	a.sig.renameOpen = ui.NewSignal(a.RenameTab.Open)
	a.sig.renameDraft = ui.NewSignal(a.RenameTab.Draft)
	a.sig.inlineTitleActive = ui.NewSignal(a.InlineTitleEdit.Active)
	a.sig.inlineTitleDraft = ui.NewSignal(a.InlineTitleEdit.Draft)
	a.sig.confirmDeleteOpen = ui.NewSignal(a.ConfirmDelete.Open)
	a.sig.confirmQuitOpen = ui.NewSignal(a.confirmQuitOpen)
	a.sig.commitOpen = ui.NewSignal(a.CommitModal.Open)
	a.sig.commitMsg = ui.NewSignal(a.CommitModal.Message)
	a.sig.createProjectOpen = ui.NewSignal(a.CreateProject.Open)
	a.sig.createProjectName = ui.NewSignal(a.CreateProject.Name)
	a.sig.folderImportOpen = ui.NewSignal(a.FolderImport.Open)
	a.sig.updateModalOpen = ui.NewSignal(a.Update.ModalOpen)
	a.sig.mobileQRModalOpen = ui.NewSignal(a.MobileQRModalOpen)
	a.sig.usageModalOpen = ui.NewSignal(a.UsageModal.Open)
	a.sig.tabMenuOpen = ui.NewSignal(a.TabMenu.Open)
	a.sig.tabMenuSubmenu = ui.NewSignal(a.TabMenu.ShowSplitSubmenu)
	a.sig.topBarMenuOpen = ui.NewSignal(a.TopBarMenu.Open)
	a.sig.topBarMenuSub = ui.NewSignal(a.TopBarMenu.Submenu)
	a.sig.rightPanelAddMenuOpen = ui.NewSignal(a.RightPanel.AddMenuOpen)
	a.sig.rightPanelTabMenuOpen = ui.NewSignal(a.RightPanel.TabMenuOpen)
	a.sig.taskOverviewOpen = ui.NewSignal(a.TaskOverview.Open)
	a.sig.modelPickerOpen = ui.NewSignal(a.ModelPicker.Open)
	a.sig.simplePickerOpen = ui.NewSignal(a.SimplePicker.Open)
	a.sig.langPickerOpen = ui.NewSignal(a.LangPicker.Open)
	a.sig.fontPickerOpen = ui.NewSignal(a.FontPicker.Open)
	a.sig.fontPickerSearch = ui.NewSignal(a.FontPicker.Query)
	a.sig.lightboxOpen = ui.NewSignal(a.LightboxImagePath != "")
}

// A wide browser frame needs more space than a regular file inspector.
// Remember manual resizing on this tab without changing other panels.
func (a *App) activeFrameTab() *RightPanelTab {
	if a.RightPanel.Visible && !a.RightPanel.ShowLauncher {
		if tab := a.findRightPanelTab(a.RightPanel.ActiveTabID); tab != nil && tab.Activity != nil {
			return tab
		}
	}
	return nil
}

func (a *App) diffPctFromWidth() float32 {
	if tab := a.activeFrameTab(); tab != nil {
		if tab.activityChatPct > 0 {
			return tab.activityChatPct
		}
		return 46
	}
	if a.DiffWidth > 0 {
		return max(35, min(78, 100-(a.DiffWidth/11.5)))
	}
	return 62
}

func (a *App) tabKey(p *ChatPane) string {
	tab := p.currentTab()
	if tab == nil {
		return p.ID + ":empty"
	}
	if tab.isPluginTab() {
		return fmt.Sprintf("%s:%s:plugin:%s:%s", p.ID, tab.ID, tab.PluginID, tab.PluginRoute)
	}
	return fmt.Sprintf("%s:%s:%s:%t", p.ID, tab.ID, tab.ThreadID, tab.showTUI(a.threadByID(tab.ThreadID)))
}

func (a *App) activePreviewFile() *DiffFile {
	if a.PreviewFile == nil || a.PreviewFile.PanelDiff == nil {
		return nil
	}
	if a.PreviewThreadID != "" && a.PreviewThreadID != a.ActiveThreadID {
		return nil
	}
	return a.PreviewFile
}

func (a *App) invalidatePreviewRequest() {
	a.previewRequestSeq++
	if a.cancelTurnPreview != nil {
		a.cancelTurnPreview()
		a.cancelTurnPreview = nil
	}
}

func (a *App) setPreviewFile(threadID string, df *DiffFile) {
	a.closePRPanel()
	a.invalidatePreviewRequest()
	a.PreviewFile = df
	a.PreviewThreadID = threadID
	a.previewRev++
}

func (a *App) clearPreviewFile() {
	a.closePRPanel()
	a.invalidatePreviewRequest()
	a.PreviewFile = nil
	a.PreviewThreadID = ""
}

func (a *App) toggleDiffPanel() {
	a.syncRightPanelSessionScope()
	if a.prs.panel != nil {
		a.closePRPanel()
		a.openRightPanelDiff()
		return
	}
	active := a.activeRightPanelTab()
	if a.RightPanel.Visible && !a.isRightPanelLauncherVisible() && active != nil && active.Kind == RightPanelDiff {
		a.ShowDiff = false
		a.clearPreviewFile()
		a.CloseRightPanelTab(active.ID)
		if len(a.RightPanel.Tabs) == 0 {
			a.RightPanel.Visible = false
			a.RightPanel.Expanded = false
			a.RightPanel.ShowLauncher = false
			a.markRightPanel()
		}
		return
	}
	if !a.ShowDiff || !a.RightPanel.Visible || a.isRightPanelLauncherVisible() || active == nil || active.Kind != RightPanelDiff {
		a.ShowDiff = true
		if a.shouldShowDiffPanel() {
			a.openRightPanelDiff()
		}
		return
	}
	a.ShowDiff = false
	a.clearPreviewFile()
}

func (a *App) shouldShowDiffPanel() bool {
	if !a.ShowDiff {
		return false
	}
	if a.pluginUI.activeInspectorKey != "" && a.findInspectorPanelByKey(a.pluginUI.activeInspectorKey) != nil {
		return true
	}
	th := a.activeThread()
	if th == nil {
		return false
	}
	return a.prs.panel != nil || a.threadHasGitDiffs(th) || a.activePreviewFile() != nil || len(a.inspectorPanels()) > 0
}

func (a *App) activeDiffPanelFile() *DiffFile {
	if pf := a.activePreviewFile(); pf != nil {
		return pf
	}
	th := a.activeThread()
	if th == nil || len(th.Files) == 0 {
		return nil
	}
	idx := a.ActiveFileIdx
	if idx < 0 || idx >= len(th.Files) {
		idx = 0
	}
	return th.Files[idx]
}

func isMarkdownFilePath(p string) bool {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(p))) {
	case ".md", ".markdown", ".mdx":
		return true
	default:
		return false
	}
}

func canPreviewMarkdown(cur *DiffFile) bool {
	if cur == nil || cur.PanelDiff == nil || cur.PanelDiff.New == nil {
		return false
	}
	if cur.ChangeKind == "D" {
		return false
	}
	p := cur.Path
	if p == "" {
		p = cur.Name
	}
	return isMarkdownFilePath(p)
}

func defaultMarkdownPreview(th *Thread, cur *DiffFile) bool {
	if !canPreviewMarkdown(cur) || cur.previewLine > 0 {
		return false
	}
	// During active agent execution, default to Diff so live incremental edits
	// stay easy to follow without rendered layout jumping.
	if th != nil && th.Status == StatusRunning {
		return false
	}
	// Read-only / unchanged files (ChangeKind == "") and newly created Markdown
	// documents (ChangeKind == "A") default to rendered preview; modified files
	// ("M") default to Diff so line-level edits are immediately reviewable.
	return cur.ChangeKind == "" || cur.ChangeKind == "A"
}

func mdPreviewKey(th *Thread, cur *DiffFile) string {
	tid := ""
	if th != nil {
		tid = th.ID
	}
	return tid + ":" + cleanRelPath(cur.Path)
}

func (a *App) isShowingMarkdownPreview(th *Thread, cur *DiffFile) bool {
	if !canPreviewMarkdown(cur) {
		return false
	}
	if a.mdPreviewOverride != nil {
		if v, ok := a.mdPreviewOverride[mdPreviewKey(th, cur)]; ok {
			return v
		}
	}
	return defaultMarkdownPreview(th, cur)
}

func (a *App) setMarkdownPreview(th *Thread, cur *DiffFile, preview bool) {
	if !canPreviewMarkdown(cur) {
		return
	}
	if a.mdPreviewOverride == nil {
		a.mdPreviewOverride = map[string]bool{}
	}
	a.mdPreviewOverride[mdPreviewKey(th, cur)] = preview
	a.markDiff()
}

func (a *App) activeDiffFileKey() string {
	th := a.activeThread()
	cur := a.activeDiffPanelFile()
	if th == nil || cur == nil || (cur.PanelDiff == nil && cur.snapshot == nil) {
		return ""
	}
	mode := "diff"
	if a.isShowingMarkdownPreview(th, cur) {
		mode = "md"
	}
	prefix := "file"
	rev := uint64(0)
	if pf := a.activePreviewFile(); pf != nil {
		prefix = "preview"
		rev = a.previewRev
	}
	var identity any = cur.snapshot
	if identity == nil && cur.PanelDiff != nil {
		identity = cur.PanelDiff.New
	}
	return fmt.Sprintf("%s:%s:%s:%s:%p:%d:%d:%d", prefix, th.ID, cur.Path, mode, identity, rev, a.DiffLayout, a.review.revision)
}

func bumpSig(sig *ui.Signal[int]) {
	if sig != nil {
		sig.Set(sig.Peek() + 1)
	}
}

func trackRev(rev **ui.Signal[int]) {
	if *rev == nil {
		*rev = ui.NewSignal(0)
	}
	(*rev).Get()
}

// Chat actions refresh all of their bindings. Output, activity and terminal
// logs can also change independently while those controls stay mounted.
func (a *App) trackChat(rev **ui.Signal[int]) {
	a.sig.chatRev.Get()
	trackRev(rev)
}

func (t *Thread) watchStatus() ThreadStatus {
	// A second request in an already waiting session leaves the filtered
	// sidebar unchanged. Only the status value affects membership.
	if t.statusSig == nil {
		t.statusSig = ui.NewSignal(t.Status)
	}
	return t.statusSig.Get()
}

func (t *Thread) watchUnread() bool {
	trackRev(&t.turnRev)
	return t.Unread
}

type streamUpdate struct {
	thread   *Thread
	activity bool
}

// A hidden window can stop receiving frames. Apply the events immediately
// for persistence and approvals, but publish their UI changes once per frame.
func (a *App) bindStreamFrame() {
	a.sig.streamMessages = make(map[*Message]streamUpdate)
	// Shaping an ever-growing paragraph dominates stream frame costs. For
	// large prose bursts cap text layout near 30 Hz, while first tokens,
	// tool activity, questions and terminal state are never delayed.
	a.sig.streamFrame = ui.OnFrame(func(frame ui.Frame) bool {
		for msg, update := range a.sig.streamMessages {
			if !update.activity && msg.ThinkingLive && len(msg.Text) >= 4<<10 {
				row := a.viewState.mounted[msg]
				if frame.Now.Before(row.nextLongText) {
					continue
				}
				if row.refs > 0 {
					row.nextLongText = frame.Now.Add(32 * time.Millisecond)
					a.viewState.mounted[msg] = row
				}
			}
			delete(a.sig.streamMessages, msg)
			msg.syncSignals()
			if update.activity {
				bumpSig(msg.activityRev)
			}
			bumpSig(update.thread.outputRev)
		}
		return len(a.sig.streamMessages) != 0
	})
	a.sig.streamFrame.Stop()
}

func (a *App) syncAgentEvent(th *Thread, msg *Message, kind agent.EventKind) {
	if !a.canSyncSignals() {
		return
	}
	setIfDiff(th.statusSig, th.Status)
	switch kind {
	case agent.EventText, agent.EventThinking, agent.EventToolUpdate:
		update := a.sig.streamMessages[msg]
		update.thread = th
		update.activity = update.activity || kind != agent.EventText
		a.sig.streamMessages[msg] = update
		a.sig.streamFrame.Start()
		return
	}
	// Publish any held text before a control or completion event. The row
	// must expose the final reply, even when the window stops requesting frames.
	if update, queued := a.sig.streamMessages[msg]; queued {
		delete(a.sig.streamMessages, msg)
		msg.syncSignals()
		if update.activity {
			bumpSig(msg.activityRev)
		}
	}
	switch kind {
	case agent.EventToolStart, agent.EventToolEnd,
		agent.EventToolDiscard, agent.EventStatus, agent.EventPlan, agent.EventTurnCompleted:
		bumpSig(msg.activityRev)
	case agent.EventLog:
		bumpSig(th.terminalRev)
	case agent.EventSession:
		bumpSig(th.terminalRev)
		bumpSig(th.sessionRev)
	case agent.EventSessionConfig:
		bumpSig(th.sessionRev)
		fallthrough
	case agent.EventUsage, agent.EventSuggestions:
		// Usage and suggestions only appear in the footer after the reply finishes.
		if msg != nil && !msg.ThinkingLive {
			bumpSig(th.turnRev)
		}
	case agent.EventCommands, agent.EventSessionInfo:
		bumpSig(th.sessionRev)
		return
	default:
		bumpSig(msg.activityRev)
		a.syncThreadTurn(th)
		return
	}
	bumpSig(th.outputRev)
}

// Rebuilding a whole section between pointer down and up cancels its click.
// Update the affected turn and its status indicators in place.
func (a *App) syncThreadTurn(th *Thread) {
	if !a.canSyncSignals() {
		return
	}
	a.syncScalarSignals()
	bumpSig(th.turnRev)
	bumpSig(th.outputRev)
	bumpSig(th.terminalRev)
}

func setIfDiff[T comparable](sig *ui.Signal[T], v T) {
	if sig != nil && sig.Peek() != v {
		sig.Set(v)
	}
}

func (a *App) syncScalarSignals() {
	if !a.sig.inited {
		return
	}
	setIfDiff(a.sig.themeMode, a.ThemeMode)
	setIfDiff(a.sig.fontSize, a.EffectiveFontSize())
	setIfDiff(a.sig.uiFont, a.EffectiveUIFont())
	setIfDiff(a.sig.monoFont, a.EffectiveMonoFont())
	setIfDiff(a.sig.locale, a.LocaleOverride)
	setIfDiff(a.sig.showOnboarding, a.ShowOnboarding)
	setIfDiff(a.sig.showSettings, a.ShowSettings)
	setIfDiff(a.sig.showPluginCenter, a.ShowPluginCenter)
	setIfDiff(a.sig.sidebarHidden, a.SidebarHidden)
	a.syncRightPanelBridge()
	setIfDiff(a.sig.showPR, a.prs.panel != nil)
	setIfDiff(a.sig.showDiff, a.shouldShowDiffPanel())
	setIfDiff(a.sig.rightPanelVisible, a.isRightPanelVisible())
	setIfDiff(a.sig.rightPanelExpanded, a.isRightPanelExpanded())
	setIfDiff(a.sig.bottomTermVisible, a.isBottomTerminalVisible())
	a.SidebarWidth = clampSidebarWidth(a.SidebarWidth)
	setIfDiff(a.sig.sidebarWidth, a.SidebarWidth)
	setIfDiff(a.sig.diffChatPct, a.diffPctFromWidth())
	setIfDiff(a.sig.chatLayout, a.chatLayout)
	setIfDiff(a.sig.diffFileKey, a.activeDiffFileKey())

	setIfDiff(a.sig.sidebarSearchOpen, a.SidebarSearchOpen)
	setIfDiff(a.sig.searchQuery, a.SearchQuery)
	setIfDiff(a.sig.statusFilter, a.StatusFilter)
	setIfDiff(a.sig.diffLayout, a.DiffLayout)

	setIfDiff(a.sig.settingsSearch, a.SettingsSearch)
	setIfDiff(a.sig.settingsSection, a.SettingsSection)
	setIfDiff(a.sig.activePluginSettingsKey, a.pluginUI.activeSettingsKey)
	setIfDiff(a.sig.externalEditor, a.ExternalEditor)
	setIfDiff(a.sig.customEditorCmd, a.CustomEditorCmd)
	setIfDiff(a.sig.terminalShell, a.TerminalShell)
	setIfDiff(a.sig.terminalPosition, config.NormalizeTerminalPosition(a.TerminalPosition))
	setIfDiff(a.sig.proxyURL, a.ProxyURL)
	setIfDiff(a.sig.noProxy, a.NoProxy)
	setIfDiff(a.sig.compactDensity, a.CompactDensity)
	setIfDiff(a.sig.floatingCanvas, a.FloatingCanvas)
	setIfDiff(a.sig.motionMode, config.NormalizeMotionMode(a.MotionMode))
	setIfDiff(a.sig.runSetupScript, a.RunSetupScript)
	setIfDiff(a.sig.tmuxPersist, a.TmuxPersist)
	setIfDiff(a.sig.notifyApproval, a.NotifyApproval)
	setIfDiff(a.sig.notifyComplete, a.NotifyComplete)
	setIfDiff(a.sig.notifyQuietStart, a.NotifyQuietStart)
	setIfDiff(a.sig.notifyQuietEnd, a.NotifyQuietEnd)
	setIfDiff(a.sig.disableAutoUpdate, a.DisableAutoUpdate)
	setIfDiff(a.sig.mobileSyncEnabled, a.MobileSyncEnabled)
	setIfDiff(a.sig.customSyncURL, a.CustomSyncURL)
	setIfDiff(a.sig.relayURL, a.RelayURL)
	setIfDiff(a.sig.relaySecret, a.RelaySecret)
	setIfDiff(a.sig.relayPairCode, a.RelayPairCode)
	setIfDiff(a.sig.workspaceName, a.WorkspaceName)
	setIfDiff(a.sig.worktreeRoot, a.WorktreeRoot)
	setIfDiff(a.sig.thinkingDisplayMode, config.NormalizeThinkingDisplayMode(a.ThinkingDisplayMode))
	setIfDiff(a.sig.defaultBaseBranch, a.DefaultBaseBranch)
	setIfDiff(a.sig.hookPort, a.HookPort)

	setIfDiff(a.sig.cmdPaletteOpen, a.CommandPalette.Open)
	setIfDiff(a.sig.cmdPaletteQuery, a.CommandPalette.Query)
	setIfDiff(a.sig.cmdPaletteSelected, a.CommandPalette.Selected)
	setIfDiff(a.sig.renameOpen, a.RenameTab.Open)
	setIfDiff(a.sig.renameDraft, a.RenameTab.Draft)
	setIfDiff(a.sig.inlineTitleActive, a.InlineTitleEdit.Active)
	setIfDiff(a.sig.inlineTitleDraft, a.InlineTitleEdit.Draft)
	setIfDiff(a.sig.confirmDeleteOpen, a.ConfirmDelete.Open)
	setIfDiff(a.sig.confirmQuitOpen, a.confirmQuitOpen)
	setIfDiff(a.sig.commitOpen, a.CommitModal.Open)
	setIfDiff(a.sig.commitMsg, a.CommitModal.Message)
	setIfDiff(a.sig.createProjectOpen, a.CreateProject.Open)
	setIfDiff(a.sig.createProjectName, a.CreateProject.Name)
	setIfDiff(a.sig.folderImportOpen, a.FolderImport.Open)
	setIfDiff(a.sig.updateModalOpen, a.Update.ModalOpen)
	setIfDiff(a.sig.mobileQRModalOpen, a.MobileQRModalOpen)
	setIfDiff(a.sig.usageModalOpen, a.UsageModal.Open)
	setIfDiff(a.sig.tabMenuOpen, a.TabMenu.Open)
	setIfDiff(a.sig.tabMenuSubmenu, a.TabMenu.ShowSplitSubmenu)
	setIfDiff(a.sig.topBarMenuOpen, a.TopBarMenu.Open)
	setIfDiff(a.sig.topBarMenuSub, a.TopBarMenu.Submenu)
	setIfDiff(a.sig.rightPanelAddMenuOpen, a.RightPanel.AddMenuOpen)
	setIfDiff(a.sig.rightPanelTabMenuOpen, a.RightPanel.TabMenuOpen)
	setIfDiff(a.sig.taskOverviewOpen, a.TaskOverview.Open)
	setIfDiff(a.sig.modelPickerOpen, a.ModelPicker.Open)
	setIfDiff(a.sig.simplePickerOpen, a.SimplePicker.Open)
	setIfDiff(a.sig.langPickerOpen, a.LangPicker.Open)
	setIfDiff(a.sig.fontPickerOpen, a.FontPicker.Open)
	setIfDiff(a.sig.fontPickerSearch, a.FontPicker.Query)
	setIfDiff(a.sig.lightboxOpen, a.LightboxImagePath != "")

	for _, p := range a.Panes {
		setIfDiff(p.activeTabKey, a.tabKey(p))
		for _, tab := range p.Tabs {
			tab.syncSignals()
		}
	}
	for _, th := range a.Threads {
		setIfDiff(th.statusSig, th.Status)
	}
	// Offscreen messages have no UI consumers. Recreating their signals
	// from current fields when mounted avoids walking all stored histories.
	for msg := range a.viewState.mounted {
		msg.syncSignals()
	}
	a.syncSleepInhibitor()
	a.syncDockBadge()

	if a.pendingToast != "" && a.uiCtx != nil {
		msg := a.pendingToast
		a.pendingToast = ""
		a.uiCtx.Toast(msg)
	}
}

// Sync pushes App's mutable Go fields into the retained 1.0 signal graph.
// Safe to call from event handlers, main.go Win.Update callbacks, runOnUI,
// or headless tests after mutating App fields directly.
func (a *App) canSyncSignals() bool {
	return a.sig.inited && !a.deferSignalSync.Load()
}

func (a *App) Sync() {
	a.ensureVisibleHistories()
	a.ensureVisibleDiffs()
	a.syncRightPanelSessionScope()
	if !a.canSyncSignals() {
		return
	}
	a.syncScalarSignals()
	bumpSig(a.sig.sidebarRev)
	bumpSig(a.sig.tabsRev)
	bumpSig(a.sig.chatRev)
	a.flushDirtyLocalImages()
	bumpSig(a.sig.diffRev)
	bumpSig(a.sig.rightPanelRev)
	bumpSig(a.sig.overlayRev)
	bumpSig(a.sig.settingsRev)
	bumpSig(a.sig.onboardingRev)
}

func (a *App) markScreen() {
	a.syncDeviceMirrorVisibility()
	if !a.canSyncSignals() {
		return
	}
	a.syncScalarSignals()
	bumpSig(a.sig.screenRev)
}

func (a *App) markSidebar() {
	if !a.canSyncSignals() {
		return
	}
	a.syncScalarSignals()
	bumpSig(a.sig.sidebarRev)
}

// Keep the surrounding buttons mounted while warnings appear and disappear.
func (a *App) watchOverlap(th *Thread, path string) *ui.Memo[string] {
	return ui.NewMemo(func() string {
		a.sig.overlapRev.Get()
		return a.overlapWarning(th, path)
	})
}

// Polling another checkout must not rebuild the open panel or the sidebar rows.
func (a *App) markPR(raw string) {
	if !a.canSyncSignals() {
		return
	}
	bumpSig(a.sig.prRev)
	if p := a.prs.panel; p != nil && (p.url == raw || !a.matchesPRPanel(p, a.activeThread())) {
		a.markDiff()
	}
}

func (a *App) markPanes() {
	if !a.canSyncSignals() {
		return
	}
	a.syncScalarSignals()
	bumpSig(a.sig.panesRev)
	bumpSig(a.sig.tabsRev)
	bumpSig(a.sig.chatRev)
}

func (a *App) markTabs() {
	a.ensureVisibleHistories()
	a.ensureVisibleDiffs()
	a.syncRightPanelSessionScope()
	if !a.canSyncSignals() {
		return
	}
	a.syncScalarSignals()
	bumpSig(a.sig.tabsRev)
	bumpSig(a.sig.sidebarRev)
	bumpSig(a.sig.diffRev)
}

func (a *App) flushDirtyLocalImages() {
	if a.localImagesDirty {
		a.localImagesDirty = false
		bumpSig(a.sig.localImageRev)
	}
}

func (a *App) markChat() {
	if !a.canSyncSignals() {
		return
	}
	a.syncScalarSignals()
	bumpSig(a.sig.chatRev)
	a.flushDirtyLocalImages()
}

func (a *App) markDiff() {
	if !a.canSyncSignals() {
		return
	}
	a.syncScalarSignals()
	bumpSig(a.sig.diffRev)
}

func (a *App) markOverlays() {
	if !a.canSyncSignals() {
		return
	}
	a.syncScalarSignals()
	bumpSig(a.sig.overlayRev)
}

func (a *App) markSettings() {
	if !a.canSyncSignals() {
		return
	}
	a.syncScalarSignals()
	bumpSig(a.sig.settingsRev)
}

func (a *App) markOnboarding() {
	if !a.canSyncSignals() {
		return
	}
	a.syncScalarSignals()
	bumpSig(a.sig.onboardingRev)
}

func (a *App) markShortcuts() {
	if !a.canSyncSignals() {
		return
	}
	bumpSig(a.sig.shortcutsRev)
}

// applyWindowTheme configures MyGo's light/dark theme for the current ThemeMode.
func (a *App) applyWindowTheme(c *ui.Context, mode int) {
	if c == nil {
		return
	}
	lightPal := components.NewPalette(false)
	lightPal.UIFont = a.EffectiveUIFont()
	lightPal.MonoFont = a.EffectiveMonoFont()
	darkPal := components.NewPalette(true)
	darkPal.UIFont = a.EffectiveUIFont()
	darkPal.MonoFont = a.EffectiveMonoFont()
	lightUI := components.UITheme(lightPal)
	darkUI := components.UITheme(darkPal)
	switch mode {
	case 1:
		c.SetTheme(lightUI)
	case 2:
		c.SetTheme(darkUI)
	default:
		c.SetThemes(lightUI, darkUI)
	}
}

// applyMotionPolicy configures MyGo's native motion policy for MotionMode.
func (a *App) applyMotionPolicy(c *ui.Context, mode int) {
	if c == nil {
		return
	}
	switch config.NormalizeMotionMode(mode) {
	case config.MotionModeFull:
		c.SetMotion(ui.MotionFull)
	case config.MotionModeReduced:
		c.SetMotion(ui.MotionReduced)
	default:
		c.SetMotion(ui.MotionSystem)
	}
}

// bindFieldEffects registers one-time effects that keep plain struct fields
// synchronized when interactive MyGo 1.0 widgets update their bound signals
// (e.g., dragging a Split, typing in a TextInput, or pressing Escape on DialogBase).
// None of these effects write to signals, so OwnedWrites stays zero.
func (a *App) bindFieldEffects(c *ui.Context) {
	a.bindStreamFrame()
	ui.Effect(func() {
		mode := a.sig.themeMode.Get()
		_ = a.sig.uiFont.Get()
		_ = a.sig.monoFont.Get()
		a.ThemeMode = mode
		a.applyWindowTheme(c, mode)
	})
	ui.Effect(func() {
		size := a.sig.fontSize.Get()
		c.SetZoom(float32(size) / components.BaseFontSize)
	})
	ui.Effect(func() {
		mode := config.NormalizeMotionMode(a.sig.motionMode.Get())
		a.MotionMode = mode
		a.applyMotionPolicy(c, mode)
	})
	ui.Effect(func() { a.SidebarWidth = a.sig.sidebarWidth.Get() })
	ui.Effect(func() {
		pct := a.sig.diffChatPct.Get()
		if tab := a.activeFrameTab(); tab != nil {
			tab.activityChatPct = pct
			return
		}
		a.DiffWidth = (100 - pct) * 11.5
	})
	ui.Effect(func() { a.SidebarSearchOpen = a.sig.sidebarSearchOpen.Get() })
	ui.Effect(func() { a.SearchQuery = a.sig.searchQuery.Get() })
	ui.Effect(func() { a.StatusFilter = a.sig.statusFilter.Get() })
	ui.Effect(func() { a.DiffLayout = a.sig.diffLayout.Get() })
	ui.Effect(func() { a.SettingsSearch = a.sig.settingsSearch.Get() })
	ui.Effect(func() { a.SettingsSection = a.sig.settingsSection.Get() })
	ui.Effect(func() { a.pluginUI.activeSettingsKey = a.sig.activePluginSettingsKey.Get() })
	ui.Effect(func() { a.ExternalEditor = a.sig.externalEditor.Get() })
	ui.Effect(func() { a.CustomEditorCmd = a.sig.customEditorCmd.Get() })
	ui.Effect(func() { a.TerminalShell = a.sig.terminalShell.Get() })
	ui.Effect(func() { a.ProxyURL = a.sig.proxyURL.Get() })
	ui.Effect(func() { a.NoProxy = a.sig.noProxy.Get() })
	ui.Effect(func() { a.CompactDensity = a.sig.compactDensity.Get() })
	ui.Effect(func() { a.FloatingCanvas = a.sig.floatingCanvas.Get() })
	ui.Effect(func() {
		a.RunSetupScript = a.sig.runSetupScript.Get()
		a.syncEngineWorktreeConfig()
	})
	ui.Effect(func() { a.TmuxPersist = a.sig.tmuxPersist.Get() })
	ui.Effect(func() { a.NotifyApproval = a.sig.notifyApproval.Get() })
	ui.Effect(func() { a.NotifyComplete = a.sig.notifyComplete.Get() })
	ui.Effect(func() { a.NotifyQuietStart = a.sig.notifyQuietStart.Get() })
	ui.Effect(func() { a.NotifyQuietEnd = a.sig.notifyQuietEnd.Get() })
	ui.Effect(func() { a.DisableAutoUpdate = a.sig.disableAutoUpdate.Get() })
	ui.Effect(func() { a.MobileSyncEnabled = a.sig.mobileSyncEnabled.Get() })
	ui.Effect(func() { a.CustomSyncURL = a.sig.customSyncURL.Get() })
	ui.Effect(func() { a.RelayURL = a.sig.relayURL.Get() })
	ui.Effect(func() { a.RelaySecret = a.sig.relaySecret.Get() })
	ui.Effect(func() { a.RelayPairCode = a.sig.relayPairCode.Get() })
	ui.Effect(func() { a.WorkspaceName = a.sig.workspaceName.Get() })
	ui.Effect(func() {
		a.WorktreeRoot = a.sig.worktreeRoot.Get()
		a.syncEngineWorktreeConfig()
	})
	ui.Effect(func() { a.DefaultBaseBranch = a.sig.defaultBaseBranch.Get() })
	ui.Effect(func() { a.HookPort = a.sig.hookPort.Get() })

	ui.Effect(func() { a.CommandPalette.Open = a.sig.cmdPaletteOpen.Get() })
	ui.Effect(func() { a.CommandPalette.Query = a.sig.cmdPaletteQuery.Get() })
	ui.Effect(func() { a.CommandPalette.Selected = a.sig.cmdPaletteSelected.Get() })
	ui.Effect(func() { a.RenameTab.Open = a.sig.renameOpen.Get() })
	ui.Effect(func() { a.RenameTab.Draft = a.sig.renameDraft.Get() })
	ui.Effect(func() { a.InlineTitleEdit.Draft = a.sig.inlineTitleDraft.Get() })
	ui.Effect(func() { a.ConfirmDelete.Open = a.sig.confirmDeleteOpen.Get() })
	ui.Effect(func() { a.confirmQuitOpen = a.sig.confirmQuitOpen.Get() })
	ui.Effect(func() { a.CommitModal.Open = a.sig.commitOpen.Get() })
	ui.Effect(func() { a.CommitModal.Message = a.sig.commitMsg.Get() })
	ui.Effect(func() { a.CreateProject.Open = a.sig.createProjectOpen.Get() })
	ui.Effect(func() { a.CreateProject.Name = a.sig.createProjectName.Get() })
	ui.Effect(func() { a.FolderImport.Open = a.sig.folderImportOpen.Get() })
	ui.Effect(func() { a.Update.ModalOpen = a.sig.updateModalOpen.Get() })
	ui.Effect(func() { a.MobileQRModalOpen = a.sig.mobileQRModalOpen.Get() })
	ui.Effect(func() { a.TabMenu.ShowSplitSubmenu = a.sig.tabMenuSubmenu.Get() })
	ui.Effect(func() { a.FontPicker.Query = a.sig.fontPickerSearch.Get() })
	ui.Effect(func() {
		if !a.sig.lightboxOpen.Get() && a.LightboxImagePath != "" {
			if a.cancelViewerLayer() {
				a.sig.lightboxOpen.Set(true)
				bumpSig(a.sig.overlayRev)
			} else {
				a.closeImageLightbox()
			}
		}
	})
	prevWindowActive := true
	if a.windowActive != nil {
		prevWindowActive = ui.Untrack(a.windowActive.Get)
	}
	// Clear background-generated unread markers on visible tabs when the window
	// returns to the foreground; Post keeps signal writes outside the effect.
	ui.Effect(func() {
		if a.windowActive == nil {
			return
		}
		active := a.windowActive.Get()
		wasActive := prevWindowActive
		prevWindowActive = active
		if active && !wasActive {
			c.Post(func() {
				a.clearAutoUnreadVisibleThreads()
				if a.Win != nil {
					a.refreshVisibleBranches()
				}
			})
		}
	})
}
