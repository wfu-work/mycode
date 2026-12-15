package mycodeui

import (
	"context"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/contract/task"
	"mycode/internal/core"
	"mycode/internal/core/workflow"
	"mycode/internal/remote"
)

// Run the console's production client over the actual WebSocket/yamux tunnel.
// Both hosts, pairing credentials and runners are disposable and local.
func TestConsoleWorkflowLoopback(t *testing.T) {
	project := os.Getenv("MYCODE_CONSOLE_PROJECT")
	if project == "" {
		t.Skip("set MYCODE_CONSOLE_PROJECT to the mycode-server checkout")
	}
	var endpoints []string
	var verify []func()
	for _, name := range []string{"desktop", "headless"} {
		runner := make(scriptedTaskRunner, 2)
		host := taskTestWorkspace(t, name, runner)
		auth, err := remote.NewAuthStore("")
		if err != nil {
			t.Fatal(err)
		}
		base := workflowRelay(t, remote.NewServer(host, auth))
		endpoints = append(endpoints, base+" "+auth.MintEphemeralToken("console"))
		service := host.(core.WorkflowBackend).Workflows()
		run, err := service.Start(t.Context(), workflow.Spec{Title: "collaboration", Nodes: []workflow.Node{{ID: "a", Provider: taskTestProvider, Prompt: "synthetic review"}}})
		if err != nil {
			t.Fatal(err)
		}
		turn := runner.next(t, "synthetic review")
		turn.emit(agent.Event{Kind: agent.EventApproval, ApprovalID: "gate", ApprovalHeadline: "Review"})
		awaitWorkflowState(t, host, run.ID, func(g workflow.Snapshot) bool { return g.Nodes[0].Status == task.Waiting })
		verify = append(verify, func() {
			g := awaitWorkflowState(t, host, run.ID, workflowFinished)
			if g.Status != task.Cancelled || g.Nodes[0].Attempts != 1 || !slices.Equal(turn.decisions, []string{"gate"}) || len(runner) != 0 {
				t.Errorf("%s: expected exactly one approval and one cancelled attempt, got %v, %v", name, turn.decisions, g)
			}
		})
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "test", "-count=1", "-v", "-run", "^TestWorkflowHostLoopback$", "./internal/ui/client")
	cmd.Dir = project
	cmd.Env = append(os.Environ(), "MYCODE_TEST_WORKFLOWS="+strings.Join(endpoints, ","))
	if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "--- PASS: TestWorkflowHostLoopback ") {
		t.Fatalf("console loopback: %v\n%s", err, out)
	}
	for _, check := range verify {
		check()
	}
}

func workflowRelay(t *testing.T, handler *remote.Server) string {
	t.Helper()
	const secret = "loopback-test-only"
	relay := remote.NewRelayServer(remote.RelayServerOptions{Secret: secret})
	srv := httptest.NewServer(relay)
	t.Cleanup(srv.Close)
	t.Cleanup(relay.Close)
	tunnel, err := remote.NewRelayTunnel(remote.RelayTunnelConfig{
		RelayURL: srv.URL, Secret: secret, HostID: "relay", HostName: "test", Handler: handler,
	})
	if err != nil {
		t.Fatal(err)
	}
	tunnel.Start(t.Context())
	t.Cleanup(tunnel.Stop)
	deadline := time.Now().Add(5 * time.Second)
	for relay.ConnectedHostCount() != 1 {
		if time.Now().After(deadline) {
			t.Fatal("relay registration timed out")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return srv.URL
}
