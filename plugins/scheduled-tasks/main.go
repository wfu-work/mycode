package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

func buildServer(in io.Reader, out io.Writer, sched *taskScheduler) *sidecar.Server {
	srv := sidecar.NewServer(in, out)
	uiState := newTasksUIState()

	refreshWorkspace := func(ctx context.Context) {
		names, agents := sched.WorkspaceSnapshotData(ctx)
		uiState.mu.Lock()
		uiState.cachedRepos = names
		uiState.cachedAgents = agents
		uiState.mu.Unlock()
	}

	srv.OnInit(func(ctx context.Context, init sidecar.InitParams) error {
		sched.applyConfig(init.Config)
		if sched.kv == nil {
			sched.kv = srv.Host()
		}
		if sched.hostDispatchFn == nil {
			sched.hostDispatchFn = srv.Host().TaskDispatch
		}
		if sched.notifyFn == nil {
			sched.notifyFn = srv.Host().Notify
		}
		if sched.workspaceInfoFn == nil {
			sched.workspaceInfoFn = srv.Host().WorkspaceInfo
		}
		return nil
	})

	srv.Handle("task.cron", func(ctx context.Context, _ json.RawMessage) (any, error) {
		sched.EnsureLoaded(ctx)
		runs := sched.Tick(ctx)
		return map[string]any{"ok": true, "runs": runs}, nil
	})

	srv.Handle("tasks.list", func(ctx context.Context, _ json.RawMessage) (any, error) {
		sched.EnsureLoaded(ctx)
		return map[string]any{"tasks": sched.ListTasks(), "history": sched.RecentHistory(30)}, nil
	})

	srv.Handle("tasks.create", func(ctx context.Context, params json.RawMessage) (any, error) {
		sched.EnsureLoaded(ctx)
		var in ScheduledTask
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: err.Error()}
		}
		return sched.CreateTask(in)
	})

	srv.Handle("tasks.run_now", func(ctx context.Context, params json.RawMessage) (any, error) {
		sched.EnsureLoaded(ctx)
		var p struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(params, &p); err != nil || strings.TrimSpace(p.ID) == "" {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: "id is required"}
		}
		return sched.RunNow(ctx, p.ID)
	})

	srv.HandleComposerCommand(func(ctx context.Context, req sidecar.ComposerCommandInvokeRequest) (*sidecar.ComposerCommandInvokeResponse, error) {
		if req.Name != "schedule" {
			return &sidecar.ComposerCommandInvokeResponse{Handled: false}, nil
		}
		sched.EnsureLoaded(ctx)
		args := strings.TrimSpace(req.Args)
		if args == "" || strings.EqualFold(args, "list") {
			cnt := len(sched.ListTasks())
			return &sidecar.ComposerCommandInvokeResponse{
				Handled:       true,
				OpenPluginTab: &sdui.PluginTabTarget{PluginID: "mycode-scheduled-tasks", Route: "tasks"},
				Toast:         sdui.ToastBi(fmt.Sprintf("当前共有 %d 个定时任务", cnt), fmt.Sprintf("%d scheduled task(s)", cnt), sdui.ToneNeutral),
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
			Toast:         sdui.ToastBi(fmt.Sprintf("已创建定时任务「%s」", created.Name), fmt.Sprintf("Scheduled %q (%s)", created.Name, created.Kind), sdui.ToneSuccess),
		}, nil
	})

	srv.HandleUI(
		func(ctx context.Context, req sdui.ViewRequest) (*sdui.UIResponse, error) {
			sched.EnsureLoaded(ctx)
			if req.Kind != "slot" && req.SlotID == "" {
				refreshWorkspace(ctx)
			}
			if req.Kind == "settings" || strings.HasPrefix(req.ViewID, "settings:") {
				return renderSettingsView(ctx, sched, uiState), nil
			}
			return renderTasksView(req, sched, uiState), nil
		},
		func(ctx context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			sched.EnsureLoaded(ctx)
			if isSettingsEvent(ev) {
				refreshWorkspace(ctx)
				return handleSettingsEvent(ctx, ev, sched, uiState), nil
			}
			pageReq := sdui.ViewRequest{Kind: "page", Route: "tasks"}

			switch {
			case ev.ActionID == "open_tasks_page":
				return &sdui.UIResponse{
					OpenPluginTab: &sdui.PluginTabTarget{PluginID: "mycode-scheduled-tasks", Route: "tasks"},
				}, nil

			case ev.ActionID == "refresh":
				refreshWorkspace(ctx)
				resp := renderTasksView(pageReq, sched, uiState)
				resp.Toast = sdui.ToastBi("已刷新定时任务状态", "Refreshed scheduled tasks", sdui.ToneNeutral)
				return resp, nil

			case ev.ActionID == "toggle_editor":
				refreshWorkspace(ctx)
				uiState.mu.Lock()
				if uiState.editorOpen && uiState.editingID == "" {
					uiState.editorOpen = false
				} else {
					uiState.resetDraftWithConfigLocked(sched.now().UTC(), sched.Config())
					uiState.editorOpen = true
					uiState.activeTab = 0
				}
				uiState.mu.Unlock()
				return renderTasksView(pageReq, sched, uiState), nil

			case ev.ActionID == "open_editor":
				refreshWorkspace(ctx)
				uiState.mu.Lock()
				uiState.resetDraftWithConfigLocked(sched.now().UTC(), sched.Config())
				uiState.editorOpen = true
				uiState.activeTab = 0
				uiState.mu.Unlock()
				return renderTasksView(pageReq, sched, uiState), nil

			case ev.ActionID == "close_editor":
				uiState.mu.Lock()
				uiState.editorOpen = false
				uiState.editingID = ""
				uiState.mu.Unlock()
				return renderTasksView(pageReq, sched, uiState), nil

			case ev.ActionID == "switch_tab":
				if idx, ok := formInt(ev.FormValues, "active_tab"); ok && idx >= 0 && idx <= 2 {
					uiState.mu.Lock()
					uiState.activeTab = idx
					uiState.mu.Unlock()
				}
				return renderTasksView(pageReq, sched, uiState), nil

			case ev.ActionID == "goto_templates":
				uiState.mu.Lock()
				uiState.activeTab = 2
				uiState.formRev++
				uiState.mu.Unlock()
				return renderTasksView(pageReq, sched, uiState), nil

			case ev.ActionID == "goto_tasks":
				uiState.mu.Lock()
				uiState.activeTab = 0
				uiState.formRev++
				uiState.mu.Unlock()
				return renderTasksView(pageReq, sched, uiState), nil

			case strings.HasPrefix(ev.ActionID, "filter_tasks:"):
				if idx, err := strconv.Atoi(strings.TrimPrefix(ev.ActionID, "filter_tasks:")); err == nil && idx >= 0 && idx <= 3 {
					uiState.mu.Lock()
					uiState.taskFilter = idx
					uiState.mu.Unlock()
				}
				return renderTasksView(pageReq, sched, uiState), nil

			case strings.HasPrefix(ev.ActionID, "filter_history:"):
				if idx, err := strconv.Atoi(strings.TrimPrefix(ev.ActionID, "filter_history:")); err == nil && idx >= 0 && idx <= 3 {
					uiState.mu.Lock()
					uiState.histFilter = idx
					uiState.mu.Unlock()
				}
				return renderTasksView(pageReq, sched, uiState), nil

			case strings.HasPrefix(ev.ActionID, "task_history:"):
				id := strings.TrimPrefix(ev.ActionID, "task_history:")
				uiState.mu.Lock()
				uiState.histTaskID = id
				uiState.histFilter = 0
				uiState.activeTab = 1
				uiState.formRev++
				uiState.mu.Unlock()
				return renderTasksView(pageReq, sched, uiState), nil

			case ev.ActionID == "clear_hist_task":
				uiState.mu.Lock()
				uiState.histTaskID = ""
				uiState.mu.Unlock()
				return renderTasksView(pageReq, sched, uiState), nil

			case ev.ActionID == "clear_history":
				uiState.mu.Lock()
				tid := uiState.histTaskID
				uiState.mu.Unlock()
				removed := sched.ClearHistory(tid)
				resp := renderTasksView(pageReq, sched, uiState)
				resp.Toast = sdui.ToastBi(
					fmt.Sprintf("已清空 %d 条执行记录", removed),
					fmt.Sprintf("Cleared %d run record(s)", removed),
					sdui.ToneNeutral,
				)
				return resp, nil

			case ev.ActionID == "select_kind":
				uiState.mu.Lock()
				prevKind := uiState.draftKindIdx
				uiState.snapshotDraftFromFormLocked(ev.FormValues)
				if uiState.draftKindIdx != prevKind {
					nextKind := kindFromIdx(uiState.draftKindIdx)
					if nextKind == ScheduleAt {
						if strings.TrimSpace(uiState.draftRunAt) == "" {
							uiState.draftRunAt = defaultRunAtValue(sched.now().UTC(), uiState.draftTimezone)
						}
					} else {
						uiState.draftSchedule = defaultSpecForKind(nextKind)
					}
					uiState.formRev++
				}
				uiState.mu.Unlock()
				return renderTasksView(pageReq, sched, uiState), nil

			case ev.ActionID == "select_agent" || ev.ActionID == "project_changed":
				uiState.mu.Lock()
				uiState.snapshotDraftFromFormLocked(ev.FormValues)
				uiState.mu.Unlock()
				return renderTasksView(pageReq, sched, uiState), nil

			case strings.HasPrefix(ev.ActionID, "preset_schedule:"):
				spec := strings.TrimPrefix(ev.ActionID, "preset_schedule:")
				uiState.mu.Lock()
				uiState.snapshotDraftFromFormLocked(ev.FormValues)
				if kindFromIdx(uiState.draftKindIdx) == ScheduleAt {
					tz := uiState.draftTimezone
					if strings.TrimSpace(tz) == "" {
						tz = defaultTimezone()
					}
					if ts, err := parseAtTime(spec, tz, sched.now().UTC()); err == nil {
						uiState.draftRunAt = ts.In(loadLocationOrLocal(tz)).Format("2006-01-02 15:04")
					} else {
						uiState.draftRunAt = defaultRunAtValue(sched.now().UTC(), tz)
					}
				} else {
					uiState.draftSchedule = spec
				}
				uiState.formRev++
				uiState.mu.Unlock()
				return renderTasksView(pageReq, sched, uiState), nil

			case strings.HasPrefix(ev.ActionID, "select_project:"):
				proj := strings.TrimPrefix(ev.ActionID, "select_project:")
				uiState.mu.Lock()
				uiState.snapshotDraftFromFormLocked(ev.FormValues)
				uiState.draftProject = proj
				uiState.formRev++
				uiState.mu.Unlock()
				return renderTasksView(pageReq, sched, uiState), nil

			case strings.HasPrefix(ev.ActionID, "apply_tpl:"):
				tplID := strings.TrimPrefix(ev.ActionID, "apply_tpl:")
				tpl, ok := findTemplateByID(tplID)
				if ok {
					refreshWorkspace(ctx)
					uiState.mu.Lock()
					uiState.draftTimezone = sched.EffectiveDefaultTimezone()
					if sched.Config().DefaultWorkspacePolicy == "active_project" && len(uiState.cachedRepos) > 0 && uiState.draftProject == "" {
						uiState.draftProject = uiState.cachedRepos[0]
					}
					uiState.loadTemplateLocked(tpl, sched.now().UTC())
					uiState.mu.Unlock()
					resp := renderTasksView(pageReq, sched, uiState)
					resp.Toast = sdui.ToastBi("已套用模板「"+tpl.TitleZh+"」，可微调后保存", "Loaded template: "+tpl.TitleEn, sdui.ToneAccent)
					return resp, nil
				}
				return renderTasksView(pageReq, sched, uiState), nil

			case strings.HasPrefix(ev.ActionID, "quick_create_tpl:"):
				tplID := strings.TrimPrefix(ev.ActionID, "quick_create_tpl:")
				tpl, ok := findTemplateByID(tplID)
				if !ok {
					return renderTasksView(pageReq, sched, uiState), nil
				}
				refreshWorkspace(ctx)
				defProj := ""
				if sched.Config().DefaultWorkspacePolicy == "active_project" {
					uiState.mu.Lock()
					if len(uiState.cachedRepos) > 0 {
						defProj = uiState.cachedRepos[0]
					}
					uiState.mu.Unlock()
				}
				task, err := buildTaskFromSpec(sched.now().UTC(), tpl.TitleZh, tpl.Kind, tpl.ScheduleSpec, sched.EffectiveDefaultTimezone(), defProj, "", tpl.PromptZh)
				if err != nil {
					resp := renderTasksView(pageReq, sched, uiState)
					resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
					return resp, nil
				}
				created, err := sched.CreateTask(task)
				uiState.mu.Lock()
				if err == nil {
					uiState.activeTab = 0
					uiState.formRev++
				}
				uiState.mu.Unlock()
				resp := renderTasksView(pageReq, sched, uiState)
				if err != nil {
					resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else {
					resp.Toast = sdui.ToastBi("已一键创建定时任务「"+created.Name+"」", "Created task "+created.Name, sdui.ToneSuccess)
				}
				return resp, nil

			case ev.ActionID == "submit_task" || ev.ActionID == "create_task":
				uiState.mu.Lock()
				uiState.snapshotDraftFromFormLocked(ev.FormValues)
				editingID := uiState.editingID
				name := uiState.draftName
				kind := kindFromIdx(uiState.draftKindIdx)
				if ev.ActionID == "create_task" {
					if rawKind, ok := ev.FormValues["kind"].(string); ok && strings.TrimSpace(rawKind) != "" {
						kind = ScheduleKind(strings.TrimSpace(rawKind))
					} else if _, hasIdx := formInt(ev.FormValues, "kind_idx"); !hasIdx {
						kind = ScheduleEvery
					}
				}
				spec := uiState.draftSchedule
				if kind == ScheduleAt {
					if v, ok := ev.FormValues["run_at"].(string); ok && strings.TrimSpace(v) != "" {
						spec = v
					} else if v, ok := ev.FormValues["schedule"].(string); ok && strings.TrimSpace(v) != "" {
						spec = v
					} else {
						spec = uiState.draftRunAt
					}
				}
				tz := uiState.draftTimezone
				if strings.TrimSpace(tz) == "" {
					tz = sched.EffectiveDefaultTimezone()
				}
				proj := uiState.draftProject
				agentName := strings.TrimSpace(uiState.draftAgentID)
				prompt := uiState.draftPrompt
				uiState.mu.Unlock()

				task, err := buildTaskFromSpec(sched.now().UTC(), name, kind, spec, tz, proj, agentName, prompt)
				if err != nil {
					resp := renderTasksView(pageReq, sched, uiState)
					resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
					return resp, nil
				}

				var saved ScheduledTask
				if editingID != "" {
					saved, err = sched.UpdateTask(editingID, task)
				} else {
					saved, err = sched.CreateTask(task)
				}
				if err != nil {
					resp := renderTasksView(pageReq, sched, uiState)
					resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
					return resp, nil
				}

				uiState.mu.Lock()
				uiState.resetDraftLocked(sched.now().UTC())
				uiState.editorOpen = false
				uiState.activeTab = 0
				uiState.mu.Unlock()

				resp := renderTasksView(pageReq, sched, uiState)
				if editingID != "" {
					resp.Toast = sdui.ToastBi("已保存定时任务「"+saved.Name+"」", "Updated task "+saved.Name, sdui.ToneSuccess)
				} else {
					resp.Toast = sdui.ToastBi("已创建定时任务「"+saved.Name+"」", "Created task "+saved.Name, sdui.ToneSuccess)
				}
				return resp, nil

			case strings.HasPrefix(ev.ActionID, "edit:"):
				id := strings.TrimPrefix(ev.ActionID, "edit:")
				if t, ok := sched.GetTask(id); ok {
					refreshWorkspace(ctx)
					uiState.mu.Lock()
					uiState.loadTaskForEditLocked(t, sched.now().UTC())
					uiState.mu.Unlock()
				}
				return renderTasksView(pageReq, sched, uiState), nil

			case strings.HasPrefix(ev.ActionID, "toggle:"):
				id := strings.TrimPrefix(ev.ActionID, "toggle:")
				t, ok := sched.ToggleTask(id)
				resp := renderTasksView(pageReq, sched, uiState)
				if ok {
					if t.Enabled {
						resp.Toast = sdui.ToastBi("已启用「"+t.Name+"」", "Resumed "+t.Name, sdui.ToneSuccess)
					} else {
						resp.Toast = sdui.ToastBi("已暂停「"+t.Name+"」", "Paused "+t.Name, sdui.ToneNeutral)
					}
				}
				return resp, nil

			case strings.HasPrefix(ev.ActionID, "run:"):
				id := strings.TrimPrefix(ev.ActionID, "run:")
				rec, err := sched.RunNow(ctx, id)
				resp := renderTasksView(pageReq, sched, uiState)
				if err != nil {
					resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else if rec.Status == "error" {
					resp.Toast = sdui.ToastBi(
						fmt.Sprintf("「%s」执行失败：%s", rec.TaskName, rec.Detail),
						fmt.Sprintf("Run %s failed: %s", rec.TaskName, rec.Detail),
						sdui.ToneDanger,
					)
				} else {
					stZh, stEn, tone := statusLabelBi(rec.Status)
					resp.Toast = sdui.ToastBi(
						fmt.Sprintf("已执行「%s」：%s", rec.TaskName, stZh),
						fmt.Sprintf("Run %s: %s", rec.TaskName, stEn),
						tone,
					)
				}
				return resp, nil

			case strings.HasPrefix(ev.ActionID, "delete:"):
				id := strings.TrimPrefix(ev.ActionID, "delete:")
				name := ""
				if t, ok := sched.GetTask(id); ok {
					name = t.Name
				}
				sched.DeleteTask(id)
				uiState.mu.Lock()
				if uiState.editingID == id {
					uiState.editingID = ""
					uiState.editorOpen = false
				}
				if uiState.histTaskID == id {
					uiState.histTaskID = ""
				}
				uiState.mu.Unlock()
				resp := renderTasksView(pageReq, sched, uiState)
				if name != "" {
					resp.Toast = sdui.ToastBi("已删除定时任务「"+name+"」", "Deleted task "+name, sdui.ToneNeutral)
				}
				return resp, nil

			case strings.HasPrefix(ev.ActionID, "open_thread:"):
				tid := strings.TrimSpace(strings.TrimPrefix(ev.ActionID, "open_thread:"))
				resp := renderTasksView(pageReq, sched, uiState)
				if tid != "" {
					resp.OpenThreadID = tid
				}
				return resp, nil
			}
			return renderTasksView(pageReq, sched, uiState), nil
		},
	)
	return srv
}

func buildTaskFromSpec(now time.Time, name string, kind ScheduleKind, spec, tz, project, agent, prompt string) (ScheduledTask, error) {
	task := ScheduledTask{
		Name:     strings.TrimSpace(name),
		Kind:     kind,
		Timezone: strings.TrimSpace(tz),
		Project:  strings.TrimSpace(project),
		Agent:    strings.TrimSpace(agent),
		Prompt:   strings.TrimSpace(prompt),
	}
	if task.Timezone == "" {
		task.Timezone = defaultTimezone()
	}
	switch kind {
	case ScheduleEvery:
		dur, err := parseEveryDuration(spec)
		if err != nil {
			return ScheduledTask{}, err
		}
		task.IntervalSeconds = int64(dur / time.Second)
	case ScheduleCron:
		task.CronExpr = strings.TrimSpace(spec)
	case ScheduleAt:
		ts, err := parseAtTime(spec, task.Timezone, now)
		if err != nil {
			return ScheduledTask{}, err
		}
		task.RunAt = &ts
	default:
		return ScheduledTask{}, fmt.Errorf("unsupported schedule kind %q", kind)
	}
	return task, nil
}

func parseSlashSchedule(sched *taskScheduler, raw, project string) (ScheduledTask, error) {
	parts := strings.Fields(raw)
	if len(parts) < 3 {
		return ScheduledTask{}, fmt.Errorf("用法：/schedule every 30m <提示词> | cron 0 9 * * 1-5 <提示词> | at +1h <提示词>")
	}
	switch strings.ToLower(parts[0]) {
	case "every":
		dur, err := parseEveryDuration(parts[1])
		if err != nil {
			return ScheduledTask{}, err
		}
		return sched.CreateTask(ScheduledTask{
			Kind:            ScheduleEvery,
			IntervalSeconds: int64(dur / time.Second),
			Project:         project,
			Prompt:          strings.Join(parts[2:], " "),
		})
	case "at":
		ts, err := parseAtTime(parts[1], defaultTimezone(), sched.now().UTC())
		if err != nil {
			return ScheduledTask{}, err
		}
		return sched.CreateTask(ScheduledTask{
			Kind:    ScheduleAt,
			RunAt:   &ts,
			Project: project,
			Prompt:  strings.Join(parts[2:], " "),
		})
	case "cron":
		if len(parts) < 7 {
			return ScheduledTask{}, fmt.Errorf("用法：/schedule cron <分> <时> <日> <月> <周> <提示词>")
		}
		return sched.CreateTask(ScheduledTask{
			Kind:     ScheduleCron,
			CronExpr: strings.Join(parts[1:6], " "),
			Project:  project,
			Prompt:   strings.Join(parts[6:], " "),
		})
	default:
		return ScheduledTask{}, fmt.Errorf("未知调度模式 %q（请使用 every、cron 或 at）", parts[0])
	}
}

func main() {
	srv := buildServer(os.Stdin, os.Stdout, newTaskScheduler(""))
	_ = srv.Serve(context.Background())
}
