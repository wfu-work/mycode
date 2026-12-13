package pluginhost

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"mycode/internal/contract/plugin"
)

const (
	secretCipherPrefix = "enc:v1:"
	secretMaskValue    = "••••••••"
)

type secretBox struct {
	key []byte
}

func openSecretBox(dataDir string) (*secretBox, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("pluginhost: create secrets dir: %w", err)
	}
	keyPath := filepath.Join(dataDir, "secrets.key")
	if raw, err := os.ReadFile(keyPath); err == nil {
		if k, decErr := base64.RawStdEncoding.DecodeString(strings.TrimSpace(string(raw))); decErr == nil && len(k) == 32 {
			return &secretBox{key: k}, nil
		}
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("pluginhost: generate secrets key: %w", err)
	}
	encoded := []byte(base64.RawStdEncoding.EncodeToString(key) + "\n")
	f, err := os.OpenFile(keyPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			raw, rerr := os.ReadFile(keyPath)
			if rerr != nil {
				return nil, fmt.Errorf("pluginhost: read existing secrets key: %w", rerr)
			}
			k, decErr := base64.RawStdEncoding.DecodeString(strings.TrimSpace(string(raw)))
			if decErr != nil || len(k) != 32 {
				return nil, errors.New("pluginhost: corrupted secrets.key")
			}
			return &secretBox{key: k}, nil
		}
		return nil, fmt.Errorf("pluginhost: create secrets.key: %w", err)
	}
	_, werr := f.Write(encoded)
	cerr := f.Close()
	if werr != nil {
		return nil, werr
	}
	if cerr != nil {
		return nil, cerr
	}
	return &secretBox{key: key}, nil
}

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
	return secretCipherPrefix + base64.RawStdEncoding.EncodeToString(sealed), nil
}

func (b *secretBox) Decrypt(ciphertext string) (map[string]any, error) {
	ciphertext = strings.TrimSpace(ciphertext)
	if b == nil || ciphertext == "" {
		return nil, nil
	}
	if !strings.HasPrefix(ciphertext, secretCipherPrefix) {
		return nil, errors.New("pluginhost: unsupported secret ciphertext format")
	}
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(ciphertext, secretCipherPrefix))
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
	if len(raw) < gcm.NonceSize() {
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

func (m *Manager) splitAndEncryptConfig(schema []plugin.ConfigField, incoming map[string]any, prevEncrypted string) (map[string]any, string, error) {
	secretKeys := secretFieldSet(schema)
	if len(secretKeys) == 0 {
		return copyMap(incoming), prevEncrypted, nil
	}
	prevSecrets, _ := m.secrets.Decrypt(prevEncrypted)
	plain := make(map[string]any, len(incoming))
	nextSecrets := make(map[string]any, len(secretKeys))
	for k, v := range prevSecrets {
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
	enc, err := m.secrets.Encrypt(nextSecrets)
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
	dec, err := m.secrets.Decrypt(pl.EncryptedSecrets)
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
