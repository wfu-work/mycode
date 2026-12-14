package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// BrowserBinaryInfo describes a detected local Chromium-family executable.
type BrowserBinaryInfo struct {
	Found bool   `json:"found"`
	Name  string `json:"name,omitempty"`
	Path  string `json:"path,omitempty"`
}

// detectLocalChromium locates an installed Chromium-family browser on the host.
func detectLocalChromium(goos string) BrowserBinaryInfo {
	type candidate struct {
		name string
		path string
	}
	var candidates []candidate
	if envBin := strings.TrimSpace(os.Getenv("MYCODE_CHROMIUM_PATH")); envBin != "" {
		candidates = append(candidates, candidate{"Chromium", envBin})
	}
	switch goos {
	case "darwin":
		home, _ := os.UserHomeDir()
		candidates = append(candidates,
			candidate{"Chrome", "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"},
			candidate{"Chromium", "/Applications/Chromium.app/Contents/MacOS/Chromium"},
			candidate{"Edge", "/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge"},
			candidate{"Brave", "/Applications/Brave Browser.app/Contents/MacOS/Brave Browser"},
			candidate{"Arc", "/Applications/Arc.app/Contents/MacOS/Arc"},
		)
		if home != "" {
			candidates = append(candidates,
				candidate{"Chrome", filepath.Join(home, "Applications/Google Chrome.app/Contents/MacOS/Google Chrome")},
				candidate{"Chromium", filepath.Join(home, "Applications/Chromium.app/Contents/MacOS/Chromium")},
			)
		}
	case "windows":
		pf := os.Getenv("PROGRAMFILES")
		pf86 := os.Getenv("PROGRAMFILES(X86)")
		local := os.Getenv("LOCALAPPDATA")
		for _, base := range []string{pf, pf86, local} {
			if base == "" {
				continue
			}
			candidates = append(candidates,
				candidate{"Chrome", filepath.Join(base, `Google\Chrome\Application\chrome.exe`)},
				candidate{"Edge", filepath.Join(base, `Microsoft\Edge\Application\msedge.exe`)},
				candidate{"Brave", filepath.Join(base, `BraveSoftware\Brave-Browser\Application\brave.exe`)},
			)
		}
	default:
		for _, bin := range []candidate{
			{"Chrome", "google-chrome"},
			{"Chrome", "google-chrome-stable"},
			{"Chromium", "chromium"},
			{"Chromium", "chromium-browser"},
			{"Brave", "brave-browser"},
			{"Edge", "microsoft-edge"},
		} {
			if resolved, err := exec.LookPath(bin.path); err == nil {
				return BrowserBinaryInfo{Found: true, Name: bin.name, Path: resolved}
			}
		}
	}
	for _, c := range candidates {
		if st, err := os.Stat(c.path); err == nil && !st.IsDir() {
			return BrowserBinaryInfo{Found: true, Name: c.name, Path: c.path}
		}
	}
	return BrowserBinaryInfo{}
}

// managedHeadless owns an optional isolated headless Chromium process started on demand.
type managedHeadless struct {
	mu         sync.Mutex
	detectFn   func() BrowserBinaryInfo
	cmd        *exec.Cmd
	profileDir string
	endpoint   string
	running    bool
}

func newManagedHeadless() *managedHeadless {
	return &managedHeadless{
		detectFn: func() BrowserBinaryInfo { return detectLocalChromium(runtime.GOOS) },
	}
}

func (m *managedHeadless) Detect() BrowserBinaryInfo {
	if m.detectFn != nil {
		return m.detectFn()
	}
	return BrowserBinaryInfo{}
}

func (m *managedHeadless) RunningEndpoint() (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running && m.endpoint != "" {
		return m.endpoint, true
	}
	return "", false
}

func probeCDPEndpoint(ctx context.Context, client *http.Client, baseURL string) bool {
	if strings.TrimSpace(baseURL) == "" {
		return false
	}
	base := strings.TrimRight(baseURL, "/")
	for _, path := range []string{"/json/version", "/json/list"} {
		pctx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
		req, err := http.NewRequestWithContext(pctx, http.MethodGet, base+path, nil)
		if err != nil {
			cancel()
			continue
		}
		resp, err := client.Do(req)
		if err != nil {
			cancel()
			continue
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 2048))
		_ = resp.Body.Close()
		cancel()
		if resp.StatusCode == http.StatusOK {
			return true
		}
	}
	return false
}

// Start launches an isolated loopback-only headless Chromium process on an ephemeral port.
func (m *managedHeadless) Start(ctx context.Context, client *http.Client) (string, error) {
	m.mu.Lock()
	if m.running && m.endpoint != "" && probeCDPEndpoint(ctx, client, m.endpoint) {
		ep := m.endpoint
		m.mu.Unlock()
		return ep, nil
	}
	m.mu.Unlock()

	bin := m.Detect()
	if !bin.Found {
		return "", errors.New("no local Chrome/Chromium/Edge/Brave installation detected")
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", fmt.Errorf("allocate free CDP port: %w", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	profDir, err := os.MkdirTemp("", "mycode-headless-chrome-*")
	if err != nil {
		return "", fmt.Errorf("create headless profile dir: %w", err)
	}

	cmd := exec.Command(bin.Path,
		"--headless=new",
		"--disable-gpu",
		"--no-first-run",
		"--no-default-browser-check",
		fmt.Sprintf("--remote-debugging-port=%d", port),
		"--remote-debugging-address=127.0.0.1",
		"--user-data-dir="+profDir,
		"about:blank",
	)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		_ = os.RemoveAll(profDir)
		return "", fmt.Errorf("launch headless %s: %w", bin.Name, err)
	}

	ep := fmt.Sprintf("http://127.0.0.1:%d", port)
	m.mu.Lock()
	m.cmd = cmd
	m.profileDir = profDir
	m.endpoint = ep
	m.running = true
	m.mu.Unlock()

	go func(c *exec.Cmd, dir string) {
		_ = c.Wait()
		m.mu.Lock()
		if m.cmd == c {
			m.running = false
			m.cmd = nil
			m.endpoint = ""
			m.profileDir = ""
		}
		m.mu.Unlock()
		_ = os.RemoveAll(dir)
	}(cmd, profDir)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if probeCDPEndpoint(ctx, client, ep) {
			return ep, nil
		}
		select {
		case <-ctx.Done():
			m.Stop()
			return "", ctx.Err()
		case <-time.After(120 * time.Millisecond):
		}
	}
	m.Stop()
	return "", fmt.Errorf("headless %s did not expose CDP on %s within 5s", bin.Name, ep)
}

func (m *managedHeadless) Stop() {
	m.mu.Lock()
	cmd := m.cmd
	dir := m.profileDir
	m.cmd = nil
	m.profileDir = ""
	m.endpoint = ""
	m.running = false
	m.mu.Unlock()

	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	if dir != "" {
		_ = os.RemoveAll(dir)
	}
}
