package main

import (
	"crypto/ed25519"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunKeygenAndResolveSigningKey(t *testing.T) {
	tmp := t.TempDir()
	keyPath := filepath.Join(tmp, "keys", "signing.key")

	runKeygen(keyPath)

	privInfo, err := os.Stat(keyPath)
	if err != nil {
		t.Fatalf("stat private key: %v", err)
	}
	if privInfo.Mode().Perm() != 0o600 {
		t.Fatalf("private key perm = %o, want 0600", privInfo.Mode().Perm())
	}
	pubRaw, err := os.ReadFile(keyPath + ".pub")
	if err != nil {
		t.Fatalf("read public key: %v", err)
	}
	wantPubHex := strings.TrimSpace(string(pubRaw))

	// 1. Load via keyFile (full 64-byte Ed25519 key).
	priv, pub := resolveSigningKey("", keyPath, false)
	if len(priv) != ed25519.PrivateKeySize || hex.EncodeToString(pub) != wantPubHex {
		t.Fatalf("resolveSigningKey(keyFile) pub=%s want=%s", hex.EncodeToString(pub), wantPubHex)
	}

	// 2. Load via 32-byte seed hex.
	seedHex := hex.EncodeToString(priv.Seed())
	priv2, pub2 := resolveSigningKey(seedHex, "", false)
	if !priv.Equal(priv2) || hex.EncodeToString(pub2) != wantPubHex {
		t.Fatalf("resolveSigningKey(seedHex) mismatch")
	}

	// 3. Ephemeral key mode generates a valid keypair.
	ePriv, ePub := resolveSigningKey("", "", true)
	if len(ePriv) != ed25519.PrivateKeySize || len(ePub) != ed25519.PublicKeySize {
		t.Fatalf("ephemeral key invalid lengths: priv=%d pub=%d", len(ePriv), len(ePub))
	}

	// 4. Unsigned mode returns nil pair.
	uPriv, uPub := resolveSigningKey("", "", false)
	if uPriv != nil || uPub != nil {
		t.Fatalf("expected nil unsigned keys, got priv=%d pub=%d", len(uPriv), len(uPub))
	}
}
