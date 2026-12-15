// Package relayclient implements the shared zero-CGO outbound WebSocket+yamux
// reverse tunnel client, safe X-MyCode-Preview-Port loopback proxy, and
// mycode-server onboarding (device pairing code & /connect/mycode loopback OAuth)
// shared by mycode-serve and the mycode-mobile-sync plugin.
package relayclient

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/yamux"
	"golang.org/x/net/websocket"
)

const (
	TunnelPath = "/tunnel/register"
	HealthPath = "/health"
	HostPrefix = "/h/"

	HostIDHeader      = "X-MyCode-Host-ID"
	HostNameHeader    = "X-MyCode-Host-Name"
	HostOSHeader      = "X-MyCode-Host-OS"
	HostArchHeader    = "X-MyCode-Host-Arch"
	HostVersionHeader = "X-MyCode-Host-Version"
	HostKindHeader    = "X-MyCode-Host-Kind"

	defaultKeepAlive = 20 * time.Second
)

// State describes the lifecycle state of an outbound relay tunnel.
type State string

const (
	StateDisconnected State = "disconnected"
	StateConnecting   State = "connecting"
	StateConnected    State = "connected"
	StateReconnecting State = "reconnecting"
	StateAuthError    State = "auth_error"
)

// Status is an immutable snapshot of the outbound relay tunnel state.
type Status struct {
	State     State  `json:"state"`
	HostID    string `json:"host_id,omitempty"`
	PublicURL string `json:"public_url,omitempty"`
	Err       string `json:"error,omitempty"`
}

// Config configures an outbound reverse tunnel to a MyCode relay server.
type Config struct {
	RelayURL             string
	Secret               string
	HostID               string
	HostName             string
	HostKind             string
	HostVersion          string
	Handler              http.Handler
	ExcludedPreviewPorts []int
	DisablePreviewProxy  bool
	KeepAliveInterval    time.Duration
	InitialBackoff       time.Duration
	MaxBackoff           time.Duration
	TLSConfig            *tls.Config
	OnStatus             func(Status)
}

// Tunnel maintains a persistent outbound WebSocket+yamux reverse tunnel and
// serves HTTP/SSE/WebSocket traffic over multiplexed streams.
type Tunnel struct {
	cfg Config

	mu     sync.RWMutex
	status Status
	cancel context.CancelFunc
	done   chan struct{}
}

// NewTunnel validates cfg and returns an idle Tunnel ready to Start.
func NewTunnel(cfg Config) (*Tunnel, error) {
	baseURL, err := NormalizeBaseURL(cfg.RelayURL)
	if err != nil {
		return nil, err
	}
	cfg.RelayURL = baseURL
	cfg.Secret = strings.TrimSpace(cfg.Secret)
	if cfg.Secret == "" {
		return nil, errors.New("relay secret is required")
	}
	cfg.HostID = strings.TrimSpace(cfg.HostID)
	if cfg.HostID == "" {
		cfg.HostID = GenerateHostID()
	}
	if !ValidateHostID(cfg.HostID) {
		return nil, fmt.Errorf("invalid relay host id %q", cfg.HostID)
	}
	if cfg.Handler == nil {
		return nil, errors.New("relay tunnel requires an http.Handler")
	}
	if cfg.KeepAliveInterval <= 0 {
		cfg.KeepAliveInterval = defaultKeepAlive
	}
	if cfg.InitialBackoff <= 0 {
		cfg.InitialBackoff = time.Second
	}
	if cfg.MaxBackoff <= 0 {
		cfg.MaxBackoff = 15 * time.Second
	}
	return &Tunnel{
		cfg: cfg,
		status: Status{
			State:     StateDisconnected,
			HostID:    cfg.HostID,
			PublicURL: PublicHostURL(cfg.RelayURL, cfg.HostID),
		},
	}, nil
}

// PublicURL returns the externally reachable base URL on the relay server.
func (t *Tunnel) PublicURL() string {
	return PublicHostURL(t.cfg.RelayURL, t.cfg.HostID)
}

// HostID returns the host identifier registered on the relay server.
func (t *Tunnel) HostID() string {
	return t.cfg.HostID
}

// Status returns the current tunnel connection status.
func (t *Tunnel) Status() Status {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.status
}

// Start launches the background connection and auto-reconnect loop.
func (t *Tunnel) Start(parent context.Context) {
	t.mu.Lock()
	if t.cancel != nil {
		t.mu.Unlock()
		return
	}
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	t.cancel = cancel
	t.done = done
	t.mu.Unlock()

	go t.runLoop(ctx, done)
}

// Stop tears down the active tunnel and waits for the reconnect loop to exit.
func (t *Tunnel) Stop() {
	t.mu.Lock()
	cancel := t.cancel
	done := t.done
	t.cancel = nil
	t.done = nil
	t.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

func (t *Tunnel) setStatus(state State, errMsg string) {
	st := Status{
		State:     state,
		HostID:    t.cfg.HostID,
		PublicURL: t.PublicURL(),
		Err:       strings.TrimSpace(errMsg),
	}
	t.mu.Lock()
	changed := t.status != st
	t.status = st
	cb := t.cfg.OnStatus
	t.mu.Unlock()
	if changed && cb != nil {
		cb(st)
	}
}

func (t *Tunnel) runLoop(ctx context.Context, done chan struct{}) {
	defer close(done)
	defer t.setStatus(StateDisconnected, "")

	backoff := t.cfg.InitialBackoff
	firstAttempt := true

	for {
		if ctx.Err() != nil {
			return
		}
		if firstAttempt {
			t.setStatus(StateConnecting, "")
			firstAttempt = false
		}

		connectedAt := time.Now()
		wasConnected, authFailed, err := t.connectAndServeOnce(ctx)
		if ctx.Err() != nil {
			return
		}
		if authFailed {
			t.setStatus(StateAuthError, err.Error())
			<-ctx.Done()
			return
		}
		if wasConnected && time.Since(connectedAt) > 10*time.Second {
			backoff = t.cfg.InitialBackoff
		}

		errText := ""
		if err != nil {
			errText = err.Error()
		}
		t.setStatus(StateReconnecting, errText)

		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		backoff *= 2
		if backoff > t.cfg.MaxBackoff {
			backoff = t.cfg.MaxBackoff
		}
	}
}

func (t *Tunnel) connectAndServeOnce(ctx context.Context) (wasConnected bool, authFailed bool, err error) {
	wsURL, err := WebSocketURL(t.cfg.RelayURL)
	if err != nil {
		return false, false, err
	}
	wsCfg, err := websocket.NewConfig(wsURL, t.cfg.RelayURL)
	if err != nil {
		return false, false, err
	}
	wsCfg.Header.Set("Authorization", "Bearer "+t.cfg.Secret)
	wsCfg.Header.Set(HostIDHeader, t.cfg.HostID)
	if name := strings.TrimSpace(t.cfg.HostName); name != "" {
		wsCfg.Header.Set(HostNameHeader, name)
	}
	wsCfg.Header.Set(HostOSHeader, runtime.GOOS)
	wsCfg.Header.Set(HostArchHeader, runtime.GOARCH)
	if ver := strings.TrimSpace(t.cfg.HostVersion); ver != "" {
		wsCfg.Header.Set(HostVersionHeader, ver)
	}
	if kind := strings.TrimSpace(t.cfg.HostKind); kind != "" {
		wsCfg.Header.Set(HostKindHeader, kind)
	}
	wsCfg.TlsConfig = t.cfg.TLSConfig

	type dialRes struct {
		ws  *websocket.Conn
		err error
	}
	dialCh := make(chan dialRes, 1)
	go func() {
		ws, dErr := websocket.DialConfig(wsCfg)
		dialCh <- dialRes{ws: ws, err: dErr}
	}()

	var ws *websocket.Conn
	select {
	case <-ctx.Done():
		go func() {
			if res := <-dialCh; res.ws != nil {
				_ = res.ws.Close()
			}
		}()
		return false, false, ctx.Err()
	case res := <-dialCh:
		if res.err != nil {
			var dialErr *websocket.DialError
			isBadStatus := errors.Is(res.err, websocket.ErrBadStatus) ||
				(errors.As(res.err, &dialErr) && errors.Is(dialErr.Err, websocket.ErrBadStatus))
			if isBadStatus && t.probeUnauthorized(ctx) {
				return false, true, errors.New("relay rejected secret (401/403 unauthorized)")
			}
			return false, false, res.err
		}
		ws = res.ws
	}
	ws.PayloadType = websocket.BinaryFrame

	session, err := yamux.Server(ws, newYamuxConfig(t.cfg.KeepAliveInterval))
	if err != nil {
		_ = ws.Close()
		return false, false, err
	}
	if _, err := session.Ping(); err != nil {
		_ = session.Close()
		_ = ws.Close()
		return false, false, err
	}

	handler := t.cfg.Handler
	if !t.cfg.DisablePreviewProxy {
		handler = NewRelayPreviewHandler(handler, t.cfg.ExcludedPreviewPorts)
	}

	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	stopWatch := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = session.Close()
			_ = ws.Close()
			shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = srv.Shutdown(shutCtx)
			cancel()
		case <-stopWatch:
		}
	}()

	t.setStatus(StateConnected, "")
	serveErr := srv.Serve(session)
	close(stopWatch)
	_ = session.Close()
	_ = ws.Close()
	if ctx.Err() != nil {
		return true, false, ctx.Err()
	}
	if errors.Is(serveErr, http.ErrServerClosed) {
		serveErr = nil
	}
	return true, false, serveErr
}

func (t *Tunnel) probeUnauthorized(ctx context.Context) bool {
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, t.cfg.RelayURL+TunnelPath, nil)
	if err != nil {
		return false
	}
	req.Header.Set("Authorization", "Bearer "+t.cfg.Secret)
	req.Header.Set(HostIDHeader, t.cfg.HostID)
	hc := &http.Client{
		Transport: &http.Transport{TLSClientConfig: t.cfg.TLSConfig},
		Timeout:   5 * time.Second,
	}
	defer hc.CloseIdleConnections()
	resp, err := hc.Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden
}

func newYamuxConfig(keepAlive time.Duration) *yamux.Config {
	cfg := yamux.DefaultConfig()
	if keepAlive <= 0 {
		keepAlive = defaultKeepAlive
	}
	cfg.EnableKeepAlive = true
	cfg.KeepAliveInterval = keepAlive
	cfg.LogOutput = io.Discard
	return cfg
}

// GenerateHostID creates a high-entropy URL-safe host identifier.
func GenerateHostID() string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("host-%d", time.Now().UnixNano())
	}
	return "host-" + hex.EncodeToString(buf)
}

// ValidateHostID reports whether id is safe for use as a single URL path segment.
func ValidateHostID(id string) bool {
	if len(id) < 3 || len(id) > 64 {
		return false
	}
	for i, r := range id {
		isAlnum := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		isSym := r == '-' || r == '_' || r == '.'
		if i == 0 && !isAlnum {
			return false
		}
		if !isAlnum && !isSym {
			return false
		}
	}
	return !strings.Contains(id, "..")
}

// NormalizeBaseURL normalizes a user-supplied relay server URL into an http(s)
// base URL without trailing slash. Bare hostnames default to https://.
func NormalizeBaseURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("relay URL is required")
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", fmt.Errorf("invalid relay URL: %w", err)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		u.Scheme = strings.ToLower(u.Scheme)
	case "ws":
		u.Scheme = "http"
	case "wss":
		u.Scheme = "https"
	default:
		return "", fmt.Errorf("unsupported relay scheme %q", u.Scheme)
	}
	if strings.TrimSpace(u.Host) == "" {
		return "", errors.New("relay URL missing host")
	}
	u.RawQuery = ""
	u.Fragment = ""
	u.Path = strings.TrimRight(u.Path, "/")
	return strings.TrimRight(u.String(), "/"), nil
}

// PublicHostURL returns the externally reachable base URL for hostID on a relay server.
func PublicHostURL(relayBaseURL, hostID string) string {
	base, err := NormalizeBaseURL(relayBaseURL)
	if err != nil || !ValidateHostID(hostID) {
		return ""
	}
	return base + HostPrefix + hostID
}

// WebSocketURL converts a relay HTTP(S) base URL to its WebSocket tunnel endpoint.
func WebSocketURL(relayBaseURL string) (string, error) {
	base, err := NormalizeBaseURL(relayBaseURL)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	if u.Scheme == "https" {
		u.Scheme = "wss"
	} else {
		u.Scheme = "ws"
	}
	u.Path = strings.TrimRight(u.Path, "/") + TunnelPath
	return u.String(), nil
}

// LoadSecret reads the stored relay secret from path, returning "" if absent.
func LoadSecret(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	return strings.TrimSpace(string(raw)), nil
}

// SaveSecret persists secret atomically with 0600 permissions, or removes the
// file when secret is empty.
func SaveSecret(path, secret string) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	secret = strings.TrimSpace(secret)
	if secret == "" {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(secret+"\n"), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
