package mycodeui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"mycode/internal/git"
)

func branchTestApp(t *testing.T, dir, locale string, dark bool) (*App, *ui.Tester, *Thread) {
	t.Helper()
	a, v := newHeadlessApp(dark, locale)
	th := a.activeThread()
	r := a.repoByID(th.RepoID)
	*r = Repo{ID: r.ID, Name: "myphone", Path: dir, BaseBranch: "main", Branches: []string{"main"}}
	th.IsDemo = false
	th.Branch, th.BaseBranch, th.WorktreePath, th.Workspace = "main", "main", dir, WorkspaceMainRepo
	th.Messages = []*Message{{ID: "m-1", IsUser: true, Text: "Check the current branch"}}
	th.Status = StatusReady
	a.Sync()
	v.Frame()
	return a, v, th
}

func TestBranchPickerCheckout(t *testing.T) {
	for _, tc := range []struct {
		lang string
		dark bool
	}{{"zh-Hans", false}, {"en", true}} {
		t.Run(tc.lang, func(t *testing.T) {
			dir := t.TempDir()
			initSynthGitRepo(t, dir, "main")
			for _, b := range []string{"feature/image-viewer", "release/1.0", "fix/editor"} {
				runSyntheticGit(t, dir, "branch", b)
			}
			runSyntheticGit(t, dir, "worktree", "add", filepath.Join(t.TempDir(), "editor"), "fix/editor")
			runSyntheticGit(t, dir, "remote", "add", "origin", dir)
			runSyntheticGit(t, dir, "update-ref", "refs/remotes/origin/feature/design", "HEAD")
			a, v, th := branchTestApp(t, dir, tc.lang, tc.dark)
			other := &Thread{ID: "another", RepoID: th.RepoID, Workspace: WorkspaceMainRepo, WorktreePath: dir, Branch: "main", BaseBranch: "main", Status: StatusReady}
			a.Threads = append(a.Threads, other)
			click := func(label string) {
				t.Helper()
				if err := v.Click(label); err != nil {
					t.Fatal(err)
				}
				v.Frame()
			}
			click(a.t("branch.switch"))
			frameUntil(t, v, "local and remote branches", func() bool { return v.HasText("feature/image-viewer") && v.HasText("origin/feature/design") })
			if !v.HasText(a.t("branch.occupied")) {
				t.Fatal("other checkout not marked occupied")
			}
			v.Advance(300 * time.Millisecond)
			if dest := os.Getenv("MYCODE_SCREENSHOT_DIR"); dest != "" {
				savePNG(t, filepath.Join(dest, "mycode-branch-menu-"+tc.lang+".png"), v.Image())
			}
			v.Type("image")
			v.Frame()
			if v.HasText("release/1.0") || !v.HasText("feature/image-viewer") {
				t.Fatal("branch filter failed")
			}
			click("feature/image-viewer")
			frameUntil(t, v, "branch switch", func() bool { return th.Branch == "feature/image-viewer" })
			if got := runSyntheticGit(t, dir, "branch", "--show-current"); got != th.Branch || other.Branch != got || other.BaseBranch != "main" || th.BaseBranch != "main" {
				t.Fatalf("inconsistent branch %q/%q/%q", got, th.Branch, other.Branch)
			}
			v.Advance(400 * time.Millisecond)
			if dest := os.Getenv("MYCODE_SCREENSHOT_DIR"); dest != "" {
				savePNG(t, filepath.Join(dest, "mycode-branch-active-"+tc.lang+".png"), v.Image())
			}
			click("Copy branch " + th.Branch)
			if v.Clipboard() != th.Branch {
				t.Fatal("branch name copy regressed")
			}
			click(a.t("branch.copyProjectPath") + " · myphone")
			if v.Clipboard() != dir {
				t.Fatal("project path not copied")
			}
			// An external checkout at the same commit still changes the branch.
			runSyntheticGit(t, dir, "switch", "main")
			a.refreshVisibleBranches()
			frameUntil(t, v, "external checkout", func() bool { return th.Branch == "main" && other.Branch == "main" })
		})
	}
}

func TestBranchPickerFolderAndSubrepos(t *testing.T) {
	dir := t.TempDir()
	a, v, th := branchTestApp(t, dir, "en", false)
	r := a.repoByID(th.RepoID)
	r.NonGit = true
	th.Branch = ""
	a.Sync()
	v.Frame()
	if _, ok := v.Find(a.t("branch.switch")); ok {
		t.Fatal("plain folder showed branch picker")
	}
	r.SubRepos = []string{"client", "server"}
	for _, name := range r.SubRepos {
		path := filepath.Join(dir, name)
		initSynthGitRepo(t, path, "main")
		runSyntheticGit(t, path, "branch", "test")
	}
	a.Sync()
	v.Frame()
	if err := v.Click(a.t("branch.switch")); err != nil {
		t.Fatal(err)
	}
	frameUntil(t, v, "grouped branches", func() bool {
		_, ok := v.Find("server · test")
		_, ready := v.Find("client · test")
		return ready && ok
	})
	if err := v.Click("server · test"); err != nil {
		t.Fatal(err)
	}
	state := a.checkouts[filepath.Join(dir, "server")]
	frameUntil(t, v, "subrepo switch", func() bool { return state.list.Current == "test" })
	if th.Branch != "" || runSyntheticGit(t, filepath.Join(dir, "client"), "branch", "--show-current") != "main" || runSyntheticGit(t, filepath.Join(dir, "server"), "branch", "--show-current") != "test" {
		t.Fatal("switched wrong repository")
	}
}

func TestBranchCheckoutProtectsChanges(t *testing.T) {
	dir := t.TempDir()
	initSynthGitRepo(t, dir, "main")
	runSyntheticGit(t, dir, "switch", "-c", "feature")
	path := filepath.Join(dir, "README.md")
	if err := os.WriteFile(path, []byte("new branch\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runSyntheticGit(t, dir, "commit", "-am", "feature")
	runSyntheticGit(t, dir, "switch", "main")
	if err := os.WriteFile(path, []byte("keep my work\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := git.SwitchBranch(ctx, dir, git.Branch{Name: "feature"}); err == nil {
		t.Fatal("overwriting dirty files should fail")
	}
	if got, _ := os.ReadFile(path); string(got) != "keep my work\n" || runSyntheticGit(t, dir, "branch", "--show-current") != "main" {
		t.Fatal("dirty files or current branch lost")
	}
	if err := git.SwitchBranch(ctx, dir, git.Branch{Name: "--force"}); !errors.Is(err, git.ErrBranchChanged) {
		t.Fatal("invalid option accepted")
	}
	runSyntheticGit(t, dir, "remote", "add", "origin", dir)
	runSyntheticGit(t, dir, "update-ref", "refs/remotes/origin/design", "main")
	if err := git.SwitchBranch(ctx, dir, git.Branch{Remote: "origin", Name: "design"}); err != nil {
		t.Fatal(err)
	}
	if got := runSyntheticGit(t, dir, "rev-parse", "--abbrev-ref", "@{upstream}"); got != "origin/design" {
		t.Fatalf("wrong upstream %q", got)
	}
	if got, _ := os.ReadFile(path); string(got) != "keep my work\n" {
		t.Fatal("non-conflicting changes lost")
	}
	runSyntheticGit(t, dir, "switch", "--detach")
	list, err := git.ReadBranches(ctx, dir)
	if err != nil || list.Current != "" || list.Detached == "" {
		t.Fatalf("invalid detached state %+v: %v", list, err)
	}
}

func TestBranchPickerBusySiblingAndDirtyCheckout(t *testing.T) {
	dir := t.TempDir()
	initSynthGitRepo(t, dir, "main")
	runSyntheticGit(t, dir, "switch", "-c", "update")
	path := filepath.Join(dir, "README.md")
	if err := os.WriteFile(path, []byte("remote version"), 0600); err != nil {
		t.Fatal(err)
	}
	runSyntheticGit(t, dir, "commit", "-am", "update")
	runSyntheticGit(t, dir, "switch", "main")
	a, v, th := branchTestApp(t, dir, "zh-Hans", false)
	other := &Thread{ID: "busy-sibling", RepoID: th.RepoID, Workspace: WorkspaceMainRepo, WorktreePath: dir, Status: StatusRunning, Branch: "main"}
	a.Threads = append(a.Threads, other)
	target := a.branchTargets(th)[0]
	a.switchCheckout(th, target, git.Branch{Name: "update"})
	v.Frame()
	if target.state.switching || !v.HasText(a.t("branch.busy")) {
		t.Fatal("ignored running task in another session")
	}
	other.Status = StatusReady
	if err := os.WriteFile(path, []byte("unsaved"), 0600); err != nil {
		t.Fatal(err)
	}
	a.switchCheckout(th, target, git.Branch{Name: "update"})
	frameUntil(t, v, "checkout refusal", func() bool { return !target.state.switching })
	if th.Branch != "main" || !v.HasText(a.t("branch.conflict")) {
		t.Fatalf("missing localized conflict feedback: %v", v.Texts())
	}
}

func TestBranchPickerLargeRepoAndLinkedWorktree(t *testing.T) {
	root := t.TempDir()
	initSynthGitRepo(t, root, "main")
	wt := filepath.Join(t.TempDir(), "linked")
	runSyntheticGit(t, root, "worktree", "add", "-b", "start", wt)
	runSyntheticGit(t, root, "branch", "topic")
	a, v, th := branchTestApp(t, wt, "en", false)
	a.repoByID(th.RepoID).Path = root
	th.Workspace = WorkspaceWorktree
	th.Branch = "start"
	target := a.branchTargets(th)[0]
	a.readCheckout(target)
	frameUntil(t, v, "linked worktree", func() bool { return !target.state.loading })
	a.switchCheckout(th, target, git.Branch{Name: "topic"})
	frameUntil(t, v, "linked checkout", func() bool { return !target.state.switching })
	if th.Branch != "topic" || runSyntheticGit(t, root, "branch", "--show-current") != "main" {
		t.Fatal("switch affected original checkout")
	}
	for i := range 2000 {
		target.state.list.Choices = append(target.state.list.Choices, git.Branch{Name: fmt.Sprintf("topic-%04d", i)})
	}
	rows := a.branchRows(th, []branchTarget{target}, "topic-1999")
	if len(rows) != 1 || rows[0].branch.Name != "topic-1999" {
		t.Fatal("failed to find a branch beyond the visible list")
	}
}
