package mycodeui

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"mycode/internal/agent"

	"github.com/egoist/mygo/ui"
)

func longTranscript(n int) []*Message {
	msgs := make([]*Message, n)
	for i := range msgs {
		id := strconv.Itoa(i)
		msgs[i] = &Message{ID: "history-" + id, IsUser: i%2 == 0, Text: "Synthetic turn " + id + " with a small paragraph."}
	}
	return msgs
}

func longChatFixture(b *testing.B, n int) (*App, *ui.Tester, *Thread) {
	b.Helper()
	a, tester := newHeadlessApp(false, "en")
	b.Cleanup(a.Close)
	th := a.activeThread()
	th.Messages = longTranscript(n)
	a.Sync()
	tester.Advance(300 * time.Millisecond)
	return a, tester, th
}

// Run all cases with the same fixed iteration count. The stream case grows
// a real Markdown reply, so a variable iteration count would bias timings.
func BenchmarkChatHistory(b *testing.B) {
	for _, n := range []int{100, 10000} {
		b.Run("scalar-sync/"+strconv.Itoa(n), func(b *testing.B) {
			a, _, _ := longChatFixture(b, n)
			b.ReportAllocs()
			for b.Loop() {
				a.syncScalarSignals()
			}
		})
	}
	b.Run("stream-64/10000", func(b *testing.B) {
		a, tester, th := longChatFixture(b, 10000)
		runner := make(streamRunner, 1)
		a.Runner = runner
		last := th.Messages[len(th.Messages)-1]
		a.launchAgentTurn(th, last, "sample")
		a.Sync()
		tester.Frame()
		emit := <-runner
		b.ReportAllocs()
		for b.Loop() {
			for range 64 {
				emit(agent.Event{Kind: agent.EventText, Text: " abc"})
			}
			tester.Frame()
		}
		if strings.Count(last.Text, " abc") != b.N*64 {
			b.Fatal("dropped output")
		}
		emit(agent.Event{Kind: agent.EventDone})
		tester.Frame()
	})
	b.Run("scroll/10000", func(b *testing.B) {
		a, tester, th := longChatFixture(b, 10000)
		list := a.focusedPane().chatList
		b.ReportAllocs()
		i := 0
		for b.Loop() {
			list.ScrollTo((i*97)%len(th.Messages), 0)
			tester.Frame()
			i++
		}
		b.ReportMetric(float64(len(a.viewState.messages)), "cache-entries")
		var retained int
		for _, msg := range th.Messages {
			if msg.textSig != nil {
				retained++
			}
		}
		b.ReportMetric(float64(retained), "reactive-rows")
	})
}
