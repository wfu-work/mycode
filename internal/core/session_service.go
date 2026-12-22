package core

import (
	"context"
	"slices"
	"strings"

	"mycode/internal/config"
	"mycode/internal/contract/plugin"
	"mycode/internal/contract/task"
	"mycode/internal/storage"
)

// SessionService owns read semantics for HTTP details, task summaries and
// session.read plugins. Capture only visits resident state while its host
// holds the engine lock or is on the UI thread. Database reads and the final
// projections happen after Capture returns.
type SessionService struct {
	Capture func(context.Context, SessionQuery) (SessionCapture, error)
}

type SessionView uint8

const (
	SessionDetail SessionView = iota
	SessionTask
	SessionTelemetry
	SessionResource
)

// SessionQuery is immutable for the duration of a capture. Only plugin
// requests allow falling back to the active or first session.
type SessionQuery struct {
	ID            string
	View          SessionView
	limit         int
	before        string
	messageID     string
	OmitDiffLines bool
}

// SessionCapture holds the detached page and the path from the same host
// snapshot. An empty workspace returns a zero capture for telemetry.
type SessionCapture struct {
	thread  Thread
	path    string
	page    MessagePage
	running int
}

// SelectSession scans headers without projecting any messages. Remote reads
// require an exact ID. Only telemetry needs a total over all running threads.
func SelectSession[T any](q SessionQuery, threads []*T, active string, header func(*T) (id string, running bool)) (*T, int) {
	if q.View != SessionTelemetry {
		for _, th := range threads {
			if th != nil {
				if id, _ := header(th); id == q.ID {
					return th, 0
				}
			}
		}
		return nil, 0
	}
	var first, current, requested *T
	want := strings.TrimSpace(q.ID)
	active = strings.TrimSpace(active)
	running := 0
	for _, th := range threads {
		if th == nil {
			continue
		}
		id, busy := header(th)
		if first == nil {
			first = th
		}
		if busy {
			running++
		}
		if want != "" && id == want {
			requested = th
		}
		if active != "" && id == active {
			current = th
		}
	}
	if requested != nil {
		return requested, running
	}
	if current != nil {
		return current, running
	}
	return first, running
}

// Page determines the only live messages the adapter needs to copy.
func (q SessionQuery) Page(history *config.DeferredHistory, count int, idAt func(int) string) MessagePage {
	if q.View == SessionResource {
		// The newest resident copy takes precedence, including unsaved edits.
		if q.messageID != "" {
			for i := count - 1; i >= 0; i-- {
				if idAt(i) == q.messageID {
					return MessagePage{Start: i, End: i + 1}
				}
			}
		}
		if history != nil {
			return MessagePage{prefix: history.Count}
		}
		return MessagePage{}
	}
	return PlanMessagePage(history, count, q.limit, q.before, idAt)
}

func (s SessionService) read(ctx context.Context, q SessionQuery) (SessionCapture, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return SessionCapture{}, err
	}
	c, err := s.Capture(ctx, q)
	if err != nil {
		return SessionCapture{}, err
	}
	if err := ctx.Err(); err != nil {
		return SessionCapture{}, err
	}
	if c.thread.ID == "" {
		if q.View == SessionTelemetry {
			return c, nil
		}
		return SessionCapture{}, ErrThreadNotFound
	}
	c.thread.ProfilePath = c.path
	if q.View == SessionResource {
		if q.messageID == "" || len(c.thread.Messages) > 0 {
			return c, nil
		}
		if c.page.prefix > 0 {
			row, found, err := storage.ReadMessage(ctx, c.path, q.ID, q.messageID, c.page.prefix)
			if err != nil {
				return c, err
			}
			if found {
				c.thread.Messages = []Message{HydrateSavedMessage(row)}
				return c, nil
			}
		}
		return c, ErrThreadNotFound
	}
	err = c.page.complete(ctx, c.path, &c.thread, q.View == SessionDetail)
	return c, err
}

// MessageByID captures the worktree and one message. An empty messageID
// selects just the worktree for workspace file requests.
func (s SessionService) MessageByID(ctx context.Context, id, messageID string) (Thread, error) {
	c, err := s.read(ctx, SessionQuery{ID: id, View: SessionResource, messageID: messageID})
	if err != nil {
		return Thread{}, err
	}
	return c.thread, nil
}

func (s SessionService) ThreadPage(ctx context.Context, id string, limit int, before string) (Thread, error) {
	return s.Detail(ctx, id, limit, before, false)
}

func (s SessionService) Detail(ctx context.Context, id string, limit int, before string, omitDiffLines bool) (Thread, error) {
	c, err := s.read(ctx, SessionQuery{ID: id, View: SessionDetail, limit: limit, before: before, OmitDiffLines: omitDiffLines})
	if err != nil {
		return Thread{}, err
	}
	return c.thread, nil
}

func (s SessionService) ExecutionTask(ctx context.Context, id string) (task.Task, error) {
	c, err := s.read(ctx, SessionQuery{ID: id, View: SessionTask})
	if err != nil {
		return task.Task{}, err
	}
	return BuildTask(&c.thread), nil
}

func (s SessionService) Snapshot(ctx context.Context, id string) (*plugin.SessionSnapshot, error) {
	c, err := s.read(ctx, SessionQuery{ID: id, View: SessionTelemetry})
	if err != nil {
		return nil, err
	}
	return c.ResidentSnapshot(), nil
}

// ResidentSnapshot projects only the messages already in this capture.
// Call SessionService.Snapshot to include deferred history outside the UI.
func (c *SessionCapture) ResidentSnapshot() *plugin.SessionSnapshot {
	if c.thread.ID == "" {
		return &plugin.SessionSnapshot{RunningThreads: c.running}
	}
	return buildSessionSnapshot(&c.thread, c.running)
}

// Sessions binds the shared reader to this engine's lock and current profile.
func (e *Engine) Sessions() SessionService {
	return SessionService{Capture: e.captureSession}
}

func sessionHeader(t *Thread) (string, bool) { return t.ID, t.Status == "running" }

func (e *Engine) captureSession(_ context.Context, q SessionQuery) (SessionCapture, error) {
	e.mu.RLock()
	t, running := SelectSession(q, e.threads, "", sessionHeader)
	if t == nil {
		e.mu.RUnlock()
		return SessionCapture{}, nil
	}
	page := q.Page(t.History, len(t.Messages), func(i int) string { return t.Messages[i].ID })
	if q.View == SessionResource {
		th := Thread{ID: t.ID, WorktreePath: t.WorktreePath}
		if page.End > page.Start {
			m := t.Messages[page.Start]
			th.Messages = []Message{{
				ID: m.ID, Role: m.Role, Text: m.Text, FinishedAt: m.FinishedAt,
				Tools: slices.Clone(m.Tools), ImageFiles: slices.Clone(m.ImageFiles), ImageAttachments: slices.Clone(m.ImageAttachments),
			}}
		}
		e.mu.RUnlock()
		return CaptureSession(th, e.prefsPath, page, 0), nil
	}
	view := *t
	if q.OmitDiffLines {
		view.Diffs = slices.Clone(t.Diffs)
		for i := range view.Diffs {
			d := &view.Diffs[i]
			if len(d.Lines) > 0 {
				d.TotalLines = max(d.TotalLines, len(d.Lines))
				d.Truncated = true
				d.Lines = nil
			}
		}
	}
	view.Messages = t.Messages[page.Start:page.End]
	var th Thread
	if q.View != SessionDetail {
		// Raw activities include reasoning bytes used by telemetry. Remote
		// presentation folds those activities into the timeline instead.
		th = view
		th.Messages = slices.Clone(view.Messages)
		th.Diffs = nil
		th.queue = slices.Clone(view.queue)
		th.QueuedMessages = slices.Clone(view.QueuedMessages)
		for i := range th.Messages {
			m := &th.Messages[i]
			m.Tools = slices.Clone(m.Tools)
			m.PlanSteps = slices.Clone(m.PlanSteps)
			m.ReasoningSteps = slices.Clone(m.ReasoningSteps)
		}
	} else if page.End == len(t.Messages) {
		th = e.threadDetailLocked(&view)
	} else {
		// A historical page cannot contain the active text question.
		th = cloneThread(&view, true)
	}
	capture := CaptureSession(th, e.prefsPath, page, running)
	var agents AgentService
	if q.View != SessionDetail && th.Model == "" && th.Provider != "" {
		agents = e.agentsLocked()
	}
	e.mu.RUnlock()
	// Legacy sessions may have no model label. Match the desktop's provider
	// label for statistics without consulting a plugin under the engine lock.
	if agents.Registry != nil {
		capture.thread.Model = agents.ModelLabel(NormalizeProvider(th.Provider), th.ModelID, "")
	}
	return capture, nil
}

// CaptureSession freezes mutable usage before the host owner is released.
// Streaming updates can replace individual usage steps in place.
func CaptureSession(th Thread, path string, page MessagePage, running int) SessionCapture {
	for i := range th.Messages {
		m := &th.Messages[i]
		if m.Usage != nil {
			usage := *m.Usage
			m.Usage = &usage
		}
		m.UsageSteps = slices.Clone(m.UsageSteps)
	}
	return SessionCapture{thread: th, path: path, page: page, running: running}
}
