package mycodeui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"mycode/internal/agent"
	"mycode/internal/core"
)

func (m *Message) applyTextBlock(ev agent.Event) {
	m.Text = m.textBlocks.Apply(m.Text, ev)
	if m.Tools != nil {
		for _, item := range m.Tools.Items {
			if item.afterBlock != "" {
				item.textOffset = m.textBlocks.EndAt(item.afterBlock)
			}
		}
	}
}

func (m *Message) appendActivity(item *ToolCallItem) {
	m.timelineRecorded = true
	for _, step := range m.PlanSteps {
		if step.Status == "in_progress" {
			item.StagePlan = core.StageTitle(step.Title)
			break
		}
	}

	if item.blockID != "" {
		item.afterBlock = item.blockID
		item.textOffset = m.textBlocks.EndAt(item.blockID)
	} else {
		item.textOffset = len(m.Text)
		item.afterBlock = m.textBlocks.LastID()
	}
	if item.blockID != "" {
		// A Pi snapshot can fill in a block after a later tool preview. Insert
		// it in content order so equal text offsets also survive a reload.
		if i := slices.IndexFunc(m.Tools.Items, func(existing *ToolCallItem) bool {
			return existing.blockID > item.blockID
		}); i >= 0 {
			m.Tools.Items = slices.Insert(m.Tools.Items, i, item)
			return
		}
	}
	m.Tools.Items = append(m.Tools.Items, item)
}

func (a *App) applyThinkingBlock(th *Thread, msg *Message, ev agent.Event) {
	if msg.Tools == nil {
		msg.Tools = &ToolCallGroup{ID: a.nextID("tg"), Open: msg.ThinkingLive}
	}
	items := msg.Tools.Items
	id := ev.BlockID
	if ev.SummaryID != "" {
		id = ev.SummaryID
	}
	index := slices.IndexFunc(items, func(item *ToolCallItem) bool { return item.Kind == "reasoning" && item.ID == id })
	if index < 0 {
		if ev.SummaryID != "" && strings.TrimSpace(ev.Text) == "" {
			return
		}
		msg.appendActivity(&ToolCallItem{ID: id, Kind: "reasoning", PublicSummary: ev.SummaryID != "", summaryPending: ev.SummaryID != "" && !ev.ReplaceBlock, Detail: ev.Text, blockID: ev.BlockID})
	} else if ev.ReplaceBlock && ev.Text == "" {
		msg.Tools.Items = slices.Delete(items, index, index+1)
	} else if ev.ReplaceBlock {
		items[index].Detail = ev.Text
		items[index].summaryPending = false
	} else {
		items[index].Detail += ev.Text
	}
	if msg.Reasoning == nil {
		msg.Reasoning = &ReasoningBlock{ID: a.nextID("rs"), Duration: "1s"}
	}
	msg.Reasoning.Steps = msg.Reasoning.Steps[:0]
	for _, item := range msg.Tools.Items {
		if item.Kind == "reasoning" {
			msg.Reasoning.Steps = append(msg.Reasoning.Steps, item.Detail)
		}
	}
	if len(msg.Reasoning.Steps) == 0 {
		msg.Reasoning = nil
	} else if !th.StartedAt.IsZero() {
		msg.Reasoning.Duration = fmt.Sprintf("%ds", max(1, int(time.Since(th.StartedAt).Seconds())))
	}
}

// A collapsed worker must not hide failures, interruptions or orphaned
// commands from partial transcripts.
func (m *Message) topLevelTools(items []*ToolCallItem) []*ToolCallItem {
	if m.Tools == nil || !slices.ContainsFunc(items, func(item *ToolCallItem) bool { return item.ParentID != "" }) {
		return items
	}
	// A parent can be in an earlier group when prose separates the calls.
	var workers map[string]bool
	for _, item := range m.Tools.Items {
		if item.ParentID == "" && item.Kind == "subagent" && item.ID != "" {
			if workers == nil {
				workers = make(map[string]bool)
			}
			workers[item.ID] = true
		}
	}
	if workers == nil {
		return items
	}
	return slices.DeleteFunc(slices.Clone(items), func(item *ToolCallItem) bool { return workers[item.ParentID] && !item.Failed && item.Meta != "stopped" })
}

func (m *Message) workerTools(parent *ToolCallItem) []*ToolCallItem {
	if m.Tools == nil || parent.Kind != "subagent" || parent.ID == "" || parent.ParentID != "" {
		return nil
	}
	var out []*ToolCallItem
	for _, item := range m.Tools.Items {
		if item.ParentID == parent.ID && !item.Failed && item.Meta != "stopped" {
			out = append(out, item)
		}
	}
	return out
}

func (a *App) addStatusItem(msg *Message, label, detail string) {
	if msg.Tools == nil {
		msg.Tools = &ToolCallGroup{ID: a.nextID("tg"), Open: msg.ThinkingLive}
	}
	msg.appendActivity(&ToolCallItem{ID: a.nextID("st"), Kind: "status", Label: label, Detail: detail})
	updateToolGroupLabel(msg.Tools)
}

func (a *App) updateStatus(m *Message, ev agent.Event) {
	label := a.tf(ev.StatusKey, ev.StatusArgs)
	switch ev.StatusKey {
	case "pi.status.retry", "chat.retrying", "chat.rateRetry", "chat.retryDelay":
		if m.retry == nil {
			a.addStatusItem(m, label, ev.ToolDetail)
			m.retry = m.Tools.Items[len(m.Tools.Items)-1]
			m.retry.Retry = true
		}
		m.retry.Label, m.retry.Detail, m.retry.Running = label, ev.ToolDetail, true
		m.retryNeedsResult = ev.StatusKey == "pi.status.retry"
		updateToolGroupLabel(m.Tools)
	case "pi.status.retryRecovered", "pi.status.retryFailed":
		if m.retry != nil {
			m.retry.Detail = ev.ToolDetail
			a.settleRetry(m, label, ev.StatusKey == "pi.status.retryFailed")
			return
		}
		a.addStatusItem(m, label, ev.ToolDetail)
	default:
		a.addStatusItem(m, label, ev.ToolDetail)
	}
}

func (a *App) settleRetry(m *Message, label string, failed bool) {
	m.retry.Label, m.retry.Failed, m.retry.Running, m.retry.Open = label, failed, false, false
	m.retry = nil
	m.retryNeedsResult = false
	updateToolGroupLabel(m.Tools)
}
