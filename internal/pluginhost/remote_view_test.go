package pluginhost

import (
	"context"
	"errors"
	"testing"

	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
)

func TestRemoteViewChecksCurrentDesktopGrant(t *testing.T) {
	for _, role := range []plugin.HostRole{plugin.RoleDesktop, plugin.RoleHeadlessServe} {
		t.Run(string(role), func(t *testing.T) {
			ctx := t.Context()
			m, err := NewManager(ctx, ManagerConfig{Role: role, DataDir: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			defer m.Close(ctx)
			if err = m.Start(ctx); err != nil {
				t.Fatal(err)
			}
			const id = "mycode-remote-view"
			ev := sdui.UIEvent{PluginID: id, ViewID: "settings:remote_view", ActionID: "scan"}
			perms := []plugin.Permission{plugin.PermUISlot, plugin.PermScreenCapture, plugin.PermScreenInput}
			pl := plugin.InstalledPlugin{ID: id, Enabled: true, Manifest: plugin.Manifest{Permissions: perms}}
			called := false
			h := &InProcessHandler{HandleEvent: func(context.Context, sdui.UIEvent) (*sdui.UIResponse, error) {
				called = true
				return &sdui.UIResponse{}, nil
			}}
			for _, grants := range [][]plugin.Permission{perms, perms[:2], perms[:1]} {
				called = false
				pl.GrantedPermissions = grants
				if err := m.RegisterInProcessPlugin(ctx, pl, h); err != nil {
					t.Fatal(err)
				}
				_, err := m.DispatchUIEvent(ctx, ev)
				want := role == plugin.RoleDesktop && len(grants) >= 2
				if called != want || (want && err != nil) || (!want && !errors.Is(err, plugin.ErrPermissionDenied)) {
					t.Fatalf("grants %v: called=%v err=%v", grants, called, err)
				}
				called = false
				enable := ev
				enable.ActionID = "enable-click:nonce"
				_, err = m.DispatchUIEvent(ctx, enable)
				want = role == plugin.RoleDesktop && len(grants) == 3
				if called != want || (want && err != nil) || (!want && !errors.Is(err, plugin.ErrPermissionDenied)) {
					t.Fatalf("input grants %v: called=%v err=%v", grants, called, err)
				}
			}
		})
	}
}
