package remote

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/wfu/mycode/sdk/mobilepush"
	"github.com/wfu/mycode/sdk/mobilepush/dispatch"
	"mycode/internal/contract/task"
	"mycode/internal/core"
)

// NewMobileBridgeServer adds two private endpoints to the embedded loopback
// server. The mobile gateway terminates this whole prefix before proxying.
func NewMobileBridgeServer(engine WorkspaceBackend, auth *AuthStore) http.Handler {
	s := NewServer(engine, auth)
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+mobilepush.Prefix+"feed", s.requireAuth(s.pushFeed))
	mux.HandleFunc("GET "+mobilepush.Prefix+"check", s.requireAuth(s.pushCheck))
	mux.Handle("/", s)
	return mux
}

func (s *Server) pushPending(ctx context.Context) ([]mobilepush.Reference, uint64, error) {
	var snap core.Snapshot
	if b, ok := s.engine.(interface {
		PendingSnapshot(context.Context) (core.Snapshot, error)
	}); ok {
		var err error
		snap, err = b.PendingSnapshot(ctx)
		if err != nil {
			return nil, 0, err
		}
	} else {
		snap = s.engine.Snapshot()
	}
	pending := []mobilepush.Reference{}
	for _, ap := range snap.Approvals {
		if ap.ID != "" && ap.ThreadID != "" && ap.Decision == "" {
			pending = append(pending, mobilepush.Reference{Kind: mobilepush.Approval, Thread: ap.ThreadID, Object: ap.ID, At: ap.CreatedAt})
		}
	}
	for _, q := range snap.Questions {
		if q.ID != "" && q.ThreadID != "" && q.MessageID != "" && !q.CreatedAt.IsZero() {
			pending = append(pending, mobilepush.Reference{Kind: mobilepush.Question, Thread: q.ThreadID, Message: q.MessageID, Object: q.ID, At: q.CreatedAt})
		}
	}
	return pending, snap.EventSeq, nil
}

// A legacy hook without a run ID can only be associated with one unambiguous,
// contemporaneous completion. Never substitute the most recent arbitrary run.
func (s *Server) pushRun(ctx context.Context, thread, id string, at time.Time) (mobilepush.Reference, error) {
	var ref mobilepush.Reference
	b, ok := s.engine.(executionBackend)
	if !ok || thread == "" || id == "" && at.IsZero() {
		return ref, nil
	}
	view, err := b.ExecutionTask(ctx, thread)
	if errors.Is(err, core.ErrThreadNotFound) {
		return ref, nil
	}
	if err != nil {
		return ref, err
	}
	for _, r := range view.Runs {
		if r.ID == "" || id != "" && r.ID != id || id == "" && r.FinishedAt.Sub(at).Abs() > 3*time.Second {
			continue
		}
		switch r.Status {
		case task.Succeeded, task.Failed, task.Interrupted:
			if ref.Object != "" {
				return mobilepush.Reference{}, nil
			}
			ref = mobilepush.Reference{Kind: mobilepush.Finished, Thread: thread, Object: r.ID, Outcome: string(r.Status), Message: r.AssistantID, At: r.FinishedAt}
		}
	}
	if ref.Outcome == "succeeded" && ref.Message != "" {
		if pages, ok := s.engine.(core.ThreadPageBackend); ok {
			if th, err := pages.ThreadPage(ctx, thread, 32, ""); err == nil {
				for _, m := range th.Messages {
					if m.ID == ref.Message && m.Role == "assistant" && !m.IsStreaming && (strings.Contains(m.Text, "[") || strings.Contains(strings.ToLower(m.Text), "file://")) {
						ref.Artifact = len(messageFiles(th, m, s.registeredRepoPaths())) > 0
						break
					}
				}
			}
		}
	}
	return ref, nil
}

// A resume reuses the workflow ID. Keep all nine fractional digits so two
// terminal transitions in the same millisecond are distinct on every client.
func workflowReference(ev core.WorkflowFinished) mobilepush.Reference {
	if ev.WorkflowID == "" || ev.FinishedAt.IsZero() {
		return mobilepush.Reference{}
	}
	switch ev.Status {
	case task.Succeeded, task.Failed, task.Interrupted:
		at := ev.FinishedAt.UTC()
		return mobilepush.Reference{Kind: mobilepush.Workflow, WorkflowID: ev.WorkflowID, Object: at.Format(mobilepush.WorkflowTime), At: at, Outcome: string(ev.Status)}
	}
	return mobilepush.Reference{}
}

type pushSource struct{ *Server }

func (s pushSource) Check(ctx context.Context, q mobilepush.Reference) (mobilepush.Reference, error) {
	var ref mobilepush.Reference
	switch q.Kind {
	case mobilepush.Approval, mobilepush.Question:
		pending, _, err := s.pushPending(ctx)
		if err != nil {
			return ref, err
		}
		for _, ap := range pending {
			if ap.Kind == q.Kind && ap.Thread == q.Thread && ap.Object == q.Object {
				return ap, nil
			}
		}
	case mobilepush.Finished:
		run, err := s.pushRun(ctx, q.Thread, q.Object, time.Time{})
		if err != nil || run.Object != "" {
			return run, err
		}
	case mobilepush.Workflow:
		backend, ok := s.engine.(core.WorkflowBackend)
		if !ok {
			break
		}
		service := backend.Workflows()
		if service == nil {
			return ref, mobilepush.Unavailable
		}
		if err := service.WaitReady(ctx); err != nil {
			return ref, err
		}
		view, err := service.Get(q.WorkflowID)
		if err != nil && !errors.Is(err, core.ErrWorkflowNotFound) {
			return ref, err
		}
		live := workflowReference(core.WorkflowFinished{WorkflowID: view.ID, Status: view.Status, FinishedAt: view.FinishedAt})
		if live.WorkflowID == q.WorkflowID && live.Object != "" && live.Object == q.Object {
			return live, nil
		}
	}
	return ref, dispatch.ErrStale
}

func (s *Server) pushCheck(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	q := r.URL.Query()
	key := mobilepush.Reference{Kind: q.Get("kind"), Thread: q.Get("thread_id"), WorkflowID: q.Get("workflow_id"), Object: q.Get("object_id")}
	if key.Subject() == "" || key.Object == "" || (key.Kind != mobilepush.Question && key.Kind != mobilepush.Approval && key.Kind != mobilepush.Finished && key.Kind != mobilepush.Workflow) {
		writeJSONError(w, 400, "invalid_reference")
		return
	}
	ref, err := (pushSource{s}).Check(r.Context(), key)
	if err == dispatch.ErrStale {
		writeJSONError(w, 410, "stale_notice")
		return
	}
	if err != nil {
		writeJSONError(w, 503, "workspace_busy")
		return
	}
	writeJSON(w, 200, ref)
}

func (s *Server) pushFeed(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	q := r.URL.Query()
	stream := q.Get("stream_id")
	since, err := strconv.ParseUint(q.Get("since"), 10, 64)
	if err != nil {
		stream = ""
	}
	feed, err := (pushSource{s}).ReadFeed(r.Context(), stream, since, q.Get("pending") == "1")
	if err != nil {
		writeJSONError(w, 503, "workspace_busy")
		return
	}
	writeJSON(w, 200, feed)
}

func (s pushSource) ReadFeed(ctx context.Context, stream string, since uint64, pending bool) (mobilepush.Feed, error) {
	bus := s.engine.Bus()
	feed := mobilepush.Feed{Stream: bus.StreamID()}
	respond := func(reset, pending bool) (mobilepush.Feed, error) {
		if reset || pending {
			items, seq, err := s.pushPending(ctx)
			if err != nil {
				return mobilepush.Feed{}, err
			}
			feed.Pending = &items
			if reset {
				feed.Seq = seq
				feed.Runs = nil
			}
		}
		return feed, nil
	}
	if stream != feed.Stream {
		return respond(true, true)
	}
	cursor := bus.Watch(&since)
	defer cursor.Close()
	timer := time.NewTimer(8 * time.Second)
	defer timer.Stop()
	buf := make([]core.Event, 128)

	for {
		events, seq, lost := cursor.ReadInto(buf)
		if lost {
			return respond(true, true)
		}
		feed.Seq = seq
		for _, e := range events {
			switch e.Kind {
			case mobilepush.Approval, "approval.resolved", "thread.deleted", "question.updated", "question.resolved", "message.created", "thread.error":
				pending = true
			case mobilepush.Workflow:
				if ev, ok := e.Payload.(core.WorkflowFinished); ok {
					if ref := workflowReference(ev); ref.Object != "" {
						feed.Runs = append(feed.Runs, ref)
					}
				}
			case mobilepush.Finished:
				pending = true
				p, ok := e.Payload.(map[string]string)
				if !ok || p["thread_id"] == "" || p["source"] == "workflow" {
					continue
				}
				ref := mobilepush.Reference{Kind: e.Kind, Thread: p["thread_id"], Object: p["run_id"], Outcome: p["outcome"], At: e.Timestamp}
				switch ref.Outcome {
				case "":
					ref.Outcome = "succeeded"
				case "succeeded", "failed", "interrupted":
				default:
					continue
				}
				if ref.Object == "" {
					resolved, err := s.pushRun(ctx, ref.Thread, "", ref.At)
					if err != nil {
						return mobilepush.Feed{}, err
					}
					if resolved.Object == "" {
						continue
					}
					ref = resolved
				}
				feed.Runs = append(feed.Runs, ref)
			}
		}
		clear(events)
		if pending || len(feed.Runs) > 0 || seq-since >= 128 {
			return respond(false, pending)
		}
		select {
		case <-ctx.Done():
			return mobilepush.Feed{}, ctx.Err()
		case <-timer.C:
			return respond(false, false)
		case <-cursor.Ready():
		}
	}
}
