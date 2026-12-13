package mycodeui

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"mycode/internal/agent"
	"mycode/internal/config"

	"github.com/egoist/mygo/ui"
)

func TestSidebarScopedDisclosure(t *testing.T) {
	for _, tc := range []struct {
		name, locale string
		theme        int
	}{
		{"light", "en", 1},
		{"dark", "zh-Hans", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := NewApp()
			app.DisableLiveTerminal()
			app.LocaleOverride = tc.locale
			app.ThemeMode = tc.theme
			app.Repos = []Repo{
				{ID: "repo-1", Name: "Example Project", Path: "/tmp/example-project"},
				{ID: "repo-2", Name: "Example Library", Path: "/tmp/example-library"},
			}
			app.Threads = []*Thread{
				{ID: "main", RepoID: "repo-1", Title: "Synthetic main session", Branch: "main", WorktreePath: "/tmp/example-project", Workspace: WorkspaceMainRepo, IsDemo: true},
				{ID: "review", RepoID: "repo-1", Title: "Synthetic review session", Branch: "feat/review", WorktreePath: "/tmp/example-project/review", IsDemo: true},
				{ID: "feature", RepoID: "repo-2", Title: "Synthetic feature session", Branch: "feat/example", WorktreePath: "/tmp/example-library/feature", IsDemo: true},
				{ID: "pinned", Title: "Synthetic pinned chat", Workspace: WorkspaceQuick, Pinned: true, IsDemo: true},
				{ID: "quick", Title: "Synthetic quick chat", Workspace: WorkspaceQuick, IsDemo: true},
			}
			app.Panes = []*ChatPane{{ID: "pane-1", Tabs: []*ChatTab{{ID: "tab-1"}}}}
			tester := ui.NewTester(app.View, 1200, 840)
			click := func(label string) {
				t.Helper()
				if err := tester.Click(label); err != nil {
					t.Fatalf("click %q: %v", label, err)
				}
			}
			checkVisible := func(visible bool, labels ...string) {
				t.Helper()
				for _, label := range labels {
					if got := tester.HasText(label); got != visible {
						t.Errorf("%q visible = %t, want %t", label, got, visible)
					}
				}
			}
			checkBeforeAdd := func(label, addLabel string) {
				t.Helper()
				button, hasButton := tester.Find(label)
				add, hasAdd := tester.Find(addLabel)
				if !hasButton || !hasAdd || button.X+button.W > add.X || button.Center().Y < add.Y || button.Center().Y > add.Y+add.H {
					t.Errorf("expected %q immediately before %q on the same row, got %+v and %+v", label, addLabel, button, add)
				}
			}

			projectName := map[string]any{"name": "Example Project"}
			worktreeName := map[string]any{"name": "review"}
			collapseProjects := app.t("sidebar.collapseProjects")
			expandProjects := app.t("sidebar.expandProjects")
			collapseRepo := app.tf("sidebar.collapseRepoSessions", projectName)
			expandRepo := app.tf("sidebar.expandRepoSessions", projectName)
			collapseWorktree := app.tf("sidebar.collapseWorktreeSessions", worktreeName)
			expandWorktree := app.tf("sidebar.expandWorktreeSessions", worktreeName)
			checkBeforeAdd(collapseProjects, app.t("sidebar.addRepoTitle"))
			checkBeforeAdd(collapseRepo, app.tf("sidebar.newWorktreeInRepo", projectName))
			checkBeforeAdd(collapseWorktree, app.tf("sidebar.newSessionInWorktree", map[string]any{"branch": "review"}))
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "mycode-sidebar-projects-expanded-"+tc.name+".png"), tester.Image())
			}

			click(collapseWorktree)
			checkVisible(false, "Synthetic review session")
			checkVisible(true, "review", "Synthetic main session", "Synthetic feature session")
			click(expandWorktree)
			checkVisible(true, "Synthetic review session")

			click(collapseRepo)
			checkVisible(false, "Synthetic main session", "Synthetic review session")
			checkVisible(true, "review", "Synthetic feature session")
			click(expandRepo)
			checkVisible(true, "Synthetic main session", "Synthetic review session")

			click(collapseProjects)
			checkVisible(false, "Synthetic main session", "Synthetic review session", "Synthetic feature session")
			checkVisible(true, "Example Project", "Example Library", "Synthetic pinned chat", "Synthetic quick chat")
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "mycode-sidebar-projects-collapsed-"+tc.name+".png"), tester.Image())
			}

			click(app.t("sidebar.searchPlaceholder"))
			tester.Type("synthetic feature")
			checkVisible(true, "Synthetic feature session")
			if _, ok := tester.Find(expandProjects); ok {
				t.Error("project disclosure should be hidden while search forces matched groups open")
			}
			click("Clear search")
			checkVisible(false, "Synthetic feature session")
			click(expandProjects)
			checkVisible(true, "Synthetic main session", "Synthetic review session", "Synthetic feature session")
			if got := app.activeTab().ThreadID; got != "" {
				t.Errorf("sidebar actions changed the active tab to thread %q", got)
			}
		})
	}
}

func TestSidebarRestoresCollapseStateAcrossRestarts(t *testing.T) {
	for _, tc := range []struct {
		locale string
		theme  int
	}{{"en", 1}, {"zh-Hans", 2}} {
		t.Run(tc.locale, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "preferences.json")
			prefs := config.DefaultPreferences()
			prefs.Onboarded = true
			prefs.Locale = tc.locale
			prefs.ThemeMode = tc.theme
			prefs.Repos = []config.SavedRepo{{ID: "repo-1", Name: "mock-project", Path: t.TempDir()}}
			prefs.Threads = []config.SavedThread{
				{ID: "th-1", Title: "Active chat", Workspace: "quick"},
				{ID: "th-2", RepoID: "repo-1", Title: "Nested session", Branch: "feat/alpha", WorktreePath: t.TempDir()},
				{ID: "th-3", RepoID: "repo-1", Title: "Main session", Workspace: "main", Branch: "main", WorktreePath: prefs.Repos[0].Path},
			}
			open := func() (*App, *ui.Tester) {
				app := NewApp()
				app.DisableLiveTerminal()
				app.ApplyPreferences(path, prefs)
				return app, ui.NewTester(app.View, 1320, 840)
			}
			app, tester := open()
			restart := func() {
				t.Helper()
				app.Close()
				var err error
				prefs, err = config.Load(path)
				if err != nil {
					t.Fatal(err)
				}
				app, tester = open()
			}
			click := func(label string) {
				t.Helper()
				if err := tester.Click(label); err != nil {
					t.Fatal(err)
				}
			}
			fold := app.tf("sidebar.toggleWorktree", map[string]any{"branch": "alpha"})
			toggle := app.t("tab.toggleSidebarLabel")
			click(fold)
			click(app.tf("sidebar.toggleMainRepo", map[string]any{"name": "mock-project"}))
			click("mock-project")
			click(app.t("sidebar.togglePinnedSection"))
			click(app.t("sidebar.toggleProjectsSection"))
			click(app.t("sidebar.toggleChatsSection"))
			// Search temporarily reveals matching sessions even inside folded groups.
			app.SearchQuery = "session"
			app.Sync()
			tester.Frame()
			if !tester.HasText("Nested session") || !tester.HasText("Main session") {
				t.Fatal("search should reveal both matching sessions")
			}
			click(toggle)
			restart()
			if !app.SidebarHidden || !app.PinnedSectionCollapsed || !app.ProjectsSectionCollapsed || !app.ChatsSectionCollapsed {
				t.Fatalf("lost sidebar state: hidden=%v pinned=%v projects=%v chats=%v",
					app.SidebarHidden, app.PinnedSectionCollapsed, app.ProjectsSectionCollapsed, app.ChatsSectionCollapsed)
			}
			click(toggle)
			click(app.t("sidebar.toggleProjectsSection"))
			if _, visible := tester.Find(fold); visible {
				t.Fatal("repository reopened after restart")
			}
			click("mock-project")
			if tester.HasText("Nested session") || tester.HasText("Main session") {
				t.Fatal("worktree reopened after restart")
			}
			click(fold)
			restart()
			if !tester.HasText("Nested session") || tester.HasText("Main session") || !app.PinnedSectionCollapsed || !app.ChatsSectionCollapsed {
				t.Fatal("reopening the worktree should preserve the other collapsed sections")
			}

			// A folded repository can be expanded in bulk before any worktree is rendered.
			click(app.tf("sidebar.toggleMainRepo", map[string]any{"name": "mock-project"}))
			click("mock-project")
			restart()
			click(app.tf("sidebar.expandRepoSessions", map[string]any{"name": "mock-project"}))
			if !tester.HasText("Nested session") || !tester.HasText("Main session") {
				t.Fatal("expanding the restored repository should reveal both sessions")
			}
			app.Close()
		})
	}
}

func TestSidebarVirtualizesLongWorktree(t *testing.T) {
	for _, mode := range []int{1, 2} {
		t.Run(fmt.Sprintf("theme-%d", mode), func(t *testing.T) {
			app := NewApp()
			app.DisableLiveTerminal()
			app.LocaleOverride = "en"
			app.ThemeMode = mode
			app.CompactDensity = mode == 2
			app.Repos = []Repo{{ID: "mock", Name: "Mock project"}, {ID: "other", Name: "Other project"}}
			app.Threads = nil
			for i := range 250 {
				id := fmt.Sprintf("mock-%03d", i)
				app.Threads = append(app.Threads, &Thread{
					ID: id, Title: "Session " + id, RepoID: "mock", Branch: "feat/shared",
					Provider: ProviderClaude, Status: StatusReady, IsDemo: true,
				})
			}
			app.Panes = []*ChatPane{{ID: "pane", Tabs: []*ChatTab{{ID: "tab", ThreadID: app.Threads[0].ID}}}}
			tester := ui.NewTester(app.View, 1200, 760)
			pos, ok := tester.Find("Session mock-001")
			if !ok || tester.HasText("Session mock-125") || tester.HasText("Other project") {
				t.Fatal("sidebar should mount only sessions and projects near the viewport")
			}

			tester.Scroll(pos.Center(), 0, 50000)
			tester.Frame()
			last := app.Threads[len(app.Threads)-1]
			if !tester.HasText(last.Title) || tester.HasText("Session mock-125") {
				t.Fatal("scrolling to the end should mount the last session and retire distant rows")
			}
			if err := tester.Click(last.Title); err != nil || app.activeTab().ThreadID != last.ID {
				t.Fatalf("select last visible session: %v", err)
			}
			if err := tester.RightClick("Other project"); err != nil || app.repoMenu.id != "other" {
				t.Fatalf("open repository menu after scrolling and selecting: %v", err)
			}
			tester.Key(0, ui.KeyEscape)
			app.SearchQuery = "mock-125"
			app.markSidebar()
			tester.Frame()
			if !tester.HasText("Session mock-125") || tester.HasText("Session mock-124") {
				t.Fatal("search should reveal a previously unmounted match")
			}
			app.Threads[125].Title = "Updated mock-125"
			app.markSidebar()
			tester.Frame()
			if !tester.HasText("Updated mock-125") || tester.HasText("Session mock-125") {
				t.Fatal("visible rows should reflect in-place thread changes")
			}
		})
	}
}

func TestSidebarSessionPRLink(t *testing.T) {
	for _, tc := range []struct {
		name      string
		locale    string
		themeMode int
	}{
		{"light", "en", 1},
		{"dark", "zh-Hans", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const prURL = "https://github.com/example-owner/example-project/pull/42"
			const latestPRURL = "https://github.com/example-owner/example-library/pull/12"
			app := NewApp()
			app.DisableLiveTerminal()
			app.LocaleOverride = tc.locale
			app.ThemeMode = tc.themeMode
			app.Repos = []Repo{{ID: "repo-1", Name: "example-owner/example-project", Path: "/tmp/example-project"}}
			active := &Thread{
				ID: "th-1", RepoID: "repo-1", Title: "Check build", Branch: "feat/example",
				WorktreePath: "/tmp/example-project/feature", Provider: ProviderClaude, ModelID: "claude-sonnet", Status: StatusReady, IsDemo: true,
			}
			reply := &Message{ID: "reply-3"}
			withPR := &Thread{
				ID: "th-2", RepoID: "repo-1", Title: "Add a long example session title", Branch: "feat/example",
				WorktreePath: active.WorktreePath, Provider: ProviderCodex, ModelID: "gpt-6.2", Status: StatusRunning, IsDemo: true,
				Messages: []*Message{
					{ID: "reply-1", CreatedPR: &PRBadge{Number: "17", URL: "https://github.com/example-owner/example-project/pull/17"}},
					{ID: "reply-2", CreatedPR: &PRBadge{Number: "28"}},
					{ID: "ref-1", IsUser: true, Text: "Related PR: https://github.com/example-owner/example-project/pull/99"},
					reply,
				},
			}
			app.Threads = []*Thread{active, withPR}
			app.Panes = []*ChatPane{{ID: "pane-1", Tabs: []*ChatTab{{ID: "tab-1", ThreadID: active.ID}}}}
			var openedURL string
			app.openURLFunc = func(url string) { openedURL = url }
			tester := ui.NewTester(app.View, 1200, 760)
			if !tester.HasText("#17") || tester.HasText("#28") || tester.HasText("#99") {
				t.Fatalf("sidebar should show only the previously recorded PR with a link, got %q", tester.Texts())
			}

			app.applyAgentEvent(withPR, reply, agent.Event{
				Kind: agent.EventToolStart, ToolID: "create-pr", ToolCommand: "gh pr create --fill",
			}, nil, false)
			exitCode := 0
			app.applyAgentEvent(withPR, reply, agent.Event{
				Kind: agent.EventToolEnd, ToolID: "create-pr", ToolExitCode: &exitCode, ToolDetail: prURL,
			}, nil, false)
			tester.Frame()
			prRect, hasPR := tester.Find("#42")
			modelRect, hasModel := tester.Find("gpt-6.2")
			if !hasPR || !hasModel || prRect.X+prRect.W > modelRect.X || tester.HasText("#17") {
				t.Fatal("latest PR should appear before the model tag as soon as creation finishes")
			}

			app.applyAgentEvent(withPR, reply, agent.Event{
				Kind: agent.EventToolEnd, ToolID: "create-second-pr", ToolCommand: "gh pr create --fill",
				ToolExitCode: &exitCode, ToolDetail: latestPRURL,
			}, nil, false)
			app.applyAgentEvent(withPR, reply, agent.Event{
				Kind: agent.EventToolEnd, ToolID: "view-older-pr", ToolCommand: "gh pr view 42 --json url --jq .url",
				ToolExitCode: &exitCode, ToolDetail: prURL,
			}, nil, false)
			tester.Frame()
			if !tester.HasText("#12") || tester.HasText("#42") {
				t.Fatal("the sidebar should show only the latest created PR, even within the same reply")
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "mycode-sidebar-pr-"+tc.name+".png"), tester.Image())
			}

			divider, ok := tester.Find("Divider")
			if !ok {
				t.Fatal("could not find the sidebar divider")
			}
			widePoint := divider.Center()
			narrowPoint := ui.Point{X: widePoint.X - 36, Y: widePoint.Y}
			wideWidth := app.SidebarWidth
			tester.Drag(widePoint, narrowPoint)
			if app.SidebarWidth >= wideWidth {
				t.Fatal("dragging the sidebar divider did not narrow the sidebar")
			}
			prRect, hasPR = tester.Find("#12")
			if !hasPR || tester.HasText("gpt-6.2") || !tester.HasText("sonnet") {
				t.Fatal("narrow sidebar should keep the PR link and hide the model only on the row with a PR")
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "mycode-sidebar-pr-narrow-"+tc.name+".png"), tester.Image())
			}

			tester.ClickAt(prRect.Center())
			if openedURL != latestPRURL {
				t.Fatalf("clicking the PR opened %q, want %q", openedURL, latestPRURL)
			}
			if got := app.activeTab().ThreadID; got != active.ID {
				t.Fatalf("clicking the PR switched to session %q", got)
			}
			divider, ok = tester.Find("Divider")
			if !ok {
				t.Fatal("could not find the narrowed sidebar divider")
			}
			widerPoint := ui.Point{X: widePoint.X + 12, Y: widePoint.Y}
			tester.Drag(divider.Center(), widerPoint)
			if app.SidebarWidth <= wideWidth || !tester.HasText("gpt-6.2") || !tester.HasText("#12") {
				t.Fatalf("widening the sidebar should restore the model beside the PR link, width %.1f (initial %.1f)", app.SidebarWidth, wideWidth)
			}
			if err := tester.Click(withPR.Title); err != nil {
				t.Fatalf("click session: %v", err)
			}
			if got := app.activeTab().ThreadID; got != withPR.ID {
				t.Fatalf("clicking the session selected %q, want %q", got, withPR.ID)
			}
		})
	}
}

func TestSidebarSessionRowFullHitArea(t *testing.T) {
	for _, tc := range []struct {
		name      string
		themeMode int
	}{
		{"light", 1},
		{"dark", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := NewApp()
			app.DisableLiveTerminal()
			app.LocaleOverride = "en"
			app.ThemeMode = tc.themeMode
			app.Repos = []Repo{{
				ID:         "repo-1",
				Name:       "example/workspace",
				Path:       "/tmp/example-workspace",
				BaseBranch: "main",
			}}
			app.Threads = []*Thread{
				{
					ID:           "th-1",
					RepoID:       "repo-1",
					Title:        "Active session",
					Branch:       "feat/alpha",
					BaseBranch:   "main",
					WorktreePath: "/tmp/example-workspace/.worktrees/alpha",
					Provider:     ProviderAntigravity,
					ModelID:      "gemini-4-neon",
					ModelLabel:   "Gemini 4 Neon",
					Status:       StatusReady,
					IsDemo:       true,
				},
				{
					ID:           "th-2",
					RepoID:       "repo-1",
					Title:        "Second session",
					Branch:       "main",
					BaseBranch:   "main",
					WorktreePath: "/tmp/example-workspace",
					Workspace:    WorkspaceMainRepo,
					Provider:     ProviderAntigravity,
					ModelID:      "gemini-4-neon",
					ModelLabel:   "Gemini 4 Neon",
					Status:       StatusReady,
					IsDemo:       true,
				},
			}
			app.Panes = []*ChatPane{{
				ID:        "pane-1",
				ActiveTab: 0,
				Tabs:      []*ChatTab{{ID: "tab-1", ThreadID: "th-1"}},
			}}
			app.FocusedPane = 0

			tester := ui.NewTester(app.View, 1200, 760)

			rowRect, ok := tester.Find("Second session")
			if !ok {
				t.Fatalf("could not find Second session row")
			}
			pinLabel := app.tf("sidebar.pinSession", map[string]any{"title": "Second session"})
			pinRect, ok := tester.Find(pinLabel)
			if !ok {
				t.Fatalf("could not find pin button %q", pinLabel)
			}
			// Outer session card wraps the 18px pin button plus 5px vertical padding and 1px border on both sides (~30px total).
			if rowRect.H < pinRect.H+8 {
				t.Fatalf("expected session clickable row height to include card padding (>= %.1f), got %.1f", pinRect.H+8, rowRect.H)
			}

			// Clicking the top padding, bottom padding, left padding, and right-side model tag ("neon")
			// must all select the session.
			modelTagPt := ui.Point{X: pinRect.X - 10, Y: pinRect.Y + pinRect.H/2}
			targets := []struct {
				name string
				pt   ui.Point
			}{
				{"top padding", ui.Point{X: rowRect.X + 24, Y: rowRect.Y + 2}},
				{"bottom padding", ui.Point{X: rowRect.X + 24, Y: rowRect.Y + rowRect.H - 2}},
				{"left padding", ui.Point{X: rowRect.X + 2, Y: rowRect.Y + rowRect.H/2}},
				{"right model tag", modelTagPt},
			}
			for _, target := range targets {
				app.selectThread("th-1")
				app.Sync()
				tester.Frame()
				if app.activeTab().ThreadID != "th-1" {
					t.Fatalf("reset to th-1 failed")
				}
				tester.ClickAt(target.pt)
				if got := app.activeTab().ThreadID; got != "th-2" {
					t.Errorf("clicking %s at (%.1f, %.1f) did not select th-2 (active=%q, rowRect=%+v, pinRect=%+v)", target.name, target.pt.X, target.pt.Y, got, rowRect, pinRect)
				}
			}

			// Clicking the inner pin button on an inactive row must pin without switching the active thread.
			app.selectThread("th-1")
			app.Sync()
			tester.Frame()
			if err := tester.Click(pinLabel); err != nil {
				t.Fatalf("click pin button: %v", err)
			}
			if !app.Threads[1].Pinned {
				t.Fatalf("expected th-2 to be pinned after clicking pin button")
			}
			if got := app.activeTab().ThreadID; got != "th-1" {
				t.Fatalf("clicking pin button must not select th-2 (active=%q)", got)
			}

			// Clicking the inner remove button on an inactive row must arm removal without switching the active thread.
			rmLabel := app.tf("sidebar.removeSession", map[string]any{"title": "Second session"})
			if err := tester.Click(rmLabel); err != nil {
				t.Fatalf("click remove button: %v", err)
			}
			if !app.isConfirmArmed("sess-rm-th-2") && !app.isConfirmArmed("pin-rm-th-2") {
				t.Fatalf("expected remove confirmation armed after clicking remove button")
			}
			if got := app.activeTab().ThreadID; got != "th-1" {
				t.Fatalf("clicking remove button must not select th-2 (active=%q)", got)
			}
		})
	}
}

func TestSidebarWorktreeAndRepoRowFullHitArea(t *testing.T) {
	app := NewApp()
	app.DisableLiveTerminal()
	app.LocaleOverride = "en"
	app.Repos = []Repo{{
		ID:         "repo-1",
		Name:       "example/workspace",
		Path:       "/tmp/example-workspace",
		BaseBranch: "main",
	}}
	app.Threads = []*Thread{
		{
			ID:           "th-1",
			RepoID:       "repo-1",
			Title:        "First session",
			Branch:       "feat/alpha",
			BaseBranch:   "main",
			WorktreePath: "/tmp/example-workspace/.worktrees/alpha",
			Provider:     ProviderClaude,
			Status:       StatusReady,
			IsDemo:       true,
		},
		{
			ID:           "th-2",
			RepoID:       "repo-1",
			Title:        "Second session",
			Branch:       "feat/beta",
			BaseBranch:   "main",
			WorktreePath: "/tmp/example-workspace/.worktrees/beta",
			Provider:     ProviderClaude,
			Status:       StatusReady,
			IsDemo:       true,
			Files:        []*DiffFile{{Path: "a.go", Added: 12, Deleted: 3}},
		},
	}
	app.Panes = []*ChatPane{{
		ID:        "pane-1",
		ActiveTab: 0,
		Tabs:      []*ChatTab{{ID: "tab-1", ThreadID: "th-1"}},
	}}
	app.FocusedPane = 0

	tester := ui.NewTester(app.View, 1200, 760)

	// Clicking the top padding and right-side diff stat ("+12") on the beta worktree header row must select th-2.
	wtRect, ok := tester.Find("beta")
	if !ok {
		t.Fatalf("could not find beta worktree row")
	}
	diffRect, ok := tester.Find("+12")
	if !ok {
		t.Fatalf("could not find worktree diff stat '+12'")
	}
	for _, tc := range []struct {
		name string
		pt   ui.Point
	}{
		{"worktree top edge", ui.Point{X: wtRect.X + 40, Y: wtRect.Y + 1}},
		{"worktree diff stat", diffRect.Center()},
	} {
		app.selectThread("th-1")
		app.Sync()
		tester.Frame()
		tester.ClickAt(tc.pt)
		if got := app.activeTab().ThreadID; got != "th-2" {
			t.Fatalf("clicking %s did not select th-2 (active=%q)", tc.name, got)
		}
	}

	// Clicking the worktree fold chevron must collapse without switching the active thread.
	app.selectThread("th-1")
	app.Sync()
	tester.Frame()
	foldLabel := app.tf("sidebar.toggleWorktree", map[string]any{"branch": "beta"})
	if err := tester.Click(foldLabel); err != nil {
		t.Fatalf("click fold chevron: %v", err)
	}
	wtKey := normalizeWorktreeKey("repo-1", "/tmp/example-workspace/.worktrees/beta", "feat/beta")
	if !app.WorktreeCardCollapsed[wtKey] {
		t.Fatalf("expected beta worktree collapsed after clicking chevron")
	}
	if got := app.activeTab().ThreadID; got != "th-1" {
		t.Fatalf("clicking worktree chevron must not switch active thread (active=%q)", got)
	}

	// Clicking the top edge and right-side worktree count ("2") on the repo header row must toggle RepoCollapsed.
	repoRect, ok := tester.Find("example/workspace")
	if !ok {
		t.Fatalf("could not find repo header")
	}
	addWtLabel := app.tf("sidebar.newWorktreeInRepo", map[string]any{"name": "example/workspace"})
	addWtRect, ok := tester.Find(addWtLabel)
	if !ok {
		t.Fatalf("could not find add worktree button")
	}
	countPt := ui.Point{X: addWtRect.X + addWtRect.W + 6, Y: addWtRect.Y + addWtRect.H/2}
	topEdgePt := ui.Point{X: repoRect.X + 24, Y: repoRect.Y + 1}

	tester.ClickAt(topEdgePt)
	if !app.RepoCollapsed["repo-1"] {
		t.Fatalf("clicking repo header top edge at (%.1f, %.1f) did not collapse repo-1", topEdgePt.X, topEdgePt.Y)
	}
	tester.ClickAt(countPt)
	if app.RepoCollapsed["repo-1"] {
		t.Fatalf("clicking repo worktree count at (%.1f, %.1f) did not expand repo-1 (repoRect=%+v, addWtRect=%+v)", countPt.X, countPt.Y, repoRect, addWtRect)
	}

	// Right-clicking the right-side worktree count on the repo header must open the repo menu.
	tester.RightClickAt(countPt)
	if app.repoMenu.id != "repo-1" {
		t.Fatalf("right-clicking repo worktree count at (%.1f, %.1f) did not open repo menu", countPt.X, countPt.Y)
	}
	tester.Key(0, ui.KeyEscape)

	// Clicking the inner "+" button on the repo header must open the New Worktree modal without collapsing the repo.
	if err := tester.Click(addWtLabel); err != nil {
		t.Fatalf("click add worktree button: %v", err)
	}
	if app.RepoCollapsed["repo-1"] {
		t.Fatalf("clicking '+' button must not collapse repo-1")
	}
	if !app.NewWorktree.Open {
		t.Fatalf("expected New Worktree modal open after clicking '+' button")
	}
}
