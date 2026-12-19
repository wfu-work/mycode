package remote

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	mp "github.com/wfu/mycode/sdk/mobilepush"
	"github.com/wfu/mycode/sdk/mobilepush/dispatch"
	"github.com/wfu/mycode/sdk/mobilepush/dispatch/contract"
	"mycode/internal/agent"
	"mycode/internal/core/workflow"
)

func TestHeadlessPushWorkflow(t *testing.T) {
	runner := make(workflowRunner, 2)
	s, engine, ephemeral := workflowServer(t, runner)
	s.auth.path = filepath.Join(t.TempDir(), "devices.json")
	a, ta := pairedWorkflowDevice(t, s, "android")
	_, tb := pairedWorkflowDevice(t, s, "other")
	contract.Request(t, s, ta, "config", "", 404)
	center := contract.New(t)
	if err := s.enableMobilePush(center.Config); err != nil {
		t.Fatal(err)
	}
	defer s.push.worker.Close()
	contract.Request(t, s, ephemeral, "config", "", 401)
	id := center.Subscribe(t, s, ta, tb)
	if err := s.auth.UpdatePushTokens(a.ID, "apple", "live"); err != nil {
		t.Fatal(err)
	}
	res := workflowCall(s, tb, "POST", "", workflowInput)
	var wf workflow.Snapshot
	if res.Code != 202 || json.Unmarshal(res.Body.Bytes(), &wf) != nil {
		t.Fatal("start workflow")
	}
	var previous string
	for _, status := range []string{"failed", "succeeded"} {
		if previous != "" {
			if workflowCall(s, tb, "POST", "/"+wf.ID+"/resume", "").Code != 202 {
				t.Fatal("resume")
			}
			contract.Request(t, s, ta, "notices/"+previous, "", 410)
		}
		turn := runner.next(t)
		if status == "failed" {
			turn.emit(agent.Event{Kind: agent.EventError, Err: "private diagnostic"})
		}
		turn.emit(agent.Event{Kind: agent.EventDone})
		msg := center.Next(t, mp.Workflow)
		snap, err := engine.Workflows().Get(wf.ID)
		if err != nil {
			t.Fatal(err)
		}
		ref := mp.Reference{Kind: mp.Workflow, WorkflowID: wf.ID, Object: snap.FinishedAt.UTC().Format(mp.WorkflowTime)}
		key := msg.Data["notice_id"]
		if key != ref.ID(id) || key == previous || msg.Data["outcome"] != status || msg.Data["workflow_id"] != "" {
			t.Fatal("terminal identity or privacy")
		}
		previous = key
		raw := contract.Request(t, s, ta, "notices/"+key, "", 200)
		if !strings.Contains(raw, wf.ID) || strings.Contains(raw, "private") {
			t.Fatal("resolution")
		}
		contract.Request(t, s, tb, "notices/"+key, "", 410)
	}
	contract.Request(t, s, ta, "bindings/current", "", 200)
	contract.Request(t, s, ta, "notices/"+previous, "", 410)
	if d, err := s.auth.Authenticate(ta); err != nil || d.APNSDeviceToken != "apple" || d.LiveActivityPushToken != "live" {
		t.Fatal("apple settings lost")
	}
}

func TestHeadlessPushTLSRelayAndRePair(t *testing.T) {
	s, _, _ := workflowServer(t, stubRunner{})
	s.auth.path = filepath.Join(t.TempDir(), "devices.json")
	pair := func() (string, string) {
		d, tok, err := s.auth.ExchangePairingCodeForClient(s.auth.CreatePairingCode(time.Minute), "android", "client")
		if err != nil {
			t.Fatal(err)
		}
		return d.ID, tok
	}
	id, token := pair()
	_, tb := pairedWorkflowDevice(t, s, "b")
	center := contract.New(t)
	if err := s.enableMobilePush(center.Config); err != nil {
		t.Fatal(err)
	}
	defer s.push.worker.Close()
	bind := center.Subscribe(t, s, token, tb)
	relay := NewRelayServer(RelayServerOptions{Secret: "test-secret-42"})
	defer relay.Close()
	ts := httptest.NewTLSServer(relay)
	defer ts.Close()
	ch := make(chan RelayStatus, 16)
	tunnel, err := NewRelayTunnel(RelayTunnelConfig{RelayURL: ts.URL, Secret: "test-secret-42", HostID: "host-push-test", HostName: "Test", Handler: dispatch.TunnelHandler(s, ts.URL), TLSConfig: ts.Client().Transport.(*http.Transport).TLSClientConfig.Clone(), OnStatus: func(st RelayStatus) { ch <- st }})
	if err != nil {
		t.Fatal(err)
	}
	tunnel.Start(t.Context())
	defer tunnel.Stop()
	st := waitForRelayState(t, ch, RelayConnected, 5*time.Second)
	get := func(want int) {
		req, _ := http.NewRequest("GET", st.PublicURL+mp.Prefix+"config", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		if res.StatusCode != want || (want == 200 && !strings.Contains(string(raw), bind)) {
			t.Fatalf("relay status %d", res.StatusCode)
		}
	}
	get(200)
	_, fresh := pair()
	get(401)
	if s.push.service.Bound(id) {
		t.Fatal("old binding retained")
	}
	contract.Request(t, s, fresh, "config", "", 200)
}

func TestHeadlessPushConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "push.json")
	for _, p := range []struct {
		url   string
		valid bool
	}{{"https://push.test/", true}, {"http://push.test", false}} {
		if err := os.WriteFile(path, []byte(`{"server_url":"`+p.url+`","app_id":"app_test","app_secret":"mps_test","client_key":"mpc_test"}`), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := loadPushConfig(path)
		if (err == nil) != p.valid || cfg.Valid() != p.valid {
			t.Fatal("config validation", err)
		}
	}
}
