package agent

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBrowserActivityProviders(t *testing.T) {
	t.Setenv("MYCODE_HOME", t.TempDir())
	var events []Event
	emit := func(ev Event) { events = append(events, ev) }
	check := func(label string) {
		t.Helper()
		var steps []*BrowserActivity
		for _, e := range events {
			if e.Kind == EventText || strings.Contains(e.ToolDetail, synthetic1x1PNGBase64) {
				t.Fatalf("%s leaked browser tool result %+v", label, e)
			}
			if e.Browser != nil {
				steps = append(steps, e.Browser)
			}
		}
		if len(steps) != 2 || steps[0].Frame != "" || steps[1].Frame == "" || steps[0].Scope != steps[1].Scope {
			t.Fatalf("%s: wrong lifecycle %+v", label, events)
		}
		if _, err := os.Stat(BrowserFramePath(steps[1].Frame)); err != nil {
			t.Fatal(err)
		}
		events = nil
	}
	parse := newCodexParser()
	parse(`{"type":"item.started","item":{"id":"x","type":"mcp_tool_call","server":"browser","tool":"screenshot"}}`, emit)
	parse(`{"type":"item.completed","item":{"id":"x","type":"mcp_tool_call","server":"browser","tool":"screenshot","result":{"content":[{"type":"image","data":"`+synthetic1x1PNGBase64+`"}]}}}`, emit)
	check("codex")
	claude := newClaudeParser()
	claude(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"b","name":"mcp__playwright__browser_click","input":{"tabId":1}}]}}`, emit)
	claude(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"b","content":[{"type":"image","source":{"type":"base64","data":"`+synthetic1x1PNGBase64+`"}}]}]}}`, emit)
	check("claude")
	s := &codexAppServerSession{onEvent: emit}
	s.handleNotification("item/started", []byte(`{"item":{"type":"dynamicToolCall","namespace":"mcp__cua_repl","tool":"js","id":"d","arguments":{"code":"await tab.screenshot()"}}}`))
	s.handleNotification("item/completed", []byte(`{"item":{"type":"dynamicToolCall","namespace":"mcp__cua_repl","tool":"js","id":"d","contentItems":[{"type":"inputImage","imageUrl":"data:image/png;base64,`+synthetic1x1PNGBase64+`"}]}}`))
	check("app-server")
	acp := newACPTurnProcessor(t.Context(), RunRequest{}, acpConfig{}, nil, emit, nil, acpTurnHooks{})
	acp.processToolUpdate(acpUpdate{SessionUpdate: "tool_call", ToolCallID: "preview", Name: "browser_navigate", RawInput: []byte(`{"url":"https://example.test"}`)})
	acp.processToolUpdate(acpUpdate{SessionUpdate: "tool_call_update", ToolCallID: "preview", Status: "completed", Content: []byte(`[{"type":"content","content":{"type":"image","data":"` + synthetic1x1PNGBase64 + `"}}]`)})
	check("acp")
	agy := newAntigravityParser()
	agy(`{"type":"tool_start","id":"a","name":"browser_scroll"}`, emit)
	agy(`{"type":"tool_result","id":"a","output":{"screenshot":{"data":"`+synthetic1x1PNGBase64+`"}}}`, emit)
	check("antigravity")
}

func TestBrowserPrivacyAndIsolation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("MYCODE_HOME", home)
	var b browserTracker
	img := json.RawMessage(`{"type":"image","data":"` + synthetic1x1PNGBase64 + `"}`)
	for _, name := range []string{"web_search", "exec_command", "click", "mcp__design__screenshot", "mcp__cua_repl__js"} {
		if _, ok := b.event(EventToolStart, "x", "", name, []byte(`{"code":"cua.getApp('Example')"}`), false); ok {
			t.Fatalf("misclassified %s", name)
		}
	}
	for _, x := range []struct{ name, args string }{
		{"browser_fill", `{"tabId":12,"value":"private-entry"}`},
		{"browser_screenshot", `{"tabId":12}`},
		{"browser_navigate", `{"tabId":12,"url":"https://example.test/login"}`},
	} {
		ev, ok := b.event(EventToolEnd, "test", "", x.name, []byte(x.args), false, img)
		if !ok || !ev.Browser.Paused || ev.Browser.Frame != "" || ev.ToolDetail != "" || strings.Contains(ev.ToolLabel, "private-entry") {
			t.Fatalf("sensitive operation %+v", ev)
		}
	}
	b.event(EventToolStart, "navigation", "", "browser_navigate", []byte(`{"tabId":12,"url":"https://example.test"}`), false)
	b.event(EventToolEnd, "navigation", "", "", nil, true)
	blocked, _ := b.event(EventToolEnd, "retry", "", "browser_screenshot", []byte(`{"tabId":12}`), false, img)
	if !blocked.Browser.Paused || blocked.Browser.Frame != "" {
		t.Fatal("failed navigation cleared privacy pause")
	}
	if files, _ := os.ReadDir(home); len(files) != 0 {
		t.Fatal("saved private screen")
	}
	other, _ := b.event(EventToolEnd, "test", "", "browser_click", []byte(`{"tabId":13}`), false, img)
	if other.Browser.Frame == "" {
		t.Fatal("unrelated tab was paused")
	}
	open, _ := b.event(EventToolEnd, "test", "", "browser_navigate", []byte(`{"tabId":12,"url":"https://example.test/docs"}`), false, img)
	if open.Browser.Frame == "" || other.Browser.Scope == open.Browser.Scope {
		t.Fatal("fresh navigation didn't reset independent tab")
	}
	wrong, _ := b.event(EventToolEnd, "test", "", "browser_scroll", []byte(`{"tabId":13}`), false, img, []byte(`{"tabId":12}`))
	if wrong.Browser.Frame != "" {
		t.Fatal("accepted mismatched tab")
	}
	if BrowserFramePath("../secret") != "" || BrowserFramePath("br-"+strings.Repeat("/", 64)) != "" {
		t.Fatal("unsafe path")
	}
}

func TestBrowserFrameUpdates(t *testing.T) {
	t.Setenv("MYCODE_HOME", t.TempDir())
	var b browserTracker
	b.event(EventToolStart, "x", "", "browser_scroll", nil, false)
	var out bytes.Buffer
	if err := png.Encode(&out, image.NewRGBA(image.Rect(0, 0, 1600, 800))); err != nil {
		t.Fatal(err)
	}
	frame := json.RawMessage(`{"screenshot":{"data":"` + base64.StdEncoding.EncodeToString(out.Bytes()) + `"}}`)
	next := json.RawMessage(`{"type":"image","data":"` + synthetic1x1PNGBase64 + `"}`)
	first, _ := b.event(EventToolUpdate, "x", "", "", nil, false, frame)
	mid, _ := b.event(EventToolUpdate, "x", "", "", nil, false, next)
	end, _ := b.event(EventToolEnd, "x", "", "", nil, false, next)
	if first.Browser.Frame == "" || mid.Browser.Frame != first.Browser.Frame || end.Browser.Frame == first.Browser.Frame || end.Browser.Frame == "" {
		t.Fatal("throttle skipped first or final")
	}
	path := BrowserFramePath(first.Browser.Frame)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width != 1280 || cfg.Height != 640 {
		t.Fatalf("size %+v %v", cfg, err)
	}
	if id := saveBrowserFrame(synthetic1x1PNGBase64); id != end.Browser.Frame {
		t.Fatal("not deduplicated")
	}
	dir := filepath.Dir(path)
	pruneBrowserFrames(dir, 1<<20, 1)
	if files, _ := os.ReadDir(dir); len(files) != 1 {
		t.Fatalf("prune: %v", files)
	}
}
