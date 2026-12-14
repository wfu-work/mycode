package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type failAfterWriter struct {
	limit int
	wrote int
	err   error
}

func (f *failAfterWriter) Write(p []byte) (int, error) {
	if f.wrote >= f.limit {
		return 0, f.err
	}
	rem := f.limit - f.wrote
	if len(p) <= rem {
		f.wrote += len(p)
		return len(p), nil
	}
	f.wrote += rem
	return rem, f.err
}

type signalOnFirstRead struct {
	r    io.Reader
	once sync.Once
	ch   chan struct{}
}

func (s *signalOnFirstRead) Read(p []byte) (int, error) {
	s.once.Do(func() { close(s.ch) })
	return s.r.Read(p)
}

func TestNativeFramingReadWriteEdgeCases(t *testing.T) {
	// Valid roundtrip (small and multi-KB payloads).
	for _, sz := range []int{2, 128, 8192} {
		payload := bytes.Repeat([]byte("x"), sz)
		var buf bytes.Buffer
		if err := writeNativeFrame(&buf, payload); err != nil {
			t.Fatalf("writeNativeFrame(len=%d): %v", sz, err)
		}
		got, err := readNativeFrame(&buf)
		if err != nil {
			t.Fatalf("readNativeFrame(len=%d): %v", sz, err)
		}
		if !bytes.Equal(got, payload) {
			t.Fatalf("roundtrip mismatch for len=%d", sz)
		}
	}

	// Zero-length frame rejected.
	var zeroHdr [4]byte
	if _, err := readNativeFrame(bytes.NewReader(zeroHdr[:])); err == nil || !strings.Contains(err.Error(), "invalid native messaging frame length 0") {
		t.Fatalf("expected zero-length rejection, got %v", err)
	}

	// Oversized frame (> 16 MiB) rejected without allocation.
	var bigHdr [4]byte
	binary.LittleEndian.PutUint32(bigHdr[:], (16<<20)+1)
	if _, err := readNativeFrame(bytes.NewReader(bigHdr[:])); err == nil || !strings.Contains(err.Error(), "invalid native messaging frame length") {
		t.Fatalf("expected oversized frame rejection, got %v", err)
	}

	// Empty reader -> io.EOF.
	if _, err := readNativeFrame(bytes.NewReader(nil)); !errors.Is(err, io.EOF) {
		t.Fatalf("expected io.EOF on empty reader, got %v", err)
	}

	// Truncated 4-byte header -> io.ErrUnexpectedEOF.
	if _, err := readNativeFrame(bytes.NewReader([]byte{0x05, 0x00})); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("expected io.ErrUnexpectedEOF on truncated header, got %v", err)
	}

	// Truncated payload -> io.ErrUnexpectedEOF.
	var trunc bytes.Buffer
	var h [4]byte
	binary.LittleEndian.PutUint32(h[:], 16)
	trunc.Write(h[:])
	trunc.WriteString("short")
	if _, err := readNativeFrame(&trunc); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("expected io.ErrUnexpectedEOF on truncated payload, got %v", err)
	}

	// writeNativeFrame header write error & payload write error.
	if err := writeNativeFrame(&failAfterWriter{limit: 0, err: errors.New("hdr fail")}, []byte("abc")); err == nil || !strings.Contains(err.Error(), "hdr fail") {
		t.Fatalf("expected header write failure, got %v", err)
	}
	if err := writeNativeFrame(&failAfterWriter{limit: 4, err: errors.New("body fail")}, []byte("abc")); err == nil || !strings.Contains(err.Error(), "body fail") {
		t.Fatalf("expected body write failure, got %v", err)
	}
}

func TestFormatChromeOriginAndManagerPaths(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{"ABCDEF1234", "chrome-extension://abcdef1234/"},
		{"chrome-extension://abcdef1234", "chrome-extension://abcdef1234/"},
		{"chrome-extension://abcdef1234/", "chrome-extension://abcdef1234/"},
	}
	for _, tc := range cases {
		if got := formatChromeOrigin(tc.in); got != tc.want {
			t.Fatalf("formatChromeOrigin(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// homeDirFn error propagation across path helpers and Status.
	errMgr := &nativeHostManager{
		homeDirFn: func() (string, error) { return "", errors.New("no home") },
		exePathFn: func() (string, error) { return "/bin/app", nil },
		goos:      "darwin",
	}
	if _, err := errMgr.extensionDir(); err == nil {
		t.Fatal("expected extensionDir error")
	}
	if _, err := errMgr.launcherScriptPath(); err == nil {
		t.Fatal("expected launcherScriptPath error")
	}
	if _, err := errMgr.chromiumManifestDirs(); err == nil {
		t.Fatal("expected chromiumManifestDirs error")
	}
	if _, err := errMgr.ExtractExtension(); err == nil {
		t.Fatal("expected ExtractExtension error")
	}
	if _, err := errMgr.Install(nil, ""); err == nil {
		t.Fatal("expected Install error on homeDir failure")
	}
	if _, err := errMgr.OpenExtensionFolder(context.Background()); err == nil {
		t.Fatal("expected OpenExtensionFolder error on homeDir failure")
	}
	if st := errMgr.Status(); st.Registered || st.ExtensionReady || st.HostName != nativeHostName {
		t.Fatalf("unexpected error Status: %+v", st)
	}

	// OS-specific path helpers: darwin, linux, windows (with and without APPDATA).
	home := t.TempDir()

	macMgr := &nativeHostManager{homeDirFn: func() (string, error) { return home, nil }, goos: "darwin"}
	if d, err := macMgr.extensionDir(); err != nil || !strings.HasSuffix(d, filepath.Join("Library", "Application Support", "MyCode", "browser-extension")) {
		t.Fatalf("unexpected darwin extensionDir: %q (%v)", d, err)
	}
	if l, err := macMgr.launcherScriptPath(); err != nil || !strings.HasSuffix(l, "mycode-browser-host") {
		t.Fatalf("unexpected darwin launcher: %q (%v)", l, err)
	}
	if dirs, err := macMgr.chromiumManifestDirs(); err != nil || len(dirs) != 5 {
		t.Fatalf("expected 5 darwin manifest dirs, got %d (%v)", len(dirs), err)
	}

	linuxMgr := &nativeHostManager{homeDirFn: func() (string, error) { return home, nil }, goos: "linux"}
	if d, err := linuxMgr.extensionDir(); err != nil || !strings.HasSuffix(d, filepath.Join(".local", "share", "mycode", "browser-extension")) {
		t.Fatalf("unexpected linux extensionDir: %q (%v)", d, err)
	}
	if dirs, err := linuxMgr.chromiumManifestDirs(); err != nil || len(dirs) != 4 {
		t.Fatalf("expected 4 linux manifest dirs, got %d (%v)", len(dirs), err)
	}

	winMgr := &nativeHostManager{homeDirFn: func() (string, error) { return home, nil }, goos: "windows"}
	customAppData := t.TempDir()
	t.Setenv("APPDATA", customAppData)
	if d, err := winMgr.extensionDir(); err != nil || d != filepath.Join(customAppData, "MyCode", "browser-extension") {
		t.Fatalf("unexpected windows APPDATA extensionDir: %q (%v)", d, err)
	}
	t.Setenv("APPDATA", "")
	if d, err := winMgr.extensionDir(); err != nil || d != filepath.Join(home, "AppData", "Roaming", "MyCode", "browser-extension") {
		t.Fatalf("unexpected windows fallback extensionDir: %q (%v)", d, err)
	}
	if l, err := winMgr.launcherScriptPath(); err != nil || !strings.HasSuffix(l, "mycode-browser-host.cmd") {
		t.Fatalf("unexpected windows launcher: %q (%v)", l, err)
	}
	if dirs, err := winMgr.chromiumManifestDirs(); err != nil || len(dirs) != 1 || dirs[0].Browser != "MyCode" {
		t.Fatalf("unexpected windows manifest dirs: %+v (%v)", dirs, err)
	}

	// Constructor smoke check.
	if m := newNativeHostManager(); m.homeDirFn == nil || m.exePathFn == nil || m.openFolderFn == nil {
		t.Fatal("newNativeHostManager returned uninitialized callbacks")
	}
}

func TestNativeHostInstallPreserveOriginsPermissionsAndOSVariants(t *testing.T) {
	// 1. Darwin install with existing manifest preserving prior chrome-extension:// origins,
	//    escaping single quotes in exe path, and validating launcher permissions + JSON schema.
	home := t.TempDir()
	chromeHostsDir := filepath.Join(home, "Library", "Application Support", "Google", "Chrome", "NativeMessagingHosts")
	if err := os.MkdirAll(chromeHostsDir, 0o755); err != nil {
		t.Fatalf("mkdir chrome hosts: %v", err)
	}
	priorManifest := `{"allowed_origins":["chrome-extension://bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb/","https://ignored.example.com/"]}`
	if err := os.WriteFile(filepath.Join(chromeHostsDir, nativeHostName+".json"), []byte(priorManifest), 0o644); err != nil {
		t.Fatalf("write prior manifest: %v", err)
	}

	mgr := &nativeHostManager{
		homeDirFn:    func() (string, error) { return home, nil },
		exePathFn:    func() (string, error) { return "/Users/o'reilly/mycode-browser-use", nil },
		goos:         "darwin",
		openFolderFn: func(_ context.Context, _ string) error { return nil },
	}

	// Status before Install sees Chrome detected and existing manifest.
	preSt := mgr.Status()
	if !preSt.Registered || preSt.ExtensionReady || len(preSt.DetectedBrowsers) == 0 {
		t.Fatalf("unexpected pre-install status: %+v", preSt)
	}

	st, err := mgr.Install([]string{"cccccccccccccccccccccccccccccccc,chrome-extension://dddddddddddddddddddddddddddddddd"}, "http://127.0.0.1:9444/")
	if err != nil {
		t.Fatalf("darwin Install: %v", err)
	}
	if !st.Registered || !st.ExtensionReady || len(st.ManifestPaths) != 1 {
		t.Fatalf("unexpected darwin Install status: %+v", st)
	}

	// Verify launcher script permissions & content.
	info, err := os.Stat(st.LauncherPath)
	if err != nil {
		t.Fatalf("stat launcher: %v", err)
	}
	if info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("expected executable launcher permissions, got %v", info.Mode().Perm())
	}
	launcherBytes, err := os.ReadFile(st.LauncherPath)
	if err != nil {
		t.Fatalf("read launcher: %v", err)
	}
	launcherText := string(launcherBytes)
	if !strings.Contains(launcherText, "export MYCODE_BROWSER_BRIDGE_ADDR='127.0.0.1:9444'") || !strings.Contains(launcherText, `/Users/o'\''reilly/mycode-browser-use`) {
		t.Fatalf("unexpected launcher script:\n%s", launcherText)
	}

	// Verify manifest JSON structure and preserved + extra + builtin origins (and non-extension origin filtered out).
	rawManifest, err := os.ReadFile(st.ManifestPaths[0])
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	var doc struct {
		Name           string   `json:"name"`
		Path           string   `json:"path"`
		Type           string   `json:"type"`
		AllowedOrigins []string `json:"allowed_origins"`
	}
	if err := json.Unmarshal(rawManifest, &doc); err != nil {
		t.Fatalf("parse manifest JSON: %v", err)
	}
	if doc.Name != nativeHostName || doc.Type != "stdio" || doc.Path != st.LauncherPath {
		t.Fatalf("unexpected manifest fields: %+v", doc)
	}
	joinedOrigins := strings.Join(doc.AllowedOrigins, ",")
	for _, want := range []string{builtinExtensionID, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "cccccccccccccccccccccccccccccccc", "dddddddddddddddddddddddddddddddd"} {
		if !strings.Contains(joinedOrigins, "chrome-extension://"+want+"/") {
			t.Fatalf("expected origin %s in %v", want, doc.AllowedOrigins)
		}
	}
	if strings.Contains(joinedOrigins, "ignored.example.com") {
		t.Fatalf("non-extension origin should not be preserved: %v", doc.AllowedOrigins)
	}

	// Status after Install reports both ExtensionReady and Registered.
	postSt := mgr.Status()
	if !postSt.ExtensionReady || !postSt.Registered || len(postSt.AllowedOrigins) != 4 {
		t.Fatalf("unexpected post-install status: %+v", postSt)
	}

	// 2. Windows install generates .cmd launcher with defaultBridgeAddr when bridgeAddr is empty.
	winHome := t.TempDir()
	t.Setenv("APPDATA", "")
	winMgr := &nativeHostManager{
		homeDirFn: func() (string, error) { return winHome, nil },
		exePathFn: func() (string, error) { return `C:\MyCode\mycode-browser-use.exe`, nil },
		goos:      "windows",
	}
	winSt, err := winMgr.Install(nil, "")
	if err != nil {
		t.Fatalf("windows Install: %v", err)
	}
	cmdBytes, err := os.ReadFile(winSt.LauncherPath)
	if err != nil {
		t.Fatalf("read windows launcher: %v", err)
	}
	if !strings.Contains(string(cmdBytes), "@echo off") || !strings.Contains(string(cmdBytes), "MYCODE_BROWSER_BRIDGE_ADDR="+defaultBridgeAddr) {
		t.Fatalf("unexpected windows launcher:\n%s", string(cmdBytes))
	}

	// 3. Linux install writes Chrome + Chromium when Chromium dir exists.
	linHome := t.TempDir()
	_ = os.MkdirAll(filepath.Join(linHome, ".config", "chromium"), 0o755)
	linMgr := &nativeHostManager{
		homeDirFn: func() (string, error) { return linHome, nil },
		exePathFn: func() (string, error) { return "/usr/bin/mycode-browser-use", nil },
		goos:      "linux",
	}
	linSt, err := linMgr.Install(nil, "https://127.0.0.1:9555")
	if err != nil || len(linSt.Browsers) != 2 {
		t.Fatalf("expected Linux Chrome+Chromium install, got %+v (%v)", linSt, err)
	}

	// 4. Error paths: exePathFn failure and blocked extensionDir path.
	badExeMgr := &nativeHostManager{
		homeDirFn: func() (string, error) { return t.TempDir(), nil },
		exePathFn: func() (string, error) { return "", errors.New("exe fail") },
		goos:      "linux",
	}
	if _, err := badExeMgr.Install(nil, ""); err == nil || !strings.Contains(err.Error(), "resolve executable path") {
		t.Fatalf("expected exePathFn error, got %v", err)
	}

	blockedHome := t.TempDir()
	// Place a regular file where `.local` directory needs to be created.
	if err := os.WriteFile(filepath.Join(blockedHome, ".local"), []byte("blocker"), 0o644); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	blockedMgr := &nativeHostManager{
		homeDirFn: func() (string, error) { return blockedHome, nil },
		exePathFn: func() (string, error) { return "/bin/app", nil },
		goos:      "linux",
	}
	if _, err := blockedMgr.ExtractExtension(); err == nil {
		t.Fatal("expected ExtractExtension failure when parent path is a regular file")
	}

	// OpenExtensionFolder success & callback error.
	var openedDir string
	okOpenMgr := &nativeHostManager{
		homeDirFn:    func() (string, error) { return t.TempDir(), nil },
		goos:         "darwin",
		openFolderFn: func(_ context.Context, dir string) error { openedDir = dir; return nil },
	}
	dir, err := okOpenMgr.OpenExtensionFolder(context.Background())
	if err != nil || openedDir != dir {
		t.Fatalf("OpenExtensionFolder mismatch: dir=%q opened=%q err=%v", dir, openedDir, err)
	}
	okOpenMgr.openFolderFn = func(_ context.Context, _ string) error { return errors.New("open failed") }
	if _, err := okOpenMgr.OpenExtensionFolder(context.Background()); err == nil || !strings.Contains(err.Error(), "open failed") {
		t.Fatalf("expected openFolderFn error, got %v", err)
	}
}

func TestRunNativeHostBridgeProtocolConcurrencyAndErrors(t *testing.T) {
	// 1. Invalid listen address fails immediately.
	if err := runNativeHostBridge(context.Background(), bytes.NewReader(nil), io.Discard, "127.0.0.1:99999"); err == nil || !strings.Contains(err.Error(), "listen bridge") {
		t.Fatalf("expected listen error, got %v", err)
	}

	// 2. Full bridge test covering /health, method validation, bad JSON, empty result,
	//    extension error, malformed response envelope, unsolicited frames, and concurrent multiplexing.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("alloc free port: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	extToHostR, extToHostW := io.Pipe()
	hostToExtR, hostToExtW := io.Pipe()
	readyCh := make(chan struct{})
	sigIn := &signalOnFirstRead{r: extToHostR, ch: readyCh}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	bridgeDone := make(chan error, 1)
	go func() {
		bridgeDone <- runNativeHostBridge(ctx, sigIn, hostToExtW, addr)
	}()

	// Mock Chrome extension reading native frames and replying according to action.
	var extWriteMu sync.Mutex
	sendFrame := func(b []byte) {
		extWriteMu.Lock()
		defer extWriteMu.Unlock()
		_ = writeNativeFrame(extToHostW, b)
	}
	extDone := make(chan struct{})
	go func() {
		defer close(extDone)
		// Send an unsolicited frame and a corrupt JSON frame first — bridge must ignore both.
		sendFrame([]byte(`{"id":99999,"ok":true}`))
		sendFrame([]byte(`not-valid-json`))
		for {
			frame, rerr := readNativeFrame(hostToExtR)
			if rerr != nil {
				return
			}
			var req struct {
				ID     int64          `json:"id"`
				Action string         `json:"action"`
				Params map[string]any `json:"params"`
			}
			_ = json.Unmarshal(frame, &req)
			switch req.Action {
			case "empty_result":
				reply, _ := json.Marshal(map[string]any{"id": req.ID, "ok": true})
				sendFrame(reply)
			case "ext_error":
				reply, _ := json.Marshal(map[string]any{"id": req.ID, "ok": false, "error": "tab was closed"})
				sendFrame(reply)
			case "bad_envelope":
				// Valid id so bridge routes it, invalid ok type so envelope unmarshal fails -> 502.
				sendFrame([]byte(fmt.Sprintf(`{"id":%d,"ok":"not-a-bool"}`, req.ID)))
			case "echo":
				reply, _ := json.Marshal(map[string]any{"id": req.ID, "ok": true, "result": map[string]any{"seq": req.Params["seq"]}})
				sendFrame(reply)
			}
		}
	}()

	// Wait deterministically until net.Listen succeeded and bridge entered readNativeFrame.
	<-readyCh

	hc := &http.Client{Timeout: 3 * time.Second}

	// GET /health
	resp, err := hc.Get("http://" + addr + "/health")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /health failed: resp=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	// GET /command -> 405
	resp, err = hc.Get("http://" + addr + "/command")
	if err != nil || resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for GET /command, got %v (%v)", resp, err)
	}
	_ = resp.Body.Close()

	// POST /command corrupt JSON -> 400
	resp, err = hc.Post("http://"+addr+"/command", "application/json", strings.NewReader("{bad"))
	if err != nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for corrupt JSON, got %v (%v)", resp, err)
	}
	_ = resp.Body.Close()

	// POST /command empty result -> 200 {"ok":true}
	resp, err = hc.Post("http://"+addr+"/command", "application/json", strings.NewReader(`{"action":"empty_result"}`))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("empty_result failed: %v (%v)", resp, err)
	}
	b, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(b) != `{"ok":true}` {
		t.Fatalf("expected {\"ok\":true}, got %s", string(b))
	}

	// POST /command extension error -> 502 with error text
	resp, err = hc.Post("http://"+addr+"/command", "application/json", strings.NewReader(`{"action":"ext_error"}`))
	if err != nil || resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 for ext_error, got %v (%v)", resp, err)
	}
	b, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if !strings.Contains(string(b), "tab was closed") {
		t.Fatalf("expected 'tab was closed' in 502 body, got %q", string(b))
	}

	// POST /command malformed envelope -> 502
	resp, err = hc.Post("http://"+addr+"/command", "application/json", strings.NewReader(`{"action":"bad_envelope"}`))
	if err != nil || resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 for bad_envelope, got %v (%v)", resp, err)
	}
	_ = resp.Body.Close()

	// Concurrent /command roundtrips verify request/response ID multiplexing.
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(seq int) {
			defer wg.Done()
			reqBody := fmt.Sprintf(`{"action":"echo","params":{"seq":%d}}`, seq)
			r, err := hc.Post("http://"+addr+"/command", "application/json", strings.NewReader(reqBody))
			if err != nil {
				errs <- err
				return
			}
			defer r.Body.Close()
			if r.StatusCode != http.StatusOK {
				errs <- fmt.Errorf("seq %d HTTP %d", seq, r.StatusCode)
				return
			}
			var out map[string]any
			if err := json.NewDecoder(r.Body).Decode(&out); err != nil {
				errs <- err
				return
			}
			if int(out["seq"].(float64)) != seq {
				errs <- fmt.Errorf("seq mismatch: want %d got %v", seq, out["seq"])
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent /command failed: %v", err)
	}

	// Clean EOF shutdown returns nil.
	_ = extToHostW.Close()
	_ = hostToExtW.Close()
	cancel()
	if err := <-bridgeDone; err != nil {
		t.Fatalf("expected nil on clean EOF shutdown, got %v", err)
	}
	<-extDone
}

func TestRunNativeHostBridgeFramingErrorAndContextCancel(t *testing.T) {
	// 1. Oversized frame from extension causes runNativeHostBridge to return framing error.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("alloc port: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	var badFrame [4]byte
	binary.LittleEndian.PutUint32(badFrame[:], (16<<20)+1)
	if err := runNativeHostBridge(context.Background(), bytes.NewReader(badFrame[:]), io.Discard, addr); err == nil || !strings.Contains(err.Error(), "invalid native messaging frame length") {
		t.Fatalf("expected oversized frame error from bridge, got %v", err)
	}

	// 2. Context cancel while awaiting extension reply returns 502; write error also returns 502.
	ln2, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("alloc port 2: %v", err)
	}
	addr2 := ln2.Addr().String()
	_ = ln2.Close()

	extToHostR, extToHostW := io.Pipe()
	hostToExtR, hostToExtW := io.Pipe()
	readyCh := make(chan struct{})
	sigIn := &signalOnFirstRead{r: extToHostR, ch: readyCh}

	ctx, cancel := context.WithCancel(context.Background())
	bridgeDone := make(chan error, 1)
	go func() {
		bridgeDone <- runNativeHostBridge(ctx, sigIn, hostToExtW, addr2)
	}()

	// Reader drains the outgoing frame and immediately cancels ctx without replying.
	go func() {
		_, _ = readNativeFrame(hostToExtR)
		cancel()
	}()

	<-readyCh
	hc := &http.Client{Timeout: 3 * time.Second}
	resp, err := hc.Post("http://"+addr2+"/command", "application/json", strings.NewReader(`{"action":"slow"}`))
	if err != nil || resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 on cancelled context, got %v (%v)", resp, err)
	}
	_ = resp.Body.Close()

	// Closing hostToExtR triggers write error inside sendToExt -> 502.
	_ = hostToExtR.Close()
	resp, err = hc.Post("http://"+addr2+"/command", "application/json", strings.NewReader(`{"action":"write_err"}`))
	if err != nil || resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 on write pipe error, got %v (%v)", resp, err)
	}
	_ = resp.Body.Close()

	_ = extToHostW.Close()
	_ = hostToExtW.Close()
	if err := <-bridgeDone; err != nil {
		t.Fatalf("expected clean exit after EOF, got %v", err)
	}
}
