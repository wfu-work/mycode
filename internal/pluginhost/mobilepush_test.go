package pluginhost

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"mycode/internal/contract/plugin"
)

func TestMyPushSecretsAndDestination(t *testing.T) {
	ctx := t.Context()
	t.Setenv(EnvPluginSecretsKey, strings.Repeat("42", 32))
	dir := t.TempDir()
	mgr, err := NewManager(ctx, ManagerConfig{DataDir: dir, Role: plugin.RoleDesktop})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close(ctx)
	raw, err := os.ReadFile("../../plugins/mobile-sync/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var mf plugin.Manifest
	if err = json.Unmarshal(raw, &mf); err != nil {
		t.Fatal(err)
	}
	mf.Runtime = plugin.RuntimeInProcess
	if err = mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{ID: mf.ID, Manifest: mf, CurrentVersion: mf.Version}, &InProcessHandler{}); err != nil {
		t.Fatal(err)
	}
	cfg := map[string]any{"mypush_enabled": true, "mypush_url": "https://push.example", "mypush_app_id": "app_demo", "mypush_client_key": "mpc_test", "mypush_app_secret": "mps_test"}
	if err = mgr.UpdateConfig(ctx, mf.ID, cfg); err != nil {
		t.Fatal(err)
	}
	cfg["mypush_client_key"] = ""
	cfg["mypush_app_secret"] = ""
	if err = mgr.UpdateConfig(ctx, mf.ID, cfg); err != nil {
		t.Fatal(err)
	}
	for _, enabled := range []bool{true, false} {
		cfg["mypush_enabled"] = enabled
		cfg["mypush_url"] = "https://another.example"
		if err = mgr.UpdateConfig(ctx, mf.ID, cfg); !errors.Is(err, plugin.ErrInvalidInput) {
			t.Fatalf("carried secrets to new host: %v", err)
		}
	}
	pl, err := mgr.Get(ctx, mf.ID)
	if err != nil {
		t.Fatal(err)
	}
	if pl.ConfigPlain["mypush_app_secret"] != nil || pl.ConfigPlain["mypush_client_key"] != nil || pl.EncryptedSecrets == "" || strings.Contains(pl.EncryptedSecrets, "mps_test") {
		t.Fatal("credentials not encrypted")
	}
	if rt := mgr.runtimeConfig(*pl); rt["mypush_app_secret"] != "mps_test" || rt["mypush_client_key"] != "mpc_test" || rt["mypush_url"] != "https://push.example" {
		t.Fatal("lost original configuration")
	}
	worker, err := NewManager(ctx, ManagerConfig{DataDir: dir, Role: plugin.RoleBackgroundWorker})
	if err != nil {
		t.Fatal(err)
	}
	defer worker.Close(ctx)
	if _, err := mgr.BackgroundPushConfig(ctx); err == nil {
		t.Fatal("wrong process")
	}
	if _, err := worker.BackgroundPushConfig(ctx); err == nil {
		t.Fatal("disabled plugin")
	}
	pl.Enabled = true
	pl.GrantedPermissions = []plugin.Permission{plugin.PermRemoteBridge, plugin.PermHTTPOutbound}
	if err := mgr.store.UpsertPlugin(ctx, pl); err != nil {
		t.Fatal(err)
	}
	if got, err := worker.BackgroundPushConfig(ctx); err != nil || got.Secret != "mps_test" || got.ServerURL != "https://push.example" {
		t.Fatal("background config", err)
	}
	pl.GrantedPermissions = []plugin.Permission{plugin.PermRemoteBridge}
	if err := mgr.store.UpsertPlugin(ctx, pl); err != nil {
		t.Fatal(err)
	}
	if _, err := worker.BackgroundPushConfig(ctx); err == nil {
		t.Fatal("worker ignored revoked permission")
	}
}
