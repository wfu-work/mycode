package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"mycode-plugin-remote-view/internal/capture"
	"mycode-plugin-remote-view/internal/stream"
)

func TestTURNBoundToPairedPhone(t *testing.T) {
	const secret = "example-test-only-shared-secret"
	network, err := stream.NewPair(map[string]any{"preview_transport": "relay", "preview_turn": "turn:relay.test:3478", "preview_turn_secret": secret}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	f := newDesktop(t, nil)
	f.network = func(context.Context, time.Duration) (stream.Pair, error) { return network, nil }
	sources := func(phone string) string {
		data, _ := json.Marshal(f.send(t, signal{Device: phone, Op: "sources"}))
		return string(data)
	}
	response := sources("phone")
	if strings.Contains(response, secret) || strings.Contains(response, network.Sender.TURN.Credential) || !strings.Contains(response, network.Viewer.TURN.Credential) || sources("phone") != response {
		t.Fatal("wrong credential scope")
	}
	if strings.Contains(sources("b"), "turn") {
		t.Fatal("unrelated device received credentials")
	}
	f.show(t, "")
	f.choose(t, "toggle")
	if strings.Contains(sources("phone"), "turn") {
		t.Fatal("credentials still available")
	}
}

func TestFailedNegotiationAndLateCallback(t *testing.T) {
	f := newDesktop(t, nil)
	id := f.catalog(t).Items[1].ID
	answer := f.answer
	var closeOld func()
	f.answer = func(ctx context.Context, w capture.Window, offer string, n stream.Network, m *stream.Monitor, c stream.Control, end func()) (string, error) {
		closeOld = end
		return "", stream.ErrOffer
	}
	if r := f.send(t, signal{Op: "open", Source: id, SDP: "invalid"}); r.Status != 400 || f.current != nil {
		t.Fatal("bad offer retained peer", r)
	}
	f.answer = answer
	session := f.open(t, id)
	closeOld()
	if f.current == nil || f.current.session != session {
		t.Fatal("old callback stopped new peer")
	}
	if f.send(t, signal{Op: "close", Session: "other"}).Status == 200 {
		t.Fatal("wrong session closed peer")
	}
}

func TestLocalStopDuringCatalogAndOpen(t *testing.T) {
	f := newDesktop(t, nil)
	list := f.desktop.list
	f.desktop.list = func(ctx context.Context) ([]capture.Window, error) { f.disconnectLocal(); return list(ctx) }
	if r := f.send(t, signal{Op: "sources"}); r.Body.(map[string]any)["desktop"] != nil {
		t.Fatal("late directory escaped stop")
	}
	f.desktop.list = list
	id := f.catalog(t).Items[1].ID
	f.desktop.list = func(ctx context.Context) ([]capture.Window, error) { f.removeDevice("phone"); return list(ctx) }
	if f.send(t, signal{Op: "open", Source: id}).Status == 200 || f.current != nil {
		t.Fatal("opened revoked device")
	}
}
