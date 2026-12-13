package remote

import (
	"context"
	"crypto/subtle"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/hashicorp/yamux"
	"golang.org/x/net/websocket"
)

// RelayServerOptions configures a stateless MyCode reverse-tunnel relay server.
type RelayServerOptions struct {
	// Secret authenticates outbound host registrations on /tunnel/register.
	Secret string
	// PublicURL is optional metadata printed on startup.
	PublicURL string
	// Version is reported on GET /health.
	Version string
	// KeepAliveInterval configures yamux keepalive pings over the tunnel.
	KeepAliveInterval time.Duration
}

type relayHostEntry struct {
	hostID      string
	hostName    string
	session     *yamux.Session
	proxy       *httputil.ReverseProxy
	connectedAt time.Time
}

// RelayServer accepts outbound WebSocket+yamux tunnels from MyCode desktop or
// `mycode-serve` hosts and reverse-proxies mobile HTTP/SSE traffic under
// `/h/<hostID>/...` without storing repositories, messages, or device tokens.
type RelayServer struct {
	secret    string
	publicURL string
	version   string
	keepAlive time.Duration

	mu      sync.RWMutex
	hosts   map[string]*relayHostEntry
	handler http.Handler
}

// NewRelayServer constructs a RelayServer HTTP handler.
func NewRelayServer(opts RelayServerOptions) *RelayServer {
	ver := strings.TrimSpace(opts.Version)
	if ver == "" {
		ver = "dev"
	}
	keepAlive := opts.KeepAliveInterval
	if keepAlive <= 0 {
		keepAlive = defaultRelayKeepAlive
	}
	s := &RelayServer{
		secret:    strings.TrimSpace(opts.Secret),
		publicURL: strings.TrimRight(strings.TrimSpace(opts.PublicURL), "/"),
		version:   ver,
		keepAlive: keepAlive,
		hosts:     make(map[string]*relayHostEntry),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET "+RelayHealthPath, s.handleHealth)
	mux.HandleFunc(RelayTunnelPath, s.handleTunnelRegister)
	mux.HandleFunc(RelayHostPrefix, s.handleHostProxy)
	s.handler = mux
	return s
}

func (s *RelayServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

// ConnectedHostCount returns the number of currently active host tunnels.
func (s *RelayServer) ConnectedHostCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	count := 0
	for _, entry := range s.hosts {
		if entry != nil && entry.session != nil && !entry.session.IsClosed() {
			count++
		}
	}
	return count
}

// Close closes all active host tunnel sessions.
func (s *RelayServer) Close() {
	s.mu.Lock()
	entries := make([]*relayHostEntry, 0, len(s.hosts))
	for id, entry := range s.hosts {
		entries = append(entries, entry)
		delete(s.hosts, id)
	}
	s.mu.Unlock()
	for _, entry := range entries {
		if entry != nil && entry.session != nil {
			_ = entry.session.Close()
		}
	}
}

func (s *RelayServer) checkSecret(r *http.Request) bool {
	if s.secret == "" {
		return false
	}
	tok := extractBearerToken(r)
	if len(tok) == 0 || len(tok) != len(s.secret) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(tok), []byte(s.secret)) == 1
}

func (s *RelayServer) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"role":            "relay",
		"version":         s.version,
		"connected_hosts": s.ConnectedHostCount(),
		"time":            time.Now().UTC(),
	})
}

func (s *RelayServer) handleTunnelRegister(w http.ResponseWriter, r *http.Request) {
	if !s.checkSecret(r) {
		writeJSONError(w, http.StatusUnauthorized, "invalid relay secret")
		return
	}
	hostID := strings.TrimSpace(r.Header.Get(RelayHostIDHeader))
	if !ValidateRelayHostID(hostID) {
		writeJSONError(w, http.StatusBadRequest, "invalid or missing "+RelayHostIDHeader)
		return
	}
	hostName := strings.TrimSpace(r.Header.Get(RelayHostNameHeader))
	if !strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "websocket") {
		w.Header().Set("Upgrade", "websocket")
		writeJSONError(w, http.StatusUpgradeRequired, "websocket upgrade required")
		return
	}

	wsSrv := websocket.Server{
		// Non-browser Go tunnel clients do not send a browser Origin header.
		Handshake: func(*websocket.Config, *http.Request) error { return nil },
		Handler: func(ws *websocket.Conn) {
			// yamux frames are arbitrary binary bytes; BinaryFrame prevents
			// reverse proxies (Nginx/Cloudflare) from rejecting non-UTF8 text frames.
			ws.PayloadType = websocket.BinaryFrame
			defer ws.Close()

			session, err := yamux.Client(ws, newRelayYamuxConfig(s.keepAlive))
			if err != nil {
				return
			}
			entry := &relayHostEntry{
				hostID:      hostID,
				hostName:    hostName,
				session:     session,
				proxy:       newRelayHostReverseProxy(hostID, session),
				connectedAt: time.Now().UTC(),
			}

			s.mu.Lock()
			prev := s.hosts[hostID]
			s.hosts[hostID] = entry
			s.mu.Unlock()
			if prev != nil && prev.session != nil {
				_ = prev.session.Close()
			}

			<-session.CloseChan()

			s.mu.Lock()
			// Only remove if a newer reconnect hasn't already replaced this entry.
			if s.hosts[hostID] == entry {
				delete(s.hosts, hostID)
			}
			s.mu.Unlock()
			_ = session.Close()
		},
	}
	wsSrv.ServeHTTP(w, r)
}

func newRelayHostReverseProxy(hostID string, session *yamux.Session) *httputil.ReverseProxy {
	prefix := RelayHostPrefix + hostID
	transport := &http.Transport{
		DialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
			return session.Open()
		},
		// Preserve upstream SSE/content encoding and avoid buffering or re-compressing streams.
		DisableCompression:    true,
		ForceAttemptHTTP2:     false,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   32,
		IdleConnTimeout:       60 * time.Second,
		ResponseHeaderTimeout: 0,
	}
	return &httputil.ReverseProxy{
		Transport: transport,
		// Immediate flush is critical so SSE frames from /api/v1/events reach
		// mobile clients without waiting for buffer fill.
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			rest := strings.TrimPrefix(pr.In.URL.Path, prefix)
			if rest == "" {
				rest = "/"
			}
			pr.Out.URL.Scheme = "http"
			pr.Out.URL.Host = hostID + ".mycode.local"
			pr.Out.URL.Path = rest
			if pr.In.URL.RawPath != "" {
				rawRest := strings.TrimPrefix(pr.In.URL.RawPath, prefix)
				if rawRest == "" {
					rawRest = "/"
				}
				pr.Out.URL.RawPath = rawRest
			}
			pr.Out.Host = pr.In.Host
			pr.SetXForwarded()
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, _ error) {
			if r.Context().Err() != nil {
				return
			}
			writeJSONError(w, http.StatusServiceUnavailable, "host offline")
		},
	}
}

func (s *RelayServer) handleHostProxy(w http.ResponseWriter, r *http.Request) {
	trimmed := strings.TrimPrefix(r.URL.Path, RelayHostPrefix)
	hostID, rest, hasSlash := strings.Cut(trimmed, "/")
	if !ValidateRelayHostID(hostID) || (!hasSlash && trimmed != hostID) {
		writeJSONError(w, http.StatusNotFound, "unknown host")
		return
	}
	if !hasSlash || rest == "" {
		r.URL.Path = RelayHostPrefix + hostID + "/"
	}

	s.mu.RLock()
	entry := s.hosts[hostID]
	s.mu.RUnlock()
	if entry == nil || entry.session == nil || entry.session.IsClosed() {
		writeJSONError(w, http.StatusServiceUnavailable, "host offline")
		return
	}
	entry.proxy.ServeHTTP(w, r)
}

// RunRelayCLI runs the standalone `mycode-serve relay` / `mycode relay` reverse-tunnel server.
func RunRelayCLI(args []string, version string) error {
	fs := flag.NewFlagSet("relay", flag.ContinueOnError)
	addr := fs.String("addr", "0.0.0.0:8421", "Listen address for the relay server")
	publicURL := fs.String("public-url", os.Getenv("MYCODE_RELAY_PUBLIC_URL"), "External HTTPS URL advertised to hosts (e.g. https://mycode.example.com)")
	secret := fs.String("secret", os.Getenv("MYCODE_RELAY_SECRET"), "Shared secret authenticating MyCode hosts (auto-generated if empty)")
	tlsCert := fs.String("tls-cert", os.Getenv("MYCODE_RELAY_TLS_CERT"), "Optional TLS certificate path (leave empty behind Caddy/Nginx)")
	tlsKey := fs.String("tls-key", os.Getenv("MYCODE_RELAY_TLS_KEY"), "Optional TLS private key path")

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}

	sec := strings.TrimSpace(*secret)
	generated := false
	if sec == "" {
		sec = "mycode_relay_" + randomTokenHex(16)
		generated = true
	}

	relay := NewRelayServer(RelayServerOptions{
		Secret:    sec,
		PublicURL: *publicURL,
		Version:   version,
	})
	defer relay.Close()

	srv := &http.Server{
		Addr:              *addr,
		Handler:           relay,
		ReadHeaderTimeout: 10 * time.Second,
		// WriteTimeout must remain 0 so long-lived WebSocket tunnels and SSE
		// event streams are never terminated by the HTTP server.
	}

	scheme := "http"
	if strings.TrimSpace(*tlsCert) != "" && strings.TrimSpace(*tlsKey) != "" {
		scheme = "https"
	}
	fmt.Printf("MyCode relay server (%s) listening on %s://%s\n", version, scheme, *addr)
	if pu := strings.TrimRight(strings.TrimSpace(*publicURL), "/"); pu != "" {
		fmt.Printf("Public URL: %s\n", pu)
	}
	if generated {
		fmt.Printf("Generated relay secret (pass via --secret or MYCODE_RELAY_SECRET to persist):\n  %s\n", sec)
	} else {
		fmt.Printf("Relay secret: configured\n")
	}
	fmt.Printf("\nConnect a MyCode host with:\n")
	adv := strings.TrimRight(strings.TrimSpace(*publicURL), "/")
	if adv == "" {
		adv = fmt.Sprintf("%s://%s", scheme, *addr)
	}
	fmt.Printf("  mycode-serve --relay %s --relay-secret <SECRET>\n\n", adv)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		var err error
		if scheme == "https" {
			err = srv.ListenAndServeTLS(*tlsCert, *tlsKey)
		} else {
			err = srv.ListenAndServe()
		}
		if err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case <-ctx.Done():
		relay.Close()
		shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
		return nil
	case err := <-errCh:
		return err
	}
}
