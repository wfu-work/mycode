package mcp

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"sync"
	"time"
)

// A stdio session can only operate the single headless tab it created. Do
// not expose the plugin's tab enumeration, arbitrary JS or policy methods.
type browserSession struct {
	mu        sync.Mutex
	tab       string
	lastFrame time.Time
}

func (s *Server) browserEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(s.opts.AccessMode)) {
	case "readonly", "read-only", "plan":
		return false
	}
	return s.opts.WithBrowser && !s.opts.TasksOnly
}

func browserToolDefinitions() []toolDefinition {
	var out []toolDefinition
	for _, spec := range []struct{ name, description, key, kind string }{
		{"open", "Open a permitted HTTP(S) page in this session's headless tab. Returns a preview when available.", "url", "string"},
		{"navigate", "Navigate the same headless tab to a permitted HTTP(S) page.", "url", "string"},
		{"snapshot", "List numbered page elements in this session's headless tab.", "", ""},
		{"click", "Click an element by index from browser_snapshot.", "index", "integer"},
		{"scroll", "Scroll the session page vertically in CSS pixels.", "delta_y", "integer"},
		{"screenshot", "Refresh the preview of this session's headless tab.", "", ""},
	} {
		props := map[string]any{"title": map[string]any{"type": "string", "description": "Optional short task title without URLs or private information."}}
		schema := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
		if spec.key != "" {
			props[spec.key] = map[string]any{"type": spec.kind}
			schema["required"] = []string{spec.key}
		}
		out = append(out, toolDefinition{Name: "browser_" + spec.name, Description: spec.description, InputSchema: schema})
	}
	return out
}

func (s *Server) dispatchBrowserTool(ctx context.Context, name string, raw json.RawMessage) toolCallResult {
	rpc, ok := s.backend.(PluginRPCBackend)
	if !s.browserEnabled() || !ok {
		return toolError("Browser Use requires --with-browser and an enabled Browser Use plugin with headless access")
	}
	var input struct {
		URL   string `json:"url"`
		Index *int   `json:"index"`
		Delta *int   `json:"delta_y"`
	}
	if len(raw) > 0 && json.Unmarshal(raw, &input) != nil {
		return toolError("invalid browser arguments")
	}
	b := &s.browser
	b.mu.Lock()
	defer b.mu.Unlock()
	action := strings.TrimPrefix(name, "browser_")
	args := map[string]any{}
	switch action {
	case "open", "navigate":
		u, err := url.Parse(input.URL)
		if err != nil || u.Hostname() == "" || u.User != nil || u.Scheme != "http" && u.Scheme != "https" {
			return toolError("expected an HTTP(S) page without credentials")
		}
		if b.tab != "" {
			action = "navigate"
		}
		args["url"] = input.URL
	case "click":
		if input.Index == nil || *input.Index < 0 {
			return toolError("expected an element index")
		}
		args["index"] = *input.Index
	case "scroll":
		if input.Delta == nil || *input.Delta == 0 {
			return toolError("expected a nonzero scroll distance")
		}
		args["delta_y"] = *input.Delta
	case "snapshot", "screenshot":
	default:
		return toolError("unknown browser tool")
	}
	if action != "open" && b.tab == "" {
		return toolError("call browser_open first")
	}
	args["tab_id"] = b.tab
	args["action"] = action
	// Pace continuous scrolling before dispatch so the last movement always
	// has a matching frame, even when it is followed immediately by completion.
	if action == "scroll" {
		if remaining := 450*time.Millisecond - time.Since(b.lastFrame); remaining > 0 {
			select {
			case <-ctx.Done():
				return toolError(ctx.Err().Error())
			case <-time.After(remaining):
			}
		}
	}
	args["capture"] = true
	result, err := rpc.CallPluginRPC(ctx, "mycode-browser-use", "browser.activity", args)
	if err != nil {
		return toolError(err.Error())
	}
	var reply struct {
		ID     string          `json:"tab_id"`
		Image  string          `json:"image"`
		Paused bool            `json:"paused"`
		Result json.RawMessage `json:"result"`
	}
	if json.Unmarshal(result, &reply) != nil || reply.ID == "" || b.tab != "" && reply.ID != b.tab {
		return toolError("missing or mismatched Browser Use tab")
	}
	b.tab = reply.ID
	res := toolJSON(reply.Result)
	if reply.Paused {
		res.Structured = map[string]any{"paused": true}
		res.Content = []toolContent{{Type: "text", Text: "Browser preview paused for privacy."}}
	} else if reply.Image != "" && len(reply.Image) <= 16<<20 {
		b.lastFrame = time.Now()
		res.Content = append(res.Content, toolContent{Type: "image", MimeType: "image/jpeg", Data: reply.Image})
	}
	return res
}
