package core

import (
	"sync"
	"time"
)

const defaultRingCapacity = 5000

// EventBus maintains a fixed-capacity ring buffer of sequenced workspace events
// so mobile SSE clients that disconnect during iOS lock/background transitions
// can replay missed events via `since=<seq>`, or receive a `resyncRequired`
// signal if they lagged past the oldest retained event.
type EventBus struct {
	mu       sync.RWMutex
	capacity int
	ring     []Event
	head     int
	count    int
	seq      uint64
	subs     map[uint64]chan Event
	nextSub  uint64
	watchers map[chan struct{}]struct{}
}

// NewEventBus constructs an EventBus retaining up to capacity recent events.
func NewEventBus(capacity int) *EventBus {
	if capacity <= 0 {
		capacity = defaultRingCapacity
	}
	return &EventBus{
		capacity: capacity,
		ring:     make([]Event, capacity),
		subs:     map[uint64]chan Event{},
		watchers: make(map[chan struct{}]struct{}),
	}
}

// Seq returns the latest published event sequence number.
func (b *EventBus) Seq() uint64 {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.seq
}

// Publish appends an event to the ring buffer and fans it out non-blockingly
// to all active subscribers.
func (b *EventBus) Publish(kind string, payload any) Event {
	b.mu.Lock()
	b.seq++
	ev := Event{
		Seq:       b.seq,
		Kind:      kind,
		Timestamp: time.Now().UTC(),
		Payload:   payload,
	}
	b.ring[b.head] = ev
	b.head = (b.head + 1) % b.capacity
	if b.count < b.capacity {
		b.count++
	}
	for _, ch := range b.subs {
		select {
		case ch <- ev:
		default:
			// Slow consumer; will catch up via since=seq / resync on reconnect.
		}
	}
	// Watchers retain a sequence cursor. Coalescing wakeups never drops events.
	for signal := range b.watchers {
		select {
		case signal <- struct{}{}:
		default:
		}
	}
	b.mu.Unlock()
	return ev
}

// Subscribe returns any buffered events strictly after sinceSeq, whether the
// caller lagged behind the ring buffer and must fetch a full snapshot first,
// a live channel for subsequent events, and an unsubscribe callback.
func (b *EventBus) Subscribe(sinceSeq uint64) (replay []Event, resyncRequired bool, ch <-chan Event, unsubscribe func()) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if sinceSeq != 0 {
		replay, resyncRequired = b.replayLocked(sinceSeq)
	}

	subCh := make(chan Event, 128)
	b.nextSub++
	subID := b.nextSub
	b.subs[subID] = subCh

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			b.mu.Lock()
			if c, ok := b.subs[subID]; ok {
				delete(b.subs, subID)
				close(c)
			}
			b.mu.Unlock()
		})
	}
	return replay, resyncRequired, subCh, unsub
}

// replayLocked returns a contiguous range or requests a snapshot. Checking the
// upper bound first handles daemon restarts even after new events were posted.
func (b *EventBus) replayLocked(since uint64) ([]Event, bool) {
	if since > b.seq || b.seq-since > uint64(b.count) {
		return nil, true
	}
	n := int(b.seq - since)
	if n == 0 {
		return nil, false
	}
	start := (b.head - n + b.capacity) % b.capacity
	events := make([]Event, n)
	copied := copy(events, b.ring[start:])
	copy(events[copied:], b.ring[:n-copied])
	return events, false
}

// EventCursor is a single-reader subscription. A slow reader can recover all
// retained deltas even when it stalls for longer than a channel buffer allows.
type EventCursor struct {
	bus  *EventBus
	wake chan struct{}
	seq  uint64
}

// Watch starts live when since is nil. An explicit zero replays from the start.
// Read once immediately, then again after each wakeup.
func (b *EventBus) Watch(since *uint64) *EventCursor {
	b.mu.Lock()
	defer b.mu.Unlock()
	c := &EventCursor{bus: b, wake: make(chan struct{}, 1), seq: b.seq}
	if since != nil {
		c.seq = *since
	}
	b.watchers[c.wake] = struct{}{}
	return c
}

func (c *EventCursor) Ready() <-chan struct{} { return c.wake }

// Read atomically advances the cursor to the same watermark as the batch.
func (c *EventCursor) Read() (events []Event, latest uint64, resync bool) {
	c.bus.mu.RLock()
	defer c.bus.mu.RUnlock()
	events, resync = c.bus.replayLocked(c.seq)
	c.seq = c.bus.seq
	return events, c.seq, resync
}

func (c *EventCursor) Close() {
	c.bus.mu.Lock()
	defer c.bus.mu.Unlock()
	if _, found := c.bus.watchers[c.wake]; found {
		delete(c.bus.watchers, c.wake)
		close(c.wake)
	}
}
