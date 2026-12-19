// Package contract provides the same black-box protocol checks to each host.
package contract

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	mp "github.com/wfu/mycode/sdk/mobilepush"
	"github.com/wfu/mycode/sdk/mobilepush/dispatch"
)

type Message struct {
	Type   string            `json:"event_type"`
	Data   map[string]string `json:"data"`
	Target struct {
		Devices []string `json:"device_ids"`
	} `json:"target"`
}
type Center struct {
	Config mp.Config
	sent   chan Message
}

func New(t *testing.T) *Center {
	t.Helper()
	c := &Center{sent: make(chan Message, 16)}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m Message
		if json.NewDecoder(r.Body).Decode(&m) != nil || len(m.Target.Devices) != 1 || m.Target.Devices[0] != "dev_phone" {
			t.Error("unexpected MyPush target")
			w.WriteHeader(400)
			return
		}
		c.sent <- m
		w.Write([]byte(`{"msg_id":"msg_test","matched_count":1}`))
	}))
	t.Cleanup(s.Close)
	c.Config = mp.Config{ServerURL: s.URL, AppID: "app_test", ClientKey: "mpc_test", Secret: "mps_test"}
	return c
}
func (c *Center) Next(t *testing.T, kind string) Message {
	t.Helper()
	select {
	case m := <-c.sent:
		if m.Type != kind {
			t.Fatalf("got %s, want %s", m.Type, kind)
		}
		return m
	case <-time.After(5 * time.Second):
		t.Fatalf("no %s", kind)
	}
	return Message{}
}
func Request(t *testing.T, h http.Handler, token, path, body string, want int) string {
	t.Helper()
	method := "GET"
	if body != "" {
		method = "POST"
	}
	if path == "bindings/current" {
		method = "DELETE"
	}
	r := httptest.NewRequest(method, "https://lan.test"+mp.Prefix+path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != want || strings.Contains(w.Body.String(), "mps_test") {
		t.Fatalf("%s got %d, want %d or exposed secret", path, w.Code, want)
	}
	return w.Body.String()
}

// Subscribe crosses LAN and relay boundaries using the same two pairings.
func (c *Center) Subscribe(t *testing.T, h http.Handler, a, b string) string {
	t.Helper()
	relay := dispatch.TunnelHandler(h, "https://relay.test")
	Request(t, h, "", "config", "", 401)
	Request(t, dispatch.TunnelHandler(h, "http://relay.test"), a, "config", "", 403)
	Request(t, h, a, "feed", "", 400)
	if !strings.Contains(Request(t, h, a, "config", "", 200), `"workflows":true`) {
		t.Fatal("capability missing")
	}
	response := Request(t, relay, a, "bindings", `{"device_id":"dev_phone"}`, 200)
	proof := c.Next(t, mp.Challenge).Data
	if proof["nonce"] == "" || strings.Contains(response, proof["nonce"]) {
		t.Fatal("invalid challenge")
	}
	id := proof["binding_id"]
	confirm := `{"binding_id":"` + id + `","nonce":"` + proof["nonce"] + `"}`
	Request(t, relay, b, "bindings/confirm", confirm, 409)
	Request(t, h, a, "bindings/confirm", confirm, 200)
	Request(t, relay, a, "bindings/confirm", confirm, 409)
	prefs := `{"binding_id":"` + id + `","preferences":{"approvals":true,"finished":false,"failures":true,"workflows":true}}`
	Request(t, h, b, "bindings/preferences", prefs, 409)
	Request(t, relay, a, "bindings/preferences", prefs, 200)
	Request(t, h, a, "bindings/preferences", prefs, 200)
	return id
}
