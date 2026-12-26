package core

import (
	"context"
	"path/filepath"
	"strings"

	"mycode/internal/contract/task"
	"mycode/internal/core/workflow"
)

// Recheck the last turn before reusing a session. Its transcript and the
// private graph checkpoint are separate transactions. Read only the tail,
// outside the workflow service lock (the desktop reader visits the UI).
func reconcileWorkflow(ctx context.Context, host WorkflowHost, spec workflow.Spec, old workflow.Checkpoint) (workflow.Checkpoint, error) {
	reader, ok := host.(ThreadPageBackend)
	next := old.Clone()
	seen := make(map[string]bool)
	for i, n := range next.Snapshot.Nodes {
		if n.ThreadID == "" {
			if n.RunID != "" {
				return workflow.Checkpoint{}, ErrWorkflowResume
			}
			continue
		}
		if seen[n.ThreadID] {
			return workflow.Checkpoint{}, ErrWorkflowResume
		}
		seen[n.ThreadID] = true
		if n.Status == task.Succeeded {
			continue // Only the original checkpoint reply may be shared.
		}
		if !ok {
			return workflow.Checkpoint{}, ErrWorkflowResume
		}
		th, err := reader.ThreadPage(ctx, n.ThreadID, 1, "")
		if err != nil || !matchesWorkflowThread(th, spec.RepoID, n) {
			return workflow.Checkpoint{}, ErrWorkflowResume
		}
		if n.RunID == "" {
			// A reservation can have a thread but no submitted prompt. Never
			// infer a run ID from newer messages after an interrupted start.
			if len(th.Messages) > 0 || th.TotalMessages > 0 || th.HasOlderMessages || th.SessionID != "" {
				return workflow.Checkpoint{}, ErrWorkflowResume
			}
			continue
		}
		if len(th.Messages) != 1 {
			return workflow.Checkpoint{}, ErrWorkflowResume
		}
		m := &th.Messages[0]
		if m.Role != "assistant" || m.Execution.ID != n.RunID || m.Execution.Provider != th.Provider ||
			(th.ModelID != "" && m.Execution.Model != th.ModelID) || m.BackgroundRun != nil || m.IsStreaming {
			return workflow.Checkpoint{}, ErrWorkflowResume
		}
		status := runStatus(m, th.Status, true)
		if n.Status == task.Interrupted {
			// Agent completion alone does not prove a code or verdict gate.
			if status == task.Succeeded && (n.CodeFrom != "" || spec.Nodes[i].Check != "") {
				status = task.Interrupted
			}
			usage := executionUsage(m.Usage, m.UsageSteps, nil)
			if !next.RecoverAttempt(i, status, m.Text, m.FinishedAt, usage) {
				return workflow.Checkpoint{}, ErrWorkflowResume
			}
		} else if status == task.Succeeded {
			// A normal agent completion can still fail the host's check.
			// On explicit resume, keep it failed so PrepareResume queues a
			// new attempt. Never promote the previous reply to a success.
			if n.Status == task.Failed && (n.Reason == "check_failed" && spec.Nodes[i].Check != "" || n.Reason == "review_failed" && n.Stage != "") {
				continue
			}
			// A known failure/timeout must not silently release dependents
			// because a late result is present in the session.
			return workflow.Checkpoint{}, ErrWorkflowResume
		}
	}
	return next, nil
}

func matchesWorkflowThread(th Thread, repoID string, n workflow.NodeState) bool {
	if th.ID != n.ThreadID || th.RepoID != repoID || th.Provider != string(NormalizeProvider(n.Provider)) ||
		th.ModelID != strings.TrimSpace(n.Model) || th.Status == "running" || th.Status == "waiting" || len(th.QueuedMessages) != 0 {
		return false
	}
	if repoID == "" {
		return th.Workspace == "quick" && th.WorktreePath == ""
	}
	return th.Workspace == "worktree" && workflowBranch.MatchString(th.Branch) &&
		filepath.Base(th.WorktreePath) == strings.TrimPrefix(th.Branch, "feat/")
}
