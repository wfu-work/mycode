package mcp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

type countingRoundTripper struct {
	base  http.RoundTripper
	calls atomic.Int32
}

func (rt *countingRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	rt.calls.Add(1)
	return rt.base.RoundTrip(req)
}

func TestNewHTTPBackendHonorsSetDefaultHTTPClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"repos":[{"id":"r1","name":"demo","path":"/tmp/demo","base_branch":"main"}],"agents":[],"threads":[]}`))
	}))
	defer srv.Close()

	defaultRT := &countingRoundTripper{base: srv.Client().Transport}
	SetDefaultHTTPClient(&http.Client{Transport: defaultRT})
	t.Cleanup(func() { SetDefaultHTTPClient(nil) })

	b := NewHTTPBackend(srv.URL, "tok")
	projects, err := b.ListProjects(context.Background())
	if err != nil {
		t.Fatalf("ListProjects via default client: %v", err)
	}
	if len(projects) != 1 || projects[0].Name != "demo" {
		t.Fatalf("unexpected projects: %+v", projects)
	}
	if defaultRT.calls.Load() != 1 {
		t.Fatalf("default client transport calls = %d, want 1", defaultRT.calls.Load())
	}

	// Explicit per-backend Client overrides SetDefaultHTTPClient.
	explicitRT := &countingRoundTripper{base: srv.Client().Transport}
	b.Client = &http.Client{Transport: explicitRT}
	if _, err := b.ListProjects(context.Background()); err != nil {
		t.Fatalf("ListProjects via explicit client: %v", err)
	}
	if explicitRT.calls.Load() != 1 || defaultRT.calls.Load() != 1 {
		t.Fatalf("expected explicit client override (explicit=%d default=%d)", explicitRT.calls.Load(), defaultRT.calls.Load())
	}
}
