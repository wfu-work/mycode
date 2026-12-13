package remote

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/yamux"
	"golang.org/x/net/websocket"
)

// RelayTunnelConfig configures a MyCode host's outbound reverse tunnel to a
// self-hosted MyCode relay server.
type RelayTunnelConfig struct {
	RelayURL          string
	Secret            string
	HostID            string
	HostName          string
	HostKind          string
	HostVersion       string
	Handler           http.Handler
	KeepAliveInterval time.Duration
	InitialBackoff    time.Duration
	MaxBackoff        time.Duration
	TLSConfig         *tls.Config
	OnStatus          func(RelayStatus)
}

// RelayTunnel maintains a persistent outbound WebSocket+yamux tunnel to a
// RelayServer and serves MyCode's standard HTTP+SSE handler over incoming
// multiplexed streams.
type RelayTunnel struct {
	cfg RelayTunnelConfig

	mu     sync.RWMutex
	status RelayStatus
	cancel context.CancelFunc
	done   chan struct{}
}

// NewRelayTunnel validates cfg and returns an idle RelayTunnel ready to Start.
func NewRelayTunnel(cfg RelayTunnelConfig) (*RelayTunnel, error) {
	baseURL, err := NormalizeRelayBaseURL(cfg.RelayURL)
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
		cfg.HostID = GenerateRelayHostID()
	}
	if !ValidateRelayHostID(cfg.HostID) {
		return nil, fmt.Errorf("invalid relay host id %q", cfg.HostID)
	}
	if cfg.Handler == nil {
		return nil, errors.New("relay tunnel requires an http.Handler")
	}
	if cfg.KeepAliveInterval <= 0 {
		cfg.KeepAliveInterval = defaultRelayKeepAlive
	}
	if cfg.InitialBackoff <= 0 {
		cfg.InitialBackoff = time.Second
	}
	if cfg.MaxBackoff <= 0 {
		cfg.MaxBackoff = 15 * time.Second
	}
	return &RelayTunnel{
		cfg: cfg,
		status: RelayStatus{
			State:     RelayDisconnected,
			HostID:    cfg.HostID,
			PublicURL: RelayPublicHostURL(cfg.RelayURL, cfg.HostID),
		},
	}, nil
}

// PublicURL returns the externally reachable base URL on the relay server.
func (t *RelayTunnel) PublicURL() string {
	return RelayPublicHostURL(t.cfg.RelayURL, t.cfg.HostID)
}

// HostID returns the host identifier registered on the relay server.
func (t *RelayTunnel) HostID() string {
	return t.cfg.HostID
}

// Status returns the current tunnel connection status.
func (t *RelayTunnel) Status() RelayStatus {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.status
}

// Start launches the background connection and auto-reconnect loop.
func (t *RelayTunnel) Start(parent context.Context) {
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
func (t *RelayTunnel) Stop() {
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

func (t *RelayTunnel) setStatus(state RelayState, errMsg string) {
	st := RelayStatus{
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

func (t *RelayTunnel) runLoop(ctx context.Context, done chan struct{}) {
	defer close(done)
	defer t.setStatus(RelayDisconnected, "")

	backoff := t.cfg.InitialBackoff
	firstAttempt := true

	for {
		if ctx.Err() != nil {
			return
		}
		if firstAttempt {
			t.setStatus(RelayConnecting, "")
			firstAttempt = false
		}

		connectedAt := time.Now()
		wasConnected, authFailed, err := t.connectAndServeOnce(ctx)
		if ctx.Err() != nil {
			return
		}
		if authFailed {
			t.setStatus(RelayAuthError, err.Error())
			// Stop hammering the server on invalid credentials; wait until stopped.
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
		t.setStatus(RelayReconnecting, errText)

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

func (t *RelayTunnel) connectAndServeOnce(ctx context.Context) (wasConnected bool, authFailed bool, err error) {
	wsURL, err := RelayWebSocketURL(t.cfg.RelayURL)
	if err != nil {
		return false, false, err
	}
	wsCfg, err := websocket.NewConfig(wsURL, t.cfg.RelayURL)
	if err != nil {
		return false, false, err
	}
	wsCfg.Header.Set("Authorization", "Bearer "+t.cfg.Secret)
	wsCfg.Header.Set(RelayHostIDHeader, t.cfg.HostID)
	if name := strings.TrimSpace(t.cfg.HostName); name != "" {
		wsCfg.Header.Set(RelayHostNameHeader, name)
	}
	wsCfg.Header.Set(RelayHostOSHeader, runtime.GOOS)
	wsCfg.Header.Set(RelayHostArchHeader, runtime.GOARCH)
	if ver := strings.TrimSpace(t.cfg.HostVersion); ver != "" {
		wsCfg.Header.Set(RelayHostVersionHeader, ver)
	}
	if kind := strings.TrimSpace(t.cfg.HostKind); kind != "" {
		wsCfg.Header.Set(RelayHostKindHeader, kind)
	}
	wsCfg.TlsConfig = t.cfg.TLSConfig

	// Dial in a goroutine so context cancellation aborts slow TCP/TLS connects promptly.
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
				return false, true, errors.New("relay rejected secret (401 unauthorized)")
			}
			return false, false, res.err
		}
		ws = res.ws
	}
	ws.PayloadType = websocket.BinaryFrame

	session, err := yamux.Server(ws, newRelayYamuxConfig(t.cfg.KeepAliveInterval))
	if err != nil {
		_ = ws.Close()
		return false, false, err
	}
	// Verify bidirectional binary frames pass through any reverse proxy before
	// reporting RelayConnected to the UI or CLI.
	if _, err := session.Ping(); err != nil {
		_ = session.Close()
		_ = ws.Close()
		return false, false, err
	}

	srv := &http.Server{
		Handler:           t.cfg.Handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	// Ensure context cancellation tears down both the HTTP server and yamux listener.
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

	t.setStatus(RelayConnected, "")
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

// probeUnauthorized distinguishes HTTP 401/403 secret rejection from generic
// WebSocket upgrade failures (e.g. proxy 502) because x/net/websocket collapses
// non-101 responses into ErrBadStatus.
func (t *RelayTunnel) probeUnauthorized(ctx context.Context) bool {
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, t.cfg.RelayURL+RelayTunnelPath, nil)
	if err != nil {
		return false
	}
	req.Header.Set("Authorization", "Bearer "+t.cfg.Secret)
	req.Header.Set(RelayHostIDHeader, t.cfg.HostID)
	client := &http.Client{
		Transport: &http.Transport{TLSClientConfig: t.cfg.TLSConfig},
		Timeout:   5 * time.Second,
	}
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden
}
