package core

import (
	"math"
	"testing"
)

func TestRestartedBusRejectsStaleCursorEvenWithFreshEvents(t *testing.T) {
	bus := NewEventBus(3)
	for _, n := range []int{0, 1, 3, 5} {
		for bus.Seq() < uint64(n) {
			bus.Publish("thread.finished", nil)
		}
		for _, seq := range []uint64{100, math.MaxUint64} {
			replay, reset, _, stop := bus.Subscribe(seq)
			stop()
			if !reset || len(replay) != 0 {
				t.Fatalf("legacy current=%d old=%d reset=%t replay=%d", n, seq, reset, len(replay))
			}
			cursor := bus.Watch(&seq)
			got, latest, reset := cursor.Read()
			cursor.Close()
			if !reset || latest != uint64(n) || len(got) != 0 {
				t.Fatalf("current=%d old=%d latest=%d reset=%t replay=%d", n, seq, latest, reset, len(got))
			}
		}
	}
}

func TestEventCursorCoalescesWakeupsWithoutSkippingSlowReader(t *testing.T) {
	bus := NewEventBus(256)
	bus.Publish("existing", nil)
	live := bus.Watch(nil)
	defer live.Close()
	if events, latest, reset := live.Read(); len(events) != 0 || latest != 1 || reset {
		t.Fatalf("fresh subscription replayed history: %v %v %v", events, latest, reset)
	}
	zero := uint64(0)
	start := bus.Watch(&zero)
	defer start.Close()
	if events, latest, reset := start.Read(); len(events) != 1 || latest != 1 || reset {
		t.Fatalf("explicit zero should replay from start: %v %v %v", events, latest, reset)
	}
	for i := 0; i < 200; i++ {
		bus.Publish("message.delta", nil)
	}
	bus.Publish("approval.requested", nil)
	select {
	case <-live.Ready():
	default:
		t.Fatal("missing wakeup")
	}
	batch, latest, reset := live.Read()
	if reset || len(batch) != 201 || latest != 202 || batch[200].Kind != "approval.requested" {
		t.Fatalf("stalled reader: count=%d latest=%d reset=%t", len(batch), latest, reset)
	}
	for i, ev := range batch {
		if ev.Seq != uint64(i+2) {
			t.Fatalf("gap at %d: %d", i, ev.Seq)
		}
	}
	for i := 0; i < 256; i++ {
		bus.Publish("thread.status", nil)
	}
	if events, latest, reset := live.Read(); len(events) != 256 || latest != 458 || reset || events[0].Seq != 203 || events[255].Seq != 458 {
		t.Fatalf("full ring should replay: count=%d latest=%d reset=%t", len(events), latest, reset)
	}
	if events, latest, reset := start.Read(); len(events) != 0 || latest != 458 || !reset {
		t.Fatalf("overflow requires full snapshot: count=%d latest=%d reset=%t", len(events), latest, reset)
	}
	bus.Publish("thread.finished", nil)
	if events, latest, reset := start.Read(); len(events) != 1 || latest != 459 || reset || events[0].Kind != "thread.finished" {
		t.Fatalf("failed to resume after reset: %v %v %v", events, latest, reset)
	}
	start.Close()
	start.Close()
	bus.Publish("closed", nil)
}

func TestEventCursorBoundedCatchUpAndRelease(t *testing.T) {
	b := NewEventBus(5)
	for range 7 {
		b.Publish("first", nil)
	}
	since := uint64(2)
	c := b.Watch(&since)
	buf := make([]Event, 2)
	for i, want := range []uint64{4, 6, 7} {
		if i > 0 && len(c.Ready()) != 1 {
			t.Fatal("more events but no wakeup")
		}
		got, last, reset := c.ReadInto(buf)
		if reset || last != want || len(got) != min(2, 5-2*i) || &got[0] != &buf[0] || got[0].Seq != uint64(3+2*i) {
			t.Fatalf("batch %d: %+v latest=%d reset=%v", i, got, last, reset)
		}
		clear(got)
	}
	if len(c.Ready()) != 0 {
		t.Fatal("obsolete wakeup")
	}
	for range 6 {
		b.Publish("overflow", nil)
	}
	if got, last, reset := c.ReadInto(buf); !reset || last != 13 || len(got) != 0 {
		t.Fatalf("overflow: %+v latest=%d reset=%v", got, last, reset)
	}
	c.Close()
	if len(b.watchers) != 0 {
		t.Fatal("watcher leaked")
	}
}
