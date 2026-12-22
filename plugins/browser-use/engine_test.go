package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type failingKV struct {
	getErr error
	putErr error
}

func (f *failingKV) KVGet(_ context.Context, _, _ string) ([]byte, int64, bool, error) {
	return nil, 0, false, f.getErr
}

func (f *failingKV) KVPut(_ context.Context, _, _ string, _ []byte, _ *int64, _ int64) (int64, error) {
	return 0, f.putErr
}

func newTestEngine(t *testing.T) *browserEngine {
	t.Helper()
	eng := newBrowserEngine()
	tempHome := t.TempDir()
	eng.nativeHost = &nativeHostManager{
		homeDirFn:    func() (string, error) { return tempHome, nil },
		exePathFn:    func() (string, error) { return "/usr/local/bin/mycode-browser-use", nil },
		goos:         "darwin",
		openFolderFn: func(_ context.Context, _ string) error { return nil },
	}
	eng.headless = &managedHeadless{
		detectFn: func() BrowserBinaryInfo { return BrowserBinaryInfo{} },
	}
	return eng
}

func TestNormalizeOriginEdgeCases(t *testing.T) {
	valid := []struct {
		in   string
		want string
	}{
		{"https://Example.COM/path?q=1#frag", "https://example.com"},
		{"HTTP://LOCALHOST:3000/dashboard", "http://localhost:3000"},
		{"github.com", "https://github.com"},
		{"  Sub.Domain.Example.Org:8443/v1  ", "https://sub.domain.example.org:8443"},
		{"http://127.0.0.1:9222/json", "http://127.0.0.1:9222"},
	}
	for _, tc := range valid {
		got, err := normalizeOrigin(tc.in)
		if err != nil {
			t.Fatalf("normalizeOrigin(%q) unexpected error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("normalizeOrigin(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	invalid := []string{
		"",
		"   ",
		"file:///etc/passwd",
		"FILE:///C:/Windows/System32",
		"chrome://settings",
		"CHROME://extensions",
		"javascript:alert(1)",
		"JavaScript:void(0)",
		"about:blank",
		"about:config",
		"data:text/html,<h1>hi</h1>",
		"ftp://files.example.com/a",
		"ws://127.0.0.1:9222/devtools",
		"chrome-extension://abcdef/popup.html",
		"https:///missing-host",
		"http://",
		"http://[::1",
	}
	for _, raw := range invalid {
		if got, err := normalizeOrigin(raw); err == nil {
			t.Fatalf("normalizeOrigin(%q) expected error, got %q", raw, got)
		}
	}
}

func TestCheckOriginPoliciesPrecedenceAndAutoAllow(t *testing.T) {
	eng := newTestEngine(t)

	// about:blank is explicitly permitted even under deny default.
	eng.SetDefaultPolicy(policyDeny)
	if orig, err := eng.CheckOrigin("  ABOUT:BLANK "); err != nil || orig != "about:blank" {
		t.Fatalf("expected about:blank allowed, got (%q, %v)", orig, err)
	}

	// Default policy: allow / deny / ask.
	eng.SetDefaultPolicy(policyAllow)
	if orig, err := eng.CheckOrigin("https://any.example.com/page"); err != nil || orig != "https://any.example.com" {
		t.Fatalf("default allow failed: (%q, %v)", orig, err)
	}

	eng.SetDefaultPolicy(policyDeny)
	if _, err := eng.CheckOrigin("https://any.example.com/page"); err == nil || !strings.Contains(err.Error(), "origin_denied") {
		t.Fatalf("default deny failed: %v", err)
	}

	eng.SetDefaultPolicy(policyAsk)
	_, err := eng.CheckOrigin("https://ask.example.com/page")
	var appErr *ApprovalRequiredError
	if !errors.As(err, &appErr) || appErr.Origin != "https://ask.example.com" || !strings.Contains(appErr.Error(), "approval_required") {
		t.Fatalf("expected ApprovalRequiredError, got %v", err)
	}

	// Invalid default policy is ignored.
	eng.SetDefaultPolicy(originPolicy("invalid"))
	if eng.cfg.DefaultPolicy != policyAsk {
		t.Fatalf("expected invalid default policy to be ignored, got %q", eng.cfg.DefaultPolicy)
	}

	// Host-only port matching + exact origin+port override precedence.
	// Default engine allows http://127.0.0.1 and http://localhost.
	if orig, err := eng.CheckOrigin("http://127.0.0.1:8080/app"); err != nil || orig != "http://127.0.0.1:8080" {
		t.Fatalf("expected host-only allow rule to match port, got (%q, %v)", orig, err)
	}
	if _, err := eng.SetOriginPolicy("http://localhost:9999", policyDeny); err != nil {
		t.Fatalf("SetOriginPolicy deny: %v", err)
	}
	if _, err := eng.CheckOrigin("http://localhost:9999/secret"); err == nil || !strings.Contains(err.Error(), "origin_denied") {
		t.Fatalf("expected exact origin+port deny to override host-only allow, got %v", err)
	}
	if _, err := eng.CheckOrigin("http://localhost:3000/ok"); err != nil {
		t.Fatalf("expected other localhost port still allowed, got %v", err)
	}

	// Host-only deny applies across ports.
	if _, err := eng.SetOriginPolicy("blocked.example.com", policyDeny); err != nil {
		t.Fatalf("SetOriginPolicy host deny: %v", err)
	}
	if _, err := eng.CheckOrigin("https://blocked.example.com:8443/path"); err == nil || !strings.Contains(err.Error(), "origin_denied") {
		t.Fatalf("expected host-only deny to match port, got %v", err)
	}

	// AutoAllowSites overrides default deny/ask for standard http/https, but NOT explicit deny or unsafe schemes.
	eng.SetDefaultPolicy(policyDeny)
	eng.SetAutoAllowSites(true)
	if _, err := eng.CheckOrigin("https://random.example.com"); err != nil {
		t.Fatalf("expected auto_allow_sites to allow unknown https origin, got %v", err)
	}
	if _, err := eng.CheckOrigin("https://blocked.example.com/x"); err == nil {
		t.Fatal("expected explicit deny to override auto_allow_sites")
	}
	if _, err := eng.CheckOrigin("javascript:alert(1)"); err == nil {
		t.Fatal("expected unsafe scheme blocked even with auto_allow_sites")
	}

	// SetOriginPolicy error & policyAsk deletion.
	if _, err := eng.SetOriginPolicy("file:///etc/passwd", policyAllow); err == nil {
		t.Fatal("expected SetOriginPolicy to reject file://")
	}
	if _, err := eng.SetOriginPolicy("https://blocked.example.com", policyAsk); err != nil {
		t.Fatalf("revoke via policyAsk: %v", err)
	}
	if _, exists := eng.ListOriginPolicies()["https://blocked.example.com"]; exists {
		t.Fatal("expected policyAsk to remove entry from OriginPolicies")
	}
}

func TestEngineConfigModesPersistenceAndAudit(t *testing.T) {
	eng := newTestEngine(t)

	// applyConfig nil is a no-op.
	eng.applyConfig(nil)

	// Test mode presets and syncModeLocked combinations.
	eng.applyConfig(map[string]any{"mode": "user"})
	if eng.cfg.Mode != modeUser || !eng.cfg.UserBrowserEnabled || eng.cfg.HeadlessEnabled {
		t.Fatalf("mode=user mismatch: %+v", eng.cfg)
	}
	eng.applyConfig(map[string]any{"mode": "headless"})
	if eng.cfg.Mode != modeHeadless || eng.cfg.UserBrowserEnabled || !eng.cfg.HeadlessEnabled {
		t.Fatalf("mode=headless mismatch: %+v", eng.cfg)
	}
	eng.applyConfig(map[string]any{
		"mode":                     "auto",
		"user_browser_enabled":     false,
		"headless_browser_enabled": false,
		"auto_allow_sites":         true,
		"extension_bridge_url":     "http://127.0.0.1:9444/",
		"cdp_endpoint":             "http://127.0.0.1:9555/",
		"default_origin_policy":    "deny",
		"allowed_origins":          "good.example.com, file:///bad",
		"denied_origins":           "bad.example.com, chrome://x",
	})
	if eng.cfg.Mode != modeHeadless || eng.cfg.UserBrowserEnabled || eng.cfg.HeadlessEnabled {
		t.Fatalf("both disabled should sync to modeHeadless fallback: %+v", eng.cfg)
	}
	if !eng.cfg.AutoAllowSites || eng.cfg.ExtensionURL != "http://127.0.0.1:9444" || eng.cfg.CDPEndpoint != "http://127.0.0.1:9555" || eng.cfg.DefaultPolicy != policyDeny {
		t.Fatalf("applyConfig fields mismatch: %+v", eng.cfg)
	}
	if eng.cfg.OriginPolicies["https://good.example.com"] != policyAllow || eng.cfg.OriginPolicies["https://bad.example.com"] != policyDeny {
		t.Fatalf("applyConfig origin lists mismatch: %+v", eng.cfg.OriginPolicies)
	}

	// SetUserBrowserEnabled & SetHeadlessEnabled state transitions + headless.Stop when turning headless off.
	tmpProfile := t.TempDir()
	eng.headless.running = true
	eng.headless.endpoint = "http://127.0.0.1:9999"
	eng.headless.profileDir = tmpProfile

	eng.SetUserBrowserEnabled(true)
	if eng.cfg.Mode != modeUser {
		t.Fatalf("expected modeUser when only user browser enabled, got %q", eng.cfg.Mode)
	}
	eng.SetHeadlessEnabled(true)
	if eng.cfg.Mode != modeAuto {
		t.Fatalf("expected modeAuto when both enabled, got %q", eng.cfg.Mode)
	}
	eng.SetHeadlessEnabled(false)
	if eng.cfg.Mode != modeUser {
		t.Fatalf("expected modeUser after disabling headless, got %q", eng.cfg.Mode)
	}
	if _, running := eng.headless.RunningEndpoint(); running {
		t.Fatal("expected SetHeadlessEnabled(false) to stop managed headless")
	}

	// UpdateAdvancedConfig.
	eng.UpdateAdvancedConfig("http://127.0.0.1:9666/", "http://127.0.0.1:9777/", " id1 , , id2 ")
	if eng.cfg.ExtensionURL != "http://127.0.0.1:9666" || eng.cfg.CDPEndpoint != "http://127.0.0.1:9777" || len(eng.cfg.ExtraExtensionIDs) != 2 {
		t.Fatalf("UpdateAdvancedConfig mismatch: %+v", eng.cfg)
	}

	// Persistence: nil KV is a safe no-op.
	if err := eng.savePersisted(context.Background()); err != nil {
		t.Fatalf("savePersisted with nil kv: %v", err)
	}
	eng.LoadPersisted(context.Background())

	// Save to memKV and reload into a brand-new engine.
	kv := &memKV{}
	eng.AttachKV(kv)
	if err := eng.savePersisted(context.Background()); err != nil {
		t.Fatalf("savePersisted: %v", err)
	}

	eng2 := newTestEngine(t)
	eng2.AttachKV(kv)
	eng2.LoadPersisted(context.Background())
	if eng2.cfg.ExtensionURL != "http://127.0.0.1:9666" || eng2.cfg.CDPEndpoint != "http://127.0.0.1:9777" || eng2.cfg.DefaultPolicy != policyDeny || !eng2.cfg.AutoAllowSites || len(eng2.cfg.ExtraExtensionIDs) != 2 {
		t.Fatalf("reloaded config mismatch: %+v", eng2.cfg)
	}
	// Second LoadPersisted is a no-op due to kvLoaded guard.
	eng2.cfg.ExtensionURL = "http://127.0.0.1:1111"
	eng2.LoadPersisted(context.Background())
	if eng2.cfg.ExtensionURL != "http://127.0.0.1:1111" {
		t.Fatal("expected second LoadPersisted call to be skipped")
	}

	// LoadPersisted handles KV error and corrupt JSON gracefully.
	engErr := newTestEngine(t)
	engErr.AttachKV(&failingKV{getErr: errors.New("kv down")})
	engErr.LoadPersisted(context.Background())

	badKV := &memKV{data: map[string][]byte{kvCollection + ":" + kvSettingsKey: []byte("{corrupt")}}
	engBad := newTestEngine(t)
	engBad.AttachKV(badKV)
	engBad.LoadPersisted(context.Background())

	// Audit ring cap (>100), ordering, limits, ClearAudit, and Close.
	for i := 0; i < 115; i++ {
		eng.recordAudit("headless", fmt.Sprintf("act-%d", i), "https://example.com", "ok", "detail")
	}
	all := eng.recentAudit(0)
	if len(all) != 100 || all[0].Action != "act-114" || all[99].Action != "act-15" {
		t.Fatalf("expected 100 capped entries newest-first, got len=%d first=%+v last=%+v", len(all), all[0], all[len(all)-1])
	}
	top5 := eng.recentAudit(5)
	if len(top5) != 5 || top5[0].Action != "act-114" || top5[4].Action != "act-110" {
		t.Fatalf("unexpected recentAudit(5): %+v", top5)
	}
	eng.ClearAudit()
	if len(eng.recentAudit(10)) != 0 {
		t.Fatal("expected ClearAudit to empty audit slice")
	}

	eng.Close()
	eng.headless = nil
	eng.Close()
}

func TestResolveBackendAndProbeExtensionBridge(t *testing.T) {
	extOK := true
	extSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if extOK {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer extSrv.Close()

	eng := newTestEngine(t)
	eng.client = extSrv.Client()
	eng.cfg.ExtensionURL = extSrv.URL

	// Empty ExtensionURL -> probe false.
	eng.cfg.ExtensionURL = ""
	if eng.probeExtensionBridge(context.Background()) {
		t.Fatal("expected empty ExtensionURL probe to fail")
	}
	// Bad URL -> probe false.
	eng.cfg.ExtensionURL = "http://[::1"
	if eng.probeExtensionBridge(context.Background()) {
		t.Fatal("expected malformed ExtensionURL probe to fail")
	}
	eng.cfg.ExtensionURL = extSrv.URL

	// modeUser enabled vs disabled.
	eng.cfg.Mode = modeUser
	eng.cfg.UserBrowserEnabled = true
	if m, err := eng.resolveBackend(context.Background()); err != nil || m != modeUser {
		t.Fatalf("expected modeUser, got (%q, %v)", m, err)
	}
	eng.cfg.UserBrowserEnabled = false
	if _, err := eng.resolveBackend(context.Background()); err == nil || !strings.Contains(err.Error(), "browser_disabled") {
		t.Fatalf("expected browser_disabled for modeUser disabled, got %v", err)
	}

	// modeHeadless enabled vs disabled.
	eng.cfg.Mode = modeHeadless
	eng.cfg.HeadlessEnabled = true
	if m, err := eng.resolveBackend(context.Background()); err != nil || m != modeHeadless {
		t.Fatalf("expected modeHeadless, got (%q, %v)", m, err)
	}
	eng.cfg.HeadlessEnabled = false
	if _, err := eng.resolveBackend(context.Background()); err == nil || !strings.Contains(err.Error(), "browser_disabled") {
		t.Fatalf("expected browser_disabled for modeHeadless disabled, got %v", err)
	}

	// modeAuto branches.
	eng.cfg.Mode = modeAuto
	eng.cfg.UserBrowserEnabled = true
	eng.cfg.HeadlessEnabled = true
	extOK = true
	if m, err := eng.resolveBackend(context.Background()); err != nil || m != modeUser {
		t.Fatalf("auto with healthy ext should choose modeUser, got (%q, %v)", m, err)
	}
	extOK = false
	if m, err := eng.resolveBackend(context.Background()); err != nil || m != modeHeadless {
		t.Fatalf("auto with unhealthy ext should fallback to modeHeadless, got (%q, %v)", m, err)
	}
	eng.cfg.HeadlessEnabled = false
	if m, err := eng.resolveBackend(context.Background()); err != nil || m != modeUser {
		t.Fatalf("auto with only user enabled should choose modeUser even if offline, got (%q, %v)", m, err)
	}
	eng.cfg.UserBrowserEnabled = false
	if _, err := eng.resolveBackend(context.Background()); err == nil || !strings.Contains(err.Error(), "browser_disabled") {
		t.Fatalf("auto with both disabled should return browser_disabled, got %v", err)
	}
}

func TestExecuteAllHeadlessAndUserActions(t *testing.T) {
	var (
		tabsResp    []TabInfo
		listStatus  = http.StatusOK
		openStatus  = http.StatusOK
		wsMode      = "normal" // normal | raw_snapshot | cdp_error | non_string_eval
		lastCDPReq  map[string]any
		extStatus   = http.StatusOK
		extRespBody = `{"ok":true,"from":"ext"}`
	)

	var cdpSrv *httptest.Server
	cdpSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/json/version":
			_ = json.NewEncoder(w).Encode(map[string]any{"Browser": "HeadlessChrome/132"})
		case "/json/list":
			if listStatus != http.StatusOK {
				w.WriteHeader(listStatus)
				return
			}
			_ = json.NewEncoder(w).Encode(tabsResp)
		case "/json/new":
			if openStatus != http.StatusOK {
				w.WriteHeader(openStatus)
				return
			}
			_ = json.NewEncoder(w).Encode(TabInfo{ID: "opened-1", Title: "New", URL: "https://allowed.example.com", Type: "page"})
		case "/devtools/page/1":
			hj := w.(http.Hijacker)
			conn, rw, err := hj.Hijack()
			if err != nil {
				return
			}
			defer conn.Close()
			accept := computeWSAccept(r.Header.Get("Sec-WebSocket-Key"))
			_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + accept + "\r\n\r\n")
			_ = rw.Flush()
			_, payload := readClientFrame(t, bufio.NewReader(conn))
			var req map[string]any
			_ = json.Unmarshal(payload, &req)
			lastCDPReq = req
			method, _ := req["method"].(string)
			params, _ := req["params"].(map[string]any)

			if wsMode == "cdp_error" {
				_, _ = conn.Write(encodeServerFrame(0x1, []byte(`{"id":1,"error":{"code":-32000,"message":"cdp boom"}}`), false))
				return
			}

			var result any
			switch method {
			case "Page.navigate":
				result = map[string]any{"frameId": "f1"}
			case "Input.dispatchKeyEvent":
				result = map[string]any{}
			case "Page.captureScreenshot":
				result = map[string]any{"data": "iVBORw0KGgo="}
			case "Runtime.evaluate":
				expr, _ := params["expression"].(string)
				switch {
				case strings.Contains(expr, "document.readyState"):
					current := "https://allowed.example.com/app"
					if wsMode == "private" {
						current = ""
					}
					result = map[string]any{"result": map[string]any{"value": current}}
				case wsMode == "raw_snapshot":
					result = map[string]any{"result": map[string]any{"value": "not-json-snapshot"}}
				case wsMode == "non_string_eval":
					result = map[string]any{"result": map[string]any{"value": map[string]any{"count": 42}}}
				case strings.Contains(expr, "querySelectorAll"):
					b, _ := json.Marshal(PageSnapshot{URL: "https://allowed.example.com", Title: "Allowed", Elements: []SnapshotElement{{Index: 1, Tag: "a", Text: "Docs"}}})
					result = map[string]any{"result": map[string]any{"value": string(b)}}
				case strings.Contains(expr, ".click()"):
					result = map[string]any{"result": map[string]any{"value": "clicked"}}
				case strings.Contains(expr, "new Event('input'"):
					result = map[string]any{"result": map[string]any{"value": "typed"}}
				case strings.Contains(expr, "new Event('change'"):
					result = map[string]any{"result": map[string]any{"value": "selected"}}
				case strings.Contains(expr, "window.scrollBy"):
					result = map[string]any{"result": map[string]any{"value": "500"}}
				case strings.Contains(expr, "innerText"):
					result = map[string]any{"result": map[string]any{"value": "Page Body Text"}}
				default:
					result = map[string]any{"result": map[string]any{"value": "eval-ok"}}
				}
			}
			respBytes, _ := json.Marshal(map[string]any{"id": 1, "result": result})
			_, _ = conn.Write(encodeServerFrame(0x1, respBytes, false))
		default:
			http.NotFound(w, r)
		}
	}))
	defer cdpSrv.Close()

	extSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(extStatus)
		_, _ = w.Write([]byte(extRespBody))
	}))
	defer extSrv.Close()

	wsURL := "ws://" + strings.TrimPrefix(cdpSrv.URL, "http://") + "/devtools/page/1"
	tabsResp = []TabInfo{
		{ID: "tab-1", Title: "Allowed", URL: "https://allowed.example.com/app", Type: "page", WSDebuggerID: wsURL},
		{ID: "tab-no-ws", Title: "NoWS", URL: "https://allowed.example.com/nows", Type: "page", WSDebuggerID: ""},
		{ID: "tab-denied", Title: "Denied", URL: "https://denied.example.com/secret", Type: "page", WSDebuggerID: wsURL},
		{ID: "tab-blank", Title: "Blank", URL: "about:blank", Type: "page", WSDebuggerID: wsURL},
	}

	eng := newTestEngine(t)
	eng.client = cdpSrv.Client()
	eng.applyConfig(map[string]any{
		"mode":                 "headless",
		"extension_bridge_url": extSrv.URL,
		"cdp_endpoint":         cdpSrv.URL,
		"allowed_origins":      "https://allowed.example.com",
		"denied_origins":       "https://denied.example.com",
	})

	for _, action := range []string{"click", "scroll", "navigate", "screenshot"} {
		reply, err := eng.activity(context.Background(), map[string]any{"action": action, "url": "https://allowed.example.com/app", "tab_id": "tab-1", "capture": true})
		if err != nil || reply.Image == "" || reply.Paused || reply.TabID != "tab-1" {
			t.Fatalf("%s preview: %+v %v", action, reply, err)
		}
	}
	for _, id := range []string{"", "absent", "tab-denied"} {
		reply, err := eng.activity(context.Background(), map[string]any{"action": "screenshot", "tab_id": id, "capture": true})
		if err == nil && !reply.Paused || reply.Image != "" {
			t.Fatalf("unscoped capture: %q", id)
		}
	}
	wsMode = "private"
	hidden, err := eng.activity(context.Background(), map[string]any{"action": "screenshot", "tab_id": "tab-1", "capture": true})
	if err != nil || !hidden.Paused || hidden.Image != "" {
		t.Fatal("private document returned a frame")
	}
	wsMode = "normal"

	// 1. status action works even with nil params.
	stRes, err := eng.Execute(context.Background(), "status", nil)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if _, ok := stRes.(BrowserStatus); !ok {
		t.Fatalf("expected BrowserStatus, got %T", stRes)
	}

	// 2. tabs action.
	tabsRes, err := eng.Execute(context.Background(), "tabs", nil)
	if err != nil || len(tabsRes.(map[string]any)["tabs"].([]TabInfo)) != 4 {
		t.Fatalf("tabs failed: %+v (%v)", tabsRes, err)
	}

	// 3. open action (allowed, blocked, HTTP error).
	openRes, err := eng.Execute(context.Background(), "open", map[string]any{"url": "https://allowed.example.com/new"})
	if err != nil || openRes.(map[string]any)["tab"].(TabInfo).ID != "opened-1" {
		t.Fatalf("open failed: %+v (%v)", openRes, err)
	}
	if _, err := eng.Execute(context.Background(), "open", map[string]any{"url": "https://denied.example.com/x"}); err == nil {
		t.Fatal("expected blocked open for denied origin")
	}
	openStatus = http.StatusInternalServerError
	if _, err := eng.Execute(context.Background(), "open", map[string]any{"url": "https://allowed.example.com/err"}); err == nil {
		t.Fatal("expected open error on HTTP 500")
	}
	openStatus = http.StatusOK

	// 4. All CDP actions: navigate, snapshot, click, type, select, scroll (default & custom), key, read, eval, screenshot.
	if res, err := eng.Execute(context.Background(), "navigate", map[string]any{"url": "https://allowed.example.com/p2"}); err != nil || res.(map[string]any)["transport"] != "headless" {
		t.Fatalf("navigate failed: %+v (%v)", res, err)
	}
	if res, err := eng.Execute(context.Background(), "snapshot", nil); err != nil || len(res.(map[string]any)["snapshot"].(PageSnapshot).Elements) != 1 {
		t.Fatalf("snapshot failed: %+v (%v)", res, err)
	}
	wsMode = "raw_snapshot"
	if res, err := eng.Execute(context.Background(), "snapshot", nil); err != nil || res.(map[string]any)["raw"] != "not-json-snapshot" {
		t.Fatalf("raw snapshot fallback failed: %+v (%v)", res, err)
	}
	wsMode = "normal"

	if res, err := eng.Execute(context.Background(), "click", map[string]any{"index": 2}); err != nil || res.(map[string]any)["status"] != "clicked" {
		t.Fatalf("click with int index failed: %+v (%v)", res, err)
	}
	if res, err := eng.Execute(context.Background(), "type", map[string]any{"index": float64(1), "text": `hello "world"`}); err != nil || res.(map[string]any)["status"] != "typed" {
		t.Fatalf("type failed: %+v (%v)", res, err)
	}
	if expr := lastCDPReq["params"].(map[string]any)["expression"].(string); !strings.Contains(expr, `\"world\"`) {
		t.Fatalf("expected JSON-escaped text in type expression, got %s", expr)
	}
	if res, err := eng.Execute(context.Background(), "select", map[string]any{"index": 3, "value": "opt-a"}); err != nil || res.(map[string]any)["status"] != "selected" {
		t.Fatalf("select failed: %+v (%v)", res, err)
	}
	if res, err := eng.Execute(context.Background(), "scroll", nil); err != nil || res.(map[string]any)["scroll_y"] != "500" {
		t.Fatalf("default scroll failed: %+v (%v)", res, err)
	}
	if expr := lastCDPReq["params"].(map[string]any)["expression"].(string); !strings.Contains(expr, "scrollBy(0, 500)") {
		t.Fatalf("expected default delta_y=500, got %s", expr)
	}
	if _, err := eng.Execute(context.Background(), "scroll", map[string]any{"delta_y": -250}); err != nil {
		t.Fatalf("custom scroll failed: %v", err)
	}
	if expr := lastCDPReq["params"].(map[string]any)["expression"].(string); !strings.Contains(expr, "scrollBy(0, -250)") {
		t.Fatalf("expected custom delta_y=-250, got %s", expr)
	}
	if res, err := eng.Execute(context.Background(), "key", map[string]any{"key": "Enter"}); err != nil || res.(map[string]any)["key"] != "Enter" {
		t.Fatalf("key failed: %+v (%v)", res, err)
	}
	if res, err := eng.Execute(context.Background(), "read", nil); err != nil || res.(map[string]any)["text"] != "Page Body Text" {
		t.Fatalf("read failed: %+v (%v)", res, err)
	}
	if res, err := eng.Execute(context.Background(), "eval", map[string]any{"expression": "1+1"}); err != nil || res.(map[string]any)["value"] != "eval-ok" {
		t.Fatalf("eval string failed: %+v (%v)", res, err)
	}
	wsMode = "non_string_eval"
	if res, err := eng.Execute(context.Background(), "eval", map[string]any{"expression": "({count:42})"}); err != nil || res.(map[string]any)["value"] != `{"count":42}` {
		t.Fatalf("eval non-string JSON failed: %+v (%v)", res, err)
	}
	wsMode = "normal"

	if res, err := eng.Execute(context.Background(), "screenshot", nil); err != nil || !strings.Contains(string(res.(map[string]any)["screenshot"].(json.RawMessage)), "iVBORw0KGgo=") {
		t.Fatalf("screenshot failed: %+v (%v)", res, err)
	}

	// Unsupported action.
	if _, err := eng.Execute(context.Background(), "unsupported_act", nil); err == nil || !strings.Contains(err.Error(), "unsupported browser action") {
		t.Fatalf("expected unsupported action error, got %v", err)
	}

	// CDP error during snapshot.
	wsMode = "cdp_error"
	if _, err := eng.Execute(context.Background(), "snapshot", nil); err == nil || !strings.Contains(err.Error(), "cdp boom") {
		t.Fatalf("expected CDP error, got %v", err)
	}
	wsMode = "normal"

	// 5. resolveTabWS and tab-URL origin enforcement edge cases.
	if _, err := eng.Execute(context.Background(), "read", map[string]any{"tab_id": "missing-tab"}); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("expected tab not found error, got %v", err)
	}
	if _, err := eng.Execute(context.Background(), "read", map[string]any{"tab_id": "tab-no-ws"}); err == nil || !strings.Contains(err.Error(), "no webSocketDebuggerUrl") {
		t.Fatalf("expected missing webSocketDebuggerUrl error, got %v", err)
	}
	if _, err := eng.Execute(context.Background(), "read", map[string]any{"tab_id": "tab-denied"}); err == nil || !strings.Contains(err.Error(), "origin_denied") {
		t.Fatalf("expected read on denied tab URL to be blocked, got %v", err)
	}
	if _, err := eng.Execute(context.Background(), "read", map[string]any{"tab_id": "tab-blank"}); err != nil {
		t.Fatalf("expected read on about:blank tab to succeed, got %v", err)
	}

	// Empty tabs list & ListTabs HTTP failure.
	origTabs := tabsResp
	tabsResp = nil
	if _, err := eng.Execute(context.Background(), "read", nil); err == nil || !strings.Contains(err.Error(), "no open browser tabs") {
		t.Fatalf("expected no open browser tabs error, got %v", err)
	}
	listStatus = http.StatusInternalServerError
	if _, err := eng.Execute(context.Background(), "tabs", nil); err == nil {
		t.Fatal("expected tabs error on HTTP 500")
	}
	if _, err := eng.Execute(context.Background(), "read", nil); err == nil {
		t.Fatal("expected resolveTabWS error on ListTabs HTTP 500")
	}
	listStatus = http.StatusOK
	tabsResp = origTabs

	// 6. Extension bridge (modeUser) success & error paths.
	eng.applyConfig(map[string]any{"mode": "user"})
	if res, err := eng.Execute(context.Background(), "tabs", nil); err != nil || res.(map[string]any)["transport"] != "user" {
		t.Fatalf("user mode tabs failed: %+v (%v)", res, err)
	}
	extStatus = http.StatusBadGateway
	extRespBody = "extension disconnected"
	if _, err := eng.Execute(context.Background(), "tabs", nil); err == nil || !strings.Contains(err.Error(), "extension bridge HTTP 502") {
		t.Fatalf("expected extension bridge HTTP 502 error, got %v", err)
	}
	// callExtensionBridge direct checks: empty body, nil out, invalid JSON, bad URL.
	extStatus = http.StatusOK
	extRespBody = ""
	if err := eng.callExtensionBridge(context.Background(), "ping", nil, nil); err != nil {
		t.Fatalf("callExtensionBridge empty body: %v", err)
	}
	extRespBody = "{not-json"
	var dummy map[string]any
	if err := eng.callExtensionBridge(context.Background(), "ping", nil, &dummy); err == nil {
		t.Fatal("expected JSON unmarshal error from callExtensionBridge")
	}
	eng.cfg.ExtensionURL = "http://[::1"
	if err := eng.callExtensionBridge(context.Background(), "ping", nil, nil); err == nil {
		t.Fatal("expected URL error from callExtensionBridge")
	}

	// Execute when both backends disabled.
	eng.SetUserBrowserEnabled(false)
	eng.SetHeadlessEnabled(false)
	if _, err := eng.Execute(context.Background(), "tabs", nil); err == nil || !strings.Contains(err.Error(), "browser_disabled") {
		t.Fatalf("expected browser_disabled, got %v", err)
	}

	// intParam fallback case.
	if got := intParam(map[string]any{"k": "not-an-int"}, "k"); got != 0 {
		t.Fatalf("expected intParam default 0, got %d", got)
	}
}

func TestDiagnosticsSelfTestNativeWrappersAndHeadless(t *testing.T) {
	// Mock CDP server where /json/version is 200 and /json/list status is configurable.
	listStatus := http.StatusOK
	cdpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/json/version":
			_ = json.NewEncoder(w).Encode(map[string]any{"Browser": "HeadlessChrome/132"})
		case "/json/list":
			if listStatus != http.StatusOK {
				w.WriteHeader(listStatus)
				return
			}
			_ = json.NewEncoder(w).Encode([]TabInfo{{ID: "t1", Title: "Tab1", URL: "https://example.com", Type: "page"}})
		}
	}))
	defer cdpSrv.Close()

	eng := newTestEngine(t)
	eng.client = cdpSrv.Client()
	eng.cfg.CDPEndpoint = cdpSrv.URL
	eng.cfg.ExtensionURL = "http://127.0.0.1:1" // unreachable

	// CurrentStatus triggers initial RefreshStatus then caches.
	st1 := eng.CurrentStatus(context.Background())
	if !st1.HeadlessReady {
		t.Fatalf("expected HeadlessReady=true from mock CDP, got %+v", st1)
	}
	st2 := eng.CurrentStatus(context.Background())
	if !st2.CheckedAt.Equal(st1.CheckedAt) {
		t.Fatal("expected second CurrentStatus call to return cached status")
	}

	// RunSelfTest: registered native host + CDP /json/list error -> "无头 CDP 端点就绪 ✓".
	if _, err := eng.RegisterNativeHost(context.Background()); err != nil {
		t.Fatalf("RegisterNativeHost: %v", err)
	}
	listStatus = http.StatusInternalServerError
	ok, summary := eng.RunSelfTest(context.Background())
	if !ok || !strings.Contains(summary, "原生主机已注册") || !strings.Contains(summary, "无头 CDP 端点就绪") {
		t.Fatalf("unexpected RunSelfTest summary (list error): ok=%v summary=%q", ok, summary)
	}
	listStatus = http.StatusOK

	// RunSelfTest: no extension, no native host, no CDP, local Chromium found (with nonexistent path so Start fails cleanly without launching any process).
	eng2 := newTestEngine(t)
	eng2.cfg.ExtensionURL = ""
	eng2.cfg.CDPEndpoint = ""
	eng2.headless = &managedHeadless{
		detectFn: func() BrowserBinaryInfo {
			return BrowserBinaryInfo{Found: true, Name: "TestChrome", Path: filepath.Join(t.TempDir(), "does-not-exist-chrome")}
		},
	}
	ok, summary = eng2.RunSelfTest(context.Background())
	if ok || !strings.Contains(summary, "未注册原生主机") || !strings.Contains(summary, "检测到 TestChrome") {
		t.Fatalf("unexpected RunSelfTest summary (detected but failed start): ok=%v summary=%q", ok, summary)
	}

	// RunSelfTest: no local Chromium and no endpoint -> "未检测到本机 Chromium".
	eng2.headless = &managedHeadless{detectFn: func() BrowserBinaryInfo { return BrowserBinaryInfo{} }}
	ok, summary = eng2.RunSelfTest(context.Background())
	if ok || !strings.Contains(summary, "未检测到本机 Chromium") {
		t.Fatalf("unexpected RunSelfTest summary (no chromium): ok=%v summary=%q", ok, summary)
	}

	// ensureHeadlessEndpoint branches.
	// 1) Managed headless running & healthy.
	eng2.headless.running = true
	eng2.headless.endpoint = cdpSrv.URL
	eng2.client = cdpSrv.Client()
	if ep, err := eng2.ensureHeadlessEndpoint(context.Background()); err != nil || ep != cdpSrv.URL {
		t.Fatalf("expected running managed endpoint, got (%q, %v)", ep, err)
	}
	// eng.cdp also picks up managed running endpoint.
	if c := eng2.cdp(context.Background()); c.endpoint != cdpSrv.URL {
		t.Fatalf("expected cdp() to pick managed running endpoint, got %q", c.endpoint)
	}
	// RefreshStatus reflects managed headless running.
	stManaged := eng2.RefreshStatus(context.Background())
	if !stManaged.ManagedHeadless || stManaged.ActiveCDPEndpoint != cdpSrv.URL {
		t.Fatalf("expected ManagedHeadless=true in status, got %+v", stManaged)
	}
	eng2.headless.Stop()

	// 2) Configured CDPEndpoint unhealthy & no local Chromium -> returns configured fallback.
	eng2.cfg.CDPEndpoint = "http://127.0.0.1:1"
	if ep, err := eng2.ensureHeadlessEndpoint(context.Background()); err != nil || ep != "http://127.0.0.1:1" {
		t.Fatalf("expected fallback cfgEP, got (%q, %v)", ep, err)
	}

	// 3) Empty CDPEndpoint & nil headless -> error.
	eng2.cfg.CDPEndpoint = ""
	eng2.headless = nil
	if _, err := eng2.ensureHeadlessEndpoint(context.Background()); err == nil {
		t.Fatal("expected error when no headless endpoint available")
	}

	// RegisterNativeHost & OpenExtensionFolder wrappers (success, error, nil manager).
	dir, err := eng.OpenExtensionFolder(context.Background())
	if err != nil || dir == "" {
		t.Fatalf("OpenExtensionFolder: dir=%q err=%v", dir, err)
	}
	eng.nativeHost.openFolderFn = func(_ context.Context, _ string) error { return errors.New("finder blocked") }
	if _, err := eng.OpenExtensionFolder(context.Background()); err == nil || !strings.Contains(err.Error(), "finder blocked") {
		t.Fatalf("expected openFolder error, got %v", err)
	}
	eng.nativeHost.exePathFn = func() (string, error) { return "", errors.New("exe missing") }
	if _, err := eng.RegisterNativeHost(context.Background()); err == nil || !strings.Contains(err.Error(), "exe missing") {
		t.Fatalf("expected RegisterNativeHost error, got %v", err)
	}
	eng.nativeHost = nil
	if _, err := eng.RegisterNativeHost(context.Background()); err == nil {
		t.Fatal("expected error with nil nativeHost")
	}
	if _, err := eng.OpenExtensionFolder(context.Background()); err == nil {
		t.Fatal("expected error with nil nativeHost")
	}
}

func TestHeadlessHelpersProbeDetectAndLifecycle(t *testing.T) {
	// probeCDPEndpoint: empty URL, malformed URL, /json/version OK, /json/list fallback, both failing.
	versionStatus := http.StatusOK
	listStatus := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/json/version":
			w.WriteHeader(versionStatus)
		case "/json/list":
			w.WriteHeader(listStatus)
		}
	}))
	defer srv.Close()

	if probeCDPEndpoint(context.Background(), srv.Client(), "   ") {
		t.Fatal("expected empty URL probe false")
	}
	if probeCDPEndpoint(context.Background(), srv.Client(), "http://[::1") {
		t.Fatal("expected malformed URL probe false")
	}
	if !probeCDPEndpoint(context.Background(), srv.Client(), srv.URL+"/") {
		t.Fatal("expected /json/version 200 probe true")
	}
	versionStatus = http.StatusInternalServerError
	if !probeCDPEndpoint(context.Background(), srv.Client(), srv.URL) {
		t.Fatal("expected /json/list fallback 200 probe true")
	}
	listStatus = http.StatusNotFound
	if probeCDPEndpoint(context.Background(), srv.Client(), srv.URL) {
		t.Fatal("expected probe false when both endpoints fail")
	}

	// managedHeadless.Detect with nil detectFn and Start/Stop edge cases.
	var nilDetect managedHeadless
	if nilDetect.Detect().Found {
		t.Fatal("expected zero BrowserBinaryInfo when detectFn is nil")
	}
	if _, err := nilDetect.Start(context.Background(), srv.Client()); err == nil || !strings.Contains(err.Error(), "no local Chrome") {
		t.Fatalf("expected no local Chrome error, got %v", err)
	}

	// Start returns existing endpoint immediately when already running & healthy.
	versionStatus = http.StatusOK
	mh := &managedHeadless{
		running:    true,
		endpoint:   srv.URL,
		profileDir: t.TempDir(),
		detectFn:   func() BrowserBinaryInfo { return BrowserBinaryInfo{} },
	}
	if ep, err := mh.Start(context.Background(), srv.Client()); err != nil || ep != srv.URL {
		t.Fatalf("expected already-running endpoint, got (%q, %v)", ep, err)
	}
	prof := mh.profileDir
	mh.Stop()
	if _, ok := mh.RunningEndpoint(); ok {
		t.Fatal("expected Stopped managedHeadless to report not running")
	}
	if _, err := os.Stat(prof); !os.IsNotExist(err) {
		t.Fatalf("expected Stop to remove profileDir %q", prof)
	}

	// detectLocalChromium via MYCODE_CHROMIUM_PATH, Windows env dirs, and Linux PATH (100% hermetic).
	fakeBin := filepath.Join(t.TempDir(), "fake-chromium")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("write fake binary: %v", err)
	}
	t.Setenv("MYCODE_CHROMIUM_PATH", fakeBin)
	info := detectLocalChromium("linux")
	if !info.Found || info.Path != fakeBin || info.Name != "Chromium" {
		t.Fatalf("expected MYCODE_CHROMIUM_PATH match, got %+v", info)
	}

	// Windows candidate path detection with temp LOCALAPPDATA.
	t.Setenv("MYCODE_CHROMIUM_PATH", "")
	winBase := t.TempDir()
	winChrome := filepath.Join(winBase, `Google\Chrome\Application\chrome.exe`)
	if err := os.MkdirAll(filepath.Dir(winChrome), 0o755); err != nil {
		t.Fatalf("mkdir winChrome: %v", err)
	}
	if err := os.WriteFile(winChrome, []byte("MZ"), 0o644); err != nil {
		t.Fatalf("write winChrome: %v", err)
	}
	t.Setenv("PROGRAMFILES", "")
	t.Setenv("PROGRAMFILES(X86)", "")
	t.Setenv("LOCALAPPDATA", winBase)
	winInfo := detectLocalChromium("windows")
	if !winInfo.Found || winInfo.Name != "Chrome" {
		t.Fatalf("expected Windows Chrome detection, got %+v", winInfo)
	}

	// Linux PATH detection (found vs not found).
	linuxBinDir := t.TempDir()
	linuxBin := filepath.Join(linuxBinDir, "chromium")
	if err := os.WriteFile(linuxBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("write linux chromium: %v", err)
	}
	t.Setenv("PATH", linuxBinDir)
	linuxInfo := detectLocalChromium("linux")
	if !linuxInfo.Found || linuxInfo.Name != "Chromium" {
		t.Fatalf("expected Linux PATH Chromium detection, got %+v", linuxInfo)
	}
	t.Setenv("PATH", t.TempDir())
	if none := detectLocalChromium("linux"); none.Found {
		t.Fatalf("expected not found with empty PATH, got %+v", none)
	}

	// Darwin branch executes without panic regardless of host browser installation.
	_ = detectLocalChromium("darwin")
	_ = newManagedHeadless().Detect()
}
