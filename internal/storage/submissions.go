package storage

import (
	"context"
	"database/sql"
	"errors"
	"sync"
)

// Receipt deliberately excludes message text, attachments and agent output.
// The host allocates both IDs before attempting any external side effect.
type Receipt struct {
	Digest, ThreadID, RunID, State string
}

// Receipts uses the profile database. The zero path is reserved for ephemeral
// workspaces (including headless test hosts).
type Receipts struct {
	mu     sync.Mutex
	memory map[string]Receipt
}

const receiptSchema = `CREATE TABLE IF NOT EXISTS submission_receipts (
 request_key TEXT PRIMARY KEY,
 digest TEXT NOT NULL,
 thread_id TEXT NOT NULL,
 run_id TEXT NOT NULL,
 state TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS submission_pending ON submission_receipts(thread_id)
 WHERE state IN ('creating','pending');`

// Run inside the session commit. Only live reservations are indexed. A new
// session can be saved before its prompt. A queued turn is stored on the last
// transcript record until dispatch. No runner outcome is inferred here.
const checkpointReceipts = `UPDATE submission_receipts AS r SET state='recorded'
 WHERE state IN ('creating','pending') AND CASE WHEN state='creating'
 THEN EXISTS(SELECT 1 FROM sessions WHERE id=r.thread_id)
 ELSE EXISTS(SELECT 1 FROM session_messages WHERE session_id=r.thread_id AND message_id=r.run_id)
   OR EXISTS(SELECT 1 FROM json_each(
       (SELECT CAST(payload AS TEXT) FROM session_messages WHERE session_id=r.thread_id ORDER BY ordinal DESC LIMIT 1),
       '$.queue') AS q WHERE json_extract(q.value,'$.id')=r.run_id)
 END`

func (r *Receipts) Claim(path, key string, next Receipt) (Receipt, bool, error) {
	if path == "" {
		r.mu.Lock()
		defer r.mu.Unlock()
		if prev, ok := r.memory[key]; ok {
			return prev, false, nil
		}
		if r.memory == nil {
			r.memory = make(map[string]Receipt)
		}
		r.memory[key] = next
		return next, true, nil
	}
	db, err := open(path)
	if err != nil {
		return Receipt{}, false, err
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return Receipt{}, false, err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(receiptSchema); err != nil {
		return Receipt{}, false, err
	}
	res, err := tx.Exec("INSERT OR IGNORE INTO submission_receipts VALUES(?,?,?,?,?)", key, next.Digest, next.ThreadID, next.RunID, next.State)
	if err != nil {
		return Receipt{}, false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Receipt{}, false, err
	}
	if n == 0 {
		err = tx.QueryRow("SELECT digest,thread_id,run_id,state FROM submission_receipts WHERE request_key=?", key).Scan(&next.Digest, &next.ThreadID, &next.RunID, &next.State)
		if err != nil {
			return Receipt{}, false, err
		}
	}
	return next, n == 1, tx.Commit()
}

// Finish releases only definite pre-commit rejections. An uncertain outcome
// retains its reservation even if the process dies before acknowledgement.
func (r *Receipts) Finish(path, key string, v Receipt) error {
	if path == "" {
		r.mu.Lock()
		defer r.mu.Unlock()
		if v.State == "" {
			delete(r.memory, key)
		} else {
			r.memory[key] = v
		}
		return nil
	}
	db, err := open(path)
	if err != nil {
		return err
	}
	defer db.Close()
	if v.State == "" {
		_, err = db.Exec("DELETE FROM submission_receipts WHERE request_key=? AND digest=? AND state IN ('pending','creating')", key, v.Digest)
		return err
	}
	res, err := db.Exec("UPDATE submission_receipts SET state=?, thread_id=?, run_id=? WHERE request_key=? AND digest=? AND state IN ('creating','pending','recorded')", v.State, v.ThreadID, v.RunID, key, v.Digest)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n != 1 {
		return errors.New("submission reservation lost")
	}
	return err
}

// Lookup never claims a key or starts a runner.
func (r *Receipts) Lookup(ctx context.Context, path, key string) (Receipt, bool, error) {
	if path == "" {
		r.mu.Lock()
		defer r.mu.Unlock()
		v, ok := r.memory[key]
		return v, ok, nil
	}
	db, release, err := acquireReadDB(path)
	if err != nil {
		return Receipt{}, false, err
	}
	defer release()
	var v Receipt
	err = db.QueryRowContext(ctx, "SELECT thread_id,run_id,state FROM submission_receipts WHERE request_key=?", key).Scan(&v.ThreadID, &v.RunID, &v.State)
	if errors.Is(err, sql.ErrNoRows) {
		return Receipt{}, false, nil
	}
	return v, err == nil, err
}
