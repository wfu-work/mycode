package mycodeui

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/git"
	"mycode/internal/i18n"
)

type captureRunner struct {
	mu       sync.Mutex
	requests []agent.RunRequest
	onStart  func(req agent.RunRequest)
	finished chan<- struct{}
}

func (r *captureRunner) Start(_ context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	r.mu.Lock()
	r.requests = append(r.requests, req)
	hook := r.onStart
	r.mu.Unlock()

	if hook != nil {
		hook(req)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		onEvent(agent.Event{Kind: agent.EventSession, SessionID: "sess-synth-1"})
		onEvent(agent.Event{Kind: agent.EventText, Text: "Synthetic reply for " + req.Prompt})
		onEvent(agent.Event{Kind: agent.EventDone})
		if r.finished != nil {
			r.finished <- struct{}{}
		}
	}()
	return agent.NewRunHandle(func() {}, done), nil
}

func (r *captureRunner) lastRequest() (agent.RunRequest, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.requests) == 0 {
		return agent.RunRequest{}, false
	}
	return r.requests[len(r.requests)-1], true
}

func TestBlankCanvasFourModesSwitchAndLaunch(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")

	// Open a fresh New Chat tab and capture the 4-mode switcher canvas.
	if err := tester.Click("新对话"); err != nil {
		t.Fatalf("click 新对话: %v", err)
	}
	if app.activeTab().NewSessionMode != NewSessionWorktree {
		t.Fatalf("expected default NewSessionWorktree, got %v", app.activeTab().NewSessionMode)
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-blank-4modes-light-zh.png"), tester.Image())
	}

	// 1. Switch to Existing Worktree mode, open the worktree picker, choose jwt-refresh-lock, and launch.
	if err := tester.Click("已有 Worktree"); err != nil {
		t.Fatalf("click 已有 Worktree: %v", err)
	}
	tab := app.activeTab()
	if tab.NewSessionMode != NewSessionExistingWorktree || tab.TargetBranch != "feat/api-rate-limit" {
		t.Fatalf("expected auto-selected feat/api-rate-limit, got mode=%v branch=%q", tab.NewSessionMode, tab.TargetBranch)
	}
	if err := tester.Click("api-rate-limit ▾"); err != nil {
		t.Fatalf("open existing worktree picker: %v", err)
	}
	if err := tester.Click("jwt-refresh-lock"); err != nil {
		t.Fatalf("pick jwt-refresh-lock worktree: %v", err)
	}
	if tab.TargetBranch != "fix/jwt-refresh-lock" {
		t.Fatalf("expected TargetBranch fix/jwt-refresh-lock, got %q", tab.TargetBranch)
	}
	tab.NewPrompt = "核对并发刷新锁"
	wantStartLbl := i18n.Tf("zh-Hans", "blank.startSessionInWorktree", map[string]any{"branch": truncateRunes("jwt-refresh-lock", 14)})
	if err := tester.Click(wantStartLbl); err != nil {
		t.Fatalf("start session in existing worktree (%q): %v", wantStartLbl, err)
	}
	thExisting := app.activeThread()
	if thExisting == nil || !thExisting.isWorktree() || thExisting.Branch != "fix/jwt-refresh-lock" {
		t.Fatalf("expected active thread in existing worktree fix/jwt-refresh-lock, got %+v", thExisting)
	}

	// 2. Switch to Main Directory mode and launch directly in the main repo checkout.
	if err := tester.Click("新对话"); err != nil {
		t.Fatalf("click 新对话 for main dir: %v", err)
	}
	if err := tester.Click("主目录"); err != nil {
		t.Fatalf("click 主目录: %v", err)
	}
	tab = app.activeTab()
	if tab.NewSessionMode != NewSessionMainRepo {
		t.Fatalf("expected NewSessionMainRepo, got %v", tab.NewSessionMode)
	}
	if !tester.HasText("主目录 · main") {
		t.Fatalf("expected main directory pill 主目录 · main")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-blank-maindir-light-zh.png"), tester.Image())
	}
	tab.NewPrompt = "直接在主目录检查配置"
	if err := tester.Click("在主目录启动"); err != nil {
		t.Fatalf("click 在主目录启动: %v", err)
	}
	thMain := app.activeThread()
	if thMain == nil || !thMain.isMainRepo() || thMain.WorktreePath != app.Repos[0].Path {
		t.Fatalf("expected main-repo thread bound to %q, got %+v", app.Repos[0].Path, thMain)
	}
	// Diff panel should show Delete Session (移除会话), never Delete Worktree (删除 Worktree).
	if err := tester.Click("Diff 0"); err != nil {
		t.Fatalf("open diff panel on main-repo thread: %v", err)
	}
	if !tester.HasText("移除会话") {
		t.Fatalf("expected 移除会话 in diff footer for main-repo session")
	}
	if _, found := tester.Find("删除 Worktree"); found {
		t.Fatalf("main-repo session diff footer must not render 删除 Worktree button")
	}
	if err := tester.Click("Diff 0"); err != nil {
		t.Fatalf("close diff panel: %v", err)
	}

	// 3. Switch to Quick Chat mode and launch a lightweight session with no repo/worktree.
	if err := tester.Click("新对话"); err != nil {
		t.Fatalf("click 新对话 for quick chat: %v", err)
	}
	if err := tester.Click("轻量对话"); err != nil {
		t.Fatalf("click 轻量对话: %v", err)
	}
	tab = app.activeTab()
	if tab.NewSessionMode != NewSessionQuick {
		t.Fatalf("expected NewSessionQuick, got %v", tab.NewSessionMode)
	}
	tab.NewPrompt = "解释 Go 的 singleflight 原理"
	if err := tester.Click("开始对话"); err != nil {
		t.Fatalf("click 开始对话: %v", err)
	}
	thQuick := app.activeThread()
	if thQuick == nil || !thQuick.isQuickChat() || thQuick.RepoID != "" || thQuick.WorktreePath != "" {
		t.Fatalf("expected quick chat thread with empty repo/path, got %+v", thQuick)
	}
	// Quick chat hides Diff and IDE controls while showing the Quick Chats sidebar section.
	if tester.HasText("Diff 0") {
		t.Fatalf("quick chat must hide Diff button")
	}
	if tester.HasText("编辑器") {
		t.Fatalf("quick chat must hide IDE button")
	}
	if !tester.HasText("轻量对话") {
		t.Fatalf("expected 轻量对话 section/pill visible for quick chat")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-quickchat-and-maindir-light-zh.png"), tester.Image())
		app.ThemeMode = 2
		tester.Advance(400 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-quickchat-and-maindir-dark-zh.png"), tester.Image())
	}
}

func TestEmptyWorkspaceSupportsQuickChatAndPersistsAcrossRestart(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "mycode", "preferences.json")
	finished := make(chan struct{}, 1)
	runner := &captureRunner{finished: finished}

	app, tester := newHeadlessApp(true, "en")
	t.Cleanup(app.Close)
	app.PrefsPath = prefsPath
	app.Runner = runner
	app.clearDemoData()
	tester.Frame()

	// Centered no-repo subtitle AND quick chat composer are both available.
	if !tester.HasText(i18n.T("en", "blank.noRepoSubtitle")) {
		t.Fatalf("expected empty-repo subtitle still visible")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-empty-with-quickchat-dark-en.png"), tester.Image())
	}

	app.activeTab().NewPrompt = "Draft a release checklist"
	if err := tester.Click("Start chat"); err != nil {
		t.Fatalf("click Start chat with 0 repos: %v", err)
	}
	th := app.activeThread()
	if th == nil || !th.isQuickChat() || th.IsDemo {
		t.Fatalf("expected live non-demo quick chat thread, got %+v", th)
	}

	// The runner has posted EventDone. Apply it before reading persisted state.
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for quick chat persistence")
	}
	tester.Frame()
	req, ok := runner.lastRequest()
	if !ok {
		t.Fatalf("expected captureRunner to receive request")
	}
	if req.WorktreePath == "" {
		t.Fatalf("expected quick chat to resolve a non-empty working directory (home dir)")
	}

	// Reload preferences into a fresh App (still with 0 repos) and confirm quick chat restores.
	loaded, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	reloaded, _ := newHeadlessApp(true, "en")
	reloaded.ApplyPreferences(prefsPath, loaded)
	if len(reloaded.Repos) != 0 {
		t.Fatalf("expected 0 repos after reload, got %d", len(reloaded.Repos))
	}
	if len(reloaded.Threads) != 1 || !reloaded.Threads[0].isQuickChat() {
		t.Fatalf("expected 1 restored quick chat thread, got %+v", reloaded.Threads)
	}
	if len(reloaded.Threads[0].Messages) < 2 || !strings.Contains(reloaded.Threads[0].Messages[1].Text, "Synthetic reply") {
		t.Fatalf("expected restored quick chat messages, got %+v", reloaded.Threads[0].Messages)
	}
}

func TestMainRepoSessionLiveGitDiffAndSafeDeletion(t *testing.T) {
	repoDir := filepath.Join(t.TempDir(), "sample-repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitCmd := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGitCmd("init", "-b", "main")
	runGitCmd("config", "user.name", "Test Bot")
	runGitCmd("config", "user.email", "bot@example.com")
	seedFile := filepath.Join(repoDir, "README.md")
	if err := os.WriteFile(seedFile, []byte("# Sample\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCmd("add", ".")
	runGitCmd("commit", "-m", "init")

	runner := &captureRunner{
		onStart: func(req agent.RunRequest) {
			_ = os.WriteFile(filepath.Join(req.WorktreePath, "README.md"), []byte("# Sample\nEdited in main dir\n"), 0o644)
		},
	}

	app, tester := newHeadlessApp(false, "en")
	t.Cleanup(app.Close)
	app.PrefsPath = filepath.Join(t.TempDir(), "prefs.json")
	app.Runner = runner
	app.clearDemoData()
	repo, err := app.AddLocalRepo(repoDir)
	if err != nil {
		t.Fatalf("AddLocalRepo: %v", err)
	}

	// Launch directly in Main Directory via New Chat canvas.
	tab := app.openBlankTab(app.focusedPane())
	tab.NewSessionMode = NewSessionMainRepo
	tab.NewPrompt = "Update README in main dir"
	app.Sync()
	tester.Frame()
	if err := tester.Click("Start in main dir"); err != nil {
		t.Fatalf("click Start in main dir: %v", err)
	}
	th := app.activeThread()
	if th == nil || !th.isMainRepo() {
		t.Fatalf("expected main-repo thread, got %+v", th)
	}

	frameUntil(t, tester, "main-repo turn and README.md diff", func() bool {
		return th.Status == StatusReady && th.RunHandle == nil && len(th.Files) > 0
	})

	// Confirm zero linked worktrees were created on disk.
	wts, err := git.ListWorktrees(context.Background(), repoDir)
	if err != nil {
		t.Fatalf("ListWorktrees: %v", err)
	}
	if len(wts) != 0 {
		t.Fatalf("expected 0 linked worktrees created for main-repo session, got %+v", wts)
	}

	// Handoff from a Main Repo session must preserve WorkspaceMainRepo.
	app.handoffWorktreeToAgent(app.focusedPane(), th, ProviderCodex)
	handed := app.activeThread()
	if handed == nil || !handed.isMainRepo() || handed.ID == th.ID {
		t.Fatalf("expected handoff thread to stay WorkspaceMainRepo, got %+v", handed)
	}

	// Safety guard: requestDeleteWorktree must be a no-op on main-repo threads.
	app.requestDeleteWorktree(th)
	if app.ConfirmDelete.Open {
		t.Fatalf("requestDeleteWorktree must never open ConfirmDelete modal for main-repo thread")
	}

	// Safety guard: deleteThreadByID on main-repo thread deletes ONLY that single session
	// (leaving the sibling handoff session AND the repo directory intact on disk).
	app.deleteThreadByID(context.Background(), th.ID, false, func(_ git.WorktreeRemoval, err error) {
		if err != nil {
			t.Fatal(err)
		}
	})
	if app.threadByID(th.ID) != nil {
		t.Fatalf("expected deleted main-repo session removed")
	}
	if app.threadByID(handed.ID) == nil {
		t.Fatalf("deleting one main-repo session must not delete sibling main-repo sessions")
	}
	if _, err := os.Stat(seedFile); err != nil {
		t.Fatalf("main repository files must remain untouched on disk: %v", err)
	}

	// Also verify NewWorktreeModal Main Directory mode creates a main-repo thread without WorktreeCreating.
	app.openNewWorktreeModal(*repo)
	app.Sync()
	tester.Frame()
	if err := tester.Click("Main Directory"); err != nil {
		t.Fatalf("click Main Directory in NewWorktreeModal: %v", err)
	}
	if err := tester.Click("Open in Chat"); err != nil {
		t.Fatalf("click Open in Chat: %v", err)
	}
	modalThread := app.activeThread()
	if modalThread == nil || !modalThread.isMainRepo() || modalThread.WorktreeCreating || modalThread.WorktreePath != repo.Path {
		t.Fatalf("expected modal main-dir thread ready immediately in %q, got %+v", repo.Path, modalThread)
	}
}

func TestSidebarThreeGroupsPinnedProjectsAndChats(t *testing.T) {
	for _, tc := range []struct {
		name           string
		dark           bool
		locale         string
		secPinned      string
		secProjects    string
		secChats       string
		togglePinned   string
		toggleProjects string
		toggleChats    string
		newQuickChat   string
		startChat      string
		pinProj        string
		unpinProj      string
	}{
		{
			name:           "light-zh",
			dark:           false,
			locale:         "zh-Hans",
			secPinned:      "置顶",
			secProjects:    "项目",
			secChats:       "对话",
			togglePinned:   "展开或折叠置顶分组",
			toggleProjects: "展开或折叠项目分组",
			toggleChats:    "展开或折叠对话分组",
			newQuickChat:   "新建轻量对话",
			startChat:      "开始对话",
			pinProj:        "置顶 Add rate limiting to the public API",
			unpinProj:      "取消置顶 Add rate limiting to the public API",
		},
		{
			name:           "dark-en",
			dark:           true,
			locale:         "en",
			secPinned:      "Pinned",
			secProjects:    "Projects",
			secChats:       "Chats",
			togglePinned:   "Toggle Pinned section",
			toggleProjects: "Toggle Projects section",
			toggleChats:    "Toggle Chats section",
			newQuickChat:   "New quick chat",
			startChat:      "Start chat",
			pinProj:        "Pin Add rate limiting to the public API",
			unpinProj:      "Unpin Add rate limiting to the public API",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, tc.locale)
			tester.Frame()

			if _, ok := tester.Find(tc.togglePinned); ok {
				t.Fatalf("expected empty Pinned section %q hidden before any session is pinned", tc.secPinned)
			}
			for _, title := range []string{tc.secProjects, tc.secChats} {
				if !tester.HasText(title) {
					t.Fatalf("expected sidebar section heading %q", title)
				}
			}

			// Clicking "+" on the Chats section opens a blank tab in Quick Chat mode.
			if err := tester.Click(tc.newQuickChat); err != nil {
				t.Fatalf("click %q: %v", tc.newQuickChat, err)
			}
			if app.activeTab().NewSessionMode != NewSessionQuick {
				t.Fatalf("expected NewSessionQuick from Chats +, got %v", app.activeTab().NewSessionMode)
			}
			app.activeTab().NewPrompt = "Compare Raft and Paxos"
			if err := tester.Click(tc.startChat); err != nil {
				t.Fatalf("click %q: %v", tc.startChat, err)
			}
			firstChat := app.activeThread()
			if firstChat == nil || !firstChat.isQuickChat() {
				t.Fatalf("expected quick chat created, got %+v", firstChat)
			}

			// Create a second quick chat so both Pinned and Chats show live entries.
			if err := tester.Click(tc.newQuickChat); err != nil {
				t.Fatalf("click second %q: %v", tc.newQuickChat, err)
			}
			app.activeTab().NewPrompt = "Draft SQLite WAL tuning checklist"
			if err := tester.Click(tc.startChat); err != nil {
				t.Fatalf("click second %q: %v", tc.startChat, err)
			}

			// Pin both a project worktree session and the first quick chat.
			if err := tester.Click(tc.pinProj); err != nil {
				t.Fatalf("pin project session %q: %v", tc.pinProj, err)
			}
			app.togglePinThread(firstChat.ID)
			tester.Frame()
			if !app.threadByID("th-1").Pinned || !firstChat.Pinned {
				t.Fatalf("expected both th-1 and first quick chat pinned")
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "mycode-sidebar-3groups-"+tc.name+".png"), tester.Image())
			}

			// Unpin project session from the Pinned section.
			if err := tester.Click(tc.unpinProj); err != nil {
				t.Fatalf("unpin project session %q: %v", tc.unpinProj, err)
			}
			if app.threadByID("th-1").Pinned {
				t.Fatalf("expected th-1 unpinned")
			}

			// Collapse and re-expand all three sidebar sections.
			if err := tester.Click(tc.togglePinned); err != nil {
				t.Fatalf("toggle pinned section: %v", err)
			}
			if err := tester.Click(tc.toggleProjects); err != nil {
				t.Fatalf("toggle projects section: %v", err)
			}
			if err := tester.Click(tc.toggleChats); err != nil {
				t.Fatalf("toggle chats section: %v", err)
			}
			if !app.PinnedSectionCollapsed || !app.ProjectsSectionCollapsed || !app.ChatsSectionCollapsed {
				t.Fatalf("expected all 3 sections collapsed, got pinned=%v projects=%v chats=%v",
					app.PinnedSectionCollapsed, app.ProjectsSectionCollapsed, app.ChatsSectionCollapsed)
			}
		})
	}
}

func TestSidebarPinnedSessionPersistsAcrossRestart(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "mycode", "preferences.json")
	runner := &captureRunner{}

	app, tester := newHeadlessApp(false, "en")
	t.Cleanup(app.Close)
	app.PrefsPath = prefsPath
	app.Runner = runner
	app.clearDemoData()
	tester.Frame()

	app.activeTab().NewPrompt = "Pin me across restart"
	if err := tester.Click("Start chat"); err != nil {
		t.Fatalf("click Start chat: %v", err)
	}
	th := app.activeThread()
	if th == nil || !th.isQuickChat() {
		t.Fatalf("expected quick chat created, got %+v", th)
	}
	if th.RunHandle != nil {
		<-th.RunHandle.Done()
	}
	tester.Frame()

	app.togglePinThread(th.ID)
	app.Close()

	loaded, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	reloaded, _ := newHeadlessApp(false, "en")
	reloaded.ApplyPreferences(prefsPath, loaded)
	if len(reloaded.Threads) != 1 || !reloaded.Threads[0].Pinned || !reloaded.Threads[0].isQuickChat() {
		t.Fatalf("expected pinned quick chat restored, got %+v", reloaded.Threads)
	}
}

func TestSidebarVisualHierarchyPopulatedAndEmptyRepos(t *testing.T) {
	for _, tc := range []struct {
		name           string
		dark           bool
		locale         string
		toggleProjects string
		emptySessions  string
	}{
		{
			name:           "dark-zh",
			dark:           true,
			locale:         "zh-Hans",
			toggleProjects: "展开或折叠项目分组",
			emptySessions:  "暂无会话",
		},
		{
			name:           "light-en",
			dark:           false,
			locale:         "en",
			toggleProjects: "Toggle Projects section",
			emptySessions:  "No sessions",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, tc.locale)
			app.Repos = append(app.Repos, Repo{
				ID:         "repo-empty",
				Name:       "acme/empty-service",
				Path:       "~/code/empty-service",
				BaseBranch: "main",
				IsDemo:     true,
			})
			app.markSidebar()
			tester.Frame()

			countEmpty := func() int {
				n := 0
				for _, txt := range tester.Texts() {
					if txt == tc.emptySessions {
						n++
					}
				}
				return n
			}

			if !tester.HasText("acme/empty-service") {
				t.Fatalf("expected empty repo acme/empty-service rendered")
			}
			if got := countEmpty(); got < 2 {
				t.Fatalf("expected empty hints %q under both empty repo and empty chats, got %d", tc.emptySessions, got)
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "mycode-sidebar-hierarchy-"+tc.name+".png"), tester.Image())
			}

			// Collapsing the empty repo hides its nested empty-sessions row.
			before := countEmpty()
			if err := tester.Click("acme/empty-service"); err != nil {
				t.Fatalf("click empty repo to collapse: %v", err)
			}
			if !app.RepoCollapsed["repo-empty"] {
				t.Fatalf("expected repo-empty collapsed")
			}
			if after := countEmpty(); after != before-1 {
				t.Fatalf("expected empty repo hint hidden when repo collapsed (before=%d after=%d)", before, after)
			}

			// Collapsing the Projects section hides all nested repositories.
			if err := tester.Click(tc.toggleProjects); err != nil {
				t.Fatalf("click %q to collapse projects: %v", tc.toggleProjects, err)
			}
			if !app.ProjectsSectionCollapsed {
				t.Fatalf("expected Projects section collapsed")
			}
			if tester.HasText("acme/empty-service") {
				t.Fatalf("expected repos hidden when Projects section collapsed")
			}
		})
	}
}

func initSynthGitRepo(t *testing.T, dir, branch string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitCmd := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
		}
	}
	runGitCmd("init", "-b", branch)
	runGitCmd("config", "user.name", "Test Bot")
	runGitCmd("config", "user.email", "bot@example.com")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Sample\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCmd("add", ".")
	runGitCmd("commit", "-m", "init")
}

func TestPlainNonGitFolderWorkflowAndPersistence(t *testing.T) {
	plainDir := filepath.Join(t.TempDir(), "design-notes")
	if err := os.MkdirAll(plainDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(plainDir, "notes.md"), []byte("# Notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	prefsPath := filepath.Join(t.TempDir(), "mycode", "preferences.json")
	finished := make(chan struct{}, 1)
	runner := &captureRunner{finished: finished}

	app, tester := newHeadlessApp(false, "en")
	t.Cleanup(app.Close)
	app.PrefsPath = prefsPath
	app.Runner = runner
	app.clearDemoData()
	tester.Frame()

	if err := app.OpenLocalFolder(plainDir); err != nil {
		t.Fatalf("OpenLocalFolder(plainDir): %v", err)
	}
	tester.Frame()

	if app.FolderImport.Open {
		t.Fatalf("plain non-Git folder should not open FolderImport modal")
	}
	if len(app.Repos) != 1 || !app.Repos[0].NonGit || len(app.Repos[0].SubRepos) != 0 {
		t.Fatalf("expected 1 plain NonGit repo, got %+v", app.Repos)
	}
	if app.activeTab().NewSessionMode != NewSessionMainRepo {
		t.Fatalf("expected blank tab in NewSessionMainRepo for non-Git folder, got %v", app.activeTab().NewSessionMode)
	}
	if !tester.HasText("Local folder") {
		t.Fatalf("expected Local folder pill on blank canvas")
	}
	if tester.HasText("New Worktree") {
		t.Fatalf("non-Git folder blank canvas must not offer New Worktree mode")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-nongit-folder-light-en.png"), tester.Image())
	}

	app.activeTab().NewPrompt = "Summarize notes.md"
	if err := tester.Click("Start in folder"); err != nil {
		t.Fatalf("click Start in folder: %v", err)
	}
	th := app.activeThread()
	if th == nil || !th.isMainRepo() || th.WorktreePath != plainDir || th.Branch != "" {
		t.Fatalf("unexpected non-Git folder thread: %+v", th)
	}
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for non-Git folder turn")
	}
	req, ok := runner.lastRequest()
	if !ok || req.WorktreePath != plainDir {
		t.Fatalf("expected runner to execute in %q, got %+v", plainDir, req)
	}
	tester.Frame()
	if !tester.HasText("IDE") {
		t.Fatalf("expected IDE button available for non-Git folder session")
	}
	if tester.HasText("Diff 0") {
		t.Fatalf("plain non-Git folder must hide Diff button")
	}
	if tester.HasText("@git-diff") {
		t.Fatalf("plain non-Git folder must hide @git-diff button")
	}
	if app.threadHasGitDiffs(th) || app.threadCanCommit(th) {
		t.Fatalf("plain non-Git folder thread should report hasGitDiffs=false, canCommit=false")
	}

	// Opening "+" modal on a non-Git folder hides branch/worktree controls and opens directly.
	app.openNewWorktreeModal(app.Repos[0])
	app.Sync()
	tester.Frame()
	if tester.HasText("Base branch") {
		t.Fatalf("non-Git folder modal must not render Base branch picker")
	}
	if err := tester.Click("Open in Chat"); err != nil {
		t.Fatalf("click Open in Chat on non-Git folder modal: %v", err)
	}
	modalTh := app.activeThread()
	if modalTh == nil || !modalTh.isMainRepo() || modalTh.WorktreePath != plainDir || modalTh.WorktreeCreating {
		t.Fatalf("unexpected modal thread for non-Git folder: %+v", modalTh)
	}

	// Persist and reload to ensure NonGit flag survives restart.
	app.Close()
	loaded, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	reloaded, _ := newHeadlessApp(false, "en")
	reloaded.ApplyPreferences(prefsPath, loaded)
	if len(reloaded.Repos) != 1 || !reloaded.Repos[0].NonGit || reloaded.Repos[0].Path != plainDir {
		t.Fatalf("expected persisted NonGit repo after reload, got %+v", reloaded.Repos)
	}
}

func TestMultiRepoFolderImportModalBothFlows(t *testing.T) {
	parentDir := filepath.Join(t.TempDir(), "acme-platform")
	initSynthGitRepo(t, filepath.Join(parentDir, "api"), "main")
	initSynthGitRepo(t, filepath.Join(parentDir, "web"), "develop")
	initSynthGitRepo(t, filepath.Join(parentDir, "services", "auth"), "main")

	prefsPath := filepath.Join(t.TempDir(), "mycode", "preferences.json")
	runner := &captureRunner{
		onStart: func(req agent.RunRequest) {
			_ = os.WriteFile(filepath.Join(req.WorktreePath, "api", "README.md"), []byte("# Sample\napi edit\n"), 0o644)
			_ = os.WriteFile(filepath.Join(req.WorktreePath, "web", "new.ts"), []byte("export const x = 1;\n"), 0o644)
		},
	}

	app, tester := newHeadlessApp(false, "zh-Hans")
	t.Cleanup(app.Close)
	app.PrefsPath = prefsPath
	app.Runner = runner
	app.clearDemoData()
	tester.Frame()

	// 1. Opening a parent folder with child Git repos opens the FolderImport modal.
	if err := app.OpenLocalFolder(parentDir); err != nil {
		t.Fatalf("OpenLocalFolder(parentDir): %v", err)
	}
	tester.Frame()
	if !app.FolderImport.Open || len(app.FolderImport.SubRepos) != 3 {
		t.Fatalf("expected FolderImport modal with 3 sub-repos, got open=%v count=%d", app.FolderImport.Open, len(app.FolderImport.SubRepos))
	}
	if !tester.HasText("检测到多个 Git 仓库") || !tester.HasText("作为工作区打开") || !tester.HasText("导入 3 个仓库") {
		t.Fatalf("expected FolderImport modal options rendered in zh-Hans")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(400 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-folder-import-modal-light-zh.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Advance(400 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-folder-import-modal-dark-zh.png"), tester.Image())
		app.ThemeMode = 1
		app.Sync()
		tester.Advance(400 * time.Millisecond)
	}

	// 2. Flow A: Open as single multi-repo workspace and verify aggregated diffs across child repos.
	if err := tester.Click("作为工作区打开"); err != nil {
		t.Fatalf("click 作为工作区打开: %v", err)
	}
	if app.FolderImport.Open {
		t.Fatalf("expected FolderImport modal closed after opening workspace")
	}
	if len(app.Repos) != 1 || !app.Repos[0].isMultiRepo() || len(app.Repos[0].SubRepos) != 3 {
		t.Fatalf("expected 1 multi-repo workspace with 3 SubRepos, got %+v", app.Repos)
	}
	if !tester.HasText("3 个仓库") {
		t.Fatalf("expected 3 个仓库 badge on multi-repo blank canvas")
	}

	app.activeTab().NewPrompt = "跨 api 与 web 同步字段"
	if err := tester.Click("在此目录启动"); err != nil {
		t.Fatalf("click 在此目录启动: %v", err)
	}
	th := app.activeThread()
	if th == nil || !th.isMainRepo() || !app.threadHasGitDiffs(th) || app.threadCanCommit(th) {
		t.Fatalf("expected multi-repo thread with hasGitDiffs=true, canCommit=false, got %+v", th)
	}

	frameUntil(t, tester, "multi-repo turn and aggregated diffs", func() bool {
		return th.Status == StatusReady && th.RunHandle == nil && len(th.Files) >= 2
	})
	gotPaths := make([]string, 0, len(th.Files))
	for _, f := range th.Files {
		gotPaths = append(gotPaths, f.Path)
	}
	if len(gotPaths) != 2 {
		t.Fatalf("expected 2 aggregated diff files across api & web, got %v", gotPaths)
	}
	tester.Frame()
	if err := tester.Click("Diff 2"); err != nil {
		t.Fatalf("open Diff 2 panel on multi-repo workspace: %v", err)
	}
	if !tester.HasText("api/README.md") || !tester.HasText("web/new.ts") {
		t.Fatalf("expected prefixed multi-repo paths in Diff panel")
	}
	if !tester.HasText("移除会话") {
		t.Fatalf("expected 移除会话 in multi-repo Diff footer")
	}
	if tester.HasText("提交并推送") {
		t.Fatalf("multi-repo workspace must hide single-repo Commit & Push button")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(400 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-multirepo-diff-light-zh.png"), tester.Image())
	}

	// 3. Flow B: Open the same parent folder again, deselect services/auth, and batch-import 2 Git repos.
	if err := app.OpenLocalFolder(parentDir); err != nil {
		t.Fatalf("second OpenLocalFolder(parentDir): %v", err)
	}
	tester.Frame()
	if err := tester.Click("services/auth"); err != nil {
		t.Fatalf("deselect services/auth: %v", err)
	}
	if !tester.HasText("导入 2 个仓库") {
		t.Fatalf("expected import CTA updated to 导入 2 个仓库")
	}
	if err := tester.Click("导入 2 个仓库"); err != nil {
		t.Fatalf("click 导入 2 个仓库: %v", err)
	}
	if app.FolderImport.Open {
		t.Fatalf("expected FolderImport modal closed after importing sub-repos")
	}
	// Expect original multi-repo workspace + 2 newly imported Git repos = 3 total.
	if len(app.Repos) != 3 {
		t.Fatalf("expected 3 total repos (2 imported + 1 workspace), got %d: %+v", len(app.Repos), app.Repos)
	}
	if app.Repos[0].NonGit || app.Repos[1].NonGit {
		t.Fatalf("expected imported child repos to be full Git repos, got %+v", app.Repos[:2])
	}
	if app.activeTab().NewSessionMode != NewSessionWorktree {
		t.Fatalf("expected blank tab in NewSessionWorktree after importing Git repos, got %v", app.activeTab().NewSessionMode)
	}
}
