package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorktreeEntriesBatchAndRename(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	root := initSyntheticRepo(t)
	run := func(args ...string) {
		t.Helper()
		if _, err := runGit(t.Context(), root, args...); err != nil {
			t.Fatal(err)
		}
	}
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("a-large", strings.Repeat("a", maxDiffFileBytes+1))
	write("b-binary", "binary\x00data")
	write("c-empty", "")
	run("add", "a-large", "b-binary", "c-empty")
	run("commit", "-m", "files")
	run("mv", "hello.go", "renamed with space.go")
	run("rm", "remove_me.txt")
	for _, name := range []string{"a-large", "b-binary", "c-empty", "literal -> 箭头.txt"} {
		write(name, "updated\n")
	}
	entries, err := WorktreeStatus(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	byPath := make(map[string]WorktreeEntry)
	for _, entry := range entries {
		byPath[entry.Path] = entry
	}
	if byPath["literal -> 箭头.txt"].ChangeKind != "A" || byPath["remove_me.txt"].ChangeKind != "D" ||
		byPath["renamed with space.go"].BlobID() == "" {
		t.Fatalf("missing untracked, renamed or deleted entry: %+v", entries)
	}
	var batch WorktreeBlobs
	defer batch.Close()
	for _, tt := range []struct{ file, prefix string }{
		{"a-large", "[file truncated: 524289 bytes]\n"},
		{"b-binary", "[binary file]"},
		{"c-empty", ""},
		{"remove_me.txt", "bye\n"},
		{"renamed with space.go", "package demo\n"},
	} {
		entry := byPath[tt.file]
		got, err := batch.ReadBase(t.Context(), entry)
		if err != nil || entry.Path == "" || !strings.HasPrefix(got, tt.prefix) || (tt.prefix == "" && got != "") {
			t.Fatalf("bad batch response for %q, length %d: %v", tt.file, len(got), err)
		}
	}
	batch.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := batch.ReadBase(ctx, byPath["remove_me.txt"]); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled batch: %v", err)
	}
}
