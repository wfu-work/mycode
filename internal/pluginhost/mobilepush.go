package pluginhost

import (
	"context"
	"fmt"
	"strings"

	"github.com/wfu/mycode/sdk/mobilepush"
	"mycode/internal/contract/plugin"
)

// Never carry credentials over to a newly configured destination. A blank
// password in the generic plugin form normally preserves the previous value.
func (m *Manager) checkPushSettings(pl *plugin.InstalledPlugin, next map[string]any) error {
	if pl.ID != "mycode-mobile-sync" {
		return nil
	}
	enabled, _ := next["mypush_enabled"].(bool)
	changed := false
	for _, k := range []string{"mypush_url", "mypush_app_id"} {
		prev, _ := pl.ConfigPlain[k].(string)
		value, _ := next[k].(string)
		if strings.TrimSpace(prev) != strings.TrimSpace(value) {
			changed = true
		}
	}
	fail := fmt.Errorf("%w: MyPush", plugin.ErrInvalidInput)
	fields := secretFieldSet(pl.Manifest.ConfigSchema)
	for _, k := range []string{"mypush_client_key", "mypush_app_secret"} {
		if _, provided := next[k]; (enabled || provided) && !fields[k] {
			return fail
		}
	}
	if !enabled && (!changed || pl.EncryptedSecrets == "") {
		return nil
	}
	old := m.runtimeConfig(*pl)
	value := func(k string) string {
		v, _ := next[k].(string)
		if fields[k] && (strings.TrimSpace(v) == "" || strings.TrimSpace(v) == secretMaskValue) {
			if changed {
				return ""
			}
			v, _ = old[k].(string)
		}
		return strings.TrimSpace(v)
	}
	cfg := mobilepush.Config{ServerURL: value("mypush_url"), AppID: value("mypush_app_id"), ClientKey: value("mypush_client_key"), Secret: value("mypush_app_secret")}
	if !cfg.Valid() {
		return fail
	}
	return nil
}

// BackgroundPushConfig rechecks persisted permissions and enabled state for
// each detached delivery. Never use a worker's potentially stale plugin cache.
func (m *Manager) BackgroundPushConfig(ctx context.Context) (mobilepush.Config, error) {
	if m.SafeMode() || m.role != plugin.RoleBackgroundWorker {
		return mobilepush.Config{}, mobilepush.Off
	}
	pl, err := m.store.GetPlugin(ctx, "mycode-mobile-sync")
	if err != nil {
		return mobilepush.Config{}, err
	}
	if !pl.Enabled || pl.ConfigPlain["mypush_enabled"] != true || !hasPermission(pl, plugin.PermHTTPOutbound) || !hasPermission(pl, plugin.PermRemoteBridge) {
		return mobilepush.Config{}, mobilepush.Off
	}
	raw := m.runtimeConfig(*pl)
	get := func(key string) string { v, _ := raw[key].(string); return strings.TrimSpace(v) }
	cfg := mobilepush.Config{ServerURL: strings.TrimRight(get("mypush_url"), "/"), AppID: get("mypush_app_id"), ClientKey: get("mypush_client_key"), Secret: get("mypush_app_secret")}
	if !cfg.Valid() {
		return mobilepush.Config{}, mobilepush.Off
	}
	return cfg, nil
}
