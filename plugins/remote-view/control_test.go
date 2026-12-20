package main

import (
	"context"
	"encoding/json"
	"image"
	"testing"
	"time"

	"mycode-plugin-remote-view/internal/capture"
	"mycode-plugin-remote-view/internal/stream"
)

type fixture struct {
	*desktopFixture
	g                           *grant
	permission, trusted, paired bool
	before                      func()
	sent, frames                int
}

func controlFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{desktopFixture: newDesktop(t, nil), permission: true, trusted: true, paired: true}
	f.sharing.trusted = func() bool { return f.trusted }
	f.permitted = func() bool { return f.permission }
	f.sharing.paired = func(_ context.Context, id string) bool { return f.paired && id == "phone" }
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
	f.windows = []capture.Window{{PID: 7, ID: 42, App: "Demo", Title: "Test"}}
	f.open(t, f.catalog(t).Items[1].ID)
	f.g = f.current
	return f
}
func (f *fixture) request(t *testing.T, c command) result {
	t.Helper()
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	header, picture := f.control(f.g, f.g.session, raw)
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
	if !f.request(t, command{Op: "status"}).Allowed {
		t.Fatal("control not automatically available")
	}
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
	f.show(t, "stop")
	if f.request(t, command{Op: "status"}).Allowed {
		t.Fatal("stale panel replay")
	}
}
func TestFailClosed(t *testing.T) {
	for _, reason := range []string{"permission", "accessibility", "unpaired", "expired", "cancel", "revoked", "replacement", "late", "lateUnpair", "lateExpiry", "wrongLease", "blackBar", "missing", "drag", "spoof"} {
		t.Run(reason, func(t *testing.T) {
			f := controlFixture(t)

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
				f.disconnectLocal()
			case "replacement":
				f.end(f.g)
				f.open(t, f.g.source)
			case "late":
				f.before = func() { f.disconnectLocal() }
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
				h, _ := f.control(f.g, f.g.session, append(data[:len(data)-1], []byte(`,"pid":7}`)...))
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

func TestDetailedRefusalsAndDispatchUncertainty(t *testing.T) {
	for _, tc := range []struct {
		err    error
		reason string
	}{
		{capture.ErrCovered, "covered"}, {capture.ErrChanged, "changed"}, {capture.ErrControl, "control"}, {capture.ErrFocus, "focus"},
		{capture.ErrPermission, "permission"}, {capture.ErrTarget, "target"}, {context.DeadlineExceeded, "expired"}, {capture.ErrSuspended, ""},
	} {
		t.Run(tc.err.Error(), func(t *testing.T) {
			f := controlFixture(t)

			c := f.arm(t)
			c.Details = true
			f.press = func(_ context.Context, _ *capture.Frame, _, _ float64, commit func(func() error) error) error {
				if tc.err == capture.ErrCovered || tc.err == capture.ErrChanged || tc.err == capture.ErrSuspended {
					return commit(func() error { return tc.err })
				}
				return tc.err
			}
			got := f.request(t, c)
			op := "denied"
			if tc.err == capture.ErrSuspended {
				op = "unknown"
			}
			if got.Op != op || got.Reason != tc.reason {
				t.Fatal(got)
			}
			if f.request(t, command{Op: "receipt", ID: c.ID}).Op != "unknown" {
				t.Fatal("invented a successful receipt")
			}
			if f.request(t, c).Op != "denied" {
				t.Fatal("reused lease")
			}
		})
	}
	f := controlFixture(t)
	f.permission = false
	r := f.request(t, command{Op: "arm", ID: "legacy"})
	data, _ := json.Marshal(r)
	if string(data) != `{"op":"denied","id":"legacy"}` {
		t.Fatalf("strict v1 decoder: %s", data)
	}
}

func TestReconnectRejectsOldChannelAndCanQueryReceipt(t *testing.T) {
	f := controlFixture(t)

	c := f.arm(t)
	if f.request(t, c).Op != "ack" {
		t.Fatal("dispatch failed")
	}
	f.end(f.g)
	if f.g.ctx.Err() == nil || f.g.lease != nil {
		t.Fatal("left stale state")
	}
	var active stream.Control
	f.answer = func(_ context.Context, _ capture.Window, _ string, _ stream.Network, _ *stream.Monitor, control stream.Control, _ func()) (string, error) {
		active = control
		return "sdp", nil
	}
	if f.send(t, signal{Op: "open", Source: f.g.source}).Status != 200 {
		t.Fatal("could not reopen")
	}
	if f.request(t, command{Op: "status"}).Allowed {
		t.Fatal("old channel allowed")
	}
	for _, id := range []string{c.ID, "different", c.ID} {
		data, _ := json.Marshal(command{Op: "receipt", ID: id})
		header, picture := active(data)
		if (header.(result).Op == "ack") != (id == c.ID) || len(picture) > 0 || f.sent != 1 || f.frames != 2 {
			t.Fatal("unexpected receipt", header)
		}
	}
	f.disconnectLocal()
	header, _ := active([]byte(`{"op":"receipt","id":"unique"}`))
	if header.(result).Op != "denied" {
		t.Fatal("receipt after revocation")
	}
}

func TestDisconnectDuringPressCancelsDispatch(t *testing.T) {
	f := controlFixture(t)

	c := f.arm(t)
	f.before = func() { f.end(f.g) }
	if f.request(t, c).Op != "denied" || f.sent != 0 || f.g.lease != nil {
		t.Fatal("stale press escaped")
	}
}

func TestExtendedInputOptInAndRevocation(t *testing.T) {
	f := controlFixture(t)
	f.perform = func(_ context.Context, _ *capture.Frame, _, _ float64, a capture.Action, commit func(func() error) error) (string, error) {
		if a.Kind != "clipboardRead" {
			t.Fatal("wrong dispatch", a.Kind)
		}
		return "fixture", commit(func() error { f.sent++; return nil })
	}

	query := command{Op: "status", InputV2: true}
	if r := f.request(t, query); !r.Extended || r.Clipboard {
		t.Fatal(r)
	}
	if r := f.request(t, command{Op: "status"}); r.Extended || r.Clipboard || !r.Allowed {
		t.Fatal("legacy status changed", r)
	}
	c := f.arm(t)
	c.Action = &capture.Action{Kind: "clipboardRead"}
	c.InputV2 = true
	if r := f.request(t, c); r.Op != "denied" || f.sent != 0 {
		t.Fatal("read without local grant", r)
	}
	f.show(t, "")
	f.choose(t, "clipboard")
	if r := f.request(t, c); r.Op != "denied" {
		t.Fatal("consumed lease accepted")
	}
	f.mu.Lock()
	f.g.lastArm = time.Time{}
	f.mu.Unlock()
	c = f.arm(t)
	c.Action = &capture.Action{Kind: "clipboardRead"}
	c.InputV2 = true
	if r := f.request(t, c); r.Op != "ack" || r.Text != "fixture" || r.Bytes != 0 {
		t.Fatal("manual clipboard read failed")
	}
	if r := f.request(t, command{Op: "receipt", ID: c.ID}); r.Text != "" || r.Op != "ack" || f.sent != 1 {
		t.Fatal("receipt leaked content or replayed")
	}
	f.disconnectLocal()
	if r := f.request(t, query); r.Allowed || r.Extended || r.Clipboard {
		t.Fatal("revocation incomplete")
	}

	f.open(t, f.catalog(t).Items[1].ID)
	f.g = f.current
	if r := f.request(t, query); !r.Allowed || !r.Extended || r.Clipboard {
		t.Fatal("privileges persisted")
	}
}

func TestRejectUnnegotiatedAction(t *testing.T) {
	f := controlFixture(t)
	f.perform = func(context.Context, *capture.Frame, float64, float64, capture.Action, func(func() error) error) (string, error) {
		t.Fatal("unexpected input")
		return "", nil
	}

	c := f.arm(t)
	c.Action = &capture.Action{Kind: "tap"}
	if r := f.request(t, c); r.Op != "denied" {
		t.Fatal(r)
	}
}

func TestInputRecoveryDoesNotRestoreSensitiveState(t *testing.T) {
	f := controlFixture(t)
	if !f.toggleClipboard(f.g.session) {
		t.Fatal("missing clipboard")
	}
	pending := f.arm(t)
	f.trusted = false
	status := command{Op: "status", InputV2: true}
	if f.request(t, status).Allowed {
		t.Fatal("still allowed")
	}
	f.trusted = true
	if r := f.request(t, status); !r.Extended || r.Clipboard {
		t.Fatal(r)
	}
	if f.request(t, pending).Op != "denied" || f.sent != 0 {
		t.Fatal("restored stale click")
	}
	f.mu.Lock()
	f.g.lastArm = time.Time{}
	f.mu.Unlock()
	f.paired = false
	if f.request(t, command{Op: "arm", ID: "again"}).Op != "denied" || f.request(t, status).Allowed {
		t.Fatal("status restored revoked pairing")
	}
}

func TestConfirmedMouseTapAfterAccessibilityGranted(t *testing.T) {
	f := controlFixture(t)
	f.trusted = false
	if f.request(t, command{Op: "status", InputV2: true}).Allowed {
		t.Fatal("expected read-only access")
	}
	f.trusted = true
	f.show(t, "refresh")
	if !f.request(t, command{Op: "status", InputV2: true}).Extended {
		t.Fatal("missing extended control after granting accessibility")
	}
	f.perform = func(_ context.Context, _ *capture.Frame, u, v float64, a capture.Action, commit func(func() error) error) (string, error) {
		if a.Kind != "tap" || u != .25 || v != .75 {
			t.Fatalf("unexpected selection %v %.2f %.2f", a.Kind, u, v)
		}
		return "", commit(func() error { f.sent++; return nil })
	}
	c := f.arm(t)
	if f.sent != 0 {
		t.Fatal("arming sent a click")
	}
	c.InputV2 = true
	c.Action = &capture.Action{Kind: "tap"}
	*c.U, *c.V = .25, .75
	if r := f.request(t, c); r.Op != "ack" || r.Bytes == 0 || f.sent != 1 {
		t.Fatal("tap missing or not acknowledged", r)
	}
	if r := f.request(t, c); r.Op != "denied" || f.sent != 1 {
		t.Fatal("replayed tap", r)
	}
}

func liveArm() command {
	u, v := .640625, .4
	return command{Op: "arm", ID: "live", InputV2: true, Details: true, U: &u, V: &v}
}

func TestLiveTapGeometryDispatchAndReplay(t *testing.T) {
	f := controlFixture(t)
	r := f.request(t, liveArm())
	if r.Op != "frame" || r.Lease == "" || r.Bytes != 0 || r.Width != 64 || r.Height != 64 || f.sent != 0 || time.Until(f.g.lease.until) > 2*time.Second {
		t.Fatal(r)
	}
	f.perform = func(_ context.Context, _ *capture.Frame, u, v float64, a capture.Action, commit func(func() error) error) (string, error) {
		if a.Kind != "tap" || u != .75 || v != .4 {
			t.Fatal(a, u, v)
		}
		return "", commit(func() error { f.sent++; return nil })
	}
	c := liveArm()
	c.Op, c.ID, c.Lease, *c.U, c.Action = "click", "one", r.Lease, .75, &capture.Action{Kind: "tap"}
	if got := f.request(t, c); got.Op != "ack" || got.Bytes != 0 || f.sent != 1 || f.frames != 1 {
		t.Fatal(got, f.sent, f.frames)
	}
	if got := f.request(t, c); got.Op != "denied" || f.sent != 1 {
		t.Fatal(got)
	}
	if got := f.request(t, command{Op: "receipt", ID: c.ID}); got.Op != "ack" || f.sent != 1 {
		t.Fatal(got)
	}
	f.g.lastArm = time.Now().Add(-500 * time.Millisecond)
	c.Lease = f.request(t, liveArm()).Lease
	if c.Lease == "" || f.request(t, c).Op != "denied" || f.sent != 1 {
		t.Fatal("duplicate id dispatched on new lease")
	}
}

func TestLiveTapRejectsInvalidOrRevokedInput(t *testing.T) {
	for _, change := range []func(*command){
		func(c *command) { c.InputV2 = false }, func(c *command) { c.U = nil },
		func(c *command) { *c.V = 1 }, func(c *command) { *c.U = -.01 },
	} {
		f := controlFixture(t)
		c := liveArm()
		change(&c)
		if r := f.request(t, c); r.Op != "denied" || f.frames != 0 {
			t.Fatal(r)
		}
	}
	for _, revoke := range []func(*fixture){
		func(f *fixture) { f.paired = false }, func(f *fixture) { f.permission = false },
		func(f *fixture) { f.trusted = false }, func(f *fixture) { f.g.lease.until = time.Now() },
		func(f *fixture) { f.before = func() { f.paired = false } },
	} {
		f := controlFixture(t)
		c := liveArm()
		c.Lease = f.request(t, c).Lease
		c.Op, c.ID, *c.U = "click", "one", .75
		revoke(f)
		if r := f.request(t, c); r.Op != "denied" || f.sent != 0 {
			t.Fatal(r)
		}
	}
}

func TestAppAccessDenialDoesNotReportLostFocus(t *testing.T) {
	for _, tt := range []struct {
		err    error
		reason string
	}{{capture.ErrAppAccess, "appAccess"}, {capture.ErrFocus, "focus"}} {
		f := controlFixture(t)
		f.press = func(context.Context, *capture.Frame, float64, float64, func(func() error) error) error { return tt.err }
		c := f.arm(t)
		c.Details = true
		if r := f.request(t, c); r.Op != "denied" || r.Reason != tt.reason || f.g.lease != nil {
			t.Fatal(r)
		}
	}
}
