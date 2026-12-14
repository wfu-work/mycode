package mycodeui

import (
	"fmt"
	"math"
	"strings"

	"mycode/internal/components"
	"mycode/internal/config"

	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const defaultBottomTermSplitPct float32 = 68

type bottomTermTabMatch struct{}

// BottomTerminalState holds the shell state for the optional bottom-docked
// built-in terminal drawer (reusing RightPanelTab / rightTerminalTabState so
// live PTY sessions migrate seamlessly between Bottom and Right dock positions).
type BottomTerminalState struct {
	Visible     bool
	Tabs        []*RightPanelTab
	ActiveTabID string
	tabScroll   *ui.ScrollState
	nextSeq     int
}

func (a *App) ensureBottomTerminalScroll() *ui.ScrollState {
	if a.BottomTerminal.tabScroll == nil {
		a.BottomTerminal.tabScroll = ui.NewScrollState()
	}
	return a.BottomTerminal.tabScroll
}

func (a *App) isBottomTerminalMode() bool {
	return config.NormalizeTerminalPosition(a.TerminalPosition) == config.TerminalPositionBottom
}

func (a *App) isBottomTerminalVisible() bool {
	return a.BottomTerminal.Visible && len(a.BottomTerminal.Tabs) > 0
}

func (a *App) activeBottomTerminalTab() *RightPanelTab {
	if a.BottomTerminal.ActiveTabID != "" {
		for _, t := range a.BottomTerminal.Tabs {
			if t != nil && t.ID == a.BottomTerminal.ActiveTabID {
				return t
			}
		}
	}
	if len(a.BottomTerminal.Tabs) > 0 {
		a.BottomTerminal.ActiveTabID = a.BottomTerminal.Tabs[0].ID
		return a.BottomTerminal.Tabs[0]
	}
	return nil
}

func (a *App) nextBottomTerminalTabID() string {
	a.BottomTerminal.nextSeq++
	return fmt.Sprintf("bt-terminal-%d", a.BottomTerminal.nextSeq)
}

func (a *App) nextBottomTerminalInstanceNum() int {
	used := make(map[int]bool, len(a.BottomTerminal.Tabs))
	for _, t := range a.BottomTerminal.Tabs {
		if t == nil {
			continue
		}
		n := t.InstanceNum
		if n <= 0 {
			n = 1
		}
		used[n] = true
	}
	for n := 1; ; n++ {
		if !used[n] {
			return n
		}
	}
}

func (a *App) markBottomTerminal() {
	a.syncActiveTabShowTray()
	if !a.canSyncSignals() {
		return
	}
	a.syncScalarSignals()
	bumpSig(a.sig.bottomTermRev)
	bumpSig(a.sig.tabsRev)
}

// OpenBottomTerminal opens the bottom terminal dock, reusing an existing tab or creating one.
func (a *App) OpenBottomTerminal() *RightPanelTab {
	if a.ShowOnboarding {
		return nil
	}
	if a.ShowSettings {
		a.closeSettings()
	}
	if existing := a.activeBottomTerminalTab(); existing != nil {
		a.BottomTerminal.Visible = true
		a.BottomTerminal.ActiveTabID = existing.ID
		a.markBottomTerminal()
		a.markScreen()
		return existing
	}
	return a.OpenNewBottomTerminal()
}

// OpenNewBottomTerminal creates and activates a new live terminal tab in the bottom drawer.
func (a *App) OpenNewBottomTerminal() *RightPanelTab {
	if a.ShowOnboarding {
		return nil
	}
	if a.ShowSettings {
		a.closeSettings()
	}
	tab := &RightPanelTab{
		ID:          a.nextBottomTerminalTabID(),
		Kind:        RightPanelTerminal,
		InstanceNum: a.nextBottomTerminalInstanceNum(),
	}
	a.initRightTerminalTab(tab)
	a.BottomTerminal.Tabs = append(a.BottomTerminal.Tabs, tab)
	a.BottomTerminal.ActiveTabID = tab.ID
	a.BottomTerminal.Visible = true
	a.markBottomTerminal()
	a.markScreen()
	return tab
}

// ToggleBottomTerminal toggles visibility of the bottom terminal drawer (keeping PTYs alive).
func (a *App) ToggleBottomTerminal() {
	if a.ShowOnboarding {
		return
	}
	if a.ShowSettings {
		a.closeSettings()
	}
	if a.isBottomTerminalVisible() {
		a.BottomTerminal.Visible = false
		a.markBottomTerminal()
		a.markScreen()
		return
	}
	a.OpenBottomTerminal()
}

// ActivateBottomTerminalTab selects an open terminal tab in the bottom drawer.
func (a *App) ActivateBottomTerminalTab(tabID string) {
	for _, t := range a.BottomTerminal.Tabs {
		if t != nil && t.ID == tabID {
			a.BottomTerminal.ActiveTabID = t.ID
			a.BottomTerminal.Visible = true
			a.markBottomTerminal()
			return
		}
	}
}

// CloseBottomTerminalTab closes one bottom terminal tab and cleans up its PTY.
func (a *App) CloseBottomTerminalTab(tabID string) {
	idx := -1
	for i, t := range a.BottomTerminal.Tabs {
		if t != nil && t.ID == tabID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	tab := a.BottomTerminal.Tabs[idx]
	a.destroyRightTerminalTab(tab)
	a.BottomTerminal.Tabs = append(a.BottomTerminal.Tabs[:idx], a.BottomTerminal.Tabs[idx+1:]...)

	if len(a.BottomTerminal.Tabs) == 0 {
		a.BottomTerminal.ActiveTabID = ""
		a.BottomTerminal.Visible = false
	} else if a.BottomTerminal.ActiveTabID == tabID {
		nextIdx := idx
		if nextIdx >= len(a.BottomTerminal.Tabs) {
			nextIdx = len(a.BottomTerminal.Tabs) - 1
		}
		a.BottomTerminal.ActiveTabID = a.BottomTerminal.Tabs[nextIdx].ID
	}
	a.markBottomTerminal()
	a.markScreen()
}

func (a *App) closeBottomTerminalResources() {
	for _, tab := range a.BottomTerminal.Tabs {
		a.destroyRightTerminalTab(tab)
	}
}

// SetTerminalPosition switches the built-in terminal dock between "right" and "bottom",
// persisting the preference and seamlessly migrating any open PTY sessions without killing them.
func (a *App) SetTerminalPosition(pos string) {
	norm := config.NormalizeTerminalPosition(pos)
	cur := config.NormalizeTerminalPosition(a.TerminalPosition)
	if cur == norm {
		return
	}
	a.TerminalPosition = norm
	if a.sig.terminalPosition != nil {
		a.sig.terminalPosition.Set(norm)
	}

	if norm == config.TerminalPositionBottom {
		// Migrate any RightPanelTerminal tabs into BottomTerminal without closing PTYs.
		wasRightTermActive := false
		if a.RightPanel.Visible && !a.isRightPanelLauncherVisible() {
			if curTab := a.activeRightPanelTab(); curTab != nil && curTab.Kind == RightPanelTerminal {
				wasRightTermActive = true
			}
		}
		var kept []*RightPanelTab
		var moved []*RightPanelTab
		prevRightActiveID := a.RightPanel.ActiveTabID
		for _, t := range a.RightPanel.Tabs {
			if t != nil && t.Kind == RightPanelTerminal {
				moved = append(moved, t)
			} else {
				kept = append(kept, t)
			}
		}
		if len(moved) > 0 {
			a.RightPanel.Tabs = kept
			for _, t := range moved {
				t.InstanceNum = a.nextBottomTerminalInstanceNum()
				a.BottomTerminal.Tabs = append(a.BottomTerminal.Tabs, t)
			}
			a.BottomTerminal.ActiveTabID = moved[len(moved)-1].ID
			for _, t := range moved {
				if t.ID == prevRightActiveID {
					a.BottomTerminal.ActiveTabID = t.ID
					break
				}
			}
			if wasRightTermActive {
				a.BottomTerminal.Visible = true
			}
			if len(a.RightPanel.Tabs) == 0 {
				a.RightPanel.ActiveTabID = ""
				a.RightPanel.Visible = false
				a.RightPanel.Expanded = false
				a.RightPanel.ShowLauncher = false
			} else if a.findRightPanelTab(a.RightPanel.ActiveTabID) == nil {
				a.RightPanel.ActiveTabID = a.RightPanel.Tabs[0].ID
			}
		}
	} else {
		// Migrate any BottomTerminal tabs back into RightPanel without closing PTYs.
		wasBottomVisible := a.isBottomTerminalVisible()
		prevBottomActiveID := a.BottomTerminal.ActiveTabID
		if len(a.BottomTerminal.Tabs) > 0 {
			moved := a.BottomTerminal.Tabs
			a.BottomTerminal.Tabs = nil
			a.BottomTerminal.ActiveTabID = ""
			a.BottomTerminal.Visible = false
			for _, t := range moved {
				t.InstanceNum = a.nextRightPanelInstanceNum(RightPanelTerminal)
				a.RightPanel.Tabs = append(a.RightPanel.Tabs, t)
			}
			targetID := moved[len(moved)-1].ID
			for _, t := range moved {
				if t.ID == prevBottomActiveID {
					targetID = t.ID
					break
				}
			}
			if wasBottomVisible {
				a.RightPanel.Visible = true
				a.RightPanel.ShowLauncher = false
				a.RightPanel.ActiveTabID = targetID
				if tab := a.findRightPanelTab(targetID); tab != nil {
					a.syncShowDiffForActiveTab(tab)
				}
			}
		}
	}

	a.savePreferences()
	a.markSettings()
	a.markBottomTerminal()
	a.markRightPanel()
	a.markChat()
	a.markScreen()
}

func (a *App) renderTerminalTabBody(pal components.Palette, tab *RightPanelTab, keyPrefix string) {
	if tab == nil {
		return
	}
	if tab.Term == nil {
		a.initRightTerminalTab(tab)
	}
	ts := tab.Term
	inputSig := ts.ensureInputSig()
	ui.Watch(inputSig.Get, func(v, _ string) {
		ts.Input = v
	})

	if ts.Term != nil {
		terminal.View(ts.Term).Key(keyPrefix+"pty-"+tab.ID).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0))
		return
	}

	st := ts.ensureScroll()
	if len(ts.Logs) != ts.lastLines {
		st.ScrollTo(0, math.MaxFloat32)
		ts.lastLines = len(ts.Logs)
	}

	ui.ScrollView().Key(keyPrefix+"scroll-"+tab.ID).TrackScroll(st).Style(
		s.Grow(1),
		s.Width(s.Fill),
		s.MinHeight(0),
		s.Padding(10, 12),
		s.Background(pal.Background),
	).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
			if len(ts.Logs) == 0 {
				ui.Text(a.t("rightPanel.terminalReady")).Style(
					s.Font(pal.EffectiveMonoFont()),
					s.FontSize(11),
					s.TextColor(pal.TextMuted),
				)
			}
			for _, line := range ts.Logs {
				col := pal.TextMuted
				if strings.HasPrefix(line, "✓") {
					col = pal.Success
				} else if strings.HasPrefix(line, "✕") {
					col = pal.Danger
				} else if strings.HasPrefix(line, "$") {
					col = pal.Text
				}
				ui.Text(line).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(col)).Selectable()
			}
		})
	})

	ui.Row().Style(
		s.Padding(6, 12),
		s.BorderWidth(1, 0, 0, 0),
		s.BorderColor(pal.BorderSubtle),
		s.Align(s.Center),
		s.Gap(8),
		s.NoShrink(true),
	).Children(func() {
		ui.Text("$").Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(12), s.TextColor(pal.TextMuted))
		ui.TextInputBase(inputSig).
			Placeholder(func() string {
				_ = a.sig.locale.Get()
				return a.t("chat.trayPlaceholder")
			}).
			OnSubmit(func() {
				cmd := strings.TrimSpace(inputSig.Peek())
				if cmd == "" {
					return
				}
				a.runRightTerminalFallbackCommand(tab, cmd)
				ts.Input = ""
				inputSig.Set("")
			}).
			Key(keyPrefix+"in-"+tab.ID).
			Style(
				s.PlaceholderColor(pal.TextMuted),
				s.Font(pal.EffectiveMonoFont()),
				s.FontSize(12),
				s.TextColor(pal.Text),
				s.Grow(1),
			)
	})
}

func (a *App) renderBottomTerminalPanel(pal components.Palette) {
	tok := components.MesoSettingsTokens()
	ui.Column().Key("bottom-terminal-host").Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Dynamic(func() s.Attr {
			if a.sig.floatingCanvas.Get() {
				return s.Of(s.Background(pal.Stage), s.BorderWidth(0))
			}
			return s.Of(s.Background(pal.Background), s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.BorderSubtle))
		}),
	).Children(func() {
		ui.Dynamic(func() {
			_ = a.sig.bottomTermRev.Get()
			_ = a.sig.sidebarHidden.Get()
			_ = a.sig.rightPanelVisible.Get()
			_ = a.sig.rightPanelExpanded.Get()
			_ = a.sig.floatingCanvas.Get()
			_ = a.sig.locale.Get()

			active := a.activeBottomTerminalTab()
			if active == nil {
				return
			}
			if active.Term == nil {
				a.initRightTerminalTab(active)
			}

			renderContent := func() {
				// Compact 34px bottom terminal tab bar & controls.
				ui.Row().Key("bt-header").Style(
					s.Height(34),
					s.Width(s.Fill),
					s.Padding(0, 8, 0, 8),
					s.BorderWidth(0, 0, 1, 0),
					s.BorderColor(pal.BorderSubtle),
					s.Background(pal.SurfaceMuted),
					s.Align(s.Center),
					s.Justify(s.SpaceBetween),
					s.Gap(8),
					s.NoShrink(true),
				).Children(func() {
					// Left: multi-terminal tab pills + [+] new terminal button.
					ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(4)).Children(func() {
						ui.ScrollView().Key("bt-tab-strip").TrackScroll(a.ensureBottomTerminalScroll()).Scrollbars(false).
							Style(s.Direction(s.Horizontal), s.Overflow(s.ScrollX), s.MinWidth(0)).
							Children(func() {
								ui.Row().Style(s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
									for _, t := range a.BottomTerminal.Tabs {
										if t == nil {
											continue
										}
										tab := t
										isActive := tab.ID == active.ID
										title := a.rightPanelTabTitle(tab)
										tabAttrs := []s.Attr{
											s.Height(24),
											s.Padding(0, 5, 0, 8),
											s.Radius(7),
											s.Align(s.Center),
											s.Gap(5),
											s.NoShrink(true),
											components.PressScale(0.97),
											components.HoverTransition,
										}
										if isActive {
											tabAttrs = append(tabAttrs, s.ZIndex(0))
										} else {
											tabAttrs = append(tabAttrs, s.ZIndex(1), s.Hover(s.Background(pal.SurfaceHover)))
										}
										textCol := pal.TextMuted
										if isActive {
											textCol = pal.Text
										}
										ui.Row().Key("bt-tab-" + tab.ID).Group().Style(tabAttrs...).Children(func() {
											if isActive {
												ui.Box().Key("bt-tab-active-pill").PassThrough(true).Style(
													s.Position(s.Absolute),
													s.Left(0),
													s.Top(0),
													s.Right(0),
													s.Bottom(0),
													s.ZIndex(-1),
													s.Radius(7),
													s.Background(tok.SegThumbBg),
													s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Color: pal.ShadowThumb}),
													components.MatchPillTransition(bottomTermTabMatch{}),
												)
											}
											selBtn := ui.ButtonBase().Key("bt-tab-sel-"+tab.ID).Label(title).Style(
												s.ZIndex(1),
												s.Gap(5),
												s.Align(s.Center),
												s.Cursor(s.CursorPointer),
											).OnClick(func() {
												a.ActivateBottomTerminalTab(tab.ID)
											})
											selBtn.Children(func() {
												ui.Icon(icons.terminalBox).Style(s.FontSize(12), s.TextColor(textCol), s.NoShrink(true))
												ui.Text(title).Style(
													s.FontSize(11.5),
													s.FontWeight(components.WeightMedium),
													s.TextColor(textCol),
													s.SingleLine(true),
												)
											})
											closeAttrs := []s.Attr{
												s.ZIndex(1),
												s.Width(16),
												s.Height(16),
												s.Radius(4),
												s.Align(s.Center),
												s.Justify(s.Center),
												s.Cursor(s.CursorPointer),
												s.NoShrink(true),
												s.Hover(s.Background(pal.SurfaceActive)),
												components.PressScale(0.9),
											}
											if !isActive {
												closeAttrs = append(closeAttrs, s.Opacity(0), s.GroupHover(s.Opacity(1)))
											}
											closeBtn := ui.ButtonBase().Key("bt-tab-close-" + tab.ID).Label(a.tf("rightPanel.closeTabLabel", map[string]any{"title": title})).Style(closeAttrs...).OnClick(func() {
												a.CloseBottomTerminalTab(tab.ID)
											})
											closeBtn.Children(func() {
												ui.Icon(icons.closeX).Style(s.FontSize(9.5), s.TextColor(pal.TextMuted))
											})
										})
									}
								})
							})

						components.IconButton(pal, a.t("rightPanel.newTerminal"), icons.plus, false).
							Key("bt-new-term").
							Tooltip(a.t("rightPanel.newTerminal")).
							OnClick(func() {
								a.OpenNewBottomTerminal()
							})
					})

					// Right: working directory + dock to right + external terminal + close drawer.
					ui.Row().Style(s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
						if active.Term != nil {
							ui.Text(compactHomePath(active.Term.WorkDir)).Style(
								s.Font(pal.EffectiveMonoFont()),
								s.FontSize(11),
								s.TextColor(pal.TextMuted),
								s.SingleLine(true),
								s.MaxWidth(220),
								s.Padding(0, 4, 0, 0),
							)
						}
						components.IconButton(pal, a.t("rightPanel.dockRight"), icons.panelRight, false).
							Key("bt-dock-right").
							Tooltip(a.t("rightPanel.dockRight")).
							OnClick(func() {
								a.SetTerminalPosition(config.TerminalPositionRight)
							})
						components.IconButton(pal, a.t("rightPanel.openExternalTerminal"), icons.external, false).
							Key("bt-ext-term").
							Tooltip(a.t("rightPanel.openExternalTerminal")).
							OnClick(func() {
								dir := ""
								if active.Term != nil {
									dir = active.Term.WorkDir
								}
								a.openInExternalTerminal(dir)
							})
						components.IconButton(pal, a.t("common.close"), icons.closeX, false).
							Key("bt-hide").
							Tooltip(a.t("common.close")).
							OnClick(func() {
								a.BottomTerminal.Visible = false
								a.markBottomTerminal()
								a.markScreen()
							})
					})
				})

				ui.Column().Key("bt-body-"+active.ID).Style(
					s.Grow(1),
					s.Width(s.Fill),
					s.MinHeight(0),
					s.Background(pal.Surface),
				).Children(func() {
					a.renderTerminalTabBody(pal, active, "bt-term-")
				})
			}

			if !a.FloatingCanvas {
				renderContent()
				return
			}

			padL := float32(0)
			if a.SidebarHidden {
				padL = floatingCardInset
			}
			padR := floatingCardInset
			if a.RightPanel.Visible && !a.RightPanel.Expanded {
				padR = floatingCardSplitHalfGap
			}
			ui.Box().Key("bt-card-shell").Style(
				s.Grow(1),
				s.Width(s.Fill),
				s.MinHeight(0),
				s.Padding(floatingCardSplitHalfGap, padR, floatingCardInset, padL),
			).Children(func() {
				ui.Column().Key("bt-card-surface").Style(
					s.Width(s.Fill),
					s.Height(s.Fill),
					s.Background(pal.Background),
					s.Radius(floatingCardRadius),
					s.BorderWidth(0.5),
					s.BorderColor(tok.FrameRim),
					s.Overflow(s.Clip),
				).Children(renderContent)
			})
		})
	})
}
