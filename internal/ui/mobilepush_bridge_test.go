package mycodeui

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	mp "github.com/wfu/mycode/sdk/mobilepush"
	"mycode/internal/agent"
	"mycode/internal/core"
	"mycode/internal/core/workflow"
	"mycode/internal/remote"
)

func TestPushBridgeMatchesDesktopExecutionAndGate(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	at := time.Now().UTC().Add(-5 * time.Minute)
	gate := &ApprovalCard{ID: "a", HookApprovalID: "hook", Headline: "PRIVATE", State: ApprovalPending, RequestedAt: at}
	msg := &Message{ID: "answer", Text: "PRIVATE", Approvals: []*ApprovalCard{gate}, execution: core.NewExecution("run", "codex", "model", "", ""), outcome: agent.TurnFailed, finishedAt: at}
	th := &Thread{ID: "t", Provider: ProviderCodex, Status: StatusReady, Messages: []*Message{{ID: "p", IsUser: true}, msg}}
	a.Threads = []*Thread{th}
	auth, err := remote.NewAuthStore("")
	if err != nil {
		t.Fatal(err)
	}
	token := auth.MintEphemeralToken("test")
	d := &desktopRemoteAdapter{app: a}
	h := remote.NewMobileBridgeServer(d, auth)
	get := func(path string, status int, v any) {
		t.Helper()
		req := httptest.NewRequest("GET", mp.Prefix+path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rw := httptest.NewRecorder()
		h.ServeHTTP(rw, req)
		if rw.Code != status || strings.Contains(rw.Body.String(), "PRIVATE") {
			t.Fatalf("unexpected %s status=%d", path, rw.Code)
		}
		if v != nil {
			if err := json.Unmarshal(rw.Body.Bytes(), v); err != nil {
				t.Fatal(err)
			}
		}
	}
	var f mp.Feed
	get("feed", 200, &f)
	if f.Pending == nil || len(*f.Pending) != 1 || (*f.Pending)[0].Object != "hook" || !(*f.Pending)[0].At.Equal(at) {
		t.Fatal("approval projection")
	}
	var ref mp.Reference
	get("check?kind=thread.finished&thread_id=t&object_id="+executionID(th, msg), 200, &ref)
	if ref.Outcome != "failed" || ref.Message != "answer" || ref.Object != "run" {
		t.Fatalf("run projection %+v", ref)
	}
	card := &QuestionCardState{ID: "q", ReplyAsMessage: true, requestedAt: at}
	msg.LiveQuestions = []*QuestionCardState{card}
	get("check?kind=question.updated&thread_id=t&object_id=answer-q", 200, &ref)
	if ref.Kind != mp.Question || ref.Message != "answer" || !ref.At.Equal(at) {
		t.Fatal("question identity")
	}
	card.Submitted = true
	get("check?kind=question.updated&thread_id=t&object_id=answer-q", 410, nil)
	gate.State = ApprovalDenied
	get("check?kind=approval.requested&thread_id=t&object_id=hook", 410, nil)
}

func TestPushBridgeProjectsOnlyWorkflowResult(t *testing.T) {
	runner := make(scriptedTaskRunner, 1)
	host := taskTestWorkspace(t, "desktop", runner)
	auth, err := remote.NewAuthStore("")
	if err != nil {
		t.Fatal(err)
	}
	token := auth.MintEphemeralToken("test")
	h := remote.NewMobileBridgeServer(host, auth)
	get := func(path string, out any) {
		t.Helper()
		req := httptest.NewRequest("GET", mp.Prefix+path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 200 || strings.Contains(rec.Body.String(), "PRIVATE") {
			t.Fatalf("invalid bridge response for %s, status=%d", path, rec.Code)
		}
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
	var start, result mp.Feed
	get("feed", &start)
	wf, err := host.(core.WorkflowBackend).Workflows().Start(t.Context(), workflow.Spec{
		Title: "PRIVATE", Nodes: []workflow.Node{{ID: "a", Provider: taskTestProvider, Prompt: "PRIVATE"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	runner.next(t, "PRIVATE").emit(agent.Event{Kind: agent.EventDone})
	done := awaitWorkflowState(t, host, wf.ID, workflowFinished)
	get(fmt.Sprintf("feed?stream_id=%s&since=%d", url.QueryEscape(start.Stream), start.Seq), &result)
	if len(result.Runs) != 1 {
		t.Fatalf("want one final result and no node notifications, got %d", len(result.Runs))
	}
	ref := result.Runs[0]
	if ref.Kind != mp.Workflow || ref.WorkflowID != wf.ID || ref.Object != done.FinishedAt.UTC().Format(mp.WorkflowTime) || ref.Outcome != "succeeded" {
		t.Fatalf("invalid workflow reference: %+v", ref)
	}
	var checked mp.Reference
	get("check?kind=workflow.finished&workflow_id="+url.QueryEscape(wf.ID)+"&object_id="+url.QueryEscape(ref.Object), &checked)
	if checked != ref {
		t.Fatalf("inconsistent projection: %+v vs %+v", ref, checked)
	}
}
