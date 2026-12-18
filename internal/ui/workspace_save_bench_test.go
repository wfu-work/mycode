package mycodeui

import (
	"fmt"
	"path/filepath"
	"testing"

	"mycode/internal/config"
	"mycode/internal/storage"

	"github.com/egoist/mygo"
)

func saveBenchmarkApp(b *testing.B, n int) *App {
	b.Helper()
	a := NewApp()
	a.DisableLiveTerminal()
	a.PrefsPath = filepath.Join(b.TempDir(), "preferences.json")
	a.Threads = []*Thread{
		{ID: "test-a", Status: StatusReady, Provider: ProviderClaude, Workspace: WorkspaceQuick, Messages: longTranscript(1)},
		{ID: "test-b", Status: StatusReady, Provider: ProviderClaude, Workspace: WorkspaceQuick, Messages: longTranscript(n)},
	}
	a.ActiveThreadID = "test-a"
	a.FontSize = config.DefaultFontSize
	b.Cleanup(func() { a.PrefsPath = ""; a.Close() })
	return a
}

// Stop the disk worker at a barrier. Measure only frame-thread work with
// a fixed-size active thread and an unrelated, fully resident conversation.
func BenchmarkWorkspaceSaveDispatch(b *testing.B) {
	for _, op := range []string{"font", "queue"} {
		for _, n := range []int{100, 10000, 50000} {
			b.Run(fmt.Sprintf("%s/elsewhere_%d", op, n), func(b *testing.B) {
				a := saveBenchmarkApp(b, n)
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
				th := a.Threads[0]
				th.Queue = []QueuedMessage{{ID: "queued", Text: "one"}}
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					if op == "font" {
						a.SetFontSize(config.DefaultFontSize + 1 - i%2)
					} else {
						th.Queue[0].Text = []string{"two", "one"}[i%2]
						a.publishQueue(th)
					}
				}
				b.StopTimer()
			})
		}
	}
}

// A nil window makes the real persistence path synchronous, including the
// SQLite commit. Exclude the initial save.
func BenchmarkWorkspaceSettingsCommit(b *testing.B) {
	for _, n := range []int{100, 10000, 50000} {
		b.Run(fmt.Sprintf("elsewhere_%d", n), func(b *testing.B) {
			a := saveBenchmarkApp(b, n)
			var err error
			a.savePreferencesAfter(func(e error) { err = e })
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				a.SetFontSize(config.DefaultFontSize + 1 - i%2)
			}
			b.StopTimer()
			p, err := storage.Load(a.PrefsPath)
			if err != nil || len(p.Threads) != 2 || len(p.Threads[1].Messages) != n || p.FontSize != a.FontSize {
				b.Fatalf("persisted settings/history mismatch: %v", err)
			}
		})
	}
}
