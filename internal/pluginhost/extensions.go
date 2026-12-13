package pluginhost

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
)

// RegisteredMentionProvider binds a Manifest MentionProviderSpec to its owning plugin.
type RegisteredMentionProvider struct {
	PluginID string                     `json:"plugin_id"`
	Spec     plugin.MentionProviderSpec `json:"spec"`
}

// RegisteredToolRenderer binds a Manifest ToolRendererSpec to its owning plugin.
type RegisteredToolRenderer struct {
	PluginID string                  `json:"plugin_id"`
	Spec     plugin.ToolRendererSpec `json:"spec"`
}

// RegisteredComposerCommand binds a Manifest ComposerCommandSpec to its owning plugin.
type RegisteredComposerCommand struct {
	PluginID string                     `json:"plugin_id"`
	Spec     plugin.ComposerCommandSpec `json:"spec"`
}

// MentionProviders returns all active @mention providers gated by PermComposerExt.
func (m *Manager) MentionProviders() []RegisteredMentionProvider {
	if m == nil || m.SafeMode() {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	var out []RegisteredMentionProvider
	for _, pl := range m.installed {
		if !pl.Enabled || (pl.State != plugin.StateRunning && pl.State != plugin.StateSleeping) {
			continue
		}
		if !hasPermission(&pl, plugin.PermComposerExt) {
			continue
		}
		for _, spec := range pl.Manifest.MentionSources {
			if strings.TrimSpace(spec.Prefix) == "" {
				continue
			}
			out = append(out, RegisteredMentionProvider{PluginID: pl.ID, Spec: spec})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Spec.Prefix != out[j].Spec.Prefix {
			return out[i].Spec.Prefix < out[j].Spec.Prefix
		}
		return out[i].PluginID < out[j].PluginID
	})
	return out
}

// ComposerCommands returns all active plugin "/" composer commands gated by PermComposerExt.
func (m *Manager) ComposerCommands() []RegisteredComposerCommand {
	if m == nil || m.SafeMode() {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	var out []RegisteredComposerCommand
	for _, pl := range m.installed {
		if !pl.Enabled || (pl.State != plugin.StateRunning && pl.State != plugin.StateSleeping) {
			continue
		}
		if !hasPermission(&pl, plugin.PermComposerExt) {
			continue
		}
		for _, spec := range pl.Manifest.ComposerCmds {
			if strings.TrimSpace(spec.Name) == "" {
				continue
			}
			out = append(out, RegisteredComposerCommand{PluginID: pl.ID, Spec: spec})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Spec.Name != out[j].Spec.Name {
			return out[i].Spec.Name < out[j].Spec.Name
		}
		return out[i].PluginID < out[j].PluginID
	})
	return out
}

// ToolOutputRenderers returns all active chat.tool_output.renderer registrations sorted by priority.
func (m *Manager) ToolOutputRenderers() []RegisteredToolRenderer {
	if m == nil || m.SafeMode() {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	var out []RegisteredToolRenderer
	for _, pl := range m.installed {
		if !pl.Enabled || (pl.State != plugin.StateRunning && pl.State != plugin.StateSleeping) {
			continue
		}
		if !hasPermission(&pl, plugin.PermUISlot) {
			continue
		}
		for _, spec := range pl.Manifest.ToolRenderers {
			out = append(out, RegisteredToolRenderer{PluginID: pl.ID, Spec: spec})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Spec.Priority != out[j].Spec.Priority {
			return out[i].Spec.Priority < out[j].Spec.Priority
		}
		if out[i].PluginID != out[j].PluginID {
			return out[i].PluginID < out[j].PluginID
		}
		return out[i].Spec.ID < out[j].Spec.ID
	})
	return out
}

// SearchMentions fans out a composer @mention query across matching composer.ext plugins.
func (m *Manager) SearchMentions(ctx context.Context, req plugin.MentionSearchRequest) ([]plugin.MentionItem, error) {
	if m == nil || m.SafeMode() {
		return nil, nil
	}
	if req.Limit <= 0 {
		req.Limit = 8
	}
	wantPrefix := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(req.Prefix), "@"))
	providers := m.MentionProviders()
	if len(providers) == 0 {
		return nil, nil
	}

	seenPlugin := map[string]bool{}
	var out []plugin.MentionItem
	for _, reg := range providers {
		pref := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(reg.Spec.Prefix), "@"))
		if wantPrefix != "" && pref != wantPrefix {
			continue
		}
		if seenPlugin[reg.PluginID] {
			continue
		}
		seenPlugin[reg.PluginID] = true

		pl, err := m.getActivePlugin(reg.PluginID)
		if err != nil {
			continue
		}
		pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		items, err := m.invokeMentionSearch(pctx, pl, req)
		cancel()
		if err != nil {
			m.appendLog(pl.ID, "warn", "composer.mention_search failed: "+err.Error())
			continue
		}
		for _, item := range items {
			item.PluginID = pl.ID
			if item.Prefix == "" {
				item.Prefix = pref
			}
			if item.Token == "" && item.ID != "" {
				item.Token = item.Prefix + ":" + item.ID
			}
			out = append(out, item)
			if len(out) >= req.Limit {
				return out, nil
			}
		}
	}
	return out, nil
}

func (m *Manager) invokeMentionSearch(ctx context.Context, pl *plugin.InstalledPlugin, req plugin.MentionSearchRequest) ([]plugin.MentionItem, error) {
	if h := m.getInProcess(pl.ID); h != nil {
		if h.SearchMentions == nil {
			return nil, nil
		}
		return h.SearchMentions(ctx, req)
	}
	switch pl.Manifest.Runtime {
	case plugin.RuntimeWasm:
		payload, err := json.Marshal(req)
		if err != nil {
			return nil, err
		}
		out, err := m.wasm.Call(ctx, pl.ID, "search_mentions", payload)
		if err != nil || len(out) == 0 {
			return nil, err
		}
		var resp plugin.MentionSearchResponse
		if err := json.Unmarshal(out, &resp); err != nil {
			return nil, err
		}
		return resp.Items, nil
	case plugin.RuntimeSidecar:
		proc, ok := m.sidecars.Get(pl.ID)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrPluginNotRunning, pl.ID)
		}
		if err := proc.EnsureStarted(ctx); err != nil {
			return nil, err
		}
		var resp plugin.MentionSearchResponse
		if err := proc.Call(ctx, "composer.mention_search", req, &resp); err != nil {
			return nil, err
		}
		return resp.Items, nil
	default:
		return nil, nil
	}
}

// ResolveMention fetches expanded prompt context Markdown for a selected @mention chip.
func (m *Manager) ResolveMention(ctx context.Context, pluginID string, req plugin.MentionResolveRequest) (*plugin.MentionResolveResponse, error) {
	if m == nil || m.SafeMode() {
		return &plugin.MentionResolveResponse{}, nil
	}
	pl, err := m.getActivePlugin(pluginID)
	if err != nil {
		return nil, err
	}
	if !hasPermission(pl, plugin.PermComposerExt) {
		return nil, fmt.Errorf("%w: plugin %q lacks %s", plugin.ErrPermissionDenied, pluginID, plugin.PermComposerExt)
	}
	if h := m.getInProcess(pl.ID); h != nil {
		if h.ResolveMention == nil {
			return &plugin.MentionResolveResponse{}, nil
		}
		return h.ResolveMention(ctx, req)
	}
	switch pl.Manifest.Runtime {
	case plugin.RuntimeWasm:
		payload, err := json.Marshal(req)
		if err != nil {
			return nil, err
		}
		out, err := m.wasm.Call(ctx, pl.ID, "resolve_mention", payload)
		if err != nil || len(out) == 0 {
			return &plugin.MentionResolveResponse{}, err
		}
		var resp plugin.MentionResolveResponse
		if err := json.Unmarshal(out, &resp); err != nil {
			return nil, err
		}
		return &resp, nil
	case plugin.RuntimeSidecar:
		proc, ok := m.sidecars.Get(pl.ID)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrPluginNotRunning, pl.ID)
		}
		if err := proc.EnsureStarted(ctx); err != nil {
			return nil, err
		}
		var resp plugin.MentionResolveResponse
		if err := proc.Call(ctx, "composer.mention_resolve", req, &resp); err != nil {
			return nil, err
		}
		return &resp, nil
	default:
		return &plugin.MentionResolveResponse{}, nil
	}
}

// RenderToolOutput dispatches structured tool output rendering to the highest-priority
// matching chat.tool_output.renderer plugin and validates the returned Arc SDUI tree.
func (m *Manager) RenderToolOutput(ctx context.Context, req plugin.ToolOutputRenderRequest) (string, *plugin.ToolOutputRenderResponse, bool) {
	if m == nil || m.SafeMode() || strings.TrimSpace(req.Output) == "" {
		return "", nil, false
	}
	renderers := m.ToolOutputRenderers()
	if len(renderers) == 0 {
		return "", nil, false
	}

	tried := map[string]bool{}
	for _, reg := range renderers {
		if !toolRendererMatches(reg.Spec, req) {
			continue
		}
		if tried[reg.PluginID] {
			continue
		}
		tried[reg.PluginID] = true

		pl, err := m.getActivePlugin(reg.PluginID)
		if err != nil {
			continue
		}
		rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		resp, err := m.invokeToolOutputRenderer(rctx, pl, req)
		cancel()
		if err != nil {
			m.appendLog(pl.ID, "warn", "chat.render_tool_output failed: "+err.Error())
			continue
		}
		if resp == nil || !resp.Handled || resp.Root == nil {
			continue
		}
		if err := sdui.ValidateTree(resp.Root); err != nil {
			m.appendLog(pl.ID, "warn", "rejected invalid tool_output SDUI tree: "+err.Error())
			continue
		}
		return pl.ID, resp, true
	}
	return "", nil, false
}

func toolRendererMatches(spec plugin.ToolRendererSpec, req plugin.ToolOutputRenderRequest) bool {
	if len(spec.ToolNames) == 0 && len(spec.MimeTypes) == 0 {
		return true
	}
	hay := strings.ToLower(strings.TrimSpace(req.ToolName + " " + req.ToolKind + " " + req.Command))
	for _, pattern := range spec.ToolNames {
		p := strings.ToLower(strings.TrimSpace(pattern))
		if p == "" || p == "*" {
			return true
		}
		if strings.Contains(hay, p) {
			return true
		}
	}
	if mime := strings.ToLower(strings.TrimSpace(req.MimeType)); mime != "" {
		for _, mt := range spec.MimeTypes {
			m := strings.ToLower(strings.TrimSpace(mt))
			if m == "*" || m == mime || (strings.HasSuffix(m, "/*") && strings.HasPrefix(mime, strings.TrimSuffix(m, "*"))) {
				return true
			}
		}
	}
	return false
}

func (m *Manager) invokeToolOutputRenderer(ctx context.Context, pl *plugin.InstalledPlugin, req plugin.ToolOutputRenderRequest) (*plugin.ToolOutputRenderResponse, error) {
	if h := m.getInProcess(pl.ID); h != nil {
		if h.RenderToolOutput == nil {
			return nil, nil
		}
		return h.RenderToolOutput(ctx, req)
	}
	switch pl.Manifest.Runtime {
	case plugin.RuntimeWasm:
		payload, err := json.Marshal(req)
		if err != nil {
			return nil, err
		}
		out, err := m.wasm.Call(ctx, pl.ID, "render_tool_output", payload)
		if err != nil || len(out) == 0 {
			return nil, err
		}
		var resp plugin.ToolOutputRenderResponse
		if err := json.Unmarshal(out, &resp); err != nil {
			return nil, err
		}
		return &resp, nil
	case plugin.RuntimeSidecar:
		proc, ok := m.sidecars.Get(pl.ID)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrPluginNotRunning, pl.ID)
		}
		if err := proc.EnsureStarted(ctx); err != nil {
			return nil, err
		}
		var resp plugin.ToolOutputRenderResponse
		if err := proc.Call(ctx, "chat.render_tool_output", req, &resp); err != nil {
			return nil, err
		}
		return &resp, nil
	default:
		return nil, nil
	}
}

// InvokeComposerCommand executes a plugin-contributed "/" slash command.
func (m *Manager) InvokeComposerCommand(ctx context.Context, pluginID string, req plugin.ComposerCommandInvokeRequest) (*plugin.ComposerCommandInvokeResponse, error) {
	if m == nil || m.SafeMode() {
		return &plugin.ComposerCommandInvokeResponse{}, nil
	}
	pl, err := m.getActivePlugin(pluginID)
	if err != nil {
		return nil, err
	}
	if !hasPermission(pl, plugin.PermComposerExt) {
		return nil, fmt.Errorf("%w: plugin %q lacks %s", plugin.ErrPermissionDenied, pluginID, plugin.PermComposerExt)
	}
	if h := m.getInProcess(pl.ID); h != nil {
		if h.InvokeComposerCmd == nil {
			return &plugin.ComposerCommandInvokeResponse{}, nil
		}
		return h.InvokeComposerCmd(ctx, req)
	}
	switch pl.Manifest.Runtime {
	case plugin.RuntimeWasm:
		payload, err := json.Marshal(req)
		if err != nil {
			return nil, err
		}
		out, err := m.wasm.Call(ctx, pl.ID, "invoke_composer_command", payload)
		if err != nil || len(out) == 0 {
			return &plugin.ComposerCommandInvokeResponse{}, err
		}
		var resp plugin.ComposerCommandInvokeResponse
		if err := json.Unmarshal(out, &resp); err != nil {
			return nil, err
		}
		return &resp, nil
	case plugin.RuntimeSidecar:
		proc, ok := m.sidecars.Get(pl.ID)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrPluginNotRunning, pl.ID)
		}
		if err := proc.EnsureStarted(ctx); err != nil {
			return nil, err
		}
		var resp plugin.ComposerCommandInvokeResponse
		if err := proc.Call(ctx, "composer.invoke_command", req, &resp); err != nil {
			return nil, err
		}
		return &resp, nil
	default:
		return &plugin.ComposerCommandInvokeResponse{}, nil
	}
}
