package mcp

import (
	"context"
	"encoding/json"
	"testing"
)

type browserStub struct {
	stubBackend
	args     map[string]any
	response string
}

func (b *browserStub) CallPluginRPC(_ context.Context, id, method string, params any) (json.RawMessage, error) {
	if id != "mycode-browser-use" || method != "browser.activity" {
		panic("unexpected plugin method")
	}
	b.args = params.(map[string]any)
	return []byte(b.response), nil
}
func TestBrowserSessionOwnership(t *testing.T) {
	ctx := context.Background()
	backend := &browserStub{response: `{"tab_id":"created","image":"aW1hZ2U=","result":{"status":"ok"}}`}
	input := json.RawMessage(`{"url":"https://example.test/","tab_id":"other"}`)
	for _, opts := range []Options{{}, {WithBrowser: true, TasksOnly: true}, {WithBrowser: true, AccessMode: "readonly"}} {
		s := NewServer(backend, opts)
		if !s.dispatchTool(ctx, "browser_open", input).IsError || backend.args != nil {
			t.Fatal("unexpected browser access")
		}
	}
	s := NewServer(backend, Options{WithBrowser: true})
	if !s.dispatchTool(ctx, "browser_snapshot", nil).IsError {
		t.Fatal("used an ambient tab")
	}
	r := s.dispatchTool(ctx, "browser_open", input)
	if r.IsError || len(r.Content) != 2 || r.Content[1].Type != "image" || backend.args["tab_id"] != "" {
		t.Fatalf("open response %+v", r)
	}
	r = s.dispatchTool(ctx, "browser_click", []byte(`{"index":3,"tab_id":"other"}`))
	if r.IsError || backend.args["tab_id"] != "created" || backend.args["capture"] != true {
		t.Fatal("lost owned tab")
	}
	backend.response = `{"tab_id":"created","paused":true,"image":"aW1hZ2U="}`
	r = s.dispatchTool(ctx, "browser_screenshot", nil)
	if len(r.Content) != 1 || r.Structured["paused"] != true {
		t.Fatal("ignored privacy barrier")
	}
	backend.response = `{"tab_id":"other","image":"aW1hZ2U="}`
	if !s.dispatchTool(ctx, "browser_screenshot", nil).IsError {
		t.Fatal("accepted mismatched tab")
	}
	if !s.dispatchTool(ctx, "browser_eval", nil).IsError {
		t.Fatal("unexpected method")
	}
}
