package mycodeui

import (
	"fmt"
	"math"
	"runtime"
	"strings"
	"sync"

	"mycode/internal/components"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var usageDonutCache sync.Map // key: "pct|fg|track" -> *ui.SVG

func usageModalShortcutHint() string {
	if runtime.GOOS == "darwin" {
		return "⇧⌘U"
	}
	return "Ctrl+Shift+U"
}

// OpenUsageModal opens the centered Quota & Usage analytics dialog and triggers
// background refreshes for both live account quotas and local CLI logs.
func (a *App) OpenUsageModal() {
	if a.ShowOnboarding {
		return
	}
	a.CloseTaskOverview()
	a.ClosePluginPopover()
	a.closeTopBarMenu()
	a.closeTabContextMenu()
	a.closeRightPanelMenus()
	a.closeRepoMenu()
	a.closeSessionMenu()
	a.closeModelPicker()
	a.closeFontPicker()
	a.LangPicker.Open = false
	a.SimplePicker.Open = false

	a.UsageModal.Open = true
	a.UsageModal.ScopeMenuOpen = false
	a.UsageModal.HoverBucket = -1
	a.UsageModal.ensureHoverBucketSig().Set(-1)
	a.UsageModal.ensureMainScroll().ScrollTo(0, 0)
	a.ensureSignals()
	a.sig.usageModalOpen.Set(true)
	a.markUsageModal()
	a.probeUsageModalQuotas(false)
	a.refreshUsageModalLocalScan(false)
}

// CloseUsageModal dismisses the centered Quota & Usage dialog.
func (a *App) CloseUsageModal() {
	if !a.UsageModal.Open {
		return
	}
	a.UsageModal.Open = false
	a.UsageModal.ScopeMenuOpen = false
	a.UsageModal.HoverBucket = -1
	if a.UsageModal.hoverBucketSig != nil {
		a.UsageModal.hoverBucketSig.Set(-1)
	}
	if a.sig.usageModalOpen != nil {
		a.sig.usageModalOpen.Set(false)
	}
	a.markUsageModal()
}

// ToggleUsageModal toggles the centered Quota & Usage dialog.
func (a *App) ToggleUsageModal() {
	if a.UsageModal.Open {
		a.CloseUsageModal()
		return
	}
	a.OpenUsageModal()
}

// OpenUsageFullLedger closes the Quota & Usage modal and opens the full
// Quota & Cost ledger page provided by the mycode-quota-monitor plugin.
// When the plugin is disabled or unavailable, it falls back cleanly to the
// Plugin Center detail or catalog search view.
func (a *App) OpenUsageFullLedger() {
	a.CloseUsageModal()
	if a.Plugins == nil || a.cachedPluginSafeMode() {
		a.OpenPluginCenterWithSearch("quota")
		a.Sync()
		return
	}
	for _, pl := range a.cachedInstalledPlugins() {
		if pl.ID != quotaMonitorPluginID {
			continue
		}
		if !pl.Enabled {
			a.OpenPluginCenter()
			a.openInstalledPluginDetail(pl.ID)
			a.Sync()
			return
		}
		if len(pl.Manifest.Pages) > 0 {
			route := pl.Manifest.Pages[0].Route
			for _, pg := range pl.Manifest.Pages {
				if pg.Route == quotaMonitorPageRoute {
					route = pg.Route
					break
				}
			}
			a.OpenPluginTab(pl.ID, route)
			a.Sync()
			return
		}
		a.openInstalledPluginFromTopBar(pl)
		return
	}
	a.OpenPluginCenterWithSearch("quota")
	a.Sync()
}

func (a *App) refreshUsageModalAll(force bool) {
	a.probeUsageModalQuotas(force)
	a.refreshUsageModalLocalScan(force)
	a.markUsageModal()
}

// renderUsageModalTrigger renders the compact statistics chart button placed
// directly to the left of Settings in the sidebar footer when the Quota & Cost
// plugin is enabled.
func (a *App) renderUsageModalTrigger(pal components.Palette) {
	tip := a.t("usageModal.triggerLabel") + " (" + usageModalShortcutHint() + ")"
	btn := ui.ButtonBase().Group().
		Key("sidebar-usage-modal-btn").
		Label(a.t("usageModal.triggerLabel")).
		Tooltip(tip).
		Style(
			s.Width(28),
			s.Height(28),
			s.Radius(6),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Cursor(s.CursorPointer),
			s.NoShrink(true),
			s.Background(func() s.Color {
				if a.sig.usageModalOpen != nil && a.sig.usageModalOpen.Get() {
					return pal.SurfaceActive
				}
				return s.Transparent
			}),
			s.Hover(s.Background(pal.SurfaceHover), s.Scale(1.04)),
			components.PressScale(0.92),
			components.HoverTransition,
		).OnClick(func() {
		a.ToggleUsageModal()
	})
	btn.Children(func() {
		ui.Icon(icons.chartLine).Style(
			s.FontSize(16),
			s.TextColor(func() s.Color {
				if a.sig.usageModalOpen != nil && a.sig.usageModalOpen.Get() {
					return pal.Text
				}
				if pal.IconMuted.IsSet() {
					return pal.IconMuted
				}
				return pal.TextMuted
			}),
			s.GroupHover(s.TextColor(pal.Text)),
			components.IconHoverAttr(icons.chartLine),
		)
	})
}

func isUsageDarkPalette(pal components.Palette) bool {
	darkPal := components.NewPalette(true)
	return pal.Surface == darkPal.Surface || pal.Stage == darkPal.Stage
}

func usageProviderColor(p Provider) s.Color {
	switch p {
	case ProviderAntigravity:
		return s.Hex("#0088CC")
	case ProviderClaude:
		return s.Hex("#D97757")
	case ProviderCodex:
		return s.Hex("#10A37F")
	case providerGeminiCLI:
		return s.Hex("#3B82F6")
	default:
		return s.Hex("#6366F1")
	}
}

func (a *App) renderUsageProviderIcon(p Provider, size float32, pal components.Palette) {
	if p == providerGeminiCLI {
		ui.Icon(icons.gemini).Style(s.FontSize(size), s.NoShrink(true))
		return
	}
	a.renderProviderIcon(p, size, pal)
}

func (a *App) usageProviderLabel(p Provider) string {
	if p == providerGeminiCLI {
		return "Gemini CLI"
	}
	return a.providerDisplayName(p)
}

func usageToneColors(pal components.Palette, tone string) (fg s.Color, bg s.Color, hexFg string) {
	switch tone {
	case "danger":
		return pal.Danger, pal.Danger.Alpha(0.14), "#EF4444"
	case "warning":
		return pal.Warning, pal.Warning.Alpha(0.15), "#F59E0B"
	default:
		return pal.Success, pal.Success.Alpha(0.14), "#22C55E"
	}
}

func usageDonutRingSVG(pct int, fgHex, trackHex string) *ui.SVG {
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	key := fmt.Sprintf("%d|%s|%s", pct, fgHex, trackHex)
	if cached, ok := usageDonutCache.Load(key); ok {
		return cached.(*ui.SVG)
	}
	const cx, cy, r = 22.0, 22.0, 17.5
	var arc string
	switch {
	case pct >= 100:
		arc = fmt.Sprintf(`<circle cx="%.1f" cy="%.1f" r="%.1f" fill="none" stroke="%s" stroke-width="3.8"/>`, cx, cy, r, fgHex)
	case pct > 0:
		angle := (float64(pct) / 100.0) * 2.0 * math.Pi
		endX := cx + r*math.Sin(angle)
		endY := cy - r*math.Cos(angle)
		largeArc := 0
		if pct > 50 {
			largeArc = 1
		}
		arc = fmt.Sprintf(`<path d="M %.2f %.2f A %.2f %.2f 0 %d 1 %.2f %.2f" fill="none" stroke="%s" stroke-width="3.8" stroke-linecap="round"/>`,
			cx, cy-r, r, r, largeArc, endX, endY, fgHex)
	}
	src := fmt.Sprintf(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 44 44"><circle cx="%.1f" cy="%.1f" r="%.1f" fill="none" stroke="%s" stroke-width="3.8"/>%s</svg>`,
		cx, cy, r, trackHex, arc,
	)
	parsed, err := ui.ParseSVG([]byte(src))
	if err != nil {
		return icons.gauge
	}
	usageDonutCache.Store(key, parsed)
	return parsed
}

func usageNiceAxisMax(val float64) float64 {
	if val <= 0 {
		return 1
	}
	exp := math.Pow(10, math.Floor(math.Log10(val)))
	frac := val / exp
	var nice float64
	switch {
	case frac <= 1.0:
		nice = 1.0
	case frac <= 1.2:
		nice = 1.2
	case frac <= 1.5:
		nice = 1.5
	case frac <= 2.0:
		nice = 2.0
	case frac <= 2.5:
		nice = 2.5
	case frac <= 4.0:
		nice = 4.0
	case frac <= 5.0:
		nice = 5.0
	case frac <= 8.0:
		nice = 8.0
	default:
		nice = 10.0
	}
	return nice * exp
}

func (a *App) usageRangeLabel(idx int) string {
	switch idx {
	case usageRange7d:
		return a.t("usageModal.range7d")
	case usageRange30d:
		return a.t("usageModal.range30d")
	case usageRange90d:
		return a.t("usageModal.range90d")
	default:
		return a.t("usageModal.range24h")
	}
}

func (a *App) usageScopeLabel(scope string) string {
	switch scope {
	case usageScopeAll:
		return a.t("usageModal.scopeAll")
	case usageScopeQuick:
		return a.t("usageModal.scopeQuick")
	default:
		if r := a.repoByID(scope); r != nil && strings.TrimSpace(r.Name) != "" {
			return strings.TrimSpace(r.Name)
		}
		return a.t("usageModal.scopeAll")
	}
}

// renderUsageModal mounts the centered Quota & Usage analytics dialog overlay.
// The outer backdrop, modal sheet, and both ScrollViews remain stably mounted
// while open so scrolling and bar-chart hovering never replay ModalPanelTransition
// or destroy ScrollView inertia.
func (a *App) renderUsageModal(pal components.Palette) {
	ui.Show(func() bool { return a.sig.usageModalOpen != nil && a.sig.usageModalOpen.Get() }, func() {
		dark := isUsageDarkPalette(pal)
		backdropCol := s.RGBA(0, 0, 0, 0.12)
		if dark {
			backdropCol = s.RGBA(0, 0, 0, 0.42)
		}
		dataRevSig := a.UsageModal.ensureDataRevSig()
		hoverSig := a.UsageModal.ensureHoverBucketSig()
		mainScroll := a.UsageModal.ensureMainScroll()
		railScroll := a.UsageModal.ensureRailScroll()

		modalSize := func() (float32, float32) {
			var w, h float32
			if a.uiCtx != nil {
				sz := a.uiCtx.Size().Get()
				w, h = sz.Width, sz.Height
			}
			if w <= 120 || h <= 120 {
				winBounds := a.currentWinBounds()
				w, h = winBounds.W, winBounds.H
			}
			modalW := float32(880)
			modalH := float32(600)
			if w > 120 {
				modalW = min(float32(880), max(float32(640), w-56))
			}
			if h > 120 {
				modalH = min(float32(600), max(float32(440), h-64))
			}
			return modalW, modalH
		}

		// Tinted full-window backdrop.
		ui.ButtonBase().Key("usage-modal-backdrop").Label(a.t("menu.close")).Style(
			s.Position(s.Absolute),
			s.Left(0),
			s.Top(0),
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Background(backdropCol),
			s.ZIndex(114),
			components.ModalBackdropTransition,
		).OnClick(func() {
			a.CloseUsageModal()
		})

		// Centered modal shell (retained while open so scroll & hover stay 120fps).
		ui.Box().Key("usage-modal-center").PassThrough(true).Style(
			s.Position(s.Absolute),
			s.Left(0),
			s.Top(0),
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.ZIndex(116),
		).Children(func() {
			ui.Row().Key("usage-modal-sheet").Style(
				s.Width(func() float32 {
					w, _ := modalSize()
					return w
				}),
				s.Height(func() float32 {
					_, h := modalSize()
					return h
				}),
				s.Radius(16),
				s.Background(pal.Surface),
				s.BorderWidth(0.5),
				s.BorderColor(pal.Border),
				s.Shadow(s.BoxShadow{Y: 18, Blur: 48, Color: pal.ShadowSoft}),
				s.Overflow(s.Clip),
				s.Cursor(s.CursorDefault),
				components.ModalPanelTransition,
			).OnClick(func() {
				if a.UsageModal.ScopeMenuOpen {
					a.UsageModal.ScopeMenuOpen = false
					a.markUsageModal()
				}
			}).Children(func() {
				a.renderUsageModalLeftRail(pal, dataRevSig, hoverSig, railScroll, mainScroll)
				a.renderUsageModalRightPane(pal, dark, dataRevSig, hoverSig, mainScroll)
			})
		})
	})
}

func (a *App) renderUsageModalLeftRail(pal components.Palette, dataRevSig, hoverSig *ui.Signal[int], railScroll, mainScroll *ui.ScrollState) {
	ui.Column().Key("usage-modal-rail").Style(
		s.Width(220),
		s.Height(s.Fill),
		s.Background(pal.Stage),
		s.BorderWidth(0, 0.5, 0, 0),
		s.BorderColor(pal.BorderSubtle),
		s.Padding(16, 12, 14, 12),
		s.Justify(s.SpaceBetween),
		s.NoShrink(true),
	).Children(func() {
		// Upper navigation & agent list.
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Gap(8)).Children(func() {
			ui.Dynamic(func() {
				_ = dataRevSig.Get()
				_ = a.sig.settingsRev.Get()
				_ = a.sig.locale.Get()
				rep := a.cachedUsageModalReport()

				ui.Text(a.t("usageModal.title")).Style(
					s.Padding(2, 6, 4, 6),
					s.FontSize(13),
					s.FontWeight(components.WeightMedium),
					s.TextColor(pal.TextSecondary),
					s.SingleLine(true),
				)

				// Scope dropdown selector (All Projects / Repo / Quick Chats).
				scopeBtn := ui.ButtonBase().
					Key("usage-modal-scope-btn").
					Label(a.usageScopeLabel(rep.ScopeRepoID)).
					Style(
						s.Width(s.Fill),
						s.Height(32),
						s.Padding(0, 10),
						s.Radius(8),
						s.Background(pal.Surface),
						s.BorderWidth(1),
						s.BorderColor(pal.Border),
						s.Justify(s.SpaceBetween),
						s.Align(s.Center),
						s.Gap(6),
						s.Cursor(s.CursorPointer),
						s.Hover(s.BorderColor(pal.BorderStrong)),
						components.HoverTransition,
					).OnClick(func() {
					a.UsageModal.ScopeMenuOpen = !a.UsageModal.ScopeMenuOpen
					a.markUsageModal()
				})
				scopeBtn.Children(func() {
					ui.Icon(icons.monitor).Style(s.FontSize(13.5), s.TextColor(pal.TextSecondary), s.NoShrink(true))
					ui.Text(a.usageScopeLabel(rep.ScopeRepoID)).Style(
						s.FontSize(12.5),
						s.FontWeight(components.WeightMedium),
						s.TextColor(pal.Text),
						s.SingleLine(true),
						s.Grow(1),
						s.MinWidth(0),
					)
					ui.Icon(icons.chevronD).Style(s.FontSize(11.5), s.TextColor(pal.TextMuted), s.NoShrink(true))
				})

				if a.UsageModal.ScopeMenuOpen {
					a.renderUsageScopeDropdown(pal, rep.ScopeRepoID, hoverSig, mainScroll)
				}

				// Overview nav item.
				ovActive := rep.SelectedAgent == ""
				ovIconCol := pal.TextMuted
				ovZ := 1
				if ovActive {
					ovIconCol = pal.Link
					ovZ = 0
				}
				ovBtn := ui.ButtonBase().
					Key("usage-nav-overview").
					Label(a.t("usageModal.overview")).
					Style(
						s.Width(s.Fill),
						s.Padding(7, 10),
						s.Radius(8),
						s.ZIndex(ovZ),
						s.Justify(s.Start),
						s.Align(s.Center),
						s.Gap(8),
						s.Cursor(s.CursorPointer),
						s.Hover(s.Background(pal.SurfaceHover)),
						components.PressScale(0.985),
						components.HoverTransition,
					).OnClick(func() {
					a.UsageModal.SelectedAgent = ""
					a.UsageModal.ScopeMenuOpen = false
					a.UsageModal.HoverBucket = -1
					hoverSig.Set(-1)
					mainScroll.ScrollTo(0, 0)
					a.markUsageModal()
				})
				ovBtn.Children(func() {
					if ovActive {
						ui.Box().Key("usage-nav-pill").PassThrough(true).Style(
							s.Position(s.Absolute),
							s.Left(0),
							s.Top(0),
							s.Right(0),
							s.Bottom(0),
							s.ZIndex(-1),
							s.Radius(8),
							s.Background(pal.SurfaceActive),
							components.MatchPillTransition(usageNavMatch{}),
						)
					}
					ui.Icon(icons.layoutGrid).Style(s.ZIndex(1), s.FontSize(14), s.TextColor(ovIconCol), s.NoShrink(true))
					ui.Text(a.t("usageModal.overview")).Style(
						s.ZIndex(1),
						s.FontSize(13),
						s.FontWeight(components.WeightMedium),
						s.TextColor(pal.Text),
						s.SingleLine(true),
					)
				})

				ui.Text(a.t("usageModal.enabledAgents")).Style(
					s.Padding(8, 6, 2, 6),
					s.FontSize(11.5),
					s.TextColor(pal.TextMuted),
					s.SingleLine(true),
				)
			})

			ui.ScrollView().Key("usage-agent-list").TrackScroll(railScroll).Scrollbars(false).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
				ui.Dynamic(func() {
					_ = dataRevSig.Get()
					_ = a.sig.settingsRev.Get()
					_ = a.sig.locale.Get()
					rep := a.cachedUsageModalReport()
					ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
						for _, item := range rep.Agents {
							ag := item
							active := rep.SelectedAgent == ag.Provider
							rowZ := 1
							if active {
								rowZ = 0
							}
							row := ui.ButtonBase().
								Key("usage-nav-agent-"+string(ag.Provider)).
								Label(ag.Name).
								Style(
									s.Width(s.Fill),
									s.Padding(7, 8),
									s.Radius(8),
									s.ZIndex(rowZ),
									s.Justify(s.SpaceBetween),
									s.Align(s.Center),
									s.Gap(8),
									s.Cursor(s.CursorPointer),
									s.Hover(s.Background(pal.SurfaceHover)),
									components.PressScale(0.985),
									components.HoverTransition,
								).OnClick(func() {
								a.UsageModal.SelectedAgent = ag.Provider
								a.UsageModal.ScopeMenuOpen = false
								a.UsageModal.HoverBucket = -1
								hoverSig.Set(-1)
								mainScroll.ScrollTo(0, 0)
								a.markUsageModal()
							})
							row.Children(func() {
								if active {
									ui.Box().Key("usage-nav-pill").PassThrough(true).Style(
										s.Position(s.Absolute),
										s.Left(0),
										s.Top(0),
										s.Right(0),
										s.Bottom(0),
										s.ZIndex(-1),
										s.Radius(8),
										s.Background(pal.SurfaceActive),
										components.MatchPillTransition(usageNavMatch{}),
									)
								}
								ui.Row().Style(s.ZIndex(1), s.Gap(9), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
									ui.Box().Style(s.Width(18), s.Height(18), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
										a.renderUsageProviderIcon(ag.Provider, 15, pal)
									})
									ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
										ui.Text(ag.Name).Style(
											s.FontSize(12.5),
											s.FontWeight(components.WeightMedium),
											s.TextColor(pal.Text),
											s.SingleLine(true),
										)
										sub := "—"
										if ag.CostUSD > 0 {
											sub = formatUsageUSD(ag.CostUSD)
										} else if ag.TotalTokens > 0 {
											sub = formatUsageCompactTokens(ag.TotalTokens)
										}
										ui.Text(sub).Style(
											s.FontSize(11),
											s.FontFeatures(components.TabularNums),
											s.TextColor(pal.TextMuted),
											s.SingleLine(true),
										)
									})
								})
								if ag.HasLiveQuota {
									fg, pillBg, _ := usageToneColors(pal, ag.QuotaTone)
									ui.Box().Style(s.ZIndex(1), s.NoShrink(true)).Children(func() {
										components.Badge(pillBg, fg, fmt.Sprintf("%d%%", ag.MinRemainingPc))
									})
								}
							})
						}
					})
				})
			})
		})

		// Pinned bottom summary footer.
		ui.Dynamic(func() {
			_ = dataRevSig.Get()
			_ = a.sig.settingsRev.Get()
			_ = a.sig.locale.Get()
			rep := a.cachedUsageModalReport()
			var totalCost float64
			var totalToks int64
			totalSess := 0
			for _, ag := range rep.Agents {
				totalCost += ag.CostUSD
				totalToks += ag.TotalTokens
				totalSess += ag.Sessions
			}
			if rep.SelectedAgent == "" {
				totalCost = rep.TotalCostUSD
				totalToks = rep.TotalTokens
				totalSess = rep.SessionCount
			}
			ui.Column().Key("usage-modal-rail-footer").Style(
				s.Width(s.Fill),
				s.Padding(12, 0, 0, 0),
				s.BorderWidth(0.5, 0, 0, 0),
				s.BorderColor(pal.BorderSubtle),
				s.Gap(10),
				s.NoShrink(true),
			).Children(func() {
				ui.Column().Key("usage-modal-rail-total").Style(
					s.Width(s.Fill),
					s.Padding(0, 6),
					s.Gap(3),
				).Children(func() {
					ui.Text(a.tf("usageModal.totalPeriod", map[string]any{"period": a.usageRangeLabel(rep.RangeIdx)})).Style(
						s.FontSize(11.5),
						s.TextColor(pal.TextMuted),
						s.SingleLine(true),
					)
					ui.Text(formatUsageUSD(totalCost)).Style(
						s.FontSize(20),
						s.FontWeight(components.WeightSemibold),
						s.FontFeatures(components.TabularNums),
						s.TextColor(pal.Text),
						s.SingleLine(true),
					)
					ui.Text(a.tf("usageModal.totalSubline", map[string]any{
						"tokens":   formatUsageCompactTokens(totalToks),
						"sessions": totalSess,
					})).Style(
						s.FontSize(11.5),
						s.FontFeatures(components.TabularNums),
						s.TextColor(pal.TextMuted),
						s.SingleLine(true),
					)
				})

				ledgerBtn := ui.ButtonBase().Group().
					Key("usage-modal-open-ledger-btn").
					Label(a.t("usageModal.openFullLedger")).
					Tooltip(a.t("usageModal.openFullLedgerTooltip")).
					Style(
						s.Width(s.Fill),
						s.Height(32),
						s.Padding(0, 10),
						s.Radius(8),
						s.Background(pal.Surface),
						s.BorderWidth(1),
						s.BorderColor(pal.Border),
						s.Justify(s.SpaceBetween),
						s.Align(s.Center),
						s.Gap(6),
						s.Cursor(s.CursorPointer),
						s.Hover(s.Background(pal.SurfaceHover), s.BorderColor(pal.BorderStrong)),
						components.PressScale(0.985),
						components.HoverTransition,
					).OnClick(func() {
					a.OpenUsageFullLedger()
				})
				ledgerBtn.Children(func() {
					ui.Row().Style(s.Gap(7), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
						ui.Icon(icons.gauge).Style(
							s.FontSize(13.5),
							s.TextColor(pal.TextSecondary),
							s.GroupHover(s.TextColor(pal.Text)),
							s.NoShrink(true),
						)
						ui.Text(a.t("usageModal.openFullLedger")).Style(
							s.FontSize(12.5),
							s.FontWeight(components.WeightMedium),
							s.TextColor(pal.Text),
							s.SingleLine(true),
							s.Grow(1),
							s.MinWidth(0),
						)
					})
					ui.Icon(icons.external).Style(
						s.FontSize(12),
						s.TextColor(pal.TextMuted),
						s.GroupHover(s.TextColor(pal.TextSecondary)),
						s.NoShrink(true),
						components.IconHoverAttr(icons.external),
					)
				})
			})
		})
	})
}

func (a *App) renderUsageScopeDropdown(pal components.Palette, current string, hoverSig *ui.Signal[int], mainScroll *ui.ScrollState) {
	type scopeOpt struct {
		id    string
		label string
	}
	opts := []scopeOpt{
		{usageScopeAll, a.t("usageModal.scopeAll")},
	}
	for _, r := range a.Repos {
		if strings.TrimSpace(r.Name) == "" {
			continue
		}
		opts = append(opts, scopeOpt{r.ID, strings.TrimSpace(r.Name)})
	}
	opts = append(opts, scopeOpt{usageScopeQuick, a.t("usageModal.scopeQuick")})

	ui.Column().Key("usage-scope-dropdown").Style(
		s.Width(s.Fill),
		s.Padding(4),
		s.Radius(10),
		s.Background(pal.Surface),
		s.BorderWidth(1),
		s.BorderColor(pal.Border),
		s.Shadow(s.BoxShadow{Y: 6, Blur: 16, Color: pal.ShadowSoft}),
		s.Gap(1),
	).Children(func() {
		for _, item := range opts {
			opt := item
			sel := opt.id == current
			row := ui.ButtonBase().
				Key("usage-scope-opt-"+opt.id).
				Label(opt.label).
				Style(
					s.Width(s.Fill),
					s.Padding(5, 8),
					s.Radius(6),
					s.Justify(s.SpaceBetween),
					s.Align(s.Center),
					s.Gap(6),
					s.Cursor(s.CursorPointer),
					s.Hover(s.Background(pal.SurfaceHover)),
				).OnClick(func() {
				a.UsageModal.ScopeRepoID = opt.id
				a.UsageModal.ScopeMenuOpen = false
				a.UsageModal.HoverBucket = -1
				hoverSig.Set(-1)
				mainScroll.ScrollTo(0, 0)
				a.markUsageModal()
			})
			row.Children(func() {
				ui.Text(opt.label).Style(s.FontSize(12), s.TextColor(pal.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
				if sel {
					ui.Icon(icons.check).Style(s.FontSize(12), s.TextColor(pal.Link), s.NoShrink(true))
				}
			})
		}
	})
}

func (a *App) renderUsageModalRightPane(pal components.Palette, dark bool, dataRevSig, hoverSig *ui.Signal[int], mainScroll *ui.ScrollState) {
	ui.Column().Key("usage-modal-main").Style(
		s.Grow(1),
		s.Height(s.Fill),
		s.MinWidth(0),
		s.Background(pal.Surface),
		s.Padding(18, 22, 18, 22),
		s.Gap(14),
	).Children(func() {
		// Top Header Bar: Title + Range Segmented + Refresh + Close.
		ui.Dynamic(func() {
			_ = dataRevSig.Get()
			_ = a.sig.settingsRev.Get()
			_ = a.sig.locale.Get()
			rep := a.cachedUsageModalReport()
			ui.Row().Key("usage-modal-header").Style(
				s.Width(s.Fill),
				s.Justify(s.SpaceBetween),
				s.Align(s.Center),
				s.Gap(10),
				s.NoShrink(true),
			).Children(func() {
				ui.Row().Style(s.Gap(8), s.Align(s.Center), s.MinWidth(0)).Children(func() {
					if rep.SelectedAgent != "" {
						a.renderUsageProviderIcon(rep.SelectedAgent, 18, pal)
						ui.Text(a.usageProviderLabel(rep.SelectedAgent)).Style(
							s.FontSize(17),
							s.FontWeight(components.WeightSemibold),
							s.LetterSpacing(components.TrackingHeading),
							s.TextColor(pal.Text),
							s.SingleLine(true),
						)
					} else {
						ui.Text(a.t("usageModal.overview")).Style(
							s.FontSize(17),
							s.FontWeight(components.WeightSemibold),
							s.LetterSpacing(components.TrackingHeading),
							s.TextColor(pal.Text),
							s.SingleLine(true),
						)
					}
				})

				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					// 4-range segmented switcher: 近 24 小时 | 7 天 | 30 天 | 90 天.
					a.renderUsagePillSwitcher(pal, "usage-range", rep.RangeIdx, []string{
						a.t("usageModal.range24h"),
						a.t("usageModal.range7d"),
						a.t("usageModal.range30d"),
						a.t("usageModal.range90d"),
					}, func(idx int) {
						a.UsageModal.RangeIdx = idx
						a.UsageModal.HoverBucket = -1
						hoverSig.Set(-1)
						a.markUsageModal()
					})

					// Refresh button (with live spinner when probing).
					refBtn := ui.ButtonBase().
						Key("usage-modal-refresh-btn").
						Label(a.t("quota.refresh")).
						Tooltip(a.t("quota.refresh")).
						Style(
							s.Width(28),
							s.Height(28),
							s.Radius(7),
							s.Align(s.Center),
							s.Justify(s.Center),
							s.Cursor(s.CursorPointer),
							s.Hover(s.Background(pal.SurfaceHover)),
							components.PressScale(0.94),
							components.HoverTransition,
						).OnClick(func() {
						a.refreshUsageModalAll(true)
					})
					refBtn.Children(func() {
						if rep.IsUpdating {
							ui.Spinner().Style(s.FontSize(13), s.TextColor(pal.TextMuted))
						} else {
							ui.Icon(icons.refresh).Style(s.FontSize(14), s.TextColor(pal.TextSecondary))
						}
					})

					components.IconButton(pal, a.t("menu.close"), icons.closeX, false).
						Key("usage-modal-close-btn").
						OnClick(func() {
							a.CloseUsageModal()
						})
				})
			})
		})

		// Scrollable main content body (retained ScrollView, hidden scrollbar for clean scroll).
		ui.ScrollView().Key("usage-modal-scroll").TrackScroll(mainScroll).Scrollbars(false).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Dynamic(func() {
				_ = dataRevSig.Get()
				_ = a.sig.settingsRev.Get()
				_ = a.sig.locale.Get()
				rep := a.cachedUsageModalReport()
				ui.Column().Style(s.Width(s.Fill), s.Gap(16), s.Padding(0, 0, 8, 0)).Children(func() {
					// 1. Real-Time Quota Section (2x2 donut ring cards + notice + budget guardrail).
					a.renderUsageQuotaSection(pal, rep, dark)

					// 2. Unified Cost / Token Activity Chart + Token Breakdown + Cache Savings Card.
					a.renderUsageActivityCard(pal, rep, dark, hoverSig)

					// 3. Per-Model Breakdown Table (shown when models exist).
					if len(rep.Models) > 0 {
						a.renderUsageModelBreakdownCard(pal, rep)
					}
				})
			})
		})
	})
}

type usageNavMatch struct{}

type usagePillMatch struct {
	prefix string
}

func (a *App) renderUsagePillSwitcher(pal components.Palette, keyPrefix string, active int, labels []string, onSelect func(int)) {
	tok := components.MesoSettingsTokens()
	ui.Row().Key(keyPrefix+"-track").Style(
		s.Padding(3),
		s.Radius(10),
		s.Background(tok.ControlBg),
		s.Gap(2),
		s.Align(s.Center),
		s.NoShrink(true),
	).Children(func() {
		for i, lbl := range labels {
			idx := i
			text := lbl
			sel := idx == active
			fg := pal.TextSecondary
			zIdx := 1
			if sel {
				fg = pal.Text
				zIdx = 0
			}
			btn := ui.ButtonBase().Key(fmt.Sprintf("%s-%d", keyPrefix, idx)).Label(text).Style(
				s.Padding(4, 9),
				s.Radius(7),
				s.ZIndex(zIdx),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.Cursor(s.CursorPointer),
				s.NoShrink(true),
				s.Hover(s.Background(pal.SurfaceHover.Alpha(0.45)), s.TextColor(pal.Text)),
				components.PressScale(0.97),
				components.HoverTransition,
			).OnClick(func() {
				if onSelect != nil {
					onSelect(idx)
				}
			})
			btn.Children(func() {
				if sel {
					ui.Box().Key(keyPrefix+"-thumb").PassThrough(true).Style(
						s.Position(s.Absolute),
						s.Left(0),
						s.Top(0),
						s.Right(0),
						s.Bottom(0),
						s.ZIndex(-1),
						s.Radius(7),
						s.Background(tok.SegThumbBg),
						s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Color: pal.ShadowThumb}),
						components.MatchPillTransition(usagePillMatch{prefix: keyPrefix}),
					)
				}
				ui.Text(text).Style(s.ZIndex(1), s.FontSize(11.5), s.FontWeight(components.WeightMedium), s.TextColor(fg), s.SingleLine(true))
			})
		}
	})
}

func (a *App) renderUsageQuotaSection(pal components.Palette, rep usageModalReport, dark bool) {
	trackHex := "#E5E7EB"
	if dark {
		trackHex = "#2E313A"
	}

	ui.Column().Key("usage-live-quota-section").Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
		// Header row: "实时额度" + live update status.
		ui.Row().Style(s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Align(s.Center)).Children(func() {
			ui.Text(a.t("usageModal.liveQuota")).Style(
				s.FontSize(12.5),
				s.FontWeight(components.WeightMedium),
				s.TextColor(pal.TextSecondary),
			)
			statusText := ""
			if rep.IsUpdating {
				statusText = a.t("usageModal.updating")
			} else if !a.UsageModal.LastUpdated.IsZero() {
				statusText = a.tf("usageModal.updatedAt", map[string]any{"time": a.UsageModal.LastUpdated.Format("15:04")})
			}
			if statusText != "" {
				ui.Text(statusText).Style(s.FontSize(11.5), s.TextColor(pal.TextMuted))
			}
		})

		// 2-column grid of circular ring quota cards.
		if len(rep.QuotaCards) > 0 {
			ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
				for i := 0; i < len(rep.QuotaCards); i += 2 {
					ui.Row().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
						a.renderUsageQuotaRingCard(pal, rep.QuotaCards[i], trackHex)
						if i+1 < len(rep.QuotaCards) {
							a.renderUsageQuotaRingCard(pal, rep.QuotaCards[i+1], trackHex)
						} else {
							ui.Box().Style(s.Grow(1), s.MinWidth(0))
						}
					})
				}
			})
		}

		// Notice for agents without a live quota endpoint.
		if len(rep.NoQuotaAgents) > 0 {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Padding(2, 2)).Children(func() {
				ui.Icon(icons.info).Style(s.FontSize(13), s.TextColor(pal.TextMuted), s.NoShrink(true))
				ui.Text(a.tf("usageModal.noQuotaNotice", map[string]any{
					"agents": strings.Join(rep.NoQuotaAgents, ", "),
				})).Style(s.FontSize(11.5), s.TextColor(pal.TextMuted), s.Grow(1), s.MinWidth(0))
			})
		}

		// Compact budget guardrail bar if configured and active.
		if rep.SelectedAgent == "" && (rep.Budget.DailyUSD > 0 || rep.Budget.MonthlyUSD > 0) && (rep.TodayCostUSD > 0 || rep.ThirtyDayCost > 0) {
			a.renderUsageBudgetGuardrail(pal, rep)
		}
	})
}

func (a *App) renderUsageQuotaRingCard(pal components.Palette, card usageQuotaCard, trackHex string) {
	fg, _, hexFg := usageToneColors(pal, card.Tone)
	ringSVG := usageDonutRingSVG(card.RemainingPct, hexFg, trackHex)
	paceText := a.t("usageModal.pace." + card.PaceKey)

	ui.Row().Key(card.Key).Style(
		s.Grow(1),
		s.MinWidth(0),
		s.Padding(12, 14),
		s.Radius(12),
		s.Background(pal.Surface),
		s.BorderWidth(0.5),
		s.BorderColor(pal.BorderSubtle),
		s.Align(s.Center),
		s.Gap(12),
	).Children(func() {
		// Circular vector progress ring + centered percentage.
		ui.Box().Style(s.Width(44), s.Height(44), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
			ui.Icon(ringSVG).Style(s.FontSize(44))
			ui.Box().PassThrough(true).Style(
				s.Position(s.Absolute),
				s.Left(0),
				s.Top(0),
				s.Width(s.Fill),
				s.Height(s.Fill),
				s.Align(s.Center),
				s.Justify(s.Center),
			).Children(func() {
				ui.Text(fmt.Sprintf("%d%%", card.RemainingPct)).Style(
					s.FontSize(11),
					s.FontWeight(components.WeightSemibold),
					s.FontFeatures(components.TabularNums),
					s.TextColor(pal.Text),
					s.SingleLine(true),
				)
			})
		})

		// Title + pace/reset metadata.
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(6), s.MinWidth(0)).Children(func() {
				a.renderUsageProviderIcon(card.Provider, 14, pal)
				ui.Text(card.Title).Style(
					s.FontSize(12.5),
					s.FontWeight(components.WeightMedium),
					s.TextColor(pal.Text),
					s.SingleLine(true),
					s.MinWidth(0),
				)
			})
			ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(5)).Children(func() {
					ui.Box().Style(s.Width(6), s.Height(6), s.Radius(components.RadiusPill), s.Background(fg), s.NoShrink(true))
					ui.Text(paceText).Style(s.FontSize(11.5), s.TextColor(fg), s.SingleLine(true))
				})
				if card.ResetText != "" {
					ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
						ui.Icon(icons.refresh).Style(s.FontSize(10.5), s.TextColor(pal.TextMuted), s.NoShrink(true))
						ui.Text(card.ResetText).Style(
							s.FontSize(11.5),
							s.FontFeatures(components.TabularNums),
							s.TextColor(pal.TextMuted),
							s.SingleLine(true),
						)
					})
				}
			})
		})
	})
}

func (a *App) renderUsageBudgetGuardrail(pal components.Palette, rep usageModalReport) {
	ui.Row().Key("usage-budget-strip").Style(
		s.Width(s.Fill),
		s.Padding(9, 12),
		s.Radius(10),
		s.Background(pal.Stage),
		s.BorderWidth(0.5),
		s.BorderColor(pal.BorderSubtle),
		s.Gap(16),
		s.Align(s.Center),
	).Children(func() {
		renderOne := func(key, label string, spent, capUSD float64) {
			if capUSD <= 0 {
				return
			}
			pct := math.Min(100, spent/capUSD*100)
			fill := pal.Success
			if pct >= 100 {
				fill = pal.Danger
			} else if pct >= rep.Budget.AlertThresholdP {
				fill = pal.Warning
			}
			ui.Column().Key(key).Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Align(s.Center)).Children(func() {
					ui.Text(label).Style(s.FontSize(11.5), s.TextColor(pal.TextSecondary), s.SingleLine(true))
					ui.Text(fmt.Sprintf("%s / %s (%.0f%%)", formatUsageUSD(spent), formatUsageUSD(capUSD), pct)).Style(
						s.FontSize(11),
						s.FontFeatures(components.TabularNums),
						s.TextColor(fill),
						s.SingleLine(true),
					)
				})
				ui.Box().Style(s.Width(s.Fill), s.Height(4), s.Radius(components.RadiusPill), s.Background(pal.SurfaceActive), s.Overflow(s.Clip)).Children(func() {
					if pct > 0 {
						ui.Box().Style(s.Width(s.Percent(float32(pct))), s.Height(s.Fill), s.Radius(components.RadiusPill), s.Background(fill), components.ProgressTransition)
					}
				})
			})
		}
		renderOne("budget-daily", a.t("usageModal.dailyBudget"), rep.TodayCostUSD, rep.Budget.DailyUSD)
		renderOne("budget-monthly", a.t("usageModal.monthlyBudget"), rep.ThirtyDayCost, rep.Budget.MonthlyUSD)
	})
}

func (a *App) renderUsageActivityCard(pal components.Palette, rep usageModalReport, dark bool, hoverSig *ui.Signal[int]) {
	ui.Column().Key("usage-activity-card").Style(
		s.Width(s.Fill),
		s.Padding(18, 20),
		s.Radius(12),
		s.Background(pal.Surface),
		s.BorderWidth(0.5),
		s.BorderColor(pal.BorderSubtle),
		s.Gap(12),
	).Children(func() {
		// Headline row + Cost / Tokens toggle.
		ui.Row().Style(s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Align(s.Start), s.Gap(12)).Children(func() {
			ui.Column().Style(s.Gap(6), s.MinWidth(0), s.Grow(1)).Children(func() {
				ui.Row().Style(s.Align(s.End), s.Gap(10), s.Wrap(true)).Children(func() {
					headline := formatUsageUSD(rep.TotalCostUSD)
					if rep.MetricIdx == usageMetricTokens {
						headline = formatUsageCompactTokens(rep.TotalTokens)
					}
					ui.Text(headline).Style(
						s.FontSize(26),
						s.FontWeight(components.WeightSemibold),
						s.FontFeatures(components.TabularNums),
						s.LetterSpacing(-0.5),
						s.TextColor(pal.Text),
						s.SingleLine(true),
					)
					ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Padding(0, 0, 4, 0)).Children(func() {
						ui.Text(a.tf("usageModal.sessionsMeta", map[string]any{"count": rep.SessionCount})).Style(
							s.FontSize(12),
							s.FontFeatures(components.TabularNums),
							s.TextColor(pal.TextMuted),
							s.SingleLine(true),
						)
						ui.Text(a.t("usageModal.apiEstimate")).Style(
							s.FontSize(11.5),
							s.TextColor(pal.TextMuted),
							s.SingleLine(true),
						)
						ui.Icon(icons.info).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
					})
				})

				// Activity caption + provider legend + hover readout.
				ui.Row().Style(s.Align(s.Center), s.Gap(10), s.Wrap(true)).Children(func() {
					actLbl := a.t("usageModal.dailyActivity")
					if rep.RangeIdx == usageRange24h {
						actLbl = a.t("usageModal.hourlyActivity")
					}
					ui.Text(actLbl).Style(s.FontSize(11.5), s.TextColor(pal.TextMuted), s.SingleLine(true))
					for _, p := range rep.ActiveLegend {
						ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
							ui.Box().Style(s.Width(7), s.Height(7), s.Radius(2), s.Background(usageProviderColor(p)))
							ui.Text(a.usageProviderLabel(p)).Style(s.FontSize(11.5), s.TextColor(pal.TextSecondary), s.SingleLine(true))
						})
					}
					ui.Text(func() string {
						hi := hoverSig.Get()
						if hi >= 0 && hi < len(rep.Buckets) {
							b := rep.Buckets[hi]
							if b.TotalCost > 0 || b.TotalToks > 0 {
								return fmt.Sprintf("· %s: %s (%s)", b.FullLabel, formatUsageUSD(b.TotalCost), formatUsageCompactTokens(b.TotalToks))
							}
						}
						return ""
					}).Style(
						s.FontSize(11.5),
						s.FontWeight(components.WeightMedium),
						s.FontFeatures(components.TabularNums),
						s.TextColor(pal.Text),
						s.SingleLine(true),
					)
				})
			})

			// Metric toggle: 费用 | Tokens.
			a.renderUsagePillSwitcher(pal, "usage-metric", rep.MetricIdx, []string{
				a.t("usageModal.metricCost"),
				a.t("usageModal.metricTokens"),
			}, func(idx int) {
				a.UsageModal.MetricIdx = idx
				a.markUsageModal()
			})
		})

		// Vertical rounded-top stacked bar chart.
		a.renderUsageBarChart(pal, rep, dark, hoverSig)

		components.Divider(pal)

		// Bottom 2-column footer: Token Breakdown (left) + Cache Savings (right).
		a.renderUsageTokenAndCacheFooter(pal, rep, dark)
	})
}

func (a *App) renderUsageBarChart(pal components.Palette, rep usageModalReport, dark bool, hoverSig *ui.Signal[int]) {
	maxVal := 0.0
	for _, b := range rep.Buckets {
		v := b.TotalCost
		if rep.MetricIdx == usageMetricTokens {
			v = float64(b.TotalToks)
		}
		if v > maxVal {
			maxVal = v
		}
	}

	const chartH = float32(138)
	axisMax := usageNiceAxisMax(maxVal)
	formatTick := func(v float64) string {
		if v <= 0 {
			return "0"
		}
		if rep.MetricIdx == usageMetricTokens {
			return formatUsageCompactTokens(int64(math.Round(v)))
		}
		return formatUsageUSD(v)
	}
	if rep.MetricIdx == usageMetricCost && maxVal == 0 {
		axisMax = 10
	} else if rep.MetricIdx == usageMetricTokens && maxVal == 0 {
		axisMax = 1000
	}

	barGap := float32(4)
	if len(rep.Buckets) <= 10 {
		barGap = 14
	}
	emptyTrack := pal.BorderSubtle.Alpha(0.55)
	if dark {
		emptyTrack = pal.BorderSubtle.Alpha(0.45)
	}

	ui.Column().Key("usage-bar-chart").Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(chartH), s.Gap(8), s.Align(s.Stretch)).Children(func() {
			// Left Y-axis ticks.
			ui.Column().Style(
				s.Width(48),
				s.Height(s.Fill),
				s.Justify(s.SpaceBetween),
				s.Align(s.End),
				s.NoShrink(true),
			).Children(func() {
				ui.Text(formatTick(axisMax)).Style(s.FontSize(10.5), s.FontFeatures(components.TabularNums), s.TextColor(pal.TextMuted), s.SingleLine(true))
				ui.Text(formatTick(axisMax/2)).Style(s.FontSize(10.5), s.FontFeatures(components.TabularNums), s.TextColor(pal.TextMuted), s.SingleLine(true))
				ui.Text("0").Style(s.FontSize(10.5), s.FontFeatures(components.TabularNums), s.TextColor(pal.TextMuted), s.SingleLine(true))
			})

			// Plot area with horizontal gridlines + stacked bars.
			ui.Box().Style(s.Grow(1), s.Height(s.Fill), s.MinWidth(0)).Children(func() {
				// Subtle gridlines at 0%, 50%, 100%.
				ui.Column().PassThrough(true).Style(
					s.Position(s.Absolute),
					s.Left(0),
					s.Top(0),
					s.Width(s.Fill),
					s.Height(s.Fill),
					s.Justify(s.SpaceBetween),
				).Children(func() {
					ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(pal.BorderSubtle.Alpha(0.55)))
					ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(pal.BorderSubtle.Alpha(0.55)))
					ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(pal.BorderSubtle))
				})

				if maxVal <= 0 {
					ui.Box().Style(
						s.Position(s.Absolute),
						s.Left(0),
						s.Top(0),
						s.Width(s.Fill),
						s.Height(s.Fill),
						s.Align(s.Center),
						s.Justify(s.Center),
					).Children(func() {
						ui.Text(a.t("usageModal.emptyActivity")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
					})
					return
				}

				ui.Row().Style(
					s.Width(s.Fill),
					s.Height(s.Fill),
					s.Gap(barGap),
					s.Align(s.End),
					s.Padding(2, 2, 1, 2),
				).Children(func() {
					for i, item := range rep.Buckets {
						idx := i
						b := item
						totalVal := b.TotalCost
						if rep.MetricIdx == usageMetricTokens {
							totalVal = float64(b.TotalToks)
						}
						col := ui.ButtonBase().
							Key(fmt.Sprintf("usage-bar-%d", idx)).
							Label(b.FullLabel).
							Style(
								s.Grow(1),
								s.Height(s.Fill),
								s.Align(s.Center),
								s.Justify(s.End),
								s.MinWidth(0),
							).OnHover(func(in bool) {
							if in {
								if a.UsageModal.HoverBucket != idx {
									a.UsageModal.HoverBucket = idx
									hoverSig.Set(idx)
								}
							} else if a.UsageModal.HoverBucket == idx {
								a.UsageModal.HoverBucket = -1
								hoverSig.Set(-1)
							}
						})
						col.Children(func() {
							if totalVal <= 0 || len(b.Segments) == 0 {
								ui.Box().Style(s.Width(s.Fill), s.MaxWidth(24), s.Height(2), s.Radius(1), s.Background(emptyTrack))
								return
							}
							totalPx := float32(math.Max(6, math.Round((totalVal/axisMax)*float64(chartH-6))))
							ui.Column().Style(
								s.Width(s.Fill),
								s.MaxWidth(24),
								s.Height(totalPx),
								s.Justify(s.End),
								s.Radius(4, 4, 1, 1),
								s.Overflow(s.Clip),
							).Children(func() {
								for si := len(b.Segments) - 1; si >= 0; si-- {
									seg := b.Segments[si]
									sv := seg.CostUSD
									if rep.MetricIdx == usageMetricTokens {
										sv = float64(seg.Tokens)
									}
									if sv <= 0 {
										continue
									}
									segPx := float32(math.Max(2, math.Round((sv/totalVal)*float64(totalPx))))
									baseFill := usageProviderColor(seg.Provider)
									barIdx := idx
									ui.Box().Style(
										s.Width(s.Fill),
										s.Height(segPx),
										s.Background(func() s.Color {
											if hoverSig.Get() == barIdx {
												return baseFill.Alpha(0.82)
											}
											return baseFill
										}),
									)
								}
							})
						})
					}
				})
			})
		})

		// X-axis ticks (start, mid, end).
		if n := len(rep.Buckets); n > 0 {
			ui.Row().Style(s.Width(s.Fill), s.Padding(0, 2, 0, 56), s.Justify(s.SpaceBetween)).Children(func() {
				ui.Text(rep.Buckets[0].Label).Style(s.FontSize(10.5), s.FontFeatures(components.TabularNums), s.TextColor(pal.TextMuted))
				ui.Text(rep.Buckets[n/2].Label).Style(s.FontSize(10.5), s.FontFeatures(components.TabularNums), s.TextColor(pal.TextMuted))
				ui.Text(rep.Buckets[n-1].Label).Style(s.FontSize(10.5), s.FontFeatures(components.TabularNums), s.TextColor(pal.TextMuted))
			})
		}
	})
}

func (a *App) renderUsageTokenAndCacheFooter(pal components.Palette, rep usageModalReport, dark bool) {
	colCached := s.Hex("#6366F1")
	colUncached := s.Hex("#71717A")
	colOutput := s.Hex("#F59E0B")
	trackCol := pal.SurfaceActive
	if dark {
		trackCol = pal.BorderSubtle
	}

	total := float64(rep.CachedRead + rep.UncachedIn + rep.OutputTok)
	pctCached, pctUncached, pctOutput := float32(0), float32(0), float32(0)
	if total > 0 {
		pctCached = float32(float64(rep.CachedRead) / total * 100)
		pctUncached = float32(float64(rep.UncachedIn) / total * 100)
		pctOutput = float32(float64(rep.OutputTok) / total * 100)
	}

	ui.Row().Key("usage-token-footer").Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(16)).Children(func() {
		// Left: Token Composition stacked bar + legend.
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(8)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Align(s.Center)).Children(func() {
				ui.Text(a.t("usageModal.tokenBreakdown")).Style(
					s.FontSize(12),
					s.FontWeight(components.WeightMedium),
					s.TextColor(pal.TextSecondary),
				)
				ui.Text(a.tf("usageModal.cacheHitRate", map[string]any{
					"pct": fmt.Sprintf("%.1f%%", rep.CacheHitPct),
				})).Style(
					s.FontSize(11.5),
					s.FontFeatures(components.TabularNums),
					s.TextColor(pal.TextMuted),
				)
			})

			// Stacked pill bar.
			ui.Row().Style(
				s.Width(s.Fill),
				s.Height(7),
				s.Radius(components.RadiusPill),
				s.Background(trackCol),
				s.Overflow(s.Clip),
				s.Gap(1),
			).Children(func() {
				if pctCached > 0 {
					ui.Box().Style(s.Width(s.Percent(pctCached)), s.Height(s.Fill), s.Background(colCached), components.ProgressTransition)
				}
				if pctUncached > 0 {
					ui.Box().Style(s.Width(s.Percent(pctUncached)), s.Height(s.Fill), s.Background(colUncached), components.ProgressTransition)
				}
				if pctOutput > 0 {
					ui.Box().Style(s.Width(s.Percent(pctOutput)), s.Height(s.Fill), s.Background(colOutput), components.ProgressTransition)
				}
			})

			// Dot legend.
			ui.Row().Style(s.Gap(12), s.Align(s.Center), s.Wrap(true)).Children(func() {
				legendItem := func(col s.Color, label string, val int64) {
					ui.Row().Style(s.Gap(5), s.Align(s.Center)).Children(func() {
						ui.Box().Style(s.Width(7), s.Height(7), s.Radius(2), s.Background(col))
						ui.Text(label).Style(s.FontSize(11.5), s.TextColor(pal.TextMuted), s.SingleLine(true))
						ui.Text(formatUsageCompactTokens(val)).Style(
							s.FontSize(11.5),
							s.FontWeight(components.WeightMedium),
							s.FontFeatures(components.TabularNums),
							s.TextColor(pal.Text),
							s.SingleLine(true),
						)
					})
				}
				legendItem(colCached, a.t("usageModal.tokCached"), rep.CachedRead)
				legendItem(colUncached, a.t("usageModal.tokUncached"), rep.UncachedIn)
				legendItem(colOutput, a.t("usageModal.tokOutput"), rep.OutputTok)
			})
		})

		// Right: Cache Savings callout.
		ui.Column().Style(
			s.Width(164),
			s.Padding(2, 0, 2, 16),
			s.BorderWidth(0, 0, 0, 0.5),
			s.BorderColor(pal.BorderSubtle),
			s.Gap(3),
			s.NoShrink(true),
		).Children(func() {
			ui.Text(a.t("usageModal.cacheSavings")).Style(s.FontSize(11.5), s.TextColor(pal.TextMuted), s.SingleLine(true))
			ui.Text(formatUsageUSD(rep.CacheSavingsUS)).Style(
				s.FontSize(20),
				s.FontWeight(components.WeightSemibold),
				s.FontFeatures(components.TabularNums),
				s.TextColor(pal.Success),
				s.SingleLine(true),
			)
			ui.Text(a.tf("usageModal.totalTokensLine", map[string]any{
				"tokens": formatUsageCompactTokens(rep.TotalTokens),
			})).Style(
				s.FontSize(11.5),
				s.FontFeatures(components.TabularNums),
				s.TextColor(pal.TextMuted),
				s.SingleLine(true),
			)
		})
	})
}

func (a *App) renderUsageModelBreakdownCard(pal components.Palette, rep usageModalReport) {
	limit := min(8, len(rep.Models))
	ui.Column().Key("usage-models-card").Style(
		s.Width(s.Fill),
		s.Padding(14, 16),
		s.Radius(12),
		s.Background(pal.Surface),
		s.BorderWidth(0.5),
		s.BorderColor(pal.BorderSubtle),
		s.Gap(8),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Align(s.Center)).Children(func() {
			ui.Text(a.t("usageModal.modelBreakdown")).Style(
				s.FontSize(12.5),
				s.FontWeight(components.WeightMedium),
				s.TextColor(pal.TextSecondary),
			)
			ui.Text(a.tf("usageModal.modelCount", map[string]any{"count": len(rep.Models)})).Style(
				s.FontSize(11.5),
				s.TextColor(pal.TextMuted),
			)
		})

		// Table header.
		ui.Row().Style(
			s.Width(s.Fill),
			s.Padding(4, 8),
			s.Radius(6),
			s.Background(pal.Stage),
			s.Align(s.Center),
			s.Gap(8),
		).Children(func() {
			ui.Text(a.t("usageModal.colModel")).Style(s.Grow(1), s.MinWidth(0), s.FontSize(11), s.TextColor(pal.TextMuted))
			ui.Text(a.t("usageModal.colCalls")).Style(s.Width(52), s.FontSize(11), s.TextColor(pal.TextMuted))
			ui.Text(a.t("usageModal.colCache")).Style(s.Width(64), s.FontSize(11), s.TextColor(pal.TextMuted))
			ui.Text(a.t("usageModal.colTokens")).Style(s.Width(72), s.FontSize(11), s.TextColor(pal.TextMuted))
			ui.Text(a.t("usageModal.colCost")).Style(s.Width(74), s.FontSize(11), s.TextColor(pal.TextMuted))
		})

		for i := 0; i < limit; i++ {
			m := rep.Models[i]
			ui.Row().Key(fmt.Sprintf("usage-model-row-%d", i)).Style(
				s.Width(s.Fill),
				s.Padding(6, 8),
				s.Align(s.Center),
				s.Gap(8),
				s.BorderWidth(0.5, 0, 0, 0),
				s.BorderColor(pal.BorderSubtle.Alpha(0.6)),
			).Children(func() {
				ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Box().Style(s.Width(6), s.Height(6), s.Radius(components.RadiusPill), s.Background(usageProviderColor(m.Provider)), s.NoShrink(true))
					ui.Text(m.Model).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true), s.MinWidth(0))
				})
				ui.Text(fmt.Sprintf("%d", m.Calls)).Style(s.Width(52), s.FontSize(11.5), s.FontFeatures(components.TabularNums), s.TextColor(pal.TextSecondary))
				ui.Text(fmt.Sprintf("%.0f%%", m.CacheHitPct)).Style(s.Width(64), s.FontSize(11.5), s.FontFeatures(components.TabularNums), s.TextColor(pal.TextSecondary))
				ui.Text(formatUsageCompactTokens(m.TotalTokens)).Style(s.Width(72), s.FontSize(11.5), s.FontFeatures(components.TabularNums), s.TextColor(pal.TextSecondary))
				ui.Text(formatUsageUSD(m.CostUSD)).Style(s.Width(74), s.FontSize(12), s.FontWeight(components.WeightMedium), s.FontFeatures(components.TabularNums), s.TextColor(pal.Text))
			})
		}
	})
}
