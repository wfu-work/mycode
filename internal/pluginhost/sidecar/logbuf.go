package sidecar

import (
	"fmt"
	"sync"
	"time"

	"mycode/internal/contract/plugin"
)

// MaxLogLines caps per-plugin retained ring-buffered log entries.
const MaxLogLines = 500

// LogBuffer is a bounded thread-safe ring buffer of structured plugin log entries.
type LogBuffer struct {
	mu      sync.RWMutex
	max     int
	entries []plugin.LogEntry
}

// NewLogBuffer creates a ring buffer retaining at most maxLines entries.
func NewLogBuffer(maxLines int) *LogBuffer {
	if maxLines <= 0 {
		maxLines = MaxLogLines
	}
	return &LogBuffer{
		max:     maxLines,
		entries: make([]plugin.LogEntry, 0, min(maxLines, 64)),
	}
}

// Append adds a structured log line, evicting the oldest entry when full.
func (b *LogBuffer) Append(level, message string) {
	if b == nil {
		return
	}
	if level == "" {
		level = "info"
	}
	entry := plugin.LogEntry{
		Timestamp: time.Now().UTC(),
		Level:     level,
		Message:   message,
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.entries) >= b.max {
		copy(b.entries, b.entries[1:])
		b.entries[len(b.entries)-1] = entry
		return
	}
	b.entries = append(b.entries, entry)
}

// Entries returns up to limit most recent log entries (<= 0 returns all).
func (b *LogBuffer) Entries(limit int) []plugin.LogEntry {
	if b == nil {
		return nil
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	n := len(b.entries)
	if n == 0 {
		return nil
	}
	start := 0
	if limit > 0 && limit < n {
		start = n - limit
	}
	out := make([]plugin.LogEntry, n-start)
	copy(out, b.entries[start:])
	return out
}

// Lines returns formatted log lines from the ring buffer.
func (b *LogBuffer) Lines(limit int) []string {
	entries := b.Entries(limit)
	if len(entries) == 0 {
		return nil
	}
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = fmt.Sprintf("%s [%s] %s", e.Timestamp.Format(time.RFC3339), e.Level, e.Message)
	}
	return out
}
