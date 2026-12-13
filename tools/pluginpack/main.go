// Command pluginpack deterministically compiles, signs, packages, and verifies
// MyCode .mcpkg archives, generating catalog.json and SHA256SUMS.txt.
package main

import (
	"bytes"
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
	var (
		pluginsDir   = flag.String("plugins-dir", "plugins", "directory containing plugin subdirectories")
		outDir       = flag.String("out", "dist/plugins", "output directory for .mcpkg archives, catalog.json, and SHA256SUMS.txt")
		targetOS     = flag.String("goos", runtime.GOOS, "target GOOS for L2 sidecar plugins")
		targetArch   = flag.String("goarch", runtime.GOARCH, "target GOARCH for L2 sidecar plugins")
		baseURL      = flag.String("base-url", "", "optional release base URL used to populate download_url in catalog.json")
		signKeyHex   = flag.String("sign-key-hex", "", "optional hex-encoded Ed25519 private key (64 bytes = 128 hex chars)")
		ephemeralKey = flag.Bool("ephemeral-key", false, "generate an ephemeral Ed25519 signing key for local verification")
		verify       = flag.Bool("verify", true, "re-inspect every generated .mcpkg archive after writing")
		onlyFilter   = flag.String("only", "", "optional comma-separated directory names to package")
	)
	flag.Parse()

	var (
		privKey ed25519.PrivateKey
		pubKey  ed25519.PublicKey
	)
	if hexStr := strings.TrimSpace(*signKeyHex); hexStr != "" {
		raw, err := hex.DecodeString(hexStr)
		if err != nil || len(raw) != ed25519.PrivateKeySize {
			fatalf("invalid -sign-key-hex (expected %d hex bytes)", ed25519.PrivateKeySize)
		}
		privKey = ed25519.PrivateKey(raw)
		pubKey = privKey.Public().(ed25519.PublicKey)
	} else if *ephemeralKey {
		pub, priv, err := signing.GenerateKeyPair()
		if err != nil {
			fatalf("generate ephemeral key: %v", err)
		}
		pubKey, privKey = pub, priv
		fmt.Printf("ephemeral public key: %s\n", hex.EncodeToString(pubKey))
	}

	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		fatalf("mkdir %s: %v", *outDir, err)
	}

	allowDirs := map[string]bool{}
	if strings.TrimSpace(*onlyFilter) != "" {
		for _, p := range strings.Split(*onlyFilter, ",") {
			if name := strings.TrimSpace(p); name != "" {
				allowDirs[name] = true
			}
		}
	}

	entries, err := os.ReadDir(*pluginsDir)
	if err != nil {
		fatalf("read %s: %v", *pluginsDir, err)
	}
	var dirs []string
	for _, de := range entries {
		if !de.IsDir() {
			continue
		}
		if len(allowDirs) > 0 && !allowDirs[de.Name()] {
			continue
		}
		if _, err := os.Stat(filepath.Join(*pluginsDir, de.Name(), "manifest.json")); err == nil {
			dirs = append(dirs, de.Name())
		}
	}
	sort.Strings(dirs)
	if len(dirs) == 0 {
		fatalf("no plugins with manifest.json found under %s", *pluginsDir)
	}

	var (
		catalogEntries []plugin.CatalogEntry
		checksumLines  []string
	)
	base := strings.TrimRight(strings.TrimSpace(*baseURL), "/")

	for _, dirName := range dirs {
		pDir := filepath.Join(*pluginsDir, dirName)
		rawMf, err := os.ReadFile(filepath.Join(pDir, "manifest.json"))
		if err != nil {
			fatalf("read %s/manifest.json: %v", pDir, err)
		}
		var mf plugin.Manifest
		if err := json.Unmarshal(rawMf, &mf); err != nil {
			fatalf("parse %s/manifest.json: %v", pDir, err)
		}
		if err := plugin.ValidateManifest(mf); err != nil {
			fatalf("invalid manifest %s: %v", pDir, err)
		}

		var pkgFiles []signing.PackageFile
		// Attach brand SVG if declared.
		if mf.Agent != nil && strings.TrimSpace(mf.Agent.BrandSVGFile) != "" {
			rel := filepath.FromSlash(strings.TrimSpace(mf.Agent.BrandSVGFile))
			svgData, err := os.ReadFile(filepath.Join(pDir, rel))
			if err != nil {
				fatalf("read %s/%s: %v", pDir, rel, err)
			}
			pkgFiles = append(pkgFiles, signing.PackageFile{
				Name: strings.TrimSpace(mf.Agent.BrandSVGFile),
				Data: svgData,
				Mode: 0o644,
			})
		}

		archiveName := fmt.Sprintf("%s-%s.mcpkg", mf.ID, mf.Version)
		switch mf.Runtime {
		case plugin.RuntimeWasm:
			tmpOut := filepath.Join(os.TempDir(), fmt.Sprintf("pluginpack-%s-%d.wasm", mf.ID, time.Now().UnixNano()))
			defer os.Remove(tmpOut)
			cmd := exec.Command("go", "build", "-buildmode=c-shared", "-ldflags=-s -w", "-o", tmpOut, ".")
			cmd.Dir = pDir
			cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm", "CGO_ENABLED=0")
			if out, err := cmd.CombinedOutput(); err != nil {
				fatalf("build wasm %s: %v\n%s", pDir, err, string(out))
			}
			binBytes, err := os.ReadFile(tmpOut)
			if err != nil {
				fatalf("read built wasm %s: %v", tmpOut, err)
			}
			pkgFiles = append(pkgFiles, signing.PackageFile{Name: mf.Entrypoint, Data: binBytes, Mode: 0o644})

		case plugin.RuntimeSidecar:
			entryName := mf.Entrypoint
			if *targetOS == "windows" && !strings.HasSuffix(strings.ToLower(entryName), ".exe") {
				entryName += ".exe"
				mf.Entrypoint = entryName
			}
			tmpOut := filepath.Join(os.TempDir(), fmt.Sprintf("pluginpack-%s-%d", mf.ID, time.Now().UnixNano()))
			defer os.Remove(tmpOut)
			cmd := exec.Command("go", "build", "-ldflags=-s -w", "-o", tmpOut, ".")
			cmd.Dir = pDir
			cmd.Env = append(os.Environ(), "GOOS="+*targetOS, "GOARCH="+*targetArch, "CGO_ENABLED=0")
			if out, err := cmd.CombinedOutput(); err != nil {
				fatalf("build sidecar %s (%s/%s): %v\n%s", pDir, *targetOS, *targetArch, err, string(out))
			}
			binBytes, err := os.ReadFile(tmpOut)
			if err != nil {
				fatalf("read built sidecar %s: %v", tmpOut, err)
			}
			pkgFiles = append(pkgFiles, signing.PackageFile{Name: entryName, Data: binBytes, Mode: 0o755})
			archiveName = fmt.Sprintf("%s-%s-%s-%s.mcpkg", mf.ID, mf.Version, *targetOS, *targetArch)
		}

		verified := false
		if len(privKey) > 0 {
			if err := signing.SignManifest(&mf, privKey); err != nil {
				fatalf("sign %s: %v", mf.ID, err)
			}
			verified = true
		}

		archiveBytes, digest, err := signing.BuildArchiveBytes(mf, pkgFiles)
		if err != nil {
			fatalf("build archive %s: %v", mf.ID, err)
		}
		destPath := filepath.Join(*outDir, archiveName)
		if err := os.WriteFile(destPath, archiveBytes, 0o644); err != nil {
			fatalf("write %s: %v", destPath, err)
		}

		if *verify {
			meta, err := signing.InspectArchive(bytes.NewReader(archiveBytes))
			if err != nil {
				fatalf("verify %s: %v", archiveName, err)
			}
			if meta.ArchiveSHA256 != digest {
				fatalf("verify %s: digest mismatch", archiveName)
			}
			if len(pubKey) > 0 {
				if err := signing.VerifyManifest(meta.Manifest, pubKey); err != nil {
					fatalf("verify signature %s: %v", archiveName, err)
				}
			}
		}

		dlURL := ""
		if base != "" {
			dlURL = base + "/" + archiveName
		}
		catalogEntries = append(catalogEntries, plugin.CatalogEntry{
			Manifest:      mf,
			Source:        "official",
			DownloadURL:   dlURL,
			ArchiveSHA256: digest,
			SizeBytes:     int64(len(archiveBytes)),
			Verified:      verified,
		})
		checksumLines = append(checksumLines, fmt.Sprintf("%s  %s", digest, archiveName))
		fmt.Printf("packaged %-44s (%6d bytes, %s)\n", archiveName, len(archiveBytes), mf.Runtime)
	}

	sort.Strings(checksumLines)
	if err := os.WriteFile(filepath.Join(*outDir, "SHA256SUMS.txt"), []byte(strings.Join(checksumLines, "\n")+"\n"), 0o644); err != nil {
		fatalf("write SHA256SUMS.txt: %v", err)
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
	if err := os.WriteFile(filepath.Join(*outDir, "catalog.json"), append(idxBytes, '\n'), 0o644); err != nil {
		fatalf("write catalog.json: %v", err)
	}
	fmt.Printf("wrote %d plugin(s) to %s (catalog.json + SHA256SUMS.txt)\n", len(catalogEntries), *outDir)
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "pluginpack: "+format+"\n", args...)
	os.Exit(1)
}
