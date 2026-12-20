package main

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"mycode-plugin-remote-view/internal/capture"
	"mycode-plugin-remote-view/internal/stream"
)

type device struct {
	Mobile bool   `json:"mobile"`
	ID     string `json:"id"`
	Name   string `json:"name"`
}
type signal struct {
	Op      string `json:"op"`
	Device  string `json:"device"`
	Session string `json:"session_id"`
	Source  string `json:"source_id"`
	SDP     string `json:"sdp"`
}
type reply struct {
	Status int `json:"status"`
	Body   any `json:"body"`
}

type source struct {
	InputV2   bool   `json:"input_v2,omitempty"`
	ID        string `json:"source_id"`
	App       string `json:"app"`
	Control   string `json:"control,omitempty"`
	Resumable bool   `json:"resumable,omitempty"`
	Details   bool   `json:"click_details,omitempty"`
	stream.Network
}

// A peer exists only while a phone is viewing one selected source.
type grant struct {
	rekeyAt         time.Time
	clipboard       bool
	awaitingAX      bool
	input           context.Context
	disable         context.CancelFunc
	lease           *lease
	lastArm         time.Time
	lastSent        string
	used            map[string]bool
	ctx             context.Context
	network         stream.Pair
	monitor         *stream.Monitor
	device          device
	window          capture.Window
	source, session string
	renewBy         time.Time
	cancel          context.CancelFunc
}

// Called with sharing.mu held, for the active input grant only.
func (g *grant) revokeInput() {
	g.disable()
	g.clipboard = false
	g.input = nil
	g.lease = nil
}

type sharing struct {
	desktop      *desktopAccess
	unlocked     func() bool
	permitted    func() bool
	trusted      func() bool
	requestInput func(context.Context) error
	paired       func(context.Context, string) bool
	snapshot     func(context.Context, capture.Window) (*capture.Frame, error)
	perform      func(context.Context, *capture.Frame, float64, float64, capture.Action, func(func() error) error) (string, error)
	press        func(context.Context, *capture.Frame, float64, float64, func(func() error) error) error
	mu           sync.Mutex
	current      *grant
	network      func(context.Context, time.Duration) (stream.Pair, error)
	answer       func(context.Context, capture.Window, string, stream.Network, *stream.Monitor, stream.Control, func()) (string, error)
	devices      func(context.Context) ([]device, error)
}

func (s *sharing) canInput() bool {
	return s.permitted != nil && s.permitted() && s.trusted != nil && s.trusted()
}

func (s *sharing) watch(g *grant) {
	ctx := g.ctx
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				s.end(g)
				return
			case <-ticker.C:
				s.mu.Lock()
				s.expireLocked()
				s.mu.Unlock()
			}
		}
	}()
}
func (s *sharing) expireLocked() {
	g := s.current
	if g == nil {
		return
	}
	now := time.Now()
	if g.ctx.Err() != nil || !s.available() {
		s.stopLocked()
		return
	}
	if g.lease != nil && !now.Before(g.lease.until) {
		g.lease = nil
	}
	// Retire expiring TURN allocations between input operations. A direct
	// connection in automatic mode can keep running without a new offer.
	if !g.rekeyAt.IsZero() && !now.Before(g.rekeyAt) && g.lease == nil &&
		(g.monitor == nil || g.monitor.Status().Route != "direct") {
		s.stopLocked()
		return
	}
	if !now.Before(g.renewBy) {
		s.stopLocked()
	}
}

func (s *sharing) stopLocked() {
	if g := s.current; g != nil {
		s.current = nil
		g.lease = nil
		g.cancel()
		d := s.desktop
		d.closedDevice, d.closedSession = g.device.ID, g.session
		// A reconnect can check the last dispatch, never reuse an input lease.
		d.closedSource, d.lastSent = g.source, g.lastSent
		if d.notify != nil {
			go s.reportDesktop()
		}
	}
}

func (s *sharing) end(g *grant) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if g == nil || g == s.current {
		s.stopLocked()
	}
}

// Open only the peer reserved by this exact request. Late callbacks for
// a stopped connection cannot stop or acquire its replacement.
func (s *sharing) connect(g *grant, offer string) reply {
	answer, err := s.answer(g.ctx, g.window, offer, g.network.Sender, g.monitor, func(raw []byte) (any, []byte) {
		return s.control(g, g.session, raw)
	}, func() { s.end(g) })
	if err != nil || g.ctx.Err() != nil {
		s.end(g)
		status := 503
		if errors.Is(err, stream.ErrOffer) {
			status = 400
		}
		return desktopError(status, "connection failed")
	}
	if s.desktop.notify != nil {
		go s.reportDesktop()
	}
	return reply{200, map[string]string{"session_id": g.session, "sdp": answer}}
}

func (s *sharing) handle(r signal) reply {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expireLocked()
	d := s.desktop
	// WebRTC's close callback may arrive before the authenticated DELETE.
	if r.Op == "close" && r.Session != "" && r.Session == d.closedSession && r.Device == d.closedDevice {
		return reply{200, struct{}{}}
	}
	g := s.current
	if g == nil || r.Device != g.device.ID {
		return desktopError(410, "expired")
	}
	if r.Session == "" || r.Session != g.session {
		return desktopError(403, "denied")
	}
	switch r.Op {
	case "renew":
		if d.notify != nil && time.Until(g.renewBy) < 13*time.Second {
			go s.reportDesktop()
		}
		g.renewBy = time.Now().Add(15 * time.Second)
		return reply{200, g.monitor.Status()}
	case "close":
		s.stopLocked()
		return reply{200, struct{}{}}
	}
	return desktopError(403, "denied")
}

func (s *sharing) signal(ctx context.Context, params json.RawMessage) (any, error) {
	var r signal
	if json.Unmarshal(params, &r) != nil || r.Device == "" || s.desktop == nil {
		return nil, errView
	}
	switch r.Op {
	case "revoke":
		s.removeDevice(r.Device)
		return reply{200, struct{}{}}, nil
	case "sources", "thumbnail", "open":
		return s.desktopRequest(ctx, r), nil
	case "renew", "close":
		return s.handle(r), nil
	default:
		return nil, errView
	}
}
