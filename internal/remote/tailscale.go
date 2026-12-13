package remote

import (
	"context"
	"encoding/json"
	"net"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"mycode/internal/process"
)

// TailscaleStatus describes how paired phones can reach this machine over the
// user's tailnet. It is detected from the system `tailscale` CLI (never by
// embedding tsnet) so MyCode stays a thin, CGO-free wrapper around the daemon
// the user already runs.
type TailscaleStatus struct {
	// Available reports that tailscaled is logged in and connected.
	Available bool
	// DNSName is the MagicDNS FQDN without trailing dot, e.g. "devbox.tailnet.ts.net".
	DNSName string
	// IPv4 is this node's 100.64.0.0/10 tailnet address.
	IPv4 string
	// ServeURL is the HTTPS origin when `tailscale serve` already proxies to
	// MyCode's listen port (valid Let's Encrypt cert on *.ts.net).
	ServeURL string
}

// BaseURL returns the URL phones should use: an existing HTTPS `tailscale
// serve` origin first, then plain HTTP on the tailnet IPv4. Raw IPs are used
// for HTTP instead of the MagicDNS FQDN because iOS App Transport Security
// blocks cleartext loads to fully qualified domains.
func (s TailscaleStatus) BaseURL(port string) string {
	if !s.Available {
		return ""
	}
	if s.ServeURL != "" {
		return s.ServeURL
	}
	if s.IPv4 != "" && port != "" {
		return "http://" + net.JoinHostPort(s.IPv4, port)
	}
	return ""
}

// TailscaleCommandRunner runs the tailscale CLI with args and returns stdout.
type TailscaleCommandRunner func(ctx context.Context, args ...string) ([]byte, error)

// tailscaleCGNAT is the 100.64.0.0/10 shared address space Tailscale assigns
// node IPv4 addresses from.
var tailscaleCGNAT = &net.IPNet{IP: net.IPv4(100, 64, 0, 0).To4(), Mask: net.CIDRMask(10, 32)}

// IsTailscaleIPv4 reports whether ip is inside Tailscale's 100.64.0.0/10 range.
func IsTailscaleIPv4(ip net.IP) bool {
	ip4 := ip.To4()
	return ip4 != nil && tailscaleCGNAT.Contains(ip4)
}

type tailscaleStatusJSON struct {
	BackendState string `json:"BackendState"`
	Self         *struct {
		DNSName      string   `json:"DNSName"`
		TailscaleIPs []string `json:"TailscaleIPs"`
	} `json:"Self"`
}

// ParseTailscaleStatus decodes `tailscale status --json` output.
func ParseTailscaleStatus(raw []byte) (TailscaleStatus, error) {
	var doc tailscaleStatusJSON
	if err := json.Unmarshal(raw, &doc); err != nil {
		return TailscaleStatus{}, err
	}
	// Only "Running" means the node is logged in and reachable; NeedsLogin /
	// Stopped still report stale Self addresses that phones cannot reach.
	if doc.BackendState != "Running" || doc.Self == nil {
		return TailscaleStatus{}, nil
	}
	st := TailscaleStatus{
		Available: true,
		DNSName:   strings.TrimSuffix(strings.TrimSpace(doc.Self.DNSName), "."),
	}
	for _, raw := range doc.Self.TailscaleIPs {
		if ip := net.ParseIP(strings.TrimSpace(raw)); IsTailscaleIPv4(ip) {
			st.IPv4 = ip.To4().String()
			break
		}
	}
	return st, nil
}

type serveConfigJSON struct {
	Web map[string]struct {
		Handlers map[string]struct {
			Proxy string `json:"Proxy"`
		} `json:"Handlers"`
	} `json:"Web"`
}

// ParseServeURL inspects `tailscale serve status --json` and returns the HTTPS
// origin whose root handler proxies to MyCode on this machine's port, or "".
func ParseServeURL(raw []byte, port string) string {
	var cfg serveConfigJSON
	if err := json.Unmarshal(raw, &cfg); err != nil || port == "" {
		return ""
	}
	for hostPort, web := range cfg.Web {
		// MyCode's REST + SSE routes live at "/", so a sub-path mount would break
		// every request the mobile client makes.
		h, ok := web.Handlers["/"]
		if !ok || !isLocalProxyToPort(h.Proxy, port) {
			continue
		}
		host, p, err := net.SplitHostPort(hostPort)
		if err != nil || host == "" {
			continue
		}
		if p == "443" {
			return "https://" + host
		}
		return "https://" + net.JoinHostPort(host, p)
	}
	return ""
}

func isLocalProxyToPort(proxy, port string) bool {
	proxy = strings.TrimSpace(proxy)
	if proxy == "" {
		return false
	}
	if !strings.Contains(proxy, "://") {
		proxy = "http://" + proxy
	}
	u, err := url.Parse(proxy)
	if err != nil || u.Port() != port {
		return false
	}
	switch strings.ToLower(u.Hostname()) {
	case "127.0.0.1", "localhost", "::1", "0.0.0.0":
		return true
	}
	return false
}

// DetectTailscale probes the tailscale CLI via run (status + serve config) and
// falls back to scanning interface addresses for a 100.64.0.0/10 IPv4 when the
// CLI is missing (e.g. App Store builds without the CLI on PATH). Either
// argument may be nil.
func DetectTailscale(ctx context.Context, run TailscaleCommandRunner, ifaceAddrs func() []net.IP, port string) TailscaleStatus {
	if run != nil {
		if out, err := run(ctx, "status", "--json"); err == nil {
			st, perr := ParseTailscaleStatus(out)
			if perr == nil {
				// The CLI is authoritative: if it says the backend is stopped,
				// leftover utun addresses must not be advertised.
				if st.Available {
					if serveOut, err := run(ctx, "serve", "status", "--json"); err == nil {
						st.ServeURL = ParseServeURL(serveOut, port)
					}
				}
				return st
			}
		}
	}
	if ifaceAddrs != nil {
		for _, ip := range ifaceAddrs() {
			if IsTailscaleIPv4(ip) {
				return TailscaleStatus{Available: true, IPv4: ip.To4().String()}
			}
		}
	}
	return TailscaleStatus{}
}

// DetectTailscaleSystem runs DetectTailscale against the real tailscale CLI
// and network interfaces with a short timeout. Call it off the UI thread.
func DetectTailscaleSystem(port string) TailscaleStatus {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	var run TailscaleCommandRunner
	if bin := TailscaleCLIPath(); bin != "" {
		run = func(ctx context.Context, args ...string) ([]byte, error) {
			cmd := exec.CommandContext(ctx, bin, args...)
			process.HideConsoleWindow(cmd)
			return cmd.Output()
		}
	}
	return DetectTailscale(ctx, run, interfaceIPs, port)
}

// TailscaleCLIPath locates the tailscale CLI on PATH or in the standard
// install locations of the official desktop apps.
func TailscaleCLIPath() string {
	if p, err := exec.LookPath("tailscale"); err == nil {
		return p
	}
	var candidates []string
	switch runtime.GOOS {
	case "darwin":
		candidates = []string{
			// Mac App Store / standalone app bundle binary doubles as the CLI.
			"/Applications/Tailscale.app/Contents/MacOS/Tailscale",
			"/opt/homebrew/bin/tailscale",
			"/usr/local/bin/tailscale",
		}
	case "windows":
		candidates = []string{`C:\Program Files\Tailscale\tailscale.exe`}
	default:
		candidates = []string{"/usr/bin/tailscale", "/usr/local/bin/tailscale"}
	}
	for _, c := range candidates {
		if fi, err := os.Stat(c); err == nil && !fi.IsDir() {
			return c
		}
	}
	return ""
}

func interfaceIPs() []net.IP {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []net.IP
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if ipNet, ok := a.(*net.IPNet); ok {
				out = append(out, ipNet.IP)
			}
		}
	}
	return out
}
