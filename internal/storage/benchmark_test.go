package storage

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"mycode/internal/config"
)

func benchmarkProfile(b *testing.B, threads, messages int) (string, config.Preferences) {
	b.Helper()
	path := filepath.Join(b.TempDir(), "preferences.json")
	p := config.DefaultPreferences()
	for i := 0; i < threads; i++ {
		th := config.SavedThread{ID: fmt.Sprintf("thread-%d", i), Workspace: "quick"}
		for j := 0; j < messages; j++ {
			th.Messages = append(th.Messages, config.SavedMessage{ID: fmt.Sprintf("msg-%d", j+1), IsUser: j%2 == 0, Text: strings.Repeat("sample text ", 96)})
		}
		p.Threads = append(p.Threads, th)
	}
	if err := SaveSettings(path, p); err != nil {
		b.Fatal(err)
	}
	p.WorkspaceRevision = 1
	return path, p
}

func BenchmarkWorkspaceStartup(b *testing.B) {
	path, _ := benchmarkProfile(b, 48, 128)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		got, err := LoadStartup(path)
		if err != nil || len(got.Threads) != 48 {
			b.Fatal(err)
		}
	}
}

func BenchmarkWorkspaceTailEdit(b *testing.B) {
	path, p := benchmarkProfile(b, 1, 2048)
	w := NewWriter(path, 1)
	defer w.Close()
	messages := p.Threads[0].Messages
	p.Threads[0].Messages = nil
	changed := Transcripts{p.Threads[0].ID: messages}
	if err := w.Commit(p, changed); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		messages[len(messages)-1].Text = fmt.Sprint(i)
		if err := w.Commit(p, changed); err != nil {
			b.Fatal(err)
		}
	}
}
