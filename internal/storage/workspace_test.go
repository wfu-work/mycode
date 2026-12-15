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

func TestMigrateAndDowngrade(t *testing.T) {
	for _, form := range []string{"inline", "split"} {
		t.Run(form, func(t *testing.T) {
			path, p := profile(t)
			if form == "split" {
				if err := config.Save(path, p); err != nil {
					t.Fatal(err)
				}
			} else {
				raw, _ := json.Marshal(p)
				if err := os.WriteFile(path, raw, 0600); err != nil {
					t.Fatal(err)
				}
			}
			p, err := Load(path)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(databasePath(path)); !os.IsNotExist(err) {
				t.Fatal("read migrated the profile")
			}
			p.Threads[0].Messages = nil
			w := NewWriter(path, 0)
			defer w.Close()
			if err := w.Commit(p, nil); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(config.ThreadFilePath(path, "one")); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			got, err := Load(path)
			if err != nil || got.WorkspaceRevision != 1 || len(got.Threads) != 2 || len(got.Threads[0].Messages) != 1 || got.Threads[0].Messages[0].Text != "original" {
				t.Fatalf("load after migration: %+v, %v", got.Threads, err)
			}
			dir := filepath.Join(t.TempDir(), "downgrade")
			if err := Export(path, dir); err != nil {
				t.Fatal(err)
			}
			if err := Export(path, dir); !os.IsExist(err) {
				t.Errorf("must refuse existing directory: %v", err)
			}
			exported, err := config.Load(filepath.Join(dir, "preferences.json"))
			if err != nil || exported.WorkspaceRevision != 0 || len(exported.Threads[0].Messages) != 1 {
				t.Fatalf("downgrade: %+v, %v", exported.Threads, err)
			}
		})
	}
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
	for _, read := range []func(string) (config.Preferences, error){Load, config.Load} {
		saved, err := read(path)
		if err != nil || saved.WorkspaceRevision != 2 || len(saved.Threads) != 1 || len(saved.Threads[0].Messages) != 1 || saved.Threads[0].Messages[0].Text != saved.Threads[0].ID {
			t.Fatalf("inconsistent workspace: %+v, %v", saved.Threads, err)
		}
	}
}

func TestRollbackRetryAndScopedDeletion(t *testing.T) {
	path, p := profile(t)
	w := NewWriter(path, 0)
	defer w.Close()
	if err := w.Commit(p, nil); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveThreadMessages(path, "unowned", p.Threads[0].Messages); err != nil {
		t.Fatal(err)
	}
	p.Threads[0].Title = "new"
	invalid := Transcripts{"one": {{ID: "bad", Questions: json.RawMessage("???")}}}
	if err := w.Commit(p, invalid); Committed(err) {
		t.Fatal("invalid message committed")
	}
	got, err := Load(path)
	if err != nil || got.WorkspaceRevision != 1 || got.Threads[0].Title != "first" {
		t.Fatalf("partial write: %+v %v", got.Threads, err)
	}
	if err := w.Commit(p, Transcripts{"one": nil}); err != nil {
		t.Fatal(err)
	}
	if config.HasThreadMessagesFile(path, "one") {
		t.Fatal("cleared history still mirrored")
	}
	if err := w.Commit(p, nil); err != nil {
		t.Fatal(err)
	}
	p.Threads = p.Threads[1:]
	if err := w.Commit(p, nil); err != nil {
		t.Fatal(err)
	}
	if config.HasThreadMessagesFile(path, "one") || !config.HasThreadMessagesFile(path, "unowned") {
		t.Fatal("removed incorrect transcripts")
	}
}

func TestPendingMirrorSurvivesRestart(t *testing.T) {
	path, p := profile(t)
	if err := os.WriteFile(config.ThreadsDir(path), nil, 0600); err != nil {
		t.Fatal(err)
	}
	err := SaveSettings(path, p)
	var pending *MirrorError
	if !errors.As(err, &pending) || !Committed(err) {
		t.Fatalf("missing partial-success signal: %v", err)
	}
	got, err := Load(path)
	if err != nil || got.WorkspaceRevision != 1 || len(got.Threads[0].Messages) != 1 {
		t.Fatalf("lost committed history: %v", err)
	}
	if err := os.Remove(config.ThreadsDir(path)); err != nil {
		t.Fatal(err)
	}
	got.Threads[0].Messages = nil
	if err := SaveSettings(path, got); err != nil {
		t.Fatal(err)
	}
	legacy, err := config.LoadLegacy(path)
	if err != nil || len(legacy.Threads) != 2 || len(legacy.Threads[0].Messages) != 1 {
		t.Fatalf("pending projection not repaired: %v", err)
	}
}

func TestRefuseCorruptOrNewerWorkspace(t *testing.T) {
	path, p := profile(t)
	if err := config.Save(path, p); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.ThreadFilePath(path, "one"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("ignored legacy corruption")
	}
	if err := SaveSettings(path, p); err == nil {
		t.Fatal("overwrote damaged history")
	}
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

func TestMissingRevisionNeverFallsBackToOlderMirror(t *testing.T) {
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
