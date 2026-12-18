package storage

import (
	"mycode/internal/config"
	"testing"
)

func TestReceiptCheckpointBeforeAcknowledgement(t *testing.T) {
	path, p := profile(t)
	p.Threads[0].Messages[0].Queue = []config.SavedQueuedPrompt{{ID: "queued", Text: "synthetic"}}
	cases := map[string]Receipt{
		"thread":  {ThreadID: "two", State: "creating"},
		"message": {ThreadID: "one", RunID: "message", State: "pending"},
		"queued":  {ThreadID: "one", RunID: "queued", State: "pending"},
		"missing": {ThreadID: "one", RunID: "other", State: "pending"},
	}
	r := new(Receipts)
	for key, v := range cases {
		if _, claimed, err := r.Claim(path, key, v); err != nil || !claimed {
			t.Fatalf("claim %s: %v", key, err)
		}
	}
	w := NewWriter(path, 0)
	if err := w.Commit(p, nil); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	// Restart between saving the workspace and acknowledging the HTTP request.
	r = new(Receipts)
	for key, v := range cases {
		got, claimed, err := r.Claim(path, key, v)
		if key != "missing" {
			v.State = "recorded"
		}
		if err != nil || claimed || got != v {
			t.Errorf("%s: got %+v, claimed=%v, err=%v", key, got, claimed, err)
		}
	}
}
