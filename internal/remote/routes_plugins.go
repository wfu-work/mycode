package remote

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/pluginhost"
)

// pluginBackend is an optional extension of WorkspaceBackend exposed by hosts
// running an embedded PluginHost (both `mycode serve` and Desktop).
type pluginBackend interface {
	Plugins() *pluginhost.Manager
}

func (s *Server) pluginManager() *pluginhost.Manager {
	if pb, ok := s.engine.(pluginBackend); ok {
		return pb.Plugins()
	}
	return nil
}

func (s *Server) registerPluginRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/plugins", s.requireAuth(s.handleListPlugins))
	mux.HandleFunc("GET /api/v1/plugins/catalog", s.requireAuth(s.handlePluginCatalog))
	mux.HandleFunc("GET /api/v1/plugins/capabilities", s.requireAuth(s.handlePluginCapabilities))
	mux.HandleFunc("POST /api/v1/plugins/mentions/search", s.requireAuth(s.handleSearchPluginMentions))
	mux.HandleFunc("POST /api/v1/plugins/mentions/resolve", s.requireAuth(s.handleResolvePluginMention))
	mux.HandleFunc("POST /api/v1/plugins/install", s.requireAuth(s.handleInstallPlugin))
	mux.HandleFunc("POST /api/v1/plugins/safe-mode", s.requireAuth(s.handleSetSafeMode))
	mux.HandleFunc("POST /api/v1/plugins/{id}/enabled", s.requireAuth(s.handleSetPluginEnabled))
	mux.HandleFunc("PUT /api/v1/plugins/{id}/config", s.requireAuth(s.handleUpdatePluginConfig))
	mux.HandleFunc("POST /api/v1/plugins/{id}/rollback", s.requireAuth(s.handleRollbackPlugin))
	mux.HandleFunc("DELETE /api/v1/plugins/{id}", s.requireAuth(s.handleUninstallPlugin))
	mux.HandleFunc("GET /api/v1/plugins/{id}/logs", s.requireAuth(s.handlePluginLogs))
	mux.HandleFunc("POST /api/v1/plugins/{id}/rpc", s.requireAuth(s.handlePluginRPC))
	mux.HandleFunc("GET /api/v1/plugins/ui/slots", s.requireAuth(s.handlePluginUISlots))
	mux.HandleFunc("GET /api/v1/plugins/{id}/ui/view", s.requireAuth(s.handlePluginUIView))
	mux.HandleFunc("POST /api/v1/plugins/{id}/ui/event", s.requireAuth(s.handlePluginUIEvent))
}

func (s *Server) handleListPlugins(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	pm := s.pluginManager()
	if pm == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"safe_mode": false,
			"role":      "",
			"plugins":   []plugin.InstalledPlugin{},
		})
		return
	}
	list, err := pm.List(r.Context())
	if err != nil {
		writePluginError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"safe_mode": pm.SafeMode(),
		"role":      pm.Role(),
		"plugins":   list,
	})
}

func (s *Server) handlePluginCatalog(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	pm := s.pluginManager()
	if pm == nil {
		writeJSON(w, http.StatusOK, map[string]any{"entries": []plugin.CatalogEntry{}})
		return
	}
	entries, err := pm.ListCatalog(r.Context())
	if err != nil {
		writePluginError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}

func (s *Server) handlePluginCapabilities(w http.ResponseWriter, _ *http.Request, _ PairedDevice) {
	pm := s.pluginManager()
	if pm == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"safe_mode":         false,
			"mention_providers": []pluginhost.RegisteredMentionProvider{},
			"composer_commands": []pluginhost.RegisteredComposerCommand{},
			"tool_renderers":    []pluginhost.RegisteredToolRenderer{},
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"safe_mode":         pm.SafeMode(),
		"mention_providers": pm.MentionProviders(),
		"composer_commands": pm.ComposerCommands(),
		"tool_renderers":    pm.ToolOutputRenderers(),
	})
}

func (s *Server) handleSearchPluginMentions(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	pm := s.pluginManager()
	if pm == nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []plugin.MentionItem{}})
		return
	}
	var req plugin.MentionSearchRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	items, err := pm.SearchMentions(r.Context(), req)
	if err != nil {
		writePluginError(w, err)
		return
	}
	if items == nil {
		items = []plugin.MentionItem{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleResolvePluginMention(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	pm := s.pluginManager()
	if pm == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "plugin host unavailable")
		return
	}
	var body struct {
		PluginID     string `json:"plugin_id"`
		Prefix       string `json:"prefix"`
		ID           string `json:"id"`
		Token        string `json:"token"`
		WorktreePath string `json:"worktree_path,omitempty"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	pluginID := strings.TrimSpace(body.PluginID)
	prefix := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(body.Prefix), "@"))
	if pluginID == "" && prefix != "" {
		for _, p := range pm.MentionProviders() {
			if strings.EqualFold(strings.TrimPrefix(strings.TrimSpace(p.Spec.Prefix), "@"), prefix) {
				pluginID = p.PluginID
				break
			}
		}
	}
	if pluginID == "" {
		writeJSONError(w, http.StatusBadRequest, "plugin_id or matching prefix is required")
		return
	}
	res, err := pm.ResolveMention(r.Context(), pluginID, plugin.MentionResolveRequest{
		Prefix:       prefix,
		ID:           strings.TrimSpace(body.ID),
		Token:        strings.TrimPrefix(strings.TrimSpace(body.Token), "@"),
		WorktreePath: strings.TrimSpace(body.WorktreePath),
	})
	if err != nil {
		writePluginError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleInstallPlugin(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	pm := s.pluginManager()
	if pm == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "plugin host unavailable")
		return
	}
	var body struct {
		Source             string              `json:"source,omitempty"`
		LocalPath          string              `json:"local_path,omitempty"`
		ArchiveBase64      string              `json:"archive_base64,omitempty"`
		GrantedPermissions []plugin.Permission `json:"granted_permissions,omitempty"`
		Enable             bool                `json:"enable"`
		ConfigPlain        map[string]any      `json:"config_plain,omitempty"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	// Installation must not seed the host's MyPush destination remotely.
	for key := range body.ConfigPlain {
		if key == "preview_stun" || key == "preview_transport" || key == "preview_turn" || key == "preview_turn_secret" {
			writeJSONError(w, http.StatusForbidden, "configure preview on the desktop")
			return
		}
		if strings.HasPrefix(key, "mypush_") {
			writeJSONError(w, http.StatusForbidden, "configure MyPush on the desktop")
			return
		}
	}
	for _, p := range body.GrantedPermissions {
		if p == plugin.PermScreenCapture || p == plugin.PermScreenInput {
			writeJSONError(w, http.StatusForbidden, "grant window access on the desktop")
			return
		}
		if !plugin.ValidPermission(p) {
			writeJSONError(w, http.StatusBadRequest, "invalid permission: "+string(p))
			return
		}
	}
	// Remote installs must never probe arbitrary host filesystem paths, must never
	// auto-grant unapproved permissions when granted_permissions is omitted, and
	// must always verify a trusted Ed25519 package signature.
	if strings.TrimSpace(body.LocalPath) != "" {
		writeJSONError(w, http.StatusForbidden, "remote plugin install does not permit local_path; upload a signed archive_base64")
		return
	}
	opts := pluginhost.InstallOptions{
		Source:             body.Source,
		GrantedPermissions: body.GrantedPermissions,
		HasGrantedOverride: true,
		RequireSignature:   true,
		Enable:             body.Enable,
		ConfigPlain:        body.ConfigPlain,
	}

	var (
		inst *plugin.InstalledPlugin
		err  error
	)
	if strings.TrimSpace(body.ArchiveBase64) != "" {
		raw, derr := base64.StdEncoding.DecodeString(strings.TrimSpace(body.ArchiveBase64))
		if derr != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid archive_base64")
			return
		}
		inst, err = pm.InstallFromArchive(r.Context(), bytes.NewReader(raw), opts)
	} else {
		writeJSONError(w, http.StatusBadRequest, "archive_base64 is required")
		return
	}
	if err != nil {
		writePluginError(w, err)
		return
	}
	s.publishPluginsChanged()
	writeJSON(w, http.StatusCreated, inst)
}

func (s *Server) handleSetPluginEnabled(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	pm := s.pluginManager()
	if pm == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "plugin host unavailable")
		return
	}
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	id := r.PathValue("id")
	if err := pm.SetEnabled(r.Context(), id, body.Enabled); err != nil {
		writePluginError(w, err)
		return
	}
	s.publishPluginsChanged()
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "enabled": body.Enabled})
}

func (s *Server) handleUpdatePluginConfig(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	pm := s.pluginManager()
	if pm == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "plugin host unavailable")
		return
	}
	var body struct {
		Config map[string]any `json:"config"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	id := r.PathValue("id")
	// Only the desktop owner may change the destination of the shared sender.
	if id == "mycode-remote-view" {
		writeJSONError(w, http.StatusForbidden, "configure preview on the desktop")
		return
	}
	if id == "mycode-mobile-sync" {
		writeJSONError(w, http.StatusForbidden, "configure mobile sync on the desktop")
		return
	}
	if err := pm.UpdateConfig(r.Context(), id, body.Config); err != nil {
		writePluginError(w, err)
		return
	}
	s.publishPluginsChanged()
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "saved": true})
}

func (s *Server) handleRollbackPlugin(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	pm := s.pluginManager()
	if pm == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "plugin host unavailable")
		return
	}
	id := r.PathValue("id")
	rolled, err := pm.Rollback(r.Context(), id)
	if err != nil {
		writePluginError(w, err)
		return
	}
	s.publishPluginsChanged()
	writeJSON(w, http.StatusOK, rolled)
}

func (s *Server) handleUninstallPlugin(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	pm := s.pluginManager()
	if pm == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "plugin host unavailable")
		return
	}
	id := r.PathValue("id")
	purgeKV := r.URL.Query().Get("purge_kv") == "1" || strings.EqualFold(r.URL.Query().Get("purge_kv"), "true")
	if err := pm.Uninstall(r.Context(), id, purgeKV); err != nil {
		writePluginError(w, err)
		return
	}
	s.publishPluginsChanged()
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "uninstalled": true})
}

func (s *Server) handlePluginLogs(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	pm := s.pluginManager()
	if pm == nil {
		writeJSON(w, http.StatusOK, map[string]any{"entries": []plugin.LogEntry{}})
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 200
	}
	entries := pm.Logs(r.PathValue("id"), limit)
	if entries == nil {
		entries = []plugin.LogEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}

func (s *Server) handleSetSafeMode(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	pm := s.pluginManager()
	if pm == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "plugin host unavailable")
		return
	}
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if err := pm.SetSafeMode(r.Context(), body.Enabled); err != nil {
		writePluginError(w, err)
		return
	}
	s.publishPluginsChanged()
	writeJSON(w, http.StatusOK, map[string]any{"safe_mode": pm.SafeMode()})
}

func (s *Server) handlePluginRPC(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	pm := s.pluginManager()
	if pm == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "plugin host unavailable")
		return
	}
	var body struct {
		Method string          `json:"method"`
		Params json.RawMessage `json:"params,omitempty"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	method := strings.TrimSpace(body.Method)
	if method == "" {
		writeJSONError(w, http.StatusBadRequest, "method is required")
		return
	}
	var params any
	if len(body.Params) > 0 && string(bytes.TrimSpace(body.Params)) != "null" {
		if err := json.Unmarshal(body.Params, &params); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid params json")
			return
		}
	}
	id := strings.TrimSpace(r.PathValue("id"))
	raw, err := pm.CallPluginRPC(r.Context(), id, method, params)
	if err != nil {
		writePluginError(w, err)
		return
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = json.RawMessage(`{}`)
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": raw})
}

func (s *Server) handlePluginUISlots(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	pm := s.pluginManager()
	contextID := strings.TrimSpace(r.URL.Query().Get("context_id"))
	if pm == nil || pm.SafeMode() {
		writeJSON(w, http.StatusOK, map[string]any{
			"safe_mode":  pm != nil && pm.SafeMode(),
			"context_id": contextID,
			"slots":      []sdui.SlotContribution{},
		})
		return
	}

	rawSlotIDs := strings.TrimSpace(r.URL.Query().Get("slot_ids"))
	if rawSlotIDs == "" {
		rawSlotIDs = strings.TrimSpace(r.URL.Query().Get("slot_id"))
	}
	if rawSlotIDs == "" {
		rawSlotIDs = string(sdui.SlotTopBarRightActions) + "," + string(sdui.SlotSidebarFooterWidgets)
	}
	wantSlots := make(map[sdui.SlotID]bool)
	for _, part := range strings.Split(rawSlotIDs, ",") {
		sid := sdui.SlotID(strings.TrimSpace(part))
		if sid == "" {
			continue
		}
		if sdui.IsProtectedSurface(string(sid)) {
			writeJSONError(w, http.StatusForbidden, "slot targets protected security surface")
			return
		}
		wantSlots[sid] = true
	}
	if len(wantSlots) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{
			"safe_mode":  false,
			"context_id": contextID,
			"slots":      []sdui.SlotContribution{},
		})
		return
	}

	filterPluginID := strings.TrimSpace(r.URL.Query().Get("plugin_id"))
	list, err := pm.List(r.Context())
	if err != nil {
		writePluginError(w, err)
		return
	}

	out := make([]sdui.SlotContribution, 0)
	for _, pl := range list {
		if !pl.Enabled {
			continue
		}
		if filterPluginID != "" && pl.ID != filterPluginID {
			continue
		}
		hasUIPerm := false
		for _, p := range pl.GrantedPermissions {
			if p == plugin.PermUISlot {
				hasUIPerm = true
				break
			}
		}
		if !hasUIPerm {
			continue
		}
		for _, decl := range pl.Manifest.Slots {
			if !wantSlots[decl.SlotID] {
				continue
			}
			slotCtx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
			contrib, renderErr := pm.RenderSlot(slotCtx, pl.ID, decl.SlotID, contextID)
			cancel()
			if renderErr != nil || contrib == nil || !contrib.Enabled {
				continue
			}
			out = append(out, *contrib)
		}
	}

	sort.SliceStable(out, func(i, j int) bool {
		if out[i].SlotID != out[j].SlotID {
			return out[i].SlotID < out[j].SlotID
		}
		if out[i].Priority != out[j].Priority {
			return out[i].Priority < out[j].Priority
		}
		return out[i].PluginID < out[j].PluginID
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"safe_mode":  false,
		"context_id": contextID,
		"slots":      out,
	})
}

func (s *Server) handlePluginUIView(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	// The local diagnostic panel contains window titles. Paired devices
	// must never receive that list via the generic SDUI bridge.
	if strings.TrimSpace(r.PathValue("id")) == "mycode-remote-view" {
		writeJSONError(w, http.StatusForbidden, "desktop only")
		return
	}
	pm := s.pluginManager()
	if pm == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "plugin host unavailable")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeJSONError(w, http.StatusBadRequest, "plugin id is required")
		return
	}
	kind := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("kind")))
	viewID := strings.TrimSpace(r.URL.Query().Get("view_id"))
	contextID := strings.TrimSpace(r.URL.Query().Get("context_id"))

	// Resolve default kind / view_id from manifest when omitted by client.
	if kind == "" || viewID == "" {
		if list, err := pm.List(r.Context()); err == nil {
			for _, pl := range list {
				if pl.ID != id {
					continue
				}
				if kind == "" {
					switch {
					case len(pl.Manifest.Pages) > 0:
						kind = "page"
					case len(pl.Manifest.InspectorPanels) > 0:
						kind = "inspector"
					case len(pl.Manifest.SettingsTabs) > 0:
						kind = "settings"
					default:
						kind = "popover"
					}
				}
				if viewID == "" {
					switch kind {
					case "page":
						if len(pl.Manifest.Pages) > 0 {
							viewID = pl.Manifest.Pages[0].Route
						}
					case "inspector":
						if len(pl.Manifest.InspectorPanels) > 0 {
							viewID = pl.Manifest.InspectorPanels[0].ID
						}
					case "settings":
						if len(pl.Manifest.SettingsTabs) > 0 {
							viewID = pl.Manifest.SettingsTabs[0].ID
						}
					}
				}
				break
			}
		}
	}
	if kind == "" {
		kind = "page"
	}

	var (
		resp        *sdui.UIResponse
		canonicalID string
		err         error
	)
	switch kind {
	case "page":
		route := strings.TrimPrefix(viewID, "page:")
		canonicalID = "page:" + route
		resp, err = pm.RenderPage(r.Context(), id, route)
	case "popover":
		if viewID == "" {
			viewID = "popover:default"
		}
		canonicalID = viewID
		resp, err = pm.RenderPopover(r.Context(), id, viewID, contextID)
	case "inspector":
		panelID := strings.TrimPrefix(viewID, "inspector:")
		canonicalID = "inspector:" + panelID
		resp, err = pm.RenderInspectorPanel(r.Context(), id, panelID, contextID)
	case "settings":
		tabID := strings.TrimPrefix(viewID, "settings:")
		canonicalID = "settings:" + tabID
		resp, err = pm.RenderSettingsTab(r.Context(), id, tabID)
	default:
		writeJSONError(w, http.StatusBadRequest, "unsupported view kind: "+kind)
		return
	}
	if err != nil {
		writePluginError(w, err)
		return
	}
	if resp == nil {
		resp = &sdui.UIResponse{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"plugin_id": id,
		"kind":      kind,
		"view_id":   canonicalID,
		"response":  resp,
	})
}

func (s *Server) handlePluginUIEvent(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	if strings.TrimSpace(r.PathValue("id")) == "mycode-remote-view" {
		writeJSONError(w, http.StatusForbidden, "desktop only")
		return
	}
	pm := s.pluginManager()
	if pm == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "plugin host unavailable")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeJSONError(w, http.StatusBadRequest, "plugin id is required")
		return
	}
	var body struct {
		ViewID     string         `json:"view_id"`
		ActionID   string         `json:"action_id"`
		ContextID  string         `json:"context_id,omitempty"`
		FormValues map[string]any `json:"form_values,omitempty"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if strings.TrimSpace(body.ActionID) == "" {
		writeJSONError(w, http.StatusBadRequest, "action_id is required")
		return
	}
	// Remote callers must use their own paired /devices/mypush/test endpoint.
	if id == "mycode-mobile-sync" && strings.HasPrefix(strings.TrimSpace(body.ActionID), "mypush_test:") {
		writeJSONError(w, http.StatusForbidden, "desktop only")
		return
	}
	ev := sdui.UIEvent{
		PluginID:   id,
		ViewID:     strings.TrimSpace(body.ViewID),
		ActionID:   strings.TrimSpace(body.ActionID),
		ContextID:  strings.TrimSpace(body.ContextID),
		FormValues: body.FormValues,
	}
	resp, err := pm.DispatchUIEvent(r.Context(), ev)
	if err != nil {
		writePluginError(w, err)
		return
	}
	if resp == nil {
		resp = &sdui.UIResponse{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"plugin_id": id,
		"view_id":   ev.ViewID,
		"response":  resp,
	})
}

func (s *Server) publishPluginsChanged() {
	if s.engine != nil && s.engine.Bus() != nil {
		s.engine.Bus().Events().Publish("plugins.changed", map[string]any{"ok": true})
	}
}

func writePluginError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, plugin.ErrNotFound):
		writeJSONError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, plugin.ErrPermissionDenied):
		writeJSONError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, plugin.ErrInvalidInput), errors.Is(err, pluginhost.ErrSignatureRequired), errors.Is(err, pluginhost.ErrNoPreviousVersion):
		writeJSONError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, plugin.ErrConflict), errors.Is(err, pluginhost.ErrPluginAlreadyExist):
		writeJSONError(w, http.StatusConflict, err.Error())
	case errors.Is(err, pluginhost.ErrPluginNotRunning):
		writeJSONError(w, http.StatusServiceUnavailable, err.Error())
	default:
		writeJSONError(w, http.StatusInternalServerError, err.Error())
	}
}
