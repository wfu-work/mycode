package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"mycode/internal/config"

	"github.com/hashicorp/yamux"
)

const (
	// RelayTunnelPath is the authenticated WebSocket endpoint hosts connect
	// outbound to when registering a reverse tunnel on a MyCode relay server.
	RelayTunnelPath = "/tunnel/register"
	// RelayHealthPath reports basic relay liveness and active host count.
	RelayHealthPath = "/health"
	// RelayHostPrefix namespaces mobile HTTP/SSE traffic by target host ID.
	RelayHostPrefix = "/h/"

	RelayHostIDHeader      = "X-MyCode-Host-ID"
	RelayHostNameHeader    = "X-MyCode-Host-Name"
	RelayHostOSHeader      = "X-MyCode-Host-OS"
	RelayHostArchHeader    = "X-MyCode-Host-Arch"
	RelayHostVersionHeader = "X-MyCode-Host-Version"
	RelayHostKindHeader    = "X-MyCode-Host-Kind"

	defaultRelayKeepAlive = 20 * time.Second
)

var (
	relayHTTPMu     sync.RWMutex
	relayHTTPClient = &http.Client{Timeout: 10 * time.Second}
)

// SetRelayHTTPClient configures the HTTP client used for outbound relay pairing
// and metadata calls (e.g. to apply MyCode's custom proxy settings).
func SetRelayHTTPClient(client *http.Client) {
	relayHTTPMu.Lock()
	if client == nil {
		relayHTTPClient = &http.Client{Timeout: 10 * time.Second}
	} else {
		relayHTTPClient = client
	}
	relayHTTPMu.Unlock()
}

func currentRelayHTTPClient() *http.Client {
	relayHTTPMu.RLock()
	c := relayHTTPClient
	relayHTTPMu.RUnlock()
	return c
}

// RelayState describes the lifecycle state of a host's outbound relay tunnel.
type RelayState string

const (
	RelayDisconnected RelayState = "disconnected"
	RelayConnecting   RelayState = "connecting"
	RelayConnected    RelayState = "connected"
	RelayReconnecting RelayState = "reconnecting"
	RelayAuthError    RelayState = "auth_error"
)

// RelayStatus is an immutable snapshot of the outbound relay tunnel state.
type RelayStatus struct {
	State     RelayState `json:"state"`
	HostID    string     `json:"host_id,omitempty"`
	PublicURL string     `json:"public_url,omitempty"`
	Err       string     `json:"error,omitempty"`
}

// GenerateRelayHostID creates a high-entropy URL-safe host identifier so relay
// URLs (/h/<hostID>) cannot be enumerated on a public server.
func GenerateRelayHostID() string {
	return "host-" + randomTokenHex(8)
}

// ValidateRelayHostID reports whether id is safe for use as a single URL path segment.
func ValidateRelayHostID(id string) bool {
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

// NormalizeRelayBaseURL normalizes a user-supplied relay server URL into an
// http(s) base URL without trailing slash. Bare hostnames default to https://.
func NormalizeRelayBaseURL(raw string) (string, error) {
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
	base, err := NormalizeRelayBaseURL(relayBaseURL)
	if err != nil || !ValidateRelayHostID(hostID) {
		return ""
	}
	return base + RelayHostPrefix + hostID
}

// RelayWebSocketURL converts a relay HTTP(S) base URL to its WebSocket tunnel
// registration endpoint (ws:// or wss://.../tunnel/register).
func RelayWebSocketURL(relayBaseURL string) (string, error) {
	base, err := NormalizeRelayBaseURL(relayBaseURL)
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
	u.Path = strings.TrimRight(u.Path, "/") + RelayTunnelPath
	return u.String(), nil
}

// DefaultRelaySecretPath returns the 0600 local file storing the host's relay
// tunnel secret separately from preferences.json.
func DefaultRelaySecretPath() (string, error) {
	prefsPath, err := config.DefaultPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(prefsPath), "relay-secret"), nil
}

// LoadRelaySecret reads the stored relay secret from path, returning "" if absent.
func LoadRelaySecret(path string) (string, error) {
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

// SaveRelaySecret persists secret atomically with 0600 permissions, or removes
// the file when secret is empty.
func SaveRelaySecret(path, secret string) error {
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

func newRelayYamuxConfig(keepAlive time.Duration) *yamux.Config {
	cfg := yamux.DefaultConfig()
	if keepAlive <= 0 {
		keepAlive = defaultRelayKeepAlive
	}
	cfg.EnableKeepAlive = true
	cfg.KeepAliveInterval = keepAlive
	// Suppress yamux stderr noise on expected network drops; callers surface
	// structured RelayStatus errors instead.
	cfg.LogOutput = io.Discard
	return cfg
}

// RelayPairResult holds permanent host credentials returned by mycode-server's
// POST /api/relay/v1/pair/exchange endpoint.
type RelayPairResult struct {
	HostGUID    string `json:"host_guid"`
	RelayHostID string `json:"relay_host_id"`
	HostName    string `json:"host_name"`
	HostToken   string `json:"host_token"`
	RelayURL    string `json:"relay_url"`
	PublicURL   string `json:"public_url"`
}

// ExchangeRelayPairingCode exchanges a one-time XXXX-XXXX host pairing code
// created in mycode-server for a permanent per-host mcs_ token and relay host ID.
func ExchangeRelayPairingCode(ctx context.Context, relayBaseURL, pairCode, hostID, hostName, kind, version string) (*RelayPairResult, error) {
	return exchangeRelayOnboardingCode(ctx, relayBaseURL, "/api/relay/v1/pair/exchange", pairCode, hostID, hostName, kind, version)
}

// ExchangeRelayOAuthCode exchanges a single-use /connect/mycode loopback OAuth code
// for a permanent per-host mcs_ token and relay host ID.
func ExchangeRelayOAuthCode(ctx context.Context, relayBaseURL, oauthCode, hostID, hostName, kind, version string) (*RelayPairResult, error) {
	return exchangeRelayOnboardingCode(ctx, relayBaseURL, "/api/relay/v1/oauth/exchange", oauthCode, hostID, hostName, kind, version)
}

func exchangeRelayOnboardingCode(ctx context.Context, relayBaseURL, endpointPath, code, hostID, hostName, kind, version string) (*RelayPairResult, error) {
	base, err := NormalizeRelayBaseURL(relayBaseURL)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(map[string]any{
		"code":          strings.TrimSpace(code),
		"relay_host_id": strings.TrimSpace(hostID),
		"host_name":     strings.TrimSpace(hostName),
		"kind":          strings.TrimSpace(kind),
		"os":            runtime.GOOS,
		"arch":          runtime.GOARCH,
		"version":       strings.TrimSpace(version),
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+endpointPath, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := currentRelayHTTPClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	var env struct {
		OK    bool             `json:"ok"`
		Data  *RelayPairResult `json:"data"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("decode relay response (HTTP %d): %w", resp.StatusCode, err)
	}
	if !env.OK || env.Data == nil || env.Data.HostToken == "" {
		msg := fmt.Sprintf("HTTP %d", resp.StatusCode)
		if env.Error != nil && env.Error.Message != "" {
			msg = env.Error.Message
		}
		return nil, fmt.Errorf("relay onboarding failed: %s", msg)
	}
	return env.Data, nil
}
