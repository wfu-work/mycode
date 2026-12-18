package mycodeui

import (
	"fmt"
	"testing"
	"time"

	"mycode/internal/storage"

	"github.com/egoist/mygo"
)

// Start with an already durable, fully resident conversation. The initial
// import, fixture generation and verification are outside the timed loop.
func tailBenchmarkApp(b *testing.B, n int) (*App, *Thread) {
	b.Helper()
	b.Setenv("MYCODE_HOME", b.TempDir())
	a := saveBenchmarkApp(b, n)
	th := a.Threads[1]
	a.Threads = []*Thread{th}
	a.ActiveThreadID = th.ID
	th.LastActiveAt = time.Unix(1234, 0)
	th.Queue = []QueuedMessage{{ID: "queued", Text: "original"}}
	var err error
	a.savePreferencesAfter(func(e error) { err = e })
	if err != nil {
		b.Fatal(err)
	}
	return a, th
}

func BenchmarkWorkspaceTailDispatch(b *testing.B) {
	for _, n := range []int{100, 10000, 50000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			a, th := tailBenchmarkApp(b, n)
			a.Win = new(mygo.Window)
			started, release := make(chan struct{}), make(chan struct{})
			a.enqueuePersist(func() { close(started); <-release })
			<-started
			defer func() {
				a.queuePersistence(persistJob{replaceable: true, run: func() {}})
				close(release)
				a.persistWG.Wait()
				a.Win = nil
			}()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				th.Queue[0].Text = []string{"one", "two"}[i%2]
				a.publishQueue(th)
			}
			b.StopTimer()
		})
	}
}

func BenchmarkWorkspaceTailCommit(b *testing.B) {
	for _, op := range []string{"reply", "queue", "append"} {
		for _, n := range []int{100, 10000, 50000} {
			b.Run(fmt.Sprintf("%s/%d", op, n), func(b *testing.B) {
				a, th := tailBenchmarkApp(b, n)
				var err error
				ack := func(e error) { err = e }
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					text := []string{"one", "two"}[i%2]
					switch op {
					case "reply":
						th.Messages[n-1].Text = text
						a.saveThreadAfter(th, ack)
					case "queue":
						th.Queue[0].Text = text
						a.publishQueue(th)
					case "append":
						th.Messages = append(th.Messages, &Message{ID: fmt.Sprintf("u-%d", i), Text: "prompt", IsUser: true}, &Message{ID: fmt.Sprintf("a-%d", i), Text: text})
						a.saveThreadAfter(th, ack)
					}
					if err != nil {
						b.Fatal(err)
					}
				}
				b.StopTimer()
				p, err := storage.Load(a.PrefsPath)
				if err != nil || len(p.Threads) != 1 || p.WorkspaceRevision != int64(b.N+1) {
					b.Fatalf("checkpoint revision %d: %v", p.WorkspaceRevision, err)
				}
				rows := p.Threads[0].Messages
				last := len(th.Messages) - 1
				if len(rows) != last+1 || rows[0].ID != th.Messages[0].ID || rows[last].Text != th.Messages[last].Text || len(rows[last].Queue) != 1 || rows[last].Queue[0].Text != th.Queue[0].Text || len(rows[last-2].Queue) != 0 {
					b.Fatal("checkpoint changed the prefix, lost the tail or duplicated the draft")
				}
			})
		}
	}
}
