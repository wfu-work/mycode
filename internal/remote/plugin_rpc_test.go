package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"mycode/internal/contract/plugin"
	"mycode/internal/core"
	"mycode/internal/mcp"
	"mycode/internal/pluginhost"
)

func TestPluginRPCBridgeAndEndToEndMCPMobileFlow(t *testing.T) {
	ctx := context.Background()
	eng, err := core.NewEngine(core.Options{
		DisableAutoLoad:   true,
		DisablePersist:    true,
		DisableHookServer: true,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	pm, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: t.TempDir(),
		Role:    plugin.RoleHeadlessServe,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = pm.Close(ctx) }()

	// Register an in-process Mobile Use plugin backed by CallRPC.
	if err := pm.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:                 "mycode-device-mirror",
		Enabled:            true,
		GrantedPermissions: []plugin.Permission{plugin.PermUISlot, plugin.PermDeviceBridge},
		Manifest: plugin.Manifest{
			ID:          "mycode-device-mirror",
			Version:     "2.0.0",
			Runtime:     plugin.RuntimeInProcess,
			Permissions: []plugin.Permission{plugin.PermUISlot, plugin.PermDeviceBridge},
		},
	}, &pluginhost.InProcessHandler{
		CallRPC: func(_ context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
			switch method {
			case "mobile.devices":
				return json.RawMessage(`{"devices":[{"id":"emu-1","name":"Pixel 8","platform":"android","state":"running"}]}`), nil
			case "mobile.screenshot":
				return json.RawMessage(`{"mime_type":"image/jpeg","data_base64":"AQID","coordinate_mapping":"Screenshot is 500x1000. Screen coordinates are 1000x2000."}`), nil
			default:
				return json.RawMessage(`{"method":"` + method + `","ok":true}`), nil
			}
		},
	}); err != nil {
		t.Fatalf("RegisterInProcessPlugin: %v", err)
	}

	// Also register a plugin lacking device.bridge to verify permission enforcement.
	if err := pm.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:                 "unprivileged-plugin",
		Enabled:            true,
		GrantedPermissions: []plugin.Permission{plugin.PermUISlot},
		Manifest: plugin.Manifest{
			ID:          "unprivileged-plugin",
			Version:     "1.0.0",
			Runtime:     plugin.RuntimeInProcess,
			Permissions: []plugin.Permission{plugin.PermUISlot},
		},
	}, &pluginhost.InProcessHandler{
		CallRPC: func(_ context.Context, _ string, _ json.RawMessage) (json.RawMessage, error) {
			return json.RawMessage(`{"ok":true}`), nil
		},
	}); err != nil {
		t.Fatalf("RegisterInProcessPlugin unpriv: %v", err)
	}

	eng.SetPluginManager(pm)

	auth, err := NewAuthStore("")
	if err != nil {
		t.Fatalf("NewAuthStore: %v", err)
	}
	tok := auth.MintEphemeralToken("mcp-session")
	if len(auth.ListDevices()) != 0 {
		t.Fatalf("ephemeral token must not appear in ListDevices: %+v", auth.ListDevices())
	}

	apiSrv := httptest.NewServer(NewServer(eng, auth))
	defer apiSrv.Close()

	// 1. Forbidden host/lifecycle methods are rejected with 400.
	badReq, _ := http.NewRequest(http.MethodPost, apiSrv.URL+"/api/v1/plugins/mycode-device-mirror/rpc", strings.NewReader(`{"method":"plugin.config_updated","params":{}}`))
	badReq.Header.Set("Authorization", "Bearer "+tok)
	badResp, err := apiSrv.Client().Do(badReq)
	if err != nil {
		t.Fatalf("bad rpc request: %v", err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for forbidden lifecycle method, got %d", badResp.StatusCode)
	}

	// 2. Missing device.bridge permission is rejected with 403.
	permReq, _ := http.NewRequest(http.MethodPost, apiSrv.URL+"/api/v1/plugins/unprivileged-plugin/rpc", strings.NewReader(`{"method":"mobile.devices","params":{}}`))
	permReq.Header.Set("Authorization", "Bearer "+tok)
	permResp, err := apiSrv.Client().Do(permReq)
	if err != nil {
		t.Fatalf("perm rpc request: %v", err)
	}
	permResp.Body.Close()
	if permResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for plugin lacking device.bridge, got %d", permResp.StatusCode)
	}

	// 3. Full end-to-end MCP stdio -> HTTPBackend -> remote.Server -> pluginhost -> plugin.
	be := mcp.NewHTTPBackend(apiSrv.URL, tok)
	be.Client = apiSrv.Client()
	mcpSrv := mcp.NewServer(be, mcp.Options{Version: "2.0.0", WithMobile: true})

	in := strings.NewReader(strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"mobile_list_devices","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"mobile_take_screenshot","arguments":{"device":"emu-1"}}}`,
	}, "\n") + "\n")
	var out bytes.Buffer
	if err := mcpSrv.ServeStdio(ctx, in, &out); err != nil {
		t.Fatalf("ServeStdio: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 MCP responses, got %d: %s", len(lines), out.String())
	}
	if !strings.Contains(lines[0], "Pixel 8") {
		t.Fatalf("expected Pixel 8 in mobile_list_devices response: %s", lines[0])
	}
	if !strings.Contains(lines[1], `"type":"image"`) || !strings.Contains(lines[1], `"data":"AQID"`) {
		t.Fatalf("expected multimodal image block in mobile_take_screenshot response: %s", lines[1])
	}
}
