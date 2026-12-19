package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"mycode/internal/agent"
)

type approvalRunner struct {
	starts atomic.Int32
	ready  chan struct{}
}

func (r *approvalRunner) Start(ctx context.Context, _ agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
	r.starts.Add(1)
	done := make(chan struct{})
	approved := make(chan struct{}, 1)
	go func() {
		defer close(done)
		emit(agent.Event{Kind: agent.EventText, Text: "before approval"})
		emit(agent.Event{Kind: agent.EventApproval, ApprovalID: "synthetic-approval"})
		close(r.ready)
		select {
		case <-approved:
			emit(agent.Event{Kind: agent.EventText, Text: " after approval"})
			emit(agent.Event{Kind: agent.EventDone})
		case <-ctx.Done():
		}
	}()
	return agent.NewInteractiveRunHandle(nil, done, func(id string, decision agent.ApprovalDecision) bool {
		if id != "synthetic-approval" || decision != agent.ApprovalAllowOnce {
			return false
		}
		approved <- struct{}{}
		return true
	}), nil
}

func TestDesktopRunReplaysAfterDisconnect(t *testing.T) {
	runner := &approvalRunner{ready: make(chan struct{})}
	root := filepath.Join(t.TempDir(), "runs")
	server := newDesktopRuns(root, runner)
	t.Cleanup(server.close)
	id := "ea776a033ce449a697b6a54eca2a10bf"
	path := "/runs/" + id
	request := func(ctx context.Context, method, path string, body any) *httptest.ResponseRecorder {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		server.ServeHTTP(w, httptest.NewRequestWithContext(ctx, method, path, bytes.NewReader(data)))
		return w
	}
	req := agent.RunRequest{Provider: agent.ProviderCodex, ThreadID: "synthetic-thread", Prompt: "synthetic prompt"}
	ctx, disconnect := context.WithCancel(t.Context())
	if got := request(ctx, http.MethodPut, path, req); got.Code != http.StatusAccepted {
		t.Fatalf("start: %d %s", got.Code, got.Body)
	}
	disconnect()
	select {
	case <-runner.ready:
	case <-time.After(3 * time.Second):
		t.Fatal("run did not reach its approval")
	}
	if got := request(t.Context(), http.MethodPut, path, req); got.Code != http.StatusAccepted {
		t.Fatalf("repeat start: %d %s", got.Code, got.Body)
	}
	if got := request(t.Context(), http.MethodPost, path+"/action", DesktopAction{
		ApprovalID: "synthetic-approval",
		Decision:   agent.ApprovalAllowOnce,
	}); got.Code != http.StatusNoContent {
		t.Fatalf("approval: %d %s", got.Code, got.Body)
	}
	readCtx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	response := request(readCtx, http.MethodGet, path+"/events", nil)
	var events []DesktopEvent
	dec := json.NewDecoder(response.Body)
	for dec.More() {
		var event DesktopEvent
		if err := dec.Decode(&event); err != nil {
			t.Fatal(err)
		}
		events = append(events, event)
	}
	if len(events) != 5 ||
		events[0].Agent.Text != "before approval" ||
		events[1].Agent.Kind != agent.EventApproval ||
		events[2].ApprovalID != "synthetic-approval" ||
		events[3].Agent.Text != " after approval" ||
		events[4].Agent.Kind != agent.EventDone {
		t.Fatalf("unexpected replay: %+v", events)
	}
	if runner.starts.Load() != 1 {
		t.Fatalf("underlying runner started %d times", runner.starts.Load())
	}
}

type desktopQuestion struct {
	replied chan struct{}
}

func (q *desktopQuestion) Pending() bool { return true }
func (q *desktopQuestion) Reply(answers []agent.QuestionAnswer) bool {
	if len(answers) != 1 || answers[0].Other != "synthetic secret" {
		return false
	}
	close(q.replied)
	return true
}

type questionRunner struct{}

func (questionRunner) Start(ctx context.Context, _ agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
	q := &desktopQuestion{replied: make(chan struct{})}
	done := make(chan struct{})
	go func() {
		defer close(done)
		emit(agent.Event{
			Kind: agent.EventQuestions, QuestionID: "synthetic-question",
			Questions:       []agent.QuestionItem{{Prompt: "Synthetic password", IsSecret: true}},
			QuestionRequest: q,
		})
		select {
		case <-q.replied:
			emit(agent.Event{Kind: agent.EventDone})
		case <-ctx.Done():
		}
	}()
	return agent.NewRunHandle(nil, done), nil
}

func TestDesktopRunRestoresQuestionWithoutRecordingAnswer(t *testing.T) {
	server := newDesktopRuns(t.TempDir(), questionRunner{})
	t.Cleanup(server.close)
	path := "/runs/" + NewDesktopRunID()
	req := httptest.NewRequest(http.MethodPut, path, bytes.NewBufferString(`{"ThreadID":"synthetic-thread","Prompt":"synthetic task"}`))
	res := httptest.NewRecorder()
	server.ServeHTTP(res, req)
	if res.Code != http.StatusAccepted {
		t.Fatalf("start: %d %s", res.Code, res.Body)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	file := httptest.NewRecorder()
	// A first reader disconnects as soon as the question becomes visible.
	readCtx, stopRead := context.WithCancel(ctx)
	first := &notifyingResponse{ResponseRecorder: file, onWrite: stopRead}
	server.ServeHTTP(first, httptest.NewRequestWithContext(readCtx, http.MethodGet, path+"/events", nil))
	var event DesktopEvent
	if err := json.NewDecoder(file.Body).Decode(&event); err != nil || !event.StructuredQuestion || event.RequestedAt.IsZero() {
		t.Fatalf("question frame: %+v, %v", event, err)
	}
	payload := `{"question_id":"synthetic-question","answers":[{"other":"synthetic secret"}]}`
	res = httptest.NewRecorder()
	server.ServeHTTP(res, httptest.NewRequestWithContext(ctx, http.MethodPost, path+"/action", bytes.NewBufferString(payload)))
	if res.Code != http.StatusNoContent {
		t.Fatalf("answer: %d %s", res.Code, res.Body)
	}
	res = httptest.NewRecorder()
	server.ServeHTTP(res, httptest.NewRequestWithContext(ctx, http.MethodGet, path+"/events?after=1", nil))
	replay := httptest.NewRecorder()
	server.ServeHTTP(replay, httptest.NewRequestWithContext(ctx, http.MethodGet, path+"/events", nil))
	var restored DesktopEvent
	if err := json.NewDecoder(replay.Body).Decode(&restored); err != nil || !restored.RequestedAt.Equal(event.RequestedAt) {
		t.Fatal("journal replay reset the original question deadline", err)
	}
	if bytes.Contains(res.Body.Bytes(), []byte("synthetic secret")) {
		t.Fatal("secret was written to the replay journal")
	}
	if err := json.NewDecoder(res.Body).Decode(&event); err != nil || !event.QuestionReply {
		t.Fatalf("resolved question frame: %+v, %v", event, err)
	}
}

type notifyingResponse struct {
	*httptest.ResponseRecorder
	onWrite func()
}

func (w *notifyingResponse) Write(data []byte) (int, error) {
	n, err := w.ResponseRecorder.Write(data)
	w.onWrite()
	return n, err
}

type withdrawnQuestion struct{}

func (withdrawnQuestion) Pending() bool                     { return false }
func (withdrawnQuestion) Reply([]agent.QuestionAnswer) bool { return false }

type withdrawingRunner struct{}

func (withdrawingRunner) Start(_ context.Context, _ agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
	emit(agent.Event{Kind: agent.EventQuestions, QuestionID: "mock-id", Questions: []agent.QuestionItem{{Prompt: "Mock choice?", IsSecret: true, TextInput: &agent.QuestionTextInput{Prefill: "mock-secret"}}}, QuestionRequest: withdrawnQuestion{}})
	emit(agent.Event{Kind: agent.EventQuestions})
	done := make(chan struct{})
	close(done)
	return agent.NewRunHandle(nil, done), nil
}

func TestDesktopRunWithdrawsCancelledQuestion(t *testing.T) {
	server := newDesktopRuns(t.TempDir(), withdrawingRunner{})
	t.Cleanup(server.close)
	path := "/runs/" + NewDesktopRunID()
	server.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPut, path, bytes.NewBufferString(`{"ThreadID":"mock-thread","Prompt":"mock task"}`)))
	res := httptest.NewRecorder()
	server.ServeHTTP(res, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path+"/events", nil))
	if bytes.Contains(res.Body.Bytes(), []byte("mock-secret")) {
		t.Error("secret prefill stored in replay")
	}
	dec := json.NewDecoder(res.Body)
	for dec.More() {
		var ev DesktopEvent
		if err := dec.Decode(&ev); err != nil {
			t.Fatal(err)
		}
		if ev.QuestionID == "mock-id" && !ev.QuestionReply {
			return
		}
	}
	t.Fatal("missing withdrawal ID in background replay")
}
