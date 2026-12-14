package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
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
		e.registerApproval(ev.ThreadID, "", ev.ApprovalID, ev.ToolName, ev.Command)
	case "Stop":
		e.mu.Lock()
		if th := e.findThreadLocked(ev.ThreadID); th != nil {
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
			e.bus.Publish("thread.status", map[string]any{
				"thread_id": thSnap.ID,
				"status":    thSnap.Status,
				"snippet":   thSnap.Snippet,
			})
			if notifier != nil {
				notifier.OnThreadStatusChanged(*thSnap, runCount, pendCount)
			}
		}
	}
}

func (e *Engine) registerApproval(threadID, assistantID, approvalID, toolName, command string) {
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

	e.bus.Publish("approval.requested", apCopy)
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
		e.registerApproval(threadID, assistantID, ev.ApprovalID, ev.ToolLabel, cmd)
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

	var pubKind string
	var pubPayload any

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
			if th.customTitle == "" {
				pubKind = "thread.updated"
				pubPayload = map[string]string{"thread_id": threadID}
			}
		}
	case agent.EventThinking:
		if txt := strings.TrimSpace(ev.Text); txt != "" || ev.ReplaceBlock {
			run.applyReasoning(msg, ev)
			pubKind = "message.thinking"
			pubPayload = map[string]any{"thread_id": threadID, "message_id": assistantID, "text": txt}
		}
	case agent.EventText:
		run.applyText(msg, ev)
		th.Snippet = truncate(strings.TrimSpace(msg.Text), 64)
		pubKind = "message.delta"
		pubPayload = map[string]any{"thread_id": threadID, "message_id": assistantID, "delta": ev.Text}
	case agent.EventQuestions:
		e.applyQuestionLocked(th, msg, ev)
		if len(ev.Questions) > 0 {
			th.Unread = true
			e.persistLocked()
		}
		pubKind = "question.updated"
		pubPayload = map[string]string{"thread_id": threadID}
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
		pubKind = "message.plan"
		pubPayload = map[string]any{"thread_id": threadID, "message_id": assistantID, "plan_steps": steps}
	case agent.EventToolStart, agent.EventToolUpdate, agent.EventToolEnd:
		if tool, ok := run.applyTool(msg, ev); ok {
			switch ev.Kind {
			case agent.EventToolStart:
				th.Snippet = "执行 " + truncate(tool.Label, 48)
				pubKind = "tool.started"
			case agent.EventToolUpdate:
				pubKind = "tool.updated"
			case agent.EventToolEnd:
				pubKind = "tool.finished"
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
		pubKind = "thread.updated"
		pubPayload = map[string]string{"thread_id": threadID}
	case agent.EventStatus:
		label := strings.TrimSpace(ev.Text)
		if ev.StatusKey != "" {
			label = i18n.Tf(e.prefs.Locale, ev.StatusKey, ev.StatusArgs)
		}
		if label != "" {
			run.appendActivity(msg, ToolCall{ID: "status-" + randomHex(6), Kind: "status", Label: label, Output: ev.ToolDetail})
			pubKind = "thread.updated"
			pubPayload = map[string]string{"thread_id": threadID}
		}
	case agent.EventDone:
		run.outcome = ev.Outcome
	case agent.EventError:
		msg.IsStreaming = false
		msg.Questions = nil
		if ev.Err != "" {
			if msg.Text != "" {
				msg.Text += "\n\n"
			}
			msg.Text += "Error: " + ev.Err
		}
		th.Status = "ready"
		th.Snippet = "执行失败: " + truncate(ev.Err, 48)
		pubKind = "thread.error"
		pubPayload = map[string]any{"thread_id": threadID, "error": ev.Err}
	}
	th.UpdatedAt = time.Now().UTC()
	e.mu.Unlock()

	if pubKind != "" {
		e.bus.Publish(pubKind, pubPayload)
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
	delete(e.activeRuns, threadID)
	th := e.findThreadLocked(threadID)
	// A failed or explicitly cancelled turn leaves its follow-ups paused.
	advance := !e.closed && len(th.queue) > 0 && run.outcome == "" && th.Status == "running" && !e.hasPendingApprovalLocked(threadID)
	message := &th.Messages[len(th.Messages)-1]
	if th.Status == "running" || len(message.Questions) > 0 && th.Status == "waiting" && !e.hasPendingApprovalLocked(threadID) {
		th.Status = "ready"
	}
	message.IsStreaming = false
	message.Questions = slices.DeleteFunc(slices.Clone(message.Questions), func(q Questionnaire) bool { return !q.Async || run.outcome != "" || advance })
	th.UpdatedAt = time.Now().UTC()
	if advance {
		next := th.queue[0]
		th.queue = slices.Delete(th.queue, 0, 1)
		_ = e.startTurnLocked(e.closeCtx, th, next.message, next.input, next.attachments)
		return
	}
	if run.outcome != agent.TurnCancelled {
		th.Unread = true
	}
	e.persistThreadMessagesLocked(th)
	e.persistLocked()
	thSnap := cloneThread(th, false)
	runCount, pendCount := e.countsLocked()
	notifier := e.notifier
	e.mu.Unlock()

	// Refresh git diffs asynchronously after turn finishes.
	_, _ = e.RefreshThreadDiffs(e.closeCtx, threadID)

	e.bus.Publish("thread.finished", map[string]any{
		"thread_id": thSnap.ID,
		"status":    thSnap.Status,
		"snippet":   thSnap.Snippet,
	})
	replyText := strings.TrimSpace(message.Text)
	if replyText == "" {
		replyText = strings.TrimSpace(thSnap.Snippet)
	}
	e.firePluginHookAsync(plugin.HookRequest{
		Stage:        plugin.HookOnTurnCompleted,
		RepoID:       thSnap.RepoID,
		RepoName:     thSnap.RepoName,
		ThreadID:     thSnap.ID,
		SessionID:    thSnap.SessionID,
		WorktreePath: thSnap.WorktreePath,
		Branch:       thSnap.Branch,
		Provider:     thSnap.Provider,
		Meta: map[string]any{
			"status": thSnap.Status,
			"reply":  replyText,
		},
	})
	if notifier != nil {
		notifier.OnThreadStatusChanged(thSnap, runCount, pendCount)
	}
}

// =========================================================================
// Preferences Hydration & Atomic Persistence (shared with Desktop MyCode)
// =========================================================================

func (e *Engine) hydrateFromPreferences(p config.Preferences) {
	for _, r := range p.Repos {
		e.repos = append(e.repos, Repo{
			ID:         r.ID,
			Name:       r.Name,
			Path:       r.Path,
			BaseBranch: r.BaseBranch,
			NonGit:     r.NonGit,
			SubRepos:   slices.Clone(r.SubRepos),
			RemoteHost: r.RemoteHost,
			RemoteSlug: r.RemoteSlug,
			AvatarPath: r.AvatarPath,
		})
	}
	for _, st := range p.Threads {
		repoName := st.RepoID
		for _, r := range e.repos {
			if r.ID == st.RepoID {
				repoName = r.Name
				break
			}
		}
		if repoName == "" {
			if st.Workspace == "quick" {
				repoName = "快速对话"
			} else if st.WorktreePath != "" {
				repoName = filepath.Base(st.WorktreePath)
			}
		}

		msgs := make([]Message, 0, len(st.Messages))
		var savedAdd, savedDel int
		var prNumber, prURL string
		for _, sm := range st.Messages {
			role := "assistant"
			if sm.IsUser {
				role = "user"
			}
			var plan []PlanStep
			for i, ps := range sm.Plan {
				plan = append(plan, PlanStep{ID: fmt.Sprintf("step-%d", i+1), Title: ps.Title, Status: ps.Status})
			}
			var tools []ToolCall
			for _, tl := range sm.Tools {
				lbl := firstNonEmptyStr(tl.Label, tl.Summary, tl.Target, tl.Command, tl.Kind)
				tools = append(tools, ToolCall{
					ID:           tl.ID,
					parentID:     tl.ParentID,
					Kind:         tl.Kind,
					Label:        lbl,
					DurationText: tl.Meta,
					Failed:       tl.Failed,
					Output:       tl.Detail,
					TextOffset:   tl.TextOffset,
					Action:       agent.ToolAction(tl.Action),
				})
			}
			var changedFiles []DiffFile
			if len(sm.ChangedFiles) > 0 {
				savedAdd, savedDel = 0, 0
				for _, cf := range sm.ChangedFiles {
					changedFiles = append(changedFiles, DiffFile{
						ID: cf.Path, Name: cf.Name, Path: cf.Path, ChangeKind: cf.ChangeKind,
						Added: cf.Added, Deleted: cf.Deleted,
					})
					savedAdd += cf.Added
					savedDel += cf.Deleted
				}
			}
			if sm.CreatedPR != nil && sm.CreatedPR.Number != "" {
				prNumber = sm.CreatedPR.Number
				prURL = sm.CreatedPR.URL
			}
			msgs = append(msgs, Message{
				ID:                sm.ID,
				Role:              role,
				Text:              sm.Text,
				SentAt:            sm.SentAt,
				FinishedAt:        sm.FinishedAt,
				ChangedFiles:      changedFiles,
				savedQuestions:    sm.Questions,
				ReasoningDuration: sm.ReasoningDuration,
				ReasoningSteps:    slices.Clone(sm.ReasoningSteps),
				PlanSteps:         plan,
				Tools:             tools,
				timelineRecorded:  sm.TimelineRecorded,
			})
		}

		snippet := cleanSnippet(msgs)
		updatedAt := time.Now().UTC()
		if fp := config.ThreadFilePath(e.prefsPath, st.ID); fp != "" {
			if info, statErr := os.Stat(fp); statErr == nil {
				updatedAt = info.ModTime().UTC()
			}
		}
		modelName := firstNonEmptyStr(st.ModelLabel, st.ModelID)
		branchName := st.Branch
		if branchName == "" {
			if st.Workspace == "quick" {
				branchName = "quick"
			} else {
				branchName = firstNonEmptyStr(st.BaseBranch, "main")
			}
		}

		e.threads = append(e.threads, &Thread{
			ID:              st.ID,
			RepoID:          st.RepoID,
			RepoName:        repoName,
			Title:           st.Title,
			customTitle:     st.CustomTitle,
			Snippet:         snippet,
			Branch:          branchName,
			BaseBranch:      firstNonEmptyStr(st.BaseBranch, "main"),
			WorktreePath:    st.WorktreePath,
			Workspace:       st.Workspace,
			Provider:        st.Provider,
			Model:           modelName,
			ModelID:         st.ModelID,
			Effort:          st.Effort,
			serviceTier:     st.ServiceTier,
			pinned:          st.Pinned,
			goal:            st.Goal,
			handoffSource:   st.HandoffSource,
			handoffGoal:     st.HandoffGoal,
			contextWindowID: st.ContextWindowID,
			PermissionMode:  e.savedThreadMode(st),
			SessionID:       st.SessionID,
			Unread:          st.Unread,
			Status:          "ready",
			UpdatedAt:       updatedAt,
			Added:           savedAdd,
			Deleted:         savedDel,
			PRNumber:        prNumber,
			PRURL:           prURL,
			Messages:        msgs,
			reviewNotes:     st.ReviewNotes,
		})
	}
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

func (e *Engine) persistLocked() {
	if e.disablePersist || e.closed || e.prefsPath == "" {
		return
	}
	e.prefs.Repos = make([]config.SavedRepo, 0, len(e.repos))
	for _, r := range e.repos {
		e.prefs.Repos = append(e.prefs.Repos, config.SavedRepo{
			ID:         r.ID,
			Name:       r.Name,
			Path:       r.Path,
			BaseBranch: r.BaseBranch,
			NonGit:     r.NonGit,
			SubRepos:   slices.Clone(r.SubRepos),
			RemoteHost: r.RemoteHost,
			RemoteSlug: r.RemoteSlug,
			AvatarPath: r.AvatarPath,
		})
	}
	e.prefs.Threads = make([]config.SavedThread, 0, len(e.threads))
	for _, t := range e.threads {
		e.prefs.Threads = append(e.prefs.Threads, config.SavedThread{
			ID:              t.ID,
			RepoID:          t.RepoID,
			Title:           t.Title,
			CustomTitle:     t.customTitle,
			Branch:          t.Branch,
			BaseBranch:      t.BaseBranch,
			WorktreePath:    t.WorktreePath,
			Workspace:       t.Workspace,
			Provider:        t.Provider,
			ModelID:         t.ModelID,
			Effort:          t.Effort,
			ServiceTier:     t.serviceTier,
			ModeKey:         string(t.PermissionMode),
			ModelLabel:      t.Model,
			SessionID:       t.SessionID,
			Unread:          t.Unread,
			Pinned:          t.pinned,
			Goal:            t.goal,
			HandoffSource:   t.handoffSource,
			HandoffGoal:     t.handoffGoal,
			ContextWindowID: t.contextWindowID,
			ReviewNotes:     t.reviewNotes,
		})
	}
	_ = config.SaveIndex(e.prefsPath, e.prefs)
}

func (e *Engine) persistThreadMessagesLocked(th *Thread) {
	if e.disablePersist || e.prefsPath == "" || th == nil {
		return
	}
	saved := make([]config.SavedMessage, 0, len(th.Messages))
	for _, m := range th.Messages {
		var plan []config.SavedPlanStep
		for _, ps := range m.PlanSteps {
			plan = append(plan, config.SavedPlanStep{Title: ps.Title, Status: ps.Status})
		}
		var tools []config.SavedToolItem
		for _, tl := range m.Tools {
			tools = append(tools, config.SavedToolItem{
				ID:         tl.ID,
				ParentID:   tl.parentID,
				Kind:       tl.Kind,
				Label:      tl.Label,
				Meta:       tl.DurationText,
				Detail:     tl.Output,
				Failed:     tl.Failed,
				TextOffset: tl.TextOffset,
				Action:     string(tl.Action),
			})
		}
		// Headless hosts can load and rewrite transcripts created by the desktop.
		var changedFiles []config.SavedChangedFile
		for _, file := range m.ChangedFiles {
			changedFiles = append(changedFiles, config.SavedChangedFile{
				Name: file.Name, Path: file.Path, ChangeKind: file.ChangeKind,
				Added: file.Added, Deleted: file.Deleted,
			})
		}
		var sentAt, finishedAt time.Time
		if !m.SentAt.IsZero() {
			sentAt = m.SentAt.UTC()
		}
		if !m.FinishedAt.IsZero() {
			finishedAt = m.FinishedAt.UTC()
		}
		saved = append(saved, config.SavedMessage{
			ID:                m.ID,
			IsUser:            m.Role == "user",
			Text:              m.Text,
			SentAt:            sentAt,
			FinishedAt:        finishedAt,
			ChangedFiles:      changedFiles,
			Questions:         m.savedQuestions,
			ReasoningDuration: m.ReasoningDuration,
			ReasoningSteps:    slices.Clone(m.ReasoningSteps),
			Plan:              plan,
			Tools:             tools,
			TimelineRecorded:  m.timelineRecorded,
		})
	}
	_ = config.SaveThreadMessages(e.prefsPath, th.ID, saved)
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
	if t.customTitle != "" {
		cp.Title = t.customTitle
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

func NormalizeProvider(raw string) agent.Provider {
	norm := strings.ToLower(strings.TrimSpace(raw))
	switch norm {
	case "", "claude":
		return agent.ProviderClaude
	case "codex":
		return agent.ProviderCodex
	case "antigravity", "agy":
		return agent.ProviderAntigravity
	case "opencode":
		return agent.ProviderOpenCode
	case "hermes":
		return agent.ProviderHermes
	case "zcode":
		return agent.ProviderZCode
	case "pi":
		return agent.ProviderPi
	case "grok":
		return agent.ProviderGrok
	case "mimocode", "mimo":
		return agent.ProviderMiMoCode
	case "kimi", "kimi-code", "kimicode":
		return agent.ProviderKimi
	case "dsh", "deepseek", "deepseek-harness":
		return agent.ProviderDSH
	case "droid", "factory", "factory-droid", "factorydroid":
		return agent.ProviderDroid
	case "ohmypi", "oh-my-pi", "oh my pi", "omp":
		return agent.ProviderOhMyPi
	case "codebuddy", "codebuddy-code", "cbc":
		return agent.ProviderCodeBuddy
	case "cursor", "cursor-agent", "cursor agent":
		return agent.ProviderCursor
	case "copilot", "github copilot", "github copilot cli", "github-copilot":
		return agent.ProviderCopilot
	case "qwen", "qwen code", "qwen-code", "qwencode":
		return agent.ProviderQwen
	case "kiro", "kiro-cli", "kiro cli":
		return agent.ProviderKiro
	case "cline":
		return agent.ProviderCline
	default:
		return agent.Provider(norm)
	}
}

func ParsePermissionMode(raw string) agent.PermissionMode {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "auto_edit", "autoedit", "auto":
		return agent.ModeAuto
	case "plan_only", "plan":
		return agent.ModePlan
	case "ask":
		return agent.ModeAsk
	default:
		return agent.PermissionMode(strings.TrimSpace(raw))
	}
}

func (e *Engine) savedThreadMode(thread config.SavedThread) agent.PermissionMode {
	provider := NormalizeProvider(thread.Provider)
	if thread.ModeKey != "" {
		return e.registryLocked().NormalizePermissionMode(provider, agent.PermissionMode(thread.ModeKey))
	}
	return agent.PermissionModeFromLegacyInt(provider, thread.Mode)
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
