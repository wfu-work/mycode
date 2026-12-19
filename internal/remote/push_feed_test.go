package remote

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	mp "github.com/wfu/mycode/sdk/mobilepush"
	"mycode/internal/contract/task"
	"mycode/internal/core"
)

type pushFixture struct {
	core.WorkspaceBackend
	bus     *core.EventBus
	pending []core.Approval
	runs    []task.Run
}

func (p *pushFixture) Bus() *core.EventBus { return p.bus }
func (p *pushFixture) Snapshot() core.Snapshot {
	return core.Snapshot{EventSeq: p.bus.Seq(), Approvals: p.pending}
}
func (p *pushFixture) ExecutionTask(context.Context, string) (task.Task, error) {
	return task.Task{Runs: p.runs}, nil
}

func TestMobileBridgeFeed(t *testing.T) {
	auth, _ := NewAuthStore("")
	token := auth.MintEphemeralToken("plugin")
	p := &pushFixture{bus: core.NewEventBus(160), pending: []core.Approval{{ID: "ap", ThreadID: "t", Command: "PRIVATE"}}}
	srv := NewMobileBridgeServer(p, auth)
	get := func(url string, code int, out any) {
		t.Helper()
		r := httptest.NewRequest("GET", mp.Prefix+url, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		if w.Code != code || strings.Contains(w.Body.String(), "PRIVATE") {
			t.Fatalf("%s %d", url, w.Code)
		}
		if out != nil {
			if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}
	p.bus.Events().Finish(core.TurnReport{ThreadID: "t", RunID: "historical"})
	var first mp.Feed
	get("feed", 200, &first)
	if len(first.Runs) != 0 || first.Seq != 1 || len(*first.Pending) != 1 {
		t.Fatal("baseline")
	}
	for range 128 {
		p.bus.Events().Thread("message.delta", "t")
	}
	p.bus.Events().Finish(core.TurnReport{ThreadID: "t", RunID: "workflow", WorkflowNode: true})
	p.bus.Events().Finish(core.TurnReport{ThreadID: "t", RunID: "cancel", Outcome: "cancelled"})
	p.bus.Events().Finish(core.TurnReport{ThreadID: "t", RunID: "fail", Outcome: "failed", Snippet: "PRIVATE"})
	p.bus.Events().Finish(core.TurnReport{ThreadID: "t", RunID: "ok"})
	p.bus.Events().Finish(core.TurnReport{ThreadID: "t", RunID: "interrupt", Outcome: "interrupted"})
	p.bus.Events().Thread("thread.error", "t")
	poll := func(seq uint64) mp.Feed {
		var f mp.Feed
		get("feed?pending=1&stream_id="+first.Stream+"&since="+strconv.FormatUint(seq, 10), 200, &f)
		return f
	}
	batch := poll(first.Seq)
	if len(batch.Runs) != 0 || batch.Seq != 129 {
		t.Fatal("skipped cursor")
	}
	batch = poll(batch.Seq)
	if len(batch.Runs) != 3 || batch.Runs[0].Outcome != "failed" || batch.Runs[1].Object != "ok" || batch.Runs[2].Outcome != "interrupted" {
		t.Fatal("normalization")
	}
	p.runs = []task.Run{{ID: "legacy", AssistantID: "message", Status: task.Succeeded, FinishedAt: time.Now()}}
	p.bus.Events().Finish(core.TurnReport{ThreadID: "t"})
	if f := poll(batch.Seq); len(f.Runs) != 1 || f.Runs[0].Object != "legacy" {
		t.Fatal("legacy hook")
	}
	get("check?kind=thread.finished&thread_id=t&object_id=legacy", 200, nil)
	p.runs[0].Status = task.Cancelled
	get("check?kind=thread.finished&thread_id=t&object_id=legacy", 410, nil)
	get("check?kind=approval.requested&thread_id=t&object_id=ap", 200, nil)
	p.pending = nil
	get("check?kind=approval.requested&thread_id=t&object_id=ap", 410, nil)
	for range 161 {
		p.bus.Events().Thread("thread.updated", "t")
	}
	if f := poll(batch.Seq); f.Seq != p.bus.Seq() || f.Pending == nil || len(*f.Pending) != 0 || len(f.Runs) != 0 {
		t.Fatal("resync")
	}
	token = ""
	get("feed", http.StatusUnauthorized, nil)
}
