package mycodeui

import (
	"fmt"
	"slices"
	"strings"

	"mycode/internal/agent"
	"mycode/internal/components"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Use one scroll window for all levels. Even a single worktree can have
// hundreds of sessions. Fresh draw functions let MyGo refresh a visible row
// when its thread changes in place while keeping the same scroll anchor.
type sidebarRow struct {
	key  string
	draw func()
}

type sidebarProject struct {
	matched []*Thread
}

func (a *App) sidebarRows(pal components.Palette) []sidebarRow {
	a.sig.sidebarRev.Get()
	a.sig.showPluginCenter.Get()
	a.ensureWorkflowSignals().open.Get()
	q := strings.ToLower(strings.TrimSpace(a.sig.searchQuery.Get()))
	statusFilter := a.sig.statusFilter.Get()
	activeID := ""
	if !a.isPluginCenterActive() && !a.isWorkflowPageActive() {
		if tab := a.activeTab(); tab != nil {
			activeID = tab.ThreadID
		}
	}

	var pinned, quick []*Thread
	byPluginGroup := make(map[string][]*Thread)
	projectsCollapsed := q == "" && a.ProjectsSectionCollapsed
	byRepo := make(map[string]*sidebarProject, len(a.Repos))
	for _, repo := range a.Repos {
		byRepo[repo.ID] = &sidebarProject{}
	}
	for _, th := range a.Threads {
		if th == nil || th.HiddenFromSidebar {
			continue
		}
		project := byRepo[th.RepoID]
		if !threadMatchesSidebarFilter(th, statusFilter, q) {
			continue
		}
		if th.Pinned {
			pinned = append(pinned, th)
			if !projectsCollapsed && project != nil && th.SidebarGroup == "" {
				project.matched = append(project.matched, th)
			}
			continue
		}
		if grp := strings.TrimSpace(th.SidebarGroup); grp != "" {
			byPluginGroup[grp] = append(byPluginGroup[grp], th)
			continue
		}
		if th.isQuickChat() {
			quick = append(quick, th)
		}
		if !projectsCollapsed && project != nil {
			project.matched = append(project.matched, th)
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
			header := func() {
				secLabel := a.pluginPatchEngine().Rename("v1:sidebar:sections", strings.ToLower(id), a.lang(), a.t("sidebar.section"+id))
				a.renderSidebarSectionHeader(pal, strings.ToLower(id), secLabel, a.t("sidebar.toggle"+id+"Section"), sectionBadge(count, folded), hasUnread, addLabel, onAdd, func() {
					*collapsed = !*collapsed
					a.markSidebar()
				}, nil)
				if !folded && count == 0 {
					if q != "" || statusFilter != 0 {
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
					a.renderSessionRow(pal, prefix, th, nil, branch, th.ID == activeID, true, "")
				})
			})
		}
	}
	if len(pinned) > 0 && section("Pinned", len(pinned), pinned, &a.PinnedSectionCollapsed, "sidebar.emptyPinned", "", nil) {
		sessions("pin-", pinned)
	}
	// MyGo compares the whole row, including callbacks. A fresh closure here
	// would tear down the popover and its focus on every sidebar refresh.
	showProjects := !a.pluginPatchEngine().IsHidden("v1:sidebar:sections", "projects")
	if showProjects {
		rows = append(rows, sidebarRow{key: projectsHeaderKey})
	}
	if showProjects && !projectsCollapsed && len(a.Repos) > 0 {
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
			sortThreadsNewestFirst(flatThreads)
			if len(flatThreads) == 0 {
				add("projects-flat-empty", func() {
					emptyKey := "sidebar.emptySessionsShort"
					if q != "" || statusFilter != 0 {
						emptyKey = "sidebar.noMatches"
					}
					ui.Text(a.t(emptyKey)).Style(s.FontSize(11.5), s.TextColor(pal.TextMuted), s.Opacity(0.65), s.Padding(4, 8))
				})
			} else {
				now := a.sidebarNow()
				lang := a.lang()
				singleRepoFiltered := a.effectiveProjectFilterID() != ""
				timeGroups := a.groupThreadsByTime(flatThreads, now)
				for gi, grp := range timeGroups {
					g := grp
					collapseKey := "flat:" + g.spec.key
					grpCollapsed := q == "" && a.TimeGroupCollapsed[collapseKey]
					grpUnread := grpCollapsed && slices.ContainsFunc(g.threads, (*Thread).watchUnread)
					add("flat-time-grp-"+g.spec.key, func() {
						a.renderSidebarTimeGroupHeader(pal, "flat", g.spec.key, g.title, g.dateHint, len(g.threads), gi == 0, grpCollapsed, grpUnread, func() {
							if a.TimeGroupCollapsed == nil {
								a.TimeGroupCollapsed = map[string]bool{}
							}
							a.TimeGroupCollapsed[collapseKey] = !a.TimeGroupCollapsed[collapseKey]
							a.markSidebar()
						})
					})
					if grpCollapsed {
						continue
					}
					for i, th := range g.threads {
						t := th
						rowTime := formatSidebarRowTime(lang, g.times[i], now, g.spec.kind, singleRepoFiltered)
						add("flat-"+t.ID, func() {
							ui.Box().Style(s.Width(s.Fill), s.Padding(2, 0, 0, 0)).Children(func() {
								a.renderSessionRow(pal, "flat-", t, nil, t.shortBranch(), t.ID == activeID, true, rowTime)
							})
						})
					}
				}
			}
		} else {
			showRepoTimeGroups := normalizeProjectSort(a.ProjectSort) == ProjectSortRecent
			appendRepoRows := func(repo Repo, project *sidebarProject, firstInGroup bool) {
				threads := project.matched
				if showRepoTimeGroups && len(threads) > 1 {
					threads = slices.Clone(threads)
					sortThreadsNewestFirst(threads)
				}
				active := slices.ContainsFunc(threads, func(th *Thread) bool { return th != nil && th.ID == activeID })
				collapsed := q == "" && a.RepoCollapsed[repo.ID]
				topPad := float32(4)
				if firstInGroup {
					topPad = 2
				}
				add("repo-"+repo.ID, func() {
					ui.Column().Style(s.Width(s.Fill), s.Padding(topPad, 0, 0, 0), s.Gap(2)).Children(func() {
						a.renderRepoHeader(pal, repo, project, activeID, len(threads), active, collapsed)
						if !collapsed && len(threads) == 0 {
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
								components.ExpandPanelTransition,
							).Children(func() {
								ui.Text(a.t(emptyKey)).Style(s.FontSize(11.5), s.TextColor(pal.TextMuted), s.Opacity(0.65), s.SingleLine(true))
								if showQuickAdd {
									addLbl := a.tf("sidebar.newSessionInFolder", map[string]any{"name": repo.Name})
									quickAdd := ui.ButtonBase().Group().Key("repo-empty-add-"+repo.ID).
										Label(addLbl).
										Tooltip(addLbl).
										Style(
											s.Width(22),
											s.Height(22),
											s.Radius(6),
											s.Align(s.Center),
											s.Justify(s.Center),
											s.Cursor(s.CursorPointer),
											s.NoShrink(true),
											s.Hover(s.Background(pal.SurfaceHover), s.Scale(1.05)),
											components.PressScale(0.92),
											components.HoverTransition,
										).
										OnClick(func() {
											a.openBlankTabForRepo(repo)
										})
									quickAdd.Children(func() {
										ui.Icon(icons.plus).Style(s.FontSize(14), s.TextColor(pal.IconMuted), s.GroupHover(s.TextColor(pal.Text)), components.IconHoverAttr(icons.plus))
									})
								}
							})
						}
					})
				})
				if collapsed {
					return
				}
				for j, th := range threads {
					t := th
					end := j == len(threads)-1
					add("sess-"+t.ID, func() {
						sidebarRail(pal, 14, 2, j == 0, end, active, func() {
							a.renderSessionRow(pal, "sess-", t, func() bool { return a.prs.worktrees[threadWorktreeKey(t)] != nil }, t.shortBranch(), t.ID == activeID, true, "")
						})
					})
				}
			}
			if showRepoTimeGroups {
				now := a.sidebarNow()
				repoGroups := a.groupReposByTime(visibleRepos, now)
				for gi, grp := range repoGroups {
					g := grp
					collapseKey := "repo:" + g.spec.key
					grpCollapsed := q == "" && a.TimeGroupCollapsed[collapseKey]
					grpUnread := false
					if grpCollapsed {
						for _, r := range g.repos {
							if proj := byRepo[r.ID]; proj != nil && slices.ContainsFunc(proj.matched, (*Thread).watchUnread) {
								grpUnread = true
								break
							}
						}
					}
					add("repo-time-grp-"+g.spec.key, func() {
						a.renderSidebarTimeGroupHeader(pal, "repo", g.spec.key, g.title, g.dateHint, len(g.repos), gi == 0, grpCollapsed, grpUnread, func() {
							if a.TimeGroupCollapsed == nil {
								a.TimeGroupCollapsed = map[string]bool{}
							}
							a.TimeGroupCollapsed[collapseKey] = !a.TimeGroupCollapsed[collapseKey]
							a.markSidebar()
						})
					})
					if grpCollapsed {
						continue
					}
					for ri, repo := range g.repos {
						appendRepoRows(repo, byRepo[repo.ID], ri == 0)
					}
				}
			} else {
				for _, repo := range visibleRepos {
					appendRepoRows(repo, byRepo[repo.ID], false)
				}
			}
		}
	}
	if section("Chats", len(quick), quick, &a.ChatsSectionCollapsed, "sidebar.emptySessionsShort", a.t("sidebar.newQuickChat"), func() {
		a.openOrReuseBlankTabInMode(a.focusedPane(), NewSessionQuick)
		a.Sync()
	}) {
		sessions("chat-", quick)
	}
	a.appendPluginSidebarSections(pal, byPluginGroup, q, statusFilter, activeID, add)
	return rows
}

const projectsHeaderKey = "sec-Projects"

// The project count, unread dot and disclosure can change independently
// without unmounting the filter trigger (and its attached popup).
func (a *App) renderProjectsHeader(pal components.Palette) {
	folded := ui.NewMemo(func() bool {
		a.sig.sidebarRev.Get()
		return strings.TrimSpace(a.sig.searchQuery.Get()) == "" && a.ProjectsSectionCollapsed
	})
	unread := ui.NewMemo(func() bool {
		if !folded.Get() {
			return false
		}
		a.sig.sidebarRev.Get()
		status := a.sig.statusFilter.Get()
		return slices.ContainsFunc(a.Threads, func(t *Thread) bool {
			return t != nil && !t.HiddenFromSidebar && t.SidebarGroup == "" &&
				threadMatchesSidebarFilter(t, status, "") && t.watchUnread() && a.repoByID(t.RepoID) != nil
		})
	})
	count := ui.NewMemo(func() int {
		a.sig.sidebarRev.Get()
		return len(a.Repos)
	})
	badge := func() int {
		if folded.Get() {
			return count.Get()
		}
		return 0
	}
	toggle := func() {
		a.ProjectsSectionCollapsed = !a.ProjectsSectionCollapsed
		a.markSidebar()
	}
	ui.Column().Style(s.Width(s.Fill), s.Padding(12, 0, 0, 0), s.Gap(3)).Children(func() {
		ui.DynamicOn(func() string {
			a.sig.sidebarRev.Get()
			return a.pluginPatchEngine().Rename("v1:sidebar:sections", "projects", a.lang(), a.t("sidebar.sectionProjects"))
		}, func(title string) {
			a.renderSidebarSectionHeader(pal, "projects", title, a.t("sidebar.toggleProjectsSection"), badge, unread,
				a.t("sidebar.addRepoTitle"), a.openCreateProjectModal, toggle, func() {
					a.renderProjectDisclosure(pal, folded)
					a.renderProjectSortPopover(pal)
				})
		})
		ui.Show(func() bool { return !folded.Get() && count.Get() == 0 }, func() {
			ui.Text(a.t("sidebar.emptyReposTitle")).Style(s.FontSize(11.5), s.TextColor(pal.TextMuted), s.Opacity(0.65), s.Padding(2, 8))
		})
	})
}

func (a *App) renderProjectDisclosure(pal components.Palette, folded *ui.Memo[bool]) {
	ui.DynamicOn(func() string {
		a.sig.sidebarRev.Get()
		if len(a.Repos) == 0 || strings.TrimSpace(a.sig.searchQuery.Get()) != "" || normalizeProjectDisplay(a.ProjectDisplay) == ProjectDisplayFlat {
			return ""
		}
		filter := a.effectiveProjectFilterID()
		if folded.Get() || !slices.ContainsFunc(a.Repos, func(r Repo) bool {
			return (filter == "" || filter == r.ID) && !a.RepoCollapsed[r.ID]
		}) {
			return "sidebar.expandProjects"
		}
		return "sidebar.collapseProjects"
	}, func(label string) {
		if label == "" {
			return
		}
		collapsed := label == "sidebar.expandProjects"
		sidebarDisclosureButton(pal, "projects-disclosure", a.t(label), collapsed, func() {
			a.setProjectTreeCollapsed(!collapsed)
		})
	})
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

func (a *App) renderRepoHeader(pal components.Palette, repo Repo, project *sidebarProject, activeThreadID string, sessionCount int, repoContainsActive, repoCollapsed bool) {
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
			var prTarget *Thread
			if len(project.matched) > 0 {
				prTarget = project.matched[0]
				for _, th := range project.matched {
					if th != nil && th.ID == activeThreadID {
						prTarget = th
						break
					}
				}
			}
			if prTarget != nil {
				pt := prTarget
				sharedPR := ui.NewMemo(func() *PRBadge {
					a.sig.prRev.Get()
					if a.prs.worktrees[threadWorktreeKey(pt)] == nil {
						return nil
					}
					return a.currentPR(pt)
				})
				ui.DynamicOn(sharedPR.Get, func(pr *PRBadge) {
					a.renderSidebarPR(pal, "repo-", pt, pr)
				})
			}
			a.renderRepoMenuButton(pal, repo, repoHdr)

			addLbl := a.tf("sidebar.newSessionInFolder", map[string]any{"name": repo.Name})
			addBtn := ui.ButtonBase().Group().Key("add-wt-"+repo.ID).
				Label(addLbl).
				Tooltip(addLbl).
				Style(
					s.Width(22),
					s.Height(22),
					s.Radius(6),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Cursor(s.CursorPointer),
					s.Opacity(0),
					s.GroupHover(s.Opacity(1)),
					s.Hover(s.Opacity(1), s.Background(pal.SurfaceActive), s.Scale(1.05)),
					components.PressScale(0.92),
					ui.Animate(&ui.Transition{Animation: components.AnimFast, Colors: true, Opacity: true, Pose: true}),
				).
				OnClick(func() {
					a.openBlankTabForRepo(repo)
				})
			addBtn.Children(func() {
				ui.Icon(icons.plus).Style(s.FontSize(14), s.TextColor(pal.IconMuted), s.GroupHover(s.TextColor(pal.Text)), components.IconHoverAttr(icons.plus))
			})

			if repoCollapsed && sessionCount > 0 {
				ui.Textf("%d", sessionCount).Style(s.FontSize(10.5), s.FontFeatures(components.TabularNums), s.TextColor(pal.TextMuted), s.Opacity(0.65), s.SingleLine(true), s.Padding(0, 2))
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

func sectionBadge(count int, folded bool) func() int {
	return func() int {
		if folded {
			return count
		}
		return 0
	}
}

// renderSidebarSectionHeader renders a top-level section label (Pinned, Projects,
// Chats) using a label-first anatomy (title + muted count pill + trailing chevron)
// without a leading tree chevron or folder icon, so sections read unmistakably as
// group headers rather than peer repository rows.
func (a *App) renderSidebarSectionHeader(
	pal components.Palette,
	id string,
	title, toggleLabel string,
	badge func() int,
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
			ui.DynamicOn(badge, func(count int) {
				if count <= 0 {
					return
				}
				ui.Textf("%d", count).Style(
					s.FontSize(10),
					s.FontFeatures(components.TabularNums),
					s.TextColor(pal.TextMuted),
					s.Opacity(0.55),
					s.SingleLine(true),
				)
			})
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
					addBtn := ui.ButtonBase().Group().Key("sec-add-"+id).Label(addLabel).Tooltip(addLabel).Style(
						s.Width(boxSize),
						s.Height(boxSize),
						s.Radius(6),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.Cursor(s.CursorPointer),
						s.NoShrink(true),
						s.Opacity(baseOpacity),
						s.GroupHover(s.Opacity(1)),
						s.Hover(s.Opacity(1), s.Background(pal.SurfaceHover), s.Scale(1.05)),
						components.PressScale(0.92),
						ui.Animate(&ui.Transition{Animation: components.AnimFast, Colors: true, Opacity: true, Pose: true}),
					).OnClick(func() {
						onAdd()
					})
					addBtn.Children(func() {
						ui.Icon(addIcon).Style(s.FontSize(iconSize), s.TextColor(pal.IconMuted), s.GroupHover(s.TextColor(pal.Text)), components.IconHoverAttr(addIcon))
					})
				}
			})
		}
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
	tag = strings.TrimSpace(th.SidebarBadge)
	if tag == "" {
		tag = shortModelTag(th)
	}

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

func (a *App) renderSessionRow(pal components.Palette, keyPrefix string, th *Thread, shared func() bool, worktreeShortBranch string, active, showQuickRemove bool, timeSubtitle string) {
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
			s.Background(pal.SurfaceActive),
			s.BorderColor(s.Transparent),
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
						components.Spinner(13, pal.IconMuted)
					} else if strings.TrimSpace(th.SidebarGroup) != "" {
						ic := resolveNamedPluginIcon(th.SidebarGroup)
						if ic == nil {
							ic = icons.bot
						}
						icCol := pal.IconMuted
						if active {
							icCol = components.MesoSettingsTokens().ActiveIcon
						}
						ui.Icon(ic).Style(s.FontSize(14.5), s.TextColor(icCol))
					} else {
						a.renderProviderIcon(th.Provider, 15, pal)
					}
				})
			})
			if flatRepoSubtitle != "" || timeSubtitle != "" {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
						ui.Text(func() string { return label.Get().title }).Style(
							s.FontSize(12.5),
							s.Dynamic(func() s.Attr {
								if active || th.watchUnread() {
									return s.Of(s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
								}
								return s.Of(s.FontWeight(components.WeightRegular), s.TextColor(pal.Text.Alpha(0.88)))
							}),
							s.SingleLine(true), s.Grow(1), s.MinWidth(0),
						)
						ui.Show(th.watchUnread, func() {
							ui.Box().Style(s.Width(6), s.Height(6), s.Radius(components.RadiusPill), s.Background(pal.Unread), s.NoShrink(true))
						})
					})
					ui.Row().Style(s.Width(s.Fill), s.Gap(4), s.Align(s.Center)).Children(func() {
						if flatRepoSubtitle != "" {
							ui.Text(flatRepoSubtitle).Style(
								s.FontSize(10.5),
								s.TextColor(pal.TextMuted),
								s.Opacity(0.75),
								s.SingleLine(true),
								s.MinWidth(0),
							)
						}
						if flatRepoSubtitle != "" && timeSubtitle != "" {
							ui.Text("·").Style(
								s.FontSize(10.5),
								s.TextColor(pal.TextMuted),
								s.Opacity(0.5),
								s.SingleLine(true),
								s.NoShrink(true),
							)
						}
						if timeSubtitle != "" {
							ui.Text(timeSubtitle).Style(
								s.FontSize(10.5),
								s.FontFeatures(components.TabularNums),
								s.TextColor(pal.TextMuted),
								s.Opacity(0.68),
								s.SingleLine(true),
								s.NoShrink(true),
							)
						}
					})
				})
			} else {
				ui.Text(func() string { return label.Get().title }).Style(
					s.FontSize(12.5),
					s.Dynamic(func() s.Attr {
						if active || th.watchUnread() {
							return s.Of(s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
						}
						return s.Of(s.FontWeight(components.WeightRegular), s.TextColor(pal.Text.Alpha(0.88)))
					}),
					s.SingleLine(true), s.Grow(1), s.MinWidth(0),
				)
				ui.Show(th.watchUnread, func() {
					ui.Box().Style(s.Width(6), s.Height(6), s.Radius(components.RadiusPill), s.Background(pal.Unread), s.NoShrink(true))
				})
			}
		})

		rmKey := keyPrefix + "rm-" + th.ID
		rmArmed := showQuickRemove && a.isConfirmArmed(rmKey)
		actionReserve := float32(26)
		if showQuickRemove {
			actionReserve = 48
		}
		latestPR := ui.NewMemo(func() *PRBadge {
			a.sig.prRev.Get()
			trackRev(&th.sessionRev)
			if shared != nil && shared() {
				return nil
			}
			return a.currentPR(th)
		})

		ui.Row().Style(
			s.Gap(3),
			s.Align(s.Center),
			s.NoShrink(true),
			s.Dynamic(func() s.Attr {
				if latestPR.Get() != nil {
					return s.Padding(0, actionReserve, 0, 0)
				}
				return s.Padding(0)
			}),
		).Children(func() {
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
			// Align the short model/agent tag flush to the right edge at rest,
			// fading it away cleanly while hover actions (or delete confirm) appear.
			ui.Show(func() bool {
				trackRev(&th.turnRev)
				_ = a.sig.chatRev.Get()
				return th.pendingAsyncQuestions() == 0 && label.Get().tag != "" && (latestPR.Get() == nil || a.sig.sidebarWidth.Get() >= sidebarPRModelTagMinWidth)
			}, func() {
				tagAttrs := []s.Attr{
					s.Font(pal.EffectiveMonoFont()),
					s.FontSize(10),
					s.TextColor(pal.TextMuted),
					s.SingleLine(true),
					ui.Animate(&ui.Transition{Animation: components.AnimFast, Opacity: true}),
				}
				if rmArmed {
					tagAttrs = append(tagAttrs, s.Opacity(0))
				} else if latestPR.Get() != nil {
					tagAttrs = append(tagAttrs, s.Opacity(0.72))
				} else {
					tagAttrs = append(tagAttrs, s.Opacity(0.72), s.GroupHover(s.Opacity(0)), s.GroupFocusWithin(s.Opacity(0)))
				}
				ui.Text(func() string { return label.Get().tag }).Style(tagAttrs...)
			})
		})

		// Overlay pin & remove actions flush to the right edge so they never reserve
		// ~46px of dead space to the right of the model tag when not hovered.
		overlayBg := pal.SurfaceHover
		if active {
			overlayBg = pal.SurfaceActive
		}
		actionsAttrs := []s.Attr{
			s.Position(s.Absolute),
			s.Right(6),
			s.Top(0),
			s.Bottom(0),
			s.Gap(2),
			s.Align(s.Center),
			s.ZIndex(2),
			ui.Animate(&ui.Transition{Animation: components.AnimFast, Colors: true, Opacity: true}),
		}
		if rmArmed {
			actionsAttrs = append(actionsAttrs, s.Opacity(1))
		} else {
			actionsAttrs = append(actionsAttrs, s.Opacity(0), s.GroupHover(s.Opacity(1)), s.GroupFocusWithin(s.Opacity(1)), s.Hover(s.Opacity(1)))
		}
		ui.Row().Key(keyPrefix + "actions-" + th.ID).Style(actionsAttrs...).Children(func() {
			ui.Row().Style(
				s.Gap(2),
				s.Align(s.Center),
				s.Padding(2, 2, 2, 4),
				s.Radius(6),
				s.Background(overlayBg),
			).Children(func() {
				pinLabelKey := "sidebar.pinSession"
				pinCol := pal.IconMuted
				if th.Pinned {
					pinLabelKey = "sidebar.unpinSession"
					pinCol = pal.Text
				}
				pinBtn := ui.ButtonBase().Group().Key(keyPrefix+"pin-"+th.ID).
					Label(func() string { return a.tf(pinLabelKey, map[string]any{"title": label.Get().title}) }).
					Style(
						s.Width(20),
						s.Height(20),
						s.Radius(5),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.Cursor(s.CursorPointer),
						s.Hover(s.Background(pal.SurfaceActive), s.Scale(1.05)),
						components.PressScale(0.92),
						components.HoverTransition,
					).
					OnClick(func() {
						a.togglePinThread(th.ID)
					})
				pinBtn.Children(func() {
					ui.Icon(icons.pin).Style(s.FontSize(13), s.TextColor(pinCol), s.GroupHover(s.TextColor(pal.Text)), components.IconHoverAttr(icons.pin))
				})

				if showQuickRemove {
					rmAttrs := []s.Attr{
						s.Radius(5),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.Cursor(s.CursorPointer),
						components.PressScale(0.92),
						ui.Animate(&ui.Transition{Animation: components.AnimSpring, Colors: true, Opacity: true, Pose: true}),
					}
					if rmArmed {
						rmAttrs = append(rmAttrs, s.Padding(2, 6), s.Background(pal.Danger))
					} else {
						rmAttrs = append(rmAttrs, s.Width(20), s.Height(20), s.Hover(s.Background(pal.SurfaceActive), s.Scale(1.05)))
					}
					rmBtn := ui.ButtonBase().Group().Key(rmKey).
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
							ui.Icon(icons.closeX).Style(s.FontSize(13.5), s.TextColor(pal.IconMuted), s.GroupHover(s.TextColor(pal.Text)), components.IconHoverAttr(icons.closeX))
						}
					})
				}
			})
		})
	})
}
