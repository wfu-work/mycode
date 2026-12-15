package mycodeui

import (
	"strconv"
	"strings"
	"testing"

	"mycode/internal/agent"
)

func TestChatDeltaBatchBoundaries(t *testing.T) {
	var s streamDeltas
	first := agent.Event{Kind: agent.EventText, Text: "a", TextID: "one"}
	for _, other := range []*agent.Event{
		nil,
		{Kind: agent.EventToolStart},
		{Kind: agent.EventDone},
		{Kind: agent.EventText, TextID: "two", Text: "x"},
		{Kind: agent.EventText, TextID: "one", BlockID: "b", Text: "x"},
		{Kind: agent.EventText, TextID: "one", Text: "x", ReplaceBlock: true},
		{Kind: agent.EventThinking, TextID: "one", Text: "thinking"},
	} {
		b, joined := s.add(&first)
		if b == nil || joined {
			t.Fatal("missing initial batch")
		}
		if _, joined = s.add(&first); !joined {
			t.Fatal("adjacent append was not batched")
		}
		mid, joined := s.add(other)
		if joined {
			t.Fatalf("merged across event %+v", other)
		}
		end, joined := s.add(&first)
		if joined || end == nil || s.take(b) != "aa" {
			t.Fatal("incorrect boundary")
		}
		if mid != nil && s.take(mid) != other.Text {
			t.Fatal("wrong middle event")
		}
		if _, joined = s.add(&first); !joined || s.take(end) != "aa" {
			t.Fatal("older batch consumed a newer one")
		}
	}
	large := first
	large.Text = strings.Repeat("a", maxDeltaBytes)
	b, _ := s.add(&large)
	next, joined := s.add(&first)
	if joined || s.take(b) != large.Text || s.take(next) != "a" {
		t.Fatal("batch exceeded byte limit")
	}
}

func TestChatBatchedRunnerPreservesTimeline(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	defer a.Close()
	runner := make(streamRunner, 1)
	a.Runner = runner
	th := a.activeThread()
	msg := &Message{ID: "batch"}
	th.Messages = []*Message{msg}
	a.launchAgentTurn(th, msg, "sample")
	a.Sync()
	tester.Frame()
	emit := runner.awaitStart(t)
	for _, ev := range []agent.Event{
		{Kind: agent.EventThinking, Text: "First"},
		{Kind: agent.EventThinking, Text: " "},
		{Kind: agent.EventThinking, Text: "Second"},
		{Kind: agent.EventText, BlockID: "1", Text: "old"},
		{Kind: agent.EventText, BlockID: "1", Text: " draft"},
		{Kind: agent.EventToolStart, ToolID: "tool", ToolLabel: "Sample"},
		{Kind: agent.EventToolEnd, ToolID: "tool"},
		{Kind: agent.EventText, BlockID: "1", Text: "updated", ReplaceBlock: true},
		{Kind: agent.EventText, BlockID: "2", Text: "next"},
		{Kind: agent.EventText, BlockID: "2", Text: " paragraph"},
		{Kind: agent.EventDone},
	} {
		emit(ev)
	}
	tester.Frame()
	if msg.Text != "updated\n\nnext paragraph" || msg.ThinkingLive || len(a.sig.streamMessages) != 0 {
		t.Fatalf("incorrect final state: %q", msg.Text)
	}
	if msg.Tools == nil || len(msg.Tools.Items) != 2 || msg.Tools.Items[0].Detail != "FirstSecond" || msg.Tools.Items[1].textOffset != len("updated") {
		t.Fatalf("incorrect activity order: %+v", msg.Tools)
	}
}

func TestChatDiagramCacheBudget(t *testing.T) {
	var a App
	c := &a.diagramCache
	get := func(src string) *diagramCacheEntry {
		return c.getOrBuild(diagramCacheKey{src: src}, func() *diagramCacheEntry { return &diagramCacheEntry{svgText: "<svg/>"} })
	}
	first, second := get("0"), get("1")
	for i := 2; i < maxDiagramCacheEntries; i++ {
		get(strconv.Itoa(i))
	}
	get("0")
	get("next")
	if get("0") != first || get("1") == second || len(c.entries) != maxDiagramCacheEntries {
		t.Fatal("diagram cache discarded hot entries")
	}
	get(strings.Repeat("x", maxDiagramCacheBytes))
	if c.bytes > maxDiagramCacheBytes || get("0") != first {
		t.Fatal("oversized diagram displaced other entries")
	}
	a.resetViewStates()
	if len(c.entries) != 0 || c.bytes != 0 {
		t.Fatal("diagram cache retained after reset")
	}
}
