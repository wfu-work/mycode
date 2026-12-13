package mycodeui

import (
	"context"
	"fmt"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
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
	viewTabSig         *ui.Signal[int]    // 0 = Installed, 1 = Catalog, 2 = Slots & Security
	viewModeSig        *ui.Signal[int]    // 0 = Card grid, 1 = List rows
	categorySig        *ui.Signal[int]    // 0 = All, 1 = Agents, 2 = Workspace, 3 = Security, 4 = UI
	searchSig          *ui.Signal[string] // Live search filter for Installed & Catalog
	detailModeSig      *ui.Signal[string] // "" = list/grid, "installed:<id>", "catalog:<id>"
	detailTabSig       *ui.Signal[int]    // Sub-tab inside dedicated Plugin Detail page
	detailCatalogEntry *plugin.CatalogEntry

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
			viewTabSig:       ui.NewSignal(0),
			viewModeSig:      ui.NewSignal(0),
			categorySig:      ui.NewSignal(0),
			searchSig:        ui.NewSignal(""),
			detailModeSig:    ui.NewSignal(""),
			detailTabSig:     ui.NewSignal(0),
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

// OpenPluginCenter switches the right workspace area to the dedicated full-page
// Meso Plugin Center (with no top chat tab strip).
func (a *App) OpenPluginCenter() {
	st := a.ensurePluginCenterState()
	a.ShowOnboarding = false
	a.ShowSettings = false
	a.ShowPluginCenter = true
	st.detailModeSig.Set("")
	st.detailCatalogEntry = nil
	if a.Plugins != nil && !a.pluginUI.snapshotLoaded {
		a.RefreshPluginUI()
	}
	a.markScreen()
	a.markSidebar()
	a.markChat()
}

// OpenPluginCenterWithSearch opens the Plugin Center directly on the Catalog
// view pre-filtered by q.
func (a *App) OpenPluginCenterWithSearch(q string) {
	st := a.ensurePluginCenterState()
	st.searchSig.Set(strings.TrimSpace(q))
	if strings.TrimSpace(q) != "" {
		st.viewTabSig.Set(1)
	}
	a.OpenPluginCenter()
}

// ClosePluginCenter returns from the dedicated Plugin Center page to the chat workspace.
func (a *App) ClosePluginCenter() {
	a.ShowPluginCenter = false
	a.markScreen()
	a.markSidebar()
	a.markChat()
}

func (a *App) isPluginCenterActive() bool {
	return !a.ShowSettings && !a.ShowOnboarding && a.ShowPluginCenter
}

func (a *App) installedPluginCount() int {
	return len(a.cachedInstalledPlugins())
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
	ui.Column().Key("set-grp-extensions").Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
		ui.Text(a.t("settings.group.extensions")).Style(
			s.FontSize(11),
			s.FontWeight(components.WeightMedium),
			s.TextColor(pal.TextMuted),
			s.Padding(0, 10, 3, 10),
			s.SingleLine(true),
		)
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
	})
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

// Adaptive semantic icon tile palettes (cached once via style.LightDark so
// every card tile repaints cleanly between Light and Dark mode without remounts).
type pluginTilePalette struct {
	blueBg, blueFg       s.Color
	indigoBg, indigoFg   s.Color
	violetBg, violetFg   s.Color
	emeraldBg, emeraldFg s.Color
	cyanBg, cyanFg       s.Color
	amberBg, amberFg     s.Color
	roseBg, roseFg       s.Color
}

var (
	pluginTilesOnce sync.Once
	pluginTilesVal  pluginTilePalette
)

func mesoPluginTilePalette() pluginTilePalette {
	pluginTilesOnce.Do(func() {
		pluginTilesVal = pluginTilePalette{
			blueBg:    s.LightDark(s.RGBA(0, 122, 255, 0.11), s.RGBA(96, 165, 250, 0.17)),
			blueFg:    s.LightDark(s.Hex("#0066CC"), s.Hex("#60A5FA")),
			indigoBg:  s.LightDark(s.RGBA(99, 102, 241, 0.12), s.RGBA(129, 140, 248, 0.18)),
			indigoFg:  s.LightDark(s.Hex("#4F46E5"), s.Hex("#818CF8")),
			violetBg:  s.LightDark(s.RGBA(147, 51, 234, 0.12), s.RGBA(192, 132, 252, 0.17)),
			violetFg:  s.LightDark(s.Hex("#7E22CE"), s.Hex("#C084FC")),
			emeraldBg: s.LightDark(s.RGBA(16, 185, 129, 0.12), s.RGBA(52, 211, 153, 0.17)),
			emeraldFg: s.LightDark(s.Hex("#059669"), s.Hex("#34D399")),
			cyanBg:    s.LightDark(s.RGBA(6, 182, 212, 0.12), s.RGBA(56, 189, 248, 0.17)),
			cyanFg:    s.LightDark(s.Hex("#0284C7"), s.Hex("#38BDF8")),
			amberBg:   s.LightDark(s.RGBA(217, 119, 6, 0.12), s.RGBA(251, 191, 36, 0.17)),
			amberFg:   s.LightDark(s.Hex("#B45309"), s.Hex("#FBBF24")),
			roseBg:    s.LightDark(s.RGBA(225, 29, 72, 0.12), s.RGBA(251, 113, 133, 0.17)),
			roseFg:    s.LightDark(s.Hex("#BE123C"), s.Hex("#FB7185")),
		}
	})
	return pluginTilesVal
}

func pluginVisualStyle(pluginID string, rt plugin.RuntimeKind) (*ui.SVG, s.Color, s.Color) {
	tp := mesoPluginTilePalette()
	id := strings.ToLower(pluginID)
	switch {
	case strings.Contains(id, "file-explorer") || strings.Contains(id, "files"):
		return icons.folderTree, tp.cyanBg, tp.cyanFg
	case strings.Contains(id, "agent-") || rt == plugin.RuntimeACPSpec:
		return icons.terminal, tp.indigoBg, tp.indigoFg
	case strings.Contains(id, "guard") || strings.Contains(id, "security") || rt == plugin.RuntimeWasm:
		return icons.shield, tp.emeraldBg, tp.emeraldFg
	case strings.Contains(id, "quota") || strings.Contains(id, "usage"):
		return icons.gauge, tp.cyanBg, tp.cyanFg
	case strings.Contains(id, "prompt"):
		return icons.sparkles, tp.violetBg, tp.violetFg
	case strings.Contains(id, "notify") || strings.Contains(id, "bot"):
		return icons.bell, tp.roseBg, tp.roseFg
	case strings.Contains(id, "mcp"):
		return icons.globe, tp.violetBg, tp.violetFg
	case strings.Contains(id, "linear") || strings.Contains(id, "tracker") || strings.Contains(id, "issue"):
		return icons.listChecks, tp.blueBg, tp.blueFg
	case strings.Contains(id, "insight") || strings.Contains(id, "brain"):
		return icons.brain, tp.emeraldBg, tp.emeraldFg
	case strings.Contains(id, "customize") || strings.Contains(id, "brand") || rt == plugin.RuntimeUIPatch:
		return icons.paletteIcon, tp.amberBg, tp.amberFg
	default:
		return icons.plugin, tp.blueBg, tp.blueFg
	}
}

func classifyPluginCategory(mf plugin.Manifest) (code, labelKey string) {
	if mf.Runtime == plugin.RuntimeACPSpec || mf.Agent != nil || slices.Contains(mf.Permissions, plugin.PermAgentProvider) {
		return "agent", "plugins.catAgents"
	}
	if mf.Runtime == plugin.RuntimeWasm || slices.Contains(mf.Permissions, plugin.PermWorkspaceHook) {
		return "security", "plugins.catSecurity"
	}
	if mf.Runtime == plugin.RuntimeUIPatch || slices.Contains(mf.Permissions, plugin.PermUITheme) {
		return "ui", "plugins.catUI"
	}
	return "workspace", "plugins.catWorkspace"
}

func pluginRuntimeLabel(rt plugin.RuntimeKind) string {
	switch rt {
	case plugin.RuntimeSidecar:
		return "Sidecar"
	case plugin.RuntimeWasm:
		return "Wasm"
	case plugin.RuntimeACPSpec:
		return "ACP Agent"
	case plugin.RuntimeUIPatch:
		return "UI Patch"
	case plugin.RuntimeInProcess:
		return "In-Process"
	default:
		return string(rt)
	}
}

func formatPluginBytes(b int64) string {
	switch {
	case b >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(b)/(1<<30))
	case b >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(b)/(1<<20))
	case b >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(b)/(1<<10))
	default:
		return fmt.Sprintf("%d B", b)
	}
}

// renderPluginCenterPage renders MyCode's standalone full-height Meso Plugin
// Center (or its dedicated Plugin Detail view) with zero top chat tab bar.
func (a *App) renderPluginCenterPage(pal components.Palette) {
	st := a.ensurePluginCenterState()

	ui.Column().Key("plugin-center-page").Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(pal.Background),
	).Children(func() {
		ui.Dynamic(func() {
			mode := st.detailModeSig.Get()
			if mode != "" {
				_ = a.sig.chatRev.Get()
				_ = a.sig.settingsRev.Get()
				_ = a.sig.locale.Get()
				a.renderPluginDetailPage(pal, st, mode)
				return
			}
			a.renderPluginCenterDirectory(pal, st)
		})
	})
}

func (a *App) renderPluginCenterDirectory(pal components.Palette, st *pluginCenterState) {
	c := ui.Current()
	bar := c.TitleBar()
	tok := components.MesoSettingsTokens()
	tp := mesoPluginTilePalette()

	ui.Column().Key("plugin-center-directory").Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.Background)).Children(func() {
		// Clean borderless draggable chrome strip (zero chat tab bar).
		ui.Row().DragWindow().Style(
			s.Width(s.Fill),
			s.Height(func() s.Length { return s.Px(max(float32(28), bar.Get().Height-6)) }),
			s.Padding(func() s.Edges {
				padL := float32(16)
				if a.sig.sidebarHidden.Get() {
					if l := bar.Get().Left; l > 0 {
						padL = l + 10
					}
				}
				return s.Pad(0, 16, 0, padL)
			}),
			s.Align(s.Center),
			s.NoShrink(true),
		).Children(func() {
			ui.Show(func() bool { return a.sig.sidebarHidden.Get() }, func() {
				expBtn := ui.ButtonBase().Key("plug-center-expand-sb").Label(a.t("tab.toggleSidebarLabel")).Style(
					s.Width(26),
					s.Height(26),
					s.Radius(6),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Cursor(s.CursorPointer),
					s.NoShrink(true),
					s.Hover(s.Background(pal.SurfaceHover)),
					components.HoverTransition,
				).OnClick(func() {
					a.SidebarHidden = false
					a.markScreen()
				})
				expBtn.Children(func() {
					ui.Icon(icons.panelLeft).Style(s.FontSize(15), s.TextColor(pal.IconMuted))
				})
			})
		})

		ui.ScrollView().Key("plugin-center-scroll").Scrollbars(false).Style(
			s.Grow(1),
			s.Width(s.Fill),
			s.Background(pal.Background),
			s.Padding(4, 28, 36, 28),
		).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
				ui.Column().Key("sec-plugins").Style(s.Width(s.Fill), s.MaxWidth(1040), s.Gap(16)).Children(func() {
					// 1. Hero Page Header + Legacy Migration Banner + 4-Card Meso KPI Strip
					ui.Dynamic(func() {
						_ = a.sig.chatRev.Get()
						_ = a.sig.settingsRev.Get()
						_ = a.sig.locale.Get()

						mgr := a.Plugins
						installed := a.cachedInstalledPlugins()
						catalog := a.cachedCatalogPlugins()
						safeMode := a.cachedPluginSafeMode()
						runningCount := 0
						for _, p := range installed {
							if p.Enabled && p.State == plugin.StateRunning {
								runningCount++
							}
						}
						bundle := a.pluginBundle()
						activeSlots, totalSlots := 0, 0
						activePatches, totalPatches := 0, 0
						var manifestRev int64
						if bundle != nil {
							manifestRev = bundle.Revision
							totalSlots = len(bundle.Slots)
							for _, sc := range bundle.Slots {
								if sc.Enabled {
									activeSlots++
								}
							}
							totalPatches = len(bundle.Patches)
							for _, pt := range bundle.Patches {
								if pt.Enabled {
									activePatches++
								}
							}
						}

						ui.Column().Style(s.Width(s.Fill), s.Gap(14)).Children(func() {
							// Page Header Row
							ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12), s.Wrap(true)).Children(func() {
								ui.Column().Style(s.Grow(1), s.MinWidth(240), s.Gap(3)).Children(func() {
									ui.Text(a.t("plugins.centerHeaderTitle")).Style(
										s.FontSize(18),
										s.FontWeight(components.WeightSemibold),
										s.LetterSpacing(components.TrackingHeading),
										s.TextColor(pal.Text),
									)
									ui.Text(a.t("plugins.subtitle")).Style(
										s.FontSize(12),
										s.TextColor(pal.TextMuted),
									)
								})
								ui.Row().Style(s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
									if safeMode {
										components.Badge(pal.WarningBg, pal.Warning, a.t("plugins.safeModeTitle"))
									}
									if mgr != nil {
										components.GhostButton(pal, a.t("plugins.refresh"), icons.refresh, pal.TextSecondary, false).
											Key("plugins-refresh").
											OnClick(func() { a.RefreshPluginUI() })
										components.PrimaryButton(pal, a.t("plugins.installFile"), icons.plus).
											Key("plugins-install-file").
											OnClick(func() { a.pickPluginArchiveAndReview() })
									}
								})
							})

							// Legacy migrated CLI one-click recovery banner (when applicable)
							a.renderLegacyMigrationBanner(pal)

							// 4-Card Meso Overview KPI Strip (100% live counts)
							runPillBg, runPillFg := pal.SurfaceHover, pal.TextMuted
							if runningCount > 0 {
								runPillBg, runPillFg = pal.SuccessBg, pal.Success
							}
							a.renderPluginCenterKPIStrip(pal, []pluginKPICard{
								{
									key:      "plug-kpi-inst",
									icon:     icons.plugin,
									iconBg:   tp.blueBg,
									iconFg:   tp.blueFg,
									label:    a.t("plugins.kpiInstalled"),
									value:    fmt.Sprintf("%d", len(installed)),
									subtitle: a.tf("plugins.kpiRunningSub", map[string]any{"count": runningCount}),
									pill:     a.t("plugins.kpiLivePill"),
									pillBg:   runPillBg,
									pillFg:   runPillFg,
								},
								{
									key:      "plug-kpi-mkt",
									icon:     icons.sparkles,
									iconBg:   tp.indigoBg,
									iconFg:   tp.indigoFg,
									label:    a.t("plugins.kpiCatalog"),
									value:    fmt.Sprintf("%d", len(catalog)),
									subtitle: a.t("plugins.kpiCatalogSub"),
									pill:     ".mcpkg",
									pillBg:   tp.blueBg,
									pillFg:   tp.blueFg,
								},
								{
									key:      "plug-kpi-slots",
									icon:     icons.panelRight,
									iconBg:   tp.emeraldBg,
									iconFg:   tp.emeraldFg,
									label:    a.t("plugins.kpiSlots"),
									value:    fmt.Sprintf("%d / %d", activeSlots, totalSlots),
									subtitle: a.t("plugins.kpiSlotsSub"),
									pill:     "Slots",
									pillBg:   pal.SuccessBg,
									pillFg:   pal.Success,
								},
								{
									key:      "plug-kpi-patches",
									icon:     icons.paletteIcon,
									iconBg:   tp.amberBg,
									iconFg:   tp.amberFg,
									label:    a.t("plugins.kpiPatches"),
									value:    fmt.Sprintf("%d / %d", activePatches, totalPatches),
									subtitle: a.tf("plugins.kpiManifestRev", map[string]any{"rev": manifestRev}),
									pill:     "UIPatch",
									pillBg:   pal.WarningBg,
									pillFg:   pal.Warning,
								},
							})
						})
					})

					// 2. View Switcher Segmented Tabs + Immersive Search + Card/List Mode Switcher
					// Keep TextInputBase outside searchSig's Dynamic so typing preserves focus & IME.
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12), s.Wrap(true)).Children(func() {
						ui.Dynamic(func() {
							_ = a.sig.chatRev.Get()
							_ = a.sig.settingsRev.Get()
							_ = a.sig.locale.Get()
							instCount := len(a.cachedInstalledPlugins())
							catCount := len(a.cachedCatalogPlugins())
							components.Segmented(pal, st.viewTabSig, false,
								a.tf("plugins.tabInstalled", map[string]any{"count": instCount}),
								a.tf("plugins.tabCatalog", map[string]any{"count": catCount}),
								a.t("plugins.tabSecurity"),
							)
						})

						ui.Row().Style(s.Align(s.Center), s.Gap(8), s.NoShrink(true)).Children(func() {
							ui.Row().Group().Style(
								s.Width(220),
								s.Height(32),
								s.Padding(0, 10),
								s.Gap(6),
								s.Radius(8),
								s.Background(tok.SearchBg),
								s.Align(s.Center),
								s.Hover(s.Background(pal.SurfaceActive)),
								s.FocusWithin(s.Background(pal.SurfaceActive)),
								components.HoverTransition,
							).Children(func() {
								ui.Icon(icons.search).Style(s.FontSize(13.5), s.TextColor(pal.IconMuted), s.GroupFocusWithin(s.TextColor(pal.TextSecondary)), s.NoShrink(true))
								ui.TextInputBase(st.searchSig).
									Placeholder(a.t("plugins.searchPlaceholder")).
									Key("plugin-center-search").
									Style(s.PlaceholderColor(pal.TextMuted), s.FontSize(12), s.TextColor(pal.Text), s.Grow(1), s.MinWidth(0))
								ui.Show(func() bool { return st.searchSig.Get() != "" }, func() {
									clearBtn := ui.ButtonBase().Key("plugin-center-search-clear").Label(a.t("plugins.clearSearch")).Style(
										s.Width(16),
										s.Height(16),
										s.Radius(components.RadiusPill),
										s.Align(s.Center),
										s.Justify(s.Center),
										s.Background(pal.SurfaceActive),
										s.Cursor(s.CursorPointer),
										s.NoShrink(true),
										components.PressScale(0.9),
										components.HoverTransition,
									).OnClick(func() {
										st.searchSig.Set("")
									})
									clearBtn.Children(func() {
										ui.Text("×").Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted), s.SingleLine(true))
									})
								})
							})

							// Card / List layout switcher (shown on Installed & Catalog views)
							ui.Show(func() bool { return st.viewTabSig.Get() != 2 }, func() {
								a.renderPluginViewModeToggle(pal, st)
							})
						})
					})

					// 3. Active View Tab Body
					ui.Dynamic(func() {
						_ = a.sig.chatRev.Get()
						_ = a.sig.settingsRev.Get()
						_ = a.sig.locale.Get()
						viewTab := st.viewTabSig.Get()
						viewMode := st.viewModeSig.Get()
						catIdx := st.categorySig.Get()
						q := strings.ToLower(strings.TrimSpace(st.searchSig.Get()))

						installed := a.cachedInstalledPlugins()
						catalog := a.cachedCatalogPlugins()
						safeMode := a.cachedPluginSafeMode()

						switch viewTab {
						case 1:
							a.renderPluginCenterCatalogTab(pal, st, installed, catalog, catIdx, viewMode, q)
						case 2:
							a.renderPluginCenterSecurityTab(pal, safeMode)
						default:
							a.renderPluginCenterInstalledTab(pal, st, installed, len(catalog), safeMode, viewMode, q)
						}
					})
				})
			})
		})
	})
}

func (a *App) renderPluginViewModeToggle(pal components.Palette, st *pluginCenterState) {
	tok := components.MesoSettingsTokens()
	ui.Row().Key("plug-view-mode-toggle").Style(
		s.Height(32),
		s.Padding(3),
		s.Gap(2),
		s.Radius(8),
		s.Background(tok.SearchBg),
		s.Align(s.Center),
		s.NoShrink(true),
	).Children(func() {
		modes := []struct {
			id       int
			key      string
			labelKey string
			icon     *ui.SVG
		}{
			{0, "plug-view-card", "plugins.viewCard", icons.layoutGrid},
			{1, "plug-view-list", "plugins.viewList", icons.listView},
		}
		for _, m := range modes {
			mode := m
			lbl := a.t(mode.labelKey)
			btn := ui.ButtonBase().Key(mode.key).Label(lbl).Tooltip(lbl).Style(
				s.Width(28),
				s.Height(26),
				s.Radius(6),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.Cursor(s.CursorPointer),
				s.Background(func() s.Color {
					if st.viewModeSig.Get() == mode.id {
						return tok.NestedCardBg
					}
					return s.Transparent
				}),
				s.Hover(s.Background(pal.SurfaceHover)),
				components.PressScale(0.95),
				components.HoverTransition,
			).OnClick(func() {
				st.viewModeSig.Set(mode.id)
			})
			btn.Children(func() {
				ui.Icon(mode.icon).Style(
					s.FontSize(14),
					s.TextColor(func() s.Color {
						if st.viewModeSig.Get() == mode.id {
							return pal.Text
						}
						return pal.IconMuted
					}),
				)
			})
		}
	})
}

func (a *App) renderPluginDetailsLink(pal components.Palette, key, label string, onClick func()) {
	btn := ui.ButtonBase().Key(key).Label(label).Style(
		s.Height(26),
		s.Padding(0, 7),
		s.Radius(6),
		s.Gap(3),
		s.Align(s.Center),
		s.Cursor(s.CursorPointer),
		s.NoShrink(true),
		s.Hover(s.Background(pal.SurfaceHover)),
		components.PressScale(0.97),
		components.HoverTransition,
	).OnClick(onClick)
	btn.Children(func() {
		ui.Text(a.t("plugins.details")).Style(
			s.FontSize(11.5),
			s.FontWeight(components.WeightMedium),
			s.TextColor(pal.Link),
			s.SingleLine(true),
		)
		ui.Icon(icons.chevronR).Style(s.FontSize(10), s.TextColor(pal.Link))
	})
}

type pluginKPICard struct {
	key      string
	icon     *ui.SVG
	iconBg   s.Color
	iconFg   s.Color
	label    string
	value    string
	subtitle string
	pill     string
	pillBg   s.Color
	pillFg   s.Color
}

func (a *App) renderPluginCenterKPIStrip(pal components.Palette, items []pluginKPICard) {
	ui.Row().Key("plug-kpi-strip").Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Stretch)).Children(func() {
		for _, it := range items {
			card := it
			ui.Column().Key(card.key).Style(
				s.Grow(1),
				s.MinWidth(0),
				s.Padding(12, 14),
				s.Radius(13),
				s.Background(components.SettingsGroupBg(pal)),
				s.Gap(6),
			).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(6)).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(7), s.Grow(1), s.MinWidth(0)).Children(func() {
						components.AppIconTile(card.icon, card.iconBg, card.iconFg, 24)
						ui.Text(card.label).Style(
							s.FontSize(11.5),
							s.FontWeight(components.WeightMedium),
							s.TextColor(pal.TextMuted),
							s.SingleLine(true),
							s.MinWidth(0),
						)
					})
					if card.pill != "" {
						components.Badge(card.pillBg, card.pillFg, card.pill)
					}
				})
				ui.Text(card.value).Style(
					s.FontSize(20),
					s.FontWeight(components.WeightSemibold),
					s.FontFeatures(components.TabularNums),
					s.TextColor(pal.Text),
					s.SingleLine(true),
				)
				ui.Text(card.subtitle).Style(
					s.FontSize(11),
					s.TextColor(pal.TextMuted),
					s.SingleLine(true),
					s.MinWidth(0),
				)
			})
		}
	})
}

func (a *App) renderPluginCenterInstalledTab(pal components.Palette, st *pluginCenterState, installed []plugin.InstalledPlugin, catalogCount int, safeMode bool, viewMode int, q string) {
	tp := mesoPluginTilePalette()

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

		filtered := make([]plugin.InstalledPlugin, 0, len(installed))
		for _, pl := range installed {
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
				s.Background(components.SettingsGroupBg(pal)),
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
							components.SecondaryButton(pal, a.t("plugins.installFile"), icons.plus).
								Key("plugins-empty-install").
								OnClick(func() { a.pickPluginArchiveAndReview() })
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
				s.Background(components.SettingsGroupBg(pal)),
			).Children(func() {
				for i, item := range filtered {
					pl := item
					if i > 0 {
						ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(pal.BorderSubtle), s.NoShrink(true))
					}
					a.renderInstalledPluginListRow(pal, st, pl)
				}
			})
			return
		}

		// Card Grid View Mode (balanced 2-column Meso rows; expanded drawers span full width)
		var pairBuf []plugin.InstalledPlugin
		flushPair := func(rowIdx int) {
			if len(pairBuf) == 0 {
				return
			}
			items := append([]plugin.InstalledPlugin(nil), pairBuf...)
			pairBuf = pairBuf[:0]
			ui.Row().Key(fmt.Sprintf("plug-inst-row-%d", rowIdx)).Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Stretch)).Children(func() {
				for _, it := range items {
					pl := it
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
						a.renderInstalledPluginCard(pal, st, pl)
					})
				}
				if len(items) == 1 {
					ui.Box().Style(s.Grow(1), s.MinWidth(0))
				}
			})
		}

		rowIdx := 0
		for _, pl := range filtered {
			expanded := st.expandedConfig[pl.ID] || st.expandedLogs[pl.ID]
			if expanded {
				flushPair(rowIdx)
				rowIdx++
				a.renderInstalledPluginCard(pal, st, pl)
				continue
			}
			pairBuf = append(pairBuf, pl)
			if len(pairBuf) == 2 {
				flushPair(rowIdx)
				rowIdx++
			}
		}
		flushPair(rowIdx)
	})
}

func (a *App) renderInstalledPluginListRow(pal components.Palette, st *pluginCenterState, pl plugin.InstalledPlugin) {
	name := pl.Manifest.Name.Resolve(a.lang(), pl.ID)
	desc := pl.Manifest.Description.Resolve(a.lang(), "")
	icon, iconBg, iconFg := pluginVisualStyle(pl.ID, pl.Manifest.Runtime)
	stateBg, stateFg := pluginStateColors(pal, pl.State)
	enSig := ui.NewSignal(pl.Enabled)

	ui.Column().Key("plugin-list-row-"+pl.ID).Style(s.Width(s.Fill), s.Padding(11, 0), s.Gap(8)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(11), s.Grow(1), s.MinWidth(0)).Children(func() {
				components.AppIconTile(icon, iconBg, iconFg, 34)
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
						ui.Text(name).Style(s.FontSize(13.5), s.FontWeight(components.WeightSemibold), s.TextColor(pal.Text), s.SingleLine(true))
						components.Badge(pal.SurfaceHover, pal.TextMuted, "v"+pl.CurrentVersion)
						components.Badge(pal.SurfaceHover, pal.TextSecondary, pluginRuntimeLabel(pl.Manifest.Runtime))
						components.Badge(stateBg, stateFg, string(pl.State))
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

			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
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

		if st.expandedConfig[pl.ID] {
			a.renderPluginConfigDrawer(pal, st, pl)
		}
		if st.expandedLogs[pl.ID] {
			a.renderPluginLogsDrawer(pal, pl.ID)
		}
	})
}

func (a *App) renderInstalledPluginCard(pal components.Palette, st *pluginCenterState, pl plugin.InstalledPlugin) {
	name := pl.Manifest.Name.Resolve(a.lang(), pl.ID)
	desc := pl.Manifest.Description.Resolve(a.lang(), "")
	enSig := ui.NewSignal(pl.Enabled)
	icon, iconBg, iconFg := pluginVisualStyle(pl.ID, pl.Manifest.Runtime)
	_, catKey := classifyPluginCategory(pl.Manifest)
	stateBg, stateFg := pluginStateColors(pal, pl.State)

	ui.Column().Key("plugin-card-"+pl.ID).Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Grow(1),
		s.Padding(15, 16),
		s.Radius(13),
		s.Background(components.SettingsGroupBg(pal)),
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
			components.Badge(stateBg, stateFg, string(pl.State))
			components.Badge(pal.SurfaceHover, pal.TextMuted, a.t(catKey))
			if pl.Verified {
				components.Badge(pal.SuccessBg, pal.Success, a.t("plugins.verified"))
			} else {
				components.Badge(pal.WarningBg, pal.Warning, a.t("plugins.unsigned"))
			}
		})

		// Row 3: Description & LastError
		if desc != "" {
			ui.Text(desc).Style(s.FontSize(12), s.LineHeight(1.45), s.TextColor(pal.TextSecondary))
		}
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
		if !st.expandedConfig[pl.ID] && !st.expandedLogs[pl.ID] {
			ui.Box().Style(s.Grow(1))
		}

		// Row 4: Inset Hairline + Telemetry & Quick Actions Footer
		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(pal.BorderSubtle), s.NoShrink(true))
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.Wrap(true)).Children(func() {
			rssStr := "—"
			if pl.Metrics.RSSBytes > 0 {
				rssStr = formatPluginBytes(pl.Metrics.RSSBytes)
			}
			latStr := "—"
			if pl.Metrics.AvgLatencyMs > 0 {
				latStr = fmt.Sprintf("%.1f ms", pl.Metrics.AvgLatencyMs)
			}
			ui.Text(fmt.Sprintf("RSS %s · %s", rssStr, latStr)).Style(
				s.FontSize(11),
				s.FontFeatures(components.TabularNums),
				s.TextColor(pal.TextMuted),
				s.SingleLine(true),
			)

			ui.Row().Style(s.Gap(4), s.Align(s.Center), s.Wrap(true)).Children(func() {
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
							a.markChat()
							a.markSettings()
						})
				}
				components.GhostButton(pal, a.t("plugins.logs"), icons.terminal, pal.TextSecondary, st.expandedLogs[pl.ID]).
					Key("plugin-logs-btn-" + pl.ID).
					OnClick(func() {
						st.expandedLogs[pl.ID] = !st.expandedLogs[pl.ID]
						a.markChat()
						a.markSettings()
					})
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

func (a *App) renderPluginCenterCatalogTab(pal components.Palette, st *pluginCenterState, installed []plugin.InstalledPlugin, catalog []plugin.CatalogEntry, catIdx, viewMode int, q string) {
	tp := mesoPluginTilePalette()
	installedByID := make(map[string]plugin.InstalledPlugin, len(installed))
	for _, pl := range installed {
		installedByID[pl.ID] = pl
	}

	ui.Column().Key("plugins-catalog").Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
		// Category Filter Segmented Bar
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10), s.Wrap(true)).Children(func() {
			components.Segmented(pal, st.categorySig, false,
				a.tf("plugins.catAll", map[string]any{"count": len(catalog)}),
				a.t("plugins.catAgents"),
				a.t("plugins.catWorkspace"),
				a.t("plugins.catSecurity"),
				a.t("plugins.catUI"),
			)
		})

		if len(catalog) == 0 {
			ui.Column().Key("plugins-cat-empty").Style(
				s.Width(s.Fill),
				s.Padding(32, 20),
				s.Radius(13),
				s.Background(components.SettingsGroupBg(pal)),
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
				s.Background(components.SettingsGroupBg(pal)),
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
				s.Background(components.SettingsGroupBg(pal)),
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
	upToDate := installed && (cat.InstalledVer == "" || cat.InstalledVer == cat.Manifest.Version)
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
	upToDate := installed && (cat.InstalledVer == "" || cat.InstalledVer == cat.Manifest.Version)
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
		s.Background(components.SettingsGroupBg(pal)),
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

		// Description
		if desc != "" {
			ui.Text(desc).Style(s.FontSize(12), s.LineHeight(1.45), s.TextColor(pal.TextSecondary))
		}

		// Declared Permissions chips
		if len(cat.Manifest.Permissions) > 0 {
			ui.Row().Style(s.Gap(5), s.Align(s.Center), s.Wrap(true)).Children(func() {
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

func (a *App) renderPluginConfigFormBody(pal components.Palette, st *pluginCenterState, pl plugin.InstalledPlugin) {
	if len(pl.Manifest.ConfigSchema) == 0 {
		return
	}
	if st.configDrafts[pl.ID] == nil {
		st.configDrafts[pl.ID] = make(map[string]*ui.Signal[string])
	}
	if st.configBools[pl.ID] == nil {
		st.configBools[pl.ID] = make(map[string]*ui.Signal[bool])
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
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
					in := components.ImmersiveTextField(pal, "pcfg-in-"+pl.ID+"-"+f.Key, sig, f.Key)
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
	})
}

func (a *App) renderPluginConfigDrawer(pal components.Palette, st *pluginCenterState, pl plugin.InstalledPlugin) {
	ui.Column().Key("plugin-cfg-drawer-"+pl.ID).Style(
		s.Width(s.Fill),
		s.Padding(12, 14),
		s.Radius(10),
		s.Background(components.MesoSettingsTokens().NestedCardBg),
		s.Gap(10),
	).Children(func() {
		a.renderPluginConfigFormBody(pal, st, pl)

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
	ui.Column().Key("plugin-logs-drawer-"+pluginID).Style(
		s.Width(s.Fill),
		s.Padding(10, 12),
		s.Radius(10),
		s.Background(components.MesoSettingsTokens().NestedCardBg),
		s.Gap(4),
	).Children(func() {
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
								if st.detailModeSig.Peek() == "installed:"+pl.ID {
									a.closePluginDetail()
								}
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
