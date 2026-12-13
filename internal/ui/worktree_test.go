package mycodeui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"mycode/internal/git"
)

func TestDesktopWorktreeDeleteAnyway(t *testing.T) {
	for _, tc := range []struct {
		name, locale, openLabel, deleteLabel string
		dark                                 bool
	}{
		{"light-en", "en", "Delete Worktree", "Delete Anyway", false},
		{"dark-zh", "zh-Hans", "删除 Worktree", "直接删除", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			runSyntheticGit(t, root, "init", "-b", "main")
			runSyntheticGit(t, root, "commit", "--allow-empty", "-m", "initial")
			if err := os.WriteFile(filepath.Join(root, ".git", "info", "exclude"), []byte("draft.txt\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			branch, path, _, err := git.CreateWorktree(context.Background(), root, filepath.Join(t.TempDir(), "task"), "task/synthetic", "main", false)
			if err != nil {
				t.Fatal(err)
			}
			runSyntheticGit(t, path, "commit", "--allow-empty", "-m", "retain me")
			if err := os.WriteFile(filepath.Join(path, "draft.txt"), []byte("draft\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			app, tester := newHeadlessApp(tc.dark, tc.locale)
			thread := app.activeThread()
			thread.IsDemo, thread.Status = false, StatusReady
			thread.Branch, thread.WorktreePath, thread.BaseBranch = branch, path, "main"
			thread.Messages, thread.Files = nil, nil
			app.repoByID(thread.RepoID).Path = root
			app.ShowDiff = true
			sibling := &Thread{ID: "th-sibling", RepoID: thread.RepoID, Branch: branch, WorktreePath: path, Status: StatusReady}
			app.Threads = append(app.Threads, sibling)
			app.Sync()
			tester.Frame()
			synctest.Test(t, func(t *testing.T) {
				if err := tester.Click(tc.openLabel); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
			})
			tester.Advance(260 * time.Millisecond)
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				// The CPU renderer shares its worker pool across tests.
				savePNG(t, filepath.Join(dir, "mycode-worktree-delete-anyway-"+tc.name+".png"), tester.Image())
			}
			synctest.Test(t, func(t *testing.T) {
				if err := tester.Click(tc.deleteLabel); err != nil {
					t.Fatalf("expected a direct delete action for protected files: %v", err)
				}
				synctest.Wait()
			})
			tester.Frame()
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("worktree directory still exists: %v", err)
			}
			if app.ConfirmDelete.Open || app.threadByID(thread.ID) != nil || app.threadByID(sibling.ID) != nil {
				t.Fatal("confirmed removal did not close the modal and remove the worktree sessions")
			}
			runSyntheticGit(t, root, "show-ref", "--verify", "refs/heads/"+branch)
		})
	}
}

func TestDesktopWorktreeRemovalRetainsSessionsOnRefusal(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	runSyntheticGit(t, root, "init", "-b", "main")
	runSyntheticGit(t, root, "commit", "--allow-empty", "-m", "initial")
	branch, path, _, err := git.CreateWorktree(ctx, root, filepath.Join(t.TempDir(), "task"), "task/synthetic", "main", false)
	if err != nil {
		t.Fatal(err)
	}
	draft := filepath.Join(path, "draft.txt")
	if err := os.WriteFile(draft, []byte("draft\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, dark := range []bool{false, true} {
		app, tester := newHeadlessApp(dark, "en")
		thread := app.activeThread()
		thread.IsDemo, thread.Status = false, StatusReady
		thread.Branch, thread.WorktreePath, thread.BaseBranch = branch, path, "main"
		thread.Messages, thread.Files = nil, nil
		app.repoByID(thread.RepoID).Path = root
		app.ShowDiff = true
		sibling := &Thread{ID: "th-sibling", RepoID: thread.RepoID, Branch: branch, WorktreePath: path, Status: StatusReady}
		app.Threads = append(app.Threads, sibling)
		preview, err := git.InspectWorktreeRemoval(ctx, root, path, "main")
		if err != nil || preview.Uncommitted != 1 {
			t.Fatalf("preview = %+v, %v", preview, err)
		}
		app.ConfirmDelete = ConfirmDeleteState{Open: true, ThreadID: thread.ID, Branch: branch, WorktreePath: path, Inspection: preview}
		app.Sync()
		tester.Advance(260 * time.Millisecond)
		if !tester.HasText("Files with uncommitted changes (1).") || tester.HasExactText("Delete") || tester.HasExactText("Delete Anyway") {
			t.Fatal("uncommitted changes must leave only the refresh and cancel actions")
		}
		if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
			mode := "light"
			if dark {
				mode = "dark"
			}
			savePNG(t, filepath.Join(dir, "mycode-worktree-protected-"+mode+".png"), tester.Image())
		}
		adapter := &desktopRemoteAdapter{app: app}
		deleteThread := func(discardIgnored bool) error {
			result := make(chan error, 1)
			go func() { result <- adapter.DeleteThread(t.Context(), thread.ID, true, discardIgnored) }()
			frameUntil(t, tester, "remote worktree removal", func() bool { return len(result) > 0 })
			return <-result
		}
		if err := deleteThread(false); !errors.Is(err, git.ErrWorktreeDirty) {
			t.Fatalf("wanted a dirty worktree error, got %v", err)
		}
		if app.threadByID(thread.ID) == nil || app.threadByID(sibling.ID) == nil {
			t.Fatal("sessions disappeared after Git refused removal")
		}
		if _, err := os.Stat(draft); err != nil {
			t.Fatalf("draft disappeared after refusal: %v", err)
		}
		if dark {
			if err := os.WriteFile(filepath.Join(root, ".git", "info", "exclude"), []byte("draft.txt\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			var ignored *git.WorktreeIgnoredError
			if err := deleteThread(false); !errors.As(err, &ignored) || ignored.Count != 1 {
				t.Fatalf("expected confirmation for one ignored path, got %v", err)
			}
			if err := deleteThread(true); err != nil {
				t.Fatal(err)
			}
			if app.threadByID(thread.ID) != nil || app.threadByID(sibling.ID) != nil {
				t.Fatal("removed worktree still has sessions")
			}
		}
	}
}

func TestAddLocalRepoErrorToastClassification(t *testing.T) {
	unavail := addLocalRepoErrorToast("zh-Hans", fmt.Errorf("%w: xcrun failed", git.ErrGitUnavailable))
	if !strings.Contains(unavail, "本机 Git 环境异常") || strings.Contains(unavail, "无法打开目录") {
		t.Fatalf("unexpected git unavailable toast: %q", unavail)
	}

	notRepo := addLocalRepoErrorToast("zh-Hans", fmt.Errorf("%w: fatal", git.ErrNotGitRepo))
	if !strings.Contains(notRepo, "无法打开目录") {
		t.Fatalf("unexpected not-a-repo toast: %q", notRepo)
	}

	other := addLocalRepoErrorToast("en", errors.New("detected dubious ownership"))
	if !strings.Contains(other, "dubious ownership") || strings.Contains(other, "Could not open folder") {
		t.Fatalf("unexpected generic git error toast: %q", other)
	}
}
