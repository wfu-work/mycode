package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/plugintest"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

type memKVStore struct {
	mu   sync.Mutex
	data map[string][]byte
}

func (m *memKVStore) KVGet(_ context.Context, col, key string) ([]byte, int64, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.data[col+":"+key]
	if !ok {
		return nil, 0, false, nil
	}
	return append([]byte(nil), v...), 1, true, nil
}

func (m *memKVStore) KVPut(_ context.Context, col, key string, value []byte, _ *int64, _ int64) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.data == nil {
		m.data = make(map[string][]byte)
	}
	m.data[col+":"+key] = append([]byte(nil), value...)
	return 1, nil
}

func TestScheduledTasksCronEveryFloorGraceLockAndWakeLock(t *testing.T) {
	plugintest.ValidateManifestFile(t, "manifest.json")

	var dispatched atomic.Int32
	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dispatched.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"result":  map[string]any{"id": "th-sched-1"},
		})
	}))
	defer mockSrv.Close()

	var wakeAcquired, wakeReleased atomic.Int32
	now := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)

	sched := newTaskScheduler(t.TempDir())
	sched.client = mockSrv.Client()
	sched.nowFn = func() time.Time { return now }
	sched.wakeLockFn = func() func() {
		wakeAcquired.Add(1)
		return func() { wakeReleased.Add(1) }
	}
	sched.applyConfig(map[string]any{
		"mycode_server_url": mockSrv.URL,
		"default_agent":     "codex",
		"prevent_sleep":     true,
	})

	// 1. Every enforces >= 5 minute safety floor.
	everyTask, err := sched.CreateTask(ScheduledTask{
		Kind:            ScheduleEvery,
		IntervalSeconds: 30, // too short -> raised to 300s
		Prompt:          "Check CI status",
	})
	if err != nil {
		t.Fatalf("CreateTask every: %v", err)
	}
	if everyTask.IntervalSeconds != 300 {
		t.Fatalf("expected 5m floor (300s), got %ds", everyTask.IntervalSeconds)
	}

	// 2. Cron with IANA timezone Asia/Shanghai (UTC+8): 18:00 CST == 10:00 UTC.
	cronTask, err := sched.CreateTask(ScheduledTask{
		Kind:     ScheduleCron,
		CronExpr: "0 18 * * *",
		Timezone: "Asia/Shanghai",
		Prompt:   "Daily summary",
	})
	if err != nil {
		t.Fatalf("CreateTask cron: %v", err)
	}
	if cronTask.NextRunAt == nil || cronTask.NextRunAt.Hour() != 10 || cronTask.NextRunAt.Minute() != 0 {
		t.Fatalf("expected next cron run at 10:00 UTC (18:00 Asia/Shanghai), got %v", cronTask.NextRunAt)
	}

	// 3. Advance 6 minutes -> everyTask (due at +5m) is within 10m grace -> executes with wake-lock.
	now = now.Add(6 * time.Minute)
	runs := sched.Tick(context.Background())
	if len(runs) != 1 || runs[0].Status != "ok" {
		t.Fatalf("expected 1 ok run, got %+v", runs)
	}
	if wakeAcquired.Load() != 1 || wakeReleased.Load() != 1 || dispatched.Load() != 1 {
		t.Fatalf("expected wake lock acquire/release=1/1 & dispatch=1, got %d/%d/%d", wakeAcquired.Load(), wakeReleased.Load(), dispatched.Load())
	}

	// 4. Advance 2 hours -> everyTask & cronTask are >10m past due -> marked missed (no storm fire!).
	now = now.Add(2 * time.Hour)
	missedRuns := sched.Tick(context.Background())
	if len(missedRuns) != 2 || missedRuns[0].Status != "missed" || missedRuns[1].Status != "missed" {
		t.Fatalf("expected 2 missed runs past 10m grace, got %+v", missedRuns)
	}
	if dispatched.Load() != 1 {
		t.Fatalf("missed runs must not dispatch prompts; dispatched=%d", dispatched.Load())
	}

	// 5. Cross-process lock contention prevents duplicate execution.
	unlock, ok := sched.acquireCrossProcessLock(everyTask.ID, now)
	if !ok {
		t.Fatal("failed to acquire initial lock")
	}
	rec, err := sched.RunNow(context.Background(), everyTask.ID)
	unlock()
	if err != nil || rec.Status != "skipped_locked" {
		t.Fatalf("expected skipped_locked under active lock, got rec=%+v err=%v", rec, err)
	}

	// 6. Test /schedule slash command & Arc SDUI compliance via PipeHarness.
	h := plugintest.StartPipeHarness(t, "mycode-scheduled-tasks", func(in io.Reader, out io.Writer) *sidecar.Server {
		s := buildServer(in, out, sched)
		s.OnInit(nil)
		return s
	})
	var cmdResp sidecar.ComposerCommandInvokeResponse
	if err := h.Call("composer.invoke_command", sidecar.ComposerCommandInvokeRequest{
		Name: "schedule",
		Args: "every 15m Run lint and unit tests",
	}, &cmdResp); err != nil {
		t.Fatalf("composer.invoke_command /schedule: %v", err)
	}
	if !cmdResp.Handled || cmdResp.OpenPluginTab == nil {
		t.Fatalf("unexpected /schedule response: %+v", cmdResp)
	}

	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "page:tasks", Kind: "page", Route: "tasks"})
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "slot:sidebar.footer.widgets", Kind: "slot", SlotID: sdui.SlotSidebarFooterWidgets})
}

func TestScheduledTasksKVPersistenceHostDispatchAndUIWorkflows(t *testing.T) {
	kv := &memKVStore{}
	now := time.Date(2026, 12, 14, 1, 0, 0, 0, time.UTC)

	var hostCalls atomic.Int32
	var lastDispatch sidecar.TaskDispatchRequest

	sched := newTaskScheduler(t.TempDir())
	sched.nowFn = func() time.Time { return now }
	sched.kv = kv
	sched.wakeLockFn = func() func() { return func() {} }
	sched.hostDispatchFn = func(_ context.Context, req sidecar.TaskDispatchRequest) (*sidecar.TaskDispatchResult, error) {
		hostCalls.Add(1)
		lastDispatch = req
		return &sidecar.TaskDispatchResult{ThreadID: "th-native-99"}, nil
	}
	sched.workspaceInfoFn = func(_ context.Context) (*sidecar.WorkspaceSnapshot, error) {
		return &sidecar.WorkspaceSnapshot{
			Repos: []sidecar.RepoSummary{{ID: "r1", Name: "mycode", Path: "/tmp/mycode"}},
		}, nil
	}

	h := plugintest.StartPipeHarness(t, "mycode-scheduled-tasks", func(in io.Reader, out io.Writer) *sidecar.Server {
		s := buildServer(in, out, sched)
		s.OnInit(nil)
		return s
	})

	// 1. Open editor, apply template, submit custom task, and verify tree validity.
	var resp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-scheduled-tasks",
		ViewID:   "page:tasks",
		ActionID: "apply_tpl:daily-brief",
	}, &resp); err != nil {
		t.Fatalf("apply_tpl: %v", err)
	}
	if err := sdui.ValidateTree(resp.Root); err != nil {
		t.Fatalf("editor tree invalid: %v", err)
	}
	if resp.Toast == nil {
		t.Fatalf("expected toast on template apply")
	}

	// Quick-create from template.
	resp = sdui.UIResponse{}
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-scheduled-tasks",
		ViewID:   "page:tasks",
		ActionID: "quick_create_tpl:ci-health",
	}, &resp); err != nil {
		t.Fatalf("quick_create_tpl: %v", err)
	}
	if err := sdui.ValidateTree(resp.Root); err != nil {
		t.Fatalf("post quick-create tree invalid: %v", err)
	}
	tasks := sched.ListTasks()
	if len(tasks) != 1 || tasks[0].Kind != ScheduleEvery {
		t.Fatalf("expected 1 template task, got %+v", tasks)
	}

	// Switch editor to One-Shot At mode and verify native datetime + folder picker nodes.
	resp = sdui.UIResponse{}
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID:   "mycode-scheduled-tasks",
		ViewID:     "page:tasks",
		ActionID:   "select_kind",
		FormValues: map[string]any{"kind_idx": 2},
	}, &resp); err != nil {
		t.Fatalf("select_kind at: %v", err)
	}
	resp = sdui.UIResponse{}
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID:   "mycode-scheduled-tasks",
		ViewID:     "page:tasks",
		ActionID:   "preset_schedule:+30m",
		FormValues: map[string]any{"kind_idx": 2, "timezone": "Asia/Shanghai"},
	}, &resp); err != nil {
		t.Fatalf("preset_schedule +30m: %v", err)
	}
	var foundDateTime, foundFolder bool
	var walkPicker func(n *sdui.UINode)
	walkPicker = func(n *sdui.UINode) {
		if n == nil {
			return
		}
		if n.ID == "sched-in-run-at" && n.Props["picker"] == "datetime" && n.Props["value"] == "2026-12-14 09:30" {
			foundDateTime = true
		}
		if n.ID == "sched-in-project" && n.Props["picker"] == "folder" {
			foundFolder = true
		}
		for i := range n.Children {
			walkPicker(&n.Children[i])
		}
	}
	walkPicker(resp.Root)
	if !foundDateTime || !foundFolder {
		t.Fatalf("expected datetime picker (2026-12-14 09:30) and folder picker in At editor, got datetime=%v folder=%v", foundDateTime, foundFolder)
	}

	// Submit custom one-shot task via native run_at datetime picker + picked folder path.
	resp = sdui.UIResponse{}
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-scheduled-tasks",
		ViewID:   "page:tasks",
		ActionID: "submit_task",
		FormValues: map[string]any{
			"name":      "发版验收检查",
			"kind_idx":  2,
			"run_at":    "2026-12-14 09:30",
			"timezone":  "Asia/Shanghai",
			"project":   "/Users/demo/mycode",
			"agent_idx": 1,
			"prompt":    "复查最新构建日志",
		},
	}, &resp); err != nil {
		t.Fatalf("submit_task: %v", err)
	}
	if len(sched.ListTasks()) != 2 {
		t.Fatalf("expected 2 tasks after submit_task, got %d", len(sched.ListTasks()))
	}

	// Run task immediately -> must invoke native hostDispatchFn (not port 9420!) & return thread ID.
	targetID := sched.ListTasks()[1].ID
	resp = sdui.UIResponse{}
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-scheduled-tasks",
		ViewID:   "page:tasks",
		ActionID: "run:" + targetID,
	}, &resp); err != nil {
		t.Fatalf("run task: %v", err)
	}
	if hostCalls.Load() != 1 || lastDispatch.Project != "/Users/demo/mycode" || lastDispatch.Agent != "claude" {
		t.Fatalf("unexpected native dispatch: calls=%d req=%+v", hostCalls.Load(), lastDispatch)
	}

	// Open dispatched thread via open_thread action.
	resp = sdui.UIResponse{}
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-scheduled-tasks",
		ViewID:   "page:tasks",
		ActionID: "open_thread:th-native-99",
	}, &resp); err != nil {
		t.Fatalf("open_thread: %v", err)
	}
	if resp.OpenThreadID != "th-native-99" {
		t.Fatalf("expected OpenThreadID=th-native-99, got %q", resp.OpenThreadID)
	}

	// Switch to Execution History tab (1) and Templates & Guide tab (2) and validate both trees.
	for _, tabIdx := range []int{1, 2} {
		resp = sdui.UIResponse{}
		if err := h.Call("ui.handle_event", sdui.UIEvent{
			PluginID:   "mycode-scheduled-tasks",
			ViewID:     "page:tasks",
			ActionID:   "switch_tab",
			FormValues: map[string]any{"active_tab": tabIdx},
		}, &resp); err != nil {
			t.Fatalf("switch_tab %d: %v", tabIdx, err)
		}
		if err := sdui.ValidateTree(resp.Root); err != nil {
			t.Fatalf("tab %d tree invalid: %v", tabIdx, err)
		}
	}

	// Sidebar footer capsule opens the tasks page.
	resp = sdui.UIResponse{}
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-scheduled-tasks",
		ViewID:   "slot:sidebar.footer.widgets",
		ActionID: "open_tasks_page",
	}, &resp); err != nil {
		t.Fatalf("open_tasks_page: %v", err)
	}
	if resp.OpenPluginTab == nil || resp.OpenPluginTab.Route != "tasks" {
		t.Fatalf("expected OpenPluginTab tasks, got %+v", resp.OpenPluginTab)
	}

	// Verify KV persistence: fresh scheduler loading from the same KV store restores all tasks & history.
	reloaded := newTaskScheduler(t.TempDir())
	reloaded.kv = kv
	if err := reloaded.LoadFromKV(context.Background()); err != nil {
		t.Fatalf("LoadFromKV: %v", err)
	}
	if len(reloaded.ListTasks()) != 2 {
		t.Fatalf("expected 2 persisted tasks after reload, got %d", len(reloaded.ListTasks()))
	}
	if len(reloaded.RecentHistory(10)) != 1 || reloaded.RecentHistory(10)[0].ThreadID != "th-native-99" {
		t.Fatalf("expected 1 persisted run with thread id, got %+v", reloaded.RecentHistory(10))
	}
}

func TestQuickTemplateStripSixAlignedQuietCards(t *testing.T) {
	sched := newTaskScheduler(t.TempDir())
	uiState := newTasksUIState()
	resp := renderTasksView(sdui.ViewRequest{ViewID: "page:tasks", Kind: "page", Route: "tasks"}, sched, uiState)
	if err := sdui.ValidateTree(resp.Root); err != nil {
		t.Fatalf("ValidateTree: %v", err)
	}

	var findNode func(n *sdui.UINode, id string) *sdui.UINode
	findNode = func(n *sdui.UINode, id string) *sdui.UINode {
		if n == nil {
			return nil
		}
		if n.ID == id {
			return n
		}
		for i := range n.Children {
			if hit := findNode(&n.Children[i], id); hit != nil {
				return hit
			}
		}
		return nil
	}

	grid := findNode(resp.Root, "sched-quick-tpl-grid")
	if grid == nil {
		t.Fatal("expected sched-quick-tpl-grid in empty tasks view")
	}
	if len(grid.Children) != 6 {
		t.Fatalf("expected 6 quick templates in 3x2 grid, got %d", len(grid.Children))
	}
	for i, card := range grid.Children {
		if card.Props["variant"] != "quiet" || card.Props["fill_height"] != true {
			t.Fatalf("card %d expected quiet + fill_height, got %+v", i, card.Props)
		}
		hasGrowSpacer := false
		hasPrimaryBtn := false
		for _, ch := range card.Children {
			if ch.Kind == sdui.NodeSpacer && ch.Props["grow"] == true {
				hasGrowSpacer = true
			}
			for _, gc := range ch.Children {
				if gc.Kind == sdui.NodeButton && gc.Props["variant"] == "primary" {
					hasPrimaryBtn = true
				}
			}
		}
		if !hasGrowSpacer {
			t.Fatalf("card %d (%s) missing grow spacer for bottom button alignment", i, card.ID)
		}
		if hasPrimaryBtn {
			t.Fatalf("card %d (%s) must not use heavy primary button", i, card.ID)
		}
	}

	if dumpPath := os.Getenv("MYCODE_DUMP_SCHED_SDUI"); dumpPath != "" {
		b, _ := json.MarshalIndent(resp, "", "  ")
		_ = os.WriteFile(dumpPath, b, 0o600)
	}
}

func TestScheduledTasksSettingsTabsReliabilityAndMaintenance(t *testing.T) {
	plugintest.ValidateManifestFile(t, "manifest.json")

	kv := &memKVStore{}
	now := time.Date(2026, 12, 15, 2, 0, 0, 0, time.UTC) // 10:00 Asia/Shanghai
	lockDir := t.TempDir()

	var dispatchCalls atomic.Int32
	var failUntil atomic.Int32
	var lastReq sidecar.TaskDispatchRequest
	var dispatchMu sync.Mutex

	var notifyMu sync.Mutex
	var notifyTitles []string

	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "result": map[string]any{"ok": true}})
	}))
	defer mockSrv.Close()

	sched := newTaskScheduler(lockDir)
	sched.kv = kv
	sched.client = mockSrv.Client()
	sched.retryBackoff = 0
	sched.nowFn = func() time.Time { return now }
	sched.wakeLockFn = func() func() { return func() {} }
	sched.hostDispatchFn = func(_ context.Context, req sidecar.TaskDispatchRequest) (*sidecar.TaskDispatchResult, error) {
		n := dispatchCalls.Add(1)
		dispatchMu.Lock()
		lastReq = req
		dispatchMu.Unlock()
		if n <= failUntil.Load() {
			return nil, io.ErrUnexpectedEOF
		}
		return &sidecar.TaskDispatchResult{ThreadID: "th-model-1"}, nil
	}
	sched.notifyFn = func(_ context.Context, title, _ string, _ sdui.Tone) error {
		notifyMu.Lock()
		notifyTitles = append(notifyTitles, title)
		notifyMu.Unlock()
		return nil
	}
	sched.workspaceInfoFn = func(_ context.Context) (*sidecar.WorkspaceSnapshot, error) {
		return &sidecar.WorkspaceSnapshot{
			Repos: []sidecar.RepoSummary{{Name: "mycode"}, {Name: "mymail"}},
			EnabledAgents: []sidecar.EnabledAgentSummary{
				{
					ID:   "antigravity",
					Name: "Antigravity",
					Models: []sidecar.AgentModelSummary{
						{ID: "gemini-4-neon", Label: "Gemini 4 Neon"},
						{ID: "claude-opus-4-6", Label: "Claude Opus 4.6"},
					},
				},
				{
					ID:   "claude",
					Name: "Claude Code",
					Models: []sidecar.AgentModelSummary{
						{ID: "claude-sonnet-4", Label: "Claude Sonnet 4"},
					},
				},
			},
		}, nil
	}

	h := plugintest.StartPipeHarness(t, "mycode-scheduled-tasks", func(in io.Reader, out io.Writer) *sidecar.Server {
		s := buildServer(in, out, sched)
		s.OnInit(nil)
		return s
	})

	// 1. Render all 4 settings tabs and verify tree validity + enabled-only Agent list.
	for tabIdx := 0; tabIdx < 4; tabIdx++ {
		var evResp sdui.UIResponse
		if err := h.Call("ui.handle_event", sdui.UIEvent{
			PluginID:   "mycode-scheduled-tasks",
			ViewID:     "settings:tasks",
			ActionID:   "settings_switch_tab",
			FormValues: map[string]any{"sched_settings_tab": tabIdx},
		}, &evResp); err != nil {
			t.Fatalf("settings_switch_tab %d: %v", tabIdx, err)
		}
		if err := sdui.ValidateTree(evResp.Root); err != nil {
			t.Fatalf("settings tab %d invalid SDUI: %v", tabIdx, err)
		}
		raw, _ := json.Marshal(evResp.Root)
		if tabIdx == 0 && (strings.Contains(string(raw), `"cursor"`) || !strings.Contains(string(raw), "Antigravity")) {
			t.Fatalf("expected only enabled local agents on tab 0, got %s", string(raw))
		}
	}

	// 2. Switch default Agent to Antigravity (idx 0), select Gemini 4 Neon (idx 1), save General settings.
	var genResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID:   "mycode-scheduled-tasks",
		ViewID:     "settings:tasks",
		ActionID:   "settings_default_agent_change",
		FormValues: map[string]any{"sched_def_agent": 0},
	}, &genResp); err != nil {
		t.Fatalf("settings_default_agent_change: %v", err)
	}
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-scheduled-tasks",
		ViewID:   "settings:tasks",
		ActionID: "save_settings_general",
		FormValues: map[string]any{
			"sched_global_paused":         false,
			"sched_def_agent":             0,
			"sched_def_model_antigravity": 1,
			"sched_def_tz_idx":            1, // Asia/Shanghai
			"sched_def_ws_idx":            0, // active_project
			"sched_prevent_sleep":         true,
		},
	}, &genResp); err != nil {
		t.Fatalf("save_settings_general: %v", err)
	}
	cfg := sched.Config()
	if cfg.DefaultAgent != "antigravity" || cfg.DefaultModel != "gemini-4-neon" || cfg.DefaultTimezone != "Asia/Shanghai" {
		t.Fatalf("unexpected saved general config: %+v", cfg)
	}

	// 3. Create 2 due tasks -> verify Model passthrough, MaxRetries (1 transient failure -> succeeds!), & MaxRunsPerTick=1 cap.
	t1, err := sched.CreateTask(ScheduledTask{Name: "巡检任务 A", Kind: ScheduleEvery, IntervalSeconds: 300, Prompt: "Run check A"})
	if err != nil {
		t.Fatalf("CreateTask t1: %v", err)
	}
	t2, err := sched.CreateTask(ScheduledTask{Name: "巡检任务 B", Kind: ScheduleEvery, IntervalSeconds: 300, Prompt: "Run check B"})
	if err != nil {
		t.Fatalf("CreateTask t2: %v", err)
	}
	sched.UpdateSettings(func(c *schedulerConfig) {
		c.MaxRunsPerTick = 1
		c.MaxRetries = 1
		c.AutoPauseAfterErrors = 2
		c.NotifyPolicy = "errors_only"
	})
	now = now.Add(5 * time.Minute)
	failUntil.Store(1) // first attempt fails, retry attempt succeeds!
	runs := sched.Tick(context.Background())
	if len(runs) != 1 || runs[0].Status != "ok" {
		t.Fatalf("expected 1 run capped by MaxRunsPerTick=1 succeeding after retry, got %+v", runs)
	}
	dispatchMu.Lock()
	gotReq := lastReq
	dispatchMu.Unlock()
	if gotReq.Agent != "antigravity" || gotReq.Model != "gemini-4-neon" {
		t.Fatalf("expected Model=gemini-4-neon forwarded in TaskDispatchRequest, got %+v", gotReq)
	}
	// errors_only must suppress ok notification!
	notifyMu.Lock()
	if len(notifyTitles) != 0 {
		t.Fatalf("expected errors_only to suppress ok notification, got %v", notifyTitles)
	}
	notifyMu.Unlock()

	// 4. GlobalPaused blocks Tick completely without altering task Enabled flags.
	sched.UpdateSettings(func(c *schedulerConfig) { c.GlobalPaused = true })
	if pausedRuns := sched.Tick(context.Background()); len(pausedRuns) != 0 {
		t.Fatalf("expected 0 runs when GlobalPaused=true, got %+v", pausedRuns)
	}
	sched.UpdateSettings(func(c *schedulerConfig) { c.GlobalPaused = false })

	// 5. Circuit breaker: AutoPauseAfterErrors=2 pauses t2 after 2 consecutive failures + fires alert!
	failUntil.Store(100)
	sched.UpdateSettings(func(c *schedulerConfig) { c.MaxRetries = 0 })
	rFail1 := sched.Tick(context.Background())
	if len(rFail1) != 1 || rFail1[0].Status != "error" {
		t.Fatalf("expected t2 error #1, got %+v", rFail1)
	}
	now = now.Add(5 * time.Minute)
	// Keep t1 paused so only t2 hits failure #2.
	sched.ToggleTask(t1.ID)
	rFail2 := sched.Tick(context.Background())
	if len(rFail2) != 1 || rFail2[0].Status != "error" {
		t.Fatalf("expected t2 error #2, got %+v", rFail2)
	}
	t2After, _ := sched.GetTask(t2.ID)
	if t2After.Enabled {
		t.Fatalf("expected circuit breaker to auto-pause t2 after 2 consecutive errors, got %+v", t2After)
	}

	// 6. Quiet hours (23:00-08:00 Asia/Shanghai): 17:00 UTC == 01:00 Asia/Shanghai -> inQuietHours=true.
	qCfg := sched.Config()
	qCfg.QuietHoursEnabled = true
	qCfg.QuietStartHour = 23
	qCfg.QuietEndHour = 8
	if !sched.inQuietHours(time.Date(2026, 12, 15, 17, 0, 0, 0, time.UTC), qCfg) {
		t.Fatal("expected 01:00 Asia/Shanghai to fall inside 23:00-08:00 quiet hours")
	}
	if sched.inQuietHours(time.Date(2026, 12, 15, 2, 0, 0, 0, time.UTC), qCfg) {
		t.Fatal("expected 10:00 Asia/Shanghai to fall outside 23:00-08:00 quiet hours")
	}

	// 7. Batch maintenance, backup/import, and remote test.
	if n := sched.BulkSetEnabled(true); n != 2 {
		t.Fatalf("expected BulkSetEnabled(true) to re-enable 2 tasks, got %d", n)
	}
	if n := sched.BulkApplyAgent("claude", "claude-sonnet-4"); n != 2 {
		t.Fatalf("expected BulkApplyAgent to update 2 tasks, got %d", n)
	}
	backupJSON := sched.ExportBackupJSON()
	if !strings.Contains(backupJSON, "巡检任务 A") {
		t.Fatalf("expected exported backup JSON to contain task A, got %s", backupJSON)
	}
	if imp, skip, err := sched.ImportBackupJSON(backupJSON); err != nil || imp != 0 || skip != 2 {
		t.Fatalf("expected idempotent backup import (0 imported, 2 skipped), got imp=%d skip=%d err=%v", imp, skip, err)
	}
	if msg, err := sched.TestRemoteConnection(context.Background(), mockSrv.URL, ""); err != nil || !strings.Contains(msg, "HTTP 200") {
		t.Fatalf("expected TestRemoteConnection HTTP 200, got msg=%q err=%v", msg, err)
	}

	// 8. KV settings reload across restart.
	restarted := newTaskScheduler(lockDir)
	restarted.kv = kv
	restarted.nowFn = func() time.Time { return now }
	restarted.EnsureLoaded(context.Background())
	if rc := restarted.Config(); rc.DefaultAgent != "antigravity" || rc.DefaultModel != "gemini-4-neon" || rc.AutoPauseAfterErrors != 2 {
		t.Fatalf("expected persisted settings restored from KV, got %+v", rc)
	}

	// Optional SDUI dump of all 4 settings tabs for host Visual QA rendering.
	if dumpDir := os.Getenv("MYCODE_DUMP_SCHED_SETTINGS_DIR"); dumpDir != "" {
		_ = os.MkdirAll(dumpDir, 0o755)
		for tabIdx := 0; tabIdx < 4; tabIdx++ {
			var tabResp sdui.UIResponse
			if err := h.Call("ui.handle_event", sdui.UIEvent{
				PluginID:   "mycode-scheduled-tasks",
				ViewID:     "settings:tasks",
				ActionID:   "settings_switch_tab",
				FormValues: map[string]any{"sched_settings_tab": tabIdx},
			}, &tabResp); err != nil {
				t.Fatalf("dump tab %d: %v", tabIdx, err)
			}
			b, _ := json.Marshal(tabResp)
			_ = os.WriteFile(filepath.Join(dumpDir, fmt.Sprintf("settings_tab%d.json", tabIdx)), b, 0o644)
		}
	}
}
