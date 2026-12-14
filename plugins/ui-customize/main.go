package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sync"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

type customizePlugin struct {
	mu  sync.RWMutex
	kv  kvBackend
	cfg customizeConfig
	ui  uiState
}

func newCustomizePlugin() *customizePlugin {
	return &customizePlugin{
		cfg: defaultCustomizeConfig(),
	}
}

func buildServer(in io.Reader, out io.Writer, impl *customizePlugin) *sidecar.Server {
	if impl == nil {
		impl = newCustomizePlugin()
	}
	srv := sidecar.NewServer(in, out)
	srv.OnInit(func(ctx context.Context, _ sidecar.InitParams) error {
		impl.kv = srv.Host()
		impl.loadPersisted(ctx)
		return nil
	})
	srv.Handle("ui.get_patches", func(_ context.Context, _ json.RawMessage) (any, error) {
		impl.mu.RLock()
		cfg := impl.cfg
		impl.mu.RUnlock()
		return map[string]any{"patches": cfg.buildPatches()}, nil
	})
	srv.HandleUI(
		func(_ context.Context, req sdui.ViewRequest) (*sdui.UIResponse, error) {
			return impl.renderView(req), nil
		},
		func(ctx context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			return impl.handleUIEvent(ctx, ev), nil
		},
	)
	return srv
}

func main() {
	srv := buildServer(os.Stdin, os.Stdout, newCustomizePlugin())
	if err := srv.Serve(context.Background()); err != nil {
		fmt.Fprintf(os.Stderr, "mycode-ui-customize fatal: %v\n", err)
		os.Exit(1)
	}
}
