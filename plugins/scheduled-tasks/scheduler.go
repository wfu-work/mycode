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
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// MinEveryInterval enforces Codey's >=5 minute safety floor on repeating intervals.
	MinEveryInterval = 5 * time.Minute
	// MissedGraceWindow marks runs older than 10 minutes as missed rather than storm-firing after sleep.
	MissedGraceWindow = 10 * time.Minute
	staleLockTTL      = 2 * time.Hour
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
	ID              string       `json:"id"`
	Name            string       `json:"name"`
	Owner           string       `json:"owner,omitempty"` // "user" or "bot:<id>"
	Kind            ScheduleKind `json:"kind"`
	CronExpr        string       `json:"cron_expr,omitempty"`
	Timezone        string       `json:"timezone,omitempty"` // IANA tz (e.g. "Asia/Shanghai", "UTC")
	IntervalSeconds int64        `json:"interval_seconds,omitempty"`
	RunAt           *time.Time   `json:"run_at,omitempty"`
	Project         string       `json:"project,omitempty"`
	ThreadID        string       `json:"thread_id,omitempty"` // Optional bound thread to continue
	Agent           string       `json:"agent,omitempty"`
	Prompt          string       `json:"prompt"`
	Enabled         bool         `json:"enabled"`
	NextRunAt       *time.Time   `json:"next_run_at,omitempty"`
	LastRunAt       *time.Time   `json:"last_run_at,omitempty"`
	LastStatus      string       `json:"last_status,omitempty"`
	CreatedAt       time.Time    `json:"created_at"`
}

// RunRecord captures one scheduled execution attempt (executed, missed, locked, or failed).
type RunRecord struct {
	TaskID   string    `json:"task_id"`
	TaskName string    `json:"task_name"`
	Status   string    `json:"status"` // "ok", "missed", "error", "skipped_locked"
	ThreadID string    `json:"thread_id,omitempty"`
	Detail   string    `json:"detail,omitempty"`
	RanAt    time.Time `json:"ran_at"`
}

type schedulerConfig struct {
	ServerURL    string
	Token        string
	DefaultAgent string
	PreventSleep bool
}

type taskScheduler struct {
	mu         sync.Mutex
	cfg        schedulerConfig
	tasks      map[string]*ScheduledTask
	history    []RunRecord
	lockDir    string
	nowFn      func() time.Time
	client     *http.Client
	wakeLockFn func() func()
	seq        int
}

func newTaskScheduler(lockDir string) *taskScheduler {
	if lockDir == "" {
		lockDir = filepath.Join(os.TempDir(), "mycode-scheduled-tasks-locks")
	}
	return &taskScheduler{
		cfg: schedulerConfig{
			ServerURL:    "http://127.0.0.1:9420",
			DefaultAgent: "claude",
			PreventSleep: true,
		},
		tasks:      make(map[string]*ScheduledTask),
		lockDir:    lockDir,
		nowFn:      time.Now,
		client:     &http.Client{Timeout: 15 * time.Second},
		wakeLockFn: acquireSystemWakeLock,
	}
}

func (s *taskScheduler) applyConfig(raw map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if raw == nil {
		return
	}
	if v, ok := raw["mycode_server_url"].(string); ok && strings.TrimSpace(v) != "" {
		s.cfg.ServerURL = strings.TrimRight(strings.TrimSpace(v), "/")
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

func (s *taskScheduler) now() time.Time {
	if s.nowFn != nil {
		return s.nowFn()
	}
	return time.Now()
}

// CreateTask validates, normalizes (enforcing MinEveryInterval >= 5m), computes NextRunAt, and saves task.
func (s *taskScheduler) CreateTask(in ScheduledTask) (ScheduledTask, error) {
	in.Prompt = strings.TrimSpace(in.Prompt)
	if in.Prompt == "" {
		return ScheduledTask{}, errors.New("prompt is required")
	}
	if in.Name == "" {
		in.Name = truncateText(in.Prompt, 42)
	}
	if in.Owner == "" {
		in.Owner = "user"
	}

	now := s.now().UTC()
	in.CreatedAt = now
	in.Enabled = true

	switch in.Kind {
	case ScheduleEvery:
		minSecs := int64(MinEveryInterval / time.Second)
		if in.IntervalSeconds < minSecs {
			in.IntervalSeconds = minSecs
		}
		next := now.Add(time.Duration(in.IntervalSeconds) * time.Second)
		in.NextRunAt = &next
	case ScheduleCron:
		next, err := nextCronTime(in.CronExpr, in.Timezone, now)
		if err != nil {
			return ScheduledTask{}, err
		}
		in.NextRunAt = &next
	case ScheduleAt:
		if in.RunAt == nil || in.RunAt.IsZero() {
			return ScheduledTask{}, errors.New("run_at timestamp is required for 'at' schedule")
		}
		t := in.RunAt.UTC()
		in.RunAt = &t
		in.NextRunAt = &t
	default:
		return ScheduledTask{}, fmt.Errorf("unsupported schedule kind %q", in.Kind)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(in.ID) == "" {
		s.seq++
		in.ID = fmt.Sprintf("task-%d-%d", now.Unix(), s.seq)
	}
	if in.Agent == "" {
		in.Agent = s.cfg.DefaultAgent
	}
	cp := in
	s.tasks[cp.ID] = &cp
	return cp, nil
}

func (s *taskScheduler) ListTasks() []ScheduledTask {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ScheduledTask, 0, len(s.tasks))
	for _, t := range s.tasks {
		out = append(out, *t)
	}
	sort.Slice(out, func(i, j int) bool {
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

func (s *taskScheduler) ToggleTask(id string) (ScheduledTask, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tasks[id]
	if !ok {
		return ScheduledTask{}, false
	}
	t.Enabled = !t.Enabled
	if t.Enabled && t.NextRunAt == nil {
		if next, err := computeNextSchedule(*t, s.now().UTC()); err == nil && next != nil {
			t.NextRunAt = next
		}
	}
	return *t, true
}

func (s *taskScheduler) DeleteTask(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.tasks[id]; !ok {
		return false
	}
	delete(s.tasks, id)
	return true
}

// Tick evaluates all enabled tasks against current time:
// - Stale tasks past MissedGraceWindow (10m) are recorded as `missed` and rescheduled.
// - Due tasks within grace acquire a cross-process lock and optional wake-lock, then dispatch.
func (s *taskScheduler) Tick(ctx context.Context) []RunRecord {
	now := s.now().UTC()
	var due []*ScheduledTask

	s.mu.Lock()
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

	var executed []RunRecord
	for _, task := range due {
		delay := now.Sub(*task.NextRunAt)
		if delay > MissedGraceWindow {
			rec := RunRecord{
				TaskID:   task.ID,
				TaskName: task.Name,
				Status:   "missed",
				Detail:   fmt.Sprintf("missed by %s (>%s grace)", delay.Round(time.Second), MissedGraceWindow),
				RanAt:    now,
			}
			s.advanceTaskAfterRun(task.ID, rec, now)
			executed = append(executed, rec)
			continue
		}
		rec := s.executeTask(ctx, *task, now)
		s.advanceTaskAfterRun(task.ID, rec, now)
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
	rec := s.executeTask(ctx, cp, now)
	s.mu.Lock()
	if cur, ok := s.tasks[id]; ok {
		cur.LastRunAt = &now
		cur.LastStatus = rec.Status
	}
	s.appendHistoryLocked(rec)
	s.mu.Unlock()
	return rec, nil
}

func (s *taskScheduler) executeTask(ctx context.Context, task ScheduledTask, now time.Time) RunRecord {
	unlock, locked := s.acquireCrossProcessLock(task.ID, now)
	if !locked {
		return RunRecord{
			TaskID:   task.ID,
			TaskName: task.Name,
			Status:   "skipped_locked",
			Detail:   "another process holds the task execution lock",
			RanAt:    now,
		}
	}
	defer unlock()

	s.mu.Lock()
	preventSleep := s.cfg.PreventSleep
	wakeFn := s.wakeLockFn
	s.mu.Unlock()
	if preventSleep && wakeFn != nil {
		if release := wakeFn(); release != nil {
			defer release()
		}
	}

	threadID, err := s.dispatchPrompt(ctx, task)
	if err != nil {
		return RunRecord{
			TaskID:   task.ID,
			TaskName: task.Name,
			Status:   "error",
			Detail:   err.Error(),
			RanAt:    now,
		}
	}
	return RunRecord{
		TaskID:   task.ID,
		TaskName: task.Name,
		Status:   "ok",
		ThreadID: threadID,
		Detail:   "dispatched to " + task.Agent,
		RanAt:    now,
	}
}

func (s *taskScheduler) advanceTaskAfterRun(id string, rec RunRecord, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tasks[id]
	if !ok {
		return
	}
	t.LastRunAt = &now
	t.LastStatus = rec.Status
	if t.Kind == ScheduleAt {
		t.Enabled = false
		t.NextRunAt = nil
	} else if next, err := computeNextSchedule(*t, now); err == nil {
		t.NextRunAt = next
	}
	s.appendHistoryLocked(rec)
}

func (s *taskScheduler) appendHistoryLocked(rec RunRecord) {
	s.history = append(s.history, rec)
	if len(s.history) > 200 {
		s.history = s.history[len(s.history)-200:]
	}
}

func (s *taskScheduler) dispatchPrompt(ctx context.Context, task ScheduledTask) (string, error) {
	s.mu.Lock()
	baseURL := s.cfg.ServerURL
	token := s.cfg.Token
	client := s.client
	s.mu.Unlock()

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
		if proj := strings.TrimSpace(task.Project); proj != "" {
			params["workspace_mode"] = "worktree"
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

func acquireSystemWakeLock() func() {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		if path, err := exec.LookPath("caffeinate"); err == nil {
			cmd = exec.Command(path, "-i", "-w", strconv.Itoa(os.Getpid()))
		}
	case "linux":
		if path, err := exec.LookPath("systemd-inhibit"); err == nil {
			cmd = exec.Command(path, "--what=idle", "--who=MyCode", "--why=Scheduled task running", "sleep", "3600")
		}
	}
	if cmd == nil {
		return nil
	}
	if err := cmd.Start(); err != nil {
		return nil
	}
	return func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}
}

func computeNextSchedule(t ScheduledTask, from time.Time) (*time.Time, error) {
	switch t.Kind {
	case ScheduleEvery:
		secs := t.IntervalSeconds
		if minSecs := int64(MinEveryInterval / time.Second); secs < minSecs {
			secs = minSecs
		}
		next := from.Add(time.Duration(secs) * time.Second)
		return &next, nil
	case ScheduleCron:
		next, err := nextCronTime(t.CronExpr, t.Timezone, from)
		if err != nil {
			return nil, err
		}
		return &next, nil
	case ScheduleAt:
		return nil, nil
	default:
		return nil, fmt.Errorf("unsupported kind %q", t.Kind)
	}
}

// nextCronTime computes the next UTC time strictly after `from` matching a
// standard 5-field cron expression (`min hour dom month dow`) in the given IANA timezone.
func nextCronTime(expr, tzName string, from time.Time) (time.Time, error) {
	fields := strings.Fields(strings.TrimSpace(expr))
	if len(fields) != 5 {
		return time.Time{}, fmt.Errorf("cron expression must have 5 fields, got %d (%q)", len(fields), expr)
	}
	loc := time.Local
	if strings.TrimSpace(tzName) != "" {
		loaded, err := time.LoadLocation(strings.TrimSpace(tzName))
		if err != nil {
			return time.Time{}, fmt.Errorf("invalid IANA timezone %q: %w", tzName, err)
		}
		loc = loaded
	}

	mins, err := parseCronField(fields[0], 0, 59)
	if err != nil {
		return time.Time{}, fmt.Errorf("minute field: %w", err)
	}
	hours, err := parseCronField(fields[1], 0, 23)
	if err != nil {
		return time.Time{}, fmt.Errorf("hour field: %w", err)
	}
	doms, err := parseCronField(fields[2], 1, 31)
	if err != nil {
		return time.Time{}, fmt.Errorf("day-of-month field: %w", err)
	}
	months, err := parseCronField(fields[3], 1, 12)
	if err != nil {
		return time.Time{}, fmt.Errorf("month field: %w", err)
	}
	dows, err := parseCronField(fields[4], 0, 6)
	if err != nil {
		return time.Time{}, fmt.Errorf("day-of-week field: %w", err)
	}

	cand := from.In(loc).Truncate(time.Minute).Add(time.Minute)
	limit := cand.AddDate(1, 0, 0)
	for cand.Before(limit) {
		if !months[int(cand.Month())] {
			cand = time.Date(cand.Year(), cand.Month()+1, 1, 0, 0, 0, 0, loc)
			continue
		}
		if !doms[cand.Day()] || !dows[int(cand.Weekday())] {
			cand = time.Date(cand.Year(), cand.Month(), cand.Day()+1, 0, 0, 0, 0, loc)
			continue
		}
		if !hours[cand.Hour()] {
			cand = time.Date(cand.Year(), cand.Month(), cand.Day(), cand.Hour()+1, 0, 0, 0, loc)
			continue
		}
		if !mins[cand.Minute()] {
			cand = cand.Add(time.Minute)
			continue
		}
		return cand.UTC(), nil
	}
	return time.Time{}, errors.New("cron expression has no match within 1 year")
}

func parseCronField(spec string, minVal, maxVal int) (map[int]bool, error) {
	allowed := make(map[int]bool)
	for _, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, errors.New("empty cron element")
		}
		step := 1
		rangePart := part
		if base, stepStr, ok := strings.Cut(part, "/"); ok {
			rangePart = base
			st, err := strconv.Atoi(stepStr)
			if err != nil || st <= 0 {
				return nil, fmt.Errorf("invalid step %q", stepStr)
			}
			step = st
		}
		var lo, hi int
		if rangePart == "*" {
			lo, hi = minVal, maxVal
		} else if a, b, ok := strings.Cut(rangePart, "-"); ok {
			var err error
			lo, err = strconv.Atoi(a)
			if err != nil {
				return nil, fmt.Errorf("invalid range start %q", a)
			}
			hi, err = strconv.Atoi(b)
			if err != nil {
				return nil, fmt.Errorf("invalid range end %q", b)
			}
		} else {
			v, err := strconv.Atoi(rangePart)
			if err != nil {
				return nil, fmt.Errorf("invalid value %q", rangePart)
			}
			// Allow Sunday as 7 in dow field.
			if maxVal == 6 && v == 7 {
				v = 0
			}
			lo, hi = v, v
		}
		if lo < minVal || hi > maxVal || lo > hi {
			return nil, fmt.Errorf("value out of bounds [%d..%d]: %q", minVal, maxVal, part)
		}
		for v := lo; v <= hi; v += step {
			allowed[v] = true
		}
	}
	return allowed, nil
}

func truncateText(s string, maxRunes int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxRunes {
		return string(r)
	}
	return string(r[:maxRunes-1]) + "…"
}
