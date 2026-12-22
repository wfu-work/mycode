package core

import (
	"path"
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"

	"mycode/internal/agent"
	"mycode/internal/i18n"
)

// ActivityStage is a locale-neutral projection. Store its inputs with each
// activity, never a translated label or a transient "running" verdict.
type ActivityStage struct {
	Title    string `json:"title,omitempty"`
	Source   string `json:"source,omitempty"`
	Action   string `json:"action,omitempty"`
	State    string `json:"state"`
	ExitCode *int   `json:"exit_code,omitempty"`
}

var (
	stageMarkup = strings.NewReplacer("**", "", "__", "", "`", "")
	stageLink   = regexp.MustCompile(`\[([^\]\n]+)\]\([^)]+\)`)
	stageUnsafe = regexp.MustCompile(`(?i)(?:https?://|file://|/users/|/home/|[a-z]:\\users\\|authorization:|bearer\s|(?:token|password|passwd|secret|api[_-]?key)\s*[:=]|sk-[\w-]{12,}|::\w|[{}]|^\s*[$>]\s)`)
	stagePrefix = regexp.MustCompile(`(?i)^(?:接下来|下一步|随后|现在|然后|目前|最后|首先)?[，, ]*(?:我(?:们)?)?(?:将会|会先|正在|先来|将|会|先|要|准备|继续|打算|计划|来|再)?\s*`)
	stageVerb   = regexp.MustCompile(`^(?:核对|核查|检查|查找|查看|阅读|梳理|分析|定位|排查|确认|验证|测试|运行|构建|编译|接入|实现|添加|新增|更新|调整|修复|优化|完善|补充|重构|处理|整理|对比|把|为|将|给|用|在|对|从|按)`)
	// Prefer an explicit verification goal with its own subject over the
	// introductory description of which files or flows will be inspected.
	stageQuestion = regexp.MustCompile(`[，,]\s*(?:重点)?((?:确认|验证|检查)[^，,]{3,}(?:是否|能否|会不会|能不能)[^，,]+)$`)
	stageEnglish  = regexp.MustCompile(`(?i)^(?:(?:next|now|first|then)[, ]+)?(?:i|we)(?:(?:['’]ll| will)\s+(?:first\s+)?(.+)|(?: am|['’]m| are|['’]re)\s+([a-z]+ing\s+.+))$`)
)

// StageTitle keeps one human-readable phrase. Never promote command output,
// raw arguments, paths containing a home directory, or credential-like text.
func StageTitle(raw string) string {
	if len(raw) > 4096 {
		raw = raw[:4096]
	}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			return ""
		}
		line = stageLink.ReplaceAllString(line, "$1")
		if stageUnsafe.MatchString(line) {
			return ""
		}
		line = strings.TrimLeft(line, "#*- \t")
		line = stageMarkup.Replace(line)
		if i := strings.IndexAny(line, "。！？"); i >= 0 {
			line = line[:i]
		}
		if i := strings.Index(line, ". "); i >= 0 {
			line = line[:i]
		}
		line = strings.Trim(strings.Join(strings.Fields(line), " "), " .:：，,、…")
		if utf8.RuneCountInString(line) < 3 {
			continue
		}
		if r := []rune(line); len(r) > 68 {
			return strings.TrimSpace(string(r[:67])) + "…"
		}
		return line
	}
	return ""
}

func capitalizeIntent(s string) string {
	if len(s) > 0 && s[0] >= 'a' && s[0] <= 'z' {
		return strings.ToUpper(s[:1]) + s[1:]
	}
	return s
}

// Only explicit statements of intent in the immediately preceding paragraph
// are eligible. A result from the previous step is not the next step's goal.
func progressTitle(prose string) string {
	if len(prose) > 4096 || strings.Contains(prose, "```") {
		return ""
	}
	sentences := strings.FieldsFunc(prose, func(r rune) bool { return strings.ContainsRune("。\n！；", r) })
	for i := len(sentences) - 1; i >= 0; i-- {
		line := strings.TrimSpace(sentences[i])
		if n := strings.LastIndex(line, ". "); n >= 0 {
			line = line[n+2:]
		}
		if match := stageEnglish.FindStringSubmatch(line); match != nil {
			return StageTitle(capitalizeIntent(match[1] + match[2]))
		}
		prefix := stagePrefix.FindString(line)
		if prefix == "" {
			continue
		}
		goal := strings.TrimPrefix(line, prefix)
		if !stageVerb.MatchString(goal) {
			continue
		}
		for _, marker := range []string{"，避免", "，以免", "，方便", "，这样", "，看看", "，确保"} {
			goal, _, _ = strings.Cut(goal, marker)
		}
		if match := stageQuestion.FindStringSubmatch(goal); match != nil {
			goal = match[1]
		}
		return StageTitle(goal)
	}
	return ""
}

var compactionLabels = sync.OnceValue(func() map[string]bool {
	labels := map[string]bool{"context compacted": true}
	for _, locale := range i18n.Supported {
		labels[strings.ToLower(i18n.T(locale, "chat.statusContextCompacted"))] = true
	}
	return labels
})

func IsCompactionLabel(label string) bool {
	return compactionLabels()[strings.ToLower(strings.TrimSpace(label))]
}

func (t ToolCall) compaction() bool {
	return t.Kind == "status" && t.ParentID == "" && t.HookName == "" && IsCompactionLabel(t.Label)
}

// A new plan step is a boundary even if no agent prose arrived in between.
func SameStage(a, b ToolCall) bool {
	if a.compaction() || b.compaction() {
		return false
	}
	if a.Browser != nil || b.Browser != nil {
		return agent.SameBrowserGroup(a.Browser, b.Browser, a.ParentID, b.ParentID)
	}
	return a.StagePlan == b.StagePlan
}

func commandStage(command string) (string, string) {
	if len(command) > 4096 {
		return "", ""
	}
	cmd := agent.UnwrapShellCommand(command)
	if strings.ContainsAny(cmd, ";&|$\n<>`") {
		return "", ""
	}
	parts := strings.Fields(cmd)
	if len(parts) == 0 {
		return "", ""
	}
	name := path.Base(parts[0])
	if name == "pytest" {
		return "test", name
	}
	if len(parts) < 2 {
		return "", ""
	}
	switch name {
	case "go", "cargo", "npm", "pnpm", "yarn", "bun", "mvn", "make", "flutter", "swift", "xcodebuild", "gradlew", "gradle", "dotnet":
	default:
		return "", ""
	}
	verb := parts[1]
	if verb == "run" && len(parts) > 2 {
		switch name {
		case "npm", "pnpm", "yarn", "bun":
			name += " run"
			verb = parts[2]
		default:
			return "", ""
		}
	}
	switch verb {
	case "test", "testDebugUnitTest", "testReleaseUnitTest", "check", "verify":
		return "test", name + " " + verb
	case "build", "assembleDebug", "assembleRelease", "build-for-testing", "compile":
		return "build", name + " " + verb
	case "vet", "lint", "analyze", "typecheck":
		return "check", name + " " + verb
	}
	return "", ""
}

func stageSubject(t ToolCall) (action, title string) {
	sem := agent.SemanticTool{Action: t.Action, Target: t.Target}
	if sem.Action == "" {
		sem = agent.ParseSemanticTool(t.Kind, t.Label, t.Command)
	}
	target := strings.TrimSpace(sem.Target)
	switch sem.Action {
	case agent.ToolActionRead, agent.ToolActionEdit, agent.ToolActionWrite, agent.ToolActionDelete:
		if target == "" {
			return "", ""
		}
		target = path.Base(strings.ReplaceAll(target, "\\", "/"))
		if sem.Action == agent.ToolActionRead {
			action = "read"
		} else if sem.Action == agent.ToolActionDelete {
			action = "delete"
		} else {
			action = "edit"
		}
	case agent.ToolActionSearch, agent.ToolActionFind:
		action = "search"
	case agent.ToolActionWebSearch:
		action = "web"
	case agent.ToolActionCommand:
		return commandStage(t.Command)
	default:
		return "", ""
	}
	return action, StageTitle(target)
}

// SummarizeActivity is shared by the native view and the headless/remote
// timeline. It never inspects tool stdout or unclassified reasoning text.
func SummarizeActivity(prose string, tools []ToolCall, live, waiting bool) *ActivityStage {
	if len(tools) == 0 || tools[0].Browser != nil || tools[0].compaction() {
		return nil
	}
	stage := ActivityStage{Title: tools[0].StagePlan, Source: "plan", State: "done"}
	var running, failed, stopped, denied, retrying bool
	var summary, intent, action, target string
	real := 0
	for index, t := range tools {
		if t.Kind == "reasoning" {
			if t.PublicSummary && summary == "" {
				// A delta may end halfway through a word. Wait for a complete
				// sentence, a heading, the final snapshot, or the next activity.
				if live && t.SummaryPending && index == len(tools)-1 {
					line := strings.TrimLeft(t.Output, " \t\r\n")
					if !strings.ContainsAny(line, "。！？\n") && !strings.Contains(line, ". ") && !strings.HasSuffix(line, "**") {
						continue
					}
				}
				summary = StageTitle(t.Output)
			}
			continue
		}
		if t.Kind == "status" {
			if t.Retry {
				retrying = retrying || t.IsRunning
				failed = failed || t.Failed
			}
			continue
		}
		real++
		running = running || t.IsRunning
		denied = denied || t.Approval == "denied" || t.DurationText == "denied"
		stopped = stopped || t.DurationText == "stopped"
		if t.Failed || t.ExitCode != nil && *t.ExitCode != 0 {
			failed = true
			if stage.ExitCode == nil && t.ExitCode != nil && *t.ExitCode != 0 {
				stage.ExitCode = t.ExitCode
			}
		}
		if intent == "" && t.Summary != "" && t.Summary != t.Command && !agent.IsGenericToolLabel(t.Summary, t.Kind) {
			intent = StageTitle(t.Summary)
		}
		if real == 1 {
			action, target = stageSubject(t)
		}
	}
	if real == 0 && summary == "" && stage.Title == "" && !retrying && !failed {
		return nil
	}
	if stage.Title == "" {
		stage.Title, stage.Source = progressTitle(prose), "progress"
	}
	if stage.Title == "" {
		stage.Title, stage.Source = summary, "summary"
	}
	if stage.Title == "" {
		stage.Title, stage.Source = intent, "tool"
	}
	if stage.Title == "" {
		// A single filename must never describe a batch of unrelated calls.
		if real == 1 {
			stage.Title, stage.Action, stage.Source = target, action, "action"
		} else {
			stage.Source = ""
		}
	}
	switch {
	case waiting && live:
		stage.State = "waiting"
	case retrying && live:
		stage.State = "retrying"
	case denied:
		stage.State = "denied"
	case stopped || (running || retrying) && !live:
		stage.State = "stopped"
	case failed:
		stage.State = "failed"
	case running:
		stage.State = "running"
	case real == 0:
		stage.State = ""
	}
	if stage.Title == "" && (stage.State == "running" || stage.State == "done" || stage.State == "") {
		return nil
	}
	if stage.State == "done" && real == 1 {
		for _, t := range tools {
			if t.Kind != "reasoning" && t.Kind != "status" && t.ExitCode != nil && *t.ExitCode == 0 {
				stage.ExitCode = t.ExitCode
			}
		}
	}
	return &stage
}
