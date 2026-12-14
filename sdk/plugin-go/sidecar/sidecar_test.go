package sidecar

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
)

func startTestServer(t *testing.T, setup func(*Server)) (send func(RPCMessage), recv func() RPCMessage, cleanup func()) {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	srv := NewServer(inR, outW)
	setup(srv)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- srv.Serve(ctx)
		_ = outW.Close()
	}()

	enc := json.NewEncoder(inW)
	sc := bufio.NewScanner(outR)
	sc.Buffer(make([]byte, 64*1024), 2<<20)

	send = func(m RPCMessage) {
		t.Helper()
		if err := enc.Encode(m); err != nil {
			t.Fatalf("encode rpc: %v", err)
		}
	}
	recv = func() RPCMessage {
		t.Helper()
		if !sc.Scan() {
			t.Fatalf("unexpected EOF from server (err=%v)", sc.Err())
		}
		var m RPCMessage
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("decode server msg %q: %v", sc.Text(), err)
		}
		return m
	}
	cleanup = func() {
		cancel()
		_ = inW.Close()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("server did not exit cleanly")
		}
	}
	return send, recv, cleanup
}

func TestSidecarLifecycleUIHookExtensionsAndStream(t *testing.T) {
	var initSeen InitParams
	var srvRef *Server

	send, recv, cleanup := startTestServer(t, func(s *Server) {
		srvRef = s
		s.OnInit(func(_ context.Context, p InitParams) error {
			initSeen = p
			return nil
		})
		s.HandleUI(
			func(_ context.Context, req sdui.ViewRequest) (*sdui.UIResponse, error) {
				root := sdui.Text("t1", "view:"+req.ViewID, 12, false)
				return &sdui.UIResponse{Root: &root}, nil
			},
			func(_ context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
				return &sdui.UIResponse{Toast: sdui.ToastBi("已执行:"+ev.ActionID, "ok:"+ev.ActionID, sdui.ToneSuccess)}, nil
			},
		)
		s.HandleHook(func(_ context.Context, req HookRequest) (*HookDecision, error) {
			return &HookDecision{Allow: req.Stage != "block_me", BlockReason: "blocked"}, nil
		})
		s.HandleMentions(
			func(_ context.Context, req MentionSearchRequest) ([]MentionItem, error) {
				return []MentionItem{{ID: "1", Prefix: "@", Token: "@alpha", Label: req.Query}}, nil
			},
			func(_ context.Context, req MentionResolveRequest) (*MentionResolveResponse, error) {
				return &MentionResolveResponse{Item: MentionItem{ID: req.ID}, ContextMarkdown: "# ctx"}, nil
			},
		)
		s.HandleToolOutputRenderer(func(_ context.Context, req ToolOutputRenderRequest) (*ToolOutputRenderResponse, error) {
			root := sdui.Text("to", req.ToolName, 12, false)
			return &ToolOutputRenderResponse{Handled: true, Title: "Card", Root: &root}, nil
		})
		s.HandleComposerCommand(func(_ context.Context, req ComposerCommandInvokeRequest) (*ComposerCommandInvokeResponse, error) {
			return &ComposerCommandInvokeResponse{Handled: true, Prompt: "ran " + req.Name}, nil
		})
		s.HandleStream("demo.stream", func(_ context.Context, _ json.RawMessage, emit func(any) error) (any, error) {
			if err := emit(map[string]any{"chunk": "hello"}); err != nil {
				return nil, err
			}
			return map[string]any{"done": true}, nil
		})
	})
	defer cleanup()

	// 1. plugin.init
	send(RPCMessage{JSONRPC: "2.0", ID: json.RawMessage("1"), Method: "plugin.init", Params: json.RawMessage(`{"plugin_id":"demo","config":{"k":"v"}}`)})
	resp := recv()
	if resp.Error != nil || initSeen.PluginID != "demo" || srvRef.InitInfo().PluginID != "demo" {
		t.Fatalf("plugin.init failed: resp=%+v init=%+v", resp, initSeen)
	}

	// 2. plugin.health
	send(RPCMessage{JSONRPC: "2.0", ID: json.RawMessage("2"), Method: "plugin.health"})
	if r := recv(); r.Error != nil {
		t.Fatalf("plugin.health error: %+v", r.Error)
	}

	// 3. ui.render_view & ui.handle_event
	send(RPCMessage{JSONRPC: "2.0", ID: json.RawMessage("3"), Method: "ui.render_view", Params: json.RawMessage(`{"view_id":"main"}`)})
	if r := recv(); r.Error != nil {
		t.Fatalf("ui.render_view error: %+v", r.Error)
	}
	send(RPCMessage{JSONRPC: "2.0", ID: json.RawMessage("4"), Method: "ui.handle_event", Params: json.RawMessage(`{"action_id":"save"}`)})
	if r := recv(); r.Error != nil {
		t.Fatalf("ui.handle_event error: %+v", r.Error)
	}

	// 4. workspace.hook
	send(RPCMessage{JSONRPC: "2.0", ID: json.RawMessage("5"), Method: "workspace.hook", Params: json.RawMessage(`{"stage":"block_me"}`)})
	var dec HookDecision
	if r := recv(); r.Error != nil || json.Unmarshal(r.Result, &dec) != nil || dec.Allow {
		t.Fatalf("workspace.hook unexpected: resp=%+v dec=%+v", r, dec)
	}

	// 5. extensions: mentions, tool output renderer, composer command
	send(RPCMessage{JSONRPC: "2.0", ID: json.RawMessage("6"), Method: "composer.mention_search", Params: json.RawMessage(`{"query":"foo"}`)})
	if r := recv(); r.Error != nil {
		t.Fatalf("mention_search error: %+v", r.Error)
	}
	send(RPCMessage{JSONRPC: "2.0", ID: json.RawMessage("7"), Method: "composer.mention_resolve", Params: json.RawMessage(`{"id":"1"}`)})
	if r := recv(); r.Error != nil {
		t.Fatalf("mention_resolve error: %+v", r.Error)
	}
	send(RPCMessage{JSONRPC: "2.0", ID: json.RawMessage("8"), Method: "chat.render_tool_output", Params: json.RawMessage(`{"tool_name":"bash"}`)})
	if r := recv(); r.Error != nil {
		t.Fatalf("render_tool_output error: %+v", r.Error)
	}
	send(RPCMessage{JSONRPC: "2.0", ID: json.RawMessage("9"), Method: "composer.invoke_command", Params: json.RawMessage(`{"name":"ping"}`)})
	if r := recv(); r.Error != nil {
		t.Fatalf("invoke_command error: %+v", r.Error)
	}

	// 6. unknown method returns -32601
	send(RPCMessage{JSONRPC: "2.0", ID: json.RawMessage("10"), Method: "no.such.method"})
	if r := recv(); r.Error == nil || r.Error.Code != CodeMethodNotFound {
		t.Fatalf("expected CodeMethodNotFound, got %+v", r)
	}

	// 7. HandleStream emits stream_event notification then final response
	send(RPCMessage{JSONRPC: "2.0", ID: json.RawMessage("11"), Method: "demo.stream", Params: json.RawMessage(`{}`)})
	msg1, msg2 := recv(), recv()
	sawFrame := msg1.Method == "stream_event" || msg2.Method == "stream_event"
	sawResp := string(msg1.ID) == "11" || string(msg2.ID) == "11"
	if !sawFrame || !sawResp {
		t.Fatalf("expected stream_event + response id=11, got %+v and %+v", msg1, msg2)
	}

	// 8. Reverse HostClient RPC (KVGet)
	kvErrCh := make(chan error, 1)
	kvValCh := make(chan []byte, 1)
	go func() {
		v, _, found, err := srvRef.Host().KVGet(context.Background(), "col", "k1")
		if err == nil && !found {
			v = nil
		}
		kvValCh <- v
		kvErrCh <- err
	}()
	hostReq := recv()
	if hostReq.Method != "host.kv.get" || len(hostReq.ID) == 0 {
		t.Fatalf("expected reverse RPC host.kv.get, got %+v", hostReq)
	}
	send(RPCMessage{JSONRPC: "2.0", ID: hostReq.ID, Result: json.RawMessage(`{"found":true,"version":2,"value":"aGVsbG8="}`)})
	if err := <-kvErrCh; err != nil {
		t.Fatalf("HostClient.KVGet error: %v", err)
	}
	if got := string(<-kvValCh); got != "hello" {
		t.Fatalf("HostClient.KVGet = %q, want hello", got)
	}
}
