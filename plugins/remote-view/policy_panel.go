package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"mycode-plugin-remote-view/internal/i18n"
)

// Local, short-lived actions. A phone cannot supply a device ID or a level
// to the settings event handler and turn a pairing into a permanent grant.
type accessAction struct {
	op              string
	phone           device
	appKey, appName string
	policy          *accessPolicy
}

func (d *diagnostics) accessPanel(ctx context.Context, act accessAction) *sdui.UIResponse {
	l := i18n.Labels
	s := d.share
	p, err := s.policy(ctx)
	if err != nil {
		return panelView("storeError", nil)
	}
	phones, err := s.devices(ctx)
	if err != nil {
		phones = nil
	}
	if act.op != "" && (act.policy != p || time.Now().After(d.actionExpiry)) {
		return panelView("stale", nil)
	}
	phone := act.phone
	if phone.ID != "" && !slices.Contains(phones, phone) && act.op != "remove" {
		return panelView("noPhone", nil)
	}
	if act.op == "request" {
		s.requestInput()
		act.op = "manage"
	}
	switch act.op {
	case "", "manage", "exclude":
	default:
		next := &accessPolicy{Paused: p.Paused, Phones: maps.Clone(p.Phones), Excluded: maps.Clone(p.Excluded)}
		if next.Phones == nil {
			next.Phones = map[string]deviceAccess{}
		}
		if next.Excluded == nil {
			next.Excluded = map[string]string{}
		}
		a, ok := p.Phones[phone.ID]
		switch act.op {
		case "toggle":
			next.Paused = !p.Paused
		case "remove":
			delete(next.Phones, phone.ID)
		case "view", "control":
			if act.op == "control" && (!s.permitted() || !s.trusted()) {
				return panelView("accessibility", nil)
			}
			a.Name = phone.Name
			a.Control = act.op == "control"
			next.Phones[phone.ID] = a
		case "display":
			if !ok || len(p.Excluded) > 0 {
				return panelView("stale", nil)
			}
			a.Display = !a.Display
			next.Phones[phone.ID] = a
		case "block":
			next.Excluded[act.appKey] = act.appName
			for id, v := range next.Phones {
				v.Display = false
				next.Phones[id] = v
			}
		case "unblock":
			delete(next.Excluded, act.appKey)
		default:
			return panelView("stale", nil)
		}
		if s.savePolicy(ctx, p, next) != nil {
			return panelView("storeError", nil)
		}
		p = next
		switch act.op {
		case "block", "unblock":
			act.op = "exclude"
		case "view", "control", "display":
			act.op = "manage"
		}
	}
	d.actionExpiry = time.Now().Add(3 * time.Minute)
	d.commands = make(map[string]accessAction)
	var rows []sdui.UINode
	item := func(title, sub, meta any, a accessAction) {
		key := rand.Text()
		a.policy = p
		d.commands[key] = a
		rows = append(rows, sdui.ListItemL("access-"+key, title, sub, meta, sdui.ToneAccent, key, nil))
	}
	back := func(title, sub any) *sdui.UIResponse {
		rows = append(rows, sdui.ButtonL("back", l["back"], "secondary", "refresh"))
		root := sdui.CardL("access", title, sub, nil, "", rows...)
		return &sdui.UIResponse{Root: &root}
	}
	if act.op == "manage" {
		a, ok := p.Phones[phone.ID]
		mode := func(active bool) any {
			if active {
				return "✓"
			}
			return nil
		}
		item(l["syncOnly"], nil, mode(!ok), accessAction{op: "remove", phone: phone})
		item(l["viewAll"], l["persistent"], mode(ok && !a.Control), accessAction{op: "view", phone: phone})
		if !s.permitted() {
			rows = append(rows, sdui.TextL("input-permission", l["inputGrant"], 13, "regular", false, sdui.ToneWarning))
		} else if !s.trusted() {
			item(l["requestInput"], l["accessibility"], nil, accessAction{op: "request", phone: phone})
		} else {
			item(l["controlAll"], l["extendedHelp"], mode(ok && a.Control), accessAction{op: "control", phone: phone})
		}
		if ok && len(p.Excluded) == 0 {
			state := "off"
			if a.Display {
				state = "on"
			}
			item(l["display"], l["displayWarn"], l[state], accessAction{op: "display", phone: phone})
		} else if len(p.Excluded) > 0 {
			rows = append(rows, sdui.TextL("no-display", l["blockHelp"], 13, "regular", false, sdui.ToneWarning))
		}
		return back(phone.Name, phone.ID)
	}
	if act.op == "exclude" {
		apps := maps.Clone(p.Excluded)
		windows, e := d.list(ctx)
		if e != nil {
			rows = append(rows, sdui.TextL("failed", l["failed"], 13, "regular", false, sdui.ToneWarning))
		}
		for _, w := range windows {
			if key := appKey(w); key != "" {
				apps[key] = w.App
			}
		}
		for _, key := range slices.Sorted(maps.Keys(apps)) {
			op, label := "block", "block"
			if _, blocked := p.Excluded[key]; blocked {
				op, label = "unblock", "unblock"
			}
			item(apps[key], key, l[label], accessAction{op: op, appKey: key, appName: apps[key]})
		}
		return back(l["exclude"], l["blockHelp"])
	}
	mode := "on"
	if p.Paused {
		mode = "off"
	}
	item(l["master"], l["persistent"], l[mode], accessAction{op: "toggle"})
	if len(phones) == 0 {
		rows = append(rows, sdui.TextL("no-paired", l["noPhone"], 13, "regular", false, sdui.ToneNeutral))
	}
	for _, v := range phones {
		if v.ID == "" {
			continue
		}
		level := "syncOnly"
		if a, ok := p.Phones[v.ID]; ok {
			level = "viewAll"
			if a.Control {
				level = "controlAll"
			}
		}
		item(v.Name, v.ID, l[level], accessAction{op: "manage", phone: v})
	}
	// Users can remove stale grants even while Mobile Sync is disabled.
	for id, a := range p.Phones {
		if !slices.ContainsFunc(phones, func(v device) bool { return v.ID == id }) {
			item(a.Name, id, l["revoke"], accessAction{op: "remove", phone: device{id, a.Name}})
		}
	}
	item(l["exclude"], l["blockHelp"], fmt.Sprint(len(p.Excluded)), accessAction{op: "exclude"})
	var cards []sdui.UINode
	s.mu.Lock()
	s.expireLocked()
	if g := s.current; g != nil && g.desktop {
		mode := "viewAll"
		if g.input != nil {
			mode = "controlAll"
		}
		cards = append(cards, sdui.CardL("live", g.device.Name+" · "+g.window.App, l[mode], time.Since(g.started).Round(time.Second).String(), sdui.ToneSuccess,
			sdui.ButtonL("disconnect", l["stop"], "primary", "stop")))
	}
	s.mu.Unlock()
	cards = append(cards, sdui.CardL("devices", l["title"], l["hint"], nil, "", rows...),
		sdui.CardL("advanced", l["advanced"], nil, nil, "",
			sdui.ListItemL("share", l["share"], l["once"], nil, sdui.ToneAccent, "share", nil),
			sdui.ListItemL("group", l["group"], l["groupHelp"], nil, sdui.ToneAccent, "group", nil),
			sdui.ListItemL("probe", l["probe"], l["probeHelp"], nil, sdui.ToneAccent, "network-check", nil),
			sdui.Row("tools", 8, "start", "center", sdui.ButtonL("scan", l["scan"], "secondary", "scan"), sdui.ButtonL("refresh", l["refresh"], "secondary", "refresh"))))
	root := sdui.Column("desktop", 12, cards...)
	return &sdui.UIResponse{Root: &root}
}
