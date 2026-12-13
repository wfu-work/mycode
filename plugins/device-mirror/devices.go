package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/png"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	platformAndroid = "android"
	platformIOS     = "ios"

	stateRunning      = "running"
	stateStopped      = "stopped"
	stateOffline      = "offline"
	stateUnauthorized = "unauthorized"

	maxStoppedIOSSims = 10
)

// Device represents one local Android device/emulator/AVD or iOS Simulator.
type Device struct {
	ID       string
	Name     string
	Platform string // "android" | "ios"
	Kind     string // "device" | "emulator" | "avd" | "simulator"
	Runtime  string
	State    string // "running" | "stopped" | "offline" | "unauthorized"
	AVDName  string
	ScreenW  int
	ScreenH  int
}

// deviceRunner abstracts OS CLI calls so unit tests can mock adb/emulator/simctl deterministically.
type deviceRunner interface {
	Discover(ctx context.Context) ([]Device, error)
	CapturePNG(ctx context.Context, dev Device) ([]byte, int, int, error)
	PhysicalSize(ctx context.Context, dev Device) (int, int, error)
	AndroidTap(ctx context.Context, serial string, x, y int) error
	AndroidSwipe(ctx context.Context, serial string, x1, y1, x2, y2, durationMs int) error
	AndroidKeyEvent(ctx context.Context, serial string, keycode int) error
	AndroidInputText(ctx context.Context, serial, text string) error
	BootDevice(ctx context.Context, dev Device) error
	ShutdownIOS(ctx context.Context, udid string) error
	OpenSimulatorApp(ctx context.Context) error
	OpenIOSURL(ctx context.Context, udid, rawURL string) error
}

type execDeviceRunner struct {
	mu           sync.Mutex
	sizeCache    map[string][2]int
	devDirCached string
	devDirProbed bool
}

func newExecDeviceRunner() *execDeviceRunner {
	return &execDeviceRunner{
		sizeCache: make(map[string][2]int),
	}
}

func firstExecutable(candidates ...string) string {
	for _, c := range candidates {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

func androidSDKRoots() []string {
	var roots []string
	seen := map[string]bool{}
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		clean := filepath.Clean(p)
		if !seen[clean] {
			seen[clean] = true
			roots = append(roots, clean)
		}
	}
	add(os.Getenv("ANDROID_HOME"))
	add(os.Getenv("ANDROID_SDK_ROOT"))
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		add(filepath.Join(home, "Library", "Android", "sdk"))
		add(filepath.Join(home, "Android", "Sdk"))
		add(filepath.Join(home, "AppData", "Local", "Android", "Sdk"))
	}
	return roots
}

func findADBPath() string {
	exe := "adb"
	if runtime.GOOS == "windows" {
		exe = "adb.exe"
	}
	if p, err := exec.LookPath(exe); err == nil && p != "" {
		return p
	}
	var cands []string
	for _, root := range androidSDKRoots() {
		cands = append(cands, filepath.Join(root, "platform-tools", exe))
	}
	cands = append(cands, "/opt/homebrew/bin/adb", "/usr/local/bin/adb")
	return firstExecutable(cands...)
}

func findEmulatorPath() string {
	exe := "emulator"
	if runtime.GOOS == "windows" {
		exe = "emulator.exe"
	}
	for _, root := range androidSDKRoots() {
		if p := firstExecutable(filepath.Join(root, "emulator", exe)); p != "" {
			return p
		}
	}
	if p, err := exec.LookPath(exe); err == nil && p != "" {
		return p
	}
	return ""
}

func (r *execDeviceRunner) findDeveloperDir(ctx context.Context) string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	r.mu.Lock()
	if r.devDirProbed {
		dir := r.devDirCached
		r.mu.Unlock()
		return dir
	}
	r.mu.Unlock()

	var found string
	candidates := []string{
		os.Getenv("DEVELOPER_DIR"),
		"/Applications/Xcode.app/Contents/Developer",
		"/Applications/Xcode-beta.app/Contents/Developer",
	}
	if out, err := exec.CommandContext(ctx, "xcode-select", "-p").Output(); err == nil {
		candidates = append(candidates, strings.TrimSpace(string(out)))
	}
	for _, dir := range candidates {
		dir = strings.TrimSpace(dir)
		if dir == "" || strings.Contains(dir, "CommandLineTools") {
			continue
		}
		if st, err := os.Stat(filepath.Join(dir, "usr", "bin", "simctl")); err == nil && !st.IsDir() {
			found = dir
			break
		}
		if st, err := os.Stat(dir); err == nil && st.IsDir() && strings.Contains(dir, "Xcode") {
			found = dir
			break
		}
	}

	r.mu.Lock()
	r.devDirCached = found
	r.devDirProbed = true
	r.mu.Unlock()
	return found
}

func (r *execDeviceRunner) simctlCmd(ctx context.Context, args ...string) *exec.Cmd {
	full := append([]string{"simctl"}, args...)
	cmd := exec.CommandContext(ctx, "xcrun", full...)
	if devDir := r.findDeveloperDir(ctx); devDir != "" {
		cmd.Env = append(os.Environ(), "DEVELOPER_DIR="+devDir)
	}
	return cmd
}

func (r *execDeviceRunner) Discover(ctx context.Context) ([]Device, error) {
	var out []Device
	out = append(out, r.discoverAndroid(ctx)...)
	if runtime.GOOS == "darwin" {
		out = append(out, r.discoverIOS(ctx)...)
	}
	return out, nil
}

func (r *execDeviceRunner) discoverAndroid(ctx context.Context) []Device {
	var devices []Device
	runningAVDs := map[string]bool{}

	if adb := findADBPath(); adb != "" {
		cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		raw, err := exec.CommandContext(cctx, adb, "devices", "-l").Output()
		cancel()
		if err == nil {
			parsed := parseADBDevices(string(raw))
			for i := range parsed {
				if parsed[i].Kind == "emulator" && parsed[i].State == stateRunning {
					avd := queryRunningAVDName(ctx, adb, parsed[i].ID)
					if avd != "" {
						parsed[i].AVDName = avd
						parsed[i].Name = strings.ReplaceAll(avd, "_", " ")
						runningAVDs[avd] = true
					}
				}
			}
			devices = append(devices, parsed...)
		}
	}

	if emu := findEmulatorPath(); emu != "" {
		cctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
		raw, err := exec.CommandContext(cctx, emu, "-list-avds").Output()
		cancel()
		if err == nil {
			for _, line := range strings.Split(string(raw), "\n") {
				avd := strings.TrimSpace(line)
				if avd == "" || strings.HasPrefix(avd, "INFO") || strings.HasPrefix(avd, "WARNING") {
					continue
				}
				if runningAVDs[avd] {
					continue
				}
				devices = append(devices, Device{
					ID:       "avd:" + avd,
					Name:     strings.ReplaceAll(avd, "_", " "),
					Platform: platformAndroid,
					Kind:     "avd",
					Runtime:  "Android AVD",
					State:    stateStopped,
					AVDName:  avd,
				})
			}
		}
	}

	return devices
}

func queryRunningAVDName(ctx context.Context, adb, serial string) string {
	cctx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(cctx, adb, "-s", serial, "emu", "avd", "name").Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" && trimmed != "OK" {
			return trimmed
		}
	}
	return ""
}

func parseADBDevices(raw string) []Device {
	var out []Device
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "List of devices") || strings.HasPrefix(line, "*") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		serial, rawState := fields[0], fields[1]
		name := serial
		for _, f := range fields[2:] {
			if strings.HasPrefix(f, "model:") {
				name = strings.ReplaceAll(strings.TrimPrefix(f, "model:"), "_", " ")
				break
			}
		}
		kind := "device"
		if strings.HasPrefix(serial, "emulator-") {
			kind = "emulator"
		}
		st := stateOffline
		switch rawState {
		case "device":
			st = stateRunning
		case "unauthorized":
			st = stateUnauthorized
		case "offline":
			st = stateOffline
		}
		out = append(out, Device{
			ID:       serial,
			Name:     name,
			Platform: platformAndroid,
			Kind:     kind,
			Runtime:  "Android",
			State:    st,
		})
	}
	return out
}

func (r *execDeviceRunner) discoverIOS(ctx context.Context) []Device {
	if _, err := exec.LookPath("xcrun"); err != nil {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, 3500*time.Millisecond)
	defer cancel()
	raw, err := r.simctlCmd(cctx, "list", "devices", "available", "-j").Output()
	if err != nil {
		return nil
	}
	return parseSimctlDevices(raw)
}

func parseSimctlDevices(raw []byte) []Device {
	var parsed struct {
		Devices map[string][]struct {
			UDID        string `json:"udid"`
			Name        string `json:"name"`
			State       string `json:"state"`
			IsAvailable bool   `json:"isAvailable"`
		} `json:"devices"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil
	}
	var booted, stopped []Device
	for runtimeKey, list := range parsed.Devices {
		rtName := formatIOSRuntime(runtimeKey)
		if !strings.HasPrefix(rtName, "iOS") {
			continue
		}
		for _, d := range list {
			if !d.IsAvailable || strings.TrimSpace(d.UDID) == "" {
				continue
			}
			dev := Device{
				ID:       d.UDID,
				Name:     d.Name,
				Platform: platformIOS,
				Kind:     "simulator",
				Runtime:  rtName,
				State:    stateStopped,
			}
			if strings.EqualFold(d.State, "Booted") {
				dev.State = stateRunning
				booted = append(booted, dev)
			} else {
				stopped = append(stopped, dev)
			}
		}
	}
	sort.Slice(booted, func(i, j int) bool {
		if booted[i].Runtime != booted[j].Runtime {
			return booted[i].Runtime > booted[j].Runtime
		}
		return booted[i].Name < booted[j].Name
	})
	sort.Slice(stopped, func(i, j int) bool {
		if stopped[i].Runtime != stopped[j].Runtime {
			return stopped[i].Runtime > stopped[j].Runtime
		}
		// Prefer iPhones over iPads at top of the stopped list.
		iPhoneI := strings.HasPrefix(stopped[i].Name, "iPhone")
		iPhoneJ := strings.HasPrefix(stopped[j].Name, "iPhone")
		if iPhoneI != iPhoneJ {
			return iPhoneI
		}
		return stopped[i].Name > stopped[j].Name
	})
	if len(stopped) > maxStoppedIOSSims {
		stopped = stopped[:maxStoppedIOSSims]
	}
	return append(booted, stopped...)
}

func formatIOSRuntime(raw string) string {
	// e.g. "com.apple.CoreSimulator.SimRuntime.iOS-18-2" -> "iOS 18.2"
	idx := strings.LastIndex(raw, ".")
	tail := raw
	if idx >= 0 && idx+1 < len(raw) {
		tail = raw[idx+1:]
	}
	parts := strings.Split(tail, "-")
	if len(parts) < 2 {
		return tail
	}
	return parts[0] + " " + strings.Join(parts[1:], ".")
}

func (r *execDeviceRunner) CapturePNG(ctx context.Context, dev Device) ([]byte, int, int, error) {
	switch dev.Platform {
	case platformAndroid:
		adb := findADBPath()
		if adb == "" {
			return nil, 0, 0, errors.New("adb not found in PATH or ANDROID_HOME")
		}
		cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		data, err := exec.CommandContext(cctx, adb, "-s", dev.ID, "exec-out", "screencap", "-p").Output()
		if err != nil {
			return nil, 0, 0, fmt.Errorf("adb screencap failed: %w", err)
		}
		if len(data) < 24 || !bytes.HasPrefix(data, []byte{0x89, 'P', 'N', 'G'}) {
			return nil, 0, 0, errors.New("invalid PNG from adb screencap")
		}
		w, h := decodePNGDimensions(data)
		return data, w, h, nil

	case platformIOS:
		tmpFile, err := os.CreateTemp("", "mycode-ios-cap-*.png")
		if err != nil {
			return nil, 0, 0, err
		}
		tmpPath := tmpFile.Name()
		_ = tmpFile.Close()
		defer os.Remove(tmpPath)

		cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if out, err := r.simctlCmd(cctx, "io", dev.ID, "screenshot", "--type=png", tmpPath).CombinedOutput(); err != nil {
			return nil, 0, 0, fmt.Errorf("simctl screenshot failed: %s", strings.TrimSpace(string(out)))
		}
		data, err := os.ReadFile(tmpPath)
		if err != nil {
			return nil, 0, 0, err
		}
		w, h := decodePNGDimensions(data)
		return data, w, h, nil

	default:
		return nil, 0, 0, fmt.Errorf("unsupported platform %q", dev.Platform)
	}
}

func decodePNGDimensions(data []byte) (int, int) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}

var wmSizeRe = regexp.MustCompile(`(\d+)\s*x\s*(\d+)`)

func (r *execDeviceRunner) PhysicalSize(ctx context.Context, dev Device) (int, int, error) {
	if dev.Platform != platformAndroid {
		return 0, 0, nil
	}
	r.mu.Lock()
	if sz, ok := r.sizeCache[dev.ID]; ok && sz[0] > 0 && sz[1] > 0 {
		r.mu.Unlock()
		return sz[0], sz[1], nil
	}
	r.mu.Unlock()

	adb := findADBPath()
	if adb == "" {
		return 0, 0, errors.New("adb not found")
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, adb, "-s", dev.ID, "shell", "wm", "size").Output()
	if err != nil {
		return 0, 0, err
	}
	w, h := parseWMSize(string(out))
	if w > 0 && h > 0 {
		r.mu.Lock()
		r.sizeCache[dev.ID] = [2]int{w, h}
		r.mu.Unlock()
	}
	return w, h, nil
}

func parseWMSize(raw string) (int, int) {
	var physW, physH, overW, overH int
	for _, line := range strings.Split(raw, "\n") {
		m := wmSizeRe.FindStringSubmatch(line)
		if len(m) != 3 {
			continue
		}
		w, _ := strconv.Atoi(m[1])
		h, _ := strconv.Atoi(m[2])
		if strings.Contains(strings.ToLower(line), "override") {
			overW, overH = w, h
		} else {
			physW, physH = w, h
		}
	}
	if overW > 0 && overH > 0 {
		return overW, overH
	}
	return physW, physH
}

func (r *execDeviceRunner) AndroidTap(ctx context.Context, serial string, x, y int) error {
	adb := findADBPath()
	if adb == "" {
		return errors.New("adb not found")
	}
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return exec.CommandContext(cctx, adb, "-s", serial, "shell", "input", "tap", strconv.Itoa(x), strconv.Itoa(y)).Run()
}

func (r *execDeviceRunner) AndroidSwipe(ctx context.Context, serial string, x1, y1, x2, y2, durationMs int) error {
	adb := findADBPath()
	if adb == "" {
		return errors.New("adb not found")
	}
	if durationMs < 60 {
		durationMs = 60
	}
	if durationMs > 1500 {
		durationMs = 1500
	}
	cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	return exec.CommandContext(
		cctx, adb, "-s", serial, "shell", "input", "swipe",
		strconv.Itoa(x1), strconv.Itoa(y1),
		strconv.Itoa(x2), strconv.Itoa(y2),
		strconv.Itoa(durationMs),
	).Run()
}

func (r *execDeviceRunner) AndroidKeyEvent(ctx context.Context, serial string, keycode int) error {
	adb := findADBPath()
	if adb == "" {
		return errors.New("adb not found")
	}
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return exec.CommandContext(cctx, adb, "-s", serial, "shell", "input", "keyevent", strconv.Itoa(keycode)).Run()
}

func escapeADBInputText(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		switch r {
		case ' ':
			b.WriteString("%s")
		case '\\', '"', '\'', '&', ';', '|', '<', '>', '(', ')', '$', '`', '*', '?', '~', '[', ']', '#', '!':
			b.WriteByte('\\')
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func (r *execDeviceRunner) AndroidInputText(ctx context.Context, serial, text string) error {
	adb := findADBPath()
	if adb == "" {
		return errors.New("adb not found")
	}
	escaped := escapeADBInputText(text)
	if escaped == "" {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	return exec.CommandContext(cctx, adb, "-s", serial, "shell", "input", "text", escaped).Run()
}

func (r *execDeviceRunner) BootDevice(ctx context.Context, dev Device) error {
	switch dev.Platform {
	case platformAndroid:
		if dev.AVDName == "" {
			return errors.New("missing AVD name")
		}
		emu := findEmulatorPath()
		if emu == "" {
			return errors.New("Android emulator binary not found in ANDROID_HOME/emulator")
		}
		cmd := exec.Command(emu, "-avd", dev.AVDName)
		if err := cmd.Start(); err != nil {
			return err
		}
		go func() { _ = cmd.Wait() }()
		return nil

	case platformIOS:
		cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		if out, err := r.simctlCmd(cctx, "boot", dev.ID).CombinedOutput(); err != nil {
			msg := strings.TrimSpace(string(out))
			if !strings.Contains(strings.ToLower(msg), "current state: booted") {
				return fmt.Errorf("simctl boot failed: %s", msg)
			}
		}
		_ = exec.Command("open", "-a", "Simulator").Start()
		return nil

	default:
		return fmt.Errorf("unsupported platform %q", dev.Platform)
	}
}

func (r *execDeviceRunner) ShutdownIOS(ctx context.Context, udid string) error {
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if out, err := r.simctlCmd(cctx, "shutdown", udid).CombinedOutput(); err != nil {
		return fmt.Errorf("simctl shutdown failed: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

func (r *execDeviceRunner) OpenSimulatorApp(ctx context.Context) error {
	if runtime.GOOS != "darwin" {
		return errors.New("iOS Simulator requires macOS")
	}
	return exec.CommandContext(ctx, "open", "-a", "Simulator").Start()
}

func (r *execDeviceRunner) OpenIOSURL(ctx context.Context, udid, rawURL string) error {
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if out, err := r.simctlCmd(cctx, "openurl", udid, rawURL).CombinedOutput(); err != nil {
		return fmt.Errorf("simctl openurl failed: %s", strings.TrimSpace(string(out)))
	}
	return nil
}
