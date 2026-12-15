package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"mycode/internal/agent"
	"mycode/internal/contract/plugin"
	"mycode/internal/git"
)

// ThreadByID returns a full copy of thread id including full message transcript and diff metadata.
func (e *Engine) ThreadByID(id string) (Thread, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	for _, t := range e.threads {
		if t.ID == id {
			snapshot := cloneThread(t, true)
			if e.activeRuns[id] == nil {
				if message, ok := textQuestionMessage(t); ok {
					presentMessage(&message)
					snapshot.Messages[len(snapshot.Messages)-1] = message
				}
			}
			return snapshot, nil
		}
	}
	return Thread{}, ErrThreadNotFound
}

// CreateThread creates a new task thread (with an isolated Git worktree when requested),
// persists it, and launches the initial agent turn when Prompt is non-empty.
func (e *Engine) CreateThread(ctx context.Context, in CreateThreadInput) (Thread, error) {
	provider := NormalizeProvider(in.Provider)
	workspaceMode := strings.TrimSpace(in.WorkspaceMode)
	if workspaceMode == "" {
		workspaceMode = "main"
	}

	var targetRepo *Repo
	customPath := strings.TrimSpace(in.RepoPath)
	if workspaceMode != "quick" && customPath != "" {
		expanded := expandHomeDir(customPath)
		if reg, err := e.RegisterRepo(ctx, expanded); err == nil {
			targetRepo = &reg
		} else {
			// Allow launching directly in a non-git folder in main mode.
			abs, absErr := filepath.Abs(expanded)
			if absErr == nil {
				targetRepo = &Repo{
					Name:       filepath.Base(abs),
					Path:       abs,
					BaseBranch: "main",
				}
				workspaceMode = "main"
			}
		}
	}

	e.mu.RLock()
	if targetRepo == nil && workspaceMode != "quick" && in.RepoName != "" {
		for i := range e.repos {
			if e.repos[i].Name == in.RepoName || e.repos[i].ID == in.RepoName || filepath.Base(e.repos[i].Path) == in.RepoName {
				r := e.repos[i]
				targetRepo = &r
				break
			}
		}
	}
	runSetup := e.prefs.RunSetupScript
	e.mu.RUnlock()

	if targetRepo == nil && workspaceMode != "quick" && in.RepoName != "" {
		return Thread{}, ErrRepoNotFound
	}

	if targetRepo != nil && targetRepo.NonGit && workspaceMode == "worktree" {
		// Non-Git and multi-repo parent folders cannot create Git worktrees; run directly in the directory.
		workspaceMode = "main"
	}

	baseBranch := strings.TrimSpace(in.BaseBranch)
	if baseBranch == "" && targetRepo != nil {
		baseBranch = targetRepo.BaseBranch
	}
	if baseBranch == "" && (targetRepo == nil || !targetRepo.NonGit) {
		baseBranch = "main"
	}

	prompt := strings.TrimSpace(in.Prompt)
	title := strings.Join(strings.Fields(prompt), " ")
	if title == "" {
		title = "新会话"
	}
	if rs := []rune(title); len(rs) > 42 {
		title = string(rs[:42])
	}

	branch := baseBranch
	worktreePath := ""
	repoID := ""
	repoName := in.RepoName

	if targetRepo != nil {
		repoID = targetRepo.ID
		repoName = targetRepo.Name
		if workspaceMode == "worktree" {
			slug := shortSlug(title)
			if slug == "" {
				slug = randomHex(3)
			}
			desiredBranch := "feat/" + slug
			desiredPath := e.ComputeWorktreePath(targetRepo.Path, targetRepo.Name, slug)
			actualBranch, actualPath, _, err := e.CreateWorktree(ctx, CreateWorktreeRequest{
				RepoID:         repoID,
				RepoName:       repoName,
				RepoPath:       targetRepo.Path,
				WorktreePath:   desiredPath,
				Branch:         desiredBranch,
				BaseBranch:     baseBranch,
				Provider:       string(provider),
				RunSetupScript: &runSetup,
			})
			if err != nil {
				return Thread{}, fmt.Errorf("create worktree: %w", err)
			}
			worktreePath = actualPath
			branch = actualBranch
		} else {
			worktreePath = targetRepo.Path
		}
	}

	modelLabel := strings.TrimSpace(in.Model)
	modelID := modelLabel
	if in.ModelID != nil {
		modelID = strings.TrimSpace(*in.ModelID)
		modelLabel = strings.TrimSpace(in.ModelLabel)
		if modelLabel == "" {
			modelLabel = modelID
		}
	}

	th := &Thread{
		ID:             "th-" + randomHex(4),
		RepoID:         repoID,
		RepoName:       repoName,
		Title:          title,
		Snippet:        "已创建工作区，准备启动…",
		Branch:         branch,
		BaseBranch:     baseBranch,
		WorktreePath:   worktreePath,
		Workspace:      workspaceMode,
		Provider:       string(provider),
		Model:          modelLabel,
		ModelID:        modelID,
		Effort:         strings.TrimSpace(in.Effort),
		PermissionMode: e.Registry().DefaultPermissionMode(provider),
		Status:         "ready",
		UpdatedAt:      time.Now().UTC(),
	}

	if raw := strings.TrimSpace(in.PermissionMode); raw != "" {
		th.PermissionMode = e.Registry().NormalizePermissionMode(provider, ParsePermissionMode(raw))
	}

	e.mu.Lock()
	e.threads = append([]*Thread{th}, e.threads...)
	e.persistLocked()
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
	if th.Unread {
		th.Unread = false
		e.persistLocked()
	}
	if e.activeRuns[threadID] != nil {
		in.QuotedFiles = slices.Clone(in.QuotedFiles)
		in.Mentions = slices.Clone(in.Mentions)
		th.queue = append(th.queue, queuedMessage{message: userMsg, input: in, attachments: attachments})
		e.mu.Unlock()
		e.bus.Publish("thread.queue", map[string]string{"thread_id": threadID})
		return userMsg, nil
	}
	return userMsg, e.startTurnLocked(ctx, th, userMsg, in, attachments)
}

// startTurnLocked reserves the turn before releasing e.mu so concurrent sends queue behind it.
func (e *Engine) startTurnLocked(ctx context.Context, th *Thread, userMsg Message, in SendMessageInput, attachments []StagedAttachment) error {
	threadID := th.ID
	assistantID := "msg-" + randomHex(4)
	now := time.Now().UTC()
	assistantMsg := Message{
		ID:          assistantID,
		Role:        "assistant",
		StartedAt:   now,
		IsStreaming: true,
	}
	// Optional questions stay actionable only on the latest reply.
	if n := len(th.Messages); n > 0 {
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
	e.persistLocked()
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
	run := e.activeRuns[threadID]
	delete(e.activeRuns, threadID)
	th.Status = "ready"
	th.Snippet = "已取消运行"
	th.UpdatedAt = time.Now().UTC()
	if len(th.Messages) > 0 {
		message := &th.Messages[len(th.Messages)-1]
		message.IsStreaming = false
		message.Questions = nil
	}
	e.persistThreadMessagesLocked(th)
	e.persistLocked()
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
	hasMetaPatch := in.Unread != nil || in.Title != nil || in.Pinned != nil
	hasModelPatch := !hasMetaPatch ||
		strings.TrimSpace(in.ModelID) != "" ||
		strings.TrimSpace(in.ModelLabel) != "" ||
		strings.TrimSpace(in.Effort) != ""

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
	e.persistLocked()
	updated := cloneThread(th, hasModelPatch)
	e.mu.Unlock()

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
	path := filepath.Clean(th.WorktreePath)
	if e.removingWorktrees[path] {
		e.mu.Unlock()
		return ErrWorktreeBusy
	}
	removeIDs := map[string]bool{threadID: true}
	if removeWorktree && (th.Workspace == "" || th.Workspace == "worktree") {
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
	delete(e.activeRuns, threadID)
	e.threads = slices.DeleteFunc(e.threads, func(t *Thread) bool { return removeIDs[t.ID] })
	prefsPath := e.prefsPath
	e.persistLocked()
	e.mu.Unlock()

	run.stop()
	if prefsPath != "" {
		for id := range removeIDs {
			_ = os.Remove(filepath.Join(filepath.Dir(prefsPath), "threads", id+".json"))
		}
	}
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

// ThreadFileDiff computes live Git changes for threadID and returns the single
// structured DiffFile matching relPath (rejecting path traversal attempts).
func (e *Engine) ThreadFileDiff(ctx context.Context, threadID, relPath string) (DiffFile, error) {
	return e.ThreadFileDiffPage(ctx, threadID, relPath, 0, MaxDiffLinesPerFile)
}

// ThreadFileDiffPage computes live Git changes for threadID and returns a bounded
// page [offset, offset+limit) of the single DiffFile matching relPath.
func (e *Engine) ThreadFileDiffPage(ctx context.Context, threadID, relPath string, offset, limit int) (DiffFile, error) {
	cleaned, err := NormalizeDiffRelPath(relPath)
	if err != nil {
		return DiffFile{}, err
	}
	if limit <= 0 {
		limit = MaxDiffPageLines
	}
	if limit > MaxDiffPageLines {
		limit = MaxDiffPageLines
	}
	if offset < 0 {
		offset = 0
	}

	e.mu.RLock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.RUnlock()
		return DiffFile{}, ErrThreadNotFound
	}
	wtPath := th.WorktreePath
	baseBranch := th.BaseBranch
	var nonGit bool
	var subRepos []string
	for i := range e.repos {
		if e.repos[i].ID == th.RepoID {
			nonGit = e.repos[i].NonGit
			subRepos = slices.Clone(e.repos[i].SubRepos)
			break
		}
	}
	e.mu.RUnlock()

	if strings.TrimSpace(wtPath) == "" || (nonGit && len(subRepos) == 0) {
		return DiffFile{}, fmt.Errorf("file %q not found in thread diffs", cleaned)
	}
	changes, err := FetchWorktreeChanges(ctx, wtPath, baseBranch, nonGit, subRepos)
	if err != nil {
		return DiffFile{}, err
	}
	for i, ch := range changes {
		if filepath.ToSlash(filepath.Clean(ch.Path)) == cleaned {
			return BuildDiffFileRange(fmt.Sprintf("diff-%d", i+1), ch, offset, limit), nil
		}
	}
	return DiffFile{}, fmt.Errorf("file %q not found in thread diffs", cleaned)
}

// RefreshThreadDiffs inspects live git status/diff in threadID's worktree.
func (e *Engine) RefreshThreadDiffs(ctx context.Context, threadID string) ([]DiffFile, error) {
	e.mu.RLock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.RUnlock()
		return nil, ErrThreadNotFound
	}
	wtPath := th.WorktreePath
	baseBranch := th.BaseBranch
	var nonGit bool
	var subRepos []string
	for i := range e.repos {
		if e.repos[i].ID == th.RepoID {
			nonGit = e.repos[i].NonGit
			subRepos = slices.Clone(e.repos[i].SubRepos)
			break
		}
	}
	e.mu.RUnlock()

	if strings.TrimSpace(wtPath) == "" {
		return nil, nil
	}
	if nonGit && len(subRepos) == 0 {
		return nil, nil
	}

	changes, err := FetchWorktreeChanges(ctx, wtPath, baseBranch, nonGit, subRepos)
	if err != nil {
		return nil, err
	}

	diffs, totalAdd, totalDel := BuildDiffFiles("diff", changes)

	e.mu.Lock()
	if th := e.findThreadLocked(threadID); th != nil {
		th.Diffs = diffs
		th.Added = totalAdd
		th.Deleted = totalDel
	}
	e.mu.Unlock()

	e.bus.Publish("diff.updated", map[string]any{
		"thread_id": threadID,
		"added":     totalAdd,
		"deleted":   totalDel,
		"files":     len(diffs),
	})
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
	runSetup := e.prefs.RunSetupScript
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
	switch action {
	case "promote":
		if idx > 0 {
			qm := th.queue[idx]
			copy(th.queue[1:idx+1], th.queue[0:idx])
			th.queue[0] = qm
		}
		e.mu.Unlock()
		e.bus.Publish("thread.queue", map[string]string{"thread_id": threadID})
		return true, nil
	case "remove":
		th.queue = slices.Delete(th.queue, idx, idx+1)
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
				last.Questions = nil
			}
		}
		err := e.startTurnLocked(ctx, th, qm.message, qm.input, qm.attachments)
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
