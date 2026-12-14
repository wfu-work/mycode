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

	// 3. TasksOnly hides list_devices, list_peers, ask_peer, and mobile_* tools.
	srvTasks := NewServer(be, Options{TasksOnly: true, WithPeers: true, WithMobile: true})
	listResp := runRPC(t, srvTasks, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	toolsList := listResp[0].Result.(map[string]any)["tools"].([]any)
	if len(toolsList) != 5 {
		t.Fatalf("expected 5 tools under TasksOnly, got %d", len(toolsList))
	}
}

type mobileStubBackend struct {
	*stubBackend
	lastPluginID string
	lastMethod   string
	lastParams   any
	rpcResult    map[string]json.RawMessage
}

func (m *mobileStubBackend) CallPluginRPC(_ context.Context, pluginID, method string, params any) (json.RawMessage, error) {
	m.lastPluginID = pluginID
	m.lastMethod = method
	m.lastParams = params
	if raw, ok := m.rpcResult[method]; ok {
		return raw, nil
	}
	return json.RawMessage(`{"ok":true}`), nil
}

func TestMCPMobileToolsAndMultimodalScreenshot(t *testing.T) {
	be := &mobileStubBackend{
		stubBackend: &stubBackend{},
		rpcResult: map[string]json.RawMessage{
			"mobile.elements": json.RawMessage(`{"format":"text","text":"@e1 Button text=\"Sign In\" at=10,20 size=100x40"}`),
			"mobile.screenshot": json.RawMessage(`{
				"mime_type": "image/jpeg",
				"data_base64": "AQID",
				"coordinate_mapping": "Screenshot is 540x1200. Screen coordinates are 1080x2400. To tap something you see in this screenshot, multiply its x by 2 and y by 2."
			}`),
		},
	}

	srv := NewServer(be, Options{
		Version:    "1.0.0",
		WithMobile: true,
	})

	resps := runRPC(t, srv,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"mobile_list_elements","arguments":{"device":"emulator-5554"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"mobile_take_screenshot","arguments":{"device":"emulator-5554"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"mobile_tap","arguments":{"device":"emulator-5554","ref":"@e1"}}}`,
	)
	if len(resps) != 5 {
		t.Fatalf("expected 5 responses, got %d", len(resps))
	}

	// 1. Initialize includes Mobile Use instructions.
	initMap := resps[0].Result.(map[string]any)
	if instr, _ := initMap["instructions"].(string); !strings.Contains(instr, "mobile_list_elements") {
		t.Fatalf("expected mobile instructions in initialize response, got %+v", initMap)
	}

	// 2. Tools list contains base 6 + 23 mobile tools = 29.
	toolsList := resps[1].Result.(map[string]any)["tools"].([]any)
	if len(toolsList) != 29 {
		t.Fatalf("expected 29 tools with WithMobile=true, got %d", len(toolsList))
	}

	// 3. mobile_list_elements returns compact text directly.
	elBlocks := resps[2].Result.(map[string]any)["content"].([]any)
	elText := elBlocks[0].(map[string]any)["text"].(string)
	if !strings.Contains(elText, `@e1 Button text="Sign In"`) {
		t.Fatalf("unexpected elements text: %q", elText)
	}

	// 4. mobile_take_screenshot returns [text coordinate hint, image block].
	shotBlocks := resps[3].Result.(map[string]any)["content"].([]any)
	if len(shotBlocks) != 2 {
		t.Fatalf("expected 2 content blocks (text + image), got %+v", shotBlocks)
	}
	if shotBlocks[0].(map[string]any)["type"] != "text" || !strings.Contains(shotBlocks[0].(map[string]any)["text"].(string), "multiply its x by 2") {
		t.Fatalf("unexpected coordinate hint block: %+v", shotBlocks[0])
	}
	imgBlock := shotBlocks[1].(map[string]any)
	if imgBlock["type"] != "image" || imgBlock["mimeType"] != "image/jpeg" || imgBlock["data"] != "AQID" {
		t.Fatalf("unexpected image block: %+v", imgBlock)
	}

	// 5. mobile_tap routed to mycode-device-mirror / mobile.tap.
	if be.lastPluginID != "mycode-device-mirror" || be.lastMethod != "mobile.tap" {
		t.Fatalf("unexpected plugin RPC target: %s / %s", be.lastPluginID, be.lastMethod)
	}

	// 6. Readonly access mode allows inspection tools but blocks mutating mobile tools.
	srvRO := NewServer(be, Options{
		Version:    "1.0.0",
		WithMobile: true,
		AccessMode: "readonly",
	})
	roResps := runRPC(t, srvRO,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"mobile_list_devices","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"mobile_tap","arguments":{"ref":"@e1"}}}`,
		`{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"mobile_orientation","arguments":{"orientation":"landscape"}}}`,
	)
	if roResps[0].Result.(map[string]any)["isError"] == true {
		t.Fatalf("expected mobile_list_devices allowed in readonly mode: %+v", roResps[0])
	}
	if roResps[1].Result.(map[string]any)["isError"] != true {
		t.Fatalf("expected mobile_tap blocked in readonly mode: %+v", roResps[1])
	}
	if roResps[2].Result.(map[string]any)["isError"] != true {
		t.Fatalf("expected mobile_orientation set blocked in readonly mode: %+v", roResps[2])
	}
}
