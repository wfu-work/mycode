package mycodeui

import (
	"fmt"
	"path"
	"strings"
	"unicode/utf8"

	"mycode/internal/agent"
	"mycode/internal/git"
	"mycode/internal/i18n"

	"github.com/egoist/mygo/ui/editor"
)

type handoffKind int

const (
	handoffContinue handoffKind = iota
	handoffReview
	handoffVerify
)

const handoffBudget = 36000
const omitted = "\n[… omitted …]\n"

// Preserve both the request and its closing constraints, including for CJK text.
func handoffClip(text string, limit int) string {
	kept, _ := handoffSplit(text, limit)
	return kept
}

// Return the exact missing span so extended history never repeats either end.
func handoffSplit(text string, limit int) (kept, missing string) {
	if len(text) <= limit || utf8.RuneCountInString(text) <= limit {
		return text, ""
	}
	keep := limit - utf8.RuneCountInString(omitted)
	if keep < 2 {
		return "", text
	}
	head, tail := 0, len(text)
	for range keep / 2 {
		_, size := utf8.DecodeRuneInString(text[head:])
		head += size
	}
	for range keep - keep/2 {
		_, size := utf8.DecodeLastRuneInString(text[:tail])
		tail -= size
	}
	return text[:head] + omitted + text[tail:], text[head:tail]
}

func handoffFiles(th *Thread) string {
	var b strings.Builder
	if th.Branch != "" {
		fmt.Fprintf(&b, "Branch %q\n", th.Branch)
	}
	for _, f := range th.Files {
		if f == nil {
			continue
		}
		fmt.Fprintf(&b, "%q (+%d -%d)\n", f.Path, f.Added, f.Deleted)
		if b.Len() > 3000 {
			b.WriteString(omitted)
			break
		}
	}
	return handoffClip(b.String(), 3000)
}

func handoffUserBounds(th *Thread) (first, last int) {
	first, last = -1, -1
	for i, m := range th.Messages {
		if m != nil && m.IsUser && !m.autoHandoff && strings.TrimSpace(m.Text) != "" {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	return
}

func handoffGoal(th *Thread) string {
	first, last := handoffUserBounds(th)
	if first < 0 {
		if th.HandoffGoal != "" {
			return th.HandoffGoal
		}
		return strings.TrimSpace(th.displayTitle())
	}
	goal := handoffClip(strings.TrimSpace(th.Messages[first].Text), 4000)
	if th.HandoffGoal != "" {
		goal = th.HandoffGoal
	}
	if last != first || th.HandoffGoal != "" {
		latest := strings.TrimSpace(th.Messages[last].Text)
		if latest != goal {
			goal += "\n" + handoffClip(latest, 4000)
		}
	}
	return goal
}

var handoffToolPlaceholders = func() map[string]bool {
	labels := make(map[string]bool)
	for _, locale := range i18n.Supported {
		labels[i18n.T(locale, "chat.toolCall")] = true
	}
	return labels
}()

func handoffTool(it *ToolCallItem) string {
	if it == nil || it.Running || it.Kind == "reasoning" || it.Kind == "status" || it.HookName != "" {
		return ""
	}
	// Raw output and command arguments may contain secrets or entire files.
	label := strings.TrimSpace(it.Summary)
	if label == "" && it.command == "" && it.Target == "" {
		label = strings.TrimSpace(it.Label)
	}
	if label == "" || label == strings.TrimSpace(it.command) || label == strings.TrimSpace(it.Target) ||
		handoffToolPlaceholders[label] || agent.IsGenericToolLabel(label, it.Kind) {
		return ""
	}
	state := ""
	if it.ExitCode != nil {
		state = fmt.Sprintf(" exit=%d", *it.ExitCode)
	} else if it.Failed {
		state = " failed"
	}
	return fmt.Sprintf("[tool%s] %s\n", state, label)
}

// Tool positions are byte offsets. Only separate progress at a paragraph
// boundary with a subsequent answer. Old histories can lack offsets entirely.
func handoffReply(m *Message) (answer, progress string) {
	text := m.Text
	if m.IsUser || m.outcome != "" || m.Tools == nil || strings.Contains(text, "```") || strings.Contains(text, "~~~") {
		return strings.TrimSpace(text), ""
	}
	var kept, updates strings.Builder
	start := 0
	for _, it := range m.Tools.Items {
		if it == nil || it.Kind == "status" || it.Kind == "reasoning" || it.HookName != "" {
			continue
		}
		end := it.textOffset
		if end <= start || end >= len(text) || !strings.HasPrefix(text[end:], "\n\n") || strings.TrimSpace(text[end:]) == "" {
			continue
		}
		// A decision and a progress update may precede the same tool.
		// Only move short announcements immediately adjacent to the activity.
		paragraph := start
		if p := strings.LastIndex(text[start:end], "\n\n"); p >= 0 {
			paragraph += p + 2
		}
		line := strings.TrimSpace(text[paragraph:end])
		if !handoffAnnouncement(line) {
			continue
		}
		kept.WriteString(text[start:paragraph])
		updates.WriteString(line + "\n")
		start = end + 2
	}
	if start == 0 {
		return strings.TrimSpace(text), ""
	}
	kept.WriteString(text[start:])
	return strings.TrimSpace(kept.String()), strings.TrimSpace(updates.String())
}

func handoffAnnouncement(line string) bool {
	// Keep compound statements, code and results even if they start like an update.
	line = strings.ToLower(strings.TrimRight(line, ".。…"))
	if utf8.RuneCountInString(line) > 100 || strings.ContainsAny(line, "\n`.,:;!?，。；：！？了") {
		return false
	}
	for _, result := range []string{"fail", "error", "pass", "found", "revealed", "showed", "失败", "错误", "发现", "通过"} {
		if strings.Contains(line, result) {
			return false
		}
	}
	for _, prefix := range []string{"checking ", "running ", "i'll check ", "i’ll check ", "i'll run ", "i’ll run ",
		"我先检查", "我先看", "接下来运行", "我先运行", "我会先检查", "我先檢查", "接下來執行"} {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return false
}

func handoffExcerpt(th *Thread, limit int) string {
	body, _ := handoffHistory(th, limit, false)
	return body
}

// Select by importance but render in conversation order. The optional file
// gets only prose left out of the prompt, with a separate character limit.
func handoffHistory(th *Thread, limit int, extended bool) (string, string) {
	first, last := handoffUserBounds(th)
	latest := -1
	for i, m := range th.Messages {
		if m == nil || m.IsUser || m.ThinkingLive {
			continue
		}
		if m.outcome == "" && strings.TrimSpace(m.Text) != "" {
			latest = i
		}
	}
	prefix := handoffFiles(th)
	if th.HandoffGoal != "" {
		prefix += "[original goal] " + handoffClip(th.HandoffGoal, 4000) + "\n"
	}
	remaining := limit - utf8.RuneCountInString(prefix+omitted) - 2
	entries := make([]string, len(th.Messages))
	var extra []string
	extraRemaining := 180000
	if extended {
		extra = make([]string, len(entries))
	}
	supplement := func(i int, role, text string) {
		if !extended || text == "" || extraRemaining < 80 {
			return
		}
		label := "[" + role + "] "
		line := label + handoffClip(text, extraRemaining-len(label)-2) + "\n\n"
		extra[i] = line + extra[i]
		extraRemaining -= utf8.RuneCountInString(line)
	}
	shortened := false
	message := func(i int) {
		m := th.Messages[i]
		if m == nil || m.autoHandoff || m.ThinkingLive || m.outcome == agent.TurnFailed {
			return
		}
		if remaining <= 0 && (!extended || extraRemaining < 80) {
			shortened = true
			return
		}
		text, progress := handoffReply(m)
		if text == "" {
			return
		}
		role := "assistant"
		if m.IsUser {
			role = "user"
		} else if m.outcome == agent.TurnInterrupted || m.outcome == agent.TurnCancelled {
			role += " " + string(m.outcome)
		}
		label := "[" + role + "] "
		body, missing := handoffSplit(text, min(remaining, 8000)-len(label)-2)
		if body != "" {
			line := label + body + "\n\n"
			entries[i] = line + entries[i]
			remaining -= utf8.RuneCountInString(line)
		}
		if missing != "" {
			shortened = true
			if body != "" {
				role += " omitted middle"
			}
			supplement(i, role, missing)
		}
		supplement(i, "assistant progress", progress)
	}
	// Reserve the original request and latest complete exchange before evidence.
	if last >= 0 {
		message(last)
	}
	if latest >= 0 {
		message(latest)
	}
	if first >= 0 && first != last {
		message(first)
	}
	used, truncated := handoffEvidence(th.Messages, entries, min(8000, remaining))
	remaining -= used

	// Interrupted prose gets only the space left after completed messages.
	var partial []int
	for i := len(th.Messages) - 1; i >= 0; i-- {
		m := th.Messages[i]
		if m == nil || i == first || i == last || i == latest {
			continue
		}
		if m.outcome == agent.TurnCancelled || m.outcome == agent.TurnInterrupted {
			partial = append(partial, i)
			continue
		}
		message(i)
	}
	for _, i := range partial {
		message(i)
	}
	if shortened || truncated {
		prefix += omitted
	}
	body := strings.TrimSpace(prefix + "\n\n" + strings.Join(entries, ""))
	return body, strings.TrimSpace(strings.Join(extra, ""))
}

func handoffEvidence(messages []*Message, entries []string, budget int) (used int, truncated bool) {
	add := func(i int, line string) {
		clipped := handoffClip(line, min(512, budget-used))
		truncated = truncated || clipped != line
		entries[i] += clipped
		used += utf8.RuneCountInString(clipped)
	}
	// Only the latest plan is current, even when all of its steps are done.
	for i := len(messages) - 1; i >= 0; i-- {
		m := messages[i]
		if m == nil || m.IsUser || m.ThinkingLive || len(m.PlanSteps) == 0 {
			continue
		}
		for _, step := range m.PlanSteps {
			if step.Status == "done" || step.Status == "completed" || strings.TrimSpace(step.Title) == "" {
				continue
			}
			if budget-used < 80 {
				return used, true
			}
			add(i, fmt.Sprintf("[plan %s] %s\n", step.Status, step.Title))
		}
		break
	}
	for i := len(messages) - 1; i >= 0; i-- {
		m := messages[i]
		if m == nil || m.ThinkingLive || m.Tools == nil {
			continue
		}
		previous, offset := "", -1
		for _, it := range m.Tools.Items {
			line := handoffTool(it)
			if line == "" || line == previous && it.textOffset == offset {
				continue
			}
			if budget-used < 80 {
				return used, true
			}
			add(i, line)
			previous, offset = line, it.textOffset
		}
	}
	return used, truncated
}

type handoffInput struct {
	kind              handoffKind
	autoNote          bool
	goal              string
	sourceID          string
	messages          int
	from, target      Provider
	model, effort     string
	serviceTier       string
	mode              agent.PermissionMode
	context, snapshot string
}

func (a *App) handoffMode(kind handoffKind, target Provider) agent.PermissionMode {
	if kind == handoffReview && target == ProviderCodex {
		return agent.ModeCodexReadOnly
	}
	return a.providerRegistry().NormalizePermissionMode(agent.Provider(target), agent.ModeAsk)
}

func (a *App) makeHandoff(th *Thread, kind handoffKind, target Provider, goal, patch string, extended bool) *handoffInput {
	if kind == handoffContinue {
		goal = handoffGoal(th)
	}
	h := &handoffInput{
		kind: kind, goal: goal,
		sourceID: th.ID, messages: len(th.Messages),
		from: th.Provider, target: target,
		mode: a.handoffMode(kind, target),
	}
	var task, background string
	switch kind {
	case handoffReview:
		task = a.t("handoff.reviewPrompt")
		background = a.t("handoff.goal") + "\n" + goal + "\n\nDiff\n" + patch
	case handoffVerify:
		task = a.t("handoff.verifyPrompt")
		background = handoffFiles(th) + "\n" + a.t("handoff.goal") + "\n" + goal
	default:
		task = a.t("handoff.continuePrompt")
		background, h.snapshot = handoffHistory(th, handoffBudget, extended)
	}
	h.context = fmt.Sprintf("%s\n\n[MyCode · %s] %s\n%s\n[/MyCode]\n\n", task, a.providerDisplayName(th.Provider), a.t("handoff.reference"), background)
	return h
}

func (h *handoffInput) prompt(text string) string {
	if h.autoNote {
		return strings.TrimSpace(h.context)
	}
	return h.context + text
}

// The preview and the outgoing request must use the same patch. Exclude
// binary/truncated placeholders and common secret files. An omitted file
// is explicitly marked so a reviewer cannot claim full coverage.
func handoffPatch(changes []git.FileChange) string {
	var b strings.Builder
	for _, f := range changes {
		name := strings.ToLower(path.Base(f.Path))
		skip := name == ".env" || strings.HasPrefix(name, ".env.") || strings.HasSuffix(name, ".pem") || strings.HasSuffix(name, ".key") || name == ".npmrc" || name == "credentials.json" || strings.HasPrefix(name, "id_rsa") || strings.HasPrefix(name, "id_ed25519")
		for _, s := range []string{f.OldContent, f.NewContent} {
			if s == "[binary file]" || strings.HasPrefix(s, "[file truncated:") || strings.ContainsRune(s, 0) || !utf8.ValidString(s) {
				skip = true
			}
		}
		if skip {
			b.WriteString(omitted)
			continue
		}
		old, newName := f.Path, f.Path
		switch f.ChangeKind {
		case "A":
			old = ""
		case "D":
			newName = ""
		}
		diff := editor.DiffPatch(old, newName, f.OldContent, f.NewContent).Format()
		if b.Len()+len(diff) > handoffBudget {
			b.WriteString(omitted)
			break
		}
		b.WriteString(diff)
	}
	return b.String()
}
