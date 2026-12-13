package mycodeui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"mycode/internal/agent"
	"mycode/internal/components"
	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	uisdui "mycode/internal/ui/sdui"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type pluginUIState struct {
	bundle             *sdui.UIManifestBundle
	patches            *uisdui.PatchEngine
	installed          []plugin.InstalledPlugin
	catalog            []plugin.CatalogEntry
	safeMode           bool
	snapshotLoaded     bool
	refreshInFlight    bool
	refreshQueued      bool
	views              map[string]*uisdui.ViewState
	loadedRev          map[string]int64
	activeInspectorKey string // "" = built-in Changes panel, else "plugin:<pluginID>:<panelID>"
	activeSettingsKey  string // "" = built-in Settings section, else "plugin:<pluginID>:<tabID>"
	center             *pluginCenterState
	mentions           map[string]*mentionTabState
	toolViews          map[string]*toolRenderEntry
}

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
		a.pluginUI.loadedRev = nil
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
		a.pluginUI.loadedRev = make(map[string]int64)
		a.pluginUI.toolViews = nil
		a.pluginUI.mentions = nil
		// Reset active plugin inspector/settings keys if the plugin was disabled/uninstalled.
		if a.pluginUI.activeInspectorKey != "" && a.findInspectorPanelByKey(a.pluginUI.activeInspectorKey) == nil {
			a.pluginUI.activeInspectorKey = ""
		}
		if a.pluginUI.activeSettingsKey != "" && a.findSettingsTabByKey(a.pluginUI.activeSettingsKey) == nil {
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
	apply(bundle, installed, catalog, mgr.SafeMode())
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
	if vs, ok := a.pluginUI.views[scopeKey]; ok && vs.PluginID == pluginID && vs.ViewID == viewID {
		return vs
	}
	vs := uisdui.NewViewState(scopeKey, pluginID, viewID)
	a.pluginUI.views[scopeKey] = vs
	return vs
}

func (a *App) ensurePluginViewLoaded(scopeKey, pluginID, viewID string, fetch func(ctx context.Context) (*sdui.UIResponse, error)) *uisdui.ViewState {
	vs := a.pluginViewState(scopeKey, pluginID, viewID)
	var curRev int64
	if b := a.pluginBundle(); b != nil {
		curRev = b.Revision
	}
	if a.pluginUI.loadedRev == nil {
		a.pluginUI.loadedRev = make(map[string]int64)
	}
	if prevRev, ok := a.pluginUI.loadedRev[scopeKey]; ok && prevRev == curRev {
		return vs
	}
	a.pluginUI.loadedRev[scopeKey] = curRev

	applyResp := func(resp *sdui.UIResponse, err error) {
		vs.Loading.Set(false)
		if err != nil {
			vs.LastErr.Set(err.Error())
			return
		}
		if resp != nil {
			_ = vs.ApplyResponse(resp)
			a.applyPluginUIHostActions(resp)
		}
	}

	if a.Win != nil {
		vs.Loading.Set(true)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer cancel()
			resp, err := fetch(ctx)
			a.runOnUI(func() {
				applyResp(resp, err)
			})
		}()
		return vs
	}

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	resp, err := fetch(ctx)
	applyResp(resp, err)
	return vs
}

func (a *App) reloadPluginView(scopeKey string) {
	if a.pluginUI.loadedRev != nil {
		delete(a.pluginUI.loadedRev, scopeKey)
	}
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
	if a.Win != nil {
		a.runOnUI(apply)
		return
	}
	apply()
}

func (a *App) dispatchPluginUIEvent(vs *uisdui.ViewState, pluginID, viewID, actionID, contextID string, formValues map[string]any) {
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
			a.toast(err.Error())
			return
		}
		if resp == nil {
			return
		}
		if vs != nil {
			_ = vs.ApplyResponse(resp)
		}
		a.applyPluginUIHostActions(resp)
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

func (a *App) applyPluginUIHostActions(resp *sdui.UIResponse) {
	if resp == nil {
		return
	}
	if resp.Toast != nil && strings.TrimSpace(resp.Toast.Text) != "" {
		a.toast(strings.TrimSpace(resp.Toast.Text))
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
		a.OpenPluginTab(pt.PluginID, pt.Route)
	}
	if insp := resp.OpenInspector; insp != nil && strings.TrimSpace(insp.PanelID) != "" {
		a.OpenPluginInspector(insp.PluginID, insp.PanelID)
	}
	if rawURL := strings.TrimSpace(resp.OpenExternalURL); strings.HasPrefix(rawURL, "http://") || strings.HasPrefix(rawURL, "https://") {
		if a.openURLFunc != nil {
			a.openURLFunc(rawURL)
		}
	}
	if len(resp.RefreshHost) > 0 {
		a.RefreshPluginUI()
	}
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

func (a *App) renderPluginSlotInline(pal components.Palette, slotID sdui.SlotID, scopePrefix, contextID string) {
	if a.Plugins == nil || a.Plugins.SafeMode() || sdui.IsProtectedSurface(string(slotID)) {
		return
	}
	bundle := a.pluginBundle()
	if bundle == nil || len(bundle.Slots) == 0 {
		return
	}
	for _, contrib := range bundle.Slots {
		if !contrib.Enabled || contrib.SlotID != slotID {
			continue
		}
		c := contrib
		scope := scopePrefix + ":" + c.PluginID + ":" + string(slotID)
		vs := a.pluginViewState(scope, c.PluginID, "slot:"+string(slotID))
		root := c.Root
		opts := a.buildSDUIRenderOptions(pal, scope, c.PluginID, "slot:"+string(slotID), contextID, vs)
		ui.Row().Key("slot-inline-"+scope).Style(s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
			uisdui.RenderNode(opts, &root)
		})
	}
}
