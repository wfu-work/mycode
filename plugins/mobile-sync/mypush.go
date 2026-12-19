package main

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/wfu/mycode/sdk/mobilepush"
	"github.com/wfu/mycode/sdk/mobilepush/dispatch"
)

type pushSettings func(context.Context, string) (map[string]any, error)

func centerConfig(raw map[string]any) mobilepush.Config {
	enabled, _ := raw["mypush_enabled"].(bool)
	if !enabled {
		return mobilepush.Config{}
	}
	get := func(k string) string { v, _ := raw[k].(string); return strings.TrimSpace(v) }
	return mobilepush.Config{
		ServerURL: strings.TrimRight(get("mypush_url"), "/"), AppID: get("mypush_app_id"),
		ClientKey: get("mypush_client_key"), Secret: get("mypush_app_secret"),
	}
}

// The sidecar can be upgraded without moving the pairing file. Keep its
// subscriptions next to the pairing store, outside versioned plugin extracts.
func (g *mobileGateway) openPush(auth *deviceAuthStore) {
	path := ""
	if auth.path != "" {
		path = filepath.Join(filepath.Dir(auth.path), "mypush-bindings.json")
	}
	// Keep LAN and Relay available if the subscription file is unreadable.
	svc, err := mobilepush.Open(path)
	if err != nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.push != nil && g.auth == auth {
		return
	}
	svc.EnableDetached()
	g.push = svc
	auth.mu.Lock()
	auth.onRemoved = func(id string) { _ = svc.Forget(id) }
	auth.mu.Unlock()
}

// ConfigGet reads the current decrypted policy, including changes made since
// plugin.init. Never persist this map in gateway-state or include it in Status.
func (g *mobileGateway) pushService(ctx context.Context) (*mobilepush.Service, error) {
	g.mu.RLock()
	svc, read := g.push, g.readPushSettings
	g.mu.RUnlock()
	if svc == nil || read == nil {
		return nil, mobilepush.Off
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	raw, err := read(ctx, "")
	if err != nil {
		return nil, mobilepush.Unavailable
	}
	svc.Configure(centerConfig(raw))
	return svc, nil
}

func (g *mobileGateway) handlePush(auth *deviceAuthStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !dispatch.Trusted(r) {
			writeJSONErr(w, http.StatusForbidden, "mypush_https_required")
			return
		}
		dev, err := auth.Authenticate(extractBearer(r))
		if err != nil {
			writeJSONErr(w, 401, "unauthorized")
			return
		}
		svc, err := g.pushService(r.Context())
		if err != nil {
			writeJSONErr(w, 503, "mypush_unavailable")
			return
		}
		if !auth.paired(dev.ID) {
			writeJSONErr(w, 401, "unauthorized")
			return
		}
		g.mu.RLock()
		worker := g.worker
		g.mu.RUnlock()
		worker.Handle(w, r, svc, dev.ID)
	}
}

func (g *mobileGateway) testPush(ctx context.Context, id string) error {
	svc, err := g.pushService(ctx)
	if err != nil {
		return err
	}
	g.mu.RLock()
	auth := g.auth
	g.mu.RUnlock()
	if auth == nil || !auth.paired(id) {
		return mobilepush.Unbound
	}
	_, err = svc.SendTest(ctx, id, "")
	return err
}
