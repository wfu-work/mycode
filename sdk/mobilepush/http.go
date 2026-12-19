package mobilepush

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

func respond(w http.ResponseWriter, code int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(data)
}

func fail(w http.ResponseWriter, err error) {
	code := http.StatusBadGateway
	switch err {
	case Invalid:
		code = 400
	case Off:
		code = 404
	case Unbound, Expired, Unmatched:
		code = 409
	case Limited:
		code = 429
		w.Header().Set("Retry-After", "5")
	case Storage:
		code = 500
	}
	respond(w, code, map[string]string{"error": err.Error()})
}

func decode(r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4096))
	dec.DisallowUnknownFields()
	return dec.Decode(v) == nil && dec.Decode(&struct{}{}) == io.EOF
}

// Handle receives a pairing ID from the outer authentication layer, never from JSON.
func (s *Service) Handle(w http.ResponseWriter, r *http.Request, pair string) {
	if pair == "" {
		fail(w, Invalid)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, Prefix)
	if path == "bindings/current" && r.Method == "DELETE" {
		if s.Forget(pair) != nil {
			fail(w, Storage)
			return
		}
		respond(w, 200, map[string]bool{"ok": true})
		return
	}
	s.mu.Lock()
	cfg, b, enabled, detached := s.config, s.active(pair), s.client != nil, s.detached
	s.mu.Unlock()
	if !enabled {
		fail(w, Off)
		return
	}
	switch r.Method + " " + path {
	case "GET config":
		respond(w, 200, struct {
			Config
			Detached  bool   `json:"detached"`
			Questions bool   `json:"questions"`
			Workflows bool   `json:"workflows"`
			Version   int    `json:"version"`
			BindingID string `json:"binding_id,omitempty"`
			Device    string `json:"device_id,omitempty"`
		}{cfg, detached, true, true, 1, b.ID, b.Device})
	case "POST bindings":
		var in struct {
			Device string `json:"device_id"`
		}
		if !decode(r, &in) {
			fail(w, Invalid)
			return
		}
		pending, err := s.begin(r.Context(), pair, in.Device)
		if err != nil {
			fail(w, err)
			return
		}
		respond(w, 200, map[string]string{"binding_id": pending.ID})
	case "POST bindings/confirm":
		var in struct {
			ID    string `json:"binding_id"`
			Nonce string `json:"nonce"`
		}
		if !decode(r, &in) {
			fail(w, Invalid)
			return
		}
		if err := s.confirm(pair, in.ID, in.Nonce); err != nil {
			fail(w, err)
			return
		}
		respond(w, 200, map[string]string{"binding_id": in.ID})
	case "POST bindings/preferences":
		var in struct {
			ID          string       `json:"binding_id"`
			Preferences *Preferences `json:"preferences"`
		}
		if !decode(r, &in) || in.Preferences == nil {
			fail(w, Invalid)
			return
		}
		if err := s.Subscribe(pair, in.ID, *in.Preferences); err != nil {
			fail(w, err)
			return
		}
		respond(w, 200, map[string]string{"binding_id": in.ID})
	case "POST test":
		var in struct {
			ID string `json:"binding_id"`
		}
		if !decode(r, &in) || in.ID == "" {
			fail(w, Invalid)
			return
		}
		msg, err := s.SendTest(r.Context(), pair, in.ID)
		if err != nil {
			fail(w, err)
			return
		}
		respond(w, 200, map[string]string{"msg_id": msg})
	case "GET test":
		msg, status, err := s.LastTest(r.Context(), pair)
		if err != nil {
			fail(w, err)
			return
		}
		respond(w, 200, map[string]string{"msg_id": msg, "status": status})
	default:
		fail(w, Invalid)
	}
}
