package mycodeui

import (
	"runtime"
	"sort"
	"strings"

	"mycode/internal/components"
	"mycode/internal/contract/plugin"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	topBarMenuWidth       = float32(216)
	topBarSubmenuWidth    = float32(196)
	topBarPluginsSubWidth = float32(252)

	topBarSubSplit   = "split"
	topBarSubCopy    = "copy"
	topBarSubDerive  = "derive"
	topBarSubPlugins = "plugins"
)

// TopBarMenuState holds the state of the top-right overflow ("⋮") menu and its
// active left-opening cascading submenu.
type TopBarMenuState struct {
	Open       bool
	PaneID     string
	TabID      string
	Anchor     ui.Rect
	Submenu    string
	SubAnchorY float32
}

func (a *App) toggleTopBarMenu(pane *ChatPane, tab *ChatTab, anchor ui.Rect) {
	if a.TopBarMenu.Open {
		a.closeTopBarMenu()
		return
	}
	a.openTopBarMenu(pane, tab, anchor)
}

func (a *App) openTopBarMenu(pane *ChatPane, tab *ChatTab, anchor ui.Rect) {
	if a.ShowOnboarding || a.ShowSettings {
		return
	}
	a.CloseTaskOverview()
	a.ClosePluginPopover()
	a.closeQuotaPopover()
	a.closeTabContextMenu()
	a.closeRightPanelMenus()
	a.closeRepoMenu()
	a.closeSessionMenu()
	a.closeModelPicker()
	a.closeFontPicker()
	a.LangPicker.Open = false
	a.SimplePicker.Open = false
	if a.sig.projectSortOpen != nil {
		a.sig.projectSortOpen.Set(false)
	}

	if pane == nil {
		pane = a.focusedPane()
	}
	if tab == nil && pane != nil {
		tab = pane.currentTab()
	}
	paneID := ""
	tabID := ""
	if pane != nil {
		paneID = pane.ID
	}
	if tab != nil {
		tabID = tab.ID
	}
	if a.Plugins != nil && !a.pluginUI.snapshotLoaded {
		a.RefreshPluginUI()
	}
	a.TopBarMenu = TopBarMenuState{
		Open:   true,
		PaneID: paneID,
		TabID:  tabID,
		Anchor: anchor,
	}
	a.ensureSignals()
	a.sig.topBarMenuOpen.Set(true)
	a.sig.topBarMenuSub.Set("")
	a.markOverlays()
}

func (a *App) closeTopBarMenu() {
	if !a.TopBarMenu.Open {
		return
	}
	a.TopBarMenu.Open = false
	a.TopBarMenu.Submenu = ""
	a.TopBarMenu.SubAnchorY = 0
	if a.sig.topBarMenuOpen != nil {
		a.sig.topBarMenuOpen.Set(false)
	}
	if a.sig.topBarMenuSub != nil {
		a.sig.topBarMenuSub.Set("")
	}
	a.markOverlays()
}

func (a *App) setTopBarSubmenu(name string, anchorY float32) {
	a.TopBarMenu.Submenu = name
	a.TopBarMenu.SubAnchorY = anchorY
	if a.sig.topBarMenuSub != nil {
		a.sig.topBarMenuSub.Set(name)
	}
}

func topBarSplitDownHint() string {
	if runtime.GOOS == "darwin" {
		return "⇧⌘\\"
	}
	return "Ctrl+Shift+\\"
}

// renderTopBarMenuTrigger renders the vertical three-dot ("⋮") button in the
// top-right status strip of the active chat pane.
func (a *App) renderTopBarMenuTrigger(pal components.Palette, pane *ChatPane) {
	var btn ui.Element
	btn = ui.ButtonBase().Group().
		Key("topbar-more-menu-btn").
		Label(a.t("topbar.moreActions")).
		Tooltip(func() string {
			if a.sig.topBarMenuOpen != nil && a.sig.topBarMenuOpen.Get() {
				return ""
			}
			return a.t("topbar.moreActions")
		}).
		Style(
			s.Width(28),
			s.Height(28),
			s.Radius(6),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Cursor(s.CursorPointer),
			s.NoShrink(true),
			s.Background(func() s.Color {
				if a.sig.topBarMenuOpen != nil && a.sig.topBarMenuOpen.Get() {
					return pal.SurfaceActive
				}
				return s.Transparent
			}),
			s.Hover(s.Background(pal.SurfaceHover), s.Scale(1.04)),
			components.PressScale(0.92),
			components.HoverTransition,
		).OnClick(func() {
		a.toggleTopBarMenu(pane, pane.currentTab(), btn.Bounds())
	})
	btn.Children(func() {
		ui.Icon(icons.ellipsisVert).Style(
			s.FontSize(15.5),
			s.TextColor(func() s.Color {
				if a.sig.topBarMenuOpen != nil && a.sig.topBarMenuOpen.Get() {
					return pal.Text
				}
				if pal.IconMuted.IsSet() {
					return pal.IconMuted
				}
				return pal.TextMuted
			}),
			s.GroupHover(s.TextColor(pal.Text)),
			components.IconHoverAttr(icons.ellipsisVert),
		)
	})
}

func (a *App) topBarRepoForTab(tab *ChatTab, th *Thread) *Repo {
	if th != nil && !th.isQuickChat() && th.RepoID != "" {
		return a.repoByID(th.RepoID)
	}
	if tab != nil && !tab.isPluginTab() && tab.NewSessionMode != NewSessionQuick {
		if tab.NewRepoIdx >= 0 && tab.NewRepoIdx < len(a.Repos) {
			return &a.Repos[tab.NewRepoIdx]
		}
	}
	return nil
}

func (a *App) openRemoteControlSurface() {
	for _, pl := range a.cachedInstalledPlugins() {
		if pl.ID == "mycode-mobile-sync" {
			a.openInstalledPluginFromTopBar(pl)
			return
		}
	}
	a.OpenPluginCenterWithSearch("mobile")
}

func (a *App) openInstalledPluginFromTopBar(pl plugin.InstalledPlugin) {
	if !pl.Enabled {
		a.OpenPluginCenter()
		a.openInstalledPluginDetail(pl.ID)
		a.Sync()
		return
	}
	if len(pl.Manifest.Pages) > 0 {
		a.OpenPluginTab(pl.ID, pl.Manifest.Pages[0].Route)
		a.Sync()
		return
	}
	if len(pl.Manifest.InspectorPanels) > 0 {
		a.OpenPluginInspector(pl.ID, pl.Manifest.InspectorPanels[0].ID)
		a.Sync()
		return
	}
	if len(pl.Manifest.SettingsTabs) > 0 {
		a.pluginUI.activeSettingsKey = pluginSettingsTabKey(pl.ID, pl.Manifest.SettingsTabs[0].ID)
		a.OpenSettings()
		a.Sync()
		return
	}
	if len(pl.Manifest.ConfigSchema) > 0 {
		a.pluginUI.activeSettingsKey = pluginConfigSettingsKey(pl.ID)
		a.OpenSettings()
		a.Sync()
		return
	}
	a.OpenPluginCenter()
	a.openInstalledPluginDetail(pl.ID)
	a.Sync()
}

func (a *App) sortedInstalledPluginsForMenu(locale string) []plugin.InstalledPlugin {
	src := a.cachedInstalledPlugins()
	if len(src) == 0 {
		return nil
	}
	list := make([]plugin.InstalledPlugin, len(src))
	copy(list, src)
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].Enabled != list[j].Enabled {
			return list[i].Enabled
		}
		ni := strings.ToLower(list[i].Manifest.Name.Resolve(locale, list[i].ID))
		nj := strings.ToLower(list[j].Manifest.Name.Resolve(locale, list[j].ID))
		if ni != nj {
			return ni < nj
		}
		return list[i].ID < list[j].ID
	})
	return list
}

func topBarSubmenuTrigger(pal components.Palette, key string, icon *ui.SVG, label, subName string, activeSub *ui.Signal[string], onActivate func(anchorY float32)) ui.Element {
	var row ui.Element
	row = ui.ButtonBase().Key(key).Label(label).Style(
		s.Width(s.Fill),
		s.Padding(7, 10),
		s.Radius(8),
		s.Justify(s.SpaceBetween),
		s.Align(s.Center),
		s.Cursor(s.CursorPointer),
		s.Background(func() s.Color {
			if activeSub != nil && activeSub.Get() == subName {
				return pal.SurfaceActive
			}
			return s.Transparent
		}),
		s.Hover(s.Background(pal.SurfaceActive)),
		components.HoverTransition,
	).OnHover(func(in bool) {
		if in && onActivate != nil {
			onActivate(row.Bounds().Y)
		}
	}).OnClick(func() {
		if onActivate != nil {
			onActivate(row.Bounds().Y)
		}
	})
	row.Children(func() {
		ui.Row().Style(s.Gap(10), s.Align(s.Center), s.MinWidth(0)).Children(func() {
			if icon != nil {
				ui.Icon(icon).Style(s.FontSize(14), s.NoShrink(true), s.TextColor(pal.TextSecondary))
			}
			ui.Text(label).Style(s.FontSize(13), s.TextColor(pal.Text), s.SingleLine(true), s.MinWidth(0))
		})
		ui.Icon(icons.chevronR).Style(s.FontSize(12.5), s.NoShrink(true), s.TextColor(pal.TextMuted))
	})
	return row
}

// renderTopBarMenu mounts the floating top-right "⋮" overflow menu and its
// left-opening cascading submenus (Split, Copy, Derive, Installed Plugins).
func (a *App) renderTopBarMenu(pal components.Palette) {
	type topBarMenuKey struct {
		open, hasTab, hasThread, isPluginTab, pinned bool
		paneID, tabID, threadID, locale              string
		anchor                                       ui.Rect
	}
	ui.Show(func() bool { return a.sig.topBarMenuOpen != nil && a.sig.topBarMenuOpen.Get() }, func() {
		ui.DynamicOn(func() topBarMenuKey {
			_ = a.sig.overlayRev.Get()
			loc := a.sig.locale.Get()
			if !a.TopBarMenu.Open {
				return topBarMenuKey{locale: loc}
			}
			pane, _, tab := a.findPaneAndTab(a.TopBarMenu.PaneID, a.TopBarMenu.TabID)
			if pane == nil {
				pane = a.focusedPane()
			}
			if tab == nil && pane != nil {
				tab = pane.currentTab()
			}
			k := topBarMenuKey{
				open:   true,
				paneID: a.TopBarMenu.PaneID,
				tabID:  a.TopBarMenu.TabID,
				anchor: a.TopBarMenu.Anchor,
				locale: loc,
			}
			if tab != nil {
				k.hasTab = true
				k.isPluginTab = tab.isPluginTab()
				k.pinned = tab.Pinned
				if tab.ThreadID != "" {
					if th := a.threadByID(tab.ThreadID); th != nil {
						k.hasThread = true
						k.threadID = th.ID
						k.pinned = th.Pinned
					}
				}
			}
			return k
		}, func(k topBarMenuKey) {
			if !k.open {
				return
			}

			pane, tabIdx, tab := a.findPaneAndTab(a.TopBarMenu.PaneID, a.TopBarMenu.TabID)
			if pane == nil {
				pane = a.focusedPane()
			}
			if tab == nil && pane != nil {
				tab = pane.currentTab()
				tabIdx = pane.ActiveTab
			}
			var th *Thread
			if tab != nil && tab.ThreadID != "" {
				th = a.threadByID(tab.ThreadID)
			}
			repo := a.topBarRepoForTab(tab, th)
			locale := a.lang()
			winBounds := a.currentWinBounds()

			estH := float32(340)
			if th == nil {
				estH = 260
			}
			rawX := winBounds.W - topBarMenuWidth - 12
			rawY := float32(46)
			if a.TopBarMenu.Anchor.W > 0 {
				rawX = a.TopBarMenu.Anchor.X + a.TopBarMenu.Anchor.W - topBarMenuWidth
				rawY = a.TopBarMenu.Anchor.Y + a.TopBarMenu.Anchor.H + 6
			}
			menuX, menuY := components.ClampPosition(rawX, rawY, topBarMenuWidth, estH, 10, winBounds)

			components.MenuBackdrop("topbar-menu-backdrop", 92, func() {
				a.closeTopBarMenu()
			})

			hideSub := func() {
				if a.TopBarMenu.Submenu != "" {
					a.setTopBarSubmenu("", 0)
				}
			}

			// Main vertical menu card.
			components.MenuCard(pal, "topbar-menu-card", menuX, menuY, topBarMenuWidth, 102).Children(func() {
				// Group 1: Active conversation / tab actions.
				if pane != nil && tab != nil {
					if !tab.isPluginTab() {
						components.MenuItem(pal, "topbar-menu-rename", icons.edit, a.t("topbar.rename"), a.shortcutHint(shortcutRenameTab), hideSub).OnClick(func() {
							a.closeTopBarMenu()
							a.startRenameTab(locale, pane, tab)
							a.markOverlays()
						})
					}

					isPinned := tab.Pinned
					if th != nil {
						isPinned = th.Pinned
					}
					pinLabel := a.t("topbar.pin")
					if isPinned {
						pinLabel = a.t("topbar.unpin")
					}
					components.MenuItem(pal, "topbar-menu-pin", icons.pin, pinLabel, "", hideSub).OnClick(func() {
						if th != nil {
							a.togglePinThread(th.ID)
							if tab.Pinned != th.Pinned {
								a.togglePinTab(pane, tabIdx)
							}
						} else {
							a.togglePinTab(pane, tabIdx)
						}
						a.closeTopBarMenu()
						a.markTabs()
					})

					if th != nil {
						ui.DynamicOn(th.watchUnread, func(unread bool) {
							key := "menu.markUnread"
							readIcon := icons.unreadDot
							if unread {
								key = "menu.markRead"
								readIcon = icons.check
							}
							components.MenuItem(pal, "topbar-menu-read-state", readIcon, a.t(key), "", hideSub).OnClick(func() {
								a.setThreadUnread(th, !unread)
								a.closeTopBarMenu()
							})
						})
					}

					components.MenuItem(pal, "topbar-menu-close", icons.archive, a.t("topbar.closeChat"), a.shortcutHint(shortcutCloseTab), hideSub).OnClick(func() {
						a.closeTab(pane, tabIdx)
						a.closeTopBarMenu()
						a.markPanes()
					})
				}

				components.MenuItem(pal, "topbar-menu-remote", icons.smartphone, a.t("topbar.remoteControl"), "", hideSub).OnClick(func() {
					a.closeTopBarMenu()
					a.openRemoteControlSurface()
				})

				components.MenuDivider(pal)

				// Group 2: Split pane submenu.
				topBarSubmenuTrigger(pal, "topbar-menu-split", icons.split, a.t("topbar.split"), topBarSubSplit, a.sig.topBarMenuSub, func(anchorY float32) {
					a.setTopBarSubmenu(topBarSubSplit, anchorY)
				})

				components.MenuDivider(pal)

				// Group 3: Copy & Derive submenus.
				if tab != nil {
					topBarSubmenuTrigger(pal, "topbar-menu-copy", icons.copyIcon, a.t("topbar.copy"), topBarSubCopy, a.sig.topBarMenuSub, func(anchorY float32) {
						a.setTopBarSubmenu(topBarSubCopy, anchorY)
					})
				}
				if th != nil {
					topBarSubmenuTrigger(pal, "topbar-menu-derive", icons.branch, a.t("topbar.derive"), topBarSubDerive, a.sig.topBarMenuSub, func(anchorY float32) {
						a.setTopBarSubmenu(topBarSubDerive, anchorY)
					})
				}

				components.MenuDivider(pal)

				// Group 4: Installed plugins submenu.
				topBarSubmenuTrigger(pal, "topbar-menu-plugins", icons.plugin, a.t("topbar.plugins"), topBarSubPlugins, a.sig.topBarMenuSub, func(anchorY float32) {
					a.setTopBarSubmenu(topBarSubPlugins, anchorY)
				})
			})

			// Left-opening cascading submenu card.
			ui.DynamicOn(func() string {
				if a.sig.topBarMenuSub == nil {
					return ""
				}
				return a.sig.topBarMenuSub.Get()
			}, func(sub string) {
				if sub == "" {
					return
				}
				subW := topBarSubmenuWidth
				subEstH := float32(140)
				fallbackOffsetY := float32(150)
				switch sub {
				case topBarSubSplit:
					subEstH = 148
					fallbackOffsetY = 166
				case topBarSubCopy:
					subEstH = 144
					fallbackOffsetY = 208
				case topBarSubDerive:
					subEstH = 92
					fallbackOffsetY = 242
				case topBarSubPlugins:
					subW = topBarPluginsSubWidth
					subEstH = 320
					fallbackOffsetY = 276
				}

				rawSubX := menuX - subW - 6
				if rawSubX < 8 {
					rawSubX = menuX + topBarMenuWidth + 6
				}
				rawSubY := menuY + fallbackOffsetY
				if a.TopBarMenu.SubAnchorY > 0 {
					rawSubY = a.TopBarMenu.SubAnchorY - 6
				}
				subX, subY := components.ClampPosition(rawSubX, rawSubY, subW, subEstH, 10, winBounds)

				components.MenuCard(pal, "topbar-submenu-"+sub, subX, subY, subW, 108).Children(func() {
					switch sub {
					case topBarSubSplit:
						a.renderTopBarSplitSubmenu(pal, pane, tabIdx)
					case topBarSubCopy:
						a.renderTopBarCopySubmenu(pal, locale, tab, th, repo)
					case topBarSubDerive:
						a.renderTopBarDeriveSubmenu(pal, pane, th)
					case topBarSubPlugins:
						a.renderTopBarPluginsSubmenu(pal, locale)
					}
				})
			})
		})
	})
}

func (a *App) renderTopBarSplitSubmenu(pal components.Palette, pane *ChatPane, tabIdx int) {
	components.MenuItem(pal, "topbar-split-right", icons.arrowRight, a.t("topbar.splitRight"), a.shortcutHint(shortcutToggleSplit), nil).OnClick(func() {
		a.closeTopBarMenu()
		if pane != nil {
			a.focusPane(pane)
		}
		a.splitFocusedPaneDir(SplitRight)
		a.markPanes()
	})
	components.MenuItem(pal, "topbar-split-down", icons.arrowDown, a.t("topbar.splitDown"), topBarSplitDownHint(), nil).OnClick(func() {
		a.closeTopBarMenu()
		if pane != nil {
			a.focusPane(pane)
		}
		a.splitFocusedPaneDir(SplitDown)
		a.markPanes()
	})
	components.MenuItem(pal, "topbar-split-replace", icons.plus, a.t("topbar.replaceWithNew"), "", nil).OnClick(func() {
		a.closeTopBarMenu()
		if pane == nil {
			pane = a.focusedPane()
		}
		if pane != nil {
			a.focusPane(pane)
			fresh := a.newBlankTab()
			if tabIdx >= 0 && tabIdx < len(pane.Tabs) {
				pane.Tabs[tabIdx] = fresh
				pane.ActiveTab = tabIdx
			} else {
				pane.Tabs = append(pane.Tabs, fresh)
				pane.ActiveTab = len(pane.Tabs) - 1
			}
			a.ActiveThreadID = ""
			a.Sync()
		}
	})
	if len(a.Panes) > 1 && pane != nil {
		components.MenuDivider(pal)
		components.MenuItem(pal, "topbar-split-close", icons.closeX, a.t("tab.closeSplitLabel"), "", nil).OnClick(func() {
			a.closeTopBarMenu()
			a.mergePane(pane)
		})
	}
}

func (a *App) renderTopBarCopySubmenu(pal components.Palette, locale string, tab *ChatTab, th *Thread, repo *Repo) {
	titleVal := ""
	if tab != nil {
		titleVal = strings.TrimSpace(a.tabTitle(locale, tab))
	}
	if titleVal != "" {
		components.MenuItem(pal, "topbar-copy-title", nil, a.t("topbar.copyTitle"), "", nil).OnClick(func() {
			a.writeClipboardText(titleVal)
			a.closeTopBarMenu()
			a.toast(a.tf("topbar.copiedToast", map[string]any{"label": a.t("topbar.copyTitle")}))
		})
	}

	idVal := ""
	if th != nil && th.ID != "" {
		idVal = th.ID
	} else if tab != nil {
		idVal = tab.ID
	}
	if idVal != "" {
		components.MenuItem(pal, "topbar-copy-id", nil, a.t("topbar.copyID"), "", nil).OnClick(func() {
			a.writeClipboardText(idVal)
			a.closeTopBarMenu()
			a.toast(a.tf("toast.copiedID", map[string]any{"id": idVal}))
		})
	}

	if repo != nil && strings.TrimSpace(repo.Name) != "" {
		nameVal := strings.TrimSpace(repo.Name)
		components.MenuItem(pal, "topbar-copy-project", nil, a.t("topbar.copyProjectName"), "", nil).OnClick(func() {
			a.writeClipboardText(nameVal)
			a.closeTopBarMenu()
			a.toast(a.tf("topbar.copiedToast", map[string]any{"label": a.t("topbar.copyProjectName")}))
		})
	}
	if repo != nil && strings.TrimSpace(repo.Path) != "" {
		pathVal := strings.TrimSpace(repo.Path)
		components.MenuItem(pal, "topbar-copy-path", nil, a.t("topbar.copyProjectPath"), "", nil).OnClick(func() {
			a.writeClipboardText(pathVal)
			a.closeTopBarMenu()
			a.toast(a.tf("topbar.copiedToast", map[string]any{"label": a.t("topbar.copyProjectPath")}))
		})
	}
}

func (a *App) renderTopBarDeriveSubmenu(pal components.Palette, pane *ChatPane, th *Thread) {
	if th == nil {
		return
	}
	if th.canFork() {
		components.MenuItem(pal, "topbar-derive-fork", icons.branch, a.t("topbar.forkConversation"), "", nil).OnClick(func() {
			a.closeTopBarMenu()
			a.forkThreadToNewTab(pane, th)
		})
	}
	components.MenuItem(pal, "topbar-derive-handoff", icons.arrowRight, a.t("topbar.handoffConversation"), "", nil).OnClick(func() {
		a.closeTopBarMenu()
		if pane != nil {
			a.focusPane(pane)
		}
		a.openHandoff(th, handoffContinue)
	})
}

func (a *App) renderTopBarPluginsSubmenu(pal components.Palette, locale string) {
	installed := a.sortedInstalledPluginsForMenu(locale)
	if len(installed) == 0 {
		ui.Box().Style(s.Width(s.Fill), s.Padding(10, 10)).Children(func() {
			ui.Text(a.t("topbar.pluginsEmpty")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
		})
	} else {
		ui.ScrollView().Scrollbars(false).Style(s.Width(s.Fill), s.MaxHeight(300)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(1)).Children(func() {
				for _, item := range installed {
					pl := item
					name := pl.Manifest.Name.Resolve(locale, pl.ID)
					icon, iconBg, iconFg := pluginVisualStyle(pl.ID, pl.Manifest.Runtime)
					if strings.EqualFold(strings.TrimSpace(pl.ID), "mycode-mobile-sync") {
						icon = icons.radioSync
					}
					row := ui.ButtonBase().
						Key("topbar-plugin-item-"+pl.ID).
						Label(name).
						Style(
							s.Width(s.Fill),
							s.Padding(6, 8),
							s.Radius(8),
							s.Justify(s.SpaceBetween),
							s.Gap(8),
							s.Align(s.Center),
							s.Cursor(s.CursorPointer),
							s.Hover(s.Background(pal.SurfaceHover)),
							components.PressScale(0.985),
							components.HoverTransition,
						).OnClick(func() {
						a.closeTopBarMenu()
						a.openInstalledPluginFromTopBar(pl)
					})
					row.Children(func() {
						ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
							ui.Box().Style(
								s.Width(20),
								s.Height(20),
								s.Radius(5),
								s.Background(iconBg),
								s.Align(s.Center),
								s.Justify(s.Center),
								s.NoShrink(true),
							).Children(func() {
								ui.Icon(icon).Style(s.FontSize(12), s.TextColor(iconFg))
							})
							nameColor := pal.Text
							if !pl.Enabled {
								nameColor = pal.TextMuted
							}
							ui.Text(name).Style(s.FontSize(12.5), s.TextColor(nameColor), s.SingleLine(true), s.MinWidth(0))
						})
						if !pl.Enabled {
							ui.Text(a.t("topbar.pluginDisabled")).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true), s.NoShrink(true))
						} else {
							dotColor := pal.TextMuted.Alpha(0.45)
							switch pl.State {
							case plugin.StateRunning:
								dotColor = pal.Success
							case plugin.StateError, plugin.StateCrashloop:
								dotColor = pal.Danger
							}
							ui.Box().Style(
								s.Width(6),
								s.Height(6),
								s.Radius(components.RadiusPill),
								s.Background(dotColor),
								s.NoShrink(true),
							)
						}
					})
				}
			})
		})
	}

	components.MenuDivider(pal)

	centerRow := ui.ButtonBase().
		Key("topbar-plugin-open-center").
		Label(a.t("overview.openPluginCenter")).
		Style(
			s.Width(s.Fill),
			s.Padding(7, 10),
			s.Radius(8),
			s.Justify(s.Start),
			s.Gap(8),
			s.Align(s.Center),
			s.Cursor(s.CursorPointer),
			s.Hover(s.Background(pal.SurfaceHover)),
			components.HoverTransition,
		).OnClick(func() {
		a.closeTopBarMenu()
		a.OpenPluginCenter()
	})
	centerRow.Children(func() {
		ui.Icon(icons.plugin).Style(s.FontSize(13.5), s.TextColor(pal.Link), s.NoShrink(true))
		ui.Text(a.t("overview.openPluginCenter")).Style(s.FontSize(12.5), s.FontWeight(components.WeightMedium), s.TextColor(pal.Link), s.SingleLine(true))
	})
}
