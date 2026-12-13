package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"unicode/utf8"
)

// QuestionOption represents one selectable choice inside an agent questionnaire.
type QuestionOption struct {
	Number      int    `json:"number"`
	Label       string `json:"label"`
	LabelKey    string `json:"label_key,omitempty"`
	Description string `json:"description"`
	Recommended bool   `json:"recommended"`
	Value       string `json:"-"` // Original label when the protocol expects it verbatim.
}

// QuestionItem represents a single clarifying question with selectable choices.
type QuestionItem struct {
	Prompt      string             `json:"prompt"`
	MultiSelect bool               `json:"multi_select"`
	Options     []QuestionOption   `json:"options"`
	HasOther    bool               `json:"has_other"` // Suppresses the card's additional free-text option.
	Required    bool               `json:"required"`
	IsSecret    bool               `json:"is_secret,omitempty"`
	Number      *QuestionNumber    `json:"number,omitempty"`
	TextInput   *QuestionTextInput `json:"text_input,omitempty"`
}

type QuestionTextInput struct {
	Placeholder string `json:"placeholder,omitempty"`
	Prefill     string `json:"prefill,omitempty"`
	Multiline   bool   `json:"multiline,omitempty"`
}

type QuestionNumber struct {
	Integer bool     `json:"integer,omitempty"`
	Minimum *float64 `json:"minimum,omitempty"`
	Maximum *float64 `json:"maximum,omitempty"`
}

func (n QuestionNumber) Parse(text string) (any, bool) {
	text = strings.TrimSpace(text)
	if !json.Valid([]byte(text)) {
		return nil, false
	}
	value, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) ||
		(n.Minimum != nil && value < *n.Minimum) || (n.Maximum != nil && value > *n.Maximum) {
		return nil, false
	}
	if n.Integer {
		i, err := strconv.ParseInt(text, 10, 64)
		return i, err == nil
	}
	return value, true
}

func yesNoOptions() []QuestionOption {
	return []QuestionOption{
		{Number: 1, Label: "Yes", LabelKey: "chat.questionYes"},
		{Number: 2, Label: "No", LabelKey: "chat.questionNo"},
	}
}

func questionPrompt(parts ...string) string {
	var lines []string
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" && !slices.Contains(lines, part) {
			lines = append(lines, part)
		}
	}
	return strings.Join(lines, "\n")
}

type QuestionAnswer struct {
	Selected []int  `json:"selected"` // Zero-based positions in QuestionItem.Options.
	Other    string `json:"other"`
}

// QuestionResponder belongs to the agent turn that emitted it. A nil answer
// declines the request without granting any tool permission.
type QuestionResponder interface {
	Pending() bool
	Reply([]QuestionAnswer) bool
}

type questionRequest struct {
	ctx     context.Context
	cancel  context.CancelFunc
	closed  atomic.Bool
	prepare func([]QuestionAnswer) (any, bool)
	out     chan any
}

func newQuestionRequest(ctx context.Context, prepare func([]QuestionAnswer) (any, bool), send func(any)) *questionRequest {
	ctx, cancel := context.WithCancel(ctx)
	q := &questionRequest{ctx: ctx, cancel: cancel, prepare: prepare, out: make(chan any, 1)}
	go func() {
		defer cancel()
		select {
		case response := <-q.out:
			send(response)
		case <-ctx.Done():
		}
	}()
	return q
}

func (q *questionRequest) Pending() bool {
	return q != nil && !q.closed.Load() && q.ctx.Err() == nil
}

func (q *questionRequest) Reply(answers []QuestionAnswer) bool {
	if !q.Pending() {
		return false
	}
	response, ok := q.prepare(answers)
	return ok && q.offer(response)
}

func (q *questionRequest) offer(response any) bool {
	if !q.Pending() || !q.closed.CompareAndSwap(false, true) {
		return false
	}
	q.out <- response
	return true
}

// QuestionPrompt holds a structured questionnaire extracted from an assistant
// message alongside any surrounding prose that should remain Markdown.
type QuestionPrompt struct {
	BeforeText string
	AfterText  string
	Questions  []QuestionItem
	EndOffset  int // Byte offset after the final option in the original text.
}

type optionRun struct {
	startLine int
	endLine   int // exclusive
	options   []QuestionOption
}

// ExtractQuestionPrompt detects structured multiple-choice question lists
// outside fenced code blocks (such as Antigravity ACP's `- [1] ...` fallback
// for `ask_question`) and separates them from surrounding prose.
func ExtractQuestionPrompt(text string) (*QuestionPrompt, bool) {
	if !strings.Contains(text, "[1]") {
		return nil, false
	}

	rawLines := strings.Split(text, "\n")
	lines := make([]string, len(rawLines))
	for i, l := range rawLines {
		lines[i] = strings.TrimRight(l, "\r")
	}

	runs := findOptionRuns(lines)
	if len(runs) == 0 {
		return nil, false
	}

	// Keep the contiguous trailing group of question runs so unrelated earlier
	// sections cannot accidentally merge across code blocks or long prose.
	groupStart := len(runs) - 1
	for groupStart > 0 {
		prev := runs[groupStart-1]
		curr := runs[groupStart]
		if !isContiguousQuestionGap(lines, prev.endLine, curr.startLine) {
			break
		}
		groupStart--
	}
	runs = runs[groupStart:]

	questions := make([]QuestionItem, 0, len(runs))
	firstQuestionLine := runs[0].startLine
	var gluedPreamble string

	for idx, run := range runs {
		searchFloor := 0
		if idx > 0 {
			searchFloor = runs[idx-1].endLine
		}
		promptStart, promptEnd := findQuestionPromptSpan(lines, searchFloor, run.startLine, idx == 0)
		var promptText string
		if promptStart < promptEnd {
			promptText = strings.TrimSpace(strings.Join(lines[promptStart:promptEnd], "\n"))
			if idx == 0 {
				if pre, q := splitGluedQuestionPreamble(promptText); pre != "" && q != "" {
					gluedPreamble = pre
					promptText = q
				}
				firstQuestionLine = promptStart
			}
		} else if idx == 0 {
			firstQuestionLine = run.startLine
		}

		cleanPrompt := cleanQuestionPromptTitle(promptText)
		hasOther := false
		for _, opt := range run.options {
			if isExplicitOtherOption(opt.Label) {
				hasOther = true
				break
			}
		}
		questions = append(questions, QuestionItem{
			Prompt:      cleanPrompt,
			MultiSelect: hasMultiSelectHint(cleanPrompt),
			Options:     run.options,
			HasOther:    hasOther,
		})
	}

	if len(questions) == 0 {
		return nil, false
	}

	var beforeParts []string
	if before := strings.TrimRight(strings.Join(lines[:firstQuestionLine], "\n"), " \t\n"); before != "" {
		beforeParts = append(beforeParts, before)
	}
	if gluedPreamble != "" {
		beforeParts = append(beforeParts, gluedPreamble)
	}
	beforeText := strings.Join(beforeParts, "\n\n")
	end := runs[len(runs)-1].endLine
	afterText := strings.TrimLeft(strings.Join(lines[end:], "\n"), " \t\n")

	return &QuestionPrompt{
		BeforeText: beforeText,
		AfterText:  afterText,
		Questions:  questions,
		EndOffset:  questionEndOffset(text, end),
	}, true
}

func questionEndOffset(text string, endLine int) int {
	// Parsing normalizes line endings. Count bytes in the original text
	// and stop before the final option's line break and any following prose.
	remaining := text
	for range endLine - 1 {
		_, remaining, _ = strings.Cut(remaining, "\n")
	}
	last, _, _ := strings.Cut(remaining, "\n")
	return len(text) - len(remaining) + len(strings.TrimRight(last, "\r"))
}

func findOptionRuns(lines []string) []optionRun {
	var (
		runs      []optionRun
		fenceChar byte
		fenceLen  int
	)

	i := 0
	for i < len(lines) {
		line := lines[i]
		prevFence := fenceLen
		updateFenceState(line, &fenceChar, &fenceLen)
		if prevFence > 0 || fenceLen > 0 {
			i++
			continue
		}

		num, optText, ok := parseBracketOptionLine(line)
		if !ok || num != 1 {
			i++
			continue
		}

		start := i
		opts := []QuestionOption{buildQuestionOption(1, optText)}
		expected := 2
		i++

		for i < len(lines) {
			cur := lines[i]
			// Stop before entering a code fence.
			fc, fl := fenceChar, fenceLen
			updateFenceState(cur, &fc, &fl)
			if fl > 0 {
				break
			}

			// Allow a single blank line inside a loose option list only when the
			// immediately following line continues the sequential [N] numbering.
			if strings.TrimSpace(cur) == "" {
				if i+1 < len(lines) {
					if nextNum, nextText, nextOK := parseBracketOptionLine(lines[i+1]); nextOK && nextNum == expected {
						opts = append(opts, buildQuestionOption(nextNum, nextText))
						expected++
						i += 2
						continue
					}
				}
				break
			}

			if nextNum, nextText, nextOK := parseBracketOptionLine(cur); nextOK {
				if nextNum != expected {
					break
				}
				opts = append(opts, buildQuestionOption(nextNum, nextText))
				expected++
				i++
				continue
			}

			// Support indented Markdown list continuation lines.
			if isOptionContinuationLine(cur) {
				last := &opts[len(opts)-1]
				last.Label = strings.TrimSpace(last.Label + " " + strings.TrimSpace(cur))
				i++
				continue
			}
			break
		}

		if len(opts) >= 2 {
			runs = append(runs, optionRun{
				startLine: start,
				endLine:   i,
				options:   opts,
			})
		}
	}
	return runs
}

// parseBracketOptionLine parses list items of the form:
//
//   - [1] Option text
//   - [2] (Recommended) Option text
//     [3] Option text
//
// It requires horizontal whitespace immediately after `]` so Markdown links
// (`[1](url)`) and reference link definitions (`[1]: url`) are never matched.
func parseBracketOptionLine(line string) (int, string, bool) {
	indent := 0
	for indent < len(line) && indent < 4 && line[indent] == ' ' {
		indent++
	}
	if indent >= 4 || indent >= len(line) {
		return 0, "", false
	}
	rest := line[indent:]

	if len(rest) >= 2 && (rest[0] == '-' || rest[0] == '*' || rest[0] == '+') && (rest[1] == ' ' || rest[1] == '\t') {
		rest = strings.TrimLeft(rest[1:], " \t")
	}
	if !strings.HasPrefix(rest, "[") {
		return 0, "", false
	}
	closeIdx := strings.IndexByte(rest, ']')
	if closeIdx <= 1 || closeIdx > 4 {
		return 0, "", false
	}
	numStr := rest[1:closeIdx]
	for j := 0; j < len(numStr); j++ {
		if numStr[j] < '0' || numStr[j] > '9' {
			return 0, "", false
		}
	}
	num, err := strconv.Atoi(numStr)
	if err != nil || num <= 0 {
		return 0, "", false
	}
	after := rest[closeIdx+1:]
	if len(after) == 0 || (after[0] != ' ' && after[0] != '\t') {
		return 0, "", false
	}
	body := strings.TrimSpace(after)
	if body == "" {
		return 0, "", false
	}
	return num, body, true
}

func isOptionContinuationLine(line string) bool {
	if !strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "\t") {
		return false
	}
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return false
	}
	if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") || strings.HasPrefix(trimmed, "+ ") {
		return false
	}
	return true
}

func isContiguousQuestionGap(lines []string, from, to int) bool {
	if to <= from {
		return false
	}
	nonBlank := 0
	var fc byte
	var fl int
	for i := from; i < to; i++ {
		updateFenceState(lines[i], &fc, &fl)
		if fl > 0 {
			return false
		}
		if strings.TrimSpace(lines[i]) != "" {
			nonBlank++
		}
	}
	return nonBlank <= 6
}

func findQuestionPromptSpan(lines []string, floor, optionStart int, isFirst bool) (int, int) {
	end := optionStart
	for end > floor && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	if end <= floor {
		return optionStart, optionStart
	}

	// Don't consume a code fence closing line as a question title.
	if trimmed := strings.TrimSpace(lines[end-1]); strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
		return optionStart, optionStart
	}

	start := end - 1
	for start > floor && strings.TrimSpace(lines[start-1]) != "" {
		if trimmed := strings.TrimSpace(lines[start-1]); strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			break
		}
		start--
	}

	// When the first question's paragraph contains multiple lines and the last
	// line itself reads like a complete question, keep earlier lines in prose.
	if isFirst && end-start > 1 && looksLikeStandaloneQuestion(lines[end-1]) {
		start = end - 1
	}
	return start, end
}

func looksLikeStandaloneQuestion(line string) bool {
	s := strings.TrimSpace(line)
	return strings.HasSuffix(s, "?") || strings.HasSuffix(s, "？") ||
		strings.HasSuffix(s, ")") || strings.HasSuffix(s, "）")
}

// splitGluedQuestionPreamble handles ACP text streams where the agent's intro
// prose ends with a colon or period and the first `ask_question` prompt is
// concatenated onto the same line without a newline (e.g.
// "请先确认以下 3 个问题：需要新增哪些语言？").
func splitGluedQuestionPreamble(paragraph string) (preamble, question string) {
	if strings.Contains(paragraph, "\n") {
		return "", ""
	}
	qIdx := strings.IndexAny(paragraph, "?？")
	if qIdx < 0 {
		return "", ""
	}
	searchZone := paragraph[:qIdx]

	// Find the last sentence-ending delimiter before the question mark.
	bestSplit := -1
	for _, delim := range []string{"：", ": ", "。", ". "} {
		if idx := strings.LastIndex(searchZone, delim); idx >= 0 {
			splitAt := idx + len(delim)
			if splitAt > bestSplit {
				bestSplit = splitAt
			}
		}
	}
	if bestSplit <= 0 {
		return "", ""
	}

	pre := strings.TrimSpace(paragraph[:bestSplit])
	rest := strings.TrimSpace(paragraph[bestSplit:])
	if pre == "" || rest == "" {
		return "", ""
	}
	// Avoid splitting short label prefixes like "Q1: Which framework?" or "配置：选哪个？".
	if utf8.RuneCountInString(pre) < 12 && !strings.ContainsAny(pre, "，,。.") {
		return "", ""
	}
	return pre, rest
}

func cleanQuestionPromptTitle(raw string) string {
	s := strings.TrimSpace(raw)
	for strings.HasPrefix(s, "#") {
		trimmed := strings.TrimLeft(s, "#")
		if len(trimmed) < len(s) && strings.HasPrefix(trimmed, " ") {
			s = strings.TrimSpace(trimmed)
			continue
		}
		break
	}
	if strings.HasPrefix(s, "**") && strings.HasSuffix(s, "**") && len(s) > 4 && !strings.Contains(s[2:len(s)-2], "**") {
		s = strings.TrimSpace(s[2 : len(s)-2])
	}
	return s
}

func buildQuestionOption(num int, raw string) QuestionOption {
	label, rec := stripRecommendedTag(raw)
	return QuestionOption{
		Number:      num,
		Label:       label,
		Recommended: rec,
	}
}

func stripRecommendedTag(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	prefixes := []string{
		"(Recommended)", "（Recommended）", "[Recommended]",
		"(recommended)", "（recommended）",
		"(推荐)", "（推荐）", "[推荐]",
	}
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			rest := strings.TrimSpace(strings.TrimPrefix(s, p))
			rest = strings.TrimLeft(rest, ":-–— ")
			return strings.TrimSpace(rest), true
		}
	}
	for _, p := range prefixes {
		if strings.HasSuffix(s, p) {
			rest := strings.TrimSpace(strings.TrimSuffix(s, p))
			rest = strings.TrimRight(rest, " -–—")
			return strings.TrimSpace(rest), true
		}
	}
	return s, false
}

func hasMultiSelectHint(prompt string) bool {
	low := strings.ToLower(prompt)
	for _, tok := range []string{
		"select all that apply",
		"multi-select",
		"multiselect",
		"choose all that apply",
		"多选",
		"可多选",
		"选择所有适用",
	} {
		if strings.Contains(low, tok) {
			return true
		}
	}
	return false
}

func isExplicitOtherOption(label string) bool {
	low := strings.ToLower(strings.TrimSpace(label))
	return low == "other" || low == "other..." || low == "other…" ||
		low == "其他" || low == "其他..." || low == "其他…" ||
		strings.HasPrefix(low, "other (") || strings.HasPrefix(low, "其他（") || strings.HasPrefix(low, "其他(")
}

// ParseStructuredQuestions decodes structured question tool payloads emitted by
// Antigravity (`ask_question`), Claude Code (`AskUserQuestion`), or ZCode
// (`interaction/requestUserInput`).
func ParseStructuredQuestions(rawInput json.RawMessage) []QuestionItem {
	if len(rawInput) == 0 {
		return nil
	}
	var payload struct {
		Prompt    string `json:"prompt"`
		Questions []struct {
			Question      string            `json:"question"`
			Header        string            `json:"header"`
			Title         string            `json:"title"`
			Prompt        string            `json:"prompt"`
			IsMultiSelect bool              `json:"is_multi_select"`
			MultiSelect   bool              `json:"multiSelect"`
			Options       []json.RawMessage `json:"options"`
		} `json:"questions"`
	}
	if json.Unmarshal(rawInput, &payload) != nil || len(payload.Questions) == 0 {
		return nil
	}

	out := make([]QuestionItem, 0, len(payload.Questions))
	for _, q := range payload.Questions {
		prompt := strings.TrimSpace(firstNonEmpty(q.Question, q.Prompt, q.Title, q.Header, payload.Prompt))
		opts := make([]QuestionOption, 0, len(q.Options))
		hasOther := false
		for idx, rawOpt := range q.Options {
			var strOpt string
			if json.Unmarshal(rawOpt, &strOpt) == nil {
				opt := buildQuestionOption(idx+1, strOpt)
				opt.Value = strOpt
				if opt.Label != "" {
					if isExplicitOtherOption(opt.Label) {
						hasOther = true
					}
					opts = append(opts, opt)
				}
				continue
			}
			var objOpt struct {
				Label       string `json:"label"`
				Title       string `json:"title"`
				Value       string `json:"value"`
				Description string `json:"description"`
			}
			if json.Unmarshal(rawOpt, &objOpt) == nil {
				lbl := strings.TrimSpace(firstNonEmpty(objOpt.Label, objOpt.Title, objOpt.Value))
				if lbl != "" {
					opt := buildQuestionOption(idx+1, lbl)
					opt.Value = firstNonEmpty(objOpt.Label, objOpt.Title, objOpt.Value)
					opt.Description = strings.TrimSpace(objOpt.Description)
					if isExplicitOtherOption(opt.Label) {
						hasOther = true
					}
					opts = append(opts, opt)
				}
			}
		}
		if len(opts) == 0 {
			continue
		}
		out = append(out, QuestionItem{
			Prompt:      prompt,
			MultiSelect: q.IsMultiSelect || q.MultiSelect || hasMultiSelectHint(prompt),
			Options:     opts,
			HasOther:    hasOther,
		})
	}
	return out
}

func FormatQuestionReply(items []QuestionItem, answers []QuestionAnswer, otherLabel string) string {
	var blocks []string
	for i, item := range items {
		var chosen []string
		for _, index := range answers[i].Selected {
			option := item.Options[index]
			chosen = append(chosen, fmt.Sprintf("[%d] %s", option.Number, option.Label))
		}
		if other := strings.TrimSpace(answers[i].Other); other != "" {
			chosen = append(chosen, fmt.Sprintf("%s: %s", otherLabel, other))
		}
		if len(chosen) == 0 {
			continue
		}
		if len(items) > 1 {
			chosen = append([]string{fmt.Sprintf("%d. %s", i+1, item.Prompt)}, chosen...)
		}
		blocks = append(blocks, strings.Join(chosen, "\n"))
	}
	return strings.Join(blocks, "\n\n")
}

// PublicQuestions removes secret defaults from persisted question cards.
func PublicQuestions(items []QuestionItem) []QuestionItem {
	out := slices.Clone(items)
	for i, q := range out {
		if q.IsSecret && q.TextInput != nil {
			input := *q.TextInput
			input.Prefill = ""
			out[i].TextInput = &input
		}
	}
	return out
}

// PublicAnswers strips secret values before a decision enters a replay journal or saved chat.
func PublicAnswers(items []QuestionItem, answers []QuestionAnswer) []QuestionAnswer {
	if len(items) != len(answers) {
		return nil
	}
	clean := append([]QuestionAnswer(nil), answers...)
	for i, q := range items {
		if q.IsSecret {
			clean[i] = QuestionAnswer{}
		}
	}
	return clean
}

func FormatAsyncReply(items []QuestionItem, answers []QuestionAnswer) string {
	var blocks []string
	for i, answer := range answers {
		if i >= len(items) || items[i].IsSecret {
			continue
		}
		q := items[i]
		text := answer.Other
		if len(answer.Selected) > 0 && answer.Selected[0] >= 0 && answer.Selected[0] < len(q.Options) {
			text = q.Options[answer.Selected[0]].Label
		}
		if text != "" {
			blocks = append(blocks, "> "+strings.Join(strings.Fields(q.Prompt), " ")+"\n\n"+text)
		}
	}
	return strings.Join(blocks, "\n\n")
}
