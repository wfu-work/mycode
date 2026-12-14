package mycodeui

import (
	"errors"
	"math"
	"strconv"
	"time"

	"mycode/internal/agent"
	"mycode/internal/components"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) closeQuotaPopover() {
	if a.sig.quotaPopoverOpen != nil && a.sig.quotaPopoverOpen.Peek() {
		a.sig.quotaPopoverOpen.Set(false)
	}
}

func (a *App) openQuotaView() {
	if a.isQuotaMonitorPluginEnabled() {
		a.OpenUsageModal()
		return
	}
	a.ShowSettings = false
	a.ShowPluginCenter = false
	a.ClosePluginPopover()
	a.CloseTaskOverview()
	a.closeTopBarMenu()
	if a.sig.quotaPopoverOpen != nil {
		a.sig.quotaPopoverOpen.Set(true)
	}
	a.markScreen()
	a.Sync()
}

func (a *App) renderQuotaPopover(pal components.Palette) {
	open := a.sig.quotaPopoverOpen
	if open == nil {
		open = ui.NewSignal(false)
	}
	trigger := components.IconButton(pal, a.t("quota.shortcut"), icons.gauge, false).
		Key("agent-usage").
		Tooltip(a.t("quota.shortcut")).
		Style(
			s.Width(28),
			s.Height(28),
			s.Background(func() s.Color {
				if open.Get() {
					return pal.SurfaceActive
				}
				return s.Transparent
			}),
		).
		OnClick(func() {
			next := !open.Peek()
			if next {
				a.ClosePluginPopover()
				a.CloseTaskOverview()
				a.closeTopBarMenu()
			}
			open.Set(next)
		})
	ui.PopoverBase(trigger, open, func(panel ui.Element) {
		panel.Key("quota-popover").Style(components.MenuSurface(pal), components.PopoverDownTransition,
			s.Width(352), s.Padding(14), s.Gap(10)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Padding(0, 2, 0, 2), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
				ui.Text(a.t("quota.title")).Style(s.FontSize(14), s.FontWeight(components.WeightSemibold),
					s.LetterSpacing(components.TrackingHeading), s.TextColor(pal.Text))
				ui.Dynamic(func() {
					a.sig.settingsRev.Get()
					if len(a.quota.tracked) == 0 {
						return
					}
					canRefresh := a.canRefreshQuota()
					components.IconButton(pal, a.t("quota.refresh"), icons.refresh, false).
						Key("quota-popover-refresh").
						Tooltip(a.t("quota.refresh")).
						Disabled(!canRefresh).
						Style(s.Width(26), s.Height(26), s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault))).
						OnClick(func() { a.refreshAgentQuotas(true) })
				})
			})
			ui.Dynamic(func() {
				// Quota polling and tracking changes invalidate the settings and this view.
				a.sig.settingsRev.Get()
				if len(a.quota.tracked) == 0 {
					components.Inset(pal).Style(s.Padding(12)).Children(func() {
						ui.Text(a.t("quota.empty")).Style(s.FontSize(12), s.TextColor(pal.TextSecondary))
					})
					return
				}
				ui.ScrollView().Key("quota-popover-list").Scrollbars(false).Style(s.Width(s.Fill), s.MaxHeight(400), s.Gap(10)).Children(func() {
					for _, model := range a.providerCatalog() {
						if a.quota.tracked[model.Provider] {
							a.renderQuotaSummary(pal, model)
						}
					}
				})
			})
		})
	}, ui.Placement{Side: ui.SideBottom, Align: s.End, Offset: 8, EdgeMargin: 12})
}

func (a *App) renderQuotaSummary(pal components.Palette, model modelOption) {
	provider := model.Provider
	entry := a.quota.entries[provider]
	installed := a.CLIStatus[agent.Provider(provider)].Installed
	status := a.t("quota.unavailable")
	if installed {
		status = a.quotaStatus(provider, entry)
	}
	components.Card(pal).Key("quota-agent-"+string(provider)).Style(
		components.SettingsGroupSurface(pal), s.Radius(12), s.Padding(12, 14), s.Gap(10),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
			ui.Box().Style(
				s.Width(30), s.Height(30), s.Radius(8),
				s.Background(pal.SurfaceMuted), s.BorderWidth(1), s.BorderColor(pal.BorderSubtle),
				s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			).Children(func() {
				a.renderProviderIcon(provider, 16, pal)
			})
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text(model.Name).Style(s.FontSize(13), s.FontWeight(components.WeightSemibold), s.TextColor(pal.Text), s.SingleLine(true))
				ui.Text(status).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
			})
		})
		if installed && entry != nil && (len(entry.reading.Windows) > 0 || len(entry.reading.Details) > 0) {
			components.Divider(pal)
			ui.Column().Style(s.Width(s.Fill), s.Gap(11)).Children(func() {
				a.renderQuotaReading(pal, entry.reading, true)
			})
		}
	})
}

func (a *App) renderQuotaControls(pal components.Palette) {
	a.renderQuotaControlsStyled(pal, false)
}

func (a *App) renderQuotaControlsEmbedded(pal components.Palette) {
	a.renderQuotaControlsStyled(pal, true)
}

func (a *App) renderQuotaControlsStyled(pal components.Palette, embedded bool) {
	tok := components.MesoSettingsTokens()
	rowAttrs := []s.Attr{
		s.Width(s.Fill),
		s.Gap(10),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
	}
	if embedded {
		rowAttrs = append(rowAttrs, s.Padding(12, 16))
	} else {
		rowAttrs = append(rowAttrs,
			s.Radius(12),
			s.Background(tok.GroupBg),
			s.BorderWidth(0.5),
			s.BorderColor(tok.GroupRim),
			s.Padding(10, 14),
		)
	}
	ui.Row().Key("quota-controls").Style(rowAttrs...).Children(func() {
		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(10), s.Align(s.Center)).Children(func() {
			ui.Box().Style(
				s.Width(28),
				s.Height(28),
				s.Radius(8),
				s.Background(tok.AccentTint),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.NoShrink(true),
			).Children(func() {
				ui.Icon(icons.gauge).Style(s.FontSize(14), s.TextColor(pal.Link))
			})
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1.5)).Children(func() {
				ui.Text(a.t("quota.title")).Style(s.FontSize(12.5), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
				ui.Text(a.tf("quota.subtitle", map[string]any{"minutes": int(quotaPollInterval / time.Minute)})).
					Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
			})
		})
		ui.Dynamic(func() {
			_ = a.sig.settingsRev.Get()
			canRefresh := a.canRefreshQuota()
			btn := ui.ButtonBase().Key("quota-refresh").
				Label(a.t("quota.refresh")).
				Disabled(!canRefresh).
				Style(
					s.Height(26),
					s.Padding(0, 10),
					s.Radius(7),
					s.Background(tok.ControlBg),
					s.BorderWidth(0.5),
					s.BorderColor(tok.GroupRim),
					s.Gap(5),
					s.Align(s.Center),
					s.Cursor(s.CursorPointer),
					s.NoShrink(true),
					s.Hover(s.Background(pal.SurfaceHover)),
					s.Disabled(s.Opacity(0.5), s.Cursor(s.CursorDefault)),
					components.PressScale(0.97),
					components.HoverTransition,
				).
				OnClick(func() { a.refreshAgentQuotas(true) })
			btn.Children(func() {
				ui.Icon(icons.refresh).Style(s.FontSize(11.5), s.TextColor(pal.TextMuted))
				ui.Text(a.t("quota.refresh")).Style(s.FontSize(11.5), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextSecondary), s.SingleLine(true))
			})
		})
	})
}

func (a *App) canRefreshQuota() bool {
	now := time.Now()
	for p := range a.quota.tracked {
		if !a.CLIStatus[agent.Provider(p)].Installed || a.quota.retryAt[p].After(now) {
			continue
		}
		if entry := a.quota.entries[p]; entry == nil || entry.cancel == nil {
			return true
		}
	}
	return false
}

func (a *App) renderAgentQuota(pal components.Palette, model modelOption, installed bool) {
	a.renderAgentQuotaWithHeader(pal, model, installed, false)
}

func (a *App) renderAgentQuotaStandalone(pal components.Palette, model modelOption, installed bool) {
	a.renderAgentQuotaWithHeader(pal, model, installed, true)
}

func (a *App) renderAgentQuotaWithHeader(pal components.Palette, model modelOption, installed, showAgentIdentity bool) {
	provider := model.Provider
	if !a.providerRegistry().SupportsQuota(agent.Provider(provider)) {
		return
	}
	showQuota := func() bool {
		_ = a.sig.settingsRev.Get()
		inst := installed || a.CLIStatus[agent.Provider(provider)].Installed
		return inst || a.quota.tracked[provider]
	}
	ui.Show(showQuota, func() {
		trackedSig := ui.NewSignal(a.quota.tracked[provider])
		ui.Effect(func() {
			_ = a.sig.settingsRev.Get()
			if cur := a.quota.tracked[provider]; trackedSig.Peek() != cur {
				trackedSig.Set(cur)
			}
		})
		tok := components.MesoSettingsTokens()
		colKey := "agent-quota"
		if showAgentIdentity {
			colKey = "agent-quota-" + string(provider)
		}
		ui.Column().Key(colKey).Style(s.Width(s.Fill), s.Gap(0)).Children(func() {
			if showAgentIdentity {
				ui.Box().Style(s.Width(s.Fill), s.Padding(0, 16)).Children(func() {
					ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.Background(pal.BorderSubtle))
				})
			} else {
				ui.Box().Style(s.Width(s.Fill), s.Padding(9, 0, 9, 0)).Children(func() {
					ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.Background(pal.BorderSubtle))
				})
			}
			bodyAttrs := []s.Attr{s.Width(s.Fill), s.Gap(9)}
			if showAgentIdentity {
				bodyAttrs = append(bodyAttrs, s.Padding(11, 16))
			}
			ui.Column().Style(bodyAttrs...).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12)).Children(func() {
					if showAgentIdentity {
						ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(10)).Children(func() {
							ui.Box().Style(
								s.Width(28),
								s.Height(28),
								s.Radius(8),
								s.Background(tok.NestedCardBg),
								s.BorderWidth(0.5),
								s.BorderColor(tok.GroupRim),
								s.Align(s.Center),
								s.Justify(s.Center),
								s.NoShrink(true),
							).Children(func() {
								a.renderProviderIcon(provider, 15, pal)
							})
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1.5)).Children(func() {
								ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
									ui.Text(model.Name).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
									if model.CLI != "" {
										ui.Box().Style(s.Padding(1, 5.5), s.Radius(components.RadiusPill), s.Background(tok.ControlBg), s.NoShrink(true)).Children(func() {
											ui.Text(model.CLI).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(10), s.TextColor(pal.TextMuted), s.SingleLine(true))
										})
									}
								})
								ui.Dynamic(func() {
									_ = a.sig.settingsRev.Get()
									inst := installed || a.CLIStatus[agent.Provider(provider)].Installed
									if a.quota.tracked[provider] && inst {
										entry := a.quota.entries[provider]
										ui.Text(a.quotaStatus(provider, entry)).
											Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
									} else {
										ui.Text(a.t("quota.tracking")).
											Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
									}
								})
							})
						})
					} else {
						ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(8)).Children(func() {
							ui.Text(a.t("quota.tracking")).Style(s.FontSize(12.5), s.TextColor(pal.TextSecondary), s.NoShrink(true))
							ui.Dynamic(func() {
								_ = a.sig.settingsRev.Get()
								inst := installed || a.CLIStatus[agent.Provider(provider)].Installed
								if a.quota.tracked[provider] && inst {
									entry := a.quota.entries[provider]
									ui.Text(a.quotaStatus(provider, entry)).
										Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true), s.MinWidth(0), s.Grow(1))
								}
							})
						})
					}
					label := a.tf("quota.toggle", map[string]any{"agent": model.Name})
					components.Switch(pal, "quota-switch-"+string(provider), trackedSig, label, func(enabled bool) {
						a.setAgentQuotaTracking(provider, enabled)
					})
				})
				ui.Dynamic(func() {
					_ = a.sig.settingsRev.Get()
					inst := installed || a.CLIStatus[agent.Provider(provider)].Installed
					if entry := a.quota.entries[provider]; a.quota.tracked[provider] && inst && entry != nil &&
						(len(entry.reading.Windows) > 0 || len(entry.reading.Details) > 0) {
						ui.Column().Key("agent-quota-card").Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
							a.renderQuotaReadingGrid(pal, tok, entry.reading)
						})
					}
				})
			})
		})
	})
}

type quotaTier int

const (
	quotaTierHealthy quotaTier = iota
	quotaTierLow
	quotaTierExhausted
)

type quotaWindowVisual struct {
	Tier        quotaTier
	ClampedUsed float64
	Percent     int
	Fill        s.Color
	Track       s.Color
	Text        s.Color
	BadgeBg     s.Color
	BadgeBorder s.Color
	StatusKey   string
}

func resolveQuotaWindowVisual(used float64) quotaWindowVisual {
	clamped := math.Max(0, math.Min(100, used))
	pct := int(math.Round(math.Max(0, used)))
	switch {
	case pct >= 100:
		return quotaWindowVisual{
			Tier:        quotaTierExhausted,
			ClampedUsed: 100,
			Percent:     pct,
			Fill:        s.LightDark(s.Hex("#EF4444"), s.Hex("#F87171")),
			Track:       s.LightDark(s.RGBA(239, 68, 68, 0.20), s.RGBA(248, 113, 113, 0.24)),
			Text:        s.LightDark(s.Hex("#DC2626"), s.Hex("#F87171")),
			BadgeBg:     s.LightDark(s.RGBA(239, 68, 68, 0.12), s.RGBA(248, 113, 113, 0.20)),
			BadgeBorder: s.LightDark(s.RGBA(239, 68, 68, 0.26), s.RGBA(248, 113, 113, 0.34)),
			StatusKey:   "quota.statusExhausted",
		}
	case pct >= 80:
		return quotaWindowVisual{
			Tier:        quotaTierLow,
			ClampedUsed: clamped,
			Percent:     pct,
			Fill:        s.LightDark(s.Hex("#F59E0B"), s.Hex("#FBBF24")),
			Track:       s.LightDark(s.RGBA(245, 158, 11, 0.18), s.RGBA(251, 191, 36, 0.22)),
			Text:        s.LightDark(s.Hex("#B45309"), s.Hex("#FBBF24")),
			BadgeBg:     s.LightDark(s.RGBA(245, 158, 11, 0.14), s.RGBA(251, 191, 36, 0.18)),
			BadgeBorder: s.LightDark(s.RGBA(245, 158, 11, 0.30), s.RGBA(251, 191, 36, 0.34)),
			StatusKey:   "quota.statusLow",
		}
	default:
		return quotaWindowVisual{
			Tier:        quotaTierHealthy,
			ClampedUsed: clamped,
			Percent:     pct,
			Fill:        s.LightDark(s.Hex("#10B981"), s.Hex("#34D399")),
			Track:       s.LightDark(s.RGBA(15, 23, 42, 0.09), s.RGBA(255, 255, 255, 0.14)),
			Text:        s.LightDark(s.Hex("#059669"), s.Hex("#34D399")),
			BadgeBg:     s.LightDark(s.RGBA(16, 185, 129, 0.11), s.RGBA(52, 211, 153, 0.16)),
			BadgeBorder: s.LightDark(s.RGBA(16, 185, 129, 0.24), s.RGBA(52, 211, 153, 0.30)),
		}
	}
}

func (a *App) renderQuotaReading(pal components.Palette, reading agent.Quota, compact bool) {
	for i, window := range reading.Windows {
		a.renderQuotaWindow(pal, strconv.Itoa(i), window, compact)
	}
	for i, detail := range reading.Details {
		ui.Text(detail).Key("quota-detail-"+strconv.Itoa(i)).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
	}
}

// renderQuotaReadingGrid renders quota windows as a crisp 2-column Meso tile
// grid inside Settings -> Agents cards so multi-window providers stay compact.
func (a *App) renderQuotaReadingGrid(pal components.Palette, tok components.SettingsTokens, reading agent.Quota) {
	tileBg := s.LightDark(s.Hex("#FAFAFC"), s.RGBA(255, 255, 255, 0.035))
	renderTile := func(idx int, window agent.QuotaWindow) {
		ui.Box().Key("quota-tile-"+strconv.Itoa(idx)).Style(
			s.Grow(1),
			s.MinWidth(0),
			s.Radius(9),
			s.Background(tileBg),
			s.BorderWidth(0.5),
			s.BorderColor(tok.GroupRim),
			s.Padding(9, 11),
		).Children(func() {
			a.renderQuotaWindow(pal, strconv.Itoa(idx), window, true)
		})
	}
	wins := reading.Windows
	for i := 0; i < len(wins); i += 2 {
		if i+1 < len(wins) {
			left, right := wins[i], wins[i+1]
			lIdx, rIdx := i, i+1
			ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
				renderTile(lIdx, left)
				renderTile(rIdx, right)
			})
		} else {
			renderTile(i, wins[i])
		}
	}
	for i, detail := range reading.Details {
		ui.Text(detail).Key("quota-detail-"+strconv.Itoa(i)).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
	}
}

func (a *App) quotaStatus(p Provider, entry *quotaEntry) string {
	switch {
	case a.quota.retryAt[p].After(time.Now()):
		return a.tf("quota.retry", map[string]any{"time": quotaLocalTime(a.quota.retryAt[p])})
	case entry == nil || entry.cancel != nil:
		return a.t("quota.loading")
	case errors.Is(entry.err, agent.ErrQuotaUnavailable):
		return a.t("quota.unavailable")
	case entry.err != nil:
		return a.t("quota.failed")
	default:
		checked := a.tf("quota.checked", map[string]any{"time": quotaLocalTime(entry.checkedAt)})
		if entry.reading.Plan == "" {
			return checked
		}
		return a.tf("quota.plan", map[string]any{"plan": entry.reading.Plan}) + " · " + checked
	}
}

func (a *App) renderQuotaWindow(pal components.Palette, key string, window agent.QuotaWindow, compact bool) {
	label := a.quotaWindowLabel(window)
	vis := resolveQuotaWindowVisual(window.UsedPercent)
	renderStatusBadge := func() {
		ui.Box().Key("quota-status-"+key).Style(
			s.Padding(1, 6),
			s.Radius(components.RadiusPill),
			s.Background(vis.BadgeBg),
			s.BorderWidth(1),
			s.BorderColor(vis.BadgeBorder),
			s.NoShrink(true),
		).Children(func() {
			ui.Text(a.t(vis.StatusKey)).Style(
				s.FontSize(10),
				s.FontWeight(components.WeightSemibold),
				s.TextColor(vis.Text),
				s.SingleLine(true),
			)
		})
	}
	ui.Column().Key("quota-window-"+key).Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(6), s.MinWidth(0), s.Grow(1)).Children(func() {
				ui.Box().Style(
					s.Width(6), s.Height(6), s.Radius(components.RadiusPill),
					s.Background(vis.Fill), s.NoShrink(true),
				)
				ui.Text(label).Style(
					s.FontSize(12), s.FontWeight(components.WeightMedium),
					s.TextColor(pal.Text), s.SingleLine(true), s.MinWidth(0), s.Grow(1),
				)
			})
			ui.Row().Style(s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
				if !compact && !window.ResetsAt.IsZero() {
					ui.Text(a.tf("quota.reset", map[string]any{"time": quotaLocalTime(window.ResetsAt)})).
						Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
				}
				if !compact && vis.StatusKey != "" {
					renderStatusBadge()
				}
				ui.Text(a.tf("quota.used", map[string]any{"percent": vis.Percent})).
					Style(
						s.FontSize(11.5), s.FontWeight(components.WeightSemibold),
						s.TextColor(vis.Text), s.FontFeatures(components.TabularNums),
						s.SingleLine(true), s.NoShrink(true),
					)
			})
		})
		ui.Box().Key("quota-track-"+key).Style(
			s.Width(s.Fill),
			s.Height(6),
			s.Radius(components.RadiusPill),
			s.Background(vis.Track),
			s.Overflow(s.Clip),
		).Children(func() {
			if vis.ClampedUsed > 0 {
				ui.Box().Key("quota-fill-"+key).Style(
					s.Height(s.Fill),
					s.Width(s.Percent(float32(vis.ClampedUsed))),
					s.MinWidth(6),
					s.Radius(components.RadiusPill),
					s.Background(vis.Fill),
					components.ProgressTransition,
				)
			}
		})
		if compact && (vis.StatusKey != "" || !window.ResetsAt.IsZero()) {
			justify := s.End
			if vis.StatusKey != "" && !window.ResetsAt.IsZero() {
				justify = s.SpaceBetween
			} else if vis.StatusKey != "" {
				justify = s.Start
			}
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(justify), s.Gap(8)).Children(func() {
				if vis.StatusKey != "" {
					renderStatusBadge()
				}
				if !window.ResetsAt.IsZero() {
					ui.Text(a.tf("quota.reset", map[string]any{"time": quotaLocalTime(window.ResetsAt)})).
						Style(s.FontSize(10.5), s.TextColor(pal.TextMuted), s.SingleLine(true))
				}
			})
		}
	})
}

func (a *App) quotaWindowLabel(window agent.QuotaWindow) string {
	var period string
	switch window.Minutes {
	case 0:
		return window.Name
	case 300:
		period = a.t("quota.fiveHours")
	case 1440:
		period = a.t("quota.daily")
	case 10080:
		period = a.t("quota.weekly")
	case 43200:
		period = a.t("quota.monthly")
	default:
		period = a.tf("quota.minutes", map[string]any{"minutes": window.Minutes})
	}
	if window.Name == "" {
		return period
	}
	return a.tf("quota.namedWindow", map[string]any{"name": window.Name, "window": period})
}

func quotaLocalTime(value time.Time) string {
	local := value.Local()
	y, m, d := time.Now().Date()
	yy, mm, dd := local.Date()
	if y == yy && m == mm && d == dd {
		return local.Format("15:04")
	}
	return local.Format("01-02 15:04")
}
