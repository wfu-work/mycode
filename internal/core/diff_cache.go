package core

import (
	"container/list"
	"context"
	"errors"
	"sync"
)

// diffCache coalesces concurrent loads per key. A zero budget shares only
// in-flight work. Completed entries may be retained only for immutable keys.
type diffCache[V any] struct {
	mu           sync.Mutex
	entries      map[string]*diffLoad[V]
	lru          list.List
	budget, used int
}

type diffLoad[V any] struct {
	key   string
	ready chan struct{}
	value V
	err   error
	cost  int
	item  *list.Element
}

func (c *diffCache[V]) get(ctx context.Context, key string, load func() (V, int, error)) (V, error) {
	var zero V
	for {
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		c.mu.Lock()
		if old := c.entries[key]; old != nil {
			if old.item != nil {
				c.lru.MoveToFront(old.item)
			}
			c.mu.Unlock()
			select {
			case <-old.ready:
				// A cancelled leader must not cancel a still-live request.
				if errors.Is(old.err, context.Canceled) || errors.Is(old.err, context.DeadlineExceeded) {
					continue
				}
				return old.value, old.err
			case <-ctx.Done():
				return zero, ctx.Err()
			}
		}
		if c.entries == nil {
			c.entries = make(map[string]*diffLoad[V])
		}
		call := &diffLoad[V]{key: key, ready: make(chan struct{})}
		c.entries[key] = call
		c.mu.Unlock()

		call.value, call.cost, call.err = load()
		call.cost += len(key) + 256 // account for entry, key, map and LRU overhead
		c.mu.Lock()
		if call.err != nil || call.cost > c.budget {
			delete(c.entries, key)
		} else {
			call.item = c.lru.PushFront(call)
			c.used += call.cost
			for c.used > c.budget || c.lru.Len() > 1024 {
				old := c.lru.Remove(c.lru.Back()).(*diffLoad[V])
				delete(c.entries, old.key)
				c.used -= old.cost
			}
		}
		close(call.ready)
		c.mu.Unlock()
		return call.value, call.err
	}
}
