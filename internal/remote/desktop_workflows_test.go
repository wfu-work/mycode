package remote

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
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
