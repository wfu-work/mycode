package mycodeui

import (
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// A streamed token changes the text inside a row, not the list. A small
// comparable descriptor lets the list notice appends and history loads
// without submitting the entire item source on every output frame.
type transcriptRange struct {
	first, last *Message
	count       int
}

func transcriptBounds(messages []*Message) transcriptRange {
	if len(messages) == 0 {
		return transcriptRange{}
	}
	return transcriptRange{first: messages[0], last: messages[len(messages)-1], count: len(messages)}
}

// MyGo follows a keyed anchor on nearby insertions. A lazy load can prepend
// thousands of rows in one operation, outside its local key search. Preserve
// the first visible item on large prefix loads while the user reads history.
func (prev transcriptRange) restoreReader(list *ui.ListElement[*Message, string], messages []*Message) {
	added := len(messages) - prev.count
	if prev.count == 0 || added <= 1000 || messages[added] != prev.first || messages[len(messages)-1] != prev.last {
		return
	}
	if !ui.Untrack(list.AtEnd) {
		first, last := list.Visible()
		if first < last && first < prev.count {
			list.ScrollTo(first+added, style.Start)
		}
	}
}

type mountedRow struct {
	refs         int
	nextLongText time.Time
}

// A message may be visible in several split panes. Release row-local state
// only after the last native virtual row is unmounted. A later mount reads
// current domain fields, even if output arrived while it was offscreen.
func (a *App) bindMessageRow(m *Message) {
	s := &a.viewState
	if s.mounted == nil {
		s.mounted = make(map[*Message]mountedRow)
	}
	row := s.mounted[m]
	row.refs++
	s.mounted[m] = row
	ui.OnCleanup(func() {
		if row := s.mounted[m]; row.refs > 1 {
			row.refs--
			s.mounted[m] = row
			return
		}
		delete(s.mounted, m)
		s.dropMessage(m.ID)
		m.textSig, m.doneSig, m.activityRev = nil, nil, nil
	})
}

// The deferred prefix may arrive after the search result was selected.
// Keep the target with the tab until its keyed list has the requested row.
func (a *App) revealMessage(th *Thread, id string) {
	tab := a.activeTab()
	if tab == nil || th == nil || tab.ThreadID != th.ID || id == "" {
		return
	}
	tab.ViewMode = 0
	tab.ForceScrollBottom = false
	tab.searchMessageID = id
	bumpSig(th.turnRev)
	a.markTabs()
}
