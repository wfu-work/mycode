package main

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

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
		return server(in, out, &diagnostics{status: func() (bool, error) { t.Error("permission check escaped grant gate"); return false, nil }})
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

func TestLocalSelectionScope(t *testing.T) {
	var allowed bool
	var probes, scans, requests int
	w := capture.Window{PID: 12, ID: 34, App: "Editor", Title: "private document"}
	d := diagnostics{
		status:  func() (bool, error) { return allowed, nil },
		request: func() { requests++; allowed = true },
		list:    func(context.Context) ([]capture.Window, error) { scans++; return []capture.Window{w}, nil },
		probe: func(ctx context.Context, got capture.Window) (capture.Stats, error) {
			probes++
			if got != w {
				t.Errorf("wrong window %+v", got)
			}
			if probes == 2 {
				return capture.Stats{}, capture.ErrSuspended
			}
			return capture.Stats{FirstFrameMS: 123, Frames: 50}, nil
		},
	}
	run := func(action, want string) string {
		t.Helper()
		r, err := d.handle(t.Context(), true, action)
		if err != nil {
			t.Fatal(err)
		}
		return checkPanel(t, r, want)
	}
	run("", i18n.Labels["permission"]["en"])
	run("scan", i18n.Labels["permission"]["en"])
	if scans+requests+probes != 0 {
		t.Fatal("implicit capture/access request")
	}
	run("grant", i18n.Labels["scan"]["en"])
	run("", i18n.Labels["scan"]["en"])
	if requests != 1 || scans+probes != 0 {
		t.Fatal("grant must not scan")
	}
	const selectID = "test:12-34"
	stale := i18n.Labels["stale"]["en"]
	run(selectID, stale)
	run("scan", w.Title)
	run("test:12-35", stale)
	d.expiry = time.Now().Add(-time.Second)
	run(selectID, stale)
	run("scan", w.Title)
	if r, err := d.handle(t.Context(), false, selectID); err != nil || r == nil {
		t.Fatal("grant revoked")
	}
	run(selectID, stale)
	run("scan", selectID)
	if text := run(selectID, "123 ms"); strings.Contains(text, w.Title) {
		t.Fatal("result leaked title")
	}
	run(selectID, stale)
	run("scan", selectID)
	run(selectID, i18n.Labels["paused"]["en"])
	if probes != 2 {
		t.Fatalf("unexpected capture count %d", probes)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	run("scan", i18n.Labels["busy"]["en"])
}

func TestGroupPickerBoundsAndLocalConsent(t *testing.T) {
	phone := device{ID: "a", Name: "test"}
	windows := make([]capture.Window, 70)
	for i := range windows {
		windows[i] = capture.Window{ID: uint32(i + 1), PID: 7, App: "Editor"}
	}
	d := diagnostics{
		share:  &sharing{devices: func(context.Context) ([]device, error) { return []device{phone}, nil }},
		status: func() (bool, error) { return true, nil },
		displays: func(context.Context) ([]capture.Window, error) {
			return []capture.Window{{Display: 7, App: "Display"}}, nil
		},
		list: func(context.Context) ([]capture.Window, error) { return windows, nil },
	}
	defer d.share.end(nil)
	show := func(action, label string) {
		t.Helper()
		panel, err := d.handle(t.Context(), true, action)
		if err != nil {
			t.Fatal(err)
		}
		checkPanel(t, panel, i18n.Labels[label]["en"])
	}
	find := func(n int) string {
		t.Helper()
		for k, i := range d.groupKeys {
			if i == n {
				return k
			}
		}
		t.Fatalf("missing action %d", n)
		return ""
	}
	show("group", "displayWarn")
	if len(d.groupKeys) != 64 {
		t.Fatal("unbounded source list")
	}
	old := find(0)
	show(old, "displayWarn")
	show(old, "stale")
	for i := 1; i <= 6; i++ {
		show(find(i), "group")
	}
	if len(d.selectedGroup) != 6 {
		t.Fatal("wrong selection limit")
	}
	show(find(-1), "pick")
	for key := range d.phones {
		show(key, "displayWarn")
		break
	}
	if len(d.policies) != 3 {
		t.Fatal("expected timed options only")
	}
	for key, policy := range d.policies {
		if !policy.resumable {
			t.Fatal("multi-source allowed for single-use grant")
		}
		show(key, "allowed")
		break
	}
	if sources := d.share.handle(signal{Op: "sources", Device: "a"}).Body.(map[string]any)["sources"].([]source); len(sources) != 1 || len(sources[0].Choices) != 6 {
		t.Fatal("wrong shared sources")
	}
	show("stop", "group")
	show("network-check", "networkError")
}
