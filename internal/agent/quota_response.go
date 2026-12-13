package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

type Quota struct {
	Plan    string
	Windows []QuotaWindow
	Details []string
}

type QuotaWindow struct {
	Name        string
	Minutes     int
	UsedPercent float64
	ResetsAt    time.Time
}

var ErrQuotaUnavailable = errors.New("account usage unavailable")

const (
	quotaFiveHours = 5 * 60
	quotaWeek      = 7 * 24 * 60
	quotaMonth     = 30 * 24 * 60
)

func (q *Quota) addWindow(name string, minutes int, percent *float64, reset time.Time) {
	if percent != nil && !math.IsNaN(*percent) && !math.IsInf(*percent, 0) && (minutes > 0 || name != "") {
		q.Windows = append(q.Windows, QuotaWindow{name, minutes, min(100, max(0, *percent)), reset})
	}
}

func (q Quota) reading() (Quota, error) {
	if len(q.Windows) == 0 && len(q.Details) == 0 {
		return Quota{}, ErrQuotaUnavailable
	}
	return q, nil
}

func quotaSeconds(n int64) time.Time {
	if n <= 0 {
		return time.Time{}
	}
	return time.Unix(n, 0)
}

func quotaTime(value string) time.Time {
	parsed, _ := time.Parse(time.RFC3339Nano, value)
	return parsed
}

func parseCodexQuota(data []byte) (Quota, error) {
	type window struct {
		Used    *float64 `json:"usedPercent"`
		Minutes int      `json:"windowDurationMins"`
		Reset   int64    `json:"resetsAt"`
	}
	type limits struct {
		Name    string `json:"limitName"`
		ID      string `json:"limitId"`
		Primary window `json:"primary"`
		Second  window `json:"secondary"`
		Plan    string `json:"planType"`
	}
	var reply struct {
		Limits limits            `json:"rateLimits"`
		ByID   map[string]limits `json:"rateLimitsByLimitId"`
	}
	if err := json.Unmarshal(data, &reply); err != nil {
		return Quota{}, err
	}
	q := Quota{Plan: reply.Limits.Plan}
	add := func(name string, w window) {
		q.addWindow(name, w.Minutes, w.Used, quotaSeconds(w.Reset))
	}
	main := reply.Limits
	if main.Primary.Used == nil && main.Second.Used == nil {
		main = reply.ByID["codex"]
	}
	q.Plan = firstNonEmpty(q.Plan, main.Plan)
	add("", main.Primary)
	add("", main.Second)
	for _, id := range slices.Sorted(maps.Keys(reply.ByID)) {
		if id == "codex" || id == main.ID {
			continue
		}
		bucket := reply.ByID[id]
		name := firstNonEmpty(bucket.Name, id)
		add(name, bucket.Primary)
		add(name, bucket.Second)
	}
	return q.reading()
}

func parseCodexWebQuota(data []byte) (Quota, error) {
	type window struct {
		Used    *float64 `json:"used_percent"`
		Seconds int      `json:"limit_window_seconds"`
		Reset   int64    `json:"reset_at"`
	}
	type limits struct {
		Primary window `json:"primary_window"`
		Second  window `json:"secondary_window"`
	}
	var reply struct {
		Plan       string `json:"plan_type"`
		Limits     limits `json:"rate_limit"`
		Additional []struct {
			Name    string `json:"limit_name"`
			Feature string `json:"metered_feature"`
			Limits  limits `json:"rate_limit"`
		} `json:"additional_rate_limits"`
	}
	if err := json.Unmarshal(data, &reply); err != nil {
		return Quota{}, err
	}
	q := Quota{Plan: reply.Plan}
	add := func(name string, l limits) {
		for _, w := range []window{l.Primary, l.Second} {
			q.addWindow(name, w.Seconds/60, w.Used, quotaSeconds(w.Reset))
		}
	}
	add("", reply.Limits)
	for _, l := range reply.Additional {
		add(firstNonEmpty(l.Name, l.Feature), l.Limits)
	}
	return q.reading()
}

func parseClaudeQuota(data []byte) (Quota, error) {
	type window struct {
		Used        *float64        `json:"utilization"`
		UsedPercent *float64        `json:"used_percentage"`
		Reset       json.RawMessage `json:"resets_at"`
	}
	var reply map[string]json.RawMessage
	if err := json.Unmarshal(data, &reply); err != nil {
		return Quota{}, err
	}
	names := []struct {
		key, name string
		minutes   int
	}{
		{"five_hour", "", quotaFiveHours},
		{"seven_day", "", quotaWeek},
		{"seven_day_sonnet", "Sonnet", quotaWeek},
		{"seven_day_opus", "Opus", quotaWeek},
		{"fable_weekly", "Fable", quotaWeek},
	}
	var q Quota
	for _, item := range names {
		raw := reply[item.key]
		if item.key == "fable_weekly" {
			for _, key := range []string{"fable_weekly", "seven_day_fable", "fable_seven_day"} {
				if len(reply[key]) > 0 && string(reply[key]) != "null" {
					raw = reply[key]
					break
				}
			}
		}
		var w window
		if json.Unmarshal(raw, &w) != nil {
			continue
		}
		used := w.UsedPercent
		if used == nil {
			used = w.Used
		}
		q.addWindow(item.name, item.minutes, used, quotaTimestamp(w.Reset))
	}
	return q.reading()
}

func quotaTimestamp(raw json.RawMessage) time.Time {
	value := strings.Trim(string(raw), "\"")
	if n, err := strconv.ParseInt(value, 10, 64); err == nil {
		if n > 10_000_000_000 {
			return time.UnixMilli(n)
		}
		return quotaSeconds(n)
	}
	return quotaTime(value)
}

func parseAntigravityQuota(data []byte) (Quota, error) {
	for _, line := range bytes.Split(data, []byte("\n")) {
		var reply struct {
			Status  string `json:"status"`
			Command struct {
				Name string `json:"name"`
				Data struct {
					Groups []struct {
						Name    string `json:"name"`
						Buckets []struct {
							Name      string   `json:"name"`
							Window    string   `json:"window"`
							Remaining *float64 `json:"remaining_fraction"`
							Reset     string   `json:"reset_time"`
							Disabled  bool     `json:"disabled"`
						} `json:"buckets"`
					} `json:"groups"`
				} `json:"data"`
			} `json:"command"`
		}
		// A model completion or login banner is never a quota reading.
		if json.Unmarshal(line, &reply) != nil || reply.Status != "SUCCESS" || reply.Command.Name != "usage" {
			continue
		}
		var q Quota
		minutes := map[string]int{"5h": quotaFiveHours, "daily": 1440, "weekly": quotaWeek, "monthly": quotaMonth}
		for _, group := range reply.Command.Data.Groups {
			for _, w := range group.Buckets {
				if w.Disabled || w.Remaining == nil {
					continue
				}
				used := (1 - *w.Remaining) * 100
				q.addWindow(firstNonEmpty(group.Name, w.Name, w.Window), minutes[w.Window], &used, quotaTime(w.Reset))
			}
		}
		return q.reading()
	}
	return Quota{}, ErrQuotaUnavailable
}
