package mycodeui

import (
	"testing"

	"mycode/internal/config"
	"mycode/internal/storage"
)

// Measure restoration through the desktop entry points. For a background tab,
// only the first focus is timed. Include the persistence barrier so moving work
// into the writer queue cannot make loading appear faster.
func BenchmarkWorkspaceLoad(b *testing.B) {
	for _, tc := range []struct {
		name            string
		tools, deferred bool
	}{
		{"startup_50000", false, false}, {"open_50000", false, true},
		{"startup_tools", true, false}, {"open_tools", true, true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.Setenv("MYCODE_HOME", b.TempDir())
			seed, want := deepWorkspace(b, tc.tools)
			path := seed.PrefsPath
			seed.PrefsPath = ""
			seed.Close()
			p, err := storage.LoadStartup(path)
			if err != nil {
				b.Fatal(err)
			}
			p.StartupBehavior = 0
			p.ChatLayout = &config.SavedPane{Tabs: []config.SavedTab{{ThreadID: want.ID}}, Focused: true}
			if tc.deferred {
				p.Threads = append(p.Threads, config.SavedThread{ID: "visible", Workspace: "quick", Provider: "claude"})
				p.ChatLayout.Tabs = append([]config.SavedTab{{ThreadID: "visible"}}, p.ChatLayout.Tabs...)
			}
			if err := storage.SaveSettings(path, p); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			b.StopTimer()
			for i := 0; i < b.N; i++ {
				a := NewApp()
				a.DisableLiveTerminal()
				if !tc.deferred {
					b.StartTimer()
				}
				initial, err := storage.LoadStartup(path)
				if err != nil {
					b.Fatal(err)
				}
				a.ApplyPreferences(path, initial)
				th := a.threadByID(want.ID)
				if tc.deferred {
					if th == nil || th.history == nil || len(th.Messages) != 8 {
						b.Fatal("expected deferred history")
					}
					pane := a.Panes[0]
					b.StartTimer()
					pane.ActiveTab = pane.threadTabIndex(want.ID)
					a.focusPane(pane)
				}
				a.persistWG.Wait()
				b.StopTimer()
				if th == nil || th.history != nil || len(th.Messages) != len(want.Messages) {
					b.Fatal("incomplete history")
				}
				for j, m := range th.Messages {
					w := want.Messages[j]
					if m.ID != w.ID || m.Text != w.Text || w.Tools != nil && (m.Tools == nil || len(m.Tools.Items) != 1 || m.Tools.Items[0].Detail != w.Tools.Items[0].Detail) {
						b.Fatalf("row %d changed", j)
					}
				}
				a.PrefsPath = ""
				a.Close()
			}
		})
	}
}

// Isolate the full resident scan from the queue drain and SQLite commit
// measured by BenchmarkWorkspaceDeepClose.
func BenchmarkWorkspaceVerifyCheckpoint(b *testing.B) {
	for _, tc := range []struct {
		name  string
		tools bool
	}{{"text_50000", false}, {"tools", true}} {
		b.Run(tc.name, func(b *testing.B) {
			b.Setenv("MYCODE_HOME", b.TempDir())
			a, th := deepWorkspace(b, tc.tools)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				a.workspaceWriter.verifyCheckpoint(th)
			}
			b.StopTimer()
			if th.savePrefix != len(th.Messages)-1 || len(th.dirtyRows) != 0 {
				b.Fatal("clean history marked dirty")
			}
			th.Messages[1].Text = "unsignaled edit"
			a.workspaceWriter.verifyCheckpoint(th)
			if !th.dirtyRows[1] {
				b.Fatal("missed an early edit")
			}
			a.PrefsPath = ""
			a.Close()
		})
	}
}
