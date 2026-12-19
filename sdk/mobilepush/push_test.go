package mobilepush

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wfu-work/mypush-sdk/go/mypush"
)

func fixture(t *testing.T) (*Service, chan mypush.PushRequest) {
	t.Helper()
	sent := make(chan mypush.PushRequest, 16)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			json.NewEncoder(w).Encode(mypush.DeliveryPage{Deliveries: []mypush.Delivery{{DeviceID: "dev_A", MsgID: "msg_A", Status: "acked"}}})
			return
		}
		var req mypush.PushRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		target := req.Target
		if len(target.DeviceIDs) != 1 || target.Broadcast || len(target.Tags) != 0 || len(target.Aliases) != 0 || !validDevice(target.DeviceIDs[0]) {
			t.Error("unsafe target")
			w.WriteHeader(400)
			return
		}
		sent <- req
		resp := mypush.PushResponse{MatchedCount: 1, MsgID: "msg_A"}
		switch target.DeviceIDs[0] {
		case "dev_missing":
			resp.MatchedCount = 0
		case "dev_extra":
			resp.MatchedCount = 2
		case "dev_route":
			resp.WebhookCount = 1
		}
		json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(server.Close)
	svc, err := Open(filepath.Join(t.TempDir(), "bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	svc.Configure(Config{ServerURL: server.URL, AppID: "app_demo", ClientKey: "mpc_pilot", Secret: "mps_pilot"})
	return svc, sent
}

func TestBindTestReopenAndRemove(t *testing.T) {
	s, sent := fixture(t)
	call := func(pair, method, path, body string, code int) map[string]any {
		t.Helper()
		r := httptest.NewRequest(method, Prefix+path, strings.NewReader(body))
		w := httptest.NewRecorder()
		s.Handle(w, r, pair)
		if w.Code != code || strings.Contains(w.Body.String(), "mps_") || strings.Contains(w.Body.String(), "nonce") || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s: unexpected response %d", method, path, w.Code)
		}
		var data map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil {
			t.Fatal(err)
		}
		return data
	}
	if cfg := call("a", "GET", "config", "", 200); cfg["version"] != float64(1) || cfg["client_key"] != "mpc_pilot" {
		t.Fatal("missing receiver config")
	}
	for _, body := range []string{"{}", `{"device_id":""}`, `{"device_id":"dev_A","pair":"b"}`, `{"device_id":"dev_A"}` + strings.Repeat(" ", 4096) + "{}"} {
		call("a", "POST", "bindings", body, 400)
	}
	call("a", "POST", "test", `{"binding_id":"guess"}`, 409)
	if len(sent) != 0 {
		t.Fatal("unverified device contacted")
	}
	id := call("a", "POST", "bindings", `{"device_id":"dev_A"}`, 200)["binding_id"].(string)
	req := <-sent
	if req.Target.DeviceIDs[0] != "dev_A" || req.EventType != Challenge || req.Data["nonce"] == "" || req.Data["binding_id"] != id || req.TTLSec > 90 || req.TTLSec < 1 {
		t.Fatal("invalid challenge")
	}
	call("a", "POST", "bindings", `{"device_id":"dev_A"}`, 429)
	proof := `{"binding_id":"` + id + `","nonce":"` + req.Data["nonce"] + `"}`
	call("b", "POST", "bindings/confirm", proof, 409)
	call("a", "POST", "bindings/confirm", proof, 200)
	call("a", "POST", "bindings/confirm", proof, 409)
	disk, err := os.ReadFile(s.path)
	if err != nil || strings.Contains(string(disk), "mpc_") || strings.Contains(string(disk), "mps_") || strings.Contains(string(disk), req.Data["nonce"]) {
		t.Fatal("invalid persisted binding")
	}
	cfg := s.config
	s, err = Open(s.path)
	if err != nil {
		t.Fatal(err)
	}
	s.Configure(cfg)
	if !s.Bound("a") || s.Bound("b") {
		t.Fatal("binding lost after restart")
	}
	body := `{"binding_id":"` + id + `"}`
	call("b", "POST", "test", body, 409)
	call("a", "POST", "test", "{}", 400)
	call("a", "POST", "test", body, 200)
	msg := <-sent
	if msg.EventID == req.EventID || msg.EventType != Test || msg.Target.DeviceIDs[0] != "dev_A" || msg.Data["nonce"] != "" {
		t.Fatal("unexpected test payload")
	}
	call("a", "POST", "test", body, 429)
	call("b", "GET", "test", "", 409)
	if call("a", "GET", "test", "", 200)["status"] != "acked" {
		t.Fatal("ACK missing")
	}
	changed := cfg
	changed.ClientKey = "mpc_other"
	s.Configure(changed)
	if s.Bound("a") {
		t.Fatal("carried over other center binding")
	}
	s.Configure(Config{})
	call("a", "GET", "config", "", 404)
	for range 2 {
		call("a", "DELETE", "bindings/current", "", 200)
	}
	s.Configure(cfg)
	call("a", "POST", "test", body, 409)
	if len(sent) != 0 {
		t.Fatal("unexpected push")
	}
}

func TestChallengeExpiryReplacementAndBadProof(t *testing.T) {
	s, sent := fixture(t)
	now := time.Unix(1234567, 0)
	s.now = func() time.Time { return now }
	begin := func() (string, string) {
		b, err := s.begin(t.Context(), "pair", "dev_A")
		if err != nil {
			t.Fatal(err)
		}
		return b.ID, (<-sent).Data["nonce"]
	}
	id, p := begin()
	now = now.Add(90 * time.Second)
	if s.confirm("pair", id, p) != Expired {
		t.Fatal("accepted expired proof")
	}
	id, p = begin()
	now = now.Add(6 * time.Second)
	id2, p2 := begin()
	if s.confirm("pair", id, p) != Expired || s.confirm("pair", id2, "bad") != Expired || s.confirm("pair", id2, p2) != Expired {
		t.Fatal("invalid challenge accepted")
	}
	now = now.Add(6 * time.Second)
	id, p = begin()
	if s.Forget("pair") != nil || s.confirm("pair", id, p) != Expired || s.Bound("pair") {
		t.Fatal("removed proof active")
	}
}

func TestUnexpectedRecipients(t *testing.T) {
	s, _ := fixture(t)
	for _, id := range []string{"dev_missing", "dev_extra", "dev_route"} {
		if _, err := s.begin(t.Context(), id, id); err != Unmatched || s.Bound(id) {
			t.Fatalf("invalid result for %s: %v", id, err)
		}
	}
	for _, url := range []string{"http://push.example", "https://user@push.example", "https://push.example?q=1", "https://push.example/#foo"} {
		cfg := s.config
		cfg.ServerURL = url
		if cfg.Valid() {
			t.Errorf("invalid URL accepted %s", url)
		}
	}
}
