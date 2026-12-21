package remote

import (
	"errors"
	"net/http"

	"mycode/internal/core"
	"mycode/internal/storage"
)

const (
	workspaceProtocolVersion = "1.0.0"
	maxThreadTail            = 500
)

// Features supplied by the router are available even to a backend without a
// native paged diff implementation. The quota fallback only returns an empty
// list and therefore does not count as provider support.
func (s *Server) handleCapabilities(w http.ResponseWriter, _ *http.Request, dev PairedDevice) {
	_, task := s.engine.(executionBackend)
	_, workflows := s.engine.(core.WorkflowBackend)
	push, _ := s.engine.(interface{ WorkflowPushEnabled() bool })
	directPush := workflows && push != nil && push.WorkflowPushEnabled() && dev.APNSDeviceToken != "" &&
		s.auth.workflowPushTargets()[dev.APNSDeviceToken].ID == dev.ID
	_, queue := s.engine.(queueBackend)
	_, quotas := s.engine.(quotaBackend)
	_, models := s.engine.(core.ModelBackend)
	_, handoff := s.engine.(handoffBackend)
	writeJSON(w, http.StatusOK, map[string]any{
		"protocol_version": workspaceProtocolVersion,
		"capabilities": map[string]bool{
			"task":               task,
			"workflows":          workflows,
			"workflow_resume":    workflows,
			"workflow_pause":     workflows,
			"workflow_events":    workflows && s.engine.Bus() != nil,
			"workflow_apns":      directPush,
			"workflow_queue":     workflows,
			"queue":              queue,
			"quotas":             quotas,
			"models":             models,
			"handoff":            handoff,
			"handoff_preview_id": handoff,
			"message_assets":     true,
			"submission_ids":     true,
			"submission_status":  true,
			"stream_id":          s.engine != nil && s.engine.Bus() != nil,
			"thread_pagination":  true,
			"diff_pagination":    true,
			"event_replay":       s.engine != nil && s.engine.Bus() != nil,
		},
		"limits": map[string]int{
			"max_visualization_bytes": 1 << 20,
			"max_thread_tail":         maxThreadTail,
			"max_diff_page_lines":     core.MaxDiffPageLines,
		},
	})
}

// Stable wire codes must not depend on localized or wrapped error text.
var statusCodes = map[int]string{
	http.StatusBadRequest:            "invalid_request",
	http.StatusUnauthorized:          "unauthorized",
	http.StatusForbidden:             "forbidden",
	http.StatusNotFound:              "not_found",
	http.StatusConflict:              "conflict",
	http.StatusRequestEntityTooLarge: "payload_too_large",
	http.StatusTooManyRequests:       "rate_limited",
	http.StatusUpgradeRequired:       "upgrade_required",
	http.StatusInternalServerError:   "internal_error",
	http.StatusNotImplemented:        "unsupported",
	http.StatusServiceUnavailable:    "unavailable",
}

func writeWorkspaceError(w http.ResponseWriter, status int, err error) {
	var code string
	switch {
	case errors.Is(err, storage.ErrStale):
		status, code = http.StatusConflict, "workspace_stale"
	case errors.Is(err, core.ErrDesktopRunPending):
		code = "desktop_run_pending"
	case errors.Is(err, core.ErrInvalidWorkspaceMode):
		code = "invalid_workspace_mode"
	case errors.Is(err, core.ErrRepoNotFound):
		code = "repo_not_found"
	case errors.Is(err, core.ErrThreadNotFound):
		code = "thread_not_found"
	case errors.Is(err, core.ErrInvalidRetry):
		code = "invalid_retry"
	case errors.Is(err, core.ErrQueueContextLost):
		code = "queue_context_lost"
	case errors.Is(err, core.ErrQueueBusy):
		code = "queue_busy"
	case errors.Is(err, core.ErrQuestionPending):
		code = "question_pending"
	case errors.Is(err, core.ErrQuestionClosed):
		code = "question_closed"
	case errors.Is(err, core.ErrQuestionAnswer):
		code = "invalid_answer"
	case errors.Is(err, core.ErrWorktreeBusy):
		code = "worktree_busy"
	case errors.Is(err, core.ErrRequestID):
		status, code = http.StatusBadRequest, "invalid_request_id"
	case errors.Is(err, core.ErrSubmissionPending):
		status, code = http.StatusConflict, "submission_pending"
	case errors.Is(err, core.ErrRequestConflict):
		status, code = http.StatusConflict, "request_conflict"
	case errors.Is(err, core.ErrPreviewChanged):
		status, code = http.StatusConflict, "handoff_changed"
	case errors.Is(err, core.ErrHandoffBusy):
		status, code = http.StatusConflict, "handoff_busy"
	case errors.Is(err, core.ErrHandoffUnavailable):
		status, code = http.StatusBadRequest, "handoff_unavailable"
	case errors.Is(err, core.ErrHandoffEmpty):
		status, code = http.StatusBadRequest, "handoff_empty"
	case errors.Is(err, core.ErrHandoffInvalid):
		status, code = http.StatusBadRequest, "handoff_invalid"
	default:
		writeJSONError(w, status, err.Error())
		return
	}
	writeJSON(w, status, map[string]string{"error": err.Error(), "code": code})
}
