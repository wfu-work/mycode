package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/storage"
)

const (
	maxSavedThreadMessages  = 60
	maxSavedToolDetailRunes = 6000
)

// ExportSavedRepo converts a canonical core.Repo into its persisted config.SavedRepo form.
func ExportSavedRepo(r Repo) config.SavedRepo {
	return config.SavedRepo{
		ID:         r.ID,
		Name:       r.Name,
		Path:       r.Path,
		BaseBranch: r.BaseBranch,
		NonGit:     r.NonGit,
		SubRepos:   slices.Clone(r.SubRepos),
		RemoteHost: r.RemoteHost,
		RemoteSlug: r.RemoteSlug,
		AvatarPath: r.AvatarPath, ProjectMemory: r.ProjectMemory,
	}
}

// HydrateSavedRepo restores a canonical core.Repo from a persisted config.SavedRepo.
func HydrateSavedRepo(sr config.SavedRepo) Repo {
	return Repo{
		ID:         sr.ID,
		Name:       sr.Name,
		Path:       sr.Path,
		BaseBranch: sr.BaseBranch,
		NonGit:     sr.NonGit,
		SubRepos:   slices.Clone(sr.SubRepos),
		RemoteHost: sr.RemoteHost,
		RemoteSlug: sr.RemoteSlug,
		AvatarPath: sr.AvatarPath, ProjectMemory: sr.ProjectMemory,
	}
}

// ExportSavedThread converts a canonical core.Thread into its persisted
// config.SavedThread index entry (without inline messages, which live in
// session_messages). Shared by both headless Engine and Desktop App.
func ExportSavedThread(th *Thread, reg *agent.ProviderRegistry) config.SavedThread {
	if th == nil {
		return config.SavedThread{}
	}
	modeKey := string(th.PermissionMode)
	if reg != nil && (th.PermissionMode != "" || strings.TrimSpace(th.Provider) != "") {
		modeKey = string(reg.NormalizePermissionMode(NormalizeProvider(th.Provider), th.PermissionMode))
	}
	var goal *config.SavedGoal
	if th.Goal != nil {
		cp := *th.Goal
		goal = &cp
	}
	return config.SavedThread{
		History:           th.History,
		ID:                th.ID,
		RepoID:            th.RepoID,
		Title:             th.Title,
		CustomTitle:       th.CustomTitle,
		Branch:            th.Branch,
		BaseBranch:        th.BaseBranch,
		WorktreePath:      th.WorktreePath,
		Workspace:         th.Workspace,
		Provider:          th.Provider,
		ModelID:           th.ModelID,
		Effort:            th.Effort,
		ServiceTier:       th.ServiceTier,
		ModeKey:           modeKey,
		ModelLabel:        th.Model,
		SessionID:         th.SessionID,
		Unread:            th.Unread,
		Pinned:            th.Pinned,
		Goal:              goal,
		HandoffSource:     th.HandoffSource,
		HandoffGoal:       th.HandoffGoal,
		ContextWindowID:   th.ContextWindowID,
		LastActiveUnix:    th.LastActiveUnix,
		SidebarGroup:      th.SidebarGroup,
		SidebarBadge:      th.SidebarBadge,
		SourcePlugin:      th.SourcePlugin,
		PersonaEntityID:   th.PersonaEntityID,
		HiddenFromSidebar: th.HiddenFromSidebar,
		ReviewNotes:       slices.Clone(th.ReviewNotes),
	}
}

// SavedMessagesWindowStart chooses a bounded window for lightweight snapshots,
// retaining at least the trailing 60 messages while ensuring any earlier turn
// carrying a BackgroundRun or Recovery checkpoint (plus its preceding prompt)
// is preserved.
func SavedMessagesWindowStart(msgs []Message) int {
	start := max(0, len(msgs)-maxSavedThreadMessages)
	for i, message := range msgs[:start] {
		if message.BackgroundRun != nil || message.Recovery != nil {
			return max(0, i-1)
		}
	}
	if start > 0 && (msgs[start].BackgroundRun != nil || msgs[start].Recovery != nil) {
		return start - 1
	}
	return start
}

// ExportSavedMessages returns a bounded snapshot for consumers of the legacy
// export API. Durable storage must use ExportWorkspaceMessages instead.
func ExportSavedMessages(th *Thread) []config.SavedMessage {
	if th == nil || len(th.Messages) == 0 {
		return nil
	}
	return exportMessagesFrom(th, SavedMessagesWindowStart(th.Messages))
}

// ExportWorkspaceMessages includes the entire history. Changing settings or
// adding a turn must never discard older messages outside the display window.
func ExportWorkspaceMessages(th *Thread) []config.SavedMessage {
	if th == nil || len(th.Messages) == 0 {
		return nil
	}
	return exportMessagesFrom(th, 0)
}

func exportMessagesFrom(th *Thread, start int) []config.SavedMessage {
	saved := make([]config.SavedMessage, 0, len(th.Messages)-start)
	for i := start; i < len(th.Messages); i++ {
		saved = append(saved, ExportWorkspaceRow(&th.Messages[i]))
	}
	saved[len(saved)-1].Queue = QueueCheckpoint(th)
	return saved
}

// ExportWorkspaceRow projects a single message without a queue. The queue
// belongs exclusively to the final row of ExportWorkspaceMessages.
func ExportWorkspaceRow(m *Message) config.SavedMessage {
	var plan []config.SavedPlanStep
	for _, ps := range m.PlanSteps {
		plan = append(plan, config.SavedPlanStep{Title: ps.Title, Status: ps.Status})
	}
	var tools []config.SavedToolItem
	for _, tl := range m.Tools {
		if tl.IsRunning {
			// A transcript alone cannot resume an unfinished tool call.
			tl.DurationText = "stopped"
		}
		detail := tl.Output
		if detail != tl.ImportedOutput {
			detail = truncate(detail, maxSavedToolDetailRunes)
		}
		tools = append(tools, config.SavedToolItem{
			ID:            tl.ID,
			ParentID:      tl.ParentID,
			Kind:          tl.Kind,
			Action:        string(tl.Action),
			Target:        tl.Target,
			Summary:       tl.Summary,
			Command:       tl.Command,
			Label:         tl.Label,
			HookName:      tl.HookName,
			Meta:          tl.DurationText,
			Detail:        detail,
			Images:        slices.Clone(tl.Images),
			Browser:       tl.Browser,
			StagePlan:     tl.StagePlan,
			PublicSummary: tl.PublicSummary,
			Retry:         tl.Retry,

			ExitCode:   cloneIntPtr(tl.ExitCode),
			Failed:     tl.Failed,
			Approval:   tl.Approval,
			TextOffset: tl.TextOffset,
		})
	}
	var changedFiles []config.SavedChangedFile
	for _, file := range m.ChangedFiles {
		changedFiles = append(changedFiles, config.SavedChangedFile{
			Name: file.Name, Path: file.Path, ChangeKind: file.ChangeKind,
			Added: file.Added, Deleted: file.Deleted,
		})
	}
	var usage *config.SavedUsage
	if m.Usage != nil {
		cp := config.SavedUsage(*m.Usage)
		usage = &cp
	}
	var usageSteps []config.SavedUsageStep
	if len(m.UsageSteps) > 0 {
		usageSteps = make([]config.SavedUsageStep, len(m.UsageSteps))
		for i, us := range m.UsageSteps {
			usageSteps[i] = config.SavedUsageStep(us)
		}
	}
	var approvals []config.SavedApproval
	for _, ap := range m.Approvals {
		switch ap.Decision {
		case "approved", "denied", "cancelled":
		default:
			continue
		}
		approvals = append(approvals, config.SavedApproval{
			ToolID:   ap.ToolID,
			Headline: ap.Headline,
			Decision: ap.Decision,
		})
	}
	var createdPR *config.SavedPRBadge
	if m.CreatedPR != nil {
		cp := config.SavedPRBadge(*m.CreatedPR)
		createdPR = &cp
	}
	var sentAt, finishedAt time.Time
	if !m.SentAt.IsZero() {
		sentAt = m.SentAt.UTC()
	}
	if !m.FinishedAt.IsZero() {
		finishedAt = m.FinishedAt.UTC()
	}
	var reasoningDur string
	var reasoningSteps []string
	if len(m.ReasoningSteps) > 0 {
		reasoningDur = m.ReasoningDuration
		reasoningSteps = slices.Clone(m.ReasoningSteps)
	}
	var images []config.SavedImageAttachment
	if m.Role == "user" {
		images = slices.Clone(m.ImageAttachments)
	}
	return config.SavedMessage{
		ImageAttachments:  images,
		Execution:         m.Execution,
		StartedAt:         m.StartedAt.UTC(),
		ID:                m.ID,
		HandoffFrom:       m.HandoffFrom,
		HandoffTo:         m.HandoffTo,
		AutoHandoff:       m.AutoHandoff,
		Outcome:           m.Outcome,
		IsUser:            m.Role == "user",
		Text:              m.Text,
		SentAt:            sentAt,
		FinishedAt:        finishedAt,
		ChangedFiles:      changedFiles,
		Questions:         slices.Clone(m.SavedQuestions),
		ReasoningDuration: reasoningDur,
		ReasoningSteps:    reasoningSteps,
		Plan:              plan,
		Tools:             tools,
		Usage:             usage,
		UsageSteps:        usageSteps,
		Approvals:         approvals,
		CreatedPR:         createdPR,
		CI:                slices.Clone(m.CI),
		WorkDuration:      m.WorkDuration,
		BackgroundRun:     cloneSavedAgentRun(m.BackgroundRun),
		Recovery:          cloneSavedTurnRecovery(m.Recovery),
		TimelineRecorded:  m.TimelineRecorded,
	}
}

// SavedMessagesFingerprint returns a deterministic SHA-256 digest of msgs so
// callers can detect changes to the saved transcript.
func SavedMessagesFingerprint(msgs []config.SavedMessage) string {
	if len(msgs) == 0 {
		return ""
	}
	raw, err := json.Marshal(msgs)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// HydrateSavedMessage restores one canonical core.Message from a persisted config.SavedMessage.
func HydrateSavedMessage(sm config.SavedMessage) Message {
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
		tools = append(tools, ToolCall{
			ID:             tl.ID,
			ParentID:       tl.ParentID,
			Kind:           tl.Kind,
			Label:          tl.Label,
			HookName:       tl.HookName,
			Target:         tl.Target,
			Summary:        tl.Summary,
			Command:        tl.Command,
			DurationText:   tl.Meta,
			Failed:         tl.Failed,
			Output:         tl.Detail,
			ImportedOutput: tl.Detail,
			Images:         slices.Clone(tl.Images),
			Browser:        tl.Browser,
			StagePlan:      tl.StagePlan,
			PublicSummary:  tl.PublicSummary,
			Retry:          tl.Retry,

			ExitCode:   cloneIntPtr(tl.ExitCode),
			Approval:   tl.Approval,
			TextOffset: tl.TextOffset,
			Action:     agent.ToolAction(tl.Action),
		})
	}
	var changedFiles []DiffFile
	for _, cf := range sm.ChangedFiles {
		changedFiles = append(changedFiles, DiffFile{
			ID: cf.Path, Name: cf.Name, Path: cf.Path, ChangeKind: cf.ChangeKind,
			Added: cf.Added, Deleted: cf.Deleted,
		})
	}
	var createdPR *PRBadge
	if sm.CreatedPR != nil {
		cp := PRBadge(*sm.CreatedPR)
		createdPR = &cp
	}
	var usage *MessageUsage
	if sm.Usage != nil {
		cp := MessageUsage(*sm.Usage)
		usage = &cp
	}
	var usageSteps []UsageStep
	if len(sm.UsageSteps) > 0 {
		usageSteps = make([]UsageStep, len(sm.UsageSteps))
		for i, us := range sm.UsageSteps {
			usageSteps[i] = UsageStep(us)
		}
	}
	var approvals []MessageApproval
	if len(sm.Approvals) > 0 {
		approvals = make([]MessageApproval, 0, len(sm.Approvals))
		for _, ap := range sm.Approvals {
			approvals = append(approvals, MessageApproval{
				ToolID:   ap.ToolID,
				Headline: ap.Headline,
				Decision: ap.Decision,
			})
		}
	}
	msg := Message{
		ID:                sm.ID,
		Execution:         sm.Execution,
		StartedAt:         sm.StartedAt,
		Role:              role,
		Text:              sm.Text,
		SentAt:            sm.SentAt,
		FinishedAt:        sm.FinishedAt,
		ChangedFiles:      changedFiles,
		SavedQuestions:    slices.Clone(sm.Questions),
		ReasoningDuration: sm.ReasoningDuration,
		ReasoningSteps:    slices.Clone(sm.ReasoningSteps),
		PlanSteps:         plan,
		Tools:             tools,
		HandoffFrom:       sm.HandoffFrom,
		HandoffTo:         sm.HandoffTo,
		AutoHandoff:       sm.AutoHandoff,
		Outcome:           sm.Outcome,
		WorkDuration:      sm.WorkDuration,
		Usage:             usage,
		UsageSteps:        usageSteps,
		Approvals:         approvals,
		CreatedPR:         createdPR,
		CI:                slices.Clone(sm.CI),
		BackgroundRun:     cloneSavedAgentRun(sm.BackgroundRun),
		Recovery:          cloneSavedTurnRecovery(sm.Recovery),
		TimelineRecorded:  sm.TimelineRecorded,
	}
	if sm.IsUser && len(sm.ImageAttachments) > 0 {
		for _, image := range sm.ImageAttachments {
			msg.AddImageAttachment(image)
		}
		names := make([]string, 0, len(msg.ImageAttachments))
		for _, image := range msg.ImageAttachments {
			names = append(names, image.Name)
		}
		msg.AttachedSummary = strings.Join(names, " · ")
	}
	return msg
}

// HydrateSavedThread restores one canonical core.Thread from a persisted config.SavedThread.
func HydrateSavedThread(st config.SavedThread, repoName, _ string, reg *agent.ProviderRegistry) *Thread {
	if reg == nil {
		reg = agent.DefaultRegistry()
	}
	if repoName == "" {
		if st.Workspace == "quick" {
			repoName = "快速对话"
		} else if st.WorktreePath != "" {
			repoName = filepath.Base(st.WorktreePath)
		}
	}
	msgs := make([]Message, len(st.Messages))
	var savedAdd, savedDel int
	var prNumber, prURL string
	var contextUsed, contextWindow int
	if h := st.History; h != nil {
		for _, summary := range h.Usage {
			if u := summary.Usage; u != nil {
				if u.ContextUsed > 0 {
					contextUsed = u.ContextUsed
				}
				if u.ContextWindow > 0 {
					contextWindow = u.ContextWindow
				}
			}
			for _, u := range summary.UsageSteps {
				if u.ContextUsed > 0 {
					contextUsed = u.ContextUsed
				}
				if u.ContextWindow > 0 {
					contextWindow = u.ContextWindow
				}
			}
		}
	}
	for i := range st.Messages {
		msgs[i] = HydrateSavedMessage(st.Messages[i])
		msg := &msgs[i]
		if len(msg.ChangedFiles) > 0 {
			savedAdd, savedDel = 0, 0
			for _, cf := range msg.ChangedFiles {
				savedAdd += cf.Added
				savedDel += cf.Deleted
			}
		}
		if msg.CreatedPR != nil && msg.CreatedPR.Number != "" {
			prNumber = msg.CreatedPR.Number
			prURL = msg.CreatedPR.URL
		}
		if msg.Usage != nil {
			if msg.Usage.ContextUsed > 0 {
				contextUsed = msg.Usage.ContextUsed
			}
			if msg.Usage.ContextWindow > 0 {
				contextWindow = msg.Usage.ContextWindow
			}
		}
		for _, us := range msg.UsageSteps {
			if us.ContextUsed > 0 {
				contextUsed = us.ContextUsed
			}
			if us.ContextWindow > 0 {
				contextWindow = us.ContextWindow
			}
		}
	}

	snippet := cleanSnippet(msgs)
	updatedAt := time.Now().UTC()
	if st.LastActiveUnix > 0 {
		updatedAt = time.Unix(st.LastActiveUnix, 0).UTC()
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
	permMode := AgentService{Registry: reg}.SavedPermission(st)
	var goal *config.SavedGoal
	if st.Goal != nil {
		cp := *st.Goal
		goal = &cp
	}

	th := &Thread{
		History:           st.History,
		ID:                st.ID,
		RepoID:            st.RepoID,
		RepoName:          repoName,
		Title:             st.Title,
		CustomTitle:       st.CustomTitle,
		Snippet:           snippet,
		Branch:            branchName,
		BaseBranch:        firstNonEmptyStr(st.BaseBranch, "main"),
		WorktreePath:      st.WorktreePath,
		Workspace:         st.Workspace,
		Provider:          st.Provider,
		Model:             modelName,
		ModelID:           st.ModelID,
		Effort:            st.Effort,
		ServiceTier:       st.ServiceTier,
		Pinned:            st.Pinned,
		Goal:              goal,
		HandoffSource:     st.HandoffSource,
		HandoffGoal:       st.HandoffGoal,
		ContextWindowID:   st.ContextWindowID,
		LastActiveUnix:    st.LastActiveUnix,
		SidebarGroup:      st.SidebarGroup,
		SidebarBadge:      st.SidebarBadge,
		SourcePlugin:      st.SourcePlugin,
		PersonaEntityID:   st.PersonaEntityID,
		HiddenFromSidebar: st.HiddenFromSidebar,
		ContextUsed:       contextUsed,
		ContextWindow:     contextWindow,
		PermissionMode:    permMode,
		SessionID:         st.SessionID,
		Unread:            st.Unread,
		Status:            "ready",
		UpdatedAt:         updatedAt,
		Added:             savedAdd,
		Deleted:           savedDel,
		PRNumber:          prNumber,
		PRURL:             prURL,
		Messages:          msgs,
		ReviewNotes:       slices.Clone(st.ReviewNotes),
	}
	if len(st.Messages) > 0 {
		RestoreQueue(th, st.Messages[len(st.Messages)-1].Queue)
	}
	return th
}

// HydratePreferences converts persisted config.Preferences repos and threads
// into canonical core.Repo and core.Thread values.
func HydratePreferences(p config.Preferences, prefsPath string, reg *agent.ProviderRegistry) ([]Repo, []*Thread) {
	repos := make([]Repo, 0, len(p.Repos))
	repoNameByID := make(map[string]string, len(p.Repos))
	for _, sr := range p.Repos {
		r := HydrateSavedRepo(sr)
		repos = append(repos, r)
		repoNameByID[r.ID] = r.Name
	}
	threads := make([]*Thread, 0, len(p.Threads))
	for _, st := range p.Threads {
		repoName := repoNameByID[st.RepoID]
		if repoName == "" {
			repoName = st.RepoID
		}
		threads = append(threads, HydrateSavedThread(st, repoName, prefsPath, reg))
	}
	return repos, threads
}

// RestorePreferences builds a fresh workspace and atomically publishes it
// after projection. The synchronous callback borrows the unpublished data
// read-only, without holding the engine lock or copying entire transcripts.
// Callers must detach mutable fields retained beyond the callback.
func (e *Engine) RestorePreferences(p config.Preferences, project func([]Repo, []*Thread)) {
	e.mu.RLock()
	path, reg := e.prefsPath, e.registryLocked()
	e.mu.RUnlock()
	repos, threads := HydratePreferences(p, path, reg)
	project(repos, threads)
	e.mu.Lock()
	e.workspace = WorkspaceService{repos: repos}
	e.threads = threads
	e.mu.Unlock()
}

// HydrateFromPreferences also returns cloned slices to callers that need
// their own copy of the restored workspace.
func (e *Engine) HydrateFromPreferences(p config.Preferences) ([]Repo, []*Thread) {
	var outRepos []Repo
	var outThreads []*Thread
	e.RestorePreferences(p, func(repos []Repo, threads []*Thread) {
		outRepos = cloneRepos(repos)
		outThreads = make([]*Thread, len(threads))
		for i, th := range threads {
			cp := *th
			cp.Messages = slices.Clone(th.Messages)
			cp.ReviewNotes = slices.Clone(th.ReviewNotes)
			outThreads[i] = &cp
		}
	})
	return outRepos, outThreads
}

// ExportWorkspace exports the Engine's repos, thread index entries, and
// per-thread message transcripts in canonical config.Saved* format.
func (e *Engine) ExportWorkspace() ([]config.SavedRepo, []config.SavedThread, map[string][]config.SavedMessage) {
	e.mu.RLock()
	reg := e.registryLocked()
	repos := make([]config.SavedRepo, 0, len(e.workspace.repos))
	for _, r := range e.workspace.repos {
		repos = append(repos, ExportSavedRepo(r))
	}
	threads := make([]config.SavedThread, 0, len(e.threads))
	msgsByThread := make(map[string][]config.SavedMessage, len(e.threads))
	for _, th := range e.threads {
		threads = append(threads, ExportSavedThread(th, reg))
		if msgs := ExportSavedMessages(th); len(msgs) > 0 {
			msgsByThread[th.ID] = msgs
		}
	}
	e.mu.RUnlock()

	// Legacy consumers expect a bounded window. Fetch only the missing
	// portion after releasing the lock. On a read error keep the live tail.
	for i := range threads {
		th := &threads[i]
		h := th.History
		th.History = nil
		tail := msgsByThread[th.ID]
		if h == nil || len(tail) >= maxSavedThreadMessages {
			continue
		}
		prefix, _, err := storage.ReadPage(e.closeCtx, e.prefsPath, th.ID, h.Count, maxSavedThreadMessages-len(tail), "")
		if err == nil {
			msgsByThread[th.ID] = append(prefix, tail...)
		}
	}
	return repos, threads, msgsByThread
}
