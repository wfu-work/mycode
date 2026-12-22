package mycodeui

import (
	"mycode/internal/components"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// renderRightPanel renders the unified right sidebar host: top drag header
// (with tab strip, [+], [⛶], [◧]), empty-state 4-item launcher, or active panel body.
func (a *App) renderRightPanel(pal components.Palette) {
	tok := components.MesoSettingsTokens()
	ui.Column().Key("right-panel-host").Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Dynamic(func() s.Attr {
			if a.sig.floatingCanvas.Get() {
				return s.Of(s.Background(pal.Stage), s.BorderWidth(0))
			}
			if a.sig.rightPanelExpanded.Get() {
				return s.Of(s.Background(pal.Background), s.BorderWidth(0))
			}
			return s.Of(s.Background(pal.Background), s.BorderWidth(0, 0, 0, 1))
		}),
		s.BorderColor(pal.BorderSubtle),
		components.SidePanelRightTransition,
	).Children(func() {
		ui.Dynamic(func() {
			_ = a.sig.rightPanelRev.Get()
			_ = a.sig.rightPanelExpanded.Get()
			_ = a.sig.sidebarHidden.Get()
			_ = a.sig.floatingCanvas.Get()
			_ = a.sig.locale.Get()
			_ = a.sig.diffRev.Get()

			floating := a.FloatingCanvas
			showLauncher := a.isRightPanelLauncherVisible()
			a.renderRightPanelHeader(pal, showLauncher)

			renderBody := func() {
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
			}

			if !floating {
				renderBody()
				return
			}

			padL := floatingCardSplitHalfGap
			if a.RightPanel.Expanded {
				if a.SidebarHidden {
					padL = floatingCardInset
				} else {
					padL = 0
				}
			}
			ui.Box().Key("rp-card-shell").Style(
				s.Grow(1),
				s.Width(s.Fill),
				s.MinHeight(0),
				s.Padding(0, floatingCardInset, floatingCardInset, padL),
			).Children(func() {
				ui.Column().Key("rp-card-surface").Style(
					s.Width(s.Fill),
					s.Height(s.Fill),
					s.Background(pal.Background),
					s.Radius(floatingCardRadius),
					s.BorderWidth(0.5),
					s.BorderColor(tok.FrameRim),
					s.Overflow(s.Clip),
				).Children(renderBody)
			})
		})
	})
}

func (a *App) renderRightPanelHeader(pal components.Palette, showLauncher bool) {
	c := ui.Current()
	bar := c.TitleBar().Get()
	barH := max(float32(34), bar.Height)
	floating := a.FloatingCanvas

	padL := float32(8)
	if floating && !a.RightPanel.Expanded {
		padL = 4
	}
	if a.RightPanel.Expanded && a.SidebarHidden && bar.Left > 0 {
		padL = bar.Left + 8
	}
	padR := max(float32(8), bar.Right+8)
	if floating {
		padR = max(floatingCardInset, bar.Right+8)
	}

	headerAttrs := []s.Attr{
		s.Height(barH),
		s.Width(s.Fill),
		s.Padding(0, padR, 0, padL),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Gap(6),
		s.NoShrink(true),
	}
	if floating {
		headerAttrs = append(headerAttrs, s.Background(pal.Stage))
	} else if showLauncher {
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
				addBtn = ui.ButtonBase().Group().Key("rp-add-btn").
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
						s.Hover(s.Background(pal.SurfaceHover), s.Scale(1.05)),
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
					ui.Icon(icons.plus).Style(s.FontSize(13), s.TextColor(pal.TextMuted), s.GroupHover(s.TextColor(pal.Text)), components.IconHoverAttr(icons.plus))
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

type rightPanelTabMatch struct{}

func (a *App) renderRightPanelTabPill(pal components.Palette, tab *RightPanelTab, active bool) {
	tok := components.MesoSettingsTokens()
	title := a.rightPanelTabTitle(tab)
	attrs := []s.Attr{
		s.Height(28),
		s.Padding(0, 6, 0, 8),
		s.Radius(7),
		s.Gap(5),
		s.Align(s.Center),
		s.NoShrink(true),
		components.PressScale(0.97),
		components.HoverTransition,
	}
	fg := pal.TextMuted
	if active {
		attrs = append(attrs, s.ZIndex(0))
		fg = pal.Text
	} else {
		attrs = append(attrs, s.ZIndex(1), s.Hover(s.Background(pal.SurfaceHover)))
	}

	pill := ui.Row().Key("rp-tab-" + tab.ID).Group().Style(attrs...)
	pill.Children(func() {
		if active {
			ui.Box().Key("rp-tab-active-pill").PassThrough(true).Style(
				s.Position(s.Absolute),
				s.Left(0),
				s.Top(0),
				s.Right(0),
				s.Bottom(0),
				s.ZIndex(-1),
				s.Radius(7),
				s.Background(tok.SegThumbBg),
				s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Color: pal.ShadowThumb}),
				components.MatchPillTransition(rightPanelTabMatch{}),
			)
		}
		sel := ui.ButtonBase().
			Key("rp-tab-sel-"+tab.ID).
			Label(title).
			Style(
				s.ZIndex(1),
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
			s.ZIndex(1),
			s.Width(18),
			s.Height(18),
			s.Radius(5),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Cursor(s.CursorPointer),
			s.NoShrink(true),
			s.Hover(s.Background(pal.SurfaceActive)),
			components.PressScale(0.9),
			ui.Animate(&ui.Transition{Animation: components.AnimFast, Opacity: true, Colors: true, Pose: true}),
		}
		if !active {
			closeAttrs = append(closeAttrs, s.Opacity(0), s.GroupHover(s.Opacity(1)))
		}
		closeBtn := ui.ButtonBase().Group().
			Key("rp-tab-close-" + tab.ID).
			Label(a.tf("rightPanel.closeTabLabel", map[string]any{"title": title})).
			Style(closeAttrs...).
			OnClick(func() {
				a.CloseRightPanelTab(tab.ID)
			})
		closeBtn.Children(func() {
			ui.Icon(icons.closeX).Style(s.FontSize(10), s.TextColor(pal.TextMuted), s.GroupHover(s.TextColor(pal.Text)), components.IconHoverAttr(icons.closeX))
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
		if tab.Activity != nil {
			a.renderBrowserFramePanel(pal, tab)
			return
		}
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
