package mobilepush

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"maps"
	"strconv"
	"time"

	"github.com/wfu-work/mypush-sdk/go/mypush"
)

const (
	Question     = "question.updated"
	Approval     = "approval.requested"
	Finished     = "thread.finished"
	Workflow     = "workflow.finished"
	WorkflowTime = "2006-01-02T15:04:05.000000000Z"
)

type Preferences struct {
	Detached  bool `json:"detached"`
	Questions bool `json:"questions"`
	Approvals bool `json:"approvals"`
	Finished  bool `json:"finished"`
	Workflows bool `json:"workflows"`
	Failures  bool `json:"failures"`
}

func (p Preferences) Allows(kind, outcome string) bool {
	switch kind {
	case Question:
		return p.Questions && outcome == ""
	case Approval:
		return p.Approvals && outcome == ""
	case Workflow:
		return p.Workflows && (outcome == "succeeded" || outcome == "failed" || outcome == "interrupted")
	case Finished:
		switch outcome {
		case "succeeded":
			return p.Finished
		case "failed", "interrupted":
			return p.Failures
		}
	}
	return false
}

// A v1 (test-only) binding never implicitly subscribes to business events.
func (s *Service) Subscribe(pair, id string, p Preferences) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.active(pair)
	if b.ID == "" || id != b.ID {
		return Unbound
	}
	if b.Since > 0 && b.Preferences == p {
		return nil
	}
	b.Preferences = p
	if b.Since == 0 {
		b.Since = s.now().UnixNano()
	}
	next := maps.Clone(s.bindings)
	next[pair] = b
	if err := s.save(next); err != nil {
		return Storage
	}
	if r, ok := s.tests[pair]; ok && r.ID == id {
		r.Binding = b
		s.tests[pair] = r
	}
	return nil
}

// HasSubscriptions also sees a configured but currently disabled center.
// The gateway avoids reading host secrets when no phone opted in.
func (s *Service) HasSubscriptions() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, b := range s.bindings {
		if b.Since > 0 {
			return true
		}
	}
	return false
}

func (s *Service) Subscribers() map[string]Binding {
	s.mu.Lock()
	defer s.mu.Unlock()
	active := make(map[string]Binding)
	for pair := range s.bindings {
		if b := s.active(pair); b.ID != "" && b.Since > 0 {
			active[pair] = b
		}
	}
	return active
}

// Only the loopback bridge and the paired device see these IDs.
type Reference struct {
	Kind       string    `json:"kind"`
	Thread     string    `json:"thread_id,omitempty"`
	WorkflowID string    `json:"workflow_id,omitempty"`
	Object     string    `json:"object_id"`
	Outcome    string    `json:"outcome,omitempty"`
	Artifact   bool      `json:"artifact,omitempty"`
	Message    string    `json:"message_id,omitempty"`
	At         time.Time `json:"at"`
}
type Feed struct {
	Stream  string       `json:"stream_id"`
	Seq     uint64       `json:"seq"`
	Runs    []Reference  `json:"runs,omitempty"`
	Pending *[]Reference `json:"pending,omitempty"` // nil means unchanged, [] clears approvals and questions
}

func hashFields(fields ...string) string {
	h := sha256.New()
	for _, f := range fields {
		h.Write(binary.BigEndian.AppendUint32(nil, uint32(len(f))))
		h.Write([]byte(f))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Subject is the owning workflow for a workflow result, otherwise a thread.
func (r Reference) Subject() string {
	if r.Kind == Workflow {
		return r.WorkflowID
	}
	return r.Thread
}
func (r Reference) ID(binding string) string {
	return hashFields("1", binding, r.Kind, r.Subject(), r.Object)
}
func (r Reference) Deadline() time.Time {
	if r.Kind == Approval || r.Kind == Question {
		return r.At.Add(30 * time.Minute)
	}
	if r.Kind == Workflow {
		return r.At.Add(6 * time.Hour)
	}
	return r.At.Add(2 * time.Hour)
}

type Delivery struct {
	Retry bool
	After time.Duration
	Err   error
}

// Stop business delivery on an unsafe route or invalid credentials until
// the operator changes the center configuration. A stale request cannot
// pause a newly configured client.
func (s *Service) pause(client *mypush.Client, reason Failure) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client == client {
		s.paused = reason
	}
}

func (s *Service) Deliver(ctx context.Context, pair, binding string, r Reference, revision int) Delivery {
	s.mu.Lock()
	if s.paused != "" {
		err := s.paused
		s.mu.Unlock()
		return Delivery{Err: err, Retry: true, After: time.Minute}
	}
	b, client, now := s.active(pair), s.client, s.now()
	s.mu.Unlock()
	cancel := revision == 2 && (r.Kind == Approval || r.Kind == Question)
	if b.ID == "" || b.ID != binding || b.Since == 0 || r.Subject() == "" || r.Object == "" ||
		(!cancel && (revision != 1 || !b.Preferences.Allows(r.Kind, r.Outcome) || r.Kind != Approval && r.Kind != Question && r.At.UnixNano() < b.Since)) {
		return Delivery{Err: Unbound}
	}
	ttl := int(r.Deadline().Sub(now) / time.Second)
	if ttl < 1 || r.At.After(now.Add(time.Second)) {
		return Delivery{Err: Expired}
	}
	op := "show"
	priority := mypush.PriorityHigh
	if cancel {
		op = "cancel"
	}
	if cancel || r.Outcome == "succeeded" {
		priority = mypush.PriorityNormal
	}
	id, rev := r.ID(binding), strconv.Itoa(revision)
	data := map[string]string{"v": "1", "notice_id": id, "binding_id": binding, "op": op, "revision": rev, "expires_at": strconv.FormatInt(r.Deadline().Unix(), 10)}
	if r.Kind != Approval && r.Kind != Question {
		data["outcome"] = r.Outcome
	}
	resp, err := client.Push(ctx, mypush.PushRequest{
		EventID: hashFields("1", id, op, rev), EventType: r.Kind, Target: mypush.Target{DeviceIDs: []string{b.Device}},
		Title: "MyCode", Body: "MyCode", Priority: priority, TTLSec: ttl, Data: data,
	})
	if err != nil {
		var api *mypush.APIError
		if errors.As(err, &api) {
			if api.StatusCode == 401 || api.StatusCode == 403 {
				s.pause(client, Unavailable)
			}
			return Delivery{Retry: api.StatusCode == 429 || api.StatusCode >= 500 || api.StatusCode == 408, After: api.RetryAfter, Err: Unavailable}
		}
		return Delivery{Retry: true, Err: Unavailable}
	}
	if resp.MatchedCount > 1 || resp.WebhookCount != 0 {
		s.pause(client, Unmatched)
	}
	if resp.MatchedCount != 1 || resp.WebhookCount != 0 || resp.MsgID == "" {
		return Delivery{Err: Unmatched}
	}
	return Delivery{}
}
