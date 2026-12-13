package mycodeui

import (
	"fmt"
	"slices"
	"strings"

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
	prompt := strings.TrimSpace(tab.NewPrompt)
	atts := cloneAttachments(tab.Attachments)
	if prompt == "" && len(atts) == 0 {
		a.toast(a.t("toast.emptyPrompt"))
		return
	}
	model := a.syncBlankAgent(tab)
	if agent.IsGoalCommand(agent.Provider(model.Provider), prompt) && len(atts) > 0 {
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
	} else if tab.TargetWorktreePath != "" && effectiveMode == NewSessionWorktree {
		effectiveMode = NewSessionExistingWorktree
	}

	titleSrc := prompt
	if titleSrc == "" && len(atts) > 0 {
		titleSrc = atts[0].Name
	}
	title := promptTitle(titleSrc)
	agentPrompt, imagePaths := buildAgentPromptWithAttachments(prompt, atts)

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
			ID:          id,
			Title:       title,
			Workspace:   WorkspaceQuick,
			Provider:    model.Provider,
			ModelID:     modelID,
			Effort:      effort,
			ServiceTier: tab.NewServiceTier,
			ModelLabel:  displayLabel,
			Mode:        mode,
			Status:      StatusRunning,
			Elapsed:     "0m 00s",
			IsDemo:      isDemo,
			Messages: []*Message{
				{ID: a.nextID("msg-u"), IsUser: true, Text: prompt, Attachments: atts},
				reply,
			},
		}
		if th.IsDemo || a.Runner == nil {
			reply.Text = a.tf("reply.startedQuickChat", map[string]any{
				"model": displayLabel,
			})
			th.Status = StatusReady
		}
		a.Threads = append([]*Thread{th}, a.Threads...)
		tab.bindThread(th)
		tab.NewPrompt = ""
		tab.Attachments = nil
		tab.clearWorktreeTarget()
		tab.ForceScrollBottom = true
		a.ActiveThreadID = th.ID
		a.ActiveFileIdx = 0
		if !th.IsDemo {
			a.savePreferences()
		}
		if !th.IsDemo && a.Runner != nil {
			a.launchAgentTurnWithImages(th, reply, agentPrompt, imagePaths)
		}
		return
	}

	if len(a.Repos) == 0 {
		a.toast(a.t("sidebar.addRepoTitle"))
		return
	}
	repo := a.Repos[tab.NewRepoIdx%len(a.Repos)]
	if repo.NonGit {
		// Non-Git and multi-repo parent folders always launch directly in the folder.
		effectiveMode = NewSessionMainRepo
	}
	bases := a.repoBranches(repo)
	base := ""
	if len(bases) > 0 {
		base = bases[tab.NewBranchIdx%len(bases)]
	}
	slug := a.branchSlugForPrompt(titleSrc)
	branch := "task/" + slug
	if !repo.NonGit {
		a.rememberRepoBranch(repo, base)
	}
	a.rememberModelSelection(model.Provider, modelID, effort, !repo.IsDemo)
	a.rememberModeSelection(model.Provider, mode, !repo.IsDemo)

	// Case 1: Main repository checkout or local folder directory (no new `git worktree add`).
	if effectiveMode == NewSessionMainRepo {
		mainBranch := ""
		if !repo.NonGit {
			mainBranch = repo.BaseBranch
			if mainBranch == "" {
				mainBranch = base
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
			IsDemo:       repo.IsDemo,
			Messages: []*Message{
				{ID: a.nextID("msg-u"), IsUser: true, Text: prompt, Attachments: atts},
				reply,
			},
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
		tab.bindThread(th)
		tab.NewPrompt = ""
		tab.Attachments = nil
		tab.clearWorktreeTarget()
		tab.ForceScrollBottom = true
		a.ActiveThreadID = th.ID
		a.ActiveFileIdx = 0
		if !th.IsDemo {
			a.savePreferences()
		}
		if !th.IsDemo && a.Runner != nil {
			a.launchAgentTurnWithImages(th, reply, agentPrompt, imagePaths)
			if a.threadHasGitDiffs(th) {
				a.refreshThreadDiffsAsync(th, nil, false)
			}
		}
		return
	}

	// Case 2: Existing linked worktree (chosen from canvas or sidebar "+" button).
	if effectiveMode == NewSessionExistingWorktree {
		if tab.TargetWorktreePath == "" {
			a.syncExistingWorktreeTarget(tab, repo)
		}
		if tab.TargetWorktreePath == "" {
			a.toast(a.t("toast.noExistingWorktree"))
			return
		}
		targetRepoID := tab.TargetRepoID
		if targetRepoID == "" {
			targetRepoID = repo.ID
		}
		targetBranch := tab.TargetBranch
		if targetBranch == "" {
			targetBranch = branch
		}
		targetBase := tab.TargetBaseBranch
		if targetBase == "" {
			targetBase = base
		}
		reply := &Message{
			ID:           a.nextID("msg-a"),
			ThinkingLive: !tab.TargetIsDemo && a.Runner != nil,
		}
		th := &Thread{
			ID:           id,
			RepoID:       targetRepoID,
			Title:        title,
			Branch:       targetBranch,
			BaseBranch:   targetBase,
			WorktreePath: tab.TargetWorktreePath,
			Workspace:    WorkspaceWorktree,
			Provider:     model.Provider,
			ModelID:      modelID,
			Effort:       effort,
			ServiceTier:  tab.NewServiceTier,
			ModelLabel:   displayLabel,
			Mode:         mode,
			Status:       StatusRunning,
			Elapsed:      "0m 00s",
			IsDemo:       tab.TargetIsDemo,
			Messages: []*Message{
				{ID: a.nextID("msg-u"), IsUser: true, Text: prompt, Attachments: atts},
				reply,
			},
		}
		if th.IsDemo || a.Runner == nil {
			reply.Text = a.tf("reply.openedInWorktree", map[string]any{
				"branch": targetBranch,
				"model":  displayLabel,
			})
			th.Status = StatusReady
		}
		a.Threads = append([]*Thread{th}, a.Threads...)
		tab.bindThread(th)
		tab.NewPrompt = ""
		tab.Attachments = nil
		tab.clearWorktreeTarget()
		tab.ForceScrollBottom = true
		a.ActiveThreadID = th.ID
		a.ActiveFileIdx = 0
		if !th.IsDemo && a.Runner != nil {
			a.savePreferences()
			a.launchAgentTurnWithImages(th, reply, agentPrompt, imagePaths)
			a.refreshThreadDiffsAsync(th, nil, false)
		}
		return
	}

	a.rememberRepoBranch(repo, base)

	// Case 3: New isolated Git worktree.
	if !repo.IsDemo && a.Runner != nil {
		wt := a.computeWorktreePath(repo, slug)
		reply := &Message{
			ID:           a.nextID("msg-a"),
			ThinkingLive: true,
		}
		th := &Thread{
			ID:           id,
			RepoID:       repo.ID,
			Title:        title,
			Branch:       branch,
			BaseBranch:   base,
			WorktreePath: wt,
			Workspace:    WorkspaceWorktree,
			Provider:     model.Provider,
			ModelID:      modelID,
			Effort:       effort,
			ServiceTier:  tab.NewServiceTier,
			ModelLabel:   displayLabel,
			Mode:         mode,
			Status:       StatusRunning,
			Elapsed:      "0m 00s",
			IsDemo:       false,
			Messages: []*Message{
				{ID: a.nextID("msg-u"), IsUser: true, Text: prompt, Attachments: atts},
				reply,
			},
		}
		a.Threads = append([]*Thread{th}, a.Threads...)
		tab.bindThread(th)
		tab.NewPrompt = ""
		tab.Attachments = nil
		tab.ForceScrollBottom = true
		a.ActiveThreadID = th.ID
		a.ActiveFileIdx = 0
		a.startRealWorktreeAndAgentWithImages(repo, th, reply, agentPrompt, imagePaths)
		return
	}

	wt := repo.Path + "/.worktrees/" + slug
	draft := fmt.Sprintf("package %s\n\nimport \"context\"\n\n// Draft scaffold generated by %s.\nfunc Execute(ctx context.Context) error {\n\treturn nil\n}\n", sanitizePkg(slug), model.CLI)
	th := &Thread{
		ID:           id,
		RepoID:       repo.ID,
		Title:        title,
		Branch:       branch,
		BaseBranch:   base,
		WorktreePath: wt,
		Workspace:    WorkspaceWorktree,
		Provider:     model.Provider,
		ModelID:      modelID,
		Effort:       effort,
		ServiceTier:  tab.NewServiceTier,
		ModelLabel:   displayLabel,
		Mode:         mode,
		Status:       StatusRunning,
		Elapsed:      "0m 02s",
		IsDemo:       true,
		Files: []*DiffFile{
			newDiffFile("handler.go", "internal/"+slug+"/handler.go", "A", "", draft),
		},
		Messages: []*Message{
			{ID: a.nextID("msg-u"), IsUser: true, Text: prompt, Attachments: atts},
			{
				ID:           a.nextID("msg-a"),
				ThinkingLive: true,
				Text: a.tf("reply.startedWorktree", map[string]any{
					"repo":   repo.Name,
					"branch": branch,
					"model":  model.Label,
				}),
				Tools: &ToolCallGroup{
					ID:    a.nextID("tg"),
					Label: "Using 1 tool",
					Open:  true,
					Items: []*ToolCallItem{
						{
							ID:      a.nextID("tc"),
							Kind:    "search",
							Label:   "Scanning " + repo.Name + " worktree",
							Meta:    "running",
							Running: true,
							Detail:  fmt.Sprintf("git worktree add -b %s %s origin/%s", branch, wt, base),
						},
					},
				},
			},
		},
		TerminalLogs: []string{
			fmt.Sprintf("[worktree] git worktree add -b %s %s origin/%s", branch, wt, base),
			fmt.Sprintf("$ %s %q", model.CLI, prompt),
		},
	}

	a.Threads = append([]*Thread{th}, a.Threads...)
	tab.bindThread(th)
	tab.NewPrompt = ""
	tab.Attachments = nil
	tab.ForceScrollBottom = true
	a.ActiveThreadID = th.ID
	a.ActiveFileIdx = 0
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

func (a *App) openNewWorktreeModal(repo Repo) {
	a.closeTabContextMenu()
	a.closeModelPicker()
	a.SimplePicker.Open = false

	base := ""
	targetMode := 0
	if repo.NonGit {
		targetMode = 1
	} else {
		base = a.preferredBaseBranch(repo)
	}
	prov := a.preferredAgent(a.selectableAgents()).Provider
	a.NewWorktree = NewWorktreeModalState{
		Open:           true,
		RepoID:         repo.ID,
		RepoName:       repo.Name,
		TargetMode:     targetMode,
		BranchName:     "",
		BaseBranch:     base,
		BranchDropOpen: false,
		BranchSearch:   "",
		AgentDropOpen:  false,
		Provider:       prov,
		ModelID:        a.defaultModelIDFor(prov),
		Effort:         a.defaultEffortFor(prov),
		ModelSearch:    "",
	}
}

func (a *App) submitNewWorktreeModal(repo Repo, openInTUI bool) {
	prov := a.NewWorktree.Provider
	if openInTUI && !a.canSelectAgent(prov) {
		a.toast(a.agentUnavailableLabel(""))
		return
	}
	rawBranch := strings.TrimSpace(a.NewWorktree.BranchName)
	baseBranch := strings.TrimSpace(a.NewWorktree.BaseBranch)
	if baseBranch == "" && !repo.NonGit {
		branches := a.repoBranches(repo)
		if len(branches) > 0 {
			baseBranch = branches[0]
		}
	}
	modelID := strings.TrimSpace(a.NewWorktree.ModelID)
	effort := strings.TrimSpace(a.NewWorktree.Effort)
	if prov == "" {
		// Opening the worktree in chat creates only the Git worktree. It can
		// keep a configured agent for when its CLI becomes available.
		prov = a.preferredAgent(a.enabledModels()).Provider
		modelID = a.defaultModelIDFor(prov)
		effort = a.defaultEffortFor(prov)
	}
	targetMode := a.NewWorktree.TargetMode
	if repo.NonGit {
		targetMode = 1
	}
	a.NewWorktree.Open = false
	a.NewWorktree.BranchDropOpen = false
	a.NewWorktree.AgentDropOpen = false

	displayLabel := a.composerModelLabel(prov, modelID, effort, false)
	mode := a.defaultModeFor(prov)
	if a.RepoCollapsed != nil {
		a.RepoCollapsed[repo.ID] = false
	}
	if a.NewWorktree.Provider != "" {
		a.rememberModelSelection(prov, modelID, effort, !repo.IsDemo)
	}

	// Direct Main Directory / Local Folder session: attach to repo.Path without creating a worktree.
	if targetMode == 1 {
		mainBranch := ""
		title := repo.Name
		if !repo.NonGit {
			mainBranch = repo.BaseBranch
			if mainBranch == "" {
				mainBranch = baseBranch
			}
			title = mainBranch
		}
		th := &Thread{
			ID:           a.nextID("th"),
			RepoID:       repo.ID,
			Title:        title,
			Branch:       mainBranch,
			BaseBranch:   mainBranch,
			WorktreePath: repo.Path,
			Workspace:    WorkspaceMainRepo,
			Provider:     prov,
			ModelID:      modelID,
			Effort:       effort,
			ServiceTier:  a.NewWorktree.ServiceTier,
			ModelLabel:   displayLabel,
			Mode:         mode,
			Status:       StatusReady,
			IsDemo:       repo.IsDemo,
		}
		a.Threads = append([]*Thread{th}, a.Threads...)
		pane := a.focusedPane()
		a.openThreadInPane(pane, th.ID)
		if openInTUI {
			if tab := pane.currentTab(); tab != nil {
				tab.ViewMode = 1
			}
			a.ensureAgentTUI(th, false)
		}
		if !repo.IsDemo {
			a.savePreferences()
			if a.threadHasGitDiffs(th) {
				a.refreshThreadDiffsAsync(th, nil, false)
			}
		}
		return
	}

	var slug, branch string
	if rawBranch == "" {
		slug = a.nextCodenameSlug()
		branch = "feat/" + slug
	} else if strings.Contains(rawBranch, "/") {
		branch = rawBranch
		slug = slugifyBranch(rawBranch)
	} else {
		slug = slugifyBranch(rawBranch)
		branch = "feat/" + slug
	}

	a.rememberRepoBranch(repo, baseBranch)

	wt := repo.Path + "/.worktrees/" + slug
	if !repo.IsDemo {
		wt = a.computeWorktreePath(repo, slug)
	}
	th := &Thread{
		ID:           a.nextID("th"),
		RepoID:       repo.ID,
		Title:        slug,
		Branch:       branch,
		BaseBranch:   baseBranch,
		WorktreePath: wt,
		Workspace:    WorkspaceWorktree,
		Provider:     prov,
		ModelID:      modelID,
		Effort:       effort,
		ServiceTier:  a.NewWorktree.ServiceTier,
		ModelLabel:   displayLabel,
		Mode:         mode,
		Status:       StatusReady,
		IsDemo:       repo.IsDemo,
	}
	a.Threads = append([]*Thread{th}, a.Threads...)
	pane := a.focusedPane()
	a.openThreadInPane(pane, th.ID)
	if openInTUI {
		if tab := pane.currentTab(); tab != nil {
			tab.ViewMode = 1
		}
	}
	if !repo.IsDemo {
		// Defer launching the interactive TUI until git worktree add has finished
		// creating the directory on disk so the CLI never starts in the wrong CWD.
		th.WorktreeCreating = true
		a.createStandaloneWorktreeAsync(repo, th, openInTUI)
	} else if openInTUI {
		a.ensureAgentTUI(th, false)
	}
}

// deleteSessionOnly removes a single agent conversation inside a multi-session
// worktree without deleting the underlying Git worktree or branch on disk.
func (a *App) togglePinThread(id string) {
	t := a.threadByID(id)
	if t == nil {
		return
	}
	t.Pinned = !t.Pinned
	if !t.IsDemo {
		a.savePreferences()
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
		removedIDs = append(removedIDs, th.ID)
	}
	a.Threads = slices.DeleteFunc(a.Threads, func(x *Thread) bool { return x.RepoID == repoID })
	for _, tid := range removedIDs {
		a.removeThreadFromTabs(tid)
	}
	a.Repos = removeRepoByID(a.Repos, repoID)
	a.ensureEngine().RemoveRepo(repoID)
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
