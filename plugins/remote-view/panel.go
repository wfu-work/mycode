package main

import (
	"context"
	"crypto/rand"
	"errors"
	"maps"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"mycode-plugin-remote-view/internal/capture"
	"mycode-plugin-remote-view/internal/i18n"
	"mycode-plugin-remote-view/internal/stream"
)

var errView = errors.New("invalid remote desktop action or view")

type settingsPanel struct {
	mu             sync.Mutex
	commands       map[string]accessAction
	clipboardRev   int
	share          *sharing
	status         func() (bool, error)
	request        func()
	list, displays func(context.Context) ([]capture.Window, error)
}

// Only actions emitted by the current local view may change settings.
// Never interpret a caller-supplied app identifier or session as a command.
type accessAction struct {
	op, appKey, appName, session string
	policy                       *accessPolicy
}

func (d *settingsPanel) action(p *accessPolicy, a accessAction) string {
	key := a.op + ":" + rand.Text()
	a.policy = p
	d.commands[key] = a
	return key
}

func (d *settingsPanel) handle(ctx context.Context, granted bool, action string) (*sdui.UIResponse, error) {
	s := d.share
	// The title bar can always stop a peer, including during a TURN probe.
	if !granted || action == "stop" {
		s.disconnectLocal()
	}
	if !d.mu.TryLock() {
		return panelView("busy"), nil
	}
	defer d.mu.Unlock()
	a, local := d.commands[action]
	d.commands = map[string]accessAction{}
	if !granted {
		return panelView("denied"), nil
	}
	ok, err := d.status()
	if err != nil {
		return panelView("unsupported"), nil
	}
	if !ok && action == "grant" {
		d.request()
		ok, err = d.status()
	}
	if err != nil || !ok {
		s.disconnectLocal()
		return panelView("permission"), nil
	}

	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	p, err := s.policy(ctx)
	if err != nil {
		return panelView("storeError"), nil
	}
	if local && a.policy != p {
		return panelView("stale"), nil
	}
	var notice string
	switch {
	case action == "" || action == "refresh" || action == "grant" || action == "stop":
	case action == "network-check":
		notice = d.probeRelay(ctx)
	case !local:
		return panelView("stale"), nil
	case a.op == "request-input":
		if s.permitted() && !s.trusted() {
			s.requestInput()
		}
	case a.op == "clipboard":
		if !s.toggleClipboard(a.session) {
			return panelView("stale"), nil
		}
	case a.op == "exclude":
		return d.exclusions(ctx, p), nil
	case a.op == "toggle" || a.op == "block" || a.op == "unblock":
		next := &accessPolicy{Paused: p.Paused, Excluded: maps.Clone(p.Excluded)}
		switch a.op {
		case "toggle":
			next.Paused = !p.Paused
		case "block":
			next.Excluded[a.appKey] = a.appName
		case "unblock":
			delete(next.Excluded, a.appKey)
		}
		if s.savePolicy(ctx, p, next) != nil {
			return panelView("storeError"), nil
		}
		p = next
		if a.op != "toggle" {
			return d.exclusions(ctx, p), nil
		}
	default:
		return panelView("stale"), nil
	}
	return d.home(ctx, p, notice), nil
}

func (d *settingsPanel) probeRelay(ctx context.Context) string {
	if d.share.network == nil {
		return "networkError"
	}
	profile, err := d.share.network(ctx, time.Minute)
	if err != nil || profile.Sender.TURN == nil {
		return "networkError"
	}
	if stream.ProbeRelay(ctx, profile.Sender) != nil {
		return "probeFailed"
	}
	return "probeOK"
}

func (s *sharing) toggleClipboard(session string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expireLocked()
	g := s.current
	if g == nil || g.session != session || !s.valid(g, g.input) {
		return false
	}
	// Cancel any pending dispatch before changing this peer's clipboard access.
	g.disable()
	g.input, g.disable = context.WithCancel(g.ctx)
	g.lease = nil
	g.clipboard = !g.clipboard
	return true
}

func (d *settingsPanel) home(ctx context.Context, p *accessPolicy, notice string) *sdui.UIResponse {
	l := i18n.Labels
	s := d.share
	title, hint, badge := "ready", "hint", "interactive"
	tone := sdui.ToneSuccess
	var rows, buttons []sdui.UINode
	toggle := "pause"
	variant := "secondary"
	if p.Paused {
		title, hint, badge, tone = "paused", "pausedHelp", "off", sdui.ToneNeutral
		toggle, variant = "resume", "primary"
	} else {
		phones, err := s.devices(ctx)
		paired := slices.ContainsFunc(phones, func(v device) bool { return v.Mobile && v.ID != "" })
		input := s.canInput()
		s.mu.Lock()
		s.expireLocked()
		g := s.current
		if g != nil {
			title, hint = "live", "liveHelp"
			input = input && g.input != nil
			rows = append(rows, sdui.KeyValueL("peer", g.device.Name, g.window.App, false, sdui.ToneNeutral, false))
			if route := g.monitor.Status().Route; route != "" {
				rows = append(rows, sdui.KeyValueL("route", l["route"], l[route], false, sdui.ToneNeutral, false))
			}
			buttons = append(buttons, sdui.ButtonL("stop", l["stop"], "primary", "stop"))
			if input {
				clip := sdui.SwitchL("clipboard", "share_clipboard", l["clipboard"], g.clipboard, d.action(p, accessAction{op: "clipboard", session: g.session}))
				// The renderer retains switch values between responses. Restore
				// this session's authoritative value even on a rapid reconnect.
				d.clipboardRev++
				clip.Props["value_rev"] = d.clipboardRev
				clip.Props["subtitle"] = l["clipboardHelp"]
				rows = append(rows, clip)
			}
		} else if err != nil || !paired {
			title, hint, badge, tone = "waiting", "noPhone", "off", sdui.ToneNeutral
			if len(phones) > 0 && !paired {
				hint = "upgrade"
			}
		}
		s.mu.Unlock()
		if !input && (g != nil || paired) {
			badge, tone = "view", sdui.ToneNeutral
			if !s.permitted() {
				rows = append(rows, sdui.TextL("permission", l["inputGrant"], 13, "regular", false, sdui.ToneWarning))
			} else if !s.trusted() {
				rows = append(rows, sdui.ListItemL("accessibility", l["requestInput"], l["accessibility"], nil, sdui.ToneAccent, d.action(p, accessAction{op: "request-input"}), nil))
			} else {
				rows = append(rows, sdui.TextL("reconnect", l["reconnect"], 13, "regular", false, sdui.ToneWarning))
			}
		}
	}
	buttons = append(buttons,
		sdui.ButtonL("toggle", l[toggle], variant, d.action(p, accessAction{op: "toggle"})),
		sdui.ButtonL("exclude", l["exclude"], "secondary", d.action(p, accessAction{op: "exclude"})),
		sdui.ButtonL("probe", l["probe"], "secondary", "network-check"),
	)
	rows = append(rows, sdui.Row("actions", 8, "start", "center", buttons...))
	if notice != "" {
		t := sdui.ToneWarning
		if notice == "probeOK" {
			t = sdui.ToneSuccess
		}
		rows = append(rows, sdui.TextL("notice", l[notice], 13, "regular", false, t))
	}
	if len(p.Excluded) > 0 {
		rows = append(rows, sdui.TextL("exclusion-notice", l["blockHelp"], 12, "regular", true, sdui.ToneNeutral))
	}
	root := sdui.CardL("desktop", l[title], l[hint], l[badge], tone, rows...)
	return &sdui.UIResponse{Root: &root}
}

func (d *settingsPanel) exclusions(ctx context.Context, p *accessPolicy) *sdui.UIResponse {
	l := i18n.Labels
	rows := []sdui.UINode{sdui.ButtonL("back", l["back"], "secondary", "refresh")}
	apps := maps.Clone(p.Excluded)
	windows, err := d.list(ctx)
	if err != nil {
		rows = append(rows, sdui.TextL("failed", l["failed"], 13, "regular", false, sdui.ToneWarning))
	}
	for _, w := range windows {
		if key := appKey(w); key != "" {
			apps[key] = w.App
		}
	}
	for i, key := range slices.Sorted(maps.Keys(apps)) {
		op, tone := "block", sdui.ToneNeutral
		if _, blocked := p.Excluded[key]; blocked {
			op, tone = "unblock", sdui.ToneAccent
		}
		token := d.action(p, accessAction{op: op, appKey: key, appName: apps[key]})
		rows = append(rows, sdui.ListItemL("app-"+strconv.Itoa(i), apps[key], key, l[op], tone, token, nil))
	}
	root := sdui.CardL("exclusions", l["exclude"], l["blockHelp"], strconv.Itoa(len(p.Excluded)), sdui.ToneNeutral, rows...)
	return &sdui.UIResponse{Root: &root}
}

func panelView(state string) *sdui.UIResponse {
	l := i18n.Labels
	var actions []sdui.UINode
	if state == "permission" {
		actions = append(actions, sdui.ButtonL("grant", l["grant"], "primary", "grant"))
	}
	actions = append(actions, sdui.ButtonL("refresh", l["refresh"], "secondary", "refresh"))
	root := sdui.CardL("status", l["title"], l[state], nil, "", sdui.Row("actions", 8, "start", "center", actions...))
	return &sdui.UIResponse{Root: &root}
}
