package signing

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"path/filepath"
	"testing"

	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
)

func TestSignVerifyAndArchiveRoundTrip(t *testing.T) {
	pub, priv, err := GenerateKeyPair()
	if err != nil {
		t.Fatalf("generate keypair: %v", err)
	}

	mf := plugin.Manifest{
		ID:          "mycode-agent-cline",
		Name:        sdui.LocalizedText{"en": "Cline", "zh-Hans": "Cline"},
		Version:     "1.0.0",
		Runtime:     plugin.RuntimeACPSpec,
		Permissions: []plugin.Permission{plugin.PermAgentProvider},
		Agent: &plugin.AgentManifestSpec{
			ProviderID:   "cline",
			DisplayName:  "Cline",
			Binary:       "cline",
			BrandSVGFile: "brand.svg",
			ACP:          &plugin.ACPSpec{Args: []string{"--acp"}},
		},
	}
	if err := SignManifest(&mf, priv); err != nil {
		t.Fatalf("sign manifest: %v", err)
	}
	if err := VerifyManifest(mf, pub); err != nil {
		t.Fatalf("verify manifest: %v", err)
	}

	// Untrusted key rejected.
	otherPub, _, _ := GenerateKeyPair()
	if err := VerifyManifest(mf, otherPub); !errors.Is(err, ErrUntrustedKey) {
		t.Fatalf("expected ErrUntrustedKey, got %v", err)
	}

	// Tampered manifest rejected.
	tampered := mf
	tampered.Version = "1.0.1"
	if err := VerifyManifest(tampered, pub); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature after tamper, got %v", err)
	}

	archiveBytes, digest, err := BuildArchiveBytes(mf, []PackageFile{
		{Name: "brand.svg", Data: []byte(`<svg viewBox="0 0 24 24"></svg>`)},
	})
	if err != nil {
		t.Fatalf("build archive: %v", err)
	}

	dest := filepath.Join(t.TempDir(), "extract")
	meta, err := ExtractArchive(bytes.NewReader(archiveBytes), dest)
	if err != nil {
		t.Fatalf("extract archive: %v", err)
	}
	if meta.ArchiveSHA256 != digest {
		t.Fatalf("digest mismatch: got %s want %s", meta.ArchiveSHA256, digest)
	}
	if meta.Manifest.ID != mf.ID || meta.FileCount != 2 {
		t.Fatalf("unexpected extracted meta: %+v", meta)
	}
}

func TestExtractArchiveRejectsTraversalAndSymlink(t *testing.T) {
	makeTarGz := func(write func(tw *tar.Writer)) []byte {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		write(tw)
		_ = tw.Close()
		_ = gz.Close()
		return buf.Bytes()
	}

	traversal := makeTarGz(func(tw *tar.Writer) {
		_ = tw.WriteHeader(&tar.Header{
			Name:     "../evil.txt",
			Mode:     0o644,
			Size:     4,
			Typeflag: tar.TypeReg,
		})
		_, _ = tw.Write([]byte("evil"))
	})
	if _, err := ExtractArchive(bytes.NewReader(traversal), t.TempDir()); !errors.Is(err, ErrPathTraversal) {
		t.Fatalf("expected ErrPathTraversal, got %v", err)
	}

	symlink := makeTarGz(func(tw *tar.Writer) {
		_ = tw.WriteHeader(&tar.Header{
			Name:     "escape",
			Linkname: "/etc/passwd",
			Typeflag: tar.TypeSymlink,
		})
	})
	if _, err := ExtractArchive(bytes.NewReader(symlink), t.TempDir()); !errors.Is(err, ErrSymlinkEscape) {
		t.Fatalf("expected ErrSymlinkEscape, got %v", err)
	}
}

func TestOfficialRootPublicKeysAndEnvOverride(t *testing.T) {
	base := OfficialRootPublicKeys()
	if len(base) != 1 || len(base[0]) != 32 {
		t.Fatalf("expected 1 valid 32-byte official root key, got %d", len(base))
	}
	extraPub, extraPriv, err := GenerateKeyPair()
	if err != nil {
		t.Fatalf("generate extra key: %v", err)
	}
	t.Setenv("MYCODE_PLUGIN_TRUSTED_PUBKEYS", string([]byte(hexEncode(extraPub)))+",invalid-hex")
	merged := OfficialRootPublicKeys()
	if len(merged) != 2 {
		t.Fatalf("expected 2 merged keys, got %d", len(merged))
	}
	mf := plugin.Manifest{
		ID:      "mycode-env-trusted",
		Name:    sdui.LocalizedText{"en": "Env Trusted"},
		Version: "1.0.0",
		Runtime: plugin.RuntimeUIPatch,
	}
	if err := SignManifest(&mf, extraPriv); err != nil {
		t.Fatalf("sign: %v", err)
	}
	if err := VerifyManifest(mf); err != nil {
		t.Fatalf("expected VerifyManifest with default keyring + env key to pass, got %v", err)
	}
}

func hexEncode(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, len(b)*2)
	for i, v := range b {
		out[i*2] = digits[v>>4]
		out[i*2+1] = digits[v&0x0f]
	}
	return string(out)
}
