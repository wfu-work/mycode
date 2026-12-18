package core

import (
	"path/filepath"
	"testing"

	"mycode/internal/config"
	"mycode/internal/storage"
)

func TestHeadlessPreservesWorkerParent(t *testing.T) {
	const threadID = "mock-thread"
	path := filepath.Join(t.TempDir(), "preferences.json")
	e := &Engine{prefsPath: path}
	e.hydrateFromPreferences(config.Preferences{Threads: []config.SavedThread{{
		ID: threadID, Workspace: "quick", Messages: []config.SavedMessage{{ID: "mock-output", Tools: []config.SavedToolItem{{ID: "mock-child", ParentID: "mock-parent"}}}},
	}}})
	e.persistThreadMessagesLocked(e.findThreadLocked(threadID))
	history, err := storage.LoadPrefix(t.Context(), path, threadID, 1)
	if err != nil || len(history) != 1 || len(history[0].Tools) != 1 || history[0].Tools[0].ParentID != "mock-parent" {
		t.Fatalf("lost subagent grouping: %v, %v", history, err)
	}
}
