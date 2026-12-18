package remote

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"mycode/internal/core"
)

// The response writer cancels after receiving one data frame. This exercises
// replay without delays or a network listener.
type eventRecorder struct {
	*httptest.ResponseRecorder
	cancel context.CancelFunc
}

func (w *eventRecorder) Flush() {
	w.ResponseRecorder.Flush()
	if strings.Contains(w.Body.String(), "data: ") {
		w.cancel()
	}
}

func TestWorkspaceEventCursorWireRecovery(t *testing.T) {
	backend := newCLIStubBackend()
	backend.Bus().Publish("thread.finished", nil)
	backend.Bus().Publish("approval.requested", nil)
	s := &Server{engine: backend}
	for _, tc := range []struct {
		name, query, lastEventID, expected, absent string
		desktop                                    bool
	}{
		{"mobile restart", "?since=50", "", "id: 2\nevent: resync_required\ndata: {\"latest_seq\":2}", "event: approval.requested", false},
		{"older stream", "?since=50&stream_id=old", "", "event: resync_required", "event: approval.requested", false},
		{"equal sequence", "?since=2&stream_id=old", "", "event: resync_required", "event: approval.requested", false},
		{"overlap", "?since=1&stream_id=old", "", "event: resync_required", "event: approval.requested", false},
		{"matching stream", "?since=1&stream_id=" + backend.Bus().StreamID(), "", "event: approval.requested", "event: resync_required", false},
		{"desktop overlap", "?since=1&stream_id=old", "", "event: snapshot", "event: delta", true},
		{"mobile zero", "?since=0", "", "id: 1\nevent: thread.finished", "event: resync_required", false},
		{"mobile header", "", "1", "id: 2\nevent: approval.requested", "event: thread.finished", false},
		{"desktop restart", "", "50", "event: snapshot", "event: delta", true},
		{"desktop resume", "?since=1", "50", "id: 2\nevent: delta", "event: snapshot", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			w := &eventRecorder{httptest.NewRecorder(), cancel}
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/events"+tc.query, nil)
			req.Header.Set("Last-Event-ID", tc.lastEventID)
			s.streamWorkspaceEvents(w, req, tc.desktop)
			if id := w.Header().Get("X-MyCode-Stream-ID"); id == "" || id != backend.Bus().StreamID() {
				t.Fatalf("stream ID %q", id)
			}
			if body := w.Body.String(); !strings.Contains(body, tc.expected) || strings.Contains(body, tc.absent) {
				t.Fatalf("wrong SSE replay: %s", body)
			}
		})
	}
}

func TestDesktopStreamStopsBeforeAcknowledgingMissingDelta(t *testing.T) {
	for _, bad := range []string{"{", `{"seq":9}`} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("id: 9\nevent: delta\ndata: " + bad + "\n\nid: 10\nevent: delta\ndata: {\"seq\":10}\n\n"))
		}))
		c := NewDesktopStreamClient(srv.URL, "synthetic")
		c.HTTP = srv.Client()
		var dispatched bool
		err := c.Subscribe(t.Context(), 7, nil, func(core.Event) { dispatched = true })
		srv.Close()
		if err == nil || dispatched {
			t.Errorf("consumed beyond missing event 8: error=%v dispatched=%v", err, dispatched)
		}
	}
}
