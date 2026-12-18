package mycodeui

import (
	"os"
	"path/filepath"
	"testing"

	"mycode/internal/config"
	"mycode/internal/storage"

	"github.com/egoist/mygo/ui"
)

func TestSidebarReusesSessionTabsAcrossPanes(t *testing.T) {
	for _, tc := range []struct {
		name   string
		dark   bool
		locale string
	}{
		{"light-en", false, "en"},
		{"dark-zh", true, "zh-Hans"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, tc.locale)
			click := func(label string) {
				t.Helper()
				if err := tester.Click(label); err != nil {
					t.Fatalf("click %q: %v", label, err)
				}
			}
			left := app.focusedPane()
			leftTab := left.Tabs[1]
			leftThread := app.threadByID(leftTab.ThreadID)
			rightThread := app.Threads[2]
			click(app.t("topbar.moreActions"))
			click(app.t("topbar.split"))
			click(app.t("topbar.splitRight"))
			right := app.focusedPane()
			rightTab := right.currentTab()
			click(rightThread.Title)
			if right == left || rightTab.ThreadID != rightThread.ID {
				t.Fatal("an unopened session should use the focused pane's blank tab")
			}

			checkFocus := func(pane *ChatPane, tab *ChatTab) {
				t.Helper()
				if app.focusedPane() != pane || app.activeTab() != tab {
					t.Fatalf("got %s/%s, want original tab %s/%s", app.focusedPane().ID, app.activeTab().ID, pane.ID, tab.ID)
				}
				if app.ActiveThreadID != tab.ThreadID || leftTab.ThreadID != leftThread.ID || rightTab.ThreadID != rightThread.ID {
					t.Fatal("the active session should follow focus and both tabs should retain their sessions")
				}
				if len(left.Tabs) != 2 || len(right.Tabs) != 1 || left.currentTab() != leftTab || right.currentTab() != rightTab {
					t.Fatal("navigation should preserve the open tabs in both panes")
				}
			}
			click(leftThread.Title)
			checkFocus(left, leftTab)
			click(app.t("sidebar.navBack"))
			checkFocus(right, rightTab)
			click(app.t("sidebar.navForward"))
			checkFocus(left, leftTab)
			click(rightThread.Title)
			checkFocus(right, rightTab)
		})
	}
}

func TestSelectThreadPrefersFocusedPaneForExistingDuplicates(t *testing.T) {
	app, _ := newHeadlessApp(false, "en")
	threadID := app.activeTab().ThreadID
	app.splitFocusedPane()
	right := app.focusedPane()
	right.currentTab().ThreadID = threadID
	app.selectThread(threadID)
	if app.focusedPane() != right {
		t.Fatal("selecting a session already open in both panes should keep focus")
	}
}

func TestNestedChatPanes(t *testing.T) {
	for _, tc := range []struct {
		name   string
		dark   bool
		locale string
	}{
		{"light-en", false, "en"},
		{"dark-zh", true, "zh-Hans"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, tc.locale)
			original := app.Panes[0]
			original.Tabs[0].CustomTitle = "Alpha"
			original.Tabs[1].CustomTitle = "Beta"
			app.Sync()
			tester.Frame()

			for want := 2; want <= 3; want++ {
				for _, lbl := range []string{app.t("topbar.moreActions"), app.t("topbar.split"), app.t("topbar.splitRight")} {
					if err := tester.Click(lbl); err != nil {
						t.Fatalf("click %q: %v", lbl, err)
					}
					tester.Frame()
				}
				if len(app.Panes) != want {
					t.Fatalf("after clicking split, got %d panes, want %d", len(app.Panes), want)
				}
			}
			third := app.focusedPane()
			third.Tabs[0].CustomTitle = "Gamma"
			app.openBlankTab(third).CustomTitle = "Delta"
			app.Sync()
			tester.Frame()
			app.moveTabToSplit(third, 1, SplitDown)
			tester.Frame()
			if len(app.Panes) != 4 {
				t.Fatalf("after splitting down, got %d panes, want 4", len(app.Panes))
			}
			gamma, okGamma := tester.Find("Tab Gamma")
			delta, okDelta := tester.Find("Tab Delta")
			if !okGamma || !okDelta || gamma.X < app.chatAreaBounds.X+app.chatAreaBounds.W/2 ||
				delta.X < app.chatAreaBounds.X+app.chatAreaBounds.W/2 || gamma.Y >= delta.Y {
				t.Fatalf("expected both nested tabs to render in one column, got %v (%v), %v (%v)", gamma, okGamma, delta, okDelta)
			}
			if err := tester.Click("Tab Gamma"); err != nil {
				t.Fatalf("remaining tab must be reachable after moving its neighbor: %v", err)
			}
			if err := tester.Click("Tab Delta"); err != nil {
				t.Fatal(err)
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "mycode-nested-panes-"+tc.name+".png"), tester.Image())
			}

			app.closeTab(app.focusedPane(), 0)
			tester.Frame()
			if len(app.Panes) != 3 || app.focusedPane() != third {
				t.Fatalf("closing a nested pane should focus its sibling, got %d panes and focus %q", len(app.Panes), app.focusedPane().ID)
			}
			app.ToggleSplit()
			tester.Frame()
			if len(app.Panes) != 1 || len(app.Panes[0].Tabs) != 4 || app.activeTab().CustomTitle != "Gamma" {
				t.Fatalf("merging splits should retain all four tabs and focus Gamma, got %d panes and active tab %q", len(app.Panes), app.activeTab().CustomTitle)
			}
		})
	}
}

func TestChatPanesRestoreOnClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "preferences.json")
	prefs := config.DefaultPreferences()
	prefs.Onboarded = true
	prefs.Threads = []config.SavedThread{
		{ID: "th-201", Title: "First session", Workspace: "quick", Provider: "claude"},
		{ID: "th-202", Title: "Second session", Workspace: "quick", Provider: "claude"},
	}

	app := NewApp()
	app.DisableLiveTerminal()
	app.ApplyPreferences(path, prefs)
	tester := ui.NewTester(app.View, 1320, 840)
	tester.SetLocale("en")
	app.openThreadInPane(app.focusedPane(), "th-202")
	app.moveTabToSplit(app.focusedPane(), 1, SplitRight)
	right := app.focusedPane()
	tab := app.openBlankTab(right)
	tab.CustomTitle = "Blank session"
	app.moveTabToSplit(right, 1, SplitDown)
	app.focusPane(right)
	tester.Frame()

	area := app.chatAreaBounds
	x, y := area.X+area.W/2, area.Y+area.H/3
	dragPointer(tester, x, y, x+100, y)
	want, _ := tester.Find("Tab Second session")
	app.Close()

	loaded, err := storage.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	reopened := NewApp()
	reopened.DisableLiveTerminal()
	reopened.ApplyPreferences(path, loaded)
	reopened.clearDemoData()
	if len(reopened.Panes) != 3 {
		t.Fatalf("after restart, got %d panes, want 3", len(reopened.Panes))
	}
	if reopened.Panes[0].currentTab().ThreadID != "th-201" ||
		reopened.Panes[2].currentTab().CustomTitle != "Blank session" ||
		reopened.activeTab().ThreadID != "th-202" {
		t.Fatalf("restart should restore tab placement and focus, got active thread %q", reopened.activeTab().ThreadID)
	}
	reopenedTester := ui.NewTester(reopened.View, 1320, 840)
	reopenedTester.SetLocale("en")
	got, ok := reopenedTester.Find("Tab Second session")
	blank, blankOK := reopenedTester.Find("Tab Blank session")
	if want.X < x+75 || !ok || got != want || !blankOK || got.X != blank.X || got.Y >= blank.Y {
		t.Fatalf("restart should restore both divider positions, got %v and %v, want right tab at %v", got, blank, want)
	}
}

func TestDropTabOnCurrentSplitEdgeKeepsDivider(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	app.moveTabToSplit(app.Panes[0], 1, SplitRight)
	tester.Frame()
	app.chatLayout.ratio.Set(62)
	tester.Frame()

	left, right := app.Panes[0], app.Panes[1]
	app.dropTabOnPane(right.ID, right.currentTab().ID, left, dropZoneSplitRight)
	if got := app.chatLayout.ratio.Peek(); got != 62 {
		t.Fatalf("dropping a tab on its current split edge changed divider to %g", got)
	}
}
