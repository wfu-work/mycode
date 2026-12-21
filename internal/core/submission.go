package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"

	"mycode/internal/storage"
)

// Submission describes admission, not the eventual outcome of an asynchronous run.
type Submission struct {
	RequestID string `json:"request_id,omitempty"`
	ThreadID  string `json:"thread_id"`
	RunID     string `json:"run_id,omitempty"`
	State     string `json:"state"`
	Replayed  bool   `json:"replayed,omitempty"`
}

var (
	ErrRequestConflict   = errors.New("request_id reused with different input")
	ErrSubmissionPending = errors.New("submission outcome uncertain, refresh the workspace before retrying")
	ErrRequestID         = errors.New("invalid request_id")
)

type submissionKey struct{}

// ReservedIDs never trusts a client-supplied thread or message ID.
func ReservedIDs(ctx context.Context) (string, string) {
	if ctx == nil {
		return "", ""
	}
	v, _ := ctx.Value(submissionKey{}).(storage.Receipt)
	return v.ThreadID, v.RunID
}

// SubmissionHost supplies the profile and durable save barrier for keyed operations.
type SubmissionHost interface {
	SubmissionPath(context.Context) (string, error)
	ConfirmSubmission(context.Context, string) error
}

func (e *Engine) SubmissionPath(context.Context) (string, error) {
	if e.disablePersist {
		return "", nil
	}
	return e.prefsPath, nil
}

// The headless engine checkpoints synchronously before dispatch.
func (e *Engine) ConfirmSubmission(context.Context, string) error { return nil }

// Submissions coordinates REST and RPC admissions for one workspace.
type Submissions struct {
	receipts storage.Receipts
	mu       sync.Mutex
	pending  map[string]chan struct{}
}

// Serialize only competing attempts for one key. Different sessions execute
// concurrently and never hold a database transaction while calling a runner.
func (s *Submissions) acquire(ctx context.Context, key string) (func(), error) {
	for {
		s.mu.Lock()
		if s.pending == nil {
			s.pending = make(map[string]chan struct{})
		}
		ch := s.pending[key]
		if ch == nil {
			ch = make(chan struct{})
			s.pending[key] = ch
			s.mu.Unlock()
			return func() {
				s.mu.Lock()
				delete(s.pending, key)
				close(ch)
				s.mu.Unlock()
			}, nil
		}
		s.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func digest(v any) (string, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

type submitted struct {
	thread  Thread
	message Message
}

func (s *Submissions) Create(ctx context.Context, h WorkspaceBackend, device string, in CreateThreadInput) (Thread, error) {
	out, err := s.submit(ctx, h, device, "create", "", in.RequestID, in, func(ctx context.Context) (submitted, error) {
		th, err := h.CreateThread(ctx, in)
		return submitted{thread: th}, err
	})
	return out.thread, err
}

func (s *Submissions) Handoff(ctx context.Context, h WorkspaceBackend, device, id string, in HandoffInput) (Thread, error) {
	backend, ok := h.(HandoffBackend)
	if !ok {
		return Thread{}, ErrHandoffUnavailable
	}
	out, err := s.submit(ctx, h, device, "handoff", id, in.RequestID, in, func(ctx context.Context) (submitted, error) {
		th, err := backend.CreateHandoff(ctx, id, in)
		return submitted{thread: th}, err
	})
	return out.thread, err
}

func (s *Submissions) Send(ctx context.Context, h WorkspaceBackend, device, id string, in SendMessageInput) (Message, error) {
	out, err := s.submit(ctx, h, device, "message", id, in.RequestID, in, func(ctx context.Context) (submitted, error) {
		m, err := h.SendMessage(ctx, id, in)
		return submitted{message: m}, err
	})
	return out.message, err
}

func (s *Submissions) submit(ctx context.Context, h WorkspaceBackend, device, op, id, request string, input any, run func(context.Context) (submitted, error)) (submitted, error) {
	var path, key string
	var v storage.Receipt
	var err error
	host, _ := h.(SubmissionHost)
	message := op == "message"
	if len(request) > 128 || strings.TrimSpace(request) != request || strings.ContainsAny(request, "\r\n\x00") {
		return submitted{}, ErrRequestID
	}
	if request != "" {
		if host != nil {
			path, err = host.SubmissionPath(ctx)
			if err != nil {
				return submitted{}, err
			}
		}
		key, err = digest([]string{device, op, request})
		if err != nil {
			return submitted{}, err
		}
		release, err := s.acquire(ctx, key)
		if err != nil {
			return submitted{}, err
		}
		defer release()
		hash, err := digest([]any{id, input})
		if err != nil {
			return submitted{}, err
		}
		v = storage.Receipt{Digest: hash, ThreadID: id, RunID: "msg-" + randomHex(16), State: "pending"}
		if !message {
			v.ThreadID = "th-" + randomHex(16)
			v.State = "creating"
		}
		var claimed bool
		v, claimed, err = s.receipts.Claim(path, key, v)
		if err != nil {
			return submitted{}, err
		}
		if !claimed {
			if v.Digest != hash {
				return submitted{}, ErrRequestConflict
			}
			if v.State == "pending" || v.State == "creating" {
				return submitted{}, ErrSubmissionPending
			}
			return replaySubmission(h, v, request, message)
		}
		ctx = context.WithValue(ctx, submissionKey{}, v)
	}
	result, runErr := run(ctx)
	if result.thread.ID == "" && result.message.ID == "" {
		if request != "" && !errors.Is(runErr, context.DeadlineExceeded) && !errors.Is(runErr, context.Canceled) {
			v.State = ""
			if err := s.receipts.Finish(path, key, v); err != nil {
				return submitted{}, err
			}
		}
		return result, runErr
	}
	if host != nil && request != "" {
		if err = host.ConfirmSubmission(ctx, path); err != nil {
			return submitted{}, ErrSubmissionPending
		}
	}
	v.State = "accepted"
	if message {
		v.ThreadID = id
		v.RunID = result.message.ID
	} else {
		v.ThreadID = result.thread.ID
		v.RunID = ""
		if runErr != nil {
			if current, e := h.ThreadByID(v.ThreadID); e == nil {
				result.thread = current
			}
		}
		for _, m := range result.thread.Messages {
			if m.Role == "user" {
				v.RunID = m.ID
				break
			}
		}
		if v.RunID == "" {
			v.State = "created"
		}
	}
	if runErr != nil {
		v.State = "start_failed"
		if v.RunID == "" {
			v.State = "created_only"
		}
	}
	if request != "" {
		if err := s.receipts.Finish(path, key, v); err != nil {
			return submitted{}, ErrSubmissionPending
		}
	}
	result.attach(v, request, false)
	return result, nil
}

func (r *submitted) attach(v storage.Receipt, request string, replay bool) {
	info := &Submission{RequestID: request, ThreadID: v.ThreadID, RunID: v.RunID, State: v.State, Replayed: replay}
	if r.thread.ID != "" {
		r.thread.Submission = info
	} else {
		r.message.Submission = info
	}
}

func replaySubmission(h WorkspaceBackend, v storage.Receipt, request string, message bool) (submitted, error) {
	th, err := h.ThreadByID(v.ThreadID)
	if err != nil {
		if v.State == "recorded" {
			return submitted{}, ErrSubmissionPending
		}
		return submitted{}, err
	}
	result := submitted{thread: th}
	if message {
		result = submitted{message: Message{ID: v.RunID, Role: "user"}}
	}
	found := false
	for _, list := range [][]Message{th.Messages, th.QueuedMessages} {
		for _, m := range list {
			if m.ID == v.RunID && m.Role == "user" {
				found = true
				if message {
					result.message = m
				}
				break
			}
		}
	}
	if v.State == "recorded" {
		if !found && message {
			return submitted{}, ErrSubmissionPending
		}
		if !found {
			v.RunID = ""
		}
		v.State = "unknown"
	}
	result.attach(v, request, true)
	return result, nil
}

// SubmissionScope lets a paired client partition its journal across profile
// switches without transmitting a local path. Ephemeral hosts cannot reconcile
// across a process restart.
func SubmissionScope(ctx context.Context, h WorkspaceBackend, device string) string {
	host, ok := h.(SubmissionHost)
	if !ok {
		return ""
	}
	path, err := host.SubmissionPath(ctx)
	if err != nil || path == "" {
		return ""
	}
	scope, _ := digest([]string{device, path})
	return scope
}

func (s *Submissions) Lookup(ctx context.Context, h WorkspaceBackend, device, op, request string) (Submission, bool, error) {
	if (op != "message" && op != "create" && op != "handoff") || request == "" || len(request) > 128 || strings.TrimSpace(request) != request || strings.ContainsAny(request, "\r\n\x00") {
		return Submission{}, false, ErrRequestID
	}
	var path string
	var err error
	if host, ok := h.(SubmissionHost); ok {
		path, err = host.SubmissionPath(ctx)
		if err != nil {
			return Submission{}, false, err
		}
	}
	key, _ := digest([]string{device, op, request})
	v, ok, err := s.receipts.Lookup(ctx, path, key)
	if err != nil || !ok {
		return Submission{}, false, err
	}
	if v.State == "creating" || v.State == "pending" || v.State == "recorded" {
		return Submission{}, false, ErrSubmissionPending
	}
	return Submission{RequestID: request, ThreadID: v.ThreadID, RunID: v.RunID, State: v.State, Replayed: true}, true, nil
}
