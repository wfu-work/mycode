package mycodeui

import (
	"path/filepath"
	"strings"
	"testing"

	"mycode/internal/config"
	"mycode/internal/remote"
	"mycode/internal/storage"

	"github.com/egoist/mygo"
)

func newDeepTestApp(t *testing.T) (*App, *Thread) {
	t.Helper()
	t.Setenv("MYCODE_HOME", t.TempDir())
	a := NewApp()
	a.DisableLiveTerminal()
	a.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	th := &Thread{ID: "chat", Provider: ProviderClaude, Workspace: WorkspaceQuick, Messages: longTranscript(512)}
	a.Threads = []*Thread{th}
	a.ActiveThreadID = th.ID
	return a, th
}

func TestWorkspaceDeepCloseFindsUnannouncedChanges(t *testing.T) {
	a, th := newDeepTestApp(t)
	th.Messages[3].Tools = &ToolCallGroup{Items: []*ToolCallItem{{ID: "cmd", Kind: "command", Detail: "old", Images: []string{"old.png"}}}}
	th.Messages[7].CI = []config.SavedCI{{Branch: "main", Head: "one"}}
	th.Messages[11].Approvals = []*ApprovalCard{{ID: "a", Headline: "test", State: ApprovalApproved}}
	a.SavePreferences()
	// No notification or dirty flag for any of these changes.
	th.Messages[1].Text = "changed"
	th.Messages[3].Tools.Items[0].Images[0] = "new.png"
	th.Messages[3].Tools.Items[0].Detail = "new"
	th.Messages[7].CI[0].Result = "passed"
	th.Messages[11].Approvals[0].State = ApprovalDenied
	th.Queue = []QueuedMessage{{ID: "pending", Text: "last draft"}}
	th.Messages[511].Text = "last edit"
	a.Close()
	checkWorkspaceSaved(t, a.PrefsPath, func(p config.Preferences) {
		rows := p.Threads[0].Messages
		if len(rows) != 512 || rows[1].Text != "changed" || rows[3].Tools[0].Images[0] != "new.png" || rows[3].Tools[0].Detail != "new" || rows[7].CI[0].Result != "passed" || rows[11].Approvals[0].Decision != "denied" || rows[511].Text != "last edit" || len(rows[511].Queue) != 1 || rows[511].Queue[0].Text != "last draft" {
			t.Fatal("close missed nested edits or the final queue")
		}
	})
}

func TestWorkspaceDeepCloseReorderAndTruncate(t *testing.T) {
	for _, op := range []string{"reorder", "truncate", "insert"} {
		t.Run(op, func(t *testing.T) {
			a, th := newDeepTestApp(t)
			a.SavePreferences()
			th.Messages[1].Text = "first edit"
			switch op {
			case "reorder":
				th.Messages[4], th.Messages[289] = th.Messages[289], th.Messages[4]
			case "truncate":
				th.Messages = th.Messages[:199]
			case "insert":
				th.Messages = append([]*Message{{ID: "inserted", Text: "first"}}, th.Messages...)
			}
			a.Close()
			checkWorkspaceSaved(t, a.PrefsPath, func(p config.Preferences) {
				rows := p.Threads[0].Messages
				if len(rows) != len(th.Messages) {
					t.Fatal("wrong length")
				}
				for i, row := range rows {
					if row.ID != th.Messages[i].ID || row.Text != th.Messages[i].Text {
						t.Fatalf("row %d lost", i)
					}
				}
			})
		})
	}
}

func TestWorkspaceDeepBackgroundReplayBeforeLaterHistory(t *testing.T) {
	a, th := newDeepTestApp(t)
	defer a.Close()
	th.runningMessage = th.Messages[1]
	th.Messages[2].ID = "msg-u-replay"
	th.Messages[3].ID = "msg-a-replay"
	a.SavePreferences()
	a.applyBackgroundSteer(th, &backgroundRun{}, remote.DesktopSteer{ID: "replay", Text: "steer"})
	checkWorkspaceSaved(t, a.PrefsPath, func(p config.Preferences) {
		rows := p.Threads[0].Messages
		if len(rows) != 512 || rows[3].ID != "msg-a-replay" || rows[3].Text != "" || rows[4].Text != th.Messages[4].Text {
			t.Fatal("replayed reply or independent history lost")
		}
	})
}

func TestWorkspaceDeepMergeAndBarrier(t *testing.T) {
	a, th := newDeepTestApp(t)
	defer a.Close()
	a.SavePreferences()
	a.Win = new(mygo.Window)
	started, release := make(chan struct{}), make(chan struct{})
	a.enqueuePersist(func() { close(started); <-release })
	<-started
	th.Messages[1].Text = "old edit"
	a.saveReply(th, th.Messages[1])
	th.Messages[21].Text = "second edit"
	a.saveReply(th, th.Messages[21])
	th.Messages[1].Text = "new edit"
	a.saveReply(th, th.Messages[1])
	th.Messages = append(th.Messages, &Message{ID: "question", IsUser: true}, &Message{ID: "response", Text: "answer"})
	a.enqueueMessage(th, QueuedMessage{ID: "draft", Text: "next"})
	a.SaveSettings()
	pending := a.workspaceWriter.pending[th.ID]
	points, tail := len(pending.patches), len(pending.messages)
	var atBarrier config.Preferences
	var barrierErr error
	a.saveThreadAfter(th, func(err error) {
		barrierErr = err
		if err == nil {
			atBarrier, barrierErr = storage.Load(a.PrefsPath)
		}
	})
	th.Messages[1].Text = "post barrier"
	a.saveReply(th, th.Messages[1])
	close(release)
	a.persistWG.Wait()
	a.Win = nil
	if points != 2 || tail != 3 {
		t.Fatalf("projected %d points and %d tail rows", points, tail)
	}
	if barrierErr != nil || atBarrier.Threads[0].Messages[1].Text != "new edit" {
		t.Fatalf("barrier did not see its own snapshot: %v", barrierErr)
	}
	checkWorkspaceSaved(t, a.PrefsPath, func(p config.Preferences) {
		rows := p.Threads[0].Messages
		if len(rows) != 514 || rows[1].Text != "post barrier" || rows[21].Text != "second edit" || rows[511].ID != "history-511" || len(rows[513].Queue) != 1 || rows[513].Queue[0].ID != "draft" {
			t.Fatal("coalescing lost a point, tail or queued message")
		}
	})
}

func TestWorkspaceDeepLongToolAndRetry(t *testing.T) {
	a, th := newDeepTestApp(t)
	rows := buildSavedMessages(th)
	original := strings.Repeat("历史输出", 4000)
	rows[1].Tools = []config.SavedToolItem{{ID: "tool-1", Kind: "command", Detail: original}}
	rows[333].Tools = []config.SavedToolItem{{ID: "tool-2", Kind: "command", Detail: original}}
	p := config.DefaultPreferences()
	p.Threads = []config.SavedThread{{ID: th.ID, Workspace: "quick", Provider: "claude", Messages: rows}}
	if err := storage.SaveSettings(a.PrefsPath, p); err != nil {
		t.Fatal(err)
	}
	p, err := storage.Load(a.PrefsPath)
	if err != nil {
		t.Fatal(err)
	}
	a.ApplyPreferences(a.PrefsPath, p)
	th = a.threadByID("chat")
	th.Messages[1].Text = "updated legacy reply"
	a.saveReply(th, th.Messages[1])
	// Force a rollback after the first successful edit, then retry with settings only.
	th.Messages[3].Text = "retry"
	a.Threads = append(a.Threads, &Thread{ID: "duplicate"}, &Thread{ID: "duplicate"})
	a.saveReply(th, th.Messages[3])
	if a.workspaceWriter.pending[th.ID] == nil {
		t.Fatal("missing pending version")
	}
	a.Threads = a.Threads[:1]
	a.SaveSettings()
	check := func(p config.Preferences) {
		got := p.Threads[0].Messages
		if len(got) != 512 || got[1].Text != "updated legacy reply" || got[3].Text != "retry" || got[1].Tools[0].Detail != original || got[333].Tools[0].Detail != original {
			t.Fatal("tool output or pending edit lost")
		}
	}
	checkWorkspaceSaved(t, a.PrefsPath, check)
	a.Close()
	checkWorkspaceSaved(t, a.PrefsPath, check)
}
