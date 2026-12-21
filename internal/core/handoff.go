package core

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"mycode/internal/agent"
	"mycode/internal/git"
	"mycode/internal/i18n"
)

const (
	// HandoffBudget bounds the inline prompt context and diff patch budget.
	HandoffBudget  = 36000
	handoffOmitted = "\n[… omitted …]\n"
)

// NormalizeHandoffKind validates and canonicalizes a handoff kind value.
func NormalizeHandoffKind(raw HandoffKind) (HandoffKind, error) {
	switch strings.ToLower(strings.TrimSpace(string(raw))) {
	case "", string(HandoffKindContinue):
		return HandoffKindContinue, nil
	case string(HandoffKindReview):
		return HandoffKindReview, nil
	case string(HandoffKindVerify):
		return HandoffKindVerify, nil
	default:
		return "", fmt.Errorf("%w: unsupported handoff kind %q", ErrHandoffInvalid, raw)
	}
}

// HandoffClip preserves both the head and closing constraints of text, including CJK runes.
func HandoffClip(text string, limit int) string {
	kept, _ := HandoffSplit(text, limit)
	return kept
}

// HandoffSplit returns a bounded excerpt plus the exact omitted middle span so extended
// history snapshots never duplicate either end.
func HandoffSplit(text string, limit int) (kept, missing string) {
	if len(text) <= limit || utf8.RuneCountInString(text) <= limit {
		return text, ""
	}
	keep := limit - utf8.RuneCountInString(handoffOmitted)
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
	return text[:head] + handoffOmitted + text[tail:], text[head:tail]
}

// HandoffMode resolves the receiving agent's permission mode for kind.
func HandoffMode(reg *agent.ProviderRegistry, kind HandoffKind, target agent.Provider) agent.PermissionMode {
	if kind == HandoffKindReview && target == agent.ProviderCodex {
		return agent.ModeCodexReadOnly
	}
	if reg == nil {
		reg = agent.DefaultRegistry()
	}
	return reg.NormalizePermissionMode(target, agent.ModeAsk)
}

func handoffSubmitKey(kind HandoffKind) string {
	switch kind {
	case HandoffKindReview:
		return "handoff.submitReview"
	case HandoffKindVerify:
		return "handoff.submitVerify"
	default:
		return "handoff.submit"
	}
}

func handoffFiles(th *Thread) string {
	var b strings.Builder
	if th.Branch != "" {
		fmt.Fprintf(&b, "Branch %q\n", th.Branch)
	}
	for _, f := range th.Diffs {
		fmt.Fprintf(&b, "%q (+%d -%d)\n", f.Path, f.Added, f.Deleted)
		if b.Len() > 3000 {
			b.WriteString(handoffOmitted)
			break
		}
	}
	return HandoffClip(b.String(), 3000)
}

func handoffUserBounds(th *Thread) (first, last int) {
	first, last = -1, -1
	for i := range th.Messages {
		m := &th.Messages[i]
		if m.Role == "user" && !m.AutoHandoff && strings.TrimSpace(m.Text) != "" {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	return
}

func HandoffGoal(th *Thread) string {
	first, last := handoffUserBounds(th)
	if first < 0 {
		if th.HandoffGoal != "" {
			return th.HandoffGoal
		}
		return strings.TrimSpace(th.DisplayTitle())
	}
	goal := HandoffClip(strings.TrimSpace(th.Messages[first].Text), 4000)
	if th.HandoffGoal != "" {
		goal = th.HandoffGoal
	}
	if last != first || th.HandoffGoal != "" {
		latest := strings.TrimSpace(th.Messages[last].Text)
		if latest != goal {
			goal += "\n" + HandoffClip(latest, 4000)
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

func handoffTool(it ToolCall) string {
	if it.IsRunning || it.Kind == "reasoning" || it.Kind == "status" || it.HookName != "" {
		return ""
	}
	label := strings.TrimSpace(it.Summary)
	if label == "" && strings.TrimSpace(it.Command) == "" && strings.TrimSpace(it.Target) == "" {
		label = strings.TrimSpace(it.Label)
	}
	if label == "" || label == strings.TrimSpace(it.Command) || label == strings.TrimSpace(it.Target) ||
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
	if m.Role == "user" || m.Outcome != "" || m.Tools == nil || strings.Contains(text, "```") || strings.Contains(text, "~~~") {
		return strings.TrimSpace(text), ""
	}
	var kept, updates strings.Builder
	start := 0
	for _, it := range m.Tools {
		if it.Kind == "status" || it.Kind == "reasoning" || it.HookName != "" {
			continue
		}
		end := it.TextOffset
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

func HandoffHistory(th *Thread, limit int, extended bool) (string, string) {
	first, last := handoffUserBounds(th)
	latest := -1
	for i := range th.Messages {
		m := &th.Messages[i]
		if m.Role == "user" || m.IsStreaming {
			continue
		}
		if m.Outcome == "" && strings.TrimSpace(m.Text) != "" {
			latest = i
		}
	}
	prefix := handoffFiles(th)
	if th.HandoffGoal != "" {
		prefix += "[original goal] " + HandoffClip(th.HandoffGoal, 4000) + "\n"
	}
	remaining := limit - utf8.RuneCountInString(prefix+handoffOmitted) - 2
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
		line := label + HandoffClip(text, extraRemaining-len(label)-2) + "\n\n"
		extra[i] = line + extra[i]
		extraRemaining -= utf8.RuneCountInString(line)
	}
	shortened := false
	message := func(i int) {
		m := &th.Messages[i]
		if m.AutoHandoff || m.IsStreaming || m.Outcome == string(agent.TurnFailed) {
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
		if m.Role == "user" {
			role = "user"
		} else if m.Outcome == string(agent.TurnInterrupted) || m.Outcome == string(agent.TurnCancelled) {
			role += " " + m.Outcome
		}
		label := "[" + role + "] "
		body, missing := HandoffSplit(text, min(remaining, 8000)-len(label)-2)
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

	var partial []int
	for i := len(th.Messages) - 1; i >= 0; i-- {
		if i == first || i == last || i == latest {
			continue
		}
		m := &th.Messages[i]
		if m.Outcome == string(agent.TurnCancelled) || m.Outcome == string(agent.TurnInterrupted) {
			partial = append(partial, i)
			continue
		}
		message(i)
	}
	for _, i := range partial {
		message(i)
	}
	if shortened || truncated {
		prefix += handoffOmitted
	}
	body := strings.TrimSpace(prefix + "\n\n" + strings.Join(entries, ""))
	return body, strings.TrimSpace(strings.Join(extra, ""))
}

func handoffEvidence(messages []Message, entries []string, budget int) (used int, truncated bool) {
	add := func(i int, line string) {
		clipped := HandoffClip(line, min(512, budget-used))
		truncated = truncated || clipped != line
		entries[i] += clipped
		used += utf8.RuneCountInString(clipped)
	}
	for i := len(messages) - 1; i >= 0; i-- {
		m := &messages[i]
		if m.Role == "user" || m.IsStreaming || len(m.PlanSteps) == 0 {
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
		m := &messages[i]
		if m.IsStreaming || len(m.Tools) == 0 {
			continue
		}
		previous, offset := "", -1
		for _, it := range m.Tools {
			line := handoffTool(it)
			if line == "" || line == previous && it.TextOffset == offset {
				continue
			}
			if budget-used < 80 {
				return used, true
			}
			add(i, line)
			previous, offset = line, it.TextOffset
		}
	}
	return used, truncated
}

// BuildHandoffPatch formats shareable unified diff hunks for review handoffs while
// filtering symlinks outside dir, secret files, binary/truncated placeholders, and
// enforcing HandoffBudget.
func BuildHandoffPatch(dir string, changes []git.FileChange, includeAdded bool, skipSymlinkCheck bool) (patch string, partial bool) {
	var root string
	if !skipSymlinkCheck && dir != "" {
		root, _ = filepath.EvalSymlinks(dir)
	}
	var b strings.Builder
	for _, f := range changes {
		if f.ChangeKind == "A" && !includeAdded {
			continue
		}
		if !skipSymlinkCheck && dir != "" && f.ChangeKind != "D" {
			fullPath := filepath.Join(dir, f.Path)
			realPath, err := filepath.EvalSymlinks(fullPath)
			if err != nil || root == "" || !filepath.IsLocal(f.Path) || realPath != filepath.Join(root, f.Path) {
				continue
			}
		}
		name := strings.ToLower(path.Base(filepath.ToSlash(f.Path)))
		skip := name == ".env" || strings.HasPrefix(name, ".env.") ||
			strings.HasSuffix(name, ".pem") || strings.HasSuffix(name, ".key") ||
			name == ".npmrc" || name == "credentials.json" ||
			strings.HasPrefix(name, "id_rsa") || strings.HasPrefix(name, "id_ed25519")
		for _, s := range []string{f.OldContent, f.NewContent} {
			if s == "[binary file]" || strings.HasPrefix(s, "[file truncated:") || strings.ContainsRune(s, 0) || !utf8.ValidString(s) {
				skip = true
			}
		}
		if skip {
			b.WriteString(handoffOmitted)
			partial = true
			continue
		}
		diff := formatUnifiedPatch(f)
		if diff == "" {
			continue
		}
		if b.Len()+len(diff) > HandoffBudget {
			b.WriteString(handoffOmitted)
			partial = true
			break
		}
		b.WriteString(diff)
	}
	return b.String(), partial
}

type patchOp struct {
	kind   byte // ' ', '-', '+'
	oldNum int
	newNum int
	text   string
}

func formatUnifiedPatch(fc git.FileChange) string {
	oldLines := splitLines(fc.OldContent)
	newLines := splitLines(fc.NewContent)
	if len(oldLines) == 0 && len(newLines) == 0 {
		return ""
	}
	ops := buildPatchOps(oldLines, newLines)
	hasEdit := false
	for _, op := range ops {
		if op.kind != ' ' {
			hasEdit = true
			break
		}
	}
	if !hasEdit {
		return ""
	}
	oldHeader := "--- a/" + filepath.ToSlash(fc.Path)
	newHeader := "+++ b/" + filepath.ToSlash(fc.Path)
	switch fc.ChangeKind {
	case "A":
		oldHeader = "--- /dev/null"
	case "D":
		newHeader = "+++ /dev/null"
	}

	const ctxLines = 3
	var b strings.Builder
	b.WriteString(oldHeader)
	b.WriteByte('\n')
	b.WriteString(newHeader)
	b.WriteByte('\n')

	n := len(ops)
	i := 0
	for i < n {
		for i < n && ops[i].kind == ' ' {
			i++
		}
		if i >= n {
			break
		}
		hunkStart := max(0, i-ctxLines)
		hunkEnd := i
		for hunkEnd < n {
			if ops[hunkEnd].kind != ' ' {
				hunkEnd++
				continue
			}
			// Find run of context lines.
			runEnd := hunkEnd
			for runEnd < n && ops[runEnd].kind == ' ' {
				runEnd++
			}
			if runEnd >= n || runEnd-hunkEnd > ctxLines*2 {
				hunkEnd = min(n, hunkEnd+ctxLines)
				break
			}
			hunkEnd = runEnd
		}
		var oldCount, newCount int
		oldStart, newStart := 0, 0
		for k := hunkStart; k < hunkEnd; k++ {
			switch ops[k].kind {
			case ' ':
				if oldStart == 0 {
					oldStart = ops[k].oldNum
				}
				if newStart == 0 {
					newStart = ops[k].newNum
				}
				oldCount++
				newCount++
			case '-':
				if oldStart == 0 {
					oldStart = ops[k].oldNum
				}
				if newStart == 0 {
					newStart = ops[k].newNum
				}
				oldCount++
			case '+':
				if oldStart == 0 {
					oldStart = ops[k].oldNum
				}
				if newStart == 0 {
					newStart = ops[k].newNum
				}
				newCount++
			}
		}
		if oldCount == 0 {
			oldStart = max(0, oldStart-1)
		}
		if newCount == 0 {
			newStart = max(0, newStart-1)
		}
		fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", oldStart, oldCount, newStart, newCount)
		for k := hunkStart; k < hunkEnd; k++ {
			b.WriteByte(ops[k].kind)
			b.WriteString(ops[k].text)
			b.WriteByte('\n')
		}
		i = hunkEnd
	}
	return b.String()
}

func buildPatchOps(oldLines, newLines []string) []patchOp {
	m, n := len(oldLines), len(newLines)
	if m == 0 || n == 0 || m+n > MaxDiffLinesPerFile*3 || m*n > 400_000 {
		ops := make([]patchOp, 0, m+n)
		for i, line := range oldLines {
			ops = append(ops, patchOp{kind: '-', oldNum: i + 1, newNum: 1, text: line})
		}
		for j, line := range newLines {
			ops = append(ops, patchOp{kind: '+', oldNum: m + 1, newNum: j + 1, text: line})
		}
		return ops
	}
	stride := n + 1
	dp := make([]uint16, (m+1)*stride)
	for i := m - 1; i >= 0; i-- {
		for j := n - 1; j >= 0; j-- {
			idx := i*stride + j
			if oldLines[i] == newLines[j] {
				dp[idx] = dp[idx+stride+1] + 1
			} else {
				dp[idx] = max(dp[idx+stride], dp[idx+1])
			}
		}
	}
	ops := make([]patchOp, 0, m+n)
	i, j := 0, 0
	for i < m || j < n {
		switch {
		case i < m && j < n && oldLines[i] == newLines[j]:
			ops = append(ops, patchOp{kind: ' ', oldNum: i + 1, newNum: j + 1, text: newLines[j]})
			i++
			j++
		case j < n && (i == m || dp[i*stride+j+1] >= dp[(i+1)*stride+j]):
			ops = append(ops, patchOp{kind: '+', oldNum: i + 1, newNum: j + 1, text: newLines[j]})
			j++
		default:
			ops = append(ops, patchOp{kind: '-', oldNum: i + 1, newNum: j + 1, text: oldLines[i]})
			i++
		}
	}
	return ops
}

// HandoffPlan is immutable after preparation. Both hosts dispatch the exact
// context that was validated, without re-reading the working tree.
type HandoffPlan struct {
	Preview                             HandoffPreview
	Context, DisplayNote, Goal, ModelID string
	AutoNote                            bool
	sourcePath                          string
	sourceMessages                      int
}

func (in HandoffInput) PreviewInput() HandoffPreviewInput {
	return HandoffPreviewInput{Kind: in.Kind, TargetProvider: in.TargetProvider, Goal: in.Goal, Instructions: in.Instructions, ExtendedHistory: in.ExtendedHistory, IncludeAdded: in.IncludeAdded}
}

var ErrPreviewChanged = errors.New("handoff preview changed, review the updated preview")

func (p HandoffPlan) Validate(in HandoffInput) error {
	v := p.Preview
	if v.Busy {
		return ErrHandoffBusy
	}
	if in.PreviewID != "" && v.PreviewID != in.PreviewID {
		return ErrPreviewChanged
	}
	if v.TargetProvider == "" {
		return ErrHandoffUnavailable
	}
	if v.Kind == HandoffKindReview && !v.HasChanges {
		return ErrHandoffEmpty
	}
	if v.Kind != HandoffKindContinue && strings.TrimSpace(p.Goal) == "" {
		return fmt.Errorf("%w: task goal is required", ErrHandoffInvalid)
	}
	return nil
}

func (e *Engine) isWorkspaceBusyForHandoffLocked(src *Thread) bool {
	if src == nil {
		return true
	}
	srcClean := filepath.Clean(src.WorktreePath)
	hasDir := strings.TrimSpace(src.WorktreePath) != ""
	if hasDir && e.removingWorktrees[srcClean] {
		return true
	}
	for _, other := range e.threads {
		if other == nil {
			continue
		}
		if other != src && (!hasDir || filepath.Clean(other.WorktreePath) != srcClean) {
			continue
		}
		if e.activeRuns[other.ID] != nil || len(other.queue) > 0 || other.hasDesktopRun() || other.Status != "ready" {
			return true
		}
	}
	return false
}

func (e *Engine) buildHandoffPlan(ctx context.Context, threadID string, in HandoffPreviewInput) (HandoffPlan, error) {
	kind, err := NormalizeHandoffKind(in.Kind)
	if err != nil {
		return HandoffPlan{}, err
	}

	// Capture thread snapshot and resolve any deferred history off-lock.
	var srcCopy Thread
	var prefsPath, locale string
	var busy bool
	var diffSrc DiffSource
	e.mu.RLock()
	src := e.findThreadLocked(threadID)
	if src == nil {
		e.mu.RUnlock()
		return HandoffPlan{}, ErrThreadNotFound
	}
	srcCopy = cloneThread(src, true)
	srcCopy.History = src.History
	prefsPath = e.prefsPath
	locale = cmp.Or(strings.TrimSpace(e.prefs.Locale), "en")
	busy = e.isWorkspaceBusyForHandoffLocked(src)
	diffSrc = DiffSource{Path: src.WorktreePath, BaseBranch: src.BaseBranch, IDPrefix: "diff"}
	for _, repo := range e.workspace.repos {
		if repo.ID == src.RepoID {
			if src.RepoID != "" && src.Workspace != "quick" {
				srcCopy.ProjectMemory = repo.ProjectMemory
			}
			diffSrc.NonGit = repo.NonGit
			diffSrc.SubRepos = slices.Clone(repo.SubRepos)
			break
		}
	}
	e.mu.RUnlock()

	if err := srcCopy.ResolveHistory(ctx, prefsPath); err != nil {
		return HandoffPlan{}, err
	}

	catalog := e.agentCatalog(ctx)
	reg := e.agentsLockedRegistry()

	var patch string
	var partialPatch bool
	var hasChanges bool
	if kind == HandoffKindReview {
		changes, err := diffSrc.Changes(ctx)
		if err == nil {
			dir := expandHomeDir(diffSrc.Path)
			patch, partialPatch = BuildHandoffPatch(dir, changes, in.IncludeAdded, false)
			hasChanges = strings.Contains(patch, "@@ ")
		}
	} else {
		hasChanges = len(srcCopy.Diffs) > 0 || srcCopy.Added+srcCopy.Deleted > 0
	}

	return PlanHandoff(srcCopy, locale, catalog, reg, in, patch, partialPatch, hasChanges, busy)
}

func HandoffContext(src *Thread, locale, sourceName string, kind HandoffKind, goal, patch string, extended bool) (string, string) {
	var taskPrompt, background, snapshot string
	note := ""
	if memory := strings.TrimSpace(src.ProjectMemory); memory != "" {
		note = "[" + i18n.T(locale, "overview.memory") + "] " + fmt.Sprintf("%q", HandoffClip(memory, ProjectMemoryLimit)) + "\n\n"
	}
	switch kind {
	case HandoffKindReview:
		taskPrompt = i18n.T(locale, "handoff.reviewPrompt")
		background = i18n.T(locale, "handoff.goal") + "\n" + goal + "\n\nDiff\n" + patch
	case HandoffKindVerify:
		taskPrompt = i18n.T(locale, "handoff.verifyPrompt")
		background = handoffFiles(src) + "\n" + i18n.T(locale, "handoff.goal") + "\n" + goal
	default:
		taskPrompt = i18n.T(locale, "handoff.continuePrompt")
		background, snapshot = HandoffHistory(src, HandoffBudget-utf8.RuneCountInString(note), extended)
	}
	return fmt.Sprintf("%s\n\n[MyCode · %s] %s\n%s\n[/MyCode]\n\n", taskPrompt, sourceName, i18n.T(locale, "handoff.reference"), note+background), snapshot
}

// PlanHandoff is pure over a captured source, registry and resolved Git patch.
func PlanHandoff(srcCopy Thread, locale string, catalog []AgentInfo, reg *agent.ProviderRegistry, in HandoffPreviewInput, patch string, partialPatch, hasChanges, busy bool) (HandoffPlan, error) {
	kind, err := NormalizeHandoffKind(in.Kind)
	if err != nil {
		return HandoffPlan{}, err
	}
	sourceName := srcCopy.Provider
	for _, ag := range catalog {
		if strings.EqualFold(ag.ID, srcCopy.Provider) {
			sourceName = cmp.Or(strings.TrimSpace(ag.Name), strings.TrimSpace(ag.Label), ag.ID)
			break
		}
	}

	eligible := make([]HandoffAgentOption, 0, len(catalog))
	catalogByID := make(map[string]*AgentInfo, len(catalog))
	defaultIdx := -1
	for i := range catalog {
		ag := &catalog[i]
		if !ag.Enabled || !ag.Installed || strings.EqualFold(ag.ID, srcCopy.Provider) {
			continue
		}
		prov := agent.Provider(ag.ID)
		mode := HandoffMode(reg, kind, prov)
		permLabel := string(mode)
		for _, opt := range ag.Permissions {
			if opt.ID == mode && strings.TrimSpace(opt.Label) != "" {
				permLabel = opt.Label
				break
			}
		}
		defModel := strings.TrimSpace(ag.DefaultModel)
		if defModel != "" {
			for _, m := range ag.Models {
				if m.ID == defModel && strings.TrimSpace(m.Label) != "" {
					defModel = m.Label
					break
				}
			}
		}
		if defModel == "" {
			defModel = i18n.T(locale, "model.default")
		}
		opt := HandoffAgentOption{
			Provider:        ag.ID,
			Name:            cmp.Or(strings.TrimSpace(ag.Name), strings.TrimSpace(ag.Label), ag.ID),
			DefaultModel:    defModel,
			PermissionMode:  mode,
			PermissionLabel: permLabel,
			ReadOnly:        mode == agent.ModeCodexReadOnly,
		}
		if defaultIdx < 0 || strings.EqualFold(ag.ID, string(agent.ProviderCodex)) {
			defaultIdx = len(eligible)
		}
		eligible = append(eligible, opt)
		catalogByID[strings.ToLower(ag.ID)] = ag
	}

	var selectedOpt HandoffAgentOption
	var selectedAgent *AgentInfo
	requestedTarget := strings.ToLower(strings.TrimSpace(in.TargetProvider))
	if requestedTarget != "" {
		for _, opt := range eligible {
			if strings.EqualFold(opt.Provider, requestedTarget) {
				selectedOpt = opt
				selectedAgent = catalogByID[strings.ToLower(opt.Provider)]
				break
			}
		}
	} else if defaultIdx >= 0 {
		selectedOpt = eligible[defaultIdx]
		selectedAgent = catalogByID[strings.ToLower(selectedOpt.Provider)]
	}

	defaultGoal := HandoffGoal(&srcCopy)
	goal := strings.TrimSpace(in.Goal)
	if kind == HandoffKindContinue || goal == "" {
		goal = defaultGoal
	}

	contextBlock, snapshot := HandoffContext(&srcCopy, locale, sourceName, kind, goal, patch, in.ExtendedHistory)
	note := strings.TrimSpace(in.Instructions)
	autoNote := false
	fullPrompt := contextBlock + note
	if note == "" {
		autoNote = true
		note = i18n.T(locale, handoffSubmitKey(kind))
		fullPrompt = strings.TrimSpace(contextBlock)
	}

	busyReason := ""
	if busy {
		busyReason = i18n.T(locale, "handoff.busy")
	}

	preview := HandoffPreview{
		Kind:            kind,
		SourceThreadID:  srcCopy.ID,
		SourceProvider:  srcCopy.Provider,
		SourceTitle:     srcCopy.DisplayTitle(),
		Branch:          srcCopy.Branch,
		DefaultGoal:     defaultGoal,
		TargetProvider:  selectedOpt.Provider,
		TargetModel:     selectedOpt.DefaultModel,
		PermissionMode:  selectedOpt.PermissionMode,
		PermissionLabel: selectedOpt.PermissionLabel,
		ReadOnly:        selectedOpt.ReadOnly,
		HasChanges:      hasChanges,
		PartialPatch:    partialPatch,
		PreviewText:     fullPrompt,
		PreviewSnapshot: snapshot,
		Agents:          eligible,
		Busy:            busy,
		BusyReason:      busyReason,
	}

	modelID := ""
	if selectedAgent != nil {
		modelID = selectedAgent.DefaultModel
	}
	// Hash the resolved target and effective prompt, so explicit defaults and
	// auto-selected defaults are equivalent. Ignore unrelated catalog changes.
	preview.PreviewID, err = digest([]any{
		srcCopy.ID, srcCopy.Provider, srcCopy.WorktreePath, srcCopy.Branch,
		kind, goal, selectedOpt.Provider, modelID, selectedOpt.PermissionMode,
		fullPrompt, snapshot, partialPatch,
	})
	if err != nil {
		return HandoffPlan{}, err
	}
	return HandoffPlan{
		Preview: preview, Context: contextBlock, DisplayNote: note, AutoNote: autoNote,
		Goal: goal, ModelID: modelID, sourcePath: srcCopy.WorktreePath, sourceMessages: len(srcCopy.Messages),
	}, nil
}

func (e *Engine) agentsLockedRegistry() *agent.ProviderRegistry {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.agentsLocked().Registry
}

// PreviewHandoff computes eligible target agents, validation flags, and the exact
// handoff context preview without creating a thread.
func (e *Engine) PreviewHandoff(ctx context.Context, threadID string, in HandoffPreviewInput) (HandoffPreview, error) {
	plan, err := e.buildHandoffPlan(ctx, threadID, in)
	if err != nil {
		return HandoffPreview{}, err
	}
	return plan.Preview, nil
}

// CreateHandoff validates workspace state, creates a sibling thread bound to the target
// agent in the same workspace, and dispatches the handoff prompt & optional history snapshot.
func (e *Engine) CreateHandoff(ctx context.Context, threadID string, in HandoffInput) (Thread, error) {
	plan, err := e.buildHandoffPlan(ctx, threadID, in.PreviewInput())
	if err != nil {
		return Thread{}, err
	}
	if err = plan.Validate(in); err != nil {
		return Thread{}, err
	}
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return Thread{}, fmt.Errorf("engine is closed")
	}
	src := e.findThreadLocked(threadID)
	if src == nil {
		e.mu.Unlock()
		return Thread{}, ErrThreadNotFound
	}
	if e.isWorkspaceBusyForHandoffLocked(src) {
		e.mu.Unlock()
		return Thread{}, ErrHandoffBusy
	}
	locale := cmp.Or(strings.TrimSpace(e.prefs.Locale), "en")
	title := src.DisplayTitle()
	switch plan.Preview.Kind {
	case HandoffKindReview:
		title = i18n.T(locale, "handoff.review") + " · " + title
	case HandoffKindVerify:
		title = i18n.T(locale, "handoff.verify") + " · " + title
	}
	now := time.Now().UTC()
	targetID, _ := ReservedIDs(ctx)
	if targetID == "" {
		targetID = "th-" + randomHex(4)
	}
	target := &Thread{
		ID:            targetID,
		RepoID:        src.RepoID,
		RepoName:      src.RepoName,
		Title:         title,
		Snippet:       "已创建交接会话，准备启动…",
		Branch:        src.Branch,
		BaseBranch:    src.BaseBranch,
		WorktreePath:  src.WorktreePath,
		Workspace:     src.Workspace,
		Status:        "ready",
		UpdatedAt:     now,
		HandoffSource: src.ID,
		HandoffGoal:   HandoffClip(plan.Goal, 8000),
	}
	agents := e.agentsLocked()
	e.mu.Unlock()

	agents.ConfigureThread(target, CreateThreadInput{
		Provider: plan.Preview.TargetProvider, ModelID: &plan.ModelID,
	}, plan.Preview.PermissionMode)
	target.PermissionMode = plan.Preview.PermissionMode

	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return Thread{}, fmt.Errorf("engine is closed")
	}
	srcNow := e.findThreadLocked(threadID)
	if srcNow == nil {
		e.mu.Unlock()
		return Thread{}, ErrThreadNotFound
	}
	if e.isWorkspaceBusyForHandoffLocked(srcNow) {
		e.mu.Unlock()
		return Thread{}, ErrHandoffBusy
	}
	count := len(srcNow.Messages)
	if srcNow.History != nil {
		count += srcNow.History.Count
	}
	if srcNow.Provider != plan.Preview.SourceProvider || srcNow.WorktreePath != plan.sourcePath ||
		srcNow.Branch != plan.Preview.Branch || count != plan.sourceMessages {
		e.mu.Unlock()
		return Thread{}, ErrPreviewChanged
	}
	e.threads = append([]*Thread{target}, e.threads...)
	if err := e.persistLocked(); err != nil {
		e.threads = e.threads[1:]
		e.mu.Unlock()
		return Thread{}, fmt.Errorf("persist handoff thread: %w", err)
	}
	created := cloneThread(target, true)
	e.mu.Unlock()

	e.Events().ThreadCreated(created.ID, &created)

	if _, err := e.SendMessage(ctx, target.ID, SendMessageInput{
		Text:            plan.DisplayNote,
		HandoffPrompt:   plan.Preview.PreviewText,
		HandoffSnapshot: plan.Preview.PreviewSnapshot,
		HandoffFrom:     plan.Preview.SourceProvider,
		HandoffTo:       plan.Preview.TargetProvider,
		AutoHandoff:     plan.AutoNote,
		PermissionMode:  string(plan.Preview.PermissionMode),
	}); err != nil {
		return created, err
	}
	return e.ThreadByID(target.ID)
}
