package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
	"github.com/wfu/mycode/sdk/relayclient"
	"golang.org/x/net/websocket"
)

func TestMobileSyncDecouplesLANAndRelayZeroPortsByDefault(t *testing.T) {
	gw := newMobileGateway(nil)
	gw.applyConfig(map[string]any{})
	st := gw.Status()
	if st.Running || st.Enabled || st.RelayRunning || st.ListenAddr != "" {
		t.Fatalf("expected zero listeners and disabled LAN/Relay by default, got %+v", st)
	}
	if hasActiveTailscaleServe([]byte(`{}`)) {
		t.Fatalf("empty tailscale serve json must not be treated as active")
	}
	if !hasActiveTailscaleServe([]byte(`{"Web":{"studio.ts.net:443":{"Handlers":{"/":{}}}}}`)) {
		t.Fatalf("expected active tailscale serve Web config detected")
	}
}

func TestMobileSyncPairExchangePersists0600SecretAndConnectsYamux(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/health" {
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "via": "yamux-no-lan"})
			return
		}
		http.NotFound(w, r)
	}))
	defer upstream.Close()

	const issuedTok = "mcs_test_pair_token_999"
	const issuedHost = "host-sync-01"
	var mu sync.Mutex
	var activeSess *yamux.Session

	relayMux := http.NewServeMux()
	relayMux.HandleFunc("/api/relay/v1/pair/exchange", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true,
			"data": relayclient.PairResult{
				HostGUID:    "hg-1",
				RelayHostID: issuedHost,
				HostName:    "StudioMac",
				HostToken:   issuedTok,
			},
		})
	})
	relayMux.Handle("/tunnel/register", websocket.Handler(func(ws *websocket.Conn) {
		if ws.Request().Header.Get("Authorization") != "Bearer "+issuedTok {
			return
		}
		ws.PayloadType = websocket.BinaryFrame
		sess, err := yamux.Client(ws, yamux.DefaultConfig())
		if err != nil {
			return
		}
		mu.Lock()
		activeSess = sess
		mu.Unlock()
		<-sess.CloseChan()
	}))
	relayTS := httptest.NewServer(relayMux)
	defer relayTS.Close()

	stateDir := t.TempDir()
	gw := newMobileGateway(func(context.Context) (*sidecar.RemoteBridgeEndpoint, error) {
		return &sidecar.RemoteBridgeEndpoint{
			BaseURL:     upstream.URL,
			Token:       "loopback-secret",
			HostName:    "StudioMac",
			DevicesPath: filepath.Join(stateDir, "remote-devices.json"),
		}, nil
	})
	gw.setStateDir(stateDir)
	defer gw.Stop()

	res, err := gw.PairWithCode(context.Background(), relayTS.URL, "ABCD-EFGH")
	if err != nil {
		t.Fatalf("PairWithCode: %v", err)
	}
	if res.HostToken != issuedTok || res.RelayHostID != issuedHost {
		t.Fatalf("unexpected pair result: %+v", res)
	}

	// Verify 0600 relay-secret persistence.
	secPath := filepath.Join(stateDir, "relay-secret")
	info, err := os.Stat(secPath)
	if err != nil {
		t.Fatalf("stat relay-secret: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("expected relay-secret mode 0600, got %#o", perm)
	}
	rawSec, _ := os.ReadFile(secPath)
	if strings.TrimSpace(string(rawSec)) != issuedTok {
		t.Fatalf("unexpected relay-secret contents: %q", string(rawSec))
	}

	// Wait for outbound yamux tunnel to reach connected WITHOUT LAN listener running.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if gw.Status().RelayRunning {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	st := gw.Status()
	if !st.RelayRunning || st.Running || st.ListenAddr != "" {
		t.Fatalf("expected RelayRunning=true with LAN Running=false, got %+v", st)
	}

	// Proxy /api/v1/health directly through the yamux session.
	mu.Lock()
	sess := activeSess
	mu.Unlock()
	if sess == nil {
		t.Fatalf("expected active yamux session on mock relay")
	}
	stream, err := sess.Open()
	if err != nil {
		t.Fatalf("open yamux stream: %v", err)
	}
	defer stream.Close()
	_, _ = io.WriteString(stream, "GET /api/v1/health HTTP/1.1\r\nHost: host\r\nConnection: close\r\n\r\n")
	respBytes, err := io.ReadAll(stream)
	if err != nil {
		t.Fatalf("read proxied response: %v", err)
	}
	if !strings.Contains(string(respBytes), `"via":"yamux-no-lan"`) {
		t.Fatalf("expected proxied /api/v1/health over yamux, got: %s", string(respBytes))
	}
}

func TestMobileSyncOAuthLoopbackFlow(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	}))
	defer upstream.Close()

	const issuedTok = "mcs_oauth_token_777"
	relayMux := http.NewServeMux()
	relayMux.HandleFunc("/api/relay/v1/oauth/exchange", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true,
			"data": relayclient.PairResult{
				HostGUID:    "hg-oauth",
				RelayHostID: "host-oauth-01",
				HostName:    "OAuthMac",
				HostToken:   issuedTok,
			},
		})
	})
	relayMux.Handle("/tunnel/register", websocket.Handler(func(ws *websocket.Conn) {
		if ws.Request().Header.Get("Authorization") != "Bearer "+issuedTok {
			return
		}
		ws.PayloadType = websocket.BinaryFrame
		sess, err := yamux.Client(ws, yamux.DefaultConfig())
		if err != nil {
			return
		}
		<-sess.CloseChan()
	}))
	relayTS := httptest.NewServer(relayMux)
	defer relayTS.Close()

	stateDir := t.TempDir()
	gw := newMobileGateway(func(context.Context) (*sidecar.RemoteBridgeEndpoint, error) {
		return &sidecar.RemoteBridgeEndpoint{
			BaseURL:     upstream.URL,
			Token:       "loopback-secret",
			HostName:    "OAuthMac",
			DevicesPath: filepath.Join(stateDir, "remote-devices.json"),
		}, nil
	})
	gw.setStateDir(stateDir)
	var openedURL string
	gw.openBrowser = func(u string) error { openedURL = u; return nil }
	defer gw.Stop()

	sess, err := gw.StartOAuthConnect(context.Background(), relayTS.URL)
	if err != nil {
		t.Fatalf("StartOAuthConnect: %v", err)
	}
	if openedURL != sess.AuthURL || !strings.Contains(openedURL, "/connect/mycode?") {
		t.Fatalf("unexpected opened browser URL: %q", openedURL)
	}

	// Mismatched state is rejected with 400.
	badResp, err := http.Get(sess.CallbackURL + "?code=oc_1&state=bad")
	if err != nil {
		t.Fatalf("bad state callback: %v", err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for state mismatch, got %d", badResp.StatusCode)
	}

	// Valid callback exchanges code, persists 0600 secret, and connects yamux.
	okResp, err := http.Get(sess.CallbackURL + "?code=oc_ok&state=" + url.QueryEscape(sess.State))
	if err != nil {
		t.Fatalf("valid callback: %v", err)
	}
	_ = okResp.Body.Close()
	if okResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on valid callback, got %d", okResp.StatusCode)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if gw.Status().RelayRunning {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !gw.Status().RelayRunning {
		t.Fatalf("expected relay connected after OAuth loopback exchange, status=%+v", gw.Status())
	}
	rawSec, err := os.ReadFile(filepath.Join(stateDir, "relay-secret"))
	if err != nil || strings.TrimSpace(string(rawSec)) != issuedTok {
		t.Fatalf("expected persisted oauth token, got %q err=%v", string(rawSec), err)
	}
}

func TestMobileSyncRedesignedTabsAndPersistedState(t *testing.T) {
	stateDir := t.TempDir()
	gw := newMobileGateway(nil)
	gw.setStateDir(stateDir)
	gw.cfg.PreferredNetwork = "relay"
	gw.cfg.RelayEnabled = true
	gw.cfg.RelayURL = "https://relay.example.com"
	gw.cfg.RelayHostID = "studio-mac"
	gw.savePersistedState()

	// Fresh gateway restores persisted state cleanly from 0600 gateway-state.json.
	gw2 := newMobileGateway(nil)
	gw2.setStateDir(stateDir)
	gw2.loadPersistedState()
	if !gw2.cfg.RelayEnabled || gw2.cfg.RelayURL != "https://relay.example.com" || gw2.cfg.RelayHostID != "studio-mac" || gw2.cfg.PreferredNetwork != "relay" {
		t.Fatalf("persisted gateway state did not reload: %+v", gw2.cfg)
	}

	// Verify all 3 redesigned tabs produce valid SDUI trees within limits.
	st := gw2.Status()
	st.PairingCode = "A1B2C3D4"
	st.Devices = []PublicDevice{
		{ID: "dev-iphone", Name: "iPhone 16 Pro", HasAPNS: true, LastSeenAt: time.Now()},
	}
	for tab := 0; tab < 3; tab++ {
		resp := renderMobileSyncView(sdui.ViewRequest{Kind: "settings", Route: "mobile"}, st, tab)
		if resp == nil || resp.Root == nil {
			t.Fatalf("tab %d returned nil root", tab)
		}
		if err := sdui.ValidateTree(resp.Root); err != nil {
			t.Fatalf("tab %d invalid SDUI tree: %v", tab, err)
		}
	}
}
