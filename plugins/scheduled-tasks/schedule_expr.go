package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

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

func defaultTimezone() string {
	name := time.Local.String()
	if name != "" && name != "Local" {
		return name
	}
	return "Asia/Shanghai"
}

func loadLocationOrLocal(tzName string) *time.Location {
	if trimmed := strings.TrimSpace(tzName); trimmed != "" {
		if loc, err := time.LoadLocation(trimmed); err == nil {
			return loc
		}
	}
	return time.Local
}

// parseEveryDuration parses friendly repeating intervals such as "30m", "2h", "1d", or "15" (minutes).
func parseEveryDuration(raw string) (time.Duration, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimPrefix(s, "every ")
	s = strings.TrimPrefix(s, "@every ")
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, errors.New("请填写间隔时长，例如 30m、2h 或 1d")
	}
	if strings.HasSuffix(s, "d") {
		numStr := strings.TrimSuffix(s, "d")
		days, err := strconv.Atoi(strings.TrimSpace(numStr))
		if err != nil || days <= 0 {
			return 0, fmt.Errorf("无效的天数间隔 %q（例如 1d）", raw)
		}
		return time.Duration(days) * 24 * time.Hour, nil
	}
	if mins, err := strconv.Atoi(s); err == nil && mins > 0 {
		return time.Duration(mins) * time.Minute, nil
	}
	dur, err := time.ParseDuration(s)
	if err != nil || dur <= 0 {
		return 0, fmt.Errorf("无效的间隔格式 %q（支持 15m、1h、4h、1d）", raw)
	}
	return dur, nil
}

// parseAtTime parses RFC3339 timestamps, local datetime ("2026-12-15 09:00"),
// clock times ("18:30"), or relative offsets ("+30m", "+2h", "+1d").
func parseAtTime(raw, tzName string, now time.Time) (time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, errors.New("请填写单次触发时间，例如 +30m、18:00 或 2026-12-15 09:00")
	}
	loc := loadLocationOrLocal(tzName)
	nowLocal := now.In(loc)

	if strings.HasPrefix(s, "+") {
		dur, err := parseEveryDuration(strings.TrimPrefix(s, "+"))
		if err != nil {
			return time.Time{}, err
		}
		return now.UTC().Add(dur), nil
	}
	// Bare relative duration like "30m" or "2h" or "1d".
	if dur, err := parseEveryDuration(s); err == nil && !strings.ContainsAny(s, ":-/") {
		return now.UTC().Add(dur), nil
	}
	if ts, err := time.Parse(time.RFC3339, s); err == nil {
		return ts.UTC(), nil
	}
	for _, layout := range []string{
		"2006-01-02 15:04:05",
		"2006-01-02 15:04",
		"2006-01-02T15:04:05",
		"2006-01-02T15:04",
	} {
		if ts, err := time.ParseInLocation(layout, s, loc); err == nil {
			return ts.UTC(), nil
		}
	}
	if hm, err := time.ParseInLocation("15:04", s, loc); err == nil {
		cand := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), hm.Hour(), hm.Minute(), 0, 0, loc)
		if !cand.After(nowLocal) {
			cand = cand.AddDate(0, 0, 1)
		}
		return cand.UTC(), nil
	}
	return time.Time{}, fmt.Errorf("无法识别触发时间 %q（支持 +30m、18:00、2026-12-15 09:00 或 RFC3339）", raw)
}

func formatIntervalSpec(secs int64) string {
	if secs <= 0 {
		return "5m"
	}
	if secs%86400 == 0 {
		return fmt.Sprintf("%dd", secs/86400)
	}
	if secs%3600 == 0 {
		return fmt.Sprintf("%dh", secs/3600)
	}
	return fmt.Sprintf("%dm", max(1, secs/60))
}

func describeScheduleBi(t ScheduledTask) (zh, en string) {
	switch t.Kind {
	case ScheduleEvery:
		secs := t.IntervalSeconds
		if secs%86400 == 0 {
			d := secs / 86400
			return fmt.Sprintf("每 %d 天", d), fmt.Sprintf("Every %dd", d)
		}
		if secs%3600 == 0 {
			h := secs / 3600
			return fmt.Sprintf("每 %d 小时", h), fmt.Sprintf("Every %dh", h)
		}
		m := max(1, secs/60)
		return fmt.Sprintf("每 %d 分钟", m), fmt.Sprintf("Every %dm", m)
	case ScheduleAt:
		if t.RunAt != nil {
			loc := loadLocationOrLocal(t.Timezone)
			ts := t.RunAt.In(loc).Format("01-02 15:04")
			return "单次 · " + ts, "Once · " + ts
		}
		return "单次定时", "One-shot"
	case ScheduleCron:
		fields := strings.Fields(strings.TrimSpace(t.CronExpr))
		if len(fields) == 5 {
			minF, hrF, domF, monF, dowF := fields[0], fields[1], fields[2], fields[3], fields[4]
			if domF == "*" && monF == "*" {
				if hrF == "*" && minF == "0" && dowF == "*" {
					return "每小时整点", "Hourly (:00)"
				}
				if hr, errH := strconv.Atoi(hrF); errH == nil {
					if mn, errM := strconv.Atoi(minF); errM == nil {
						hm := fmt.Sprintf("%02d:%02d", hr, mn)
						switch dowF {
						case "*":
							return "每天 " + hm, "Daily " + hm
						case "1-5":
							return "工作日 " + hm, "Weekdays " + hm
						case "0,6", "6,0":
							return "周末 " + hm, "Weekends " + hm
						case "1":
							return "每周一 " + hm, "Mon " + hm
						case "2":
							return "每周二 " + hm, "Tue " + hm
						case "3":
							return "每周三 " + hm, "Wed " + hm
						case "4":
							return "每周四 " + hm, "Thu " + hm
						case "5":
							return "每周五 " + hm, "Fri " + hm
						case "6":
							return "每周六 " + hm, "Sat " + hm
						case "0", "7":
							return "每周日 " + hm, "Sun " + hm
						}
					}
				}
			}
		}
		return "Cron · " + t.CronExpr, "Cron · " + t.CronExpr
	default:
		return string(t.Kind), string(t.Kind)
	}
}

func formatNextRunBi(next *time.Time, now time.Time, tzName string) (zh, en string) {
	if next == nil || next.IsZero() {
		return "无后续计划", "No upcoming run"
	}
	loc := loadLocationOrLocal(tzName)
	nl := next.In(loc)
	nowL := now.In(loc)
	diff := next.Sub(now)
	var relZh, relEn string
	switch {
	case diff <= 0:
		relZh, relEn = "即将触发", "Due now"
	case diff < time.Minute:
		relZh, relEn = "<1 分钟后", "<1m"
	case diff < time.Hour:
		m := int(diff.Minutes())
		relZh, relEn = fmt.Sprintf("%d 分钟后", m), fmt.Sprintf("in %dm", m)
	case diff < 24*time.Hour:
		h := int(diff.Hours())
		m := int(diff.Minutes()) % 60
		if m > 0 {
			relZh, relEn = fmt.Sprintf("%d 小时 %d 分后", h, m), fmt.Sprintf("in %dh %dm", h, m)
		} else {
			relZh, relEn = fmt.Sprintf("%d 小时后", h), fmt.Sprintf("in %dh", h)
		}
	default:
		d := int(diff.Hours() / 24)
		relZh, relEn = fmt.Sprintf("%d 天后", d), fmt.Sprintf("in %dd", d)
	}

	var clockZh, clockEn string
	if nl.Year() == nowL.Year() && nl.YearDay() == nowL.YearDay() {
		clockZh = "今天 " + nl.Format("15:04")
		clockEn = "Today " + nl.Format("15:04")
	} else if nl.Year() == nowL.Year() && nl.YearDay() == nowL.YearDay()+1 {
		clockZh = "明天 " + nl.Format("15:04")
		clockEn = "Tomorrow " + nl.Format("15:04")
	} else {
		clockZh = nl.Format("01-02 15:04")
		clockEn = nl.Format("01-02 15:04")
	}
	return fmt.Sprintf("%s（%s）", relZh, clockZh), fmt.Sprintf("%s (%s)", relEn, clockEn)
}

func formatPastTimeBi(past time.Time, now time.Time, tzName string) (zh, en string) {
	if past.IsZero() {
		return "尚未执行", "Never run"
	}
	loc := loadLocationOrLocal(tzName)
	pl := past.In(loc)
	diff := now.Sub(past)
	switch {
	case diff < time.Minute:
		return "刚刚", "Just now"
	case diff < time.Hour:
		m := int(diff.Minutes())
		return fmt.Sprintf("%d 分钟前", m), fmt.Sprintf("%dm ago", m)
	case diff < 24*time.Hour:
		return pl.Format("15:04:05"), pl.Format("15:04:05")
	default:
		return pl.Format("01-02 15:04"), pl.Format("01-02 15:04")
	}
}

func formatDurationMs(ms int64) string {
	if ms <= 0 {
		return "<1ms"
	}
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	return fmt.Sprintf("%.1fs", float64(ms)/1000.0)
}

// nextCronTime computes the next UTC time strictly after `from` matching a
// standard 5-field cron expression (`min hour dom month dow`) in the given IANA timezone.
func nextCronTime(expr, tzName string, from time.Time) (time.Time, error) {
	fields := strings.Fields(strings.TrimSpace(expr))
	if len(fields) != 5 {
		return time.Time{}, fmt.Errorf("Cron 表达式必须为 5 段（分 时 日 月 周），当前为 %d 段 (%q)", len(fields), expr)
	}
	loc := time.Local
	if strings.TrimSpace(tzName) != "" {
		loaded, err := time.LoadLocation(strings.TrimSpace(tzName))
		if err != nil {
			return time.Time{}, fmt.Errorf("无效的 IANA 时区 %q: %w", tzName, err)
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
