package mycodeui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/core/workflow"
	"mycode/internal/git"

	"github.com/egoist/mygo/ui"
)

func TestWorkflowWorktreePanel(t *testing.T) {
	for _, locale := range []string{"en", "zh-Hans"} {
		t.Run(locale, func(t *testing.T) {
			runner := make(scriptedTaskRunner, 1)
			d := taskTestWorkspace(t, "desktop", runner).(*desktopRemoteAdapter)
			a := d.app
			a.EnabledAgents = map[Provider]bool{taskTestProvider: true}
			a.ThemeMode = 1
			if locale == "zh-Hans" {
				a.ThemeMode = 2
			}
			a.LocaleOverride = locale
			a.WorktreeRoot = t.TempDir()
			a.syncEngineWorktreeConfig()
			root := t.TempDir()
			initSynthGitRepo(t, root, "main")
			repo, err := d.RegisterRepo(t.Context(), root)
			if err != nil {
				t.Fatal(err)
			}
			g, err := d.Workflows().Start(t.Context(), workflow.Spec{RepoID: repo.ID, Title: "Tests", Nodes: []workflow.Node{{ID: "a", Title: "Documentation", Provider: taskTestProvider, Prompt: "Update docs"}}})
			if err != nil {
				t.Fatal(err)
			}
			turn := runner.next(t, "Update docs")
			turn.emit(agent.Event{Kind: agent.EventText, Text: "Updated."})
			turn.emit(agent.Event{Kind: agent.EventDone})
			turn.close()
			end := awaitWorkflowState(t, d, g.ID, workflowFinished)
			th := a.threadByID(end.Nodes[0].ThreadID)
			if th == nil || !th.isWorktree() {
				t.Fatal("node missing checkout")
			}
			path := th.WorktreePath
			if err := os.WriteFile(filepath.Join(path, "README.md"), []byte("# Updated\n"), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := git.Commit(t.Context(), path, th.Branch, "Docs", false); err != nil {
				t.Fatal(err)
			}
			head := git.HeadSHA(t.Context(), root)
			tester := ui.NewTester(a.View, 1320, 840)
			tester.SetLocale(locale)
			click := func(k string) { t.Helper(); workflowClick(t, a, tester, k) }
			click("workflow.title")
			a.workflows.run.Set(g.ID)
			tester.Advance(300 * time.Millisecond)
			p := &a.workflows.worktree
			wait := func() {
				t.Helper()
				frameUntil(t, tester, "worktree action", func() bool { return !p.busy })
				tester.Advance(300 * time.Millisecond)
				tester.Scroll(ui.Point{X: 653, Y: 356}, 0, 1400)
				tester.Advance(300 * time.Millisecond)
			}
			click("workflow.tree.review")
			wait()
			if p.review.Count != 1 || p.review.File != "README.md" || !p.review.TargetReady {
				t.Fatalf("unexpected review: %+v", p)
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "workflow-tree-"+locale+".png"), tester.Image())
			}
			click("workflow.tree.merge")
			wait()
			if p.confirm != "merge" || git.HeadSHA(t.Context(), root) != head {
				t.Fatal("merged without confirmation")
			}
			click("rename.cancel")
			if p.confirm != "" {
				t.Fatal("cancel ignored")
			}
			click("workflow.tree.merge")
			wait()
			click("workflow.tree.confirm")
			wait()
			if p.notice != "pr.merged" || git.HeadSHA(t.Context(), root) == head {
				t.Fatalf("merge failed: %+v", p)
			}
			click("workflow.tree.review")
			wait()
			click("workflow.tree.cleanup")
			wait()
			if _, err := os.Stat(path); err != nil || p.confirm != "cleanup" {
				t.Fatal("cleanup without confirmation")
			}
			click("workflow.tree.confirm")
			wait()
			if _, err := os.Stat(path); !os.IsNotExist(err) || !th.isQuickChat() || len(th.Messages) < 2 {
				t.Fatalf("cleanup failed: %+v", p)
			}
		})
	}
}
