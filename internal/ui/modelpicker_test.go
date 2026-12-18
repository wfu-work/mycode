package mycodeui

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/storage"

	"github.com/egoist/mygo/ui"
)

func TestCodexAdvancedEffortLabels(t *testing.T) {
	for _, locale := range []string{"zh-Hans", "en"} {
		t.Run(locale, func(t *testing.T) {
			app, tester := newHeadlessApp(locale == "zh-Hans", locale)
			defer app.Close()
			thread := app.activeThread()
			thread.Provider, thread.ModelID, thread.Effort = ProviderCodex, "", ""
			model := agent.ModelChoice{ID: "sample", Label: "Sample", IconKind: "codex", DefaultEffort: "xhigh"}
			for _, level := range []string{"low", "medium", "high", "xhigh", "max", "ultra", "persistent"} {
				model.Efforts = append(model.Efforts, agent.EffortOption{Level: level, Label: level})
			}
			app.ProviderModels[ProviderCodex] = []agent.ModelChoice{model}
			app.Sync()
			tester.Frame()
			for _, label := range []string{"Codex ▾", "Sample"} {
				if err := tester.Click(label); err != nil {
					t.Fatal(err)
				}
			}
			tester.Advance(300 * time.Millisecond)
			for _, label := range []string{app.t("model.effort.xhigh"), "Max", "Ultra", "Persistent"} {
				if !tester.HasExactText(label) {
					t.Errorf("missing Codex effort %q", label)
				}
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "codex-effort-"+locale+".png"), tester.Image())
			}
			if err := tester.Click("Persistent"); err != nil {
				t.Fatal(err)
			}
			if thread.Effort != "persistent" || !tester.HasExactText("Codex · Sample · Persistent ▾") {
				t.Fatalf("unexpected effort %q or composer label %q", thread.Effort, thread.ModelLabel)
			}
			if got := app.localizedEffortLabel(ProviderClaude, "max", "Max"); got != app.t("model.effort.max") {
				t.Errorf("Claude effort label changed to %q", got)
			}
		})
	}
}

func TestBlankModelPickerColumns(t *testing.T) {
	app, tester := newHeadlessApp(true, "zh-Hans")
	defer app.Close()
	tester.Resize(880, 580)
	app.EnabledAgents = map[Provider]bool{ProviderClaude: true, ProviderCodex: true, ProviderAntigravity: true, ProviderOpenCode: true}
	app.Sync()
	tester.Frame()
	for _, label := range []string{"新对话", "Claude ▾", "Antigravity ›"} {
		if err := tester.Click(label); err != nil {
			t.Fatal(err)
		}
		tester.Advance(300 * time.Millisecond)
	}
	first, okFirst := tester.Find("Claude ›")
	selected, okSelected := tester.Find("Antigravity ›")
	model, okModel := tester.Find("Gemini 4 Neon")
	if !okFirst || !okSelected || !okModel || first.X != selected.X || first.Y >= selected.Y || selected.X+selected.W >= model.X {
		t.Fatalf("expected agents down the left and models on the right, got %+v, %+v, %+v", first, selected, model)
	}
	if tester.HasText(app.t("model.newAgentChat")) || app.activeTab().NewProvider != ProviderClaude {
		t.Fatal("browsing agents in a blank tab should not offer handoff or commit a selection")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "blank-model-picker-compact.png"), tester.Image())
	}
}

func TestModelPickerStaysInPlaceWhenSwitchingAgents(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	registerOfficialTestAgentPlugins(t, app, ProviderOpenCode)
	app.EnabledAgents = map[Provider]bool{ProviderClaude: true, ProviderCodex: true, ProviderOpenCode: true}
	app.ProviderModels = map[Provider][]agent.ModelChoice{
		ProviderCodex: {{ID: "small", Label: "Small"}},
		ProviderOpenCode: {
			{ID: "a", Label: "Model A"}, {ID: "b", Label: "Model B"},
			{ID: "c", Label: "Model C"}, {ID: "d", Label: "Model D"},
			{ID: "e", Label: "Model E"}, {ID: "f", Label: "Model F"},
			{ID: "g", Label: "Model G"},
		},
	}
	app.Sync()
	tester.Frame()
	if err := tester.Click("Claude ▾"); err != nil {
		t.Fatal(err)
	}
	tester.Advance(500 * time.Millisecond)
	title := app.t("handoff.switch")
	start, ok := tester.Find(title)
	if !ok {
		t.Fatal("missing agent switcher")
	}
	check := func(model string) {
		t.Helper()
		if !tester.HasExactText(model) {
			t.Fatalf("missing model %q", model)
		}
		if got, ok := tester.Find(title); !ok || got != start {
			t.Errorf("switcher moved while showing %s: got %+v, want %+v", model, got, start)
		}
	}
	for _, tc := range []struct{ button, model string }{{"Codex ›", "Small"}, {"OpenCode ›", "Model A"}} {
		if err := tester.Click(tc.button); err != nil {
			t.Fatal(err)
		}
		check(tc.model)
		if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
			savePNG(t, filepath.Join(dir, "agent-switch-"+tc.model+".png"), tester.Image())
		}
		tester.Advance(500 * time.Millisecond)
		check(tc.model)
	}
	first, _ := tester.Find("Model A")
	last, ok := tester.Find("Model G")
	if !ok {
		t.Fatal("missing final model")
	}
	tester.Scroll(first.Center(), 0, 1000)
	if got, ok := tester.Find("Model G"); !ok || got.Y >= last.Y {
		t.Fatal("long model list did not scroll")
	}
	app.ProviderModels[ProviderOpenCode] = []agent.ModelChoice{{ID: "updated", Label: "Updated"}}
	app.markOverlays()
	tester.Frame()
	check("Updated")
}

func TestModelPickerKeepsAgentScrollPosition(t *testing.T) {
	app, tester := newHeadlessApp(true, "en")
	registerOfficialTestAgentPlugins(t, app, ProviderOpenCode, ProviderHermes, ProviderZCode, ProviderPi, ProviderMiMoCode, ProviderKimi, ProviderDSH, ProviderDroid, ProviderOhMyPi, ProviderCodeBuddy)
	app.Sync()
	tester.Frame()
	if err := tester.Click("Claude ▾"); err != nil {
		t.Fatal(err)
	}
	tester.Advance(500 * time.Millisecond)
	first, _ := tester.Find("Claude ›")
	tester.Scroll(first.Center(), 0, 1000)
	last, ok := tester.Find("CodeBuddy ›")
	if !ok {
		t.Fatal("missing last agent")
	}
	if err := tester.Click("CodeBuddy ›"); err != nil {
		t.Fatal(err)
	}
	if got, ok := tester.Find("CodeBuddy ›"); !ok || got != last {
		t.Fatalf("selected agent moved from %+v to %+v", last, got)
	}
}

func TestModelPickerAgentSearch(t *testing.T) {
	for _, locale := range []string{"zh-Hans", "en"} {
		t.Run(locale, func(t *testing.T) {
			app, tester := newHeadlessApp(locale == "en", locale)
			registerOfficialTestAgentPlugins(t, app, ProviderOpenCode, ProviderGrok, ProviderCodeBuddy)
			if locale == "en" {
				tester.Resize(880, 580)
			}
			thread := app.activeThread()
			thread.Provider = ProviderCodex
			app.EnabledAgents[ProviderGrok] = true
			app.Sync()
			tester.Frame()
			click := func(label string) {
				t.Helper()
				if err := tester.Click(label); err != nil {
					t.Fatal(err)
				}
				tester.Advance(250 * time.Millisecond)
			}
			shot := func(name string) {
				if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
					savePNG(t, filepath.Join(dir, "agent-picker-"+name+"-"+locale+".png"), tester.Image())
				}
			}
			click("Codex ▾")
			shot("models")
			click("Claude ›")
			click("Claude Opus")
			click(app.t("model.newAgentChat"))
			shot("agents")
			left, okLeft := tester.Find("Claude")
			right, okRight := tester.Find("Antigravity")
			if !okLeft || !okRight || left.Y != right.Y || left.X+left.W >= right.X {
				t.Fatalf("expected two columns, got %+v and %+v", left, right)
			}
			if _, found := tester.Find("Codex"); found || tester.HasText("Claude Opus") || app.ModelPicker.SubmenuIdx != -1 {
				t.Fatal("expected only alternative agents and no model submenu")
			}
			tester.Type("oPeN")
			if !tester.HasText("OpenCode") || tester.HasText("Antigravity") {
				t.Fatal("typing should filter the focused agent list case-insensitively")
			}
			tester.Type("xyz")
			if !tester.HasText(app.t("model.noAgentsFound")) {
				t.Fatal("missing empty search feedback")
			}
			click("Clear search")
			if !tester.HasText("Antigravity") {
				t.Fatal("clear should restore all eligible agents")
			}
			click(app.t("model.searchAgents"))
			tester.Type("Claude")
			click(app.t("settings.back"))
			if !tester.HasText("Claude Opus") || app.activeThread() != thread || app.activeTab().pendingSwitch != nil {
				t.Fatal("back should restore the browsed models without changing the session")
			}
			click(app.t("model.newAgentChat"))
			click("CodeBuddy")
			if next := app.activeThread(); next == thread || next.Provider != ProviderCodeBuddy || next.WorktreePath != thread.WorktreePath {
				t.Fatal("expected a new chat in the same workspace after clearing the search")
			}
		})
	}
}

func TestModelPickerHandoffAvailability(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	app.EnabledAgents = map[Provider]bool{ProviderClaude: true, ProviderCodex: true}
	app.CLIStatus = map[agent.Provider]agent.CLIStatus{agent.ProviderCodex: {Installed: false}}
	app.Sync()
	tester.Frame()
	if err := tester.Click("Claude ▾"); err != nil {
		t.Fatal(err)
	}
	if tester.HasText(app.t("model.newAgentChat")) {
		t.Fatal("unavailable agents should not expose a new chat action")
	}
	app.closeModelPicker()
	app.CLIStatus = nil
	tester.Frame()
	for _, label := range []string{"Claude ▾", app.t("model.newAgentChat"), "Codex"} {
		if err := tester.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	if app.activeThread().Provider != ProviderCodex {
		t.Fatal("the only alternative agent should be selectable")
	}
}

func TestModelCatalogsWaitForWindow(t *testing.T) {
	mockCLIPath(t, ProviderGrok)
	app := NewApp()
	app.DisableLiveTerminal()
	app.HookPort = "0"
	t.Cleanup(app.Close)
	app.EnableLiveRuntime()
	if len(app.modelCatalogs) != 0 {
		t.Fatal("model catalog probes started before the window could serialize UI updates")
	}
}

func TestDroidModelMultipliers(t *testing.T) {
	for _, locale := range []string{"en", "zh-Hans"} {
		t.Run(locale, func(t *testing.T) {
			app, tester := newHeadlessApp(locale == "zh-Hans", locale)
			defer app.Close()
			registerOfficialTestAgentPlugins(t, app, ProviderDroid)
			thread := app.activeThread()
			thread.Provider, thread.ModelID = ProviderDroid, ""
			app.EnabledAgents[ProviderDroid] = true
			app.ProviderModels[ProviderDroid] = []agent.ModelChoice{
				{IconKind: "droid"},
				{ID: "sample", Label: "Sample Model", IconKind: "droid", TokenMultiplier: 1},
				{ID: "long", Label: "Example Extended Reasoning Model", IconKind: "droid", TokenMultiplier: 0.544,
					DefaultEffort: "medium", Efforts: []agent.EffortOption{{Level: "medium", Label: "Medium"}}},
				{ID: "custom:example", Label: "Local Model", IconKind: "droid"},
			}
			app.Sync()
			tester.Frame()
			check := func(name string) {
				t.Helper()
				tester.Advance(300 * time.Millisecond)
				if !tester.HasExactText("1×") || !tester.HasExactText("0.544×") || tester.HasExactText("0×") {
					t.Fatalf("%s picker has incorrect multipliers", name)
				}
				one, _ := tester.Find("1×")
				fraction, _ := tester.Find("0.544×")
				if delta := (one.X + one.W) - (fraction.X + fraction.W); delta < -1 || delta > 1 {
					t.Fatalf("%s multipliers are misaligned by %v", name, delta)
				}
				if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
					savePNG(t, filepath.Join(dir, "droid-"+name+"-"+locale+".png"), tester.Image())
				}
				if err := tester.Click("Sample Model"); err != nil {
					t.Fatal(err)
				}
			}
			if err := tester.Click("Droid ▾"); err != nil {
				t.Fatal(err)
			}
			check("chat")
			if thread.ModelID != "sample" {
				t.Fatalf("selected model = %q", thread.ModelID)
			}
			app.SettingsSearch = "Droid"
			app.OpenSettings()
			tester.Frame()
			if err := tester.Click("Droid " + app.t("settings.agents.defaultModel")); err != nil {
				t.Fatal(err)
			}
			check("settings")
			if got := app.defaultModelIDFor(ProviderDroid); got != "sample" {
				t.Fatalf("default model = %q", got)
			}
		})
	}
}

func TestWorkspaceACPModelPicker(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX shell launcher")
	}
	for _, provider := range []Provider{ProviderOpenCode, ProviderMiMoCode, ProviderCodeBuddy, ProviderOhMyPi, ProviderGrok, ProviderKimi, ProviderDSH, ProviderDroid, ProviderCopilot, ProviderQwen, ProviderKiro, ProviderCline} {
		t.Run(string(provider), func(t *testing.T) {
			mockCLIPath(t, provider)
			workspace := t.TempDir()
			t.Setenv("MYCODE_TEST_ACP_WORKSPACE", workspace)
			t.Setenv("XAI_API_KEY", "synthetic-key")
			configDir := t.TempDir()
			t.Setenv("KIMI_CODE_HOME", configDir)
			t.Setenv("DSH_HOME", configDir)
			t.Setenv("FACTORY_HOME", configDir)
			script := `#!/bin/sh
[ . -ef "$MYCODE_TEST_ACP_WORKSPACE" ] || exit 1
IFS= read -r request || exit 1
case "$*" in
  *grok*|*'agent stdio'*)
    printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"authMethods":[{"id":"xai.api_key"}]}}'
    IFS= read -r request || exit 1
    case "$request" in *'"headless":true'*'"methodId":"xai.api_key"'*) ;; *) exit 1 ;; esac
    printf '%s\n' '{"jsonrpc":"2.0","id":2,"result":{}}'
    session_id=3 ;;
  *)
    printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{}}'
    session_id=2 ;;
esac
IFS= read -r request || exit 1
case "$request" in *'"cwd":"'"$MYCODE_TEST_ACP_WORKSPACE"'"'*) ;; *) exit 1 ;; esac
printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"mock-session","configOptions":[{"id":"model","options":[{"value":"sample/acp","name":"Workspace Model"}]}]}}\n' "$session_id"
IFS= read -r request
`
			binary := filepath.Join(os.Getenv("PATH"), agent.BinaryName(agent.Provider(provider)))
			if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			app, tester := newHeadlessApp(false, "en")
			registerOfficialTestAgentPlugins(t, app, provider)
			app.RefreshCLIStatus()
			thread := app.activeThread()
			thread.Provider, thread.ModelID, thread.WorktreePath = provider, "", workspace
			app.Sync()
			tester.Frame()
			if err := tester.Click(providerDisplayName(provider) + " ▾"); err != nil {
				t.Fatal(err)
			}
			frameUntil(t, tester, "workspace ACP model", func() bool { return tester.HasText("Workspace Model") })
			if err := tester.Click("Workspace Model"); err != nil {
				t.Fatal(err)
			}
			if thread.ModelID != "sample/acp" {
				t.Fatalf("selected model = %q, want sample/acp", thread.ModelID)
			}
		})
	}
}

func TestClaudeModelPickerReadsProjectSettings(t *testing.T) {
	mockCLIPath(t, ProviderClaude)
	workspace := t.TempDir()
	userConfig := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", userConfig)
	if err := os.WriteFile(filepath.Join(userConfig, "settings.json"), []byte(`{"availableModels":["example-user"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	projectConfig := filepath.Join(workspace, ".claude")
	if err := os.Mkdir(projectConfig, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, config := range map[string]string{
		"settings.json":       `{"model":"example-shared","availableModels":["example-shared"]}`,
		"settings.local.json": `{"model":"example-local","availableModels":["example-local","example-allowed"]}`,
	} {
		if err := os.WriteFile(filepath.Join(projectConfig, name), []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	app, tester := newHeadlessApp(false, "en")
	app.RefreshCLIStatus()
	thread := app.activeThread()
	thread.Provider, thread.ModelID, thread.WorktreePath = ProviderClaude, "", workspace
	app.Sync()
	tester.Frame()
	if err := tester.Click("Claude ▾"); err != nil {
		t.Fatal(err)
	}
	frameUntil(t, tester, "Claude project settings", func() bool {
		return tester.HasText("example-local") && tester.HasText("example-shared") && tester.HasText("example-allowed") && tester.HasText("example-user")
	})
	if tester.HasText("Claude Opus") {
		t.Fatal("picker showed a built-in model excluded by the settings allowlist")
	}
}

func TestCodexModelPickerUsesAppServerCatalog(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX shell launcher")
	}
	mockCLIPath(t, ProviderCodex)
	workspace := t.TempDir()
	t.Setenv("MYCODE_TEST_CODEX_WORKSPACE", workspace)
	script := `#!/bin/sh
[ . -ef "$MYCODE_TEST_CODEX_WORKSPACE" ] || exit 1
IFS= read -r request || exit 1
case "$request" in *'"method":"initialize"'*) ;; *) exit 1 ;; esac
printf '%s\n' '{"id":1,"result":{}}'
IFS= read -r request || exit 1
case "$request" in *'"method":"initialized"'*) ;; *) exit 1 ;; esac
IFS= read -r request || exit 1
case "$request" in *'"method":"model/list"'*) ;; *) exit 1 ;; esac
printf '%s\n' '{"id":2,"result":{"data":[{"id":"synthetic-row","model":"sample-model","displayName":"Custom Catalog Model","serviceTiers":[{"id":"priority","name":"Fast"},{"id":"priority","name":"Fast"}],"additionalSpeedTiers":["fast"],"defaultReasoningEffort":"low","supportedReasoningEfforts":[{"reasoningEffort":"low"}]}],"nextCursor":null}}'
IFS= read -r request || exit 1
case "$request" in *'"method":"config/read"'*) ;; *) exit 1 ;; esac
printf '%s\n' '{"id":3,"result":{"config":{"model":"sample-model","service_tier":"priority"}}}'
IFS= read -r request
`
	if err := os.WriteFile(filepath.Join(os.Getenv("PATH"), "codex"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	app, tester := newHeadlessApp(false, "en")
	app.RefreshCLIStatus()
	thread := app.activeThread()
	thread.Provider, thread.ModelID, thread.WorktreePath = ProviderCodex, "", workspace
	app.Sync()
	tester.Frame()
	if err := tester.Click("Codex ▾"); err != nil {
		t.Fatal(err)
	}
	frameUntil(t, tester, "Codex custom catalog", func() bool { return tester.HasText("Custom Catalog Model") })
	if !tester.HasText("Speed · CLI · Fast") || !tester.HasText("Standard") || !tester.HasText("Follow CLI") {
		t.Fatal("missing speed controls for CLI default model")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(300 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-speed-en.png"), tester.Image())
	}
	if err := tester.Click("Fast"); err != nil {
		t.Fatal(err)
	}
	if thread.ServiceTier != "priority" {
		t.Fatalf("speed = %q", thread.ServiceTier)
	}
	if err := tester.Click("Codex · Fast ▾"); err != nil {
		t.Fatal(err)
	}
	if err := tester.Click("Follow CLI"); err != nil || thread.ServiceTier != "" {
		t.Fatalf("reset: %v %q", err, thread.ServiceTier)
	}
}

func TestSessionSpeed(t *testing.T) {
	app, tester := newHeadlessApp(true, "zh-Hans")
	defer app.Close()
	registerOfficialTestAgentPlugins(t, app, ProviderHermes)
	th := app.activeThread()
	th.Provider = ProviderHermes
	th.ModelID = ""
	th.Workspace = WorkspaceQuick
	th.WorktreePath = ""
	th.RepoID = ""
	th.IsDemo = false
	app.PrefsPath = filepath.Join(t.TempDir(), "prefs.json")
	app.applySessionConfig(th, &Message{}, &agent.SessionConfig{CurrentTier: "normal", ServiceTiers: []agent.ServiceTier{{ID: "normal"}, {ID: "fast"}, {ID: "ultrafast"}, {ID: "auto"}, {ID: "cold"}}})
	app.Sync()
	tester.Frame()
	if err := tester.Click("Hermes ▾"); err != nil {
		t.Fatal(err)
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(300 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-speed-zh.png"), tester.Image())
	}
	if err := tester.Click("极速"); err != nil {
		t.Fatal(err)
	}
	app.persistWG.Wait()
	prefs, err := storage.Load(app.PrefsPath)
	if err != nil {
		t.Fatal(err)
	}
	restored := NewApp()
	restored.DisableLiveTerminal()
	defer restored.Close()
	restored.ApplyPreferences(app.PrefsPath, prefs)
	if got := restored.threadByID(th.ID); got == nil || got.ServiceTier != "ultrafast" {
		t.Fatal("missing restored speed")
	}
	runner := &featureCaptureRunner{}
	app.Runner = runner
	app.dispatchPromptToThread(app.activeTab(), th, "sample", nil, nil)
	if th.RunHandle != nil {
		<-th.RunHandle.Done()
	}
	tester.Frame()
	requests := runner.reqs
	if len(requests) != 1 || requests[0].ServiceTier != "ultrafast" {
		t.Fatalf("requests: %+v", requests)
	}
	app.ModelPicker.TabID = app.activeTab().ID
	app.ModelPicker.PaneID = app.focusedPane().ID
	app.applyPickedModel(ProviderHermes, "sample-other", "")
	if th.ServiceTier != "" || len(th.ServiceTiers) != 0 {
		t.Fatal("new model retained old speed")
	}
}

func TestHermesSpeedStaysWithLiveSession(t *testing.T) {
	app := NewApp()
	app.DisableLiveTerminal()
	defer app.Close()
	th := app.activeThread()
	th.Provider = ProviderHermes
	th.SessionID = "session-old"
	th.ServiceTier = "fast"
	msg := &Message{}
	old := agent.Event{Kind: agent.EventSessionConfig, SessionID: th.SessionID, SessionConfig: &agent.SessionConfig{CurrentTier: "fast", ServiceTiers: []agent.ServiceTier{{ID: "normal"}, {ID: "fast"}}}}
	app.applyAgentEvent(th, msg, old, nil, false)
	app.setThreadSession(th, "session-new")
	app.applyAgentEvent(th, msg, old, nil, false)
	if len(th.ServiceTiers) != 0 || th.CurrentTier != "" || th.ServiceTier != "fast" {
		t.Fatalf("stale speed %q %+v", th.CurrentTier, th.ServiceTiers)
	}
	app.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventSessionConfig, SessionID: th.SessionID, SessionConfig: &agent.SessionConfig{CurrentTier: "normal", ServiceTiers: []agent.ServiceTier{{ID: "normal"}}}}, nil, false)
	if th.ServiceTier != "" {
		t.Fatalf("obsolete speed %q", th.ServiceTier)
	}
}

func TestDirectProjectSessionSpeed(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	defer app.Close()
	app.ProviderModels[ProviderClaude][0].ServiceTiers = []agent.ServiceTier{{ID: "default"}, {ID: "fast"}}
	for _, label := range []string{"在 acme/web-console 中新建会话", "Claude ▾", "快速"} {
		if err := tester.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(300 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-speed-worktree.png"), tester.Image())
	}
	tester.Key(0, ui.KeyEscape)
	tab := app.activeTab()
	tab.NewPrompt = "核对速度档位传递"
	if err := tester.Click("开始对话"); err != nil {
		t.Fatal(err)
	}
	if app.activeThread().ServiceTier != "fast" || !app.activeThread().isMainRepo() {
		t.Fatalf("project session speed lost: %+v", app.activeThread())
	}
}

func TestSmallSpeedPicker(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	tester.Resize(880, 580)
	app.ProviderModels[ProviderClaude][0].ServiceTiers = []agent.ServiceTier{{ID: "default"}, {ID: "fast"}}
	if err := tester.Click("Claude ▾"); err != nil {
		t.Fatal(err)
	}
	tester.Advance(300 * time.Millisecond)
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-speed-small.png"), tester.Image())
	}
	if r, ok := tester.Find("Fast"); !ok || r.Y < 0 || r.Y+r.H > 580 {
		t.Fatalf("fast bounds: %+v", r)
	}
	if err := tester.Click("Fast"); err != nil {
		t.Fatal(err)
	}
}

func TestBlankSpeed(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	app.ProviderModels[ProviderClaude] = []agent.ModelChoice{{Label: "mock", ServiceTiers: []agent.ServiceTier{{ID: "default"}, {ID: "fast"}}}}
	for _, label := range []string{"New Chat", "Claude ▾", "Fast"} {
		if err := tester.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	tab := app.activeTab()
	tab.NewSessionMode = NewSessionQuick
	tab.NewPrompt = "mock"
	app.createThreadInTab(app.focusedPane(), tab)
	if app.activeThread().ServiceTier != "fast" {
		t.Fatal("speed lost on first prompt")
	}
	if err := tester.Click("New Chat"); err != nil || app.activeTab().NewServiceTier != "" {
		t.Fatal("speed leaked to next tab")
	}
}

func TestModelPickersShowDetectedAgents(t *testing.T) {
	for _, tc := range []struct {
		name, open, trigger string
		dark                bool
	}{
		{name: "project new session", open: "在 acme/web-console 中新建会话", trigger: "Codex ▾"},
		{name: "blank chat", open: "新对话", trigger: "Codex ▾", dark: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mockCLIPath(t, ProviderCodex)
			// The mock CLI cannot serve a catalog, so discovery must use a synthetic cache.
			codexHome := t.TempDir()
			t.Setenv("CODEX_HOME", codexHome)
			catalog := []byte(`{"models":[{"slug":"mock-model","display_name":"Mock Model","visibility":"list"}]}`)
			if err := os.WriteFile(filepath.Join(codexHome, "models_cache.json"), catalog, 0o600); err != nil {
				t.Fatal(err)
			}
			app, tester := newHeadlessApp(tc.dark, "zh-Hans")
			app.LastProvider = ProviderClaude
			app.RefreshCLIStatus()
			if err := tester.Click(tc.open); err != nil {
				t.Fatalf("open %s: %v", tc.name, err)
			}
			if err := tester.Click(tc.trigger); err != nil {
				t.Fatalf("expected the picker to start on Codex: %v", err)
			}
			frameUntil(t, tester, "the detected Agent's model list", func() bool { return tester.HasText("Mock Model") })
			for _, label := range []string{"Claude", "Antigravity", "OpenCode", "Hermes", "ZCode"} {
				if tester.HasExactText(label) || tester.HasExactText(label+" ›") {
					t.Errorf("found a selector for undetected Agent %s", label)
				}
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				name := "mycode-model-picker-detected-worktree.png"
				if tc.dark {
					name = "mycode-model-picker-detected-chat.png"
				}
				tester.Advance(260 * time.Millisecond)
				savePNG(t, filepath.Join(dir, name), tester.Image())
			}
		})
	}
}

func TestDirectNewSessionOffersSettingsWhenNoAgentIsAvailable(t *testing.T) {
	mockCLIPath(t)
	app, tester := newHeadlessApp(false, "zh-Hans")
	app.RefreshCLIStatus()
	if err := tester.Click("在 acme/web-console 中新建会话"); err != nil {
		t.Fatalf("open project new session: %v", err)
	}
	if !tester.HasText("没有可用的 Agent") {
		t.Fatal("expected an explanation when no CLI is available")
	}
	if err := tester.Click("打开智能体设置"); err != nil {
		t.Fatalf("open Agent settings: %v", err)
	}
	if !app.ShowSettings || app.SettingsSection != settingsSecAgents {
		t.Fatal("expected to open the Agent settings section")
	}
}

func TestUnavailableSessionKeepsDraft(t *testing.T) {
	mockCLIPath(t, ProviderCodex)
	app, tester := newHeadlessApp(false, "zh-Hans")
	app.RefreshCLIStatus()
	tab, thread := app.activeTab(), app.activeThread()
	before := len(thread.Messages)
	tab.ComposerInput = "Synthetic draft"
	app.sendMessageInTab(app.focusedPane(), tab)
	app.Sync()
	tester.Frame()
	if tab.ComposerInput != "Synthetic draft" || len(thread.Messages) != before {
		t.Fatal("expected to keep the draft outside the conversation until the CLI is available")
	}
	if !tester.HasText("未检测到 Claude CLI") {
		t.Fatal("expected the composer to name the missing CLI")
	}
}

func TestModelPickerQuotaUsageFlyout(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	defer app.Close()

	app.EnabledAgents = map[Provider]bool{
		ProviderClaude:      true,
		ProviderAntigravity: true,
	}
	app.CLIStatus = map[agent.Provider]agent.CLIStatus{
		agent.ProviderClaude:      {Provider: agent.ProviderClaude, Installed: true, Path: "/usr/bin/claude"},
		agent.ProviderAntigravity: {Provider: agent.ProviderAntigravity, Installed: true, Path: "/usr/bin/agy"},
	}
	app.quota.tracked = map[Provider]bool{
		ProviderAntigravity: true,
	}
	now := time.Now()
	app.quota.entries = map[Provider]*quotaEntry{
		ProviderAntigravity: {
			cliPath:   "/usr/bin/agy",
			checkedAt: now,
			reading: agent.Quota{
				Windows: []agent.QuotaWindow{
					{Name: "Gemini Models", Minutes: 10080, UsedPercent: 31, ResetsAt: now.Add(5*24*time.Hour + 14*time.Hour + 30*time.Minute)},
					{Name: "Gemini Models", Minutes: 300, UsedPercent: 20, ResetsAt: now.Add(1*time.Hour + 23*time.Minute + 30*time.Second)},
					{Name: "Claude and GPT models", Minutes: 10080, UsedPercent: 7, ResetsAt: now.Add(4*24*time.Hour + 23*time.Hour + 30*time.Minute)},
					{Name: "Claude and GPT models", Minutes: 300, UsedPercent: 0},
				},
			},
		},
	}
	app.Sync()
	tester.Frame()

	// 1. Open Model Picker on Claude (quota tracking OFF) -> "查看用量" must NOT appear.
	if err := tester.Click("Claude ▾"); err != nil {
		t.Fatalf("open model picker: %v", err)
	}
	tester.Advance(500 * time.Millisecond)
	if tester.HasText("查看用量") {
		t.Fatalf("did not expect 查看用量 for untracked agent Claude; texts=%v", tester.Texts())
	}

	// 2. Switch to Antigravity (quota tracking ON) -> "查看用量" appears without shifting the picker.
	titleBefore, _ := tester.Find(app.t("handoff.switch"))
	if err := tester.Click("Antigravity ›"); err != nil {
		t.Fatalf("switch to Antigravity: %v", err)
	}
	tester.Frame()
	if titleAfter, ok := tester.Find(app.t("handoff.switch")); !ok || titleAfter != titleBefore {
		t.Fatalf("switcher moved when showing quota entry: before=%+v after=%+v", titleBefore, titleAfter)
	}
	if !tester.HasText("查看用量") {
		t.Fatalf("expected 查看用量 entry for tracked Antigravity; texts=%v", tester.Texts())
	}

	// 3. Hover "查看用量" -> side Usage flyout opens with grouped models, remaining %, and reset countdowns.
	if err := tester.Hover("查看用量"); err != nil {
		t.Fatalf("hover 查看用量: %v", err)
	}
	tester.Frame()
	if !app.ModelPicker.UsageOpen {
		t.Fatal("expected ModelPicker.UsageOpen true after hovering 查看用量")
	}
	for _, want := range []string{"用量", "Gemini 模型", "每周限额", "剩余 69%", "将在 5d 14h 后重置", "5h 上限", "剩余 80%", "将在 1h 23m 后重置", "Claude 和 GPT 模型", "剩余 93%", "剩余 100%"} {
		if !tester.HasText(want) {
			t.Fatalf("missing expected usage flyout text %q; got %v", want, tester.Texts())
		}
	}

	// 4. Hovering a model row closes the Usage flyout cleanly.
	if err := tester.Hover(app.t("model.default")); err != nil {
		t.Fatalf("hover default model row: %v", err)
	}
	tester.Frame()
	if app.ModelPicker.UsageOpen {
		t.Fatal("expected hovering a model row to close UsageOpen")
	}

	// 5. Clicking "查看用量" also opens and toggles the Usage flyout, and switching back to Claude hides it.
	if err := tester.Click("查看用量"); err != nil {
		t.Fatalf("click 查看用量: %v", err)
	}
	tester.Frame()
	if !app.ModelPicker.UsageOpen {
		t.Fatal("expected clicking 查看用量 to open UsageOpen")
	}
	if err := tester.Click("Claude ›"); err != nil {
		t.Fatalf("switch back to Claude: %v", err)
	}
	tester.Frame()
	if app.ModelPicker.UsageOpen || tester.HasText("查看用量") {
		t.Fatalf("expected switching back to untracked Claude to close usage flyout and hide entry; usageOpen=%v", app.ModelPicker.UsageOpen)
	}
}
