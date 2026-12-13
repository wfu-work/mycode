package agent

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestExtractQuestionPromptAgyFallbackMultiQuestion(t *testing.T) {
	src := strings.Join([]string{
		"已检查仓库，目前仅包含 `zh-CN` 配置。",
		"",
		"为了避免过度改造或漏掉你真正需要的语种，请先确认以下 3 个问题：需要新增哪些语言？（如需自定义组合，可在“其他”里直接列出）",
		"",
		"- [1] (Recommended) 亚洲 + 欧美主流 6 语种：繁體中文 (zh-TW)、日本語 (ja)",
		"- [2] 东亚核心 3 语种：繁體中文 (zh-TW)、日本語 (ja)、한국어 (ko)",
		"- [3] 全球扩展 8 语种：zh-TW、ja、ko、es、fr、de、pt、ru",
		"",
		"希望本次多语言覆盖到什么范围？",
		"",
		"- [1] (Recommended) 完整全站 UI + 路由 + SEO",
		"- [2] 仅扩展架构 + 前台公开页面核心文案",
		"- [3] 全量覆盖（改动最大）",
		"",
		"URL 路径与语言切换策略是否沿用现有规范？",
		"",
		"- [1] (Recommended) 沿用现状：zh-CN 保持无前缀 (/)",
		"- [2] 保持 zh-CN 无前缀，同时开启 Accept-Language 自动识别",
	}, "\n")

	got, ok := ExtractQuestionPrompt(src)
	if !ok || got == nil {
		t.Fatalf("expected ExtractQuestionPrompt to match agy fallback questionnaire")
	}
	wantBefore := "已检查仓库，目前仅包含 `zh-CN` 配置。\n\n为了避免过度改造或漏掉你真正需要的语种，请先确认以下 3 个问题："
	if got.BeforeText != wantBefore {
		t.Fatalf("BeforeText = %q, want %q", got.BeforeText, wantBefore)
	}
	if got.AfterText != "" {
		t.Fatalf("AfterText = %q, want empty", got.AfterText)
	}
	if len(got.Questions) != 3 {
		t.Fatalf("len(Questions) = %d, want 3", len(got.Questions))
	}

	q0 := got.Questions[0]
	if q0.Prompt != "需要新增哪些语言？（如需自定义组合，可在“其他”里直接列出）" {
		t.Fatalf("q0.Prompt = %q", q0.Prompt)
	}
	if len(q0.Options) != 3 {
		t.Fatalf("len(q0.Options) = %d, want 3", len(q0.Options))
	}
	if !q0.Options[0].Recommended || q0.Options[0].Number != 1 {
		t.Fatalf("q0.Options[0] = %+v, want Recommended=true Number=1", q0.Options[0])
	}
	if strings.Contains(q0.Options[0].Label, "(Recommended)") {
		t.Fatalf("expected (Recommended) prefix stripped from option label, got %q", q0.Options[0].Label)
	}
	if q0.Options[1].Recommended || q0.Options[1].Number != 2 {
		t.Fatalf("q0.Options[1] = %+v", q0.Options[1])
	}
	if got.Questions[1].Prompt != "希望本次多语言覆盖到什么范围？" {
		t.Fatalf("q1.Prompt = %q", got.Questions[1].Prompt)
	}
	if got.Questions[2].Prompt != "URL 路径与语言切换策略是否沿用现有规范？" || len(got.Questions[2].Options) != 2 {
		t.Fatalf("q2 = %+v", got.Questions[2])
	}
}

func TestExtractQuestionPromptPreservesTrailingProseAndMultiSelect(t *testing.T) {
	src := strings.Join([]string{
		"### Which targets should we build? (select all that apply)",
		"",
		"* [1] macOS (Recommended)",
		"* [2] Linux",
		"* [3] Windows",
		"",
		"Reply with numbers or custom instructions.",
	}, "\n")

	got, ok := ExtractQuestionPrompt(src)
	if !ok || got == nil {
		t.Fatalf("expected match")
	}
	if len(got.Questions) != 1 {
		t.Fatalf("len(Questions) = %d, want 1", len(got.Questions))
	}
	q := got.Questions[0]
	if !q.MultiSelect {
		t.Fatalf("expected MultiSelect=true for '(select all that apply)'")
	}
	if q.Prompt != "Which targets should we build? (select all that apply)" {
		t.Fatalf("q.Prompt = %q", q.Prompt)
	}
	if !q.Options[0].Recommended || q.Options[0].Label != "macOS" {
		t.Fatalf("q.Options[0] = %+v, want Recommended=true Label=macOS", q.Options[0])
	}
	if got.AfterText != "Reply with numbers or custom instructions." {
		t.Fatalf("AfterText = %q", got.AfterText)
	}
}

func TestExtractQuestionPromptIgnoresNonQuestionMarkdown(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "normal bullet list",
			src:  "Summary:\n\n- First item\n- Second item\n",
		},
		{
			name: "ordered list",
			src:  "Steps:\n\n1. Run build\n2. Run tests\n",
		},
		{
			name: "gfm task list",
			src:  "Checklist:\n\n- [ ] Write code\n- [x] Run tests\n",
		},
		{
			name: "markdown links in bullets",
			src:  "References:\n\n- [1](https://example.com/1) first\n- [2](https://example.com/2) second\n",
		},
		{
			name: "reference link definitions",
			src:  "[1]: https://example.com/1\n[2]: https://example.com/2\n",
		},
		{
			name: "inside fenced code block",
			src:  "Example:\n\n```markdown\nChoose one:\n\n- [1] Alpha\n- [2] Beta\n```\n",
		},
		{
			name: "single option only",
			src:  "Only one:\n\n- [1] Alpha\n",
		},
		{
			name: "non-sequential numbers",
			src:  "Footnotes:\n\n- [1] First\n- [4] Fourth\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got, ok := ExtractQuestionPrompt(tc.src); ok || got != nil {
				t.Fatalf("expected no match for %s, got %+v", tc.name, got)
			}
		})
	}
}

func TestParseStructuredQuestionsSupportsAgyAndClaudeSchemas(t *testing.T) {
	agyRaw := json.RawMessage(`{
		"questions": [
			{
				"question": "Which runtime?",
				"options": ["(Recommended) Go", "Rust"],
				"is_multi_select": false
			}
		]
	}`)
	agyQs := ParseStructuredQuestions(agyRaw)
	if len(agyQs) != 1 || len(agyQs[0].Options) != 2 || !agyQs[0].Options[0].Recommended || agyQs[0].Options[0].Label != "Go" {
		t.Fatalf("unexpected agy questions: %+v", agyQs)
	}

	claudeRaw := json.RawMessage(`{
		"questions": [
			{
				"question": "Pick features",
				"multiSelect": true,
				"options": [
					{"label": "Dark mode (Recommended)", "description": "Match OS theme"},
					{"label": "Split panes", "description": "Side-by-side chats"}
				]
			}
		]
	}`)
	claudeQs := ParseStructuredQuestions(claudeRaw)
	if len(claudeQs) != 1 || !claudeQs[0].MultiSelect || len(claudeQs[0].Options) != 2 {
		t.Fatalf("unexpected claude questions: %+v", claudeQs)
	}
	if !claudeQs[0].Options[0].Recommended || claudeQs[0].Options[0].Label != "Dark mode" || claudeQs[0].Options[0].Description != "Match OS theme" {
		t.Fatalf("unexpected claude option[0]: %+v", claudeQs[0].Options[0])
	}
}
