package dispatch

import (
	"context"
	"net"
	"net/http"
	"strings"
)

// Only the tunnel adapter can mark a request as arriving via an HTTPS relay.
// A forwarded header supplied to the public LAN listener is never trusted.
type pushTunnel struct{}

func TunnelHandler(handler http.Handler, relayURL string) http.Handler {
	secure := strings.HasPrefix(strings.ToLower(relayURL), "https://")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), pushTunnel{}, secure)))
	})
}

func Trusted(r *http.Request) bool {
	if secure, tunnel := r.Context().Value(pushTunnel{}).(bool); tunnel {
		return secure
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	return r.TLS != nil || net.ParseIP(host).IsLoopback()
}
