package mycodeui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"mycode/internal/agent"

	"github.com/egoist/mygo/ui"
)

type stubRoundTripper func(*http.Request) (*http.Response, error)

func (f stubRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func stubJSONResp(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func waitForAgentPhase(t *testing.T, app *App, tester *ui.Tester, prov Provider, want AgentUpdatePhase) {
	t.Helper()
	frameUntil(t, tester, fmt.Sprintf("%s agent update phase %v", prov, want), func() bool {
		entry := app.AgentUpdates[prov]
		if entry == nil {
			return false
		}
		if entry.Phase == AgentUpdateError && want != AgentUpdateError {
			t.Fatalf("unexpected AgentUpdateError for %s while waiting for %v: %s", prov, want, entry.ErrorMsg)
		}
		return entry.Phase == want
	})
}

func TestAgentUpdatesSettingsSidebarAndInAppUpgradeFlow(t *testing.T) {
	var mu sync.Mutex
	versions := map[agent.Provider]string{
		agent.ProviderClaude:      "2.1.70",
		agent.ProviderCodex:       "0.174.0",
		agent.ProviderAntigravity: "1.5.25",
	}

	updater := &agent.CLIUpdater{
		HTTPClient: &http.Client{
			Transport: stubRoundTripper(func(r *http.Request) (*http.Response, error) {
				switch r.URL.String() {
				case "https://registry.npmjs.org/@anthropic-ai%2Fclaude-code/latest":
					return stubJSONResp(200, `{"version":"2.1.90"}`), nil
				case "https://registry.npmjs.org/@openai%2Fcodex/latest":
					return stubJSONResp(200, `{"version":"0.175.0"}`), nil
				case "https://api.github.com/repos/google-antigravity/antigravity-cli/releases/latest":
					return stubJSONResp(200, `{"tag_name":"v1.5.25","html_url":"https://github.com/google-antigravity/antigravity-cli/releases/tag/v1.5.25"}`), nil
				default:
					return stubJSONResp(404, `{}`), nil
				}
			}),
		},
		LookPath: func(name string) (string, error) {
			switch name {
			case "npm":
				return "/usr/local/bin/npm", nil
			case "brew":
				return "/opt/homebrew/bin/brew", nil
			default:
				return "", errors.New("not found")
			}
		},
		ProbeVersionFn: func(ctx context.Context, p agent.Provider, binPath string) (string, error) {
			mu.Lock()
			defer mu.Unlock()
			return versions[p], nil
		},
		RunUpdateFn: func(ctx context.Context, plan agent.UpdatePlan, onLog func(string)) error {
			if onLog != nil {
				onLog("Fetching latest package metadata…")
				onLog("Installing updated binary…")
			}
			mu.Lock()
			switch plan.Provider {
			case agent.ProviderClaude:
				versions[agent.ProviderClaude] = "2.1.90"
			case agent.ProviderCodex:
				versions[agent.ProviderCodex] = "0.175.0"
			}
			mu.Unlock()
			if onLog != nil {
				onLog("Done.")
			}
			return nil
		},
	}

	app, tester := newHeadlessApp(false, "zh-Hans")
	app.AgentUpdater = updater
	app.CLIStatus = map[agent.Provider]agent.CLIStatus{
		agent.ProviderClaude:      {Provider: agent.ProviderClaude, Binary: "claude", Installed: true, Path: "/Users/dev/.nvm/versions/node/v20/bin/claude"},
		agent.ProviderCodex:       {Provider: agent.ProviderCodex, Binary: "codex", Installed: true, Path: "/opt/homebrew/Caskroom/codex/0.174.0/codex"},
		agent.ProviderAntigravity: {Provider: agent.ProviderAntigravity, Binary: "agy", Installed: true, Path: "/Users/dev/.antigravity/bin/agy"},
		agent.ProviderOpenCode:    {Provider: agent.ProviderOpenCode, Binary: "opencode", Installed: false},
	}

	var openedURL string
	app.openURLFunc = func(u string) { openedURL = u }

	// Open Settings -> Agents and trigger Check Updates.
	app.SettingsSection = settingsSecAgents
	app.OpenSettings()
	tester.Frame()

	if err := tester.Click("检查更新"); err != nil {
		t.Fatalf("click 检查更新: %v", err)
	}
	waitForAgentPhase(t, app, tester, ProviderClaude, AgentUpdateAvailable)
	waitForAgentPhase(t, app, tester, ProviderCodex, AgentUpdateAvailable)
	waitForAgentPhase(t, app, tester, ProviderAntigravity, AgentUpdateUpToDate)
	tester.Frame()
	tester.Advance(260 * time.Millisecond)

	if !tester.HasText("v2.1.70 → v2.1.90") {
		t.Fatalf("expected Claude version transition text in Settings -> Agents")
	}
	if !tester.HasText("全部更新 (2)") {
		t.Fatalf("expected Update All (2) button when 2 agents have updates")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-agent-updates-light-zh.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		tester.Advance(260 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-agent-updates-dark-zh.png"), tester.Image())
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
	}

	// Open Claude release notes icon button.
	if err := tester.Click("Claude 更新日志"); err != nil {
		t.Fatalf("click Claude release notes: %v", err)
	}
	if !strings.Contains(openedURL, "claude-code") {
		t.Fatalf("expected Claude changelog URL, got %q", openedURL)
	}

	// Close Settings -> sidebar Local Service popover exposes the agent update entry;
	// clicking it returns to Settings -> Agents.
	app.closeSettings()
	tester.Frame()
	tester.Advance(260 * time.Millisecond)
	if err := tester.Click("本地服务"); err != nil {
		t.Fatalf("open sidebar local service popover: %v", err)
	}
	if !tester.HasText("2 个智能体可更新") {
		t.Fatalf("expected sidebar agent update entry '2 个智能体可更新' in local service popover")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-agent-updates-sidebar-zh.png"), tester.Image())
	}
	if err := tester.Click("2 个智能体可更新"); err != nil {
		t.Fatalf("click sidebar agent update entry: %v", err)
	}
	tester.Frame()
	if !app.ShowSettings || app.SettingsSection != settingsSecAgents {
		t.Fatalf("expected clicking sidebar update entry to open Settings -> Agents, got show=%v sec=%d", app.ShowSettings, app.SettingsSection)
	}

	// Update Claude inside MyCode and verify live logs + updated version state.
	if err := tester.Click("更新 Claude"); err != nil {
		t.Fatalf("click 更新 Claude: %v", err)
	}
	waitForAgentPhase(t, app, tester, ProviderClaude, AgentUpdateUpdated)
	tester.Frame()
	tester.Advance(260 * time.Millisecond)
	if !tester.HasText("已更新至 v2.1.90") {
		t.Fatalf("expected '已更新至 v2.1.90' after Claude update")
	}
	if !tester.HasText("已将 Claude Code 更新至 v2.1.90") {
		t.Fatalf("expected localized zh-Hans toast after Claude update")
	}
	if !tester.HasText("npm install -g @anthropic-ai/claude-code@latest") {
		t.Fatalf("expected update command log line in inset")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-agent-updated-logs-zh.png"), tester.Image())
	}

	// Collapse logs and verify toggle works.
	if err := tester.Click("Claude 收起日志"); err != nil {
		t.Fatalf("click hide logs: %v", err)
	}
	if app.AgentUpdates[ProviderClaude].LogsOpen {
		t.Fatalf("expected Claude LogsOpen=false after clicking hide logs")
	}

	// Remaining single update (Codex) shows single-agent entry in Local Service popover.
	app.closeSettings()
	tester.Frame()
	if err := tester.Click("本地服务"); err != nil {
		t.Fatalf("reopen sidebar local service popover: %v", err)
	}
	if !tester.HasText("Codex v0.175.0 可更新") {
		t.Fatalf("expected single-agent update entry for Codex v0.175.0")
	}
}

func TestAgentUpdateErrorRetryAndCancel(t *testing.T) {
	failOnce := true
	blockCh := make(chan struct{})
	startedCh := make(chan struct{}, 1)

	updater := &agent.CLIUpdater{
		HTTPClient: &http.Client{
			Transport: stubRoundTripper(func(r *http.Request) (*http.Response, error) {
				switch r.URL.String() {
				case "https://registry.npmjs.org/@anthropic-ai%2Fclaude-code/latest":
					return stubJSONResp(200, `{"version":"2.2.0"}`), nil
				case "https://registry.npmjs.org/@openai%2Fcodex/latest":
					return stubJSONResp(200, `{"version":"0.180.0"}`), nil
				default:
					return stubJSONResp(404, `{}`), nil
				}
			}),
		},
		LookPath: func(name string) (string, error) {
			if name == "npm" {
				return "/usr/local/bin/npm", nil
			}
			return "", errors.New("not found")
		},
		ProbeVersionFn: func(ctx context.Context, p agent.Provider, binPath string) (string, error) {
			if p == agent.ProviderClaude {
				if failOnce {
					return "2.1.0", nil
				}
				return "2.2.0", nil
			}
			return "0.170.0", nil
		},
		RunUpdateFn: func(ctx context.Context, plan agent.UpdatePlan, onLog func(string)) error {
			if plan.Provider == agent.ProviderClaude {
				if failOnce {
					failOnce = false
					if onLog != nil {
						onLog("EACCES: permission denied")
					}
					return errors.New("permission denied")
				}
				if onLog != nil {
					onLog("Updated claude to 2.2.0")
				}
				return nil
			}
			select {
			case startedCh <- struct{}{}:
			default:
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-blockCh:
				return nil
			}
		},
	}

	app, tester := newHeadlessApp(false, "en")
	app.AgentUpdater = updater
	app.CLIStatus = map[agent.Provider]agent.CLIStatus{
		agent.ProviderClaude: {Provider: agent.ProviderClaude, Binary: "claude", Installed: true, Path: "/Users/dev/.local/bin/claude"},
		agent.ProviderCodex:  {Provider: agent.ProviderCodex, Binary: "codex", Installed: true, Path: "/Users/dev/.nvm/versions/node/v20/bin/codex"},
	}

	// Open via Command Palette -> filter and click Check Agent Updates.
	app.OpenCommandPalette()
	app.CommandPalette.Query = "agent update"
	app.Sync()
	tester.Frame()
	if err := tester.Click("Check Agent Updates"); err != nil {
		t.Fatalf("click Check Agent Updates in command palette: %v", err)
	}
	waitForAgentPhase(t, app, tester, ProviderClaude, AgentUpdateAvailable)
	waitForAgentPhase(t, app, tester, ProviderCodex, AgentUpdateAvailable)
	tester.Frame()

	// Trigger Claude update -> fails first time -> shows Retry button -> Retry succeeds.
	if err := tester.Click("Update Claude"); err != nil {
		t.Fatalf("click Update Claude: %v", err)
	}
	waitForAgentPhase(t, app, tester, ProviderClaude, AgentUpdateError)
	tester.Frame()
	if !tester.HasText("permission denied") {
		t.Fatalf("expected error detail text in inset")
	}
	if err := tester.Click("Retry Claude update"); err != nil {
		t.Fatalf("click Retry Claude update: %v", err)
	}
	waitForAgentPhase(t, app, tester, ProviderClaude, AgentUpdateUpdated)
	tester.Frame()
	if !tester.HasText("Updated to v2.2.0") {
		t.Fatalf("expected 'Updated to v2.2.0' after retry")
	}

	// Start Codex update -> cancel while running -> returns to AgentUpdateAvailable.
	if err := tester.Click("Update Codex"); err != nil {
		t.Fatalf("click Update Codex: %v", err)
	}
	select {
	case <-startedCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for Codex update to start")
	}
	tester.Frame()
	if err := tester.Click("Cancel Codex update"); err != nil {
		t.Fatalf("click Cancel Codex update: %v", err)
	}
	waitForAgentPhase(t, app, tester, ProviderCodex, AgentUpdateAvailable)
	close(blockCh)
}

func TestAgentInstallFlowCopyErrorCancelAndPostInstallDetection(t *testing.T) {
	var mu sync.Mutex
	openCodeInstalled := false
	failOpenCodeOnce := true
	hermesBlockCh := make(chan struct{})
	hermesStartedCh := make(chan struct{}, 1)
	var ranPlans []agent.UpdatePlan

	updater := &agent.CLIUpdater{
		LookPath: func(name string) (string, error) {
			switch name {
			case "curl":
				return "/usr/bin/curl", nil
			case "bash":
				return "/bin/bash", nil
			case "sh":
				return "/bin/sh", nil
			case "pwsh.exe", "powershell.exe":
				return `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`, nil
			case "npm":
				return "/usr/local/bin/npm", nil
			default:
				return "", errors.New("not found")
			}
		},
		ProbeVersionFn: func(ctx context.Context, p agent.Provider, binPath string) (string, error) {
			if p == agent.ProviderOpenCode {
				return "1.22.0", nil
			}
			return "1.0.0", nil
		},
		ProbeAuthFn: func(p agent.Provider) agent.AuthStatus {
			if p == agent.ProviderOpenCode {
				return agent.AuthStatus{Provider: p, State: agent.AuthStateUnauthenticated}
			}
			return agent.AuthStatus{Provider: p, State: agent.AuthStateUnknown}
		},
		DetectCLIsFn: func() map[agent.Provider]agent.CLIStatus {
			mu.Lock()
			defer mu.Unlock()
			out := map[agent.Provider]agent.CLIStatus{
				agent.ProviderClaude: {Provider: agent.ProviderClaude, Binary: "claude", Installed: true, Path: "/Users/dev/.local/bin/claude"},
				agent.ProviderHermes: {Provider: agent.ProviderHermes, Binary: "hermes", Installed: false},
				agent.ProviderZCode:  {Provider: agent.ProviderZCode, Binary: "zcode", Installed: false},
			}
			if openCodeInstalled {
				out[agent.ProviderOpenCode] = agent.CLIStatus{
					Provider:  agent.ProviderOpenCode,
					Binary:    "opencode",
					Installed: true,
					Path:      "/Users/dev/.opencode/bin/opencode",
				}
			} else {
				out[agent.ProviderOpenCode] = agent.CLIStatus{
					Provider:  agent.ProviderOpenCode,
					Binary:    "opencode",
					Installed: false,
				}
			}
			return out
		},
		RunUpdateFn: func(ctx context.Context, plan agent.UpdatePlan, onLog func(string)) error {
			mu.Lock()
			ranPlans = append(ranPlans, plan)
			mu.Unlock()
			switch plan.Provider {
			case agent.ProviderOpenCode:
				mu.Lock()
				shouldFail := failOpenCodeOnce
				failOpenCodeOnce = false
				mu.Unlock()
				if shouldFail {
					if onLog != nil {
						onLog("curl: (6) Could not resolve host")
					}
					return errors.New("network unreachable")
				}
				if onLog != nil {
					onLog("Downloading OpenCode v1.22.0…")
					onLog("Installed to ~/.opencode/bin/opencode")
				}
				mu.Lock()
				openCodeInstalled = true
				mu.Unlock()
				return nil

			case agent.ProviderZCode:
				// Succeeds without putting zcode on PATH to test post-install detection guard.
				if onLog != nil {
					onLog("Installed zcode-app-cli")
				}
				return nil

			case agent.ProviderHermes:
				select {
				case hermesStartedCh <- struct{}{}:
				default:
				}
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-hermesBlockCh:
					return nil
				}
			}
			return nil
		},
	}

	app, tester := newHeadlessApp(false, "zh-Hans")
	registerOfficialTestAgentPlugins(t, app, ProviderOpenCode, ProviderHermes, ProviderZCode)
	app.AgentUpdater = updater
	app.CLIStatus = map[agent.Provider]agent.CLIStatus{
		agent.ProviderClaude:   {Provider: agent.ProviderClaude, Binary: "claude", Installed: true, Path: "/Users/dev/.local/bin/claude"},
		agent.ProviderOpenCode: {Provider: agent.ProviderOpenCode, Binary: "opencode", Installed: false},
		agent.ProviderHermes:   {Provider: agent.ProviderHermes, Binary: "hermes", Installed: false},
		agent.ProviderZCode:    {Provider: agent.ProviderZCode, Binary: "zcode", Installed: false},
	}
	app.EnabledAgents = map[Provider]bool{
		ProviderClaude: true,
	}
	app.agentUpdateChecked = true

	app.SettingsSection = settingsSecAgents
	app.OpenSettings()
	tester.Frame()
	tester.Advance(260 * time.Millisecond)

	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-agent-install-idle-light-zh.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		tester.Advance(260 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-agent-install-idle-dark-zh.png"), tester.Image())
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
	}

	// Copy install command button shows toast without starting installation.
	if err := tester.Click("复制 OpenCode 安装命令"); err != nil {
		t.Fatalf("click copy OpenCode install command: %v", err)
	}
	tester.Frame()
	if !tester.HasText("已复制安装命令") {
		t.Fatalf("expected copied install command toast")
	}

	// Click Install OpenCode -> fails first time -> shows error + Retry button.
	if err := tester.Click("安装 OpenCode"); err != nil {
		t.Fatalf("click 安装 OpenCode: %v", err)
	}
	waitForAgentPhase(t, app, tester, ProviderOpenCode, AgentUpdateError)
	tester.Frame()
	if !tester.HasText("安装失败") || !tester.HasText("network unreachable") {
		t.Fatalf("expected install failure status and error message in inset")
	}

	// Retry OpenCode install -> succeeds, detects CLI, enables agent, shows version + auth badge.
	if err := tester.Click("重试安装 OpenCode"); err != nil {
		t.Fatalf("click 重试安装 OpenCode: %v", err)
	}
	waitForAgentPhase(t, app, tester, ProviderOpenCode, AgentUpdateInstalled)
	tester.Frame()
	tester.Advance(260 * time.Millisecond)

	if !app.CLIStatus[agent.ProviderOpenCode].Installed {
		t.Fatalf("expected OpenCode CLIStatus.Installed=true after install")
	}
	if !app.EnabledAgents[ProviderOpenCode] {
		t.Fatalf("expected newly installed OpenCode to be auto-enabled")
	}
	if !tester.HasText("已安装 v1.22.0") {
		t.Fatalf("expected '已安装 v1.22.0' after OpenCode install")
	}
	if !tester.HasText("需登录") {
		t.Fatalf("expected '需登录' auth badge after installing unauthenticated OpenCode")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-agent-installed-light-zh.png"), tester.Image())
	}

	// ZCode installer exits 0 without placing binary on PATH -> surfaces installNotDetected error.
	tester.Scroll(ui.Point{X: 700, Y: 400}, 0, 600)
	tester.Frame()
	if err := tester.Click("安装 ZCode"); err != nil {
		t.Fatalf("click 安装 ZCode: %v", err)
	}
	waitForAgentPhase(t, app, tester, ProviderZCode, AgentUpdateError)
	tester.Frame()
	if !strings.Contains(app.AgentUpdates[ProviderZCode].ErrorMsg, "zcode") {
		t.Fatalf("expected missing binary hint for zcode, got %q", app.AgentUpdates[ProviderZCode].ErrorMsg)
	}

	// Start Hermes install -> close Settings -> sidebar shows quiet installing pill -> return and cancel.
	if err := tester.Click("安装 Hermes"); err != nil {
		t.Fatalf("click 安装 Hermes: %v", err)
	}
	select {
	case <-hermesStartedCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for Hermes install to start")
	}
	tester.Frame()
	app.closeSettings()
	tester.Frame()
	tester.Advance(260 * time.Millisecond)
	if err := tester.Click("本地服务"); err != nil {
		t.Fatalf("open local service popover: %v", err)
	}
	tester.Advance(260 * time.Millisecond)
	if !tester.HasText("正在安装 Hermes…") {
		t.Fatalf("expected sidebar pill '正在安装 Hermes…' while Hermes is installing")
	}
	if err := tester.Click("正在安装 Hermes…"); err != nil {
		t.Fatalf("click sidebar installing pill: %v", err)
	}
	tester.Frame()
	tester.Scroll(ui.Point{X: 700, Y: 400}, 0, 600)
	tester.Frame()
	if err := tester.Click("取消安装 Hermes"); err != nil {
		t.Fatalf("click 取消安装 Hermes: %v", err)
	}
	waitForAgentPhase(t, app, tester, ProviderHermes, AgentUpdateIdle)
	close(hermesBlockCh)

	mu.Lock()
	defer mu.Unlock()
	if len(ranPlans) < 4 {
		t.Fatalf("expected at least 4 install executions, got %d", len(ranPlans))
	}
}
