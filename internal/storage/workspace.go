// Package storage owns the durable workspace shared by the desktop and daemon.
// SQLite is authoritative. The old JSON layout is a recoverable compatibility
// projection for the CLI, older clients and explicit downgrade exports.
package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/ncruces/go-sqlite3/driver"

	"mycode/internal/config"
)

var ErrStale = errors.New("workspace changed since it was loaded, reopen it before saving")

const schema = `
CREATE TABLE IF NOT EXISTS workspace (
 singleton INTEGER PRIMARY KEY CHECK (singleton=1),
 revision INTEGER NOT NULL,
 settings BLOB NOT NULL
);
CREATE TABLE IF NOT EXISTS sessions (
 id TEXT PRIMARY KEY,
 ordinal INTEGER NOT NULL,
 metadata BLOB NOT NULL,
 messages BLOB
);
CREATE TABLE IF NOT EXISTS mirror_pending (id TEXT PRIMARY KEY);
PRAGMA user_version=1;`

// Each owner keeps one Writer. Commits are serialized, including JSON export.
type Writer struct {
	path       string
	readerKey  string
	closed     bool
	mu         sync.Mutex
	revision   int64
	db         *sql.DB
	cache      map[string]rowCache
	cacheBytes int
}

type sharedReader struct {
	mu      sync.Mutex
	writers int
	inUse   sync.WaitGroup
	db      *sql.DB
}

var (
	sharedReadersMu     sync.Mutex
	sharedReaders       = map[string]*sharedReader{}
	sharedReadOpenCount atomic.Int64
)

func readerPoolKey(path string) string {
	if path == "" {
		return ""
	}
	abs, err := filepath.Abs(databasePath(path))
	if err != nil {
		return filepath.Clean(databasePath(path))
	}
	return abs
}

func registerSharedReader(path string) string {
	key := readerPoolKey(path)
	if key == "" {
		return ""
	}
	sharedReadersMu.Lock()
	sr := sharedReaders[key]
	if sr == nil {
		sr = &sharedReader{}
		sharedReaders[key] = sr
	}
	sr.writers++
	sharedReadersMu.Unlock()
	return key
}

func unregisterSharedReader(key string) error {
	if key == "" {
		return nil
	}
	sharedReadersMu.Lock()
	sr := sharedReaders[key]
	if sr == nil {
		sharedReadersMu.Unlock()
		return nil
	}
	sr.writers--
	var toClose *sharedReader
	if sr.writers <= 0 {
		delete(sharedReaders, key)
		toClose = sr
	}
	sharedReadersMu.Unlock()
	if toClose != nil {
		toClose.inUse.Wait()
		toClose.mu.Lock()
		db := toClose.db
		toClose.db = nil
		toClose.mu.Unlock()
		if db != nil {
			return db.Close()
		}
	}
	return nil
}

func openReadOnly(path string) (*sql.DB, error) {
	abs, err := filepath.Abs(databasePath(path))
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(abs); err != nil {
		return open(path)
	}
	dsn := "file:" + url.PathEscape(abs) + "?mode=ro&_pragma=busy_timeout(5000)&_pragma=query_only(ON)"
	db, err := driver.Open(dsn)
	if err != nil {
		return open(path)
	}
	db.SetMaxOpenConns(4)
	var version int
	if err = db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 2 {
		_ = db.Close()
		return open(path)
	}
	return db, nil
}

func acquireReadDB(path string) (*sql.DB, func(), error) {
	key := readerPoolKey(path)
	sharedReadersMu.Lock()
	sr := sharedReaders[key]
	if sr != nil && sr.writers > 0 {
		sr.inUse.Add(1)
		sharedReadersMu.Unlock()
		sr.mu.Lock()
		if sr.db == nil {
			db, err := openReadOnly(path)
			if err != nil {
				sr.mu.Unlock()
				sr.inUse.Done()
				return nil, nil, err
			}
			sharedReadOpenCount.Add(1)
			sr.db = db
		}
		db := sr.db
		sr.mu.Unlock()
		return db, sr.inUse.Done, nil
	}
	sharedReadersMu.Unlock()

	db, err := openReadOnly(path)
	if err != nil {
		return nil, nil, err
	}
	return db, func() { _ = db.Close() }, nil
}

func NewWriter(path string, revision int64) *Writer {
	return &Writer{
		path:      path,
		readerKey: registerSharedReader(path),
		revision:  revision,
	}
}

func (w *Writer) Path() string { return w.path }
func (w *Writer) Close() error {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil
	}
	w.closed = true
	w.cache = nil
	w.cacheBytes = 0
	db := w.db
	w.db = nil
	key := w.readerKey
	w.readerKey = ""
	w.mu.Unlock()

	var dbErr error
	if db != nil {
		dbErr = db.Close()
	}
	readErr := unregisterSharedReader(key)
	return errors.Join(dbErr, readErr)
}

func databasePath(path string) string { return path + ".sqlite" }

func open(path string) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(databasePath(path))
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(abs, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = f.Close(); err != nil {
		return nil, err
	}
	// The WASM SQLite VFS uses native filenames. A file:///C:/ URI would
	// incorrectly turn a Windows drive into /C:/. Escape the filename only.
	dsn := "file:" + url.PathEscape(abs) + "?_txlock=immediate&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)"
	db, err := driver.Open(dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	var version int
	if err = db.QueryRow("PRAGMA user_version").Scan(&version); err == nil {
		switch version {
		case 0, 1:
			err = upgradeSchema(db)
		case 2:
		default:
			err = fmt.Errorf("unsupported workspace database version %d", version)
		}
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// Load never treats a damaged database as an empty workspace. Legacy profiles
// remain untouched until a successful first save.
func Load(path string) (config.Preferences, error) {
	return load(path, false)
}

// LoadStartup loads recent messages and summaries for inactive sessions.
// Full Load is retained for explicit export and administrative operations.
func LoadStartup(path string) (config.Preferences, error) { return load(path, true) }

func load(path string, startup bool) (config.Preferences, error) {
	if path == "" {
		return config.DefaultPreferences(), nil
	}
	if _, err := os.Stat(databasePath(path)); os.IsNotExist(err) {
		return config.LoadLegacy(path)
	} else if err != nil {
		return config.Preferences{}, err
	}
	db, err := open(path)
	if err != nil {
		return config.Preferences{}, err
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return config.Preferences{}, err
	}
	defer tx.Rollback()
	var settings []byte
	var rev int64
	err = tx.QueryRow("SELECT revision,settings FROM workspace WHERE singleton=1").Scan(&rev, &settings)
	if errors.Is(err, sql.ErrNoRows) {
		return initialProfile(tx, path)
	}
	if err != nil {
		return config.Preferences{}, err
	}
	prefs, err := config.DecodeIndex(settings)
	if err != nil {
		return prefs, err
	}
	if prefs.WorkspaceRevision != rev {
		return prefs, fmt.Errorf("inconsistent workspace revision")
	}
	// Local settings can still be edited in JSON. Never accept a stale mirror's
	// settings or use its session index to replace the database.
	if raw, readErr := os.ReadFile(path); readErr == nil {
		if local, decodeErr := config.DecodeIndex(raw); decodeErr == nil && local.WorkspaceRevision == rev {
			local.Threads = nil
			local.Repos = prefs.Repos
			prefs = local
		}
	}
	openTabs := make(map[string]bool)
	var visit func(*config.SavedPane)
	visit = func(p *config.SavedPane) {
		if p == nil {
			return
		}
		if p.ActiveTab >= 0 && p.ActiveTab < len(p.Tabs) {
			openTabs[p.Tabs[p.ActiveTab].ThreadID] = true
		}
		visit(p.First)
		visit(p.Second)
	}
	visit(prefs.ChatLayout)
	rows, err := tx.Query(summaryQuery)
	if err != nil {
		return prefs, err
	}
	defer rows.Close()
	var counts []int
	for rows.Next() {
		var id string
		var data []byte
		var count, high int
		var eager bool
		if err := rows.Scan(&id, &data, &count, &high, &eager); err != nil {
			return prefs, err
		}
		var th config.SavedThread
		if err := json.Unmarshal(data, &th); err != nil {
			return prefs, fmt.Errorf("session %s: %w", id, err)
		}
		if th.ID != id || !validID(path, id) {
			return prefs, fmt.Errorf("invalid stored session ID %q", id)
		}
		if startup && count > startupTail && !eager && !openTabs[id] {
			th.History = &config.DeferredHistory{Count: count - startupTail, MaxSequence: high}
		}
		counts = append(counts, count)
		prefs.Threads = append(prefs.Threads, th)
	}
	if err := rows.Err(); err != nil {
		return prefs, err
	}
	for i := range prefs.Threads {
		th := &prefs.Threads[i]
		start := 0
		if h := th.History; h != nil {
			start = h.Count
			h.Usage, err = readRange[config.SavedMessageUsage](context.Background(), tx, th.ID, 0, start)
			if err != nil {
				return prefs, err
			}
		}
		th.Messages, err = readRange[config.SavedMessage](context.Background(), tx, th.ID, start, counts[i])
		if err != nil {
			return prefs, err
		}
	}
	return prefs, nil
}

// A crash before the first commit can leave an empty database. A missing
// workspace row alongside existing sessions is corruption, not an invitation
// to overwrite the database with an older JSON projection.
func initialProfile(tx *sql.Tx, path string) (config.Preferences, error) {
	var populated bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sessions) OR EXISTS(SELECT 1 FROM mirror_pending) OR EXISTS(SELECT 1 FROM session_messages)").Scan(&populated); err != nil {
		return config.Preferences{}, err
	}
	if populated {
		return config.Preferences{}, errors.New("workspace revision missing in populated database")
	}
	return config.LoadLegacy(path)
}

func validID(path, id string) bool {
	return id == strings.TrimSpace(id) && config.ThreadFilePath(path, id) != ""
}

type Transcripts map[string][]config.SavedMessage

// Commit replaces the session index and updates only explicitly supplied
// transcripts. A present nil entry clears a transcript. The revision check and
// all mutations share one immediate write transaction.
func (w *Writer) Commit(p config.Preferences, changed Transcripts) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.path == "" {
		return errors.New("workspace path unavailable")
	}
	if w.db == nil {
		db, err := open(w.path)
		if err != nil {
			return err
		}
		w.db = db
	}
	tx, err := w.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var current int64
	err = tx.QueryRow("SELECT revision FROM workspace WHERE singleton=1").Scan(&current)
	var initial config.Preferences
	if errors.Is(err, sql.ErrNoRows) {
		initial, err = initialProfile(tx, w.path)
		current = initial.WorkspaceRevision
	}
	if err != nil {
		return err
	}
	if current != w.revision {
		return ErrStale
	}
	p.WorkspaceRevision = current + 1
	// An unsuccessful transaction invalidates tentative row comparisons.
	committed := false
	defer func() {
		if !committed {
			w.cache = nil
			w.cacheBytes = 0
		}
	}()
	if err = w.writeSessions(tx, w.path, p.Threads, changed, initial.Threads); err != nil {
		return err
	}
	settings := p
	settings.Threads = nil
	data, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	if _, err = tx.Exec("INSERT OR REPLACE INTO workspace(singleton,revision,settings) VALUES(1,?,?)", p.WorkspaceRevision, data); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	committed = true
	w.revision = p.WorkspaceRevision
	// JSON is recoverable even if the process exits between these transactions.
	// An outstanding projection is repeated on the next successful commit.
	if err = w.mirror(p); err != nil {
		return &MirrorError{err}
	}
	return nil
}

// MirrorError means SQLite has already committed. Do not undo the in-memory
// operation or re-run an agent because an older client's projection failed.
type MirrorError struct{ Err error }

func (e *MirrorError) Error() string {
	return "workspace committed but JSON export pending: " + e.Err.Error()
}
func (e *MirrorError) Unwrap() error { return e.Err }

// Committed reports whether the primary transaction is durable.
func Committed(err error) bool {
	var mirror *MirrorError
	return err == nil || errors.As(err, &mirror)
}

func (w *Writer) writeSessions(tx *sql.Tx, path string, threads []config.SavedThread, changed Transcripts, legacy []config.SavedThread) error {
	active := make(map[string]bool, len(threads))
	previous := map[string]bool{}
	imported := Transcripts{}
	for _, th := range legacy {
		if validID(path, th.ID) {
			previous[th.ID] = true
			if len(th.Messages) > 0 {
				imported[th.ID] = th.Messages
			}
		}
	}
	rows, err := tx.Query("SELECT id FROM sessions")
	if err != nil {
		return err
	}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		previous[id] = true
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	setMeta, err := tx.Prepare(`INSERT INTO sessions(id,ordinal,metadata) VALUES(?,?,?)
 ON CONFLICT(id) DO UPDATE SET ordinal=excluded.ordinal,metadata=excluded.metadata
 WHERE ordinal IS NOT excluded.ordinal OR metadata IS NOT excluded.metadata`)
	if err != nil {
		return err
	}
	defer setMeta.Close()
	mark := func(id string) error {
		_, err := tx.Exec("INSERT OR IGNORE INTO mirror_pending(id) VALUES(?)", id)
		return err
	}
	for n, th := range threads {
		if !validID(path, th.ID) || active[th.ID] {
			return fmt.Errorf("invalid or duplicate session ID %q", th.ID)
		}
		active[th.ID] = true
		msgs, update := changed[th.ID]
		if !update && th.Messages != nil {
			msgs, update = th.Messages, true
		}
		if !update {
			msgs, update = imported[th.ID]
		}
		th.Messages = nil
		meta, err := json.Marshal(th)
		if err != nil {
			return err
		}
		if _, err = setMeta.Exec(th.ID, n, meta); err != nil {
			return err
		}
		if update {
			start := 0
			if th.History != nil {
				start = th.History.Count
			}
			dirty, err := w.writeMessages(tx, th.ID, start, msgs)
			if err != nil {
				return err
			}
			if dirty || (len(imported[th.ID]) > 0 && len(msgs) == 0) {
				if err = mark(th.ID); err != nil {
					return err
				}
			}
		}
	}
	for id := range previous {
		if !active[id] {
			w.cacheBytes -= w.cache[id].size
			delete(w.cache, id)
			if _, err = tx.Exec("DELETE FROM session_messages WHERE session_id=?", id); err != nil {
				return err
			}
			if _, err = tx.Exec("DELETE FROM sessions WHERE id=?", id); err != nil {
				return err
			}
			if err = mark(id); err != nil {
				return err
			}
		}
	}
	return nil
}

func (w *Writer) mirror(p config.Preferences) error {
	tx, err := w.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var current int64
	if err = tx.QueryRow("SELECT revision FROM workspace WHERE singleton=1").Scan(&current); err != nil {
		return err
	}
	if current != p.WorkspaceRevision {
		return ErrStale
	}
	rows, err := tx.Query("SELECT id FROM mirror_pending")
	if err != nil {
		return err
	}
	var pending, remove []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		pending = append(pending, id)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	for _, id := range pending {
		if !validID(w.path, id) {
			return fmt.Errorf("invalid session ID %q", id)
		}
		records, err := w.mirrorRecords(tx, id)
		if err != nil {
			return err
		}
		if len(records) == 0 {
			remove = append(remove, id)
			continue
		}
		if err = config.SaveEncodedThreadMessages(w.path, id, records); err != nil {
			return err
		}
	}
	if err = config.SaveIndex(w.path, p); err != nil {
		return err
	}
	// Delete only owned records after publishing the new index. Never sweep an
	// entire directory using a possibly stale list of IDs.
	for _, id := range remove {
		if err = config.DeleteThreadMessages(w.path, id); err != nil {
			return err
		}
	}
	if _, err = tx.Exec("DELETE FROM mirror_pending"); err != nil {
		return err
	}
	return tx.Commit()
}

// SaveSettings is for one-shot bootstrapping, e.g. relay registration.
func SaveSettings(path string, p config.Preferences) error {
	w := NewWriter(path, p.WorkspaceRevision)
	defer w.Close()
	return w.Commit(p, nil)
}
