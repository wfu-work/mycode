package pluginhost

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"testing"

	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/pluginhost/signing"
	"mycode/internal/pluginhost/wasm"
)

func TestConformanceVectors_SSRFMatrix(t *testing.T) {
	t.Run("cloud metadata URLs blocked even when allowPrivate=true", func(t *testing.T) {
		metadataURLs := []string{
			"http://169.254.169.254/latest/meta-data/",
			"http://169.254.170.2/v2/credentials",
			"http://[fd00:ec2::254]/",
			"http://[::ffff:169.254.169.254]/latest/meta-data/",
			"https://metadata.google.internal/",
			"https://metadata.google.internal./computeMetadata/v1/",
			"https://metadata.goog/",
			"https://metadata.goog./computeMetadata/v1/",
		}
		for _, allowPrivate := range []bool{false, true} {
			for _, rawURL := range metadataURLs {
				if _, err := wasm.ValidateOutboundURL(rawURL, []string{"*"}, allowPrivate); !errors.Is(err, wasm.ErrPrivateIPDenied) {
					t.Errorf("ValidateOutboundURL(%q, [*], allowPrivate=%v) = %v, want ErrPrivateIPDenied", rawURL, allowPrivate, err)
				}
			}
		}
	})

	t.Run("embedded URL credentials rejected", func(t *testing.T) {
		credURLs := []string{
			"https://user:pass@api.example.com/",
			"https://token@api.example.com/v1",
			"http://@api.example.com/",
		}
		for _, allowPrivate := range []bool{false, true} {
			for _, rawURL := range credURLs {
				if _, err := wasm.ValidateOutboundURL(rawURL, []string{"*"}, allowPrivate); !errors.Is(err, wasm.ErrInvalidURL) {
					t.Errorf("ValidateOutboundURL(%q, [*], allowPrivate=%v) = %v, want ErrInvalidURL", rawURL, allowPrivate, err)
				}
			}
		}
	})

	t.Run("reserved IPv4 and IPv6 CIDRs blocked", func(t *testing.T) {
		blockedIPs := []string{
			"0.0.0.0",          // 0.0.0.0/8
			"0.1.2.3",          // 0.0.0.0/8
			"10.0.0.1",         // 10.0.0.0/8
			"100.64.0.1",       // 100.64.0.0/10 CGNAT
			"100.127.255.254",  // 100.64.0.0/10 CGNAT
			"127.0.0.1",        // loopback
			"169.254.169.254",  // link-local / IMDS
			"172.16.0.1",       // RFC1918
			"192.168.1.1",      // RFC1918
			"198.18.0.1",       // RFC2544 benchmarking
			"240.0.0.1",        // RFC1112 reserved
			"255.255.255.255",  // limited broadcast
			"::1",              // IPv6 loopback
			"fc00::1",          // IPv6 ULA
			"fe80::1",          // IPv6 link-local
			"ff01::1",          // IPv6 interface-local multicast
			"::ffff:127.0.0.1", // IPv4-mapped loopback
		}
		for _, ipStr := range blockedIPs {
			ip := net.ParseIP(ipStr)
			if ip == nil {
				t.Fatalf("net.ParseIP(%q) returned nil", ipStr)
			}
			if !wasm.IsBlockedPrivateIP(ip) {
				t.Errorf("IsBlockedPrivateIP(%q) = false, want true", ipStr)
			}
			host := ipStr
			if strings.Contains(ipStr, ":") {
				host = "[" + ipStr + "]"
			}
			rawURL := "http://" + host + "/"
			if _, err := wasm.ValidateOutboundURL(rawURL, []string{"*"}, false); !errors.Is(err, wasm.ErrPrivateIPDenied) {
				t.Errorf("ValidateOutboundURL(%q, [*], false) = %v, want ErrPrivateIPDenied", rawURL, err)
			}
		}

		for _, pubIP := range []string{"1.1.1.1", "93.184.216.34", "2606:2800:220:1:248:1893:25c8:1946"} {
			if wasm.IsBlockedPrivateIP(net.ParseIP(pubIP)) {
				t.Errorf("IsBlockedPrivateIP(%q) = true, want false", pubIP)
			}
		}
	})

	t.Run("wildcard allowlist edge cases", func(t *testing.T) {
		allow := []string{"*.example.com"}

		for _, good := range []string{"api.example.com", "api.example.com.", "a.b.example.com", "API.EXAMPLE.COM."} {
			if !wasm.MatchAllowedHost(good, allow) {
				t.Errorf("MatchAllowedHost(%q, %v) = false, want true", good, allow)
			}
			if _, err := wasm.ValidateOutboundURL("https://"+good+"/v1", allow, false); err != nil {
				t.Errorf("ValidateOutboundURL(https://%s/v1, %v) failed: %v", good, allow, err)
			}
		}

		for _, bad := range []string{
			"example.com",
			".example.com",
			"..example.com",
			".api.example.com",
			"badexample.com",
			"93.184.216.34",
			"127.0.0.1",
			"::1",
		} {
			if wasm.MatchAllowedHost(bad, allow) {
				t.Errorf("MatchAllowedHost(%q, %v) = true, want false", bad, allow)
			}
		}
		if wasm.MatchAllowedHost("127.0.0.1", []string{"*.1"}) {
			t.Errorf("raw IP must not match wildcard domain pattern *.1")
		}
		for _, badURL := range []string{
			"https://example.com/",
			"https://badexample.com/",
			"https://93.184.216.34/",
		} {
			if _, err := wasm.ValidateOutboundURL(badURL, allow, false); !errors.Is(err, wasm.ErrHostNotAllowed) {
				t.Errorf("ValidateOutboundURL(%q, %v) = %v, want ErrHostNotAllowed", badURL, allow, err)
			}
		}
	})
}

func TestConformanceVectors_CanonicalJSONAndEd25519Signing(t *testing.T) {
	// Verify canonical in_process runtime string across ecosystem.
	if string(plugin.RuntimeInProcess) != "in_process" {
		t.Fatalf("RuntimeInProcess = %q, want %q", plugin.RuntimeInProcess, "in_process")
	}

	// Deterministic Ed25519 keypairs for reproducible golden vectors.
	priv := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{0x11}, ed25519.SeedSize))
	pub := priv.Public().(ed25519.PublicKey)
	otherPriv := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{0x22}, ed25519.SeedSize))
	otherPub := otherPriv.Public().(ed25519.PublicKey)

	wasmPayload := []byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00}
	files := []signing.PackageFile{
		{Name: "plugin.wasm", Data: wasmPayload, Mode: 0o644},
	}

	mf := plugin.Manifest{
		ID:          "conformance-guard",
		Name:        sdui.LocalizedText{"zh-Hans": "一致性守卫", "en": "Conformance Guard"},
		Version:     "1.0.0",
		Runtime:     plugin.RuntimeWasm,
		Entrypoint:  "plugin.wasm",
		Permissions: []plugin.Permission{plugin.PermWorkspaceHook},
	}

	if err := signing.SignPackage(&mf, files, priv); err != nil {
		t.Fatalf("SignPackage: %v", err)
	}

	// 1. Canonical JSON stability: sorted keys at all levels, compact, signature/pubkey stripped.
	canon1, err := signing.CanonicalManifestPayload(mf)
	if err != nil {
		t.Fatalf("CanonicalManifestPayload #1: %v", err)
	}
	mfWithDifferentSig := mf
	mfWithDifferentSig.SignatureHex = strings.Repeat("aa", 64)
	mfWithDifferentSig.PublicKeyHex = strings.Repeat("bb", 32)
	canon2, err := signing.CanonicalManifestPayload(mfWithDifferentSig)
	if err != nil {
		t.Fatalf("CanonicalManifestPayload #2: %v", err)
	}
	if !bytes.Equal(canon1, canon2) {
		t.Fatalf("canonical payload not invariant under signature/pubkey mutation:\n1: %s\n2: %s", canon1, canon2)
	}
	wantCanon := `{"entrypoint":"plugin.wasm","files_sha256":{"plugin.wasm":"93a44bbb96c751218e4c00d479e4c14358122a389acca16205b1e4d0dc5f9476"},"id":"conformance-guard","name":{"en":"Conformance Guard","zh-Hans":"一致性守卫"},"permissions":["workspace.hook"],"runtime":"wasm","version":"1.0.0"}`
	if string(canon1) != wantCanon {
		t.Fatalf("canonical JSON mismatch:\ngot:  %s\nwant: %s", string(canon1), wantCanon)
	}

	// 2. Valid signed archive verifies cleanly.
	archiveBytes, digest, err := signing.BuildArchiveBytes(mf, files)
	if err != nil {
		t.Fatalf("BuildArchiveBytes: %v", err)
	}
	meta, err := signing.ExtractArchive(bytes.NewReader(archiveBytes), filepath.Join(t.TempDir(), "valid"))
	if err != nil {
		t.Fatalf("ExtractArchive valid: %v", err)
	}
	if meta.ArchiveSHA256 != digest {
		t.Fatalf("ArchiveSHA256 = %s, want %s", meta.ArchiveSHA256, digest)
	}
	if err := signing.VerifyArchive(meta, pub); err != nil {
		t.Fatalf("VerifyArchive valid failed: %v", err)
	}

	// 3. Tampered single payload byte rejected (files_sha256 mismatch).
	tamperedPayload := append([]byte(nil), wasmPayload...)
	tamperedPayload[len(tamperedPayload)-1] ^= 0x01
	tamperedArchive, _, err := signing.BuildArchiveBytes(mf, []signing.PackageFile{
		{Name: "plugin.wasm", Data: tamperedPayload, Mode: 0o644},
	})
	if err != nil {
		t.Fatalf("BuildArchiveBytes tampered payload: %v", err)
	}
	tamperedMeta, err := signing.ExtractArchive(bytes.NewReader(tamperedArchive), filepath.Join(t.TempDir(), "tampered-payload"))
	if err != nil {
		t.Fatalf("ExtractArchive tampered payload: %v", err)
	}
	if err := signing.VerifyArchive(tamperedMeta, pub); !errors.Is(err, signing.ErrPayloadDigestMismatch) {
		t.Fatalf("VerifyArchive(tampered payload) = %v, want ErrPayloadDigestMismatch", err)
	}

	// 4. Modified manifest field rejected (invalid Ed25519 signature).
	modifiedMF := mf
	modifiedMF.Version = "1.0.1"
	if err := signing.VerifyManifest(modifiedMF, pub); !errors.Is(err, signing.ErrInvalidSignature) {
		t.Fatalf("VerifyManifest(modified version) = %v, want ErrInvalidSignature", err)
	}
	modArchive, _, err := signing.BuildArchiveBytes(modifiedMF, files)
	if err != nil {
		t.Fatalf("BuildArchiveBytes modified manifest: %v", err)
	}
	modMeta, err := signing.ExtractArchive(bytes.NewReader(modArchive), filepath.Join(t.TempDir(), "modified-mf"))
	if err != nil {
		t.Fatalf("ExtractArchive modified manifest: %v", err)
	}
	if err := signing.VerifyArchive(modMeta, pub); !errors.Is(err, signing.ErrInvalidSignature) {
		t.Fatalf("VerifyArchive(modified manifest) = %v, want ErrInvalidSignature", err)
	}

	// 5. Unknown public key rejected.
	if err := signing.VerifyManifest(mf, otherPub); !errors.Is(err, signing.ErrUntrustedKey) {
		t.Fatalf("VerifyManifest(unknown pubkey) = %v, want ErrUntrustedKey", err)
	}
	if err := signing.VerifyArchive(meta, otherPub); !errors.Is(err, signing.ErrUntrustedKey) {
		t.Fatalf("VerifyArchive(unknown pubkey) = %v, want ErrUntrustedKey", err)
	}
}

func TestConformanceVectors_SecretsEncV2HKDFAndAAD(t *testing.T) {
	masterKey := bytes.Repeat([]byte{0x5A}, secretKeyBytes)
	t.Setenv(EnvPluginSecretsKey, hex.EncodeToString(masterKey))

	box, err := openSecretBoxWithOptions(t.TempDir(), secretBoxOptions{DisableOSKeyring: true})
	if err != nil {
		t.Fatalf("openSecretBoxWithOptions: %v", err)
	}

	secretVal := "sk-conformance-vector-9f8e7d6c"
	encV2, err := box.EncryptForPlugin("plugin-alpha", map[string]any{"api_key": secretVal})
	if err != nil {
		t.Fatalf("EncryptForPlugin: %v", err)
	}
	if !strings.HasPrefix(encV2, "enc:v2:") {
		t.Fatalf("expected enc:v2: prefix, got %q", encV2)
	}
	if strings.Contains(encV2, secretVal) {
		t.Fatalf("encrypted value leaked plaintext secret")
	}

	// 1. Decrypts cleanly for owning plugin.
	dec, err := box.DecryptForPlugin("plugin-alpha", encV2)
	if err != nil {
		t.Fatalf("DecryptForPlugin(owner): %v", err)
	}
	if dec["api_key"] != secretVal {
		t.Fatalf("decrypted api_key = %v, want %q", dec["api_key"], secretVal)
	}

	// 2. Fails when decrypted under another plugin ID (cross-plugin swap blocked).
	for _, otherID := range []string{"plugin-beta", "plugin-alpha-2", ""} {
		if _, err := box.DecryptForPlugin(otherID, encV2); err == nil {
			t.Errorf("expected DecryptForPlugin(%q) to fail for plugin-alpha ciphertext", otherID)
		}
	}

	// 3. Fails on bit-flipped ciphertext/tag and bit-flipped nonce.
	rawPayload, err := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(encV2, "enc:v2:"))
	if err != nil {
		t.Fatalf("base64 decode encV2: %v", err)
	}
	flipTag := append([]byte(nil), rawPayload...)
	flipTag[len(flipTag)-1] ^= 0x01
	if _, err := box.DecryptForPlugin("plugin-alpha", "enc:v2:"+base64.RawStdEncoding.EncodeToString(flipTag)); err == nil {
		t.Fatal("expected bit-flipped auth tag/ciphertext to fail decryption")
	}
	flipNonce := append([]byte(nil), rawPayload...)
	flipNonce[0] ^= 0x80
	if _, err := box.DecryptForPlugin("plugin-alpha", "enc:v2:"+base64.RawStdEncoding.EncodeToString(flipNonce)); err == nil {
		t.Fatal("expected bit-flipped nonce to fail decryption")
	}

	// 4. Legacy enc:v1: compatibility preserved for zero-downtime upgrade.
	encV1, err := box.Encrypt(map[string]any{"api_key": "legacy-v1-token"})
	if err != nil {
		t.Fatalf("Encrypt legacy v1: %v", err)
	}
	if !strings.HasPrefix(encV1, "enc:v1:") {
		t.Fatalf("expected enc:v1: prefix, got %q", encV1)
	}
	decLegacy, err := box.DecryptForPlugin("plugin-alpha", encV1)
	if err != nil || decLegacy["api_key"] != "legacy-v1-token" {
		t.Fatalf("legacy enc:v1: decrypt failed: dec=%+v err=%v", decLegacy, err)
	}
}

func TestConformanceVectors_ArchiveHardening(t *testing.T) {
	makeTarGz := func(write func(tw *tar.Writer)) []byte {
		var buf bytes.Buffer
		gz, err := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
		if err != nil {
			t.Fatalf("gzip.NewWriterLevel: %v", err)
		}
		tw := tar.NewWriter(gz)
		write(tw)
		_ = tw.Close()
		_ = gz.Close()
		return buf.Bytes()
	}

	validManifest := []byte(`{"id":"hardening-test","name":{"en":"Hardening"},"version":"1.0.0","runtime":"ui_patch","permissions":["ui.patch"]}`)

	t.Run("rejects parent path traversal", func(t *testing.T) {
		raw := makeTarGz(func(tw *tar.Writer) {
			_ = tw.WriteHeader(&tar.Header{Name: "../escape", Mode: 0o644, Size: 4, Typeflag: tar.TypeReg})
			_, _ = tw.Write([]byte("pwn!"))
		})
		if _, err := signing.ExtractArchive(bytes.NewReader(raw), t.TempDir()); !errors.Is(err, signing.ErrPathTraversal) {
			t.Fatalf("ExtractArchive(../escape) = %v, want ErrPathTraversal", err)
		}
	})

	t.Run("rejects absolute path", func(t *testing.T) {
		raw := makeTarGz(func(tw *tar.Writer) {
			_ = tw.WriteHeader(&tar.Header{Name: "/etc/passwd", Mode: 0o644, Size: 4, Typeflag: tar.TypeReg})
			_, _ = tw.Write([]byte("root"))
		})
		if _, err := signing.ExtractArchive(bytes.NewReader(raw), t.TempDir()); !errors.Is(err, signing.ErrPathTraversal) {
			t.Fatalf("ExtractArchive(/etc/passwd) = %v, want ErrPathTraversal", err)
		}
	})

	t.Run("rejects symlink entry", func(t *testing.T) {
		raw := makeTarGz(func(tw *tar.Writer) {
			_ = tw.WriteHeader(&tar.Header{Name: "sym", Linkname: "/etc/passwd", Typeflag: tar.TypeSymlink})
		})
		if _, err := signing.ExtractArchive(bytes.NewReader(raw), t.TempDir()); !errors.Is(err, signing.ErrSymlinkEscape) {
			t.Fatalf("ExtractArchive(symlink) = %v, want ErrSymlinkEscape", err)
		}
	})

	t.Run("rejects hardlink entry", func(t *testing.T) {
		raw := makeTarGz(func(tw *tar.Writer) {
			_ = tw.WriteHeader(&tar.Header{Name: "manifest.json", Mode: 0o644, Size: int64(len(validManifest)), Typeflag: tar.TypeReg})
			_, _ = tw.Write(validManifest)
			_ = tw.WriteHeader(&tar.Header{Name: "hardlink", Linkname: "manifest.json", Typeflag: tar.TypeLink})
		})
		if _, err := signing.ExtractArchive(bytes.NewReader(raw), t.TempDir()); !errors.Is(err, signing.ErrSymlinkEscape) {
			t.Fatalf("ExtractArchive(hardlink) = %v, want ErrSymlinkEscape", err)
		}
	})

	t.Run("rejects duplicate entries", func(t *testing.T) {
		raw := makeTarGz(func(tw *tar.Writer) {
			_ = tw.WriteHeader(&tar.Header{Name: "manifest.json", Mode: 0o644, Size: int64(len(validManifest)), Typeflag: tar.TypeReg})
			_, _ = tw.Write(validManifest)
			_ = tw.WriteHeader(&tar.Header{Name: "payload.bin", Mode: 0o644, Size: 3, Typeflag: tar.TypeReg})
			_, _ = tw.Write([]byte("one"))
			_ = tw.WriteHeader(&tar.Header{Name: "./payload.bin", Mode: 0o644, Size: 3, Typeflag: tar.TypeReg})
			_, _ = tw.Write([]byte("two"))
		})
		_, err := signing.ExtractArchive(bytes.NewReader(raw), t.TempDir())
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "duplicate") {
			t.Fatalf("ExtractArchive(duplicate) = %v, want duplicate entry error", err)
		}
	})

	t.Run("rejects oversized header and decompression bomb", func(t *testing.T) {
		// Case A: declared entry size exceeds MaxArchiveBytes (64 MiB).
		oversized := makeTarGz(func(tw *tar.Writer) {
			_ = tw.WriteHeader(&tar.Header{
				Name:     "huge.bin",
				Mode:     0o644,
				Size:     signing.MaxArchiveBytes + 1,
				Typeflag: tar.TypeReg,
			})
		})
		if _, err := signing.ExtractArchive(bytes.NewReader(oversized), t.TempDir()); !errors.Is(err, signing.ErrArchiveTooLarge) {
			t.Fatalf("ExtractArchive(oversized header) = %v, want ErrArchiveTooLarge", err)
		}

		// Case B: compact gzip bomb (~70 KiB compressed -> 66 MiB decompressed across two 33 MiB entries).
		const chunkSize = 33 << 20
		zeros := make([]byte, 1<<20)
		bomb := makeTarGz(func(tw *tar.Writer) {
			for _, name := range []string{"bomb1.bin", "bomb2.bin"} {
				if err := tw.WriteHeader(&tar.Header{
					Name:     name,
					Mode:     0o644,
					Size:     chunkSize,
					Typeflag: tar.TypeReg,
				}); err != nil {
					t.Fatalf("write bomb header %s: %v", name, err)
				}
				for written := 0; written < chunkSize; written += len(zeros) {
					if _, err := tw.Write(zeros); err != nil {
						t.Fatalf("write bomb body %s: %v", name, err)
					}
				}
			}
		})
		if int64(len(bomb)) >= signing.MaxArchiveBytes {
			t.Fatalf("expected compressed bomb (%d bytes) to be well under MaxArchiveBytes", len(bomb))
		}
		if _, err := signing.ExtractArchive(bytes.NewReader(bomb), t.TempDir()); !errors.Is(err, signing.ErrArchiveTooLarge) {
			t.Fatalf("ExtractArchive(decompression bomb) = %v, want ErrArchiveTooLarge", err)
		}
	})
}
