package agent

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"mycode/internal/config"
)

type BrowserActivity = config.BrowserActivity

// SameBrowserGroup keeps ordinary activity unchanged. A new tab or a different
// worker must never inherit another browser's most recent screenshot.
func SameBrowserGroup(a, b *BrowserActivity, parent, other string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Scope != "" && a.Scope == b.Scope && parent == other
}

type browserCall struct {
	BrowserActivity
	resetOnSuccess bool
	tab            string
	last           time.Time
}
type browserTracker struct {
	mu     sync.Mutex
	calls  map[string]browserCall
	paused map[string]bool
}

func browserAction(server, tool string, args json.RawMessage) (string, string) {
	server = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(server)), "mcp__")
	name := strings.ToLower(strings.TrimSpace(tool))
	if i := strings.LastIndex(name, "__"); i >= 0 {
		server = strings.TrimPrefix(name[:i], "mcp__")
		name = name[i+2:]
	}
	if server == "cua_repl" && name == "js" {
		code := strings.ToLower(string(args))
		switch {
		case !hasBrowserWord(code, "cua.gettab(", "cua.createbrowsertab(", "cua.getbrowser(", ".playwright.", ".tabs.", "tab.", ".dom_cua."):
			return "", ""
		case hasBrowserWord(code, ".type(", ".fill(", ".press(", ".keypress("):
			return server, "input"
		case hasBrowserWord(code, ".goto(", ".navigate(", "createbrowsertab("):
			return server, "open"
		case strings.Contains(code, "cua.gettab("):
			return server, "tabs"
		case hasBrowserWord(code, ".click(", ".dblclick("):
			return server, "click"
		case strings.Contains(code, "scroll"):
			return server, "scroll"
		case strings.Contains(code, "screenshot"):
			return server, "screenshot"
		default:
			return server, "read"
		}
	}
	for _, prefix := range []string{"puppeteer_", "playwright_"} {
		if strings.HasPrefix(name, prefix) {
			if server == "" {
				server = strings.TrimSuffix(prefix, "_")
			}
			name = strings.TrimPrefix(name, prefix)
			break
		}
	}
	if strings.HasPrefix(name, "browser_") || strings.HasPrefix(name, "browser.") {
		name = name[len("browser_"):]
		if server == "" {
			server = "browser"
		}
	} else {
		switch server {
		case "browser", "playwright", "chrome-devtools", "chrome_devtools", "browser-use", "mycode-browser-use", "puppeteer":
		default:
			return "", ""
		}
	}
	switch name {
	case "goto", "navigate", "navigate_page", "navigate_back", "go_back", "go_forward", "reload", "open", "open_tab", "new_page", "new_tab":
		return server, "open"
	case "click", "double_click", "hover", "drag", "select", "select_option":
		return server, "click"
	case "scroll", "scroll_page", "scroll_to":
		return server, "scroll"
	case "take_screenshot", "screenshot", "capture_screenshot":
		return server, "screenshot"
	case "type", "type_text", "fill", "fill_form", "press_key", "key", "input", "file_upload", "upload_file", "handle_dialog":
		return server, "input"
	case "tabs", "select_page", "switch_tab", "close_page", "close", "list_pages":
		return server, "tabs"
	case "snapshot", "get_visible_text", "take_snapshot", "read", "evaluate", "evaluate_script", "run_code", "run_code_unsafe", "wait_for", "wait", "resize", "console_messages", "network_requests", "get_text", "eval", "inspect":
		return server, "read"
	}
	return "", ""
}

func hasBrowserWord(s string, words ...string) bool {
	for _, w := range words {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

// Only accept a short human-readable task title, never a selector, URL,
// typed text, code or a string resembling credentials.
func browserTitle(obj map[string]any) string {
	s, _ := obj["title"].(string)
	s = strings.TrimSpace(s)
	if s == "" || len([]rune(s)) > 80 || strings.ContainsAny(s, "\r\n/\\@{}<>=:`") || sensitiveBrowserAction([]byte(s)) {
		return ""
	}
	for _, word := range strings.Fields(s) {
		if len(word) > 24 && len(word) == len([]rune(word)) {
			return ""
		}
	}
	return s
}

func browserTab(obj map[string]any) string {
	for _, k := range []string{"tab_id", "tabId", "page_id", "pageId", "targetId", "target_id"} {
		switch v := obj[k].(type) {
		case string:
			return v
		case json.Number:
			return v.String()
		}
	}
	return ""
}
func browserJSON(raw json.RawMessage) any {
	if len(raw) == 0 || len(raw) > 24<<20 {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if d.Decode(&v) != nil {
		return nil
	}
	return v
}
func sensitiveBrowserAction(args json.RawMessage) bool {
	return hasBrowserWord(strings.ToLower(string(args)), "password", "passcode", "passwd", "login", "log-in", "sign-in", "signin", "2fa", "otp", "one-time-code", "token", "secret", "authorization", "cookie", "credit-card", "cardnumber", "checkout", "payment", "密码", "验证码", "支付", "登录", ".fill(", ".type(", ".keypress(")
}

// Accept only inline images from typed result fields. In particular a tool's
// text, pathname or external URL is never opened as a screenshot.
func browserImage(v any, tab string, depth int) (string, bool) {
	if depth > 8 {
		return "", false
	}
	var last string
	switch obj := v.(type) {
	case []any:
		for _, x := range obj {
			frame, blocked := browserImage(x, tab, depth+1)
			if blocked {
				return "", true
			}
			if frame != "" {
				last = frame
			}
		}
	case map[string]any:
		if id := browserTab(obj); tab != "" && id != "" && tab != id {
			return "", true
		}
		if obj["sensitive"] == true || obj["paused"] == true || obj["isError"] == true {
			return "", true
		}
		if url, ok := obj["url"].(string); ok && !strings.HasPrefix(url, "data:image/") && sensitiveBrowserAction([]byte(url)) {
			return "", true
		}
		switch obj["type"] {
		case "image", "image_url", "input_image", "inputImage", "output_image", "screenshot":
			for _, k := range []string{"data", "imageUrl", "image_url", "url"} {
				if data, ok := obj[k].(string); ok {
					last = data
				}
			}
			if src, ok := obj["source"].(map[string]any); ok {
				last, _ = src["data"].(string)
			}
			if src, ok := obj["image_url"].(map[string]any); ok {
				last, _ = src["url"].(string)
			}
		}
		if s, ok := obj["data_url"].(string); ok {
			last = s
		}
		for _, key := range []string{"content", "result", "structuredContent", "structured_content", "screenshot"} {
			child, exists := obj[key]
			if !exists {
				continue
			}
			if key == "screenshot" {
				if data, ok := child.(string); ok {
					last = data
				}
				if m, ok := child.(map[string]any); ok {
					if data, ok := m["data"].(string); ok {
						last = data
					}
				}
			}
			s, blocked := browserImage(child, tab, depth+1)
			if blocked {
				return "", true
			}
			if s != "" {
				last = s
			}
		}
	}
	return last, false
}

func browserScope(provider, tab string) string {
	h := sha256.Sum256([]byte(provider + "\x00" + tab))
	return hex.EncodeToString(h[:12])
}

// Each parser owns one tracker. Publish new values so saved/remote snapshots
// cannot change while a tool is still emitting progress.
func (b *browserTracker) event(kind EventKind, id, server, tool string, args json.RawMessage, failed bool, results ...json.RawMessage) (Event, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	call, exists := b.calls[id]
	if !exists || kind == EventToolStart {
		provider, action := browserAction(server, tool, args)
		if action == "" {
			return Event{}, false
		}
		obj, _ := browserJSON(args).(map[string]any)
		tab := browserTab(obj)
		call = browserCall{BrowserActivity: BrowserActivity{Scope: browserScope(provider, tab), Action: action}, tab: tab}
		if !sensitiveBrowserAction(args) && action != "input" {
			call.Title = browserTitle(obj)
		}
		if b.calls == nil {
			b.calls = make(map[string]browserCall)
			b.paused = make(map[string]bool)
		}
		target, _ := obj["url"].(string)
		call.resetOnSuccess = action == "open" && (strings.HasPrefix(target, "https://") || strings.HasPrefix(target, "http://")) && !sensitiveBrowserAction(args)
	}
	if exists && len(args) > 0 {
		if obj, ok := browserJSON(args).(map[string]any); ok {
			if tab := browserTab(obj); tab != "" && tab != call.tab {
				if call.tab != "" {
					call.resetOnSuccess = false
					b.paused[call.Scope] = true
				} else {
					provider, _ := browserAction(server, tool, args)
					if provider != "" {
						call.tab = tab
						call.Scope = browserScope(provider, tab)
					}
				}
			}
		}
	}
	if call.resetOnSuccess && kind == EventToolEnd && !failed {
		delete(b.paused, call.Scope)
	}
	if call.Action == "input" || sensitiveBrowserAction(args) {
		b.paused[call.Scope] = true
	}
	call.Paused = b.paused[call.Scope]
	var image string
	if !call.Paused && !failed {
		for _, raw := range results {
			data, blocked := browserImage(browserJSON(raw), call.tab, 0)
			if blocked {
				call.Paused = true
				b.paused[call.Scope] = true
				break
			}
			if data != "" {
				image = data
			}
		}
	}
	if call.Paused {
		call.Title = ""
	}
	if call.Paused || failed {
		call.Frame = ""
	} else if image != "" && (kind == EventToolEnd || time.Since(call.last) >= 500*time.Millisecond) {
		if frame := saveBrowserFrame(image); frame != "" {
			call.Frame = frame
			call.last = time.Now()
		}
	}
	if kind == EventToolEnd {
		delete(b.calls, id)
	} else if id != "" {
		b.calls[id] = call
	}
	snapshot := call.BrowserActivity
	label := "browser." + call.Action
	return Event{Kind: kind, ToolID: id, ToolKind: "mcp", ToolAction: ToolActionMCP, ToolLabel: label, ToolTarget: label, ToolError: failed, Browser: &snapshot}, true
}
