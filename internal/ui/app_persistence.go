package mycodeui

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"mycode/internal/agent"
	"mycode/internal/components"
	"mycode/internal/config"
	"mycode/internal/core"
	"mycode/internal/git"
	"mycode/internal/i18n"
	"mycode/internal/remote"
	"mycode/internal/storage"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
)

type persistJob struct {
	run         func()
	replaceable bool
}

func (a *App) enqueuePersist(fn func()) {
	a.queuePersistence(persistJob{run: fn})
}

// Only adjacent, not-yet-started snapshots may be replaced. Agent launch,
// acknowledgements, profile switches and all other callbacks are barriers.
func (a *App) queuePersistence(job persistJob) {
	if a.Win == nil {
		job.run()
		return
	}
	a.persistMu.Lock()
	defer a.persistMu.Unlock()
	n := len(a.persistJobs)
	if job.replaceable && n > 1 && a.persistJobs[n-1].replaceable {
		a.persistJobs[n-1] = job
		return
	}
	a.persistWG.Add(1)
	a.persistJobs = append(a.persistJobs, job)
	if n == 0 {
		go a.drainPersistence()
	}
}

func (a *App) drainPersistence() {
	a.persistMu.Lock()
	defer a.persistMu.Unlock()
	for len(a.persistJobs) > 0 {
		job := a.persistJobs[0]
		a.persistMu.Unlock()
		job.run()
		a.persistMu.Lock()
		a.persistJobs[0] = persistJob{}
		a.persistJobs = a.persistJobs[1:]
		a.persistWG.Done()
	}
	a.persistJobs = nil
}

func buildSavedMessages(th *Thread) []config.SavedMessage {
	if th == nil || len(th.Messages) == 0 {
		return nil
	}
	var a *App
	ct := a.projectUIThreadToCore(th, threadProjectOptions{
		includeMessages: true,
		forPersist:      true,
	})
	return core.ExportWorkspaceMessages(&ct)
}

func threadMessagesFingerprint(th *Thread) string {
	return core.SavedMessagesFingerprint(buildSavedMessages(th))
}

func (a *App) savePreferences() {
	a.savePreferencesAfter(nil)
}

// SaveSettings writes the complete workspace index (including layout and
// sidebar metadata), without projecting any transcript or queued draft.
func (a *App) SaveSettings() {
	a.saveWorkspace(nil, false, nil)
}

func (a *App) saveThreads(changed ...*Thread) {
	a.saveWorkspace(changed, false, nil)
}

// Save the live tail and any earlier rows marked dirty. A callback makes
// this exact snapshot a barrier for launch or acknowledgement.
func (a *App) saveThreadAfter(th *Thread, onSaved func(error)) {
	a.saveWorkspace([]*Thread{th}, true, onSaved)
}

// Full checkpoints remain available for migration, explicit saves and close.
func (a *App) savePreferencesAfter(onSaved func(error)) {
	a.saveWorkspace(a.Threads, false, onSaved)
}

// A turn may also update an earlier reply (steering, approvals, late diffs).
// Search backwards so the usual live-reply case is constant time.
func (th *Thread) dirtyMessage(m *Message) {
	for i := len(th.Messages) - 1; i >= 0; i-- {
		if th.Messages[i] == m {
			th.dirtyRow(i)
			return
		}
	}
	th.savePrefix = 0
}

// Fold nearby edits into the existing suffix. A distant edit is an
// independent replacement and must never truncate intervening history.
func (th *Thread) dirtyRow(i int) {
	if th.savePrefix-i <= 8 {
		th.savePrefix = min(th.savePrefix, i)
		return
	}
	if th.dirtyRows == nil {
		th.dirtyRows = make(map[int]bool)
	}
	th.dirtyRows[historyOffset(th.history)+i] = true
}

func (a *App) saveReply(th *Thread, m *Message) {
	th.dirtyMessage(m)
	a.saveThreadAfter(th, nil)
}

// Always include the old last row. It owns the queue until the next turn
// moves that checkpoint to the new last row.
func (th *Thread) stagedMessages() {
	th.savePrefix = max(0, len(th.Messages)-1)
	th.dirtyRows = nil
}

func (a *App) saveWorkspace(changed []*Thread, tailOnly bool, onSaved func(error)) {
	if a.PrefsPath == "" {
		if onSaved != nil {
			onSaved(errors.New("MyCode preferences path is unavailable"))
		}
		return
	}
	sidebar := config.SavedSidebar{
		Hidden:            a.SidebarHidden,
		PinnedCollapsed:   a.PinnedSectionCollapsed,
		ProjectsCollapsed: a.ProjectsSectionCollapsed,
		ChatsCollapsed:    a.ChatsSectionCollapsed,
		ProjectSort:       normalizeProjectSort(a.ProjectSort),
		ProjectDisplay:    normalizeProjectDisplay(a.ProjectDisplay),
		ProjectFilterID:   a.effectiveProjectFilterID(),
	}
	if len(a.PluginSectionCollapsed) > 0 {
		for k, v := range a.PluginSectionCollapsed {
			if v && strings.TrimSpace(k) != "" {
				if sidebar.PluginSectionCollapsed == nil {
					sidebar.PluginSectionCollapsed = make(map[string]bool)
				}
				sidebar.PluginSectionCollapsed[k] = true
			}
		}
	}
	for _, r := range a.Repos {
		if !r.IsDemo && a.RepoCollapsed[r.ID] {
			if sidebar.CollapsedRepos == nil {
				sidebar.CollapsedRepos = make(map[string]bool)
			}
			sidebar.CollapsedRepos[r.ID] = true
		}
	}

	prefsPath := a.PrefsPath
	if a.workspaceWriter == nil || a.workspaceWriter.Path() != prefsPath {
		a.workspaceWriter = newWorkspaceSaver(prefsPath, 0)
		tailOnly = false
	}
	writer := a.workspaceWriter
	index := writer.index
	delta := tailOnly && index != nil && len(changed) < len(a.Threads) && maps.Equal(index.collapsed, a.WorktreeCardCollapsed) && slices.Equal(index.threads, a.Threads)
	if delta {
		for _, th := range changed {
			if th == nil || !index.active[th.ID] {
				delta = false
				break
			}
		}
	}
	project := a.Threads
	if delta {
		project = changed
	}
	var (
		savedThreads = make([]config.SavedThread, 0, len(project))
		edits        = make(map[*Thread]bool, len(changed))
		changes      = make(storage.Transcripts, len(changed))
		patches      storage.MessagePatches
		activeIDs    = make(map[string]bool, len(project))
	)
	for _, th := range changed {
		edits[th] = true
	}
	reg := a.providerRegistry()
	for _, th := range project {
		if th.IsDemo {
			continue
		}
		activeIDs[th.ID] = true
		if !delta && len(a.WorktreeCardCollapsed) > 0 && !th.isQuickChat() {
			key := worktreeGroupKey(th)
			if a.WorktreeCardCollapsed[key] {
				if sidebar.CollapsedWorktrees == nil {
					sidebar.CollapsedWorktrees = make(map[string]bool)
				}
				sidebar.CollapsedWorktrees[key] = true
			}
		}
		includeMessages := edits[th]
		opts := threadProjectOptions{includeMessages: includeMessages, forPersist: true}
		if includeMessages && tailOnly && th.savePrefix > 0 && th.savePrefix < len(th.Messages) {
			start := writer.tailStart(th.ID, th.history, th.savePrefix)
			if start > 0 {
				opts.page = &core.MessagePage{Start: start, End: len(th.Messages)}
			}
		}
		ct := a.projectUIThreadToCore(th, opts)
		if includeMessages {
			changes[th.ID] = core.ExportWorkspaceMessages(&ct)
			th.savedActivityUnix = ct.LastActiveUnix
			skipped := 0
			if opts.page != nil {
				skipped = opts.page.Start
				ct.History = &config.DeferredHistory{Count: historyOffset(th.history) + skipped}
			}
			for pos := range th.dirtyRows {
				local := pos - historyOffset(th.history)
				if local < 0 || local >= skipped {
					continue
				}
				if patches == nil {
					patches = make(storage.MessagePatches)
				}
				if patches[th.ID] == nil {
					patches[th.ID] = make(map[int]config.SavedMessage)
				}
				patches[th.ID][pos] = projectSavedRow(th, th.Messages[local])
			}
			th.stagedMessages()
			if len(ct.Messages)+skipped != len(th.Messages) {
				// Nil entries are skipped by projection, so ordinals no longer align.
				th.savePrefix = 0
			}
		}
		savedThreads = append(savedThreads, core.ExportSavedThread(&ct, reg))
	}

	if delta {
		activeIDs = index.active
		sidebar.CollapsedWorktrees = index.savedCollapsed
	} else {
		index = &workspaceIndex{
			threads: slices.Clone(a.Threads), active: activeIDs, headers: savedThreads,
			collapsed: maps.Clone(a.WorktreeCardCollapsed), savedCollapsed: sidebar.CollapsedWorktrees,
		}
		writer.index = index
	}
	indexPrefs := a.currentPreferencesSnapshot()
	indexPrefs.Threads = savedThreads
	indexPrefs.ChatLayout = a.savePaneLayout(a.chatLayout, activeIDs)
	indexPrefs.Sidebar = sidebar
	indexPrefs.SkippedVersion = a.SkippedVersion
	indexPrefs.PluginMigrationDismissed = a.PluginMigrationDismissed

	batch := writer.stageIndex(savedThreads, changes, patches, delta)
	a.queuePersistence(persistJob{replaceable: onSaved == nil, run: func() {
		err := writer.flushIndex(indexPrefs, batch, index, delta)
		if err != nil {
			log.Printf("workspace save: %v", err)
			if eng := a.engineIfInit(); eng != nil {
				eng.PublishSaveError(err)
			}
		}
		if onSaved != nil {
			onSaved(err)
		}
	}})
}

// SavePreferences persists the current user preferences to disk when configured.
func (a *App) SavePreferences() {
	a.savePreferences()
}

func cloneNonEmptyProviderMap(src map[Provider]string) map[string]string {
	var out map[string]string
	for k, v := range src {
		if v = strings.TrimSpace(v); k != "" && v != "" {
			if out == nil {
				out = make(map[string]string, len(src))
			}
			out[string(k)] = v
		}
	}
	return out
}

func cloneNonEmptyStringMap(src map[string]string) map[string]string {
	var out map[string]string
	for k, v := range src {
		if k, v = strings.TrimSpace(k), strings.TrimSpace(v); k != "" && v != "" {
			if out == nil {
				out = make(map[string]string, len(src))
			}
			out[k] = v
		}
	}
	return out
}

// currentPreferencesSnapshot builds the single canonical Preferences snapshot
// shared by disk persistence and portable settings export.
func (a *App) currentPreferencesSnapshot() config.Preferences {
	var enabled, quotaAgents []string
	seenEnabled := make(map[string]bool, len(a.EnabledAgents))
	for _, m := range a.providerCatalog() {
		if a.EnabledAgents[m.Provider] {
			id := string(m.Provider)
			enabled = append(enabled, id)
			seenEnabled[id] = true
		}
		if a.quota.tracked[m.Provider] {
			quotaAgents = append(quotaAgents, string(m.Provider))
		}
	}
	// Preserve legacy migrated agent selections even before their plugins are installed.
	for _, mig := range agent.OfficialMigratedAgents() {
		id := string(mig.Provider)
		if !seenEnabled[id] && a.EnabledAgents[Provider(id)] {
			enabled = append(enabled, id)
			seenEnabled[id] = true
		}
	}
	var defaultModes map[string]string
	reg := a.providerRegistry()
	for k, v := range a.DefaultModes {
		if k != "" && strings.TrimSpace(string(v)) != "" {
			if defaultModes == nil {
				defaultModes = make(map[string]string, len(a.DefaultModes))
			}
			defaultModes[string(k)] = string(reg.NormalizePermissionMode(agent.Provider(k), v))
		}
	}
	var savedRepos []config.SavedRepo
	for _, r := range a.Repos {
		if r.IsDemo {
			continue
		}
		savedRepos = append(savedRepos, core.ExportSavedRepo(toCoreRepo(r)))
	}
	backgroundRuns := a.BackgroundRuns
	keepInMenuBar := a.KeepInMenuBar
	mobileSyncOn := a.MobileSyncEnabled
	notifyErrorOn := a.NotifyError
	notifySoundOn := a.NotifySound
	dockBadgeOn := a.DockBadgeEnabled
	floatingCanvasOn := a.FloatingCanvas
	return config.Preferences{
		Onboarded:             !a.ShowOnboarding,
		Locale:                a.LocaleOverride,
		EnabledAgents:         enabled,
		QuotaAgents:           quotaAgents,
		QuotaTopBarWindows:    normalizeQuotaTopBarWindows(a.quota.topBarWindows),
		QuotaTopBarWindowsSet: a.quota.topBarWindowsSet,
		QuotaTopBarMetric:     normalizeQuotaTopBarMetric(a.quota.topBarMetric),
		LastProvider:          string(a.LastProvider),
		DefaultModels:         cloneNonEmptyProviderMap(a.DefaultModels),
		DefaultEfforts:        cloneNonEmptyProviderMap(a.DefaultEfforts),
		DefaultModes:          defaultModes,
		LastBaseBranches:      cloneNonEmptyStringMap(a.LastBaseBranches),
		Repos:                 savedRepos,
		WorkspaceName:         a.WorkspaceName,
		ExternalEditor:        a.ExternalEditor,
		ExternalEditorID:      strings.TrimSpace(a.ExternalEditorID),
		CustomEditorCmd:       strings.TrimSpace(a.CustomEditorCmd),
		TerminalShell:         strings.TrimSpace(a.TerminalShell),
		TerminalPosition:      config.NormalizeTerminalPosition(a.TerminalPosition),
		ExternalTerminal:      normalizeExternalTerminal(a.ExternalTerminal),
		ThemeMode:             a.ThemeMode,
		MotionMode:            config.NormalizeMotionMode(a.MotionMode),
		CompactDensity:        a.CompactDensity,
		FloatingCanvas:        &floatingCanvasOn,
		DiffLayout:            a.DiffLayout,
		FontSize:              a.EffectiveFontSize(),
		UIFont:                strings.TrimSpace(a.UIFont),
		MonoFont:              strings.TrimSpace(a.MonoFont),
		WorktreeRoot:          a.WorktreeRoot,
		BaseBranch:            a.DefaultBaseBranch,
		RunSetupScript:        a.RunSetupScript,
		TmuxPersist:           a.TmuxPersist,
		NotifyApproval:        a.NotifyApproval,
		NotifyComplete:        a.NotifyComplete,
		NotifyError:           &notifyErrorOn,
		NotifyOnlyBackground:  a.NotifyOnlyBackground,
		NotifySound:           &notifySoundOn,
		NotifyLevel:           normalizeNotifyLevel(a.NotifyLevel),
		NotifyHidePreview:     a.NotifyHidePreview,
		NotifyQuietEnabled:    a.NotifyQuietEnabled,
		NotifyQuietStart:      normalizeQuietClock(a.NotifyQuietStart, "22:00"),
		NotifyQuietEnd:        normalizeQuietClock(a.NotifyQuietEnd, "08:00"),
		DockBadgeEnabled:      &dockBadgeOn,
		DockBadgeScope:        normalizeDockBadgeScope(a.DockBadgeScope),
		DockBounce:            a.DockBounce,
		HookPort:              a.HookPort,
		HideHookOutput:        a.HideHookOutput,
		ThinkingDisplayMode:   config.NormalizeThinkingDisplayMode(a.ThinkingDisplayMode),
		DisableAutoUpdate:     a.DisableAutoUpdate,
		BackgroundRuns:        &backgroundRuns,
		RestartRecoveryMode:   config.NormalizeRestartRecoveryMode(a.RestartRecoveryMode),
		KeepInMenuBar:         &keepInMenuBar,
		LaunchAtLogin:         a.LaunchAtLogin,
		PreventSleep:          a.PreventSleep,
		StartupBehavior:       normalizeStartupBehavior(a.StartupBehavior),
		ConfirmOnQuit:         a.ConfirmOnQuit,
		DisableNextPrompt:     a.DisableNextPrompt,
		ProxyMode:             config.NormalizeProxyMode(a.ProxyMode),
		ProxyURL:              strings.TrimSpace(a.ProxyURL),
		NoProxy:               strings.TrimSpace(a.NoProxy),
		Shortcuts:             maps.Clone(a.Shortcuts),
		MobileSyncEnabled:     &mobileSyncOn,
		MobileSyncNetwork:     a.MobileSyncNetwork,
		CustomSyncURL:         strings.TrimSpace(a.CustomSyncURL),
		RelayEnabled:          a.RelayEnabled,
		RelayURL:              strings.TrimSpace(a.RelayURL),
		RelayHostID:           strings.TrimSpace(a.RelayHostID),
	}
}

// SetKeepInMenuBar toggles desktop menu bar icon visibility and background
// residency when closing the main window, persisting the choice immediately.
func (a *App) SetKeepInMenuBar(on bool) {
	a.KeepInMenuBar = on
	a.saveWorkspace(nil, true, nil)
	if a.OnKeepInMenuBarChange != nil {
		a.OnKeepInMenuBarChange(on)
	}
	a.markSettings()
}

// TraySnapshot summarizes live workspace, agent, and mobile sync status for the
// desktop menu bar flyout and tray context menu.
type TraySnapshot struct {
	WorkspaceName    string
	Locale           string
	ThemeMode        int
	RunningThreads   int
	WaitingApprovals int
	TotalThreads     int
	RemoteRunning    bool
	PairedDevices    int
	PairingURL       string
	PairingCode      string
	RelayEnabled     bool
	RelayStatus      remote.RelayStatus
}

// TrayStats returns a live point-in-time snapshot of MyCode status for the
// desktop tray flyout. Call on the UI thread (inside Win.Update).
func (a *App) TrayStats() TraySnapshot {
	snap := TraySnapshot{
		WorkspaceName: strings.TrimSpace(a.WorkspaceName),
		Locale:        a.LocaleOverride,
		ThemeMode:     a.ThemeMode,
		TotalThreads:  len(a.Threads),
		RemoteRunning: a.RemoteRunning(),
		PairedDevices: a.RemotePairedDeviceCount(),
		PairingURL:    a.RemotePairingURL(),
		PairingCode:   a.RemotePairingCode(),
		RelayEnabled:  a.RelayEnabled,
		RelayStatus:   a.RemoteRelayStatus(),
	}
	if snap.WorkspaceName == "" {
		snap.WorkspaceName = "MyCode"
	}
	for _, th := range a.Threads {
		if th == nil {
			continue
		}
		if th.Status == StatusRunning {
			snap.RunningThreads++
		}
		if th.Status == StatusWaiting {
			snap.WaitingApprovals++
			continue
		}
		hasPending := false
		for _, m := range th.Messages {
			if m == nil {
				continue
			}
			for _, ap := range m.Approvals {
				if ap != nil && ap.State != ApprovalApproved && ap.State != ApprovalDenied && ap.State != ApprovalCancelled {
					hasPending = true
					break
				}
			}
			if hasPending {
				break
			}
		}
		if hasPending {
			snap.WaitingApprovals++
		}
	}
	return snap
}

// OpenSettings toggles or opens the Arc-styled Settings page.
func (a *App) OpenSettings() {
	a.closeTopBarMenu()
	a.closeQuotaPopover()
	a.ShowOnboarding = false
	a.ShowPluginCenter = false
	a.closeWorkflowPage()
	a.LangPicker.Open = false
	a.closeRepoMenu()
	a.closeFontPicker()
	a.closeModelPicker()
	a.ShowSettings = true
	a.Sync()
}

// OpenSettingsSection opens the Settings page directly on a specific built-in section.
func (a *App) OpenSettingsSection(sec int) {
	a.pluginUI.activeSettingsKey = ""
	a.SettingsSection = sec
	a.SettingsSearch = ""
	a.OpenSettings()
}

// OpenOnboarding reopens the 2-step setup wizard from step 1.
func (a *App) OpenOnboarding() {
	a.ShowPluginCenter = false
	a.closeWorkflowPage()
	a.LangPicker.Open = false
	a.closeRepoMenu()
	a.closeFontPicker()
	a.closeModelPicker()
	a.OnboardingStep = 0
	a.ShowOnboarding = true
	a.Sync()
}

// DisableLiveTerminal disables spawning real PTY subprocesses (useful in
// headless tests where only the fallback log view should run).
func (a *App) DisableLiveTerminal() {
	a.openTerminal = nil
	a.openAgentTerminal = nil
}

// NewTab opens a blank "New Chat" tab in the currently focused chat pane.
func (a *App) NewTab() {
	a.openBlankTab(a.focusedPane())
}

// SetLocale switches the active UI language (any supported BCP 47 tag in
// i18n.Supported, or "" to follow the OS locale) and syncs MyGo's native
// application locale and desktop menu bar when running live.
func (a *App) SetLocale(tag string) {
	if tag == "" {
		a.LocaleOverride = ""
	} else {
		a.LocaleOverride = i18n.Normalize(tag)
	}
	effective := a.LocaleOverride
	if a.Win != nil {
		mygo.App.SetLocale(a.LocaleOverride)
		if effective == "" {
			effective = mygo.App.Locale()
		}
	}
	if a.OnLocaleChanged != nil {
		a.OnLocaleChanged(i18n.Normalize(effective))
	}
}

func (a *App) lang() string {
	if a.LocaleOverride != "" {
		return i18n.Normalize(a.LocaleOverride)
	}
	// Never read reactive uiCtx.Locale() from a background goroutine while
	// deferSignalSync is active; fall back to lastLocale captured on the UI thread.
	if a.uiCtx != nil && !a.deferSignalSync.Load() {
		return i18n.Normalize(a.uiCtx.Locale())
	}
	return a.currentLocaleTag()
}

func (a *App) markCopied(key string) {
	c := a.uiCtx
	if a.copiedUntil == nil {
		a.copiedUntil = map[string]time.Time{}
	}
	now := time.Now()
	if c != nil {
		now = c.Now()
	}
	expiry := now.Add(1600 * time.Millisecond)
	a.copiedUntil[key] = expiry
	a.markChat()
	a.markSettings()
	a.markRightPanel()
	if c != nil {
		c.After(1600*time.Millisecond, func() {
			if cur, ok := a.copiedUntil[key]; ok && !cur.After(expiry) {
				delete(a.copiedUntil, key)
				a.markChat()
				a.markSettings()
				a.markRightPanel()
			}
		})
	}
}

func (a *App) isCopied(key string) bool {
	c := a.uiCtx
	if a.copiedUntil == nil {
		return false
	}
	until, ok := a.copiedUntil[key]
	if !ok {
		return false
	}
	now := time.Now()
	if c != nil {
		now = c.Now()
	}
	if until.After(now) {
		return true
	}
	delete(a.copiedUntil, key)
	return false
}

func (a *App) armConfirm(key string) {
	c := a.uiCtx
	if a.confirmUntil == nil {
		a.confirmUntil = map[string]time.Time{}
	}
	now := time.Now()
	if c != nil {
		now = c.Now()
	}
	expiry := now.Add(3 * time.Second)
	a.confirmUntil[key] = expiry
	a.markChat()
	a.markSidebar()
	a.markOverlays()
	if c != nil {
		c.After(3*time.Second, func() {
			if cur, ok := a.confirmUntil[key]; ok && !cur.After(expiry) {
				delete(a.confirmUntil, key)
				a.markChat()
				a.markSidebar()
				a.markOverlays()
			}
		})
	}
}

func (a *App) isConfirmArmed(key string) bool {
	c := a.uiCtx
	if a.confirmUntil == nil {
		return false
	}
	until, ok := a.confirmUntil[key]
	if !ok {
		return false
	}
	now := time.Now()
	if c != nil {
		now = c.Now()
	}
	if until.After(now) {
		return true
	}
	delete(a.confirmUntil, key)
	return false
}

func (a *App) clearConfirm(key string) {
	delete(a.confirmUntil, key)
	a.markChat()
	a.markSidebar()
	a.markOverlays()
}

func (a *App) toast(msg string) {
	// uiCtx.Toast mutates MyGo's reactive toast signal; defer to pendingToast
	// when called off the UI thread so syncScalarSignals flushes it safely.
	if a.uiCtx != nil && !a.deferSignalSync.Load() {
		a.uiCtx.Toast(msg)
		return
	}
	a.pendingToast = msg
}

func (a *App) t(key string) string {
	return i18n.T(a.lang(), key)
}

func (a *App) tf(key string, args map[string]any) string {
	return i18n.Tf(a.lang(), key, args)
}

func (a *App) toggleLocale() {
	a.SetLocale(i18n.NextLocale(a.lang()))
	a.saveWorkspace(nil, true, nil)
}

// ToggleSidebar returns to the workspace and toggles its sidebar.
func (a *App) ToggleSidebar() {
	if a.ShowOnboarding {
		return
	}
	if a.ShowSettings {
		a.closeSettings()
	}
	a.SidebarHidden = !a.SidebarHidden
	a.closeRepoMenu()
	a.closeSessionMenu()
	a.markScreen()
}

// ToggleDiffPanel returns to the workspace and toggles the changes inspector.
func (a *App) ToggleDiffPanel() {
	if a.ShowOnboarding {
		return
	}
	if a.ShowSettings {
		a.closeSettings()
	}
	a.toggleDiffPanel()
	a.markScreen()
	a.markDiff()
}

// ToggleSplit toggles side-by-side 2-pane chat mode.
func (a *App) ToggleSplit() {
	a.toggleSplitPane()
}

// EffectiveFontSize returns the normalized base UI font size in [11, 18].
func (a *App) EffectiveFontSize() int {
	return config.ClampFontSize(a.FontSize)
}

// EffectiveUIFont returns the active UI font stack, preserving CJK/system fallbacks.
func (a *App) EffectiveUIFont() string {
	return components.ComposeFontStack(a.UIFont, components.UIFont)
}

// EffectiveMonoFont returns the active monospace font stack for code, diffs, and terminals.
func (a *App) EffectiveMonoFont() string {
	return components.ComposeFontStack(a.MonoFont, components.MonoFont)
}

// SetFontSize updates the base font size (clamped to [11, 18]) and persists it.
func (a *App) SetFontSize(size int) {
	clamped := config.ClampFontSize(size)
	if a.FontSize == clamped {
		return
	}
	a.FontSize = clamped
	a.saveWorkspace(nil, true, nil)
	a.markSettings()
}

// AdjustFontSize shifts the base font size by delta DIPs (e.g. +1 or -1).
func (a *App) AdjustFontSize(delta int) {
	a.SetFontSize(a.EffectiveFontSize() + delta)
}

// ResetFontSize restores the default appearance font size.
func (a *App) ResetFontSize() {
	a.SetFontSize(config.DefaultFontSize)
}

// SetUIFont sets the primary interface font family ("" restores MyCode's default).
func (a *App) SetUIFont(family string) {
	trimmed := strings.TrimSpace(family)
	if a.UIFont == trimmed {
		return
	}
	a.UIFont = trimmed
	a.saveWorkspace(nil, true, nil)
	a.Sync()
}

// SetMonoFont sets the primary monospace font family ("" restores MyCode's default)
// and updates any live embedded Ghostty terminals immediately.
func (a *App) SetMonoFont(family string) {
	trimmed := strings.TrimSpace(family)
	if a.MonoFont == trimmed {
		return
	}
	a.MonoFont = trimmed
	a.syncTerminalFonts()
	a.saveWorkspace(nil, true, nil)
	a.Sync()
}

func (a *App) syncTerminalFonts() {
	font := terminal.Font{Family: a.EffectiveMonoFont()}
	for _, th := range a.Threads {
		if th.Term != nil {
			th.Term.SetFont(font)
		}
		if th.AgentTerm != nil {
			th.AgentTerm.SetFont(font)
		}
	}
}

func (a *App) handleTerminalZoom(z terminal.Zoom) bool {
	// Route Cmd+=/Cmd+-/Cmd+0 inside a focused terminal to MyCode's global font
	// size setting so terminal text stays in lockstep with c.SetZoom rather than
	// double-scaling or diverging from the rest of the workspace.
	if z.Reset {
		a.ResetFontSize()
	} else if z.Steps != 0 {
		a.AdjustFontSize(z.Steps)
	}
	return true
}

func (a *App) defaultOpenTerminal(dir string, env []string) (*terminal.Terminal, error) {
	workDir := expandHome(dir)
	if strings.TrimSpace(workDir) == "" {
		workDir, _ = os.Getwd()
	} else if st, err := os.Stat(workDir); err != nil || !st.IsDir() {
		// Never silently fall back to MyCode's own process CWD when a worktree path is missing.
		return nil, fmt.Errorf("worktree directory does not exist: %s", workDir)
	}
	termEnv := env
	if a.ProxyMode == config.ProxyModeCustom && strings.TrimSpace(a.ProxyURL) != "" {
		termEnv = config.ApplyProxyEnv(env, a.ProxyMode, a.ProxyURL, a.NoProxy)
	}
	return terminal.New(terminal.Options{
		Command:          git.ResolveTerminalShellCommand(a.TerminalShell),
		Dir:              workDir,
		Env:              termEnv,
		Font:             terminal.Font{Family: a.EffectiveMonoFont()},
		OnZoom:           a.handleTerminalZoom,
		ShellIntegration: true,
	})
}

func (a *App) defaultOpenAgentTerminal(dir string, command []string, env []string) (*terminal.Terminal, error) {
	workDir := expandHome(dir)
	if strings.TrimSpace(workDir) == "" {
		workDir, _ = os.Getwd()
	} else if st, err := os.Stat(workDir); err != nil || !st.IsDir() {
		// Never silently fall back to MyCode's own process CWD when a worktree path is missing.
		return nil, fmt.Errorf("worktree directory does not exist: %s", workDir)
	}
	return terminal.New(terminal.Options{
		Command:          command,
		Dir:              workDir,
		Env:              env,
		OnZoom:           a.handleTerminalZoom,
		ShellIntegration: true,
	})
}

func expandHome(p string) string {
	if !strings.HasPrefix(p, "~/") {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return p
	}
	return home + p[1:]
}

// Close shuts down active agent processes, Ghostty terminals, the embedded
// remote sync server, and the Hook server.
func (a *App) Close() {
	a.closing.Store(true)
	a.flushWorkflowDraft()
	if a.cancelHistory != nil {
		a.cancelHistory()
	}
	a.historyWG.Wait()
	a.CancelRelayOAuth()
	a.clearDockBadgeOnClose()
	if a.sleepInhibitor != nil {
		a.sleepInhibitor.Close()
	}
	if a.background.disconnect != nil {
		a.background.disconnect()
	}
	a.StopRemoteServer()
	a.StopLocalCoreBridge()
	if a.Update.cancel != nil {
		a.Update.cancel()
		a.Update.cancel = nil
	}
	a.closeAgentUpdates()
	a.closeQuotaPolling()
	a.stopPRPolling()
	a.stopOverlapPolling()
	a.stopPluginTimers()
	a.cancelVoiceInput()
	a.closeRightPanelResources()
	for _, t := range a.Threads {
		if t.background == nil {
			if t.Status == StatusRunning && t.runningMessage != nil && !t.IsDemo {
				a.checkpointInterruptedOnClose(t, t.runningMessage)
			}
			t.cancelTurn()
		}
		if t.Term != nil {
			t.Term.Close()
			t.Term = nil
		}
		t.closeAgentTUI()
	}
	if a.unsubRegistry != nil {
		a.unsubRegistry()
		a.unsubRegistry = nil
	}
	a.StopEngineBusSync()
	if eng := a.engineIfInit(); eng != nil {
		engHS := eng.HookServer()
		_ = eng.Close()
		eng.SetHookServer(nil)
		if a.HookServer == engHS {
			a.HookServer = nil
		}
	}
	if a.Plugins != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = a.Plugins.Close(ctx)
		cancel()
		a.setPlugins(nil)
	}
	if closer, ok := a.runner().(interface{ Close() }); ok {
		closer.Close()
	}
	if a.HookServer != nil {
		_ = a.HookServer.Close()
		a.setHookServer(nil)
	}
	// Drain in-flight background diff refreshes before persistence (since a
	// completed refresh may enqueue a preference save) and before exit/cleanup.
	a.diffRefreshWG.Wait()
	a.persistWG.Wait()
	// All producers and the serial writer have drained. Verify every resident
	// row against its last durable projection, including unannounced edits.
	if w := a.workspaceWriter; w != nil && w.Path() == a.PrefsPath {
		for _, th := range a.Threads {
			if !th.IsDemo {
				w.verifyCheckpoint(th)
			}
		}
		a.saveWorkspace(a.Threads, true, nil)
	} else {
		a.savePreferences()
	}
	a.persistWG.Wait()
	a.resetViewStates()
	if a.workspaceWriter != nil {
		if err := a.workspaceWriter.Close(); err != nil {
			log.Printf("close workspace: %v", err)
		}
	}
}

func (a *App) activeThread() *Thread {
	if t := a.threadByID(a.ActiveThreadID); t != nil {
		return t
	}
	if len(a.Threads) > 0 {
		return a.Threads[0]
	}
	return nil
}

// bumpSeqFromID advances a.seq past the numeric suffix of any persisted ID
// (e.g. "th-142", "repo-108") so IDs allocated after restart stay globally unique.
func (a *App) bumpSeqFromID(id string) {
	if i := strings.LastIndexByte(id, '-'); i >= 0 && i+1 < len(id) {
		if n, err := strconv.Atoi(id[i+1:]); err == nil && n > a.seq {
			a.seq = n
		}
	}
}

func (a *App) nextID(prefix string) string {
	a.seq++
	return fmt.Sprintf("%s-%d", prefix, a.seq)
}
