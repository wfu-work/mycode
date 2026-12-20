package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"mycode-plugin-remote-view/internal/capture"
	"mycode-plugin-remote-view/internal/i18n"
	"mycode-plugin-remote-view/internal/stream"
)

var errView = errors.New("invalid diagnostic action or view")

type diagnostics struct {
	commands      map[string]accessAction
	actionExpiry  time.Time
	selectedGroup []capture.Window
	group         []capture.Window
	groupKeys     map[string]int
	displays      func(context.Context) ([]capture.Window, error)
	mu            sync.Mutex
	share         *sharing
	phones        map[string]device
	phone         device
	policies      map[string]grantPolicy
	selected      capture.Window
	status        func() (bool, error)
	request       func()
	list          func(context.Context) ([]capture.Window, error)
	probe         func(context.Context, capture.Window) (capture.Stats, error)
	choices       map[string]capture.Window
	expiry        time.Time
}

func (d *diagnostics) handle(ctx context.Context, granted bool, action string) (*sdui.UIResponse, error) {
	if d.share != nil && (!granted || action == "stop") {
		d.share.disconnectLocal()
	}
	if !d.mu.TryLock() {
		return panelView("busy", nil), nil
	}
	defer d.mu.Unlock()
	cmd, local := d.commands[action]
	d.commands = nil
	policy, confirmed := d.policies[action]
	d.policies = nil
	if !granted {
		d.choices = nil
		d.phones = nil
		return panelView("denied", nil), nil
	}
	if action == "stop" {
		action = "refresh"
	}
	if d.share != nil {
		if v := d.share.panel(action); v != nil {
			return v, nil
		}
	}
	ok, err := d.status()
	if err != nil {
		d.choices = nil
		d.phones = nil
		return panelView("unsupported", nil), nil
	}
	if !ok && action == "grant" {
		d.request()
		ok, err = d.status()
	}
	if err != nil || !ok {
		d.choices = nil
		d.phones = nil
		return panelView("permission", nil), nil
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	if d.share != nil && d.share.desktop != nil && (local || action == "" || action == "refresh" || action == "grant") {
		d.groupKeys = nil
		d.phones = nil
		d.choices = nil
		d.selectedGroup = nil
		return d.accessPanel(ctx, cmd), nil
	}
	switch action {
	case "network-check":
		if d.share == nil || d.share.network == nil {
			return panelView("networkError", nil), nil
		}
		profile, err := d.share.network(ctx, time.Minute)
		if err != nil || profile.Sender.TURN == nil {
			return panelView("networkError", nil), nil
		}
		if stream.ProbeRelay(ctx, profile.Sender) != nil {
			return panelView("probeFailed", nil), nil
		}
		return panelView("probeOK", nil), nil
	case "group":
		d.choices = nil
		d.phones = nil
		d.selectedGroup = nil
		d.group = nil
		if d.displays != nil {
			displays, _ := d.displays(ctx)
			d.group = append(d.group, displays...)
		}
		windows, err := d.list(ctx)
		if err != nil {
			return panelView("failed", nil), nil
		}
		d.group = append(d.group, windows...)
		if len(d.group) == 0 {
			return panelView("empty", nil), nil
		}
		d.expiry = time.Now().Add(time.Minute)
		return d.groupPanel(), nil
	case "", "grant", "refresh":
		d.selectedGroup = nil
		d.groupKeys = nil
		d.group = nil
		d.choices = nil
		d.phones = nil
		return panelView("", nil), nil
	case "scan", "share":
		d.selectedGroup = nil
		d.groupKeys = nil
		d.group = nil
		d.choices = nil
		d.phones = nil
		windows, err := d.list(ctx)
		if err != nil {
			return panelView("failed", nil), nil
		}
		if len(windows) == 0 {
			return panelView("empty", nil), nil
		}
		d.choices = make(map[string]capture.Window)
		d.expiry = time.Now().Add(time.Minute)
		var rows []sdui.UINode
		for _, w := range windows[:min(len(windows), 64)] {
			name := fmt.Sprintf("%d-%d", w.PID, w.ID)
			actionID := "test:" + name
			label := i18n.Labels["test"]
			if action == "share" {
				actionID = "share:" + name
				label = i18n.Labels["next"]
			}
			d.choices[actionID] = w
			rows = append(rows, sdui.ListItemL("win-"+name, w.App+" · #"+strconv.FormatUint(uint64(w.ID), 10), w.Title, label, sdui.ToneAccent, actionID, nil))
		}
		return panelView("", nil, sdui.CardL("windows", i18n.Labels["choose"], nil, nil, "", rows...)), nil
	default:
		if i, ok := d.groupKeys[action]; ok && d.share != nil && time.Now().Before(d.expiry) {
			if i < 0 && len(d.selectedGroup) > 0 {
				d.groupKeys = nil
				return d.pickDevice(ctx, d.selectedGroup[0]), nil
			}
			if i >= 0 && i < len(d.group) {
				w := d.group[i]
				if at := slices.Index(d.selectedGroup, w); at >= 0 {
					d.selectedGroup = slices.Delete(d.selectedGroup, at, at+1)
				} else if len(d.selectedGroup) < 6 {
					d.selectedGroup = append(d.selectedGroup, w)
				}
				return d.groupPanel(), nil
			}
		}
		if phone, found := d.phones[action]; found && d.share != nil && time.Now().Before(d.expiry) {
			d.phones = nil
			return d.chooseDuration(phone), nil
		}
		if confirmed && d.share != nil && time.Now().Before(d.expiry) {
			phones, err := d.share.devices(ctx)
			if err != nil || !slices.Contains(phones, d.phone) {
				return panelView("noPhone", nil), nil
			}
			var profile stream.Pair
			if d.share.network != nil {
				profile, err = d.share.network(ctx, policy.duration)
				if err != nil {
					return panelView("networkError", nil), nil
				}
			}
			d.share.allow(d.selected, d.phone, profile, policy, d.selectedGroup[min(1, len(d.selectedGroup)):]...)
			return d.share.panel(), nil
		}
		w, found := d.choices[action]
		if !found || time.Now().After(d.expiry) {
			return panelView("stale", nil), nil
		}
		d.choices = nil // consume the selection before starting the bounded probe
		if strings.HasPrefix(action, "share:") && d.share != nil {
			return d.pickDevice(ctx, w), nil
		}
		stats, err := d.probe(ctx, w)
		switch {
		case errors.Is(err, capture.ErrTarget):
			return panelView("stale", nil), nil
		case errors.Is(err, capture.ErrSuspended):
			return panelView("paused", nil), nil
		case errors.Is(err, capture.ErrPermission):
			return panelView("permission", nil), nil
		case err != nil:
			return panelView("failed", nil), nil
		}
		return panelView("", &stats), nil
	}
}

func panelView(state string, stats *capture.Stats, extra ...sdui.UINode) *sdui.UIResponse {
	l := i18n.Labels
	var actions []sdui.UINode
	switch state {
	case "unsupported", "denied", "busy":
	case "permission":
		actions = append(actions, sdui.ButtonL("grant", l["grant"], "primary", "grant"), sdui.ButtonL("refresh", l["refresh"], "secondary", "refresh"))
	default:
		actions = append(actions, sdui.ButtonL("back", l["back"], "secondary", "refresh"), sdui.ButtonL("share", l["share"], "primary", "share"), sdui.ButtonL("scan", l["scan"], "secondary", "scan"))
	}
	var items []sdui.UINode
	if state != "" {
		tone := sdui.ToneWarning
		if state == "probeOK" {
			tone = sdui.ToneSuccess
		}
		items = append(items, sdui.TextL("status", l[state], 13, "medium", false, tone))
	}
	if len(actions) > 0 {
		items = append(items, sdui.Row("actions", 8, "start", "center", actions...))
	}
	if len(actions) > 0 && state != "permission" {
		items = append(items, sdui.ListItemL("group", l["group"], l["groupHelp"], nil, sdui.ToneAccent, "group", nil),
			sdui.ListItemL("network-check", l["probe"], l["probeHelp"], nil, sdui.ToneAccent, "network-check", nil))
	}
	nodes := []sdui.UINode{sdui.CardL("rv", l["title"], l["hint"], "1080p · H.264", sdui.ToneAccent, items...)}
	if stats != nil {
		nodes = append(nodes, sdui.CardL("result", l["result"], nil, nil, "",
			sdui.KeyValueL("first", l["first"], fmt.Sprintf("%d ms", stats.FirstFrameMS), true, sdui.ToneSuccess, true),
			sdui.KeyValueL("frames", l["frames"], strconv.Itoa(stats.Frames), true, sdui.ToneNeutral, true),
			sdui.KeyValueL("dropped", l["dropped"], strconv.Itoa(stats.Dropped), true, sdui.ToneNeutral, true),
			sdui.KeyValueL("size", l["size"], fmt.Sprintf("%.1f KiB", float64(stats.Bytes)/1024), true, sdui.ToneNeutral, false)))
	}
	root := sdui.Column("remote-view", 14, append(nodes, extra...)...)
	return &sdui.UIResponse{Root: &root}
}

func (d *diagnostics) groupPanel() *sdui.UIResponse {
	l := i18n.Labels
	d.groupKeys = map[string]int{}
	rows := []sdui.UINode{}
	buttons := []sdui.UINode{sdui.ButtonL("cancel", l["cancel"], "secondary", "refresh")}
	if len(d.selectedGroup) > 0 {
		token := rand.Text()
		d.groupKeys[token] = -1
		buttons = append(buttons, sdui.ButtonL("next", l["next"], "primary", token))
	}
	rows = append(rows, sdui.Row("buttons", 8, "start", "center", buttons...))
	for i, w := range d.group[:min(len(d.group), 64)] {
		key := rand.Text()
		d.groupKeys[key] = i
		mark := "○"
		if n := slices.Index(d.selectedGroup, w); n >= 0 {
			mark = fmt.Sprintf("✓ %d", n+1)
		}
		var desc any = w.Title
		if w.Display != 0 {
			desc = l["displayWarn"]
		}
		rows = append(rows, sdui.ListItemL(fmt.Sprintf("source%d", i), w.App, desc, mark, sdui.ToneAccent, key, nil))
	}
	root := sdui.CardL("targets", l["group"], l["groupHelp"], fmt.Sprintf("%d / 6", len(d.selectedGroup)), sdui.ToneAccent, rows...)
	return &sdui.UIResponse{Root: &root}
}
