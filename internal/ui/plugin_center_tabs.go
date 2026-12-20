package mycodeui

import (
	"context"
	"fmt"
	"sort"
	"time"

	"mycode/internal/components"
	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/pluginhost"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	pluginCardDescLines      = 3
	pluginCardDescLineHeight = 18.0
	pluginCardDescHeight     = pluginCardDescLines * pluginCardDescLineHeight
)

// renderPluginCardDescription renders a fixed 3-line description slot clamped
// with ellipsis so permission tags and footers align across 2-column cards.
func renderPluginCardDescription(pal components.Palette, key, desc string) {
	ui.Box().Key(key).Style(
		s.Width(s.Fill),
		s.Height(pluginCardDescHeight),
		s.Overflow(s.Clip),
		s.NoShrink(true),
	).Children(func() {
		if desc != "" {
			ui.Text(desc).Style(
				s.Width(s.Fill),
				s.FontSize(12),
				s.FixedLineHeight(pluginCardDescLineHeight),
				s.MaxLines(pluginCardDescLines),
				s.TextColor(pal.TextSecondary),
			)
		}
	})
}

func (a *App) renderPluginCenterInstalledTab(pal components.Palette, st *pluginCenterState, installed []plugin.InstalledPlugin, catalog []plugin.CatalogEntry, safeMode bool, viewMode int, q string) {
	tp := mesoPluginTilePalette()
	catalogCount := len(catalog)
	updates := computePluginUpdates(installed, catalog)
	updateList := a.sortedPluginUpdates(updates)
	onlyUpdates := st.installedFilterSig.Get() == 1 && len(updateList) > 0

	ui.Column().Key("plug-tab-installed").Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
		if safeMode && a.Plugins != nil {
			ui.Row().Key("plugins-safe-mode-banner").Style(
				s.Width(s.Fill),
				s.Padding(11, 14),
				s.Radius(12),
				s.Background(pal.WarningBg),
				s.Align(s.Center),
				s.Justify(s.SpaceBetween),
				s.Gap(10),
			).Children(func() {
				ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
					ui.Icon(icons.shield).Style(s.FontSize(15), s.TextColor(pal.Warning), s.NoShrink(true))
					ui.Text(a.t("plugins.safeModeBanner")).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
				})
				components.SecondaryButton(pal, a.t("plugins.disableSafeMode"), icons.check).
					Key("plugins-safe-mode-off").
					OnClick(func() {
						ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
						err := a.Plugins.SetSafeMode(ctx, false)
						cancel()
						if err != nil {
							a.toast(err.Error())
						}
						a.RefreshPluginUI()
					})
			})
		}

		// Available Plugin Updates Banner (one-click upgrade or permission review)
		if len(updateList) > 0 && a.Plugins != nil {
			safeCount := 0
			anyHighRisk := false
			for _, u := range updateList {
				if !u.HasNewHighRiskPerm && u.Catalog.Verified && u.Catalog.LocalPath != "" {
					safeCount++
				}
				if u.HasNewHighRiskPerm {
					anyHighRisk = true
				}
			}
			var headline string
			if len(updateList) == 1 {
				u := updateList[0]
				uName := u.Installed.Manifest.Name.Resolve(a.lang(), u.Installed.ID)
				headline = a.tf("plugins.updateBannerSingle", map[string]any{
					"name": uName,
					"from": u.Installed.CurrentVersion,
					"to":   u.Catalog.Manifest.Version,
				})
			} else {
				headline = a.tf("plugins.updateBannerMulti", map[string]any{"count": len(updateList)})
			}
			ui.Row().Key("plugins-updates-banner").Style(
				s.Width(s.Fill),
				s.Padding(10, 14),
				s.Radius(12),
				s.Background(tp.blueBg),
				s.Align(s.Center),
				s.Justify(s.SpaceBetween),
				s.Gap(10),
				s.Wrap(true),
			).Children(func() {
				ui.Row().Style(s.Gap(9), s.Align(s.Center), s.Grow(1), s.MinWidth(220)).Children(func() {
					ui.Icon(icons.arrowUp).Style(s.FontSize(15), s.TextColor(tp.blueFg), s.NoShrink(true))
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1.5)).Children(func() {
						ui.Text(headline).Style(s.FontSize(12.5), s.FontWeight(components.WeightSemibold), s.TextColor(pal.Text))
						if anyHighRisk {
							ui.Text(a.t("plugins.updateBannerPermHint")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
						}
					})
				})
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					filterLbl := a.tf("plugins.updateFilterOnly", map[string]any{"count": len(updateList)})
					if onlyUpdates {
						filterLbl = a.t("plugins.updateFilterAll")
					}
					components.SecondaryButton(pal, filterLbl, nil).
						Key("plugins-updates-filter-toggle").
						OnClick(func() {
							if onlyUpdates {
								st.installedFilterSig.Set(0)
							} else {
								st.installedFilterSig.Set(1)
							}
						})

					if len(updateList) == 1 {
						single := updateList[0]
						ctaLbl := a.tf("plugins.updateBtn", map[string]any{"version": single.Catalog.Manifest.Version})
						components.PrimaryButton(pal, ctaLbl, icons.arrowUp).
							Key("plugins-updates-cta-single").
							OnClick(func() {
								a.startPluginUpdate(single)
							})
					} else if safeCount > 0 {
						batchLbl := a.tf("plugins.updateBatchSafe", map[string]any{"count": safeCount})
						components.PrimaryButton(pal, batchLbl, icons.arrowUp).
							Key("plugins-updates-cta-batch").
							Disabled(st.batchUpgrading.Get()).
							OnClick(func() {
								a.upgradeAllAvailablePlugins(updateList)
							})
					} else {
						components.PrimaryButton(pal, a.t("plugins.updateReviewNow"), icons.arrowUp).
							Key("plugins-updates-cta-review").
							OnClick(func() {
								a.openPluginPermissionModal(updateList[0].Catalog)
							})
					}
				})
			})
		}

		filtered := make([]plugin.InstalledPlugin, 0, len(installed))
		for _, pl := range installed {
			if onlyUpdates {
				if _, hasUpd := updates[pl.ID]; !hasUpd {
					continue
				}
			}
			if q != "" {
				name := pl.Manifest.Name.Resolve(a.lang(), pl.ID)
				desc := pl.Manifest.Description.Resolve(a.lang(), "")
				if !matchesQuery(q, pl.ID, name, desc, string(pl.Manifest.Runtime), pl.Manifest.Author) {
					continue
				}
			}
			filtered = append(filtered, pl)
		}

		if len(filtered) == 0 {
			ui.Column().Key("plugins-empty").Style(
				s.Width(s.Fill),
				s.Padding(32, 20),
				s.Radius(13),
				components.SettingsGroupSurface(pal),
				s.Align(s.Center),
				s.Gap(10),
			).Children(func() {
				components.AppIconTile(icons.plugin, tp.blueBg, tp.blueFg, 48)
				if len(installed) == 0 {
					ui.Text(a.t("plugins.emptyTitle")).Style(s.FontSize(14), s.FontWeight(components.WeightSemibold), s.TextColor(pal.Text))
					ui.Text(a.t("plugins.emptySubtitle")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
					ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Padding(4, 0, 0, 0)).Children(func() {
						if catalogCount > 0 {
							components.PrimaryButton(pal, a.tf("plugins.browseCatalog", map[string]any{"count": catalogCount}), icons.arrowRight).
								Key("plugins-empty-browse").
								OnClick(func() {
									st.viewTabSig.Set(1)
								})
						}
						if a.Plugins != nil {
							components.SecondaryButton(pal, a.t("plugins.installPlugin"), icons.plus).
								Key("plugins-empty-install").
								OnClick(func() { a.openPluginInstallModal(0) })
						}
					})
				} else {
					ui.Text(a.t("plugins.noSearchResults")).Style(s.FontSize(14), s.FontWeight(components.WeightSemibold), s.TextColor(pal.Text))
					ui.Text(a.t("plugins.noSearchResultsDesc")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
					components.SecondaryButton(pal, a.t("plugins.clearSearch"), icons.closeX).
						Key("plugins-empty-clear").
						OnClick(func() { st.searchSig.Set("") })
				}
			})
			return
		}

		// List View Mode (compact high-density Meso rows)
		if viewMode == 1 {
			ui.Column().Key("plug-inst-list").Style(
				s.Width(s.Fill),
				s.Padding(2, 16),
				s.Radius(13),
				components.SettingsGroupSurface(pal),
			).Children(func() {
				for i, item := range filtered {
					pl := item
					var upd *pluginAvailableUpdate
					if u, ok := updates[pl.ID]; ok {
						cp := u
						upd = &cp
					}
					if i > 0 {
						ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(pal.BorderSubtle), s.NoShrink(true))
					}
					a.renderInstalledPluginListRowWithUpdate(pal, st, pl, upd)
				}
			})
			return
		}

		// Card Grid View Mode (uniform balanced 2-column Meso rows; Config/Logs navigate cleanly to Detail tabs)
		for i := 0; i < len(filtered); i += 2 {
			end := min(i+2, len(filtered))
			pair := filtered[i:end]
			rowIdx := i / 2
			ui.Row().Key(fmt.Sprintf("plug-inst-row-%d", rowIdx)).Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Stretch)).Children(func() {
				for _, it := range pair {
					pl := it
					var upd *pluginAvailableUpdate
					if u, ok := updates[pl.ID]; ok {
						cp := u
						upd = &cp
					}
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
						a.renderInstalledPluginCardWithUpdate(pal, st, pl, upd)
					})
				}
				if len(pair) == 1 {
					ui.Box().Style(s.Grow(1), s.MinWidth(0))
				}
			})
		}
	})
}

func (a *App) renderInstalledPluginListRow(pal components.Palette, st *pluginCenterState, pl plugin.InstalledPlugin) {
	a.renderInstalledPluginListRowWithUpdate(pal, st, pl, nil)
}

func (a *App) renderInstalledPluginListRowWithUpdate(pal components.Palette, st *pluginCenterState, pl plugin.InstalledPlugin, upd *pluginAvailableUpdate) {
	name := pl.Manifest.Name.Resolve(a.lang(), pl.ID)
	desc := pl.Manifest.Description.Resolve(a.lang(), "")
	icon, iconBg, iconFg := pluginVisualStyle(pl.ID, pl.Manifest.Runtime)
	stateBg, stateFg := pluginStateColors(pal, pl.State)
	enSig := ui.NewSignal(pl.Enabled)
	logCount := a.pluginLogCount(pl.ID)
	tp := mesoPluginTilePalette()

	ui.Column().Key("plugin-list-row-"+pl.ID).Style(s.Width(s.Fill), s.Padding(11, 0), s.Gap(8)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(11), s.Grow(1), s.MinWidth(0)).Children(func() {
				components.AppIconTile(icon, iconBg, iconFg, 34)
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
						ui.Text(name).Style(s.FontSize(13.5), s.FontWeight(components.WeightSemibold), s.TextColor(pal.Text), s.SingleLine(true))
						components.Badge(pal.SurfaceHover, pal.TextMuted, "v"+pl.CurrentVersion)
						if upd != nil {
							components.Badge(tp.blueBg, tp.blueFg, a.tf("plugins.updateBadge", map[string]any{"version": upd.Catalog.Manifest.Version}))
						}
						components.Badge(pal.SurfaceHover, pal.TextSecondary, pluginRuntimeLabel(pl.Manifest.Runtime))
						components.Badge(stateBg, stateFg, a.pluginStateLabel(pl.State))
						if pl.Verified {
							components.Badge(pal.SuccessBg, pal.Success, a.t("plugins.verified"))
						}
					})
					sub := desc
					if sub == "" {
						sub = pl.ID
					}
					ui.Text(sub).Style(s.FontSize(11.5), s.TextColor(pal.TextMuted), s.SingleLine(true), s.MinWidth(0))
				})
			})

			ui.Row().Style(s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				if upd != nil && a.Plugins != nil {
					target := *upd
					components.PrimaryButton(pal, a.t("plugins.updateShort"), icons.arrowUp).
						Key("plugin-list-update-btn-" + pl.ID).
						OnClick(func() {
							a.startPluginUpdate(target)
						})
				}
				if pluginHasConfig(pl) {
					components.GhostButton(pal, a.t("plugins.configure"), icons.sliders, pal.TextSecondary, false).
						Key("plugin-list-cfg-btn-" + pl.ID).
						OnClick(func() {
							a.openInstalledPluginDetailTab(pl.ID, pluginDetailTabConfig)
						})
				}
				if a.pluginShouldShowCardLogs(pl, logCount) {
					logLbl := a.t("plugins.logs")
					if logCount > 0 {
						logLbl = fmt.Sprintf("%s (%d)", logLbl, logCount)
					}
					components.GhostButton(pal, logLbl, icons.terminal, pal.TextSecondary, false).
						Key("plugin-list-logs-btn-" + pl.ID).
						OnClick(func() {
							a.openInstalledPluginDetailTab(pl.ID, pluginDetailTabLogs)
						})
				}
				a.renderPluginDetailsLink(pal, "plugin-detail-btn-"+pl.ID, a.t("plugins.details")+" "+name, func() {
					a.openInstalledPluginDetail(pl.ID)
				})
				components.GhostButton(pal, a.t("plugins.uninstall"), icons.trash, pal.Danger, false).
					Key("plugin-uninstall-" + pl.ID).
					OnClick(func() {
						cp := pl
						st.uninstallTarget = &cp
						st.uninstallPurgeKV.Set(false)
						st.uninstallOpen.Set(true)
						a.markOverlays()
					})
				components.Switch(pal, "plugin-toggle-"+pl.ID, enSig, name, func(next bool) {
					a.setPluginEnabledFromUI(pl.ID, next)
				})
			})
		})
	})
}

func (a *App) renderInstalledPluginCard(pal components.Palette, st *pluginCenterState, pl plugin.InstalledPlugin) {
	a.renderInstalledPluginCardWithUpdate(pal, st, pl, nil)
}

func (a *App) renderInstalledPluginCardWithUpdate(pal components.Palette, st *pluginCenterState, pl plugin.InstalledPlugin, upd *pluginAvailableUpdate) {
	name := pl.Manifest.Name.Resolve(a.lang(), pl.ID)
	desc := pl.Manifest.Description.Resolve(a.lang(), "")
	enSig := ui.NewSignal(pl.Enabled)
	icon, iconBg, iconFg := pluginVisualStyle(pl.ID, pl.Manifest.Runtime)
	_, catKey := classifyPluginCategory(pl.Manifest)
	stateBg, stateFg := pluginStateColors(pal, pl.State)
	tp := mesoPluginTilePalette()

	ui.Column().Key("plugin-card-"+pl.ID).Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Grow(1),
		s.Padding(15, 16),
		s.Radius(13),
		components.SettingsGroupSurface(pal),
		s.Gap(10),
	).Children(func() {
		// Row 1: App Icon Tile + Display Name / Meta + Enable Switch
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(11), s.Grow(1), s.MinWidth(0)).Children(func() {
				components.AppIconTile(icon, iconBg, iconFg, 40)
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Text(name).Style(
						s.FontSize(14),
						s.FontWeight(components.WeightSemibold),
						s.TextColor(pal.Text),
						s.SingleLine(true),
						s.MinWidth(0),
					)
					meta := fmt.Sprintf("v%s · %s", pl.CurrentVersion, pl.ID)
					if pl.Manifest.Author != "" {
						meta += " · " + pl.Manifest.Author
					}
					ui.Text(meta).Style(
						s.Font(pal.EffectiveMonoFont()),
						s.FontSize(10.5),
						s.TextColor(pal.TextMuted),
						s.SingleLine(true),
						s.MinWidth(0),
					)
				})
			})
			components.Switch(pal, "plugin-toggle-"+pl.ID, enSig, name, func(next bool) {
				a.setPluginEnabledFromUI(pl.ID, next)
			})
		})

		// Row 2: Semantic Status & Footprint Pills
		ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
			components.Badge(pal.SurfaceHover, pal.TextSecondary, pluginRuntimeLabel(pl.Manifest.Runtime))
			components.Badge(stateBg, stateFg, a.pluginStateLabel(pl.State))
			components.Badge(pal.SurfaceHover, pal.TextMuted, a.t(catKey))
			if pl.Verified {
				components.Badge(pal.SuccessBg, pal.Success, a.t("plugins.verified"))
			} else {
				components.Badge(pal.WarningBg, pal.Warning, a.t("plugins.unsigned"))
			}
			if upd != nil {
				components.Badge(tp.blueBg, tp.blueFg, a.tf("plugins.updateBadge", map[string]any{"version": upd.Catalog.Manifest.Version}))
			}
		})

		// Row 3: Description (fixed 3-line height) & LastError
		renderPluginCardDescription(pal, "plugin-desc-"+pl.ID, desc)
		if pl.Metrics.LastError != "" {
			ui.Box().Style(
				s.Width(s.Fill),
				s.Padding(7, 10),
				s.Radius(8),
				s.Background(pal.DangerBg),
			).Children(func() {
				ui.Text(pl.Metrics.LastError).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.Danger))
			})
		}

		// Spacer keeps 2-column card footers pinned to the exact same baseline.
		ui.Box().Style(s.Grow(1))

		// Row 4: Inset Hairline + Telemetry & Quick Actions Footer
		logCount := a.pluginLogCount(pl.ID)
		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(pal.BorderSubtle), s.NoShrink(true))
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.Wrap(true)).Children(func() {
			telemetryText, telemetryTip := a.pluginTelemetryFooter(pl)
			txt := ui.Text(telemetryText).Style(
				s.FontSize(11),
				s.FontFeatures(components.TabularNums),
				s.TextColor(pal.TextMuted),
				s.SingleLine(true),
			)
			if telemetryTip != "" {
				txt.Tooltip(telemetryTip)
			}

			ui.Row().Style(s.Gap(4), s.Align(s.Center), s.Wrap(true)).Children(func() {
				if upd != nil && a.Plugins != nil {
					target := *upd
					components.PrimaryButton(pal, a.tf("plugins.updateBtn", map[string]any{"version": target.Catalog.Manifest.Version}), icons.arrowUp).
						Key("plugin-update-btn-" + pl.ID).
						OnClick(func() {
							a.startPluginUpdate(target)
						})
				}
				for _, pg := range pl.Manifest.Pages {
					page := pg
					if pl.Enabled {
						components.SecondaryButton(pal, a.t("plugins.openPage"), icons.external).
							Key("plugin-open-page-" + pl.ID + "-" + page.Route).
							OnClick(func() {
								a.OpenPluginTab(pl.ID, page.Route)
								a.Sync()
							})
						break
					}
				}
				if pluginHasConfig(pl) {
					components.GhostButton(pal, a.t("plugins.configure"), icons.sliders, pal.TextSecondary, false).
						Key("plugin-cfg-btn-" + pl.ID).
						OnClick(func() {
							a.openInstalledPluginDetailTab(pl.ID, pluginDetailTabConfig)
						})
				}
				if a.pluginShouldShowCardLogs(pl, logCount) {
					logLbl := a.t("plugins.logs")
					if logCount > 0 {
						logLbl = fmt.Sprintf("%s (%d)", logLbl, logCount)
					}
					components.GhostButton(pal, logLbl, icons.terminal, pal.TextSecondary, false).
						Key("plugin-logs-btn-" + pl.ID).
						OnClick(func() {
							a.openInstalledPluginDetailTab(pl.ID, pluginDetailTabLogs)
						})
				}
				if pl.PreviousVersion != "" {
					components.GhostButton(pal, a.t("plugins.rollback"), icons.refresh, pal.Warning, false).
						Key("plugin-rollback-" + pl.ID).
						OnClick(func() {
							cp := pl
							st.rollbackTarget = &cp
							st.rollbackOpen.Set(true)
							a.markOverlays()
						})
				}
				components.GhostButton(pal, a.t("plugins.uninstall"), icons.trash, pal.Danger, false).
					Key("plugin-uninstall-" + pl.ID).
					OnClick(func() {
						cp := pl
						st.uninstallTarget = &cp
						st.uninstallPurgeKV.Set(false)
						st.uninstallOpen.Set(true)
						a.markOverlays()
					})
				a.renderPluginDetailsLink(pal, "plugin-detail-btn-"+pl.ID, a.t("plugins.details")+" "+name, func() {
					a.openInstalledPluginDetail(pl.ID)
				})
			})
		})
	})
}

func (a *App) renderPluginCenterCatalogTab(pal components.Palette, st *pluginCenterState, installed []plugin.InstalledPlugin, catalog []plugin.CatalogEntry, catIdx, viewMode int, q string) {
	tp := mesoPluginTilePalette()
	installedByID := make(map[string]plugin.InstalledPlugin, len(installed))
	for _, pl := range installed {
		installedByID[pl.ID] = pl
	}

	ui.Column().Key("plugins-catalog").Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
		if len(catalog) == 0 {
			ui.Column().Key("plugins-cat-empty").Style(
				s.Width(s.Fill),
				s.Padding(32, 20),
				s.Radius(13),
				components.SettingsGroupSurface(pal),
				s.Align(s.Center),
				s.Gap(10),
			).Children(func() {
				components.AppIconTile(icons.plugin, tp.blueBg, tp.blueFg, 48)
				ui.Text(a.t("plugins.catalogEmptyTitle")).Style(s.FontSize(14), s.FontWeight(components.WeightSemibold), s.TextColor(pal.Text))
				ui.Text(a.t("plugins.catalogEmptyDesc")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
			})
			return
		}

		filtered := make([]plugin.CatalogEntry, 0, len(catalog))
		for _, entry := range catalog {
			code, labelKey := classifyPluginCategory(entry.Manifest)
			switch catIdx {
			case 1:
				if code != "agent" {
					continue
				}
			case 2:
				if code != "workspace" {
					continue
				}
			case 3:
				if code != "security" {
					continue
				}
			case 4:
				if code != "ui" {
					continue
				}
			}
			if q != "" {
				name := entry.Manifest.Name.Resolve(a.lang(), entry.Manifest.ID)
				desc := entry.Manifest.Description.Resolve(a.lang(), "")
				if !matchesQuery(q, entry.Manifest.ID, name, desc, string(entry.Manifest.Runtime), a.t(labelKey), entry.Manifest.Author) {
					continue
				}
			}
			filtered = append(filtered, entry)
		}

		if len(filtered) == 0 {
			ui.Column().Key("plugins-cat-no-match").Style(
				s.Width(s.Fill),
				s.Padding(28, 20),
				s.Radius(13),
				components.SettingsGroupSurface(pal),
				s.Align(s.Center),
				s.Gap(8),
			).Children(func() {
				ui.Text(a.t("plugins.noSearchResults")).Style(s.FontSize(13.5), s.FontWeight(components.WeightSemibold), s.TextColor(pal.Text))
				ui.Text(a.t("plugins.noSearchResultsDesc")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
				if q != "" || catIdx != 0 {
					components.SecondaryButton(pal, a.t("plugins.clearSearch"), icons.closeX).
						Key("plugins-cat-reset").
						OnClick(func() {
							st.searchSig.Set("")
							st.categorySig.Set(0)
						})
				}
			})
			return
		}

		// List View Mode (compact high-density Meso rows)
		if viewMode == 1 {
			ui.Column().Key("plug-cat-list").Style(
				s.Width(s.Fill),
				s.Padding(2, 16),
				s.Radius(13),
				components.SettingsGroupSurface(pal),
			).Children(func() {
				for i, item := range filtered {
					cat := item
					_, hasInst := installedByID[cat.Manifest.ID]
					if i > 0 {
						ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(pal.BorderSubtle), s.NoShrink(true))
					}
					a.renderCatalogPluginListRow(pal, cat, hasInst)
				}
			})
			return
		}

		// 2-Column Meso Catalog Card Grid
		for i := 0; i < len(filtered); i += 2 {
			end := min(i+2, len(filtered))
			rowItems := filtered[i:end]
			ui.Row().Key(fmt.Sprintf("plug-cat-row-%d", i/2)).Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Stretch)).Children(func() {
				for _, item := range rowItems {
					cat := item
					_, hasInst := installedByID[cat.Manifest.ID]
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
						a.renderCatalogPluginCard(pal, cat, hasInst)
					})
				}
				if len(rowItems) == 1 {
					ui.Box().Style(s.Grow(1), s.MinWidth(0))
				}
			})
		}
	})
}

func (a *App) renderCatalogPluginListRow(pal components.Palette, cat plugin.CatalogEntry, isInstalled bool) {
	name := cat.Manifest.Name.Resolve(a.lang(), cat.Manifest.ID)
	desc := cat.Manifest.Description.Resolve(a.lang(), "")
	icon, iconBg, iconFg := pluginVisualStyle(cat.Manifest.ID, cat.Manifest.Runtime)
	_, catKey := classifyPluginCategory(cat.Manifest)
	installed := isInstalled || cat.Installed
	upToDate := installed && (cat.InstalledVer == "" || pluginhost.CompareSemver(cat.Manifest.Version, cat.InstalledVer) <= 0)
	btnLabel := a.t("plugins.install")
	if installed && !upToDate {
		btnLabel = a.t("plugins.upgrade")
	}

	ui.Row().Key("plugin-cat-list-row-"+cat.Manifest.ID).Style(
		s.Width(s.Fill),
		s.Padding(11, 0),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Gap(12),
	).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(11), s.Grow(1), s.MinWidth(0)).Children(func() {
			components.AppIconTile(icon, iconBg, iconFg, 34)
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
					ui.Text(name).Style(s.FontSize(13.5), s.FontWeight(components.WeightSemibold), s.TextColor(pal.Text), s.SingleLine(true))
					components.Badge(pal.SurfaceHover, pal.TextMuted, a.t(catKey))
					components.Badge(pal.SurfaceHover, pal.TextSecondary, pluginRuntimeLabel(cat.Manifest.Runtime))
					meta := "v" + cat.Manifest.Version
					if cat.SizeBytes > 0 {
						meta += " · " + formatPluginBytes(cat.SizeBytes)
					}
					ui.Text(meta).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(10.5), s.TextColor(pal.TextMuted), s.SingleLine(true))
					if cat.Verified {
						components.Badge(pal.SuccessBg, pal.Success, a.t("plugins.verified"))
					}
				})
				sub := desc
				if sub == "" {
					sub = cat.Manifest.ID
				}
				ui.Text(sub).Style(s.FontSize(11.5), s.TextColor(pal.TextMuted), s.SingleLine(true), s.MinWidth(0))
			})
		})

		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			a.renderPluginDetailsLink(pal, "plugin-cat-detail-btn-"+cat.Manifest.ID, a.t("plugins.details")+" "+name, func() {
				a.openCatalogPluginDetail(cat)
			})
			if upToDate {
				components.Badge(pal.SuccessBg, pal.Success, a.t("cli.installed"))
			} else {
				components.PrimaryButton(pal, btnLabel, icons.arrowDown).
					Key("plugin-cat-install-" + cat.Manifest.ID).
					OnClick(func() {
						a.openPluginPermissionModal(cat)
					})
			}
		})
	})
}

func (a *App) renderCatalogPluginCard(pal components.Palette, cat plugin.CatalogEntry, isInstalled bool) {
	name := cat.Manifest.Name.Resolve(a.lang(), cat.Manifest.ID)
	desc := cat.Manifest.Description.Resolve(a.lang(), "")
	icon, iconBg, iconFg := pluginVisualStyle(cat.Manifest.ID, cat.Manifest.Runtime)
	_, catKey := classifyPluginCategory(cat.Manifest)
	installed := isInstalled || cat.Installed
	upToDate := installed && (cat.InstalledVer == "" || pluginhost.CompareSemver(cat.Manifest.Version, cat.InstalledVer) <= 0)
	btnLabel := a.t("plugins.install")
	if installed && !upToDate {
		btnLabel = a.t("plugins.upgrade")
	}

	ui.Column().Key("plugin-cat-"+cat.Manifest.ID).Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Grow(1),
		s.Padding(15, 16),
		s.Radius(13),
		components.SettingsGroupSurface(pal),
		s.Gap(10),
	).Children(func() {
		// Header: Icon Tile + Name/Category/ID + Runtime pill
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(11), s.Grow(1), s.MinWidth(0)).Children(func() {
				components.AppIconTile(icon, iconBg, iconFg, 40)
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Row().Style(s.Gap(6), s.Align(s.Center), s.MinWidth(0)).Children(func() {
						ui.Text(name).Style(
							s.FontSize(14),
							s.FontWeight(components.WeightSemibold),
							s.TextColor(pal.Text),
							s.SingleLine(true),
							s.MinWidth(0),
						)
						components.Badge(pal.SurfaceHover, pal.TextMuted, a.t(catKey))
					})
					sub := cat.Manifest.ID
					if cat.SizeBytes > 0 {
						sub += " · " + formatPluginBytes(cat.SizeBytes)
					}
					ui.Text(sub).Style(
						s.Font(pal.EffectiveMonoFont()),
						s.FontSize(10.5),
						s.TextColor(pal.TextMuted),
						s.SingleLine(true),
						s.MinWidth(0),
					)
				})
			})
			components.Badge(pal.SurfaceHover, pal.TextSecondary, pluginRuntimeLabel(cat.Manifest.Runtime))
		})

		// Description (fixed 3-line height so permission tags align horizontally across cards)
		renderPluginCardDescription(pal, "plugin-cat-desc-"+cat.Manifest.ID, desc)

		// Declared Permissions chips
		if len(cat.Manifest.Permissions) > 0 {
			ui.Row().Key("plugin-cat-tags-"+cat.Manifest.ID).Style(s.Width(s.Fill), s.Gap(5), s.Align(s.Center), s.Wrap(true)).Children(func() {
				shown := cat.Manifest.Permissions
				extra := 0
				if len(shown) > 4 {
					extra = len(shown) - 4
					shown = shown[:4]
				}
				for _, perm := range shown {
					if plugin.IsHighRiskPermission(perm) {
						components.Badge(pal.WarningBg, pal.Warning, string(perm))
					} else {
						components.Badge(pal.SurfaceHover, pal.TextMuted, string(perm))
					}
				}
				if extra > 0 {
					components.Badge(pal.SurfaceHover, pal.TextMuted, fmt.Sprintf("+%d", extra))
				}
			})
		}

		// Spacer aligns card footers across uneven description heights.
		ui.Box().Style(s.Grow(1))

		// Footer: Version / Author / Verification + Details + CTA
		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(pal.BorderSubtle), s.NoShrink(true))
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
			meta := "v" + cat.Manifest.Version
			if cat.Manifest.Author != "" {
				meta += " · " + cat.Manifest.Author
			}
			ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Text(meta).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true), s.MinWidth(0))
				if cat.Verified {
					components.Badge(pal.SuccessBg, pal.Success, a.t("plugins.verified"))
				} else {
					components.Badge(pal.WarningBg, pal.Warning, a.t("plugins.unsigned"))
				}
			})

			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				a.renderPluginDetailsLink(pal, "plugin-cat-detail-btn-"+cat.Manifest.ID, a.t("plugins.details")+" "+name, func() {
					a.openCatalogPluginDetail(cat)
				})
				if upToDate {
					components.Badge(pal.SuccessBg, pal.Success, a.t("cli.installed"))
				} else {
					components.PrimaryButton(pal, btnLabel, icons.arrowDown).
						Key("plugin-cat-install-" + cat.Manifest.ID).
						OnClick(func() {
							a.openPluginPermissionModal(cat)
						})
				}
			})
		})
	})
}

func (a *App) renderPluginCenterSecurityTab(pal components.Palette, safeMode bool) {
	bundle := a.pluginBundle()

	ui.Column().Key("plug-tab-security").Style(s.Width(s.Fill), s.Gap(16)).Children(func() {
		// 1. Safe Mode Governance Card
		if a.Plugins != nil {
			components.GroupedSection(pal, "plug-sec-safe-mode", a.t("plugins.safeModeTitle"), "", func() {
				safeSig := ui.NewSignal(safeMode)
				components.InsetSettingRow(pal, false, a.t("plugins.safeModeTitle"), a.t("plugins.safeModeDesc"), func() {
					components.Switch(pal, "plugins-safe-mode-switch", safeSig, a.t("plugins.safeModeTitle"), func(next bool) {
						ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
						err := a.Plugins.SetSafeMode(ctx, next)
						cancel()
						if err != nil {
							a.toast(err.Error())
						}
						a.RefreshPluginUI()
					})
				})
				if safeMode {
					ui.Box().Style(s.Width(s.Fill), s.Padding(0, 0, 10, 0)).Children(func() {
						ui.Row().Key("plugins-safe-mode-banner").Style(
							s.Width(s.Fill),
							s.Padding(9, 12),
							s.Radius(10),
							s.Background(pal.WarningBg),
							s.Gap(8),
							s.Align(s.Center),
						).Children(func() {
							ui.Icon(icons.shield).Style(s.FontSize(14), s.TextColor(pal.Warning), s.NoShrink(true))
							ui.Text(a.t("plugins.safeModeBanner")).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
						})
					})
				}
			})
		}

		// 2. Registered Named UI Slots Card
		components.GroupedSection(pal, "plug-sec-slots", a.t("plugins.slotsSectionTitle"), "", func() {
			if bundle == nil || len(bundle.Slots) == 0 {
				ui.Box().Style(s.Width(s.Fill), s.Padding(14, 0)).Children(func() {
					ui.Text(a.t("plugins.slotsEmpty")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
				})
				return
			}
			for i, sc := range bundle.Slots {
				slot := sc
				title := fmt.Sprintf("%s  ←  %s", slot.SlotID, slot.PluginID)
				sub := fmt.Sprintf("%s · P%d", slot.Title.Resolve(a.lang(), string(slot.SlotID)), slot.Priority)
				components.InsetSettingRow(pal, i > 0, title, sub, func() {
					swSig := ui.NewSignal(slot.Enabled)
					components.Switch(pal, fmt.Sprintf("plug-global-slot-%s-%s-%d", slot.PluginID, slot.SlotID, i), swSig, string(slot.SlotID), func(next bool) {
						if a.Plugins == nil {
							return
						}
						ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
						_ = a.Plugins.ToggleUI(ctx, slot.PluginID, "slot", string(slot.SlotID), next)
						cancel()
						a.RefreshPluginUI()
					})
				})
			}
		})

		// 3. Declarative UI Patches Card
		components.GroupedSection(pal, "plug-sec-patches", a.t("plugins.patchesSectionTitle"), "", func() {
			if bundle == nil || len(bundle.Patches) == 0 {
				ui.Box().Style(s.Width(s.Fill), s.Padding(14, 0)).Children(func() {
					ui.Text(a.t("plugins.patchesEmpty")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
				})
				return
			}
			for i, pt := range bundle.Patches {
				patch := pt
				title := fmt.Sprintf("%s (%s)  ←  %s", patch.Target, patch.Op, patch.PluginID)
				sub := fmt.Sprintf("ID: %s · P%d", patch.ID, patch.Priority)
				components.InsetSettingRow(pal, i > 0, title, sub, func() {
					swSig := ui.NewSignal(patch.Enabled)
					components.Switch(pal, fmt.Sprintf("plug-global-patch-%s-%s-%d", patch.PluginID, patch.ID, i), swSig, patch.ID, func(next bool) {
						if a.Plugins == nil {
							return
						}
						ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
						_ = a.Plugins.ToggleUI(ctx, patch.PluginID, "patch", patch.ID, next)
						cancel()
						a.RefreshPluginUI()
					})
				})
			}
		})

		// 4. Immutable Protected Security Surfaces Reference Card
		components.GroupedSection(pal, "plug-sec-protected", a.t("plugins.protectedTitle"), "", func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(10, 0, 12, 0), s.Gap(10)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
					ui.Text(a.t("plugins.protectedDesc")).Style(s.FontSize(12), s.TextColor(pal.TextMuted), s.Grow(1), s.MinWidth(0))
					components.Badge(pal.DangerBg, pal.Danger, a.t("plugins.hostLocked"))
				})
				ids := make([]string, 0, len(sdui.ProtectedSurfaceIDs))
				for id := range sdui.ProtectedSurfaceIDs {
					ids = append(ids, id)
				}
				sort.Strings(ids)
				ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
					for _, id := range ids {
						components.Badge(pal.DangerBg, pal.Danger, id)
					}
				})
			})
		})
	})
}
