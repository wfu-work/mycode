package mycodeui

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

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
	icon := icons.chevronsIn
	if collapsed {
		icon = icons.chevronsOut
	}
	components.IconButton(pal, label, icon, false).Key(key).Tooltip(label).
		Style(s.Width(18), s.Height(18), s.Radius(5)).OnClick(onClick)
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
		// Unified Orca-style 40px top titlebar strip.
		ui.Row().DragWindow().Style(
			s.Height(func() s.Length { return s.Px(max(float32(40), bar.Get().Height)) }),
			s.Padding(func() s.Edges {
				padL := float32(12)
				if l := bar.Get().Left; l > 0 {
					padL = l + 8
				}
				return s.Pad(0, 8, 0, padL)
			}),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(6),
			s.NoShrink(true),
		).Children(func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Show(func() bool { return bar.Get().Left == 0 }, func() {
					ui.Image(icons.logo).Style(s.Width(20), s.Height(20), s.NoShrink(true))
				})
				ui.Dynamic(func() {
					a.sig.sidebarRev.Get()
					appName := "MyCode"
					if th := a.pluginPatchEngine().ThemeOverride(); th != nil && strings.TrimSpace(th.AppName) != "" {
						appName = strings.TrimSpace(th.AppName)
					}
					ui.Text(appName).Style(s.FontSize(14), s.FontWeight(components.WeightMedium), s.LetterSpacing(components.TrackingHeading), s.TextColor(pal.Text), s.SingleLine(true))
				})
				components.IconButton(pal, a.t("tab.toggleSidebarLabel"), icons.panelLeft, false).OnClick(func() {
					a.SidebarHidden = true
					a.markScreen()
				})
			})
			ui.Dynamic(func() {
				a.sig.sidebarRev.Get()
				a.sig.tabsRev.Get()
				ui.Row().Style(s.Gap(2), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					canBack := a.canNavBack()
					backAttrs := []s.Attr{
						s.Width(24),
						s.Height(24),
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
						ui.Icon(icons.arrowLeft).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
					})

					canFwd := a.canNavForward()
					fwdAttrs := []s.Attr{
						s.Width(24),
						s.Height(24),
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
						ui.Icon(icons.arrowRight).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
					})
				})
			})
		})

		// Compact workspace actions (+ Repo / + New) + Search + Status Filter.
		// Kept retained so typing in SearchInput never resets focus or caret.
		ui.Column().Style(s.Padding(10, 12, 12, 12), s.Gap(8), s.NoShrink(true)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(6)).Children(func() {
				components.GhostButton(pal, a.t("sidebar.addRepo"), nil, pal.TextMuted, false).OnClick(func() {
					a.addLocalRepoDialog()
					a.Sync()
				})
				components.SecondaryButton(pal, a.t("sidebar.new"), icons.plus).OnClick(func() {
					a.openBlankTab(a.focusedPane())
					a.Sync()
				})
			})
			components.SearchInput(pal, a.sig.searchQuery, a.t("sidebar.searchPlaceholder"), icons.search)
			components.Segmented(pal, a.sig.statusFilter, true,
				a.t("sidebar.filterAll"),
				a.t("sidebar.filterWaiting"),
				a.t("sidebar.filterRunning"),
			)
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
		}).EstimatedRowHeight(32).Style(s.Grow(1), s.Width(s.Fill), s.Padding(0, 8, 12, 8)).Key("sidebar-list")

		ui.Dynamic(func() {
			a.sig.sidebarRev.Get()
			a.sig.overlayRev.Get()
			a.sig.settingsRev.Get()
			a.renderSidebarUpdatePill(pal)
			a.renderSidebarAgentUpdatePill(pal)
		})

		ui.Row().Style(
			s.Padding(10, 12),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(8),
			s.NoShrink(true),
		).Children(func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Dynamic(func() {
					a.sig.sidebarRev.Get()
					ui.Box().Style(s.Width(6), s.Height(6), s.Radius(components.RadiusPill), s.Background(pal.Success), s.NoShrink(true))
					footLbl := "mygo · native"
					if port := a.hookPortLabel(); port != "" {
						footLbl = a.tf("sidebar.hookLive", map[string]any{"port": port})
					}
					if th := a.pluginPatchEngine().ThemeOverride(); th != nil && strings.TrimSpace(th.FooterText) != "" {
						footLbl = strings.TrimSpace(th.FooterText)
					}
					ui.Text(footLbl).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
				})
			})
			ui.Row().Style(s.Gap(2), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Dynamic(func() {
					a.sig.sidebarRev.Get()
					a.renderPluginSlotInline(pal, sdui.SlotSidebarFooterWidgets, "sidebar-footer", a.ActiveThreadID)
					if a.Runner == nil {
						components.GhostButton(pal, a.t("sidebar.simulateHook"), nil, pal.TextMuted, false).OnClick(func() {
							a.simulateBackgroundHook()
							a.Sync()
						})
					}
				})
				// Keep the popover anchor mounted when sidebar state refreshes.
				a.renderQuotaPopover(pal)
				components.IconButton(pal, a.t("settings.title"), icons.settings, false).OnClick(func() {
					a.OpenSettings()
					a.Sync()
				})
			})
		})
	})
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
			if id == "Projects" && q == "" && count != 0 {
				beforeAdd = func() {
					collapsed := folded || !slices.ContainsFunc(a.Repos, func(repo Repo) bool {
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
					ui.Text(a.t(emptyKey)).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.Opacity(0.85), s.Padding(2, 6, 2, 10))
				}
			}
			gap := float32(5)
			if id == "Projects" {
				gap = 6
			}
			if id == "Pinned" {
				ui.Column().Style(s.Width(s.Fill), s.Gap(gap)).Children(header)
			} else {
				ui.Box().Style(s.Width(s.Fill), s.Padding(14, 0, 0, 0)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Padding(12, 0, 0, 0), s.BorderColor(pal.BorderSubtle), s.BorderWidth(1, 0, 0, 0), s.Gap(gap)).Children(header)
				})
			}
		})
		return !folded && count > 0
	}
	sessions := func(prefix string, threads []*Thread) {
		for i, th := range threads {
			add(prefix+th.ID, func() {
				top := float32(2)
				if i == 0 {
					top = 5
				}
				branch := ""
				if prefix == "pin-" {
					branch = th.shortBranch()
				}
				ui.Box().Style(s.Width(s.Fill), s.Padding(top, 0, 0, 4)).Children(func() {
					a.renderSessionRow(pal, prefix, th, nil, branch, th.ID == activeID, th.isQuickChat())
				})
			})
		}
	}
	if section("Pinned", len(pinned), pinned, &a.PinnedSectionCollapsed, "sidebar.emptyPinned", "", nil) {
		sessions("pin-", pinned)
	}
	if section("Projects", len(a.Repos), projectThreads, &a.ProjectsSectionCollapsed, "sidebar.emptyReposTitle", a.t("sidebar.addRepoTitle"), func() {
		a.addLocalRepoDialog()
		a.Sync()
	}) {
		if a.RepoCollapsed == nil {
			a.RepoCollapsed = map[string]bool{}
		}
		if a.WorktreeCardCollapsed == nil {
			a.WorktreeCardCollapsed = map[string]bool{}
		}
		for _, repo := range a.Repos {
			project := byRepo[repo.ID]
			groups := a.groupThreadsByWorktree(repo, project.matched, activeID)
			active := slices.ContainsFunc(groups, func(g *worktreeGroup) bool { return g.containsActive })
			collapsed := q == "" && a.RepoCollapsed[repo.ID]
			add("repo-"+repo.ID, func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(6, 0, 0, 4), s.Gap(2)).Children(func() {
					a.renderRepoHeader(pal, repo, project, len(groups), active, collapsed, q != "")
					if !collapsed && len(groups) == 0 {
						emptyKey := "sidebar.noMatches"
						if q == "" && statusFilter == 0 {
							if repo.NonGit {
								emptyKey = "sidebar.emptyFolderSessions"
							} else {
								emptyKey = "sidebar.emptyWorktrees"
							}
						}
						ui.Box().Key("repo-empty-wrap-"+repo.ID).Style(
							s.Width(s.Fill),
							s.Padding(1, 0, 2, 11),
							components.DisclosureTransition,
						).Children(func() {
							ui.Box().Key("repo-empty-"+repo.ID).Style(
								s.Width(s.Fill),
								s.Padding(3, 6, 3, 10),
								s.BorderColor(pal.BorderSubtle),
								s.BorderWidth(0, 0, 0, 1),
							).Children(func() {
								ui.Text(a.t(emptyKey)).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.Opacity(0.85))
							})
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
					sidebarRail(pal, 15, 3, i == 0, last && folded, active, func() {
						a.renderWorktreeHeader(pal, g, activeID, q != "", folded)
					})
				})
				if folded {
					continue
				}
				for j, th := range g.threads {
					add("sess-"+th.ID, func() {
						end := j == len(g.threads)-1
						sidebarRail(pal, 15, 0, false, last && end, active, func() {
							sidebarRail(pal, 10, 2, j == 0, end, g.containsActive, func() {
								a.renderSessionRow(pal, "sess-", th, func() bool { return a.prs.worktrees[threadWorktreeKey(th)] != nil }, g.shortBranch, th.ID == activeID, g.isMainRepo || len(g.threads) > 1)
							})
						})
					})
				}
			}
		}
	}
	if section("Chats", len(quick), quick, &a.ChatsSectionCollapsed, "sidebar.emptyChats", a.t("sidebar.newQuickChat"), func() {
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
			s.Padding(3, 4),
			s.Gap(5),
			s.Align(s.Center),
			s.Justify(s.Start),
		).Children(func() {
			components.AnimatedChevron(icons.chevronR, !repoCollapsed, 10, pal.TextMuted)
			folderCol := pal.TextSecondary
			if repoContainsActive {
				folderCol = pal.Text
			}
			a.renderRepoAvatar(repo, folderCol)
			ui.Show(repoUnread, func() {
				ui.Box().Style(s.Width(8), s.Height(8), s.Radius(components.RadiusPill), s.Background(pal.Unread), s.NoShrink(true))
			})
			ui.Text(repo.Name).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
		})
		ui.Row().Style(s.Gap(2), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			a.renderRepoMenuButton(pal, repo, repoHdr)
			refBtn := ui.ButtonBase().Key("sync-repo-"+repo.ID).
				Label(a.tf("sidebar.syncRepo", map[string]any{"name": repo.Name})).
				Style(
					s.Width(18),
					s.Height(18),
					s.Radius(5),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Cursor(s.CursorPointer),
					s.Opacity(0),
					s.GroupHover(s.Opacity(1)),
					s.Hover(s.Opacity(1), s.Background(pal.SurfaceActive)),
					components.PressScale(0.9),
					ui.Animate(&ui.Transition{Animation: components.AnimFast, Colors: true, Opacity: true, Pose: true}),
				).
				OnClick(func() {
					a.refreshRepoWorktrees(repo)
					a.markSidebar()
				})
			refBtn.Children(func() {
				ui.Icon(icons.refresh).Style(s.FontSize(10), s.TextColor(pal.TextMuted))
			})

			rmKey := "rm-repo-" + repo.ID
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
				rmAttrs = append(rmAttrs, s.Width(18), s.Height(18), s.Opacity(0), s.GroupHover(s.Opacity(1)), s.Hover(s.Opacity(1), s.Background(pal.SurfaceActive)))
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
					ui.Icon(icons.closeX).Style(s.FontSize(10), s.TextColor(pal.TextMuted))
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
					s.Width(18),
					s.Height(18),
					s.Radius(5),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Cursor(s.CursorPointer),
					s.Hover(s.Background(pal.SurfaceActive)),
					components.PressScale(0.9),
					components.HoverTransition,
				).
				OnClick(func() {
					a.openNewWorktreeModal(repo)
					a.markOverlays()
				})
			addWtBtn.Children(func() {
				ui.Icon(icons.plus).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
			})

			ui.Textf("%d", groupCount).Style(s.FontSize(11), s.FontFeatures(components.TabularNums), s.TextColor(pal.TextMuted), s.SingleLine(true), s.Padding(0, 2))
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
	row := ui.Row().Key("sec-hdr-"+id).Style(
		s.Width(s.Fill),
		s.Padding(1, 2, 1, 0),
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
			s.Padding(3, 4),
			s.Radius(6),
			s.Gap(5),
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
				s.FontWeight(components.WeightMedium),
				s.TextColor(pal.TextMuted),
				s.SingleLine(true),
			)
			if hasUnread != nil {
				ui.Show(hasUnread, func() {
					ui.Box().Style(s.Width(8), s.Height(8), s.Radius(components.RadiusPill), s.Background(pal.Unread), s.NoShrink(true))
				})
			}
			ui.Box().Style(
				s.Padding(0, 5),
				s.Radius(components.RadiusPill),
				s.Background(pal.SurfaceMuted),
				s.BorderWidth(1),
				s.BorderColor(pal.Border),
				s.NoShrink(true),
			).Children(func() {
				ui.Textf("%d", count).Style(
					s.FontSize(10),
					s.FontFeatures(components.TabularNums),
					s.TextColor(pal.TextMuted),
					s.SingleLine(true),
				)
			})
			ui.Box().Style(s.Opacity(0.65), s.NoShrink(true)).Children(func() {
				components.AnimatedChevron(icons.chevronR, !collapsed, 8.5, pal.TextMuted)
			})
		})

		if beforeAdd != nil {
			beforeAdd()
		}
		if onAdd != nil && addLabel != "" {
			addBtn := ui.ButtonBase().Key("sec-add-"+id).Label(addLabel).Style(
				s.Width(18),
				s.Height(18),
				s.Radius(5),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.Cursor(s.CursorPointer),
				s.NoShrink(true),
				s.Hover(s.Background(pal.SurfaceActive)),
				components.PressScale(0.9),
				components.HoverTransition,
			).OnClick(func() {
				onAdd()
			})
			addBtn.Children(func() {
				ui.Icon(icons.plus).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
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
			foldBtn := ui.ButtonBase().Key("wt-fold-"+g.key).
				Label(foldLabel).
				Style(
					s.Width(16),
					s.Height(16),
					s.Radius(5),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Cursor(s.CursorPointer),
					s.NoShrink(true),
					s.Hover(s.Background(pal.SurfaceActive)),
					components.PressScale(0.9),
					components.HoverTransition,
				).
				OnClick(toggleSessions)
			foldBtn.Children(func() {
				components.AnimatedChevron(icons.chevronR, !cardCollapsed, 9.5, pal.TextMuted)
			})

			ui.Row().Key("wt-hdr-"+g.key).Style(
				s.Grow(1),
				s.MinWidth(0),
				s.Padding(2, 2),
				s.Gap(5),
				s.Align(s.Center),
				s.Justify(s.Start),
			).Children(func() {
				branchCol := pal.TextMuted
				if g.containsActive {
					branchCol = pal.Text
				}
				rowIcon := icons.branch
				if g.isMainRepo {
					rowIcon = icons.folder
				}
				ui.DynamicOn(a.watchOverlap(target, "").Get, func(warning string) {
					if warning != "" {
						ui.Icon(icons.alertCircle).Tooltip(warning).Style(s.FontSize(12), s.TextColor(pal.Warning))
					} else {
						ui.Icon(rowIcon).Style(s.FontSize(12), s.TextColor(branchCol))
					}
				})
				ui.Show(unread, func() {
					ui.Box().Style(s.Width(8), s.Height(8), s.Radius(components.RadiusPill), s.Background(pal.Unread), s.NoShrink(true))
				})
				ui.Text(g.shortBranch).Style(
					s.FontSize(12),
					s.Dynamic(func() s.Attr {
						if g.containsActive || unread.Get() {
							return s.Of(s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
						}
						return s.Of(s.FontWeight(components.WeightRegular), s.TextColor(pal.TextSecondary))
					}),
					s.SingleLine(true), s.Grow(1), s.MinWidth(0),
				)
				if g.isMainRepo {
					badgeLbl := a.t("sidebar.mainRepoBadge")
					if g.repo.isMultiRepo() {
						badgeLbl = a.tf("sidebar.multiRepoBadge", map[string]any{"count": len(g.repo.SubRepos)})
					} else if g.repo.NonGit {
						badgeLbl = a.t("sidebar.folderBadge")
					}
					components.Badge(pal.SurfaceMuted, pal.TextMuted, badgeLbl)
				}
			})

			ui.Row().Style(s.Gap(3), s.Align(s.Center), s.NoShrink(true)).Children(func() {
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
					ui.Row().Style(s.Gap(3), s.Align(s.Center), s.Padding(1, 5), s.Radius(components.RadiusPill), s.Background(pal.SurfaceMuted)).Children(func() {
						ui.Dynamic(func() { a.renderAggregateStatusIcon(pal, g.threads) })
						ui.Textf("%d", len(g.threads)).Style(s.FontSize(10), s.FontFeatures(components.TabularNums), s.TextColor(pal.TextMuted), s.SingleLine(true))
					})
				}
				ui.Dynamic(func() {
					// Sessions in one worktree share the same changes.
					for _, th := range g.threads {
						trackRev(&th.filesRev)
						added, deleted := th.diffStats()
						if added == 0 && deleted == 0 {
							continue
						}
						ui.Textf("+%d", added).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(10), s.FontFeatures(components.TabularNums), s.TextColor(pal.Success), s.SingleLine(true))
						if deleted > 0 {
							ui.Textf("-%d", deleted).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(10), s.FontFeatures(components.TabularNums), s.TextColor(pal.Danger), s.SingleLine(true))
						}
						break
					}
				})
				// Main repository checkouts must never show a destructive Delete Worktree button.
				if !g.isMainRepo {
					delBtn := ui.ButtonBase().Key("wt-del-"+g.key).
						Label(a.tf("sidebar.deleteWorktreeAction", map[string]any{"branch": g.shortBranch})).
						Style(
							s.Width(18),
							s.Height(18),
							s.Radius(5),
							s.Align(s.Center),
							s.Justify(s.Center),
							s.Cursor(s.CursorPointer),
							s.Opacity(0),
							s.GroupHover(s.Opacity(1)),
							s.Hover(s.Opacity(1), s.Background(pal.SurfaceActive)),
							components.PressScale(0.9),
							ui.Animate(&ui.Transition{Animation: components.AnimFast, Colors: true, Opacity: true, Pose: true}),
						).
						OnClick(func() {
							if len(g.threads) > 0 {
								a.requestDeleteWorktree(g.threads[0])
								a.markOverlays()
							}
						})
					delBtn.Children(func() {
						ui.Icon(icons.trash).Style(s.FontSize(10), s.TextColor(pal.TextMuted))
					})
				}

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
					sidebarDisclosureButton(pal, "wt-disclosure-"+g.key, label, cardCollapsed, toggleSessions)
				}

				addLabel := a.tf("sidebar.newSessionInWorktree", map[string]any{"branch": g.shortBranch})
				if g.isMainRepo {
					addLabel = a.tf("sidebar.newSessionInMainRepo", map[string]any{"name": g.repo.Name})
				}
				addBtn := ui.ButtonBase().Key("wt-add-"+g.key).
					Label(addLabel).
					Style(
						s.Width(18),
						s.Height(18),
						s.Radius(5),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.Cursor(s.CursorPointer),
						s.Opacity(0.45),
						s.GroupHover(s.Opacity(1)),
						s.Hover(s.Opacity(1), s.Background(pal.SurfaceActive)),
						components.PressScale(0.9),
						ui.Animate(&ui.Transition{Animation: components.AnimFast, Colors: true, Opacity: true, Pose: true}),
					).
					OnClick(func() {
						a.openNewSessionInWorktree(g)
					})
				addBtn.Children(func() {
					ui.Icon(icons.plus).Style(s.FontSize(10), s.TextColor(pal.TextMuted))
				})
			})
		})
	})
}

func (a *App) renderAggregateStatusIcon(pal components.Palette, threads []*Thread) {
	hasWaiting := false
	hasRunning := false
	for _, th := range threads {
		switch th.watchStatus() {
		case StatusWaiting:
			hasWaiting = true
		case StatusRunning:
			hasRunning = true
		}
	}
	switch {
	case hasWaiting:
		ui.Box().Style(s.Width(7), s.Height(7), s.Radius(components.RadiusPill), s.Background(pal.Warning))
	case hasRunning:
		ui.Spinner().Style(s.FontSize(11), s.TextColor(pal.TextMuted))
	default:
		ui.Icon(icons.check).Style(s.FontSize(11), s.TextColor(pal.Success))
	}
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
	padV := float32(5)
	if a.CompactDensity {
		padV = 3
	}
	type sessionLabel struct{ title, tag string }
	label := ui.NewMemo(func() sessionLabel {
		trackRev(&th.sessionRev)
		title, tag := a.sessionDisplayLabel(th, worktreeShortBranch)
		return sessionLabel{title, tag}
	})
	wrapAttrs := []s.Attr{
		s.Width(s.Fill),
		s.Padding(padV, 6),
		s.Radius(7),
		s.Gap(5),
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
			s.Gap(6),
			s.Align(s.Center),
			s.Justify(s.Start),
		).Children(func() {
			ui.Dynamic(func() {
				status := th.watchStatus()
				unread := th.watchUnread()
				switch status {
				case StatusWaiting:
					ui.Box().Style(s.Width(6), s.Height(6), s.Radius(components.RadiusPill), s.Background(pal.Warning), s.NoShrink(true))
					if unread {
						ui.Box().Style(s.Width(8), s.Height(8), s.Radius(components.RadiusPill), s.Background(pal.Unread), s.NoShrink(true))
					}
				case StatusRunning:
					ui.Spinner().Style(s.FontSize(10), s.TextColor(pal.TextMuted))
					if unread {
						ui.Box().Style(s.Width(8), s.Height(8), s.Radius(components.RadiusPill), s.Background(pal.Unread), s.NoShrink(true))
					}
				default:
					if unread {
						ui.Box().Style(s.Width(8), s.Height(8), s.Radius(components.RadiusPill), s.Background(pal.Unread), s.NoShrink(true))
					} else {
						ui.Icon(icons.check).Style(s.FontSize(10), s.TextColor(pal.Success))
					}
				}
			})
			a.renderProviderIcon(th.Provider, 13, pal)
			ui.Text(func() string { return label.Get().title }).Style(
				s.FontSize(12),
				s.Dynamic(func() s.Attr {
					if active || th.watchUnread() {
						return s.Of(s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
					}
					return s.Of(s.FontWeight(components.WeightRegular), s.TextColor(pal.TextSecondary))
				}),
				s.SingleLine(true), s.Grow(1), s.MinWidth(0),
			)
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
				if n := th.pendingAsyncQuestions(); n > 0 && th.watchStatus() != StatusWaiting {
					hint := a.tf("chat.pendingQuestions", map[string]any{"count": n})
					ui.Row().Label(hint).Tooltip(hint).Style(s.Gap(3), s.Align(s.Center), s.Padding(2, 6), s.Radius(components.RadiusPill), s.Background(pal.WarningBg)).Children(func() {
						ui.Icon(icons.listChecks).Style(s.FontSize(11), s.TextColor(pal.Warning))
						ui.Text(fmt.Sprint(n)).Style(s.FontSize(11), s.TextColor(pal.Warning))
					})
				}
			})
			ui.Show(func() bool { return th.watchStatus() == StatusWaiting }, func() {
				components.Badge(pal.WarningBg, pal.Warning, a.t("sidebar.badgeWaiting"))
			}, func() {
				// Give the title and PR link priority in a narrow sidebar.
				ui.Show(func() bool {
					trackRev(&th.turnRev)
					_ = a.sig.chatRev.Get()
					return th.pendingAsyncQuestions() == 0 && label.Get().tag != "" && (latestPR.Get() == nil || a.sig.sidebarWidth.Get() >= defaultSidebarWidth)
				}, func() {
					ui.Text(func() string { return label.Get().tag }).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(10), s.TextColor(pal.TextMuted), s.SingleLine(true))
				})
			})

			pinLabelKey := "sidebar.pinSession"
			pinCol := pal.TextMuted
			pinAttrs := []s.Attr{
				s.Width(18),
				s.Height(18),
				s.Radius(5),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.Cursor(s.CursorPointer),
				components.PressScale(0.9),
				ui.Animate(&ui.Transition{Animation: components.AnimFast, Colors: true, Opacity: true, Pose: true}),
			}
			if th.Pinned {
				pinLabelKey = "sidebar.unpinSession"
				pinCol = pal.TextSecondary
				pinAttrs = append(pinAttrs, s.Opacity(1), s.Hover(s.Background(pal.SurfaceHover)))
			} else {
				pinAttrs = append(pinAttrs, s.Opacity(0), s.GroupHover(s.Opacity(1)), s.Hover(s.Opacity(1), s.Background(pal.SurfaceHover)))
			}
			pinBtn := ui.ButtonBase().Key(keyPrefix + "pin-" + th.ID).
				Label(func() string { return a.tf(pinLabelKey, map[string]any{"title": label.Get().title}) }).
				Style(pinAttrs...).
				OnClick(func() {
					a.togglePinThread(th.ID)
				})
			pinBtn.Children(func() {
				ui.Icon(icons.pin).Style(s.FontSize(10), s.TextColor(pinCol))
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
					rmAttrs = append(rmAttrs, s.Width(18), s.Height(18), s.Opacity(0), s.GroupHover(s.Opacity(1)), s.Hover(s.Opacity(1), s.Background(pal.SurfaceHover)))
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
						ui.Icon(icons.closeX).Style(s.FontSize(10), s.TextColor(pal.TextMuted))
					}
				})
			}
		})
	})
}
