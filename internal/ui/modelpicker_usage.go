package mycodeui

import (
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"mycode/internal/agent"
	"mycode/internal/components"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var quotaMiniRingCache sync.Map

func quotaMiniRingSVG(pct int, fgHex, trackHex string) *ui.SVG {
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	key := fmt.Sprintf("mini|%d|%s|%s", pct, fgHex, trackHex)
	if cached, ok := quotaMiniRingCache.Load(key); ok {
		return cached.(*ui.SVG)
	}
	const cx, cy, r = 12.0, 12.0, 9.0
	var arc string
	switch {
	case pct >= 100:
		arc = fmt.Sprintf(`<circle cx="%.1f" cy="%.1f" r="%.1f" fill="none" stroke="%s" stroke-width="2.5"/>`, cx, cy, r, fgHex)
	case pct > 0:
		angle := (float64(pct) / 100.0) * 2.0 * math.Pi
		endX := cx + r*math.Sin(angle)
		endY := cy - r*math.Cos(angle)
		largeArc := 0
		if pct > 50 {
			largeArc = 1
		}
		arc = fmt.Sprintf(`<path d="M %.2f %.2f A %.2f %.2f 0 %d 1 %.2f %.2f" fill="none" stroke="%s" stroke-width="2.5" stroke-linecap="round"/>`,
			cx, cy-r, r, r, largeArc, endX, endY, fgHex)
	}
	src := fmt.Sprintf(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><circle cx="%.1f" cy="%.1f" r="%.1f" fill="none" stroke="%s" stroke-width="2.5"/>%s</svg>`,
		cx, cy, r, trackHex, arc,
	)
	parsed, err := ui.ParseSVG([]byte(src))
	if err != nil {
		return icons.gauge
	}
	quotaMiniRingCache.Store(key, parsed)
	return parsed
}

// hasModelPickerQuotaUsage reports whether prov has quota tracking enabled and
// supports live account quota inspection.
func (a *App) hasModelPickerQuotaUsage(prov Provider) bool {
	if prov == "" || !a.quota.tracked[prov] {
		return false
	}
	if _, installed := a.isCLIInstalled(prov); !installed {
		return false
	}
	return a.providerRegistry().SupportsQuota(agent.Provider(prov))
}

func (a *App) renderModelPickerUsageTrigger(pal components.Palette, key string, prov Provider, fallbackY float32) {
	components.MenuDivider(pal)
	var row ui.Element
	openUsage := func() {
		changed := a.ModelPicker.SubmenuIdx != -1 || !a.ModelPicker.UsageOpen
		a.ModelPicker.SubmenuIdx = -1
		a.ModelPicker.UsageOpen = true
		if rb := row.Bounds(); rb.H > 0 {
			a.ModelPicker.UsageTopY = rb.Y
		} else {
			a.ModelPicker.UsageTopY = fallbackY + 240
		}
		if a.quota.entries[prov] == nil {
			a.refreshAgentQuotas(false)
		}
		if changed {
			a.ModelPicker.bumpSubmenu()
		}
	}
	row = ui.ButtonBase().
		Key(key).
		Label(a.t("quota.viewUsage")).
		Style(
			s.Width(s.Fill),
			s.Padding(7, 10),
			s.Radius(8),
			s.Justify(s.SpaceBetween),
			s.Align(s.Center),
			s.Gap(8),
			s.Cursor(s.CursorPointer),
			s.NoShrink(true),
			s.Dynamic(func() s.Attr {
				_ = a.ModelPicker.ensureSubmenuRev().Get()
				if a.ModelPicker.UsageOpen {
					return s.Background(pal.SurfaceMuted)
				}
				return s.Hover(s.Background(pal.SurfaceHover))
			}),
			components.HoverTransition,
		).
		OnHover(func(in bool) {
			if in {
				openUsage()
			}
		}).
		OnClick(func() {
			openUsage()
		})
	row.Children(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
			ui.Icon(icons.gauge).Style(s.FontSize(14), s.TextColor(pal.TextSecondary), s.NoShrink(true))
			ui.Text(a.t("quota.viewUsage")).Style(
				s.FontSize(12.5),
				s.FontWeight(components.WeightMedium),
				s.TextColor(pal.Text),
				s.SingleLine(true),
			)
		})
		ui.Icon(icons.chevronR).Style(s.FontSize(12), s.TextColor(pal.TextMuted), s.NoShrink(true))
	})
}

type quotaUsageGroup struct {
	name    string
	windows []agent.QuotaWindow
}

func groupQuotaUsageWindows(windows []agent.QuotaWindow) []quotaUsageGroup {
	if len(windows) == 0 {
		return nil
	}
	var groups []quotaUsageGroup
	index := make(map[string]int, len(windows))
	for _, w := range windows {
		key := strings.TrimSpace(w.Name)
		if idx, ok := index[key]; ok {
			groups[idx].windows = append(groups[idx].windows, w)
			continue
		}
		index[key] = len(groups)
		groups = append(groups, quotaUsageGroup{
			name:    key,
			windows: []agent.QuotaWindow{w},
		})
	}
	return groups
}

func (a *App) localizedQuotaGroupName(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return ""
	}
	lang := a.lang()
	if strings.HasPrefix(lang, "zh") {
		switch strings.ToLower(trimmed) {
		case "gemini models":
			return "Gemini 模型"
		case "claude and gpt models":
			return "Claude 和 GPT 模型"
		}
	}
	return trimmed
}

func (a *App) quotaUsagePeriodLabel(w agent.QuotaWindow) string {
	switch w.Minutes {
	case 0:
		return w.Name
	case 300:
		return a.t("quota.fiveHourLimit")
	case 1440:
		return a.t("quota.dailyLimit")
	case 10080:
		return a.t("quota.weeklyLimit")
	case 43200:
		return a.t("quota.monthlyLimit")
	default:
		return a.tf("quota.minutes", map[string]any{"minutes": w.Minutes})
	}
}

func (a *App) formatQuotaResetIn(resetsAt, now time.Time) string {
	if resetsAt.IsZero() || !resetsAt.After(now) {
		return ""
	}
	d := resetsAt.Sub(now)
	var dur string
	switch {
	case d >= 24*time.Hour:
		days := int(d / (24 * time.Hour))
		hours := int((d % (24 * time.Hour)) / time.Hour)
		if hours > 0 {
			dur = fmt.Sprintf("%dd %dh", days, hours)
		} else {
			dur = fmt.Sprintf("%dd", days)
		}
	case d >= time.Hour:
		hours := int(d / time.Hour)
		mins := int((d % time.Hour) / time.Minute)
		if mins > 0 {
			dur = fmt.Sprintf("%dh %dm", hours, mins)
		} else {
			dur = fmt.Sprintf("%dh", hours)
		}
	default:
		mins := max(1, int(math.Ceil(d.Minutes())))
		dur = fmt.Sprintf("%dm", mins)
	}
	return a.tf("quota.resetsIn", map[string]any{"duration": dur})
}

func (a *App) renderModelUsageSubmenu(
	pal components.Palette,
	keyPrefix string,
	viewingProv Provider,
	px, py, cardW float32,
	zIndex int,
	winBounds ui.Rect,
) {
	entry := a.quota.entries[viewingProv]
	now := time.Now()

	var groups []quotaUsageGroup
	if entry != nil && len(entry.reading.Windows) > 0 {
		groups = groupQuotaUsageWindows(entry.reading.Windows)
	}

	const subW float32 = 296
	estH := float32(68)
	if len(groups) > 0 {
		estH = 44
		for i, g := range groups {
			if i > 0 {
				estH += 10
			}
			if g.name != "" {
				estH += 22
			}
			for _, w := range g.windows {
				if !w.ResetsAt.IsZero() && w.ResetsAt.After(now) {
					estH += 44
				} else {
					estH += 26
				}
			}
		}
		if entry != nil {
			estH += float32(len(entry.reading.Details) * 18)
		}
		estH += 14
	}
	if estH > 420 {
		estH = 420
	}

	subX := px + cardW + 6
	if winBounds.W > 0 && subX+subW+10 > winBounds.W {
		subX = max(10, px-subW-6)
	}
	subY := py
	if a.ModelPicker.UsageTopY > 0 {
		subY = a.ModelPicker.UsageTopY + 34 - estH
	}
	subX, subY = components.ClampPosition(subX, subY, subW, estH, 10, winBounds)

	dark := isUsageDarkPalette(pal)
	trackHex := "#E2E8F0"
	if dark {
		trackHex = "#3F3F46"
	}

	components.MenuCard(pal, keyPrefix+"card", subX, subY, subW, zIndex).Style(s.Padding(12, 14), s.Gap(10), s.MaxHeight(420)).Children(func() {
		// Header: "用量" + compact refresh action.
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
			ui.Text(a.t("quota.usageHeading")).Style(
				s.FontSize(12),
				s.FontWeight(components.WeightMedium),
				s.TextColor(pal.TextMuted),
				s.SingleLine(true),
			)
			canRefresh := a.canRefreshQuota()
			components.IconButton(pal, a.t("quota.refresh"), icons.refresh, false).
				Key(keyPrefix+"refresh").
				Tooltip(a.t("quota.refresh")).
				Disabled(!canRefresh).
				Style(s.Width(22), s.Height(22), s.Disabled(s.Opacity(0.42), s.Cursor(s.CursorDefault))).
				OnClick(func() { a.refreshAgentQuotas(true) })
		})

		if entry == nil || (entry.cancel != nil && len(entry.reading.Windows) == 0 && len(entry.reading.Details) == 0) {
			ui.Text(a.t("quota.loading")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
			return
		}
		if len(groups) == 0 && len(entry.reading.Details) == 0 {
			ui.Text(a.quotaStatus(viewingProv, entry)).Style(s.FontSize(12), s.TextColor(pal.TextSecondary))
			return
		}

		ui.ScrollView().Key(keyPrefix+"scroll").Scrollbars(false).Style(s.Width(s.Fill), s.MaxHeight(356)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
				for gi, g := range groups {
					ui.Column().Key(fmt.Sprintf("%sgrp-%d", keyPrefix, gi)).Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
						if g.name != "" {
							ui.Text(a.localizedQuotaGroupName(g.name)).Style(
								s.FontSize(13),
								s.FontWeight(components.WeightSemibold),
								s.TextColor(pal.Text),
								s.SingleLine(true),
							)
						}
						for wi, w := range g.windows {
							used := int(math.Round(w.UsedPercent))
							if used < 0 {
								used = 0
							}
							if used > 100 {
								used = 100
							}
							remaining := 100 - used

							ringHex := "#16A34A"
							if dark {
								ringHex = "#4ADE80"
							}
							pctColor := pal.TextSecondary
							switch {
							case used >= 100:
								ringHex = "#DC2626"
								if dark {
									ringHex = "#F87171"
								}
								pctColor = pal.Danger
							case used >= 80:
								ringHex = "#D97706"
								if dark {
									ringHex = "#FBBF24"
								}
								pctColor = pal.Warning
							}

							resetText := a.formatQuotaResetIn(w.ResetsAt, now)
							ui.Row().Key(fmt.Sprintf("%swin-%d-%d", keyPrefix, gi, wi)).Style(
								s.Width(s.Fill),
								s.Align(s.Center),
								s.Justify(s.SpaceBetween),
								s.Gap(12),
							).Children(func() {
								ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
									ui.Text(a.quotaUsagePeriodLabel(w)).Style(
										s.FontSize(12.5),
										s.FontWeight(components.WeightRegular),
										s.TextColor(pal.TextSecondary),
										s.SingleLine(true),
									)
									if resetText != "" {
										ui.Text(resetText).Style(
											s.FontSize(11.5),
											s.FontFeatures(components.TabularNums),
											s.TextColor(pal.TextMuted),
											s.SingleLine(true),
										)
									}
								})
								ui.Row().Style(s.Align(s.Center), s.Gap(7), s.NoShrink(true)).Children(func() {
									ui.Text(a.tf("quota.remaining", map[string]any{"percent": remaining})).Style(
										s.FontSize(12.5),
										s.FontWeight(components.WeightMedium),
										s.FontFeatures(components.TabularNums),
										s.TextColor(pctColor),
										s.SingleLine(true),
									)
									ui.Image(quotaMiniRingSVG(remaining, ringHex, trackHex)).Style(
										s.Width(16),
										s.Height(16),
										s.NoShrink(true),
									)
								})
							})
						}
					})
				}
				for di, detail := range entry.reading.Details {
					ui.Text(detail).Key(fmt.Sprintf("%sdet-%d", keyPrefix, di)).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
				}
				if entry.err != nil {
					ui.Text(a.quotaStatus(viewingProv, entry)).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
				}
			})
		})
	})
}
