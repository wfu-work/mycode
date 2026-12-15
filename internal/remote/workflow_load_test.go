package remote

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/contract/task"
	"mycode/internal/core"
	"mycode/internal/core/workflow"
)

// A full public history: 20 runs, each with 32 nodes and 31 dependency edges.
// Multiple devices typically read the same revision after a burst of events.
func fullWorkflowHistory(tb testing.TB) (*Server, string) {
	tb.Helper()
	dir := tb.TempDir()
	tb.Setenv(config.EnvHome, dir)
	prefs := filepath.Join(dir, "preferences.json")
	now := time.Now().UTC()
	history := make([]workflow.Snapshot, 20)
	for i := range history {
		g := workflow.Snapshot{ID: fmt.Sprintf("wf-%d", i), Title: "Review", Status: task.Succeeded, StartedAt: now, FinishedAt: now, Parallelism: 2}
		for j := range workflow.MaxNodes {
			node := workflow.NodeState{ID: fmt.Sprintf("n%d", j), Provider: "codex", Status: task.Succeeded, Attempts: 1, StartedAt: now, FinishedAt: now, ThreadID: fmt.Sprintf("thread-%d-%d", i, j)}
			if j > 0 {
				node.DependsOn = []string{g.Nodes[j-1].ID}
			}
			g.Nodes = append(g.Nodes, node)
		}
		history[i] = g
	}
	data, err := json.Marshal(history)
	if err != nil {
		tb.Fatal(err)
	}
	if err := os.WriteFile(prefs+".workflows.json", data, 0600); err != nil {
		tb.Fatal(err)
	}
	engine, err := core.NewEngine(core.Options{PrefsPath: prefs, Registry: agent.NewCoreRegistry(), Runner: stubRunner{}, DisableHookServer: true, DisableRegistryWatch: true})
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = engine.Close() })
	auth, err := NewAuthStore("")
	if err != nil {
		tb.Fatal(err)
	}
	server := NewServer(engine, auth)
	token := auth.MintEphemeralToken("benchmark")
	res := workflowCall(server, token, "GET", "", "")
	var got workflowList
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &got) != nil || len(got.Workflows) != len(history) {
		tb.Fatal("failed to load full history")
	}
	return server, token
}

func BenchmarkWorkflowListRepeated(b *testing.B) {
	server, token := fullWorkflowHistory(b)
	req := httptest.NewRequest(http.MethodGet, workflowPath, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	b.ReportAllocs()
	for b.Loop() {
		resp := httptest.NewRecorder()
		server.ServeHTTP(resp, req)
		if resp.Code != 200 || resp.Body.Len() < 100000 {
			b.Fatal("incomplete response")
		}
	}
}

func TestWorkflowListConcurrentDevices(t *testing.T) {
	runner := make(workflowRunner, 1)
	server, engine, token := workflowServer(t, runner)
	phone, mobile := pairedWorkflowDevice(t, server, "phone")
	read := func() []workflow.Snapshot {
		t.Helper()
		res := workflowCall(server, mobile, "GET", "", "")
		var list workflowList
		if res.Code != 200 || res.Header().Get("Cache-Control") != "private, no-store" ||
			json.Unmarshal(res.Body.Bytes(), &list) != nil || list.Workflows == nil ||
			strings.Contains(res.Body.String(), "private draft") {
			t.Errorf("unexpected list: %d %s", res.Code, res.Body)
			return nil
		}
		return list.Workflows
	}
	if len(read()) != 0 {
		t.Fatal("expected empty history")
	}
	res := workflowCall(server, token, "POST", "", workflowInput)
	var initial workflow.Snapshot
	if res.Code != 202 || json.Unmarshal(res.Body.Bytes(), &initial) != nil {
		t.Fatal("failed to start fixture")
	}
	turn := runner.next(t)
	var readers sync.WaitGroup
	for range 16 {
		readers.Go(func() {
			for range 64 {
				if list := read(); len(list) != 1 || list[0].ID != initial.ID || len(list[0].Nodes) != 1 {
					t.Error("partial or stale history")
					return
				}
			}
		})
	}
	for _, action := range []string{"pause", "resume", "pause", "resume"} {
		res := workflowCall(server, token, "POST", "/"+initial.ID+"/"+action, "")
		if list := read(); res.Code != 202 || len(list) != 1 || list[0].Paused != (action == "pause") {
			t.Errorf("stale list after %s: %+v", action, list)
		}
	}
	readers.Wait()
	turn.emit(agent.Event{Kind: agent.EventDone})
	deadline := time.Now().Add(5 * time.Second)
	for {
		if list := read(); len(list) == 1 && list[0].Status == task.Succeeded {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("terminal revision did not reach the reader")
		}
		time.Sleep(time.Millisecond)
	}
	server.auth.RevokeDevice(phone.ID)
	checkErrorCode(t, workflowCall(server, mobile, "GET", "", ""), 401, "unauthorized")
	engine.BindWorkflowHost(engine, filepath.Join(t.TempDir(), "preferences.json"))
	if res := workflowCall(server, token, "GET", "", ""); res.Code != 200 || strings.TrimSpace(res.Body.String()) != `{"workflows":[]}` {
		t.Fatalf("previous profile leaked: %s", res.Body)
	}
}
