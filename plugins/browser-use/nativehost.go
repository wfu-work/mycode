package main

import (
	"context"
	"embed"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	nativeHostName     = "com.mycode.browser"
	builtinExtensionID = "gplgakjdfjbdffajlepepiiookjfplkj"
	nativeHostFlag     = "--native-host"
	defaultBridgeAddr  = "127.0.0.1:9333"
)

//go:embed extension/*
var embeddedExtensionFS embed.FS

// NativeHostStatus reports Chrome MV3 extension extraction and Native Messaging registration state.
type NativeHostStatus struct {
	HostName          string   `json:"host_name"`
	Registered        bool     `json:"registered"`
	Browsers          []string `json:"browsers,omitempty"`
	ManifestPaths     []string `json:"manifest_paths,omitempty"`
	LauncherPath      string   `json:"launcher_path,omitempty"`
	ExtensionDir      string   `json:"extension_dir,omitempty"`
	ExtensionReady    bool     `json:"extension_ready"`
	ExtensionID       string   `json:"extension_id"`
	AllowedOrigins    []string `json:"allowed_origins,omitempty"`
	DetectedBrowsers  []string `json:"detected_browsers,omitempty"`
}

type nativeHostManager struct {
	homeDirFn    func() (string, error)
	exePathFn    func() (string, error)
	goos         string
	openFolderFn func(ctx context.Context, dir string) error
}

func newNativeHostManager() *nativeHostManager {
	return &nativeHostManager{
		homeDirFn: os.UserHomeDir,
		exePathFn: os.Executable,
		goos:      runtime.GOOS,
		openFolderFn: func(ctx context.Context, dir string) error {
			switch runtime.GOOS {
			case "darwin":
				return exec.CommandContext(ctx, "open", dir).Run()
			case "windows":
				return exec.CommandContext(ctx, "explorer", dir).Run()
			default:
				return exec.CommandContext(ctx, "xdg-open", dir).Run()
			}
		},
	}
}

func (m *nativeHostManager) extensionDir() (string, error) {
	home, err := m.homeDirFn()
	if err != nil {
		return "", err
	}
	switch m.goos {
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "MyCode", "browser-extension"), nil
	case "windows":
		if appData := os.Getenv("APPDATA"); appData != "" {
			return filepath.Join(appData, "MyCode", "browser-extension"), nil
		}
		return filepath.Join(home, "AppData", "Roaming", "MyCode", "browser-extension"), nil
	default:
		return filepath.Join(home, ".local", "share", "mycode", "browser-extension"), nil
	}
}

func (m *nativeHostManager) launcherScriptPath() (string, error) {
	home, err := m.homeDirFn()
	if err != nil {
		return "", err
	}
	binDir := filepath.Join(home, ".mycode", "bin")
	if m.goos == "windows" {
		return filepath.Join(binDir, "mycode-browser-host.cmd"), nil
	}
	return filepath.Join(binDir, "mycode-browser-host"), nil
}

type browserManifestDir struct {
	Browser string
	Dir     string
}

func (m *nativeHostManager) chromiumManifestDirs() ([]browserManifestDir, error) {
	home, err := m.homeDirFn()
	if err != nil {
		return nil, err
	}
	switch m.goos {
	case "darwin":
		sup := filepath.Join(home, "Library", "Application Support")
		return []browserManifestDir{
			{Browser: "Chrome", Dir: filepath.Join(sup, "Google", "Chrome", "NativeMessagingHosts")},
			{Browser: "Edge", Dir: filepath.Join(sup, "Microsoft Edge", "NativeMessagingHosts")},
			{Browser: "Brave", Dir: filepath.Join(sup, "BraveSoftware", "Brave-Browser", "NativeMessagingHosts")},
			{Browser: "Arc", Dir: filepath.Join(sup, "Arc", "User Data", "NativeMessagingHosts")},
			{Browser: "Chromium", Dir: filepath.Join(sup, "Chromium", "NativeMessagingHosts")},
		}, nil
	case "linux":
		cfg := filepath.Join(home, ".config")
		return []browserManifestDir{
			{Browser: "Chrome", Dir: filepath.Join(cfg, "google-chrome", "NativeMessagingHosts")},
			{Browser: "Chromium", Dir: filepath.Join(cfg, "chromium", "NativeMessagingHosts")},
			{Browser: "Brave", Dir: filepath.Join(cfg, "BraveSoftware", "Brave-Browser", "NativeMessagingHosts")},
			{Browser: "Edge", Dir: filepath.Join(cfg, "microsoft-edge", "NativeMessagingHosts")},
		}, nil
	default:
		return []browserManifestDir{
			{Browser: "MyCode", Dir: filepath.Join(home, ".mycode", "native-messaging")},
		}, nil
	}
}

// ExtractExtension unpacks the embedded MV3 Chrome extension into a stable local folder.
func (m *nativeHostManager) ExtractExtension() (string, error) {
	dest, err := m.extensionDir()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return "", fmt.Errorf("create extension dir: %w", err)
	}
	entries, err := fs.ReadDir(embeddedExtensionFS, "extension")
	if err != nil {
		return "", err
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		data, err := embeddedExtensionFS.ReadFile("extension/" + entry.Name())
		if err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(dest, entry.Name()), data, 0o644); err != nil {
			return "", err
		}
	}
	return dest, nil
}

func formatChromeOrigin(rawID string) string {
	s := strings.TrimSpace(rawID)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "chrome-extension://") {
		if !strings.HasSuffix(s, "/") {
			s += "/"
		}
		return s
	}
	return "chrome-extension://" + strings.ToLower(s) + "/"
}

// Install registers com.mycode.browser Native Messaging manifests across installed Chromium browsers
// and ensures the unpacked MV3 Chrome extension directory is up to date.
func (m *nativeHostManager) Install(extraIDs []string, bridgeAddr string) (NativeHostStatus, error) {
	extDir, err := m.ExtractExtension()
	if err != nil {
		return NativeHostStatus{}, err
	}
	exe, err := m.exePathFn()
	if err != nil {
		return NativeHostStatus{}, fmt.Errorf("resolve executable path: %w", err)
	}
	launcher, err := m.launcherScriptPath()
	if err != nil {
		return NativeHostStatus{}, err
	}
	if err := os.MkdirAll(filepath.Dir(launcher), 0o755); err != nil {
		return NativeHostStatus{}, err
	}
	if strings.TrimSpace(bridgeAddr) == "" {
		bridgeAddr = defaultBridgeAddr
	}
	bridgeAddr = strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(bridgeAddr), "http://"), "https://")
	bridgeAddr = strings.TrimRight(bridgeAddr, "/")

	var script string
	if m.goos == "windows" {
		script = fmt.Sprintf("@echo off\r\nset MYCODE_BROWSER_BRIDGE_ADDR=%s\r\n\"%s\" %s %%*\r\n", bridgeAddr, exe, nativeHostFlag)
	} else {
		escExe := strings.ReplaceAll(exe, "'", `'\''`)
		escAddr := strings.ReplaceAll(bridgeAddr, "'", `'\''`)
		script = fmt.Sprintf("#!/bin/sh\nexport MYCODE_BROWSER_BRIDGE_ADDR='%s'\nexec '%s' %s \"$@\"\n", escAddr, escExe, nativeHostFlag)
	}
	if err := os.WriteFile(launcher, []byte(script), 0o755); err != nil {
		return NativeHostStatus{}, fmt.Errorf("write launcher script: %w", err)
	}

	dirs, err := m.chromiumManifestDirs()
	if err != nil {
		return NativeHostStatus{}, err
	}

	originSet := map[string]bool{
		formatChromeOrigin(builtinExtensionID): true,
	}
	for _, raw := range extraIDs {
		for _, part := range strings.Split(raw, ",") {
			if orig := formatChromeOrigin(part); orig != "" {
				originSet[orig] = true
			}
		}
	}
	// Preserve any previously registered chrome-extension:// origins.
	for _, d := range dirs {
		existingPath := filepath.Join(d.Dir, nativeHostName+".json")
		if b, rerr := os.ReadFile(existingPath); rerr == nil {
			var parsed struct {
				AllowedOrigins []string `json:"allowed_origins"`
			}
			if json.Unmarshal(b, &parsed) == nil {
				for _, o := range parsed.AllowedOrigins {
					if strings.HasPrefix(o, "chrome-extension://") {
						originSet[o] = true
					}
				}
			}
		}
	}
	origins := make([]string, 0, len(originSet))
	for o := range originSet {
		origins = append(origins, o)
	}
	sort.Strings(origins)

	manifestDoc := map[string]any{
		"name":            nativeHostName,
		"description":     "MyCode Browser Extension Native Messaging Host",
		"path":            launcher,
		"type":            "stdio",
		"allowed_origins": origins,
	}
	manifestBytes, err := json.MarshalIndent(manifestDoc, "", "  ")
	if err != nil {
		return NativeHostStatus{}, err
	}

	var installedBrowsers []string
	var installedPaths []string
	for _, d := range dirs {
		parentDir := filepath.Dir(d.Dir)
		_, statErr := os.Stat(parentDir)
		// Write to every browser whose profile support dir exists, plus Chrome as default fallback.
		if statErr != nil && d.Browser != "Chrome" && d.Browser != "MyCode" {
			continue
		}
		if err := os.MkdirAll(d.Dir, 0o755); err != nil {
			continue
		}
		targetFile := filepath.Join(d.Dir, nativeHostName+".json")
		if err := os.WriteFile(targetFile, manifestBytes, 0o644); err == nil {
			installedBrowsers = append(installedBrowsers, d.Browser)
			installedPaths = append(installedPaths, targetFile)
		}
	}

	return NativeHostStatus{
		HostName:       nativeHostName,
		Registered:     len(installedPaths) > 0,
		Browsers:       installedBrowsers,
		ManifestPaths:  installedPaths,
		LauncherPath:   launcher,
		ExtensionDir:   extDir,
		ExtensionReady: true,
		ExtensionID:    builtinExtensionID,
		AllowedOrigins: origins,
	}, nil
}

// Status inspects current extension extraction and Native Messaging Host registration state.
func (m *nativeHostManager) Status() NativeHostStatus {
	st := NativeHostStatus{
		HostName:    nativeHostName,
		ExtensionID: builtinExtensionID,
	}
	if dir, err := m.extensionDir(); err == nil {
		st.ExtensionDir = dir
		if _, serr := os.Stat(filepath.Join(dir, "manifest.json")); serr == nil {
			st.ExtensionReady = true
		}
	}
	if launcher, err := m.launcherScriptPath(); err == nil {
		st.LauncherPath = launcher
	}
	dirs, err := m.chromiumManifestDirs()
	if err != nil {
		return st
	}
	for _, d := range dirs {
		if _, serr := os.Stat(filepath.Dir(d.Dir)); serr == nil {
			st.DetectedBrowsers = append(st.DetectedBrowsers, d.Browser)
		}
		p := filepath.Join(d.Dir, nativeHostName+".json")
		if b, rerr := os.ReadFile(p); rerr == nil {
			st.Registered = true
			st.Browsers = append(st.Browsers, d.Browser)
			st.ManifestPaths = append(st.ManifestPaths, p)
			var parsed struct {
				AllowedOrigins []string `json:"allowed_origins"`
			}
			if json.Unmarshal(b, &parsed) == nil && len(st.AllowedOrigins) == 0 {
				st.AllowedOrigins = parsed.AllowedOrigins
			}
		}
	}
	return st
}

func (m *nativeHostManager) OpenExtensionFolder(ctx context.Context) (string, error) {
	dir, err := m.ExtractExtension()
	if err != nil {
		return "", err
	}
	if m.openFolderFn != nil {
		if err := m.openFolderFn(ctx, dir); err != nil {
			return dir, err
		}
	}
	return dir, nil
}

// ---- Native Messaging Stdio Host (--native-host) ---------------------------

func readNativeFrame(r io.Reader) ([]byte, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	n := binary.LittleEndian.Uint32(hdr[:])
	if n == 0 || n > 16<<20 {
		return nil, fmt.Errorf("invalid native messaging frame length %d", n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

func writeNativeFrame(w io.Writer, payload []byte) error {
	var hdr [4]byte
	binary.LittleEndian.PutUint32(hdr[:], uint32(len(payload)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}

// runNativeHostBridge runs when Chrome launches `mycode-browser-use --native-host`.
// It exposes a loopback-only HTTP bridge (/health, /command) that forwards commands to
// the connected Chrome extension over stdio Native Messaging frames.
func runNativeHostBridge(ctx context.Context, in io.Reader, out io.Writer, listenAddr string) error {
	if strings.TrimSpace(listenAddr) == "" {
		listenAddr = defaultBridgeAddr
	}
	var (
		writeMu sync.Mutex
		pendMu  sync.Mutex
		pending = map[int64]chan json.RawMessage{}
		nextID  atomic.Int64
	)

	sendToExt := func(action string, params map[string]any) (json.RawMessage, error) {
		id := nextID.Add(1)
		ch := make(chan json.RawMessage, 1)
		pendMu.Lock()
		pending[id] = ch
		pendMu.Unlock()
		defer func() {
			pendMu.Lock()
			delete(pending, id)
			pendMu.Unlock()
		}()

		msg, err := json.Marshal(map[string]any{
			"id":     id,
			"action": action,
			"params": params,
		})
		if err != nil {
			return nil, err
		}
		writeMu.Lock()
		werr := writeNativeFrame(out, msg)
		writeMu.Unlock()
		if werr != nil {
			return nil, werr
		}
		select {
		case raw := <-ch:
			return raw, nil
		case <-time.After(15 * time.Second):
			return nil, errors.New("chrome extension timed out")
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "host": nativeHostName})
	})
	mux.HandleFunc("/command", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Action string         `json:"action"`
			Params map[string]any `json:"params"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		raw, err := sendToExt(req.Action, req.Params)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		var env struct {
			OK     bool            `json:"ok"`
			Result json.RawMessage `json:"result"`
			Error  string          `json:"error"`
		}
		if err := json.Unmarshal(raw, &env); err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		if !env.OK {
			http.Error(w, env.Error, http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if len(env.Result) == 0 {
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		_, _ = w.Write(env.Result)
	})

	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return fmt.Errorf("listen bridge %s: %w", listenAddr, err)
	}
	httpSrv := &http.Server{Handler: mux}
	go func() { _ = httpSrv.Serve(ln) }()
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutCtx)
	}()

	for {
		frame, err := readNativeFrame(in)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		var env struct {
			ID int64 `json:"id"`
		}
		if json.Unmarshal(frame, &env) == nil && env.ID > 0 {
			pendMu.Lock()
			ch := pending[env.ID]
			pendMu.Unlock()
			if ch != nil {
				select {
				case ch <- frame:
				default:
				}
			}
		}
	}
}
