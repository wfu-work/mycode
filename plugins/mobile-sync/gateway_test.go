package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

func TestMobileGateway_ApplyConfigAndMutators(t *testing.T) {
	gw := newMobileGateway(nil)
	gw.detectTS = func(context.Context) string { return "" }

	// nil config is a no-op; defaults keep both LAN and Relay disabled (zero inbound ports).
	gw.applyConfig(nil)
	if gw.cfg.Enabled || gw.cfg.RelayEnabled || gw.cfg.ListenAddr != "0.0.0.0:8420" || gw.cfg.PreferredNetwork != "auto" {
		t.Fatalf("unexpected default cfg after nil applyConfig: %+v", gw.cfg)
	}

	// Full config applies and normalizes fields.
	gw.applyConfig(map[string]any{
		"enabled":           false,
		"listen_addr":       " 127.0.0.1:0 ",
		"preferred_network": "  TAILSCALE  ",
		"custom_sync_url":   "https://my.example.com/sub/?a=1#frag",
		"relay_enabled":     true,
		"relay_url":         " https://relay.example.com/// ",
		"relay_secret":      "  shh-secret  ",
		"relay_host_id":     "  host-42  ",
	})
	if gw.cfg.Enabled {
		t.Fatalf("expected enabled=false")
	}
	if gw.cfg.ListenAddr != "127.0.0.1:0" {
		t.Fatalf("listen_addr = %q", gw.cfg.ListenAddr)
	}
	if gw.cfg.PreferredNetwork != "tailscale" {
		t.Fatalf("preferred_network = %q", gw.cfg.PreferredNetwork)
	}
	if gw.customURL != "https://my.example.com/sub" {
		t.Fatalf("customURL = %q", gw.customURL)
	}
	if !gw.cfg.RelayEnabled || gw.cfg.RelayURL != "https://relay.example.com" || gw.cfg.RelaySecret != "shh-secret" || gw.cfg.RelayHostID != "host-42" {
		t.Fatalf("unexpected relay config: %+v", gw.cfg)
	}

	// Invalid custom_sync_url clears g.customURL; blank listen_addr/preferred_network are ignored.
	gw.applyConfig(map[string]any{
		"listen_addr":       "   ",
		"preferred_network": "",
		"custom_sync_url":   "ftp://invalid.example.com",
	})
	if gw.cfg.ListenAddr != "127.0.0.1:0" || gw.cfg.PreferredNetwork != "tailscale" {
		t.Fatalf("blank fields should not overwrite existing cfg: %+v", gw.cfg)
	}
	if gw.customURL != "" {
		t.Fatalf("expected invalid custom_sync_url to clear customURL, got %q", gw.customURL)
	}

	// SetCustomURL: valid, invalid, and clear.
	gw.qrURI = "stale"
	gw.qrDataURI = "stale"
	if err := gw.SetCustomURL("example.com:9443/api/?x=1"); err != nil {
		t.Fatalf("SetCustomURL valid: %v", err)
	}
	if gw.customURL != "http://example.com:9443/api" || gw.qrURI != "" || gw.qrDataURI != "" {
		t.Fatalf("unexpected state after SetCustomURL: custom=%q qr=%q", gw.customURL, gw.qrURI)
	}
	if err := gw.SetCustomURL("ftp://nope.example.com"); err == nil {
		t.Fatalf("expected error for invalid scheme")
	}
	if gw.customURL != "http://example.com:9443/api" {
		t.Fatalf("invalid SetCustomURL should preserve existing customURL, got %q", gw.customURL)
	}
	if err := gw.SetCustomURL("   "); err != nil {
		t.Fatalf("SetCustomURL clear: %v", err)
	}
	if gw.customURL != "" || gw.cfg.CustomSyncURL != "" {
		t.Fatalf("expected custom URL cleared, got %q / %q", gw.customURL, gw.cfg.CustomSyncURL)
	}

	// SetPreferredNetwork: valid modes and ignored invalid mode.
	for _, m := range []string{"auto", "lan", "tailscale", "custom", "relay", "  LAN  "} {
		gw.qrURI = "cached"
		gw.SetPreferredNetwork(m)
		want := strings.ToLower(strings.TrimSpace(m))
		if gw.cfg.PreferredNetwork != want || gw.qrURI != "" {
			t.Fatalf("SetPreferredNetwork(%q) => %q (qr=%q)", m, gw.cfg.PreferredNetwork, gw.qrURI)
		}
	}
	gw.SetPreferredNetwork("carrier-pigeon")
	if gw.cfg.PreferredNetwork != "lan" {
		t.Fatalf("invalid preferred network should be ignored, got %q", gw.cfg.PreferredNetwork)
	}

	// SetRelay: validation, secret preservation, disable.
	if err := gw.SetRelay(true, "ftp://bad.relay", "sec", "h1"); err == nil || !strings.Contains(err.Error(), "invalid relay url") {
		t.Fatalf("expected invalid relay url error, got %v", err)
	}
	if err := gw.SetRelay(true, "https://relay.mycode.dev/", "top-secret", "studio mac"); err != nil {
		t.Fatalf("SetRelay valid: %v", err)
	}
	if gw.cfg.RelaySecret != "top-secret" || gw.cfg.RelayURL != "https://relay.mycode.dev" || gw.cfg.RelayHostID != "studio mac" {
		t.Fatalf("unexpected relay cfg: %+v", gw.cfg)
	}
	// Empty secret must keep previous secret.
	if err := gw.SetRelay(true, "https://relay2.mycode.dev", "", ""); err != nil {
		t.Fatalf("SetRelay update without secret: %v", err)
	}
	if gw.cfg.RelaySecret != "top-secret" || gw.cfg.RelayHostID != "" {
		t.Fatalf("empty secret should keep previous secret: %+v", gw.cfg)
	}
	if err := gw.SetRelay(false, "", "", ""); err != nil {
		t.Fatalf("SetRelay disable: %v", err)
	}
	if gw.cfg.RelayEnabled {
		t.Fatalf("expected RelayEnabled=false")
	}

	// setError, RefreshPairingCode (nil auth), DetectTailscale (nil & mock), RevokeDevice (nil auth), ToggleQR.
	gw.setError("  bridge disconnected  ")
	if got := gw.Status().LastError; got != "bridge disconnected" {
		t.Fatalf("LastError = %q", got)
	}
	if code := gw.RefreshPairingCode(); code != "" {
		t.Fatalf("RefreshPairingCode with nil auth = %q, want empty", code)
	}
	if ok, err := gw.RevokeDevice("dev-1"); ok || err != nil {
		t.Fatalf("RevokeDevice with nil auth = (%v, %v), want (false, nil)", ok, err)
	}
	gw.detectTS = nil
	if ts := gw.DetectTailscale(context.Background()); ts != "" {
		t.Fatalf("DetectTailscale with nil probe = %q", ts)
	}
	gw.detectTS = func(context.Context) string { return "  https://mac.tailnet.ts.net  " }
	if ts := gw.DetectTailscale(context.Background()); ts != "https://mac.tailnet.ts.net" {
		t.Fatalf("DetectTailscale = %q", ts)
	}
	if !gw.ToggleQR() || gw.ToggleQR() {
		t.Fatalf("ToggleQR did not alternate true/false")
	}
}

func TestMobileGateway_SelectPairingURLAndCanonicalURI(t *testing.T) {
	const (
		lanURL       = "http://192.168.1.50:8420"
		tailscaleURL = "https://studio.tailnet.ts.net"
		customURL    = "https://custom.example.com:9443"
		relayBase    = "https://relay.example.com"
		relayHost    = "mac mini/1"
	)
	relayWithHost := relayBase + "/h/" + url.PathEscape(relayHost)

	cases := []struct {
		name      string
		pref      string
		relayOn   bool
		relayURL  string
		relayHost string
		custom    string
		tailscale string
		lan       string
		wantURL   string
		wantRelay string
	}{
		{
			name:      "auto prefers relay over all others",
			pref:      "auto",
			relayOn:   true,
			relayURL:  relayBase,
			relayHost: relayHost,
			custom:    customURL,
			tailscale: tailscaleURL,
			lan:       lanURL,
			wantURL:   relayWithHost,
			wantRelay: relayWithHost,
		},
		{
			name:      "auto relay without host_id uses bare relay URL",
			pref:      "auto",
			relayOn:   true,
			relayURL:  relayBase,
			custom:    customURL,
			tailscale: tailscaleURL,
			lan:       lanURL,
			wantURL:   relayBase,
			wantRelay: relayBase,
		},
		{
			name:      "auto falls back to custom when relay disabled",
			pref:      "auto",
			relayOn:   false,
			relayURL:  relayBase,
			custom:    customURL,
			tailscale: tailscaleURL,
			lan:       lanURL,
			wantURL:   customURL,
		},
		{
			name:      "auto falls back to tailscale when custom absent",
			pref:      "auto",
			tailscale: tailscaleURL,
			lan:       lanURL,
			wantURL:   tailscaleURL,
		},
		{
			name:    "auto falls back to lan when only lan exists",
			pref:    "auto",
			lan:     lanURL,
			wantURL: lanURL,
		},
		{
			name:    "auto returns empty when nothing available",
			pref:    "auto",
			wantURL: "",
		},
		{
			name:      "preferred relay selects relay",
			pref:      "relay",
			relayOn:   true,
			relayURL:  relayBase,
			relayHost: "h1",
			custom:    customURL,
			tailscale: tailscaleURL,
			lan:       lanURL,
			wantURL:   relayBase + "/h/h1",
			wantRelay: relayBase + "/h/h1",
		},
		{
			name:      "preferred relay falls back to auto when relay missing",
			pref:      "relay",
			custom:    customURL,
			tailscale: tailscaleURL,
			lan:       lanURL,
			wantURL:   customURL,
		},
		{
			name:      "preferred custom selects custom over relay",
			pref:      "custom",
			relayOn:   true,
			relayURL:  relayBase,
			custom:    customURL,
			tailscale: tailscaleURL,
			lan:       lanURL,
			wantURL:   customURL,
			wantRelay: relayBase,
		},
		{
			name:      "preferred custom falls back to auto when custom missing",
			pref:      "custom",
			tailscale: tailscaleURL,
			lan:       lanURL,
			wantURL:   tailscaleURL,
		},
		{
			name:      "preferred tailscale selects tailscale over relay and custom",
			pref:      "tailscale",
			relayOn:   true,
			relayURL:  relayBase,
			custom:    customURL,
			tailscale: tailscaleURL,
			lan:       lanURL,
			wantURL:   tailscaleURL,
			wantRelay: relayBase,
		},
		{
			name:    "preferred tailscale falls back to lan when tailscale missing",
			pref:    "tailscale",
			lan:     lanURL,
			wantURL: lanURL,
		},
		{
			name:      "preferred lan selects lan over relay custom and tailscale",
			pref:      "lan",
			relayOn:   true,
			relayURL:  relayBase,
			custom:    customURL,
			tailscale: tailscaleURL,
			lan:       lanURL,
			wantURL:   lanURL,
			wantRelay: relayBase,
		},
		{
			name:      "preferred lan falls back to auto when lan missing",
			pref:      "lan",
			tailscale: tailscaleURL,
			wantURL:   tailscaleURL,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gw := newMobileGateway(nil)
			gw.cfg.PreferredNetwork = tc.pref
			gw.cfg.RelayEnabled = tc.relayOn
			gw.cfg.RelayURL = tc.relayURL
			gw.cfg.RelayHostID = tc.relayHost
			gw.customURL = tc.custom
			gw.tailscale = tc.tailscale
			gw.lanURL = tc.lan
			gw.pairingCode = "ABCD1234"

			st := gw.Status()
			if st.PairingURL != tc.wantURL {
				t.Fatalf("PairingURL = %q, want %q", st.PairingURL, tc.wantURL)
			}
			if st.RelayURL != tc.wantRelay {
				t.Fatalf("RelayURL = %q, want %q", st.RelayURL, tc.wantRelay)
			}
			if tc.wantURL == "" {
				if st.PairingURI != "" {
					t.Fatalf("expected empty PairingURI, got %q", st.PairingURI)
				}
				return
			}
			// Verify canonical mycode://pair?host=...&code=... format.
			u, err := url.Parse(st.PairingURI)
			if err != nil {
				t.Fatalf("parse PairingURI %q: %v", st.PairingURI, err)
			}
			if u.Scheme != "mycode" || u.Host != "pair" {
				t.Fatalf("unexpected scheme/host in %q", st.PairingURI)
			}
			if gotHost := u.Query().Get("host"); gotHost != tc.wantURL {
				t.Fatalf("PairingURI host param = %q, want %q", gotHost, tc.wantURL)
			}
			if gotCode := u.Query().Get("code"); gotCode != "ABCD1234" {
				t.Fatalf("PairingURI code param = %q, want ABCD1234", gotCode)
			}
		})
	}

	// Verify QR caching and invalidation when route changes.
	gw := newMobileGateway(nil)
	gw.lanURL = lanURL
	gw.tailscale = tailscaleURL
	gw.pairingCode = "11223344"
	if st := gw.Status(); st.QRDataURI != "" {
		t.Fatalf("expected empty QRDataURI when ShowQR=false")
	}
	gw.ToggleQR()
	st1 := gw.Status()
	if !strings.HasPrefix(st1.QRDataURI, "data:image/png;base64,") {
		t.Fatalf("expected PNG data URI when ShowQR=true")
	}
	st2 := gw.Status()
	if st2.QRDataURI != st1.QRDataURI {
		t.Fatalf("expected cached QRDataURI on repeated Status()")
	}
	gw.SetPreferredNetwork("lan")
	st3 := gw.Status()
	if st3.QRDataURI == "" || st3.QRDataURI == st1.QRDataURI {
		t.Fatalf("expected QRDataURI to regenerate after switching preferred network")
	}
}

func TestMobileGateway_StartStopErrorPathsAndRestart(t *testing.T) {
	t.Run("nil fetcher returns error", func(t *testing.T) {
		gw := newMobileGateway(nil)
		gw.cfg.ListenAddr = "127.0.0.1:0"
		if err := gw.Start(context.Background()); err == nil {
			t.Fatalf("expected error when fetchEndpoint is nil")
		}
	})

	t.Run("fetcher error sets LastError", func(t *testing.T) {
		gw := newMobileGateway(func(context.Context) (*sidecar.RemoteBridgeEndpoint, error) {
			return nil, errors.New("bridge unavailable")
		})
		gw.cfg.ListenAddr = "127.0.0.1:0"
		if err := gw.Start(context.Background()); err == nil {
			t.Fatalf("expected fetcher error")
		}
		if got := gw.Status().LastError; got != "bridge unavailable" {
			t.Fatalf("LastError = %q, want bridge unavailable", got)
		}
	})

	t.Run("nil or empty endpoint BaseURL sets LastError", func(t *testing.T) {
		for _, ep := range []*sidecar.RemoteBridgeEndpoint{nil, {BaseURL: "   "}} {
			gw := newMobileGateway(func(context.Context) (*sidecar.RemoteBridgeEndpoint, error) {
				return ep, nil
			})
			gw.cfg.ListenAddr = "127.0.0.1:0"
			if err := gw.Start(context.Background()); err == nil {
				t.Fatalf("expected empty bridge endpoint error")
			}
			if !strings.Contains(gw.Status().LastError, "empty host bridge endpoint") {
				t.Fatalf("unexpected LastError: %q", gw.Status().LastError)
			}
		}
	})

	t.Run("unparseable BaseURL sets LastError", func(t *testing.T) {
		gw := newMobileGateway(func(context.Context) (*sidecar.RemoteBridgeEndpoint, error) {
			return &sidecar.RemoteBridgeEndpoint{BaseURL: "://bad-url"}, nil
		})
		gw.cfg.ListenAddr = "127.0.0.1:0"
		if err := gw.Start(context.Background()); err == nil {
			t.Fatalf("expected URL parse error")
		}
		if gw.Status().LastError == "" {
			t.Fatalf("expected LastError populated")
		}
	})

	t.Run("corrupt devices file fails Start cleanly", func(t *testing.T) {
		corrupt := filepath.Join(t.TempDir(), "corrupt.json")
		if err := os.WriteFile(corrupt, []byte("{bad"), 0o600); err != nil {
			t.Fatalf("write corrupt: %v", err)
		}
		gw := newMobileGateway(func(context.Context) (*sidecar.RemoteBridgeEndpoint, error) {
			return &sidecar.RemoteBridgeEndpoint{
				BaseURL:     "http://127.0.0.1:1",
				DevicesPath: corrupt,
			}, nil
		})
		gw.cfg.ListenAddr = "127.0.0.1:0"
		if err := gw.Start(context.Background()); err == nil {
			t.Fatalf("expected auth store load error")
		}
		if gw.Status().LastError == "" {
			t.Fatalf("expected LastError populated")
		}
	})

	t.Run("invalid listen address fails Start cleanly", func(t *testing.T) {
		gw := newMobileGateway(func(context.Context) (*sidecar.RemoteBridgeEndpoint, error) {
			return &sidecar.RemoteBridgeEndpoint{
				BaseURL:     "http://127.0.0.1:1",
				DevicesPath: filepath.Join(t.TempDir(), "devices.json"),
			}, nil
		})
		gw.cfg.ListenAddr = "127.0.0.1:999999"
		if err := gw.Start(context.Background()); err == nil {
			t.Fatalf("expected net.Listen error")
		}
		if gw.Status().LastError == "" {
			t.Fatalf("expected LastError populated")
		}
	})

	t.Run("idempotent Start, clean Stop, listener-only Stop, and auth reuse across restart", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeJSONResp(w, http.StatusOK, map[string]any{"ok": true})
		}))
		defer upstream.Close()

		fetchCalls := 0
		gw := newMobileGateway(func(context.Context) (*sidecar.RemoteBridgeEndpoint, error) {
			fetchCalls++
			return &sidecar.RemoteBridgeEndpoint{
				BaseURL:     upstream.URL,
				Token:       "int-tok",
				DevicesPath: filepath.Join(t.TempDir(), "devices.json"),
			}, nil
		})
		gw.detectTS = func(context.Context) string { return "" }
		gw.cfg.ListenAddr = "127.0.0.1:0"
		gw.setError("previous error")

		if err := gw.Start(context.Background()); err != nil {
			t.Fatalf("Start: %v", err)
		}
		if gw.Status().LastError != "" || !gw.Status().Running {
			t.Fatalf("expected clean running status, got %+v", gw.Status())
		}
		addr1 := gw.Status().ListenAddr

		// Second Start is a no-op and does not invoke fetcher again.
		if err := gw.Start(context.Background()); err != nil {
			t.Fatalf("second Start: %v", err)
		}
		if fetchCalls != 1 || gw.Status().ListenAddr != addr1 {
			t.Fatalf("second Start should be idempotent: fetchCalls=%d addr=%q", fetchCalls, gw.Status().ListenAddr)
		}

		// Pair a device before stopping.
		_, tok, err := gw.auth.ExchangePairingCode(gw.Status().PairingCode, "Pixel", "cid")
		if err != nil {
			t.Fatalf("pair before stop: %v", err)
		}
		gw.ToggleQR()
		gw.Stop()

		stStopped := gw.Status()
		if stStopped.Running || stStopped.Enabled || stStopped.ShowQR {
			t.Fatalf("expected stopped state with ShowQR=false, got %+v", stStopped)
		}
		// Stopped listener must refuse connections.
		if conn, err := net.DialTimeout("tcp", addr1, 200*time.Millisecond); err == nil {
			conn.Close()
			t.Fatalf("expected listener %s to be closed after Stop", addr1)
		}
		// Idempotent Stop when already stopped.
		gw.Stop()

		// Listener-only fallback in Stop closes raw net.Listener when server == nil.
		rawLn, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("net.Listen: %v", err)
		}
		rawAddr := rawLn.Addr().String()
		gw.mu.Lock()
		gw.listener = rawLn
		gw.mu.Unlock()
		gw.Stop()
		if conn, err := net.DialTimeout("tcp", rawAddr, 200*time.Millisecond); err == nil {
			conn.Close()
			t.Fatalf("expected raw listener closed by Stop")
		}

		// Restarting gateway reuses existing auth store so paired token remains valid.
		if err := gw.Start(context.Background()); err != nil {
			t.Fatalf("restart Start: %v", err)
		}
		defer gw.Stop()
		if _, err := gw.auth.Authenticate(tok); err != nil {
			t.Fatalf("paired token should remain valid across restart: %v", err)
		}
	})
}

func TestMobileGateway_AllowPairAttemptRateLimit(t *testing.T) {
	gw := newMobileGateway(nil)

	// 10 attempts from same IP across varying ephemeral ports succeed; 11th is rejected.
	for i := range 10 {
		addr := "192.0.2.10:" + string(rune('1'+i%9)) + "000"
		if !gw.allowPairAttempt(addr) {
			t.Fatalf("attempt %d should be allowed", i+1)
		}
	}
	if gw.allowPairAttempt("192.0.2.10:59999") {
		t.Fatalf("11th attempt from same IP must be rejected")
	}

	// Distinct IP gets an independent quota.
	if !gw.allowPairAttempt("192.0.2.11:50001") {
		t.Fatalf("distinct IP must not be rate-limited by 192.0.2.10")
	}

	// Raw IP without port is accepted and tracked properly.
	for range 10 {
		if !gw.allowPairAttempt("192.0.2.20") {
			t.Fatalf("raw IP attempt within budget failed")
		}
	}
	if gw.allowPairAttempt("192.0.2.20") {
		t.Fatalf("11th raw IP attempt must be rejected")
	}

	// Stale timestamps older than 1 minute are pruned immediately without sleeping.
	gw.mu.Lock()
	old := time.Now().Add(-2 * time.Minute)
	gw.pairTries["192.0.2.10"] = []time.Time{old, old, old, old, old, old, old, old, old, old}
	gw.mu.Unlock()

	if !gw.allowPairAttempt("192.0.2.10:51234") {
		t.Fatalf("attempt after window expiry should be allowed")
	}
}

func TestMobileGateway_HTTPHandlerEndpointsSecurityAndProxyErrors(t *testing.T) {
	const internalTok = "loopback_secret_token"

	var lastUpstreamAuth string
	var lastUpstreamPath string
	var lastUpstreamQuery string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastUpstreamAuth = r.Header.Get("Authorization")
		lastUpstreamPath = r.URL.Path
		lastUpstreamQuery = r.URL.RawQuery
		switch r.URL.Path {
		case "/api/v1/health":
			writeJSONResp(w, http.StatusOK, map[string]any{
				"ok":             true,
				"host_id":        "host-99",
				"host_name":      "WorkstationPro",
				"tailscale_host": "https://ws.tailnet.ts.net",
				"version":        "2.4.0",
			})
		case "/api/v1/desktop/subscribe":
			writeJSONResp(w, http.StatusOK, map[string]any{"subscribed": true})
		case "/api/v1/snapshot":
			writeJSONResp(w, http.StatusOK, map[string]any{"snapshot": "ok"})
		default:
			writeJSONResp(w, http.StatusOK, map[string]any{"path": r.URL.Path})
		}
	}))
	defer upstream.Close()

	upURL, _ := url.Parse(upstream.URL)
	auth, err := newDeviceAuthStore(filepath.Join(t.TempDir(), "devices.json"))
	if err != nil {
		t.Fatalf("newDeviceAuthStore: %v", err)
	}
	gw := newMobileGateway(nil)
	gw.auth = auth
	gw.upstream = &sidecar.RemoteBridgeEndpoint{BaseURL: upstream.URL, Token: internalTok, HostName: "FallbackHost"}
	gw.lanURL = "http://10.0.0.5:8420"
	handler := gw.buildHTTPHandler(auth, newLoopbackReverseProxy(upURL, internalTok))

	// 1. GET /api/v1/health does not require auth and proxies upstream JSON.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"host_id":"host-99"`) {
		t.Fatalf("GET /api/v1/health => %d %s", rec.Code, rec.Body.String())
	}

	// 2. GET /api/v1/pair falls through to catch-all auth -> 401 (cannot pair over GET).
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/pair", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/v1/pair => %d, want 401", rec.Code)
	}

	// 3. POST /api/v1/pair invalid JSON -> 400.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/pair", strings.NewReader("{bad"))
	req.RemoteAddr = "198.51.100.1:40001"
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid json") {
		t.Fatalf("invalid json pair => %d %s", rec.Code, rec.Body.String())
	}

	// 4. POST /api/v1/pair wrong code -> 401.
	req = httptest.NewRequest(http.MethodPost, "/api/v1/pair", strings.NewReader(`{"code":"WRONG000","device_name":"Bad"}`))
	req.RemoteAddr = "198.51.100.1:40002"
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong code pair => %d %s", rec.Code, rec.Body.String())
	}

	// 5. POST /api/v1/pair valid code -> 200, returns token + host metadata, rotates pairing code, blocks replay.
	code := auth.CreatePairingCode(time.Minute)
	gw.pairingCode = code
	body, _ := json.Marshal(map[string]string{"code": code, "device_name": "iPhone 17", "client_id": "cli-1"})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/pair", bytes.NewReader(body))
	req.RemoteAddr = "198.51.100.2:40001"
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid pair => %d %s", rec.Code, rec.Body.String())
	}
	var pairRes struct {
		DeviceID   string         `json:"device_id"`
		DeviceName string         `json:"device_name"`
		Token      string         `json:"token"`
		Host       map[string]any `json:"host"`
		Device     PublicDevice   `json:"device"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &pairRes); err != nil {
		t.Fatalf("decode pair response: %v", err)
	}
	if pairRes.Token == "" || pairRes.DeviceID == "" || pairRes.DeviceName != "iPhone 17" {
		t.Fatalf("unexpected pair payload: %+v", pairRes)
	}
	if pairRes.Host["id"] != "host-99" || pairRes.Host["name"] != "WorkstationPro" ||
		pairRes.Host["tailscale_host"] != "https://ws.tailnet.ts.net" || pairRes.Host["version"] != "2.4.0" ||
		pairRes.Host["online"] != true {
		t.Fatalf("unexpected host info: %+v", pairRes.Host)
	}
	if gw.Status().PairingCode == "" || gw.Status().PairingCode == code {
		t.Fatalf("expected pairing code to rotate immediately after successful pair")
	}

	// Replaying the consumed code returns 401.
	req = httptest.NewRequest(http.MethodPost, "/api/v1/pair", bytes.NewReader(body))
	req.RemoteAddr = "198.51.100.2:40002"
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("replayed pair code => %d, want 401", rec.Code)
	}

	// 6. Rate limiting returns 429 after 10 attempts from the same IP.
	for i := range 10 {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/pair", strings.NewReader(`{"code":"BAD"}`))
		r.RemoteAddr = "198.51.100.9:50000"
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("rate-limit warmup %d got %d", i, w.Code)
		}
	}
	r429 := httptest.NewRequest(http.MethodPost, "/api/v1/pair", strings.NewReader(`{"code":"`+gw.Status().PairingCode+`"}`))
	r429.RemoteAddr = "198.51.100.9:50001"
	w429 := httptest.NewRecorder()
	handler.ServeHTTP(w429, r429)
	if w429.Code != http.StatusTooManyRequests || !strings.Contains(w429.Body.String(), "too many pairing attempts") {
		t.Fatalf("expected 429 rate limit, got %d %s", w429.Code, w429.Body.String())
	}

	// 7. GET /api/v1/devices: unauth -> 401; authed -> 200 without token_hash.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/devices", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth GET /api/v1/devices => %d, want 401", rec.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/devices", nil)
	req.Header.Set("Authorization", "BEARER "+pairRes.Token)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "token_hash") || !strings.Contains(rec.Body.String(), pairRes.DeviceID) {
		t.Fatalf("authed GET /api/v1/devices => %d %s", rec.Code, rec.Body.String())
	}

	// 8. POST /api/v1/devices/push-tokens: 401 unauth, 400 bad JSON, 200 valid update.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/devices/push-tokens", strings.NewReader(`{}`)))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth push-tokens => %d, want 401", rec.Code)
	}
	req = httptest.NewRequest(http.MethodPost, "/api/v1/devices/push-tokens", strings.NewReader(`{bad`))
	req.Header.Set("Authorization", "Bearer "+pairRes.Token)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad json push-tokens => %d, want 400", rec.Code)
	}
	req = httptest.NewRequest(http.MethodPost, "/api/v1/devices/push-tokens",
		strings.NewReader(`{"apns_device_token":"apns-tok-1","live_activity_push_token":"live-tok-2"}`))
	req.Header.Set("Authorization", "Bearer "+pairRes.Token)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid push-tokens => %d %s", rec.Code, rec.Body.String())
	}
	devs := auth.ListDevices()
	if len(devs) != 1 || !devs[0].HasAPNS || !devs[0].HasLiveToken {
		t.Fatalf("push tokens were not stored: %+v", devs)
	}

	// 9. Query ?token= security guardrail: rejected on /api/v1/snapshot, accepted on /api/v1/desktop/subscribe with token stripped.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/snapshot?token="+url.QueryEscape(pairRes.Token), nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("?token= on /api/v1/snapshot must be rejected with 401, got %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/desktop/subscribe?foo=bar&token="+url.QueryEscape(pairRes.Token), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("?token= on /api/v1/desktop/subscribe => %d %s", rec.Code, rec.Body.String())
	}
	if lastUpstreamPath != "/api/v1/desktop/subscribe" || lastUpstreamQuery != "foo=bar" || lastUpstreamAuth != "Bearer "+internalTok {
		t.Fatalf("upstream forwarding mismatch: path=%q query=%q auth=%q", lastUpstreamPath, lastUpstreamQuery, lastUpstreamAuth)
	}

	// Non-bearer Authorization scheme (Basic) must be rejected.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/snapshot", nil)
	req.Header.Set("Authorization", "Basic dXNlcjpwYXNz")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("Basic auth scheme => %d, want 401", rec.Code)
	}

	// Empty internalToken still strips external Authorization header before forwarding.
	handlerNoIntTok := gw.buildHTTPHandler(auth, newLoopbackReverseProxy(upURL, ""))
	req = httptest.NewRequest(http.MethodGet, "/api/v1/snapshot", nil)
	req.Header.Set("Authorization", "Bearer "+pairRes.Token)
	rec = httptest.NewRecorder()
	handlerNoIntTok.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || lastUpstreamAuth != "" {
		t.Fatalf("expected external Authorization stripped when internalToken empty: code=%d upstreamAuth=%q", rec.Code, lastUpstreamAuth)
	}

	// 10. DELETE /api/v1/devices/{id}: 401 unauth, 404 missing, 500 on persist error, 200 revokes.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/v1/devices/"+pairRes.DeviceID, nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth DELETE device => %d, want 401", rec.Code)
	}
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/devices/dev-nonexistent", nil)
	req.Header.Set("Authorization", "Bearer "+pairRes.Token)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("DELETE missing device => %d, want 404", rec.Code)
	}

	// Trigger 500 on UpdatePushTokens and RevokeDevice via unwritable path, then restore valid path.
	origPath := auth.path
	blocker := filepath.Join(t.TempDir(), "blocker")
	_ = os.WriteFile(blocker, []byte("x"), 0o600)
	auth.path = filepath.Join(blocker, "nested", "devices.json")

	req = httptest.NewRequest(http.MethodPost, "/api/v1/devices/push-tokens", strings.NewReader(`{"apns_device_token":"x"}`))
	req.Header.Set("Authorization", "Bearer "+pairRes.Token)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("push-tokens persist error => %d, want 500", rec.Code)
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/v1/devices/"+pairRes.DeviceID, nil)
	req.Header.Set("Authorization", "Bearer "+pairRes.Token)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("DELETE persist error => %d, want 500", rec.Code)
	}

	auth.path = origPath
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/devices/"+pairRes.DeviceID, nil)
	req.Header.Set("Authorization", "Bearer "+pairRes.Token)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE existing device => %d %s", rec.Code, rec.Body.String())
	}
	// Post-revocation request must be rejected with 401.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/devices", nil)
	req.Header.Set("Authorization", "Bearer "+pairRes.Token)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked device GET /api/v1/devices => %d, want 401", rec.Code)
	}
}

func TestMobileGateway_UnreachableLoopbackBridgeAndHostInfoFallbacks(t *testing.T) {
	// Bind and immediately close a local httptest.NewServer to get a guaranteed-closed loopback port.
	deadBridge := httptest.NewServer(http.NewServeMux())
	deadURL := deadBridge.URL
	deadBridge.Close()

	gw := newMobileGateway(func(context.Context) (*sidecar.RemoteBridgeEndpoint, error) {
		return &sidecar.RemoteBridgeEndpoint{
			BaseURL:     deadURL,
			Token:       "secret",
			HostName:    "",
			DevicesPath: filepath.Join(t.TempDir(), "devices.json"),
		}, nil
	})
	gw.detectTS = func(context.Context) string { return "" }
	gw.cfg.ListenAddr = "127.0.0.1:0"

	if err := gw.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer gw.Stop()

	st := gw.Status()
	baseURL := "http://" + st.ListenAddr

	// Pair succeeds even when host /api/v1/health is unreachable; resolveHostInfo falls back cleanly.
	pairBody, _ := json.Marshal(map[string]string{"code": st.PairingCode, "device_name": "Phone"})
	pairResp, err := http.Post(baseURL+"/api/v1/pair", "application/json", bytes.NewReader(pairBody))
	if err != nil {
		t.Fatalf("POST /api/v1/pair: %v", err)
	}
	var paired struct {
		Token string         `json:"token"`
		Host  map[string]any `json:"host"`
	}
	_ = json.NewDecoder(pairResp.Body).Decode(&paired)
	pairResp.Body.Close()
	if pairResp.StatusCode != http.StatusOK || paired.Token == "" {
		t.Fatalf("pair against dead upstream failed: status=%d", pairResp.StatusCode)
	}
	if paired.Host["name"] != "MyCode Host" || paired.Host["tailscale_host"] != st.LANURL || paired.Host["online"] != true {
		t.Fatalf("unexpected fallback host info: %+v", paired.Host)
	}

	// Proxied call against closed loopback bridge returns clean 502 Bad Gateway with no panic.
	req, _ := http.NewRequest(http.MethodGet, baseURL+"/api/v1/snapshot", nil)
	req.Header.Set("Authorization", "Bearer "+paired.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /api/v1/snapshot: %v", err)
	}
	_, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 Bad Gateway for dead loopback bridge, got %d", resp.StatusCode)
	}

	// Direct resolveHostInfo with nil upstream uses tailscale/lan fallback and default host name.
	gwNil := newMobileGateway(nil)
	gwNil.tailscale = "https://ts.tailnet.ts.net"
	info := gwNil.resolveHostInfo(context.Background())
	if info["name"] != "MyCode Host" || info["tailscale_host"] != "https://ts.tailnet.ts.net" {
		t.Fatalf("unexpected resolveHostInfo(nil upstream): %+v", info)
	}
}

func TestNormalizeCustomURLAndLANHelpers(t *testing.T) {
	validCases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{"https://mycode.example.com/", "https://mycode.example.com"},
		{"http://192.168.1.9:8420/base///?k=v#h", "http://192.168.1.9:8420/base"},
		{"1.2.3.4:18420", "http://1.2.3.4:18420"},
		{"myhost.local/path/", "http://myhost.local/path"},
	}
	for _, tc := range validCases {
		got, err := normalizeCustomURL(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("normalizeCustomURL(%q) = (%q, %v), want (%q, nil)", tc.in, got, err, tc.want)
		}
	}

	invalidCases := []string{
		"ftp://example.com",
		"ws://example.com:8420",
		"http://",
		"https://",
		"://missing-scheme",
	}
	for _, in := range invalidCases {
		if got, err := normalizeCustomURL(in); err == nil {
			t.Errorf("normalizeCustomURL(%q) = (%q, nil), want error", in, got)
		}
	}

	// advertisedLANURL preserves valid port and defaults to 8420 when missing/malformed.
	u1 := advertisedLANURL("127.0.0.1:9123")
	if !strings.HasPrefix(u1, "http://") || !strings.HasSuffix(u1, ":9123") {
		t.Fatalf("advertisedLANURL(127.0.0.1:9123) = %q", u1)
	}
	for _, bad := range []string{"no-port", "127.0.0.1:", ""} {
		u := advertisedLANURL(bad)
		if !strings.HasPrefix(u, "http://") || !strings.HasSuffix(u, ":8420") {
			t.Fatalf("advertisedLANURL(%q) = %q, want :8420 fallback", bad, u)
		}
	}

	// detectLANIP returns either empty or a valid non-loopback non-link-local IPv4 string.
	if ipStr := detectLANIP(); ipStr != "" {
		ip := net.ParseIP(ipStr)
		if ip == nil || ip.To4() == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
			t.Fatalf("detectLANIP() returned invalid IPv4: %q", ipStr)
		}
	}
}

func TestStatusAutoRotatesExpiredPairingCode(t *testing.T) {
	auth, err := newDeviceAuthStore("")
	if err != nil {
		t.Fatal(err)
	}
	gw := newMobileGateway(nil)
	gw.auth = auth
	gw.pairingCode = "DEADBEEF"
	auth.mu.Lock()
	auth.tickets["DEADBEEF"] = pairingTicket{code: "DEADBEEF", expiresAt: time.Now().Add(-time.Minute)}
	auth.mu.Unlock()

	st := gw.Status()
	if st.PairingCode == "" || st.PairingCode == "DEADBEEF" {
		t.Fatalf("expected Status() to rotate expired pairing code, got %q", st.PairingCode)
	}
	if !auth.HasValidPairingCode(st.PairingCode) {
		t.Fatalf("rotated pairing code %q is not valid in auth store", st.PairingCode)
	}
}

func TestConcurrentLANAndRelayStartupShareSingleAuthStore(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSONResp(w, http.StatusOK, map[string]any{"ok": true, "host_name": "RaceMac"})
	}))
	defer upstream.Close()

	devPath := filepath.Join(t.TempDir(), "remote-devices.json")
	var fetchCalls atomic.Int32
	gw := newMobileGateway(func(ctx context.Context) (*sidecar.RemoteBridgeEndpoint, error) {
		fetchCalls.Add(1)
		// Deliberate delay widens the race window between concurrent Start and StartRelay.
		time.Sleep(35 * time.Millisecond)
		return &sidecar.RemoteBridgeEndpoint{
			BaseURL:     upstream.URL,
			Token:       "loop-secret",
			HostName:    "RaceMac",
			DevicesPath: devPath,
		}, nil
	})
	gw.cfg.ListenAddr = "127.0.0.1:0"
	defer gw.Stop()

	var (
		relayHandler http.Handler
		lanErr       error
		relayErr     error
		wg           sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		lanErr = gw.Start(context.Background())
	}()
	go func() {
		defer wg.Done()
		relayHandler, _, relayErr = gw.ensureBridgeAndHandler(context.Background())
	}()
	wg.Wait()

	if lanErr != nil {
		t.Fatalf("Start LAN: %v", lanErr)
	}
	if relayErr != nil {
		t.Fatalf("Relay ensureBridgeAndHandler: %v", relayErr)
	}
	if got := fetchCalls.Load(); got != 1 {
		t.Fatalf("fetchEndpoint called %d times, want strictly 1", got)
	}

	// Pairing code advertised by Status() must be accepted by the Relay handler.
	code := gw.Status().PairingCode
	if code == "" {
		t.Fatalf("expected non-empty pairing code")
	}
	pairBody, _ := json.Marshal(map[string]string{
		"code":        code,
		"device_name": "Android Release",
		"client_id":   "cli-race-1",
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/pair", bytes.NewReader(pairBody))
	req.RemoteAddr = "203.0.113.10:40001"
	relayHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/pair via relayHandler => %d %s (want 200)", rec.Code, rec.Body.String())
	}
	var pairRes struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &pairRes); err != nil || pairRes.Token == "" {
		t.Fatalf("decode pair response: err=%v body=%s", err, rec.Body.String())
	}

	// The token minted via Relay must immediately authenticate against the live LAN listener.
	lanURL := "http://" + gw.Status().ListenAddr + "/api/v1/devices"
	lanReq, _ := http.NewRequest(http.MethodGet, lanURL, nil)
	lanReq.Header.Set("Authorization", "Bearer "+pairRes.Token)
	lanResp, err := http.DefaultClient.Do(lanReq)
	if err != nil {
		t.Fatalf("GET LAN /api/v1/devices: %v", err)
	}
	defer lanResp.Body.Close()
	if lanResp.StatusCode != http.StatusOK {
		t.Fatalf("GET LAN /api/v1/devices with relay-issued token => %d, want 200", lanResp.StatusCode)
	}

	// Refreshing code after pairing must still validate cleanly on Relay handler.
	code2 := gw.RefreshPairingCode()
	pairBody2, _ := json.Marshal(map[string]string{
		"code":        code2,
		"device_name": "Second Phone",
		"client_id":   "cli-race-2",
	})
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/pair", bytes.NewReader(pairBody2))
	req2.RemoteAddr = "203.0.113.11:40002"
	relayHandler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("second POST /api/v1/pair via relayHandler => %d %s (want 200)", rec2.Code, rec2.Body.String())
	}
}
