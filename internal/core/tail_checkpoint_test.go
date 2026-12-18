package core

import (
	"fmt"
	"testing"

	"mycode/internal/config"
	"mycode/internal/storage"
)

func TestHeadlessTailCheckpoint(t *testing.T) {
	for _, cold := range []bool{false, true} {
		t.Run(fmt.Sprintf("deferred=%t", cold), func(t *testing.T) {
			path := t.TempDir() + "/preferences.json"
			p := config.DefaultPreferences()
			th := config.SavedThread{ID: "one", Provider: "codex", Workspace: "quick"}
			for i := 0; i < 256; i++ {
				th.Messages = append(th.Messages, config.SavedMessage{ID: fmt.Sprintf("msg-%d", i), Text: "original", IsUser: i%2 == 0})
			}
			th.Messages[255].Queue = []config.SavedQueuedPrompt{{ID: "queued", Text: "later"}}
			p.Threads = []config.SavedThread{th}
			if !cold {
				p.ChatLayout = &config.SavedPane{Tabs: []config.SavedTab{{ThreadID: th.ID}}}
			}
			if err := storage.SaveSettings(path, p); err != nil {
				t.Fatal(err)
			}
			e, err := NewEngine(Options{PrefsPath: path, Runner: &capturingRunner{}, DisableHookServer: true})
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			e.mu.Lock()
			defer e.mu.Unlock()
			live := e.findThreadLocked(th.ID)
			if (live.History != nil) != cold {
				t.Fatal("unexpected startup projection")
			}
			live.Messages[len(live.Messages)-1].Text = "completed"
			live.Messages = append(live.Messages, Message{ID: "u", Role: "user", Text: "question"}, Message{ID: "a", Role: "assistant", Text: "answer"})
			e.stageThreadLocked(live)
			if len(e.pendingTranscripts[th.ID]) != 3 {
				t.Fatal("expected previous queue owner and appended pair")
			}
			if err := e.persistLocked(); err != nil {
				t.Fatal(err)
			}
			live.queue[0].message.Text = "edited"
			e.stageThreadLocked(live)
			if len(e.pendingTranscripts[th.ID]) != 1 {
				t.Fatal("queue re-exported unrelated history")
			}
			if err := e.persistLocked(); err != nil {
				t.Fatal(err)
			}
			saved, err := storage.Load(path)
			if err != nil {
				t.Fatal(err)
			}
			rows := saved.Threads[0].Messages
			if len(rows) != 258 || rows[0].ID != "msg-0" || rows[255].Text != "completed" || len(rows[255].Queue) != 0 || len(rows[257].Queue) != 1 || rows[257].Queue[0].Text != "edited" {
				t.Fatal("headless tail or queue did not round-trip")
			}
		})
	}
}
