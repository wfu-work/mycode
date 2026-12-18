package mycodeui

import (
	"path/filepath"
	"strings"
	"testing"

	"mycode/internal/config"
	"mycode/internal/storage"

	"github.com/egoist/mygo"
)

func TestWorkspaceTailFirstEditAndClose(t *testing.T) {
	t.Setenv("MYCODE_HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "preferences.json")
	th := &Thread{ID: "one", Provider: ProviderClaude, Workspace: WorkspaceQuick, Messages: longTranscript(128)}
	p := config.DefaultPreferences()
	rows := buildSavedMessages(th)
	detail := strings.Repeat("original tool detail ", 1000)
	rows[1].Tools = []config.SavedToolItem{{ID: "tool-1", Kind: "command", Detail: detail}}
	p.Threads = []config.SavedThread{{ID: th.ID, Provider: "claude", Workspace: "quick", Messages: rows}}
	if err := storage.SaveSettings(path, p); err != nil {
		t.Fatal(err)
	}
	p, err := storage.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	a := NewApp()
	a.DisableLiveTerminal()
	a.ApplyPreferences(path, p)
	th = a.threadByID("one")
	a.enqueueMessage(th, QueuedMessage{ID: "draft", Text: "send later"})
	check := func(count int) {
		t.Helper()
		checkWorkspaceSaved(t, path, func(saved config.Preferences) {
			msgs := saved.Threads[0].Messages
			if len(msgs) != count || len(msgs[1].Tools) != 1 || msgs[1].Tools[0].Detail != detail {
				t.Fatal("legacy tool payload or history lost")
			}
			if len(msgs[count-1].Queue) != 1 || msgs[count-1].Queue[0].ID != "draft" {
				t.Fatal("queue missing from last message")
			}
			for _, m := range msgs[:count-1] {
				if len(m.Queue) != 0 {
					t.Fatalf("stale queue on %s", m.ID)
				}
			}
		})
	}
	check(128)
	th.Messages = append(th.Messages, &Message{ID: "user", IsUser: true, Text: "new prompt"}, &Message{ID: "reply", Text: "initial"})
	a.saveThreadAfter(th, func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	})
	check(130)
	th.Messages[129].Text = "final"
	a.saveReply(th, th.Messages[129])
	a.Close()
	check(130)
	checkWorkspaceSaved(t, path, func(saved config.Preferences) {
		if saved.Threads[0].Messages[129].Text != "final" {
			t.Fatal("last reply was not saved")
		}
	})
}

func TestWorkspaceTailMergesPendingEditsAndQueue(t *testing.T) {
	t.Setenv("MYCODE_HOME", t.TempDir())
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	a.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	th := &Thread{ID: "long", Provider: ProviderClaude, Workspace: WorkspaceQuick, Messages: longTranscript(2048)}
	a.Threads = []*Thread{th}
	a.SavePreferences()
	a.Win = new(mygo.Window)
	started, release := make(chan struct{}), make(chan struct{})
	a.enqueuePersist(func() { close(started); <-release })
	<-started
	// An older task updates just before an append and queue checkpoint.
	th.Messages[2043].Text = "late task update"
	a.saveReply(th, th.Messages[2043])
	th.Messages = append(th.Messages, &Message{ID: "prompt", IsUser: true}, &Message{ID: "reply", Text: "latest"})
	a.enqueueMessage(th, QueuedMessage{ID: "draft", Text: "queued"})
	a.SaveSettings()
	v := a.workspaceWriter.pending[th.ID]
	start, n := historyOffset(v.history), len(v.messages)
	close(release)
	a.persistWG.Wait()
	a.Win = nil
	if start != 2043 || n != 7 {
		t.Fatalf("merged range = %d + %d, want 2043 + 7", start, n)
	}
	checkWorkspaceSaved(t, a.PrefsPath, func(saved config.Preferences) {
		rows := saved.Threads[0].Messages
		if len(rows) != 2050 || rows[0].Text != th.Messages[0].Text || rows[2043].Text != "late task update" || rows[2049].Text != "latest" || len(rows[2049].Queue) != 1 {
			t.Fatal("coalescing lost part of a pending suffix")
		}
	})
}

func TestWorkspaceTailRollbackThenOpenAndRetry(t *testing.T) {
	path := deferredTestProfile(t)
	p, err := storage.LoadStartup(path)
	if err != nil {
		t.Fatal(err)
	}
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	a.ApplyPreferences(path, p)
	th := a.threadByID("older")
	th.Messages[4].Text = "recovered"
	th.dirtyMessage(th.Messages[4])
	// A duplicate index entry rolls back the transaction.
	a.Threads = append(a.Threads, a.Threads[0])
	var failed error
	a.saveThreadAfter(th, func(err error) { failed = err })
	a.Threads = a.Threads[:len(a.Threads)-1]
	if failed == nil {
		t.Fatal("expected failed transaction")
	}
	v := a.workspaceWriter.pending[th.ID]
	if v == nil || historyOffset(v.history) != 96 || len(v.messages) != 4 {
		t.Fatal("incorrect absolute history offset")
	}
	pane := a.Panes[0]
	pane.ActiveTab = pane.threadTabIndex(th.ID)
	a.focusPane(pane)
	if len(th.Messages) != 100 || th.history != nil {
		t.Fatal("history not opened")
	}
	th.Messages[99].Text = "later"
	a.saveReply(th, th.Messages[99])
	checkWorkspaceSaved(t, path, func(saved config.Preferences) {
		msgs := saved.Threads[1].Messages
		if len(msgs) != 100 || msgs[0].ID != "msg-1" || msgs[96].Text != "recovered" || msgs[99].Text != "later" || len(msgs[1].Tools[0].Detail) != 7500 {
			t.Fatal("history changed across retry")
		}
	})
}

func TestWorkspaceTailOrderedTruncation(t *testing.T) {
	t.Setenv("MYCODE_HOME", t.TempDir())
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	a.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	th := &Thread{ID: "session", Provider: ProviderClaude, Workspace: WorkspaceQuick, Messages: longTranscript(128)}
	a.Threads = []*Thread{th}
	a.SavePreferences()
	th.Messages[75].Text = "historical change"
	a.saveReply(th, th.Messages[75])
	th.Messages = th.Messages[:80]
	a.publishQueue(th)
	checkWorkspaceSaved(t, a.PrefsPath, func(saved config.Preferences) {
		rows := saved.Threads[0].Messages
		if len(rows) != 80 || rows[75].Text != "historical change" || rows[79].ID != "history-79" {
			t.Fatal("truncation lost rows or retained deleted messages")
		}
	})
	th.Messages = nil
	a.publishQueue(th)
	checkWorkspaceSaved(t, a.PrefsPath, func(saved config.Preferences) {
		if len(saved.Threads[0].Messages) != 0 {
			t.Fatal("empty checkpoint retained a prefix")
		}
	})
}
