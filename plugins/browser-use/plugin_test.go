package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/plugintest"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

type memKV struct {
	data map[string][]byte
}

func (m *memKV) KVGet(_ context.Context, col, key string) ([]byte, int64, bool, error) {
	v, ok := m.data[col+":"+key]
	return v, 1, ok, nil
}

func (m *memKV) KVPut(_ context.Context, col, key string, value []byte, _ *int64, _ int64) (int64, error) {
	if m.data == nil {
		m.data = map[string][]byte{}
	}
	m.data[col+":"+key] = append([]byte(nil), value...)
	return 1, nil
}

func TestBrowserUseOriginPoliciesAutoFallbackAndCDPWebSocket(t *testing.T) {
	plugintest.ValidateManifestFile(t, "manifest.json")

	// Mock headless Chromium CDP server (HTTP /json/version + /json/list + RFC 6455 WS /devtools/page/1).
	var cdpSrv *httptest.Server
	cdpSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/json/version":
			_ = json.NewEncoder(w).Encode(map[string]any{"Browser": "HeadlessChrome/132.0"})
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
	kv := &memKV{}
	eng.AttachKV(kv)
	tempHome := t.TempDir()
	eng.nativeHost = &nativeHostManager{
		homeDirFn:    func() (string, error) { return tempHome, nil },
		exePathFn:    func() (string, error) { return "/Applications/MyCode.app/Contents/MacOS/mycode-browser-use", nil },
		goos:         "darwin",
		openFolderFn: func(_ context.Context, _ string) error { return nil },
	}
	eng.headless = &managedHeadless{
		detectFn: func() BrowserBinaryInfo {
			return BrowserBinaryInfo{Found: true, Name: "Chrome", Path: "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"}
		},
	}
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
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "settings:browser_settings", Kind: "settings"})
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "page:browser", Kind: "page", Route: "browser"})
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "inspector:browser_panel", Kind: "inspector", PanelID: "browser_panel"})

	// 5. Auto-allow sites permits standard http/https while STILL blocking denied origins & unsafe schemes.
	eng.SetAutoAllowSites(true)
	if _, err := eng.CheckOrigin("https://new-site.example.com/docs"); err != nil {
		t.Fatalf("expected auto_allow_sites to allow standard https origin, got %v", err)
	}
	if _, err := eng.CheckOrigin("https://blocked.example.com/x"); err == nil {
		t.Fatal("expected explicit deny to override auto_allow_sites")
	}
	if _, err := eng.CheckOrigin("chrome://extensions"); err == nil {
		t.Fatal("expected chrome:// still blocked under auto_allow_sites")
	}
	eng.SetAutoAllowSites(false)

	// 6. Embedded MV3 extension extraction + Native Messaging Host registration across macOS browsers.
	_ = os.MkdirAll(filepath.Join(tempHome, "Library", "Application Support", "Arc", "User Data"), 0o755)
	_ = os.MkdirAll(filepath.Join(tempHome, "Library", "Application Support", "Microsoft Edge"), 0o755)
	eng.UpdateAdvancedConfig("", "", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	nhSt, err := eng.RegisterNativeHost(context.Background())
	if err != nil {
		t.Fatalf("RegisterNativeHost: %v", err)
	}
	if !nhSt.Registered || !nhSt.ExtensionReady || len(nhSt.Browsers) < 3 {
		t.Fatalf("expected Chrome/Edge/Arc Native Host registered + extension extracted, got %+v", nhSt)
	}
	if _, err := os.Stat(filepath.Join(nhSt.ExtensionDir, "background.js")); err != nil {
		t.Fatalf("expected extracted background.js: %v", err)
	}
	manifestBytes, err := os.ReadFile(nhSt.ManifestPaths[0])
	if err != nil {
		t.Fatalf("read written native host manifest: %v", err)
	}
	if !strings.Contains(string(manifestBytes), builtinExtensionID) || !strings.Contains(string(manifestBytes), "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa") {
		t.Fatalf("expected both builtin and custom extension IDs in manifest: %s", string(manifestBytes))
	}

	// 7. Interactive SDUI event round-trips + KV persistence.
	var evResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: pluginID,
		ViewID:   "settings:browser_settings",
		ActionID: "copy_extensions_url",
	}, &evResp); err != nil || evResp.CopyText != "chrome://extensions" {
		t.Fatalf("copy_extensions_url failed: err=%v copy=%q", err, evResp.CopyText)
	}
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: pluginID,
		ViewID:   "settings:browser_settings",
		ActionID: "revoke_origin:https://docs.example.com",
	}, &evResp); err != nil {
		t.Fatalf("revoke_origin failed: %v", err)
	}
	if _, exists := eng.ListOriginPolicies()["https://docs.example.com"]; exists {
		t.Fatalf("expected https://docs.example.com revoked")
	}
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: pluginID,
		ViewID:   "settings:browser_settings",
		ActionID: "run_self_test",
	}, &evResp); err != nil {
		t.Fatalf("run_self_test failed: %v", err)
	}

	if dumpPath := os.Getenv("MYCODE_DUMP_BU_SDUI"); dumpPath != "" {
		resp := renderBrowserView(context.Background(), sdui.ViewRequest{ViewID: "settings:browser_settings", Kind: "settings"}, eng)
		if raw, merr := json.MarshalIndent(resp, "", "  "); merr == nil {
			_ = os.WriteFile(dumpPath, raw, 0o600)
		}
	}
}

func TestNativeHostStdioLoopbackBridgeRoundTrip(t *testing.T) {
	// Allocate a free loopback port for the bridge HTTP server.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	extToHostR, extToHostW := io.Pipe()
	hostToExtR, hostToExtW := io.Pipe()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- runNativeHostBridge(ctx, extToHostR, hostToExtW, addr)
	}()

	// Mock Chrome extension responding to native messaging frames.
	go func() {
		frame, rerr := readNativeFrame(hostToExtR)
		if rerr != nil {
			return
		}
		var req struct {
			ID     int64  `json:"id"`
			Action string `json:"action"`
		}
		_ = json.Unmarshal(frame, &req)
		reply, _ := json.Marshal(map[string]any{
			"id":     req.ID,
			"ok":     true,
			"result": map[string]any{"pong": true, "echo": req.Action},
		})
		_ = writeNativeFrame(extToHostW, reply)
	}()

	// Wait until /health responds.
	hc := &http.Client{Timeout: 2 * time.Second}
	ready := false
	for range 30 {
		if resp, err := hc.Get("http://" + addr + "/health"); err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				ready = true
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !ready {
		t.Fatalf("native host HTTP bridge did not become ready on %s", addr)
	}

	resp, err := hc.Post("http://"+addr+"/command", "application/json", bytes.NewReader([]byte(`{"action":"ping"}`)))
	if err != nil {
		t.Fatalf("POST /command: %v", err)
	}
	defer resp.Body.Close()
	var body map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode /command response: %v", err)
	}
	if body["pong"] != true || body["echo"] != "ping" {
		t.Fatalf("unexpected native host round-trip response: %+v", body)
	}
	_ = extToHostW.Close()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("native host bridge did not shut down cleanly")
	}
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
