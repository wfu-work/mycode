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
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"mycode/internal/contract/plugin"
	"mycode/internal/pluginhost"
	"mycode/internal/pluginhost/signing"
)

type packConfig struct {
	PluginsDir    string
	OutDir        string
	TargetOS      string
	TargetArch    string
	BaseURL       string
	SignKeyHex    string
	SignKeyFile   string
	EphemeralKey  bool
	Verify        bool
	Prune         bool
	MergeCatalog  bool
	OnlyFilter    string
	RuntimeFilter string
}

func main() {
	var (
		pluginsDir    = flag.String("plugins-dir", "plugins", "directory containing plugin subdirectories")
		outDir        = flag.String("out", "dist/plugins", "output directory for .mcpkg archives, catalog.json, and SHA256SUMS.txt")
		targetOS      = flag.String("goos", runtime.GOOS, "target GOOS for L2 sidecar plugins")
		targetArch    = flag.String("goarch", runtime.GOARCH, "target GOARCH for L2 sidecar plugins")
		baseURL       = flag.String("base-url", "", "optional release base URL used to populate download_url in catalog.json")
		signKeyEnv    = flag.Bool("sign-key-env", false, "load signing key from MYCODE_PLUGIN_SIGNING_KEY_HEX")
		signKeyHex    = flag.String("sign-key-hex", "", "optional hex-encoded Ed25519 private key (32-byte seed or 64-byte full key)")
		signKeyFile   = flag.String("sign-key-file", "", "optional path to file containing hex-encoded Ed25519 private key")
		keygenPath    = flag.String("keygen", "", "generate a new Ed25519 signing keypair, write private key (0600) to path, and print public key hex")
		ephemeralKey  = flag.Bool("ephemeral-key", false, "generate an ephemeral Ed25519 signing key for local verification")
		verify        = flag.Bool("verify", true, "extract and cryptographically verify every generated .mcpkg archive")
		prune         = flag.Bool("prune", false, "remove pre-existing .mcpkg files in -out before packaging (ignored when -only or -runtime is set; disables -merge-catalog)")
		mergeCatalog  = flag.Bool("merge-catalog", false, "merge newly packaged entries into existing catalog.json and SHA256SUMS.txt in -out (ignored when -prune is set)")
		onlyFilter    = flag.String("only", "", "optional comma-separated directory names to package")
		runtimeFilter = flag.String("runtime", "", "optional comma-separated runtime filter (e.g. sidecar, wasm, acp_spec, ui_patch)")
	)
	flag.Parse()
	if *signKeyEnv {
		*signKeyHex = os.Getenv("MYCODE_PLUGIN_SIGNING_KEY_HEX")
	}

	if kp := strings.TrimSpace(*keygenPath); kp != "" {
		runKeygen(kp)
		return
	}

	if err := runPack(packConfig{
		PluginsDir:    *pluginsDir,
		OutDir:        *outDir,
		TargetOS:      *targetOS,
		TargetArch:    *targetArch,
		BaseURL:       *baseURL,
		SignKeyHex:    *signKeyHex,
		SignKeyFile:   *signKeyFile,
		EphemeralKey:  *ephemeralKey,
		Verify:        *verify,
		Prune:         *prune,
		MergeCatalog:  *mergeCatalog,
		OnlyFilter:    *onlyFilter,
		RuntimeFilter: *runtimeFilter,
	}); err != nil {
		fatalf("%v", err)
	}
}

func runPack(cfg packConfig) error {
	if cfg.TargetOS == "" {
		cfg.TargetOS = runtime.GOOS
	}
	if cfg.TargetArch == "" {
		cfg.TargetArch = runtime.GOARCH
	}

	privKey, pubKey, err := resolveSigningKeyErr(strings.TrimSpace(cfg.SignKeyHex), strings.TrimSpace(cfg.SignKeyFile), cfg.EphemeralKey)
	if err != nil {
		return err
	}

	if os.Getenv("MYCODE_REQUIRE_OFFICIAL_SIGNING") == "1" {
		// Extra runtime trust roots must never authorize production signing.
		// A 64-byte Ed25519 private key also carries a caller-supplied public half.
		if len(privKey) != ed25519.PrivateKeySize ||
			!strings.EqualFold(hex.EncodeToString(pubKey), signing.OfficialRootPublicKeyHex) ||
			!privKey.Equal(ed25519.NewKeyFromSeed(privKey.Seed())) {
			return fmt.Errorf("official plugin signing requires the private key matching the built-in public key")
		}
		cfg.Verify = true
	}

	allowRuntimes, err := parseRuntimeFilter(cfg.RuntimeFilter)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(cfg.OutDir, 0o755); err != nil {
		return fmt.Errorf("mkdir %s: %w", cfg.OutDir, err)
	}

	allowDirs := map[string]bool{}
	if strings.TrimSpace(cfg.OnlyFilter) != "" {
		for _, p := range strings.Split(cfg.OnlyFilter, ",") {
			if name := strings.TrimSpace(p); name != "" {
				allowDirs[name] = true
			}
		}
	}

	if cfg.Prune && len(allowDirs) == 0 && len(allowRuntimes) == 0 {
		if old, err := os.ReadDir(cfg.OutDir); err == nil {
			for _, de := range old {
				if !de.IsDir() && strings.HasSuffix(strings.ToLower(de.Name()), ".mcpkg") {
					_ = os.Remove(filepath.Join(cfg.OutDir, de.Name()))
				}
			}
		}
	}

	entries, err := os.ReadDir(cfg.PluginsDir)
	if err != nil {
		return fmt.Errorf("read %s: %w", cfg.PluginsDir, err)
	}
	var dirs []string
	for _, de := range entries {
		if !de.IsDir() {
			continue
		}
		if len(allowDirs) > 0 && !allowDirs[de.Name()] {
			continue
		}
		if _, err := os.Stat(filepath.Join(cfg.PluginsDir, de.Name(), "manifest.json")); err == nil {
			dirs = append(dirs, de.Name())
		}
	}
	sort.Strings(dirs)
	if len(dirs) == 0 {
		return fmt.Errorf("no plugins with manifest.json found under %s", cfg.PluginsDir)
	}

	var (
		newEntries   []plugin.CatalogEntry
		newChecksums = make(map[string]string, len(dirs))
	)
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")

	for _, dirName := range dirs {
		pDir := filepath.Join(cfg.PluginsDir, dirName)
		rawMf, err := os.ReadFile(filepath.Join(pDir, "manifest.json"))
		if err != nil {
			return fmt.Errorf("read %s/manifest.json: %w", pDir, err)
		}
		var mf plugin.Manifest
		if err := json.Unmarshal(rawMf, &mf); err != nil {
			return fmt.Errorf("parse %s/manifest.json: %w", pDir, err)
		}
		if err := plugin.ValidateManifest(mf); err != nil {
			return fmt.Errorf("invalid manifest %s: %w", pDir, err)
		}
		if len(allowRuntimes) > 0 && !allowRuntimes[mf.Runtime] {
			continue
		}

		var pkgFiles []signing.PackageFile
		if mf.Agent != nil && strings.TrimSpace(mf.Agent.BrandSVGFile) != "" {
			rel := filepath.FromSlash(strings.TrimSpace(mf.Agent.BrandSVGFile))
			svgData, err := os.ReadFile(filepath.Join(pDir, rel))
			if err != nil {
				return fmt.Errorf("read %s/%s: %w", pDir, rel, err)
			}
			pkgFiles = append(pkgFiles, signing.PackageFile{
				Name: strings.TrimSpace(mf.Agent.BrandSVGFile),
				Data: svgData,
				Mode: 0o644,
			})
		}

		archiveName := fmt.Sprintf("%s-%s.mcpkg", mf.ID, mf.Version)
		var entryOS, entryArch string
		switch mf.Runtime {
		case plugin.RuntimeWasm:
			binBytes, err := compileWasm(pDir, mf.Entrypoint)
			if err != nil {
				return err
			}
			pkgFiles = append(pkgFiles, signing.PackageFile{Name: mf.Entrypoint, Data: binBytes, Mode: 0o644})

		case plugin.RuntimeSidecar:
			entryName := mf.Entrypoint
			if cfg.TargetOS == "windows" && !strings.HasSuffix(strings.ToLower(entryName), ".exe") {
				entryName += ".exe"
				mf.Entrypoint = entryName
			}
			binBytes, err := compileSidecar(pDir, entryName, cfg.TargetOS, cfg.TargetArch)
			if err != nil {
				return err
			}
			pkgFiles = append(pkgFiles, signing.PackageFile{Name: entryName, Data: binBytes, Mode: 0o755})
			archiveName = fmt.Sprintf("%s-%s-%s-%s.mcpkg", mf.ID, mf.Version, cfg.TargetOS, cfg.TargetArch)
			entryOS = cfg.TargetOS
			entryArch = cfg.TargetArch
		}

		verified := false
		if len(privKey) > 0 {
			if err := signing.SignPackage(&mf, pkgFiles, privKey); err != nil {
				return fmt.Errorf("sign %s: %w", mf.ID, err)
			}
			verified = true
		}

		archiveBytes, digest, err := signing.BuildArchiveBytes(mf, pkgFiles)
		if err != nil {
			return fmt.Errorf("build archive %s: %w", mf.ID, err)
		}
		destPath := filepath.Join(cfg.OutDir, archiveName)
		if err := os.WriteFile(destPath, archiveBytes, 0o644); err != nil {
			return fmt.Errorf("write %s: %w", destPath, err)
		}

		if cfg.Verify {
			verifyDir, err := os.MkdirTemp("", "pluginpack-verify-*")
			if err != nil {
				return fmt.Errorf("mkdir temp: %w", err)
			}
			meta, err := signing.ExtractArchive(bytes.NewReader(archiveBytes), verifyDir)
			_ = os.RemoveAll(verifyDir)
			if err != nil {
				return fmt.Errorf("verify extract %s: %w", archiveName, err)
			}
			if meta.ArchiveSHA256 != digest {
				return fmt.Errorf("verify %s: digest mismatch", archiveName)
			}
			if len(pubKey) > 0 {
				if err := signing.VerifyArchive(meta, pubKey); err != nil {
					return fmt.Errorf("verify signature %s: %w", archiveName, err)
				}
			}
		}

		dlURL := ""
		if base != "" {
			dlURL = base + "/" + archiveName
		}
		newEntries = append(newEntries, plugin.CatalogEntry{
			Manifest:        mf,
			Source:          "official",
			ArchiveFilename: archiveName,
			OS:              entryOS,
			Arch:            entryArch,
			DownloadURL:     dlURL,
			ArchiveSHA256:   digest,
			SizeBytes:       int64(len(archiveBytes)),
			Verified:        verified,
		})
		newChecksums[archiveName] = digest
		sigLabel := "unsigned"
		if verified {
			sigLabel = "signed"
		}
		fmt.Printf("packaged %-52s (%7d bytes, %-8s, %s)\n", archiveName, len(archiveBytes), mf.Runtime, sigLabel)
	}

	if len(newEntries) == 0 {
		return fmt.Errorf("no plugins matched filter under %s", cfg.PluginsDir)
	}

	var existingEntries []plugin.CatalogEntry
	var existingSums string
	if cfg.MergeCatalog && !cfg.Prune {
		catalogPath := filepath.Join(cfg.OutDir, "catalog.json")
		if raw, err := os.ReadFile(catalogPath); err == nil && len(bytes.TrimSpace(raw)) > 0 {
			var existingIdx pluginhost.CatalogIndex
			if err := json.Unmarshal(raw, &existingIdx); err != nil {
				return fmt.Errorf("parse existing %s: %w", catalogPath, err)
			}
			existingEntries = existingIdx.Plugins
		} else if err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("read existing %s: %w", catalogPath, err)
		}

		sumsPath := filepath.Join(cfg.OutDir, "SHA256SUMS.txt")
		if raw, err := os.ReadFile(sumsPath); err == nil {
			existingSums = string(raw)
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("read existing %s: %w", sumsPath, err)
		}
	}

	catalogEntries := mergeCatalogEntries(existingEntries, newEntries)
	checksumLines := mergeChecksumLines(existingSums, newChecksums)
	if err := os.WriteFile(filepath.Join(cfg.OutDir, "SHA256SUMS.txt"), []byte(strings.Join(checksumLines, "\n")+"\n"), 0o644); err != nil {
		return fmt.Errorf("write SHA256SUMS.txt: %w", err)
	}

	idx := pluginhost.CatalogIndex{
		SchemaVersion: 1,
		GeneratedAt:   time.Now().UTC().Format(time.RFC3339),
		Plugins:       catalogEntries,
	}
	idxBytes, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal catalog.json: %w", err)
	}
	if err := os.WriteFile(filepath.Join(cfg.OutDir, "catalog.json"), append(idxBytes, '\n'), 0o644); err != nil {
		return fmt.Errorf("write catalog.json: %w", err)
	}
	fmt.Printf("wrote %d plugin(s) to %s (catalog.json + SHA256SUMS.txt)\n", len(catalogEntries), cfg.OutDir)
	return nil
}

func parseRuntimeFilter(raw string) (map[plugin.RuntimeKind]bool, error) {
	out := map[plugin.RuntimeKind]bool{}
	if strings.TrimSpace(raw) == "" {
		return out, nil
	}
	for _, part := range strings.Split(raw, ",") {
		rt := plugin.RuntimeKind(strings.ToLower(strings.TrimSpace(part)))
		if rt == "" {
			continue
		}
		switch rt {
		case plugin.RuntimeInProcess, plugin.RuntimeWasm, plugin.RuntimeSidecar, plugin.RuntimeACPSpec, plugin.RuntimeUIPatch:
			out[rt] = true
		default:
			return nil, fmt.Errorf("unsupported -runtime filter value %q (expected sidecar, wasm, acp_spec, ui_patch, or in_process)", part)
		}
	}
	return out, nil
}

func catalogEntryKey(e plugin.CatalogEntry) string {
	if name := strings.TrimSpace(e.ArchiveFilename); name != "" {
		return name
	}
	if u := strings.TrimSpace(e.DownloadURL); u != "" {
		base := path.Base(u)
		if strings.HasSuffix(strings.ToLower(base), ".mcpkg") {
			return base
		}
		return u
	}
	if e.OS != "" || e.Arch != "" {
		return fmt.Sprintf("%s-%s-%s-%s.mcpkg", e.Manifest.ID, e.Manifest.Version, e.OS, e.Arch)
	}
	return fmt.Sprintf("%s-%s.mcpkg", e.Manifest.ID, e.Manifest.Version)
}

func mergeCatalogEntries(existing, incoming []plugin.CatalogEntry) []plugin.CatalogEntry {
	byKey := make(map[string]plugin.CatalogEntry, len(existing)+len(incoming))
	for _, e := range existing {
		byKey[catalogEntryKey(e)] = e
	}
	for _, e := range incoming {
		byKey[catalogEntryKey(e)] = e
	}
	merged := make([]plugin.CatalogEntry, 0, len(byKey))
	for _, e := range byKey {
		merged = append(merged, e)
	}
	sort.Slice(merged, func(i, j int) bool {
		if merged[i].Manifest.ID != merged[j].Manifest.ID {
			return merged[i].Manifest.ID < merged[j].Manifest.ID
		}
		ki := catalogEntryKey(merged[i])
		kj := catalogEntryKey(merged[j])
		if ki != kj {
			return ki < kj
		}
		return merged[i].DownloadURL < merged[j].DownloadURL
	})
	return merged
}

func mergeChecksumLines(existingContent string, incoming map[string]string) []string {
	byName := make(map[string]string, len(incoming))
	for _, rawLine := range strings.Split(existingContent, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		byName[fields[1]] = fields[0]
	}
	for name, digest := range incoming {
		if strings.TrimSpace(name) == "" || strings.TrimSpace(digest) == "" {
			continue
		}
		byName[name] = digest
	}
	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	sort.Strings(names)
	lines := make([]string, 0, len(names))
	for _, name := range names {
		lines = append(lines, fmt.Sprintf("%s  %s", byName[name], name))
	}
	return lines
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
	priv, pub, err := resolveSigningKeyErr(keyHex, keyFile, ephemeral)
	if err != nil {
		fatalf("%v", err)
	}
	return priv, pub
}

func resolveSigningKeyErr(keyHex, keyFile string, ephemeral bool) (ed25519.PrivateKey, ed25519.PublicKey, error) {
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
			return nil, nil, fmt.Errorf("read -sign-key-file %s: %w", p, err)
		}
		rawHex = strings.TrimSpace(string(b))
	}
	if rawHex != "" {
		raw, err := hex.DecodeString(rawHex)
		if err != nil {
			return nil, nil, fmt.Errorf("decode signing key hex: %w", err)
		}
		switch len(raw) {
		case ed25519.SeedSize:
			priv := ed25519.NewKeyFromSeed(raw)
			return priv, priv.Public().(ed25519.PublicKey), nil
		case ed25519.PrivateKeySize:
			priv := ed25519.PrivateKey(raw)
			return priv, priv.Public().(ed25519.PublicKey), nil
		default:
			return nil, nil, fmt.Errorf("invalid signing key length %d bytes (expected %d or %d)", len(raw), ed25519.SeedSize, ed25519.PrivateKeySize)
		}
	}
	if ephemeral {
		pub, priv, err := signing.GenerateKeyPair()
		if err != nil {
			return nil, nil, fmt.Errorf("generate ephemeral key: %w", err)
		}
		fmt.Printf("ephemeral public key: %s\n", hex.EncodeToString(pub))
		return priv, pub, nil
	}
	return nil, nil, nil
}

var wasmMagic = []byte{0x00, 0x61, 0x73, 0x6d}

func hasGoSourceFiles(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, de := range entries {
		if de.IsDir() {
			continue
		}
		name := de.Name()
		if strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go") {
			return true
		}
	}
	return false
}

func compileWasm(pluginDir, entry string) ([]byte, error) {
	if !hasGoSourceFiles(pluginDir) {
		// Allow prebuilt .wasm binaries (e.g. TinyGo, Rust, WAT) when no Go source exists.
		rel := strings.TrimSpace(entry)
		clean := path.Clean(rel)
		if rel == "" || strings.Contains(rel, "\\") || strings.HasPrefix(rel, "/") ||
			clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") {
			return nil, fmt.Errorf("invalid wasm entrypoint path %q in %s", entry, pluginDir)
		}
		prebuiltPath := filepath.Join(pluginDir, filepath.FromSlash(clean))
		raw, err := os.ReadFile(prebuiltPath)
		if err != nil {
			return nil, fmt.Errorf("read prebuilt wasm %s: %w", prebuiltPath, err)
		}
		if len(raw) < len(wasmMagic) || !bytes.Equal(raw[:len(wasmMagic)], wasmMagic) {
			return nil, fmt.Errorf("invalid wasm magic header in %s", prebuiltPath)
		}
		return raw, nil
	}

	tmpDir, err := os.MkdirTemp("", "pluginpack-wasm-*")
	if err != nil {
		return nil, fmt.Errorf("mkdir temp: %w", err)
	}
	defer os.RemoveAll(tmpDir)
	outFile := filepath.Join(tmpDir, filepath.Base(entry))
	cmd := exec.Command("go", "build", "-buildmode=c-shared", "-trimpath", "-ldflags=-s -w", "-o", outFile, ".")
	cmd.Dir = pluginDir
	cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm", "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("build wasm %s: %w\n%s", pluginDir, err, string(out))
	}
	binBytes, err := os.ReadFile(outFile)
	if err != nil {
		return nil, fmt.Errorf("read built wasm %s: %w", outFile, err)
	}
	if len(binBytes) < len(wasmMagic) || !bytes.Equal(binBytes[:len(wasmMagic)], wasmMagic) {
		return nil, fmt.Errorf("compiled artifact for %s is not a valid wasm module", pluginDir)
	}
	return binBytes, nil
}

func compileSidecar(pluginDir, entry, goos, goarch string) ([]byte, error) {
	tmpDir, err := os.MkdirTemp("", "pluginpack-sidecar-*")
	if err != nil {
		return nil, fmt.Errorf("mkdir temp: %w", err)
	}
	defer os.RemoveAll(tmpDir)
	outFile := filepath.Join(tmpDir, filepath.Base(entry))
	cmd := exec.Command("go", "build", "-trimpath", "-ldflags=-s -w", "-o", outFile, ".")
	cmd.Dir = pluginDir
	cmd.Env = append(os.Environ(), "GOOS="+goos, "GOARCH="+goarch, "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("build sidecar %s (%s/%s): %w\n%s", pluginDir, goos, goarch, err, string(out))
	}
	binBytes, err := os.ReadFile(outFile)
	if err != nil {
		return nil, fmt.Errorf("read built sidecar %s: %w", outFile, err)
	}
	return binBytes, nil
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "pluginpack: "+format+"\n", args...)
	os.Exit(1)
}
