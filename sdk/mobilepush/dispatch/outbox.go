package dispatch

import (
	"context"
	"database/sql"
	"errors"
	"math/rand/v2"
	"net/url"
	"os"
	"path/filepath"
	"time"

	_ "github.com/ncruces/go-sqlite3/driver"
	mp "github.com/wfu/mycode/sdk/mobilepush"
)

type outbox struct{ *sql.DB }

type queuedNotice struct {
	mp.Reference
	id, pair, binding  string
	revision, attempts int
	lease              int64
}

func openOutbox(path string) (*outbox, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = f.Close(); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite3", "file:"+url.PathEscape(path)+"?_pragma=busy_timeout(3000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`
 CREATE TABLE IF NOT EXISTS background(id TEXT PRIMARY KEY, expires INTEGER);
 CREATE TABLE IF NOT EXISTS cursor(id INTEGER PRIMARY KEY,stream TEXT,seq INTEGER);
 CREATE TABLE IF NOT EXISTS notices(
 id TEXT PRIMARY KEY,pair TEXT,binding TEXT,kind TEXT,thread TEXT,object TEXT,outcome TEXT,
 created INTEGER,expires INTEGER,revision INTEGER,attempts INTEGER DEFAULT 0,due INTEGER);
 CREATE INDEX IF NOT EXISTS due_notices ON notices(due) WHERE due>0;
 `)
	if err != nil {
		db.Close()
		return nil, err
	}
	return &outbox{db}, nil
}

// Remove former pairings even if no other subscriber is left to wake a feed.
func (db *outbox) prune(ctx context.Context, targets map[string]mp.Binding) error {
	rows, err := db.QueryContext(ctx, "SELECT DISTINCT pair,binding FROM notices")
	if err != nil {
		return err
	}
	var removed []string
	for rows.Next() {
		var pair, binding string
		if err := rows.Scan(&pair, &binding); err != nil {
			rows.Close()
			return err
		}
		if targets[pair].ID != binding {
			removed = append(removed, binding)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, binding := range removed {
		if _, err = db.ExecContext(ctx, "DELETE FROM notices WHERE binding=?", binding); err != nil {
			return err
		}
	}
	return nil
}

func (db *outbox) cursor() (string, uint64, error) {
	var stream string
	var seq uint64
	err := db.QueryRow("SELECT stream,seq FROM cursor WHERE id=1").Scan(&stream, &seq)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return stream, seq, err
}

// Store the projected records and the exact processed watermark together.
// Approval expiry is anchored to the original request time, even after restart.
func (db *outbox) capture(ctx context.Context, feed mp.Feed, targets map[string]mp.Binding, now time.Time) error {
	return db.captureBatch(ctx, feed, targets, now, false)
}
func (db *outbox) captureBatch(ctx context.Context, feed mp.Feed, targets map[string]mp.Binding, now time.Time, detached bool) error {
	if feed.Stream == "" {
		return errors.New("missing event stream")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("DELETE FROM notices WHERE expires<=?", now.Unix()); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM background WHERE expires<=?", now.Unix()); err != nil {
		return err
	}
	for pair, b := range targets {
		if detached && !b.Preferences.Detached {
			continue
		}
		if b.ID == "" || pair == "" || b.Since == 0 {
			continue
		}
		enqueue := func(ref mp.Reference) error {
			if !b.Preferences.Allows(ref.Kind, ref.Outcome) || ref.Object == "" || ref.Subject() == "" || ref.At.After(now.Add(time.Second)) || !ref.Deadline().After(now) {
				return nil
			}
			_, err := tx.Exec(`INSERT OR IGNORE INTO notices(id,pair,binding,kind,thread,object,outcome,created,expires,revision,due)
 VALUES(?,?,?,?,?,?,?,?,?,1,?)`, ref.ID(b.ID), pair, b.ID, ref.Kind, ref.Subject(), ref.Object, ref.Outcome, ref.At.UnixNano(), ref.Deadline().Unix(), now.UnixMilli())
			if err == nil && detached {
				_, err = tx.Exec("INSERT OR IGNORE INTO background(id,expires) VALUES(?,?)", ref.ID(b.ID), ref.Deadline().Unix())
			}
			return err
		}
		for _, ref := range feed.Runs {
			if (ref.Kind == mp.Finished || ref.Kind == mp.Workflow) && ref.At.UnixNano() >= b.Since {
				if err := enqueue(ref); err != nil {
					return err
				}
			}
		}
		if feed.Pending == nil {
			continue
		}
		live := make(map[string]bool)
		for _, ref := range *feed.Pending {
			if ref.Kind != mp.Approval && ref.Kind != mp.Question {
				continue
			}
			if ref.At.IsZero() {
				continue
			}
			live[ref.ID(b.ID)] = true
			if err := enqueue(ref); err != nil {
				return err
			}
		}
		rows, err := tx.Query("SELECT id FROM notices WHERE pair=? AND binding=? AND kind IN (?,?) AND revision=1", pair, b.ID, mp.Approval, mp.Question)
		if err != nil {
			return err
		}
		var gone []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			if !live[id] {
				gone = append(gone, id)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, id := range gone {
			if _, err := tx.Exec("UPDATE notices SET revision=2,attempts=0,due=? WHERE id=?", now.UnixMilli(), id); err != nil {
				return err
			}
		}
	}
	if detached {
		return tx.Commit()
	}
	if _, err = tx.Exec("INSERT OR REPLACE INTO cursor VALUES(1,?,?)", feed.Stream, feed.Seq); err != nil {
		return err
	}
	return tx.Commit()
}

func (db *outbox) lookup(ctx context.Context, now time.Time, id, pair string) (queuedNotice, error) {
	var q queuedNotice
	var created int64
	query := "SELECT id,pair,binding,kind,thread,object,outcome,created,revision,attempts FROM notices WHERE expires>? AND "
	args := []any{now.Unix()}
	if id != "" {
		query += "id=? AND pair=? AND revision=1"
		args = append(args, id, pair)
	} else {
		query += "due>0 AND due<=? ORDER BY revision DESC,due LIMIT 1"
		args = append(args, now.UnixMilli())
	}
	err := db.QueryRowContext(ctx, query, args...).Scan(&q.id, &q.pair, &q.binding, &q.Kind, &q.Thread, &q.Object, &q.Outcome, &created, &q.revision, &q.attempts)
	if q.Kind == mp.Workflow {
		q.WorkflowID, q.Thread = q.Thread, ""
	}
	q.At = time.Unix(0, created)
	return q, err
}

// A response for an in-flight show must never acknowledge a later cancel.
func (db *outbox) record(q queuedNotice, d mp.Delivery, now time.Time) error {
	var due int64 // 0 accepted, -1 permanently rejected
	if d.Retry {
		delay := time.Second << min(q.attempts, 8)
		due = now.Add(max(delay, d.After) + time.Duration(rand.Int64N(int64(delay)))).UnixMilli()
	} else if d.Err != nil {
		due = -1
	}
	_, err := db.Exec("UPDATE notices SET attempts=attempts+1,due=? WHERE id=? AND revision=? AND (?=0 OR due=?)", due, q.id, q.revision, q.lease, q.lease)
	return err
}

// Claim in one SQLite statement across the desktop plugin and its detached
// runner. The lease expires after crashes. Retries retain the same event ID.
func (db *outbox) claim(ctx context.Context, now time.Time, detached bool) (queuedNotice, error) {
	var q queuedNotice
	var created int64
	q.lease = now.Add(45 * time.Second).UnixMilli()
	// Until replay, the desktop gateway cannot yet validate the result.
	// Give the journal owner first chance, then allow gateway recovery.
	filter := " AND (created<=? OR id NOT IN (SELECT id FROM background))"
	args := []any{q.lease, now.Unix(), now.UnixMilli()}
	if detached {
		filter = " AND id IN (SELECT id FROM background)"
	} else {
		args = append(args, now.Add(-45*time.Second).UnixNano())
	}
	err := db.QueryRowContext(ctx, `UPDATE notices SET due=? WHERE id=(
 SELECT id FROM notices WHERE expires>? AND due>0 AND due<=?`+filter+`
 ORDER BY revision DESC,due LIMIT 1)
 RETURNING id,pair,binding,kind,thread,object,outcome,created,revision,attempts`, args...).Scan(&q.id, &q.pair, &q.binding, &q.Kind, &q.Thread, &q.Object, &q.Outcome, &created, &q.revision, &q.attempts)
	if q.Kind == mp.Workflow {
		q.WorkflowID, q.Thread = q.Thread, ""
	}
	q.At = time.Unix(0, created)
	return q, err
}
