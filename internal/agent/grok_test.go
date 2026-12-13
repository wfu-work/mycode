package agent

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestGrokAdvertisedDefaultAuthentication(t *testing.T) {
	t.Setenv("XAI_API_KEY", "")
	for _, method := range []string{"grok.com", "xai.api_key"} {
		raw := json.RawMessage(`{"authMethods":[{"id":"` + method + `"}],"_meta":{"defaultAuthMethodId":"` + method + `"}}`)
		if got, err := grokAuthMethod(raw, ""); got != method || err != nil {
			t.Errorf("auth method = %q, %v; want %q", got, err, method)
		}
	}
}

func TestGrokAppliesTypedModelAndEffort(t *testing.T) {
	session := acpSessionResult{SessionID: "mock-session", ConfigOptions: []acpConfigOptionEntry{
		{ID: "model", Category: "model"},
		{ID: "reasoning_effort", Category: "thought_level"},
	}}
	var changed []string
	call := func(_ context.Context, method string, raw any) (acpMessage, error) {
		params := raw.(map[string]any)
		if method != "session/set_config_option" || params["sessionId"] != session.SessionID {
			t.Fatalf("unexpected RPC %s %v", method, params)
		}
		value, ok := params["value"].(map[string]string)
		if !ok {
			return acpMessage{Error: &acpRPCError{Code: -32602, Message: "expected typed select value"}}, nil
		}
		changed = append(changed, params["configId"].(string)+"="+value["value"])
		return acpMessage{}, nil
	}
	err := configureACPSession(t.Context(), call, &session, "grok", "", RunRequest{Provider: ProviderGrok, Model: "sample-model", Effort: "high"})
	if err != nil || !slices.Equal(changed, []string{"model=sample-model", "reasoning_effort=high"}) {
		t.Fatalf("applied config = %v, err = %v", changed, err)
	}
}

func TestGrokACP(t *testing.T) {
	oldMediaDir := mediaDirOverride
	mediaDirOverride = t.TempDir()
	t.Cleanup(func() { mediaDirOverride = oldMediaDir })
	for _, tc := range []struct {
		name, apiKey, method, session string
	}{
		{"new", "", "cached_token", ""},
		{"resume", "mock-key", "xai.api_key", "mock-session"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XAI_API_KEY", tc.apiKey)
			t.Setenv("MYCODE_TEST_ACP_HELPER", "1")
			t.Setenv("MYCODE_TEST_ACP_SCENARIO", "grok")
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			req := RunRequest{Provider: Provider("grok"), WorktreePath: t.TempDir(), SessionID: tc.session, Prompt: "Say hello"}
			cfg := grokACPConfig(req)
			if !slices.Equal(cfg.Args, []string{"--no-auto-update", "agent", "stdio"}) {
				t.Fatalf("unexpected ACP arguments: %v", cfg.Args)
			}
			cfg.Args = []string{"-test.run=^TestHelperACPServer$"}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			var session, text string
			var thought, plan, shellOutput string
			var usage, exit int
			var image bool
			var statuses []string
			var hooks []Event
			h, err := startACP(ctx, exe, cfg, req, func(ev Event) {
				switch ev.Kind {
				case EventSession:
					session = ev.SessionID
				case EventText:
					if strings.Contains(ev.Text, "![image](file://") {
						image = true
					} else {
						text += ev.Text
					}
				case EventThinking:
					thought += ev.Text
				case EventPlan:
					plan = ev.PlanSteps[0].Title
				case EventToolEnd:
					if ev.ToolHookName != "" {
						hooks = append(hooks, ev)
						return
					}
					shellOutput = ev.ToolDetail
					if ev.ToolExitCode != nil {
						exit = *ev.ToolExitCode
					}
				case EventUsage:
					usage = ev.Usage.TotalTokens
				case EventStatus:
					statuses = append(statuses, ev.StatusKey+"/"+ev.ToolDetail)
				case EventError:
					t.Errorf("unexpected ACP error: %s", ev.Err)
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			<-h.Done()
			if want := firstNonEmpty(tc.session, "acp-sess-101"); session != want || text != "Hello via "+tc.method {
				t.Fatalf("session = %q, text = %q; want session %q and auth method %q", session, text, want, tc.method)
			}
			if thought != "Planning" || plan != "Check fixture" || shellOutput != "mock shell output" || exit != 2 || usage != 15 {
				t.Errorf("thought = %q, plan = %q, tool = %q (%d), usage = %d", thought, plan, shellOutput, exit, usage)
			}
			if !image {
				t.Error("expected an inline image from the Grok ACP response")
			}
			wantStatuses := []string{
				"chat.grok.subagentStarted/explore", "chat.grok.subagentFinished/Checked fixture",
				"chat.grok.taskStarted/mock monitor", "chat.grok.taskFinished/",
				"chat.grok.workflow/Check fixture · started", "chat.statusContextCompacted/",
			}
			if !slices.Equal(statuses, wantStatuses) {
				t.Errorf("statuses = %q; want %q", statuses, wantStatuses)
			}
			if len(hooks) != 6 {
				t.Fatalf("expected three executed hooks on each Grok notification channel, got %+v", hooks)
			}
			for i, target := range []string{"global/check", "project/check", "project/gate"} {
				hook := hooks[i]
				if hook.ToolHookName != "PreToolUse" || hook.ToolTarget != target || hook.ToolID == "" || hook.ToolID != hooks[i+3].ToolID {
					t.Errorf("unexpected hook row or replay identity: %+v", hook)
				}
			}
			if hooks[0].ToolID == hooks[1].ToolID || hooks[1].ToolID == hooks[2].ToolID || hooks[0].ToolID == hooks[2].ToolID {
				t.Fatal("hook runs in the same batch must have distinct IDs")
			}
			if !hooks[1].ToolError || !strings.Contains(hooks[1].ToolDetail, "Synthetic failure") || !strings.Contains(hooks[1].ToolDetail, "Synthetic output") {
				t.Errorf("failed hook lost its diagnostics: %+v", hooks[1])
			}
			if hooks[2].ToolError || hooks[2].ToolMeta != "denied" {
				t.Errorf("blocked hook should show a denial rather than a failure: %+v", hooks[2])
			}
		})
	}
}

func TestGrokInteractiveCommand(t *testing.T) {
	req := RunRequest{Provider: Provider("grok"), SessionID: "mock-session", Model: "mock-model", Effort: "high"}
	spec, err := BuildInteractiveCommand(req, false)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"grok", "--resume", "mock-session", "--model", "mock-model", "--effort", "high"}
	if !slices.Equal(spec.Command, want) || spec.Display != strings.Join(want, " ") {
		t.Fatalf("interactive command = %+v; want %v", spec, want)
	}
}
