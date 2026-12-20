package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"mycode-plugin-remote-view/internal/capture"
	"mycode-plugin-remote-view/internal/stream"
)

// Old "phones" entries are ignored. Keep the user's pause and exclusions
// across upgrades, and drop obsolete per-phone choices on the next save.
type accessPolicy struct {
	Paused   bool              `json:"paused"`
	Excluded map[string]string `json:"excluded"`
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
	closedSource, lastSent      string
	generation                  uint64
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
	if len(b) == 0 {
		p = &accessPolicy{}
	} else if err = json.Unmarshal(b, &p); err != nil || p == nil {
		return nil, errView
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
	d.policy = &accessPolicy{Paused: true, Excluded: previous.Excluded}
	d.catalogs = map[string]*directory{}
	s.stopLocked()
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
func (p *accessPolicy) accepts(w capture.Window) bool {
	if w.Display != 0 {
		return len(p.Excluded) == 0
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
func (s *sharing) desktopRequest(ctx context.Context, r signal) reply {
	s.mu.Lock()
	s.expireLocked()
	generation := s.desktop.generation
	s.mu.Unlock()
	unavailable := func(reason string) reply {
		if r.Op == "sources" {
			return emptyDirectory(reason)
		}
		return desktopError(410, reason)
	}
	p, err := s.policy(ctx)
	if err != nil {
		return unavailable("unavailable")
	}
	if p.Paused {
		return unavailable("paused")
	}
	if !s.available() {
		return unavailable("locked")
	}
	// Mobile Sync authenticates every request. Thumbnails also require an
	// unguessable ID in the requesting phone's current directory.
	if r.Op == "thumbnail" {
		return s.picture(ctx, r, p)
	}
	list, err := s.devices(ctx)
	i := slices.IndexFunc(list, func(d device) bool { return d.Mobile && d.ID == r.Device })
	if err != nil || i < 0 {
		return unavailable("unpaired")
	}
	if r.Op == "sources" {
		return s.directory(ctx, r.Device, p, generation)
	}
	g, err := s.prepareDesktop(ctx, r, p, list[i])
	if errors.Is(err, errBusy) {
		return desktopError(409, "busy")
	}
	if err != nil {
		return unavailable("expired")
	}
	return s.connect(g, r.SDP)
}

type identity struct {
	id, display uint32
	pid         int32
	app         string
}

func identityOf(w capture.Window) identity { return identity{w.ID, w.Display, w.PID, appKey(w)} }
func (s *sharing) visible(ctx context.Context, p *accessPolicy) ([]capture.Window, error) {
	d := s.desktop
	windows, err := d.list(ctx)
	if err != nil {
		return nil, err
	}
	var result []capture.Window
	// Excluding an app also disables full display capture. Never reveal it
	// through the background of another source or a display thumbnail.
	if len(p.Excluded) == 0 {
		displays, e := d.displays(ctx)
		if e == nil {
			result = append(result, displays...)
		}
	}
	for _, w := range windows {
		if p.accepts(w) {
			result = append(result, w)
		}
	}
	return result, nil
}

func (s *sharing) directory(ctx context.Context, id string, p *accessPolicy, generation uint64) reply {
	d := s.desktop
	s.mu.Lock()
	if s.current != nil && s.current.device.ID != id {
		s.mu.Unlock()
		return emptyDirectory("busy")
	}
	prev := d.catalogs[id]
	s.mu.Unlock()
	windows, err := s.visible(ctx, p)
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
	if ctx.Err() != nil || d.generation != generation || d.policy != p || d.catalogs[id] != prev || (s.current != nil && s.current.device.ID != id) {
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
	// Negotiate the channel up front. Status remains read-only until the OS
	// grants Accessibility, so an existing viewer can start without reconnecting.
	if s.permitted != nil && s.permitted() {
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
	if dir != nil && p == d.policy && (s.current == nil || s.current.device.ID == r.Device) {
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
	if (s.current != nil && s.current.device.ID != r.Device) || d.policy != p || latest == nil || latest.entries[r.Source] != w {
		return desktopError(410, "expired")
	}
	return reply{200, map[string][]byte{"jpeg": data}}
}

var errBusy = errors.New("another viewer is connected")

func (s *sharing) prepareDesktop(ctx context.Context, r signal, p *accessPolicy, phone device) (*grant, error) {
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
		return nil, errView
	}
	// Re-enumerate before opening; no fallback to a different PID, display,
	// similarly titled window or new device with the same name.
	windows, err := s.visible(ctx, p)
	if err != nil {
		return nil, err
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
		return nil, errView
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expireLocked()
	if s.current != nil {
		return nil, errBusy
	}
	if d.policy != p || d.catalogs[r.Device] != dir {
		return nil, errView
	}
	g := &grant{used: map[string]bool{}, device: phone, window: w, source: r.Source, network: dir.profile,
		session: rand.Text(), monitor: new(stream.Monitor), renewBy: time.Now().Add(20 * time.Second)}
	if d.closedDevice == r.Device && d.closedSource == r.Source {
		g.lastSent = d.lastSent
	}
	g.ctx, g.cancel = context.WithCancel(context.Background())
	// Reconnect with fresh ICE credentials before TURN expires. Direct
	// sessions have no wall-clock deadline. All peers still need heartbeats.
	if dir.profile.Viewer.TURN != nil {
		g.rekeyAt = dir.issued.Add(50 * time.Minute)
	}
	s.current = g
	g.awaitingAX = true
	s.refreshInput(g)
	s.watch(g)
	return g, nil
}

func (s *sharing) disconnectLocal() {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.desktop
	d.generation++
	clear(d.catalogs)
	s.stopLocked()
}

func (s *sharing) removeDevice(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.desktop
	d.generation++
	delete(d.catalogs, id)
	if s.current != nil && s.current.device.ID == id {
		s.stopLocked()
	}
	if d.closedDevice == id {
		d.closedDevice, d.closedSession, d.closedSource, d.lastSent = "", "", "", ""
	}
}

// Read the latest state after serializing notifications. A late close
// callback must never hide the indicator for a newly connected viewer.
func (s *sharing) reportDesktop() {
	d := s.desktop
	d.noticeMu.Lock()
	defer d.noticeMu.Unlock()
	s.mu.Lock()
	body := ""
	if g := s.current; g != nil {
		body = g.device.Name + " · " + g.window.App
	}
	s.mu.Unlock()
	d.notify(body)
}
