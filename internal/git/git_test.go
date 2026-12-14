package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func initSyntheticRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}

	run("init", "-b", "main")
	// Commits made by the code under test also need the synthetic identity.
	run("config", "user.name", "MyCode Test")
	run("config", "user.email", "test@mycode.local")
	if err := os.WriteFile(filepath.Join(dir, "hello.go"), []byte("package demo\n\nfunc Hello() string { return \"old\" }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "remove_me.txt"), []byte("bye\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("DEMO_FLAG=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "hello.go", "remove_me.txt")
	run("commit", "-m", "initial commit")
	return dir
}

func TestRemoveWorktreeProtectsLocalWork(t *testing.T) {
	ctx := context.Background()
	root := initSyntheticRepo(t)
	branch, path, _, err := CreateWorktree(ctx, root, filepath.Join(t.TempDir(), "task"), "task/synthetic", "main", false)
	if err != nil {
		t.Fatal(err)
	}
	draft := filepath.Join(path, "draft.txt")
	if err := os.WriteFile(draft, []byte("uncommitted work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := RemoveWorktree(ctx, root, path, "main"); err == nil {
		t.Error("removed a worktree with untracked changes")
	}
	if _, err := os.Stat(draft); err != nil {
		t.Fatalf("draft was lost: %v", err)
	}
	if _, err := runGit(ctx, path, "add", "draft.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, path, "-c", "user.name=Synthetic", "-c", "user.email=test@example.test", "commit", "-m", "retain me"); err != nil {
		t.Fatal(err)
	}
	state, err := RemoveWorktree(ctx, root, path, "main")
	if err != nil {
		t.Fatal(err)
	}
	if state.Unmerged != 1 || !state.PreserveBranch {
		t.Fatalf("expected one unmerged commit and a retained branch: %+v", state)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("clean worktree still exists: %v", err)
	}
	if !branchExists(ctx, root, branch) {
		t.Error("unmerged branch was lost")
	}
}

func TestRemoveWorktreeRejectsUnregisteredDirectory(t *testing.T) {
	root := initSyntheticRepo(t)
	path := t.TempDir()
	draft := filepath.Join(path, "keep.txt")
	if err := os.WriteFile(draft, []byte("outside worktree\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := RemoveWorktree(context.Background(), root, path, "main"); err == nil {
		t.Error("unregistered directory accepted for removal")
	}
	if _, err := os.Stat(draft); err != nil {
		t.Fatalf("unregistered directory was removed: %v", err)
	}
}

func TestRemoveWorktreeProtectsIgnoredFiles(t *testing.T) {
	ctx := context.Background()
	root := initSyntheticRepo(t)
	if err := os.WriteFile(filepath.Join(root, ".git", "info", "exclude"), []byte(".env\nlocal.txt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, path, _, err := CreateWorktree(ctx, root, filepath.Join(t.TempDir(), "task"), "task/ignored", "main", true)
	if err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(path, "local.txt")
	if err := os.WriteFile(local, []byte("ignored local data\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := RemoveWorktree(ctx, root, path, "main"); err == nil {
		t.Error("ignored local file did not block removal")
	}
	if err := os.Remove(local); err != nil {
		t.Fatalf("ignored local file was lost: %v", err)
	}
	if _, err := RemoveWorktree(ctx, root, path, "main"); err != nil {
		t.Fatalf("setup symlink should not block removal: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".env")); err != nil {
		t.Fatalf("setup symlink target was lost: %v", err)
	}
}

func TestWorktreeLifecycleAndDiffs(t *testing.T) {
	ctx := context.Background()
	repoDir := initSyntheticRepo(t)

	info, err := InspectRepo(ctx, repoDir)
	if err != nil {
		t.Fatalf("InspectRepo failed: %v", err)
	}
	if info.BaseBranch != "main" {
		t.Fatalf("expected base branch main, got %q", info.BaseBranch)
	}

	wtDir := filepath.Join(t.TempDir(), "wt-rate-limit")
	branch, actualWt, logs, err := CreateWorktree(ctx, info.Root, wtDir, "task/rate-limit", info.BaseBranch, true)
	if err != nil {
		t.Fatalf("CreateWorktree failed: %v (logs: %v)", err, logs)
	}
	if branch != "task/rate-limit" || actualWt != wtDir {
		t.Fatalf("expected branch task/rate-limit at %s, got %q at %s", wtDir, branch, actualWt)
	}

	// Creating a second worktree with the exact same branch & target path must
	// automatically pick a non-colliding suffix for both branch and directory.
	branch2, actualWt2, _, err := CreateWorktree(ctx, info.Root, wtDir, "task/rate-limit", info.BaseBranch, false)
	if err != nil {
		t.Fatalf("second CreateWorktree collision fallback failed: %v", err)
	}
	if branch2 == branch || actualWt2 == actualWt {
		t.Fatalf("expected unique branch & path on collision, got %q / %s", branch2, actualWt2)
	}
	if state, err := RemoveWorktree(ctx, info.Root, actualWt2, info.BaseBranch); err != nil || state.PreserveBranch {
		t.Fatalf("RemoveWorktree(2) failed: %v", err)
	}

	// Verify ListWorktrees discovers the linked worktree (and excludes main root).
	wts, err := ListWorktrees(ctx, info.Root)
	if err != nil {
		t.Fatalf("ListWorktrees failed: %v", err)
	}
	if len(wts) != 1 || wts[0].Branch != "task/rate-limit" {
		t.Fatalf("expected 1 linked worktree on task/rate-limit, got %+v", wts)
	}

	// Verify .env was symlinked into the worktree.
	if fi, err := os.Lstat(filepath.Join(wtDir, ".env")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected .env symlink in worktree, err=%v", err)
	}

	// Modify one file, add one new untracked file, delete one file.
	if err := os.WriteFile(filepath.Join(wtDir, "hello.go"), []byte("package demo\n\nfunc Hello() string { return \"new\" }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtDir, "added.go"), []byte("package demo\n\nconst Added = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(wtDir, "remove_me.txt")); err != nil {
		t.Fatal(err)
	}

	changes, err := StatusAndDiffs(ctx, wtDir, info.BaseBranch)
	if err != nil {
		t.Fatalf("StatusAndDiffs failed: %v", err)
	}
	byPath := map[string]FileChange{}
	for _, ch := range changes {
		byPath[ch.Path] = ch
	}
	if ch, ok := byPath["hello.go"]; !ok || ch.ChangeKind != "M" || ch.OldContent == ch.NewContent {
		t.Fatalf("expected modified hello.go diff, got %+v", ch)
	}
	if ch, ok := byPath["added.go"]; !ok || ch.ChangeKind != "A" || ch.OldContent != "" || ch.NewContent == "" {
		t.Fatalf("expected added added.go diff, got %+v", ch)
	}
	if ch, ok := byPath["remove_me.txt"]; !ok || ch.ChangeKind != "D" || ch.OldContent == "" || ch.NewContent != "" {
		t.Fatalf("expected deleted remove_me.txt diff, got %+v", ch)
	}

	// Clean up the worktree and branch.
	if _, err := runGit(ctx, wtDir, "restore", "--", "hello.go", "remove_me.txt"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"added.go", ".env"} {
		if err := os.Remove(filepath.Join(wtDir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := RemoveWorktree(ctx, info.Root, wtDir, info.BaseBranch); err != nil {
		t.Fatalf("RemoveWorktree failed: %v", err)
	}
	if _, err := os.Stat(wtDir); !os.IsNotExist(err) {
		t.Fatalf("expected worktree directory to be removed")
	}
}

func TestCreateWorktreeOnEmptyUnbornRepo(t *testing.T) {
	ctx := context.Background()
	emptyRepo := t.TempDir()
	cmd := exec.Command("git", "init", "-b", "main")
	cmd.Dir = emptyRepo
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, string(out))
	}

	wtDir := filepath.Join(t.TempDir(), "orphan-task")
	branch, actualWt, logs, err := CreateWorktree(ctx, emptyRepo, wtDir, "task/new-task", "main", false)
	if err != nil {
		t.Fatalf("CreateWorktree on unborn repo failed: %v (logs: %v)", err, logs)
	}
	if branch != "task/new-task" || actualWt != wtDir {
		t.Fatalf("unexpected branch/path: %q / %s", branch, actualWt)
	}
	if err := os.WriteFile(filepath.Join(actualWt, "README.md"), []byte("# demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	changes, err := StatusAndDiffs(ctx, actualWt, "main")
	if err != nil {
		t.Fatalf("StatusAndDiffs on orphan worktree failed: %v", err)
	}
	if len(changes) != 1 || changes[0].Path != "README.md" || changes[0].ChangeKind != "A" {
		t.Fatalf("expected added README.md in orphan worktree, got %+v", changes)
	}
}

func TestCreateWorktreeRunsSetupScript(t *testing.T) {
	ctx := t.Context()
	repo := initSyntheticRepo(t)
	if _, err := runGit(ctx, repo, "config", "core.autocrlf", "false"); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(repo, ".mycode", "setup.sh")
	if err := os.MkdirAll(filepath.Dir(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, []byte("echo setup-complete > marker.txt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, repo, "add", ".mycode/setup.sh"); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, repo, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-m", "Add setup script"); err != nil {
		t.Fatal(err)
	}

	worktree := filepath.Join(t.TempDir(), "worktree with spaces")
	_, actual, logs, err := CreateWorktree(ctx, repo, worktree, "task/setup", "main", true)
	if err != nil {
		t.Fatal(err)
	}
	output, err := os.ReadFile(filepath.Join(actual, "marker.txt"))
	if err != nil || strings.TrimSpace(string(output)) != "setup-complete" {
		t.Fatalf("setup output = %q, err = %v, worktree logs = %v", output, err, logs)
	}
}

func TestCreateWorktreeRejectsRelativePath(t *testing.T) {
	ctx := context.Background()
	repo := t.TempDir()
	cmd := exec.Command("git", "init", "-b", "main")
	cmd.Dir = repo
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, string(out))
	}

	// Passing a branch name like "main" as worktreePath (e.g. swapped args) must fail cleanly.
	if _, _, _, err := CreateWorktree(ctx, repo, "main", "feat/demo", "main", false); err == nil {
		t.Fatalf("expected CreateWorktree to reject relative worktreePath")
	}
}

func TestStatusAndDiffsIgnoresCommittedBranchHistoryFromOtherBase(t *testing.T) {
	ctx := context.Background()
	repo := initSyntheticRepo(t)
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=MyCode Test",
			"GIT_AUTHOR_EMAIL=test@mycode.local",
			"GIT_COMMITTER_NAME=MyCode Test",
			"GIT_COMMITTER_EMAIL=test@mycode.local",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}

	// Create a diverged release branch "v2" with several committed files unrelated to the user's task.
	run(repo, "checkout", "-b", "v2")
	for name, body := range map[string]string{
		"ci.yml":       "on: [push]\n",
		"release.yml":  "name: Release\n",
		"CHANGELOG.md": "# v2.0.0\n",
	} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run(repo, "add", "-A")
	run(repo, "commit", "-m", "v2 branch commits")
	run(repo, "checkout", "main")

	// Create a worktree forked from v2, then query StatusAndDiffs with repo default baseBranch="main".
	wtDir := filepath.Join(t.TempDir(), "swift-harbor")
	_, actualWt, _, err := CreateWorktree(ctx, repo, wtDir, "feat/swift-harbor", "v2", false)
	if err != nil {
		t.Fatalf("CreateWorktree from v2: %v", err)
	}

	// Clean working tree must report 0 changes even though v2 differs from main.
	changes, err := StatusAndDiffs(ctx, actualWt, "main")
	if err != nil {
		t.Fatalf("StatusAndDiffs clean: %v", err)
	}
	if len(changes) != 0 {
		t.Fatalf("expected 0 working tree changes on clean v2 worktree, got %d (%+v)", len(changes), changes)
	}

	// Editing a single file must surface ONLY that file, never historical v2 commits.
	if err := os.WriteFile(filepath.Join(actualWt, "hello.go"), []byte("package demo\n\nfunc Hello() string { return \"v2-edit\" }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	changes, err = StatusAndDiffs(ctx, actualWt, "main")
	if err != nil {
		t.Fatalf("StatusAndDiffs dirty: %v", err)
	}
	if len(changes) != 1 || changes[0].Path != "hello.go" || changes[0].ChangeKind != "M" {
		t.Fatalf("expected only hello.go modified, got %+v", changes)
	}
}

func TestDiffSinceRefBoundsLargeFileReads(t *testing.T) {
	ctx := context.Background()
	repo := initSyntheticRepo(t)
	path := filepath.Join(repo, "large data.bin")
	write := func(prefix string, size int64) {
		t.Helper()
		if err := os.WriteFile(path, []byte(prefix), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(path, size); err != nil {
			t.Fatal(err)
		}
	}
	write("old", 8<<20)
	if _, err := runGit(ctx, repo, "add", "-A"); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, repo, "-c", "user.name=Synthetic", "-c", "user.email=test@example.test", "commit", "-m", "large blob"); err != nil {
		t.Fatal(err)
	}
	write("new", 9<<20)

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	changes, err := DiffSinceRef(ctx, repo, "HEAD")
	runtime.ReadMemStats(&after)
	if err != nil || len(changes) != 1 {
		t.Fatalf("got %d changes, err %v", len(changes), err)
	}
	padding := strings.Repeat("\x00", 4096-3)
	if changes[0].OldContent != "[file truncated: 8388608 bytes]\nold"+padding ||
		changes[0].NewContent != "[file truncated: 9437184 bytes]\nnew"+padding {
		t.Fatal("oversized binary content should preserve each size and raw prefix")
	}
	// Allow ample room for command setup, but not a full copy of either file.
	t.Logf("allocated %d bytes for two truncated previews", after.TotalAlloc-before.TotalAlloc)
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated >= 8<<20 {
		t.Fatalf("allocated %d bytes for two truncated previews", allocated)
	}
}

func TestReadDiffFileRejectsNamedPipeBeforeOpen(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a Unix FIFO")
	}
	dir := t.TempDir()
	pipe := filepath.Join(dir, "pipe")
	if err := exec.Command("mkfifo", pipe).Run(); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "sample.txt")
	if err := os.Symlink(pipe, link); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := readDiffFile(link)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("accepted a pipe as a diff source")
		}
	case <-time.After(2 * time.Second):
		// Release a blocked reader on regression.
		if f, err := os.OpenFile(pipe, os.O_RDWR, 0); err == nil {
			f.Close()
		}
		t.Fatal("diff reader waited for a pipe writer")
	}
}

func TestReadDiffContentBoundaries(t *testing.T) {
	text := strings.Repeat("x", 512*1024)
	for _, tc := range []struct{ input, want string }{
		{"", ""},
		{"\n plain text\n", "\n plain text\n"},
		{"x\x00y", "[binary file]"},
		{text, text},
		{text + "y", "[file truncated: 524289 bytes]\n" + text[:4096]},
	} {
		r := strings.NewReader(tc.input)
		got, err := readDiffContent(r, int64(len(tc.input)))
		if err != nil || got != tc.want {
			t.Fatalf("unexpected preview for %d bytes, err %v", len(tc.input), err)
		}
		if len(tc.input) > 512*1024 && len(tc.input)-r.Len() != 4096 {
			t.Fatalf("read %d bytes for a truncated preview", len(tc.input)-r.Len())
		}
	}
	if got, err := readDiffContent(strings.NewReader("short"), 20); got != "" || err == nil {
		t.Fatal("short read returned a partial preview")
	}
}

func TestReadDiffBlobErrors(t *testing.T) {
	repo := initSyntheticRepo(t)
	if got, err := readDiffBlob(t.Context(), repo, "HEAD:missing"); got != "" || err == nil {
		t.Fatal("missing blob accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got, err := readDiffBlob(ctx, repo, "HEAD:hello.go"); got != "" || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled read returned %q, %v", got, err)
	}
}

func TestDiffSinceRefCapturesCommittedTurnEdits(t *testing.T) {
	ctx := context.Background()
	repo := initSyntheticRepo(t)
	beforeHead := HeadSHA(ctx, repo)
	if beforeHead == "" {
		t.Fatal("expected non-empty initial HEAD SHA")
	}

	if err := os.WriteFile(filepath.Join(repo, "hello.go"), []byte("package demo\n\nfunc Hello() string { return \"committed\" }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "added.go"), []byte("package demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "hello.go", "added.go"}, {"commit", "-m", "turn edits"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=MyCode Test",
			"GIT_AUTHOR_EMAIL=test@mycode.local",
			"GIT_COMMITTER_NAME=MyCode Test",
			"GIT_COMMITTER_EMAIL=test@mycode.local",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}

	afterHead := HeadSHA(ctx, repo)
	if afterHead == "" || afterHead == beforeHead {
		t.Fatalf("expected HEAD to advance, before=%q after=%q", beforeHead, afterHead)
	}
	if !IsAncestor(ctx, repo, beforeHead, afterHead) {
		t.Fatalf("expected beforeHead %q to be ancestor of afterHead %q", beforeHead, afterHead)
	}

	// Working tree is clean vs HEAD (only untracked .env exists), so hello.go and added.go aren't in StatusAndDiffs,
	// while DiffSinceRef(beforeHead) captures both committed files cleanly.
	committed, err := DiffSinceRef(ctx, repo, beforeHead)
	if err != nil {
		t.Fatalf("DiffSinceRef: %v", err)
	}
	found := map[string]bool{}
	for _, ch := range committed {
		found[ch.Path] = true
	}
	if !found["hello.go"] || !found["added.go"] {
		t.Fatalf("expected hello.go and added.go in DiffSinceRef, got %+v", committed)
	}
}

func TestHeadReflogHelpersAndDiffBetweenRefs(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	remote := filepath.Join(tmp, "remote.git")
	work := filepath.Join(tmp, "work")
	other := filepath.Join(tmp, "other")

	run := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=MyCode Test",
			"GIT_AUTHOR_EMAIL=test@mycode.local",
			"GIT_COMMITTER_NAME=MyCode Test",
			"GIT_COMMITTER_EMAIL=test@mycode.local",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}

	run(tmp, "init", "--bare", "-b", "main", remote)
	run(tmp, "clone", remote, work)
	if err := os.WriteFile(filepath.Join(work, "base.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(work, "add", "base.txt")
	run(work, "commit", "-m", "init")
	run(work, "push", "-u", "origin", "main")

	// Push an upstream commit from another clone.
	run(tmp, "clone", remote, other)
	if err := os.WriteFile(filepath.Join(other, "upstream.txt"), []byte("from upstream\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(other, "add", "upstream.txt")
	run(other, "commit", "-m", "upstream change")
	run(other, "push", "origin", "main")

	// Fast-forward work to origin/main, then make a local commit.
	beforeCount := HeadReflogCount(ctx, work)
	if beforeCount <= 0 {
		t.Fatalf("expected positive reflog count, got %d", beforeCount)
	}
	run(work, "fetch", "origin")
	run(work, "merge", "--ff-only", "origin/main")
	afterPullSHA := HeadSHA(ctx, work)

	if err := os.WriteFile(filepath.Join(work, "local.txt"), []byte("local edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(work, "add", "local.txt")
	run(work, "commit", "-m", "local edit")
	afterCommitSHA := HeadSHA(ctx, work)

	afterCount := HeadReflogCount(ctx, work)
	if afterCount-beforeCount != 2 {
		t.Fatalf("expected 2 new reflog entries, got %d (before=%d after=%d)", afterCount-beforeCount, beforeCount, afterCount)
	}
	recent := HeadReflogRecent(ctx, work, afterCount-beforeCount)
	if len(recent) != 2 {
		t.Fatalf("expected 2 recent reflog entries, got %+v", recent)
	}
	if recent[0].SHA != afterPullSHA || IsLocalCommitReflog(recent[0].Subject) {
		t.Fatalf("expected first entry to be non-local merge fast-forward, got %+v", recent[0])
	}
	if recent[1].SHA != afterCommitSHA || !IsLocalCommitReflog(recent[1].Subject) {
		t.Fatalf("expected second entry to be local commit, got %+v", recent[1])
	}

	between, err := DiffBetweenRefs(ctx, work, afterPullSHA, afterCommitSHA)
	if err != nil {
		t.Fatalf("DiffBetweenRefs: %v", err)
	}
	if len(between) != 1 || between[0].Path != "local.txt" || between[0].ChangeKind != "A" {
		t.Fatalf("expected only local.txt added between pull and commit, got %+v", between)
	}

	if ts, ok := CommitTimestamp(ctx, work, afterCommitSHA); !ok || ts <= 0 {
		t.Fatalf("expected valid commit timestamp, got ts=%d ok=%v", ts, ok)
	}
}

func TestIsLocalCommitReflog(t *testing.T) {
	cases := []struct {
		subject string
		want    bool
	}{
		{"commit: add feature", true},
		{"commit (initial): init", true},
		{"commit (amend): refine message", true},
		{"commit (cherry-pick): port fix", true},
		{"commit (revert): undo commit", true},
		{"cherry-pick: port fix", true},
		{"revert: undo commit", true},
		{"merge origin/main: Fast-forward", false},
		{"merge origin/main: Merge made by the 'ort' strategy.", false},
		{"pull: Fast-forward", false},
		{"pull --no-rebase: Merge made by the 'ort' strategy.", false},
		{"commit (merge): Merge remote-tracking branch 'origin/main'", false},
		{"checkout: moving from feat/a to main", false},
		{"reset: moving to origin/main", false},
		{"rebase (start): checkout origin/main", false},
		{"rebase (pick): replay commit", false},
		{"rebase (finish): returning to refs/heads/feat/a", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := IsLocalCommitReflog(tc.subject); got != tc.want {
			t.Errorf("IsLocalCommitReflog(%q) = %v, want %v", tc.subject, got, tc.want)
		}
	}
}

func TestParseGitRemote(t *testing.T) {
	cases := []struct {
		remote   string
		wantHost string
		wantSlug string
	}{
		{"https://github.com/acme/demo.git", "github.com", "acme/demo"},
		{"https://www.github.com/acme/demo/", "github.com", "acme/demo"},
		{"git@github.com:acme/demo.git", "github.com", "acme/demo"},
		{"ssh://git@github.com:22/acme/demo.git", "github.com", "acme/demo"},
		{"https://gitlab.com/group/sub/proj.git", "gitlab.com", "group/sub/proj"},
		{"git@gitlab.com:group/sub/proj.git", "gitlab.com", "group/sub/proj"},
		{"/local/path/repo", "", ""},
		{"", "", ""},
	}
	for _, tc := range cases {
		host, slug := ParseGitRemote(tc.remote)
		if host != tc.wantHost || slug != tc.wantSlug {
			t.Errorf("ParseGitRemote(%q) = (%q, %q), want (%q, %q)", tc.remote, host, slug, tc.wantHost, tc.wantSlug)
		}
	}
}

func TestFileDiffAgainstBase(t *testing.T) {
	ctx := context.Background()
	repo := initSyntheticRepo(t)
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=MyCode Test",
			"GIT_AUTHOR_EMAIL=test@mycode.local",
			"GIT_COMMITTER_NAME=MyCode Test",
			"GIT_COMMITTER_EMAIL=test@mycode.local",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}

	// Create a nested unchanged file on main before branching.
	nestedDir := filepath.Join(repo, "pkg", "ui")
	if err := os.MkdirAll(nestedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nestedDir, "view.go"), []byte("package ui\n\nconst v = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(repo, "add", "-A")
	run(repo, "commit", "-m", "add pkg/ui/view.go")

	// Branch off main and commit edits to pkg/ui/view.go so git status is clean.
	run(repo, "checkout", "-b", "feat/branch-diff")
	if err := os.WriteFile(filepath.Join(nestedDir, "view.go"), []byte("package ui\n\nconst v = 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(repo, "add", "-A")
	run(repo, "commit", "-m", "update view.go on feature branch")

	// Working tree is clean (StatusAndDiffs returns 0 files).
	dirty, err := StatusAndDiffs(ctx, repo, "main")
	if err != nil {
		t.Fatalf("StatusAndDiffs: %v", err)
	}
	if len(dirty) != 0 {
		t.Fatalf("expected clean working tree, got %d changes", len(dirty))
	}

	// FileDiffAgainstBase finds the committed change by exact path and by unique basename.
	ch, err := FileDiffAgainstBase(ctx, repo, "main", "pkg/ui/view.go")
	if err != nil {
		t.Fatalf("FileDiffAgainstBase exact: %v", err)
	}
	if ch == nil || ch.Path != "pkg/ui/view.go" || ch.ChangeKind != "M" ||
		!strings.Contains(ch.OldContent, "const v = 1") || !strings.Contains(ch.NewContent, "const v = 2") {
		t.Fatalf("unexpected FileDiffAgainstBase exact result: %+v", ch)
	}

	chByName, err := FileDiffAgainstBase(ctx, repo, "main", "view.go")
	if err != nil {
		t.Fatalf("FileDiffAgainstBase basename: %v", err)
	}
	if chByName == nil || chByName.Path != "pkg/ui/view.go" {
		t.Fatalf("expected basename lookup to resolve pkg/ui/view.go, got %+v", chByName)
	}

	// Unchanged files return (nil, nil).
	unchanged, err := FileDiffAgainstBase(ctx, repo, "main", "hello.go")
	if err != nil {
		t.Fatalf("FileDiffAgainstBase unchanged: %v", err)
	}
	if unchanged != nil {
		t.Fatalf("expected nil for unchanged file hello.go, got %+v", unchanged)
	}
}

func initSyntheticRepoAt(t *testing.T, dir, branch, fileName, content string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=MyCode Test",
			"GIT_AUTHOR_EMAIL=test@mycode.local",
			"GIT_COMMITTER_NAME=MyCode Test",
			"GIT_COMMITTER_EMAIL=test@mycode.local",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
		}
	}
	run("init", "-b", branch)
	if err := os.WriteFile(filepath.Join(dir, fileName), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", fileName)
	run("commit", "-m", "initial commit")
}

func TestInspectWorkspaceGitPlainAndMultiRepo(t *testing.T) {
	ctx := context.Background()

	// 1. Regular Git repository (even with an origin remote, display name stays short folder name without owner/ prefix).
	gitDir := filepath.Join(t.TempDir(), "mymail")
	initSyntheticRepoAt(t, gitDir, "main", "README.md", "# mymail\n")
	if _, err := runGit(ctx, gitDir, "remote", "add", "origin", "git@github.com:wfu-work/mymail.git"); err != nil {
		t.Fatalf("add origin remote: %v", err)
	}
	gitInfo, err := InspectWorkspace(ctx, gitDir)
	if err != nil {
		t.Fatalf("InspectWorkspace(gitDir): %v", err)
	}
	if !gitInfo.IsGit || len(gitInfo.SubRepos) != 0 || gitInfo.Name != "mymail" || gitInfo.RemoteHost != "github.com" || gitInfo.RemoteSlug != "wfu-work/mymail" {
		t.Fatalf("expected regular Git repo named 'mymail' with preserved remote slug, got %+v", gitInfo)
	}

	// 2. Plain non-Git folder.
	plainDir := filepath.Join(t.TempDir(), "notes-workspace")
	if err := os.MkdirAll(plainDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(plainDir, "todo.md"), []byte("# Notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	plainInfo, err := InspectWorkspace(ctx, plainDir)
	if err != nil {
		t.Fatalf("InspectWorkspace(plainDir): %v", err)
	}
	if plainInfo.IsGit || plainInfo.Name != "notes-workspace" || len(plainInfo.SubRepos) != 0 {
		t.Fatalf("expected plain non-Git folder, got %+v", plainInfo)
	}

	// 3. Non-existent directory fails cleanly.
	if _, err := InspectWorkspace(ctx, filepath.Join(t.TempDir(), "does-not-exist")); err == nil {
		t.Fatalf("expected error for missing directory")
	}

	// 4. Multi-repo parent folder (depth 1 & depth 2, skipping hidden and node_modules).
	parent := filepath.Join(t.TempDir(), "acme-suite")
	initSyntheticRepoAt(t, filepath.Join(parent, "api"), "main", "server.go", "package api\n")
	initSyntheticRepoAt(t, filepath.Join(parent, "web"), "develop", "index.ts", "export const v = 1;\n")
	initSyntheticRepoAt(t, filepath.Join(parent, "services", "auth"), "main", "auth.go", "package auth\n")
	initSyntheticRepoAt(t, filepath.Join(parent, ".hidden-repo"), "main", "x.txt", "hidden\n")
	initSyntheticRepoAt(t, filepath.Join(parent, "node_modules", "ignored-pkg"), "main", "x.txt", "ignored\n")

	multiInfo, err := InspectWorkspace(ctx, parent)
	if err != nil {
		t.Fatalf("InspectWorkspace(parent): %v", err)
	}
	if multiInfo.IsGit || multiInfo.Name != "acme-suite" {
		t.Fatalf("expected multi-repo non-Git parent, got %+v", multiInfo)
	}
	if len(multiInfo.SubRepos) != 3 {
		t.Fatalf("expected 3 discovered sub-repos, got %d: %+v", len(multiInfo.SubRepos), multiInfo.SubRepos)
	}
	wantRels := []string{"api", "services/auth", "web"}
	for i, wantRel := range wantRels {
		sub := multiInfo.SubRepos[i]
		if sub.RelPath != wantRel || !sub.IsGit {
			t.Fatalf("sub[%d] = %+v, want RelPath=%q IsGit=true", i, sub, wantRel)
		}
	}
	if multiInfo.SubRepos[2].BaseBranch != "develop" {
		t.Fatalf("expected web sub-repo base branch develop, got %q", multiInfo.SubRepos[2].BaseBranch)
	}

	// 5. MultiRepoStatusAndDiffs aggregates edits across child repos with relative prefixes.
	clean, err := MultiRepoStatusAndDiffs(ctx, parent, wantRels)
	if err != nil {
		t.Fatalf("MultiRepoStatusAndDiffs clean: %v", err)
	}
	if len(clean) != 0 {
		t.Fatalf("expected 0 clean changes, got %+v", clean)
	}

	if err := os.WriteFile(filepath.Join(parent, "api", "server.go"), []byte("package api\n// updated\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parent, "web", "new.ts"), []byte("export const n = 2;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	changes, err := MultiRepoStatusAndDiffs(ctx, parent, wantRels)
	if err != nil {
		t.Fatalf("MultiRepoStatusAndDiffs dirty: %v", err)
	}
	byPath := map[string]FileChange{}
	for _, ch := range changes {
		byPath[ch.Path] = ch
	}
	if ch, ok := byPath["api/server.go"]; !ok || ch.ChangeKind != "M" || !strings.Contains(ch.NewContent, "updated") {
		t.Fatalf("expected prefixed api/server.go modification, got %+v", byPath)
	}
	if ch, ok := byPath["web/new.ts"]; !ok || ch.ChangeKind != "A" {
		t.Fatalf("expected prefixed web/new.ts addition, got %+v", byPath)
	}
}

func TestInspectRepoClassifiesNonGitDir(t *testing.T) {
	resetGitBinaryCacheForTest()
	t.Cleanup(resetGitBinaryCacheForTest)

	plainDir := t.TempDir()
	_, err := InspectRepo(context.Background(), plainDir)
	if !errors.Is(err, ErrNotGitRepo) {
		t.Fatalf("expected ErrNotGitRepo for non-git dir, got: %v", err)
	}
	if errors.Is(err, ErrGitUnavailable) {
		t.Fatalf("non-git dir must not be classified as ErrGitUnavailable: %v", err)
	}
}

func TestRunGitFallsBackOnXCRunErrorAndCachesWorkingBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell stub test")
	}

	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not installed")
	}
	repoDir := initSyntheticRepo(t)

	// Put a broken macOS xcrun stub named "git" first on PATH.
	stubDir := t.TempDir()
	brokenGit := filepath.Join(stubDir, "git")
	stubScript := "#!/bin/sh\necho 'xcrun: error: unable to load libxcrun (dlopen(/Library/Developer/CommandLineTools/usr/lib/libxcrun.dylib, 0x0005))' >&2\nexit 1\n"
	if err := os.WriteFile(brokenGit, []byte(stubScript), 0o755); err != nil {
		t.Fatal(err)
	}

	prevFallbacks := gitFallbackCandidates
	gitFallbackCandidates = []string{filepath.Join(t.TempDir(), "missing-git"), realGit}
	resetGitBinaryCacheForTest()
	t.Cleanup(func() {
		gitFallbackCandidates = prevFallbacks
		resetGitBinaryCacheForTest()
	})
	t.Setenv("PATH", stubDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	info, err := InspectRepo(context.Background(), repoDir)
	if err != nil {
		t.Fatalf("expected InspectRepo to recover via fallback git, got: %v", err)
	}
	if info.BaseBranch != "main" {
		t.Fatalf("expected base branch main, got %q", info.BaseBranch)
	}
	if cached := cachedGitBinary(); cached != realGit {
		t.Fatalf("expected working fallback %q to be cached, got %q", realGit, cached)
	}
}

func TestInspectRepoClassifiesXCRunAndDubiousOwnershipAccurately(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell stub test")
	}

	t.Run("xcrun broken with no fallback", func(t *testing.T) {
		stubDir := t.TempDir()
		brokenGit := filepath.Join(stubDir, "git")
		stubScript := "#!/bin/sh\necho 'xcrun: error: unable to load libxcrun (dlopen(/Library/Developer/CommandLineTools/usr/lib/libxcrun.dylib, 0x0005))' >&2\nexit 1\n"
		if err := os.WriteFile(brokenGit, []byte(stubScript), 0o755); err != nil {
			t.Fatal(err)
		}

		prevFallbacks := gitFallbackCandidates
		gitFallbackCandidates = nil
		resetGitBinaryCacheForTest()
		t.Cleanup(func() {
			gitFallbackCandidates = prevFallbacks
			resetGitBinaryCacheForTest()
		})
		t.Setenv("PATH", stubDir)

		_, err := InspectRepo(context.Background(), t.TempDir())
		if !errors.Is(err, ErrGitUnavailable) {
			t.Fatalf("expected ErrGitUnavailable for broken xcrun, got: %v", err)
		}
		if errors.Is(err, ErrNotGitRepo) {
			t.Fatalf("broken xcrun must not be mislabeled as ErrNotGitRepo: %v", err)
		}
		if !strings.Contains(err.Error(), "xcode-select --install") {
			t.Fatalf("expected actionable xcode-select hint, got: %v", err)
		}

		// InspectWorkspace must propagate ErrGitUnavailable for a .git folder,
		// while still allowing a plain non-Git folder to open.
		fakeRepo := t.TempDir()
		if err := os.MkdirAll(filepath.Join(fakeRepo, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := InspectWorkspace(context.Background(), fakeRepo); !errors.Is(err, ErrGitUnavailable) {
			t.Fatalf("expected InspectWorkspace on .git dir to return ErrGitUnavailable, got: %v", err)
		}
		plainInfo, err := InspectWorkspace(context.Background(), t.TempDir())
		if err != nil || plainInfo.IsGit {
			t.Fatalf("expected InspectWorkspace on plain dir to succeed without git, got info=%+v err=%v", plainInfo, err)
		}
	})

	t.Run("dubious ownership is not mislabeled as not a git repo", func(t *testing.T) {
		stubDir := t.TempDir()
		stubGit := filepath.Join(stubDir, "git")
		stubScript := "#!/bin/sh\necho 'fatal: detected dubious ownership in repository at /tmp/demo' >&2\nexit 128\n"
		if err := os.WriteFile(stubGit, []byte(stubScript), 0o755); err != nil {
			t.Fatal(err)
		}

		prevFallbacks := gitFallbackCandidates
		gitFallbackCandidates = nil
		resetGitBinaryCacheForTest()
		t.Cleanup(func() {
			gitFallbackCandidates = prevFallbacks
			resetGitBinaryCacheForTest()
		})
		t.Setenv("PATH", stubDir)

		_, err := InspectRepo(context.Background(), t.TempDir())
		if err == nil {
			t.Fatal("expected error for dubious ownership")
		}
		if errors.Is(err, ErrNotGitRepo) || errors.Is(err, ErrGitUnavailable) {
			t.Fatalf("dubious ownership should not be mislabeled as ErrNotGitRepo or ErrGitUnavailable: %v", err)
		}
		if !strings.Contains(err.Error(), "dubious ownership") {
			t.Fatalf("expected original dubious ownership message preserved, got: %v", err)
		}
	})
}
