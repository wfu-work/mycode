package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/contract/task"
	"mycode/internal/core"
	"mycode/internal/core/workflow"
)

const workflowPath = "/api/v1/workflows"
const workflowInput = `{"title":"Review","nodes":[{"id":"check","provider":"codex","prompt":"private draft"}]}`

func workflowServer(t *testing.T, runner agent.Runner) (*Server, *core.Engine, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv(config.EnvHome, home)
	t.Setenv("MYCODE_ACCESS", "")
	engine, err := core.NewEngine(core.Options{
		PrefsPath: filepath.Join(home, "preferences.json"), Runner: runner,
		Registry: agent.NewCoreRegistry(), DisableHookServer: true, DisableRegistryWatch: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { engine.Close() })
	auth, err := NewAuthStore("")
	if err != nil {
		t.Fatal(err)
	}
	return NewServer(engine, auth), engine, auth.MintEphemeralToken("workflow-test")
}

func workflowCall(server *Server, token, method, suffix, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, workflowPath+suffix, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, r)
	return rec
}

func TestWorkflowRoutesRequireAuthAndSupport(t *testing.T) {
	auth, err := NewAuthStore("")
	if err != nil {
		t.Fatal(err)
	}
	token := auth.MintEphemeralToken("test")
	server := NewServer(newCLIStubBackend(), auth)
	for _, tc := range []struct{ method, suffix string }{
		{"GET", ""}, {"POST", ""}, {"GET", "/run"}, {"POST", "/run/cancel"}, {"POST", "/run/pause"}, {"POST", "/run/resume"},
	} {
		checkErrorCode(t, workflowCall(server, "", tc.method, tc.suffix+"?token="+token, ""), 401, "unauthorized")
		checkErrorCode(t, workflowCall(server, token, tc.method, tc.suffix, ""), 501, "unsupported")
	}
}

func TestWorkflowStrictRequests(t *testing.T) {
	server, engine, token := workflowServer(t, stubRunner{})
	for _, body := range []string{
		"", "null", "[]", workflowInput + " {}", workflowInput + " bad",
		strings.Replace(workflowInput, "prompt", "promt", 1),
		strings.Replace(workflowInput, "private draft", "\xff", 1),
		strings.Replace(workflowInput, `"title"`, `"token_budegt":1,"title"`, 1),
		strings.Replace(workflowInput, `"title"`, `"token_budget":1,"token_budget":0,"title"`, 1),
	} {
		res := workflowCall(server, token, "POST", "", body)
		checkErrorCode(t, res, 400, "invalid_request")
		if strings.Contains(res.Body.String(), "private draft") {
			t.Fatalf("request reflected in %s", res.Body)
		}
	}
	checkErrorCode(t, workflowCall(server, token, "POST", "", workflowInput+strings.Repeat(" ", maxWorkflowBytes)), 413, "payload_too_large")
	cyclic := strings.Replace(workflowInput, `"id":"check"`, `"id":"check","depends_on":["check"]`, 1)
	checkErrorCode(t, workflowCall(server, token, "POST", "", cyclic), 400, "workflow_invalid")
	checkErrorCode(t, workflowCall(server, token, "GET", "/unknown", ""), 404, "workflow_not_found")
	checkErrorCode(t, workflowCall(server, token, "POST", "/unknown/cancel", "{}"), 404, "workflow_not_found")
	checkErrorCode(t, workflowCall(server, token, "POST", "/unknown/cancel", workflowInput), 400, "invalid_request")
	if len(engine.Workflows().List()) != 0 {
		t.Fatal("invalid input admitted a workflow")
	}
	rec := httptest.NewRecorder()
	writeWorkflowError(rec, errors.New("private path diagnostic"))
	checkErrorCode(t, rec, 500, "internal_error")
	if strings.Contains(rec.Body.String(), "private") || strings.Contains(rec.Body.String(), "diagnostic") {
		t.Fatal("internal details leaked")
	}
}

type workflowRequest struct {
	ctx     context.Context
	request agent.RunRequest
	emit    func(agent.Event)
}

type workflowRunner chan workflowRequest

func (r workflowRunner) Start(ctx context.Context, req agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
	done := make(chan struct{})
	context.AfterFunc(ctx, func() { close(done) })
	r <- workflowRequest{ctx, req, emit}
	return agent.NewRunHandle(nil, done), nil
}

func (r workflowRunner) next(t *testing.T) workflowRequest {
	t.Helper()
	select {
	case req := <-r:
		return req
	case <-time.After(4 * time.Second):
		t.Fatal("host failed to start node")
	}
	return workflowRequest{}
}

func waitWorkflow(t *testing.T, engine *core.Engine, id string, want task.Status) {
	t.Helper()
	_, _, events, unsubscribe := engine.Bus().Subscribe(0)
	defer unsubscribe()
	timeout := time.After(4 * time.Second)
	for {
		snap, err := engine.Workflows().Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if snap.Status == want {
			return
		}
		select {
		case <-events:
		case <-timeout:
			t.Fatalf("expected workflow %s, got %+v", want, snap)
		}
	}
}

func TestWorkflowHTTPHandoff(t *testing.T) {
	runner := make(workflowRunner, 3)
	server, engine, token := workflowServer(t, runner)
	body := strings.Replace(workflowInput, "}]}", `},{"id":"report","provider":"claude","depends_on":["check"],"include_context":true,"prompt":"review findings"}]}`, 1)
	started := workflowCall(server, token, "POST", "", body)
	var run workflow.Snapshot
	if started.Code != 202 || json.Unmarshal(started.Body.Bytes(), &run) != nil || run.ID == "" {
		t.Fatalf("start: %d %s", started.Code, started.Body)
	}
	first := runner.next(t)
	if first.request.Prompt != "private draft" {
		t.Fatalf("unexpected prompt %q", first.request.Prompt)
	}
	first.emit(agent.Event{Kind: agent.EventText, Text: "private output"})
	first.emit(agent.Event{Kind: agent.EventUsage, Usage: &agent.UsageStats{TotalTokens: 17, CostUSD: 0.05}})
	first.emit(agent.Event{Kind: agent.EventDone})
	next := runner.next(t)
	if !strings.Contains(next.request.Prompt, "private output") || strings.Contains(next.request.Prompt, "private draft") || next.request.ThreadID == first.request.ThreadID {
		t.Fatalf("unexpected handoff: %q", next.request.Prompt)
	}
	next.emit(agent.Event{Kind: agent.EventDone})
	waitWorkflow(t, engine, run.ID, task.Succeeded)
	detail := workflowCall(server, token, "GET", "/"+run.ID, "")
	if detail.Code != 200 || json.Unmarshal(detail.Body.Bytes(), &run) != nil || run.Status != task.Succeeded || run.Usage.TotalTokens != 17 || run.Usage.CostUSD != 0.05 || len(run.Nodes) != 2 || run.Nodes[1].RunID == "" {
		t.Fatalf("unexpected final snapshot: %d %s", detail.Code, detail.Body)
	}
	for _, rec := range []*httptest.ResponseRecorder{started, detail, workflowCall(server, token, "GET", "", "")} {
		for _, secret := range []string{"private draft", "private output", "review findings", os.Getenv(config.EnvHome)} {
			if strings.Contains(rec.Body.String(), secret) {
				t.Fatalf("workflow data leak: %s", rec.Body)
			}
		}
	}
}

func TestWorkflowCLIHostExecutionAndCancellation(t *testing.T) {
	runner := make(workflowRunner, 2)
	server, engine, token := workflowServer(t, runner)
	ts := httptest.NewServer(server)
	defer ts.Close()
	t.Setenv("MYCODE_SERVER_URL", ts.URL)
	t.Setenv("MYCODE_TOKEN", token)
	runCLI := func(args ...string) (string, error) {
		t.Helper()
		var out, diag bytes.Buffer
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		err := runWorkflowCLIWithIO(ctx, args, strings.NewReader(workflowInput), &out, &diag)
		return out.String(), err
	}
	list, err := runCLI("list", "--json")
	if err != nil || strings.TrimSpace(list) != "[]" {
		t.Fatalf("empty list: %s %v", list, err)
	}
	spec := filepath.Join(t.TempDir(), "plan.json")
	if err := os.WriteFile(spec, []byte(workflowInput), 0600); err != nil {
		t.Fatal(err)
	}
	started, err := runCLI("start", "--json", spec)
	var run workflow.Snapshot
	if err != nil || json.Unmarshal([]byte(started), &run) != nil || run.ID == "" {
		t.Fatalf("start: %s %v", started, err)
	}
	req := runner.next(t)
	checkErrorCode(t, workflowCall(server, token, "POST", "", workflowInput), 409, "workflow_busy")
	t.Setenv("MYCODE_ACCESS", "readonly")
	for _, args := range [][]string{{"start", "-"}, {"cancel", run.ID}, {"pause", run.ID}, {"resume", run.ID}} {
		if _, err := runCLI(args...); err == nil || !strings.Contains(err.Error(), "readonly") {
			t.Fatalf("readonly %v: %v", args, err)
		}
	}
	for _, args := range [][]string{{"list"}, {"list", "--json"}, {"show", run.ID}, {"show", "--json", run.ID}} {
		out, err := runCLI(args...)
		if err != nil || !strings.Contains(out, run.ID) || strings.Contains(out, "private draft") {
			t.Fatalf("%v: %s %v", args, out, err)
		}
	}
	if req.ctx.Err() != nil {
		t.Fatal("host cancelled on CLI exit")
	}
	t.Setenv("MYCODE_ACCESS", "workspace")
	for _, args := range [][]string{{"pause", run.ID}, {"list"}, {"show", run.ID}} {
		if out, err := runCLI(args...); err != nil || !strings.Contains(out, "paused") {
			t.Fatalf("%v: %s %v", args, out, err)
		}
	}
	out, err := runCLI("cancel", "--json", run.ID)
	if err != nil || !strings.Contains(out, `"ok": true`) {
		t.Fatalf("cancel: %s %v", out, err)
	}
	select {
	case <-req.ctx.Done():
	case <-time.After(4 * time.Second):
		t.Fatal("host failed to stop working node")
	}
	waitWorkflow(t, engine, run.ID, task.Cancelled)
	out, err = runCLI("resume", "--json", run.ID)
	if err != nil || !strings.Contains(out, run.ID) || strings.Contains(out, "private draft") {
		t.Fatalf("resume: %s %v", out, err)
	}
	again := runner.next(t)
	if again.request.ThreadID != req.request.ThreadID {
		t.Fatal("resume detached original thread")
	}
	again.emit(agent.Event{Kind: agent.EventDone})
	waitWorkflow(t, engine, run.ID, task.Succeeded)
	checkErrorCode(t, workflowCall(server, token, "POST", "/"+run.ID+"/resume", "{}"), 409, "workflow_not_resumable")
}

func TestWorkflowCLINoImplicitDispatch(t *testing.T) {
	t.Setenv(config.EnvHome, t.TempDir())
	t.Setenv("MYCODE_ACCESS", "")
	var requests atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path != workflowPath || r.Method != "POST" || r.Header.Get("Authorization") != "Bearer test-token" {
			t.Error("unexpected workflow request")
		}
		http.Redirect(w, r, "/different-endpoint", http.StatusTemporaryRedirect)
	}))
	defer ts.Close()
	t.Setenv("MYCODE_SERVER_URL", ts.URL)
	t.Setenv("MYCODE_TOKEN", "test-token")
	start := func(data string) error {
		return runWorkflowCLIWithIO(t.Context(), []string{"start", "-"}, strings.NewReader(data), io.Discard, io.Discard)
	}
	for _, body := range []string{workflowInput + "{}", `{"secret":"private"}`, strings.Repeat(" ", maxWorkflowBytes+1), `{"nodes":[]}`} {
		if err := start(body); err == nil || requests.Load() != 0 {
			t.Fatal("invalid document was sent")
		}
	}
	if err := start(workflowInput); err == nil || requests.Load() != 1 {
		t.Fatalf("redirect replayed input: requests=%d, err=%v", requests.Load(), err)
	}
}

func TestWorkflowHistoryFailureIsRedacted(t *testing.T) {
	server, engine, token := workflowServer(t, stubRunner{})
	// Use a directory where the history file belongs to force a path-bearing
	// read error without relying on filesystem permissions.
	path := filepath.Join(t.TempDir(), "private-profile")
	if err := os.Mkdir(path+".workflows.json", 0700); err != nil {
		t.Fatal(err)
	}
	engine.BindWorkflowHost(engine, path)
	rec := workflowCall(server, token, "GET", "", "")
	checkErrorCode(t, rec, 503, "unavailable")
	if strings.Contains(rec.Body.String(), "private-profile") {
		t.Fatal("workspace path in response")
	}
}

func TestWorkflowDocumentedExample(t *testing.T) {
	raw, err := readWorkflowInput("../../docs/examples/parallel-review.json", nil)
	if err != nil {
		t.Fatal(err)
	}
	runner := make(workflowRunner, 4)
	server, engine, token := workflowServer(t, runner)
	response := workflowCall(server, token, "POST", "", string(raw))
	var view workflow.Snapshot
	if response.Code != 202 || json.Unmarshal(response.Body.Bytes(), &view) != nil {
		t.Fatalf("response: %s", response.Body)
	}
	a, b := runner.next(t), runner.next(t)
	if a.request.Provider == b.request.Provider {
		t.Fatal("two different providers were expected")
	}
	for _, r := range []workflowRequest{a, b} {
		r.emit(agent.Event{Kind: agent.EventText, Text: "result-" + string(r.request.Provider)})
		r.emit(agent.Event{Kind: agent.EventDone})
	}
	summary := runner.next(t)
	for _, text := range []string{"result-claude", "result-codex"} {
		if !strings.Contains(summary.request.Prompt, text) {
			t.Fatalf("missing %q", text)
		}
	}
	summary.emit(agent.Event{Kind: agent.EventDone})
	waitWorkflow(t, engine, view.ID, task.Succeeded)
}
