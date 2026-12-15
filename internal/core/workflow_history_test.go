package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"mycode/internal/contract/task"
	"mycode/internal/core/workflow"
)

func TestWorkflowSaveFailureReleasesWorker(t *testing.T) {
	for _, recoverable := range []bool{true, false} {
		name := "permanent"
		if recoverable {
			name = "temporary"
		}
		t.Run(name, func(t *testing.T) {
			e, err := NewEngine(Options{DisableHookServer: true, DisableAutoLoad: true, DisablePersist: true})
			if err != nil {
				t.Fatal(err)
			}
			s := e.Workflows()
			// Simulate a failed rename on a read-only destination, independent of UID.
			path := filepath.Join(t.TempDir(), "profile.workflows.json")
			if err = os.Mkdir(path, 0700); err != nil {
				t.Fatal(err)
			}
			spec := workflow.Spec{Nodes: []workflow.Node{{ID: "a", Provider: "codex", Prompt: "x"}}}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			g := workflow.Initial(spec)
			g.ID = "fixture"
			s.active, s.cancel, s.history, s.path = g.ID, cancel, []workflow.Snapshot{g.Clone()}, path
			g.Status = task.Running
			g.Nodes[0].Status, g.Nodes[0].Attempts = task.Running, 1
			write := func() error {
				return s.commit(nil, workflowJob{Spec: spec, State: workflow.Checkpoint{Snapshot: g.Clone()}}, workflowUpdate)
			}
			if write() == nil || ctx.Err() == nil {
				t.Fatal("continued dispatch on failed checkpoint")
			}
			if recoverable {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			}
			g.Status, g.Nodes[0].Status, g.FinishedAt = task.Cancelled, task.Cancelled, time.Now().UTC()
			if (write() == nil) != recoverable || s.Busy() {
				t.Fatal("terminal save did not release worker")
			}
			if (s.WaitReady(t.Context()) == nil) != recoverable {
				t.Fatal("incorrect readiness after storage failure")
			}
			if (e.Close() == nil) != recoverable {
				t.Fatal("incorrect close result")
			}
		})
	}
}

func TestWorkflowReadOnlyLegacyAndInterruptedTime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history")
	g := workflow.Initial(workflow.Spec{Nodes: []workflow.Node{{ID: "a", Provider: "codex"}}})
	g.ID, g.ResumeAvailable = "old", true
	if err := saveWorkflows(path, []workflow.Snapshot{g}); err != nil {
		t.Fatal(err)
	}
	stamp := time.Unix(1200000, 0)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	history, jobs, err := restoreWorkflows(path)
	if err != nil || len(history) != 1 || history[0].ResumeAvailable || len(jobs) > 0 || !history[0].FinishedAt.Equal(stamp) {
		t.Fatalf("legacy data %#v %v", history, err)
	}
}
