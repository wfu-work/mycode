package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	mp "github.com/wfu/mycode/sdk/mobilepush"
	"github.com/wfu/mycode/sdk/mobilepush/dispatch"
)

type headlessPush struct {
	service *mp.Service
	worker  *dispatch.Worker
}

// Read once, before serving. Neither process arguments nor the environment
// inherited by agent subprocesses need to contain the server secret.
func loadPushConfig(path string) (mp.Config, error) {
	var cfg mp.Config
	f, err := os.Open(path)
	if err != nil {
		return cfg, fmt.Errorf("open MyPush configuration: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 16384 || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
		return cfg, errors.New("MyPush requires a private configuration file (chmod 600, up to 16 KiB)")
	}
	var data struct {
		mp.Config
		Secret string `json:"app_secret"`
	}
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if dec.Decode(&data) != nil || dec.Decode(&struct{}{}) != io.EOF {
		return cfg, mp.Invalid
	}
	cfg = data.Config
	cfg.Secret = data.Secret
	cfg.ServerURL = strings.TrimRight(cfg.ServerURL, "/")
	if !cfg.Valid() {
		return mp.Config{}, errors.New("invalid MyPush configuration")
	}
	return cfg, nil
}

// Only the standalone CLI calls this, never the desktop bridge or its embedded
// daemon. LAN and Relay share this single queue and persistent pairing store.
func (s *Server) enableMobilePush(cfg mp.Config) error {
	if !cfg.Valid() || s.push != nil || s.auth.path == "" || s.engine.Bus() == nil {
		return mp.Invalid
	}
	dir := filepath.Dir(s.auth.path)
	svc, err := mp.Open(filepath.Join(dir, "mypush-bindings.json"))
	if err != nil {
		return err
	}
	svc.Configure(cfg)
	for id := range svc.Subscribers() {
		if !s.auth.paired(id) {
			if err := svc.Forget(id); err != nil {
				return err
			}
		}
	}
	worker, err := dispatch.Start(dir, dispatch.Host{
		Service: svc, Current: func(context.Context) (*mp.Service, error) { return svc, nil },
		Paired: s.auth.paired, Source: pushSource{s}, Report: func(code string) { fmt.Fprintln(os.Stderr, "MyPush:", code) },
	})
	if err != nil {
		return err
	}
	s.push = &headlessPush{svc, worker}
	s.auth.mu.Lock()
	s.auth.onRemoved = func(id string) { _ = svc.Forget(id); worker.Wake() }
	s.auth.mu.Unlock()
	return nil
}

func (s *Server) handleMobilePush(w http.ResponseWriter, r *http.Request) {
	if s.push == nil {
		writeJSONError(w, 404, "disabled")
		return
	}
	if !dispatch.Trusted(r) {
		writeJSONError(w, 403, "mypush_https_required")
		return
	}
	dev, err := s.auth.Authenticate(extractBearerToken(r))
	if err != nil || !s.auth.paired(dev.ID) {
		writeJSONError(w, 401, "unauthorized")
		return
	}
	s.push.worker.Handle(w, r, s.push.service, dev.ID)
}
