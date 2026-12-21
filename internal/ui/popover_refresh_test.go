package mycodeui

import (
	"fmt"
	"testing"
	"time"

	"mycode/internal/core"
	"mycode/internal/git"

	"github.com/egoist/mygo/ui"
)

// Check the first animated frame. Waiting for the panel to settle would miss
// both a replayed enter transition and a transient loss of the hover fill.
func checkStableMenuRow(t *testing.T, v *ui.Tester, label string, refresh func()) {
	t.Helper()
	r, ok := v.Find(label)
	if !ok {
		t.Fatalf("missing menu row %q", label)
	}
	v.MoveTo(r.Center())
	v.Advance(300 * time.Millisecond)
	r, ok = v.Find(label)
	if !ok {
		t.Fatalf("menu row %q disappeared on hover", label)
	}
	before := v.Image()
	refresh()
	v.Frame()
	v.Advance(16 * time.Millisecond)
	if now, ok := v.Find(label); !ok || now != r {
		t.Fatalf("%q moved during refresh: %v -> %v", label, r, now)
	}
	if n := countRectPixelDiffs(before, v.Image(), int(r.X)+2, int(r.Y)+2, int(r.X+r.W)-10, int(r.Y+r.H)-2); n != 0 {
		t.Fatalf("%q flashed during refresh (%d changed pixels)", label, n)
	}
}

func TestProjectFilterSurvivesBackgroundRefresh(t *testing.T) {
	for _, tc := range []struct {
		locale string
		theme  int
	}{{"zh-Hans", 1}, {"en", 2}} {
		t.Run(tc.locale, func(t *testing.T) {
			a := NewApp()
			a.DisableLiveTerminal()
			defer a.Close()
			a.ThemeMode, a.LocaleOverride = tc.theme, tc.locale
			a.ProjectSort = ProjectSortRecent
			a.Repos = nil
			a.Threads = nil
			for i := range 12 {
				id := fmt.Sprintf("project-%02d", i)
				a.Repos = append(a.Repos, Repo{ID: id, Name: id, IsDemo: true})
				a.Threads = append(a.Threads, &Thread{ID: "th-" + id, Title: "Test", RepoID: id, IsDemo: true, Status: StatusReady})
			}
			a.Panes = []*ChatPane{{ID: "pane", Tabs: []*ChatTab{{ID: "tab", ThreadID: a.Threads[0].ID}}}}
			v := ui.NewTester(a.View, 1280, 872)
			if err := v.Click(a.t("sidebar.sortProjects")); err != nil {
				t.Fatal(err)
			}
			v.Advance(time.Second)
			checkStableMenuRow(t, v, "project-02", func() { a.handleEngineBusEvent(core.Event{Kind: "thread.updated"}) })
			all, ok := v.Find(a.t("sidebar.allProjects"))
			if !ok {
				t.Fatal("missing All projects")
			}
			v.ClickAt(ui.Point{X: all.Center().X, Y: all.Y - 20})
			v.Type("proj")
			v.Frame()
			if a.sig.projectFilterSearch.Peek() != "proj" {
				t.Fatal("search input did not take focus")
			}
			v.Scroll(all.Center(), 0, 500)
			v.Advance(time.Second)
			last, ok := v.Find("project-11")
			if !ok || last.Y < all.Y || last.Y > all.Y+215 {
				t.Fatalf("expected scrolled option, got %v", last)
			}
			checkStableMenuRow(t, v, "project-11", a.Sync)
			// A real project add updates the choices in place too.
			a.Repos = append(a.Repos, Repo{ID: "new", Name: "project-new", IsDemo: true})
			a.markSidebar()
			v.Frame()
			if !v.HasExactText("project-new") {
				t.Fatal("new project missing")
			}
			v.Type("ect")
			v.Frame()
			if got := a.sig.projectFilterSearch.Peek(); got != "project" {
				t.Fatalf("lost search focus or text: %q", got)
			}
			a.Repos[11].Name = "project-renamed"
			a.markSidebar()
			v.Frame()
			clickDuringOutput(t, v, "project-renamed", a.markTabs)
			v.Frame()
			if a.sig.projectSortOpen.Peek() || a.ProjectFilterID != "project-11" {
				t.Fatalf("click lost during refresh: %q", a.ProjectFilterID)
			}
		})
	}
}

func TestCheckoutAndEditorMenusSurviveBackgroundRefresh(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	a.discoverEditorsFunc = func() []git.InstalledEditor {
		return []git.InstalledEditor{{ID: "vscode", Name: "Code"}, {ID: "other", Name: "Other editor"}}
	}
	v := ui.NewTester(a.View, 1200, 800)
	th := a.activeThread()
	repo := a.repoByID(th.RepoID)
	repo.Branches = []string{"main", "test-feature"}
	if err := v.Click(a.t("branch.switch")); err != nil {
		t.Fatal(err)
	}
	v.Advance(time.Second)
	v.Type("test")
	v.Frame()
	checkStableMenuRow(t, v, "test-feature", func() {
		bumpSig(a.branchTargets(th)[0].state.rev)
		a.Sync()
	})
	v.Type("-")
	v.Frame()
	if got := a.activeTab().branchQuery.Peek(); got != "test-" {
		t.Fatalf("branch search lost focus: %q", got)
	}
	v.Key(0, ui.KeyEscape)
	v.Advance(time.Second)
	if err := v.Click(a.t("header.editorSwitchMenu")); err != nil {
		t.Fatal(err)
	}
	v.Advance(time.Second)
	checkStableMenuRow(t, v, "Other editor", a.Sync)
}
