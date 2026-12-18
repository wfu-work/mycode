package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"mycode/internal/config"

	"github.com/hashicorp/yamux"
	"github.com/wfu/mycode/sdk/relayclient"
)

const (
	// RelayTunnelPath is the authenticated WebSocket endpoint hosts connect
	// outbound to when registering a reverse tunnel on a MyCode relay server.
	RelayTunnelPath = relayclient.TunnelPath
	// RelayHealthPath reports basic relay liveness and active host count.
	RelayHealthPath = relayclient.HealthPath
	// RelayHostPrefix namespaces mobile HTTP/SSE traffic by target host ID.
	RelayHostPrefix = relayclient.HostPrefix

	RelayHostIDHeader      = relayclient.HostIDHeader
	RelayHostNameHeader    = relayclient.HostNameHeader
	RelayHostOSHeader      = relayclient.HostOSHeader
	RelayHostArchHeader    = relayclient.HostArchHeader
	RelayHostVersionHeader = relayclient.HostVersionHeader
	RelayHostKindHeader    = relayclient.HostKindHeader
	RelayPreviewPortHeader = relayclient.PreviewPortHeader

	defaultRelayKeepAlive = 20 * time.Second
)

// SetRelayHTTPClient configures the HTTP client used for outbound relay pairing
// and metadata calls (e.g. to apply MyCode's custom proxy settings).
func SetRelayHTTPClient(client *http.Client) {
	relayclient.SetHTTPClient(client)
}

// RelayState describes the lifecycle state of a host's outbound relay tunnel.
type RelayState = relayclient.State

const (
	RelayDisconnected RelayState = relayclient.StateDisconnected
	RelayConnecting   RelayState = relayclient.StateConnecting
	RelayConnected    RelayState = relayclient.StateConnected
	RelayReconnecting RelayState = relayclient.StateReconnecting
	RelayAuthError    RelayState = relayclient.StateAuthError
)

// RelayStatus is an immutable snapshot of the outbound relay tunnel state.
type RelayStatus = relayclient.Status

// GenerateRelayHostID creates a high-entropy URL-safe host identifier so relay
// URLs (/h/<hostID>) cannot be enumerated on a public server.
func GenerateRelayHostID() string {
	return relayclient.GenerateHostID()
}

// ValidateRelayHostID reports whether id is safe for use as a single URL path segment.
func ValidateRelayHostID(id string) bool {
	return relayclient.ValidateHostID(id)
}

// NormalizeRelayBaseURL normalizes a user-supplied relay server URL into an
// http(s) base URL without trailing slash. Bare hostnames default to https://.
func NormalizeRelayBaseURL(raw string) (string, error) {
	return relayclient.NormalizeBaseURL(raw)
}

// NormalizeCustomEndpointURL normalizes a user-configured external endpoint
// (e.g. exposed via frp, SSH port forwarding, Cloudflare Tunnel, or Nginx/Caddy)
// into an http(s) base URL without trailing slash. Bare IP/localhost addresses
// default to http://; bare domain names default to https://.
func NormalizeCustomEndpointURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	if !strings.Contains(s, "://") {
		hostOnly := s
		if idx := strings.IndexByte(hostOnly, '/'); idx >= 0 {
			hostOnly = hostOnly[:idx]
		}
		if h, _, err := net.SplitHostPort(hostOnly); err == nil {
			hostOnly = h
		}
		hostOnly = strings.Trim(hostOnly, "[]")
		if strings.EqualFold(hostOnly, "localhost") || net.ParseIP(hostOnly) != nil {
			s = "http://" + s
		} else {
			s = "https://" + s
		}
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", fmt.Errorf("invalid custom URL: %w", err)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		u.Scheme = strings.ToLower(u.Scheme)
	default:
		return "", fmt.Errorf("unsupported URL scheme %q (use http:// or https://)", u.Scheme)
	}
	if strings.TrimSpace(u.Host) == "" {
		return "", errors.New("custom URL missing host")
	}
	u.RawQuery = ""
	u.Fragment = ""
	u.Path = strings.TrimRight(u.Path, "/")
	return strings.TrimRight(u.String(), "/"), nil
}

// RelayPublicHostURL returns the externally reachable base URL for hostID on a
// relay server (e.g. "https://relay.example.com/h/host-abc123").
func RelayPublicHostURL(relayBaseURL, hostID string) string {
	return relayclient.PublicHostURL(relayBaseURL, hostID)
}

// RelayWebSocketURL converts a relay HTTP(S) base URL to its WebSocket tunnel
// registration endpoint (ws:// or wss://.../tunnel/register).
func RelayWebSocketURL(relayBaseURL string) (string, error) {
	return relayclient.WebSocketURL(relayBaseURL)
}

// DefaultRelaySecretPath returns the 0600 local file storing the host's relay
// tunnel secret separately from workspace settings.
func DefaultRelaySecretPath() (string, error) {
	prefsPath, err := config.DefaultPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(prefsPath), "relay-secret"), nil
}

// LoadRelaySecret reads the stored relay secret from path, returning "" if absent.
func LoadRelaySecret(path string) (string, error) {
	return relayclient.LoadSecret(path)
}

// SaveRelaySecret persists secret atomically with 0600 permissions, or removes
// the file when secret is empty.
func SaveRelaySecret(path, secret string) error {
	return relayclient.SaveSecret(path, secret)
}

func newRelayYamuxConfig(keepAlive time.Duration) *yamux.Config {
	cfg := yamux.DefaultConfig()
	if keepAlive <= 0 {
		keepAlive = defaultRelayKeepAlive
	}
	cfg.EnableKeepAlive = true
	cfg.KeepAliveInterval = keepAlive
	cfg.LogOutput = io.Discard
	return cfg
}

// RelayPairResult holds permanent host credentials returned by mycode-server's
// POST /api/relay/v1/pair/exchange endpoint.
type RelayPairResult = relayclient.PairResult

// ExchangeRelayPairingCode exchanges a one-time XXXX-XXXX host pairing code
// created in mycode-server for a permanent per-host mcs_ token and relay host ID.
func ExchangeRelayPairingCode(ctx context.Context, relayBaseURL, pairCode, hostID, hostName, kind, version string) (*RelayPairResult, error) {
	return relayclient.ExchangePairingCode(ctx, relayBaseURL, pairCode, hostID, hostName, kind, version)
}

// ExchangeRelayOAuthCode exchanges a single-use /connect/mycode loopback OAuth code
// for a permanent per-host mcs_ token and relay host ID.
func ExchangeRelayOAuthCode(ctx context.Context, relayBaseURL, oauthCode, hostID, hostName, kind, version string) (*RelayPairResult, error) {
	return relayclient.ExchangeOAuthCode(ctx, relayBaseURL, oauthCode, hostID, hostName, kind, version)
}
