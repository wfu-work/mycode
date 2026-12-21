package core

import (
	"context"
	"runtime/metrics"
	"time"
)

// ProcessSample is a pair of monotonic counters plus live Go heap bytes.
// CPU is expressed as time so each observer can choose its own interval.
type ProcessSample struct {
	Elapsed int64  `json:"elapsed_ns"`
	CPU     int64  `json:"cpu_ns"`
	Heap    uint64 `json:"heap_bytes"`
	Running int    `json:"running"`
	Queued  int    `json:"queued"`
	Waiting int    `json:"waiting"`
}

var started = time.Now()

func SampleProcess() ProcessSample {
	samples := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	metrics.Read(samples)
	return ProcessSample{Elapsed: time.Since(started).Nanoseconds(), CPU: processCPU(), Heap: samples[0].Value.Uint64()}
}

func (p *ProcessSample) Count(running, waiting bool, queued int) {
	if running {
		p.Running++
	}
	if waiting {
		p.Waiting++
	}
	p.Queued += queued
}

// SessionActivity avoids agent discovery, plugin calls, and diff projection
// on each sample. The returned IDs are limited to remotely visible sessions.
func (e *Engine) SessionActivity(ctx context.Context) ([]string, ProcessSample, error) {
	p := SampleProcess()
	e.mu.RLock()
	defer e.mu.RUnlock()
	ids := make([]string, 0, len(e.threads))
	for _, t := range e.threads {
		if t == nil {
			continue
		}
		ids = append(ids, t.ID)
		p.Count(t.Status == "running", t.Status == "waiting", max(len(t.queue), len(t.QueuedMessages)))
	}
	return ids, p, ctx.Err()
}
