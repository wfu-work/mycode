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

func (a *App) openQuotaView() {
	a.ShowSettings = false
	if a.SidebarHidden {
		a.SidebarHidden = false
		a.markScreen()
	}
	if a.sig.quotaPopoverOpen != nil {
		a.sig.quotaPopoverOpen.Set(true)
	}
	a.Sync()
}

func (a *App) renderQuotaPopover(pal components.Palette) {
	open := a.sig.quotaPopoverOpen
	if open == nil {
		open = ui.NewSignal(false)
	}
	trigger := components.IconButton(pal, a.t("quota.shortcut"), icons.gauge, false).
		Key("agent-usage").Style(s.Background(func() s.Color {
		if open.Get() {
			return pal.SurfaceActive
		}
		return s.Transparent
	})).OnClick(func() { open.Set(!open.Peek()) })
	ui.PopoverBase(trigger, open, func(panel ui.Element) {
		panel.Key("quota-popover").Style(components.MenuSurface(pal), components.PopoverUpTransition,
			s.Width(320), s.Padding(12), s.Gap(12)).Children(func() {
			ui.Text(a.t("quota.title")).Style(s.Padding(0, 4), s.FontSize(14), s.FontWeight(components.WeightSemibold),
				s.LetterSpacing(components.TrackingHeading), s.TextColor(pal.Text))
			ui.Dynamic(func() {
				// Quota polling and tracking changes invalidate the settings and this view.
				a.sig.settingsRev.Get()
				if len(a.quota.tracked) == 0 {
					components.Inset(pal).Style(s.Padding(12)).Children(func() {
						ui.Text(a.t("quota.empty")).Style(s.FontSize(12), s.TextColor(pal.TextSecondary))
					})
					return
				}
				ui.ScrollView().Key("quota-popover-list").Style(s.Width(s.Fill), s.MaxHeight(340), s.Gap(8)).Children(func() {
					for _, model := range a.providerCatalog() {
						if a.quota.tracked[model.Provider] {
							a.renderQuotaSummary(pal, model)
						}
					}
				})
			})
		})
	}, ui.Placement{Side: ui.SideTop, Align: s.End, Offset: 6, EdgeMargin: 8})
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
		s.Background(pal.Stage), s.Radius(components.RadiusControl), s.Padding(10, 12), s.Gap(8),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Box().Style(s.Width(28), s.Height(28), s.Radius(8), s.Background(pal.SurfaceMuted),
				s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
				a.renderProviderIcon(provider, 16, pal)
			})
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text(model.Name).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
				ui.Text(status).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
			})
		})
		if installed && entry != nil && (len(entry.reading.Windows) > 0 || len(entry.reading.Details) > 0) {
			components.Divider(pal)
			a.renderQuotaReading(pal, entry.reading)
		}
	})
}

func (a *App) renderQuotaControls(pal components.Palette) {
	ui.Row().Key("quota-controls").Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(a.t("quota.title")).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
			ui.Text(a.tf("quota.subtitle", map[string]any{"minutes": int(quotaPollInterval / time.Minute)})).
				Style(s.FontSize(11), s.TextColor(pal.TextMuted))
		})
		components.GhostButton(pal, a.t("quota.refresh"), icons.refresh, pal.TextSecondary, false).
			Key("quota-refresh").Disabled(!a.canRefreshQuota()).
			Style(s.NoShrink(true), s.Disabled(s.Opacity(0.55), s.Cursor(s.CursorDefault))).
			OnClick(func() { a.refreshAgentQuotas(true) })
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
	provider := model.Provider
	tracked := a.quota.tracked[provider]
	if !a.providerRegistry().SupportsQuota(agent.Provider(provider)) || (!installed && !tracked) {
		return
	}
	entry := a.quota.entries[provider]
	ui.Column().Key("agent-quota").Style(s.Width(s.Fill), s.Padding(0, 0, 0, 44), s.Gap(5)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Text(a.t("quota.tracking")).Style(s.FontSize(12), s.TextColor(pal.TextSecondary), s.NoShrink(true))
			label := a.tf("quota.toggle", map[string]any{"agent": model.Name})
			components.Switch(pal, "quota-switch-"+string(provider), ui.NewSignal(tracked), label, func(enabled bool) {
				a.setAgentQuotaTracking(provider, enabled)
			})
			if tracked && installed {
				ui.Text(a.quotaStatus(provider, entry)).
					Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true), s.MinWidth(0), s.Grow(1))
			}
		})
		if tracked && installed && entry != nil {
			a.renderQuotaReading(pal, entry.reading)
		}
	})
}

func (a *App) renderQuotaReading(pal components.Palette, reading agent.Quota) {
	for i, window := range reading.Windows {
		a.renderQuotaWindow(pal, strconv.Itoa(i), window)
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

func (a *App) renderQuotaWindow(pal components.Palette, key string, window agent.QuotaWindow) {
	label := a.quotaWindowLabel(window)
	used := window.UsedPercent
	fill := pal.TextSecondary
	if used >= 100 {
		fill = pal.Danger
	} else if used >= 80 {
		fill = pal.Warning
	}
	ui.Column().Key("quota-window-"+key).Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Text(label).Style(s.FontSize(11), s.TextColor(pal.TextSecondary), s.SingleLine(true), s.MinWidth(0), s.Grow(1))
			if !window.ResetsAt.IsZero() {
				ui.Text(a.tf("quota.reset", map[string]any{"time": quotaLocalTime(window.ResetsAt)})).
					Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true), s.MinWidth(0))
			}
			ui.Text(a.tf("quota.used", map[string]any{"percent": int(math.Round(used))})).
				Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(fill), s.FontFeatures(components.TabularNums), s.NoShrink(true))
		})
		ui.Box().Style(s.Width(s.Fill), s.Height(3), s.Radius(components.RadiusPill), s.Background(pal.SurfaceMuted)).Children(func() {
			if used > 0 {
				ui.Box().Style(s.Height(3), s.Width(s.Percent(float32(used))), s.Radius(components.RadiusPill), s.Background(fill))
			}
		})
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
