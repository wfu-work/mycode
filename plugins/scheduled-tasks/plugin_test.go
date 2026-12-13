package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/plugintest"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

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
