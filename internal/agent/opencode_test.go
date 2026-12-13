package agent

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestOpenCodeACPTurnPermissionsAndEnv(t *testing.T) {
	workDir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	t.Setenv("MYCODE_TEST_ACP_HELPER", "1")
	t.Setenv("MYCODE_TEST_ACP_SCENARIO", "opencode_env")

	var (
		mu       sync.Mutex
		events   []Event
		approved bool
		handle   *RunHandle
	)
	var handleReady = make(chan struct{})

	h, err := startOpenCodeACPWithArgs(
		context.Background(),
		exe,
		[]string{"-test.run=^TestHelperACPServer$"},
		RunRequest{
			Provider:     ProviderOpenCode,
			WorktreePath: workDir,
			Prompt:       "Run tests and inspect the repo",
			Model:        "anthropic/claude-sonnet-4-5",
			Mode:         ModeOpenCodeAllowAll,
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
		t.Fatalf("startOpenCodeACPWithArgs: %v", err)
	}
	handle = h
	close(handleReady)

	select {
	case <-h.Done():
	case <-time.After(10 * time.Second):
		h.Cancel()
		t.Fatal("timed out waiting for OpenCode ACP turn to complete")
	}

	mu.Lock()
	defer mu.Unlock()

	var (
		gotSession  string
		gotApproval *Event
		gotText     strings.Builder
		gotDone     bool
	)
	for i := range events {
		ev := events[i]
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
		t.Fatalf("expected session acp-sess-101, got %q", gotSession)
	}
	if gotApproval == nil {
		t.Fatal("expected EventApproval from OpenCode ACP server")
	}
	if !strings.Contains(gotApproval.ApprovalNote, "OpenCode") && !strings.Contains(gotApproval.ApprovalNote, "Create pull request") {
		t.Fatalf("expected OpenCode approval note, got %q", gotApproval.ApprovalNote)
	}
	if !strings.Contains(gotText.String(), `perm={"*":"allow"}`) {
		t.Fatalf("expected OPENCODE_PERMISSION env echoed by helper, got %q", gotText.String())
	}
	if !strings.Contains(gotText.String(), "mode=build") {
		t.Fatalf("expected session/set_mode build, got %q", gotText.String())
	}
	if !strings.Contains(gotText.String(), "model=anthropic/claude-sonnet-4-5") {
		t.Fatalf("expected session/set_model anthropic/claude-sonnet-4-5, got %q", gotText.String())
	}
	if !gotDone {
		t.Fatal("expected EventDone at end of OpenCode ACP turn")
	}
}

func TestOpenCodePlanModeAndEnv(t *testing.T) {
	if got := openCodeACPModeID(RunRequest{Provider: ProviderOpenCode, Mode: ModeOpenCodePlan}); got != "plan" {
		t.Fatalf("expected plan modeId, got %q", got)
	}
	if got := openCodeACPModeID(RunRequest{Provider: ProviderOpenCode, Mode: ModeOpenCodeBuild}); got != "build" {
		t.Fatalf("expected build modeId, got %q", got)
	}
	if env := buildOpenCodeACPEnv(RunRequest{Provider: ProviderOpenCode, Mode: ModeOpenCodeBuild}); len(env) != 0 {
		t.Fatalf("expected no extra env for build mode, got %v", env)
	}
	if env := buildOpenCodeACPEnv(RunRequest{Provider: ProviderOpenCode, Mode: ModeOpenCodePlan}); len(env) != 0 {
		t.Fatalf("expected no extra env for plan mode, got %v", env)
	}
	env := buildOpenCodeACPEnv(RunRequest{Provider: ProviderOpenCode, Mode: ModeOpenCodeAllowAll})
	if len(env) != 1 || env[0] != `OPENCODE_PERMISSION={"*":"allow"}` {
		t.Fatalf("unexpected allow-all env: %v", env)
	}
}

func TestParseOpenCodeModels(t *testing.T) {
	raw := strings.Join([]string{
		"",
		"anthropic/claude-sonnet-4-5",
		"openai/gpt-5",
		"google/gemini-2.5-pro",
		"deepseek/deepseek-reasoner",
		"anthropic/claude-sonnet-4-5", // duplicate
		"not-a-model-line",
		"openrouter/qwen/qwen3-coder",
	}, "\n")

	models := ParseOpenCodeModels(raw)
	if len(models) != 5 {
		t.Fatalf("expected 5 parsed models, got %d: %+v", len(models), models)
	}
	if models[0].ID != "anthropic/claude-sonnet-4-5" || models[0].IconKind != "claude" {
		t.Fatalf("unexpected model[0]: %+v", models[0])
	}
	if models[1].ID != "openai/gpt-5" || models[1].IconKind != "codex" {
		t.Fatalf("unexpected model[1]: %+v", models[1])
	}
	if models[2].ID != "google/gemini-2.5-pro" || models[2].IconKind != "gemini" {
		t.Fatalf("unexpected model[2]: %+v", models[2])
	}
	if models[3].ID != "deepseek/deepseek-reasoner" || models[3].IconKind != "opencode" {
		t.Fatalf("unexpected model[3]: %+v", models[3])
	}
	if models[4].ID != "openrouter/qwen/qwen3-coder" || models[4].IconKind != "opencode" {
		t.Fatalf("unexpected model[4]: %+v", models[4])
	}
}

func TestOpenCodePermissionsAndInteractiveCommand(t *testing.T) {
	choices := PermissionChoices(ProviderOpenCode)
	if len(choices) != 3 {
		t.Fatalf("expected 3 OpenCode permission choices, got %d", len(choices))
	}
	if DefaultPermissionMode(ProviderOpenCode) != ModeOpenCodeBuild {
		t.Fatalf("expected default OpenCode mode build, got %q", DefaultPermissionMode(ProviderOpenCode))
	}
	if got := NormalizePermissionMode(ProviderOpenCode, ModePlan); got != ModeOpenCodePlan {
		t.Fatalf("expected plan normalization -> %q, got %q", ModeOpenCodePlan, got)
	}
	if got := NormalizePermissionMode(ProviderOpenCode, ModeClaudeBypass); got != ModeOpenCodeAllowAll {
		t.Fatalf("expected bypass normalization -> %q, got %q", ModeOpenCodeAllowAll, got)
	}
	if got := NormalizePermissionMode(ProviderClaude, ModeOpenCodeAllowAll); got != ModeClaudeBypass {
		t.Fatalf("expected allow-all -> Claude bypass, got %q", got)
	}

	spec, err := BuildInteractiveCommand(RunRequest{
		Provider:  ProviderOpenCode,
		SessionID: "ses_abc",
		Model:     "deepseek/deepseek-reasoner",
		Mode:      ModeOpenCodePlan,
	}, false)
	if err != nil {
		t.Fatalf("BuildInteractiveCommand(opencode plan): %v", err)
	}
	want := "opencode --session ses_abc"
	if spec.Display != want {
		t.Fatalf("Display = %q, want %q", spec.Display, want)
	}
	if len(spec.Env) != 0 {
		t.Fatalf("expected no env for plan mode, got %v", spec.Env)
	}

	specAllow, err := BuildInteractiveCommand(RunRequest{
		Provider: ProviderOpenCode,
		Mode:     ModeOpenCodeAllowAll,
	}, false)
	if err != nil {
		t.Fatalf("BuildInteractiveCommand(opencode allow-all): %v", err)
	}
	if specAllow.Display != "opencode --auto" {
		t.Fatalf("Display(allow-all) = %q, want %q", specAllow.Display, "opencode --auto")
	}
	if len(specAllow.Env) != 1 || specAllow.Env[0] != `OPENCODE_PERMISSION={"*":"allow"}` {
		t.Fatalf("expected OPENCODE_PERMISSION env in interactive spec, got %v", specAllow.Env)
	}
}

func TestOpenCodeACPConfigFallbackAndTitleOnlyDiffTool(t *testing.T) {
	workDir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	t.Setenv("MYCODE_TEST_ACP_HELPER", "1")
	t.Setenv("MYCODE_TEST_ACP_SCENARIO", "opencode_config_fallback")

	var (
		mu     sync.Mutex
		events []Event
	)
	h, err := startOpenCodeACPWithArgs(
		context.Background(),
		exe,
		[]string{"-test.run=^TestHelperACPServer$"},
		RunRequest{
			Provider:     ProviderOpenCode,
			WorktreePath: workDir,
			Prompt:       "Edit main.go",
			Model:        "deepseek/deepseek-reasoner",
			Mode:         ModeOpenCodeBuild,
		},
		func(ev Event) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	)
	if err != nil {
		t.Fatalf("startOpenCodeACPWithArgs: %v", err)
	}
	select {
	case <-h.Done():
	case <-time.After(10 * time.Second):
		h.Cancel()
		t.Fatal("timed out waiting for OpenCode ACP turn")
	}

	mu.Lock()
	defer mu.Unlock()
	var (
		toolStart *Event
		toolEnd   *Event
		text      strings.Builder
	)
	for i := range events {
		ev := events[i]
		switch ev.Kind {
		case EventToolStart:
			cp := ev
			toolStart = &cp
		case EventToolEnd:
			cp := ev
			toolEnd = &cp
		case EventText:
			text.WriteString(ev.Text)
		case EventError:
			t.Fatalf("unexpected EventError: %s", ev.Err)
		}
	}
	if !strings.Contains(text.String(), "model=deepseek/deepseek-reasoner") {
		t.Fatalf("expected session/set_config_option model fallback, got %q", text.String())
	}
	if toolStart == nil || toolStart.ToolKind != "edit" || toolStart.ToolLabel != "Edit main.go" {
		t.Fatalf("unexpected title-only ACP toolStart: %+v", toolStart)
	}
	if toolEnd == nil || !strings.Contains(toolEnd.ToolDetail, "main.go\npackage main") {
		t.Fatalf("expected clean diff detail from ACP diff content block, got %+v", toolEnd)
	}
}

func TestOpenCodeACPToolParamsAndOutput(t *testing.T) {
	workDir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	t.Setenv("MYCODE_TEST_ACP_HELPER", "1")
	t.Setenv("MYCODE_TEST_ACP_SCENARIO", "opencode_tool_lifecycle")

	var (
		mu     sync.Mutex
		events []Event
	)
	h, err := startOpenCodeACPWithArgs(
		context.Background(),
		exe,
		[]string{"-test.run=^TestHelperACPServer$"},
		RunRequest{
			Provider:     ProviderOpenCode,
			WorktreePath: workDir,
			Prompt:       "Inspect workspace with shell and grep",
			Mode:         ModeOpenCodeBuild,
		},
		func(ev Event) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	)
	if err != nil {
		t.Fatalf("startOpenCodeACPWithArgs: %v", err)
	}
	select {
	case <-h.Done():
	case <-time.After(10 * time.Second):
		h.Cancel()
		t.Fatal("timed out waiting for OpenCode ACP tool lifecycle turn")
	}

	mu.Lock()
	defer mu.Unlock()

	var (
		shStart, shUpdate, shEnd       *Event
		grepStart, grepUpdate, grepEnd *Event
		failEnd                        *Event
	)
	for i := range events {
		ev := events[i]
		if ev.Kind == EventError {
			t.Fatalf("unexpected EventError: %s", ev.Err)
		}
		cp := ev
		switch ev.ToolID {
		case "call_sh_1":
			switch ev.Kind {
			case EventToolStart:
				shStart = &cp
			case EventToolUpdate:
				shUpdate = &cp
			case EventToolEnd:
				shEnd = &cp
			}
		case "call_grep_1":
			switch ev.Kind {
			case EventToolStart:
				grepStart = &cp
			case EventToolUpdate:
				grepUpdate = &cp
			case EventToolEnd:
				grepEnd = &cp
			}
		case "call_sh_fail":
			if ev.Kind == EventToolEnd {
				failEnd = &cp
			}
		}
	}

	if shStart == nil {
		t.Fatal("expected EventToolStart for call_sh_1")
	}
	if shStart.ToolKind != "command" {
		t.Fatalf("expected execute tool to classify as command, got %q", shStart.ToolKind)
	}
	if shStart.ToolDetail != "" {
		t.Fatalf("expected empty rawInput {} to not leak into ToolDetail, got detail=%q", shStart.ToolDetail)
	}
	if shUpdate == nil {
		t.Fatal("expected live EventToolUpdate when in_progress rawInput arrives before output")
	}
	if shUpdate.ToolLabel != "go test ./..." || shUpdate.ToolCommand != "go test ./..." {
		t.Fatalf("expected live shell label/command update, got label=%q cmd=%q", shUpdate.ToolLabel, shUpdate.ToolCommand)
	}
	if !strings.Contains(shUpdate.ToolDetail, "command: go test ./...") || !strings.Contains(shUpdate.ToolDetail, "description: Run synthetic test suite") {
		t.Fatalf("expected formatted shell params while running before output, got %q", shUpdate.ToolDetail)
	}
	if shEnd == nil {
		t.Fatal("expected EventToolEnd for call_sh_1")
	}
	if shEnd.ToolLabel != "go test ./..." || shEnd.ToolCommand != "go test ./..." {
		t.Fatalf("expected completed shell to preserve label/command, got label=%q cmd=%q", shEnd.ToolLabel, shEnd.ToolCommand)
	}
	if !strings.Contains(shEnd.ToolDetail, "ok\tpkg/demo\t0.1s") {
		t.Fatalf("expected shell output in ToolDetail, got %q", shEnd.ToolDetail)
	}
	if shEnd.ToolExitCode == nil || *shEnd.ToolExitCode != 0 || shEnd.ToolError {
		t.Fatalf("expected structured exit code 0 without error, got exit=%v err=%v", shEnd.ToolExitCode, shEnd.ToolError)
	}

	if grepStart == nil || grepUpdate == nil || grepEnd == nil {
		t.Fatalf("expected start/update/end for call_grep_1, got start=%v update=%v end=%v", grepStart != nil, grepUpdate != nil, grepEnd != nil)
	}
	if !strings.Contains(grepUpdate.ToolLabel, "TODO|FIXME") {
		t.Fatalf("expected live grep label to include pattern from rawInput, got %q", grepUpdate.ToolLabel)
	}
	if !strings.Contains(grepEnd.ToolLabel, "TODO|FIXME") {
		t.Fatalf("expected completed grep label to keep pattern when final update repeats bare title, got %q", grepEnd.ToolLabel)
	}
	if !strings.Contains(grepEnd.ToolDetail, "internal/ui/sample.go:12: // TODO: synthetic match") {
		t.Fatalf("expected grep return output in ToolDetail, got %q", grepEnd.ToolDetail)
	}

	if failEnd == nil {
		t.Fatal("expected EventToolEnd for call_sh_fail")
	}
	if !failEnd.ToolError || failEnd.ToolExitCode == nil || *failEnd.ToolExitCode != 2 {
		t.Fatalf("expected structured exit=2 to mark ToolError, got exit=%v err=%v", failEnd.ToolExitCode, failEnd.ToolError)
	}
	if !strings.Contains(failEnd.ToolDetail, "checking packages...") || !strings.Contains(failEnd.ToolDetail, "vet diagnostic: synthetic issue") {
		t.Fatalf("expected combined stdout+stderr in ToolDetail, got %q", failEnd.ToolDetail)
	}
}

func TestOpenCodeExplicitVariantsOverrideGuessedEfforts(t *testing.T) {
	for _, raw := range []string{
		"demo/think\ndemo/think#low\ndemo/think#high",
		"demo/think#low\ndemo/think\ndemo/think#high",
	} {
		models := ParseOpenCodeModels(raw)
		if len(models) != 1 || len(models[0].Efforts) != 2 ||
			models[0].Efforts[0].ModelID != "demo/think#low" || models[0].Efforts[1].ModelID != "demo/think#high" {
			t.Errorf("explicit variants for %q: %+v", raw, models)
		}
	}
}

func TestOpenCodeEffortAfterModelSwitch(t *testing.T) {
	for _, tc := range []struct{ effort, want string }{
		{"medium", ""},
		{"high", "high"},
	} {
		t.Run(tc.effort, func(t *testing.T) {
			session := acpSessionResult{SessionID: "session-example", ConfigOptions: []acpConfigOptionEntry{
				{ID: "model", Category: "model"},
				{ID: "effort", Category: "thought_level", Options: []acpConfigSelectOption{{Value: "medium"}}},
			}}
			var switched bool
			var applied string
			call := func(_ context.Context, method string, raw any) (acpMessage, error) {
				params := raw.(map[string]any)
				if method != "session/set_config_option" {
					t.Fatalf("unexpected RPC %q", method)
				}
				switch params["configId"] {
				case "model":
					switched = params["value"] == "demo/think"
					return acpMessage{Result: []byte(`{"configOptions":[{"id":"effort","category":"thought_level","type":"select","currentValue":"default","options":[{"value":"low"},{"value":"high"},{"value":"default"}]}]}`)}, nil
				case "effort":
					applied = params["value"].(string)
				default:
					t.Fatalf("unexpected config: %v", params)
				}
				return acpMessage{}, nil
			}
			err := configureACPSession(t.Context(), call, &session, "opencode", "", RunRequest{
				Provider: ProviderOpenCode, Model: "demo/think", Effort: tc.effort,
			})
			if err != nil || !switched || applied != tc.want {
				t.Fatalf("switched=%v effort=%q want %q, error=%v", switched, applied, tc.want, err)
			}
		})
	}
}
