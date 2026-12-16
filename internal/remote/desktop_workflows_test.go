package remote

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"mycode/internal/agent"
	"mycode/internal/contract/task"
	"mycode/internal/core"
	"mycode/internal/core/workflow"
)

// Use the actual private protocol and a synthetic provider. Closing the
// submitting connection must not cancel, repeat or strand dependent tasks.
func TestWorkflowDesktopDetached(t *testing.T) {
	home := t.TempDir()
	t.Setenv("MYCODE_HOME", home)
	runner := make(workflowRunner, 4)
	daemon := newDesktopRuns(filepath.Join(home, "background", "runs"), runner)
	defer daemon.close()
	srv := httptest.NewServer(daemon)
	defer srv.Close()
	connect := func() *DesktopClient {
		client := NewDesktopClient(filepath.Join(home, "preferences.json"), "")
		client.http.Transport = &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
		}}
		t.Cleanup(client.http.CloseIdleConnections)
		return client
	}
	ctx, disconnect := context.WithCancel(t.Context())
	first := connect()
	spec := workflow.Spec{Nodes: []workflow.Node{
		{ID: "a", Prompt: "private test", Provider: "claude"},
		{ID: "b", Prompt: "merge", Provider: "codex", DependsOn: []string{"a"}, IncludeContext: true},
	}}
	res, err := first.Workflow(ctx, DesktopWorkflowRequest{Action: "start", Spec: &spec, Settings: core.WorkflowDesktopSettings{Modes: map[string]string{"claude": "plan", "codex": "read-only"}}})
	if err != nil {
		t.Fatal(err)
	}
	id := res.Run.ID
	disconnect()
	first.http.CloseIdleConnections()
	turn := runner.next(t)
	host, err := daemon.workflowEngine()
	if err != nil || !host.Workflows().Busy() {
		t.Fatal("detached daemon became idle", err)
	}
	turn.emit(agent.Event{Kind: agent.EventText, Text: "upstream value"})
	turn.emit(agent.Event{Kind: agent.EventDone})
	join := runner.next(t)
	if turn.request.Mode != agent.ModeClaudePlan || join.request.Mode != agent.ModeCodexReadOnly {
		t.Fatalf("lost desktop modes %v %v", turn.request.Mode, join.request.Mode)
	}
	if !strings.Contains(join.request.Prompt, "upstream value") {
		t.Fatal("missing input after client exit")
	}
	join.emit(agent.Event{Kind: agent.EventApproval, ApprovalID: "gate", ApprovalHeadline: "inspect"})
	client := connect()
	request := func(in DesktopWorkflowRequest) DesktopWorkflowResponse {
		t.Helper()
		in.ID = id
		result, err := client.Workflow(t.Context(), in)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	detail := request(DesktopWorkflowRequest{Action: "node", NodeID: "b"})
	if len(detail.Approvals) != 1 || detail.Approvals[0].ID != "gate" {
		t.Fatalf("missing gate: %+v", detail.Approvals)
	}
	if _, err = client.Workflow(t.Context(), DesktopWorkflowRequest{Action: "approval", ID: id, NodeID: "a", ApprovalID: "gate", Decision: "approved"}); err == nil {
		t.Fatal("cross-node approval")
	}
	request(DesktopWorkflowRequest{Action: "approval", NodeID: "b", ApprovalID: "gate", Decision: "approved"})
	join.emit(agent.Event{Kind: agent.EventText, Text: "review result"})
	join.emit(agent.Event{Kind: agent.EventDone})
	waitWorkflow(t, host, id, task.Succeeded)
	if host.Workflows().Busy() {
		t.Fatal("idle shutdown blocked after job")
	}
	if reply := request(DesktopWorkflowRequest{Action: "node", NodeID: "b"}).Reply; reply != "review result" {
		t.Fatalf("result %q", reply)
	}
	if got := request(DesktopWorkflowRequest{Action: "spec"}).Spec; got == nil || got.Nodes[0].Prompt != "private test" {
		t.Fatal("failed to copy local spec")
	}
	if _, err = client.Workflow(t.Context(), DesktopWorkflowRequest{Action: "resume", ID: id}); !errors.Is(err, core.ErrWorkflowResume) {
		t.Fatalf("unexpected resume error %v", err)
	}
	if _, err = os.Stat(filepath.Join(home, "preferences.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("worker modified the desktop profile")
	}
	if len(request(DesktopWorkflowRequest{Action: "list"}).Runs) != 1 || len(runner) > 0 {
		t.Fatal("workflow replayed")
	}
}

func TestWorkflowDesktopPreservesTypedAndActionableErrors(t *testing.T) {
	runGit := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	home := t.TempDir()
	t.Setenv("MYCODE_HOME", home)
	repo := t.TempDir()
	runGit(repo, "init", "-b", "main")
	runGit(repo, "config", "user.email", "test@example.com")
	runGit(repo, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("hello\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit(repo, "add", ".")
	runGit(repo, "commit", "-m", "init")

	runner := make(workflowRunner, 4)
	daemon := newDesktopRuns(filepath.Join(home, "background", "runs"), runner)
	defer daemon.close()
	srv := httptest.NewServer(daemon)
	defer srv.Close()
	client := NewDesktopClient(filepath.Join(home, "preferences.json"), "")
	client.http.Transport = &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
	}}
	t.Cleanup(client.http.CloseIdleConnections)

	spec := workflow.Spec{
		RepoID: "repo-1",
		Nodes: []workflow.Node{
			{ID: "a", Prompt: "private test", Provider: "codex"},
		},
	}
	res, err := client.Workflow(t.Context(), DesktopWorkflowRequest{
		Action:     "start",
		Spec:       &spec,
		Repository: repo,
		Settings:   core.WorkflowDesktopSettings{Modes: map[string]string{"codex": "read-only"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	id := res.Run.ID
	turn := runner.next(t)

	// While running, worktree operations must preserve core.ErrWorktreeBusy.
	if _, err = client.Workflow(t.Context(), DesktopWorkflowRequest{
		Action: "tree",
		ID:     id,
		NodeID: "a",
		Tree:   core.WorkflowTreeRequest{Action: "review"},
	}); !errors.Is(err, core.ErrWorktreeBusy) {
		t.Fatalf("expected ErrWorktreeBusy while running, got %v", err)
	}

	// Answering a closed/missing question must preserve core.ErrQuestionClosed.
	if _, err = client.Workflow(t.Context(), DesktopWorkflowRequest{
		Action:     "answer",
		ID:         id,
		NodeID:     "a",
		QuestionID: "missing-q",
	}); !errors.Is(err, core.ErrQuestionClosed) {
		t.Fatalf("expected ErrQuestionClosed, got %v", err)
	}

	// Resolving a non-existent approval must surface the actionable error, not generic unavailable text.
	if _, err = client.Workflow(t.Context(), DesktopWorkflowRequest{
		Action:     "approval",
		ID:         id,
		NodeID:     "a",
		ApprovalID: "missing-gate",
		Decision:   "approved",
	}); err == nil || strings.Contains(err.Error(), "local workflow service unavailable") {
		t.Fatalf("expected actionable approval error, got %v", err)
	}

	turn.emit(agent.Event{Kind: agent.EventDone})
	host, err := daemon.workflowEngine()
	if err != nil {
		t.Fatal(err)
	}
	waitWorkflow(t, host, id, task.Succeeded)

	// Stale head on worktree cleanup must surface the real git error, not generic unavailable text.
	if _, err = client.Workflow(t.Context(), DesktopWorkflowRequest{
		Action: "tree",
		ID:     id,
		NodeID: "a",
		Tree:   core.WorkflowTreeRequest{Action: "cleanup", Head: "deadbeef", Target: "deadbeef"},
	}); err == nil || strings.Contains(err.Error(), "local workflow service unavailable") {
		t.Fatalf("expected actionable git error on stale worktree head, got %v", err)
	}
}
