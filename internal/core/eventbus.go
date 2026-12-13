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
	b.mu.Unlock()
	return ev
}

// Subscribe returns any buffered events strictly after sinceSeq, whether the
// caller lagged behind the ring buffer and must fetch a full snapshot first,
// a live channel for subsequent events, and an unsubscribe callback.
func (b *EventBus) Subscribe(sinceSeq uint64) (replay []Event, resyncRequired bool, ch <-chan Event, unsubscribe func()) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if sinceSeq > 0 && b.count > 0 {
		oldestIdx := (b.head - b.count + b.capacity) % b.capacity
		oldestSeq := b.ring[oldestIdx].Seq
		if sinceSeq+1 < oldestSeq {
			resyncRequired = true
		} else {
			for i := 0; i < b.count; i++ {
				ev := b.ring[(oldestIdx+i)%b.capacity]
				if ev.Seq > sinceSeq {
					replay = append(replay, ev)
				}
			}
		}
	} else if sinceSeq > b.seq {
		// Client sequence is ahead of a freshly restarted daemon.
		resyncRequired = true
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
