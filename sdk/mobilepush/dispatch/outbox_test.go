package dispatch

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	mp "github.com/wfu/mycode/sdk/mobilepush"
)

func TestOutboxReopenRetryAndCancelWins(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "queue.sqlite")
	reopen := func() *outbox {
		db, err := openOutbox(path)
		if err != nil {
			t.Fatal(err)
		}
		return db
	}
	db := reopen()
	now := time.Now().Truncate(time.Second)
	b := mp.Binding{ID: "binding", Since: now.UnixNano(), Preferences: mp.Preferences{Approvals: true, Finished: true}}
	sub := map[string]mp.Binding{"one": b}
	ap := mp.Reference{Kind: mp.Approval, Thread: "t", Object: "secret-local-reference", At: now}
	run := mp.Reference{Kind: mp.Finished, Thread: "t", Object: "run", Outcome: "succeeded", At: now}
	old := run
	old.Object = "old"
	old.At = now.Add(-time.Second)
	f := mp.Feed{Stream: "s", Seq: 23, Runs: []mp.Reference{run, run, old}, Pending: &[]mp.Reference{ap}}
	if err := db.capture(ctx, f, sub, now); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = reopen()
	defer db.Close()
	if stream, seq, err := db.cursor(); stream != "s" || seq != 23 || err != nil {
		t.Fatal("watermark")
	}
	if _, err := db.lookup(ctx, now, ap.ID(b.ID), "two"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("foreign pairing")
	}
	q, err := db.lookup(ctx, now, ap.ID(b.ID), "one")
	if err != nil {
		t.Fatal(err)
	}
	r, err := db.lookup(ctx, now, run.ID(b.ID), "one")
	if err != nil {
		t.Fatal(err)
	}
	if err = db.record(r, mp.Delivery{Retry: true, After: 42 * time.Second}, now); err != nil {
		t.Fatal(err)
	}
	if err = db.capture(ctx, mp.Feed{Stream: "next", Seq: 1, Pending: &[]mp.Reference{}}, sub, now); err != nil {
		t.Fatal(err)
	}
	if err = db.record(q, mp.Delivery{}, now); err != nil {
		t.Fatal(err)
	}
	cancel, err := db.lookup(ctx, now, "", "")
	if err != nil || cancel.id != q.id || cancel.revision != 2 {
		t.Fatal("lost cancel", err)
	}
	if err = db.record(cancel, mp.Delivery{}, now); err != nil {
		t.Fatal(err)
	}
	if _, err = db.lookup(ctx, now.Add(41*time.Second), "", ""); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("retried too early or duplicated")
	}
	if _, err = db.lookup(ctx, now, ap.ID(b.ID), "one"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("resolved notice accessible")
	}
	after, err := db.lookup(ctx, now.Add(44*time.Second), "", "")
	if err != nil || after.id != r.id || after.attempts != 1 {
		t.Fatal("retry lost")
	}
	if _, err = db.lookup(ctx, now.Add(2*time.Hour), "", ""); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("expired")
	}
}

func TestOutboxDoesNotAdvancePartialBatch(t *testing.T) {
	db, err := openOutbox(filepath.Join(t.TempDir(), "queue.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now()
	if _, err = db.Exec(`CREATE TRIGGER fail_cursor BEFORE INSERT ON cursor BEGIN SELECT RAISE(ABORT,'full'); END`); err != nil {
		t.Fatal(err)
	}
	feed := mp.Feed{Stream: "s", Seq: 8, Runs: []mp.Reference{{Kind: mp.Finished, Thread: "t", Object: "r", At: now, Outcome: "failed"}}}
	if db.capture(t.Context(), feed, map[string]mp.Binding{"p": {ID: "b", Since: 1, Preferences: mp.Preferences{Failures: true}}}, now) == nil {
		t.Fatal("expected failure")
	}
	if _, err = db.lookup(t.Context(), now, "", ""); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("partial insert")
	}
}

func TestExpiredApprovalDoesNotReappearAfterResync(t *testing.T) {
	db, err := openOutbox(filepath.Join(t.TempDir(), "queue.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now()
	targets := map[string]mp.Binding{"p": {ID: "b", Since: 1, Preferences: mp.Preferences{Approvals: true}}}
	feed := mp.Feed{Stream: "s", Pending: &[]mp.Reference{{Kind: mp.Approval, Thread: "t", Object: "ap", At: now}}}
	if err = db.capture(t.Context(), feed, targets, now); err != nil {
		t.Fatal(err)
	}
	if err = db.prune(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if _, err = db.lookup(t.Context(), now, "", ""); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("old binding retained")
	}
	later := now.Add(31 * time.Minute)
	if err = db.capture(t.Context(), feed, targets, later); err != nil {
		t.Fatal(err)
	}
	if _, err = db.lookup(t.Context(), later, "", ""); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("stale approval replayed")
	}
}

func TestDetachedClaimSurvivesCrashAndCannotAcknowledgeNewLease(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "outbox.db")
	first, err := openOutbox(path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	now := time.Now().Truncate(time.Millisecond)
	b := mp.Binding{ID: "binding", Since: now.UnixNano(), Preferences: mp.Preferences{Finished: true}}
	targets := map[string]mp.Binding{"pair": b}
	run := mp.Reference{Kind: mp.Finished, Thread: "thread", Object: "run", Outcome: "succeeded", At: now}
	feed := mp.Feed{Stream: "detached", Seq: 91, Runs: []mp.Reference{run}}
	capture := func() {
		if err := first.captureBatch(ctx, feed, targets, now, true); err != nil {
			t.Fatal(err)
		}
	}
	capture()
	if _, err := first.claim(ctx, now, true); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("implicit opt-in", err)
	}
	b.Preferences.Detached = true
	targets["pair"] = b
	capture()
	if stream, seq, err := first.cursor(); err != nil || stream != "" || seq != 0 {
		t.Fatal("changed gateway cursor")
	}
	if _, err := first.claim(ctx, now, false); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("claimed before journal replay")
	}
	q, err := first.claim(ctx, now, true)
	if err != nil {
		t.Fatal(err)
	}
	capture()
	second, err := openOutbox(path)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if _, err := second.claim(ctx, now.Add(time.Second), true); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("acquired twice")
	}
	at := now.Add(46 * time.Second)
	type result struct {
		n   queuedNotice
		err error
	}
	results := make(chan result, 2)
	for _, db := range []*outbox{first, second} {
		go func() { n, err := db.claim(ctx, at, db == first); results <- result{n, err} }()
	}
	a, c := <-results, <-results
	if a.err != nil {
		a, c = c, a
	}
	if a.err != nil || !errors.Is(c.err, sql.ErrNoRows) || a.n.id != q.id {
		t.Fatal("concurrent claim", a.err, c.err)
	}
	if err := first.record(q, mp.Delivery{}, at); err != nil {
		t.Fatal(err)
	}
	if err := second.record(a.n, mp.Delivery{Retry: true}, at); err != nil {
		t.Fatal(err)
	}
	if n, err := second.claim(ctx, at.Add(4*time.Second), false); err != nil || n.id != q.id || n.attempts != 1 {
		t.Fatal("lease fencing", err)
	}
}

func TestQuestionCancellationIsIndependentOfApproval(t *testing.T) {
	db, err := openOutbox(filepath.Join(t.TempDir(), "outbox.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now()
	b := mp.Binding{ID: "b", Since: now.UnixNano(), Preferences: mp.Preferences{Approvals: true, Questions: true}}
	gate := mp.Reference{Kind: mp.Approval, Thread: "t", Object: "1", At: now.Add(-time.Minute)}
	q := gate
	q.Kind = mp.Question
	for _, pending := range [][]mp.Reference{{gate, q}, {gate}} {
		if err := db.capture(t.Context(), mp.Feed{Stream: "s", Pending: &pending}, map[string]mp.Binding{"p": b}, now); err != nil {
			t.Fatal(err)
		}
	}
	first, err := db.claim(t.Context(), now, false)
	if err != nil || first.id != q.ID(b.ID) || first.revision != 2 {
		t.Fatal("no cancel", err)
	}
	next, err := db.claim(t.Context(), now, false)
	if err != nil || next.id != gate.ID(b.ID) || next.revision != 1 {
		t.Fatal("cancelled different gate", err)
	}
}
