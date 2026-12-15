package relayclient

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRelayPreviewHandlerForwardsAllowedPortAndBlocksForbidden(t *testing.T) {
	var seenHeader string
	var seenPath string
	var seenQuery string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenHeader = r.Header.Get(PreviewPortHeader)
		seenPath = r.URL.Path
		seenQuery = r.URL.RawQuery
		w.Header().Set("X-Upstream", "ok")
		_, _ = w.Write([]byte("hello-preview"))
	}))
	defer upstream.Close()

	u, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	_, portStr, err := net.SplitHostPort(u.Host)
	if err != nil {
		t.Fatal(err)
	}
	upstreamPort, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}

	excludedPort := upstreamPort + 1
	if excludedPort > 65535 {
		excludedPort = upstreamPort - 1
	}

	nextCalled := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nextCalled = true
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("next-handler"))
	})

	h := NewRelayPreviewHandler(next, []int{excludedPort})

	// 1. Valid high port proxies cleanly and strips X-MyCode-Preview-Port.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/assets/app.js?v=1", nil)
	req.Header.Set(PreviewPortHeader, strconv.Itoa(upstreamPort))
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "hello-preview" {
		t.Fatalf("expected 200 hello-preview, got %d %q", rec.Code, rec.Body.String())
	}
	if seenHeader != "" {
		t.Fatalf("expected %s stripped before reaching upstream, got %q", PreviewPortHeader, seenHeader)
	}
	if seenPath != "/assets/app.js" || seenQuery != "v=1" {
		t.Fatalf("unexpected upstream path/query: %q %q", seenPath, seenQuery)
	}
	if nextCalled {
		t.Fatalf("expected preview request not to fall through to next handler")
	}

	// 2. Forbidden / invalid ports return 403 without dialing upstream.
	for _, bad := range []string{"80", "443", "1023", "65536", "70000", "abc", "-1", strconv.Itoa(excludedPort)} {
		recBad := httptest.NewRecorder()
		reqBad := httptest.NewRequest(http.MethodGet, "/", nil)
		reqBad.Header.Set(PreviewPortHeader, bad)
		h.ServeHTTP(recBad, reqBad)
		if recBad.Code != http.StatusForbidden {
			t.Fatalf("port %q: expected 403 Forbidden, got %d", bad, recBad.Code)
		}
	}

	// 3. Explicit excluded port matching upstream itself is also blocked.
	hBlocked := NewRelayPreviewHandler(next, []int{upstreamPort})
	recBlocked := httptest.NewRecorder()
	reqBlocked := httptest.NewRequest(http.MethodGet, "/", nil)
	reqBlocked.Header.Set(PreviewPortHeader, strconv.Itoa(upstreamPort))
	hBlocked.ServeHTTP(recBlocked, reqBlocked)
	if recBlocked.Code != http.StatusForbidden {
		t.Fatalf("excluded upstream port: expected 403, got %d", recBlocked.Code)
	}

	// 4. Requests without X-MyCode-Preview-Port fall through to next handler.
	recNext := httptest.NewRecorder()
	h.ServeHTTP(recNext, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
	if !nextCalled || recNext.Body.String() != "next-handler" {
		t.Fatalf("expected fallthrough to next handler, got %d %q", recNext.Code, recNext.Body.String())
	}
}

func TestRelayClientPairExchangeAndOAuthStateCheck(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/relay/v1/pair/exchange", "/api/relay/v1/oauth/exchange":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, "bad json", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"data": PairResult{
					HostGUID:    "h-1",
					RelayHostID: "host-abc123",
					HostName:    "Test Mac",
					HostToken:   "mcs_secret_token",
					RelayURL:    "https://relay.example.com",
					PublicURL:   "https://relay.example.com/h/host-abc123",
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// 1. Pair code exchange.
	res, err := ExchangePairingCode(context.Background(), srv.URL, "ABCD-EFGH", "", "Test Mac", "desktop", "1.0.0")
	if err != nil {
		t.Fatalf("ExchangePairingCode: %v", err)
	}
	if res.HostToken != "mcs_secret_token" || res.RelayHostID != "host-abc123" {
		t.Fatalf("unexpected pair result: %+v", res)
	}

	// 2. Loopback OAuth flow: rejects wrong state (400), accepts valid state & exchanges code.
	cfg := LoopbackOAuthConfig{
		RelayURL: srv.URL,
		HostName: "Test Mac",
		Kind:     "desktop",
		Version:  "1.0.0",
		Timeout:  5 * time.Second,
	}
	sess, err := StartLoopbackOAuth(cfg)
	if err != nil {
		t.Fatalf("StartLoopbackOAuth: %v", err)
	}
	defer sess.Close()
	if !strings.HasPrefix(sess.AuthURL, srv.URL+"/connect/mycode?") {
		t.Fatalf("unexpected auth URL: %s", sess.AuthURL)
	}

	badResp, err := http.Get(sess.CallbackURL + "?code=oc_1&state=wrong-state")
	if err != nil {
		t.Fatalf("bad state GET: %v", err)
	}
	_, _ = io.ReadAll(badResp.Body)
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on mismatched oauth state, got %d", badResp.StatusCode)
	}

	waitDone := make(chan struct{})
	var oauthRes *PairResult
	var oauthErr error
	go func() {
		defer close(waitDone)
		oauthRes, oauthErr = sess.Wait(context.Background(), cfg)
	}()

	okResp, err := http.Get(sess.CallbackURL + "?code=oc_valid&state=" + url.QueryEscape(sess.State))
	if err != nil {
		t.Fatalf("valid callback GET: %v", err)
	}
	_, _ = io.ReadAll(okResp.Body)
	_ = okResp.Body.Close()
	if okResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on valid oauth callback, got %d", okResp.StatusCode)
	}

	<-waitDone
	if oauthErr != nil || oauthRes == nil || oauthRes.HostToken != "mcs_secret_token" {
		t.Fatalf("unexpected oauth wait result: res=%+v err=%v", oauthRes, oauthErr)
	}
}
