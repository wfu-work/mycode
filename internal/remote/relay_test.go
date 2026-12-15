package remote

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mycode/internal/core"
)

func TestRelayURLAndHostIDHelpers(t *testing.T) {
	u, err := NormalizeRelayBaseURL("relay.example.com/")
	if err != nil || u != "https://relay.example.com" {
		t.Fatalf("NormalizeRelayBaseURL bare host = %q, %v", u, err)
	}
	u, err = NormalizeRelayBaseURL("http://127.0.0.1:8421/mycode/")
	if err != nil || u != "http://127.0.0.1:8421/mycode" {
		t.Fatalf("NormalizeRelayBaseURL with path = %q, %v", u, err)
	}
	ws, err := RelayWebSocketURL("https://relay.example.com/mycode")
	if err != nil || ws != "wss://relay.example.com/mycode/tunnel/register" {
		t.Fatalf("RelayWebSocketURL = %q, %v", ws, err)
	}
	pub := RelayPublicHostURL("https://relay.example.com", "host-abc123")
	if pub != "https://relay.example.com/h/host-abc123" {
		t.Fatalf("RelayPublicHostURL = %q", pub)
	}

	if !ValidateRelayHostID(GenerateRelayHostID()) {
		t.Fatalf("generated host id should be valid")
	}
	for _, bad := range []string{"", "ab", "../etc", "a/b", "-lead", "host..1"} {
		if ValidateRelayHostID(bad) {
			t.Fatalf("expected %q to be invalid host id", bad)
		}
	}

	secretPath := filepath.Join(t.TempDir(), "relay-secret")
	if err := SaveRelaySecret(secretPath, "top-secret-token"); err != nil {
		t.Fatalf("SaveRelaySecret: %v", err)
	}
	got, err := LoadRelaySecret(secretPath)
	if err != nil || got != "top-secret-token" {
		t.Fatalf("LoadRelaySecret = %q, %v", got, err)
	}
	if err := SaveRelaySecret(secretPath, ""); err != nil {
		t.Fatalf("clear relay secret: %v", err)
	}
	got, err = LoadRelaySecret(secretPath)
	if err != nil || got != "" {
		t.Fatalf("LoadRelaySecret after clear = %q, %v", got, err)
	}

	customCases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"", "", true},
		{"198.51.100.10:18420", "http://198.51.100.10:18420", true},
		{"localhost:18420/", "http://localhost:18420", true},
		{"mycode.example.com/", "https://mycode.example.com", true},
		{"https://mycode.example.com/proxy/", "https://mycode.example.com/proxy", true},
		{"http://198.51.100.10:8420", "http://198.51.100.10:8420", true},
		{"ftp://mycode.example.com", "", false},
	}
	for _, tc := range customCases {
		got, err := NormalizeCustomEndpointURL(tc.in)
		if tc.ok && (err != nil || got != tc.want) {
			t.Fatalf("NormalizeCustomEndpointURL(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
		}
		if !tc.ok && err == nil {
			t.Fatalf("NormalizeCustomEndpointURL(%q) succeeded with %q, want error", tc.in, got)
		}
	}
}

func waitForRelayState(t *testing.T, ch <-chan RelayStatus, want RelayState, timeout time.Duration) RelayStatus {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case st := <-ch:
			if st.State == want {
				return st
			}
		case <-deadline:
			t.Fatalf("timed out waiting for relay state %q", want)
		}
	}
}

func TestRelayEndToEndPairingSnapshotSSEAndMultiplexing(t *testing.T) {
	const secret = "test-relay-secret-42"
	const hostID = "host-synthetic-01"

	// 1. Spin up a public RelayServer in httptest.
	relay := NewRelayServer(RelayServerOptions{
		Secret:            secret,
		Version:           "v0.9.0-test",
		KeepAliveInterval: 2 * time.Second,
	})
	defer relay.Close()
	relayTS := httptest.NewServer(relay)
	defer relayTS.Close()

	// Before any host connects, mobile receives 503 host offline.
	resp, err := http.Get(relayTS.URL + "/h/" + hostID + "/api/v1/health")
	if err != nil {
		t.Fatalf("offline health request: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("offline status = %d, want 503", resp.StatusCode)
	}

	// 2. Spin up a local MyCode host engine + auth store (no public listening socket needed).
	eng, err := core.NewEngine(core.Options{
		HostName: "LocalDevMac",
		Version:  "v0.9.0-test",
	})
	if err != nil {
		t.Fatalf("core.NewEngine: %v", err)
	}
	defer eng.Close()

	auth, err := NewAuthStore("")
	if err != nil {
		t.Fatalf("NewAuthStore: %v", err)
	}
	pairCode := auth.CreatePairingCode(5 * time.Minute)
	hostHandler := NewServer(eng, auth)

	// 3. Connect host outbound to relay via RelayTunnel.
	statusCh := make(chan RelayStatus, 16)
	tunnel, err := NewRelayTunnel(RelayTunnelConfig{
		RelayURL:          relayTS.URL,
		Secret:            secret,
		HostID:            hostID,
		HostName:          "LocalDevMac",
		Handler:           hostHandler,
		KeepAliveInterval: 2 * time.Second,
		InitialBackoff:    20 * time.Millisecond,
		MaxBackoff:        100 * time.Millisecond,
		OnStatus:          func(st RelayStatus) { statusCh <- st },
	})
	if err != nil {
		t.Fatalf("NewRelayTunnel: %v", err)
	}
	tunnel.Start(context.Background())
	defer tunnel.Stop()

	st := waitForRelayState(t, statusCh, RelayConnected, 5*time.Second)
	if st.PublicURL != relayTS.URL+"/h/"+hostID {
		t.Fatalf("PublicURL = %q, want %q", st.PublicURL, relayTS.URL+"/h/"+hostID)
	}
	regDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(regDeadline) && relay.ConnectedHostCount() != 1 {
		time.Sleep(5 * time.Millisecond)
	}
	if relay.ConnectedHostCount() != 1 {
		t.Fatalf("ConnectedHostCount = %d, want 1", relay.ConnectedHostCount())
	}

	hostBase := st.PublicURL

	// 4. Unauthenticated phone request to snapshot must be rejected by the local host (401).
	unauthResp, err := http.Get(hostBase + "/api/v1/snapshot")
	if err != nil {
		t.Fatalf("unauth snapshot: %v", err)
	}
	unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth snapshot status = %d, want 401", unauthResp.StatusCode)
	}

	// 5. Phone pairs through the relay using the one-time pairing code.
	pairBody, _ := json.Marshal(map[string]string{
		"code":        pairCode,
		"device_name": "Synthetic iPhone",
		"client_id":   "ios-test-1",
	})
	pairResp, err := http.Post(hostBase+"/api/v1/pair", "application/json", bytes.NewReader(pairBody))
	if err != nil {
		t.Fatalf("pair through relay: %v", err)
	}
	defer pairResp.Body.Close()
	if pairResp.StatusCode != http.StatusOK {
		t.Fatalf("pair status = %d, want 200", pairResp.StatusCode)
	}
	var pairRes struct {
		Token string        `json:"token"`
		Host  core.HostInfo `json:"host"`
	}
	if err := json.NewDecoder(pairResp.Body).Decode(&pairRes); err != nil {
		t.Fatalf("decode pair response: %v", err)
	}
	if pairRes.Token == "" || pairRes.Host.Name != "LocalDevMac" {
		t.Fatalf("unexpected pair response: %+v", pairRes)
	}

	// 6. Phone opens SSE stream through the relay.
	sseCtx, sseCancel := context.WithCancel(context.Background())
	defer sseCancel()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, hostBase+"/api/v1/events", nil)
	sseReq.Header.Set("Authorization", "Bearer "+pairRes.Token)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("open SSE through relay: %v", err)
	}
	defer sseResp.Body.Close()
	if sseResp.StatusCode != http.StatusOK {
		t.Fatalf("SSE status = %d, want 200", sseResp.StatusCode)
	}

	// Read SSE lines in background so we can verify real-time zero-buffer delivery
	// AND simultaneous multiplexed REST calls over the same tunnel.
	sseLineCh := make(chan string, 32)
	go func() {
		sc := bufio.NewScanner(sseResp.Body)
		for sc.Scan() {
			sseLineCh <- sc.Text()
		}
		close(sseLineCh)
	}()

	// Wait for the initial ": connected" comment frame flushed by remote.Server.
	gotConnected := false
	deadline := time.After(3 * time.Second)
	for !gotConnected {
		select {
		case line := <-sseLineCh:
			if strings.HasPrefix(line, ": connected") {
				gotConnected = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for SSE : connected frame")
		}
	}

	// 7. While SSE stays open on stream #1, phone executes concurrent REST snapshot on stream #2.
	snapReq, _ := http.NewRequest(http.MethodGet, hostBase+"/api/v1/snapshot", nil)
	snapReq.Header.Set("Authorization", "Bearer "+pairRes.Token)
	snapResp, err := http.DefaultClient.Do(snapReq)
	if err != nil {
		t.Fatalf("snapshot through relay while SSE open: %v", err)
	}
	defer snapResp.Body.Close()
	if snapResp.StatusCode != http.StatusOK {
		t.Fatalf("snapshot status = %d, want 200", snapResp.StatusCode)
	}

	// 8. Host publishes a real-time event and phone receives it immediately via SSE.
	eng.Bus().Publish("message.delta", map[string]any{
		"thread_id": "th-relay-1",
		"text":      "hello over relay",
	})

	gotEvent := false
	deadline = time.After(3 * time.Second)
	for !gotEvent {
		select {
		case line, ok := <-sseLineCh:
			if !ok {
				t.Fatalf("SSE stream closed before receiving event")
			}
			if strings.Contains(line, "hello over relay") {
				gotEvent = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for SSE event through relay")
		}
	}

	// 9. Stopping the host tunnel marks the host offline again (503).
	sseCancel()
	tunnel.Stop()
	// Give the relay a moment to observe close and clean up hosts map.
	waitDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(waitDeadline) && relay.ConnectedHostCount() > 0 {
		time.Sleep(10 * time.Millisecond)
	}
	afterResp, err := http.Get(hostBase + "/api/v1/health")
	if err != nil {
		t.Fatalf("post-stop health request: %v", err)
	}
	afterResp.Body.Close()
	if afterResp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("post-stop status = %d, want 503", afterResp.StatusCode)
	}
}

func TestRelayReconnectsAfterServerDrop(t *testing.T) {
	const secret = "reconnect-secret"
	const hostID = "host-reconnect-01"

	relay := NewRelayServer(RelayServerOptions{
		Secret:            secret,
		KeepAliveInterval: 1 * time.Second,
	})
	defer relay.Close()
	relayTS := httptest.NewServer(relay)
	defer relayTS.Close()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})

	statusCh := make(chan RelayStatus, 32)
	tunnel, err := NewRelayTunnel(RelayTunnelConfig{
		RelayURL:          relayTS.URL,
		Secret:            secret,
		HostID:            hostID,
		Handler:           mux,
		KeepAliveInterval: 1 * time.Second,
		InitialBackoff:    20 * time.Millisecond,
		MaxBackoff:        80 * time.Millisecond,
		OnStatus:          func(st RelayStatus) { statusCh <- st },
	})
	if err != nil {
		t.Fatalf("NewRelayTunnel: %v", err)
	}
	tunnel.Start(context.Background())
	defer tunnel.Stop()

	waitForRelayState(t, statusCh, RelayConnected, 3*time.Second)

	// Simulate relay dropping the tunnel connection.
	relay.Close()

	waitForRelayState(t, statusCh, RelayReconnecting, 3*time.Second)
	waitForRelayState(t, statusCh, RelayConnected, 3*time.Second)

	resp, err := http.Get(tunnel.PublicURL() + "/api/v1/health")
	if err != nil {
		t.Fatalf("health after reconnect: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status after reconnect = %d, want 200", resp.StatusCode)
	}
}

func TestRelayRejectsInvalidSecret(t *testing.T) {
	relay := NewRelayServer(RelayServerOptions{Secret: "correct-secret"})
	defer relay.Close()
	relayTS := httptest.NewServer(relay)
	defer relayTS.Close()

	statusCh := make(chan RelayStatus, 8)
	tunnel, err := NewRelayTunnel(RelayTunnelConfig{
		RelayURL:       relayTS.URL,
		Secret:         "wrong-secret",
		HostID:         "host-bad-auth",
		Handler:        http.NotFoundHandler(),
		InitialBackoff: 20 * time.Millisecond,
		MaxBackoff:     50 * time.Millisecond,
		OnStatus:       func(st RelayStatus) { statusCh <- st },
	})
	if err != nil {
		t.Fatalf("NewRelayTunnel: %v", err)
	}
	tunnel.Start(context.Background())
	defer tunnel.Stop()

	st := waitForRelayState(t, statusCh, RelayAuthError, 3*time.Second)
	if !strings.Contains(strings.ToLower(st.Err), "401") && !strings.Contains(strings.ToLower(st.Err), "unauthorized") {
		t.Fatalf("expected auth error detail, got %q", st.Err)
	}
	if relay.ConnectedHostCount() != 0 {
		t.Fatalf("invalid secret should not register host")
	}
}

func TestRelayTunnelPreviewProxyAndLANIsolation(t *testing.T) {
	var seenPreviewHeader string
	previewUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPreviewHeader = r.Header.Get(RelayPreviewPortHeader)
		_, _ = w.Write([]byte("preview-ok:" + r.URL.Path))
	}))
	defer previewUpstream.Close()

	u, err := url.Parse(previewUpstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	_, portStr, err := net.SplitHostPort(u.Host)
	if err != nil {
		t.Fatal(err)
	}
	var previewPort int
	if _, err := fmt.Sscanf(portStr, "%d", &previewPort); err != nil {
		t.Fatal(err)
	}

	// Spin up an excluded "internal" server to verify ExcludedPreviewPorts blocks it.
	internalSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("internal-secret"))
	}))
	defer internalSrv.Close()
	iu, _ := url.Parse(internalSrv.URL)
	_, iPortStr, _ := net.SplitHostPort(iu.Host)
	var excludedPort int
	_, _ = fmt.Sscanf(iPortStr, "%d", &excludedPort)

	relay := NewRelayServer(RelayServerOptions{
		Secret:            "preview-secret",
		KeepAliveInterval: 2 * time.Second,
	})
	defer relay.Close()
	relayTS := httptest.NewServer(relay)
	defer relayTS.Close()

	lanHandler := http.NewServeMux()
	lanHandler.HandleFunc("/api/v1/health", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("lan-health"))
	})

	statusCh := make(chan RelayStatus, 8)
	tunnel, err := NewRelayTunnel(RelayTunnelConfig{
		RelayURL:             relayTS.URL,
		Secret:               "preview-secret",
		HostID:               "host-preview-1",
		Handler:              lanHandler,
		ExcludedPreviewPorts: []int{excludedPort},
		InitialBackoff:       20 * time.Millisecond,
		MaxBackoff:           50 * time.Millisecond,
		OnStatus:             func(st RelayStatus) { statusCh <- st },
	})
	if err != nil {
		t.Fatal(err)
	}
	tunnel.Start(context.Background())
	defer tunnel.Stop()
	waitForRelayState(t, statusCh, RelayConnected, 3*time.Second)

	// 1. Over authenticated yamux tunnel, X-MyCode-Preview-Port forwards cleanly & strips header.
	req, _ := http.NewRequest(http.MethodGet, relayTS.URL+"/h/host-preview-1/hello", nil)
	req.Header.Set(RelayPreviewPortHeader, portStr)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("tunnel preview GET: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "preview-ok:") {
		t.Fatalf("expected 200 preview-ok, got %d %q", resp.StatusCode, string(body))
	}
	if seenPreviewHeader != "" {
		t.Fatalf("expected %s stripped, got %q", RelayPreviewPortHeader, seenPreviewHeader)
	}

	// 2. Excluded internal port and privileged port <1024 are blocked with 403.
	for _, blockedPort := range []string{iPortStr, "80"} {
		breq, _ := http.NewRequest(http.MethodGet, relayTS.URL+"/h/host-preview-1/secret", nil)
		breq.Header.Set(RelayPreviewPortHeader, blockedPort)
		bresp, err := http.DefaultClient.Do(breq)
		if err != nil {
			t.Fatalf("blocked port %s GET: %v", blockedPort, err)
		}
		_ = bresp.Body.Close()
		if bresp.StatusCode != http.StatusForbidden {
			t.Fatalf("port %s: expected 403 Forbidden, got %d", blockedPort, bresp.StatusCode)
		}
	}

	// 3. Direct LAN handler (not wrapped by RelayTunnel) never honors X-MyCode-Preview-Port.
	lanRec := httptest.NewRecorder()
	lanReq := httptest.NewRequest(http.MethodGet, "/hello", nil)
	lanReq.Header.Set(RelayPreviewPortHeader, portStr)
	lanHandler.ServeHTTP(lanRec, lanReq)
	if lanRec.Code != http.StatusNotFound {
		t.Fatalf("LAN handler must ignore preview header and return 404, got %d", lanRec.Code)
	}
}
