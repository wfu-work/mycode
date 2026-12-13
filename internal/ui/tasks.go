package mycodeui

import (
	"strings"

	"mycode/internal/agent"
	"mycode/internal/components"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) renderAgentTasks(pal components.Palette, pane *ChatPane, tab *ChatTab, t *Thread) {
	key := "tasks-" + pane.ID + "-" + tab.ID
	open := ui.NewSignal(false)
	components.GhostButton(pal, a.tf("chat.backgroundTasks", map[string]any{"count": len(t.tasks)}), icons.terminal, pal.TextSecondary, false).
		Key(key).OnClick(func() { open.Set(!open.Peek()) })
	ui.Show(open, func() {
		ui.ScrollView().Key(key+"-list").Style(style.Width(style.Fill), style.MaxHeight(148)).Children(func() {
			for _, task := range t.tasks {
				label := strings.TrimSpace(task.Label)
				if label == "" {
					label = task.ID
				}
				ui.Column().Key(key+"-"+task.ID).Style(style.Width(style.Fill), style.Gap(4), style.Padding(4, 0)).Children(func() {
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8)).Children(func() {
						ui.Text(label).Style(style.FontSize(12), style.TextColor(pal.Text), style.Grow(1), style.MinWidth(0), style.SingleLine(true))
						components.GhostButton(pal, a.t("chat.stopTask"), nil, pal.Danger, false).Key(key + "-stop-" + task.ID).
							OnClick(func() { a.stopAgentTask(t, task.ID) })
					})
					ui.Text(func() string { a.trackChat(&t.outputRev); return t.taskOutput(task) }).Selectable().
						Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.TextColor(pal.TextSecondary))
				})
			}
		})
	})
}

func matchesTask(id string, task agent.BackgroundTask) bool {
	return id != "" && (id == task.ToolID || id == "task-"+task.ID)
}

func (t *Thread) updateTasks(m *Message, tasks []agent.BackgroundTask) {
	t.tasks = tasks
	if m.Tools == nil {
		return
	}
	// A tool handed off to the provider is no longer foreground work.
	// Only a real tool result can say whether it failed or was stopped.
	for _, item := range m.Tools.Items {
		if !item.Running {
			continue
		}
		for _, task := range tasks {
			if matchesTask(item.ID, task) {
				item.Running, item.Meta = false, ""
				break
			}
		}
	}
	updateToolGroupLabel(m.Tools)
}

func (t *Thread) taskTool(task agent.BackgroundTask, id string) (*Message, *ToolCallItem) {
	for i := len(t.Messages) - 1; i >= 0; i-- {
		if tools := t.Messages[i].Tools; tools != nil {
			for _, item := range tools.Items {
				if matchesTask(item.ID, task) && (id == "" || item.ID == id) {
					return t.Messages[i], item
				}
			}
		}
	}
	return nil, nil
}

func (t *Thread) taskOutput(task agent.BackgroundTask) string {
	if _, item := t.taskTool(task, ""); item != nil {
		return item.Detail
	}
	return ""
}

func (a *App) stopAgentTask(t *Thread, id string) {
	handle := t.RunHandle
	go func() {
		if !handle.StopTask(id) {
			a.runOnUI(func() {
				if t.RunHandle == handle {
					a.toast(a.t("chat.stopTaskFailed"))
				}
			})
		}
	}()
}

// A completed reply can still own a live task monitor. A normal follow-up
// must reach the same provider without waiting for a long-lived command.
func (t *Thread) monitoringTasks() bool {
	return len(t.tasks) > 0 && t.runningMessage != nil && t.runningMessage.activityComplete && t.Status == StatusRunning && t.RunHandle != nil
}

func (a *App) continueWithTasks(tab *ChatTab, t *Thread, msg QueuedMessage) bool {
	// Goal commands must go through the provider's command path, even when
	// the queue drains because a task monitor became available.
	if agent.IsGoalCommand(agent.Provider(t.Provider), msg.Text) {
		return false
	}
	if msg.PermissionMode != "" && msg.PermissionMode != t.Mode {
		return false
	}
	if t.background != nil {
		if len(t.background.steering) > 0 {
			return false
		}
		a.steerBackgroundRun(t, msg)
		return true
	}
	return a.trySteerActiveRun(tab, t, t.runningMessage, msg)
}
