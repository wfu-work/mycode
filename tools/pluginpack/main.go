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
		signKeyHex   = flag.String("sign-key-hex", "", "optional hex-encoded Ed25519 private key (32-byte seed or 64-byte full key)")
		signKeyFile  = flag.String("sign-key-file", "", "optional path to file containing hex-encoded Ed25519 private key")
		keygenPath   = flag.String("keygen", "", "generate a new Ed25519 signing keypair, write private key (0600) to path, and print public key hex")
		ephemeralKey = flag.Bool("ephemeral-key", false, "generate an ephemeral Ed25519 signing key for local verification")
		verify       = flag.Bool("verify", true, "extract and cryptographically verify every generated .mcpkg archive")
		prune        = flag.Bool("prune", false, "remove pre-existing .mcpkg files in -out before packaging (ignored when -only is set)")
		onlyFilter   = flag.String("only", "", "optional comma-separated directory names to package")
	)
	flag.Parse()

	if kp := strings.TrimSpace(*keygenPath); kp != "" {
		runKeygen(kp)
		return
	}

	privKey, pubKey := resolveSigningKey(strings.TrimSpace(*signKeyHex), strings.TrimSpace(*signKeyFile), *ephemeralKey)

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

	if *prune && len(allowDirs) == 0 {
		if old, err := os.ReadDir(*outDir); err == nil {
			for _, de := range old {
				if !de.IsDir() && strings.HasSuffix(strings.ToLower(de.Name()), ".mcpkg") {
					_ = os.Remove(filepath.Join(*outDir, de.Name()))
				}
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
			binBytes := compileWasm(pDir, mf.Entrypoint)
			pkgFiles = append(pkgFiles, signing.PackageFile{Name: mf.Entrypoint, Data: binBytes, Mode: 0o644})

		case plugin.RuntimeSidecar:
			entryName := mf.Entrypoint
			if *targetOS == "windows" && !strings.HasSuffix(strings.ToLower(entryName), ".exe") {
				entryName += ".exe"
				mf.Entrypoint = entryName
			}
			binBytes := compileSidecar(pDir, entryName, *targetOS, *targetArch)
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
			verifyDir, err := os.MkdirTemp("", "pluginpack-verify-*")
			if err != nil {
				fatalf("mkdir temp: %v", err)
			}
			meta, err := signing.ExtractArchive(bytes.NewReader(archiveBytes), verifyDir)
			_ = os.RemoveAll(verifyDir)
			if err != nil {
				fatalf("verify extract %s: %v", archiveName, err)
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
		sigLabel := "unsigned"
		if verified {
			sigLabel = "signed"
		}
		fmt.Printf("packaged %-52s (%7d bytes, %-8s, %s)\n", archiveName, len(archiveBytes), mf.Runtime, sigLabel)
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

func runKeygen(destPath string) {
	if strings.HasPrefix(destPath, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			destPath = filepath.Join(home, destPath[2:])
		}
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0o700); err != nil {
		fatalf("create key dir: %v", err)
	}
	pub, priv, err := signing.GenerateKeyPair()
	if err != nil {
		fatalf("generate keypair: %v", err)
	}
	if err := os.WriteFile(destPath, []byte(hex.EncodeToString(priv)+"\n"), 0o600); err != nil {
		fatalf("write private key %s: %v", destPath, err)
	}
	pubPath := destPath + ".pub"
	pubHex := hex.EncodeToString(pub)
	if err := os.WriteFile(pubPath, []byte(pubHex+"\n"), 0o644); err != nil {
		fatalf("write public key %s: %v", pubPath, err)
	}
	fmt.Printf("Private key (0600): %s\n", destPath)
	fmt.Printf("Public key  (0644): %s\n", pubPath)
	fmt.Printf("Public key hex:     %s\n", pubHex)
}

func resolveSigningKey(keyHex, keyFile string, ephemeral bool) (ed25519.PrivateKey, ed25519.PublicKey) {
	rawHex := keyHex
	if rawHex == "" && keyFile != "" {
		p := keyFile
		if strings.HasPrefix(p, "~/") {
			if home, err := os.UserHomeDir(); err == nil {
				p = filepath.Join(home, p[2:])
			}
		}
		b, err := os.ReadFile(p)
		if err != nil {
			fatalf("read -sign-key-file %s: %v", p, err)
		}
		rawHex = strings.TrimSpace(string(b))
	}
	if rawHex != "" {
		raw, err := hex.DecodeString(rawHex)
		if err != nil {
			fatalf("decode signing key hex: %v", err)
		}
		switch len(raw) {
		case ed25519.SeedSize:
			priv := ed25519.NewKeyFromSeed(raw)
			return priv, priv.Public().(ed25519.PublicKey)
		case ed25519.PrivateKeySize:
			priv := ed25519.PrivateKey(raw)
			return priv, priv.Public().(ed25519.PublicKey)
		default:
			fatalf("invalid signing key length %d bytes (expected %d or %d)", len(raw), ed25519.SeedSize, ed25519.PrivateKeySize)
		}
	}
	if ephemeral {
		pub, priv, err := signing.GenerateKeyPair()
		if err != nil {
			fatalf("generate ephemeral key: %v", err)
		}
		fmt.Printf("ephemeral public key: %s\n", hex.EncodeToString(pub))
		return priv, pub
	}
	return nil, nil
}

func compileWasm(pluginDir, entry string) []byte {
	tmpDir, err := os.MkdirTemp("", "pluginpack-wasm-*")
	if err != nil {
		fatalf("mkdir temp: %v", err)
	}
	defer os.RemoveAll(tmpDir)
	outFile := filepath.Join(tmpDir, filepath.Base(entry))
	cmd := exec.Command("go", "build", "-buildmode=c-shared", "-trimpath", "-ldflags=-s -w", "-o", outFile, ".")
	cmd.Dir = pluginDir
	cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm", "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		fatalf("build wasm %s: %v\n%s", pluginDir, err, string(out))
	}
	binBytes, err := os.ReadFile(outFile)
	if err != nil {
		fatalf("read built wasm %s: %v", outFile, err)
	}
	return binBytes
}

func compileSidecar(pluginDir, entry, goos, goarch string) []byte {
	tmpDir, err := os.MkdirTemp("", "pluginpack-sidecar-*")
	if err != nil {
		fatalf("mkdir temp: %v", err)
	}
	defer os.RemoveAll(tmpDir)
	outFile := filepath.Join(tmpDir, filepath.Base(entry))
	cmd := exec.Command("go", "build", "-trimpath", "-ldflags=-s -w", "-o", outFile, ".")
	cmd.Dir = pluginDir
	cmd.Env = append(os.Environ(), "GOOS="+goos, "GOARCH="+goarch, "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		fatalf("build sidecar %s (%s/%s): %v\n%s", pluginDir, goos, goarch, err, string(out))
	}
	binBytes, err := os.ReadFile(outFile)
	if err != nil {
		fatalf("read built sidecar %s: %v", outFile, err)
	}
	return binBytes
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "pluginpack: "+format+"\n", args...)
	os.Exit(1)
}
