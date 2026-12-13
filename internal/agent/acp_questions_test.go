package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

const mockACPForm = `{"mode":"form","toolCallId":"mock-call","sessionId":"mock","message":"Questions","requestedSchema":{"type":"object","properties":{
	"q0":{"type":"string","description":"Which color?","oneOf":[{"const":"amber","title":"Amber (Recommended)"},{"const":"blue","title":"Blue"}]},
	"q0_custom":{"type":"string","title":"Color (other)"},
	"q1":{"type":"array","description":"Which sizes?","items":{"anyOf":[{"const":"s","title":"Small"},{"const":"l","title":"Large"}]}},
	"q1_custom":{"type":"string","title":"Sizes (other)"},
	"q2":{"type":"string","description":"Any notes?"}
},"required":["q2"]}}`

func TestACPQuestionWire(t *testing.T) {
	mode := os.Getenv("MYCODE_ACP_QUESTION_WIRE")
	if mode == "" {
		return
	}
	const envelope = `{"jsonrpc":"2.0",`
	scan := bufio.NewScanner(os.Stdin)
	var promptID json.RawMessage
	for scan.Scan() {
		var message acpMessage
		if err := json.Unmarshal(scan.Bytes(), &message); err != nil {
			os.Exit(91)
		}
		switch message.Method {
		case "initialize":
			if !strings.Contains(string(message.Params), `"elicitation":{"form":{}}`) {
				os.Exit(92)
			}
			fmt.Printf(envelope+"\"id\":%s,\"result\":{\"protocolVersion\":1}}\n", message.ID)
		case "session/new":
			fmt.Printf(envelope+"\"id\":%s,\"result\":{\"sessionId\":\"mock\"}}\n", message.ID)
		case "session/prompt":
			promptID = message.ID
			fmt.Printf(envelope+`"id":"question","method":%q,"params":%s}`+"\n", mode, os.Getenv("MYCODE_ACP_PARAMS"))
		case "":
			if string(message.ID) != `"question"` {
				continue
			}
			fmt.Printf(envelope+"\"method\":\"session/update\",\"params\":{\"sessionId\":\"mock\",\"update\":{\"sessionUpdate\":\"agent_message_chunk\",\"content\":{\"type\":\"text\",\"text\":%q}}}}\n", string(message.Result))
			fmt.Printf(envelope+"\"id\":%s,\"result\":{\"stopReason\":\"end_turn\"}}\n", promptID)
		}
	}
	os.Exit(0)
}

func TestACPQuestionsReplyOnTheSameTurn(t *testing.T) {
	const cursor = `{"toolCallId":"mock-call","questions":[{"id":"mock","prompt":"Choose","allowMultiple":true,"options":[{"id":"a","label":"One"},{"id":"b","label":"Two"}]}]}`
	const cursorFallback = `{"sessionId":"mock","toolCall":{"toolCallId":"mock-call","title":"Choose","kind":"other","content":[{"type":"content","content":{"type":"text","text":"Which color?"}}]},"options":[{"optionId":"mock-first","name":"Amber","kind":"allow_once"},{"optionId":"mock-second","name":"Blue","kind":"allow_once"},{"optionId":"__ask_question_skip__","name":"Skip","kind":"reject_once"}]}`
	const hermes = `{"sessionId":"mock","toolCall":{"toolCallId":"clarify-mock","title":"Which color?","kind":"other"},"options":[{"optionId":"choice-0","kind":"allow_once","name":"Amber"},{"optionId":"choice-1","kind":"allow_once","name":"Blue"},{"optionId":"skip","kind":"reject_once","name":"Skip"}]}`
	const agy = `{"sessionId":"mock","toolCall":{"toolCallId":"interaction_mock","title":"Which color?"},"options":[{"optionId":"amber","kind":"allow_once","name":"Amber"},{"optionId":"blue","kind":"allow_once","name":"Blue"}]}`
	const kimi = `{"sessionId":"mock","toolCall":{"toolCallId":"mock-call","title":"AskUserQuestion","content":[{"type":"content","content":{"type":"text","text":"Which color?"}}]},"options":[{"optionId":"q0_opt_0","kind":"allow_once","name":"Amber"},{"optionId":"q0_opt_1","kind":"allow_once","name":"Blue"},{"optionId":"q0_skip","kind":"reject_once","name":"Skip"}]}`
	const grok = `{"sessionId":"mock","toolCallId":"mock-call","questions":[{"question":"Color?","options":[{"label":"Amber"},{"label":"Blue","description":"Cool"}]},{"question":"Sizes?","multiSelect":true,"options":[{"label":"S"},{"label":"L"}]},{"question":"Notes?","options":[]},{"question":"Extra?","options":[]}]}`
	const form = `{"sessionId":"mock","mode":"form","serverName":"mock-server","message":"Show labels?","requestedSchema":{"type":"object","properties":{"value":{"type":"boolean"}},"required":["value"]}}`
	second := []QuestionAnswer{{Selected: []int{1}}}
	for _, tc := range []struct {
		name           string
		provider       Provider
		method, params string
		answers        []QuestionAnswer
		wire           string
	}{
		{"form", ProviderOpenCode, "elicitation/create", mockACPForm, []QuestionAnswer{{Selected: []int{1}}, {Selected: []int{0, 1}, Other: "Medium"}, {Other: "Synthetic note"}}, `{"action":"accept","content":{"q0":"blue","q1":["s","l"],"q1_custom":"Medium","q2":"Synthetic note"}}`},
		{"agy", ProviderAntigravity, "session/request_permission", agy, second, `{"outcome":{"optionId":"blue","outcome":"selected"}}`},
		{"kimi", ProviderKimi, "session/request_permission", kimi, second, `{"outcome":{"optionId":"q0_opt_1","outcome":"selected"}}`},
		{"omp", ProviderOhMyPi, "elicitation/create", form, second, `{"action":"accept","content":{"value":false}}`},
		{"grok", ProviderGrok, "_x.ai/ask_user_question", grok, []QuestionAnswer{{Selected: []int{1}}, {Selected: []int{0, 1}}, {Other: "mock note"}, {}}, `{"annotations":{"Notes?":{"notes":"mock note"}},"answers":{"Color?":"Blue","Notes?":"Other","Sizes?":["S","L"]},"outcome":"accepted"}`},
		{"grok-cancel", ProviderGrok, "x.ai/ask_user_question", grok, nil, `{"outcome":"cancelled"}`},
		{"grok-mcp", ProviderGrok, "x.ai/mcp/elicit", form, second, `{"content":{"value":false},"outcome":"accept"}`},
		{"grok-mcp-decline", ProviderGrok, "_x.ai/mcp/elicit", form, nil, `{"outcome":"decline"}`},
		{"cursor", ProviderCursor, "cursor/ask_question", cursor, []QuestionAnswer{{Selected: []int{1, 0}}}, `{"outcome":{"answers":[{"questionId":"mock","selectedOptionIds":["b","a"]}],"outcome":"answered"}}`},
		{"cursor-fallback", ProviderCursor, "session/request_permission", cursorFallback, second, `{"outcome":{"optionId":"mock-second","outcome":"selected"}}`},
		{"cursor-plan", ProviderCursor, "cursor/create_plan", `{"plan":"Mock plan"}`, nil, `Mock plan{"outcome":{"outcome":"accepted"}}`},
		{"permission-fallback", ProviderHermes, "session/request_permission", hermes, second, `{"outcome":{"optionId":"choice-1","outcome":"selected"}}`},
	} {
		for _, runner := range []struct {
			name string
			pool *acpSessionPool
		}{
			{"single", nil},
			{"pooled", newACPSessionPool()},
		} {
			if runner.pool != nil {
				defer runner.pool.CloseAll()
			}
			t.Run(tc.name+"/"+runner.name, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				events := make(chan Event, 32)
				handle, err := startACPWithPool(ctx, runner.pool, os.Args[0], acpConfig{
					Args:     []string{"-test.run=^TestACPQuestionWire$"},
					ExtraEnv: []string{"MYCODE_ACP_QUESTION_WIRE=" + tc.method, "MYCODE_ACP_PARAMS=" + strings.ReplaceAll(tc.params, "\n", "")},
				}, RunRequest{Provider: tc.provider, ThreadID: "mock-thread", Prompt: "Synthetic question", WorktreePath: t.TempDir()}, func(ev Event) { events <- ev })
				if err != nil {
					t.Fatal(err)
				}
				defer handle.Cancel()
				var response string
				for {
					select {
					case ev := <-events:
						switch ev.Kind {
						case EventApproval:
							t.Fatal("a clarification appeared as approval")
						case EventQuestions:
							if ev.QuestionRequest == nil || len(ev.Questions) == 0 || (tc.answers != nil && len(ev.Questions) != len(tc.answers)) || !ev.QuestionRequest.Pending() {
								t.Fatalf("unexpected questionnaire: %+v", ev.Questions)
							}
							if (tc.name == "form" || tc.name == "kimi" || tc.name == "grok" || tc.provider == ProviderCursor) && ev.ToolID != "mock-call" {
								t.Errorf("missing tool call ID: %q", ev.ToolID)
							}
							if tc.method == "session/request_permission" && (ev.Questions[0].Prompt != "Which color?" || len(ev.Questions[0].Options) != 2 || !ev.Questions[0].HasOther) {
								t.Fatalf("wrong fallback choices: %+v", ev.Questions)
							}
							if tc.name == "grok" && (!ev.Questions[1].MultiSelect || ev.Questions[0].Options[1].Description != "Cool" || ev.QuestionRequest.Reply([]QuestionAnswer{{Selected: []int{2}}, {}, {}, {}})) {
								t.Fatal("invalid Grok questionnaire")
							}
							if ev.QuestionRequest.Reply([]QuestionAnswer{}) || !ev.QuestionRequest.Reply(tc.answers) || ev.QuestionRequest.Reply(tc.answers) {
								t.Fatal("question reply must validate answers and accept exactly one response")
							}
						case EventText:
							response += ev.Text
						case EventError:
							t.Fatal(ev.Err)
						case EventDone:
							if response != tc.wire {
								t.Fatalf("response = %q, want %q", response, tc.wire)
							}
							return
						}
					case <-ctx.Done():
						t.Fatal(ctx.Err())
					}
				}
			})
		}
	}
}

func TestHermesElicitationAnswers(t *testing.T) {
	for _, tc := range []struct {
		schema string
		answer QuestionAnswer
		value  any
	}{
		{`{"type":"string"}`, QuestionAnswer{Other: "Blue"}, "Blue"},
		{`{"type":"string","enum":["Amber","Blue"]}`, QuestionAnswer{Selected: []int{1}}, "Blue"},
		{`{"type":"array","items":{"type":"string","enum":["Amber","Blue"]}}`, QuestionAnswer{Selected: []int{0, 1}}, []string{"Amber", "Blue"}},
	} {
		items, prepare := parseACPForm(json.RawMessage(`{"mode":"form","message":"Which colors?","requestedSchema":{"type":"object","required":["answer"],"properties":{"answer":` + tc.schema + `}}}`))
		if len(items) != 1 || items[0].Prompt != "Which colors?" {
			t.Fatalf("items: %+v", items)
		}
		response, ok := prepare([]QuestionAnswer{tc.answer})
		if !ok || !reflect.DeepEqual(response, map[string]any{"action": "accept", "content": map[string]any{"answer": tc.value}}) {
			t.Fatalf("response: %+v, ok: %v", response, ok)
		}
	}
}

func TestACPFormTypedAnswers(t *testing.T) {
	items, prepare := parseACPForm(json.RawMessage(`{"mode":"form","message":"Which palette?","requestedSchema":{"type":"object","properties":{
 "a":{"type":"string","title":"Color","description":"Used for labels","oneOf":[{"const":"blue","title":"Blue"}]},
 "b":{"type":"boolean"},"c":{"type":"integer","minimum":1,"maximum":9},"d":{"type":"number"},"e":{"type":"number"}
 },"required":["a","b","c","d"]}}`))
	if len(items) != 5 {
		t.Fatalf("form was dropped: %+v", items)
	}
	for _, part := range []string{"Which palette?", "Color", "Used for labels"} {
		if !strings.Contains(items[0].Prompt, part) {
			t.Fatalf("missing %q in %q", part, items[0].Prompt)
		}
	}
	if len(items[1].Options) != 2 || !items[1].HasOther {
		t.Fatal("expected boolean choice")
	}
	answers := []QuestionAnswer{{Selected: []int{0}}, {Selected: []int{0}}, {Other: "3"}, {Other: "-1.25"}, {}}
	got, ok := prepare(answers)
	data, _ := json.Marshal(got)
	if !ok || string(data) != `{"action":"accept","content":{"a":"blue","b":true,"c":3,"d":-1.25}}` {
		t.Fatalf("wrong wire types: %s", data)
	}
	for _, bad := range []string{"3.7", "0", "10", "NaN", "0x2", ""} {
		answers[2].Other = bad
		if _, ok := prepare(answers); ok {
			t.Errorf("accepted integer %q", bad)
		}
	}
	answers[2].Other = "3"
	for _, bad := range []string{"NaN", "+Inf", "1e500", "abc"} {
		answers[3].Other = bad
		if _, ok := prepare(answers); ok {
			t.Errorf("accepted number %q", bad)
		}
	}
}

func TestACPFormOtherAndPrompt(t *testing.T) {
	items, prepare := parseACPForm(json.RawMessage(`{"mode":"form","message":"Which size?","requestedSchema":{"type":"object","properties":{
 "size":{"type":"string","title":"Which size?","enum":["small","large"]},"size__other":{"type":"string"}
 }}}`))
	if len(items) != 1 || items[0].HasOther || items[0].Prompt != "Which size?" {
		t.Fatalf("items: %+v", items)
	}
	got, ok := prepare([]QuestionAnswer{{Other: "medium"}})
	if !ok || !reflect.DeepEqual(got, map[string]any{"action": "accept", "content": map[string]any{"size__other": "medium"}}) {
		t.Fatalf("other: %+v", got)
	}
}

func TestACPQuestionPermissionBoundaries(t *testing.T) {
	q := acpQuestions{ctx: t.Context(), emit: func(Event) { t.Fatal("unexpected question") }}
	var params acpPermissionParams
	if err := json.Unmarshal([]byte(`{"toolCall":{"title":"AskUserQuestion","toolCallId":"interaction_mock"},"options":[{"optionId":"q0_opt_0","kind":"allow_always","name":"Mock"}]}`), &params); err != nil {
		t.Fatal(err)
	}
	for _, provider := range []Provider{ProviderAntigravity, ProviderKimi, ProviderHermes} {
		if q.permission(provider, json.RawMessage("1"), params) {
			t.Fatal("persistent permission should remain an approval")
		}
	}
	params.Options[0].Kind = "allow_once"
	if q.permission(ProviderOpenCode, json.RawMessage("2"), params) {
		t.Fatal("unexpected cross-provider question")
	}
	if q.handle(ProviderOpenCode, acpMessage{Method: "x.ai/ask_user_question"}) {
		t.Fatal("unexpected cross-provider Grok request")
	}
}

func TestACPQuestionFormContext(t *testing.T) {
	raw := json.RawMessage(`{"mode":"form","message":"Choose a color?\nChoose a size?","requestedSchema":{"type":"object","properties":{
 "q0":{"title":"Palette","type":"string","enum":["Blue"]},
 "q1":{"title":"Dimensions","type":"string","enum":["Large"]}}}}`)
	items, _ := parseACPForm(raw)
	if len(items) != 2 || items[0].Prompt != "Choose a color?\nPalette" || items[1].Prompt != "Choose a size?\nDimensions" {
		t.Fatalf("wrong question context: %+v", items)
	}
}

func TestACPFormCustomSelectionBounds(t *testing.T) {
	items, prepare := parseACPForm(json.RawMessage(`{"mode":"form","message":"Pick a color","requestedSchema":{"type":"object","properties":{
 "color":{"type":"array","items":{"enum":["amber","blue"]},"minItems":1,"maxItems":2},
 "color_custom":{"type":"string"}
 },"required":["color"]}}`))
	if len(items) != 1 {
		t.Fatal(items)
	}
	if _, ok := prepare([]QuestionAnswer{{Other: "green"}}); !ok {
		t.Fatal("custom answer counts toward minimum")
	}
	if _, ok := prepare([]QuestionAnswer{{Selected: []int{0, 1}, Other: "green"}}); ok {
		t.Fatal("custom answer exceeds maximum")
	}
	if _, ok := prepare([]QuestionAnswer{{Selected: []int{1, 1}}}); ok {
		t.Fatal("duplicate selection")
	}
}

func TestParseACPFormMergesFreeFormCompanionFields(t *testing.T) {
	t.Run("antigravity-prompt-referenced-companions", func(t *testing.T) {
		raw := json.RawMessage(`{
			"mode": "form",
			"requestedSchema": {
				"type": "object",
				"properties": {
					"q0": {
						"type": "string",
						"description": "Which release format?",
						"oneOf": [
							{"const": "empty", "title": "Empty commit (Recommended)"},
							{"const": "changelog", "title": "Update changelog"}
						]
					},
					"q0_text": {
						"type": "string",
						"description": "Optional free-form answer to: Which release format?"
					},
					"q1": {
						"type": "array",
						"description": "Which targets?",
						"minItems": 1,
						"items": {
							"type": "string",
							"anyOf": [
								{"const": "docs", "title": "Docs (Recommended)"},
								{"const": "ci", "title": "CI check"},
								{"const": "script", "title": "Local script"}
							]
						}
					},
					"q1_freeform": {
						"type": "string",
						"description": "Optional free-form answer to: Which targets?"
					},
					"q2": {
						"type": "string",
						"description": "Which track?",
						"enum": ["all", "desktop"]
					},
					"alt_track": {
						"type": "string",
						"description": "Optional free-form answer to: Which track?"
					}
				}
			}
		}`)

		items, prepare := parseACPForm(raw)
		if len(items) != 3 {
			t.Fatalf("len(items) = %d, want 3: %+v", len(items), items)
		}
		for i, item := range items {
			if item.HasOther {
				t.Fatalf("item[%d] (%q) HasOther = true, want false so native Other input is shown", i, item.Prompt)
			}
		}
		if !items[1].MultiSelect {
			t.Fatalf("item[1] MultiSelect = false, want true")
		}

		resp, ok := prepare([]QuestionAnswer{
			{Selected: []int{1}},
			{Other: "Custom target"},
			{Other: "  Mobile only  "},
		})
		if !ok {
			t.Fatal("prepare rejected valid answers with companion free-form fields")
		}
		want := map[string]any{
			"action": "accept",
			"content": map[string]any{
				"q0":          "changelog",
				"q1_freeform": "Custom target",
				"alt_track":   "Mobile only",
			},
		}
		if !reflect.DeepEqual(resp, want) {
			t.Fatalf("response = %#v, want %#v", resp, want)
		}
	})

	t.Run("suffix-and-prefix-companion-keys", func(t *testing.T) {
		raw := json.RawMessage(`{
			"mode": "form",
			"requestedSchema": {
				"type": "object",
				"properties": {
					"theme": {"type": "string", "description": "Theme?", "enum": ["light", "dark"]},
					"theme_other": {"type": "string", "title": "Other theme"},
					"size": {"type": "string", "description": "Size?", "enum": ["s", "l"]},
					"size__other": {"type": "string", "title": "Other size"},
					"mode": {"type": "string", "description": "Mode?", "enum": ["fast", "safe"]},
					"modeOther": {"type": "string", "title": "Other mode"},
					"channel": {"type": "string", "description": "Channel?", "enum": ["stable", "beta"]},
					"other_channel": {"type": "string", "title": "Other channel"}
				}
			}
		}`)

		items, prepare := parseACPForm(raw)
		if len(items) != 4 {
			t.Fatalf("len(items) = %d, want 4: %+v", len(items), items)
		}
		for i, item := range items {
			if item.HasOther {
				t.Fatalf("item[%d] HasOther = true, want false", i)
			}
		}
		resp, ok := prepare([]QuestionAnswer{
			{Other: "solarized"},
			{Other: "xl"},
			{Other: "balanced"},
			{Other: "nightly"},
		})
		if !ok {
			t.Fatal("prepare failed for suffix/prefix companion fields")
		}
		want := map[string]any{
			"action": "accept",
			"content": map[string]any{
				"theme_other":   "solarized",
				"size__other":   "xl",
				"modeOther":     "balanced",
				"other_channel": "nightly",
			},
		}
		if !reflect.DeepEqual(resp, want) {
			t.Fatalf("response = %#v, want %#v", resp, want)
		}
	})

	t.Run("keeps-standalone-optional-and-required-text-fields", func(t *testing.T) {
		raw := json.RawMessage(`{
			"mode": "form",
			"requestedSchema": {
				"type": "object",
				"required": ["required_note"],
				"properties": {
					"color": {"type": "string", "description": "Color?", "enum": ["red", "blue"]},
					"notes": {"type": "string", "description": "Any optional notes?"},
					"required_note": {"type": "string", "description": "Optional free-form answer to: Color?"}
				}
			}
		}`)

		items, _ := parseACPForm(raw)
		if len(items) != 3 {
			t.Fatalf("len(items) = %d, want 3 (standalone optional & required fields must not merge): %+v", len(items), items)
		}
		if !items[0].HasOther {
			t.Fatal("choice field without companion must keep HasOther = true")
		}
	})

	t.Run("preserves-json-property-order-and-enum-names", func(t *testing.T) {
		raw := json.RawMessage(`{
			"mode": "form",
			"requestedSchema": {
				"type": "object",
				"properties": {
					"zeta": {"type": "string", "description": "First?", "enum": ["a", "b"], "enumNames": ["Alpha (Recommended)", "Beta"]},
					"alpha": {"type": "string", "description": "Second?", "enum": ["x", "y"]},
					"q10": {"type": "string", "description": "Third?", "enum": ["1", "2"]},
					"q2": {"type": "string", "description": "Fourth?", "enum": ["3", "4"]}
				}
			}
		}`)

		items, prepare := parseACPForm(raw)
		if len(items) != 4 {
			t.Fatalf("len(items) = %d, want 4", len(items))
		}
		wantPrompts := []string{"First?", "Second?", "Third?", "Fourth?"}
		for i, want := range wantPrompts {
			if items[i].Prompt != want {
				t.Fatalf("items[%d].Prompt = %q, want %q", i, items[i].Prompt, want)
			}
		}
		if items[0].Options[0].Label != "Alpha" || !items[0].Options[0].Recommended {
			t.Fatalf("expected enumNames to supply display label and recommended tag, got %+v", items[0].Options[0])
		}
		resp, ok := prepare([]QuestionAnswer{{Selected: []int{0}}, {Selected: []int{1}}, {}, {}})
		if !ok {
			t.Fatal("prepare failed")
		}
		want := map[string]any{
			"action":  "accept",
			"content": map[string]any{"zeta": "a", "alpha": "y"},
		}
		if !reflect.DeepEqual(resp, want) {
			t.Fatalf("response = %#v, want %#v", resp, want)
		}
	})

	t.Run("trims-whitespace-only-other-answer", func(t *testing.T) {
		raw := json.RawMessage(`{
			"mode": "form",
			"requestedSchema": {
				"type": "object",
				"required": ["q0"],
				"properties": {
					"q0": {"type": "string", "description": "Pick one", "enum": ["a", "b"]},
					"q0_other": {"type": "string", "description": "Optional free-form answer to: Pick one"}
				}
			}
		}`)

		items, prepare := parseACPForm(raw)
		if len(items) != 1 {
			t.Fatalf("len(items) = %d, want 1", len(items))
		}
		if _, ok := prepare([]QuestionAnswer{{Other: "   "}}); ok {
			t.Fatal("whitespace-only Other answer must not satisfy a required question")
		}
	})
}
