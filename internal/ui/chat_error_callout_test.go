package mycodeui

import (
	"testing"

	"mycode/internal/agent"
)

func TestParseAndClassifyAgentErrorParagraph(t *testing.T) {
	cases := []struct {
		name       string
		input      string
		wantOK     bool
		wantKind   agentErrorKind
		wantDetail string
	}{
		{
			name:       "zh model capacity",
			input:      "Agent 出错：Selected model is at capacity. Please try a different model.",
			wantOK:     true,
			wantKind:   agentErrorModelCapacity,
			wantDetail: "Selected model is at capacity. Please try a different model.",
		},
		{
			name:       "en network connection refused",
			input:      "Agent error: Post https://api.example.com: dial tcp 1.2.3.4:443: connection refused",
			wantOK:     true,
			wantKind:   agentErrorNetwork,
			wantDetail: "Post https://api.example.com: dial tcp 1.2.3.4:443: connection refused",
		},
		{
			name:       "auth 401",
			input:      "Agent 出错：HTTP 401 Unauthorized: invalid_api_key",
			wantOK:     true,
			wantKind:   agentErrorAuth,
			wantDetail: "HTTP 401 Unauthorized: invalid_api_key",
		},
		{
			name:       "model context length",
			input:      "Agent error: context_length_exceeded",
			wantOK:     true,
			wantKind:   agentErrorModel,
			wantDetail: "context_length_exceeded",
		},
		{
			name:       "generic agent error",
			input:      "Agent 出错：unexpected tool exit",
			wantOK:     true,
			wantKind:   agentErrorGeneric,
			wantDetail: "unexpected tool exit",
		},
		{
			name:   "regular prose starting with Error stays plain text",
			input:  "Error: this is normal prose explaining an example",
			wantOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := parseAgentErrorParagraph(tc.input)
			if ok != tc.wantOK {
				t.Fatalf("ok=%v want %v (got=%+v)", ok, tc.wantOK, got)
			}
			if !ok {
				return
			}
			if got.Kind != tc.wantKind || got.Detail != tc.wantDetail {
				t.Fatalf("got=%+v want kind=%v detail=%q", got, tc.wantKind, tc.wantDetail)
			}
		})
	}
}

func TestApplyAgentEventDeduplicatesRepeatedErrors(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	th := app.Threads[0]
	msg := &Message{ID: "m-err-dedup"}
	th.Messages = append(th.Messages, msg)

	ev := agent.Event{Kind: agent.EventError, Err: "Selected model is at capacity. Please try a different model."}
	app.applyAgentEvent(th, msg, ev, nil, false)
	app.applyAgentEvent(th, msg, ev, nil, false)

	want := "Agent 出错：Selected model is at capacity. Please try a different model."
	if msg.Text != want {
		t.Fatalf("expected deduplicated error text %q, got %q", want, msg.Text)
	}

	// Render a message containing legacy duplicate error paragraphs and verify collapsed ×2 callout card.
	msg.Text = want + "\n\n" + want
	app.ActiveThreadID = th.ID
	app.Panes[0].Tabs[0].ThreadID = th.ID
	app.Sync()
	tester.Frame()

	if !tester.HasText(app.t("chat.error.modelCapacity")) {
		t.Fatalf("expected model capacity callout title %q in rendered chat, got %v", app.t("chat.error.modelCapacity"), tester.Texts())
	}
	if !tester.HasText("×2") {
		t.Fatalf("expected collapsed repeat badge ×2 in rendered chat, got %v", tester.Texts())
	}
}
