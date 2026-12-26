package agent

import (
	"encoding/json"
	"testing"
	"time"
)

func TestCodexStepFirstActivityAndTokenTiming(t *testing.T) {
	var steps []*StepUsage
	s := &codexAppServerSession{
		goals:       codexGoals{timeout: time.NewTimer(goalTurnTimeout)},
		threadID:    "main",
		cmdCommands: make(map[string]string),
		onEvent: func(e Event) {
			if e.Kind == EventUsage && e.Usage.Step != nil {
				steps = append(steps, e.Usage.Step)
			}
		},
	}
	notify := func(method, params string) { s.handleNotification(method, json.RawMessage(params)) }
	notify("turn/started", `{"turn":{"id":"t"}}`)
	notify("item/started", `{"threadId":"child","item":{"type":"reasoning"}}`)
	notify("item/started", `{"item":{"type":"userMessage"}}`)
	notify("item/reasoning/textDelta", `{"delta":""}`)
	if !s.codexStepActivityAt.IsZero() || !s.codexStepFirstTokenAt.IsZero() {
		t.Fatal("unrelated events started the step timer")
	}

	notify("item/started", `{"item":{"type":"commandExecution","id":"tool"}}`)
	if s.codexStepActivityAt.IsZero() {
		t.Fatal("tool start was not captured")
	}
	s.codexStepStartedAt = s.codexStepActivityAt.Add(-3 * time.Second)
	const usage = `{"tokenUsage":{"total":{"totalTokens":400},"last":{"inputTokens":300,"outputTokens":100}}}`
	notify("thread/tokenUsage/updated", usage)
	notify("thread/tokenUsage/updated", usage)
	if len(steps) != 1 || steps[0].FirstItemMs != 3000 || steps[0].TTFTMs != 0 || steps[0].TokensPerSec <= 0 || steps[0].TokensPerSec > 34 {
		t.Fatalf("expected one whole-step rate and a separate tool timer: %+v", steps)
	}
	if !s.codexStepActivityAt.IsZero() {
		t.Fatal("tool timer leaked into next step")
	}

	notify("item/started", `{"item":{"type":"reasoning"}}`)
	if s.codexStepActivityAt.IsZero() {
		t.Fatal("missing reasoning item time")
	}
	notify("item/reasoning/summaryTextDelta", `{"delta":"text"}`)
	if s.codexStepFirstTokenAt.IsZero() {
		t.Fatal("missing text delta")
	}
	s.codexStepStartedAt = s.codexStepFirstTokenAt.Add(-2 * time.Second)
	notify("thread/tokenUsage/updated", `{"tokenUsage":{"total":{"totalTokens":900},"last":{"inputTokens":400,"outputTokens":100}}}`)
	if len(steps) != 2 || steps[1].TTFTMs != 2000 || steps[1].FirstItemMs != 0 {
		t.Fatalf("measured delta must win over a reasoning start: %+v", steps)
	}
	notify("item/started", `{"item":{"type":"reasoning"}}`)
	notify("turn/started", `{"turn":{"id":"new"}}`)
	if !s.codexStepActivityAt.IsZero() || !s.codexStepFirstTokenAt.IsZero() {
		t.Fatal("timing crossed a turn boundary")
	}
}

func TestCodexResolvedModelForUsage(t *testing.T) {
	var models []string
	s := &codexAppServerSession{
		threadID: "main", goals: codexGoals{timeout: time.NewTimer(goalTurnTimeout)},
		onEvent: func(e Event) {
			if e.Kind == EventUsage && e.Usage.Step != nil {
				models = append(models, e.Usage.Step.Model)
			}
		},
	}
	_, _, s.codexThreadModel = extractCodexThread(json.RawMessage(`{"thread":{"id":"main"},"model":"cli-default"}`))
	notify := func(method, params string) { s.handleNotification(method, json.RawMessage(params)) }
	notify("turn/started", `{"turn":{"id":"t"}}`)
	notify("model/rerouted", `{"threadId":"child","fromModel":"cli-default","toModel":"worker"}`)
	notify("thread/tokenUsage/updated", `{"tokenUsage":{"total":{"totalTokens":1},"last":{"outputTokens":1}}}`)
	notify("model/rerouted", `{"threadId":"main","fromModel":"cli-default","toModel":"alternate"}`)
	notify("thread/tokenUsage/updated", `{"tokenUsage":{"total":{"totalTokens":3},"last":{"outputTokens":2}}}`)
	notify("turn/started", `{"turn":{"id":"t2"}}`)
	notify("thread/tokenUsage/updated", `{"tokenUsage":{"total":{"totalTokens":6},"last":{"outputTokens":3}}}`)
	if len(models) != 3 || models[0] != "cli-default" || models[1] != "alternate" || models[2] != "cli-default" || s.req.Model != "" {
		t.Fatalf("metered models %v, requested %q", models, s.req.Model)
	}
}
