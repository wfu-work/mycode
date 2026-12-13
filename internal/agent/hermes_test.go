package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestHermesACPTurnPermissionsAndEnv(t *testing.T) {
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

	h, err := startHermesACPWithArgs(
		context.Background(),
		exe,
		[]string{"-test.run=^TestHelperACPServer$"},
		RunRequest{
			Provider:     ProviderHermes,
			WorktreePath: workDir,
			Prompt:       "Inspect the repo and run tests",
			Model:        "anthropic/claude-sonnet-4-6",
			Effort:       "high",
			Mode:         ModeHermesYolo,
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
		t.Fatalf("startHermesACPWithArgs: %v", err)
	}
	handle = h
	close(handleReady)

	select {
	case <-h.Done():
	case <-time.After(10 * time.Second):
		h.Cancel()
		t.Fatal("timed out waiting for Hermes ACP turn to complete")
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
		t.Fatal("expected EventApproval from Hermes ACP server")
	}
	if !strings.Contains(gotText.String(), "yolo=1") {
		t.Fatalf("expected HERMES_YOLO_MODE=1 echoed by helper, got %q", gotText.String())
	}
	if !strings.Contains(gotText.String(), "mode=dont_ask") {
		t.Fatalf("expected session/set_mode dont_ask for yolo, got %q", gotText.String())
	}
	if !strings.Contains(gotText.String(), "model=anthropic/claude-sonnet-4-6") {
		t.Fatalf("expected session/set_model anthropic/claude-sonnet-4-6, got %q", gotText.String())
	}
	if !strings.Contains(gotText.String(), "effort=high") {
		t.Fatalf("expected reasoning_effort/thought_level high, got %q", gotText.String())
	}
	if !gotDone {
		t.Fatal("expected EventDone at end of Hermes ACP turn")
	}
}

func TestHermesACPModesAndEnv(t *testing.T) {
	cases := []struct {
		mode     PermissionMode
		wantMode string
		wantEnv  int
	}{
		{ModeHermesAcceptEdits, "accept_edits", 0},
		{ModeHermesDefault, "default", 0},
		{ModeHermesDontAsk, "dont_ask", 0},
		{ModeHermesYolo, "dont_ask", 1},
	}
	for _, tc := range cases {
		req := RunRequest{Provider: ProviderHermes, Mode: tc.mode}
		if got := hermesACPModeID(req); got != tc.wantMode {
			t.Errorf("hermesACPModeID(%q) = %q, want %q", tc.mode, got, tc.wantMode)
		}
		env := buildHermesACPEnv(req)
		if len(env) != tc.wantEnv {
			t.Errorf("buildHermesACPEnv(%q) = %v (len %d), want len %d", tc.mode, env, len(env), tc.wantEnv)
		}
		if tc.wantEnv == 1 && env[0] != "HERMES_YOLO_MODE=1" {
			t.Errorf("unexpected yolo env: %v", env)
		}
	}
}

func TestHermesACPTerminalToolLifecycle(t *testing.T) {
	workDir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	t.Setenv("MYCODE_TEST_ACP_HELPER", "1")
	t.Setenv("MYCODE_TEST_ACP_SCENARIO", "hermes_terminal")

	var (
		mu     sync.Mutex
		events []Event
	)
	h, err := startHermesACPWithArgs(
		context.Background(),
		exe,
		[]string{"-test.run=^TestHelperACPServer$"},
		RunRequest{
			Provider:     ProviderHermes,
			WorktreePath: workDir,
			Prompt:       "Run synthetic unit check",
			Mode:         ModeHermesAcceptEdits,
		},
		func(ev Event) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	)
	if err != nil {
		t.Fatalf("startHermesACPWithArgs: %v", err)
	}
	select {
	case <-h.Done():
	case <-time.After(10 * time.Second):
		h.Cancel()
		t.Fatal("timed out waiting for Hermes ACP terminal turn")
	}

	mu.Lock()
	defer mu.Unlock()
	var termStart, termEnd *Event
	for i := range events {
		ev := events[i]
		if ev.Kind == EventError {
			t.Fatalf("unexpected EventError: %s", ev.Err)
		}
		if ev.ToolID == "call_term_1" {
			cp := ev
			switch ev.Kind {
			case EventToolStart:
				termStart = &cp
			case EventToolEnd:
				termEnd = &cp
			}
		}
	}
	if termStart == nil {
		t.Fatal("expected EventToolStart for Hermes terminal tool")
	}
	if termStart.ToolCommand != "go test ./pkg/sample" {
		t.Fatalf("expected Hermes terminal ToolCommand extracted, got %q", termStart.ToolCommand)
	}
	if termEnd == nil || !strings.Contains(termEnd.ToolDetail, "PASS") {
		t.Fatalf("expected Hermes terminal EventToolEnd with output, got %+v", termEnd)
	}
}

func TestHermesACPRichOutputFeatures(t *testing.T) {
	workDir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	t.Setenv("MYCODE_TEST_ACP_HELPER", "1")
	t.Setenv("MYCODE_TEST_ACP_SCENARIO", "hermes_rich_output")

	var (
		mu     sync.Mutex
		events []Event
	)
	h, err := startHermesACPWithArgs(
		context.Background(),
		exe,
		[]string{"-test.run=^TestHelperACPServer$"},
		RunRequest{
			Provider:     ProviderHermes,
			WorktreePath: workDir,
			Prompt:       "Delegate audit, update todo, patch file, and report usage",
			Mode:         ModeHermesAcceptEdits,
		},
		func(ev Event) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	)
	if err != nil {
		t.Fatalf("startHermesACPWithArgs: %v", err)
	}
	select {
	case <-h.Done():
	case <-time.After(10 * time.Second):
		h.Cancel()
		t.Fatal("timed out waiting for Hermes rich output turn")
	}

	mu.Lock()
	defer mu.Unlock()

	var (
		gotThought  strings.Builder
		gotText     strings.Builder
		gotPlan     []PlanStep
		gotUsage    *UsageStats
		delegateSt  *Event
		delegateEnd *Event
		memStart    *Event
		memEnd      *Event
		patchEnd    *Event
	)
	for i := range events {
		ev := events[i]
		cp := ev
		switch ev.Kind {
		case EventError:
			t.Fatalf("unexpected EventError: %s", ev.Err)
		case EventThinking:
			gotThought.WriteString(ev.Text)
		case EventText:
			gotText.WriteString(ev.Text)
		case EventPlan:
			gotPlan = append([]PlanStep(nil), ev.PlanSteps...)
		case EventUsage:
			if ev.Usage != nil {
				u := *ev.Usage
				gotUsage = &u
			}
		case EventToolStart:
			switch ev.ToolID {
			case "call_delegate_1":
				delegateSt = &cp
			case "call_memory_1":
				memStart = &cp
			}
		case EventToolEnd:
			switch ev.ToolID {
			case "call_delegate_1":
				delegateEnd = &cp
			case "call_memory_1":
				memEnd = &cp
			case "call_patch_1":
				patchEnd = &cp
			}
		}
	}

	if !strings.Contains(gotThought.String(), "Planning subagent delegation") {
		t.Fatalf("expected streamed thinking text, got %q", gotThought.String())
	}
	if !strings.Contains(gotText.String(), "All checks finished.") {
		t.Fatalf("expected array-content agent_message_chunk text, got %q", gotText.String())
	}
	if delegateSt == nil || delegateSt.ToolKind != "subagent" || !strings.Contains(delegateSt.ToolLabel, "Audit auth flow") {
		t.Fatalf("expected Hermes delegate_task classified as subagent with goal label, got %+v", delegateSt)
	}
	if delegateEnd == nil || !strings.Contains(delegateEnd.ToolDetail, "No auth issues found") {
		t.Fatalf("expected delegate_task completion detail, got %+v", delegateEnd)
	}
	if memStart == nil || memEnd == nil {
		t.Fatalf("expected single-shot completed tool_call to emit both Start and End, got start=%v end=%v", memStart != nil, memEnd != nil)
	}
	if !strings.Contains(memStart.ToolLabel, "memory") {
		t.Fatalf("expected memory tool label, got %q", memStart.ToolLabel)
	}
	if len(gotPlan) != 2 || gotPlan[0].Title != "Audit auth" || gotPlan[0].Status != "done" || gotPlan[1].Status != "in_progress" {
		t.Fatalf("expected Hermes todo tool to emit EventPlan, got %+v", gotPlan)
	}
	if patchEnd == nil || !strings.Contains(patchEnd.ToolDetail, "internal/auth.go") {
		t.Fatalf("expected Hermes patch diff block in ToolDetail, got %+v", patchEnd)
	}
	if gotUsage == nil || gotUsage.InputTokens != 1200 || gotUsage.OutputTokens != 340 || gotUsage.TotalTokens != 1540 || gotUsage.CostUSD != 0.015 {
		t.Fatalf("expected merged usage_update cost + PromptResponse token breakdown, got %+v", gotUsage)
	}
	if got := classifyACPApprovalRisk("terminal", "", ""); got != "high" {
		t.Fatalf("expected terminal approval risk high, got %q", got)
	}
	if got := classifyACPApprovalRisk("patch", "", ""); got != "medium" {
		t.Fatalf("expected patch approval risk medium, got %q", got)
	}
}

func TestHermesProviderModelChoices(t *testing.T) {
	raw := []byte(`
model:
  default: example-primary
providers:
  sample:
    api: https://example.test/v1
    models:
      example-local: {context_length: 32768}
  disabled:
    enabled: false
    models: [example-disabled]
custom_providers:
  - name: mock-gateway
    base_url: https://example.test/v1
    models:
      example-legacy: {context_length: 32768}
`)
	got := ParseHermesConfigModels(raw)
	if len(got) != 3 || got[0].ID != "example-primary" || got[1].ID != "custom:sample:example-local" || got[2].ID != "custom:mock-gateway:example-legacy" {
		t.Fatalf("expected routed choices beside the configured default, got %+v", got)
	}
}

func TestParseAndFetchHermesModels(t *testing.T) {
	raw := []byte(`# Synthetic Hermes config
model:
  provider: openrouter
  default: "anthropic/claude-opus-4-6"
  base_url: https://openrouter.ai/api/v1

fallback_providers:
  - provider: openrouter
    model: google/gemini-2.5-pro
  - provider: custom
    model: 'local/llama-3-70b'
  - provider: openrouter
    model: anthropic/claude-opus-4-6 # duplicate
`)

	parsed := ParseHermesConfigModels(raw)
	if len(parsed) != 3 {
		t.Fatalf("expected 3 parsed models, got %d: %+v", len(parsed), parsed)
	}
	if parsed[0].ID != "anthropic/claude-opus-4-6" || parsed[0].IconKind != "claude" {
		t.Fatalf("unexpected model[0]: %+v", parsed[0])
	}
	if parsed[1].ID != "google/gemini-2.5-pro" || parsed[1].IconKind != "gemini" {
		t.Fatalf("unexpected model[1]: %+v", parsed[1])
	}
	if parsed[2].ID != "local/llama-3-70b" || parsed[2].IconKind != "hermes" {
		t.Fatalf("unexpected model[2]: %+v", parsed[2])
	}

	// Scalar `model: "..."` syntax also works.
	scalar := ParseHermesConfigModels([]byte("model: openai/gpt-5.4\n"))
	if len(scalar) != 1 || scalar[0].ID != "openai/gpt-5.4" || scalar[0].IconKind != "codex" {
		t.Fatalf("unexpected scalar model parse: %+v", scalar)
	}

	// FetchHermesModels merges configured models ahead of defaults and deduplicates.
	hermesHome := t.TempDir()
	t.Setenv("HERMES_HOME", hermesHome)
	if err := os.WriteFile(filepath.Join(hermesHome, "config.yaml"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	fetched, err := FetchHermesModels()
	if err != nil {
		t.Fatalf("FetchHermesModels: %v", err)
	}
	if len(fetched) < 5 {
		t.Fatalf("expected Default (CLI) + configured + built-in models, got %+v", fetched)
	}
	if fetched[0].ID != "" || fetched[0].IconKind != "hermes" {
		t.Fatalf("expected Default (CLI) first, got %+v", fetched[0])
	}
	if fetched[1].ID != "anthropic/claude-opus-4-6" {
		t.Fatalf("expected configured default model second, got %+v", fetched[1])
	}
	seen := map[string]bool{}
	for _, m := range fetched {
		if seen[m.ID] {
			t.Fatalf("duplicate model ID %q in FetchHermesModels: %+v", m.ID, fetched)
		}
		seen[m.ID] = true
	}
}

func TestHermesPermissionsAndInteractiveCommand(t *testing.T) {
	choices := PermissionChoices(ProviderHermes)
	if len(choices) != 4 {
		t.Fatalf("expected 4 Hermes permission choices, got %d", len(choices))
	}
	if DefaultPermissionMode(ProviderHermes) != ModeHermesAcceptEdits {
		t.Fatalf("expected default Hermes mode accept_edits, got %q", DefaultPermissionMode(ProviderHermes))
	}
	if got := NormalizePermissionMode(ProviderHermes, ModeAsk); got != ModeHermesDefault {
		t.Fatalf("expected ask -> %q, got %q", ModeHermesDefault, got)
	}
	if got := NormalizePermissionMode(ProviderHermes, ModePlan); got != ModeHermesDefault {
		t.Fatalf("expected plan -> %q, got %q", ModeHermesDefault, got)
	}
	if got := NormalizePermissionMode(ProviderHermes, ModeClaudeDontAsk); got != ModeHermesDontAsk {
		t.Fatalf("expected dontAsk -> %q, got %q", ModeHermesDontAsk, got)
	}
	if got := NormalizePermissionMode(ProviderHermes, ModeClaudeBypass); got != ModeHermesYolo {
		t.Fatalf("expected bypass -> %q, got %q", ModeHermesYolo, got)
	}
	if got := NormalizePermissionMode(ProviderClaude, ModeHermesYolo); got != ModeClaudeBypass {
		t.Fatalf("expected Hermes yolo -> Claude bypass, got %q", got)
	}
	if got := NormalizePermissionMode(ProviderClaude, ModeHermesAcceptEdits); got != ModeClaudeAcceptEdits {
		t.Fatalf("expected Hermes accept_edits -> Claude acceptEdits, got %q", got)
	}

	spec, err := BuildInteractiveCommand(RunRequest{
		Provider:  ProviderHermes,
		SessionID: "hermes-sess-42",
		Model:     "anthropic/claude-sonnet-4-6",
		Mode:      ModeHermesAcceptEdits,
	}, false)
	if err != nil {
		t.Fatalf("BuildInteractiveCommand(hermes accept_edits): %v", err)
	}
	want := "hermes chat --tui --accept-hooks --checkpoints --resume hermes-sess-42 --model anthropic/claude-sonnet-4-6"
	if spec.Display != want {
		t.Fatalf("Display = %q, want %q", spec.Display, want)
	}
	if len(spec.Env) != 0 {
		t.Fatalf("expected no env for accept_edits mode, got %v", spec.Env)
	}

	specYolo, err := BuildInteractiveCommand(RunRequest{
		Provider: ProviderHermes,
		Mode:     ModeHermesYolo,
	}, false)
	if err != nil {
		t.Fatalf("BuildInteractiveCommand(hermes yolo): %v", err)
	}
	wantYolo := "hermes chat --tui --accept-hooks --checkpoints --yolo"
	if specYolo.Display != wantYolo {
		t.Fatalf("Display = %q, want %q", specYolo.Display, wantYolo)
	}
	if len(specYolo.Env) != 1 || specYolo.Env[0] != "HERMES_YOLO_MODE=1" {
		t.Fatalf("expected HERMES_YOLO_MODE=1 in interactive spec, got %v", specYolo.Env)
	}
}

func TestHermesACPGatewayEditApprovalPolicyMode(t *testing.T) {
	workDir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	t.Setenv("MYCODE_TEST_HERMES_GATEWAY_HELPER", "1")

	var (
		mu   sync.Mutex
		text strings.Builder
	)
	h, err := startHermesACPWithArgs(
		context.Background(),
		exe,
		[]string{"-test.run=^TestHelperHermesModeACPServer$"},
		RunRequest{
			Provider:     ProviderHermes,
			WorktreePath: workDir,
			Prompt:       "Inspect mode handling",
			Mode:         ModeHermesAcceptEdits,
		},
		func(ev Event) {
			mu.Lock()
			defer mu.Unlock()
			if ev.Kind == EventError {
				t.Errorf("unexpected error: %s", ev.Err)
			}
			if ev.Kind == EventText {
				text.WriteString(ev.Text)
			}
		},
	)
	if err != nil {
		t.Fatalf("startHermesACPWithArgs: %v", err)
	}
	select {
	case <-h.Done():
	case <-time.After(10 * time.Second):
		h.Cancel()
		t.Fatal("timed out waiting for Hermes gateway ACP turn")
	}
	mu.Lock()
	got := text.String()
	mu.Unlock()
	if !strings.Contains(got, "set_mode=accept_edits") {
		t.Fatalf("expected session/set_mode accept_edits, got %q", got)
	}
}

func TestHelperHermesModeACPServer(t *testing.T) {
	if os.Getenv("MYCODE_TEST_HERMES_GATEWAY_HELPER") != "1" {
		return
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	writeLine := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = fmt.Fprintln(os.Stdout, string(b))
	}
	var appliedMode string
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var msg acpMessage
		if json.Unmarshal([]byte(line), &msg) != nil {
			continue
		}
		switch msg.Method {
		case "initialize":
			writeLine(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result":  map[string]any{"protocolVersion": 1},
			})
		case "session/new":
			// Mirror Hermes v0.23+ gateway ACP: category="mode" configOption uses
			// edit_approval_policy values (ask/workspace_session/session), while
			// session/set_mode uses mode IDs (default/accept_edits/dont_ask).
			writeLine(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result": map[string]any{
					"sessionId": "hermes-gw-1",
					"modes": map[string]any{
						"currentModeId": "default",
						"availableModes": []map[string]any{
							{"id": "default", "name": "Default"},
							{"id": "accept_edits", "name": "Accept Edits"},
							{"id": "dont_ask", "name": "Don't Ask"},
						},
					},
					"configOptions": []map[string]any{
						{
							"id":           "edit_approval_policy",
							"name":         "Edits",
							"category":     "mode",
							"type":         "select",
							"currentValue": "ask",
							"options": []map[string]any{
								{"value": "ask", "name": "Default"},
								{"value": "workspace_session", "name": "Accept Edits"},
								{"value": "session", "name": "Don't Ask"},
							},
						},
					},
				},
			})
		case "session/set_config_option":
			var p struct {
				ConfigID string `json:"configId"`
				Value    string `json:"value"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			if p.ConfigID == "edit_approval_policy" && p.Value != "ask" && p.Value != "workspace_session" && p.Value != "session" {
				writeLine(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"error":   map[string]any{"code": -32602, "message": "invalid_params"},
				})
				continue
			}
			writeLine(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
		case "session/set_mode":
			var p struct {
				ModeID string `json:"modeId"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			appliedMode = p.ModeID
			writeLine(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
		case "session/prompt":
			writeLine(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/update",
				"params": map[string]any{
					"sessionId": "hermes-gw-1",
					"update": map[string]any{
						"sessionUpdate": "agent_message_chunk",
						"content":       map[string]any{"type": "text", "text": "set_mode=" + appliedMode},
					},
				},
			})
			writeLine(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result":  map[string]any{"stopReason": "end_turn"},
			})
		}
	}
	os.Exit(0)
}
