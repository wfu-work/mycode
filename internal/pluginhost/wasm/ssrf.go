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
	cgnatPrefix       = netip.MustParsePrefix("100.64.0.0/10")
	thisNetPrefix     = netip.MustParsePrefix("0.0.0.0/8")
	benchmarkPrefix   = netip.MustParsePrefix("198.18.0.0/15")
	reservedV4Prefix  = netip.MustParsePrefix("240.0.0.0/4")
	broadcastV4Addr   = netip.MustParseAddr("255.255.255.255")
	linkLocalV4Prefix = netip.MustParsePrefix("169.254.0.0/16")
	awsIMDSv4Addr     = netip.MustParseAddr("169.254.169.254")
	awsECSMetaV4Addr  = netip.MustParseAddr("169.254.170.2")
	awsIMDSv6Addr     = netip.MustParseAddr("fd00:ec2::254")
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
			if len(suffix) > 1 &&
				!strings.HasPrefix(host, ".") &&
				!strings.Contains(host, "..") &&
				strings.HasSuffix(host, suffix) &&
				len(host) > len(suffix) {
				trimmedIP := strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
				if _, err := netip.ParseAddr(trimmedIP); err != nil {
					return true
				}
			}
			continue
		}
		if host == p {
			return true
		}
	}
	return false
}

func isCloudMetadataAddr(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	addr = addr.WithZone("").Unmap()
	if addr.Is4() {
		return linkLocalV4Prefix.Contains(addr) || addr == awsIMDSv4Addr || addr == awsECSMetaV4Addr
	}
	return addr == awsIMDSv6Addr
}

// IsCloudMetadataIP returns true if ip targets a cloud instance metadata endpoint
// (169.254.0.0/16 including 169.254.169.254 & 169.254.170.2, or AWS IPv6 IMDS fd00:ec2::254),
// including IPv4-mapped IPv6 encodings. These targets are always blocked even when allowPrivate=true.
func IsCloudMetadataIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	return isCloudMetadataAddr(addr)
}

func isCloudMetadataHost(host string) bool {
	lower := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if lower == "" {
		return false
	}
	if lower == "metadata.google.internal" ||
		lower == "metadata.goog" ||
		strings.HasSuffix(lower, ".metadata.google.internal") ||
		strings.HasSuffix(lower, ".metadata.goog") {
		return true
	}
	if addr, err := netip.ParseAddr(lower); err == nil {
		return isCloudMetadataAddr(addr)
	}
	return false
}

func isBlockedPrivateAddr(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	addr = addr.WithZone("").Unmap()
	if isCloudMetadataAddr(addr) {
		return true
	}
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

// IsBlockedPrivateIP returns true if ip is loopback, private, link-local,
// CGNAT (100.64.0.0/10), reserved IPv4 (0.0.0.0/8, 198.18.0.0/15, 240.0.0.0/4,
// 255.255.255.255), multicast, unspecified, cloud metadata, or IPv4-mapped private IPv6.
func IsBlockedPrivateIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	return isBlockedPrivateAddr(addr)
}

// ValidateOutboundURL enforces scheme, embedded-credential rejection,
// manifest.AllowedHosts, unconditional cloud metadata blocking, and private IP blocking.
func ValidateOutboundURL(rawURL string, allowedHosts []string, allowPrivate bool) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidURL, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("%w: unsupported scheme %q", ErrInvalidURL, u.Scheme)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%w: embedded credentials are not allowed", ErrInvalidURL)
	}
	host := u.Hostname()
	if host == "" {
		return nil, fmt.Errorf("%w: missing host", ErrInvalidURL)
	}
	if !MatchAllowedHost(host, allowedHosts) {
		return nil, fmt.Errorf("%w: %q", ErrHostNotAllowed, host)
	}
	// Cloud metadata endpoints are unconditionally blocked even when allowPrivate=true.
	if isCloudMetadataHost(host) {
		return nil, fmt.Errorf("%w: cloud metadata target %s", ErrPrivateIPDenied, host)
	}
	if !allowPrivate {
		if addr, err := netip.ParseAddr(strings.TrimSpace(host)); err == nil && isBlockedPrivateAddr(addr) {
			return nil, fmt.Errorf("%w: %s", ErrPrivateIPDenied, host)
		}
		lower := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
		if lower == "localhost" ||
			lower == "localhost.localdomain" ||
			strings.HasSuffix(lower, ".localhost") ||
			strings.HasSuffix(lower, ".internal") ||
			strings.HasSuffix(lower, ".local") {
			return nil, fmt.Errorf("%w: %s", ErrPrivateIPDenied, host)
		}
	}
	return u, nil
}

func newGuardedDialContext(
	allowedHosts []string,
	allowPrivate bool,
	lookupIPAddr func(ctx context.Context, host string) ([]net.IPAddr, error),
	dialContext func(ctx context.Context, network, address string) (net.Conn, error),
) func(ctx context.Context, network, address string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		if !MatchAllowedHost(host, allowedHosts) {
			return nil, fmt.Errorf("%w: %q", ErrHostNotAllowed, host)
		}
		if isCloudMetadataHost(host) {
			return nil, fmt.Errorf("%w: cloud metadata target %s", ErrPrivateIPDenied, host)
		}
		ips, err := lookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("wasm: no IP addresses resolved for %q", host)
		}
		for _, ipAddr := range ips {
			if IsCloudMetadataIP(ipAddr.IP) {
				return nil, fmt.Errorf("%w: %s resolved to cloud metadata IP %s", ErrPrivateIPDenied, host, ipAddr.IP.String())
			}
			if !allowPrivate && IsBlockedPrivateIP(ipAddr.IP) {
				return nil, fmt.Errorf("%w: %s resolved to %s", ErrPrivateIPDenied, host, ipAddr.IP.String())
			}
		}
		var lastErr error
		for _, ipAddr := range ips {
			conn, dialErr := dialContext(ctx, network, net.JoinHostPort(ipAddr.String(), port))
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
			if ctx.Err() != nil {
				break
			}
		}
		return nil, lastErr
	}
}

func newGuardedHTTPClient(allowedHosts []string, allowPrivate bool, timeout time.Duration, baseTransport http.RoundTripper) *http.Client {
	transport := baseTransport
	if transport == nil {
		dialer := &net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}
		transport = &http.Transport{
			Proxy:                 nil, // prevent ambient proxy from bypassing SSRF checks
			DialContext:           newGuardedDialContext(allowedHosts, allowPrivate, net.DefaultResolver.LookupIPAddr, dialer.DialContext),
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
