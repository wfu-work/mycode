package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	kit "github.com/wfu/mycode/sdk/plugin-go/agentkit"
)

func TestRememberUnsupportedUsageField(t *testing.T) {
	var attempts, rejected atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			fmt.Fprint(w, `{"data":[{"id":"test"}]}`)
			return
		}
		var body object
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["model"] != "test" {
			t.Error("missing request or wrong model")
		}
		attempts.Add(1)
		if body["stream_options"] != nil {
			rejected.Add(1)
			http.Error(w, "unsupported parameter stream_options", http.StatusBadRequest)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}))
	defer srv.Close()
	host := &fakeHost{cfg: object{"base_url": srv.URL}}
	a := newAgent(host)
	req := kit.RunRequest{Model: "test", WorktreePath: t.TempDir(), SessionID: "session"}
	for _, prompt := range []string{"first", "second"} {
		req.Prompt = prompt
		if err := a.Run(t.Context(), req, func(kit.Event) {}, func(*kit.RunControl) {}); err != nil {
			t.Fatal(err)
		}
	}
	if attempts.Load() != 3 || rejected.Load() != 1 {
		t.Fatalf("two successful turns made %d POSTs, %d rejected; wanted 3 POSTs, 1 rejected", attempts.Load(), rejected.Load())
	}
}

func TestUsageCacheIsolationAndExpiry(t *testing.T) {
	a := newAgent(nil)
	e := endpoint{route: "service-1", key: "token", protocol: chat}
	key := usageKey{e.cacheKey(), "a"}
	a.rememberNoStreamUsage(key)
	if !a.omitStreamUsage(key) || a.omitStreamUsage(usageKey{e.cacheKey(), "b"}) {
		t.Fatal("usage cache must be scoped to the exact model")
	}
	for _, other := range []endpoint{
		{route: "service-2", key: "token", protocol: chat},
		{route: e.route, key: "changed", protocol: chat},
		{route: e.route, key: e.key, protocol: responses},
	} {
		if a.omitStreamUsage(usageKey{other.cacheKey(), "a"}) {
			t.Fatal("cache leaked across services")
		}
	}
	a.noStreamUsage[key] = time.Now().Add(-time.Second)
	if a.omitStreamUsage(key) {
		t.Fatal("expired cache disabled probing")
	}
}

func TestStreamOptionsRejection(t *testing.T) {
	for hint, want := range map[string]bool{
		`{"error":{"code":"unsupported_parameter","param":"stream_options"}}`:            true,
		`{"error":{"message":"Unrecognized request argument supplied: stream_options"}}`: true,
		`{"error":{"message":"Unknown parameter: 'stream_options'"}}`:                    true,
		"stream_options is not supported":                                                true,
		"does not support parameters: ['stream_options']":                                true,
		"unsupported value for stream_options":                                           false,
		"unsupported parameter stream_options.include_usage":                             false,
		"stream_options only supports boolean values":                                    false,
		`{"error":{"param":"tools","message":"unsupported parameter stream_options"}}`:   false,
		"unknown model, request includes stream_options":                                 false,
	} {
		if rejectsStreamOptions([]byte(hint)) != want {
			t.Errorf("wrong classification: %s", hint)
		}
	}
}

func TestFailedFallbackDoesNotPoisonCache(t *testing.T) {
	for _, status := range []int{400, 401, 422, 429, 500} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var posts atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				posts.Add(1)
				var body object
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				if body["stream_options"] != nil {
					http.Error(w, "unsupported parameter stream_options", status)
					return
				}
				fmt.Fprint(w, `{"choices":[]}`)
			}))
			defer srv.Close()
			a := newAgent(nil)
			e := endpoint{base: srv.URL, route: "service", protocol: chat}
			for range 2 {
				if _, _, err := a.complete(t.Context(), e, turn{Model: "a"}, func(string) {}); err == nil {
					t.Fatal("expected error")
				}
			}
			want := int32(2)
			if status == 400 || status == 422 {
				want = 4
			}
			if posts.Load() != want || len(a.noStreamUsage) > 0 {
				t.Fatalf("%d attempts, %d learned", posts.Load(), len(a.noStreamUsage))
			}
		})
	}
}

func TestUsageVerificationIsLocalToConfiguredService(t *testing.T) {
	host := &fakeHost{cfg: object{"base_url": "https://example.com", "base_url_2": "https://example.com", "api_key": "one"}}
	a := newAgent(host)
	es, err := a.endpoints(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	key := usageKey{es[0].cacheKey(), "test"}
	a.rememberNoStreamUsage(key)
	got, err := a.usageStatus(t.Context(), "")
	if err != nil || len(got) != 1 || got[0].Model != "test" || time.Since(got[0].Verified) > time.Minute {
		t.Fatal("missing fallback result", got, err)
	}
	if other, err := a.usageStatus(t.Context(), "_2"); err != nil || len(other) != 0 {
		t.Fatal("status leaked across services", other, err)
	}
	a.resetCompatibility()
	if a.omitStreamUsage(key) {
		t.Fatal("manual refresh should re-probe")
	}
}

func TestPartialOutputNeverTriggersCompatibilityRetry(t *testing.T) {
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		posts.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n")
		fmt.Fprint(w, "data: {\"error\":{\"message\":\"unsupported parameter stream_options\"}}\n\n")
	}))
	defer srv.Close()
	a := newAgent(nil)
	e := endpoint{base: srv.URL, route: "service", protocol: chat}
	var output string
	_, _, err := a.complete(t.Context(), e, turn{Model: "a"}, func(chunk string) { output += chunk })
	if err == nil || output != "partial" || posts.Load() != 1 || len(a.noStreamUsage) != 0 {
		t.Fatalf("unexpected stream result: %q, %d attempts, %v", output, posts.Load(), err)
	}
}

func TestLearnedFallbackOnlyAppliesToMatchingModel(t *testing.T) {
	var requests []string
	var lock sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body object
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		model := text(body["model"])
		include := body["stream_options"] != nil
		lock.Lock()
		requests = append(requests, fmt.Sprintf("%s/%t", model, include))
		lock.Unlock()
		if model == "a" && include {
			http.Error(w, "unsupported parameter stream_options", 422)
			return
		}
		fmt.Fprint(w, "{\"choices\":[{\"message\":{\"content\":\"ok\"}}]}")
	}))
	defer srv.Close()
	a := newAgent(nil)
	e := endpoint{base: srv.URL, route: "service", protocol: chat}
	for _, model := range []string{"a", "b", "a"} {
		if _, _, err := a.complete(t.Context(), e, turn{Model: model}, func(string) {}); err != nil {
			t.Fatal(err)
		}
	}
	lock.Lock()
	defer lock.Unlock()
	if got := fmt.Sprint(requests); got != "[a/true a/false b/true a/false]" {
		t.Fatal(got)
	}
}
