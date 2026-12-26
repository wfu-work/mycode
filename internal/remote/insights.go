package remote

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"mycode/internal/core"
)

type activityReader interface {
	SessionActivity(context.Context) ([]string, core.ProcessSample, error)
}

func (s *Server) activity(ctx context.Context) ([]string, core.ProcessSample, error) {
	if h, ok := s.engine.(activityReader); ok {
		return h.SessionActivity(ctx)
	}
	p := core.SampleProcess()
	var ids []string
	for _, th := range s.engine.Snapshot().Threads {
		ids = append(ids, th.ID)
		p.Count(th.Status == "running", th.Status == "waiting", len(th.QueuedMessages))
	}
	return ids, p, ctx.Err()
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	h, ok := s.engine.(sessionReader)
	if !ok {
		writeJSONError(w, 501, "search unavailable")
		return
	}
	var in struct {
		Query string `json:"query"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if decodeJSON(w, r, &in) != nil || strings.TrimSpace(in.Query) == "" || utf8.RuneCountInString(in.Query) > 128 {
		writeJSONError(w, 400, "invalid search query")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	ids, _, err := s.activity(ctx)
	if err != nil {
		writeJSONError(w, 503, "workspace unavailable")
		return
	}
	hits, err := h.Sessions().Search(ctx, ids, in.Query)
	if err != nil {
		writeJSONError(w, 503, "search unavailable")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, hits)
}

func (s *Server) handleDiagnostics(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	_, p, err := s.activity(r.Context())
	if err != nil {
		writeJSONError(w, 503, "workspace unavailable")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, p)
}

type projectNotes interface {
	ProjectNote(context.Context, string, *core.MemoryEdit) (string, error)
}

func (s *Server) handleMemory(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	h, ok := s.engine.(projectNotes)
	if !ok {
		writeJSONError(w, 501, "memory unavailable")
		return
	}
	var edit *core.MemoryEdit
	if r.Method == http.MethodPut {
		var body struct {
			Previous *string `json:"previous"`
			Text     *string `json:"text"`
		}
		r.Body = http.MaxBytesReader(w, r.Body, 65536)
		if decodeJSON(w, r, &body) != nil || body.Text == nil || body.Previous == nil {
			writeJSONError(w, 400, "invalid note")
			return
		}
		edit = &core.MemoryEdit{Previous: *body.Previous, Text: *body.Text}
	}
	note, err := h.ProjectNote(r.Context(), r.PathValue("id"), edit)
	if err != nil {
		status := 500
		switch {
		case errors.Is(err, core.ErrMemoryConflict):
			status = 409
		case errors.Is(err, core.ErrMemoryInvalid):
			status = 400
		case errors.Is(err, core.ErrRepoNotFound):
			status = 404
		}
		writeJSONError(w, status, "project memory unavailable")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]string{"text": note})
}

func (s *Server) handleSessionInsights(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	w.Header().Set("Cache-Control", "no-store")
	var in core.InsightCommand
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if decodeJSON(w, r, &in) != nil {
		writeJSONError(w, 400, "invalid_insights")
		return
	}
	page, err := core.SessionInsights(r.Context(), s.engine, r.PathValue("id"), in)
	switch {
	case err == nil:
		writeJSON(w, 200, page)
	case errors.Is(err, core.ErrPreviewChanged):
		writeJSONError(w, 409, "preview_changed")
	case errors.Is(err, core.ErrThreadNotFound):
		writeJSONError(w, 404, "thread_missing")
	case errors.Is(err, core.ErrProjectAssist):
		writeJSONError(w, 502, "assist_failed")
	default:
		writeJSONError(w, 400, "insights_unavailable")
	}
}
