package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

const (
	// MinEveryInterval enforces Codey's >=5 minute safety floor on repeating intervals.
	MinEveryInterval = 5 * time.Minute
	// MissedGraceWindow marks runs older than 10 minutes as missed rather than storm-firing after sleep.
	MissedGraceWindow = 10 * time.Minute
	staleLockTTL      = 2 * time.Hour

	defaultServerURL = "http://127.0.0.1:9420"
	kvCollection     = "scheduled_tasks"
	kvStateKey       = "state_v1"
)

// ScheduleKind identifies the recurrence strategy of a ScheduledTask.
type ScheduleKind string

const (
	ScheduleCron  ScheduleKind = "cron"
	ScheduleEvery ScheduleKind = "every"
	ScheduleAt    ScheduleKind = "at"
)

// ScheduledTask defines one user or bot-owned scheduled agent routine.
type ScheduledTask struct {
	ID                string       `json:"id"`
	Name              string       `json:"name"`
	Description       string       `json:"description,omitempty"`
	Owner             string       `json:"owner,omitempty"` // "user" or "bot:<id>"
	Kind              ScheduleKind `json:"kind"`
	CronExpr          string       `json:"cron_expr,omitempty"`
	Timezone          string       `json:"timezone,omitempty"` // IANA tz (e.g. "Asia/Shanghai", "UTC")
	IntervalSeconds   int64        `json:"interval_seconds,omitempty"`
	RunAt             *time.Time   `json:"run_at,omitempty"`
	Project           string       `json:"project,omitempty"`
	ThreadID          string       `json:"thread_id,omitempty"` // Optional bound thread to continue
	Agent             string       `json:"agent,omitempty"`
	Model             string       `json:"model,omitempty"`
	Prompt            string       `json:"prompt"`
	Enabled           bool         `json:"enabled"`
	NextRunAt         *time.Time   `json:"next_run_at,omitempty"`
	LastRunAt         *time.Time   `json:"last_run_at,omitempty"`
	LastStatus        string       `json:"last_status,omitempty"`
	LastDetail        string       `json:"last_detail,omitempty"`
	LastThreadID      string       `json:"last_thread_id,omitempty"`
	LastDurationMs    int64        `json:"last_duration_ms,omitempty"`
	RunCount          int          `json:"run_count,omitempty"`
	SuccessCount      int          `json:"success_count,omitempty"`
	ErrorCount        int          `json:"error_count,omitempty"`
	ConsecutiveErrors int          `json:"consecutive_errors,omitempty"`
	CreatedAt         time.Time    `json:"created_at"`
	UpdatedAt         time.Time    `json:"updated_at,omitempty"`
}

// RunRecord captures one scheduled execution attempt (executed, missed, locked, or failed).
type RunRecord struct {
	ID         string    `json:"id,omitempty"`
	TaskID     string    `json:"task_id"`
	TaskName   string    `json:"task_name"`
	Trigger    string    `json:"trigger,omitempty"` // "cron" | "manual"
	Status     string    `json:"status"`            // "ok", "missed", "error", "skipped_locked"
	ThreadID   string    `json:"thread_id,omitempty"`
	Agent      string    `json:"agent,omitempty"`
	Project    string    `json:"project,omitempty"`
	DurationMs int64     `json:"duration_ms,omitempty"`
	Detail     string    `json:"detail,omitempty"`
	RanAt      time.Time `json:"ran_at"`
}

type persistedSchedulerState struct {
	Tasks    []*ScheduledTask `json:"tasks"`
	History  []RunRecord      `json:"history"`
	Seq      int              `json:"seq"`
	Settings *schedulerConfig `json:"settings,omitempty"`
}

type kvBackend interface {
	KVGet(ctx context.Context, collection, key string) ([]byte, int64, bool, error)
	KVPut(ctx context.Context, collection, key string, value []byte, expectedVer *int64, ttlSeconds int64) (int64, error)
}

type schedulerConfig struct {
	// Tab 1: Schedule & Defaults
	GlobalPaused           bool   `json:"global_paused"`
	DefaultAgent           string `json:"default_agent"`
	DefaultModel           string `json:"default_model,omitempty"`
	DefaultTimezone        string `json:"default_timezone,omitempty"`
	DefaultWorkspacePolicy string `json:"default_workspace_policy,omitempty"` // "active_project" | "quick"
	PreventSleep           bool   `json:"prevent_sleep"`

	// Tab 2: Reliability & Notifications
	MissedGraceMinutes   int    `json:"missed_grace_minutes"`
	MaxRunsPerTick       int    `json:"max_runs_per_tick"`
	MaxRetries           int    `json:"max_retries"`
	AutoPauseAfterErrors int    `json:"auto_pause_after_errors"`
	NotifyPolicy         string `json:"notify_policy"` // "all" | "errors_only" | "off"
	NotifyOnMissed       bool   `json:"notify_on_missed"`
	QuietHoursEnabled    bool   `json:"quiet_hours_enabled"`
	QuietStartHour       int    `json:"quiet_start_hour"`
	QuietEndHour         int    `json:"quiet_end_hour"`

	// Tab 3: History & Maintenance
	HistoryRetentionLimit int `json:"history_retention_limit"`

	// Tab 4: Remote Fallback & Diagnostics
	ServerURL       string `json:"server_url,omitempty"`
	CustomServerURL bool   `json:"custom_server_url,omitempty"`
	Token           string `json:"token,omitempty"`
}

func defaultSchedulerConfig() schedulerConfig {
	return schedulerConfig{
		DefaultAgent:           "claude",
		DefaultWorkspacePolicy: "active_project",
		PreventSleep:           true,
		MissedGraceMinutes:     int(MissedGraceWindow / time.Minute),
		MaxRunsPerTick:         3,
		MaxRetries:             1,
		AutoPauseAfterErrors:   3,
		NotifyPolicy:           "errors_only",
		NotifyOnMissed:         true,
		QuietHoursEnabled:      false,
		QuietStartHour:         23,
		QuietEndHour:           8,
		HistoryRetentionLimit:  200,
		ServerURL:              defaultServerURL,
	}
}

func normalizeSchedulerConfig(c schedulerConfig) schedulerConfig {
	c.DefaultAgent = strings.TrimSpace(c.DefaultAgent)
	if c.DefaultAgent == "" {
		c.DefaultAgent = "claude"
	}
	c.DefaultModel = strings.TrimSpace(c.DefaultModel)
	c.DefaultTimezone = strings.TrimSpace(c.DefaultTimezone)
	if c.DefaultWorkspacePolicy != "quick" {
		c.DefaultWorkspacePolicy = "active_project"
	}
	switch c.MissedGraceMinutes {
	case 5, 10, 30, 60:
	default:
		if c.MissedGraceMinutes <= 0 {
			c.MissedGraceMinutes = 10
		} else if c.MissedGraceMinutes < 5 {
			c.MissedGraceMinutes = 5
		} else if c.MissedGraceMinutes > 60 {
			c.MissedGraceMinutes = 60
		}
	}
	if c.MaxRunsPerTick < 0 {
		c.MaxRunsPerTick = 0
	}
	if c.MaxRunsPerTick > 20 {
		c.MaxRunsPerTick = 20
	}
	if c.MaxRetries < 0 {
		c.MaxRetries = 0
	}
	if c.MaxRetries > 3 {
		c.MaxRetries = 3
	}
	if c.AutoPauseAfterErrors < 0 {
		c.AutoPauseAfterErrors = 0
	}
	if c.AutoPauseAfterErrors > 20 {
		c.AutoPauseAfterErrors = 20
	}
	switch strings.ToLower(strings.TrimSpace(c.NotifyPolicy)) {
	case "all", "errors_only", "off":
		c.NotifyPolicy = strings.ToLower(strings.TrimSpace(c.NotifyPolicy))
	default:
		c.NotifyPolicy = "errors_only"
	}
	if c.QuietStartHour < 0 || c.QuietStartHour > 23 {
		c.QuietStartHour = 23
	}
	if c.QuietEndHour < 0 || c.QuietEndHour > 23 {
		c.QuietEndHour = 8
	}
	if c.HistoryRetentionLimit < 20 {
		c.HistoryRetentionLimit = 200
	}
	if c.HistoryRetentionLimit > 1000 {
		c.HistoryRetentionLimit = 1000
	}
	trimmedURL := strings.TrimRight(strings.TrimSpace(c.ServerURL), "/")
	if trimmedURL == "" {
		c.ServerURL = defaultServerURL
		c.CustomServerURL = false
	} else {
		c.ServerURL = trimmedURL
		c.CustomServerURL = !strings.EqualFold(trimmedURL, defaultServerURL)
	}
	c.Token = strings.TrimSpace(c.Token)
	return c
}

type taskScheduler struct {
	mu              sync.Mutex
	cfg             schedulerConfig
	tasks           map[string]*ScheduledTask
	history         []RunRecord
	lockDir         string
	nowFn           func() time.Time
	client          *http.Client
	wakeLockFn      func() func()
	kv              kvBackend
	hostDispatchFn  func(ctx context.Context, req sidecar.TaskDispatchRequest) (*sidecar.TaskDispatchResult, error)
	notifyFn        func(ctx context.Context, title, body string, tone sdui.Tone) error
	workspaceInfoFn func(ctx context.Context) (*sidecar.WorkspaceSnapshot, error)
	kvLoaded        bool
	seq             int
	retryBackoff    time.Duration
	cachedRepos     []string
	cachedAgents    []sidecar.EnabledAgentSummary
	cachedSnapAt    time.Time
}

func newTaskScheduler(lockDir string) *taskScheduler {
	if lockDir == "" {
		lockDir = filepath.Join(os.TempDir(), "mycode-scheduled-tasks-locks")
	}
	return &taskScheduler{
		cfg:          defaultSchedulerConfig(),
		tasks:        make(map[string]*ScheduledTask),
		lockDir:      lockDir,
		nowFn:        time.Now,
		client:       &http.Client{Timeout: 15 * time.Second},
		wakeLockFn:   acquireSystemWakeLock,
		retryBackoff: 1500 * time.Millisecond,
	}
}

func (s *taskScheduler) applyConfig(raw map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if raw == nil {
		return
	}
	if v, ok := raw["mycode_server_url"].(string); ok {
		trimmed := strings.TrimRight(strings.TrimSpace(v), "/")
		if trimmed != "" {
			s.cfg.ServerURL = trimmed
			s.cfg.CustomServerURL = !strings.EqualFold(trimmed, defaultServerURL)
		} else {
			s.cfg.ServerURL = defaultServerURL
			s.cfg.CustomServerURL = false
		}
	}
	if v, ok := raw["mycode_token"].(string); ok {
		s.cfg.Token = strings.TrimSpace(v)
	}
	if v, ok := raw["default_agent"].(string); ok && strings.TrimSpace(v) != "" {
		s.cfg.DefaultAgent = strings.TrimSpace(v)
	}
	if b, ok := raw["prevent_sleep"].(bool); ok {
		s.cfg.PreventSleep = b
	}
}

func (s *taskScheduler) Config() schedulerConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}

func (s *taskScheduler) EnsureLoaded(ctx context.Context) {
	s.mu.Lock()
	if s.kvLoaded || s.kv == nil {
		s.mu.Unlock()
		return
	}
	s.kvLoaded = true
	s.mu.Unlock()
	_ = s.LoadFromKV(ctx)
}

func (s *taskScheduler) LoadFromKV(ctx context.Context) error {
	s.mu.Lock()
	kv := s.kv
	s.mu.Unlock()
	if kv == nil {
		return nil
	}
	raw, _, found, err := kv.KVGet(ctx, kvCollection, kvStateKey)
	if err != nil || !found || len(raw) == 0 {
		return err
	}
	var st persistedSchedulerState
	if err := json.Unmarshal(raw, &st); err != nil {
		return err
	}
	now := s.now().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	if st.Seq > s.seq {
		s.seq = st.Seq
	}
	for _, t := range st.Tasks {
		if t == nil || strings.TrimSpace(t.ID) == "" {
			continue
		}
		if t.Enabled && t.NextRunAt == nil && t.Kind != ScheduleAt {
			if next, err := computeNextSchedule(*t, now); err == nil && next != nil {
				t.NextRunAt = next
			}
		}
		cp := *t
		s.tasks[cp.ID] = &cp
	}
	if st.Settings != nil {
		s.cfg = normalizeSchedulerConfig(*st.Settings)
	}
	if len(st.History) > 0 {
		s.history = append([]RunRecord(nil), st.History...)
		capLim := s.cfg.HistoryRetentionLimit
		if capLim < 20 {
			capLim = 200
		}
		if len(s.history) > capLim {
			s.history = s.history[len(s.history)-capLim:]
		}
	}
	return nil
}

func (s *taskScheduler) snapshotStateLocked() ([]byte, kvBackend) {
	if s.kv == nil {
		return nil, nil
	}
	tasks := make([]*ScheduledTask, 0, len(s.tasks))
	for _, t := range s.tasks {
		cp := *t
		tasks = append(tasks, &cp)
	}
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].CreatedAt.Before(tasks[j].CreatedAt) })
	cfgCopy := s.cfg
	st := persistedSchedulerState{
		Tasks:    tasks,
		History:  append([]RunRecord(nil), s.history...),
		Seq:      s.seq,
		Settings: &cfgCopy,
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return nil, nil
	}
	return raw, s.kv
}

func (s *taskScheduler) persist(raw []byte, kv kvBackend) {
	if kv == nil || len(raw) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	_, _ = kv.KVPut(ctx, kvCollection, kvStateKey, raw, nil, 0)
}

func (s *taskScheduler) now() time.Time {
	if s.nowFn != nil {
		return s.nowFn()
	}
	return time.Now()
}

func (s *taskScheduler) normalizeAndComputeNext(in *ScheduledTask, now time.Time) error {
	in.Prompt = strings.TrimSpace(in.Prompt)
	if in.Prompt == "" {
		return errors.New("请填写任务执行提示词 (prompt is required)")
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		in.Name = truncateText(in.Prompt, 36)
	}
	in.Description = strings.TrimSpace(in.Description)
	in.Project = strings.TrimSpace(in.Project)
	in.Agent = strings.TrimSpace(in.Agent)
	in.Timezone = strings.TrimSpace(in.Timezone)
	if in.Timezone == "" {
		in.Timezone = s.EffectiveDefaultTimezone()
	}
	if in.Owner == "" {
		in.Owner = "user"
	}

	switch in.Kind {
	case ScheduleEvery:
		minSecs := int64(MinEveryInterval / time.Second)
		if in.IntervalSeconds < minSecs {
			in.IntervalSeconds = minSecs
		}
		next := now.Add(time.Duration(in.IntervalSeconds) * time.Second)
		in.NextRunAt = &next
		in.CronExpr = ""
		in.RunAt = nil
	case ScheduleCron:
		in.CronExpr = strings.TrimSpace(in.CronExpr)
		next, err := nextCronTime(in.CronExpr, in.Timezone, now)
		if err != nil {
			return err
		}
		in.NextRunAt = &next
		in.IntervalSeconds = 0
		in.RunAt = nil
	case ScheduleAt:
		if in.RunAt == nil || in.RunAt.IsZero() {
			return errors.New("单次定时需提供有效触发时间，例如 +30m 或 2026-12-15 09:00")
		}
		t := in.RunAt.UTC()
		in.RunAt = &t
		in.NextRunAt = &t
		in.CronExpr = ""
		in.IntervalSeconds = 0
	default:
		return fmt.Errorf("unsupported schedule kind %q", in.Kind)
	}
	return nil
}

// CreateTask validates, normalizes (enforcing MinEveryInterval >= 5m), computes NextRunAt, and saves task.
func (s *taskScheduler) CreateTask(in ScheduledTask) (ScheduledTask, error) {
	now := s.now().UTC()
	if err := s.normalizeAndComputeNext(&in, now); err != nil {
		return ScheduledTask{}, err
	}
	in.CreatedAt = now
	in.UpdatedAt = now
	in.Enabled = true

	s.mu.Lock()
	if strings.TrimSpace(in.ID) == "" {
		s.seq++
		in.ID = fmt.Sprintf("task-%d-%d", now.Unix(), s.seq)
	}
	if in.Agent == "" {
		in.Agent = s.cfg.DefaultAgent
		if in.Model == "" && s.cfg.DefaultModel != "" {
			in.Model = s.cfg.DefaultModel
		}
	}
	cp := in
	s.tasks[cp.ID] = &cp
	raw, kv := s.snapshotStateLocked()
	s.mu.Unlock()

	s.persist(raw, kv)
	return cp, nil
}

// UpdateTask updates an existing scheduled task's metadata, schedule, agent, project, and prompt.
func (s *taskScheduler) UpdateTask(id string, patch ScheduledTask) (ScheduledTask, error) {
	now := s.now().UTC()
	s.mu.Lock()
	existing, ok := s.tasks[id]
	if !ok {
		s.mu.Unlock()
		return ScheduledTask{}, errors.New("未找到要编辑的定时任务 (task not found)")
	}
	merged := *existing
	s.mu.Unlock()

	merged.Name = patch.Name
	merged.Description = patch.Description
	merged.Kind = patch.Kind
	merged.CronExpr = patch.CronExpr
	merged.Timezone = patch.Timezone
	merged.IntervalSeconds = patch.IntervalSeconds
	merged.RunAt = patch.RunAt
	merged.Project = patch.Project
	merged.Agent = patch.Agent
	merged.Model = strings.TrimSpace(patch.Model)
	merged.Prompt = patch.Prompt
	if merged.Agent == "" {
		cfg := s.Config()
		merged.Agent = cfg.DefaultAgent
		if merged.Model == "" {
			merged.Model = cfg.DefaultModel
		}
	}

	if err := s.normalizeAndComputeNext(&merged, now); err != nil {
		return ScheduledTask{}, err
	}
	merged.UpdatedAt = now

	s.mu.Lock()
	if _, stillExists := s.tasks[id]; !stillExists {
		s.mu.Unlock()
		return ScheduledTask{}, errors.New("task not found")
	}
	cp := merged
	s.tasks[id] = &cp
	raw, kv := s.snapshotStateLocked()
	s.mu.Unlock()

	s.persist(raw, kv)
	return cp, nil
}

func (s *taskScheduler) GetTask(id string) (ScheduledTask, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tasks[id]
	if !ok {
		return ScheduledTask{}, false
	}
	return *t, true
}

func (s *taskScheduler) ListTasks() []ScheduledTask {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ScheduledTask, 0, len(s.tasks))
	for _, t := range s.tasks {
		out = append(out, *t)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out
}

func (s *taskScheduler) RecentHistory(limit int) []RunRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 || limit > len(s.history) {
		limit = len(s.history)
	}
	out := make([]RunRecord, 0, limit)
	for i := len(s.history) - 1; i >= len(s.history)-limit; i-- {
		out = append(out, s.history[i])
	}
	return out
}

func (s *taskScheduler) ClearHistory(taskID string) int {
	s.mu.Lock()
	removed := 0
	if strings.TrimSpace(taskID) == "" {
		removed = len(s.history)
		s.history = nil
	} else {
		kept := s.history[:0]
		for _, rec := range s.history {
			if rec.TaskID == taskID {
				removed++
				continue
			}
			kept = append(kept, rec)
		}
		s.history = kept
	}
	raw, kv := s.snapshotStateLocked()
	s.mu.Unlock()
	if removed > 0 {
		s.persist(raw, kv)
	}
	return removed
}

func (s *taskScheduler) ToggleTask(id string) (ScheduledTask, bool) {
	s.mu.Lock()
	t, ok := s.tasks[id]
	if !ok {
		s.mu.Unlock()
		return ScheduledTask{}, false
	}
	t.Enabled = !t.Enabled
	t.UpdatedAt = s.now().UTC()
	if t.Enabled {
		t.ConsecutiveErrors = 0
		if t.NextRunAt == nil || t.NextRunAt.Before(t.UpdatedAt) {
			if next, err := computeNextSchedule(*t, t.UpdatedAt); err == nil && next != nil {
				t.NextRunAt = next
			}
		}
	}
	cp := *t
	raw, kv := s.snapshotStateLocked()
	s.mu.Unlock()

	s.persist(raw, kv)
	return cp, true
}

func (s *taskScheduler) DeleteTask(id string) bool {
	s.mu.Lock()
	if _, ok := s.tasks[id]; !ok {
		s.mu.Unlock()
		return false
	}
	delete(s.tasks, id)
	raw, kv := s.snapshotStateLocked()
	s.mu.Unlock()

	s.persist(raw, kv)
	return true
}

// Tick evaluates all enabled tasks against current time:
// - Respects GlobalPaused maintenance switch.
// - Stale tasks past MissedGraceMinutes are recorded as `missed` and rescheduled.
// - Due tasks within grace obey MaxRunsPerTick cap, acquire cross-process lock + optional wake-lock, and retry on error.
func (s *taskScheduler) Tick(ctx context.Context) []RunRecord {
	now := s.now().UTC()
	var due []*ScheduledTask

	s.mu.Lock()
	cfg := s.cfg
	if cfg.GlobalPaused {
		s.mu.Unlock()
		return nil
	}
	for _, t := range s.tasks {
		if !t.Enabled || t.NextRunAt == nil {
			continue
		}
		if !now.Before(*t.NextRunAt) {
			cp := *t
			due = append(due, &cp)
		}
	}
	s.mu.Unlock()

	sort.Slice(due, func(i, j int) bool {
		if due[i].NextRunAt.Equal(*due[j].NextRunAt) {
			return due[i].ID < due[j].ID
		}
		return due[i].NextRunAt.Before(*due[j].NextRunAt)
	})

	grace := time.Duration(cfg.MissedGraceMinutes) * time.Minute
	if grace <= 0 {
		grace = MissedGraceWindow
	}

	var executed []RunRecord
	dispatched := 0
	for _, task := range due {
		delay := now.Sub(*task.NextRunAt)
		if delay > grace {
			rec := RunRecord{
				ID:       fmt.Sprintf("run-%d-%s", now.UnixNano(), task.ID),
				TaskID:   task.ID,
				TaskName: task.Name,
				Trigger:  "cron",
				Status:   "missed",
				Agent:    task.Agent,
				Project:  task.Project,
				Detail:   fmt.Sprintf("missed by %s (>%s grace)", delay.Round(time.Second), grace),
				RanAt:    now,
			}
			s.advanceTaskAfterRun(task.ID, rec, now)
			s.notifyRunOutcome(ctx, rec, false)
			executed = append(executed, rec)
			continue
		}
		if cfg.MaxRunsPerTick > 0 && dispatched >= cfg.MaxRunsPerTick {
			continue
		}
		dispatched++
		rec := s.executeTask(ctx, *task, now, "cron")
		tripped := s.advanceTaskAfterRun(task.ID, rec, now)
		if tripped {
			rec.Detail = strings.TrimSpace(rec.Detail + fmt.Sprintf("（已连续失败 %d 次，自动熔断暂停）", cfg.AutoPauseAfterErrors))
		}
		s.notifyRunOutcome(ctx, rec, tripped)
		executed = append(executed, rec)
	}
	return executed
}

// RunNow immediately triggers a task by ID outside its schedule.
func (s *taskScheduler) RunNow(ctx context.Context, id string) (RunRecord, error) {
	s.mu.Lock()
	t, ok := s.tasks[id]
	if !ok {
		s.mu.Unlock()
		return RunRecord{}, errors.New("task not found")
	}
	cp := *t
	s.mu.Unlock()

	now := s.now().UTC()
	rec := s.executeTask(ctx, cp, now, "manual")
	s.mu.Lock()
	if cur, ok := s.tasks[id]; ok {
		s.recordTaskMetricsLocked(cur, rec, now)
	}
	s.appendHistoryLocked(rec)
	raw, kv := s.snapshotStateLocked()
	s.mu.Unlock()

	s.persist(raw, kv)
	return rec, nil
}

func (s *taskScheduler) executeTask(ctx context.Context, task ScheduledTask, now time.Time, trigger string) RunRecord {
	started := time.Now()
	unlock, locked := s.acquireCrossProcessLock(task.ID, now)
	if !locked {
		return RunRecord{
			ID:       fmt.Sprintf("run-%d-%s", now.UnixNano(), task.ID),
			TaskID:   task.ID,
			TaskName: task.Name,
			Trigger:  trigger,
			Status:   "skipped_locked",
			Agent:    task.Agent,
			Project:  task.Project,
			Detail:   "another process holds the task execution lock",
			RanAt:    now,
		}
	}
	defer unlock()

	s.mu.Lock()
	preventSleep := s.cfg.PreventSleep
	maxRetries := s.cfg.MaxRetries
	backoff := s.retryBackoff
	wakeFn := s.wakeLockFn
	s.mu.Unlock()
	if preventSleep && wakeFn != nil {
		if release := wakeFn(); release != nil {
			defer release()
		}
	}

	var threadID string
	var err error
	attempts := 0
	for attempt := 0; attempt <= maxRetries; attempt++ {
		attempts = attempt + 1
		threadID, err = s.dispatchPrompt(ctx, task)
		if err == nil {
			break
		}
		if attempt < maxRetries && backoff > 0 {
			timer := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				err = ctx.Err()
				break
			case <-timer.C:
			}
		}
	}
	elapsedMs := time.Since(started).Milliseconds()
	if err != nil {
		detail := err.Error()
		if attempts > 1 {
			detail = fmt.Sprintf("%s（重试 %d 次后仍失败）", detail, attempts-1)
		}
		return RunRecord{
			ID:         fmt.Sprintf("run-%d-%s", now.UnixNano(), task.ID),
			TaskID:     task.ID,
			TaskName:   task.Name,
			Trigger:    trigger,
			Status:     "error",
			Agent:      task.Agent,
			Project:    task.Project,
			DurationMs: elapsedMs,
			Detail:     detail,
			RanAt:      now,
		}
	}
	detail := "已派发至 " + task.Agent
	if task.Model != "" {
		detail += " (" + task.Model + ")"
	}
	if task.Project != "" {
		detail += " · " + task.Project
	}
	if attempts > 1 {
		detail += fmt.Sprintf("（第 %d 次重试成功）", attempts-1)
	}
	return RunRecord{
		ID:         fmt.Sprintf("run-%d-%s", now.UnixNano(), task.ID),
		TaskID:     task.ID,
		TaskName:   task.Name,
		Trigger:    trigger,
		Status:     "ok",
		ThreadID:   threadID,
		Agent:      task.Agent,
		Project:    task.Project,
		DurationMs: elapsedMs,
		Detail:     detail,
		RanAt:      now,
	}
}

func (s *taskScheduler) notifyRunOutcome(ctx context.Context, rec RunRecord, circuitTripped bool) {
	s.mu.Lock()
	fn := s.notifyFn
	cfg := s.cfg
	s.mu.Unlock()
	if fn == nil || cfg.NotifyPolicy == "off" {
		return
	}
	if cfg.QuietHoursEnabled && s.inQuietHours(s.now(), cfg) {
		return
	}
	switch rec.Status {
	case "ok":
		if cfg.NotifyPolicy == "all" {
			_ = fn(ctx, "定时任务已触发："+rec.TaskName, rec.Detail, sdui.ToneSuccess)
		}
	case "error":
		title := "定时任务执行失败：" + rec.TaskName
		if circuitTripped {
			title = "定时任务连续失败已自动暂停：" + rec.TaskName
		}
		_ = fn(ctx, title, rec.Detail, sdui.ToneDanger)
	case "missed":
		if cfg.NotifyOnMissed {
			_ = fn(ctx, "定时任务漏跑提醒："+rec.TaskName, rec.Detail, sdui.ToneWarning)
		}
	}
}

func (s *taskScheduler) recordTaskMetricsLocked(t *ScheduledTask, rec RunRecord, now time.Time) bool {
	t.LastRunAt = &now
	t.LastStatus = rec.Status
	t.LastDetail = rec.Detail
	t.LastDurationMs = rec.DurationMs
	if rec.ThreadID != "" {
		t.LastThreadID = rec.ThreadID
	}
	t.RunCount++
	switch rec.Status {
	case "ok":
		t.SuccessCount++
		t.ConsecutiveErrors = 0
	case "error":
		t.ErrorCount++
		t.ConsecutiveErrors++
		if s.cfg.AutoPauseAfterErrors > 0 && t.ConsecutiveErrors >= s.cfg.AutoPauseAfterErrors && t.Enabled {
			t.Enabled = false
			t.NextRunAt = nil
			t.LastDetail = strings.TrimSpace(t.LastDetail + fmt.Sprintf("（连续失败 %d 次已自动暂停）", t.ConsecutiveErrors))
			return true
		}
	}
	return false
}

func (s *taskScheduler) advanceTaskAfterRun(id string, rec RunRecord, now time.Time) bool {
	s.mu.Lock()
	t, ok := s.tasks[id]
	if !ok {
		s.mu.Unlock()
		return false
	}
	tripped := s.recordTaskMetricsLocked(t, rec, now)
	if tripped {
		rec.Detail = t.LastDetail
	} else if t.Kind == ScheduleAt {
		t.Enabled = false
		t.NextRunAt = nil
	} else if next, err := computeNextSchedule(*t, now); err == nil {
		t.NextRunAt = next
	}
	s.appendHistoryLocked(rec)
	raw, kv := s.snapshotStateLocked()
	s.mu.Unlock()

	s.persist(raw, kv)
	return tripped
}

func (s *taskScheduler) appendHistoryLocked(rec RunRecord) {
	s.history = append(s.history, rec)
	capLim := s.cfg.HistoryRetentionLimit
	if capLim < 20 {
		capLim = 200
	}
	if len(s.history) > capLim {
		s.history = s.history[len(s.history)-capLim:]
	}
}

func (s *taskScheduler) dispatchPrompt(ctx context.Context, task ScheduledTask) (string, error) {
	s.mu.Lock()
	baseURL := s.cfg.ServerURL
	customURL := s.cfg.CustomServerURL
	token := s.cfg.Token
	defAgent := s.cfg.DefaultAgent
	defModel := s.cfg.DefaultModel
	client := s.client
	hostFn := s.hostDispatchFn
	s.mu.Unlock()

	model := strings.TrimSpace(task.Model)
	if model == "" && strings.EqualFold(strings.TrimSpace(task.Agent), defAgent) {
		model = defModel
	}

	// Out-of-the-box desktop dispatch: when no external server URL or token is
	// explicitly configured, dispatch directly through MyCode's permission-gated
	// `host.task.dispatch` reverse RPC so scheduled runs work with zero setup.
	if !customURL && token == "" && hostFn != nil {
		res, err := hostFn(ctx, sidecar.TaskDispatchRequest{
			Project:  task.Project,
			ThreadID: task.ThreadID,
			Agent:    task.Agent,
			Model:    model,
			Prompt:   task.Prompt,
			Title:    task.Name,
		})
		if err == nil && res != nil {
			return res.ThreadID, nil
		}
		if err != nil {
			// Surface clear host dispatch errors directly unless the host simply has no dispatcher wired.
			if !strings.Contains(strings.ToLower(err.Error()), "unavailable") {
				return "", err
			}
		}
	}

	var method string
	var params map[string]any
	if strings.TrimSpace(task.ThreadID) != "" {
		method = "thread.send"
		params = map[string]any{
			"thread_id": task.ThreadID,
			"text":      task.Prompt,
		}
	} else {
		method = "thread.create"
		mode := "quick"
		params = map[string]any{
			"workspace_mode": mode,
			"provider":       task.Agent,
			"prompt":         task.Prompt,
		}
		if model != "" {
			params["model"] = model
		}
		if proj := strings.TrimSpace(task.Project); proj != "" {
			params["workspace_mode"] = "main"
			params["repo_name"] = proj
		}
	}

	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      time.Now().UnixNano(),
		"method":  method,
		"params":  params,
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(baseURL, "/")+"/api/v1/desktop/rpc", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("server HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var rpcResp struct {
		Result struct {
			ID string `json:"id"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &rpcResp); err != nil {
		return "", err
	}
	if rpcResp.Error != nil {
		return "", errors.New(rpcResp.Error.Message)
	}
	if task.ThreadID != "" {
		return task.ThreadID, nil
	}
	return rpcResp.Result.ID, nil
}

func (s *taskScheduler) ListWorkspaceRepos(ctx context.Context) []sidecar.RepoSummary {
	s.mu.Lock()
	fn := s.workspaceInfoFn
	s.mu.Unlock()
	if fn == nil {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	snap, err := fn(cctx)
	if err != nil || snap == nil {
		return nil
	}
	return snap.Repos
}

// acquireCrossProcessLock uses O_CREATE|O_EXCL atomic lockfiles with stale-lock recovery.
func (s *taskScheduler) acquireCrossProcessLock(taskID string, now time.Time) (func(), bool) {
	if err := os.MkdirAll(s.lockDir, 0o700); err != nil {
		return func() {}, true
	}
	safeName := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, taskID)
	lockPath := filepath.Join(s.lockDir, safeName+".lock")

	tryCreate := func() bool {
		f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return false
		}
		_, _ = fmt.Fprintf(f, "pid=%d\nat=%s\n", os.Getpid(), now.Format(time.RFC3339))
		_ = f.Close()
		return true
	}

	if tryCreate() {
		return func() { _ = os.Remove(lockPath) }, true
	}
	// Reclaim stale lock if older than staleLockTTL.
	if st, err := os.Stat(lockPath); err == nil && time.Since(st.ModTime()) > staleLockTTL {
		_ = os.Remove(lockPath)
		if tryCreate() {
			return func() { _ = os.Remove(lockPath) }, true
		}
	}
	return nil, false
}
