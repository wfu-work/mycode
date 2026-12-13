package mycodeui

import (
	"fmt"
	"math"
	"path"
	"slices"
	"strings"
	"unicode"

	"mycode/internal/agent"
	"mycode/internal/components"
	"mycode/internal/contract/sdui"
	"mycode/internal/i18n"
	"mycode/internal/remote"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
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
					renderProviderIcon(th.Provider, 13, pal)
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
					renderProviderIcon(t.Provider, 14, pal)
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

func (a *App) renderNewThreadCanvas(pal components.Palette, pane *ChatPane, tab *ChatTab) {
	c := ui.Current()
	if tab == nil {
		return
	}
	promptSig := tab.ensureNewPromptSig()
	ui.Watch(promptSig.Get, func(v, _ string) {
		tab.NewPrompt = v
	})
	dragOverSig := ui.NewSignal(false)

	resolveMode := func() (hasRepos bool, effectiveMode NewSessionMode, repo Repo, base string) {
		hasRepos = len(a.Repos) > 0
		effectiveMode = tab.NewSessionMode
		if !hasRepos {
			effectiveMode = NewSessionQuick
		} else {
			repo = a.Repos[tab.NewRepoIdx%len(a.Repos)]
			if repo.NonGit {
				if effectiveMode != NewSessionQuick {
					effectiveMode = NewSessionMainRepo
				}
			} else {
				if tab.TargetWorktreePath != "" && effectiveMode == NewSessionWorktree {
					// Honor legacy callers that only populated TargetWorktreePath.
					effectiveMode = NewSessionExistingWorktree
					tab.NewSessionMode = NewSessionExistingWorktree
				}
				bases := a.repoBranches(repo)
				base = bases[tab.NewBranchIdx%len(bases)]
				if effectiveMode == NewSessionExistingWorktree {
					a.syncExistingWorktreeTarget(tab, repo)
				}
			}
		}
		return hasRepos, effectiveMode, repo, base
	}

	ui.Column().Key("blank-"+tab.ID).Style(style.Grow(1), style.Width(style.Fill)).Children(func() {
		ui.ScrollView().Style(style.Grow(1), style.Width(style.Fill), style.Padding(32, 24)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Align(style.Center)).Children(func() {
				ui.Dynamic(func() {
					_ = a.sig.sidebarRev.Get()
					_ = a.sig.chatRev.Get()
					_ = a.sig.locale.Get()
					hasRepos, effectiveMode, repo, _ := resolveMode()

					if !hasRepos {
						ui.Column().Key("blank-empty-"+tab.ID).Style(style.MaxWidth(460), style.Gap(16), style.Padding(44, 0, 12, 0), style.Align(style.Center)).Children(func() {
							ui.Box().
								Style(style.Width(48), style.Height(48), style.Radius(14), style.Background(pal.SurfaceMuted), style.BorderWidth(1), style.BorderColor(pal.BorderSubtle), style.Align(style.Center), style.Justify(style.Center)).
								Children(func() {
									ui.Icon(icons.folder).Style(style.FontSize(20), style.TextColor(pal.TextMuted))
								})
							ui.Column().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
								ui.Text(a.t("blank.noRepoTitle")).Style(style.FontSize(16), style.FontWeight(components.WeightMedium), style.LetterSpacing(components.TrackingHeading), style.TextColor(pal.Text))
								ui.Text(a.t("blank.noRepoSubtitle")).Style(style.FontSize(12), style.TextColor(pal.TextMuted), style.TextAlign(style.Center))
							})
							components.SecondaryButton(pal, a.t("blank.addRepoCTA"), icons.plus).
								Key("blank-add-repo-" + tab.ID).
								OnClick(func() {
									a.addLocalRepoDialog()
									a.Sync()
								})
						})
						return
					}

					heroIcon := icons.chatIcon
					titleText := a.t("blank.title")
					subtitleText := a.t("blank.subtitle")
					switch effectiveMode {
					case NewSessionExistingWorktree:
						heroIcon = icons.branch
						titleText = a.t("blank.titleExistingWorktree")
						subtitleText = a.t("blank.subtitleExistingWorktree")
					case NewSessionMainRepo:
						heroIcon = icons.folder
						if repo.isMultiRepo() {
							titleText = a.t("blank.titleMultiRepo")
							subtitleText = a.tf("blank.subtitleMultiRepo", map[string]any{"count": len(repo.SubRepos)})
						} else if repo.NonGit {
							titleText = a.t("blank.titleFolder")
							subtitleText = a.t("blank.subtitleFolder")
						} else {
							titleText = a.t("blank.titleMainRepo")
							subtitleText = a.t("blank.subtitleMainRepo")
						}
					case NewSessionQuick:
						heroIcon = icons.chatIcon
						titleText = a.t("blank.titleQuickChat")
						subtitleText = a.t("blank.subtitleQuickChat")
					}

					ui.Column().Style(style.Width(style.Fill), style.MaxWidth(580), style.Gap(18), style.Padding(28, 0, 12, 0), style.Align(style.Center)).Children(func() {
						ui.Box().
							Style(style.Width(42), style.Height(42), style.Radius(12), style.Background(pal.SurfaceMuted), style.BorderWidth(1), style.BorderColor(pal.BorderSubtle), style.Align(style.Center), style.Justify(style.Center)).
							Children(func() {
								ui.Icon(heroIcon).Style(style.FontSize(18), style.TextColor(pal.TextMuted))
							})

						ui.Column().Style(style.Align(style.Center), style.Gap(5)).Children(func() {
							ui.Text(titleText).Style(style.FontSize(16), style.FontWeight(components.WeightMedium), style.LetterSpacing(components.TrackingHeading), style.TextColor(pal.Text))
							ui.Text(subtitleText).Style(style.FontSize(12), style.TextColor(pal.TextMuted), style.TextAlign(style.Center))
						})

						if repo.NonGit {
							segIdx := 0
							if effectiveMode == NewSessionQuick {
								segIdx = 1
							}
							modeSig := ui.NewSignal(segIdx)
							ui.Watch(modeSig.Get, func(idx, _ int) {
								nextMode := NewSessionMainRepo
								if idx == 1 {
									nextMode = NewSessionQuick
								}
								if nextMode == tab.NewSessionMode {
									return
								}
								a.focusPane(pane)
								a.SimplePicker.Open = false
								tab.NewSessionMode = nextMode
								tab.clearWorktreeTarget()
								a.markChat()
								a.markOverlays()
							})
							ui.ScrollView().Key("blank-mode-folder-"+tab.ID).Scrollbars(false).
								Style(style.Direction(style.Horizontal), style.Overflow(style.ScrollX), style.MaxWidth(style.Percent(100))).
								Children(func() {
									components.Segmented(pal, modeSig, false,
										a.t("blank.modeFolder"),
										a.t("blank.modeQuickChat"),
									)
								})
						} else {
							modeSig := ui.NewSignal(int(effectiveMode))
							ui.Watch(modeSig.Get, func(modeIdx, _ int) {
								nextMode := NewSessionMode(modeIdx)
								if nextMode == tab.NewSessionMode {
									return
								}
								a.focusPane(pane)
								a.SimplePicker.Open = false
								tab.NewSessionMode = nextMode
								if nextMode == NewSessionExistingWorktree {
									a.syncExistingWorktreeTarget(tab, repo)
								} else {
									tab.clearWorktreeTarget()
								}
								a.markChat()
								a.markOverlays()
							})
							ui.ScrollView().Key("blank-mode-"+tab.ID).Scrollbars(false).
								Style(style.Direction(style.Horizontal), style.Overflow(style.ScrollX), style.MaxWidth(style.Percent(100))).
								Children(func() {
									components.Segmented(pal, modeSig, false,
										a.t("blank.modeNewWorktree"),
										a.t("blank.modeExistingWorktree"),
										a.t("blank.modeMainRepo"),
										a.t("blank.modeQuickChat"),
									)
								})
						}

						suggestions := []string{
							a.t("blank.suggestion1"),
							a.t("blank.suggestion2"),
							a.t("blank.suggestion3"),
							a.t("blank.suggestion4"),
						}
						ui.Column().Style(style.Width(style.Fill), style.Gap(8), style.Padding(4, 0, 0, 0)).Children(func() {
							for i := 0; i < len(suggestions); i += 2 {
								ui.Row().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
									for j := i; j < i+2 && j < len(suggestions); j++ {
										sug := suggestions[j]
										btn := ui.ButtonBase().Key(fmt.Sprintf("%s-sug-%d", tab.ID, j)).
											Style(
												style.Grow(1),
												style.Padding(9, 13),
												style.Radius(12),
												style.Background(pal.Surface),
												style.BorderWidth(1),
												style.BorderColor(pal.Border),
												style.Justify(style.Start),
												style.Cursor(style.CursorPointer),
												style.Hover(style.Background(pal.SurfaceMuted), style.BorderColor(pal.BorderStrong)),
												components.HoverTransition,
												components.PressScale(0.985),
											).
											Label(sug)
										btn.Children(func() {
											ui.Text(sug).Style(style.FontSize(12), style.TextColor(pal.TextSecondary), style.SingleLine(true))
										})
										btn.OnClick(func() {
											a.focusPane(pane)
											tab.NewPrompt = sug
											promptSig.Set(sug)
										})
									}
								})
							}
						})
					})
				})
			})
		})

		ui.Column().Style(style.Width(style.Fill), style.Padding(8, 22, 16, 22), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			surface := components.ComposerSurface(pal).
				Style(
					style.MaxWidth(740),
					style.Dynamic(func() style.Attr {
						if dragOverSig.Get() {
							return style.Of(style.BorderWidth(1.5), style.BorderColor(pal.PrimaryBg))
						}
						return style.Attr{}
					}),
				).
				OnFileDrop(func(dropped []string) {
					dragOverSig.Set(false)
					if len(dropped) > 0 {
						a.addAttachmentPathsToTab(tab, dropped)
						a.markChat()
					}
				}).
				OnFileDragOver(func(over bool) {
					dragOverSig.Set(over)
				})

			surface.Children(func() {
				ui.Show(dragOverSig, func() {
					ui.Row().Style(style.Width(style.Fill), style.Padding(4, 6), style.Radius(8), style.Background(pal.SurfaceMuted), style.Gap(6), style.Align(style.Center)).Children(func() {
						ui.Icon(icons.paperclip).Style(style.FontSize(12), style.TextColor(pal.TextSecondary))
						ui.Text(func() string {
							_ = a.sig.locale.Get()
							return a.t("chat.dropToAttach")
						}).Style(style.FontSize(12), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text), style.SingleLine(true))
					})
				})

				ui.Dynamic(func() {
					_ = a.sig.chatRev.Get()
					a.renderAttachmentStrip(pal, "new-att-"+tab.ID, tab.Attachments, true, func(rmID string) {
						a.removeAttachmentFromTab(tab, rmID)
						a.markChat()
					})
				})

				var area *ui.TextAreaElement
				area = ui.TextAreaBase(a.goalEditorText(tab, nil, promptSig)).
					Placeholder(func() string {
						_ = a.sig.locale.Get()
						if agent.IsGoalCommand(agent.Provider(tab.NewProvider), promptSig.Get()) {
							return a.t("goal.placeholder")
						}
						_ = a.sig.chatRev.Get()
						_ = a.sig.sidebarRev.Get()
						_, effectiveMode, repo, _ := resolveMode()
						switch effectiveMode {
						case NewSessionExistingWorktree:
							if tab.TargetBranch != "" {
								return a.tf("blank.placeholderExisting", map[string]any{"branch": shortBranchName(tab.TargetBranch)})
							}
						case NewSessionMainRepo:
							if repo.NonGit {
								return a.tf("blank.placeholderFolder", map[string]any{"folder": repo.Name})
							}
							return a.tf("blank.placeholderMainRepo", map[string]any{"repo": repo.Name})
						case NewSessionQuick:
							return a.t("blank.placeholderQuick")
						}
						return a.t("blank.placeholder")
					}).
					Lines(2, 5).
					OnPaste(func(text string) bool {
						ok := a.handleComposerPaste(c, tab, text)
						if ok {
							a.markChat()
						}
						return ok
					}).
					OnTextKey(func(k ui.TextKey) bool {
						if k.Key != ui.KeyEnter {
							return false
						}
						if k.Mods == ui.Cmd {
							selStart, selEnd := area.TextSelection()
							area.ReplaceText(selStart, selEnd, "\n")
							return true
						}
						if k.Mods != 0 {
							return false
						}
						tab.NewPrompt = promptSig.Peek()
						a.createThreadInTab(pane, tab)
						a.Sync()
						return true
					})
				area.Key("new-ta-"+tab.ID).
					Label(a.t("blank.placeholder")).
					Style(style.PlaceholderColor(pal.TextMuted), style.FontSize(13), style.TextColor(pal.Text), style.Width(style.Fill))

				ui.Dynamic(func() {
					_ = a.sig.chatRev.Get()
					_ = a.sig.panesRev.Get()
					_ = a.sig.showDiff.Get()
					_ = a.sig.overlayRev.Get()
					_ = a.sig.sidebarRev.Get()
					_ = a.sig.locale.Get()
					_, effectiveMode, repo, base := resolveMode()
					model := a.syncBlankAgent(tab)

					if model.Provider == "" {
						a.renderAgentUnavailable(pal, "")
					}
					compact := len(a.Panes) > 1 || a.shouldShowDiffPanel()
					repoLabel := repo.Name
					selectedModelID := tab.NewModelID
					if selectedModelID == "" {
						selectedModelID = a.defaultModelIDFor(model.Provider)
					}
					selectedEffort := tab.NewEffort
					if selectedEffort == "" {
						selectedEffort = a.defaultEffortFor(model.Provider)
					}
					modelLabel := a.composerModelLabel(model.Provider, selectedModelID, selectedEffort, len(a.Panes) > 1) + a.speedSuffix(tab.NewServiceTier)
					startLabel := a.t("blank.startWorktree")
					switch effectiveMode {
					case NewSessionExistingWorktree:
						if tab.TargetBranch != "" {
							shortTarget := shortBranchName(tab.TargetBranch)
							startLabel = a.tf("blank.startSessionInWorktree", map[string]any{"branch": truncateRunes(shortTarget, 14)})
						} else {
							startLabel = a.t("blank.startShort")
						}
					case NewSessionMainRepo:
						if repo.NonGit {
							startLabel = a.t("blank.startFolder")
						} else {
							startLabel = a.t("blank.startMainRepo")
						}
					case NewSessionQuick:
						startLabel = a.t("blank.startQuickChat")
					}
					if compact {
						if parts := strings.Split(repo.Name, "/"); len(parts) > 1 {
							repoLabel = parts[len(parts)-1]
						}
						if len(a.Panes) > 1 {
							startLabel = a.t("blank.startShort")
						}
					}
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(8)).Children(func() {
						ui.Row().Style(style.Gap(2), style.Align(style.Center)).Children(func() {
							components.IconButton(pal, a.t("chat.attachFiles"), icons.paperclip, len(tab.Attachments) > 0).
								Key("blank-attach-" + tab.ID).
								OnClick(func() {
									a.focusPane(pane)
									a.openAttachmentPickerForTab(tab)
								})
							if model.Provider != "" {
								a.renderGoalToggle(pal, pane, tab, nil, model.Provider, promptSig, area, surface)
							}
							switch effectiveMode {
							case NewSessionQuick:
								ui.Row().
									Style(style.Padding(4, 9), style.Gap(5), style.Radius(components.RadiusControl), style.Background(pal.SurfaceMuted), style.Align(style.Center)).
									Children(func() {
										ui.Icon(icons.chatIcon).Style(style.FontSize(11), style.TextColor(pal.TextMuted))
										ui.Text(a.t("blank.quickChatPill")).Style(style.FontSize(11), style.TextColor(pal.TextSecondary), style.SingleLine(true))
									})
							case NewSessionMainRepo:
								repoWrap := ui.Box().Key("blank-repo-" + tab.ID)
								repoWrap.Children(func() {
									active := a.SimplePicker.Open && a.SimplePicker.Kind == "repo" && a.SimplePicker.TabID == tab.ID
									components.GhostButton(pal, repoLabel+" ▾", icons.folder, pal.TextMuted, active).
										Key("blank-repo-btn-" + tab.ID).
										OnClick(func() {
											a.focusPane(pane)
											a.openSimplePicker("repo", pane, tab, repoWrap.Bounds())
										})
								})
								pillText := a.tf("blank.mainDirPill", map[string]any{"branch": repo.BaseBranch})
								if repo.isMultiRepo() {
									pillText = a.tf("sidebar.multiRepoBadge", map[string]any{"count": len(repo.SubRepos)})
								} else if repo.NonGit {
									pillText = a.t("blank.folderPill")
								}
								ui.Row().
									Style(style.Padding(4, 9), style.Gap(5), style.Radius(components.RadiusControl), style.Background(pal.SurfaceMuted), style.Align(style.Center)).
									Children(func() {
										ui.Icon(icons.folder).Style(style.FontSize(11), style.TextColor(pal.TextMuted))
										ui.Text(pillText).
											Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.TextColor(pal.Text), style.SingleLine(true))
									})
							case NewSessionExistingWorktree:
								repoWrap := ui.Box().Key("blank-repo-" + tab.ID)
								repoWrap.Children(func() {
									active := a.SimplePicker.Open && a.SimplePicker.Kind == "repo" && a.SimplePicker.TabID == tab.ID
									components.GhostButton(pal, repoLabel+" ▾", icons.folder, pal.TextMuted, active).
										Key("blank-repo-btn-" + tab.ID).
										OnClick(func() {
											a.focusPane(pane)
											a.openSimplePicker("repo", pane, tab, repoWrap.Bounds())
										})
								})
								wtLabel := a.t("blank.noExistingWorktrees")
								if tab.TargetBranch != "" {
									wtLabel = truncateRunes(shortBranchName(tab.TargetBranch), 18)
								}
								wtWrap := ui.Box().Key("blank-wt-" + tab.ID)
								wtWrap.Children(func() {
									active := a.SimplePicker.Open && a.SimplePicker.Kind == "worktree" && a.SimplePicker.TabID == tab.ID
									components.GhostButton(pal, wtLabel+" ▾", icons.branch, pal.TextMuted, active).
										Key("blank-wt-btn-" + tab.ID).
										OnClick(func() {
											a.focusPane(pane)
											a.openSimplePicker("worktree", pane, tab, wtWrap.Bounds())
										})
								})
							default: // NewSessionWorktree
								repoWrap := ui.Box().Key("blank-repo-" + tab.ID)
								repoWrap.Children(func() {
									active := a.SimplePicker.Open && a.SimplePicker.Kind == "repo" && a.SimplePicker.TabID == tab.ID
									components.GhostButton(pal, repoLabel+" ▾", icons.folder, pal.TextMuted, active).
										Key("blank-repo-btn-" + tab.ID).
										OnClick(func() {
											a.focusPane(pane)
											a.openSimplePicker("repo", pane, tab, repoWrap.Bounds())
										})
								})
								brWrap := ui.Box().Key("blank-br-" + tab.ID)
								brWrap.Children(func() {
									active := a.SimplePicker.Open && a.SimplePicker.Kind == "branch" && a.SimplePicker.TabID == tab.ID
									components.GhostButton(pal, base+" ▾", icons.branch, pal.TextMuted, active).
										Key("blank-br-btn-" + tab.ID).
										OnClick(func() {
											a.focusPane(pane)
											a.openSimplePicker("branch", pane, tab, brWrap.Bounds())
										})
								})
							}
							if model.Provider == "" {
								return
							}
							modelWrap := ui.Box().Key("blank-mdl-" + tab.ID)
							modelWrap.Children(func() {
								active := a.ModelPicker.Open && a.ModelPicker.TabID == tab.ID
								brandGhostButton(pal, modelLabel+" ▾", model.Provider, active).
									Key("blank-mdl-btn-" + tab.ID).
									OnClick(func() {
										a.focusPane(pane)
										workDir := repo.Path
										switch effectiveMode {
										case NewSessionQuick:
											workDir = ""
										case NewSessionExistingWorktree:
											workDir = tab.TargetWorktreePath
										}
										a.openModelPicker(pane, tab, true, model.Provider, expandHome(workDir), modelWrap.Bounds())
									})
							})
							if !compact {
								modeOpt := a.permissionModeOption(model.Provider, tab.NewMode)
								modeLbl := a.permissionLabel(modeOpt)
								modeCol := pal.TextMuted
								if modeOpt.Danger {
									modeCol = pal.Danger
								}
								modeWrap := ui.Box().Key("blank-mode-perm-" + tab.ID)
								modeWrap.Children(func() {
									active := a.SimplePicker.Open && a.SimplePicker.Kind == "mode" && a.SimplePicker.TabID == tab.ID
									components.GhostButton(pal, modeLbl+" ▾", icons.shield, modeCol, active).
										Key("blank-mode-btn-" + tab.ID).
										OnClick(func() {
											a.focusPane(pane)
											a.openSimplePicker("mode", pane, tab, modeWrap.Bounds())
										})
								})
							}
						})

						ui.Row().Style(style.Gap(8), style.Align(style.Center), style.NoShrink(true)).Children(func() {
							if model.Provider == "" {
								return
							}
							if !compact {
								components.Keycap(pal, "↵", false)
							}
							components.PrimaryButton(pal, startLabel, icons.send).
								Key("blank-start-" + tab.ID).
								OnClick(func() {
									a.createThreadInTab(pane, tab)
									a.Sync()
								})
						})
					})
				})
			})
		})
	})
}

func (a *App) renderEmptyThreadCanvas(pal components.Palette, pane *ChatPane, tab *ChatTab, t *Thread) {
	agentName := strings.TrimSpace(t.ModelLabel)
	if agentName == "" {
		if t.Provider == "" {
			agentName = providerDisplayName(ProviderClaude)
		} else {
			agentName = providerDisplayName(t.Provider)
		}
	}
	repoName := ""
	if r := a.repoByID(t.RepoID); r != nil {
		repoName = r.Name
	}

	ui.ScrollView().Key("empty-thread-"+tab.ID).Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(24, 22)).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.Align(style.Center)).Children(func() {
			ui.Column().
				Style(
					style.Width(style.Fill),
					style.MaxWidth(580),
					style.Gap(18),
					style.Padding(52, 0, 16, 0),
					style.Align(style.Center),
					components.DisclosureTransition,
				).
				Children(func() {
					// Focal rounded provider emblem.
					ui.Box().
						Style(
							style.Width(48),
							style.Height(48),
							style.Radius(14),
							style.Background(pal.SurfaceMuted),
							style.BorderWidth(1),
							style.BorderColor(pal.BorderSubtle),
							style.Shadow(style.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: pal.ShadowSoft}),
							style.Align(style.Center),
							style.Justify(style.Center),
						).
						Children(func() {
							renderProviderIcon(t.Provider, 22, pal)
						})

					// Title, workspace context badge, and subtitle.
					ui.Column().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
						emptyTitle := a.tf("chat.emptyTitle", map[string]any{"branch": t.shortBranch()})
						emptySubtitle := a.tf("chat.emptySubtitle", map[string]any{"agent": agentName})
						switch {
						case t.isQuickChat():
							emptyTitle = a.t("chat.emptyTitleQuick")
							emptySubtitle = a.tf("chat.emptySubtitleQuick", map[string]any{"agent": agentName})
						case t.isMainRepo():
							if r := a.repoByID(t.RepoID); r != nil && r.NonGit {
								emptyTitle = a.tf("chat.emptyTitleFolder", map[string]any{"folder": repoName})
								if r.isMultiRepo() {
									emptySubtitle = a.tf("chat.emptySubtitleMultiRepo", map[string]any{"agent": agentName, "count": len(r.SubRepos)})
								} else {
									emptySubtitle = a.tf("chat.emptySubtitleFolder", map[string]any{"agent": agentName})
								}
							} else {
								emptyTitle = a.tf("chat.emptyTitleMainRepo", map[string]any{"repo": repoName, "branch": t.shortBranch()})
								emptySubtitle = a.tf("chat.emptySubtitleMainRepo", map[string]any{"agent": agentName})
							}
						}
						ui.Text(emptyTitle).
							Style(style.FontSize(17), style.FontWeight(components.WeightMedium), style.LetterSpacing(components.TrackingHeading), style.TextColor(pal.Text))

						if repoName != "" {
							ui.Row().
								Style(style.Padding(3, 10), style.Gap(6), style.Radius(components.RadiusPill), style.Background(pal.SurfaceMuted), style.BorderWidth(1), style.BorderColor(pal.BorderSubtle), style.Align(style.Center)).
								Children(func() {
									ui.Icon(icons.folder).Style(style.FontSize(11), style.TextColor(pal.TextMuted))
									ui.Text(repoName).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.TextColor(pal.TextSecondary), style.SingleLine(true))
									ui.Text("·").Style(style.FontSize(11), style.TextColor(pal.TextMuted), style.SingleLine(true))
									ui.Text(agentName).Style(style.FontSize(11), style.TextColor(pal.TextSecondary), style.SingleLine(true))
								})
						}

						if t.WorktreeCreating {
							ui.Row().Style(style.Gap(6), style.Align(style.Center), style.Padding(2, 0, 0, 0)).Children(func() {
								ui.Spinner().Style(style.FontSize(11), style.TextColor(pal.TextMuted))
								ui.Text(a.tf("chat.emptyCreating", map[string]any{"branch": t.Branch})).
									Style(style.FontSize(12), style.TextColor(pal.TextMuted), style.Opacity(components.LivePulseOpacity()))
							})
						} else {
							ui.Text(emptySubtitle).
								Style(style.FontSize(12), style.TextColor(pal.TextMuted))
						}
					})

					// 2x2 quick-start prompt cards tailored to a freshly opened worktree.
					type quickPrompt struct {
						icon *ui.SVG
						text string
					}
					prompts := []quickPrompt{
						{icons.search, a.t("chat.emptyPrompt1")},
						{icons.branch, a.t("chat.emptyPrompt2")},
						{icons.terminal, a.t("chat.emptyPrompt3")},
						{icons.edit, a.t("chat.emptyPrompt4")},
					}
					ui.Column().Style(style.Width(style.Fill), style.Gap(8), style.Padding(6, 0, 0, 0)).Children(func() {
						for i := 0; i < len(prompts); i += 2 {
							ui.Row().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
								for j := i; j < i+2 && j < len(prompts); j++ {
									p := prompts[j]
									btn := ui.ButtonBase().Key(fmt.Sprintf("%s-empty-sug-%d", tab.ID, j)).
										Style(
											style.Grow(1),
											style.MinWidth(0),
											style.Padding(10, 12),
											style.Radius(12),
											style.Background(pal.Surface),
											style.BorderWidth(1),
											style.BorderColor(pal.Border),
											style.Shadow(style.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: pal.ShadowSoft}),
											style.Gap(8),
											style.Align(style.Center),
											style.Justify(style.Start),
											style.Cursor(style.CursorPointer),
											style.Hover(style.Background(pal.SurfaceMuted), style.BorderColor(pal.BorderStrong)),
											components.HoverTransition,
											components.PressScale(0.985),
										).
										Label(p.text)
									btn.Children(func() {
										ui.Icon(p.icon).Style(style.FontSize(12), style.TextColor(pal.TextMuted), style.NoShrink(true))
										ui.Text(p.text).
											Style(style.FontSize(12), style.TextColor(pal.TextSecondary), style.SingleLine(true), style.Grow(1), style.MinWidth(0))
									})
									btn.OnClick(func() {
										a.focusPane(pane)
										tab.ComposerInput = p.text
										tab.ensureComposerSig().Set(p.text)
									})
								}
							})
						}
					})

					// Subtle keyboard-shortcut footer matching Arc UI keycap language.
					ui.Row().Style(style.Gap(14), style.Padding(4, 0, 0, 0), style.Align(style.Center)).Children(func() {
						hints := []struct {
							key string
							lbl string
						}{
							{"⌘K", a.t("chat.emptyHintCmdK")},
							{"⌃`", a.t("chat.emptyHintTerm")},
							{"⌘D", a.t("chat.emptyHintDiff")},
							{"⌘↵", a.t("chat.emptyHintNewline")},
						}
						for _, h := range hints {
							ui.Row().Style(style.Gap(5), style.Align(style.Center)).Children(func() {
								components.Keycap(pal, h.key, false)
								ui.Text(h.lbl).Style(style.FontSize(11), style.TextColor(pal.TextMuted), style.SingleLine(true))
							})
						}
					})
				})
		})
	})
}

func (a *App) renderMessage(pal components.Palette, pane *ChatPane, tab *ChatTab, t *Thread, m *Message) {
	c := ui.Current()
	defer a.bindRenderThread(t)()
	if m.HandoffFrom != "" && m.HandoffTo != "" {
		ui.Row().Key("switch-divider-"+pane.ID+"-"+tab.ID+"-"+m.ID).Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8), style.Padding(8, 0, 14, 0)).Children(func() {
			ui.Box().Style(style.Grow(1), style.Height(1), style.Background(pal.Border))
			renderProviderIcon(m.HandoffFrom, 13, pal)
			ui.Text(providerDisplayName(m.HandoffFrom)).Style(style.FontSize(12), style.TextColor(pal.TextSecondary))
			ui.Icon(icons.arrowRight).Style(style.FontSize(12), style.TextColor(pal.TextMuted))
			renderProviderIcon(m.HandoffTo, 13, pal)
			ui.Text(providerDisplayName(m.HandoffTo)).Style(style.FontSize(12), style.TextColor(pal.Text))
			ui.Box().Style(style.Grow(1), style.Height(1), style.Background(pal.Border))
		})
	}
	if m.IsUser {
		ui.Column().Key(m.ID).Group().Style(style.Width(style.Fill), style.Align(style.End)).Children(func() {
			ui.Column().
				Style(
					style.MaxWidth(540),
					style.Padding(10, 15),
					style.Gap(8),
					style.Radius(18),
					style.Background(pal.SurfaceMuted),
					style.BorderWidth(1),
					style.BorderColor(pal.BorderSubtle),
				).
				Children(func() {
					if len(m.Attachments) > 0 {
						a.renderAttachmentStrip(pal, "msg-att-"+m.ID, m.Attachments, false, nil)
					}
					if strings.TrimSpace(m.Text) != "" {
						wt := ""
						if t != nil {
							wt = t.WorktreePath
						}
						if md, ok := formatUserMessageLinksAsMarkdown(m.Text, wt); ok {
							markdown.View(md, a.markdownLinkOptions(&a.UserMDOpts, pane, t))
						} else {
							ui.Text(m.Text).Selectable().Style(style.FontSize(13), style.TextColor(pal.Text))
						}
					}
				})
			a.renderUserActions(pal, pane, tab, t, m)
		})
		return
	}

	msgCol := ui.Column().Key(m.ID).Group().Style(style.Width(style.Fill), style.Gap(10))
	msgCol.Children(func() {
		textSig := m.ensureTextSig()
		doneSig := m.ensureDoneSig()
		prose := ui.NewMemo(func() replyProse {
			trackRev(&t.turnRev)
			_ = textSig.Get()
			_ = doneSig.Get()
			before, question, after := resolveMessageQuestions(t, m, displayMessageText(t, m))
			reply := replyProse{before: before, after: after}
			if question != nil {
				reply.questionEnd = question.SourceEnd
			}
			return reply
		})
		groups := ui.NewMemoFunc(func() []activityGroup {
			a.trackChat(&m.activityRev)
			return m.activityGroups(prose.Get(), a.HideHookOutput)
		}, func(a, b []activityGroup) bool {
			return slices.EqualFunc(a, b, func(a, b activityGroup) bool {
				return a.prose == b.prose && a.end == b.end && a.card == b.card && a.question == b.question &&
					a.afterQuestion == b.afterQuestion && slices.Equal(a.items, b.items)
			})
		})

		ui.Show(func() bool { return len(groups.Get()) > 0 }, func() {
			ui.Dynamic(func() {
				_ = a.sig.chatRev.Get()
				_ = doneSig.Get()
				_ = a.sig.locale.Get()
				a.renderWorkStatus(pal, pane, t, m, false, nil)
			})
		}, func() {
			ui.Show(func() bool {
				a.trackChat(&m.activityRev)
				return m.ThinkingLive || m.Reasoning != nil || m.Tools != nil
			}, func() {
				a.renderWorkLog(pal, pane, t, m)
			}, func() {
				// A manual push can belong to a reply without a work log.
				ui.Dynamic(func() {
					_ = a.sig.chatRev.Get()
					_ = a.sig.locale.Get()
					trackRev(&t.turnRev)
					a.renderCIResults(pal, pane, t, m)
				})
			})
		})

		steps := ui.NewMemoFunc(func() []PlanStep {
			a.trackChat(&m.activityRev)
			return m.PlanSteps
		}, slices.Equal[[]PlanStep])
		ui.Dynamic(func() {
			_ = a.sig.chatRev.Get()
			_ = doneSig.Get()
			_ = a.sig.locale.Get()
			if len(steps.Get()) > 0 {
				a.renderPlanCard(pal, pane, m)
			}
		})

		// Keep disclosure controls mounted as more tools join the same group.
		ui.ForStore(groups, func(g activityGroup) string {
			if g.card != nil {
				return "live-question-" + g.card.ID
			}
			if g.question {
				return "timeline-question"
			}
			return "activity-" + g.items[0].ID
		}, func(g *ui.Store[activityGroup]) {
			preceding := ui.NewMemo(func() string { return g.Get().prose })
			ui.Dynamic(func() {
				if text := preceding.Get(); text != "" {
					defer a.bindRenderThread(t)()
					markdown.View(formatMarkdownLinks(text, t.WorktreePath, false), a.markdownLinkOptions(&a.MarkdownOpts, pane, t)).
						Style(style.FontWeight(components.WeightRegular))
				}
			})
			if g.Peek().card != nil {
				ui.Dynamic(func() {
					a.trackChat(&t.turnRev)
					_ = a.sig.locale.Get()
					isLast := len(t.Messages) > 0 && t.Messages[len(t.Messages)-1] == m
					a.renderQuestionCard(pal, pane, tab, t, m, g.Get().card, isLast)
				})
				return
			}
			if g.Peek().question {
				ui.Dynamic(func() {
					a.trackChat(&t.turnRev)
					_ = textSig.Get()
					_ = a.sig.locale.Get()
					defer a.bindRenderThread(t)()
					if _, card, _ := resolveMessageQuestions(t, m, displayMessageText(t, m)); card != nil {
						isLast := len(t.Messages) > 0 && t.Messages[len(t.Messages)-1] == m
						a.renderQuestionCard(pal, pane, tab, t, m, card, isLast)
					}
				})
				return
			}
			ui.Show(func() bool {
				a.trackChat(&m.activityRev)
				return len(m.topLevelTools(g.Get().items)) != 0
			}, func() {
				a.renderActivityGroup(pal, pane, t, m, g, groups)
			})
		})

		// Keep the last Markdown stream mounted as tokens arrive. Once activity
		// follows a paragraph, the corresponding group renders it as finished prose.
		tail := ui.NewMemo(func() string {
			_ = a.sig.chatRev.Get()
			reply := prose.Get()
			text := reply.before
			if entries := groups.Get(); len(entries) > 0 {
				last := entries[len(entries)-1]
				if last.afterQuestion {
					return reply.after[min(len(reply.after), last.end):]
				}
				text = text[min(len(text), last.end):]
			}
			return m.withoutQuestionEcho(text, len(m.Text))
		})
		body := markdown.Stream(func() string {
			return m.formatDisplayMarkdown(tail.Get(), t.WorktreePath, !doneSig.Get())
		}, doneSig, a.markdownLinkOptions(&a.MarkdownOpts, pane, t))
		body.Style(style.FontWeight(components.WeightRegular)).Hidden(func() bool { return strings.TrimSpace(tail.Get()) == "" })

		inlineQuestion := ui.NewMemo(func() bool {
			entries := groups.Get()
			return len(entries) > 0 && entries[len(entries)-1].afterQuestion
		})
		ui.Dynamic(func() {
			a.trackChat(&t.turnRev)
			_ = a.sig.locale.Get()
			// During streaming, keep approvals and PR links mounted while the
			// prose and any linked images continue to grow.
			if doneSig.Get() || m.Questions != nil {
				_ = textSig.Get()
			}
			defer a.bindRenderThread(t)()

			displayText := displayMessageText(t, m)
			_, qCard, afterText := resolveMessageQuestions(t, m, displayText)
			isLast := len(t.Messages) > 0 && t.Messages[len(t.Messages)-1] == m
			questionInline := inlineQuestion.Get()
			if qCard != nil && !questionInline {
				a.renderQuestionCard(pal, pane, tab, t, m, qCard, isLast)
			}

			if afterText != "" && !questionInline {
				wt := ""
				if t != nil {
					wt = t.WorktreePath
				}
				markdown.View(formatMarkdownLinks(afterText, wt, false), a.markdownLinkOptions(&a.MarkdownOpts, pane, t)).Style(style.FontWeight(components.WeightRegular))
			}
			ui.Dynamic(func() {
				_ = textSig.Get()
				a.renderMessageImageGallery(pal, t, m, displayMessageText(t, m))
			})

			pending := m.pendingApproval()
			for _, ap := range m.Approvals {
				if ap.State == ApprovalPending && ap != pending {
					continue
				}
				tool := approvalTool(m, ap)
				if tool != nil && (ap.State == ApprovalApproved && tool.Approval == "approved" ||
					ap.State == ApprovalDenied && tool.Approval == "denied") {
					continue
				}
				a.renderApprovalCard(pal, pane, t, m, ap)
			}

			hasText := strings.TrimSpace(displayText) != "" || qCard != nil || len(m.LiveQuestions) > 0
			if !m.ThinkingLive && hasText {
				canRetry := tab.edit == nil && isLast && t.Status != StatusRunning && lastUserPrompt(t) != ""
				actions := ui.Row().Key("msg-act-"+m.ID).Style(
					style.Gap(4),
					style.Align(style.Center),
					style.Opacity(0.48),
					style.GroupHover(style.Opacity(1)),
					style.Hover(style.Opacity(1)),
					components.HoverTransition,
				)
				// The stream can keep revealing wrapped lines after the agent has finished.
				actions.Hidden(func() bool { return !body.Revealed().Get() })
				actions.Children(func() {
					copyKey := "msg-copy-" + m.ID
					msgCopied := a.isCopied(copyKey)
					copyAttrs := []style.Attr{
						style.Padding(3, 7),
						style.Radius(7),
						style.Gap(5),
						style.Align(style.Center),
						style.Cursor(style.CursorPointer),
						components.HoverTransition,
						components.PressScale(0.96),
					}
					if msgCopied {
						copyAttrs = append(copyAttrs, style.Background(pal.SuccessBg))
					} else {
						copyAttrs = append(copyAttrs, style.Hover(style.Background(pal.SurfaceHover)))
					}
					copyBtn := ui.ButtonBase().Key("copy-msg-" + m.ID).
						Style(copyAttrs...).
						Label(a.t("chat.copyResponse"))
					copyBtn.Children(func() {
						ic := icons.copyIcon
						fg := pal.TextMuted
						lbl := a.t("chat.copyResponse")
						if msgCopied {
							ic = icons.check
							fg = pal.Success
							lbl = a.t("common.copied")
						}
						ui.Icon(ic).Style(style.FontSize(11), style.TextColor(fg)).ContentTransition(ui.ContentTransition{})
						ui.Text(lbl).Style(style.FontSize(11), style.TextColor(fg), style.SingleLine(true))
					})
					copyBtn.OnClick(func() {
						c.WriteClipboard(displayText)
						a.markCopied(copyKey)
					})

					if canRetry {
						retryBtn := ui.ButtonBase().Key("retry-msg-"+m.ID).
							Style(
								style.Padding(3, 7),
								style.Radius(7),
								style.Gap(5),
								style.Align(style.Center),
								style.Cursor(style.CursorPointer),
								style.Hover(style.Background(pal.SurfaceHover)),
								components.HoverTransition,
								components.PressScale(0.96),
							).
							Label(a.t("chat.retryResponse"))
						retryBtn.Children(func() {
							ui.Icon(icons.refresh).Style(style.FontSize(11), style.TextColor(pal.TextMuted))
							ui.Text(a.t("chat.retryResponse")).Style(style.FontSize(11), style.TextColor(pal.TextMuted), style.SingleLine(true))
						})
						retryBtn.OnClick(func() {
							a.retryLastPrompt(pane, tab, t)
						})
					}

					if src := a.threadByID(t.HandoffSource); src != nil && !m.ThinkingLive {
						components.GhostButton(pal, a.tf("handoff.back", map[string]any{"agent": providerDisplayName(src.Provider)}), icons.arrowRight, pal.TextSecondary, false).Key("carry-" + pane.ID + "-" + tab.ID + "-" + m.ID).OnClick(func() { a.returnHandoff(pane, t, displayText) })
					}
					a.renderUsage(pal, m.Usage)
				})
			}
			if !m.ThinkingLive && !hasText {
				a.renderUsage(pal, m.Usage)
			}

			ui.Dynamic(func() {
				trackRev(&t.filesRev)
				if m.InlineDiff == nil {
					return
				}
				_ = a.sig.diffRev.Get()
				if files := inlineDiffFiles(t, m.InlineDiff); len(files) > 0 {
					a.renderChangedFilesCard(pal, pane, t, m, m.InlineDiff, files)
				}
			})

			ui.DynamicOn(func() *PRBadge {
				a.trackChat(&m.activityRev)
				return m.CreatedPR
			}, func(pr *PRBadge) {
				a.renderCreatedPRRow(pal, pr)
			})

			if tab.edit == nil && isLast && !m.ThinkingLive && len(m.Suggestions) > 0 && t != nil && t.Status != StatusRunning {
				a.renderPromptSuggestions(pal, pane, tab, t, m)
			}
		})
	})
}

func (a *App) renderPromptSuggestions(pal components.Palette, pane *ChatPane, tab *ChatTab, t *Thread, m *Message) {
	ui.Row().Key("sug-"+pane.ID+"-"+m.ID).Style(style.Width(style.Fill), style.Gap(6), style.Wrap(true), style.Padding(4, 0, 0, 0)).Children(func() {
		for idx, raw := range m.Suggestions {
			sug := strings.TrimSpace(raw)
			if sug == "" {
				continue
			}
			btn := ui.ButtonBase().Key(fmt.Sprintf("sug-btn-%s-%s-%d", pane.ID, m.ID, idx)).
				Label(sug).
				Style(
					style.Padding(5, 11),
					style.Radius(components.RadiusPill),
					style.Background(pal.Surface),
					style.BorderWidth(1),
					style.BorderColor(pal.Border),
					style.Gap(5),
					style.Align(style.Center),
					style.Cursor(style.CursorPointer),
					style.Hover(style.Background(pal.SurfaceHover), style.BorderColor(pal.BorderStrong)),
					components.HoverTransition,
					components.PressScale(0.98),
				).
				OnClick(func() {
					a.focusPane(pane)
					if tab != nil {
						tab.ComposerInput = sug
						a.sendMessageInTab(pane, tab)
						a.Sync()
					}
				})
			btn.Children(func() {
				ui.Icon(icons.sparkles).Style(style.FontSize(11), style.TextColor(pal.TextMuted), style.NoShrink(true))
				ui.Text(truncateRunes(sug, 64)).Style(style.FontSize(12), style.TextColor(pal.TextSecondary), style.SingleLine(true))
			})
		}
	})
}

func displayMessageText(t *Thread, m *Message) string {
	if m == nil || m.IsUser || m.Text == "" {
		return ""
	}
	if t != nil && t.Provider == ProviderCodex && strings.Contains(m.Text, "::") {
		clean, _ := agent.ExtractCodexDirectives(m.Text)
		return clean
	}
	return m.Text
}

func lastUserPrompt(t *Thread) string {
	if t == nil {
		return ""
	}
	for i := len(t.Messages) - 1; i >= 0; i-- {
		if t.Messages[i].IsUser && strings.TrimSpace(t.Messages[i].Text) != "" {
			return strings.TrimSpace(t.Messages[i].Text)
		}
	}
	return ""
}

func (a *App) retryLastPrompt(pane *ChatPane, tab *ChatTab, t *Thread) {
	prompt := lastUserPrompt(t)
	if prompt == "" || t == nil {
		return
	}
	a.focusPane(pane)
	if last := t.Messages[len(t.Messages)-1]; last.handoff != nil && t.SessionID == "" && last.outcome == agent.TurnFailed && tab.pendingSwitch == nil {
		if busy, _ := threadActiveRun(t); !busy && a.checkAgentCLI(t.Provider) {
			for i := len(t.Messages) - 2; i >= 0; i-- {
				user := t.Messages[i]
				if user.IsUser {
					a.dispatchQueuedMessage(tab, t, QueuedMessage{Text: user.Text, Attachments: user.Attachments, handoff: last.handoff})
					break
				}
			}
			a.Sync()
		}
		return
	}
	tab.ComposerInput = prompt
	a.sendMessageInTab(pane, tab)
	a.Sync()
}

func isCommandTool(item *ToolCallItem) bool {
	if item == nil {
		return false
	}
	if item.Action == agent.ToolActionCommand || item.Kind == "command" || item.ExitCode != nil || strings.TrimSpace(item.command) != "" {
		return true
	}
	return resolveToolSemantic(item).Action == agent.ToolActionCommand
}

func countRealTools(g *ToolCallGroup) int {
	if g == nil {
		return 0
	}
	n := 0
	for _, it := range g.Items {
		if it.Kind != "reasoning" && it.Kind != "status" {
			n++
		}
	}
	return n
}

func (a *App) localizedToolGroupLabel(g *ToolCallGroup) string {
	n := countRealTools(g)
	for _, item := range g.Items {
		if item.Kind == "status" && item.Running && hookName(item) == "" {
			return item.Label
		}
	}
	if n == 0 {
		return a.t("chat.workActivity")
	}
	var running, failed, interrupted int
	var otherCount, readCount, searchCount, editCount, cmdCount int
	var workers int
	for _, it := range g.Items {
		if it.Kind == "reasoning" || it.Kind == "status" {
			continue
		}
		switch {
		case it.Running:
			running++
		case it.Meta == "stopped":
			interrupted++
		case it.Failed:
			failed++
		}
		sem := resolveToolSemantic(it)
		switch {
		case it.Kind == "subagent" || sem.Action == agent.ToolActionSubagent:
			workers++
		case sem.Action == agent.ToolActionCommand || isCommandTool(it):
			cmdCount++
		case sem.Action == agent.ToolActionEdit || sem.Action == agent.ToolActionWrite || sem.Action == agent.ToolActionDelete || it.Kind == "edit":
			editCount++
		case sem.Action == agent.ToolActionRead:
			readCount++
		case sem.Action == agent.ToolActionSearch || sem.Action == agent.ToolActionFind || sem.Action == agent.ToolActionWebSearch:
			searchCount++
		default:
			otherCount++
		}
	}
	var parts []string
	if workers > 0 {
		parts = append(parts, a.tf("chat.workerCount", map[string]any{"count": workers}))
	}
	if otherCount == 1 {
		parts = append(parts, a.t("chat.summaryUsedToolOne"))
	} else if otherCount > 1 {
		parts = append(parts, a.tf("chat.summaryUsedTools", map[string]any{"count": otherCount}))
	}
	if readCount == 1 {
		parts = append(parts, a.t("chat.summaryReadFileOne"))
	} else if readCount > 1 {
		parts = append(parts, a.tf("chat.summaryReadFiles", map[string]any{"count": readCount}))
	}
	if searchCount == 1 {
		parts = append(parts, a.t("chat.summarySearchedOne"))
	} else if searchCount > 1 {
		parts = append(parts, a.tf("chat.summarySearched", map[string]any{"count": searchCount}))
	}
	if editCount == 1 {
		parts = append(parts, a.t("chat.summaryEditedFileOne"))
	} else if editCount > 1 {
		parts = append(parts, a.tf("chat.summaryEditedFiles", map[string]any{"count": editCount}))
	}
	if cmdCount == 1 {
		parts = append(parts, a.t("chat.summaryRanCmdOne"))
	} else if cmdCount > 1 {
		parts = append(parts, a.tf("chat.summaryRanCmds", map[string]any{"count": cmdCount}))
	}
	if running > 0 {
		if running == 1 {
			parts = []string{a.t("chat.usingToolOne")}
		} else {
			parts = []string{a.tf("chat.usingTools", map[string]any{"count": running})}
		}
	}
	if failed > 0 {
		parts = append(parts, a.tf("chat.failedCount", map[string]any{"count": failed}))
	}
	if interrupted > 0 {
		parts = append(parts, a.tf("chat.interruptedCount", map[string]any{"count": interrupted}))
	}
	if len(parts) > 0 {
		return capitalizeLeadingASCII(strings.Join(parts, a.t("chat.summarySep")))
	}
	if n == 1 {
		return a.t("chat.usedToolOne")
	}
	return a.tf("chat.usedTools", map[string]any{"count": n})
}

func (a *App) localizedToolMeta(meta string) string {
	switch meta {
	case "running":
		return a.t("chat.toolRunning")
	case "done":
		return a.t("chat.toolDone")
	case "stopped":
		return a.t("chat.toolStopped")
	case "denied":
		return a.t("chat.denyStatus")
	default:
		return meta
	}
}

func (a *App) activeWorkPreview(g *ToolCallGroup) string {
	if g == nil || len(g.Items) == 0 {
		return ""
	}
	// Prefer the most recently started still-running tool/command; otherwise fall
	// back to the latest completed tool/command while the turn is still working.
	var latest string
	for i := len(g.Items) - 1; i >= 0; i-- {
		it := g.Items[i]
		if it.Kind == "reasoning" {
			continue
		}
		lbl := strings.TrimSpace(a.resolveToolDisplay(it).AccessibleLabel)
		if lbl == "" {
			continue
		}
		if it.Running {
			return lbl
		}
		if latest == "" {
			latest = lbl
		}
	}
	return latest
}

func (a *App) workDurationFor(m *Message) string {
	if strings.TrimSpace(m.WorkDuration) != "" {
		return strings.TrimSpace(m.WorkDuration)
	}
	if m.Reasoning != nil && strings.TrimSpace(m.Reasoning.Duration) != "" {
		return strings.TrimSpace(m.Reasoning.Duration)
	}
	return "1s"
}

// Keep the clicked header under the pointer when details expand. Only a user
// disclosure should interrupt following, even if several updates share a frame.
func (a *App) markChatDisclosure(pane *ChatPane) {
	if pane.chatList != nil {
		pane.chatList.HoldPlace()
	}
	a.markChat()
}

// renderWorkLog renders the Orca-style collapsible turn work-log:
// Level 0: "Worked for Xs ⌄" + full-width subtle hairline.
// Level 1: "🔧 Used X tools, edited Y files, ran Z commands ⌄"
// Level 2: Single vertical left guide rail containing interleaved "🧠 Reasoning"
// prose (inline Markdown) and tool/command items (scrollable monospace cards).
func (a *App) renderWorkLog(pal components.Palette, pane *ChatPane, t *Thread, m *Message) {
	items := func() []*ToolCallItem {
		if m.Tools == nil {
			return nil
		}
		return a.visibleToolItems(m.Tools.Items)
	}
	hasTools := ui.NewMemo(func() bool {
		a.trackChat(&m.activityRev)
		return slices.ContainsFunc(items(), func(item *ToolCallItem) bool { return item.Kind != "reasoning" })
	})
	hasInterleavedReasoning := ui.NewMemo(func() bool {
		a.trackChat(&m.activityRev)
		return slices.ContainsFunc(items(), func(item *ToolCallItem) bool { return item.Kind == "reasoning" })
	})
	legacyReasoning := func() *ReasoningBlock {
		if hasInterleavedReasoning.Get() {
			return nil
		}
		return m.Reasoning
	}
	expanded := ui.NewMemo(func() bool {
		a.trackChat(&m.activityRev)
		return (m.ThinkingLive && !m.WorkLiveCollapsed) || (!m.ThinkingLive && m.WorkOpen)
	})
	canToggle := ui.NewMemo(func() bool {
		a.trackChat(&m.activityRev)
		return len(items()) > 0 || (m.Reasoning != nil && len(m.Reasoning.Steps) > 0)
	})

	ui.Column().Key("work-"+m.ID).Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
		ui.Dynamic(func() {
			_ = a.sig.chatRev.Get()
			_ = m.ensureDoneSig().Get()
			_ = a.sig.locale.Get()
			var toggle func()
			if canToggle.Get() {
				toggle = func() {
					if m.ThinkingLive {
						m.WorkLiveCollapsed = !m.WorkLiveCollapsed
					} else {
						m.WorkOpen = !m.WorkOpen
						if m.WorkOpen {
							switch {
							case hasTools.Peek():
								m.Tools.Open = true
							case hasInterleavedReasoning.Peek():
								for _, item := range items() {
									if item.Kind == "reasoning" {
										item.Open = true
									}
								}
							case m.Reasoning != nil:
								m.Reasoning.Open = true
							}
						}
					}
					a.markChatDisclosure(pane)
				}
			}
			a.renderWorkStatus(pal, pane, t, m, expanded.Get(), toggle)
		})

		ui.Show(expanded, func() {
			ui.Show(hasTools, func() {
				a.renderToolGroup(pal, pane, t, m, m.Tools.ID, func() ToolCallGroup {
					g := *m.Tools
					g.Items = a.visibleToolItems(g.Items)
					return g
				}, func() { m.Tools.Open = !m.Tools.Open }, legacyReasoning, func() bool { return m.ThinkingLive })
			}, func() {
				ui.Show(func() bool {
					a.trackChat(&m.activityRev)
					return hasInterleavedReasoning.Get() || (m.Reasoning != nil && len(m.Reasoning.Steps) > 0)
				}, func() {
					ui.Column().
						Style(style.Width(style.Fill), style.Margin(0, 0, 2, 6), style.Padding(1, 0, 1, 12), style.BorderColor(pal.BorderSubtle), style.Gap(4), style.BorderWidth(0, 0, 0, 1)).
						Children(func() {
							a.renderLegacyReasoning(pal, pane, t, m, legacyReasoning)
							a.renderToolRail(pal, pane, t, m, items)
						})
				})
			})
		})
	})
}

func (a *App) renderWorkStatus(pal components.Palette, pane *ChatPane, t *Thread, m *Message, expanded bool, toggle func()) {
	ui.Row().Style(
		style.Width(style.Fill), style.Padding(0, 0, 6, 0),
		style.BorderColor(pal.BorderSubtle), style.Align(style.Center), style.BorderWidth(0, 0, 1, 0),
	).Children(func() {
		label := a.t("chat.working")
		trackRev(&t.turnRev)
		if m.activityComplete && m.ThinkingLive && len(t.tasks) > 0 {
			label = a.t("chat.replyComplete")
		}
		if !m.ThinkingLive {
			label = a.tf("chat.workedFor", map[string]any{"duration": a.workDurationFor(m)})
		}
		content := func() {
			if m.ThinkingLive {
				components.TextShimmer(pal, label, false, 12, 400)
			} else {
				ui.Text(label).Style(style.FontSize(12), style.TextColor(pal.TextMuted), style.SingleLine(true), style.MinWidth(0))
			}
			if toggle != nil {
				components.AnimatedChevron(icons.chevronR, expanded, 11, pal.TextMuted)
			}
		}
		if toggle == nil {
			ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Padding(3, 6, 3, 2)).Children(content)
		} else {
			button := ui.ButtonBase().Key("work-hdr-"+m.ID).Style(
				style.Grow(1), style.MinWidth(0), style.Justify(style.Start), style.Padding(3, 6, 3, 2),
				style.Radius(6), style.Gap(6), style.Align(style.Center), style.Cursor(style.CursorPointer),
				style.Hover(style.Background(pal.SurfaceHover)), components.HoverTransition,
			).Label(label)
			button.Children(content)
			button.OnClick(toggle)
		}
		if !m.ThinkingLive {
			ui.Dynamic(func() {
				trackRev(&t.turnRev)
				a.renderCIResults(pal, pane, t, m)
			})
		}
	})
}

func (a *App) renderToolGroup(pal components.Palette, pane *ChatPane, t *Thread, m *Message, id string, group func() ToolCallGroup, toggle func(), legacyReasoning func() *ReasoningBlock, livePreview func() bool) {
	groupLabel := ui.NewMemo(func() string {
		a.trackChat(&m.activityRev)
		_ = a.sig.locale.Get()
		g := group()
		g.Items = m.topLevelTools(g.Items)
		return a.localizedToolGroupLabel(&g)
	})
	preview := ui.NewMemo(func() string {
		a.trackChat(&m.activityRev)
		_ = a.sig.locale.Get()
		if !livePreview() {
			return ""
		}
		defer a.bindRenderThread(t)()
		g := group()
		g.Items = m.topLevelTools(g.Items)
		return a.activeWorkPreview(&g)
	})
	open := ui.NewMemo(func() bool {
		a.trackChat(&m.activityRev)
		return group().Open
	})
	ui.Column().Key(id).Style(style.Width(style.Fill), style.Gap(3)).Children(func() {
		hdr := ui.ButtonBase().Key("group-hdr-"+id).
			Style(
				style.Width(style.Fill),
				style.Justify(style.Start),
				style.Padding(3, 8, 3, 2),
				style.Radius(7),
				style.Gap(8),
				style.Align(style.Center),
				style.Cursor(style.CursorPointer),
				style.Hover(style.Background(pal.SurfaceHover)),
				components.HoverTransition,
			).
			Label(groupLabel)
		hdr.Children(func() {
			ui.Row().Style(style.Gap(6), style.Align(style.Center), style.MinWidth(0)).Children(func() {
				ui.Icon(icons.wrench).Style(style.FontSize(13), style.TextColor(pal.TextMuted), style.NoShrink(true))
				ui.Text(groupLabel).Style(style.FontSize(12), style.TextColor(pal.TextMuted), style.SingleLine(true), style.MinWidth(0))
				components.AnimatedChevron(icons.chevronR, open, 11, pal.TextMuted)
			})
			ui.Show(func() bool { return preview.Get() != "" }, func() {
				components.TextShimmer(pal, preview, true, 11.5, 400).Style(style.Grow(1), style.MinWidth(0))
			})
		})
		hdr.OnClick(func() {
			toggle()
			a.markChatDisclosure(pane)
		})

		// Mount the animated rail only on disclosure changes. Output and membership
		// update inside it so streaming tools cannot replay its entrance.
		ui.Show(open, func() {
			ui.Column().Key("rail-"+id).
				Style(
					style.Width(style.Fill), style.Margin(2, 0, 2, 6), style.Padding(1, 0, 1, 12),
					style.BorderColor(pal.BorderSubtle), style.Gap(2), style.BorderWidth(0, 0, 0, 1),
					components.DisclosureTransition,
				).
				Children(func() {
					if legacyReasoning != nil {
						a.renderLegacyReasoning(pal, pane, t, m, legacyReasoning)
					}
					a.renderToolRail(pal, pane, t, m, func() []*ToolCallItem { return group().Items })
				})
		})
	})
}

func hookName(item *ToolCallItem) string {
	if item.Kind != "status" {
		return ""
	}
	if item.HookName != "" {
		return item.HookName
	}
	// Older Codex records carry the hook name only in their display label.
	if strings.HasPrefix(item.ID, agent.CodexHookToolIDPrefix) {
		name, _, _ := strings.Cut(item.Label, " · ")
		return name
	}
	return ""
}

// visibleToolItems drops hook run rows from a render-time view of items when
// the user hides hook output. The rows stay in the model so toggling the
// setting back restores them without reloading the thread.
func (a *App) visibleToolItems(items []*ToolCallItem) []*ToolCallItem {
	if !a.HideHookOutput {
		return items
	}
	return slices.DeleteFunc(slices.Clone(items), func(item *ToolCallItem) bool {
		return hookName(item) != ""
	})
}

func (a *App) renderToolRail(pal components.Palette, pane *ChatPane, t *Thread, m *Message, items func() []*ToolCallItem) {
	list := ui.NewMemoFunc(func() [][]*ToolCallItem {
		a.trackChat(&m.activityRev)
		// Group at render time so streamed completions can still address each invocation by ID.
		all := m.topLevelTools(items())
		rows := make([][]*ToolCallItem, 0, len(all))
		for i := 0; i < len(all); {
			name := hookName(all[i])
			end := i + 1
			for name != "" && end < len(all) && hookName(all[end]) == name {
				end++
			}
			rows = append(rows, all[i:end])
			i = end
		}
		return rows
	}, func(a, b [][]*ToolCallItem) bool {
		return slices.EqualFunc(a, b, slices.Equal[[]*ToolCallItem])
	})
	ui.ForStore(list, func(row []*ToolCallItem) string { return row[0].ID }, func(row *ui.Store[[]*ToolCallItem]) {
		item := row.Peek()[0]
		ui.Show(func() bool { return len(row.Get()) > 1 }, func() {
			a.renderHookGroup(pal, pane, t, m, row)
		}, func() {
			ui.Show(func() bool {
				a.trackChat(&m.activityRev)
				return item.Kind == "reasoning"
			}, func() {
				a.renderReasoningTextRow(pal, pane, t, m, item.ID, func() string { return item.Detail }, func() bool { return item.Open }, func() { item.Open = !item.Open })
			}, func() {
				a.renderToolRailItem(pal, pane, t, m, item, false)
			})
		})
	})
}

func (a *App) renderLegacyReasoning(pal components.Palette, pane *ChatPane, t *Thread, m *Message, reasoning func() *ReasoningBlock) {
	ui.DynamicOn(func() *ReasoningBlock {
		a.trackChat(&m.activityRev)
		return reasoning()
	}, func(r *ReasoningBlock) {
		if r != nil {
			a.renderReasoningTextRow(pal, pane, t, m, r.ID, func() string { return strings.Join(r.Steps, "\n\n") }, func() bool { return r.Open }, func() { r.Open = !r.Open })
		}
	})
}

// renderReasoningTextRow renders an expandable heading and its Markdown.
func (a *App) renderReasoningTextRow(pal components.Palette, pane *ChatPane, t *Thread, m *Message, key string, text func() string, open func() bool, toggle func()) {
	label := ui.NewMemo(func() string {
		_ = a.sig.locale.Get()
		return a.t("chat.reasoning")
	})
	body := ui.NewMemo(func() string {
		a.trackChat(&m.activityRev)
		return strings.TrimSpace(text())
	})
	hasBody := ui.NewMemo(func() bool { return body.Get() != "" })
	expanded := ui.NewMemo(func() bool {
		a.trackChat(&m.activityRev)
		return hasBody.Get() && open()
	})

	ui.Column().Key(key).Style(style.Width(style.Fill), style.Gap(2)).Children(func() {
		row := ui.ButtonBase().Style(
			style.Width(style.Fill),
			style.Justify(style.Start),
			style.Padding(4, 8),
			style.Radius(7),
			style.Gap(6),
			style.Align(style.Center),
			style.Cursor(style.CursorPointer),
			components.HoverTransition,
			style.Dynamic(func() style.Attr {
				if hasBody.Get() {
					return style.Hover(style.Background(pal.SurfaceHover))
				}
				return style.Attr{}
			}),
		).Label(label)
		row.Children(func() {
			ui.Icon(icons.brain).Style(style.FontSize(12), style.TextColor(pal.TextMuted), style.NoShrink(true))
			ui.Text(label).Style(style.FontSize(12), style.TextColor(pal.TextMuted), style.SingleLine(true))
			ui.Show(hasBody, func() { components.AnimatedChevron(icons.chevronR, expanded, 11, pal.TextMuted) })
		})
		row.OnClick(func() {
			if hasBody.Peek() {
				toggle()
				a.markChatDisclosure(pane)
			}
		})

		ui.Show(expanded, func() {
			ui.Box().Key("rs-body-"+key).Style(style.Padding(2, 8, 8, 22), style.Width(style.Fill), components.DisclosureTransition).Children(func() {
				ui.Dynamic(func() {
					defer a.bindRenderThread(t)()
					markdown.View(formatMarkdownLinks(body.Get(), t.WorktreePath, false), a.markdownLinkOptions(&a.ReasoningMDOpts, pane, t))
				})
			})
		})
	})
}

func (a *App) renderHookGroup(pal components.Palette, pane *ChatPane, t *Thread, m *Message, runs *ui.Store[[]*ToolCallItem]) {
	first := runs.Peek()[0]
	open := ui.NewMemo(func() bool {
		a.trackChat(&m.activityRev)
		return first.hookGroupOpen
	})
	type hookSummary struct {
		name, count, failureText string
		running, denied, stopped bool
	}
	summary := ui.NewMemo(func() hookSummary {
		a.trackChat(&m.activityRev)
		_ = a.sig.locale.Get()
		items := runs.Get()
		info := hookSummary{name: hookName(first), count: a.tf("chat.hookRunCount", map[string]any{"count": len(items)})}
		var failures int
		for _, run := range items {
			if run.Failed {
				failures++
			}
			info.running = info.running || run.Running
			info.denied = info.denied || run.Meta == "denied"
			info.stopped = info.stopped || run.Meta == "stopped"
		}
		if failures > 0 {
			info.failureText = a.tf("chat.hookFailures", map[string]any{"count": failures})
		}
		return info
	})
	ui.Column().Key("hook-group-"+first.ID).Style(style.Width(style.Fill), style.Gap(2)).Children(func() {
		ui.DynamicOn(summary.Get, func(info hookSummary) {
			row := ui.ButtonBase().
				Style(style.Width(style.Fill), style.Padding(4, 8), style.Radius(7), style.Gap(7), style.Align(style.Center),
					style.Cursor(style.CursorPointer), style.Hover(style.Background(pal.SurfaceHover)), components.HoverTransition).
				Label(info.name + " " + info.count).Description(info.failureText).Expanded(open).Busy(info.running)
			row.Children(func() {
				ui.Icon(toolIconFor("status", "")).Style(style.FontSize(12), style.TextColor(pal.TextMuted), style.NoShrink(true))
				ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Grow(1), style.MinWidth(0)).Children(func() {
					ui.Text(info.name).Style(style.FontSize(12), style.TextColor(pal.TextSecondary), style.SingleLine(true), style.MinWidth(0))
					ui.Text(info.count).Style(style.FontSize(11), style.FontFeatures(components.TabularNums), style.TextColor(pal.TextMuted), style.SingleLine(true), style.NoShrink(true))
				})
				if info.failureText != "" {
					ui.Text(info.failureText).Style(style.FontSize(11), style.FontWeight(components.WeightMedium), style.TextColor(pal.Danger), style.SingleLine(true), style.NoShrink(true))
				}
				if info.denied {
					ui.Text(a.t("chat.denyStatus")).Style(style.FontSize(11), style.TextColor(pal.TextMuted), style.SingleLine(true), style.NoShrink(true))
				}
				if info.stopped {
					ui.Text(a.t("chat.toolStopped")).Style(style.FontSize(11), style.TextColor(pal.TextMuted), style.SingleLine(true), style.NoShrink(true))
				}
				if info.running {
					ui.Spinner().Style(style.FontSize(11), style.TextColor(pal.TextMuted), style.NoShrink(true))
				}
				components.AnimatedChevron(icons.chevronR, open, 11, pal.TextMuted)
			})
			row.OnClick(func() {
				first.hookGroupOpen = !first.hookGroupOpen
				a.markChatDisclosure(pane)
			})
		})
		ui.Show(open, func() {
			ui.Column().Style(style.AlignSelf(style.Stretch), style.Margin(0, 0, 2, 13), style.Padding(0, 0, 0, 8),
				style.BorderColor(pal.BorderSubtle), style.BorderWidth(0, 0, 0, 1), style.Gap(2), components.DisclosureTransition).
				Children(func() {
					ui.For(runs.Get, func(run *ToolCallItem) string { return run.ID }, func(run *ToolCallItem) {
						a.renderToolRailItem(pal, pane, t, m, run, true)
					})
				})
		})
	})
}

func (a *App) renderToolRailItem(pal components.Palette, pane *ChatPane, t *Thread, m *Message, item *ToolCallItem, hookSource bool) {
	display := ui.NewMemo(func() resolvedToolDisplay {
		a.trackChat(&m.activityRev)
		_ = a.sig.locale.Get()
		defer a.bindRenderThread(t)()
		disp := a.resolveToolDisplay(item)
		if hookSource {
			source := agent.RelativizeToolTarget(item.Target, expandHome(a.renderingWorktreePath), userHomeDir())
			if source == "" && strings.HasPrefix(item.ID, agent.CodexHookToolIDPrefix) {
				// Codex labels may carry a source even when its path is unavailable.
				_, source, _ = strings.Cut(item.Label, " · ")
			}
			if source != "" {
				disp.Target, disp.AccessibleLabel = source, source
				disp.TargetMono = item.Target != ""
			}
		}
		return disp
	})
	showFull := ui.NewSignal(false)
	detail := ui.NewMemo(func() string {
		a.trackChat(&m.activityRev)
		if showFull.Get() && item.fullOutput != "" {
			return item.fullOutput
		}
		return display.Get().ExpandedDetail
	})
	// A command can stream many chunks between press and release. Only
	// rebuild the button when its visible header or available actions change.
	type toolHeader struct {
		display         resolvedToolDisplay
		parentID, meta  string
		running, failed bool
		exitCode        *int
	}
	header := ui.NewMemoFunc(func() toolHeader {
		a.trackChat(&m.activityRev)
		disp := display.Get()
		disp.ExpandedDetail = ""
		return toolHeader{disp, item.ParentID, item.Meta, item.Running, item.Failed, item.ExitCode}
	}, func(x, y toolHeader) bool {
		// Resolving a file path allocates a new reference even for the same file.
		if a, b := x.display.FileRef, y.display.FileRef; a != nil && b != nil && *a == *b {
			x.display.FileRef = b
		}
		return x == y
	})
	hasDetail := ui.NewMemo(func() bool {
		a.trackChat(&m.activityRev)
		return detail.Get() != "" || len(item.Images) > 0 || len(m.workerTools(item)) > 0
	})
	open := ui.NewMemo(func() bool {
		a.trackChat(&m.activityRev)
		return item.Open
	})

	ui.Column().Key(item.ID).Style(style.Width(style.Fill), style.Gap(3)).Children(func() {
		ui.Dynamic(func() {
			_ = a.sig.chatRev.Get()
			_ = a.sig.locale.Get()
			defer a.bindRenderThread(t)()
			a.renderToolRailHeader(pal, pane, t, m, item, header.Get().display, hasDetail.Get(), open)
		})
		ui.Show(func() bool { return open.Get() && hasDetail.Get() }, func() {
			if item.ParentID == "" {
				children := ui.NewMemoFunc(func() []*ToolCallItem {
					a.trackChat(&m.activityRev)
					return m.workerTools(item)
				}, slices.Equal[[]*ToolCallItem])
				ui.ForStore(children, func(child *ToolCallItem) string { return child.ID }, func(child *ui.Store[*ToolCallItem]) {
					a.renderToolRailItem(pal, pane, t, m, child.Peek(), false)
				})
			}
			sduiEntry := ui.NewMemo(func() *toolRenderEntry {
				_ = a.sig.chatRev.Get()
				det := detail.Get()
				if det == "" {
					return nil
				}
				entry := a.ensureToolRenderEntry(pane, t, item, det)
				if entry == nil || !entry.ready.Get() || !entry.handled || entry.vs == nil || entry.vs.Root.Get() == nil {
					return nil
				}
				return entry
			})
			sduiActive := ui.NewMemo(func() bool {
				entry := sduiEntry.Get()
				return entry != nil && !entry.rawMode.Get()
			})
			ui.Box().Key("tool-card-"+item.ID).Style(style.Padding(4, 8, 8, 22), style.Width(style.Fill), components.DisclosureTransition).Children(func() {
				ui.Column().
					Style(style.Width(style.Fill), style.Radius(10), style.Background(pal.Stage), style.BorderWidth(1), style.BorderColor(pal.BorderSubtle), style.Overflow(style.Clip)).
					Children(func() {
						ui.Dynamic(func() {
							a.trackChat(&m.activityRev)
							if item.fullOutput == "" {
								return
							}
							label := a.t("chat.fullOutput")
							if showFull.Get() {
								label = a.t("chat.previewOutput")
							}
							components.GhostButton(pal, label, nil, pal.TextSecondary, false).Key("output-" + pane.ID + "-" + item.ID).
								OnClick(func() { showFull.Set(!showFull.Peek()) })
						})
						ui.Show(func() bool { return sduiEntry.Get() != nil }, func() {
							ui.Dynamic(func() {
								_ = a.sig.locale.Get()
								a.renderPluginToolOutputHeader(pal, pane, item, sduiEntry.Get())
							})
						})
						ui.Show(sduiActive, func() {
							ui.ScrollView().Key("tool-out-sdui-"+item.ID).
								Style(style.MaxHeight(360), style.Width(style.Fill), style.Padding(10, 12)).
								Children(func() {
									ui.Dynamic(func() {
										_ = a.sig.chatRev.Get()
										_ = a.sig.locale.Get()
										a.renderPluginToolOutputBody(pal, pane, item, sduiEntry.Get())
									})
								})
						}, func() {
							ui.ScrollView().Key("tool-out-"+item.ID).
								Style(style.MaxHeight(220), style.Width(style.Fill), style.Padding(10, 12)).
								Children(func() {
									ui.Show(func() bool { return detail.Get() != "" }, func() {
										ui.Text(detail).
											Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.LineHeight(1.45), style.TextColor(pal.TextSecondary)).
											Selectable()
									})
									ui.Show(func() bool {
										a.trackChat(&m.activityRev)
										return len(item.Images) > 0
									}, func() {
										ui.Dynamic(func() {
											a.trackChat(&m.activityRev)
											a.renderToolImages(pal, item.Images)
										})
									})
								})
						})
					})
			})
		})
	})
}

func (a *App) renderToolRailHeader(pal components.Palette, pane *ChatPane, t *Thread, m *Message, item *ToolCallItem, disp resolvedToolDisplay, hasDetail bool, open *ui.Memo[bool]) {
	ic := toolIconFor(disp.Kind, disp.Action)
	icColor := pal.TextMuted
	if item.Failed {
		icColor = pal.Danger
	}
	padLeft := float32(8)
	if item.ParentID != "" {
		padLeft = 24
	}

	var diffIdx = -1
	var diffFile *DiffFile
	if disp.FileRef != nil {
		_ = a.sig.diffRev.Get()
		if t != nil {
			trackRev(&t.filesRev)
		}
		diffIdx, diffFile = findToolDiffFile(t, m, disp.FileRef.RelPath)
	}
	isImageFile := disp.FileRef != nil && !item.Running && !item.Failed && isSupportedImageExt(disp.FileRef.Name)
	isExternalDoc := disp.FileRef != nil && !item.Running && !item.Failed && isExternalDocumentExt(disp.FileRef.Name)
	isCodeOrTextFile := disp.FileRef != nil && !item.Running && !item.Failed && !isImageFile && !isExternalDoc &&
		(disp.Action == agent.ToolActionRead || disp.Action == agent.ToolActionEdit ||
			disp.Action == agent.ToolActionWrite || disp.Action == agent.ToolActionDelete)
	canOpenDiffOnRow := isCodeOrTextFile && (diffFile != nil ||
		(t != nil && (!t.IsDemo || strings.TrimSpace(t.WorktreePath) != "" ||
			strings.HasPrefix(disp.FileRef.RelPath, "/") || strings.HasPrefix(disp.FileRef.RelPath, "~"))))
	canOpenFileDirect := disp.FileRef != nil && !item.Running && !item.Failed && (isImageFile || isExternalDoc)
	showExternalBtn := disp.FileRef != nil && !item.Running && !item.Failed && !isImageFile && !isExternalDoc && (hasDetail || canOpenDiffOnRow)
	previewFile := a.activePreviewFile()
	isFocusedInDiff := false
	if disp.FileRef != nil && t != nil && a.ShowDiff && a.ActiveThreadID == t.ID {
		if previewFile != nil {
			isFocusedInDiff = cleanRelPath(previewFile.Path) == cleanRelPath(disp.FileRef.RelPath)
		} else if diffIdx >= 0 && a.ActiveFileIdx == diffIdx {
			isFocusedInDiff = true
		}
	}

	renderDiffStats := func(df *DiffFile) {
		if df == nil || (df.Added == 0 && df.Deleted == 0) {
			return
		}
		ui.Row().Style(style.Gap(4), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			if df.Added > 0 {
				ui.Textf("+%d", df.Added).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.FontFeatures(components.TabularNums), style.TextColor(pal.Success), style.SingleLine(true))
			}
			if df.Deleted > 0 {
				ui.Textf("-%d", df.Deleted).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.FontFeatures(components.TabularNums), style.TextColor(pal.Danger), style.SingleLine(true))
			}
		})
	}

	renderMainContent := func() {
		ui.Row().Style(style.Gap(7), style.Align(style.Center), style.Grow(1), style.MinWidth(0)).Children(func() {
			ui.Icon(ic).Style(style.FontSize(12), style.TextColor(icColor), style.NoShrink(true))
			if item.Running {
				fs := float32(12)
				if disp.TargetMono && disp.Verb == "" {
					fs = 11.5
				}
				components.TextShimmer(pal, disp.AccessibleLabel, disp.TargetMono && disp.Verb == "", fs, 400).Style(style.Grow(1), style.MinWidth(0))
			} else if disp.FileRef != nil {
				ref := disp.FileRef
				if disp.Verb != "" {
					ui.Text(disp.Verb).Style(style.FontSize(12), style.FontWeight(components.WeightMedium), style.TextColor(pal.TextMuted), style.SingleLine(true), style.NoShrink(true))
				}
				ui.Row().Style(style.Gap(5), style.Align(style.Center), style.Grow(1), style.MinWidth(0)).Children(func() {
					renderFileTypeBadge(pal, ref.Name)
					nameAttrs := []style.Attr{style.FontSize(12), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text), style.SingleLine(true), style.MinWidth(0)}
					if ref.Dir != "" && len(ref.Name) <= 40 {
						nameAttrs = append(nameAttrs, style.NoShrink(true))
					}
					ui.Text(ref.Name).Style(nameAttrs...)
					if ref.LineAnchor != "" {
						ui.Text(ref.LineAnchor).Style(style.FontSize(11.5), style.TextColor(pal.TextMuted), style.SingleLine(true), style.NoShrink(true))
					}
					if ref.Note != "" {
						ui.Text(ref.Note).Style(style.FontSize(11), style.TextColor(pal.TextMuted), style.SingleLine(true), style.NoShrink(true))
					}
					if ref.Dir != "" {
						ui.Text(ref.Dir).Style(style.FontSize(11), style.TextColor(pal.TextMuted.Alpha(0.75)), style.SingleLine(true), style.MinWidth(0))
					}
				})
			} else if disp.Verb != "" && disp.Target != "" {
				ui.Text(disp.Verb).Style(style.FontSize(12), style.FontWeight(components.WeightMedium), style.TextColor(pal.TextMuted), style.SingleLine(true), style.NoShrink(true))
				targetCol := pal.TextSecondary
				if disp.TargetPrimary {
					targetCol = pal.Text
				}
				targetAttrs := []style.Attr{style.FontSize(12), style.TextColor(targetCol), style.SingleLine(true), style.Grow(1), style.MinWidth(0)}
				if disp.TargetMono {
					targetAttrs = append(targetAttrs, style.Font(pal.EffectiveMonoFont()), style.FontSize(11.5))
				}
				ui.Text(disp.Target).Style(targetAttrs...)
			} else {
				lbl := disp.Verb
				if lbl == "" {
					lbl = disp.Target
				}
				lblCol := pal.TextSecondary
				if disp.Kind == "status" {
					lblCol = pal.TextMuted
				} else if disp.TargetPrimary {
					lblCol = pal.Text
				}
				lblAttrs := []style.Attr{style.FontSize(12), style.TextColor(lblCol), style.SingleLine(true), style.Grow(1), style.MinWidth(0)}
				if disp.TargetMono && disp.Verb == "" {
					lblAttrs = append(lblAttrs, style.Font(pal.EffectiveMonoFont()), style.FontSize(11.5))
				}
				ui.Text(lbl).Style(lblAttrs...)
			}
		})
	}

	renderTrailingMeta := func(includeChevron bool) {
		ui.Row().Style(style.Gap(7), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			if canOpenDiffOnRow {
				renderDiffStats(diffFile)
			}
			if item.Approval == "approved" {
				ui.Text(a.t("chat.approvedBadge")).
					Style(style.FontSize(11), style.TextColor(pal.Success), style.SingleLine(true))
			} else if item.Approval == "denied" {
				ui.Text(a.t("chat.deniedBadge")).
					Style(style.FontSize(11), style.TextColor(pal.Danger), style.SingleLine(true))
			}
			if item.Running {
				if meta := a.localizedToolMeta(item.Meta); meta != "" {
					ui.Text(meta).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.TextColor(pal.TextMuted), style.SingleLine(true))
				}
				ui.Spinner().Style(style.FontSize(11), style.TextColor(pal.TextMuted))
			} else if item.ExitCode != nil {
				code := *item.ExitCode
				codeCol := pal.TextMuted
				if code != 0 {
					codeCol = pal.Danger
				}
				ui.Text(a.tf("chat.exitCode", map[string]any{"code": code})).
					Style(style.FontSize(11), style.TextColor(codeCol), style.SingleLine(true))
			} else if item.Failed {
				ui.Text(a.t("chat.toolFailed")).
					Style(style.FontSize(11), style.FontWeight(components.WeightMedium), style.TextColor(pal.Danger), style.SingleLine(true))
			} else if meta := a.localizedToolMeta(item.Meta); meta != "" && meta != a.t("chat.toolDone") {
				ui.Text(meta).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.TextColor(pal.TextMuted), style.SingleLine(true))
			}
			if includeChevron && hasDetail {
				components.AnimatedChevron(icons.chevronR, open, 11, pal.TextMuted)
			}
		})
	}

	toggleDetail := func() {
		if hasDetail {
			item.Open = !item.Open
			a.markChatDisclosure(pane)
		}
	}
	hasSplitActions := canOpenDiffOnRow || canOpenFileDirect || showExternalBtn

	if hasSplitActions {
		// Split clickable targets into sibling buttons (never nested buttons):
		// - Image & document rows open directly in Lightbox / OS default app
		// - Code/text file rows (Read, Edit, Write, Delete) open the right-hand
		//   Diff/Preview panel on click, while preserving hover-revealed "Open in
		//   Editor" (at #L) and a trailing chevron to expand inline tool details.
		wrapAttrs := []style.Attr{
			style.Width(style.Fill),
			style.Radius(7),
			style.Align(style.Center),
			style.Gap(2),
			components.HoverTransition,
		}
		if canOpenDiffOnRow && isFocusedInDiff {
			wrapAttrs = append(wrapAttrs, style.Background(pal.SurfaceMuted))
		}
		mainHandlesDetail := !canOpenDiffOnRow && !canOpenFileDirect
		ui.Row().Group().Style(wrapAttrs...).Children(func() {
			mainAttrs := []style.Attr{
				style.Grow(1),
				style.MinWidth(0),
				style.Padding(4, 6, 4, padLeft),
				style.Radius(7),
				style.Justify(style.SpaceBetween),
				style.Align(style.Center),
				style.Gap(10),
				style.Cursor(style.CursorPointer),
				components.HoverTransition,
			}
			if !(canOpenDiffOnRow && isFocusedInDiff) {
				mainAttrs = append(mainAttrs, style.Hover(style.Background(pal.SurfaceHover)))
			}
			mainBtn := ui.ButtonBase().Key("tool-main-" + item.ID).Style(mainAttrs...).Label(disp.AccessibleLabel)
			mainBtn.Children(func() {
				renderMainContent()
				renderTrailingMeta(mainHandlesDetail)
			})
			switch {
			case canOpenDiffOnRow:
				refCopy := *disp.FileRef
				mainBtn.OnClick(func() {
					if !a.openToolFileDiff(pane, t, m, &refCopy) {
						toggleDetail()
					}
				})
			case canOpenFileDirect:
				refCopy := *disp.FileRef
				mainBtn.OnClick(func() {
					if !a.openToolFile(t, &refCopy) {
						toggleDetail()
					}
				})
			default:
				mainBtn.OnClick(toggleDetail)
			}

			if showExternalBtn {
				refCopy := *disp.FileRef
				extLabel := a.t("link.openInEditor")
				if !isEditableCodeExt(refCopy.Name) && parseFileStartLine(refCopy.LineAnchor) == 0 {
					extLabel = a.t("link.openFile")
				}
				extBtn := ui.ButtonBase().Key("tool-ext-"+item.ID).
					Style(
						style.Width(style.Px(22)),
						style.Height(style.Px(22)),
						style.Radius(6),
						style.Align(style.Center),
						style.Justify(style.Center),
						style.Cursor(style.CursorPointer),
						style.NoShrink(true),
						style.Opacity(0),
						style.GroupHover(style.Opacity(1)),
						style.Hover(style.Opacity(1), style.Background(pal.SurfaceHover)),
						components.HoverTransition,
					).
					Label(extLabel + " " + refCopy.Name)
				extBtn.Children(func() {
					ui.Icon(icons.external).Style(style.FontSize(11), style.TextColor(pal.TextMuted))
				})
				extBtn.OnClick(func() {
					a.openToolFile(t, &refCopy)
				})
			}

			if !mainHandlesDetail && hasDetail {
				expBtn := ui.ButtonBase().Key("tool-exp-"+item.ID).
					Style(
						style.Width(style.Px(22)),
						style.Height(style.Px(22)),
						style.Radius(6),
						style.Align(style.Center),
						style.Justify(style.Center),
						style.Cursor(style.CursorPointer),
						style.NoShrink(true),
						style.Hover(style.Background(pal.SurfaceHover)),
						components.HoverTransition,
					).
					Label(disp.AccessibleLabel + " detail")
				expBtn.Children(func() {
					components.AnimatedChevron(icons.chevronR, open, 11, pal.TextMuted)
				})
				expBtn.OnClick(toggleDetail)
			}
		})
	} else {
		row := ui.ButtonBase().
			Style(
				style.Width(style.Fill),
				style.Padding(4, 8, 4, padLeft),
				style.Radius(7),
				style.Justify(style.SpaceBetween),
				style.Align(style.Center),
				style.Gap(10),
				style.Cursor(style.CursorPointer),
				style.Hover(style.Background(pal.SurfaceHover)),
				components.HoverTransition,
			).
			Label(disp.AccessibleLabel)
		row.Children(func() {
			renderMainContent()
			renderTrailingMeta(true)
		})
		row.OnClick(toggleDetail)
	}
}

func (a *App) renderUsage(pal components.Palette, usage *MessageUsage) {
	if summary := a.formatUsageSummary(usage); summary != "" {
		ui.Text(summary).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.TextColor(pal.TextMuted), style.SingleLine(true))
	}
}

func formatCompactTokens(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}

func (a *App) formatUsageSummary(u *MessageUsage) string {
	if u == nil || (u.TotalTokens <= 0 && u.CostUSD <= 0 && u.ContextWindow <= 0) {
		return ""
	}
	var parts []string
	if u.TotalTokens > 0 {
		parts = append(parts, a.tf("chat.tokensUsed", map[string]any{"count": formatCompactTokens(u.TotalTokens)}))
	}
	if u.ThinkingTokens > 0 {
		parts = append(parts, a.tf("chat.thinkingTokensUsed", map[string]any{"count": u.ThinkingTokens}))
	}
	if u.ContextWindow > 0 && u.ContextUsed > 0 {
		pct := min(100, (u.ContextUsed*100)/u.ContextWindow)
		parts = append(parts, fmt.Sprintf("%s/%s (%d%%)", formatCompactTokens(u.ContextUsed), formatCompactTokens(u.ContextWindow), pct))
	}
	if u.CostUSD >= 0.005 {
		parts = append(parts, fmt.Sprintf("$%.2f", u.CostUSD))
	} else if u.CostUSD > 0 {
		parts = append(parts, fmt.Sprintf("$%.4f", u.CostUSD))
	}
	return strings.Join(parts, " · ")
}

func (a *App) renderPlanCard(pal components.Palette, pane *ChatPane, m *Message) {
	if len(m.PlanSteps) == 0 {
		return
	}
	doneCount := 0
	for _, st := range m.PlanSteps {
		if st.Status == "done" {
			doneCount++
		}
	}
	title := a.t("chat.planTitle")
	progress := fmt.Sprintf("%d/%d", doneCount, len(m.PlanSteps))

	components.Card(pal).Key("plan-"+m.ID).Style(style.Padding(8, 12), style.Gap(6)).Children(func() {
		hdr := ui.ButtonBase().Key("plan-hdr-"+m.ID).
			Style(
				style.Width(style.Fill),
				style.Padding(2, 4),
				style.Radius(6),
				style.Justify(style.SpaceBetween),
				style.Align(style.Center),
				style.Gap(8),
				style.Cursor(style.CursorPointer),
				style.Hover(style.Background(pal.SurfaceHover)),
				components.HoverTransition,
			).
			Label(title + " " + progress)
		hdr.Children(func() {
			ui.Row().Style(style.Gap(7), style.Align(style.Center)).Children(func() {
				ui.Icon(icons.listChecks).Style(style.FontSize(13), style.TextColor(pal.TextMuted), style.NoShrink(true))
				ui.Text(title).Style(style.FontSize(12), style.FontWeight(components.WeightMedium), style.TextColor(pal.TextSecondary), style.SingleLine(true))
				ui.Text(progress).Style(style.FontSize(11), style.FontFeatures(components.TabularNums), style.TextColor(pal.TextMuted), style.SingleLine(true))
			})
			components.AnimatedChevron(icons.chevronR, m.PlanOpen, 11, pal.TextMuted)
		})
		hdr.OnClick(func() {
			m.PlanOpen = !m.PlanOpen
			a.markChatDisclosure(pane)
		})

		if !m.PlanOpen {
			return
		}

		ui.Column().Style(style.Width(style.Fill), style.Padding(2, 4, 2, 4), style.Gap(5)).Children(func() {
			for i, st := range m.PlanSteps {
				ui.Row().Key(fmt.Sprintf("ps-%s-%d", m.ID, i)).Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
					switch st.Status {
					case "done":
						ui.Icon(icons.check).Style(style.FontSize(12), style.TextColor(pal.Success), style.NoShrink(true))
						ui.Text(st.Title).Style(style.FontSize(12), style.TextColor(pal.TextMuted), style.SingleLine(true), style.Grow(1), style.MinWidth(0))
					case "in_progress":
						ui.Box().Style(style.Width(7), style.Height(7), style.Margin(0, 2, 0, 3), style.Radius(4), style.Background(pal.PrimaryBg), style.NoShrink(true))
						if m.ThinkingLive {
							components.TextShimmer(pal, st.Title, false, 12, int(components.WeightMedium)).Style(style.Grow(1), style.MinWidth(0))
						} else {
							ui.Text(st.Title).Style(style.FontSize(12), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text), style.SingleLine(true), style.Grow(1), style.MinWidth(0))
						}
					case "failed":
						ui.Icon(icons.alertCircle).Style(style.FontSize(12), style.TextColor(pal.Danger), style.NoShrink(true))
						ui.Text(st.Title).Style(style.FontSize(12), style.TextColor(pal.Danger), style.SingleLine(true), style.Grow(1), style.MinWidth(0))
					default: // pending / skipped
						ui.Box().Style(style.Width(7), style.Height(7), style.Margin(0, 2, 0, 3), style.Radius(4), style.BorderWidth(1.2), style.BorderColor(pal.BorderStrong), style.NoShrink(true))
						ui.Text(st.Title).Style(style.FontSize(12), style.TextColor(pal.TextSecondary), style.SingleLine(true), style.Grow(1), style.MinWidth(0))
					}
				})
			}
		})
	})
}

func (a *App) renderCreatedPRRow(pal components.Palette, pr *PRBadge) {
	if pr == nil || pr.URL == "" {
		return
	}
	prRef := pr.Repo + "#" + pr.Number
	summary := a.tf("chat.createdPR", map[string]any{"pr": prRef})
	if pr.Title != "" {
		summary += " · " + pr.Title
	}

	row := ui.ButtonBase().Key("pr-"+prRef).
		Style(
			style.Width(style.Fill),
			style.Padding(6, 10),
			style.Radius(8),
			style.Justify(style.SpaceBetween),
			style.Align(style.Center),
			style.Gap(8),
			style.Cursor(style.CursorPointer),
			style.Hover(style.Background(pal.SurfaceHover)),
			components.HoverTransition,
			components.PressScale(0.995),
		).
		Label(summary)
	row.Children(func() {
		ui.Row().Style(style.Gap(8), style.Align(style.Center), style.Grow(1), style.MinWidth(0)).Children(func() {
			ui.Icon(icons.pullRequest).Style(style.FontSize(13), style.TextColor(pal.Success), style.NoShrink(true))
			ui.Text(summary).Style(style.FontSize(12.5), style.FontWeight(components.WeightMedium), style.TextColor(pal.Link), style.SingleLine(true), style.Grow(1), style.MinWidth(0))
		})
		ui.Icon(icons.external).Style(style.FontSize(11), style.TextColor(pal.Link), style.NoShrink(true))
	})
	row.OnClick(func() {
		a.openExternalURL(pr.URL)
	})
}

func inlineDiffFiles(t *Thread, block *InlineDiffBlock) []*DiffFile {
	if block == nil {
		return nil
	}
	if len(block.Files) > 0 {
		// Later edits at the same path must not rewrite the turn's summary.
		return block.Files
	}
	if t == nil || len(t.Files) == 0 {
		return nil
	}
	if len(block.Paths) == 0 {
		return t.Files
	}
	allowed := make(map[string]struct{}, len(block.Paths))
	for _, p := range block.Paths {
		allowed[p] = struct{}{}
	}
	scoped := make([]*DiffFile, 0, len(block.Paths))
	for _, f := range t.Files {
		if _, ok := allowed[f.Path]; ok {
			scoped = append(scoped, f)
		}
	}
	return scoped
}

func changedFileDirAndExt(relPath string) (dir string, ext string, isCode bool) {
	cleaned := strings.TrimPrefix(strings.ReplaceAll(relPath, "\\", "/"), "./")
	d := path.Dir(cleaned)
	if d != "." && d != "/" && d != "" {
		dir = d + "/"
	}
	rawExt := strings.TrimPrefix(strings.ToLower(path.Ext(cleaned)), ".")
	if rawExt != "" {
		ext = strings.ToUpper(rawExt)
	}
	switch rawExt {
	case "go", "ts", "tsx", "js", "jsx", "mjs", "cjs", "py", "rs", "java", "kt", "swift", "c", "cc", "cpp", "h", "hpp", "rb", "php", "sh", "bash", "zsh", "sql", "css", "scss", "html", "vue", "svelte", "json", "yaml", "yml", "toml", "xml", "proto":
		isCode = true
	}
	return dir, ext, isCode
}

// changedFilesListMaxHeight bounds the inline changed-files list inside chat turns
// so large multi-file turns scroll inside the card instead of monopolizing the viewport.
const changedFilesListMaxHeight float32 = 220

func (a *App) renderChangedFilesCard(pal components.Palette, pane *ChatPane, t *Thread, m *Message, block *InlineDiffBlock, files []*DiffFile) {
	if len(files) == 0 {
		return
	}
	if block.Active >= len(files) {
		block.Active = 0
	}

	var totalAdd, totalDel int
	for _, f := range files {
		totalAdd += f.Added
		totalDel += f.Deleted
	}

	hdrText := a.tf("chat.changedFilesCount", map[string]any{"count": len(files)})
	if len(files) == 1 {
		hdrText = a.t("chat.changedFilesOne")
	}

	components.Card(pal).Key("cf-card-"+pane.ID+"-"+m.ID).Style(style.Padding(12, 14), style.Gap(6)).Children(func() {
		// Header: "3 个已更改的文件  +7 -18          [👁‍🗨 / ⌄]"
		hdr := ui.ButtonBase().Key("cf-hdr-"+hdrText).
			Style(
				style.Width(style.Fill),
				style.Padding(2, 6, 4, 6),
				style.Radius(6),
				style.Justify(style.SpaceBetween),
				style.Align(style.Center),
				style.Gap(8),
				style.Cursor(style.CursorPointer),
				style.Hover(style.Background(pal.SurfaceHover)),
				components.HoverTransition,
			).
			Label(hdrText)
		hdr.Children(func() {
			ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
				ui.Text(hdrText).Style(style.FontSize(12), style.FontWeight(components.WeightMedium), style.TextColor(pal.TextMuted), style.SingleLine(true))
				if totalAdd > 0 || totalDel > 0 {
					ui.Row().Style(style.Gap(5), style.Align(style.Center)).Children(func() {
						if totalAdd > 0 {
							ui.Textf("+%d", totalAdd).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11.5), style.FontFeatures(components.TabularNums), style.TextColor(pal.Success), style.SingleLine(true))
						}
						if totalDel > 0 {
							ui.Textf("-%d", totalDel).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11.5), style.FontFeatures(components.TabularNums), style.TextColor(pal.Danger), style.SingleLine(true))
						}
					})
				}
			})
			if block.Collapsed {
				ui.Icon(icons.chevronD).Style(style.FontSize(12), style.TextColor(pal.TextMuted), style.NoShrink(true))
			} else {
				ui.Icon(icons.eyeOff).Style(style.FontSize(13), style.TextColor(pal.TextMuted), style.NoShrink(true))
			}
		})
		hdr.OnClick(func() {
			block.Collapsed = !block.Collapsed
			a.markChatDisclosure(pane)
		})

		if block.Collapsed {
			return
		}

		// Compact clickable file list; bounded height keeps large turns scrollable
		// without pushing the header or surrounding chat turns off-screen.
		// TrackScroll preserves the user's scroll position when clicking a row
		// opens the right Diff drawer (which reparents the chat tree into ui.SplitPercent).
		scrollSt := block.scrollState(pane.ID)
		list := ui.List(files, diffPath, func(file *DiffFile, r ui.ListRow) {
			idx := ui.Untrack(r.Index)
			dir, ext, isCode := changedFileDirAndExt(file.Path)
			fileIcon := icons.file
			if isCode {
				fileIcon = icons.fileCode
			}

			threadIdx := -1
			for ti, tf := range t.Files {
				if tf.Path == file.Path {
					threadIdx = ti
					break
				}
			}
			preview := a.activePreviewFile()
			isFocusedInDiff := a.ShowDiff && a.ActiveThreadID == t.ID &&
				((preview == nil && threadIdx >= 0 && a.ActiveFileIdx == threadIdx) ||
					(preview != nil && cleanRelPath(preview.Path) == cleanRelPath(file.Path)))

			rowAttrs := []style.Attr{
				style.Width(style.Fill),
				style.Padding(7, 8),
				style.Radius(8),
				style.Justify(style.SpaceBetween),
				style.Align(style.Center),
				style.Gap(12),
				style.Cursor(style.CursorPointer),
				components.HoverTransition,
				components.PressScale(0.992),
			}
			if isFocusedInDiff {
				rowAttrs = append(rowAttrs, style.Background(pal.SurfaceMuted))
			} else {
				rowAttrs = append(rowAttrs, style.Hover(style.Background(pal.SurfaceHover)))
			}
			row := ui.ButtonBase().Key("cf-" + file.Path).
				Style(rowAttrs...).
				Label(file.Name)
			row.Children(func() {
				ui.Row().Style(style.Gap(9), style.Align(style.Center), style.Grow(1), style.MinWidth(0)).Children(func() {
					ui.Icon(fileIcon).Style(style.FontSize(14), style.TextColor(pal.TextMuted), style.NoShrink(true))
					ui.Text(file.Name).Style(style.FontSize(13), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text), style.SingleLine(true), style.Grow(1), style.MinWidth(0))
				})
				ui.Row().Style(style.Gap(8), style.Align(style.Center), style.NoShrink(true)).Children(func() {
					if dir != "" {
						ui.Text(dir).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(12), style.TextColor(pal.TextMuted), style.SingleLine(true))
					}
					if file.Added > 0 || file.Deleted > 0 {
						ui.Row().Style(style.Gap(4), style.Align(style.Center)).Children(func() {
							if file.Added > 0 {
								ui.Textf("+%d", file.Added).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11.5), style.TextColor(pal.Success), style.SingleLine(true))
							}
							if file.Deleted > 0 {
								ui.Textf("-%d", file.Deleted).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11.5), style.TextColor(pal.Danger), style.SingleLine(true))
							}
						})
					}
					if ext != "" {
						ui.Text("· "+ext).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.TextColor(pal.TextMuted), style.SingleLine(true))
					}
					ui.Icon(icons.chevronR).Style(style.FontSize(11), style.TextColor(pal.TextMuted))
				})
			})
			row.OnClick(func() {
				a.focusPane(pane)
				block.Active = idx
				a.ActiveThreadID = t.ID
				a.ShowDiff = true
				if threadIdx >= 0 {
					a.clearPreviewFile()
					a.ActiveFileIdx = threadIdx
				} else if file.PanelDiff != nil || file.snapshot != nil {
					a.openTurnDiff(t, file)
				}
				a.Sync()
			})
		}).EstimatedRowHeight(32)
		list.Key("cf-list-"+pane.ID+"-"+m.ID).TrackScroll(scrollSt).Style(
			style.MaxHeight(changedFilesListMaxHeight), style.Width(style.Fill), style.Gap(2),
			style.Dynamic(func() style.Attr {
				if scrollSt.MaxY() > 0.5 || len(files) > 6 {
					return style.Padding(0, 12, 0, 0)
				}
				return style.Padding(0, 0, 0, 0)
			}),
		)
	})
}

func (a *App) bindApprovalShortcuts(pane *ChatPane, t *Thread) {
	c := ui.Current()
	// The shortcut must stay mounted when its message scrolls out of the list.
	ui.Dynamic(func() {
		a.trackChat(&t.turnRev)
		m, ap := t.pendingApprovalMessage()
		if ap == nil || m.IsUser || (ap.Options != nil && !slices.Contains(ap.Options, agent.ApprovalAllowOnce)) {
			return
		}
		approve := func() {
			if ap.State != ApprovalPending || a.focusedPane() != pane || t.pendingApproval() != ap || a.CommandPalette.Open || c.FocusTakesText() {
				return
			}
			a.focusPane(pane)
			a.approveToolCall(t, m, ap, false)
			a.Sync()
		}
		ui.Shortcut(0, ui.KeyEnter, approve)
		ui.Shortcut(ui.Cmd, ui.KeyEnter, approve)
	})
}

func (a *App) renderApprovalCard(pal components.Palette, pane *ChatPane, t *Thread, m *Message, ap *ApprovalCard) {
	headline := a.localizedApprovalHeadline(ap)
	if ap.State != ApprovalPending {
		statusText := a.t("chat.approvedBadge")
		statusColor := pal.Success
		switch ap.State {
		case ApprovalDenied:
			statusText = a.t("chat.deniedBadge")
			statusColor = pal.Danger
		case ApprovalCancelled:
			statusText = a.t("chat.toolStopped")
			statusColor = pal.TextMuted
		}
		components.Inset(pal).Key(ap.ID).Style(style.Padding(9, 13)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(12)).Children(func() {
				ui.Text(headline).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(12), style.TextColor(pal.TextMuted), style.SingleLine(true), style.Grow(1), style.MinWidth(0))
				ui.Text(statusText).Style(style.FontSize(12), style.FontWeight(components.WeightMedium), style.TextColor(statusColor), style.SingleLine(true))
			})
		})
		return
	}

	riskLabel := a.t("chat.riskHigh")
	riskColor := pal.Danger
	if ap.Risk == "medium" {
		riskLabel = a.t("chat.riskMedium")
		riskColor = pal.Warning
	} else if ap.Risk == "low" {
		riskLabel = a.t("chat.riskLow")
		riskColor = pal.Success
	}

	canAllowOnce := ap.Options == nil || slices.Contains(ap.Options, agent.ApprovalAllowOnce)
	canAllowAlways := ap.Options == nil || slices.Contains(ap.Options, agent.ApprovalAllowAlways)

	components.Card(pal).Key(ap.ID).Style(style.Padding(16), style.Gap(12)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
			ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.Icon(icons.hand).Style(style.FontSize(13), style.TextColor(pal.Warning))
				ui.Text(a.t("chat.permissionRequired")).Style(style.FontSize(12), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text), style.SingleLine(true))
			})
			ui.Text(riskLabel).Style(style.FontSize(12), style.FontWeight(components.WeightMedium), style.TextColor(riskColor), style.SingleLine(true))
		})

		ui.Column().Style(style.Width(style.Fill), style.Gap(4)).Children(func() {
			ui.Text(headline).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(12.5), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text))
			if strings.TrimSpace(ap.Note) != "" {
				ui.Text(ap.Note).Style(style.FontSize(12), style.TextColor(pal.TextMuted))
			}
		})

		if len(ap.Params) > 0 {
			components.Inset(pal).Style(style.Padding(11, 14), style.Gap(6)).Children(func() {
				for _, kv := range ap.Params {
					ui.Row().Style(style.Width(style.Fill), style.Gap(12), style.Align(style.Center)).Children(func() {
						ui.Text(kv.Key).Style(style.Width(78), style.FontSize(12), style.TextColor(pal.TextMuted), style.SingleLine(true))
						ui.Text(kv.Value).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(12), style.TextColor(pal.Text), style.Grow(1), style.MinWidth(0))
					})
				}
			})
		}

		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(8)).Children(func() {
			components.GhostButton(pal, a.t("chat.deny"), nil, pal.Text, false).
				Key("ap-deny-" + ap.ID).
				OnClick(func() {
					a.focusPane(pane)
					a.denyToolCall(t, m, ap)
					a.Sync()
				})

			ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
				if canAllowAlways {
					components.GhostButton(pal, a.t("chat.alwaysAllow"), nil, pal.Text, false).
						Key("ap-always-" + ap.ID).
						OnClick(func() {
							a.focusPane(pane)
							a.approveToolCall(t, m, ap, true)
							a.Sync()
						})
				}
				if canAllowOnce {
					components.PrimaryKeycapButton(pal, a.t("chat.approve"), "↵", a.t("chat.approveToolLabel")).
						Key("ap-allow-" + ap.ID).
						OnClick(func() {
							a.focusPane(pane)
							a.approveToolCall(t, m, ap, false)
							a.Sync()
						})
				}
			})
		})
	})
}

func (m *Message) pendingApproval() *ApprovalCard {
	for _, ap := range m.Approvals {
		if ap.State == ApprovalPending {
			return ap
		}
	}
	return nil
}

func (t *Thread) pendingApproval() *ApprovalCard {
	_, ap := t.pendingApprovalMessage()
	return ap
}

func (t *Thread) pendingApprovalMessage() (*Message, *ApprovalCard) {
	for _, m := range t.Messages {
		if ap := m.pendingApproval(); ap != nil {
			return m, ap
		}
	}
	return nil, nil
}

func approvalTool(m *Message, ap *ApprovalCard) *ToolCallItem {
	if m.Tools != nil && ap.ToolID != "" {
		for _, it := range m.Tools.Items {
			if it.ID == ap.ToolID {
				return it
			}
		}
	}
	return nil
}

func (a *App) resolveApproval(t *Thread, m *Message, ap *ApprovalCard, decision agent.ApprovalDecision) bool {
	if ap.State != ApprovalPending {
		return false
	}
	if t.background != nil && ap.HookApprovalID != "" {
		return a.sendBackgroundAction(t, remote.DesktopAction{ApprovalID: ap.HookApprovalID, Decision: decision})
	}
	approved := decision != agent.ApprovalDeny
	if ap.HookApprovalID != "" && !t.RunHandle.ResolveApproval(ap.HookApprovalID, decision) {
		if a.HookServer == nil || !a.HookServer.ResolveApproval(ap.HookApprovalID, approved) {
			return false
		}
	}
	a.applyApprovalDecision(t, m, ap, decision)
	return true
}

func (a *App) applyApprovalDecision(t *Thread, m *Message, ap *ApprovalCard, decision agent.ApprovalDecision) {
	outcome := "denied"
	ap.State = ApprovalDenied
	if decision != agent.ApprovalDeny {
		outcome = "approved"
		ap.State = ApprovalApproved
	}
	if tool := approvalTool(m, ap); tool != nil {
		tool.Approval = outcome
	}

	t.refreshRequestStatus()
	a.publishRemoteEvent("approval.resolved", map[string]string{"thread_id": t.ID, "id": ap.ID})
}

func (a *App) denyToolCall(t *Thread, m *Message, ap *ApprovalCard) {
	a.resolveApproval(t, m, ap, agent.ApprovalDeny)
}

func (a *App) approveToolCall(t *Thread, m *Message, ap *ApprovalCard, always bool) {
	decision := agent.ApprovalAllowOnce
	if always {
		decision = agent.ApprovalAllowAlways
	}
	if !a.resolveApproval(t, m, ap, decision) || t.background != nil {
		return
	}
	cmd := strings.TrimPrefix(ap.Headline, "Run ")
	t.TerminalLogs = append(t.TerminalLogs, "$ "+cmd)
	if t.IsDemo {
		t.TerminalLogs = append(t.TerminalLogs, "✓ ok  "+t.Branch+" (0 data races, all tests passed)")
		t.Messages = append(t.Messages, &Message{
			ID:   a.nextID("msg-ok"),
			Text: a.t("reply.approvedDone"),
		})
	}
}

func (a *App) renderTerminalTray(pal components.Palette, tab *ChatTab, t *Thread) {
	trayInputSig := tab.ensureTrayInputSig()
	ui.Watch(trayInputSig.Get, func(v, _ string) {
		tab.TrayInput = v
	})

	ui.Column().Key("tray-"+tab.ID).
		Style(
			style.Height(200),
			style.Width(style.Fill),
			style.BorderColor(pal.BorderSubtle),
			style.Background(pal.Surface),
			style.NoShrink(true),
			style.BorderWidth(1, 0, 0, 0),
			components.TrayTransition,
		).
		Children(func() {
			ui.Row().
				Style(
					style.Height(34),
					style.Padding(0, 14),
					style.BorderColor(pal.BorderSubtle),
					style.Background(pal.SurfaceMuted),
					style.Align(style.Center),
					style.Justify(style.SpaceBetween),
					style.NoShrink(true),
					style.BorderWidth(0, 0, 1, 0),
				).
				Children(func() {
					ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
						ui.Icon(icons.terminal).Style(style.FontSize(12), style.TextColor(pal.Text))
						ui.Text(string(t.Provider)+" · libghostty-vt").Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text), style.SingleLine(true))
						trayPath := t.WorktreePath
						if trayPath == "" {
							trayPath = "~"
						}
						ui.Text(trayPath).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.TextColor(pal.TextMuted), style.SingleLine(true))
					})
					ui.Dynamic(func() {
						_ = a.sig.locale.Get()
						components.GhostButton(pal, a.t("chat.hideTray"), nil, pal.TextMuted, false).
							Key("hide-tray-" + tab.ID).
							OnClick(func() {
								tab.ShowTray = false
								tab.ensureShowTraySig().Set(false)
								a.markChat()
							})
					})
				})

			if t.Term != nil {
				terminal.View(t.Term).Style(style.Grow(1), style.Width(style.Fill))
				return
			}

			ui.Effect(func() {
				a.trackChat(&t.terminalRev)
				st := tab.trayScroll()
				nearTrayBottom := ui.Untrack(func() bool {
					return st.MaxY() <= 0 || st.Y() >= st.MaxY()-24
				})
				if len(t.TerminalLogs) != tab.LastTrayLines && nearTrayBottom {
					st.ScrollTo(0, math.MaxFloat32)
				}
				tab.LastTrayLines = len(t.TerminalLogs)
			})

			ui.ScrollView().Key("tray-scroll-"+tab.ID).TrackScroll(tab.trayScroll()).Style(style.Grow(1), style.Width(style.Fill), style.Padding(8, 14), style.Background(pal.Background)).Children(func() {
				ui.Dynamic(func() {
					a.trackChat(&t.terminalRev)
					ui.Column().Style(style.Width(style.Fill), style.Gap(3)).Children(func() {
						for _, line := range t.TerminalLogs {
							col := pal.TextMuted
							if strings.HasPrefix(line, "✓") {
								col = pal.Success
							} else if strings.HasPrefix(line, "$") {
								col = pal.Text
							}
							ui.Text(line).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.TextColor(col)).Selectable()
						}
					})
				})
			})

			ui.Row().
				Style(style.Padding(6, 14), style.BorderColor(pal.BorderSubtle), style.Align(style.Center), style.Gap(8), style.NoShrink(true), style.BorderWidth(1, 0, 0, 0)).
				Children(func() {
					ui.Text("$").Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(12), style.TextColor(pal.TextMuted))
					ui.TextInputBase(trayInputSig).
						Placeholder(func() string {
							_ = a.sig.locale.Get()
							return a.t("chat.trayPlaceholder")
						}).
						OnSubmit(func() {
							cmd := strings.TrimSpace(trayInputSig.Peek())
							if cmd == "" {
								return
							}
							a.runFallbackShellCommand(t, cmd)
							tab.TrayInput = ""
							trayInputSig.Set("")
							a.markChat()
						}).
						Key("tray-in-"+tab.ID).
						Style(style.PlaceholderColor(pal.TextMuted), style.Font(pal.EffectiveMonoFont()), style.FontSize(12), style.TextColor(pal.Text), style.Grow(1))
				})
		})
}

type queueDragPayload struct {
	ThreadID string
	FromIdx  int
}

func (a *App) renderQueueStrip(pal components.Palette, pane *ChatPane, tab *ChatTab, t *Thread, isRunning bool) {
	if t == nil || len(t.Queue) == 0 {
		return
	}

	components.Card(pal).Key("queue-strip-"+t.ID).Style(style.Padding(8, 12), style.Gap(5)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Justify(style.SpaceBetween), style.Align(style.Center), style.Gap(8)).Children(func() {
			ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.Icon(icons.listChecks).Style(style.FontSize(12), style.TextColor(pal.TextMuted), style.NoShrink(true))
				ui.Text(a.tf("chat.queueHeader", map[string]any{"count": len(t.Queue)})).
					Style(style.FontSize(11.5), style.FontWeight(components.WeightMedium), style.TextColor(pal.TextMuted), style.SingleLine(true))
			})
			if len(t.Queue) > 1 {
				components.GhostButton(pal, a.t("chat.queueClear"), nil, pal.TextMuted, false).
					Key("qm-clear-" + t.ID).
					OnClick(func() {
						t.Queue = nil
						a.publishQueue(t)
						a.markChat()
					})
			}
		})

		ui.Column().Style(style.Width(style.Fill), style.Gap(3)).Children(func() {
			for i, qm := range t.Queue {
				idx := i
				preview := formatPromptDisplay(qm.Text, qm.QuotedRefs)
				if preview == "" && len(qm.Attachments) > 0 {
					preview = qm.Attachments[0].Name
				}
				preview = strings.ReplaceAll(preview, "\n", " ")

				overSig := ui.NewSignal(false)
				draggingSig := ui.NewSignal(false)

				row := ui.Row().Key("qm-row-"+qm.ID).
					Style(
						style.Width(style.Fill),
						style.Padding(4, 6),
						style.Radius(7),
						style.Background(pal.SurfaceMuted),
						style.BorderWidth(1),
						style.BorderColor(style.Transparent),
						style.Align(style.Center),
						style.Justify(style.SpaceBetween),
						style.Gap(8),
						style.Dynamic(func() style.Attr {
							if overSig.Get() {
								return style.Of(style.BorderColor(pal.PrimaryBg), style.Background(pal.SurfaceHover))
							}
							return style.Attr{}
						}),
					).
					OnDragOver(func(payload queueDragPayload, over bool) {
						overSig.Set(over && payload.ThreadID == t.ID && payload.FromIdx != idx)
					}).
					OnDrop(func(payload queueDragPayload, _ ui.Point) {
						overSig.Set(false)
						if payload.ThreadID == t.ID && payload.FromIdx != idx {
							a.moveQueuedMessage(t, payload.FromIdx, idx)
							a.markChat()
						}
					})

				row.Children(func() {
					dragZone := ui.Row().Key("qm-drag-"+qm.ID).
						Group().
						Style(
							style.Gap(7),
							style.Align(style.Center),
							style.Grow(1),
							style.MinWidth(0),
							style.Cursor(style.CursorGrab),
							style.Dynamic(func() style.Attr {
								if draggingSig.Get() {
									return style.Of(style.Cursor(style.CursorGrabbing), style.Opacity(0.45))
								}
								return style.Attr{}
							}),
						).
						Drag(queueDragPayload{ThreadID: t.ID, FromIdx: idx}).
						OnDragging(func(d bool) {
							draggingSig.Set(d)
						})

					dragZone.Children(func() {
						ui.Icon(icons.gripVertical).Style(
							style.FontSize(12),
							style.TextColor(pal.TextMuted),
							style.GroupHover(style.TextColor(pal.TextSecondary)),
							style.NoShrink(true),
						)
						ui.Textf("%d", idx+1).
							Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.TextColor(pal.TextMuted), style.SingleLine(true), style.NoShrink(true))
						ui.Text(preview).
							Style(style.FontSize(12), style.TextColor(pal.Text), style.SingleLine(true), style.Grow(1), style.MinWidth(0))
						if len(qm.Attachments) > 0 {
							ui.Row().Style(style.Gap(3), style.Align(style.Center), style.NoShrink(true)).Children(func() {
								ui.Icon(icons.paperclip).Style(style.FontSize(11), style.TextColor(pal.TextMuted))
								ui.Textf("%d", len(qm.Attachments)).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(10.5), style.TextColor(pal.TextMuted), style.SingleLine(true))
							})
						}
					})

					ui.Row().Style(style.Gap(3), style.Align(style.Center), style.NoShrink(true)).Children(func() {
						if !isRunning || !agent.IsGoalCommand(agent.Provider(t.Provider), qm.Text) {
							steerLbl := a.t("chat.queueSendNow")
							steerCol := pal.TextSecondary
							if isRunning {
								steerLbl = a.t("chat.queueSteerNow")
								steerCol = pal.Warning
							}
							steerBtn := ui.ButtonBase().Key("qm-steer-"+qm.ID).
								Style(
									style.Width(24),
									style.Height(24),
									style.Radius(6),
									style.Align(style.Center),
									style.Justify(style.Center),
									style.Cursor(style.CursorPointer),
									style.Hover(style.Background(pal.SurfaceHover)),
									components.HoverTransition,
									components.PressScale(0.92),
								).
								Label(steerLbl)
							steerBtn.Children(func() {
								ui.Icon(icons.arrowUp).Style(style.FontSize(12), style.TextColor(steerCol))
							})
							steerBtn.OnClick(func() {
								a.steerQueuedMessage(pane, tab, t, idx)
								a.Sync()
							})
						}
						components.IconButton(pal, a.t("chat.queueEdit"), icons.edit, false).
							Key("qm-edit-" + qm.ID).
							OnClick(func() {
								a.editQueuedMessage(tab, t, idx)
								a.Sync()
							})
						components.IconButton(pal, a.t("chat.queueRemove"), icons.closeX, false).
							Key("qm-rm-" + qm.ID).
							OnClick(func() {
								a.removeQueuedMessage(t, idx)
								a.markChat()
							})
					})
				})
			}
		})
	})
}

func (a *App) renderComposer(pal components.Palette, pane *ChatPane, tab *ChatTab, t *Thread) {
	c := ui.Current()
	composerSig := tab.ensureComposerSig()
	ui.Watch(composerSig.Get, func(v, _ string) {
		tab.ComposerInput = v
	})
	dragOverSig := ui.NewSignal(false)

	ui.Column().
		Style(style.Width(style.Fill), style.Padding(8, 22, 16, 22), style.Align(style.Center), style.NoShrink(true)).
		Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.MaxWidth(740), style.Gap(8)).Children(func() {
				ui.Dynamic(func() {
					a.trackChat(&t.turnRev)
					_ = a.sig.locale.Get()
					isRunning, _ := threadActiveRun(t)
					ui.Dynamic(func() {
						trackRev(&t.goalRev)
						a.renderGoal(pal, pane, tab, t)
					})
					if len(t.tasks) > 0 {
						a.renderAgentTasks(pal, pane, tab, t)
					}
					if tab.edit != nil {
						ui.Row().Key("editing-"+pane.ID+"-"+tab.ID).Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
							ui.Icon(icons.edit).Style(style.FontSize(13), style.TextColor(pal.TextMuted))
							ui.Text(a.t("chat.editing")).Style(style.Grow(1), style.MinWidth(0), style.FontSize(12), style.TextColor(pal.TextSecondary))
							components.GhostButton(pal, a.t("rename.cancel"), icons.closeX, pal.TextMuted, false).Key("cancel-edit-" + pane.ID + "-" + tab.ID).OnClick(func() { a.finishMessageEdit(tab) })
						})
					}
					if h := tab.pendingSwitch; h != nil {
						ui.Row().Key("pending-switch-"+pane.ID+"-"+tab.ID).Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
							renderProviderIcon(h.target, 13, pal)
							ui.Text(a.tf("handoff.pending", map[string]any{"agent": providerDisplayName(h.target)})).Style(style.Grow(1), style.MinWidth(0), style.FontSize(12), style.SingleLine(true), style.TextColor(pal.TextSecondary))
							components.GhostButton(pal, a.t("handoff.preview"), nil, pal.TextSecondary, false).Key("peek-" + pane.ID + "-" + tab.ID).OnClick(func() { a.peekSwitch(h) })
							components.GhostButton(pal, a.t("handoff.cancelSwitch"), icons.closeX, pal.TextMuted, false).Key("cancel-" + pane.ID + "-" + tab.ID).OnClick(func() { tab.pendingSwitch = nil; a.markChat() })
						})
					}
					if card, _ := t.findQuestion(""); card != nil {
						components.GhostButton(pal, a.t("chat.goToQuestion"), icons.listChecks, pal.Warning, false).
							Key("jump-question-" + pane.ID + "-" + tab.ID).OnClick(func() { tab.revealQuestion(pane, t, "") })
					}
					if len(t.Queue) > 0 {
						a.renderQueueStrip(pal, pane, tab, t, isRunning)
					}
					if len(tab.QuotedRefs) > 0 || len(tab.MentionChips) > 0 {
						ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
							for _, ref := range tab.QuotedRefs {
								r := ref
								components.RemovableChip(pal, "quote-"+tab.ID+"-"+r, "@"+r, icons.closeX).
									OnClick(func() {
										a.removeQuoteRefFromTab(tab, r)
										a.markChat()
									})
							}
							a.renderMentionChips(pal, tab)
						})
					}
				})

				ui.Dynamic(func() {
					_ = a.sig.locale.Get()
					a.renderMissingProviderBanner(pal, pane, tab, t)
					a.renderPluginSlot(pal, sdui.SlotChatBanner, "chat-banner-"+pane.ID+"-"+tab.ID, t.ID)
					a.renderGoalFallback(pal, pane, tab, t)
					a.renderSlashCommandMenu(pal, pane, tab, t, composerSig)
					a.renderMentionMenu(pal, pane, tab, t, composerSig)
				})

				surface := components.ComposerSurface(pal).
					Style(style.Dynamic(func() style.Attr {
						if dragOverSig.Get() {
							return style.Of(style.BorderWidth(1.5), style.BorderColor(pal.PrimaryBg))
						}
						return style.Attr{}
					})).
					OnFileDrop(func(dropped []string) {
						dragOverSig.Set(false)
						if len(dropped) > 0 {
							a.addAttachmentPathsToTab(tab, dropped)
							a.markChat()
						}
					}).
					OnFileDragOver(func(over bool) {
						dragOverSig.Set(over)
					})

				surfaceSize := surface.Size()
				// Read the width in the affected controls only. Rebuilding the entire toolbar
				// after layout can interrupt clicks on unrelated buttons.
				compactGoal := func() bool {
					return agent.IsGoalCommand(agent.Provider(t.Provider), composerSig.Get()) && surfaceSize.Get().Width < 560
				}
				surface.Children(func() {
					ui.Show(dragOverSig, func() {
						ui.Row().Style(style.Width(style.Fill), style.Padding(4, 6), style.Radius(8), style.Background(pal.SurfaceMuted), style.Gap(6), style.Align(style.Center)).Children(func() {
							ui.Icon(icons.paperclip).Style(style.FontSize(12), style.TextColor(pal.TextSecondary))
							ui.Text(func() string {
								_ = a.sig.locale.Get()
								return a.t("chat.dropToAttach")
							}).Style(style.FontSize(12), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text), style.SingleLine(true))
						})
					})

					ui.Dynamic(func() {
						_ = a.sig.chatRev.Get()
						a.renderAttachmentStrip(pal, "comp-att-"+tab.ID, tab.Attachments, true, func(rmID string) {
							a.removeAttachmentFromTab(tab, rmID)
							a.markChat()
						})
					})

					var area *ui.TextAreaElement
					area = ui.TextAreaBase(a.goalEditorText(tab, t, composerSig)).
						Placeholder(func() string {
							a.trackChat(&t.turnRev)
							_ = a.sig.locale.Get()
							if agent.IsGoalCommand(agent.Provider(t.Provider), composerSig.Get()) {
								return a.t("goal.placeholder")
							}
							switch {
							case func() bool { r, _ := threadActiveRun(t); return r && !t.monitoringTasks() }():
								return a.t("chat.composerPlaceholderRunning")
							case t.isQuickChat():
								return a.t("chat.composerPlaceholderQuick")
							case t.isMainRepo():
								if r := a.repoByID(t.RepoID); r != nil && r.NonGit {
									return a.t("chat.composerPlaceholderFolder")
								}
								return a.t("chat.composerPlaceholderMainRepo")
							default:
								return a.t("chat.composerPlaceholder")
							}
						}).
						Lines(2, 5).
						OnPaste(func(text string) bool {
							ok := a.handleComposerPaste(c, tab, text)
							if ok {
								a.markChat()
							}
							return ok
						}).
						OnTextKey(func(k ui.TextKey) bool {
							if k.Key == ui.KeyUp && k.Mods == 0 && composerSig.Peek() == "" && len(tab.Attachments) == 0 && len(tab.QuotedRefs) == 0 {
								return a.beginMessageEdit(pane, tab, t, a.editableMessage(tab, t))
							}
							if k.Key != ui.KeyEnter {
								return false
							}
							if k.Mods == ui.Cmd {
								selStart, selEnd := area.TextSelection()
								area.ReplaceText(selStart, selEnd, "\n")
								return true
							}
							if k.Mods == ui.Cmd|ui.Shift {
								tab.ComposerInput = composerSig.Peek()
								if strings.TrimSpace(tab.ComposerInput) != "" || len(tab.Attachments) > 0 {
									a.steerMessageInTab(pane, tab)
									a.Sync()
								}
								return true
							}
							if k.Mods != 0 {
								return false
							}
							tab.ComposerInput = composerSig.Peek()
							if strings.TrimSpace(tab.ComposerInput) != "" || len(tab.Attachments) > 0 {
								a.sendMessageInTab(pane, tab)
								a.Sync()
							}
							return true
						})
					ui.Watch(func() *messageEdit {
						_ = a.sig.chatRev.Get()
						return tab.edit
					}, func(edit, prev *messageEdit) {
						if edit != nil && edit != prev {
							// The editor applies the replacement draft before it can place the caret.
							c.Post(func() {
								if tab.edit != edit || !area.Valid() {
									return
								}
								area.Focus()
								end := len([]rune(edit.target.Text))
								area.SetTextSelection(end, end)
							})
						}
					})
					area.Key("comp-"+tab.ID).
						Label(a.t("chat.composerPlaceholder")).
						Style(style.PlaceholderColor(pal.TextMuted), style.FontSize(13), style.TextColor(pal.Text), style.Width(style.Fill))

					ui.Dynamic(func() {
						a.trackChat(&t.turnRev)
						_ = a.sig.panesRev.Get()
						_ = a.sig.overlayRev.Get()
						_ = a.sig.locale.Get()
						isRunning, liveMsg := threadActiveRun(t)
						prov, model, effort, mode := tab.composerAgent(t)
						_, cliInstalled := a.isCLIInstalled(prov)
						if !cliInstalled && a.providerRegistered(prov) {
							a.renderAgentUnavailable(pal, prov)
						}

						compact := len(a.Panes) > 1
						ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(8)).Children(func() {
							ui.Row().Style(style.Gap(4), style.Align(style.Center)).Children(func() {
								components.IconButton(pal, a.t("chat.attachFiles"), icons.paperclip, len(tab.Attachments) > 0).
									Key("comp-attach-" + tab.ID).
									OnClick(func() {
										a.focusPane(pane)
										a.openAttachmentPickerForTab(tab)
									})
								trackRev(&t.sessionRev)
								if a.canShowGoalToggle(tab, t) {
									a.renderGoalToggle(pal, pane, tab, t, t.Provider, composerSig, area, surface)
								}
								ui.Dynamic(func() {
									label := a.t("chat.terminal")
									var button ui.Element
									if compactGoal() {
										button = components.IconButton(pal, label, icons.terminal, tab.ShowTray).Tooltip(label)
									} else {
										button = components.GhostButton(pal, label, icons.terminal, pal.TextMuted, tab.ShowTray)
									}
									button.Key("comp-term-" + tab.ID).OnClick(func() {
										a.focusPane(pane)
										a.toggleTerminalTrayForTab(tab)
										a.markChat()
									})
								})
								modelLbl := a.composerModelLabel(prov, model, effort, compact) + a.speedSuffix(*tab.composerTier(t))
								modelWrap := ui.Box().Key("comp-mdl-" + tab.ID)
								modelWrap.Children(func() {
									active := a.ModelPicker.Open && a.ModelPicker.TabID == tab.ID
									brandGhostButton(pal, modelLbl+" ▾", prov, active).
										Key("comp-mdl-btn-" + tab.ID).
										OnClick(func() {
											a.focusPane(pane)
											anchor := modelWrap.Bounds()
											if top := surface.Bounds().Y; top >= 240 {
												anchor.Y = top
											}
											a.openModelPicker(pane, tab, false, prov, expandHome(t.WorktreePath), anchor)
										})
								})
								if !compact {
									modeOpt := a.permissionModeOption(prov, mode)
									modeLbl := a.permissionLabel(modeOpt)
									modeCol := pal.TextMuted
									if modeOpt.Danger {
										modeCol = pal.Danger
									}
									modeWrap := ui.Box().Key("comp-mode-" + tab.ID)
									modeWrap.Children(func() {
										active := a.SimplePicker.Open && a.SimplePicker.Kind == "mode" && a.SimplePicker.TabID == tab.ID
										components.GhostButton(pal, modeLbl+" ▾", icons.shield, modeCol, active).
											Key("comp-mode-btn-" + tab.ID).
											OnClick(func() {
												a.focusPane(pane)
												a.openSimplePicker("mode", pane, tab, modeWrap.Bounds())
											})
									})
									if a.threadHasGitDiffs(t) {
										components.GhostButton(pal, "@git-diff", nil, pal.TextMuted, false).
											Key("comp-gitdiff-" + tab.ID).
											OnClick(func() {
												a.focusPane(pane)
												a.addQuoteRefToTab(tab, "git-diff")
												a.markChat()
											})
									}
									a.renderPluginSlotInline(pal, sdui.SlotChatComposerToolbar, "comp-slot-"+pane.ID+"-"+tab.ID, t.ID)
								}
							})

							ui.Dynamic(func() {
								hasDraft := strings.TrimSpace(composerSig.Get()) != "" || len(tab.Attachments) > 0
								goalDraft := agent.IsGoalCommand(agent.Provider(t.Provider), composerSig.Peek())
								busy := isRunning && (goalDraft || !(hasDraft && t.monitoringTasks()))
								ui.Row().Style(style.Gap(6), style.Align(style.Center), style.NoShrink(true)).Children(func() {
									if busy && hasDraft && cliInstalled {
										submitLabel := a.t("chat.send")
										if !codexGoalCommand(t, composerSig.Peek()) {
											submitLabel = a.t("chat.queue")
										}
										if !goalDraft {
											components.GhostButton(pal, a.t("chat.steer"), icons.arrowUp, pal.Warning, false).
												Key("comp-steer-" + tab.ID).
												OnClick(func() {
													a.steerMessageInTab(pane, tab)
													a.Sync()
												})
										}
										components.PrimaryButton(pal, submitLabel, icons.send).
											Key("comp-queue-" + tab.ID).
											OnClick(func() {
												a.sendMessageInTab(pane, tab)
												a.Sync()
											})
										components.IconButton(pal, a.t("chat.stop"), icons.stopSquare, false).
											Key("comp-stop-icon-" + tab.ID).
											OnClick(func() {
												a.focusPane(pane)
												a.stopThreadRun(t, liveMsg)
												a.Sync()
											})
										return
									}
									if busy {
										components.PrimaryButton(pal, a.t("chat.stop"), icons.stopSquare).
											Key("comp-stop-" + tab.ID).
											OnClick(func() {
												a.focusPane(pane)
												a.stopThreadRun(t, liveMsg)
												a.Sync()
											})
										return
									}
									if !cliInstalled {
										return
									}
									if !compact && !compactGoal() {
										components.Keycap(pal, "↵", false)
									}
									components.PrimaryButton(pal, a.t("chat.send"), icons.send).
										Key("comp-send-" + tab.ID).
										OnClick(func() {
											a.sendMessageInTab(pane, tab)
											a.Sync()
										})
								})
							})
						})
					})
				})
			})
		})
}

// renderMissingProviderBanner shows a calm, read-only fallback notice above
// the composer when a historical thread belongs to an agent plugin that is
// currently not installed or disabled, while keeping all history & diffs visible.
func (a *App) renderMissingProviderBanner(pal components.Palette, pane *ChatPane, tab *ChatTab, t *Thread) {
	if t == nil || t.Provider == "" || a.providerRegistered(t.Provider) {
		return
	}
	components.Card(pal).Key("missing-prov-"+pane.ID+"-"+tab.ID).Style(
		style.Width(style.Fill),
		style.Background(pal.WarningBg),
		style.BorderWidth(1),
		style.BorderColor(pal.Border),
		style.Padding(10, 12),
		style.Gap(8),
	).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(10), style.Wrap(true)).Children(func() {
			ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Gap(8), style.Align(style.Start)).Children(func() {
				ui.Icon(icons.alertCircle).Style(style.FontSize(14), style.TextColor(pal.Warning), style.NoShrink(true))
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
					ui.Text(a.tf("chat.missingProviderTitle", map[string]any{"agent": a.providerDisplayName(t.Provider)})).
						Style(style.FontSize(12), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text))
					ui.Text(a.t("chat.missingProviderBody")).
						Style(style.FontSize(11), style.TextColor(pal.TextSecondary))
				})
			})
			ui.Row().Style(style.Gap(6), style.Align(style.Center), style.NoShrink(true)).Children(func() {
				if _, isMigrated := agent.LookupOfficialMigratedAgent(agent.Provider(t.Provider)); isMigrated && a.Plugins != nil {
					components.PrimaryButton(pal, a.t("chat.missingProviderInstall"), icons.arrowDown).
						Key("missing-prov-install-" + pane.ID + "-" + tab.ID).
						OnClick(func() {
							a.focusPane(pane)
							a.openPluginInstallForProvider(t.Provider)
						})
				}
				if len(a.selectableAgents()) > 0 {
					components.SecondaryButton(pal, a.t("chat.missingProviderHandoff"), icons.arrowRight).
						Key("missing-prov-handoff-" + pane.ID + "-" + tab.ID).
						OnClick(func() {
							a.focusPane(pane)
							a.openHandoff(t, handoffContinue)
						})
				}
				components.GhostButton(pal, a.t("cli.openAgentSettings"), icons.sliders, pal.Text, false).
					Key("missing-prov-settings-" + pane.ID + "-" + tab.ID).
					OnClick(func() {
						a.focusPane(pane)
						a.SettingsSearch = ""
						a.SettingsSection = settingsSecPlugins
						a.OpenSettings()
						a.Sync()
					})
			})
		})
	})
}

// insertNewlineAtCaret splices "\n" at the last known selection when the text
// length matches the previous frame, or appends "\n" at the end otherwise, and
// returns the new text plus the rune offset right after the inserted newline.
func insertNewlineAtCaret(text string, selStart, selEnd, lastLen int) (string, int) {
	runes := []rune(text)
	if len(runes) == lastLen && selStart >= 0 && selEnd >= selStart && selEnd <= len(runes) {
		out := make([]rune, 0, len(runes)-(selEnd-selStart)+1)
		out = append(out, runes[:selStart]...)
		out = append(out, '\n')
		out = append(out, runes[selEnd:]...)
		return string(out), selStart + 1
	}
	return text + "\n", len(runes) + 1
}
