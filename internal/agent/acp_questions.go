package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

type acpChoice struct {
	Value       string `json:"const"`
	Title       string `json:"title"`
	Description string `json:"description"`
}

type acpFormField struct {
	Type        string        `json:"type"`
	Title       string        `json:"title"`
	Description string        `json:"description"`
	Enum        []string      `json:"enum"`
	EnumNames   []string      `json:"enumNames"`
	OneOf       []acpChoice   `json:"oneOf"`
	AnyOf       []acpChoice   `json:"anyOf"`
	Items       *acpFormField `json:"items"`
	MinItems    int           `json:"minItems"`
	MaxItems    *int          `json:"maxItems"`
	Minimum     *float64      `json:"minimum"`
	Maximum     *float64      `json:"maximum"`
}

type acpFormProperty struct {
	Key  string
	Spec acpFormField
}

// acpFormProperties preserves the JSON object key order emitted by the ACP
// agent instead of sorting property keys alphabetically.
type acpFormProperties []acpFormProperty

func (p *acpFormProperties) UnmarshalJSON(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return fmt.Errorf("expected properties object")
	}
	var props []acpFormProperty
	indexByKey := make(map[string]int)
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return err
		}
		key, ok := keyTok.(string)
		if !ok {
			return fmt.Errorf("expected property key string")
		}
		var spec acpFormField
		if err := dec.Decode(&spec); err != nil {
			return err
		}
		if idx, exists := indexByKey[key]; exists {
			props[idx].Spec = spec
		} else {
			indexByKey[key] = len(props)
			props = append(props, acpFormProperty{Key: key, Spec: spec})
		}
	}
	if _, err := dec.Token(); err != nil {
		return err
	}
	*p = props
	return nil
}

type acpForm struct {
	Mode       string `json:"mode"`
	Message    string `json:"message"`
	ServerName string `json:"serverName"`
	Schema     struct {
		Type       string            `json:"type"`
		Properties acpFormProperties `json:"properties"`
		Required   []string          `json:"required"`
	} `json:"requestedSchema"`
}

type acpQuestionField struct {
	key      string
	custom   string
	values   []string
	multi    bool
	minItems int
	maxItems *int
}

var acpCompanionKeySuffixes = []string{
	"_custom_answer",
	"_other_answer",
	"_freeform_answer",
	"_free_form_answer",
	"_custom",
	"__other",
	"_other",
	"_freeform",
	"_free_form",
	"_freetext",
	"_free_text",
}

var acpCompanionKeyCamelSuffixes = []string{
	"Custom",
	"Other",
	"Freeform",
	"FreeForm",
	"FreeText",
}

var acpCompanionKeyPrefixes = []string{
	"custom_",
	"other_",
	"freeform_",
	"free_form_",
}

var acpCompanionPromptPrefixes = []string{
	"optional free-form answer to",
	"optional free-form answer for",
	"optional freeform answer to",
	"optional freeform answer for",
	"optional custom answer to",
	"optional custom answer for",
	"optional other answer to",
	"optional other answer for",
	"free-form answer to",
	"free-form answer for",
	"freeform answer to",
	"freeform answer for",
	"custom answer to",
	"custom answer for",
	"other answer to",
	"other answer for",
}

// resolveACPFormCompanions pairs optional free-text properties with their
// parent choice question so write-in siblings from OpenCode/Oh My Pi (*_custom,
// *__other, *_other) and Antigravity ("Optional free-form answer to: <prompt>")
// fold into the parent's native "Other" option instead of splitting into extra questions.
func resolveACPFormCompanions(props []acpFormProperty, formMessage string, required map[string]bool) (map[string]string, map[string]string) {
	customFor := make(map[string]string)
	companionOf := make(map[string]string)

	choiceIndex := make(map[string]int, len(props))
	for i, prop := range props {
		if len(acpFormChoices(prop.Spec)) > 0 {
			choiceIndex[prop.Key] = i
		}
	}

	isCandidate := func(prop acpFormProperty) bool {
		return prop.Spec.Type == "string" &&
			len(acpFormChoices(prop.Spec)) == 0 &&
			!required[prop.Key]
	}

	bind := func(parentKey, companionKey string) bool {
		if _, isChoice := choiceIndex[parentKey]; !isChoice {
			return false
		}
		if _, taken := customFor[parentKey]; taken {
			return false
		}
		customFor[parentKey] = companionKey
		companionOf[companionKey] = parentKey
		return true
	}

	// Pass 1: exact key-derived companion naming (e.g. q0_custom, q0_other, modeOther, other_channel).
	for _, prop := range props {
		if !isCandidate(prop) {
			continue
		}
		if parentKey, ok := matchACPCompanionKey(prop.Key, choiceIndex); ok {
			bind(parentKey, prop.Key)
		}
	}

	// Pass 2: explicit prompt reference (e.g. "Optional free-form answer to: <question>").
	for i, prop := range props {
		if _, alreadyBound := companionOf[prop.Key]; alreadyBound || !isCandidate(prop) {
			continue
		}
		target := firstNonEmpty(
			extractACPCompanionTargetPrompt(prop.Spec.Description),
			extractACPCompanionTargetPrompt(prop.Spec.Title),
		)
		if target == "" {
			continue
		}
		if parentKey := matchACPCompanionPrompt(props, i, target, formMessage, choiceIndex, customFor); parentKey != "" {
			bind(parentKey, prop.Key)
		}
	}

	return customFor, companionOf
}

func matchACPCompanionKey(key string, choiceIndex map[string]int) (string, bool) {
	low := strings.ToLower(key)
	for _, suf := range acpCompanionKeySuffixes {
		if strings.HasSuffix(low, suf) && len(key) > len(suf) {
			parent := key[:len(key)-len(suf)]
			if _, ok := choiceIndex[parent]; ok {
				return parent, true
			}
		}
	}
	for _, suf := range acpCompanionKeyCamelSuffixes {
		if parent, ok := strings.CutSuffix(key, suf); ok && parent != "" {
			if _, exists := choiceIndex[parent]; exists {
				return parent, true
			}
		}
	}
	for _, pre := range acpCompanionKeyPrefixes {
		if strings.HasPrefix(low, pre) && len(key) > len(pre) {
			parent := key[len(pre):]
			if _, ok := choiceIndex[parent]; ok {
				return parent, true
			}
		}
	}
	return "", false
}

func extractACPCompanionTargetPrompt(text string) string {
	trimmed := strings.TrimSpace(text)
	low := strings.ToLower(trimmed)
	for _, prefix := range acpCompanionPromptPrefixes {
		if !strings.HasPrefix(low, prefix) {
			continue
		}
		rest := strings.TrimSpace(trimmed[len(prefix):])
		if after, ok := strings.CutPrefix(rest, ":"); ok {
			return strings.TrimSpace(after)
		}
		if after, ok := strings.CutPrefix(rest, "："); ok {
			return strings.TrimSpace(after)
		}
	}
	return ""
}

func matchACPCompanionPrompt(
	props []acpFormProperty,
	companionIdx int,
	target string,
	formMessage string,
	choiceIndex map[string]int,
	customFor map[string]string,
) string {
	matches := func(prop acpFormProperty) bool {
		if _, isChoice := choiceIndex[prop.Key]; !isChoice {
			return false
		}
		if _, taken := customFor[prop.Key]; taken {
			return false
		}
		for _, candidate := range []string{
			strings.TrimSpace(prop.Spec.Description),
			strings.TrimSpace(prop.Spec.Title),
			strings.TrimSpace(questionPrompt(prop.Spec.Title, prop.Spec.Description)),
			strings.TrimSpace(firstNonEmpty(prop.Spec.Description, prop.Spec.Title, formMessage, prop.Key)),
		} {
			if candidate != "" && candidate == target {
				return true
			}
		}
		return false
	}

	// Prefer the closest preceding unmatched choice question when prompts collide.
	for i := companionIdx - 1; i >= 0; i-- {
		if matches(props[i]) {
			return props[i].Key
		}
	}
	for i := companionIdx + 1; i < len(props); i++ {
		if matches(props[i]) {
			return props[i].Key
		}
	}
	return ""
}

func parseACPForm(raw json.RawMessage) ([]QuestionItem, func([]QuestionAnswer) (any, bool)) {
	return parseACPFormForMethod(raw, "action")
}

func parseACPFormForMethod(raw json.RawMessage, actionKey string) ([]QuestionItem, func([]QuestionAnswer) (any, bool)) {
	var form acpForm
	if json.Unmarshal(raw, &form) != nil || (form.Mode != "" && form.Mode != "form") || form.Schema.Type != "object" {
		return nil, nil
	}
	required := make(map[string]bool, len(form.Schema.Required))
	for _, key := range form.Schema.Required {
		required[key] = true
	}
	custom, skip := resolveACPFormCompanions(form.Schema.Properties, form.Message, required)
	properties := make(map[string]acpFormField, len(form.Schema.Properties))
	for _, prop := range form.Schema.Properties {
		properties[prop.Key] = prop.Spec
	}

	// Kimi joins the q0, q1, ... question texts with newlines in message.
	prompts := strings.Split(form.Message, "\n")
	for index, prop := range form.Schema.Properties {
		if prop.Key != "q"+strconv.Itoa(index) || len(prompts) != len(form.Schema.Properties) {
			prompts = nil
			break
		}
	}
	var questions []QuestionItem
	var fields []acpQuestionField
	for _, prop := range form.Schema.Properties {
		key := prop.Key
		if _, skipped := skip[key]; skipped {
			continue
		}
		spec := prop.Spec
		options := acpFormChoices(spec)
		multi := spec.Type == "array" && spec.Items != nil && (spec.Items.Type == "" || spec.Items.Type == "string")
		field := acpQuestionField{key: key, custom: custom[key], multi: multi, minItems: spec.MinItems, maxItems: spec.MaxItems}
		prompt := questionPrompt(spec.Title, spec.Description)
		if len(prompts) > 1 {
			prompt = questionPrompt(prompts[len(questions)], spec.Title, spec.Description)
		} else if len(questions) == 0 || prompt == "" {
			prompt = questionPrompt(form.ServerName, form.Message, spec.Title, spec.Description)
		}
		question := QuestionItem{
			Prompt:      firstNonEmpty(prompt, key),
			Required:    required[key],
			MultiSelect: multi,
			HasOther:    len(options) > 0 && field.custom == "",
		}
		switch spec.Type {
		case "boolean":
			question.Options = yesNoOptions()
			question.HasOther = true
		case "integer", "number":
			question.Number = &QuestionNumber{Integer: spec.Type == "integer", Minimum: spec.Minimum, Maximum: spec.Maximum}
		case "string":
		case "array":
			if !multi || len(options) == 0 {
				return nil, nil
			}
		default:
			return nil, nil
		}
		if spec.Type != "string" && !multi && len(options) > 0 {
			return nil, nil
		}
		for i, choice := range options {
			option := buildQuestionOption(i+1, firstNonEmpty(choice.Title, choice.Value))
			option.Description = choice.Description
			question.Options = append(question.Options, option)
			field.values = append(field.values, choice.Value)
		}
		questions = append(questions, question)
		fields = append(fields, field)
	}
	return questions, func(answers []QuestionAnswer) (any, bool) {
		if answers == nil {
			return map[string]any{actionKey: "decline"}, true
		}
		if len(answers) != len(fields) {
			return nil, false
		}
		content := map[string]any{}
		for i, field := range fields {
			answer := answers[i]
			other := strings.TrimSpace(answer.Other)
			if len(answer.Selected) == 0 && other == "" {
				if questions[i].Required {
					return nil, false
				}
				continue
			}
			if !field.multi && (len(answer.Selected) > 1 || (len(answer.Selected) == 1 && other != "")) {
				return nil, false
			}
			if questions[i].Number != nil {
				value, ok := questions[i].Number.Parse(other)
				if !ok || len(answer.Selected) != 0 {
					return nil, false
				}
				content[field.key] = value
				continue
			}
			if properties[field.key].Type == "boolean" {
				if len(answer.Selected) != 1 || answer.Selected[0] < 0 || answer.Selected[0] > 1 {
					return nil, false
				}
				content[field.key] = answer.Selected[0] == 0
				continue
			}
			if other != "" {
				switch {
				case field.custom != "":
					content[field.custom] = other
				case len(field.values) == 0:
					content[field.key] = other
				default:
					return nil, false
				}
			}
			var selected []string
			for j, index := range answer.Selected {
				if index < 0 || index >= len(field.values) || slices.Contains(answer.Selected[:j], index) {
					return nil, false
				}
				selected = append(selected, field.values[index])
			}
			if field.multi {
				count := len(selected)
				if other != "" {
					count++
				}
				if count < field.minItems || (field.maxItems != nil && count > *field.maxItems) {
					return nil, false
				}
				if len(selected) > 0 {
					content[field.key] = selected
				}
			} else if len(selected) > 0 {
				content[field.key] = selected[0]
			}
		}
		return map[string]any{actionKey: "accept", "content": content}, true
	}
}

func acpFormChoices(field acpFormField) []acpChoice {
	if field.Type == "array" && field.Items != nil {
		field = *field.Items
	}
	if len(field.OneOf) > 0 {
		return field.OneOf
	}
	if len(field.AnyOf) > 0 {
		return field.AnyOf
	}
	choices := make([]acpChoice, len(field.Enum))
	for i, value := range field.Enum {
		title := ""
		if len(field.EnumNames) == len(field.Enum) {
			title = field.EnumNames[i]
		}
		choices[i] = acpChoice{Value: value, Title: title}
	}
	return choices
}

// These clients tunnel questions through request_permission. Several choices
// share allow_once, so the normal approval decision would lose their option IDs.
func (q *acpQuestions) permission(provider Provider, id json.RawMessage, p acpPermissionParams) bool {
	prompt := p.ToolCall.Title
	var prefix string
	switch {
	case provider == ProviderCursor && p.ToolCall.Kind == "other":
		// Cursor marks its fallback question with a dedicated skip option.
		if !slices.ContainsFunc(p.Options, func(o acpPermissionOption) bool {
			return o.Kind == "reject_once" && o.OptionID == "__ask_question_skip__"
		}) {
			return false
		}
		prompt = firstNonEmpty(extractACPToolOutput(p.ToolCall.Content, nil), prompt)
	case provider == ProviderHermes && strings.HasPrefix(p.ToolCall.ToolCallID, "clarify-"):
		prefix = "choice-"
	case provider == ProviderKimi && p.ToolCall.Title == "AskUserQuestion":
		prefix = "q0_opt_"
		prompt = firstNonEmpty(extractACPToolOutput(p.ToolCall.Content, nil), prompt)
	case provider == ProviderAntigravity && strings.HasPrefix(p.ToolCall.ToolCallID, "interaction_"):
		prompt = firstNonEmpty(prompt, extractACPToolOutput(p.ToolCall.Content, nil))
	default:
		return false
	}
	question := QuestionItem{Prompt: prompt, Required: true, HasOther: true}
	var ids []string
	for _, opt := range p.Options {
		if (prefix != "" || provider == ProviderCursor) && opt.Kind == "reject_once" {
			continue
		}
		if opt.Name == "" || opt.OptionID == "" || !strings.HasPrefix(opt.OptionID, prefix) ||
			(opt.Kind != "allow_once" && !(provider == ProviderAntigravity && opt.Kind == "reject_once")) {
			return false
		}
		question.Options = append(question.Options, buildQuestionOption(len(ids)+1, opt.Name))
		ids = append(ids, opt.OptionID)
	}
	if len(ids) == 0 {
		return false
	}
	q.ask(id, p.ToolCall.ToolCallID, []QuestionItem{question}, func(answers []QuestionAnswer) (any, bool) {
		if answers == nil {
			return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, true
		}
		if len(answers) != 1 || len(answers[0].Selected) != 1 || answers[0].Other != "" {
			return nil, false
		}
		index := answers[0].Selected[0]
		if index < 0 || index >= len(ids) {
			return nil, false
		}
		return map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": ids[index]}}, true
	})
	return true
}

func newACPQuestion(ctx context.Context, id json.RawMessage, prepare func([]QuestionAnswer) (any, bool), write func(any) error) *questionRequest {
	return newQuestionRequest(ctx, prepare, func(response any) {
		_ = write(map[string]any{"jsonrpc": "2.0", "id": id, "result": response})
	})
}

// Each worker dispatches reverse requests and their cancellation on its stdout reader.
type acpQuestions struct {
	ctx     context.Context
	emit    func(Event)
	write   func(any) error
	pending map[string]*questionRequest
}

func acpClientCapabilities() map[string]any {
	return map[string]any{"elicitation": map[string]any{"form": map[string]any{}}}
}

func (q *acpQuestions) ask(id json.RawMessage, toolID string, items []QuestionItem, prepare func([]QuestionAnswer) (any, bool)) {
	if q.ctx.Err() != nil {
		return
	}
	if q.pending == nil {
		q.pending = make(map[string]*questionRequest)
	}
	for key, old := range q.pending {
		if !old.Pending() {
			delete(q.pending, key)
		}
	}
	request := newACPQuestion(q.ctx, id, prepare, q.write)
	q.pending[string(id)] = request
	q.emit(Event{Kind: EventQuestions, ToolID: toolID, Questions: items, QuestionRequest: request})
}

func (q *acpQuestions) handle(provider Provider, msg acpMessage) bool {
	if msg.Method == "$/cancel_request" {
		q.cancel(msg.Params)
		return true
	}
	var meta struct {
		ToolID string `json:"toolCallId"`
	}
	_ = json.Unmarshal(msg.Params, &meta)
	if provider == ProviderCursor && strings.HasPrefix(msg.Method, "cursor/") {
		return q.handleCursorRequest(msg, meta.ToolID)
	}
	if provider == ProviderGrok && (msg.Method == "_x.ai/ask_user_question" || msg.Method == "x.ai/ask_user_question") {
		items, prepare := parseGrokQuestions(msg.Params)
		if len(items) == 0 {
			_ = q.write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32602, "message": "Invalid Grok question request"}})
		} else {
			q.ask(msg.ID, meta.ToolID, items, prepare)
		}
		return true
	}
	key := "action"
	if provider == ProviderGrok && (msg.Method == "_x.ai/mcp/elicit" || msg.Method == "x.ai/mcp/elicit") {
		key = "outcome"
	} else if msg.Method != "elicitation/create" {
		return false
	}
	items, prepare := parseACPFormForMethod(msg.Params, key)
	if len(items) > 0 {
		q.ask(msg.ID, meta.ToolID, items, prepare)
	} else {
		_ = q.write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]string{key: "decline"}})
	}
	return true
}

func (q *acpQuestions) cancel(raw json.RawMessage) {
	var params struct {
		RequestID json.RawMessage `json:"requestId"`
	}
	if json.Unmarshal(raw, &params) != nil {
		return
	}
	id := string(params.RequestID)
	if request := q.pending[id]; request != nil {
		request.cancel()
		delete(q.pending, id)
		q.emit(Event{Kind: EventQuestions})
	}
}
