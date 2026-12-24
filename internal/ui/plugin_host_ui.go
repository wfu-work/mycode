package mycodeui

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"mycode/internal/agent"
	"mycode/internal/components"
	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/pluginhost"
	"mycode/internal/ui/plugins"
	uisdui "mycode/internal/ui/sdui"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type pluginPopoverState struct {
	Open      bool
	PluginID  string
	ViewID    string
	Title     string
	Width     int
	ContextID string
	Anchor    string // "" / "top_right" or "sidebar"
}

type pluginUIState struct {
	desktopPeer            *ui.Signal[string]
	desktopTimer           *time.Timer
	bundle                 *sdui.UIManifestBundle
	patches                *uisdui.PatchEngine
	installed              []plugin.InstalledPlugin
	catalog                []plugin.CatalogEntry
	safeMode               bool
	snapshotLoaded         bool
	refreshInFlight        bool
	refreshQueued          bool
	views                  map[string]*uisdui.ViewState
	viewLastUsed           map[string]uint64
	viewClock              uint64
	loads                  plugins.Loads
	slotCtxKey             map[string]string
	slotInFlight           map[string]bool
	slotQueued             map[string]bool
	slotEpoch              int64
	topBarRefreshTimer     *time.Timer
	popoverTickerStop      chan struct{}
	popoverHoverCloseTimer *time.Timer
	popoverHoverTriggerID  string
	popoverHoverCard       bool
	popoverSuppressHoverID string
	popover                pluginPopoverState
	popoverOpenSig         *ui.Signal[bool]
	popoverTopBarOpenSig   *ui.Signal[bool]
	popoverSidebarOpenSig  *ui.Signal[bool]
	popoverMetaSig         *ui.Signal[pluginPopoverState]
	popoverPinnedPluginSig *ui.Signal[string]
	topBarStripEl          ui.Element
	topBarStripBoundsSig   *ui.Signal[ui.Rect]
	popoverInFlight        bool
	popoverQueued          bool
	activeInspectorKey     string          // "" = built-in Changes panel, else "plugin:<pluginID>:<panelID>"
	activeSettingsKey      string          // "" = built-in Settings section, else "plugin:<pluginID>:<tabID>" or "plugin-cfg:<pluginID>"
	settingsScroll         *ui.ScrollState // Active Settings scroll container for plugin sub-page scroll-to-top
	settingsGroupCollapsed bool            // Collapsible state for the Settings "Plugin Settings" nav group
	center                 *pluginCenterState
	mentions               map[string]*mentionTabState
	toolViews              map[string]*toolRenderEntry
	toolViewClock          uint64
}

const maxPluginViews = 64

func (a *App) pluginPatchEngine() *uisdui.PatchEngine {
	if a != nil && a.pluginUI.patches != nil {
		return a.pluginUI.patches
	}
	return uisdui.NewPatchEngine(nil, true)
}

func (a *App) pluginBundle() *sdui.UIManifestBundle {
	if a != nil && a.pluginUI.bundle != nil {
		return a.pluginUI.bundle
	}
	return nil
}

func (a *App) cachedInstalledPlugins() []plugin.InstalledPlugin {
	if a == nil || a.Plugins == nil {
		return nil
	}
	if !a.pluginUI.snapshotLoaded && a.Win == nil {
		if list, err := a.Plugins.List(context.Background()); err == nil {
			a.pluginUI.installed = list
		}
		if entries, err := a.Plugins.ListCatalog(context.Background()); err == nil {
			a.pluginUI.catalog = entries
		}
		a.pluginUI.safeMode = a.Plugins.SafeMode()
		a.pluginUI.snapshotLoaded = true
	}
	return a.pluginUI.installed
}

func (a *App) cachedCatalogPlugins() []plugin.CatalogEntry {
	if a == nil || a.Plugins == nil {
		return nil
	}
	if !a.pluginUI.snapshotLoaded && a.Win == nil {
		_ = a.cachedInstalledPlugins()
	}
	return a.pluginUI.catalog
}

func (a *App) cachedPluginSafeMode() bool {
	if a == nil || a.Plugins == nil {
		return false
	}
	return a.Plugins.SafeMode()
}

// RefreshPluginUI fetches the latest UIManifestBundle, installed plugin list,
// and verified .mcpkg catalog off the UI thread when running live (coalescing
// concurrent triggers), or synchronously in headless unit tests.
func (a *App) RefreshPluginUI() {
	mgr := a.Plugins
	if mgr == nil {
		a.pluginUI.bundle = nil
		a.pluginUI.patches = uisdui.NewPatchEngine(nil, true)
		a.pluginUI.installed = nil
		a.pluginUI.catalog = nil
		a.pluginUI.safeMode = false
		a.pluginUI.snapshotLoaded = false
		a.pluginUI.loads.Reset()
		a.pluginUI.views = nil
		a.pluginUI.viewLastUsed = nil
		a.pluginUI.refreshQueued = false
		a.ClosePluginPopover()
		a.markPluginUIAll()
		return
	}
	apply := func(bundle *sdui.UIManifestBundle, installed []plugin.InstalledPlugin, catalog []plugin.CatalogEntry, safe bool) {
		a.pluginUI.bundle = bundle
		a.pluginUI.patches = uisdui.NewPatchEngine(bundle, safe)
		a.pluginUI.installed = installed
		a.pluginUI.catalog = catalog
		a.pluginUI.safeMode = safe
		a.pluginUI.snapshotLoaded = true
		a.pluginUI.loads.Reset()
		a.pluginUI.slotCtxKey = make(map[string]string)
		a.pluginUI.toolViews = nil
		a.pluginUI.mentions = nil
		if len(a.pluginUI.views) > 0 {
			slotRoots := make(map[string]*sdui.UINode)
			if bundle != nil {
				for i := range bundle.Slots {
					c := &bundle.Slots[i]
					if !c.Enabled {
						continue
					}
					cp := c.Root
					slotRoots[c.PluginID+"\x00slot:"+string(c.SlotID)] = &cp
				}
			}
			for _, vs := range a.pluginUI.views {
				if vs == nil || !strings.HasPrefix(vs.ViewID, "slot:") {
					continue
				}
				if root, ok := slotRoots[vs.PluginID+"\x00"+vs.ViewID]; ok {
					vs.SetRootIfChanged(root)
				} else {
					vs.Root.Set(nil)
				}
			}
		}
		if a.pluginUI.popover.Open {
			stillEnabled := false
			for _, pl := range installed {
				if pl.ID == a.pluginUI.popover.PluginID && pl.Enabled {
					stillEnabled = true
					break
				}
			}
			if !stillEnabled {
				a.ClosePluginPopover()
			}
		}
		// Reset active plugin inspector/settings keys if the plugin was disabled/uninstalled.
		if a.pluginUI.activeInspectorKey != "" && a.findInspectorPanelByKey(a.pluginUI.activeInspectorKey) == nil {
			a.pluginUI.activeInspectorKey = ""
		}
		if a.pluginUI.activeSettingsKey != "" && a.findPluginSettingsEntryByKey(a.pluginUI.activeSettingsKey) == nil {
			a.pluginUI.activeSettingsKey = ""
		}
		if len(a.legacyMigrationCandidates) > 0 {
			reg := a.providerRegistry()
			kept := a.legacyMigrationCandidates[:0]
			for _, cand := range a.legacyMigrationCandidates {
				if _, registered := reg.Get(agent.Provider(cand.Provider)); !registered {
					kept = append(kept, cand)
				}
			}
			a.legacyMigrationCandidates = kept
		}
		a.markPluginUIAll()
	}

	if a.Win != nil {
		if a.pluginUI.refreshInFlight {
			a.pluginUI.refreshQueued = true
			return
		}
		a.pluginUI.refreshInFlight = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			bundle, err := mgr.BuildUIManifest(ctx, true)
			installed, _ := mgr.List(ctx)
			catalog, _ := mgr.ListCatalog(ctx)
			safe := mgr.SafeMode()
			a.runOnUI(func() {
				a.pluginUI.refreshInFlight = false
				if a.Plugins != mgr {
					a.pluginUI.refreshQueued = false
					if a.Plugins != nil {
						a.RefreshPluginUI()
					}
					return
				}
				if err == nil {
					apply(bundle, installed, catalog, safe)
				} else {
					a.pluginUI.installed = installed
					a.pluginUI.catalog = catalog
					a.pluginUI.safeMode = safe
					a.pluginUI.snapshotLoaded = true
					a.markPluginUIAll()
				}
				if a.pluginUI.refreshQueued {
					a.pluginUI.refreshQueued = false
					a.RefreshPluginUI()
				}
			})
		}()
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	bundle, err := mgr.BuildUIManifest(ctx, true)
	installed, _ := mgr.List(ctx)
	catalog, _ := mgr.ListCatalog(ctx)
	if err != nil {
		return
	}
	safe := mgr.SafeMode()
	a.testMu.Lock()
	hasUICtx := a.uiCtx != nil
	if !hasUICtx {
		a.deferSignalSync.Store(true)
		apply(bundle, installed, catalog, safe)
		a.deferSignalSync.Store(false)
		a.testMu.Unlock()
		return
	}
	a.testMu.Unlock()
	apply(bundle, installed, catalog, safe)
}

func (a *App) markPluginUIAll() {
	a.markScreen()
	a.markSidebar()
	a.markTabs()
	a.markChat()
	a.markDiff()
	a.markSettings()
	a.markOverlays()
}

func (a *App) pluginViewState(scopeKey, pluginID, viewID string) *uisdui.ViewState {
	if a.pluginUI.views == nil {
		a.pluginUI.views = make(map[string]*uisdui.ViewState)
	}
	if a.pluginUI.viewLastUsed == nil {
		a.pluginUI.viewLastUsed = make(map[string]uint64)
	}
	a.pluginUI.viewClock++
	a.pluginUI.viewLastUsed[scopeKey] = a.pluginUI.viewClock
	if vs, ok := a.pluginUI.views[scopeKey]; ok && vs.PluginID == pluginID && vs.ViewID == viewID {
		return vs
	}
	vs := uisdui.NewViewState(scopeKey, pluginID, viewID)
	a.pluginUI.loads.Invalidate(scopeKey)
	a.pluginUI.views[scopeKey] = vs
	a.trimPluginViews(scopeKey)
	return vs
}

func (a *App) isProtectedPluginView(scopeKey string, vs *uisdui.ViewState) bool {
	if vs != nil && strings.HasPrefix(vs.ViewID, "slot:") {
		return true
	}
	if a.pluginUI.popover.Open {
		popScope := "popover:" + a.pluginUI.popover.PluginID + ":" + a.pluginUI.popover.ViewID
		if scopeKey == popScope {
			return true
		}
	}
	if a.pluginUI.activeInspectorKey != "" && strings.Contains(scopeKey, a.pluginUI.activeInspectorKey) {
		return true
	}
	if a.pluginUI.activeSettingsKey != "" && strings.Contains(scopeKey, a.pluginUI.activeSettingsKey) {
		return true
	}
	return false
}

func (a *App) trimPluginViews(keepScope string) {
	for len(a.pluginUI.views) > maxPluginViews {
		var oldestKey string
		var oldestUsed uint64
		for key, vs := range a.pluginUI.views {
			if key == keepScope || a.isProtectedPluginView(key, vs) {
				continue
			}
			used := a.pluginUI.viewLastUsed[key]
			if oldestKey == "" || used < oldestUsed {
				oldestKey, oldestUsed = key, used
			}
		}
		if oldestKey == "" {
			return
		}
		a.pluginUI.loads.Invalidate(oldestKey)
		delete(a.pluginUI.views, oldestKey)
		delete(a.pluginUI.viewLastUsed, oldestKey)
	}
}

func (a *App) evictThreadPluginViews(th *Thread) {
	if a == nil || th == nil {
		return
	}
	if th.ID != "" && len(a.pluginUI.views) > 0 {
		suffix := ":" + th.ID
		for key, vs := range a.pluginUI.views {
			if strings.HasSuffix(key, suffix) && !a.isProtectedPluginView(key, vs) {
				a.pluginUI.loads.Invalidate(key)
				delete(a.pluginUI.views, key)
				delete(a.pluginUI.viewLastUsed, key)
			}
		}
	}
	if len(a.pluginUI.toolViews) > 0 && len(th.Messages) > 0 {
		toolIDs := make(map[string]struct{})
		for _, m := range th.Messages {
			if m == nil || m.Tools == nil {
				continue
			}
			for _, it := range m.Tools.Items {
				if it != nil && it.ID != "" {
					toolIDs[it.ID] = struct{}{}
				}
			}
		}
		if len(toolIDs) > 0 {
			for key := range a.pluginUI.toolViews {
				if idx := strings.LastIndexByte(key, ':'); idx >= 0 {
					if _, match := toolIDs[key[idx+1:]]; match {
						delete(a.pluginUI.toolViews, key)
					}
				}
			}
		}
	}
}

func (a *App) ensurePluginViewLoaded(scopeKey, pluginID, viewID string, fetch func(ctx context.Context, mgr *pluginhost.Manager) (*sdui.UIResponse, error)) *uisdui.ViewState {
	vs := a.pluginViewState(scopeKey, pluginID, viewID)
	var curRev int64
	if b := a.pluginBundle(); b != nil {
		curRev = b.Revision
	}
	mgr := a.Plugins
	if mgr == nil || mgr.SafeMode() {
		return vs
	}
	ticket := a.pluginUI.loads.Begin(scopeKey, curRev)
	if ticket == nil {
		return vs
	}
	applyResp := func(resp *sdui.UIResponse, err error) {
		if a.Plugins != mgr || !a.pluginUI.loads.Current(ticket) || a.pluginUI.views[scopeKey] != vs || mgr.SafeMode() {
			return
		}
		if vs.Loading.Peek() {
			vs.Loading.Set(false)
		}
		if err != nil {
			vs.LastErr.Set(err.Error())
			return
		}
		if resp != nil {
			_ = vs.ApplyResponse(resp)
			a.applyPluginUIHostActions(pluginID, viewID, "", resp)
		}
	}

	if a.Win != nil {
		if vs.Root.Peek() == nil {
			vs.Loading.Set(true)
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer cancel()
			resp, err := fetch(ctx, mgr)
			a.runOnUI(func() {
				applyResp(resp, err)
			})
		}()
		return vs
	}

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	resp, err := fetch(ctx, mgr)
	applyResp(resp, err)
	return vs
}

func (a *App) reloadPluginView(scopeKey string) {
	a.pluginUI.loads.Invalidate(scopeKey)
	a.markChat()
	a.markDiff()
	a.markSettings()
}

func (a *App) handlePluginUIDelta(pluginID string, delta sdui.NodeDelta) {
	if strings.TrimSpace(pluginID) == "" || strings.TrimSpace(delta.TargetNodeID) == "" {
		return
	}
	apply := func() {
		for _, vs := range a.pluginUI.views {
			if vs != nil && vs.PluginID == pluginID && vs.Root.Peek() != nil {
				_ = vs.ApplyDelta(delta)
			}
		}
	}
	a.runOnUI(apply)
}

func (a *App) dispatchPluginUIEvent(vs *uisdui.ViewState, pluginID, viewID, actionID, contextID string, formValues map[string]any) {
	a.dispatchPluginUIEventInternal(vs, pluginID, viewID, actionID, contextID, formValues, false)
}

func (a *App) dispatchPluginUIEventInternal(vs *uisdui.ViewState, pluginID, viewID, actionID, contextID string, formValues map[string]any, hoverMode bool) {
	mgr := a.Plugins
	if mgr == nil || strings.TrimSpace(pluginID) == "" || strings.TrimSpace(actionID) == "" {
		return
	}
	ev := sdui.UIEvent{
		PluginID:   pluginID,
		ViewID:     viewID,
		ActionID:   actionID,
		ContextID:  contextID,
		FormValues: formValues,
	}
	handleResult := func(resp *sdui.UIResponse, err error) {
		if err != nil {
			if !hoverMode {
				a.toast(err.Error())
			}
			return
		}
		if resp == nil {
			return
		}
		if vs != nil && !hoverMode {
			_ = vs.ApplyResponse(resp)
		}
		if !hoverMode && strings.HasPrefix(viewID, "popover:") && !resp.ClosePopover && a.pluginUI.popover.Open && !a.isPluginPopoverPinned() {
			a.ensurePluginPopoverPinnedSig().Set(a.pluginUI.popover.PluginID)
		}
		a.applyPluginUIHostActionsWithMode(pluginID, viewID, contextID, resp, hoverMode)
	}

	if a.Win != nil {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			resp, err := mgr.DispatchUIEvent(ctx, ev)
			a.runOnUI(func() {
				handleResult(resp, err)
			})
		}()
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	resp, err := mgr.DispatchUIEvent(ctx, ev)
	handleResult(resp, err)
}

func (a *App) applyPluginUIHostActions(sourcePluginID, sourceViewID, contextID string, resp *sdui.UIResponse) {
	a.applyPluginUIHostActionsWithMode(sourcePluginID, sourceViewID, contextID, resp, false)
}

func (a *App) applyPluginUIHostActionsWithMode(sourcePluginID, sourceViewID, contextID string, resp *sdui.UIResponse, hoverMode bool) {
	if resp == nil {
		return
	}
	if resp.Toast != nil {
		if msg := strings.TrimSpace(resp.Toast.TextI18n.Resolve(a.lang(), resp.Toast.Text)); msg != "" {
			a.toast(msg)
		}
	}
	if resp.CopyText != "" {
		a.writeClipboardText(resp.CopyText)
		a.toast(a.t("toast.copied"))
	}
	if txt := strings.TrimSpace(resp.InsertPrompt); txt != "" {
		if !a.ShowPluginCenter {
			if tab := a.activeTab(); tab != nil && !tab.isPluginTab() {
				if tab.ThreadID == "" {
					if tab.NewPrompt != "" {
						tab.NewPrompt += "\n"
					}
					tab.NewPrompt += txt
				} else {
					if tab.ComposerInput != "" {
						tab.ComposerInput += "\n"
					}
					tab.ComposerInput += txt
				}
				tab.syncSignals()
				a.markChat()
			}
		}
	}
	if qf := strings.TrimSpace(resp.QuoteFile); qf != "" {
		if !a.ShowPluginCenter {
			if tab := a.activeTab(); tab != nil && !tab.isPluginTab() {
				a.addQuoteRefToTab(tab, qf)
				a.markChat()
			}
		}
	}
	if fp := resp.OpenFilePreview; fp != nil && strings.TrimSpace(fp.Path) != "" {
		a.openPluginPreviewPath(fp.Path)
	}
	if pt := resp.OpenPluginTab; pt != nil && strings.TrimSpace(pt.PluginID) != "" && strings.TrimSpace(pt.Route) != "" {
		if pt.Reload {
			a.reloadPluginPageViews(pt.PluginID, pt.Route)
		}
		a.OpenPluginTab(pt.PluginID, pt.Route)
	}
	if ns := resp.OpenNewSession; ns != nil && strings.TrimSpace(ns.GroupKey) != "" {
		a.openNewPersonaSessionTab(sourcePluginID, ns)
	}
	if tid := strings.TrimSpace(resp.OpenThreadID); tid != "" {
		a.ShowSettings = false
		a.ShowPluginCenter = false
		a.closeWorkflowPage()
		a.selectThread(tid)
		a.markScreen()
		a.markSidebar()
		a.markTabs()
		a.markChat()
	}
	if tid := strings.TrimSpace(resp.StopThreadID); tid != "" {
		if th := a.threadByID(tid); th != nil {
			_, liveMsg := threadActiveRun(th)
			a.stopThreadRun(th, liveMsg)
			a.scheduleTopBarPluginRefresh()
			a.markSidebar()
			a.markTabs()
			a.markChat()
			a.markOverlays()
		}
	}
	if insp := resp.OpenInspector; insp != nil && strings.TrimSpace(insp.PanelID) != "" {
		a.OpenPluginInspector(insp.PluginID, insp.PanelID)
	}
	if resp.ClosePopover {
		a.ClosePluginPopover()
	}
	if pop := resp.OpenPopover; pop != nil && strings.TrimSpace(pop.ViewID) != "" {
		pid := strings.TrimSpace(pop.PluginID)
		if pid == "" {
			pid = strings.TrimSpace(sourcePluginID)
		}
		if pid != "" {
			if hoverMode {
				// Ignore stale hover completions after pointer left or another popover was pinned.
				if a.pluginUI.popoverHoverTriggerID != pid || a.isPluginPopoverPinned() {
					return
				}
				a.openPluginPopoverWithAnchor(pid, strings.TrimSpace(pop.ViewID), strings.TrimSpace(pop.Title), pop.Width, contextID, false, strings.TrimSpace(pop.Anchor))
			} else {
				toggle := strings.HasPrefix(sourceViewID, "slot:")
				if strings.TrimSpace(pop.Anchor) == "sidebar" {
					a.openOrToggleSidebarPluginPopover(pid, strings.TrimSpace(pop.ViewID), strings.TrimSpace(pop.Title), pop.Width, contextID)
				} else {
					a.openOrTogglePluginPopover(pid, strings.TrimSpace(pop.ViewID), strings.TrimSpace(pop.Title), pop.Width, contextID, toggle)
				}
			}
		}
	}
	if modal := strings.TrimSpace(resp.OpenModal); modal == "usage_quota" {
		a.ShowSettings = false
		a.ShowPluginCenter = false
		a.closeWorkflowPage()
		a.OpenUsageModal()
		a.markScreen()
	}
	if rawURL := strings.TrimSpace(resp.OpenExternalURL); strings.HasPrefix(rawURL, "http://") || strings.HasPrefix(rawURL, "https://") {
		if a.openURLFunc != nil {
			a.openURLFunc(rawURL)
		}
	}
	if rawSpec := strings.TrimSpace(resp.LoadWorkflowDraftJSON); rawSpec != "" {
		if err := a.loadWorkflowDraftFromPluginJSON(rawSpec); err != nil {
			a.toast(a.t("workflow.fileError"))
		} else if resp.Toast == nil {
			a.toast(a.t("workflow.draftLoadedFromTemplate"))
		}
	}
	if len(resp.RefreshHost) > 0 {
		sidebarOnly := true
		for _, target := range resp.RefreshHost {
			t := strings.TrimSpace(target)
			if t != "sidebar" && t != "sidebar_sections" {
				sidebarOnly = false
				break
			}
		}
		if sidebarOnly {
			a.invalidateSidebarSectionViews()
		} else {
			a.RefreshPluginUI()
		}
	}
}

func (a *App) ensurePluginPopoverOpenSig() *ui.Signal[bool] {
	if a.pluginUI.popoverOpenSig == nil {
		a.pluginUI.popoverOpenSig = ui.NewSignal(a.pluginUI.popover.Open)
	}
	return a.pluginUI.popoverOpenSig
}

func (a *App) ensurePluginPopoverTopBarOpenSig() *ui.Signal[bool] {
	if a.pluginUI.popoverTopBarOpenSig == nil {
		a.pluginUI.popoverTopBarOpenSig = ui.NewSignal(a.pluginUI.popover.Open && a.pluginUI.popover.Anchor != "sidebar")
	}
	return a.pluginUI.popoverTopBarOpenSig
}

func (a *App) ensurePluginPopoverSidebarOpenSig() *ui.Signal[bool] {
	if a.pluginUI.popoverSidebarOpenSig == nil {
		a.pluginUI.popoverSidebarOpenSig = ui.NewSignal(a.pluginUI.popover.Open && a.pluginUI.popover.Anchor == "sidebar")
	}
	return a.pluginUI.popoverSidebarOpenSig
}

func (a *App) ensureTopBarStripBoundsSig() *ui.Signal[ui.Rect] {
	if a.pluginUI.topBarStripBoundsSig == nil {
		a.pluginUI.topBarStripBoundsSig = ui.NewSignal(ui.Rect{})
	}
	return a.pluginUI.topBarStripBoundsSig
}

func (a *App) syncTopBarStripBounds() {
	if a == nil || !a.pluginUI.topBarStripEl.Valid() {
		return
	}
	r := a.pluginUI.topBarStripEl.Bounds()
	if r.W <= 0 || r.H <= 0 {
		return
	}
	sig := a.ensureTopBarStripBoundsSig()
	if sig.Peek() != r {
		sig.Set(r)
	}
}

func (a *App) ensurePluginPopoverMetaSig() *ui.Signal[pluginPopoverState] {
	if a.pluginUI.popoverMetaSig == nil {
		a.pluginUI.popoverMetaSig = ui.NewSignal(a.pluginUI.popover)
	}
	return a.pluginUI.popoverMetaSig
}

func (a *App) ensurePluginPopoverPinnedSig() *ui.Signal[string] {
	if a.pluginUI.popoverPinnedPluginSig == nil {
		a.pluginUI.popoverPinnedPluginSig = ui.NewSignal("")
	}
	return a.pluginUI.popoverPinnedPluginSig
}

func (a *App) isPluginPopoverPinned() bool {
	return a.pluginUI.popover.Open && a.ensurePluginPopoverPinnedSig().Peek() != ""
}

func (a *App) stopPluginPopoverHoverTimer() {
	if a.pluginUI.popoverHoverCloseTimer != nil {
		a.pluginUI.popoverHoverCloseTimer.Stop()
		a.pluginUI.popoverHoverCloseTimer = nil
	}
}

// ClosePluginPopover dismisses any active floating top-right plugin popover.
func (a *App) ClosePluginPopover() {
	a.stopPluginPopoverHoverTimer()
	a.stopPluginPopoverTicker()
	a.pluginUI.popoverQueued = false
	a.pluginUI.popoverHoverTriggerID = ""
	a.pluginUI.popoverHoverCard = false
	if a.pluginUI.popoverPinnedPluginSig != nil && a.pluginUI.popoverPinnedPluginSig.Peek() != "" {
		a.pluginUI.popoverPinnedPluginSig.Set("")
	}
	if a.pluginUI.popoverTopBarOpenSig != nil && a.pluginUI.popoverTopBarOpenSig.Peek() {
		a.pluginUI.popoverTopBarOpenSig.Set(false)
	}
	if a.pluginUI.popoverSidebarOpenSig != nil && a.pluginUI.popoverSidebarOpenSig.Peek() {
		a.pluginUI.popoverSidebarOpenSig.Set(false)
	}
	if !a.pluginUI.popover.Open {
		return
	}
	a.pluginUI.popover.Open = false
	a.ensurePluginPopoverMetaSig().Set(a.pluginUI.popover)
	a.ensurePluginPopoverOpenSig().Set(false)
	a.markOverlays()
}

func (a *App) stopPluginPopoverTicker() {
	if a.pluginUI.popoverTickerStop != nil {
		close(a.pluginUI.popoverTickerStop)
		a.pluginUI.popoverTickerStop = nil
	}
}

func (a *App) startPluginPopoverTicker() {
	a.stopPluginPopoverTicker()
	if a.Win == nil {
		return
	}
	stop := make(chan struct{})
	a.pluginUI.popoverTickerStop = stop
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				a.runOnUI(func() {
					if !a.pluginUI.popover.Open {
						a.stopPluginPopoverTicker()
						return
					}
					anyLive := false
					for _, th := range a.Threads {
						if th != nil && (th.Status == StatusRunning || th.Status == StatusWaiting) {
							anyLive = true
							break
						}
					}
					if anyLive {
						a.scheduleTopBarPluginRefresh()
					}
				})
			}
		}
	}()
}

func (a *App) stopPluginTimers() {
	if t := a.pluginUI.desktopTimer; t != nil {
		t.Stop()
		a.pluginUI.desktopTimer = nil
	}
	a.stopPluginPopoverHoverTimer()
	a.stopPluginPopoverTicker()
	if a.pluginUI.topBarRefreshTimer != nil {
		a.pluginUI.topBarRefreshTimer.Stop()
		a.pluginUI.topBarRefreshTimer = nil
	}
}

func (a *App) schedulePluginPopoverHoverClose() {
	a.stopPluginPopoverHoverTimer()
	shouldClose := func() bool {
		return a.pluginUI.popover.Open && !a.isPluginPopoverPinned() && a.pluginUI.popoverHoverTriggerID == "" && !a.pluginUI.popoverHoverCard
	}
	if a.Win == nil {
		if a.uiCtx != nil {
			a.uiCtx.Post(func() {
				if shouldClose() {
					a.ClosePluginPopover()
				}
			})
			return
		}
		if shouldClose() {
			a.ClosePluginPopover()
		}
		return
	}
	a.pluginUI.popoverHoverCloseTimer = time.AfterFunc(240*time.Millisecond, func() {
		a.runOnUI(func() {
			a.pluginUI.popoverHoverCloseTimer = nil
			if shouldClose() {
				a.ClosePluginPopover()
			}
		})
	})
}

func (a *App) handleTopBarCapsuleHover(vs *uisdui.ViewState, pluginID, viewID, actionID, contextID string, hovered bool) {
	if hovered {
		a.syncTopBarStripBounds()
		a.stopPluginPopoverHoverTimer()
		a.pluginUI.popoverHoverTriggerID = pluginID
		if a.pluginUI.popoverSuppressHoverID == pluginID {
			return
		}
		if a.isPluginPopoverPinned() {
			return
		}
		if a.pluginUI.popover.Open && a.pluginUI.popover.PluginID == pluginID {
			return
		}
		a.dispatchPluginUIEventInternal(vs, pluginID, viewID, actionID, contextID, nil, true)
		return
	}
	if a.pluginUI.popoverSuppressHoverID == pluginID {
		a.pluginUI.popoverSuppressHoverID = ""
	}
	if a.pluginUI.popoverHoverTriggerID == pluginID {
		a.pluginUI.popoverHoverTriggerID = ""
	}
	if a.pluginUI.popover.Open && !a.isPluginPopoverPinned() {
		a.schedulePluginPopoverHoverClose()
	}
}

func (a *App) handleTopBarCapsuleClick(vs *uisdui.ViewState, pluginID, viewID, actionID, contextID string, vals map[string]any) {
	a.syncTopBarStripBounds()
	a.stopPluginPopoverHoverTimer()
	a.pluginUI.popoverSuppressHoverID = ""
	// Clicking an already-pinned capsule dismisses its popover and suppresses
	// hover re-open until the pointer leaves the capsule.
	if a.pluginUI.popover.Open && a.isPluginPopoverPinned() && a.pluginUI.popover.PluginID == pluginID {
		if a.pluginUI.popoverHoverTriggerID == pluginID {
			a.pluginUI.popoverSuppressHoverID = pluginID
		}
		a.ClosePluginPopover()
		return
	}
	// Clicking a currently hover-previewed capsule promotes it immediately to pinned
	// without remounting the popover card.
	if a.pluginUI.popover.Open && !a.isPluginPopoverPinned() && a.pluginUI.popover.PluginID == pluginID {
		a.ensurePluginPopoverPinnedSig().Set(pluginID)
		return
	}
	a.dispatchPluginUIEventInternal(vs, pluginID, viewID, actionID, contextID, vals, false)
}

func (a *App) handlePluginPopoverCardHover(hovered bool) {
	a.pluginUI.popoverHoverCard = hovered
	if hovered {
		a.stopPluginPopoverHoverTimer()
		return
	}
	if a.pluginUI.popover.Open && !a.isPluginPopoverPinned() {
		a.schedulePluginPopoverHoverClose()
	}
}

func (a *App) openOrTogglePluginPopover(pluginID, viewID, title string, width int, contextID string, toggle bool) {
	if a.ShowOnboarding || a.ShowSettings || sdui.IsProtectedSurface(viewID) {
		return
	}
	if toggle && a.pluginUI.popover.Open && a.isPluginPopoverPinned() && a.pluginUI.popover.PluginID == pluginID && a.pluginUI.popover.ViewID == viewID {
		if a.pluginUI.popoverHoverTriggerID == pluginID {
			a.pluginUI.popoverSuppressHoverID = pluginID
		}
		a.ClosePluginPopover()
		return
	}
	a.openPluginPopover(pluginID, viewID, title, width, contextID, true)
}

func (a *App) openOrToggleSidebarPluginPopover(pluginID, viewID, title string, width int, contextID string) {
	if a.ShowOnboarding || a.ShowSettings || sdui.IsProtectedSurface(viewID) {
		return
	}
	if a.pluginUI.popover.Open && a.pluginUI.popover.Anchor == "sidebar" && a.pluginUI.popover.PluginID == pluginID && a.pluginUI.popover.ViewID == viewID {
		a.ClosePluginPopover()
		return
	}
	a.openPluginPopoverWithAnchor(pluginID, viewID, title, width, contextID, true, "sidebar")
}

func (a *App) openPluginPopover(pluginID, viewID, title string, width int, contextID string, pinned bool) {
	a.openPluginPopoverWithAnchor(pluginID, viewID, title, width, contextID, pinned, "")
}

func (a *App) openPluginPopoverWithAnchor(pluginID, viewID, title string, width int, contextID string, pinned bool, anchor string) {
	if a.ShowOnboarding || a.ShowSettings || sdui.IsProtectedSurface(viewID) {
		return
	}
	a.stopPluginPopoverHoverTimer()
	a.CloseTaskOverview()
	a.closeQuotaPopover()
	a.closeTopBarMenu()
	a.closeTabContextMenu()
	a.closeRightPanelMenus()
	a.closeRepoMenu()
	a.closeSessionMenu()
	a.closeModelPicker()
	a.closeFontPicker()
	a.LangPicker.Open = false

	if width <= 0 {
		width = 380
	}
	if width < 280 {
		width = 280
	}
	if width > 680 {
		width = 680
	}
	ctxID := strings.TrimSpace(contextID)
	if ctxID == "" {
		ctxID = a.ActiveThreadID
	}
	a.pluginUI.popover = pluginPopoverState{
		Open:      true,
		PluginID:  pluginID,
		ViewID:    viewID,
		Title:     title,
		Width:     width,
		ContextID: ctxID,
		Anchor:    anchor,
	}
	if pinned {
		a.ensurePluginPopoverPinnedSig().Set(pluginID)
	} else {
		a.ensurePluginPopoverPinnedSig().Set("")
	}
	a.ensurePluginPopoverMetaSig().Set(a.pluginUI.popover)
	a.syncTopBarStripBounds()
	a.ensurePluginPopoverOpenSig().Set(true)
	a.ensurePluginPopoverTopBarOpenSig().Set(anchor != "sidebar")
	a.ensurePluginPopoverSidebarOpenSig().Set(anchor == "sidebar")
	a.refreshOpenPopover()
	if anchor != "sidebar" {
		a.startPluginPopoverTicker()
	} else {
		a.stopPluginPopoverTicker()
	}
}

// refreshOpenPopover silently re-fetches the active floating popover's SDUI
// tree in the background (coalescing concurrent calls) without remounting the
// popover card or replaying its open transition.
func (a *App) refreshOpenPopover() {
	mgr := a.Plugins
	if mgr == nil || !a.pluginUI.popover.Open {
		return
	}
	pop := a.pluginUI.popover
	ctxID := a.ActiveThreadID
	if ctxID == "" {
		ctxID = pop.ContextID
	}
	scope := "popover:" + pop.PluginID + ":" + pop.ViewID
	vs := a.pluginViewState(scope, pop.PluginID, pop.ViewID)

	applyResp := func(resp *sdui.UIResponse, err error) {
		if vs.Loading.Peek() {
			vs.Loading.Set(false)
		}
		if err != nil {
			if vs.Root.Peek() == nil {
				vs.LastErr.Set(err.Error())
			}
			return
		}
		if resp != nil {
			_ = vs.ApplyResponse(resp)
			a.applyPluginUIHostActions(pop.PluginID, pop.ViewID, ctxID, resp)
		}
	}

	if a.Win == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		resp, err := mgr.RenderPopover(ctx, pop.PluginID, pop.ViewID, ctxID)
		applyResp(resp, err)
		return
	}

	if a.pluginUI.popoverInFlight {
		a.pluginUI.popoverQueued = true
		return
	}
	a.pluginUI.popoverInFlight = true
	if vs.Root.Peek() == nil {
		vs.Loading.Set(true)
	}
	expectedPlugin, expectedView := pop.PluginID, pop.ViewID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		resp, err := mgr.RenderPopover(ctx, expectedPlugin, expectedView, ctxID)
		a.runOnUI(func() {
			a.pluginUI.popoverInFlight = false
			if a.pluginUI.popover.Open && a.pluginUI.popover.PluginID == expectedPlugin && a.pluginUI.popover.ViewID == expectedView {
				applyResp(resp, err)
			}
			if a.pluginUI.popoverQueued {
				a.pluginUI.popoverQueued = false
				if a.pluginUI.popover.Open {
					a.refreshOpenPopover()
				}
			}
		})
	}()
}

// renderPluginPopover mounts the floating top-right and sidebar plugin popover
// cards using MyGo's native PopoverBase layer (layerOutside | layerEscape) so
// clicking anywhere outside the card and its trigger strip — in both pinned and
// hover-preview modes, including the 42px top titlebar — dismisses immediately.
func (a *App) renderPluginPopover(pal components.Palette) {
	topBarOpenSig := a.ensurePluginPopoverTopBarOpenSig()
	sidebarOpenSig := a.ensurePluginPopoverSidebarOpenSig()

	ui.Watch(topBarOpenSig.Get, func(open, _ bool) {
		if !open && a.pluginUI.popover.Open && a.pluginUI.popover.Anchor != "sidebar" {
			a.ClosePluginPopover()
		}
	})
	ui.Watch(sidebarOpenSig.Get, func(open, _ bool) {
		if !open && a.pluginUI.popover.Open && a.pluginUI.popover.Anchor == "sidebar" {
			a.ClosePluginPopover()
		}
	})

	// Stable root-level PassThrough anchor mirroring the live top-bar plugin strip
	// bounds so pressing any capsule inside the strip never triggers pressOutside,
	// while pressing anywhere else (chat, sidebar, 42px topbar, right panel) does.
	topBarAnchor := ui.Box().Key("plugin-popover-topbar-anchor").PassThrough(true).Style(
		s.Position(s.Absolute),
		s.Dynamic(func() s.Attr {
			if r := a.ensureTopBarStripBoundsSig().Get(); r.W > 0 && r.H > 0 {
				return s.Of(s.Left(r.X), s.Top(r.Y), s.Width(r.W), s.Height(r.H))
			}
			rightOffset := float32(12)
			if wb := a.currentWinBounds(); wb.W > 120 && a.isRightPanelVisible() && !a.RightPanel.Expanded && a.chatAreaBounds.W > 0 {
				chatRight := a.chatAreaBounds.X + a.chatAreaBounds.W
				if gap := wb.W - chatRight + 12; gap > 12 {
					rightOffset = gap
				}
			}
			return s.Of(s.Right(rightOffset), s.Top(6), s.Width(220), s.Height(26))
		}),
	)

	ui.PopoverBase(topBarAnchor, topBarOpenSig, func(panel ui.Element) {
		a.renderPluginPopoverCard(pal, panel)
	}, ui.Placement{Side: ui.SideBottom, Align: s.End, Offset: 4, EdgeMargin: 12})

	sidebarAnchor := ui.Box().Key("plugin-popover-sidebar-anchor").PassThrough(true).Style(
		s.Position(s.Absolute),
		s.Dynamic(func() s.Attr {
			sw := a.sig.sidebarWidth.Get()
			if sw < 172 {
				sw = 220
			}
			topOffset := float32(140)
			if wb := a.currentWinBounds(); wb.H > 540 {
				topOffset = min(float32(220), wb.H*0.28)
			}
			return s.Of(s.Left(0), s.Top(topOffset), s.Width(sw), s.Height(28))
		}),
	)

	ui.PopoverBase(sidebarAnchor, sidebarOpenSig, func(panel ui.Element) {
		a.renderPluginPopoverCard(pal, panel)
	}, ui.Placement{Side: ui.SideRight, Align: s.Start, Offset: 8, EdgeMargin: 12})
}

func (a *App) renderPluginPopoverCard(pal components.Palette, panel ui.Element) {
	metaSig := a.ensurePluginPopoverMetaSig()
	panel.Key("plugin-popover-panel").Style(
		components.MenuSurface(pal),
		components.PopoverDownTransition,
		s.Radius(12),
		s.Padding(0),
		s.Overflow(s.Clip),
		s.Dynamic(func() s.Attr {
			pop := metaSig.Get()
			maxH := float32(620)
			popW := float32(pop.Width)
			if popW <= 0 {
				popW = 380
			}
			if wb := a.currentWinBounds(); wb.W > 120 {
				if wb.H > 180 {
					maxH = min(float32(640), wb.H-64)
				}
				if popW > wb.W-24 {
					popW = max(280, wb.W-24)
				}
			}
			return s.Of(s.Width(popW), s.MaxHeight(maxH))
		}),
	).OnHover(func(in bool) {
		a.handlePluginPopoverCardHover(in)
	}).Children(func() {
		ui.Dynamic(func() {
			pop := metaSig.Get()
			_ = a.sig.locale.Get()
			if !pop.Open || a.Plugins == nil {
				return
			}
			ctxID := a.ActiveThreadID
			if ctxID == "" {
				ctxID = pop.ContextID
			}
			scope := "popover:" + pop.PluginID + ":" + pop.ViewID
			vs := a.pluginViewState(scope, pop.PluginID, pop.ViewID)
			maxH := float32(620)
			if wb := a.currentWinBounds(); wb.H > 180 {
				maxH = min(float32(640), wb.H-64)
			}

			ui.Column().Key("plugin-popover-"+pop.PluginID+"-"+pop.ViewID).Style(
				s.Width(s.Fill),
				s.MaxHeight(maxH),
			).Children(func() {
				if pop.Title != "" {
					ui.Row().Style(
						s.Width(s.Fill),
						s.Padding(9, 10, 7, 14),
						s.Align(s.Center),
						s.Justify(s.SpaceBetween),
						s.Gap(8),
						s.BorderWidth(0, 0, 0.5, 0),
						s.BorderColor(pal.BorderSubtle),
						s.NoShrink(true),
					).Children(func() {
						ui.Text(pop.Title).Style(
							s.FontSize(12.5),
							s.FontWeight(components.WeightSemibold),
							s.TextColor(pal.Text),
							s.SingleLine(true),
							s.MinWidth(0),
						)
						closeBtn := ui.ButtonBase().Key("plugin-popover-close").Label(a.t("rightPanel.hide")).Style(
							s.Width(22),
							s.Height(22),
							s.Radius(6),
							s.Align(s.Center),
							s.Justify(s.Center),
							s.Cursor(s.CursorPointer),
							s.Hover(s.Background(pal.SurfaceHover)),
							components.HoverTransition,
						).OnClick(func() {
							a.ClosePluginPopover()
						})
						closeBtn.Children(func() {
							ui.Icon(icons.closeX).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
						})
					})
				}

				ui.ScrollView().Key("plugin-popover-scroll").Scrollbars(false).Style(
					s.Width(s.Fill),
					s.Grow(1),
					s.MinHeight(0),
				).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Padding(12, 14), s.Gap(8)).Children(func() {
						ui.Dynamic(func() {
							root := vs.Root.Get()
							if root != nil {
								opts := a.buildSDUIRenderOptions(pal, scope, pop.PluginID, pop.ViewID, ctxID, vs)
								uisdui.RenderNode(opts, root)
								return
							}
							if vs.Loading.Get() {
								ui.Text("Loading…").Style(s.FontSize(12), s.TextColor(pal.TextMuted))
								return
							}
							if errText := vs.LastErr.Get(); errText != "" {
								ui.Text(errText).Style(s.FontSize(12), s.TextColor(pal.Danger))
							}
						})
					})
				})
			})
		})
	})
}

// scheduleTopBarPluginRefreshDebounced coalesces rapid agent/tool/subagent
// lifecycle events before refreshing top-bar capsules and open popovers.
func (a *App) scheduleTopBarPluginRefreshDebounced() {
	if a == nil || a.Plugins == nil || a.Plugins.SafeMode() {
		return
	}
	if a.Win == nil {
		a.scheduleTopBarPluginRefresh()
		return
	}
	if a.pluginUI.topBarRefreshTimer != nil {
		a.pluginUI.topBarRefreshTimer.Reset(400 * time.Millisecond)
		return
	}
	a.pluginUI.topBarRefreshTimer = time.AfterFunc(400*time.Millisecond, func() {
		a.runOnUI(func() {
			a.pluginUI.topBarRefreshTimer = nil
			a.scheduleTopBarPluginRefresh()
		})
	})
}

// scheduleTopBarPluginRefresh bumps dynamic top-bar slot epoch and refreshes any
// active SlotTopBarRightActions contributions (and open plugin popover).
func (a *App) scheduleTopBarPluginRefresh() {
	if a == nil || a.Plugins == nil || a.Plugins.SafeMode() {
		return
	}
	a.pluginUI.slotEpoch++
	bundle := a.pluginBundle()
	if bundle != nil {
		for _, contrib := range bundle.Slots {
			if contrib.Enabled && contrib.SlotID == sdui.SlotTopBarRightActions {
				scope := "topbar-right:" + contrib.PluginID + ":" + string(contrib.SlotID)
				vs := a.pluginViewState(scope, contrib.PluginID, "slot:"+string(contrib.SlotID))
				a.refreshDynamicSlot(scope, contrib.PluginID, contrib.SlotID, a.ActiveThreadID, vs)
			}
		}
	}
	if a.pluginUI.popover.Open {
		a.refreshOpenPopover()
	}
}

func (a *App) refreshDynamicSlot(scope, pluginID string, slotID sdui.SlotID, contextID string, vs *uisdui.ViewState) {
	mgr := a.Plugins
	if mgr == nil || vs == nil {
		return
	}
	key := contextID + ":" + strconv.FormatInt(a.pluginUI.slotEpoch, 10)
	if a.pluginUI.slotCtxKey == nil {
		a.pluginUI.slotCtxKey = make(map[string]string)
	}
	if a.pluginUI.slotCtxKey[scope] == key {
		return
	}
	if a.Win == nil {
		a.pluginUI.slotCtxKey[scope] = key
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		if contrib, err := mgr.RenderSlot(ctx, pluginID, slotID, contextID); err == nil && contrib != nil && contrib.Enabled {
			root := contrib.Root
			vs.SetRootIfChanged(&root)
		}
		return
	}
	if a.pluginUI.slotInFlight == nil {
		a.pluginUI.slotInFlight = make(map[string]bool)
	}
	if a.pluginUI.slotQueued == nil {
		a.pluginUI.slotQueued = make(map[string]bool)
	}
	if a.pluginUI.slotInFlight[scope] {
		a.pluginUI.slotQueued[scope] = true
		return
	}
	a.pluginUI.slotCtxKey[scope] = key
	a.pluginUI.slotInFlight[scope] = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		contrib, err := mgr.RenderSlot(ctx, pluginID, slotID, contextID)
		a.runOnUI(func() {
			a.pluginUI.slotInFlight[scope] = false
			if err == nil && contrib != nil && contrib.Enabled {
				root := contrib.Root
				vs.SetRootIfChanged(&root)
			}
			if a.pluginUI.slotQueued[scope] {
				a.pluginUI.slotQueued[scope] = false
				a.refreshDynamicSlot(scope, pluginID, slotID, a.ActiveThreadID, vs)
			}
		})
	}()
}

func (a *App) buildSDUIRenderOptions(pal components.Palette, scopeKey, pluginID, viewID, contextID string, vs *uisdui.ViewState) uisdui.RenderOptions {
	var runOnUI func(func())
	if a.Win != nil {
		runOnUI = a.runOnUI
	}
	return uisdui.RenderOptions{
		Palette:      pal,
		Locale:       a.lang(),
		ScopeKey:     scopeKey,
		PluginID:     pluginID,
		ViewID:       viewID,
		State:        vs,
		MarkdownOpts: &a.MarkdownOpts,
		RetryLabel:   a.t("plugins.retry"),
		DisableLabel: a.t("plugins.disable"),
		CopyLabel:    a.t("diagram.copy"),
		RunOnUI:      runOnUI,
		OnAction: func(actionID string, vals map[string]any) {
			a.dispatchPluginUIEvent(vs, pluginID, viewID, actionID, contextID, vals)
		},
		OnOpenFile: func(path string, _ int) {
			a.openPluginPreviewPath(path)
		},
		OnPickFolder: func(title string, onPicked func(path string)) {
			a.pickFolderForSDUI(title, onPicked)
		},
		OnCopyText: func(text string) {
			a.writeClipboardText(text)
			a.toast(a.t("toast.copied"))
		},
		OnRetry: func() {
			a.reloadPluginView(scopeKey)
		},
		OnDisablePlugin: func(id string) {
			a.setPluginEnabledFromUI(id, false)
		},
	}
}

func (a *App) openPluginPreviewPath(rawPath string) {
	target := strings.TrimSpace(rawPath)
	if target == "" {
		return
	}
	root := a.activeWorkspaceRoot()
	absPath := target
	relPath := filepath.Base(target)
	if !filepath.IsAbs(absPath) && root != "" {
		absPath = filepath.Join(root, filepath.FromSlash(target))
		relPath = filepath.ToSlash(filepath.Clean(target))
	} else if root != "" {
		if rel, err := filepath.Rel(root, absPath); err == nil && filepath.IsLocal(rel) {
			relPath = filepath.ToSlash(rel)
		}
	}
	if st, err := os.Stat(absPath); err == nil && st.Mode().IsRegular() && !isSupportedImageExt(absPath) {
		a.OpenFileInPreviewPanel(absPath, relPath)
		return
	}
	a.openMarkdownLink(rawPath)
}

func (a *App) setPluginEnabledFromUI(pluginID string, enabled bool) {
	mgr := a.Plugins
	if mgr == nil || strings.TrimSpace(pluginID) == "" {
		return
	}
	run := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		return mgr.SetEnabled(ctx, pluginID, enabled)
	}
	if a.Win != nil {
		go func() {
			err := run()
			a.runOnUI(func() {
				if err != nil {
					a.toast(err.Error())
					return
				}
				a.RefreshPluginUI()
			})
		}()
		return
	}
	if err := run(); err != nil {
		a.toast(err.Error())
		return
	}
	a.RefreshPluginUI()
}

// renderPluginSlot mounts either a ui_patch slot override or all enabled plugin
// contributions targeting slotID. Renders zero nodes when no plugin targets slotID.
func (a *App) renderPluginSlot(pal components.Palette, slotID sdui.SlotID, scopePrefix, contextID string) {
	if a.Plugins == nil || a.Plugins.SafeMode() || sdui.IsProtectedSurface(string(slotID)) {
		return
	}
	if rep, pluginID, ok := a.pluginPatchEngine().SlotOverride(slotID); ok && rep != nil {
		scope := scopePrefix + ":override:" + pluginID + ":" + string(slotID)
		vs := a.pluginViewState(scope, pluginID, "slot:"+string(slotID))
		opts := a.buildSDUIRenderOptions(pal, scope, pluginID, "slot:"+string(slotID), contextID, vs)
		uisdui.RenderNode(opts, rep)
		return
	}
	bundle := a.pluginBundle()
	if bundle == nil || len(bundle.Slots) == 0 {
		return
	}
	var matching []sdui.SlotContribution
	for _, contrib := range bundle.Slots {
		if contrib.Enabled && contrib.SlotID == slotID {
			matching = append(matching, contrib)
		}
	}
	if len(matching) == 0 {
		return
	}
	for _, contrib := range matching {
		c := contrib
		scope := scopePrefix + ":" + c.PluginID + ":" + string(slotID)
		vs := a.pluginViewState(scope, c.PluginID, "slot:"+string(slotID))
		root := c.Root
		opts := a.buildSDUIRenderOptions(pal, scope, c.PluginID, "slot:"+string(slotID), contextID, vs)
		ui.Box().Key("slot-wrap-" + scope).Style(s.Width(s.Fill)).Children(func() {
			uisdui.RenderNode(opts, &root)
		})
	}
}

// topBarPluginStripKey returns a comparable key that only changes when the set
// of enabled top-bar plugins, bundle revision, safe-mode state, or locale changes.
// Live session refreshes (tabsRev) leave this key unchanged so top-bar plugin
// capsules and their hover/pinned popovers never remount or flicker.
func (a *App) topBarPluginStripKey() string {
	_ = a.sig.tabsRev.Get()
	loc := a.sig.locale.Get()
	if a.Plugins == nil || a.Plugins.SafeMode() {
		return "off|" + loc
	}
	bundle := a.pluginBundle()
	if bundle == nil {
		return "nil|" + loc
	}
	var sb strings.Builder
	sb.WriteString(strconv.FormatInt(bundle.Revision, 10))
	sb.WriteByte('|')
	sb.WriteString(loc)
	for _, contrib := range bundle.Slots {
		if contrib.Enabled && contrib.SlotID == sdui.SlotTopBarRightActions {
			sb.WriteByte('|')
			sb.WriteString(contrib.PluginID)
		}
	}
	return sb.String()
}

func (a *App) renderPluginSlotInline(pal components.Palette, slotID sdui.SlotID, scopePrefix, contextID string) {
	if a.Plugins == nil || a.Plugins.SafeMode() || sdui.IsProtectedSurface(string(slotID)) {
		return
	}
	bundle := a.pluginBundle()
	if bundle == nil || len(bundle.Slots) == 0 {
		return
	}
	var matching []sdui.SlotContribution
	for _, contrib := range bundle.Slots {
		if contrib.Enabled && contrib.SlotID == slotID {
			matching = append(matching, contrib)
		}
	}
	if len(matching) == 0 {
		return
	}

	renderItem := func(c sdui.SlotContribution) {
		scope := scopePrefix + ":" + c.PluginID + ":" + string(slotID)
		vs := a.pluginViewState(scope, c.PluginID, "slot:"+string(slotID))
		cur := vs.Root.Peek()
		if cur == nil {
			root := c.Root
			vs.SetRootIfChanged(&root)
			cur = vs.Root.Peek()
		}
		if slotID == sdui.SlotTopBarRightActions || (cur != nil && strings.HasPrefix(cur.ID, "err-boundary-")) {
			a.refreshDynamicSlot(scope, c.PluginID, slotID, contextID, vs)
		}
		opts := a.buildSDUIRenderOptions(pal, scope, c.PluginID, "slot:"+string(slotID), contextID, vs)
		ui.Row().Key("slot-inline-"+scope).Style(s.Align(s.Center), s.Gap(2), s.NoShrink(true)).Children(func() {
			ui.Dynamic(func() {
				root := vs.Root.Get()
				if root == nil {
					fallback := c.Root
					root = &fallback
				}
				uisdui.RenderNode(opts, root)
			})
		})
	}

	// Render top-bar status telemetry plugins as borderless inline metrics with
	// subtle vertical hairlines directly on the top bar (no outer box/border).
	// Higher-priority plugins claim their metric_key identifiers so overlapping
	// segments (e.g. duplicate "1 运行" pills) from lower-priority plugins are
	// automatically deduplicated while preserving standalone single-plugin UX.
	if slotID == sdui.SlotTopBarRightActions {
		type topbarSlotEntry struct {
			contrib sdui.SlotContribution
			scope   string
			vs      *uisdui.ViewState
			opts    uisdui.RenderOptions
		}
		entries := make([]topbarSlotEntry, 0, len(matching))
		pinnedSig := a.ensurePluginPopoverPinnedSig()
		locale := a.lang()
		for _, c := range matching {
			contrib := c
			scope := scopePrefix + ":" + contrib.PluginID + ":" + string(slotID)
			vs := a.pluginViewState(scope, contrib.PluginID, "slot:"+string(slotID))
			if vs.Root.Peek() == nil {
				root := contrib.Root
				vs.SetRootIfChanged(&root)
			}
			a.refreshDynamicSlot(scope, contrib.PluginID, slotID, contextID, vs)
			pluginIDCopy := contrib.PluginID
			viewIDCopy := "slot:" + string(slotID)
			opts := a.buildSDUIRenderOptions(pal, scope, pluginIDCopy, viewIDCopy, contextID, vs)
			opts.IsCapsuleActive = func() bool {
				return pinnedSig.Get() == pluginIDCopy
			}
			opts.OnCapsuleHover = func(actionID string, hovered bool) {
				a.handleTopBarCapsuleHover(vs, pluginIDCopy, viewIDCopy, actionID, a.ActiveThreadID, hovered)
			}
			opts.OnAction = func(actionID string, vals map[string]any) {
				a.handleTopBarCapsuleClick(vs, pluginIDCopy, viewIDCopy, actionID, a.ActiveThreadID, vals)
			}
			entries = append(entries, topbarSlotEntry{
				contrib: contrib,
				scope:   scope,
				vs:      vs,
				opts:    opts,
			})
		}

		resolveRoot := func(e topbarSlotEntry) *sdui.UINode {
			root := e.vs.Root.Get()
			if root == nil {
				fallback := e.contrib.Root
				root = &fallback
			}
			return root
		}

		stripEl := ui.Row().Key("topbar-plugin-strip-"+scopePrefix).Style(
			s.Height(26),
			s.Align(s.Center),
			s.Gap(2),
			s.NoShrink(true),
		)
		a.pluginUI.topBarStripEl = stripEl
		ui.Effect(func() {
			_ = stripEl.Size().Get()
			_ = a.sig.rightPanelVisible.Get()
			_ = a.sig.sidebarHidden.Get()
			_ = a.sig.sidebarWidth.Get()
			a.syncTopBarStripBounds()
		})
		lastCtxID := a.ActiveThreadID
		ui.Effect(func() {
			_ = a.sig.tabsRev.Get()
			curCtx := a.ActiveThreadID
			if curCtx == lastCtxID {
				return
			}
			lastCtxID = curCtx
			for _, e := range entries {
				a.refreshDynamicSlot(e.scope, e.contrib.PluginID, slotID, curCtx, e.vs)
			}
		})
		type upstreamSlotState struct {
			hasVisiblePrev bool
			claimedKey     string
		}
		stripEl.Children(func() {
			for i := range entries {
				idx := i
				entry := entries[idx]
				// Memoize upstream visibility & claimed metric keys so updating an
				// earlier capsule's value (e.g. live-tasks) never tears down sibling
				// capsules to its right or cancels their hover previews.
				upstream := ui.NewMemo(func() upstreamSlotState {
					claimed := map[string]bool{}
					hasVisiblePrev := false
					for j := 0; j < idx; j++ {
						prevRoot := resolveRoot(entries[j])
						if uisdui.IsTopBarSlotHidden(entries[j].contrib.PluginID, prevRoot, locale, claimed) {
							continue
						}
						hasVisiblePrev = true
						uisdui.CollectTopBarClaimedMetrics(entries[j].contrib.PluginID, prevRoot, locale, claimed)
					}
					if len(claimed) == 0 {
						return upstreamSlotState{hasVisiblePrev: hasVisiblePrev}
					}
					keys := make([]string, 0, len(claimed))
					for k := range claimed {
						keys = append(keys, k)
					}
					sort.Strings(keys)
					return upstreamSlotState{
						hasVisiblePrev: hasVisiblePrev,
						claimedKey:     strings.Join(keys, ","),
					}
				})
				ui.Dynamic(func() {
					pid := entry.contrib.PluginID
					// MyGo skips OnHover(false) when a hovered node is torn down during
					// a reactive metric update; clear popoverHoverTriggerID on cleanup so
					// background capsule refreshes never strand an unpinned hover preview.
					ui.OnCleanup(func() {
						if a.pluginUI.popoverHoverTriggerID == pid {
							a.pluginUI.popoverHoverTriggerID = ""
							if a.pluginUI.popover.Open && !a.isPluginPopoverPinned() {
								a.schedulePluginPopoverHoverClose()
							}
						}
					})
					up := upstream.Get()
					var claimed map[string]bool
					if up.claimedKey != "" {
						parts := strings.Split(up.claimedKey, ",")
						claimed = make(map[string]bool, len(parts))
						for _, k := range parts {
							claimed[k] = true
						}
					}
					root := resolveRoot(entry)
					if uisdui.IsTopBarSlotHidden(entry.contrib.PluginID, root, locale, claimed) {
						return
					}
					renderOpts := entry.opts
					if len(claimed) > 0 {
						renderOpts.ClaimedMetrics = claimed
					}
					ui.Row().Key("slot-inline-"+entry.scope).Style(s.Align(s.Center), s.Gap(2), s.NoShrink(true)).Children(func() {
						if up.hasVisiblePrev {
							ui.Box().Key("topbar-plugin-sep-"+entry.contrib.PluginID).Style(
								s.Width(1),
								s.Height(11),
								s.Background(pal.Border),
								s.NoShrink(true),
							)
						}
						uisdui.RenderNode(renderOpts, root)
					})
				})
			}
		})
		return
	}

	for _, c := range matching {
		renderItem(c)
	}
}

const desktopPluginID = "mycode-remote-view"

// HandleDesktopNotice refreshes a mounted settings panel on a peer transition.
// The notification never carries a window title, access token or input data.
func (a *App) HandleDesktopNotice(pluginID, title, body string, _ sdui.Tone) {
	if pluginID != desktopPluginID || title != "remote-desktop" {
		return
	}
	a.postOnUI(func() {
		// Also expire the indicator if the sidecar exits without a final notice.
		if t := a.pluginUI.desktopTimer; t != nil {
			t.Stop()
			a.pluginUI.desktopTimer = nil
		}
		if body != "" && a.Win != nil {
			var timer *time.Timer
			timer = time.AfterFunc(25*time.Second, func() {
				a.postOnUI(func() {
					if a.pluginUI.desktopTimer == timer {
						a.pluginUI.desktopTimer = nil
						a.updateDesktopPeer("")
					}
				})
			})
			a.pluginUI.desktopTimer = timer
		}
		a.updateDesktopPeer(body)
	})
}

func (a *App) desktopPeer() *ui.Signal[string] {
	if a.pluginUI.desktopPeer == nil {
		a.pluginUI.desktopPeer = ui.NewSignal("")
	}
	return a.pluginUI.desktopPeer
}

func (a *App) updateDesktopPeer(body string) {
	peer := a.desktopPeer()
	if peer.Peek() == body {
		return
	}
	peer.Set(body)
	if body != "" {
		a.toast(a.t("remoteDesktop.connected") + " · " + body)
	}
	for key, vs := range a.pluginUI.views {
		if vs != nil && vs.PluginID == desktopPluginID && vs.ViewID == "settings:remote_view" {
			a.reloadPluginView(key)
		}
	}
}

func (a *App) renderDesktopIndicator(pal components.Palette) {
	ui.DynamicOn(a.desktopPeer().Get, func(peer string) {
		if peer == "" {
			return
		}
		label := a.t("remoteDesktop.stop")
		components.IconButton(pal, label, icons.screenCast, true).Key("remote-desktop-stop").
			Style(s.TextColor(pal.Danger)).Tooltip(label + " · " + peer).OnClick(func() {
			a.dispatchPluginUIEvent(nil, desktopPluginID, "settings:remote_view", "stop", "", nil)
		})
	})
}
