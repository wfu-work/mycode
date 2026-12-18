package core

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type partialCreationHost struct {
	WorkspaceBackend
	threads  map[string]Thread
	attempts int
}

func (h *partialCreationHost) CreateThread(ctx context.Context, in CreateThreadInput) (Thread, error) {
	h.attempts++
	if in.Prompt == "cancel" {
		return Thread{}, context.Canceled
	}
	id, _ := ReservedIDs(ctx)
	th := Thread{ID: id}
	h.threads[id] = th
	return th, errors.New("first prompt rejected")
}

func (h *partialCreationHost) ThreadByID(id string) (Thread, error) {
	th, ok := h.threads[id]
	if !ok {
		return Thread{}, ErrThreadNotFound
	}
	return th, nil
}

func TestSubmissionAdmissionBoundaries(t *testing.T) {
	var s Submissions
	h := &partialCreationHost{threads: map[string]Thread{}}
	input := CreateThreadInput{RequestID: "operation", Prompt: "new"}
	first, err := s.Create(t.Context(), h, "device1", input)
	if err != nil || first.ID == "" || first.Submission == nil || first.Submission.State != "created_only" || first.Submission.RunID != "" {
		t.Fatalf("partially committed: %+v, %v", first.Submission, err)
	}
	again, err := s.Create(t.Context(), h, "device1", input)
	if err != nil || again.ID != first.ID || again.Submission == nil || !again.Submission.Replayed || h.attempts != 1 {
		t.Fatalf("lost response: %+v, %v", again.Submission, err)
	}
	other, err := s.Create(t.Context(), h, "device2", input)
	if err != nil || other.ID == first.ID || h.attempts != 2 {
		t.Fatalf("different device: %+v, %v", other.Submission, err)
	}
	input.RequestID = strings.Repeat("x", 129)
	if _, err = s.Create(t.Context(), h, "device1", input); !errors.Is(err, ErrRequestID) || h.attempts != 2 {
		t.Fatalf("invalid key: %v", err)
	}
	input.RequestID, input.Prompt = "pending", "cancel"
	if _, err = s.Create(t.Context(), h, "device1", input); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
	if _, err = s.Create(t.Context(), h, "device1", input); !errors.Is(err, ErrSubmissionPending) || h.attempts != 3 {
		t.Fatalf("uncertain submission attempted %d times, error=%v", h.attempts-2, err)
	}
}
