package mycodeui

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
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
	a.closeWorkflowPage()
	a.ClosePluginPopover()
	a.CloseTaskOverview()
	a.closeTopBarMenu()
	if a.sig.quotaPopoverOpen != nil {
		a.sig.quotaPopoverOpen.Set(true)
	}
	a.markScreen()
	a.Sync()
}

type topBarQuotaItem struct {
	PeriodKey   string
	ShortLabel  string
	Percent     int
	UsedPercent float64
	Visual      quotaWindowVisual
	TooltipLine string
}

func quotaPeriodKey(w agent.QuotaWindow) string {
	switch w.Minutes {
	case 300:
		return quotaPeriod5h
	case 1440:
		return quotaPeriodDaily
	case 10080:
		return quotaPeriodWeekly
	case 43200:
		return quotaPeriodMonthly
	default:
		return ""
	}
}

func shortQuotaGroupPrefix(windowName string) string {
	low := strings.ToLower(strings.TrimSpace(windowName))
	if low == "" {
		return ""
	}
	switch {
	case strings.Contains(low, "gemini"):
		return "G"
	case strings.Contains(low, "sonnet"):
		return "S"
	case strings.Contains(low, "opus"):
		return "O"
	case strings.Contains(low, "fable"):
		return "F"
	case strings.Contains(low, "claude"):
		return "C"
	case strings.Contains(low, "codex") || strings.Contains(low, "gpt"):
		return "X"
	default:
		for _, r := range strings.TrimSpace(windowName) {
			if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') {
				return strings.ToUpper(string(r))
			}
		}
		return ""
	}
}

func quotaShortPeriodLabel(lang, period string) string {
	isZH := strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "zh")
	switch period {
	case quotaPeriodWeekly:
		if isZH {
			return "周"
		}
		return "7d"
	case quotaPeriod5h:
		return "5h"
	case quotaPeriodDaily:
		if isZH {
			return "日"
		}
		return "1d"
	case quotaPeriodMonthly:
		if isZH {
			return "月"
		}
		return "30d"
	default:
		return ""
	}
}

func matchQuotaWindowScore(windowName, modelHint string) int {
	wLow := strings.ToLower(strings.TrimSpace(windowName))
	mLow := strings.ToLower(strings.TrimSpace(modelHint))
	if mLow == "" || wLow == "" {
		return 0
	}
	switch {
	case strings.Contains(mLow, "sonnet") && strings.Contains(wLow, "sonnet"):
		return 5
	case strings.Contains(mLow, "opus") && strings.Contains(wLow, "opus"):
		return 5
	case strings.Contains(mLow, "fable") && strings.Contains(wLow, "fable"):
		return 5
	case strings.Contains(mLow, "gemini") && strings.Contains(wLow, "gemini"):
		return 4
	case (strings.Contains(mLow, "claude") || strings.Contains(mLow, "sonnet") || strings.Contains(mLow, "opus") || strings.Contains(mLow, "haiku")) && strings.Contains(wLow, "claude"):
		return 3
	case (strings.Contains(mLow, "gpt") || strings.Contains(mLow, "codex") || strings.Contains(mLow, "o3") || strings.Contains(mLow, "o4")) && (strings.Contains(wLow, "gpt") || strings.Contains(wLow, "codex")):
		return 3
	default:
		return 0
	}
}

func (a *App) activeQuotaContext() (Provider, string) {
	if th := a.activeThread(); th != nil {
		return th.Provider, strings.TrimSpace(th.ModelID + " " + th.ModelLabel)
	}
	if tab := a.activeTab(); tab != nil && tab.ThreadID == "" {
		prov := tab.NewProvider
		if prov == "" {
			prov = a.LastProvider
		}
		modelID := strings.TrimSpace(tab.NewModelID)
		if modelID == "" && prov != "" {
			modelID = a.defaultModelIDFor(prov)
		}
		return prov, modelID
	}
	return a.LastProvider, ""
}

func (a *App) resolveTopBarQuotaItems() []topBarQuotaItem {
	selected := a.effectiveQuotaTopBarWindows()
	if len(selected) == 0 || len(a.quota.tracked) == 0 {
		return nil
	}
	activeProv, modelHint := a.activeQuotaContext()

	hasWindows := func(p Provider) *quotaEntry {
		if !a.quota.tracked[p] {
			return nil
		}
		if len(a.CLIStatus) > 0 && !a.CLIStatus[agent.Provider(p)].Installed {
			return nil
		}
		entry := a.quota.entries[p]
		if entry == nil || len(entry.reading.Windows) == 0 {
			return nil
		}
		return entry
	}

	var chosen *quotaEntry
	if activeProv != "" {
		chosen = hasWindows(activeProv)
	}
	if chosen == nil {
		for _, m := range a.providerCatalog() {
			if e := hasWindows(m.Provider); e != nil {
				chosen = e
				break
			}
		}
	}
	if chosen == nil {
		return nil
	}

	metric := a.effectiveQuotaTopBarMetric()
	lang := a.lang()
	items := make([]topBarQuotaItem, 0, len(selected))
	for _, period := range selected {
		var best *agent.QuotaWindow
		bestScore := -1
		for i := range chosen.reading.Windows {
			w := &chosen.reading.Windows[i]
			if quotaPeriodKey(*w) != period {
				continue
			}
			score := matchQuotaWindowScore(w.Name, modelHint)
			if score == 0 && strings.TrimSpace(w.Name) == "" {
				score = 1
			}
			if best == nil || score > bestScore {
				best = w
				bestScore = score
			}
		}
		if best == nil {
			continue
		}
		clampedUsed := math.Max(0, math.Min(100, best.UsedPercent))
		pct := int(math.Round(100 - clampedUsed))
		tipFmt := a.tf("quota.remaining", map[string]any{"percent": pct})
		if metric == quotaMetricUsed {
			pct = int(math.Round(clampedUsed))
			tipFmt = a.tf("quota.used", map[string]any{"percent": pct})
		}
		shortLbl := shortQuotaGroupPrefix(best.Name) + quotaShortPeriodLabel(lang, period)
		items = append(items, topBarQuotaItem{
			PeriodKey:   period,
			ShortLabel:  shortLbl,
			Percent:     pct,
			UsedPercent: clampedUsed,
			Visual:      resolveQuotaWindowVisual(best.UsedPercent),
			TooltipLine: a.quotaWindowLabel(*best) + " · " + tipFmt,
		})
	}
	return items
}

func (a *App) renderQuotaTopBarPillContent(pal components.Palette, items []topBarQuotaItem, showPreviewFallback bool) {
	if len(items) == 0 {
		if !showPreviewFallback {
			ui.Icon(icons.gauge).Style(
				s.FontSize(15.5),
				s.TextColor(pal.IconMuted),
				s.GroupHover(s.TextColor(pal.Text)),
				components.IconHoverAttr(icons.gauge),
			)
			return
		}
		// Render realistic preview pills when no live quota data has been fetched yet.
		metric := a.effectiveQuotaTopBarMetric()
		lang := a.lang()
		sampleUsed := map[string]float64{
			quotaPeriodWeekly:  37,
			quotaPeriod5h:      4,
			quotaPeriodDaily:   18,
			quotaPeriodMonthly: 25,
		}
		for _, period := range a.effectiveQuotaTopBarWindows() {
			used := sampleUsed[period]
			pct := int(math.Round(100 - used))
			if metric == quotaMetricUsed {
				pct = int(math.Round(used))
			}
			items = append(items, topBarQuotaItem{
				PeriodKey:   period,
				ShortLabel:  "G" + quotaShortPeriodLabel(lang, period),
				Percent:     pct,
				UsedPercent: used,
				Visual:      resolveQuotaWindowVisual(used),
			})
		}
		if len(items) == 0 {
			ui.Icon(icons.gauge).Style(s.FontSize(14), s.TextColor(pal.IconMuted), s.NoShrink(true))
			return
		}
	}

	worstVis := items[0].Visual
	for _, it := range items[1:] {
		if it.Visual.Tier > worstVis.Tier {
			worstVis = it.Visual
		}
	}
	ui.Icon(icons.gauge).Style(
		s.FontSize(14),
		s.TextColor(worstVis.Fill),
		s.NoShrink(true),
		components.IconHoverAttr(icons.gauge),
	)
	for i, it := range items {
		if i > 0 {
			ui.Box().Style(s.Width(1), s.Height(11), s.Background(pal.Border), s.NoShrink(true))
		}
		pctColor := pal.Text
		if it.Visual.Tier != quotaTierHealthy {
			pctColor = it.Visual.Text
		}
		ui.Row().Style(s.Align(s.Center), s.Gap(3.5), s.NoShrink(true)).Children(func() {
			ui.Text(it.ShortLabel).Style(
				s.FontSize(11.5),
				s.FontWeight(components.WeightRegular),
				s.FontFeatures(components.TabularNums),
				s.TextColor(pal.TextSecondary),
				s.SingleLine(true),
				s.NoShrink(true),
			)
			ui.Text(fmt.Sprintf("%d%%", it.Percent)).ContentTransition(components.NumericContentTransition).Style(
				s.FontSize(11.5),
				s.FontWeight(components.WeightRegular),
				s.FontFeatures(components.TabularNums),
				s.TextColor(pctColor),
				s.SingleLine(true),
				s.NoShrink(true),
			)
		})
	}
}

// quotaTopBarPillShapeKey captures only structural layout changes (empty vs
// populated, window count, period keys, and short labels) while omitting live
// percentages and alert tiers so percentage updates roll smoothly in-place.
func quotaTopBarPillShapeKey(items []topBarQuotaItem) string {
	if len(items) == 0 {
		return "empty"
	}
	var sb strings.Builder
	for i, it := range items {
		if i > 0 {
			sb.WriteByte('|')
		}
		sb.WriteString(it.PeriodKey)
		sb.WriteByte(':')
		sb.WriteString(it.ShortLabel)
	}
	return sb.String()
}

func (a *App) renderQuotaTopBarPillContentReactive(pal components.Palette, resolveItems func() []topBarQuotaItem) {
	initial := ui.Untrack(resolveItems)
	if len(initial) == 0 {
		ui.Icon(icons.gauge).Style(
			s.FontSize(15.5),
			s.TextColor(pal.IconMuted),
			s.GroupHover(s.TextColor(pal.Text)),
			components.IconHoverAttr(icons.gauge),
		)
		return
	}
	ui.Icon(icons.gauge).Style(
		s.FontSize(14),
		s.TextColor(func() s.Color {
			cur := resolveItems()
			if len(cur) == 0 {
				return pal.IconMuted
			}
			worst := cur[0].Visual
			for _, it := range cur[1:] {
				if it.Visual.Tier > worst.Tier {
					worst = it.Visual
				}
			}
			return worst.Fill
		}),
		components.ColorTransition,
		s.NoShrink(true),
		components.IconHoverAttr(icons.gauge),
	)
	for i, initItem := range initial {
		idx := i
		if idx > 0 {
			ui.Box().Style(s.Width(1), s.Height(11), s.Background(pal.Border), s.NoShrink(true))
		}
		ui.Row().Style(s.Align(s.Center), s.Gap(3.5), s.NoShrink(true)).Children(func() {
			ui.Text(initItem.ShortLabel).Style(
				s.FontSize(11.5),
				s.FontWeight(components.WeightRegular),
				s.FontFeatures(components.TabularNums),
				s.TextColor(pal.TextSecondary),
				s.SingleLine(true),
				s.NoShrink(true),
			)
			ui.Text(func() string {
				cur := resolveItems()
				if idx < len(cur) {
					return fmt.Sprintf("%d%%", cur[idx].Percent)
				}
				return fmt.Sprintf("%d%%", initItem.Percent)
			}).ContentTransition(components.NumericContentTransition).Style(
				s.FontSize(11.5),
				s.FontWeight(components.WeightRegular),
				s.FontFeatures(components.TabularNums),
				s.TextColor(func() s.Color {
					cur := resolveItems()
					if idx < len(cur) && cur[idx].Visual.Tier != quotaTierHealthy {
						return cur[idx].Visual.Text
					}
					return pal.Text
				}),
				components.ColorTransition,
				s.SingleLine(true),
				s.NoShrink(true),
			)
		})
	}
}

func (a *App) quotaPopoverFingerprint() string {
	var sb strings.Builder
	sb.WriteString(a.lang())
	if len(a.quota.tracked) == 0 {
		sb.WriteString("|empty")
		return sb.String()
	}
	for _, model := range a.providerCatalog() {
		p := model.Provider
		if !a.quota.tracked[p] {
			continue
		}
		entry := a.quota.entries[p]
		installed := a.CLIStatus[agent.Provider(p)].Installed
		sb.WriteByte('|')
		sb.WriteString(string(p))
		sb.WriteByte(':')
		if installed {
			sb.WriteByte('1')
			sb.WriteByte(':')
			sb.WriteString(a.quotaStatus(p, entry))
		} else {
			sb.WriteByte('0')
		}
		if installed && entry != nil {
			for _, w := range entry.reading.Windows {
				sb.WriteString(";w:")
				sb.WriteString(w.Name)
				sb.WriteByte(',')
				sb.WriteString(strconv.Itoa(w.Minutes))
				sb.WriteByte(',')
				sb.WriteString(strconv.Itoa(int(math.Round(w.UsedPercent * 10))))
				sb.WriteByte(',')
				if !w.ResetsAt.IsZero() {
					sb.WriteString(strconv.FormatInt(w.ResetsAt.Unix(), 10))
				}
			}
			for _, d := range entry.reading.Details {
				sb.WriteString(";d:")
				sb.WriteString(d)
			}
		}
	}
	return sb.String()
}

func (a *App) renderQuotaPopover(pal components.Palette) {
	open := a.sig.quotaPopoverOpen
	if open == nil {
		open = ui.NewSignal(false)
	}
	trigger := ui.ButtonBase().Group().
		Key("agent-usage").
		Label(a.t("quota.shortcut")).
		Tooltip(func() string {
			if open.Get() {
				return ""
			}
			_ = a.sig.settingsRev.Get()
			_ = a.sig.tabsRev.Get()
			_ = a.sig.chatRev.Get()
			_ = a.sig.locale.Get()
			items := a.resolveTopBarQuotaItems()
			if len(items) == 0 {
				return a.t("quota.shortcut")
			}
			lines := make([]string, 0, len(items)+1)
			lines = append(lines, a.t("quota.shortcut"))
			for _, it := range items {
				lines = append(lines, it.TooltipLine)
			}
			return strings.Join(lines, "\n")
		}).
		Style(
			s.Align(s.Center),
			s.Justify(s.Center),
			s.NoShrink(true),
			s.Cursor(s.CursorPointer),
			s.Dynamic(func() s.Attr {
				_ = a.sig.settingsRev.Get()
				_ = a.sig.tabsRev.Get()
				_ = a.sig.chatRev.Get()
				isOpen := open.Get()
				hasItems := len(a.resolveTopBarQuotaItems()) > 0
				if hasItems {
					base := []s.Attr{
						s.Height(24),
						s.Padding(0, 8),
						s.Radius(components.RadiusPill),
						s.Gap(5),
						s.BorderWidth(1),
					}
					if isOpen {
						base = append(base,
							s.Background(pal.SurfaceActive),
							s.BorderColor(pal.BorderStrong),
							s.Shadow(s.BoxShadow{Y: 1, Blur: 2, Color: pal.ShadowSoft}),
						)
					} else {
						base = append(base,
							s.Background(s.Transparent),
							s.BorderColor(s.Transparent),
							s.Hover(s.Background(pal.SurfaceHover)),
						)
					}
					return s.Of(base...)
				}
				bg := s.Transparent
				if isOpen {
					bg = pal.SurfaceActive
				}
				return s.Of(
					s.Width(28),
					s.Height(28),
					s.Radius(6),
					s.Background(bg),
					s.Hover(s.Background(pal.SurfaceHover)),
				)
			}),
			components.PressScale(0.95),
			components.HoverTransition,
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
	trigger.Children(func() {
		resolveItems := func() []topBarQuotaItem {
			_ = a.sig.settingsRev.Get()
			_ = a.sig.tabsRev.Get()
			_ = a.sig.chatRev.Get()
			_ = a.sig.locale.Get()
			return a.resolveTopBarQuotaItems()
		}
		ui.DynamicOn(func() string {
			loc := a.sig.locale.Get()
			return loc + "|" + quotaTopBarPillShapeKey(resolveItems())
		}, func(_ string) {
			a.renderQuotaTopBarPillContentReactive(pal, resolveItems)
		})
	})
	ui.PopoverBase(trigger, open, func(panel ui.Element) {
		panel.Key("quota-popover").Style(components.MenuSurface(pal), components.PopoverDownTransition,
			s.Width(352), s.Padding(14), s.Gap(10)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Padding(0, 2, 0, 2), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
				ui.Text(a.t("quota.title")).Style(s.FontSize(14), s.FontWeight(components.WeightSemibold),
					s.LetterSpacing(components.TrackingHeading), s.TextColor(pal.Text))
				type quotaRefreshBtnKey struct {
					show, enabled bool
					locale        string
				}
				ui.DynamicOn(func() quotaRefreshBtnKey {
					a.sig.settingsRev.Get()
					return quotaRefreshBtnKey{
						show:    len(a.quota.tracked) > 0,
						enabled: a.canRefreshQuota(),
						locale:  a.sig.locale.Get(),
					}
				}, func(rk quotaRefreshBtnKey) {
					if !rk.show {
						return
					}
					components.IconButton(pal, a.t("quota.refresh"), icons.refresh, false).
						Key("quota-popover-refresh").
						Tooltip(a.t("quota.refresh")).
						Disabled(!rk.enabled).
						Style(s.Width(26), s.Height(26), s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault))).
						OnClick(func() { a.refreshAgentQuotas(true) })
				})
			})
			// Keep the scroll view alive across refreshes and rebuild cards only when
			// tracked quota data actually changes (matching sidebar_sort_popover.go).
			ui.ScrollView().Key("quota-popover-list").Scrollbars(false).Style(s.Width(s.Fill), s.MaxHeight(400), s.Gap(10)).Children(func() {
				ui.DynamicOn(func() string {
					a.sig.settingsRev.Get()
					a.sig.locale.Get()
					return a.quotaPopoverFingerprint()
				}, func(_ string) {
					if len(a.quota.tracked) == 0 {
						components.Inset(pal).Style(s.Padding(12)).Children(func() {
							ui.Text(a.t("quota.empty")).Style(s.FontSize(12), s.TextColor(pal.TextSecondary))
						})
						return
					}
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

func (a *App) isRefreshingAgentQuota(p Provider) bool {
	entry := a.quota.entries[p]
	return entry != nil && entry.cancel != nil
}

func (a *App) canRefreshAgentQuota(p Provider) bool {
	if !a.quota.tracked[p] || !a.CLIStatus[agent.Provider(p)].Installed {
		return false
	}
	if a.quota.retryAt[p].After(time.Now()) {
		return false
	}
	return !a.isRefreshingAgentQuota(p)
}

func (a *App) canRefreshQuota() bool {
	for p := range a.quota.tracked {
		if a.canRefreshAgentQuota(p) {
			return true
		}
	}
	return false
}

func (a *App) renderAgentQuotaRefreshButton(pal components.Palette, model modelOption) {
	provider := model.Provider
	refreshing := a.isRefreshingAgentQuota(provider)
	canRefresh := a.canRefreshAgentQuota(provider)
	btn := ui.ButtonBase().Group().
		Key("quota-refresh-"+string(provider)).
		Label(a.tf("quota.refreshAgent", map[string]any{"agent": model.Name})).
		Tooltip(a.t("quota.refresh")).
		Disabled(!canRefresh).
		Style(
			s.Width(24),
			s.Height(24),
			s.Radius(7),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Cursor(s.CursorPointer),
			s.NoShrink(true),
			s.TextColor(pal.TextMuted),
			s.Hover(s.Background(pal.SurfaceHover), s.TextColor(pal.Text)),
			s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault)),
			components.PressScale(0.94),
			components.HoverTransition,
		).
		OnClick(func() {
			a.refreshAgentQuota(provider, true)
		})
	btn.Children(func() {
		if refreshing {
			components.Spinner(12, pal.TextMuted)
		} else {
			ui.Icon(icons.refresh).Style(s.FontSize(12), components.IconHoverAttr(icons.refresh))
		}
	})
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
					ui.Row().Style(s.Align(s.Center), s.Gap(8), s.NoShrink(true)).Children(func() {
						ui.Dynamic(func() {
							_ = a.sig.settingsRev.Get()
							inst := installed || a.CLIStatus[agent.Provider(provider)].Installed
							if a.quota.tracked[provider] && inst {
								a.renderAgentQuotaRefreshButton(pal, model)
							}
						})
						label := a.tf("quota.toggle", map[string]any{"agent": model.Name})
						components.Switch(pal, "quota-switch-"+string(provider), trackedSig, label, func(enabled bool) {
							a.setAgentQuotaTracking(provider, enabled)
						})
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

func (a *App) renderQuotaTopBarSettingsRow(pal components.Palette) {
	tok := components.MesoSettingsTokens()
	type periodOpt struct {
		key      string
		labelKey string
	}
	opts := []periodOpt{
		{quotaPeriodWeekly, "quota.topbarWinWeekly"},
		{quotaPeriod5h, "quota.topbarWin5h"},
		{quotaPeriodDaily, "quota.topbarWinDaily"},
		{quotaPeriodMonthly, "quota.topbarWinMonthly"},
	}

	metricSig := ui.NewSignal(0)
	if a.effectiveQuotaTopBarMetric() == quotaMetricUsed {
		metricSig.Set(1)
	}
	ui.Effect(func() {
		_ = a.sig.settingsRev.Get()
		want := 0
		if a.effectiveQuotaTopBarMetric() == quotaMetricUsed {
			want = 1
		}
		if metricSig.Peek() != want {
			metricSig.Set(want)
		}
	})

	ui.Column().Key("quota-topbar-config").Style(s.Width(s.Fill), s.Gap(0)).Children(func() {
		ui.Box().Style(s.Width(s.Fill), s.Padding(0, 16)).Children(func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.Background(pal.BorderSubtle))
		})
		ui.Column().Style(s.Width(s.Fill), s.Padding(12, 16), s.Gap(10)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
				ui.Text(a.t("quota.topbarSectionTitle")).Style(
					s.FontSize(13),
					s.FontWeight(components.WeightMedium),
					s.TextColor(pal.Text),
				)
				ui.Text(a.t("quota.topbarSectionDesc")).Style(
					s.FontSize(11.5),
					s.TextColor(pal.TextMuted),
				)
			})

			// Multi-select period chips (default: Weekly checked).
			ui.Dynamic(func() {
				_ = a.sig.settingsRev.Get()
				_ = a.sig.locale.Get()
				ui.Row().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.Center), s.Wrap(true)).Children(func() {
					for _, opt := range opts {
						pKey := opt.key
						lbl := a.t(opt.labelKey)
						selected := a.isQuotaTopBarWindowSelected(pKey)
						attrs := []s.Attr{
							s.Height(28),
							s.Padding(0, 11),
							s.Radius(components.RadiusControl),
							s.BorderWidth(1),
							s.Gap(5),
							s.Align(s.Center),
							s.Cursor(s.CursorPointer),
							components.PressScale(0.97),
							components.HoverTransition,
						}
						txtCol := pal.TextSecondary
						if selected {
							attrs = append(attrs,
								s.Background(tok.AccentTint),
								s.BorderColor(tok.AccentSolid.Alpha(0.52)),
							)
							txtCol = tok.AccentSolid
						} else {
							attrs = append(attrs,
								s.Background(tok.NestedCardBg),
								s.BorderColor(pal.Border),
								s.Hover(s.Background(pal.SurfaceHover)),
							)
						}
						btn := ui.ButtonBase().Key("quota-tb-win-" + pKey).Label(lbl).Style(attrs...).OnClick(func() {
							a.toggleQuotaTopBarWindow(pKey)
						})
						btn.Children(func() {
							if selected {
								ui.Icon(icons.check).Style(s.FontSize(11.5), s.TextColor(tok.AccentSolid), s.NoShrink(true))
							}
							ui.Text(lbl).Style(
								s.FontSize(12),
								s.FontWeight(components.WeightMedium),
								s.TextColor(txtCol),
								s.SingleLine(true),
							)
						})
					}
				})
			})

			// Percentage metric selector (Remaining vs Used) + live top-bar pill preview.
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10), s.Wrap(true)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(8), s.NoShrink(true)).Children(func() {
					ui.Text(a.t("quota.topbarMetricLabel")).Style(
						s.FontSize(12),
						s.TextColor(pal.TextSecondary),
						s.SingleLine(true),
					)
					components.SegmentedOnChange(pal, metricSig, false, func(idx int) {
						if idx == 1 {
							a.setQuotaTopBarMetric(quotaMetricUsed)
						} else {
							a.setQuotaTopBarMetric(quotaMetricRemaining)
						}
					}, a.t("quota.topbarMetricRemaining"), a.t("quota.topbarMetricUsed"))
				})

				ui.Dynamic(func() {
					_ = a.sig.settingsRev.Get()
					_ = a.sig.locale.Get()
					ui.Row().Style(s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
						ui.Text(a.t("quota.topbarPreview")).Style(
							s.FontSize(11.5),
							s.TextColor(pal.TextMuted),
							s.SingleLine(true),
						)
						ui.Row().Key("quota-tb-preview-pill").Style(
							s.Height(24),
							s.Padding(0, 8),
							s.Radius(components.RadiusPill),
							s.Gap(5),
							s.Align(s.Center),
							s.Background(tok.NestedCardBg),
							s.BorderWidth(0.5),
							s.BorderColor(pal.Border),
						).Children(func() {
							a.renderQuotaTopBarPillContent(pal, a.resolveTopBarQuotaItems(), true)
						})
					})
				})
			})
		})
	})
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
