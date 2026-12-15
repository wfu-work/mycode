package mycodeui

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"mycode/internal/core/workflow"

	"github.com/egoist/mygo/ui"
)

func workflowClick(t *testing.T, a *App, tester *ui.Tester, key string) {
	t.Helper()
	if err := tester.Click(a.t(key)); err != nil {
		t.Fatal(err)
	}
	tester.Advance(300 * time.Millisecond)
}

func TestWorkflowPanelDraft(t *testing.T) {
	t.Setenv("MYCODE_HOME", t.TempDir())
	for _, tc := range []struct {
		name, locale string
		dark         bool
	}{{"light", "en", false}, {"dark", "zh-Hans", true}} {
		t.Run(tc.name, func(t *testing.T) {
			a, tester := newHeadlessApp(tc.dark, tc.locale)
			defer a.Close()
			click := func(k string) { workflowClick(t, a, tester, k) }
			click("workflow.title")
			w := &a.workflows
			if !w.open.Peek() || len(w.draft.nodes) != 1 {
				t.Fatal("workflow panel did not open")
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "workflow-"+tc.name+"-empty.png"), tester.Image())
			}
			click("workflow.start")
			if w.problem != "workflow.promptError" {
				t.Fatal("missing prompt accepted")
			}
			click("workflow.prompt")
			tester.Type("Check the UI.")
			if w.draft.nodes[0].prompt.Peek() != "Check the UI." {
				t.Fatal("prompt not editable")
			}
			w.draft.nodes[0].title.Set("Frontend")
			click("workflow.add")
			w.draft.nodes[1].title.Set("Backend")
			w.draft.nodes[1].prompt.Set("Check the backend.")
			w.draft.nodes[1].provider.Set("codex")
			click("workflow.follow")
			n := w.draft.nodes[2]
			n.title.Set("Summary")
			n.prompt.Set("Summarize both reports.")
			tester.Frame()
			if err := tester.Click(a.t("workflow.deps") + " · Frontend"); err != nil {
				t.Fatal(err)
			}
			tester.Frame()
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "workflow-"+tc.name+".png"), tester.Image())
			}
			click("workflow.share")
			spec, _, bad := a.workflowInput(w.draft)
			if bad != "" || len(spec.Nodes) != 3 || !spec.Nodes[2].IncludeContext || !slices.Equal(spec.Nodes[2].DependsOn, []string{"n2", "n1"}) {
				t.Fatalf("invalid snapshot: %s %+v", bad, spec)
			}
			if !w.draft.downstream("n1")["n3"] {
				t.Fatal("cycle link not excluded")
			}
			tester.Resize(880, 580)
			tester.Advance(300 * time.Millisecond)
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "workflow-"+tc.name+"-compact.png"), tester.Image())
			}
			click("workflow.remove")
			if len(w.draft.nodes) != 2 {
				t.Fatal("task not removed")
			}
			tester.Key(0, ui.KeyEscape)
			tester.Advance(300 * time.Millisecond)
			if w.open.Peek() {
				t.Fatal("escape did not dismiss workflow")
			}
			click("workflow.title")
			if len(w.draft.nodes) != 2 {
				t.Fatal("draft lost when closing")
			}
			w.draft.parallel.Set("100")
			if _, _, bad := a.workflowInput(w.draft); bad != "workflow.limitsError" {
				t.Fatal("invalid limit accepted")
			}
		})
	}
}

func TestWorkflowPanelGraphLayout(t *testing.T) {
	nodes := []workflow.NodeState{{ID: "merge", DependsOn: []string{"left", "right"}}, {ID: "left"}, {ID: "right"}, {ID: "third"}}
	rects, h := layoutWorkflow(nodes, 360)
	if rects["left"].Y != rects["right"].Y || rects["merge"].Y <= rects["third"].Y || rects["merge"].Y+workflowNodeHeight > h {
		t.Fatal(rects)
	}
}

func TestWorkflowPanelStartStopAndOpen(t *testing.T) {
	r := make(scriptedTaskRunner, 1)
	w := taskTestWorkspace(t, "desktop", r)
	a := w.(*desktopRemoteAdapter).app
	a.EnabledAgents = map[Provider]bool{taskTestProvider: true}
	a.StartEngineBusSync()
	tester := ui.NewTester(a.View, 1320, 840)
	tester.SetLocale("en")
	click := func(k string) { workflowClick(t, a, tester, k) }
	click("workflow.title")
	click("workflow.prompt")
	tester.Type("inspect")
	click("workflow.start")
	turn := r.next(t, "inspect")
	defer turn.close()
	frameUntil(t, tester, "workflow thread", func() bool {
		_, ok := tester.Find(a.t("workflow.open"))
		return ok
	})
	runID := a.workflows.run.Peek()
	g, err := a.workflowService().Get(runID)
	if err != nil || len(g.Nodes) != 1 || g.Nodes[0].ThreadID == "" {
		t.Fatalf("not started: %v %+v", err, g)
	}
	tester.Advance(300 * time.Millisecond)
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "workflow-active.png"), tester.Image())
	}
	click("workflow.pause")
	frameUntil(t, tester, "workflow paused", func() bool {
		_, ok := tester.Find(a.t("workflow.continue"))
		return ok && !a.workflows.submitting
	})
	paused, err := a.workflowService().Get(runID)
	if err != nil || !paused.Paused || paused.Nodes[0].ThreadID != g.Nodes[0].ThreadID {
		t.Fatalf("pause lost thread: %+v, %v", paused, err)
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "workflow-paused.png"), tester.Image())
	}
	click("workflow.continue")
	frameUntil(t, tester, "workflow continued", func() bool {
		_, ok := tester.Find(a.t("workflow.pause"))
		return ok && !a.workflows.submitting
	})
	if resumed, err := a.workflowService().Get(runID); err != nil || resumed.Paused || resumed.Nodes[0].Attempts != 1 {
		t.Fatalf("wrong live continuation: %+v, %v", resumed, err)
	}
	click("workflow.stop")
	frameUntil(t, tester, "workflow cancellation", func() bool {
		_, ok := tester.Find(a.t("workflow.cancelled"))
		return ok
	})
	click("workflow.open")
	if a.ActiveThreadID != g.Nodes[0].ThreadID || a.workflows.open.Peek() {
		t.Fatal("task conversation not selected")
	}
	click("workflow.title")
	click("workflow.runs")
	click("pr.draft")
	if a.workflows.run.Peek() != "" {
		t.Fatal("history selection did not switch to draft")
	}
	if a.workflows.draft.nodes[0].prompt.Peek() != "inspect" {
		t.Fatal("draft prompt lost")
	}
}
