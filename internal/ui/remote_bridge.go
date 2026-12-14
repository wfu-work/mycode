package mycodeui

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"mycode/internal/agent"
	"mycode/internal/contract/plugin"
	"mycode/internal/core"
	"mycode/internal/remote"

	"github.com/egoist/mygo/ui"
)

// remoteSyncState holds the embedded LAN HTTP + SSE server so mobile clients
// share live in-process state and real-time streaming updates with Desktop MyCode.
type remoteSyncState struct {
	mu         sync.RWMutex
	auth       *remote.AuthStore
	handler    http.Handler
	server     *http.Server
	listener   net.Listener
	listenAddr string
	lanURL     string
	// tailscaleURL is the detected tailnet base URL ("" when Tailscale is
	// unavailable); relayURL is the active self-hosted relay base URL;
	// pairingURL is whichever URL the pairing QR currently advertises.
	tailscaleURL string
	customURL    string
	customErr    string
	relayURL     string
	relayTunnel  *remote.RelayTunnel
	relayStatus  remote.RelayStatus
	relayErr     string
	pairingURL   string
	pairingCode  string
	pairingURI   string
	qrSVGURI     string
	qrSVG        *ui.SVG
	errMsg       string

	lastDeltaMu sync.Mutex
	lastDeltaAt map[string]time.Time

	// Private loopback-only bridge granted exclusively to plugins holding
	// the high-risk `remote.bridge` permission (e.g. mycode-mobile-sync).
	localBridgeSrv   *http.Server
	localBridgeLn    net.Listener
	localBridgeURL   string
	localBridgeToken string
}

// EnsureLocalCoreBridge lazily starts an ephemeral loopback-only (`127.0.0.1:0`)
// WorkspaceBackend HTTP server protected by a per-session random bearer token.
// Only plugins granted the high-risk `remote.bridge` permission can query this
// endpoint via `host.remote.endpoint`; no external LAN port is opened by the host.
func (a *App) EnsureLocalCoreBridge(ctx context.Context) (*plugin.RemoteBridgeEndpoint, error) {
	a.remote.mu.Lock()
	if a.remote.localBridgeSrv != nil && a.remote.localBridgeURL != "" {
		ep := &plugin.RemoteBridgeEndpoint{
			BaseURL:  a.remote.localBridgeURL,
			Token:    a.remote.localBridgeToken,
			HostName: a.WorkspaceName,
			Version:  a.AppVersion,
		}
		a.remote.mu.Unlock()
		if dp, err := remote.DefaultAuthPath(); err == nil {
			ep.DevicesPath = dp
		}
		return ep, nil
	}
	a.remote.mu.Unlock()

	auth, err := remote.NewAuthStore("")
	if err != nil {
		return nil, err
	}
	code := auth.CreatePairingCode(time.Minute)
	_, token, err := auth.ExchangePairingCode(code, "mycode-remote-bridge-plugin")
	if err != nil {
		return nil, err
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	a.ensureRemoteBus()
	handler := remote.NewServer(&desktopRemoteAdapter{app: a}, auth)
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	baseURL := "http://" + ln.Addr().String()

	a.remote.mu.Lock()
	if a.remote.localBridgeSrv != nil {
		// Another goroutine raced and won; close our duplicate listener cleanly.
		ep := &plugin.RemoteBridgeEndpoint{
			BaseURL:  a.remote.localBridgeURL,
			Token:    a.remote.localBridgeToken,
			HostName: a.WorkspaceName,
			Version:  a.AppVersion,
		}
		a.remote.mu.Unlock()
		_ = ln.Close()
		if dp, derr := remote.DefaultAuthPath(); derr == nil {
			ep.DevicesPath = dp
		}
		return ep, nil
	}
	a.remote.localBridgeSrv = srv
	a.remote.localBridgeLn = ln
	a.remote.localBridgeURL = baseURL
	a.remote.localBridgeToken = token
	a.remote.mu.Unlock()

	go func() {
		_ = srv.Serve(ln)
	}()

	ep := &plugin.RemoteBridgeEndpoint{
		BaseURL:  baseURL,
		Token:    token,
		HostName: a.WorkspaceName,
		Version:  a.AppVersion,
	}
	if dp, derr := remote.DefaultAuthPath(); derr == nil {
		ep.DevicesPath = dp
	}
	return ep, nil
}

// StopLocalCoreBridge shuts down the private loopback WorkspaceBackend bridge.
func (a *App) StopLocalCoreBridge() {
	a.remote.mu.Lock()
	srv := a.remote.localBridgeSrv
	ln := a.remote.localBridgeLn
	a.remote.localBridgeSrv = nil
	a.remote.localBridgeLn = nil
	a.remote.localBridgeURL = ""
	a.remote.localBridgeToken = ""
	a.remote.mu.Unlock()

	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	} else if ln != nil {
		_ = ln.Close()
	}
}

// buildSessionMCPConfig returns an auto-injected scoped `mycode mcp` config
// whenever the Mobile Use plugin (`mycode-device-mirror`) is active on this host.
// In live desktop mode (`a.Win != nil`), it lazily starts the private loopback
// core bridge (`127.0.0.1:0`) off the UI thread; in headless tests it reuses an
// already-started local bridge without opening unexpected listening sockets.
func (a *App) buildSessionMCPConfig(ctx context.Context, isDemo bool, threadID string, provider agent.Provider) *agent.SessionMCPConfig {
	if a == nil || isDemo || a.Plugins == nil || a.Plugins.SafeMode() || !a.Plugins.HasActivePlugin(deviceMirrorPluginID) {
		return nil
	}
	a.remote.mu.RLock()
	baseURL := a.remote.localBridgeURL
	token := a.remote.localBridgeToken
	a.remote.mu.RUnlock()

	if baseURL == "" && a.Win != nil {
		if ep, err := a.EnsureLocalCoreBridge(ctx); err == nil && ep != nil {
			baseURL = ep.BaseURL
			token = ep.Token
		}
	}
	if baseURL == "" {
		return nil
	}
	return &agent.SessionMCPConfig{
		Enabled:    true,
		WithMobile: true,
		ThreadID:   threadID,
		FromAgent:  string(provider),
		ServerURL:  baseURL,
		Token:      token,
	}
}

// StartRemoteServer starts MyCode's embedded LAN HTTP + SSE server inside the
// desktop app process so desktop and mobile stay synchronized in real time.
func (a *App) StartRemoteServer(listenAddr, devicesPath string) error {
	if a.RemoteRunning() {
		return nil
	}
	if strings.TrimSpace(listenAddr) == "" {
		listenAddr = "0.0.0.0:8420"
	}
	if strings.TrimSpace(devicesPath) == "" {
		var err error
		devicesPath, err = remote.DefaultAuthPath()
		if err != nil {
			a.setRemoteError(err.Error())
			return err
		}
	}

	auth, err := remote.NewAuthStore(devicesPath)
	if err != nil {
		a.setRemoteError(err.Error())
		return err
	}

	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		a.setRemoteError(err.Error())
		return err
	}

	actualAddr := ln.Addr().String()
	advHost := remote.DetectLANAddress(actualAddr)
	lanURL := remote.AdvertisedBaseURL(advHost)
	pairCode := auth.CreatePairingCode(10 * time.Minute)

	bus := a.ensureRemoteBus()
	_ = bus
	handler := remote.NewServer(&desktopRemoteAdapter{app: a}, auth)
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	a.remote.mu.Lock()
	a.remote.auth = auth
	a.remote.handler = handler
	a.remote.server = srv
	a.remote.listener = ln
	a.remote.listenAddr = actualAddr
	a.remote.lanURL = lanURL
	a.remote.tailscaleURL = ""
	a.remote.customURL = ""
	a.remote.customErr = ""
	if norm, normErr := remote.NormalizeCustomEndpointURL(a.CustomSyncURL); normErr == nil && norm != "" {
		a.remote.customURL = norm
	}
	a.remote.relayURL = ""
	a.remote.relayErr = ""
	a.remote.errMsg = ""
	a.remote.mu.Unlock()
	a.setRemotePairing(pairCode)

	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			a.setRemoteError(err.Error())
		}
	}()

	if a.tailscaleDetect != nil {
		go a.refreshTailscaleStatus()
	}
	if a.RelayEnabled && strings.TrimSpace(a.RelayURL) != "" && strings.TrimSpace(a.RelaySecret) != "" {
		_ = a.restartRelayTunnel()
	}
	a.markSettings()
	return nil
}

// StopRemoteServer shuts down the embedded LAN HTTP + SSE server and any active
// outbound relay tunnel cleanly.
func (a *App) StopRemoteServer() {
	a.remote.mu.Lock()
	srv := a.remote.server
	ln := a.remote.listener
	tunnel := a.remote.relayTunnel
	a.remote.server = nil
	a.remote.listener = nil
	a.remote.handler = nil
	a.remote.relayTunnel = nil
	a.remote.relayURL = ""
	a.remote.relayStatus = remote.RelayStatus{State: remote.RelayDisconnected}
	a.remote.qrSVGURI = ""
	a.remote.qrSVG = nil
	a.remote.mu.Unlock()

	if tunnel != nil {
		tunnel.Stop()
	}
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	} else if ln != nil {
		_ = ln.Close()
	}
	a.markSettings()
}

// SetMobileSyncEnabled toggles the embedded LAN sync server on or off,
// persists the user preference, and refreshes Settings and QR modal overlays.
func (a *App) SetMobileSyncEnabled(on bool) error {
	return a.setMobileSyncEnabledAt(on, "0.0.0.0:8420", "")
}

func (a *App) setMobileSyncEnabledAt(on bool, listenAddr, devicesPath string) error {
	a.MobileSyncEnabled = on
	if a.sig.inited && a.sig.mobileSyncEnabled != nil {
		a.sig.mobileSyncEnabled.Set(on)
	}
	var err error
	if on {
		if !a.RemoteRunning() {
			err = a.StartRemoteServer(listenAddr, devicesPath)
		}
	} else {
		a.MobileQRModalOpen = false
		a.setRemoteError("")
		a.StopRemoteServer()
	}
	a.savePreferences()
	a.markSettings()
	a.markOverlays()
	return err
}

// RemoteQRSVG returns a cached vector QR code for the active pairing URI so
// the desktop pairing modal can render a crisp scannable code without allocating
// on every frame.
func (a *App) RemoteQRSVG() *ui.SVG {
	a.remote.mu.RLock()
	uri := a.remote.pairingURI
	if uri != "" && a.remote.qrSVG != nil && a.remote.qrSVGURI == uri {
		svg := a.remote.qrSVG
		a.remote.mu.RUnlock()
		return svg
	}
	a.remote.mu.RUnlock()

	if uri == "" {
		return nil
	}
	raw, err := remote.EncodeQRSVG(uri)
	if err != nil {
		return nil
	}
	parsed, err := ui.ParseSVG([]byte(raw))
	if err != nil {
		return nil
	}
	a.remote.mu.Lock()
	if a.remote.pairingURI == uri {
		a.remote.qrSVGURI = uri
		a.remote.qrSVG = parsed
	}
	a.remote.mu.Unlock()
	return parsed
}

// RemoteHandler creates an authenticated remote.Server handler backed directly
// by this App without opening a network socket (used by deterministic tests).
func (a *App) RemoteHandler(auth *remote.AuthStore) http.Handler {
	a.ensureRemoteBus()
	a.remote.mu.Lock()
	a.remote.auth = auth
	a.remote.mu.Unlock()
	return remote.NewServer(&desktopRemoteAdapter{app: a}, auth)
}

func (a *App) ensureRemoteBus() *core.EventBus {
	eng := a.ensureEngine()
	eng.WatchRegistry()
	return eng.Bus()
}

func (a *App) setRemoteError(msg string) {
	a.remote.mu.Lock()
	a.remote.errMsg = msg
	a.remote.mu.Unlock()
}

// RemoteRunning reports whether the embedded desktop LAN sync server is active.
func (a *App) RemoteRunning() bool {
	a.remote.mu.RLock()
	defer a.remote.mu.RUnlock()
	return a.remote.server != nil
}

// RemoteLANURL returns the advertised LAN HTTP URL for iPhone pairing.
func (a *App) RemoteLANURL() string {
	a.remote.mu.RLock()
	defer a.remote.mu.RUnlock()
	return a.remote.lanURL
}

// RemotePairingCode returns the active one-time 8-char mobile pairing code.
func (a *App) RemotePairingCode() string {
	a.remote.mu.RLock()
	defer a.remote.mu.RUnlock()
	return a.remote.pairingCode
}

// RemotePairingURI returns the `mycode://pair?...` URI for QR pairing.
func (a *App) RemotePairingURI() string {
	a.remote.mu.RLock()
	defer a.remote.mu.RUnlock()
	return a.remote.pairingURI
}

// RemoteError returns the last startup/runtime error, if any.
func (a *App) RemoteError() string {
	a.remote.mu.RLock()
	defer a.remote.mu.RUnlock()
	return a.remote.errMsg
}

// RemotePairedDeviceCount returns the number of paired mobile devices.
func (a *App) RemotePairedDeviceCount() int {
	a.remote.mu.RLock()
	auth := a.remote.auth
	a.remote.mu.RUnlock()
	if auth == nil {
		return 0
	}
	return len(auth.ListDevices())
}

// RegenerateRemotePairingCode mints a fresh 10-minute one-time pairing code.
func (a *App) RegenerateRemotePairingCode() string {
	a.remote.mu.RLock()
	auth := a.remote.auth
	a.remote.mu.RUnlock()
	if auth == nil {
		return ""
	}
	code := auth.CreatePairingCode(10 * time.Minute)
	a.setRemotePairing(code)
	a.markSettings()
	a.markOverlays()
	// Networks change (Tailscale toggled, Wi-Fi switched); re-probe so the
	// fresh code is paired with a reachable host.
	a.refreshTailscaleAsync()
	return code
}

// mobileSyncNetwork* values pin the pairing QR to a specific transport when
// multiple routes (self-hosted Relay, Custom forwarded URL, Tailscale, LAN)
// are available.
const (
	mobileSyncNetworkLAN       = "lan"
	mobileSyncNetworkTailscale = "tailscale"
	mobileSyncNetworkCustom    = "custom"
	mobileSyncNetworkRelay     = "relay"
)

func normalizeMobileSyncNetwork(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case mobileSyncNetworkLAN:
		return mobileSyncNetworkLAN
	case mobileSyncNetworkTailscale:
		return mobileSyncNetworkTailscale
	case mobileSyncNetworkCustom:
		return mobileSyncNetworkCustom
	case mobileSyncNetworkRelay:
		return mobileSyncNetworkRelay
	default:
		return ""
	}
}

func (a *App) relaySecretPath() string {
	if strings.TrimSpace(a.PrefsPath) != "" {
		return filepath.Join(filepath.Dir(a.PrefsPath), "relay-secret")
	}
	return ""
}

// setRemotePairing rebuilds the advertised base URL and `mycode://pair` URI for
// code from the current LAN/Tailscale/Custom/Relay URLs and the user's network
// choice, and invalidates the cached QR code. Must run on the UI thread because
// it reads MobileSyncNetwork.
func (a *App) setRemotePairing(code string) {
	a.remote.mu.Lock()
	base := a.remote.lanURL
	switch a.MobileSyncNetwork {
	case mobileSyncNetworkLAN:
		base = a.remote.lanURL
	case mobileSyncNetworkRelay:
		if a.remote.relayURL != "" {
			base = a.remote.relayURL
		} else if a.remote.customURL != "" {
			base = a.remote.customURL
		} else if a.remote.tailscaleURL != "" {
			base = a.remote.tailscaleURL
		}
	case mobileSyncNetworkCustom:
		if a.remote.customURL != "" {
			base = a.remote.customURL
		} else if a.remote.relayURL != "" {
			base = a.remote.relayURL
		} else if a.remote.tailscaleURL != "" {
			base = a.remote.tailscaleURL
		}
	case mobileSyncNetworkTailscale:
		if a.remote.tailscaleURL != "" {
			base = a.remote.tailscaleURL
		}
	default:
		if a.remote.relayURL != "" {
			base = a.remote.relayURL
		} else if a.remote.customURL != "" {
			base = a.remote.customURL
		} else if a.remote.tailscaleURL != "" {
			base = a.remote.tailscaleURL
		}
	}
	a.remote.pairingURL = base
	a.remote.pairingCode = code
	a.remote.pairingURI = fmt.Sprintf("mycode://pair?host=%s&code=%s", url.QueryEscape(base), url.QueryEscape(code))
	a.remote.qrSVGURI = ""
	a.remote.qrSVG = nil
	a.remote.mu.Unlock()
}

// ConfigureCustomSyncURL validates, persists, and activates a custom externally
// reachable URL (such as an frp / SSH port forward / Cloudflare Tunnel / reverse
// proxy address) for mobile QR pairing without rotating the pairing code.
func (a *App) ConfigureCustomSyncURL(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		a.CustomSyncURL = ""
		if a.sig.inited && a.sig.customSyncURL != nil {
			a.sig.customSyncURL.Set("")
		}
		a.remote.mu.Lock()
		a.remote.customURL = ""
		a.remote.customErr = ""
		a.remote.mu.Unlock()
		if a.MobileSyncNetwork == mobileSyncNetworkCustom {
			a.MobileSyncNetwork = ""
		}
		a.setRemotePairing(a.RemotePairingCode())
		a.savePreferences()
		a.markSettings()
		a.markOverlays()
		return nil
	}

	norm, err := remote.NormalizeCustomEndpointURL(trimmed)
	if err != nil {
		a.remote.mu.Lock()
		a.remote.customErr = err.Error()
		a.remote.mu.Unlock()
		a.markSettings()
		return err
	}

	a.CustomSyncURL = norm
	if a.sig.inited && a.sig.customSyncURL != nil {
		a.sig.customSyncURL.Set(norm)
	}
	a.remote.mu.Lock()
	a.remote.customURL = norm
	a.remote.customErr = ""
	a.remote.mu.Unlock()
	a.MobileSyncNetwork = mobileSyncNetworkCustom
	a.setRemotePairing(a.RemotePairingCode())
	a.savePreferences()
	a.markSettings()
	a.markOverlays()
	return nil
}

// RemoteCustomURL returns the active custom forwarded base URL, or "".
func (a *App) RemoteCustomURL() string {
	a.remote.mu.RLock()
	defer a.remote.mu.RUnlock()
	return a.remote.customURL
}

// RemoteCustomError returns the last custom URL validation error, or "".
func (a *App) RemoteCustomError() string {
	a.remote.mu.RLock()
	defer a.remote.mu.RUnlock()
	return a.remote.customErr
}

// ConfigureRelay updates the desktop app's self-hosted relay configuration,
// persists non-secret fields to preferences.json and the secret to a 0600 file,
// and starts or stops the outbound reverse tunnel immediately.
func (a *App) ConfigureRelay(rawURL, secret string, enabled bool) error {
	a.RelayURL = strings.TrimSpace(rawURL)
	a.RelaySecret = strings.TrimSpace(secret)
	a.RelayEnabled = enabled
	if a.sig.inited {
		if a.sig.relayURL != nil {
			a.sig.relayURL.Set(a.RelayURL)
		}
		if a.sig.relaySecret != nil {
			a.sig.relaySecret.Set(a.RelaySecret)
		}
	}

	if enabled {
		if !remote.ValidateRelayHostID(a.RelayHostID) {
			a.RelayHostID = remote.GenerateRelayHostID()
		}
		if norm, err := remote.NormalizeRelayBaseURL(a.RelayURL); err == nil {
			a.RelayURL = norm
			if a.sig.inited && a.sig.relayURL != nil {
				a.sig.relayURL.Set(a.RelayURL)
			}
		}
	}

	if secPath := a.relaySecretPath(); secPath != "" {
		_ = remote.SaveRelaySecret(secPath, a.RelaySecret)
	}

	var retErr error
	if !enabled {
		a.stopRelayTunnel()
		if a.MobileSyncNetwork == mobileSyncNetworkRelay {
			a.MobileSyncNetwork = ""
		}
		a.setRemotePairing(a.RemotePairingCode())
	} else {
		retErr = a.restartRelayTunnel()
		if retErr == nil {
			a.MobileSyncNetwork = mobileSyncNetworkRelay
			a.setRemotePairing(a.RemotePairingCode())
		}
	}

	a.savePreferences()
	a.markSettings()
	a.markOverlays()
	return retErr
}

// SetRelayEnabled toggles the outbound relay tunnel using the currently entered
// RelayURL and RelaySecret.
func (a *App) SetRelayEnabled(on bool) error {
	return a.ConfigureRelay(a.RelayURL, a.RelaySecret, on)
}

func (a *App) stopRelayTunnel() {
	a.remote.mu.Lock()
	tunnel := a.remote.relayTunnel
	a.remote.relayTunnel = nil
	a.remote.relayURL = ""
	a.remote.relayErr = ""
	a.remote.relayStatus = remote.RelayStatus{State: remote.RelayDisconnected}
	a.remote.mu.Unlock()
	if tunnel != nil {
		tunnel.Stop()
	}
}

func (a *App) restartRelayTunnel() error {
	a.stopRelayTunnel()

	a.remote.mu.RLock()
	handler := a.remote.handler
	a.remote.mu.RUnlock()
	if handler == nil {
		return nil
	}

	if !remote.ValidateRelayHostID(a.RelayHostID) {
		a.RelayHostID = remote.GenerateRelayHostID()
	}
	hostName := strings.TrimSpace(a.WorkspaceName)
	if hostName == "" {
		hostName = remote.DefaultHostname()
	}

	var tunnel *remote.RelayTunnel
	var err error
	tunnel, err = remote.NewRelayTunnel(remote.RelayTunnelConfig{
		RelayURL:    a.RelayURL,
		Secret:      a.RelaySecret,
		HostID:      a.RelayHostID,
		HostName:    hostName,
		HostKind:    "desktop",
		HostVersion: a.AppVersion,
		Handler:     handler,
		OnStatus: func(st remote.RelayStatus) {
			a.runOnUI(func() {
				a.remote.mu.Lock()
				// Ignore stale callbacks from an already-replaced tunnel instance.
				if a.remote.relayTunnel != tunnel {
					a.remote.mu.Unlock()
					return
				}
				a.remote.relayStatus = st
				a.remote.relayErr = st.Err
				if st.PublicURL != "" {
					a.remote.relayURL = st.PublicURL
				}
				code := a.remote.pairingCode
				a.remote.mu.Unlock()
				a.setRemotePairing(code)
				a.markSettings()
				a.markOverlays()
			})
		},
	})
	if err != nil {
		a.remote.mu.Lock()
		a.remote.relayErr = err.Error()
		a.remote.relayStatus = remote.RelayStatus{State: remote.RelayDisconnected, Err: err.Error()}
		a.remote.mu.Unlock()
		return err
	}

	a.remote.mu.Lock()
	a.remote.relayTunnel = tunnel
	a.remote.relayURL = tunnel.PublicURL()
	a.remote.relayErr = ""
	a.remote.relayStatus = remote.RelayStatus{
		State:     remote.RelayConnecting,
		HostID:    tunnel.HostID(),
		PublicURL: tunnel.PublicURL(),
	}
	a.remote.mu.Unlock()
	tunnel.Start(context.Background())
	return nil
}

// RemoteRelayURL returns the externally reachable relay URL for this desktop host, or "".
func (a *App) RemoteRelayURL() string {
	a.remote.mu.RLock()
	defer a.remote.mu.RUnlock()
	return a.remote.relayURL
}

// RemoteRelayStatus returns the live outbound relay tunnel status.
func (a *App) RemoteRelayStatus() remote.RelayStatus {
	a.remote.mu.RLock()
	defer a.remote.mu.RUnlock()
	return a.remote.relayStatus
}

// RemoteRelayError returns the latest relay configuration or connection error.
func (a *App) RemoteRelayError() string {
	a.remote.mu.RLock()
	defer a.remote.mu.RUnlock()
	return a.remote.relayErr
}

// PairRelayWithCode exchanges a one-time pairing code generated by mycode-server
// for a dedicated host token (mcs_...) and immediately connects the outbound tunnel.
func (a *App) PairRelayWithCode(rawURL, pairCode string) error {
	normURL, err := remote.NormalizeRelayBaseURL(rawURL)
	if err != nil {
		a.setRelayError(err.Error())
		return err
	}
	code := strings.TrimSpace(pairCode)
	if code == "" {
		err := errors.New("pairing code is required")
		a.setRelayError(err.Error())
		return err
	}
	a.RelayURL = normURL
	a.RelayPairCode = code
	if a.sig.inited {
		if a.sig.relayURL != nil {
			a.sig.relayURL.Set(normURL)
		}
		if a.sig.relayPairCode != nil {
			a.sig.relayPairCode.Set(code)
		}
	}
	a.setRelayError("")

	hostID := a.RelayHostID
	hostName := strings.TrimSpace(a.WorkspaceName)
	if hostName == "" {
		hostName = remote.DefaultHostname()
	}
	appVer := a.AppVersion

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		res, err := remote.ExchangeRelayPairingCode(ctx, normURL, code, hostID, hostName, "desktop", appVer)
		a.runOnUI(func() {
			if err != nil {
				a.setRelayError(err.Error())
				return
			}
			a.finishRelayOnboarding(normURL, res)
		})
	}()
	return nil
}

// ConnectRelayViaOAuth starts a local loopback HTTP callback listener and opens
// mycode-server's /connect/mycode consent page in the user's browser for one-click
// host provisioning without manually copying tokens or pairing codes.
func (a *App) ConnectRelayViaOAuth(rawURL string) error {
	a.CancelRelayOAuth()

	normURL, err := remote.NormalizeRelayBaseURL(rawURL)
	if err != nil {
		a.setRelayError(err.Error())
		return err
	}
	var stateBytes [16]byte
	if _, err := rand.Read(stateBytes[:]); err != nil {
		a.setRelayError(err.Error())
		return err
	}
	state := hex.EncodeToString(stateBytes[:])

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		a.setRelayError(err.Error())
		return err
	}

	hostID := a.RelayHostID
	hostName := strings.TrimSpace(a.WorkspaceName)
	if hostName == "" {
		hostName = remote.DefaultHostname()
	}
	appVer := a.AppVersion
	callbackURL := fmt.Sprintf("http://%s/callback", ln.Addr().String())
	authURL := fmt.Sprintf("%s/connect/mycode?callback=%s&state=%s&host_name=%s",
		normURL,
		url.QueryEscape(callbackURL),
		url.QueryEscape(state),
		url.QueryEscape(hostName),
	)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	mux := http.NewServeMux()
	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	var finishOnce sync.Once
	stopServer := func() {
		finishOnce.Do(func() {
			cancel()
			go func() {
				shutCtx, shutCancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer shutCancel()
				_ = srv.Shutdown(shutCtx)
			}()
		})
	}

	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		gotState := strings.TrimSpace(q.Get("state"))
		gotCode := strings.TrimSpace(q.Get("code"))
		if gotState != state || gotCode == "" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(renderOAuthResultHTML(false, "Invalid or missing OAuth callback parameters.")))
			return
		}

		exCtx, exCancel := context.WithTimeout(context.Background(), 15*time.Second)
		res, exErr := remote.ExchangeRelayOAuthCode(exCtx, normURL, gotCode, hostID, hostName, "desktop", appVer)
		exCancel()
		if exErr != nil {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(renderOAuthResultHTML(false, exErr.Error())))
			a.runOnUI(func() {
				a.RelayOAuthPending = false
				a.setRelayError(exErr.Error())
			})
			stopServer()
			return
		}

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(renderOAuthResultHTML(true, hostName)))
		a.runOnUI(func() {
			a.RelayOAuthPending = false
			a.finishRelayOnboarding(normURL, res)
		})
		stopServer()
	})

	a.relayOAuthMu.Lock()
	a.relayOAuthCancel = stopServer
	a.relayOAuthMu.Unlock()

	a.RelayURL = normURL
	a.RelayOAuthPending = true
	if a.sig.inited && a.sig.relayURL != nil {
		a.sig.relayURL.Set(normURL)
	}
	a.setRelayError("")

	go func() {
		defer stopServer()
		_ = srv.Serve(ln)
	}()
	go func() {
		<-ctx.Done()
		stopServer()
		a.runOnUI(func() {
			if a.RelayOAuthPending {
				a.RelayOAuthPending = false
				a.markSettings()
			}
		})
	}()

	a.openExternalURL(authURL)
	return nil
}

// CancelRelayOAuth cancels any in-flight loopback browser OAuth callback listener.
func (a *App) CancelRelayOAuth() {
	a.relayOAuthMu.Lock()
	cancel := a.relayOAuthCancel
	a.relayOAuthCancel = nil
	a.relayOAuthMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if a.RelayOAuthPending {
		a.RelayOAuthPending = false
		a.markSettings()
	}
}

func (a *App) setRelayError(msg string) {
	a.remote.mu.Lock()
	a.remote.relayErr = msg
	a.remote.mu.Unlock()
	a.markSettings()
}

func (a *App) finishRelayOnboarding(normURL string, res *remote.RelayPairResult) {
	if res == nil {
		return
	}
	if !a.RemoteRunning() {
		_ = a.SetMobileSyncEnabled(true)
	}
	if strings.TrimSpace(res.RelayHostID) != "" {
		a.RelayHostID = strings.TrimSpace(res.RelayHostID)
	}
	a.RelayPairCode = ""
	if a.sig.inited && a.sig.relayPairCode != nil {
		a.sig.relayPairCode.Set("")
	}
	a.pendingToast = a.t("settings.general.relayPairedSuccess")
	_ = a.ConfigureRelay(normURL, res.HostToken, true)
	if a.Win != nil {
		a.Win.Show()
		a.Win.Focus()
	}
}

func renderOAuthResultHTML(ok bool, detail string) string {
	title := "MyCode Authorization Complete"
	badge := "Connected"
	color := "#10b981"
	msg := fmt.Sprintf("Device <b>%s</b> is now paired with MyCode Server. You can close this tab and return to MyCode.", html.EscapeString(detail))
	if !ok {
		title = "MyCode Authorization Failed"
		badge = "Error"
		color = "#ef4444"
		msg = html.EscapeString(detail)
	}
	return fmt.Sprintf(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width,initial-scale=1" />
<title>%s</title>
<style>
  :root { color-scheme: light dark; }
  body { margin:0; min-height:100vh; display:grid; place-items:center; font-family:-apple-system,BlinkMacSystemFont,"Inter","PingFang SC",sans-serif; background:Canvas; color:CanvasText; }
  .box { max-width:420px; padding:28px 32px; text-align:center; }
  .pill { display:inline-block; padding:4px 12px; border-radius:999px; font-size:12px; font-weight:600; color:#fff; background:%s; margin-bottom:14px; }
  h1 { font-size:20px; margin:0 0 10px; font-weight:600; }
  p { font-size:14px; line-height:1.6; opacity:.78; margin:0; }
</style>
</head>
<body>
  <div class="box">
    <div class="pill">%s</div>
    <h1>%s</h1>
    <p>%s</p>
  </div>
</body>
</html>`, title, color, badge, title, msg)
}

// refreshTailscaleStatus probes Tailscale synchronously (blocking on the CLI)
// and applies the result on the UI thread. Never call it from the UI thread
// in live mode; use refreshTailscaleAsync instead.
func (a *App) refreshTailscaleStatus() {
	detect := a.tailscaleDetect
	if detect == nil {
		return
	}
	a.remote.mu.RLock()
	running := a.remote.server != nil
	listenAddr := a.remote.listenAddr
	a.remote.mu.RUnlock()
	if !running {
		return
	}
	_, port, err := net.SplitHostPort(listenAddr)
	if err != nil {
		return
	}
	tsURL := detect(port).BaseURL(port)
	a.runOnUI(func() {
		a.remote.mu.Lock()
		// The server may have been stopped/restarted on another port while
		// the CLI probe was running; drop stale results.
		stale := a.remote.server == nil || a.remote.listenAddr != listenAddr
		changed := !stale && a.remote.tailscaleURL != tsURL
		if changed {
			a.remote.tailscaleURL = tsURL
		}
		code := a.remote.pairingCode
		a.remote.mu.Unlock()
		if !changed {
			return
		}
		a.setRemotePairing(code)
		a.markSettings()
		a.markOverlays()
	})
}

// refreshTailscaleAsync re-probes Tailscale on a background goroutine.
func (a *App) refreshTailscaleAsync() {
	if a.tailscaleDetect == nil || !a.RemoteRunning() {
		return
	}
	go a.refreshTailscaleStatus()
}

// SetMobileSyncNetwork switches the pairing QR between Tailscale ("") and
// LAN ("lan") without rotating the pairing code, and persists the choice.
func (a *App) SetMobileSyncNetwork(network string) {
	network = normalizeMobileSyncNetwork(network)
	if a.MobileSyncNetwork == network {
		return
	}
	a.MobileSyncNetwork = network
	a.setRemotePairing(a.RemotePairingCode())
	a.savePreferences()
	a.markSettings()
	a.markOverlays()
}

// remoteListenPort returns the embedded server's TCP port (e.g. "8420").
func (a *App) remoteListenPort() string {
	a.remote.mu.RLock()
	addr := a.remote.listenAddr
	a.remote.mu.RUnlock()
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "8420"
	}
	return port
}

// RemoteTailscaleURL returns the detected tailnet base URL, or "".
func (a *App) RemoteTailscaleURL() string {
	a.remote.mu.RLock()
	defer a.remote.mu.RUnlock()
	return a.remote.tailscaleURL
}

// RemotePairingURL returns the base URL currently embedded in the pairing QR.
func (a *App) RemotePairingURL() string {
	a.remote.mu.RLock()
	defer a.remote.mu.RUnlock()
	return a.remote.pairingURL
}

// publishRemoteEvent broadcasts an immediate real-time SSE update to all paired phones
// through the embedded core.Engine EventBus.
func (a *App) publishRemoteEvent(kind string, payload any) {
	eng := a.engineIfInit()
	if eng == nil {
		return
	}
	eng.Bus().Publish(kind, payload)
}

// publishRemoteDelta broadcasts streaming text/thinking deltas throttled to ~80ms
// per thread so mobile UI stays live and smooth without saturating SSE.
func (a *App) publishRemoteDelta(threadID string) {
	eng := a.engineIfInit()
	if eng == nil || threadID == "" {
		return
	}
	bus := eng.Bus()

	now := time.Now()
	a.remote.lastDeltaMu.Lock()
	if a.remote.lastDeltaAt == nil {
		a.remote.lastDeltaAt = make(map[string]time.Time)
	}
	if prev, ok := a.remote.lastDeltaAt[threadID]; ok && now.Sub(prev) < 80*time.Millisecond {
		a.remote.lastDeltaMu.Unlock()
		return
	}
	a.remote.lastDeltaAt[threadID] = now
	a.remote.lastDeltaMu.Unlock()

	bus.Publish("message.delta", map[string]any{
		"thread_id": threadID,
	})
}

// runOnUISync executes fn safely on the MyGo UI thread and waits for completion.
// When mutate is true, it also triggers a UI sync so desktop views update immediately.
func (a *App) runOnUISync(ctx context.Context, mutate bool, fn func()) error {
	if a.Win != nil {
		done := make(chan struct{})
		a.Win.Update(func() {
			defer close(done)
			fn()
			if mutate {
				a.Sync()
			}
		})
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		select {
		case <-done:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return context.DeadlineExceeded
		}
	}

	a.testMu.Lock()
	a.deferSignalSync.Store(true)
	fn()
	a.deferSignalSync.Store(false)
	uiCtx := a.uiCtx
	a.testMu.Unlock()
	if mutate && uiCtx != nil {
		uiCtx.Post(a.Sync)
	}
	return nil
}
