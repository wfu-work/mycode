package agent

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func jsonResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func textResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"text/plain"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestExtractVersion(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"2.1.70 (Claude Code)\n", "2.1.70"},
		{"codex-cli 0.174.0", "0.174.0"},
		{"rust-v0.174.0", "0.174.0"},
		{"agy 1.5.25 (abc1234)", "1.5.25"},
		{"v1.19.4", "1.19.4"},
		{"opencode 2.0.1-beta.3", "2.0.1-beta.3"},
		{"no version here", ""},
		{"", ""},
	}
	for _, tc := range cases {
		if got := ExtractVersion(tc.raw); got != tc.want {
			t.Errorf("ExtractVersion(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestCompareAndIsNewerVersion(t *testing.T) {
	cases := []struct {
		cur, latest string
		wantNewer   bool
	}{
		{"1.0.0", "1.0.1", true},
		{"1.0.0", "1.0.0", false},
		{"2.1.70", "2.1.69", false},
		{"v0.174.0", "rust-v0.175.0", true},
		{"1.2.0-beta.1", "1.2.0", true},
		{"1.2.0", "1.2.0-rc.1", false},
		{"1.2.0-alpha.1", "1.2.0-beta.1", true},
		{"", "1.0.0", false},
		{"1.0.0", "", false},
	}
	for _, tc := range cases {
		if got := IsNewerVersion(tc.cur, tc.latest); got != tc.wantNewer {
			t.Errorf("IsNewerVersion(%q, %q) = %v, want %v", tc.cur, tc.latest, got, tc.wantNewer)
		}
	}
}

func TestClassifyInstallPath(t *testing.T) {
	cases := []struct {
		paths []string
		want  InstallMethod
	}{
		{[]string{"/opt/homebrew/bin/codex", "/opt/homebrew/Caskroom/codex/0.174.0/codex"}, InstallMethodHomebrewCask},
		{[]string{"/opt/homebrew/bin/opencode", "/opt/homebrew/Cellar/opencode/1.19.0/bin/opencode"}, InstallMethodHomebrew},
		{[]string{"/Users/dev/.nvm/versions/node/v20.18.0/bin/claude"}, InstallMethodNpm},
		{[]string{`C:\Users\dev\AppData\Roaming\npm\codex.cmd`}, InstallMethodNpm},
		{[]string{"/Users/dev/Library/pnpm/codex"}, InstallMethodPnpm},
		{[]string{"/Users/dev/.bun/bin/claude"}, InstallMethodBun},
		{[]string{"/Users/dev/.config/yarn/global/node_modules/.bin/claude"}, InstallMethodYarn},
		{[]string{"/Users/dev/.local/bin/claude"}, InstallMethodNative},
		{[]string{"/Users/dev/.opencode/bin/opencode"}, InstallMethodNative},
		{[]string{"/Users/dev/.hermes/bin/hermes"}, InstallMethodNative},
		{[]string{"/Applications/Antigravity.app/Contents/Resources/app/bin/agy"}, InstallMethodNative},
		{[]string{"/usr/local/bin/custom-cli"}, InstallMethodUnknown},
	}
	for _, tc := range cases {
		if got := classifyInstallPath(tc.paths...); got != tc.want {
			t.Errorf("classifyInstallPath(%v) = %q, want %q", tc.paths, got, tc.want)
		}
	}
}

func TestResolveUpdatePlan(t *testing.T) {
	fakeLook := func(avail map[string]string) func(string) (string, error) {
		return func(name string) (string, error) {
			if p, ok := avail[name]; ok {
				return p, nil
			}
			return "", errors.New("not found")
		}
	}

	// Claude native uses built-in `claude update`.
	plan, err := ResolveUpdatePlan(ProviderClaude, "/Users/dev/.local/bin/claude", InstallMethodNative, fakeLook(nil))
	if err != nil {
		t.Fatalf("claude native plan: %v", err)
	}
	if plan.Command != "/Users/dev/.local/bin/claude" || strings.Join(plan.Args, " ") != "update" {
		t.Fatalf("unexpected claude native plan: %+v", plan)
	}

	// Claude npm uses `npm install -g @anthropic-ai/claude-code@latest` when npm is available.
	plan, err = ResolveUpdatePlan(ProviderClaude, "/Users/dev/.nvm/versions/node/v20/bin/claude", InstallMethodNpm, fakeLook(map[string]string{"npm": "/usr/local/bin/npm"}))
	if err != nil {
		t.Fatalf("claude npm plan: %v", err)
	}
	if plan.Command != "/usr/local/bin/npm" || plan.DisplayCommand != "npm install -g @anthropic-ai/claude-code@latest" {
		t.Fatalf("unexpected claude npm plan: %+v", plan)
	}

	// Claude npm falls back to built-in `claude update` when npm is missing.
	plan, err = ResolveUpdatePlan(ProviderClaude, "/Users/dev/.nvm/versions/node/v20/bin/claude", InstallMethodNpm, fakeLook(nil))
	if err != nil {
		t.Fatalf("claude npm fallback plan: %v", err)
	}
	if plan.Command != "/Users/dev/.nvm/versions/node/v20/bin/claude" || strings.Join(plan.Args, " ") != "update" {
		t.Fatalf("expected fallback to claude update, got %+v", plan)
	}

	// Codex Homebrew cask uses `brew upgrade --cask codex`.
	plan, err = ResolveUpdatePlan(ProviderCodex, "/opt/homebrew/bin/codex", InstallMethodHomebrewCask, fakeLook(map[string]string{"brew": "/opt/homebrew/bin/brew"}))
	if err != nil {
		t.Fatalf("codex brew cask plan: %v", err)
	}
	if plan.DisplayCommand != "brew upgrade --cask codex" {
		t.Fatalf("unexpected codex brew cask plan: %+v", plan)
	}

	// Codex native install uses built-in `codex update`.
	plan, err = ResolveUpdatePlan(ProviderCodex, "/usr/local/bin/codex", InstallMethodNative, fakeLook(nil))
	if err != nil {
		t.Fatalf("codex native update plan: %v", err)
	}
	if plan.Command != "/usr/local/bin/codex" || plan.DisplayCommand != "codex update" {
		t.Fatalf("unexpected codex native plan: %+v", plan)
	}
	// Codex with empty binPath and no package manager returns an actionable error.
	if _, err := ResolveUpdatePlan(ProviderCodex, "", InstallMethodUnknown, fakeLook(nil)); err == nil {
		t.Fatalf("expected error for codex with no binary and no package manager")
	}

	// Antigravity uses built-in `agy update`.
	plan, err = ResolveUpdatePlan(ProviderAntigravity, "/Users/dev/.antigravity/bin/agy", InstallMethodNative, fakeLook(nil))
	if err != nil {
		t.Fatalf("agy plan: %v", err)
	}
	if plan.Command != "/Users/dev/.antigravity/bin/agy" || strings.Join(plan.Args, " ") != "update" {
		t.Fatalf("unexpected agy plan: %+v", plan)
	}

	// OpenCode uses built-in `opencode upgrade`.
	plan, err = ResolveUpdatePlan(ProviderOpenCode, "/Users/dev/.opencode/bin/opencode", InstallMethodNative, fakeLook(nil))
	if err != nil {
		t.Fatalf("opencode plan: %v", err)
	}
	if plan.Command != "/Users/dev/.opencode/bin/opencode" || strings.Join(plan.Args, " ") != "upgrade" {
		t.Fatalf("unexpected opencode plan: %+v", plan)
	}

	// Hermes uses built-in `hermes update`.
	plan, err = ResolveUpdatePlan(ProviderHermes, "/Users/dev/.local/bin/hermes", InstallMethodNative, fakeLook(nil))
	if err != nil {
		t.Fatalf("hermes plan: %v", err)
	}
	if plan.Command != "/Users/dev/.local/bin/hermes" || strings.Join(plan.Args, " ") != "update" || plan.DisplayCommand != "hermes update" {
		t.Fatalf("unexpected hermes plan: %+v", plan)
	}
	plan, err = ResolveUpdatePlan(ProviderPi, "/test/bin/pi", InstallMethodNative, fakeLook(nil))
	if err != nil || plan.Command != "/test/bin/pi" || strings.Join(plan.Args, " ") != "update --self" {
		t.Fatalf("Pi plan = %+v, %v", plan, err)
	}
	plan, err = ResolveUpdatePlan(Provider("grok"), "/mock/bin/grok", InstallMethodNative, fakeLook(nil))
	if err != nil || plan.Command != "/mock/bin/grok" || strings.Join(plan.Args, " ") != "update" || plan.DisplayCommand != "grok update" {
		t.Fatalf("grok update plan = %+v, %v", plan, err)
	}
	for provider, name := range map[Provider]string{ProviderOhMyPi: "omp", ProviderCodeBuddy: "codebuddy", "copilot": "copilot", "qwen": "qwen", "kiro": "kiro-cli", "cline": "cline"} {
		bin := "/mock/bin/" + name
		plan, err := ResolveUpdatePlan(provider, bin, InstallMethodNative, fakeLook(nil))
		if err != nil || plan.Command != bin || strings.Join(plan.Args, " ") != "update" || plan.DisplayCommand != name+" update" {
			t.Errorf("%s update plan = %+v, %v", provider, plan, err)
		}
	}
}

func TestCLIUpdaterCheckLatestAndFallback(t *testing.T) {
	u := &CLIUpdater{
		HTTPClient: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				switch r.URL.String() {
				case "https://registry.npmjs.org/@anthropic-ai%2Fclaude-code/latest":
					return jsonResponse(200, `{"version":"2.1.90"}`), nil
				case "https://registry.npmjs.org/@openai%2Fcodex/latest":
					return jsonResponse(503, `{"error":"unavailable"}`), nil
				case "https://api.github.com/repos/openai/codex/releases/latest":
					return jsonResponse(200, `{"tag_name":"rust-v0.175.0","html_url":"https://github.com/openai/codex/releases/tag/rust-v0.175.0"}`), nil
				case "https://api.github.com/repos/google-antigravity/antigravity-cli/releases/latest":
					return jsonResponse(200, `{"tag_name":"v1.5.25","html_url":"https://github.com/google-antigravity/antigravity-cli/releases/tag/v1.5.25"}`), nil
				case "https://api.github.com/repos/anomalyco/opencode/releases/latest":
					return jsonResponse(403, `{"message":"rate limit"}`), nil
				case "https://registry.npmjs.org/opencode-ai/latest":
					return jsonResponse(200, `{"version":"1.20.2"}`), nil
				case "https://api.github.com/repos/NousResearch/hermes-agent/releases/latest":
					return jsonResponse(200, `{"tag_name":"v0.24.1","html_url":"https://github.com/NousResearch/hermes-agent/releases/tag/v0.24.1"}`), nil
				case "https://registry.npmjs.org/@earendil-works%2Fpi-coding-agent/latest":
					return jsonResponse(200, `{"version":"1.2.3"}`), nil
				case "https://registry.npmjs.org/@github%2Fcopilot/latest", "https://registry.npmjs.org/@qwen-code%2Fqwen-code/latest",
					"https://registry.npmjs.org/cline/latest", "https://desktop-release.q.us-east-1.amazonaws.com/latest/manifest.json",
					"https://registry.npmjs.org/@oh-my-pi%2Fpi-coding-agent/latest", "https://registry.npmjs.org/@tencent-ai%2Fcodebuddy-code/latest":
					return jsonResponse(200, `{"version":"9.8.7"}`), nil
				case "https://x.ai/cli/unified/latest":
					return textResponse(200, "2.0.99\n"), nil
				default:
					return textResponse(404, "not found"), nil
				}
			}),
		},
	}
	for _, provider := range []Provider{ProviderOhMyPi, ProviderCodeBuddy, "copilot", "qwen", "kiro", "cline"} {
		latest, url, err := u.CheckLatestVersion(t.Context(), provider, "1.0.0")
		if err != nil || latest != "9.8.7" || url == "" {
			t.Errorf("%s latest = (%q, %q, %v), want 9.8.7", provider, latest, url, err)
		}
	}

	// Claude from npm primary.
	latest, url, err := u.CheckLatestVersion(context.Background(), ProviderClaude, "2.1.70")
	if err != nil || latest != "2.1.90" || url == "" {
		t.Fatalf("claude latest = (%q, %q, %v), want 2.1.90", latest, url, err)
	}

	// Codex falls back to GitHub Releases when npm returns 503.
	latest, url, err = u.CheckLatestVersion(context.Background(), ProviderCodex, "0.174.0")
	if err != nil || latest != "0.175.0" || !strings.Contains(url, "openai/codex") {
		t.Fatalf("codex fallback = (%q, %q, %v), want 0.175.0", latest, url, err)
	}

	// Antigravity from GitHub Releases.
	latest, url, err = u.CheckLatestVersion(context.Background(), ProviderAntigravity, "1.5.20")
	if err != nil || latest != "1.5.25" || !strings.Contains(url, "antigravity-cli") {
		t.Fatalf("agy latest = (%q, %q, %v), want 1.5.25", latest, url, err)
	}

	// OpenCode falls back to npm when GitHub returns 403 rate limit.
	latest, url, err = u.CheckLatestVersion(context.Background(), ProviderOpenCode, "1.19.4")
	if err != nil || latest != "1.20.2" || url == "" {
		t.Fatalf("opencode fallback = (%q, %q, %v), want 1.20.2", latest, url, err)
	}

	// Hermes from GitHub Releases.
	latest, url, err = u.CheckLatestVersion(context.Background(), ProviderHermes, "0.23.0")
	if err != nil || latest != "0.24.1" || !strings.Contains(url, "NousResearch/hermes-agent") {
		t.Fatalf("hermes latest = (%q, %q, %v), want 0.24.1", latest, url, err)
	}
	latest, _, err = u.CheckLatestVersion(context.Background(), ProviderPi, "1.2.2")
	if err != nil || latest != "1.2.3" {
		t.Fatalf("Pi latest = %q, %v", latest, err)
	}
	latest, url, err = u.CheckLatestVersion(context.Background(), Provider("grok"), "2.0.98")
	if err != nil || latest != "2.0.99" || url == "" {
		t.Fatalf("grok latest = (%q, %q, %v), want 2.0.99", latest, url, err)
	}
}

func TestCLIUpdaterCheckProviderAndRunUpdate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test is unix-only")
	}
	dir := t.TempDir()
	versionFile := filepath.Join(dir, "ver.txt")
	if err := os.WriteFile(versionFile, []byte("2.1.70 (Claude Code)\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fakeBin := filepath.Join(dir, "claude")
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = \"--version\" ]; then\n" +
		"  cat " + versionFile + "\n" +
		"  exit 0\n" +
		"fi\n" +
		"if [ \"$1\" = \"update\" ]; then\n" +
		"  echo \"Downloading Claude Code 2.1.90...\"\n" +
		"  echo \"Installing update...\" >&2\n" +
		"  printf '2.1.90 (Claude Code)\\n' > " + versionFile + "\n" +
		"  echo \"Updated successfully.\"\n" +
		"  exit 0\n" +
		"fi\n" +
		"exit 1\n"
	if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	u := &CLIUpdater{
		HTTPClient: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return jsonResponse(200, `{"version":"2.1.90"}`), nil
			}),
		},
		LookPath: func(name string) (string, error) {
			return "", errors.New("no pkg manager")
		},
	}

	st := CLIStatus{Provider: ProviderClaude, Binary: "claude", Installed: true, Path: fakeBin}
	info := u.CheckProvider(context.Background(), st)
	if info.CheckError != "" {
		t.Fatalf("unexpected CheckError: %s", info.CheckError)
	}
	if info.CurrentVersion != "2.1.70" || info.LatestVersion != "2.1.90" || !info.UpdateAvailable {
		t.Fatalf("unexpected CheckProvider result: %+v", info)
	}
	if info.UpdatePlan.Command != fakeBin {
		t.Fatalf("expected native update plan targeting %s, got %+v", fakeBin, info.UpdatePlan)
	}

	var mu sync.Mutex
	var logs []string
	err := u.RunUpdate(context.Background(), info.UpdatePlan, func(line string) {
		mu.Lock()
		logs = append(logs, line)
		mu.Unlock()
	})
	if err != nil {
		t.Fatalf("RunUpdate failed: %v", err)
	}
	joined := strings.Join(logs, "\n")
	if !strings.Contains(joined, "Downloading Claude Code 2.1.90") || !strings.Contains(joined, "Updated successfully.") {
		t.Fatalf("expected streamed stdout/stderr logs, got: %q", joined)
	}

	// Re-checking after update reports up to date at 2.1.90.
	after := u.CheckProvider(context.Background(), st)
	if after.CurrentVersion != "2.1.90" || after.UpdateAvailable {
		t.Fatalf("expected up-to-date 2.1.90 after update, got %+v", after)
	}
}

func TestCLIUpdaterRunUpdateCancellation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test is unix-only")
	}
	dir := t.TempDir()
	fakeBin := filepath.Join(dir, "slow-update")
	script := "#!/bin/sh\necho started\nsleep 30\n"
	if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var started bytes.Buffer
	startedCh := make(chan struct{}, 1)
	u := NewCLIUpdater()
	errCh := make(chan error, 1)
	go func() {
		errCh <- u.RunUpdate(ctx, UpdatePlan{Command: fakeBin}, func(line string) {
			started.WriteString(line)
			select {
			case startedCh <- struct{}{}:
			default:
			}
		})
	}()

	select {
	case <-startedCh:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for fake update process to start")
	}
	cancel()

	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for canceled update process to terminate")
	}
}
