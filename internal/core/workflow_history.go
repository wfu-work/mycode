package core

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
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
	s.path, s.history, s.saveErr = path, nil, nil
	ready := make(chan struct{})
	s.ready = ready
	s.wg.Go(func() {
		defer close(ready)
		history, err := loadWorkflows(path)
		s.mu.Lock()
		current := s.ready == ready && !s.closed
		if current {
			s.history, s.saveErr = history, err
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
	data, err := io.ReadAll(io.LimitReader(file, 16<<20))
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
		spec := workflow.Spec{Title: g.Title, RepoID: g.RepoID, Parallelism: g.Parallelism, TokenBudget: g.TokenBudget, CostBudgetUSD: g.CostBudgetUSD}
		for _, n := range g.Nodes {
			spec.Nodes = append(spec.Nodes, workflow.Node{ID: n.ID, Title: n.Title, Provider: n.Provider, Model: n.Model, DependsOn: n.DependsOn, Retries: n.Retries, TimeoutSeconds: n.TimeoutSeconds, Prompt: "-"})
		}
		if err := workflow.Validate(spec); err != nil {
			return nil, err
		}
		if !g.FinishedAt.IsZero() {
			continue
		}
		// A recovered graph has no credentials, prompts or live control
		// handles. Never replay side effects after losing the host.
		g.Status, g.Reason, g.FinishedAt = task.Interrupted, "interrupted", time.Now().UTC()
		for j := range g.Nodes {
			n := &g.Nodes[j]
			switch n.Status {
			case task.Queued, task.Ready:
				n.Status, n.Reason = task.Skipped, "interrupted"
			case task.Running, task.Waiting:
				n.Status, n.Reason = task.Interrupted, "interrupted"
			}
		}
	}
	return history, nil
}

func saveWorkflows(path string, history []workflow.Snapshot) error {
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
	if err = json.NewEncoder(f).Encode(history); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// Snapshot updates are serialized by the scheduler. Skip disk writes for
// usage-only changes while still applying budgets and publishing live usage.
func (s *WorkflowService) record(g workflow.Snapshot, final bool) {
	s.mu.Lock()
	if len(s.history) == 0 || s.history[0].ID != g.ID {
		s.mu.Unlock()
		return
	}
	prev := s.history[0]
	changed := final || prev.Status != g.Status || !slices.EqualFunc(prev.Nodes, g.Nodes, func(a, b workflow.NodeState) bool {
		return a.Status == b.Status && a.Attempts == b.Attempts && a.ThreadID == b.ThreadID && a.RunID == b.RunID
	})
	path, history := s.path, slices.Clone(s.history)
	history[0] = g
	if !final {
		s.history = history
	}
	s.mu.Unlock()
	var err error
	if changed {
		err = saveWorkflows(path, history)
	}
	s.mu.Lock()
	if len(s.history) == 0 || s.history[0].ID != g.ID {
		s.mu.Unlock()
		return
	}
	if err != nil {
		s.saveErr = err
		s.cancel()
	}
	if final {
		s.history = history
		s.cancel = nil
		if err == nil {
			s.saveErr = nil
		}
	}
	s.mu.Unlock()
	if err != nil {
		s.events.Publish("workspace.save_failed", nil)
	}
	s.changed(g.ID)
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
