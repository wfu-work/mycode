package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"mycode-plugin-remote-view/internal/capture"
	"mycode-plugin-remote-view/internal/i18n"
	"mycode-plugin-remote-view/internal/stream"
)

type device struct {
	ID   string `json:"id"`
	Name string `json:"name"`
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
	ID      string `json:"source_id"`
	App     string `json:"app"`
	Control string `json:"control,omitempty"`
	stream.Network
}

const grantTTL = 10 * time.Minute

type grant struct {
	toggle          string
	input           context.Context
	disable         context.CancelFunc
	lease           *lease
	lastArm         time.Time
	used            map[string]bool
	ctx             context.Context
	network         stream.Pair
	monitor         stream.Monitor
	device          device
	window          capture.Window
	source, session string
	until, renewBy  time.Time
	cancel          context.CancelFunc
}

// Called with sharing.mu held, for the active input grant only.
func (g *grant) revokeInput() {
	g.disable()
	g.input = nil
	g.lease = nil
}

type sharing struct {
	permitted    func() bool
	trusted      func() bool
	requestInput func()
	paired       func(context.Context, string) bool
	snapshot     func(context.Context, capture.Window) (*capture.Frame, error)
	press        func(context.Context, *capture.Frame, float64, float64, func(func() error) error) error
	mu           sync.Mutex
	current      *grant
	network      func(context.Context) (stream.Pair, error)
	answer       func(context.Context, capture.Window, string, stream.Network, *stream.Monitor, stream.Control, func()) (string, error)
	devices      func(context.Context) ([]device, error)
}

func (s *sharing) allow(w capture.Window, d device, network stream.Pair) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopLocked()
	g := &grant{toggle: rand.Text(), used: map[string]bool{}, window: w, device: d, source: rand.Text(), until: time.Now().Add(grantTTL)}
	ctx, cancel := context.WithDeadline(context.Background(), g.until)
	g.ctx = ctx
	g.network = network
	g.cancel = cancel
	s.current = g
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
	if g := s.current; g != nil && g.lease != nil && !time.Now().Before(g.lease.until) {
		g.lease = nil
	}
	if g := s.current; g != nil && (time.Now().After(g.until) || g.session != "" && time.Now().After(g.renewBy)) {
		s.stopLocked()
	}
}
func (s *sharing) stopLocked() {
	if g := s.current; g != nil {
		s.current = nil
		g.lease = nil
		g.cancel()
	}
}
func (s *sharing) end(g *grant) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if g == nil || g == s.current {
		s.stopLocked()
	}
}

func (s *sharing) handle(r signal) reply {
	s.mu.Lock()
	s.expireLocked()
	g := s.current
	ok := g != nil && r.Device != "" && r.Device == g.device.ID
	if r.Op == "sources" {
		sources := []source{}
		if ok {
			v := source{ID: g.source, App: g.window.App, Network: g.network.Viewer}
			if s.permitted != nil && s.permitted() {
				v.Control = stream.Channel
			}
			sources = append(sources, v)
		}
		s.mu.Unlock()
		return reply{200, map[string]any{"sources": sources}}
	}
	if !ok {
		s.mu.Unlock()
		return reply{410, map[string]string{"error": "expired"}}
	}
	if r.Op == "revoke" {
		s.stopLocked()
		s.mu.Unlock()
		return reply{200, struct{}{}}
	}
	if r.Op == "open" && r.Source == g.source {
		if g.session != "" {
			s.mu.Unlock()
			return reply{409, map[string]string{"error": "busy"}}
		}
		g.session = rand.Text()
		g.renewBy = time.Now().Add(20 * time.Second)
		ctx := g.ctx
		s.mu.Unlock()
		answer, err := s.answer(ctx, g.window, r.SDP, g.network.Sender, &g.monitor, func(raw []byte) (any, []byte) { return s.control(g, raw) }, func() { s.end(g) })
		if err != nil || ctx.Err() != nil {
			s.end(g)
			status := 503
			if errors.Is(err, stream.ErrOffer) {
				status = 400
			}
			return reply{status, map[string]string{"error": "connection failed"}}
		}
		return reply{200, map[string]string{"session_id": g.session, "sdp": answer}}
	}
	defer s.mu.Unlock()
	if g.session != "" && r.Session == g.session {
		switch r.Op {
		case "renew":
			g.renewBy = time.Now().Add(15 * time.Second)
			return reply{200, g.monitor.Status()}
		case "close":
			s.stopLocked()
			return reply{200, struct{}{}}
		}
	}
	return reply{403, map[string]string{"error": "denied"}}
}

func (s *sharing) panel(actions ...string) *sdui.UIResponse {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expireLocked()
	g := s.current
	if g == nil {
		return nil
	}
	l := i18n.Labels
	title, hint := "allowed", "inputHelp"
	can := s.permitted != nil && s.permitted()
	trusted := can && s.trusted()
	if !can {
		hint = "inputGrant"
	} else if !trusted {
		hint = "accessibility"
		if len(actions) > 0 && actions[0] == "request-input:"+g.toggle && s.requestInput != nil {
			s.requestInput()
		}
	}
	if g.input != nil && (!trusted || len(actions) > 0 && actions[0] == "disable-click") {
		g.revokeInput()
	}
	if trusted && g.input == nil && len(actions) > 0 && actions[0] == "enable-click:"+g.toggle {
		g.toggle = rand.Text()
		g.input, g.disable = context.WithCancel(g.ctx)
	}
	buttons := []sdui.UINode{sdui.ButtonL("stop", l["stop"], "primary", "stop")}
	if g.input != nil {
		title, hint = "enabled", "foreground"
		buttons = append(buttons, sdui.ButtonL("disable", l["disable"], "secondary", "disable-click"))
	} else if trusted {
		buttons = append(buttons, sdui.ButtonL("enable", l["enable"], "secondary", "enable-click:"+g.toggle))
	} else {
		if can {
			buttons = append(buttons, sdui.ButtonL("request-input", l["requestInput"], "secondary", "request-input:"+g.toggle))
		}
		buttons = append(buttons, sdui.ButtonL("refresh", l["refresh"], "secondary", "refresh"))
	}
	policy := "direct"
	if g.network.Sender.RelayOnly {
		policy = "relay"
	} else if g.network.Sender.TURN != nil {
		policy = "auto"
	}
	root := sdui.CardL("shared", l[title], l["until"], g.until.Format("15:04:05"), sdui.ToneAccent,
		sdui.TextL("target", g.window.App+" · "+g.window.Title, 14, "medium", false, sdui.ToneNeutral),
		sdui.TextL("phone", g.device.Name+" · "+g.device.ID, 13, "medium", false, sdui.ToneNeutral),
		sdui.TextL("transport", l[policy], 13, "regular", false, sdui.ToneNeutral),
		sdui.TextL("instructions", l[hint], 13, "regular", false, sdui.ToneWarning),
		sdui.Row("actions", 8, "start", "center", buttons...))
	return &sdui.UIResponse{Root: &root}
}

func (d *diagnostics) pickDevice(ctx context.Context, w capture.Window) *sdui.UIResponse {
	devices, err := d.share.devices(ctx)
	if err != nil || len(devices) == 0 {
		return panelView("noPhone", nil)
	}
	d.selected = w
	d.phones = map[string]device{}
	var rows []sdui.UINode
	for _, v := range devices[:min(48, len(devices))] {
		if v.ID == "" {
			continue
		}
		key := rand.Text()
		d.phones[key] = v
		rows = append(rows, sdui.ListItemL("device-"+key, v.Name, v.ID, i18n.Labels["allow"], sdui.ToneAccent, key, nil))
	}
	root := sdui.CardL("devices", i18n.Labels["pick"], w.App+" · "+w.Title, nil, "", append(rows, sdui.ButtonL("cancel", i18n.Labels["cancel"], "secondary", "refresh"))...)
	return &sdui.UIResponse{Root: &root}
}

func (s *sharing) signal(ctx context.Context, params json.RawMessage) (any, error) {
	var req signal
	if json.Unmarshal(params, &req) != nil || req.Device == "" {
		return nil, errView
	}
	return s.handle(req), nil
}
