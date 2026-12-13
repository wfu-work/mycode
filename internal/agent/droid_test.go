package agent

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDroidACPArgsAndModeMapping(t *testing.T) {
	if got := buildDroidACPArgs(RunRequest{}); !slices.Equal(got, []string{"exec", "--output-format", "acp"}) {
		t.Fatalf("buildDroidACPArgs = %v, want [exec --output-format acp]", got)
	}
	if BinaryName(ProviderDroid) != "droid" {
		t.Fatalf("BinaryName(ProviderDroid) = %q, want droid", BinaryName(ProviderDroid))
	}

	cases := []struct {
		in       PermissionMode
		wantNorm PermissionMode
		wantACP  string
	}{
		{"", ModeDroidAutoMedium, "auto-medium"},
		{ModeAuto, ModeDroidAutoMedium, "auto-medium"},
		{ModeDroidAutoMedium, ModeDroidAutoMedium, "auto-medium"},
		{"accept-edits", ModeDroidAutoLow, "auto-low"},
		{ModeDroidAutoLow, ModeDroidAutoLow, "auto-low"},
		{ModeAsk, ModeDroidNormal, "normal"},
		{ModeDroidNormal, ModeDroidNormal, "normal"},
		{ModePlan, ModeDroidSpec, "spec"},
		{ModeDroidSpec, ModeDroidSpec, "spec"},
		{ModeDroidAutoHigh, ModeDroidAutoHigh, "auto-high"},
		{"bypass", ModeDroidAutoHigh, "auto-high"},
	}
	for _, tc := range cases {
		if got := NormalizePermissionMode(ProviderDroid, tc.in); got != tc.wantNorm {
			t.Errorf("NormalizePermissionMode(droid, %q) = %q, want %q", tc.in, got, tc.wantNorm)
		}
		if got := droidACPModeID(RunRequest{Mode: tc.in}); got != tc.wantACP {
			t.Errorf("droidACPModeID(%q) = %q, want %q", tc.in, got, tc.wantACP)
		}
	}
}

func TestResolveDroidACPMode(t *testing.T) {
	// Empty advertised catalog falls back to the canonical mode ID.
	if got := resolveDroidACPMode(acpSessionResult{}, "auto-medium"); got != "auto-medium" {
		t.Fatalf("empty catalog resolve = %q, want auto-medium", got)
	}

	// Matches alternate naming advertised by newer/older Droid ACP servers.
	var sess acpSessionResult
	if err := json.Unmarshal([]byte(`{"modes":{"currentModeId":"default","availableModes":[
		{"id":"default","name":"Default"},
		{"id":"plan","name":"Plan"},
		{"id":"medium","name":"Auto Medium"}
	]}}`), &sess); err != nil {
		t.Fatal(err)
	}
	if sess.Modes.CurrentModeID != "default" {
		t.Fatalf("current mode = %q, want default", sess.Modes.CurrentModeID)
	}
	if got := resolveDroidACPMode(sess, "normal"); got != "default" {
		t.Fatalf("resolve normal against [default plan medium] = %q, want default", got)
	}
	if got := resolveDroidACPMode(sess, "spec"); got != "plan" {
		t.Fatalf("resolve spec against [default plan medium] = %q, want plan", got)
	}
	if got := resolveDroidACPMode(sess, "auto-medium"); got != "medium" {
		t.Fatalf("resolve auto-medium against [default plan medium] = %q, want medium", got)
	}
	// Unmatched mode against an explicit catalog returns "" instead of sending an invalid ID.
	if got := resolveDroidACPMode(sess, "auto-high"); got != "" {
		t.Fatalf("resolve unmatched auto-high = %q, want empty", got)
	}

	// Also resolves modes advertised via ACP configOptions with category="mode".
	sess2 := acpSessionResult{
		ConfigOptions: []acpConfigOptionEntry{
			{
				ID:       "autonomy",
				Category: "mode",
				Options: []acpConfigSelectOption{
					{Value: "auto_low"},
					{Value: "auto_high"},
				},
			},
		},
	}
	if got := resolveDroidACPMode(sess2, "auto-low"); got != "auto_low" {
		t.Fatalf("resolve auto-low via configOptions = %q, want auto_low", got)
	}
	if got := resolveDroidACPMode(sess2, "auto-high"); got != "auto_high" {
		t.Fatalf("resolve auto-high via configOptions = %q, want auto_high", got)
	}
}

func TestDroidInteractiveArgs(t *testing.T) {
	got := droidInteractiveArgs(RunRequest{
		SessionID: "sess-42",
		Model:     "claude-opus-4-6",
		Effort:    "high",
		Mode:      ModeDroidAutoMedium,
	})
	want := []string{"--resume", "sess-42", "--model", "claude-opus-4-6", "--reasoning-effort", "high", "--auto", "medium"}
	if !slices.Equal(got, want) {
		t.Fatalf("droidInteractiveArgs = %v, want %v", got, want)
	}

	if spec := droidInteractiveArgs(RunRequest{Mode: ModeDroidSpec}); !slices.Equal(spec, []string{"--use-spec"}) {
		t.Fatalf("droidInteractiveArgs(spec) = %v, want [--use-spec]", spec)
	}
	if normal := droidInteractiveArgs(RunRequest{Mode: ModeDroidNormal}); len(normal) != 0 {
		t.Fatalf("droidInteractiveArgs(normal) = %v, want empty", normal)
	}
}

func TestDroidACPTurnAndApproval(t *testing.T) {
	workDir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	t.Setenv("MYCODE_TEST_ACP_HELPER", "1")
	t.Setenv("MYCODE_TEST_ACP_SCENARIO", "hermes_env")

	var (
		mu       sync.Mutex
		events   []Event
		approved bool
		handle   *RunHandle
	)
	handleReady := make(chan struct{})

	h, err := startDroidACPWithArgs(
		context.Background(),
		exe,
		[]string{"-test.run=^TestHelperACPServer$"},
		RunRequest{
			Provider:     ProviderDroid,
			WorktreePath: workDir,
			Prompt:       "Inspect workspace",
			Model:        "claude-sonnet-4-6",
			Effort:       "high",
			Mode:         ModeDroidSpec,
		},
		func(ev Event) {
			mu.Lock()
			events = append(events, ev)
			needApprove := ev.Kind == EventApproval && !approved
			if needApprove {
				approved = true
			}
			mu.Unlock()
			if needApprove {
				go func(apID string) {
					<-handleReady
					if !handle.ResolveApproval(apID, ApprovalAllowOnce) {
						t.Errorf("ResolveApproval(%q) returned false", apID)
					}
				}(ev.ApprovalID)
			}
		},
	)
	if err != nil {
		t.Fatalf("startDroidACPWithArgs: %v", err)
	}
	handle = h
	close(handleReady)

	select {
	case <-h.Done():
	case <-time.After(10 * time.Second):
		h.Cancel()
		t.Fatal("timed out waiting for Droid ACP turn")
	}

	mu.Lock()
	defer mu.Unlock()
	var gotSession string
	var gotApproval *Event
	var gotText strings.Builder
	var gotDone bool
	for _, ev := range events {
		switch ev.Kind {
		case EventSession:
			gotSession = ev.SessionID
		case EventApproval:
			cp := ev
			gotApproval = &cp
		case EventText:
			gotText.WriteString(ev.Text)
		case EventDone:
			gotDone = true
		case EventError:
			t.Fatalf("unexpected error event: %v", ev.Err)
		}
	}
	if gotSession != "acp-sess-101" {
		t.Fatalf("session = %q, want acp-sess-101", gotSession)
	}
	if gotApproval == nil {
		t.Fatal("missing EventApproval from Droid ACP server")
	}
	if !strings.Contains(gotText.String(), "mode=spec") {
		t.Fatalf("expected mode=spec in ACP response, got %q", gotText.String())
	}
	if !strings.Contains(gotText.String(), "model=claude-sonnet-4-6") {
		t.Fatalf("expected model=claude-sonnet-4-6 in ACP response, got %q", gotText.String())
	}
	if !strings.Contains(gotText.String(), "effort=high") {
		t.Fatalf("expected effort=high in ACP response, got %q", gotText.String())
	}
	if !gotDone {
		t.Fatal("missing EventDone")
	}
}

func TestDroidModelMetadata(t *testing.T) {
	models, err := parseDroidModels([]byte(`{"models":[
		{"id":"sample","displayName":"Example","tokenMultiplier":0.544,
		 "supportedReasoningEfforts":["off","low","low","medium","high"],
		 "disabledReasoningEfforts":["medium"],"defaultReasoningEffort":"high"},
		{"id":"mock","isCustom":true,"tokenMultiplier":1},
		{"id":"custom:legacy","tokenMultiplier":1},
		{"id":"unknown"},
		{"id":"unavailable","disabled":true,"tokenMultiplier":4}
	]}`))
	if err != nil || len(models) != 4 {
		t.Fatalf("Droid models = %+v, err = %v", models, err)
	}
	got := models[0]
	if got.ID != "sample" || got.Label != "Example" || got.TokenMultiplier != 0.544 ||
		got.DefaultEffort != "high" || len(got.Efforts) != 2 || got.Efforts[0].Level != "low" || got.Efforts[1].Level != "high" {
		t.Errorf("unexpected model metadata: %+v", got)
	}
	for _, model := range models[1:] {
		if model.TokenMultiplier != 0 {
			t.Errorf("unexpected multiplier for %q: %v", model.ID, model.TokenMultiplier)
		}
	}
}

func TestDroidModelCatalog(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX shell launcher")
	}
	dir := t.TempDir()
	t.Setenv("FACTORY_HOME", dir)
	t.Setenv("MOCK_WORKSPACE", dir)
	bin := filepath.Join(dir, "droid")
	const script = `#!/bin/sh
[ . -ef "$MOCK_WORKSPACE" ] || exit 1
[ "$*" = "exec --input-format stream-jsonrpc --output-format stream-jsonrpc" ] || exit 1
IFS= read -r request || exit 1
for field in '"id":"1"' '"type":"request"' '"factoryApiVersion":"1.0.0"' '"method":"droid.list_models"' '"params":{}'; do
  case "$request" in *"$field"*) ;; *) exit 1 ;; esac
done
printf '%s\n' '{"jsonrpc":"2.0","type":"notification","method":"droid.session_notification"}'
printf '%s\n' '{"jsonrpc":"2.0","type":"response","id":"1","result":{"models":[{"id":"sample","tokenMultiplier":1.2}]}}'
IFS= read -r request
`
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"model":"sample","customModels":[{"id":"custom:local"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	models, err := FetchWorkspaceModels(context.Background(), ProviderDroid, bin, dir)
	if err != nil || len(models) != 3 {
		t.Fatalf("Droid model catalog = %+v, err = %v", models, err)
	}
	if models[0].ID != "" || models[1].ID != "sample" || models[1].TokenMultiplier != 1.2 || models[2].ID != "custom:local" {
		t.Errorf("unexpected merged catalog: %+v", models)
	}
}

func TestDroidSettingsModelsAndAuth(t *testing.T) {
	home := t.TempDir()
	factoryDir := filepath.Join(home, ".factory")
	if err := os.MkdirAll(factoryDir, 0o755); err != nil {
		t.Fatal(err)
	}
	settingsJSON := `{
		"model": "claude-sonnet-4-6",
		"customModels": [
			{
				"id": "custom:my-claude",
				"model": "claude-opus-4-6",
				"displayName": "Custom Claude Opus",
				"provider": "anthropic",
				"apiKey": "sk-synthetic-test-key"
			},
			{
				"model": "gpt-5.3-codex",
				"displayName": "Custom GPT Codex",
				"provider": "openai"
			},
			{
				"model": "droid-core-v1",
				"provider": "factory"
			}
		]
	}`
	if err := os.WriteFile(filepath.Join(factoryDir, "settings.json"), []byte(settingsJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	parsed := ParseDroidSettingsModels([]byte(settingsJSON))
	if len(parsed) != 4 {
		t.Fatalf("ParseDroidSettingsModels count = %d, want 4 (%+v)", len(parsed), parsed)
	}
	if parsed[0].ID != "claude-sonnet-4-6" || parsed[0].IconKind != "claude" {
		t.Fatalf("parsed[0] = %+v", parsed[0])
	}
	if parsed[1].ID != "custom:my-claude" || parsed[1].Label != "Custom Claude Opus" || parsed[1].IconKind != "claude" {
		t.Fatalf("parsed[1] = %+v", parsed[1])
	}
	if parsed[2].ID != "gpt-5.3-codex" || parsed[2].IconKind != "codex" {
		t.Fatalf("parsed[2] = %+v", parsed[2])
	}
	if parsed[3].ID != "droid-core-v1" || parsed[3].IconKind != "droid" {
		t.Fatalf("parsed[3] = %+v", parsed[3])
	}

	for _, model := range parsed {
		if len(model.Efforts) != 0 || model.DefaultEffort != "" {
			t.Errorf("settings-only model has unadvertised reasoning efforts: %+v", model)
		}
	}

	// FetchDroidModels reads $FACTORY_HOME/settings.json and merges Default (CLI).
	t.Setenv("FACTORY_HOME", factoryDir)
	t.Setenv("PATH", t.TempDir())
	models, err := FetchDroidModels(context.Background())
	if err != nil {
		t.Fatalf("FetchDroidModels: %v", err)
	}
	if len(models) < 5 || models[0].ID != "" || models[0].IconKind != "droid" {
		t.Fatalf("unexpected merged models: %+v", models)
	}

	// Auth probe: FACTORY_API_KEY env var takes priority.
	st := probeAuthStatusWithEnv(ProviderDroid, home, func(k string) string {
		if k == "FACTORY_API_KEY" {
			return "fk-synthetic-123"
		}
		return ""
	})
	if st.State != AuthStateAuthenticated || st.Source != "FACTORY_API_KEY" {
		t.Fatalf("env auth status = %+v", st)
	}

	// Auth probe: BYOK apiKey in settings.json.
	st = probeAuthStatusWithEnv(ProviderDroid, home, func(string) string { return "" })
	if st.State != AuthStateAuthenticated || st.Source != "settings.json" {
		t.Fatalf("settings BYOK auth status = %+v", st)
	}

	// Auth probe: clean home returns AuthStateUnknown (OS keyring OAuth fallback).
	cleanHome := t.TempDir()
	st = probeAuthStatusWithEnv(ProviderDroid, cleanHome, func(string) string { return "" })
	if st.State != AuthStateUnknown {
		t.Fatalf("clean home auth status = %+v, want AuthStateUnknown", st)
	}
}

func TestDroidUpdatePlanAndLatestVersion(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/droid/latest" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version":"0.175.0"}`))
	}))
	defer srv.Close()

	u := &CLIUpdater{
		HTTPClient:  srv.Client(),
		NPMRegistry: srv.URL,
	}
	ver, url, err := u.CheckLatestVersion(context.Background(), ProviderDroid, "0.174.0")
	if err != nil {
		t.Fatalf("CheckLatestVersion(droid): %v", err)
	}
	if ver != "0.175.0" || !strings.Contains(url, "factory.ai") {
		t.Fatalf("got ver=%q url=%q", ver, url)
	}

	fakeLook := func(name string) (string, error) { return "/usr/local/bin/" + name, nil }
	plan, err := ResolveUpdatePlan(ProviderDroid, "/Users/dev/.local/bin/droid", InstallMethodNative, fakeLook)
	if err != nil {
		t.Fatalf("ResolveUpdatePlan(droid native): %v", err)
	}
	if plan.Method != InstallMethodNative || plan.Command != "/Users/dev/.local/bin/droid" || !slices.Equal(plan.Args, []string{"update"}) || plan.DisplayCommand != "droid update" {
		t.Fatalf("unexpected native plan: %+v", plan)
	}

	npmPlan, err := ResolveUpdatePlan(ProviderDroid, "/Users/dev/.nvm/versions/node/v22/bin/droid", InstallMethodNpm, fakeLook)
	if err != nil {
		t.Fatalf("ResolveUpdatePlan(droid npm): %v", err)
	}
	if npmPlan.Method != InstallMethodNpm || !slices.Equal(npmPlan.Args, []string{"install", "-g", "droid@latest"}) {
		t.Fatalf("unexpected npm plan: %+v", npmPlan)
	}
}

func TestDroidQuotaBillingLimitsAndSubscriptionFallback(t *testing.T) {
	now := time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)

	// 1. Billing limits parser: active windows + expired 5h reset + Core pool + extra balance.
	limitsJSON := `{
		"usesTokenRateLimitsBilling": true,
		"extraUsageBalanceCents": 1550,
		"limits": {
			"standard": {
				"fiveHour": {"usedPercent": 88, "windowEnd": "2030-01-01T11:00:00Z"},
				"weekly": {"usedPercent": 42.5, "windowEnd": "2030-01-05T00:00:00Z"},
				"monthly": {"usedPercent": 15, "secondsRemaining": 86400}
			},
			"core": {
				"fiveHour": {"usedPercent": 10, "windowEnd": "2030-01-01T15:00:00Z"},
				"weekly": {"usedPercent": 5, "windowEnd": "2030-01-05T00:00:00Z"},
				"monthly": {"usedPercent": 2, "windowEnd": "2030-01-30T00:00:00Z"}
			}
		}
	}`
	q, ok, err := parseDroidBillingLimits([]byte(limitsJSON), now)
	if err != nil || !ok {
		t.Fatalf("parseDroidBillingLimits = %+v, ok=%v, err=%v", q, ok, err)
	}
	if len(q.Windows) != 6 {
		t.Fatalf("expected 6 windows (3 standard + 3 core), got %d: %+v", len(q.Windows), q.Windows)
	}
	// Expired 5h window without secondsRemaining resets to 0%.
	if q.Windows[0].Minutes != quotaFiveHours || q.Windows[0].UsedPercent != 0 || !q.Windows[0].ResetsAt.IsZero() {
		t.Fatalf("expired 5h window = %+v, want 0%% and zero reset", q.Windows[0])
	}
	if q.Windows[1].Minutes != quotaWeek || q.Windows[1].UsedPercent != 42.5 {
		t.Fatalf("weekly window = %+v", q.Windows[1])
	}
	if q.Windows[2].Minutes != quotaMonth || q.Windows[2].UsedPercent != 15 || !q.Windows[2].ResetsAt.Equal(now.Add(24*time.Hour)) {
		t.Fatalf("monthly window = %+v", q.Windows[2])
	}
	if q.Windows[3].Name != "Core" || q.Windows[3].UsedPercent != 10 {
		t.Fatalf("core 5h window = %+v", q.Windows[3])
	}
	if len(q.Details) != 1 || q.Details[0] != "Extra usage $15.50" {
		t.Fatalf("details = %v", q.Details)
	}

	// 2. Legacy subscription usage parser.
	subJSON := `{
		"usage": {
			"endDate": 1893456000000,
			"standard": {"userTokens": 250, "totalAllowance": 1000, "usedRatio": 0.25},
			"premium": {"userTokens": 40, "totalAllowance": 100}
		}
	}`
	subQ, err := parseDroidSubscriptionUsage([]byte(subJSON))
	if err != nil || len(subQ.Windows) != 2 {
		t.Fatalf("parseDroidSubscriptionUsage = %+v, %v", subQ, err)
	}
	if subQ.Windows[0].Name != "Standard" || subQ.Windows[0].UsedPercent != 25 || subQ.Windows[0].ResetsAt.Unix() != 1893456000 {
		t.Fatalf("standard window = %+v", subQ.Windows[0])
	}
	if subQ.Windows[1].Name != "Premium" || subQ.Windows[1].UsedPercent != 40 {
		t.Fatalf("premium window = %+v", subQ.Windows[1])
	}

	// 3. End-to-end quotaSource.droid with FACTORY_API_KEY hitting billing/limits.
	mkResp := func(status int, body string) *http.Response {
		return &http.Response{
			StatusCode: status,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}
	}
	var seenAuthHeader string
	src := quotaSource{
		home: t.TempDir(),
		getenv: func(k string) string {
			if k == "FACTORY_API_KEY" {
				return "fk-synthetic-quota-key"
			}
			return ""
		},
		http: &http.Client{Transport: quotaTestTransport(func(r *http.Request) (*http.Response, error) {
			seenAuthHeader = r.Header.Get("Authorization")
			switch r.URL.Path {
			case droidAuthMePath:
				return mkResp(http.StatusOK, `{"userProfile":{"id":"usr-1"},"organization":{"subscription":{"factoryTier":"pro","orbSubscription":{"plan":{"name":"Factory Pro"}}}}}`), nil
			case droidBillingLimitsPath:
				return mkResp(http.StatusOK, `{"usesTokenRateLimitsBilling":true,"limits":{"standard":{"fiveHour":{"usedPercent":30,"secondsRemaining":3600},"weekly":{"usedPercent":20,"secondsRemaining":86400},"monthly":{"usedPercent":10,"secondsRemaining":172800}}}}`), nil
			default:
				return mkResp(http.StatusNotFound, `{}`), nil
			}
		})},
	}
	got, err := src.read(context.Background(), CLIStatus{Provider: ProviderDroid, Installed: true})
	if err != nil {
		t.Fatalf("quotaSource.read(droid billing limits): %v", err)
	}
	if seenAuthHeader != "Bearer fk-synthetic-quota-key" {
		t.Fatalf("Authorization = %q", seenAuthHeader)
	}
	if got.Plan != "Factory Pro" || len(got.Windows) != 3 || got.Windows[0].UsedPercent != 30 {
		t.Fatalf("unexpected billing limits quota: %+v", got)
	}

	// 4. End-to-end fallback to /api/organization/subscription/usage using encrypted auth.v2.file + auth.v2.key.
	home := t.TempDir()
	factoryDir := filepath.Join(home, ".factory")
	if err := os.MkdirAll(factoryDir, 0o700); err != nil {
		t.Fatal(err)
	}
	aesKey := []byte("0123456789abcdef0123456789abcdef")
	block, err := aes.NewCipher(aesKey)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	iv := []byte("123456789012")
	sealed := gcm.Seal(nil, iv, []byte(`{"access_token":"jwt-synthetic-v2"}`), nil)
	tagStart := len(sealed) - gcm.Overhead()
	envBytes, err := json.Marshal(map[string]string{
		"iv":         base64.StdEncoding.EncodeToString(iv),
		"ciphertext": base64.StdEncoding.EncodeToString(sealed[:tagStart]),
		"tag":        base64.StdEncoding.EncodeToString(sealed[tagStart:]),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(factoryDir, "auth.v2.file"), envBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(factoryDir, "auth.v2.key"), []byte(base64.StdEncoding.EncodeToString(aesKey)), 0o600); err != nil {
		t.Fatal(err)
	}

	// Verify ProbeAuthStatus detects auth.v2.file too.
	authSt := probeAuthStatusWithEnv(ProviderDroid, home, func(string) string { return "" })
	if authSt.State != AuthStateAuthenticated || authSt.Source != "auth.v2.file" {
		t.Fatalf("auth.v2.file status = %+v", authSt)
	}

	var seenUsageQuery string
	srcFallback := quotaSource{
		home:   home,
		getenv: func(string) string { return "" },
		http: &http.Client{Transport: quotaTestTransport(func(r *http.Request) (*http.Response, error) {
			if r.Header.Get("Authorization") != "Bearer jwt-synthetic-v2" {
				return mkResp(http.StatusUnauthorized, `{}`), nil
			}
			switch r.URL.Path {
			case droidAuthMePath:
				return mkResp(http.StatusOK, `{"userProfile":{"id":"usr-99"},"organization":{"subscription":{"factoryTier":"team"}}}`), nil
			case droidBillingLimitsPath:
				if r.Header.Get("X-Factory-Client") != "web-app" {
					t.Error("legacy credential envelope did not keep its existing billing client")
				}
				return mkResp(http.StatusOK, `{"usesTokenRateLimitsBilling":false}`), nil
			case droidSubscriptionPath:
				seenUsageQuery = r.URL.RawQuery
				return mkResp(http.StatusOK, subJSON), nil
			default:
				return mkResp(http.StatusNotFound, `{}`), nil
			}
		})},
	}
	gotFallback, err := srcFallback.read(context.Background(), CLIStatus{Provider: ProviderDroid, Installed: true})
	if err != nil {
		t.Fatalf("quotaSource.read(droid fallback): %v", err)
	}
	if !strings.Contains(seenUsageQuery, "useCache=true") || !strings.Contains(seenUsageQuery, "userId=usr-99") {
		t.Fatalf("unexpected usage query: %q", seenUsageQuery)
	}
	if gotFallback.Plan != "team" || len(gotFallback.Windows) != 2 || gotFallback.Windows[0].UsedPercent != 25 {
		t.Fatalf("unexpected fallback quota: %+v", gotFallback)
	}

	// 5. Missing credentials returns ErrQuotaUnavailable.
	emptySrc := quotaSource{home: t.TempDir(), getenv: func(string) string { return "" }, http: &http.Client{}}
	if _, err := emptySrc.read(context.Background(), CLIStatus{Provider: ProviderDroid, Installed: true}); !errors.Is(err, ErrQuotaUnavailable) {
		t.Fatalf("empty creds err = %v, want ErrQuotaUnavailable", err)
	}
}
