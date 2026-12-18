package mycodeui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"mycode/internal/config"
	"mycode/internal/storage"

	"github.com/egoist/mygo"
)

// Check the durable workspace. Assertions run
// before Close, so a final full checkpoint cannot hide a lost partial write.
func checkWorkspaceSaved(t *testing.T, path string, check func(config.Preferences)) {
	t.Helper()
	p, err := storage.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	check(p)
}

func TestWorkspaceSettingsAndQueueIsolation(t *testing.T) {
	path := deferredTestProfile(t)
	p, err := storage.LoadStartup(path)
	if err != nil {
		t.Fatal(err)
	}
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	a.ApplyPreferences(path, p)
	active, other := a.threadByID("visible"), a.threadByID("older")
	if active == nil || other == nil || other.history == nil {
		t.Fatal("expected a visible session and a deferred session")
	}
	last := other.Messages[len(other.Messages)-1]
	original := last.Text
	// A transient, uncheckpointed UI edit makes a full export observable.
	last.Text = "not part of this save"
	other.Pinned = true
	a.SetFontSize(config.DefaultFontSize + 1)
	active.Messages = []*Message{{ID: "reply-1", Text: "ready"}}
	a.enqueueMessage(active, QueuedMessage{ID: "queued-1", Text: "queued turn"})
	checkWorkspaceSaved(t, path, func(p config.Preferences) {
		if p.FontSize != a.FontSize || len(p.Threads) != 2 {
			t.Fatalf("font=%d sessions=%d", p.FontSize, len(p.Threads))
		}
		for _, th := range p.Threads {
			switch th.ID {
			case "visible":
				if len(th.Messages) != 1 || len(th.Messages[0].Queue) != 1 || th.Messages[0].Queue[0].Text != "queued turn" {
					t.Fatal("queued draft was not checkpointed")
				}
			case "older":
				if !th.Pinned || len(th.Messages) != 100 || th.Messages[99].Text != original {
					t.Fatal("unrelated conversation was exported or its index was lost")
				}
			default:
				t.Fatalf("unexpected thread %q", th.ID)
			}
		}
	})
	last.Text = original
	// Opening an imported session must still preserve the original tool
	// details if its projected messages have not changed.
	pane := a.Panes[0]
	pane.ActiveTab = pane.threadTabIndex("older")
	a.focusPane(pane)
	if other.history != nil || len(other.Messages) != 100 {
		t.Fatal("deferred history not loaded")
	}
	a.SavePreferences()
	checkWorkspaceSaved(t, path, func(p config.Preferences) {
		for _, th := range p.Threads {
			if th.ID == "older" {
				if len(th.Messages) != 100 || len(th.Messages[1].Tools) != 1 || len(th.Messages[1].Tools[0].Detail) != 7500 {
					t.Fatal("partial save discarded the imported transcript baseline")
				}
			}
		}
	})
}

func TestWorkspaceCoalescesEditsAcrossSessionsAndBarriers(t *testing.T) {
	t.Setenv("MYCODE_HOME", t.TempDir())
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	a.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	x := &Thread{ID: "x", Provider: ProviderClaude, Workspace: WorkspaceQuick, Messages: []*Message{{ID: "x-1", Text: "x1", SentAt: time.Unix(1000, 0)}}}
	y := &Thread{ID: "y", Provider: ProviderClaude, Workspace: WorkspaceQuick, Messages: []*Message{{ID: "y-1", Text: "y1"}}}
	a.Threads = []*Thread{x, y}
	a.SavePreferences()
	path := a.PrefsPath
	a.Win = new(mygo.Window)
	started, release := make(chan struct{}), make(chan struct{})
	a.enqueuePersist(func() { close(started); <-release })
	<-started
	x.Messages[0].Text = "x2"
	a.saveThreads(x)
	y.Messages[0].Text = "y2"
	a.saveThreads(y)
	x.Messages[0].Text = "x3"
	a.saveThreads(x)
	a.SetFontSize(config.DefaultFontSize + 1)
	var atBarrier config.Preferences
	var barrierErr error
	a.saveThreadAfter(y, func(err error) {
		barrierErr = err
		if err == nil {
			atBarrier, barrierErr = storage.Load(path)
		}
	})
	x.Messages[0].Text = "x4"
	a.saveThreads(x)
	a.SetFontSize(config.DefaultFontSize + 2)
	close(release)
	a.persistWG.Wait()
	a.Win = nil
	if barrierErr != nil {
		t.Fatal(barrierErr)
	}
	check := func(p config.Preferences, rev int64, text string, font int) {
		t.Helper()
		if p.WorkspaceRevision != rev || p.FontSize != font || len(p.Threads) != 2 || len(p.Threads[0].Messages) != 1 || len(p.Threads[1].Messages) != 1 {
			t.Fatalf("unexpected checkpoint: revision=%d font=%d sessions=%d", p.WorkspaceRevision, p.FontSize, len(p.Threads))
		}
		if p.Threads[0].Messages[0].Text != text || p.Threads[1].Messages[0].Text != "y2" || p.Threads[0].LastActiveUnix != 1000 {
			t.Fatalf("revision %d: x=%q y=%q activity=%d", rev, p.Threads[0].Messages[0].Text, p.Threads[1].Messages[0].Text, p.Threads[0].LastActiveUnix)
		}
	}
	check(atBarrier, 3, "x3", config.DefaultFontSize+1)
	checkWorkspaceSaved(t, path, func(p config.Preferences) { check(p, 4, "x4", config.DefaultFontSize+2) })
	if len(a.workspaceWriter.pending) != 0 {
		t.Fatal("acknowledged versions still retained")
	}
}

func TestWorkspaceFailedBatchRetriesWithOriginalOffset(t *testing.T) {
	path := deferredTestProfile(t)
	p, err := storage.LoadStartup(path)
	if err != nil {
		t.Fatal(err)
	}
	w := newWorkspaceSaver(path, p.WorkspaceRevision)
	defer w.Close()
	var tail []config.SavedMessage
	for i := range p.Threads {
		if p.Threads[i].ID == "older" {
			tail = p.Threads[i].Messages
		}
		p.Threads[i].Messages = nil
	}
	if len(tail) != 8 {
		t.Fatal("expected deferred history")
	}
	tail[7].Text = "changed tail"
	b := w.stage(p.Threads, storage.Transcripts{"older": tail})
	broken := p
	broken.Threads = append(broken.Threads, p.Threads[0])
	if err := w.flush(broken, b); err == nil {
		t.Fatal("duplicate ID must roll back the transaction")
	}
	// The old prefix was loaded while the first transaction was pending.
	// A settings-only retry cannot turn a tail edit into a full replacement.
	for i := range p.Threads {
		p.Threads[i].History = nil
	}
	retry := w.stage(p.Threads, nil)
	if retry["older"] == nil || retry["older"] != b["older"] {
		t.Fatal("failed version not retained")
	}
	if err := w.flush(p, retry); err != nil {
		t.Fatal(err)
	}
	checkWorkspaceSaved(t, path, func(saved config.Preferences) {
		msgs := saved.Threads[1].Messages
		if len(msgs) != 100 || msgs[0].ID != "msg-1" || msgs[99].Text != "changed tail" {
			t.Fatal("lost deferred prefix or changed tail on retry")
		}
	})
}

func TestWorkspaceSettingsIgnoreObsoletePaths(t *testing.T) {
	t.Setenv("MYCODE_HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "preferences.json")
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	a.PrefsPath = path
	th := &Thread{ID: "x", Provider: ProviderClaude, Workspace: WorkspaceQuick, Messages: []*Message{{ID: "m", Text: "committed"}}}
	a.Threads = []*Thread{th}

	// An unrelated file at the old directory path must not block launch.
	dir := filepath.Join(filepath.Dir(path), "threads")
	if err := os.WriteFile(dir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ack := false
	a.saveThreadAfter(th, func(err error) { ack = err == nil })
	if !ack || len(a.workspaceWriter.pending) != 0 {
		t.Fatal("durable checkpoint should be acknowledged even with an unrelated file present")
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	th.Messages[0].Text = "uncheckpointed"
	a.SetFontSize(config.DefaultFontSize + 1)
	checkWorkspaceSaved(t, path, func(saved config.Preferences) {
		if saved.WorkspaceRevision != 2 || saved.FontSize != a.FontSize || len(saved.Threads) != 1 || len(saved.Threads[0].Messages) != 1 || saved.Threads[0].Messages[0].Text != "committed" {
			t.Fatal("settings save must preserve committed data")
		}
	})
}

func TestWorkspaceOlderAckCannotEraseClearOrResurrectDeletion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "preferences.json")
	w := newWorkspaceSaver(path, 0)
	defer w.Close()
	p := config.DefaultPreferences()
	p.Threads = []config.SavedThread{{ID: "x"}, {ID: "y"}}
	first := w.stage(p.Threads, storage.Transcripts{"x": {{ID: "m1", Text: "first"}}, "y": {{ID: "m2", Text: "second"}}})
	clearX := w.stage(p.Threads, storage.Transcripts{"x": nil})
	if err := w.flush(p, first); err != nil {
		t.Fatal(err)
	}
	pending := w.stage(p.Threads, nil)
	if len(pending) != 1 || pending["x"] != clearX["x"] {
		t.Fatal("older acknowledgement erased newer explicit clear")
	}
	if err := w.flush(p, pending); err != nil {
		t.Fatal(err)
	}
	checkWorkspaceSaved(t, path, func(saved config.Preferences) {
		if len(saved.Threads) != 2 || len(saved.Threads[0].Messages) != 0 || len(saved.Threads[1].Messages) != 1 {
			t.Fatal("clear and omission are not equivalent")
		}
	})
	w.stage(p.Threads, storage.Transcripts{"y": {{ID: "stale", Text: "pending"}}})
	p.Threads = p.Threads[:1]
	if err := w.flush(p, w.stage(p.Threads, nil)); err != nil {
		t.Fatal(err)
	}
	if len(w.pending) != 0 {
		t.Fatal("pending edit for removed session retained")
	}
	checkWorkspaceSaved(t, path, func(saved config.Preferences) {
		if len(saved.Threads) != 1 || saved.Threads[0].ID != "x" {
			t.Fatal("deleted session reappeared")
		}
	})
}

func TestWorkspaceFirstSettingsWriteAndCloseFlushes(t *testing.T) {
	t.Setenv("MYCODE_HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "preferences.json")
	p := config.DefaultPreferences()
	p.Threads = []config.SavedThread{{ID: "old", Provider: "codex", Workspace: "quick", Messages: []config.SavedMessage{
		{ID: "user-1", IsUser: true, Text: "legacy prompt", SentAt: time.Unix(1234, 0)},
		{ID: "reply-1", Text: "original"},
	}}}
	if err := storage.SaveSettings(path, p); err != nil {
		t.Fatal(err)
	}
	a := NewApp()
	a.DisableLiveTerminal()
	p, err := storage.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	a.ApplyPreferences(path, p)
	a.SetFontSize(config.DefaultFontSize + 1)
	checkWorkspaceSaved(t, path, func(saved config.Preferences) {
		if len(saved.Threads) != 1 || saved.Threads[0].LastActiveUnix != 1234 || len(saved.Threads[0].Messages) != 2 || saved.Threads[0].Messages[0].Text != "legacy prompt" {
			t.Fatal("initial settings save removed legacy data or activity time")
		}
	})
	th := a.threadByID("old")
	a.setDockBadgeFunc = func(string) {} // No native event loop in this test.
	a.Win = new(mygo.Window)
	th.Messages[1].Text = "queued"
	a.saveThreads(th)
	a.SetFontSize(config.DefaultFontSize + 2)
	// Simulate an in-flight reply whose final edit has no separate save.
	th.Messages[1].Text = "on close"
	a.Close()
	checkWorkspaceSaved(t, path, func(saved config.Preferences) {
		if saved.FontSize != config.DefaultFontSize+2 || len(saved.Threads) != 1 || len(saved.Threads[0].Messages) != 2 || saved.Threads[0].Messages[1].Text != "on close" {
			t.Fatal("close did not persist the last settings and latest transcript")
		}
	})
}

func TestWorkspaceBackgroundUnreadCheckpointsReply(t *testing.T) {
	t.Setenv("MYCODE_HOME", t.TempDir())
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	a.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	th := &Thread{ID: "background", Provider: ProviderCodex, Workspace: WorkspaceQuick, Messages: []*Message{{ID: "m", Text: "reply"}}}
	a.Threads = []*Thread{th}
	a.SavePreferences()
	th.Messages[0].Text = "updated reply"
	// Only resolved approvals are durable. The pending prompt is live state.
	th.Messages[0].Approvals = []*ApprovalCard{
		{ID: "done", State: ApprovalApproved, Headline: "completed"},
		{ID: "waiting", State: ApprovalPending, Headline: "synthetic"},
	}
	a.markThreadUnreadAuto(th, true, false)
	checkWorkspaceSaved(t, a.PrefsPath, func(saved config.Preferences) {
		if len(saved.Threads) != 1 || !saved.Threads[0].Unread || len(saved.Threads[0].Messages) != 1 {
			t.Fatal("background reply and unread state must be saved together")
		}
		msg := saved.Threads[0].Messages[0]
		if msg.Text != "updated reply" || len(msg.Approvals) != 1 || msg.Approvals[0].Decision != "approved" {
			t.Fatal("background checkpoint should include text and only the resolved approval")
		}
	})
}
