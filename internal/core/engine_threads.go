package core

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"mycode/internal/agent"
	"mycode/internal/contract/plugin"
	"mycode/internal/git"
	"mycode/internal/storage"
)

// ThreadByID returns a full copy of thread id including full message transcript and diff metadata.
func (e *Engine) ThreadByID(id string) (Thread, error) {
	return e.ThreadPage(e.closeCtx, id, 0, "")
}

func (e *Engine) threadDetailLocked(t *Thread) Thread {
	snapshot := cloneThread(t, true)
	if e.activeRuns[t.ID] == nil {
		if message, ok := textQuestionMessage(t); ok {
			presentMessage(&message)
			snapshot.Messages[len(snapshot.Messages)-1] = message
		}
	}
	return snapshot
}

func (e *Engine) threadSnapshot(id string) (Thread, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if t := e.findThreadLocked(id); t != nil {
		return e.threadDetailLocked(t), nil
	}
	return Thread{}, ErrThreadNotFound
}

// CreateThread creates a new task thread (with an isolated Git worktree when requested),
// persists it, and launches the initial agent turn when Prompt is non-empty.
func (e *Engine) CreateThread(ctx context.Context, in CreateThreadInput) (Thread, error) {
	th, err := e.PrepareThread(ctx, in, ThreadDefaults{})
	if err != nil {
		return Thread{}, err
	}
	th.ID = "th-" + randomHex(4)
	th.Snippet = "已创建工作区，准备启动…"
	prompt := strings.TrimSpace(in.Prompt)

	e.mu.Lock()
	e.threads = append([]*Thread{th}, e.threads...)
	if err := e.persistLocked(); !storage.Committed(err) {
		e.threads = e.threads[1:]
		e.mu.Unlock()
		return Thread{}, fmt.Errorf("persist new session: %w", err)
	}
	created := cloneThread(th, true)
	e.mu.Unlock()

	e.bus.Publish("thread.created", created)

	if prompt != "" || len(in.Mentions) > 0 || len(in.QuotedFiles) > 0 {
		if _, err := e.SendMessage(ctx, th.ID, SendMessageInput{
			Text:        prompt,
			QuotedFiles: in.QuotedFiles,
			Mentions:    in.Mentions,
		}); err != nil {
			return created, err
		}
		return e.ThreadByID(th.ID)
	}
	return created, nil
}

// SendMessage appends a user turn and starts a streaming agent run in the background.
func (e *Engine) SendMessage(ctx context.Context, threadID string, in SendMessageInput) (Message, error) {
	return e.sendMessage(ctx, threadID, in, "", AnswerQuestionInput{})
}

func (e *Engine) sendMessage(ctx context.Context, threadID string, in SendMessageInput, questionID string, answer AnswerQuestionInput) (Message, error) {
	text := strings.TrimSpace(in.Text)
	if text == "" && questionID == "" && len(in.Attachments) == 0 && len(in.Mentions) == 0 && len(in.QuotedFiles) == 0 {
		return Message{}, errors.New("message text is required")
	}

	if questionID == "" && (text != "" || len(in.Mentions) > 0) {
		e.mu.RLock()
		thSnap := e.findThreadLocked(threadID)
		if thSnap != nil && thSnap.hasDesktopRun() {
			e.mu.RUnlock()
			return Message{}, ErrDesktopRunPending
		}
		if thSnap != nil && in.RetryOf != "" && (e.activeRuns[threadID] != nil || ValidateRetry(thSnap, in.RetryOf) != nil) {
			e.mu.RUnlock()
			return Message{}, ErrInvalidRetry
		}
		worktreePath := ""
		hookReq := plugin.HookRequest{
			Stage:    plugin.HookPrePrompt,
			ThreadID: threadID,
			Prompt:   text,
		}
		if thSnap != nil {
			worktreePath = thSnap.WorktreePath
			hookReq.RepoID = thSnap.RepoID
			hookReq.RepoName = thSnap.RepoName
			hookReq.WorktreePath = thSnap.WorktreePath
			hookReq.Branch = thSnap.Branch
			hookReq.BaseBranch = thSnap.BaseBranch
			hookReq.Provider = thSnap.Provider
			hookReq.SessionID = thSnap.SessionID
		}
		e.mu.RUnlock()

		if text != "" {
			rewritten, handledOnly, cmdErr := e.ApplyPluginComposerCommand(ctx, threadID, worktreePath, text)
			if cmdErr != nil {
				return Message{}, cmdErr
			}
			if handledOnly {
				return Message{
					ID:     "msg-" + randomHex(4),
					Role:   "user",
					Text:   text,
					SentAt: time.Now().UTC(),
				}, nil
			}
			if rewritten != text {
				text = rewritten
				in.Text = text
				hookReq.Prompt = text
			}
		}

		if text != "" {
			mutated, allowed, reason := e.EvaluatePrePrompt(ctx, hookReq)
			if !allowed {
				return Message{}, errors.New(reason)
			}
			if mutated != text {
				text = mutated
				in.Text = text
			}
		}

		in.Mentions = e.ResolveMentions(ctx, threadID, worktreePath, text, in.Mentions)
		if text == "" && len(in.Mentions) > 0 {
			text = FormatMentionTokens(in.Mentions)
			in.Text = text
		}
	}

	root := AttachmentCacheDir()
	if e.prefsPath != "" {
		root = filepath.Join(filepath.Dir(e.prefsPath), "attachments")
	}
	attachments, cleanup, err := StageAttachments(root, in.Attachments)
	if err != nil {
		return Message{}, err
	}
	accepted := false
	defer func() {
		if !accepted {
			cleanup()
		}
	}()

	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return Message{}, errors.New("engine is closed")
	}
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return Message{}, ErrThreadNotFound
	}
	if th.hasDesktopRun() {
		e.mu.Unlock()
		return Message{}, ErrDesktopRunPending
	}
	if in.RetryOf != "" && (e.activeRuns[threadID] != nil || ValidateRetry(th, in.RetryOf) != nil) {
		e.mu.Unlock()
		return Message{}, ErrInvalidRetry
	}
	if e.removingWorktrees[filepath.Clean(th.WorktreePath)] {
		e.mu.Unlock()
		return Message{}, ErrWorktreeBusy
	}
	if strings.HasSuffix(questionID, "-async") && len(th.Messages) > 0 {
		text, err = th.Messages[len(th.Messages)-1].takeAsyncAnswer(questionID, answer)
		if err != nil {
			e.mu.Unlock()
			return Message{}, err
		}
		if answer.Cancel {
			e.mu.Unlock()
			e.bus.Publish("question.resolved", map[string]string{"thread_id": threadID})
			return Message{}, nil
		}
		in.Text = text
	} else if questionID != "" {
		message, ok := textQuestionMessage(th)
		if !ok || e.activeRuns[threadID] != nil || message.Questions[0].ID != questionID {
			e.mu.Unlock()
			return Message{}, ErrQuestionClosed
		}
		question := message.Questions[0]
		if !answer.Validate(question.Items, false) {
			e.mu.Unlock()
			return Message{}, ErrQuestionAnswer
		}
		text = agent.FormatQuestionReply(question.Items, answer.Answers, "Other")
	} else if len(th.Messages) > 0 && th.Messages[len(th.Messages)-1].hasPendingQuestion() {
		e.mu.Unlock()
		return Message{}, ErrQuestionPending
	}

	userMsg := Message{
		ID:              "msg-" + randomHex(4),
		Role:            "user",
		Text:            text,
		SentAt:          time.Now().UTC(),
		AttachedSummary: strings.TrimSpace(in.AttachedSummary),
	}
	for _, attachment := range attachments {
		if attachment.IsImage {
			userMsg.ImageFiles = append(userMsg.ImageFiles, attachment.Path)
		}
	}
	// Keep only staged paths in the queue so accepted uploads survive the request.
	accepted = true
	in.Attachments = nil
	if e.activeRuns[threadID] != nil {
		wasUnread := th.Unread
		th.Unread = false
		in.QuotedFiles = slices.Clone(in.QuotedFiles)
		in.Mentions = slices.Clone(in.Mentions)
		next := append(th.queue, queuedMessage{message: userMsg, input: in, attachments: attachments})
		if err := e.replaceQueueLocked(th, next); err != nil {
			th.Unread = wasUnread
			accepted = false
			e.mu.Unlock()
			return Message{}, err
		}
		e.mu.Unlock()
		e.bus.Publish("thread.queue", map[string]string{"thread_id": threadID})
		return userMsg, nil
	}
	err = e.startTurnLocked(ctx, th, userMsg, in, attachments, -1)
	if errors.Is(err, errTurnNotSaved) {
		accepted = false
		return Message{}, err
	}
	return userMsg, err
}

var errTurnNotSaved = errors.New("could not persist turn")

// startTurnLocked reserves the turn before releasing e.mu so concurrent sends queue behind it.
func (e *Engine) startTurnLocked(ctx context.Context, th *Thread, userMsg Message, in SendMessageInput, attachments []StagedAttachment, queueIndex int) error {
	before := *th
	th.Unread = false
	paused := userMsg.QueuePaused
	userMsg.QueuePaused = false
	var questions []Questionnaire
	threadID := th.ID
	assistantID := "msg-" + randomHex(4)
	now := time.Now().UTC()
	assistantMsg := Message{
		Execution:   NewExecution(userMsg.ID, th.Provider, th.ModelID, th.Model, in.RetryOf),
		ID:          assistantID,
		Role:        "assistant",
		StartedAt:   now,
		IsStreaming: true,
	}
	// Optional questions stay actionable only on the latest reply.
	if n := len(th.Messages); n > 0 {
		questions = th.Messages[n-1].Questions
		th.Messages[n-1].Questions = nil
	}
	th.Messages = append(th.Messages, userMsg, assistantMsg)
	th.Status = "running"
	th.Snippet = "工作中…"
	th.StartedAt = now
	th.UpdatedAt = now
	th.LastActiveUnix = now.Unix()

	promptForAgent := userMsg.Text
	if len(in.QuotedFiles) > 0 {
		promptForAgent = fmt.Sprintf("Referenced files: %s\n\n%s", strings.Join(in.QuotedFiles, ", "), userMsg.Text)
	}
	if ctxBlocks := FormatMentionContextBlocks(in.Mentions); ctxBlocks != "" {
		promptForAgent = ctxBlocks + promptForAgent
	}

	promptForAgent, images, files := AttachmentPrompt(promptForAgent, attachments)
	provider := NormalizeProvider(th.Provider)
	reg := e.registryLocked()
	if raw := strings.TrimSpace(in.PermissionMode); raw != "" {
		th.PermissionMode = reg.NormalizePermissionMode(provider, ParsePermissionMode(raw))
	}
	req := agent.RunRequest{
		Provider:     provider,
		WorktreePath: th.WorktreePath,
		Prompt:       promptForAgent,
		Images:       images,
		Files:        files,
		SessionID:    th.SessionID,
		Model:        th.ModelID,
		Effort:       th.Effort,
		ServiceTier:  th.ServiceTier,
		Mode:         reg.NormalizePermissionMode(provider, th.PermissionMode),
		ThreadID:     th.ID,
	}
	if e.hookServer != nil {
		req.HookURL = e.hookServer.ThreadURL(th.ID)
	}
	if mcpCfg := e.buildSessionMCPConfigLocked(th.ID, provider); mcpCfg != nil {
		req.SessionMCP = mcpCfg
	}
	// Register the turn before Start, which may block or emit events synchronously.
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	run := &activeRun{messageID: assistantID, cancel: cancel, startedAt: th.UpdatedAt}
	e.activeRuns[threadID] = run
	e.bgWG.Add(1)

	e.persistThreadMessagesLocked(th)
	if err := e.persistErr; !storage.Committed(err) {
		delete(e.activeRuns, threadID)
		cancel()
		e.bgWG.Done()
		*th = before
		if n := len(th.Messages); n > 0 {
			th.Messages[n-1].Questions = questions
		}
		if queueIndex >= 0 {
			userMsg.QueuePaused = paused
			th.queue = slices.Insert(th.queue, min(queueIndex, len(th.queue)), queuedMessage{message: userMsg, input: in, attachments: attachments})
			if th.Status == "running" {
				th.Status = "ready"
			}
		}
		e.stageThreadLocked(th)
		e.mu.Unlock()
		return fmt.Errorf("%w: %w", errTurnNotSaved, err)
	}
	e.mu.Unlock()

	e.bus.Publish("message.added", map[string]any{
		"thread_id": threadID,
		"message":   userMsg,
	})
	e.bus.Publish("thread.status", map[string]any{
		"thread_id": threadID,
		"status":    "running",
		"snippet":   "工作中…",
	})

	handle, err := e.runner.Start(runCtx, req, func(ev agent.Event) {
		e.applyAgentEvent(threadID, assistantID, ev)
	})
	if err != nil {
		defer e.bgWG.Done()
		defer cancel()
		e.applyAgentEvent(threadID, assistantID, agent.Event{Kind: agent.EventError, Err: err.Error()})
		e.finishTurn(threadID, run)
		return err
	}

	e.mu.Lock()
	stillActive := e.activeRuns[threadID] == run
	if stillActive {
		run.handle = handle
	}
	e.mu.Unlock()
	if !stillActive {
		handle.Cancel()
	}

	go func() {
		defer e.bgWG.Done()
		defer cancel()
		<-handle.Done()
		e.finishTurn(threadID, run)
	}()

	return nil
}

// CancelThread terminates an active background agent run on threadID.
func (e *Engine) CancelThread(threadID string) error {
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return ErrThreadNotFound
	}
	if th.hasDesktopRun() {
		e.mu.Unlock()
		return ErrDesktopRunPending
	}
	run := e.activeRuns[threadID]
	delete(e.activeRuns, threadID)
	th.Status = "ready"
	th.Snippet = "已取消运行"
	th.UpdatedAt = time.Now().UTC()
	if len(th.Messages) > 0 {
		message := &th.Messages[len(th.Messages)-1]
		if run != nil && run.messageID == message.ID {
			message.Outcome = string(agent.TurnCancelled)
			message.FinishedAt = th.UpdatedAt
			PopulateUsageTiming(message, th, th.UpdatedAt)
		}
		message.IsStreaming = false
		message.Questions = nil
	}
	e.persistThreadMessagesLocked(th)
	runCount, pendCount := e.countsLocked()
	notifier := e.notifier
	stopped := cloneThread(th, false)
	e.mu.Unlock()

	run.stop()
	e.bus.Publish("thread.status", map[string]any{
		"thread_id": threadID,
		"status":    "ready",
		"snippet":   "已取消运行",
	})
	if notifier != nil {
		notifier.OnThreadStatusChanged(stopped, runCount, pendCount)
	}
	return nil
}

// UpdateThread updates a thread's active model and thinking effort.
func (e *Engine) UpdateThread(ctx context.Context, threadID string, in UpdateThreadInput) (Thread, error) {
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return Thread{}, ErrThreadNotFound
	}
	hasModelPatch := in.HasModelPatch()
	var prefix Thread
	if hasModelPatch && th.History != nil && !th.hasDesktopRun() {
		// Read before mutating so a missing prefix never reports failure
		// after the new model has already been committed.
		prefix.ID, prefix.History = th.ID, th.History
		e.mu.Unlock()
		if err := prefix.ResolveHistory(ctx, e.prefsPath); err != nil {
			return Thread{}, err
		}
		e.mu.Lock()
		if e.findThreadLocked(threadID) != th {
			e.mu.Unlock()
			return Thread{}, ErrThreadNotFound
		}
	}
	if hasModelPatch && th.hasDesktopRun() {
		e.mu.Unlock()
		return Thread{}, ErrDesktopRunPending
	}
	previous := *th
	if in.Unread != nil {
		th.Unread = *in.Unread
	}
	if in.Title != nil {
		th.CustomTitle = strings.TrimSpace(*in.Title)
	}
	if in.Pinned != nil {
		th.Pinned = *in.Pinned
	}
	if hasModelPatch {
		if th.ModelID != strings.TrimSpace(in.ModelID) {
			th.ServiceTier = ""
		}
		th.ModelID = strings.TrimSpace(in.ModelID)
		if lbl := strings.TrimSpace(in.ModelLabel); lbl != "" {
			th.Model = lbl
		} else if th.ModelID != "" {
			th.Model = th.ModelID
		}
		th.Effort = strings.TrimSpace(in.Effort)
		th.UpdatedAt = time.Now().UTC()
	}
	if err := e.persistLocked(); !storage.Committed(err) {
		*th = previous
		e.mu.Unlock()
		return Thread{}, fmt.Errorf("persist thread update: %w", err)
	}
	var updated Thread
	if hasModelPatch {
		updated = e.threadDetailLocked(th)
	} else {
		updated = cloneThread(th, false)
	}
	e.mu.Unlock()
	if hasModelPatch {
		updated.AttachHistory(prefix.Messages)
	}

	e.bus.Publish("thread.updated", map[string]any{"thread_id": threadID})
	return updated, nil
}

// DeleteThread deletes threadID from the workspace and removes its persisted
// transcript file (and optionally its isolated Git worktree when removeWorktree is true).
func (e *Engine) DeleteThread(ctx context.Context, threadID string, removeWorktree, discardIgnored bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return ErrThreadNotFound
	}
	removePath := removeWorktree && (th.Workspace == "" || th.Workspace == "worktree")
	if th.hasDesktopRun() || (removePath && e.desktopOwnsWorktreeLocked(th.WorktreePath)) {
		e.mu.Unlock()
		return ErrDesktopRunPending
	}
	path := filepath.Clean(th.WorktreePath)
	if e.removingWorktrees[path] {
		e.mu.Unlock()
		return ErrWorktreeBusy
	}
	removeIDs := map[string]bool{threadID: true}
	if removePath {
		var repoPath string
		base := th.BaseBranch
		for _, r := range e.repos {
			if r.ID == th.RepoID {
				repoPath = r.Path
				base = firstNonEmptyStr(base, r.BaseBranch)
				break
			}
		}
		if repoPath == "" || th.WorktreePath == "" {
			e.mu.Unlock()
			return ErrInvalidFilePath
		}
		for _, other := range e.threads {
			if other.RepoID == th.RepoID && filepath.Clean(other.WorktreePath) == path && (other.Workspace == "" || other.Workspace == "worktree") {
				if e.activeRuns[other.ID] != nil {
					e.mu.Unlock()
					return ErrWorktreeBusy
				}
				removeIDs[other.ID] = true
			}
		}
		if !e.tryLockWorktreeRemovalLocked(path) {
			e.mu.Unlock()
			return ErrWorktreeBusy
		}
		e.mu.Unlock()
		_, err := e.RemoveWorktree(ctx, RemoveWorktreeRequest{
			RepoID:         th.RepoID,
			RepoName:       th.RepoName,
			RepoPath:       repoPath,
			ThreadID:       threadID,
			WorktreePath:   path,
			Branch:         th.Branch,
			BaseBranch:     base,
			Provider:       th.Provider,
			DiscardIgnored: discardIgnored,
		})
		e.mu.Lock()
		delete(e.removingWorktrees, path)
		if err != nil {
			e.mu.Unlock()
			return err
		}
	}
	run := e.activeRuns[threadID]
	previous := e.threads
	e.threads = slices.DeleteFunc(slices.Clone(previous), func(t *Thread) bool { return removeIDs[t.ID] })
	if err := e.persistLocked(); !storage.Committed(err) {
		e.threads = previous
		e.mu.Unlock()
		return fmt.Errorf("persist session removal: %w", err)
	}
	delete(e.activeRuns, threadID)
	e.mu.Unlock()

	run.stop()
	e.bus.Publish("workspace.updated", map[string]any{"deleted_thread_id": threadID})
	return nil
}

// ConvertAgentModels maps internal/agent.ModelChoice entries to mobile-friendly ModelOption DTOs.
func ConvertAgentModels(choices []agent.ModelChoice) []ModelOption {
	out := make([]ModelOption, 0, len(choices))
	for _, ch := range choices {
		var efforts []string
		for _, ef := range ch.Efforts {
			if ef.Level != "" {
				efforts = append(efforts, ef.Level)
			}
		}
		out = append(out, ModelOption{
			ID:            ch.ID,
			Label:         ch.Label,
			DefaultEffort: ch.DefaultEffort,
			Efforts:       efforts,
		})
	}
	return out
}

// ResolveApproval answers an open PreToolUse hook or interactive runner approval gate.
func (e *Engine) ResolveApproval(approvalID, decision string) (Approval, error) {
	norm, agentDec, approvedBool := ParseApprovalDecision(decision)

	e.mu.Lock()
	var target *Approval
	for _, a := range e.approvals {
		if a.ID == approvalID {
			target = a
			break
		}
	}
	if target == nil {
		e.mu.Unlock()
		return Approval{}, ErrApprovalNotFound
	}
	target.Decision = norm
	threadID := target.ThreadID
	var handle *agent.RunHandle
	if run := e.activeRuns[threadID]; run != nil {
		handle = run.handle
	}
	resolved := *target

	if th := e.findThreadLocked(threadID); th != nil {
		if approvedBool {
			th.Status = "running"
			th.Snippet = "已允许执行，Agent 继续运行中…"
		} else {
			th.Status = "ready"
			th.Snippet = "命令已拒绝，等待进一步指示"
		}
		th.UpdatedAt = time.Now().UTC()
	}
	runCount, pendCount := e.countsLocked()
	notifier := e.notifier
	thSnap := e.findThreadSnapshotLocked(threadID)
	e.mu.Unlock()

	// Deliver decision to interactive runner first, then loopback hook server.
	e.DispatchApprovalDecision(handle, approvalID, agentDec)

	e.bus.Publish("approval.resolved", resolved)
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
	return resolved, nil
}

func (e *Engine) threadDiffSource(id string) (DiffSource, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	th := e.findThreadLocked(id)
	if th == nil {
		return DiffSource{}, ErrThreadNotFound
	}
	src := DiffSource{Path: th.WorktreePath, BaseBranch: th.BaseBranch, IDPrefix: "diff"}
	for _, repo := range e.repos {
		if repo.ID == th.RepoID {
			src.NonGit = repo.NonGit
			src.SubRepos = slices.Clone(repo.SubRepos)
			break
		}
	}
	return src, nil
}

func (e *Engine) ThreadFileDiff(ctx context.Context, threadID, relPath string) (DiffFile, error) {
	return e.ThreadFileDiffPage(ctx, threadID, relPath, 0, MaxDiffPageLines)
}

func (e *Engine) ThreadFileDiffPage(ctx context.Context, threadID, relPath string, offset, limit int) (DiffFile, error) {
	src, err := e.threadDiffSource(threadID)
	if err != nil {
		return DiffFile{}, err
	}
	return src.FilePage(ctx, relPath, offset, limit)
}

// RefreshThreadDiffs only notifies observers when the worktree actually
// changed. The mobile and web clients refetch this endpoint on diff.updated.
func (e *Engine) RefreshThreadDiffs(ctx context.Context, threadID string) ([]DiffFile, error) {
	src, err := e.threadDiffSource(threadID)
	if err != nil {
		return nil, err
	}
	changes, err := src.Changes(ctx)
	if err != nil {
		return nil, err
	}
	snapshot := FileChangesSnapshot(changes)
	diffs, totalAdd, totalDel := BuildDiffFiles(src.IDPrefix, changes)

	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return nil, ErrThreadNotFound
	}
	changed := !maps.Equal(th.diffSnapshot, snapshot)
	th.diffSnapshot = snapshot
	th.Diffs = diffs
	th.Added = totalAdd
	th.Deleted = totalDel
	e.mu.Unlock()

	if changed {
		e.bus.Publish("diff.updated", map[string]any{
			"thread_id": threadID,
			"added":     totalAdd,
			"deleted":   totalDel,
			"files":     len(diffs),
		})
	}
	return diffs, nil
}

func (e *Engine) tryLockWorktreeRemovalLocked(key string) bool {
	if key == "" {
		return true
	}
	if e.removingWorktrees[key] {
		return false
	}
	if e.removingWorktrees == nil {
		e.removingWorktrees = make(map[string]bool)
	}
	e.removingWorktrees[key] = true
	return true
}

// IsRemovingWorktree reports whether key currently has a worktree removal in flight.
func (e *Engine) IsRemovingWorktree(key string) bool {
	if key == "" {
		return false
	}
	e.mu.RLock()
	busy := e.removingWorktrees[key]
	e.mu.RUnlock()
	return busy
}

// BeginWorktreeRemoval atomically claims the worktree removal lock for key and
// returns an idempotent release function.
func (e *Engine) BeginWorktreeRemoval(key string) (release func(), ok bool) {
	e.mu.Lock()
	if !e.tryLockWorktreeRemovalLocked(key) {
		e.mu.Unlock()
		return nil, false
	}
	e.mu.Unlock()
	var released bool
	return func() {
		e.mu.Lock()
		if !released {
			released = true
			delete(e.removingWorktrees, key)
		}
		e.mu.Unlock()
	}, true
}

// CreateWorktree creates an isolated Git worktree and dispatches on_worktree_create
// workspace plugin hooks asynchronously on success.
func (e *Engine) CreateWorktree(ctx context.Context, req CreateWorktreeRequest) (branch, wtPath string, logs []string, err error) {
	var runSetup bool
	if req.RunSetupScript != nil {
		runSetup = *req.RunSetupScript
	} else {
		e.mu.RLock()
		runSetup = e.prefs.RunSetupScript
		e.mu.RUnlock()
	}
	branch, wtPath, logs, err = git.CreateWorktree(ctx, req.RepoPath, req.WorktreePath, req.Branch, req.BaseBranch, runSetup)
	if err != nil {
		return "", "", logs, err
	}
	e.firePluginHookAsync(plugin.HookRequest{
		Stage:        plugin.HookOnWorktreeCreate,
		RepoID:       req.RepoID,
		RepoName:     req.RepoName,
		ThreadID:     req.ThreadID,
		WorktreePath: wtPath,
		Branch:       branch,
		BaseBranch:   req.BaseBranch,
		Provider:     req.Provider,
	})
	return branch, wtPath, logs, nil
}

// RemoveWorktree removes a linked Git worktree on disk (uncancellable once
// started so disconnected clients cannot leave Git half-reconciled) and fires
// on_worktree_remove workspace plugin hooks on success.
func (e *Engine) RemoveWorktree(ctx context.Context, req RemoveWorktreeRequest) (git.WorktreeRemoval, error) {
	remove := git.RemoveWorktree
	if req.DiscardIgnored {
		remove = git.RemoveWorktreeIncludingIgnored
	}
	result, err := remove(context.WithoutCancel(ctx), req.RepoPath, req.WorktreePath, req.BaseBranch)
	if err != nil {
		return result, err
	}
	e.firePluginHookAsync(plugin.HookRequest{
		Stage:        plugin.HookOnWorktreeRemove,
		RepoID:       req.RepoID,
		RepoName:     req.RepoName,
		ThreadID:     req.ThreadID,
		WorktreePath: req.WorktreePath,
		Branch:       req.Branch,
		BaseBranch:   req.BaseBranch,
		Provider:     req.Provider,
	})
	return result, nil
}

// CommitWorktree evaluates pre_commit workspace plugin hooks and stages, commits,
// and optionally pushes changes inside req.WorktreePath.
func (e *Engine) CommitWorktree(ctx context.Context, req CommitWorktreeRequest) (summary string, pushed bool, err error) {
	if dec, hErr := e.EvaluatePluginHook(ctx, plugin.HookRequest{
		Stage:        plugin.HookPreCommit,
		ThreadID:     req.ThreadID,
		RepoID:       req.RepoID,
		RepoName:     req.RepoName,
		WorktreePath: req.WorktreePath,
		Branch:       req.Branch,
		BaseBranch:   req.BaseBranch,
		Provider:     req.Provider,
		Prompt:       req.Message,
		Meta:         map[string]any{"commit_message": req.Message, "push": req.Push},
	}); hErr == nil && dec != nil && !dec.Allow {
		reason := strings.TrimSpace(dec.BlockReason)
		if reason == "" {
			reason = "commit blocked by pre_commit plugin hook"
		}
		return "", false, errors.New(reason)
	}
	return git.CommitWithPushStatus(ctx, req.WorktreePath, req.Branch, req.Message, req.Push)
}

// CreateWorktreePR evaluates pre_create_pr workspace plugin hooks and creates a
// GitHub pull request using the Engine's PR provider (defaulting to gh CLI).
func (e *Engine) CreateWorktreePR(ctx context.Context, req CreatePRRequest) (PRResult, error) {
	e.mu.RLock()
	fn := e.createPRFunc
	e.mu.RUnlock()
	if fn == nil {
		fn = CreatePRViaGH
	}
	baseBranch := strings.TrimSpace(req.BaseBranch)
	if baseBranch == "" {
		baseBranch = "main"
	}
	if dec, hErr := e.EvaluatePluginHook(ctx, plugin.HookRequest{
		Stage:        plugin.HookPreCreatePR,
		ThreadID:     req.ThreadID,
		RepoID:       req.RepoID,
		RepoName:     req.RepoName,
		WorktreePath: req.WorktreePath,
		Branch:       req.Branch,
		BaseBranch:   baseBranch,
		Provider:     req.Provider,
		Prompt:       req.Title,
		Meta:         map[string]any{"body": req.Body, "pr_title": req.Title, "pr_body": req.Body},
	}); hErr == nil && dec != nil && !dec.Allow {
		reason := strings.TrimSpace(dec.BlockReason)
		if reason == "" {
			reason = "pull request blocked by pre_create_pr plugin hook"
		}
		return PRResult{}, errors.New(reason)
	}
	return fn(ctx, req.WorktreePath, baseBranch, req.Title, req.Body)
}

// UpdateQueue reorders, removes, or immediately dispatches a queued follow-up
// message on threadID. Implements remote.queueBackend.
func (e *Engine) UpdateQueue(ctx context.Context, threadID, messageID, action string) (bool, error) {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return false, errors.New("engine is closed")
	}
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return false, nil
	}
	idx := slices.IndexFunc(th.queue, func(q queuedMessage) bool { return q.message.ID == messageID })
	if idx < 0 {
		e.mu.Unlock()
		return false, nil
	}
	if th.hasDesktopRun() {
		e.mu.Unlock()
		return true, ErrDesktopRunPending
	}
	switch action {
	case "promote":
		if idx > 0 {
			next := slices.Clone(th.queue)
			copy(next[1:idx+1], th.queue[:idx])
			next[0] = th.queue[idx]
			if err := e.replaceQueueLocked(th, next); err != nil {
				e.mu.Unlock()
				return true, err
			}
		}
		e.mu.Unlock()
		e.bus.Publish("thread.queue", map[string]string{"thread_id": threadID})
		return true, nil
	case "remove":
		if err := e.replaceQueueLocked(th, slices.Delete(slices.Clone(th.queue), idx, idx+1)); err != nil {
			e.mu.Unlock()
			return true, err
		}
		e.mu.Unlock()
		e.bus.Publish("thread.queue", map[string]string{"thread_id": threadID})
		return true, nil
	case "send":
		if e.removingWorktrees[filepath.Clean(th.WorktreePath)] {
			e.mu.Unlock()
			return true, ErrWorktreeBusy
		}
		if len(th.Messages) > 0 && th.Messages[len(th.Messages)-1].hasPendingQuestion() {
			e.mu.Unlock()
			return true, ErrQuestionPending
		}
		qm := th.queue[idx]
		if qm.message.NeedsContext {
			e.mu.Unlock()
			return true, ErrQueueContextLost
		}
		if qm.message.QueuePaused && (e.hasPendingApprovalLocked(threadID) || e.activeRuns[threadID] != nil) {
			e.mu.Unlock()
			return true, ErrQueueBusy
		}
		th.queue = slices.Delete(th.queue, idx, idx+1)
		run := e.activeRuns[threadID]
		if run != nil && run.handle != nil && run.handle.CanSteer() {
			rawMode := strings.TrimSpace(qm.input.PermissionMode)
			sameMode := rawMode == "" || e.registryLocked().NormalizePermissionMode(NormalizeProvider(th.Provider), ParsePermissionMode(rawMode)) == th.PermissionMode
			if sameMode {
				promptText := qm.message.Text
				if len(qm.input.QuotedFiles) > 0 {
					promptText = fmt.Sprintf("Referenced files: %s\n\n%s", strings.Join(qm.input.QuotedFiles, ", "), promptText)
				}
				steerPrompt, steerImages, _ := AttachmentPrompt(promptText, qm.attachments)
				handle := run.handle
				e.mu.Unlock()
				if handle.Steer(steerPrompt, steerImages) {
					e.mu.Lock()
					if live := e.findThreadLocked(threadID); live != nil {
						e.persistThreadMessagesLocked(live)
					}
					e.mu.Unlock()
					e.bus.Publish("thread.queue", map[string]string{"thread_id": threadID})
					return true, nil
				}
				e.mu.Lock()
				th = e.findThreadLocked(threadID)
				if th == nil {
					e.mu.Unlock()
					return false, nil
				}
				run = e.activeRuns[threadID]
			}
		}
		if run != nil {
			delete(e.activeRuns, threadID)
			if len(th.Messages) > 0 {
				last := &th.Messages[len(th.Messages)-1]
				last.IsStreaming = false
				last.Outcome = string(agent.TurnCancelled)
				last.FinishedAt = time.Now().UTC()
				PopulateUsageTiming(last, th, last.FinishedAt)
				last.Questions = nil
			}
		}
		err := e.startTurnLocked(ctx, th, qm.message, qm.input, qm.attachments, idx)
		if run != nil {
			run.stop()
		}
		e.bus.Publish("thread.queue", map[string]string{"thread_id": threadID})
		return true, err
	default:
		e.mu.Unlock()
		return true, fmt.Errorf("unknown queue action %q", action)
	}
}

// CommitAndPush stages, commits, and pushes changes inside threadID's worktree.
func (e *Engine) CommitAndPush(ctx context.Context, threadID, message string) (string, error) {
	e.mu.RLock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.RUnlock()
		return "", ErrThreadNotFound
	}
	if th.hasDesktopRun() || e.desktopOwnsWorktreeLocked(th.WorktreePath) {
		e.mu.RUnlock()
		return "", ErrDesktopRunPending
	}
	req := CommitWorktreeRequest{
		RepoID:       th.RepoID,
		RepoName:     th.RepoName,
		ThreadID:     threadID,
		WorktreePath: th.WorktreePath,
		Branch:       th.Branch,
		BaseBranch:   th.BaseBranch,
		Provider:     th.Provider,
		Message:      message,
		Push:         true,
	}
	e.mu.RUnlock()

	out, _, err := e.CommitWorktree(ctx, req)
	if err != nil {
		return "", err
	}
	_, _ = e.RefreshThreadDiffs(ctx, threadID)
	return out, nil
}

// CreatePR creates a GitHub pull request from threadID's branch into BaseBranch.
func (e *Engine) CreatePR(ctx context.Context, threadID, title, body string) (PRResult, error) {
	e.mu.RLock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.RUnlock()
		return PRResult{}, ErrThreadNotFound
	}
	if th.hasDesktopRun() || e.desktopOwnsWorktreeLocked(th.WorktreePath) {
		e.mu.RUnlock()
		return PRResult{}, ErrDesktopRunPending
	}
	req := CreatePRRequest{
		RepoID:       th.RepoID,
		RepoName:     th.RepoName,
		ThreadID:     threadID,
		WorktreePath: th.WorktreePath,
		Branch:       th.Branch,
		BaseBranch:   th.BaseBranch,
		Provider:     th.Provider,
		Title:        title,
		Body:         body,
	}
	e.mu.RUnlock()

	res, err := e.CreateWorktreePR(ctx, req)
	if err != nil {
		return PRResult{}, err
	}

	e.mu.Lock()
	if th := e.findThreadLocked(threadID); th != nil {
		th.PRNumber = res.Number
		th.PRURL = res.URL
		th.Status = "ready"
		th.Snippet = fmt.Sprintf("PR %s 已创建", res.Number)
		th.UpdatedAt = time.Now().UTC()
		e.persistLocked()
	}
	e.mu.Unlock()

	e.bus.Publish("thread.pr_created", map[string]any{
		"thread_id": threadID,
		"number":    res.Number,
		"url":       res.URL,
	})
	return res, nil
}
