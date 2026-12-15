package mycodeui

import (
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/core"
)

func TestBackgroundReplayPreservesLaterMessages(t *testing.T) {
	for _, persisted := range []bool{false, true} {
		t.Run(map[bool]string{false: "new steer", true: "existing steer"}[persisted], func(t *testing.T) {
			a := NewApp()
			a.DisableLiveTerminal()
			a.EnableBackgroundRuns(&streamingBackgroundFixture{})
			defer a.Close()
			first := &Message{ID: "first", Text: "partial", backgroundRun: &config.SavedAgentRun{ID: "old"}, execution: core.NewExecution("original", "pi", "old-model", "", "")}
			th := &Thread{ID: "t", Provider: ProviderCodex, Messages: []*Message{first}}
			if persisted {
				th.Messages = append(th.Messages, &Message{ID: "msg-u-sample-steer", IsUser: true, Text: "Sample follow-up", SentAt: time.Unix(100, 0)}, &Message{ID: "msg-a-sample-steer", Text: "partial follow-up"})
			}
			later := &Message{ID: "later", IsUser: true, Text: "unrelated"}
			final := &Message{ID: "final", Text: "keep this", Approvals: []*ApprovalCard{{HookApprovalID: "other", State: ApprovalPending}}}
			th.Messages = append(th.Messages, later, final)
			a.Threads = []*Thread{th}
			run := a.attachBackgroundRun(th, first)
			close(run.ready)
			a.watchBackgroundRun(th, first, run, turnDiffBaseline{}, true, nil)
			if len(th.Messages) != 5 || th.Messages[3] != later || th.Messages[4] != final || th.Messages[2].Text != "Follow-up output" || first.Text != "Background output" || first.execution.ID != "original" {
				t.Fatalf("replay lost or duplicated messages: %+v", th.Messages)
			}
			if persisted && !th.Messages[1].SentAt.Equal(time.Unix(100, 0)) {
				t.Fatalf("steer timestamp replaced: %v", th.Messages[1].SentAt)
			}
			if got := backgroundReplies(th, first); len(got) != 3 || got[2] != th.runningMessage {
				t.Fatalf("unrelated replies in journal: %+v", got)
			}
			a.finishBackgroundRun(th, first, run, turnDiffBaseline{}, agent.Event{Kind: agent.EventDone})
			saved := buildSavedMessages(th)
			if len(saved) != 5 || saved[0].BackgroundRun != nil || saved[4].Text != "keep this" || final.Approvals[0].State != ApprovalPending {
				t.Fatalf("completed journal changed the later turn: %+v", saved)
			}
		})
	}
}
