package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"time"

	"mycode-plugin-remote-view/internal/capture"
)

// The channel belongs to a single authenticated peer. Neither the window nor
// the device, layout, or session can be specified by an input message.
type command struct {
	Op    string   `json:"op"`
	ID    string   `json:"id"`
	Lease string   `json:"lease"`
	U     *float64 `json:"u"`
	V     *float64 `json:"v"`
}
type result struct {
	Op      string `json:"op"`
	ID      string `json:"id,omitempty"`
	Allowed bool   `json:"allowed,omitempty"`
	Lease   string `json:"lease,omitempty"`
	Bytes   int    `json:"bytes,omitempty"`
}
type lease struct {
	token string
	frame *capture.Frame
	until time.Time
}

func (s *sharing) valid(g *grant, scope context.Context) bool {
	s.expireLocked()
	if s.current != g || g.session == "" || scope == nil || scope != g.input || scope.Err() != nil {
		return false
	}
	if !s.permitted() || !s.trusted() {
		g.revokeInput()
		return false
	}
	return true
}

func (s *sharing) control(g *grant, raw []byte) (any, []byte) {
	var c command
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if len(raw) > 1024 || d.Decode(&c) != nil || d.Decode(new(any)) != io.EOF || len(c.ID) > 64 {
		return result{Op: "denied"}, nil
	}
	s.mu.Lock()
	scope := g.input
	allowed := s.valid(g, scope)
	if c.Op == "status" {
		s.mu.Unlock()
		return result{Op: "status", Allowed: allowed}, nil
	}
	denied := result{Op: "denied", ID: c.ID}
	if !allowed {
		s.mu.Unlock()
		return denied, nil
	}
	l := g.lease
	switch c.Op {
	case "arm":
		if c.ID == "" || time.Since(g.lastArm) < time.Second || l != nil && time.Now().Before(l.until) {
			s.mu.Unlock()
			return denied, nil
		}
		g.lastArm = time.Now()
		g.lease = nil
	case "cancel", "click":
		if l == nil || l.token != c.Lease {
			s.mu.Unlock()
			return denied, nil
		}
		g.lease = nil // Consume before any potentially blocking work, including errors.
		if c.Op == "cancel" || c.ID == "" || g.used[c.ID] || c.U == nil || c.V == nil || !capture.InRange(*c.U, *c.V) || !time.Now().Before(l.until) {
			s.mu.Unlock()
			return denied, nil
		}
		g.used[c.ID] = true
	default:
		s.mu.Unlock()
		return denied, nil
	}
	s.mu.Unlock()

	ctx, cancel := context.WithTimeout(scope, 4*time.Second)
	defer cancel()
	// Pairing and host permissions may change during capture or the AX
	// lookup. Do not hold the grant lock while waiting on a sidecar.
	authorized := func() bool {
		if ctx.Err() != nil {
			return false
		}
		if s.paired(ctx, g.device.ID) {
			return ctx.Err() == nil
		}
		s.mu.Lock()
		if scope == g.input {
			g.revokeInput()
		}
		s.mu.Unlock()
		return false
	}
	if !authorized() {
		return denied, nil
	}
	if c.Op == "arm" {
		frame, err := s.snapshot(ctx, g.window)
		if err != nil {
			return denied, nil
		}
		pic, err := frame.JPEG()
		if err != nil || !authorized() {
			return denied, nil
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.valid(g, scope) || ctx.Err() != nil {
			return denied, nil
		}
		l = &lease{rand.Text(), frame, time.Now().Add(10 * time.Second)}
		g.lease = l
		return result{Op: "frame", ID: c.ID, Lease: l.token, Bytes: len(pic)}, pic
	}
	// Resolve the hit outside the lock. Serialize only the final bounded
	// dispatch with local stop/revoke, checking the original grant again.
	attempted := false
	err := s.press(ctx, l.frame, *c.U, *c.V, func(send func() error) error {
		// Bound the time between the final hit test and dispatch.
		checked := time.Now()
		if !authorized() {
			return capture.ErrTarget
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.valid(g, scope) || ctx.Err() != nil || time.Since(checked) > 250*time.Millisecond || !time.Now().Before(l.until) {
			return capture.ErrTarget
		}
		attempted = true
		return send()
	})
	if err != nil {
		if attempted && err != capture.ErrTarget {
			return result{Op: "unknown", ID: c.ID}, nil
		}
		return denied, nil
	}
	// A fresh snapshot is a receipt, never a new input lease. A window
	// that closed on press still gets a dispatch acknowledgement.
	ack := result{Op: "ack", ID: c.ID}
	if f, e := s.snapshot(ctx, g.window); e == nil && ctx.Err() == nil {
		if pic, e := f.JPEG(); e == nil && ctx.Err() == nil {
			ack.Bytes = len(pic)
			return ack, pic
		}
	}
	return ack, nil
}
