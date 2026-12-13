package git

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestWorktreeOverlaps(t *testing.T) {
	ctx := t.Context()
	left := initSyntheticRepo(t)
	right := filepath.Join(t.TempDir(), "other")
	git := func(dir string, args ...string) string {
		t.Helper()
		out, err := runGit(ctx, dir, args...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	write := func(dir, name, content string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write(left, "pkg/demo file", "a\nb\nc\nd\ne\nf\ng\nh\ni\n")
	write(left, ".gitignore", "*.tmp\n")
	git(left, "add", "pkg", ".gitignore")
	git(left, "commit", "-m", "seed")
	git(left, "worktree", "add", "-b", "other", right)
	write(left, "pkg/demo file", "a\nleft\nd\ne\nleft\ng\nleft\ni\n")
	write(right, "pkg/demo file", "a\nb\nright\ne\nright\ng\nh\ni\n")
	git(right, "add", "pkg/demo file")
	write(left, "same.txt", "first")
	write(right, "same.txt", "second")
	write(left, "left/test", "a")
	write(right, "right/test", "b")
	write(left, "ignore.tmp", "a")
	write(right, "ignore.tmp", "b")
	before := git(right, "diff", "--cached")
	dirs := []string{left, left, right, filepath.Join(t.TempDir(), "absent")}
	want := []WorktreeOverlap{{left, right, "pkg/demo file", 2}, {left, right, "same.txt", 0}}
	if got := WorktreeOverlaps(ctx, dirs); !slices.Equal(got, want) {
		t.Fatalf("overlaps = %+v, want %+v", got, want)
	}
	if git(right, "diff", "--cached") != before || git(left, "diff", "--cached") != "" {
		t.Fatal("scanning changed the index")
	}
	git(right, "commit", "-m", "save staged changes")
	write(right, "pkg/demo file", "a\nb\nanother\ne\nf\ng\nh\ni\n")
	want[0].Lines = 0
	if got := WorktreeOverlaps(ctx, dirs); !slices.Equal(got, want) {
		t.Fatalf("different base versions should only report the file: %+v", got)
	}
	git(right, "add", "same.txt", "pkg/demo file")
	git(right, "commit", "-m", "finish")
	if got := WorktreeOverlaps(ctx, dirs); len(got) != 0 {
		t.Fatalf("committed and ignored files should not trigger warnings: %+v", got)
	}
}

func TestWorktreeOverlapLines(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want int
	}{
		{"@@ -3 +3 @@\n", "@@ -4 +4 @@\n", 0},
		{"@@ -3,0 +4 @@\n", "@@ -3 +3 @@\n", 0},
		{"@@ -2,6 +2,0 @@\n", "@@ -1,3 +1 @@\n@@ -7,2 +5 @@\n", 3},
		{"@@ -2,12 +2 @@\n", "@@ -2,12 +2 @@\n", 12},
		{"Binary files a and b differ\n", "@@ -1 +1 @@\n", 0},
	} {
		base := "index abcdef..123456 100644\n"
		if got := overlapLines(parseEditRanges(base+tc.a), parseEditRanges(base+tc.b)); got != tc.want {
			t.Errorf("overlap of %q and %q = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestWorktreeOverlapRecreatedPath(t *testing.T) {
	ctx := t.Context()
	left := initSyntheticRepo(t)
	right := filepath.Join(t.TempDir(), "other")
	if _, err := runGit(ctx, left, "worktree", "add", "-b", "second", right); err != nil {
		t.Fatal(err)
	}
	// Git reports a staged deletion and a new untracked file at the same
	// path as two status records, even though there is only one checkout.
	if _, err := runGit(ctx, left, "rm", "--cached", "hello.go"); err != nil {
		t.Fatal(err)
	}
	if got := WorktreeOverlaps(ctx, []string{left, right}); len(got) > 0 {
		t.Fatalf("checkout warned about its own edits: %+v", got)
	}
	if err := os.WriteFile(filepath.Join(right, "hello.go"), []byte("package mock\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if got := WorktreeOverlaps(ctx, []string{left, right}); len(got) != 1 || got[0].Path != "hello.go" {
		t.Fatalf("expected exactly one warning: %+v", got)
	}
}
