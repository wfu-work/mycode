package agent

import (
	"encoding/json"
	"strings"
)

func parseGrokQuestions(raw json.RawMessage) ([]QuestionItem, func([]QuestionAnswer) (any, bool)) {
	var params struct {
		Questions []struct {
			Question    string `json:"question"`
			MultiSelect bool   `json:"multiSelect"`
			Options     []struct {
				Label       string `json:"label"`
				Description string `json:"description"`
			} `json:"options"`
		} `json:"questions"`
	}
	if json.Unmarshal(raw, &params) != nil {
		return nil, nil
	}
	var items []QuestionItem
	seen := map[string]bool{}
	for _, question := range params.Questions {
		// Grok keys answers by the original question and expects verbatim labels.
		if strings.TrimSpace(question.Question) == "" || seen[question.Question] || question.Options == nil {
			return nil, nil
		}
		seen[question.Question] = true
		item := QuestionItem{Prompt: question.Question, MultiSelect: question.MultiSelect}
		for i, opt := range question.Options {
			if strings.TrimSpace(opt.Label) == "" {
				return nil, nil
			}
			option := buildQuestionOption(i+1, opt.Label)
			option.Value = opt.Label
			option.Description = opt.Description
			item.Options = append(item.Options, option)
		}
		items = append(items, item)
	}
	return items, func(answers []QuestionAnswer) (any, bool) {
		if answers == nil {
			return map[string]string{"outcome": "cancelled"}, true
		}
		if len(answers) != len(items) {
			return nil, false
		}
		values := map[string]any{}
		notes := map[string]map[string]string{}
		for i, answer := range answers {
			item := items[i]
			if !item.MultiSelect && len(answer.Selected) > 1 {
				return nil, false
			}
			var labels []string
			for _, index := range answer.Selected {
				if index < 0 || index >= len(item.Options) {
					return nil, false
				}
				labels = append(labels, item.Options[index].Value)
			}
			if text := strings.TrimSpace(answer.Other); text != "" {
				notes[item.Prompt] = map[string]string{"notes": text}
				if len(labels) == 0 {
					labels = []string{"Other"}
				}
			}
			if len(labels) == 0 {
				continue
			}
			if item.MultiSelect {
				values[item.Prompt] = labels
			} else {
				values[item.Prompt] = labels[0]
			}
		}
		result := map[string]any{"outcome": "accepted", "answers": values}
		if len(notes) > 0 {
			result["annotations"] = notes
		}
		return result, true
	}
}
