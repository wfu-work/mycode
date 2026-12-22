package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

// Optional local integration check. Use a disposable profile and synthetic
// HTTP documents, never an existing user's CDP endpoint or browser tabs.
func TestBrowserActivityLoopback(t *testing.T) {
	if os.Getenv("MYCODE_TEST_BROWSER_ACTIVITY") != "1" {
		t.Skip("requires an installed Chromium browser")
	}
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/form" {
			fmt.Fprint(w, `<input type=password>`)
			return
		}
		fmt.Fprint(w, `<!doctype html><title>Sample</title><style>body {margin:0;min-height:300vh;background:linear-gradient(#153548,#409e78)} button{margin:36px;padding:20px;font:24px sans-serif}</style><button onclick="this.textContent='Changed'">Click here</button>`)
	}))
	defer fixture.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	e := newTestEngine(t)
	e.headless = newManagedHeadless()
	defer e.headless.Stop()
	if _, err := e.headless.Start(ctx, e.client); err != nil {
		t.Fatal(err)
	}
	e.applyConfig(map[string]any{"mode": "headless", "allowed_origins": fixture.URL})
	var tab, previous string
	for _, action := range []string{"open", "snapshot", "click", "scroll", "navigate"} {
		page := fixture.URL
		if action == "navigate" {
			page += "/form"
		}
		reply, err := e.activity(ctx, map[string]any{"action": action, "tab_id": tab, "url": page, "index": 1, "delta_y": 435, "capture": true})
		if err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		if action == "open" {
			tab = reply.TabID
		}
		if tab == "" || reply.TabID != tab {
			t.Fatal("session switched tabs")
		}
		if action == "navigate" {
			if !reply.Paused || reply.Image != "" {
				t.Fatal("did not pause on password form")
			}
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(reply.Image)
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(raw))
		if err != nil || cfg.Width < 1 {
			t.Fatalf("%s frame: %v, paused: %v", action, err, reply.Paused)
		}
		if (action == "click" || action == "scroll") && previous == reply.Image {
			t.Fatalf("stale frame after %s", action)
		}
		previous = reply.Image
	}
}
