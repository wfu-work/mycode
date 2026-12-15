package remote

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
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
			if body := w.Body.String(); !strings.Contains(body, tc.expected) || strings.Contains(body, tc.absent) {
				t.Fatalf("wrong SSE replay: %s", body)
			}
		})
	}
}
