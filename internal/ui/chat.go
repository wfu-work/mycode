package mycodeui

import (
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"

	"mycode/internal/agent"
	"mycode/internal/components"
	"mycode/internal/contract/sdui"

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

	tok := components.MesoSettingsTokens()
	ui.Column().Key(pane.ID).Style(
		style.Width(style.Fill),
		style.Height(style.Fill),
		style.Background(func() style.Color {
			if a.sig.floatingCanvas.Get() {
				return pal.Stage
			}
			return pal.Background
		}),
	).Children(func() {
		ui.Dynamic(func() {
			_ = a.sig.tabsRev.Get()
			_ = a.sig.panesRev.Get()
			_ = a.sig.sidebarHidden.Get()
			_ = a.sig.showDiff.Get()
			_ = a.sig.floatingCanvas.Get()
			_ = a.sig.locale.Get()
			a.renderTabBar(pal, pane, pane == a.focusedPane(), topLeft, topRight, dropIndicatorSig)
		})

		ui.Box().Key("pane-card-shell-"+pane.ID).Style(
			style.Grow(1),
			style.Width(style.Fill),
			style.MinHeight(0),
			style.Dynamic(func() style.Attr {
				if !a.sig.floatingCanvas.Get() {
					return style.Padding(0)
				}
				padL := float32(0)
				if topLeft && a.sig.sidebarHidden.Get() {
					padL = floatingCardInset
				} else if !topLeft {
					padL = floatingCardSplitHalfGap
				}
				padR := floatingCardInset
				if a.sig.rightPanelVisible.Get() && !a.sig.rightPanelExpanded.Get() {
					padR = floatingCardSplitHalfGap
				} else if !topRight {
					padR = floatingCardSplitHalfGap
				}
				padB := floatingCardInset
				if a.sig.bottomTermVisible.Get() {
					padB = floatingCardSplitHalfGap
				}
				return style.Padding(0, padR, padB, padL)
			}),
		).Children(func() {
			bodyWrap := ui.Box().Key("pane-body-"+pane.ID).Style(
				style.Width(style.Fill),
				style.Height(style.Fill),
				style.Dynamic(func() style.Attr {
					if !a.sig.floatingCanvas.Get() {
						return style.Of(
							style.Background(pal.Background),
							style.Radius(0),
							style.BorderWidth(0),
						)
					}
					return style.Of(
						style.Background(pal.Background),
						style.Radius(floatingCardRadius),
						style.BorderWidth(0.5),
						style.BorderColor(tok.FrameRim),
						style.Overflow(style.Clip),
					)
				}),
			)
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

						scrollWrapHovered := ui.NewSignal(false)
						scrollWrap := ui.Box().Style(style.Grow(1), style.Width(style.Fill)).OnHover(func(in bool) {
							scrollWrapHovered.Set(in)
						})
						wrapSize := scrollWrap.Size()
						history := ui.NewMemo(func() transcriptRange {
							a.trackChat(&t.outputRev)
							return transcriptBounds(t.Messages)
						})
						hasMessages := ui.NewMemo(func() bool { return history.Get().count != 0 })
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
									a.trackChat(&t.turnRev)
									_ = history.Get()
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
								list.FollowEnd().Scrollbars(false).Key("scroll-" + tab.ID).TrackScroll(st)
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
								var previous transcriptRange
								ui.Effect(func() {
									a.trackChat(&t.turnRev)
									next := history.Get()
									if tab.ForceScrollBottom {
										st.ScrollTo(0, math.MaxFloat32)
										list.ScrollToEnd()
										tab.ForceScrollBottom = false
									} else {
										previous.restoreReader(list, t.Messages)
									}
									previous = next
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
									st.ScrollTo(0, math.MaxFloat32)
									if pane.chatList != nil {
										pane.chatList.ScrollToEnd()
									}
								})
							})

							components.SlimVerticalScrollbar(pal, "chat-slim-bar-"+tab.ID, st, func() float32 {
								return wrapSize.Get().Height
							}, scrollWrapHovered)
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
		style.Enter(style.Opacity(0), style.Scale(0.98)),
		style.Exit(style.Opacity(0)),
		ui.Animate(&ui.Transition{
			Animation:    components.AnimSpring,
			Position:     true,
			Size:         true,
			Opacity:      true,
			Pose:         true,
			ExitDuration: 100 * time.Millisecond,
			ExitEase:     ui.EaseIn,
		}),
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

func scrollHeaderShadow(_ components.Palette) style.BoxShadow {
	return style.BoxShadow{
		X:      0,
		Y:      4,
		Blur:   10,
		Spread: -4,
		Color:  style.LightDark(style.RGBA(0, 0, 0, 0.042), style.RGBA(0, 0, 0, 0.18)),
	}
}

func (a *App) renderTabBar(pal components.Palette, pane *ChatPane, isFocused, topLeft, topRight bool, dropIndicatorSig *ui.Signal[int]) {
	floating := a.FloatingCanvas
	c := ui.Current()
	bar := c.TitleBar().Get()
	barH := max(float32(34), bar.Height)
	padL := float32(8)
	if floating {
		padL = 4
	}
	if topLeft && a.SidebarHidden {
		if bar.Left > 0 {
			padL = bar.Left + 8
		} else if floating {
			padL = floatingCardInset
		}
	}
	padR := float32(8)
	if floating && topRight && !a.isRightPanelVisible() {
		padR = floatingCardInset
	}
	if topRight && bar.Right > 0 && !a.isRightPanelVisible() {
		padR = max(padR, bar.Right+8)
	}

	activeTab := pane.currentTab()
	if a.isSidebarNavPluginTab(activeTab) && len(a.Panes) == 1 {
		// Sidebar navigation plugin pages (e.g. Scheduled Tasks) use the same clean
		// borderless draggable chrome strip as Plugin Center — no chat tab bar or telemetry status strip.
		chromeH := max(float32(28), bar.Height-6)
		chromeBg := pal.Background
		if floating {
			chromeBg = pal.Stage
			if !a.SidebarHidden {
				chromeH = floatingCardInset
			} else {
				chromeH = max(float32(34), bar.Height)
			}
		}
		chromePadL := float32(16)
		if topLeft && a.SidebarHidden && bar.Left > 0 {
			chromePadL = bar.Left + 10
		}
		ui.Row().Key("tab-bar-"+pane.ID).DragWindow().Style(
			style.Width(style.Fill),
			style.Height(chromeH),
			style.Padding(0, 16, 0, chromePadL),
			style.Background(chromeBg),
			style.Align(style.Center),
			style.NoShrink(true),
		).Children(func() {
			if topLeft && a.SidebarHidden {
				components.IconButton(pal, a.t("tab.toggleSidebarLabel"), icons.panelLeft, false).
					Key("show-sidebar-" + pane.ID).
					OnClick(func() {
						a.SidebarHidden = false
						a.markTabs()
						a.markSidebar()
					})
			}
		})
		return
	}

	hasSubheader := activeTab != nil && !activeTab.isPluginTab() && a.threadByID(activeTab.ThreadID) != nil
	var pageScroll *ui.ScrollState
	if activeTab != nil && !hasSubheader {
		pageScroll = activeTab.ensurePageScroll()
	}

	barBg := pal.Background
	if floating {
		barBg = pal.Stage
	}

	tabBar := ui.Row().Key("tab-bar-"+pane.ID).
		Style(
			style.Height(barH),
			style.Padding(0, padR, 0, padL),
			style.Background(barBg),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Gap(8),
			style.NoShrink(true),
			style.ZIndex(3),
			style.Shadow(func() style.BoxShadow {
				if !floating && pageScroll != nil && pageScroll.Y() > 4 {
					return scrollHeaderShadow(pal)
				}
				return style.BoxShadow{}
			}),
			components.HoverTransition,
		).
		DragWindow()

	// Dropping a dragged session header from another split pane merges it into this pane.
	tabBar.OnDragOver(func(payload tabDragPayload, over bool) {
		if !over {
			dropIndicatorSig.Set(-1)
		}
	})
	tabBar.OnDrop(func(payload tabDragPayload, _ ui.Point) {
		dropIndicatorSig.Set(-1)
		if payload.PaneID == pane.ID {
			return
		}
		a.applyTabDrop(tabDropAction{
			SrcPaneID: payload.PaneID,
			SrcTabID:  payload.TabID,
			DstPaneID: pane.ID,
			InsertIdx: len(pane.Tabs),
		})
	})

	tabBar.Children(func() {
		pane.LastTabCount = len(pane.Tabs)
		pane.tabEls = make([]ui.Element, len(pane.Tabs))

		ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Gap(6), style.Align(style.Center)).Children(func() {
			if topLeft && a.SidebarHidden {
				components.IconButton(pal, a.t("tab.toggleSidebarLabel"), icons.panelLeft, false).
					Key("show-sidebar-" + pane.ID).
					OnClick(func() {
						a.SidebarHidden = false
						a.markTabs()
						a.markSidebar()
					})
			}

			if activeTab := pane.currentTab(); activeTab != nil {
				a.renderActivePaneHeader(pal, pane, activeTab, pane.ActiveTab, isFocused)
			}
		})

		ui.Row().Style(style.Gap(4), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			if activeTab := pane.currentTab(); activeTab != nil && activeTab.isPluginTab() {
				scopeKey := pane.ID + ":" + activeTab.ID + ":page:" + activeTab.PluginID + ":" + activeTab.PluginRoute
				components.IconButton(pal, a.t("diff.refresh"), icons.refresh, false).
					Key("plugin-tab-refresh-" + pane.ID + "-" + activeTab.ID).
					Tooltip(a.t("diff.refresh")).
					OnClick(func() {
						a.reloadPluginView(scopeKey)
					})
			}
			if len(a.Panes) > 1 {
				components.IconButton(pal, a.t("tab.closeSplitLabel"), icons.closeX, false).
					Key("close-split-" + pane.ID).
					OnClick(func() {
						a.mergePane(pane)
					})
			}
			if topRight {
				a.renderPluginSlotInline(pal, sdui.SlotTopBarRightActions, "topbar-right", a.ActiveThreadID)

				// Keep the header uncluttered when the top-right pane is narrow.
				ui.Show(func() bool { return len(a.Panes) == 1 || tabBar.Size().Get().Width >= 320 }, func() {
					if active := a.activeThread(); active != nil && a.threadHasGitDiffs(active) {
						type diffBtnSummary struct {
							count   int
							added   int
							deleted int
							locale  string
						}
						ui.DynamicOn(func() diffBtnSummary {
							_ = a.sig.diffRev.Get()
							trackRev(&active.filesRev)
							add, del := active.diffStats()
							return diffBtnSummary{
								count:   len(active.Files),
								added:   add,
								deleted: del,
								locale:  a.sig.locale.Get(),
							}
						}, func(sum diffBtnSummary) {
							count := sum.count
							diffLbl := a.tf("tab.diffCount", map[string]any{"count": count})
							diffTip := a.tf("tab.diffTooltip", map[string]any{"count": count})
							if sum.added > 0 || sum.deleted > 0 {
								diffTip = a.tf("tab.diffTooltipStats", map[string]any{
									"count":   count,
									"added":   sum.added,
									"deleted": sum.deleted,
								})
							}
							iconCol := pal.IconMuted
							numCol := pal.TextSecondary
							if count > 0 {
								iconCol = pal.TextSecondary
								numCol = pal.Text
							}
							ui.Row().Style(style.Align(style.Center), style.Gap(2), style.NoShrink(true)).Children(func() {
								ui.Box().Style(style.Width(1), style.Height(12), style.Background(pal.BorderSubtle), style.NoShrink(true))
								diffBtn := ui.ButtonBase().
									Key("toggle-diff-btn").
									Label(diffLbl).
									Tooltip(diffTip).
									Style(
										style.Height(24),
										style.Padding(0, 8),
										style.Radius(components.RadiusPill),
										style.Gap(5),
										style.Align(style.Center),
										style.Justify(style.Center),
										style.NoShrink(true),
										style.BorderWidth(1),
										style.Cursor(style.CursorPointer),
										style.Dynamic(func() style.Attr {
											_ = a.sig.diffRev.Get()
											_ = a.sig.rightPanelRev.Get()
											rpTab := a.activeRightPanelTab()
											isOpen := a.sig.rightPanelVisible.Get() && !a.isRightPanelLauncherVisible() && rpTab != nil && rpTab.Kind == RightPanelDiff
											if isOpen {
												return style.Of(
													style.Background(pal.SurfaceActive),
													style.BorderColor(pal.BorderStrong),
													style.Shadow(style.BoxShadow{Y: 1, Blur: 2, Color: pal.ShadowSoft}),
												)
											}
											return style.Of(
												style.Background(style.Transparent),
												style.BorderColor(style.Transparent),
												style.Hover(style.Background(pal.SurfaceHover)),
											)
										}),
										components.PressScale(0.96),
										components.HoverTransition,
									).
									OnClick(func() {
										a.toggleDiffPanel()
										a.markDiff()
										a.markTabs()
									})
								diffBtn.Children(func() {
									ui.Icon(icons.gitDiff).Style(style.FontSize(14), style.TextColor(iconCol), style.NoShrink(true))
									ui.Text(strconv.Itoa(count)).ContentTransition(ui.ContentTransition{Numeric: true}).Style(
										style.FontSize(11.5),
										style.FontWeight(components.WeightRegular),
										style.FontFeatures(components.TabularNums),
										style.TextColor(numCol),
										style.SingleLine(true),
									)
								})
							})
						})
					}
				})

				a.renderQuotaPopover(pal)
				a.renderTopBarMenuTrigger(pal, pane)

				ui.Show(func() bool { return !a.sig.rightPanelVisible.Get() }, func() {
					a.renderTaskOverviewTrigger(pal, "task-overview-btn")
					components.IconButton(pal, a.t("rightPanel.toggle"), icons.panelRight, false).
						Key("toggle-right-panel-btn").
						Tooltip(a.t("rightPanel.toggleShortcut")).
						OnClick(func() {
							a.ToggleRightPanel()
						})
				})
			}
		})
	})
}

func (a *App) renderActivePaneHeader(pal components.Palette, pane *ChatPane, tab *ChatTab, tabIdx int, paneFocused bool) {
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

	var prefixRepo string
	if th != nil && !th.isQuickChat() {
		if repo := a.repoByID(th.RepoID); repo != nil {
			prefixRepo = strings.TrimSpace(repo.Name)
		}
	} else if th == nil && !tab.isPluginTab() && tab.NewSessionMode != NewSessionQuick {
		if tab.NewRepoIdx >= 0 && tab.NewRepoIdx < len(a.Repos) {
			prefixRepo = strings.TrimSpace(a.Repos[tab.NewRepoIdx].Name)
		}
	}

	accentColor := tabColorAt(tab.ColorIdx)
	draggingSig := ui.NewSignal(false)

	hdrAttrs := []style.Attr{
		style.Height(28),
		style.Padding(0, 6),
		style.Gap(5),
		style.Align(style.Center),
		style.Shrink(1),
		style.MinWidth(0),
		style.Radius(7),
		style.Dynamic(func() style.Attr {
			if draggingSig.Get() {
				return style.Of(
					style.Opacity(0.4),
					style.Background(pal.Surface),
					style.BorderWidth(1),
					style.BorderColor(pal.BorderStrong),
				)
			}
			return components.HoverTransition
		}),
	}
	if paneFocused && len(a.Panes) > 1 {
		hdrAttrs = append(hdrAttrs, style.Background(pal.SurfaceMuted.Alpha(0.7)))
	}

	hdrBox := ui.Row().Key(tab.ID).
		Group().
		Style(hdrAttrs...)
	if tabIdx >= 0 && tabIdx < len(pane.tabEls) {
		pane.tabEls[tabIdx] = hdrBox
	}

	hdrBox.Children(func() {
		prefixBtn := ui.ButtonBase().Key("prefix-"+tab.ID).
			Style(
				style.Height(style.Fill),
				style.Gap(6),
				style.Align(style.Center),
				style.Justify(style.Start),
				style.NoShrink(true),
				style.Cursor(style.CursorPointer),
			).
			Drag(tabDragPayload{PaneID: pane.ID, TabID: tab.ID}).
			OnDragging(func(dragging bool) {
				draggingSig.Set(dragging)
				if dragging && a.TabMenu.Open {
					a.closeTabContextMenu()
				}
			}).
			OnClick(func() {
				pane.ActiveTab = tabIdx
				a.focusPane(pane)
				a.setThreadUnread(a.threadByID(tab.ThreadID), false)
			}).
			OnPointer(func(ev ui.PointerEvent) {
				if ev.Kind == ui.PointerPress && ev.Button == 1 {
					a.openTabContextMenu(pane, tab, hdrBox.Bounds())
				}
			})
		prefixBtn.Children(func() {
			if accentColor != style.Transparent {
				ui.Box().Style(style.Width(7), style.Height(7), style.Radius(components.RadiusPill), style.Background(accentColor), style.NoShrink(true))
			}
			if tab.isPluginTab() {
				ui.Icon(a.pluginTabIcon(tab)).Style(style.FontSize(14), style.TextColor(pal.TextSecondary), style.NoShrink(true))
			} else if th == nil {
				ui.Icon(icons.chatIcon).Style(style.FontSize(14), style.TextColor(pal.IconMuted), style.NoShrink(true))
			} else {
				a.renderProviderIcon(th.Provider, 14, pal)
			}
			if len(a.Panes) == 1 && prefixRepo != "" && prefixRepo != title.Get() {
				ui.Text(prefixRepo).Style(
					style.FontSize(12.5),
					style.FontWeight(components.WeightRegular),
					style.TextColor(pal.TextMuted),
					style.SingleLine(true),
					style.NoShrink(true),
				)
				ui.Text("/").Style(
					style.FontSize(12),
					style.TextColor(pal.TextMuted),
					style.Opacity(0.55),
					style.SingleLine(true),
					style.NoShrink(true),
				)
			}
		})

		ui.Dynamic(func() {
			if a.sig.inlineTitleActive != nil {
				_ = a.sig.inlineTitleActive.Get()
			}
			if a.isInlineEditingTopBar(pane, tab) && a.sig.inlineTitleDraft != nil {
				sawFocus := false
				in := ui.TextInputBase(a.sig.inlineTitleDraft).
					Placeholder(a.t("rename.placeholder")).
					OnSubmit(func() {
						a.commitInlineRenameTopBar()
					}).
					OnTextKey(func(k ui.TextKey) bool {
						if k.Key == ui.KeyEscape {
							a.cancelInlineRenameTopBar()
							return true
						}
						return false
					})
				in.Key("topbar-title-inline-input-"+tab.ID).
					Label(a.t("sidebar.sessionEdit")).
					AutoFocus().
					OnFocus(func(focused bool) {
						if focused {
							sawFocus = true
							return
						}
						if sawFocus {
							a.commitInlineRenameTopBar()
						}
					}).
					Style(
						style.Height(24),
						style.Width(220),
						style.MinWidth(140),
						style.MaxWidth(340),
						style.Shrink(1),
						style.Padding(2, 8),
						style.Radius(6),
						style.Background(pal.Background),
						style.BorderWidth(1),
						style.BorderColor(pal.Link),
						style.FontSize(13),
						style.FontWeight(components.WeightMedium),
						style.TextColor(pal.Text),
						style.PlaceholderColor(pal.TextMuted),
					)
				return
			}

			titleAttrs := []style.Attr{
				style.Shrink(1),
				style.MinWidth(0),
				style.Height(24),
				style.Padding(0, 6),
				style.Radius(6),
				style.Align(style.Center),
				style.Justify(style.Start),
				style.Cursor(style.CursorPointer),
				style.Hover(style.Background(pal.SurfaceHover)),
				components.HoverTransition,
			}
			sel := ui.ButtonBase().Key("sel-" + tab.ID).
				Style(titleAttrs...).
				Label(func() string { return "Tab " + title.Get() }).
				Drag(tabDragPayload{PaneID: pane.ID, TabID: tab.ID}).
				OnDragging(func(dragging bool) {
					draggingSig.Set(dragging)
					if dragging && a.TabMenu.Open {
						a.closeTabContextMenu()
					}
				})
			if !tab.isPluginTab() {
				sel.Tooltip(a.t("tab.clickToRename"))
			}
			sel.Children(func() {
				ui.Text(title).Style(
					style.FontSize(13),
					style.FontWeight(components.WeightMedium),
					style.TextColor(pal.Text),
					style.SingleLine(true),
					style.MinWidth(0),
				)
			})
			sel.OnClick(func() {
				wasFocused := paneFocused
				curThread := a.threadByID(tab.ThreadID)
				wasUnread := curThread != nil && curThread.Unread
				pane.ActiveTab = tabIdx
				a.focusPane(pane)
				a.setThreadUnread(curThread, false)
				if !tab.isPluginTab() && !wasUnread && (len(a.Panes) == 1 || wasFocused) {
					a.startInlineRenameTopBar(pane, tab)
				}
			})
			sel.OnPointer(func(ev ui.PointerEvent) {
				if ev.Kind != ui.PointerPress {
					return
				}
				if ev.Button == 1 {
					a.openTabContextMenu(pane, tab, hdrBox.Bounds())
					return
				}
			})
		})

		if th != nil {
			ui.Show(th.watchUnread, func() {
				ui.Box().Style(style.Width(8), style.Height(8), style.Radius(components.RadiusPill), style.Background(pal.Unread), style.NoShrink(true))
			})
			ui.Show(func() bool { return th.watchStatus() == StatusWaiting }, func() {
				ui.Box().Style(style.Width(6), style.Height(6), style.Radius(components.RadiusPill), style.Background(pal.Warning), style.NoShrink(true))
			})
		}

		if tab.isPluginTab() {
			closeBtn := ui.ButtonBase().Key("close-"+tab.ID).
				Style(
					style.Width(20),
					style.Height(20),
					style.Radius(6),
					style.Align(style.Center),
					style.Justify(style.Center),
					style.Cursor(style.CursorPointer),
					style.NoShrink(true),
					style.Hover(style.Background(pal.SurfaceHover)),
					components.HoverTransition,
					components.PressScale(0.9),
				).
				Label(func() string { return "Close " + title.Get() })
			closeBtn.Children(func() {
				ui.Icon(icons.closeX).Style(style.FontSize(11), style.TextColor(pal.TextMuted))
			})
			closeBtn.OnClick(func() {
				a.closeTab(pane, tabIdx)
			})
		}
	})
}

func (a *App) renderThreadSubheader(pal components.Palette, pane *ChatPane, tab *ChatTab, t *Thread) {
	c := ui.Current()
	compact := len(a.Panes) > 1 || a.isRightPanelVisible()
	warning := a.watchOverlap(t, "")
	scrollSt := tab.chatScroll()
	showTUI := tab.showTUI(t)
	ui.Row().Key("thread-subheader-"+pane.ID+"-"+tab.ID).
		Style(
			style.Height(36),
			style.Padding(0, 18),
			style.Background(pal.Background),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Gap(10),
			style.NoShrink(true),
			style.ZIndex(2),
			style.Shadow(func() style.BoxShadow {
				if !showTUI && scrollSt.Y() > 4 {
					return scrollHeaderShadow(pal)
				}
				return style.BoxShadow{}
			}),
			components.HoverTransition,
		).
		Children(func() {
			ui.Row().Style(style.Gap(8), style.Align(style.Center), style.Grow(1), style.MinWidth(0)).Children(func() {
				if badge := strings.TrimSpace(t.SidebarBadge); badge != "" {
					ui.Row().Key("persona-pill-"+t.ID).
						Style(
							style.Padding(3, 8),
							style.Gap(5),
							style.Radius(components.RadiusPill),
							style.Background(pal.Link.Alpha(0.12)),
							style.Align(style.Center),
							style.NoShrink(true),
						).
						Children(func() {
							ui.Icon(icons.bot).Style(style.FontSize(12), style.TextColor(pal.Link))
							ui.Text(badge).Style(
								style.Font(pal.EffectiveMonoFont()),
								style.FontSize(11),
								style.FontWeight(components.WeightMedium),
								style.TextColor(pal.Link),
								style.SingleLine(true),
							)
						})
				}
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
							ui.Icon(icons.chatIcon).Style(style.FontSize(12.5), style.TextColor(pal.IconMuted))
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
						if isNonGit {
							ic = icons.folder
						}
						fg := pal.IconMuted
						lbl := t.Branch
						if isNonGit {
							if repo.isMultiRepo() {
								lbl = repo.Name + " · " + a.tf("sidebar.multiRepoBadge", map[string]any{"count": len(repo.SubRepos)})
							} else if strings.TrimSpace(repo.Name) != "" {
								lbl = repo.Name
							} else {
								lbl = a.t("blank.folderPill")
							}
						} else if lbl == "" && repo != nil {
							ic = icons.folder
							lbl = repo.Name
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
							ui.Icon(icon).Style(style.FontSize(12.5), style.TextColor(color)).ContentTransition(ui.ContentTransition{})
							ui.Text(lbl).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.TextColor(color), style.SingleLine(true))
						})
					})
					branchPill.OnClick(func() {
						c.WriteClipboard(copyText)
						a.markCopied(branchKey)
					})
				}

				ui.Dynamic(func() {
					status := t.watchStatus()
					a.trackChat(&t.turnRev)
					_ = a.sig.locale.Get()
					switch status {
					case StatusWaiting:
						components.StatusPill(pal.WarningBg, pal.Warning, icons.hand, false, a.t("status.waiting"))
					case StatusRunning:
						components.StatusPill(pal.SurfaceMuted, pal.TextMuted, nil, true, func() string {
							a.trackChat(&t.outputRev)
							if t.background != nil && t.background.reconnecting.Load() {
								return a.t("status.reconnecting")
							}
							if compact {
								return a.t("status.running")
							}
							return a.tf("status.runningElapsed", map[string]any{"elapsed": t.Elapsed})
						})
					default:
						if t.isReconciling() {
							components.StatusPill(pal.SurfaceMuted, pal.TextMuted, nil, true, a.t("status.syncing"))
						} else if t.hasPendingRecovery() {
							components.StatusPill(pal.WarningBg, pal.Warning, icons.alertCircle, false, a.t("status.interrupted"))
						} else {
							components.StatusPill(pal.SuccessBg, pal.Success, icons.check, false, a.t("status.ready"))
						}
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
					a.renderEditorDropdown(pal, pane, tab, t, compact)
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
