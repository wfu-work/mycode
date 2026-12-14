package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNewDeviceAuthStore_InitReloadAndErrors(t *testing.T) {
	t.Run("empty path is purely in-memory", func(t *testing.T) {
		s, err := newDeviceAuthStore("   ")
		if err != nil {
			t.Fatalf("newDeviceAuthStore empty path: %v", err)
		}
		code := s.CreatePairingCode(0)
		dev, rawTok, err := s.ExchangePairingCode(code, "Pixel 9", "client-mem")
		if err != nil {
			t.Fatalf("ExchangePairingCode: %v", err)
		}
		if dev.Name != "Pixel 9" || !strings.HasPrefix(rawTok, "mycode_") {
			t.Fatalf("unexpected device/token: %+v tok=%q", dev, rawTok)
		}
		if _, err := s.Authenticate(rawTok); err != nil {
			t.Fatalf("Authenticate: %v", err)
		}
	})

	t.Run("missing file initializes empty store and persists on write", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "nested", "remote-devices.json")
		s, err := newDeviceAuthStore(path)
		if err != nil {
			t.Fatalf("newDeviceAuthStore missing file: %v", err)
		}
		if got := s.ListDevices(); len(got) != 0 {
			t.Fatalf("expected 0 devices, got %d", len(got))
		}

		code := s.CreatePairingCode(5 * time.Minute)
		dev, rawTok, err := s.ExchangePairingCode(code, "iPhone 16", "cid-1")
		if err != nil {
			t.Fatalf("ExchangePairingCode: %v", err)
		}

		// File must exist with 0600 permissions and must never contain the raw bearer token.
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat persisted file: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("expected 0600 file mode, got %#o", perm)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read persisted file: %v", err)
		}
		if strings.Contains(string(raw), rawTok) {
			t.Fatalf("persisted JSON leaked raw bearer token")
		}
		if !strings.Contains(string(raw), dev.TokenHash) {
			t.Fatalf("persisted JSON missing token hash")
		}
		if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
			t.Fatalf("expected temp file to be cleaned up, stat err=%v", err)
		}

		// Reload from disk into a fresh store instance.
		reloaded, err := newDeviceAuthStore(path)
		if err != nil {
			t.Fatalf("reload store: %v", err)
		}
		authDev, err := reloaded.Authenticate(rawTok)
		if err != nil {
			t.Fatalf("Authenticate after reload: %v", err)
		}
		if authDev.ID != dev.ID || authDev.Name != "iPhone 16" || authDev.ClientID != "cid-1" {
			t.Fatalf("reloaded device mismatch: %+v", authDev)
		}
	})

	t.Run("existing empty file loads cleanly", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "empty.json")
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatalf("write empty file: %v", err)
		}
		s, err := newDeviceAuthStore(path)
		if err != nil {
			t.Fatalf("newDeviceAuthStore empty file: %v", err)
		}
		if len(s.ListDevices()) != 0 {
			t.Fatalf("expected empty list")
		}
	})

	t.Run("skips nil or malformed entries when loading existing file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "devices.json")
		validHash := sha256Hex("mycode_valid_tok")
		raw := `[
			null,
			{"id": "", "name": "NoID", "token_hash": "abc"},
			{"id": "dev-nohash", "name": "NoHash", "token_hash": ""},
			{"id": "dev-ok", "name": "iPad", "token_hash": "` + validHash + `"}
		]`
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatalf("write seed file: %v", err)
		}
		s, err := newDeviceAuthStore(path)
		if err != nil {
			t.Fatalf("newDeviceAuthStore seed file: %v", err)
		}
		devs := s.ListDevices()
		if len(devs) != 1 || devs[0].ID != "dev-ok" {
			t.Fatalf("expected only valid dev-ok loaded, got %+v", devs)
		}
		if _, err := s.Authenticate("mycode_valid_tok"); err != nil {
			t.Fatalf("Authenticate valid loaded token: %v", err)
		}
	})

	t.Run("corrupt JSON returns error", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "corrupt.json")
		if err := os.WriteFile(path, []byte("{not-an-array"), 0o600); err != nil {
			t.Fatalf("write corrupt file: %v", err)
		}
		if _, err := newDeviceAuthStore(path); err == nil {
			t.Fatalf("expected error for corrupt JSON")
		}
	})

	t.Run("unreadable directory path returns error", func(t *testing.T) {
		dir := t.TempDir()
		if _, err := newDeviceAuthStore(dir); err == nil {
			t.Fatalf("expected error when reading directory as devices file")
		}
	})
}

func TestDeviceAuthStore_PairingLifecycleAndSecurity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devices.json")
	s, err := newDeviceAuthStore(path)
	if err != nil {
		t.Fatalf("newDeviceAuthStore: %v", err)
	}

	// Wrong and empty pairing codes must be rejected.
	for _, bad := range []string{"", "   ", "DEADBEEF"} {
		if _, _, err := s.ExchangePairingCode(bad, "Phone", ""); err != errInvalidPairCode {
			t.Fatalf("ExchangePairingCode(%q) = %v, want errInvalidPairCode", bad, err)
		}
	}

	// Case-insensitive and whitespace-trimmed code succeeds; blank name defaults to "Mobile".
	code := s.CreatePairingCode(0)
	if len(code) != 8 || code != strings.ToUpper(code) {
		t.Fatalf("unexpected pairing code format: %q", code)
	}
	dev1, tok1, err := s.ExchangePairingCode("  "+strings.ToLower(code)+"  ", "   ", "client-a")
	if err != nil {
		t.Fatalf("ExchangePairingCode valid: %v", err)
	}
	if !strings.HasPrefix(dev1.ID, "dev-") || dev1.Name != "Mobile" || dev1.ClientID != "client-a" {
		t.Fatalf("unexpected paired device: %+v", dev1)
	}
	if !strings.HasPrefix(tok1, "mycode_") || dev1.TokenHash != sha256Hex(tok1) {
		t.Fatalf("token/hash mismatch")
	}

	// Single-use replay of the same pairing code must fail.
	if _, _, err := s.ExchangePairingCode(code, "Replay", "client-r"); err != errInvalidPairCode {
		t.Fatalf("replay ExchangePairingCode = %v, want errInvalidPairCode", err)
	}

	// Expired ticket must be rejected and pruned without sleeping.
	s.mu.Lock()
	s.tickets["EXPIRED1"] = pairingTicket{code: "EXPIRED1", expiresAt: time.Now().Add(-time.Second)}
	s.tickets["EXPIRED2"] = pairingTicket{code: "EXPIRED2", expiresAt: time.Now().Add(-time.Minute)}
	s.tickets["ACTIVE01"] = pairingTicket{code: "ACTIVE01", expiresAt: time.Now().Add(5 * time.Minute)}
	s.mu.Unlock()

	if _, _, err := s.ExchangePairingCode("EXPIRED1", "LatePhone", ""); err != errInvalidPairCode {
		t.Fatalf("expired ExchangePairingCode = %v, want errInvalidPairCode", err)
	}
	s.mu.RLock()
	_, hasExp1 := s.tickets["EXPIRED1"]
	_, hasExp2 := s.tickets["EXPIRED2"]
	_, hasAct := s.tickets["ACTIVE01"]
	s.mu.RUnlock()
	if hasExp1 || hasExp2 || !hasAct {
		t.Fatalf("pruneExpiredLocked mismatch: exp1=%v exp2=%v act=%v", hasExp1, hasExp2, hasAct)
	}

	// Re-pairing with same ClientID replaces the previous device and invalidates old token.
	code2 := s.CreatePairingCode(time.Minute)
	dev2, tok2, err := s.ExchangePairingCode(code2, "iPhone 16 Pro", "  client-a  ")
	if err != nil {
		t.Fatalf("re-pair same clientID: %v", err)
	}
	if dev2.ID == dev1.ID {
		t.Fatalf("expected new device ID on re-pair")
	}
	if _, err := s.Authenticate(tok1); err != errUnauthorized {
		t.Fatalf("old token for replaced clientID should be unauthorized, got %v", err)
	}
	if _, err := s.Authenticate("  " + tok2 + "  "); err != nil {
		t.Fatalf("new token should authenticate: %v", err)
	}

	// Authenticate edge cases: blank and invalid token rejected.
	if _, err := s.Authenticate(""); err != errUnauthorized {
		t.Fatalf("empty token err=%v, want errUnauthorized", err)
	}
	if _, err := s.Authenticate("   "); err != errUnauthorized {
		t.Fatalf("whitespace token err=%v, want errUnauthorized", err)
	}
	if _, err := s.Authenticate("mycode_wrong_token"); err != errUnauthorized {
		t.Fatalf("wrong token err=%v, want errUnauthorized", err)
	}
}

func TestDeviceAuthStore_ListSortPushTokensAndRevoke(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devices.json")
	s, err := newDeviceAuthStore(path)
	if err != nil {
		t.Fatalf("newDeviceAuthStore: %v", err)
	}

	c1 := s.CreatePairingCode(time.Minute)
	devOlder, tokOlder, err := s.ExchangePairingCode(c1, "Older Phone", "c-old")
	if err != nil {
		t.Fatalf("pair older: %v", err)
	}
	c2 := s.CreatePairingCode(time.Minute)
	devNewer, tokNewer, err := s.ExchangePairingCode(c2, "Newer Phone", "c-new")
	if err != nil {
		t.Fatalf("pair newer: %v", err)
	}

	// Set deterministic timestamps so ListDevices sort order is guaranteed without sleep.
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	s.mu.Lock()
	s.devices[devOlder.ID].PairedAt = base
	s.devices[devNewer.ID].PairedAt = base.Add(10 * time.Minute)
	s.mu.Unlock()

	list := s.ListDevices()
	if len(list) != 2 || list[0].ID != devNewer.ID || list[1].ID != devOlder.ID {
		t.Fatalf("ListDevices should be sorted newest-first, got %+v", list)
	}
	if list[0].HasAPNS || list[0].HasLiveToken {
		t.Fatalf("expected push flags false before registration: %+v", list[0])
	}

	// UpdatePushTokens: nonexistent device returns errUnauthorized.
	if err := s.UpdatePushTokens("dev-missing", "apns-1", "live-1"); err != errUnauthorized {
		t.Fatalf("UpdatePushTokens missing device = %v, want errUnauthorized", err)
	}

	// Update only APNS first, then only LiveActivity; verify neither clobbers the other.
	if err := s.UpdatePushTokens(devNewer.ID, "  apns-hex-123  ", "   "); err != nil {
		t.Fatalf("UpdatePushTokens apns: %v", err)
	}
	list = s.ListDevices()
	if !list[0].HasAPNS || list[0].HasLiveToken {
		t.Fatalf("expected HasAPNS=true HasLiveToken=false, got %+v", list[0])
	}

	if err := s.UpdatePushTokens(devNewer.ID, "", "  live-hex-456  "); err != nil {
		t.Fatalf("UpdatePushTokens live: %v", err)
	}
	list = s.ListDevices()
	if !list[0].HasAPNS || !list[0].HasLiveToken {
		t.Fatalf("expected both push flags true, got %+v", list[0])
	}

	// Reload from disk and verify push tokens persisted trimmed.
	reloaded, err := newDeviceAuthStore(path)
	if err != nil {
		t.Fatalf("reload store: %v", err)
	}
	gotDev, err := reloaded.Authenticate(tokNewer)
	if err != nil {
		t.Fatalf("Authenticate reloaded: %v", err)
	}
	if gotDev.APNSDeviceToken != "apns-hex-123" || gotDev.LiveActivityPushToken != "live-hex-456" {
		t.Fatalf("persisted push tokens mismatch: %+v", gotDev)
	}

	// RevokeDevice: missing ID returns (false, nil).
	ok, err := s.RevokeDevice("dev-does-not-exist")
	if err != nil || ok {
		t.Fatalf("RevokeDevice missing = (%v, %v), want (false, nil)", ok, err)
	}

	// RevokeDevice: existing ID returns (true, nil), persists, and invalidates token.
	ok, err = s.RevokeDevice(devOlder.ID)
	if err != nil || !ok {
		t.Fatalf("RevokeDevice existing = (%v, %v), want (true, nil)", ok, err)
	}
	if _, err := s.Authenticate(tokOlder); err != errUnauthorized {
		t.Fatalf("revoked token should fail auth, got %v", err)
	}
	// Reload confirms revocation persisted.
	reloaded2, err := newDeviceAuthStore(path)
	if err != nil {
		t.Fatalf("reload after revoke: %v", err)
	}
	if devs := reloaded2.ListDevices(); len(devs) != 1 || devs[0].ID != devNewer.ID {
		t.Fatalf("expected only devNewer persisted after revoke, got %+v", devs)
	}
}

func TestDeviceAuthStore_PersistRollbackOnError(t *testing.T) {
	t.Run("MkdirAll error rolls back ExchangePairingCode and RevokeDevice", func(t *testing.T) {
		// Create a regular file and use it as a parent directory so MkdirAll fails deterministically.
		blocker := filepath.Join(t.TempDir(), "blocker-file")
		if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
			t.Fatalf("write blocker: %v", err)
		}
		badPath := filepath.Join(blocker, "subdir", "devices.json")

		s, err := newDeviceAuthStore("")
		if err != nil {
			t.Fatalf("newDeviceAuthStore: %v", err)
		}
		// Seed one existing device before pointing to unwritable path.
		c0 := s.CreatePairingCode(time.Minute)
		existing, existingTok, err := s.ExchangePairingCode(c0, "Existing", "c0")
		if err != nil {
			t.Fatalf("seed device: %v", err)
		}

		s.path = badPath

		// ExchangePairingCode fails persistLocked and rolls back s.devices.
		c1 := s.CreatePairingCode(time.Minute)
		if _, _, err := s.ExchangePairingCode(c1, "Failing", "c0"); err == nil {
			t.Fatalf("expected persist error on ExchangePairingCode")
		}
		if _, err := s.Authenticate(existingTok); err != nil {
			t.Fatalf("existing device should have been rolled back intact: %v", err)
		}
		if len(s.ListDevices()) != 1 {
			t.Fatalf("expected exactly 1 device after rollback, got %d", len(s.ListDevices()))
		}

		// RevokeDevice fails persistLocked and rolls back s.devices.
		if ok, err := s.RevokeDevice(existing.ID); err == nil || ok {
			t.Fatalf("expected persist error on RevokeDevice, got ok=%v err=%v", ok, err)
		}
		if _, err := s.Authenticate(existingTok); err != nil {
			t.Fatalf("existing device should remain authenticated after revoke rollback: %v", err)
		}
	})

	t.Run("Rename error cleans up tmp file", func(t *testing.T) {
		// Target path is an existing non-empty directory so WriteFile(tmp) succeeds
		// but Rename(tmp, targetDir) fails across platforms and removes tmp.
		targetDir := filepath.Join(t.TempDir(), "occupied-dir")
		if err := os.MkdirAll(targetDir, 0o700); err != nil {
			t.Fatalf("mkdir targetDir: %v", err)
		}
		if err := os.WriteFile(filepath.Join(targetDir, "keep"), []byte("1"), 0o600); err != nil {
			t.Fatalf("write sentinel: %v", err)
		}

		s, _ := newDeviceAuthStore("")
		s.path = targetDir
		code := s.CreatePairingCode(time.Minute)
		if _, _, err := s.ExchangePairingCode(code, "Phone", ""); err == nil {
			t.Fatalf("expected rename error when target path is a directory")
		}
		if _, err := os.Stat(targetDir + ".tmp"); !os.IsNotExist(err) {
			t.Fatalf("expected tmp file removed on rename failure, err=%v", err)
		}
		// Ensure JSON format sanity on PublicDevice marshaling.
		raw, _ := json.Marshal(PublicDevice{ID: "dev-1", Name: "Test", HasAPNS: true})
		if !strings.Contains(string(raw), `"has_apns":true`) {
			t.Fatalf("unexpected PublicDevice JSON: %s", string(raw))
		}
	})
}
