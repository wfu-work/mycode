package relayclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"time"
)

var (
	httpClientMu sync.RWMutex
	httpClient   = &http.Client{Timeout: 12 * time.Second}
)

// SetHTTPClient overrides the HTTP client used for relay onboarding calls.
func SetHTTPClient(c *http.Client) {
	httpClientMu.Lock()
	if c == nil {
		httpClient = &http.Client{Timeout: 12 * time.Second}
	} else {
		httpClient = c
	}
	httpClientMu.Unlock()
}

func currentHTTPClient() *http.Client {
	httpClientMu.RLock()
	c := httpClient
	httpClientMu.RUnlock()
	return c
}

// PairResult holds permanent host credentials returned by mycode-server's
// /api/relay/v1/pair/exchange or /api/relay/v1/oauth/exchange endpoints.
type PairResult struct {
	HostGUID    string `json:"host_guid"`
	RelayHostID string `json:"relay_host_id"`
	HostName    string `json:"host_name"`
	HostToken   string `json:"host_token"`
	RelayURL    string `json:"relay_url"`
	PublicURL   string `json:"public_url"`
}

// ExchangePairingCode exchanges a one-time XXXX-XXXX device pairing code
// created in mycode-server for a permanent per-host mcs_ token and relay host ID.
func ExchangePairingCode(ctx context.Context, relayBaseURL, pairCode, hostID, hostName, kind, version string) (*PairResult, error) {
	return exchangeOnboardingCode(ctx, relayBaseURL, "/api/relay/v1/pair/exchange", pairCode, hostID, hostName, kind, version)
}

// ExchangeOAuthCode exchanges a single-use /connect/mycode loopback OAuth code
// for a permanent per-host mcs_ token and relay host ID.
func ExchangeOAuthCode(ctx context.Context, relayBaseURL, oauthCode, hostID, hostName, kind, version string) (*PairResult, error) {
	return exchangeOnboardingCode(ctx, relayBaseURL, "/api/relay/v1/oauth/exchange", oauthCode, hostID, hostName, kind, version)
}

func exchangeOnboardingCode(ctx context.Context, relayBaseURL, endpointPath, code, hostID, hostName, kind, version string) (*PairResult, error) {
	base, err := NormalizeBaseURL(relayBaseURL)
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
	resp, err := currentHTTPClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	var env struct {
		OK    bool        `json:"ok"`
		Data  *PairResult `json:"data"`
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
