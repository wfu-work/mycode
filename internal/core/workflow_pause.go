package core

import (
	"context"

	"mycode/internal/contract/task"
	"mycode/internal/core/workflow"
)

// Pause stops dispatch, including automatic retries. Already dispatched turns
// keep their reservations, approval requests, timeouts and budget accounting.
func (s *WorkflowService) Pause(ctx context.Context, id string) (workflow.Snapshot, error) {
	s.mu.Lock()
	ready := s.ready
	s.mu.Unlock()
	if err := s.WaitReady(ctx); err != nil {
		return workflow.Snapshot{}, err
	}
	return s.setPaused(ctx, ready, id, true)
}

func (s *WorkflowService) setPaused(ctx context.Context, ready chan struct{}, id string, pause bool) (workflow.Snapshot, error) {
	s.write.Lock()
	defer s.write.Unlock()
	s.mu.Lock()
	job, ok := s.jobs[id]
	active := s.active == id
	stale, saveErr := s.closed || s.ready != ready, s.saveErr
	s.mu.Unlock()
	if stale || ctx.Err() != nil {
		return workflow.Snapshot{}, context.Canceled
	}
	if saveErr != nil {
		return workflow.Snapshot{}, saveErr
	}
	stateErr := ErrWorkflowPause
	if !pause {
		stateErr = ErrWorkflowResume
	}
	if !ok {
		if _, err := s.Get(id); err != nil {
			return workflow.Snapshot{}, err
		}
		return workflow.Snapshot{}, stateErr
	}
	g := &job.State.Snapshot
	if !pause && !g.Paused {
		return workflow.Snapshot{}, ErrWorkflowResume
	}
	if !g.FinishedAt.IsZero() || g.Reason != "" {
		return workflow.Snapshot{}, stateErr
	}
	if g.Paused == pause {
		return g.Clone(), nil
	}
	g.Paused = pause
	if !pause && !active {
		g.Status = task.Queued
	}
	if err := s.commit(ready, job, workflowUpdate); err != nil {
		return workflow.Snapshot{}, err
	}
	return g.Clone(), nil
}

// The scheduler drained all live turns. Serialize the handoff with Pause,
// Resume and Cancel: a racing Resume requeues the same retry cycle exactly once.
func (s *WorkflowService) parkWorkflow(ctx context.Context, ready chan struct{}, job workflowJob) {
	s.write.Lock()
	defer s.write.Unlock()
	g := &job.State.Snapshot
	s.mu.Lock()
	if s.ready != ready || s.active != g.ID {
		s.mu.Unlock()
		return
	}
	paused := s.jobs[g.ID].State.Snapshot.Paused
	s.mu.Unlock()
	if ctx.Err() != nil {
		cancelPendingWorkflow(&job.State)
	} else if !paused {
		g.Paused, g.Status = false, task.Queued
	}
	// On write failure commit releases the slot and blocks further dispatch.
	s.commit(ready, job, workflowPark)
}
