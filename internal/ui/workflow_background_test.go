package mycodeui

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"mycode/internal/contract/task"
	"mycode/internal/core"
	"mycode/internal/core/workflow"
	"mycode/internal/remote"
)

type backgroundGraphFixture struct {
	backgroundFixture
	mu   sync.Mutex
	spec workflow.Spec
	g    workflow.Snapshot
}

func (f *backgroundGraphFixture) Workflow(_ context.Context, in remote.DesktopWorkflowRequest) (out remote.DesktopWorkflowResponse, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch in.Action {
	case "list":
		if f.g.ID != "" {
			out.Runs = []workflow.Snapshot{f.g.Clone()}
		}
	case "start":
		f.spec = in.Spec.Clone()
		f.g = workflow.Initial(f.spec)
		f.g.ID, f.g.StartedAt, f.g.Status = "background", time.Now().UTC(), task.Running
		n := &f.g.Nodes[0]
		n.ThreadID, n.Status, n.Attempts = "private-session", task.Waiting, 1
		out.Run = f.g.Clone()
	case "pause", "resume":
		if in.ID != f.g.ID {
			return out, core.ErrWorkflowNotFound
		}
		f.g.Paused = in.Action == "pause"
		out.Run = f.g.Clone()
	case "node":
		if f.g.Status == task.Running {
			out.Approvals = []core.Approval{{ID: "test", Command: "Inspect report", ToolName: "Read"}}
		} else {
			out.Reply = "Background result"
		}
	case "approval":
		if in.ApprovalID != "test" || in.Decision != "approved" {
			return out, core.ErrApprovalNotFound
		}
		f.g.Paused = false
		f.g.Status, f.g.FinishedAt, f.g.Nodes[0].Status = task.Succeeded, time.Now().UTC(), task.Succeeded
	case "spec":
		spec := f.spec.Clone()
		out.Spec = &spec
	default:
		return out, core.ErrWorkflowInvalid
	}
	return out, nil
}

func TestWorkflowBackgroundSelectionAndApproval(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MYCODE_HOME", dir)
	a, tester := newHeadlessApp(true, "zh-Hans")
	defer a.Close()
	a.PrefsPath = filepath.Join(dir, "preferences.json")
	a.EnableBackgroundRuns(&backgroundGraphFixture{})
	click := func(key string) { workflowClick(t, a, tester, key) }
	click("workflow.title")
	frameUntil(t, tester, "load editor", func() bool { return !a.workflows.library.loading })
	click("workflow.background")
	click("workflow.prompt")
	tester.Type("inspect")
	click("workflow.startBackground")
	frameUntil(t, tester, "background approval", func() bool { _, ok := tester.Find("Inspect report"); return ok })
	tester.Advance(300 * time.Millisecond)
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "workflow-background.png"), tester.Image())
	}
	click("workflow.pause")
	frameUntil(t, tester, "background pause", func() bool {
		_, ok := tester.Find(a.t("workflow.continue"))
		return ok && !a.workflows.submitting
	})
	tester.Resize(880, 580)
	tester.Advance(300 * time.Millisecond)
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "workflow-background-paused.png"), tester.Image())
	}
	click("workflow.continue")
	frameUntil(t, tester, "background continue", func() bool {
		_, ok := tester.Find(a.t("workflow.pause"))
		return ok && !a.workflows.submitting
	})
	click("workflow.pause")
	frameUntil(t, tester, "background approval still live while paused", func() bool {
		_, ok := tester.Find("Inspect report")
		return ok && !a.workflows.submitting && a.workflowRuns()[0].Paused
	})
	click("chat.approve")
	frameUntil(t, tester, "background result", func() bool { _, ok := tester.Find("Background result"); return ok })
	if len(a.workflowService().List()) != 0 {
		t.Fatal("background graph also ran on desktop")
	}
	click("workflow.background")
	if a.workflows.background || a.workflows.run.Peek() != "" || len(a.workflowRuns()) != 0 {
		t.Fatal("background selection leaked into desktop")
	}
}
