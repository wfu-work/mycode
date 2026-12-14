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
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

type gatewayConfig struct {
	Enabled          bool
	ListenAddr       string
	PreferredNetwork string // "auto" | "lan" | "tailscale" | "custom" | "relay"
	CustomSyncURL    string
	RelayEnabled     bool
	RelayURL         string
	RelaySecret      string
	RelayHostID      string
}

type gatewayStatus struct {
	Running          bool           `json:"running"`
	Enabled          bool           `json:"enabled"`
	ListenAddr       string         `json:"listen_addr"`
	LANURL           string         `json:"lan_url,omitempty"`
	TailscaleURL     string         `json:"tailscale_url,omitempty"`
	CustomURL        string         `json:"custom_url,omitempty"`
	RelayURL         string         `json:"relay_url,omitempty"`
	PreferredNetwork string         `json:"preferred_network"`
	PairingURL       string         `json:"pairing_url,omitempty"`
	PairingCode      string         `json:"pairing_code,omitempty"`
	PairingURI       string         `json:"pairing_uri,omitempty"`
	ShowQR           bool           `json:"show_qr"`
	QRDataURI        string         `json:"qr_data_uri,omitempty"`
	Devices          []PublicDevice `json:"devices"`
	LastError        string         `json:"last_error,omitempty"`
}

type endpointFetcher func(ctx context.Context) (*sidecar.RemoteBridgeEndpoint, error)
type tailscaleProbe func(ctx context.Context) string

type mobileGateway struct {
	mu          sync.RWMutex
	cfg         gatewayConfig
	upstream    *sidecar.RemoteBridgeEndpoint
	auth        *deviceAuthStore
	server      *http.Server
	listener    net.Listener
	listenAddr  string
	lanURL      string
	tailscale   string
	customURL   string
	pairingCode string
	qrURI       string
	qrDataURI   string
	showQR      bool
	lastErr     string
	pairTries   map[string][]time.Time

	fetchEndpoint endpointFetcher
	detectTS      tailscaleProbe
}

func newMobileGateway(fetch endpointFetcher) *mobileGateway {
	return &mobileGateway{
		cfg: gatewayConfig{
			Enabled:          true,
			ListenAddr:       "0.0.0.0:8420",
			PreferredNetwork: "auto",
		},
		pairTries:     make(map[string][]time.Time),
		fetchEndpoint: fetch,
		detectTS:      defaultDetectTailscale,
	}
}

func (g *mobileGateway) applyConfig(raw map[string]any) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if raw == nil {
		return
	}
	if b, ok := raw["enabled"].(bool); ok {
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
}

// Start connects to the host's private loopback bridge via host.remote.endpoint
// and starts the external HTTP + SSE mobile sync listener.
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
	fetcher := g.fetchEndpoint
	g.mu.Unlock()

	if fetcher == nil {
		return errors.New("mobile-sync: remote bridge endpoint provider unavailable")
	}
	ep, err := fetcher(ctx)
	if err != nil {
		g.setError(err.Error())
		return err
	}
	if ep == nil || strings.TrimSpace(ep.BaseURL) == "" {
		err := errors.New("mobile-sync: empty host bridge endpoint")
		g.setError(err.Error())
		return err
	}
	upURL, err := url.Parse(strings.TrimSpace(ep.BaseURL))
	if err != nil {
		g.setError(err.Error())
		return err
	}

	g.mu.Lock()
	auth := g.auth
	g.mu.Unlock()
	if auth == nil {
		auth, err = newDeviceAuthStore(ep.DevicesPath)
		if err != nil {
			g.setError(err.Error())
			return err
		}
	}

	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		g.setError(err.Error())
		return err
	}

	actualAddr := ln.Addr().String()
	lanURL := advertisedLANURL(actualAddr)
	pairCode := auth.CreatePairingCode(10 * time.Minute)

	proxy := newLoopbackReverseProxy(upURL, ep.Token)
	handler := g.buildHTTPHandler(auth, proxy)
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	g.mu.Lock()
	g.upstream = ep
	g.auth = auth
	g.server = srv
	g.listener = ln
	g.listenAddr = actualAddr
	g.lanURL = lanURL
	g.pairingCode = pairCode
	g.lastErr = ""
	g.cfg.Enabled = true
	g.mu.Unlock()

	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			g.setError(err.Error())
		}
	}()

	return nil
}

// Stop shuts down the external LAN listener so zero external ports remain open.
func (g *mobileGateway) Stop() {
	g.mu.Lock()
	srv := g.server
	ln := g.listener
	g.server = nil
	g.listener = nil
	g.cfg.Enabled = false
	g.showQR = false
	g.mu.Unlock()

	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	} else if ln != nil {
		_ = ln.Close()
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
	}

	return gatewayStatus{
		Running:          g.server != nil,
		Enabled:          g.cfg.Enabled,
		ListenAddr:       g.listenAddr,
		LANURL:           g.lanURL,
		TailscaleURL:     g.tailscale,
		CustomURL:        g.customURL,
		RelayURL:         relayEffective,
		PreferredNetwork: g.cfg.PreferredNetwork,
		PairingURL:       pairingURL,
		PairingCode:      g.pairingCode,
		PairingURI:       pairingURI,
		ShowQR:           g.showQR,
		QRDataURI:        qrDataURI,
		Devices:          devs,
		LastError:        g.lastErr,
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
	return map[string]any{
		"id":             hostID,
		"name":           hostName,
		"tailscale_host": tsHost,
		"version":        version,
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
	return "https://" + dns
}
