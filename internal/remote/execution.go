package remote

import (
	"errors"
	"net/http"
	"time"

	"mycode/internal/core"
)

type executionBackend = core.ExecutionBackend

func (s *Server) handleGetThreadTask(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	b, ok := s.engine.(executionBackend)
	if !ok {
		writeJSONError(w, http.StatusNotImplemented, "execution history unavailable")
		return
	}
	if run := r.URL.Query().Get("notice_run"); run != "" {
		ref, err := s.pushRun(r.Context(), r.PathValue("id"), run, time.Time{})
		w.Header().Set("Cache-Control", "no-store")
		if err != nil {
			writeJSONError(w, 503, "workspace_busy")
			return
		}
		if ref.Object == "" {
			writeJSONError(w, 410, "stale_notice")
			return
		}
		writeJSON(w, 200, ref)
		return
	}
	view, err := b.ExecutionTask(r.Context(), r.PathValue("id"))
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, core.ErrThreadNotFound) {
			status = http.StatusNotFound
		}
		writeWorkspaceError(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}
