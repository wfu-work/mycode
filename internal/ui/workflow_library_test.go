package mycodeui

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/contract/task"
	"mycode/internal/core/workflow"

	"github.com/egoist/mygo/ui"
)

func TestWorkflowPanelTemplateLibrary(t *testing.T) {
	for _, tt := range []struct {
		name, locale string
		dark         bool
	}{{"light", "en", false}, {"dark", "zh-Hans", true}} {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("MYCODE_HOME", root)
			profile := filepath.Join(root, "prefs.json")
			export := filepath.Join(root, "template.json")
			open := func() (*App, *ui.Tester) {
				a, tester := newHeadlessApp(tt.dark, tt.locale)
				a.PrefsPath = profile
				workflowClick(t, a, tester, "workflow.title")
				frameUntil(t, tester, "draft loaded", func() bool { return !a.workflows.library.loading })
				return a, tester
			}
			a, tester := open()
			click := func(key string) { workflowClick(t, a, tester, key) }
			w := &a.workflows
			lib := w.library
			w.draft.title.Set("Release review")
			w.draft.priority.Set("-")
			if _, _, bad := a.workflowInput(w.draft); bad != "workflow.priorityError" {
				t.Fatalf("accepted invalid priority %q", bad)
			}
			w.draft.priority.Set("7")
			w.draft.nodes[0].title.Set("Inspect")
			w.draft.nodes[0].prompt.Set("private prompt")
			click("workflow.follow")
			w.draft.nodes[1].title.Set("Summarize")
			w.draft.nodes[1].prompt.Set("Summarize the findings")
			w.draft.nodes[1].share.Set(true)
			tester.Frame()
			click("workflow.templates")
			click("workflow.saveTemplate")
			frameUntil(t, tester, "saved template", func() bool { return !lib.saving })
			if len(lib.templates) != 1 || lib.templates[0].Priority != 7 || !lib.templates[0].Nodes[1].IncludeContext {
				t.Fatalf("template snapshot: %+v (%s)", lib.templates, w.problem)
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "workflow-templates-"+tt.name+".png"), tester.Image())
			}
			a.saveFileFunc = func(string) (string, error) { return export, nil }
			click("workflow.exportJSON")
			frameUntil(t, tester, "workflow export", func() bool { return !lib.importing })
			if lib.notice != "workflow.exported" {
				t.Fatalf("export failed: %s", w.problem)
			}
			var spec workflow.Spec
			if err := readWorkflowFile(export, &spec, workflowJSONLimit); err != nil || !reflect.DeepEqual(spec, lib.templates[0]) {
				t.Fatalf("exported invalid spec: %v, %+v", err, spec)
			}
			click("workflow.edit")
			w.draft.nodes[0].prompt.Set("pending edit")
			w.draft.cost.Set("1.")
			tester.Frame()
			if lib.templates[0].Nodes[0].Prompt != "private prompt" {
				t.Fatal("editing a draft mutated the saved template")
			}
			w.draft.tokens.Set("63") // Final keystroke, no new frame before Close.
			a.PrefsPath = ""         // Only library persistence belongs to this fixture.
			a.Close()
			for _, path := range []string{export, profile + ".workflow-draft.json", profile + ".workflow-templates.json"} {
				if info, err := os.Stat(path); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0600) {
					t.Fatalf("expected private file %s: %v, %v", path, info, err)
				}
			}
			a, tester = open()
			defer func() { a.PrefsPath = ""; a.Close() }()
			w = &a.workflows
			lib = w.library
			if len(lib.templates) != 1 || w.draft.nodes[0].prompt.Peek() != "pending edit" || w.draft.cost.Peek() != "1." || w.draft.tokens.Peek() != "63" {
				t.Fatal("relaunch lost the unfinished draft")
			}
			click("workflow.templates")
			click("workflow.duplicate")
			click("rename.cancel")
			if w.draft.nodes[0].prompt.Peek() != "pending edit" {
				t.Fatal("cancel discarded edits")
			}
			a.pickFilesFunc = func() ([]string, error) { return []string{export}, nil }
			click("workflow.importJSON")
			frameUntil(t, tester, "import", func() bool { return !lib.importing })
			if lib.replace == nil {
				t.Fatalf("import missing confirmation: %s", w.problem)
			}
			click("workflow.replace")
			if w.draft.nodes[0].prompt.Peek() != "private prompt" || len(a.workflowService().List()) > 0 {
				t.Fatal("import must only replace the draft")
			}
			click("workflow.templates")
			if err := tester.Click(a.t("confirm.deleteAction") + " · " + spec.Title); err != nil {
				t.Fatal(err)
			}
			tester.Frame()
			click("confirm.deleteAction")
			frameUntil(t, tester, "deleted template", func() bool { return !lib.saving })
			if len(lib.templates) != 0 {
				t.Fatal("template not deleted")
			}
		})
	}
}

func TestWorkflowPanelTemplateValidation(t *testing.T) {
	file := filepath.Join(t.TempDir(), "wf.json")
	for _, s := range []string{`{"nodes":[],"nodes":[]}`, `{"unknown":1}`, `{} {}`, `{"title":"oversize"}`} {
		if err := os.WriteFile(file, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
		limit := int64(64)
		if s == `{"title":"oversize"}` {
			limit = 5
		}
		if err := readWorkflowFile(file, &workflow.Spec{}, limit); err == nil {
			t.Fatalf("invalid workflow accepted: %s", s)
		}
	}
	bad := workflowDraftData{Nodes: []workflowNodeData{{ID: "n1", Deps: []string{"n2"}}, {ID: "n2", Deps: []string{"n1"}}}}
	if bad.validGraph() {
		t.Fatal("cyclic draft accepted")
	}
	spec := workflow.Spec{Nodes: []workflow.Node{{ID: "n1"}, {ID: "n3"}, {ID: "named"}}}
	d := draftFromWorkflow(spec)
	if d.add("codex", "") != "n2" || d.add("codex", "") != "n4" {
		t.Fatal("import causes duplicate widget IDs")
	}
}

func TestWorkflowPanelResumeAndDuplicate(t *testing.T) {
	r := make(scriptedTaskRunner, 3)
	w := taskTestWorkspace(t, "desktop", r)
	a := w.(*desktopRemoteAdapter).app
	a.EnabledAgents = map[Provider]bool{taskTestProvider: true}
	// The tester has no native UI thread. Keep runner callbacks on the
	// engine so the only view mutations come through the desktop event bus.
	engine := a.ensureEngine()
	engine.BindWorkflowHost(engine, "")
	a.StartEngineBusSync()
	tester := ui.NewTester(a.View, 1320, 840)
	tester.SetLocale("zh-Hans")
	click := func(key string) { workflowClick(t, a, tester, key) }
	click("workflow.title")
	panel := &a.workflows
	panel.draft.title.Set("Review")
	panel.draft.nodes[0].prompt.Set("inspect")
	click("workflow.start")
	turn := r.next(t, "inspect")
	turn.emit(agent.Event{Kind: agent.EventError, Err: "diagnostic"})
	turn.emit(agent.Event{Kind: agent.EventDone})
	turn.close()
	frameUntil(t, tester, "resume button", func() bool { _, ok := tester.Find(a.t("workflow.resume")); return ok })
	run := panel.run.Peek()
	tester.Advance(300 * time.Millisecond)
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "workflow-resume.png"), tester.Image())
	}
	click("workflow.resume")
	retry := r.next(t, "inspect")
	retry.emit(agent.Event{Kind: agent.EventDone})
	retry.close()
	end := awaitWorkflowState(t, w, run, workflowFinished)
	if end.Status != task.Succeeded || end.Nodes[0].Attempts != 2 {
		t.Fatalf("bad resume %+v", end)
	}
	frameUntil(t, tester, "resumed", func() bool { _, ok := tester.Find(a.t("workflow.succeeded")); return ok && !panel.submitting })
	panel.draft.nodes[0].prompt.Set("other")
	click("workflow.duplicate")
	click("workflow.replace")
	if panel.run.Peek() != "" || panel.draft.nodes[0].prompt.Peek() != "inspect" {
		t.Fatal("copy from history failed")
	}
}

func TestWorkflowQueuePosition(t *testing.T) {
	runs := []workflow.Snapshot{
		{ID: "new", Priority: 0, Status: task.Queued},
		{ID: "priority", Priority: 10, Status: task.Queued},
		{ID: "active", Priority: 1, Status: task.Running},
		{ID: "old", Priority: 0, Status: task.Queued},
		{ID: "finished", Priority: 10, Status: task.Succeeded},
	}
	if workflowQueuePosition(runs[0], runs) != 3 || workflowQueuePosition(runs[1], runs) != 1 || workflowQueuePosition(runs[3], runs) != 2 {
		t.Fatal("queue ordering differs from priority and FIFO")
	}
}
