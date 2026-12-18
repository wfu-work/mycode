package storage

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"mycode/internal/config"
)

func TestVisitPrefix(t *testing.T) {
	path, p := profile(t)
	want := []config.SavedMessage{
		{ID: "a", Text: "first", IsUser: true, Usage: &config.SavedUsage{TotalTokens: 7}, Tools: []config.SavedToolItem{{ID: "tool", Images: []string{"saved.png"}}}},
		{ID: "b"},
		{ID: "c", Text: "third"},
	}
	p.Threads[0].Messages = want
	w := NewWriter(path, 0)
	defer w.Close()
	if err := w.Commit(p, nil); err != nil {
		t.Fatal(err)
	}
	var got []config.SavedMessage
	err := VisitPrefix(t.Context(), path, "one", len(want), func(i int, m *config.SavedMessage) {
		if i != len(got) {
			t.Fatalf("out of order at %d", i)
		}
		got = append(got, *m)
	})
	if err != nil || !reflect.DeepEqual(want, got) {
		t.Fatalf("lost values or leaked fields between rows: %v, %#v", err, got)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	err = VisitPrefix(ctx, path, "one", len(want), func(_ int, _ *config.SavedMessage) {
		calls++
		cancel()
	})
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("cancellation: calls=%d error=%v", calls, err)
	}

	// Missing, malformed and sparse transcripts must not become a success
	// after delivering just the first valid message.
	consume := func(int, *config.SavedMessage) {}
	if VisitPrefix(t.Context(), path, "one", 4, consume) == nil || VisitPrefix(t.Context(), path, "../bad", 1, consume) == nil {
		t.Fatal("accepted an incomplete transcript or invalid ID")
	}
	for _, q := range []string{
		"UPDATE session_messages SET payload=x'7b' WHERE session_id='one' AND ordinal=1",
		"DELETE FROM session_messages WHERE session_id='one' AND ordinal=1",
	} {
		if _, err := w.db.Exec(q); err != nil {
			t.Fatal(err)
		}
		if VisitPrefix(t.Context(), path, "one", 3, consume) == nil {
			t.Fatal("accepted corrupt transcript")
		}
		if rows, err := LoadPrefix(t.Context(), path, "one", 3); err == nil || rows != nil {
			t.Fatal("returned partial prefix")
		}
	}
	if rows, err := LoadPrefix(t.Context(), path, "one", 1<<30); err == nil || rows != nil {
		t.Fatal("trusted unverified allocation size")
	}
}
