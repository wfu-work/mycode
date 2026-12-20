package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"time"
	"unicode/utf8"

	"mycode-plugin-remote-view/internal/capture"
)

// The channel belongs to a single authenticated peer. Neither the window nor
// the device, layout, or session can be specified by an input message.
type command struct {
	InputV2 bool            `json:"input_v2,omitempty"`
	Action  *capture.Action `json:"action,omitempty"`
	Details bool            `json:"details,omitempty"`
	Op      string          `json:"op"`
	ID      string          `json:"id"`
	Lease   string          `json:"lease"`
	U       *float64        `json:"u"`
	V       *float64        `json:"v"`
}
type result struct {
	Extended  bool   `json:"extended,omitempty"`
	Clipboard bool   `json:"clipboard,omitempty"`
	Text      string `json:"text,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Op        string `json:"op"`
	ID        string `json:"id,omitempty"`
	Allowed   bool   `json:"allowed,omitempty"`
	Lease     string `json:"lease,omitempty"`
	Bytes     int    `json:"bytes,omitempty"`
	Width     int    `json:"width,omitempty"`
	Height    int    `json:"height,omitempty"`
}
type lease struct {
	token string
	frame *capture.Frame
	until time.Time
	live  bool
}

// Called under sharing.mu after expiring the session. Only missing macOS
// Accessibility access can be restored in place. A pairing failure or lost
// plugin permission requires a new session, never a fresh lease on this one.
func (s *sharing) refreshInput(g *grant) bool {
	if s.current != g || g.session == "" {
		return false
	}
	if s.permitted == nil || !s.permitted() {
		g.awaitingAX = false
		if g.input != nil {
			g.revokeInput()
		}
		return false
	}
	if s.trusted == nil || !s.trusted() {
		if g.input != nil {
			g.revokeInput()
			g.awaitingAX = true
		}
		return false
	}
	if g.awaitingAX {
		g.awaitingAX = false
		g.input, g.disable = context.WithCancel(g.ctx)
	}
	return g.input != nil && g.input.Err() == nil
}

func (s *sharing) valid(g *grant, scope context.Context) bool {
	s.expireLocked()
	return scope != nil && scope == g.input && scope.Err() == nil && s.refreshInput(g)
}

// v1 Android decodes channel messages strictly. Only add fields on opt-in.
func (c command) rejection(reason string) result {
	r := result{Op: "denied", ID: c.ID}
	if c.Details {
		r.Reason = reason
	}
	return r
}

func refusal(err error) string {
	switch {
	case errors.Is(err, capture.ErrCovered):
		return "covered"
	case errors.Is(err, capture.ErrAppAccess):
		return "appAccess"
	case errors.Is(err, capture.ErrFocus):
		return "focus"
	case errors.Is(err, capture.ErrChanged):
		return "changed"
	case errors.Is(err, capture.ErrControl):
		return "control"
	case errors.Is(err, capture.ErrPermission):
		return "permission"
	case errors.Is(err, context.DeadlineExceeded):
		return "expired"
	default:
		return "target"
	}
}

func (s *sharing) control(g *grant, session string, raw []byte) (any, []byte) {
	var c command
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if len(raw) > 4096 || !utf8.Valid(raw) || d.Decode(&c) != nil || d.Decode(new(any)) != io.EOF || len(c.ID) > 64 || len(raw) > 1024 && c.Action == nil {
		return result{Op: "denied"}, nil
	}
	s.mu.Lock()
	if c.Op == "status" {
		s.expireLocked()
		allowed := session != "" && g.session == session && s.refreshInput(g)
		status := result{Op: "status", Allowed: allowed, Extended: c.InputV2 && allowed, Clipboard: c.InputV2 && allowed && g.clipboard}
		s.mu.Unlock()
		return status, nil
	}
	scope := g.input
	allowed := session != "" && g.session == session && s.valid(g, scope)
	window := g.window
	denied := c.rejection("permission")
	if !allowed {
		s.mu.Unlock()
		return denied, nil
	}
	l := g.lease
	live := c.U != nil || c.V != nil
	switch c.Op {
	case "receipt":
		// Never re-dispatch. Only the last successful dispatch is retained
		// in this grant, without an image, coordinates or other client data.
		sent := c.ID != "" && c.ID == g.lastSent
		s.mu.Unlock()
		if sent {
			return result{Op: "ack", ID: c.ID}, nil
		}
		return result{Op: "unknown", ID: c.ID}, nil
	case "arm":
		// An input_v2 client supplying a live video point needs only the
		// window dimensions. Older viewers expect a JPEG and a longer lease.
		interval := time.Second
		if live {
			if !c.InputV2 || c.U == nil || c.V == nil || !capture.InRange(*c.U, *c.V) {
				s.mu.Unlock()
				return c.rejection("target"), nil
			}
			interval = 120 * time.Millisecond
		}
		if c.ID == "" || time.Since(g.lastArm) < interval || l != nil && time.Now().Before(l.until) {
			s.mu.Unlock()
			return c.rejection("busy"), nil
		}
		g.lastArm = time.Now()
		g.lease = nil
	case "cancel", "click":
		denied = c.rejection("expired")
		if l == nil || l.token != c.Lease {
			s.mu.Unlock()
			return denied, nil
		}
		g.lease = nil // Consume before any potentially blocking work, including errors.
		if c.Op == "cancel" || c.ID == "" || c.ID == g.lastSent || g.used[c.ID] || c.U == nil || c.V == nil || !capture.InRange(*c.U, *c.V) || !time.Now().Before(l.until) {
			s.mu.Unlock()
			return denied, nil
		}
		if c.Action != nil && (s.perform == nil || !c.InputV2 || !c.Action.Valid() || c.Action.Clipboard() && !g.clipboard) {
			s.mu.Unlock()
			return c.rejection("permission"), nil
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
		return c.rejection("permission"), nil
	}
	if c.Op == "arm" {
		frame, err := s.snapshot(ctx, window)
		if err != nil {
			return c.rejection(refusal(err)), nil
		}
		reply := result{Op: "frame", ID: c.ID, Lease: rand.Text()}
		var pic []byte
		ttl := 10 * time.Second
		if live {
			size := frame.Pixels.Bounds().Size()
			reply.Width, reply.Height = size.X, size.Y
			ttl = 2 * time.Second
		} else {
			pic, err = frame.JPEG()
			if err != nil {
				return c.rejection("target"), nil
			}
			reply.Bytes = len(pic)
		}
		if !authorized() {
			return denied, nil
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.valid(g, scope) || ctx.Err() != nil {
			return denied, nil
		}
		g.lease = &lease{token: reply.Lease, frame: frame, until: time.Now().Add(ttl), live: live}
		return reply, pic
	}
	// Resolve the hit outside the lock. Serialize only the final bounded
	// dispatch with local stop/revoke, checking the original grant again.
	attempted := false
	commit := func(send func() error) error {
		// Bound the time between the final hit test and dispatch.
		checked := time.Now()
		if !authorized() {
			return capture.ErrPermission
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.valid(g, scope) || ctx.Err() != nil || time.Since(checked) > 250*time.Millisecond || !time.Now().Before(l.until) {
			return context.DeadlineExceeded
		}
		attempted = true
		err := send()
		if err == nil {
			g.lastSent = c.ID
		}
		return err
	}
	var err error
	var text string
	if c.Action != nil {
		text, err = s.perform(ctx, l.frame, *c.U, *c.V, *c.Action, commit)
	} else {
		err = s.press(ctx, l.frame, *c.U, *c.V, commit)
	}
	if err != nil {
		if attempted && errors.Is(err, capture.ErrSuspended) {
			return result{Op: "unknown", ID: c.ID}, nil
		}
		return c.rejection(refusal(err)), nil
	}
	// A fresh snapshot is a receipt, never a new input lease. A window
	// that closed on press still gets a dispatch acknowledgement.
	ack := result{Op: "ack", ID: c.ID, Text: text}
	if l.live || text != "" {
		return ack, nil
	}
	if f, e := s.snapshot(ctx, window); e == nil && ctx.Err() == nil {
		if pic, e := f.JPEG(); e == nil && ctx.Err() == nil {
			ack.Bytes = len(pic)
			return ack, pic
		}
	}
	return ack, nil
}
