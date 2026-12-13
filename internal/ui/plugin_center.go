package mycodeui

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"mycode/internal/components"
	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/pluginhost"
	uisdui "mycode/internal/ui/sdui"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type pluginCenterState struct {
	expandedConfig map[string]bool
	expandedLogs   map[string]bool
	configDrafts   map[string]map[string]*ui.Signal[string]
	configBools    map[string]map[string]*ui.Signal[bool]

	// Immutable security review & confirmation modals (ProtectedSurfaceIDs).
	permModalOpen *ui.Signal[bool]
	permEntry     *plugin.CatalogEntry
	permGranted   map[plugin.Permission]bool
	permIsUpgrade bool

	uninstallOpen    *ui.Signal[bool]
	uninstallTarget  *plugin.InstalledPlugin
	uninstallPurgeKV *ui.Signal[bool]

	rollbackOpen   *ui.Signal[bool]
	rollbackTarget *plugin.InstalledPlugin
}

func (a *App) ensurePluginCenterState() *pluginCenterState {
	if a.pluginUI.center == nil {
		a.pluginUI.center = &pluginCenterState{
			expandedConfig:   make(map[string]bool),
			expandedLogs:     make(map[string]bool),
			configDrafts:     make(map[string]map[string]*ui.Signal[string]),
			configBools:      make(map[string]map[string]*ui.Signal[bool]),
			permModalOpen:    ui.NewSignal(false),
			permGranted:      make(map[plugin.Permission]bool),
			uninstallOpen:    ui.NewSignal(false),
			uninstallPurgeKV: ui.NewSignal(false),
			rollbackOpen:     ui.NewSignal(false),
		}
	}
	return a.pluginUI.center
}

func pluginSettingsTabKey(pluginID, tabID string) string {
	return "plugin:" + pluginID + ":" + tabID
}

func (a *App) pluginSettingsTabs() []sdui.SettingsTabDeclaration {
	if a.Plugins == nil || a.Plugins.SafeMode() {
		return nil
	}
	b := a.pluginBundle()
	if b == nil || len(b.Settings) == 0 {
		return nil
	}
	return b.Settings
}

func (a *App) findSettingsTabByKey(key string) *sdui.SettingsTabDeclaration {
	for _, tab := range a.pluginSettingsTabs() {
		if pluginSettingsTabKey(tab.PluginID, tab.ID) == key {
			cp := tab
			return &cp
		}
	}
	return nil
}

func (a *App) renderPluginSettingsNavItems(pal components.Palette) {
	tabs := a.pluginSettingsTabs()
	if len(tabs) == 0 {
		return
	}
	ui.Box().Style(s.Width(s.Fill), s.Padding(6, 4)).Children(func() {
		components.Divider(pal)
	})
	for _, item := range tabs {
		tab := item
		tkey := pluginSettingsTabKey(tab.PluginID, tab.ID)
		label := tab.Title.Resolve(a.lang(), tab.ID)
		components.NavItem(pal, "settings-plugin-tab-"+tkey, icons.sparkles, label, func() bool {
			return a.sig.settingsSearch.Get() == "" && a.pluginUI.activeSettingsKey == tkey
		}).OnClick(func() {
			a.pluginUI.activeSettingsKey = tkey
			a.SettingsSearch = ""
			a.LangPicker.Open = false
			a.closeFontPicker()
			a.closeModelPicker()
			a.markSettings()
		})
	}
}

func (a *App) renderPluginSettingsTabBody(pal components.Palette, tab *sdui.SettingsTabDeclaration) {
	if tab == nil || a.Plugins == nil {
		return
	}
	scopeKey := "settings:" + tab.PluginID + ":" + tab.ID
	viewID := "settings:" + tab.ID
	vs := a.ensurePluginViewLoaded(scopeKey, tab.PluginID, viewID, func(ctx context.Context) (*sdui.UIResponse, error) {
		return a.Plugins.RenderSettingsTab(ctx, tab.PluginID, tab.ID)
	})

	ui.Column().Key("sec-plugin-tab-"+tab.PluginID+"-"+tab.ID).Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
			ui.Column().Style(s.Gap(3), s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Text(tab.Title.Resolve(a.lang(), tab.ID)).Style(s.FontSize(15), s.FontWeight(components.WeightMedium), s.LetterSpacing(components.TrackingHeading), s.TextColor(pal.Text))
				ui.Text(tab.PluginID).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextMuted))
			})
			components.IconButton(pal, a.t("diff.refresh"), icons.refresh, false).
				Key("plugin-settings-refresh-" + tab.PluginID + "-" + tab.ID).
				OnClick(func() { a.reloadPluginView(scopeKey) })
		})
		ui.Dynamic(func() {
			_ = a.sig.settingsRev.Get()
			_ = a.sig.locale.Get()
			if vs.Loading.Get() && vs.Root.Get() == nil {
				ui.Row().Style(s.Padding(20, 0), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Spinner().Style(s.FontSize(12), s.TextColor(pal.TextMuted))
					ui.Text(a.t("plugins.loadingView")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
				})
				return
			}
			if root := vs.Root.Get(); root != nil {
				opts := a.buildSDUIRenderOptions(pal, scopeKey, tab.PluginID, viewID, "", vs)
				uisdui.RenderNode(opts, root)
			}
		})
	})
}

// OpenPluginPermissionReview inspects localPath (.mcpkg) and opens the immutable
// security:plugin_permission_review modal before installing or upgrading.
func (a *App) OpenPluginPermissionReview(localPath string) error {
	if a.Plugins == nil {
		return fmt.Errorf("plugin host unavailable")
	}
	entry, err := a.Plugins.InspectArchiveFile(localPath)
	if err != nil {
		a.toast(err.Error())
		return err
	}
	a.openPluginPermissionModal(*entry)
	return nil
}

func (a *App) openPluginPermissionModal(entry plugin.CatalogEntry) {
	st := a.ensurePluginCenterState()
	cp := entry
	st.permEntry = &cp
	st.permIsUpgrade = entry.Installed
	st.permGranted = make(map[plugin.Permission]bool, len(entry.Manifest.Permissions))
	for _, perm := range entry.Manifest.Permissions {
		st.permGranted[perm] = true
	}
	st.permModalOpen.Set(true)
	a.markOverlays()
}

func (a *App) pickPluginArchiveAndReview() {
	if a.pickPluginArchiveFunc != nil {
		p, err := a.pickPluginArchiveFunc()
		if err != nil || strings.TrimSpace(p) == "" {
			return
		}
		_ = a.OpenPluginPermissionReview(p)
		return
	}
	if a.Win == nil {
		return
	}
	go func() {
		selected, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: a.Win,
			Title:  a.t("plugins.installFile"),
			Filters: []mygo.FileFilter{
				{Name: "MyCode Plugin (.mcpkg)", Extensions: []string{"mcpkg"}},
			},
		})
		if err != nil || len(selected) == 0 || strings.TrimSpace(selected[0]) == "" {
			return
		}
		path := selected[0]
		a.runOnUI(func() {
			_ = a.OpenPluginPermissionReview(path)
		})
	}()
}

func (a *App) confirmInstallReviewedPlugin() {
	st := a.ensurePluginCenterState()
	if a.Plugins == nil || st.permEntry == nil {
		st.permModalOpen.Set(false)
		return
	}
	entry := *st.permEntry
	granted := make([]plugin.Permission, 0, len(entry.Manifest.Permissions))
	for _, perm := range entry.Manifest.Permissions {
		if st.permGranted[perm] {
			granted = append(granted, perm)
		}
	}
	isUpgrade := st.permIsUpgrade
	st.permModalOpen.Set(false)
	st.permEntry = nil
	a.markOverlays()

	run := func() (*plugin.InstalledPlugin, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		opts := pluginhost.InstallOptions{
			GrantedPermissions: granted,
			HasGrantedOverride: true,
			Enable:             true,
		}
		if isUpgrade && entry.LocalPath != "" {
			f, err := os.Open(entry.LocalPath)
			if err != nil {
				return nil, err
			}
			defer f.Close()
			return a.Plugins.Upgrade(ctx, entry.Manifest.ID, f, opts)
		}
		if entry.LocalPath != "" {
			return a.Plugins.InstallFromFile(ctx, entry.LocalPath, opts)
		}
		return a.Plugins.InstallFromCatalog(ctx, entry.Manifest.ID, opts)
	}
	onDone := func(inst *plugin.InstalledPlugin, err error) {
		if err != nil {
			a.toast(err.Error())
			a.RefreshPluginUI()
			return
		}
		name := inst.Manifest.Name.Resolve(a.lang(), inst.ID)
		a.toast(a.tf("plugins.installedToast", map[string]any{"name": name, "version": inst.CurrentVersion}))
		a.RefreshPluginUI()
	}

	if a.Win != nil {
		go func() {
			inst, err := run()
			a.runOnUI(func() { onDone(inst, err) })
		}()
		return
	}
	inst, err := run()
	onDone(inst, err)
}

func (a *App) renderSettingsPlugins(pal components.Palette, q string) bool {
	title := a.t("plugins.title")
	subtitle := a.t("plugins.subtitle")
	if !matchesQuery(q, title, subtitle, a.t("plugins.safeModeTitle"), "plugin", "plugins", "mcpkg", "wasm", "sidecar", "hook", "插件", "安全模式") {
		// Also match installed plugin names/IDs when searching.
		if a.Plugins == nil {
			return false
		}
		matchedPlugin := false
		if list, err := a.Plugins.List(context.Background()); err == nil {
			for _, pl := range list {
				if matchesQuery(q, pl.ID, pl.Manifest.Name.Resolve(a.lang(), pl.ID), pl.Manifest.Description.Resolve(a.lang(), ""), string(pl.Manifest.Runtime)) {
					matchedPlugin = true
					break
				}
			}
		}
		if !matchedPlugin {
			if entries, err := a.Plugins.ListCatalog(context.Background()); err == nil {
				for _, cat := range entries {
					if matchesQuery(q, cat.Manifest.ID, cat.Manifest.Name.Resolve(a.lang(), cat.Manifest.ID), cat.Manifest.Description.Resolve(a.lang(), ""), string(cat.Manifest.Runtime)) {
						matchedPlugin = true
						break
					}
				}
			}
		}
		if !matchedPlugin {
			return false
		}
	}

	st := a.ensurePluginCenterState()
	mgr := a.Plugins

	var installed []plugin.InstalledPlugin
	var catalog []plugin.CatalogEntry
	safeMode := false
	if mgr != nil {
		installed, _ = mgr.List(context.Background())
		catalog, _ = mgr.ListCatalog(context.Background())
		safeMode = mgr.SafeMode()
	}

	ui.Column().Key("sec-plugins").Style(s.Width(s.Fill), s.Gap(16)).Children(func() {
		// Header
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12)).Children(func() {
			ui.Column().Style(s.Gap(4), s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Text(title).Style(s.FontSize(15), s.FontWeight(components.WeightMedium), s.LetterSpacing(components.TrackingHeading), s.TextColor(pal.Text))
				ui.Text(subtitle).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
			})
			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				if mgr != nil {
					components.PrimaryButton(pal, a.t("plugins.installFile"), icons.plus).
						Key("plugins-install-file").
						OnClick(func() { a.pickPluginArchiveAndReview() })
					components.GhostButton(pal, a.t("plugins.refresh"), icons.refresh, pal.TextMuted, false).
						Key("plugins-refresh").
						OnClick(func() { a.RefreshPluginUI() })
				}
			})
		})

		// Legacy migrated CLI one-click recovery banner (when applicable)
		a.renderLegacyMigrationBanner(pal)

		// Safe Mode switch & banner
		if mgr != nil {
			safeSig := ui.NewSignal(safeMode)
			components.SettingRow(pal, a.t("plugins.safeModeTitle"), a.t("plugins.safeModeDesc"), func() {
				components.Switch(pal, "plugins-safe-mode-switch", safeSig, a.t("plugins.safeModeTitle"), func(next bool) {
					ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
					err := mgr.SetSafeMode(ctx, next)
					cancel()
					if err != nil {
						a.toast(err.Error())
					}
					a.RefreshPluginUI()
				})
			})
			if safeMode {
				components.Card(pal).Key("plugins-safe-mode-banner").Style(
					s.Background(pal.WarningBg),
					s.BorderColor(pal.Border),
					s.Padding(10, 12),
				).Children(func() {
					ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
						ui.Icon(icons.shield).Style(s.FontSize(14), s.TextColor(pal.Warning), s.NoShrink(true))
						ui.Text(a.t("plugins.safeModeBanner")).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
					})
				})
			}
		}

		// Installed plugins list
		if len(installed) == 0 {
			components.Inset(pal).Key("plugins-empty").Style(s.Padding(20, 16), s.Align(s.Center), s.Gap(4)).Children(func() {
				ui.Text(a.t("plugins.emptyTitle")).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
				ui.Text(a.t("plugins.emptySubtitle")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
			})
		} else {
			ui.Text(a.tf("plugins.installedCount", map[string]any{"count": len(installed)})).
				Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextSecondary))
			for _, item := range installed {
				pl := item
				a.renderInstalledPluginCard(pal, st, pl)
			}
		}

		// Catalog section (local/official .mcpkg archives)
		filteredCatalog := catalog
		if strings.TrimSpace(q) != "" {
			filteredCatalog = make([]plugin.CatalogEntry, 0, len(catalog))
			for _, entry := range catalog {
				if matchesQuery(q, entry.Manifest.ID, entry.Manifest.Name.Resolve(a.lang(), entry.Manifest.ID), entry.Manifest.Description.Resolve(a.lang(), ""), string(entry.Manifest.Runtime)) {
					filteredCatalog = append(filteredCatalog, entry)
				}
			}
			if len(filteredCatalog) == 0 {
				filteredCatalog = catalog
			}
		}
		if len(filteredCatalog) > 0 {
			ui.Column().Key("plugins-catalog").Style(s.Width(s.Fill), s.Gap(8), s.Padding(8, 0, 0, 0)).Children(func() {
				ui.Text(a.t("plugins.catalogTitle")).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextSecondary))
				for _, entry := range filteredCatalog {
					cat := entry
					a.renderCatalogPluginRow(pal, cat)
				}
			})
		}
	})
	return true
}

func (a *App) renderInstalledPluginCard(pal components.Palette, st *pluginCenterState, pl plugin.InstalledPlugin) {
	name := pl.Manifest.Name.Resolve(a.lang(), pl.ID)
	desc := pl.Manifest.Description.Resolve(a.lang(), "")
	enSig := ui.NewSignal(pl.Enabled)

	stateBg, stateFg := pal.SurfaceMuted, pal.TextSecondary
	switch pl.State {
	case plugin.StateRunning:
		stateBg, stateFg = pal.SuccessBg, pal.Success
	case plugin.StateError, plugin.StateCrashloop:
		stateBg, stateFg = pal.DangerBg, pal.Danger
	case plugin.StateSleeping, plugin.StateStarting:
		stateBg, stateFg = pal.WarningBg, pal.Warning
	}

	components.Card(pal).Key("plugin-card-"+pl.ID).Style(s.Padding(12, 14), s.Gap(10)).Children(func() {
		// Top row: Name + badges + Enable switch
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
					ui.Text(name).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
					components.Badge(pal.SurfaceMuted, pal.TextSecondary, "v"+pl.CurrentVersion)
					components.Badge(pal.SurfaceMuted, pal.TextMuted, string(pl.Manifest.Runtime))
					if pl.Verified {
						components.Badge(pal.SuccessBg, pal.Success, a.t("plugins.verified"))
					} else {
						components.Badge(pal.WarningBg, pal.Warning, a.t("plugins.unsigned"))
					}
					components.Badge(stateBg, stateFg, string(pl.State))
				})
				if desc != "" {
					ui.Text(desc).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
				}
				if pl.Metrics.LastError != "" {
					ui.Text(pl.Metrics.LastError).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.Danger))
				}
			})
			components.Switch(pal, "plugin-toggle-"+pl.ID, enSig, name, func(next bool) {
				a.setPluginEnabledFromUI(pl.ID, next)
			})
		})

		// Action buttons row
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.Wrap(true)).Children(func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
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
				if len(pl.Manifest.ConfigSchema) > 0 || len(pl.Manifest.Slots) > 0 || len(pl.Manifest.Patches) > 0 {
					components.GhostButton(pal, a.t("plugins.configure"), icons.sliders, pal.TextSecondary, st.expandedConfig[pl.ID]).
						Key("plugin-cfg-btn-" + pl.ID).
						OnClick(func() {
							st.expandedConfig[pl.ID] = !st.expandedConfig[pl.ID]
							a.markSettings()
						})
				}
				components.GhostButton(pal, a.t("plugins.logs"), icons.terminal, pal.TextSecondary, st.expandedLogs[pl.ID]).
					Key("plugin-logs-btn-" + pl.ID).
					OnClick(func() {
						st.expandedLogs[pl.ID] = !st.expandedLogs[pl.ID]
						a.markSettings()
					})
			})
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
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
			})
		})

		// Expandable Configuration + Slot/Patch fine-grained controls
		if st.expandedConfig[pl.ID] {
			a.renderPluginConfigDrawer(pal, st, pl)
		}

		// Expandable Ring-Buffered Logs viewer
		if st.expandedLogs[pl.ID] {
			a.renderPluginLogsDrawer(pal, pl.ID)
		}
	})
}

func (a *App) renderPluginConfigDrawer(pal components.Palette, st *pluginCenterState, pl plugin.InstalledPlugin) {
	components.Inset(pal).Key("plugin-cfg-drawer-"+pl.ID).Style(s.Padding(12), s.Gap(10)).Children(func() {
		if len(pl.Manifest.ConfigSchema) > 0 {
			if st.configDrafts[pl.ID] == nil {
				st.configDrafts[pl.ID] = make(map[string]*ui.Signal[string])
			}
			if st.configBools[pl.ID] == nil {
				st.configBools[pl.ID] = make(map[string]*ui.Signal[bool])
			}
			for _, field := range pl.Manifest.ConfigSchema {
				f := field
				lbl := f.Label.Resolve(a.lang(), f.Key)
				sub := f.Description.Resolve(a.lang(), "")
				if strings.EqualFold(f.Type, "bool") {
					sig, ok := st.configBools[pl.ID][f.Key]
					if !ok {
						initVal := false
						if v, exists := pl.ConfigPlain[f.Key]; exists {
							if b, ok := v.(bool); ok {
								initVal = b
							}
						} else if b, ok := f.DefaultVal.(bool); ok {
							initVal = b
						}
						sig = ui.NewSignal(initVal)
						st.configBools[pl.ID][f.Key] = sig
					}
					ui.Row().Key("pcfg-b-"+pl.ID+"-"+f.Key).Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
							ui.Text(lbl).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
							if sub != "" {
								ui.Text(sub).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
							}
						})
						components.Switch(pal, "pcfg-sw-"+pl.ID+"-"+f.Key, sig, lbl)
					})
				} else {
					sig, ok := st.configDrafts[pl.ID][f.Key]
					if !ok {
						initVal := ""
						if v, exists := pl.ConfigPlain[f.Key]; exists && v != nil {
							initVal = fmt.Sprint(v)
						} else if f.DefaultVal != nil {
							initVal = fmt.Sprint(f.DefaultVal)
						}
						sig = ui.NewSignal(initVal)
						st.configDrafts[pl.ID][f.Key] = sig
					}
					ui.Column().Key("pcfg-s-"+pl.ID+"-"+f.Key).Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
						ui.Text(lbl).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
						if sub != "" {
							ui.Text(sub).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
						}
						in := components.TextField(pal, "pcfg-in-"+pl.ID+"-"+f.Key, sig, f.Key)
						if f.Secret {
							in.Password(true)
						}
					})
				}
			}
			ui.Row().Style(s.Width(s.Fill), s.Justify(s.End)).Children(func() {
				components.PrimaryButton(pal, a.t("plugins.saveConfig"), icons.check).
					Key("pcfg-save-" + pl.ID).
					OnClick(func() {
						nextCfg := make(map[string]any, len(pl.Manifest.ConfigSchema))
						for _, f := range pl.Manifest.ConfigSchema {
							if strings.EqualFold(f.Type, "bool") {
								if sig := st.configBools[pl.ID][f.Key]; sig != nil {
									nextCfg[f.Key] = sig.Peek()
								}
							} else if sig := st.configDrafts[pl.ID][f.Key]; sig != nil {
								raw := sig.Peek()
								if strings.EqualFold(f.Type, "number") {
									if num, err := strconv.ParseFloat(strings.TrimSpace(raw), 64); err == nil {
										nextCfg[f.Key] = num
									} else {
										nextCfg[f.Key] = raw
									}
								} else {
									nextCfg[f.Key] = raw
								}
							}
						}
						ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
						err := a.Plugins.UpdateConfig(ctx, pl.ID, nextCfg)
						cancel()
						if err != nil {
							a.toast(err.Error())
							return
						}
						a.toast(a.t("plugins.configSaved"))
						a.RefreshPluginUI()
					})
			})
		}

		// Fine-grained Slot & Patch toggles
		if len(pl.Manifest.Slots) > 0 || len(pl.Manifest.Patches) > 0 {
			if len(pl.Manifest.ConfigSchema) > 0 {
				components.Divider(pal)
			}
			ui.Text(a.t("plugins.uiControls")).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextSecondary))
			for _, sl := range pl.Manifest.Slots {
				slot := sl
				on := !slices.Contains(pl.DisabledSlotIDs, slot.SlotID)
				swSig := ui.NewSignal(on)
				ui.Row().Key("pslot-row-"+pl.ID+"-"+string(slot.SlotID)).Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
					ui.Text("slot: "+string(slot.SlotID)).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.Text))
					components.Switch(pal, "pslot-sw-"+pl.ID+"-"+string(slot.SlotID), swSig, string(slot.SlotID), func(next bool) {
						ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
						_ = a.Plugins.ToggleUI(ctx, pl.ID, "slot", string(slot.SlotID), next)
						cancel()
						a.RefreshPluginUI()
					})
				})
			}
			for _, pt := range pl.Manifest.Patches {
				patch := pt
				on := !slices.Contains(pl.DisabledPatchIDs, patch.ID)
				swSig := ui.NewSignal(on)
				ui.Row().Key("ppatch-row-"+pl.ID+"-"+patch.ID).Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
					label := fmt.Sprintf("patch: %s (%s)", patch.ID, patch.Target)
					ui.Text(label).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
					components.Switch(pal, "ppatch-sw-"+pl.ID+"-"+patch.ID, swSig, patch.ID, func(next bool) {
						ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
						_ = a.Plugins.ToggleUI(ctx, pl.ID, "patch", patch.ID, next)
						cancel()
						a.RefreshPluginUI()
					})
				})
			}
		}
	})
}

func (a *App) renderPluginLogsDrawer(pal components.Palette, pluginID string) {
	entries := a.Plugins.Logs(pluginID, 50)
	components.Inset(pal).Key("plugin-logs-drawer-"+pluginID).Style(s.Padding(10), s.Gap(4)).Children(func() {
		if len(entries) == 0 {
			ui.Text(a.t("plugins.noLogs")).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
			return
		}
		ui.ScrollView().Key("plugin-logs-scroll-"+pluginID).Style(s.Width(s.Fill), s.MaxHeight(160)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
				for i, entry := range entries {
					col := pal.TextSecondary
					if entry.Level == "error" {
						col = pal.Danger
					} else if entry.Level == "warn" {
						col = pal.Warning
					}
					line := fmt.Sprintf("[%s] %s: %s", entry.Timestamp.Format("15:04:05"), entry.Level, entry.Message)
					ui.Text(line).Key(fmt.Sprintf("plog-%s-%d", pluginID, i)).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(col))
				}
			})
		})
	})
}

func (a *App) renderCatalogPluginRow(pal components.Palette, cat plugin.CatalogEntry) {
	name := cat.Manifest.Name.Resolve(a.lang(), cat.Manifest.ID)
	desc := cat.Manifest.Description.Resolve(a.lang(), "")
	upToDate := cat.Installed && cat.InstalledVer == cat.Manifest.Version
	btnLabel := a.t("plugins.install")
	if cat.Installed {
		btnLabel = a.t("plugins.upgrade")
	}

	components.Card(pal).Key("plugin-cat-" + cat.Manifest.ID).Style(s.Padding(10, 12)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
					ui.Text(name).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
					components.Badge(pal.SurfaceMuted, pal.TextSecondary, "v"+cat.Manifest.Version)
					components.Badge(pal.SurfaceMuted, pal.TextMuted, string(cat.Manifest.Runtime))
					if cat.Verified {
						components.Badge(pal.SuccessBg, pal.Success, a.t("plugins.verified"))
					} else {
						components.Badge(pal.WarningBg, pal.Warning, a.t("plugins.unsigned"))
					}
				})
				if desc != "" {
					ui.Text(desc).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
				}
			})
			if upToDate {
				components.Badge(pal.SuccessBg, pal.Success, a.t("cli.installed"))
			} else {
				components.SecondaryButton(pal, btnLabel, icons.arrowDown).
					Key("plugin-cat-install-" + cat.Manifest.ID).
					OnClick(func() {
						a.openPluginPermissionModal(cat)
					})
			}
		})
	})
}

// renderPluginModals mounts the three immutable ProtectedSurfaceIDs host dialogs:
// - security:plugin_permission_review
// - security:plugin_uninstall_confirm
// - security:plugin_rollback_confirm
func (a *App) renderPluginModals(pal components.Palette) {
	st := a.ensurePluginCenterState()

	// 1. Permission Review Modal (security:plugin_permission_review)
	components.Modal(pal, st.permModalOpen, 480, a.t("plugins.permReviewTitle"), func() {
		ui.Dynamic(func() {
			a.sig.overlayRev.Get()
			if st.permEntry == nil {
				return
			}
			entry := *st.permEntry
			name := entry.Manifest.Name.Resolve(a.lang(), entry.Manifest.ID)
			ui.Column().Key("security:plugin_permission_review").Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
				ui.Text(a.tf("plugins.permReviewDesc", map[string]any{"name": name, "version": entry.Manifest.Version})).
					Style(s.FontSize(13), s.TextColor(pal.TextSecondary))

				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					components.Badge(pal.SurfaceMuted, pal.TextMuted, string(entry.Manifest.Runtime))
					if entry.Verified {
						components.Badge(pal.SuccessBg, pal.Success, a.t("plugins.verified"))
					} else {
						components.Badge(pal.WarningBg, pal.Warning, a.t("plugins.unsigned"))
					}
				})
				if !entry.Verified {
					components.Inset(pal).Style(s.Background(pal.WarningBg), s.Padding(8, 10)).Children(func() {
						ui.Text(a.t("plugins.permUnsignedWarn")).Style(s.FontSize(12), s.TextColor(pal.Warning))
					})
				}

				components.Inset(pal).Style(s.Padding(10, 12), s.Gap(6)).Children(func() {
					if len(entry.Manifest.Permissions) == 0 {
						ui.Text(a.t("plugins.permNone")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
					} else {
						for _, perm := range entry.Manifest.Permissions {
							pm := perm
							checked := st.permGranted[pm]
							swSig := ui.NewSignal(checked)
							ui.Row().Key("perm-req-"+string(pm)).Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
								ui.Text(string(pm)).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(12), s.TextColor(pal.Text))
								components.Switch(pal, "perm-sw-"+string(pm), swSig, string(pm), func(next bool) {
									st.permGranted[pm] = next
								})
							})
						}
					}
				})

				ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8)).Children(func() {
					components.GhostButton(pal, a.t("rename.cancel"), nil, pal.TextSecondary, false).
						Key("perm-review-cancel").
						OnClick(func() {
							st.permModalOpen.Set(false)
							st.permEntry = nil
							a.markOverlays()
						})
					components.PrimaryButton(pal, a.t("plugins.approveInstall"), icons.check).
						Key("perm-review-approve").
						OnClick(func() {
							a.confirmInstallReviewedPlugin()
						})
				})
			})
		})
	})

	// 2. Uninstall Confirmation Modal (security:plugin_uninstall_confirm)
	components.Modal(pal, st.uninstallOpen, 440, a.t("plugins.uninstallTitle"), func() {
		ui.Dynamic(func() {
			a.sig.overlayRev.Get()
			if st.uninstallTarget == nil {
				return
			}
			pl := *st.uninstallTarget
			name := pl.Manifest.Name.Resolve(a.lang(), pl.ID)
			ui.Column().Key("security:plugin_uninstall_confirm").Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
				ui.Text(a.tf("plugins.uninstallDesc", map[string]any{"name": name})).Style(s.FontSize(13), s.TextColor(pal.TextSecondary))
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
					ui.Text(a.t("plugins.purgeKV")).Style(s.FontSize(12), s.TextColor(pal.Text))
					components.Switch(pal, "plugin-purge-kv-sw", st.uninstallPurgeKV, a.t("plugins.purgeKV"))
				})
				ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8)).Children(func() {
					components.GhostButton(pal, a.t("rename.cancel"), nil, pal.TextSecondary, false).
						Key("plugin-uninstall-cancel").
						OnClick(func() {
							st.uninstallOpen.Set(false)
							st.uninstallTarget = nil
							a.markOverlays()
						})
					components.PrimaryButton(pal, a.t("plugins.uninstall"), icons.trash).
						Key("plugin-uninstall-confirm").
						OnClick(func() {
							purge := st.uninstallPurgeKV.Peek()
							st.uninstallOpen.Set(false)
							st.uninstallTarget = nil
							ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
							err := a.Plugins.Uninstall(ctx, pl.ID, purge)
							cancel()
							if err != nil {
								a.toast(err.Error())
							} else {
								a.toast(a.tf("plugins.uninstalledToast", map[string]any{"name": name}))
							}
							a.RefreshPluginUI()
						})
				})
			})
		})
	})

	// 3. Rollback Confirmation Modal (security:plugin_rollback_confirm)
	components.Modal(pal, st.rollbackOpen, 440, a.t("plugins.rollbackTitle"), func() {
		ui.Dynamic(func() {
			a.sig.overlayRev.Get()
			if st.rollbackTarget == nil {
				return
			}
			pl := *st.rollbackTarget
			name := pl.Manifest.Name.Resolve(a.lang(), pl.ID)
			ui.Column().Key("security:plugin_rollback_confirm").Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
				ui.Text(a.tf("plugins.rollbackDesc", map[string]any{
					"name":     name,
					"current":  pl.CurrentVersion,
					"previous": pl.PreviousVersion,
				})).Style(s.FontSize(13), s.TextColor(pal.TextSecondary))
				ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8)).Children(func() {
					components.GhostButton(pal, a.t("rename.cancel"), nil, pal.TextSecondary, false).
						Key("plugin-rollback-cancel").
						OnClick(func() {
							st.rollbackOpen.Set(false)
							st.rollbackTarget = nil
							a.markOverlays()
						})
					components.PrimaryButton(pal, a.t("plugins.rollback"), icons.refresh).
						Key("plugin-rollback-confirm").
						OnClick(func() {
							st.rollbackOpen.Set(false)
							st.rollbackTarget = nil
							ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
							rolled, err := a.Plugins.Rollback(ctx, pl.ID)
							cancel()
							if err != nil {
								a.toast(err.Error())
							} else {
								a.toast(a.tf("plugins.rolledBackToast", map[string]any{"name": name, "version": rolled.CurrentVersion}))
							}
							a.RefreshPluginUI()
						})
				})
			})
		})
	})
}
