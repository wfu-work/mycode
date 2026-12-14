package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

type notifyPlugin struct {
	mu               sync.RWMutex
	kv               kvBackend
	channels         map[channelKind]channelConfig
	triggers         triggerConfig
	stats            deliveryStats
	history          []deliveryRecord
	ui               uiState
	client           *http.Client
	allowCustomHosts bool
}

func newNotifyPlugin() *notifyPlugin {
	return &notifyPlugin{
		channels: make(map[channelKind]channelConfig),
		triggers: defaultTriggers(),
		ui: uiState{
			SelectedChannel: channelFeishu,
		},
		client: &http.Client{Timeout: 8 * time.Second},
	}
}

func buildServer(in io.Reader, out io.Writer, impl *notifyPlugin) *sidecar.Server {
	if impl == nil {
		impl = newNotifyPlugin()
	}
	srv := sidecar.NewServer(in, out)
	srv.OnInit(func(ctx context.Context, init sidecar.InitParams) error {
		impl.kv = srv.Host()
		impl.loadPersisted(ctx)
		if len(init.Config) > 0 {
			impl.applyConfig(init.Config)
			impl.savePersisted(ctx)
		}
		return nil
	})
	srv.HandleHook(impl.handleHook)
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
	srv := buildServer(os.Stdin, os.Stdout, newNotifyPlugin())
	if err := srv.Serve(context.Background()); err != nil {
		fmt.Fprintf(os.Stderr, "mycode-notify-bots fatal: %v\n", err)
		os.Exit(1)
	}
}
