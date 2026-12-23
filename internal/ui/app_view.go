package mycodeui

import (
	"slices"
	"strings"

	"mycode/internal/components"
	"mycode/internal/i18n"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

func (a *App) resolvePalette() components.Palette {
	c := ui.Current()
	a.applyWindowTheme(c, a.ThemeMode)
	a.applyMotionPolicy(c, a.MotionMode)
	// Scale the entire native UI crisply via MyGo's content zoom so typography,
	// Markdown, DiffView, Ghostty terminals, icons, and fixed-height chrome stay
	// proportionally balanced without text clipping at larger sizes.
	c.SetZoom(float32(a.EffectiveFontSize()) / components.BaseFontSize)

	pal := components.AdaptivePalette()
	pal = a.pluginPatchEngine().ApplyPalette(pal, pal.Dark)
	if a.Win != nil {
		if th := a.pluginPatchEngine().ThemeOverride(); th != nil && strings.TrimSpace(th.AppName) != "" {
			a.Win.SetTitle(strings.TrimSpace(th.AppName))
		} else if name := strings.TrimSpace(a.WorkspaceName); name != "" {
			a.Win.SetTitle(name)
		} else {
			a.Win.SetTitle("MyCode")
		}
	}
	pal.UIFont = a.EffectiveUIFont()
	pal.MonoFont = a.EffectiveMonoFont()
	c.SetTooltipStyle(style.Of(
		style.Radius(8),
		style.Background(pal.Surface),
		style.BorderWidth(1),
		style.BorderColor(pal.Border),
		style.TextColor(pal.Text),
		style.Shadow(style.BoxShadow{Y: 6, Blur: 18, Color: pal.ShadowSoft}),
		components.TooltipTransition,
	))
	lightPal := components.NewPalette(false)
	lightPal.UIFont = pal.UIFont
	lightPal.MonoFont = pal.MonoFont
	uiTheme := components.UITheme(lightPal)
	mdTheme := markdown.DefaultTheme(uiTheme)
	mdTheme.Font = pal.UIFont
	mdTheme.CodeFont = pal.MonoFont
	mdTheme.FontSize = 13.5
	mdTheme.LineHeight = 1.55
	mdTheme.Text = pal.Text
	mdTheme.Muted = pal.TextMuted
	mdTheme.Link = pal.Link
	mdTheme.Code = style.LightDark(style.Hex("#2B5EA7"), style.Hex("#93B4E2"))
	mdTheme.StrongWeight = components.WeightSemibold
	mdTheme.LinkWeight = components.WeightMedium
	for i := range mdTheme.Headings {
		mdTheme.Headings[i].Weight = components.WeightSemibold
	}
	a.MarkdownOpts.Theme = mdTheme
	if a.MarkdownOpts.LoadImage == nil {
		a.MarkdownOpts.LoadImage = a.loadMarkdownImage
	}
	if a.MarkdownOpts.Block == nil {
		a.MarkdownOpts.Block = a.renderMarkdownBlock
	}
	if a.MarkdownOpts.OnLink == nil {
		a.MarkdownOpts.OnLink = a.openMarkdownLink
	}
	if a.MarkdownOpts.LinkMenu == nil {
		a.MarkdownOpts.LinkMenu = a.buildMarkdownLinkMenu
	}
	if a.MarkdownOpts.Preview == nil {
		a.MarkdownOpts.Preview = a.buildMarkdownLinkPreview
	}
	if a.MarkdownOpts.LinkIcon == nil {
		a.MarkdownOpts.LinkIcon = a.markdownLinkIcon
	}
	if a.MarkdownOpts.Resolve == nil {
		a.MarkdownOpts.Resolve = a.resolveMarkdownReference
	}
	if a.MarkdownOpts.CodeLink == nil {
		a.MarkdownOpts.CodeLink = a.resolveCodeLink
	}
	a.installMarkdownDiagramHooks(&a.MarkdownOpts)

	rsTheme := markdown.DefaultTheme(uiTheme)
	rsTheme.Font = pal.UIFont
	rsTheme.CodeFont = pal.MonoFont
	rsTheme.FontSize = 12.5
	rsTheme.LineHeight = 1.55
	rsTheme.Text = pal.TextSecondary
	rsTheme.Muted = pal.TextMuted
	rsTheme.Link = pal.Link
	rsTheme.Code = mdTheme.Code
	rsTheme.StrongWeight = components.WeightMedium
	rsTheme.LinkWeight = components.WeightMedium
	for i := range rsTheme.Headings {
		rsTheme.Headings[i].Weight = components.WeightMedium
	}
	a.ReasoningMDOpts.Theme = rsTheme
	if a.ReasoningMDOpts.LoadImage == nil {
		a.ReasoningMDOpts.LoadImage = a.loadMarkdownImage
	}
	if a.ReasoningMDOpts.Block == nil {
		a.ReasoningMDOpts.Block = a.renderMarkdownBlock
	}
	if a.ReasoningMDOpts.OnLink == nil {
		a.ReasoningMDOpts.OnLink = a.openMarkdownLink
	}
	if a.ReasoningMDOpts.LinkMenu == nil {
		a.ReasoningMDOpts.LinkMenu = a.buildMarkdownLinkMenu
	}
	if a.ReasoningMDOpts.Preview == nil {
		a.ReasoningMDOpts.Preview = a.buildMarkdownLinkPreview
	}
	if a.ReasoningMDOpts.LinkIcon == nil {
		a.ReasoningMDOpts.LinkIcon = a.markdownLinkIcon
	}
	if a.ReasoningMDOpts.Resolve == nil {
		a.ReasoningMDOpts.Resolve = a.resolveMarkdownReference
	}
	if a.ReasoningMDOpts.CodeLink == nil {
		a.ReasoningMDOpts.CodeLink = a.resolveCodeLink
	}
	a.installMarkdownDiagramHooks(&a.ReasoningMDOpts)

	userTheme := markdown.DefaultTheme(uiTheme)
	userTheme.Font = pal.UIFont
	userTheme.CodeFont = pal.MonoFont
	userTheme.FontSize = 13
	userTheme.LineHeight = 1.45
	userTheme.Text = pal.Text
	userTheme.Muted = pal.TextMuted
	userTheme.Link = pal.Link
	userTheme.LinkWeight = 500
	a.UserMDOpts.Theme = userTheme
	if a.UserMDOpts.OnLink == nil {
		a.UserMDOpts.OnLink = a.openMarkdownLink
	}
	if a.UserMDOpts.LinkMenu == nil {
		a.UserMDOpts.LinkMenu = a.buildMarkdownLinkMenu
	}
	if a.UserMDOpts.Preview == nil {
		a.UserMDOpts.Preview = a.buildMarkdownLinkPreview
	}
	if a.UserMDOpts.LinkIcon == nil {
		a.UserMDOpts.LinkIcon = a.markdownLinkIcon
	}
	return pal
}

// View is the top-level MyGo 1.0 retained UI entry point. It runs once when
// the window mounts; all reactive updates flow through signals.
func (a *App) View() {
	c := ui.Current()
	a.testMu.Lock()
	a.uiCtx = c
	a.testMu.Unlock()
	a.windowActive = c.WindowActive()
	ui.Effect(func() {
		if !a.windowActive.Get() && a.pluginUI.popover.Open && !a.isPluginPopoverPinned() {
			a.ClosePluginPopover()
		}
	})
	if loc := strings.TrimSpace(c.Locale()); loc != "" {
		a.lastLocale = i18n.Normalize(loc)
	}
	a.ensureSignals()
	// Push current App fields into signals before binding effects so a View()
	// remount (e.g. on system locale change) never overwrites App fields with
	// stale signal values from before the remount.
	a.syncScalarSignals()
	pal := a.resolvePalette()
	a.bindFieldEffects(c)

	if a.pendingToast != "" {
		msg := a.pendingToast
		a.pendingToast = ""
		c.Toast(msg)
	}

	// Global desktop shortcuts live inside a keyed ui.Dynamic scope so users can
	// customize bindings in Settings -> Shortcuts and have them take effect live.
	ui.Dynamic(func() {
		a.sig.shortcutsRev.Get()
		a.registerGlobalShortcuts()
	})

	ui.Shortcut(0, ui.KeyEscape, func() {
		if a.ShowOnboarding {
			return
		}
		if a.UsageModal.Open {
			if a.UsageModal.ScopeMenuOpen {
				a.UsageModal.ScopeMenuOpen = false
				a.markUsageModal()
			} else {
				a.CloseUsageModal()
			}
			return
		}
		if a.TaskOverview.Open {
			a.CloseTaskOverview()
			return
		}
		if a.pluginUI.popover.Open {
			a.ClosePluginPopover()
			return
		}
		if a.TopBarMenu.Open {
			a.closeTopBarMenu()
			return
		}
		if a.ShowPluginCenter {
			st := a.ensurePluginCenterState()
			if a.CommandPalette.Open || a.Update.ModalOpen || st.installModalOpen.Peek() || st.permModalOpen.Peek() || st.uninstallOpen.Peek() || st.rollbackOpen.Peek() {
				return
			}
			if st.detailModeSig.Peek() != "" {
				a.closePluginDetail()
			} else if strings.TrimSpace(st.searchSig.Peek()) != "" {
				st.searchSig.Set("")
			} else {
				a.ClosePluginCenter()
			}
			return
		}
		if a.isWorkflowPageActive() {
			if a.CommandPalette.Open || a.Update.ModalOpen {
				return
			}
			if a.workflows.library != nil && a.workflows.library.replace != nil {
				a.workflows.library.replace = nil
				bumpSig(a.workflows.rev)
			} else if a.workflows.library != nil && a.workflows.library.manage {
				a.workflows.library.manage = false
				bumpSig(a.workflows.rev)
			} else {
				a.closeWorkflowPage()
			}
			return
		}
		if a.ShowSettings {
			if a.shortcutRecordingID != "" || a.shortcutConflict != nil {
				a.cancelRecordingShortcut()
				return
			}
			if a.CommandPalette.Open || a.Update.ModalOpen || a.MobileQRModalOpen {
				return
			}
			if a.FontPicker.Open {
				a.closeFontPicker()
				a.markOverlays()
			} else if a.LangPicker.Open {
				a.LangPicker.Open = false
				a.markOverlays()
			} else if a.ModelPicker.Open {
				a.closeModelPicker()
				a.markOverlays()
			} else if strings.TrimSpace(a.SettingsSearch) != "" {
				a.SettingsSearch = ""
				a.markSettings()
			} else {
				a.closeSettings()
				a.markScreen()
			}
			return
		}
		if a.LightboxImagePath != "" {
			if !a.cancelViewerLayer() {
				a.closeImageLightbox()
			}
			a.markOverlays()
		} else if a.TabMenu.Open {
			a.closeTabContextMenu()
			a.markOverlays()
		} else if a.RightPanel.AddMenuOpen || a.RightPanel.TabMenuOpen {
			a.closeRightPanelMenus()
		} else if a.RightPanel.Visible && a.RightPanel.ShowLauncher && len(a.RightPanel.Tabs) > 0 {
			a.RightPanel.ShowLauncher = false
			a.markRightPanel()
		} else if a.sessionMenu.threadID != "" {
			a.closeSessionMenu()
		} else if a.repoMenu.id != "" {
			a.closeRepoMenu()
		} else if a.ModelPicker.Open {
			a.closeModelPicker()
			a.markOverlays()
		} else if a.SimplePicker.Open {
			a.SimplePicker.Open = false
			a.markOverlays()
		} else if a.LangPicker.Open {
			a.LangPicker.Open = false
			a.markOverlays()
		} else if a.SidebarSearchOpen || strings.TrimSpace(a.SearchQuery) != "" {
			a.SidebarSearchOpen = false
			a.SearchQuery = ""
			a.Sync()
		} else if a.isVoiceActive() {
			a.cancelVoiceInput()
		} else if tab := a.activeTab(); tab != nil && tab.edit != nil && !a.CommandPalette.Open {
			a.finishMessageEdit(tab)
		}
	})

	tabNumKeys := []ui.Key{ui.Key1, ui.Key2, ui.Key3, ui.Key4, ui.Key5, ui.Key6, ui.Key7, ui.Key8, ui.Key9}
	for i, key := range tabNumKeys {
		idx := i
		ui.Shortcut(ui.Cmd, key, func() {
			if a.shortcutRecordingID != "" || a.ShowOnboarding || a.ShowSettings {
				return
			}
			p := a.focusedPane()
			if len(p.Tabs) > 0 {
				target := idx
				if idx == 8 || target >= len(p.Tabs) {
					target = len(p.Tabs) - 1
				}
				p.ActiveTab = target
				a.focusPane(p)
				a.setThreadUnread(a.threadByID(p.Tabs[target].ThreadID), false)
				a.markTabs()
			}
		})
	}
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyBackslash, func() {
		if a.shortcutRecordingID != "" || a.ShowOnboarding || a.ShowSettings {
			return
		}
		a.splitFocusedPaneDir(SplitDown)
		a.markPanes()
	})
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyU, func() {
		if a.shortcutRecordingID != "" || a.ShowOnboarding {
			return
		}
		if a.isQuotaMonitorPluginEnabled() {
			a.ToggleUsageModal()
		} else if !a.ShowSettings {
			a.openQuotaView()
		}
	})

	root := ui.Box().Lang(func() string {
		_ = a.sig.locale.Get()
		if loc := strings.TrimSpace(c.Locale()); loc != "" {
			a.lastLocale = i18n.Normalize(loc)
		}
		return components.UILangTag(a.lang())
	}).Style(
		style.Width(style.Fill),
		style.Height(style.Fill),
		style.Background(pal.Stage),
		style.Dynamic(func() style.Attr { return style.Font(a.sig.uiFont.Get()) }),
		style.FontWeight(components.WeightRegular),
		style.LetterSpacing(components.TrackingBody),
	)
	a.rootEl = root

	screenMode := func() string {
		loc := a.sig.locale.Get()
		// Read c.Locale() so window locale changes (e.g. Tester.SetLocale) re-render localized text.
		winLoc := c.Locale()
		if trimmed := strings.TrimSpace(winLoc); trimmed != "" {
			a.lastLocale = i18n.Normalize(trimmed)
		}
		if a.sig.showOnboarding.Get() {
			return "onboarding:" + loc + ":" + winLoc
		}
		if a.sig.showSettings.Get() {
			return "settings:" + loc + ":" + winLoc
		}
		return "workspace:" + loc + ":" + winLoc
	}

	fontKey := func() string {
		_ = a.sig.screenRev.Get()
		themeKey := ""
		if th := a.pluginPatchEngine().ThemeOverride(); th != nil {
			themeKey = strings.TrimSpace(th.AccentLight) + "|" + strings.TrimSpace(th.AccentDark) + "|" + strings.TrimSpace(th.AppName)
		}
		return a.sig.uiFont.Get() + "\x00" + a.sig.monoFont.Get() + "\x00" + themeKey
	}

	root.Children(func() {
		ui.DynamicOn(fontKey, func(_ string) {
			activePal := a.resolvePalette()
			ui.DynamicOn(screenMode, func(mode string) {
				switch {
				case strings.HasPrefix(mode, "onboarding:"):
					a.renderOnboarding(activePal)
				case strings.HasPrefix(mode, "settings:"):
					a.renderSettingsPage(activePal)
				default:
					ui.Show(func() bool { return a.sig.sidebarHidden.Get() },
						func() { a.renderMainArea(activePal) },
						func() {
							ui.Split(a.sig.sidebarWidth,
								func() { a.renderSidebar(activePal) },
								func() { a.renderMainArea(activePal) },
							).Gap(0).Limits(sidebarSplitLimits).Reset(defaultSidebarWidth).DrawOver(nil).Style(style.Width(style.Fill), style.Height(style.Fill))
						},
					)
				}
			})

			// Floating overlays, popovers, and modals stay outside the main workspace
			// layout tree and mount/unmount independently via their own signals.
			a.renderTabContextMenu(activePal)
			a.renderTopBarMenu(activePal)
			a.renderRightPanelAddMenu(activePal)
			a.renderRightPanelTabMenu(activePal)
			a.renderTaskOverviewPopover(activePal)
			a.renderPluginPopover(activePal)
			a.renderRepoMenu(activePal)
			a.renderSessionMenu(activePal)
			a.renderModelPickerPopover(activePal)
			a.renderSimplePickerPopover(activePal)
			a.renderLangPickerPopover(activePal)
			a.renderFontPickerPopover(activePal)
			a.renderUpdateModal(activePal)
			a.renderUsageModal(activePal)
			a.renderPluginModals(activePal)
			a.renderImageLightbox(activePal)
			a.renderCommandPalette(activePal)
		})
		a.renderToastViewport(pal)
	})
}

func (a *App) currentWinBounds() ui.Rect {
	if a.rootEl.Valid() {
		if r := a.rootEl.Bounds(); r.W > 0 && r.H > 0 {
			return r
		}
	}
	if a.uiCtx != nil {
		sz := a.uiCtx.Size().Peek()
		return ui.Rect{W: sz.Width, H: sz.Height}
	}
	return ui.Rect{W: 1320, H: 840}
}

// renderToastViewport replaces MyGo's default bottom-of-window toast bar so
// notifications appear at the top-center of the active content pane without
// obscuring the composer or Send button.
func (a *App) renderToastViewport(pal components.Palette) {
	ui.ToastViewportBase(
		func(viewport ui.Element) {
			// PassThrough + absolute inset positioning ensures the toast layer never
			// intercepts pointer hits on the tab bar, subheader, or sidebar behind it.
			viewport.PassThrough(true).Style(
				style.Position(style.Absolute),
				style.Dynamic(func() style.Attr {
					topPad := float32(16)
					var leftPad, rightPad float32
					switch {
					case a.sig.showOnboarding.Get():
						topPad = 18
					case a.sig.showSettings.Get():
						topPad = 18
						leftPad = 240
					default:
						topPad = 96
						_ = a.sig.sidebarHidden.Get()
						_ = a.sig.sidebarWidth.Get()
						_ = a.sig.showDiff.Get()
						_ = a.sig.diffChatPct.Get()
						_ = a.sig.diffRev.Get()
						winBounds := a.currentWinBounds()
						chatBounds := a.chatAreaBounds
						if a.chatWrapEl.Valid() {
							_ = a.chatWrapEl.Size().Get()
							if r := a.chatWrapEl.Bounds(); r.W > 0 {
								chatBounds = r
							}
						}
						if chatBounds.W > 0 && winBounds.W > 0 {
							leftPad = max(0, chatBounds.X)
							rightPad = max(0, winBounds.W-(chatBounds.X+chatBounds.W))
						} else if !a.sig.sidebarHidden.Get() {
							leftPad = a.sig.sidebarWidth.Get()
						}
					}
					return style.Of(style.Top(topPad), style.Left(leftPad), style.Right(rightPad))
				}),
				style.Justify(style.Start),
				style.Align(style.Center),
				style.Gap(8),
			)
		},
		func(toast ui.ToastParts) {
			toast.Root.Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Gap(10),
				style.Padding(8, 14),
				style.Radius(10),
				style.Background(pal.Surface),
				style.BorderWidth(1),
				style.BorderColor(pal.Border),
				style.Shadow(style.BoxShadow{Y: 8, Blur: 24, Color: pal.ShadowSoft}),
				components.ToastTransition,
			).Children(func() {
				ui.Text(toast.Toast.Title).Style(style.FontSize(12), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text), style.SingleLine(true))
				if toast.Toast.Action != "" {
					toast.ActionButton().Label(toast.Toast.Action).Style(
						style.Padding(3, 8),
						style.Radius(6),
						style.Background(pal.PrimaryBg),
						style.Cursor(style.CursorPointer),
					).Children(func() {
						ui.Text(toast.Toast.Action).Style(style.FontSize(11), style.FontWeight(components.WeightMedium), style.TextColor(pal.PrimaryText), style.SingleLine(true))
					})
				}
			})
		},
	)
}

const (
	floatingCardInset        float32 = 6
	floatingCardSplitHalfGap float32 = 2
	floatingCardRadius       float32 = 10
)

func (a *App) renderMainArea(pal components.Palette) {
	tok := components.MesoSettingsTokens()
	renderPureCardPage := func(stageDragKey string, content func()) {
		ui.Column().Style(
			style.Width(style.Fill),
			style.Height(style.Fill),
		).Children(func() {
			ui.Show(func() bool { return a.sig.floatingCanvas.Get() }, func() {
				ui.Box().Key(stageDragKey).DragWindow().Style(
					style.Width(style.Fill),
					style.Height(floatingCardInset),
					style.NoShrink(true),
				)
			})
			ui.Box().Style(
				style.Grow(1),
				style.Width(style.Fill),
				style.MinHeight(0),
				style.Dynamic(func() style.Attr {
					if !a.sig.floatingCanvas.Get() {
						return style.Padding(0)
					}
					padL := float32(0)
					if a.sig.sidebarHidden.Get() {
						padL = floatingCardInset
					}
					return style.Padding(0, floatingCardInset, floatingCardInset, padL)
				}),
			).Children(func() {
				ui.Box().Style(
					style.Width(style.Fill),
					style.Height(style.Fill),
					style.Dynamic(func() style.Attr {
						if !a.sig.floatingCanvas.Get() {
							return style.Of(style.Radius(0), style.BorderWidth(0))
						}
						return style.Of(
							style.Background(pal.Background),
							style.Radius(floatingCardRadius),
							style.BorderWidth(0.5),
							style.BorderColor(tok.FrameRim),
							style.Overflow(style.Clip),
						)
					}),
				).Children(content)
			})
		})
	}

	wfOpen := a.ensureWorkflowSignals().open
	ui.Column().Style(
		style.Width(style.Fill),
		style.Height(style.Fill),
		style.Dynamic(func() style.Attr {
			if a.sig.floatingCanvas.Get() {
				return style.Of(
					style.Background(pal.Stage),
					style.Radius(0),
					style.BorderWidth(0),
				)
			}
			if a.sig.sidebarHidden.Get() {
				return style.Of(
					style.Background(pal.Background),
					style.Radius(0),
					style.BorderWidth(0),
				)
			}
			return style.Of(
				style.Background(pal.Background),
				style.Radius(12, 0, 0, 12),
				style.BorderWidth(0, 0, 0, 0.5),
				style.BorderColor(tok.FrameRim),
			)
		}),
		style.Overflow(style.Clip),
	).Children(func() {
		ui.Show(func() bool { return a.sig.showPluginCenter.Get() },
			func() {
				renderPureCardPage("plugin-center-stage-drag", func() {
					a.renderPluginCenterPage(pal)
				})
			},
			func() {
				ui.Show(func() bool { return wfOpen.Get() },
					func() {
						renderPureCardPage("workflow-stage-drag", func() {
							a.renderWorkflowPage(pal)
						})
					},
					func() {
						ui.Show(func() bool { return a.sig.rightPanelVisible.Get() },
							func() {
								ui.Show(func() bool { return a.sig.rightPanelExpanded.Get() },
									func() {
										a.renderRightPanel(pal)
									},
									func() {
										ui.SplitPercent(a.sig.diffChatPct,
											func() { a.renderWorkspaceChatColumn(pal) },
											func() { a.renderRightPanel(pal) },
										).Gap(0).Reset(62).DrawOver(nil).Style(style.Width(style.Fill), style.Height(style.Fill))
									},
								)
							},
							func() {
								a.renderWorkspaceChatColumn(pal)
							},
						)
					},
				)
			},
		)
	})
}

func (a *App) renderWorkspaceChatColumn(pal components.Palette) {
	ui.Show(func() bool { return a.sig.bottomTermVisible.Get() },
		func() {
			ui.SplitVerticalPercent(a.sig.bottomTermPct,
				func() { a.renderChatPanes(pal) },
				func() { a.renderBottomTerminalPanel(pal) },
			).Gap(0).Limits(ui.SplitLimits{FirstMin: 220, SecondMin: 140}).Reset(defaultBottomTermSplitPct).DrawOver(nil).Style(style.Width(style.Fill), style.Height(style.Fill))
		},
		func() {
			a.renderChatPanes(pal)
		},
	)
}

func (a *App) renderChatPanes(pal components.Palette) {
	wrap := ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill))
	a.chatWrapEl = wrap
	ui.Effect(func() {
		_ = wrap.Size().Get()
		if r := wrap.Bounds(); r.W > 0 {
			a.chatAreaBounds = r
		}
	})
	wrap.Children(func() {
		ui.DynamicOn(a.sig.chatLayout.Get, func(layout *paneLayout) {
			a.renderPaneLayout(pal, layout, true, true)
		})
	})
}

func (a *App) selectThread(id string) {
	target := a.focusedPane()
	// Saved layouts can already contain duplicates. Prefer the focused pane.
	if len(a.Panes) > 1 && target.threadTabIndex(id) < 0 {
		for _, pane := range a.Panes {
			if pane != target && pane.threadTabIndex(id) >= 0 {
				target = pane
				break
			}
		}
	}
	a.openThreadInPane(target, id)
	a.scheduleTopBarPluginRefreshDebounced()
}

func (a *App) recordNav(threadID string) {
	if a.navigatingHistory || threadID == "" {
		return
	}
	if len(a.NavHistory) > 0 && a.NavIdx >= 0 && a.NavIdx < len(a.NavHistory) {
		if a.NavHistory[a.NavIdx] == threadID {
			return
		}
		a.NavHistory = a.NavHistory[:a.NavIdx+1]
	}
	a.NavHistory = append(a.NavHistory, threadID)
	if len(a.NavHistory) > 50 {
		a.NavHistory = a.NavHistory[len(a.NavHistory)-50:]
	}
	a.NavIdx = len(a.NavHistory) - 1
}

func (a *App) canNavBack() bool {
	for i := a.NavIdx - 1; i >= 0; i-- {
		if a.threadByID(a.NavHistory[i]) != nil {
			return true
		}
	}
	return false
}

func (a *App) canNavForward() bool {
	for i := a.NavIdx + 1; i < len(a.NavHistory); i++ {
		if a.threadByID(a.NavHistory[i]) != nil {
			return true
		}
	}
	return false
}

func (a *App) navBack() {
	for i := a.NavIdx - 1; i >= 0; i-- {
		id := a.NavHistory[i]
		if a.threadByID(id) != nil {
			a.NavIdx = i
			a.navigatingHistory = true
			a.selectThread(id)
			a.navigatingHistory = false
			return
		}
	}
}

func (a *App) navForward() {
	for i := a.NavIdx + 1; i < len(a.NavHistory); i++ {
		id := a.NavHistory[i]
		if a.threadByID(id) != nil {
			a.NavIdx = i
			a.navigatingHistory = true
			a.selectThread(id)
			a.navigatingHistory = false
			return
		}
	}
}

func (a *App) toggleTerminalTrayForTab(tab *ChatTab) {
	if tab == nil {
		return
	}
	if a.isBottomTerminalMode() {
		a.ToggleBottomTerminal()
		a.syncActiveTabShowTray()
		return
	}
	active := a.activeRightPanelTab()
	if a.RightPanel.Visible && !a.isRightPanelLauncherVisible() && active != nil && active.Kind == RightPanelTerminal {
		a.ToggleRightPanel()
		a.syncActiveTabShowTray()
		return
	}
	a.OpenRightPanel(RightPanelTerminal)
	a.syncActiveTabShowTray()
}

func (a *App) addQuoteRefToTab(tab *ChatTab, ref string) {
	if tab == nil {
		return
	}
	if !slices.Contains(tab.QuotedRefs, ref) {
		tab.QuotedRefs = append(tab.QuotedRefs, ref)
	}
}

func (a *App) removeQuoteRefFromTab(tab *ChatTab, ref string) {
	if tab == nil {
		return
	}
	tab.QuotedRefs = slices.DeleteFunc(tab.QuotedRefs, func(v string) bool { return v == ref })
}
