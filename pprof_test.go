package main

import (
	"net/http"
	"testing"
	"time"
)

func TestNormalizePprofLoopbackAddr(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{in: "", want: ""},
		{in: "   ", want: ""},
		{in: ":6060", want: "127.0.0.1:6060"},
		{in: "127.0.0.1:6060", want: "127.0.0.1:6060"},
		{in: "localhost:6060", want: "localhost:6060"},
		{in: "[::1]:6060", want: "[::1]:6060"},
		{in: "0.0.0.0:6060", wantErr: true},
		{in: "192.168.1.10:6060", wantErr: true},
		{in: "not-a-host-port", wantErr: true},
	}
	for _, tc := range cases {
		got, err := normalizePprofLoopbackAddr(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("normalizePprofLoopbackAddr(%q): expected error, got %q", tc.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("normalizePprofLoopbackAddr(%q): unexpected error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("normalizePprofLoopbackAddr(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestStartPprofServer(t *testing.T) {
	addr, stop, err := startPprofServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("startPprofServer failed: %v", err)
	}
	if addr == "" || stop == nil {
		t.Fatalf("expected non-empty addr and stop func, got addr=%q stopNil=%v", addr, stop == nil)
	}
	defer stop()

	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get("http://" + addr + "/debug/pprof/")
	if err != nil {
		t.Fatalf("GET /debug/pprof/ failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /debug/pprof/ status = %d, want 200", resp.StatusCode)
	}
}
