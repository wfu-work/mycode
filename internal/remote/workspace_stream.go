package remote

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"mycode/internal/core"
)

func eventCursor(r *http.Request) *uint64 {
	raw := strings.TrimSpace(r.URL.Query().Get("since"))
	if raw == "" {
		raw = strings.TrimSpace(r.Header.Get("Last-Event-ID"))
	}
	if seq, err := strconv.ParseUint(raw, 10, 64); err == nil {
		return &seq
	}
	return nil
}

// streamWorkspaceEvents shares recovery, replay and heartbeat policy across
// the two wire formats. Desktop receives snapshot/delta, mobile named events.
func (s *Server) streamWorkspaceEvents(w http.ResponseWriter, r *http.Request, desktop bool) {
	_, ok := w.(http.Flusher)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	since := eventCursor(r)
	bus := s.engine.Bus()
	if bus == nil {
		writeJSONError(w, http.StatusNotImplemented, "event stream unavailable")
		return
	}
	previous := r.URL.Query().Get("stream_id")
	restarted := previous != "" && previous != bus.StreamID()
	if restarted {
		since = nil
	}
	cursor := bus.Watch(since)
	defer cursor.Close()

	w.Header().Set("X-MyCode-Stream-ID", bus.StreamID())
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	// Coalesce transport writes only. Preserve the ID and event boundary
	// for each incremental change, including the last event before EOF.
	const batchSize = 128
	const flushBytes = 16 << 10
	var batch [batchSize]core.Event
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	controller := http.NewResponseController(w)
	supportsDeadline := true
	flush := func() bool {
		if buf.Len() == 0 {
			return true
		}
		if r.Context().Err() != nil {
			return false
		}
		// Bound time spent pinned to a client that stopped reading. Response
		// recorders and some reverse proxies do not support write deadlines.
		if supportsDeadline {
			supportsDeadline = controller.SetWriteDeadline(time.Now().Add(30*time.Second)) == nil
		}
		_, err := buf.WriteTo(w)
		if err != nil || controller.Flush() != nil {
			return false
		}
		if buf.Cap() > 4*flushBytes {
			buf = bytes.Buffer{}
		}
		return true
	}
	if !desktop || since != nil {
		buf.WriteString(": connected\n\n")
		if !flush() {
			return
		}
	}
	write := func(seq uint64, name string, payload any) bool {
		buf.WriteString("id: ")
		buf.Write(strconv.AppendUint(buf.AvailableBuffer(), seq, 10))
		buf.WriteString("\nevent: ")
		buf.WriteString(name)
		buf.WriteString("\ndata: ")
		if enc.Encode(payload) != nil {
			return false
		}
		buf.WriteByte('\n')
		return buf.Len() < flushBytes || flush()
	}
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	var snapshotSeq uint64
	fresh := desktop && since == nil
	for r.Context().Err() == nil {
		events, latest, resync := cursor.ReadInto(batch[:])
		switch {
		case fresh || desktop && resync:
			snap := s.engine.Snapshot()
			snap.StreamID = bus.StreamID()
			snap.SubmissionIDs = true
			if !write(snap.EventSeq, "snapshot", snap) {
				return
			}
			snapshotSeq = snap.EventSeq
			fresh = false
		case restarted || resync:
			reset := map[string]any{"latest_seq": latest}
			if previous != "" {
				reset["stream_id"] = bus.StreamID()
			}
			if !write(latest, "resync_required", reset) {
				return
			}
		default:
			for i := range events {
				event := &events[i]
				if event.Seq <= snapshotSeq {
					continue
				}
				name := event.Kind
				if desktop {
					name = "delta"
				}
				if !write(event.Seq, name, event) {
					return
				}
			}
		}
		restarted = false
		clear(events)
		if !flush() {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-cursor.Ready():
		case <-ticker.C:
			buf.WriteString(": ping\n\n")
			if !flush() {
				return
			}
		}
	}
}
