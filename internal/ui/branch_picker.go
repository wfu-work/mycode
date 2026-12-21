package mycodeui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"mycode/internal/components"
	"mycode/internal/git"
)

func (a *App) renderCheckoutPills(p components.Palette, pane *ChatPane, tab *ChatTab, th *Thread, compact bool, warning *ui.Memo[string]) {
	repo := a.repoByID(th.RepoID)
	targets := a.branchTargets(th)
	key := "checkout-" + pane.ID + "-" + tab.ID
	ctx := ui.Current()
	projectTitle := a.t("blank.folderPill")
	if repo != nil && repo.Name != "" {
		projectTitle = repo.Name
		if repo.isMultiRepo() {
			projectTitle += " · " + a.tf("sidebar.multiRepoBadge", map[string]any{"count": len(repo.SubRepos)})
		}
	}
	pathKey := "path-" + th.ID
	ui.DynamicOn(func() bool {
		a.sig.chatRev.Get()
		return a.isCopied(pathKey)
	}, func(copied bool) {
		title := projectTitle
		folder, bg, fg := icons.folder, p.SurfaceMuted, p.IconMuted
		if copied {
			title, folder, bg, fg = a.t("common.copied"), icons.check, p.SuccessBg, p.Success
		}
		project := ui.ButtonBase().Key(key+"-path").Label(a.t("branch.copyProjectPath")+" · "+title).
			Style(s.Height(21), s.Padding(0, 8), s.Align(s.Center), s.Gap(5), s.Radius(components.RadiusPill), s.MinWidth(0), s.Shrink(1), s.MaxWidth(200),
				s.Background(bg), s.Cursor(s.CursorPointer), s.Hover(s.Background(p.SurfaceHover)), components.HoverTransition, components.PressScale(.97)).
			OnClick(func() { ctx.WriteClipboard(th.WorktreePath); a.markCopied(pathKey) })
		project.Tooltip(func() string {
			if compact && len(targets) == 0 && warning.Get() != "" {
				return warning.Get()
			}
			return th.WorktreePath
		})
		project.Children(func() {
			ui.Icon(folder).Style(s.FontSize(12.5), s.TextColor(fg), s.NoShrink(true))
			ui.Text(title).Style(s.Font(p.EffectiveMonoFont()), s.FontSize(11), s.TextColor(fg), s.SingleLine(true), s.MinWidth(0))
		})
	})
	if len(targets) == 0 {
		return
	}
	if tab.branchPickerOpen == nil {
		tab.branchPickerOpen = ui.NewSignal(false)
		tab.branchQuery = ui.NewSignal("")
	}
	open := tab.branchPickerOpen
	refresh := func() {
		if th.IsDemo {
			return
		}
		for _, target := range targets {
			a.readCheckout(target)
		}
	}
	if !th.IsDemo && a.Win != nil {
		ui.Effect(func() {
			a.sig.chatRev.Get()
			for _, target := range targets {
				if time.Since(target.state.checked) > 30*time.Second {
					a.readCheckout(target)
				}
			}
		})
	}
	type branchPill struct {
		label, tip, value, warning string
		copied                     bool
	}
	copyKey := "branch-" + th.ID
	ui.DynamicOn(func() branchPill {
		a.sig.chatRev.Get()
		var names []string
		busy := false
		for _, target := range targets {
			state := target.state
			trackRev(&state.rev)
			busy = busy || state.switching
			fallback := ""
			if target.rel == "" {
				fallback = th.Branch
			}
			if name := state.title(fallback); name != "" {
				names = append(names, name)
			}
		}
		label := "…"
		if len(names) > 0 {
			label = names[0]
			if len(names) > 1 {
				label += fmt.Sprintf(" +%d", len(names)-1)
			}
		}
		if busy {
			label = a.t("branch.switching")
		}
		copied := a.isCopied(copyKey)
		if copied {
			label = a.t("common.copied")
		}
		var value string
		if len(targets) == 1 {
			value = targets[0].state.list.Current
			if value == "" && targets[0].state.checked.IsZero() {
				value = th.Branch
			}
		}
		pill := branchPill{label: label, tip: strings.Join(names, "\n"), value: value, copied: copied}
		if compact {
			pill.warning = warning.Get()
		}
		return pill
	}, func(pill branchPill) {
		value, copied := pill.value, pill.copied
		// Preserve the one-click copy action on the branch glyph. The name
		// and chevron form one large target for the branch picker.
		ui.Row().Key(key+"-branch").Style(s.Height(21), s.MaxWidth(245), s.MinWidth(0), s.Shrink(1), s.Align(s.Center), s.Radius(components.RadiusPill),
			s.Background(func() s.Color {
				if copied {
					return p.SuccessBg
				}
				if open.Get() {
					return p.SurfaceActive
				}
				return p.SurfaceMuted
			})).Children(func() {
			icon, ink := icons.branch, p.IconMuted
			if copied {
				icon, ink = icons.check, p.Success
			}
			if pill.warning != "" {
				icon, ink = icons.alertCircle, p.Warning
			}
			if value != "" {
				tip := a.t("branch.copy")
				if pill.warning != "" {
					tip = pill.warning
				}
				ui.ButtonBase().Key(key+"-copy").Label("Copy branch "+value).Tooltip(tip).
					Style(s.Height(21), s.Width(24), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Radius(components.RadiusPill), s.Cursor(s.CursorPointer), s.Hover(s.Background(p.SurfaceActive))).
					OnClick(func() { ctx.WriteClipboard(value); a.markCopied(copyKey) }).
					Children(func() { ui.Icon(icon).Style(s.FontSize(12.5), s.TextColor(ink)) })
			}
			button := ui.ButtonBase().Key(key+"-switch").Label(a.t("branch.switch")).Tooltip(pill.tip).
				Style(s.Height(21), s.MinWidth(0), s.Shrink(1), s.Padding(0, 7, 0, 2), s.Align(s.Center), s.Gap(5), s.Radius(components.RadiusPill), s.Cursor(s.CursorPointer), s.Hover(s.Background(p.SurfaceHover)), components.HoverTransition).
				OnClick(func() {
					a.focusPane(pane)
					if !open.Peek() {
						tab.branchQuery.Set("")
						refresh()
					}
					open.Set(!open.Peek())
				})
			button.Children(func() {
				if value == "" {
					ui.Icon(icon).Style(s.FontSize(12.5), s.TextColor(ink), s.Margin(0, 0, 0, 5), s.NoShrink(true))
				}
				ui.Text(pill.label).Style(s.Font(p.EffectiveMonoFont()), s.FontSize(11), s.TextColor(ink), s.SingleLine(true), s.MinWidth(0))
				ui.Icon(icons.chevronD).Style(s.FontSize(10), s.TextColor(p.IconMuted), s.NoShrink(true))
			})
			ui.PopoverBase(button, open, func(panel ui.Element) {
				a.renderBranchPicker(panel, p, key, th, tab, targets, refresh)
			}, ui.Placement{Offset: 6})
		})
	})
}

func (a *App) renderBranchPicker(panel ui.Element, p components.Palette, key string, th *Thread, tab *ChatTab, targets []branchTarget, refresh func()) {
	search := tab.branchQuery
	choose := func(target branchTarget, b git.Branch) {
		tab.branchPickerOpen.Set(false)
		a.switchCheckout(th, target, b)
	}
	panel.Key(key+"-menu").Style(components.MenuSurface(p), components.PopoverDownTransition, s.Width(305), s.Padding(6), s.Gap(5)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Padding(1, 4, 1, 7), s.Justify(s.SpaceBetween)).Children(func() {
			ui.Text(a.t("branch.switch")).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(p.Text))
			components.IconButton(p, a.t("branch.refresh"), icons.refresh, false).Key(key+"-refresh").Tooltip(a.t("branch.refresh")).Style(s.Width(23), s.Height(23)).OnClick(refresh)
		})
		var submit func()
		input := components.SearchInput(p, search, a.t("branch.search"), icons.search)
		input.Key(key + "-filter").AutoFocus()
		input.OnSubmit(func() {
			if submit != nil {
				submit()
			}
		})
		results := ui.NewMemoFunc(func() []branchMenuRow {
			for _, t := range targets {
				trackRev(&t.state.rev)
			}
			return a.branchRows(th, targets, strings.ToLower(strings.TrimSpace(search.Get())))
		}, slices.Equal[[]branchMenuRow])
		ui.Dynamic(func() {
			filter := strings.ToLower(strings.TrimSpace(search.Get()))
			rows := results.Get()
			submit = nil
			if filter != "" {
				for _, row := range rows {
					if row.note != "" || row.disabled || row.selected {
						continue
					}
					if submit != nil {
						submit = nil
						break
					}
					submit = func() { choose(row.target, row.branch) }
				}
			}
			// Limit the number of mounted controls even in repositories with
			// thousands of remote refs. Query changes reset the scroll position.
			list := ui.List(rows, func(row branchMenuRow) string { return row.key() }, func(row branchMenuRow, _ ui.ListRow) {
				if row.note != "" {
					ui.Text(row.note).Style(s.FontSize(11), s.TextColor(p.TextMuted), s.Padding(6, 8), s.SingleLine(true), s.MinWidth(0))
					return
				}
				a.branchMenuItem(p, key, row, func() { choose(row.target, row.branch) })
			}).RowHeight(31)
			list.Key(key+"-list-"+filter).Style(s.Width(s.Fill), s.Height(min(310, float32(len(rows)*31))))
		})
	})
}

type branchMenuRow struct {
	target             branchTarget
	branch             git.Branch
	note               string
	selected, disabled bool
}

func (row branchMenuRow) key() string {
	return row.target.dir + "\x00" + row.note + "\x00" + row.branch.Remote + "\x00" + row.branch.Name
}

func (a *App) branchRows(th *Thread, targets []branchTarget, filter string) []branchMenuRow {
	var rows []branchMenuRow
	for _, target := range targets {
		state := target.state
		before := len(rows)
		note := func(label string) { rows = append(rows, branchMenuRow{target: target, note: label}) }
		if target.rel != "" {
			note(target.rel)
		}
		if state.err != nil {
			note(a.t("branch.failed"))
			continue
		}
		if state.checked.IsZero() && state.loading {
			note(a.t("branch.loading"))
			continue
		}
		if state.list.Detached != "" {
			note(state.title(""))
		}
		current, choices := state.list.Current, state.list.Choices
		if th.IsDemo {
			current = th.Branch
			for _, name := range a.repoByID(th.RepoID).Branches {
				choices = append(choices, git.Branch{Name: name})
			}
		}
		if current != "" && len(choices) == 0 {
			choices = []git.Branch{{Name: current}}
		}
		hasRemote, hasChoice := false, false
		for _, b := range choices {
			if filter != "" && !strings.Contains(strings.ToLower(b.Label()), filter) {
				continue
			}
			if b.Remote != "" && !hasRemote {
				note(a.t("branch.remote"))
				hasRemote = true
			}
			hasChoice = true
			rows = append(rows, branchMenuRow{target: target, branch: b, selected: b.Remote == "" && b.Name == current,
				disabled: b.InUse || state.switching || th.IsDemo})
		}
		if !hasChoice && filter != "" {
			rows = rows[:before]
		}
	}
	if len(rows) == 0 {
		return []branchMenuRow{{note: a.t("branch.empty")}}
	}
	return rows
}

func (a *App) branchMenuItem(p components.Palette, key string, item branchMenuRow, choose func()) {
	name := item.branch.Label()
	caption := name
	if item.target.rel != "" {
		caption = item.target.rel + " · " + name
	}
	row := ui.ButtonBase().Key(key+"-"+item.key()).Label(caption).Tooltip(caption).
		Style(s.Width(s.Fill), s.Height(30), s.Padding(0, 9), s.Radius(8), s.Align(s.Center), s.Gap(8), s.NoShrink(true), components.HoverTransition)
	ink := p.TextSecondary
	if item.selected {
		ink = p.Link
		row.Style(s.Background(p.Link.Alpha(.08)))
	}
	if item.disabled {
		row.Disabled(true)
		ink = p.TextMuted
	} else {
		row.Style(s.Cursor(s.CursorPointer), s.Hover(s.Background(p.SurfaceHover))).OnClick(choose)
	}
	row.Children(func() {
		icon := icons.branch
		if item.branch.Remote != "" {
			icon = icons.globe
		}
		ui.Icon(icon).Style(s.FontSize(13), s.NoShrink(true), s.TextColor(ink))
		ui.Text(name).Style(s.FontSize(12), s.Font(p.EffectiveMonoFont()), s.TextColor(ink), s.MinWidth(0), s.Grow(1), s.SingleLine(true))
		if item.selected {
			ui.Icon(icons.check).Style(s.FontSize(13), s.TextColor(p.Link), s.NoShrink(true))
		}
		if item.branch.InUse {
			ui.Text(a.t("branch.occupied")).Style(s.FontSize(10.5), s.TextColor(p.TextMuted), s.NoShrink(true))
		}
	})
}
