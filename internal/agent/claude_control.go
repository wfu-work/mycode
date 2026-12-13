package agent

import "strings"

func claudeQuestionAnswers(questions []QuestionItem, answers []QuestionAnswer) (map[string]string, bool) {
	if len(answers) != len(questions) {
		return nil, false
	}
	values := make(map[string]string, len(questions))
	for i, question := range questions {
		var selected []string
		for _, index := range answers[i].Selected {
			if index < 0 || index >= len(question.Options) {
				return nil, false
			}
			// Claude matches its original option labels, including recommendation tags.
			option := question.Options[index]
			selected = append(selected, firstNonEmpty(option.Value, option.Label))
		}
		if answers[i].Other != "" {
			selected = append(selected, answers[i].Other)
		}
		if len(selected) == 0 || (!question.MultiSelect && len(selected) > 1) {
			return nil, false
		}
		values[question.Prompt] = strings.Join(selected, ", ")
	}
	return values, true
}
