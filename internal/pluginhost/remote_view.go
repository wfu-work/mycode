package pluginhost

import (
	"context"
	"encoding/json"
	"time"

	"mycode/internal/contract/plugin"
)

// RemoteView is a private sidecar-to-sidecar bridge. The supervisor supplies
// the caller ID from the running process, never from a forwarded HTTP header.
// Neither method is in the externally callable plugin RPC namespaces.
func (h *hostCallbacks) RemoteView(ctx context.Context, caller string, params json.RawMessage) (json.RawMessage, error) {
	m := h.mgr
	if !m.allowsUI() {
		return nil, plugin.ErrPermissionDenied
	}
	const syncID = "mycode-mobile-sync"
	const viewID = "mycode-remote-view"
	for _, item := range []struct {
		id   string
		perm plugin.Permission
	}{{syncID, plugin.PermRemoteBridge}, {viewID, plugin.PermScreenCapture}} {
		pl, err := m.getActivePlugin(item.id)
		if err != nil || pl.Manifest.Runtime != plugin.RuntimeSidecar || !hasPermission(pl, item.perm) {
			return nil, plugin.ErrPermissionDenied
		}
	}
	var target, method string
	switch caller {
	case syncID:
		target, method = viewID, "preview.signal"
	case viewID:
		// Before a control frame or press, require current desktop grants and
		// ask mobile-sync for the current pairing list again.
		var check struct {
			Input bool `json:"input"`
		}
		if json.Unmarshal(params, &check) != nil {
			return nil, plugin.ErrPermissionDenied
		}
		if check.Input {
			pl, err := m.getActivePlugin(viewID)
			if err != nil || !hasPermission(pl, plugin.PermScreenInput) {
				return nil, plugin.ErrPermissionDenied
			}
		}
		target, method = syncID, "preview.devices"
		params = json.RawMessage("{}")
	default:
		return nil, plugin.ErrPermissionDenied
	}
	proc, ok := m.sidecars.Get(target)
	if !ok {
		return nil, ErrPluginNotRunning
	}
	ctx, cancel := context.WithTimeout(ctx, 9*time.Second)
	defer cancel()
	var result json.RawMessage
	if err := proc.Call(ctx, method, params, &result); err != nil {
		return nil, err
	}
	return result, nil
}
