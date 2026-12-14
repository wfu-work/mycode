package mycodeui

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"mycode/internal/config"
	"mycode/internal/contract/plugin"
	"mycode/internal/pluginhost"

	"github.com/egoist/mygo/ui"
)

func TestLocalCoreBridgeLoopbackOnlyAndMobileSyncPluginCard(t *testing.T) {
	app := NewApp()
	app.DisableLiveTerminal()
	app.WorkspaceName = "TestStudio"
	app.AppVersion = "1.0.0-test"

	// 1. EnsureLocalCoreBridge binds strictly to 127.0.0.1 with an ephemeral internal token.
	ep, err := app.EnsureLocalCoreBridge(context.Background())
	if err != nil {
		t.Fatalf("EnsureLocalCoreBridge: %v", err)
	}
	defer app.StopLocalCoreBridge()

	if !strings.HasPrefix(ep.BaseURL, "http://127.0.0.1:") {
		t.Fatalf("expected loopback-only 127.0.0.1 bridge, got %q", ep.BaseURL)
	}
	if ep.Token == "" {
		t.Fatalf("expected non-empty ephemeral internal token")
	}
	if app.RemoteRunning() {
		t.Fatalf("private loopback bridge must not start public LAN server")
	}

	// Unauthenticated request to private bridge is rejected.
	resp, err := http.Get(ep.BaseURL + "/api/v1/snapshot")
	if err != nil {
		t.Fatalf("unauth GET snapshot: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauth loopback snapshot, got %d", resp.StatusCode)
	}

	// Authenticated request with internal token succeeds.
	req, _ := http.NewRequest(http.MethodGet, ep.BaseURL+"/api/v1/snapshot", nil)
	req.Header.Set("Authorization", "Bearer "+ep.Token)
	okResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("authed GET snapshot: %v", err)
	}
	var snap map[string]any
	_ = json.NewDecoder(okResp.Body).Decode(&snap)
	okResp.Body.Close()
	if okResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on authed loopback snapshot, got %d", okResp.StatusCode)
	}

	// 2. With PluginManager attached and mycode-mobile-sync not installed,
	// Settings -> Remote shows the optional plugin install prompt instead of embedded LAN controls.
	mgr, err := pluginhost.NewManager(context.Background(), pluginhost.ManagerConfig{
		DataDir:              t.TempDir(),
		Role:                 plugin.RoleDesktop,
		DisableOSKeyring:     true,
		RemoteBridgeProvider: app.EnsureLocalCoreBridge,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close(context.Background())
	app.AttachPluginManager(mgr)
	app.ApplyPreferences("", config.Preferences{Onboarded: true, Locale: "en", ThemeMode: 1})
	app.ShowSettings = true
	app.SettingsSection = settingsSecRemote

	tester := ui.NewTester(app.View, 1100, 760)
	if _, ok := tester.Find("Install Mobile Sync Plugin"); !ok {
		t.Fatalf("expected optional Mobile Sync plugin install button in Settings -> Remote")
	}

	// 3. HostCallbacks enforces remote.bridge permission strictly.
	if _, err := mgr.HostCallbacks().RemoteBridgeEndpoint(context.Background(), "unknown-plugin"); err == nil {
		t.Fatalf("expected permission/not-found error for unauthorized plugin")
	}
}
