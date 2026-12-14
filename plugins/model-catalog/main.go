package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/pricing"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

func buildServer(in io.Reader, out io.Writer, svc *catalogService) *sidecar.Server {
	srv := sidecar.NewServer(in, out)
	var bgCancel context.CancelFunc

	srv.OnInit(func(ctx context.Context, _ sidecar.InitParams) error {
		svc.kv = srv.Host()
		svc.notifyUIDelta = func() {
			resp := svc.renderView(sdui.ViewRequest{Kind: "settings", Route: "models"})
			if resp != nil && resp.Root != nil {
				_ = srv.NotifyUIDelta(sdui.NodeDelta{
					TargetNodeID: "mc-root",
					Op:           "replace",
					Node:         resp.Root,
				})
			}
		}
		svc.loadPersisted(ctx)

		bgCtx, cancel := context.WithCancel(context.Background())
		bgCancel = cancel
		// Non-blocking startup sync when local cache is missing or expired.
		if svc.isSyncDue(time.Now()) {
			go func() {
				sctx, scancel := context.WithTimeout(bgCtx, 75*time.Second)
				defer scancel()
				_, _ = svc.syncNow(sctx, false)
			}()
		}
		return nil
	})

	srv.OnShutdown(func() {
		if bgCancel != nil {
			bgCancel()
		}
	})

	srv.Handle("task.cron", func(ctx context.Context, _ json.RawMessage) (any, error) {
		if !svc.isSyncDue(time.Now()) {
			return map[string]any{"ok": true, "skipped": true}, nil
		}
		msg, err := svc.syncNow(ctx, false)
		if err != nil {
			return map[string]any{"ok": false, "error": err.Error()}, nil
		}
		return map[string]any{"ok": true, "message": msg}, nil
	})

	srv.Handle("catalog.sync", func(ctx context.Context, _ json.RawMessage) (any, error) {
		msg, err := svc.syncNow(ctx, true)
		if err != nil {
			return map[string]any{"ok": false, "error": err.Error()}, nil
		}
		return map[string]any{"ok": true, "message": msg}, nil
	})

	srv.Handle("catalog.list", func(_ context.Context, _ json.RawMessage) (any, error) {
		return map[string]any{"models": svc.effectiveModels()}, nil
	})

	srv.Handle("catalog.lookup", func(_ context.Context, params json.RawMessage) (any, error) {
		var p struct {
			Model string `json:"model"`
		}
		if err := json.Unmarshal(params, &p); err != nil || strings.TrimSpace(p.Model) == "" {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: "model is required"}
		}
		return pricing.Lookup(p.Model), nil
	})

	srv.HandleUI(
		func(_ context.Context, req sdui.ViewRequest) (*sdui.UIResponse, error) {
			return svc.renderView(req), nil
		},
		func(ctx context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			return svc.handleUIEvent(ctx, ev), nil
		},
	)
	return srv
}

func main() {
	svc := newCatalogService()
	srv := buildServer(os.Stdin, os.Stdout, svc)
	if err := srv.Serve(context.Background()); err != nil {
		fmt.Fprintf(os.Stderr, "mycode-model-catalog fatal: %v\n", err)
		os.Exit(1)
	}
}
