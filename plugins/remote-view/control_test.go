package main

import (
	"context"
	"encoding/json"
	"image"
	"testing"
	"time"

	"mycode-plugin-remote-view/internal/capture"
	"mycode-plugin-remote-view/internal/i18n"
	"mycode-plugin-remote-view/internal/stream"
)

type fixture struct {
	*sharing
	g                           *grant
	permission, trusted, paired bool
	before                      func()
	sent, frames                int
}

func controlFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{sharing: &sharing{}, permission: true, trusted: true, paired: true}
	f.sharing.trusted = func() bool { return f.trusted }
	f.permitted = func() bool { return f.permission }
	f.sharing.paired = func(_ context.Context, id string) bool { return f.paired && id == "a" }
	f.snapshot = func(ctx context.Context, w capture.Window) (*capture.Frame, error) {
		if w.ID != 42 || w.PID != 7 || ctx.Err() != nil {
			return nil, capture.ErrTarget
		}
		f.frames++
		return &capture.Frame{Pixels: image.NewRGBA(image.Rect(0, 0, 64, 64))}, nil
	}
	f.press = func(_ context.Context, _ *capture.Frame, u, v float64, commit func(func() error) error) error {
		if u != .75 || v != .4 {
			t.Fatal("unexpected input", u, v)
		}
		if f.before != nil {
			f.before()
		}
		return commit(func() error { f.sent++; return nil })
	}
	f.allow(capture.Window{PID: 7, ID: 42, App: "Demo", Title: "Test"}, device{ID: "a", Name: "Phone"}, stream.Pair{})
	t.Cleanup(func() { f.end(nil) })
	f.mu.Lock()
	f.g = f.current
	f.g.session = "s"
	f.g.renewBy = time.Now().Add(time.Minute)
	f.mu.Unlock()
	return f
}
func (f *fixture) request(t *testing.T, c command) result {
	t.Helper()
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	header, picture := f.control(f.g, raw)
	r := header.(result)
	if r.Bytes != len(picture) || r.ID != c.ID {
		t.Fatalf("receipt %+v", r)
	}
	return r
}
func (f *fixture) arm(t *testing.T) command {
	t.Helper()
	r := f.request(t, command{Op: "arm", ID: "get"})
	if r.Op != "frame" || r.Lease == "" || r.Bytes == 0 {
		t.Fatal(r)
	}
	u, v := .75, .4
	return command{Op: "click", ID: "unique", Lease: r.Lease, U: &u, V: &v}
}
func TestControlGrantBindingAndReceipts(t *testing.T) {
	f := controlFixture(t)
	enable := "enable-click:" + f.g.toggle
	f.permission = false
	checkPanel(t, f.panel(enable), i18n.Labels["inputGrant"]["en"])
	prompts := 0
	f.requestInput = func() { prompts++ }
	f.permission, f.trusted = true, false
	checkPanel(t, f.panel(enable), i18n.Labels["accessibility"]["en"])
	f.panel("request-input:stale")
	if prompts != 0 {
		t.Fatal("unexpected permission prompt")
	}
	f.panel("request-input:" + f.g.toggle)
	if prompts != 1 {
		t.Fatal("missing local request")
	}
	f.trusted = true
	checkPanel(t, f.panel("enable-click:stale"), i18n.Labels["allowed"]["en"])
	if f.request(t, command{Op: "arm", ID: "get"}).Op != "denied" || f.frames != 0 {
		t.Fatal("read-only disclosure")
	}
	checkPanel(t, f.panel(enable), i18n.Labels["enabled"]["en"])
	c := f.arm(t)
	if f.request(t, command{Op: "arm", ID: "get2"}).Op != "denied" {
		t.Fatal("parallel lease")
	}
	r := f.request(t, c)
	if r.Op != "ack" || r.Bytes == 0 || r.Lease != "" || f.frames != 2 || f.sent != 1 {
		t.Fatal(r, f.frames, f.sent)
	}
	if f.request(t, c).Op != "denied" {
		t.Fatal("replay")
	}
	f.mu.Lock()
	f.g.lastArm = time.Time{}
	f.mu.Unlock()
	if f.request(t, f.arm(t)).Op != "denied" || f.sent != 1 {
		t.Fatal("reused request id")
	}
	checkPanel(t, f.panel("disable-click"), i18n.Labels["allowed"]["en"])
	checkPanel(t, f.panel(enable), i18n.Labels["allowed"]["en"])
	if f.request(t, command{Op: "status"}).Allowed {
		t.Fatal("stale panel replay")
	}
}
func TestFailClosed(t *testing.T) {
	for _, reason := range []string{"permission", "accessibility", "unpaired", "expired", "cancel", "revoked", "replacement", "late", "lateUnpair", "lateExpiry", "wrongLease", "blackBar", "missing", "drag", "spoof"} {
		t.Run(reason, func(t *testing.T) {
			f := controlFixture(t)
			f.panel("enable-click:" + f.g.toggle)
			c := f.arm(t)
			switch reason {
			case "permission":
				f.permission = false
			case "accessibility":
				f.trusted = false
			case "unpaired":
				f.paired = false
			case "expired":
				f.mu.Lock()
				f.g.lease.until = time.Now()
				f.mu.Unlock()
			case "cancel":
				f.request(t, command{Op: "cancel", Lease: c.Lease})
			case "revoked":
				f.panel("disable-click")
			case "replacement":
				f.allow(f.g.window, f.g.device, stream.Pair{})
			case "late":
				f.before = func() { f.panel("disable-click"); f.panel("enable-click:" + f.g.toggle) }
			case "lateUnpair":
				f.before = func() { f.paired = false }
			case "lateExpiry":
				f.before = func() { f.end(nil) }
			case "wrongLease":
				c.Lease = "wrong"
			case "blackBar":
				*c.U = 1
			case "missing":
				c.U = nil
			case "drag":
				c.Op = "drag"
			case "spoof":
				data, _ := json.Marshal(c)
				h, _ := f.control(f.g, append(data[:len(data)-1], []byte(`,"pid":7}`)...))
				if h.(result).Op != "denied" || f.sent != 0 {
					t.Fatal("accepted routing override")
				}
				return
			}
			if f.request(t, c).Op != "denied" || f.sent != 0 {
				t.Fatal("unsafe dispatch", reason)
			}
		})
	}
}
