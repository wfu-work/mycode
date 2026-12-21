package core

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"mycode/internal/config"
	"mycode/internal/storage"
	"mycode/internal/visualization"
)

func TestArchivedVisualizationSurvivesFileAndRestart(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "prefs.json")
	file := filepath.Join(dir, "device.html")
	write := func(s string) {
		if err := os.WriteFile(file, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("original")
	ref := visualization.Reference{Path: "device.html"}
	msg := config.SavedMessage{ID: "answer", Text: `visualize {"path":"device.html"}`, FinishedAt: time.Now()}
	p := config.DefaultPreferences()
	p.Threads = []config.SavedThread{{ID: "one", WorktreePath: dir}, {ID: "two", WorktreePath: dir}}
	w := NewWorkspaceWriter(path, 0)
	if err := w.Commit(p, storage.Transcripts{"one": {msg}, "two": {msg}}); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	w = NewWorkspaceWriter(path, 1)
	defer w.Close()
	write("updated")
	if err := w.Commit(p, storage.Transcripts{"one": {msg}}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	check := func(thread string, want bool) {
		data, archived, err := VisualizationSource(t.Context(), path, thread, msg.ID, dir, ref)
		if want && (err != nil || !archived || data != "original") || !want && err == nil {
			t.Fatalf("%s: %s %v", thread, data, err)
		}
	}
	check("one", true)
	check("two", true)
	check("other", false)
	if _, ok := storage.ReadArtifact(t.Context(), path, "one", "unrelated", ref.ID()); ok {
		t.Fatal("cross message lookup")
	}
	p.Threads = p.Threads[1:]
	if err := w.Commit(p, nil); err != nil {
		t.Fatal(err)
	}
	check("one", false)
	check("two", true)
	msg.Text = "no chart"
	if err := w.CommitDelta(p, storage.Transcripts{"two": {msg}}, nil); err != nil {
		t.Fatal(err)
	}
	check("two", false)
}
