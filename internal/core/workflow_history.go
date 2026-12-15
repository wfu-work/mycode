package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"time"

	"mycode/internal/contract/task"
	"mycode/internal/core/workflow"
)

// BindWorkflowHost installs the adapter for this profile. Hydration never
// blocks the desktop frame. A profile switch invalidates any older reader.
func (e *Engine) BindWorkflowHost(host WorkflowHost, prefsPath string) {
	s := e.workflows
	path := ""
	if prefsPath != "" {
		path = prefsPath + ".workflows.json"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.host = host
	if path == s.path {
		return
	}
	// A profile switch must not allow a prior graph to dispatch into
	// the new workspace or replace its history with late notifications.
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	s.path, s.jobs, s.active, s.saveErr = path, nil, "", nil
	s.replaceHistoryLocked(nil)
	ready := make(chan struct{})
	s.ready = ready
	s.wg.Go(func() {
		defer close(ready)
		s.write.Lock()
		history, jobs, err := restoreWorkflows(path)
		s.write.Unlock()
		s.mu.Lock()
		current := s.ready == ready && !s.closed
		if current {
			s.jobs, s.saveErr = jobs, err
			s.replaceHistoryLocked(history)
		}
		s.mu.Unlock()
		if current {
			if err != nil {
				s.events.Publish("workspace.save_failed", nil)
			}
			s.changed("")
		}
	})
}

// Reject a valid JSON prefix followed by unexamined bytes beyond the limit.
func readWorkflowData(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if int64(len(data)) > limit {
		return nil, errors.New("workflow checkpoint exceeds size limit")
	}
	return data, err
}

func loadWorkflows(path string) ([]workflow.Snapshot, error) {
	if path == "" {
		return nil, nil
	}
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	data, err := readWorkflowData(file, 16<<20)
	if err != nil {
		return nil, err
	}
	var history []workflow.Snapshot
	if err := json.Unmarshal(data, &history); err != nil {
		return nil, err
	}
	if len(history) > workflowHistoryLimit {
		return nil, errors.New("invalid workflow history length")
	}
	seen := make(map[string]bool, len(history))
	for i := range history {
		g := &history[i]
		if g.ID == "" || seen[g.ID] || len(g.Nodes) == 0 || len(g.Nodes) > workflow.MaxNodes {
			return nil, errors.New("invalid workflow history")
		}
		seen[g.ID] = true
		// Reuse graph validation before using the restored IDs as UI keys.
		spec := workflow.Spec{Title: g.Title, RepoID: g.RepoID, Priority: g.Priority, Parallelism: g.Parallelism, TokenBudget: g.TokenBudget, CostBudgetUSD: g.CostBudgetUSD}
		for _, n := range g.Nodes {
			spec.Nodes = append(spec.Nodes, workflow.Node{ID: n.ID, Title: n.Title, Provider: n.Provider, Model: n.Model, DependsOn: n.DependsOn, Retries: n.Retries, TimeoutSeconds: n.TimeoutSeconds, Prompt: "-"})
		}
		if err := workflow.Validate(spec); err != nil {
			return nil, err
		}
		// Phase four summaries have no executable state.
		g.ResumeAvailable = false
		interruptWorkflow(g, info.ModTime())
	}
	return history, nil
}

func interruptWorkflow(g *workflow.Snapshot, at time.Time) {
	g.Paused = false
	if !g.FinishedAt.IsZero() {
		return
	}
	if at.Before(g.StartedAt) {
		at = g.StartedAt
	}
	g.Status, g.Reason, g.FinishedAt = task.Interrupted, "interrupted", at.UTC()
	for i := range g.Nodes {
		n := &g.Nodes[i]
		switch n.Status {
		case task.Queued, task.Ready:
			n.Status, n.Reason, n.FinishedAt = task.Skipped, "interrupted", g.FinishedAt
		case task.Running, task.Waiting:
			n.Status, n.Reason, n.FinishedAt = task.Interrupted, "interrupted", g.FinishedAt
		}
	}
}

// Filenames are fixed-length hashes, never a path supplied by a stored ID.
func workflowPrivatePath(path, id string) string {
	return filepath.Join(path+".d", fmt.Sprintf("%x.json", sha256.Sum256([]byte(id))))
}

// The public index names admitted jobs. Each separate 0600 checkpoint is
// authoritative if a crash interrupted the subsequent summary refresh.
func restoreWorkflows(path string) ([]workflow.Snapshot, map[string]workflowJob, error) {
	history, err := loadWorkflows(path)
	if err != nil {
		return nil, nil, err
	}
	jobs := make(map[string]workflowJob, len(history))
	for i, g := range history {
		file, err := os.Open(workflowPrivatePath(path, g.ID))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		info, err := file.Stat()
		if err != nil {
			file.Close()
			return nil, nil, err
		}
		data, err := readWorkflowData(file, 20<<20)
		file.Close()
		if err != nil {
			return nil, nil, err
		}
		var job workflowJob
		if json.Unmarshal(data, &job) != nil || job.State.Snapshot.ID != g.ID || workflow.ValidateCheckpoint(job.Spec, job.State) != nil {
			return nil, nil, errors.New("invalid private workflow checkpoint")
		}
		v := &job.State.Snapshot
		if v.Paused && (v.Status == task.Queued || job.State.Continuation != nil) {
			// A never-started or fully drained graph has no live turns to reconcile.
			v.ResumeAvailable = false
		} else {
			interruptWorkflow(v, info.ModTime())
			job.State.Continuation = nil
			_, err = workflow.PrepareResume(job.Spec, job.State)
			v.ResumeAvailable = err == nil
		}
		history[i] = *v
		jobs[g.ID] = job
	}
	return history, jobs, nil
}

func saveWorkflows(path string, history []workflow.Snapshot) error {
	return saveWorkflowFile(path, history)
}

func saveWorkflowFile(path string, data any) error {
	if path == "" {
		return nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".workflows-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = json.NewEncoder(f).Encode(data); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

type workflowCommit uint8

const (
	workflowUpdate workflowCommit = iota
	workflowAdmit
	workflowPark // The scheduler drained, relinquish its host slot on publication.
)

// Caller owns write. Do not hold mu over fsync or take write in UI reads.
// Even usage-only updates are checkpointed so recovery cannot refund tokens.
func (s *WorkflowService) commit(ready chan struct{}, job workflowJob, mode workflowCommit) error {
	g := job.State.Snapshot
	admit := mode == workflowAdmit
	release := mode == workflowPark || !g.FinishedAt.IsZero()
	s.mu.Lock()
	if ready != s.ready || (s.closed && admit) {
		s.mu.Unlock()
		return context.Canceled
	}
	path, history := s.path, slices.Clone(s.history)
	previous := s.jobs[g.ID].State
	s.mu.Unlock()
	idx := slices.IndexFunc(history, func(v workflow.Snapshot) bool { return v.ID == g.ID })
	var evicted string
	if admit {
		if idx >= 0 {
			history = slices.Delete(history, idx, idx+1)
		}
		if len(history) == workflowHistoryLimit {
			last := len(history) - 1
			for last >= 0 && history[last].FinishedAt.IsZero() {
				last--
			}
			if last < 0 {
				return ErrWorkflowBusy
			}
			evicted = history[last].ID
			history = slices.Delete(history, last, last+1)
		}
		history = append([]workflow.Snapshot{g}, history...)
	} else {
		if idx < 0 {
			return ErrWorkflowNotFound
		}
		if mode != workflowPark && reflect.DeepEqual(history[idx], g) {
			return nil
		}
		history[idx] = g
	}
	if g.Status == task.Succeeded {
		job.State.Replies = nil
	}
	var err error
	if path != "" {
		err = saveWorkflowFile(workflowPrivatePath(path, g.ID), job)
		if err == nil {
			err = saveWorkflows(path, history)
		}
		if err == nil && evicted != "" {
			_ = os.Remove(workflowPrivatePath(path, evicted))
		}
	}
	s.mu.Lock()
	if ready != s.ready {
		s.mu.Unlock()
		return context.Canceled
	}
	if err != nil {
		if !admit && g.ID == s.active {
			s.saveErr = err
			s.cancel()
			if release {
				// Release the worker even if the final checkpoint cannot be written.
				// The last durable checkpoint will be reconciled on restart.
				s.active, s.cancel = "", nil
				g.ResumeAvailable = false
				history[idx] = g
				s.replaceHistoryLocked(history)
			}
		}
		s.mu.Unlock()
		s.events.Publish("workspace.save_failed", nil)
		s.changed(g.ID)
		return err
	}
	if s.jobs == nil {
		s.jobs = make(map[string]workflowJob)
	}
	delete(s.jobs, evicted)
	s.jobs[g.ID] = job
	s.replaceHistoryLocked(history)
	if g.ID == s.active && release {
		s.active, s.cancel = "", nil
		s.saveErr = nil // A full checkpoint repaired a transient write failure.
	}
	s.dispatchLocked()
	s.mu.Unlock()
	s.changed(g.ID)
	if !g.FinishedAt.IsZero() && previous.Snapshot.FinishedAt.IsZero() {
		s.finished(g)
	}
	return nil
}

// WaitReady is for request handlers. Native views read memory immediately and
// refresh on workflow.updated when the background profile load finishes.
func (s *WorkflowService) WaitReady(ctx context.Context) error {
	s.mu.Lock()
	ready := s.ready
	s.mu.Unlock()
	if ready != nil {
		select {
		case <-ready:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.ready != ready {
		return context.Canceled
	}
	return s.saveErr
}
