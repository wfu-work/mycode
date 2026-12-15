package remote

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"strings"

	"mycode/internal/core"
	"mycode/internal/core/workflow"
)

const maxWorkflowBytes = 4 << 20

type workflowList struct {
	Workflows []workflow.Snapshot `json:"workflows"`
}

// Reject unknown fields and trailing documents. A typo in a budget or retry
// limit must not silently turn into a different execution policy.
func decodeWorkflowBody(data []byte, dst any) bool {
	return jsontext.Value(data).Kind() == jsontext.KindBeginObject &&
		json.Unmarshal(data, dst, json.RejectUnknownMembers(true)) == nil
}

func (s *Server) handleWorkflows(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	backend, ok := s.engine.(core.WorkflowBackend)
	if !ok {
		writeJSONError(w, http.StatusNotImplemented, "workflows unavailable")
		return
	}
	service := backend.Workflows()
	if service == nil || service.WaitReady(r.Context()) != nil {
		writeJSONError(w, http.StatusServiceUnavailable, "workflows unavailable")
		return
	}
	id := r.PathValue("id")
	if r.Method != http.MethodPost {
		if id == "" {
			data, err := s.workflowLists.load(service)
			if err != nil {
				writeJSONError(w, http.StatusInternalServerError, "cannot encode workflows")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "private, no-store")
			_, _ = w.Write(data)
			return
		}
		view, err := service.Get(id)
		if err != nil {
			writeWorkflowError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, view)
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWorkflowBytes))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "workflow body exceeds 4 MiB")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "could not read workflow body")
		return
	}
	if id != "" {
		if len(bytes.TrimSpace(body)) > 0 && !decodeWorkflowBody(body, &struct{}{}) {
			writeJSONError(w, http.StatusBadRequest, "workflow action accepts no parameters")
			return
		}
		switch {
		case strings.HasSuffix(r.Pattern, "/cancel"):
			if err := service.Cancel(id); err != nil {
				writeWorkflowError(w, err)
				return
			}
			writeJSON(w, http.StatusAccepted, map[string]bool{"ok": true})
		case strings.HasSuffix(r.Pattern, "/pause"), strings.HasSuffix(r.Pattern, "/resume"):
			action := service.Resume
			if strings.HasSuffix(r.Pattern, "/pause") {
				action = service.Pause
			}
			view, err := action(r.Context(), id)
			if err != nil {
				writeWorkflowError(w, err)
				return
			}
			writeJSON(w, http.StatusAccepted, view)
		default:
			http.NotFound(w, r)
		}
		return
	}

	var spec workflow.Spec
	if !decodeWorkflowBody(body, &spec) {
		writeJSONError(w, http.StatusBadRequest, "expected one workflow JSON object with known fields")
		return
	}
	view, err := service.Start(r.Context(), spec)
	if err != nil {
		writeWorkflowError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, view)
}

// The response must not include provider diagnostics, prompt fragments or
// paths from the profile's history store, even when the host wraps an error.
func writeWorkflowError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, core.ErrWorkflowNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "workflow not found", "code": "workflow_not_found"})
	case errors.Is(err, core.ErrWorkflowBusy):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "duplicate workflow or full queue", "code": "workflow_busy"})
	case errors.Is(err, core.ErrWorkflowPause):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "workflow cannot be paused", "code": "workflow_not_pausable"})
	case errors.Is(err, core.ErrWorkflowResume):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "workflow cannot be resumed", "code": "workflow_not_resumable"})
	case errors.Is(err, core.ErrWorkflowInvalid):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid workflow specification", "code": "workflow_invalid"})
	case errors.Is(err, core.ErrRepoNotFound):
		writeWorkspaceError(w, http.StatusNotFound, core.ErrRepoNotFound)
	default:
		writeJSONError(w, http.StatusInternalServerError, "workflow operation failed")
	}
}
