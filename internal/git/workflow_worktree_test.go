package git

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func workflowFixture(t *testing.T, root, name string) WorkflowTree {
	t.Helper()
	branch, path, _, err := CreateWorktree(t.Context(), root, filepath.Join(root, ".worktrees", name), "feat/"+name, "main", false)
	if err != nil {
		t.Fatal(err)
	}
	return WorkflowTree{Root: root, Path: path, Branch: branch, Base: "main"}
}

func workflowCommit(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(t.Context(), dir, "add", "--", name); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(t.Context(), dir, "commit", "-m", "synthetic"); err != nil {
		t.Fatal(err)
	}
}

func reviewed(t *testing.T, w WorkflowTree) WorkflowTreeResult {
	t.Helper()
	got, err := w.Apply(t.Context(), WorkflowTreeRequest{Action: "review"})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func reviewedAction(r WorkflowTreeResult, a string) WorkflowTreeRequest {
	return WorkflowTreeRequest{Action: a, Head: r.Head, Target: r.Target}
}

func TestWorkflowTreeMergeParallelAndClean(t *testing.T) {
	root := initSyntheticRepo(t)
	if err := os.Remove(filepath.Join(root, ".env")); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	a, b := workflowFixture(t, root, "a"), workflowFixture(t, root, "b")
	workflowCommit(t, a.Path, "one", "branch A")
	workflowCommit(t, b.Path, "two", "branch B")
	ra, rb := reviewed(t, a), reviewed(t, b)
	if !ra.TargetReady || ra.Commits != 1 || ra.Count != 1 || ra.File != "one" || ra.After != "branch A" || ra.Before != "" || ra.Unavailable {
		t.Fatalf("review: %+v", ra)
	}
	if _, err := a.Apply(ctx, reviewedAction(ra, "cleanup")); !errors.Is(err, ErrWorkflowTreeChanged) {
		t.Fatalf("unmerged cleanup: %v", err)
	}
	if _, err := a.Apply(ctx, reviewedAction(ra, "merge")); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Apply(ctx, reviewedAction(rb, "merge")); !errors.Is(err, ErrWorkflowTreeChanged) {
		t.Fatalf("stale approval: %v", err)
	}
	rb = reviewed(t, b)
	if rb.Count != 1 || rb.File != "two" {
		t.Fatalf("unrelated changes included: %+v", rb)
	}
	if _, err := b.Apply(ctx, reviewedAction(rb, "merge")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"one", "two"} {
		if _, err := os.Stat(filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	ra = reviewed(t, a)
	if ra.Commits != 0 || ra.Count != 0 {
		t.Fatalf("merged: %+v", ra)
	}
	if _, err := a.Apply(ctx, reviewedAction(ra, "cleanup")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(a.Path); !os.IsNotExist(err) || !branchExists(ctx, root, a.Branch) {
		t.Fatal("expected clean checkout removed and branch preserved")
	}
}

func TestWorkflowTreeProtectsPendingAndIgnoredChanges(t *testing.T) {
	root := initSyntheticRepo(t)
	ctx := t.Context()
	w := workflowFixture(t, root, "task")
	// An unrelated untracked file at the destination blocks automatic merges.
	if r := reviewed(t, w); r.TargetReady {
		t.Fatal("dirty target marked ready")
	}
	if err := os.Remove(filepath.Join(root, ".env")); err != nil {
		t.Fatal(err)
	}
	r := reviewed(t, w)
	if err := os.WriteFile(filepath.Join(w.Path, "draft"), []byte("draft"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Apply(ctx, reviewedAction(r, "cleanup")); !errors.Is(err, ErrWorktreeDirty) {
		t.Fatalf("dirty cleanup: %v", err)
	}
	if r := reviewed(t, w); r.Count != 1 || !r.Local || r.After != "draft" || r.Uncommitted != 1 {
		t.Fatalf("preview: %+v", r)
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "info", "exclude"), []byte("draft\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if r := reviewed(t, w); r.Ignored != 1 || r.Uncommitted != 0 {
		t.Fatalf("ignored status: %+v", r)
	}
	if _, err := w.Apply(ctx, reviewedAction(r, "cleanup")); !errors.Is(err, ErrWorktreeDirty) {
		t.Fatalf("ignored cleanup: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(w.Path, "draft")); err != nil || string(got) != "draft" {
		t.Fatal("draft lost")
	}
	if _, err := runGit(ctx, w.Path, "checkout", "-b", "replacement"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Apply(ctx, WorkflowTreeRequest{Action: "review"}); !errors.Is(err, ErrWorkflowTreeChanged) {
		t.Fatalf("replaced branch: %v", err)
	}
}

func TestWorkflowTreeConflictLeavesTargetAlone(t *testing.T) {
	root := initSyntheticRepo(t)
	if err := os.Remove(filepath.Join(root, ".env")); err != nil {
		t.Fatal(err)
	}
	w := workflowFixture(t, root, "conflict")
	workflowCommit(t, w.Path, "hello.go", "branch\n")
	workflowCommit(t, root, "hello.go", "main\n")
	r := reviewed(t, w)
	if _, err := w.Apply(t.Context(), reviewedAction(r, "merge")); !errors.Is(err, ErrWorkflowMergeConflict) {
		t.Fatalf("conflict: %v", err)
	}
	if !workflowTargetClean(t.Context(), root) || HeadSHA(t.Context(), root) != r.Target {
		t.Fatal("target changed")
	}
	if _, err := os.Stat(filepath.Join(root, ".git", "MERGE_HEAD")); !os.IsNotExist(err) {
		t.Fatal("conflicted merge was started")
	}
}

func TestWorkflowTreePreviewPendingAndCommittedFiles(t *testing.T) {
	root := initSyntheticRepo(t)
	w := workflowFixture(t, root, "preview")
	workflowCommit(t, w.Path, "README.md", "committed\n")
	if err := os.WriteFile(filepath.Join(w.Path, "README.md"), []byte("pending\n"), 0600); err != nil {
		t.Fatal(err)
	}
	r := reviewed(t, w)
	if r.Count != 2 || r.Local || r.After != "committed\n" || r.Uncommitted != 1 {
		t.Fatalf("committed: %+v", r)
	}
	req := reviewedAction(r, "diff")
	req.Index = 1
	pending, err := w.Apply(t.Context(), req)
	if err != nil || !pending.Local || pending.Before != "committed\n" || pending.After != "pending\n" {
		t.Fatalf("pending: %+v (%v)", pending, err)
	}
	req.Index = 2
	if _, err := w.Apply(t.Context(), req); !errors.Is(err, ErrWorkflowTreeChanged) {
		t.Fatalf("out-of-range page accepted: %v", err)
	}
	// Guard an ignored or untracked symlink whose destination is not in the checkout.
	if err := os.Symlink(filepath.Join(root, ".env"), filepath.Join(w.Path, "external")); err == nil {
		req.Index = 2
		link, err := w.Apply(t.Context(), req)
		if err != nil || !link.Unavailable || link.After != "" {
			t.Fatalf("external link was followed: %+v %v", link, err)
		}
	}
}
