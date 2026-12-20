package remote

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/core"
	"mycode/internal/pluginhost"
	"mycode/internal/pluginhost/signing"
)

func buildTestACPMCPKG(t *testing.T, id, version string) []byte {
	return buildSignedTestACPMCPKG(t, id, version, nil)
}

func buildSignedTestACPMCPKG(t *testing.T, id, version string, priv ed25519.PrivateKey) []byte {
	t.Helper()
	mf := plugin.Manifest{
		ID:          id,
		Name:        sdui.LocalizedText{"en": "Test ACP Agent"},
		Version:     version,
		Runtime:     plugin.RuntimeACPSpec,
		Permissions: []plugin.Permission{plugin.PermAgentProvider},
		Agent: &plugin.AgentManifestSpec{
			ProviderID:  "test-acp",
			DisplayName: "Test ACP",
			Binary:      "test-acp",
			ACP:         &plugin.ACPSpec{Args: []string{"--acp"}},
		},
	}
	if len(priv) > 0 {
		if err := signing.SignPackage(&mf, nil, priv); err != nil {
			t.Fatalf("sign archive: %v", err)
		}
	}
	raw, _, err := signing.BuildArchiveBytes(mf, nil)
	if err != nil {
		t.Fatalf("build archive: %v", err)
	}
	return raw
}

func TestRemotePluginRESTAndPrePromptHookAndDesktopReload(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()

	pub, priv, err := signing.GenerateKeyPair()
	if err != nil {
		t.Fatalf("generate keypair: %v", err)
	}

	pm, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir:     dataDir,
		Role:        plugin.RoleHeadlessServe,
		TrustedKeys: []ed25519.PublicKey{pub},
	})
	if err != nil {
		t.Fatalf("new plugin manager: %v", err)
	}
	defer pm.Close(ctx)
	if err := pm.Start(ctx); err != nil {
		t.Fatalf("start plugin manager: %v", err)
	}

	// Register an L0 pre_prompt hook + @issue mention provider.
	if err := pm.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:                 "prompt-guard",
		Enabled:            true,
		GrantedPermissions: []plugin.Permission{plugin.PermWorkspaceHook, plugin.PermComposerExt},
		Manifest: plugin.Manifest{
			ID:          "prompt-guard",
			Name:        sdui.LocalizedText{"en": "Prompt Guard"},
			Version:     "1.0.0",
			Runtime:     plugin.RuntimeInProcess,
			Permissions: []plugin.Permission{plugin.PermWorkspaceHook, plugin.PermComposerExt},
			Hooks:       []plugin.HookStage{plugin.HookPrePrompt},
			MentionSources: []plugin.MentionProviderSpec{
				{Prefix: "issue", Title: sdui.LocalizedText{"en": "Issues"}},
			},
		},
	}, &pluginhost.InProcessHandler{
		HookStages: []plugin.HookStage{plugin.HookPrePrompt},
		EvaluateHook: func(_ context.Context, req plugin.HookRequest) (*plugin.HookDecision, error) {
			if strings.Contains(req.Prompt, "FORBIDDEN") {
				return &plugin.HookDecision{Allow: false, BlockCode: "POLICY", BlockReason: "forbidden keyword"}, nil
			}
			return &plugin.HookDecision{Allow: true}, nil
		},
		SearchMentions: func(_ context.Context, req plugin.MentionSearchRequest) ([]plugin.MentionItem, error) {
			return []plugin.MentionItem{
				{
					PluginID: "prompt-guard",
					Prefix:   "issue",
					ID:       "101",
					Token:    "issue:101",
					Label:    "Fix remote sync " + req.Query,
				},
			}, nil
		},
		ResolveMention: func(_ context.Context, req plugin.MentionResolveRequest) (*plugin.MentionResolveResponse, error) {
			return &plugin.MentionResolveResponse{
				ContextMarkdown: "## Issue #" + req.ID + "\nResolved over HTTP",
			}, nil
		},
	}); err != nil {
		t.Fatalf("register prompt-guard: %v", err)
	}

	eng, err := core.NewEngine(core.Options{
		PrefsPath:     filepath.Join(t.TempDir(), "prefs.json"),
		PluginManager: pm,
	})
	if err != nil {
		t.Fatalf("new engine: %v", err)
	}
	defer eng.Close()

	auth, err := NewAuthStore(filepath.Join(t.TempDir(), "devices.json"))
	if err != nil {
		t.Fatalf("new auth store: %v", err)
	}
	code := auth.CreatePairingCode(5 * time.Minute)
	_, token, err := auth.ExchangePairingCode(code, "test-client")
	if err != nil {
		t.Fatalf("pair: %v", err)
	}

	srv := NewServer(eng, auth)
	doReq := func(method, target string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, target, &buf)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}

	for _, request := range []struct{ method, path string }{
		{"PUT", "config"}, {"POST", "ui/event"},
	} {
		rec := doReq(request.method, "/api/v1/plugins/mycode-mobile-sync/"+request.path, map[string]any{"action_id": "mypush_test:other"})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("remote MyPush administration returned %d", rec.Code)
		}
	}
	if rec := doReq(http.MethodPost, "/api/v1/plugins/install", map[string]any{
		"config_plain": map[string]any{"mypush_enabled": true},
	}); rec.Code != http.StatusForbidden {
		t.Fatalf("remote MyPush config on install returned %d", rec.Code)
	}
	for _, req := range []struct {
		method, path string
		body         any
	}{
		{"GET", "mycode-remote-view/ui/view?view_id=settings:remote_view", nil},
		{"PUT", "mycode-remote-view/config", map[string]any{"config": map[string]string{"preview_stun": "stun:example.test:3478"}}},
		{"POST", "install", map[string]any{"config_plain": map[string]string{"preview_turn": "turn:example.test:3478", "preview_transport": "relay", "preview_turn_secret": "synthetic"}}},
		{"POST", "install", map[string]any{"config_plain": map[string]string{"preview_stun": "stun:example.test:3478"}}},
		{"POST", "mycode-remote-view/ui/event", map[string]any{"view_id": "settings:remote_view", "action_id": "scan"}},
		{"POST", "install", map[string]any{"granted_permissions": []string{"ui.slot", "screen.capture"}}},
		{"POST", "install", map[string]any{"granted_permissions": []string{"ui.slot", "screen.input"}}},
	} {
		rec := doReq(req.method, "/api/v1/plugins/"+req.path, req.body)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("remote capture administration %s returned %d", req.path, rec.Code)
		}
	}
	// 1a. Remote install rejects local_path and unsigned archives.
	rec := doReq(http.MethodPost, "/api/v1/plugins/install", map[string]any{
		"local_path": "/etc/passwd",
		"enable":     true,
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for remote local_path install, got %d body=%s", rec.Code, rec.Body.String())
	}
	unsignedPkg := buildTestACPMCPKG(t, "mycode-agent-unsigned", "1.0.0")
	rec = doReq(http.MethodPost, "/api/v1/plugins/install", map[string]any{
		"archive_base64":      base64.StdEncoding.EncodeToString(unsignedPkg),
		"granted_permissions": []string{"agent.provider"},
		"enable":              true,
	})
	if rec.Code == http.StatusCreated {
		t.Fatalf("expected unsigned remote install to be rejected, got 201 body=%s", rec.Body.String())
	}

	// 1b. Query-string ?token= must be rejected on non-SSE endpoints.
	qReq := httptest.NewRequest(http.MethodGet, "/api/v1/plugins?token="+token, nil)
	qRec := httptest.NewRecorder()
	srv.ServeHTTP(qRec, qReq)
	if qRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for ?token= on /api/v1/plugins, got %d", qRec.Code)
	}

	// 1c. Omitting granted_permissions must NOT auto-grant manifest permissions.
	signedNoPermPkg := buildSignedTestACPMCPKG(t, "mycode-agent-noperm", "1.0.0", priv)
	rec = doReq(http.MethodPost, "/api/v1/plugins/install", map[string]any{
		"archive_base64": base64.StdEncoding.EncodeToString(signedNoPermPkg),
		"enable":         false,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("install without granted_permissions status = %d body=%s", rec.Code, rec.Body.String())
	}
	var installedNoPerm plugin.InstalledPlugin
	if err := json.Unmarshal(rec.Body.Bytes(), &installedNoPerm); err != nil {
		t.Fatalf("decode installedNoPerm: %v", err)
	}
	if len(installedNoPerm.GrantedPermissions) != 0 {
		t.Fatalf("omitting granted_permissions must grant nothing, got %v", installedNoPerm.GrantedPermissions)
	}
	_ = doReq(http.MethodDelete, "/api/v1/plugins/mycode-agent-noperm?purge_kv=1", nil)

	// 1d. Install a signed acp_spec .mcpkg over /api/v1/plugins/install.
	pkgBytes := buildSignedTestACPMCPKG(t, "mycode-agent-test", "1.0.0", priv)
	rec = doReq(http.MethodPost, "/api/v1/plugins/install", map[string]any{
		"archive_base64":      base64.StdEncoding.EncodeToString(pkgBytes),
		"granted_permissions": []string{"agent.provider"},
		"enable":              true,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("install status = %d body=%s", rec.Code, rec.Body.String())
	}

	// 2. List plugins shows both prompt-guard and mycode-agent-test.
	rec = doReq(http.MethodGet, "/api/v1/plugins", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "mycode-agent-test") {
		t.Fatalf("list status = %d body=%s", rec.Code, rec.Body.String())
	}

	// 2b. Capabilities, mention search, and mention resolve endpoints.
	rec = doReq(http.MethodGet, "/api/v1/plugins/capabilities", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("capabilities status = %d body=%s", rec.Code, rec.Body.String())
	}
	var caps struct {
		SafeMode         bool                                   `json:"safe_mode"`
		MentionProviders []pluginhost.RegisteredMentionProvider `json:"mention_providers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &caps); err != nil {
		t.Fatalf("decode capabilities: %v", err)
	}
	if caps.SafeMode || len(caps.MentionProviders) != 1 || caps.MentionProviders[0].Spec.Prefix != "issue" {
		t.Fatalf("unexpected capabilities payload: %+v", caps)
	}

	rec = doReq(http.MethodPost, "/api/v1/plugins/mentions/search", map[string]any{
		"prefix": "issue",
		"query":  "sync",
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "issue:101") {
		t.Fatalf("mentions search status = %d body=%s", rec.Code, rec.Body.String())
	}

	rec = doReq(http.MethodPost, "/api/v1/plugins/mentions/resolve", map[string]any{
		"prefix": "issue",
		"id":     "101",
		"token":  "issue:101",
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Resolved over HTTP") {
		t.Fatalf("mentions resolve status = %d body=%s", rec.Code, rec.Body.String())
	}

	// 3. Disable and re-enable plugin.
	rec = doReq(http.MethodPost, "/api/v1/plugins/mycode-agent-test/enabled", map[string]any{"enabled": false})
	if rec.Code != http.StatusOK {
		t.Fatalf("disable status = %d body=%s", rec.Code, rec.Body.String())
	}

	// 4. PrePrompt hook blocks forbidden message in core.Engine.
	th, err := eng.CreateThread(ctx, core.CreateThreadInput{
		WorkspaceMode: "quick",
		Provider:      "claude",
	})
	if err != nil {
		t.Fatalf("create quick thread: %v", err)
	}
	if _, err := eng.SendMessage(ctx, th.ID, core.SendMessageInput{Text: "please run FORBIDDEN action"}); err == nil || !strings.Contains(err.Error(), "forbidden keyword") {
		t.Fatalf("expected pre_prompt hook block, got: %v", err)
	}

	// 5. Safe mode toggle bypasses prompt-guard hook.
	rec = doReq(http.MethodPost, "/api/v1/plugins/safe-mode", map[string]any{"enabled": true})
	if rec.Code != http.StatusOK || !pm.SafeMode() {
		t.Fatalf("safe-mode toggle failed: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 6. Uninstall plugin cleanly.
	rec = doReq(http.MethodDelete, "/api/v1/plugins/mycode-agent-test?purge_kv=1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("uninstall status = %d body=%s", rec.Code, rec.Body.String())
	}

	// 7. desktopRuns POST /plugins/reload succeeds cleanly.
	bgPM, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: dataDir,
		Role:    plugin.RoleBackgroundWorker,
	})
	if err != nil {
		t.Fatalf("new bg plugin manager: %v", err)
	}
	defer bgPM.Close(ctx)
	runs := newDesktopRuns(filepath.Join(t.TempDir(), "runs"), nil)
	runs.plugins = bgPM
	defer runs.close()
	reloadRec := httptest.NewRecorder()
	runs.ServeHTTP(reloadRec, httptest.NewRequest(http.MethodPost, "/plugins/reload", nil))
	if reloadRec.Code != http.StatusNoContent {
		t.Fatalf("desktopRuns reload status = %d body=%s", reloadRec.Code, reloadRec.Body.String())
	}
}

func TestRunPluginCLIWorkflow(t *testing.T) {
	dataDir := t.TempDir()
	pkgPath := filepath.Join(t.TempDir(), "agent-test.mcpkg")
	if err := os.WriteFile(pkgPath, buildTestACPMCPKG(t, "cli-agent", "0.5.0"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Installing without --yes-grant must refuse and list requested permissions.
	var buf bytes.Buffer
	err := runPluginCLI([]string{"install", "--data-dir", dataDir, pkgPath}, "dev", &buf)
	if err == nil || !strings.Contains(err.Error(), "agent.provider") {
		t.Fatalf("expected permission prompt error, got: %v", err)
	}

	// Installing with --yes-grant succeeds.
	buf.Reset()
	if err := runPluginCLI([]string{"install", "--data-dir", dataDir, "--yes-grant", pkgPath}, "dev", &buf); err != nil {
		t.Fatalf("install failed: %v", err)
	}
	if !strings.Contains(buf.String(), "Installed cli-agent@0.5.0") {
		t.Fatalf("unexpected install output: %s", buf.String())
	}

	// List & doctor reflect installed plugin.
	buf.Reset()
	if err := runPluginCLI([]string{"list", "--data-dir", dataDir}, "dev", &buf); err != nil {
		t.Fatalf("list failed: %v", err)
	}
	if !strings.Contains(buf.String(), "cli-agent") {
		t.Fatalf("expected cli-agent in list output: %s", buf.String())
	}

	buf.Reset()
	if err := runPluginCLI([]string{"doctor", "--data-dir", dataDir}, "dev", &buf); err != nil {
		t.Fatalf("doctor failed: %v", err)
	}
	if !strings.Contains(buf.String(), "Installed: 1") {
		t.Fatalf("unexpected doctor output: %s", buf.String())
	}

	// Disable & uninstall succeed.
	buf.Reset()
	if err := runPluginCLI([]string{"disable", "--data-dir", dataDir, "cli-agent"}, "dev", &buf); err != nil {
		t.Fatalf("disable failed: %v", err)
	}
	buf.Reset()
	if err := runPluginCLI([]string{"uninstall", "--data-dir", dataDir, "--purge-kv", "cli-agent"}, "dev", &buf); err != nil {
		t.Fatalf("uninstall failed: %v", err)
	}
}

func TestBackgroundWorkerReloadsPluginAgentIntoRegistry(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()

	// Process A (Desktop) installs an acp_spec agent plugin into the shared SQLite WAL plugins.db.
	desktopPM, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: dataDir,
		Role:    plugin.RoleDesktop,
	})
	if err != nil {
		t.Fatalf("desktop NewManager: %v", err)
	}
	defer desktopPM.Close(ctx)

	// Process B (macOS BackgroundWorker) starts with its own ProviderRegistry before the plugin is installed.
	bgReg := agent.NewDefaultRegistry()
	bgPM, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: dataDir,
		Role:    plugin.RoleBackgroundWorker,
	})
	if err != nil {
		t.Fatalf("bg NewManager: %v", err)
	}
	defer bgPM.Close(ctx)
	bgPM.BindProviderRegistry(bgReg)
	if err := bgPM.Start(ctx); err != nil {
		t.Fatalf("bg Start: %v", err)
	}

	runs := newDesktopRuns(filepath.Join(t.TempDir(), "runs"), agent.NewExecRunnerWithRegistry(bgReg))
	runs.plugins = bgPM
	defer runs.close()

	if _, ok := bgReg.Get("test-acp"); ok {
		t.Fatalf("did not expect test-acp before install")
	}

	// Desktop installs plugin -> BackgroundWorker receives POST /plugins/reload -> provider appears in bgReg.
	raw := buildTestACPMCPKG(t, "bg-test-acp", "1.0.0")
	if _, err := desktopPM.InstallFromArchive(ctx, bytes.NewReader(raw), pluginhost.InstallOptions{Enable: true}); err != nil {
		t.Fatalf("desktop InstallFromArchive: %v", err)
	}

	reloadRec := httptest.NewRecorder()
	runs.ServeHTTP(reloadRec, httptest.NewRequest(http.MethodPost, "/plugins/reload", nil))
	if reloadRec.Code != http.StatusNoContent {
		t.Fatalf("POST /plugins/reload status = %d body=%s", reloadRec.Code, reloadRec.Body.String())
	}

	if prov, ok := bgReg.Get("test-acp"); !ok || prov.Descriptor().PluginID != "bg-test-acp" {
		t.Fatalf("expected test-acp in background worker ProviderRegistry after reload, got %v, %v", prov, ok)
	}
}

func TestRemotePluginSDUIRoutes(t *testing.T) {
	ctx := context.Background()
	pm, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: t.TempDir(),
		Role:    plugin.RoleHeadlessServe,
	})
	if err != nil {
		t.Fatalf("new plugin manager: %v", err)
	}
	defer pm.Close(ctx)
	if err := pm.Start(ctx); err != nil {
		t.Fatalf("start plugin manager: %v", err)
	}

	var lastContextID string
	var lastAction string
	if err := pm.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:                 "mock-telemetry",
		Enabled:            true,
		GrantedPermissions: []plugin.Permission{plugin.PermUISlot},
		Manifest: plugin.Manifest{
			ID:          "mock-telemetry",
			Name:        sdui.LocalizedText{"en": "Mock Telemetry", "zh-Hans": "模拟监控"},
			Version:     "1.0.0",
			Runtime:     plugin.RuntimeInProcess,
			Permissions: []plugin.Permission{plugin.PermUISlot},
			Pages: []sdui.PageDeclaration{
				{ID: "overview", Route: "overview", Title: sdui.LocalizedText{"en": "Overview"}},
			},
			Slots: []sdui.SlotDeclaration{
				{SlotID: sdui.SlotTopBarRightActions, Priority: 10},
				{SlotID: sdui.SlotSidebarFooterWidgets, Priority: 20},
			},
		},
	}, &pluginhost.InProcessHandler{
		RenderView: func(_ context.Context, req pluginhost.ViewRequest) (*sdui.UIResponse, error) {
			lastContextID = req.ContextID
			if req.Kind == "slot" {
				return &sdui.UIResponse{
					Root: &sdui.UINode{
						ID:       "mock-pill",
						Kind:     sdui.NodeButton,
						ActionID: "toggle_popover",
						Tone:     sdui.ToneAccent,
						Props: map[string]any{
							"variant":      "capsule",
							"label":        "42%",
							"ring_percent": 42.0,
							"metric_key":   sdui.MetricKeyContextUsage,
						},
					},
				}, nil
			}
			return &sdui.UIResponse{
				Root: &sdui.UINode{
					ID:   "mock-root",
					Kind: sdui.NodeColumn,
					Children: []sdui.UINode{
						{ID: "mock-txt", Kind: sdui.NodeText, Props: map[string]any{"text": req.ViewID + ":" + req.ContextID}},
					},
				},
			}, nil
		},
		HandleEvent: func(_ context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			lastAction = ev.ActionID
			return &sdui.UIResponse{
				Toast: &sdui.ToastMessage{Text: "Refreshed", Tone: sdui.ToneSuccess},
				Root: &sdui.UINode{
					ID:   "mock-updated",
					Kind: sdui.NodeText,
					Props: map[string]any{
						"text": "updated:" + ev.ActionID,
					},
				},
			}, nil
		},
	}); err != nil {
		t.Fatalf("register in-process ui plugin: %v", err)
	}

	eng, err := core.NewEngine(core.Options{
		PrefsPath:     filepath.Join(t.TempDir(), "prefs.json"),
		PluginManager: pm,
	})
	if err != nil {
		t.Fatalf("new engine: %v", err)
	}
	defer eng.Close()
	auth, err := NewAuthStore(filepath.Join(t.TempDir(), "auth.json"))
	if err != nil {
		t.Fatalf("new auth store: %v", err)
	}
	code := auth.CreatePairingCode(5 * time.Minute)
	_, token, err := auth.ExchangePairingCode(code, "Phone")
	if err != nil {
		t.Fatalf("exchange pairing code: %v", err)
	}
	srv := NewServer(eng, auth)

	doReq := func(method, target string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, target, &buf)
		req.Header.Set("Authorization", "Bearer "+token)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}

	// 1. Unauthenticated rejected.
	unauth := httptest.NewRecorder()
	srv.ServeHTTP(unauth, httptest.NewRequest(http.MethodGet, "/api/v1/plugins/ui/slots", nil))
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauth slots, got %d", unauth.Code)
	}

	// 2. Protected surface slot rejected.
	protRec := doReq(http.MethodGet, "/api/v1/plugins/ui/slots?slot_id=security:approval_gate", nil)
	if protRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for protected slot, got %d body=%s", protRec.Code, protRec.Body.String())
	}

	// 3. Slots endpoint returns both topbar & sidebar slots with context_id forwarded.
	slotsRec := doReq(http.MethodGet, "/api/v1/plugins/ui/slots?slot_ids=topbar.right.actions,sidebar.footer.widgets&context_id=th-99", nil)
	if slotsRec.Code != http.StatusOK {
		t.Fatalf("slots status=%d body=%s", slotsRec.Code, slotsRec.Body.String())
	}
	var slotsPayload struct {
		SafeMode  bool                    `json:"safe_mode"`
		ContextID string                  `json:"context_id"`
		Slots     []sdui.SlotContribution `json:"slots"`
	}
	if err := json.Unmarshal(slotsRec.Body.Bytes(), &slotsPayload); err != nil {
		t.Fatalf("decode slots: %v", err)
	}
	if slotsPayload.SafeMode || slotsPayload.ContextID != "th-99" || len(slotsPayload.Slots) != 2 {
		t.Fatalf("unexpected slots payload: %+v", slotsPayload)
	}
	if lastContextID != "th-99" {
		t.Fatalf("expected context_id th-99 forwarded, got %q", lastContextID)
	}

	// 4. View endpoint auto-resolves default page when kind/view_id omitted.
	viewRec := doReq(http.MethodGet, "/api/v1/plugins/mock-telemetry/ui/view?context_id=th-99", nil)
	if viewRec.Code != http.StatusOK {
		t.Fatalf("view status=%d body=%s", viewRec.Code, viewRec.Body.String())
	}
	var viewPayload struct {
		PluginID string          `json:"plugin_id"`
		Kind     string          `json:"kind"`
		ViewID   string          `json:"view_id"`
		Response sdui.UIResponse `json:"response"`
	}
	if err := json.Unmarshal(viewRec.Body.Bytes(), &viewPayload); err != nil {
		t.Fatalf("decode view: %v", err)
	}
	if viewPayload.Kind != "page" || viewPayload.ViewID != "page:overview" || viewPayload.Response.Root == nil {
		t.Fatalf("unexpected view payload: %+v", viewPayload)
	}

	// 5. Event endpoint dispatches UIEvent and returns updated UIResponse.
	evRec := doReq(http.MethodPost, "/api/v1/plugins/mock-telemetry/ui/event", map[string]any{
		"view_id":    "page:overview",
		"action_id":  "refresh_now",
		"context_id": "th-99",
	})
	if evRec.Code != http.StatusOK {
		t.Fatalf("event status=%d body=%s", evRec.Code, evRec.Body.String())
	}
	if lastAction != "refresh_now" || !strings.Contains(evRec.Body.String(), "updated:refresh_now") {
		t.Fatalf("unexpected event response: lastAction=%q body=%s", lastAction, evRec.Body.String())
	}
}
