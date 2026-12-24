package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	kit "github.com/wfu/mycode/sdk/plugin-go/agentkit"
)

func TestRelayCompatibility(t *testing.T) {
	var tries atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			fmt.Fprint(w, `{"data":["alpha",null,{"id":"beta","capabilities":["chat"]},{"id":"gamma","capabilities":{"tools":false}}]}`)
			return
		}
		var req object
		if json.NewDecoder(r.Body).Decode(&req) != nil || req["model"] != "gamma" || req["tools"] != nil {
			t.Error("unexpected request")
		}
		if tries.Add(1) == 1 {
			if req["stream_options"] == nil {
				t.Error("no usage request")
			}
			http.Error(w, "unsupported parameter stream_options", 400)
			return
		}
		if req["stream_options"] != nil {
			t.Error("option still present")
		}
		fmt.Fprint(w, `{"choices":[{"message":{"content":"result"}}]}`)
	}))
	defer srv.Close()
	h := &fakeHost{cfg: object{"base_url": srv.URL}}
	models, err := newAgent(h).ListModels(t.Context(), "", "")
	if err != nil || len(models) != 3 {
		t.Fatalf("mixed catalog: %+v %v", models, err)
	}
	// A fresh sidecar must resolve the exact selected model, including
	// capability information fetched before the last idle shutdown.
	req := kit.RunRequest{Model: models[2].ID, WorktreePath: t.TempDir(), Prompt: "hello"}
	err = newAgent(h).Run(t.Context(), req, func(kit.Event) {}, func(*kit.RunControl) {})
	if err != nil || tries.Load() != 2 {
		t.Fatalf("retry: %v, attempts %d", err, tries.Load())
	}
}

func TestReviewAndCompact(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body object
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("missing request")
		}
		switch calls.Add(1) {
		case 1:
			if len(array(body["tools"])) != 3 {
				t.Error("expected only read tools")
			}
		case 2:
			if body["tools"] != nil || len(array(body["messages"])) != 4 {
				t.Error("expected summary without tools")
			}
		default:
			t.Error("unexpected generation")
		}
		fmt.Fprint(w, `{"choices":[{"message":{"content":"summary"}}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`)
	}))
	defer srv.Close()
	h := &fakeHost{cfg: object{"base_url": srv.URL}}
	a := newAgent(h)
	req := kit.RunRequest{Model: "test", WorktreePath: t.TempDir(), SessionID: "session", Mode: "universal-full"}
	for _, prompt := range []string{"/review README", "/compact tests"} {
		req.Prompt = prompt
		if err := a.Run(t.Context(), req, func(e kit.Event) {
			if e.Usage != nil && e.Usage.CostUSD != 0 {
				t.Error("estimated unknown price")
			}
		}, func(*kit.RunControl) {}); err != nil {
			t.Fatal(err)
		}
	}
	var saved history
	if err := json.Unmarshal(h.kv["sessions"+digest(req.WorktreePath+"|session")], &saved); err != nil || len(saved.Messages) != 2 || saved.Messages[1].Text != "summary" {
		t.Fatalf("summary %v %+v", err, saved)
	}
}

func TestRelayNoRedirectOrErrorEcho(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/leak", http.StatusTemporaryRedirect)
			return
		}
		if r.URL.Path == "/leak" {
			t.Error("followed redirect")
		}
		http.Error(w, "Bearer synthetic-secret", http.StatusUnauthorized)
	}))
	defer srv.Close()
	for _, path := range []string{"redirect", "denied"} {
		_, err := newAgent(nil).request(context.Background(), endpoint{base: srv.URL, key: "synthetic-secret"}, path, nil)
		if err == nil || strings.Contains(err.Error(), "synthetic-secret") {
			t.Errorf("invalid error: %v", err)
		}
	}
}
