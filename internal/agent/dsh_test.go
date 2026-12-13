package agent

import (
	"context"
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

func TestDSHACPArgsAndPermissions(t *testing.T) {
	if got := buildDSHACPArgs(RunRequest{}); !slices.Equal(got, []string{"--profile", "acp"}) {
		t.Fatalf("buildDSHACPArgs = %v, want [--profile acp]", got)
	}
	if BinaryName(ProviderDSH) != "dsh" {
		t.Fatalf("BinaryName(ProviderDSH) = %q, want dsh", BinaryName(ProviderDSH))
	}
	choices := PermissionChoices(ProviderDSH)
	if len(choices) != 1 || choices[0].ID != ModeAsk {
		t.Fatalf("PermissionChoices(ProviderDSH) = %+v, want single ModeAsk default", choices)
	}
	if got := NormalizePermissionMode(ProviderDSH, ModeAuto); got != ModeAsk {
		t.Fatalf("NormalizePermissionMode(dsh, auto) = %q, want ask", got)
	}
}

func TestDSHACPTurnSkipsSetModeAndResumesSession(t *testing.T) {
	workDir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	t.Setenv("MYCODE_TEST_ACP_HELPER", "1")
	// Reject session/set_mode so the test verifies DSH never sends it.
	t.Setenv("MYCODE_TEST_ACP_SCENARIO", "reject_session/set_mode")

	var (
		mu      sync.Mutex
		events  []Event
		handle  *RunHandle
		gotText strings.Builder
	)

	h, err := startDSHACPWithArgs(
		context.Background(),
		exe,
		[]string{"-test.run=^TestHelperACPServer$"},
		RunRequest{
			Provider:     ProviderDSH,
			WorktreePath: workDir,
			SessionID:    "dsh-sess-7",
			Prompt:       "Check repo status",
			Model:        "deepseek-v4-pro",
			Effort:       "high",
			Mode:         ModeAuto,
		},
		func(ev Event) {
			mu.Lock()
			events = append(events, ev)
			if ev.Kind == EventText {
				gotText.WriteString(ev.Text)
			}
			mu.Unlock()
		},
	)
	if err != nil {
		t.Fatalf("startDSHACPWithArgs: %v", err)
	}
	handle = h

	select {
	case <-handle.Done():
	case <-time.After(10 * time.Second):
		handle.Cancel()
		t.Fatal("timed out waiting for DSH ACP turn")
	}

	mu.Lock()
	defer mu.Unlock()
	var gotSession string
	var gotDone bool
	for _, ev := range events {
		switch ev.Kind {
		case EventSession:
			gotSession = ev.SessionID
		case EventDone:
			gotDone = true
		case EventError:
			t.Fatalf("unexpected EventError: %s", ev.Err)
		}
	}
	if gotSession != "dsh-sess-7" {
		t.Fatalf("session = %q, want dsh-sess-7", gotSession)
	}
	if !gotDone {
		t.Fatal("expected EventDone")
	}
}

func TestDSHInteractiveCommand(t *testing.T) {
	home := t.TempDir()
	t.Setenv("DSH_HOME", home)
	t.Setenv("PATH", home)
	if err := os.MkdirAll(filepath.Join(home, "profiles", "tui"), 0o755); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(home, "dsh")
	if runtime.GOOS == "windows" {
		bin += ".exe"
		t.Setenv("PATHEXT", ".EXE")
	}
	if err := os.WriteFile(bin, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	req := RunRequest{Provider: ProviderDSH, SessionID: "mock-session"}
	spec, err := BuildInteractiveCommand(req, false)
	if err != nil {
		t.Fatalf("BuildInteractiveCommand: %v", err)
	}
	if !slices.Equal(spec.Command, []string{"dsh"}) || spec.Display != "dsh" {
		t.Fatalf("preview inspected the installed TUI profile: %+v", spec)
	}
	spec, err = BuildInteractiveCommand(req, true)
	if want := []string{bin, "--profile", "tui", "--resume", "mock-session"}; err != nil || !slices.Equal(spec.Command, want) {
		t.Fatalf("resolved command = %q, err = %v, want %q", spec.Command, err, want)
	}
}

func TestParseDSHSettingsModels(t *testing.T) {
	yaml := `
agent-default-model:
  provider: deepseek-official
  model: deepseek-v4-pro
  reasoningEffort: high

llm-deepseek:
  baseURL: https://api.deepseek.com/v1
  apiKeyEnv: DEEPSEEK_API_KEY
  models:
    - id: deepseek-v4-pro
    - id: deepseek-v4-flash
    - id: deepseek-custom-coder
      name: DeepSeek Custom Coder
`
	models := ParseDSHSettingsModels([]byte(yaml))
	if len(models) != 3 {
		t.Fatalf("len(models) = %d, want 3: %+v", len(models), models)
	}
	if models[0].ID != "deepseek-v4-pro" {
		t.Fatalf("models[0] = %+v, want deepseek-v4-pro", models[0])
	}
	if models[2].ID != "deepseek-custom-coder" || models[2].Label != "DeepSeek Custom Coder" {
		t.Fatalf("models[2] = %+v, want deepseek-custom-coder / DeepSeek Custom Coder", models[2])
	}
	for _, m := range append(DefaultModels(ProviderDSH), models...) {
		for _, e := range m.Efforts {
			if e.Level == "xhigh" {
				t.Fatalf("DSH model %q exposed unsupported effort %q (dsh uses max)", m.ID, e.Level)
			}
		}
	}
	if len(models[0].Efforts) != 4 || models[0].Efforts[3].Level != "max" {
		t.Fatalf("ParseDSHSettingsModels efforts = %+v, want low/medium/high/max", models[0].Efforts)
	}
}

func TestDSHAuthStatus(t *testing.T) {
	home := t.TempDir()
	env := map[string]string{}
	getenv := func(k string) string { return env[k] }

	if st := probeAuthStatusWithEnv(ProviderDSH, home, getenv); st.State != AuthStateUnauthenticated {
		t.Fatalf("empty home state = %q, want unauthenticated", st.State)
	}

	env["DEEPSEEK_API_KEY"] = "synthetic-key"
	if st := probeAuthStatusWithEnv(ProviderDSH, home, getenv); st.State != AuthStateAuthenticated || st.Source != "DEEPSEEK_API_KEY" {
		t.Fatalf("env state = %+v, want authenticated via DEEPSEEK_API_KEY", st)
	}
	delete(env, "DEEPSEEK_API_KEY")

	dshDir := filepath.Join(home, ".dsh")
	if err := os.MkdirAll(dshDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dshDir, ".credentials.yaml"), []byte("deepseek:\n  apiKey: synthetic\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if st := probeAuthStatusWithEnv(ProviderDSH, home, getenv); st.State != AuthStateAuthenticated {
		t.Fatalf(".credentials.yaml state = %+v, want authenticated", st)
	}
}

func TestDSHUpdatePlanAndLatestVersion(t *testing.T) {
	fakeLook := func(bin string) (string, error) { return "/usr/local/bin/" + bin, nil }

	npmPlan, err := ResolveUpdatePlan(ProviderDSH, "/Users/dev/.nvm/versions/node/v24/bin/dsh", InstallMethodNpm, fakeLook)
	if err != nil {
		t.Fatalf("npm plan error: %v", err)
	}
	if npmPlan.DisplayCommand != "npm install -g @deepseek-ai/dsh@latest" {
		t.Fatalf("npm DisplayCommand = %q", npmPlan.DisplayCommand)
	}

	pnpmPlan, err := ResolveUpdatePlan(ProviderDSH, "/Users/dev/Library/pnpm/dsh", InstallMethodPnpm, fakeLook)
	if err != nil {
		t.Fatalf("pnpm plan error: %v", err)
	}
	if pnpmPlan.DisplayCommand != "pnpm add -g @deepseek-ai/dsh@latest" {
		t.Fatalf("pnpm DisplayCommand = %q", pnpmPlan.DisplayCommand)
	}

	u := &CLIUpdater{
		HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.EscapedPath(), "@deepseek-ai%2Fdsh") {
				return jsonResponse(http.StatusOK, `{"version":"0.4.2"}`), nil
			}
			return jsonResponse(http.StatusNotFound, `{}`), nil
		})},
	}
	ver, _, err := u.CheckLatestVersion(context.Background(), ProviderDSH, "0.4.0")
	if err != nil || ver != "0.4.2" {
		t.Fatalf("CheckLatestVersion(dsh) = %q, %v; want 0.4.2", ver, err)
	}
}

func TestDSHInteractiveAutoDetectsTUIProfile(t *testing.T) {
	home := t.TempDir()
	getenv := func(string) string { return "" }

	if got := dshInteractiveArgsWithEnv(RunRequest{Provider: ProviderDSH, SessionID: "sess-9"}, home, getenv); !slices.Equal(got, []string{"web"}) {
		t.Fatalf("without tui profile = %v, want [web]", got)
	}

	tuiDir := filepath.Join(home, ".dsh", "profiles", "tui")
	if err := os.MkdirAll(tuiDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := dshInteractiveArgsWithEnv(RunRequest{Provider: ProviderDSH, SessionID: "sess-9"}, home, getenv); !slices.Equal(got, []string{"--profile", "tui", "--resume", "sess-9"}) {
		t.Fatalf("with tui profile + session = %v, want [--profile tui --resume sess-9]", got)
	}
	if got := dshInteractiveArgsWithEnv(RunRequest{Provider: ProviderDSH}, home, getenv); !slices.Equal(got, []string{"--profile", "tui"}) {
		t.Fatalf("with tui profile no session = %v, want [--profile tui]", got)
	}
}

func TestFetchDSHModelsReadsProfilePatchLayers(t *testing.T) {
	home := t.TempDir()
	dshHome := filepath.Join(home, "custom-dsh")
	t.Setenv("DSH_HOME", dshHome)
	t.Setenv("PATH", t.TempDir()) // no live binary; exercise file discovery only

	if err := os.MkdirAll(filepath.Join(dshHome, "profiles", "acp"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dshHome, "settings.yaml"), []byte("agent-default-model:\n  model: deepseek-v4-pro\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	patch := "llm-deepseek:\n  models:\n    - id: deepseek-v4-patch-preview\n      name: DeepSeek V4 Patch Preview\n"
	if err := os.WriteFile(filepath.Join(dshHome, "profiles", "acp", "patch.yml"), []byte(patch), 0o600); err != nil {
		t.Fatal(err)
	}

	models, err := FetchDSHModels(context.Background())
	if err != nil {
		t.Fatalf("FetchDSHModels: %v", err)
	}
	var foundPatch bool
	for _, m := range models {
		if m.ID == "deepseek-v4-patch-preview" && m.Label == "DeepSeek V4 Patch Preview" {
			foundPatch = true
		}
	}
	if !foundPatch {
		t.Fatalf("expected profile patch model in %+v", models)
	}
}

func TestProbeACPModelsForDSH(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	t.Setenv("MYCODE_TEST_ACP_HELPER", "1")
	t.Setenv("MYCODE_TEST_ACP_SCENARIO", "acp_models_dsh")

	models, err := probeACPModels(context.Background(), exe, []string{"-test.run=^TestHelperACPServer$"}, "dsh")
	if err != nil {
		t.Fatalf("probeACPModels: %v", err)
	}
	if len(models) != 2 {
		t.Fatalf("len(models) = %d, want 2: %+v", len(models), models)
	}
	if models[0].ID != "deepseek-v4-pro" || len(models[0].Efforts) != 4 || models[0].Efforts[3].Level != "max" {
		t.Fatalf("models[0] = %+v", models[0])
	}
}

func TestDSHQuotaParsingAndCredentials(t *testing.T) {
	payload := `{"is_available":true,"balance_infos":[{"currency":"CNY","total_balance":"100.00","granted_balance":"10.00","topped_up_balance":"90.00"}]}`
	q, err := parseDSHQuota([]byte(payload))
	if err != nil {
		t.Fatalf("parseDSHQuota: %v", err)
	}
	if len(q.Details) == 0 || !strings.Contains(q.Details[0], "100.00") || !strings.Contains(q.Details[0], "CNY") {
		t.Fatalf("Details = %+v", q.Details)
	}

	home := t.TempDir()
	dshDir := filepath.Join(home, ".dsh")
	if err := os.MkdirAll(dshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dshDir, ".credentials.yaml"), []byte("deepseek:\n  apiKey: sk-ds-synthetic\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var gotHost, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHost = r.Host
		gotAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(payload))
	}))
	defer srv.Close()

	client := &http.Client{Transport: quotaTestTransport(func(r *http.Request) (*http.Response, error) {
		clone := r.Clone(r.Context())
		clone.URL.Scheme = "http"
		clone.URL.Host = strings.TrimPrefix(srv.URL, "http://")
		clone.Host = r.URL.Host
		return http.DefaultTransport.RoundTrip(clone)
	})}
	src := quotaSource{home: home, getenv: func(string) string { return "" }, http: client}
	got, err := src.read(context.Background(), CLIStatus{Provider: ProviderDSH, Installed: true})
	if err != nil {
		t.Fatalf("src.read(dsh): %v", err)
	}
	if gotHost != "api.deepseek.com" || gotAuth != "Bearer sk-ds-synthetic" {
		t.Fatalf("request host=%q auth=%q, want api.deepseek.com / Bearer sk-ds-synthetic", gotHost, gotAuth)
	}
	if len(got.Details) == 0 {
		t.Fatalf("got quota = %+v", got)
	}
}

func TestDSHQuotaCredentialPrecedence(t *testing.T) {
	dir := t.TempDir()
	managed := filepath.Join(dir, ".credentials.yaml")
	records := "version: 1\nrecords:\n  test-plugin/example:\n    kind: api-key\n    env:\n      DEEPSEEK_API_KEY: mock-plugin-key\n"
	if err := os.WriteFile(managed, []byte(records+"refs:\n  DEEPSEEK_API_KEY: mock-saved\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("OTHER_KEY=unused\nexport DEEPSEEK_API_KEY = 'mock-dotenv' # comment\n"), 0600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"DSH_HOME": dir, "DEEPSEEK_API_KEY": "mock-process"}
	source := quotaSource{getenv: func(name string) string { return env[name] }}
	if got := source.dshToken(); got != "mock-saved" {
		t.Errorf("expected managed credentials to take precedence")
	}
	if err := os.WriteFile(managed, []byte(records), 0600); err != nil {
		t.Fatal(err)
	}
	if got := source.dshToken(); got != "mock-process" {
		t.Errorf("expected the process environment before the harness .env, without using a plugin key")
	}
	delete(env, "DEEPSEEK_API_KEY")
	if got := source.dshToken(); got != "mock-dotenv" {
		t.Errorf("expected the harness .env fallback")
	}
}
