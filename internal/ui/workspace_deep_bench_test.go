package mycodeui

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mycode/internal/storage"
)

// Use a real writer and a single fully resident conversation. Every second
// message in the large fixture carries a distinct 4 KiB command result.
func deepWorkspace(b *testing.B, tools bool) (*App, *Thread) {
	b.Helper()
	a := NewApp()
	a.DisableLiveTerminal()
	a.PrefsPath = filepath.Join(b.TempDir(), "preferences.json")
	n := 50000
	if tools {
		n = 10000
	}
	th := &Thread{ID: "chat", Provider: ProviderClaude, Workspace: WorkspaceQuick, Status: StatusReady, LastActiveAt: time.Unix(1234, 0), Messages: longTranscript(n)}
	if tools {
		for i := 1; i < n; i += 2 {
			th.Messages[i].Tools = &ToolCallGroup{Items: []*ToolCallItem{{ID: fmt.Sprintf("tool-%d", i), Kind: "command", Detail: fmt.Sprintf("%08d", i) + strings.Repeat("result: ", 511)}}}
		}
	}
	a.Threads = []*Thread{th}
	a.ActiveThreadID = th.ID
	a.savePreferencesAfter(func(err error) {
		if err != nil {
			b.Fatal(err)
		}
	})
	return a, th
}

func checkDeepWorkspace(b *testing.B, a *App, th *Thread, rev int64) {
	b.Helper()
	p, err := storage.Load(a.PrefsPath)
	if err != nil || len(p.Threads) != 1 || p.WorkspaceRevision != rev || len(p.Threads[0].Messages) != len(th.Messages) {
		b.Fatalf("revision %d, read error %v", p.WorkspaceRevision, err)
	}
	for i, row := range p.Threads[0].Messages {
		m := th.Messages[i]
		if row.ID != m.ID || row.Text != m.Text || m.Tools != nil && (len(row.Tools) != 1 || row.Tools[0].Detail != m.Tools.Items[0].Detail) {
			b.Fatalf("row %d changed", i)
		}
	}
}

func BenchmarkWorkspaceDeepEdit(b *testing.B) {
	for _, tc := range []struct {
		name        string
		tools, tail bool
	}{{"early_50000", false, false}, {"tool_tail", true, true}, {"tool_early", true, false}} {
		b.Run(tc.name, func(b *testing.B) {
			b.Setenv("MYCODE_HOME", b.TempDir())
			a, th := deepWorkspace(b, tc.tools)
			m := th.Messages[1]
			if tc.tail {
				m = th.Messages[len(th.Messages)-1]
			}
			b.ReportAllocs()
			b.ResetTimer()
			if tc.tools {
				b.ReportMetric(float64(len(th.Messages)/2*4096), "tool-B")
			}
			for i := 0; i < b.N; i++ {
				m.Text = []string{"updated", "a different result"}[i%2]
				a.saveReply(th, m)
			}
			b.StopTimer()
			checkDeepWorkspace(b, a, th, int64(b.N+1))
			a.PrefsPath = ""
			a.Close()
		})
	}
}

// Time App.Close itself, including queue drain, the final transaction and
// writer shutdown. Deliberately omit a save notification for the last edit.
func BenchmarkWorkspaceDeepClose(b *testing.B) {
	for _, tc := range []struct {
		name         string
		tools, dirty bool
	}{{"clean_50000", false, false}, {"dirty_50000", false, true}, {"dirty_tools", true, true}} {
		b.Run(tc.name, func(b *testing.B) {
			b.Setenv("MYCODE_HOME", b.TempDir())
			b.ReportAllocs()
			b.ResetTimer()
			b.StopTimer()
			for i := 0; i < b.N; i++ {
				a, th := deepWorkspace(b, tc.tools)
				if tc.tools {
					b.ReportMetric(float64(len(th.Messages)/2*4096), "tool-B")
				}
				if tc.dirty {
					th.Messages[1].Text = "unsignaled early edit"
					th.Messages[len(th.Messages)-1].Text = "final edit"
				}
				b.StartTimer()
				a.Close()
				b.StopTimer()
				checkDeepWorkspace(b, a, th, 2)
			}
		})
	}
}
