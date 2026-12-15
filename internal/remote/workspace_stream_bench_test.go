package remote

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"mycode/internal/core"
)

// Count transport writes separately from frames. A realistic response writer
// can buffer small writes, but the stream must still flush before going idle.
type replaySink struct {
	header http.Header
	cancel context.CancelFunc
	target int
	writes int
	frames int
	size   int
}

func (w *replaySink) Header() http.Header { return w.header }
func (w *replaySink) WriteHeader(int)     {}
func (w *replaySink) Write(p []byte) (int, error) {
	w.writes++
	w.frames += bytes.Count(p, []byte("\n\n"))
	w.size += len(p)
	return len(p), nil
}
func (w *replaySink) Flush() {
	if w.frames >= w.target {
		w.cancel()
	}
}
func BenchmarkWorkspaceSSEReplay(b *testing.B) {
	const count = 5000
	backend := newCLIStubBackend()
	backend.bus = core.NewEventBus(count)
	for range count {
		backend.bus.Publish("message.delta", map[string]string{"thread_id": "t1", "text": "hello world"})
	}
	s := &Server{engine: backend}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/events?since=0", nil)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		ctx, cancel := context.WithCancel(b.Context())
		w := &replaySink{header: http.Header{}, cancel: cancel, target: count + 1}
		s.streamWorkspaceEvents(w, req.WithContext(ctx), false)
		cancel()
		if w.frames != count+1 {
			b.Fatal(w.frames)
		}
		b.ReportMetric(float64(w.writes), "writes/op")
		b.ReportMetric(float64(w.frames-1), "events/op")
	}
}
