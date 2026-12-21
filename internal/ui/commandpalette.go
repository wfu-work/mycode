package mycodeui

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"time"

	"mycode/internal/components"
	"mycode/internal/core"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// CommandPaletteState holds the state of MyCode's global Cmd+K / Search panel.
type CommandPaletteState struct {
	Open           bool
	Query          string
	Selected       int
	JustOpened     bool
	PickProject    bool
	searchQuery    string
	searchCancel   context.CancelFunc
	searchHits     []core.SearchHit
	searchRevision int
}

type paletteItem struct {
	id       string
	group    string
	label    string
	subtitle string
	meta     string
	shortcut string
	icon     *ui.SVG
	provider Provider
	hasProv  bool
	twoLine  bool
	chevron  bool
	keepOpen bool
	run      func()
}

// OpenCommandPalette opens the global Cmd+K / Search panel with fresh selection.
func (a *App) OpenCommandPalette() {
	a.closeTopBarMenu()
	a.closeTabContextMenu()
	a.closeRepoMenu()
	a.closeSessionMenu()
	a.closeModelPicker()
	a.LangPicker.Open = false
	a.closeFontPicker()
	a.SimplePicker.Open = false
	if a.sig.projectSortOpen != nil {
		a.sig.projectSortOpen.Set(false)
	}
	a.scheduleTranscriptSearch("")
	a.CommandPalette.Open = true
	a.CommandPalette.Query = ""
	a.CommandPalette.Selected = 0
	a.CommandPalette.JustOpened = true
	a.CommandPalette.PickProject = false
	if a.sig.cmdPaletteQuery != nil {
		a.sig.cmdPaletteQuery.Set("")
	}
	if a.sig.cmdPaletteSelected != nil {
		a.sig.cmdPaletteSelected.Set(0)
	}
	a.markOverlays()
}

func (a *App) closeCommandPalette() {
	a.scheduleTranscriptSearch("")
	a.CommandPalette.Open = false
	a.CommandPalette.Query = ""
	a.CommandPalette.Selected = 0
	a.CommandPalette.JustOpened = false
	a.CommandPalette.PickProject = false
	if a.sig.cmdPaletteQuery != nil {
		a.sig.cmdPaletteQuery.Set("")
	}
	a.markOverlays()
}

func (a *App) openBlankTabForRepo(repo Repo) {
	a.ShowSettings = false
	a.ShowPluginCenter = false
	idx := a.repoIndexByID(repo.ID)
	if idx < 0 {
		a.openOrReuseBlankTab(a.focusedPane())
		a.Sync()
		return
	}
	if a.RepoCollapsed != nil {
		a.RepoCollapsed[repo.ID] = false
	}
	tab := a.openOrReuseBlankTab(a.focusedPane())
	tab.NewRepoIdx = idx
	tab.NewSessionMode = NewSessionMainRepo
	tab.NewBranchIdx = 0
	tab.clearWorktreeTarget()
	a.Sync()
}

func (a *App) primaryPaletteRepo() *Repo {
	if th := a.activeThread(); th != nil && th.RepoID != "" {
		if repo := a.repoByID(th.RepoID); repo != nil {
			return repo
		}
	}
	if len(a.Repos) > 0 {
		r := a.Repos[0]
		return &r
	}
	return nil
}

func (a *App) formatPaletteRelativeTime(ts time.Time) string {
	if ts.IsZero() {
		return ""
	}
	d := time.Since(ts)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return a.t("cmdPalette.timeJustNow")
	case d < time.Hour:
		return a.tf("cmdPalette.timeMinutes", map[string]any{"n": int(d / time.Minute)})
	case d < 24*time.Hour:
		return a.tf("cmdPalette.timeHours", map[string]any{"n": int(d / time.Hour)})
	default:
		return a.tf("cmdPalette.timeDays", map[string]any{"n": int(d / (24 * time.Hour))})
	}
}

func (a *App) buildCommandPaletteItems() []paletteItem {
	q := strings.ToLower(strings.TrimSpace(a.CommandPalette.Query))
	match := func(fields ...string) bool {
		if q == "" {
			return true
		}
		for _, f := range fields {
			if strings.Contains(strings.ToLower(f), q) {
				return true
			}
		}
		return false
	}

	activeID := ""
	if tab := a.activeTab(); tab != nil {
		activeID = tab.ThreadID
	}

	// Sub-mode: pick a specific project for starting a new session.
	if a.CommandPalette.PickProject {
		var items []paletteItem
		grp := a.t("cmdPalette.pickProjectTitle")
		backLbl := a.t("cmdPalette.backToActions")
		if q == "" {
			items = append(items, paletteItem{
				id:       "pick-project-back",
				group:    grp,
				label:    backLbl,
				icon:     icons.arrowLeft,
				keepOpen: true,
				run: func() {
					a.CommandPalette.PickProject = false
					a.CommandPalette.Query = ""
					a.CommandPalette.Selected = 0
					if a.sig.cmdPaletteQuery != nil {
						a.sig.cmdPaletteQuery.Set("")
					}
					if a.sig.cmdPaletteSelected != nil {
						a.sig.cmdPaletteSelected.Set(0)
					}
					a.markOverlays()
				},
			})
		}
		for _, repo := range a.sortedRepos(activeID) {
			r := repo
			if !match(r.Name, r.Path) {
				continue
			}
			items = append(items, paletteItem{
				id:    "pick-project-" + r.ID,
				group: grp,
				label: r.Name,
				meta:  r.Path,
				icon:  icons.folder,
				run: func() {
					a.openBlankTabForRepo(r)
				},
			})
		}
		return items
	}

	newKey, quotaKey, settingsKey := "Ctrl+N", "Ctrl+Shift+U", "Ctrl+,"
	if runtime.GOOS == "darwin" {
		newKey, quotaKey, settingsKey = "⌘N", "⇧⌘U", "⌘,"
	}

	buildSessions := func(group string, limit int) []paletteItem {
		ordered := slices.Clone(a.Threads)
		slices.SortStableFunc(ordered, func(x, y *Thread) int {
			if x == nil && y == nil {
				return 0
			}
			if x == nil {
				return 1
			}
			if y == nil {
				return -1
			}
			tx := x.LastActiveAt
			if x.StartedAt.After(tx) {
				tx = x.StartedAt
			}
			ty := y.LastActiveAt
			if y.StartedAt.After(ty) {
				ty = y.StartedAt
			}
			if !tx.Equal(ty) {
				if tx.After(ty) {
					return -1
				}
				return 1
			}
			if (x.ID == activeID) != (y.ID == activeID) {
				if x.ID == activeID {
					return -1
				}
				return 1
			}
			return 0
		})
		var out []paletteItem
		for _, th := range ordered {
			if th == nil {
				continue
			}
			thread := th
			repo := a.repoByID(thread.RepoID)
			repoName := ""
			if repo != nil {
				repoName = repo.Name
			}
			title, _ := sessionDisplayLabel(thread, thread.shortBranch())
			sub := thread.shortBranch()
			if thread.isQuickChat() {
				sub = a.t("chat.quickChatPill")
			} else if thread.isMainRepo() {
				if repo != nil && repo.isMultiRepo() {
					sub = a.t("sidebar.mainRepoBadge")
				} else if repo != nil && repo.NonGit {
					sub = a.t("sidebar.folderBadge")
				} else {
					sub = a.tf("blank.mainDirPill", map[string]any{"branch": thread.shortBranch()})
				}
				if repoName != "" {
					sub = repoName + " · " + sub
				}
			} else if repoName != "" {
				sub = repoName + " · " + sub
			}
			if !match(title, thread.Title, thread.Branch, repoName, sub, string(thread.Provider), thread.ModelLabel) {
				continue
			}
			ts := thread.LastActiveAt
			if thread.StartedAt.After(ts) {
				ts = thread.StartedAt
			}
			out = append(out, paletteItem{
				id:       "session-" + thread.ID,
				group:    group,
				label:    title,
				subtitle: sub,
				meta:     a.formatPaletteRelativeTime(ts),
				provider: thread.Provider,
				hasProv:  true,
				twoLine:  true,
				run: func() {
					a.ShowSettings = false
					a.selectThread(thread.ID)
					a.Sync()
				},
			})
			if limit > 0 && len(out) >= limit {
				break
			}
		}
		return out
	}

	buildProjects := func(group string, limit int) []paletteItem {
		var out []paletteItem
		for _, repo := range a.sortedRepos(activeID) {
			r := repo
			if !match(r.Name, r.Path) {
				continue
			}
			out = append(out, paletteItem{
				id:    "project-" + r.ID,
				group: group,
				label: r.Name,
				meta:  r.Path,
				icon:  icons.folder,
				run: func() {
					a.openBlankTabForRepo(r)
				},
			})
			if limit > 0 && len(out) >= limit {
				break
			}
		}
		return out
	}

	buildQuickActions := func() []paletteItem {
		grpActions := a.t("cmdPalette.groupActions")
		var out []paletteItem
		addAct := func(it paletteItem, extra ...string) {
			fields := append([]string{it.label, it.shortcut}, extra...)
			if !match(fields...) {
				return
			}
			it.group = grpActions
			out = append(out, it)
		}

		if primary := a.primaryPaletteRepo(); primary != nil {
			repo := *primary
			addAct(paletteItem{
				id:       "act-new-session-primary",
				label:    a.tf("cmdPalette.newSessionInProject", map[string]any{"name": repo.Name}),
				shortcut: newKey,
				icon:     icons.squarePen,
				run: func() {
					a.openBlankTabForRepo(repo)
				},
			}, repo.Name, a.t("cmdPalette.newChat"))
			addAct(paletteItem{
				id:       "act-new-session-other-project",
				label:    a.t("cmdPalette.newSessionOtherProject"),
				icon:     icons.squarePen,
				chevron:  true,
				keepOpen: true,
				run: func() {
					a.CommandPalette.PickProject = true
					a.CommandPalette.Query = ""
					a.CommandPalette.Selected = 0
					if a.sig.cmdPaletteQuery != nil {
						a.sig.cmdPaletteQuery.Set("")
					}
					if a.sig.cmdPaletteSelected != nil {
						a.sig.cmdPaletteSelected.Set(0)
					}
					a.markOverlays()
				},
			})
		}

		quickShortcut := ""
		if len(a.Repos) == 0 {
			quickShortcut = newKey
		}
		addAct(paletteItem{
			id:       "act-new-quick-chat",
			label:    a.t("cmdPalette.newQuickChat"),
			shortcut: quickShortcut,
			icon:     icons.chatIcon,
			run: func() {
				a.ShowSettings = false
				a.openOrReuseBlankTabInMode(a.focusedPane(), NewSessionQuick)
				a.Sync()
			},
		}, a.t("cmdPalette.newChat"))

		addAct(paletteItem{
			id:    "act-create-project",
			label: a.t("cmdPalette.createProject"),
			icon:  icons.folderPlus,
			run: func() {
				a.ShowSettings = false
				a.openCreateProjectModal()
			},
		}, a.t("sidebar.addProject"))

		addAct(paletteItem{
			id:       "act-quota-usage",
			label:    a.t("cmdPalette.quotaAndUsage"),
			shortcut: quotaKey,
			icon:     icons.gauge,
			run: func() {
				a.openQuotaView()
			},
		}, a.t("quota.title"))

		addAct(paletteItem{
			id:    "act-workflows",
			label: a.t("workflow.title"),
			icon:  icons.branch,
			run:   a.openWorkflowPanel,
		}, a.t("workflow.title"))

		addAct(paletteItem{
			id:       "act-open-settings",
			label:    a.t("cmdPalette.settingsItem"),
			shortcut: settingsKey,
			icon:     icons.settings,
			run: func() {
				a.OpenSettings()
				a.Sync()
			},
		}, a.t("cmdPalette.openSettings"))

		return out
	}

	buildMoreActions := func() []paletteItem {
		grpMore := a.t("cmdPalette.groupMoreActions")
		actions := []struct {
			id       string
			labelKey string
			shortcut string
			icon     *ui.SVG
			run      func()
		}{
			{
				id:       "act-fork-chat",
				labelKey: "cmdPalette.forkConversation",
				icon:     icons.branch,
				run: func() {
					a.ShowSettings = false
					if th := a.activeThread(); th != nil {
						a.forkThreadToNewTab(a.focusedPane(), th)
					}
				},
			},
			{
				id:       "act-toggle-sidebar",
				labelKey: "cmdPalette.toggleSidebar",
				shortcut: a.shortcutHint(shortcutToggleSidebar),
				icon:     icons.panelLeft,
				run:      a.ToggleSidebar,
			},
			{
				id:       "act-toggle-right-panel",
				labelKey: "cmdPalette.toggleRightPanel",
				shortcut: a.shortcutHint(shortcutToggleRightPanel),
				icon:     icons.panelRight,
				run:      a.ToggleRightPanel,
			},
			{
				id:       "act-toggle-task-overview",
				labelKey: "cmdPalette.toggleTaskOverview",
				shortcut: a.shortcutHint(shortcutTaskOverview),
				icon:     icons.overview,
				run:      a.ToggleTaskOverview,
			},
			{
				id:       "act-open-panel-launcher",
				labelKey: "cmdPalette.openPanelLauncher",
				shortcut: a.shortcutHint(shortcutRightPanelLauncher),
				icon:     icons.plus,
				run:      a.ShowRightPanelLauncher,
			},
			{
				id:       "act-toggle-diff",
				labelKey: "cmdPalette.toggleDiff",
				shortcut: a.shortcutHint(shortcutToggleDiff),
				icon:     icons.file,
				run:      a.ToggleDiffPanel,
			},
			{
				id:       "act-toggle-split",
				labelKey: "cmdPalette.toggleSplit",
				shortcut: a.shortcutHint(shortcutToggleSplit),
				icon:     icons.split,
				run: func() {
					a.ShowSettings = false
					a.toggleSplitPane()
					a.Sync()
				},
			},
			{
				id:       "act-toggle-term",
				labelKey: "cmdPalette.toggleTerminal",
				shortcut: a.shortcutHint(shortcutToggleTerminal),
				icon:     icons.terminal,
				run: func() {
					a.ShowSettings = false
					if tab := a.activeTab(); tab != nil {
						a.toggleTerminalTrayForTab(tab)
					}
					a.Sync()
				},
			},
			{
				id:       "act-toggle-theme",
				labelKey: "cmdPalette.toggleTheme",
				icon:     icons.moon,
				run: func() {
					c := ui.Current()
					if c != nil && c.Theme().Dark {
						a.ThemeMode = 1
					} else {
						a.ThemeMode = 2
					}
					a.SaveSettings()
					a.Sync()
				},
			},
			{
				id:       "act-font-size-inc",
				labelKey: "cmdPalette.fontSizeIncrease",
				shortcut: a.shortcutHint(shortcutZoomIn),
				icon:     icons.plus,
				run: func() {
					a.AdjustFontSize(1)
				},
			},
			{
				id:       "act-font-size-dec",
				labelKey: "cmdPalette.fontSizeDecrease",
				shortcut: a.shortcutHint(shortcutZoomOut),
				icon:     icons.minus,
				run: func() {
					a.AdjustFontSize(-1)
				},
			},
			{
				id:       "act-font-size-reset",
				labelKey: "cmdPalette.fontSizeReset",
				shortcut: a.shortcutHint(shortcutZoomReset),
				icon:     icons.refresh,
				run: func() {
					a.ResetFontSize()
				},
			},
			{
				id:       "act-toggle-lang",
				labelKey: "cmdPalette.toggleLang",
				icon:     icons.sliders,
				run: func() {
					a.toggleLocale()
					a.Sync()
				},
			},
			{
				id:       "act-check-updates",
				labelKey: "cmdPalette.checkUpdates",
				icon:     icons.refresh,
				run: func() {
					a.CheckForUpdates(true)
					a.Sync()
				},
			},
			{
				id:       "act-check-agent-updates",
				labelKey: "cmdPalette.checkAgentUpdates",
				icon:     icons.arrowDown,
				run: func() {
					a.OpenAgentSettingsAndCheckUpdates()
				},
			},
			{
				id:       "act-open-shortcuts",
				labelKey: "cmdPalette.keyboardShortcuts",
				icon:     icons.keyboard,
				run: func() {
					a.OpenSettingsSection(settingsSecShortcuts)
					a.Sync()
				},
			},
			{
				id:       "act-open-plugin-center",
				labelKey: "plugins.centerTitle",
				icon:     icons.plugin,
				run: func() {
					a.OpenPluginCenter()
					a.Sync()
				},
			},
		}
		var out []paletteItem
		for _, act := range actions {
			if act.id == "act-fork-chat" && !a.activeThread().canFork() {
				continue
			}
			lbl := a.t(act.labelKey)
			if !match(lbl, act.shortcut) {
				continue
			}
			fn := act.run
			out = append(out, paletteItem{
				id:       act.id,
				group:    grpMore,
				label:    lbl,
				shortcut: act.shortcut,
				icon:     act.icon,
				run:      fn,
			})
		}
		return out
	}

	buildPluginAndSettings := func() []paletteItem {
		var out []paletteItem
		if b := a.pluginBundle(); b != nil && len(b.Pages) > 0 && (a.Plugins == nil || !a.Plugins.SafeMode()) {
			grpPlugins := a.t("settings.nav.plugins")
			for _, pg := range b.Pages {
				page := pg
				title := page.Title.Resolve(a.lang(), page.Route)
				if !match(title, page.PluginID, page.Route, grpPlugins) {
					continue
				}
				out = append(out, paletteItem{
					id:    "plugin-page-" + page.PluginID + "-" + page.Route,
					group: grpPlugins,
					label: title,
					meta:  page.PluginID,
					icon:  icons.sparkles,
					run: func() {
						a.OpenPluginTab(page.PluginID, page.Route)
						a.Sync()
					},
				})
			}
		}

		grpSettings := a.t("cmdPalette.groupSettings")
		sections := []struct {
			idx      int
			key      string
			labelKey string
			icon     *ui.SVG
		}{
			{settingsSecGeneral, "general", "settings.nav.general", icons.settings},
			{settingsSecAppearance, "appearance", "settings.nav.appearance", icons.paletteIcon},
			{settingsSecShortcuts, "shortcuts", "settings.nav.shortcuts", icons.keyboard},
			{settingsSecMsgNotify, "message-notifications", "settings.nav.messageNotifications", icons.bell},
			{settingsSecAgents, "agents", "settings.nav.agents", icons.bot},
			{settingsSecChat, "chat", "settings.nav.chat", icons.chatIcon},
			{settingsSecAbout, "about", "settings.nav.about", icons.info},
			{settingsSecLicenses, "licenses", "settings.nav.licenses", icons.scale},
		}
		for _, sec := range sections {
			lbl := a.t(sec.labelKey)
			if !match(lbl, grpSettings, sec.key) {
				continue
			}
			secIdx := sec.idx
			out = append(out, paletteItem{
				id:    "set-" + sec.key,
				group: grpSettings,
				label: grpSettings + " · " + lbl,
				icon:  sec.icon,
				run: func() {
					a.SettingsSection = secIdx
					a.OpenSettings()
					a.Sync()
				},
			})
		}

		// Also expose enabled plugin settings tabs (such as Model Preview) directly
		// in Command Palette so users can jump straight to them via ⌘K.
		grpPluginSettings := a.t("settings.group.pluginSettings")
		for _, entry := range a.allPluginSettingsEntries() {
			e := entry
			if !match(e.Title, e.PluginID, e.Keywords, e.Subtitle, grpSettings, grpPluginSettings) {
				continue
			}
			out = append(out, paletteItem{
				id:    "set-plugin-" + e.Key,
				group: grpSettings,
				label: grpPluginSettings + " · " + e.Title,
				meta:  e.PluginID,
				icon:  resolvePluginSettingsIcon(e),
				run: func() {
					a.OpenSettings()
					a.selectPluginSettingsEntry(e.Key)
					a.Sync()
				},
			})
		}
		return out
	}

	var items []paletteItem
	if q == "" {
		// Curated overview order matching reference search panel:
		// Quick Actions -> Recent Sessions -> Recent Projects -> More Commands & Settings.
		items = append(items, buildQuickActions()...)
		items = append(items, buildSessions(a.t("cmdPalette.groupRecentSessions"), 6)...)
		items = append(items, buildProjects(a.t("cmdPalette.groupRecentProjects"), 6)...)
		items = append(items, buildMoreActions()...)
		items = append(items, buildPluginAndSettings()...)
	} else {
		// When filtering, rank matched sessions & projects first, then actions & settings.
		items = append(items, buildSessions(a.t("cmdPalette.groupRecentSessions"), 0)...)
		if q == a.CommandPalette.searchQuery {
			for _, hit := range a.CommandPalette.searchHits {
				th := a.threadByID(hit.ThreadID)
				if th == nil || th.HiddenFromSidebar {
					continue
				}
				items = append(items, paletteItem{id: "hit-" + th.ID, group: a.t("overview.historySearch"), label: th.displayTitle(), subtitle: hit.Snippet, provider: th.Provider, hasProv: true, twoLine: true, run: func() {
					a.ShowSettings = false
					a.selectThread(hit.ThreadID)
					a.revealMessage(th, hit.MessageID)
					a.Sync()
				}})
			}
		}
		items = append(items, buildProjects(a.t("cmdPalette.groupRecentProjects"), 0)...)
		items = append(items, buildQuickActions()...)
		items = append(items, buildMoreActions()...)
		items = append(items, buildPluginAndSettings()...)
	}
	return items
}

func (a *App) renderCommandPalette(pal components.Palette) {
	c := ui.Current()
	ui.Show(func() bool { return a.sig.cmdPaletteOpen.Get() }, func() {
		runItem := func(it paletteItem) {
			fn := it.run
			if !it.keepOpen {
				a.closeCommandPalette()
			}
			if fn != nil {
				fn()
			}
		}
		runSelected := func() {
			a.CommandPalette.Query = a.sig.cmdPaletteQuery.Peek()
			items := a.buildCommandPaletteItems()
			if len(items) == 0 {
				return
			}
			sel := a.sig.cmdPaletteSelected.Peek()
			if sel < 0 {
				sel = 0
			}
			if sel >= len(items) {
				sel = len(items) - 1
			}
			runItem(items[sel])
		}

		ui.Shortcut(0, ui.KeyEscape, func() {
			if a.CommandPalette.PickProject {
				a.CommandPalette.PickProject = false
				a.CommandPalette.Query = ""
				a.CommandPalette.Selected = 0
				a.sig.cmdPaletteQuery.Set("")
				a.sig.cmdPaletteSelected.Set(0)
				a.markOverlays()
				return
			}
			a.closeCommandPalette()
		})
		ui.Shortcut(0, ui.KeyDown, func() {
			a.CommandPalette.Query = a.sig.cmdPaletteQuery.Peek()
			items := a.buildCommandPaletteItems()
			if len(items) > 0 {
				next := (a.sig.cmdPaletteSelected.Peek() + 1) % len(items)
				a.CommandPalette.Selected = next
				a.sig.cmdPaletteSelected.Set(next)
			}
		})
		ui.Shortcut(0, ui.KeyUp, func() {
			a.CommandPalette.Query = a.sig.cmdPaletteQuery.Peek()
			items := a.buildCommandPaletteItems()
			if len(items) > 0 {
				next := (a.sig.cmdPaletteSelected.Peek() - 1 + len(items)) % len(items)
				a.CommandPalette.Selected = next
				a.sig.cmdPaletteSelected.Set(next)
			}
		})
		ui.Shortcut(0, ui.KeyEnter, func() {
			if !c.FocusTakesText() {
				runSelected()
			}
		})

		// Dimmed click-away backdrop with gentle fade.
		ui.ButtonBase().Key("cmd-palette-backdrop").Label("Dismiss command palette").Style(
			s.Position(s.Absolute),
			s.Left(0),
			s.Top(0),
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.12), s.RGBA(0, 0, 0, 0.42))),
			s.ZIndex(220),
			components.ModalBackdropTransition,
		).OnClick(func() {
			a.closeCommandPalette()
		})

		// Centered floating Search & Command panel.
		// PassThrough on the outer wrapper lets clicks outside the card reach the backdrop.
		ui.Column().Key("cmd-palette-wrap").PassThrough(true).Style(
			s.Position(s.Absolute),
			s.Left(0),
			s.Top(0),
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Padding(72, 20, 20, 20),
			s.Align(s.Center),
			s.Justify(s.Start),
			s.ZIndex(225),
		).Children(func() {
			selBg := pal.SurfaceMuted
			if pal.Dark {
				selBg = pal.Link.Alpha(0.16)
			}
			ui.Column().Key("cmd-palette-card").Style(
				s.Width(540),
				s.MaxHeight(500),
				s.Radius(14),
				s.Background(pal.Surface),
				s.BorderWidth(1),
				s.BorderColor(pal.Border),
				s.Shadow(s.BoxShadow{X: 0, Y: 20, Blur: 48, Spread: 0, Color: pal.ShadowSoft}),
				s.Overflow(s.Clip),
				components.ModalPanelTransition,
			).Children(func() {
				// Top search input bar (retained while palette stays open).
				ui.Row().Style(
					s.Width(s.Fill),
					s.Padding(13, 16),
					s.Gap(10),
					s.BorderWidth(0, 0, 1, 0),
					s.BorderColor(pal.BorderSubtle),
					s.Align(s.Center),
					s.NoShrink(true),
				).Children(func() {
					ui.Icon(icons.search).Style(s.FontSize(16), s.TextColor(pal.IconMuted), s.NoShrink(true))
					in := ui.TextInputBase(a.sig.cmdPaletteQuery).
						Placeholder(a.t("cmdPalette.placeholder")).
						OnSubmit(runSelected)
					in.Key("cmd-palette-input").
						OnChange(func() {
							a.CommandPalette.Selected = 0
							a.sig.cmdPaletteSelected.Set(0)
						}).
						AutoFocus().
						Style(s.PlaceholderColor(pal.TextMuted), s.FontSize(14), s.TextColor(pal.Text), s.Grow(1), s.MinWidth(0))
					a.CommandPalette.JustOpened = false
				})

				// Filtered grouped results list.
				ui.ScrollView().Key("cmd-palette-scroll").Style(s.Grow(1), s.Width(s.Fill), s.Padding(8)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
						ui.Dynamic(func() {
							a.CommandPalette.Query = a.sig.cmdPaletteQuery.Get()
							a.scheduleTranscriptSearch(a.CommandPalette.Query)
							a.sig.overlayRev.Get()
							items := a.buildCommandPaletteItems()
							if len(items) == 0 {
								ui.Box().Style(s.Width(s.Fill), s.Padding(32, 12), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
									ui.Text(a.t("cmdPalette.empty")).Style(s.FontSize(12.5), s.TextColor(pal.TextMuted))
								})
								return
							}
							lastGroup := ""
							for idx, it := range items {
								i := idx
								item := it
								if item.group != lastGroup {
									padTop := float32(12)
									if lastGroup == "" {
										padTop = 4
									}
									ui.Text(item.group).Style(
										s.FontSize(11.5),
										s.FontWeight(components.WeightRegular),
										s.TextColor(pal.TextMuted),
										s.Padding(padTop, 10, 4, 10),
										s.SingleLine(true),
									)
									lastGroup = item.group
								}
								isSel := func() bool {
									sel := a.sig.cmdPaletteSelected.Get()
									if sel < 0 {
										sel = 0
									}
									if sel >= len(items) {
										sel = len(items) - 1
									}
									return i == sel
								}
								rowAlign := s.Center
								if item.twoLine {
									rowAlign = s.Start
								}
								row := ui.ButtonBase().Key("cp-item-"+item.id).Label(item.label).Style(
									s.Width(s.Fill),
									s.Padding(8, 10),
									s.Radius(8),
									s.Justify(s.SpaceBetween),
									s.Align(rowAlign),
									s.Gap(10),
									s.Cursor(s.CursorPointer),
									s.Background(func() s.Color {
										if isSel() {
											return selBg
										}
										return s.Transparent
									}),
									components.PressScale(0.99),
									components.HoverTransition,
								).OnHover(func(in bool) {
									if in {
										a.CommandPalette.Selected = i
										a.sig.cmdPaletteSelected.Set(i)
									}
								}).OnClick(func() {
									runItem(item)
								})
								row.Children(func() {
									ui.Row().Style(s.Gap(10), s.Align(rowAlign), s.Grow(1), s.MinWidth(0)).Children(func() {
										ui.Box().Style(s.Width(18), s.Height(18), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
											if item.hasProv {
												a.renderProviderIcon(item.provider, 15, pal)
											} else if item.icon != nil {
												ui.Icon(item.icon).Style(
													s.FontSize(15),
													s.TextColor(func() s.Color {
														if isSel() {
															return pal.Text
														}
														return pal.IconMuted
													}),
												)
											}
										})
										if item.twoLine {
											ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
												ui.Text(item.label).Style(
													s.FontSize(13),
													s.FontWeight(components.WeightMedium),
													s.TextColor(pal.Text),
													s.SingleLine(true),
												)
												if item.subtitle != "" {
													ui.Text(item.subtitle).Style(
														s.FontSize(11.5),
														s.FontWeight(components.WeightRegular),
														s.TextColor(pal.TextMuted),
														s.SingleLine(true),
													)
												}
											})
										} else {
											ui.Text(item.label).Style(
												s.FontSize(13),
												s.FontWeight(components.WeightMedium),
												s.TextColor(pal.Text),
												s.SingleLine(true),
												s.Grow(1),
												s.MinWidth(0),
											)
										}
									})
									if item.shortcut != "" {
										components.Keycap(pal, item.shortcut, false)
									} else if item.chevron {
										ui.Icon(icons.chevronR).Style(s.FontSize(12.5), s.TextColor(pal.IconMuted), s.NoShrink(true))
									} else if item.meta != "" {
										ui.Text(item.meta).Style(
											s.FontSize(11.5),
											s.FontFeatures(components.TabularNums),
											s.TextColor(pal.TextMuted),
											s.SingleLine(true),
											s.NoShrink(true),
										)
									}
								})
							}
						})
					})
				})
			})
		})
	})
}

func itoa(n int) string {
	return fmt.Sprint(n)
}

func (a *App) scheduleTranscriptSearch(raw string) {
	q := strings.ToLower(strings.TrimSpace(raw))
	state := &a.CommandPalette
	if state.PickProject {
		q = ""
	}
	if q == state.searchQuery {
		return
	}
	if state.searchCancel != nil {
		state.searchCancel()
		state.searchCancel = nil
	}
	state.searchRevision++
	revision := state.searchRevision
	state.searchQuery = q
	state.searchHits = nil
	if q == "" || !state.Open {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	state.searchCancel = cancel
	var ids []string
	for _, th := range a.Threads {
		if th != nil && !th.IsDemo && !th.HiddenFromSidebar {
			ids = append(ids, th.ID)
		}
	}
	go func() {
		timer := time.NewTimer(240 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		hits, err := a.sessionService().Search(ctx, ids, q)
		if err != nil {
			return
		}
		a.postOnUI(func() {
			if ctx.Err() != nil || !state.Open || revision != state.searchRevision {
				return
			}
			state.searchHits = hits
			a.markOverlays()
		})
	}()
}
