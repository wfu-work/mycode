package storage

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"mycode/internal/config"
)

func profile(t *testing.T) (string, config.Preferences) {
	t.Helper()
	p := config.DefaultPreferences()
	p.Threads = []config.SavedThread{{ID: "one", Title: "first", Messages: []config.SavedMessage{{ID: "message", Text: "original"}}}, {ID: "two", Title: "empty"}}
	return filepath.Join(t.TempDir(), "preferences.json"), p
}

func TestClaimExclusiveAndReleased(t *testing.T) {
	path, _ := profile(t)
	lock, err := Claim(path)
	if err != nil {
		t.Fatal(err)
	}
	if other, err := Claim(path); err == nil {
		other.Close()
		t.Fatal("two hosts own one profile")
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	other, err := Claim(path)
	if err != nil {
		t.Fatal(err)
	}
	other.Close()
}

func TestSQLiteOnlyWorkspace(t *testing.T) {
	path, p := profile(t)
	// Leave old files in place, even when their revision matches SQLite.
	raw := []byte(`{"workspace_revision":1,"workspace_name":"ignored","threads":[{"id":"old"}]}`)
	backupWrite(t, path, raw)
	thread := filepath.Join(filepath.Dir(path), "threads", "one.json")
	backupWrite(t, thread, []byte("malformed"))
	if got, err := LoadStartup(path); err != nil || len(got.Threads) != 0 || got.WorkspaceName != config.DefaultPreferences().WorkspaceName {
		t.Fatalf("read obsolete JSON: %v", err)
	}
	assertMissing(t, databasePath(path))
	p.WorkspaceName = "database"
	if err := SaveSettings(path, p); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil || got.WorkspaceName != p.WorkspaceName || len(got.Threads) != 2 || got.Threads[0].Messages[0].Text != "original" {
		t.Fatalf("wrong SQLite contents: %v", err)
	}
	got.Threads = nil
	if err := SaveSettings(path, got); err != nil {
		t.Fatal(err)
	}
	if string(backupRead(t, path)) != string(raw) || string(backupRead(t, thread)) != "malformed" {
		t.Fatal("wrote or pruned old files")
	}
}

func TestUpgradeSQLiteV2RetainsMessages(t *testing.T) {
	path, p := profile(t)
	if err := SaveSettings(path, p); err != nil {
		t.Fatal(err)
	}
	db, err := open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE mirror_pending(id TEXT PRIMARY KEY); INSERT INTO mirror_pending VALUES('one'); PRAGMA user_version=2"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil || got.WorkspaceRevision != 1 || len(got.Threads) != 2 || got.Threads[0].Messages[0].Text != "original" {
		t.Fatalf("upgrade lost data: %v", err)
	}
	db, err = open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var version, obsolete int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != schemaVersion {
		t.Fatalf("version %d: %v", version, err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM sqlite_schema WHERE name='mirror_pending'").Scan(&obsolete); err != nil || obsolete != 0 {
		t.Fatalf("obsolete queue: %v", err)
	}
	assertMissing(t, path)
	assertMissing(t, filepath.Join(filepath.Dir(path), "threads"))
}

func TestSQLiteExport(t *testing.T) {
	path, p := profile(t)
	if err := SaveSettings(path, p); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "export")
	if err := Export(path, dir); err != nil {
		t.Fatal(err)
	}
	if err := Export(path, dir); err == nil {
		t.Fatal("overwrote export")
	}
	got, err := Load(filepath.Join(dir, profileName))
	if err != nil || len(got.Threads) != 2 || got.Threads[0].Messages[0].Text != "original" {
		t.Fatalf("bad snapshot: %v", err)
	}
	assertMissing(t, filepath.Join(dir, profileName))
	assertMissing(t, filepath.Join(dir, "threads"))
}

func TestCompetingSnapshots(t *testing.T) {
	path, p := profile(t)
	if err := SaveSettings(path, p); err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{})
	done := make(chan error, 2)
	for _, name := range []string{"first", "second"} {
		go func() {
			w := NewWriter(path, 1)
			defer w.Close()
			<-ready
			next := config.DefaultPreferences()
			next.Threads = []config.SavedThread{{ID: name, Messages: []config.SavedMessage{{ID: "id", Text: name}}}}
			done <- w.Commit(next, nil)
		}()
	}
	close(ready)
	a, b := <-done, <-done
	if !(a == nil && errors.Is(b, ErrStale) || b == nil && errors.Is(a, ErrStale)) {
		t.Fatalf("expected one winner, got %v and %v", a, b)
	}
	saved, err := Load(path)
	if err != nil || saved.WorkspaceRevision != 2 || len(saved.Threads) != 1 || len(saved.Threads[0].Messages) != 1 || saved.Threads[0].Messages[0].Text != saved.Threads[0].ID {
		t.Fatalf("inconsistent workspace: %+v, %v", saved.Threads, err)
	}
}

func TestRollbackRetryAndScopedDeletion(t *testing.T) {
	path, p := profile(t)
	w := NewWriter(path, 0)
	defer w.Close()
	if err := w.Commit(p, nil); err != nil {
		t.Fatal(err)
	}
	p.Threads[0].Title = "new"
	invalid := Transcripts{"one": {{ID: "bad", Questions: json.RawMessage("???")}}}
	if err := w.Commit(p, invalid); err == nil {
		t.Fatal("invalid message committed")
	}
	got, err := Load(path)
	if err != nil || got.WorkspaceRevision != 1 || got.Threads[0].Title != "first" {
		t.Fatalf("partial write: %+v %v", got.Threads, err)
	}
	if err := w.Commit(p, Transcripts{"one": nil}); err != nil {
		t.Fatal(err)
	}
	got, err = Load(path)
	if err != nil || len(got.Threads[0].Messages) != 0 {
		t.Fatalf("failed to clear: %v", err)
	}
	if err := w.Commit(p, nil); err != nil {
		t.Fatal(err)
	}
	p.Threads = p.Threads[1:]
	if err := w.Commit(p, nil); err != nil {
		t.Fatal(err)
	}
	got, err = Load(path)
	if err != nil || len(got.Threads) != 1 || got.Threads[0].ID != "two" {
		t.Fatalf("wrong deletion: %v", err)
	}
}

func TestRefuseCorruptOrNewerWorkspace(t *testing.T) {
	path, p := profile(t)
	backupWrite(t, databasePath(path), []byte("invalid SQLite data"))
	if _, err := Load(path); err == nil {
		t.Fatal("ignored corruption")
	}
	if err := SaveSettings(path, p); err == nil {
		t.Fatal("overwrote damaged database")
	}
	path, _ = profile(t)
	db, err := open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("PRAGMA user_version=99"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if _, err := Load(path); err == nil {
		t.Fatal("ignored future schema")
	}
}

func TestMissingRevisionRejectsPopulatedDatabase(t *testing.T) {
	path, p := profile(t)
	if err := SaveSettings(path, p); err != nil {
		t.Fatal(err)
	}
	db, err := open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("DELETE FROM workspace"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if _, err := Load(path); err == nil {
		t.Fatal("accepted missing revision in populated database")
	}
	if err := SaveSettings(path, p); err == nil {
		t.Fatal("overwrote an inconsistent database")
	}
}

func TestWorkspaceNativePath(t *testing.T) {
	_, prefs := profile(t)
	path := filepath.Join(t.TempDir(), "项目 #1 100% + &", "preferences.json")
	if err := SaveSettings(path, prefs); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(databasePath(path)); err != nil || info.Size() == 0 {
		t.Fatalf("missing database at original path: %v", err)
	}
	got, err := Load(path)
	if err != nil || len(got.Threads) != 2 || len(got.Threads[0].Messages) != 1 || got.Threads[0].Messages[0].Text != "original" {
		t.Fatalf("reopened wrong file: %v", err)
	}
}
