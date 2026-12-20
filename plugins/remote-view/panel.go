package main

import (
	"context"
	"errors"
	"fmt"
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
	mu       sync.Mutex
	share    *sharing
	phones   map[string]device
	selected capture.Window
	status   func() (bool, error)
	request  func()
	list     func(context.Context) ([]capture.Window, error)
	probe    func(context.Context, capture.Window) (capture.Stats, error)
	choices  map[string]capture.Window
	expiry   time.Time
}

func (d *diagnostics) handle(ctx context.Context, granted bool, action string) (*sdui.UIResponse, error) {
	if d.share != nil && (!granted || action == "stop") {
		d.share.end(nil)
	}
	if !d.mu.TryLock() {
		return panelView("busy", nil), nil
	}
	defer d.mu.Unlock()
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
	switch action {
	case "", "grant", "refresh":
		d.choices = nil
		d.phones = nil
		return panelView("", nil), nil
	case "scan", "share":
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
		if phone, found := d.phones[action]; found && d.share != nil && time.Now().Before(d.expiry) {
			d.phones = nil
			var profile stream.Pair
			if d.share.network != nil {
				profile, err = d.share.network(ctx)
				if err != nil {
					return panelView("networkError", nil), nil
				}
			}
			d.share.allow(d.selected, phone, profile)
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
		actions = append(actions, sdui.ButtonL("share", l["share"], "primary", "share"), sdui.ButtonL("scan", l["scan"], "secondary", "scan"))
	}
	var items []sdui.UINode
	if state != "" {
		items = append(items, sdui.TextL("status", l[state], 13, "medium", false, sdui.ToneWarning))
	}
	if len(actions) > 0 {
		items = append(items, sdui.Row("actions", 8, "start", "center", actions...))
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
