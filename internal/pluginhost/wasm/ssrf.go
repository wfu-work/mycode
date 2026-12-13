package wasm

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

var (
	ErrHostNotAllowed  = errors.New("wasm: outbound host is not in manifest allowed_hosts")
	ErrPrivateIPDenied = errors.New("wasm: outbound request to private/loopback IP is blocked")
	ErrInvalidURL      = errors.New("wasm: invalid outbound HTTP URL")
)

var (
	cgnatPrefix      = netip.MustParsePrefix("100.64.0.0/10")
	thisNetPrefix    = netip.MustParsePrefix("0.0.0.0/8")
	benchmarkPrefix  = netip.MustParsePrefix("198.18.0.0/15")
	reservedV4Prefix = netip.MustParsePrefix("240.0.0.0/4")
	broadcastV4Addr  = netip.MustParseAddr("255.255.255.255")
)

// MatchAllowedHost checks whether hostname matches at least one entry in allowedHosts.
// Entries may be exact hostnames ("api.example.com") or subdomain wildcards ("*.example.com").
func MatchAllowedHost(hostname string, allowedHosts []string) bool {
	host := strings.ToLower(strings.TrimSpace(hostname))
	host = strings.TrimSuffix(host, ".")
	if host == "" || len(allowedHosts) == 0 {
		return false
	}
	for _, pat := range allowedHosts {
		p := strings.ToLower(strings.TrimSpace(pat))
		p = strings.TrimSuffix(p, ".")
		if p == "" {
			continue
		}
		if p == "*" {
			return true
		}
		if strings.HasPrefix(p, "*.") {
			suffix := p[1:] // ".example.com"
			if strings.HasSuffix(host, suffix) && len(host) > len(suffix) {
				return true
			}
			continue
		}
		if host == p {
			return true
		}
	}
	return false
}

// IsBlockedPrivateIP returns true if ip is loopback, private, link-local,
// CGNAT (100.64.0.0/10), multicast, unspecified, or IPv4-mapped private IPv6.
func IsBlockedPrivateIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	addr = addr.Unmap()
	if addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsInterfaceLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() {
		return true
	}
	if addr.Is4() && (cgnatPrefix.Contains(addr) ||
		thisNetPrefix.Contains(addr) ||
		benchmarkPrefix.Contains(addr) ||
		reservedV4Prefix.Contains(addr) ||
		addr == broadcastV4Addr) {
		return true
	}
	return false
}

// ValidateOutboundURL enforces scheme, manifest.AllowedHosts, and private IP blocking.
func ValidateOutboundURL(rawURL string, allowedHosts []string, allowPrivate bool) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidURL, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("%w: unsupported scheme %q", ErrInvalidURL, u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return nil, fmt.Errorf("%w: missing host", ErrInvalidURL)
	}
	if !MatchAllowedHost(host, allowedHosts) {
		return nil, fmt.Errorf("%w: %q", ErrHostNotAllowed, host)
	}
	if !allowPrivate {
		if ip := net.ParseIP(host); ip != nil && IsBlockedPrivateIP(ip) {
			return nil, fmt.Errorf("%w: %s", ErrPrivateIPDenied, host)
		}
		lower := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
		if lower == "localhost" ||
			lower == "localhost.localdomain" ||
			lower == "metadata.google.internal" ||
			strings.HasSuffix(lower, ".localhost") ||
			strings.HasSuffix(lower, ".internal") ||
			strings.HasSuffix(lower, ".local") {
			return nil, fmt.Errorf("%w: %s", ErrPrivateIPDenied, host)
		}
	}
	return u, nil
}

func newGuardedHTTPClient(allowedHosts []string, allowPrivate bool, timeout time.Duration, baseTransport http.RoundTripper) *http.Client {
	transport := baseTransport
	if transport == nil {
		dialer := &net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}
		transport = &http.Transport{
			Proxy: nil, // prevent ambient proxy from bypassing SSRF checks
			DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				host, port, err := net.SplitHostPort(address)
				if err != nil {
					return nil, err
				}
				if !MatchAllowedHost(host, allowedHosts) {
					return nil, fmt.Errorf("%w: %q", ErrHostNotAllowed, host)
				}
				if allowPrivate {
					return dialer.DialContext(ctx, network, address)
				}
				ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
				if err != nil {
					return nil, err
				}
				if len(ips) == 0 {
					return nil, fmt.Errorf("wasm: no IP addresses resolved for %q", host)
				}
				for _, ipAddr := range ips {
					if IsBlockedPrivateIP(ipAddr.IP) {
						return nil, fmt.Errorf("%w: %s resolved to %s", ErrPrivateIPDenied, host, ipAddr.IP.String())
					}
				}
				return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
			},
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          16,
			IdleConnTimeout:       30 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ExpectContinueTimeout: 1 * time.Second,
		}
	}
	return &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("wasm: stopped after 5 redirects")
			}
			_, err := ValidateOutboundURL(req.URL.String(), allowedHosts, allowPrivate)
			return err
		},
	}
}
