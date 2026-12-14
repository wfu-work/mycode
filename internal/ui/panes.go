package mycodeui

import (
	"slices"

	"mycode/internal/components"
	"mycode/internal/config"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// paneLayout is a leaf pane or a split. Editing a split replaces just the
// path to it, so unaffected dividers keep their ratio signals.
type paneLayout struct {
	pane          *ChatPane
	first, second *paneLayout
	vertical      bool
	ratio         *ui.Signal[float32]
}

func splitLayout(first, second *paneLayout, vertical bool, ratio float32) *paneLayout {
	return &paneLayout{first: first, second: second, vertical: vertical, ratio: ui.NewSignal(ratio)}
}

func (l *paneLayout) replace(pane *ChatPane, with *paneLayout) *paneLayout {
	if l.pane != nil {
		if l.pane == pane {
			return with
		}
		return l
	}
	first, second := l.first.replace(pane, with), l.second.replace(pane, with)
	if first == l.first && second == l.second {
		return l
	}
	if first == nil {
		return second
	}
	if second == nil {
		return first
	}
	next := *l
	next.first, next.second = first, second
	return &next
}

func (l *paneLayout) separates(first, second *ChatPane, vertical bool) bool {
	if l.pane != nil {
		return false
	}
	if l.vertical == vertical && l.first.pane == first && l.second.pane == second {
		return true
	}
	return l.first.separates(first, second, vertical) || l.second.separates(first, second, vertical)
}

func (l *paneLayout) appendPanes(panes []*ChatPane) []*ChatPane {
	if l.pane != nil {
		return append(panes, l.pane)
	}
	return l.second.appendPanes(l.first.appendPanes(panes))
}

func (a *App) setPaneLayout(layout *paneLayout, focus *ChatPane) {
	a.chatLayout = layout
	a.Panes = layout.appendPanes(a.Panes[:0])
	a.FocusedPane = a.paneIndex(focus)
	a.syncActiveThreadFromFocus()
}

func (a *App) resetChatPanes() {
	pane := &ChatPane{ID: a.nextID("pane")}
	if len(a.Threads) > 0 {
		pane.Tabs = []*ChatTab{{ID: a.nextID("tab"), ThreadID: a.Threads[0].ID}}
	} else {
		pane.Tabs = []*ChatTab{a.newBlankTab()}
		a.ActiveThreadID = ""
	}
	a.setPaneLayout(&paneLayout{pane: pane}, pane)
}

func (a *App) resetChatPanesFresh() {
	pane := &ChatPane{
		ID:   a.nextID("pane"),
		Tabs: []*ChatTab{a.newBlankTab()},
	}
	a.ActiveThreadID = ""
	a.setPaneLayout(&paneLayout{pane: pane}, pane)
}

func (a *App) splitPane(dst, newPane *ChatPane, dir SplitDirection) {
	first, second := &paneLayout{pane: dst}, &paneLayout{pane: newPane}
	if dir == SplitLeft || dir == SplitUp {
		first, second = second, first
	}
	branch := splitLayout(first, second, dir == SplitDown || dir == SplitUp, 50)
	a.setPaneLayout(a.chatLayout.replace(dst, branch), newPane)
	a.ShowDiff = false
	a.Sync()
}

func (a *App) splitFocusedPane() {
	a.splitFocusedPaneDir(SplitRight)
}

func (a *App) splitFocusedPaneDir(dir SplitDirection) {
	pane := a.focusedPane()
	a.splitPane(pane, &ChatPane{ID: a.nextID("pane"), Tabs: []*ChatTab{a.newBlankTab()}}, dir)
}

func (a *App) adjacentPane(pane *ChatPane) *ChatPane {
	idx := a.paneIndex(pane)
	if idx > 0 {
		return a.Panes[idx-1]
	}
	return a.Panes[1]
}

func (a *App) removePane(pane *ChatPane) {
	focus := a.focusedPane()
	if focus == pane {
		focus = a.adjacentPane(pane)
	}
	a.setPaneLayout(a.chatLayout.replace(pane, nil), focus)
}

func (a *App) mergePane(pane *ChatPane) {
	dst := a.adjacentPane(pane)
	dst.mergeTabs(append(dst.Tabs, pane.Tabs...), dst.currentTab())
	a.removePane(pane)
	a.Sync()
}

// toggleSplitPane backs the workspace shortcut and command palette. Merging
// keeps the focused tab and every tab from the other panes.
func (a *App) toggleSplitPane() {
	if len(a.Panes) <= 1 {
		a.splitFocusedPane()
		return
	}
	keep := a.focusedPane()
	active := keep.currentTab()
	var tabs []*ChatTab
	for _, pane := range a.Panes {
		tabs = append(tabs, pane.Tabs...)
	}
	keep.mergeTabs(tabs, active)
	a.setPaneLayout(&paneLayout{pane: keep}, keep)
	a.Sync()
}

func (p *ChatPane) mergeTabs(tabs []*ChatTab, active *ChatTab) {
	p.Tabs = tabs
	slices.SortStableFunc(p.Tabs, func(a, b *ChatTab) int {
		if a.Pinned == b.Pinned {
			return 0
		}
		if a.Pinned {
			return -1
		}
		return 1
	})
	p.ActiveTab = slices.Index(p.Tabs, active)
}

func (a *App) renderPaneLayout(pal components.Palette, layout *paneLayout, topLeft, topRight bool) {
	if layout.pane != nil {
		a.renderChatPane(pal, layout.pane, topLeft, topRight)
		return
	}
	if layout.vertical {
		ui.SplitVerticalPercent(layout.ratio,
			func() { a.renderPaneLayout(pal, layout.first, topLeft, topRight) },
			func() { a.renderPaneLayout(pal, layout.second, false, false) },
		).Reset(50).Style(style.Width(style.Fill), style.Height(style.Fill))
		return
	}
	ui.SplitPercent(layout.ratio,
		func() { a.renderPaneLayout(pal, layout.first, topLeft, false) },
		func() { a.renderPaneLayout(pal, layout.second, false, topRight) },
	).Reset(50).Style(style.Width(style.Fill), style.Height(style.Fill))
}

func (a *App) savePaneLayout(layout *paneLayout, threadIDs map[string]bool) *config.SavedPane {
	if layout == nil {
		return nil
	}
	if layout.pane == nil {
		first := a.savePaneLayout(layout.first, threadIDs)
		second := a.savePaneLayout(layout.second, threadIDs)
		if first == nil {
			return second
		}
		if second == nil {
			return first
		}
		return &config.SavedPane{
			First:    first,
			Second:   second,
			Vertical: layout.vertical,
			Ratio:    layout.ratio.Peek(),
		}
	}
	pane := layout.pane
	saved := &config.SavedPane{Focused: a.paneIndex(pane) == a.FocusedPane}
	for i, tab := range pane.Tabs {
		if tab.ThreadID != "" && !threadIDs[tab.ThreadID] {
			continue
		}
		if i <= pane.ActiveTab {
			saved.ActiveTab = len(saved.Tabs)
		}
		saved.Tabs = append(saved.Tabs, config.SavedTab{
			ThreadID: tab.ThreadID,
			Title:    tab.CustomTitle,
			Pinned:   tab.Pinned,
			Color:    tab.ColorIdx,
		})
	}
	if len(saved.Tabs) == 0 {
		return nil
	}
	return saved
}

func (a *App) restorePaneLayout(saved *config.SavedPane) {
	var focus *ChatPane
	var restore func(*config.SavedPane) *paneLayout
	restore = func(node *config.SavedPane) *paneLayout {
		if node.First != nil && node.Second != nil {
			ratio := node.Ratio
			if ratio <= 0 || ratio >= 100 {
				ratio = 50
			}
			return splitLayout(restore(node.First), restore(node.Second), node.Vertical, ratio)
		}
		pane := &ChatPane{ID: a.nextID("pane")}
		for i, tab := range node.Tabs {
			if tab.ThreadID != "" && a.threadByID(tab.ThreadID) == nil {
				continue
			}
			if i <= node.ActiveTab {
				pane.ActiveTab = len(pane.Tabs)
			}
			restored := a.newBlankTab()
			restored.ThreadID, restored.CustomTitle = tab.ThreadID, tab.Title
			restored.Pinned, restored.ColorIdx = tab.Pinned, tab.Color
			pane.Tabs = append(pane.Tabs, restored)
		}
		if len(pane.Tabs) == 0 {
			pane.Tabs = []*ChatTab{a.newBlankTab()}
		}
		if node.Focused {
			focus = pane
		}
		return &paneLayout{pane: pane}
	}
	layout := restore(saved)
	a.setPaneLayout(layout, focus)
}
