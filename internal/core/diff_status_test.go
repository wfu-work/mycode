//go:build !windows

package core

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// A run's background refresh can already have observed Git status when a
// later edit happens. Hold just that first result in transit while another
// request asks for the newly modified file.
func TestDiffPageDuringOlderStatus(t *testing.T) {
	repo, bin := t.TempDir(), t.TempDir()
	initTempGitRepo(t, repo)
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MYCODE_REAL_GIT", git)
	t.Setenv("MYCODE_STATUS_GATE", bin)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	script := `#!/bin/sh
if [ "$2" = status ] && mkdir "$MYCODE_STATUS_GATE/first" 2>/dev/null; then
  "$MYCODE_REAL_GIT" "$@" || exit 1
  touch "$MYCODE_STATUS_GATE/ready"
  while [ ! -e "$MYCODE_STATUS_GATE/release" ]; do sleep 0.01; done
else
  exec "$MYCODE_REAL_GIT" "$@"
fi
`
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	src := DiffSource{Path: repo, IDPrefix: "d"}
	done := make(chan error, 1)
	go func() { _, err := src.Changes(ctx); done <- err }()
	defer func() {
		_ = os.WriteFile(filepath.Join(bin, "release"), nil, 0600)
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	for {
		if _, err := os.Stat(filepath.Join(bin, "ready")); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(5 * time.Millisecond):
		}
	}
	putDiffFixture(t, repo, "README.md", "# demo\nadded line\n")
	page, err := src.FilePage(ctx, "README.md", 0, 50)
	if err != nil || page.Added != 1 {
		t.Fatalf("later read did not see the edit: added=%d, err=%v", page.Added, err)
	}
}
