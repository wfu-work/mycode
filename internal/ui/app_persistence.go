package mycodeui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"mycode/internal/agent"
	"mycode/internal/components"
	"mycode/internal/config"
	"mycode/internal/git"
	"mycode/internal/i18n"
	"mycode/internal/remote"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
)

func (a *App) enqueuePersist(fn func()) {
	if a.Win == nil {
		fn()
		return
	}
	a.persistWG.Add(1)
	a.persistMu.Lock()
	defer a.persistMu.Unlock()
	a.persistJobs = append(a.persistJobs, fn)
	if len(a.persistJobs) == 1 {
		go a.drainPersistence()
	}
}

func (a *App) drainPersistence() {
	a.persistMu.Lock()
	defer a.persistMu.Unlock()
	for len(a.persistJobs) > 0 {
		job := a.persistJobs[0]
		a.persistMu.Unlock()
		job()
		a.persistMu.Lock()
		a.persistJobs[0] = nil
		a.persistJobs = a.persistJobs[1:]
		a.persistWG.Done()
	}
}

func savedMessagesStart(th *Thread) int {
	start := max(0, len(th.Messages)-60)
	for i, message := range th.Messages[:start] {
		if message.backgroundRun != nil || message.recovery != nil {
			return max(0, i-1)
		}
	}
	if start > 0 && (th.Messages[start].backgroundRun != nil || th.Messages[start].recovery != nil) {
		return start - 1
	}
	return start
}

func buildSavedMessages(th *Thread) []config.SavedMessage {
	if th == nil || len(th.Messages) == 0 {
		return nil
	}
	start := savedMessagesStart(th)
	savedMsgs := make([]config.SavedMessage, 0, len(th.Messages)-start)
	for _, m := range th.Messages[start:] {
		sm := config.SavedMessage{
			ID:               m.ID,
			HandoffFrom:      string(m.HandoffFrom),
			HandoffTo:        string(m.HandoffTo),
			AutoHandoff:      m.autoHandoff,
			Outcome:          string(m.outcome),
			IsUser:           m.IsUser,
			Text:             m.Text,
			WorkDuration:     m.WorkDuration,
			BackgroundRun:    m.backgroundRun,
			Recovery:         cloneSavedTurnRecovery(m.recovery),
			Questions:        m.savedQuestions(),
			Usage:            (*config.SavedUsage)(m.Usage),
			CreatedPR:        (*config.SavedPRBadge)(m.CreatedPR),
			CI:               slices.Clone(m.CI),
			TimelineRecorded: m.timelineRecorded,
		}
		if !m.SentAt.IsZero() {
			sm.SentAt = m.SentAt.UTC()
		}
		if !m.finishedAt.IsZero() {
			sm.FinishedAt = m.finishedAt.UTC()
		}
		if len(m.UsageSteps) > 0 {
			sm.UsageSteps = make([]config.SavedUsageStep, len(m.UsageSteps))
			for i, st := range m.UsageSteps {
				sm.UsageSteps[i] = config.SavedUsageStep(st)
			}
		}
		if m.InlineDiff != nil {
			for _, f := range inlineDiffFiles(th, m.InlineDiff) {
				sm.ChangedFiles = append(sm.ChangedFiles, config.SavedChangedFile{
					Name:       f.Name,
					Path:       f.Path,
					ChangeKind: f.ChangeKind,
					Added:      f.Added,
					Deleted:    f.Deleted,
				})
			}
		}
		for _, step := range m.PlanSteps {
			sm.Plan = append(sm.Plan, config.SavedPlanStep(step))
		}
		for _, ap := range m.Approvals {
			var decision string
			switch ap.State {
			case ApprovalApproved:
				decision = "approved"
			case ApprovalDenied:
				decision = "denied"
			case ApprovalCancelled:
				decision = "cancelled"
			default:
				continue
			}
			sm.Approvals = append(sm.Approvals, config.SavedApproval{
				ToolID: ap.ToolID, Headline: ap.Headline, Decision: decision,
			})
		}
		if m.Reasoning != nil && len(m.Reasoning.Steps) > 0 {
			sm.ReasoningDuration = m.Reasoning.Duration
			sm.ReasoningSteps = append([]string(nil), m.Reasoning.Steps...)
		}
		if m.Tools != nil && len(m.Tools.Items) > 0 {
			for _, it := range m.Tools.Items {
				sm.Tools = append(sm.Tools, config.SavedToolItem{
					ID:         it.ID,
					ParentID:   it.ParentID,
					Kind:       it.Kind,
					Action:     string(it.Action),
					Target:     it.Target,
					Summary:    it.Summary,
					Command:    it.command,
					Failed:     it.Failed,
					Approval:   it.Approval,
					Label:      it.Label,
					HookName:   it.HookName,
					Meta:       it.Meta,
					Detail:     truncateRunes(it.Detail, 6000),
					Images:     it.Images,
					ExitCode:   it.ExitCode,
					TextOffset: it.textOffset,
				})
			}
		}
		savedMsgs = append(savedMsgs, sm)
	}
	return savedMsgs
}

func threadMessagesFingerprint(th *Thread) string {
	if th == nil || len(th.Messages) == 0 {
		return ""
	}
	h := sha256.New()
	writeSep := func(s string) {
		_, _ = h.Write([]byte(s))
		_, _ = h.Write([]byte{0})
	}
	start := savedMessagesStart(th)
	for _, m := range th.Messages[start:] {
		writeSep(m.ID)
		if m.IsUser {
			writeSep("u")
		} else {
			writeSep("a")
		}
		writeSep(m.Text)
		if !m.SentAt.IsZero() {
			writeSep("sent:" + strconv.FormatInt(m.SentAt.Unix(), 10))
		}
		if !m.finishedAt.IsZero() {
			writeSep("done:" + strconv.FormatInt(m.finishedAt.Unix(), 10))
		}
		writeSep(string(m.HandoffFrom))
		writeSep(string(m.HandoffTo))
		if m.autoHandoff {
			writeSep("auto-handoff")
		}
		writeSep(string(m.outcome))
		if data := m.savedQuestions(); len(data) > 0 {
			writeSep(string(data))
		}
		if m.timelineRecorded {
			writeSep("timeline")
		}
		writeSep(m.WorkDuration)
		if m.backgroundRun != nil {
			writeSep(m.backgroundRun.ID)
		}
		if m.recovery != nil {
			writeSep(fmt.Sprintf("rec:%s:%s:%s:%t:%d:%d:%d",
				m.recovery.SessionID, m.recovery.Reason, m.recovery.Prompt,
				m.recovery.Pending, m.recovery.AutoResumeCount,
				m.recovery.StartedAt.Unix(), m.recovery.InterruptedAt.Unix()))
		}
		if m.Usage != nil {
			writeSep(fmt.Sprintf("%d:%d:%d:%d:%d:%d:%d:%.6f:%d:%d:%.2f",
				m.Usage.InputTokens, m.Usage.OutputTokens, m.Usage.CachedTokens, m.Usage.ThinkingTokens, m.Usage.TotalTokens,
				m.Usage.ContextUsed, m.Usage.ContextWindow, m.Usage.CostUSD,
				m.Usage.DurationMs, m.Usage.TTFTMs, m.Usage.TokensPerSec))
		}
		for _, st := range m.UsageSteps {
			writeSep(fmt.Sprintf("us:%s:%s:%d:%d:%d:%.2f:%d:%d:%d:%d:%d:%d:%d:%.6f:%t",
				st.StepID, st.Model, st.StartedAtUnix, st.DurationMs, st.TTFTMs, st.TokensPerSec,
				st.InputTokens, st.OutputTokens, st.CachedTokens, st.ThinkingTokens, st.TotalTokens,
				st.ContextUsed, st.ContextWindow, st.CostUSD, st.IsCompact))
		}
		for _, check := range m.CI {
			writeSep(strconv.FormatInt(check.Started, 10))
			writeSep(check.Branch)
			writeSep(check.Head)
			writeSep(check.URL)
			writeSep(check.Result)
		}
		if m.CreatedPR != nil {
			writeSep(m.CreatedPR.Repo + "#" + m.CreatedPR.Number + ":" + m.CreatedPR.Title + ":" + m.CreatedPR.URL)
		}
		if m.InlineDiff != nil {
			for _, f := range inlineDiffFiles(th, m.InlineDiff) {
				writeSep(fmt.Sprintf("cf:%s:%s:%d:%d", f.Path, f.ChangeKind, f.Added, f.Deleted))
			}
		}
		for _, step := range m.PlanSteps {
			writeSep("pl:" + step.Title + ":" + step.Status)
		}
		for _, ap := range m.Approvals {
			writeSep(fmt.Sprintf("ap:%s:%s:%d", ap.ToolID, ap.Headline, ap.State))
		}
		if m.Reasoning != nil {
			writeSep(m.Reasoning.Duration)
			for _, st := range m.Reasoning.Steps {
				writeSep(st)
			}
		}
		if m.Tools != nil {
			for _, it := range m.Tools.Items {
				code := ""
				if it.ExitCode != nil {
					code = strconv.Itoa(*it.ExitCode)
				}
				writeSep(fmt.Sprintf("tc:%s:%s:%s:%s:%s:%s:%s:%t:%s:%s:%s:%s:%s:%d",
					it.ID, it.ParentID, it.Kind, it.Action, it.Target, it.Summary, it.command, it.Failed, it.Approval, it.Label, it.Meta, code, truncateRunes(it.Detail, 6000), it.textOffset))
				writeSep(it.HookName)
				for _, path := range it.Images {
					writeSep("img:" + path)
				}
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (a *App) savePreferences() {
	a.savePreferencesAfter(nil)
}

func (a *App) savePreferencesAfter(onSaved func(error)) {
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
	for _, r := range a.Repos {
		if !r.IsDemo && a.RepoCollapsed[r.ID] {
			if sidebar.CollapsedRepos == nil {
				sidebar.CollapsedRepos = make(map[string]bool)
			}
			sidebar.CollapsedRepos[r.ID] = true
		}
	}

	type dirtyThreadWrite struct {
		id   string
		msgs []config.SavedMessage
	}
	var (
		savedThreads []config.SavedThread
		dirtyWrites  []dirtyThreadWrite
		activeIDs    = make(map[string]bool, len(a.Threads))
	)
	for _, th := range a.Threads {
		if th.IsDemo {
			continue
		}
		activeIDs[th.ID] = true
		if len(a.WorktreeCardCollapsed) > 0 && !th.isQuickChat() {
			key := worktreeGroupKey(th)
			if a.WorktreeCardCollapsed[key] {
				if sidebar.CollapsedWorktrees == nil {
					sidebar.CollapsedWorktrees = make(map[string]bool)
				}
				sidebar.CollapsedWorktrees[key] = true
			}
		}
		fp := threadMessagesFingerprint(th)
		if fp != th.savedMsgFP {
			th.savedMsgFP = fp
			dirtyWrites = append(dirtyWrites, dirtyThreadWrite{
				id:   th.ID,
				msgs: buildSavedMessages(th),
			})
		}
		savedThreads = append(savedThreads, config.SavedThread{
			ID:           th.ID,
			RepoID:       th.RepoID,
			Title:        th.Title,
			CustomTitle:  th.CustomTitle,
			Branch:       th.Branch,
			BaseBranch:   th.BaseBranch,
			WorktreePath: th.WorktreePath,
			Workspace:    string(th.workspaceMode()),
			Provider:     string(th.Provider),
			ModelID:      th.ModelID,
			Effort:       th.Effort,
			ServiceTier:  th.ServiceTier,
			ModelLabel:   th.ModelLabel,
			SessionID:    th.SessionID,
			Goal:         (*config.SavedGoal)(th.goal),
			Unread:       th.Unread,
			ModeKey:      string(a.providerRegistry().NormalizePermissionMode(agent.Provider(th.Provider), th.Mode)),
			Pinned:       th.Pinned,
			ReviewNotes:  slices.Clone(th.ReviewNotes),

			HandoffSource:   th.HandoffSource,
			HandoffGoal:     th.HandoffGoal,
			ContextWindowID: th.ContextWindowID,
			LastActiveUnix:  threadLastActiveUnix(th),
		})
	}

	prefsPath := a.PrefsPath
	indexPrefs := a.currentPreferencesSnapshot()
	indexPrefs.Threads = savedThreads
	indexPrefs.ChatLayout = a.savePaneLayout(a.chatLayout, activeIDs)
	indexPrefs.Sidebar = sidebar
	indexPrefs.SkippedVersion = a.SkippedVersion
	indexPrefs.PluginMigrationDismissed = a.PluginMigrationDismissed

	a.enqueuePersist(func() {
		// Crash-safe ordering: write dirty thread files first so legacy migration
		// never strips inline messages from preferences.json before threads/<id>.json
		// exists, then update the lightweight index, and prune orphans last.
		var err error
		for _, dw := range dirtyWrites {
			err = errors.Join(err, config.SaveThreadMessages(prefsPath, dw.id, dw.msgs))
		}
		err = errors.Join(err, config.SaveIndex(prefsPath, indexPrefs))
		_ = config.PruneOrphanThreadFiles(prefsPath, activeIDs)
		if onSaved != nil {
			onSaved(err)
		}
	})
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
		savedRepos = append(savedRepos, config.SavedRepo{
			ID:         r.ID,
			Name:       r.Name,
			Path:       r.Path,
			BaseBranch: r.BaseBranch,
			NonGit:     r.NonGit,
			SubRepos:   slices.Clone(r.SubRepos),
			RemoteHost: r.RemoteHost,
			RemoteSlug: r.RemoteSlug,
			AvatarPath: r.AvatarPath,
		})
	}
	backgroundRuns := a.BackgroundRuns
	keepInMenuBar := a.KeepInMenuBar
	mobileSyncOn := a.MobileSyncEnabled
	notifyErrorOn := a.NotifyError
	notifySoundOn := a.NotifySound
	dockBadgeOn := a.DockBadgeEnabled
	floatingCanvasOn := a.FloatingCanvas
	return config.Preferences{
		Onboarded:            !a.ShowOnboarding,
		Locale:               a.LocaleOverride,
		EnabledAgents:        enabled,
		QuotaAgents:          quotaAgents,
		LastProvider:         string(a.LastProvider),
		DefaultModels:        cloneNonEmptyProviderMap(a.DefaultModels),
		DefaultEfforts:       cloneNonEmptyProviderMap(a.DefaultEfforts),
		DefaultModes:         defaultModes,
		LastBaseBranches:     cloneNonEmptyStringMap(a.LastBaseBranches),
		Repos:                savedRepos,
		WorkspaceName:        a.WorkspaceName,
		ExternalEditor:       a.ExternalEditor,
		ExternalEditorID:     strings.TrimSpace(a.ExternalEditorID),
		CustomEditorCmd:      strings.TrimSpace(a.CustomEditorCmd),
		TerminalShell:        strings.TrimSpace(a.TerminalShell),
		TerminalPosition:     config.NormalizeTerminalPosition(a.TerminalPosition),
		ExternalTerminal:     normalizeExternalTerminal(a.ExternalTerminal),
		ThemeMode:            a.ThemeMode,
		MotionMode:           config.NormalizeMotionMode(a.MotionMode),
		CompactDensity:       a.CompactDensity,
		FloatingCanvas:       &floatingCanvasOn,
		DiffLayout:           a.DiffLayout,
		FontSize:             a.EffectiveFontSize(),
		UIFont:               strings.TrimSpace(a.UIFont),
		MonoFont:             strings.TrimSpace(a.MonoFont),
		WorktreeRoot:         a.WorktreeRoot,
		BaseBranch:           a.DefaultBaseBranch,
		RunSetupScript:       a.RunSetupScript,
		TmuxPersist:          a.TmuxPersist,
		NotifyApproval:       a.NotifyApproval,
		NotifyComplete:       a.NotifyComplete,
		NotifyError:          &notifyErrorOn,
		NotifyOnlyBackground: a.NotifyOnlyBackground,
		NotifySound:          &notifySoundOn,
		NotifyLevel:          normalizeNotifyLevel(a.NotifyLevel),
		NotifyHidePreview:    a.NotifyHidePreview,
		NotifyQuietEnabled:   a.NotifyQuietEnabled,
		NotifyQuietStart:     normalizeQuietClock(a.NotifyQuietStart, "22:00"),
		NotifyQuietEnd:       normalizeQuietClock(a.NotifyQuietEnd, "08:00"),
		DockBadgeEnabled:     &dockBadgeOn,
		DockBadgeScope:       normalizeDockBadgeScope(a.DockBadgeScope),
		DockBounce:           a.DockBounce,
		HookPort:             a.HookPort,
		HideHookOutput:       a.HideHookOutput,
		DisableAutoUpdate:    a.DisableAutoUpdate,
		BackgroundRuns:       &backgroundRuns,
		RestartRecoveryMode:  config.NormalizeRestartRecoveryMode(a.RestartRecoveryMode),
		KeepInMenuBar:        &keepInMenuBar,
		LaunchAtLogin:        a.LaunchAtLogin,
		PreventSleep:         a.PreventSleep,
		StartupBehavior:      normalizeStartupBehavior(a.StartupBehavior),
		ConfirmOnQuit:        a.ConfirmOnQuit,
		ProxyMode:            config.NormalizeProxyMode(a.ProxyMode),
		ProxyURL:             strings.TrimSpace(a.ProxyURL),
		NoProxy:              strings.TrimSpace(a.NoProxy),
		Shortcuts:            maps.Clone(a.Shortcuts),
		MobileSyncEnabled:    &mobileSyncOn,
		MobileSyncNetwork:    a.MobileSyncNetwork,
		CustomSyncURL:        strings.TrimSpace(a.CustomSyncURL),
		RelayEnabled:         a.RelayEnabled,
		RelayURL:             strings.TrimSpace(a.RelayURL),
		RelayHostID:          strings.TrimSpace(a.RelayHostID),
		SSHServers:           slices.Clone(a.SSHServers),
	}
}

// SetKeepInMenuBar toggles desktop menu bar icon visibility and background
// residency when closing the main window, persisting the choice immediately.
func (a *App) SetKeepInMenuBar(on bool) {
	a.KeepInMenuBar = on
	a.savePreferences()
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
	if c != nil {
		c.After(1600*time.Millisecond, func() {
			if cur, ok := a.copiedUntil[key]; ok && !cur.After(expiry) {
				delete(a.copiedUntil, key)
				a.markChat()
				a.markSettings()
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
	a.savePreferences()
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
	a.savePreferences()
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
	a.savePreferences()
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
	a.savePreferences()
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
	if a.sshTunnels != nil {
		a.sshTunnels.StopAll()
	}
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
	if eng := a.engineIfInit(); eng != nil {
		engHS := eng.HookServer()
		_ = eng.Close()
		if a.HookServer == engHS {
			a.HookServer = nil
		}
	}
	if a.Plugins != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = a.Plugins.Close(ctx)
		cancel()
		a.Plugins = nil
	}
	if closer, ok := a.Runner.(interface{ Close() }); ok {
		closer.Close()
	}
	if a.HookServer != nil {
		_ = a.HookServer.Close()
		a.HookServer = nil
	}
	// Drain in-flight background diff refreshes before persistence (since a
	// completed refresh may enqueue a preference save) and before exit/cleanup.
	a.diffRefreshWG.Wait()
	a.persistWG.Wait()
	a.savePreferences()
	a.persistWG.Wait()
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
