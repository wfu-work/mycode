package remote

import (
	"errors"
	"net/http"

	"mycode/internal/core"
)

type executionBackend = core.ExecutionBackend

func (s *Server) handleGetThreadTask(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	b, ok := s.engine.(executionBackend)
	if !ok {
		writeJSONError(w, http.StatusNotImplemented, "execution history unavailable")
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
