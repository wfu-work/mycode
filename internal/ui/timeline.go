package mycodeui

import (
	"slices"
	"strings"

	"mycode/internal/agent"
	"mycode/internal/components"
	"mycode/internal/config"
	"mycode/internal/core"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

type activityGroup struct {
	card          *QuestionCardState
	compaction    *ToolCallItem
	prose         string
	end           int
	items         []*ToolCallItem
	question      bool
	afterQuestion bool
}

type replyProse struct {
	before, after string
	questionEnd   int
}

func (m *Message) activityGroups(reply replyProse, hideHooks bool) []activityGroup {
	var items []*ToolCallItem
	if m.Tools != nil {
		items = m.Tools.Items
	}
	if hideHooks {
		// Filter before grouping so hidden hook rows neither create groups nor
		// split the surrounding prose segments.
		items = slices.DeleteFunc(slices.Clone(items), func(item *ToolCallItem) bool {
			return hookName(item) != ""
		})
	}
	// A question and the next tool can have identical byte offsets. Preserve
	// their arrival order even when no prose separates them.
	var cards map[*ToolCallItem]*QuestionCardState
	if len(m.LiveQuestions) > 0 {
		items = slices.Clone(items)
		cards = make(map[*ToolCallItem]*QuestionCardState)
		for i, c := range m.LiveQuestions {
			anchor := &ToolCallItem{textOffset: c.offset}
			cards[anchor] = c
			items = slices.Insert(items, min(len(items), c.toolIndex+i), anchor)
		}
	}
	// Backward compatibility for historical completed turns where a provider
	// backfilled reasoning after streaming the final answer (anchoring it at
	// len(m.Text) with no prose or tools after it). Re-anchor those stranded
	// trailing reasoning blocks back to the preceding activity boundary (or 0)
	// so they collapse cleanly under the top "Worked for Xs" work log instead
	// of dangling naked underneath the final answer.
	var adjustedOffsets map[*ToolCallItem]int
	if !m.ThinkingLive && len(cards) == 0 && len(items) > 0 && strings.TrimSpace(m.Text) != "" {
		trailStart := len(items)
		for trailStart > 0 {
			it := items[trailStart-1]
			if it == nil || it.Kind != "reasoning" {
				break
			}
			off := min(len(m.Text), max(0, it.textOffset))
			if strings.TrimSpace(m.Text[off:]) != "" {
				break
			}
			trailStart--
		}
		if trailStart < len(items) {
			anchor := 0
			if trailStart > 0 && items[trailStart-1] != nil {
				anchor = min(len(m.Text), max(0, items[trailStart-1].textOffset))
			}
			adjustedOffsets = make(map[*ToolCallItem]int, len(items)-trailStart)
			for i := trailStart; i < len(items); i++ {
				adjustedOffsets[items[i]] = anchor
			}
		}
	}
	prose := core.TurnProse{Before: reply.before, After: reply.after, QuestionEnd: reply.questionEnd}
	// Compaction must remain visible even before the first paragraph, where
	// activities would normally be folded into the turn's work log.
	includePrefix := len(cards) > 0 || slices.ContainsFunc(items, isContextCompaction) || slices.ContainsFunc(items, func(it *ToolCallItem) bool { return it.Browser != nil })
	groups := core.GroupActivities(m.Text, prose, items, includePrefix, func(item *ToolCallItem) int {
		if off, ok := adjustedOffsets[item]; ok {
			return off
		}
		return item.textOffset
	})
	if len(groups) == 0 {
		return nil
	}
	out := make([]activityGroup, 0, len(groups))
	for _, g := range groups {
		if len(m.LiveQuestions) != 0 && g.Prose != "" && g.End <= len(m.Text) {
			end := len(strings.TrimRight(m.Text[:g.End], "\r\n"))
			g.Prose = m.withoutQuestionEcho(g.Prose, end)
		}
		group := activityGroup{prose: g.Prose, end: g.End, question: g.Question, afterQuestion: g.AfterQuestion}
		for _, item := range g.Items {
			card := cards[item]
			compacted := isContextCompaction(item)
			// A full-width row splits tool runs even at an identical text offset.
			// Only the first row inherits the preceding paragraph.
			standalone := card != nil || compacted
			split := false
			if len(group.items) > 0 {
				prev := group.items[0]
				split = standalone || !agent.SameBrowserGroup(prev.Browser, item.Browser, prev.ParentID, item.ParentID)
			}
			if group.card != nil || group.compaction != nil || split {
				out = append(out, group)
				group = activityGroup{end: g.End, afterQuestion: g.AfterQuestion}
			}
			switch {
			case card != nil:
				group.card = card
			case compacted:
				group.compaction = item
			default:
				group.items = append(group.items, item)
			}
		}
		out = append(out, group)
	}
	return out
}

func (a *App) renderActivityGroup(pal components.Palette, pane *ChatPane, t *Thread, m *Message, group *ui.Store[activityGroup], groups *ui.Memo[[]activityGroup]) {
	id := group.Peek().items[0].ID
	open := ui.NewMemo(func() bool {
		a.trackChat(&m.activityRev)
		mode := a.effectiveThinkingDisplayMode()
		first := group.Get().items[0]
		if first.groupOpen != nil {
			return *first.groupOpen
		}
		// A work-log reveal (e.g. from the task overview) also opens prefix
		// activities that are now split across a compaction boundary.
		if group.Get().end == 0 && m.WorkOpen && m.Tools != nil && m.Tools.Open {
			return true
		}
		if mode == config.ThinkingDisplayMinimal {
			return false
		}
		if !m.ThinkingLive || m.activityComplete {
			return false
		}
		entries := groups.Get()
		return len(entries) > 0 && len(entries[len(entries)-1].items) > 0 && entries[len(entries)-1].items[0] == first
	})
	setOpen := func(expanded bool) {
		group.Peek().items[0].groupOpen = &expanded
	}
	hidePureReasoningInMinimal := ui.NewMemo(func() bool {
		a.trackChat(&m.activityRev)
		if a.effectiveThinkingDisplayMode() != config.ThinkingDisplayMinimal {
			return false
		}
		items := group.Get().items
		if len(items) != 1 || items[0].Kind != "reasoning" {
			return false
		}
		return strings.TrimSpace(m.Text) != "" || len(groups.Get()) > 1
	})
	ui.Show(func() bool { return !hidePureReasoningInMinimal.Get() }, func() {
		ui.Show(func() bool {
			a.trackChat(&m.activityRev)
			items := group.Get().items
			return len(items) == 1 && items[0].Kind == "reasoning"
		}, func() {
			a.renderReasoningTextRow(pal, pane, t, m, id, func() string { return group.Get().items[0].Detail }, open.Get, func() { setOpen(!open.Peek()) }, true)
		}, func() {
			a.renderToolGroup(pal, pane, t, m, "group-"+id, func() ToolCallGroup {
				return ToolCallGroup{Open: open.Get(), Items: group.Get().items, prose: group.Get().prose}
			}, setOpen, nil, func() bool {
				return m.ThinkingLive && !open.Get() && slices.ContainsFunc(group.Get().items, func(item *ToolCallItem) bool {
					return item.Running
				})
			})
		})
	})
}

func (a *App) bindRenderThread(t *Thread) func() {
	prevThread, prevPath := a.renderingThread, a.renderingWorktreePath
	a.renderingThread = t
	if t != nil {
		a.renderingWorktreePath = t.WorktreePath
	}
	return func() {
		a.renderingThread, a.renderingWorktreePath = prevThread, prevPath
	}
}

func (a *App) bindRenderMarkdownContext(pane *ChatPane, t *Thread, opts *markdown.Options) func() {
	prevPane, prevThread, prevPath, prevOpts := a.renderingPane, a.renderingThread, a.renderingWorktreePath, a.renderingMDOpts
	a.renderingPane = pane
	a.renderingThread = t
	if t != nil {
		a.renderingWorktreePath = t.WorktreePath
	}
	if opts != nil {
		a.renderingMDOpts = opts
	}
	return func() {
		a.renderingPane, a.renderingThread, a.renderingWorktreePath, a.renderingMDOpts = prevPane, prevThread, prevPath, prevOpts
	}
}
