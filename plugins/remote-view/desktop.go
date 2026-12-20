package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"maps"
	"sync"
	"time"

	"mycode-plugin-remote-view/internal/capture"
	"mycode-plugin-remote-view/internal/stream"
)

// The policy is set exclusively by the local settings view. Pairing, a
// connection, or matching a device name never grants screen access.
type deviceAccess struct {
	Name    string `json:"name"`
	Control bool   `json:"control"`
	Display bool   `json:"display"`
}
type accessPolicy struct {
	Paused   bool                    `json:"paused"`
	Phones   map[string]deviceAccess `json:"phones"`
	Excluded map[string]string       `json:"excluded"`
}

type desktopAccess struct {
	// Store I/O is serialized separately from peer callbacks and heartbeats.
	storeMu, noticeMu sync.Mutex
	read              func(context.Context) ([]byte, error)
	write             func(context.Context, []byte) error
	list, displays    func(context.Context) ([]capture.Window, error)
	thumbnail         func(context.Context, capture.Window) ([]byte, error)
	notify            func(string)
	slots             chan struct{}
	// Protected by sharing.mu. Published policies are immutable.
	closedDevice, closedSession string
	policy                      *accessPolicy
	catalogs                    map[string]*directory
}

type directory struct {
	entries map[string]capture.Window
	profile stream.Pair
	issued  time.Time
}

type desktopItem struct {
	ID      string `json:"source_id"`
	App     string `json:"app"`
	Title   string `json:"title,omitempty"`
	Display bool   `json:"display,omitempty"`
}

type desktopSource struct {
	source
	Items   []desktopItem `json:"choices"`
	Desktop bool          `json:"desktop"`
}

func (s *sharing) policy(ctx context.Context) (*accessPolicy, error) {
	d := s.desktop
	d.storeMu.Lock()
	defer d.storeMu.Unlock()
	s.mu.Lock()
	p := d.policy
	s.mu.Unlock()
	if p != nil {
		return p, nil
	}
	b, err := d.read(ctx)
	if err != nil {
		return nil, err
	}
	p = &accessPolicy{}
	if len(b) > 0 {
		if err = json.Unmarshal(b, p); err != nil {
			return nil, err
		}
	}
	if p.Phones == nil {
		p.Phones = map[string]deviceAccess{}
	}
	if p.Excluded == nil {
		p.Excluded = map[string]string{}
	}
	s.mu.Lock()
	d.policy = p
	d.catalogs = map[string]*directory{}
	s.mu.Unlock()
	return p, nil
}

func (s *sharing) savePolicy(ctx context.Context, previous, next *accessPolicy) error {
	d := s.desktop
	d.storeMu.Lock()
	defer d.storeMu.Unlock()
	s.mu.Lock()
	if d.policy != previous {
		s.mu.Unlock()
		return errView
	}
	// Immediately fail closed, even if storage becomes unavailable.
	d.policy = &accessPolicy{Paused: true, Phones: previous.Phones, Excluded: previous.Excluded}
	d.catalogs = map[string]*directory{}
	if s.current != nil && s.current.desktop {
		s.stopLocked()
	}
	s.mu.Unlock()
	b, err := json.Marshal(next)
	if err == nil {
		err = d.write(ctx, b)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		return err
	}
	d.policy = next
	d.catalogs = map[string]*directory{}
	return nil
}

func appKey(w capture.Window) string {
	if w.Bundle != "" {
		return w.Bundle
	}
	return w.App
}
func (p *accessPolicy) accepts(a deviceAccess, w capture.Window) bool {
	if w.Display != 0 {
		return a.Display && len(p.Excluded) == 0
	}
	_, excluded := p.Excluded[appKey(w)]
	return w.PID > 0 && w.ID != 0 && !excluded
}
func (s *sharing) available() bool { return s.unlocked == nil || s.unlocked() }
func desktopError(status int, reason string) reply {
	return reply{status, map[string]string{"error": reason}}
}
func emptyDirectory(reason string) reply {
	return reply{200, map[string]any{"sources": []source{}, "reason": reason}}
}
func (s *sharing) desktopRequest(ctx context.Context, r signal) (reply, bool) {
	d := s.desktop
	if d == nil {
		return reply{}, false
	}
	s.mu.Lock()
	s.expireLocked()
	g := s.current
	temporary := g != nil && !g.desktop
	s.mu.Unlock()
	if temporary || (r.Op != "sources" && r.Op != "thumbnail" && r.Op != "open") {
		return reply{}, false
	}
	p, err := s.policy(ctx)
	if err != nil {
		return reply{}, false
	}
	a, ok := p.Phones[r.Device]
	if !ok || p.Paused {
		return reply{}, false
	}
	if !s.available() {
		if r.Op != "sources" {
			return desktopError(410, "locked"), true
		}
		return emptyDirectory("locked"), true
	}
	switch r.Op {
	case "sources":
		return s.directory(ctx, r.Device, p, a), true
	case "thumbnail":
		return s.picture(ctx, r, p), true
	default:
		if err := s.prepareDesktop(ctx, r, p, a); err != nil {
			if errors.Is(err, errBusy) {
				return desktopError(409, "busy"), true
			}
			return desktopError(410, "expired"), true
		}
		return s.handle(r), true
	}
}

type identity struct {
	id, display uint32
	pid         int32
	app         string
}

func identityOf(w capture.Window) identity { return identity{w.ID, w.Display, w.PID, appKey(w)} }
func (s *sharing) visible(ctx context.Context, p *accessPolicy, a deviceAccess) ([]capture.Window, error) {
	d := s.desktop
	windows, err := d.list(ctx)
	if err != nil {
		return nil, err
	}
	var result []capture.Window
	// Excluding an app also disables full display capture. Never reveal it
	// through the background of another source or a display thumbnail.
	if a.Display && len(p.Excluded) == 0 {
		displays, e := d.displays(ctx)
		if e == nil {
			result = append(result, displays...)
		}
	}
	for _, w := range windows {
		if p.accepts(a, w) {
			result = append(result, w)
		}
	}
	return result, nil
}

func (s *sharing) directory(ctx context.Context, id string, p *accessPolicy, a deviceAccess) reply {
	d := s.desktop
	s.mu.Lock()
	if s.current != nil && s.current.device.ID != id {
		s.mu.Unlock()
		return emptyDirectory("busy")
	}
	prev := d.catalogs[id]
	s.mu.Unlock()
	windows, err := s.visible(ctx, p, a)
	if err != nil {
		return emptyDirectory("unavailable")
	}
	var network stream.Pair
	issued := time.Now()
	if prev != nil && time.Since(prev.issued) < 5*time.Minute {
		network, issued = prev.profile, prev.issued
	} else if s.network != nil {
		network, err = s.network(ctx, time.Hour)
		if err != nil {
			return emptyDirectory("network")
		}
	}
	if !s.available() {
		return emptyDirectory("locked")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if d.policy != p || d.catalogs[id] != prev || (s.current != nil && (!s.current.desktop || s.current.device.ID != id)) {
		return emptyDirectory("busy")
	}
	keys := map[identity]string{}
	if prev != nil {
		for key, w := range prev.entries {
			keys[identityOf(w)] = key
		}
	}
	dir := &directory{entries: map[string]capture.Window{}, profile: network, issued: issued}
	v := desktopSource{Desktop: true, Items: []desktopItem{}, source: source{Resumable: true, Network: network.Viewer}}
	if a.Control && s.permitted != nil && s.permitted() && s.trusted() {
		v.Control, v.InputV2, v.Details = stream.Channel, true, true
	}
	for _, w := range windows {
		k := keys[identityOf(w)]
		if k == "" {
			k = rand.Text()
		}
		dir.entries[k] = w
		v.Items = append(v.Items, desktopItem{k, w.App, w.Title, w.Display != 0})
	}
	d.catalogs[id] = dir
	// Old viewers must not auto-open the first window or an entire display.
	return reply{200, map[string]any{"sources": []source{}, "desktop": v}}
}

func (s *sharing) picture(ctx context.Context, r signal, p *accessPolicy) reply {
	d := s.desktop
	select {
	case d.slots <- struct{}{}:
		defer func() { <-d.slots }()
	case <-ctx.Done():
		return desktopError(408, "timeout")
	}
	s.mu.Lock()
	dir := d.catalogs[r.Device]
	var w capture.Window
	var ok bool
	if dir != nil && p == d.policy {
		w, ok = dir.entries[r.Source]
	}
	s.mu.Unlock()
	if !ok || time.Since(dir.issued) > 10*time.Minute || !s.available() {
		return desktopError(410, "expired")
	}
	child, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	data, err := d.thumbnail(child, w)
	if err != nil || len(data) == 0 || !s.available() {
		return desktopError(410, "unavailable")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	latest := d.catalogs[r.Device]
	if d.policy != p || latest == nil || latest.entries[r.Source] != w {
		return desktopError(410, "expired")
	}
	return reply{200, map[string][]byte{"jpeg": data}}
}

var errBusy = errors.New("another viewer is connected")

func (s *sharing) prepareDesktop(ctx context.Context, r signal, p *accessPolicy, a deviceAccess) error {
	d := s.desktop
	s.mu.Lock()
	dir := d.catalogs[r.Device]
	var w capture.Window
	var ok bool
	if dir != nil && p == d.policy {
		w, ok = dir.entries[r.Source]
	}
	s.mu.Unlock()
	if !ok || time.Since(dir.issued) > 10*time.Minute {
		return errView
	}
	// Re-enumerate before opening; no fallback to a different PID, display,
	// similarly titled window or new device with the same name.
	windows, err := s.visible(ctx, p, a)
	if err != nil {
		return err
	}
	var found bool
	for _, item := range windows {
		if identityOf(item) == identityOf(w) {
			w = item
			found = true
			break
		}
	}
	if !found || !s.available() || ctx.Err() != nil {
		return errView
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expireLocked()
	if s.current != nil {
		return errBusy
	}
	if d.policy != p || d.catalogs[r.Device] != dir {
		return errView
	}
	g := &grant{desktop: true, started: time.Now(), toggle: rand.Text(), used: map[string]bool{}, device: device{r.Device, a.Name}, window: w, source: r.Source, network: dir.profile}
	g.ctx, g.cancel = context.WithCancel(context.Background())
	// Reconnect with fresh ICE credentials before TURN expires. Direct
	// sessions have no wall-clock deadline. All peers still need heartbeats.
	if dir.profile.Viewer.TURN != nil {
		g.rekeyAt = dir.issued.Add(50 * time.Minute)
	}
	if a.Control && s.permitted != nil && s.permitted() && s.trusted() {
		g.input, g.disable = context.WithCancel(g.ctx)
		g.extended = true
	}
	s.current = g
	s.watch(g)
	return nil
}

func (s *sharing) disconnectLocal() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.desktop != nil {
		clear(s.desktop.catalogs)
	}
	s.stopLocked()
}
func (s *sharing) removeDevice(ctx context.Context, id string) {
	s.mu.Lock()
	delete(s.desktop.catalogs, id)
	if s.current != nil && s.current.device.ID == id {
		s.stopLocked()
	}
	if s.desktop.closedDevice == id {
		s.desktop.closedDevice, s.desktop.closedSession = "", ""
	}
	s.mu.Unlock()
	p, err := s.policy(ctx)
	if err != nil {
		return
	}
	if _, ok := p.Phones[id]; !ok {
		return
	}
	next := *p
	next.Phones = maps.Clone(p.Phones)
	delete(next.Phones, id)
	_ = s.savePolicy(ctx, p, &next)
}

// Read the latest state after serializing notifications. A late close
// callback must never hide the indicator for a newly connected viewer.
func (s *sharing) reportDesktop() {
	d := s.desktop
	d.noticeMu.Lock()
	defer d.noticeMu.Unlock()
	s.mu.Lock()
	body := ""
	if g := s.current; g != nil && g.desktop && g.session != "" {
		body = g.device.Name + " · " + g.window.App
	}
	s.mu.Unlock()
	d.notify(body)
}
