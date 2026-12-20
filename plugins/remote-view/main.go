package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"slices"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"

	"mycode-plugin-remote-view/internal/capture"
	"mycode-plugin-remote-view/internal/stream"
)

const pluginID = "mycode-remote-view"
const viewID = "settings:remote_view"

func server(in io.Reader, out io.Writer, panel *settingsPanel) *sidecar.Server {
	srv := sidecar.NewServer(in, out)
	// Never expose the preview namespace via the generic plugin RPC bridge.
	authorized := func() bool {
		v := srv.InitInfo()
		return v.PluginID == pluginID && slices.Contains(v.Permissions, string(sidecar.PermScreenCapture))
	}
	panel.share = &sharing{
		trusted: capture.Trusted,
		requestInput: func(ctx context.Context) error {
			// The AX prompt is asynchronous and macOS may suppress repeats.
			// Always take the local user to the actual permission switch.
			capture.RequestAccessibility()
			return exec.CommandContext(ctx, "/usr/bin/open", "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility").Run()
		},
		snapshot: capture.Snapshot,
		press:    capture.Press,
		perform:  capture.Perform,
		permitted: func() bool {
			return authorized() && slices.Contains(srv.InitInfo().Permissions, string(sidecar.PermScreenInput))
		},
		paired: func(ctx context.Context, id string) bool {
			var list []device
			return srv.Host().Call(ctx, "host.remote.view", map[string]bool{"input": true}, &list) == nil && slices.ContainsFunc(list, func(d device) bool { return d.Mobile && d.ID == id })
		},
		network: func(ctx context.Context, ttl time.Duration) (stream.Pair, error) {
			cfg, err := srv.Host().ConfigGet(ctx, "")
			if err != nil {
				return stream.Pair{}, err
			}
			return stream.NewPair(cfg, ttl)
		},
		answer: func(ctx context.Context, w capture.Window, offer string, network stream.Network, monitor *stream.Monitor, control stream.Control, end func()) (string, error) {
			return stream.Sender{Control: control, Source: capture.Stream, Network: network, Monitor: monitor}.Answer(ctx, w, offer, end)
		},
		devices: func(ctx context.Context) ([]device, error) {
			var devices []device
			err := srv.Host().Call(ctx, "host.remote.view", struct{}{}, &devices)
			return devices, err
		},
	}
	panel.share.unlocked = capture.Unlocked
	panel.share.desktop = &desktopAccess{
		list: panel.list, displays: panel.displays, thumbnail: capture.Thumbnail, slots: make(chan struct{}, 2),
		read: func(ctx context.Context) ([]byte, error) {
			data, _, _, err := srv.Host().KVGet(ctx, "desktop", "policy")
			return data, err
		},
		write: func(ctx context.Context, data []byte) error {
			_, err := srv.Host().KVPut(ctx, "desktop", "policy", data, nil, 0)
			return err
		},
		notify: func(body string) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = srv.Host().Notify(ctx, "remote-desktop", body, sdui.ToneAccent)
		},
	}
	srv.OnShutdown(func() { panel.share.end(nil) })
	srv.Handle("preview.signal", func(ctx context.Context, params json.RawMessage) (any, error) {
		if !authorized() {
			return nil, errView
		}
		return panel.share.signal(ctx, params)
	})
	srv.HandleUI(func(ctx context.Context, req sdui.ViewRequest) (*sdui.UIResponse, error) {
		if req.Kind != "settings" || req.ViewID != viewID {
			return nil, errView
		}
		return panel.handle(ctx, authorized(), "")
	}, func(ctx context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
		if ev.PluginID != pluginID || ev.ViewID != viewID || ev.ActionID == "" {
			return nil, errView
		}
		return panel.handle(ctx, authorized(), ev.ActionID)
	})
	return srv
}

func main() {
	panel := &settingsPanel{
		icon: capture.AppIcon, displays: capture.Displays, status: capture.Status, request: capture.RequestPermission,
		list: func(ctx context.Context) ([]capture.Window, error) { return capture.Windows(ctx, false) },
	}
	if err := server(os.Stdin, os.Stdout, panel).Serve(context.Background()); err != nil {
		os.Exit(1)
	}
}
