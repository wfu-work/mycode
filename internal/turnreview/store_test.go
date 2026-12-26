package turnreview

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, e := git(t.Context(), dir, args...)
	if e != nil {
		t.Fatal(args, e)
	}
	return string(out)
}

func put(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0644); err != nil {
		t.Fatal(err)
	}
}
func fixture(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	run(t, dir, "init", "-q")
	for _, name := range []string{"code.go", "delete", "rename"} {
		put(t, filepath.Join(dir, name), "initial\n")
	}
	put(t, filepath.Join(dir, ".gitignore"), "cache/\n")
	run(t, dir, "add", ".")
	run(t, dir, "-c", "user.name=Test", "-c", "user.email=t@example.test", "commit", "-qm", "initial")
	return New(filepath.Join(t.TempDir(), "prefs")), dir
}
func TestRestoreBeforeTurnInNewWorktree(t *testing.T) {
	s, dir := fixture(t)
	ctx := t.Context()
	write := func(n, v string) { put(t, filepath.Join(dir, n), v) }
	write("code.go", "staged\n")
	run(t, dir, "add", "code.go")
	write("code.go", "unsaved before\n")
	run(t, dir, "mv", "rename", "renamed")
	run(t, dir, "rm", "-q", "delete")
	write("added", "before")
	if err := os.Mkdir(filepath.Join(dir, "cache"), 0755); err != nil {
		t.Fatal(err)
	}
	write("cache/ignored", "ignore me")
	write(".env", "do not store this")
	write("large", strings.Repeat("a", fileLimit+1))
	s.Begin(ctx, "t", "r", "m", dir, false)
	write("code.go", "later edit")
	write("added", "later")
	write("after-only", "new")
	s.Finish("t", "r", "", true)
	h := s.History(ctx, "t", dir)
	if len(h) != 1 || !h[0].Available || len(h[0].Skipped) < 3 {
		t.Fatalf("%+v", h)
	}
	raw, err := os.ReadFile(s.file(key("t", "r") + ".blob"))
	if err != nil || bytes.Contains(raw, []byte("ZG8gbm90IHN0b3Jl")) {
		t.Fatal("sensitive content in snapshot", err)
	}
	original := func() string {
		return run(t, dir, "rev-parse", "HEAD") + run(t, dir, "symbolic-ref", "HEAD") + run(t, dir, "ls-files", "-s") + run(t, dir, "status", "--porcelain=v1")
	}
	before := original()
	f, err := s.Fork(ctx, "t", "r", dir, h[0].Before)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Discard(dir)
	for n, want := range map[string]string{"code.go": "unsaved before\n", "renamed": "initial\n", "added": "before"} {
		raw, err := os.ReadFile(filepath.Join(f.Path, n))
		if err != nil || string(raw) != want {
			t.Fatalf("%s: %s %v", n, raw, err)
		}
	}
	for _, n := range []string{"after-only", "delete", "rename", "cache/ignored", ".env", "large"} {
		if _, err := os.Stat(filepath.Join(f.Path, n)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal(n, err)
		}
	}
	if original() != before {
		t.Fatal("source worktree changed")
	}
	if raw, _ := os.ReadFile(filepath.Join(dir, "code.go")); string(raw) != "later edit" {
		t.Fatal("overwrote user edits")
	}
}

func TestVersionGuardAndReviewState(t *testing.T) {
	s, dir := fixture(t)
	ctx := t.Context()
	if err := s.Track("t", Tracking{true, "go test ./..."}); err != nil {
		t.Fatal(err)
	}
	s.Begin(ctx, "t", "r", "m", dir, false)
	put(t, filepath.Join(dir, "code.go"), "patch")
	s.Check(ctx, "t", "r", "echo passed", 0)
	s.Check(ctx, "t", "r", "go test ./...", 0)
	s.Finish("t", "r", "", true)
	review := s.History(ctx, "t", dir)[0]
	if review.ExitCode == nil || *review.ExitCode != 0 || review.Verified != review.Version || review.Stale || s.Inbox()["t"] != "review" {
		t.Fatal(review)
	}
	put(t, filepath.Join(dir, "code.go"), "changed")
	if s.Accept(ctx, "t", "r", dir, review.Version) == nil || !s.History(ctx, "t", dir)[0].Stale {
		t.Fatal("stale acceptance")
	}
	put(t, filepath.Join(dir, "code.go"), "patch")
	if e := s.Accept(ctx, "t", "r", dir, review.Version); e != nil {
		t.Fatal(e)
	}
	s.Finish("t", "r", "failed", true)
	if s.Inbox()["t"] == "review" || s.History(ctx, "t", dir)[0].State != "accepted" {
		t.Fatal("reopened accepted turn")
	}
	s.Begin(ctx, "t", "r2", "m2", dir, false)
	s.Begin(ctx, "other", "r3", "m3", dir, false)
	s.Finish("t", "r2", "", true)
	s.Finish("other", "r3", "failed", false)
	if !s.History(ctx, "t", dir)[0].Stale || s.Inbox()["other"] != "" {
		t.Fatal("overlap or untracked turn")
	}
}

func TestStorageFailureAndExpiry(t *testing.T) {
	s, dir := fixture(t)
	put(t, s.dir, "not a directory")
	s.Begin(context.Background(), "t", "r", "m", dir, false)
	s.Finish("t", "r", "", true)
	if s.History(t.Context(), "t", dir)[0].Available {
		t.Fatal("failed snapshot should be unavailable")
	}
	if err := os.Remove(s.dir); err != nil {
		t.Fatal(err)
	}
	s.Begin(t.Context(), "t", "next", "m2", dir, false)
	s.Finish("t", "next", "", true)
	r := s.rows[key("t", "next")]
	r.Created = time.Now().Add(-retention - time.Hour).UnixNano()
	if err := s.save(r); err != nil {
		t.Fatal(err)
	}
	s.prune()
	if _, err := os.Stat(s.file(key("t", "next") + ".blob")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestResumeAndRejectStaleCheck(t *testing.T) {
	s, dir := fixture(t)
	ctx := t.Context()
	if err := s.Track("t", Tracking{true, "go test ./..."}); err != nil {
		t.Fatal(err)
	}
	s.Begin(ctx, "t", "first", "m", dir, false)
	restarted := New(filepath.Join(filepath.Dir(s.dir), "prefs"))
	if restarted.Inbox()["t"] != "failed" || restarted.History(ctx, "t", dir)[0].Outcome != "interrupted" {
		t.Fatal("lost interrupted turn")
	}
	put(t, filepath.Join(dir, "code.go"), "first")
	if !restarted.Finish("t", "first", "", true) || restarted.Finish("t", "first", "failed", true) {
		t.Fatal("replayed twice")
	}
	for _, runID := range []string{"first", "wrong command", "failed", "edited after check", "lost snapshot"} {
		if runID != "first" {
			restarted.Begin(ctx, "t", runID, "m", dir, false)
			switch runID {
			case "wrong command":
				restarted.Check(ctx, "t", runID, "go test ./... || true", 0)
			case "failed":
				restarted.Check(ctx, "t", runID, "go test ./...", 1)
			case "edited after check":
				restarted.Check(ctx, "t", runID, "go test ./...", 0)
				put(t, filepath.Join(dir, "code.go"), "next change")
			case "lost snapshot":
				restarted.Check(ctx, "t", runID, "go test ./...", 0)
			}
			restarted.Finish("t", runID, "", true)
		}
		if runID == "lost snapshot" {
			if err := os.Remove(restarted.file(key("t", runID) + ".blob")); err != nil {
				t.Fatal(err)
			}
		}
		item := restarted.History(ctx, "t", dir)[0]
		if item.RunID != runID || item.Version == "" || item.State != "review" {
			t.Fatal(item)
		}
		if runID == "lost snapshot" && (item.Available || !item.Stale) {
			t.Fatal("missing snapshot shown as valid")
		}
		if err := restarted.Accept(ctx, "t", runID, dir, item.Version); !errors.Is(err, ErrStale) {
			t.Fatalf("%q accepted: %v", runID, err)
		}
	}
}

func TestPreviewExcludesSkippedTrackedContent(t *testing.T) {
	s, dir := fixture(t)
	ctx := t.Context()
	put(t, filepath.Join(dir, "code.go"), "-----BEGIN PRIVATE KEY-----")
	s.Begin(ctx, "t", "r", "m", dir, false)
	put(t, filepath.Join(dir, "code.go"), "after")
	s.Finish("t", "r", "", true)
	row := s.History(ctx, "t", dir)[0]
	if len(row.Skipped) != 1 || row.Skipped[0].Kind != "sensitive" {
		t.Fatal(row)
	}
	preview, err := s.Preview(ctx, "t", "r", dir, row.Before)
	if err != nil || preview != "" {
		t.Fatalf("substituted other content for skipped file: %s %v", preview, err)
	}
}

func TestPruneCapacityAndKeepActive(t *testing.T) {
	s := New(filepath.Join(t.TempDir(), "prefs"))
	s.load()
	for i, id := range []string{"active", "old", "recent"} {
		r := record{Review: Review{ThreadID: "t", RunID: id, Created: time.Now().Add(time.Duration(i-3) * time.Hour).UnixNano()}, Size: budget / 2}
		if err := s.save(r); err != nil {
			t.Fatal(err)
		}
		if id == "active" {
			s.active[key("t", id)] = "repo"
		}
	}
	s.prune()
	if len(s.rows) != 2 || s.rows[key("t", "active")].RunID == "" || s.rows[key("t", "recent")].RunID == "" {
		t.Fatal("wrong records removed")
	}
}

func TestCheckShellWrapper(t *testing.T) {
	const want = "git diff --check"
	for _, command := range []string{want, "/bin/zsh -lc 'git diff --check'", `bash -c "git diff --check"`} {
		if !matchesCheck(command, want) {
			t.Errorf("missed %q", command)
		}
	}
	for _, command := range []string{"sh -nc 'git diff --check'", "zsh -lc 'git diff --check || true'", "bash -c 'git diff --check' extra", "echo 'git diff --check'", "/tmp/sh -c 'git diff --check'", "sh -c git diff --check"} {
		if matchesCheck(command, want) {
			t.Errorf("unexpected match: %q", command)
		}
	}
	if matchesCheck(`sh -c "echo $HOME"`, "echo $HOME") || matchesCheck("sh -c 'foo' 'bar'", "foo' 'bar") {
		t.Error("nonliteral shell argument accepted")
	}
}
