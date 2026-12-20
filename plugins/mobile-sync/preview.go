package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type previewRequest struct {
	Op      string `json:"op"`
	Device  string `json:"device"`
	Session string `json:"session_id,omitempty"`
	Source  string `json:"source_id,omitempty"`
	SDP     string `json:"sdp,omitempty"`
}
type previewResult struct {
	Status int             `json:"status"`
	Body   json.RawMessage `json:"body"`
}

// Only the actual tunnel handler can set this context value. Do not trust
// X-Forwarded-Proto or other headers supplied by an external client.
type previewTunnelKey struct{}

func previewTunnel(next http.Handler, raw string) http.Handler {
	u, err := url.Parse(raw)
	secure := err == nil && u.Scheme == "https" && u.Host != ""
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), previewTunnelKey{}, secure)))
	})
}

func protectedSignal(r *http.Request) bool {
	if secure, ok := r.Context().Value(previewTunnelKey{}).(bool); ok {
		return secure
	}
	if r.TLS != nil {
		return true
	}
	// Tailscale Serve or another local HTTPS terminator on this Mac.
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	local, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
	return err == nil && net.ParseIP(host).IsLoopback() && ok && local.IP.IsLoopback()
}

func (g *mobileGateway) revokePreview(device string) {
	if g.preview == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = g.preview(ctx, previewRequest{Op: "revoke", Device: device})
	}()
}

func (g *mobileGateway) previewRoutes(mux *http.ServeMux, auth *deviceAuthStore) {
	const base = "/api/v1/remote-view/"
	mux.HandleFunc(base, func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	for path, op := range map[string]string{
		"GET " + base + "thumbnails/{source}":       "thumbnail",
		"GET " + base + "sources":                   "sources",
		"POST " + base + "sessions":                 "open",
		"POST " + base + "sessions/{session}/renew": "renew",
		"DELETE " + base + "sessions/{session}":     "close",
	} {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !ok || r.URL.RawQuery != "" {
				writeJSONErr(w, 401, "unauthorized")
				return
			}
			dev, err := auth.Authenticate(token)
			if err != nil {
				writeJSONErr(w, 401, "unauthorized")
				return
			}
			if !protectedSignal(r) {
				writeJSONErr(w, 403, "protected signaling required")
				return
			}
			if g.preview == nil {
				http.NotFound(w, r)
				return
			}
			req := previewRequest{Op: op, Device: dev.ID, Session: r.PathValue("session")}
			if op == "thumbnail" {
				req.Source = r.PathValue("source")
				if len(req.Source) > 128 || req.Source == "" {
					writeJSONErr(w, 400, "invalid source")
					return
				}
			}
			if op == "open" {
				var b struct {
					Source string `json:"source_id"`
					SDP    string `json:"sdp"`
				}
				d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
				d.DisallowUnknownFields()
				if d.Decode(&b) != nil || d.Decode(new(any)) != io.EOF || b.Source == "" || len(b.Source) > 128 || b.SDP == "" {
					writeJSONErr(w, 400, "invalid offer")
					return
				}
				req.Source, req.SDP = b.Source, b.SDP
			}
			ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
			defer cancel()
			res, err := g.preview(ctx, req)
			if err != nil || res.Status < 200 || res.Status > 599 || !json.Valid(res.Body) {
				writeJSONErr(w, 503, "preview unavailable")
				return
			}
			if !auth.paired(dev.ID) {
				g.revokePreview(dev.ID)
				writeJSONErr(w, 403, "pairing revoked")
				return
			}
			writeJSONResp(w, res.Status, res.Body)
		})
	}
}
