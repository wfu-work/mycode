package main

import (
	"context"
	"io"
	"sync"
	"testing"

	"github.com/wfu/mycode/sdk/plugin-go/plugintest"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

type memKV struct {
	mu   sync.Mutex
	data map[string][]byte
}

func newMemKV() *memKV { return &memKV{data: map[string][]byte{}} }

func (m *memKV) KVGet(_ context.Context, col, key string) ([]byte, int64, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.data[col+"|"+key]
	return v, 1, ok, nil
}

func (m *memKV) KVPut(_ context.Context, col, key string, val []byte, _ *int64, _ int64) (int64, error) {
	m.mu.Lock()
	m.data[col+"|"+key] = append([]byte(nil), val...)
	m.mu.Unlock()
	return 1, nil
}

func TestUICustomizeDynamicPatchesPresetsAndSDUICompliance(t *testing.T) {
	plugintest.ValidateManifestFile(t, "manifest.json")

	impl := newCustomizePlugin()
	impl.kv = newMemKV()

	h := plugintest.StartPipeHarness(t, "mycode-ui-customize", func(in io.Reader, out io.Writer) *sidecar.Server {
		s := buildServer(in, out, impl)
		s.OnInit(nil)
		return s
	})

	// 1. Default state emits zero invasive overrides (clean factory experience).
	var patchResp struct {
		Patches []sdui.UIPatch `json:"patches"`
	}
	if err := h.Call("ui.get_patches", map[string]any{}, &patchResp); err != nil {
		t.Fatalf("ui.get_patches default: %v", err)
	}
	if len(patchResp.Patches) != 0 {
		t.Fatalf("expected 0 default patches, got %d", len(patchResp.Patches))
	}

	// 2. Initial SDUI compliance check.
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "settings:customize", Kind: "settings", Route: "customize"})

	ctx := context.Background()

	// 3. Apply Studio preset -> triggers RefreshHost and emits validated live patches.
	resp := impl.handleUIEvent(ctx, sdui.UIEvent{ViewID: "settings:customize", ActionID: "apply_preset:studio"})
	if len(resp.RefreshHost) == 0 {
		t.Fatalf("expected RefreshHost on preset apply")
	}
	if err := h.Call("ui.get_patches", map[string]any{}, &patchResp); err != nil {
		t.Fatalf("ui.get_patches after studio preset: %v", err)
	}
	if len(patchResp.Patches) < 3 {
		t.Fatalf("expected >=3 patches for studio preset, got %+v", patchResp.Patches)
	}
	for _, p := range patchResp.Patches {
		if err := sdui.ValidatePatch(p); err != nil {
			t.Fatalf("invalid emitted patch %q: %v", p.ID, err)
		}
	}

	// 4. Exercise all 4 tabs, custom hex validation, sidebar & welcome customization, and reset_all.
	events := []sdui.UIEvent{
		{ViewID: "settings:customize", ActionID: "pick_accent", FormValues: map[string]any{"uc_accent_preset": 1.0}},
		{ViewID: "settings:customize", ActionID: "save_brand", FormValues: map[string]any{"uc_hex_light": "not-hex", "uc_hex_dark": "#112233"}},
		{ViewID: "settings:customize", ActionID: "save_brand", FormValues: map[string]any{"uc_hex_light": "#0EA5E9", "uc_hex_dark": "#38BDF8", "uc_app_name": "Acme Code", "uc_footer_text": "Acme"}},
		{ViewID: "settings:customize", ActionID: "switch_tab", FormValues: map[string]any{"uc_active_tab": 1.0}},
		{ViewID: "settings:customize", ActionID: "save_sidebar", FormValues: map[string]any{"uc_ren_projects": "Repos", "uc_hide_chats": true, "uc_ren_new_chat": "New Task", "uc_hide_scheduled": true}},
		{ViewID: "settings:customize", ActionID: "switch_tab", FormValues: map[string]any{"uc_active_tab": 2.0}},
		{ViewID: "settings:customize", ActionID: "save_welcome", FormValues: map[string]any{"uc_wel_title": "Ready to Ship", "uc_wel_subtitle": "Custom Subtitle", "uc_prompt_1": "Audit auth", "uc_hide_shortcuts": true}},
		{ViewID: "settings:customize", ActionID: "switch_tab", FormValues: map[string]any{"uc_active_tab": 3.0}},
		{ViewID: "settings:customize", ActionID: "apply_preset:zen"},
	}
	for _, ev := range events {
		r := impl.handleUIEvent(ctx, ev)
		if r == nil || r.Root == nil {
			t.Fatalf("nil SDUI response for %q", ev.ActionID)
		}
		if err := sdui.ValidateTree(r.Root); err != nil {
			t.Fatalf("ValidateTree failed for %q: %v", ev.ActionID, err)
		}
	}

	// 5. Verify KV persistence reloads cleanly.
	reloaded := newCustomizePlugin()
	reloaded.kv = impl.kv
	reloaded.loadPersisted(ctx)
	if reloaded.cfg.AccentPreset != "slate" || !reloaded.cfg.HidePrompts || !reloaded.cfg.HideShortcuts {
		t.Fatalf("expected zen preset persisted in KV, got %+v", reloaded.cfg)
	}

	// 6. Verify reset_all restores 0 patches cleanly.
	rReset := impl.handleUIEvent(ctx, sdui.UIEvent{ViewID: "settings:customize", ActionID: "reset_all"})
	if len(rReset.RefreshHost) == 0 {
		t.Fatalf("expected RefreshHost on reset_all")
	}
	if got := impl.cfg.buildPatches(); len(got) != 0 {
		t.Fatalf("expected 0 patches after reset_all, got %+v", got)
	}
}
