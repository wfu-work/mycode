package storage

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"mycode/internal/config"
)

func TestTailCacheRollbackColdRepairAndTruncation(t *testing.T) {
	path, p := profile(t)
	w := NewWriter(path, 0)
	defer w.Close()
	rows := []config.SavedMessage{{ID: "a", Text: "first"}, {ID: "b", Text: "middle"}, {ID: "c", Text: "last"}}
	p.Threads[0].Messages = rows
	if err := w.Commit(p, nil); err != nil {
		t.Fatal(err)
	}
	setTail := func(start int, msgs ...config.SavedMessage) error {
		p.Threads[0].History = &config.DeferredHistory{Count: start}
		p.Threads[0].Messages = nil
		return w.Commit(p, Transcripts{"one": msgs})
	}
	check := func() {
		t.Helper()
		saved, err := Load(path)
		if err != nil || !reflect.DeepEqual(saved.Threads[0].Messages, rows) {
			t.Fatalf("transcript mismatch: %v", err)
		}
	}
	// Roll back after staging the first changed row.
	if err := setTail(1, config.SavedMessage{ID: "b", Text: "tentative"}, config.SavedMessage{ID: "bad", Questions: json.RawMessage("{")}); err == nil {
		t.Fatal("invalid payload accepted")
	}
	if len(w.cache) != 0 || w.cacheBytes != 0 {
		t.Fatal("tentative cache survived rollback")
	}
	check()
	rows[2].Text = "cold retry"
	if err := setTail(2, rows[2]); err != nil {
		t.Fatal(err)
	}
	check()
	if len(w.cache["one"].rows) != 1 {
		t.Fatal("tail cache not rebuilt")
	}
	rows[2].Text = "warm edit"
	if err := setTail(2, rows[2]); err != nil {
		t.Fatal(err)
	}
	check()
	if err := setTail(5, rows[2]); err == nil {
		t.Fatal("missing prefix accepted")
	}
	rows = rows[:2]
	if err := setTail(2); err != nil {
		t.Fatal(err)
	}
	check()
	rows = append(rows, config.SavedMessage{ID: "d", Text: "replacement"})
	if err := setTail(2, rows[2]); err != nil {
		t.Fatal(err)
	}
	check()
}

func TestTailCacheBudget(t *testing.T) {
	w := Writer{}
	for _, id := range []string{"one", "two"} {
		w.cacheRows(id, rowCache{size: cacheLimit/2 + 1})
	}
	if w.cacheBytes > cacheLimit || len(w.cache) != 1 || w.cache["two"].size == 0 {
		t.Fatal("cache exceeded shared budget")
	}
}

func TestLargeWorkspaceOutsideBudget(t *testing.T) {
	path, p := profile(t)
	w := NewWriter(path, 0)
	defer w.Close()
	rows := make([]config.SavedMessage, 129)
	detail := strings.Repeat("x", 132*1024)
	for i := range rows {
		rows[i] = config.SavedMessage{ID: fmt.Sprint("m-", i), Text: "row", Tools: []config.SavedToolItem{{ID: fmt.Sprint("tool-", i), Detail: detail}}}
	}
	p.Threads[0].Messages = rows
	if err := w.Commit(p, nil); err != nil {
		t.Fatal(err)
	}
	if w.cacheBytes > cacheLimit {
		t.Fatal("oversize was cached")
	}
	p.Threads[0].Messages = nil
	p.Threads[0].History = &config.DeferredHistory{Count: 128}
	rows[128].Text = "edited"
	if err := w.Commit(p, Transcripts{"one": rows[128:]}); err != nil {
		t.Fatal(err)
	}
	assertMissing(t, path)
	assertMissing(t, filepath.Join(filepath.Dir(path), "threads"))
	rows[1].Text = "edited early"
	if err := w.CommitEdits(p, nil, MessagePatches{"one": {1: rows[1]}}); err != nil {
		t.Fatal(err)
	}
	saved, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	got := saved.Threads[0].Messages
	if len(got) != len(rows) {
		t.Fatal("wrong number of rows")
	}
	for i, m := range got {
		if m.ID != rows[i].ID || m.Text != rows[i].Text || len(m.Tools) != 1 || m.Tools[0].Detail != detail {
			t.Fatalf("row %d corrupted", i)
		}
	}
}
