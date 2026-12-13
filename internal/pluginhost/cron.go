package pluginhost

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mycode/internal/contract/plugin"
)

// CronRunner executes a plugin's named cron task.
type CronRunner func(ctx context.Context, pluginID, taskName string) error

// CronSchedule computes the next trigger time after a given timestamp.
type CronSchedule interface {
	Next(after time.Time) time.Time
}

type everySchedule struct {
	interval time.Duration
}

func (e everySchedule) Next(after time.Time) time.Time {
	return after.Add(e.interval)
}

type fiveFieldCron struct {
	minutes map[int]bool
	hours   map[int]bool
	dom     map[int]bool
	months  map[int]bool
	dow     map[int]bool
}

func (c *fiveFieldCron) Next(after time.Time) time.Time {
	t := after.UTC().Truncate(time.Minute).Add(time.Minute)
	limit := t.Add(4 * 366 * 24 * time.Hour)
	for !t.After(limit) {
		if !c.months[int(t.Month())] {
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, time.UTC)
			continue
		}
		if !c.dom[t.Day()] || !c.dow[int(t.Weekday())] {
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, time.UTC)
			continue
		}
		if !c.hours[t.Hour()] {
			t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, time.UTC)
			continue
		}
		if !c.minutes[t.Minute()] {
			t = t.Add(time.Minute)
			continue
		}
		return t
	}
	return after.Add(24 * time.Hour)
}

// ParseCronSchedule parses "@every <duration>", shorthand aliases, or standard 5-field cron.
func ParseCronSchedule(expr string) (CronSchedule, error) {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return nil, errors.New("cron: empty schedule")
	}
	if strings.HasPrefix(expr, "@every ") {
		durStr := strings.TrimSpace(strings.TrimPrefix(expr, "@every "))
		d, err := time.ParseDuration(durStr)
		if err != nil || d <= 0 {
			return nil, fmt.Errorf("cron: invalid @every duration %q", durStr)
		}
		return everySchedule{interval: d}, nil
	}
	switch expr {
	case "@hourly":
		expr = "0 * * * *"
	case "@daily", "@midnight":
		expr = "0 0 * * *"
	case "@weekly":
		expr = "0 0 * * 0"
	case "@monthly":
		expr = "0 0 1 * *"
	}

	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return nil, fmt.Errorf("cron: expected 5 fields or @every, got %q", expr)
	}
	mins, err := parseCronField(fields[0], 0, 59)
	if err != nil {
		return nil, fmt.Errorf("cron minute: %w", err)
	}
	hrs, err := parseCronField(fields[1], 0, 23)
	if err != nil {
		return nil, fmt.Errorf("cron hour: %w", err)
	}
	dom, err := parseCronField(fields[2], 1, 31)
	if err != nil {
		return nil, fmt.Errorf("cron dom: %w", err)
	}
	months, err := parseCronField(fields[3], 1, 12)
	if err != nil {
		return nil, fmt.Errorf("cron month: %w", err)
	}
	dow, err := parseCronField(fields[4], 0, 7)
	if err != nil {
		return nil, fmt.Errorf("cron dow: %w", err)
	}
	if dow[7] {
		dow[0] = true
		delete(dow, 7)
	}
	return &fiveFieldCron{minutes: mins, hours: hrs, dom: dom, months: months, dow: dow}, nil
}

func parseCronField(field string, minVal, maxVal int) (map[int]bool, error) {
	out := make(map[int]bool)
	for _, part := range strings.Split(field, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, fmt.Errorf("empty segment in %q", field)
		}
		step := 1
		rangePart := part
		if strings.Contains(part, "/") {
			segs := strings.Split(part, "/")
			if len(segs) != 2 {
				return nil, fmt.Errorf("invalid step syntax %q", part)
			}
			s, err := strconv.Atoi(segs[1])
			if err != nil || s <= 0 {
				return nil, fmt.Errorf("invalid step %q", segs[1])
			}
			step = s
			rangePart = segs[0]
		}
		start, end := minVal, maxVal
		switch {
		case rangePart == "*":
		case strings.Contains(rangePart, "-"):
			bounds := strings.Split(rangePart, "-")
			if len(bounds) != 2 {
				return nil, fmt.Errorf("invalid range %q", rangePart)
			}
			a, err1 := strconv.Atoi(bounds[0])
			b, err2 := strconv.Atoi(bounds[1])
			if err1 != nil || err2 != nil || a < minVal || b > maxVal || a > b {
				return nil, fmt.Errorf("range out of bounds %q (%d..%d)", rangePart, minVal, maxVal)
			}
			start, end = a, b
		default:
			v, err := strconv.Atoi(rangePart)
			if err != nil || v < minVal || v > maxVal {
				return nil, fmt.Errorf("value out of bounds %q (%d..%d)", rangePart, minVal, maxVal)
			}
			start = v
			if !strings.Contains(part, "/") {
				end = v
			}
		}
		for v := start; v <= end; v += step {
			out[v] = true
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("field %q matched no values", field)
	}
	return out, nil
}

type scheduledTask struct {
	key      string
	pluginID string
	decl     plugin.CronDeclaration
	schedule CronSchedule
	timeout  time.Duration

	running atomic.Bool
	cancel  context.CancelFunc
	done    chan struct{}
}

// CronScheduler manages non-reentrant plugin cron tasks.
type CronScheduler struct {
	runner CronRunner
	onLog  func(pluginID, level, msg string)

	mu      sync.Mutex
	started bool
	baseCtx context.Context
	cancel  context.CancelFunc
	tasks   map[string]*scheduledTask
}

// NewCronScheduler creates a stopped CronScheduler.
func NewCronScheduler(runner CronRunner, onLog func(pluginID, level, msg string)) *CronScheduler {
	return &CronScheduler{
		runner: runner,
		onLog:  onLog,
		tasks:  make(map[string]*scheduledTask),
	}
}

// Start starts all registered cron loops.
func (c *CronScheduler) Start(ctx context.Context) {
	c.mu.Lock()
	if c.started {
		c.mu.Unlock()
		return
	}
	c.baseCtx, c.cancel = context.WithCancel(ctx)
	c.started = true
	for _, t := range c.tasks {
		c.launchTaskLocked(t)
	}
	c.mu.Unlock()
}

// Stop cancels all active cron loops and waits for them to exit.
func (c *CronScheduler) Stop() {
	c.mu.Lock()
	if !c.started {
		c.mu.Unlock()
		return
	}
	c.started = false
	if c.cancel != nil {
		c.cancel()
	}
	waiters := make([]chan struct{}, 0, len(c.tasks))
	for _, t := range c.tasks {
		if t.cancel != nil {
			t.cancel()
		}
		if t.done != nil {
			waiters = append(waiters, t.done)
		}
	}
	c.mu.Unlock()

	for _, ch := range waiters {
		<-ch
	}
}

// RegisterPlugin replaces all scheduled tasks for pluginID.
func (c *CronScheduler) RegisterPlugin(pluginID string, decls []plugin.CronDeclaration) error {
	parsed := make([]*scheduledTask, 0, len(decls))
	for _, d := range decls {
		name := strings.TrimSpace(d.Name)
		if name == "" {
			return errors.New("cron: task name is required")
		}
		sched, err := ParseCronSchedule(d.Schedule)
		if err != nil {
			return fmt.Errorf("cron %s/%s: %w", pluginID, name, err)
		}
		timeout := time.Duration(d.TimeoutSeconds) * time.Second
		if timeout <= 0 {
			timeout = 30 * time.Second
		}
		parsed = append(parsed, &scheduledTask{
			key:      pluginID + ":" + name,
			pluginID: pluginID,
			decl:     d,
			schedule: sched,
			timeout:  timeout,
		})
	}

	c.UnregisterPlugin(pluginID)

	c.mu.Lock()
	defer c.mu.Unlock()
	for _, t := range parsed {
		c.tasks[t.key] = t
		if c.started {
			c.launchTaskLocked(t)
		}
	}
	return nil
}

// UnregisterPlugin stops and removes all scheduled tasks belonging to pluginID.
func (c *CronScheduler) UnregisterPlugin(pluginID string) {
	c.mu.Lock()
	prefix := pluginID + ":"
	var waiters []chan struct{}
	for k, t := range c.tasks {
		if strings.HasPrefix(k, prefix) {
			if t.cancel != nil {
				t.cancel()
			}
			if t.done != nil {
				waiters = append(waiters, t.done)
			}
			delete(c.tasks, k)
		}
	}
	c.mu.Unlock()

	for _, ch := range waiters {
		<-ch
	}
}

func (c *CronScheduler) launchTaskLocked(t *scheduledTask) {
	tctx, cancel := context.WithCancel(c.baseCtx)
	t.cancel = cancel
	t.done = make(chan struct{})
	go func() {
		defer close(t.done)
		for {
			next := t.schedule.Next(time.Now().UTC())
			wait := time.Until(next)
			if wait < time.Millisecond {
				wait = time.Millisecond
			}
			timer := time.NewTimer(wait)
			select {
			case <-tctx.Done():
				timer.Stop()
				return
			case <-timer.C:
				c.executeOnce(tctx, t)
			}
		}
	}()
}

func (c *CronScheduler) executeOnce(parent context.Context, t *scheduledTask) {
	if !t.running.CompareAndSwap(false, true) {
		if c.onLog != nil {
			c.onLog(t.pluginID, "warn", fmt.Sprintf("cron task %q skipped (previous run still active)", t.decl.Name))
		}
		return
	}
	defer t.running.Store(false)

	runCtx, cancel := context.WithTimeout(parent, t.timeout)
	defer cancel()
	if err := c.runner(runCtx, t.pluginID, t.decl.Name); err != nil {
		if c.onLog != nil {
			c.onLog(t.pluginID, "error", fmt.Sprintf("cron task %q failed: %v", t.decl.Name, err))
		}
	}
}
