package main

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mycode/internal/contract/plugin"
	"mycode/internal/pluginhost"
	"mycode/internal/pluginhost/signing"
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

func TestMergeCatalogEntriesMultiOSAndIdempotency(t *testing.T) {
	baseURL := "https://example.com/releases/download/plugins-v1.0.0"

	existing := []plugin.CatalogEntry{
		{
			Manifest:      plugin.Manifest{ID: "mycode-tool-guard", Version: "1.0.0", Runtime: plugin.RuntimeWasm},
			Source:        "official",
			DownloadURL:   baseURL + "/mycode-tool-guard-1.0.0.mcpkg",
			ArchiveSHA256: "aaaa",
			SizeBytes:     100,
			Verified:      true,
		},
		{
			Manifest:        plugin.Manifest{ID: "mycode-agent-pi", Version: "1.0.0", Runtime: plugin.RuntimeSidecar},
			Source:          "official",
			ArchiveFilename: "mycode-agent-pi-1.0.0-darwin-arm64.mcpkg",
			OS:              "darwin",
			Arch:            "arm64",
			DownloadURL:     baseURL + "/mycode-agent-pi-1.0.0-darwin-arm64.mcpkg",
			ArchiveSHA256:   "bbbb",
			SizeBytes:       200,
			Verified:        true,
		},
		// Legacy entry without ArchiveFilename: should still deduplicate by DownloadURL basename.
		{
			Manifest:      plugin.Manifest{ID: "mycode-agent-pi", Version: "1.0.0", Runtime: plugin.RuntimeSidecar},
			Source:        "official",
			DownloadURL:   baseURL + "/mycode-agent-pi-1.0.0-linux-amd64.mcpkg",
			ArchiveSHA256: "old-linux-sha",
			SizeBytes:     210,
			Verified:      true,
		},
	}

	incoming := []plugin.CatalogEntry{
		{
			Manifest:        plugin.Manifest{ID: "mycode-agent-pi", Version: "1.0.0", Runtime: plugin.RuntimeSidecar},
			Source:          "official",
			ArchiveFilename: "mycode-agent-pi-1.0.0-linux-amd64.mcpkg",
			OS:              "linux",
			Arch:            "amd64",
			DownloadURL:     baseURL + "/mycode-agent-pi-1.0.0-linux-amd64.mcpkg",
			ArchiveSHA256:   "new-linux-sha",
			SizeBytes:       215,
			Verified:        true,
		},
		{
			Manifest:        plugin.Manifest{ID: "mycode-agent-pi", Version: "1.0.0", Runtime: plugin.RuntimeSidecar},
			Source:          "official",
			ArchiveFilename: "mycode-agent-pi-1.0.0-windows-amd64.mcpkg",
			OS:              "windows",
			Arch:            "amd64",
			DownloadURL:     baseURL + "/mycode-agent-pi-1.0.0-windows-amd64.mcpkg",
			ArchiveSHA256:   "win-sha",
			SizeBytes:       220,
			Verified:        true,
		},
	}

	merged := mergeCatalogEntries(existing, incoming)
	if len(merged) != 4 {
		t.Fatalf("merged len = %d, want 4: %+v", len(merged), merged)
	}

	// Deterministic ordering by Manifest.ID then archive key.
	wantOrder := []string{
		"mycode-agent-pi-1.0.0-darwin-arm64.mcpkg",
		"mycode-agent-pi-1.0.0-linux-amd64.mcpkg",
		"mycode-agent-pi-1.0.0-windows-amd64.mcpkg",
		"mycode-tool-guard-1.0.0.mcpkg",
	}
	for i, want := range wantOrder {
		if got := catalogEntryKey(merged[i]); got != want {
			t.Fatalf("merged[%d] key = %q, want %q", i, got, want)
		}
	}
	if merged[1].ArchiveSHA256 != "new-linux-sha" || merged[1].SizeBytes != 215 {
		t.Fatalf("expected updated linux-amd64 entry, got %+v", merged[1])
	}

	// Idempotent re-merge with no DownloadURL (ArchiveFilename-only mode).
	noURL1 := []plugin.CatalogEntry{{
		Manifest:        plugin.Manifest{ID: "mycode-side", Version: "1.0.0", Runtime: plugin.RuntimeSidecar},
		ArchiveFilename: "mycode-side-1.0.0-darwin-arm64.mcpkg",
		OS:              "darwin",
		Arch:            "arm64",
		ArchiveSHA256:   "sha-d1",
	}}
	noURL2 := []plugin.CatalogEntry{{
		Manifest:        plugin.Manifest{ID: "mycode-side", Version: "1.0.0", Runtime: plugin.RuntimeSidecar},
		ArchiveFilename: "mycode-side-1.0.0-linux-arm64.mcpkg",
		OS:              "linux",
		Arch:            "arm64",
		ArchiveSHA256:   "sha-l1",
	}}
	acc := mergeCatalogEntries(noURL1, noURL2)
	if len(acc) != 2 {
		t.Fatalf("no-URL multi-OS merge len = %d, want 2", len(acc))
	}
	noURL2Updated := []plugin.CatalogEntry{{
		Manifest:        plugin.Manifest{ID: "mycode-side", Version: "1.0.0", Runtime: plugin.RuntimeSidecar},
		ArchiveFilename: "mycode-side-1.0.0-linux-arm64.mcpkg",
		OS:              "linux",
		Arch:            "arm64",
		ArchiveSHA256:   "sha-l2",
	}}
	acc2 := mergeCatalogEntries(acc, noURL2Updated)
	if len(acc2) != 2 || acc2[1].ArchiveSHA256 != "sha-l2" || acc2[0].ArchiveSHA256 != "sha-d1" {
		t.Fatalf("no-URL idempotent re-merge failed: %+v", acc2)
	}
}

func TestMergeChecksumLines(t *testing.T) {
	existing := strings.Join([]string{
		"1111  z-plugin-1.0.0.mcpkg",
		"2222  a-plugin-1.0.0-darwin-arm64.mcpkg",
		"",
	}, "\n")
	incoming := map[string]string{
		"a-plugin-1.0.0-darwin-arm64.mcpkg": "3333",
		"a-plugin-1.0.0-linux-amd64.mcpkg":  "4444",
	}
	lines := mergeChecksumLines(existing, incoming)
	want := []string{
		"3333  a-plugin-1.0.0-darwin-arm64.mcpkg",
		"4444  a-plugin-1.0.0-linux-amd64.mcpkg",
		"1111  z-plugin-1.0.0.mcpkg",
	}
	if len(lines) != len(want) {
		t.Fatalf("len(lines) = %d, want %d (%v)", len(lines), len(want), lines)
	}
	for i := range want {
		if lines[i] != want[i] {
			t.Fatalf("lines[%d] = %q, want %q", i, lines[i], want[i])
		}
	}
}

func TestRunPackRuntimeFilterAndMergeCatalog(t *testing.T) {
	pluginsDir := t.TempDir()
	outDir := t.TempDir()

	// 1. Universal ui_patch plugin.
	uiDir := filepath.Join(pluginsDir, "demo-ui")
	if err := os.MkdirAll(uiDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(uiDir, "manifest.json"), []byte(`{
		"id": "demo-ui",
		"name": {"en": "Demo UI"},
		"version": "1.0.0",
		"runtime": "ui_patch",
		"permissions": ["ui.patch"]
	}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// 2. Universal acp_spec plugin.
	acpDir := filepath.Join(pluginsDir, "demo-acp")
	if err := os.MkdirAll(acpDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(acpDir, "manifest.json"), []byte(`{
		"id": "demo-acp",
		"name": {"en": "Demo ACP"},
		"version": "1.0.0",
		"runtime": "acp_spec",
		"permissions": ["agent.provider"],
		"agent": {
			"provider_id": "demoacp",
			"display_name": "Demo ACP",
			"binary": "demoacp",
			"acp": {"args": ["--acp"]}
		}
	}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// 3. Minimal Go sidecar plugin.
	sidecarDir := filepath.Join(pluginsDir, "demo-sidecar")
	if err := os.MkdirAll(sidecarDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sidecarDir, "manifest.json"), []byte(`{
		"id": "demo-sidecar",
		"name": {"en": "Demo Sidecar"},
		"version": "1.0.0",
		"runtime": "sidecar",
		"entrypoint": "demo-sidecar",
		"permissions": ["kv.storage"]
	}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sidecarDir, "go.mod"), []byte("module demo-sidecar\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sidecarDir, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	readCatalog := func(t *testing.T) pluginhost.CatalogIndex {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(outDir, "catalog.json"))
		if err != nil {
			t.Fatalf("read catalog.json: %v", err)
		}
		var idx pluginhost.CatalogIndex
		if err := json.Unmarshal(raw, &idx); err != nil {
			t.Fatalf("unmarshal catalog.json: %v", err)
		}
		return idx
	}

	// Pass 1: darwin/arm64 full package with -prune.
	if err := runPack(packConfig{
		PluginsDir:   pluginsDir,
		OutDir:       outDir,
		TargetOS:     "darwin",
		TargetArch:   "arm64",
		BaseURL:      "https://example.com/rel",
		EphemeralKey: true,
		Verify:       true,
		Prune:        true,
	}); err != nil {
		t.Fatalf("pass 1 failed: %v", err)
	}
	idx1 := readCatalog(t)
	if len(idx1.Plugins) != 3 {
		t.Fatalf("pass 1 catalog len = %d, want 3", len(idx1.Plugins))
	}

	// Pass 2: linux/amd64 sidecar-only with -merge-catalog.
	if err := runPack(packConfig{
		PluginsDir:    pluginsDir,
		OutDir:        outDir,
		TargetOS:      "linux",
		TargetArch:    "amd64",
		BaseURL:       "https://example.com/rel",
		EphemeralKey:  true,
		Verify:        true,
		RuntimeFilter: "sidecar",
		MergeCatalog:  true,
	}); err != nil {
		t.Fatalf("pass 2 failed: %v", err)
	}
	idx2 := readCatalog(t)
	if len(idx2.Plugins) != 4 {
		t.Fatalf("pass 2 catalog len = %d, want 4", len(idx2.Plugins))
	}
	wantArchives := []string{
		"demo-acp-1.0.0.mcpkg",
		"demo-sidecar-1.0.0-darwin-arm64.mcpkg",
		"demo-sidecar-1.0.0-linux-amd64.mcpkg",
		"demo-ui-1.0.0.mcpkg",
	}
	for i, want := range wantArchives {
		if idx2.Plugins[i].ArchiveFilename != want {
			t.Fatalf("pass 2 plugins[%d].ArchiveFilename = %q, want %q", i, idx2.Plugins[i].ArchiveFilename, want)
		}
		if _, err := os.Stat(filepath.Join(outDir, want)); err != nil {
			t.Fatalf("expected archive %s on disk: %v", want, err)
		}
	}
	if idx2.Plugins[2].OS != "linux" || idx2.Plugins[2].Arch != "amd64" {
		t.Fatalf("expected linux/amd64 metadata, got %s/%s", idx2.Plugins[2].OS, idx2.Plugins[2].Arch)
	}

	sumsRaw, err := os.ReadFile(filepath.Join(outDir, "SHA256SUMS.txt"))
	if err != nil {
		t.Fatalf("read SHA256SUMS.txt: %v", err)
	}
	sumLines := strings.Split(strings.TrimSpace(string(sumsRaw)), "\n")
	if len(sumLines) != 4 {
		t.Fatalf("SHA256SUMS.txt lines = %d, want 4:\n%s", len(sumLines), string(sumsRaw))
	}

	// Pass 3: idempotent re-run of linux/amd64 sidecar-only.
	if err := runPack(packConfig{
		PluginsDir:    pluginsDir,
		OutDir:        outDir,
		TargetOS:      "linux",
		TargetArch:    "amd64",
		BaseURL:       "https://example.com/rel",
		EphemeralKey:  true,
		Verify:        true,
		RuntimeFilter: "sidecar",
		MergeCatalog:  true,
	}); err != nil {
		t.Fatalf("pass 3 failed: %v", err)
	}
	idx3 := readCatalog(t)
	if len(idx3.Plugins) != 4 {
		t.Fatalf("pass 3 idempotent catalog len = %d, want 4", len(idx3.Plugins))
	}

	// Pass 4: -prune takes precedence over -merge-catalog and resets catalog.
	if err := runPack(packConfig{
		PluginsDir:   pluginsDir,
		OutDir:       outDir,
		TargetOS:     "darwin",
		TargetArch:   "arm64",
		BaseURL:      "https://example.com/rel",
		EphemeralKey: true,
		Verify:       true,
		Prune:        true,
		MergeCatalog: true,
	}); err != nil {
		t.Fatalf("pass 4 failed: %v", err)
	}
	idx4 := readCatalog(t)
	if len(idx4.Plugins) != 3 {
		t.Fatalf("pass 4 prune catalog len = %d, want 3", len(idx4.Plugins))
	}

	// Pass 5: invalid -runtime returns error.
	if err := runPack(packConfig{
		PluginsDir:    pluginsDir,
		OutDir:        outDir,
		TargetOS:      "linux",
		TargetArch:    "amd64",
		RuntimeFilter: "bogus_runtime",
	}); err == nil {
		t.Fatalf("expected error for invalid -runtime filter")
	}
}

func TestRunPackPrebuiltWasmAndInvalidMagicRejection(t *testing.T) {
	// Valid minimal WebAssembly v1 binary header (\x00asm + version 1).
	minimalValidWasm := []byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00}

	t.Run("packages prebuilt wasm without go sources", func(t *testing.T) {
		pluginsDir := t.TempDir()
		outDir := t.TempDir()
		wasmDir := filepath.Join(pluginsDir, "demo-prebuilt-wasm")
		if err := os.MkdirAll(wasmDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wasmDir, "manifest.json"), []byte(`{
			"id": "demo-prebuilt-wasm",
			"name": {"en": "Demo Prebuilt Wasm"},
			"version": "1.2.3",
			"runtime": "wasm",
			"entrypoint": "plugin.wasm",
			"permissions": ["workspace.hook"]
		}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wasmDir, "plugin.wasm"), minimalValidWasm, 0o644); err != nil {
			t.Fatal(err)
		}

		if err := runPack(packConfig{
			PluginsDir:    pluginsDir,
			OutDir:        outDir,
			EphemeralKey:  true,
			Verify:        true,
			RuntimeFilter: "wasm",
		}); err != nil {
			t.Fatalf("runPack prebuilt wasm failed: %v", err)
		}

		archivePath := filepath.Join(outDir, "demo-prebuilt-wasm-1.2.3.mcpkg")
		if _, err := os.Stat(archivePath); err != nil {
			t.Fatalf("expected packaged archive %s: %v", archivePath, err)
		}
		rawCatalog, err := os.ReadFile(filepath.Join(outDir, "catalog.json"))
		if err != nil {
			t.Fatalf("read catalog.json: %v", err)
		}
		var idx pluginhost.CatalogIndex
		if err := json.Unmarshal(rawCatalog, &idx); err != nil {
			t.Fatalf("unmarshal catalog.json: %v", err)
		}
		if len(idx.Plugins) != 1 || idx.Plugins[0].Manifest.ID != "demo-prebuilt-wasm" || !idx.Plugins[0].Verified {
			t.Fatalf("unexpected catalog entries: %+v", idx.Plugins)
		}
	})

	t.Run("rejects prebuilt wasm with invalid magic bytes", func(t *testing.T) {
		pluginsDir := t.TempDir()
		outDir := t.TempDir()
		wasmDir := filepath.Join(pluginsDir, "corrupt-wasm")
		if err := os.MkdirAll(wasmDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wasmDir, "manifest.json"), []byte(`{
			"id": "corrupt-wasm",
			"name": {"en": "Corrupt Wasm"},
			"version": "1.0.0",
			"runtime": "wasm",
			"entrypoint": "corrupt.wasm",
			"permissions": ["workspace.hook"]
		}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wasmDir, "corrupt.wasm"), []byte("not-a-wasm-binary"), 0o644); err != nil {
			t.Fatal(err)
		}

		err := runPack(packConfig{
			PluginsDir:    pluginsDir,
			OutDir:        outDir,
			EphemeralKey:  true,
			Verify:        true,
			RuntimeFilter: "wasm",
		})
		if err == nil {
			t.Fatal("expected error for corrupt prebuilt wasm magic bytes, got nil")
		}
		if !strings.Contains(strings.ToLower(err.Error()), "invalid wasm magic") {
			t.Fatalf("expected invalid wasm magic error, got: %v", err)
		}
	})

	t.Run("rejects prebuilt wasm with truncated file", func(t *testing.T) {
		pluginsDir := t.TempDir()
		outDir := t.TempDir()
		wasmDir := filepath.Join(pluginsDir, "short-wasm")
		if err := os.MkdirAll(wasmDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wasmDir, "manifest.json"), []byte(`{
			"id": "short-wasm",
			"name": {"en": "Short Wasm"},
			"version": "1.0.0",
			"runtime": "wasm",
			"entrypoint": "short.wasm",
			"permissions": ["workspace.hook"]
		}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wasmDir, "short.wasm"), []byte{0x00, 0x61}, 0o644); err != nil {
			t.Fatal(err)
		}

		err := runPack(packConfig{
			PluginsDir:    pluginsDir,
			OutDir:        outDir,
			EphemeralKey:  true,
			Verify:        true,
			RuntimeFilter: "wasm",
		})
		if err == nil {
			t.Fatal("expected error for truncated prebuilt wasm file, got nil")
		}
		if !strings.Contains(strings.ToLower(err.Error()), "invalid wasm magic") {
			t.Fatalf("expected invalid wasm magic error for truncated file, got: %v", err)
		}
	})
}

func TestRequireOfficialSigning(t *testing.T) {
	t.Setenv("MYCODE_REQUIRE_OFFICIAL_SIGNING", "1")
	pub, priv, err := signing.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MYCODE_PLUGIN_TRUSTED_PUBKEYS", hex.EncodeToString(pub))
	out := filepath.Join(t.TempDir(), "release")
	// Even an otherwise trusted key or a fabricated public half must be rejected
	// before any files are created or pruned.
	root, err := hex.DecodeString(signing.OfficialRootPublicKeyHex)
	if err != nil || len(root) != ed25519.PublicKeySize {
		t.Fatal("invalid built-in public key")
	}
	for name, cfg := range map[string]packConfig{
		"missing":          {},
		"blank":            {SignKeyHex: " "},
		"ephemeral":        {EphemeralKey: true},
		"extra trust root": {SignKeyHex: hex.EncodeToString(priv)},
		"mismatched seed":  {SignKeyHex: hex.EncodeToString(append(priv.Seed(), root...))},
	} {
		cfg.OutDir = out
		if err := runPack(cfg); err == nil || !strings.Contains(err.Error(), "official plugin signing") {
			t.Fatalf("%s: expected official key rejection, got %v", name, err)
		}
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatalf("unexpected output after rejection: %v", err)
	}

	// Simulate a matching built-in key without using a release credential.
	original := signing.OfficialRootPublicKeyHex
	t.Cleanup(func() { signing.OfficialRootPublicKeyHex = original })
	signing.OfficialRootPublicKeyHex = hex.EncodeToString(pub)
	plugins := t.TempDir()
	dir := filepath.Join(plugins, "demo-ui")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := []byte(`{"id":"demo-ui","name":{"en":"Demo UI"},"version":"1.0.0","runtime":"ui_patch","permissions":["ui.patch"]}`)
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), manifest, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, key := range [][]byte{priv.Seed(), priv} {
		if err := runPack(packConfig{PluginsDir: plugins, OutDir: out, SignKeyHex: hex.EncodeToString(key)}); err != nil {
			t.Fatalf("matching %d-byte signing key rejected: %v", len(key), err)
		}
	}
}
