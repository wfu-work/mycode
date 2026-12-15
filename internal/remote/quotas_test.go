package remote

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"mycode/internal/core"
)

type stubQuotaBackend struct {
	WorkspaceBackend
	lastRefresh bool
	calls       int
	resp        core.AccountQuotasSnapshot
}

func (s *stubQuotaBackend) AccountQuotas(_ context.Context, refresh bool) core.AccountQuotasSnapshot {
	s.calls++
	s.lastRefresh = refresh
	return s.resp
}

func TestRemoteAccountQuotasEndpoint(t *testing.T) {
	eng, err := core.NewEngine(core.Options{
		PrefsPath:         filepath.Join(t.TempDir(), "prefs.json"),
		DisableAutoLoad:   true,
		DisableHookServer: true,
		DisablePersist:    true,
	})
	if err != nil {
		t.Fatalf("new engine: %v", err)
	}
	defer eng.Close()

	auth, err := NewAuthStore(filepath.Join(t.TempDir(), "devices.json"))
	if err != nil {
		t.Fatalf("new auth store: %v", err)
	}
	code := auth.CreatePairingCode(5 * time.Minute)
	_, token, err := auth.ExchangePairingCode(code, "quota-test-phone")
	if err != nil {
		t.Fatalf("pair: %v", err)
	}

	checked := time.Date(2026, 12, 15, 11, 3, 0, 0, time.UTC)
	reset := time.Date(2026, 12, 19, 23, 24, 0, 0, time.UTC)
	stub := &stubQuotaBackend{
		WorkspaceBackend: eng,
		resp: core.AccountQuotasSnapshot{
			Providers: []core.AccountQuotaProvider{
				{
					Provider:  "antigravity",
					Name:      "Antigravity",
					Installed: true,
					Tracked:   true,
					Status:    "ok",
					CheckedAt: &checked,
					Windows: []core.AccountQuotaWindow{
						{Name: "Gemini Models", Minutes: 10080, UsedPercent: 48, ResetsAt: &reset},
						{Name: "Gemini Models", Minutes: 300, UsedPercent: 8},
					},
				},
			},
		},
	}
	srv := NewServer(stub, auth)

	// 1. Unauthenticated request must return 401.
	unauthRec := httptest.NewRecorder()
	srv.ServeHTTP(unauthRec, httptest.NewRequest(http.MethodGet, "/api/v1/quotas", nil))
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauthenticated, got %d", unauthRec.Code)
	}

	// 2. Authenticated GET without refresh returns cached provider windows.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/quotas", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if stub.calls != 1 || stub.lastRefresh {
		t.Fatalf("unexpected stub calls=%d lastRefresh=%v", stub.calls, stub.lastRefresh)
	}
	var got core.AccountQuotasSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(got.Providers) != 1 || got.Providers[0].Provider != "antigravity" || len(got.Providers[0].Windows) != 2 {
		t.Fatalf("unexpected quotas payload: %+v", got)
	}
	if got.Providers[0].Windows[0].UsedPercent != 48 || got.Providers[0].Windows[0].Minutes != 10080 {
		t.Fatalf("unexpected first window: %+v", got.Providers[0].Windows[0])
	}

	// 3. Authenticated GET with refresh=1 propagates refresh=true.
	reqRefresh := httptest.NewRequest(http.MethodGet, "/api/v1/quotas?refresh=1", nil)
	reqRefresh.Header.Set("Authorization", "Bearer "+token)
	recRefresh := httptest.NewRecorder()
	srv.ServeHTTP(recRefresh, reqRefresh)
	if recRefresh.Code != http.StatusOK {
		t.Fatalf("expected 200 on refresh, got %d", recRefresh.Code)
	}
	if stub.calls != 2 || !stub.lastRefresh {
		t.Fatalf("expected refresh=true on 2nd call, got calls=%d lastRefresh=%v", stub.calls, stub.lastRefresh)
	}

	// 4. Headless core.Engine returns empty non-nil providers list when none tracked.
	srvEngine := NewServer(eng, auth)
	reqEng := httptest.NewRequest(http.MethodGet, "/api/v1/quotas", nil)
	reqEng.Header.Set("Authorization", "Bearer "+token)
	recEng := httptest.NewRecorder()
	srvEngine.ServeHTTP(recEng, reqEng)
	if recEng.Code != http.StatusOK {
		t.Fatalf("expected 200 from core.Engine, got %d", recEng.Code)
	}
	var engGot core.AccountQuotasSnapshot
	if err := json.Unmarshal(recEng.Body.Bytes(), &engGot); err != nil {
		t.Fatalf("decode core.Engine response: %v", err)
	}
	if engGot.Providers == nil || len(engGot.Providers) != 0 {
		t.Fatalf("expected empty non-nil providers slice, got %#v", engGot.Providers)
	}
}
