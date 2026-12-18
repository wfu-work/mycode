package storage

import (
	"reflect"
	"testing"

	"mycode/internal/config"
)

func TestPatchMessagesAtomicAndOrdered(t *testing.T) {
	path, p := profile(t)
	w := NewWriter(path, 0)
	defer w.Close()
	want := []config.SavedMessage{{ID: "a", Text: "first"}, {ID: "b", Text: "second"}, {ID: "c", Text: "third"}, {ID: "d", Text: "fourth"}}
	p.Threads[0].Messages = want
	if err := w.Commit(p, nil); err != nil {
		t.Fatal(err)
	}
	p.Threads[0].Messages = nil
	verify := func() {
		t.Helper()
		saved, err := Load(path)
		if err != nil || !reflect.DeepEqual(saved.Threads[0].Messages, want) {
			t.Fatalf("wrong message order or content: %v", err)
		}
	}
	if _, err := w.db.Exec("CREATE TABLE touched(pos INTEGER); CREATE TRIGGER log_change AFTER UPDATE ON session_messages BEGIN INSERT INTO touched VALUES(new.ordinal); END;"); err != nil {
		t.Fatal(err)
	}
	want[0].Text = "a much longer result, with brackets [] and quotes \""
	want[2].Text = "x"
	if err := w.CommitEdits(p, nil, MessagePatches{"one": {0: want[0], 2: want[2]}}); err != nil {
		t.Fatal(err)
	}
	verify()
	var count, sum int
	if err := w.db.QueryRow("SELECT count(*),sum(pos) FROM touched").Scan(&count, &sum); err != nil || count != 2 || sum != 2 {
		t.Fatalf("unexpected writes: %d %d %v", count, sum, err)
	}
	p.Threads[0].History = &config.DeferredHistory{Count: 3}
	next := config.SavedMessage{ID: "d", Text: "new tail"}
	for _, bad := range []MessagePatches{
		{"one": {0: {ID: "wrong", Text: "wrong"}}},
		{"one": {3: next}},
		{"one": {-1: want[0]}},
		{"missing": {0: want[0]}},
	} {
		if err := w.CommitEdits(p, Transcripts{"one": {next}}, bad); err == nil {
			t.Fatal("invalid patch was committed")
		}
		verify()
	}
	// A cold retry restores the original value and appends a row atomically.
	want[0].Text = "first"
	want[3] = next
	want = append(want, config.SavedMessage{ID: "e", Text: "append"})
	if err := w.CommitEdits(p, Transcripts{"one": want[3:]}, MessagePatches{"one": {0: want[0]}}); err != nil {
		t.Fatal(err)
	}
	verify()
}
