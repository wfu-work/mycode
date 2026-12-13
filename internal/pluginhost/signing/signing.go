// Package signing implements Ed25519 canonical manifest signing/verification
// and safe .mcpkg (tar.gz) archive building and extraction for MyCode plugins.
package signing

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"

	"mycode/internal/contract/plugin"
)

// OfficialRootPublicKeyHex is the built-in Ed25519 root public key (32 bytes hex)
// used to verify official MyCode client plugins. Overridable at link time via
// -ldflags "-X mycode/internal/pluginhost/signing.OfficialRootPublicKeyHex=<hex>".
var OfficialRootPublicKeyHex = "114c7d8ba94ca3f348ae3da3657cdcee409bfa81a5fdedb3a87a712315d1c2f8"

var (
	ErrUnsignedManifest = errors.New("signing: manifest has no signature")
	ErrInvalidSignature = errors.New("signing: invalid ed25519 signature")
	ErrUntrustedKey     = errors.New("signing: public key is not in trusted keyring")
	ErrInvalidManifest  = errors.New("signing: invalid plugin manifest")
)

var pluginIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,63}$`)

// OfficialRootPublicKeys returns the built-in official Ed25519 root public key(s),
// merged with any extra comma-separated hex public keys in MYCODE_PLUGIN_TRUSTED_PUBKEYS.
func OfficialRootPublicKeys() []ed25519.PublicKey {
	var out []ed25519.PublicKey
	seen := map[string]bool{}
	addHex := func(raw string) {
		norm := strings.ToLower(strings.TrimSpace(raw))
		if norm == "" || seen[norm] {
			return
		}
		b, err := hex.DecodeString(norm)
		if err != nil || len(b) != ed25519.PublicKeySize {
			return
		}
		seen[norm] = true
		out = append(out, ed25519.PublicKey(b))
	}
	addHex(OfficialRootPublicKeyHex)
	if extra := strings.TrimSpace(os.Getenv("MYCODE_PLUGIN_TRUSTED_PUBKEYS")); extra != "" {
		for _, tok := range strings.Split(extra, ",") {
			addHex(tok)
		}
	}
	return out
}

// GenerateKeyPair generates a fresh Ed25519 signing keypair.
func GenerateKeyPair() (ed25519.PublicKey, ed25519.PrivateKey, error) {
	return ed25519.GenerateKey(rand.Reader)
}

// ValidateManifest enforces strict packaging & path-safety invariants on top of contract validation.
func ValidateManifest(m plugin.Manifest) error {
	if !pluginIDPattern.MatchString(m.ID) {
		return fmt.Errorf("%w: id %q must match %s", ErrInvalidManifest, m.ID, pluginIDPattern.String())
	}
	if strings.Contains(m.ID, "..") {
		return fmt.Errorf("%w: id %q must not contain '..'", ErrInvalidManifest, m.ID)
	}
	if err := plugin.ValidateManifest(m); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidManifest, err)
	}
	if strings.TrimSpace(m.Entrypoint) != "" {
		if err := validateSafeRelPath(m.Entrypoint); err != nil {
			return fmt.Errorf("%w: invalid entrypoint %q: %v", ErrInvalidManifest, m.Entrypoint, err)
		}
	}
	if m.Agent != nil && strings.TrimSpace(m.Agent.BrandSVGFile) != "" {
		if err := validateSafeRelPath(m.Agent.BrandSVGFile); err != nil {
			return fmt.Errorf("%w: invalid brand_svg_file %q: %v", ErrInvalidManifest, m.Agent.BrandSVGFile, err)
		}
	}
	return nil
}

// CanonicalManifestPayload produces deterministic sorted-key canonical JSON bytes
// for Ed25519 signing/verification with SignatureHex and PublicKeyHex stripped.
func CanonicalManifestPayload(m plugin.Manifest) ([]byte, error) {
	unsigned := m
	unsigned.SignatureHex = ""
	unsigned.PublicKeyHex = ""

	raw, err := json.Marshal(unsigned)
	if err != nil {
		return nil, fmt.Errorf("signing: marshal manifest: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var generic any
	if err := dec.Decode(&generic); err != nil {
		return nil, fmt.Errorf("signing: decode manifest for canonicalization: %w", err)
	}

	var buf bytes.Buffer
	if err := writeCanonicalJSON(&buf, generic); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// SignManifest computes m's canonical payload, signs it with priv, and sets
// SignatureHex and PublicKeyHex in place.
func SignManifest(m *plugin.Manifest, priv ed25519.PrivateKey) error {
	if m == nil {
		return fmt.Errorf("%w: manifest is nil", ErrInvalidManifest)
	}
	if len(priv) != ed25519.PrivateKeySize {
		return fmt.Errorf("signing: invalid ed25519 private key length %d", len(priv))
	}
	if err := ValidateManifest(*m); err != nil {
		return err
	}
	payload, err := CanonicalManifestPayload(*m)
	if err != nil {
		return err
	}
	pub := priv.Public().(ed25519.PublicKey)
	sig := ed25519.Sign(priv, payload)
	m.PublicKeyHex = hex.EncodeToString(pub)
	m.SignatureHex = hex.EncodeToString(sig)
	return nil
}

// VerifyManifest verifies m's Ed25519 signature against trustedKeys.
// If trustedKeys is empty, OfficialRootPublicKeys() is used.
func VerifyManifest(m plugin.Manifest, trustedKeys ...ed25519.PublicKey) error {
	if len(trustedKeys) == 0 {
		trustedKeys = OfficialRootPublicKeys()
	}
	if len(trustedKeys) == 0 {
		return ErrUntrustedKey
	}
	if strings.TrimSpace(m.SignatureHex) == "" {
		return ErrUnsignedManifest
	}
	sig, err := hex.DecodeString(strings.TrimSpace(m.SignatureHex))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return fmt.Errorf("%w: malformed signature hex", ErrInvalidSignature)
	}
	payload, err := CanonicalManifestPayload(m)
	if err != nil {
		return err
	}

	if pubHex := strings.TrimSpace(m.PublicKeyHex); pubHex != "" {
		pubBytes, err := hex.DecodeString(pubHex)
		if err != nil || len(pubBytes) != ed25519.PublicKeySize {
			return fmt.Errorf("%w: malformed public key hex", ErrInvalidSignature)
		}
		pub := ed25519.PublicKey(pubBytes)
		trusted := false
		for _, tk := range trustedKeys {
			if bytes.Equal(tk, pub) {
				trusted = true
				break
			}
		}
		if !trusted {
			return ErrUntrustedKey
		}
		if !ed25519.Verify(pub, payload, sig) {
			return ErrInvalidSignature
		}
		return nil
	}

	for _, tk := range trustedKeys {
		if len(tk) == ed25519.PublicKeySize && ed25519.Verify(tk, payload, sig) {
			return nil
		}
	}
	return ErrInvalidSignature
}

func validateSafeRelPath(raw string) error {
	if raw == "" {
		return errors.New("empty path")
	}
	if strings.ContainsRune(raw, 0) {
		return errors.New("null byte in path")
	}
	if strings.Contains(raw, "\\") {
		return errors.New("backslash not permitted in archive path")
	}
	if strings.HasPrefix(raw, "/") || (len(raw) >= 2 && raw[1] == ':') {
		return errors.New("absolute path not permitted")
	}
	cleaned := path.Clean(raw)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return errors.New("path escapes archive root")
	}
	for _, seg := range strings.Split(cleaned, "/") {
		if seg == ".." || seg == "" {
			return errors.New("invalid path segment")
		}
	}
	return nil
}

func writeCanonicalJSON(buf *bytes.Buffer, v any) error {
	switch val := v.(type) {
	case nil:
		buf.WriteString("null")
	case bool:
		if val {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
	case json.Number:
		buf.WriteString(val.String())
	case string:
		b, err := json.Marshal(val)
		if err != nil {
			return err
		}
		buf.Write(b)
	case []any:
		buf.WriteByte('[')
		for i, item := range val {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeCanonicalJSON(buf, item); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(val))
		for k := range val {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			kb, err := json.Marshal(k)
			if err != nil {
				return err
			}
			buf.Write(kb)
			buf.WriteByte(':')
			if err := writeCanonicalJSON(buf, val[k]); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
	default:
		b, err := json.Marshal(val)
		if err != nil {
			return err
		}
		buf.Write(b)
	}
	return nil
}
