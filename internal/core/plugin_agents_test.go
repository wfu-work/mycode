package core

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"path/filepath"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/pluginhost"
	"mycode/internal/pluginhost/signing"
)

func TestEngineDynamicPluginAgentCatalogAndBusEvents(t *testing.T) {
	ctx := context.Background()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}

	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir:          t.TempDir(),
		Role:             plugin.RoleHeadlessServe,
		TrustedKeys:      []ed25519.PublicKey{pub},
		RequireSignature: true,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close(ctx)

	reg := agent.NewDefaultRegistry()
	eng, err := NewEngine(Options{
		PrefsPath:     filepath.Join(t.TempDir(), "preferences.json"),
		Registry:      reg,
		PluginManager: mgr,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	_, _, events, unsub := eng.Bus().Subscribe(0)
	defer unsub()

	mf := plugin.Manifest{
		ID:          "official-acme-headless",
		Name:        sdui.LocalizedText{"en": "Acme Headless"},
		Version:     "1.0.0",
		Runtime:     plugin.RuntimeACPSpec,
		Permissions: []plugin.Permission{plugin.PermAgentProvider},
		Agent: &plugin.AgentManifestSpec{
			ProviderID:  "acme-headless",
			DisplayName: "Acme Headless",
			Label:       "Acme Headless CLI",
			Binary:      "acme-headless-bin",
			SortOrder:   300,
			ACP:         &plugin.ACPSpec{Args: []string{"--acp"}},
			DefaultModels: []plugin.ModelChoiceSpec{
				{ID: "acme-max", Label: "Acme Max"},
			},
			Permissions: []plugin.PermissionChoiceSpec{
				{ID: "ask", Label: sdui.LocalizedText{"en": "Ask Always", "zh-Hans": "始终询问"}},
				{ID: "auto", Label: sdui.LocalizedText{"en": "Auto Run"}},
			},
		},
	}
	if err := signing.SignManifest(&mf, priv); err != nil {
		t.Fatalf("SignManifest: %v", err)
	}
	raw, _, err := signing.BuildArchiveBytes(mf, nil)
	if err != nil {
		t.Fatalf("BuildArchiveBytes: %v", err)
	}

	if _, err := mgr.InstallFromArchive(ctx, bytes.NewReader(raw), pluginhost.InstallOptions{Enable: true}); err != nil {
		t.Fatalf("InstallFromArchive: %v", err)
	}

	// Verify SSE event bus received agents.changed.
	gotAgentsChanged := false
	deadline := time.After(2 * time.Second)
	for !gotAgentsChanged {
		select {
		case ev := <-events:
			if ev.Kind == "agents.changed" {
				gotAgentsChanged = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for agents.changed event on core EventBus")
		}
	}

	// Verify Snapshot().Agents dynamically includes the plugin agent with its models & permissions.
	snap := eng.Snapshot()
	var found *AgentInfo
	for i := range snap.Agents {
		if snap.Agents[i].ID == "acme-headless" {
			found = &snap.Agents[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("expected acme-headless in Snapshot().Agents")
	}
	if found.Name != "Acme Headless" || !found.Enabled || len(found.Models) != 1 || found.Models[0].ID != "acme-max" {
		t.Fatalf("unexpected plugin AgentInfo: %+v", *found)
	}
	if len(found.Permissions) != 2 || found.Permissions[0].Label != "Ask Always" {
		t.Fatalf("unexpected plugin Permissions: %+v", found.Permissions)
	}
	if NormalizeProvider("acme-headless") != agent.Provider("acme-headless") {
		t.Fatalf("NormalizeProvider should preserve plugin provider IDs")
	}

	// Disabling the plugin removes it immediately from Snapshot().Agents.
	if err := mgr.SetEnabled(ctx, "official-acme-headless", false); err != nil {
		t.Fatalf("SetEnabled(false): %v", err)
	}
	snap2 := eng.Snapshot()
	for _, a := range snap2.Agents {
		if a.ID == "acme-headless" {
			t.Fatalf("expected acme-headless to be removed from Snapshot().Agents after disable")
		}
	}
}
