package pluginhost

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"strings"
	"testing"

	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/pluginhost/signing"
)

func TestPluginSecretsEncryptedAtRestAndDecryptedAtRuntime(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()

	pub, priv, err := signing.GenerateKeyPair()
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	mf := plugin.Manifest{
		ID:          "secret-webhook-test",
		Name:        sdui.LocalizedText{"en": "Secret Webhook"},
		Version:     "1.0.0",
		Runtime:     plugin.RuntimeUIPatch,
		Permissions: []plugin.Permission{plugin.PermUIPatch},
		ConfigSchema: []plugin.ConfigField{
			{Key: "channel", Label: sdui.LocalizedText{"en": "Channel"}, Type: "string", Secret: false},
			{Key: "webhook_url", Label: sdui.LocalizedText{"en": "Webhook URL"}, Type: "string", Secret: true},
		},
	}
	if err := signing.SignPackage(&mf, nil, priv); err != nil {
		t.Fatalf("sign: %v", err)
	}
	archive, _, err := signing.BuildArchiveBytes(mf, nil)
	if err != nil {
		t.Fatalf("build archive: %v", err)
	}

	mgr1, err := NewManager(ctx, ManagerConfig{
		DataDir:          dataDir,
		Role:             plugin.RoleDesktop,
		TrustedKeys:      []ed25519.PublicKey{pub},
		RequireSignature: true,
	})
	if err != nil {
		t.Fatalf("NewManager #1: %v", err)
	}
	inst, err := mgr1.InstallFromArchive(ctx, bytes.NewReader(archive), InstallOptions{
		Enable: true,
		ConfigPlain: map[string]any{
			"channel":     "feishu",
			"webhook_url": "https://hooks.example.com/secret-token-xyz",
		},
	})
	if err != nil {
		t.Fatalf("InstallFromArchive: %v", err)
	}
	if _, leaked := inst.ConfigPlain["webhook_url"]; leaked {
		t.Fatalf("secret field webhook_url leaked into ConfigPlain: %+v", inst.ConfigPlain)
	}
	if !strings.HasPrefix(inst.EncryptedSecrets, "enc:v1:") || strings.Contains(inst.EncryptedSecrets, "secret-token-xyz") {
		t.Fatalf("expected AES-GCM ciphertext in EncryptedSecrets, got %q", inst.EncryptedSecrets)
	}
	rtCfg := mgr1.runtimeConfig(*inst)
	if rtCfg["webhook_url"] != "https://hooks.example.com/secret-token-xyz" || rtCfg["channel"] != "feishu" {
		t.Fatalf("runtimeConfig did not merge decrypted secret: %+v", rtCfg)
	}

	// Updating non-secret field while submitting masked value must preserve secret.
	if err := mgr1.UpdateConfig(ctx, mf.ID, map[string]any{
		"channel":     "slack",
		"webhook_url": secretMaskValue,
	}); err != nil {
		t.Fatalf("UpdateConfig masked: %v", err)
	}
	_ = mgr1.Close(ctx)

	// Reopen Manager on same DataDir and verify encrypted secret survives restart cleanly.
	mgr2, err := NewManager(ctx, ManagerConfig{
		DataDir: dataDir,
		Role:    plugin.RoleDesktop,
	})
	if err != nil {
		t.Fatalf("NewManager #2: %v", err)
	}
	defer mgr2.Close(ctx)
	if err := mgr2.Start(ctx); err != nil {
		t.Fatalf("mgr2.Start: %v", err)
	}
	reloaded, err := mgr2.Get(ctx, mf.ID)
	if err != nil {
		t.Fatalf("mgr2.Get: %v", err)
	}
	if _, leaked := reloaded.ConfigPlain["webhook_url"]; leaked {
		t.Fatalf("reloaded secret leaked into ConfigPlain")
	}
	rtCfg2 := mgr2.runtimeConfig(*reloaded)
	if rtCfg2["channel"] != "slack" || rtCfg2["webhook_url"] != "https://hooks.example.com/secret-token-xyz" {
		t.Fatalf("reloaded runtimeConfig mismatch: %+v", rtCfg2)
	}
}
