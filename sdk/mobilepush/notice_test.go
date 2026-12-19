package mobilepush

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/wfu-work/mypush-sdk/go/mypush"
)

func TestNoticeContractAndRevocation(t *testing.T) {
	s, sent := fixture(t)
	now := time.Now()
	s.now = func() time.Time { return now }
	s.bindings["pair"] = Binding{ID: "bind_A", Device: "dev_A", Center: s.config.centerID()}
	r := Reference{Kind: Finished, Thread: "会话/🍵", Object: "r1", Message: "private", Outcome: "succeeded", At: now}
	if r.ID("bind_A") != "0e393d47b12540fe976932b8412fba6d004895e5ed740c266513ff858dedce13" || r.ID("bind_A") == r.ID("bind_B") {
		t.Fatal("notice vector")
	}
	push := func(rev int) Delivery { return s.Deliver(t.Context(), "pair", "bind_A", r, rev) }
	if len(s.Subscribers()) != 0 || push(1).Err != Unbound {
		t.Fatal("legacy binding opted in")
	}
	prefs := Preferences{Approvals: true, Questions: true, Finished: true}
	if s.Subscribe("pair", "old", prefs) != Unbound || s.Subscribe("pair", "bind_A", prefs) != nil {
		t.Fatal("subscription scope")
	}
	if d := push(1); d.Err != nil {
		t.Fatal(d)
	}
	req := <-sent
	raw, _ := json.Marshal(req)
	if strings.Contains(string(raw), "会话") || strings.Contains(string(raw), "private") || req.EventID != "a37b5fb63486e74ca131fdcc3d06f8c4bd458f9cb3df6260a1072e7145d85623" || req.Priority != mypush.PriorityNormal || req.TTLSec != 7200 || req.Data["op"] != "show" {
		t.Fatal("wire contract")
	}
	now = now.Add(time.Second)
	if push(1).Err != nil || (<-sent).EventID != req.EventID {
		t.Fatal("retry identity")
	}
	for _, outcome := range []string{"cancelled", "failed", "interrupted", "unknown"} {
		r.Outcome = outcome
		if push(1).Err != Unbound {
			t.Fatal(outcome)
		}
	}
	r = Reference{Kind: Question, Thread: "t", Object: "private", Message: "private", At: now.Add(-time.Minute)}
	if push(1).Err != nil || push(2).Err != nil {
		t.Fatal("pending question before subscription")
	}
	show, cancel := <-sent, <-sent
	body, _ := json.Marshal(show)
	if show.EventType != Question || show.Data["notice_id"] != cancel.Data["notice_id"] || cancel.Data["op"] != "cancel" || show.TTLSec != 1740 || strings.Contains(string(body), "private") {
		t.Fatal("question privacy or TTL")
	}
	r = Reference{Kind: Approval, Thread: "t", Object: "a", At: now}
	if push(1).Err != nil || push(2).Err != nil {
		t.Fatal("approval")
	}
	a, b := <-sent, <-sent
	if a.Data["notice_id"] != b.Data["notice_id"] || a.EventID == b.EventID || b.Data["op"] != "cancel" || a.TTLSec != 1800 || a.Priority != mypush.PriorityHigh {
		t.Fatal("revision")
	}
	now = now.Add(30 * time.Minute)
	if push(1).Err != Expired {
		t.Fatal("expired")
	}
	if s.Forget("pair") != nil || push(2).Err != Unbound || len(sent) > 0 {
		t.Fatal("revoked")
	}
}

func TestPushRetryPolicy(t *testing.T) {
	for _, code := range []int{400, 401, 403, 408, 429, 500, 503} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			count := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				count++
				w.Header().Set("Retry-After", "42")
				w.WriteHeader(code)
				w.Write([]byte(`{"code":"test"}`))
			}))
			defer srv.Close()
			s, _ := Open("")
			s.Configure(Config{ServerURL: srv.URL, AppID: "app_a", ClientKey: "mpc_c", Secret: "mps_s"})
			s.bindings["a"] = Binding{ID: "id", Device: "dev_A", Center: s.config.centerID(), Since: 1, Preferences: Preferences{Failures: true}}
			d := s.Deliver(t.Context(), "a", "id", Reference{Kind: Finished, Thread: "t", Object: "r", At: time.Now(), Outcome: "failed"}, 1)
			if d.Err == nil || d.Retry != (code == 408 || code == 429 || code >= 500) || d.After != 42*time.Second || count != 1 {
				t.Fatalf("unexpected retry %+v count=%d", d, count)
			}
		})
	}
}

func TestUnsafeRecipientPausesBusinessDelivery(t *testing.T) {
	s, sent := fixture(t)
	for _, device := range []string{"dev_extra", "dev_route"} {
		cfg := s.config
		s.Configure(Config{})
		s.Configure(cfg)
		b := Binding{ID: "bind", Device: device, Center: cfg.centerID(), Since: 1, Preferences: Preferences{Approvals: true}}
		s.bindings["pair"] = b
		r := Reference{Kind: Approval, Thread: "t", Object: "ap", At: time.Now()}
		if s.Deliver(t.Context(), "pair", "bind", r, 1).Err != Unmatched {
			t.Fatal("unsafe recipient accepted")
		}
		<-sent
		b.Device = "dev_A"
		s.bindings["pair"] = b
		if d := s.Deliver(t.Context(), "pair", "bind", r, 1); d.Err != Unmatched || !d.Retry || len(sent) > 0 {
			t.Fatal("delivery not paused")
		}
	}
}

func TestWorkflowWireContract(t *testing.T) {
	s, sent := fixture(t)
	now := time.Date(2026, 1, 1, 0, 0, 2, 10_000_000, time.UTC)
	s.now = func() time.Time { return now }
	s.bindings["p"] = Binding{ID: "bind_A", Device: "dev_phone", Center: s.config.centerID(), Since: now.UnixNano(), Preferences: Preferences{Finished: true, Failures: true}}
	r := Reference{Kind: Workflow, WorkflowID: "wf-1", Object: now.Format(WorkflowTime), At: now, Outcome: "failed"}
	if r.ID("bind_A") != "cbad5959f08955baa76c97af4b47eaed24406cf2fb5f2a4077a3871dd7f2080e" {
		t.Fatal("inconsistent workflow timestamp")
	}
	deliver := func() error { return s.Deliver(t.Context(), "p", "bind_A", r, 1).Err }
	if deliver() != Unbound {
		t.Fatal("stage B binding opted in")
	}
	if err := s.Subscribe("p", "bind_A", Preferences{Workflows: true}); err != nil {
		t.Fatal(err)
	}
	if err := deliver(); err != nil {
		t.Fatal(err)
	}
	req := <-sent
	raw, _ := json.Marshal(req)
	if req.Priority != mypush.PriorityHigh || req.TTLSec != 21600 || req.Data["outcome"] != "failed" || strings.Contains(string(raw), "wf-1") || strings.Contains(string(raw), r.Object) {
		t.Fatal("result privacy, priority or expiry")
	}
	r.Outcome = "cancelled"
	if deliver() != Unbound {
		t.Fatal("cancel noisy")
	}
	r.Outcome = "succeeded"
	now = now.Add(6 * time.Hour)
	if deliver() != Expired {
		t.Fatal("stale result")
	}
}
