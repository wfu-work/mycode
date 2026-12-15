package workflow

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"mycode/internal/contract/task"
)

func TestPausePreservesRetryCycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		spec := Spec{Nodes: []Node{node("task")}}
		spec.Nodes[0].Retries = 1
		paused := false
		retry := func(_ context.Context, a Attempt, progress func(Progress)) Result {
			if a.Number == 1 {
				progress(Progress{Status: task.Waiting, ThreadID: "thread", RunID: "first"})
			} else if a.Number != 2 || a.ThreadID != "thread" || a.RetryOf != "first" {
				t.Error("incorrect automatic retry", a)
			}
			return Result{Progress: Progress{Status: task.Failed, Usage: task.Usage{TotalTokens: 5, CostUSD: .25}}}
		}
		start := time.Now()
		first := RunPausable(t.Context(), spec, Checkpoint{Snapshot: Initial(spec)}, retry, func(c Checkpoint) {
			if c.Snapshot.Nodes[0].Status == task.Waiting {
				paused = true
			}
		}, func() bool { return paused })
		if err := ValidateCheckpoint(spec, first); err != nil || first.Continuation == nil || !first.Snapshot.Paused || first.Snapshot.Nodes[0].Attempts != 1 || !time.Now().Equal(start) {
			t.Fatal("pause did not stop retry", first, err)
		}
		public, err := json.Marshal(first.Snapshot)
		if err != nil || strings.Contains(string(public), "continuation") {
			t.Fatal("private retry state leaked", err)
		}
		for _, invalid := range []Retry{{Attempts: 2, At: start}, {Attempts: -1, At: start}, {Attempts: 1}} {
			copy := first.Clone()
			copy.Continuation.Retries["task"] = invalid
			if err := ValidateCheckpoint(spec, copy); err == nil {
				t.Fatal("invalid retry accepted", invalid)
			}
		}
		data, err := json.Marshal(first)
		if err != nil {
			t.Fatal(err)
		}
		var disk Checkpoint
		if err := json.Unmarshal(data, &disk); err != nil {
			t.Fatal(err)
		}
		disk.Snapshot.Paused, disk.Snapshot.Status = false, task.Queued
		end := RunCheckpoint(t.Context(), spec, disk, retry, nil)
		if g := end.Snapshot; g.Status != task.Failed || !g.ResumeAvailable || g.Paused || g.Nodes[0].Attempts != 2 ||
			g.Usage.TotalTokens != 10 || g.Usage.CostUSD != .5 || time.Since(start) != 100*time.Millisecond {
			t.Fatal("retry or budget reset", end)
		}
	})
}

func TestPauseDrainsParallelBranchesWithoutReplayingFailures(t *testing.T) {
	spec := Spec{Parallelism: 2, Nodes: []Node{node("bad"), node("good"), node("skip", "bad"), node("next", "good")}}
	paused := false
	execute := func(_ context.Context, a Attempt, _ func(Progress)) Result {
		switch a.Node.ID {
		case "bad":
			return Result{Progress: Progress{Status: task.Failed}}
		case "good":
			return success("ok")
		default:
			t.Error("dispatched a paused node")
		}
		return Result{}
	}
	first := RunPausable(t.Context(), spec, Checkpoint{Snapshot: Initial(spec)}, execute, func(c Checkpoint) {
		paused = true
	}, func() bool { return paused })
	if g := first.Snapshot; !g.Paused || g.Nodes[0].Status != task.Failed || g.Nodes[1].Status != task.Succeeded ||
		g.Nodes[2].Status != task.Skipped || g.Nodes[3].Attempts != 0 || ValidateCheckpoint(spec, first) != nil {
		t.Fatal("incorrect branch states", first)
	}
	first.Snapshot.Paused, first.Snapshot.Status = false, task.Queued
	result := RunCheckpoint(t.Context(), spec, first, func(_ context.Context, a Attempt, _ func(Progress)) Result {
		if a.Node.ID != "next" {
			t.Error("replayed blocked branch", a)
		}
		return success("ok")
	}, nil)
	if g := result.Snapshot; g.Status != task.Failed || g.Nodes[0].Attempts != 1 || g.Nodes[2].Attempts != 0 || g.Nodes[3].Status != task.Succeeded {
		t.Fatal("unpause reset branch states", result)
	}
}
