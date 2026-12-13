package mycodeui

import (
	"math"
	"strings"
	"unicode"

	"mycode/internal/agent"
	"mycode/internal/components"
	"mycode/internal/contract/sdui"
	"mycode/internal/i18n"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) renderChatPane(pal components.Palette, pane *ChatPane, topLeft, topRight bool) {
	if pane.activeTabKey == nil {
		pane.activeTabKey = ui.NewSignal(a.tabKey(pane))
	}
	// Keep drag-indicator signals scoped to the pane so updating hover feedback
	// during a drag never remounts the tab bar or interrupts the dragged tab.
	dropIndicatorSig := ui.NewSignal(-1)
	activeZoneSig := ui.NewSignal(dropZoneNone)

	ui.Column().Key(pane.ID).Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(pal.Background)).Children(func() {
		ui.Dynamic(func() {
			_ = a.sig.tabsRev.Get()
			_ = a.sig.panesRev.Get()
			_ = a.sig.sidebarHidden.Get()
			_ = a.sig.showDiff.Get()
			_ = a.sig.overlayRev.Get()
			_ = a.sig.locale.Get()
			a.renderTabBar(pal, pane, pane == a.focusedPane(), topLeft, topRight, dropIndicatorSig)
		})

		bodyWrap := ui.Box().Key("pane-body-"+pane.ID).Style(style.Grow(1), style.Width(style.Fill), style.MinHeight(0))
		computeZone := func(payload tabDragPayload, at ui.Point) paneDropZone {
			b := bodyWrap.Bounds()
			if b.W <= 0 || b.H <= 0 {
				return dropZoneNone
			}
			nx := (at.X - b.X) / b.W
			ny := (at.Y - b.Y) / b.H
			zone := paneDropZoneFor(nx, ny, payload.PaneID != pane.ID)
			if a.isPaneDropNoOp(payload.PaneID, payload.TabID, pane, zone) {
				return dropZoneNone
			}
			return zone
		}
		bodyWrap.OnDragMove(func(payload tabDragPayload, at ui.Point) {
			activeZoneSig.Set(computeZone(payload, at))
		})
		bodyWrap.OnDragOver(func(payload tabDragPayload, over bool) {
			if !over {
				activeZoneSig.Set(dropZoneNone)
			}
		})
		bodyWrap.OnDrop(func(payload tabDragPayload, at ui.Point) {
			zone := computeZone(payload, at)
			activeZoneSig.Set(dropZoneNone)
			if zone != dropZoneNone {
				a.applyTabDrop(tabDropAction{
					SrcPaneID: payload.PaneID,
					SrcTabID:  payload.TabID,
					DstPaneID: pane.ID,
					InsertIdx: -1,
					Zone:      zone,
				})
			}
		})

		bodyWrap.Children(func() {
			ui.DynamicOn(pane.activeTabKey.Get, func(_ string) {
				p := pane
				tab := p.currentTab()
				ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
					if tab != nil && tab.isPluginTab() {
						a.renderPluginTab(pal, p, tab)
						return
					}
					if tab == nil || tab.ThreadID == "" {
						a.renderNewThreadCanvas(pal, p, tab)
						return
					}
					t := a.threadByID(tab.ThreadID)
					if t == nil {
						a.renderNewThreadCanvas(pal, p, tab)
						return
					}

					ui.Dynamic(func() {
						_ = a.sig.chatRev.Get()
						_ = a.sig.panesRev.Get()
						_ = a.sig.showDiff.Get()
						_ = a.sig.locale.Get()
						a.renderThreadSubheader(pal, p, tab, t)
					})

					if tab.showTUI(t) {
						ui.Dynamic(func() {
							a.trackChat(&t.terminalRev)
							_ = a.sig.locale.Get()
							a.renderAgentTUIView(pal, p, tab, t)
						})
						return
					}
					ui.Dynamic(func() {
						if tab.ensureViewModeSig().Get() == 1 {
							_ = a.sig.locale.Get()
							ui.Text(a.t("chat.tuiWaiting")).Style(style.Width(style.Fill), style.Padding(6, 14), style.Background(pal.SurfaceMuted), style.FontSize(12), style.TextColor(pal.TextSecondary))
						}
					})
					a.bindApprovalShortcuts(p, t)

					scrollWrap := ui.Box().Style(style.Grow(1), style.Width(style.Fill))
					wrapSize := scrollWrap.Size()
					hasMessages := ui.NewMemo(func() bool {
						a.trackChat(&t.outputRev)
						return len(t.Messages) > 0
					})
					scrollWrap.Children(func() {
						st := tab.chatScroll()
						ui.DynamicOn(hasMessages.Get, func(nonEmpty bool) {
							if !nonEmpty {
								ui.Dynamic(func() {
									_ = a.sig.chatRev.Get()
									_ = a.sig.locale.Get()
									a.renderEmptyThreadCanvas(pal, p, tab, t)
								})
								return
							}
							// The list owns scrolling so it only builds messages near the viewport.
							list := ui.List(func() []*Message {
								a.trackChat(&t.outputRev)
								return t.Messages
							}, func(m *Message) string {
								return m.ID
							}, func(msg *Message, _ ui.ListRow) {
								ui.Column().Style(style.Width(style.Fill), style.Align(style.Center)).Children(func() {
									ui.Column().Style(style.Width(style.Fill), style.MaxWidth(740)).Children(func() {
										a.renderMessage(pal, p, tab, t, msg)
									})
								})
							}).Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(18, 22, 32, 22), style.Gap(20)).EstimatedRowHeight(120)
							list.FollowEnd().Key("scroll-" + tab.ID).TrackScroll(st)
							pane.chatList = list
							ui.OnCleanup(func() {
								if pane.chatList == list {
									pane.chatList = nil
								}
							})
							// A remounted tab may be reading history, even at offset zero.
							if ui.Untrack(func() bool { return st.Y() < st.MaxY() }) {
								list.HoldPlace()
							}
							ui.Effect(func() {
								a.trackChat(&t.outputRev)
								if tab.ForceScrollBottom {
									st.ScrollTo(0, math.MaxFloat32)
									list.ScrollToEnd()
									tab.ForceScrollBottom = false
								}
							})
						})

						ui.Show(func() bool {
							return st.MaxY() > 40 && st.Y() < st.MaxY()-48
						}, func() {
							jump := ui.ButtonBase().Key("jump-bottom-"+tab.ID).
								Style(
									style.Position(style.Absolute),
									style.Bottom(14),
									style.ZIndex(10),
									style.Padding(5, 12),
									style.Radius(components.RadiusPill),
									style.Background(pal.Surface),
									style.BorderWidth(1),
									style.BorderColor(pal.Border),
									style.Shadow(style.BoxShadow{X: 0, Y: 4, Blur: 14, Spread: 0, Color: pal.ShadowSoft}),
									style.Gap(5),
									style.Align(style.Center),
									style.Cursor(style.CursorPointer),
									style.Hover(style.Background(pal.SurfaceHover), style.BorderColor(pal.BorderStrong)),
									style.Dynamic(func() style.Attr {
										sz := wrapSize.Get()
										if sz.Width > 140 {
											return style.Left((sz.Width - 108) / 2)
										}
										return style.Right(16)
									}),
									components.FloatingPillTransition,
									components.PressScale(0.96),
								).
								Label(a.t("chat.scrollToBottom"))
							jump.Children(func() {
								ui.Icon(icons.arrowDown).Style(style.FontSize(12), style.TextColor(pal.TextSecondary))
								ui.Text(func() string {
									_ = a.sig.locale.Get()
									return a.t("chat.scrollToBottom")
								}).Style(style.FontSize(11), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text), style.SingleLine(true))
							})
							jump.OnClick(func() {
								if pane.chatList != nil {
									pane.chatList.ScrollToEnd()
								}
							})
						})
					})

					ui.Show(tab.ensureShowTraySig(), func() {
						a.renderTerminalTray(pal, tab, t)
					})

					a.renderComposer(pal, p, tab, t)
				})
			})

			ui.DynamicOn(activeZoneSig.Get, func(zone paneDropZone) {
				if zone != dropZoneNone {
					a.renderPaneDropPreview(pal, pane.ID, zone, bodyWrap.Bounds())
				}
			})
		})
	})
}

func (a *App) renderPaneDropPreview(pal components.Palette, paneID string, zone paneDropZone, bounds ui.Rect) {
	const inset float32 = 10
	const gap float32 = 6
	var icon *ui.SVG
	var label string
	var posAttrs []style.Attr

	switch zone {
	case dropZoneSplitRight:
		posAttrs = []style.Attr{style.Left(bounds.W/2 + gap), style.Right(inset), style.Top(inset), style.Bottom(inset)}
		icon = icons.arrowRight
		label = a.t("tab.dropSplitRight")
	case dropZoneSplitLeft:
		posAttrs = []style.Attr{style.Left(inset), style.Right(bounds.W/2 + gap), style.Top(inset), style.Bottom(inset)}
		icon = icons.arrowLeft
		label = a.t("tab.dropSplitLeft")
	case dropZoneSplitDown:
		posAttrs = []style.Attr{style.Left(inset), style.Right(inset), style.Top(bounds.H/2 + gap), style.Bottom(inset)}
		icon = icons.arrowDown
		label = a.t("tab.dropSplitDown")
	case dropZoneSplitUp:
		posAttrs = []style.Attr{style.Left(inset), style.Right(inset), style.Top(inset), style.Bottom(bounds.H/2 + gap)}
		icon = icons.arrowUp
		label = a.t("tab.dropSplitUp")
	case dropZoneCenter:
		posAttrs = []style.Attr{style.Left(inset), style.Right(inset), style.Top(inset), style.Bottom(inset)}
		icon = icons.split
		label = a.t("tab.dropMoveHere")
	default:
		return
	}

	c := ui.Current()
	previewBg := style.Dynamic(func() style.Attr {
		if c.Theme().Dark {
			return style.Background(components.NewPalette(true).PrimaryBg.Alpha(0.11))
		}
		return style.Background(components.NewPalette(false).PrimaryBg.Alpha(0.06))
	})

	attrs := []style.Attr{
		style.Position(style.Absolute),
		style.ZIndex(40),
		style.Radius(components.RadiusPanel),
		style.BorderWidth(1.5),
		style.BorderColor(pal.BorderStrong),
		style.Align(style.Center),
		style.Justify(style.Center),
		previewBg,
	}
	attrs = append(attrs, posAttrs...)

	ui.Box().Key("drop-preview-" + paneID).Style(attrs...).Children(func() {
		ui.Row().
			Style(
				style.Padding(7, 14),
				style.Gap(7),
				style.Radius(components.RadiusPill),
				style.Background(pal.Surface),
				style.BorderWidth(1),
				style.BorderColor(pal.BorderStrong),
				style.Shadow(style.BoxShadow{X: 0, Y: 6, Blur: 18, Spread: 0, Color: pal.ShadowSoft}),
				style.Align(style.Center),
			).
			Children(func() {
				ui.Icon(icon).Style(style.FontSize(13), style.TextColor(pal.TextSecondary))
				ui.Text(label).Style(style.FontSize(12), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text), style.SingleLine(true))
			})
	})
}

func tabInsertIndexAt(pane *ChatPane, wx float32) int {
	for i := range pane.Tabs {
		if i < len(pane.tabEls) {
			b := pane.tabEls[i].Bounds()
			if b.W > 0 {
				midX := b.X + b.W/2
				if wx < midX {
					return i
				}
			}
		}
	}
	return len(pane.Tabs)
}

func (a *App) renderTabBar(pal components.Palette, pane *ChatPane, isFocused, topLeft, topRight bool, dropIndicatorSig *ui.Signal[int]) {
	c := ui.Current()
	bar := c.TitleBar().Get()
	barH := max(float32(40), bar.Height)
	padL := float32(8)
	if topLeft && a.SidebarHidden && bar.Left > 0 {
		padL = bar.Left + 8
	}
	padR := float32(8)
	if topRight && bar.Right > 0 && !(a.ShowDiff && a.activeThread() != nil) {
		padR = bar.Right + 8
	}

	tabBar := ui.Row().Key("tab-bar-"+pane.ID).
		Style(
			style.Height(barH),
			style.Padding(4, padR, 0, padL),
			style.Background(pal.Stage),
			style.BorderColor(pal.BorderSubtle),
			style.Align(style.End),
			style.Justify(style.SpaceBetween),
			style.Gap(6),
			style.NoShrink(true),
			style.BorderWidth(0, 0, 1, 0),
		).
		DragWindow()

	// Single drop target on the whole tab bar avoids flicker across the 3px gaps
	// between tabs and lets trailing empty space append cleanly to the strip.
	tabBar.OnDragMove(func(payload tabDragPayload, at ui.Point) {
		rawIdx := tabInsertIndexAt(pane, at.X)
		if finalIdx, noOp := a.resolveTabInsertIndex(pane, payload.PaneID, payload.TabID, rawIdx); !noOp {
			dropIndicatorSig.Set(finalIdx)
		} else {
			dropIndicatorSig.Set(-1)
		}
	})
	tabBar.OnDragOver(func(payload tabDragPayload, over bool) {
		if !over {
			dropIndicatorSig.Set(-1)
		}
	})
	tabBar.OnDrop(func(payload tabDragPayload, at ui.Point) {
		dropIndicatorSig.Set(-1)
		rawIdx := tabInsertIndexAt(pane, at.X)
		a.applyTabDrop(tabDropAction{
			SrcPaneID: payload.PaneID,
			SrcTabID:  payload.TabID,
			DstPaneID: pane.ID,
			InsertIdx: rawIdx,
		})
	})

	tabBar.Children(func() {
		if (len(pane.Tabs) > pane.LastTabCount && pane.LastTabCount > 0) ||
			(pane.ActiveTab == len(pane.Tabs)-1 && len(pane.Tabs) > 1 && a.ShowDiff) {
			pane.tabScroll().ScrollTo(math.MaxFloat32, 0)
		}
		pane.LastTabCount = len(pane.Tabs)
		pane.tabEls = make([]ui.Element, len(pane.Tabs))

		ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Gap(2), style.Align(style.End)).Children(func() {
			if topLeft && a.SidebarHidden {
				// Keep the 28px toggle vertically centered inside the 40px bar (center y=20)
				// so toggling Cmd+B never shifts the button vertically relative to traffic lights.
				ui.Box().Style(style.Margin(0, 2, 6, 0), style.NoShrink(true)).Children(func() {
					components.IconButton(pal, a.t("tab.toggleSidebarLabel"), icons.panelLeft, false).
						Key("show-sidebar-" + pane.ID).
						OnClick(func() {
							a.SidebarHidden = false
							a.markTabs()
							a.markSidebar()
						})
				})
			}

			ui.ScrollView().
				Key("tab-scroll-"+pane.ID).
				TrackScroll(pane.tabScroll()).
				Scrollbars(false).
				Style(style.Direction(style.Horizontal), style.Overflow(style.ScrollX), style.Grow(1), style.MinWidth(0)).
				Children(func() {
					ui.Row().Style(style.Gap(3), style.Align(style.End)).Children(func() {
						tabCount := len(pane.Tabs)
						for i, tab := range pane.Tabs {
							a.renderSingleTab(pal, pane, tab, i, tabCount, i == pane.ActiveTab, isFocused, dropIndicatorSig)
						}
					})
				})

			addBtn := ui.ButtonBase().Key("add-tab-"+pane.ID).
				Style(
					style.Width(28),
					style.Height(28),
					style.Margin(0, 0, 4, 2),
					style.Radius(8),
					style.Align(style.Center),
					style.Justify(style.Center),
					style.Cursor(style.CursorPointer),
					style.NoShrink(true),
					style.Hover(style.Background(pal.SurfaceHover)),
					components.HoverTransition,
					components.PressScale(0.92),
				).
				Label(a.t("tab.newTabLabel"))
			addBtn.Children(func() {
				ui.Icon(icons.plus).Style(style.FontSize(13), style.TextColor(pal.TextMuted))
			})
			addBtn.OnClick(func() {
				a.openBlankTab(pane)
			})
		})

		ui.Row().Style(style.Gap(4), style.Margin(0, 0, 4, 0), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			if len(a.Panes) > 1 {
				components.IconButton(pal, a.t("tab.closeSplitLabel"), icons.closeX, false).
					Key("close-split-" + pane.ID).
					OnClick(func() {
						a.mergePane(pane)
					})
			}
			if topRight {
				components.IconButton(pal, a.t("tab.splitChatLabel"), icons.split, false).
					Key("split-chat-btn").
					OnClick(func() {
						a.splitFocusedPane()
					})

				// Keep a reachable tab strip when the top-right pane is narrow.
				ui.Show(func() bool { return len(a.Panes) == 1 || tabBar.Size().Get().Width >= 320 }, func() {
					// Compact live language switcher popover ("EN", "中文", "日本語", …).
					langAttrs := []style.Attr{
						style.Height(28),
						style.Padding(0, 8),
						style.Radius(8),
						style.Gap(4),
						style.Align(style.Center),
						style.Justify(style.Center),
						style.Cursor(style.CursorPointer),
						style.NoShrink(true),
						components.HoverTransition,
					}
					langFg := pal.TextMuted
					if a.LangPicker.Open {
						langAttrs = append(langAttrs, style.Background(pal.SurfaceActive))
						langFg = pal.Text
					} else {
						langAttrs = append(langAttrs, style.Hover(style.Background(pal.SurfaceHover)))
					}
					langBtn := ui.ButtonBase().Key("toggle-lang").
						Group().
						Style(langAttrs...).
						Label(a.t("tab.toggleLangLabel"))
					langBtn.Children(func() {
						ui.Text(i18n.ShortLabel(a.lang())).Style(
							style.FontSize(11),
							style.FontWeight(components.WeightMedium),
							style.TextColor(langFg),
							style.GroupHover(style.TextColor(pal.Text)),
							style.SingleLine(true),
						)
						ui.Icon(icons.chevronD).Style(
							style.FontSize(10),
							style.TextColor(langFg),
							style.GroupHover(style.TextColor(pal.Text)),
						)
					})
					langBtn.OnClick(func() {
						a.TabMenu.Open = false
						a.ModelPicker.Open = false
						a.SimplePicker.Open = false
						a.LangPicker.Anchor = langBtn.Bounds()
						a.LangPicker.Open = !a.LangPicker.Open
						a.markOverlays()
						a.markTabs()
					})

					isDark := c.Theme().Dark
					themeIcon := icons.moon
					if isDark {
						themeIcon = icons.sun
					}
					components.IconButton(pal, a.t("tab.toggleThemeLabel"), themeIcon, false).
						Key("toggle-theme-btn").
						OnClick(func() {
							if c.Theme().Dark {
								a.ThemeMode = 1
							} else {
								a.ThemeMode = 2
							}
							a.applyWindowTheme(c, a.ThemeMode)
							a.savePreferences()
							a.markTabs()
						})

					if active := a.activeThread(); active != nil && a.threadHasGitDiffs(active) {
						ui.DynamicOn(func() int {
							_ = a.sig.diffRev.Get()
							trackRev(&active.filesRev)
							return len(active.Files)
						}, func(count int) {
							diffLbl := a.tf("tab.diffCount", map[string]any{"count": count})
							components.SecondaryButton(pal, diffLbl, nil).
								Key("toggle-diff-btn").
								OnClick(func() {
									a.toggleDiffPanel()
									a.markDiff()
									a.markTabs()
								})
						})
					}
				})
			}
		})
	})
}

func (a *App) renderSingleTab(pal components.Palette, pane *ChatPane, tab *ChatTab, tabIdx, tabCount int, active, paneFocused bool, dropIndicatorSig *ui.Signal[int]) {
	if tab == nil {
		return
	}
	th := a.threadByID(tab.ThreadID)
	title := ui.NewMemo(func() string {
		if th != nil {
			trackRev(&th.sessionRev)
		}
		return a.tabTitle(a.lang(), tab)
	})

	accentColor := tabColorAt(tab.ColorIdx)
	draggingSig := ui.NewSignal(false)

	var baseAttrs []style.Attr
	baseAttrs = append(baseAttrs,
		style.Height(34),
		style.MaxWidth(186),
		style.MinWidth(100),
		style.Padding(0, 6, 0, 10),
		style.Gap(6),
		style.Align(style.Center),
		style.Shrink(1),
		style.Radius(10, 10, 0, 0),
	)
	if active {
		baseAttrs = append(baseAttrs,
			style.Background(pal.Background),
			style.BorderWidth(1, 1, 0, 1),
			style.BorderColor(pal.Border),
		)
		if accentColor != style.Transparent {
			baseAttrs = append(baseAttrs, style.BorderWidth(2.5, 1, 0, 1), style.BorderColor(accentColor))
		} else if paneFocused && len(a.Panes) > 1 {
			baseAttrs = append(baseAttrs, style.BorderWidth(2, 1, 0, 1), style.BorderColor(pal.BorderStrong))
		}
	} else {
		baseAttrs = append(baseAttrs,
			style.Background(style.Transparent),
			style.BorderWidth(1, 1, 0, 1),
			style.BorderColor(style.Transparent),
			style.Hover(style.Background(pal.SurfaceHover.Alpha(0.55))),
		)
		if accentColor != style.Transparent {
			baseAttrs = append(baseAttrs, style.BorderWidth(2, 0, 0, 0), style.BorderColor(accentColor.Alpha(0.75)))
		}
	}
	baseAttrs = append(baseAttrs,
		style.Dynamic(func() style.Attr {
			if draggingSig.Get() {
				// Dim the resting slot while MyGo's drag preview renders the
				// floating framed card following the pointer.
				return style.Of(
					style.Opacity(0.35),
					style.Background(pal.Surface),
					style.BorderWidth(1, 1, 1, 1),
					style.BorderColor(pal.BorderStrong),
					style.Radius(10),
					style.Shadow(style.BoxShadow{X: 0, Y: 6, Blur: 18, Spread: 0, Color: pal.ShadowSoft}),
				)
			}
			return components.HoverTransition
		}),
	)

	tabBox := ui.Row().Key(tab.ID).
		Group().
		Style(baseAttrs...).
		Drag(tabDragPayload{PaneID: pane.ID, TabID: tab.ID})
	if tabIdx < len(pane.tabEls) {
		pane.tabEls[tabIdx] = tabBox
	}
	tabBox.OnDragging(func(dragging bool) {
		draggingSig.Set(dragging)
		if dragging && a.TabMenu.Open {
			a.closeTabContextMenu()
		}
	})

	tabBox.Children(func() {
		sel := ui.ButtonBase().Key("sel-"+tab.ID).
			Style(
				style.Grow(1),
				style.MinWidth(0),
				style.Height(style.Fill),
				style.Gap(6),
				style.Align(style.Center),
				style.Justify(style.Start),
				style.Cursor(style.CursorPointer),
			).
			Label(func() string { return "Tab " + title.Get() }).
			// Attach Drag on sel as well as tabBox: MyGo 1.0's dragger stops
			// walking ancestors at any child with OnPointer, so having Drag on
			// sel ensures pressing and dragging the tab label initiates drag
			// while keeping double-click and right-click on sel working.
			Drag(tabDragPayload{PaneID: pane.ID, TabID: tab.ID}).
			OnDragging(func(dragging bool) {
				draggingSig.Set(dragging)
				if dragging && a.TabMenu.Open {
					a.closeTabContextMenu()
				}
			})
		sel.Children(func() {
			if accentColor != style.Transparent {
				ui.Box().Style(style.Width(7), style.Height(7), style.Radius(components.RadiusPill), style.Background(accentColor), style.NoShrink(true))
			}
			if tab.isPluginTab() {
				ui.Icon(a.pluginTabIcon(tab)).Style(style.FontSize(12), style.TextColor(pal.TextSecondary))
			} else if th == nil {
				ui.Icon(icons.chatIcon).Style(style.FontSize(12), style.TextColor(pal.TextMuted))
			} else {
				ui.Show(func() bool { return th.watchStatus() == StatusRunning }, func() {
					ui.Spinner().Style(style.FontSize(11), style.TextColor(pal.TextMuted))
				}, func() {
					a.renderProviderIcon(th.Provider, 13, pal)
				})
			}
			ui.Text(title).Style(
				style.FontSize(12),
				style.FontWeight(components.WeightMedium),
				style.Dynamic(func() style.Attr {
					if active || (th != nil && th.watchUnread()) {
						return style.TextColor(pal.Text)
					}
					return style.TextColor(pal.TextMuted)
				}),
				style.SingleLine(true),
				style.Grow(1),
				style.MinWidth(0),
			)
			if th != nil {
				ui.Show(th.watchUnread, func() {
					ui.Box().Style(style.Width(8), style.Height(8), style.Radius(components.RadiusPill), style.Background(pal.Unread), style.NoShrink(true))
				})
				ui.Show(func() bool { return th.watchStatus() == StatusWaiting }, func() {
					ui.Box().Style(style.Width(6), style.Height(6), style.Radius(components.RadiusPill), style.Background(pal.Warning), style.NoShrink(true))
				})
			}
		})
		sel.OnClick(func() {
			pane.ActiveTab = tabIdx
			a.focusPane(pane)
			a.setThreadUnread(a.threadByID(tab.ThreadID), false)
		})
		sel.OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind != ui.PointerPress {
				return
			}
			if ev.Button == 1 {
				// Keep the currently active tab intact so right-clicking a
				// background tab (e.g. to mark read/unread or close) does not
				// hijack focus or implicitly mark it read.
				a.openTabContextMenu(pane, tab, tabBox.Bounds())
				return
			}
			if ev.Button == 0 && ev.Clicks == 2 {
				pane.ActiveTab = tabIdx
				a.focusPane(pane)
				a.startRenameTab(a.lang(), pane, tab)
			}
		})

		if tab.Pinned {
			ui.Icon(icons.pin).Style(style.FontSize(11), style.TextColor(pal.TextMuted))
		} else {
			closeAttrs := []style.Attr{
				style.Width(20),
				style.Height(20),
				style.Radius(6),
				style.Align(style.Center),
				style.Justify(style.Center),
				style.Cursor(style.CursorPointer),
				style.NoShrink(true),
				style.Hover(style.Background(pal.SurfaceHover), style.Opacity(1)),
				components.HoverTransition,
				components.PressScale(0.9),
			}
			if active {
				closeAttrs = append(closeAttrs, style.Opacity(1))
			} else {
				closeAttrs = append(closeAttrs, style.Opacity(0), style.GroupHover(style.Opacity(1)))
			}
			closeBtn := ui.ButtonBase().Key("close-" + tab.ID).
				Style(closeAttrs...).
				Label(func() string { return "Close " + title.Get() })
			closeBtn.Children(func() {
				ui.Icon(icons.closeX).Style(style.FontSize(11), style.TextColor(pal.TextMuted))
			})
			closeBtn.OnClick(func() {
				a.closeTab(pane, tabIdx)
			})
		}

		ui.Show(func() bool {
			return dropIndicatorSig.Get() == tabIdx
		}, func() {
			ui.Box().Style(
				style.Position(style.Absolute),
				style.Left(0),
				style.Top(5),
				style.Bottom(5),
				style.Width(2.5),
				style.Radius(2),
				style.Background(pal.PrimaryBg),
				style.ZIndex(5),
			)
		})
		if tabIdx == tabCount-1 {
			ui.Show(func() bool {
				return dropIndicatorSig.Get() == tabCount
			}, func() {
				ui.Box().Style(
					style.Position(style.Absolute),
					style.Right(0),
					style.Top(5),
					style.Bottom(5),
					style.Width(2.5),
					style.Radius(2),
					style.Background(pal.PrimaryBg),
					style.ZIndex(5),
				)
			})
		}
	})
}

func (a *App) renderThreadSubheader(pal components.Palette, pane *ChatPane, tab *ChatTab, t *Thread) {
	c := ui.Current()
	compact := len(a.Panes) > 1 || a.ShowDiff
	warning := a.watchOverlap(t, "")
	ui.Row().
		Style(
			style.Height(44),
			style.Padding(0, 18),
			style.BorderColor(pal.BorderSubtle),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Gap(10),
			style.NoShrink(true),
			style.BorderWidth(0, 0, 1, 0),
		).
		Children(func() {
			ui.Row().Style(style.Gap(8), style.Align(style.Center), style.Grow(1), style.MinWidth(0)).Children(func() {
				if t.isQuickChat() {
					ui.Row().Key("quick-pill-"+t.ID).
						Style(
							style.Padding(3, 8),
							style.Gap(5),
							style.Radius(components.RadiusPill),
							style.Background(pal.SurfaceMuted),
							style.Align(style.Center),
							style.Shrink(1),
							style.MinWidth(0),
						).
						Children(func() {
							ui.Icon(icons.chatIcon).Style(style.FontSize(11), style.TextColor(pal.TextMuted))
							ui.Text(a.t("chat.quickChatPill")).Style(style.FontSize(11), style.TextColor(pal.TextSecondary), style.SingleLine(true))
						})
				} else {
					repo := a.repoByID(t.RepoID)
					isNonGit := repo != nil && repo.NonGit
					branchKey := "branch-" + t.ID
					branchCopied := a.isCopied(branchKey)
					pillAttrs := []style.Attr{
						style.Padding(3, 8),
						style.Gap(5),
						style.Radius(components.RadiusPill),
						style.Align(style.Center),
						style.Cursor(style.CursorPointer),
						style.Shrink(1),
						style.MinWidth(0),
						components.StatusMorphTransition,
						components.PressScale(0.97),
					}
					if branchCopied {
						pillAttrs = append(pillAttrs, style.Background(pal.SuccessBg))
					} else {
						pillAttrs = append(pillAttrs, style.Background(pal.SurfaceMuted), style.Hover(style.Background(pal.SurfaceHover)))
					}
					copyText := t.Branch
					ariaLbl := "Copy branch " + t.Branch
					if isNonGit {
						copyText = t.WorktreePath
						ariaLbl = "Copy path " + t.WorktreePath
					}
					branchPill := ui.ButtonBase().Key("copy-branch-" + t.ID).
						Style(pillAttrs...).
						Label(ariaLbl)
					if compact {
						branchPill.Tooltip(warning.Get)
					}
					branchPill.Children(func() {
						ic := icons.branch
						if t.isMainRepo() || isNonGit {
							ic = icons.folder
						}
						fg := pal.TextMuted
						lbl := t.Branch
						if isNonGit {
							if repo.isMultiRepo() {
								lbl = repo.Name + " · " + a.tf("sidebar.multiRepoBadge", map[string]any{"count": len(repo.SubRepos)})
							} else {
								lbl = a.t("blank.folderPill")
							}
						} else if t.isMainRepo() {
							lbl = a.tf("blank.mainDirPill", map[string]any{"branch": t.Branch})
						}
						if branchCopied {
							ic = icons.check
							fg = pal.Success
							lbl = a.t("common.copied")
						}
						ui.DynamicOn(func() bool { return compact && !branchCopied && warning.Get() != "" }, func(warn bool) {
							icon, color := ic, fg
							if warn {
								icon, color = icons.alertCircle, pal.Warning
							}
							ui.Icon(icon).Style(style.FontSize(11), style.TextColor(color)).ContentTransition(ui.ContentTransition{})
							ui.Text(lbl).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.TextColor(color), style.SingleLine(true))
						})
					})
					branchPill.OnClick(func() {
						c.WriteClipboard(copyText)
						a.markCopied(branchKey)
					})
				}

				ui.DynamicOn(t.watchStatus, func(status ThreadStatus) {
					switch status {
					case StatusWaiting:
						components.StatusPill(pal.WarningBg, pal.Warning, icons.hand, false, a.t("status.waiting"))
					case StatusRunning:
						components.StatusPill(pal.SurfaceMuted, pal.TextMuted, nil, true, func() string {
							if compact {
								return a.t("status.running")
							}
							a.trackChat(&t.outputRev)
							return a.tf("status.runningElapsed", map[string]any{"elapsed": t.Elapsed})
						})
					default:
						components.StatusPill(pal.SuccessBg, pal.Success, icons.check, false, a.t("status.ready"))
					}
				})
				if !compact {
					ui.DynamicOn(warning.Get, func(warning string) {
						if warning == "" {
							return
						}
						first, _, more := strings.Cut(warning, "\n")
						if more {
							first += " …"
						}
						ui.Row().Key("overlap-"+pane.ID+"-"+tab.ID).Label(warning).Tooltip(warning).
							Style(style.Align(style.Center), style.Gap(5), style.MinWidth(16), style.Shrink(1)).Children(func() {
							ui.Icon(icons.alertCircle).Style(style.FontSize(13), style.TextColor(pal.Warning), style.NoShrink(true))
							ui.Text(first).Style(style.FontSize(12), style.TextColor(pal.Warning), style.SingleLine(true), style.MinWidth(0))
						})
					})
				}
			})

			ui.Row().Style(style.Gap(6), style.Align(style.Center), style.NoShrink(true)).Children(func() {
				a.renderPluginSlotInline(pal, sdui.SlotChatSubheaderActions, "chat-sub-"+pane.ID+"-"+tab.ID, t.ID)
				if tab.ViewMode == 0 && len(t.Messages) > 0 {
					btn := components.GhostButton(pal, a.t("handoff.open"), icons.arrowRight, pal.TextSecondary, false)
					btn.Key("handoff-" + pane.ID + "-" + tab.ID).OnClick(func() { a.focusPane(pane); a.openHandoff(t, handoffContinue) })
				}
				modeSig := tab.ensureViewModeSig()
				components.Segmented(pal, modeSig, false, a.t("chat.modeChat"), a.t("chat.modeTUI"))
				ui.Watch(modeSig.Get, func(next, prev int) {
					if next == prev || tab.ViewMode == next {
						return
					}
					tab.ViewMode = next
					a.focusPane(pane)
					if tab.ViewMode == 1 {
						a.ensureAgentTUI(t, false)
					} else {
						a.refreshThreadDiffsAsync(t, nil, false)
					}
					a.Sync()
				})

				if t.hasWorkspaceDir() {
					if !compact {
						components.GhostButton(pal, a.t("header.ide"), icons.external, pal.TextMuted, false).
							Key("open-ide-" + tab.ID).
							OnClick(func() {
								a.focusPane(pane)
								a.openThreadInIDE(t)
							})
					} else {
						components.IconButton(pal, a.t("header.ide"), icons.external, false).
							Key("open-ide-" + tab.ID).
							OnClick(func() {
								a.focusPane(pane)
								a.openThreadInIDE(t)
							})
					}
				}
			})
		})
}

func (a *App) renderAgentTUIView(pal components.Palette, pane *ChatPane, tab *ChatTab, t *Thread) {
	if tab.sessionLinkOpen == nil {
		tab.sessionLinkOpen = ui.NewSignal(false)
		tab.sessionLinkDraft = ui.NewSignal("")
	}
	linkSession := func() {
		a.focusPane(pane)
		tab.sessionLinkDraft.Set("")
		tab.sessionLinkOpen.Set(true)
	}
	restart := func() {
		a.focusPane(pane)
		a.ensureAgentTUI(t, true)
		a.markChat()
	}

	ui.Column().Key("tui-"+tab.ID).Style(style.Grow(1), style.Width(style.Fill), style.Background(pal.Background)).Children(func() {
		a.renderTerminalSessionLink(pal, tab, t)
		if t.ForkPending || (t.AgentTermCmd == "" && t.needsTUISession()) {
			ui.Column().Style(style.Grow(1), style.Width(style.Fill), style.Align(style.Center), style.Justify(style.Center), style.Padding(20), style.Gap(14)).Children(func() {
				if t.ForkPending {
					ui.Text(a.t("chat.tuiPendingFork")).Style(style.MaxWidth(420), style.FontSize(13), style.TextColor(pal.TextSecondary))
					return
				}
				ui.Text(a.t("chat.tuiMissingSession")).Style(style.MaxWidth(420), style.FontSize(13), style.TextColor(pal.TextSecondary))
				components.PrimaryButton(pal, a.t("chat.tuiLinkSession"), nil).Key("tui-link-" + tab.ID).OnClick(linkSession)
				components.GhostButton(pal, a.t("chat.tuiNewSession"), nil, pal.TextSecondary, false).
					Key("tui-new-" + tab.ID).OnClick(restart)
			})
			return
		}
		if t.AgentTermCmd == "" {
			a.ensureAgentTUI(t, false)
		}
		showGoals := ui.NewSignal(t.goalFallback != "" || agent.IsGoalCommand(agent.Provider(t.Provider), tab.ComposerInput))
		// Slim TUI toolbar: CLI command preview + PTY status badge + Restart + Diff refresh.
		ui.Row().
			Style(
				style.Height(38),
				style.Padding(0, 14),
				style.Background(pal.Stage),
				style.BorderColor(pal.BorderSubtle),
				style.Align(style.Center),
				style.Justify(style.SpaceBetween),
				style.Gap(10),
				style.NoShrink(true),
				style.BorderWidth(0, 0, 1, 0),
			).
			Children(func() {
				ui.Row().Style(style.Gap(8), style.Align(style.Center), style.Grow(1), style.MinWidth(0)).Children(func() {
					a.renderProviderIcon(t.Provider, 14, pal)
					ui.Text("$ "+t.AgentTermCmd).
						Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text), style.SingleLine(true), style.Grow(1), style.MinWidth(0))
					if t.AgentTerm != nil {
						components.Badge(pal.SuccessBg, pal.Success, a.t("chat.tuiLive"))
					} else {
						components.Badge(pal.SurfaceMuted, pal.TextMuted, a.t("chat.tuiPreview"))
					}
				})

				ui.Row().Style(style.Gap(4), style.Align(style.Center), style.NoShrink(true)).Children(func() {
					ui.Dynamic(func() {
						components.IconButton(pal, a.t("goal.mode"), icons.goal, showGoals.Get()).Key("tui-goals-" + pane.ID + "-" + tab.ID).Tooltip(a.t("goal.mode")).OnClick(func() { showGoals.Set(!showGoals.Peek()) })
					})
					if t.SessionID == "" {
						components.GhostButton(pal, a.t("chat.tuiLinkSession"), nil, pal.TextMuted, false).
							Key("tui-link-" + tab.ID).
							OnClick(linkSession)
					}
					components.GhostButton(pal, a.t("chat.tuiRestart"), icons.refresh, pal.TextMuted, false).
						Key("tui-restart-" + tab.ID).
						OnClick(restart)
				})
			})

		ui.Show(showGoals, func() { a.renderTerminalGoals(pal, pane, tab, t) })
		// Live GPU-rendered libghostty-vt interactive CLI.
		if t.AgentTerm != nil {
			terminal.View(t.AgentTerm).Style(style.Grow(1), style.Width(style.Fill))
			return
		}

		// Clean fallback preview (headless tests or missing CLI binary).
		ui.ScrollView().Key("tui-fallback-"+tab.ID).Style(style.Grow(1), style.Width(style.Fill), style.Padding(20, 24)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.MaxWidth(740), style.Gap(14)).Children(func() {
				components.Card(pal).Style(style.Padding(16), style.Gap(10)).Children(func() {
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(8)).Children(func() {
						ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
							ui.Icon(icons.terminal).Style(style.FontSize(14), style.TextColor(pal.Text))
							sessionLbl := a.t("chat.tuiFreshSession")
							if t.SessionID != "" {
								sessionLbl = a.tf("chat.tuiResumeSession", map[string]any{"id": t.SessionID})
							}
							ui.Text(sessionLbl).Style(style.FontSize(13), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text), style.SingleLine(true))
						})
						trayPath := t.WorktreePath
						if trayPath == "" {
							trayPath = "~"
						}
						ui.Text(trayPath).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.TextColor(pal.TextMuted), style.SingleLine(true))
					})

					components.Inset(pal).Style(style.Padding(10, 12), style.Gap(4)).Children(func() {
						ui.Text("$ "+t.AgentTermCmd).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(12), style.TextColor(pal.Text)).Selectable()
						if t.AgentTermErr != "" {
							ui.Text("✕ "+t.AgentTermErr).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.TextColor(pal.Danger))
						}
					})

					ui.Text(a.t("chat.tuiFallbackHint")).Style(style.FontSize(12), style.TextColor(pal.TextMuted))
				})

				if len(t.TerminalLogs) > 0 {
					components.Inset(pal).Style(style.Padding(12, 14), style.Gap(4)).Children(func() {
						for _, line := range t.TerminalLogs {
							col := pal.TextMuted
							if strings.HasPrefix(line, "✓") {
								col = pal.Success
							} else if strings.HasPrefix(line, "$") {
								col = pal.Text
							} else if strings.HasPrefix(line, "✕") {
								col = pal.Danger
							}
							ui.Text(line).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.TextColor(col)).Selectable()
						}
					})
				}
			})
		})
	})
}

func (a *App) renderTerminalSessionLink(pal components.Palette, tab *ChatTab, th *Thread) {
	components.Modal(pal, tab.sessionLinkOpen, 360, a.t("chat.tuiLinkSession"), func() {
		submit := func() {
			id := strings.TrimSpace(tab.sessionLinkDraft.Peek())
			if id == "" || strings.HasPrefix(id, "-") || strings.ContainsFunc(id, func(r rune) bool {
				return unicode.IsSpace(r) || unicode.IsControl(r)
			}) {
				return
			}
			// An automatic callback can bind this thread while the dialog is open.
			if th.SessionID == "" {
				a.setThreadSession(th, id)
			}
			tab.sessionLinkOpen.Set(false)
			a.markChat()
		}
		components.TextField(pal, "tui-session-id-"+tab.ID, tab.sessionLinkDraft, a.t("chat.tuiSessionID")).
			OnSubmit(submit).AutoFocus()
		ui.Row().Style(style.Width(style.Fill), style.Justify(style.End), style.Gap(8)).Children(func() {
			components.SecondaryButton(pal, a.t("rename.cancel"), nil).OnClick(func() { tab.sessionLinkOpen.Set(false) })
			components.PrimaryButton(pal, a.t("rename.save"), nil).OnClick(submit)
		})
	})
}
