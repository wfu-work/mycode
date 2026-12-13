package pluginhost

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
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
	if !strings.HasPrefix(inst.EncryptedSecrets, "enc:v2:") || strings.Contains(inst.EncryptedSecrets, "secret-token-xyz") {
		t.Fatalf("expected AES-GCM HKDF+AAD enc:v2 ciphertext in EncryptedSecrets, got %q", inst.EncryptedSecrets)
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

type memoryCustodian struct {
	name string
	keys map[string][]byte
}

func (m *memoryCustodian) Name() string { return m.name }
func (m *memoryCustodian) Load(account string) ([]byte, bool, error) {
	k, ok := m.keys[account]
	if !ok {
		return nil, false, nil
	}
	return append([]byte(nil), k...), true, nil
}
func (m *memoryCustodian) Store(account string, key []byte) error {
	if m.keys == nil {
		m.keys = map[string][]byte{}
	}
	m.keys[account] = append([]byte(nil), key...)
	return nil
}

func TestSecretBoxCrossPluginSubstitutionRejectedAndLegacyV1Compat(t *testing.T) {
	box, err := openSecretBoxWithOptions(t.TempDir(), secretBoxOptions{DisableOSKeyring: true})
	if err != nil {
		t.Fatalf("openSecretBox: %v", err)
	}

	encV2, err := box.EncryptForPlugin("plugin-alpha", map[string]any{"api_key": "alpha-secret"})
	if err != nil {
		t.Fatalf("EncryptForPlugin: %v", err)
	}
	if !strings.HasPrefix(encV2, secretCipherPrefixV2) {
		t.Fatalf("expected enc:v2 prefix, got %q", encV2)
	}

	dec, err := box.DecryptForPlugin("plugin-alpha", encV2)
	if err != nil || dec["api_key"] != "alpha-secret" {
		t.Fatalf("DecryptForPlugin(plugin-alpha) failed: dec=%+v err=%v", dec, err)
	}
	// Copying ciphertext into another plugin's DB row MUST fail decryption (HKDF + AAD binding).
	if _, err := box.DecryptForPlugin("plugin-beta", encV2); err == nil {
		t.Fatal("expected cross-plugin decryption to fail under HKDF+AAD isolation")
	}

	// Legacy enc:v1 ciphertext remains readable for seamless upgrade.
	encV1, err := box.Encrypt(map[string]any{"api_key": "legacy-secret"})
	if err != nil {
		t.Fatalf("Encrypt legacy v1: %v", err)
	}
	decLegacy, err := box.DecryptForPlugin("plugin-alpha", encV1)
	if err != nil || decLegacy["api_key"] != "legacy-secret" {
		t.Fatalf("legacy enc:v1 decrypt mismatch: dec=%+v err=%v", decLegacy, err)
	}
}

func TestSecretBoxEnvOverrideAndCustodianMigrationWipe(t *testing.T) {
	// 1. Env override (64-char hex) never writes secrets.key to disk.
	rawKey := bytes.Repeat([]byte{0x42}, secretKeyBytes)
	t.Setenv(EnvPluginSecretsKey, hex.EncodeToString(rawKey))
	dirEnv := t.TempDir()
	boxEnv, err := openSecretBoxWithOptions(dirEnv, secretBoxOptions{})
	if err != nil {
		t.Fatalf("openSecretBox env hex: %v", err)
	}
	if boxEnv.Backend() != "env" {
		t.Fatalf("expected env backend, got %q", boxEnv.Backend())
	}
	if _, statErr := os.Stat(filepath.Join(dirEnv, legacyKeyFilename)); !os.IsNotExist(statErr) {
		t.Fatalf("env override must not write secrets.key to dataDir")
	}

	// Invalid env key fails closed.
	t.Setenv(EnvPluginSecretsKey, "not-a-valid-key")
	if _, err := openSecretBoxWithOptions(dirEnv, secretBoxOptions{}); err == nil {
		t.Fatal("expected invalid MYCODE_PLUGIN_SECRETS_KEY to fail closed")
	}
	t.Setenv(EnvPluginSecretsKey, "")

	// 2. Legacy secrets.key migrates into OS custodian and is wiped from disk.
	dirMig := t.TempDir()
	legacyKey := bytes.Repeat([]byte{0xAB}, secretKeyBytes)
	legacyPath := filepath.Join(dirMig, legacyKeyFilename)
	if err := os.WriteFile(legacyPath, []byte(base64.RawStdEncoding.EncodeToString(legacyKey)+"\n"), 0o600); err != nil {
		t.Fatalf("seed legacy secrets.key: %v", err)
	}
	cust := &memoryCustodian{name: "mock-os-keychain"}
	boxMig, err := openSecretBoxWithOptions(dirMig, secretBoxOptions{Custodian: cust})
	if err != nil {
		t.Fatalf("openSecretBox migration: %v", err)
	}
	if boxMig.Backend() != "mock-os-keychain" {
		t.Fatalf("expected mock-os-keychain backend, got %q", boxMig.Backend())
	}
	if !bytes.Equal(boxMig.key, legacyKey) {
		t.Fatal("migrated key does not match legacy secrets.key")
	}
	if _, statErr := os.Stat(legacyPath); !os.IsNotExist(statErr) {
		t.Fatalf("expected legacy secrets.key to be wiped after OS custodian migration")
	}

	// 3. Fresh dataDir with OS custodian never creates plaintext secrets.key on disk.
	dirFresh := t.TempDir()
	custFresh := &memoryCustodian{name: "mock-os-keychain"}
	boxFresh, err := openSecretBoxWithOptions(dirFresh, secretBoxOptions{Custodian: custFresh})
	if err != nil {
		t.Fatalf("openSecretBox fresh custodian: %v", err)
	}
	if boxFresh.Backend() != "mock-os-keychain" {
		t.Fatalf("expected mock-os-keychain backend, got %q", boxFresh.Backend())
	}
	if _, statErr := os.Stat(filepath.Join(dirFresh, legacyKeyFilename)); !os.IsNotExist(statErr) {
		t.Fatalf("fresh OS-custodian vault must not create plaintext secrets.key on disk")
	}
}
