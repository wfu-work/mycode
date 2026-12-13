package agent

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"
)

// BackgroundTask identifies a provider-owned task within the current run.
// IDs are opaque provider handles, never operating-system process IDs.
type BackgroundTask struct {
	ID     string `json:"task_id"`
	ToolID string `json:"tool_use_id"`
	Label  string `json:"description"`
}

func uniqueTasks(tasks []BackgroundTask) []BackgroundTask {
	seen := make(map[string]bool, len(tasks))
	return slices.DeleteFunc(tasks, func(task BackgroundTask) bool {
		if task.ID == "" || seen[task.ID] {
			return true
		}
		seen[task.ID] = true
		return false
	})
}

type taskList struct {
	mu    sync.Mutex
	tasks []BackgroundTask
}

func (l *taskList) replace(tasks []BackgroundTask) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if slices.Equal(tasks, l.tasks) {
		return false
	}
	l.tasks = tasks
	return true
}

func (l *taskList) contains(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return id != "" && slices.ContainsFunc(l.tasks, func(task BackgroundTask) bool { return task.ID == id })
}

func (l *taskList) active() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.tasks) > 0
}

type codexTerminals struct {
	taskList
	rpc     func(context.Context, string, any) (codexRPCMessage, error)
	refresh chan struct{}
}

func (c *codexTerminals) stop(ctx context.Context, thread, id string) bool {
	if !c.contains(id) {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	resp, err := c.rpc(ctx, "thread/backgroundTerminals/terminate", map[string]string{"threadId": thread, "processId": id})
	var result struct{ Terminated bool }
	if err != nil || resp.Error != nil || json.Unmarshal(resp.Result, &result) != nil || !result.Terminated {
		return false
	}
	select {
	case c.refresh <- struct{}{}:
	default:
	}
	return true
}

// The list RPC covers the entire thread. Only show terminals that can be
// matched to command items observed by this run, including on resume.
func (c *codexTerminals) list(ctx context.Context, thread string, commands map[string]string) ([]BackgroundTask, bool) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	params := map[string]string{"threadId": thread}
	var tasks []BackgroundTask
	for {
		resp, err := c.rpc(ctx, "thread/backgroundTerminals/list", params)
		var page struct {
			Data       []struct{ ProcessID, ItemID, Command string }
			NextCursor string
		}
		if err != nil || resp.Error != nil || json.Unmarshal(resp.Result, &page) != nil || page.Data == nil {
			return nil, false
		}
		for _, row := range page.Data {
			if row.ProcessID != "" && commands[row.ItemID] == row.ProcessID {
				tasks = append(tasks, BackgroundTask{ID: row.ProcessID, ToolID: row.ItemID, Label: row.Command})
			}
		}
		if page.NextCursor == "" {
			return uniqueTasks(tasks), true
		}
		if params["cursor"] == page.NextCursor {
			return nil, false
		}
		params["cursor"] = page.NextCursor
	}
}
