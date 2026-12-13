package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wfu/mycode/sdk/plugin-go/plugintest"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

func TestBrowserUseOriginPoliciesAutoFallbackAndCDPWebSocket(t *testing.T) {
	plugintest.ValidateManifestFile(t, "manifest.json")

	// Mock headless Chromium CDP server (HTTP /json/list + RFC 6455 WS /devtools/page/1).
	var cdpSrv *httptest.Server
	cdpSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/json/list":
			wsURL := "ws://" + strings.TrimPrefix(cdpSrv.URL, "http://") + "/devtools/page/1"
			_ = json.NewEncoder(w).Encode([]TabInfo{
				{ID: "tab-1", Title: "Example App", URL: "https://app.example.com/dashboard", Type: "page", WSDebuggerID: wsURL},
			})
		case "/devtools/page/1":
			serveMockCDPWebSocket(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer cdpSrv.Close()

	// Mock user browser extension bridge (initially healthy, then toggled offline).
	extHealthy := true
	extSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			if !extHealthy {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusOK)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "source": "user-extension"})
	}))
	defer extSrv.Close()

	eng := newBrowserEngine()
	eng.client = cdpSrv.Client()
	eng.applyConfig(map[string]any{
		"mode":                  "auto",
		"extension_bridge_url":  extSrv.URL,
		"cdp_endpoint":          cdpSrv.URL,
		"default_origin_policy": "ask",
		"allowed_origins":       "https://app.example.com",
		"denied_origins":        "https://blocked.example.com",
	})

	// 1. Per-origin security policy enforcement.
	if _, err := eng.CheckOrigin("file:///etc/passwd"); err == nil {
		t.Fatal("expected file:// scheme to be blocked")
	}
	if _, err := eng.CheckOrigin("chrome://settings"); err == nil {
		t.Fatal("expected chrome:// scheme to be blocked")
	}
	if _, err := eng.CheckOrigin("https://blocked.example.com/x"); err == nil {
		t.Fatal("expected denied origin to be blocked")
	}
	if _, err := eng.CheckOrigin("https://unknown.example.com/"); err == nil || !strings.Contains(err.Error(), "approval_required") {
		t.Fatalf("expected approval_required for unknown origin, got %v", err)
	}
	if _, err := eng.CheckOrigin("https://app.example.com/settings"); err != nil {
		t.Fatalf("expected allowed origin to pass, got %v", err)
	}

	// 2. Auto mode uses user extension bridge when healthy.
	resUser, err := eng.Execute(context.Background(), "navigate", map[string]any{"url": "https://app.example.com/home"})
	if err != nil {
		t.Fatalf("auto->user navigate: %v", err)
	}
	if resUser.(map[string]any)["transport"] != string(modeUser) {
		t.Fatalf("expected transport=user, got %+v", resUser)
	}

	// 3. When extension bridge goes offline, auto mode transparently falls back to headless CDP!
	extHealthy = false
	snapRes, err := eng.Execute(context.Background(), "snapshot", map[string]any{})
	if err != nil {
		t.Fatalf("auto->headless snapshot: %v", err)
	}
	snapMap := snapRes.(map[string]any)
	if snapMap["transport"] != string(modeHeadless) {
		t.Fatalf("expected fallback transport=headless, got %+v", snapMap)
	}
	snap := snapMap["snapshot"].(PageSnapshot)
	if len(snap.Elements) != 2 || snap.Elements[0].Text != "Sign In" {
		t.Fatalf("unexpected numbered snapshot elements: %+v", snap)
	}

	clickRes, err := eng.Execute(context.Background(), "click", map[string]any{"index": float64(1)})
	if err != nil || clickRes.(map[string]any)["status"] != "clicked" {
		t.Fatalf("headless click failed: %+v (%v)", clickRes, err)
	}

	// 4. PipeHarness RPC + Arc SDUI compliance.
	h := plugintest.StartPipeHarness(t, "mycode-browser-use", func(in io.Reader, out io.Writer) *sidecar.Server {
		s := buildServer(in, out, eng)
		s.OnInit(nil)
		return s
	})
	var polResp map[string]any
	if err := h.Call("browser.policy.set", map[string]any{"origin": "https://docs.example.com", "policy": "allow"}, &polResp); err != nil {
		t.Fatalf("browser.policy.set: %v", err)
	}
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "page:browser", Kind: "page", Route: "browser"})
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "inspector:browser_panel", Kind: "inspector", PanelID: "browser_panel"})
}

func serveMockCDPWebSocket(w http.ResponseWriter, r *http.Request) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "hijack unsupported", http.StatusInternalServerError)
		return
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		return
	}
	defer conn.Close()

	accept := computeWSAccept(r.Header.Get("Sec-WebSocket-Key"))
	_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + accept + "\r\n\r\n")
	_ = rw.Flush()

	br := bufio.NewReader(conn)
	// Read one masked client frame.
	var h2 [2]byte
	if _, err := io.ReadFull(br, h2[:]); err != nil {
		return
	}
	plen := int(h2[1] & 0x7F)
	if plen == 126 {
		var b2 [2]byte
		_, _ = io.ReadFull(br, b2[:])
		plen = int(binary.BigEndian.Uint16(b2[:]))
	}
	var mask [4]byte
	_, _ = io.ReadFull(br, mask[:])
	payload := make([]byte, plen)
	_, _ = io.ReadFull(br, payload)
	for i := range payload {
		payload[i] ^= mask[i%4]
	}

	var req struct {
		ID     int64          `json:"id"`
		Method string         `json:"method"`
		Params map[string]any `json:"params"`
	}
	_ = json.Unmarshal(payload, &req)

	expr, _ := req.Params["expression"].(string)
	var val any = "ok"
	if strings.Contains(expr, "data-mycode-idx") && strings.Contains(expr, "querySelectorAll") {
		snapJSON, _ := json.Marshal(PageSnapshot{
			URL:   "https://app.example.com/dashboard",
			Title: "Example App",
			Elements: []SnapshotElement{
				{Index: 1, Tag: "button", Text: "Sign In"},
				{Index: 2, Tag: "input", Input: "email", Text: "Email"},
			},
		})
		val = string(snapJSON)
	} else if strings.Contains(expr, ".click()") {
		val = "clicked"
	}

	respBytes, _ := json.Marshal(map[string]any{
		"id": req.ID,
		"result": map[string]any{
			"result": map[string]any{"type": "string", "value": val},
		},
	})
	var out []byte
	out = append(out, 0x81)
	if len(respBytes) < 126 {
		out = append(out, byte(len(respBytes)))
	} else {
		out = append(out, 126, byte(len(respBytes)>>8), byte(len(respBytes)))
	}
	out = append(out, respBytes...)
	_, _ = conn.Write(out)
}
