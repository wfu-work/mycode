package mycodeui

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"mycode/internal/agent"
)

func TestChatVirtualRowsFollowHistory(t *testing.T) {
	for _, tc := range []struct {
		locale string
		dark   bool
	}{{"en", false}, {"zh-Hans", true}} {
		t.Run(tc.locale, func(t *testing.T) {
			a, tester := newHeadlessApp(tc.dark, tc.locale)
			defer a.Close()
			th := a.activeThread()
			all := longTranscript(10000)
			th.Messages = all[len(all)-60:]
			a.Sync()
			tester.Advance(300 * time.Millisecond)
			list := a.focusedPane().chatList
			if list == nil || !list.AtEnd() {
				t.Fatal("did not open at latest turn")
			}
			list.ScrollTo(14, style.Start)
			tester.Frame()
			first, last := list.Visible()
			if first >= last || first == 0 || last >= len(th.Messages) {
				t.Fatalf("reading range = %d..%d", first, last)
			}
			anchor := th.Messages[first]
			th.Messages = all
			a.syncThreadTurn(th)
			tester.Frame()
			got, end := list.Visible()
			if got >= end || th.Messages[got] != anchor {
				t.Fatalf("history moved reader: expected row %s, visible range %d..%d", anchor.ID, got, end)
			}
			for i := range 40 {
				list.ScrollTo(i*200, style.Start)
				tester.Frame()
			}
			var retained int
			for _, msg := range th.Messages {
				if msg.textSig != nil || msg.doneSig != nil || msg.activityRev != nil {
					retained++
				}
			}
			if retained > 32 || retained == 0 || len(a.viewState.messages) > 32 || len(a.viewState.mounted) > 32 {
				t.Fatalf("unbounded viewport: signals=%d markdown=%d mounted=%d", retained, len(a.viewState.messages), len(a.viewState.mounted))
			}
			tail := all[len(all)-1]
			tail.Text = "Updated while away"
			a.syncThreadTurn(th)
			tester.Frame()
			if tail.textSig != nil {
				t.Fatal("offscreen history retained a live signal")
			}
			list.ScrollToEnd()
			tester.Advance(time.Second)
			if !list.AtEnd() || tail.textSig == nil || tail.textSig.Peek() != tail.Text || !tester.HasText(tail.Text) {
				t.Fatal("returning to latest did not mount current content")
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "long-chat-"+tc.locale+".png"), tester.Image())
			}
		})
	}
}

func TestChatSplitRowsShareSignals(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	defer a.Close()
	th := a.activeThread()
	th.Messages = longTranscript(100)
	a.Sync()
	tester.Frame()
	second := &ChatPane{ID: "second", Tabs: []*ChatTab{{ID: "other-tab", ThreadID: th.ID}}}
	a.splitPane(a.Panes[0], second, SplitRight)
	tester.Frame()
	tail := th.Messages[len(th.Messages)-1]
	if a.viewState.mounted[tail].refs != 2 {
		t.Fatalf("expected both panes, got %d", a.viewState.mounted[tail].refs)
	}
	second.chatList.ScrollTo(0, style.Start)
	tester.Frame()
	if a.viewState.mounted[tail].refs != 1 || tail.textSig == nil {
		t.Fatal("other pane lost the mounted reply")
	}
	tail.Text = "Second pane scrolled away"
	a.syncScalarSignals()
	tester.Frame()
	if tail.textSig.Peek() != tail.Text {
		t.Fatal("remaining pane did not receive update")
	}
}

func TestChatMarkdownBudget(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	first := &Message{ID: "0"}
	for i := range markdownCacheEntries {
		a.formatMessageDisplayMarkdown(&Message{ID: strconv.Itoa(i)}, "example", "", false)
	}
	a.formatMessageDisplayMarkdown(first, "example", "", false)
	a.formatMessageDisplayMarkdown(&Message{ID: "next"}, "example", "", false)
	if len(a.viewState.messages) != markdownCacheEntries || a.viewState.messages[first.ID] == nil || a.viewState.messages["1"] != nil {
		t.Fatal("markdown cache did not evict the least recently used entry")
	}
	huge := strings.Repeat("x", markdownCacheBytes+1)
	if got := a.formatMessageDisplayMarkdown(first, huge, "", false); got != huge || a.viewState.markdownBytes > markdownCacheBytes || a.viewState.messages[first.ID] != nil {
		t.Fatal("oversized entry retained or output truncated")
	}
	if a.viewState.messages["next"] == nil {
		t.Fatal("oversized markdown evicted unrelated entries")
	}
	a.resetViewStates()
	if a.viewState.markdownBytes != 0 || len(a.viewState.messages) != 0 || a.viewState.recent.Len() != 0 {
		t.Fatal("reset retained render state")
	}
}

func TestChatLongStreamFinalFlush(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	defer a.Close()
	th := a.activeThread()
	m := &Message{ID: "long", Text: strings.Repeat("word ", 1024), ThinkingLive: true}
	th.Messages = []*Message{m}
	th.Status = StatusRunning
	a.Sync()
	tester.Frame()
	for i := range 2 {
		a.applyAgentEvent(th, m, agent.Event{Kind: agent.EventText, Text: strconv.Itoa(i)}, nil, false)
		tester.Frame()
	}
	if m.textSig.Peek() == m.Text || !strings.HasSuffix(m.Text, "01") {
		t.Fatal("long stream should retain model output while coalescing display updates")
	}
	tester.Advance(64 * time.Millisecond)
	if m.textSig.Peek() != m.Text || len(a.sig.streamMessages) != 0 {
		t.Fatal("a pause in the stream left the last word hidden")
	}
	for range 2 {
		a.applyAgentEvent(th, m, agent.Event{Kind: agent.EventText, Text: " more"}, nil, false)
		tester.Frame()
	}
	if m.textSig.Peek() == m.Text {
		t.Fatal("expected a held update before completion")
	}
	a.applyAgentEvent(th, m, agent.Event{Kind: agent.EventDone}, nil, false)
	tester.Frame()
	if m.textSig.Peek() != m.Text || !m.doneSig.Peek() || len(a.sig.streamMessages) != 0 {
		t.Fatal("completion did not publish the held text")
	}
}
