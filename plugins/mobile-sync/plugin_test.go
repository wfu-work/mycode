package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wfu/mycode/sdk/plugin-go/plugintest"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

func TestMobileSyncGatewayAuthProxySSEQRAndUICompliance(t *testing.T) {
	plugintest.ValidateManifestFile(t, "manifest.json")

	const internalSecret = "host_loopback_internal_secret_99"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/health":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "host_name": "StudioMac"})
		case "/api/v1/snapshot":
			if r.Header.Get("Authorization") != "Bearer "+internalSecret {
				http.Error(w, "bad internal auth", http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"host": map[string]any{"name": "StudioMac"}, "event_seq": 7})
		case "/api/v1/events":
			if r.Header.Get("Authorization") != "Bearer "+internalSecret {
				http.Error(w, "bad internal auth", http.StatusUnauthorized)
				return
			}
			if r.URL.Query().Get("token") != "" {
				http.Error(w, "external token leaked in query", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprint(w, "event: delta\ndata: {\"seq\":8}\n\n")
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	devicesPath := filepath.Join(t.TempDir(), "remote-devices.json")
	gw := newMobileGateway(func(context.Context) (*sidecar.RemoteBridgeEndpoint, error) {
		return &sidecar.RemoteBridgeEndpoint{
			BaseURL:     upstream.URL,
			Token:       internalSecret,
			HostName:    "StudioMac",
			DevicesPath: devicesPath,
		}, nil
	})
	gw.detectTS = func(context.Context) string { return "https://studio.tailnet.ts.net" }
	gw.applyConfig(map[string]any{
		"enabled":     true,
		"listen_addr": "127.0.0.1:0",
	})

	if err := gw.Start(context.Background()); err != nil {
		t.Fatalf("gw.Start: %v", err)
	}
	defer gw.Stop()

	st := gw.Status()
	if !st.Running || st.PairingCode == "" || st.ListenAddr == "" {
		t.Fatalf("unexpected gateway status: %+v", st)
	}
	baseURL := "http://" + st.ListenAddr

	// 1. Unauthenticated request is rejected with 401.
	resp, err := http.Get(baseURL + "/api/v1/snapshot")
	if err != nil {
		t.Fatalf("unauth snapshot: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauth snapshot, got %d", resp.StatusCode)
	}

	// 2. Pair mobile device using one-time pairing code.
	pairBody, _ := json.Marshal(map[string]string{"code": st.PairingCode, "device_name": "iPhone 16 Pro"})
	pairResp, err := http.Post(baseURL+"/api/v1/pair", "application/json", bytes.NewReader(pairBody))
	if err != nil {
		t.Fatalf("POST /api/v1/pair: %v", err)
	}
	var paired struct {
		DeviceID   string       `json:"device_id"`
		DeviceName string       `json:"device_name"`
		Token      string       `json:"token"`
		Device     PublicDevice `json:"device"`
		Host       struct {
			Name   string `json:"name"`
			Online bool   `json:"online"`
		} `json:"host"`
	}
	_ = json.NewDecoder(pairResp.Body).Decode(&paired)
	pairResp.Body.Close()
	if pairResp.StatusCode != http.StatusOK || paired.Token == "" || paired.DeviceID == "" || paired.DeviceName != "iPhone 16 Pro" || paired.Host.Name != "StudioMac" || paired.Device.Name != "iPhone 16 Pro" {
		t.Fatalf("pairing failed: status=%d payload=%+v", pairResp.StatusCode, paired)
	}

	// 3. Authenticated snapshot proxies cleanly and swaps external token -> internal loopback token.
	req, _ := http.NewRequest(http.MethodGet, baseURL+"/api/v1/snapshot", nil)
	req.Header.Set("Authorization", "Bearer "+paired.Token)
	snapResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("authed snapshot: %v", err)
	}
	snapBytes, _ := io.ReadAll(snapResp.Body)
	snapResp.Body.Close()
	if snapResp.StatusCode != http.StatusOK || !strings.Contains(string(snapBytes), "StudioMac") {
		t.Fatalf("unexpected proxied snapshot: status=%d body=%s", snapResp.StatusCode, string(snapBytes))
	}

	// 4. SSE streaming via ?token= strips external token before forwarding to loopback host.
	sseResp, err := http.Get(baseURL + "/api/v1/events?token=" + paired.Token)
	if err != nil {
		t.Fatalf("SSE request: %v", err)
	}
	line, _ := bufio.NewReader(sseResp.Body).ReadString('\n')
	sseResp.Body.Close()
	if sseResp.StatusCode != http.StatusOK || !strings.Contains(line, "event: delta") {
		t.Fatalf("unexpected SSE response: status=%d line=%q", sseResp.StatusCode, line)
	}

	// 5. QR PNG Data URI generation + Tailscale detection + Custom URL priority.
	gw.ToggleQR()
	gw.DetectTailscale(context.Background())
	if err := gw.SetCustomURL("https://mycode.example.com"); err != nil {
		t.Fatalf("SetCustomURL: %v", err)
	}
	st2 := gw.Status()
	if st2.PairingURL != "https://mycode.example.com" {
		t.Fatalf("expected custom URL to outrank tailscale/LAN in auto mode, got %q", st2.PairingURL)
	}
	if !strings.Contains(st2.PairingURI, "host=") {
		t.Fatalf("expected canonical host= query param in PairingURI, got %q", st2.PairingURI)
	}
	if !strings.HasPrefix(st2.QRDataURI, "data:image/png;base64,") {
		t.Fatalf("expected valid PNG data URI for QR image, got prefix %q", st2.QRDataURI[:min(30, len(st2.QRDataURI))])
	}

	// 6. Revoking device immediately invalidates bearer token.
	ok, err := gw.RevokeDevice(paired.Device.ID)
	if err != nil || !ok {
		t.Fatalf("RevokeDevice: ok=%v err=%v", ok, err)
	}
	req2, _ := http.NewRequest(http.MethodGet, baseURL+"/api/v1/snapshot", nil)
	req2.Header.Set("Authorization", "Bearer "+paired.Token)
	revResp, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatalf("revoked check: %v", err)
	}
	revResp.Body.Close()
	if revResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 after revocation, got %d", revResp.StatusCode)
	}

	// 7. PipeHarness RPC & Arc SDUI compliance across settings, page, and footer slot.
	h := plugintest.StartPipeHarness(t, "mycode-mobile-sync", func(in io.Reader, out io.Writer) *sidecar.Server {
		s := buildServer(in, out, gw)
		s.OnInit(nil)
		return s
	})
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "settings:mobile", Kind: "settings", Route: "mobile"})
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "page:mobile", Kind: "page", Route: "mobile"})
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "slot:sidebar.footer.widgets", Kind: "slot", SlotID: sdui.SlotSidebarFooterWidgets})
}
