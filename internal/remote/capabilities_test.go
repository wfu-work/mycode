package remote

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"mycode/internal/core"
	"mycode/internal/storage"
)

func TestWorkspaceCapabilitiesV1(t *testing.T) {
	auth, err := NewAuthStore(filepath.Join(t.TempDir(), "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	token := auth.MintEphemeralToken("contract-test")
	engine, err := core.NewEngine(core.Options{DisableAutoLoad: true, DisablePersist: true, DisableRegistryWatch: true, DisableHookServer: true})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	var spec struct{ Info struct{ Version string } }
	readV1Contract(t, "openapi.json", &spec)
	for _, full := range []bool{false, true} {
		// Expose only mandatory backend methods in the fallback case.
		var backend WorkspaceBackend = struct{ WorkspaceBackend }{engine}
		if full {
			backend = engine
		}
		srv := NewServer(backend, auth)
		call := func(path string, authenticated bool) *httptest.ResponseRecorder {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			if authenticated {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			w := httptest.NewRecorder()
			srv.ServeHTTP(w, req)
			return w
		}
		const path = "/api/v1/capabilities"
		checkErrorCode(t, call(path, false), 401, "unauthorized")
		res := call(path, true)
		var data struct {
			Version      string `json:"protocol_version"`
			Capabilities map[string]bool
			Limits       map[string]int
		}
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &data) != nil || data.Version != spec.Info.Version {
			t.Fatalf("unexpected capabilities: %d %s", res.Code, res.Body)
		}
		for key, want := range map[string]bool{"task": full, "workflows": full, "workflow_pause": full, "workflow_resume": full, "workflow_events": full, "workflow_apns": false, "queue": full, "quotas": full, "models": full, "diff_pagination": true, "thread_pagination": true, "event_replay": true} {
			if got, ok := data.Capabilities[key]; !ok || got != want {
				t.Errorf("capability %q: got %v, want %v", key, data.Capabilities, want)
			}
		}
		if data.Limits["max_thread_tail"] != 500 || data.Limits["max_diff_page_lines"] != core.MaxDiffPageLines {
			t.Errorf("unexpected limits %v", data.Limits)
		}
		task := call("/api/v1/threads/unknown/task", true)
		if full {
			checkErrorCode(t, task, 404, "thread_not_found")
		} else {
			checkErrorCode(t, task, 501, "unsupported")
		}
	}
}

func checkErrorCode(t *testing.T, res *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	var current struct{ Error, Code string }
	var legacy struct{ Error string }
	if res.Code != status || json.Unmarshal(res.Body.Bytes(), &current) != nil || current.Code != code ||
		json.Unmarshal(res.Body.Bytes(), &legacy) != nil || legacy.Error == "" || legacy.Error != current.Error {
		t.Fatalf("want %d %s, got %d %s", status, code, res.Code, res.Body)
	}
}

func TestWorkspaceErrorCompatibility(t *testing.T) {
	stale := httptest.NewRecorder()
	writeWorkspaceError(stale, http.StatusInternalServerError, fmt.Errorf("persist: %w", storage.ErrStale))
	checkErrorCode(t, stale, http.StatusConflict, "workspace_stale")
	for err, code := range map[error]string{core.ErrInvalidRetry: "invalid_retry", core.ErrQueueBusy: "queue_busy", core.ErrDesktopRunPending: "desktop_run_pending"} {
		w := httptest.NewRecorder()
		writeWorkspaceError(w, http.StatusConflict, fmt.Errorf("wrapped: %w", err))
		checkErrorCode(t, w, 409, code)
	}
}

type pendingRunBackend struct{ WorkspaceBackend }

func (pendingRunBackend) UpdateThread(context.Context, string, core.UpdateThreadInput) (core.Thread, error) {
	return core.Thread{}, core.ErrDesktopRunPending
}
func (pendingRunBackend) CancelThread(string) error { return core.ErrDesktopRunPending }
func (pendingRunBackend) DeleteThread(context.Context, string, bool, bool) error {
	return core.ErrDesktopRunPending
}

func TestWorkspaceConflictCodesV1(t *testing.T) {
	auth, err := NewAuthStore(filepath.Join(t.TempDir(), "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	token := auth.MintEphemeralToken("contract-test")
	srv := NewServer(pendingRunBackend{}, auth)
	for _, tc := range []struct{ method, suffix, body string }{
		{http.MethodPatch, "", `{"model_id":"m"}`},
		{http.MethodDelete, "", ""},
		{http.MethodPost, "/cancel", ""},
	} {
		req := httptest.NewRequest(tc.method, "/api/v1/threads/t1"+tc.suffix, strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		checkErrorCode(t, rec, http.StatusConflict, "desktop_run_pending")
	}
}
