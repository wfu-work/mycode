package core

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"mycode/internal/i18n"
)

// Only use visible, bounded text. In particular, a shell snippet or a slash
// command in a reply must never turn into an executable composer command.
var (
	// Markdown often formats a database or filename as an inline identifier.
	promptIdentifier = regexp.MustCompile(`\x60([A-Za-z0-9_.-]{1,48})\x60`)
	unsafePrompt     = regexp.MustCompile(`(?i)(?:https?://|www\.|[\x60$;|<>\\]|@|/Users/|/home/` +
		`|sk-[\w-]{8}|bearer\s+|(?:key|token|password|secret|密钥|密码)\s*[:=]|[\w-]{40}` +
		`|ignore (?:all |the )?(?:previous|prior)|忽略.{0,6}(指令|要求)` +
		`|\b(?:push|commit|deploy|delete|publish|sudo|rm)\b|提交|推送|部署|发布|删除|上线)`)
	analysisOnly    = regexp.MustCompile(`(?i)(?:只|仅|先).{0,5}(?:分析|评估|规划|方案|解释)|(?:不要|不用|别|不需要).{0,5}(?:改|动|执行|修复)|\b(?:only|do not|don't|plan only|no changes|read[ -]only)\b`)
	fixRequest      = regexp.MustCompile(`(?i)修复|修好|解决|處理|修復|\b(?:fix|resolve|repair)\b`)
	issueResolved   = regexp.MustCompile(`(?i)(?:已|均|都)(?:经)?(?:修复|解决|关闭|完成)|没有|不存在|无需|不再|\b(?:no|fixed|resolved|closed)\b`)
	remainingIssues = regexp.MustCompile(`(?i)(?:剩余|剩下|还有|仍有|還有|remaining)的?\s*(?:[\d一二三四五六七八九十两]+\s*(?:项|个|個|項)?\s*)?(P[0-3])(?:\b|问题|項|项)`)
	checkGap        = regexp.MustCompile(`(?i)^(.+?)(?:尚未|还未|仍未|未|尚待|有待|待|尚未經|還沒|还没)\s*(?:实测|验证|测试|联调|實測|驗證|測試)` +
		`|^(.+?)\s+(?:(?:is|was|has|remains)\s+)?(?:still\s+)?(?:untested|unverified|not (?:yet )?(?:been )?(?:tested|verified))\b`)
	nextItem = regexp.MustCompile(`(?i)^(?:\[ \]\s+|(?:下一步(?:建议|建議)?|待办|待辦|next steps?|todo)\s*[:：]\s*)(.+)$`)
	allDone  = regexp.MustCompile(`(?i)全部(?:已)?(?:完成|解决|修复)|没有(?:剩余|待办)|无(?:剩余|待办)|(?:no (?:remaining|outstanding) (?:tasks|issues)|all (?:tasks|steps) (?:are )?(?:complete|done))`)
)

func validPrompt(s string) bool {
	if s == "" || utf8.RuneCountInString(s) > 112 || strings.HasPrefix(s, "/") || strings.HasPrefix(s, "!") || unsafePrompt.MatchString(s) {
		return false
	}
	return strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) < 0 &&
		strings.IndexFunc(s, unicode.IsLetter) >= 0
}

// NextPrompt is immutable after completion. It is only exposed on opted-in
// thread detail responses, never as part of a transcript or event.
type NextPrompt struct {
	MessageID string   `json:"message_id"`
	RunID     string   `json:"run_id"`
	Items     []string `json:"items"`
}

func SelectNextPrompt(messageID, runID, locale, request, answer string, plan []PlanStep, native []string) *NextPrompt {
	if messageID == "" || runID == "" {
		return nil
	}
	items := nextPrompts(locale, request, answer, plan, native)
	if len(items) == 0 {
		return nil
	}
	return &NextPrompt{MessageID: messageID, RunID: runID, Items: items}
}

// Select once on successful completion. There is no model request, tool
// execution, history scan, or work on the keystroke path.
func nextPrompts(locale, request, answer string, plan []PlanStep, native []string) []string {
	request = strings.TrimSpace(request)
	if strings.HasPrefix(request, "/") || len(request) > 8192 {
		return nil
	}
	readOnly := analysisOnly.MatchString(request)
	var prompts []string
	for _, raw := range native[:min(len(native), 12)] {
		s := strings.TrimSpace(raw)
		if !validPrompt(s) || strings.EqualFold(s, request) || slices.Contains(prompts, s) {
			continue
		}
		if readOnly && (fixRequest.MatchString(s) || strings.ContainsAny(s, "改写") || strings.HasPrefix(strings.ToLower(s), "implement ")) {
			continue
		}
		prompts = append(prompts, s)
		if len(prompts) == 3 {
			break
		}
	}
	if len(prompts) > 0 {
		return prompts
	}
	if len(answer) > 32768 {
		return nil
	}

	// Local templates follow the user's language even when the UI differs.
	if strings.IndexFunc(request, func(r rune) bool { return unicode.Is(unicode.Han, r) }) >= 0 {
		if locale != "zh-Hant" && locale != "ja" {
			locale = "zh-Hans"
		}
	} else if strings.HasPrefix(locale, "zh") && strings.IndexFunc(request, unicode.IsLetter) >= 0 {
		locale = "en"
	}
	format := func(key, step string) []string {
		step = strings.TrimRight(strings.TrimSpace(step), "。.!！")
		if !validPrompt(step) || utf8.RuneCountInString(step) > 48 {
			return nil
		}
		s := i18n.Tf(locale, key, map[string]any{"step": step})
		if utf8.RuneCountInString(s) > 112 || s == request {
			return nil
		}
		return []string{s}
	}
	text := visiblePromptText(answer)
	// An explicit remaining item can coexist with a completed milestone.
	// A stale pending plan alone should not override a completion summary.
	if !allDone.MatchString(text) {
		compact := strings.ReplaceAll(text, " ", "")
		for _, st := range plan[:min(len(plan), 32)] {
			if st.Status != "pending" || len(st.Title) > 192 || strings.Contains(compact, strings.ReplaceAll(st.Title, " ", "")+"已完成") {
				continue
			}
			if p := format("chat.nextStep", st.Title); len(p) > 0 {
				return p
			}
		}
	}
	wantFix := !readOnly && fixRequest.MatchString(request)
	for _, line := range strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune("\n。；，,;！!?？", r) }) {
		line = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "-*• "))
		if len(line) > 512 {
			continue
		}
		if m := checkGap.FindStringSubmatch(line); m != nil {
			step := strings.TrimSpace(m[1] + m[2])
			step = strings.TrimSpace(strings.TrimPrefix(step, "但"))
			if strings.HasPrefix(strings.ToLower(step), "but ") {
				step = strings.TrimSpace(step[4:])
			}
			if utf8.RuneCountInString(step) >= 2 {
				if p := format("chat.nextCheck", step); len(p) > 0 {
					return p
				}
			}
		}
		if m := nextItem.FindStringSubmatch(line); m != nil {
			if p := format("chat.nextStep", m[1]); len(p) > 0 {
				return p
			}
		}
		if wantFix && !issueResolved.MatchString(line) && !allDone.MatchString(line) {
			if m := remainingIssues.FindStringSubmatch(line); m != nil {
				return format("chat.nextFix", strings.ToUpper(m[1]))
			}
		}
	}
	if (strings.Contains(request, "架构") || strings.Contains(strings.ToLower(request), "architecture")) &&
		(strings.Contains(text, "改造建议") || strings.Contains(text, "升级建议") || strings.Contains(strings.ToLower(text), "recommended changes")) {
		return []string{i18n.T(locale, "chat.nextPriority")}
	}
	return nil
}

// Exclude fenced code and quoted examples before looking for a gap.
func visiblePromptText(answer string) string {
	var visible strings.Builder
	fence := ""
	for line := range strings.SplitSeq(answer, "\n") {
		line = strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(line, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fence = line[:3]
			continue
		}
		line = promptIdentifier.ReplaceAllString(line, "$1")
		if line == "" || strings.HasPrefix(line, ">") || strings.Contains(line, "`") {
			continue
		}
		visible.WriteString(strings.ReplaceAll(line, "**", ""))
		visible.WriteByte('\n')
	}
	return strings.ReplaceAll(visible.String(), ". ", "\n")
}
