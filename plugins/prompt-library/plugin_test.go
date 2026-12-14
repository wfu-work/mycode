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
)

type memKV struct {
	data map[string][]byte
}

func (m *memKV) KVGet(_ context.Context, col, key string) ([]byte, int64, bool, error) {
	v, ok := m.data[col+"/"+key]
	return v, 1, ok, nil
}

func (m *memKV) KVPut(_ context.Context, col, key string, val []byte, _ *int64, _ int64) (int64, error) {
	if m.data == nil {
		m.data = map[string][]byte{}
	}
	m.data[col+"/"+key] = append([]byte(nil), val...)
	return 1, nil
}

func TestPromptLibraryManifestAndLifecycle(t *testing.T) {
	plugintest.ValidateManifestFile(t, "manifest.json")

	kv := &memKV{}
	h := plugintest.StartPipeHarness(t, pluginID, func(in io.Reader, out io.Writer) *sidecar.Server {
		return buildServer(in, out, kv)
	})

	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "slot:chat.composer.toolbar", Kind: "slot", SlotID: sdui.SlotChatComposerToolbar})
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "page:prompts", Kind: "page", Route: "prompts"})
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "settings:manage", Kind: "settings"})

	var openResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{PluginID: pluginID, ViewID: "slot:chat.composer.toolbar", ActionID: "open_library"}, &openResp); err != nil {
		t.Fatalf("open_library: %v", err)
	}
	if openResp.OpenPluginTab == nil || openResp.OpenPluginTab.Route != "prompts" {
		t.Fatalf("expected OpenPluginTab prompts, got %+v", openResp.OpenPluginTab)
	}

	// Default card grid view renders prompt-card-grid.
	var initResp sdui.UIResponse
	if err := h.Call("ui.render_view", sdui.ViewRequest{ViewID: "settings:manage", Kind: "settings"}, &initResp); err != nil {
		t.Fatalf("render settings: %v", err)
	}
	rawInit, _ := json.Marshal(initResp.Root)
	if !strings.Contains(string(rawInit), "prompt-card-grid") {
		t.Fatalf("expected default card grid view, got: %s", string(rawInit))
	}

	// Switch to list view and verify prompt-list-card + KV persistence.
	var listResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID:   pluginID,
		ViewID:     "settings:manage",
		ActionID:   "set_view_mode",
		FormValues: map[string]any{"view_mode": float64(viewModeList)},
	}, &listResp); err != nil {
		t.Fatalf("set_view_mode list: %v", err)
	}
	rawList, _ := json.Marshal(listResp.Root)
	if !strings.Contains(string(rawList), "prompt-list-card") || strings.Contains(string(rawList), "prompt-card-grid") {
		t.Fatalf("expected list view card after toggle, got: %s", string(rawList))
	}

	// Switch back to card view.
	var cardResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID:   pluginID,
		ViewID:     "settings:manage",
		ActionID:   "set_view_mode",
		FormValues: map[string]any{"view_mode": float64(viewModeCard)},
	}, &cardResp); err != nil {
		t.Fatalf("set_view_mode card: %v", err)
	}
	rawCard, _ := json.Marshal(cardResp.Root)
	if !strings.Contains(string(rawCard), "prompt-card-grid") {
		t.Fatalf("expected card grid restored, got: %s", string(rawCard))
	}

	// Insert built-in prompt.
	var insResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{PluginID: pluginID, ViewID: "page:prompts", ActionID: "insert:builtin-review"}, &insResp); err != nil {
		t.Fatalf("insert: %v", err)
	}
	if !strings.Contains(insResp.InsertPrompt, "git diff") {
		t.Fatalf("unexpected InsertPrompt: %q", insResp.InsertPrompt)
	}

	// Favorite a built-in template and filter by favorites.
	var favResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{PluginID: pluginID, ViewID: "page:prompts", ActionID: "fav:builtin-commit"}, &favResp); err != nil {
		t.Fatalf("fav: %v", err)
	}
	var favScopeResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{PluginID: pluginID, ViewID: "page:prompts", ActionID: "scope:favorites"}, &favScopeResp); err != nil {
		t.Fatalf("scope:favorites: %v", err)
	}
	rawFav, _ := json.Marshal(favScopeResp.Root)
	if !strings.Contains(string(rawFav), "builtin-commit") || strings.Contains(string(rawFav), "builtin-refactor") {
		t.Fatalf("expected favorites filter to show only builtin-commit, got: %s", string(rawFav))
	}
	// Reset filters.
	if err := h.Call("ui.handle_event", sdui.UIEvent{PluginID: pluginID, ViewID: "page:prompts", ActionID: "reset_filters"}, &favScopeResp); err != nil {
		t.Fatalf("reset_filters: %v", err)
	}

	// Create custom template and verify KV persistence.
	var createResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: pluginID,
		ViewID:   "page:prompts",
		ActionID: "create_template",
		FormValues: map[string]any{
			"title":       "Release Checklist",
			"category":    "Ops",
			"description": "Pre-release verification",
			"body":        "Verify changelog, semver tag, and checksums before release.",
		},
	}, &createResp); err != nil {
		t.Fatalf("create_template: %v", err)
	}
	if createResp.Root == nil || createResp.Toast == nil || createResp.Toast.Tone != sdui.ToneSuccess {
		t.Fatalf("unexpected create response: %+v", createResp)
	}

	raw, _, ok, _ := kv.KVGet(context.Background(), kvCollection, kvCustomListKey)
	if !ok {
		t.Fatal("expected custom templates persisted to KV")
	}
	var saved []PromptTemplate
	if err := json.Unmarshal(raw, &saved); err != nil || len(saved) != 1 || saved[0].Title != "Release Checklist" {
		t.Fatalf("unexpected persisted templates: %+v, err=%v", saved, err)
	}

	// Edit existing custom template.
	var editOpenResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{PluginID: pluginID, ViewID: "page:prompts", ActionID: "edit:" + saved[0].ID}, &editOpenResp); err != nil {
		t.Fatalf("edit open: %v", err)
	}
	var editSaveResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: pluginID,
		ViewID:   "page:prompts",
		ActionID: "save_template",
		FormValues: map[string]any{
			"title":       "Release Checklist v2",
			"category":    "Ops",
			"description": "Updated verification",
			"body":        "Verify changelog, semver tag, signatures, and checksums.",
		},
	}, &editSaveResp); err != nil {
		t.Fatalf("save_template edit: %v", err)
	}
	raw, _, _, _ = kv.KVGet(context.Background(), kvCollection, kvCustomListKey)
	_ = json.Unmarshal(raw, &saved)
	if len(saved) != 1 || saved[0].Title != "Release Checklist v2" {
		t.Fatalf("expected updated custom template title, got: %+v", saved)
	}

	// Delete custom template.
	var delResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{PluginID: pluginID, ViewID: "page:prompts", ActionID: "delete:" + saved[0].ID}, &delResp); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if delResp.Root == nil {
		t.Fatal("expected updated root after delete")
	}
	raw, _, _, _ = kv.KVGet(context.Background(), kvCollection, kvCustomListKey)
	_ = json.Unmarshal(raw, &saved)
	if len(saved) != 0 {
		t.Fatalf("expected 0 custom templates after delete, got %d", len(saved))
	}
}
