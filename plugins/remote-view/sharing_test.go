package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"mycode-plugin-remote-view/internal/capture"
	"mycode-plugin-remote-view/internal/i18n"
	"mycode-plugin-remote-view/internal/stream"
)

func TestLocalGrantAndRemoteLifecycle(t *testing.T) {
	w := capture.Window{PID: 7, ID: 42, App: "Demo", Title: "private project"}
	phone := device{ID: "dev-a", Name: "Paired phone"}
	var live context.Context
	s := &sharing{devices: func(context.Context) ([]device, error) { return []device{phone}, nil },
		answer: func(ctx context.Context, got capture.Window, sdp string, _ stream.Network, _ *stream.Monitor, _ stream.Control, ended func()) (string, error) {
			if got != w || sdp != "offer" {
				t.Fatal("wrong stream")
			}
			live = ctx
			return "answer", nil
		}}
	defer s.end(nil)
	d := &diagnostics{share: s, status: func() (bool, error) { return true, nil }, list: func(context.Context) ([]capture.Window, error) { return []capture.Window{w}, nil }}
	run := func(action, want string) {
		t.Helper()
		r, err := d.handle(t.Context(), true, action)
		if err != nil {
			t.Fatal(err)
		}
		checkPanel(t, r, want)
	}
	run("share", "share:7-42")
	run("share:7-42", phone.Name)
	if s.panel() != nil {
		t.Fatal("selection alone authorized capture")
	}
	for key := range d.phones {
		run(key, i18n.Labels["allow"]["en"])
	}
	for key, policy := range d.policies {
		if !policy.resumable {
			run(key, i18n.Labels["stop"]["en"])
		}
	}
	s.mu.Lock()
	g := s.current
	s.mu.Unlock()
	if g == nil || live != nil {
		t.Fatal("expected an idle grant")
	}
	bad, _ := json.Marshal(s.handle(signal{Op: "sources", Device: "dev-b"}))
	good, _ := json.Marshal(s.handle(signal{Op: "sources", Device: phone.ID}))
	if strings.Contains(string(bad), "Demo") || strings.Contains(string(good), "private") || !strings.Contains(string(good), g.source) {
		t.Fatal("improper source filtering")
	}
	req := signal{Op: "open", Source: g.source, Device: "dev-b", SDP: "offer"}
	if s.handle(req).Status != 410 || live != nil {
		t.Fatal("other phone started stream")
	}
	req.Device = phone.ID
	if s.handle(req).Status != 200 || s.handle(req).Status != 409 {
		t.Fatal("open not exclusive")
	}
	if s.handle(signal{Op: "renew", Device: phone.ID, Session: "wrong"}).Status != 403 {
		t.Fatal("invalid renewal")
	}
	if s.handle(signal{Op: "renew", Device: phone.ID, Session: g.session}).Status != 200 {
		t.Fatal("valid renewal")
	}
	run("stop", i18n.Labels["share"]["en"])
	if live.Err() == nil || s.panel() != nil {
		t.Fatal("stop left stream running")
	}
	if s.handle(req).Status == 200 {
		t.Fatal("replayed grant")
	}
	for _, action := range []string{"close", "revoke", "expiry"} {
		s.allow(w, phone, stream.Pair{}, singleUse)
		s.mu.Lock()
		current := s.current
		s.mu.Unlock()
		s.end(g)
		req.Source = current.source
		if s.handle(req).Status != 200 {
			t.Fatal("late callback ended new session")
		}
		if action == "expiry" {
			s.mu.Lock()
			current.renewBy = time.Now().Add(-time.Second)
			s.mu.Unlock()
			action = "renew"
		}
		s.handle(signal{Op: action, Device: phone.ID, Session: current.session})
		if live.Err() == nil || s.panel() != nil {
			t.Fatal("session survived", action)
		}
	}
}

func TestTURNBoundToLocalGrant(t *testing.T) {
	const secret = "example-test-only-shared-secret"
	network, err := stream.NewPair(map[string]any{"preview_transport": "relay", "preview_turn": "turn:relay.test:3478", "preview_turn_secret": secret}, grantTTL)
	if err != nil {
		t.Fatal(err)
	}
	s := &sharing{}
	defer s.end(nil)
	s.allow(capture.Window{PID: 42, ID: 11, App: "sample", Title: "private title"}, device{ID: "a", Name: "phone"}, network, singleUse)
	checkPanel(t, s.panel(), i18n.Labels["relay"]["en"])
	sources := func(phone string) string {
		data, _ := json.Marshal(s.handle(signal{Device: phone, Op: "sources"}))
		return string(data)
	}
	response := sources("a")
	if strings.Contains(response, secret) || strings.Contains(response, network.Sender.TURN.Credential) || !strings.Contains(response, network.Viewer.TURN.Credential) || sources("a") != response {
		t.Fatal("wrong credential scope")
	}
	if strings.Contains(sources("b"), "turn") {
		t.Fatal("unrelated device received credentials")
	}
	s.end(nil)
	if strings.Contains(sources("a"), "turn") {
		t.Fatal("credentials still available")
	}
}

func TestTrustedGrantExpiresIndependentlyOfTransport(t *testing.T) {
	var peers []context.Context
	var callbacks []func()
	s := &sharing{
		answer: func(ctx context.Context, _ capture.Window, sdp string, _ stream.Network, _ *stream.Monitor, _ stream.Control, ended func()) (string, error) {
			if sdp == "bad" {
				return "", stream.ErrOffer
			}
			peers = append(peers, ctx)
			callbacks = append(callbacks, ended)
			return "answer", nil
		},
	}
	defer s.end(nil)
	s.allow(capture.Window{PID: 7, ID: 42}, device{ID: "phone"}, stream.Pair{}, grantPolicy{30 * time.Minute, true})
	g := s.current
	deadline := g.until
	req := signal{Op: "open", Source: g.source, Device: "phone", SDP: "bad"}
	if s.handle(req).Status != 400 || s.current != g {
		t.Fatal("failed negotiation ended trust")
	}
	req.SDP = "offer"
	for i, mode := range []string{"network", "close", "timeout", "expiry"} {
		if s.handle(req).Status != 200 || s.handle(req).Status != 409 {
			t.Fatal("nonexclusive open")
		}
		id := g.session
		if i > 0 {
			callbacks[i-1]()
		}
		if g.session != id || g.until != deadline {
			t.Fatal("stale callback or extended grant")
		}
		if s.handle(signal{Device: "other", Op: "open", Source: g.source}).Status != 410 {
			t.Fatal("another phone")
		}
		if s.handle(signal{Device: "phone", Op: "close", Session: "old"}).Status != 403 {
			t.Fatal("stale close")
		}
		if s.handle(signal{Device: "phone", Op: "renew", Session: id}).Status != 200 || g.until != deadline {
			t.Fatal("renewal changed deadline")
		}
		switch mode {
		case "network":
			callbacks[i]()
			for _, tc := range []struct {
				op, device, id string
				want           int
			}{
				{"close", "phone", id, 200}, {"close", "phone", id, 200}, {"close", "other", id, 410},
				{"close", "phone", "", 403}, {"close", "phone", "unknown", 403}, {"renew", "phone", id, 403},
			} {
				if result := s.handle(signal{Device: tc.device, Op: tc.op, Session: tc.id}); result.Status != tc.want {
					t.Fatalf("after disconnect %s: got %d, want %d", tc.op, result.Status, tc.want)
				}
			}
		case "close":
			s.handle(signal{Device: "phone", Op: "close", Session: id})
		case "timeout", "expiry":
			s.mu.Lock()
			if mode == "expiry" {
				g.until = time.Now()
			} else {
				g.renewBy = time.Now()
			}
			s.expireLocked()
			s.mu.Unlock()
		}
		if peers[i].Err() == nil {
			t.Fatal("transport still active", mode)
		}
		if mode != "expiry" && (s.current != g || g.session != "") {
			t.Fatal("lost trust", mode)
		}
	}
	if s.current != nil || s.handle(req).Status == 200 {
		t.Fatal("reopened expired grant")
	}
}

func TestTrustRequiresExplicitLocalDeviceAndDuration(t *testing.T) {
	phone := device{ID: "a", Name: "Mac tester"}
	w := capture.Window{PID: 12, ID: 44, App: "Test"}
	var ttl time.Duration
	s := &sharing{
		devices: func(context.Context) ([]device, error) { return []device{phone}, nil },
		network: func(_ context.Context, d time.Duration) (stream.Pair, error) { ttl = d; return stream.Pair{}, nil },
	}
	defer s.end(nil)
	d := &diagnostics{share: s, status: func() (bool, error) { return true, nil }, list: func(context.Context) ([]capture.Window, error) { return []capture.Window{w}, nil }}
	selectPhone := func() string {
		d.handle(t.Context(), true, "share")
		d.handle(t.Context(), true, "share:12-44")
		for key := range d.phones {
			r, _ := d.handle(t.Context(), true, key)
			checkPanel(t, r, i18n.Labels["trust60"]["en"])
		}
		if s.current != nil || len(d.policies) != 4 {
			t.Fatal("implicit grant")
		}
		for k, p := range d.policies {
			if p.duration == time.Hour && p.resumable {
				return k
			}
		}
		t.Fatal("missing 60 minute option")
		return ""
	}
	key := selectPhone()
	phone.ID = "replaced"
	d.handle(t.Context(), true, key)
	if s.current != nil {
		t.Fatal("phone changed after selection")
	}
	key = selectPhone()
	r, _ := d.handle(t.Context(), true, key)
	checkPanel(t, r, i18n.Labels["trustedUntil"]["en"])
	if ttl != time.Hour || !s.current.resumable || s.current.input != nil || time.Until(s.current.until) < 59*time.Minute {
		t.Fatal("wrong policy or input enabled")
	}
	b, _ := json.Marshal(s.handle(signal{Device: phone.ID, Op: "sources"}))
	if !strings.Contains(string(b), `"resumable":true`) {
		t.Fatal("no advertised capability")
	}
	s.handle(signal{Device: phone.ID, Op: "revoke"})
	d.handle(t.Context(), true, key)
	if s.current != nil {
		t.Fatal("replayed a consumed grant action")
	}
}

func TestSwitchOnlyWithinLocalSelection(t *testing.T) {
	a := capture.Window{PID: 17, ID: 2, App: "Editor", Title: "do not disclose"}
	b := capture.Window{Display: 99, App: "Display"}
	phone := device{ID: "a"}
	s := &sharing{}
	var active capture.Window
	var ended func()
	s.answer = func(_ context.Context, got capture.Window, _ string, _ stream.Network, _ *stream.Monitor, _ stream.Control, end func()) (string, error) {
		active, ended = got, end
		return "answer", nil
	}
	s.allow(a, phone, stream.Pair{}, grantPolicy{time.Minute, true}, b)
	defer s.end(nil)
	v := s.handle(signal{Op: "sources", Device: phone.ID})
	raw, _ := json.Marshal(v.Body)
	choices := v.Body.(map[string]any)["sources"].([]source)[0].Choices
	if len(choices) != 2 || strings.Contains(string(raw), a.Title) || strings.Contains(string(raw), "display_id") {
		t.Fatal("selection privacy")
	}
	open := func(id string) reply { return s.handle(signal{Op: "open", Source: id, Device: phone.ID}) }
	if open("99").Status != 403 || s.handle(signal{Op: "open", Source: choices[1].ID, Device: "other"}).Status != 410 {
		t.Fatal("unapproved source or device")
	}
	first := open(choices[0].ID)
	if first.Status != 200 || active != a || open(choices[1].ID).Status != 409 {
		t.Fatal("simultaneous sessions")
	}
	stop := signal{Op: "close", Session: first.Body.(map[string]string)["session_id"], Device: phone.ID}
	previous := ended
	if s.handle(stop).Status != 200 || open(choices[1].ID).Status != 200 || active != b {
		t.Fatal("failed switch")
	}
	previous()
	if s.handle(stop).Status != 403 || open(choices[0].ID).Status != 409 {
		t.Fatal("stale peer interrupted active window")
	}
	s.end(nil)
	if open(choices[0].ID).Status != 410 {
		t.Fatal("source survived stop")
	}
}
