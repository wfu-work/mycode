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

func parseOpenCodeQuota(data []byte) (Quota, error) {
	type window struct {
		Used  *float64 `json:"percent"`
		Reset string   `json:"resetsAt"`
	}
	var reply struct {
		Usage struct {
			Rolling window `json:"rolling"`
			Weekly  window `json:"weekly"`
			Monthly window `json:"monthly"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(data, &reply); err != nil {
		return Quota{}, err
	}
	var q Quota
	q.addWindow("", quotaFiveHours, reply.Usage.Rolling.Used, quotaTime(reply.Usage.Rolling.Reset))
	q.addWindow("", quotaWeek, reply.Usage.Weekly.Used, quotaTime(reply.Usage.Weekly.Reset))
	q.addWindow("", quotaMonth, reply.Usage.Monthly.Used, quotaTime(reply.Usage.Monthly.Reset))
	return q.reading()
}

func parseHermesQuota(data []byte) (Quota, error) {
	var reply struct {
		Provider    string   `json:"provider"`
		Plan        string   `json:"plan"`
		Details     []string `json:"details"`
		Unavailable string   `json:"unavailable_reason"`
		Windows     []struct {
			Name  string   `json:"label"`
			Used  *float64 `json:"used_percent"`
			Reset string   `json:"resets_at"`
		} `json:"windows"`
	}
	if err := json.Unmarshal(data, &reply); err != nil {
		return Quota{}, err
	}
	if reply.Unavailable != "" || reply.Provider == "" {
		return Quota{}, ErrQuotaUnavailable
	}
	q := Quota{Plan: reply.Plan, Details: reply.Details}
	for _, w := range reply.Windows {
		q.addWindow(w.Name, 0, w.Used, quotaTime(w.Reset))
	}
	return q.reading()
}

func parseZCodeQuota(data []byte) (Quota, error) {
	var reply struct {
		Success bool `json:"success"`
		Code    int  `json:"code"`
		Data    struct {
			Plan   string `json:"level"`
			Limits []struct {
				Type       string   `json:"type"`
				Unit       int      `json:"unit"`
				Number     int      `json:"number"`
				Limit      float64  `json:"usage"`
				Used       *float64 `json:"currentValue"`
				Remaining  *float64 `json:"remaining"`
				Percentage *float64 `json:"percentage"`
				Reset      int64    `json:"nextResetTime"`
			} `json:"limits"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &reply); err != nil {
		return Quota{}, err
	}
	if !reply.Success || (reply.Code != 0 && reply.Code != 200) {
		return Quota{}, ErrQuotaUnavailable
	}
	q := Quota{Plan: reply.Data.Plan}
	multipliers := map[int]int{1: 1440, 3: 60, 5: 1, 6: quotaWeek}
	for _, w := range reply.Data.Limits {
		minutes := multipliers[w.Unit] * w.Number
		switch w.Type {
		case "TOKENS_LIMIT", "CREDIT_LIMIT":
		case "TIME_LIMIT":
			// The Coding Plan API represents the monthly MCP quota as a one-minute window.
			if w.Unit == 5 && w.Number == 1 {
				minutes = quotaMonth
			}
		default:
			continue
		}
		used := w.Percentage
		if w.Limit > 0 {
			switch {
			case w.Used != nil:
				percent := *w.Used / w.Limit * 100
				used = &percent
			case w.Remaining != nil:
				percent := (w.Limit - *w.Remaining) / w.Limit * 100
				used = &percent
			}
		}
		var reset time.Time
		if w.Reset > 0 {
			reset = time.UnixMilli(w.Reset)
		}
		q.addWindow("", minutes, used, reset)
	}
	return q.reading()
}

func parseGrokQuota(data []byte) (Quota, error) {
	type amount struct {
		Value json.RawMessage `json:"val"`
	}
	type billing struct {
		Plan    string   `json:"subscriptionTier"`
		Percent *float64 `json:"creditUsagePercent"`
		Start   string   `json:"billingPeriodStart"`
		End     string   `json:"billingPeriodEnd"`
		Limit   amount   `json:"monthlyLimit"`
		Used    amount   `json:"used"`
		Period  struct {
			Type  string `json:"type"`
			Start string `json:"start"`
			End   string `json:"end"`
		} `json:"currentPeriod"`
	}
	var reply struct {
		billing
		Config *billing `json:"config"`
	}
	if err := json.Unmarshal(data, &reply); err != nil {
		return Quota{}, err
	}
	b := reply.billing
	if reply.Config != nil {
		b = *reply.Config
	}
	q := Quota{Plan: firstNonEmpty(b.Plan, reply.billing.Plan)}
	var minutes int
	switch b.Period.Type {
	case "USAGE_PERIOD_TYPE_WEEKLY":
		minutes = quotaWeek
	case "USAGE_PERIOD_TYPE_MONTHLY":
		minutes = quotaMonth
	}
	if minutes != 0 && b.Percent != nil {
		// The legacy amount fields may describe a different billing period.
		q.addWindow("", minutes, b.Percent, quotaTime(firstNonEmpty(b.Period.End, b.End)))
		return q.reading()
	}
	number := func(a amount) (float64, error) {
		return strconv.ParseFloat(strings.Trim(string(a.Value), "\""), 64)
	}
	limit, limitErr := number(b.Limit)
	used, usedErr := number(b.Used)
	if limitErr == nil && usedErr == nil && limit > 0 {
		percent := used / limit * 100
		reset := b.End
		if minutes == quotaMonth {
			reset = firstNonEmpty(reset, b.Period.End)
		}
		q.addWindow("", quotaMonth, &percent, quotaTime(reset))
	}
	return q.reading()
}
