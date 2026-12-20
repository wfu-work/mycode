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
		run(key, i18n.Labels["stop"]["en"])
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
		s.allow(w, phone, stream.Pair{})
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
	s.allow(capture.Window{PID: 42, ID: 11, App: "sample", Title: "private title"}, device{ID: "a", Name: "phone"}, network)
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
