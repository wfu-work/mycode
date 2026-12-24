package mycodeui

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"mycode/internal/components"
	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/pluginhost"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type pluginAvailableUpdate struct {
	Installed          plugin.InstalledPlugin
	Catalog            plugin.CatalogEntry
	NewPermissions     []plugin.Permission
	HasNewHighRiskPerm bool
}

type pluginCenterState struct {
	viewTabSig         *ui.Signal[int]     // 0 = Installed, 1 = Catalog, 2 = Slots & Security
	viewModeSig        *ui.Signal[int]     // 0 = Card grid, 1 = List rows
	installedFilterSig *ui.Signal[int]     // 0 = All installed, 1 = Updatable only
	categorySig        *ui.Signal[int]     // 0 = All, 1 = Agents, 2 = Workspace, 3 = Security, 4 = UI
	searchSig          *ui.Signal[string]  // Live search filter for Installed & Catalog
	detailModeSig      *ui.Signal[string]  // "" = list/grid, "installed:<id>", "catalog:<id>", "dev-guide"
	detailTabSig       *ui.Signal[int]     // Sub-tab inside dedicated Plugin Detail page
	devGuideTabSig     *ui.Signal[int]     // Section tab inside Plugin Dev Guide page
	devGuideTplSig     *ui.Signal[int]     // Starter template selector inside Quick Start tab
	devGuideScroll     *ui.ScrollState     // Persistent scroll state for Plugin Dev Guide page
	refreshAngleSig    *ui.Signal[float32] // Bounded 360° spin angle for Refresh button icon
	detailCatalogEntry *plugin.CatalogEntry

	serviceCount *ui.Signal[int]
	serviceIndex *ui.Signal[int]
	configDrafts map[string]map[string]*ui.Signal[string]
	configBools  map[string]map[string]*ui.Signal[bool]

	// Immutable security review & confirmation modals (ProtectedSurfaceIDs).
	permModalOpen   *ui.Signal[bool]
	permEntry       *plugin.CatalogEntry
	permGranted     map[plugin.Permission]bool
	permPrevGranted map[plugin.Permission]bool
	permIsUpgrade   bool
	permStagedPath  string
	batchUpgrading  *ui.Signal[bool]

	// Unified Install Plugin modal (Online GitHub/URL + Local .mcpkg).
	installModalOpen     *ui.Signal[bool]
	installTabSig        *ui.Signal[int]
	installURLSig        *ui.Signal[string]
	installTokenSig      *ui.Signal[string]
	installSHA256Sig     *ui.Signal[string]
	installAdvOpen       *ui.Signal[bool]
	installBusySig       *ui.Signal[bool]
	installStatusSig     *ui.Signal[string]
	installProgressSig   *ui.Signal[float32]
	installErrorSig      *ui.Signal[string]
	installCandidates    []pluginhost.RemoteCandidate
	installResolvedLabel string
	installCancel        context.CancelFunc
	installOpID          int64

	uninstallOpen    *ui.Signal[bool]
	uninstallTarget  *plugin.InstalledPlugin
	uninstallPurgeKV *ui.Signal[bool]

	rollbackOpen   *ui.Signal[bool]
	rollbackTarget *plugin.InstalledPlugin
}

func (a *App) ensurePluginCenterState() *pluginCenterState {
	if a.pluginUI.center == nil {
		a.pluginUI.center = &pluginCenterState{
			viewTabSig:         ui.NewSignal(0),
			viewModeSig:        ui.NewSignal(0),
			installedFilterSig: ui.NewSignal(0),
			categorySig:        ui.NewSignal(0),
			searchSig:          ui.NewSignal(""),
			detailModeSig:      ui.NewSignal(""),
			detailTabSig:       ui.NewSignal(0),
			devGuideTabSig:     ui.NewSignal(0),
			devGuideTplSig:     ui.NewSignal(0),
			refreshAngleSig:    ui.NewSignal(float32(0)),
			configDrafts:       make(map[string]map[string]*ui.Signal[string]),
			configBools:        make(map[string]map[string]*ui.Signal[bool]),
			permModalOpen:      ui.NewSignal(false),
			permGranted:        make(map[plugin.Permission]bool),
			permPrevGranted:    make(map[plugin.Permission]bool),
			batchUpgrading:     ui.NewSignal(false),
			installModalOpen:   ui.NewSignal(false),
			installTabSig:      ui.NewSignal(0),
			installURLSig:      ui.NewSignal(""),
			installTokenSig:    ui.NewSignal(""),
			installSHA256Sig:   ui.NewSignal(""),
			installAdvOpen:     ui.NewSignal(false),
			installBusySig:     ui.NewSignal(false),
			installStatusSig:   ui.NewSignal(""),
			installProgressSig: ui.NewSignal(float32(-1)),
			installErrorSig:    ui.NewSignal(""),
			uninstallOpen:      ui.NewSignal(false),
			uninstallPurgeKV:   ui.NewSignal(false),
			rollbackOpen:       ui.NewSignal(false),
		}
	}
	return a.pluginUI.center
}

// OpenPluginCenter switches the right workspace area to the dedicated full-page
// Meso Plugin Center (with no top chat tab strip).
func (a *App) OpenPluginCenter() {
	a.closeTopBarMenu()
	st := a.ensurePluginCenterState()
	a.ShowOnboarding = false
	a.ShowSettings = false
	a.closeWorkflowPage()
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

// computePluginUpdates matches each installed plugin against the highest available
// catalog version and computes newly requested permissions (including high-risk escalations).
func computePluginUpdates(installed []plugin.InstalledPlugin, catalog []plugin.CatalogEntry) map[string]pluginAvailableUpdate {
	if len(installed) == 0 || len(catalog) == 0 {
		return nil
	}
	bestCat := make(map[string]plugin.CatalogEntry, len(catalog))
	for _, cat := range catalog {
		id := strings.TrimSpace(cat.Manifest.ID)
		if id == "" {
			continue
		}
		if prev, ok := bestCat[id]; !ok || pluginhost.CompareSemver(cat.Manifest.Version, prev.Manifest.Version) > 0 {
			bestCat[id] = cat
		}
	}
	var out map[string]pluginAvailableUpdate
	for _, inst := range installed {
		cat, ok := bestCat[inst.ID]
		if !ok {
			continue
		}
		if pluginhost.CompareSemver(cat.Manifest.Version, inst.CurrentVersion) <= 0 {
			continue
		}
		grantedSet := make(map[plugin.Permission]bool, len(inst.GrantedPermissions))
		for _, p := range inst.GrantedPermissions {
			grantedSet[p] = true
		}
		var newPerms []plugin.Permission
		hasNewHighRisk := false
		for _, p := range cat.Manifest.Permissions {
			if grantedSet[p] {
				continue
			}
			newPerms = append(newPerms, p)
			if plugin.IsHighRiskPermission(p) {
				hasNewHighRisk = true
			}
		}
		cat.Installed = true
		cat.InstalledVer = inst.CurrentVersion
		if out == nil {
			out = make(map[string]pluginAvailableUpdate)
		}
		out[inst.ID] = pluginAvailableUpdate{
			Installed:          inst,
			Catalog:            cat,
			NewPermissions:     newPerms,
			HasNewHighRiskPerm: hasNewHighRisk,
		}
	}
	return out
}

func (a *App) pluginAvailableUpdates() map[string]pluginAvailableUpdate {
	return computePluginUpdates(a.cachedInstalledPlugins(), a.cachedCatalogPlugins())
}

func (a *App) pluginUpdateCount() int {
	return len(a.pluginAvailableUpdates())
}

func (a *App) sortedPluginUpdates(updates map[string]pluginAvailableUpdate) []pluginAvailableUpdate {
	if len(updates) == 0 {
		return nil
	}
	list := make([]pluginAvailableUpdate, 0, len(updates))
	for _, u := range updates {
		list = append(list, u)
	}
	slices.SortFunc(list, func(x, y pluginAvailableUpdate) int {
		if x.HasNewHighRiskPerm != y.HasNewHighRiskPerm {
			if !x.HasNewHighRiskPerm {
				return -1
			}
			return 1
		}
		return strings.Compare(x.Installed.ID, y.Installed.ID)
	})
	return list
}

// startPluginUpdate upgrades a single installed plugin:
// - Verified updates with no newly added high-risk permissions upgrade directly in 1 click.
// - Updates introducing new high-risk permissions or unsigned archives open the permission review modal.
func (a *App) startPluginUpdate(upd pluginAvailableUpdate) {
	if a.Plugins == nil {
		return
	}
	if upd.HasNewHighRiskPerm || !upd.Catalog.Verified || upd.Catalog.LocalPath == "" {
		a.openPluginPermissionModal(upd.Catalog)
		return
	}
	run := func() (*plugin.InstalledPlugin, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		f, err := os.Open(upd.Catalog.LocalPath)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		return a.Plugins.Upgrade(ctx, upd.Installed.ID, f, pluginhost.InstallOptions{
			Source:             upd.Catalog.Source,
			SourceURL:          upd.Catalog.SourceURL,
			GrantedPermissions: upd.Catalog.Manifest.Permissions,
			HasGrantedOverride: true,
			Enable:             upd.Installed.Enabled,
			RequireSignature:   true,
		})
	}
	onDone := func(inst *plugin.InstalledPlugin, err error) {
		if err != nil {
			a.toast(err.Error())
			a.RefreshPluginUI()
			return
		}
		name := inst.Manifest.Name.Resolve(a.lang(), inst.ID)
		a.toast(a.tf("plugins.upgradedToast", map[string]any{"name": name, "version": inst.CurrentVersion}))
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

// upgradeAllAvailablePlugins upgrades all verified safe updates in batch, then prompts
// permission review for the first remaining update that introduces new high-risk permissions.
func (a *App) upgradeAllAvailablePlugins(updates []pluginAvailableUpdate) {
	if a.Plugins == nil || len(updates) == 0 {
		return
	}
	st := a.ensurePluginCenterState()
	if st.batchUpgrading.Peek() {
		return
	}
	var safeList, reviewList []pluginAvailableUpdate
	for _, u := range updates {
		if !u.HasNewHighRiskPerm && u.Catalog.Verified && u.Catalog.LocalPath != "" {
			safeList = append(safeList, u)
		} else {
			reviewList = append(reviewList, u)
		}
	}
	if len(safeList) == 0 {
		if len(reviewList) > 0 {
			a.openPluginPermissionModal(reviewList[0].Catalog)
		}
		return
	}
	st.batchUpgrading.Set(true)
	run := func() (int, int) {
		okCount, failCount := 0, 0
		for _, upd := range safeList {
			ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
			f, err := os.Open(upd.Catalog.LocalPath)
			if err != nil {
				cancel()
				failCount++
				continue
			}
			_, upgErr := a.Plugins.Upgrade(ctx, upd.Installed.ID, f, pluginhost.InstallOptions{
				Source:             upd.Catalog.Source,
				SourceURL:          upd.Catalog.SourceURL,
				GrantedPermissions: upd.Catalog.Manifest.Permissions,
				HasGrantedOverride: true,
				Enable:             upd.Installed.Enabled,
				RequireSignature:   true,
			})
			_ = f.Close()
			cancel()
			if upgErr != nil {
				failCount++
			} else {
				okCount++
			}
		}
		return okCount, failCount
	}
	onDone := func(okCount, failCount int) {
		st.batchUpgrading.Set(false)
		a.RefreshPluginUI()
		if okCount > 0 {
			a.toast(a.tf("plugins.batchUpgradedToast", map[string]any{"count": okCount}))
		} else if failCount > 0 {
			a.toast(a.t("plugins.batchUpgradeFailed"))
		}
		if len(reviewList) > 0 {
			a.openPluginPermissionModal(reviewList[0].Catalog)
		}
	}
	if a.Win != nil {
		go func() {
			okCount, failCount := run()
			a.runOnUI(func() { onDone(okCount, failCount) })
		}()
		return
	}
	okCount, failCount := run()
	onDone(okCount, failCount)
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
	if st.permStagedPath != "" && st.permStagedPath != entry.LocalPath && a.Plugins != nil {
		a.Plugins.CleanupStagedArchive(st.permStagedPath)
		st.permStagedPath = ""
	}
	cp := entry
	st.permPrevGranted = make(map[plugin.Permission]bool)
	for _, inst := range a.cachedInstalledPlugins() {
		if inst.ID == cp.Manifest.ID {
			cp.Installed = true
			if cp.InstalledVer == "" {
				cp.InstalledVer = inst.CurrentVersion
			}
			for _, p := range inst.GrantedPermissions {
				st.permPrevGranted[p] = true
			}
			break
		}
	}
	st.permEntry = &cp
	st.permIsUpgrade = cp.Installed
	st.permGranted = make(map[plugin.Permission]bool, len(cp.Manifest.Permissions))
	for _, perm := range cp.Manifest.Permissions {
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
	stagedPath := st.permStagedPath
	st.permModalOpen.Set(false)
	st.permEntry = nil
	st.permStagedPath = ""
	a.markOverlays()

	run := func() (*plugin.InstalledPlugin, error) {
		if stagedPath != "" {
			defer a.Plugins.CleanupStagedArchive(stagedPath)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		opts := pluginhost.InstallOptions{
			Source:             entry.Source,
			SourceURL:          entry.SourceURL,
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
		if isUpgrade {
			a.toast(a.tf("plugins.upgradedToast", map[string]any{"name": name, "version": inst.CurrentVersion}))
		} else {
			a.toast(a.tf("plugins.installedToast", map[string]any{"name": name, "version": inst.CurrentVersion}))
		}
		a.RefreshPluginUI()
		if st.installedFilterSig.Peek() == 1 && a.pluginUpdateCount() == 0 {
			st.installedFilterSig.Set(0)
		}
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
	case strings.Contains(id, "mobile-sync"):
		return icons.radioSync, tp.blueBg, tp.blueFg
	case strings.Contains(id, "mobile") || strings.Contains(id, "phone") || strings.Contains(id, "mirror"):
		return icons.smartphone, tp.blueBg, tp.blueFg
	case strings.Contains(id, "im-"):
		return icons.paperPlane, tp.emeraldBg, tp.emeraldFg
	case strings.Contains(id, "chat"):
		return icons.chatIcon, tp.emeraldBg, tp.emeraldFg
	case strings.Contains(id, "browser"):
		return icons.globe, tp.cyanBg, tp.cyanFg
	case strings.Contains(id, "schedule") || strings.Contains(id, "cron"):
		return icons.calendarClock, tp.indigoBg, tp.indigoFg
	case strings.Contains(id, "live-task") || strings.Contains(id, "task"):
		return icons.activity, tp.indigoBg, tp.indigoFg
	case id == desktopPluginID:
		return icons.screenCast, tp.cyanBg, tp.cyanFg
	case strings.Contains(id, "computer"):
		return icons.monitor, tp.amberBg, tp.amberFg
	case strings.Contains(id, "ssh"):
		return icons.server, tp.indigoBg, tp.indigoFg
	case strings.Contains(id, "file-explorer") || strings.Contains(id, "files"):
		return icons.folderTree, tp.cyanBg, tp.cyanFg
	case strings.Contains(id, "agent-bots") || strings.Contains(id, "persona"):
		return icons.users, tp.violetBg, tp.violetFg
	case strings.Contains(id, "agent-") || rt == plugin.RuntimeACPSpec:
		return icons.terminal, tp.indigoBg, tp.indigoFg
	case strings.Contains(id, "guard") || strings.Contains(id, "security") || rt == plugin.RuntimeWasm:
		return icons.shield, tp.emeraldBg, tp.emeraldFg
	case strings.Contains(id, "step-usage"):
		return icons.chartLine, tp.cyanBg, tp.cyanFg
	case strings.Contains(id, "quota") || strings.Contains(id, "usage"):
		return icons.gauge, tp.cyanBg, tp.cyanFg
	case strings.Contains(id, "model-catalog"):
		return icons.sparkles, tp.violetBg, tp.violetFg
	case strings.Contains(id, "prompt"):
		return icons.file, tp.violetBg, tp.violetFg
	case strings.Contains(id, "workflow"):
		return icons.workflow, tp.indigoBg, tp.indigoFg
	case strings.Contains(id, "notify") || strings.Contains(id, "bot"):
		return icons.megaphone, tp.roseBg, tp.roseFg
	case strings.Contains(id, "context-window"):
		return icons.layers, tp.blueBg, tp.blueFg
	case strings.Contains(id, "mcp"):
		return icons.plug, tp.violetBg, tp.violetFg
	case strings.Contains(id, "linear") || strings.Contains(id, "tracker") || strings.Contains(id, "issue"):
		return icons.kanban, tp.blueBg, tp.blueFg
	case strings.Contains(id, "insight") || strings.Contains(id, "brain"):
		return icons.brain, tp.emeraldBg, tp.emeraldFg
	case strings.Contains(id, "customize") || strings.Contains(id, "brand") || rt == plugin.RuntimeUIPatch:
		return icons.paintbrush, tp.amberBg, tp.amberFg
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

func (a *App) pluginTelemetryFooter(pl plugin.InstalledPlugin) (text, tooltip string) {
	switch pl.Manifest.Runtime {
	case plugin.RuntimeACPSpec, plugin.RuntimeUIPatch:
		return a.t("plugins.telemetryZeroProc"), ""
	}
	if !pl.Enabled || pl.State == plugin.StateDisabled {
		return a.t("plugins.telemetryDisabled"), ""
	}
	if pl.State == plugin.StateSleeping && pl.Metrics.RSSBytes == 0 && pl.Metrics.AvgLatencyMs == 0 {
		return a.t("plugins.telemetrySleeping"), a.t("plugins.telemetryTooltip")
	}
	tip := a.t("plugins.telemetryTooltip")
	switch {
	case pl.Metrics.RSSBytes > 0 && pl.Metrics.AvgLatencyMs > 0:
		return fmt.Sprintf("RSS %s · %.1f ms", formatPluginBytes(pl.Metrics.RSSBytes), pl.Metrics.AvgLatencyMs), tip
	case pl.Metrics.RSSBytes > 0:
		return fmt.Sprintf("RSS %s", formatPluginBytes(pl.Metrics.RSSBytes)), tip
	case pl.Metrics.AvgLatencyMs > 0:
		return fmt.Sprintf("RSS — · %.1f ms", pl.Metrics.AvgLatencyMs), tip
	default:
		return "RSS — · —", tip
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
			if mode == pluginCenterModeDevGuide {
				_ = a.sig.chatRev.Get()
				_ = a.sig.settingsRev.Get()
				_ = a.sig.locale.Get()
				a.renderPluginDevGuidePage(pal, st)
				return
			}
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
	tp := mesoPluginTilePalette()

	ui.Column().Key("plugin-center-directory").Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.Background), components.PageEnterTransition).Children(func() {
		// Always keep a borderless draggable chrome strip above the scroll viewport:
		// in floating-card mode with sidebar visible, use a seamless 24px top strip
		// inside the card so dragging anywhere at the top moves the window cleanly;
		// in classic full-bleed mode or when the sidebar is hidden, reserve traffic-light
		// clearance and host the expand-sidebar button.
		ui.Row().Key("plugin-center-drag-strip").DragWindow().Style(
			s.Width(s.Fill),
			s.Height(func() s.Length {
				if a.sig.floatingCanvas.Get() && !a.sig.sidebarHidden.Get() {
					return s.Px(24)
				}
				return s.Px(max(float32(28), bar.Get().Height-6))
			}),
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
			s.Dynamic(func() s.Attr {
				if a.sig.floatingCanvas.Get() && !a.sig.sidebarHidden.Get() {
					return s.Padding(0, 28, 36, 28)
				}
				return s.Padding(4, 28, 36, 28)
			}),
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
							// Page Header Row (draggable on empty space; buttons remain clickable)
							ui.Row().DragWindow().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12), s.Wrap(true)).Children(func() {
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
									guideLbl := a.t("plugins.devGuideEntry")
									guideBtn := ui.ButtonBase().Group().Key("plugins-dev-guide").Label(guideLbl).Tooltip(a.t("plugins.devGuideEntryTip")).Style(
										s.Padding(5, 9),
										s.Radius(components.RadiusControl),
										s.Gap(5),
										s.Align(s.Center),
										s.Cursor(s.CursorPointer),
										s.TextColor(pal.TextSecondary),
										s.Hover(s.Background(pal.SurfaceHover), s.TextColor(pal.Text)),
										components.PressScale(0.96),
										components.HoverTransition,
									).OnClick(func() {
										a.OpenPluginDevGuide()
									})
									guideBtn.Children(func() {
										ui.Icon(icons.fileCode).Style(s.FontSize(13.5), s.GroupHover(s.Scale(1.06)), components.IconHoverAttr(icons.fileCode))
										ui.Text(guideLbl).Style(s.FontSize(12), s.FontWeight(components.WeightRegular), s.SingleLine(true))
									})
									if mgr != nil {
										refreshLbl := a.t("plugins.refresh")
										refreshBtn := ui.ButtonBase().Group().Key("plugins-refresh").Label(refreshLbl).Style(
											s.Padding(5, 9),
											s.Radius(components.RadiusControl),
											s.Gap(5),
											s.Align(s.Center),
											s.Cursor(s.CursorPointer),
											s.TextColor(pal.TextSecondary),
											s.Hover(s.Background(pal.SurfaceHover), s.TextColor(pal.Text)),
											components.PressScale(0.96),
											components.HoverTransition,
										).OnClick(func() {
											st.refreshAngleSig.Set(st.refreshAngleSig.Peek() + 360)
											a.RefreshPluginUI()
										})
										refreshBtn.Children(func() {
											ui.Icon(icons.refresh).Style(
												s.FontSize(13),
												s.Rotate(st.refreshAngleSig),
												s.GroupHover(s.Scale(1.10)),
												components.SpinOnceTransition,
											)
											ui.Text(refreshLbl).Style(s.FontSize(12), s.FontWeight(components.WeightRegular), s.SingleLine(true))
										})
										components.PrimaryButton(pal, a.t("plugins.installPlugin"), icons.plus).
											Key("plugins-install-open").
											OnClick(func() { a.openPluginInstallModal(0) })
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
					// Keep TextInputBase outside searchSig's Dynamic so typing preserves focus & IME,
					// and key the Segmented header on structural counts+locale so chatRev/settingsRev
					// ticks never destroy the sliding thumb mid-flight.
					type pluginViewTabMeta struct {
						instCount int
						catCount  int
						locale    string
					}
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12), s.Wrap(true)).Children(func() {
						ui.DynamicOn(func() pluginViewTabMeta {
							_ = a.sig.chatRev.Get()
							_ = a.sig.settingsRev.Get()
							return pluginViewTabMeta{
								instCount: len(a.cachedInstalledPlugins()),
								catCount:  len(a.cachedCatalogPlugins()),
								locale:    a.sig.locale.Get(),
							}
						}, func(meta pluginViewTabMeta) {
							components.Segmented(pal, st.viewTabSig, false,
								a.tf("plugins.tabInstalled", map[string]any{"count": meta.instCount}),
								a.tf("plugins.tabCatalog", map[string]any{"count": meta.catCount}),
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
								components.SearchFieldSurface(pal),
								s.Align(s.Center),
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

					// 3. Active View Tab Body: DynamicOn switches tabs cleanly without
					// re-running enter transitions whenever a plugin toggle updates chatRev/settingsRev.
					// Keep the Catalog category Segmented bar outside st.categorySig's Dynamic
					// so switching categories glides the elevated thumb smoothly without teardown.
					type catalogCatTabMeta struct {
						catCount int
						locale   string
					}
					ui.DynamicOn(st.viewTabSig.Get, func(viewTab int) {
						ui.Column().Key(fmt.Sprintf("plug-center-tab-body-%d", viewTab)).Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
							if viewTab == 1 {
								ui.DynamicOn(func() catalogCatTabMeta {
									_ = a.sig.chatRev.Get()
									_ = a.sig.settingsRev.Get()
									return catalogCatTabMeta{
										catCount: len(a.cachedCatalogPlugins()),
										locale:   a.sig.locale.Get(),
									}
								}, func(meta catalogCatTabMeta) {
									ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10), s.Wrap(true)).Children(func() {
										components.Segmented(pal, st.categorySig, false,
											a.tf("plugins.catAll", map[string]any{"count": meta.catCount}),
											a.t("plugins.catAgents"),
											a.t("plugins.catWorkspace"),
											a.t("plugins.catSecurity"),
											a.t("plugins.catUI"),
										)
									})
								})
							}
							ui.Dynamic(func() {
								_ = a.sig.chatRev.Get()
								_ = a.sig.settingsRev.Get()
								_ = a.sig.locale.Get()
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
									a.renderPluginCenterInstalledTab(pal, st, installed, catalog, safeMode, viewMode, q)
								}
							})
						})
					})
				})
			})
		})
	})
}

type pluginViewModeMatch struct{}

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
			isSel := func() bool { return st.viewModeSig.Get() == mode.id }
			btn := ui.ButtonBase().Group().Key(mode.key).Label(lbl).Tooltip(lbl).Style(
				s.Width(28),
				s.Height(26),
				s.Radius(6),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.Cursor(s.CursorPointer),
				s.ZIndex(func() int {
					if isSel() {
						return 0
					}
					return 1
				}),
				s.Hover(s.Background(pal.SurfaceHover)),
				components.PressScale(0.94),
				components.HoverTransition,
			).OnClick(func() {
				st.viewModeSig.Set(mode.id)
			})
			btn.Children(func() {
				ui.Show(isSel, func() {
					ui.Box().Key("plug-view-thumb").PassThrough(true).Style(
						s.Position(s.Absolute),
						s.Left(0),
						s.Top(0),
						s.Right(0),
						s.Bottom(0),
						s.ZIndex(-1),
						s.Radius(6),
						s.Background(tok.SegThumbBg),
						s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Color: pal.ShadowThumb}),
						components.MatchPillTransition(pluginViewModeMatch{}),
					)
				})
				ui.Icon(mode.icon).Style(
					s.ZIndex(1),
					s.FontSize(14),
					s.TextColor(func() s.Color {
						if isSel() {
							return pal.Text
						}
						return pal.IconMuted
					}),
					components.IconHoverAttr(mode.icon),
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
				components.SettingsGroupSurface(pal),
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
				ui.Text(card.value).ContentTransition(ui.ContentTransition{Numeric: true}).Style(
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
