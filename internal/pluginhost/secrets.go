package pluginhost

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mycode/internal/config"
	"mycode/internal/contract/agentkit"
	"mycode/internal/contract/plugin"
)

const (
	// EnvPluginSecretsKey overrides OS keychain / vault-file master key custody
	// with a 32-byte key encoded as 64 hex chars or base64 (ideal for headless servers).
	EnvPluginSecretsKey = "MYCODE_PLUGIN_SECRETS_KEY"

	secretCipherPrefixV1 = "enc:v1:"
	secretCipherPrefixV2 = "enc:v2:"
	secretMaskValue      = "••••••••"

	secretKeyBytes    = 32
	vaultServiceName  = "dev.mycode.pluginhost.secrets"
	pluginHKDFSalt    = "mycode-plugin-secrets-v2"
	pluginAADPrefix   = "mycode-plugin-secrets:v2:"
	legacyKeyFilename = "secrets.key"
)

type keyCustodian interface {
	Name() string
	Load(account string) ([]byte, bool, error)
	Store(account string, key []byte) error
}

type secretBoxOptions struct {
	DisableOSKeyring bool
	Custodian        keyCustodian // optional test seam
}

type secretBox struct {
	key     []byte
	backend string
}

func (b *secretBox) Backend() string {
	if b == nil || b.backend == "" {
		return "none"
	}
	return b.backend
}

func vaultAccountID(dataDir string) string {
	cleaned := filepath.Clean(strings.TrimSpace(dataDir))
	if abs, err := filepath.Abs(cleaned); err == nil {
		cleaned = abs
	}
	sum := sha256.Sum256([]byte(cleaned))
	return "mycode-vault-" + hex.EncodeToString(sum[:12])
}

func decodeMasterKeyString(raw string) ([]byte, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("empty secrets key")
	}
	if len(trimmed) == secretKeyBytes*2 {
		if k, err := hex.DecodeString(trimmed); err == nil && len(k) == secretKeyBytes {
			return k, nil
		}
	}
	for _, enc := range []*base64.Encoding{base64.RawStdEncoding, base64.StdEncoding, base64.RawURLEncoding} {
		if k, err := enc.DecodeString(trimmed); err == nil && len(k) == secretKeyBytes {
			return k, nil
		}
	}
	return nil, errors.New("invalid 32-byte secrets key encoding (expected 64-char hex or base64)")
}

func readKeyFile(path string) ([]byte, bool, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	k, decErr := decodeMasterKeyString(string(raw))
	if decErr != nil {
		return nil, false, fmt.Errorf("corrupted key file %s: %w", path, decErr)
	}
	return k, true, nil
}

func writeKeyFileAtomic(path string, key []byte) ([]byte, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("pluginhost: create secrets dir: %w", err)
	}
	encoded := []byte(base64.RawStdEncoding.EncodeToString(key) + "\n")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			existing, ok, rerr := readKeyFile(path)
			if rerr != nil {
				return nil, fmt.Errorf("pluginhost: read existing secrets key: %w", rerr)
			}
			if !ok {
				return nil, errors.New("pluginhost: secrets key disappeared during open")
			}
			return existing, nil
		}
		return nil, fmt.Errorf("pluginhost: create secrets key file: %w", err)
	}
	_, werr := f.Write(encoded)
	_ = f.Sync()
	cerr := f.Close()
	if werr != nil {
		_ = os.Remove(path)
		return nil, werr
	}
	if cerr != nil {
		_ = os.Remove(path)
		return nil, cerr
	}
	_ = os.Chmod(path, 0o600)
	return key, nil
}

// secureWipeFile overwrites a legacy plaintext key file with zero bytes before
// removing it so residual plaintext key material does not remain alongside plugins.db.
func secureWipeFile(path string) {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return
	}
	if f, err := os.OpenFile(path, os.O_WRONLY, 0o600); err == nil {
		n := info.Size()
		if n < 64 {
			n = 64
		}
		if n > 4096 {
			n = 4096
		}
		_, _ = f.Write(make([]byte, n))
		_ = f.Sync()
		_ = f.Close()
	}
	_ = os.Remove(path)
}

func isolatedVaultKeyPath(account string) (string, error) {
	if config.HasIsolatedHome() {
		if dataDir, err := config.DataDir(); err == nil && strings.TrimSpace(dataDir) != "" {
			return filepath.Join(dataDir, ".vault", account+".key"), nil
		}
	}
	base, err := os.UserConfigDir()
	if err != nil || strings.TrimSpace(base) == "" {
		home, herr := os.UserHomeDir()
		if herr != nil || strings.TrimSpace(home) == "" {
			return "", errors.New("cannot resolve user vault directory")
		}
		base = filepath.Join(home, ".mycode")
	}
	return filepath.Join(base, "mycode-vault", account+".key"), nil
}

func openSecretBox(dataDir string) (*secretBox, error) {
	return openSecretBoxWithOptions(dataDir, secretBoxOptions{})
}

func openSecretBoxWithOptions(dataDir string, opts secretBoxOptions) (*secretBox, error) {
	if rawEnv := strings.TrimSpace(os.Getenv(EnvPluginSecretsKey)); rawEnv != "" {
		k, err := decodeMasterKeyString(rawEnv)
		if err != nil {
			return nil, fmt.Errorf("pluginhost: %s: %w", EnvPluginSecretsKey, err)
		}
		return &secretBox{key: k, backend: "env"}, nil
	}

	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("pluginhost: create secrets dir: %w", err)
	}
	account := vaultAccountID(dataDir)
	legacyPath := filepath.Join(dataDir, legacyKeyFilename)

	// Select OS native key custodian (macOS Keychain / Windows DPAPI / Linux Secret Service).
	// During `go test` runs, skip the host's real OS keyring unless a test injects a Custodian.
	custodian := opts.Custodian
	if custodian == nil && !opts.DisableOSKeyring && !testing.Testing() {
		custodian = defaultOSKeyCustodian()
	}

	if custodian != nil {
		if box, ok := openViaCustodian(custodian, account, legacyPath); ok {
			return box, nil
		}
	}

	// Production fallback when OS keyring is unavailable (e.g. headless Linux without D-Bus):
	// isolate the key file outside dataDir so it is not colocated with plugins.db.
	if !opts.DisableOSKeyring && !testing.Testing() {
		if isoPath, err := isolatedVaultKeyPath(account); err == nil {
			if k, found, rerr := readKeyFile(isoPath); rerr == nil && found {
				if legacyK, lFound, _ := readKeyFile(legacyPath); lFound && bytes.Equal(legacyK, k) {
					secureWipeFile(legacyPath)
				}
				return &secretBox{key: k, backend: "isolated-file-fallback"}, nil
			}
			// Migrate legacy dataDir/secrets.key into isolated vault directory if present.
			if legacyK, lFound, lErr := readKeyFile(legacyPath); lErr == nil && lFound {
				if stored, werr := writeKeyFileAtomic(isoPath, legacyK); werr == nil {
					if bytes.Equal(stored, legacyK) {
						secureWipeFile(legacyPath)
					}
					return &secretBox{key: stored, backend: "isolated-file-fallback"}, nil
				}
			}
			fresh := make([]byte, secretKeyBytes)
			if _, err := rand.Read(fresh); err != nil {
				return nil, fmt.Errorf("pluginhost: generate secrets key: %w", err)
			}
			if stored, werr := writeKeyFileAtomic(isoPath, fresh); werr == nil {
				return &secretBox{key: stored, backend: "isolated-file-fallback"}, nil
			}
		}
	}

	// Deterministic local file fallback (tests / explicit DisableOSKeyring / restricted envs).
	if k, found, err := readKeyFile(legacyPath); err == nil && found {
		return &secretBox{key: k, backend: "file-fallback"}, nil
	} else if err != nil {
		return nil, err
	}
	key := make([]byte, secretKeyBytes)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("pluginhost: generate secrets key: %w", err)
	}
	stored, err := writeKeyFileAtomic(legacyPath, key)
	if err != nil {
		return nil, err
	}
	return &secretBox{key: stored, backend: "file-fallback"}, nil
}

func openViaCustodian(c keyCustodian, account, legacyPath string) (*secretBox, bool) {
	if existing, found, err := c.Load(account); err == nil && found && len(existing) == secretKeyBytes {
		if legacyK, lFound, _ := readKeyFile(legacyPath); lFound && bytes.Equal(legacyK, existing) {
			secureWipeFile(legacyPath)
		}
		return &secretBox{key: existing, backend: c.Name()}, true
	}

	// Migrate legacy dataDir/secrets.key into OS custodian and securely wipe the plaintext file.
	if legacyK, lFound, lErr := readKeyFile(legacyPath); lErr == nil && lFound {
		if err := c.Store(account, legacyK); err == nil {
			if verified, vFound, vErr := c.Load(account); vErr == nil && vFound && bytes.Equal(verified, legacyK) {
				secureWipeFile(legacyPath)
				return &secretBox{key: verified, backend: c.Name()}, true
			}
		}
		return nil, false
	}

	fresh := make([]byte, secretKeyBytes)
	if _, err := rand.Read(fresh); err != nil {
		return nil, false
	}
	if err := c.Store(account, fresh); err != nil {
		return nil, false
	}
	if verified, vFound, vErr := c.Load(account); vErr == nil && vFound && bytes.Equal(verified, fresh) {
		return &secretBox{key: verified, backend: c.Name()}, true
	}
	return nil, false
}

func (b *secretBox) derivePluginKey(pluginID string) ([]byte, error) {
	if b == nil || len(b.key) != secretKeyBytes {
		return nil, errors.New("pluginhost: secret box uninitialized")
	}
	return hkdf.Key(sha256.New, b.key, []byte(pluginHKDFSalt), "plugin:"+strings.TrimSpace(pluginID), secretKeyBytes)
}

// EncryptForPlugin seals secrets under a per-plugin HKDF-SHA256 derived AES-256-GCM key
// bound with pluginID as AAD (enc:v2:), preventing cross-plugin ciphertext substitution.
func (b *secretBox) EncryptForPlugin(pluginID string, secrets map[string]any) (string, error) {
	if b == nil || len(secrets) == 0 {
		return "", nil
	}
	plain, err := json.Marshal(secrets)
	if err != nil {
		return "", fmt.Errorf("pluginhost: marshal secrets: %w", err)
	}
	subkey, err := b.derivePluginKey(pluginID)
	if err != nil {
		return "", err
	}
	defer clear(subkey)

	block, err := aes.NewCipher(subkey)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	aad := []byte(pluginAADPrefix + strings.TrimSpace(pluginID))
	sealed := gcm.Seal(nonce, nonce, plain, aad)
	return secretCipherPrefixV2 + base64.RawStdEncoding.EncodeToString(sealed), nil
}

// DecryptForPlugin decrypts enc:v2: per-plugin HKDF+AAD ciphertexts and transparently
// supports legacy enc:v1: blobs for backward-compatible migration.
func (b *secretBox) DecryptForPlugin(pluginID, ciphertext string) (map[string]any, error) {
	ciphertext = strings.TrimSpace(ciphertext)
	if b == nil || ciphertext == "" {
		return nil, nil
	}
	if strings.HasPrefix(ciphertext, secretCipherPrefixV2) {
		raw, err := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(ciphertext, secretCipherPrefixV2))
		if err != nil {
			return nil, fmt.Errorf("pluginhost: decode secret ciphertext: %w", err)
		}
		subkey, err := b.derivePluginKey(pluginID)
		if err != nil {
			return nil, err
		}
		defer clear(subkey)

		block, err := aes.NewCipher(subkey)
		if err != nil {
			return nil, err
		}
		gcm, err := cipher.NewGCM(block)
		if err != nil {
			return nil, err
		}
		if len(raw) < gcm.NonceSize()+gcm.Overhead() {
			return nil, errors.New("pluginhost: truncated secret ciphertext")
		}
		aad := []byte(pluginAADPrefix + strings.TrimSpace(pluginID))
		plain, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], aad)
		if err != nil {
			return nil, fmt.Errorf("pluginhost: decrypt secrets: %w", err)
		}
		var out map[string]any
		if err := json.Unmarshal(plain, &out); err != nil {
			return nil, fmt.Errorf("pluginhost: unmarshal secrets: %w", err)
		}
		return out, nil
	}
	return b.Decrypt(ciphertext)
}

// Encrypt seals secrets with legacy enc:v1: format (retained for backward-compatibility tests).
func (b *secretBox) Encrypt(secrets map[string]any) (string, error) {
	if b == nil || len(secrets) == 0 {
		return "", nil
	}
	plain, err := json.Marshal(secrets)
	if err != nil {
		return "", fmt.Errorf("pluginhost: marshal secrets: %w", err)
	}
	block, err := aes.NewCipher(b.key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, plain, nil)
	return secretCipherPrefixV1 + base64.RawStdEncoding.EncodeToString(sealed), nil
}

// Decrypt opens legacy enc:v1: ciphertexts.
func (b *secretBox) Decrypt(ciphertext string) (map[string]any, error) {
	ciphertext = strings.TrimSpace(ciphertext)
	if b == nil || ciphertext == "" {
		return nil, nil
	}
	if !strings.HasPrefix(ciphertext, secretCipherPrefixV1) {
		return nil, errors.New("pluginhost: unsupported secret ciphertext format")
	}
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(ciphertext, secretCipherPrefixV1))
	if err != nil {
		return nil, fmt.Errorf("pluginhost: decode secret ciphertext: %w", err)
	}
	block, err := aes.NewCipher(b.key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(raw) < gcm.NonceSize()+gcm.Overhead() {
		return nil, errors.New("pluginhost: truncated secret ciphertext")
	}
	plain, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], nil)
	if err != nil {
		return nil, fmt.Errorf("pluginhost: decrypt secrets: %w", err)
	}
	var out map[string]any
	if err := json.Unmarshal(plain, &out); err != nil {
		return nil, fmt.Errorf("pluginhost: unmarshal secrets: %w", err)
	}
	return out, nil
}

func secretFieldSet(schema []plugin.ConfigField) map[string]bool {
	if len(schema) == 0 {
		return nil
	}
	out := make(map[string]bool)
	for _, f := range schema {
		if f.Secret && strings.TrimSpace(f.Key) != "" {
			out[f.Key] = true
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (m *Manager) splitAndEncryptConfig(pluginID string, schema []plugin.ConfigField, incoming map[string]any, prevEncrypted string, previous map[string]any) (map[string]any, string, error) {
	secretKeys := secretFieldSet(schema)
	// Each additional universal endpoint repeats the primary schema with a
	// numbered suffix. Never carry a saved credential across an origin change.
	if pluginID == UniversalPluginID {
		if secretKeys == nil {
			secretKeys = map[string]bool{}
		}
		secretKeys["api_key"] = true
		for k, v := range incoming {
			if k == "base_url" || strings.HasPrefix(k, "base_url_") {
				base, ok := v.(string)
				if !ok {
					return nil, "", plugin.ErrInvalidInput
				}
				if base = strings.TrimSpace(base); base != "" {
					if _, valid := agentkit.APIBaseHost(base); !valid {
						return nil, "", plugin.ErrInvalidInput
					}
				}
			}
			if strings.HasPrefix(k, "api_key_") {
				secretKeys[k] = true
			}
		}
		for k := range previous {
			if suffix, ok := strings.CutPrefix(k, "base_url_"); ok {
				secretKeys["api_key_"+suffix] = true
			}
		}
	}
	if len(secretKeys) == 0 {
		return copyMap(incoming), prevEncrypted, nil
	}
	prevSecrets, _ := m.secrets.DecryptForPlugin(pluginID, prevEncrypted)
	plain := make(map[string]any, len(incoming))
	nextSecrets := make(map[string]any, len(secretKeys))
	for k, v := range prevSecrets {
		if pluginID == UniversalPluginID && strings.HasPrefix(k, "api_key") {
			addr := "base_url" + strings.TrimPrefix(k, "api_key")
			before, _ := previous[addr].(string)
			after, _ := incoming[addr].(string)
			if before == "" || before != after {
				continue
			}
		}
		if secretKeys[k] {
			nextSecrets[k] = v
		}
	}
	for k, v := range incoming {
		if !secretKeys[k] {
			plain[k] = v
			continue
		}
		if s, ok := v.(string); ok {
			trimmed := strings.TrimSpace(s)
			if trimmed == "" || trimmed == secretMaskValue {
				continue // keep existing secret unchanged unless explicitly overwritten
			}
			nextSecrets[k] = trimmed
		} else if v != nil {
			nextSecrets[k] = v
		}
	}
	enc, err := m.secrets.EncryptForPlugin(pluginID, nextSecrets)
	if err != nil {
		return nil, "", err
	}
	return plain, enc, nil
}

func (m *Manager) runtimeConfig(pl plugin.InstalledPlugin) map[string]any {
	out := copyMap(pl.ConfigPlain)
	if strings.TrimSpace(pl.EncryptedSecrets) == "" || m.secrets == nil {
		return out
	}
	dec, err := m.secrets.DecryptForPlugin(pl.ID, pl.EncryptedSecrets)
	if err != nil || len(dec) == 0 {
		return out
	}
	if out == nil {
		out = make(map[string]any, len(dec))
	}
	for k, v := range dec {
		out[k] = v
	}
	return out
}
