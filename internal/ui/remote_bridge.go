package mycodeui

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"mycode/internal/agent"
	"mycode/internal/contract/plugin"
	"mycode/internal/core"
	"mycode/internal/git"
	"mycode/internal/remote"

	"github.com/egoist/mygo/ui"
)

// remoteSyncState holds the embedded LAN HTTP + SSE server so mobile clients
// share live in-process state and real-time streaming updates with Desktop MyCode.
type remoteSyncState struct {
	mu         sync.RWMutex
	bus        *core.EventBus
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
	a.remote.mu.Lock()
	defer a.remote.mu.Unlock()
	if a.remote.bus == nil {
		a.remote.bus = core.NewEventBus(5000)
	}
	return a.remote.bus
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

// publishRemoteEvent broadcasts an immediate real-time SSE update to all paired phones.
func (a *App) publishRemoteEvent(kind string, payload any) {
	a.remote.mu.RLock()
	bus := a.remote.bus
	a.remote.mu.RUnlock()
	if bus == nil {
		return
	}
	bus.Publish(kind, payload)
}

// publishRemoteDelta broadcasts streaming text/thinking deltas throttled to ~80ms
// per thread so mobile UI stays live and smooth without saturating SSE.
func (a *App) publishRemoteDelta(threadID string) {
	a.remote.mu.RLock()
	bus := a.remote.bus
	a.remote.mu.RUnlock()
	if bus == nil || threadID == "" {
		return
	}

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
		select {
		case <-done:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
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

// desktopRemoteAdapter bridges remote.Server directly onto live Desktop MyCode App state.
type desktopRemoteAdapter struct {
	app *App
}

var _ remote.WorkspaceBackend = (*desktopRemoteAdapter)(nil)

func (d *desktopRemoteAdapter) Bus() *core.EventBus {
	return d.app.ensureRemoteBus()
}

func (d *desktopRemoteAdapter) Snapshot() core.Snapshot {
	var snap core.Snapshot
	_ = d.app.runOnUISync(context.Background(), false, func() {
		snap = d.buildSnapshotLocked(false)
	})
	return snap
}

func (d *desktopRemoteAdapter) buildSnapshotLocked(includeMessages bool) core.Snapshot {
	a := d.app
	hostName := strings.TrimSpace(a.WorkspaceName)
	if hostName == "" || hostName == "MyCode Workspace" {
		hostName = remote.DefaultHostname()
	}

	advertised := a.RemoteTailscaleURL()
	if advertised == "" {
		advertised = a.RemoteLANURL()
	}
	hostInfo := core.HostInfo{
		ID:            "host-" + strings.ToLower(strings.ReplaceAll(hostName, " ", "-")),
		Name:          hostName,
		TailscaleHost: strings.TrimPrefix(strings.TrimPrefix(advertised, "http://"), "https://"),
		Version:       a.currentAppVersion(),
		Online:        true,
	}

	repos := make([]core.Repo, 0, len(a.Repos))
	repoNameByID := make(map[string]string, len(a.Repos))
	for _, r := range a.Repos {
		if r.IsDemo {
			continue
		}
		repoNameByID[r.ID] = r.Name
		repos = append(repos, core.Repo{
			ID:         r.ID,
			Name:       r.Name,
			Path:       r.Path,
			BaseBranch: r.BaseBranch,
			Branches:   append([]string(nil), r.Branches...),
			NonGit:     r.NonGit,
			SubRepos:   append([]string(nil), r.SubRepos...),
		})
	}

	catalog := a.providerCatalog()
	agents := make([]core.AgentInfo, 0, len(catalog))
	for _, m := range catalog {
		installed := false
		if st, ok := a.CLIStatus[agent.Provider(m.Provider)]; ok {
			installed = st.Installed
		}
		enabled := true
		if len(a.EnabledAgents) > 0 {
			enabled = a.EnabledAgents[m.Provider]
		}
		agents = append(agents, core.AgentInfo{
			ID:           string(m.Provider),
			Name:         m.Name,
			Label:        m.Label,
			Enabled:      enabled,
			Installed:    installed,
			DefaultModel: m.Label,
			Models:       core.ConvertAgentModels(a.modelsForProvider(m.Provider)),
			Permissions:  core.ConvertPermissionChoices(agent.Provider(m.Provider), a.t),
		})
	}

	threads := make([]core.Thread, 0, len(a.Threads))
	approvals := make([]core.Approval, 0)
	for _, th := range a.Threads {
		if th == nil || th.IsDemo {
			continue
		}
		ct := d.convertThreadLocked(th, repoNameByID, includeMessages)
		threads = append(threads, ct)
		approvals = append(approvals, d.extractApprovalsLocked(th, ct.RepoName)...)
	}

	return core.Snapshot{
		Host:      hostInfo,
		Repos:     repos,
		Agents:    agents,
		Threads:   threads,
		Approvals: approvals,
		EventSeq:  a.ensureRemoteBus().Seq(),
	}
}

func (d *desktopRemoteAdapter) convertThreadLocked(th *Thread, repoNameByID map[string]string, includeDetail bool) core.Thread {
	repoName := repoNameByID[th.RepoID]
	if repoName == "" {
		if r := d.app.repoByID(th.RepoID); r != nil {
			repoName = r.Name
		}
	}
	if repoName == "" && th.WorktreePath != "" {
		repoName = filepath.Base(expandHome(th.WorktreePath))
	}
	if repoName == "" {
		repoName = "快速对话"
	}

	status := "ready"
	switch th.Status {
	case StatusRunning:
		status = "running"
	case StatusWaiting:
		status = "waiting"
	}

	added, deleted := 0, 0
	for _, f := range th.Files {
		if f != nil {
			added += f.Added
			deleted += f.Deleted
		}
	}

	prNumber, prURL := "", ""
	if pr := d.app.currentPR(th); pr != nil {
		prNumber, prURL = pr.Number, pr.URL
	}
	snippet := ""
	for i := len(th.Messages) - 1; i >= 0; i-- {
		m := th.Messages[i]
		if m == nil {
			continue
		}
		if snippet == "" && strings.TrimSpace(m.Text) != "" {
			snippet = collapseRemoteSnippet(m.Text)
		}
	}
	if snippet == "" {
		if status == "running" {
			snippet = "Agent 正在运行中…"
		} else if status == "waiting" {
			snippet = "等待批准执行命令…"
		} else {
			snippet = "已就绪"
		}
	}

	updatedAt := th.StartedAt
	if updatedAt.IsZero() && d.app.PrefsPath != "" {
		if st, err := os.Stat(filepath.Join(filepath.Dir(d.app.PrefsPath), "threads", th.ID+".json")); err == nil {
			updatedAt = st.ModTime().UTC()
		}
	}
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}

	model := strings.TrimSpace(th.ModelLabel)
	if model == "" {
		model = strings.TrimSpace(th.ModelID)
	}

	ws := string(th.Workspace)
	if ws == "" {
		ws = "worktree"
	}

	out := core.Thread{
		Unread:         th.Unread,
		ID:             th.ID,
		RepoID:         th.RepoID,
		RepoName:       repoName,
		Title:          th.displayTitle(),
		Snippet:        snippet,
		Branch:         th.Branch,
		BaseBranch:     th.BaseBranch,
		WorktreePath:   th.WorktreePath,
		Workspace:      ws,
		Provider:       string(th.Provider),
		Model:          model,
		ModelID:        th.ModelID,
		Effort:         th.Effort,
		PermissionMode: agent.NormalizePermissionMode(agent.Provider(th.Provider), th.Mode),
		SessionID:      th.SessionID,
		Status:         status,
		UpdatedAt:      updatedAt,
		Added:          added,
		Deleted:        deleted,
		PRNumber:       prNumber,
		PRURL:          prURL,
	}

	out.CanManageQueue = true
	out.QueuedMessages = make([]core.Message, 0, len(th.Queue))
	for _, msg := range th.Queue {
		out.QueuedMessages = append(out.QueuedMessages, remoteQueuedMessage(msg))
	}
	if includeDetail {
		out.Messages = make([]core.Message, 0, len(th.Messages))
		for _, m := range th.Messages {
			if m == nil {
				continue
			}
			message := convertDesktopMessage(m)
			last := m == th.Messages[len(th.Messages)-1]
			if last || th.background != nil {
				for _, card := range th.pendingQuestionCards(m) {
					if card.ReplyAsMessage {
						message.AddAsyncQuestion(questionCardID(m, card), card.Questions, card.SourceText, card.SourceEnd)
					} else {
						message.Questions = append(message.Questions, core.Questionnaire{ID: questionCardID(m, card), Items: card.Questions, CanCancel: card.Responder != nil})
					}
				}
			}
			if last {
				if prompt, _ := pendingTextQuestion(m, th); prompt != nil {
					message.PresentTextQuestion(*prompt)
				}
			}
			if m.Tools != nil {
				activities := make([]core.ToolCall, 0, len(m.Tools.Items))
				for _, item := range m.Tools.Items {
					if item == nil {
						continue
					}
					activities = append(activities, convertDesktopTool(item))
				}
				message.SetTimelineActivities(activities, m.timelineRecorded)
			}
			out.Messages = append(out.Messages, message)
		}
		out.Diffs = convertDesktopDiffs(th.Files)
	} else {
		// Provide lightweight diff file count/meta without heavy unified line payloads.
		out.Diffs = make([]core.DiffFile, 0, len(th.Files))
		for i, f := range th.Files {
			if f == nil {
				continue
			}
			out.Diffs = append(out.Diffs, core.DiffFile{
				ID:         fmt.Sprintf("df-%d", i+1),
				Name:       f.Name,
				Path:       f.Path,
				ChangeKind: f.ChangeKind,
				Added:      f.Added,
				Deleted:    f.Deleted,
			})
		}
	}

	return out
}

func (d *desktopRemoteAdapter) extractApprovalsLocked(th *Thread, repoName string) []core.Approval {
	var out []core.Approval
	for _, m := range th.Messages {
		if m == nil {
			continue
		}
		for _, ap := range m.Approvals {
			if ap == nil {
				continue
			}
			var dec string
			switch ap.State {
			case ApprovalApproved:
				dec = "approved"
			case ApprovalDenied, ApprovalCancelled:
				dec = "denied"
			default:
				dec = ""
			}
			// Only surface pending approvals (resolved ones disappear cleanly).
			if dec != "" {
				continue
			}
			id := ap.HookApprovalID
			if id == "" {
				id = ap.ID
			}
			cmd := strings.TrimPrefix(ap.Headline, "Run ")
			out = append(out, core.Approval{
				ID:                   id,
				ThreadID:             th.ID,
				RepoName:             repoName,
				Branch:               th.Branch,
				WorktreeRelativePath: th.WorktreePath,
				Provider:             string(th.Provider),
				ToolName:             "PreToolUse",
				Command:              cmd,
				CreatedAt:            time.Now().UTC(),
				Decision:             dec,
			})
		}
	}
	return out
}

func convertDesktopMessage(m *Message) core.Message {
	role := "assistant"
	if m.IsUser {
		role = "user"
	}
	cm := core.Message{
		ID:          m.ID,
		Role:        role,
		Text:        m.Text,
		IsStreaming: m.ThinkingLive,
	}
	// Use the turn snapshot so later edits to the same path cannot change this summary.
	if m.InlineDiff != nil {
		for _, f := range m.InlineDiff.Files {
			if f != nil {
				cm.ChangedFiles = append(cm.ChangedFiles, core.DiffFile{
					ID: f.Path, Name: f.Name, Path: f.Path, ChangeKind: f.ChangeKind,
					Added: f.Added, Deleted: f.Deleted,
				})
			}
		}
	}
	if len(m.Attachments) != 0 {
		var names []string
		for _, attachment := range m.Attachments {
			names = append(names, attachment.Name)
			if attachment.IsImage && attachment.Path != "" {
				cm.ImageFiles = append(cm.ImageFiles, attachment.Path)
			}
		}
		cm.AttachedSummary = strings.Join(names, " · ")
	}
	if m.Reasoning != nil {
		cm.ReasoningDuration = m.Reasoning.Duration
		cm.ReasoningSteps = append([]string(nil), m.Reasoning.Steps...)
	}
	for i, ps := range m.PlanSteps {
		cm.PlanSteps = append(cm.PlanSteps, core.PlanStep{
			ID:     fmt.Sprintf("%s-p%d", m.ID, i+1),
			Title:  ps.Title,
			Status: ps.Status,
		})
	}
	if m.Tools != nil {
		for _, it := range m.Tools.Items {
			if it == nil || it.Kind == "reasoning" {
				continue
			}
			cm.Tools = append(cm.Tools, convertDesktopTool(it))
			cm.ImageFiles = append(cm.ImageFiles, it.Images...)
		}
	}
	return cm
}

func convertDesktopTool(item *ToolCallItem) core.ToolCall {
	return core.ToolCall{
		ID: item.ID, Kind: item.Kind,
		Label:        cmp.Or(strings.TrimSpace(item.Label), strings.TrimSpace(item.Target), strings.TrimSpace(item.Summary), item.Kind),
		HookName:     hookName(item),
		DurationText: item.Meta, IsRunning: item.Running, Failed: item.Failed,
		Output: item.Detail, TextOffset: item.textOffset, Action: item.Action,
	}
}

func convertDesktopDiffs(files []*DiffFile) []core.DiffFile {
	out := make([]core.DiffFile, 0, len(files))
	for i, f := range files {
		if f == nil {
			continue
		}
		var oldText, newText string
		if f.PanelDiff != nil {
			if f.PanelDiff.Old != nil {
				oldText = f.PanelDiff.Old.String()
			}
			if f.PanelDiff.New != nil {
				newText = f.PanelDiff.New.String()
			}
		} else if f.InlineDiff != nil {
			if f.InlineDiff.Old != nil {
				oldText = f.InlineDiff.Old.String()
			}
			if f.InlineDiff.New != nil {
				newText = f.InlineDiff.New.String()
			}
		}
		df := core.BuildDiffFile(fmt.Sprintf("df-%d", i+1), git.FileChange{
			Name:       f.Name,
			Path:       f.Path,
			ChangeKind: f.ChangeKind,
			OldContent: oldText,
			NewContent: newText,
		})
		if df.Added == 0 && df.Deleted == 0 {
			df.Added = f.Added
			df.Deleted = f.Deleted
		}
		out = append(out, df)
	}
	return out
}

func (d *desktopRemoteAdapter) ThreadByID(id string) (core.Thread, error) {
	var out core.Thread
	var found bool
	if err := d.app.runOnUISync(context.Background(), false, func() {
		th := d.app.threadByID(id)
		if th == nil || th.IsDemo {
			return
		}
		found = true
		out = d.convertThreadLocked(th, nil, true)
	}); err != nil {
		return core.Thread{}, err
	}
	if !found {
		return core.Thread{}, core.ErrThreadNotFound
	}
	return out, nil
}

func (d *desktopRemoteAdapter) RefreshAllThreadDiffs(ctx context.Context) {
	type target struct {
		id       string
		wtPath   string
		base     string
		multi    bool
		subRepos []string
	}
	var targets []target
	_ = d.app.runOnUISync(ctx, false, func() {
		for _, th := range d.app.Threads {
			if th == nil || th.IsDemo || !d.app.threadHasGitDiffs(th) {
				continue
			}
			wt := expandHome(th.WorktreePath)
			if wt == "" {
				continue
			}
			multi, subs := d.app.threadMultiSubRepos(th)
			targets = append(targets, target{id: th.ID, wtPath: wt, base: th.BaseBranch, multi: multi, subRepos: subs})
		}
	})
	if len(targets) == 0 {
		return
	}

	var wg sync.WaitGroup
	for _, t := range targets {
		wg.Add(1)
		go func(t target) {
			defer wg.Done()
			if acquireDiffWorker(ctx) != nil {
				return
			}
			defer releaseDiffWorker()
			var (
				changes []git.FileChange
				err     error
			)
			if t.multi {
				changes, err = git.MultiRepoStatusAndDiffs(ctx, t.wtPath, t.subRepos)
			} else {
				changes, err = git.StatusAndDiffs(ctx, t.wtPath, t.base)
			}
			if err != nil {
				return
			}
			files := buildDiffFiles(changes)
			_ = d.app.runOnUISync(ctx, true, func() {
				if th := d.app.threadByID(t.id); th != nil {
					th.Files = files
					d.app.markSidebar()
					d.app.markDiff()
				}
			})
		}(t)
	}
	wg.Wait()
	d.app.publishRemoteEvent("workspace.updated", nil)
}

func (d *desktopRemoteAdapter) RefreshThreadDiffs(ctx context.Context, id string) ([]core.DiffFile, error) {
	var wtPath, base string
	var hasGit, isMulti bool
	var subRepos []string
	var found bool
	if err := d.app.runOnUISync(ctx, false, func() {
		th := d.app.threadByID(id)
		if th == nil || th.IsDemo {
			return
		}
		found = true
		hasGit = d.app.threadHasGitDiffs(th)
		isMulti, subRepos = d.app.threadMultiSubRepos(th)
		wtPath = expandHome(th.WorktreePath)
		base = th.BaseBranch
	}); err != nil {
		return nil, err
	}
	if !found {
		return nil, core.ErrThreadNotFound
	}
	if !hasGit || wtPath == "" {
		return []core.DiffFile{}, nil
	}

	if err := acquireDiffWorker(ctx); err != nil {
		return nil, err
	}
	defer releaseDiffWorker()
	var (
		changes []git.FileChange
		err     error
	)
	if isMulti {
		changes, err = git.MultiRepoStatusAndDiffs(ctx, wtPath, subRepos)
	} else {
		changes, err = git.StatusAndDiffs(ctx, wtPath, base)
	}
	if err != nil {
		return []core.DiffFile{}, nil
	}

	uiFiles := buildDiffFiles(changes)
	coreFiles := make([]core.DiffFile, 0, len(changes))
	for i, ch := range changes {
		coreFiles = append(coreFiles, core.BuildDiffFile(fmt.Sprintf("df-%d", i+1), ch))
	}

	_ = d.app.runOnUISync(ctx, true, func() {
		if th := d.app.threadByID(id); th != nil {
			th.Files = uiFiles
			d.app.markSidebar()
			d.app.markDiff()
		}
	})
	return coreFiles, nil
}

func (d *desktopRemoteAdapter) ThreadFileDiff(ctx context.Context, id, relPath string) (core.DiffFile, error) {
	cleaned := filepath.ToSlash(filepath.Clean(strings.TrimSpace(relPath)))
	if cleaned == "" || cleaned == "." || strings.HasPrefix(cleaned, "..") || strings.HasPrefix(cleaned, "/") {
		return core.DiffFile{}, core.ErrInvalidFilePath
	}
	diffs, err := d.RefreshThreadDiffs(ctx, id)
	if err != nil {
		return core.DiffFile{}, err
	}
	for _, df := range diffs {
		if filepath.ToSlash(filepath.Clean(df.Path)) == cleaned {
			return df, nil
		}
	}
	return core.DiffFile{}, fmt.Errorf("file %q not found in thread diffs", cleaned)
}

func (d *desktopRemoteAdapter) ListDirectory(dir string) (core.DirListing, error) {
	return core.ListDirectory(dir)
}

func (d *desktopRemoteAdapter) RegisterRepo(ctx context.Context, path string) (core.Repo, error) {
	info, err := git.InspectWorkspace(ctx, expandHome(path))
	if err != nil {
		return core.Repo{}, err
	}
	var out core.Repo
	if err := d.app.runOnUISync(ctx, true, func() {
		r := d.app.registerRealRepo(info)
		d.app.savePreferences()
		out = core.Repo{
			ID:         r.ID,
			Name:       r.Name,
			Path:       r.Path,
			BaseBranch: r.BaseBranch,
			Branches:   append([]string(nil), r.Branches...),
			NonGit:     r.NonGit,
			SubRepos:   append([]string(nil), r.SubRepos...),
		}
	}); err != nil {
		return core.Repo{}, err
	}
	d.app.publishRemoteEvent("workspace.updated", nil)
	return out, nil
}

func (d *desktopRemoteAdapter) CreateThread(ctx context.Context, in core.CreateThreadInput) (core.Thread, error) {
	mode := strings.ToLower(strings.TrimSpace(in.WorkspaceMode))
	if mode == "" {
		mode = "worktree"
	}

	prov := Provider(core.NormalizeProvider(in.Provider))
	prompt := strings.TrimSpace(in.Prompt)
	title := prompt
	if title == "" {
		title = "新会话"
	}
	title = promptTitle(title)

	var targetRepo *Repo
	var customDir string
	if mode != "quick" {
		if rawPath := strings.TrimSpace(in.RepoPath); rawPath != "" {
			absPath := expandHome(rawPath)
			if info, err := git.InspectWorkspace(ctx, absPath); err == nil {
				var registered Repo
				_ = d.app.runOnUISync(ctx, true, func() {
					registered = d.app.registerRealRepo(info)
					d.app.savePreferences()
				})
				targetRepo = &registered
				if !info.IsGit {
					mode = "main"
				}
			} else {
				return core.Thread{}, fmt.Errorf("directory not found: %s", rawPath)
			}
		} else {
			_ = d.app.runOnUISync(ctx, false, func() {
				for i := range d.app.Repos {
					r := d.app.Repos[i]
					if r.IsDemo {
						continue
					}
					if in.RepoName == "" || strings.EqualFold(r.Name, in.RepoName) || r.ID == in.RepoName {
						cp := r
						targetRepo = &cp
						break
					}
				}
			})
			if targetRepo == nil {
				return core.Thread{}, core.ErrRepoNotFound
			}
		}
	}

	var (
		wtPath     string
		branch     string
		baseBranch string
		wsMode     WorkspaceMode
		repoID     string
	)
	switch {
	case mode == "quick":
		wsMode = WorkspaceQuick
		branch = "quick"
		baseBranch = "main"
	case targetRepo != nil:
		repoID = targetRepo.ID
		if targetRepo.NonGit {
			mode = "main"
		}
		baseBranch = strings.TrimSpace(in.BaseBranch)
		if baseBranch == "" {
			baseBranch = targetRepo.BaseBranch
		}
		if baseBranch == "" && !targetRepo.NonGit {
			baseBranch = "main"
		}
		if mode == "main" {
			wsMode = WorkspaceMainRepo
			wtPath = targetRepo.Path
			branch = baseBranch
		} else {
			wsMode = WorkspaceWorktree
			slug := d.app.branchSlugForPrompt(prompt)
			if slug == "" {
				slug = fmt.Sprintf("mobile-%d", time.Now().Unix()%10000)
			}
			desiredBranch := "feat/" + slug
			desiredWT := d.app.computeWorktreePath(*targetRepo, slug)
			realBranch, realWT, _, err := git.CreateWorktree(ctx, targetRepo.Path, desiredWT, desiredBranch, baseBranch, d.app.RunSetupScript)
			if err != nil {
				return core.Thread{}, err
			}
			branch = realBranch
			wtPath = realWT
		}
	default:
		wsMode = WorkspaceMainRepo
		wtPath = customDir
		branch = "local"
		baseBranch = "main"
	}

	var created core.Thread
	if err := d.app.runOnUISync(ctx, true, func() {
		a := d.app
		modelLabel := strings.TrimSpace(in.Model)
		var modelID string
		if in.ModelID != nil {
			modelID = strings.TrimSpace(*in.ModelID)
			modelLabel = strings.TrimSpace(in.ModelLabel)
			if modelLabel == "" {
				modelLabel = modelID
			}
		}
		if modelLabel == "" {
			for _, m := range a.providerCatalog() {
				if m.Provider == prov {
					modelLabel = m.Label
					break
				}
			}
		}
		th := &Thread{
			ID:           a.nextID("th"),
			RepoID:       repoID,
			Title:        title,
			Branch:       branch,
			BaseBranch:   baseBranch,
			WorktreePath: wtPath,
			Workspace:    wsMode,
			Provider:     prov,
			ModelLabel:   modelLabel,
			ModelID:      modelID,
			Effort:       strings.TrimSpace(in.Effort),
			Mode:         a.defaultModeFor(prov),
			Status:       StatusReady,
			StartedAt:    time.Now(),
			IsDemo:       false,
		}
		if raw := strings.TrimSpace(in.PermissionMode); raw != "" {
			th.Mode = agent.NormalizePermissionMode(agent.Provider(prov), core.ParsePermissionMode(raw))
		}
		a.Threads = append([]*Thread{th}, a.Threads...)
		// If desktop currently has no active real thread (blank tab), open it automatically.
		if a.ActiveThreadID == "" {
			a.selectThread(th.ID)
		}
		a.markSidebar()
		a.markTabs()
		a.savePreferences()

		if prompt != "" {
			a.dispatchPromptToThread(nil, th, prompt, nil, nil)
		}
		created = d.convertThreadLocked(th, nil, true)
	}); err != nil {
		return core.Thread{}, err
	}

	d.app.publishRemoteEvent("thread.created", map[string]string{"thread_id": created.ID})
	return created, nil
}

func (d *desktopRemoteAdapter) UpdateThread(ctx context.Context, id string, in core.UpdateThreadInput) (core.Thread, error) {
	var updated core.Thread
	var found bool
	if err := d.app.runOnUISync(ctx, true, func() {
		th := d.app.threadByID(id)
		if th == nil || th.IsDemo {
			return
		}
		found = true
		if in.Unread != nil {
			d.app.setThreadUnread(th, *in.Unread)
			updated = d.convertThreadLocked(th, nil, false)
			return
		}
		th.setModelID(strings.TrimSpace(in.ModelID))
		if lbl := strings.TrimSpace(in.ModelLabel); lbl != "" {
			th.ModelLabel = lbl
		} else if th.ModelID != "" {
			th.ModelLabel = th.ModelID
		} else {
			for _, m := range d.app.providerCatalog() {
				if m.Provider == th.Provider {
					th.ModelLabel = m.Label
					break
				}
			}
		}
		th.Effort = strings.TrimSpace(in.Effort)
		d.app.rememberModelSelection(th.Provider, th.ModelID, th.Effort, true)
		d.app.markChat()
		d.app.markTabs()
		d.app.markSidebar()
		d.app.savePreferences()
		updated = d.convertThreadLocked(th, nil, true)
	}); err != nil {
		return core.Thread{}, err
	}
	if !found {
		return core.Thread{}, core.ErrThreadNotFound
	}
	if in.Unread == nil {
		d.app.publishRemoteEvent("thread.updated", map[string]string{"thread_id": id})
	}
	return updated, nil
}

func (d *desktopRemoteAdapter) DeleteThread(ctx context.Context, id string, removeWorktree, discardIgnored bool) error {
	done := make(chan error, 1)
	if err := d.app.runOnUISync(ctx, true, func() {
		th := d.app.threadByID(id)
		if th == nil || th.IsDemo {
			done <- core.ErrThreadNotFound
			return
		}
		if d.app.isRemovingWorktree(th) {
			done <- core.ErrWorktreeBusy
			return
		}
		if removeWorktree {
			d.app.deleteThreadByID(ctx, id, discardIgnored, func(_ git.WorktreeRemoval, err error) { done <- err })
		} else {
			remove := func() {
				d.app.deleteSessionOnly(id)
				done <- nil
			}
			if !d.app.stopBackgroundBefore(remove, th) {
				remove()
			}
		}
		d.app.markSidebar()
		d.app.markTabs()
		d.app.markChat()
	}); err != nil {
		return err
	}
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d *desktopRemoteAdapter) SendMessage(ctx context.Context, threadID string, in core.SendMessageInput) (core.Message, error) {
	text := strings.TrimSpace(in.Text)
	if text == "" && len(in.Attachments) == 0 {
		return core.Message{}, errors.New("message text is required")
	}

	staged, cleanup, err := core.StageAttachments(d.app.attachmentsCacheDir(), in.Attachments)
	if err != nil {
		return core.Message{}, err
	}
	var ownership sync.Once
	defer ownership.Do(cleanup)
	var attachments []Attachment
	for _, file := range staged {
		attachments = append(attachments, Attachment{
			Name: file.Name, Path: file.Path, Size: file.Size, IsImage: file.IsImage,
		})
	}

	var out core.Message
	result := core.ErrThreadNotFound
	if err := d.app.runOnUISync(ctx, true, func() {
		th := d.app.threadByID(threadID)
		if th == nil || th.IsDemo {
			return
		}
		if d.app.isRemovingWorktree(th) {
			result = core.ErrWorktreeBusy
			return
		}
		if n := len(th.Messages); n > 0 && th.Messages[n-1] != nil && th.Messages[n-1].hasPendingQuestionRPC() {
			result = core.ErrQuestionPending
			return
		}
		// A timed-out request may have already cleaned up before the UI callback runs.
		claimed := false
		ownership.Do(func() { claimed = true })
		if !claimed {
			return
		}
		result = nil
		msg := QueuedMessage{
			ID:          d.app.nextID("msg-u"),
			Text:        text,
			QuotedRefs:  slices.Clone(in.QuotedFiles),
			Attachments: attachments,
		}
		if pm := strings.TrimSpace(in.PermissionMode); pm != "" {
			msg.PermissionMode = agent.NormalizePermissionMode(agent.Provider(th.Provider), core.ParsePermissionMode(pm))
		}
		out = remoteQueuedMessage(msg)
		d.app.setThreadUnread(th, false)
		if busy, _ := threadActiveRun(th); busy {
			if th.monitoringTasks() && d.app.continueWithTasks(nil, th, msg) {
				return
			}
			d.app.enqueueMessage(th, msg)
			d.app.markChat()
			return
		}
		d.app.dispatchQueuedMessage(nil, th, msg)
		d.app.markChat()
		d.app.markSidebar()
	}); err != nil {
		return core.Message{}, err
	}
	return out, result
}

func (d *desktopRemoteAdapter) UpdateQueue(ctx context.Context, threadID, messageID, action string) (bool, error) {
	var found bool
	var result error
	err := d.app.runOnUISync(ctx, true, func() {
		th := d.app.threadByID(threadID)
		if th == nil || th.IsDemo {
			return
		}
		// Resolve the ID on the UI thread because a desktop action can reorder the queue.
		idx := slices.IndexFunc(th.Queue, func(msg QueuedMessage) bool { return msg.ID == messageID })
		if idx < 0 {
			return
		}
		found = true
		switch action {
		case "promote":
			d.app.promoteQueuedMessage(th, idx)
		case "send":
			if d.app.isRemovingWorktree(th) {
				result = core.ErrWorktreeBusy
				return
			}
			if n := len(th.Messages); n > 0 && th.Messages[n-1] != nil && th.Messages[n-1].hasPendingQuestionRPC() {
				result = core.ErrQuestionPending
				return
			}
			if !d.app.steerQueuedMessage(nil, nil, th, idx) {
				result = errors.New("agent CLI is unavailable")
				return
			}
		case "remove":
			d.app.removeQueuedMessage(th, idx)
		}
	})
	if err != nil {
		return false, err
	}
	return found, result
}

func remoteQueuedMessage(msg QueuedMessage) core.Message {
	return convertDesktopMessage(&Message{ID: msg.ID, IsUser: true, Text: formatPromptDisplay(msg.Text, msg.QuotedRefs), Attachments: msg.Attachments})
}

func (d *desktopRemoteAdapter) AnswerQuestion(ctx context.Context, threadID, questionID string, in core.AnswerQuestionInput) error {
	var result error = core.ErrQuestionClosed
	err := d.app.runOnUISync(ctx, true, func() {
		thread := d.app.threadByID(threadID)
		if thread == nil || thread.IsDemo {
			result = core.ErrThreadNotFound
			return
		}
		if len(thread.Messages) == 0 {
			return
		}
		message := thread.Messages[len(thread.Messages)-1]
		if message == nil {
			return
		}
		if questionID == message.ID+"-text" {
			prompt, card := pendingTextQuestion(message, thread)
			if prompt == nil {
				return
			}
			if !in.Validate(prompt.Questions, false) {
				result = core.ErrQuestionAnswer
				return
			}
			card.Submitted = true
			d.app.dispatchPromptToThread(nil, thread, agent.FormatQuestionReply(prompt.Questions, in.Answers, d.app.t("chat.questionOther")), nil, nil)
			d.app.markChat()
			d.app.markSidebar()
			result = nil
			return
		}
		messages := thread.Messages[len(thread.Messages)-1:]
		if thread.background != nil {
			messages = thread.Messages
		}
		for _, candidate := range messages {
			for _, card := range thread.pendingQuestionCards(candidate) {
				if questionCardID(candidate, card) != questionID {
					continue
				}
				if !in.Validate(card.Questions, card.Responder != nil || card.ReplyAsMessage) {
					result = core.ErrQuestionAnswer
					return
				}
				if card.ReplyAsMessage {
					if in.Cancel {
						d.app.skipAsyncQuestion(thread, card)
					} else {
						reply := agent.FormatAsyncReply(card.Questions, in.Answers)
						if strings.TrimSpace(reply) == "" {
							result = core.ErrQuestionAnswer
							return
						}
						card.setAnswers(in.Answers, false)
						d.app.sendQuestionReply(nil, thread, card, reply)
					}
					result = nil
					return
				}
				if d.app.resolveLiveQuestion(thread, card, in.Answers, in.Cancel) {
					result = nil
				}
				return
			}
		}
	})
	if err != nil {
		return err
	}
	return result
}

func (d *desktopRemoteAdapter) CancelThread(id string) error {
	var found bool
	if err := d.app.runOnUISync(context.Background(), true, func() {
		th := d.app.threadByID(id)
		if th == nil || th.IsDemo {
			return
		}
		found = true
		_, liveMsg := threadActiveRun(th)
		d.app.stopThreadRun(th, liveMsg)
	}); err != nil {
		return err
	}
	if !found {
		return core.ErrThreadNotFound
	}
	d.app.publishRemoteEvent("thread.finished", map[string]string{"thread_id": id})
	return nil
}

func (d *desktopRemoteAdapter) ResolveApproval(id, decision string) (core.Approval, error) {
	dec := agent.ApprovalAllowOnce
	norm := "approved"
	switch strings.ToLower(strings.TrimSpace(decision)) {
	case "always", "always_allowed", "alwaysallowed":
		dec = agent.ApprovalAllowAlways
		norm = "always_allowed"
	case "deny", "denied":
		dec = agent.ApprovalDeny
		norm = "denied"
	}

	var resolved core.Approval
	var found bool
	if err := d.app.runOnUISync(context.Background(), true, func() {
		for _, th := range d.app.Threads {
			if th == nil || th.IsDemo {
				continue
			}
			for _, m := range th.Messages {
				if m == nil {
					continue
				}
				for _, ap := range m.Approvals {
					if ap == nil {
						continue
					}
					if ap.ID == id || (ap.HookApprovalID != "" && ap.HookApprovalID == id) {
						found = true
						d.app.resolveApproval(th, m, ap, dec)
						d.app.markChat()
						d.app.markSidebar()
						d.app.savePreferences()
						repoName := ""
						if r := d.app.repoByID(th.RepoID); r != nil {
							repoName = r.Name
						}
						resolved = core.Approval{
							ID:                   id,
							ThreadID:             th.ID,
							RepoName:             repoName,
							Branch:               th.Branch,
							WorktreeRelativePath: th.WorktreePath,
							Provider:             string(th.Provider),
							ToolName:             "PreToolUse",
							Command:              strings.TrimPrefix(ap.Headline, "Run "),
							CreatedAt:            time.Now().UTC(),
							Decision:             norm,
						}
						return
					}
				}
			}
		}
	}); err != nil {
		return core.Approval{}, err
	}
	if !found {
		return core.Approval{}, core.ErrApprovalNotFound
	}
	d.app.publishRemoteEvent("approval.resolved", resolved)
	return resolved, nil
}

func (d *desktopRemoteAdapter) CommitAndPush(ctx context.Context, threadID, message string) (string, error) {
	var wtPath, branch string
	var reply *Message
	var found bool
	if err := d.app.runOnUISync(ctx, false, func() {
		th := d.app.threadByID(threadID)
		if th == nil || th.IsDemo {
			return
		}
		found = true
		reply = th.latestReply()
		wtPath = expandHome(th.WorktreePath)
		branch = th.Branch
	}); err != nil {
		return "", err
	}
	if !found {
		return "", core.ErrThreadNotFound
	}
	if dec, hErr := d.app.evaluatePluginHook(ctx, plugin.HookRequest{
		Stage:        plugin.HookPreCommit,
		ThreadID:     threadID,
		WorktreePath: wtPath,
		Branch:       branch,
		Meta:         map[string]any{"commit_message": message, "push": true},
	}); hErr == nil && dec != nil && !dec.Allow {
		return "", fmt.Errorf("blocked by plugin hook: %s", dec.BlockReason)
	}
	out, pushed, err := git.CommitWithPushStatus(ctx, wtPath, branch, message, true)
	if err != nil {
		return "", err
	}
	if pushed {
		_ = d.app.runOnUISync(ctx, true, func() {
			if th := d.app.threadByID(threadID); th != nil {
				d.app.watchCI(th, reply, nil, branch, "")
			}
		})
	}
	_, _ = d.RefreshThreadDiffs(ctx, threadID)
	d.app.publishRemoteEvent("thread.updated", map[string]string{"thread_id": threadID})
	return out, nil
}

func (d *desktopRemoteAdapter) CreatePR(ctx context.Context, threadID, title, body string) (core.PRResult, error) {
	var wtPath, baseBranch string
	var reply *Message
	var found bool
	if err := d.app.runOnUISync(ctx, false, func() {
		th := d.app.threadByID(threadID)
		if th == nil || th.IsDemo {
			return
		}
		found = true
		reply = th.latestReply()
		wtPath = expandHome(th.WorktreePath)
		baseBranch = th.BaseBranch
	}); err != nil {
		return core.PRResult{}, err
	}
	if !found {
		return core.PRResult{}, core.ErrThreadNotFound
	}
	if baseBranch == "" {
		baseBranch = "main"
	}
	if dec, hErr := d.app.evaluatePluginHook(ctx, plugin.HookRequest{
		Stage:        plugin.HookPreCreatePR,
		ThreadID:     threadID,
		WorktreePath: wtPath,
		BaseBranch:   baseBranch,
		Meta:         map[string]any{"pr_title": title, "pr_body": body},
	}); hErr == nil && dec != nil && !dec.Allow {
		return core.PRResult{}, fmt.Errorf("blocked by plugin hook: %s", dec.BlockReason)
	}
	res, err := core.CreatePRViaGH(ctx, wtPath, baseBranch, title, body)
	if err != nil {
		return core.PRResult{}, err
	}
	_ = d.app.runOnUISync(ctx, true, func() {
		if th := d.app.threadByID(threadID); th != nil {
			th.Status = StatusReady
			pr := &PRBadge{Number: res.Number, Title: title, URL: res.URL}
			if reply != nil {
				reply.CreatedPR = pr
			}
			d.app.watchCI(th, reply, pr, "", "")
			d.app.markChat()
			d.app.markSidebar()
			d.app.savePreferences()
		}
	})
	d.app.publishRemoteEvent("thread.updated", map[string]string{"thread_id": threadID})
	return res, nil
}

func collapseRemoteSnippet(raw string) string {
	s := strings.Join(strings.Fields(raw), " ")
	return truncateRunes(s, 72)
}
