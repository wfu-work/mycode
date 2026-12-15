// Package chat contains chat presentation logic independent of the window.
package chat

import (
	"fmt"
	"strings"
)

func parseWorkDurationSeconds(raw string) (int, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	var totalMs int64
	found := false
	i := 0
	for i < len(s) {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= len(s) {
			break
		}
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
		var val int64
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			val = val*10 + int64(s[i]-'0')
			i++
		}
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		unitStart := i
		for i < len(s) && ((s[i] >= 'a' && s[i] <= 'z') || (s[i] >= 'A' && s[i] <= 'Z')) {
			i++
		}
		switch strings.ToLower(s[unitStart:i]) {
		case "h":
			totalMs += val * 3600 * 1000
		case "m":
			totalMs += val * 60 * 1000
		case "s":
			totalMs += val * 1000
		case "ms":
			totalMs += val
		default:
			return 0, false
		}
		found = true
	}
	if !found {
		return 0, false
	}
	return max(1, int(totalMs/1000)), true
}

// FormatCompletedWorkDuration formats a completed turn, preserving unrecognized labels.
func FormatCompletedWorkDuration(locale, raw string) string {
	sec, ok := parseWorkDurationSeconds(raw)
	if !ok {
		return strings.TrimSpace(raw)
	}
	h := sec / 3600
	m := (sec % 3600) / 60
	s := sec % 60
	switch locale {
	case "zh-Hans":
		var b strings.Builder
		if h > 0 {
			fmt.Fprintf(&b, "%d小时", h)
		}
		if m > 0 {
			fmt.Fprintf(&b, "%d分钟", m)
		}
		if s > 0 || b.Len() == 0 {
			fmt.Fprintf(&b, "%d秒", s)
		}
		return b.String()
	case "zh-Hant":
		var b strings.Builder
		if h > 0 {
			fmt.Fprintf(&b, "%d小時", h)
		}
		if m > 0 {
			fmt.Fprintf(&b, "%d分鐘", m)
		}
		if s > 0 || b.Len() == 0 {
			fmt.Fprintf(&b, "%d秒", s)
		}
		return b.String()
	case "ja":
		var b strings.Builder
		if h > 0 {
			fmt.Fprintf(&b, "%d時間", h)
		}
		if m > 0 {
			fmt.Fprintf(&b, "%d分", m)
		}
		if s > 0 || b.Len() == 0 {
			fmt.Fprintf(&b, "%d秒", s)
		}
		return b.String()
	case "ko":
		parts := make([]string, 0, 3)
		if h > 0 {
			parts = append(parts, fmt.Sprintf("%d시간", h))
		}
		if m > 0 {
			parts = append(parts, fmt.Sprintf("%d분", m))
		}
		if s > 0 || len(parts) == 0 {
			parts = append(parts, fmt.Sprintf("%d초", s))
		}
		return strings.Join(parts, " ")
	default:
		parts := make([]string, 0, 3)
		if h > 0 {
			parts = append(parts, fmt.Sprintf("%dh", h))
		}
		if m > 0 {
			parts = append(parts, fmt.Sprintf("%dm", m))
		}
		if s > 0 || len(parts) == 0 {
			parts = append(parts, fmt.Sprintf("%ds", s))
		}
		return strings.Join(parts, " ")
	}
}
