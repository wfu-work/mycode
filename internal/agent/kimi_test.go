package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestKimiACPArgsAndModeMapping(t *testing.T) {
	if got := buildKimiACPArgs(RunRequest{}); !slices.Equal(got, []string{"acp"}) {
		t.Fatalf("buildKimiACPArgs = %v, want [acp]", got)
	}
	if BinaryName(ProviderKimi) != "kimi" {
		t.Fatalf("BinaryName(ProviderKimi) = %q, want kimi", BinaryName(ProviderKimi))
	}

	cases := []struct {
		in       PermissionMode
		wantNorm PermissionMode
		wantACP  string
	}{
		{"", ModeKimiYolo, "yolo"},
		{ModeAuto, ModeKimiYolo, "yolo"},
		{ModeKimiYolo, ModeKimiYolo, "yolo"},
		{ModeAsk, ModeKimiDefault, "default"},
		{ModeKimiDefault, ModeKimiDefault, "default"},
		{ModePlan, ModeKimiPlan, "plan"},
		{ModeKimiPlan, ModeKimiPlan, "plan"},
		{ModeKimiNeverAsk, ModeKimiNeverAsk, "auto"},
		{"bypass", ModeKimiNeverAsk, "auto"},
	}
	for _, tc := range cases {
		if got := NormalizePermissionMode(ProviderKimi, tc.in); got != tc.wantNorm {
			t.Errorf("NormalizePermissionMode(kimi, %q) = %q, want %q", tc.in, got, tc.wantNorm)
		}
		if got := kimiACPModeID(RunRequest{Mode: tc.in}); got != tc.wantACP {
			t.Errorf("kimiACPModeID(%q) = %q, want %q", tc.in, got, tc.wantACP)
		}
	}
}

func TestKimiACPTurnAndApproval(t *testing.T) {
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

	h, err := startKimiACPWithArgs(
		context.Background(),
		exe,
		[]string{"-test.run=^TestHelperACPServer$"},
		RunRequest{
			Provider:     ProviderKimi,
			WorktreePath: workDir,
			Prompt:       "Inspect workspace",
			Model:        "kimi-for-coding",
			Effort:       "high",
			Mode:         ModeKimiPlan,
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
		t.Fatalf("startKimiACPWithArgs: %v", err)
	}
	handle = h
	close(handleReady)

	select {
	case <-h.Done():
	case <-time.After(10 * time.Second):
		h.Cancel()
		t.Fatal("timed out waiting for Kimi ACP turn")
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
			t.Fatalf("unexpected EventError: %s", ev.Err)
		}
	}
	if gotSession != "acp-sess-101" {
		t.Fatalf("session = %q, want acp-sess-101", gotSession)
	}
	if gotApproval == nil {
		t.Fatal("expected EventApproval from Kimi ACP server")
	}
	if !strings.Contains(gotText.String(), "mode=plan") {
		t.Fatalf("expected mode=plan, got %q", gotText.String())
	}
	if !strings.Contains(gotText.String(), "model=kimi-for-coding") {
		t.Fatalf("expected model=kimi-for-coding, got %q", gotText.String())
	}
	if !strings.Contains(gotText.String(), "effort=high") {
		t.Fatalf("expected effort=high, got %q", gotText.String())
	}
	if !gotDone {
		t.Fatal("expected EventDone")
	}
}

func TestKimiInteractiveCommand(t *testing.T) {
	spec, err := BuildInteractiveCommand(RunRequest{
		Provider:  ProviderKimi,
		SessionID: "sess-42",
		Model:     "kimi-for-coding",
		Mode:      ModeKimiNeverAsk,
	}, false)
	if err != nil {
		t.Fatalf("BuildInteractiveCommand: %v", err)
	}
	want := []string{"kimi", "--session", "sess-42", "--model", "kimi-for-coding", "--auto"}
	if !slices.Equal(spec.Command, want) {
		t.Fatalf("Command = %v, want %v", spec.Command, want)
	}

	specDef, err := BuildInteractiveCommand(RunRequest{
		Provider: ProviderKimi,
		Mode:     ModeKimiDefault,
	}, false)
	if err != nil {
		t.Fatalf("BuildInteractiveCommand default: %v", err)
	}
	if !slices.Equal(specDef.Command, []string{"kimi"}) {
		t.Fatalf("default Command = %v, want [kimi]", specDef.Command)
	}
}

func TestParseKimiConfigModels(t *testing.T) {
	toml := `
default_model = "kimi-code/kimi-for-coding"

[providers."managed:kimi-code"]
type = "kimi"
base_url = "https://api.kimi.com/coding/v1"
api_key = ""

[models."kimi-code/kimi-for-coding"]
provider = "managed:kimi-code"
model = "kimi-for-coding"
display_name = "Kimi for Coding"

[models."together/kimi-k3"]
provider = "together"
model = "moonshotai/Kimi-K3"
display_name = "Kimi K3 (Together AI)"
`
	models := ParseKimiConfigModels([]byte(toml))
	if len(models) != 2 {
		t.Fatalf("len(models) = %d, want 2: %+v", len(models), models)
	}
	if models[0].ID != "kimi-code/kimi-for-coding" || models[0].Label != "Kimi for Coding" {
		t.Fatalf("models[0] = %+v, want kimi-code/kimi-for-coding / Kimi for Coding", models[0])
	}
	if models[1].ID != "together/kimi-k3" || models[1].Label != "Kimi K3 (Together AI)" {
		t.Fatalf("models[1] = %+v, want together/kimi-k3 / Kimi K3 (Together AI)", models[1])
	}
}

func TestKimiModelsWithoutACPHaveNoEffortTiers(t *testing.T) {
	home := t.TempDir()
	t.Setenv("KIMI_CODE_HOME", home)
	config := `default_model = "fixture-default"
[models.fixture-alias]
display_name = "Fixture"
`
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}

	models, err := fetchKimiModels(context.Background(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(models) < 3 || models[1].ID != "fixture-default" || models[2].ID != "fixture-alias" {
		t.Fatalf("expected configured models after the CLI default, got %+v", models)
	}
	for _, model := range models {
		if len(model.Efforts) != 0 || model.DefaultEffort != "" {
			t.Errorf("%q has unadvertised effort tiers %+v (default %q)", model.ID, model.Efforts, model.DefaultEffort)
		}
	}
}

func TestKimiAuthStatus(t *testing.T) {
	home := t.TempDir()
	env := map[string]string{}
	getenv := func(k string) string { return env[k] }

	if st := probeAuthStatusWithEnv(ProviderKimi, home, getenv); st.State != AuthStateUnauthenticated {
		t.Fatalf("empty home state = %q, want unauthenticated", st.State)
	}

	env["KIMI_API_KEY"] = "synthetic-key"
	if st := probeAuthStatusWithEnv(ProviderKimi, home, getenv); st.State != AuthStateAuthenticated || st.Source != "KIMI_API_KEY" {
		t.Fatalf("env state = %+v, want authenticated via KIMI_API_KEY", st)
	}
	delete(env, "KIMI_API_KEY")

	cfgDir := filepath.Join(home, ".kimi-code")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "config.toml"), []byte("default_model = \"kimi-for-coding\"\n[providers.\"managed:kimi-code\"]\napi_key = \"synthetic\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if st := probeAuthStatusWithEnv(ProviderKimi, home, getenv); st.State != AuthStateAuthenticated {
		t.Fatalf("config.toml state = %+v, want authenticated", st)
	}
}

func TestKimiUpdatePlanAndLatestVersion(t *testing.T) {
	fakeLook := func(bin string) (string, error) { return "/usr/local/bin/" + bin, nil }

	nativePlan, err := ResolveUpdatePlan(ProviderKimi, "/Users/dev/.kimi-code/bin/kimi", InstallMethodNative, fakeLook)
	if err != nil {
		t.Fatalf("native plan error: %v", err)
	}
	if nativePlan.DisplayCommand != "kimi upgrade" {
		t.Fatalf("native DisplayCommand = %q, want kimi upgrade", nativePlan.DisplayCommand)
	}

	npmPlan, err := ResolveUpdatePlan(ProviderKimi, "/Users/dev/.nvm/versions/node/v22/bin/kimi", InstallMethodNpm, fakeLook)
	if err != nil {
		t.Fatalf("npm plan error: %v", err)
	}
	if npmPlan.DisplayCommand != "npm install -g @moonshot-ai/kimi-code@latest" {
		t.Fatalf("npm DisplayCommand = %q", npmPlan.DisplayCommand)
	}

	u := &CLIUpdater{
		HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.EscapedPath(), "@moonshot-ai%2Fkimi-code") {
				return jsonResponse(http.StatusOK, `{"version":"1.2.3"}`), nil
			}
			return jsonResponse(http.StatusNotFound, `{}`), nil
		})},
	}
	ver, _, err := u.CheckLatestVersion(context.Background(), ProviderKimi, "1.0.0")
	if err != nil || ver != "1.2.3" {
		t.Fatalf("CheckLatestVersion(kimi) = %q, %v; want 1.2.3", ver, err)
	}
}

func TestKimiAdditionalDirectoriesACPAndInteractive(t *testing.T) {
	workDir := t.TempDir()
	extraA := t.TempDir()
	extraB := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	t.Setenv("MYCODE_TEST_ACP_HELPER", "1")
	t.Setenv("MYCODE_TEST_ACP_SCENARIO", "kimi_add_dirs")

	var gotText strings.Builder
	h, err := startKimiACPWithArgs(
		context.Background(),
		exe,
		[]string{"-test.run=^TestHelperACPServer$"},
		RunRequest{
			Provider:     ProviderKimi,
			WorktreePath: workDir,
			AddDirs:      []string{extraA, extraB, extraA, " "},
			Prompt:       "Inspect extra dirs",
		},
		func(ev Event) {
			if ev.Kind == EventText {
				gotText.WriteString(ev.Text)
			}
			if ev.Kind == EventError {
				t.Errorf("unexpected error: %s", ev.Err)
			}
		},
	)
	if err != nil {
		t.Fatalf("startKimiACPWithArgs: %v", err)
	}
	<-h.Done()
	want := "addDirs=" + extraA + "," + extraB
	if gotText.String() != want {
		t.Fatalf("ACP additionalDirectories echoed %q, want %q", gotText.String(), want)
	}

	spec, err := BuildInteractiveCommand(RunRequest{
		Provider: ProviderKimi,
		AddDirs:  []string{extraA, extraB},
		Mode:     ModeKimiDefault,
	}, false)
	if err != nil {
		t.Fatalf("BuildInteractiveCommand: %v", err)
	}
	wantCmd := []string{"kimi", "--add-dir", extraA, "--add-dir", extraB}
	if !slices.Equal(spec.Command, wantCmd) {
		t.Fatalf("interactive command = %v, want %v", spec.Command, wantCmd)
	}
}

func TestProbeACPModelsForKimi(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	t.Setenv("MYCODE_TEST_ACP_HELPER", "1")
	t.Setenv("MYCODE_TEST_ACP_SCENARIO", "acp_models_kimi")

	models, err := probeACPModels(context.Background(), exe, []string{"-test.run=^TestHelperACPServer$"}, "kimi")
	if err != nil {
		t.Fatalf("probeACPModels: %v", err)
	}
	if len(models) != 2 {
		t.Fatalf("len(models) = %d, want 2: %+v", len(models), models)
	}
	if models[0].ID != "kimi-k3-pro" || models[0].Label != "Kimi K3 Pro" {
		t.Fatalf("models[0] = %+v", models[0])
	}
	if len(models[0].Efforts) != 2 || models[0].Efforts[0].Level != "low" || models[0].Efforts[1].Level != "high" {
		t.Fatalf("models[0].Efforts = %+v, want low/high", models[0].Efforts)
	}
}

func TestKimiQuotaParsingAndCredentials(t *testing.T) {
	payload := `{
		"user": {"membership": {"level": "LEVEL_ADVANCED"}},
		"usage": {"limit": "100", "used": "33", "remaining": "67", "resetTime": "2030-01-08T00:00:00Z"},
		"limits": [{
			"window": {"duration": 300, "timeUnit": "TIME_UNIT_MINUTE"},
			"detail": {"limit": "100", "used": "25", "remaining": "75", "resetTime": "2030-01-01T05:00:00Z"}
		}]
	}`
	q, err := parseKimiQuota([]byte(payload))
	if err != nil {
		t.Fatalf("parseKimiQuota: %v", err)
	}
	if q.Plan != "Advanced" {
		t.Fatalf("Plan = %q, want Advanced", q.Plan)
	}
	if len(q.Windows) != 2 {
		t.Fatalf("len(Windows) = %d, want 2: %+v", len(q.Windows), q.Windows)
	}
	if q.Windows[0].Minutes != 300 || q.Windows[0].UsedPercent != 25 {
		t.Fatalf("Windows[0] = %+v, want 300m @ 25%%", q.Windows[0])
	}
	if q.Windows[1].Minutes != quotaWeek || q.Windows[1].UsedPercent != 33 {
		t.Fatalf("Windows[1] = %+v, want weekly @ 33%%", q.Windows[1])
	}

	home := t.TempDir()
	cfgDir := filepath.Join(home, ".kimi-code")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "config.toml"), []byte("[providers.\"managed:kimi-code\"]\nbase_url = \"https://api.kimi.ai/coding/v1\"\napi_key = \"sk-kimi-synthetic\"\n"), 0o600); err != nil {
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
	got, err := src.read(context.Background(), CLIStatus{Provider: ProviderKimi, Installed: true})
	if err != nil {
		t.Fatalf("src.read(kimi): %v", err)
	}
	if gotHost != "api.kimi.ai" || gotAuth != "Bearer sk-kimi-synthetic" {
		t.Fatalf("request host=%q auth=%q, want api.kimi.ai / Bearer sk-kimi-synthetic", gotHost, gotAuth)
	}
	if len(got.Windows) != 2 {
		t.Fatalf("got quota = %+v", got)
	}
}

func TestKimiQuotaReadsCLIFileLoginsAndManagedUsage(t *testing.T) {
	for _, tc := range []struct {
		name, override, dir, credentials, config, wantHost string
	}{
		{name: "current CLI", dir: ".kimi-code", credentials: "kimi-code.json", wantHost: "api.kimi.com"},
		{name: "legacy with custom home", override: "KIMI_SHARE_DIR", dir: "legacy-kimi", credentials: "kimi-code.json", wantHost: "api.kimi.com"},
		{
			name: "scoped current login", override: "KIMI_CODE_HOME", dir: "custom-kimi",
			credentials: "kimi-code-env-0123456789abcdef.json", wantHost: "api.kimi.ai",
			config: "[providers.\"managed:kimi-code\"]\nbase_url = \"https://api.kimi.ai/coding/v1\"\n" +
				"[providers.\"managed:kimi-code\".oauth]\nstorage = \"file\"\nkey = \"oauth/kimi-code-env-0123456789abcdef\"\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			dir := filepath.Join(home, tc.dir)
			credentials := filepath.Join(dir, "credentials")
			if err := os.MkdirAll(credentials, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(credentials, tc.credentials), []byte(`{"access_token":"mock-kimi-login"}`), 0600); err != nil {
				t.Fatal(err)
			}
			if tc.config != "" {
				if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(tc.config), 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(credentials, "kimi-code.json"), []byte(`{"access_token":"mock-other-login"}`), 0600); err != nil {
					t.Fatal(err)
				}
			}
			source := quotaSource{
				home: home,
				getenv: func(name string) string {
					if name == tc.override {
						return dir
					}
					return ""
				},
				http: &http.Client{Transport: quotaTestTransport(func(r *http.Request) (*http.Response, error) {
					if r.URL.Host != tc.wantHost || r.URL.Path != "/coding/v1/usages" || r.Header.Get("Authorization") != "Bearer mock-kimi-login" {
						t.Errorf("wrong quota endpoint or credentials: %s", r.URL)
					}
					w := httptest.NewRecorder()
					w.WriteString(`{"usages":{"limit_5h":{"used_ratio":0,"reset_time":"2030-01-01T00:00:00Z"},"limit_7d":{"used_ratio":"0.4"},"limit_month_total":{"used_ratio":0.5},"limit_month_code":{"used_ratio":0.25}}}`)
					return w.Result(), nil
				})},
			}
			got, err := source.read(t.Context(), CLIStatus{Provider: ProviderKimi, Installed: true})
			want := []QuotaWindow{
				{Minutes: quotaFiveHours, ResetsAt: quotaTime("2030-01-01T00:00:00Z")},
				{Minutes: quotaWeek, UsedPercent: 40},
				{Name: "Kimi", Minutes: quotaMonth, UsedPercent: 50},
				{Name: "Kimi Code", Minutes: quotaMonth, UsedPercent: 25},
			}
			if err != nil || !slices.Equal(got.Windows, want) {
				t.Fatalf("quota = %+v, err = %v", got, err)
			}
		})
	}
}
