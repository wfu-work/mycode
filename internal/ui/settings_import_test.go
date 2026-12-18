package mycodeui

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"mycode/internal/config"
	"mycode/internal/storage"
)

func TestSettingsImportPreservesLiveWorkspace(t *testing.T) {
	home := t.TempDir()
	t.Setenv("MYCODE_HOME", home)
	path := filepath.Join(home, "preferences.json")
	existing, added := t.TempDir(), t.TempDir()
	prefs := config.DefaultPreferences()
	prefs.Onboarded = true
	prefs.Repos = []config.SavedRepo{{ID: "repo-100", Name: "Original", Path: existing, BaseBranch: "main"}}
	prefs.Threads = []config.SavedThread{
		{ID: "th-101", Workspace: "main", RepoID: "repo-100", WorktreePath: existing, Title: "Repo chat", Provider: "codex"},
		{ID: "th-102", Workspace: "quick", Title: "Quick chat", Provider: "codex"},
	}
	prefs.Sidebar.Hidden = true
	prefs.Sidebar.CollapsedRepos = map[string]bool{"repo-100": true}
	prefs.PluginMigrationDismissed = true
	prefs.SkippedVersion = "3.0"
	app := NewApp()
	app.DisableLiveTerminal()
	defer app.Close()
	app.ApplyPreferences(path, prefs)
	app.Repos[0].Branches = []string{"main", "local"}
	app.openThreadInPane(app.focusedPane(), "th-102")
	app.moveTabToSplit(app.focusedPane(), 1, SplitRight)
	layout, tab, active := app.chatLayout, app.activeTab(), app.ActiveThreadID
	tab.ComposerInput = "unsent draft"
	threads := slices.Clone(app.Threads)
	msg := &Message{ID: "message-1", Text: "stream in progress"}
	running := threads[0]
	running.Status = StatusRunning
	running.runningMessage = msg
	running.Messages = []*Message{msg}
	running.Queue = []QueuedMessage{{ID: "q1", Text: "follow-up"}}
	app.SavePreferences()

	// A startup preference must take effect only on the next launch.
	backup := config.DefaultPreferences()
	backup.StartupBehavior = 1
	backup.WorkspaceName = "Imported settings"
	backup.Repos = []config.SavedRepo{
		{ID: "repo-200", Path: existing, Name: "Should not replace original"},
		{ID: "repo-100", Path: added, Name: "Added", BaseBranch: "dev"},
	}
	raw, err := config.MarshalExport(backup)
	if err != nil {
		t.Fatal(err)
	}
	importedPath := filepath.Join(home, "settings.json")
	if err := os.WriteFile(importedPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := app.ImportPreferencesFrom(importedPath); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(threads, app.Threads) || running.Status != StatusRunning || running.runningMessage != msg || len(running.Queue) != 1 ||
			len(running.Messages) != 1 || running.Messages[0] != msg {
			t.Fatal("import replaced live conversations or interrupted a turn")
		}
		if app.chatLayout != layout || len(app.Panes) != 2 || app.activeTab() != tab || app.ActiveThreadID != active || tab.ComposerInput != "unsent draft" {
			t.Fatal("import reset split panes, focus or composer")
		}
		if !app.SidebarHidden || !app.RepoCollapsed["repo-100"] || !app.PluginMigrationDismissed || app.SkippedVersion != "3.0" {
			t.Fatal("import reset device-specific preferences")
		}
		if app.WorkspaceName != "Imported settings" || app.StartupBehavior != 1 || len(app.Repos) != 2 ||
			!slices.Equal(app.Repos[0].Branches, []string{"main", "local"}) || app.Repos[0].ID != "repo-100" ||
			app.Repos[1].Path != added || app.Repos[1].ID == "repo-100" || app.Repos[1].ID == "" || app.Repos[1].BaseBranch != "dev" {
			t.Fatalf("import did not merge settings and projects: %+v", app.Repos)
		}
		if app.reposDivergedFromEngine(app.ensureEngine()) {
			t.Fatal("imported project missing from embedded engine")
		}
		if _, err := app.ensureEngine().ThreadByID("th-101"); err != nil {
			t.Fatal("import cleared the engine's existing thread", err)
		}
	}
	saved, err := storage.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.Threads) != 2 || len(saved.Threads[0].Messages) != 1 || saved.Threads[0].Messages[0].Text != msg.Text ||
		saved.ChatLayout == nil || saved.ChatLayout.First == nil || saved.ChatLayout.Second == nil ||
		len(saved.Repos) != 2 || saved.WorkspaceName != backup.WorkspaceName {
		t.Fatal("import did not persist the merged projects, transcript and panes")
	}
}
