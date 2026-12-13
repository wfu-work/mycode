package mycodeui

import (
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/components"
	"mycode/internal/config"

	"github.com/egoist/mygo/style"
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

			app.SearchQuery = "synthetic feature"
			app.Sync()
			tester.Frame()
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
				{ID: "th-0", Title: "Pinned chat", Workspace: "quick", Pinned: true},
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

func TestSidebarDividerHiddenAndWidthClamped(t *testing.T) {
	colorDist := func(a, b color.RGBA) int {
		abs := func(v int) int {
			if v < 0 {
				return -v
			}
			return v
		}
		return abs(int(a.R)-int(b.R)) + abs(int(a.G)-int(b.G)) + abs(int(a.B)-int(b.B))
	}

	for _, tc := range []struct {
		name      string
		themeMode int
		dark      bool
	}{
		{"light", 1, false},
		{"dark", 2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := NewApp()
			app.DisableLiveTerminal()
			app.LocaleOverride = "en"
			app.ThemeMode = tc.themeMode
			app.Panes = []*ChatPane{{ID: "pane-1", Tabs: []*ChatTab{{ID: "tab-1"}}}}

			tester := ui.NewTester(app.View, 1200, 760)
			pal := components.NewPalette(tc.dark)
			stageRGBA := color.RGBA{R: pal.Stage.R, G: pal.Stage.G, B: pal.Stage.B, A: 255}
			bgRGBA := color.RGBA{R: pal.Background.R, G: pal.Background.G, B: pal.Background.B, A: 255}
			accentRGBA := color.RGBA{R: pal.PrimaryBg.R, G: pal.PrimaryBg.G, B: pal.PrimaryBg.B, A: 255}

			findDivider := func() ui.Rect {
				t.Helper()
				d, ok := tester.Find("Divider")
				if !ok {
					t.Fatal("could not find sidebar Divider")
				}
				return d
			}

			assertNoDividerLine := func(phase string, seamX int) {
				t.Helper()
				img := tester.Image()
				// In the top bar (y=20) both sides share pal.Stage; in the body
				// (y=220, 420) sidebar is pal.Stage and main area is pal.Background.
				// Neither band may contain a vertical divider hairline (nor Accent).
				for _, y := range []int{20, 220, 420} {
					for x := seamX - 2; x <= seamX+2; x++ {
						got := img.RGBAAt(x, y)
						if colorDist(got, accentRGBA) < 24 {
							t.Fatalf("%s: unexpected divider accent pixel %v at (%d, %d) (accent=%v)", phase, got, x, y, accentRGBA)
						}
						if colorDist(got, stageRGBA) > 8 && colorDist(got, bgRGBA) > 8 {
							t.Fatalf("%s: unexpected seam pixel %v at (%d, %d) (want stage=%v or bg=%v)", phase, got, x, y, stageRGBA, bgRGBA)
						}
					}
				}
			}

			divider := findDivider()
			assertNoDividerLine("at rest", int(divider.X))

			// Hovering the resize handle must keep CursorResizeEW without painting a divider line.
			gripPt := ui.Point{X: divider.X - 1, Y: divider.Center().Y}
			tester.MoveTo(gripPt)
			if got := tester.Cursor(); got != style.CursorResizeEW {
				t.Fatalf("hover cursor = %v, want %v", got, style.CursorResizeEW)
			}
			assertNoDividerLine("hovered", int(divider.X))

			// Dragging far left must clamp at minSidebarWidth and paint no divider line.
			tester.Press(gripPt, 0)
			tester.MoveTo(ui.Point{X: 20, Y: gripPt.Y})
			if app.SidebarWidth != minSidebarWidth {
				t.Fatalf("drag far left width = %.1f, want %.1f", app.SidebarWidth, float32(minSidebarWidth))
			}
			divider = findDivider()
			assertNoDividerLine("dragging at min", int(divider.X))
			tester.Release(ui.Point{X: 20, Y: gripPt.Y})
			assertNoDividerLine("after release at min", int(divider.X))

			// Keyboard Left must also stay clamped at minSidebarWidth.
			tester.Key(0, ui.KeyLeft)
			if app.SidebarWidth != minSidebarWidth {
				t.Fatalf("KeyLeft at min width = %.1f, want %.1f", app.SidebarWidth, float32(minSidebarWidth))
			}

			// Dragging far right must clamp at maxSidebarWidth and paint no divider line.
			divider = findDivider()
			tester.Drag(ui.Point{X: divider.X - 1, Y: divider.Center().Y}, ui.Point{X: 1100, Y: divider.Center().Y})
			if app.SidebarWidth != maxSidebarWidth {
				t.Fatalf("drag far right width = %.1f, want %.1f", app.SidebarWidth, float32(maxSidebarWidth))
			}
			divider = findDivider()
			assertNoDividerLine("at max", int(divider.X))

			// In a narrower window (760 DIPs at 14/13 zoom -> ~818px; use 820px width
			// so room in DIPs is ~761 and SecondMin=420 caps sidebar well below 420).
			tester.Resize(760, 760)
			tester.Frame()
			divider = findDivider()
			tester.Drag(ui.Point{X: divider.X - 1, Y: divider.Center().Y}, ui.Point{X: 700, Y: divider.Center().Y})
			if app.SidebarWidth < minSidebarWidth || app.SidebarWidth >= maxSidebarWidth {
				t.Fatalf("narrow window drag right width = %.1f, want strictly between [%.1f, %.1f)", app.SidebarWidth, float32(minSidebarWidth), float32(maxSidebarWidth))
			}

			// Restore wide window and verify double-click resets to defaultSidebarWidth.
			tester.Resize(1200, 760)
			tester.Frame()
			divider = findDivider()
			tester.ClickCount(ui.Point{X: divider.X - 1, Y: divider.Center().Y}, 2)
			tester.Frame()
			if app.SidebarWidth != defaultSidebarWidth {
				t.Fatalf("double-click reset width = %.1f, want %.1f", app.SidebarWidth, float32(defaultSidebarWidth))
			}
		})
	}

	// Out-of-bounds initial SidebarWidth values clamp on mount.
	for _, initial := range []struct {
		in, want float32
	}{
		{0, defaultSidebarWidth},
		{80, minSidebarWidth},
		{900, maxSidebarWidth},
	} {
		app := NewApp()
		app.DisableLiveTerminal()
		app.SidebarWidth = initial.in
		app.Panes = []*ChatPane{{ID: "pane-1", Tabs: []*ChatTab{{ID: "tab-1"}}}}
		_ = ui.NewTester(app.View, 1200, 760)
		if app.SidebarWidth != initial.want {
			t.Fatalf("initial SidebarWidth %.1f clamped to %.1f, want %.1f", initial.in, app.SidebarWidth, initial.want)
		}
	}
}

func TestSidebarScheme3CalmNavSearchAndLocalService(t *testing.T) {
	for _, tc := range []struct {
		name      string
		locale    string
		themeMode int
	}{
		{"light-zh", "zh-Hans", 1},
		{"dark-en", "en", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := NewApp()
			app.DisableLiveTerminal()
			app.LocaleOverride = tc.locale
			app.ThemeMode = tc.themeMode
			app.Repos = []Repo{{ID: "repo-empty", Name: "GPT", Path: "/tmp/gpt"}}
			app.Threads = []*Thread{
				{ID: "q-1", Title: "AI Identity Inquiry", Workspace: WorkspaceQuick, Provider: ProviderAntigravity, ModelID: "gemini-4-neon", Status: StatusReady, IsDemo: true},
				{ID: "q-2", Title: "Go Escape Analysis", Workspace: WorkspaceQuick, Provider: ProviderClaude, ModelID: "claude-opus", Status: StatusWaiting, IsDemo: true},
			}
			app.Panes = []*ChatPane{{ID: "pane-1", Tabs: []*ChatTab{{ID: "tab-1", ThreadID: "q-1"}}}}

			tester := ui.NewTester(app.View, 1200, 760)

			// Status filter bar and waiting pill badge must not appear in Scheme 3.
			for _, removed := range []string{
				app.t("sidebar.filterAll"),
				app.t("sidebar.filterWaiting"),
				app.t("sidebar.filterRunning"),
				app.t("sidebar.badgeWaiting"),
			} {
				if tester.HasText(removed) {
					t.Fatalf("unexpected removed status UI %q in sidebar", removed)
				}
			}

			// Empty Pinned section is hidden until at least one session is pinned.
			if _, ok := tester.Find(app.t("sidebar.togglePinnedSection")); ok {
				t.Fatalf("expected empty Pinned section hidden")
			}

			// Permanent search input is hidden at rest; clicking the borderless Search icon opens it.
			if _, ok := tester.Find(app.t("sidebar.searchPlaceholder")); ok {
				t.Fatalf("search input should stay hidden until Search icon is clicked")
			}
			if !tester.HasText(app.t("tab.newChat")) {
				t.Fatalf("expected calm nav row New Chat, got %q", tester.Texts())
			}
			if tester.HasText(app.t("sidebar.addProject")) {
				t.Fatalf("unexpected removed Add project row %q in sidebar", app.t("sidebar.addProject"))
			}
			if _, ok := tester.Find(app.t("sidebar.addRepoTitle")); !ok {
				t.Fatalf("expected add-project button on Projects section header")
			}
			if !tester.HasText(app.t("sidebar.emptySessionsShort")) {
				t.Fatalf("expected clean empty repo row %q", app.t("sidebar.emptySessionsShort"))
			}

			if err := tester.Click(app.t("sidebar.searchToggle")); err != nil {
				t.Fatalf("click search toggle: %v", err)
			}
			if !app.CommandPalette.Open {
				t.Fatalf("expected clicking Search icon to open floating Search / Command panel")
			}
			for _, want := range []string{
				app.t("cmdPalette.groupActions"),
				app.tf("cmdPalette.newSessionInProject", map[string]any{"name": "GPT"}),
				app.t("cmdPalette.newSessionOtherProject"),
				app.t("cmdPalette.newQuickChat"),
				app.t("cmdPalette.createProject"),
				app.t("cmdPalette.quotaAndUsage"),
				app.t("cmdPalette.settingsItem"),
				app.t("cmdPalette.groupRecentSessions"),
				app.t("cmdPalette.groupRecentProjects"),
			} {
				if !tester.HasText(want) {
					t.Fatalf("expected search panel entry %q among %q", want, tester.Texts())
				}
			}
			tester.Type("Escape")
			if !tester.HasText("Go Escape Analysis") {
				t.Fatalf("search panel should match filtered sessions live, got %q", tester.Texts())
			}
			tester.Key(0, ui.KeyEscape)
			tester.Frame()
			if app.CommandPalette.Open || app.CommandPalette.Query != "" {
				t.Fatalf("Escape should close and clear search panel, got open=%v query=%q", app.CommandPalette.Open, app.CommandPalette.Query)
			}

			// Pinning a session makes the Pinned section appear automatically.
			app.togglePinThread("q-2")
			tester.Frame()
			if _, ok := tester.Find(app.t("sidebar.togglePinnedSection")); !ok {
				t.Fatalf("expected Pinned section to appear after pinning a session")
			}

			// Footer shows Local Service trigger; clicking opens popover with Online badge & Hook port row.
			if err := tester.Click(app.t("sidebar.localService")); err != nil {
				t.Fatalf("click local service trigger: %v", err)
			}
			if !tester.HasText(app.t("sidebar.serviceOnline")) || !tester.HasText(app.t("sidebar.hookPortLabel")) {
				t.Fatalf("expected Local Service popover details, got %q", tester.Texts())
			}
		})
	}
}

func TestSidebarMultiRepoWorktreeRowNoOverlap(t *testing.T) {
	subRepos := make([]string, 35)
	for i := range subRepos {
		subRepos[i] = fmt.Sprintf("repo-%02d", i+1)
	}
	for _, width := range []float32{defaultSidebarWidth, minSidebarWidth} {
		t.Run(fmt.Sprintf("w%.0f", width), func(t *testing.T) {
			app := NewApp()
			app.DisableLiveTerminal()
			app.LocaleOverride = "zh-Hans"
			app.ThemeMode = 1
			app.SidebarWidth = width
			app.Repos = []Repo{{
				ID:       "repo-gpt",
				Name:     "GPT",
				Path:     "/tmp/GPT",
				NonGit:   true,
				SubRepos: subRepos,
				IsDemo:   true,
			}}
			app.Threads = []*Thread{{
				ID:           "th-gpt",
				RepoID:       "repo-gpt",
				Title:        "Antigravity",
				WorktreePath: "/tmp/GPT",
				Workspace:    WorkspaceMainRepo,
				Provider:     ProviderAntigravity,
				ModelID:      "gemini-4-neon",
				Status:       StatusReady,
				IsDemo:       true,
				Files:        []*DiffFile{{Path: "bulk.go", Added: 244695, Deleted: 232905}},
			}}
			app.Panes = []*ChatPane{{ID: "pane-1", Tabs: []*ChatTab{{ID: "tab-1", ThreadID: "th-gpt"}}}}

			tester := ui.NewTester(app.View, 1200, 760)
			labelText := app.tf("sidebar.multiRepoBadge", map[string]any{"count": 35})
			lblRect, ok := tester.Find(labelText)
			if !ok {
				t.Fatalf("missing multi-repo label %q", labelText)
			}
			addRect, ok := tester.Find("+245k")
			if !ok {
				t.Fatalf("missing compact added diff '+245k' among %q", tester.Texts())
			}
			delRect, ok := tester.Find("-233k")
			if !ok {
				t.Fatalf("missing compact deleted diff '-233k' among %q", tester.Texts())
			}
			if lblRect.X+lblRect.W > addRect.X {
				t.Fatalf("worktree label %q (%+v) overlaps added diff '+245k' (%+v)", labelText, lblRect, addRect)
			}
			if addRect.X+addRect.W > delRect.X {
				t.Fatalf("added diff '+245k' (%+v) overlaps deleted diff '-233k' (%+v)", addRect, delRect)
			}
		})
	}
}

func TestSidebarProjectSortAndHeaderActions(t *testing.T) {
	for _, tc := range []struct {
		name      string
		locale    string
		themeMode int
	}{
		{"light-zh", "zh-Hans", 1},
		{"dark-en", "en", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "preferences.json")
			now := time.Now().Truncate(time.Second)
			repoZ := t.TempDir()
			repoA := t.TempDir()
			repoM := t.TempDir()

			prefs := config.DefaultPreferences()
			prefs.Onboarded = true
			prefs.Locale = tc.locale
			prefs.ThemeMode = tc.themeMode
			prefs.Repos = []config.SavedRepo{
				{ID: "repo-z", Name: "Zebra", Path: repoZ},
				{ID: "repo-a", Name: "Alpha", Path: repoA},
				{ID: "repo-m", Name: "Middle", Path: repoM},
			}
			prefs.Threads = []config.SavedThread{
				{ID: "th-z", RepoID: "repo-z", Title: "Zebra task", Workspace: "main", Branch: "main", WorktreePath: repoZ, LastActiveUnix: now.Add(-10 * time.Minute).Unix()},
				{ID: "th-m", RepoID: "repo-m", Title: "Middle task", Workspace: "main", Branch: "main", WorktreePath: repoM, LastActiveUnix: now.Unix()},
			}

			app := NewApp()
			app.DisableLiveTerminal()
			app.ApplyPreferences(path, prefs)
			defer app.Close()
			tester := ui.NewTester(app.View, 1200, 760)

			// Verify sort and add-project icons sit side by side on the Projects header row.
			sortRect, okSort := tester.Find(app.t("sidebar.sortProjects"))
			addRect, okAdd := tester.Find(app.t("sidebar.addRepoTitle"))
			if !okSort || !okAdd || sortRect.X+sortRect.W > addRect.X || sortRect.Center().Y < addRect.Y || sortRect.Center().Y > addRect.Y+addRect.H {
				t.Fatalf("expected sort button before add-project button on Projects header, got sort=%+v add=%+v", sortRect, addRect)
			}

			assertOrder := func(phase, first, second, third string) {
				t.Helper()
				r1, ok1 := tester.Find(first)
				r2, ok2 := tester.Find(second)
				r3, ok3 := tester.Find(third)
				if !ok1 || !ok2 || !ok3 {
					t.Fatalf("%s: missing repo rows (%v, %v, %v)", phase, ok1, ok2, ok3)
				}
				if !(r1.Y < r2.Y && r2.Y < r3.Y) {
					t.Fatalf("%s: expected order %s < %s < %s, got Y=(%.1f, %.1f, %.1f)", phase, first, second, third, r1.Y, r2.Y, r3.Y)
				}
			}

			// Default: Added order (Zebra, Alpha, Middle).
			assertOrder("added", "Zebra", "Alpha", "Middle")

			// Switch to Name sort (Alpha, Middle, Zebra).
			if err := tester.Click(app.t("sidebar.sortProjects")); err != nil {
				t.Fatalf("open sort popover: %v", err)
			}
			if err := tester.Click(app.t("sidebar.sortName")); err != nil {
				t.Fatalf("pick name sort: %v", err)
			}
			if app.ProjectSort != ProjectSortName {
				t.Fatalf("expected ProjectSort=%q, got %q", ProjectSortName, app.ProjectSort)
			}
			assertOrder("name", "Alpha", "Middle", "Zebra")

			// Switch to Recent activity sort (Middle, Zebra, Alpha).
			if err := tester.Click(app.t("sidebar.sortProjects")); err != nil {
				t.Fatalf("reopen sort popover: %v", err)
			}
			if err := tester.Click(app.t("sidebar.sortRecent")); err != nil {
				t.Fatalf("pick recent sort: %v", err)
			}
			if app.ProjectSort != ProjectSortRecent {
				t.Fatalf("expected ProjectSort=%q, got %q", ProjectSortRecent, app.ProjectSort)
			}
			assertOrder("recent", "Middle", "Zebra", "Alpha")

			// Switch back to Added order (Zebra, Alpha, Middle).
			if err := tester.Click(app.t("sidebar.sortProjects")); err != nil {
				t.Fatalf("reopen sort popover for added: %v", err)
			}
			if err := tester.Click(app.t("sidebar.sortAdded")); err != nil {
				t.Fatalf("pick added sort: %v", err)
			}
			if app.ProjectSort != ProjectSortAdded {
				t.Fatalf("expected ProjectSort=%q, got %q", ProjectSortAdded, app.ProjectSort)
			}
			assertOrder("restored-added", "Zebra", "Alpha", "Middle")

			// Persistence round-trip for ProjectSort.
			if err := tester.Click(app.t("sidebar.sortProjects")); err != nil {
				t.Fatalf("open sort popover before restart: %v", err)
			}
			if err := tester.Click(app.t("sidebar.sortRecent")); err != nil {
				t.Fatalf("pick recent sort before restart: %v", err)
			}
			app.Close()
			saved, err := config.Load(path)
			if err != nil {
				t.Fatalf("reload prefs: %v", err)
			}
			if saved.Sidebar.ProjectSort != ProjectSortRecent {
				t.Fatalf("expected persisted ProjectSort=%q, got %q", ProjectSortRecent, saved.Sidebar.ProjectSort)
			}
			app2 := NewApp()
			app2.DisableLiveTerminal()
			app2.ApplyPreferences(path, saved)
			defer app2.Close()
			tester = ui.NewTester(app2.View, 1200, 760)
			assertOrder("persisted-recent", "Middle", "Zebra", "Alpha")
		})
	}
}

func TestSidebarCreateProjectModalFlow(t *testing.T) {
	for _, tc := range []struct {
		name      string
		locale    string
		themeMode int
	}{
		{"dark-zh", "zh-Hans", 2},
		{"light-en", "en", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmpBase := t.TempDir()
			if resolved, err := filepath.EvalSymlinks(tmpBase); err == nil {
				tmpBase = resolved
			}
			gitDir := filepath.Join(tmpBase, "demo-service")
			initSynthGitRepo(t, gitDir, "main")
			plainDir := filepath.Join(tmpBase, "notes-dir")
			if err := os.MkdirAll(plainDir, 0o755); err != nil {
				t.Fatal(err)
			}

			prefsPath := filepath.Join(t.TempDir(), "mycode", "preferences.json")
			app := NewApp()
			app.DisableLiveTerminal()
			app.PrefsPath = prefsPath
			app.LocaleOverride = tc.locale
			app.ThemeMode = tc.themeMode
			app.clearDemoData()
			defer app.Close()

			pickedDir := gitDir
			app.pickFolderFunc = func() (string, error) { return pickedDir, nil }

			tester := ui.NewTester(app.View, 1200, 760)

			// 1. Click folderPlus on Projects section header -> opens Create Project modal.
			if err := tester.Click(app.t("sidebar.addRepoTitle")); err != nil {
				t.Fatalf("click add project icon: %v", err)
			}
			if !app.CreateProject.Open {
				t.Fatalf("expected CreateProject modal open")
			}
			for _, want := range []string{
				app.t("createProject.title"),
				app.t("createProject.nameLabel"),
				app.t("createProject.sourceFolderLabel"),
				app.t("createProject.addFolder"),
				app.t("createProject.folderHint"),
			} {
				if !tester.HasText(want) {
					t.Fatalf("missing modal text %q among %q", want, tester.Texts())
				}
			}

			// Confirm button is disabled until a source folder is selected.
			app.confirmCreateProject()
			if !app.CreateProject.Open || len(app.Repos) != 0 {
				t.Fatalf("expected create blocked without source folder")
			}

			// 2. Pick a Git repository folder -> auto-fills project name and enables confirm.
			if err := tester.Click(app.t("createProject.addFolder")); err != nil {
				t.Fatalf("click Add folder button: %v", err)
			}
			if app.CreateProject.Folder != gitDir || app.CreateProject.Name != "demo-service" {
				t.Fatalf("expected auto-filled folder/name, got folder=%q name=%q", app.CreateProject.Folder, app.CreateProject.Name)
			}
			if !tester.HasText(app.t("createProject.changeFolder")) {
				t.Fatalf("expected Change folder button after picking folder")
			}
			if err := tester.Click(app.t("createProject.confirm")); err != nil {
				t.Fatalf("click confirm create project: %v", err)
			}
			if app.CreateProject.Open {
				t.Fatalf("expected CreateProject modal closed after confirm")
			}
			if len(app.Repos) != 1 || app.Repos[0].Name != "demo-service" || app.Repos[0].Path != gitDir {
				t.Fatalf("unexpected created repo: %+v", app.Repos)
			}

			// 3. Open again, enter custom project name before picking a plain folder -> preserves custom name.
			pickedDir = plainDir
			if err := tester.Click(app.t("sidebar.addRepoTitle")); err != nil {
				t.Fatalf("reopen create project modal: %v", err)
			}
			tester.Type("Custom Workspace")
			if err := tester.Click(app.t("createProject.addFolder")); err != nil {
				t.Fatalf("pick plain folder: %v", err)
			}
			if app.CreateProject.Name != "Custom Workspace" {
				t.Fatalf("expected custom name preserved, got %q", app.CreateProject.Name)
			}
			if err := tester.Click(app.t("createProject.confirm")); err != nil {
				t.Fatalf("confirm custom project: %v", err)
			}
			if len(app.Repos) != 2 || app.Repos[0].Name != "Custom Workspace" || !app.Repos[0].NonGit || app.Repos[0].Path != plainDir {
				t.Fatalf("unexpected custom project repo: %+v", app.Repos)
			}

			// 4. Open again and cancel closes cleanly.
			if err := tester.Click(app.t("sidebar.addRepoTitle")); err != nil {
				t.Fatalf("reopen create project modal for cancel: %v", err)
			}
			if err := tester.Click(app.t("rename.cancel")); err != nil {
				t.Fatalf("click cancel: %v", err)
			}
			if app.CreateProject.Open {
				t.Fatalf("expected modal closed after Cancel")
			}
		})
	}
}

func TestSidebarSearchPanelSubmodesAndActions(t *testing.T) {
	app := NewApp()
	app.DisableLiveTerminal()
	app.LocaleOverride = "zh-Hans"
	app.ThemeMode = 2
	app.Repos = []Repo{
		{ID: "repo-gpt", Name: "GPT", Path: "/Users/dev/Documents/GPT", NonGit: true, IsDemo: true},
		{ID: "repo-api", Name: "api-server", Path: "/Users/dev/Documents/api-server", BaseBranch: "main", Branches: []string{"main"}, IsDemo: true},
	}
	app.Threads = []*Thread{
		{
			ID:           "th-1",
			RepoID:       "repo-gpt",
			Title:        "你是谁?",
			WorktreePath: "/Users/dev/Documents/GPT",
			Workspace:    WorkspaceMainRepo,
			Provider:     ProviderAntigravity,
			Status:       StatusReady,
			LastActiveAt: time.Now().Add(-1 * time.Hour),
			IsDemo:       true,
		},
	}
	app.Panes = []*ChatPane{{ID: "pane-1", Tabs: []*ChatTab{{ID: "tab-1", ThreadID: "th-1"}}}}
	defer app.Close()

	tester := ui.NewTester(app.View, 1200, 760)

	// 1. Open Search panel from sidebar icon -> displays relative time and project path.
	if err := tester.Click(app.t("sidebar.searchToggle")); err != nil {
		t.Fatalf("click search icon: %v", err)
	}
	if !tester.HasText("1 小时") || !tester.HasText("/Users/dev/Documents/GPT") {
		t.Fatalf("expected recent session time and project path in search panel, got %q", tester.Texts())
	}

	// 2. Click "在其他项目新建会话…" -> enters PickProject sub-mode; Esc returns to main actions.
	if err := tester.Click(app.t("cmdPalette.newSessionOtherProject")); err != nil {
		t.Fatalf("click other project action: %v", err)
	}
	if !app.CommandPalette.Open || !app.CommandPalette.PickProject {
		t.Fatalf("expected PickProject sub-mode active")
	}
	if !tester.HasText(app.t("cmdPalette.pickProjectTitle")) || !tester.HasText("api-server") {
		t.Fatalf("expected project picker list, got %q", tester.Texts())
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if !app.CommandPalette.Open || app.CommandPalette.PickProject {
		t.Fatalf("expected first Esc to return from PickProject sub-mode to main panel")
	}

	// 3. Click "新建项目" -> closes search panel and opens Create Project modal.
	if err := tester.Click(app.t("cmdPalette.createProject")); err != nil {
		t.Fatalf("click create project action: %v", err)
	}
	if app.CommandPalette.Open || !app.CreateProject.Open {
		t.Fatalf("expected search panel closed and CreateProject modal open (palette=%v create=%v)", app.CommandPalette.Open, app.CreateProject.Open)
	}
	app.closeCreateProjectModal()
	tester.Frame()

	// 4. Click "额度与用量…" -> opens Quota popover.
	if err := tester.Click(app.t("sidebar.searchToggle")); err != nil {
		t.Fatalf("reopen search panel: %v", err)
	}
	if err := tester.Click(app.t("cmdPalette.quotaAndUsage")); err != nil {
		t.Fatalf("click quota action: %v", err)
	}
	if app.CommandPalette.Open || !app.sig.quotaPopoverOpen.Peek() {
		t.Fatalf("expected quota popover opened from search panel")
	}
}

func TestSidebarProjectFilterSearchAndFlatDisplay(t *testing.T) {
	for _, tc := range []struct {
		name      string
		locale    string
		themeMode int
	}{
		{"dark-zh", "zh-Hans", 2},
		{"light-en", "en", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "preferences.json")
			now := time.Now().Truncate(time.Second)
			repoGPT := t.TempDir()
			repoAlpha := t.TempDir()
			repoMiddle := t.TempDir()

			prefs := config.DefaultPreferences()
			prefs.Onboarded = true
			prefs.Locale = tc.locale
			prefs.ThemeMode = tc.themeMode
			prefs.Repos = []config.SavedRepo{
				{ID: "repo-gpt", Name: "GPT", Path: repoGPT},
				{ID: "repo-alpha", Name: "Alpha", Path: repoAlpha},
				{ID: "repo-mid", Name: "Middle", Path: repoMiddle},
			}
			prefs.Threads = []config.SavedThread{
				{ID: "th-old", RepoID: "repo-gpt", Title: "Old GPT task", Workspace: "main", Branch: "main", WorktreePath: repoGPT, LastActiveUnix: now.Add(-20 * time.Minute).Unix()},
				{ID: "th-new", RepoID: "repo-mid", Title: "Newest Middle task", Workspace: "main", Branch: "main", WorktreePath: repoMiddle, LastActiveUnix: now.Unix()},
				{ID: "th-mid", RepoID: "repo-alpha", Title: "Alpha task", Workspace: "main", Branch: "main", WorktreePath: repoAlpha, LastActiveUnix: now.Add(-5 * time.Minute).Unix()},
			}

			app := NewApp()
			app.DisableLiveTerminal()
			app.ApplyPreferences(path, prefs)
			defer app.Close()
			tester := ui.NewTester(app.View, 1200, 760)

			// 1. Open filter popover and verify all sections match the design.
			if err := tester.Click(app.t("sidebar.sortProjects")); err != nil {
				t.Fatalf("open project filter popover: %v", err)
			}
			tester.Advance(220 * time.Millisecond)
			for _, want := range []string{
				app.t("sidebar.allProjects"),
				app.t("sidebar.displayMode"),
				app.t("sidebar.displayGrouped"),
				app.t("sidebar.displayFlat"),
				app.t("sidebar.sortProjects"),
				app.t("sidebar.sortAdded"),
				app.t("sidebar.sortName"),
				app.t("sidebar.sortRecent"),
			} {
				if !tester.HasText(want) {
					t.Fatalf("expected popover text %q in %v", want, tester.Texts())
				}
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "project-filter-popover-"+tc.name+".png"), tester.Image())
			}

			// 2. Live search inside the popover narrows the project list.
			app.sig.projectFilterSearch.Set("mid")
			tester.Frame()
			if err := tester.Click("Middle"); err != nil {
				t.Fatalf("select filtered project Middle: %v", err)
			}
			if app.ProjectFilterID != "repo-mid" {
				t.Fatalf("expected ProjectFilterID=repo-mid, got %q", app.ProjectFilterID)
			}
			if _, ok := tester.Find("Alpha"); ok {
				t.Fatalf("expected Alpha to be hidden while filtered to Middle")
			}
			if _, ok := tester.Find("Alpha task"); ok {
				t.Fatalf("expected Alpha task to be hidden while filtered to Middle")
			}
			if _, ok := tester.Find("Middle"); !ok {
				t.Fatalf("expected filtered project Middle to remain visible")
			}

			// 3. Reopen popover (search auto-resets), switch back to All Projects, then switch to Flat by time.
			if err := tester.Click(app.t("sidebar.sortProjects")); err != nil {
				t.Fatalf("reopen filter popover: %v", err)
			}
			if got := app.sig.projectFilterSearch.Peek(); got != "" {
				t.Fatalf("expected search input cleared on reopen, got %q", got)
			}
			if err := tester.Click(app.t("sidebar.allProjects")); err != nil {
				t.Fatalf("click All projects: %v", err)
			}
			if app.ProjectFilterID != "" {
				t.Fatalf("expected ProjectFilterID cleared, got %q", app.ProjectFilterID)
			}

			if err := tester.Click(app.t("sidebar.sortProjects")); err != nil {
				t.Fatalf("reopen filter popover for flat display: %v", err)
			}
			if err := tester.Click(app.t("sidebar.displayFlat")); err != nil {
				t.Fatalf("select flat display mode: %v", err)
			}
			if app.ProjectDisplay != ProjectDisplayFlat {
				t.Fatalf("expected ProjectDisplay=%q, got %q", ProjectDisplayFlat, app.ProjectDisplay)
			}
			tester.Advance(280 * time.Millisecond)
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "project-filter-flat-"+tc.name+".png"), tester.Image())
			}

			// Verify chronological newest-first order: Newest Middle task -> Alpha task -> Old GPT task.
			r1, ok1 := tester.Find("Newest Middle task")
			r2, ok2 := tester.Find("Alpha task")
			r3, ok3 := tester.Find("Old GPT task")
			if !ok1 || !ok2 || !ok3 || !(r1.Y < r2.Y && r2.Y < r3.Y) {
				t.Fatalf("expected chronological flat order (Newest < Alpha < Old), got ok=(%v,%v,%v) Y=(%.1f,%.1f,%.1f)", ok1, ok2, ok3, r1.Y, r2.Y, r3.Y)
			}

			// 4. Filter to repo-gpt while in Flat mode + verify persistence across restart.
			if err := tester.Click(app.t("sidebar.sortProjects")); err != nil {
				t.Fatalf("reopen popover for single-repo flat filter: %v", err)
			}
			app.sig.projectFilterSearch.Set("gpt")
			tester.Frame()
			if err := tester.Click("GPT"); err != nil {
				t.Fatalf("pick GPT in flat mode: %v", err)
			}
			if _, ok := tester.Find("Newest Middle task"); ok {
				t.Fatalf("expected non-GPT thread hidden in flat mode when filtered to GPT")
			}
			if _, ok := tester.Find("Old GPT task"); !ok {
				t.Fatalf("expected GPT thread visible in flat mode when filtered to GPT")
			}

			app.Close()
			saved, err := config.Load(path)
			if err != nil {
				t.Fatalf("reload prefs: %v", err)
			}
			if saved.Sidebar.ProjectDisplay != ProjectDisplayFlat || saved.Sidebar.ProjectFilterID != "repo-gpt" {
				t.Fatalf("expected persisted display=flat filter=repo-gpt, got display=%q filter=%q", saved.Sidebar.ProjectDisplay, saved.Sidebar.ProjectFilterID)
			}

			// 5. Removing the filtered repo automatically resets ProjectFilterID.
			app2 := NewApp()
			app2.DisableLiveTerminal()
			app2.ApplyPreferences(path, saved)
			defer app2.Close()
			app2.removeRepo("repo-gpt")
			if app2.ProjectFilterID != "" {
				t.Fatalf("expected removing filtered repo to reset ProjectFilterID, got %q", app2.ProjectFilterID)
			}
		})
	}
}
