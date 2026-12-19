package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wfu/mycode/sdk/mobilepush"
	"github.com/wfu/mycode/sdk/mobilepush/dispatch"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

func TestMyPushGatewayPairScope(t *testing.T) {
	type push struct {
		Target struct {
			Devices []string `json:"device_ids"`
		} `json:"target"`
		Data map[string]string `json:"data"`
	}
	sent := make(chan push, 10)
	center := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg push
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			t.Error(err)
			return
		}
		sent <- msg
		w.Write([]byte(`{"msg_id":"msg_ok","matched_count":1}`))
	}))
	defer center.Close()
	path := filepath.Join(t.TempDir(), "remote-devices.json")
	gw := newMobileGateway(func(context.Context) (*sidecar.RemoteBridgeEndpoint, error) {
		return &sidecar.RemoteBridgeEndpoint{BaseURL: center.URL, DevicesPath: path}, nil
	})
	raw := map[string]any{"mypush_url": center.URL, "mypush_app_id": "app_demo", "mypush_client_key": "mpc_demo", "mypush_app_secret": "mps_demo", "mypush_enabled": true}
	gw.readPushSettings = func(context.Context, string) (map[string]any, error) { return raw, nil }
	h, _, err := gw.ensureBridgeAndHandler(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	pair := func(client string) (string, string) {
		d, key, err := gw.auth.ExchangePairingCode(gw.auth.CreatePairingCode(time.Minute), client, client)
		if err != nil {
			t.Fatal(err)
		}
		return d.ID, key
	}
	request := func(token, endpoint, body string, code int) {
		t.Helper()
		method := "POST"
		if body == "" {
			method = "GET"
		}
		r := httptest.NewRequest(method, "https://host.test"+mobilepush.Prefix+endpoint, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != code || strings.Contains(w.Body.String(), "mps_demo") {
			t.Fatalf("%s unexpected response %d", endpoint, w.Code)
		}
	}
	a, ta := pair("a")
	b, tb := pair("b")
	request("", "config", "", 401)
	request(ta, "config", "", 200)
	request(ta, "bindings", `{"device_id":"dev_phone"}`, 200)
	p := <-sent
	proof, _ := json.Marshal(map[string]string{"binding_id": p.Data["binding_id"], "nonce": p.Data["nonce"]})
	request(tb, "bindings/confirm", string(proof), 409)
	request(ta, "bindings/confirm", string(proof), 200)
	ui, _ := json.Marshal(renderPairedDevicesTab(gw.Status()))
	if !strings.Contains(string(ui), "mypush_test:"+a) || strings.Contains(string(ui), "mypush_test:"+b) || strings.Contains(string(ui), "mpc_demo") {
		t.Fatal("wrong device actions")
	}
	if err := gw.testPush(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	if p := <-sent; len(p.Target.Devices) != 1 || p.Target.Devices[0] != "dev_phone" {
		t.Fatal("wrong target")
	}
	raw["mypush_enabled"] = false
	request(ta, "config", "", 404)
	if gw.testPush(t.Context(), a) == nil {
		t.Fatal("sent while disabled")
	}
	raw["mypush_enabled"] = true
	next, newKey := pair("a")
	request(ta, "config", "", 401)
	request(newKey, "config", "", 200)
	if gw.push.Bound(a) || gw.push.Bound(next) || gw.testPush(t.Context(), a) == nil {
		t.Fatal("re-pair kept old binding")
	}
	request(tb, "bindings", `{"device_id":"dev_other"}`, 200)
	p = <-sent
	proof, _ = json.Marshal(map[string]string{"binding_id": p.Data["binding_id"], "nonce": p.Data["nonce"]})
	request(tb, "bindings/confirm", string(proof), 200)
	if ok, err := gw.RevokeDevice(b); err != nil || !ok || gw.push.Bound(b) {
		t.Fatal("revoke failed")
	}
	request(tb, "config", "", 401)
	if gw.testPush(t.Context(), b) == nil || len(sent) > 0 {
		t.Fatal("unexpected post-revoke test")
	}
}

func TestMyPushTrustedTransport(t *testing.T) {
	r := httptest.NewRequest("GET", "http://host.test"+mobilepush.Prefix+"config", nil)
	r.Header.Set("X-Forwarded-Proto", "https")
	if dispatch.Trusted(r) {
		t.Fatal("accepted insecure LAN")
	}
	for _, tc := range []struct {
		url     string
		trusted bool
	}{{"https://relay.example", true}, {"http://relay.example", false}} {
		dispatch.TunnelHandler(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			if dispatch.Trusted(r) != tc.trusted {
				t.Error("wrong relay policy")
			}
		}), tc.url).ServeHTTP(httptest.NewRecorder(), r)
	}
}
