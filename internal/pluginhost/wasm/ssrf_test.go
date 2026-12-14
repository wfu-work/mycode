package wasm

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"
)

func TestValidateOutboundURL_BlocksCloudMetadataEvenWhenAllowPrivate(t *testing.T) {
	metadataURLs := []string{
		"http://169.254.169.254/latest/meta-data/",
		"http://169.254.170.2/v2/credentials",
		"http://169.254.10.20/internal",
		"http://[fd00:ec2::254]/latest/meta-data/",
		"http://[::ffff:169.254.169.254]/latest/meta-data/",
		"http://metadata.google.internal/computeMetadata/v1/",
		"http://metadata.google.internal./computeMetadata/v1/",
		"http://sub.metadata.google.internal/computeMetadata/v1/",
		"http://metadata.goog/computeMetadata/v1/",
		"http://metadata.goog./computeMetadata/v1/",
	}

	for _, allowPrivate := range []bool{false, true} {
		for _, raw := range metadataURLs {
			_, err := ValidateOutboundURL(raw, []string{"*"}, allowPrivate)
			if !errors.Is(err, ErrPrivateIPDenied) {
				t.Errorf("ValidateOutboundURL(%q, [*], allowPrivate=%v) = %v, want ErrPrivateIPDenied", raw, allowPrivate, err)
			}
		}
	}
}

func TestValidateOutboundURL_RejectsEmbeddedCredentials(t *testing.T) {
	credURLs := []string{
		"https://user:pass@api.example.com/v1",
		"https://token@api.example.com/v1",
		"http://@api.example.com/v1",
		"http://user:pass@127.0.0.1:8080/v1",
	}
	for _, allowPrivate := range []bool{false, true} {
		for _, raw := range credURLs {
			_, err := ValidateOutboundURL(raw, []string{"*"}, allowPrivate)
			if !errors.Is(err, ErrInvalidURL) {
				t.Errorf("ValidateOutboundURL(%q, [*], allowPrivate=%v) = %v, want ErrInvalidURL", raw, allowPrivate, err)
			}
		}
	}
}

func TestIsBlockedPrivateIP_ReservedRangesAndTrailingDot(t *testing.T) {
	blocked := []string{
		"0.0.0.0",
		"0.12.34.56",
		"127.0.0.1",
		"10.0.0.1",
		"172.16.0.1",
		"192.168.1.1",
		"100.64.0.1",
		"100.127.255.254",
		"169.254.169.254",
		"169.254.170.2",
		"198.18.0.1",
		"198.19.255.254",
		"240.0.0.1",
		"255.255.255.255",
		"::1",
		"fc00::1",
		"fd00:ec2::254",
		"fe80::1",
		"ff01::1", // interface-local multicast
		"::ffff:127.0.0.1",
		"::ffff:169.254.169.254",
	}
	for _, s := range blocked {
		ip := net.ParseIP(s)
		if ip == nil {
			t.Fatalf("net.ParseIP(%q) returned nil", s)
		}
		if !IsBlockedPrivateIP(ip) {
			t.Errorf("IsBlockedPrivateIP(%q) = false, want true", s)
		}
	}

	allowed := []string{"1.1.1.1", "8.8.8.8", "93.184.216.34", "2606:2800:220:1:248:1893:25c8:1946"}
	for _, s := range allowed {
		ip := net.ParseIP(s)
		if IsBlockedPrivateIP(ip) {
			t.Errorf("IsBlockedPrivateIP(%q) = true, want false", s)
		}
	}

	if !MatchAllowedHost("api.example.com.", []string{"api.example.com"}) {
		t.Errorf("expected trailing-dot host to match allowed host")
	}
	if !MatchAllowedHost("sub.example.com.", []string{"*.example.com."}) {
		t.Errorf("expected trailing-dot wildcard host to match")
	}
	for _, rejected := range []string{"example.com", ".example.com", "..example.com", ".sub.example.com", "badexample.com", "1.2.3.4", "127.0.0.1"} {
		if MatchAllowedHost(rejected, []string{"*.example.com"}) {
			t.Errorf("MatchAllowedHost(%q, [*.example.com]) = true, want false", rejected)
		}
	}
	if MatchAllowedHost("127.0.0.1", []string{"*.1"}) {
		t.Errorf("raw IP must never match wildcard domain pattern")
	}
}

func TestGuardedHTTPClient_BlocksRedirectToMetadataOrCredentials(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/to-meta":
			http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
		case "/to-cred":
			http.Redirect(w, r, "https://user:pass@api.example.com/secret", http.StatusFound)
		default:
			_, _ = w.Write([]byte("ok"))
		}
	}))
	defer srv.Close()

	client := newGuardedHTTPClient([]string{"*"}, true, 5*time.Second, nil)

	if _, err := client.Get(srv.URL + "/to-meta"); !errors.Is(err, ErrPrivateIPDenied) {
		t.Fatalf("redirect to metadata under allowPrivate=true = %v, want ErrPrivateIPDenied", err)
	}
	if _, err := client.Get(srv.URL + "/to-cred"); !errors.Is(err, ErrInvalidURL) {
		t.Fatalf("redirect to credentialed URL = %v, want ErrInvalidURL", err)
	}
	// Localhost loopback should still work when allowPrivate=true.
	resp, err := client.Get(srv.URL + "/ok")
	if err != nil {
		t.Fatalf("loopback GET under allowPrivate=true failed: %v", err)
	}
	_ = resp.Body.Close()
}

func TestGuardedDialContext_MultiIPFailoverAndSecurityChecks(t *testing.T) {
	ctx := context.Background()

	// 1. Multi-IP failover: ip1 fails connect, ip2 succeeds.
	var dialed []string
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	dial := newGuardedDialContext(
		[]string{"api.example.com"},
		false,
		func(_ context.Context, host string) ([]net.IPAddr, error) {
			return []net.IPAddr{
				{IP: net.ParseIP("93.184.216.34")},
				{IP: net.ParseIP("93.184.216.35")},
				{IP: net.ParseIP("93.184.216.36")},
			}, nil
		},
		func(_ context.Context, _, addr string) (net.Conn, error) {
			dialed = append(dialed, addr)
			if addr == "93.184.216.34:443" {
				return nil, errors.New("connection refused")
			}
			return c1, nil
		},
	)
	conn, err := dial(ctx, "tcp", "api.example.com:443")
	if err != nil {
		t.Fatalf("expected failover to 2nd IP to succeed, got err: %v", err)
	}
	if conn != c1 {
		t.Fatalf("expected returned conn from 2nd IP")
	}
	wantDialed := []string{"93.184.216.34:443", "93.184.216.35:443"}
	if !reflect.DeepEqual(dialed, wantDialed) {
		t.Fatalf("dialed sequence = %v, want %v", dialed, wantDialed)
	}

	// 2. DNS resolving an allowed host to cloud metadata must be blocked even with allowPrivate=true,
	//    and zero dial attempts may be made.
	metaIPs := []string{"169.254.169.254", "169.254.170.2", "169.254.42.7", "fd00:ec2::254", "::ffff:169.254.169.254"}
	for _, meta := range metaIPs {
		dialAttempts := 0
		metaDial := newGuardedDialContext(
			[]string{"rebind.example.com"},
			true,
			func(_ context.Context, _ string) ([]net.IPAddr, error) {
				return []net.IPAddr{
					{IP: net.ParseIP("127.0.0.1")},
					{IP: net.ParseIP(meta)},
				}, nil
			},
			func(_ context.Context, _, _ string) (net.Conn, error) {
				dialAttempts++
				return nil, errors.New("should never dial")
			},
		)
		if _, err := metaDial(ctx, "tcp", "rebind.example.com:80"); !errors.Is(err, ErrPrivateIPDenied) {
			t.Errorf("allowPrivate=true DNS resolving to %s = %v, want ErrPrivateIPDenied", meta, err)
		}
		if dialAttempts != 0 {
			t.Errorf("expected 0 dial attempts when DNS resolves to metadata %s, got %d", meta, dialAttempts)
		}
	}

	// 3. Mixed public + private IP rejected before dialing any IP when allowPrivate=false.
	mixedAttempts := 0
	mixedDial := newGuardedDialContext(
		[]string{"mixed.example.com"},
		false,
		func(_ context.Context, _ string) ([]net.IPAddr, error) {
			return []net.IPAddr{
				{IP: net.ParseIP("93.184.216.34")},
				{IP: net.ParseIP("10.0.0.5")},
			}, nil
		},
		func(_ context.Context, _, _ string) (net.Conn, error) {
			mixedAttempts++
			return nil, errors.New("should never dial")
		},
	)
	if _, err := mixedDial(ctx, "tcp", "mixed.example.com:443"); !errors.Is(err, ErrPrivateIPDenied) {
		t.Fatalf("mixed public+private under allowPrivate=false = %v, want ErrPrivateIPDenied", err)
	}
	if mixedAttempts != 0 {
		t.Fatalf("expected 0 dial attempts on mixed IPs, got %d", mixedAttempts)
	}

	// 4. DialContext re-checks MatchAllowedHost before DNS lookup.
	lookupCalls := 0
	disallowedDial := newGuardedDialContext(
		[]string{"api.github.com"},
		true,
		func(_ context.Context, _ string) ([]net.IPAddr, error) {
			lookupCalls++
			return nil, nil
		},
		func(_ context.Context, _, _ string) (net.Conn, error) {
			return nil, errors.New("should never dial")
		},
	)
	if _, err := disallowedDial(ctx, "tcp", "evil.example.com:443"); !errors.Is(err, ErrHostNotAllowed) {
		t.Fatalf("disallowed host in DialContext = %v, want ErrHostNotAllowed", err)
	}
	if lookupCalls != 0 {
		t.Fatalf("expected 0 DNS lookups for disallowed host, got %d", lookupCalls)
	}
}
