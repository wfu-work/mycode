package remote

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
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
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	since := eventCursor(r)
	cursor := s.engine.Bus().Watch(since)
	defer cursor.Close()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if !desktop || since != nil {
		if _, err := fmt.Fprint(w, ": connected\n\n"); err != nil {
			return
		}
		flusher.Flush()
	}

	write := func(seq uint64, name string, payload any) error {
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", seq, name, raw)
		return err
	}

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	var snapshotSeq uint64
	fresh := desktop && since == nil
	for {
		events, latest, resync := cursor.Read()
		switch {
		case fresh || (desktop && resync):
			snap := s.engine.Snapshot()
			if write(snap.EventSeq, "snapshot", snap) != nil {
				return
			}
			snapshotSeq = snap.EventSeq
			fresh = false
		case resync:
			if write(latest, "resync_required", map[string]uint64{"latest_seq": latest}) != nil {
				return
			}
		default:
			for _, event := range events {
				// The snapshot may include events published during its construction.
				if event.Seq <= snapshotSeq {
					continue
				}
				name := event.Kind
				if desktop {
					name = "delta"
				}
				if write(event.Seq, name, event) != nil {
					return
				}
			}
		}
		flusher.Flush()

		select {
		case <-r.Context().Done():
			return
		case <-cursor.Ready():
		case <-ticker.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
		}
	}
}
