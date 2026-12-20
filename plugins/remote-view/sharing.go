package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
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

type choice struct {
	ID  string `json:"source_id"`
	App string `json:"app"`
}
type source struct {
	InputV2   bool     `json:"input_v2,omitempty"`
	Choices   []choice `json:"choices,omitempty"`
	ID        string   `json:"source_id"`
	App       string   `json:"app"`
	Control   string   `json:"control,omitempty"`
	Resumable bool     `json:"resumable,omitempty"`
	Details   bool     `json:"click_details,omitempty"`
	stream.Network
}

const grantTTL = 10 * time.Minute

type grant struct {
	desktop             bool
	started, rekeyAt    time.Time
	extended, clipboard bool
	windows             map[string]capture.Window
	choices             []choice
	toggle              string
	input               context.Context
	disable             context.CancelFunc
	lease               *lease
	lastArm             time.Time
	lastSent            string
	used                map[string]bool
	ctx                 context.Context
	network             stream.Pair
	monitor             *stream.Monitor
	disconnect          context.CancelFunc
	resumable           bool
	device              device
	window              capture.Window
	source, session     string
	lastClosed          string
	until, renewBy      time.Time
	cancel              context.CancelFunc
}

// Called with sharing.mu held, for the active input grant only.
func (g *grant) revokeInput() {
	g.disable()
	g.extended, g.clipboard = false, false
	g.input = nil
	g.lease = nil
}

type sharing struct {
	desktop      *desktopAccess
	unlocked     func() bool
	permitted    func() bool
	trusted      func() bool
	requestInput func()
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

type grantPolicy struct {
	duration  time.Duration
	resumable bool
}

var singleUse = grantPolicy{duration: grantTTL}

func (s *sharing) allow(w capture.Window, d device, network stream.Pair, policy grantPolicy, others ...capture.Window) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopLocked()
	g := &grant{toggle: rand.Text(), used: map[string]bool{}, window: w, device: d, source: rand.Text(), until: time.Now().Add(policy.duration), resumable: policy.resumable}
	if policy.resumable && len(others) > 0 {
		g.windows = map[string]capture.Window{g.source: w}
		g.choices = []choice{{g.source, "1 · " + w.App}}
		for _, other := range others[:min(len(others), 5)] {
			id := rand.Text()
			g.windows[id] = other
			g.choices = append(g.choices, choice{id, fmt.Sprintf("%d · %s", len(g.choices)+1, other.App)})
		}
	}
	ctx, cancel := context.WithDeadline(context.Background(), g.until)
	g.ctx = ctx
	g.network = network
	g.cancel = cancel
	s.current = g
	s.watch(g)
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
	if (!g.until.IsZero() && !now.Before(g.until)) || g.ctx.Err() != nil || !s.available() {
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
	if g.session != "" && !now.Before(g.renewBy) {
		s.detachLocked(g)
	}
}

// Peer callbacks may fire repeatedly and after a new peer has opened.
func (s *sharing) disconnected(g *grant, session string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current == g && g.session == session {
		s.detachLocked(g)
	}
}

// An explicit local trust decision can outlive a peer, never its input lease.
// Rotate the input context to invalidate every in-flight capture and press.
func (s *sharing) detachLocked(g *grant) {
	if !g.resumable || g.ctx.Err() != nil {
		s.stopLocked()
		return
	}
	if g.disconnect != nil {
		g.disconnect()
		g.disconnect = nil
	}
	g.lastClosed = g.session
	g.session = ""
	g.monitor = nil
	g.lease = nil
	if g.input != nil {
		g.disable()
		g.input, g.disable = context.WithCancel(g.ctx)
	}
}

func (s *sharing) stopLocked() {
	if g := s.current; g != nil {
		s.current = nil
		g.lease = nil
		g.cancel()
		if g.desktop {
			s.desktop.closedDevice, s.desktop.closedSession = g.device.ID, g.session
			if s.desktop.notify != nil {
				go s.reportDesktop()
			}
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

func (s *sharing) handle(r signal) reply {
	s.mu.Lock()
	s.expireLocked()
	g := s.current
	// An authenticated DELETE can arrive after WebRTC's close callback
	// and even after a new peer opens. Never detach the new peer for it.
	if d := s.desktop; r.Op == "close" && d != nil && r.Session != "" && r.Session == d.closedSession && r.Device == d.closedDevice {
		s.mu.Unlock()
		return reply{200, struct{}{}}
	}
	ok := g != nil && r.Device != "" && r.Device == g.device.ID
	if r.Op == "sources" {
		sources := []source{}
		if ok && !g.desktop {
			v := source{ID: g.source, Choices: g.choices, App: g.window.App, Network: g.network.Viewer, Resumable: g.resumable}
			if s.permitted != nil && s.permitted() {
				v.Control = stream.Channel
				v.Details = true
				v.InputV2 = true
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
	other, selected := g.windows[r.Source]
	if r.Op == "open" && (r.Source == g.source || selected) {
		if g.session != "" {
			s.mu.Unlock()
			return reply{409, map[string]string{"error": "busy"}}
		}
		if selected {
			g.source, g.window = r.Source, other
		}
		window := g.window
		session := rand.Text()
		ctx, disconnect := context.WithCancel(g.ctx)
		monitor := new(stream.Monitor)
		g.lastClosed = ""
		g.session, g.disconnect, g.monitor = session, disconnect, monitor
		g.renewBy = time.Now().Add(20 * time.Second)
		s.mu.Unlock()
		answer, err := s.answer(ctx, window, r.SDP, g.network.Sender, monitor, func(raw []byte) (any, []byte) { return s.control(g, session, raw) }, func() { s.disconnected(g, session) })
		if err != nil || ctx.Err() != nil {
			s.disconnected(g, session)
			status := 503
			if errors.Is(err, stream.ErrOffer) {
				status = 400
			}
			return reply{status, map[string]string{"error": "connection failed"}}
		}
		if g.desktop && s.desktop.notify != nil {
			go s.reportDesktop()
		}
		return reply{200, map[string]string{"session_id": session, "sdp": answer}}
	}
	defer s.mu.Unlock()
	// The peer can disconnect before the authenticated DELETE arrives.
	// Acknowledge only the last detached session while this grant is idle.
	if r.Op == "close" && g.session == "" && r.Session != "" && r.Session == g.lastClosed {
		return reply{200, struct{}{}}
	}
	if g.session != "" && r.Session == g.session {
		switch r.Op {
		case "renew":
			if g.desktop && s.desktop.notify != nil && time.Until(g.renewBy) < 13*time.Second {
				go s.reportDesktop()
			}
			g.renewBy = time.Now().Add(15 * time.Second)
			return reply{200, g.monitor.Status()}
		case "close":
			s.detachLocked(g)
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
	if g == nil || g.desktop {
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
	if trusted && g.input != nil && len(actions) > 0 {
		switch actions[0] {
		case "enable-click:extended:" + g.toggle:
			g.extended = true
			g.toggle = rand.Text()
		case "enable-click:clipboard:" + g.toggle:
			if g.extended {
				g.clipboard = true
				g.toggle = rand.Text()
			}
		}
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
	expiry := "until"
	if g.resumable {
		expiry = "trustedUntil"
	}
	extra := []sdui.UINode{}
	if g.extended {
		hint = "extendedHelp"
	}
	if g.clipboard {
		hint = "clipboardHelp"
	}
	if g.input != nil {
		switch {
		case !g.extended:
			extra = append(extra, sdui.ListItemL("extended", l["extended"], l["extendedHelp"], nil, sdui.ToneWarning, "enable-click:extended:"+g.toggle, nil))
		case !g.clipboard:
			title = "advancedOn"
			extra = append(extra, sdui.ListItemL("clipboard", l["clipboard"], l["clipboardHelp"], nil, sdui.ToneWarning, "enable-click:clipboard:"+g.toggle, nil))
		default:
			title = "clipboardOn"
		}
	}
	if len(g.choices) > 0 {
		for i, choice := range g.choices {
			w := g.windows[choice.ID]
			extra = append(extra, sdui.TextL(fmt.Sprintf("item%d", i), choice.App+" · "+w.Title, 13, "regular", false, sdui.ToneNeutral))
		}
	}
	root := sdui.CardL("shared", l[title], l[expiry], g.until.Format("15:04:05"), sdui.ToneAccent,
		sdui.TextL("target", g.window.App+" · "+g.window.Title, 14, "medium", false, sdui.ToneNeutral),
		sdui.TextL("phone", g.device.Name+" · "+g.device.ID, 13, "medium", false, sdui.ToneNeutral),
		sdui.TextL("transport", l[policy], 13, "regular", false, sdui.ToneNeutral),
		sdui.TextL("instructions", l[hint], 13, "regular", false, sdui.ToneWarning),
		sdui.Row("actions", 8, "start", "center", buttons...))
	root.Children = append(root.Children, extra...)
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
		rows = append(rows, sdui.ListItemL("device-"+key, v.Name, v.ID, i18n.Labels["duration"], sdui.ToneAccent, key, nil))
	}
	root := sdui.CardL("devices", i18n.Labels["pick"], w.App+" · "+w.Title, nil, "", append(rows, sdui.ButtonL("cancel", i18n.Labels["cancel"], "secondary", "refresh"))...)
	return &sdui.UIResponse{Root: &root}
}

func (s *sharing) signal(ctx context.Context, params json.RawMessage) (any, error) {
	var req signal
	if json.Unmarshal(params, &req) != nil || req.Device == "" {
		return nil, errView
	}
	if req.Op == "revoke" && s.desktop != nil {
		s.removeDevice(ctx, req.Device)
		return reply{200, struct{}{}}, nil
	}
	if v, ok := s.desktopRequest(ctx, req); ok {
		return v, nil
	}
	return s.handle(req), nil
}

// Issue opaque actions only from the local settings panel. Neither the
// duration nor the trust decision is accepted from signaling or config.
func (d *diagnostics) chooseDuration(phone device) *sdui.UIResponse {
	d.phone = phone
	d.policies = make(map[string]grantPolicy)
	l := i18n.Labels
	rows := []sdui.UINode{
		sdui.TextL("phone", phone.Name+" · "+phone.ID, 13, "medium", false, sdui.ToneNeutral),
	}
	for i, w := range d.selectedGroup {
		rows = append(rows, sdui.TextL(fmt.Sprintf("choice%d", i), fmt.Sprintf("%d · %s · %s", i+1, w.App, w.Title), 13, "regular", false, sdui.ToneNeutral))
		if w.Display != 0 {
			rows = append(rows, sdui.TextL(fmt.Sprintf("warn%d", i), l["displayWarn"], 13, "medium", false, sdui.ToneWarning))
		}
	}
	for _, opt := range []struct {
		label  string
		policy grantPolicy
	}{
		{"allow", singleUse},
		{"trust10", grantPolicy{10 * time.Minute, true}},
		{"trust30", grantPolicy{30 * time.Minute, true}},
		{"trust60", grantPolicy{time.Hour, true}},
	} {
		if len(d.selectedGroup) > 1 && !opt.policy.resumable {
			continue
		}
		key := rand.Text()
		d.policies[key] = opt.policy
		hint := "once"
		if opt.policy.resumable {
			hint = "trust"
		}
		rows = append(rows, sdui.ListItemL(opt.label, l[opt.label], l[hint], nil, sdui.ToneAccent, key, nil))
	}
	rows = append(rows, sdui.ButtonL("cancel", l["cancel"], "secondary", "refresh"))
	root := sdui.CardL("duration", l["duration"], d.selected.App+" · "+d.selected.Title, nil, "", rows...)
	return &sdui.UIResponse{Root: &root}
}
