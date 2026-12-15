package core

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"mycode/internal/git"
)

func TestDiffPageReadsLiveChangesAcrossEditsAndBranches(t *testing.T) {
	dir := diffFixture(t, 2)
	src := DiffSource{Path: dir, IDPrefix: "d"}
	ctx := t.Context()
	page := func(name string) DiffFile {
		t.Helper()
		f, err := src.FilePage(ctx, name, 0, 100)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	check := func(old, new string) {
		t.Helper()
		f := page("file00")
		for _, line := range []DiffLine{{Kind: "deletion", LineNumber: 1, Text: old}, {Kind: "addition", LineNumber: 1, Text: new}} {
			if !slices.Contains(f.Lines, line) {
				t.Fatalf("missing %v in first lines %v", line, f.Lines[:min(3, len(f.Lines))])
			}
		}
		// A client changing its copy must never poison a later page.
		f.Lines[0].Text = "caller mutation"
	}
	check("old 00", "new 00")
	check("old 00", "new 00")
	name := filepath.Join(dir, "file00")
	st, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	content := func(first string) string { return first + "\n" + strings.Repeat("same\n", 299) }
	putDiffFixture(t, dir, "file00", content("new 01"))
	if err := os.Chtimes(name, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	check("old 00", "new 01")
	// Model an editor's atomic save followed by a staged change.
	putDiffFixture(t, dir, "replacement", content("new 02"))
	if err := os.Rename(filepath.Join(dir, "replacement"), name); err != nil {
		t.Fatal(err)
	}
	check("old 00", "new 02")
	diffFixtureGit(t, dir, "add", "file00")
	check("old 00", "new 02")
	diffFixtureGit(t, dir, "checkout", "-b", "feature")
	diffFixtureGit(t, dir, "commit", "-m", "different base")
	if _, err := src.FilePage(ctx, "file00", 0, 100); err == nil {
		t.Fatal("committed file survived in status")
	}
	putDiffFixture(t, dir, "file00", content("new 03"))
	check("new 02", "new 03")
	diffFixtureGit(t, dir, "restore", "file00")
	diffFixtureGit(t, dir, "checkout", "main")
	putDiffFixture(t, dir, "file00", content("new 03"))
	check("old 00", "new 03")
	putDiffFixture(t, dir, "draft", "first\n")
	if got := page("draft"); got.ChangeKind != "A" || got.Lines[0].Text != "first" {
		t.Fatalf("missing draft: %+v", got)
	}
	putDiffFixture(t, dir, "draft", "later\n")
	if got := page("draft"); got.Lines[0].Text != "later" {
		t.Fatal("stale draft")
	}
	if err := os.Remove(filepath.Join(dir, "draft")); err != nil {
		t.Fatal(err)
	}
	if _, err := src.FilePage(ctx, "draft", 0, 1); err == nil {
		t.Fatal("removed draft survived in status")
	}
	if err := os.Remove(name); err != nil {
		t.Fatal(err)
	}
	if got := page("file00"); got.ChangeKind != "D" || got.Deleted != 300 || got.Lines[0].Text != "old 00" {
		t.Fatal("missing deletion")
	}
}

func TestDiffPageSkipsSiblingBlobs(t *testing.T) {
	dir := diffFixture(t, 10)
	// Two unique objects force cold misses even in repeated test runs.
	for _, name := range []string{"file00", "file01"} {
		putDiffFixture(t, dir, name, filepath.Base(filepath.Dir(dir))+"-"+name+"\n")
	}
	diffFixtureGit(t, dir, "commit", "-m", "cold objects", "--", "file00", "file01")
	for _, name := range []string{"file00", "file01"} {
		putDiffFixture(t, dir, name, "working copy\n")
	}
	trace := filepath.Join(t.TempDir(), "trace")
	t.Setenv("GIT_TRACE2_EVENT", trace)
	src := DiffSource{Path: dir, IDPrefix: "df"}
	got, err := src.FilePage(t.Context(), "large", 1599, 500)
	if err != nil || len(got.Lines) != 1 || got.Lines[0].Text != "last" {
		t.Fatalf("untracked page: %+v %v", got, err)
	}
	log := func() []byte {
		t.Helper()
		raw, err := os.ReadFile(trace)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(trace, 0); err != nil {
			t.Fatal(err)
		}
		return raw
	}
	raw := log()
	if bytes.Count(raw, []byte(`"event":"start"`)) != 1 || bytes.Contains(raw, []byte(`"cat-file"`)) {
		t.Fatal("untracked page opened a sibling Git blob")
	}
	changes, err := src.Changes(t.Context())
	if err != nil || len(changes) != 11 {
		t.Fatalf("full read: %d %v", len(changes), err)
	}
	if commands := bytes.Count(log(), []byte(`"event":"start"`)); commands != 2 {
		t.Fatalf("expected one status and one batch cat-file, got %d", commands)
	}
	if _, err := src.FilePage(t.Context(), "file01", 0, 10); err != nil {
		t.Fatal(err)
	}
	if commands := bytes.Count(log(), []byte(`"event":"start"`)); commands != 1 {
		t.Fatalf("warm page repeated git blob reads: %d processes", commands)
	}
}

func TestDiffCacheBoundedAndSingleFlight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var c diffCache[int] // zero budget only shares in-flight work
		var calls atomic.Int32
		release := make(chan struct{})
		load := func() (int, int, error) { calls.Add(1); <-release; return 42, 1, nil }
		for i := 0; i < 10; i++ {
			go func() {
				v, err := c.get(t.Context(), "key", load)
				if err != nil || v != 42 {
					t.Errorf("concurrent load: %d %v", v, err)
				}
			}()
		}
		synctest.Wait()
		if calls.Load() != 1 {
			t.Fatalf("duplicate concurrent reads: %d", calls.Load())
		}
		ctx, cancel := context.WithCancel(t.Context())
		go func() {
			if _, err := c.get(ctx, "key", load); !errors.Is(err, context.Canceled) {
				t.Errorf("cancelled waiter: %v", err)
			}
		}()
		synctest.Wait()
		cancel()
		synctest.Wait()
		close(release)
		synctest.Wait()
		if len(c.entries) != 0 {
			t.Fatal("result retained despite zero budget")
		}
	})
	c := diffCache[string]{budget: 600}
	for _, key := range []string{"a", "b", "a", "c"} {
		_, err := c.get(t.Context(), key, func() (string, int, error) { return key, 1, nil })
		if err != nil {
			t.Fatal(err)
		}
	}
	if c.entries["a"] == nil || c.entries["b"] != nil || c.entries["c"] == nil || c.used > c.budget {
		t.Fatal("incorrect LRU eviction")
	}
	_, _ = c.get(t.Context(), "huge", func() (string, int, error) { return "large", 1000, nil })
	_, _ = c.get(t.Context(), "error", func() (string, int, error) { return "", 0, os.ErrNotExist })
	if len(c.entries) != 2 {
		t.Fatal("oversized result or error cached")
	}
}

func TestDiffStreamingWindowPreservesLineNumbers(t *testing.T) {
	fc := git.FileChange{Path: "huge", OldContent: strings.Repeat("old\r\n", 2000), NewContent: strings.Repeat("new\r\n", 2000)}
	got := BuildDiffFileRange("id", fc, 1999, 3)
	want := []DiffLine{{Kind: "deletion", LineNumber: 2000, Text: "old"}, {Kind: "addition", LineNumber: 1, Text: "new"}, {Kind: "addition", LineNumber: 2, Text: "new"}}
	if got.TotalLines != 4000 || !got.Truncated || !slices.Equal(got.Lines, want) {
		t.Fatalf("bad streaming page: %+v", got)
	}
	fc = git.FileChange{Path: "new", NewContent: strings.Repeat("\n", 100_000)}
	got = BuildDiffFileRange("id", fc, MaxDiffPagedWindow-1, 20)
	if got.TotalLines != 100000 || len(got.Lines) != 1 || got.Lines[0].LineNumber != MaxDiffPagedWindow {
		t.Fatalf("ignored maximum window: %+v", got)
	}
}

func TestDiffPagesUseMultiRepoPathsAndStableIDs(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, name := range []string{"client", "server"} {
		dir := filepath.Join(root, name)
		initTempGitRepo(t, dir)
		putDiffFixture(t, dir, "README.md", name+"\n")
	}
	src := DiffSource{Path: root, IDPrefix: "df", NonGit: true, SubRepos: []string{"client", "server"}}
	changes, err := src.Changes(t.Context())
	if err != nil || len(changes) != 2 {
		t.Fatalf("multi-repo: %v %v", changes, err)
	}
	files, _, _ := BuildDiffFiles(src.IDPrefix, changes)
	got, err := src.FilePage(t.Context(), "server/README.md", 0, 1)
	if err != nil || got.ID != files[1].ID || got.Path != "server/README.md" || len(got.Lines) != 1 || got.Lines[0].Text != "server" {
		t.Fatalf("crossed project boundary: %+v %v", got, err)
	}
}

func TestDiffCacheDoesNotPropagateLeaderCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var c diffCache[int]
		ctx, cancel := context.WithCancel(t.Context())
		go func() {
			_, _ = c.get(ctx, "key", func() (int, int, error) { <-ctx.Done(); return 0, 0, ctx.Err() })
		}()
		synctest.Wait()
		go func() {
			got, err := c.get(t.Context(), "key", func() (int, int, error) { return 3, 0, nil })
			if err != nil || got != 3 {
				t.Errorf("healthy waiter did not retry: %d %v", got, err)
			}
		}()
		synctest.Wait()
		cancel()
		synctest.Wait()
	})
}
