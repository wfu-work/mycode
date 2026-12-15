package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseClaudeStream(t *testing.T) {
	lines := []string{
		`{"type":"system","subtype":"init","session_id":"sess-claude-42"}`,
		`{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"Inspect routes first."},{"type":"tool_use","id":"tu-1","name":"Read","input":{"file_path":"internal/api/routes.go"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu-1","content":"package api"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"Added rate limiting middleware."}]}}`,
		`{"type":"result","session_id":"sess-claude-42","result":"Added rate limiting middleware."}`,
	}

	var events []Event
	parse := newClaudeParser()
	for _, l := range lines {
		parse(l, func(e Event) { events = append(events, e) })
	}
	if len(events) == 0 || events[len(events)-1].Kind != EventTurnCompleted {
		t.Fatal("expected a turn completion event after the Claude result")
	}

	var gotSession, gotThinking, gotText, gotToolStart, gotToolEnd bool
	for _, e := range events {
		switch e.Kind {
		case EventSession:
			if e.SessionID == "sess-claude-42" {
				gotSession = true
			}
		case EventThinking:
			if strings.Contains(e.Text, "Inspect routes") {
				gotThinking = true
			}
		case EventText:
			if strings.Contains(e.Text, "Added rate limiting") {
				gotText = true
			}
		case EventToolStart:
			if e.ToolID == "tu-1" && e.ToolKind == "file" && e.ToolAction == ToolActionRead && e.ToolTarget == "internal/api/routes.go" {
				gotToolStart = true
			}
		case EventToolEnd:
			if e.ToolID == "tu-1" && strings.Contains(e.ToolDetail, "package api") {
				gotToolEnd = true
			}
		}
	}
	if !gotSession || !gotThinking || !gotText || !gotToolStart || !gotToolEnd {
		t.Fatalf("missing expected Claude events: session=%v thinking=%v text=%v toolStart=%v toolEnd=%v",
			gotSession, gotThinking, gotText, gotToolStart, gotToolEnd)
	}
}

func TestParseCodexStream(t *testing.T) {
	lines := []string{
		`{"type":"thread.started","thread_id":"codex-th-99"}`,
		`{"type":"item.started","item":{"id":"cmd-1","type":"command_execution","command":"go test ./..."}}`,
		`{"type":"item.completed","item":{"id":"cmd-1","type":"command_execution","command":"go test ./...","aggregated_output":"ok demo 0.1s","exit_code":0}}`,
		`{"type":"item.completed","item":{"id":"r-1","type":"reasoning","text":"All checks pass."}}`,
		`{"type":"item.completed","item":{"id":"m-1","type":"agent_message","text":"Patched singleflight lock."}}`,
		`{"type":"turn.completed"}`,
	}

	var events []Event
	parse := newCodexParser()
	for _, l := range lines {
		parse(l, func(e Event) { events = append(events, e) })
	}
	if len(events) == 0 || events[len(events)-1].Kind != EventTurnCompleted {
		t.Fatal("expected a turn completion event even without Codex usage data")
	}

	var gotSession, gotToolStart, gotToolEnd, gotThinking, gotText bool
	for _, e := range events {
		switch e.Kind {
		case EventSession:
			gotSession = e.SessionID == "codex-th-99"
		case EventToolStart:
			gotToolStart = e.ToolID == "cmd-1" && e.ToolKind == "command" && e.ToolAction == ToolActionCommand && e.ToolTarget == "go test ./..." && e.ToolCommand == "go test ./..."
		case EventToolEnd:
			gotToolEnd = e.ToolID == "cmd-1" && e.ToolCommand == "go test ./..." && e.ToolExitCode != nil && *e.ToolExitCode == 0 && strings.Contains(e.ToolDetail, "ok")
		case EventThinking:
			gotThinking = strings.Contains(e.Text, "All checks pass")
		case EventText:
			gotText = strings.Contains(e.Text, "Patched singleflight")
		}
	}
	if !gotSession || !gotToolStart || !gotToolEnd || !gotThinking || !gotText {
		t.Fatalf("missing expected Codex events: session=%v toolStart=%v toolEnd=%v thinking=%v text=%v",
			gotSession, gotToolStart, gotToolEnd, gotThinking, gotText)
	}
}

func TestParseAntigravityStream(t *testing.T) {
	lines := []string{
		`{"event":"init","conversation_id":"agy-conv-7","init":{"cwd":"/tmp/demo"}}`,
		`{"event":"step_update","step_update":{"conversation_id":"agy-conv-7","step_index":0,"state":"DONE","step_type":"user_input"}}`,
		`{"event":"step_update","step_update":{"conversation_id":"agy-conv-7","step_index":1,"state":"DONE","step_type":"agent_response","duration_seconds":2.4,"usage":{"thinking_tokens":120}}}`,
		`{"event":"step_update","step_update":{"conversation_id":"agy-conv-7","step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"edit_file","tool_info":{"name":"edit_file","parameters":{"Path":"DataTable.tsx"}}}}`,
		`{"event":"step_update","step_update":{"conversation_id":"agy-conv-7","step_index":2,"state":"DONE","step_type":"tool","tool_name":"edit_file","duration_seconds":0.4,"tool_info":{"name":"edit_file","parameters":{"Path":"DataTable.tsx"},"output":"Updated 1 line"}}}`,
		`{"event":"step_update","step_update":{"conversation_id":"agy-conv-7","step_index":3,"state":"ACTIVE","step_type":"agent_response","text_delta":"Replaced hardcoded borders."}}`,
		`{"event":"result","result":{"conversation_id":"agy-conv-7","status":"SUCCESS","response":"Replaced hardcoded borders.\n","duration_seconds":3.1,"num_turns":1,"usage":{"total_tokens":1400}}}`,
	}

	var events []Event
	parse := newAntigravityParser()
	for _, l := range lines {
		parse(l, func(e Event) { events = append(events, e) })
	}

	var gotSession, gotThinking, gotToolStart, gotToolEnd bool
	var textOut string
	for _, e := range events {
		switch e.Kind {
		case EventSession:
			gotSession = e.SessionID == "agy-conv-7"
		case EventThinking:
			if strings.Contains(e.Text, "120 thinking tokens") {
				gotThinking = true
			}
		case EventToolStart:
			gotToolStart = e.ToolID == "agy-step-2" && e.ToolKind == "edit" && e.ToolAction == ToolActionEdit && e.ToolTarget == "DataTable.tsx" && strings.Contains(e.ToolLabel, "DataTable.tsx")
		case EventToolEnd:
			gotToolEnd = e.ToolID == "agy-step-2" && e.ToolMeta == "0.4s" && strings.Contains(e.ToolDetail, "Updated 1 line")
		case EventText:
			textOut += e.Text
		}
	}
	if textOut != "Replaced hardcoded borders." {
		t.Fatalf("expected clean streamed text without duplicate result or raw JSON, got %q", textOut)
	}
	if !gotSession || !gotThinking || !gotToolStart || !gotToolEnd {
		t.Fatalf("missing expected Antigravity events: session=%v thinking=%v toolStart=%v toolEnd=%v",
			gotSession, gotThinking, gotToolStart, gotToolEnd)
	}
}

func TestParseAntigravityStreamLoadsRealThinkingFromTranscript(t *testing.T) {
	brainRoot := t.TempDir()
	prevRoots := agyBrainRootsOverride
	agyBrainRootsOverride = []string{brainRoot}
	t.Cleanup(func() { agyBrainRootsOverride = prevRoots })

	convID := "conv-real-thinking"
	logDir := filepath.Join(brainRoot, convID, ".system_generated", "logs")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		t.Fatal(err)
	}
	compact := strings.Join([]string{
		`{"step_index":0,"type":"USER_INPUT","content":"fix bug"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","thinking":"First, inspect the git diff base calculation in internal/git/git.go."}`,
		`{"step_index":2,"type":"GENERIC","content":"ok"}`,
		`{"step_index":3,"type":"PLANNER_RESPONSE","thinking":"Truncated preview...","truncated_fields":["thinking"]}`,
	}, "\n") + "\n"
	full := strings.Join([]string{
		`{"step_index":0,"type":"USER_INPUT","content":"fix bug"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","thinking":"First, inspect the git diff base calculation in internal/git/git.go."}`,
		`{"step_index":2,"type":"GENERIC","content":"ok"}`,
		`{"step_index":3,"type":"PLANNER_RESPONSE","thinking":"Full un-truncated reasoning trace from transcript_full.jsonl."}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(logDir, "transcript.jsonl"), []byte(compact), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logDir, "transcript_full.jsonl"), []byte(full), 0o644); err != nil {
		t.Fatal(err)
	}

	lines := []string{
		`{"event":"init","conversation_id":"conv-real-thinking","init":{"cwd":"/tmp/demo"}}`,
		`{"event":"step_update","step_update":{"conversation_id":"conv-real-thinking","step_index":1,"state":"DONE","step_type":"agent_response","duration_seconds":1.8,"usage":{"thinking_tokens":140}}}`,
		`{"event":"step_update","step_update":{"conversation_id":"conv-real-thinking","step_index":2,"state":"DONE","step_type":"tool","tool_name":"view_file","duration_seconds":0.2,"tool_info":{"name":"view_file","parameters":{"Path":"git.go"},"output":"package git"}}}`,
		`{"event":"step_update","step_update":{"conversation_id":"conv-real-thinking","step_index":3,"state":"DONE","step_type":"agent_response","duration_seconds":2.2,"usage":{"thinking_tokens":380}}}`,
		`{"event":"result","result":{"conversation_id":"conv-real-thinking","status":"SUCCESS","response":"Done.","duration_seconds":4.2,"num_turns":1,"usage":{"thinking_tokens":520,"total_tokens":2000}}}`,
	}

	var thinkings []string
	parse := newAntigravityParser()
	for _, l := range lines {
		parse(l, func(e Event) {
			if e.Kind == EventThinking {
				thinkings = append(thinkings, e.Text)
			}
		})
	}
	if len(thinkings) != 2 {
		t.Fatalf("expected 2 real thinking events across steps 1 and 3, got %d: %#v", len(thinkings), thinkings)
	}
	if thinkings[0] != "First, inspect the git diff base calculation in internal/git/git.go." {
		t.Fatalf("unexpected step 1 thinking: %q", thinkings[0])
	}
	if thinkings[1] != "Full un-truncated reasoning trace from transcript_full.jsonl." {
		t.Fatalf("unexpected step 3 full thinking: %q", thinkings[1])
	}

	// Verify ordered BlockIDs place retroactive step DONE thinking strictly before that step's streamed text.
	var stepThinkBlock, stepTextBlock string
	parse2 := newAntigravityParser()
	parse2(`{"event":"step_update","step_update":{"conversation_id":"conv-real-thinking","step_index":1,"state":"ACTIVE","step_type":"agent_response","text_delta":"Answer prose."}}`, func(e Event) {
		if e.Kind == EventText {
			stepTextBlock = e.BlockID
		}
	})
	parse2(`{"event":"step_update","step_update":{"conversation_id":"conv-real-thinking","step_index":1,"state":"DONE","step_type":"agent_response","duration_seconds":1.8,"usage":{"thinking_tokens":140}}}`, func(e Event) {
		if e.Kind == EventThinking {
			stepThinkBlock = e.BlockID
		}
	})
	if stepThinkBlock == "" || stepTextBlock == "" || stepThinkBlock >= stepTextBlock {
		t.Fatalf("expected retroactive thinking BlockID < text BlockID, got think=%q text=%q", stepThinkBlock, stepTextBlock)
	}
}

func TestHookServerBlockingApproval(t *testing.T) {
	hookCh := make(chan HookEvent, 1)
	hs, err := StartHookServer("0", func(ev HookEvent) {
		hookCh <- ev
	})
	if err != nil {
		t.Fatalf("StartHookServer failed: %v", err)
	}
	defer hs.Close()

	respCh := make(chan string, 1)
	go func() {
		body := `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"git push -u origin feat/demo"}}`
		resp, err := http.Post(hs.ThreadURL("th-1")+"?wait=1", "application/json", bytes.NewBufferString(body))
		if err != nil {
			respCh <- "err:" + err.Error()
			return
		}
		defer resp.Body.Close()
		var out map[string]string
		_ = json.NewDecoder(resp.Body).Decode(&out)
		respCh <- out["decision"]
	}()

	select {
	case ev := <-hookCh:
		if ev.ThreadID != "th-1" || ev.Command != "git push -u origin feat/demo" {
			t.Fatalf("unexpected hook event: %+v", ev)
		}
		if !hs.ResolveApproval(ev.ApprovalID, true) {
			t.Fatalf("expected ResolveApproval to unblock waiter")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for hook callback")
	}

	select {
	case decision := <-respCh:
		if decision != "approve" {
			t.Fatalf("expected approve decision, got %q", decision)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for HTTP response")
	}
}

func TestClaudeInteractiveReportsSessionAfterTurn(t *testing.T) {
	const callback = "http://127.0.0.1:19999/hook/mock-thread?tui=mock-token"
	spec, err := BuildInteractiveCommand(RunRequest{Provider: ProviderClaude, HookURL: callback}, false)
	if err != nil {
		t.Fatal(err)
	}
	var settings map[string]map[string][]struct {
		Hooks []struct {
			Type string `json:"type"`
			URL  string `json:"url"`
		} `json:"hooks"`
	}
	if len(spec.Command) < 2 || spec.Command[len(spec.Command)-2] != "--settings" {
		t.Fatalf("missing session hook settings: %v", spec.Command)
	}
	if err := json.Unmarshal([]byte(spec.Command[len(spec.Command)-1]), &settings); err != nil {
		t.Fatal(err)
	}
	stop := settings["hooks"]["Stop"]
	if len(stop) != 1 || len(stop[0].Hooks) != 1 || stop[0].Hooks[0].Type != "http" || stop[0].Hooks[0].URL != callback {
		t.Fatalf("incorrect session hook: %v", settings)
	}
	if strings.Contains(spec.Display, "mock-token") {
		t.Fatalf("callback token exposed by command preview: %s", spec.Display)
	}
}

func TestBuildInteractiveCommand(t *testing.T) {
	cases := []struct {
		name     string
		req      RunRequest
		wantCmd  string
		wantPart string
	}{
		{
			name: "claude-resume-auto",
			req: RunRequest{
				Provider:  ProviderClaude,
				SessionID: "sess-123",
				Model:     "opus",
				Effort:    "xhigh",
				Mode:      ModeClaudeAuto,
			},
			wantCmd:  "claude --resume sess-123 --model opus --effort xhigh --permission-mode auto",
			wantPart: "--effort xhigh",
		},
		{
			name: "claude-bypass",
			req: RunRequest{
				Provider: ProviderClaude,
				Mode:     ModeClaudeBypass,
			},
			wantCmd:  "claude --permission-mode bypassPermissions",
			wantPart: "bypassPermissions",
		},
		{
			name: "codex-bypass",
			req: RunRequest{
				Provider: ProviderCodex,
				Mode:     ModeCodexBypass,
			},
			wantCmd:  "codex --dangerously-bypass-approvals-and-sandbox",
			wantPart: "--dangerously-bypass-approvals-and-sandbox",
		},
		{
			name: "agy-bypass",
			req: RunRequest{
				Provider: ProviderAntigravity,
				Mode:     ModeAgyBypass,
			},
			wantCmd:  "agy --dangerously-skip-permissions",
			wantPart: "--dangerously-skip-permissions",
		},
		{
			name: "codex-resume-plan",
			req: RunRequest{
				Provider:     ProviderCodex,
				WorktreePath: "/tmp/wt-demo",
				SessionID:    "thread-456",
				Model:        "gpt-5.4",
				Effort:       "high",
				Mode:         ModePlan,
			},
			wantCmd:  `codex resume -C /tmp/wt-demo -m gpt-5.4 -c model_reasoning_effort="high" -s read-only thread-456`,
			wantPart: `model_reasoning_effort="high"`,
		},
		{
			name: "agy-fresh-auto",
			req: RunRequest{
				Provider: ProviderAntigravity,
				Mode:     ModeAuto,
			},
			wantCmd:  "agy --mode auto",
			wantPart: "--mode auto",
		},
		{
			name: "agy-resume-ask",
			req: RunRequest{
				Provider:  ProviderAntigravity,
				SessionID: "conv-789",
				Model:     "gemini-4-neon-high",
				Mode:      ModeAsk,
			},
			wantCmd:  "agy --conversation conv-789 --model gemini-4-neon-high --mode accept-edits",
			wantPart: "--model gemini-4-neon-high",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec, err := BuildInteractiveCommand(tc.req, false)
			if err != nil {
				t.Fatalf("BuildInteractiveCommand failed: %v", err)
			}
			if spec.Display != tc.wantCmd {
				t.Fatalf("expected display %q, got %q", tc.wantCmd, spec.Display)
			}
			if !strings.Contains(strings.Join(spec.Command, " "), tc.wantPart) {
				t.Fatalf("expected command %v to contain %q", spec.Command, tc.wantPart)
			}
		})
	}
}

func TestParseTabModels(t *testing.T) {
	raw := "Fetching available models...\n" +
		"gemini-4-neon-high\tGemini 4 Neon (High)\n" +
		"gemini-4-neon-xhigh\tGemini 4 Neon (XHigh)\n" +
		"gemini-4-neon-low\tGemini 4 Neon (Low)\n" +
		"gemini-4-neon-medium\tGemini 4 Neon (Medium)\n" +
		"claude-opus-5-5-low\tClaude Opus 5.5 (Low)\n" +
		"claude-opus-5-5-medium\tClaude Opus 5.5 (Medium)\n" +
		"claude-opus-5-5-high\tClaude Opus 5.5 (High)\n" +
		"claude-sonnet-5-5-medium\tClaude Sonnet 5.5 (Medium)\n" +
		"claude-sonnet-5-5-high\tClaude Sonnet 5.5 (High)\n"
	got := ParseTabModels(raw)
	if len(got) != 3 {
		t.Fatalf("expected 3 grouped model families, got %d (%+v)", len(got), got)
	}
	if got[0].Label != "Gemini 4 Neon" || got[0].IconKind != "gemini" || len(got[0].Efforts) != 4 {
		t.Fatalf("unexpected Gemini group: %+v", got[0])
	}
	if got[0].Efforts[0].Level != "low" || got[0].Efforts[1].Level != "medium" || got[0].Efforts[2].Level != "high" || got[0].Efforts[3].Level != "xhigh" {
		t.Fatalf("expected efforts sorted Low->Medium->High->Extra High, got %+v", got[0].Efforts)
	}
	if got[1].Label != "Claude Opus 5.5" || got[1].DefaultEffort != "medium" || got[1].ID != "claude-opus-5-5-medium" {
		t.Fatalf("expected Claude Opus 5.5 default effort normalized to medium, got %+v", got[1])
	}
	if got[2].Label != "Claude Sonnet 5.5" || got[2].IconKind != "claude" || len(got[2].Efforts) != 2 {
		t.Fatalf("unexpected Claude Sonnet group: %+v", got[2])
	}
}

func TestParseCodexModelsCache(t *testing.T) {
	raw := []byte(`{
		"models": [
			{"slug":"alpha-2","display_name":"Alpha 2","visibility":"list","priority":2,"default_reasoning_level":"medium","supported_reasoning_levels":[{"effort":"high"},{"effort":"low"},{"effort":"ultra"}]},
			{"slug":"hidden-1","display_name":"Hidden","visibility":"hide","priority":0,"default_reasoning_level":"low","supported_reasoning_levels":[]},
			{"slug":"alpha-1","display_name":"Alpha 1","visibility":"list","priority":1,"default_reasoning_level":"low","supported_reasoning_levels":[{"effort":"low"},{"effort":"xhigh"},{"effort":"max"}]}
		]
	}`)
	got, err := ParseCodexModelsCache(raw)
	if err != nil {
		t.Fatalf("ParseCodexModelsCache failed: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 visible models, got %d (%+v)", len(got), got)
	}
	if got[0].ID != "alpha-1" || got[1].ID != "alpha-2" {
		t.Fatalf("expected priority ordering [alpha-1, alpha-2], got %+v", got)
	}
	if len(got[1].Efforts) != 3 || got[1].Efforts[0].Level != "low" || got[1].Efforts[2].Level != "ultra" {
		t.Fatalf("expected sorted efforts ending in ultra, got %+v", got[1].Efforts)
	}
}

func TestBuildCodexArgsAutoHasNoConflictingSandbox(t *testing.T) {
	args := buildCodexArgs(RunRequest{
		Provider:     ProviderCodex,
		WorktreePath: "/tmp/wt",
		Mode:         ModeAuto,
		Prompt:       "fix bug",
	})
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "--approve-for-me") {
		t.Fatalf("expected --approve-for-me in auto mode args: %v", args)
	}
	if strings.Contains(joined, " -s ") || strings.Contains(joined, "--sandbox") {
		t.Fatalf("codex auto mode must not pass -s/--sandbox alongside --approve-for-me: %v", args)
	}

	if got := summarizeStderr([]string{
		"error: the argument '--approve-for-me' cannot be used with '--sandbox <SANDBOX_MODE>'",
		"For more information, try '--help'.",
	}); !strings.Contains(got, "cannot be used with") {
		t.Fatalf("expected summarizeStderr to surface the error line, got %q", got)
	}
}

func TestBuildCodexArgsResumePreservesImagesAndPermissionMode(t *testing.T) {
	autoArgs := buildCodexArgs(RunRequest{
		Provider: ProviderCodex, SessionID: "synthetic-session", Mode: ModeCodexApproveForMe,
		Prompt: "Synthetic continuation",
	})
	if !strings.HasPrefix(strings.Join(autoArgs, " "), "exec --approve-for-me resume ") {
		t.Fatalf("expected the exec-level approval flag before resume, got %v", autoArgs)
	}

	args := buildCodexArgs(RunRequest{
		Provider:  ProviderCodex,
		SessionID: "sess-123",
		Model:     "gpt-5.4",
		Effort:    "high",
		Mode:      ModeCodexReadOnly,
		Images:    []string{"/tmp/screen1.png", "/tmp/screen2.jpg"},
		Prompt:    "check screenshots",
	})
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"exec resume",
		"-i /tmp/screen1.png",
		"-i /tmp/screen2.jpg",
		`-c sandbox_mode="read-only"`,
		"sess-123 check screenshots",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected %q in resume args %v", want, args)
		}
	}
	if strings.Contains(joined, " -s ") || strings.Contains(joined, "--approve-for-me") {
		t.Fatalf("codex exec resume must not emit unsupported -s or --approve-for-me flags: %v", args)
	}

	bypassArgs := buildCodexArgs(RunRequest{
		Provider:  ProviderCodex,
		SessionID: "sess-456",
		Mode:      ModeCodexBypass,
		Prompt:    "deploy",
	})
	if !strings.Contains(strings.Join(bypassArgs, " "), "--dangerously-bypass-approvals-and-sandbox") {
		t.Fatalf("expected bypass flag in resume args: %v", bypassArgs)
	}
}

func TestBuildAntigravityArgsAttachesPromptToPrintFlag(t *testing.T) {
	args := buildAntigravityArgs(RunRequest{
		Provider:  ProviderAntigravity,
		SessionID: "conv-1",
		Model:     "gemini-4-neon-high",
		Effort:    "high",
		Mode:      ModeAuto,
		Prompt:    "-check flags",
	})
	if len(args) == 0 || args[len(args)-1] != "-p=-check flags" {
		t.Fatalf("expected final arg to be -p=<prompt>, got %v", args)
	}
	for i := 0; i < len(args)-1; i++ {
		if args[i] == "-p" {
			t.Fatalf("must not emit bare -p before other flags: %v", args)
		}
	}
}

func TestStartSubprocessRejectsMissingWorktreeDir(t *testing.T) {
	missing := t.TempDir() + "/does-not-exist"
	_, err := startSubprocess(context.Background(), "/bin/sh", []string{"-c", "pwd"}, RunRequest{
		Provider:     ProviderCodex,
		WorktreePath: missing,
		Prompt:       "hi",
	}, nil, func(string, func(Event)) {}, nil)
	if err == nil {
		t.Fatalf("expected startSubprocess to reject nonexistent WorktreePath %q instead of falling back to process CWD", missing)
	}
}

func TestParsersPreserveMultilineOutputAndExitCodes(t *testing.T) {
	// 1. Codex command_execution preserves multiline output and structured ExitCode.
	codexParse := newCodexParser()
	var codexEvs []Event
	codexParse(`{"type":"item.completed","item":{"id":"cmd-1","type":"command_execution","command":"go test ./...","aggregated_output":"ok\tcove/internal/git\t0.4s\nFAIL\tcove/internal/ui\t1.2s","exit_code":1}}`, func(ev Event) {
		codexEvs = append(codexEvs, ev)
	})
	if len(codexEvs) != 1 || codexEvs[0].ToolExitCode == nil || *codexEvs[0].ToolExitCode != 1 {
		t.Fatalf("expected Codex ToolExitCode=1, got %+v", codexEvs)
	}
	if !strings.Contains(codexEvs[0].ToolDetail, "\nFAIL\t") {
		t.Fatalf("expected multiline Codex output preserved, got %q", codexEvs[0].ToolDetail)
	}

	// 2. Claude tool_result preserves multiline file contents and extracts command exit code.
	claudeParse := newClaudeParser()
	var claudeEvs []Event
	claudeParse(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"1: package main\n2: func main() {}\nCommand exited with code 0"}]}}`, func(ev Event) {
		claudeEvs = append(claudeEvs, ev)
	})
	if len(claudeEvs) != 1 || claudeEvs[0].ToolExitCode == nil || *claudeEvs[0].ToolExitCode != 0 {
		t.Fatalf("expected Claude ToolExitCode=0, got %+v", claudeEvs)
	}
	if !strings.Contains(claudeEvs[0].ToolDetail, "\n2: func main()") {
		t.Fatalf("expected multiline Claude tool_result preserved, got %q", claudeEvs[0].ToolDetail)
	}
}

func TestClaudeStreamingPartialMessagesPlanUsageErrorsAndSubagents(t *testing.T) {
	args := buildClaudeStreamArgs(RunRequest{Provider: ProviderClaude, Prompt: "ship it"})
	if !strings.Contains(strings.Join(args, " "), "--include-partial-messages") {
		t.Fatalf("expected --include-partial-messages in Claude args: %v", args)
	}
	if joined := strings.Join(args, " "); !strings.Contains(joined, "--input-format stream-json") || !strings.Contains(joined, "--permission-prompt-tool stdio") {
		t.Fatalf("expected the Claude question channel to be enabled: %v", args)
	}

	lines := []string{
		`{"type":"system","subtype":"compact_boundary"}`,
		`{"type":"stream_event","event":{"type":"message_start"}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"Step "}}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"one."}}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"Hello "}}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"world!"}}}`,
		`{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"Step one."},{"type":"text","text":"Hello world!"},{"type":"tool_use","id":"tu-plan","name":"TodoWrite","input":{"todos":[{"content":"Inspect","status":"completed"},{"content":"Patch","status":"in_progress"}]}},{"type":"tool_use","id":"tu-sub","name":"Agent","input":{"description":"Audit parser","subagent_type":"Explore"}}]}}`,
		`{"type":"assistant","parent_tool_use_id":"tu-sub","message":{"content":[{"type":"tool_use","id":"tu-child","name":"Read","input":{"file_path":"a.go"}}]}}`,
		`{"type":"user","parent_tool_use_id":"tu-sub","message":{"content":[{"type":"tool_result","tool_use_id":"tu-child","content":"file not found","is_error":true}]}}`,
		`{"type":"result","result":"Hello world!","total_cost_usd":0.042,"usage":{"input_tokens":1000,"output_tokens":200,"cache_read_input_tokens":3000}}`,
	}

	var (
		textOut, thinkOut string
		gotStatus         bool
		gotPlan           []PlanStep
		gotSubagent       bool
		gotNestedErr      bool
		gotUsage          *UsageStats
	)
	parse := newClaudeParser()
	for _, l := range lines {
		parse(l, func(e Event) {
			switch e.Kind {
			case EventStatus:
				if strings.Contains(e.Text, "compacted") {
					gotStatus = true
				}
			case EventThinking:
				thinkOut += e.Text
			case EventText:
				textOut += e.Text
			case EventPlan:
				gotPlan = e.PlanSteps
			case EventToolStart:
				if e.ToolID == "tu-sub" && e.ToolKind == "subagent" && strings.Contains(e.ToolLabel, "Audit parser") {
					gotSubagent = true
				}
			case EventToolEnd:
				if e.ToolID == "tu-child" && e.ToolParentID == "tu-sub" && e.ToolError {
					gotNestedErr = true
				}
			case EventUsage:
				gotUsage = e.Usage
			}
		})
	}
	if thinkOut != "Step one." {
		t.Fatalf("expected deduplicated streamed thinking 'Step one.', got %q", thinkOut)
	}
	if textOut != "Hello world!" {
		t.Fatalf("expected deduplicated streamed text 'Hello world!', got %q", textOut)
	}
	if !gotStatus || len(gotPlan) != 2 || gotPlan[0].Status != "done" || gotPlan[1].Status != "in_progress" {
		t.Fatalf("unexpected status=%v plan=%+v", gotStatus, gotPlan)
	}
	if !gotSubagent || !gotNestedErr {
		t.Fatalf("expected subagent=%v nestedErr=%v", gotSubagent, gotNestedErr)
	}
	if gotUsage == nil || gotUsage.TotalTokens != 4200 || gotUsage.CostUSD < 0.04 {
		t.Fatalf("unexpected Claude usage: %+v", gotUsage)
	}
}

func TestCodexItemUpdatedTodoListUsageAndErrors(t *testing.T) {
	lines := []string{
		`{"type":"thread.started","thread_id":"codex-2"}`,
		`{"type":"item.started","item":{"id":"cmd-1","type":"command_execution","command":"go test ./..."}}`,
		`{"type":"item.updated","item":{"id":"cmd-1","type":"command_execution","command":"go test ./...","aggregated_output":"running...\n"}}`,
		`{"type":"item.completed","item":{"id":"cmd-1","type":"command_execution","command":"go test ./...","aggregated_output":"running...\nFAIL","exit_code":1,"status":"failed"}}`,
		`{"type":"item.updated","item":{"id":"r-1","type":"reasoning","text":"Checking "}}`,
		`{"type":"item.completed","item":{"id":"r-1","type":"reasoning","text":"Checking tests."}}`,
		`{"type":"item.updated","item":{"id":"td-1","type":"todo_list","items":[{"text":"Run tests","completed":true},{"text":"Fix race","completed":false}]}}`,
		`{"type":"item.updated","item":{"id":"m-1","type":"agent_message","text":"Done "}}`,
		`{"type":"item.completed","item":{"id":"m-1","type":"agent_message","text":"Done fixing."}}`,
		`{"type":"reconnecting","message":"Reconnecting to Codex"}`,
		`{"type":"turn.completed","usage":{"input_tokens":5000,"cached_input_tokens":2000,"output_tokens":400}}`,
	}

	var (
		thinkOut, textOut string
		gotUpdate         bool
		gotFailedTool     bool
		gotPlan           []PlanStep
		gotStatus         bool
		gotUsage          *UsageStats
	)
	parse := newCodexParser()
	for _, l := range lines {
		parse(l, func(e Event) {
			switch e.Kind {
			case EventThinking:
				thinkOut += e.Text
			case EventText:
				textOut += e.Text
			case EventToolUpdate:
				if e.ToolID == "cmd-1" && strings.Contains(e.ToolDetail, "running...") {
					gotUpdate = true
				}
			case EventToolEnd:
				if e.ToolID == "cmd-1" && e.ToolError {
					gotFailedTool = true
				}
			case EventPlan:
				gotPlan = e.PlanSteps
			case EventStatus:
				gotStatus = strings.Contains(e.Text, "Reconnecting")
			case EventUsage:
				gotUsage = e.Usage
			}
		})
	}
	if thinkOut != "Checking tests." {
		t.Fatalf("expected deduplicated Codex thinking, got %q", thinkOut)
	}
	if textOut != "Done fixing." {
		t.Fatalf("expected deduplicated Codex text, got %q", textOut)
	}
	if !gotUpdate || !gotFailedTool || !gotStatus || len(gotPlan) != 2 || gotPlan[0].Status != "done" {
		t.Fatalf("unexpected Codex streaming results: update=%v failed=%v status=%v plan=%+v", gotUpdate, gotFailedTool, gotStatus, gotPlan)
	}
	if gotUsage == nil || gotUsage.TotalTokens != 5400 || gotUsage.CachedTokens != 2000 {
		t.Fatalf("unexpected Codex usage: %+v", gotUsage)
	}
}

func TestAntigravityStreamPlanToolErrorSubagentCheckpointUsage(t *testing.T) {
	lines := []string{
		`{"event":"step_update","step_update":{"step_index":1,"state":"DONE","step_type":"checkpoint"}}`,
		`{"event":"step_update","step_update":{"step_index":2,"state":"DONE","step_type":"subagent","duration_seconds":1.2,"subagent_info":{"role":"Codebase Researcher","type_name":"research","conversation_id":"sub-1"}}}`,
		`{"event":"step_update","step_update":{"step_index":3,"state":"DONE","step_type":"tool","tool_name":"update_steps","tool_info":{"name":"update_steps","parameters":{"steps":[{"title":"Inspect","status":"done"},{"title":"Fix","status":"in_progress"}]}}}}`,
		`{"event":"step_update","step_update":{"step_index":4,"state":"DONE","step_type":"tool","tool_name":"edit_file","tool_info":{"name":"edit_file","parameters":{"Path":"foo.go"},"error":{"type":"PermissionError","message":"read-only file"}}}}`,
		`{"event":"result","result":{"conversation_id":"c-1","status":"SUCCESS","response":"Done","duration_seconds":2.0,"usage":{"input_tokens":800,"output_tokens":200,"thinking_tokens":100,"cache_read_tokens":400,"total_tokens":1500}}}`,
	}

	var (
		gotCheckpoint bool
		gotSubagent   bool
		gotPlan       []PlanStep
		gotToolErr    bool
		gotUsage      *UsageStats
	)
	parse := newAntigravityParser()
	for _, l := range lines {
		parse(l, func(e Event) {
			switch e.Kind {
			case EventStatus:
				gotCheckpoint = strings.Contains(e.Text, "Checkpoint")
			case EventToolStart:
				if e.ToolKind == "subagent" && strings.Contains(e.ToolLabel, "Codebase Researcher") {
					gotSubagent = true
				}
			case EventPlan:
				gotPlan = e.PlanSteps
			case EventToolEnd:
				if e.ToolID == "agy-step-4" && e.ToolError && strings.Contains(e.ToolDetail, "PermissionError: read-only file") {
					gotToolErr = true
				}
			case EventUsage:
				gotUsage = e.Usage
			}
		})
	}
	if !gotCheckpoint || !gotSubagent || len(gotPlan) != 2 || !gotToolErr || gotUsage == nil || gotUsage.TotalTokens != 1500 {
		t.Fatalf("unexpected Antigravity stream results: cp=%v sub=%v plan=%+v err=%v usage=%+v",
			gotCheckpoint, gotSubagent, gotPlan, gotToolErr, gotUsage)
	}
}

func TestScanLinesContinuesAfterOversizedOutput(t *testing.T) {
	input := "first\r\n" + strings.Repeat("x", 4*1024*1024+1) + "\nlast"
	var lines []string
	var diagnostics []error
	scanLines(strings.NewReader(input), func(line string) { lines = append(lines, line) }, func(err error) {
		diagnostics = append(diagnostics, err)
	})
	if len(diagnostics) != 1 {
		t.Fatalf("expected one oversized line diagnostic, got %v", diagnostics)
	}
	if strings.Join(lines, "|") != "first|last" {
		t.Fatalf("wanted both valid lines, got %q", lines)
	}
}

func TestProviderErrorDetails(t *testing.T) {
	t.Run("Codex", func(t *testing.T) {
		newCodexParser()(`{"type":"item.completed","item":{"id":"test","type":"mcp_tool_call","status":"failed","error":{"message":"synthetic diagnostic"}}}`, func(ev Event) {
			if ev.Kind != EventToolEnd || !ev.ToolError || ev.ToolDetail != "synthetic diagnostic" {
				t.Errorf("expected failed tool with structured error detail, got %+v", ev)
			}
		})
	})
	t.Run("Claude", func(t *testing.T) {
		newClaudeParser()(`{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["synthetic diagnostic"]}`, func(ev Event) {
			if ev.Kind != EventError || ev.Err != "synthetic diagnostic" {
				t.Errorf("expected provider error detail, got %+v", ev)
			}
		})
	})
}

func TestCodexDeclinedCommand(t *testing.T) {
	newCodexParser()(`{"type":"item.completed","item":{"id":"test","type":"command_execution","command":"example","status":"declined","exit_code":null}}`, func(ev Event) {
		if ev.Kind != EventToolEnd || ev.ToolMeta != "denied" {
			t.Errorf("expected a denied tool outcome, got %+v", ev)
		}
	})
}

func TestCodexRichItems(t *testing.T) {
	parse := newCodexParser()
	cases := []struct {
		line   string
		kind   EventKind
		detail string
	}{
		{`{"type":"item.completed","item":{"id":"mcp","type":"mcp_tool_call","server":"sample","tool":"lookup","result":{"content":[{"type":"text","text":"synthetic result"}]}}}`, EventToolEnd, "synthetic result"},
		{`{"type":"item.completed","item":{"id":"search","type":"web_search","query":"sample","results":[{"title":"Synthetic page"}]}}`, EventToolEnd, "Synthetic page"},
		{`{"type":"item.completed","item":{"id":"child","type":"collab_tool_call","tool":"wait","agents_states":{"example":{"status":"completed","message":"Synthetic child result"}}}}`, EventToolEnd, "Synthetic child result"},
		{`{"type":"item.completed","item":{"id":"warning","type":"error","message":"Synthetic notice"}}`, EventStatus, "Synthetic notice"},
	}
	for _, test := range cases {
		count := 0
		parse(test.line, func(ev Event) {
			count++
			if ev.Kind != test.kind || !strings.Contains(ev.ToolDetail+ev.Text, test.detail) {
				t.Errorf("expected %q in event kind %v, got %+v", test.detail, test.kind, ev)
			}
		})
		if count != 1 {
			t.Errorf("expected one normalized event for %s, got %d", test.line, count)
		}
	}
	var completed []Event
	parse(`{"type":"turn.completed","usage":{"input_tokens":50,"output_tokens":40,"reasoning_output_tokens":10}}`, func(ev Event) {
		completed = append(completed, ev)
	})
	if len(completed) != 2 || completed[0].Kind != EventUsage || completed[1].Kind != EventTurnCompleted {
		t.Fatalf("expected usage followed by turn completion, got %+v", completed)
	}
	if usage := completed[0].Usage; usage == nil || usage.ThinkingTokens != 10 || usage.TotalTokens != 90 {
		t.Errorf("incorrect reasoning token accounting: %+v", usage)
	}
}

func TestClaudeToolLifecycle(t *testing.T) {
	parse := newClaudeParser()
	cases := []struct {
		line     string
		kind     EventKind
		id       string
		detail   string
		hookName string
	}{
		{`{"type":"tool_progress","tool_use_id":"tool-1","elapsed_time_seconds":32}`, EventToolUpdate, "tool-1", "32s", ""},
		{`{"type":"system","subtype":"hook_started","hook_id":"h1","hook_name":"PreToolUse:Bash"}`, EventToolStart, "h1", "", "PreToolUse:Bash"},
		{`{"type":"system","subtype":"hook_progress","hook_id":"h1","hook_name":"PreToolUse:Bash","stdout":"Running synthetic check"}`, EventToolUpdate, "h1", "Running synthetic check", "PreToolUse:Bash"},
		{`{"type":"system","subtype":"hook_response","hook_id":"h1","hook_name":"PreToolUse:Bash","outcome":"error","stderr":"synthetic stderr"}`, EventToolEnd, "h1", "synthetic stderr", "PreToolUse:Bash"},
		{`{"type":"system","subtype":"task_notification","task_id":"task-1","status":"completed","summary":"Synthetic task finished"}`, EventToolEnd, "task-task-1", "Synthetic task finished", ""},
	}
	for _, test := range cases {
		count := 0
		parse(test.line, func(ev Event) {
			count++
			if ev.Kind != test.kind || ev.ToolID != test.id || ev.ToolHookName != test.hookName || !strings.Contains(ev.ToolMeta+ev.ToolDetail, test.detail) {
				t.Errorf("expected %q in event kind %v for %q with hook name %q, got %+v", test.detail, test.kind, test.id, test.hookName, ev)
			}
		})
		if count != 1 {
			t.Errorf("expected one normalized event for %s, got %d", test.line, count)
		}
	}
}

func TestCodexToolCompletionRetainsContext(t *testing.T) {
	newCodexParser()(`{"type":"item.completed","item":{"id":"mcp","type":"mcp_tool_call","server":"sample","tool":"lookup","arguments":{"name":"synthetic input"},"result":{"content":[{"type":"text","text":"synthetic output"}],"structured_content":{"found":true}}}}`, func(ev Event) {
		for _, want := range []string{"synthetic input", "synthetic output", `"found":true`} {
			if !strings.Contains(ev.ToolDetail, want) {
				t.Errorf("tool detail lost %q: %q", want, ev.ToolDetail)
			}
		}
	})
}

func TestClaudeCommandMetadataUsesBashInput(t *testing.T) {
	commands := make(map[string]string)
	newClaudeParser()(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"shell","name":"Bash","input":{"command":"gh pr create --fill"}},{"type":"tool_use","id":"other","name":"sample_tool","input":{"command":"gh pr create --fill"}}]}}`, func(ev Event) {
		if ev.Kind == EventToolStart {
			commands[ev.ToolID] = ev.ToolCommand
		}
	})
	if commands["shell"] != "gh pr create --fill" || commands["other"] != "" {
		t.Fatalf("unexpected command metadata: %v", commands)
	}
}

func TestExtractCodexDirectives(t *testing.T) {
	cases := []struct {
		name      string
		in        string
		wantText  string
		wantTitle []string
	}{
		{
			name: "between paragraphs",
			in: strings.Join([]string{
				"First update.",
				"",
				`::browser-complete{title="Located sample app"}`,
				"",
				`::browser-complete{title="Checked preview window"}`,
				"",
				"Final summary.",
			}, "\n"),
			wantText:  "First update.\n\nFinal summary.",
			wantTitle: []string{"Located sample app", "Checked preview window"},
		},
		{
			name:      "standalone directive only",
			in:        `::browser-complete{title="Verified page title"}`,
			wantText:  "",
			wantTitle: []string{"Verified page title"},
		},
		{
			name:      "leading directive trims blank line",
			in:        "::browser-complete{title=\"Opened preview\"}\n\nNext paragraph.",
			wantText:  "Next paragraph.",
			wantTitle: []string{"Opened preview"},
		},
		{
			name:      "trailing directive trims blank line",
			in:        "Finished check.\n\n::browser-complete{title=\"Closed tab\"}",
			wantText:  "Finished check.",
			wantTitle: []string{"Closed tab"},
		},
		{
			name:      "escaped quotes and extra attrs",
			in:        `::browser-complete{status="ok" title="Checked \"Alpha\" tab"}`,
			wantText:  "",
			wantTitle: []string{`Checked "Alpha" tab`},
		},
		{
			name: "preserves fenced code block",
			in: strings.Join([]string{
				"Example syntax:",
				"```markdown",
				`::browser-complete{title="Literal example"}`,
				"```",
			}, "\n"),
			wantText: strings.Join([]string{
				"Example syntax:",
				"```markdown",
				`::browser-complete{title="Literal example"}`,
				"```",
			}, "\n"),
		},
		{
			name:      "preserves unknown directive",
			in:        "::custom-note{title=\"Keep me\"}\n\nBody.",
			wantText:  "::custom-note{title=\"Keep me\"}\n\nBody.",
			wantTitle: nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotText, gotDirs := ExtractCodexDirectives(tc.in)
			if gotText != tc.wantText {
				t.Fatalf("clean text = %q, want %q", gotText, tc.wantText)
			}
			if len(gotDirs) != len(tc.wantTitle) {
				t.Fatalf("directives = %+v, want %d items", gotDirs, len(tc.wantTitle))
			}
			for i, want := range tc.wantTitle {
				if gotDirs[i].Name != "browser-complete" || gotDirs[i].Title != want {
					t.Fatalf("directive[%d] = %+v, want title %q", i, gotDirs[i], want)
				}
			}
		})
	}
}

func TestCodexStreamKeepsMessageIdentityAcrossTools(t *testing.T) {
	parse := newCodexParser()
	var ids []string
	for _, line := range []string{
		`{"type":"item.started","item":{"id":"m-1","type":"agent_message","text":"Sample "}}`,
		`{"type":"item.started","item":{"id":"cmd","type":"command_execution","command":"mock-check"}}`,
		`{"type":"item.completed","item":{"id":"m-1","type":"agent_message","text":"Sample result."}}`,
		`{"type":"item.completed","item":{"id":"m-2","type":"agent_message","text":"Next sample."}}`,
	} {
		parse(line, func(ev Event) {
			if ev.Kind == EventText {
				ids = append(ids, ev.TextID)
			}
		})
	}
	if strings.Join(ids, ",") != "m-1,m-1,m-2" {
		t.Fatalf("unexpected message IDs: %q", ids)
	}
}

func TestCodexStreamExtractsBrowserCompleteWithoutFlicker(t *testing.T) {
	// Stream an agent_message incrementally across a directive boundary to verify
	// partial ::browser-... prefixes never leak to EventText before line completion.
	chunks := []string{
		`{"type":"item.started","item":{"id":"m-1","type":"agent_message","text":"Start update.\n\n::brow"}}`,
		`{"type":"item.updated","item":{"id":"m-1","type":"agent_message","text":"Start update.\n\n::browser-complete{title=\"Located sample app\"}\n\n::browser-complete{title=\"Checked"}}`,
		`{"type":"item.completed","item":{"id":"m-1","type":"agent_message","text":"Start update.\n\n::browser-complete{title=\"Located sample app\"}\n\n::browser-complete{title=\"Checked window\"}\n\nDone."}}`,
		`{"type":"item.completed","item":{"id":"m-2","type":"agent_message","text":"::browser-complete{title=\"Standalone step\"}"}}`,
	}

	var textChunks []string
	var statuses []string
	parse := newCodexParser()
	for _, line := range chunks {
		parse(line, func(ev Event) {
			switch ev.Kind {
			case EventText:
				if strings.Contains(ev.Text, "::browser") {
					t.Fatalf("partial directive leaked into EventText: %q", ev.Text)
				}
				textChunks = append(textChunks, ev.Text)
			case EventStatus:
				statuses = append(statuses, ev.Text)
			}
		})
	}

	gotText := strings.Join(textChunks, "")
	if gotText != "Start update.\n\nDone." {
		t.Fatalf("streamed text = %q, want %q", gotText, "Start update.\n\nDone.")
	}
	wantStatuses := []string{"Located sample app", "Checked window", "Standalone step"}
	if strings.Join(statuses, "|") != strings.Join(wantStatuses, "|") {
		t.Fatalf("statuses = %v, want %v", statuses, wantStatuses)
	}
}

func TestClaudePerStepUsageEmission(t *testing.T) {
	lines := []string{
		`{"type":"stream_event","event":{"type":"message_start"}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"Step 1"}}}`,
		`{"type":"assistant","message":{"id":"msg_step_1","model":"claude-sonnet-4","content":[{"type":"text","text":"Step 1"}],"usage":{"input_tokens":1500,"cache_read_input_tokens":12000,"cache_creation_input_tokens":500,"output_tokens":180}}}`,
		`{"type":"stream_event","event":{"type":"message_start"}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"Thinking..."}}}`,
		`{"type":"assistant","message":{"id":"msg_step_2","model":"claude-sonnet-4","content":[{"type":"thinking","thinking":"Thinking..."},{"type":"text","text":"Done"}],"usage":{"input_tokens":800,"cache_read_input_tokens":14200,"cache_creation_input_tokens":0,"output_tokens":240}}}`,
		`{"type":"result","subtype":"success","total_cost_usd":0.062,"usage":{"input_tokens":2300,"cache_read_input_tokens":26200,"cache_creation_input_tokens":500,"output_tokens":420},"modelUsage":{"claude-sonnet-4":{"contextWindow":200000}}}`,
	}

	var stepUsages []*StepUsage
	var finalUsage *UsageStats
	parse := newClaudeParser()
	for _, l := range lines {
		parse(l, func(ev Event) {
			if ev.Kind != EventUsage || ev.Usage == nil {
				return
			}
			if ev.Usage.StepOnly && ev.Usage.Step != nil {
				stepUsages = append(stepUsages, ev.Usage.Step)
			} else if !ev.Usage.StepOnly {
				finalUsage = ev.Usage
			}
		})
	}
	if len(stepUsages) != 2 {
		t.Fatalf("expected 2 mid-turn per-step usage events, got %d: %+v", len(stepUsages), stepUsages)
	}
	if stepUsages[0].StepID != "msg_step_1" || stepUsages[0].ContextUsed != 14000 || stepUsages[0].CachedTokens != 12000 {
		t.Fatalf("unexpected step 0: %+v", stepUsages[0])
	}
	if stepUsages[1].StepID != "msg_step_2" || stepUsages[1].ContextUsed != 15000 || stepUsages[1].OutputTokens != 240 {
		t.Fatalf("unexpected step 1: %+v", stepUsages[1])
	}
	if finalUsage == nil || finalUsage.ContextWindow != 200000 || finalUsage.CostUSD < 0.06 {
		t.Fatalf("unexpected final turn usage: %+v", finalUsage)
	}
}
