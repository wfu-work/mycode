package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	kit "github.com/wfu/mycode/sdk/plugin-go/agentkit"
)

type fakeHost struct {
	cfg object
	kv  map[string][]byte
}

func (f *fakeHost) ConfigGet(context.Context, string) (object, error) { return f.cfg, nil }
func (f *fakeHost) KVGet(_ context.Context, col, key string) ([]byte, int64, bool, error) {
	b, ok := f.kv[col+key]
	return b, 0, ok, nil
}
func (f *fakeHost) KVPut(_ context.Context, col, key string, b []byte, _ *int64, _ int64) (int64, error) {
	if f.kv == nil {
		f.kv = map[string][]byte{}
	}
	f.kv[col+key] = b
	return 1, nil
}

func TestAPIs(t *testing.T) {
	for _, tc := range []struct{ protocol, path, events string }{
		{chat, "/chat/completions", `{"choices":[{"delta":{"content":"ok","tool_calls":[{"index":0,"id":"c","function":{"name":"read_file","arguments":"{\"pa"}}]}}]}
{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"th\":\"x\"}"}}]},"finish_reason":"tool_calls"}]}
{"usage":{"prompt_tokens":2,"completion_tokens":1}}
[DONE]`},
		{responses, "/responses", `{"type":"response.output_text.delta","delta":"ok"}
{"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","call_id":"c","name":"read_file"}}
{"type":"response.function_call_arguments.delta","output_index":1,"delta":"{\"path\":\"x\"}"}
{"type":"response.completed","response":{"usage":{"input_tokens":2,"output_tokens":1}}}`},
		{anthropic, "/messages", `{"type":"message_start","message":{"usage":{"input_tokens":2}}}
{"type":"content_block_delta","delta":{"type":"text_delta","text":"ok"}}
{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","name":"read_file","id":"c","input":{}}}
{"type":"content_block_delta","index":1,"delta":{"partial_json":"{\"path\":\"x\"}"}}
{"type":"message_delta","usage":{"output_tokens":1}}
{"type":"message_stop"}`},
	} {
		t.Run(tc.protocol, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != tc.path {
					t.Errorf("path %v", r.URL)
				}
				if tc.protocol == anthropic {
					if r.Header.Get("x-api-key") != "test" || r.Header.Get("anthropic-version") == "" {
						t.Error("auth")
					}
				} else if r.Header.Get("Authorization") != "Bearer test" {
					t.Error("auth")
				}
				data, _ := io.ReadAll(r.Body)
				for _, token := range []string{"image", "read_file", "result", "sample"} {
					if !bytes.Contains(data, []byte(token)) {
						t.Errorf("missing %s in %s", token, data)
					}
				}
				w.Header().Set("Content-Type", "text/event-stream")
				for _, event := range strings.Split(tc.events, "\n") {
					fmt.Fprintf(w, "data: %s\n\n", event)
				}
			}))
			defer srv.Close()
			a := newAgent(nil)
			tr := turn{Model: "sample", Effort: "medium", Tools: []tool{localTool("read_file", "read", "path")}, Messages: []message{
				{Role: "user", Text: "read", Images: []string{"data:image/png;base64,AAAA"}},
				{Role: "assistant", Calls: []call{{"first", "read_file", `{"path":"a"}`}}},
				{Role: "tool", Reply: "first", Text: "result"},
			}}
			var delta string
			msg, u, err := a.complete(t.Context(), endpoint{base: srv.URL, key: "test", protocol: tc.protocol}, tr, func(v string) { delta += v })
			if err != nil || msg.Text != "ok" || delta != "ok" || len(msg.Calls) != 1 || msg.Calls[0] != (call{"c", "read_file", `{"path":"x"}`}) || u.TotalTokens != 3 {
				t.Fatalf("%+v %+v %v", msg, u, err)
			}
		})
	}
}
func TestRoutingManualFavoritesAndCommands(t *testing.T) {
	var requests int
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			w.WriteHeader(404)
			return
		}
		requests++
		var body object
		json.NewDecoder(r.Body).Decode(&body)
		if body["tools"] != nil || body["model"] != "A" || obj(array(body["messages"])[1])["content"] != "hello world" {
			t.Errorf("prompt changed: %v", body)
		}
		fmt.Fprint(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}))
	defer gateway.Close()
	host := &fakeHost{cfg: object{"base_url": gateway.URL + "/a", "models": "A, A, B", "name": "one", "base_url_2": gateway.URL + "/b", "models_2": "A", "name_2": "two"}}
	a := newAgent(host)
	models, err := a.ListModels(t.Context(), "", "")
	if err != nil || len(models) != 3 || models[0].ID == models[2].ID {
		t.Fatalf("models %v %v", models, err)
	}
	req := kit.RunRequest{SessionID: "s", Prompt: "/ask hello world", Model: models[0].ID, WorktreePath: t.TempDir()}
	run := func() error { return a.Run(t.Context(), req, func(kit.Event) {}, func(*kit.RunControl) {}) }
	if err = run(); err != nil {
		t.Fatal(err)
	}
	req.Model = models[2].ID
	if err = run(); err == nil || requests != 1 {
		t.Fatal("must not forward previous conversation")
	}
	req.Prompt = "/reset-context"
	if err = run(); err != nil {
		t.Fatal(err)
	}
	req.Prompt = "/favorite"
	if err = run(); err != nil {
		t.Fatal(err)
	}
	again, _ := a.ListModels(t.Context(), "", "")
	if again[0].ID != req.Model || !strings.HasPrefix(again[0].Label, "★") {
		t.Fatal("favorite not pinned")
	}
	host.cfg["base_url_2"] = gateway.URL + "/c"
	if _, _, err := a.resolve(t.Context(), req.Model); err == nil {
		t.Fatal("stale route")
	}
}
func TestToolsAndApproval(t *testing.T) {
	dir := t.TempDir()
	work := newWorkspace(t.Context(), kit.RunRequest{WorktreePath: dir, Mode: "ask"})
	defer work.close()
	var gate approvals
	allow := false
	run := func(name, args string) string {
		t.Helper()
		result, err := work.execute(t.Context(), "approval", call{"x", name, args}, &gate, func(ev kit.Event) {
			if ev.Kind == "approval" {
				decision := "deny"
				if allow {
					decision = "allow_once"
				}
				if !gate.resolve(ev.ApprovalID, decision) {
					t.Fatal("approval rejected")
				}
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	create := `{"path":"test.txt","content":"test"}`
	if !strings.Contains(run("write_file", create), "denied") {
		t.Fatal("denied write")
	}
	if _, err := os.Stat(filepath.Join(dir, "test.txt")); !os.IsNotExist(err) {
		t.Fatal("file exists")
	}
	allow = true
	run("write_file", create)
	run("edit_file", `{"path":"test.txt","old_text":"test","new_text":"edited"}`)
	if run("read_file", `{"path":"test.txt"}`) != "edited" || !strings.Contains(run("search_files", `{"query":"edit"}`), "test.txt:1") {
		t.Fatal("read/edit/search")
	}
	if !strings.HasPrefix(run("write_file", `{"path":"../escape","content":"bad"}`), "Error:") {
		t.Fatal("traversal")
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(dir, "link")); err == nil {
		if !strings.HasPrefix(run("write_file", `{"path":"link/file","content":"bad"}`), "Error:") {
			t.Fatal("symlink")
		}
	}
	if !strings.Contains(run("run_command", `{"command":"echo synthetic-test"}`), "synthetic-test") {
		t.Fatal("command")
	}
	ro := newWorkspace(t.Context(), kit.RunRequest{WorktreePath: dir, Mode: "readonly"})
	defer ro.close()
	if _, err := ro.execute(t.Context(), "", call{"", "write_file", create}, &gate, func(kit.Event) {}); err == nil {
		t.Fatal("write in readonly")
	}
}
func TestCancelledAndInterrupted(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n")
		w.(http.Flusher).Flush()
		if r.URL.Path == "/cancel/chat/completions" {
			<-r.Context().Done()
		}
	}))
	defer srv.Close()
	defer cancel()
	a := newAgent(nil)
	_, _, err := a.complete(ctx, endpoint{base: srv.URL}, turn{}, func(string) {})
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("truncated: %v", err)
	}
	_, _, err = a.complete(ctx, endpoint{base: srv.URL + "/cancel"}, turn{}, func(string) { cancel() })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
}
func TestContextCompaction(t *testing.T) {
	var list []message
	for i := 0; i < 20; i++ {
		list = append(list, message{Role: "user", Text: strings.Repeat("a", 1200)}, message{Role: "assistant", Calls: []call{{"a", "read_file", "{}"}}}, message{Role: "tool", Reply: "a", Text: "result"}, message{Role: "assistant", Text: "done"})
	}
	got := compact(list, 4300)
	if len(got) >= len(list) || got[len(got)-1].Text != "done" || got[2].Role != "user" {
		t.Fatal("invalid compaction")
	}
}
