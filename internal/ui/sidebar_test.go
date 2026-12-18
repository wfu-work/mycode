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
	"mycode/internal/storage"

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

			collapseProjects := app.t("sidebar.collapseProjects")
			expandProjects := app.t("sidebar.expandProjects")
			checkBeforeAdd(collapseProjects, app.t("sidebar.addRepoTitle"))
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "mycode-sidebar-projects-expanded-"+tc.name+".png"), tester.Image())
			}

			// Collapsing Example Project hides its sessions while keeping Example Library's sessions visible.
			click("Example Project")
			checkVisible(false, "Synthetic main session", "Synthetic review session")
			checkVisible(true, "Example Project", "Synthetic feature session")
			click("Example Project")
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
				prefs, err = storage.Load(path)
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
			toggle := app.t("tab.toggleSidebarLabel")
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
			if tester.HasText("Nested session") || tester.HasText("Main session") {
				t.Fatal("repository reopened after restart")
			}
			click("mock-project")
			restart()
			if !tester.HasText("Nested session") || !tester.HasText("Main session") || !app.PinnedSectionCollapsed || !app.ChatsSectionCollapsed {
				t.Fatal("reopening the project should preserve the other collapsed sections")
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
			app.SidebarWidth = sidebarPRModelTagMinWidth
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
			// Model tag must align flush to the row's right padding (not shifted left by hidden hover buttons).
			if tagRect, ok := tester.Find("neon"); !ok {
				t.Fatalf("could not find model tag 'neon'")
			} else if gap := (rowRect.X + rowRect.W) - (tagRect.X + tagRect.W); gap > 14 {
				t.Fatalf("expected model tag aligned near row right edge (gap <= 14px), got gap=%.1f (row=%+v, tag=%+v)", gap, rowRect, tagRect)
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

	// Clicking the top padding of a session row directly under the repo must select th-2.
	sessRect, ok := tester.Find("Second session")
	if !ok {
		t.Fatalf("could not find Second session row")
	}
	app.selectThread("th-1")
	app.Sync()
	tester.Frame()
	tester.ClickAt(ui.Point{X: sessRect.X + 24, Y: sessRect.Y + 1})
	if got := app.activeTab().ThreadID; got != "th-2" {
		t.Fatalf("clicking session top edge did not select th-2 (active=%q)", got)
	}

	// Clicking the top edge and right-side session count ("2") on the repo header row must toggle RepoCollapsed.
	repoRect, ok := tester.Find("example/workspace")
	if !ok {
		t.Fatalf("could not find repo header")
	}
	addBtnLabel := app.tf("sidebar.newSessionInFolder", map[string]any{"name": "example/workspace"})
	addBtnRect, ok := tester.Find(addBtnLabel)
	if !ok {
		t.Fatalf("could not find add session button")
	}
	countPt := ui.Point{X: addBtnRect.X + addBtnRect.W + 6, Y: addBtnRect.Y + addBtnRect.H/2}
	topEdgePt := ui.Point{X: repoRect.X + 24, Y: repoRect.Y + 1}

	tester.ClickAt(topEdgePt)
	if !app.RepoCollapsed["repo-1"] {
		t.Fatalf("clicking repo header top edge at (%.1f, %.1f) did not collapse repo-1", topEdgePt.X, topEdgePt.Y)
	}
	tester.ClickAt(countPt)
	if app.RepoCollapsed["repo-1"] {
		t.Fatalf("clicking repo session count at (%.1f, %.1f) did not expand repo-1 (repoRect=%+v, addBtnRect=%+v)", countPt.X, countPt.Y, repoRect, addBtnRect)
	}

	// Right-clicking the right-side session count on the repo header must open the repo menu.
	tester.RightClickAt(countPt)
	if app.repoMenu.id != "repo-1" {
		t.Fatalf("right-clicking repo session count at (%.1f, %.1f) did not open repo menu", countPt.X, countPt.Y)
	}
	tester.Key(0, ui.KeyEscape)

	// Clicking the inner "+" button on the repo header must open a direct blank session for repo-1 without collapsing the repo.
	if err := tester.Click(addBtnLabel); err != nil {
		t.Fatalf("click add session button: %v", err)
	}
	if app.RepoCollapsed["repo-1"] {
		t.Fatalf("clicking '+' button must not collapse repo-1")
	}
	if cur := app.activeTab(); cur == nil || cur.ThreadID != "" || cur.NewSessionMode != NewSessionMainRepo {
		t.Fatalf("expected direct blank project session after clicking '+' button, got %+v", cur)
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
			app.FloatingCanvas = false
			app.Panes = []*ChatPane{{ID: "pane-1", Tabs: []*ChatTab{{ID: "tab-1"}}}}

			tester := ui.NewTester(app.View, 1200, 760)
			if app.SidebarWidth != minSidebarWidth {
				t.Fatalf("default SidebarWidth = %.1f, want minSidebarWidth %.1f", app.SidebarWidth, float32(minSidebarWidth))
			}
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

			blendOver := func(fg style.Color, bg color.RGBA) color.RGBA {
				a := float64(fg.A) / 255.0
				return color.RGBA{
					R: uint8(float64(fg.R)*a + float64(bg.R)*(1-a) + 0.5),
					G: uint8(float64(fg.G)*a + float64(bg.G)*(1-a) + 0.5),
					B: uint8(float64(fg.B)*a + float64(bg.B)*(1-a) + 0.5),
					A: 255,
				}
			}
			rimCol := pal.Border
			rimOverBg := blendOver(rimCol, bgRGBA)
			rimOverStage := blendOver(rimCol, stageRGBA)

			inSeamRange := func(got color.RGBA) bool {
				loR := min(int(stageRGBA.R), min(int(bgRGBA.R), min(int(rimOverBg.R), int(rimOverStage.R)))) - 4
				hiR := max(int(stageRGBA.R), max(int(bgRGBA.R), max(int(rimOverBg.R), int(rimOverStage.R)))) + 4
				loG := min(int(stageRGBA.G), min(int(bgRGBA.G), min(int(rimOverBg.G), int(rimOverStage.G)))) - 4
				hiG := max(int(stageRGBA.G), max(int(bgRGBA.G), max(int(rimOverBg.G), int(rimOverStage.G)))) + 4
				loB := min(int(stageRGBA.B), min(int(bgRGBA.B), min(int(rimOverBg.B), int(rimOverStage.B)))) - 4
				hiB := max(int(stageRGBA.B), max(int(bgRGBA.B), max(int(rimOverBg.B), int(rimOverStage.B)))) + 4
				return int(got.R) >= loR && int(got.R) <= hiR &&
					int(got.G) >= loG && int(got.G) <= hiG &&
					int(got.B) >= loB && int(got.B) <= hiB
			}

			assertNoDividerLine := func(phase string, seamX int) {
				t.Helper()
				img := tester.Image()
				// The main content pane fills 100% height edge-to-edge (zero top/bottom
				// outer gutters) with 12px top-left and bottom-left rounded corners
				// meeting the pal.Stage sidebar shell:
				// - Inside the 12px corner cutouts at (seamX+1, y=1/758), pal.Stage shows through.
				// - Past the 12px corner radius at (seamX+16, y=2/757), pal.Background spans full height.
				// - Along the vertical seam (y=20, 220, 420, 740) and corner edges (y=4, 755)
				//   only pal.Stage, pal.Background, or anti-aliased blends with the subtle
				//   0.5px FrameRim hairline may appear — never Accent or an opaque split divider.
				for _, y := range []int{1, 758} {
					if got := img.RGBAAt(seamX+1, y); colorDist(got, stageRGBA) > 8 {
						t.Fatalf("%s: expected rounded corner stage cutout at (%d, %d), got %v (want stage=%v)", phase, seamX+1, y, got, stageRGBA)
					}
				}
				for _, y := range []int{2, 757} {
					if got := img.RGBAAt(seamX-6, y); colorDist(got, stageRGBA) > 8 {
						t.Fatalf("%s: expected sidebar stage pixel at (%d, %d), got %v (want stage=%v)", phase, seamX-6, y, got, stageRGBA)
					}
					if got := img.RGBAAt(seamX+16, y); colorDist(got, bgRGBA) > 8 {
						t.Fatalf("%s: expected full-height content background at (%d, %d), got %v (want bg=%v)", phase, seamX+16, y, got, bgRGBA)
					}
				}
				for _, y := range []int{4, 20, 220, 420, 755} {
					for x := seamX - 2; x <= seamX+2; x++ {
						got := img.RGBAAt(x, y)
						if colorDist(got, accentRGBA) < 24 {
							t.Fatalf("%s: unexpected divider accent pixel %v at (%d, %d) (accent=%v)", phase, got, x, y, accentRGBA)
						}
						if !inSeamRange(got) {
							t.Fatalf("%s: unexpected seam pixel %v at (%d, %d) (want blend of stage=%v, bg=%v, rim=%v)", phase, got, x, y, stageRGBA, bgRGBA, rimOverBg)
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

func TestFloatingCanvasLayoutDetachedTopBarBottomGutterAndToggle(t *testing.T) {
	colorDist := func(a, b color.RGBA) int {
		abs := func(v int) int {
			if v < 0 {
				return -v
			}
			return v
		}
		return abs(int(a.R)-int(b.R)) + abs(int(a.G)-int(b.G)) + abs(int(a.B)-int(b.B))
	}

	app := NewApp()
	app.DisableLiveTerminal()
	app.LocaleOverride = "zh-Hans"
	app.ThemeMode = 1 // Light
	app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	app.Panes = []*ChatPane{{ID: "pane-1", Tabs: []*ChatTab{{ID: "tab-1"}}}}

	if !app.FloatingCanvas {
		t.Fatalf("expected FloatingCanvas enabled by default")
	}

	tester := ui.NewTester(app.View, 1200, 760)
	pal := components.NewPalette(false)
	stageRGBA := color.RGBA{R: pal.Stage.R, G: pal.Stage.G, B: pal.Stage.B, A: 255}
	bgRGBA := color.RGBA{R: pal.Background.R, G: pal.Background.G, B: pal.Background.B, A: 255}

	img := tester.Image()
	checkX := int(defaultSidebarWidth) + 80
	// 1. Floating card enabled: top status bar (y=12), bottom gutter (y=755), and right gutter (x=1196, y=300)
	// render on pal.Stage, while the floating card interior (y=90) renders on pal.Background.
	if got := img.RGBAAt(checkX, 12); colorDist(got, stageRGBA) > 8 {
		t.Fatalf("expected detached topbar on stage at (%d,12), got %v (want stage=%v)", checkX, got, stageRGBA)
	}
	if got := img.RGBAAt(checkX, 755); colorDist(got, stageRGBA) > 8 {
		t.Fatalf("expected bottom card gutter on stage at (%d,755), got %v (want stage=%v)", checkX, got, stageRGBA)
	}
	if got := img.RGBAAt(1196, 300); colorDist(got, stageRGBA) > 8 {
		t.Fatalf("expected right card gutter on stage at (1196,300), got %v (want stage=%v)", got, stageRGBA)
	}
	if got := img.RGBAAt(checkX, 90); colorDist(got, bgRGBA) > 8 {
		t.Fatalf("expected floating card interior on background at (%d,90), got %v (want bg=%v)", checkX, got, bgRGBA)
	}

	// 2. Open Settings -> Appearance: verify Settings itself honors FloatingCanvas
	// and shares the exact same left sidebar & outer canvas background as main Stage.
	app.OpenSettingsSection(settingsSecAppearance)
	tester.Frame()
	setImg := tester.Image()
	setShell := stageRGBA
	setCheckX := 320
	if got := setImg.RGBAAt(20, 600); colorDist(got, setShell) > 8 {
		t.Fatalf("expected Settings left sidebar to match main sidebar Stage at (20,600), got %v (want %v)", got, setShell)
	}
	if got := setImg.RGBAAt(setCheckX, 12); colorDist(got, setShell) > 8 {
		t.Fatalf("expected Settings detached breadcrumb on shellBg at (%d,12), got %v (want %v)", setCheckX, got, setShell)
	}
	if got := setImg.RGBAAt(setCheckX, 757); colorDist(got, setShell) > 8 {
		t.Fatalf("expected Settings bottom card gutter on shellBg at (%d,757), got %v (want %v)", setCheckX, got, setShell)
	}
	if got := setImg.RGBAAt(1197, 300); colorDist(got, setShell) > 8 {
		t.Fatalf("expected Settings right card gutter on shellBg at (1197,300), got %v (want %v)", got, setShell)
	}

	// Toggle off in Settings -> Appearance and verify immediate switch + persistence.
	if err := tester.Click(app.t("settings.appearance.floatingCanvas")); err != nil {
		t.Fatalf("click floatingCanvas switch: %v", err)
	}
	tester.Frame()
	if app.FloatingCanvas {
		t.Fatalf("expected FloatingCanvas toggled off from Settings -> Appearance")
	}
	setImgClassic := tester.Image()
	if got := setImgClassic.RGBAAt(setCheckX, 12); colorDist(got, bgRGBA) > 8 {
		t.Fatalf("expected Settings classic header inside white sheet at (%d,12), got %v (want bg=%v)", setCheckX, got, bgRGBA)
	}
	if got := setImgClassic.RGBAAt(setCheckX, 757); colorDist(got, bgRGBA) > 8 {
		t.Fatalf("expected Settings classic full-height sheet at (%d,757), got %v (want bg=%v)", setCheckX, got, bgRGBA)
	}

	loaded, err := storage.Load(app.PrefsPath)
	if err != nil {
		t.Fatalf("storage.Load: %v", err)
	}
	if loaded.FloatingCanvas == nil || *loaded.FloatingCanvas {
		t.Fatalf("expected persisted floating_canvas=false, got %v", loaded.FloatingCanvas)
	}

	// Close Settings and confirm classic full-height integrated sheet (y=12 & y=755 now pal.Background).
	app.closeSettings()
	app.Sync()
	tester.Frame()
	imgClassic := tester.Image()
	if got := imgClassic.RGBAAt(checkX, 12); colorDist(got, bgRGBA) > 8 {
		t.Fatalf("expected classic topbar inside background sheet at (%d,12), got %v (want bg=%v)", checkX, got, bgRGBA)
	}
	if got := imgClassic.RGBAAt(checkX, 755); colorDist(got, bgRGBA) > 8 {
		t.Fatalf("expected classic full-height sheet at (%d,755), got %v (want bg=%v)", checkX, got, bgRGBA)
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
	for _, width := range []float32{minSidebarWidth, sidebarPRModelTagMinWidth} {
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
			// In the flattened 2-level sidebar, "GPT" sits directly above "Antigravity" with no
			// intermediate multi-repo worktree row, while the active workspace badge renders in the chat header.
			repoRect, ok := tester.Find("GPT")
			if !ok {
				t.Fatalf("missing project header 'GPT'")
			}
			sessRect, ok := tester.Find("Antigravity")
			if !ok {
				t.Fatalf("missing session row 'Antigravity'")
			}
			if sessRect.Y < repoRect.Y+repoRect.H {
				t.Fatalf("session row (%+v) overlaps project header (%+v)", sessRect, repoRect)
			}
			labelText := app.tf("sidebar.multiRepoBadge", map[string]any{"count": 35})
			if !tester.HasText(labelText) {
				t.Fatalf("missing multi-repo badge %q in workspace header/canvas among %q", labelText, tester.Texts())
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
			saved, err := storage.Load(path)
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
			saved, err := storage.Load(path)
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

func TestRepoOptionsMenuEditRefreshRemove(t *testing.T) {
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
			dirA := filepath.Join(tmpBase, "alpha")
			dirB := filepath.Join(tmpBase, "beta")
			dirC := filepath.Join(tmpBase, "gamma")
			initSynthGitRepo(t, dirA, "main")
			initSynthGitRepo(t, dirB, "develop")
			initSynthGitRepo(t, dirC, "release")

			prefsPath := filepath.Join(t.TempDir(), "mycode", "preferences.json")
			app := NewApp()
			app.DisableLiveTerminal()
			app.ApplyPreferences(prefsPath, config.Preferences{
				Onboarded: true,
				Locale:    tc.locale,
				ThemeMode: tc.themeMode,
				Repos: []config.SavedRepo{
					{ID: "repo-a", Name: "Alpha", Path: dirA, BaseBranch: "main"},
					{ID: "repo-b", Name: "Beta", Path: dirB, BaseBranch: "develop"},
				},
			})
			defer app.Close()

			tester := ui.NewTester(app.View, 1200, 760)

			// 1. Inline refresh and delete buttons must no longer appear on the repo header row.
			if _, ok := tester.Find(app.tf("sidebar.syncRepo", map[string]any{"name": "Alpha"})); ok {
				t.Fatalf("expected inline refresh button removed from repo header")
			}
			if _, ok := tester.Find(app.tf("sidebar.removeRepo", map[string]any{"name": "Alpha"})); ok {
				t.Fatalf("expected inline remove button removed from repo header")
			}

			// 2. Opening the "..." menu exposes Edit, Refresh, Change avatar, and Remove.
			optLabel := app.tf("sidebar.repoOptions", map[string]any{"name": "Alpha"})
			if err := tester.Click(optLabel); err != nil {
				t.Fatalf("open repo options menu: %v", err)
			}
			for _, want := range []string{
				app.t("sidebar.repoEdit"),
				app.t("sidebar.repoRefresh"),
				app.t("sidebar.repoAvatarChange"),
				app.t("sidebar.repoRemove"),
			} {
				if !tester.HasText(want) {
					t.Fatalf("missing repo menu item %q among %q", want, tester.Texts())
				}
			}

			// 3. Edit project name via modal and verify persistence.
			if err := tester.Click(app.t("sidebar.repoEdit")); err != nil {
				t.Fatalf("click edit project: %v", err)
			}
			if !app.CreateProject.Open || app.CreateProject.EditRepoID != "repo-a" {
				t.Fatalf("expected edit modal open for repo-a, got %+v", app.CreateProject)
			}
			if !tester.HasText(app.t("editProject.title")) || !tester.HasText(app.t("editProject.confirm")) {
				t.Fatalf("expected edit project modal title/confirm among %q", tester.Texts())
			}
			app.sig.createProjectName.Set("Alpha Renamed")
			tester.Frame()
			if err := tester.Click(app.t("editProject.confirm")); err != nil {
				t.Fatalf("save edited project name: %v", err)
			}
			if app.CreateProject.Open {
				t.Fatalf("expected edit modal closed after saving")
			}
			repoA := app.repoByID("repo-a")
			if repoA == nil || repoA.Name != "Alpha Renamed" || repoA.Path != dirA {
				t.Fatalf("expected renamed repo-a keeping dirA, got %+v", repoA)
			}

			// 4. Changing folder to another existing project's folder is rejected cleanly;
			//    changing to a new folder updates path + base branch and persists.
			if err := tester.Click(app.tf("sidebar.repoOptions", map[string]any{"name": "Alpha Renamed"})); err != nil {
				t.Fatalf("reopen repo options menu: %v", err)
			}
			if err := tester.Click(app.t("sidebar.repoEdit")); err != nil {
				t.Fatalf("reopen edit modal: %v", err)
			}
			pickedDir := dirB
			app.pickFolderFunc = func() (string, error) { return pickedDir, nil }
			if err := tester.Click(app.t("createProject.changeFolder")); err != nil {
				t.Fatalf("pick duplicate folder: %v", err)
			}
			if err := tester.Click(app.t("editProject.confirm")); err != nil {
				t.Fatalf("submit duplicate folder: %v", err)
			}
			if !app.CreateProject.Open || app.CreateProject.ErrorMsg != app.t("editProject.duplicateFolder") {
				t.Fatalf("expected duplicate folder error keeping modal open, got open=%v err=%q", app.CreateProject.Open, app.CreateProject.ErrorMsg)
			}

			pickedDir = dirC
			if err := tester.Click(app.t("createProject.changeFolder")); err != nil {
				t.Fatalf("pick gamma folder: %v", err)
			}
			if err := tester.Click(app.t("editProject.confirm")); err != nil {
				t.Fatalf("save edited folder: %v", err)
			}
			repoA = app.repoByID("repo-a")
			if repoA == nil || repoA.Path != dirC || repoA.BaseBranch != "release" || repoA.Name != "Alpha Renamed" {
				t.Fatalf("expected updated folder/branch on repo-a, got %+v", repoA)
			}

			// 5. Refresh item closes menu cleanly without removing repo.
			if err := tester.Click(app.tf("sidebar.repoOptions", map[string]any{"name": "Alpha Renamed"})); err != nil {
				t.Fatalf("open menu for refresh: %v", err)
			}
			if err := tester.Click(app.t("sidebar.repoRefresh")); err != nil {
				t.Fatalf("click refresh in menu: %v", err)
			}
			if app.repoMenu.id != "" {
				t.Fatalf("expected menu closed after refresh")
			}

			// 6. Remove project requires two-step confirmation inside the menu.
			if err := tester.Click(app.tf("sidebar.repoOptions", map[string]any{"name": "Alpha Renamed"})); err != nil {
				t.Fatalf("open menu for remove: %v", err)
			}
			if err := tester.Click(app.t("sidebar.repoRemove")); err != nil {
				t.Fatalf("first click remove: %v", err)
			}
			if app.repoByID("repo-a") == nil || app.repoMenu.id != "repo-a" {
				t.Fatalf("expected first remove click to arm confirmation without deleting")
			}
			if !tester.HasText(app.t("sidebar.repoRemoveConfirm")) {
				t.Fatalf("expected armed confirmation label %q among %q", app.t("sidebar.repoRemoveConfirm"), tester.Texts())
			}
			if err := tester.Click(app.t("sidebar.repoRemoveConfirm")); err != nil {
				t.Fatalf("confirm remove click: %v", err)
			}
			if app.repoMenu.id != "" || app.repoByID("repo-a") != nil {
				t.Fatalf("expected repo-a removed and menu closed after confirm")
			}
			saved, err := storage.Load(prefsPath)
			if err != nil {
				t.Fatalf("reload prefs: %v", err)
			}
			if len(saved.Repos) != 1 || saved.Repos[0].ID != "repo-b" {
				t.Fatalf("expected only repo-b persisted after removal, got %+v", saved.Repos)
			}
		})
	}
}

func TestSettingsSheetFlushFullHeightWithLeftRoundedCorners(t *testing.T) {
	pxDist := func(a, b color.RGBA) int {
		abs := func(v int) int {
			if v < 0 {
				return -v
			}
			return v
		}
		return abs(int(a.R)-int(b.R)) + abs(int(a.G)-int(b.G)) + abs(int(a.B)-int(b.B))
	}
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{name: "light", dark: false},
		{name: "dark", dark: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, "zh-Hans")
			app.FloatingCanvas = false
			app.OpenSettings()
			app.Sync()
			tester.Frame()

			pal := components.NewPalette(tc.dark)
			bgRGBA := color.RGBA{R: pal.Background.R, G: pal.Background.G, B: pal.Background.B, A: 255}

			img := tester.Image()
			b := img.Bounds()
			// Locate the vertical seam where the right settings sheet begins (content
			// zoom scales the 232 DIP rail to ~250px at default 14px UI font size).
			tol := 2
			if !tc.dark {
				tol = 6
			}
			seamX := -1
			for x := 210; x < 320; x++ {
				if pxDist(img.RGBAAt(x, b.Dy()/2), bgRGBA) <= tol {
					seamX = x
					break
				}
			}
			if seamX < 220 || seamX > 280 {
				t.Fatalf("%s: unexpected settings sheet left edge seamX=%d (bounds=%v)", tc.name, seamX, b)
			}
			shellRGBA := img.RGBAAt(seamX-12, 10)
			// Top-left & bottom-left 12px corner cutouts reveal the sidebar shellBg.
			for _, y := range []int{1, b.Dy() - 2} {
				if got := img.RGBAAt(seamX+1, y); pxDist(got, shellRGBA) > tol {
					t.Fatalf("%s: expected 12px left corner cutout at (%d, %d), got %v (want shell=%v)", tc.name, seamX+1, y, got, shellRGBA)
				}
			}
			// Top, bottom, and right outer edges sit flush against the window with zero gutter.
			for _, pt := range [][2]int{
				{seamX + 24, 1},
				{seamX + 24, b.Dy() - 2},
				{b.Dx() - 2, 1},
				{b.Dx() - 2, b.Dy() / 2},
				{b.Dx() - 2, b.Dy() - 2},
			} {
				if got := img.RGBAAt(pt[0], pt[1]); pxDist(got, bgRGBA) > tol {
					t.Fatalf("%s: expected flush settings sheet background at (%d, %d), got %v (want bg=%v)", tc.name, pt[0], pt[1], got, bgRGBA)
				}
			}
		})
	}
}

func TestSidebarTimeGroupingAndDateHeaders(t *testing.T) {
	loc := time.Local
	fixedNow := time.Date(2026, 12, 14, 14, 40, 0, 0, loc)

	for _, tc := range []struct {
		name           string
		locale         string
		themeMode      int
		wantToday      string
		wantTodayDate  string
		wantYest       string
		wantYestDate   string
		wantLast7      string
		wantLast7Date  string
		wantLast30     string
		wantLast30Date string
		wantOctMonth   string
		wantEarlier    string
		wantNoActivity string
		wantLast7Row   string
		wantSingleRow  string
	}{
		{
			name:           "light-zh",
			locale:         "zh-Hans",
			themeMode:      1,
			wantToday:      "今天",
			wantTodayDate:  "12月14日",
			wantYest:       "昨天",
			wantYestDate:   "12月13日",
			wantLast7:      "近 7 天",
			wantLast7Date:  "12/09–12/11",
			wantLast30:     "近 30 天",
			wantLast30Date: "11月25日",
			wantOctMonth:   "2026年10月",
			wantEarlier:    "更早",
			wantNoActivity: "暂无活动",
			wantLast7Row:   "12/11",
			wantSingleRow:  "12/11 16:05",
		},
		{
			name:           "dark-en",
			locale:         "en",
			themeMode:      2,
			wantToday:      "Today",
			wantTodayDate:  "Dec 14",
			wantYest:       "Yesterday",
			wantYestDate:   "Dec 13",
			wantLast7:      "Previous 7 Days",
			wantLast7Date:  "Dec 9–11",
			wantLast30:     "Previous 30 Days",
			wantLast30Date: "Nov 25",
			wantOctMonth:   "Oct 2026",
			wantEarlier:    "Earlier",
			wantNoActivity: "No activity",
			wantLast7Row:   "Dec 11",
			wantSingleRow:  "Dec 11 · 16:05",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "preferences.json")
			repoCode := t.TempDir()
			repoMail := t.TempDir()
			repoGPT := t.TempDir()
			repoIdle := t.TempDir()

			prefs := config.DefaultPreferences()
			prefs.Onboarded = true
			prefs.Locale = tc.locale
			prefs.ThemeMode = tc.themeMode
			prefs.Sidebar.ProjectDisplay = ProjectDisplayFlat
			prefs.Repos = []config.SavedRepo{
				{ID: "repo-code", Name: "mycode", Path: repoCode},
				{ID: "repo-mail", Name: "mymail", Path: repoMail},
				{ID: "repo-gpt", Name: "GPT", Path: repoGPT},
				{ID: "repo-idle", Name: "idle-repo", Path: repoIdle},
			}
			prefs.Threads = []config.SavedThread{
				{ID: "th-today-1", RepoID: "repo-code", Title: "Today newest", Workspace: "main", Branch: "main", WorktreePath: repoCode, LastActiveUnix: time.Date(2026, 12, 14, 14, 32, 0, 0, loc).Unix()},
				{ID: "th-today-2", RepoID: "repo-mail", Title: "Today morning", Workspace: "main", Branch: "main", WorktreePath: repoMail, LastActiveUnix: time.Date(2026, 12, 14, 10, 15, 0, 0, loc).Unix()},
				{ID: "th-yest", RepoID: "repo-gpt", Title: "Yesterday analysis", Workspace: "main", Branch: "main", WorktreePath: repoGPT, LastActiveUnix: time.Date(2026, 12, 13, 18, 45, 0, 0, loc).Unix()},
				{ID: "th-7d-a", RepoID: "repo-code", Title: "Three days ago", Workspace: "main", Branch: "main", WorktreePath: repoCode, LastActiveUnix: time.Date(2026, 12, 11, 16, 5, 0, 0, loc).Unix()},
				{ID: "th-7d-b", RepoID: "repo-mail", Title: "Five days ago", Workspace: "main", Branch: "main", WorktreePath: repoMail, LastActiveUnix: time.Date(2026, 12, 9, 9, 20, 0, 0, loc).Unix()},
				{ID: "th-30d", RepoID: "repo-gpt", Title: "November review", Workspace: "main", Branch: "main", WorktreePath: repoGPT, LastActiveUnix: time.Date(2026, 11, 25, 11, 0, 0, 0, loc).Unix()},
				{ID: "th-oct", RepoID: "repo-code", Title: "October migration", Workspace: "main", Branch: "main", WorktreePath: repoCode, LastActiveUnix: time.Date(2026, 10, 3, 8, 30, 0, 0, loc).Unix()},
				{ID: "th-legacy", RepoID: "repo-mail", Title: "Legacy no-time", Workspace: "main", Branch: "main", WorktreePath: repoMail, LastActiveUnix: 0},
			}

			app := NewApp()
			app.DisableLiveTerminal()
			app.nowFunc = func() time.Time { return fixedNow }
			app.ApplyPreferences(path, prefs)
			defer app.Close()
			tester := ui.NewTester(app.View, 1200, 960)

			// 1. Verify all date group headers, concrete date hints, and per-row timestamps.
			for _, want := range []string{
				tc.wantToday, tc.wantTodayDate,
				tc.wantYest, tc.wantYestDate,
				tc.wantLast7, tc.wantLast7Date,
				tc.wantLast30, tc.wantLast30Date,
				tc.wantOctMonth,
				tc.wantEarlier,
				"14:32", "18:45", tc.wantLast7Row,
			} {
				if !tester.HasText(want) {
					t.Fatalf("expected flat time-grouped text %q in %v", want, tester.Texts())
				}
			}

			// Verify strict top-to-bottom ordering of headers and items.
			ordered := []string{
				tc.wantToday, "Today newest", "Today morning",
				tc.wantYest, "Yesterday analysis",
				tc.wantLast7, "Three days ago", "Five days ago",
				tc.wantLast30, "November review",
				tc.wantOctMonth, "October migration",
				tc.wantEarlier, "Legacy no-time",
			}
			prevY := float32(-1)
			for _, lbl := range ordered {
				r, ok := tester.Find(lbl)
				if !ok {
					t.Fatalf("missing ordered element %q", lbl)
				}
				if r.Y <= prevY {
					t.Fatalf("expected %q (Y=%.1f) below previous element (Y=%.1f)", lbl, r.Y, prevY)
				}
				prevY = r.Y
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "sidebar-time-groups-flat-"+tc.name+".png"), tester.Image())
			}

			// 2. Clicking an older session to view it must NOT jump it into Today.
			if err := tester.Click("Yesterday analysis"); err != nil {
				t.Fatalf("click Yesterday analysis: %v", err)
			}
			yestHdr, _ := tester.Find(tc.wantYest)
			yestItem, _ := tester.Find("Yesterday analysis")
			last7Hdr, _ := tester.Find(tc.wantLast7)
			if !(yestHdr.Y < yestItem.Y && yestItem.Y < last7Hdr.Y) {
				t.Fatalf("expected Yesterday analysis to remain under Yesterday after click, got yestHdr=%.1f item=%.1f last7Hdr=%.1f", yestHdr.Y, yestItem.Y, last7Hdr.Y)
			}

			// 3. Collapsing and expanding a time group header toggles its sidebar items.
			if err := tester.Click(tc.wantLast7); err != nil {
				t.Fatalf("collapse Previous 7 Days group: %v", err)
			}
			if _, ok := tester.Find("Three days ago"); ok {
				t.Fatalf("expected Three days ago hidden when Previous 7 Days group is collapsed")
			}
			if _, ok := tester.Find("Five days ago"); ok {
				t.Fatalf("expected Five days ago hidden when Previous 7 Days group is collapsed")
			}
			if err := tester.Click(tc.wantLast7); err != nil {
				t.Fatalf("expand Previous 7 Days group: %v", err)
			}
			if _, ok := tester.Find("Three days ago"); !ok {
				t.Fatalf("expected Three days ago visible again after expanding Previous 7 Days group")
			}

			// 4. Single-project filter in time-grouped mode shows full date+clock on older rows.
			app.ProjectFilterID = "repo-code"
			app.markSidebar()
			tester.Frame()
			if !tester.HasText(tc.wantSingleRow) {
				t.Fatalf("expected single-repo older row timestamp %q in %v", tc.wantSingleRow, tester.Texts())
			}

			// 5. Switch to Grouped by project + Recent activity sort -> repos grouped by latest activity date.
			app.ProjectFilterID = ""
			app.ProjectDisplay = ProjectDisplayGrouped
			app.ProjectSort = ProjectSortRecent
			app.markSidebar()
			tester.Frame()

			for _, want := range []string{tc.wantToday, tc.wantTodayDate, tc.wantYest, tc.wantYestDate, tc.wantNoActivity} {
				if !tester.HasText(want) {
					t.Fatalf("expected grouped+recent text %q in %v", want, tester.Texts())
				}
			}
			rTodayHdr, okT := tester.Find(tc.wantToday)
			rCode, okC := tester.Find("mycode")
			rYestHdr, okY := tester.Find(tc.wantYest)
			rGPT, okG := tester.Find("GPT")
			rIdleHdr, okIH := tester.Find(tc.wantNoActivity)
			rIdle, okI := tester.Find("idle-repo")
			if !okT || !okC || !okY || !okG || !okIH || !okI {
				t.Fatalf("missing grouped+recent rows: ok=(%v,%v,%v,%v,%v,%v)", okT, okC, okY, okG, okIH, okI)
			}
			if !(rTodayHdr.Y < rCode.Y && rCode.Y < rYestHdr.Y && rYestHdr.Y < rGPT.Y && rGPT.Y < rIdleHdr.Y && rIdleHdr.Y < rIdle.Y) {
				t.Fatalf("unexpected grouped+recent vertical order: today=%.1f code=%.1f yest=%.1f gpt=%.1f idleHdr=%.1f idle=%.1f",
					rTodayHdr.Y, rCode.Y, rYestHdr.Y, rGPT.Y, rIdleHdr.Y, rIdle.Y)
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "sidebar-time-groups-grouped-"+tc.name+".png"), tester.Image())
			}
		})
	}
}

func TestSidebarSessionMenuEditTitle(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	app := NewApp()
	app.DisableLiveTerminal()
	defer app.Close()

	repoDir := t.TempDir()
	app.ApplyPreferences(prefsPath, config.Preferences{
		Onboarded: true,
		Repos: []config.SavedRepo{
			{ID: "repo-1", Name: "GPT", Path: repoDir, BaseBranch: "main"},
		},
		Threads: []config.SavedThread{
			{ID: "th-active", RepoID: "repo-1", Title: "AI Identity Inquiry", Branch: "main", WorktreePath: repoDir, Provider: string(ProviderAntigravity), Workspace: "main"},
			{ID: "th-closed", RepoID: "repo-1", Title: "Background Task", Branch: "main", WorktreePath: repoDir, Provider: string(ProviderAntigravity), Workspace: "main"},
		},
	})
	app.openThreadInPane(app.focusedPane(), "th-active")

	tester := ui.NewTester(app.View, 1320, 840)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	// Right-click a sidebar session that is NOT open in any tab.
	if err := tester.RightClick("Background Task"); err != nil {
		t.Fatalf("right-click closed sidebar thread: %v", err)
	}
	if !tester.HasText(app.t("sidebar.sessionEdit")) || !tester.HasText(app.t("menu.markUnread")) || !tester.HasText(app.t("menu.fork")) {
		t.Fatalf("expected edit/unread/fork items in session menu, got %v", tester.Texts())
	}
	if err := tester.Click(app.t("sidebar.sessionEdit")); err != nil {
		t.Fatalf("click edit in session menu: %v", err)
	}
	if !app.RenameTab.Open || app.RenameTab.ThreadID != "th-closed" || app.RenameTab.Draft != "Background Task" {
		t.Fatalf("unexpected RenameTab state after sidebar menu edit: %+v", app.RenameTab)
	}

	app.sig.renameDraft.Set("重构计划与测试")
	tester.Frame()
	if err := tester.Click(app.t("rename.save")); err != nil {
		t.Fatalf("click save rename modal: %v", err)
	}
	closedTh := app.threadByID("th-closed")
	if closedTh == nil || closedTh.CustomTitle != "重构计划与测试" {
		t.Fatalf("expected CustomTitle updated on closed thread, got %+v", closedTh)
	}
	if !tester.HasText("重构计划与测试") {
		t.Fatalf("expected sidebar to display updated thread title immediately")
	}

	// Verify persistence across reload.
	app.Close()
	loaded, err := storage.Load(prefsPath)
	if err != nil {
		t.Fatalf("reload prefs: %v", err)
	}
	var persisted string
	for _, st := range loaded.Threads {
		if st.ID == "th-closed" {
			persisted = st.CustomTitle
		}
	}
	if persisted != "重构计划与测试" {
		t.Fatalf("persisted CustomTitle = %q, want %q", persisted, "重构计划与测试")
	}
}

func TestTopBarTitleClickInlineEdit(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	app := NewApp()
	app.DisableLiveTerminal()
	defer app.Close()

	repoDir := t.TempDir()
	app.ApplyPreferences(prefsPath, config.Preferences{
		Onboarded: true,
		Repos: []config.SavedRepo{
			{ID: "repo-1", Name: "GPT", Path: repoDir, BaseBranch: "main"},
		},
		Threads: []config.SavedThread{
			{ID: "th-1", RepoID: "repo-1", Title: "AI Identity Inquiry", Branch: "main", WorktreePath: repoDir, Provider: string(ProviderAntigravity), Workspace: "main"},
			{ID: "th-2", RepoID: "repo-1", Title: "Second Chat", Branch: "main", WorktreePath: repoDir, Provider: string(ProviderAntigravity), Workspace: "main"},
		},
	})
	app.openThreadInPane(app.focusedPane(), "th-1")

	tester := ui.NewTester(app.View, 1320, 840)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	// 1. Single-click top-bar session title enters inline edit mode.
	if err := tester.Click("Tab AI Identity Inquiry"); err != nil {
		t.Fatalf("click top-bar title: %v", err)
	}
	if !app.InlineTitleEdit.Active || app.InlineTitleEdit.ThreadID != "th-1" || app.InlineTitleEdit.Draft != "AI Identity Inquiry" {
		t.Fatalf("expected inline title edit active, got %+v", app.InlineTitleEdit)
	}
	if _, ok := tester.Find(app.t("sidebar.sessionEdit")); !ok {
		t.Fatalf("expected top-bar inline input mounted")
	}

	// 2. Edit text and press Enter to commit -> updates both top bar and sidebar.
	app.sig.inlineTitleDraft.Set("架构评估与重构")
	tester.Frame()
	tester.Key(0, ui.KeyEnter)
	if app.InlineTitleEdit.Active {
		t.Fatalf("expected inline edit closed after Enter")
	}
	th := app.threadByID("th-1")
	if th == nil || th.CustomTitle != "架构评估与重构" {
		t.Fatalf("expected CustomTitle saved after Enter, got %+v", th)
	}
	if _, ok := tester.Find("Tab 架构评估与重构"); !ok {
		t.Fatalf("expected top-bar title updated to %q", "Tab 架构评估与重构")
	}
	// Auto-generated session title event must not overwrite user-edited CustomTitle.
	app.applyAgentEvent(th, &Message{}, agent.Event{Kind: agent.EventSessionInfo, SessionTitle: "Overridden By Agent"}, nil, false)
	if th.displayTitle() != "架构评估与重构" {
		t.Fatalf("expected CustomTitle preserved over auto-title, got %q", th.displayTitle())
	}

	// 3. Escape cancels inline edit without altering title.
	if err := tester.Click("Tab 架构评估与重构"); err != nil {
		t.Fatalf("re-enter inline edit: %v", err)
	}
	app.sig.inlineTitleDraft.Set("临时取消稿")
	tester.Frame()
	tester.Key(0, ui.KeyEscape)
	if app.InlineTitleEdit.Active {
		t.Fatalf("expected inline edit cancelled after Escape")
	}
	if th.CustomTitle != "架构评估与重构" {
		t.Fatalf("expected title unchanged after Escape, got %q", th.CustomTitle)
	}

	// 4. Submitting whitespace preserves existing title instead of clearing it.
	if err := tester.Click("Tab 架构评估与重构"); err != nil {
		t.Fatalf("re-enter inline edit for blank guard: %v", err)
	}
	app.sig.inlineTitleDraft.Set("   ")
	tester.Frame()
	tester.Key(0, ui.KeyEnter)
	if app.InlineTitleEdit.Active || th.CustomTitle != "架构评估与重构" {
		t.Fatalf("expected blank inline submit to preserve title, active=%v title=%q", app.InlineTitleEdit.Active, th.CustomTitle)
	}

	// 5. Switching to another thread while inline editing auto-commits cleanly.
	if err := tester.Click("Tab 架构评估与重构"); err != nil {
		t.Fatalf("re-enter inline edit before thread switch: %v", err)
	}
	app.sig.inlineTitleDraft.Set("切走自动保存标题")
	tester.Frame()
	app.openThreadInPane(app.focusedPane(), "th-2")
	tester.Frame()
	if app.InlineTitleEdit.Active {
		t.Fatalf("expected inline edit closed when switching threads")
	}
	if th.CustomTitle != "切走自动保存标题" {
		t.Fatalf("expected pending inline title committed on switch, got %q", th.CustomTitle)
	}
	if th2 := app.threadByID("th-2"); th2 == nil || th2.CustomTitle != "" {
		t.Fatalf("expected th-2 untouched, got %+v", th2)
	}
}

func TestSidebarUsesSlimScrollbar(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	defer app.Close()

	repoDir := t.TempDir()
	threads := make([]config.SavedThread, 0, 36)
	for i := range 36 {
		threads = append(threads, config.SavedThread{
			ID:           fmt.Sprintf("sb-th-%02d", i),
			RepoID:       "repo-sb",
			Title:        fmt.Sprintf("Sidebar Session %02d", i),
			Branch:       "main",
			WorktreePath: repoDir,
			Provider:     string(ProviderAntigravity),
			Workspace:    "main",
		})
	}
	app.ApplyPreferences(filepath.Join(t.TempDir(), "preferences.json"), config.Preferences{
		Onboarded: true,
		Repos: []config.SavedRepo{
			{ID: "repo-sb", Name: "mycode", Path: repoDir, BaseBranch: "main"},
		},
		Threads: threads,
	})
	tester.Resize(1280, 620)
	tester.Frame()
	tester.Frame()

	st := app.ensureSidebarScroll()
	if st.MaxY() <= 0 {
		t.Fatalf("expected overflowing sidebar list (MaxY=%v)", st.MaxY())
	}
	_, thumbH, _, ok := components.SlimThumbGeometry(420, st.MaxY(), st.Y())
	if !ok || thumbH > 48 {
		t.Fatalf("expected compact slim thumb height <= 48 DIP, got ok=%v h=%v", ok, thumbH)
	}

	// Clicking along the sidebar's right-edge slim scrollbar track scrolls the list downward.
	app.Sync()
	tester.Frame()
	rowR, ok := tester.Find("Sidebar Session 00")
	if !ok {
		t.Fatalf("expected Sidebar Session 00 visible")
	}
	clickX := rowR.X + rowR.W + 4
	clickY := float32(420)
	tester.Press(ui.Point{X: clickX, Y: clickY}, 0)
	tester.Release(ui.Point{X: clickX, Y: clickY})
	tester.Frame()
	if st.Y() <= 0 {
		t.Fatalf("expected clicking sidebar slim scrollbar track at (%.1f, %.1f) to scroll downward, got Y=%v (MaxY=%v)", clickX, clickY, st.Y(), st.MaxY())
	}
}
