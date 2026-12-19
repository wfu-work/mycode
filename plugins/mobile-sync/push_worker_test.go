package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	mp "github.com/wfu/mycode/sdk/mobilepush"
	"github.com/wfu/mycode/sdk/mobilepush/dispatch/contract"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

func TestGatewayBusinessDeliveryAndLookup(t *testing.T) {
	center := contract.New(t)
	var gone, disabled atomic.Bool
	at := time.Now().UTC()
	ap := mp.Reference{Kind: mp.Approval, Thread: "thread", Object: "ap", At: at}
	feed := make(chan mp.Feed, 2)
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case mp.Prefix + "feed":
			if r.URL.Query().Get("stream_id") == "" {
				json.NewEncoder(w).Encode(mp.Feed{Stream: "s", Seq: 9})
				return
			}
			select {
			case f := <-feed:
				json.NewEncoder(w).Encode(f)
			case <-r.Context().Done():
			}
		case mp.Prefix + "check":
			q := r.URL.Query()
			if gone.Load() {
				w.WriteHeader(410)
				return
			}
			if q.Get("kind") == mp.Workflow && q.Get("workflow_id") == "wf" {
				when, _ := time.Parse(mp.WorkflowTime, q.Get("object_id"))
				json.NewEncoder(w).Encode(mp.Reference{Kind: mp.Workflow, WorkflowID: "wf", Object: q.Get("object_id"), At: when, Outcome: "succeeded"})
			} else if q.Get("object_id") == "ap" {
				json.NewEncoder(w).Encode(ap)
			} else {
				w.WriteHeader(410)
			}
		default:
			w.WriteHeader(404)
		}
	}))
	defer bridge.Close()
	path := filepath.Join(t.TempDir(), "devices.json")
	gw := newMobileGateway(func(context.Context) (*sidecar.RemoteBridgeEndpoint, error) {
		return &sidecar.RemoteBridgeEndpoint{BaseURL: bridge.URL, Token: "test", DevicesPath: path}, nil
	})
	gw.readPushSettings = func(context.Context, string) (map[string]any, error) {
		c := center.Config
		return map[string]any{"mypush_enabled": !disabled.Load(), "mypush_url": c.ServerURL, "mypush_app_id": c.AppID, "mypush_client_key": c.ClientKey, "mypush_app_secret": c.Secret}, nil
	}
	gw.cfg.ListenAddr = "127.0.0.1:0"
	if err := gw.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer gw.Stop()
	worker := gw.worker
	if worker == nil {
		t.Fatal("no worker")
	}
	defer worker.Close()
	gw.startPushWorker()
	if gw.worker != worker {
		t.Fatal("second worker")
	}
	pair := func(name string) (string, string) {
		d, token, err := gw.auth.ExchangePairingCode(gw.auth.CreatePairingCode(time.Minute), name, name)
		if err != nil {
			t.Fatal(err)
		}
		return d.ID, token
	}
	a, ta := pair("a")
	_, tb := pair("b")
	h := gw.handler
	id := center.Subscribe(t, h, ta, tb)
	feed <- mp.Feed{Stream: "s", Seq: 10, Pending: &[]mp.Reference{ap}}
	if center.Next(t, mp.Approval).Data["notice_id"] != ap.ID(id) {
		t.Fatal("wrong approval")
	}
	notice := "notices/" + ap.ID(id)
	contract.Request(t, h, ta, notice, "", 200)
	contract.Request(t, h, tb, notice, "", 410)
	gone.Store(true)
	contract.Request(t, h, ta, notice, "", 410)
	gone.Store(false)
	now := time.Now().UTC()
	wf := mp.Reference{Kind: mp.Workflow, WorkflowID: "wf", Object: now.Format(mp.WorkflowTime), At: now, Outcome: "succeeded"}
	feed <- mp.Feed{Stream: "s", Seq: 11, Runs: []mp.Reference{wf, wf}}
	if center.Next(t, mp.Workflow).Data["notice_id"] != wf.ID(id) {
		t.Fatal("wrong result")
	}
	contract.Request(t, h, ta, "notices/"+wf.ID(id), "", 200)
	disabled.Store(true)
	contract.Request(t, h, ta, "config", "", 404)
	disabled.Store(false)
	contract.Request(t, h, ta, "config", "", 200)
	if ok, err := gw.auth.RevokeDevice(a); !ok || err != nil {
		t.Fatal(err)
	}
	contract.Request(t, h, ta, notice, "", 401)
}
