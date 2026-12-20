package pluginhost

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"

	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
)

const (
	hostDynamicPatchesCollection = hostReservedCollectionPrefix + "ui_patches"
	hostDynamicPatchesKey        = "dynamic"
)

type cachedDynamicPatches struct {
	Version       string         `json:"version,omitempty"`
	ArchiveDigest string         `json:"archive_digest,omitempty"`
	Patches       []sdui.UIPatch `json:"patches"`
}

// BuildUIManifest aggregates pages, right-hand inspector panels, settings tabs,
// rendered slots, validated UI patches, and merged theme overrides across all
// enabled plugins with deterministic sorting and per-plugin error isolation.
func (m *Manager) BuildUIManifest(ctx context.Context, patchesEnabled bool) (*sdui.UIManifestBundle, error) {
	rev := m.uiRevision.Load()
	bundle := &sdui.UIManifestBundle{
		Revision:        rev,
		Pages:           []sdui.PageDeclaration{},
		InspectorPanels: []sdui.InspectorPanelDeclaration{},
		Settings:        []sdui.SettingsTabDeclaration{},
		SidebarSections: []sdui.SidebarSectionDeclaration{},
		Slots:           []sdui.SlotContribution{},
		Patches:         []sdui.UIPatch{},
	}
	if m.SafeMode() || !m.allowsUI() {
		return bundle, nil
	}

	m.mu.RLock()
	active := make([]plugin.InstalledPlugin, 0, len(m.installed))
	for _, pl := range m.installed {
		if pl.Enabled && isActivatableState(pl.State) {
			active = append(active, cloneInstalled(pl))
		}
	}
	m.mu.RUnlock()

	sort.Slice(active, func(i, j int) bool { return active[i].ID < active[j].ID })

	type slotTask struct {
		pl   plugin.InstalledPlugin
		decl sdui.SlotDeclaration
	}
	var slotTasks []slotTask

	for _, pl := range active {
		canSlot := hasPermission(&pl, plugin.PermUISlot)
		canPatch := hasPermission(&pl, plugin.PermUIPatch)
		canTheme := hasPermission(&pl, plugin.PermUITheme)

		if canSlot {
			for _, page := range pl.Manifest.Pages {
				if sdui.IsProtectedSurface(page.ID) || sdui.IsProtectedSurface(page.Route) {
					m.appendLog(pl.ID, "warn", fmt.Sprintf("dropped page %q targeting protected surface", page.ID))
					continue
				}
				page.PluginID = pl.ID
				bundle.Pages = append(bundle.Pages, page)
			}
			for _, panel := range pl.Manifest.InspectorPanels {
				if sdui.IsProtectedSurface(panel.ID) {
					m.appendLog(pl.ID, "warn", fmt.Sprintf("dropped inspector panel %q targeting protected surface", panel.ID))
					continue
				}
				panel.PluginID = pl.ID
				bundle.InspectorPanels = append(bundle.InspectorPanels, panel)
			}
			for _, tab := range pl.Manifest.SettingsTabs {
				if sdui.IsProtectedSurface(tab.ID) {
					continue
				}
				tab.PluginID = pl.ID
				bundle.Settings = append(bundle.Settings, tab)
			}
			for _, sec := range pl.Manifest.SidebarSections {
				if strings.TrimSpace(sec.ID) == "" || sdui.IsProtectedSurface(sec.ID) || sdui.IsProtectedSurface(sec.ManageRoute) || sdui.IsProtectedSurface(sec.AddViewID) || sdui.IsProtectedSurface(sec.ItemsViewID) {
					m.appendLog(pl.ID, "warn", fmt.Sprintf("dropped sidebar section %q targeting invalid or protected surface", sec.ID))
					continue
				}
				sec.PluginID = pl.ID
				bundle.SidebarSections = append(bundle.SidebarSections, sec)
			}
			for _, slotDecl := range pl.Manifest.Slots {
				if sdui.IsProtectedSurface(string(slotDecl.SlotID)) {
					m.appendLog(pl.ID, "warn", fmt.Sprintf("dropped slot %q targeting protected surface", slotDecl.SlotID))
					continue
				}
				if isSlotDisabled(pl.DisabledSlotIDs, slotDecl.SlotID) {
					continue
				}
				slotTasks = append(slotTasks, slotTask{pl: pl, decl: slotDecl})
			}
		}

		if patchesEnabled && (canPatch || canTheme) {
			rawPatches := make([]sdui.UIPatch, 0, len(pl.Manifest.Patches))
			rawPatches = append(rawPatches, pl.Manifest.Patches...)
			if dynPatches, err := m.fetchDynamicPatches(ctx, &pl); err != nil {
				m.appendLog(pl.ID, "warn", fmt.Sprintf("get_ui_patches failed: %v", err))
			} else if len(dynPatches) > 0 {
				rawPatches = append(rawPatches, dynPatches...)
			}

			for _, p := range rawPatches {
				p.PluginID = pl.ID
				if p.Op == sdui.PatchOverrideTheme {
					if !canTheme {
						m.appendLog(pl.ID, "warn", fmt.Sprintf("dropped theme patch %q: missing %s", p.ID, plugin.PermUITheme))
						continue
					}
				} else if !canPatch {
					m.appendLog(pl.ID, "warn", fmt.Sprintf("dropped patch %q: missing %s", p.ID, plugin.PermUIPatch))
					continue
				}
				if err := sdui.ValidatePatch(p); err != nil {
					m.appendLog(pl.ID, "warn", fmt.Sprintf("rejected invalid patch %q: %v", p.ID, err))
					continue
				}
				if isPatchDisabled(pl.DisabledPatchIDs, p.ID) {
					p.Enabled = false
				}
				bundle.Patches = append(bundle.Patches, p)
			}
		}
	}

	if len(slotTasks) > 0 {
		rendered := make([]sdui.SlotContribution, len(slotTasks))
		renderOne := func(idx int) {
			task := slotTasks[idx]
			contrib, err := m.renderSlotInternal(ctx, &task.pl, task.decl, "")
			if err != nil {
				m.appendLog(task.pl.ID, "error", fmt.Sprintf("slot %s render failed: %v", task.decl.SlotID, err))
				contrib = &sdui.SlotContribution{
					PluginID: task.pl.ID,
					SlotID:   task.decl.SlotID,
					Title:    task.decl.Title,
					Priority: task.decl.Priority,
					Enabled:  true,
					Root:     isolatedErrorCard(task.pl.ID, string(task.decl.SlotID), err),
				}
			}
			rendered[idx] = *contrib
		}
		if len(slotTasks) == 1 {
			renderOne(0)
		} else {
			workers := min(len(slotTasks), 6)
			jobs := make(chan int, len(slotTasks))
			for i := range slotTasks {
				jobs <- i
			}
			close(jobs)
			var wg sync.WaitGroup
			wg.Add(workers)
			for range workers {
				go func() {
					defer wg.Done()
					for idx := range jobs {
						renderOne(idx)
					}
				}()
			}
			wg.Wait()
		}
		bundle.Slots = append(bundle.Slots, rendered...)
	}

	sort.SliceStable(bundle.Pages, func(i, j int) bool {
		if bundle.Pages[i].Priority != bundle.Pages[j].Priority {
			return bundle.Pages[i].Priority < bundle.Pages[j].Priority
		}
		return bundle.Pages[i].ID < bundle.Pages[j].ID
	})
	sort.SliceStable(bundle.InspectorPanels, func(i, j int) bool {
		if bundle.InspectorPanels[i].Priority != bundle.InspectorPanels[j].Priority {
			return bundle.InspectorPanels[i].Priority < bundle.InspectorPanels[j].Priority
		}
		return bundle.InspectorPanels[i].ID < bundle.InspectorPanels[j].ID
	})
	sort.SliceStable(bundle.Settings, func(i, j int) bool {
		if bundle.Settings[i].Priority != bundle.Settings[j].Priority {
			return bundle.Settings[i].Priority < bundle.Settings[j].Priority
		}
		return bundle.Settings[i].ID < bundle.Settings[j].ID
	})
	sort.SliceStable(bundle.SidebarSections, func(i, j int) bool {
		if bundle.SidebarSections[i].Priority != bundle.SidebarSections[j].Priority {
			return bundle.SidebarSections[i].Priority < bundle.SidebarSections[j].Priority
		}
		if bundle.SidebarSections[i].PluginID != bundle.SidebarSections[j].PluginID {
			return bundle.SidebarSections[i].PluginID < bundle.SidebarSections[j].PluginID
		}
		return bundle.SidebarSections[i].ID < bundle.SidebarSections[j].ID
	})
	sort.SliceStable(bundle.Slots, func(i, j int) bool {
		if bundle.Slots[i].Priority != bundle.Slots[j].Priority {
			return bundle.Slots[i].Priority < bundle.Slots[j].Priority
		}
		if bundle.Slots[i].PluginID != bundle.Slots[j].PluginID {
			return bundle.Slots[i].PluginID < bundle.Slots[j].PluginID
		}
		return bundle.Slots[i].SlotID < bundle.Slots[j].SlotID
	})
	sort.SliceStable(bundle.Patches, func(i, j int) bool {
		if bundle.Patches[i].Priority != bundle.Patches[j].Priority {
			return bundle.Patches[i].Priority < bundle.Patches[j].Priority
		}
		if bundle.Patches[i].PluginID != bundle.Patches[j].PluginID {
			return bundle.Patches[i].PluginID < bundle.Patches[j].PluginID
		}
		return bundle.Patches[i].ID < bundle.Patches[j].ID
	})

	if patchesEnabled {
		bundle.Theme = mergeThemeOverrides(bundle.Patches)
	}
	return bundle, nil
}

// RenderPage renders a full-pane plugin tab page with isolated error fallback.
func (m *Manager) RenderPage(ctx context.Context, pluginID, route string) (*sdui.UIResponse, error) {
	if sdui.IsProtectedSurface(route) {
		return nil, fmt.Errorf("%w: route %q targets protected security surface", plugin.ErrPermissionDenied, route)
	}
	pl, err := m.getActivePlugin(pluginID)
	if err != nil {
		return nil, err
	}
	if !hasPermission(pl, plugin.PermUISlot) {
		return nil, fmt.Errorf("%w: plugin %q lacks %s", plugin.ErrPermissionDenied, pluginID, plugin.PermUISlot)
	}
	req := ViewRequest{ViewID: "page:" + route, Kind: "page", Route: route}
	return m.renderGuardedView(ctx, pl, req)
}

// RenderInspectorPanel renders a plugin panel hosted in the right-hand Inspector.
func (m *Manager) RenderInspectorPanel(ctx context.Context, pluginID, panelID, contextID string) (*sdui.UIResponse, error) {
	if sdui.IsProtectedSurface(panelID) {
		return nil, fmt.Errorf("%w: panel %q targets protected security surface", plugin.ErrPermissionDenied, panelID)
	}
	pl, err := m.getActivePlugin(pluginID)
	if err != nil {
		return nil, err
	}
	if !hasPermission(pl, plugin.PermUISlot) {
		return nil, fmt.Errorf("%w: plugin %q lacks %s", plugin.ErrPermissionDenied, pluginID, plugin.PermUISlot)
	}
	req := ViewRequest{ViewID: "inspector:" + panelID, Kind: "inspector", PanelID: panelID, ContextID: contextID}
	return m.renderGuardedView(ctx, pl, req)
}

// RenderSidebarView renders a dynamic sidebar section item list for a plugin.
func (m *Manager) RenderSidebarView(ctx context.Context, pluginID, viewID, contextID string) (*sdui.UIResponse, error) {
	norm := strings.TrimSpace(viewID)
	if norm == "" {
		norm = "sidebar_items:default"
	}
	if sdui.IsProtectedSurface(norm) {
		return nil, fmt.Errorf("%w: sidebar view %q targets protected security surface", plugin.ErrPermissionDenied, norm)
	}
	pl, err := m.getActivePlugin(pluginID)
	if err != nil {
		return nil, err
	}
	if !hasPermission(pl, plugin.PermUISlot) {
		return nil, fmt.Errorf("%w: plugin %q lacks %s", plugin.ErrPermissionDenied, pluginID, plugin.PermUISlot)
	}
	req := ViewRequest{ViewID: norm, Kind: "sidebar_section", Route: norm, ContextID: contextID}
	return m.renderGuardedView(ctx, pl, req)
}

// RenderPopover renders a floating plugin popover view with isolated error fallback.
func (m *Manager) RenderPopover(ctx context.Context, pluginID, viewID, contextID string) (*sdui.UIResponse, error) {
	norm := strings.TrimSpace(viewID)
	if norm == "" {
		norm = "popover:default"
	}
	if sdui.IsProtectedSurface(norm) {
		return nil, fmt.Errorf("%w: popover %q targets protected security surface", plugin.ErrPermissionDenied, norm)
	}
	pl, err := m.getActivePlugin(pluginID)
	if err != nil {
		return nil, err
	}
	if !hasPermission(pl, plugin.PermUISlot) {
		return nil, fmt.Errorf("%w: plugin %q lacks %s", plugin.ErrPermissionDenied, pluginID, plugin.PermUISlot)
	}
	req := ViewRequest{ViewID: norm, Kind: "popover", Route: norm, ContextID: contextID}
	return m.renderGuardedView(ctx, pl, req)
}

// RenderSettingsTab renders a plugin settings tab inside Settings' right-hand column.
func (m *Manager) RenderSettingsTab(ctx context.Context, pluginID, tabID string) (*sdui.UIResponse, error) {
	if sdui.IsProtectedSurface(tabID) {
		return nil, fmt.Errorf("%w: settings tab %q targets protected security surface", plugin.ErrPermissionDenied, tabID)
	}
	pl, err := m.getActivePlugin(pluginID)
	if err != nil {
		return nil, err
	}
	if !hasPermission(pl, plugin.PermUISlot) {
		return nil, fmt.Errorf("%w: plugin %q lacks %s", plugin.ErrPermissionDenied, pluginID, plugin.PermUISlot)
	}
	req := ViewRequest{ViewID: "settings:" + tabID, Kind: "settings", Route: tabID}
	return m.renderGuardedView(ctx, pl, req)
}

// RenderSlot renders a single plugin's contribution for slotID with isolated error fallback.
func (m *Manager) RenderSlot(ctx context.Context, pluginID string, slotID sdui.SlotID, contextID string) (*sdui.SlotContribution, error) {
	if sdui.IsProtectedSurface(string(slotID)) {
		return nil, fmt.Errorf("%w: slot %q targets protected security surface", plugin.ErrPermissionDenied, slotID)
	}
	pl, err := m.getActivePlugin(pluginID)
	if err != nil {
		return nil, err
	}
	if !hasPermission(pl, plugin.PermUISlot) {
		return nil, fmt.Errorf("%w: plugin %q lacks %s", plugin.ErrPermissionDenied, pluginID, plugin.PermUISlot)
	}
	if isSlotDisabled(pl.DisabledSlotIDs, slotID) {
		return &sdui.SlotContribution{PluginID: pluginID, SlotID: slotID, Enabled: false}, nil
	}
	decl := sdui.SlotDeclaration{SlotID: slotID}
	for _, d := range pl.Manifest.Slots {
		if d.SlotID == slotID {
			decl = d
			break
		}
	}
	contrib, err := m.renderSlotInternal(ctx, pl, decl, contextID)
	if err != nil {
		m.appendLog(pluginID, "error", fmt.Sprintf("render slot %s failed: %v", slotID, err))
		return &sdui.SlotContribution{
			PluginID: pluginID,
			SlotID:   slotID,
			Title:    decl.Title,
			Priority: decl.Priority,
			Enabled:  true,
			Root:     isolatedErrorCard(pluginID, string(slotID), err),
		}, nil
	}
	return contrib, nil
}

// DispatchUIEvent routes an interactive Arc SDUI event to the owning plugin.
func (m *Manager) DispatchUIEvent(ctx context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
	if strings.TrimSpace(ev.PluginID) == "" {
		return nil, fmt.Errorf("%w: plugin_id is required", plugin.ErrInvalidInput)
	}
	if sdui.IsProtectedSurface(ev.ViewID) || sdui.IsProtectedSurface(ev.ActionID) {
		return nil, fmt.Errorf("%w: event targets protected security surface", plugin.ErrPermissionDenied)
	}
	pl, err := m.getActivePlugin(ev.PluginID)
	if err != nil {
		return nil, err
	}
	if !hasPermission(pl, plugin.PermUISlot) && !hasPermission(pl, plugin.PermUIPatch) {
		return nil, fmt.Errorf("%w: plugin %q lacks UI permissions", plugin.ErrPermissionDenied, ev.PluginID)
	}
	// A running sidecar's plugin.init reflects the grants at startup. Check
	// the current policy again before letting the local panel scan or capture.
	if pl.ID == "mycode-remote-view" && (strings.HasPrefix(ev.ActionID, "enable-click:") || strings.HasPrefix(ev.ActionID, "request-input:")) && !hasPermission(pl, plugin.PermScreenInput) {
		return nil, fmt.Errorf("%w: desktop screen input grant required", plugin.ErrPermissionDenied)
	}
	if pl.ID == "mycode-remote-view" && (m.role != plugin.RoleDesktop || !hasPermission(pl, plugin.PermScreenCapture)) {
		return nil, fmt.Errorf("%w: desktop screen capture grant required", plugin.ErrPermissionDenied)
	}

	var resp *sdui.UIResponse
	if h := m.getInProcess(pl.ID); h != nil {
		if h.HandleEvent == nil {
			return &sdui.UIResponse{}, nil
		}
		resp, err = h.HandleEvent(ctx, ev)
	} else {
		switch pl.Manifest.Runtime {
		case plugin.RuntimeWasm:
			resp, err = m.wasm.HandleUIEvent(ctx, pl.ID, ev)
		case plugin.RuntimeSidecar:
			proc, ok := m.sidecars.Get(pl.ID)
			if !ok {
				return nil, fmt.Errorf("%w: sidecar %q", ErrPluginNotRunning, pl.ID)
			}
			resp, err = proc.HandleUIEvent(ctx, ev)
		default:
			return &sdui.UIResponse{}, nil
		}
	}
	if err != nil {
		return nil, err
	}
	if err := validateUIResponse(resp); err != nil {
		return nil, err
	}
	if pl.Manifest.Runtime == plugin.RuntimeSidecar && (hasPermission(pl, plugin.PermUIPatch) || hasPermission(pl, plugin.PermUITheme)) {
		// Refresh persisted dynamic patches while the sidecar is already awake so
		// future cold starts can apply them without eagerly waking the sidecar.
		_, _ = m.fetchDynamicPatches(ctx, pl)
	}
	if resp != nil {
		for _, target := range resp.RefreshHost {
			switch target {
			case "patches", "theme", "ui_manifest", "manifest", "plugins", "all", "*":
				m.bumpUIRevision()
				return resp, nil
			}
		}
	}
	return resp, nil
}

func (m *Manager) renderGuardedView(ctx context.Context, pl *plugin.InstalledPlugin, req ViewRequest) (*sdui.UIResponse, error) {
	resp, err := m.dispatchRenderView(ctx, pl, req)
	if err != nil {
		m.appendLog(pl.ID, "error", fmt.Sprintf("render %s failed: %v", req.ViewID, err))
		card := isolatedErrorCard(pl.ID, req.ViewID, err)
		return &sdui.UIResponse{Root: &card}, nil
	}
	if err := validateUIResponse(resp); err != nil {
		m.appendLog(pl.ID, "error", fmt.Sprintf("render %s rejected by SDUI validator: %v", req.ViewID, err))
		card := isolatedErrorCard(pl.ID, req.ViewID, err)
		return &sdui.UIResponse{Root: &card}, nil
	}
	return resp, nil
}

func (m *Manager) renderSlotInternal(ctx context.Context, pl *plugin.InstalledPlugin, decl sdui.SlotDeclaration, contextID string) (*sdui.SlotContribution, error) {
	req := ViewRequest{
		ViewID:    "slot:" + string(decl.SlotID),
		Kind:      "slot",
		SlotID:    decl.SlotID,
		ContextID: contextID,
	}
	resp, err := m.dispatchRenderView(ctx, pl, req)
	if err != nil {
		return nil, err
	}
	if resp == nil || resp.Root == nil {
		return &sdui.SlotContribution{
			PluginID: pl.ID,
			SlotID:   decl.SlotID,
			Title:    decl.Title,
			Priority: decl.Priority,
			Enabled:  true,
			Root:     sdui.UINode{ID: "empty-" + pl.ID, Kind: sdui.NodeSpacer},
		}, nil
	}
	if err := sdui.ValidateTree(resp.Root); err != nil {
		return nil, err
	}
	return &sdui.SlotContribution{
		PluginID: pl.ID,
		SlotID:   decl.SlotID,
		Title:    decl.Title,
		Priority: decl.Priority,
		Enabled:  true,
		Root:     *resp.Root,
	}, nil
}

func (m *Manager) dispatchRenderView(ctx context.Context, pl *plugin.InstalledPlugin, req ViewRequest) (*sdui.UIResponse, error) {
	if h := m.getInProcess(pl.ID); h != nil {
		if h.RenderView == nil {
			return &sdui.UIResponse{}, nil
		}
		return h.RenderView(ctx, req)
	}
	switch pl.Manifest.Runtime {
	case plugin.RuntimeWasm:
		if !m.wasm.HasExport(pl.ID, "render_ui_view") {
			return &sdui.UIResponse{}, nil
		}
		return m.wasm.RenderUIView(ctx, pl.ID, req)
	case plugin.RuntimeSidecar:
		proc, ok := m.sidecars.Get(pl.ID)
		if !ok {
			return nil, fmt.Errorf("%w: sidecar %q", ErrPluginNotRunning, pl.ID)
		}
		return proc.RenderView(ctx, req)
	default:
		return &sdui.UIResponse{}, nil
	}
}

func (m *Manager) fetchDynamicPatches(ctx context.Context, pl *plugin.InstalledPlugin) ([]sdui.UIPatch, error) {
	if h := m.getInProcess(pl.ID); h != nil {
		if h.GetPatches == nil {
			return nil, nil
		}
		return h.GetPatches(ctx)
	}
	switch pl.Manifest.Runtime {
	case plugin.RuntimeWasm:
		if !m.wasm.HasExport(pl.ID, "get_ui_patches") {
			return nil, nil
		}
		return m.wasm.GetUIPatches(ctx, pl.ID)
	case plugin.RuntimeSidecar:
		proc, ok := m.sidecars.Get(pl.ID)
		if !ok {
			return nil, nil
		}
		// Never eagerly wake a sleeping sidecar solely to poll dynamic patches;
		// serve the persisted patch snapshot captured during its last active run.
		if proc.State() == plugin.StateSleeping {
			return m.loadCachedDynamicPatches(ctx, pl), nil
		}
		patches, err := proc.GetPatches(ctx)
		if err != nil {
			return nil, err
		}
		m.saveCachedDynamicPatches(ctx, pl, patches)
		return patches, nil
	default:
		return nil, nil
	}
}

func (m *Manager) saveCachedDynamicPatches(ctx context.Context, pl *plugin.InstalledPlugin, patches []sdui.UIPatch) {
	if m == nil || m.store == nil || pl == nil || strings.TrimSpace(pl.ID) == "" {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if len(patches) == 0 {
		m.clearCachedDynamicPatches(ctx, pl.ID)
		return
	}
	raw, err := json.Marshal(cachedDynamicPatches{
		Version:       pl.CurrentVersion,
		ArchiveDigest: pl.ArchiveDigest,
		Patches:       patches,
	})
	if err != nil {
		return
	}
	_, _ = m.store.KVPut(ctx, &plugin.KVRecord{
		PluginID:   pl.ID,
		Collection: hostDynamicPatchesCollection,
		Key:        hostDynamicPatchesKey,
		ValueJSON:  raw,
	}, nil)
}

func (m *Manager) loadCachedDynamicPatches(ctx context.Context, pl *plugin.InstalledPlugin) []sdui.UIPatch {
	if m == nil || m.store == nil || pl == nil || strings.TrimSpace(pl.ID) == "" {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	rec, err := m.store.KVGet(ctx, pl.ID, hostDynamicPatchesCollection, hostDynamicPatchesKey)
	if err != nil || rec == nil || len(rec.ValueJSON) == 0 {
		return nil
	}
	var cached cachedDynamicPatches
	if err := json.Unmarshal(rec.ValueJSON, &cached); err != nil {
		return nil
	}
	if cached.Version != pl.CurrentVersion || cached.ArchiveDigest != pl.ArchiveDigest {
		return nil
	}
	return cached.Patches
}

func (m *Manager) clearCachedDynamicPatches(ctx context.Context, pluginID string) {
	if m == nil || m.store == nil || strings.TrimSpace(pluginID) == "" {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	_ = m.store.KVDelete(ctx, pluginID, hostDynamicPatchesCollection, hostDynamicPatchesKey)
}

func validateUIResponse(resp *sdui.UIResponse) error {
	if resp == nil {
		return nil
	}
	if resp.Root != nil {
		if err := sdui.ValidateTree(resp.Root); err != nil {
			return err
		}
	}
	if resp.OpenPopover != nil && sdui.IsProtectedSurface(resp.OpenPopover.ViewID) {
		return fmt.Errorf("sdui: open_popover targets protected surface %q", resp.OpenPopover.ViewID)
	}
	for _, d := range resp.Deltas {
		if sdui.IsProtectedSurface(d.TargetNodeID) {
			return fmt.Errorf("sdui: delta targets protected surface %q", d.TargetNodeID)
		}
		if d.Node != nil {
			if err := sdui.ValidateTree(d.Node); err != nil {
				return err
			}
		}
	}
	return nil
}

func isolatedErrorCard(pluginID, viewID string, err error) sdui.UINode {
	msg := "render error"
	if err != nil {
		msg = err.Error()
	}
	return sdui.UINode{
		ID:   "err-boundary-" + pluginID + "-" + viewID,
		Kind: sdui.NodeCard,
		Tone: sdui.ToneDanger,
		Children: []sdui.UINode{
			{
				Kind:  sdui.NodeText,
				Tone:  sdui.ToneDanger,
				Props: map[string]any{"text": fmt.Sprintf("Plugin UI isolated (%s)", pluginID), "weight": "medium"},
			},
			{
				Kind:  sdui.NodeText,
				Tone:  sdui.ToneNeutral,
				Props: map[string]any{"text": msg, "muted": true},
			},
		},
	}
}

func mergeThemeOverrides(patches []sdui.UIPatch) *sdui.ThemeOverride {
	var merged *sdui.ThemeOverride
	for _, p := range patches {
		if !p.Enabled || p.Op != sdui.PatchOverrideTheme || p.Theme == nil {
			continue
		}
		norm := strings.TrimPrefix(strings.TrimSpace(p.Target), "v1:")
		if norm != "theme:brand" {
			continue
		}
		if merged == nil {
			merged = &sdui.ThemeOverride{}
		}
		if v := strings.TrimSpace(p.Theme.AppName); v != "" {
			merged.AppName = v
		}
		if v := strings.TrimSpace(p.Theme.LogoSVG); v != "" {
			merged.LogoSVG = v
		}
		if v := strings.TrimSpace(p.Theme.AccentLight); v != "" {
			merged.AccentLight = v
		}
		if v := strings.TrimSpace(p.Theme.AccentDark); v != "" {
			merged.AccentDark = v
		}
		if v := strings.TrimSpace(p.Theme.FooterText); v != "" {
			merged.FooterText = v
		}
	}
	if merged == nil || (merged.AppName == "" && merged.LogoSVG == "" && merged.AccentLight == "" && merged.AccentDark == "" && merged.FooterText == "") {
		return nil
	}
	return merged
}

func isPatchDisabled(list []string, patchID string) bool {
	for _, id := range list {
		if id == patchID {
			return true
		}
	}
	return false
}

func isSlotDisabled(list []sdui.SlotID, slotID sdui.SlotID) bool {
	for _, id := range list {
		if id == slotID {
			return true
		}
	}
	return false
}
