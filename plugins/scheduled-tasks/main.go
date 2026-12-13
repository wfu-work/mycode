package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

func buildServer(in io.Reader, out io.Writer, sched *taskScheduler) *sidecar.Server {
	srv := sidecar.NewServer(in, out)
	srv.OnInit(func(_ context.Context, init sidecar.InitParams) error {
		sched.applyConfig(init.Config)
		return nil
	})

	srv.Handle("task.cron", func(ctx context.Context, _ json.RawMessage) (any, error) {
		runs := sched.Tick(ctx)
		return map[string]any{"ok": true, "runs": runs}, nil
	})

	srv.Handle("tasks.list", func(_ context.Context, _ json.RawMessage) (any, error) {
		return map[string]any{"tasks": sched.ListTasks(), "history": sched.RecentHistory(30)}, nil
	})

	srv.Handle("tasks.create", func(_ context.Context, params json.RawMessage) (any, error) {
		var in ScheduledTask
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: err.Error()}
		}
		return sched.CreateTask(in)
	})

	srv.Handle("tasks.run_now", func(ctx context.Context, params json.RawMessage) (any, error) {
		var p struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(params, &p); err != nil || strings.TrimSpace(p.ID) == "" {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: "id is required"}
		}
		return sched.RunNow(ctx, p.ID)
	})

	srv.HandleComposerCommand(func(_ context.Context, req sidecar.ComposerCommandInvokeRequest) (*sidecar.ComposerCommandInvokeResponse, error) {
		if req.Name != "schedule" {
			return &sidecar.ComposerCommandInvokeResponse{Handled: false}, nil
		}
		args := strings.TrimSpace(req.Args)
		if args == "" || strings.EqualFold(args, "list") {
			return &sidecar.ComposerCommandInvokeResponse{
				Handled:       true,
				OpenPluginTab: &sdui.PluginTabTarget{PluginID: "mycode-scheduled-tasks", Route: "tasks"},
				Toast:         &sdui.ToastMessage{Text: fmt.Sprintf("%d scheduled task(s)", len(sched.ListTasks())), Tone: sdui.ToneNeutral},
			}, nil
		}
		created, err := parseSlashSchedule(sched, args, req.WorktreePath)
		if err != nil {
			return &sidecar.ComposerCommandInvokeResponse{
				Handled: true,
				Toast:   &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger},
			}, nil
		}
		return &sidecar.ComposerCommandInvokeResponse{
			Handled:       true,
			OpenPluginTab: &sdui.PluginTabTarget{PluginID: "mycode-scheduled-tasks", Route: "tasks"},
			Toast:         &sdui.ToastMessage{Text: fmt.Sprintf("Scheduled %q (%s)", created.Name, created.Kind), Tone: sdui.ToneSuccess},
		}, nil
	})

	srv.HandleUI(
		func(_ context.Context, req sdui.ViewRequest) (*sdui.UIResponse, error) {
			return renderTasksView(req, sched), nil
		},
		func(ctx context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			switch {
			case ev.ActionID == "create_task":
				kind := ScheduleEvery
				if k, ok := ev.FormValues["kind"].(string); ok && strings.TrimSpace(k) != "" {
					kind = ScheduleKind(strings.TrimSpace(k))
				}
				prompt, _ := ev.FormValues["prompt"].(string)
				expr, _ := ev.FormValues["schedule"].(string)
				tz, _ := ev.FormValues["timezone"].(string)
				proj, _ := ev.FormValues["project"].(string)
				task := ScheduledTask{Kind: kind, Prompt: prompt, Project: proj, Timezone: tz}
				switch kind {
				case ScheduleEvery:
					if dur, err := time.ParseDuration(strings.TrimSpace(expr)); err == nil {
						task.IntervalSeconds = int64(dur / time.Second)
					} else {
						task.IntervalSeconds = int64(MinEveryInterval / time.Second)
					}
				case ScheduleCron:
					task.CronExpr = expr
				case ScheduleAt:
					if ts, err := time.Parse(time.RFC3339, strings.TrimSpace(expr)); err == nil {
						task.RunAt = &ts
					}
				}
				created, err := sched.CreateTask(task)
				resp := renderTasksView(sdui.ViewRequest{Kind: "page", Route: "tasks"}, sched)
				if err != nil {
					resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else {
					resp.Toast = &sdui.ToastMessage{Text: "Created task " + created.Name, Tone: sdui.ToneSuccess}
				}
				return resp, nil

			case strings.HasPrefix(ev.ActionID, "toggle:"):
				id := strings.TrimPrefix(ev.ActionID, "toggle:")
				sched.ToggleTask(id)
				return renderTasksView(sdui.ViewRequest{Kind: "page", Route: "tasks"}, sched), nil

			case strings.HasPrefix(ev.ActionID, "run:"):
				id := strings.TrimPrefix(ev.ActionID, "run:")
				rec, err := sched.RunNow(ctx, id)
				resp := renderTasksView(sdui.ViewRequest{Kind: "page", Route: "tasks"}, sched)
				if err != nil {
					resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else {
					resp.Toast = &sdui.ToastMessage{Text: fmt.Sprintf("Run %s: %s", rec.TaskName, rec.Status), Tone: sdui.ToneSuccess}
				}
				return resp, nil

			case strings.HasPrefix(ev.ActionID, "delete:"):
				id := strings.TrimPrefix(ev.ActionID, "delete:")
				sched.DeleteTask(id)
				return renderTasksView(sdui.ViewRequest{Kind: "page", Route: "tasks"}, sched), nil
			}
			return renderTasksView(sdui.ViewRequest{Kind: "page", Route: "tasks"}, sched), nil
		},
	)
	return srv
}

func parseSlashSchedule(sched *taskScheduler, raw, project string) (ScheduledTask, error) {
	parts := strings.Fields(raw)
	if len(parts) < 3 {
		return ScheduledTask{}, fmt.Errorf("usage: /schedule every 30m <prompt> | at <RFC3339> <prompt>")
	}
	switch strings.ToLower(parts[0]) {
	case "every":
		dur, err := time.ParseDuration(parts[1])
		if err != nil {
			return ScheduledTask{}, fmt.Errorf("invalid interval %q (e.g. 15m, 1h)", parts[1])
		}
		return sched.CreateTask(ScheduledTask{
			Kind:            ScheduleEvery,
			IntervalSeconds: int64(dur / time.Second),
			Project:         project,
			Prompt:          strings.Join(parts[2:], " "),
		})
	case "at":
		ts, err := time.Parse(time.RFC3339, parts[1])
		if err != nil {
			return ScheduledTask{}, fmt.Errorf("invalid RFC3339 timestamp %q", parts[1])
		}
		return sched.CreateTask(ScheduledTask{
			Kind:    ScheduleAt,
			RunAt:   &ts,
			Project: project,
			Prompt:  strings.Join(parts[2:], " "),
		})
	case "cron":
		if len(parts) < 7 {
			return ScheduledTask{}, fmt.Errorf("usage: /schedule cron <min> <hr> <dom> <mon> <dow> <prompt>")
		}
		return sched.CreateTask(ScheduledTask{
			Kind:     ScheduleCron,
			CronExpr: strings.Join(parts[1:6], " "),
			Project:  project,
			Prompt:   strings.Join(parts[6:], " "),
		})
	default:
		return ScheduledTask{}, fmt.Errorf("unknown schedule mode %q (use every, cron, or at)", parts[0])
	}
}

func renderTasksView(req sdui.ViewRequest, sched *taskScheduler) *sdui.UIResponse {
	tasks := sched.ListTasks()
	history := sched.RecentHistory(15)
	enabledCount := 0
	for _, t := range tasks {
		if t.Enabled {
			enabledCount++
		}
	}

	if req.Kind == "slot" || req.SlotID == sdui.SlotSidebarFooterWidgets {
		tone := sdui.ToneNeutral
		if enabledCount > 0 {
			tone = sdui.ToneAccent
		}
		pill := sdui.StatusPill("sched-footer-pill", fmt.Sprintf("Tasks %d", enabledCount), tone)
		return &sdui.UIResponse{Root: &pill}
	}

	taskRows := make([][]string, 0, len(tasks))
	for _, t := range tasks {
		spec := t.CronExpr
		if t.Kind == ScheduleEvery {
			spec = fmt.Sprintf("every %dm", t.IntervalSeconds/60)
		} else if t.Kind == ScheduleAt && t.RunAt != nil {
			spec = t.RunAt.Format(time.RFC3339)
		}
		nextStr := "-"
		if t.NextRunAt != nil {
			nextStr = t.NextRunAt.Format("01-02 15:04 UTC")
		}
		state := "Paused"
		if t.Enabled {
			state = "Active"
		}
		taskRows = append(taskRows, []string{t.Name, spec, state, nextStr, t.LastStatus})
	}
	if len(taskRows) == 0 {
		taskRows = append(taskRows, []string{"No tasks yet", "Use /schedule or the form above", "-", "-", "-"})
	}

	histRows := make([][]string, 0, len(history))
	for _, r := range history {
		histRows = append(histRows, []string{r.RanAt.Format("15:04:05"), r.TaskName, r.Status, r.Detail})
	}
	if len(histRows) == 0 {
		histRows = append(histRows, []string{"-", "No runs recorded yet", "-", "-"})
	}

	root := sdui.Column("sched-root", 14,
		sdui.Text("sched-title", "Scheduled Tasks & Automated Inspections", 15, false),
		sdui.Grid("sched-kpis", 3, 10,
			sdui.KpiMetric("sched-kpi-active", "Active Tasks", fmt.Sprintf("%d / %d", enabledCount, len(tasks)), "Cron · Every (>=5m) · At", sdui.ToneAccent),
			sdui.KpiMetric("sched-kpi-grace", "Missed-Run Grace", "10m", "Auto-skip stale runs after sleep", sdui.ToneNeutral),
			sdui.KpiMetric("sched-kpi-runs", "Recent Runs", fmt.Sprintf("%d", len(history)), "Cross-process lock + wake-lock", sdui.ToneSuccess),
		),
		sdui.Card("sched-create-card", "New Scheduled Task", "Supports 5-field Cron + IANA timezone, Every (>=5m), or one-shot At",
			sdui.Input("sched-in-spec", "schedule", "Schedule", "30m or 0 9 * * 1-5", "30m"),
			sdui.Input("sched-in-tz", "timezone", "IANA Timezone", "Asia/Shanghai or UTC", "UTC"),
			sdui.Input("sched-in-prompt", "prompt", "Agent Prompt", "Run test suite and summarize regressions", ""),
			sdui.Button("sched-create-btn", "Create Task", "primary", "create_task"),
		),
		sdui.Card("sched-list-card", "Configured Routines", "Dispatched via MyCode /api/v1/desktop/rpc",
			sdui.DataTable("sched-tasks-table", []string{"Name", "Schedule", "State", "Next Run", "Last"}, taskRows),
		),
		sdui.Card("sched-hist-card", "Execution History", "Includes ok, missed, locked, and error outcomes",
			sdui.DataTable("sched-hist-table", []string{"Time", "Task", "Status", "Detail"}, histRows),
		),
	)
	return &sdui.UIResponse{Root: &root}
}

func main() {
	srv := buildServer(os.Stdin, os.Stdout, newTaskScheduler(""))
	_ = srv.Serve(context.Background())
}
