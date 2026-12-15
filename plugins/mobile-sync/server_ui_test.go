package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/plugintest"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

func findNodeByID(root *sdui.UINode, id string) *sdui.UINode {
	if root == nil {
		return nil
	}
	if root.ID == id {
		return root
	}
	for i := range root.Children {
		if hit := findNodeByID(&root.Children[i], id); hit != nil {
			return hit
		}
	}
	return nil
}

func localizedMap(v any) map[string]string {
	switch m := v.(type) {
	case sdui.LocalizedText:
		return map[string]string(m)
	case map[string]any:
		out := make(map[string]string, len(m))
		for k, val := range m {
			if s, ok := val.(string); ok {
				out[k] = s
			}
		}
		return out
	default:
		return nil
	}
}

func TestHelpers_QRToggleLabelAndNonEmptyOr(t *testing.T) {
	if got := qrToggleLabel(true); got != "Hide QR" {
		t.Fatalf("qrToggleLabel(true) = %q, want Hide QR", got)
	}
	if got := qrToggleLabel(false); got != "Show QR" {
		t.Fatalf("qrToggleLabel(false) = %q, want Show QR", got)
	}
	if got := nonEmptyOr("", "fallback"); got != "fallback" {
		t.Fatalf("nonEmptyOr empty = %q", got)
	}
	if got := nonEmptyOr("   ", "fallback"); got != "fallback" {
		t.Fatalf("nonEmptyOr spaces = %q", got)
	}
	if got := nonEmptyOr("  ABCD  ", "fallback"); got != "ABCD" {
		t.Fatalf("nonEmptyOr trimmed = %q", got)
	}
}

func TestRenderMobileSyncView_AllStatesAndLocales(t *testing.T) {
	t.Run("sidebar footer slot offline and running", func(t *testing.T) {
		offResp := renderMobileSyncView(sdui.ViewRequest{Kind: "slot", SlotID: sdui.SlotSidebarFooterWidgets}, gatewayStatus{Running: false}, 0)
		if err := sdui.ValidateTree(offResp.Root); err != nil {
			t.Fatalf("invalid offline slot tree: %v", err)
		}
		if offResp.Root.ID != "ms-footer-pill" || offResp.Root.Tone != sdui.ToneNeutral {
			t.Fatalf("unexpected offline slot pill: %+v", offResp.Root)
		}
		txt := localizedMap(offResp.Root.Props["label"])
		if txt["en"] != "Mobile Off" || txt["zh-Hans"] != "手机同步 · 未开启" {
			t.Fatalf("unexpected offline slot bilingual text: %+v", txt)
		}

		onResp := renderMobileSyncView(sdui.ViewRequest{SlotID: sdui.SlotSidebarFooterWidgets}, gatewayStatus{
			Running: true,
			Devices: []PublicDevice{{ID: "dev-1"}, {ID: "dev-2"}},
		}, 0)
		if err := sdui.ValidateTree(onResp.Root); err != nil {
			t.Fatalf("invalid running slot tree: %v", err)
		}
		if onResp.Root.Tone != sdui.ToneSuccess {
			t.Fatalf("expected success tone, got %v", onResp.Root.Tone)
		}
		onTxt := localizedMap(onResp.Root.Props["label"])
		if onTxt["en"] != "Mobile · 2 dev" || onTxt["zh-Hans"] != "手机同步 · 2 台" {
			t.Fatalf("unexpected running slot bilingual text: %+v", onTxt)
		}
	})

	t.Run("settings offline with error renders danger pill and error node", func(t *testing.T) {
		resp := renderMobileSyncView(sdui.ViewRequest{Kind: "settings", Route: "mobile"}, gatewayStatus{
			Running:          false,
			PreferredNetwork: "wireguard", // exercises unknown routeLabel fallback
			LastError:        "bind permission denied",
		}, 0)
		if err := sdui.ValidateTree(resp.Root); err != nil {
			t.Fatalf("invalid error settings tree: %v", err)
		}
		if findNodeByID(resp.Root, "ms-hdr") != nil {
			t.Fatalf("settings kind must not include page header ms-hdr")
		}
		pill := findNodeByID(resp.Root, "ms-status-pill")
		if pill == nil || pill.Tone != sdui.ToneDanger {
			t.Fatalf("expected danger status pill, got %+v", pill)
		}
		pillTxt := localizedMap(pill.Props["label"])
		if pillTxt["en"] != "Error" || pillTxt["zh-Hans"] != "连接异常" {
			t.Fatalf("unexpected error pill text: %+v", pillTxt)
		}
		errNode := findNodeByID(resp.Root, "ms-err-text")
		if errNode == nil || errNode.Props["text"] != "bind permission denied" {
			t.Fatalf("expected ms-err-text node with error message, got %+v", errNode)
		}
		if findNodeByID(resp.Root, "ms-qr-img") != nil {
			t.Fatalf("QR image should not render when ShowQR=false")
		}
		routeKpi := findNodeByID(resp.Root, "ms-kpi-route")
		routeTxt := localizedMap(routeKpi.Props["value"])
		if routeTxt["en"] != "WIREGUARD" || routeTxt["zh-Hans"] != "WIREGUARD" {
			t.Fatalf("expected unknown route fallback WIREGUARD, got %+v", routeTxt)
		}
	})

	t.Run("page running across all 3 tabs with QR open, Tailscale, and mixed push devices", func(t *testing.T) {
		now := time.Date(2026, 7, 15, 9, 30, 0, 0, time.UTC)
		st := gatewayStatus{
			Running:          true,
			ListenAddr:       "127.0.0.1:8420",
			TailscaleURL:     "https://studio.tailnet.ts.net",
			CustomURL:        "https://custom.example.com",
			RelayURL:         "https://relay.example.com/h/mac",
			PreferredNetwork: "relay",
			PairingURL:       "https://relay.example.com/h/mac",
			PairingCode:      "A1B2C3D4",
			ShowQR:           true,
			QRDataURI:        "data:image/png;base64,iVBORw0KGgo=",
			Devices: []PublicDevice{
				{ID: "dev-1", Name: "iPhone 16", HasAPNS: true, LastSeenAt: now},
				{ID: "dev-2", Name: "Pixel 9", HasAPNS: false, HasLiveToken: false, LastSeenAt: now},
			},
		}

		// Tab 0: Pair & Connect
		resp0 := renderMobileSyncView(sdui.ViewRequest{Kind: "page", Route: "mobile"}, st, 0)
		if err := sdui.ValidateTree(resp0.Root); err != nil {
			t.Fatalf("invalid running page tab 0 tree: %v", err)
		}
		if findNodeByID(resp0.Root, "ms-hdr") == nil {
			t.Fatalf("page kind must include ms-hdr")
		}
		qrImg := findNodeByID(resp0.Root, "ms-qr-img")
		if qrImg == nil || qrImg.Props["src"] != "data:image/png;base64,iVBORw0KGgo=" {
			t.Fatalf("expected ms-qr-img node with data URI, got %+v", qrImg)
		}
		qrBtn := findNodeByID(resp0.Root, "ms-btn-qr")
		qrBtnTxt := localizedMap(qrBtn.Props["label"])
		if qrBtnTxt["en"] != "Hide QR Code" || qrBtnTxt["zh-Hans"] != "隐藏二维码" {
			t.Fatalf("unexpected Hide QR bilingual label: %+v", qrBtnTxt)
		}

		// Tab 1: Relay & Network
		resp1 := renderMobileSyncView(sdui.ViewRequest{Kind: "page", Route: "mobile"}, st, 1)
		if err := sdui.ValidateTree(resp1.Root); err != nil {
			t.Fatalf("invalid running page tab 1 tree: %v", err)
		}
		tsPill := findNodeByID(resp1.Root, "ms-kv-ts")
		if tsPill == nil || tsPill.Tone != sdui.ToneSuccess || tsPill.Props["value"] != "https://studio.tailnet.ts.net" {
			t.Fatalf("unexpected Tailscale kv pill: %+v", tsPill)
		}
		if findNodeByID(resp1.Root, "ms-btn-relay-pair") == nil || findNodeByID(resp1.Root, "ms-btn-relay-oauth") == nil {
			t.Fatalf("expected relay pair & oauth buttons on tab 1")
		}

		// Tab 2: Paired Devices with push badges & revoke buttons
		resp2 := renderMobileSyncView(sdui.ViewRequest{Kind: "page", Route: "mobile"}, st, 2)
		if err := sdui.ValidateTree(resp2.Root); err != nil {
			t.Fatalf("invalid running page tab 2 tree: %v", err)
		}
		push0 := findNodeByID(resp2.Root, "ms-dev-push-dev-1")
		push1 := findNodeByID(resp2.Root, "ms-dev-push-dev-2")
		if push0 == nil || push0.Tone != sdui.ToneSuccess || push1 == nil || push1.Tone != sdui.ToneNeutral {
			t.Fatalf("unexpected device push badges: push0=%+v push1=%+v", push0, push1)
		}
		if findNodeByID(resp2.Root, "ms-dev-revoke-dev-1") == nil {
			t.Fatalf("expected revoke button for dev-1")
		}
	})
}

func TestBuildServer_DefaultFetcherOnInitAndOnShutdown(t *testing.T) {
	// Verify buildServer wires srv.Host().RemoteBridgeEndpoint when gw.fetchEndpoint == nil.
	gwNil := newMobileGateway(nil)
	_ = buildServer(bytes.NewReader(nil), io.Discard, gwNil)
	if gwNil.fetchEndpoint == nil {
		t.Fatalf("expected buildServer to wire default host RemoteBridgeEndpoint fetcher")
	}

	// Verify OnInit auto-starts gateway + probes Tailscale when config.enabled=true,
	// and OnShutdown stops the gateway cleanly (100% deterministic, zero time.Sleep).
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSONResp(w, http.StatusOK, map[string]any{"ok": true})
	}))
	defer upstream.Close()

	tsCalled := make(chan struct{}, 1)
	gw := newMobileGateway(func(context.Context) (*sidecar.RemoteBridgeEndpoint, error) {
		return &sidecar.RemoteBridgeEndpoint{
			BaseURL:     upstream.URL,
			Token:       "tok",
			DevicesPath: filepath.Join(t.TempDir(), "devices.json"),
		}, nil
	})
	gw.detectTS = func(context.Context) string {
		select {
		case tsCalled <- struct{}{}:
		default:
		}
		return "https://init.tailnet.ts.net"
	}

	srvIn, toSrv := io.Pipe()
	fromSrv, srvOut := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	srv := buildServer(srvIn, srvOut, gw)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		_ = srv.Serve(ctx)
		_ = srvOut.Close()
	}()
	defer func() {
		_ = toSrv.Close()
		cancel()
		<-stopped
		gw.Stop()
	}()

	br := bufio.NewReader(fromSrv)
	sendCall := func(id int, method string, params any) sidecar.RPCMessage {
		raw, _ := json.Marshal(params)
		msg, _ := json.Marshal(sidecar.RPCMessage{
			JSONRPC: "2.0",
			ID:      json.RawMessage(strings.TrimSpace(string(mustJSON(t, id)))),
			Method:  method,
			Params:  raw,
		})
		if _, err := toSrv.Write(append(msg, '\n')); err != nil {
			t.Fatalf("write RPC %s: %v", method, err)
		}
		line, err := br.ReadBytes('\n')
		if err != nil {
			t.Fatalf("read RPC %s: %v", method, err)
		}
		var resp sidecar.RPCMessage
		if err := json.Unmarshal(bytes.TrimSpace(line), &resp); err != nil {
			t.Fatalf("unmarshal RPC %s: %v", method, err)
		}
		return resp
	}

	initResp := sendCall(1, "plugin.init", map[string]any{
		"plugin_id": "mycode-mobile-sync",
		"config": map[string]any{
			"enabled":     true,
			"listen_addr": "127.0.0.1:0",
		},
	})
	if initResp.Error != nil {
		t.Fatalf("plugin.init error: %v", initResp.Error)
	}

	select {
	case <-tsCalled:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for OnInit async Start + DetectTailscale")
	}
	if !gw.Status().Running {
		t.Fatalf("expected gateway running after OnInit")
	}

	// Trigger OnShutdown via plugin.shutdown notification and wait for server exit.
	shutMsg, _ := json.Marshal(sidecar.RPCMessage{JSONRPC: "2.0", Method: "plugin.shutdown", Params: json.RawMessage(`{}`)})
	_, _ = toSrv.Write(append(shutMsg, '\n'))
	_ = toSrv.Close()
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for sidecar server shutdown")
	}
	if gw.Status().Running {
		t.Fatalf("expected OnShutdown to stop gateway")
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return b
}

func TestBuildServer_AllRPCMethodsAndUIEvents(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSONResp(w, http.StatusOK, map[string]any{"ok": true, "host_name": "DevBox"})
	}))
	defer upstream.Close()

	failFetch := false
	tsValue := "https://devbox.tailnet.ts.net"
	devicesPath := filepath.Join(t.TempDir(), "devices.json")

	gw := newMobileGateway(func(context.Context) (*sidecar.RemoteBridgeEndpoint, error) {
		if failFetch {
			return nil, errors.New("simulated bridge failure")
		}
		return &sidecar.RemoteBridgeEndpoint{
			BaseURL:     upstream.URL,
			Token:       "internal-tok",
			HostName:    "DevBox",
			DevicesPath: devicesPath,
		}, nil
	})
	gw.detectTS = func(context.Context) string { return tsValue }
	gw.applyConfig(map[string]any{
		"enabled":     false,
		"listen_addr": "127.0.0.1:0",
	})
	defer gw.Stop()

	h := plugintest.StartPipeHarness(t, "mycode-mobile-sync", func(in io.Reader, out io.Writer) *sidecar.Server {
		return buildServer(in, out, gw)
	})

	// --- RPC methods ---

	// 1. mobile.status (initially stopped because enabled=false).
	var st gatewayStatus
	if err := h.Call("mobile.status", map[string]any{}, &st); err != nil {
		t.Fatalf("mobile.status: %v", err)
	}
	if st.Running {
		t.Fatalf("expected initially stopped gateway")
	}

	// 2. mobile.toggle: invalid params, start error, start success, stop.
	if err := h.Call("mobile.toggle", map[string]any{"enabled": "not-bool"}, nil); err == nil {
		t.Fatalf("expected invalid params error from mobile.toggle")
	}
	failFetch = true
	if err := h.Call("mobile.toggle", map[string]any{"enabled": true}, nil); err == nil {
		t.Fatalf("expected start failure from mobile.toggle")
	}
	failFetch = false
	if err := h.Call("mobile.toggle", map[string]any{"enabled": true}, &st); err != nil {
		t.Fatalf("mobile.toggle true: %v", err)
	}
	if !st.Running || st.PairingCode == "" {
		t.Fatalf("expected running after mobile.toggle true: %+v", st)
	}

	// 3. mobile.refresh_code rotates pairing code.
	oldCode := st.PairingCode
	if err := h.Call("mobile.refresh_code", map[string]any{}, &st); err != nil {
		t.Fatalf("mobile.refresh_code: %v", err)
	}
	if st.PairingCode == "" || st.PairingCode == oldCode {
		t.Fatalf("expected rotated pairing code, old=%q new=%q", oldCode, st.PairingCode)
	}

	// 4. mobile.detect_tailscale populates TailscaleURL.
	if err := h.Call("mobile.detect_tailscale", map[string]any{}, &st); err != nil {
		t.Fatalf("mobile.detect_tailscale: %v", err)
	}
	if st.TailscaleURL != tsValue {
		t.Fatalf("TailscaleURL = %q, want %q", st.TailscaleURL, tsValue)
	}

	// 5. mobile.set_custom_url: invalid params, invalid URL, valid URL, clear.
	if err := h.Call("mobile.set_custom_url", map[string]any{"url": 12345}, nil); err == nil {
		t.Fatalf("expected invalid params error from mobile.set_custom_url")
	}
	if err := h.Call("mobile.set_custom_url", map[string]any{"url": "ftp://invalid"}, nil); err == nil {
		t.Fatalf("expected invalid URL error from mobile.set_custom_url")
	}
	if err := h.Call("mobile.set_custom_url", map[string]any{"url": "https://sync.example.com/"}, &st); err != nil {
		t.Fatalf("mobile.set_custom_url valid: %v", err)
	}
	if st.CustomURL != "https://sync.example.com" {
		t.Fatalf("CustomURL = %q", st.CustomURL)
	}
	var clearedSt gatewayStatus
	if err := h.Call("mobile.set_custom_url", map[string]any{"url": ""}, &clearedSt); err != nil {
		t.Fatalf("mobile.set_custom_url clear: %v", err)
	}
	if clearedSt.CustomURL != "" {
		t.Fatalf("expected cleared CustomURL, got %q", clearedSt.CustomURL)
	}

	// Stop via RPC before testing UI events.
	var stoppedSt gatewayStatus
	if err := h.Call("mobile.toggle", map[string]any{"enabled": false}, &stoppedSt); err != nil {
		t.Fatalf("mobile.toggle false: %v", err)
	}
	if stoppedSt.Running {
		t.Fatalf("expected stopped after mobile.toggle false")
	}

	// --- UI event helper ---
	sendUIEvent := func(ev sdui.UIEvent) sdui.UIResponse {
		t.Helper()
		var resp sdui.UIResponse
		if err := h.Call("ui.handle_event", ev, &resp); err != nil {
			t.Fatalf("ui.handle_event(%s): %v", ev.ActionID, err)
		}
		if err := sdui.ValidateTree(resp.Root); err != nil {
			t.Fatalf("invalid UI tree after %s: %v", ev.ActionID, err)
		}
		return resp
	}

	// Invalid JSON params for ui.handle_event and ui.render_view return RPC errors.
	if err := h.Call("ui.handle_event", "not-an-object", nil); err == nil {
		t.Fatalf("expected invalid params error on ui.handle_event")
	}
	if err := h.Call("ui.render_view", "not-an-object", nil); err == nil {
		t.Fatalf("expected invalid params error on ui.render_view")
	}

	// 1. toggle_sync when stopped: failure toast, then success start, then stop, then restart.
	failFetch = true
	resp := sendUIEvent(sdui.UIEvent{ActionID: "toggle_sync"})
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneDanger || !strings.Contains(resp.Toast.Text, "simulated bridge failure") {
		t.Fatalf("expected danger toast on start error, got %+v", resp.Toast)
	}
	failFetch = false

	resp = sendUIEvent(sdui.UIEvent{ActionID: "toggle_sync"})
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneSuccess || !gw.Status().Running {
		t.Fatalf("expected success toast & running gateway, toast=%+v running=%v", resp.Toast, gw.Status().Running)
	}

	resp = sendUIEvent(sdui.UIEvent{ActionID: "toggle_sync"})
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneNeutral || gw.Status().Running {
		t.Fatalf("expected neutral toast & stopped gateway, toast=%+v running=%v", resp.Toast, gw.Status().Running)
	}

	// Start again for remaining UI interactions.
	_ = sendUIEvent(sdui.UIEvent{ActionID: "toggle_sync"})

	// 2. toggle_qr shows then hides QR image.
	resp = sendUIEvent(sdui.UIEvent{ActionID: "toggle_qr"})
	if findNodeByID(resp.Root, "ms-qr-img") == nil {
		t.Fatalf("expected ms-qr-img visible after toggle_qr on")
	}
	resp = sendUIEvent(sdui.UIEvent{ActionID: "toggle_qr"})
	if findNodeByID(resp.Root, "ms-qr-img") != nil {
		t.Fatalf("expected ms-qr-img hidden after toggle_qr off")
	}

	// 3. copy_url copies active PairingURL and emits success toast.
	resp = sendUIEvent(sdui.UIEvent{ActionID: "copy_url"})
	if resp.CopyText == "" || resp.CopyText != gw.Status().PairingURL || resp.Toast == nil || resp.Toast.Tone != sdui.ToneSuccess {
		t.Fatalf("unexpected copy_url response: copy=%q toast=%+v", resp.CopyText, resp.Toast)
	}

	// 4. refresh_code emits accent toast with new code.
	beforeRefresh := gw.Status().PairingCode
	resp = sendUIEvent(sdui.UIEvent{ActionID: "refresh_code"})
	afterRefresh := gw.Status().PairingCode
	if afterRefresh == beforeRefresh || resp.Toast == nil || resp.Toast.Tone != sdui.ToneAccent {
		t.Fatalf("unexpected refresh_code response: before=%q after=%q toast=%+v", beforeRefresh, afterRefresh, resp.Toast)
	}

	// 5. detect_tailscale detected (success toast) and not detected (neutral toast).
	tsValue = "https://found.tailnet.ts.net"
	resp = sendUIEvent(sdui.UIEvent{ActionID: "detect_tailscale"})
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneSuccess || gw.Status().TailscaleURL != tsValue {
		t.Fatalf("unexpected detect_tailscale found: toast=%+v ts=%q", resp.Toast, gw.Status().TailscaleURL)
	}
	tsValue = ""
	resp = sendUIEvent(sdui.UIEvent{ActionID: "detect_tailscale"})
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneNeutral || gw.Status().TailscaleURL != "" {
		t.Fatalf("unexpected detect_tailscale missing: toast=%+v ts=%q", resp.Toast, gw.Status().TailscaleURL)
	}

	// 6. apply_custom_url (invalid -> danger, valid -> success) and clear_custom_url (neutral).
	resp = sendUIEvent(sdui.UIEvent{
		ActionID:   "apply_custom_url",
		FormValues: map[string]any{"custom_sync_url": "ftp://bad-host"},
	})
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneDanger {
		t.Fatalf("expected danger toast for invalid custom_sync_url, got %+v", resp.Toast)
	}
	resp = sendUIEvent(sdui.UIEvent{
		ActionID:   "apply_custom_url",
		FormValues: map[string]any{"custom_sync_url": "https://home.example.com/"},
	})
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneSuccess || gw.Status().CustomURL != "https://home.example.com" {
		t.Fatalf("unexpected apply_custom_url valid: toast=%+v custom=%q", resp.Toast, gw.Status().CustomURL)
	}
	resp = sendUIEvent(sdui.UIEvent{ActionID: "clear_custom_url"})
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneNeutral || gw.Status().CustomURL != "" {
		t.Fatalf("unexpected clear_custom_url: toast=%+v custom=%q", resp.Toast, gw.Status().CustomURL)
	}

	// 7. apply_relay (invalid -> danger, valid -> success, blank -> disables relay).
	resp = sendUIEvent(sdui.UIEvent{
		ActionID:   "apply_relay",
		FormValues: map[string]any{"relay_url": "ftp://bad-relay"},
	})
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneDanger {
		t.Fatalf("expected danger toast for invalid relay_url, got %+v", resp.Toast)
	}
	resp = sendUIEvent(sdui.UIEvent{
		ActionID: "apply_relay",
		FormValues: map[string]any{
			"relay_url":     "https://relay.example.com/",
			"relay_secret":  "sec123",
			"relay_host_id": "my-mac",
		},
	})
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneSuccess || gw.Status().RelayURL != "https://relay.example.com/h/my-mac" {
		t.Fatalf("unexpected apply_relay valid: toast=%+v relay=%q", resp.Toast, gw.Status().RelayURL)
	}
	resp = sendUIEvent(sdui.UIEvent{
		ActionID:   "apply_relay",
		FormValues: map[string]any{"relay_url": "   "},
	})
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneSuccess || gw.Status().RelayURL != "" {
		t.Fatalf("unexpected apply_relay disable: toast=%+v relay=%q", resp.Toast, gw.Status().RelayURL)
	}

	// 8. route:<mode> switches PreferredNetwork.
	for _, mode := range []string{"lan", "tailscale", "custom", "relay", "auto"} {
		_ = sendUIEvent(sdui.UIEvent{ActionID: "route:" + mode})
		if got := gw.Status().PreferredNetwork; got != mode {
			t.Fatalf("route:%s => PreferredNetwork=%q", mode, got)
		}
	}

	// 9. revoke:<id> handles nonexistent (no toast), persist error (danger toast), and valid revocation (warning toast).
	resp = sendUIEvent(sdui.UIEvent{ActionID: "revoke:dev-missing"})
	if resp.Toast != nil {
		t.Fatalf("expected nil toast for missing device revoke, got %+v", resp.Toast)
	}

	dev, _, err := gw.auth.ExchangePairingCode(gw.Status().PairingCode, "Test iPad", "cid-ui")
	if err != nil {
		t.Fatalf("pair device for UI revoke: %v", err)
	}

	// Force persist error to verify danger toast on revoke failure.
	origPath := gw.auth.path
	blocker := filepath.Join(t.TempDir(), "blocker")
	_ = os.WriteFile(blocker, []byte("x"), 0o600)
	gw.auth.path = filepath.Join(blocker, "nested", "devices.json")
	resp = sendUIEvent(sdui.UIEvent{ActionID: "revoke:" + dev.ID})
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneDanger {
		t.Fatalf("expected danger toast on revoke persist error, got %+v", resp.Toast)
	}
	gw.auth.path = origPath

	resp = sendUIEvent(sdui.UIEvent{ActionID: "revoke:" + dev.ID})
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneWarning || len(gw.Status().Devices) != 0 {
		t.Fatalf("expected warning toast & 0 devices after revoke, toast=%+v devs=%d", resp.Toast, len(gw.Status().Devices))
	}

	// 10. Unknown action renders cleanly with nil toast.
	resp = sendUIEvent(sdui.UIEvent{ActionID: "unknown_noop_action"})
	if resp.Toast != nil || resp.CopyText != "" {
		t.Fatalf("expected nil toast & empty CopyText for unknown action")
	}
}
