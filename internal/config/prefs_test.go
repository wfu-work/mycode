package config

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestPreferencesRoundTrip(t *testing.T) {

	// First-launch defaults.
	got := DefaultPreferences()
	if got.Onboarded || got.Locale != "" || !slices.Equal(got.EnabledAgents, []string{"claude", "codex", "antigravity"}) {
		t.Fatalf("unexpected defaults: %+v", got)
	}

	want := Preferences{
		Onboarded:      true,
		Locale:         "zh-Hans",
		EnabledAgents:  []string{"claude", "antigravity"},
		HideHookOutput: true,
		DefaultModes: map[string]string{
			"claude":      "plan",
			"antigravity": "bypass",
		},
		Threads: []SavedThread{
			{
				ID:           "th-101",
				RepoID:       "repo-1",
				Title:        "Refactor router",
				Branch:       "task/refactor-router",
				WorktreePath: "/tmp/wt/refactor-router",
				Provider:     "claude",
				SessionID:    "sess-9",
				Messages: []SavedMessage{
					{ID: "m-1", IsUser: true, Text: "Refactor router"},
					{
						ID:                "m-2",
						Text:              "Done.",
						ReasoningDuration: "3s",
						ReasoningSteps:    []string{"Inspect routes"},
						Tools:             []SavedToolItem{{ID: "t-1", Kind: "edit", Label: "Edit routes.go", Meta: "0.4s"}},
					},
				},
			},
		},
	}
	rawPrefs, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("save prefs: %v", err)
	}

	loaded, err := DecodeIndex(rawPrefs)
	if err != nil {
		t.Fatalf("load saved prefs: %v", err)
	}
	if !loaded.Onboarded || loaded.Locale != "zh-Hans" || !slices.Equal(loaded.EnabledAgents, want.EnabledAgents) {
		t.Fatalf("loaded prefs mismatch: got %+v want %+v", loaded, want)
	}
	if !loaded.HideHookOutput {
		t.Fatal("expected HideHookOutput to persist across save/load")
	}
	if loaded.DefaultModes["claude"] != "plan" || loaded.DefaultModes["antigravity"] != "bypass" {
		t.Fatalf("expected persisted DefaultModes, got %+v", loaded.DefaultModes)
	}
	if len(loaded.Threads) != 1 || len(loaded.Threads[0].Messages) != 2 || len(loaded.Threads[0].Messages[1].Tools) != 1 {
		t.Fatalf("expected persisted thread messages and tools, got %+v", loaded.Threads)
	}
}

func TestSavedThreadWorkspaceRoundTrip(t *testing.T) {
	want := Preferences{
		Onboarded: true,
		Threads: []SavedThread{
			{ID: "th-wt", RepoID: "repo-1", Title: "WT", Branch: "feat/a", WorktreePath: "/tmp/wt", Workspace: "worktree", Pinned: true},
			{ID: "th-main", RepoID: "repo-1", Title: "Main", Branch: "main", WorktreePath: "/tmp/repo", Workspace: "main"},
			{ID: "th-quick", Title: "Quick", Workspace: "quick", Pinned: true},
		},
	}
	rawPrefs, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := DecodeIndex(rawPrefs)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(got.Threads) != 3 {
		t.Fatalf("expected 3 threads, got %d", len(got.Threads))
	}
	if got.Threads[0].Workspace != "worktree" || got.Threads[1].Workspace != "main" || got.Threads[2].Workspace != "quick" {
		t.Fatalf("unexpected workspaces: %+v", got.Threads)
	}
	if !got.Threads[0].Pinned || got.Threads[1].Pinned || !got.Threads[2].Pinned {
		t.Fatalf("unexpected pinned flags: %+v", got.Threads)
	}
}

func TestTypographyPreferencesValidationAndRoundTrip(t *testing.T) {
	if got := ClampFontSize(0); got != DefaultFontSize {
		t.Fatalf("ClampFontSize(0) = %d, want %d", got, DefaultFontSize)
	}
	if got := ClampFontSize(8); got != MinFontSize {
		t.Fatalf("ClampFontSize(8) = %d, want %d", got, MinFontSize)
	}
	if got := ClampFontSize(28); got != MaxFontSize {
		t.Fatalf("ClampFontSize(28) = %d, want %d", got, MaxFontSize)
	}
	if got := ClampFontSize(15); got != 15 {
		t.Fatalf("ClampFontSize(15) = %d, want 15", got)
	}

	def := DefaultPreferences()
	if def.FontSize != DefaultFontSize || def.UIFont != "" || def.MonoFont != "" {
		t.Fatalf("unexpected typography defaults: size=%d ui=%q mono=%q", def.FontSize, def.UIFont, def.MonoFont)
	}

	want := Preferences{
		Onboarded: true,
		FontSize:  16,
		UIFont:    "  PingFang SC  ",
		MonoFont:  "  JetBrains Mono  ",
	}
	rawPrefs, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := DecodeIndex(rawPrefs)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.FontSize != 16 || got.UIFont != "PingFang SC" || got.MonoFont != "JetBrains Mono" {
		t.Fatalf("loaded typography mismatch: size=%d ui=%q mono=%q", got.FontSize, got.UIFont, got.MonoFont)
	}

	// Out-of-bounds persisted font_size is clamped safely on load.
	raw := []byte(`{"onboarded":true,"font_size":99}`)
	clamped, err := DecodeIndex(raw)
	if err != nil {
		t.Fatalf("Load out-of-bounds: %v", err)
	}
	if clamped.FontSize != MaxFontSize {
		t.Fatalf("expected clamped FontSize=%d, got %d", MaxFontSize, clamped.FontSize)
	}
}

func TestSavedRepoRemoteRoundTrip(t *testing.T) {
	want := Preferences{
		Onboarded: true,
		Repos: []SavedRepo{
			{
				ID:         "repo-1",
				Name:       "acme/demo",
				Path:       "/tmp/demo",
				BaseBranch: "main",
				RemoteHost: "github.com",
				RemoteSlug: "acme/demo",
			},
		},
	}
	rawPrefs, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := DecodeIndex(rawPrefs)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(got.Repos) != 1 || got.Repos[0].RemoteHost != "github.com" || got.Repos[0].RemoteSlug != "acme/demo" {
		t.Fatalf("expected persisted repo remote metadata, got %+v", got.Repos)
	}
}

func TestSavedRepoNonGitAndSubReposRoundTrip(t *testing.T) {
	want := Preferences{
		Onboarded: true,
		Repos: []SavedRepo{
			{
				ID:     "repo-plain",
				Name:   "notes",
				Path:   "/tmp/notes",
				NonGit: true,
			},
			{
				ID:       "repo-multi",
				Name:     "suite",
				Path:     "/tmp/suite",
				NonGit:   true,
				SubRepos: []string{"api", "web"},
			},
		},
	}
	rawPrefs, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := DecodeIndex(rawPrefs)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(got.Repos) != 2 {
		t.Fatalf("expected 2 saved repos, got %+v", got.Repos)
	}
	if !got.Repos[0].NonGit || len(got.Repos[0].SubRepos) != 0 {
		t.Fatalf("unexpected plain folder repo: %+v", got.Repos[0])
	}
	if !got.Repos[1].NonGit || len(got.Repos[1].SubRepos) != 2 || got.Repos[1].SubRepos[0] != "api" || got.Repos[1].SubRepos[1] != "web" {
		t.Fatalf("unexpected multi-repo folder: %+v", got.Repos[1])
	}
}
