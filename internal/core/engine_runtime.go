package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/contract/plugin"
	"mycode/internal/i18n"
	"mycode/internal/storage"
)

// =========================================================================
// Internal Event & Hook Wiring
// =========================================================================

func (e *Engine) handleHookEvent(ev agent.HookEvent) {
	switch ev.EventName {
	case "PreToolUse":
		if res := e.EvaluatePreToolUse(e.closeCtx, ev); !res.Allowed {
			return
		}
		e.registerApproval(ev.ThreadID, "", ev.ApprovalID, "", ev.ToolName, ev.Command)
	case "Stop":
		e.mu.Lock()
		// Stop hooks may arrive before the active stream's final usage frame.
		if e.activeRuns[ev.ThreadID] != nil {
			e.mu.Unlock()
			return
		}
		if th := e.findThreadLocked(ev.ThreadID); th != nil {
			if n := len(th.Messages); n > 0 && th.Status == "ready" && th.Messages[n-1].Execution.ID != "" && !th.Messages[n-1].FinishedAt.IsZero() {
				e.mu.Unlock()
				return
			}
			th.Status = "ready"
			if ev.Message != "" {
				th.Snippet = ev.Message
			}
			th.UpdatedAt = time.Now().UTC()
		}
		runCount, pendCount := e.countsLocked()
		notifier := e.notifier
		thSnap := e.findThreadSnapshotLocked(ev.ThreadID)
		e.mu.Unlock()
		if thSnap != nil {
			e.Events().Status(thSnap.ID, thSnap.Status, thSnap.Snippet)
			if notifier != nil {
				notifier.OnThreadStatusChanged(*thSnap, runCount, pendCount)
			}
		}
	}
}

func (e *Engine) registerApproval(threadID, assistantID, approvalID, toolID, toolName, command string) {
	if approvalID == "" {
		approvalID = "appr-" + randomHex(4)
	}
	if toolName == "" {
		toolName = "PreToolUse"
	}

	e.mu.Lock()
	if run := e.activeRuns[threadID]; assistantID != "" && (run == nil || run.messageID != assistantID) {
		e.mu.Unlock()
		return
	}
	th := e.findThreadLocked(threadID)
	repoName, branch, relPath, provider := "mycode", "main", ".", "claude"
	if th != nil {
		repoName = th.RepoName
		branch = th.Branch
		provider = th.Provider
		if th.WorktreePath != "" {
			relPath = filepath.Base(th.WorktreePath)
		}
		th.Status = "waiting"
		if n := len(th.Messages); n > 0 && th.Messages[n-1].IsStreaming {
			msg := &th.Messages[n-1]
			msg.pendingApprovals = append(slices.Clip(msg.pendingApprovals), MessageApproval{ID: approvalID, ToolID: toolID})
		}
		e.reportWorkflowLocked(th)
		th.Unread = true
		th.Snippet = "等待批准 " + truncate(command, 36)
		th.UpdatedAt = time.Now().UTC()
		e.persistLocked()
	}

	ap := &Approval{
		ID:                   approvalID,
		ThreadID:             threadID,
		RepoName:             repoName,
		Branch:               branch,
		WorktreeRelativePath: relPath,
		Provider:             provider,
		ToolName:             toolName,
		Command:              command,
		CreatedAt:            time.Now().UTC(),
	}
	e.approvals = append([]*Approval{ap}, e.approvals...)
	runCount, pendCount := e.countsLocked()
	notifier := e.notifier
	apCopy := *ap
	e.mu.Unlock()

	e.Events().AgentChange(threadID, agent.EventApproval, apCopy)
	if notifier != nil {
		notifier.OnApprovalRequested(apCopy, runCount, pendCount)
	}
}

func (e *Engine) applyAgentEvent(threadID, assistantID string, ev agent.Event) {
	if ev.Kind == agent.EventApproval {
		cmd := ev.ToolCommand
		if cmd == "" {
			cmd = ev.ApprovalHeadline
		}
		e.registerApproval(threadID, assistantID, ev.ApprovalID, ev.ToolID, ev.ToolLabel, cmd)
		return
	}

	e.mu.Lock()
	run := e.activeRuns[threadID]
	if run == nil || run.messageID != assistantID {
		e.mu.Unlock()
		return
	}
	th := e.findThreadLocked(threadID)
	msg := &th.Messages[len(th.Messages)-1]

	var pubPayload any
	// Retry notices are live until recovery, an explicit Pi result, or failure.
	if run.retryID != "" {
		failed := ev.Kind == agent.EventError || ev.StatusKey == "pi.status.retryFailed"
		if failed || ev.StatusKey == "pi.status.retryRecovered" || !run.retryNeedsResult && (ev.Kind == agent.EventText || ev.Kind == agent.EventThinking || ev.Kind == agent.EventToolStart || ev.Kind == agent.EventTurnCompleted) {
			for j := range msg.Tools {
				if msg.Tools[j].ID == run.retryID {
					msg.Tools[j].IsRunning = false
					msg.Tools[j].Failed = failed
					if !failed {
						msg.Tools[j].Label = i18n.T(e.prefs.Locale, "chat.retryRecovered")
					}
					break
				}
			}
			run.retryID = ""
		}
	}

	switch ev.Kind {
	case agent.EventSession:
		if ev.SessionID != "" && th.SessionID != ev.SessionID {
			th.SessionID = ev.SessionID
			e.persistLocked()
		}
	case agent.EventSessionInfo:
		if title := ev.TitleForSession(th.SessionID); title != "" && title != th.Title {
			th.Title = title
			e.persistLocked()
			if th.CustomTitle == "" {
				pubPayload = map[string]string{"thread_id": threadID}
			}
		}
	case agent.EventThinking:
		if txt := strings.TrimSpace(ev.Text); txt != "" || ev.ReplaceBlock || ev.SummaryID != "" {
			now := time.Now().UTC()
			if msg.FirstTokenAt.IsZero() {
				msg.FirstTokenAt = now
			}
			if msg.StepFirstTokenAt.IsZero() {
				msg.StepFirstTokenAt = now
			}
			run.applyReasoning(msg, ev)
			pubPayload = map[string]any{"thread_id": threadID, "message_id": assistantID, "text": txt}
		}
	case agent.EventText:
		now := time.Now().UTC()
		if ev.Text != "" {
			if msg.FirstTokenAt.IsZero() {
				msg.FirstTokenAt = now
			}
			if msg.StepFirstTokenAt.IsZero() {
				msg.StepFirstTokenAt = now
			}
		}
		run.applyText(msg, ev)
		th.Snippet = truncate(strings.TrimSpace(msg.Text), 64)
		pubPayload = map[string]any{"thread_id": threadID, "message_id": assistantID, "delta": ev.Text}
	case agent.EventUsage:
		if ev.Usage != nil {
			ApplyUsageStats(msg, th, ev.Usage, time.Now().UTC())
		}
	case agent.EventQuestions:
		e.applyQuestionLocked(th, msg, ev)
		if len(ev.Questions) > 0 {
			th.Unread = true
			e.persistLocked()
		}
		pubPayload = map[string]string{"thread_id": threadID}
	case agent.EventSuggestions:
		if len(ev.Suggestions) > 0 {
			run.suggestions = slices.Clone(ev.Suggestions[:min(len(ev.Suggestions), 12)])
		}
	case agent.EventPlan:
		steps := make([]PlanStep, 0, len(ev.PlanSteps))
		for i, st := range ev.PlanSteps {
			steps = append(steps, PlanStep{
				ID:     fmt.Sprintf("step-%d", i+1),
				Title:  st.Title,
				Status: st.Status,
			})
		}
		msg.PlanSteps = steps
		pubPayload = map[string]any{"thread_id": threadID, "message_id": assistantID, "plan_steps": steps}
	case agent.EventToolStart, agent.EventToolUpdate, agent.EventToolEnd:
		if tool, ok := run.applyTool(msg, ev); ok {
			switch ev.Kind {
			case agent.EventToolStart:
				th.Snippet = "执行 " + truncate(tool.Label, 48)
			case agent.EventToolEnd:
				e.firePluginHookWithManager(e.plugins, plugin.HookRequest{
					Stage:        plugin.HookPostToolUse,
					RepoID:       th.RepoID,
					RepoName:     th.RepoName,
					ThreadID:     threadID,
					SessionID:    th.SessionID,
					WorktreePath: th.WorktreePath,
					Branch:       th.Branch,
					Provider:     th.Provider,
					ToolName:     tool.Label,
					ToolCommand:  ev.ToolCommand,
					ToolOutput:   ev.ToolDetail,
				})
			}
			pubPayload = map[string]any{"thread_id": threadID, "message_id": assistantID, "tool": tool}
		}
	case agent.EventToolDiscard:
		msg.Tools = slices.DeleteFunc(msg.Tools, func(tool ToolCall) bool { return tool.ID == ev.ToolID })
		pubPayload = map[string]string{"thread_id": threadID}
	case agent.EventStatus:
		label := strings.TrimSpace(ev.Text)
		if ev.StatusKey != "" {
			label = i18n.Tf(e.prefs.Locale, ev.StatusKey, ev.StatusArgs)
		}
		if label != "" {
			notice := ToolCall{ID: "status-" + randomHex(6), Kind: "status", Label: label, Output: ev.ToolDetail}
			switch ev.StatusKey {
			case "pi.status.retry", "chat.retrying", "chat.rateRetry", "chat.retryDelay":
				notice.Retry, notice.IsRunning = true, true
				if run.retryID != "" {
					for j := range msg.Tools {
						if msg.Tools[j].ID == run.retryID {
							msg.Tools[j].IsRunning = false
							break
						}
					}
				}
				run.retryID, run.retryNeedsResult = notice.ID, ev.StatusKey == "pi.status.retry"
			}
			run.appendActivity(msg, notice)
			pubPayload = map[string]string{"thread_id": threadID}
		}
	case agent.EventDone:
		run.outcome = TurnOutcome(run.outcome, ev)
	case agent.EventError, agent.EventGoalFallback:
		run.outcome = TurnOutcome(run.outcome, ev)
		msg.Outcome = string(run.outcome)
		msg.IsStreaming = false
		msg.Questions = nil
		if errText := strings.TrimSpace(ev.Err); errText != "" {
			formatted := i18n.Tf(e.prefs.Locale, "toast.agentError", map[string]any{"err": errText})
			if strings.TrimSpace(formatted) == "" || formatted == "toast.agentError" {
				formatted = "Agent error: " + errText
			}
			if !strings.HasSuffix(strings.TrimSpace(msg.Text), formatted) {
				if msg.Text != "" {
					msg.Text += "\n\n"
				}
				msg.Text += formatted
			}
		}
		th.Snippet = "执行失败: " + truncate(ev.Err, 48)
		pubPayload = map[string]any{"thread_id": threadID, "error": ev.Err}
	}
	if ev.Kind == agent.EventUsage || ev.Kind == agent.EventQuestions {
		e.reportWorkflowLocked(th)
	}
	th.UpdatedAt = time.Now().UTC()
	e.mu.Unlock()

	if pubPayload != nil {
		e.Events().AgentChange(threadID, ev.Kind, pubPayload)
	}
}

func (e *Engine) finishTurn(threadID string, run *activeRun) {
	e.mu.Lock()
	if e.activeRuns[threadID] != run {
		e.mu.Unlock()
		// A stopped run may have made edits before its process exited.
		_, _ = e.RefreshThreadDiffs(e.closeCtx, threadID)
		return
	}
	th := e.findThreadLocked(threadID)
	state := e.taskStateLocked(th)
	state.Outcome = run.outcome
	state.Outcome = run.workflow.Outcome(state)
	result := state.Finish(false)
	delete(e.activeRuns, threadID)
	e.expireApprovalsLocked(threadID)
	if result.Pause {
		th.pauseQueue()
	}
	th.Status = result.Status.Wire()
	message := &th.Messages[len(th.Messages)-1]
	message.IsStreaming = false
	now := time.Now().UTC()
	message.FinishedAt = now
	message.Outcome = string(result.Outcome)
	message.pendingApprovals = nil
	for j := range message.Tools {
		if t := &message.Tools[j]; t.IsRunning {
			t.IsRunning = false
			t.DurationText = "stopped"
		}
	}
	PopulateUsageTiming(message, th, now)
	if strings.TrimSpace(message.WorkDuration) == "" {
		start := message.StartedAt
		if start.IsZero() {
			start = th.StartedAt
		}
		var dur time.Duration
		if !start.IsZero() && now.After(start) {
			dur = now.Sub(start)
		} else if message.Usage != nil && message.Usage.DurationMs > 0 {
			dur = time.Duration(message.Usage.DurationMs) * time.Millisecond
		}
		if dur > 0 {
			sec := max(1, int(dur.Seconds()))
			if sec >= 3600 {
				message.WorkDuration = fmt.Sprintf("%dh %dm %ds", sec/3600, (sec%3600)/60, sec%60)
			} else if sec >= 60 {
				message.WorkDuration = fmt.Sprintf("%dm %ds", sec/60, sec%60)
			} else {
				message.WorkDuration = fmt.Sprintf("%ds", sec)
			}
		}
	}
	message.Questions = slices.DeleteFunc(slices.Clone(message.Questions), func(q Questionnaire) bool { return !q.Async || result.Outcome != "" || result.Advance })
	th.UpdatedAt = now
	th.LastActiveUnix = now.Unix()
	report := th.turnReport(*message, run)
	if result.Outcome == "" && !report.WorkflowNode && !state.Question && !state.Approval && !state.Queued &&
		len(th.Messages) >= 2 && message.Role == "assistant" && len(message.Questions) == 0 {
		if _, pending := textQuestionMessage(th); !pending {
			request := th.Messages[len(th.Messages)-2].Text
			answer := message.Text
			if th.Provider == string(agent.ProviderCodex) && strings.Contains(answer, "::") {
				answer, _ = agent.ExtractCodexDirectives(answer)
			}
			th.NextPrompt = SelectNextPrompt(message.ID, report.RunID, e.prefs.Locale, request, answer, message.PlanSteps, run.suggestions)
		}
	}
	// Keep the final answer separate from presentation snippets and errors.
	run.workflow.Finish(result.Outcome, message.Text, message.Usage, message.UsageSteps, false)
	if result.Unread {
		th.Unread = true
	}
	if result.Advance {
		// The next reservation checkpoints this completion and the dequeue
		// atomically. Publish before the next start, without a runnable gap.
		e.completeLocked(report)
		next := th.queue[0]
		th.queue = slices.Delete(th.queue, 0, 1)
		_ = e.startTurnLocked(e.closeCtx, th, next.message, next.input, next.attachments, 0)
		return
	}
	e.persistThreadMessagesLocked(th)
	e.completeLocked(report)
	thSnap := cloneThread(th, false)
	runCount, pendCount := e.countsLocked()
	notifier := e.notifier
	e.mu.Unlock()

	_, _ = e.RefreshThreadDiffs(e.closeCtx, threadID)
	if notifier != nil {
		notifier.OnThreadStatusChanged(thSnap, runCount, pendCount)
	}
}

func (th *Thread) turnReport(m Message, run *activeRun) TurnReport {
	reply := strings.TrimSpace(m.Text)
	if reply == "" {
		reply = th.Snippet
	}
	return TurnReport{WorkflowNode: run.workflow != nil, ThreadID: th.ID, RunID: m.Execution.ID, SessionID: th.SessionID, RepoID: th.RepoID, RepoName: th.RepoName,
		WorktreePath: th.WorktreePath, Branch: th.Branch, Provider: th.Provider, Model: th.Model, Title: th.DisplayTitle(),
		SidebarGroup: th.SidebarGroup, SourcePlugin: th.SourcePlugin, PersonaEntityID: th.PersonaEntityID,
		Status: th.Status, Snippet: th.Snippet, Reply: reply, Outcome: agent.TurnOutcome(m.Outcome)}
}

func (e *Engine) completeLocked(report TurnReport) {
	FinishReview(&e.bgWG, e.prefsPath, report, report.Reply != "", e.Events())
	e.Events().Finish(report)
	if e.plugins != nil {
		e.firePluginHookWithManager(e.plugins, report.Hook())
	}
}

// =========================================================================
// Preferences Hydration & Atomic Persistence (shared with Desktop MyCode)
// =========================================================================

func (e *Engine) hydrateFromPreferences(p config.Preferences) {
	repos, threads := HydratePreferences(p, e.prefsPath, e.registryLocked())
	e.workspace = WorkspaceService{repos: repos}
	for _, th := range threads {
		th.checkpointPrefix = max(0, len(th.Messages)-1)
	}
	e.threads = append(e.threads, threads...)
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func cleanSnippet(msgs []Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		txt := strings.TrimSpace(msgs[i].Text)
		if txt == "" {
			if len(msgs[i].Tools) > 0 {
				return truncate(msgs[i].Tools[len(msgs[i].Tools)-1].Label, 64)
			}
			continue
		}
		txt = strings.ReplaceAll(txt, "\r\n", " ")
		txt = strings.ReplaceAll(txt, "\n", " ")
		txt = strings.TrimLeft(txt, "#*>- ")
		fields := strings.Fields(txt)
		if len(fields) > 0 {
			return truncate(strings.Join(fields, " "), 64)
		}
	}
	return "已完成"
}

func (e *Engine) persistLocked() error {
	if e.disablePersist || e.closed || e.prefsPath == "" {
		return nil
	}
	reg := e.registryLocked()
	e.prefs.Repos = make([]config.SavedRepo, 0, len(e.workspace.repos))
	for _, r := range e.workspace.repos {
		e.prefs.Repos = append(e.prefs.Repos, ExportSavedRepo(r))
	}
	e.prefs.Threads = make([]config.SavedThread, 0, len(e.threads))
	for _, t := range e.threads {
		index := ExportSavedThread(t, reg)
		if _, dirty := e.pendingTranscripts[t.ID]; dirty && t.checkpointPrefix > 0 {
			start := t.checkpointPrefix
			if t.History != nil {
				start += t.History.Count
			}
			index.History = &config.DeferredHistory{Count: start}
		}
		e.prefs.Threads = append(e.prefs.Threads, index)
	}
	if e.workspaceWriter == nil {
		e.workspaceWriter = NewWorkspaceWriter(e.prefsPath, e.prefs.WorkspaceRevision)
	}
	err := e.workspaceWriter.Commit(e.prefs, e.pendingTranscripts)
	e.persistErr = err
	if err == nil {
		for _, t := range e.threads {
			if rows, ok := e.pendingTranscripts[t.ID]; ok {
				t.checkpointPrefix = max(0, t.checkpointPrefix+len(rows)-1)
			}
		}
		e.pendingTranscripts = nil
	}
	if err != nil {
		log.Printf("workspace save: %v", err)
		e.PublishSaveError(err)
	}
	return err
}

// PublishSaveError deliberately omits file paths and database error details.
func (e *Engine) PublishSaveError(err error) {
	if err == nil || e.bus == nil {
		return
	}
	e.Events().Publish("workspace.save_failed", nil)
}

func (e *Engine) persistThreadMessagesLocked(th *Thread) {
	e.stageThreadLocked(th)
	e.persistLocked()
}

func (e *Engine) stageThreadLocked(th *Thread) {
	if e.disablePersist || e.prefsPath == "" || th == nil {
		return
	}
	if e.pendingTranscripts == nil {
		e.pendingTranscripts = storage.Transcripts{}
	}
	// The headless engine modifies the current reply or appends a turn.
	// Keep the old boundary until commit so retries include the entire edit.
	if th.checkpointPrefix >= len(th.Messages) {
		th.checkpointPrefix = 0
	}
	if len(th.Messages) == 0 {
		e.pendingTranscripts[th.ID] = nil
		return
	}
	e.pendingTranscripts[th.ID] = exportMessagesFrom(th, th.checkpointPrefix)
}

func cloneIntPtr(v *int) *int {
	if v == nil {
		return nil
	}
	cp := *v
	return &cp
}

func cloneSavedAgentRun(in *config.SavedAgentRun) *config.SavedAgentRun {
	if in == nil {
		return nil
	}
	cp := *in
	cp.Request = slices.Clone(in.Request)
	return &cp
}

func cloneSavedTurnRecovery(in *config.SavedTurnRecovery) *config.SavedTurnRecovery {
	if in == nil {
		return nil
	}
	cp := *in
	cp.Images = slices.Clone(in.Images)
	cp.Files = slices.Clone(in.Files)
	return &cp
}

func (e *Engine) findThreadLocked(id string) *Thread {
	for _, t := range e.threads {
		if t.ID == id {
			return t
		}
	}
	return nil
}

func (e *Engine) findThreadSnapshotLocked(id string) *Thread {
	if t := e.findThreadLocked(id); t != nil {
		c := cloneThread(t, false)
		return &c
	}
	return nil
}

func (e *Engine) countsLocked() (running int, pending int) {
	for _, t := range e.threads {
		if t.Status == "running" || t.Status == "waiting" {
			running++
		}
	}
	for _, a := range e.approvals {
		if a.Decision == "" {
			pending++
		}
	}
	return running, pending
}

func cloneThread(t *Thread, includeFull bool) Thread {
	cp := *t
	if t.CustomTitle != "" {
		cp.Title = t.CustomTitle
	}
	cp.queue = nil
	cp.CanManageQueue = true
	// An empty array lets clients clear cached queues and distinguish older hosts.
	cp.QueuedMessages = make([]Message, 0, len(t.queue))
	for _, queued := range t.queue {
		cp.QueuedMessages = append(cp.QueuedMessages, queued.message)
	}
	if includeFull {
		cp.Messages = slices.Clone(t.Messages)
		for i := range cp.Messages {
			presentMessage(&cp.Messages[i])
		}
		cp.Diffs = slices.Clone(t.Diffs)
	} else {
		cp.Messages = nil
		// Keep lightweight file metadata without full line arrays in global snapshots.
		if len(t.Diffs) > 0 {
			cp.Diffs = make([]DiffFile, len(t.Diffs))
			for i, d := range t.Diffs {
				d.Lines = nil
				cp.Diffs[i] = d
			}
		}
	}
	return cp
}

// CreatePRViaGH creates a GitHub pull request using the local `gh` CLI.
func CreatePRViaGH(ctx context.Context, worktreePath, baseBranch, title, body string) (PRResult, error) {
	args := []string{"pr", "create", "--base", baseBranch, "--title", title}
	if strings.TrimSpace(body) != "" {
		args = append(args, "--body", body)
	} else {
		args = append(args, "--fill")
	}
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Dir = worktreePath
	out, err := cmd.CombinedOutput()
	if err != nil {
		return PRResult{}, fmt.Errorf("gh pr create failed: %s (%w)", strings.TrimSpace(string(out)), err)
	}
	urlStr := strings.TrimSpace(string(out))
	num := "#1"
	if idx := strings.LastIndex(urlStr, "/pull/"); idx >= 0 {
		num = "#" + strings.TrimSpace(urlStr[idx+len("/pull/"):])
	}
	return PRResult{Number: num, URL: urlStr}, nil
}

func normalizeDecision(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "always", "always_allowed", "alwaysallowed":
		return "always_allowed"
	case "deny", "denied":
		return "denied"
	default:
		return "approved"
	}
}

var slugCleanRe = regexp.MustCompile(`[^a-z0-9]+`)

func shortSlug(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = slugCleanRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if len(s) > 24 {
		s = strings.Trim(s[:24], "-")
	}
	return s
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func truncate(s string, maxRunes int) string {
	if len(s) <= maxRunes {
		return s
	}
	rs := []rune(s)
	if len(rs) <= maxRunes {
		return s
	}
	return string(rs[:maxRunes]) + "…"
}

func expandHomeDir(p string) string {
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}
