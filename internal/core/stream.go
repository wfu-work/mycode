package core

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"mycode/internal/agent"
)

func (r *activeRun) appendActivity(m *Message, tool ToolCall) {
	m.TimelineRecorded = true
	for _, step := range m.PlanSteps {
		if step.Status == "in_progress" {
			tool.StagePlan = StageTitle(step.Title)
			break
		}
	}

	tool.TextOffset = len(m.Text)
	tool.afterBlock = r.textBlocks.LastID()
	if tool.blockID != "" {
		tool.afterBlock = tool.blockID
		tool.TextOffset = r.textBlocks.EndAt(tool.blockID)
		// Snapshot corrections may report reasoning after a later tool preview.
		// Keep provider content order when both anchor to the same text boundary.
		if i := slices.IndexFunc(m.Tools, func(existing ToolCall) bool {
			return existing.blockID > tool.blockID
		}); i >= 0 {
			m.Tools = slices.Insert(m.Tools, i, tool)
			return
		}
	}
	m.Tools = append(m.Tools, tool)
}

func (r *activeRun) applyText(m *Message, ev agent.Event) {
	if ev.BlockID != "" {
		m.Text = r.textBlocks.Apply(m.Text, ev)
		for i := range m.Tools {
			if anchor := m.Tools[i].afterBlock; anchor != "" {
				m.Tools[i].TextOffset = r.textBlocks.EndAt(anchor)
			}
		}
		return
	}
	m.Text = r.textStream.Append(m.Text, ev, len(m.Tools), func(i int) (string, *int) {
		return m.Tools[i].Kind, &m.Tools[i].TextOffset
	})
}

func (r *activeRun) applyReasoning(m *Message, ev agent.Event) {
	index := -1
	if ev.SummaryID != "" {
		index = slices.IndexFunc(m.Tools, func(tool ToolCall) bool { return tool.PublicSummary && tool.ID == ev.SummaryID })
	} else if ev.BlockID != "" {
		index = slices.IndexFunc(m.Tools, func(tool ToolCall) bool {
			return tool.Kind == "reasoning" && tool.blockID == ev.BlockID
		})
	} else if n := len(m.Tools); n > 0 && m.Tools[n-1].Kind == "reasoning" && !m.Tools[n-1].PublicSummary && m.Tools[n-1].TextOffset == len(m.Text) {
		index = n - 1
	}
	if index < 0 {
		if strings.TrimSpace(ev.Text) == "" {
			return
		}
		id := ev.BlockID
		if ev.SummaryID != "" {
			id = ev.SummaryID
		}
		if id == "" {
			id = "reasoning-" + randomHex(6)
		}
		r.appendActivity(m, ToolCall{ID: id, Kind: "reasoning", PublicSummary: ev.SummaryID != "", SummaryPending: ev.SummaryID != "" && !ev.ReplaceBlock, Output: ev.Text, blockID: ev.BlockID})
	} else if ev.ReplaceBlock && ev.Text == "" {
		m.Tools = slices.Delete(m.Tools, index, index+1)
	} else if ev.ReplaceBlock {
		m.Tools[index].Output = ev.Text
		m.Tools[index].SummaryPending = false
	} else {
		m.Tools[index].Output += ev.Text
	}
	m.ReasoningSteps = nil
	for _, tool := range m.Tools {
		if tool.Kind == "reasoning" {
			m.ReasoningSteps = append(m.ReasoningSteps, tool.Output)
		}
	}
	m.ReasoningDuration = ""
	if len(m.ReasoningSteps) > 0 {
		seconds := 1
		if !r.startedAt.IsZero() {
			seconds = max(1, int(time.Since(r.startedAt).Seconds()))
		}
		m.ReasoningDuration = fmt.Sprintf("%ds", seconds)
	}
}

func (r *activeRun) applyTool(m *Message, ev agent.Event) (ToolCall, bool) {
	index := -1
	if ev.ToolID != "" {
		index = slices.IndexFunc(m.Tools, func(tool ToolCall) bool { return tool.Kind != "reasoning" && tool.ID == ev.ToolID })
	} else if ev.Kind != agent.EventToolStart {
		for i := len(m.Tools) - 1; i >= 0; i-- {
			if m.Tools[i].IsRunning {
				index = i
				break
			}
		}
	}
	if index < 0 && ev.Kind == agent.EventToolUpdate {
		return ToolCall{}, false
	}

	var tool ToolCall
	if index >= 0 {
		tool = m.Tools[index]
	} else {
		tool = ToolCall{ID: ev.ToolID, Kind: "file", IsRunning: true, DurationText: "运行中", blockID: ev.BlockID}
		if tool.ID == "" {
			tool.ID = "tool-" + randomHex(6)
		}
	}
	if ev.ToolParentID != "" {
		tool.ParentID = ev.ToolParentID
	}
	if ev.ToolHookName != "" {
		tool.HookName = ev.ToolHookName
	}
	if ev.ToolAction != "" {
		tool.Action = ev.ToolAction
	}
	if ev.ToolTarget != "" {
		tool.Target = ev.ToolTarget
	}
	if ev.ToolSummary != "" {
		tool.Summary = ev.ToolSummary
	}
	if ev.ToolCommand != "" {
		tool.Command = ev.ToolCommand
	}
	if ev.Browser != nil {
		tool.Browser = ev.Browser
		tool.Output, tool.Command, tool.Summary, tool.Label = "", "", "", ev.ToolLabel
		tool.Images = nil
	}
	if ev.ToolImages != nil {
		tool.Images = slices.Clone(ev.ToolImages)
	}
	if ev.ToolExitCode != nil {
		tool.ExitCode = cloneIntPtr(ev.ToolExitCode)
	}
	if index < 0 || ev.Kind == agent.EventToolStart || tool.Label == "" {
		tool.Kind = firstNonEmptyStr(ev.ToolKind, tool.Kind)
		// Completion can supply only the raw tool name; retain its start label.
		tool.Label = firstNonEmptyStr(ev.ToolLabel, ev.ToolTarget, ev.ToolSummary, tool.Label, tool.Kind)
	}
	if ev.ToolDetail != "" || ev.ToolImages != nil {
		tool.Output = ev.ToolDetail
	}
	if ev.ToolMeta != "" {
		tool.DurationText = ev.ToolMeta
	}
	if ev.Kind == agent.EventToolEnd {
		tool.IsRunning = false
		tool.Failed = ev.ToolError || ev.ToolExitCode != nil && *ev.ToolExitCode != 0
		if ev.ToolMeta == "" {
			tool.DurationText = "0.2s"
		}
	}
	if index < 0 {
		r.appendActivity(m, tool)
	} else {
		m.Tools[index] = tool
	}
	return tool, true
}

// Keep detached snapshots immutable. Only a provider-supplied tool ID
// can associate an approval decision with a particular operation.
func (m *Message) resolveStageApproval(id, decision string) {
	for i, a := range m.pendingApprovals {
		if a.ID != id {
			continue
		}
		m.pendingApprovals = slices.Concat(m.pendingApprovals[:i], m.pendingApprovals[i+1:])
		if a.ToolID != "" {
			for j := range m.Tools {
				if m.Tools[j].ID == a.ToolID {
					m.Tools[j].Approval = decision
					break
				}
			}
		}
		return
	}
}

func presentMessage(m *Message) {
	if len(m.Questions) > 0 {
		m.Questions = slices.Clone(m.Questions)
		for i, q := range m.Questions {
			if q.Async && q.sourceEnd > 0 && q.sourceEnd <= len(m.Text) {
				m.Questions[i].AfterText = strings.TrimLeft(m.Text[q.sourceEnd:], "\r\n")
			}
		}
	}
	activities := slices.Clone(m.Tools)
	for i := range activities {
		if strings.TrimSpace(activities[i].Label) == "" {
			activities[i].Label = firstNonEmptyStr(activities[i].Summary, activities[i].Target, activities[i].Command, activities[i].Kind)
		}
	}
	m.SetTimelineActivities(activities, m.TimelineRecorded)
	m.Tools = slices.DeleteFunc(slices.Clone(activities), func(tool ToolCall) bool { return tool.Kind == "reasoning" })
}
