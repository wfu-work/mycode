package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestPreviewRequiresPairedIdentityAndProtectedTransport(t *testing.T) {
	auth, err := newDeviceAuthStore("")
	if err != nil {
		t.Fatal(err)
	}
	d, token, err := auth.ExchangePairingCode(auth.CreatePairingCode(time.Minute), "fixture", "test-client")
	if err != nil {
		t.Fatal(err)
	}
	gw := newMobileGateway(nil)
	calls := make(chan previewRequest, 4)
	gw.preview = func(ctx context.Context, req previewRequest) (previewResult, error) {
		calls <- req
		return previewResult{200, json.RawMessage(`{"sources":[]}`)}, nil
	}
	auth.onPreviewRemoved = gw.revokePreview
	mux := http.NewServeMux()
	gw.previewRoutes(mux, auth)
	for _, tc := range []struct {
		method, route, token, body, tunnel string
		code                               int
	}{
		{"GET", "sources", "invalid", "", "https", 401},
		{"GET", "sources?token=" + token, token, "", "https", 401},
		{"GET", "sources", token, "", "http", 403},
		{"GET", "sources", token, "", "", 403},
		{"POST", "sessions", token, `{"device":"evil","source_id":"one","sdp":"a"}`, "https", 400},
		{"GET", "sources", token, "", "https", 200},
		{"GET", "thumbnails/example", token, "", "https", 200},
		{"GET", "thumbnails/example", token, "", "http", 403},
		{"GET", "thumbnails/example", "invalid", "", "https", 401},
		{"POST", "sessions", token, `{"source_id":"one","sdp":"a"}`, "https", 200},
	} {
		r := httptest.NewRequest(tc.method, "http://gateway/api/v1/remote-view/"+tc.route, strings.NewReader(tc.body))
		r.Header.Set("Authorization", "Bearer "+tc.token)
		r.Header.Set("X-Forwarded-Proto", "https")
		r.Header.Set("X-Device-Id", "evil")
		w := httptest.NewRecorder()
		var h http.Handler = mux
		if tc.tunnel != "" {
			h = previewTunnel(h, tc.tunnel+"://relay.test")
		}
		h.ServeHTTP(w, r)
		if w.Code != tc.code || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("route %s: status %d", tc.method, w.Code)
		}
		if tc.code == 200 {
			req := <-calls
			if req.Device != d.ID || tc.route == "thumbnails/example" && (req.Op != "thumbnail" || req.Source != "example") || tc.method == "POST" && (req.Source != "one" || req.SDP != "a") {
				t.Fatalf("bad binding %+v", req)
			}
		} else if len(calls) != 0 {
			t.Fatal("forwarded denied request")
		}
	}
	_, _, err = auth.ExchangePairingCode(auth.CreatePairingCode(time.Minute), "new phone", "test-client")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case req := <-calls:
		if req.Op != "revoke" || req.Device != d.ID {
			t.Fatal("revocation lost")
		}
	case <-time.After(time.Second):
		t.Fatal("revocation missing")
	}
}

func TestPreviewOpenAPIRoutesV1(t *testing.T) {
	data, err := os.ReadFile("../../contracts/v1/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths map[string]map[string]json.RawMessage
	}
	if err = json.Unmarshal(data, &spec); err != nil {
		t.Fatal(err)
	}
	auth, err := newDeviceAuthStore("")
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	newMobileGateway(nil).previewRoutes(mux, auth)
	routes := 0
	for path, methods := range spec.Paths {
		if !strings.HasPrefix(path, "/api/v1/remote-view/") {
			continue
		}
		for method := range methods {
			routes++
			req := httptest.NewRequest(strings.ToUpper(method), strings.ReplaceAll(path, "{session}", "one"), nil)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			var msg struct{ Error string }
			if rec.Code != 401 || json.Unmarshal(rec.Body.Bytes(), &msg) != nil || msg.Error == "" || rec.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("unprotected preview operation %s %s: %d", method, path, rec.Code)
			}
		}
	}
	if routes != 5 {
		t.Fatalf("expected 5 preview routes, got %d", routes)
	}
}
