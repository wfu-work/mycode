package mycodeui

import (
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"mycode/internal/agent"
	"mycode/internal/components"
	"mycode/internal/contract/sdui"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type worktreeGroup struct {
	key            string
	repo           Repo
	branch         string
	shortBranch    string
	baseBranch     string
	worktreePath   string
	isMainRepo     bool
	isDemo         bool
	threads        []*Thread
	containsActive bool
}

func normalizeWorktreeKey(repoID, wtPath, branch string) string {
	p := strings.TrimSpace(wtPath)
	if p != "" {
		return repoID + "::" + filepath.Clean(expandHome(p))
	}
	return repoID + "::" + branch
}

func worktreeGroupKey(th *Thread) string {
	if th.isMainRepo() {
		return th.RepoID + "::main::" + filepath.Clean(expandHome(th.WorktreePath))
	}
	return threadWorktreeKey(th)
}

func (a *App) groupThreadsByWorktree(repo Repo, threads []*Thread, activeThreadID string) []*worktreeGroup {
	byKey := map[string]*worktreeGroup{}
	var mainOrder []*worktreeGroup
	var wtOrder []*worktreeGroup
	for _, th := range threads {
		key := worktreeGroupKey(th)
		g, ok := byKey[key]
		if !ok {
			shortBr := th.shortBranch()
			if th.isMainRepo() && repo.NonGit && shortBr == "" {
				shortBr = repo.Name
			}
			g = &worktreeGroup{
				key:          key,
				repo:         repo,
				branch:       th.Branch,
				shortBranch:  shortBr,
				baseBranch:   th.BaseBranch,
				worktreePath: th.WorktreePath,
				isMainRepo:   th.isMainRepo(),
				isDemo:       th.IsDemo,
			}
			byKey[key] = g
			if g.isMainRepo {
				mainOrder = append(mainOrder, g)
			} else {
				wtOrder = append(wtOrder, g)
			}
		}
		g.threads = append(g.threads, th)
		if th.ID == activeThreadID {
			g.containsActive = true
		}
	}
	return append(mainOrder, wtOrder...)
}

func (a *App) setProjectTreeCollapsed(collapsed bool) {
	// Keep the repository names visible after folding their descendants.
	a.ProjectsSectionCollapsed = false
	if collapsed {
		a.RepoCollapsed = make(map[string]bool, len(a.Repos))
		a.WorktreeCardCollapsed = make(map[string]bool)
		for _, repo := range a.Repos {
			a.RepoCollapsed[repo.ID] = true
		}
		for _, th := range a.Threads {
			if th != nil && a.RepoCollapsed[th.RepoID] {
				a.WorktreeCardCollapsed[worktreeGroupKey(th)] = true
			}
		}
	} else {
		clear(a.RepoCollapsed)
		clear(a.WorktreeCardCollapsed)
	}
	a.markSidebar()
}

func (a *App) setRepoSessionsCollapsed(repoID string, collapsed bool) {
	a.RepoCollapsed[repoID] = false
	for _, th := range a.Threads {
		if th != nil && th.RepoID == repoID {
			a.WorktreeCardCollapsed[worktreeGroupKey(th)] = collapsed
		}
	}
	a.markSidebar()
}

func sidebarDisclosureButton(pal components.Palette, key, label string, collapsed bool, onClick func()) {
	sidebarDisclosureButtonSized(pal, key, label, collapsed, 22, 6, 13.5, onClick)
}

func sidebarDisclosureButtonSized(pal components.Palette, key, label string, collapsed bool, boxSize, radius, iconSize float32, onClick func()) {
	icon := icons.chevronsIn
	if collapsed {
		icon = icons.chevronsOut
	}
	btn := ui.ButtonBase().Key(key).Label(label).Tooltip(label).Style(
		s.Width(boxSize),
		s.Height(boxSize),
		s.Radius(radius),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Cursor(s.CursorPointer),
		s.NoShrink(true),
		s.Opacity(0),
		s.GroupHover(s.Opacity(1)),
		s.Hover(s.Opacity(1), s.Background(pal.SurfaceActive)),
		components.PressScale(0.92),
		ui.Animate(&ui.Transition{Animation: components.AnimFast, Colors: true, Opacity: true, Pose: true}),
	).OnClick(onClick)
	btn.Children(func() {
		ui.Icon(icon).Style(s.FontSize(iconSize), s.TextColor(pal.IconMuted))
	})
}

const (
	ProjectSortAdded  = ""
	ProjectSortName   = "name"
	ProjectSortRecent = "recent"

	ProjectDisplayGrouped = ""
	ProjectDisplayFlat    = "flat"
)

func normalizeProjectSort(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case ProjectSortName:
		return ProjectSortName
	case ProjectSortRecent:
		return ProjectSortRecent
	default:
		return ProjectSortAdded
	}
}

func normalizeProjectDisplay(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case ProjectDisplayFlat:
		return ProjectDisplayFlat
	default:
		return ProjectDisplayGrouped
	}
}

func (a *App) effectiveProjectFilterID() string {
	id := strings.TrimSpace(a.ProjectFilterID)
	if id == "" {
		return ""
	}
	for _, r := range a.Repos {
		if r.ID == id {
			return id
		}
	}
	return ""
}

func (a *App) filteredSortedRepos(activeID string) []Repo {
	repos := a.sortedRepos(activeID)
	filterID := a.effectiveProjectFilterID()
	if filterID == "" {
		return repos
	}
	for _, r := range repos {
		if r.ID == filterID {
			return []Repo{r}
		}
	}
	return repos
}

func threadLastActiveUnix(th *Thread) int64 {
	if th == nil {
		return 0
	}
	ts := th.LastActiveAt
	if th.StartedAt.After(ts) {
		ts = th.StartedAt
	}
	if ts.IsZero() {
		return 0
	}
	return ts.Unix()
}

func (a *App) sortedRepos(activeID string) []Repo {
	out := slices.Clone(a.Repos)
	switch normalizeProjectSort(a.ProjectSort) {
	case ProjectSortName:
		slices.SortStableFunc(out, func(x, y Repo) int {
			lx, ly := strings.ToLower(x.Name), strings.ToLower(y.Name)
			if c := strings.Compare(lx, ly); c != 0 {
				return c
			}
			return strings.Compare(x.Name, y.Name)
		})
	case ProjectSortRecent:
		type activity struct {
			ts     time.Time
			active bool
			live   bool
			hasTh  bool
		}
		byRepo := make(map[string]activity, len(out))
		for _, th := range a.Threads {
			if th == nil || th.RepoID == "" {
				continue
			}
			act := byRepo[th.RepoID]
			act.hasTh = true
			ts := th.LastActiveAt
			if th.StartedAt.After(ts) {
				ts = th.StartedAt
			}
			if ts.After(act.ts) {
				act.ts = ts
			}
			if th.ID == activeID {
				act.active = true
			}
			if st := th.watchStatus(); st == StatusRunning || st == StatusWaiting {
				act.live = true
			}
			byRepo[th.RepoID] = act
		}
		slices.SortStableFunc(out, func(x, y Repo) int {
			ax, ay := byRepo[x.ID], byRepo[y.ID]
			if !ax.ts.Equal(ay.ts) {
				if ax.ts.After(ay.ts) {
					return -1
				}
				return 1
			}
			if ax.active != ay.active {
				if ax.active {
					return -1
				}
				return 1
			}
			if ax.live != ay.live {
				if ax.live {
					return -1
				}
				return 1
			}
			if ax.hasTh != ay.hasTh {
				if ax.hasTh {
					return -1
				}
				return 1
			}
			return 0
		})
	}
	return out
}

func (a *App) renderProjectSortPopover(pal components.Palette) {
	open := a.sig.projectSortOpen
	searchSig := a.sig.projectFilterSearch
	if searchSig == nil {
		searchSig = ui.NewSignal("")
		a.sig.projectFilterSearch = searchSig
	}
	curSort := normalizeProjectSort(a.ProjectSort)
	curDisplay := normalizeProjectDisplay(a.ProjectDisplay)
	activeFilterID := a.effectiveProjectFilterID()
	isActive := curSort != ProjectSortAdded || curDisplay != ProjectDisplayGrouped || activeFilterID != ""
	trigger := ui.ButtonBase().Key("sidebar-project-sort").
		Label(a.t("sidebar.sortProjects")).
		Tooltip(a.t("sidebar.filterProjectsTooltip")).
		Style(
			s.Width(24),
			s.Height(24),
			s.Radius(6),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Cursor(s.CursorPointer),
			s.NoShrink(true),
			s.Background(func() s.Color {
				if open.Get() {
					return pal.SurfaceActive
				}
				if isActive {
					return pal.SurfaceHover
				}
				return s.Transparent
			}),
			s.Opacity(func() float32 {
				if open.Get() || isActive {
					return 1
				}
				return 0.82
			}),
			s.GroupHover(s.Opacity(1)),
			s.Hover(s.Opacity(1), s.Background(pal.SurfaceHover)),
			components.PressScale(0.92),
			ui.Animate(&ui.Transition{Animation: components.AnimFast, Colors: true, Opacity: true, Pose: true}),
		).
		OnClick(func() {
			next := !open.Peek()
			if next {
				searchSig.Set("")
			}
			open.Set(next)
		})
	trigger.Children(func() {
		iconCol := pal.IconMuted
		if isActive {
			iconCol = pal.Text
		}
		ui.Icon(icons.listFilter).Style(s.FontSize(15), s.TextColor(func() s.Color {
			if open.Get() {
				return pal.Text
			}
			return iconCol
		}))
	})

	divider := func(key string) {
		ui.Box().Key(key).Style(s.Width(s.Fill), s.Height(1), s.Background(pal.BorderSubtle), s.NoShrink(true))
	}

	sectionHeader := func(key, text string) {
		ui.Text(text).Key(key).Style(
			s.FontSize(11.5),
			s.FontWeight(components.WeightRegular),
			s.TextColor(pal.TextMuted),
			s.Padding(4, 10, 4, 10),
			s.SingleLine(true),
		)
	}

	optionRow := func(key, label string, selected, highlightSelected bool, leading func(), onClick func()) {
		attrs := []s.Attr{
			s.Width(s.Fill),
			s.Height(33),
			s.Padding(0, 10),
			s.Radius(8),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(8),
			s.Cursor(s.CursorPointer),
			components.PressScale(0.985),
			components.HoverTransition,
		}
		if selected && highlightSelected {
			attrs = append(attrs, s.Background(pal.SurfaceActive), s.Hover(s.Background(pal.SurfaceActive)))
		} else {
			attrs = append(attrs, s.Background(s.Transparent), s.Hover(s.Background(pal.SurfaceHover)))
		}
		row := ui.ButtonBase().Key(key).Label(label).Style(attrs...).OnClick(onClick)
		row.Children(func() {
			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(8), s.Align(s.Center)).Children(func() {
				if leading != nil {
					leading()
				}
				weight := components.WeightRegular
				col := pal.TextSecondary
				if selected {
					weight = components.WeightMedium
					col = pal.Text
				}
				ui.Text(label).Style(s.FontSize(13), s.FontWeight(weight), s.TextColor(col), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
			})
			if selected {
				ui.Icon(icons.check).Style(s.FontSize(14.5), s.TextColor(pal.Link), s.NoShrink(true))
			}
		})
	}

	ui.PopoverBase(trigger, open, func(panel ui.Element) {
		panel.Key("project-sort-popover").Style(
			components.MenuSurface(pal),
			components.PopoverDownTransition,
			s.Width(236),
			s.Padding(0),
			s.Gap(0),
		).Children(func() {
			// 1. Borderless live search input for projects.
			ui.Row().Key("project-filter-search-row").Style(
				s.Width(s.Fill),
				s.Padding(9, 12),
				s.Gap(8),
				s.Align(s.Center),
				s.NoShrink(true),
			).Children(func() {
				ui.Icon(icons.search).Style(s.FontSize(15), s.TextColor(pal.IconMuted), s.NoShrink(true))
				in := ui.TextInputBase(searchSig).Placeholder(a.t("sidebar.searchProjects"))
				in.Key("project-filter-search-input").Style(
					s.PlaceholderColor(pal.TextMuted),
					s.FontSize(12.5),
					s.TextColor(pal.Text),
					s.Grow(1),
					s.MinWidth(0),
				)
				ui.Show(func() bool { return strings.TrimSpace(searchSig.Get()) != "" }, func() {
					clr := ui.ButtonBase().Key("project-filter-search-clear").Label(a.t("sidebar.clearSearch")).Style(
						s.Width(18),
						s.Height(18),
						s.Radius(5),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.Cursor(s.CursorPointer),
						s.NoShrink(true),
						s.Hover(s.Background(pal.SurfaceHover)),
					).OnClick(func() {
						searchSig.Set("")
					})
					clr.Children(func() {
						ui.Icon(icons.closeX).Style(s.FontSize(12), s.TextColor(pal.IconMuted))
					})
				})
			})

			divider("project-filter-div-1")

			// 2. Project scope list ("All Projects" + matching repos with avatars).
			ui.Column().Key("project-filter-list-sec").Style(s.Width(s.Fill), s.Padding(6), s.Gap(2)).Children(func() {
				ui.Dynamic(func() {
					_ = a.sig.sidebarRev.Get()
					_ = a.sig.locale.Get()
					q := strings.ToLower(strings.TrimSpace(searchSig.Get()))
					activeID := ""
					if tab := a.activeTab(); tab != nil {
						activeID = tab.ThreadID
					}
					curFilter := a.effectiveProjectFilterID()
					allLbl := a.t("sidebar.allProjects")
					showAll := q == "" || strings.Contains(strings.ToLower(allLbl), q)

					repos := a.sortedRepos(activeID)
					matched := make([]Repo, 0, len(repos))
					for _, r := range repos {
						if q == "" || strings.Contains(strings.ToLower(r.Name), q) || strings.Contains(strings.ToLower(r.Path), q) {
							matched = append(matched, r)
						}
					}

					renderList := func() {
						if showAll {
							optionRow("project-filter-all", allLbl, curFilter == "", true, func() {
								ui.Box().Style(s.Width(18), s.Height(18), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
									ui.Icon(icons.folder).Style(s.FontSize(15), s.TextColor(pal.IconMuted))
								})
							}, func() {
								a.ProjectFilterID = ""
								open.Set(false)
								a.markSidebar()
								a.savePreferences()
							})
						}
						for _, repo := range matched {
							r := repo
							optionRow("project-filter-repo-"+r.ID, r.Name, curFilter == r.ID, true, func() {
								a.renderRepoAvatar(r, pal.IconMuted)
							}, func() {
								a.ProjectFilterID = r.ID
								a.ProjectsSectionCollapsed = false
								if a.RepoCollapsed == nil {
									a.RepoCollapsed = map[string]bool{}
								}
								a.RepoCollapsed[r.ID] = false
								open.Set(false)
								a.markSidebar()
								a.savePreferences()
							})
						}
						if !showAll && len(matched) == 0 {
							ui.Text(a.t("sidebar.noMatches")).Style(
								s.FontSize(12),
								s.TextColor(pal.TextMuted),
								s.Padding(6, 10),
								s.SingleLine(true),
							)
						}
					}

					if len(matched) > 5 {
						ui.ScrollView().Key("project-filter-scroll").Style(s.Width(s.Fill), s.MaxHeight(196)).Children(func() {
							ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(renderList)
						})
					} else {
						renderList()
					}
				})
			})

			divider("project-filter-div-2")

			// 3. Display mode ("Group by project" / "Flat by time").
			ui.Column().Key("project-display-sec").Style(s.Width(s.Fill), s.Padding(6), s.Gap(2)).Children(func() {
				sectionHeader("project-display-hdr", a.t("sidebar.displayMode"))
				displayOpts := []struct {
					mode     string
					labelKey string
				}{
					{ProjectDisplayGrouped, "sidebar.displayGrouped"},
					{ProjectDisplayFlat, "sidebar.displayFlat"},
				}
				for _, opt := range displayOpts {
					o := opt
					selected := normalizeProjectDisplay(a.ProjectDisplay) == o.mode
					optionRow("project-display-opt-"+o.labelKey, a.t(o.labelKey), selected, false, nil, func() {
						a.ProjectDisplay = o.mode
						open.Set(false)
						a.markSidebar()
						a.savePreferences()
					})
				}
			})

			divider("project-filter-div-3")

			// 4. Project sort ("Added order" / "Name" / "Recent activity").
			ui.Column().Key("project-sort-sec").Style(s.Width(s.Fill), s.Padding(6), s.Gap(2)).Children(func() {
				sectionHeader("project-sort-hdr", a.t("sidebar.sortProjects"))
				sortOpts := []struct {
					mode     string
					labelKey string
				}{
					{ProjectSortAdded, "sidebar.sortAdded"},
					{ProjectSortName, "sidebar.sortName"},
					{ProjectSortRecent, "sidebar.sortRecent"},
				}
				for _, opt := range sortOpts {
					o := opt
					selected := normalizeProjectSort(a.ProjectSort) == o.mode
					optionRow("project-sort-opt-"+o.labelKey, a.t(o.labelKey), selected, false, nil, func() {
						a.ProjectSort = o.mode
						open.Set(false)
						a.markSidebar()
						a.savePreferences()
					})
				}
			})
		})
	}, ui.Placement{Side: ui.SideBottom, Align: s.End, Offset: 6, EdgeMargin: 8})
}

func formatCompactDiffCount(n int) string {
	switch {
	case n >= 1_000_000:
		return strings.TrimSuffix(fmt.Sprintf("%.1f", float64(n)/1_000_000), ".0") + "M"
	case n >= 10_000:
		return fmt.Sprintf("%dk", (n+500)/1000)
	case n >= 1_000:
		return strings.TrimSuffix(fmt.Sprintf("%.1f", float64(n)/1000), ".0") + "k"
	default:
		return fmt.Sprint(n)
	}
}

func (a *App) openNewSessionInWorktree(g *worktreeGroup) {
	if g == nil {
		return
	}
	tab := a.openBlankTab(a.focusedPane())
	tab.NewRepoIdx = a.repoIndexByID(g.repo.ID)
	if g.isMainRepo {
		tab.NewSessionMode = NewSessionMainRepo
		tab.clearWorktreeTarget()
	} else {
		tab.NewSessionMode = NewSessionExistingWorktree
		tab.TargetRepoID = g.repo.ID
		tab.TargetBranch = g.branch
		tab.TargetBaseBranch = g.baseBranch
		tab.TargetWorktreePath = g.worktreePath
		tab.TargetIsDemo = g.isDemo
	}
	if a.WorktreeCardCollapsed != nil {
		a.WorktreeCardCollapsed[g.key] = false
	}
	a.Sync()
}

func (a *App) renderSidebar(pal components.Palette) {
	c := ui.Current()
	bar := c.TitleBar()

	hoverActionAnim := ui.Animate(&ui.Transition{
		Animation: components.AnimFast,
		Colors:    true,
		Opacity:   true,
		Pose:      true,
	})
	_ = hoverActionAnim

	ui.Column().Key("sidebar-drawer").Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(pal.Stage),
		components.SidePanelLeftTransition,
	).Children(func() {
		// Minimalist 40px top titlebar strip: macOS traffic lights on the left,
		// borderless navigation, search toggle, and sidebar collapse icons on the right.
		ui.Row().DragWindow().Style(
			s.Height(func() s.Length { return s.Px(max(float32(40), bar.Get().Height)) }),
			s.Padding(func() s.Edges {
				padL := float32(12)
				if l := bar.Get().Left; l > 0 {
					padL = l + 8
				}
				return s.Pad(0, 10, 0, padL)
			}),
			s.Align(s.Center),
			s.Justify(s.End),
			s.Gap(2),
			s.NoShrink(true),
		).Children(func() {
			ui.Dynamic(func() {
				a.sig.sidebarRev.Get()
				a.sig.tabsRev.Get()
				ui.Row().Style(s.Gap(2), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					canBack := a.canNavBack()
					backAttrs := []s.Attr{
						s.Width(26),
						s.Height(28),
						s.Radius(6),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.Cursor(s.CursorPointer),
						components.HoverTransition,
					}
					if canBack {
						backAttrs = append(backAttrs, s.Opacity(1), s.Hover(s.Background(pal.SurfaceHover)), components.PressScale(0.92))
					} else {
						backAttrs = append(backAttrs, s.Opacity(0.32))
					}
					backBtn := ui.ButtonBase().Key("nav-back").Label(a.t("sidebar.navBack")).Style(backAttrs...).OnClick(func() {
						if a.canNavBack() {
							a.navBack()
							a.Sync()
						}
					})
					backBtn.Children(func() {
						ui.Icon(icons.chevronL).Style(s.FontSize(13), s.TextColor(pal.IconMuted))
					})

					canFwd := a.canNavForward()
					fwdAttrs := []s.Attr{
						s.Width(26),
						s.Height(28),
						s.Radius(6),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.Cursor(s.CursorPointer),
						components.HoverTransition,
					}
					if canFwd {
						fwdAttrs = append(fwdAttrs, s.Opacity(1), s.Hover(s.Background(pal.SurfaceHover)), components.PressScale(0.92))
					} else {
						fwdAttrs = append(fwdAttrs, s.Opacity(0.32))
					}
					fwdBtn := ui.ButtonBase().Key("nav-forward").Label(a.t("sidebar.navForward")).Style(fwdAttrs...).OnClick(func() {
						if a.canNavForward() {
							a.navForward()
							a.Sync()
						}
					})
					fwdBtn.Children(func() {
						ui.Icon(icons.chevronR).Style(s.FontSize(13), s.TextColor(pal.IconMuted))
					})
				})
			})

			searchToggleBtn := ui.ButtonBase().Key("sidebar-search-toggle").
				Label(a.t("sidebar.searchToggle")).
				Tooltip(a.t("sidebar.searchToggle")).
				Style(
					s.Width(28),
					s.Height(28),
					s.Radius(6),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Cursor(s.CursorPointer),
					s.NoShrink(true),
					s.Background(func() s.Color {
						if a.sig.cmdPaletteOpen.Get() {
							return pal.SurfaceActive
						}
						return s.Transparent
					}),
					s.Hover(s.Background(pal.SurfaceHover)),
					components.PressScale(0.92),
					components.HoverTransition,
				).
				OnClick(func() {
					if a.sig.cmdPaletteOpen.Peek() {
						a.closeCommandPalette()
					} else {
						a.OpenCommandPalette()
					}
				})
			searchToggleBtn.Children(func() {
				ui.Icon(icons.search).Style(s.FontSize(16), s.TextColor(pal.IconMuted))
			})

			toggleBtn := ui.ButtonBase().Key("sidebar-toggle").
				Label(a.t("tab.toggleSidebarLabel")).
				Tooltip(a.t("tab.toggleSidebarLabel")).
				Style(
					s.Width(28),
					s.Height(28),
					s.Radius(6),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Cursor(s.CursorPointer),
					s.NoShrink(true),
					s.Hover(s.Background(pal.SurfaceHover)),
					components.PressScale(0.92),
					components.HoverTransition,
				).
				OnClick(func() {
					a.SidebarHidden = true
					a.markScreen()
				})
			toggleBtn.Children(func() {
				ui.Icon(icons.panelLeft).Style(s.FontSize(16.5), s.TextColor(pal.IconMuted))
			})
		})

		// Calm borderless navigation items (New Chat + Add Project) with on-demand
		// borderless inline search revealed when clicking the top search icon.
		ui.Column().Style(s.Padding(4, 8, 10, 8), s.Gap(2), s.NoShrink(true)).Children(func() {
			ui.Show(func() bool {
				return a.sig.sidebarSearchOpen.Get() || strings.TrimSpace(a.sig.searchQuery.Get()) != ""
			}, func() {
				ui.Box().Key("sidebar-search-wrap").Style(s.Width(s.Fill), s.Padding(0, 2, 6, 2), s.NoShrink(true)).Children(func() {
					ui.Row().Style(
						s.Width(s.Fill),
						s.Height(32),
						s.Padding(0, 8),
						s.Gap(6),
						s.Radius(8),
						s.Background(pal.SurfaceMuted),
						s.Align(s.Center),
					).Children(func() {
						ui.Icon(icons.search).Style(s.FontSize(14.5), s.TextColor(pal.IconMuted), s.NoShrink(true))
						in := ui.TextInputBase(a.sig.searchQuery).Placeholder(a.t("sidebar.searchPlaceholder"))
						in.Key("sidebar-search-input").AutoFocus().Style(
							s.PlaceholderColor(pal.TextMuted),
							s.FontSize(12),
							s.TextColor(pal.Text),
							s.Grow(1),
							s.MinWidth(0),
						)
						closeBtn := ui.ButtonBase().Key("sidebar-search-clear").Label("Clear search").Style(
							s.Width(20),
							s.Height(20),
							s.Radius(5),
							s.Align(s.Center),
							s.Justify(s.Center),
							s.Cursor(s.CursorPointer),
							s.NoShrink(true),
							s.Hover(s.Background(pal.SurfaceHover)),
							components.PressScale(0.9),
							components.HoverTransition,
						).OnClick(func() {
							a.SidebarSearchOpen = false
							a.SearchQuery = ""
							a.sig.searchQuery.Set("")
							a.sig.sidebarSearchOpen.Set(false)
						})
						closeBtn.Children(func() {
							ui.Icon(icons.closeX).Style(s.FontSize(12.5), s.TextColor(pal.IconMuted))
						})
					})
				})
			})

			newChatHint := "Ctrl+N"
			if runtime.GOOS == "darwin" {
				newChatHint = "⌘N"
			}
			newChatBtn := ui.ButtonBase().Key("sidebar-new-chat").Label(a.t("tab.newChat")).Style(
				s.Width(s.Fill),
				s.Height(32),
				s.Padding(0, 8),
				s.Radius(8),
				s.Align(s.Center),
				s.Justify(s.SpaceBetween),
				s.Gap(8),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceHover)),
				components.PressScale(0.985),
				components.HoverTransition,
			).OnClick(func() {
				a.openOrReuseBlankTab(a.focusedPane())
				a.Sync()
			})
			newChatBtn.Children(func() {
				ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
					ui.Box().Style(s.Width(18), s.Height(18), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
						ui.Icon(icons.edit).Style(s.FontSize(15.5), s.TextColor(pal.IconMuted))
					})
					ui.Text(a.t("tab.newChat")).Style(s.FontSize(12.5), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
				})
				ui.Text(newChatHint).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(10), s.TextColor(pal.TextMuted), s.Opacity(0.65), s.SingleLine(true), s.NoShrink(true))
			})

			ui.Dynamic(func() {
				a.sig.sidebarRev.Get()
				a.sig.showPluginCenter.Get()
				a.sig.locale.Get()
				active := a.isPluginCenterActive()
				installedCount := a.installedPluginCount()
				btnBg := s.Transparent
				lblCol := pal.TextSecondary
				lblWeight := components.WeightRegular
				icCol := pal.IconMuted
				if active {
					btnBg = components.MesoSettingsTokens().NavActiveBg
					lblCol = pal.Text
					lblWeight = components.WeightMedium
					icCol = pal.Text
				}
				pluginCenterBtn := ui.ButtonBase().Key("sidebar-plugin-center").Label(a.t("plugins.centerTitle")).Style(
					s.Width(s.Fill),
					s.Height(32),
					s.Padding(0, 8),
					s.Radius(8),
					s.Background(btnBg),
					s.Align(s.Center),
					s.Justify(s.SpaceBetween),
					s.Gap(8),
					s.Cursor(s.CursorPointer),
					s.Hover(s.Background(pal.SurfaceHover)),
					components.PressScale(0.985),
					components.HoverTransition,
				).OnClick(func() {
					a.OpenPluginCenter()
					a.Sync()
				})
				pluginCenterBtn.Children(func() {
					ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
						ui.Box().Style(s.Width(18), s.Height(18), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
							ui.Icon(icons.plugin).Style(s.FontSize(15.5), s.TextColor(icCol))
						})
						ui.Text(a.t("plugins.centerTitle")).Style(s.FontSize(12.5), s.FontWeight(lblWeight), s.TextColor(lblCol), s.SingleLine(true))
					})
					if installedCount > 0 {
						ui.Box().Style(
							s.Padding(1, 6),
							s.Radius(components.RadiusPill),
							s.Background(pal.SurfaceHover),
							s.NoShrink(true),
						).Children(func() {
							ui.Text(fmt.Sprintf("%d", installedCount)).Style(
								s.FontSize(10.5),
								s.FontWeight(components.WeightMedium),
								s.FontFeatures(components.TabularNums),
								s.TextColor(pal.TextMuted),
								s.SingleLine(true),
							)
						})
					}
				})
			})

			ui.Dynamic(func() {
				a.sig.sidebarRev.Get()
				a.sig.locale.Get()
				a.renderPluginSlot(pal, sdui.SlotSidebarTopWidget, "sidebar-top", a.ActiveThreadID)
			})
		})

		ui.List(func() []sidebarRow {
			return a.sidebarRows(pal)
		}, func(row sidebarRow) string { return row.key }, func(row sidebarRow, _ ui.ListRow) {
			row.draw()
		}).EstimatedRowHeight(32).Style(s.Grow(1), s.Width(s.Fill), s.Padding(0, 8, 10, 8)).Key("sidebar-list")

		a.renderSidebarFooter(pal)
	})
}

func (a *App) renderSidebarFooter(pal components.Palette) {
	ui.Row().Key("sidebar-footer-bar").Style(
		s.Height(40),
		s.Padding(4, 10),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Gap(6),
		s.NoShrink(true),
	).Children(func() {
		a.renderLocalServicePopover(pal)

		ui.Row().Style(s.Gap(2), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			// Keep the quota popover anchor mounted when sidebar state refreshes.
			a.renderQuotaPopover(pal)

			settingsBtn := ui.ButtonBase().Key("sidebar-settings").
				Label(a.t("settings.title")).
				Tooltip(a.t("settings.title")).
				Style(
					s.Width(28),
					s.Height(28),
					s.Radius(6),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Cursor(s.CursorPointer),
					s.NoShrink(true),
					s.Hover(s.Background(pal.SurfaceHover)),
					components.PressScale(0.94),
					components.HoverTransition,
				).
				OnClick(func() {
					a.OpenSettings()
					a.Sync()
				})
			settingsBtn.Children(func() {
				ui.Icon(icons.settings).Style(s.FontSize(16.5), s.TextColor(pal.IconMuted))
				ui.Show(func() bool {
					a.sig.sidebarRev.Get()
					a.sig.overlayRev.Get()
					a.sig.settingsRev.Get()
					return a.shouldShowSidebarUpdatePill() || a.shouldShowSidebarAgentUpdatePill()
				}, func() {
					ui.Box().Key("sidebar-settings-update-dot").PassThrough(true).Style(
						s.Position(s.Absolute),
						s.Top(5),
						s.Right(5),
						s.Width(6.5),
						s.Height(6.5),
						s.Radius(components.RadiusPill),
						s.Background(pal.Success),
					)
				})
			})
		})
	})
}

func (a *App) renderLocalServicePopover(pal components.Palette) {
	open := ui.NewSignal(false)
	trigger := ui.ButtonBase().Key("sidebar-service-status").
		Label(a.t("sidebar.localService")).
		Style(
			s.Height(28),
			s.Padding(0, 6),
			s.Radius(7),
			s.Gap(7),
			s.Align(s.Center),
			s.Cursor(s.CursorPointer),
			s.Background(func() s.Color {
				if open.Get() {
					return pal.SurfaceActive
				}
				return s.Transparent
			}),
			s.Hover(s.Background(pal.SurfaceHover)),
			components.PressScale(0.97),
			components.HoverTransition,
		).
		OnClick(func() { open.Set(!open.Peek()) })
	trigger.Children(func() {
		ui.Box().Style(s.Width(7), s.Height(7), s.Radius(components.RadiusPill), s.Background(pal.Success), s.NoShrink(true))
		ui.Dynamic(func() {
			a.sig.sidebarRev.Get()
			a.sig.locale.Get()
			lbl := a.t("sidebar.localService")
			if th := a.pluginPatchEngine().ThemeOverride(); th != nil && strings.TrimSpace(th.FooterText) != "" {
				lbl = strings.TrimSpace(th.FooterText)
			}
			ui.Text(lbl).Style(s.FontSize(11.5), s.TextColor(pal.TextSecondary), s.SingleLine(true))
		})
	})

	ui.PopoverBase(trigger, open, func(panel ui.Element) {
		panel.Key("local-service-popover").Style(
			components.MenuSurface(pal),
			components.PopoverUpTransition,
			s.Width(260),
			s.Padding(12),
			s.Gap(10),
		).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
				ui.Text(a.t("sidebar.localService")).Style(s.FontSize(12.5), s.FontWeight(components.WeightSemibold), s.TextColor(pal.Text), s.SingleLine(true))
				components.Badge(pal.SuccessBg, pal.Success, a.t("sidebar.serviceOnline"))
			})
			ui.Dynamic(func() {
				a.sig.sidebarRev.Get()
				a.sig.overlayRev.Get()
				a.sig.settingsRev.Get()

				portVal := "mygo · native"
				if port := a.hookPortLabel(); port != "" {
					portVal = "127.0.0.1:" + port
				}
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
					ui.Text(a.t("sidebar.hookPortLabel")).Style(s.FontSize(11.5), s.TextColor(pal.TextMuted), s.SingleLine(true))
					ui.Text(portVal).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.Text), s.SingleLine(true))
				})

				if a.shouldShowSidebarUpdatePill() {
					lbl := a.sidebarAppUpdateLabel()
					btn := ui.ButtonBase().Key("sidebar-update-pill").Label(lbl).Style(
						s.Width(s.Fill),
						s.Padding(6, 8),
						s.Radius(8),
						s.Background(pal.Stage),
						s.Align(s.Center),
						s.Justify(s.SpaceBetween),
						s.Gap(6),
						s.Cursor(s.CursorPointer),
						s.Hover(s.Background(pal.SurfaceHover)),
						components.HoverTransition,
					).OnClick(func() {
						open.Set(false)
						a.Update.ModalOpen = true
						a.markOverlays()
					})
					btn.Children(func() {
						ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
							ui.Box().Style(s.Width(6.5), s.Height(6.5), s.Radius(components.RadiusPill), s.Background(pal.Success), s.NoShrink(true))
							ui.Text(lbl).Style(s.FontSize(11.5), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
						})
						ui.Icon(icons.chevronR).Style(s.FontSize(11), s.TextColor(pal.IconMuted))
					})
				} else if a.shouldShowSidebarAgentUpdatePill() {
					lbl, isBusy := a.sidebarAgentUpdateLabel()
					btn := ui.ButtonBase().Key("sidebar-agent-update-pill").Label(lbl).Style(
						s.Width(s.Fill),
						s.Padding(6, 8),
						s.Radius(8),
						s.Background(pal.Stage),
						s.Align(s.Center),
						s.Justify(s.SpaceBetween),
						s.Gap(6),
						s.Cursor(s.CursorPointer),
						s.Hover(s.Background(pal.SurfaceHover)),
						components.HoverTransition,
					).OnClick(func() {
						open.Set(false)
						a.SettingsSection = settingsSecAgents
						a.OpenSettings()
						a.Sync()
					})
					btn.Children(func() {
						ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
							if isBusy {
								ui.Spinner().Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
							} else {
								ui.Box().Style(s.Width(6.5), s.Height(6.5), s.Radius(components.RadiusPill), s.Background(pal.Success), s.NoShrink(true))
							}
							ui.Text(lbl).Style(s.FontSize(11.5), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
						})
						ui.Icon(icons.chevronR).Style(s.FontSize(11), s.TextColor(pal.IconMuted))
					})
				}

				a.renderPluginSlotInline(pal, sdui.SlotSidebarFooterWidgets, "sidebar-footer", a.ActiveThreadID)
				if a.Runner == nil {
					components.GhostButton(pal, a.t("sidebar.simulateHook"), nil, pal.TextMuted, false).OnClick(func() {
						open.Set(false)
						a.simulateBackgroundHook()
						a.Sync()
					})
				}
			})
		})
	}, ui.Placement{Side: ui.SideTop, Align: s.Start, Offset: 6, EdgeMargin: 8})
}

// Use one scroll window for all levels. Even a single worktree can have
// hundreds of sessions. Fresh draw functions let MyGo refresh a visible row
// when its thread changes in place while keeping the same scroll anchor.
type sidebarRow struct {
	key  string
	draw func()
}

type sidebarProject struct {
	matched                          []*Thread
	hasSessions, hasExpandedWorktree bool
}

func (a *App) sidebarRows(pal components.Palette) []sidebarRow {
	a.sig.sidebarRev.Get()
	q := strings.ToLower(strings.TrimSpace(a.sig.searchQuery.Get()))
	statusFilter := a.sig.statusFilter.Get()
	activeID := ""
	if tab := a.activeTab(); tab != nil {
		activeID = tab.ThreadID
	}

	var pinned, quick, projectThreads []*Thread
	projectsCollapsed := q == "" && a.ProjectsSectionCollapsed
	byRepo := make(map[string]*sidebarProject, len(a.Repos))
	for _, repo := range a.Repos {
		byRepo[repo.ID] = &sidebarProject{}
	}
	for _, th := range a.Threads {
		if th == nil {
			continue
		}
		project := byRepo[th.RepoID]
		// Bulk disclosure includes worktrees hidden by the status filter.
		if project != nil && !projectsCollapsed && q == "" {
			project.hasSessions = true
			if !project.hasExpandedWorktree {
				project.hasExpandedWorktree = !a.WorktreeCardCollapsed[worktreeGroupKey(th)]
			}
		}
		if !threadMatchesSidebarFilter(th, statusFilter, q) {
			continue
		}
		if th.Pinned {
			pinned = append(pinned, th)
		} else if th.isQuickChat() {
			quick = append(quick, th)
		}
		if project != nil {
			if projectsCollapsed {
				projectThreads = append(projectThreads, th)
			} else {
				project.matched = append(project.matched, th)
			}
		}
	}

	var rows []sidebarRow
	add := func(key string, draw func()) {
		rows = append(rows, sidebarRow{key, draw})
	}
	section := func(id string, count int, threads []*Thread, collapsed *bool, emptyKey, addLabel string, onAdd func()) bool {
		if a.pluginPatchEngine().IsHidden("v1:sidebar:sections", strings.ToLower(id)) {
			return false
		}
		folded := q == "" && *collapsed
		add("sec-"+id, func() {
			hasUnread := ui.NewMemo(func() bool {
				return folded && slices.ContainsFunc(threads, (*Thread).watchUnread)
			})
			var beforeAdd func()
			if id == "Projects" {
				beforeAdd = func() {
					if q == "" && count != 0 && normalizeProjectDisplay(a.ProjectDisplay) != ProjectDisplayFlat {
						visible := a.filteredSortedRepos(activeID)
						collapsed := folded || !slices.ContainsFunc(visible, func(repo Repo) bool {
							return !a.RepoCollapsed[repo.ID]
						})
						labelKey := "sidebar.collapseProjects"
						if collapsed {
							labelKey = "sidebar.expandProjects"
						}
						sidebarDisclosureButton(pal, "projects-disclosure", a.t(labelKey), collapsed, func() {
							a.setProjectTreeCollapsed(!collapsed)
						})
					}
					a.renderProjectSortPopover(pal)
				}
			}
			header := func() {
				secLabel := a.pluginPatchEngine().Rename("v1:sidebar:sections", strings.ToLower(id), a.lang(), a.t("sidebar.section"+id))
				a.renderSidebarSectionHeader(pal, strings.ToLower(id), secLabel, a.t("sidebar.toggle"+id+"Section"), count, folded, hasUnread, addLabel, onAdd, func() {
					*collapsed = !*collapsed
					a.markSidebar()
				}, beforeAdd)
				if !folded && count == 0 {
					if id != "Projects" && (q != "" || statusFilter != 0) {
						emptyKey = "sidebar.noMatches"
					}
					ui.Text(a.t(emptyKey)).Style(s.FontSize(11.5), s.TextColor(pal.TextMuted), s.Opacity(0.65), s.Padding(2, 8, 2, 8))
				}
			}
			gap := float32(3)
			if id == "Pinned" {
				ui.Column().Style(s.Width(s.Fill), s.Padding(2, 0, 0, 0), s.Gap(gap)).Children(header)
			} else {
				ui.Column().Style(s.Width(s.Fill), s.Padding(12, 0, 0, 0), s.Gap(gap)).Children(header)
			}
		})
		return !folded && count > 0
	}
	sessions := func(prefix string, threads []*Thread) {
		for i, th := range threads {
			add(prefix+th.ID, func() {
				top := float32(2)
				if i == 0 {
					top = 4
				}
				branch := ""
				if prefix == "pin-" {
					branch = th.shortBranch()
				}
				ui.Box().Style(s.Width(s.Fill), s.Padding(top, 0, 0, 0)).Children(func() {
					a.renderSessionRow(pal, prefix, th, nil, branch, th.ID == activeID, th.isQuickChat())
				})
			})
		}
	}
	if len(pinned) > 0 && section("Pinned", len(pinned), pinned, &a.PinnedSectionCollapsed, "sidebar.emptyPinned", "", nil) {
		sessions("pin-", pinned)
	}
	if section("Projects", len(a.Repos), projectThreads, &a.ProjectsSectionCollapsed, "sidebar.emptyReposTitle", a.t("sidebar.addRepoTitle"), func() {
		a.openCreateProjectModal()
	}) {
		if a.RepoCollapsed == nil {
			a.RepoCollapsed = map[string]bool{}
		}
		if a.WorktreeCardCollapsed == nil {
			a.WorktreeCardCollapsed = map[string]bool{}
		}
		visibleRepos := a.filteredSortedRepos(activeID)
		if normalizeProjectDisplay(a.ProjectDisplay) == ProjectDisplayFlat {
			var flatThreads []*Thread
			for _, repo := range visibleRepos {
				project := byRepo[repo.ID]
				if project == nil {
					continue
				}
				for _, th := range project.matched {
					if th != nil && !th.Pinned {
						flatThreads = append(flatThreads, th)
					}
				}
			}
			slices.SortStableFunc(flatThreads, func(x, y *Thread) int {
				tx, ty := threadLastActiveUnix(x), threadLastActiveUnix(y)
				if tx != ty {
					if tx > ty {
						return -1
					}
					return 1
				}
				if !x.StartedAt.Equal(y.StartedAt) {
					if x.StartedAt.After(y.StartedAt) {
						return -1
					}
					return 1
				}
				return strings.Compare(x.ID, y.ID)
			})
			if len(flatThreads) == 0 {
				add("projects-flat-empty", func() {
					emptyKey := "sidebar.emptySessionsShort"
					if q != "" || statusFilter != 0 {
						emptyKey = "sidebar.noMatches"
					}
					ui.Text(a.t(emptyKey)).Style(s.FontSize(11.5), s.TextColor(pal.TextMuted), s.Opacity(0.65), s.Padding(4, 8))
				})
			} else {
				for i, th := range flatThreads {
					t := th
					add("flat-"+t.ID, func() {
						top := float32(2)
						if i == 0 {
							top = 4
						}
						ui.Box().Style(s.Width(s.Fill), s.Padding(top, 0, 0, 0)).Children(func() {
							a.renderSessionRow(pal, "flat-", t, nil, t.shortBranch(), t.ID == activeID, true)
						})
					})
				}
			}
		} else {
			for _, repo := range visibleRepos {
				project := byRepo[repo.ID]
				groups := a.groupThreadsByWorktree(repo, project.matched, activeID)
				active := slices.ContainsFunc(groups, func(g *worktreeGroup) bool { return g.containsActive })
				collapsed := q == "" && a.RepoCollapsed[repo.ID]
				add("repo-"+repo.ID, func() {
					ui.Column().Style(s.Width(s.Fill), s.Padding(4, 0, 0, 0), s.Gap(2)).Children(func() {
						a.renderRepoHeader(pal, repo, project, len(groups), active, collapsed, q != "")
						if !collapsed && len(groups) == 0 {
							emptyKey := "sidebar.noMatches"
							showQuickAdd := false
							if q == "" && statusFilter == 0 {
								emptyKey = "sidebar.emptySessionsShort"
								showQuickAdd = true
							}
							ui.Row().Key("repo-empty-"+repo.ID).Style(
								s.Width(s.Fill),
								s.Padding(2, 6, 4, 28),
								s.Align(s.Center),
								s.Justify(s.SpaceBetween),
								s.Gap(6),
								components.DisclosureTransition,
							).Children(func() {
								ui.Text(a.t(emptyKey)).Style(s.FontSize(11.5), s.TextColor(pal.TextMuted), s.Opacity(0.65), s.SingleLine(true))
								if showQuickAdd {
									addLbl := a.tf("sidebar.newWorktreeInRepo", map[string]any{"name": repo.Name})
									if repo.NonGit {
										addLbl = a.tf("sidebar.newSessionInFolder", map[string]any{"name": repo.Name})
									}
									quickAdd := ui.ButtonBase().Key("repo-empty-add-"+repo.ID).
										Label(addLbl).
										Style(
											s.Width(22),
											s.Height(22),
											s.Radius(6),
											s.Align(s.Center),
											s.Justify(s.Center),
											s.Cursor(s.CursorPointer),
											s.NoShrink(true),
											s.Hover(s.Background(pal.SurfaceHover)),
											components.PressScale(0.92),
											components.HoverTransition,
										).
										OnClick(func() {
											a.openNewWorktreeModal(repo)
											a.markOverlays()
										})
									quickAdd.Children(func() {
										ui.Icon(icons.plus).Style(s.FontSize(14), s.TextColor(pal.IconMuted))
									})
								}
							})
						}
					})
				})
				if collapsed {
					continue
				}
				for i, g := range groups {
					folded := q == "" && a.WorktreeCardCollapsed[g.key]
					last := i == len(groups)-1
					add("wt-"+g.key, func() {
						sidebarRail(pal, 14, 3, i == 0, last && folded, active, func() {
							a.renderWorktreeHeader(pal, g, activeID, q != "", folded)
						})
					})
					if folded {
						continue
					}
					for j, th := range g.threads {
						add("sess-"+th.ID, func() {
							end := j == len(g.threads)-1
							sidebarRail(pal, 14, 2, false, last && end, active, func() {
								a.renderSessionRow(pal, "sess-", th, func() bool { return a.prs.worktrees[threadWorktreeKey(th)] != nil }, g.shortBranch, th.ID == activeID, g.isMainRepo || len(g.threads) > 1)
							})
						})
					}
				}
			}
		}
	}
	if section("Chats", len(quick), quick, &a.ChatsSectionCollapsed, "sidebar.emptySessionsShort", a.t("sidebar.newQuickChat"), func() {
		a.openBlankTabInMode(a.focusedPane(), NewSessionQuick)
		a.Sync()
	}) {
		sessions("chat-", quick)
	}
	return rows
}

// Draw each guide rail through the inter-row gap. Only the endpoints
// carry the outer padding, so the rail stays continuous while scrolling.
func sidebarRail(pal components.Palette, left, gap float32, first, last, active bool, draw func()) {
	var top, bottom, innerBottom float32
	if first {
		top, gap = 3, 1
	}
	if last {
		bottom, innerBottom = 2, 1
	}
	color := pal.BorderSubtle
	if active {
		color = pal.Border
	}
	ui.Box().Style(s.Width(s.Fill), s.Padding(top, 0, bottom, left)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(gap, 0, innerBottom, 5), s.BorderColor(color), s.BorderWidth(0, 0, 0, 1)).Children(draw)
	})
}

func (a *App) renderRepoHeader(pal components.Palette, repo Repo, project *sidebarProject, groupCount int, repoContainsActive, repoCollapsed, searching bool) {
	repoUnread := ui.NewMemo(func() bool {
		return repoCollapsed && slices.ContainsFunc(project.matched, (*Thread).watchUnread)
	})
	repoLabel := func() string {
		if repoUnread.Get() {
			return a.tf("sidebar.unreadSession", map[string]any{"title": repo.Name})
		}
		return repo.Name
	}

	// Keep click/pointer handlers on the outer ui.Row (without RoleButton) so the
	// entire hovered row is clickable while nested action buttons stay independent
	// in hit-testing and remain visible in the accessibility tree.
	repoHdr := ui.Row().Key("repo-hdr-"+repo.ID).Group().Label(repoLabel).Focusable().Style(
		s.Width(s.Fill),
		s.Padding(2, 4, 2, 2),
		s.Radius(7),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Gap(4),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(pal.SurfaceHover)),
		components.HoverTransition,
	).OnClick(func() {
		a.RepoCollapsed[repo.ID] = !a.RepoCollapsed[repo.ID]
		a.markSidebar()
	})
	repoHdr.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerPress && ev.Button == 1 {
			a.openRepoMenu(repo.ID, repoHdr.Bounds())
		}
	})
	repoHdr.Children(func() {
		ui.Row().Key("toggle-repo-"+repo.ID).Style(
			s.Grow(1),
			s.MinWidth(0),
			s.Overflow(s.Clip),
			s.Padding(4, 6),
			s.Gap(8),
			s.Align(s.Center),
			s.Justify(s.Start),
		).Children(func() {
			folderCol := pal.IconMuted
			if repoContainsActive {
				folderCol = pal.Text
			}
			a.renderRepoAvatar(repo, folderCol)
			ui.Show(repoUnread, func() {
				ui.Box().Style(s.Width(6), s.Height(6), s.Radius(components.RadiusPill), s.Background(pal.Unread), s.NoShrink(true))
			})
			ui.Text(repo.Name).Style(s.FontSize(12.5), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
		})
		ui.Row().Style(s.Gap(2), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			a.renderRepoMenuButton(pal, repo, repoHdr)
			refBtn := ui.ButtonBase().Key("sync-repo-"+repo.ID).
				Label(a.tf("sidebar.syncRepo", map[string]any{"name": repo.Name})).
				Style(
					s.Width(22),
					s.Height(22),
					s.Radius(6),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Cursor(s.CursorPointer),
					s.Opacity(0),
					s.GroupHover(s.Opacity(1)),
					s.Hover(s.Opacity(1), s.Background(pal.SurfaceActive)),
					components.PressScale(0.92),
					ui.Animate(&ui.Transition{Animation: components.AnimFast, Colors: true, Opacity: true, Pose: true}),
				).
				OnClick(func() {
					a.refreshRepoWorktrees(repo)
					a.markSidebar()
				})
			refBtn.Children(func() {
				ui.Icon(icons.refresh).Style(s.FontSize(13), s.TextColor(pal.IconMuted))
			})

			rmKey := "rm-repo-" + repo.ID
			rmArmed := a.isConfirmArmed(rmKey)
			rmAttrs := []s.Attr{
				s.Radius(6),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.Cursor(s.CursorPointer),
				components.PressScale(0.92),
				ui.Animate(&ui.Transition{Animation: components.AnimSpring, Colors: true, Opacity: true, Pose: true}),
			}
			if rmArmed {
				rmAttrs = append(rmAttrs, s.Padding(2, 6), s.Background(pal.Danger), s.Opacity(1))
			} else {
				rmAttrs = append(rmAttrs, s.Width(22), s.Height(22), s.Opacity(0), s.GroupHover(s.Opacity(1)), s.Hover(s.Opacity(1), s.Background(pal.SurfaceActive)))
			}
			rmBtn := ui.ButtonBase().Key(rmKey).
				Label(a.tf("sidebar.removeRepo", map[string]any{"name": repo.Name})).
				Style(rmAttrs...).
				OnClick(func() {
					if rmArmed {
						a.clearConfirm(rmKey)
						a.removeRepo(repo.ID)
						a.Sync()
					} else {
						a.armConfirm(rmKey)
					}
				})
			rmBtn.Children(func() {
				if rmArmed {
					ui.Text(a.t("common.confirmRemove")).Style(s.FontSize(10), s.FontWeight(components.WeightMedium), s.TextColor(pal.DangerText), s.SingleLine(true))
				} else {
					ui.Icon(icons.closeX).Style(s.FontSize(14.5), s.TextColor(pal.IconMuted))
				}
			})

			if !searching && project.hasSessions {
				collapsed := repoCollapsed || !project.hasExpandedWorktree
				labelKey := "sidebar.collapseRepoSessions"
				if collapsed {
					labelKey = "sidebar.expandRepoSessions"
				}
				label := a.tf(labelKey, map[string]any{"name": repo.Name})
				sidebarDisclosureButton(pal, "repo-disclosure-"+repo.ID, label, collapsed, func() {
					a.setRepoSessionsCollapsed(repo.ID, !collapsed)
				})
			}

			addWtLbl := a.tf("sidebar.newWorktreeInRepo", map[string]any{"name": repo.Name})
			if repo.NonGit {
				addWtLbl = a.tf("sidebar.newSessionInFolder", map[string]any{"name": repo.Name})
			}
			addWtBtn := ui.ButtonBase().Key("add-wt-"+repo.ID).
				Label(addWtLbl).
				Style(
					s.Width(22),
					s.Height(22),
					s.Radius(6),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Cursor(s.CursorPointer),
					s.Opacity(0),
					s.GroupHover(s.Opacity(1)),
					s.Hover(s.Opacity(1), s.Background(pal.SurfaceActive)),
					components.PressScale(0.92),
					ui.Animate(&ui.Transition{Animation: components.AnimFast, Colors: true, Opacity: true, Pose: true}),
				).
				OnClick(func() {
					a.openNewWorktreeModal(repo)
					a.markOverlays()
				})
			addWtBtn.Children(func() {
				ui.Icon(icons.plus).Style(s.FontSize(14), s.TextColor(pal.IconMuted))
			})

			if repoCollapsed && groupCount > 0 {
				ui.Textf("%d", groupCount).Style(s.FontSize(10.5), s.FontFeatures(components.TabularNums), s.TextColor(pal.TextMuted), s.Opacity(0.65), s.SingleLine(true), s.Padding(0, 2))
			}
			ui.Box().Style(s.Width(20), s.Height(22), s.Align(s.Center), s.Justify(s.Center), s.Opacity(0.7), s.NoShrink(true)).Children(func() {
				components.AnimatedChevron(icons.chevronR, !repoCollapsed, 12.5, pal.IconMuted)
			})
		})
	})

}

func threadMatchesSidebarFilter(th *Thread, statusFilter int, q string) bool {
	if th == nil {
		return false
	}
	if statusFilter == 1 && th.watchStatus() != StatusWaiting {
		return false
	}
	if statusFilter == 2 && th.watchStatus() != StatusRunning {
		return false
	}
	if q != "" {
		trackRev(&th.sessionRev)
		return strings.Contains(strings.ToLower(th.displayTitle()), q) ||
			strings.Contains(strings.ToLower(th.Branch), q) ||
			strings.Contains(strings.ToLower(th.ModelLabel), q) ||
			strings.Contains(strings.ToLower(string(th.Provider)), q)
	}
	return true
}

// renderSidebarSectionHeader renders a top-level section label (Pinned, Projects,
// Chats) using a label-first anatomy (title + muted count pill + trailing chevron)
// without a leading tree chevron or folder icon, so sections read unmistakably as
// group headers rather than peer repository rows.
func (a *App) renderSidebarSectionHeader(
	pal components.Palette,
	id string,
	title, toggleLabel string,
	count int,
	collapsed bool,
	hasUnread *ui.Memo[bool],
	addLabel string,
	onAdd func(),
	onToggle func(),
	beforeAdd func(),
) {
	row := ui.Row().Key("sec-hdr-"+id).Group().Style(
		s.Width(s.Fill),
		s.Padding(1, 2, 1, 2),
		s.Radius(6),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Gap(4),
	)
	row.Children(func() {
		// Use a descriptive accessibility label on the section toggle so localized
		// section headings (such as "对话") do not collide with view-mode buttons.
		toggleBtn := ui.ButtonBase().Key("toggle-sec-"+id).Label(toggleLabel).Style(
			s.Grow(1),
			s.MinWidth(0),
			s.Padding(3, 6),
			s.Radius(6),
			s.Gap(6),
			s.Align(s.Center),
			s.Justify(s.Start),
			s.Cursor(s.CursorPointer),
			s.Hover(s.Background(pal.SurfaceHover)),
			components.HoverTransition,
		).OnClick(func() {
			if onToggle != nil {
				onToggle()
			}
		})
		toggleBtn.Children(func() {
			ui.Text(title).Style(
				s.FontSize(11),
				s.FontWeight(components.WeightRegular),
				s.TextColor(pal.TextMuted.Alpha(0.86)),
				s.SingleLine(true),
			)
			if hasUnread != nil {
				ui.Show(hasUnread, func() {
					ui.Box().Style(s.Width(6), s.Height(6), s.Radius(components.RadiusPill), s.Background(pal.Unread), s.NoShrink(true))
				})
			}
			if collapsed && count > 0 {
				ui.Textf("%d", count).Style(
					s.FontSize(10),
					s.FontFeatures(components.TabularNums),
					s.TextColor(pal.TextMuted),
					s.Opacity(0.55),
					s.SingleLine(true),
				)
			}
		})

		if beforeAdd != nil || (onAdd != nil && addLabel != "") {
			ui.Row().Style(s.Gap(2), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				if beforeAdd != nil {
					beforeAdd()
				}
				if onAdd != nil && addLabel != "" {
					addIcon := icons.plus
					boxSize := float32(22)
					iconSize := float32(14)
					baseOpacity := float32(0.65)
					if id == "projects" {
						addIcon = icons.folderPlus
						boxSize = 24
						iconSize = 15.5
						baseOpacity = 0.82
					}
					addBtn := ui.ButtonBase().Key("sec-add-"+id).Label(addLabel).Tooltip(addLabel).Style(
						s.Width(boxSize),
						s.Height(boxSize),
						s.Radius(6),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.Cursor(s.CursorPointer),
						s.NoShrink(true),
						s.Opacity(baseOpacity),
						s.GroupHover(s.Opacity(1)),
						s.Hover(s.Opacity(1), s.Background(pal.SurfaceHover)),
						components.PressScale(0.92),
						ui.Animate(&ui.Transition{Animation: components.AnimFast, Colors: true, Opacity: true, Pose: true}),
					).OnClick(func() {
						onAdd()
					})
					addBtn.Children(func() {
						ui.Icon(addIcon).Style(s.FontSize(iconSize), s.TextColor(pal.IconMuted))
					})
				}
			})
		}
	})
}

func (a *App) renderWorktreeHeader(pal components.Palette, g *worktreeGroup, activeThreadID string, searching, cardCollapsed bool) {
	toggleSessions := func() {
		a.WorktreeCardCollapsed[g.key] = !a.WorktreeCardCollapsed[g.key]
		a.markSidebar()
	}
	target := g.threads[0]
	if g.containsActive {
		target = a.threadByID(activeThreadID)
	}
	shared := ui.NewMemo(func() bool {
		a.sig.prRev.Get()
		return a.prs.worktrees[threadWorktreeKey(target)] != nil
	})

	box := ui.Column().Key("wt-"+g.key).Group().Style(s.Width(s.Fill), s.Gap(2))
	box.Children(func() {
		// Level 2 — Worktree row: single left chevron + branch icon + short branch name.
		// Attach OnClick to the full row (without RoleButton) so clicking padding or
		// trailing diff stats selects the worktree while fold/delete/add buttons still
		// capture their own clicks cleanly.
		unread := ui.NewMemo(func() bool {
			return cardCollapsed && slices.ContainsFunc(g.threads, (*Thread).watchUnread)
		})
		label := func() string {
			if unread.Get() {
				return a.tf("sidebar.unreadSession", map[string]any{"title": g.shortBranch})
			}
			return g.shortBranch
		}
		hdrRow := ui.Row().Key("wt-row-"+g.key).Label(label).Focusable().Style(
			s.Width(s.Fill),
			s.Padding(2, 4, 2, 2),
			s.Radius(7),
			s.Gap(4),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Cursor(s.CursorPointer),
			s.Hover(s.Background(pal.SurfaceHover)),
			components.HoverTransition,
		).OnClick(func() {
			if len(g.threads) > 0 {
				target := g.threads[0]
				for _, th := range g.threads {
					if th.Unread {
						target = th
						break
					}
				}
				a.selectThread(target.ID)
				a.Sync()
			}
		})
		hdrRow.Children(func() {
			foldLabel := a.tf("sidebar.toggleWorktree", map[string]any{"branch": g.shortBranch})
			if g.isMainRepo {
				foldLabel = a.tf("sidebar.toggleMainRepo", map[string]any{"name": g.repo.Name})
			}

			ui.Row().Key("wt-hdr-"+g.key).Style(
				s.Grow(1),
				s.Shrink(1),
				s.MinWidth(0),
				s.Overflow(s.Clip),
				s.Padding(2, 2),
				s.Gap(5),
				s.Align(s.Center),
				s.Justify(s.Start),
			).Children(func() {
				branchCol := pal.IconMuted
				if g.containsActive {
					branchCol = pal.TextSecondary
				}
				rowIcon := icons.branch
				if g.isMainRepo {
					rowIcon = icons.folder
				}
				ui.DynamicOn(a.watchOverlap(target, "").Get, func(warning string) {
					ui.Box().Style(s.Width(16), s.Height(16), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
						if warning != "" {
							ui.Icon(icons.alertCircle).Tooltip(warning).Style(s.FontSize(13), s.TextColor(pal.Warning))
						} else {
							ui.Icon(rowIcon).Style(s.FontSize(13), s.TextColor(branchCol))
						}
					})
				})
				ui.Show(unread, func() {
					ui.Box().Style(s.Width(6), s.Height(6), s.Radius(components.RadiusPill), s.Background(pal.Unread), s.NoShrink(true))
				})
				displayText := g.shortBranch
				if g.isMainRepo {
					if g.repo.isMultiRepo() {
						displayText = a.tf("sidebar.multiRepoBadge", map[string]any{"count": len(g.repo.SubRepos)})
					} else if g.repo.NonGit {
						displayText = a.t("sidebar.folderBadge")
					} else if displayText != "" {
						displayText = displayText + " · " + a.t("sidebar.mainRepoBadge")
					} else {
						displayText = a.t("sidebar.mainRepoBadge")
					}
				}
				ui.Text(displayText).Style(
					s.FontSize(11.5),
					s.Dynamic(func() s.Attr {
						if g.containsActive || unread.Get() {
							return s.Of(s.FontWeight(components.WeightMedium), s.TextColor(pal.TextSecondary))
						}
						return s.Of(s.FontWeight(components.WeightRegular), s.TextColor(pal.TextMuted))
					}),
					s.SingleLine(true), s.Grow(1), s.MinWidth(0),
				)
			})

			ui.Row().Style(s.Gap(2), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.DynamicOn(func() *PRBadge {
					a.sig.prRev.Get()
					if shared.Get() {
						return a.currentPR(target)
					}
					return nil
				}, func(pr *PRBadge) {
					a.renderSidebarPR(pal, "wt-", target, pr)
				})
				if cardCollapsed && len(g.threads) > 1 {
					ui.Textf("%d", len(g.threads)).Style(s.FontSize(10), s.FontFeatures(components.TabularNums), s.TextColor(pal.TextMuted), s.Opacity(0.65), s.SingleLine(true))
				}
				ui.Dynamic(func() {
					// Sessions in one worktree share the same changes.
					for _, th := range g.threads {
						trackRev(&th.filesRev)
						added, deleted := th.diffStats()
						if added == 0 && deleted == 0 {
							continue
						}
						ui.Text("+"+formatCompactDiffCount(added)).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(10), s.FontFeatures(components.TabularNums), s.TextColor(pal.Success), s.SingleLine(true))
						if deleted > 0 {
							ui.Text("-"+formatCompactDiffCount(deleted)).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(10), s.FontFeatures(components.TabularNums), s.TextColor(pal.Danger), s.SingleLine(true))
						}
						break
					}
				})
				// Main repository checkouts must never show a destructive Delete Worktree button.
				if !g.isMainRepo {
					delBtn := ui.ButtonBase().Key("wt-del-"+g.key).
						Label(a.tf("sidebar.deleteWorktreeAction", map[string]any{"branch": g.shortBranch})).
						Style(
							s.Width(20),
							s.Height(20),
							s.Radius(5),
							s.Align(s.Center),
							s.Justify(s.Center),
							s.Cursor(s.CursorPointer),
							s.Opacity(0),
							s.GroupHover(s.Opacity(1)),
							s.Hover(s.Opacity(1), s.Background(pal.SurfaceActive)),
							components.PressScale(0.92),
							ui.Animate(&ui.Transition{Animation: components.AnimFast, Colors: true, Opacity: true, Pose: true}),
						).
						OnClick(func() {
							if len(g.threads) > 0 {
								a.requestDeleteWorktree(g.threads[0])
								a.markOverlays()
							}
						})
					delBtn.Children(func() {
						ui.Icon(icons.trash).Style(s.FontSize(13), s.TextColor(pal.IconMuted))
					})
				}

				foldBtn := ui.ButtonBase().Key("wt-fold-"+g.key).
					Label(foldLabel).
					Style(
						s.Width(18),
						s.Height(20),
						s.Radius(5),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.Cursor(s.CursorPointer),
						s.NoShrink(true),
						s.Opacity(0),
						s.GroupHover(s.Opacity(1)),
						s.Hover(s.Opacity(1), s.Background(pal.SurfaceActive)),
						components.PressScale(0.92),
						ui.Animate(&ui.Transition{Animation: components.AnimFast, Colors: true, Opacity: true, Pose: true}),
					).
					OnClick(toggleSessions)
				foldBtn.Children(func() {
					components.AnimatedChevron(icons.chevronR, !cardCollapsed, 11.5, pal.IconMuted)
				})

				if !searching {
					labelKey := "sidebar.collapseWorktreeSessions"
					if cardCollapsed {
						labelKey = "sidebar.expandWorktreeSessions"
					}
					name := g.shortBranch
					if g.isMainRepo {
						name = g.repo.Name
					}
					label := a.tf(labelKey, map[string]any{"name": name})
					sidebarDisclosureButtonSized(pal, "wt-disclosure-"+g.key, label, cardCollapsed, 20, 5, 12.5, toggleSessions)
				}

				addLabel := a.tf("sidebar.newSessionInWorktree", map[string]any{"branch": g.shortBranch})
				if g.isMainRepo {
					addLabel = a.tf("sidebar.newSessionInMainRepo", map[string]any{"name": g.repo.Name})
				}
				addBtn := ui.ButtonBase().Key("wt-add-"+g.key).
					Label(addLabel).
					Style(
						s.Width(20),
						s.Height(20),
						s.Radius(5),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.Cursor(s.CursorPointer),
						s.Opacity(0),
						s.GroupHover(s.Opacity(1)),
						s.Hover(s.Opacity(1), s.Background(pal.SurfaceActive)),
						components.PressScale(0.92),
						ui.Animate(&ui.Transition{Animation: components.AnimFast, Colors: true, Opacity: true, Pose: true}),
					).
					OnClick(func() {
						a.openNewSessionInWorktree(g)
					})
				addBtn.Children(func() {
					ui.Icon(icons.plus).Style(s.FontSize(13.5), s.TextColor(pal.IconMuted))
				})
			})
		})
	})
}

func shortModelTag(th *Thread) string {
	id := strings.ToLower(strings.TrimSpace(th.ModelID))
	if idx := strings.LastIndex(id, "::"); idx >= 0 && idx+2 < len(id) {
		id = id[idx+2:]
	}
	if idx := strings.LastIndex(id, "/"); idx >= 0 && idx+1 < len(id) {
		id = id[idx+1:]
	}
	switch {
	case id == "":
		if th.Provider == ProviderAntigravity {
			return "agy"
		}
		return string(th.Provider)
	case strings.Contains(id, "neon"):
		return "neon"
	case strings.Contains(id, "carbon"):
		return "carbon"
	case strings.Contains(id, "hydrogen"):
		return "hydro"
	case strings.Contains(id, "opus"):
		return "opus"
	case strings.Contains(id, "sonnet"):
		return "sonnet"
	case strings.Contains(id, "haiku"):
		return "haiku"
	case strings.HasPrefix(id, "gpt-"):
		parts := strings.Split(id, "-")
		if len(parts) >= 2 {
			return parts[0] + "-" + parts[1]
		}
		return truncateRunes(id, 8)
	default:
		return truncateRunes(id, 8)
	}
}

// sessionDisplayLabel avoids repeating the parent worktree branch name verbatim
// on untitled sessions, falling back to the agent/model label and suppressing
// redundant right-side model tags.
func sessionDisplayLabel(th *Thread, worktreeShortBranch string) (title, tag string) {
	return sessionDisplayLabelWithRegistry(agent.DefaultRegistry(), th, worktreeShortBranch)
}

func (a *App) sessionDisplayLabel(th *Thread, worktreeShortBranch string) (title, tag string) {
	return sessionDisplayLabelWithRegistry(a.providerRegistry(), th, worktreeShortBranch)
}

func sessionDisplayLabelWithRegistry(reg *agent.ProviderRegistry, th *Thread, worktreeShortBranch string) (title, tag string) {
	if th == nil {
		return "", ""
	}
	rawTitle := strings.TrimSpace(th.displayTitle())
	shortB := strings.TrimSpace(worktreeShortBranch)
	fullB := strings.TrimSpace(th.Branch)
	tag = shortModelTag(th)

	isBranchDup := rawTitle == "" ||
		strings.EqualFold(rawTitle, shortB) ||
		strings.EqualFold(rawTitle, fullB)
	if th.CustomTitle != "" || !isBranchDup {
		return rawTitle, tag
	}

	displayName := func(p Provider) string {
		if reg != nil {
			if prov, ok := reg.Get(agent.Provider(p)); ok {
				if name := strings.TrimSpace(prov.Descriptor().Name); name != "" {
					return name
				}
			}
		}
		return providerDisplayName(p)
	}

	title = strings.TrimSpace(th.ModelLabel)
	if title == "" {
		if th.Provider == "" {
			title = displayName(ProviderClaude)
		} else {
			title = displayName(th.Provider)
		}
	}
	if tag != "" && strings.Contains(strings.ToLower(title), strings.ToLower(tag)) {
		tag = ""
	}
	return title, tag
}

func latestSessionPR(th *Thread) *PRBadge {
	for _, msg := range slices.Backward(th.Messages) {
		if msg != nil && msg.CreatedPR != nil && msg.CreatedPR.Number != "" && msg.CreatedPR.URL != "" {
			return msg.CreatedPR
		}
	}
	return nil
}

func (a *App) renderSidebarPR(pal components.Palette, keyPrefix string, th *Thread, pr *PRBadge) {
	if pr == nil {
		return
	}
	ref := "#" + pr.Number
	ui.ButtonBase().Key(keyPrefix+"pr-"+th.ID).
		Label(a.tf("sidebar.openPullRequest", map[string]any{"pr": ref})).
		Style(
			s.Height(18),
			s.Padding(0, 4),
			s.Radius(5),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Cursor(s.CursorPointer),
			s.NoShrink(true),
			s.Hover(s.Background(pal.SurfaceHover)),
			components.HoverTransition,
		).
		OnClick(func() { a.openExternalURL(pr.URL) }).
		Children(func() {
			ui.Text(ref).Style(s.FontSize(10), s.FontFeatures(components.TabularNums), s.TextColor(pal.Link), s.SingleLine(true))
		})
	ui.DynamicOn(func() string {
		a.sig.prRev.Get()
		return prStatusKey(a.prs.entries[pr.URL])
	}, func(key string) {
		a.renderPRStatus(pal, keyPrefix, th, pr, key)
	})
}

func (a *App) renderSessionRow(pal components.Palette, keyPrefix string, th *Thread, shared func() bool, worktreeShortBranch string, active, showQuickRemove bool) {
	padV := float32(6)
	if a.CompactDensity {
		padV = 4
	}
	type sessionLabel struct{ title, tag string }
	label := ui.NewMemo(func() sessionLabel {
		trackRev(&th.sessionRev)
		title, tag := a.sessionDisplayLabel(th, worktreeShortBranch)
		return sessionLabel{title, tag}
	})
	flatRepoSubtitle := ""
	if keyPrefix == "flat-" && a.effectiveProjectFilterID() == "" {
		if repo := a.repoByID(th.RepoID); repo != nil {
			flatRepoSubtitle = strings.TrimSpace(repo.Name)
		}
	}
	wrapAttrs := []s.Attr{
		s.Width(s.Fill),
		s.Padding(padV, 8),
		s.Radius(8),
		s.Gap(6),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.BorderWidth(1),
		s.Cursor(s.CursorPointer),
		components.HoverTransition,
	}
	if active {
		wrapAttrs = append(wrapAttrs,
			s.Background(pal.Surface),
			s.BorderColor(pal.BorderSubtle),
			s.Shadow(s.BoxShadow{Y: 1, Blur: 2, Color: pal.ShadowSoft}),
		)
	} else {
		wrapAttrs = append(wrapAttrs,
			s.BorderColor(s.Transparent),
			s.Hover(s.Background(pal.SurfaceHover)),
		)
	}
	rowLabel := func() string {
		displayTitle := label.Get().title
		if th.watchUnread() {
			return a.tf("sidebar.unreadSession", map[string]any{"title": displayTitle})
		}
		return displayTitle
	}
	// Keep OnClick on the outer ui.Row (without RoleButton) so the full pill card—
	// including vertical/horizontal padding and the trailing model tag—selects the
	// session while PR, pin and remove buttons handle their own clicks without bubbling.
	wrap := ui.Row().Key(keyPrefix + th.ID).Group().Label(rowLabel).Focusable().Style(wrapAttrs...).OnClick(func() {
		a.selectThread(th.ID)
		a.Sync()
		a.revealThreadQuestion(th, "")
	})
	wrap.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerPress && ev.Button == 1 {
			a.openSessionMenu(th.ID, wrap.Bounds())
		}
	})
	wrap.Children(func() {
		ui.Row().Key(keyPrefix+"sel-"+th.ID).Style(
			s.Grow(1),
			s.MinWidth(0),
			s.Gap(8),
			s.Align(s.Center),
			s.Justify(s.Start),
		).Children(func() {
			ui.Dynamic(func() {
				ui.Box().Style(s.Width(18), s.Height(18), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
					if th.watchStatus() == StatusRunning {
						ui.Spinner().Style(s.FontSize(13), s.TextColor(pal.IconMuted))
					} else {
						a.renderProviderIcon(th.Provider, 15, pal)
					}
				})
			})
			if flatRepoSubtitle != "" {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
						ui.Text(func() string { return label.Get().title }).Style(
							s.FontSize(12.5),
							s.Dynamic(func() s.Attr {
								if active || th.watchUnread() {
									return s.Of(s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
								}
								return s.Of(s.FontWeight(components.WeightRegular), s.TextColor(pal.TextSecondary))
							}),
							s.SingleLine(true), s.Grow(1), s.MinWidth(0),
						)
						ui.Show(th.watchUnread, func() {
							ui.Box().Style(s.Width(6), s.Height(6), s.Radius(components.RadiusPill), s.Background(pal.Unread), s.NoShrink(true))
						})
					})
					ui.Text(flatRepoSubtitle).Style(
						s.FontSize(10.5),
						s.TextColor(pal.TextMuted),
						s.Opacity(0.75),
						s.SingleLine(true),
					)
				})
			} else {
				ui.Text(func() string { return label.Get().title }).Style(
					s.FontSize(12.5),
					s.Dynamic(func() s.Attr {
						if active || th.watchUnread() {
							return s.Of(s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
						}
						return s.Of(s.FontWeight(components.WeightRegular), s.TextColor(pal.TextSecondary))
					}),
					s.SingleLine(true), s.Grow(1), s.MinWidth(0),
				)
				ui.Show(th.watchUnread, func() {
					ui.Box().Style(s.Width(6), s.Height(6), s.Radius(components.RadiusPill), s.Background(pal.Unread), s.NoShrink(true))
				})
			}
		})

		ui.Row().Style(s.Gap(3), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			latestPR := ui.NewMemo(func() *PRBadge {
				a.sig.prRev.Get()
				trackRev(&th.sessionRev)
				if shared != nil && shared() {
					return nil
				}
				return a.currentPR(th)
			})
			ui.DynamicOn(latestPR.Get, func(pr *PRBadge) {
				a.renderSidebarPR(pal, keyPrefix, th, pr)
			})
			ui.Dynamic(func() {
				trackRev(&th.turnRev)
				_ = a.sig.chatRev.Get()
				if n := th.pendingAsyncQuestions(); n > 0 {
					hint := a.tf("chat.pendingQuestions", map[string]any{"count": n})
					ui.Row().Label(hint).Tooltip(hint).Style(s.Gap(3), s.Align(s.Center), s.Padding(2, 6), s.Radius(components.RadiusPill), s.Background(pal.WarningBg)).Children(func() {
						ui.Icon(icons.listChecks).Style(s.FontSize(11), s.TextColor(pal.Warning))
						ui.Text(fmt.Sprint(n)).Style(s.FontSize(11), s.TextColor(pal.Warning))
					})
				}
			})
			// Give the title and PR link priority in a narrow sidebar.
			ui.Show(func() bool {
				trackRev(&th.turnRev)
				_ = a.sig.chatRev.Get()
				return th.pendingAsyncQuestions() == 0 && label.Get().tag != "" && (latestPR.Get() == nil || a.sig.sidebarWidth.Get() >= defaultSidebarWidth)
			}, func() {
				ui.Text(func() string { return label.Get().tag }).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(10), s.TextColor(pal.TextMuted), s.Opacity(0.72), s.SingleLine(true))
			})

			pinLabelKey := "sidebar.pinSession"
			pinCol := pal.IconMuted
			if th.Pinned {
				pinLabelKey = "sidebar.unpinSession"
				pinCol = pal.Text
			}
			pinBtn := ui.ButtonBase().Key(keyPrefix+"pin-"+th.ID).
				Label(func() string { return a.tf(pinLabelKey, map[string]any{"title": label.Get().title}) }).
				Style(
					s.Width(20),
					s.Height(20),
					s.Radius(5),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Cursor(s.CursorPointer),
					s.Opacity(0),
					s.GroupHover(s.Opacity(1)),
					s.Hover(s.Opacity(1), s.Background(pal.SurfaceActive)),
					components.PressScale(0.92),
					ui.Animate(&ui.Transition{Animation: components.AnimFast, Colors: true, Opacity: true, Pose: true}),
				).
				OnClick(func() {
					a.togglePinThread(th.ID)
				})
			pinBtn.Children(func() {
				ui.Icon(icons.pin).Style(s.FontSize(13), s.TextColor(pinCol))
			})

			if showQuickRemove {
				rmKey := keyPrefix + "rm-" + th.ID
				rmArmed := a.isConfirmArmed(rmKey)
				rmAttrs := []s.Attr{
					s.Radius(5),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Cursor(s.CursorPointer),
					components.PressScale(0.92),
					ui.Animate(&ui.Transition{Animation: components.AnimSpring, Colors: true, Opacity: true, Pose: true}),
				}
				if rmArmed {
					rmAttrs = append(rmAttrs, s.Padding(2, 6), s.Background(pal.Danger), s.Opacity(1))
				} else {
					rmAttrs = append(rmAttrs, s.Width(20), s.Height(20), s.Opacity(0), s.GroupHover(s.Opacity(1)), s.Hover(s.Opacity(1), s.Background(pal.SurfaceActive)))
				}
				rmBtn := ui.ButtonBase().Key(rmKey).
					Label(func() string { return a.tf("sidebar.removeSession", map[string]any{"title": label.Get().title}) }).
					Style(rmAttrs...).
					OnClick(func() {
						if rmArmed {
							a.clearConfirm(rmKey)
							a.deleteSessionOnly(th.ID)
							a.Sync()
						} else {
							a.armConfirm(rmKey)
						}
					})
				rmBtn.Children(func() {
					if rmArmed {
						ui.Text(a.t("common.confirmRemove")).Style(s.FontSize(10), s.FontWeight(components.WeightMedium), s.TextColor(pal.DangerText), s.SingleLine(true))
					} else {
						ui.Icon(icons.closeX).Style(s.FontSize(13.5), s.TextColor(pal.IconMuted))
					}
				})
			}
		})
	})
}
