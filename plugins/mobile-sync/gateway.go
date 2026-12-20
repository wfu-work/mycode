package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "github.com/ncruces/go-sqlite3/driver" // telemetry
	"github.com/wfu/mycode/sdk/mobilepush"
	"github.com/wfu/mycode/sdk/mobilepush/dispatch"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
	"github.com/wfu/mycode/sdk/plugin-go/telemetry"
	"github.com/wfu/mycode/sdk/relayclient"
)

type gatewayConfig struct {
	Enabled          bool // LAN sync listener toggle (maps to lan_enabled / legacy enabled)
	ListenAddr       string
	PreferredNetwork string // "auto" | "lan" | "tailscale" | "custom" | "relay"
	CustomSyncURL    string
	RelayEnabled     bool
	RelayURL         string
	RelaySecret      string
	RelayHostID      string
	TelemetryEnabled bool // report anonymized UTC token usage rollups to mycode-server (default true)
}

type gatewayStatus struct {
	Running           bool           `json:"running"`
	Enabled           bool           `json:"enabled"`
	ListenAddr        string         `json:"listen_addr"`
	LANURL            string         `json:"lan_url,omitempty"`
	TailscaleURL      string         `json:"tailscale_url,omitempty"`
	CustomURL         string         `json:"custom_url,omitempty"`
	RelayURL          string         `json:"relay_url,omitempty"`
	RelayServerURL    string         `json:"relay_server_url,omitempty"`
	RelayHostID       string         `json:"relay_host_id,omitempty"`
	RelayRunning      bool           `json:"relay_running"`
	RelayState        string         `json:"relay_state,omitempty"`
	RelayError        string         `json:"relay_error,omitempty"`
	OAuthPending      bool           `json:"oauth_pending"`
	PreferredNetwork  string         `json:"preferred_network"`
	PairingURL        string         `json:"pairing_url,omitempty"`
	PairingCode       string         `json:"pairing_code,omitempty"`
	PairingURI        string         `json:"pairing_uri,omitempty"`
	ShowQR            bool           `json:"show_qr"`
	QRDataURI         string         `json:"qr_data_uri,omitempty"`
	Devices           []PublicDevice `json:"devices"`
	LastError         string         `json:"last_error,omitempty"`
	TelemetryEnabled  bool           `json:"telemetry_enabled"`
	TelemetryState    string         `json:"telemetry_state,omitempty"`
	TelemetryLastSync string         `json:"telemetry_last_sync,omitempty"`
	TelemetryBuckets  int            `json:"telemetry_buckets"`
	TelemetryError    string         `json:"telemetry_error,omitempty"`
}

type endpointFetcher func(ctx context.Context) (*sidecar.RemoteBridgeEndpoint, error)
type tailscaleProbe func(ctx context.Context) string

type mobileGateway struct {
	push             *mobilepush.Service
	worker           *dispatch.Worker
	readPushSettings pushSettings
	mu               sync.RWMutex
	initMu           sync.Mutex
	cfg              gatewayConfig
	stateDir         string
	upstream         *sidecar.RemoteBridgeEndpoint
	auth             *deviceAuthStore
	handler          http.Handler
	server           *http.Server
	listener         net.Listener
	listenAddr       string
	lanURL           string
	tailscale        string
	customURL        string
	pairingCode      string
	qrURI            string
	qrDataURI        string
	showQR           bool
	lastErr          string
	pairTries        map[string][]time.Time

	relayTunnel  *relayclient.Tunnel
	relayStatus  relayclient.Status
	telemetryRep *telemetry.Reporter
	telemetrySt  telemetry.ReporterStatus
	oauthSession *relayclient.LoopbackOAuthSession
	oauthPending bool
	openBrowser  func(string) error

	preview       func(context.Context, previewRequest) (previewResult, error)
	fetchEndpoint endpointFetcher
	detectTS      tailscaleProbe
}

func newMobileGateway(fetch endpointFetcher) *mobileGateway {
	return &mobileGateway{
		cfg: gatewayConfig{
			Enabled:          false,
			ListenAddr:       "0.0.0.0:8420",
			PreferredNetwork: "auto",
			RelayEnabled:     false,
			TelemetryEnabled: true,
		},
		pairTries:     make(map[string][]time.Time),
		fetchEndpoint: fetch,
		detectTS:      defaultDetectTailscale,
		openBrowser:   defaultOpenBrowser,
	}
}

type persistedGatewayState struct {
	LanEnabled       bool   `json:"lan_enabled"`
	ListenAddr       string `json:"listen_addr,omitempty"`
	PreferredNetwork string `json:"preferred_network,omitempty"`
	CustomSyncURL    string `json:"custom_sync_url,omitempty"`
	RelayEnabled     bool   `json:"relay_enabled"`
	RelayURL         string `json:"relay_url,omitempty"`
	RelayHostID      string `json:"relay_host_id,omitempty"`
	TelemetryEnabled *bool  `json:"telemetry_enabled,omitempty"`
}

func (g *mobileGateway) stateFilePathLocked() string {
	if g.stateDir != "" {
		return filepath.Join(g.stateDir, "gateway-state.json")
	}
	return ""
}

func (g *mobileGateway) loadPersistedState() {
	g.mu.Lock()
	path := g.stateFilePathLocked()
	stateDir := g.stateDir
	g.mu.Unlock()
	if path == "" {
		return
	}
	raw, err := os.ReadFile(path)
	if (err != nil || len(raw) == 0) && stateDir != "" {
		migrateStateFromSiblingVersion(stateDir)
		raw, err = os.ReadFile(path)
	}
	if err != nil || len(raw) == 0 {
		return
	}
	var ps persistedGatewayState
	if err := json.Unmarshal(raw, &ps); err != nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if ps.LanEnabled {
		g.cfg.Enabled = true
	}
	if strings.TrimSpace(ps.ListenAddr) != "" {
		g.cfg.ListenAddr = strings.TrimSpace(ps.ListenAddr)
	}
	if strings.TrimSpace(ps.PreferredNetwork) != "" {
		g.cfg.PreferredNetwork = strings.ToLower(strings.TrimSpace(ps.PreferredNetwork))
	}
	if strings.TrimSpace(ps.CustomSyncURL) != "" {
		if norm, err := normalizeCustomURL(ps.CustomSyncURL); err == nil {
			g.cfg.CustomSyncURL = norm
			g.customURL = norm
		}
	}
	if ps.RelayEnabled {
		g.cfg.RelayEnabled = true
	}
	if strings.TrimSpace(ps.RelayURL) != "" {
		g.cfg.RelayURL = strings.TrimRight(strings.TrimSpace(ps.RelayURL), "/")
	}
	if strings.TrimSpace(ps.RelayHostID) != "" {
		g.cfg.RelayHostID = strings.TrimSpace(ps.RelayHostID)
	}
	if ps.TelemetryEnabled != nil {
		g.cfg.TelemetryEnabled = *ps.TelemetryEnabled
	}
}

func (g *mobileGateway) savePersistedState() {
	g.mu.RLock()
	path := g.stateFilePathLocked()
	if path == "" {
		g.mu.RUnlock()
		return
	}
	telEn := g.cfg.TelemetryEnabled
	ps := persistedGatewayState{
		LanEnabled:       g.cfg.Enabled,
		ListenAddr:       g.cfg.ListenAddr,
		PreferredNetwork: g.cfg.PreferredNetwork,
		CustomSyncURL:    g.cfg.CustomSyncURL,
		RelayEnabled:     g.cfg.RelayEnabled,
		RelayURL:         g.cfg.RelayURL,
		RelayHostID:      g.cfg.RelayHostID,
		TelemetryEnabled: &telEn,
	}
	g.mu.RUnlock()
	data, err := json.MarshalIndent(ps, "", "  ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	_ = os.WriteFile(path, data, 0o600)
}

func (g *mobileGateway) setStateDir(dir string) {
	g.mu.Lock()
	g.stateDir = strings.TrimSpace(dir)
	g.mu.Unlock()
}

// migrateStateFromSiblingVersion carries forward gateway-state.json and relay-secret
// when MyCode upgrades mycode-mobile-sync into a new sha256-* extract directory.
func migrateStateFromSiblingVersion(curDir string) {
	base := filepath.Base(curDir)
	if !strings.HasPrefix(base, "sha256-") {
		return
	}
	parent := filepath.Dir(curDir)
	entries, err := os.ReadDir(parent)
	if err != nil {
		return
	}
	var bestDir string
	var bestMod time.Time
	for _, ent := range entries {
		if !ent.IsDir() || ent.Name() == base || !strings.HasPrefix(ent.Name(), "sha256-") {
			continue
		}
		cand := filepath.Join(parent, ent.Name(), "gateway-state.json")
		if info, err := os.Stat(cand); err == nil && info.Size() > 0 && info.ModTime().After(bestMod) {
			bestMod = info.ModTime()
			bestDir = filepath.Join(parent, ent.Name())
		}
	}
	if bestDir == "" {
		return
	}
	for _, fname := range []string{"gateway-state.json", "relay-secret"} {
		dst := filepath.Join(curDir, fname)
		if _, err := os.Stat(dst); err == nil {
			continue
		}
		if raw, err := os.ReadFile(filepath.Join(bestDir, fname)); err == nil && len(raw) > 0 {
			_ = os.WriteFile(dst, raw, 0o600)
		}
	}
}

func (g *mobileGateway) relaySecretPathLocked() string {
	if g.stateDir != "" {
		return filepath.Join(g.stateDir, "relay-secret")
	}
	if g.upstream != nil && strings.TrimSpace(g.upstream.DevicesPath) != "" {
		return filepath.Join(filepath.Dir(g.upstream.DevicesPath), "relay-secret")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".config", "mycode", "relay-secret")
	}
	return ""
}

func (g *mobileGateway) effectiveRelaySecretLocked() string {
	if s := strings.TrimSpace(g.cfg.RelaySecret); s != "" {
		return s
	}
	if p := g.relaySecretPathLocked(); p != "" {
		if s, err := relayclient.LoadSecret(p); err == nil && s != "" {
			return s
		}
	}
	return ""
}

func (g *mobileGateway) applyConfig(raw map[string]any) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if raw == nil {
		return
	}
	if b, ok := raw["lan_enabled"].(bool); ok {
		g.cfg.Enabled = b
	} else if b, ok := raw["enabled"].(bool); ok {
		g.cfg.Enabled = b
	}
	if v, ok := raw["listen_addr"].(string); ok && strings.TrimSpace(v) != "" {
		g.cfg.ListenAddr = strings.TrimSpace(v)
	}
	if v, ok := raw["preferred_network"].(string); ok && strings.TrimSpace(v) != "" {
		g.cfg.PreferredNetwork = strings.ToLower(strings.TrimSpace(v))
	}
	if v, ok := raw["custom_sync_url"].(string); ok {
		g.cfg.CustomSyncURL = strings.TrimSpace(v)
		if norm, err := normalizeCustomURL(v); err == nil {
			g.customURL = norm
		} else {
			g.customURL = ""
		}
	}
	if b, ok := raw["relay_enabled"].(bool); ok {
		g.cfg.RelayEnabled = b
	}
	if v, ok := raw["relay_url"].(string); ok {
		g.cfg.RelayURL = strings.TrimRight(strings.TrimSpace(v), "/")
	}
	if v, ok := raw["relay_secret"].(string); ok {
		g.cfg.RelaySecret = strings.TrimSpace(v)
	}
	if v, ok := raw["relay_host_id"].(string); ok {
		g.cfg.RelayHostID = strings.TrimSpace(v)
	}
	if b, ok := raw["telemetry_enabled"].(bool); ok {
		g.cfg.TelemetryEnabled = b
	}
}

func (g *mobileGateway) ensureBridgeAndHandler(ctx context.Context) (http.Handler, *sidecar.RemoteBridgeEndpoint, error) {
	g.mu.RLock()
	if g.handler != nil && g.upstream != nil && g.auth != nil {
		h, ep := g.handler, g.upstream
		g.mu.RUnlock()
		return h, ep, nil
	}
	g.mu.RUnlock()

	// Serialize concurrent LAN + Relay startup so both channels always share a
	// single *deviceAuthStore and http.Handler (preventing split pairing tickets).
	g.initMu.Lock()
	defer g.initMu.Unlock()

	g.mu.RLock()
	if g.handler != nil && g.upstream != nil && g.auth != nil {
		h, ep := g.handler, g.upstream
		g.mu.RUnlock()
		return h, ep, nil
	}
	fetcher := g.fetchEndpoint
	auth := g.auth
	g.mu.RUnlock()

	if fetcher == nil {
		return nil, nil, errors.New("mobile-sync: remote bridge endpoint provider unavailable")
	}
	ep, err := fetcher(ctx)
	if err != nil {
		g.setError(err.Error())
		return nil, nil, err
	}
	if ep == nil || strings.TrimSpace(ep.BaseURL) == "" {
		err := errors.New("mobile-sync: empty host bridge endpoint")
		g.setError(err.Error())
		return nil, nil, err
	}
	upURL, err := url.Parse(strings.TrimSpace(ep.BaseURL))
	if err != nil {
		g.setError(err.Error())
		return nil, nil, err
	}
	if auth == nil {
		auth, err = newDeviceAuthStore(ep.DevicesPath)
		if err != nil {
			g.setError(err.Error())
			return nil, nil, err
		}
	}

	g.openPush(auth)
	auth.mu.Lock()
	auth.onPreviewRemoved = g.revokePreview
	auth.mu.Unlock()
	proxy := newLoopbackReverseProxy(upURL, ep.Token)
	handler := g.buildHTTPHandler(auth, proxy)

	g.mu.Lock()
	g.upstream = ep
	g.auth = auth
	g.handler = handler
	if g.pairingCode == "" || !auth.HasValidPairingCode(g.pairingCode) {
		g.pairingCode = auth.CreatePairingCode(10 * time.Minute)
		g.qrURI = ""
		g.qrDataURI = ""
	}
	g.mu.Unlock()
	return handler, ep, nil
}

// Start connects to the host's private loopback bridge via host.remote.endpoint
// and starts the external HTTP + SSE mobile LAN sync listener.
func (g *mobileGateway) Start(ctx context.Context) error {
	g.mu.Lock()
	if g.server != nil {
		g.mu.Unlock()
		return nil
	}
	listenAddr := g.cfg.ListenAddr
	if listenAddr == "" {
		listenAddr = "0.0.0.0:8420"
	}
	g.mu.Unlock()

	handler, _, err := g.ensureBridgeAndHandler(ctx)
	if err != nil {
		return err
	}

	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		g.setError(err.Error())
		return err
	}

	actualAddr := ln.Addr().String()
	lanURL := advertisedLANURL(actualAddr)

	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	g.mu.Lock()
	g.server = srv
	g.listener = ln
	g.listenAddr = actualAddr
	g.lanURL = lanURL
	if g.auth != nil && (g.pairingCode == "" || !g.auth.HasValidPairingCode(g.pairingCode)) {
		g.pairingCode = g.auth.CreatePairingCode(10 * time.Minute)
		g.qrURI = ""
		g.qrDataURI = ""
	}
	g.lastErr = ""
	g.cfg.Enabled = true
	g.mu.Unlock()
	g.startPushWorker()

	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			g.setError(err.Error())
		}
	}()

	return nil
}

// StopLAN shuts down only the external LAN listener without tearing down the
// outbound self-hosted Relay tunnel.
func (g *mobileGateway) StopLAN() {
	g.mu.Lock()
	srv := g.server
	ln := g.listener
	g.server = nil
	g.listener = nil
	g.listenAddr = ""
	g.lanURL = ""
	g.cfg.Enabled = false
	g.showQR = false
	if g.relayTunnel == nil {
		g.handler = nil
		g.upstream = nil
		g.stopPushLocked()
	}
	g.mu.Unlock()

	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	} else if ln != nil {
		_ = ln.Close()
	}
}

// Stop shuts down both the external LAN listener and any active Relay tunnel / OAuth session.
func (g *mobileGateway) Stop() {
	g.StopLAN()
	g.StopRelay()
}

func (g *mobileGateway) excludedPreviewPortsLocked() []int {
	var out []int
	addFromAddr := func(hostPort string) {
		if _, pStr, err := net.SplitHostPort(hostPort); err == nil {
			if p, err := strconv.Atoi(pStr); err == nil && p > 0 {
				out = append(out, p)
			}
		}
	}
	if g.listenAddr != "" {
		addFromAddr(g.listenAddr)
	}
	if g.upstream != nil && g.upstream.BaseURL != "" {
		if u, err := url.Parse(g.upstream.BaseURL); err == nil {
			addFromAddr(u.Host)
		}
	}
	return out
}

// StartRelay launches the shared sdk/relayclient outbound WSS+yamux tunnel
// without requiring the LAN listener to be open.
func (g *mobileGateway) StartRelay(ctx context.Context) error {
	handler, ep, err := g.ensureBridgeAndHandler(ctx)
	if err != nil {
		return err
	}

	g.mu.Lock()
	prev := g.relayTunnel
	g.relayTunnel = nil
	relayURL := g.cfg.RelayURL
	secret := g.effectiveRelaySecretLocked()
	hostID := g.cfg.RelayHostID
	excluded := g.excludedPreviewPortsLocked()
	g.mu.Unlock()

	if prev != nil {
		prev.Stop()
	}
	if strings.TrimSpace(relayURL) == "" {
		return errors.New("relay server URL is required")
	}
	if strings.TrimSpace(secret) == "" {
		return errors.New("relay secret is required (pair with a device code, authorize via browser, or enter mcs_ token)")
	}
	hostName := "MyCode Desktop"
	if ep != nil && strings.TrimSpace(ep.HostName) != "" {
		hostName = strings.TrimSpace(ep.HostName)
	} else if hn, err := os.Hostname(); err == nil && strings.TrimSpace(hn) != "" {
		hostName = strings.TrimSpace(hn)
	}

	tun, err := relayclient.NewTunnel(relayclient.Config{
		RelayURL:             relayURL,
		Secret:               secret,
		HostID:               hostID,
		HostName:             hostName,
		HostKind:             "desktop",
		HostVersion:          "1.0.4",
		Handler:              dispatch.TunnelHandler(previewTunnel(handler, relayURL), relayURL),
		ExcludedPreviewPorts: excluded,
		OnStatus: func(st relayclient.Status) {
			g.mu.Lock()
			g.relayStatus = st
			if st.HostID != "" {
				g.cfg.RelayHostID = st.HostID
			}
			g.qrURI = ""
			g.qrDataURI = ""
			rep := g.telemetryRep
			g.mu.Unlock()
			if st.State == relayclient.StateConnected && rep != nil {
				rep.TriggerSync()
			}
		},
	})
	if err != nil {
		g.mu.Lock()
		g.relayStatus = relayclient.Status{State: relayclient.StateAuthError, Err: err.Error()}
		g.mu.Unlock()
		return err
	}

	g.mu.Lock()
	prevRep := g.telemetryRep
	g.telemetryRep = nil
	g.cfg.RelayEnabled = true
	g.cfg.RelayHostID = tun.HostID()
	g.relayTunnel = tun
	g.relayStatus = tun.Status()
	g.qrURI = ""
	g.qrDataURI = ""
	telEnabled := g.cfg.TelemetryEnabled
	g.mu.Unlock()
	g.startPushWorker()

	if prevRep != nil {
		prevRep.Stop()
	}

	tun.Start(context.Background())
	if telEnabled {
		g.startTelemetryReporter(relayURL, secret)
	}
	return nil
}

func (g *mobileGateway) startTelemetryReporter(relayURL, secret string) {
	rep, err := telemetry.NewReporter(telemetry.ReporterConfig{
		RelayURL:      relayURL,
		Secret:        secret,
		ClientVersion: "1.0.5",
		OnStatus: func(st telemetry.ReporterStatus) {
			g.mu.Lock()
			g.telemetrySt = st
			g.mu.Unlock()
		},
	})
	if err != nil {
		return
	}
	g.mu.Lock()
	if g.telemetryRep != nil {
		old := g.telemetryRep
		g.telemetryRep = nil
		g.mu.Unlock()
		old.Stop()
		g.mu.Lock()
	}
	g.telemetryRep = rep
	g.mu.Unlock()
	rep.Start(context.Background())
}

// SetTelemetryEnabled toggles periodic token usage rollup reporting to mycode-server.
func (g *mobileGateway) SetTelemetryEnabled(enabled bool) {
	g.mu.Lock()
	g.cfg.TelemetryEnabled = enabled
	prevRep := g.telemetryRep
	relayActive := g.relayTunnel != nil
	relayURL := g.cfg.RelayURL
	secret := g.effectiveRelaySecretLocked()
	if !enabled {
		g.telemetryRep = nil
		g.telemetrySt = telemetry.ReporterStatus{State: telemetry.StateIdle}
	}
	g.mu.Unlock()

	if !enabled {
		if prevRep != nil {
			prevRep.Stop()
		}
		return
	}
	if prevRep == nil && relayActive && strings.TrimSpace(relayURL) != "" && strings.TrimSpace(secret) != "" {
		g.startTelemetryReporter(relayURL, secret)
	}
}

// SyncTelemetryNow performs an immediate token usage rollup push if telemetry is active.
func (g *mobileGateway) SyncTelemetryNow(ctx context.Context) error {
	g.mu.RLock()
	rep := g.telemetryRep
	enabled := g.cfg.TelemetryEnabled
	relayURL := g.cfg.RelayURL
	secret := g.effectiveRelaySecretLocked()
	g.mu.RUnlock()

	if !enabled {
		return errors.New("token telemetry reporting is paused")
	}
	if rep == nil {
		if strings.TrimSpace(relayURL) == "" || strings.TrimSpace(secret) == "" {
			return errors.New("connect to MyCode Server relay first")
		}
		g.startTelemetryReporter(relayURL, secret)
		g.mu.RLock()
		rep = g.telemetryRep
		g.mu.RUnlock()
	}
	if rep == nil {
		return errors.New("telemetry reporter unavailable")
	}
	return rep.SyncNow(ctx, true)
}

// StopRelay tears down the active outbound relay tunnel and any pending OAuth listener.
func (g *mobileGateway) StopRelay() {
	g.mu.Lock()
	tun := g.relayTunnel
	rep := g.telemetryRep
	oauth := g.oauthSession
	g.relayTunnel = nil
	g.telemetryRep = nil
	g.telemetrySt = telemetry.ReporterStatus{State: telemetry.StateIdle}
	g.oauthSession = nil
	g.oauthPending = false
	g.cfg.RelayEnabled = false
	g.relayStatus = relayclient.Status{State: relayclient.StateDisconnected}
	g.qrURI = ""
	g.qrDataURI = ""
	if g.server == nil {
		g.handler = nil
		g.upstream = nil
		g.stopPushLocked()
	}
	g.mu.Unlock()

	if rep != nil {
		rep.Stop()
	}
	if oauth != nil {
		oauth.Close()
	}
	if tun != nil {
		tun.Stop()
	}
}

// PairWithCode exchanges a mycode-server one-time XXXX-XXXX device pairing code
// for a permanent mcs_ secret, persists it with 0600 permissions, and starts the
// outbound WSS+yamux tunnel.
func (g *mobileGateway) PairWithCode(ctx context.Context, rawRelayURL, pairCode string) (*relayclient.PairResult, error) {
	baseURL, err := relayclient.NormalizeBaseURL(rawRelayURL)
	if err != nil {
		return nil, err
	}
	pairCode = strings.TrimSpace(pairCode)
	if pairCode == "" {
		return nil, errors.New("device pairing code is required")
	}

	_, ep, _ := g.ensureBridgeAndHandler(ctx)
	hostName := "MyCode Desktop"
	if ep != nil && strings.TrimSpace(ep.HostName) != "" {
		hostName = strings.TrimSpace(ep.HostName)
	} else if hn, err := os.Hostname(); err == nil && strings.TrimSpace(hn) != "" {
		hostName = strings.TrimSpace(hn)
	}

	g.mu.RLock()
	curHostID := g.cfg.RelayHostID
	g.mu.RUnlock()

	res, err := relayclient.ExchangePairingCode(ctx, baseURL, pairCode, curHostID, hostName, "desktop", "1.0.4")
	if err != nil {
		return nil, err
	}
	if err := g.applyOnboardingResult(ctx, baseURL, res); err != nil {
		return nil, err
	}
	return res, nil
}

// StartOAuthConnect opens a local 127.0.0.1:0 loopback callback listener and
// triggers /connect/mycode browser authorization. Returns the active session so
// callers/tests can inspect AuthURL/CallbackURL or wait for completion.
func (g *mobileGateway) StartOAuthConnect(ctx context.Context, rawRelayURL string) (*relayclient.LoopbackOAuthSession, error) {
	baseURL, err := relayclient.NormalizeBaseURL(rawRelayURL)
	if err != nil {
		return nil, err
	}
	_, ep, _ := g.ensureBridgeAndHandler(ctx)
	hostName := "MyCode Desktop"
	if ep != nil && strings.TrimSpace(ep.HostName) != "" {
		hostName = strings.TrimSpace(ep.HostName)
	} else if hn, err := os.Hostname(); err == nil && strings.TrimSpace(hn) != "" {
		hostName = strings.TrimSpace(hn)
	}

	g.mu.Lock()
	if g.oauthSession != nil {
		g.oauthSession.Close()
		g.oauthSession = nil
	}
	curHostID := g.cfg.RelayHostID
	opener := g.openBrowser
	g.mu.Unlock()

	cfg := relayclient.LoopbackOAuthConfig{
		RelayURL:    baseURL,
		HostID:      curHostID,
		HostName:    hostName,
		Kind:        "desktop",
		Version:     "1.0.4",
		OpenBrowser: opener,
		Timeout:     5 * time.Minute,
	}
	sess, err := relayclient.StartLoopbackOAuth(cfg)
	if err != nil {
		return nil, err
	}

	g.mu.Lock()
	g.oauthSession = sess
	g.oauthPending = true
	g.cfg.RelayURL = baseURL
	g.mu.Unlock()

	go func() {
		res, wErr := sess.Wait(context.Background(), cfg)
		g.mu.Lock()
		if g.oauthSession == sess {
			g.oauthSession = nil
			g.oauthPending = false
		}
		g.mu.Unlock()
		if wErr != nil {
			g.mu.Lock()
			g.relayStatus = relayclient.Status{State: relayclient.StateAuthError, Err: wErr.Error()}
			g.mu.Unlock()
			return
		}
		_ = g.applyOnboardingResult(context.Background(), baseURL, res)
	}()

	return sess, nil
}

func (g *mobileGateway) applyOnboardingResult(ctx context.Context, baseURL string, res *relayclient.PairResult) error {
	g.mu.Lock()
	secPath := g.relaySecretPathLocked()
	g.mu.Unlock()
	if secPath != "" {
		if err := relayclient.SaveSecret(secPath, res.HostToken); err != nil {
			return err
		}
	}
	relayBase := baseURL
	if strings.TrimSpace(res.RelayURL) != "" {
		if norm, err := relayclient.NormalizeBaseURL(res.RelayURL); err == nil {
			relayBase = norm
		}
	}
	g.mu.Lock()
	g.cfg.RelayEnabled = true
	g.cfg.RelayURL = relayBase
	g.cfg.RelaySecret = res.HostToken
	g.cfg.RelayHostID = res.RelayHostID
	g.mu.Unlock()
	g.savePersistedState()
	return g.StartRelay(ctx)
}

func defaultOpenBrowser(targetURL string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", targetURL).Start()
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", targetURL).Start()
	default:
		return exec.Command("xdg-open", targetURL).Start()
	}
}

func (g *mobileGateway) RefreshPairingCode() string {
	g.mu.Lock()
	auth := g.auth
	g.mu.Unlock()
	if auth == nil {
		return ""
	}
	code := auth.CreatePairingCode(10 * time.Minute)
	g.mu.Lock()
	g.pairingCode = code
	g.qrURI = ""
	g.qrDataURI = ""
	g.mu.Unlock()
	return code
}

func (g *mobileGateway) DetectTailscale(ctx context.Context) string {
	g.mu.RLock()
	fn := g.detectTS
	g.mu.RUnlock()
	if fn == nil {
		return ""
	}
	ts := strings.TrimSpace(fn(ctx))
	g.mu.Lock()
	g.tailscale = ts
	g.qrURI = ""
	g.qrDataURI = ""
	g.mu.Unlock()
	return ts
}

func (g *mobileGateway) SetListenAddr(ctx context.Context, raw string) error {
	addr := strings.TrimSpace(raw)
	if addr == "" {
		addr = "0.0.0.0:8420"
	}
	if _, _, err := net.SplitHostPort(addr); err != nil {
		return fmt.Errorf("invalid listen address %q (expected host:port)", addr)
	}
	g.mu.Lock()
	wasRunning := g.server != nil
	g.cfg.ListenAddr = addr
	g.mu.Unlock()
	g.savePersistedState()
	if wasRunning {
		g.StopLAN()
		if err := g.Start(ctx); err != nil {
			return err
		}
		g.savePersistedState()
	}
	return nil
}

func (g *mobileGateway) SetCustomURL(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		g.mu.Lock()
		g.cfg.CustomSyncURL = ""
		g.customURL = ""
		g.qrURI = ""
		g.qrDataURI = ""
		g.mu.Unlock()
		return nil
	}
	norm, err := normalizeCustomURL(raw)
	if err != nil {
		return err
	}
	g.mu.Lock()
	g.cfg.CustomSyncURL = norm
	g.customURL = norm
	g.qrURI = ""
	g.qrDataURI = ""
	g.mu.Unlock()
	return nil
}

func (g *mobileGateway) SetPreferredNetwork(mode string) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	switch mode {
	case "auto", "lan", "tailscale", "custom", "relay":
		g.mu.Lock()
		g.cfg.PreferredNetwork = mode
		g.qrURI = ""
		g.qrDataURI = ""
		g.mu.Unlock()
	}
}

func (g *mobileGateway) SetRelay(enabled bool, rawURL, secret, hostID string) error {
	rawURL = strings.TrimRight(strings.TrimSpace(rawURL), "/")
	if enabled && rawURL != "" {
		if _, err := normalizeCustomURL(rawURL); err != nil {
			return fmt.Errorf("invalid relay url: %w", err)
		}
	}
	g.mu.Lock()
	g.cfg.RelayEnabled = enabled
	g.cfg.RelayURL = rawURL
	if secret != "" {
		g.cfg.RelaySecret = strings.TrimSpace(secret)
	}
	g.cfg.RelayHostID = strings.TrimSpace(hostID)
	g.qrURI = ""
	g.qrDataURI = ""
	g.mu.Unlock()
	return nil
}

func (g *mobileGateway) ToggleQR() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.showQR = !g.showQR
	return g.showQR
}

func (g *mobileGateway) RevokeDevice(id string) (bool, error) {
	g.mu.RLock()
	auth := g.auth
	g.mu.RUnlock()
	if auth == nil {
		return false, nil
	}
	return auth.RevokeDevice(id)
}

func (g *mobileGateway) Status() gatewayStatus {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.auth != nil && (g.pairingCode == "" || !g.auth.HasValidPairingCode(g.pairingCode)) {
		g.pairingCode = g.auth.CreatePairingCode(10 * time.Minute)
		g.qrURI = ""
		g.qrDataURI = ""
	}

	relayEffective := ""
	if g.cfg.RelayEnabled && g.cfg.RelayURL != "" {
		if g.cfg.RelayHostID != "" {
			relayEffective = g.cfg.RelayURL + "/h/" + url.PathEscape(g.cfg.RelayHostID)
		} else {
			relayEffective = g.cfg.RelayURL
		}
	}

	pairingURL := g.selectPairingURLLocked(relayEffective)
	pairingURI := ""
	if pairingURL != "" && g.pairingCode != "" {
		pairingURI = fmt.Sprintf("mycode://pair?host=%s&code=%s", url.QueryEscape(pairingURL), url.QueryEscape(g.pairingCode))
	}

	qrDataURI := g.qrDataURI
	if g.showQR && pairingURI != "" && (g.qrURI != pairingURI || qrDataURI == "") {
		if encoded, err := encodeQRPNGDataURI(pairingURI); err == nil {
			g.qrURI = pairingURI
			g.qrDataURI = encoded
			qrDataURI = encoded
		}
	}

	var devs []PublicDevice
	if g.auth != nil {
		devs = g.auth.ListDevices()
		if g.push != nil {
			for i := range devs {
				devs[i].HasMyPush = g.push.Bound(devs[i].ID)
			}
		}
	}

	lastTelSync := ""
	if !g.telemetrySt.LastSyncedAt.IsZero() {
		lastTelSync = g.telemetrySt.LastSyncedAt.Local().Format("15:04:05")
	}

	return gatewayStatus{
		Running:           g.server != nil,
		Enabled:           g.cfg.Enabled,
		ListenAddr:        g.listenAddr,
		LANURL:            g.lanURL,
		TailscaleURL:      g.tailscale,
		CustomURL:         g.customURL,
		RelayURL:          relayEffective,
		RelayServerURL:    g.cfg.RelayURL,
		RelayHostID:       g.cfg.RelayHostID,
		RelayRunning:      g.relayTunnel != nil && g.relayStatus.State == relayclient.StateConnected,
		RelayState:        string(g.relayStatus.State),
		RelayError:        g.relayStatus.Err,
		OAuthPending:      g.oauthPending,
		PreferredNetwork:  g.cfg.PreferredNetwork,
		PairingURL:        pairingURL,
		PairingCode:       g.pairingCode,
		PairingURI:        pairingURI,
		ShowQR:            g.showQR,
		QRDataURI:         qrDataURI,
		Devices:           devs,
		LastError:         g.lastErr,
		TelemetryEnabled:  g.cfg.TelemetryEnabled,
		TelemetryState:    string(g.telemetrySt.State),
		TelemetryLastSync: lastTelSync,
		TelemetryBuckets:  g.telemetrySt.TotalBuckets,
		TelemetryError:    g.telemetrySt.LastError,
	}
}

func (g *mobileGateway) selectPairingURLLocked(relayEffective string) string {
	switch g.cfg.PreferredNetwork {
	case "relay":
		if relayEffective != "" {
			return relayEffective
		}
	case "custom":
		if g.customURL != "" {
			return g.customURL
		}
	case "tailscale":
		if g.tailscale != "" {
			return g.tailscale
		}
	case "lan":
		if g.lanURL != "" {
			return g.lanURL
		}
	}
	// Auto priority: Relay -> Custom -> Tailscale -> LAN.
	for _, cand := range []string{relayEffective, g.customURL, g.tailscale, g.lanURL} {
		if cand != "" {
			return cand
		}
	}
	return ""
}

func (g *mobileGateway) setError(msg string) {
	g.mu.Lock()
	g.lastErr = strings.TrimSpace(msg)
	g.mu.Unlock()
}

func (g *mobileGateway) allowPairAttempt(remoteAddr string) bool {
	host := remoteAddr
	if h, _, err := net.SplitHostPort(remoteAddr); err == nil && h != "" {
		host = h
	}
	now := time.Now()
	cutoff := now.Add(-time.Minute)

	g.mu.Lock()
	defer g.mu.Unlock()
	recent := g.pairTries[host][:0]
	for _, ts := range g.pairTries[host] {
		if ts.After(cutoff) {
			recent = append(recent, ts)
		}
	}
	if len(recent) >= 10 {
		g.pairTries[host] = recent
		return false
	}
	g.pairTries[host] = append(recent, now)
	return true
}

func (g *mobileGateway) buildHTTPHandler(auth *deviceAuthStore, proxy *httputil.ReverseProxy) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/health", func(w http.ResponseWriter, r *http.Request) {
		proxy.ServeHTTP(w, r)
	})

	mux.HandleFunc("POST /api/v1/pair", func(w http.ResponseWriter, r *http.Request) {
		if !g.allowPairAttempt(r.RemoteAddr) {
			writeJSONErr(w, http.StatusTooManyRequests, "too many pairing attempts; try again later")
			return
		}
		var body struct {
			Code       string `json:"code"`
			DeviceName string `json:"device_name"`
			ClientID   string `json:"client_id"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
			writeJSONErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		dev, rawToken, err := auth.ExchangePairingCode(body.Code, body.DeviceName, body.ClientID)
		if err != nil {
			writeJSONErr(w, http.StatusUnauthorized, err.Error())
			return
		}
		// Immediately rotate next one-time code for UI display.
		g.RefreshPairingCode()
		hostInfo := g.resolveHostInfo(r.Context())
		pubDev := PublicDevice{ID: dev.ID, Name: dev.Name, PairedAt: dev.PairedAt, LastSeenAt: dev.LastSeenAt}
		writeJSONResp(w, http.StatusOK, map[string]any{
			"device_id":   dev.ID,
			"device_name": dev.Name,
			"token":       rawToken,
			"host":        hostInfo,
			"device":      pubDev,
		})
	})

	mux.HandleFunc("GET /api/v1/devices", func(w http.ResponseWriter, r *http.Request) {
		if _, err := auth.Authenticate(extractBearer(r)); err != nil {
			writeJSONErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		writeJSONResp(w, http.StatusOK, map[string]any{"devices": auth.ListDevices()})
	})

	mux.HandleFunc(mobilepush.Prefix, g.handlePush(auth))
	g.previewRoutes(mux, auth)

	mux.HandleFunc("POST /api/v1/devices/push-tokens", func(w http.ResponseWriter, r *http.Request) {
		dev, err := auth.Authenticate(extractBearer(r))
		if err != nil {
			writeJSONErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var body struct {
			APNSToken         string `json:"apns_device_token"`
			LiveActivityToken string `json:"live_activity_push_token"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
			writeJSONErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		if err := auth.UpdatePushTokens(dev.ID, body.APNSToken, body.LiveActivityToken); err != nil {
			writeJSONErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSONResp(w, http.StatusOK, map[string]any{"ok": true})
	})

	mux.HandleFunc("DELETE /api/v1/devices/{id}", func(w http.ResponseWriter, r *http.Request) {
		if _, err := auth.Authenticate(extractBearer(r)); err != nil {
			writeJSONErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		ok, err := auth.RevokeDevice(r.PathValue("id"))
		if err != nil {
			writeJSONErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if !ok {
			writeJSONErr(w, http.StatusNotFound, "device not found")
			return
		}
		writeJSONResp(w, http.StatusOK, map[string]any{"ok": true})
	})

	// All remaining API + SSE endpoints authenticate against DeviceAuthStore
	// and reverse-proxy transparently to the host's private loopback bridge.
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if _, err := auth.Authenticate(extractBearer(r)); err != nil {
			writeJSONErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		proxy.ServeHTTP(w, r)
	})
	return mux
}

func newLoopbackReverseProxy(target *url.URL, internalToken string) *httputil.ReverseProxy {
	rp := &httputil.ReverseProxy{
		FlushInterval: -1, // Zero buffering for real-time SSE streams
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.Header.Del("Authorization")
			// Strip external ?token= query param before forwarding to loopback host.
			if q := pr.Out.URL.Query(); q.Has("token") {
				q.Del("token")
				pr.Out.URL.RawQuery = q.Encode()
			}
			if internalToken != "" {
				pr.Out.Header.Set("Authorization", "Bearer "+internalToken)
			}
		},
	}
	return rp
}

func extractBearer(r *http.Request) string {
	hdr := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(strings.ToLower(hdr), "bearer ") {
		return strings.TrimSpace(hdr[7:])
	}
	if r.URL != nil && (r.URL.Path == "/api/v1/events" || r.URL.Path == "/api/v1/desktop/subscribe") {
		if q := strings.TrimSpace(r.URL.Query().Get("token")); q != "" {
			return q
		}
	}
	return ""
}

func writeJSONResp(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONErr(w http.ResponseWriter, status int, msg string) {
	writeJSONResp(w, status, map[string]any{"error": msg})
}

func (g *mobileGateway) resolveHostInfo(ctx context.Context) map[string]any {
	g.mu.RLock()
	ep := g.upstream
	tailscale := g.tailscale
	lanURL := g.lanURL
	g.mu.RUnlock()

	hostID := ""
	hostName := ""
	version := ""
	hostOS := ""
	tsHost := tailscale
	if ep != nil {
		hostName = strings.TrimSpace(ep.HostName)
		if base := strings.TrimRight(strings.TrimSpace(ep.BaseURL), "/"); base != "" {
			hctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			if req, err := http.NewRequestWithContext(hctx, http.MethodGet, base+"/api/v1/health", nil); err == nil {
				if resp, err := http.DefaultClient.Do(req); err == nil {
					var health struct {
						HostID        string `json:"host_id"`
						HostName      string `json:"host_name"`
						TailscaleHost string `json:"tailscale_host"`
						Version       string `json:"version"`
						OS            string `json:"os"`
					}
					_ = json.NewDecoder(resp.Body).Decode(&health)
					resp.Body.Close()
					if health.HostID != "" {
						hostID = health.HostID
					}
					if health.HostName != "" {
						hostName = health.HostName
					}
					if health.TailscaleHost != "" {
						tsHost = health.TailscaleHost
					}
					if health.Version != "" {
						version = health.Version
					}
					if health.OS != "" {
						hostOS = health.OS
					}
				}
			}
		}
	}
	if tsHost == "" {
		tsHost = lanURL
	}
	if hostName == "" {
		hostName = "MyCode Host"
	}
	if hostOS == "" {
		hostOS = runtime.GOOS
	}
	return map[string]any{
		"id":             hostID,
		"name":           hostName,
		"tailscale_host": tsHost,
		"version":        version,
		"os":             hostOS,
		"online":         true,
	}
}

func normalizeCustomURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("invalid endpoint URL %q", raw)
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}

func advertisedLANURL(listenAddr string) string {
	_, port, err := net.SplitHostPort(listenAddr)
	if err != nil || port == "" {
		port = "8420"
	}
	host := detectLANIP()
	if host == "" {
		host = "127.0.0.1"
	}
	return fmt.Sprintf("http://%s:%s", host, port)
}

func detectLANIP() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			var ip net.IP
			switch v := addr.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
				continue
			}
			if ip4 := ip.To4(); ip4 != nil {
				return ip4.String()
			}
		}
	}
	return ""
}

func defaultDetectTailscale(ctx context.Context) string {
	bin, err := exec.LookPath("tailscale")
	if err != nil {
		return ""
	}
	tctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(tctx, bin, "status", "--json").Output()
	if err != nil {
		return ""
	}
	var st struct {
		BackendState string `json:"BackendState"`
		Self         struct {
			DNSName string `json:"DNSName"`
		} `json:"Self"`
	}
	if json.Unmarshal(out, &st) != nil || st.BackendState != "Running" {
		return ""
	}
	dns := strings.TrimSuffix(strings.TrimSpace(st.Self.DNSName), ".")
	if dns == "" {
		return ""
	}
	// Verify `tailscale serve` is actually configured before advertising https://<dns>,
	// preventing broken QR URLs when Tailscale is connected without Serve enabled.
	serveOut, err := exec.CommandContext(tctx, bin, "serve", "status", "--json").Output()
	if err != nil || !hasActiveTailscaleServe(serveOut) {
		return ""
	}
	return "https://" + dns
}

func hasActiveTailscaleServe(raw []byte) bool {
	var cfg struct {
		TCP map[string]any `json:"TCP"`
		Web map[string]any `json:"Web"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return false
	}
	return len(cfg.Web) > 0 || len(cfg.TCP) > 0
}
