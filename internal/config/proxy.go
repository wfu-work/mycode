package config

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// ProxyModeSystem inherits OS/process HTTP_PROXY/HTTPS_PROXY/NO_PROXY settings.
	ProxyModeSystem = 0
	// ProxyModeDirect disables proxying and strips inherited proxy env vars for child processes.
	ProxyModeDirect = 1
	// ProxyModeCustom routes traffic through the configured ProxyURL, bypassing NoProxy hosts.
	ProxyModeCustom = 2
)

// NormalizeProxyMode clamps an arbitrary integer into a valid ProxyMode value.
func NormalizeProxyMode(mode int) int {
	switch mode {
	case ProxyModeDirect, ProxyModeCustom:
		return mode
	default:
		return ProxyModeSystem
	}
}

// ParseProxyURL validates and normalizes a user-supplied proxy URL.
// Bare host:port strings default to the http:// scheme.
func ParseProxyURL(raw string) (*url.URL, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, fmt.Errorf("empty proxy URL")
	}
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return nil, err
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return nil, fmt.Errorf("unsupported proxy scheme %q", u.Scheme)
	}
	if strings.TrimSpace(u.Host) == "" {
		return nil, fmt.Errorf("proxy URL missing host")
	}
	return u, nil
}

// ApplyProxyEnv returns a copy of base environment variables adjusted for the
// selected proxy mode without mutating the current process environment.
func ApplyProxyEnv(base []string, mode int, proxyURL, noProxy string) []string {
	mode = NormalizeProxyMode(mode)
	if mode == ProxyModeSystem {
		out := make([]string, len(base))
		copy(out, base)
		return out
	}

	out := make([]string, 0, len(base)+8)
	for _, entry := range base {
		k, _, ok := strings.Cut(entry, "=")
		if ok && isProxyEnvKey(k) {
			continue
		}
		out = append(out, entry)
	}

	if mode == ProxyModeDirect {
		return out
	}

	u, err := ParseProxyURL(proxyURL)
	if err != nil {
		return out
	}
	norm := u.String()
	out = append(out,
		"HTTP_PROXY="+norm,
		"HTTPS_PROXY="+norm,
		"ALL_PROXY="+norm,
		"http_proxy="+norm,
		"https_proxy="+norm,
		"all_proxy="+norm,
	)
	if np := strings.TrimSpace(noProxy); np != "" {
		out = append(out, "NO_PROXY="+np, "no_proxy="+np)
	}
	return out
}

func isProxyEnvKey(k string) bool {
	switch strings.ToUpper(strings.TrimSpace(k)) {
	case "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY":
		return true
	default:
		return false
	}
}

// ProxyFunc builds an http.Transport Proxy selector matching the chosen proxy
// mode. Uses Go stdlib only.
func ProxyFunc(mode int, proxyURL, noProxy string) func(*http.Request) (*url.URL, error) {
	switch NormalizeProxyMode(mode) {
	case ProxyModeDirect:
		return nil
	case ProxyModeCustom:
		u, err := ParseProxyURL(proxyURL)
		if err != nil {
			return http.ProxyFromEnvironment
		}
		rules := parseNoProxyRules(noProxy)
		return func(req *http.Request) (*url.URL, error) {
			if req != nil && req.URL != nil && matchesNoProxy(req.URL.Hostname(), req.URL.Port(), rules) {
				return nil, nil
			}
			return u, nil
		}
	default:
		return http.ProxyFromEnvironment
	}
}

// NewProxyHTTPClient creates an *http.Client configured with timeout and proxy settings.
func NewProxyHTTPClient(timeout time.Duration, mode int, proxyURL, noProxy string) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = ProxyFunc(mode, proxyURL, noProxy)
	return &http.Client{
		Timeout:   timeout,
		Transport: tr,
	}
}

type noProxyRule struct {
	all  bool
	cidr *net.IPNet
	ip   net.IP
	host string
	port string
}

func parseNoProxyRules(raw string) []noProxyRule {
	var rules []noProxyRule
	for _, part := range strings.Split(raw, ",") {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		if p == "*" {
			rules = append(rules, noProxyRule{all: true})
			continue
		}
		if _, cidr, err := net.ParseCIDR(p); err == nil {
			rules = append(rules, noProxyRule{cidr: cidr})
			continue
		}
		host, port := p, ""
		if h, pt, err := net.SplitHostPort(p); err == nil {
			host, port = h, pt
		}
		host = strings.Trim(strings.ToLower(strings.TrimSpace(host)), "[]")
		if ip := net.ParseIP(host); ip != nil {
			rules = append(rules, noProxyRule{ip: ip, port: port})
			continue
		}
		rules = append(rules, noProxyRule{host: strings.TrimPrefix(host, "."), port: port})
	}
	return rules
}

func matchesNoProxy(hostname, port string, rules []noProxyRule) bool {
	if len(rules) == 0 {
		return false
	}
	h := strings.ToLower(strings.TrimSpace(hostname))
	if h == "" {
		return false
	}
	ip := net.ParseIP(h)
	for _, r := range rules {
		if r.all {
			return true
		}
		if r.port != "" && r.port != port {
			continue
		}
		if r.cidr != nil && ip != nil && r.cidr.Contains(ip) {
			return true
		}
		if r.ip != nil && ip != nil && r.ip.Equal(ip) {
			return true
		}
		if r.host != "" {
			if h == r.host || strings.HasSuffix(h, "."+r.host) {
				return true
			}
		}
	}
	return false
}
