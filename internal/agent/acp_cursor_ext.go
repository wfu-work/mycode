package agent

import (
	"encoding/json"
	"strings"
)

// Cursor's session-free catalog returns base model IDs. Sessions must opt in
// to the same representation or the CLI expects flattened variant IDs.
func cursorModelCapabilities() map[string]bool {
	return map[string]bool{"parameterizedModelPicker": true}
}

func cursorModels(rpc modelProbeRPC) ([]ModelChoice, error) {
	raw, err := rpc.call("cursor/list_available_models", map[string]any{})
	if err != nil {
		return nil, err
	}
	var catalog struct {
		Models []struct {
			Value         string
			Name          string
			ConfigOptions []acpConfigOptionEntry
		}
	}
	if err := json.Unmarshal(raw, &catalog); err != nil {
		return nil, err
	}
	var models []ModelChoice
	for _, item := range catalog.Models {
		id := strings.TrimSpace(item.Value)
		if id == "" {
			continue
		}
		label := firstNonEmpty(item.Name, id)
		model := ModelChoice{ID: id, Label: label, IconKind: inferIconKindWithFallback(id, label, string(ProviderCursor))}
		option := cursorEffortOption(item.ConfigOptions)
		for _, choice := range option.allOptions() {
			if choice.Value != "" {
				model.Efforts = append(model.Efforts, EffortOption{Level: choice.Value, Label: firstNonEmpty(choice.Name, choice.Label, EffortDisplayLabel(choice.Value))})
			}
		}
		model.DefaultEffort = option.value()
		models = append(models, model)
	}
	return models, nil
}

func cursorEffortOption(options []acpConfigOptionEntry) acpConfigOptionEntry {
	// A model can advertise both a boolean thinking toggle and a select effort option
	// under thought_level; skip boolean/optionless toggles so string efforts never fail -32602.
	var fallback acpConfigOptionEntry
	for _, opt := range options {
		if opt.Category != "thought_level" {
			continue
		}
		if strings.EqualFold(opt.Type, "boolean") || len(opt.allOptions()) == 0 {
			continue
		}
		if opt.ID == "effort" || opt.ID == "reasoning_effort" {
			return opt
		}
		if fallback.ID == "" {
			fallback = opt
		}
	}
	return fallback
}

func (q *acpQuestions) handleCursorRequest(msg acpMessage, toolID string) bool {
	var result any
	switch msg.Method {
	case "cursor/ask_question":
		items, prepare := cursorQuestions(msg.Params)
		if len(items) > 0 {
			q.ask(msg.ID, toolID, items, prepare)
			return true
		}
		result = cursorOutcome("cancelled")
	case "cursor/create_plan":
		var p struct{ Plan, Overview string }
		_ = json.Unmarshal(msg.Params, &p)
		if text := firstNonEmpty(strings.TrimSpace(p.Plan), strings.TrimSpace(p.Overview)); text != "" {
			// Acknowledge receipt of the plan artifact only. Tool requests still
			// require their own session/request_permission decisions.
			q.emit(Event{Kind: EventText, Text: text})
			result = cursorOutcome("accepted")
		} else {
			result = cursorOutcome("cancelled")
		}
	case "cursor/update_todos", "cursor/task", "cursor/generate_image":
		result = map[string]any{}
	default:
		return false
	}
	_ = q.write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result})
	return true
}

func cursorOutcome(status string) any {
	return map[string]any{"outcome": map[string]string{"outcome": status}}
}

func cursorQuestions(raw json.RawMessage) ([]QuestionItem, func([]QuestionAnswer) (any, bool)) {
	var params struct {
		Questions []struct {
			ID, Prompt    string
			AllowMultiple bool
			Options       []struct{ ID, Label string }
		}
	}
	if json.Unmarshal(raw, &params) != nil {
		return nil, nil
	}
	var items []QuestionItem
	for _, field := range params.Questions {
		if field.ID == "" || field.Prompt == "" || len(field.Options) == 0 {
			return nil, nil
		}
		item := QuestionItem{Prompt: field.Prompt, Required: true, MultiSelect: field.AllowMultiple, HasOther: true}
		for i, choice := range field.Options {
			if choice.ID == "" || choice.Label == "" {
				return nil, nil
			}
			item.Options = append(item.Options, buildQuestionOption(i+1, choice.Label))
		}
		items = append(items, item)
	}
	return items, func(answers []QuestionAnswer) (any, bool) {
		if answers == nil {
			return cursorOutcome("cancelled"), true
		}
		if len(answers) != len(items) {
			return nil, false
		}
		var selections []map[string]any
		for i, answer := range answers {
			field := params.Questions[i]
			if answer.Other != "" || len(answer.Selected) == 0 || (!field.AllowMultiple && len(answer.Selected) > 1) {
				return nil, false
			}
			var ids []string
			for _, index := range answer.Selected {
				if index < 0 || index >= len(field.Options) {
					return nil, false
				}
				ids = append(ids, field.Options[index].ID)
			}
			selections = append(selections, map[string]any{"questionId": field.ID, "selectedOptionIds": ids})
		}
		return map[string]any{"outcome": map[string]any{"outcome": "answered", "answers": selections}}, true
	}
}
