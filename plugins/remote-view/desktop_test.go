package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"mycode-plugin-remote-view/internal/capture"
	"mycode-plugin-remote-view/internal/i18n"
	"mycode-plugin-remote-view/internal/stream"
)

type desktopFixture struct {
	*sharing
	panelUI *settingsPanel
	saved   []byte
	windows []capture.Window
	locked  atomic.Bool
}

func newDesktop(t *testing.T, saved []byte) *desktopFixture {
	t.Helper()
	f := &desktopFixture{saved: saved}
	for i := 1; i <= 9; i++ {
		f.windows = append(f.windows, capture.Window{PID: 45, ID: uint32(i), Bundle: fmt.Sprintf("com.example.%d", i), App: fmt.Sprintf("App %d", i), Title: "private window"})
	}
	d := &desktopAccess{
		read:  func(context.Context) ([]byte, error) { return f.saved, nil },
		write: func(_ context.Context, b []byte) error { f.saved = b; return nil },
		list:  func(context.Context) ([]capture.Window, error) { return f.windows, nil },
		displays: func(context.Context) ([]capture.Window, error) {
			return []capture.Window{{Display: 1, App: "display"}}, nil
		},
		thumbnail: func(context.Context, capture.Window) ([]byte, error) { return []byte("test"), nil },
		slots:     make(chan struct{}, 2),
	}
	yes := func() bool { return true }
	f.sharing = &sharing{desktop: d, permitted: yes, trusted: yes, unlocked: func() bool { return !f.locked.Load() },
		devices: func(context.Context) ([]device, error) {
			return []device{{true, "phone", "Demo"}, {true, "other", "Demo"}, {false, "console", "Demo"}}, nil
		},
		answer: func(context.Context, capture.Window, string, stream.Network, *stream.Monitor, stream.Control, func()) (string, error) {
			return "answer", nil
		},
	}
	f.panelUI = &settingsPanel{share: f.sharing, list: d.list, displays: d.displays, status: func() (bool, error) { return true, nil }}
	t.Cleanup(f.disconnectLocal)
	return f
}

func (f *desktopFixture) send(t *testing.T, req signal) reply {
	t.Helper()
	if req.Device == "" {
		req.Device = "phone"
	}
	b, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	value, err := f.signal(t.Context(), b)
	if err != nil {
		t.Fatal(err)
	}
	return value.(reply)
}

func (f *desktopFixture) show(t *testing.T, key string) *sdui.UIResponse {
	t.Helper()
	v, err := f.panelUI.handle(t.Context(), true, key)
	if err != nil {
		t.Fatal(err)
	}
	if err = sdui.ValidateTree(v.Root); err != nil {
		t.Fatal(err)
	}
	return v
}

func (f *desktopFixture) choose(t *testing.T, op string) string {
	t.Helper()
	for k, a := range f.panelUI.commands {
		if a.op == op && (a.appKey == "" || a.appKey == "com.example.1") {
			f.show(t, k)
			return k
		}
	}
	t.Fatalf("missing local action %q", op)
	return ""
}

func (f *desktopFixture) catalog(t *testing.T) desktopSource {
	t.Helper()
	rep := f.send(t, signal{Op: "sources"})
	b, err := json.Marshal(rep.Body)
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Sources []source
		Desktop desktopSource
	}
	if err = json.Unmarshal(b, &body); err != nil || rep.Status != 200 || len(body.Sources) != 0 || !body.Desktop.Desktop {
		t.Fatalf("unexpected directory: %s (%v)", b, err)
	}
	if strings.Contains(string(b), "com.example.") || strings.Contains(string(b), "pid") {
		t.Fatal("leaked local identifiers")
	}
	return body.Desktop
}

func (f *desktopFixture) open(t *testing.T, id string) string {
	t.Helper()
	rep := f.send(t, signal{Op: "open", Source: id, SDP: "test"})
	if rep.Status != 200 {
		t.Fatalf("failed to open: %v", rep)
	}
	return rep.Body.(map[string]string)["session_id"]
}

func TestPairedPhoneStartsWithoutDesktopUI(t *testing.T) {
	f := newDesktop(t, nil)
	for _, id := range []string{"console", "unknown"} {
		if r := f.send(t, signal{Op: "sources", Device: id}); r.Body.(map[string]any)["reason"] != "unpaired" {
			t.Fatal("unpaired catalog", r)
		}
	}
	v := f.catalog(t)
	if len(v.Items) != 10 || v.Control != stream.Channel || !v.Resumable || f.current != nil || f.saved != nil {
		t.Fatal("directory must not start a peer or save a grant")
	}
	id := v.Items[9].ID
	for _, op := range []string{"thumbnail", "open"} {
		if r := f.send(t, signal{Op: op, Device: "other", Source: id}); r.Status == 200 {
			t.Fatal("cross-device source", r)
		}
	}
	session := f.open(t, id)
	if f.current.input == nil || f.current.window != f.windows[8] || f.current.device.Name != "Demo" {
		t.Fatal("phone selection or control failed")
	}
	if r := f.send(t, signal{Op: "sources", Device: "other"}); r.Body.(map[string]any)["reason"] != "busy" {
		t.Fatal("another phone could browse")
	}
	f.send(t, signal{Op: "close", Session: session})
	f.open(t, v.Items[1].ID)
	if f.current.window != f.windows[0] {
		t.Fatal("could not switch window")
	}
	if f.send(t, signal{Op: "revoke"}).Status != 200 || f.current != nil || f.send(t, signal{Op: "open", Source: id}).Status == 200 {
		t.Fatal("revoke failed")
	}
}

func TestMigratePolicyWithoutPhoneList(t *testing.T) {
	f := newDesktop(t, []byte(`{"paused":true,"phones":{"other":{"name":"Old","control":true}},"excluded":{"com.example.1":"Sample"}}`))
	if r := f.send(t, signal{Op: "sources"}); r.Body.(map[string]any)["reason"] != "paused" {
		t.Fatal("ignored stored pause")
	}
	f.show(t, "")
	key := f.choose(t, "toggle")
	checkPanel(t, f.show(t, key), i18n.Labels["stale"]["en"])
	if strings.Contains(string(f.saved), "phones") || len(newDesktop(t, f.saved).catalog(t).Items) != 8 {
		t.Fatal("lost exclusion or retained obsolete grants")
	}
}

const trustedDesktop = `{"phones":{"phone":{"name":"Demo","control":true,"display":true}}}`

func TestDesktopExclusionsAndWindowReplacement(t *testing.T) {
	f := newDesktop(t, []byte(trustedDesktop))
	v := f.catalog(t)
	if len(v.Items) != 10 || !v.Items[0].Display || v.Control != stream.Channel || !v.InputV2 {
		t.Fatal("missing trusted capabilities")
	}
	id := v.Items[1].ID
	f.windows[0].Title = "renamed"
	if next := f.catalog(t).Items[1]; next.Title != "renamed" || next.ID != id {
		t.Fatal("title change lost selection")
	}
	f.windows[0].PID++
	if f.send(t, signal{Op: "open", Source: id}).Status != 410 || f.catalog(t).Items[1].ID == id {
		t.Fatal("reused a window from a different process")
	}
	f.open(t, v.Items[0].ID)
	grant := f.current
	if grant.input == nil || grant.clipboard {
		t.Fatal("wrong input policy")
	}
	f.show(t, "")
	f.choose(t, "exclude")
	f.choose(t, "block")
	if grant.ctx.Err() == nil || f.current != nil {
		t.Fatal("changing exclusions did not stop live display")
	}
	if f.send(t, signal{Op: "thumbnail", Source: v.Items[0].ID}).Status == 200 {
		t.Fatal("old display still visible")
	}
	items := f.catalog(t).Items
	if len(items) != 8 || items[0].App != "App 2" {
		t.Fatalf("wrong exclusions: %+v", items)
	}
	f.choose(t, "unblock")
	if len(f.catalog(t).Items) != 10 {
		t.Fatal("last exclusion did not restore phone display selection")
	}
}

func TestDesktopRevokeDuringThumbnail(t *testing.T) {
	f := newDesktop(t, []byte(trustedDesktop))
	req := signal{Op: "thumbnail", Source: f.catalog(t).Items[1].ID}
	if r := f.send(t, req); r.Status != 200 {
		t.Fatal(r)
	}
	f.desktop.thumbnail = func(context.Context, capture.Window) ([]byte, error) {
		f.removeDevice("phone")
		return []byte("secret"), nil
	}
	if r := f.send(t, req); r.Status != 410 {
		t.Fatal("late thumbnail returned after revocation")
	}
}

func TestDesktopLivenessAndIdempotentClose(t *testing.T) {
	f := newDesktop(t, []byte(trustedDesktop))
	id := f.catalog(t).Items[1].ID
	session := f.open(t, id)
	g := f.current
	if _, ok := g.ctx.Deadline(); ok || !g.rekeyAt.IsZero() {
		t.Fatal("unexpected time limit for direct video")
	}
	if f.send(t, signal{Op: "renew", Session: session, Device: "other"}).Status == 200 {
		t.Fatal("cross-device renew")
	}
	if f.send(t, signal{Op: "renew", Session: session}).Status != 200 {
		t.Fatal("renew failed")
	}
	if f.send(t, signal{Op: "open", Source: id}).Status != 409 {
		t.Fatal("second simultaneous peer")
	}
	f.end(g)
	next := f.open(t, id)
	if f.send(t, signal{Op: "close", Session: session, Device: "other"}).Status == 200 {
		t.Fatal("other device closed a session")
	}
	if f.send(t, signal{Op: "close", Session: session}).Status != 200 || f.current.session != next {
		t.Fatal("late DELETE affected new peer")
	}
	f.mu.Lock()
	f.current.renewBy = time.Now().Add(-time.Second)
	f.mu.Unlock()
	if f.send(t, signal{Op: "renew", Session: next}).Status == 200 || f.current != nil {
		t.Fatal("stale peer renewed")
	}
	f.open(t, id)
	f.locked.Store(true)
	r := f.send(t, signal{Op: "sources"})
	if f.current != nil || r.Body.(map[string]any)["reason"] != "locked" {
		t.Fatal("Mac lock did not end access")
	}
	f.locked.Store(false)
	f.open(t, id)
	f.disconnectLocal()
	if f.send(t, signal{Op: "open", Source: id}).Status != 410 || f.catalog(t).Items[1].ID == id {
		t.Fatal("local stop did not invalidate source identifiers")
	}
}

func TestDesktopCredentialRotation(t *testing.T) {
	f := newDesktop(t, []byte(trustedDesktop))
	issued := 0
	f.network = func(ctx context.Context, ttl time.Duration) (stream.Pair, error) {
		if ttl != time.Hour {
			t.Fatalf("unexpected TTL %s", ttl)
		}
		issued++
		return stream.Pair{Viewer: stream.Network{TURN: &stream.TURN{Username: fmt.Sprint(issued)}}}, nil
	}
	id := f.catalog(t).Items[1].ID
	f.catalog(t)
	session := f.open(t, id)
	f.mu.Lock()
	g := f.current
	dir := f.desktop.catalogs["phone"]
	if g.rekeyAt != dir.issued.Add(50*time.Minute) || issued != 1 {
		f.mu.Unlock()
		t.Fatal("unexpected rotation schedule")
	}
	dir.issued = time.Now().Add(-50 * time.Minute)
	g.rekeyAt = time.Now().Add(-time.Second)
	f.mu.Unlock()
	if f.send(t, signal{Op: "renew", Session: session}).Status == 200 || g.ctx.Err() == nil {
		t.Fatal("stale relay not retired")
	}
	v := f.catalog(t)
	if v.Items[1].ID != id || v.TURN.Username != "2" || issued != 2 {
		t.Fatal("unexpected credential or source after rotation")
	}
	f.open(t, id)
}

func TestDesktopFailClosed(t *testing.T) {
	f := newDesktop(t, []byte(trustedDesktop))
	f.open(t, f.catalog(t).Items[0].ID)
	f.show(t, "")
	f.choose(t, "toggle")
	if f.current != nil || !f.desktop.policy.Paused {
		t.Fatal("master did not pause")
	}
	f.choose(t, "toggle")
	id := f.catalog(t).Items[0].ID
	f.open(t, id)
	f.desktop.write = func(context.Context, []byte) error { return errors.New("storage unavailable") }
	f.choose(t, "toggle")
	if f.current != nil || f.send(t, signal{Op: "open", Source: id}).Status == 200 {
		t.Fatal("continued after failing to save")
	}
	for _, bad := range []string{"{", "null", "[]"} {
		f = newDesktop(t, []byte(bad))
		if r := f.send(t, signal{Op: "sources"}); len(r.Body.(map[string]any)["sources"].([]source)) != 0 {
			t.Fatal("corrupt policy exposed sources")
		}
	}
}
