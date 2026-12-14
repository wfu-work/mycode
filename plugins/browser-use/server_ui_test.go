package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/plugintest"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

func TestUIHelpersAndViewRenderingBranches(t *testing.T) {
	if boolZhEn(true) != "已开启" || boolZhEn(false) != "已关闭" {
		t.Fatalf("boolZhEn mismatch")
	}
	if boolEn(true) != "On" || boolEn(false) != "Off" {
		t.Fatalf("boolEn mismatch")
	}
	if got := firstNonEmptyStr("", "   ", "  My Tab  ", "other"); got != "My Tab" {
		t.Fatalf("firstNonEmptyStr = %q, want 'My Tab'", got)
	}
	if got := firstNonEmptyStr("", "   "); got != "" {
		t.Fatalf("firstNonEmptyStr empty = %q, want ''", got)
	}

	serialize := func(resp *sdui.UIResponse) string {
		raw, err := json.Marshal(resp)
		if err != nil {
			t.Fatalf("marshal UIResponse: %v", err)
		}
		return string(raw)
	}

	// 1. Inspector states: ExtensionConnected, HeadlessReady, Setup Needed.
	eng := newTestEngine(t)
	eng.hasStatus = true
	eng.cfg.OriginPolicies = map[string]originPolicy{
		"https://allow.example.com": policyAllow,
		"https://deny.example.com":  policyDeny,
	}

	eng.lastStatus = BrowserStatus{ExtensionConnected: true, AutoAllowSites: true}
	if s := serialize(renderBrowserView(context.Background(), sdui.ViewRequest{ViewID: "inspector:browser_panel", Kind: "inspector"}, eng)); !strings.Contains(s, "Extension Live") || !strings.Contains(s, "ALLOW") || !strings.Contains(s, "DENY") {
		t.Fatalf("inspector ExtensionConnected render mismatch: %s", s)
	}

	eng.lastStatus = BrowserStatus{ExtensionConnected: false, HeadlessReady: true}
	if s := serialize(renderBrowserView(context.Background(), sdui.ViewRequest{ViewID: "inspector:browser_panel"}, eng)); !strings.Contains(s, "Headless Ready") {
		t.Fatalf("inspector HeadlessReady render mismatch: %s", s)
	}

	eng.lastStatus = BrowserStatus{ExtensionConnected: false, HeadlessReady: false}
	if s := serialize(renderBrowserView(context.Background(), sdui.ViewRequest{Kind: "inspector"}, eng)); !strings.Contains(s, "Setup Needed") {
		t.Fatalf("inspector Setup Needed render mismatch: %s", s)
	}

	// 2. Settings + Page states covering badges, headless subtitles, policies, defaultPolicy, audit tones, self-test, tabs cap (>6), and KPI combinations.
	eng.cfg.OriginPolicies = map[string]originPolicy{} // empty rules -> EmptyState
	eng.cfg.DefaultPolicy = policyAllow
	eng.lastSelfTest = "All checks ok"
	eng.lastTestOK = true
	eng.lastTestAt = time.Now().UTC()
	eng.lastTabs = []TabInfo{
		{ID: "1", Title: "", URL: "https://t1.example.com"},
		{ID: "2", Title: "T2", URL: "https://t2.example.com"},
		{ID: "3", Title: "T3", URL: "https://t3.example.com"},
		{ID: "4", Title: "T4", URL: "https://t4.example.com"},
		{ID: "5", Title: "T5", URL: "https://t5.example.com"},
		{ID: "6", Title: "T6", URL: "https://t6.example.com"},
		{ID: "7", Title: "T7-truncated", URL: "https://t7.example.com"},
	}
	eng.recordAudit("headless", "navigate", "https://a.example.com", "ok", "")
	eng.recordAudit("diag", "self_test", "", "warn", "")
	eng.recordAudit("headless", "open", "https://bad.example.com", "blocked", "")
	eng.recordAudit("user", "click", "https://a.example.com", "error", "")

	// ManagedHeadless + ExtensionConnected + empty ExtensionDir fallback.
	eng.lastStatus = BrowserStatus{
		UserBrowserEnabled: true,
		HeadlessEnabled:    true,
		ExtensionConnected: true,
		ManagedHeadless:    true,
		HeadlessReady:      true,
		ActiveCDPEndpoint:  "http://127.0.0.1:9222",
		NativeHost:         NativeHostStatus{Registered: true, Browsers: []string{"Chrome", "Arc"}, ExtensionDir: ""},
	}
	settingsJSON := serialize(renderBrowserView(context.Background(), sdui.ViewRequest{ViewID: "settings:browser_settings", Kind: "settings"}, eng))
	for _, want := range []string{
		"Extension connected",
		"Managed instance active",
		"Stop Managed Headless",
		"No custom site rules yet",
		"(untitled)",
		"Healthy",
		"Open Workbench",
		"~/Library/Application Support/MyCode/browser-extension",
	} {
		if !strings.Contains(settingsJSON, want) {
			t.Fatalf("settings render missing %q", want)
		}
	}
	if strings.Contains(settingsJSON, "T7-truncated") {
		t.Fatal("expected tabs table to cap at 6 rows")
	}

	// Page view combinations for modeVal, hostKpiVal, cardBadge, headlessSub, DefaultPolicy=deny, selfTestOK=false.
	eng.cfg.DefaultPolicy = policyDeny
	eng.lastTestOK = false
	eng.lastStatus = BrowserStatus{
		UserBrowserEnabled: true,
		HeadlessEnabled:    false,
		ExtensionConnected: false,
		HeadlessReady:      true,
		ActiveCDPEndpoint:  "http://127.0.0.1:9222",
		NativeHost:         NativeHostStatus{Registered: true, Browsers: []string{"Chrome"}},
	}
	page1 := serialize(renderBrowserView(context.Background(), sdui.ViewRequest{ViewID: "page:browser", Kind: "page", Route: "browser"}, eng))
	for _, want := range []string{"Extension Only", "1 Browsers", "Connected to external headless Chromium", "Needs setup"} {
		if !strings.Contains(page1, want) {
			t.Fatalf("page1 render missing %q", want)
		}
	}

	eng.lastStatus = BrowserStatus{
		UserBrowserEnabled: false,
		HeadlessEnabled:    true,
		HeadlessReady:      true,
		LocalChromium:      BrowserBinaryInfo{Found: true, Name: "Brave"},
		NativeHost:         NativeHostStatus{Registered: true, Browsers: []string{"Brave"}},
	}
	page2 := serialize(renderBrowserView(context.Background(), sdui.ViewRequest{Kind: "page"}, eng))
	for _, want := range []string{"Headless Only", "Headless ready · Awaiting extension", "Brave ready"} {
		if !strings.Contains(page2, want) {
			t.Fatalf("page2 render missing %q", want)
		}
	}

	eng.lastStatus = BrowserStatus{
		UserBrowserEnabled: false,
		HeadlessEnabled:    false,
		HeadlessReady:      false,
	}
	page3 := serialize(renderBrowserView(context.Background(), sdui.ViewRequest{Kind: "page"}, eng))
	for _, want := range []string{"Disabled", "Unregistered", "Extension not installed", "No local Chromium detected"} {
		if !strings.Contains(page3, want) {
			t.Fatalf("page3 render missing %q", want)
		}
	}
}

func TestBuildServerRPCsComposerAndAllSDUIEvents(t *testing.T) {
	// Verify buildServer attaches srv.Host() when eng.kv == nil.
	unattached := newTestEngine(t)
	_ = buildServer(bytes.NewReader(nil), io.Discard, unattached)
	if unattached.kv == nil {
		t.Fatal("expected buildServer to attach srv.Host() when eng.kv is nil")
	}

	// Mock extension bridge + mock CDP server.
	extOnline := false
	extSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			if !extOnline {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusOK)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "via": "ext"})
	}))
	defer extSrv.Close()

	cdpOnline := true
	var cdpSrv *httptest.Server
	cdpSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !cdpOnline {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		switch r.URL.Path {
		case "/json/version":
			_ = json.NewEncoder(w).Encode(map[string]any{"Browser": "HeadlessChrome/132"})
		case "/json/list":
			wsURL := "ws://" + strings.TrimPrefix(cdpSrv.URL, "http://") + "/devtools/page/1"
			_ = json.NewEncoder(w).Encode([]TabInfo{{ID: "tab-1", Title: "App", URL: "https://app.example.com", Type: "page", WSDebuggerID: wsURL}})
		case "/json/new":
			_ = json.NewEncoder(w).Encode(TabInfo{ID: "tab-2", Title: "Opened", URL: "https://app.example.com/new", Type: "page"})
		case "/devtools/page/1":
			serveMockCDPWebSocket(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer cdpSrv.Close()

	eng := newTestEngine(t)
	kv := &memKV{}
	eng.AttachKV(kv)
	eng.client = cdpSrv.Client()
	eng.applyConfig(map[string]any{
		"mode":                 "auto",
		"extension_bridge_url": extSrv.URL,
		"cdp_endpoint":         cdpSrv.URL,
		"allowed_origins":      "https://app.example.com",
	})

	// Do NOT clear OnInit so buildServer's OnInit runs during StartPipeHarness!
	h := plugintest.StartPipeHarness(t, pluginID, func(in io.Reader, out io.Writer) *sidecar.Server {
		return buildServer(in, out, eng)
	})

	// 1. browser.* RPC tools.
	var resp map[string]any
	if err := h.Call("browser.status", map[string]any{}, &resp); err != nil {
		t.Fatalf("browser.status: %v", err)
	}
	if err := h.Call("browser.tabs", nil, &resp); err != nil {
		t.Fatalf("browser.tabs: %v", err)
	}
	if err := h.Call("browser.open", map[string]any{"url": "https://app.example.com/new"}, &resp); err != nil {
		t.Fatalf("browser.open: %v", err)
	}
	if err := h.Call("browser.read", map[string]any{}, &resp); err != nil {
		t.Fatalf("browser.read: %v", err)
	}

	// 2. browser.policy.set (valid, invalid JSON params, invalid origin) & browser.policy.list.
	if err := h.Call("browser.policy.set", map[string]any{"origin": "https://extra.example.com", "policy": "allow"}, &resp); err != nil {
		t.Fatalf("browser.policy.set: %v", err)
	}
	if err := h.Call("browser.policy.set", "not-an-object", &resp); err == nil {
		t.Fatal("expected invalid params error for browser.policy.set")
	}
	if err := h.Call("browser.policy.set", map[string]any{"origin": "file:///etc/passwd", "policy": "allow"}, &resp); err == nil {
		t.Fatal("expected invalid origin error for browser.policy.set")
	}
	var polList struct {
		Policies map[string]originPolicy `json:"policies"`
	}
	if err := h.Call("browser.policy.list", map[string]any{}, &polList); err != nil || polList.Policies["https://extra.example.com"] != policyAllow {
		t.Fatalf("browser.policy.list mismatch: %+v (%v)", polList, err)
	}

	// 3. browser.settings.set (valid + invalid JSON params).
	var st BrowserStatus
	if err := h.Call("browser.settings.set", map[string]any{
		"user_browser_enabled":     true,
		"headless_browser_enabled": true,
		"auto_allow_sites":         true,
		"revoke_site":              "https://extra.example.com",
	}, &st); err != nil || !st.AutoAllowSites {
		t.Fatalf("browser.settings.set failed: %+v (%v)", st, err)
	}
	if _, exists := eng.ListOriginPolicies()["https://extra.example.com"]; exists {
		t.Fatal("expected revoke_site in browser.settings.set to delete origin")
	}
	if err := h.Call("browser.settings.set", "bad-json-type", &st); err == nil {
		t.Fatal("expected invalid params error for browser.settings.set")
	}

	// 4. browser.native_host.register, browser.extension.open_dir (ok & err), browser.self_test.
	var nhSt NativeHostStatus
	if err := h.Call("browser.native_host.register", map[string]any{}, &nhSt); err != nil || !nhSt.Registered {
		t.Fatalf("browser.native_host.register: %+v (%v)", nhSt, err)
	}
	if err := h.Call("browser.extension.open_dir", map[string]any{}, &resp); err != nil || resp["extension_dir"] == "" {
		t.Fatalf("browser.extension.open_dir: %+v (%v)", resp, err)
	}
	eng.nativeHost.openFolderFn = func(_ context.Context, _ string) error { return errors.New("open blocked") }
	if err := h.Call("browser.extension.open_dir", map[string]any{}, &resp); err == nil {
		t.Fatal("expected browser.extension.open_dir error")
	}
	eng.nativeHost.openFolderFn = func(_ context.Context, _ string) error { return nil }

	if err := h.Call("browser.self_test", map[string]any{}, &resp); err != nil || resp["ok"] != true {
		t.Fatalf("browser.self_test: %+v (%v)", resp, err)
	}

	// 5. Composer command handlers.
	for _, cmdName := range []string{"browser", "browser-use"} {
		var cmdResp sidecar.ComposerCommandInvokeResponse
		if err := h.Call("composer.invoke_command", sidecar.ComposerCommandInvokeRequest{Name: cmdName}, &cmdResp); err != nil || !cmdResp.Handled || cmdResp.OpenPluginTab == nil {
			t.Fatalf("composer %q failed: %+v (%v)", cmdName, cmdResp, err)
		}
	}
	var otherCmd sidecar.ComposerCommandInvokeResponse
	if err := h.Call("composer.invoke_command", sidecar.ComposerCommandInvokeRequest{Name: "other"}, &otherCmd); err != nil || otherCmd.Handled {
		t.Fatalf("expected unhandled for unknown composer command, got %+v (%v)", otherCmd, err)
	}

	// 6. All SDUI UI events across settings:, inspector:, and page: views.
	fire := func(viewID, actionID string, form map[string]any) sdui.UIResponse {
		t.Helper()
		var out sdui.UIResponse
		if err := h.Call("ui.handle_event", sdui.UIEvent{
			PluginID:   pluginID,
			ViewID:     viewID,
			ActionID:   actionID,
			FormValues: form,
		}, &out); err != nil {
			t.Fatalf("ui.handle_event(%s, %s): %v", viewID, actionID, err)
		}
		return out
	}

	// toggle_user_browser: disable -> enable offline (warning) -> enable online (success).
	r := fire("settings:browser_settings", "toggle_user_browser", map[string]any{"user_browser_enabled": false})
	if r.Toast == nil || r.Toast.Tone != sdui.ToneNeutral {
		t.Fatalf("expected neutral toast on disable user browser, got %+v", r.Toast)
	}
	r = fire("settings:browser_settings", "toggle_user_browser", nil) // flips back to true while ext offline
	if r.Toast == nil || r.Toast.Tone != sdui.ToneWarning {
		t.Fatalf("expected warning toast on enable user browser while offline, got %+v", r.Toast)
	}
	extOnline = true
	r = fire("settings:browser_settings", "toggle_user_browser", map[string]any{"user_browser_enabled": true})
	if r.Toast == nil || r.Toast.Tone != sdui.ToneSuccess {
		t.Fatalf("expected success toast on enable user browser while online, got %+v", r.Toast)
	}

	// toggle_headless_browser: disable -> enable.
	r = fire("settings:browser_settings", "toggle_headless_browser", map[string]any{"headless_browser_enabled": false})
	if r.Toast == nil || r.Toast.Tone != sdui.ToneNeutral {
		t.Fatalf("expected neutral toast on disable headless, got %+v", r.Toast)
	}
	r = fire("settings:browser_settings", "toggle_headless_browser", nil)
	if r.Toast == nil || r.Toast.Tone != sdui.ToneSuccess {
		t.Fatalf("expected success toast on enable headless, got %+v", r.Toast)
	}

	// toggle_auto_allow_sites: disable -> enable.
	r = fire("settings:browser_settings", "toggle_auto_allow_sites", map[string]any{"auto_allow_sites": false})
	if r.Toast == nil || r.Toast.Tone != sdui.ToneNeutral {
		t.Fatalf("expected neutral toast on disable auto-allow, got %+v", r.Toast)
	}
	r = fire("settings:browser_settings", "toggle_auto_allow_sites", nil)
	if r.Toast == nil || r.Toast.Tone != sdui.ToneSuccess {
		t.Fatalf("expected success toast on enable auto-allow, got %+v", r.Toast)
	}

	// refresh_status across all 3 readiness states + inspector view prefix.
	r = fire("inspector:browser_panel", "refresh_status", nil)
	if r.Toast == nil || r.Toast.Tone != sdui.ToneSuccess {
		t.Fatalf("expected success toast when ext online, got %+v", r.Toast)
	}
	extOnline = false
	r = fire("page:browser", "refresh_status", nil)
	if r.Toast == nil || r.Toast.Tone != sdui.ToneAccent {
		t.Fatalf("expected accent toast when headless ready, got %+v", r.Toast)
	}
	cdpOnline = false
	r = fire("settings:browser_settings", "refresh_status", nil)
	if r.Toast == nil || r.Toast.Tone != sdui.ToneWarning {
		t.Fatalf("expected warning toast when neither ready, got %+v", r.Toast)
	}
	// run_self_test notice (not ok) when extension offline and no CDP endpoint available.
	eng.mu.Lock()
	savedEP := eng.cfg.CDPEndpoint
	eng.cfg.CDPEndpoint = ""
	eng.mu.Unlock()
	r = fire("settings:browser_settings", "run_self_test", nil)
	if r.Toast == nil || r.Toast.Tone != sdui.ToneWarning {
		t.Fatalf("expected warning toast on failed self-test, got %+v", r.Toast)
	}
	eng.mu.Lock()
	eng.cfg.CDPEndpoint = savedEP
	eng.mu.Unlock()
	cdpOnline = true

	// open_extension_folder success & failure.
	r = fire("settings:browser_settings", "open_extension_folder", nil)
	if r.Toast == nil || r.Toast.Tone != sdui.ToneAccent {
		t.Fatalf("expected accent toast on open_extension_folder, got %+v", r.Toast)
	}
	eng.nativeHost.openFolderFn = func(_ context.Context, _ string) error { return errors.New("boom") }
	r = fire("settings:browser_settings", "open_extension_folder", nil)
	if r.Toast == nil || r.Toast.Tone != sdui.ToneDanger {
		t.Fatalf("expected danger toast on open_extension_folder failure, got %+v", r.Toast)
	}
	eng.nativeHost.openFolderFn = func(_ context.Context, _ string) error { return nil }

	// register_native_host success & failure.
	r = fire("settings:browser_settings", "register_native_host", nil)
	if r.Toast == nil || r.Toast.Tone != sdui.ToneSuccess {
		t.Fatalf("expected success toast on register_native_host, got %+v", r.Toast)
	}
	origExeFn := eng.nativeHost.exePathFn
	eng.nativeHost.exePathFn = func() (string, error) { return "", errors.New("no exe") }
	r = fire("settings:browser_settings", "register_native_host", nil)
	if r.Toast == nil || r.Toast.Tone != sdui.ToneDanger {
		t.Fatalf("expected danger toast on register_native_host failure, got %+v", r.Toast)
	}
	eng.nativeHost.exePathFn = origExeFn

	// allow_origin, deny_origin, revoke_origin (valid + invalid).
	r = fire("settings:browser_settings", "allow_origin", map[string]any{"origin": "github.com"})
	if r.Toast == nil || r.Toast.Tone != sdui.ToneSuccess {
		t.Fatalf("expected success toast on allow_origin, got %+v", r.Toast)
	}
	r = fire("settings:browser_settings", "allow_origin", map[string]any{"origin": "file:///etc/passwd"})
	if r.Toast == nil || r.Toast.Tone != sdui.ToneDanger {
		t.Fatalf("expected danger toast on invalid allow_origin, got %+v", r.Toast)
	}
	r = fire("settings:browser_settings", "deny_origin", map[string]any{"origin": "evil.example.com"})
	if r.Toast == nil || r.Toast.Tone != sdui.ToneWarning {
		t.Fatalf("expected warning toast on deny_origin, got %+v", r.Toast)
	}
	r = fire("settings:browser_settings", "deny_origin", map[string]any{"origin": "chrome://settings"})
	if r.Toast == nil || r.Toast.Tone != sdui.ToneDanger {
		t.Fatalf("expected danger toast on invalid deny_origin, got %+v", r.Toast)
	}
	r = fire("settings:browser_settings", "revoke_origin:https://github.com", nil)
	if r.Toast == nil || r.Toast.Tone != sdui.ToneNeutral {
		t.Fatalf("expected neutral toast on revoke_origin, got %+v", r.Toast)
	}
	r = fire("settings:browser_settings", "revoke_origin:file:///etc/passwd", nil)
	if r.Toast == nil || r.Toast.Tone != sdui.ToneDanger {
		t.Fatalf("expected danger toast on invalid revoke_origin, got %+v", r.Toast)
	}

	// set_default_policy: 0 (ask), 1 (allow), 2 (deny).
	for _, tc := range []struct {
		idx  float64
		want originPolicy
	}{
		{1, policyAllow},
		{2, policyDeny},
		{0, policyAsk},
	} {
		r = fire("settings:browser_settings", "set_default_policy", map[string]any{"default_policy_idx": tc.idx})
		if r.Toast == nil || r.Toast.Tone != sdui.ToneSuccess || eng.cfg.DefaultPolicy != tc.want {
			t.Fatalf("set_default_policy idx=%v failed: policy=%q toast=%+v", tc.idx, eng.cfg.DefaultPolicy, r.Toast)
		}
	}

	// save_advanced_config: with extra_extension_ids (re-registers) and without.
	r = fire("settings:browser_settings", "save_advanced_config", map[string]any{
		"extension_bridge_url": extSrv.URL,
		"cdp_endpoint":         cdpSrv.URL,
		"extra_extension_ids":  "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee",
	})
	if r.Toast == nil || r.Toast.Tone != sdui.ToneSuccess {
		t.Fatalf("save_advanced_config with extra IDs failed: %+v", r.Toast)
	}
	r = fire("settings:browser_settings", "save_advanced_config", map[string]any{
		"extension_bridge_url": extSrv.URL,
		"cdp_endpoint":         cdpSrv.URL,
		"extra_extension_ids":  "",
	})
	if r.Toast == nil || r.Toast.Tone != sdui.ToneSuccess {
		t.Fatalf("save_advanced_config empty extra IDs failed: %+v", r.Toast)
	}

	// toggle_managed_headless: stop when running, then danger toast when Start fails (no local Chromium).
	eng.headless.running = true
	eng.headless.endpoint = cdpSrv.URL
	eng.headless.profileDir = t.TempDir()
	r = fire("settings:browser_settings", "toggle_managed_headless", nil)
	if r.Toast == nil || r.Toast.Tone != sdui.ToneNeutral {
		t.Fatalf("expected neutral toast stopping managed headless, got %+v", r.Toast)
	}
	r = fire("settings:browser_settings", "toggle_managed_headless", nil)
	if r.Toast == nil || r.Toast.Tone != sdui.ToneDanger {
		t.Fatalf("expected danger toast when starting managed headless without Chromium, got %+v", r.Toast)
	}

	// clear_audit, open_workbench, and unknown action.
	r = fire("settings:browser_settings", "clear_audit", nil)
	if r.Toast == nil || r.Toast.Tone != sdui.ToneNeutral || len(eng.recentAudit(10)) != 0 {
		t.Fatalf("clear_audit failed: toast=%+v len=%d", r.Toast, len(eng.recentAudit(10)))
	}
	r = fire("settings:browser_settings", "open_workbench", nil)
	if r.OpenPluginTab == nil || r.OpenPluginTab.Route != "browser" {
		t.Fatalf("open_workbench failed: %+v", r.OpenPluginTab)
	}
	r = fire("page:browser", "unknown_noop_action", nil)
	if r.Root == nil {
		t.Fatal("expected unknown action to still return rendered root")
	}
}
