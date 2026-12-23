// Package storage owns the durable workspace shared by the desktop and daemon.
// SQLite holds settings, session metadata and ordered messages.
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
	"time"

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
PRAGMA user_version=1;`

const schemaVersion = 3

// Each owner keeps one Writer. Commits are serialized.
type Writer struct {
	Artifacts  func(string) []ArtifactSource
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
	db.SetMaxOpenConns(2)
	db.SetMaxIdleConns(1)
	db.SetConnMaxIdleTime(30 * time.Second)
	var version int
	if err = db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != schemaVersion {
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
		case 0, 1, 2:
			err = upgradeSchema(db)
		case schemaVersion:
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

// Load returns defaults for a new profile and rejects damaged databases.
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
		return config.DefaultPreferences(), nil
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
		return initialProfile(tx)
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
	prefs.ApplyTabTitles()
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

// A crash before the first commit can leave an empty database. Never
// overwrite sessions if the workspace revision has gone missing.
func initialProfile(tx *sql.Tx) (config.Preferences, error) {
	var populated bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sessions) OR EXISTS(SELECT 1 FROM session_messages)").Scan(&populated); err != nil {
		return config.Preferences{}, err
	}
	if populated {
		return config.Preferences{}, errors.New("workspace revision missing in populated database")
	}
	return config.DefaultPreferences(), nil
}

func validID(path, id string) bool {
	return path != "" && id != "" && id == strings.TrimSpace(id) && id != "." && id != ".." && !strings.ContainsAny(id, `/\`)
}

type Transcripts map[string][]config.SavedMessage

// Commit replaces the session index and updates only explicitly supplied
// transcripts. A present nil entry clears a transcript. The revision check and
// all mutations share one immediate write transaction.
func (w *Writer) Commit(p config.Preferences, changed Transcripts) error {
	return w.CommitEdits(p, changed, nil)
}

// CommitEdits applies non-overlapping row edits and suffix replacements
// together with the complete session index in the same transaction.
func (w *Writer) CommitEdits(p config.Preferences, changed Transcripts, patches MessagePatches) error {
	return w.commit(p, changed, patches, false)
}

// CommitDelta updates existing headers without changing membership or order.
// New, reordered and removed sessions must use a full index checkpoint.
func (w *Writer) CommitDelta(p config.Preferences, changed Transcripts, patches MessagePatches) error {
	return w.commit(p, changed, patches, true)
}

func (w *Writer) commit(p config.Preferences, changed Transcripts, patches MessagePatches, delta bool) error {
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
		if _, err = db.Exec(receiptSchema + artifactSchema); err != nil {
			db.Close()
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
	if errors.Is(err, sql.ErrNoRows) {
		_, err = initialProfile(tx)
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
	if err = w.writeSessions(tx, w.path, p.Threads, changed, patches, delta); err != nil {
		return err
	}
	if _, err = tx.Exec(checkpointReceipts); err != nil {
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
	return nil
}

func (w *Writer) writeSessions(tx *sql.Tx, path string, threads []config.SavedThread, changed Transcripts, patches MessagePatches, delta bool) error {
	active := make(map[string]bool, len(threads))
	previous := map[string]bool{}
	if !delta {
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
	}
	query := `INSERT INTO sessions(id,ordinal,metadata) VALUES(?,?,?)
 ON CONFLICT(id) DO UPDATE SET ordinal=excluded.ordinal,metadata=excluded.metadata
 WHERE ordinal IS NOT excluded.ordinal OR metadata IS NOT excluded.metadata`
	if delta {
		query = `UPDATE sessions SET metadata=? WHERE id=?`
	}
	setMeta, err := tx.Prepare(query)
	if err != nil {
		return err
	}
	defer setMeta.Close()
	for n, th := range threads {
		if !validID(path, th.ID) || active[th.ID] {
			return fmt.Errorf("invalid or duplicate session ID %q", th.ID)
		}
		active[th.ID] = true
		msgs, update := changed[th.ID]
		if !update && th.Messages != nil {
			msgs, update = th.Messages, true
		}
		limit := -1
		if update {
			limit = 0
			if th.History != nil {
				limit = th.History.Count
			}
		}
		th.Messages = nil
		meta, err := json.Marshal(th)
		if err != nil {
			return err
		}
		var result sql.Result
		if delta {
			result, err = setMeta.Exec(meta, th.ID)
		} else {
			result, err = setMeta.Exec(th.ID, n, meta)
		}
		if err != nil {
			return err
		}
		if delta {
			if count, err := result.RowsAffected(); err != nil || count != 1 {
				return fmt.Errorf("cannot update missing session %q", th.ID)
			}
		}
		if update {
			if err := w.writeMessages(tx, th.ID, limit, msgs); err != nil {
				return err
			}
		}
		if edits := patches[th.ID]; len(edits) > 0 {
			if err := w.patchMessages(tx, th.ID, edits, limit); err != nil {
				return err
			}
		}
		if update || len(patches[th.ID]) > 0 {
			if err := w.archiveArtifacts(tx, th, msgs, patches[th.ID]); err != nil {
				return err
			}
		}
	}
	for id := range patches {
		if !active[id] {
			return fmt.Errorf("patch for unknown session %q", id)
		}
	}
	if delta {
		for id := range changed {
			if !active[id] {
				return fmt.Errorf("unknown edited session %q", id)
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
		}
	}
	return nil
}

// SaveSettings is for one-shot bootstrapping, e.g. relay registration.
func SaveSettings(path string, p config.Preferences) error {
	w := NewWriter(path, p.WorkspaceRevision)
	defer w.Close()
	return w.Commit(p, nil)
}
