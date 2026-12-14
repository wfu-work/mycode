package pluginhost

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"mycode/internal/contract/plugin"
)

// HasActivePlugin reports whether pluginID is installed, enabled, and runnable
// (either running or lazily sleeping) when SafeMode is off.
func (m *Manager) HasActivePlugin(pluginID string) bool {
	if m == nil || m.SafeMode() || strings.TrimSpace(pluginID) == "" {
		return false
	}
	_, err := m.getActivePlugin(strings.TrimSpace(pluginID))
	return err == nil
}

// isAllowedDomainRPCMethod restricts generic plugin RPC forwarding strictly to
// domain tool namespaces (mobile.*, browser.*, computer.*, usage.*) so callers can never
// spoof host/lifecycle methods such as plugin.*, ui.*, hook.*, agent.*, or cron.*.
func isAllowedDomainRPCMethod(method string) bool {
	m := strings.TrimSpace(method)
	return strings.HasPrefix(m, "mobile.") ||
		strings.HasPrefix(m, "browser.") ||
		strings.HasPrefix(m, "computer.") ||
		strings.HasPrefix(m, "usage.")
}

// CallPluginRPC invokes an allowed domain RPC method on an active L0/L2 plugin,
// lazily waking sleeping sidecar processes on demand and enforcing permission gates.
func (m *Manager) CallPluginRPC(ctx context.Context, pluginID, method string, params any) (json.RawMessage, error) {
	if m == nil || m.SafeMode() {
		return nil, ErrPluginNotRunning
	}
	method = strings.TrimSpace(method)
	if !isAllowedDomainRPCMethod(method) {
		return nil, fmt.Errorf("%w: RPC method %q is not permitted via plugin bridge", plugin.ErrInvalidInput, method)
	}
	pl, err := m.getActivePlugin(strings.TrimSpace(pluginID))
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(method, "mobile.") && !hasPermission(pl, plugin.PermDeviceBridge) {
		return nil, fmt.Errorf("%w: plugin %q lacks %s", plugin.ErrPermissionDenied, pl.ID, plugin.PermDeviceBridge)
	}

	if h := m.getInProcess(pl.ID); h != nil {
		if h.CallRPC == nil {
			return nil, fmt.Errorf("%w: plugin %q does not support CallRPC", plugin.ErrInvalidInput, pl.ID)
		}
		var rawParams json.RawMessage
		if params != nil {
			b, err := json.Marshal(params)
			if err != nil {
				return nil, fmt.Errorf("%w: marshal params: %v", plugin.ErrInvalidInput, err)
			}
			rawParams = b
		}
		return h.CallRPC(ctx, method, rawParams)
	}

	switch pl.Manifest.Runtime {
	case plugin.RuntimeSidecar:
		proc, ok := m.sidecars.Get(pl.ID)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrPluginNotRunning, pl.ID)
		}
		if err := proc.EnsureStarted(ctx); err != nil {
			return nil, err
		}
		var out json.RawMessage
		if err := proc.Call(ctx, method, params, &out); err != nil {
			return nil, err
		}
		return out, nil
	default:
		return nil, fmt.Errorf("%w: runtime %q does not support CallPluginRPC", plugin.ErrInvalidInput, pl.Manifest.Runtime)
	}
}
