package relayclient

import (
	"fmt"
	"net/http"
	"net/http/httputil"
	"strconv"
	"strings"
)

// PreviewPortHeader is injected by mycode-server's ProxyPreviewPort over an
// authenticated yamux tunnel to request zero-buffered loopback forwarding to a
// local development server port on the host.
const PreviewPortHeader = "X-MyCode-Preview-Port"

// NewRelayPreviewHandler wraps next to serve authenticated X-MyCode-Preview-Port
// loopback reverse-proxy requests. It MUST only be attached inside an
// authenticated outbound relay yamux tunnel (never on a LAN listener).
//
// Security invariants:
//   - Only ports in [1024, 65535] are permitted.
//   - Any port listed in excludedPorts (e.g. local HookServer, RemoteServer,
//     or internal plugin bridge ports) is rejected with 403 Forbidden.
//   - X-MyCode-Preview-Port is always stripped before forwarding upstream.
func NewRelayPreviewHandler(next http.Handler, excludedPorts []int) http.Handler {
	excluded := make(map[int]struct{}, len(excludedPorts))
	for _, p := range excludedPorts {
		if p > 0 {
			excluded[p] = struct{}{}
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawPort := strings.TrimSpace(r.Header.Get(PreviewPortHeader))
		if rawPort == "" {
			if next != nil {
				next.ServeHTTP(w, r)
				return
			}
			http.NotFound(w, r)
			return
		}
		port, err := strconv.Atoi(rawPort)
		if err != nil || port < 1024 || port > 65535 {
			http.Error(w, "invalid preview port", http.StatusForbidden)
			return
		}
		if _, blocked := excluded[port]; blocked {
			http.Error(w, "preview port is restricted", http.StatusForbidden)
			return
		}

		targetHost := fmt.Sprintf("127.0.0.1:%d", port)
		proxy := &httputil.ReverseProxy{
			FlushInterval: -1,
			Rewrite: func(pr *httputil.ProxyRequest) {
				pr.Out.URL.Scheme = "http"
				pr.Out.URL.Host = targetHost
				pr.Out.Host = targetHost
				pr.Out.Header.Del(PreviewPortHeader)
			},
			ErrorHandler: func(rw http.ResponseWriter, req *http.Request, _ error) {
				if req.Context().Err() != nil {
					return
				}
				http.Error(rw, "preview target unavailable on loopback", http.StatusBadGateway)
			},
		}
		proxy.ServeHTTP(w, r)
	})
}
