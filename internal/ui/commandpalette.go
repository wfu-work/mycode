package mycodeui

import (
	"strings"

	"mycode/internal/components"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// CommandPaletteState holds the state of MyCode's global Cmd+K Command Palette.
type CommandPaletteState struct {
	Open       bool
	Query      string
	Selected   int
	JustOpened bool
}

type paletteItem struct {
	id       string
	group    string
	label    string
	subtitle string
	shortcut string
	icon     *ui.SVG
	provider Provider
	hasProv  bool
	run      func()
}

// OpenCommandPalette opens the global Cmd+K command palette with fresh selection.
func (a *App) OpenCommandPalette() {
	a.closeTabContextMenu()
	a.closeRepoMenu()
	a.closeSessionMenu()
	a.closeModelPicker()
	a.LangPicker.Open = false
	a.closeFontPicker()
	a.SimplePicker.Open = false
	a.CommandPalette.Open = true
	a.CommandPalette.Query = ""
	a.CommandPalette.Selected = 0
	a.CommandPalette.JustOpened = true
	a.markOverlays()
}

func (a *App) closeCommandPalette() {
	a.CommandPalette.Open = false
	a.CommandPalette.Query = ""
	a.CommandPalette.Selected = 0
	a.CommandPalette.JustOpened = false
	a.markOverlays()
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

	var items []paletteItem

	// 1. Sessions & Worktrees
	grpSessions := a.t("cmdPalette.groupSessions")
	for _, th := range a.Threads {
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
				sub = a.tf("sidebar.multiRepoBadge", map[string]any{"count": len(repo.SubRepos)})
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
		if !match(title, thread.Title, thread.Branch, repoName, string(thread.Provider), thread.ModelLabel) {
			continue
		}
		items = append(items, paletteItem{
			id:       "session-" + thread.ID,
			group:    grpSessions,
			label:    title,
			subtitle: sub,
			provider: thread.Provider,
			hasProv:  true,
			run: func() {
				a.ShowSettings = false
				a.selectThread(thread.ID)
				a.Sync()
			},
		})
	}

	// 2. Quick Actions
	grpActions := a.t("cmdPalette.groupActions")
	actions := []struct {
		id       string
		labelKey string
		shortcut string
		icon     *ui.SVG
		run      func()
	}{
		{
			id:       "act-new-chat",
			labelKey: "cmdPalette.newChat",
			shortcut: "⌘T",
			icon:     icons.plus,
			run: func() {
				a.ShowSettings = false
				a.openBlankTab(a.focusedPane())
				a.Sync()
			},
		},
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
			shortcut: "⌘B",
			icon:     icons.panelLeft,
			run:      a.ToggleSidebar,
		},
		{
			id:       "act-toggle-diff",
			labelKey: "cmdPalette.toggleDiff",
			shortcut: "⌘D",
			icon:     icons.file,
			run:      a.ToggleDiffPanel,
		},
		{
			id:       "act-toggle-split",
			labelKey: "cmdPalette.toggleSplit",
			shortcut: "⌘\\",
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
			shortcut: "⌃`",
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
				a.savePreferences()
				a.Sync()
			},
		},
		{
			id:       "act-font-size-inc",
			labelKey: "cmdPalette.fontSizeIncrease",
			shortcut: "⌘+",
			icon:     icons.plus,
			run: func() {
				a.AdjustFontSize(1)
			},
		},
		{
			id:       "act-font-size-dec",
			labelKey: "cmdPalette.fontSizeDecrease",
			shortcut: "⌘-",
			icon:     icons.minus,
			run: func() {
				a.AdjustFontSize(-1)
			},
		},
		{
			id:       "act-font-size-reset",
			labelKey: "cmdPalette.fontSizeReset",
			shortcut: "⌘0",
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
			id:       "act-open-settings",
			labelKey: "cmdPalette.openSettings",
			shortcut: "⌘,",
			icon:     icons.settings,
			run: func() {
				a.OpenSettings()
				a.Sync()
			},
		},
	}
	for _, act := range actions {
		if act.id == "act-fork-chat" && !a.activeThread().canFork() {
			continue
		}
		lbl := a.t(act.labelKey)
		if !match(lbl, act.shortcut) {
			continue
		}
		fn := act.run
		items = append(items, paletteItem{
			id:       act.id,
			group:    grpActions,
			label:    lbl,
			shortcut: act.shortcut,
			icon:     act.icon,
			run:      fn,
		})
	}

	// 2b. Plugin Pages (launchable as first-class tabs)
	if b := a.pluginBundle(); b != nil && len(b.Pages) > 0 && (a.Plugins == nil || !a.Plugins.SafeMode()) {
		grpPlugins := a.t("settings.nav.plugins")
		for _, pg := range b.Pages {
			page := pg
			title := page.Title.Resolve(a.lang(), page.Route)
			if !match(title, page.PluginID, page.Route, grpPlugins) {
				continue
			}
			items = append(items, paletteItem{
				id:       "plugin-page-" + page.PluginID + "-" + page.Route,
				group:    grpPlugins,
				label:    title,
				subtitle: page.PluginID,
				icon:     icons.sparkles,
				run: func() {
					a.OpenPluginTab(page.PluginID, page.Route)
					a.Sync()
				},
			})
		}
	}

	// 3. Settings sections
	grpSettings := a.t("cmdPalette.groupSettings")
	sections := []struct {
		idx      int
		key      string
		labelKey string
		icon     *ui.SVG
	}{
		{settingsSecGeneral, "general", "settings.nav.general", icons.settings},
		{settingsSecAppearance, "appearance", "settings.nav.appearance", icons.paletteIcon},
		{settingsSecAgents, "agents", "settings.nav.agents", icons.wrench},
		{settingsSecPlugins, "plugins", "settings.nav.plugins", icons.sparkles},
		{settingsSecWorktrees, "worktrees", "settings.nav.worktrees", icons.branch},
		{settingsSecChat, "chat", "settings.nav.chat", icons.chatIcon},
		{settingsSecNotifications, "notifications", "settings.nav.notifications", icons.bell},
	}
	for _, sec := range sections {
		lbl := a.t(sec.labelKey)
		if !match(lbl, grpSettings, sec.key) {
			continue
		}
		secIdx := sec.idx
		items = append(items, paletteItem{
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

	return items
}

func (a *App) renderCommandPalette(pal components.Palette) {
	c := ui.Current()
	ui.Show(func() bool { return a.sig.cmdPaletteOpen.Get() }, func() {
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
			fn := items[sel].run
			a.closeCommandPalette()
			if fn != nil {
				fn()
			}
		}

		ui.Shortcut(0, ui.KeyEscape, func() {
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
			s.Background(s.RGBA(0, 0, 0, 0.24)),
			s.ZIndex(220),
			components.ModalBackdropTransition,
		).OnClick(func() {
			a.closeCommandPalette()
		})

		// Centered elevated Arc UI Command Palette panel.
		// PassThrough on the outer wrapper lets clicks outside the card reach the backdrop.
		ui.Column().Key("cmd-palette-wrap").PassThrough(true).Style(
			s.Position(s.Absolute),
			s.Left(0),
			s.Top(0),
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Padding(76, 20, 20, 20),
			s.Align(s.Center),
			s.Justify(s.Start),
			s.ZIndex(225),
		).Children(func() {
			ui.Column().Key("cmd-palette-card").Style(
				s.Width(560),
				s.MaxHeight(460),
				s.Radius(16),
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
					s.Padding(12, 14),
					s.Gap(10),
					s.BorderWidth(0, 0, 1, 0),
					s.BorderColor(pal.BorderSubtle),
					s.Align(s.Center),
					s.NoShrink(true),
				).Children(func() {
					ui.Icon(icons.search).Style(s.FontSize(14), s.TextColor(pal.TextMuted), s.NoShrink(true))
					in := ui.TextInputBase(a.sig.cmdPaletteQuery).
						Placeholder(a.t("cmdPalette.placeholder")).
						OnSubmit(runSelected)
					in.Key("cmd-palette-input").
						OnChange(func() {
							a.CommandPalette.Selected = 0
							a.sig.cmdPaletteSelected.Set(0)
						}).
						AutoFocus().
						Style(s.PlaceholderColor(pal.TextMuted), s.FontSize(13.5), s.TextColor(pal.Text), s.Grow(1))
					a.CommandPalette.JustOpened = false
					components.Keycap(pal, "Esc", false)
				})

				// Filtered grouped results list.
				ui.ScrollView().Key("cmd-palette-scroll").Style(s.Grow(1), s.Width(s.Fill), s.Padding(6)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
						ui.Dynamic(func() {
							a.CommandPalette.Query = a.sig.cmdPaletteQuery.Get()
							a.sig.overlayRev.Get()
							items := a.buildCommandPaletteItems()
							if len(items) == 0 {
								ui.Box().Style(s.Width(s.Fill), s.Padding(28, 12), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
									ui.Text(a.t("cmdPalette.empty")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
								})
								return
							}
							lastGroup := ""
							for idx, it := range items {
								i := idx
								item := it
								if item.group != lastGroup {
									padTop := float32(6)
									if lastGroup == "" {
										padTop = 2
									}
									ui.Text(item.group).Style(
										s.FontSize(11),
										s.FontWeight(components.WeightMedium),
										s.TextColor(pal.TextMuted),
										s.Padding(padTop, 10, 3, 10),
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
								row := ui.ButtonBase().Key("cp-item-"+item.id).Label(item.label).Style(
									s.Width(s.Fill),
									s.Padding(8, 10),
									s.Radius(8),
									s.Justify(s.SpaceBetween),
									s.Align(s.Center),
									s.Gap(10),
									s.Cursor(s.CursorPointer),
									s.Background(func() s.Color {
										if isSel() {
											return pal.SurfaceMuted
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
									fn := item.run
									a.closeCommandPalette()
									if fn != nil {
										fn()
									}
								})
								row.Children(func() {
									ui.Row().Style(s.Gap(9), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
										if item.hasProv {
											a.renderProviderIcon(item.provider, 14, pal)
										} else if item.icon != nil {
											ui.Icon(item.icon).Style(
												s.FontSize(13),
												s.TextColor(func() s.Color {
													if isSel() {
														return pal.Text
													}
													return pal.TextMuted
												}),
												s.NoShrink(true),
											)
										}
										ui.Text(item.label).Style(
											s.FontSize(13),
											s.FontWeight(components.WeightMedium),
											s.TextColor(pal.Text),
											s.SingleLine(true),
											s.Shrink(1),
											s.MinWidth(0),
										)
										if item.subtitle != "" {
											ui.Text(item.subtitle).Style(
												s.Font(pal.EffectiveMonoFont()),
												s.FontSize(11),
												s.TextColor(pal.TextMuted),
												s.SingleLine(true),
												s.Shrink(1),
												s.MinWidth(0),
											)
										}
									})
									if item.shortcut != "" {
										components.Keycap(pal, item.shortcut, false)
									}
								})
							}
						})
					})
				})

				// Compact keyboard-hint footer (Arc UI style).
				ui.Row().Style(
					s.Width(s.Fill),
					s.Padding(8, 14),
					s.Background(pal.Stage),
					s.BorderWidth(1, 0, 0, 0),
					s.BorderColor(pal.BorderSubtle),
					s.Align(s.Center),
					s.Justify(s.SpaceBetween),
					s.NoShrink(true),
				).Children(func() {
					ui.Row().Style(s.Gap(12), s.Align(s.Center)).Children(func() {
						ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
							components.Keycap(pal, "↑↓", false)
							ui.Text(a.t("cmdPalette.hintNavigate")).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
						})
						ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
							components.Keycap(pal, "↵", false)
							ui.Text(a.t("cmdPalette.hintRun")).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
						})
					})
					ui.Text(func() string {
						a.CommandPalette.Query = a.sig.cmdPaletteQuery.Get()
						a.sig.overlayRev.Get()
						return itoa(len(a.buildCommandPaletteItems()))
					}).Style(s.FontSize(11), s.FontFeatures(components.TabularNums), s.TextColor(pal.TextMuted), s.SingleLine(true))
				})
			})
		})
	})
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
