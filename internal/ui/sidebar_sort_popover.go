package mycodeui

import (
	"slices"
	"strings"

	"mycode/internal/components"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) renderProjectSortPopover(pal components.Palette) {
	open := a.sig.projectSortOpen
	searchSig := a.sig.projectFilterSearch
	if searchSig == nil {
		searchSig = ui.NewSignal("")
		a.sig.projectFilterSearch = searchSig
	}
	isActive := ui.NewMemo(func() bool {
		a.sig.sidebarRev.Get()
		return normalizeProjectSort(a.ProjectSort) != ProjectSortAdded ||
			normalizeProjectDisplay(a.ProjectDisplay) != ProjectDisplayGrouped || a.effectiveProjectFilterID() != ""
	})
	trigger := ui.ButtonBase().Group().Key("sidebar-project-sort").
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
				if isActive.Get() {
					return pal.SurfaceHover
				}
				return s.Transparent
			}),
			s.Opacity(func() float32 {
				if open.Get() || isActive.Get() {
					return 1
				}
				return 0.82
			}),
			s.GroupHover(s.Opacity(1)),
			s.Hover(s.Opacity(1), s.Background(pal.SurfaceHover), s.Scale(1.05)),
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
		ui.Icon(icons.listFilter).Style(s.FontSize(15), s.TextColor(func() s.Color {
			if open.Get() || isActive.Get() {
				return pal.Text
			}
			return pal.IconMuted
		}), s.GroupHover(s.TextColor(pal.Text)), components.IconHoverAttr(icons.listFilter))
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
				// Only actual changes in project order or visible metadata should
				// touch the rows. Keep the scroll view and its hovered buttons alive.
				type option struct {
					ID, Name string
					selected bool
					avatar   ui.ImageSource
				}
				allLbl := a.t("sidebar.allProjects")
				query := ui.NewMemo(func() string { return strings.ToLower(strings.TrimSpace(searchSig.Get())) })
				showAll := ui.NewMemo(func() bool { return strings.Contains(strings.ToLower(allLbl), query.Get()) })
				filter := ui.NewMemo(func() string {
					a.sig.sidebarRev.Get()
					return a.effectiveProjectFilterID()
				})
				matched := ui.NewMemoFunc(func() []option {
					a.sig.sidebarRev.Get()
					q, selected := query.Get(), filter.Get()
					activeID := ""
					if tab := a.activeTab(); tab != nil {
						activeID = tab.ThreadID
					}
					options := make([]option, 0, len(a.Repos))
					for _, r := range a.sortedRepos(activeID) {
						if q == "" || strings.Contains(strings.ToLower(r.Name), q) || strings.Contains(strings.ToLower(r.Path), q) {
							options = append(options, option{r.ID, r.Name, selected == r.ID, a.repoAvatar(r)})
						}
					}
					return options
				}, slices.Equal[[]option])
				renderList := func() {
					ui.Show(showAll, func() {
						ui.DynamicOn(filter.Get, func(id string) {
							optionRow("project-filter-all", allLbl, id == "", true, func() {
								ui.Box().Style(s.Width(18), s.Height(18), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
									ui.Icon(icons.folder).Style(s.FontSize(15), s.TextColor(pal.IconMuted))
								})
							}, func() {
								a.ProjectFilterID = ""
								open.Set(false)
								a.markSidebar()
								a.SaveSettings()
							})
						})
					})
					ui.For(matched.Get, func(r option) string { return r.ID }, func(r option) {
						optionRow("project-filter-repo-"+r.ID, r.Name, r.selected, true, func() {
							renderRepoAvatarSource(r.ID, r.avatar, pal.IconMuted)
						}, func() {
							a.ProjectFilterID = r.ID
							a.ProjectsSectionCollapsed = false
							if a.RepoCollapsed == nil {
								a.RepoCollapsed = map[string]bool{}
							}
							a.RepoCollapsed[r.ID] = false
							open.Set(false)
							a.markSidebar()
							a.SaveSettings()
						})
					})
					ui.Show(func() bool { return !showAll.Get() && len(matched.Get()) == 0 }, func() {
						ui.Text(a.t("sidebar.noMatches")).Style(
							s.FontSize(12),
							s.TextColor(pal.TextMuted),
							s.Padding(6, 10),
							s.SingleLine(true),
						)
					})
				}

				ui.Show(func() bool { return len(matched.Get()) > 5 }, func() {
					ui.ScrollView().Key("project-filter-scroll").Style(s.Width(s.Fill), s.MaxHeight(196)).Children(func() {
						ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(renderList)
					})
				}, renderList)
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
						a.SaveSettings()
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
						a.SaveSettings()
					})
				}
			})
		})
	}, ui.Placement{Side: ui.SideBottom, Align: s.End, Offset: 6, EdgeMargin: 8})
}
