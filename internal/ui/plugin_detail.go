package mycodeui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"mycode/internal/components"
	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type pluginDetailTabKind string

const (
	pluginDetailTabOverview    pluginDetailTabKind = "overview"
	pluginDetailTabConfig      pluginDetailTabKind = "config"
	pluginDetailTabUI          pluginDetailTabKind = "ui"
	pluginDetailTabPermissions pluginDetailTabKind = "permissions"
	pluginDetailTabLogs        pluginDetailTabKind = "logs"
)

func pluginSupportsLogs(rt plugin.RuntimeKind) bool {
	switch rt {
	case plugin.RuntimeSidecar, plugin.RuntimeWasm, plugin.RuntimeInProcess:
		return true
	default:
		return false
	}
}

func pluginHasConfig(pl plugin.InstalledPlugin) bool {
	return len(pl.Manifest.ConfigSchema) > 0
}

func pluginHasUICustomizations(pl plugin.InstalledPlugin) bool {
	return len(pl.Manifest.Slots) > 0 ||
		len(pl.Manifest.Patches) > 0 ||
		slices.Contains(pl.Manifest.Permissions, plugin.PermUIPatch) ||
		slices.Contains(pl.Manifest.Permissions, plugin.PermUITheme)
}

func (a *App) pluginLogCount(pluginID string) int {
	if a == nil || a.Plugins == nil || strings.TrimSpace(pluginID) == "" {
		return 0
	}
	return len(a.Plugins.Logs(pluginID, 120))
}

func (a *App) pluginShouldShowCardLogs(pl plugin.InstalledPlugin, logCount int) bool {
	if !pluginSupportsLogs(pl.Manifest.Runtime) {
		return false
	}
	if logCount > 0 {
		return true
	}
	switch pl.State {
	case plugin.StateRunning, plugin.StateError, plugin.StateCrashloop:
		return true
	default:
		return false
	}
}

func installedDetailTabs(pl plugin.InstalledPlugin) []pluginDetailTabKind {
	tabs := []pluginDetailTabKind{pluginDetailTabOverview}
	if pluginHasConfig(pl) {
		tabs = append(tabs, pluginDetailTabConfig)
	}
	if pluginHasUICustomizations(pl) {
		tabs = append(tabs, pluginDetailTabUI)
	}
	tabs = append(tabs, pluginDetailTabPermissions)
	if pluginSupportsLogs(pl.Manifest.Runtime) {
		tabs = append(tabs, pluginDetailTabLogs)
	}
	return tabs
}

func (a *App) openInstalledPluginDetail(pluginID string) {
	a.openInstalledPluginDetailTab(pluginID, pluginDetailTabOverview)
}

func (a *App) openInstalledPluginDetailTab(pluginID string, target pluginDetailTabKind) {
	st := a.ensurePluginCenterState()
	st.detailCatalogEntry = nil
	id := strings.TrimSpace(pluginID)
	tabIdx := 0
	for _, pl := range a.cachedInstalledPlugins() {
		if pl.ID == id {
			tabs := installedDetailTabs(pl)
			if i := slices.Index(tabs, target); i >= 0 {
				tabIdx = i
			}
			break
		}
	}
	st.detailTabSig.Set(tabIdx)
	st.detailModeSig.Set("installed:" + id)
	a.markChat()
}

func (a *App) openCatalogPluginDetail(entry plugin.CatalogEntry) {
	st := a.ensurePluginCenterState()
	cp := entry
	st.detailCatalogEntry = &cp
	st.detailTabSig.Set(0)
	// If already installed, jump straight into the rich installed detail view.
	for _, pl := range a.cachedInstalledPlugins() {
		if pl.ID == entry.Manifest.ID {
			st.detailModeSig.Set("installed:" + pl.ID)
			a.markChat()
			return
		}
	}
	st.detailModeSig.Set("catalog:" + strings.TrimSpace(entry.Manifest.ID))
	a.markChat()
}

func (a *App) closePluginDetail() {
	st := a.ensurePluginCenterState()
	st.detailModeSig.Set("")
	st.detailCatalogEntry = nil
	a.markChat()
}

// renderPluginDetailPage renders the dedicated full-page Meso Plugin Detail view
// (modeled after mytoken's plugin_detail.go) for both installed plugins and
// catalog packages, with zero top chat tab bar and zero popups.
func (a *App) renderPluginDetailPage(pal components.Palette, st *pluginCenterState, mode string) {
	c := ui.Current()
	bar := c.TitleBar()
	topH := func() s.Length { return s.Px(max(float32(42), bar.Get().Height)) }

	var installed *plugin.InstalledPlugin
	var catalog *plugin.CatalogEntry

	installedList := a.cachedInstalledPlugins()
	catalogList := a.cachedCatalogPlugins()

	switch {
	case strings.HasPrefix(mode, "installed:"):
		targetID := strings.TrimPrefix(mode, "installed:")
		for i := range installedList {
			if installedList[i].ID == targetID {
				cp := installedList[i]
				installed = &cp
				break
			}
		}
		// Fallback to catalog entry if plugin was just uninstalled while on detail.
		if installed == nil {
			for i := range catalogList {
				if catalogList[i].Manifest.ID == targetID {
					cp := catalogList[i]
					catalog = &cp
					break
				}
			}
		}
	case strings.HasPrefix(mode, "catalog:"):
		targetID := strings.TrimPrefix(mode, "catalog:")
		// Upgrade smoothly into Installed detail right after installation completes.
		for i := range installedList {
			if installedList[i].ID == targetID {
				cp := installedList[i]
				installed = &cp
				break
			}
		}
		if installed == nil {
			for i := range catalogList {
				if catalogList[i].Manifest.ID == targetID {
					cp := catalogList[i]
					catalog = &cp
					break
				}
			}
			if catalog == nil && st.detailCatalogEntry != nil && st.detailCatalogEntry.Manifest.ID == targetID {
				cp := *st.detailCatalogEntry
				catalog = &cp
			}
		}
	}

	// Not found fallback
	if installed == nil && catalog == nil {
		ui.Column().Key("plug-detail-page-empty").Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.Background)).Children(func() {
			a.renderPluginDetailTopBar(pal, topH, a.t("plugins.detailNotFound"), nil)
			ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(32), s.Gap(10)).Children(func() {
				tp := mesoPluginTilePalette()
				components.AppIconTile(icons.plugin, tp.blueBg, tp.blueFg, 48)
				ui.Text(a.t("plugins.detailNotFound")).Style(s.FontSize(15), s.FontWeight(components.WeightSemibold), s.TextColor(pal.Text))
				ui.Text(a.t("plugins.detailNotFoundDesc")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
				components.SecondaryButton(pal, a.t("plugins.backToCenter"), icons.chevronL).
					Key("plug-detail-empty-back").
					OnClick(func() { a.closePluginDetail() })
			})
		})
		return
	}

	var mf plugin.Manifest
	var dispName, version, source, digest string
	var verified bool
	if installed != nil {
		mf = installed.Manifest
		dispName = mf.Name.Resolve(a.lang(), installed.ID)
		version = installed.CurrentVersion
		source = installed.Source
		digest = installed.ArchiveDigest
		verified = installed.Verified
	} else {
		mf = catalog.Manifest
		dispName = mf.Name.Resolve(a.lang(), mf.ID)
		version = mf.Version
		source = catalog.Source
		digest = catalog.ArchiveSHA256
		verified = catalog.Verified
	}
	icon, iconBg, iconFg := pluginVisualStyle(mf.ID, mf.Runtime)
	_, catKey := classifyPluginCategory(mf)
	bundle := a.pluginBundle()
	var availUpdate *pluginAvailableUpdate
	if installed != nil {
		if updates := computePluginUpdates(installedList, catalogList); updates != nil {
			if u, ok := updates[installed.ID]; ok {
				cp := u
				availUpdate = &cp
			}
		}
	}
	tp := mesoPluginTilePalette()

	ui.Column().Key("plug-detail-page-"+mf.ID).Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.Background), components.PageEnterTransition).Children(func() {
		// 1. Draggable Breadcrumb Back Header (replaces top chat tab strip cleanly)
		a.renderPluginDetailTopBar(pal, topH, dispName, func() {
			components.Badge(pal.SurfaceHover, pal.TextSecondary, pluginRuntimeLabel(mf.Runtime))
			if installed != nil {
				stBg, stFg := pluginStateColors(pal, installed.State)
				components.Badge(stBg, stFg, a.pluginStateLabel(installed.State))
			} else if verified {
				components.Badge(pal.SuccessBg, pal.Success, a.t("plugins.verified"))
			}
		})

		// 2. Full-Height Scrollable Detail Body
		ui.ScrollView().Key("plug-detail-scroll-"+mf.ID).Scrollbars(false).Style(
			s.Grow(1),
			s.Width(s.Fill),
			s.Padding(14, 28, 36, 28),
		).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.MaxWidth(1040), s.Gap(16)).Children(func() {
					// Hero App Banner Card
					ui.Column().Key("plug-detail-hero-"+mf.ID).Style(
						s.Width(s.Fill),
						s.Padding(18, 20),
						s.Radius(14),
						components.SettingsGroupSurface(pal),
						s.Gap(12),
					).Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(16), s.Wrap(true)).Children(func() {
							ui.Row().Style(s.Align(s.Center), s.Gap(14), s.Grow(1), s.MinWidth(260)).Children(func() {
								components.AppIconTile(icon, iconBg, iconFg, 52)
								ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
									ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
										ui.Text(dispName).Style(
											s.FontSize(18),
											s.FontWeight(components.WeightSemibold),
											s.LetterSpacing(components.TrackingHeading),
											s.TextColor(pal.Text),
										)
										components.Badge(pal.SurfaceHover, pal.TextMuted, a.t(catKey))
										if verified {
											components.Badge(pal.SuccessBg, pal.Success, a.t("plugins.verified"))
										} else {
											components.Badge(pal.WarningBg, pal.Warning, a.t("plugins.unsigned"))
										}
										if availUpdate != nil {
											components.Badge(tp.blueBg, tp.blueFg, a.tf("plugins.updateBadge", map[string]any{"version": availUpdate.Catalog.Manifest.Version}))
										}
									})
									metaParts := []string{"v" + version, mf.ID}
									if mf.Author != "" {
										metaParts = append(metaParts, mf.Author)
									}
									if source != "" {
										metaParts = append(metaParts, source)
									}
									if mf.MinHostVersion != "" {
										metaParts = append(metaParts, ">=v"+mf.MinHostVersion)
									}
									ui.Text(strings.Join(metaParts, "  ·  ")).Style(
										s.Font(pal.EffectiveMonoFont()),
										s.FontSize(11),
										s.TextColor(pal.TextMuted),
										s.SingleLine(true),
										s.MinWidth(0),
									)
								})
							})

							// Right Lifecycle Action Controls
							ui.Row().Style(s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
								if installed != nil {
									pl := *installed
									enSig := ui.NewSignal(pl.Enabled)
									components.Switch(pal, "plug-detail-sw-"+pl.ID, enSig, dispName, func(next bool) {
										a.setPluginEnabledFromUI(pl.ID, next)
									})
									if pl.PreviousVersion != "" {
										components.SecondaryButton(pal, fmt.Sprintf("%s (v%s)", a.t("plugins.rollback"), pl.PreviousVersion), icons.refresh).
											Key("plug-detail-rollback-" + pl.ID).
											OnClick(func() {
												cp := pl
												st.rollbackTarget = &cp
												st.rollbackOpen.Set(true)
												a.markOverlays()
											})
									}
									components.GhostButton(pal, a.t("plugins.uninstall"), icons.trash, pal.Danger, false).
										Key("plug-detail-uninstall-" + pl.ID).
										OnClick(func() {
											cp := pl
											st.uninstallTarget = &cp
											st.uninstallPurgeKV.Set(false)
											st.uninstallOpen.Set(true)
											a.markOverlays()
										})
								} else if catalog != nil {
									cat := *catalog
									lbl := a.t("plugins.install")
									if cat.Installed {
										lbl = a.t("plugins.upgrade")
									}
									components.PrimaryButton(pal, lbl, icons.arrowDown).
										Key("plug-detail-install-" + cat.Manifest.ID).
										OnClick(func() {
											a.openPluginPermissionModal(cat)
										})
								}
							})
						})

						if desc := mf.Description.Resolve(a.lang(), ""); desc != "" {
							ui.Text(desc).Style(s.FontSize(12.5), s.LineHeight(1.5), s.TextColor(pal.TextSecondary))
						}
						if availUpdate != nil && a.Plugins != nil {
							target := *availUpdate
							ui.Row().Key("plug-detail-update-banner-"+mf.ID).Style(
								s.Width(s.Fill),
								s.Padding(10, 12),
								s.Radius(10),
								s.Background(tp.blueBg),
								s.Align(s.Center),
								s.Justify(s.SpaceBetween),
								s.Gap(12),
								s.Wrap(true),
							).Children(func() {
								ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Grow(1), s.MinWidth(200)).Children(func() {
									ui.Icon(icons.arrowUp).Style(s.FontSize(14), s.TextColor(tp.blueFg), s.NoShrink(true))
									ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
										ui.Text(a.tf("plugins.detailUpdateBanner", map[string]any{
											"version": target.Catalog.Manifest.Version,
											"current": target.Installed.CurrentVersion,
										})).Style(s.FontSize(12.5), s.FontWeight(components.WeightSemibold), s.TextColor(pal.Text))
										if len(target.NewPermissions) > 0 {
											permStrs := make([]string, len(target.NewPermissions))
											for i, p := range target.NewPermissions {
												permStrs[i] = string(p)
											}
											ui.Text(a.tf("plugins.detailUpdateNewPerms", map[string]any{
												"perms": strings.Join(permStrs, ", "),
											})).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
										}
									})
								})
								components.PrimaryButton(pal, a.tf("plugins.updateBtn", map[string]any{"version": target.Catalog.Manifest.Version}), icons.arrowUp).
									Key("plug-detail-update-cta-" + mf.ID).
									OnClick(func() {
										a.startPluginUpdate(target)
									})
							})
						}
						if installed != nil && installed.Metrics.LastError != "" {
							ui.Box().Style(s.Width(s.Fill), s.Padding(8, 12), s.Radius(9), s.Background(pal.DangerBg)).Children(func() {
								ui.Text(installed.Metrics.LastError).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.Danger))
							})
						}

						// Extension Footprint Inventory Chips
						a.renderPluginFootprintPills(pal, mf, bundle, mf.ID)

						// Quick jump actions for installed plugins declaring pages / settings tabs
						if installed != nil && (len(mf.Pages) > 0 || len(mf.SettingsTabs) > 0) {
							ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(pal.BorderSubtle), s.NoShrink(true))
							ui.Row().Style(s.Gap(8), s.Wrap(true), s.Align(s.Center)).Children(func() {
								for _, pg := range mf.Pages {
									page := pg
									if installed.Enabled {
										components.PrimaryButton(pal, a.t("plugins.openPage")+": "+page.Title.Resolve(a.lang(), page.Route), icons.external).
											Key("plug-detail-open-pg-" + mf.ID + "-" + page.Route).
											OnClick(func() {
												a.OpenPluginTab(mf.ID, page.Route)
												a.Sync()
											})
									}
								}
								for _, tb := range mf.SettingsTabs {
									tabDecl := tb
									if installed.Enabled {
										components.SecondaryButton(pal, a.t("plugins.openSettingsTab")+": "+tabDecl.Title.Resolve(a.lang(), tabDecl.ID), icons.sliders).
											Key("plug-detail-open-set-" + mf.ID + "-" + tabDecl.ID).
											OnClick(func() {
												a.pluginUI.activeSettingsKey = pluginSettingsTabKey(mf.ID, tabDecl.ID)
												a.OpenSettings()
												a.Sync()
											})
									}
								}
							})
						}
					})

					// 3. 4-Tile Live Telemetry / Package Info Strip
					a.renderPluginDetailStatsStrip(pal, installed, catalog, mf)

					// 4. Detail Sub-Navigation Tabs + Sub-Tab Body
					if installed != nil {
						pl := *installed
						tabs := installedDetailTabs(pl)
						if st.detailTabSig.Peek() < 0 || st.detailTabSig.Peek() >= len(tabs) {
							st.detailTabSig.Set(0)
						}
						tabLabels := make([]string, len(tabs))
						for i, kind := range tabs {
							switch kind {
							case pluginDetailTabConfig:
								tabLabels[i] = a.t("plugins.detailTabConfig")
							case pluginDetailTabUI:
								tabLabels[i] = a.t("plugins.detailTabUI")
							case pluginDetailTabPermissions:
								tabLabels[i] = a.t("plugins.detailTabPermissions")
							case pluginDetailTabLogs:
								tabLabels[i] = a.t("plugins.detailTabLogs")
							default:
								tabLabels[i] = a.t("plugins.detailTabOverview")
							}
						}
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
							components.Segmented(pal, st.detailTabSig, false, tabLabels...)
						})

						ui.Dynamic(func() {
							_ = a.sig.chatRev.Get()
							_ = a.sig.settingsRev.Get()
							_ = a.sig.locale.Get()
							idx := st.detailTabSig.Get()
							if idx < 0 || idx >= len(tabs) {
								idx = 0
							}
							switch tabs[idx] {
							case pluginDetailTabConfig:
								a.renderPluginDetailConfigTab(pal, st, pl)
							case pluginDetailTabUI:
								a.renderPluginDetailUITab(pal, pl)
							case pluginDetailTabPermissions:
								a.renderPluginDetailPermissionsTab(pal, mf, verified, digest, pl.GrantedPermissions, nil)
							case pluginDetailTabLogs:
								a.renderPluginDetailLogsTab(pal, pl)
							default:
								a.renderPluginDetailOverviewTab(pal, st, &pl, nil, mf, version, source, digest)
							}
						})
					} else if catalog != nil {
						cat := *catalog
						if st.detailTabSig.Peek() > 1 {
							st.detailTabSig.Set(0)
						}
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
							components.Segmented(pal, st.detailTabSig, false,
								a.t("plugins.detailTabCapabilities"),
								a.t("plugins.detailTabPermissions"),
							)
						})

						ui.Dynamic(func() {
							_ = a.sig.chatRev.Get()
							_ = a.sig.settingsRev.Get()
							_ = a.sig.locale.Get()
							subTab := st.detailTabSig.Get()
							switch subTab {
							case 1:
								a.renderPluginDetailPermissionsTab(pal, mf, verified, digest, nil, &cat)
							default:
								a.renderPluginDetailOverviewTab(pal, st, nil, &cat, mf, version, source, digest)
							}
						})
					}
				})
			})
		})
	})
}

func (a *App) renderPluginDetailTopBar(pal components.Palette, topH func() s.Length, title string, trailing func()) {
	c := ui.Current()
	bar := c.TitleBar()
	ui.Row().Key("plug-detail-topbar").DragWindow().Style(
		s.Width(s.Fill),
		s.Height(topH),
		s.Padding(func() s.Edges {
			padL := float32(20)
			if a.sig.sidebarHidden.Get() {
				if l := bar.Get().Left; l > 0 {
					padL = l + 10
				}
			}
			return s.Pad(0, 24, 0, padL)
		}),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Gap(10),
		s.BorderWidth(0, 0, 1, 0),
		s.BorderColor(pal.BorderSubtle),
		s.NoShrink(true),
	).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Grow(1), s.MinWidth(0)).Children(func() {
			ui.Show(func() bool { return a.sig.sidebarHidden.Get() }, func() {
				expBtn := ui.ButtonBase().Group().Key("plug-detail-expand-sb").Label(a.t("tab.toggleSidebarLabel")).Style(
					s.Width(26),
					s.Height(26),
					s.Radius(6),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Cursor(s.CursorPointer),
					s.NoShrink(true),
					s.Hover(s.Background(pal.SurfaceHover), s.Scale(1.04)),
					components.PressScale(0.92),
					components.HoverTransition,
				).OnClick(func() {
					a.SidebarHidden = false
					a.markScreen()
				})
				expBtn.Children(func() {
					ui.Icon(icons.panelLeft).Style(s.FontSize(15), s.TextColor(pal.IconMuted), s.GroupHover(s.TextColor(pal.Text)), components.IconHoverAttr(icons.panelLeft))
				})
			})

			backBtn := ui.ButtonBase().Group().Key("plug-detail-back").Label(a.t("plugins.backToCenter")).Style(
				s.Height(28),
				s.Padding(0, 8, 0, 6),
				s.Radius(7),
				s.Gap(5),
				s.Align(s.Center),
				s.Cursor(s.CursorPointer),
				s.NoShrink(true),
				s.Hover(s.Background(pal.SurfaceHover)),
				components.PressScale(0.97),
				components.HoverTransition,
			).OnClick(func() {
				a.closePluginDetail()
			})
			backBtn.Children(func() {
				ui.Icon(icons.chevronL).Style(s.FontSize(12), s.TextColor(pal.IconMuted), s.GroupHover(s.TextColor(pal.Text)), components.IconHoverAttr(icons.chevronL))
				ui.Text(a.t("plugins.backToCenter")).Style(s.FontSize(12.5), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
			})

			ui.Box().Style(s.Width(1), s.Height(14), s.Background(pal.Border), s.NoShrink(true))

			ui.Text(a.t("plugins.centerTitle")).Style(s.FontSize(12), s.TextColor(pal.TextMuted), s.SingleLine(true), s.NoShrink(true))
			ui.Icon(icons.chevronR).Style(s.FontSize(10), s.TextColor(pal.TextMuted.Alpha(0.65)), s.NoShrink(true))
			ui.Text(title).Style(s.FontSize(12.5), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true), s.MinWidth(0))
		})

		if trailing != nil {
			ui.Row().Style(s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(trailing)
		}
	})
}

func (a *App) renderPluginFootprintPills(pal components.Palette, mf plugin.Manifest, bundle *sdui.UIManifestBundle, pluginID string) {
	slotCount := len(mf.Slots)
	patchCount := len(mf.Patches)
	if bundle != nil && pluginID != "" {
		liveSlots, livePatches := 0, 0
		for _, sc := range bundle.Slots {
			if sc.PluginID == pluginID {
				liveSlots++
			}
		}
		for _, pt := range bundle.Patches {
			if pt.PluginID == pluginID {
				livePatches++
			}
		}
		if liveSlots > slotCount {
			slotCount = liveSlots
		}
		if livePatches > patchCount {
			patchCount = livePatches
		}
	}

	tp := mesoPluginTilePalette()
	type fpChip struct {
		text   string
		bg, fg s.Color
	}
	var chips []fpChip
	if len(mf.Pages) > 0 {
		chips = append(chips, fpChip{a.tf("plugins.footprintPages", map[string]any{"count": len(mf.Pages)}), tp.blueBg, tp.blueFg})
	}
	if len(mf.InspectorPanels) > 0 {
		chips = append(chips, fpChip{a.tf("plugins.footprintInspectors", map[string]any{"count": len(mf.InspectorPanels)}), tp.cyanBg, tp.cyanFg})
	}
	if len(mf.SettingsTabs) > 0 {
		chips = append(chips, fpChip{a.tf("plugins.footprintSettings", map[string]any{"count": len(mf.SettingsTabs)}), pal.SurfaceHover, pal.TextSecondary})
	}
	if slotCount > 0 {
		chips = append(chips, fpChip{a.tf("plugins.footprintSlots", map[string]any{"count": slotCount}), pal.SuccessBg, pal.Success})
	}
	if patchCount > 0 {
		chips = append(chips, fpChip{a.tf("plugins.footprintPatches", map[string]any{"count": patchCount}), pal.WarningBg, pal.Warning})
	}
	cmdTotal := len(mf.Commands) + len(mf.ComposerCmds) + len(mf.MentionSources)
	if cmdTotal > 0 {
		chips = append(chips, fpChip{a.tf("plugins.footprintCommands", map[string]any{"count": cmdTotal}), tp.violetBg, tp.violetFg})
	}
	if len(mf.Hooks) > 0 {
		chips = append(chips, fpChip{a.tf("plugins.footprintHooks", map[string]any{"count": len(mf.Hooks)}), tp.emeraldBg, tp.emeraldFg})
	}
	if len(mf.ConfigSchema) > 0 {
		chips = append(chips, fpChip{a.tf("plugins.footprintConfig", map[string]any{"count": len(mf.ConfigSchema)}), pal.SurfaceHover, pal.TextSecondary})
	}
	if len(chips) == 0 {
		return
	}
	ui.Row().Style(s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
		for _, ch := range chips {
			components.Badge(ch.bg, ch.fg, ch.text)
		}
	})
}

func (a *App) renderPluginDetailStatsStrip(pal components.Palette, installed *plugin.InstalledPlugin, catalog *plugin.CatalogEntry, mf plugin.Manifest) {
	type statItem struct {
		label string
		value string
	}
	var items []statItem
	if installed != nil {
		rssVal := "—"
		if installed.Metrics.RSSBytes > 0 {
			rssVal = formatPluginBytes(installed.Metrics.RSSBytes)
		} else if installed.Manifest.Runtime == plugin.RuntimeACPSpec ||
			installed.Manifest.Runtime == plugin.RuntimeUIPatch ||
			!installed.Enabled ||
			installed.State == plugin.StateSleeping ||
			installed.State == plugin.StateDisabled {
			rssVal = "0 B"
		}
		latVal := "—"
		if installed.Metrics.AvgLatencyMs > 0 {
			latVal = fmt.Sprintf("%.1f ms", installed.Metrics.AvgLatencyMs)
		}
		items = []statItem{
			{a.t("plugins.statVersion"), "v" + installed.CurrentVersion},
			{a.t("plugins.statMemory"), rssVal},
			{a.t("plugins.statLatency"), latVal},
			{a.t("plugins.statRestarts"), fmt.Sprintf("%d / %d", installed.Metrics.Restarts, installed.Metrics.ActiveLeases)},
		}
	} else if catalog != nil {
		sizeVal := "—"
		if catalog.SizeBytes > 0 {
			sizeVal = formatPluginBytes(catalog.SizeBytes)
		}
		items = []statItem{
			{a.t("plugins.statVersion"), "v" + mf.Version},
			{a.t("plugins.statSize"), sizeVal},
			{a.t("plugins.statRuntime"), pluginRuntimeLabel(mf.Runtime)},
			{a.t("plugins.statPermissions"), fmt.Sprintf("%d", len(mf.Permissions))},
		}
	}
	ui.Row().Key("plug-detail-stats").Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Stretch)).Children(func() {
		for i, st := range items {
			it := st
			ui.Column().Key(fmt.Sprintf("plug-dstat-%d", i)).Style(
				s.Grow(1),
				s.MinWidth(0),
				s.Padding(12, 14),
				s.Radius(13),
				components.SettingsGroupSurface(pal),
				s.Gap(4),
			).Children(func() {
				ui.Text(it.label).Style(s.FontSize(11.5), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted), s.SingleLine(true))
				ui.Text(it.value).Style(
					s.FontSize(17),
					s.FontWeight(components.WeightSemibold),
					s.FontFeatures(components.TabularNums),
					s.TextColor(pal.Text),
					s.SingleLine(true),
				)
			})
		}
	})
}

func (a *App) renderPluginDetailOverviewTab(pal components.Palette, st *pluginCenterState, installed *plugin.InstalledPlugin, catalog *plugin.CatalogEntry, mf plugin.Manifest, version, source, digest string) {
	c := ui.Current()
	ui.Column().Key("plug-detail-ov-"+mf.ID).Style(s.Width(s.Fill), s.Gap(14)).Children(func() {
		// 2-Column Metadata & Capabilities Cards
		ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Stretch)).Children(func() {
			// Left Card: Runtime & Package Metadata
			ui.Column().Key("plug-ov-meta-"+mf.ID).Style(
				s.Grow(1),
				s.MinWidth(0),
				s.Height(s.Fill),
				s.Padding(15, 16),
				s.Radius(13),
				components.SettingsGroupSurface(pal),
				s.Gap(10),
			).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
					ui.Text(a.t("plugins.metaTitle")).Style(s.FontSize(13), s.FontWeight(components.WeightSemibold), s.TextColor(pal.Text))
					components.GhostButton(pal, a.t("plugins.copyID"), icons.copyIcon, pal.TextSecondary, false).
						Key("plug-copy-id-" + mf.ID).
						OnClick(func() {
							c.WriteClipboard(mf.ID)
							a.toast(a.t("plugins.copiedID") + ": " + mf.ID)
						})
				})
				ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(pal.BorderSubtle), s.NoShrink(true))
				renderDetailKVRow(pal, a.t("plugins.fieldID"), mf.ID, true)
				renderDetailKVRow(pal, a.t("plugins.fieldRuntime"), pluginRuntimeLabel(mf.Runtime), false)
				if mf.Author != "" {
					renderDetailKVRow(pal, a.t("plugins.fieldAuthor"), mf.Author, false)
				}
				if mf.Entrypoint != "" {
					renderDetailKVRow(pal, a.t("plugins.fieldEntrypoint"), mf.Entrypoint, true)
				}
				if mf.MinHostVersion != "" {
					renderDetailKVRow(pal, a.t("plugins.fieldMinHost"), "v"+mf.MinHostVersion, true)
				}
				if source != "" {
					renderDetailKVRow(pal, a.t("plugins.fieldSource"), a.pluginSourceLabel(source), false)
				}
				sourceURL := ""
				if installed != nil && strings.TrimSpace(installed.SourceURL) != "" {
					sourceURL = strings.TrimSpace(installed.SourceURL)
				} else if catalog != nil && strings.TrimSpace(catalog.SourceURL) != "" {
					sourceURL = strings.TrimSpace(catalog.SourceURL)
				}
				if sourceURL != "" {
					openTarget := sourceURL
					ui.Row().Key("plug-ov-source-url").Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
						ui.Text(a.t("plugins.fieldSourceURL")).Style(s.FontSize(12), s.TextColor(pal.TextMuted), s.NoShrink(true))
						linkBtn := ui.ButtonBase().Key("plug-open-source-url").Label(openTarget).Tooltip(openTarget).Style(
							s.Padding(2, 6),
							s.Radius(5),
							s.Gap(4),
							s.Align(s.Center),
							s.Cursor(s.CursorPointer),
							s.MinWidth(0),
							s.Hover(s.Background(pal.SurfaceHover)),
							components.HoverTransition,
						).OnClick(func() {
							a.openExternalURL(openTarget)
						})
						linkBtn.Children(func() {
							ui.Text(strings.TrimPrefix(openTarget, "https://")).Style(
								s.Font(pal.EffectiveMonoFont()),
								s.FontSize(11.5),
								s.TextColor(pal.Link),
								s.SingleLine(true),
								s.MinWidth(0),
							)
							ui.Icon(icons.external).Style(s.FontSize(11), s.TextColor(pal.Link), s.NoShrink(true))
						})
					})
				}
				if digest != "" {
					short := digest
					if len(short) > 18 {
						short = short[:18] + "…"
					}
					renderDetailKVRow(pal, a.t("plugins.fieldDigest"), short, true)
				}
				if installed != nil && installed.PreviousVersion != "" {
					renderDetailKVRow(pal, a.t("plugins.fieldRollback"), "v"+installed.PreviousVersion, true)
				}
				if installed != nil && installed.Metrics.PID > 0 {
					renderDetailKVRow(pal, "PID", fmt.Sprintf("%d", installed.Metrics.PID), true)
				}
				if catalog != nil && catalog.SizeBytes > 0 {
					renderDetailKVRow(pal, a.t("plugins.statSize"), formatPluginBytes(catalog.SizeBytes), false)
				}
			})

			// Right Card: Capabilities & Network Boundary
			ui.Column().Key("plug-ov-cap-"+mf.ID).Style(
				s.Grow(1),
				s.MinWidth(0),
				s.Height(s.Fill),
				s.Padding(15, 16),
				s.Radius(13),
				components.SettingsGroupSurface(pal),
				s.Gap(10),
			).Children(func() {
				ui.Text(a.t("plugins.capTitle")).Style(s.FontSize(13), s.FontWeight(components.WeightSemibold), s.TextColor(pal.Text))
				ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(pal.BorderSubtle), s.NoShrink(true))

				// Declared Host Permissions
				ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
					ui.Text(fmt.Sprintf("%s (%d)", a.t("plugins.declaredPerms"), len(mf.Permissions))).Style(
						s.FontSize(11.5),
						s.FontWeight(components.WeightMedium),
						s.TextColor(pal.TextMuted),
					)
					if len(mf.Permissions) == 0 {
						ui.Text(a.t("plugins.permNone")).Style(s.FontSize(12), s.TextColor(pal.TextSecondary))
					} else {
						ui.Row().Style(s.Gap(5), s.Wrap(true), s.Align(s.Center)).Children(func() {
							for _, perm := range mf.Permissions {
								if plugin.IsHighRiskPermission(perm) {
									components.Badge(pal.WarningBg, pal.Warning, string(perm))
								} else {
									components.Badge(pal.SurfaceHover, pal.TextSecondary, string(perm))
								}
							}
						})
					}
				})

				ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(pal.BorderSubtle), s.NoShrink(true))

				// Allowed Outbound Hosts
				ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
					ui.Text(a.t("plugins.allowedHosts")).Style(
						s.FontSize(11.5),
						s.FontWeight(components.WeightMedium),
						s.TextColor(pal.TextMuted),
					)
					if len(mf.AllowedHosts) == 0 {
						ui.Text(a.t("plugins.noAllowedHosts")).Style(s.FontSize(12), s.TextColor(pal.TextSecondary))
					} else {
						ui.Row().Style(s.Gap(5), s.Wrap(true), s.Align(s.Center)).Children(func() {
							for _, host := range mf.AllowedHosts {
								components.Badge(pal.SurfaceHover, pal.Text, host)
							}
						})
					}
				})

				// Slash commands / Mention sources / Hooks summary
				if len(mf.ComposerCmds) > 0 || len(mf.MentionSources) > 0 || len(mf.Hooks) > 0 {
					ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(pal.BorderSubtle), s.NoShrink(true))
					ui.Row().Style(s.Gap(5), s.Wrap(true), s.Align(s.Center)).Children(func() {
						for _, cc := range mf.ComposerCmds {
							components.Badge(pal.SurfaceHover, pal.TextSecondary, "/"+cc.Name)
						}
						for _, ms := range mf.MentionSources {
							components.Badge(pal.SurfaceHover, pal.TextSecondary, "@"+ms.Prefix)
						}
						for _, hk := range mf.Hooks {
							components.Badge(pal.SuccessBg, pal.Success, string(hk))
						}
					})
				}
			})
		})

	})
}

func (a *App) renderPluginDetailConfigTab(pal components.Palette, st *pluginCenterState, pl plugin.InstalledPlugin) {
	components.GroupedSection(pal, "plug-detail-cfg-"+pl.ID, a.t("plugins.detailConfigTitle"), "", func() {
		ui.Box().Style(s.Width(s.Fill), s.Padding(12, 0)).Children(func() {
			a.renderPluginConfigFormBody(pal, st, pl)
		})
	})
}

func (a *App) renderPluginDetailUITab(pal components.Palette, pl plugin.InstalledPlugin) {
	livePatches := append([]sdui.UIPatch(nil), pl.Manifest.Patches...)
	seenPatch := make(map[string]bool, len(livePatches))
	for _, pt := range livePatches {
		seenPatch[pt.ID] = true
	}
	if bundle := a.pluginBundle(); bundle != nil {
		for _, pt := range bundle.Patches {
			if pt.PluginID == pl.ID && !seenPatch[pt.ID] {
				livePatches = append(livePatches, pt)
				seenPatch[pt.ID] = true
			}
		}
	}

	if len(pl.Manifest.Slots) == 0 && len(livePatches) == 0 {
		ui.Column().Key("plug-detail-ui-empty").Style(
			s.Width(s.Fill),
			s.Padding(28, 20),
			s.Radius(13),
			components.SettingsGroupSurface(pal),
			s.Align(s.Center),
			s.Gap(6),
		).Children(func() {
			ui.Text(a.t("plugins.detailNoUI")).Style(s.FontSize(12.5), s.TextColor(pal.TextMuted))
		})
		return
	}

	ui.Column().Key("plug-detail-ui-"+pl.ID).Style(s.Width(s.Fill), s.Gap(14)).Children(func() {
		if len(pl.Manifest.Slots) > 0 {
			components.GroupedSection(pal, "plug-det-slots-"+pl.ID, a.t("plugins.slotsSectionTitle"), "", func() {
				for i, sl := range pl.Manifest.Slots {
					slot := sl
					on := !slices.Contains(pl.DisabledSlotIDs, slot.SlotID)
					swSig := ui.NewSignal(on)
					components.InsetSettingRow(pal, i > 0, string(slot.SlotID), slot.Title.Resolve(a.lang(), string(slot.SlotID)), func() {
						components.Switch(pal, "plug-det-slot-sw-"+pl.ID+"-"+string(slot.SlotID), swSig, string(slot.SlotID), func(next bool) {
							ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
							_ = a.Plugins.ToggleUI(ctx, pl.ID, "slot", string(slot.SlotID), next)
							cancel()
							a.RefreshPluginUI()
						})
					})
				}
			})
		}
		if len(livePatches) > 0 {
			components.GroupedSection(pal, "plug-det-patches-"+pl.ID, a.t("plugins.patchesSectionTitle"), "", func() {
				for i, pt := range livePatches {
					patch := pt
					on := !slices.Contains(pl.DisabledPatchIDs, patch.ID)
					swSig := ui.NewSignal(on)
					title := fmt.Sprintf("%s (%s)", patch.Target, patch.Op)
					sub := fmt.Sprintf("ID: %s · P%d", patch.ID, patch.Priority)
					if patch.Description != "" {
						sub = patch.Description + " · " + sub
					}
					components.InsetSettingRow(pal, i > 0, title, sub, func() {
						components.Switch(pal, "plug-det-patch-sw-"+pl.ID+"-"+patch.ID, swSig, patch.ID, func(next bool) {
							ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
							_ = a.Plugins.ToggleUI(ctx, pl.ID, "patch", patch.ID, next)
							cancel()
							a.RefreshPluginUI()
						})
					})
				}
			})
		}
	})
}

func (a *App) renderPluginDetailPermissionsTab(pal components.Palette, mf plugin.Manifest, verified bool, digest string, granted []plugin.Permission, catalog *plugin.CatalogEntry) {
	ui.Column().Key("plug-detail-perms-"+mf.ID).Style(s.Width(s.Fill), s.Gap(14)).Children(func() {
		if !verified {
			ui.Row().Style(s.Width(s.Fill), s.Padding(11, 14), s.Radius(12), s.Background(pal.WarningBg), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Icon(icons.shield).Style(s.FontSize(15), s.TextColor(pal.Warning), s.NoShrink(true))
				ui.Text(a.t("plugins.permUnsignedWarn")).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
			})
		}

		components.GroupedSection(pal, "plug-det-perm-list-"+mf.ID, a.t("plugins.declaredPerms"), "", func() {
			if len(mf.Permissions) == 0 {
				ui.Box().Style(s.Width(s.Fill), s.Padding(12, 0)).Children(func() {
					ui.Text(a.t("plugins.permNone")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
				})
				return
			}
			for i, pm := range mf.Permissions {
				perm := pm
				highRisk := plugin.IsHighRiskPermission(perm)
				isGranted := len(granted) == 0 || slices.Contains(granted, perm)
				components.InsetSettingRow(pal, i > 0, string(perm), "", func() {
					ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
						if highRisk {
							components.Badge(pal.WarningBg, pal.Warning, "Elevated")
						}
						if granted != nil {
							if isGranted {
								components.Badge(pal.SuccessBg, pal.Success, a.t("plugins.verified"))
							} else {
								components.Badge(pal.SurfaceHover, pal.TextMuted, "Denied")
							}
						}
					})
				})
			}
		})

		if digest != "" {
			components.GroupedSection(pal, "plug-det-digest-"+mf.ID, a.t("plugins.fieldDigest"), "", func() {
				ui.Box().Style(s.Width(s.Fill), s.Padding(10, 0)).Children(func() {
					ui.Text(digest).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11.5), s.TextColor(pal.TextSecondary))
				})
			})
		}

		if catalog != nil {
			cat := *catalog
			ui.Row().Style(s.Width(s.Fill), s.Justify(s.End)).Children(func() {
				components.PrimaryButton(pal, a.t("plugins.install"), icons.arrowDown).
					Key("plug-det-perm-install-" + cat.Manifest.ID).
					OnClick(func() { a.openPluginPermissionModal(cat) })
			})
		}
	})
}

func (a *App) renderPluginDetailLogsTab(pal components.Palette, pl plugin.InstalledPlugin) {
	pluginID := pl.ID
	entries := a.Plugins.Logs(pluginID, 120)
	components.GroupedSection(pal, "plug-detail-logs-"+pluginID, a.t("plugins.detailTabLogs"), "", func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(10, 0), s.Gap(8)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Justify(s.End)).Children(func() {
				components.GhostButton(pal, a.t("plugins.refresh"), icons.refresh, pal.TextSecondary, false).
					Key("plug-detail-logs-refresh-" + pluginID).
					OnClick(func() { a.markChat() })
			})
			ui.Column().Style(
				s.Width(s.Fill),
				s.Padding(12, 14),
				s.Radius(10),
				s.Background(components.MesoSettingsTokens().NestedCardBg),
				s.Gap(3),
			).Children(func() {
				if len(entries) == 0 {
					emptyKey := "plugins.noLogs"
					if !pl.Enabled {
						emptyKey = "plugins.logsDisabledHint"
					} else if pl.State == plugin.StateSleeping {
						emptyKey = "plugins.logsSleepingHint"
					}
					ui.Text(a.t(emptyKey)).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
					return
				}
				ui.ScrollView().Key("plug-detail-logs-scroll-"+pluginID).Style(s.Width(s.Fill), s.MaxHeight(340)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
						for i, entry := range entries {
							col := pal.TextSecondary
							if entry.Level == "error" {
								col = pal.Danger
							} else if entry.Level == "warn" {
								col = pal.Warning
							}
							line := fmt.Sprintf("[%s] %s: %s", entry.Timestamp.Format("15:04:05"), entry.Level, entry.Message)
							ui.Text(line).Key(fmt.Sprintf("pdetlog-%s-%d", pluginID, i)).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(col))
						}
					})
				})
			})
		})
	})
}

func renderDetailKVRow(pal components.Palette, label, value string, mono bool) {
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
		ui.Text(label).Style(s.FontSize(12), s.TextColor(pal.TextMuted), s.NoShrink(true))
		attrs := []s.Attr{
			s.FontSize(12),
			s.TextColor(pal.Text),
			s.SingleLine(true),
			s.MinWidth(0),
		}
		if mono {
			attrs = append(attrs, s.Font(pal.EffectiveMonoFont()), s.FontSize(11.5))
		}
		ui.Text(value).Style(attrs...)
	})
}

func pluginStateColors(pal components.Palette, st plugin.PluginState) (bg, fg s.Color) {
	switch st {
	case plugin.StateRunning:
		return pal.SuccessBg, pal.Success
	case plugin.StateError, plugin.StateCrashloop:
		return pal.DangerBg, pal.Danger
	case plugin.StateSleeping, plugin.StateStarting:
		return pal.WarningBg, pal.Warning
	default:
		return pal.SurfaceHover, pal.TextMuted
	}
}

func (a *App) pluginStateLabel(st plugin.PluginState) string {
	switch st {
	case plugin.StateRunning:
		return a.t("plugins.stateRunning")
	case plugin.StateSleeping:
		return a.t("plugins.stateSleeping")
	case plugin.StateStarting:
		return a.t("plugins.stateStarting")
	case plugin.StateDisabled:
		return a.t("plugins.stateDisabled")
	case plugin.StateDraining:
		return a.t("plugins.stateDraining")
	case plugin.StateCrashloop:
		return a.t("plugins.stateCrashloop")
	case plugin.StateError:
		return a.t("plugins.stateError")
	default:
		return string(st)
	}
}
