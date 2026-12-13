package remote

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
)

// Synthetic `tailscale status --json` payload trimmed to the fields MyCode reads.
const syntheticTailscaleStatusJSON = `{
  "Version": "1.80.0",
  "BackendState": "Running",
  "Self": {
    "HostName": "devbox",
    "DNSName": "devbox.example-tailnet.ts.net.",
    "TailscaleIPs": ["100.101.102.103", "fd7a:115c:a1e0::1"],
    "Online": true
  },
  "MagicDNSSuffix": "example-tailnet.ts.net"
}`

const syntheticServeStatusJSON = `{
  "TCP": {"443": {"HTTPS": true}},
  "Web": {
    "devbox.example-tailnet.ts.net:443": {
      "Handlers": {"/": {"Proxy": "http://127.0.0.1:8420"}}
    }
  }
}`

func TestParseTailscaleStatusRunning(t *testing.T) {
	st, err := ParseTailscaleStatus([]byte(syntheticTailscaleStatusJSON))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !st.Available {
		t.Fatalf("expected Available=true for BackendState=Running")
	}
	if st.DNSName != "devbox.example-tailnet.ts.net" {
		t.Fatalf("expected trailing dot trimmed DNS name, got %q", st.DNSName)
	}
	if st.IPv4 != "100.101.102.103" {
		t.Fatalf("expected IPv4 100.101.102.103, got %q", st.IPv4)
	}
}

func TestParseTailscaleStatusNotRunning(t *testing.T) {
	for _, state := range []string{"Stopped", "NeedsLogin", "Starting", ""} {
		raw := strings.Replace(syntheticTailscaleStatusJSON, `"Running"`, `"`+state+`"`, 1)
		st, err := ParseTailscaleStatus([]byte(raw))
		if err != nil {
			t.Fatalf("parse %q: %v", state, err)
		}
		if st.Available {
			t.Fatalf("expected Available=false for BackendState=%q", state)
		}
	}
	if _, err := ParseTailscaleStatus([]byte("not json")); err == nil {
		t.Fatalf("expected error for invalid JSON")
	}
}

func TestParseServeURLMatchesLocalProxyPort(t *testing.T) {
	if got := ParseServeURL([]byte(syntheticServeStatusJSON), "8420"); got != "https://devbox.example-tailnet.ts.net" {
		t.Fatalf("expected https serve URL without :443, got %q", got)
	}
	// A different backend port must not be advertised as MyCode's URL.
	if got := ParseServeURL([]byte(syntheticServeStatusJSON), "9999"); got != "" {
		t.Fatalf("expected no match for other port, got %q", got)
	}
	nonDefault := strings.Replace(syntheticServeStatusJSON, ":443", ":8443", 1)
	nonDefault = strings.Replace(nonDefault, "http://127.0.0.1:8420", "http://localhost:8420", 1)
	if got := ParseServeURL([]byte(nonDefault), "8420"); got != "https://devbox.example-tailnet.ts.net:8443" {
		t.Fatalf("expected explicit non-443 port, got %q", got)
	}
	// Mounted under a sub-path: MyCode's API lives at the root, so ignore it.
	subPath := strings.Replace(syntheticServeStatusJSON, `"/":`, `"/mycode":`, 1)
	if got := ParseServeURL([]byte(subPath), "8420"); got != "" {
		t.Fatalf("expected sub-path mount to be ignored, got %q", got)
	}
	// Proxies to a remote machine are not this MyCode instance.
	remoteHost := strings.Replace(syntheticServeStatusJSON, "127.0.0.1", "10.0.0.9", 1)
	if got := ParseServeURL([]byte(remoteHost), "8420"); got != "" {
		t.Fatalf("expected non-loopback proxy to be ignored, got %q", got)
	}
	if got := ParseServeURL([]byte("{}"), "8420"); got != "" {
		t.Fatalf("expected empty for empty serve config, got %q", got)
	}
}

func TestTailscaleStatusBaseURLPreference(t *testing.T) {
	st := TailscaleStatus{Available: true, DNSName: "devbox.example-tailnet.ts.net", IPv4: "100.101.102.103"}
	if got := st.BaseURL("8420"); got != "http://100.101.102.103:8420" {
		t.Fatalf("expected IPv4 HTTP URL, got %q", got)
	}
	st.ServeURL = "https://devbox.example-tailnet.ts.net"
	if got := st.BaseURL("8420"); got != "https://devbox.example-tailnet.ts.net" {
		t.Fatalf("expected HTTPS serve URL to win, got %q", got)
	}
	if got := (TailscaleStatus{}).BaseURL("8420"); got != "" {
		t.Fatalf("expected empty URL when unavailable, got %q", got)
	}
}

func TestDetectTailscaleUsesCLIOutput(t *testing.T) {
	var calls []string
	run := func(ctx context.Context, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		switch strings.Join(args, " ") {
		case "status --json":
			return []byte(syntheticTailscaleStatusJSON), nil
		case "serve status --json":
			return []byte(syntheticServeStatusJSON), nil
		}
		return nil, errors.New("unexpected args")
	}
	st := DetectTailscale(context.Background(), run, nil, "8420")
	if !st.Available || st.IPv4 != "100.101.102.103" || st.ServeURL != "https://devbox.example-tailnet.ts.net" {
		t.Fatalf("unexpected status %+v (calls=%v)", st, calls)
	}
}

func TestDetectTailscaleFallsBackToInterfaceAddress(t *testing.T) {
	run := func(ctx context.Context, args ...string) ([]byte, error) {
		return nil, errors.New("tailscale: command not found")
	}
	ifaceAddrs := func() []net.IP {
		return []net.IP{net.ParseIP("192.168.1.20"), net.ParseIP("100.90.1.2")}
	}
	st := DetectTailscale(context.Background(), run, ifaceAddrs, "8420")
	if !st.Available || st.IPv4 != "100.90.1.2" || st.ServeURL != "" || st.DNSName != "" {
		t.Fatalf("expected interface fallback IPv4 only, got %+v", st)
	}

	none := func() []net.IP { return []net.IP{net.ParseIP("192.168.1.20")} }
	if st := DetectTailscale(context.Background(), nil, none, "8420"); st.Available {
		t.Fatalf("expected unavailable without CLI or tailnet address, got %+v", st)
	}
}

func TestDetectTailscaleStoppedSkipsInterfaceFallback(t *testing.T) {
	stopped := strings.Replace(syntheticTailscaleStatusJSON, `"Running"`, `"Stopped"`, 1)
	run := func(ctx context.Context, args ...string) ([]byte, error) { return []byte(stopped), nil }
	ifaceAddrs := func() []net.IP { return []net.IP{net.ParseIP("100.90.1.2")} }
	if st := DetectTailscale(context.Background(), run, ifaceAddrs, "8420"); st.Available {
		t.Fatalf("expected a CLI-reported stopped daemon to win over stale interface addresses, got %+v", st)
	}
}

func TestIsTailscaleIPv4(t *testing.T) {
	for ip, want := range map[string]bool{
		"100.64.0.1":      true,
		"100.127.255.254": true,
		"100.63.255.255":  false,
		"100.128.0.1":     false,
		"192.168.1.10":    false,
		"fd7a:115c::1":    false,
	} {
		if got := IsTailscaleIPv4(net.ParseIP(ip)); got != want {
			t.Fatalf("IsTailscaleIPv4(%s)=%v want %v", ip, got, want)
		}
	}
}

func TestResolveServeAdvertisedHost(t *testing.T) {
	ts := TailscaleStatus{Available: true, IPv4: "100.101.102.103"}
	cases := []struct {
		name      string
		public    string
		lan       string
		ts        TailscaleStatus
		noTS      bool
		want      string
		wantViaTS bool
	}{
		{name: "explicit public host wins", public: "https://mycode.example.test", lan: "192.168.1.5:8420", ts: ts, want: "https://mycode.example.test"},
		{name: "tailscale preferred over LAN", lan: "192.168.1.5:8420", ts: ts, want: "http://100.101.102.103:8420", wantViaTS: true},
		{name: "opt out keeps LAN", lan: "192.168.1.5:8420", ts: ts, noTS: true, want: "192.168.1.5:8420"},
		{name: "no tailscale falls back to LAN", lan: "192.168.1.5:8420", want: "192.168.1.5:8420"},
	}
	for _, tc := range cases {
		got, viaTS := resolveServeAdvertisedHost(tc.public, tc.lan, tc.ts, tc.noTS, "8420")
		if got != tc.want || viaTS != tc.wantViaTS {
			t.Fatalf("%s: got (%q,%v) want (%q,%v)", tc.name, got, viaTS, tc.want, tc.wantViaTS)
		}
	}
}
