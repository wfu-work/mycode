package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

type stubBackend struct {
	projects   []ProjectSummary
	threads    []ThreadSummary
	detail     ThreadDetail
	devices    []DeviceSummary
	peers      []PeerSummary
	lastAskReq AskPeerRequest
}

func (s *stubBackend) ListProjects(context.Context) ([]ProjectSummary, error) { return s.projects, nil }
func (s *stubBackend) ListThreads(_ context.Context, _, _ string) ([]ThreadSummary, error) {
	return s.threads, nil
}
func (s *stubBackend) GetThread(_ context.Context, _ string, _ int) (ThreadDetail, error) {
	return s.detail, nil
}
func (s *stubBackend) RunThread(_ context.Context, req RunThreadRequest) (ThreadDetail, error) {
	return ThreadDetail{
		ThreadSummary: ThreadSummary{ID: "th-new", Title: req.Prompt, Provider: req.Agent, Status: "idle"},
		Messages:      []MessageSummary{{ID: "m-1", Role: "user", Text: req.Prompt}},
	}, nil
}
func (s *stubBackend) SayThread(_ context.Context, req SayThreadRequest) (ThreadDetail, error) {
	return ThreadDetail{
		ThreadSummary: ThreadSummary{ID: req.ThreadID, Status: "idle"},
		Messages:      []MessageSummary{{ID: "m-2", Role: "user", Text: req.Prompt}},
	}, nil
}
func (s *stubBackend) ListDevices(context.Context) ([]DeviceSummary, error) { return s.devices, nil }
func (s *stubBackend) ListPeers(context.Context) ([]PeerSummary, error)     { return s.peers, nil }
func (s *stubBackend) AskPeer(_ context.Context, req AskPeerRequest) (AskPeerResponse, error) {
	s.lastAskReq = req
	return AskPeerResponse{
		Thread: ThreadSummary{ID: "th-peer", Provider: req.Peer, Status: "idle"},
		Reply:  "peer answer from " + req.Peer,
	}, nil
}

func runRPC(t *testing.T, srv *Server, lines ...string) []rpcResponse {
	t.Helper()
	in := strings.NewReader(strings.Join(lines, "\n") + "\n")
	var out bytes.Buffer
	if err := srv.ServeStdio(context.Background(), in, &out); err != nil {
		t.Fatalf("ServeStdio: %v", err)
	}
	var resps []rpcResponse
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var r rpcResponse
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("decode response %q: %v", line, err)
		}
		resps = append(resps, r)
	}
	return resps
}

func TestMCPServerProtocolAndTools(t *testing.T) {
	be := &stubBackend{
		projects: []ProjectSummary{{ID: "r1", Name: "mycode", Path: "/tmp/mycode"}},
		threads:  []ThreadSummary{{ID: "th-1", Title: "Fix bug", Provider: "claude", Status: "idle"}},
		peers:    []PeerSummary{{ID: "codex", Name: "Codex", Installed: true}},
	}
	srv := NewServer(be, Options{
		Version:   "1.0.0",
		WithPeers: true,
		FromAgent: "claude",
	})

	resps := runRPC(t, srv,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_projects","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"ask_peer","arguments":{"peer":"codex","prompt":"Review auth"}}}`,
	)
	if len(resps) != 4 {
		t.Fatalf("expected 4 responses (notification skipped), got %d", len(resps))
	}
	initMap := resps[0].Result.(map[string]any)
	if initMap["protocolVersion"] != ProtocolVersion {
		t.Fatalf("protocolVersion = %v, want %s", initMap["protocolVersion"], ProtocolVersion)
	}
	toolsList := resps[1].Result.(map[string]any)["tools"].([]any)
	if len(toolsList) != 8 {
		t.Fatalf("expected 8 tools with WithPeers=true, got %d", len(toolsList))
	}
	if be.lastAskReq.Peer != "codex" || be.lastAskReq.DelegationDepth != 1 {
		t.Fatalf("unexpected AskPeer request: %+v", be.lastAskReq)
	}
	if strings.Join(be.lastAskReq.CallChain, ",") != "claude,codex" {
		t.Fatalf("unexpected CallChain: %v", be.lastAskReq.CallChain)
	}
}

func TestMCPServerDelegationGuardsAndTasksOnly(t *testing.T) {
	be := &stubBackend{}

	// 1. Cycle rejection when peer already in CallChain.
	srvCycle := NewServer(be, Options{
		WithPeers:       true,
		FromAgent:       "codex",
		DelegationDepth: 1,
		CallChain:       []string{"claude", "codex"},
	})
	resps := runRPC(t, srvCycle,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"ask_peer","arguments":{"peer":"claude","prompt":"loop"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"ask_peer","arguments":{"peer":"codex","prompt":"self"}}}`,
	)
	for i, r := range resps {
		m := r.Result.(map[string]any)
		if isErr, _ := m["isError"].(bool); !isErr {
			t.Fatalf("resp[%d]: expected cycle rejection isError=true, got %+v", i, m)
		}
	}

	// 2. Depth cap rejection.
	srvDeep := NewServer(be, Options{
		WithPeers:       true,
		FromAgent:       "gemini",
		DelegationDepth: MaxDelegationDepth,
	})
	deepResp := runRPC(t, srvDeep,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"ask_peer","arguments":{"peer":"codex","prompt":"too deep"}}}`,
	)
	if isErr, _ := deepResp[0].Result.(map[string]any)["isError"].(bool); !isErr {
		t.Fatalf("expected max depth rejection, got %+v", deepResp[0].Result)
	}

	// 3. TasksOnly hides list_devices, list_peers, ask_peer.
	srvTasks := NewServer(be, Options{TasksOnly: true, WithPeers: true})
	listResp := runRPC(t, srvTasks, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	toolsList := listResp[0].Result.(map[string]any)["tools"].([]any)
	if len(toolsList) != 5 {
		t.Fatalf("expected 5 tools under TasksOnly, got %d", len(toolsList))
	}
}
