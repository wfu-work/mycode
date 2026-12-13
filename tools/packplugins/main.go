// Command packplugins compiles and packages all first-party MyCode client
// plugins under plugins/* into deterministic .mcpkg archives, catalog.json,
// and SHA256SUMS.
package main

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"mycode/internal/contract/plugin"
	"mycode/internal/pluginhost"
	"mycode/internal/pluginhost/signing"
)

func main() {
	srcDir := flag.String("src", "plugins", "root directory containing plugin subdirectories")
	outDir := flag.String("out", "build/catalog", "output directory for .mcpkg archives and catalog.json")
	targetOS := flag.String("os", runtime.GOOS, "target GOOS for L2 sidecar binaries")
	targetArch := flag.String("arch", runtime.GOARCH, "target GOARCH for L2 sidecar binaries")
	signKeyHex := flag.String("sign-key-hex", "", "optional Ed25519 private key hex (64-byte seed or full key) to sign manifests")
	flag.Parse()

	var priv ed25519.PrivateKey
	if rawKey := strings.TrimSpace(*signKeyHex); rawKey != "" {
		b, err := hex.DecodeString(rawKey)
		if err != nil {
			fatalf("decode sign-key-hex: %v", err)
		}
		switch len(b) {
		case ed25519.SeedSize:
			priv = ed25519.NewKeyFromSeed(b)
		case ed25519.PrivateKeySize:
			priv = ed25519.PrivateKey(b)
		default:
			fatalf("invalid Ed25519 key length %d", len(b))
		}
	}

	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		fatalf("create out dir: %v", err)
	}
	// Prune stale .mcpkg outputs so removed/renamed versions never linger.
	if old, err := os.ReadDir(*outDir); err == nil {
		for _, de := range old {
			if !de.IsDir() && strings.HasSuffix(strings.ToLower(de.Name()), ".mcpkg") {
				_ = os.Remove(filepath.Join(*outDir, de.Name()))
			}
		}
	}

	entries, err := os.ReadDir(*srcDir)
	if err != nil {
		fatalf("read src dir %s: %v", *srcDir, err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })

	var (
		catalogEntries []plugin.CatalogEntry
		checksumLines  []string
	)
	for _, de := range entries {
		if !de.IsDir() {
			continue
		}
		pDir := filepath.Join(*srcDir, de.Name())
		mfPath := filepath.Join(pDir, "manifest.json")
		rawMF, err := os.ReadFile(mfPath)
		if err != nil {
			continue
		}
		var mf plugin.Manifest
		if err := json.Unmarshal(rawMF, &mf); err != nil {
			fatalf("parse %s: %v", mfPath, err)
		}
		if err := plugin.ValidateManifest(mf); err != nil {
			fatalf("validate %s: %v", mfPath, err)
		}

		var pkgFiles []signing.PackageFile
		if mf.Agent != nil && strings.TrimSpace(mf.Agent.BrandSVGFile) != "" {
			rel := filepath.FromSlash(strings.TrimSpace(mf.Agent.BrandSVGFile))
			svgBytes, err := os.ReadFile(filepath.Join(pDir, rel))
			if err != nil {
				fatalf("read brand svg for %s: %v", mf.ID, err)
			}
			pkgFiles = append(pkgFiles, signing.PackageFile{
				Name: strings.TrimSpace(mf.Agent.BrandSVGFile),
				Data: svgBytes,
				Mode: 0o644,
			})
		}

		switch mf.Runtime {
		case plugin.RuntimeWasm:
			wasmBytes := compileWasm(pDir, mf.Entrypoint)
			pkgFiles = append(pkgFiles, signing.PackageFile{
				Name: mf.Entrypoint,
				Data: wasmBytes,
				Mode: 0o644,
			})
		case plugin.RuntimeSidecar:
			binBytes := compileSidecar(pDir, mf.Entrypoint, *targetOS, *targetArch)
			pkgFiles = append(pkgFiles, signing.PackageFile{
				Name: mf.Entrypoint,
				Data: binBytes,
				Mode: 0o755,
			})
		case plugin.RuntimeACPSpec, plugin.RuntimeUIPatch:
			// Declarative zero-binary plugins.
		default:
			fatalf("unsupported runtime %q in %s", mf.Runtime, mfPath)
		}

		if len(priv) > 0 {
			if err := signing.SignManifest(&mf, priv); err != nil {
				fatalf("sign %s: %v", mf.ID, err)
			}
		}

		archiveBytes, digest, err := signing.BuildArchiveBytes(mf, pkgFiles)
		if err != nil {
			fatalf("pack %s: %v", mf.ID, err)
		}

		// Round-trip verification via ExtractArchive.
		verifyDir, err := os.MkdirTemp("", "mycode-pack-verify-*")
		if err != nil {
			fatalf("mkdir temp: %v", err)
		}
		if _, err := signing.ExtractArchive(strings.NewReader(string(archiveBytes)), verifyDir); err != nil {
			_ = os.RemoveAll(verifyDir)
			fatalf("verify extracted archive for %s: %v", mf.ID, err)
		}
		_ = os.RemoveAll(verifyDir)

		archiveName := fmt.Sprintf("%s-%s.mcpkg", mf.ID, mf.Version)
		archivePath := filepath.Join(*outDir, archiveName)
		if err := os.WriteFile(archivePath, archiveBytes, 0o644); err != nil {
			fatalf("write %s: %v", archivePath, err)
		}

		checksumLines = append(checksumLines, fmt.Sprintf("%s  %s", digest, archiveName))
		catalogEntries = append(catalogEntries, plugin.CatalogEntry{
			Manifest:      mf,
			Source:        "official",
			ArchiveSHA256: digest,
			Verified:      len(priv) > 0,
		})
		fmt.Printf("  packed %-28s %-9s %7d B  sha256=%s\n", mf.ID, mf.Runtime, len(archiveBytes), digest[:12])
	}

	idx := pluginhost.CatalogIndex{
		SchemaVersion: 1,
		GeneratedAt:   time.Now().UTC().Format(time.RFC3339),
		Plugins:       catalogEntries,
	}
	idxBytes, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		fatalf("marshal catalog.json: %v", err)
	}
	idxBytes = append(idxBytes, '\n')
	if err := os.WriteFile(filepath.Join(*outDir, "catalog.json"), idxBytes, 0o644); err != nil {
		fatalf("write catalog.json: %v", err)
	}

	sort.Strings(checksumLines)
	if err := os.WriteFile(filepath.Join(*outDir, "SHA256SUMS"), []byte(strings.Join(checksumLines, "\n")+"\n"), 0o644); err != nil {
		fatalf("write SHA256SUMS: %v", err)
	}
	fmt.Printf("==> Packaged %d plugins into %s (%s/%s)\n", len(catalogEntries), *outDir, *targetOS, *targetArch)
}

func compileWasm(pluginDir, entry string) []byte {
	tmpDir, err := os.MkdirTemp("", "mycode-wasm-build-*")
	if err != nil {
		fatalf("mkdir temp: %v", err)
	}
	defer os.RemoveAll(tmpDir)
	outFile := filepath.Join(tmpDir, filepath.Base(entry))
	cmd := exec.Command("go", "build", "-buildmode=c-shared", "-trimpath", "-ldflags=-s -w", "-o", outFile, ".")
	cmd.Dir = pluginDir
	cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm", "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		fatalf("compile wasm %s: %v\n%s", pluginDir, err, string(out))
	}
	data, err := os.ReadFile(outFile)
	if err != nil {
		fatalf("read wasm output: %v", err)
	}
	return data
}

func compileSidecar(pluginDir, entry, goos, goarch string) []byte {
	tmpDir, err := os.MkdirTemp("", "mycode-sidecar-build-*")
	if err != nil {
		fatalf("mkdir temp: %v", err)
	}
	defer os.RemoveAll(tmpDir)
	outFile := filepath.Join(tmpDir, filepath.Base(entry))
	cmd := exec.Command("go", "build", "-trimpath", "-ldflags=-s -w", "-o", outFile, ".")
	cmd.Dir = pluginDir
	cmd.Env = append(os.Environ(), "GOOS="+goos, "GOARCH="+goarch, "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		fatalf("compile sidecar %s (%s/%s): %v\n%s", pluginDir, goos, goarch, err, string(out))
	}
	data, err := os.ReadFile(outFile)
	if err != nil {
		fatalf("read sidecar output: %v", err)
	}
	return data
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "packplugins: "+format+"\n", args...)
	os.Exit(1)
}
