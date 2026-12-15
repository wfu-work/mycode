package core

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func diffFixtureGit(tb testing.TB, dir string, args ...string) {
	tb.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		tb.Fatalf("git %v: %v %s", args, err, out)
	}
}

func putDiffFixture(tb testing.TB, dir, name, content string) {
	tb.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
		tb.Fatal(err)
	}
}

func diffFixture(tb testing.TB, n int) string {
	tb.Helper()
	dir := tb.TempDir()
	tb.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	tb.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	diffFixtureGit(tb, dir, "init", "-b", "main")
	diffFixtureGit(tb, dir, "config", "user.name", "Test User")
	diffFixtureGit(tb, dir, "config", "user.email", "user@example.com")
	for i := 0; i < n; i++ {
		putDiffFixture(tb, dir, fmt.Sprintf("file%02d", i), fmt.Sprintf("old %02d\n", i)+strings.Repeat("same\n", 299))
	}
	diffFixtureGit(tb, dir, "add", ".")
	diffFixtureGit(tb, dir, "commit", "-m", "fixture")
	for i := 0; i < n; i++ {
		putDiffFixture(tb, dir, fmt.Sprintf("file%02d", i), fmt.Sprintf("new %02d\n", i)+strings.Repeat("same\n", 299))
	}
	putDiffFixture(tb, dir, "large", strings.Repeat("line\n", 1599)+"last\n")
	return dir
}

// Run with -bench=BenchmarkWorktreeDiff -benchtime=5x -benchmem.
// A real isolated worktree, 24 modified files and one 1600-line untracked file.
func BenchmarkWorktreeDiff(b *testing.B) {
	dir := diffFixture(b, 24)
	e := &Engine{threads: []*Thread{{ID: "test", WorktreePath: dir}}, bus: NewEventBus(5)}
	for _, which := range []string{"Refresh", "Page"} {
		b.Run(which, func(b *testing.B) {
			trace := filepath.Join(b.TempDir(), "trace2")
			b.Setenv("GIT_TRACE2_EVENT", trace)
			run := func() {
				if which == "Refresh" {
					files, err := e.RefreshThreadDiffs(b.Context(), "test")
					if err != nil || len(files) != 25 {
						b.Fatalf("refresh: got %d files: %v", len(files), err)
					}
				} else {
					file, err := e.ThreadFileDiffPage(b.Context(), "test", "large", 1200, 50)
					if err != nil || len(file.Lines) != 50 {
						b.Fatalf("page: got %d lines: %v", len(file.Lines), err)
					}
				}
			}
			run()
			if err := os.Truncate(trace, 0); err != nil {
				b.Fatal(err)
			}
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				run()
			}
			b.StopTimer()
			raw, err := os.ReadFile(trace)
			if err != nil {
				b.Fatal(err)
			}
			b.ReportMetric(float64(bytes.Count(raw, []byte(`"event":"start"`)))/float64(b.N), "git/op")
		})
	}
}
