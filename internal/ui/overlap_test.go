package mycodeui

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"mycode/internal/git"
)

func TestOverlapTargets(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	t.Cleanup(a.Close)
	a.Repos = []Repo{{ID: "mock"}, {ID: "other"}, {ID: "folder", NonGit: true}}
	a.Threads = []*Thread{
		{RepoID: "mock", Workspace: WorkspaceMainRepo, WorktreePath: "root", Status: StatusReady},
		{RepoID: "mock", WorktreePath: "root/.", Status: StatusReady},
		{RepoID: "mock", WorktreePath: "two", Status: StatusReady},
		{RepoID: "mock", WorktreePath: "new", WorktreeCreating: true},
		{RepoID: "mock", WorktreePath: "quick", Workspace: WorkspaceQuick},
		{RepoID: "mock", WorktreePath: "demo", IsDemo: true},
		{RepoID: "other", WorktreePath: "different"},
		{RepoID: "folder", WorktreePath: "one"},
		{RepoID: "folder", WorktreePath: "two"},
	}
	if targets := a.overlapTargets(true); len(targets) != 1 || !slices.Equal(targets["mock"], []string{"root", "two"}) {
		t.Fatalf("unexpected scan targets: %v", targets)
	}
	if targets := a.overlapTargets(false); len(targets) != 0 {
		t.Fatalf("idle repositories scanned at active frequency: %v", targets)
	}
	a.Threads[1].Status = StatusRunning
	if targets := a.overlapTargets(false); len(targets["mock"]) != 2 {
		t.Fatalf("missed a running sibling session: %v", targets)
	}
	a.Threads[2].WorktreePath = "root"
	if targets := a.overlapTargets(true); len(targets) != 0 {
		t.Fatalf("multiple chats in one checkout are not independent edits: %v", targets)
	}
}

func TestOverlapWarningSharedCheckout(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	t.Cleanup(a.Close)
	a.LocaleOverride = "en"
	a.Repos = []Repo{{ID: "mock"}}
	left := &Thread{RepoID: "mock", WorktreePath: "left"}
	right := &Thread{RepoID: "mock", WorktreePath: "right", Branch: "fix/mock", Title: "Sample"}
	a.Threads = []*Thread{left, right, {RepoID: "mock", WorktreePath: "right/.", Title: "Another"}}
	a.overlaps.byRepo = map[string][]git.WorktreeOverlap{
		"mock": {
			{Left: "left", Right: "right", Path: "a.go"},
			{Left: "left", Right: "right", Path: "b.go", Lines: 12},
			{Left: "left", Right: "right", Path: "c.go"},
		},
	}
	if got := a.overlapWarning(left, "b.go"); !strings.Contains(got, "fix/mock") || !strings.Contains(got, "12") || strings.Contains(got, "a.go") {
		t.Fatalf("multiple sessions must identify the checkout, not guess a task: %q", got)
	}
	a.Threads = a.Threads[:2]
	right.CustomTitle = "Edited title"
	if got := a.overlapWarning(left, ""); !strings.Contains(got, right.CustomTitle) || !strings.Contains(got, "c.go") {
		t.Fatalf("missing current task or path: %q", got)
	}
	a.Threads = a.Threads[:1]
	if a.overlapWarning(left, "") != "" {
		t.Fatal("warning outlived the other checkout")
	}
}

func TestWorktreeOverlapWarning(t *testing.T) {
	for _, tc := range []struct {
		locale string
		theme  int
	}{{"en", 1}, {"zh-Hans", 2}} {
		t.Run(tc.locale, func(t *testing.T) {
			root := t.TempDir()
			left, right := filepath.Join(root, "one"), filepath.Join(root, "two")
			initSynthGitRepo(t, left, "main")
			runSyntheticGit(t, left, "worktree", "add", "-b", "feat/columns", right)
			for _, dir := range []string{left, right} {
				if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# "+filepath.Base(dir)+"\n"), 0644); err != nil {
					t.Fatal(err)
				}
			}

			a := NewApp()
			a.DisableLiveTerminal()
			t.Cleanup(a.Close)
			a.ThemeMode, a.LocaleOverride, a.ShowDiff = tc.theme, tc.locale, false
			a.Repos = []Repo{{ID: "demo", Name: "mock-project", Path: left}}
			first := &Thread{ID: "one", RepoID: "demo", Workspace: WorkspaceMainRepo, WorktreePath: left, Branch: "main", Title: "Adjust table", Status: StatusRunning, Provider: ProviderCodex, Elapsed: "10s"}
			second := &Thread{ID: "two", RepoID: "demo", WorktreePath: right, Branch: "feat/columns", Title: "Update columns", Status: StatusRunning, Provider: ProviderClaude, Elapsed: "12s"}
			a.Threads = []*Thread{first, second}
			a.resetChatPanes()
			tester := ui.NewTester(a.View, 1320, 840)
			a.activeTab().ensureComposerSig().Set("draft")
			tester.Frame()
			scan := func() {
				t.Helper()
				a.pollOverlaps()
				frameUntil(t, tester, "worktree scan", func() bool { return a.overlaps.cancel == nil })
			}
			scan()
			warning := a.overlapWarning(first, "README.md")
			if !strings.Contains(warning, second.Title) || !strings.Contains(warning, "README.md") || !strings.Contains(warning, "1") || !tester.HasText(warning) {
				t.Fatalf("missing task, path or shared lines in %q: %v", warning, tester.Texts())
			}
			if !strings.Contains(a.overlapWarning(second, ""), first.Title) || a.overlapWarning(first, "other/README.md") != "" {
				t.Fatal("expected reciprocal notices for the exact relative path")
			}
			if first.Status != StatusRunning || second.Status != StatusRunning || len(first.Messages)+len(second.Messages)+len(first.Queue)+len(second.Queue) != 0 ||
				a.activeTab().ComposerInput != "draft" || a.ShowDiff || a.ActiveThreadID != first.ID || len(first.Files) != 0 || a.pendingToast != "" {
				t.Fatal("a warning should not change chat, task, diff, or navigation state")
			}
			shot := func(name string) {
				tester.Advance(300 * time.Millisecond)
				if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
					savePNG(t, filepath.Join(dir, "overlap-"+name+"-"+tc.locale+".png"), tester.Image())
				}
			}
			shot("chat")
			first.Files = []*DiffFile{newDiffFile("README.md", "README.md", "M", "# Sample\n", "# one\n")}
			a.Sync()
			tester.Frame()
			if err := tester.Click(a.tf("tab.diffCount", map[string]any{"count": 1})); err != nil {
				t.Fatal(err)
			}
			shot("diff")
			if !a.ShowDiff || a.overlapWarning(first, "") != warning {
				t.Fatal("diff navigation lost the warning")
			}
			a.ShowDiff = false
			a.splitPane(a.Panes[0], &ChatPane{ID: "second", Tabs: []*ChatTab{{ID: "other-tab", ThreadID: second.ID}}}, SplitRight)
			tester.Resize(964, 680)
			shot("split")
			if err := tester.Hover("Copy branch main"); err != nil {
				t.Fatal(err)
			}
			tester.Advance(750 * time.Millisecond)
			if box, ok := tester.Find(warning); !ok || box.W < 100 {
				t.Fatal("compact branch should expose the full warning on hover")
			}
			shot("hover")
			runSyntheticGit(t, right, "restore", "README.md")
			clickDuringOutput(t, tester, a.t("sidebar.toggleProjectsSection"), scan)
			if !a.ProjectsSectionCollapsed {
				t.Fatal("updated warnings interrupted the sidebar click")
			}
			if a.overlapWarning(first, "") != "" || a.overlapWarning(second, "") != "" || tester.HasText(warning) {
				t.Fatal("a restored file kept its warning")
			}
		})
	}
}
