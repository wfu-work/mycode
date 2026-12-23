package mycodeui

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/core"
	"mycode/internal/git"
	"mycode/internal/pluginhost"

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

func TestQuotaPopoverSurvivesLiveSessionRefresh(t *testing.T) {
	for _, tc := range []struct {
		locale string
		dark   bool
	}{{"zh-Hans", true}, {"en", false}} {
		t.Run(tc.locale, func(t *testing.T) {
			app, v := newHeadlessApp(tc.dark, tc.locale)
			defer app.Close()
			app.CLIStatus = agentQuotaTestCLIs()
			app.quota.tracked = map[Provider]bool{ProviderCodex: true, ProviderAntigravity: true}
			reset := time.Date(2026, 12, 27, 8, 32, 0, 0, time.UTC)
			app.quota.entries = map[Provider]*quotaEntry{
				ProviderCodex: {checkedAt: reset.Add(-3 * time.Hour), reading: agent.Quota{
					Plan: "prolite",
					Windows: []agent.QuotaWindow{
						{Minutes: 10080, UsedPercent: 100, ResetsAt: reset},
					},
				}},
				ProviderAntigravity: {checkedAt: reset.Add(-2 * time.Hour), reading: agent.Quota{
					Windows: []agent.QuotaWindow{
						{Name: "Gemini Models", Minutes: 10080, UsedPercent: 50, ResetsAt: reset},
						{Name: "Gemini Models", Minutes: 300, UsedPercent: 12, ResetsAt: reset},
					},
				}},
			}
			app.Sync()
			v.Frame()

			if err := v.Click(app.t("quota.shortcut")); err != nil {
				t.Fatalf("open quota popover: %v", err)
			}
			v.Advance(time.Second)
			if !v.HasExactText(app.t("quota.title")) {
				t.Fatalf("expected quota popover open")
			}
			if v.Animating() {
				t.Fatalf("expected opening quota popover animation to settle before refresh assertions")
			}

			// Live thread updates (which call markTabs/markChat/markSidebar), Sync(),
			// and unrelated settingsRev bumps must NOT remount quota-popover, its cards,
			// or replay its enter transition.
			beforeRemakes := len(v.Remakes())
			titleRect, ok := v.Find(app.t("quota.title"))
			if !ok {
				t.Fatalf("missing quota title rect")
			}
			codexRect, ok := v.Find("Codex")
			if !ok {
				t.Fatalf("missing Codex card rect")
			}
			beforeImg := v.Image()
			for i := 0; i < 3; i++ {
				app.handleEngineBusEvent(core.Event{Kind: "thread.updated"})
				app.markTabs()
				app.markChat()
				app.markSettings()
				app.Sync()
				v.Frame()
				v.Advance(16 * time.Millisecond)
			}
			if n := countRectPixelDiffs(beforeImg, v.Image(), int(titleRect.X), int(titleRect.Y), int(codexRect.X+codexRect.W), int(codexRect.Y+codexRect.H)); n != 0 {
				t.Fatalf("quota popover flashed during session refresh (%d changed pixels)", n)
			}
			checkStableMenuRow(t, v, app.t("quota.title"), func() {
				app.handleEngineBusEvent(core.Event{Kind: "thread.updated"})
			})
			checkStableMenuRow(t, v, "Codex", func() {
				app.markTabs()
				app.markChat()
				app.markSettings()
				app.Sync()
			})
			for _, r := range v.Remakes()[beforeRemakes:] {
				if strings.Contains(r.At, "quota_view.go") || strings.Contains(r.At, "chat.go:4") || strings.Contains(r.At, "plugin_host_ui.go") {
					t.Fatalf("unexpected topbar/quota remake during live refresh: %+v", r)
				}
			}

			// A real quota value update still updates the open popover in place.
			app.quota.entries[ProviderAntigravity].reading.Windows[0].UsedPercent = 65
			app.markSettings()
			v.Frame()
			if !v.HasText("65%") {
				t.Fatalf("expected updated quota percentage 65%% inside open popover")
			}
		})
	}
}

func TestTopBarPluginPopoversAndCapsulesSurviveLiveSessionRefresh(t *testing.T) {
	ctx := context.Background()
	app, v := newHeadlessApp(true, "zh-Hans")
	defer app.Close()
	app.ShowDiff = false
	app.RightPanel.Visible = false

	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir:           t.TempDir(),
		Role:              plugin.RoleDesktop,
		WorkspaceProvider: app.WorkspaceSnapshot,
		SessionProvider:   app.SessionSnapshot,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()

	liveTasksLabel := "2 运行 · 2 子"
	stepLabel := "234.3 t/s"
	registerCap := func(id string, prio int, labelFn func() string, popTitle, popBody string) {
		t.Helper()
		mf := plugin.Manifest{
			ID:          id,
			Name:        sdui.LocalizedText{"en": id, "zh-Hans": popTitle},
			Version:     "1.0.0",
			Runtime:     plugin.RuntimeInProcess,
			Permissions: []plugin.Permission{plugin.PermUISlot},
			Slots:       []sdui.SlotDeclaration{{SlotID: sdui.SlotTopBarRightActions, Priority: prio}},
		}
		if err := mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
			ID:                 id,
			Enabled:            true,
			Verified:           true,
			Source:             "official",
			Manifest:           mf,
			GrantedPermissions: mf.Permissions,
		}, &pluginhost.InProcessHandler{
			RenderView: func(_ context.Context, req pluginhost.ViewRequest) (*sdui.UIResponse, error) {
				if req.Kind == "popover" {
					return &sdui.UIResponse{
						Root: &sdui.UINode{
							ID:   id + "-pop-root",
							Kind: sdui.NodeColumn,
							Children: []sdui.UINode{
								{ID: id + "-pop-txt", Kind: sdui.NodeText, Props: map[string]any{"text": popBody}},
							},
						},
					}, nil
				}
				return &sdui.UIResponse{
					Root: &sdui.UINode{
						ID:       id + "-cap",
						Kind:     sdui.NodeButton,
						ActionID: "open_pop",
						Props:    map[string]any{"label": labelFn(), "variant": "capsule"},
					},
				}, nil
			},
			HandleEvent: func(_ context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
				if ev.ActionID == "open_pop" {
					return &sdui.UIResponse{
						OpenPopover: &sdui.PopoverTarget{ViewID: "popover:main", Title: popTitle, Width: 360},
					}, nil
				}
				return &sdui.UIResponse{}, nil
			},
		}); err != nil {
			t.Fatalf("register %s: %v", id, err)
		}
	}

	registerCap("plug-a-live", 10, func() string { return liveTasksLabel }, "运行中任务", "LIVE_TASKS_BODY")
	registerCap("plug-b-step", 20, func() string { return stepLabel }, "每步用量", "STEP_USAGE_BODY")

	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	app.AttachPluginManager(mgr)
	app.Sync()
	v.Frame()

	stepCap, ok := v.Find("234.3 t/s")
	if !ok {
		t.Fatalf("missing step-usage capsule")
	}

	// 1. Hover-preview on plugin B survives live thread.updated AND upstream plugin A updates
	// without flashing, closing, or remounting plugin B's capsule.
	v.MoveTo(stepCap.Center())
	v.Advance(time.Second)
	if !app.pluginUI.popover.Open || app.isPluginPopoverPinned() || !v.HasText("STEP_USAGE_BODY") {
		t.Fatalf("expected hover preview for plug-b-step open")
	}
	popRect, ok := v.Find("STEP_USAGE_BODY")
	if !ok {
		t.Fatalf("missing STEP_USAGE_BODY rect")
	}
	before := v.Image()
	liveTasksLabel = "2 运行 · 4 子"
	app.handleEngineBusEvent(core.Event{Kind: "thread.updated"})
	app.scheduleTopBarPluginRefresh()
	v.Frame()
	v.Advance(16 * time.Millisecond)
	if !app.pluginUI.popover.Open || !v.HasText("STEP_USAGE_BODY") {
		t.Fatalf("hover preview closed or lost content during upstream capsule + thread refresh")
	}
	if n := countRectPixelDiffs(before, v.Image(), int(popRect.X), int(popRect.Y), int(popRect.X+popRect.W), int(popRect.Y+popRect.H)); n != 0 {
		t.Fatalf("plugin popover body flashed during live refresh (%d changed pixels)", n)
	}

	// 2. Pinned plugin popover stays pixel-identical across repeated thread.updated & Sync() calls.
	if err := v.Click("234.3 t/s"); err != nil {
		t.Fatalf("pin plug-b-step: %v", err)
	}
	v.Advance(time.Second)
	checkStableMenuRow(t, v, "STEP_USAGE_BODY", func() {
		app.handleEngineBusEvent(core.Event{Kind: "thread.updated"})
		app.markTabs()
		app.Sync()
	})
}

func TestTopBarOverflowMenuAndTaskOverviewSurviveLiveSessionRefresh(t *testing.T) {
	app, v := newHeadlessApp(true, "zh-Hans")
	defer app.Close()
	app.RightPanel.Visible = false
	app.Sync()
	v.Frame()

	// 1. Top-right "⋮" overflow menu must not flash on thread.updated or unrelated markOverlays().
	if err := v.Click(app.t("topbar.moreActions")); err != nil {
		t.Fatalf("open topbar menu: %v", err)
	}
	v.Advance(time.Second)
	checkStableMenuRow(t, v, app.t("topbar.plugins"), func() {
		app.handleEngineBusEvent(core.Event{Kind: "thread.updated"})
		app.markOverlays()
		app.Sync()
	})
	v.Key(0, ui.KeyEscape)
	v.Advance(time.Second)

	// 2. Top-right Task Overview popover must stay pixel-stable during streaming text output updates.
	if err := v.Click(app.t("overview.title")); err != nil {
		t.Fatalf("open task overview: %v", err)
	}
	v.Advance(time.Second)
	th := app.activeThread()
	checkStableMenuRow(t, v, app.t("overview.review"), func() {
		if th != nil {
			bumpSig(th.outputRev)
		}
		app.handleEngineBusEvent(core.Event{Kind: "thread.updated"})
		app.Sync()
	})
}
