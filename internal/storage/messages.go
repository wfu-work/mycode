package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"

	"mycode/internal/config"
)

// The original index is retained for migration. New writes only touch the
// rows whose ordinal or contents changed. Identical or missing legacy IDs
// remain distinct because an ordinal, not the user-supplied ID, is the key.
const messageSchema = `
CREATE TABLE IF NOT EXISTS session_messages (
 session_id TEXT NOT NULL,
 ordinal INTEGER NOT NULL CHECK (ordinal>=0),
 message_id TEXT NOT NULL,
 payload BLOB NOT NULL,
 high_water INTEGER NOT NULL,
 attention INTEGER NOT NULL,
 usage BLOB,
 PRIMARY KEY(session_id,ordinal)
);
CREATE INDEX IF NOT EXISTS message_cursor ON session_messages(session_id, message_id, ordinal);
CREATE INDEX IF NOT EXISTS message_index ON session_messages(session_id, ordinal, high_water, attention);
CREATE INDEX IF NOT EXISTS usage_index ON session_messages(session_id, ordinal) WHERE usage IS NOT NULL;`

func upgradeSchema(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version == schemaVersion {
		return nil
	}
	if version == 2 {
		return finishUpgrade(tx)
	}
	if version != 0 && version != 1 {
		return fmt.Errorf("unsupported workspace database version %d", version)
	}
	if version == 0 {
		if _, err := tx.Exec(schema); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(messageSchema); err != nil {
		return err
	}
	// Do not clear old blobs until every transcript has been decoded. The
	// version change, rows and clearing the legacy column commit together.
	rows, err := tx.Query("SELECT id FROM sessions WHERE messages IS NOT NULL")
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		var raw []byte
		if err := tx.QueryRow("SELECT messages FROM sessions WHERE id=?", id).Scan(&raw); err != nil {
			return err
		}
		var records []json.RawMessage
		if err := json.Unmarshal(raw, &records); err != nil {
			return fmt.Errorf("migrate session %s: %w", id, err)
		}
		stmt, err := tx.Prepare(upsertMessage)
		if err != nil {
			return err
		}
		for i, record := range records {
			var m config.SavedMessage
			if err = json.Unmarshal(record, &m); err == nil {
				err = putMessage(stmt, id, i, &m, record)
			}
			if err != nil {
				stmt.Close()
				return fmt.Errorf("migrate message %s/%d: %w", id, i, err)
			}
		}
		if err := stmt.Close(); err != nil {
			return err
		}
	}
	if _, err := tx.Exec("UPDATE sessions SET messages=NULL WHERE messages IS NOT NULL"); err != nil {
		return err
	}
	return finishUpgrade(tx)
}

// The queue held only obsolete file export requests. All message changes
// were already durable in the same transaction that enqueued them.
func finishUpgrade(tx *sql.Tx) error {
	if _, err := tx.Exec("DROP TABLE IF EXISTS mirror_pending; PRAGMA user_version=3"); err != nil {
		return err
	}
	return tx.Commit()
}

const upsertMessage = `INSERT INTO session_messages(session_id,ordinal,message_id,payload,high_water,attention,usage)
VALUES(?,?,?,?,?,?,?) ON CONFLICT(session_id,ordinal) DO UPDATE SET
message_id=excluded.message_id,payload=excluded.payload,high_water=excluded.high_water,attention=excluded.attention,usage=excluded.usage
WHERE payload IS NOT excluded.payload`

func sequence(id string) int {
	i := strings.LastIndexByte(id, '-')
	if i < 0 {
		return 0
	}
	n, err := strconv.Atoi(id[i+1:])
	if err != nil {
		return 0
	}
	return max(n, 0)
}

func putMessage(stmt *sql.Stmt, id string, idx int, m *config.SavedMessage, raw []byte) error {
	seq := sequence(m.ID)
	for _, t := range m.Tools {
		seq = max(seq, sequence(t.ID))
	}
	for _, q := range m.Queue {
		seq = max(seq, sequence(q.ID))
	}
	// Recovery, review and PR tracking all inspect historical messages. Keep
	// these threads eager, including when the marker lies outside the tail.
	attention := m.ID == "" || m.BackgroundRun != nil || m.Recovery != nil || m.CreatedPR != nil || len(m.CI) > 0
	for _, a := range m.Approvals {
		if a.Decision == "" {
			attention = true
		}
	}
	var usage any
	if !m.IsUser && (m.Usage != nil || len(m.UsageSteps) > 0) {
		summary := config.SavedMessageUsage{ID: m.ID, StartedAt: m.StartedAt, FinishedAt: m.FinishedAt, Usage: m.Usage, UsageSteps: m.UsageSteps}
		u, err := json.Marshal(summary)
		if err != nil {
			return err
		}
		usage = u
	}
	_, err := stmt.Exec(id, idx, m.ID, raw, seq, attention, usage)
	return err
}

// Keep a bounded, detached comparison cache. Never cache pointers to live UI
// or agent values. Missing entries safely fall back to the SQL equality guard.
type frozenRow struct {
	msg  config.SavedMessage
	size int
}
type rowCache struct {
	start int
	rows  []*frozenRow
	size  int
}

const cacheLimit = 16 << 20

func (w *Writer) cacheRows(id string, next rowCache) {
	old := w.cache[id]
	delete(w.cache, id)
	w.cacheBytes -= old.size
	if next.size == 0 || next.size > cacheLimit {
		return
	}
	if w.cache == nil {
		w.cache = make(map[string]rowCache)
	}
	for key, v := range w.cache {
		if w.cacheBytes+next.size <= cacheLimit {
			break
		}
		delete(w.cache, key)
		w.cacheBytes -= v.size
	}
	w.cache[id] = next
	w.cacheBytes += next.size
}

func (w *Writer) writeMessages(tx *sql.Tx, id string, start int, msgs []config.SavedMessage) error {
	if start < 0 {
		return errors.New("invalid message offset")
	}
	old := w.cache[id]
	if start > old.start+len(old.rows) {
		var n int
		if err := tx.QueryRow("SELECT count(*) FROM session_messages WHERE session_id=? AND ordinal<?", id, start).Scan(&n); err != nil {
			return err
		}
		if n != start {
			return errors.New("incomplete deferred history")
		}
	}
	// A cache entry is only installed after a complete projection of this
	// session. Skip even preparing mutating SQL for identical snapshots.
	unchanged := 0
	if old.start == start {
		for i, prev := range old.rows {
			if i >= len(msgs) || prev == nil || !reflect.DeepEqual(&prev.msg, &msgs[i]) {
				break
			}
			unchanged++
		}
		if unchanged == len(msgs) && unchanged == len(old.rows) && unchanged > 0 {
			return nil
		}
	}
	next := rowCache{start: start, rows: make([]*frozenRow, len(msgs))}
	_, err := tx.Exec("DELETE FROM session_messages WHERE session_id=? AND ordinal>=?", id, start+len(msgs))
	if err != nil {
		return err
	}
	var stmt *sql.Stmt
	for i := range msgs {
		idx := start + i
		if j := idx - old.start; j >= 0 && j < len(old.rows) {
			if prev := old.rows[j]; prev != nil && (i < unchanged || reflect.DeepEqual(&prev.msg, &msgs[i])) {
				next.rows[i] = prev
				next.size += prev.size
				continue
			}
		}
		raw, err := json.Marshal(&msgs[i])
		if err != nil {
			return err
		}
		if stmt == nil {
			stmt, err = tx.Prepare(upsertMessage)
			if err != nil {
				return err
			}
			defer stmt.Close()
		}
		err = putMessage(stmt, id, idx, &msgs[i], raw)
		if err != nil {
			return err
		}
		if next.size+2*len(raw)+1024 <= cacheLimit {
			row := &frozenRow{size: 2*len(raw) + 1024}
			if err := json.Unmarshal(raw, &row.msg); err != nil {
				return err
			}
			next.rows[i] = row
			next.size += row.size
		}
	}
	next.size += len(next.rows) * 8
	w.cacheRows(id, next)
	return nil
}

const startupTail = 8
const summaryQuery = `SELECT s.id,s.metadata,COALESCE(m.total,0),COALESCE(m.high,0),COALESCE(m.eager,0)
 FROM sessions s LEFT JOIN (
 SELECT session_id,MAX(ordinal)+1 total,MAX(high_water) high,MAX(attention) eager
 FROM session_messages INDEXED BY message_index GROUP BY session_id
 ) m ON m.session_id=s.id ORDER BY s.ordinal`

// scanRange validates contiguous messages even when a caller consumes them
// incrementally. Usage summaries, by contrast, are intentionally sparse.
func scanRange(ctx context.Context, tx *sql.Tx, id string, start, end int, usage bool, visit func(int, []byte) error) error {
	if start >= end {
		return nil
	}
	q := "SELECT ordinal,payload FROM session_messages WHERE session_id=? AND ordinal>=? AND ordinal<? ORDER BY ordinal"
	if usage {
		q = "SELECT ordinal,usage FROM session_messages WHERE session_id=? AND ordinal>=? AND ordinal<? AND usage IS NOT NULL ORDER BY ordinal"
	}
	rows, err := tx.QueryContext(ctx, q, id, start, end)
	if err != nil {
		return err
	}
	defer rows.Close()
	var idx int
	var raw sql.RawBytes
	next := start
	for rows.Next() {
		if err := rows.Scan(&idx, &raw); err != nil {
			return err
		}
		if !usage && idx != next {
			return fmt.Errorf("missing message in session %s", id)
		}
		if err := visit(idx, raw); err != nil {
			return fmt.Errorf("transcript %s/%d: %w", id, idx, err)
		}
		next++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if !usage && next != end {
		return fmt.Errorf("incomplete transcript %s", id)
	}
	return nil
}

func readRange[T config.SavedMessage | config.SavedMessageUsage](ctx context.Context, tx *sql.Tx, id string, start, end int) ([]T, error) {
	var zero T
	_, usage := any(zero).(config.SavedMessageUsage)
	var out []T
	if !usage && start < end {
		// A cursor or a corrupt high ordinal is not a safe allocation size.
		// Check large requests against the covering index in the same snapshot.
		if end-start > 16384 {
			var count int
			if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM session_messages WHERE session_id=? AND ordinal>=? AND ordinal<?", id, start, end).Scan(&count); err != nil {
				return nil, err
			}
			if count != end-start {
				return nil, fmt.Errorf("incomplete transcript %s", id)
			}
		}
		out = make([]T, 0, end-start)
	}
	err := scanRange(ctx, tx, id, start, end, usage, func(_ int, raw []byte) error {
		out = append(out, zero)
		return json.Unmarshal(raw, &out[len(out)-1])
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// VisitPrefix streams the immutable prefix from one read transaction. The row
// pointer is reused. Publish the accumulated result only after a nil error.
func VisitPrefix(ctx context.Context, path, id string, count int, visit func(int, *config.SavedMessage)) error {
	if count == 0 {
		return nil
	}
	if !validID(path, id) || count < 0 || visit == nil {
		return errors.New("invalid history request")
	}
	db, release, err := acquireReadDB(path)
	if err != nil {
		return err
	}
	defer release()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var row config.SavedMessage
	return scanRange(ctx, tx, id, 0, count, false, func(idx int, raw []byte) error {
		row = config.SavedMessage{}
		if err := json.Unmarshal(raw, &row); err != nil {
			return err
		}
		visit(idx, &row)
		return ctx.Err()
	})
}

// LoadPrefix reads the immutable portion preceding a live tail. A deleted
// session, a gap or a malformed row fails closed instead of replacing history.
func LoadPrefix(ctx context.Context, path, id string, count int) ([]config.SavedMessage, error) {
	rows, _, err := ReadPage(ctx, path, id, count, count, "")
	return rows, err
}

// ReadPage bounds both SQLite reads and JSON decoding. end is an exclusive
// position in the immutable prefix, optionally reduced by a message cursor.
func ReadPage(ctx context.Context, path, id string, end, limit int, before string) ([]config.SavedMessage, int, error) {
	if end == 0 {
		return nil, 0, nil
	}
	if !validID(path, id) || end < 0 || limit < 0 {
		return nil, 0, errors.New("invalid history request")
	}
	db, release, err := acquireReadDB(path)
	if err != nil {
		return nil, 0, err
	}
	defer release()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback()
	if before != "" {
		var idx int
		err = tx.QueryRowContext(ctx, "SELECT min(ordinal) FROM session_messages WHERE session_id=? AND message_id=? AND ordinal<? GROUP BY message_id", id, before, end).Scan(&idx)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, 0, nil
		}
		if err != nil {
			return nil, 0, err
		}
		end = idx
	}
	start := max(0, end-limit)
	rows, err := readRange[config.SavedMessage](ctx, tx, id, start, end)
	return rows, start, err
}

// ReadMessage selects the newest matching ordinal strictly inside the deferred
// prefix. A stale persisted tail must never shadow or resurrect a live edit.
func ReadMessage(ctx context.Context, path, id, message string, end int) (config.SavedMessage, bool, error) {
	var row config.SavedMessage
	if end <= 0 || message == "" || !validID(path, id) {
		return row, false, nil
	}
	db, release, err := acquireReadDB(path)
	if err != nil {
		return row, false, err
	}
	defer release()
	var data []byte
	err = db.QueryRowContext(ctx, "SELECT payload FROM session_messages WHERE session_id=? AND message_id=? AND ordinal<? ORDER BY ordinal DESC LIMIT 1", id, message, end).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return row, false, nil
	}
	if err != nil {
		return row, false, err
	}
	err = json.Unmarshal(data, &row)
	return row, err == nil && row.ID == message, err
}
