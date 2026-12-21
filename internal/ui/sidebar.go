package mycodeui

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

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
		for _, repo := range a.Repos {
			a.RepoCollapsed[repo.ID] = true
		}
	} else {
		clear(a.RepoCollapsed)
		clear(a.TimeGroupCollapsed)
	}
	clear(a.WorktreeCardCollapsed)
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
	ts := threadActivityTime(th)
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
			if ts := threadActivityTime(th); ts.After(act.ts) {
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

type sidebarTopNavMatch struct{}

func renderSidebarNavActivePill(pal components.Palette) {
	ui.Box().Key("sb-nav-pill").PassThrough(true).Style(
		s.Position(s.Absolute),
		s.Left(0),
		s.Top(0),
		s.Right(0),
		s.Bottom(0),
		s.ZIndex(-1),
		s.Radius(8),
		s.Background(pal.SurfaceActive),
		components.MatchPillTransition(sidebarTopNavMatch{}),
	)
}

func (a *App) ensureSidebarScroll() *ui.ScrollState {
	if a.sidebarScroll == nil {
		a.sidebarScroll = ui.NewScrollState()
	}
	return a.sidebarScroll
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
		// Minimalist 34px top titlebar strip: macOS traffic lights on the left,
		// borderless navigation, search toggle, and sidebar collapse icons on the right.
		ui.Row().DragWindow().Style(
			s.Height(func() s.Length { return s.Px(max(float32(34), bar.Get().Height)) }),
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
					backBtn := ui.ButtonBase().Group().Key("nav-back").Label(a.t("sidebar.navBack")).Style(backAttrs...).OnClick(func() {
						if a.canNavBack() {
							a.navBack()
							a.Sync()
						}
					})
					backBtn.Children(func() {
						icAttrs := []s.Attr{s.FontSize(13), s.TextColor(pal.IconMuted)}
						if canBack {
							icAttrs = append(icAttrs, s.GroupHover(s.TextColor(pal.Text)), components.IconHoverAttr(icons.chevronL))
						}
						ui.Icon(icons.chevronL).Style(icAttrs...)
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
					fwdBtn := ui.ButtonBase().Group().Key("nav-forward").Label(a.t("sidebar.navForward")).Style(fwdAttrs...).OnClick(func() {
						if a.canNavForward() {
							a.navForward()
							a.Sync()
						}
					})
					fwdBtn.Children(func() {
						icAttrs := []s.Attr{s.FontSize(13), s.TextColor(pal.IconMuted)}
						if canFwd {
							icAttrs = append(icAttrs, s.GroupHover(s.TextColor(pal.Text)), components.IconHoverAttr(icons.chevronR))
						}
						ui.Icon(icons.chevronR).Style(icAttrs...)
					})
				})
			})

			searchToggleBtn := ui.ButtonBase().Group().Key("sidebar-search-toggle").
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
					s.Hover(s.Background(pal.SurfaceHover), s.Scale(1.04)),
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
				ui.Icon(icons.search).Style(s.FontSize(16), s.TextColor(pal.IconMuted), s.GroupHover(s.TextColor(pal.Text)), components.IconHoverAttr(icons.search))
			})

			toggleBtn := ui.ButtonBase().Group().Key("sidebar-toggle").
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
					s.Hover(s.Background(pal.SurfaceHover), s.Scale(1.04)),
					components.PressScale(0.92),
					components.HoverTransition,
				).
				OnClick(func() {
					a.SidebarHidden = true
					a.markScreen()
				})
			toggleBtn.Children(func() {
				ui.Icon(icons.panelLeft).Style(s.FontSize(16.5), s.TextColor(pal.IconMuted), s.GroupHover(s.TextColor(pal.Text)), components.IconHoverAttr(icons.panelLeft))
			})
		})

		// Calm borderless navigation items (New Chat + Add Project) with on-demand
		// borderless inline search revealed when clicking the top search icon.
		ui.Column().Style(s.Padding(4, 8, 10, 8), s.Gap(2), s.NoShrink(true)).Children(func() {
			ui.Show(func() bool {
				return a.sig.sidebarSearchOpen.Get() || strings.TrimSpace(a.sig.searchQuery.Get()) != ""
			}, func() {
				ui.Box().Key("sidebar-search-wrap").Style(s.Width(s.Fill), s.Padding(0, 2, 6, 2), s.NoShrink(true), components.ExpandPanelTransition).Children(func() {
					ui.Row().Group().Style(
						s.Width(s.Fill),
						s.Height(32),
						s.Padding(0, 8),
						s.Gap(6),
						s.Radius(8),
						components.SearchFieldSurface(pal),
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
						closeBtn := ui.ButtonBase().Group().Key("sidebar-search-clear").Label("Clear search").Style(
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
							ui.Icon(icons.closeX).Style(s.FontSize(12.5), s.TextColor(pal.IconMuted), s.GroupHover(s.TextColor(pal.Text)), components.IconHoverAttr(icons.closeX))
						})
					})
				})
			})

			newChatLabel := ui.NewMemo(func() string {
				a.sig.sidebarRev.Get()
				a.sig.locale.Get()
				return a.pluginPatchEngine().Rename("v1:sidebar:nav", "new_chat", a.lang(), a.t("tab.newChat"))
			})
			newChatBtn := ui.ButtonBase().Group().Key("sidebar-new-chat").Label(newChatLabel.Get).Style(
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
						ui.Icon(icons.squarePen).Style(s.FontSize(15.5), s.TextColor(pal.IconMuted), s.GroupHover(s.TextColor(pal.Text)), components.IconHoverAttr(icons.squarePen))
					})
					ui.Text(newChatLabel).Style(s.FontSize(12.5), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
				})
				ui.Dynamic(func() {
					_ = a.sig.settingsRev.Get()
					caps := shortcutKeycaps(a.effectiveShortcut(shortcutNewChat), isMacOSKeys())
					if len(caps) == 0 {
						return
					}
					ui.Row().Style(
						s.Gap(1.5),
						s.Align(s.Center),
						s.NoShrink(true),
					).Children(func() {
						for _, capText := range caps {
							ui.Text(capText).Style(
								s.FontSize(11),
								s.FontWeight(components.WeightMedium),
								s.TextColor(pal.TextMuted.Alpha(0.75)),
								s.GroupHover(s.TextColor(pal.TextSecondary)),
								s.SingleLine(true),
								components.HoverTransition,
							)
						}
					})
				})
			})

			ui.Dynamic(func() {
				a.sig.sidebarRev.Get()
				a.sig.tabsRev.Get()
				a.sig.showPluginCenter.Get()
				a.ensureWorkflowSignals().open.Get()
				a.sig.locale.Get()
				lang := a.lang()
				pe := a.pluginPatchEngine()
				if !pe.IsHidden("v1:sidebar:nav", "workflows") {
					wfTitle := pe.Rename("v1:sidebar:nav", "workflows", lang, a.t("workflow.title"))
					wfActive := a.isWorkflowPageActive()
					wfLblCol := pal.Text.Alpha(0.88)
					wfLblWeight := components.WeightRegular
					wfIcCol := pal.IconMuted
					wfZIdx := 1
					if wfActive {
						wfLblCol = pal.Text
						wfLblWeight = components.WeightMedium
						wfIcCol = components.MesoSettingsTokens().ActiveIcon
						wfZIdx = 0
					}
					wfBtn := ui.ButtonBase().Group().Key("sidebar-workflows").Label(wfTitle).Style(
						s.Width(s.Fill),
						s.Height(32),
						s.Padding(0, 8),
						s.Radius(8),
						s.ZIndex(wfZIdx),
						s.Align(s.Center),
						s.Justify(s.SpaceBetween),
						s.Gap(8),
						s.Cursor(s.CursorPointer),
						s.Hover(s.Background(pal.SurfaceHover)),
						components.PressScale(0.985),
						components.HoverTransition,
					).OnClick(func() {
						a.openWorkflowPanel()
						a.Sync()
					})
					wfBtn.Children(func() {
						if wfActive {
							renderSidebarNavActivePill(pal)
						}
						ui.Row().Style(s.ZIndex(1), s.Gap(8), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
							ui.Box().Style(s.Width(18), s.Height(18), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
								ui.Icon(icons.branch).Style(s.FontSize(15.5), s.TextColor(wfIcCol), components.IconHoverAttr(icons.branch))
							})
							ui.Text(wfTitle).Style(s.FontSize(12.5), s.FontWeight(wfLblWeight), s.TextColor(wfLblCol), s.SingleLine(true))
						})
					})
				}
				for _, rawPage := range a.sidebarNavPluginPages() {
					page := rawPage
					if pe.IsHidden("v1:sidebar:nav", page.Route) || pe.IsHidden("v1:sidebar:nav", page.PluginID) {
						continue
					}
					title := pe.Rename("v1:sidebar:nav", page.Route, lang, page.Title.Resolve(lang, page.Route))
					active := a.isPluginPageActive(page.PluginID, page.Route)
					lblCol := pal.Text.Alpha(0.88)
					lblWeight := components.WeightRegular
					icCol := pal.IconMuted
					zIdx := 1
					if active {
						lblCol = pal.Text
						lblWeight = components.WeightMedium
						icCol = components.MesoSettingsTokens().ActiveIcon
						zIdx = 0
					}
					navBtn := ui.ButtonBase().Group().Key("sidebar-plugin-page-"+page.PluginID+"-"+page.Route).Label(title).Style(
						s.Width(s.Fill),
						s.Height(32),
						s.Padding(0, 8),
						s.Radius(8),
						s.ZIndex(zIdx),
						s.Align(s.Center),
						s.Justify(s.SpaceBetween),
						s.Gap(8),
						s.Cursor(s.CursorPointer),
						s.Hover(s.Background(pal.SurfaceHover)),
						components.PressScale(0.985),
						components.HoverTransition,
					).OnClick(func() {
						a.OpenPluginTab(page.PluginID, page.Route)
						a.Sync()
					})
					navBtn.Children(func() {
						if active {
							renderSidebarNavActivePill(pal)
						}
						pageIcon := a.pluginPageIcon(&page)
						ui.Row().Style(s.ZIndex(1), s.Gap(8), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
							ui.Box().Style(s.Width(18), s.Height(18), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
								ui.Icon(pageIcon).Style(s.FontSize(15.5), s.TextColor(icCol), components.IconHoverAttr(pageIcon))
							})
							ui.Text(title).Style(s.FontSize(12.5), s.FontWeight(lblWeight), s.TextColor(lblCol), s.SingleLine(true))
						})
					})
				}
			})

			ui.Dynamic(func() {
				a.sig.sidebarRev.Get()
				a.sig.showPluginCenter.Get()
				a.sig.locale.Get()
				active := a.isPluginCenterActive()
				installedCount := a.installedPluginCount()
				updateCount := a.pluginUpdateCount()
				lblCol := pal.Text.Alpha(0.88)
				lblWeight := components.WeightRegular
				icCol := pal.IconMuted
				zIdx := 1
				if active {
					lblCol = pal.Text
					lblWeight = components.WeightMedium
					icCol = components.MesoSettingsTokens().ActiveIcon
					zIdx = 0
				}
				pluginCenterLabel := a.pluginPatchEngine().Rename("v1:sidebar:nav", "plugin_center", a.lang(), a.t("plugins.centerTitle"))
				pluginCenterBtn := ui.ButtonBase().Group().Key("sidebar-plugin-center").Label(pluginCenterLabel).Style(
					s.Width(s.Fill),
					s.Height(32),
					s.Padding(0, 8),
					s.Radius(8),
					s.ZIndex(zIdx),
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
				if updateCount > 0 {
					pluginCenterBtn.Tooltip(a.tf("plugins.sidebarUpdatesTip", map[string]any{"count": updateCount}))
				}
				pluginCenterBtn.Children(func() {
					if active {
						renderSidebarNavActivePill(pal)
					}
					ui.Row().Style(s.ZIndex(1), s.Gap(8), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
						ui.Box().Style(s.Width(18), s.Height(18), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
							ui.Icon(icons.plugin).Style(s.FontSize(15.5), s.TextColor(icCol), components.IconHoverAttr(icons.plugin))
						})
						ui.Text(pluginCenterLabel).Style(s.FontSize(12.5), s.FontWeight(lblWeight), s.TextColor(lblCol), s.SingleLine(true))
					})
					if updateCount > 0 || installedCount > 0 {
						ui.Row().Style(s.ZIndex(1), s.Gap(5), s.Align(s.Center), s.NoShrink(true)).Children(func() {
							if updateCount > 0 {
								ui.Box().Key("sidebar-plugin-update-dot").Style(
									s.Width(6),
									s.Height(6),
									s.Radius(components.RadiusPill),
									s.Background(pal.Link),
									s.NoShrink(true),
								)
							}
							if installedCount > 0 {
								ui.Box().Style(
									s.Padding(1, 6),
									s.Radius(components.RadiusPill),
									s.Background(pal.SurfaceHover),
									s.NoShrink(true),
								).Children(func() {
									ui.Text(fmt.Sprintf("%d", installedCount)).ContentTransition(ui.ContentTransition{Numeric: true}).Style(
										s.FontSize(10.5),
										s.FontWeight(components.WeightMedium),
										s.FontFeatures(components.TabularNums),
										s.TextColor(pal.TextMuted),
										s.SingleLine(true),
									)
								})
							}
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

		sidebarScroll := a.ensureSidebarScroll()
		sidebarListHovered := ui.NewSignal(false)
		listWrap := ui.Box().
			Key("sidebar-list-wrap").
			Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).
			OnHover(func(in bool) {
				sidebarListHovered.Set(in)
			})
		listWrapSize := listWrap.Size()
		listWrap.Children(func() {
			ui.List(func() []sidebarRow {
				return a.sidebarRows(pal)
			}, func(row sidebarRow) string { return row.key }, func(row sidebarRow, _ ui.ListRow) {
				if row.key == projectsHeaderKey {
					a.renderProjectsHeader(pal)
					return
				}
				row.draw()
			}).
				EstimatedRowHeight(32).
				TrackScroll(sidebarScroll).
				Scrollbars(false).
				Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(0, 10, 10, 8)).
				Key("sidebar-list")

			components.SlimVerticalScrollbar(pal, "sidebar-slim-bar", sidebarScroll, func() float32 {
				return listWrapSize.Get().Height
			}, sidebarListHovered)
		})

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
			// Show the Quota & Usage analytics trigger directly left of Settings
			// whenever the Quota & Cost plugin is enabled.
			ui.DynamicOn(func() bool {
				_ = a.sig.sidebarRev.Get()
				_ = a.sig.overlayRev.Get()
				return a.isQuotaMonitorPluginEnabled()
			}, func(pluginEnabled bool) {
				if pluginEnabled {
					a.renderUsageModalTrigger(pal)
				}
			})

			settingsBtn := ui.ButtonBase().Group().Key("sidebar-settings").
				Label(a.t("settings.title")).
				Tooltip(func() string {
					a.sig.sidebarRev.Get()
					a.sig.overlayRev.Get()
					a.sig.settingsRev.Get()
					a.sig.locale.Get()
					return a.sidebarSettingsTooltip()
				}).
				Style(
					s.Width(28),
					s.Height(28),
					s.Radius(6),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Cursor(s.CursorPointer),
					s.NoShrink(true),
					s.Hover(s.Background(pal.SurfaceHover), s.Scale(1.04)),
					components.PressScale(0.92),
					components.HoverTransition,
				).
				OnClick(func() {
					a.OpenSettings()
					a.Sync()
				})
			settingsBtn.Children(func() {
				ui.Icon(icons.settings).Style(
					s.FontSize(16.5),
					s.TextColor(pal.IconMuted),
					s.GroupHover(s.TextColor(pal.Text)),
					components.IconHoverAttr(icons.settings),
				)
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

func (a *App) sidebarSettingsTooltip() string {
	title := a.t("settings.title")
	var details []string
	if a.shouldShowSidebarUpdatePill() {
		if lbl := strings.TrimSpace(a.sidebarAppUpdateLabel()); lbl != "" {
			details = append(details, "MyCode "+lbl)
		}
	}
	hasAgentNotice := len(a.installingAgentProviders()) > 0 || len(a.updatingAgentProviders()) > 0 || len(a.enabledAvailableAgentUpdates()) > 0
	if hasAgentNotice {
		if lbl, _ := a.sidebarAgentUpdateLabel(); strings.TrimSpace(lbl) != "" {
			lbl = strings.TrimSpace(lbl)
			if avail := a.enabledAvailableAgentUpdates(); len(avail) > 1 && len(a.installingAgentProviders()) == 0 && len(a.updatingAgentProviders()) == 0 {
				names := make([]string, 0, len(avail))
				for _, p := range avail {
					names = append(names, a.providerDisplayName(p))
				}
				lbl = lbl + " (" + strings.Join(names, ", ") + ")"
			}
			details = append(details, lbl)
		}
	}
	if len(details) == 0 {
		return title
	}
	return title + " · " + strings.Join(details, " / ")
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
			s.MinWidth(0),
			s.Shrink(1),
			s.Overflow(s.Clip),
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
			ui.Text(lbl).Style(s.FontSize(11.5), s.TextColor(pal.TextSecondary), s.SingleLine(true), s.MinWidth(0), s.Shrink(1))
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
								components.Spinner(11.5, pal.TextSecondary)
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
