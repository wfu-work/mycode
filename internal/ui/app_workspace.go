package mycodeui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"mycode/internal/agent"
	"mycode/internal/git"
)

type existingWorktreeOption struct {
	RepoID       string
	Branch       string
	ShortBranch  string
	BaseBranch   string
	WorktreePath string
	IsDemo       bool
}

func (a *App) existingWorktreesForRepo(repoID string) []existingWorktreeOption {
	if repoID == "" {
		return nil
	}
	seen := map[string]bool{}
	var out []existingWorktreeOption
	for _, th := range a.Threads {
		if th.RepoID != repoID || !th.isWorktree() || strings.TrimSpace(th.WorktreePath) == "" {
			continue
		}
		key := normalizeWorktreeKey(repoID, th.WorktreePath, th.Branch)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, existingWorktreeOption{
			RepoID:       repoID,
			Branch:       th.Branch,
			ShortBranch:  th.shortBranch(),
			BaseBranch:   th.BaseBranch,
			WorktreePath: th.WorktreePath,
			IsDemo:       th.IsDemo,
		})
	}
	return out
}

func (a *App) syncExistingWorktreeTarget(tab *ChatTab, repo Repo) {
	if tab == nil {
		return
	}
	opts := a.existingWorktreesForRepo(repo.ID)
	if len(opts) == 0 {
		tab.clearWorktreeTarget()
		return
	}
	if tab.TargetWorktreePath != "" && tab.TargetRepoID == repo.ID {
		curKey := normalizeWorktreeKey(repo.ID, tab.TargetWorktreePath, tab.TargetBranch)
		for _, o := range opts {
			if normalizeWorktreeKey(o.RepoID, o.WorktreePath, o.Branch) == curKey {
				return
			}
		}
	}
	first := opts[0]
	tab.TargetRepoID = first.RepoID
	tab.TargetBranch = first.Branch
	tab.TargetBaseBranch = first.BaseBranch
	tab.TargetWorktreePath = first.WorktreePath
	tab.TargetIsDemo = first.IsDemo
}

func (a *App) hasOnlyDemoRepos() bool {
	if len(a.Repos) == 0 {
		return false
	}
	for _, r := range a.Repos {
		if !r.IsDemo {
			return false
		}
	}
	return true
}

func (a *App) createThreadInTab(pane *ChatPane, tab *ChatTab) {
	if tab != nil && a.isVoiceActiveForTab(tab.ID) {
		a.commitVoiceSessionNow()
	}
	prompt := strings.TrimSpace(tab.NewPrompt)
	atts := cloneAttachments(tab.Attachments)
	refs := append([]string(nil), tab.QuotedRefs...)
	mentions := append([]AttachedMention(nil), tab.MentionChips...)
	tab.slashMenuForced = false
	if prompt == "" && len(atts) == 0 && len(mentions) == 0 {
		a.toast(a.t("toast.emptyPrompt"))
		return
	}
	if handled, rewritten := a.tryInvokePluginComposerCommand(tab, nil, prompt); handled {
		a.Sync()
		return
	} else {
		prompt = rewritten
	}
	model := a.syncBlankAgent(tab)
	if agent.IsGoalCommand(agent.Provider(model.Provider), prompt) && (len(atts) > 0 || len(refs) > 0) {
		a.toast(a.t("goal.textOnly"))
		return
	}
	if model.Provider == "" {
		a.toast(a.agentUnavailableLabel(""))
		return
	}
	a.focusPane(pane)

	effectiveMode := tab.NewSessionMode
	if len(a.Repos) == 0 {
		effectiveMode = NewSessionQuick
	}

	titleSrc := prompt
	if titleSrc == "" && len(atts) > 0 {
		titleSrc = atts[0].Name
	}
	if titleSrc == "" && len(mentions) > 0 {
		titleSrc = "@" + mentions[0].Token
	}
	title := promptTitle(titleSrc)
	displayRefs := append([]string(nil), refs...)
	for _, mc := range mentions {
		if mc.Token != "" {
			displayRefs = append(displayRefs, mc.Token)
		}
	}
	displayText := formatPromptDisplay(prompt, displayRefs)
	agentPrompt, imagePaths := buildAgentPromptWithAttachments(displayText, atts)
	if ctxBlocks := formatMentionContextBlocks(mentions); ctxBlocks != "" {
		agentPrompt = ctxBlocks + agentPrompt
	}
	persona := tab.NewSessionPersona
	if persona != nil {
		if sp := strings.TrimSpace(persona.SystemPrompt); sp != "" {
			agentPrompt = "[Persona Instructions]\n" + sp + "\n\n[User Request]\n" + agentPrompt
		}
		if title == "" && persona.Title != "" {
			title = persona.Title
		}
	}

	id := a.nextID("th")
	modelID := strings.TrimSpace(tab.NewModelID)
	if modelID == "" {
		modelID = a.defaultModelIDFor(model.Provider)
	}
	effort := strings.TrimSpace(tab.NewEffort)
	if effort == "" {
		effort = a.defaultEffortFor(model.Provider)
	}
	displayLabel := a.composerModelLabel(model.Provider, modelID, effort, false)
	mode := a.providerRegistry().NormalizePermissionMode(agent.Provider(model.Provider), tab.NewMode)

	// Case 0: Lightweight conversation without a repository or Git worktree.
	if effectiveMode == NewSessionQuick {
		isDemo := a.Runner == nil && a.hasOnlyDemoRepos()
		a.rememberModelSelection(model.Provider, modelID, effort, !isDemo)
		a.rememberModeSelection(model.Provider, mode, !isDemo)
		reply := &Message{
			ID:           a.nextID("msg-a"),
			ThinkingLive: !isDemo && a.Runner != nil,
		}
		th := &Thread{
			ID:           id,
			Title:        title,
			Workspace:    WorkspaceQuick,
			Provider:     model.Provider,
			ModelID:      modelID,
			Effort:       effort,
			ServiceTier:  tab.NewServiceTier,
			ModelLabel:   displayLabel,
			Mode:         mode,
			Status:       StatusRunning,
			Elapsed:      "0m 00s",
			LastActiveAt: time.Now(),
			IsDemo:       isDemo,
			Messages: []*Message{
				{ID: a.nextID("msg-u"), IsUser: true, Text: displayText, SentAt: a.sidebarNow(), Attachments: atts},
				reply,
			},
		}
		if persona != nil {
			th.SidebarGroup = persona.GroupKey
			th.SidebarBadge = persona.Badge
			th.SourcePlugin = persona.PluginID
			th.PersonaEntityID = persona.EntityID
		}
		if th.IsDemo || a.Runner == nil {
			reply.Text = a.tf("reply.startedQuickChat", map[string]any{
				"model": displayLabel,
			})
			th.Status = StatusReady
		}
		a.Threads = append([]*Thread{th}, a.Threads...)
		oldBlankScope := ""
		if tab.ThreadID == "" && tab.ID != "" {
			oldBlankScope = "tab:" + tab.ID
		}
		tab.bindThread(th)
		if oldBlankScope != "" {
			a.migrateRightPanelScope(oldBlankScope, "thread:"+th.ID)
		}
		tab.NewPrompt = ""
		tab.NewSessionPersona = nil
		tab.QuotedRefs = nil
		tab.MentionChips = nil
		tab.Attachments = nil
		tab.clearWorktreeTarget()
		tab.ForceScrollBottom = true
		a.ActiveThreadID = th.ID
		a.ActiveFileIdx = 0
		if !th.IsDemo {
			a.savePreferences()
		}
		if !th.IsDemo && a.Runner != nil {
			a.publishRemoteEvent("thread.created", map[string]string{"thread_id": th.ID})
			a.launchAgentTurnWithImages(th, reply, agentPrompt, imagePaths)
		}
		return
	}

	if len(a.Repos) == 0 {
		a.toast(a.t("sidebar.addRepoTitle"))
		return
	}
	repo := a.Repos[tab.NewRepoIdx%len(a.Repos)]
	a.rememberModelSelection(model.Provider, modelID, effort, !repo.IsDemo)
	a.rememberModeSelection(model.Provider, mode, !repo.IsDemo)

	// Project session: run directly inside the selected project directory (no Git worktree).
	mainBranch := ""
	if !repo.NonGit {
		mainBranch = repo.BaseBranch
		if mainBranch == "" {
			if bases := a.repoBranches(repo); len(bases) > 0 {
				mainBranch = bases[0]
			}
		}
	}
	reply := &Message{
		ID:           a.nextID("msg-a"),
		ThinkingLive: !repo.IsDemo && a.Runner != nil,
	}
	th := &Thread{
		ID:           id,
		RepoID:       repo.ID,
		Title:        title,
		Branch:       mainBranch,
		BaseBranch:   mainBranch,
		WorktreePath: repo.Path,
		Workspace:    WorkspaceMainRepo,
		Provider:     model.Provider,
		ModelID:      modelID,
		Effort:       effort,
		ServiceTier:  tab.NewServiceTier,
		ModelLabel:   displayLabel,
		Mode:         mode,
		Status:       StatusRunning,
		Elapsed:      "0m 00s",
		LastActiveAt: time.Now(),
		IsDemo:       repo.IsDemo,
		Messages: []*Message{
			{ID: a.nextID("msg-u"), IsUser: true, Text: displayText, SentAt: a.sidebarNow(), Attachments: atts},
			reply,
		},
	}
	if persona != nil {
		th.SidebarGroup = persona.GroupKey
		th.SidebarBadge = persona.Badge
		th.SourcePlugin = persona.PluginID
		th.PersonaEntityID = persona.EntityID
	}
	if th.IsDemo || a.Runner == nil {
		if repo.NonGit {
			reply.Text = a.tf("reply.openedInFolder", map[string]any{
				"folder": repo.Name,
				"model":  displayLabel,
			})
		} else {
			reply.Text = a.tf("reply.openedInMainRepo", map[string]any{
				"repo":   repo.Name,
				"branch": mainBranch,
				"model":  displayLabel,
			})
		}
		th.Status = StatusReady
	}
	a.Threads = append([]*Thread{th}, a.Threads...)
	oldBlankScope := ""
	if tab.ThreadID == "" && tab.ID != "" {
		oldBlankScope = "tab:" + tab.ID
	}
	tab.bindThread(th)
	if oldBlankScope != "" {
		a.migrateRightPanelScope(oldBlankScope, "thread:"+th.ID)
	}
	tab.NewPrompt = ""
	tab.NewSessionPersona = nil
	tab.QuotedRefs = nil
	tab.MentionChips = nil
	tab.Attachments = nil
	tab.clearWorktreeTarget()
	tab.ForceScrollBottom = true
	a.ActiveThreadID = th.ID
	a.ActiveFileIdx = 0
	if !th.IsDemo {
		a.savePreferences()
	}
	if !th.IsDemo && a.Runner != nil {
		a.publishRemoteEvent("thread.created", map[string]string{"thread_id": th.ID})
		a.launchAgentTurnWithImages(th, reply, agentPrompt, imagePaths)
		if a.threadHasGitDiffs(th) {
			a.refreshThreadDiffsAsync(th, nil, false)
		}
	}
}

func (a *App) simulateBackgroundHook() {
	c := a.uiCtx
	var target *Thread
	for _, t := range a.Threads {
		if t.ID != a.ActiveThreadID {
			target = t
			break
		}
	}
	if target == nil {
		target = a.activeThread()
	}
	if target == nil {
		return
	}
	headline := "Run git push -u origin " + target.Branch
	target.Status = StatusWaiting
	target.Messages = append(target.Messages, &Message{
		ID:   a.nextID("msg-hook"),
		Text: a.t("reply.hookPushPrompt"),
		Approvals: []*ApprovalCard{{
			ID:       a.nextID("ap"),
			Risk:     "high",
			Headline: headline,
			Note:     a.t("reply.hookPushNote"),
			Params: []ApprovalParam{
				{Key: "Worktree", Value: target.WorktreePath},
				{Key: "Branch", Value: target.Branch},
			},
			State: ApprovalPending,
		}},
	})
	tid := target.ID
	c.ToastAction(
		a.tf("toast.hookWaiting", map[string]any{"title": target.Title}),
		a.t("toast.hookAction"),
		func() { a.selectThread(tid) },
	)
}

// ConfirmDeleteState guards destructive Git worktree removal with a modal.
type ConfirmDeleteState struct {
	Open         bool
	ThreadID     string
	Branch       string
	WorktreePath string
	Checking     bool
	Removing     bool
	Inspection   git.WorktreeRemoval
	Err          error
	request      string
}

func (a *App) requestDeleteWorktree(t *Thread) {
	// Never offer destructive worktree removal on a main repo checkout or quick chat.
	if t == nil || !t.isWorktree() {
		return
	}
	a.closeTabContextMenu()
	a.closeModelPicker()
	a.SimplePicker.Open = false
	a.ConfirmDelete = ConfirmDeleteState{
		Open:         true,
		ThreadID:     t.ID,
		Branch:       t.Branch,
		WorktreePath: t.WorktreePath,
	}
	a.inspectWorktreeRemoval(t)
}

func (a *App) openCommitModal(t *Thread) {
	if t == nil {
		return
	}
	a.closeTabContextMenu()
	a.closeModelPicker()
	a.SimplePicker.Open = false
	msg := strings.TrimSpace(t.Title)
	if msg == "" {
		msg = "chore: update " + t.shortBranch()
	}
	a.CommitModal = CommitModalState{
		Open:      true,
		ThreadID:  t.ID,
		Branch:    t.Branch,
		FileCount: len(t.Files),
		Message:   msg,
		Push:      true,
	}
}

func repoBranchMemoryKey(r Repo) string {
	if p := strings.TrimSpace(r.Path); p != "" {
		return p
	}
	return r.ID
}

func (a *App) rememberRepoBranch(r Repo, branch string) {
	branch = strings.TrimSpace(branch)
	if branch == "" {
		return
	}
	key := repoBranchMemoryKey(r)
	if key == "" {
		return
	}
	if a.LastBaseBranches == nil {
		a.LastBaseBranches = map[string]string{}
	}
	if a.LastBaseBranches[key] == branch {
		return
	}
	a.LastBaseBranches[key] = branch
	if !r.IsDemo {
		a.savePreferences()
	}
}

func (a *App) preferredBaseBranch(r Repo) string {
	branches := a.repoBranches(r)
	if key := repoBranchMemoryKey(r); key != "" && a.LastBaseBranches != nil {
		if saved := strings.TrimSpace(a.LastBaseBranches[key]); saved != "" {
			if len(branches) == 0 || slices.Contains(branches, saved) {
				return saved
			}
		}
	}
	if len(branches) > 0 {
		return branches[0]
	}
	return "main"
}

func (a *App) preferredBranchIndex(r Repo) int {
	branches := a.repoBranches(r)
	want := a.preferredBaseBranch(r)
	for i, b := range branches {
		if b == want {
			return i
		}
	}
	return 0
}

func (a *App) rememberModelSelection(prov Provider, modelID, effort string, persist bool) {
	if prov == "" {
		return
	}
	modelID = strings.TrimSpace(modelID)
	effort = strings.TrimSpace(effort)
	if a.DefaultModels == nil {
		a.DefaultModels = map[Provider]string{}
	}
	if a.DefaultEfforts == nil {
		a.DefaultEfforts = map[Provider]string{}
	}
	changed := a.LastProvider != prov || a.DefaultModels[prov] != modelID || a.DefaultEfforts[prov] != effort
	a.LastProvider = prov
	a.DefaultModels[prov] = modelID
	a.DefaultEfforts[prov] = effort
	if persist && changed {
		a.savePreferences()
	}
}

func (a *App) rememberModeSelection(prov Provider, mode agent.PermissionMode, persist bool) {
	if prov == "" {
		return
	}
	norm := a.providerRegistry().NormalizePermissionMode(agent.Provider(prov), mode)
	if a.DefaultModes == nil {
		a.DefaultModes = map[Provider]agent.PermissionMode{}
	}
	changed := a.DefaultModes[prov] != norm
	a.DefaultModes[prov] = norm
	if persist && changed {
		a.savePreferences()
	}
}

// togglePinThread toggles a session's pinned state in the sidebar.
func (a *App) togglePinThread(id string) {
	t := a.threadByID(id)
	if t == nil {
		return
	}
	t.Pinned = !t.Pinned
	if !t.IsDemo {
		a.savePreferences()
		a.publishRemoteEvent("thread.updated", map[string]string{"thread_id": t.ID})
	}
	a.markSidebar()
}

func (a *App) deleteSessionOnly(id string) {
	t := a.threadByID(id)
	if t == nil {
		return
	}
	if a.stopBackgroundBefore(func() { a.deleteSessionOnly(id) }, t) {
		return
	}
	a.closeBackgroundThread(t)
	t.cancelTurn()
	if t.Term != nil {
		t.Term.Close()
		t.Term = nil
	}
	t.closeAgentTUI()
	title := t.displayTitle()
	a.Threads = slices.DeleteFunc(a.Threads, func(x *Thread) bool { return x.ID == id })
	a.cleanupThreadViewState(t)
	a.removeThreadFromTabs(id)
	if len(a.Threads) > 0 && a.threadByID(a.ActiveThreadID) == nil {
		a.ActiveThreadID = a.Threads[0].ID
	} else if len(a.Threads) == 0 {
		a.ActiveThreadID = ""
	}
	a.ActiveFileIdx = 0
	if !t.IsDemo {
		a.savePreferences()
		a.publishRemoteEvent("workspace.updated", map[string]string{"thread_id": id})
	}
	_ = title
}

func (a *App) forgetWorktree(id string) {
	t := a.threadByID(id)
	if t == nil {
		return
	}
	// Main-repo and quick-chat sessions do not own an isolated worktree; delete
	// only the single conversation without touching sibling sessions or disk files.
	if !t.isWorktree() {
		a.deleteSessionOnly(id)
		return
	}
	targetKey := threadWorktreeKey(t)
	isDemo := t.IsDemo

	siblings := slices.Collect(func(yield func(*Thread) bool) {
		for _, thread := range a.Threads {
			if thread.isWorktree() && threadWorktreeKey(thread) == targetKey && !yield(thread) {
				return
			}
		}
	})
	if a.stopBackgroundBefore(func() { a.forgetWorktree(id) }, siblings...) {
		return
	}
	// Deleting a worktree removes all sibling sessions sharing that worktree.
	var removedIDs []string
	for _, th := range a.Threads {
		if !th.isWorktree() || threadWorktreeKey(th) != targetKey {
			continue
		}
		a.closeBackgroundThread(th)
		th.cancelTurn()
		if closer, ok := a.Runner.(interface{ CloseThread(string) }); ok {
			closer.CloseThread(th.ID)
		}
		if th.Term != nil {
			th.Term.Close()
			th.Term = nil
		}
		th.closeAgentTUI()
		a.cleanupThreadViewState(th)
		removedIDs = append(removedIDs, th.ID)
	}
	a.Threads = slices.DeleteFunc(a.Threads, func(x *Thread) bool {
		return x.isWorktree() && threadWorktreeKey(x) == targetKey
	})
	for _, rid := range removedIDs {
		a.removeThreadFromTabs(rid)
	}
	if len(a.Threads) > 0 && a.threadByID(a.ActiveThreadID) == nil {
		a.ActiveThreadID = a.Threads[0].ID
	} else if len(a.Threads) == 0 {
		a.ActiveThreadID = ""
	}
	a.ActiveFileIdx = 0
	if !isDemo {
		a.savePreferences()
		a.publishRemoteEvent("workspace.updated", map[string]string{"thread_id": id})
	}
}

// removeRepo unregisters a repository from MyCode's sidebar and closes its open
// session tabs without deleting any files or Git worktrees on disk.
func (a *App) removeRepo(repoID string) {
	repo := a.repoByID(repoID)
	if repo == nil {
		return
	}
	repoName := repo.Name
	isDemo := repo.IsDemo
	var threads []*Thread
	for _, thread := range a.Threads {
		if thread.RepoID == repoID {
			threads = append(threads, thread)
		}
	}
	if a.stopBackgroundBefore(func() { a.removeRepo(repoID) }, threads...) {
		return
	}
	if a.ProjectFilterID == repoID {
		a.ProjectFilterID = ""
	}

	var removedIDs []string
	for _, th := range a.Threads {
		if th.RepoID != repoID {
			continue
		}
		a.closeBackgroundThread(th)
		th.cancelTurn()
		if closer, ok := a.Runner.(interface{ CloseThread(string) }); ok {
			closer.CloseThread(th.ID)
		}
		if th.Term != nil {
			th.Term.Close()
			th.Term = nil
		}
		th.closeAgentTUI()
		a.cleanupThreadViewState(th)
		removedIDs = append(removedIDs, th.ID)
	}
	a.Threads = slices.DeleteFunc(a.Threads, func(x *Thread) bool { return x.RepoID == repoID })
	for _, tid := range removedIDs {
		a.removeThreadFromTabs(tid)
	}
	a.Repos = removeRepoByID(a.Repos, repoID)
	if !isDemo {
		a.ensureEngine().RemoveRepo(repoID)
	}
	if len(a.Threads) > 0 && a.threadByID(a.ActiveThreadID) == nil {
		a.ActiveThreadID = a.Threads[0].ID
	} else if len(a.Threads) == 0 {
		a.ActiveThreadID = ""
	}
	a.ActiveFileIdx = 0
	if !isDemo {
		a.savePreferences()
	}
	_ = repoName
}

var mycodeCodenames = []string{
	"swift-harbor", "calm-reef", "coral-bay", "silver-tide",
	"cobalt-creek", "amber-wave", "clear-inlet", "pine-fjord",
	"bright-pier", "mist-shoal", "cedar-brook", "north-wind",
}

func (a *App) nextCodenameSlug() string {
	used := map[string]bool{}
	for _, th := range a.Threads {
		used[th.shortBranch()] = true
		used[th.Branch] = true
	}
	for i := 0; i < len(mycodeCodenames); i++ {
		cand := mycodeCodenames[(a.seq+i)%len(mycodeCodenames)]
		if !used[cand] && !used["feat/"+cand] {
			return cand
		}
	}
	return fmt.Sprintf("mycode-%d", a.seq+1)
}

func (a *App) branchSlugForPrompt(prompt string) string {
	if s := slugifyBranchRaw(prompt); s != "" {
		return s
	}
	return a.nextCodenameSlug()
}

func slugifyBranch(s string) string {
	if out := slugifyBranchRaw(s); out != "" {
		return out
	}
	return mycodeCodenames[0]
}

func slugifyBranchRaw(s string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
		if b.Len() >= 22 {
			break
		}
	}
	return strings.Trim(b.String(), "-")
}

func sanitizePkg(slug string) string {
	var b strings.Builder
	for _, r := range slug {
		if r >= 'a' && r <= 'z' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "task"
	}
	return b.String()
}

func promptTitle(text string) string {
	return truncateRunes(strings.Join(strings.Fields(text), " "), 44)
}

func truncateRunes(s string, maxLen int) string {
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return string(r[:maxLen]) + "…"
}
