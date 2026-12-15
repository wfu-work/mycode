package remote

import (
	"encoding/json"
	"sync"

	"mycode/internal/core"
)

// One public response per server, after authentication. Keep request-specific
// data and private checkpoints out of it. Never hold the lock over network I/O.
type workflowListCache struct {
	mu       sync.Mutex
	source   *core.WorkflowService
	revision uint64
	data     []byte
}

func (c *workflowListCache) load(service *core.WorkflowService) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	previous := c.revision
	if c.source != service {
		previous = 0
	}
	list, revision := service.ListSince(previous)
	if list == nil {
		return c.data, nil
	}
	data, err := json.Marshal(workflowList{Workflows: list})
	if err != nil {
		return nil, err
	}
	data = append(data, '\n')
	// Retain at most 1 MiB even for unusually verbose histories.
	if len(data) <= 1<<20 {
		c.source, c.revision, c.data = service, revision, data
	} else {
		c.source, c.revision, c.data = nil, 0, nil
	}
	return data, nil
}
