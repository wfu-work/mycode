package main

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/wfu/mycode/sdk/plugin-go/plugintest"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
	"mycode-plugin-remote-view/internal/capture"
	"mycode-plugin-remote-view/internal/i18n"
)

func checkPanel(t *testing.T, r *sdui.UIResponse, want string) string {
	t.Helper()
	if err := sdui.ValidateTree(r.Root); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(r)
	encodedWant, _ := json.Marshal(want)
	if err != nil || !strings.Contains(string(b), string(encodedWant)) {
		t.Fatalf("expected %q, err=%v", want, err)
	}
	return string(b)
}

func TestSettingsContract(t *testing.T) {
	plugintest.ValidateManifestFile(t, "manifest.json")
	if !sidecar.IsHighRiskPermission(sidecar.PermScreenCapture) || !sidecar.IsHighRiskPermission(sidecar.PermScreenInput) {
		t.Fatal("capture must require explicit opt-in")
	}
	for key, words := range i18n.Labels {
		for _, locale := range i18n.Locales {
			if words[locale] == "" {
				t.Fatalf("missing %s/%s", locale, key)
			}
		}
	}
	h := plugintest.StartPipeHarness(t, pluginID, func(in io.Reader, out io.Writer) *sidecar.Server {
		return server(in, out, &settingsPanel{status: func() (bool, error) { t.Error("permission check escaped grant gate"); return false, nil }})
	})
	r := plugintest.RunUICompliance(t, h, sdui.ViewRequest{Kind: "settings", ViewID: viewID})
	checkPanel(t, r, i18n.Labels["denied"]["en"])
	var response sdui.UIResponse
	ev := sdui.UIEvent{PluginID: pluginID, ViewID: viewID, ActionID: "scan"}
	if err := h.Call("ui.handle_event", ev, &response); err != nil {
		t.Fatal(err)
	}
	checkPanel(t, &response, i18n.Labels["denied"]["en"])
	ev.ViewID = "page:main"
	if err := h.Call("ui.handle_event", ev, &response); err == nil {
		t.Fatal("accepted non-settings event")
	}
}

func TestNoDesktopPickerOrTimedGrants(t *testing.T) {
	f := newDesktop(t, []byte(trustedDesktop))
	f.panelUI.list = func(context.Context) ([]capture.Window, error) {
		t.Fatal("enumerated windows on home screen")
		return nil, nil
	}
	for action, want := range map[string]string{"": "ready", "group": "stale", "scan": "stale", "share": "stale", "share:45-1": "stale", "enable-click:old": "stale", "trust60": "stale", "network-check": "networkError"} {
		body := checkPanel(t, f.show(t, action), i18n.Labels[want]["en"])
		for _, text := range []string{"Demo", "private window", "10 min", "60 min", "Share window", "选择手机", `"选择窗口"`, "仅同步会话", "选择授权时长", "整屏与多窗口"} {
			if strings.Contains(body, text) {
				t.Fatalf("unexpected %q in %s", text, action)
			}
		}
	}
	if f.current != nil {
		t.Fatal("settings started a stream")
	}
}

func TestSystemPermissionAndReadOnlyFallback(t *testing.T) {
	f := newDesktop(t, nil)
	prompts := 0
	f.panelUI.status = func() (bool, error) { return prompts > 0, nil }
	f.panelUI.request = func() { prompts++ }
	checkPanel(t, f.show(t, ""), i18n.Labels["permission"]["en"])
	checkPanel(t, f.show(t, "grant"), i18n.Labels["ready"]["en"])
	f.permitted = func() bool { return false }
	checkPanel(t, f.show(t, ""), i18n.Labels["inputGrant"]["en"])
	if f.catalog(t).Control != "" {
		t.Fatal("offered input without permission")
	}
	f.permitted = func() bool { return true }
	f.sharing.trusted = func() bool { return false }
	f.requestInput = func(context.Context) error { prompts++; return nil }
	checkPanel(t, f.show(t, "request-input:stale"), i18n.Labels["stale"]["en"])
	v := f.catalog(t)
	if prompts != 1 || v.Control == "" {
		t.Fatal("automatic permission prompt or control")
	}
	session := f.open(t, v.Items[2].ID)
	if f.current.input != nil {
		t.Fatal("expected read only")
	}
	checkPanel(t, f.show(t, ""), i18n.Labels["accessibility"]["en"])
	checkPanel(t, f.show(t, "request-input:settings"), i18n.Labels["inputOpened"]["en"])
	if prompts != 2 {
		t.Fatal("missing local permission prompt")
	}
	f.sharing.trusted = func() bool { return true }
	status, _ := f.control(f.current, session, []byte(`{"op":"status","input_v2":true}`))
	if !status.(result).Allowed || !status.(result).Extended {
		t.Fatal("did not enable input on existing peer")
	}
	f.send(t, signal{Op: "close", Session: session})
	f.open(t, f.catalog(t).Items[2].ID)
	if f.current.input == nil {
		t.Fatal("did not enable input after reconnect")
	}
	checkPanel(t, f.show(t, ""), i18n.Labels["live"]["en"])
	f.show(t, "stop")
	if f.current != nil {
		t.Fatal("did not stop from title bar")
	}
}

func TestSyncUnavailableAndStaleClipboardAction(t *testing.T) {
	f := newDesktop(t, nil)
	v := f.catalog(t)
	session := f.open(t, v.Items[1].ID)
	f.show(t, "")
	f.send(t, signal{Op: "close", Session: session})
	f.open(t, v.Items[2].ID)
	f.choose(t, "clipboard")
	if f.current.clipboard {
		t.Fatal("enabled on wrong peer")
	}
	f.disconnectLocal()
	f.devices = func(context.Context) ([]device, error) { return []device{{ID: "old"}}, nil }
	checkPanel(t, f.show(t, ""), i18n.Labels["upgrade"]["en"])
	f.devices = func(context.Context) ([]device, error) { return nil, io.EOF }
	checkPanel(t, f.show(t, ""), i18n.Labels["noPhone"]["en"])
	if r := f.send(t, signal{Op: "sources"}); r.Body.(map[string]any)["reason"] != "unpaired" {
		t.Fatal("sync failure allowed access")
	}
}

func TestClipboardSwitchResetsForNewPeer(t *testing.T) {
	f := newDesktop(t, nil)
	src := f.catalog(t).Items[1].ID
	first := f.open(t, src)
	rev := func(want bool) int {
		for _, node := range f.show(t, "").Root.Children {
			if node.ID == "clipboard" && node.Props["checked"] == want {
				return node.Props["value_rev"].(int)
			}
		}
		t.Fatal("missing clipboard state")
		return 0
	}
	off := rev(false)
	f.choose(t, "clipboard")
	on := rev(true)
	f.send(t, signal{Op: "close", Session: first})
	f.open(t, src)
	if next := rev(false); next <= on || on <= off {
		t.Fatal("viewer could retain the old switch value")
	}
}

func TestAccessibilitySettingsFailureAndGrantGate(t *testing.T) {
	f := newDesktop(t, nil)
	f.sharing.trusted = func() bool { return false }
	requests := 0
	f.requestInput = func(context.Context) error { requests++; return context.Canceled }
	checkPanel(t, f.show(t, ""), "request-input:settings")
	checkPanel(t, f.show(t, "request-input:settings"), i18n.Labels["inputOpenFailed"]["en"])
	f.permitted = func() bool { return false }
	checkPanel(t, f.show(t, "request-input:settings"), i18n.Labels["inputGrant"]["en"])
	if requests != 1 {
		t.Fatal("unexpected permission request", requests)
	}
}

func TestLocalAppRowsDeduplicateAndRetainExclusions(t *testing.T) {
	f := newDesktop(t, nil)
	f.windows = f.windows[:3]
	f.windows[1].App = f.windows[0].App
	f.windows[2].Bundle = f.windows[0].Bundle
	f.windows[2].App = f.windows[0].App
	calls := 0
	f.panelUI.icon = func(bundle string, pid int32) string {
		calls++
		return "data:image/png;base64,localIcon"
	}
	f.show(t, "")
	f.choose(t, "exclude")
	if calls != 2 {
		t.Fatalf("queried icons %d times", calls)
	}
	f.choose(t, "block")
	var reload string
	for k, a := range f.panelUI.commands {
		if a.op == "exclude" {
			reload = k
		}
	}
	body := checkPanel(t, f.show(t, reload), "1 / 2")
	if calls != 2 || strings.Count(body, "localIcon") != 2 || !strings.Contains(body, "com.example.2") ||
		!strings.Contains(body, "state_label") || strings.Contains(body, "private window") {
		t.Fatal("app grouping, disambiguation or icon cache failed")
	}
	if strings.Contains(string(f.saved), "localIcon") {
		t.Fatal("saved local icon in policy")
	}
	b, _ := json.Marshal(f.catalog(t))
	if strings.Contains(string(b), "localIcon") || strings.Contains(string(b), "com.example.") {
		t.Fatal("leaked app metadata")
	}
	f.windows = nil
	f.choose(t, "unblock")
	checkPanel(t, f.show(t, reload), i18n.Labels["stale"]["en"])
	if strings.Contains(string(f.saved), "com.example.1") {
		t.Fatal("could not restore closed app")
	}
}
