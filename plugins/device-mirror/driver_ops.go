package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

// InstalledApp describes one installed application on a mobile device.
type InstalledApp struct {
	PackageName string `json:"package_name"`
	AppName     string `json:"app_name"`
}

// ForegroundApp describes the currently active foreground app and screen.
type ForegroundApp struct {
	PackageName string `json:"package_name"`
	AppName     string `json:"app_name"`
	Activity    string `json:"activity,omitempty"`
}

// ToolchainStatus summarizes locally available mobile automation backends on PATH.
// Notice: MyCode never bundles third-party FSL/non-MIT binaries; idb (MIT) and
// mobilecli (optional user-installed) are purely detected on PATH if present.
type ToolchainStatus struct {
	ADB       bool   `json:"adb"`
	ADBPath   string `json:"adb_path,omitempty"`
	Emulator  bool   `json:"emulator"`
	Simctl    bool   `json:"simctl"`
	IDB       bool   `json:"idb"`
	IDBPath   string `json:"idb_path,omitempty"`
	MobileCLI bool   `json:"mobilecli"`
	MobileCLV string `json:"mobilecli_version,omitempty"`
	Platform  string `json:"platform"`
}

// UIDumpResult carries both structured elements and optional raw hierarchy payload.
type UIDumpResult struct {
	Elements []ScreenElement
	Raw      any
	Backend  string
}

// mobileOps abstracts high-level Mobile Use automation operations so controller
// tests remain 100% deterministic without spawning external binaries.
type mobileOps interface {
	ProbeToolchain(ctx context.Context) ToolchainStatus
	Discover(ctx context.Context) ([]Device, error)
	CapturePNG(ctx context.Context, dev Device) ([]byte, int, int, error)
	ScreenSize(ctx context.Context, dev Device) (width, height int, scale float64, err error)
	DumpUI(ctx context.Context, dev Device) (*UIDumpResult, error)
	Tap(ctx context.Context, dev Device, x, y int) error
	DoubleTap(ctx context.Context, dev Device, x, y int) error
	LongPress(ctx context.Context, dev Device, x, y, durationMs int) error
	Swipe(ctx context.Context, dev Device, x1, y1, x2, y2, durationMs int) error
	Drag(ctx context.Context, dev Device, x1, y1, x2, y2, holdMs int) error
	TypeText(ctx context.Context, dev Device, text string) error
	FillText(ctx context.Context, dev Device, text string) error
	PressButton(ctx context.Context, dev Device, button string) error
	ListApps(ctx context.Context, dev Device) ([]InstalledApp, error)
	GetForegroundApp(ctx context.Context, dev Device) (ForegroundApp, error)
	LaunchApp(ctx context.Context, dev Device, packageName string, locale string, args []string) error
	TerminateApp(ctx context.Context, dev Device, packageName string) error
	ClearAppData(ctx context.Context, dev Device, packageName string) error
	InstallApp(ctx context.Context, dev Device, appPath string) error
	UninstallApp(ctx context.Context, dev Device, packageName string) error
	OpenURL(ctx context.Context, dev Device, rawURL string) error
	GetOrientation(ctx context.Context, dev Device) (string, error)
	SetOrientation(ctx context.Context, dev Device, orientation string) error
	GetLogs(ctx context.Context, dev Device, limit int, filters []string) ([]string, error)
}

var (
	packageNameRe = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)
	localeRe      = regexp.MustCompile(`^[a-zA-Z0-9,\- ]+$`)
	densityRe     = regexp.MustCompile(`(?i)(?:override|physical)\s+density:\s*(\d+)`)
	resumedActRe  = regexp.MustCompile(`(?:mResumedActivity|topResumedActivity|mCurrentFocus)=[^\n]*?\s([a-zA-Z0-9._]+)/([a-zA-Z0-9.$_]+)`)
	surfaceRotRe  = regexp.MustCompile(`SurfaceOrientation:\s*(\d+)`)
)

var androidButtonKeycodes = map[string]int{
	"HOME":        3,
	"BACK":        4,
	"VOLUME_UP":   24,
	"VOLUME_DOWN": 25,
	"POWER":       26,
	"LOCK":        26,
	"ENTER":       66,
	"BACKSPACE":   67,
	"APP_SWITCH":  187,
	"DPAD_UP":     19,
	"DPAD_DOWN":   20,
	"DPAD_LEFT":   21,
	"DPAD_RIGHT":  22,
	"DPAD_CENTER": 23,
}

func validatePackageName(pkg string) error {
	if !packageNameRe.MatchString(strings.TrimSpace(pkg)) {
		return fmt.Errorf("invalid package name or bundle id: %q", pkg)
	}
	return nil
}

func findOptionalBinary(names ...string) string {
	for _, n := range names {
		if p, err := exec.LookPath(n); err == nil && strings.TrimSpace(p) != "" {
			return p
		}
	}
	return ""
}

func (r *execDeviceRunner) ProbeToolchain(ctx context.Context) ToolchainStatus {
	adb := findADBPath()
	emu := findEmulatorPath()
	simctl := runtime.GOOS == "darwin" && r.findDeveloperDir(ctx) != ""
	if !simctl && runtime.GOOS == "darwin" {
		if _, err := exec.LookPath("xcrun"); err == nil {
			cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			if err := r.simctlCmd(cctx, "help").Run(); err == nil {
				simctl = true
			}
			cancel()
		}
	}
	idb := findOptionalBinary("idb")
	mcli := findOptionalBinary("mobilecli")
	mcliVer := ""
	if mcli != "" {
		cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		if out, err := exec.CommandContext(cctx, mcli, "--version").Output(); err == nil {
			mcliVer = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(out)), "mobilecli version "))
		}
		cancel()
	}
	return ToolchainStatus{
		ADB:       adb != "",
		ADBPath:   adb,
		Emulator:  emu != "",
		Simctl:    simctl,
		IDB:       idb != "",
		IDBPath:   idb,
		MobileCLI: mcli != "",
		MobileCLV: mcliVer,
		Platform:  runtime.GOOS,
	}
}

func (r *execDeviceRunner) adbRun(ctx context.Context, serial string, timeout time.Duration, args ...string) ([]byte, error) {
	adb := findADBPath()
	if adb == "" {
		return nil, errors.New("adb not found in PATH or ANDROID_HOME")
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	full := append([]string{"-s", serial}, args...)
	out, err := exec.CommandContext(cctx, adb, full...).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return out, fmt.Errorf("adb %s failed: %s", strings.Join(args, " "), msg)
		}
		return out, fmt.Errorf("adb %s failed: %w", strings.Join(args, " "), err)
	}
	return out, nil
}

func (r *execDeviceRunner) ScreenSize(ctx context.Context, dev Device) (int, int, float64, error) {
	switch dev.Platform {
	case platformAndroid:
		w, h, err := r.PhysicalSize(ctx, dev)
		if err != nil || w <= 0 || h <= 0 {
			_, pw, ph, capErr := r.CapturePNG(ctx, dev)
			if capErr != nil {
				if err != nil {
					return 0, 0, 1.0, err
				}
				return 0, 0, 1.0, capErr
			}
			return pw, ph, 1.0, nil
		}
		scale := 1.0
		if out, derr := r.adbRun(ctx, dev.ID, 2*time.Second, "shell", "wm", "density"); derr == nil {
			if m := densityRe.FindStringSubmatch(string(out)); len(m) == 2 {
				if d, err := strconv.Atoi(m[1]); err == nil && d > 0 {
					scale = float64(d) / 160.0
				}
			}
		}
		return w, h, scale, nil

	case platformIOS:
		if mcli := findOptionalBinary("mobilecli"); mcli != "" {
			cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
			out, err := exec.CommandContext(cctx, mcli, "device", "info", "--device", dev.ID).Output()
			cancel()
			if err == nil {
				var resp struct {
					Data struct {
						Device struct {
							ScreenSize struct {
								Width  int     `json:"width"`
								Height int     `json:"height"`
								Scale  float64 `json:"scale"`
							} `json:"screenSize"`
						} `json:"device"`
					} `json:"data"`
				}
				if json.Unmarshal(out, &resp) == nil && resp.Data.Device.ScreenSize.Width > 0 {
					sc := resp.Data.Device.ScreenSize.Scale
					if sc <= 0 {
						sc = 1.0
					}
					return resp.Data.Device.ScreenSize.Width, resp.Data.Device.ScreenSize.Height, sc, nil
				}
			}
		}
		_, pw, ph, err := r.CapturePNG(ctx, dev)
		if err != nil {
			return 0, 0, 1.0, err
		}
		return pw, ph, 1.0, nil

	default:
		return 0, 0, 1.0, fmt.Errorf("unsupported platform %q", dev.Platform)
	}
}

func (r *execDeviceRunner) DumpUI(ctx context.Context, dev Device) (*UIDumpResult, error) {
	// Optional user-installed mobilecli fast path (never bundled by MyCode).
	if mcli := findOptionalBinary("mobilecli"); mcli != "" {
		cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		out, err := exec.CommandContext(cctx, mcli, "dump", "ui", "--device", dev.ID).Output()
		cancel()
		if err == nil {
			if els, raw, perr := parseMobilecliDumpUI(out); perr == nil && len(els) > 0 {
				return &UIDumpResult{Elements: els, Raw: raw, Backend: "mobilecli"}, nil
			}
		}
	}

	switch dev.Platform {
	case platformAndroid:
		out, err := r.adbRun(ctx, dev.ID, 8*time.Second, "exec-out", "uiautomator", "dump", "/dev/tty")
		if err != nil || !bytes.Contains(out, []byte("<hierarchy")) {
			// Fallback for Android builds where /dev/tty dump fails.
			const tmpXML = "/data/local/tmp/mycode_ui_dump.xml"
			if _, derr := r.adbRun(ctx, dev.ID, 8*time.Second, "shell", "uiautomator", "dump", tmpXML); derr != nil {
				return nil, fmt.Errorf("uiautomator dump failed: %w", derr)
			}
			out, err = r.adbRun(ctx, dev.ID, 5*time.Second, "exec-out", "cat", tmpXML)
			_, _ = r.adbRun(ctx, dev.ID, 2*time.Second, "shell", "rm", "-f", tmpXML)
			if err != nil {
				return nil, err
			}
		}
		els, err := parseAndroidUIHierarchyXML(out)
		if err != nil {
			return nil, err
		}
		return &UIDumpResult{Elements: els, Raw: string(out), Backend: "adb-uiautomator"}, nil

	case platformIOS:
		if idb := findOptionalBinary("idb"); idb != "" {
			cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
			out, err := exec.CommandContext(cctx, idb, "ui", "describe-all", "--udid", dev.ID, "--json").Output()
			cancel()
			if err != nil {
				return nil, fmt.Errorf("idb ui describe-all failed: %w", err)
			}
			els, perr := parseIDBUIJSON(out)
			if perr != nil {
				return nil, perr
			}
			var raw any
			_ = json.Unmarshal(out, &raw)
			return &UIDumpResult{Elements: els, Raw: raw, Backend: "idb"}, nil
		}
		return nil, errors.New("iOS UI hierarchy inspection requires `idb` (MIT, `brew install idb-companion && pip install fb-idb`) or `mobilecli` on PATH; use mobile_take_screenshot for visual inspection in pure simctl mode")

	default:
		return nil, fmt.Errorf("unsupported platform %q", dev.Platform)
	}
}

func (r *execDeviceRunner) Tap(ctx context.Context, dev Device, x, y int) error {
	switch dev.Platform {
	case platformAndroid:
		return r.AndroidTap(ctx, dev.ID, x, y)
	case platformIOS:
		if idb := findOptionalBinary("idb"); idb != "" {
			cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			if out, err := exec.CommandContext(cctx, idb, "ui", "tap", "--udid", dev.ID, strconv.Itoa(x), strconv.Itoa(y)).CombinedOutput(); err != nil {
				return fmt.Errorf("idb tap failed: %s", strings.TrimSpace(string(out)))
			}
			return nil
		}
		if mcli := findOptionalBinary("mobilecli"); mcli != "" {
			cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			if out, err := exec.CommandContext(cctx, mcli, "io", "tap", fmt.Sprintf("%d,%d", x, y), "--device", dev.ID).CombinedOutput(); err != nil {
				return fmt.Errorf("mobilecli tap failed: %s", strings.TrimSpace(string(out)))
			}
			return nil
		}
		return errors.New("iOS Simulator tap requires `idb` or `mobilecli` on PATH (xcrun simctl does not expose touch injection)")
	default:
		return fmt.Errorf("unsupported platform %q", dev.Platform)
	}
}

func (r *execDeviceRunner) DoubleTap(ctx context.Context, dev Device, x, y int) error {
	if err := r.Tap(ctx, dev, x, y); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(75 * time.Millisecond):
	}
	return r.Tap(ctx, dev, x, y)
}

func (r *execDeviceRunner) LongPress(ctx context.Context, dev Device, x, y, durationMs int) error {
	if durationMs <= 0 {
		durationMs = 500
	}
	switch dev.Platform {
	case platformAndroid:
		return r.AndroidSwipe(ctx, dev.ID, x, y, x, y, durationMs)
	case platformIOS:
		if idb := findOptionalBinary("idb"); idb != "" {
			sec := fmt.Sprintf("%.2f", float64(durationMs)/1000.0)
			cctx, cancel := context.WithTimeout(ctx, time.Duration(durationMs)*time.Millisecond+5*time.Second)
			defer cancel()
			if out, err := exec.CommandContext(cctx, idb, "ui", "tap", "--udid", dev.ID, "--duration", sec, strconv.Itoa(x), strconv.Itoa(y)).CombinedOutput(); err != nil {
				return fmt.Errorf("idb long press failed: %s", strings.TrimSpace(string(out)))
			}
			return nil
		}
		if mcli := findOptionalBinary("mobilecli"); mcli != "" {
			cctx, cancel := context.WithTimeout(ctx, time.Duration(durationMs)*time.Millisecond+5*time.Second)
			defer cancel()
			if out, err := exec.CommandContext(cctx, mcli, "io", "longpress", fmt.Sprintf("%d,%d", x, y), "--duration", strconv.Itoa(durationMs), "--device", dev.ID).CombinedOutput(); err != nil {
				return fmt.Errorf("mobilecli longpress failed: %s", strings.TrimSpace(string(out)))
			}
			return nil
		}
		return errors.New("iOS long press requires `idb` or `mobilecli` on PATH")
	default:
		return fmt.Errorf("unsupported platform %q", dev.Platform)
	}
}

func (r *execDeviceRunner) Swipe(ctx context.Context, dev Device, x1, y1, x2, y2, durationMs int) error {
	if durationMs <= 0 {
		durationMs = 250
	}
	switch dev.Platform {
	case platformAndroid:
		return r.AndroidSwipe(ctx, dev.ID, x1, y1, x2, y2, durationMs)
	case platformIOS:
		if idb := findOptionalBinary("idb"); idb != "" {
			sec := fmt.Sprintf("%.2f", float64(durationMs)/1000.0)
			cctx, cancel := context.WithTimeout(ctx, 6*time.Second)
			defer cancel()
			if out, err := exec.CommandContext(cctx, idb, "ui", "swipe", "--udid", dev.ID, "--duration", sec,
				strconv.Itoa(x1), strconv.Itoa(y1), strconv.Itoa(x2), strconv.Itoa(y2)).CombinedOutput(); err != nil {
				return fmt.Errorf("idb swipe failed: %s", strings.TrimSpace(string(out)))
			}
			return nil
		}
		if mcli := findOptionalBinary("mobilecli"); mcli != "" {
			cctx, cancel := context.WithTimeout(ctx, 6*time.Second)
			defer cancel()
			if out, err := exec.CommandContext(cctx, mcli, "io", "swipe", fmt.Sprintf("%d,%d,%d,%d", x1, y1, x2, y2), "--device", dev.ID).CombinedOutput(); err != nil {
				return fmt.Errorf("mobilecli swipe failed: %s", strings.TrimSpace(string(out)))
			}
			return nil
		}
		return errors.New("iOS swipe requires `idb` or `mobilecli` on PATH")
	default:
		return fmt.Errorf("unsupported platform %q", dev.Platform)
	}
}

func (r *execDeviceRunner) Drag(ctx context.Context, dev Device, x1, y1, x2, y2, holdMs int) error {
	if dev.Platform == platformIOS {
		if mcli := findOptionalBinary("mobilecli"); mcli != "" {
			args := []string{"io", "drag", fmt.Sprintf("%d,%d,%d,%d", x1, y1, x2, y2), "--device", dev.ID}
			if holdMs > 0 {
				args = append(args, "--hold", strconv.Itoa(holdMs))
			}
			cctx, cancel := context.WithTimeout(ctx, time.Duration(holdMs)*time.Millisecond+6*time.Second)
			defer cancel()
			if out, err := exec.CommandContext(cctx, mcli, args...).CombinedOutput(); err != nil {
				return fmt.Errorf("mobilecli drag failed: %s", strings.TrimSpace(string(out)))
			}
			return nil
		}
	}
	dur := 350 + holdMs
	if dur > 3000 {
		dur = 3000
	}
	return r.Swipe(ctx, dev, x1, y1, x2, y2, dur)
}

func (r *execDeviceRunner) TypeText(ctx context.Context, dev Device, text string) error {
	switch dev.Platform {
	case platformAndroid:
		return r.AndroidInputText(ctx, dev.ID, text)
	case platformIOS:
		if idb := findOptionalBinary("idb"); idb != "" {
			cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			if out, err := exec.CommandContext(cctx, idb, "ui", "text", "--udid", dev.ID, text).CombinedOutput(); err != nil {
				return fmt.Errorf("idb text failed: %s", strings.TrimSpace(string(out)))
			}
			return nil
		}
		if mcli := findOptionalBinary("mobilecli"); mcli != "" {
			cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			if out, err := exec.CommandContext(cctx, mcli, "io", "text", "--device", dev.ID, "--", text).CombinedOutput(); err != nil {
				return fmt.Errorf("mobilecli text failed: %s", strings.TrimSpace(string(out)))
			}
			return nil
		}
		return errors.New("iOS text input requires `idb` or `mobilecli` on PATH")
	default:
		return fmt.Errorf("unsupported platform %q", dev.Platform)
	}
}

func (r *execDeviceRunner) FillText(ctx context.Context, dev Device, text string) error {
	switch dev.Platform {
	case platformAndroid:
		// Move cursor to end, select all (KEYCODE_A with Ctrl meta or repeated delete fallback), then replace.
		// KEYCODE_MOVE_END (123) + KEYCODE_CTRL_LEFT+A isn't universal via input keyevent, so send Ctrl+A via keycombination on API 31+ with fallback.
		_, err := r.adbRun(ctx, dev.ID, 3*time.Second, "shell", "input", "keycombination", "113", "29")
		if err == nil {
			_ = r.AndroidKeyEvent(ctx, dev.ID, 67) // DEL
		} else {
			_ = r.AndroidKeyEvent(ctx, dev.ID, 123) // MOVE_END
			for i := 0; i < 32; i++ {
				_ = r.AndroidKeyEvent(ctx, dev.ID, 67)
			}
		}
		if text == "" {
			return nil
		}
		return r.AndroidInputText(ctx, dev.ID, text)

	case platformIOS:
		if mcli := findOptionalBinary("mobilecli"); mcli != "" {
			cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			if out, err := exec.CommandContext(cctx, mcli, "io", "fill", "--device", dev.ID, "--", text).CombinedOutput(); err != nil {
				return fmt.Errorf("mobilecli fill failed: %s", strings.TrimSpace(string(out)))
			}
			return nil
		}
		if text == "" {
			return r.PressButton(ctx, dev, "BACKSPACE")
		}
		return r.TypeText(ctx, dev, text)

	default:
		return fmt.Errorf("unsupported platform %q", dev.Platform)
	}
}

func (r *execDeviceRunner) PressButton(ctx context.Context, dev Device, button string) error {
	btn := strings.ToUpper(strings.TrimSpace(button))
	switch dev.Platform {
	case platformAndroid:
		code, ok := androidButtonKeycodes[btn]
		if !ok {
			return fmt.Errorf("unsupported Android button %q", button)
		}
		return r.AndroidKeyEvent(ctx, dev.ID, code)

	case platformIOS:
		if idb := findOptionalBinary("idb"); idb != "" {
			var mapped string
			switch btn {
			case "HOME":
				mapped = "HOME"
			case "LOCK", "POWER":
				mapped = "LOCK"
			case "APPLE_PAY":
				mapped = "APPLE_PAY"
			case "SIRI":
				mapped = "SIRI"
			}
			if mapped != "" {
				cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
				defer cancel()
				if out, err := exec.CommandContext(cctx, idb, "ui", "button", "--udid", dev.ID, mapped).CombinedOutput(); err != nil {
					return fmt.Errorf("idb button failed: %s", strings.TrimSpace(string(out)))
				}
				return nil
			}
			if btn == "ENTER" || btn == "BACKSPACE" {
				keyCode := "40" // Return
				if btn == "BACKSPACE" {
					keyCode = "42"
				}
				cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
				defer cancel()
				if out, err := exec.CommandContext(cctx, idb, "ui", "key", "--udid", dev.ID, keyCode).CombinedOutput(); err != nil {
					return fmt.Errorf("idb key failed: %s", strings.TrimSpace(string(out)))
				}
				return nil
			}
		}
		if mcli := findOptionalBinary("mobilecli"); mcli != "" {
			cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			if out, err := exec.CommandContext(cctx, mcli, "io", "button", btn, "--device", dev.ID).CombinedOutput(); err != nil {
				return fmt.Errorf("mobilecli button failed: %s", strings.TrimSpace(string(out)))
			}
			return nil
		}
		return fmt.Errorf("iOS button %q requires `idb` or `mobilecli` on PATH", btn)

	default:
		return fmt.Errorf("unsupported platform %q", dev.Platform)
	}
}

func (r *execDeviceRunner) ListApps(ctx context.Context, dev Device) ([]InstalledApp, error) {
	switch dev.Platform {
	case platformAndroid:
		out, err := r.adbRun(ctx, dev.ID, 6*time.Second, "shell", "cmd", "package", "query-activities", "-a", "android.intent.action.MAIN", "-c", "android.intent.category.LAUNCHER")
		if err != nil {
			out, err = r.adbRun(ctx, dev.ID, 6*time.Second, "shell", "pm", "list", "packages", "-3")
			if err != nil {
				return nil, err
			}
		}
		return parseAndroidApps(string(out)), nil

	case platformIOS:
		cctx, cancel := context.WithTimeout(ctx, 6*time.Second)
		defer cancel()
		out, err := r.simctlCmd(cctx, "listapps", dev.ID).Output()
		if err != nil {
			return nil, fmt.Errorf("simctl listapps failed: %w", err)
		}
		// Convert plist output to JSON via macOS plutil (zero CGO, standard system tool).
		pctx, pcancel := context.WithTimeout(ctx, 4*time.Second)
		defer pcancel()
		pl := exec.CommandContext(pctx, "plutil", "-convert", "json", "-o", "-", "-")
		pl.Stdin = bytes.NewReader(out)
		jsonOut, perr := pl.Output()
		if perr != nil {
			return nil, fmt.Errorf("plutil convert listapps: %w", perr)
		}
		return parseIOSListAppsJSON(jsonOut), nil

	default:
		return nil, fmt.Errorf("unsupported platform %q", dev.Platform)
	}
}

func parseAndroidApps(raw string) []InstalledApp {
	seen := map[string]bool{}
	var out []InstalledApp
	for _, line := range strings.Split(raw, "\n") {
		t := strings.TrimSpace(line)
		var pkg string
		if strings.HasPrefix(t, "packageName=") {
			pkg = strings.TrimSpace(strings.TrimPrefix(t, "packageName="))
		} else if strings.HasPrefix(t, "package:") {
			pkg = strings.TrimSpace(strings.TrimPrefix(t, "package:"))
		}
		if pkg == "" || seen[pkg] {
			continue
		}
		seen[pkg] = true
		out = append(out, InstalledApp{PackageName: pkg, AppName: pkg})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PackageName < out[j].PackageName })
	return out
}

func parseIOSListAppsJSON(raw []byte) []InstalledApp {
	var parsed map[string]struct {
		CFBundleIdentifier  string `json:"CFBundleIdentifier"`
		CFBundleDisplayName string `json:"CFBundleDisplayName"`
		CFBundleName        string `json:"CFBundleName"`
	}
	if json.Unmarshal(raw, &parsed) != nil {
		return nil
	}
	out := make([]InstalledApp, 0, len(parsed))
	for bid, info := range parsed {
		pkg := strings.TrimSpace(info.CFBundleIdentifier)
		if pkg == "" {
			pkg = strings.TrimSpace(bid)
		}
		if pkg == "" {
			continue
		}
		name := firstNonEmptyStr(info.CFBundleDisplayName, info.CFBundleName, pkg)
		out = append(out, InstalledApp{PackageName: pkg, AppName: name})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PackageName < out[j].PackageName })
	return out
}

func (r *execDeviceRunner) GetForegroundApp(ctx context.Context, dev Device) (ForegroundApp, error) {
	switch dev.Platform {
	case platformAndroid:
		out, err := r.adbRun(ctx, dev.ID, 4*time.Second, "shell", "dumpsys", "activity", "activities")
		if err == nil {
			if fg, ok := parseAndroidForegroundApp(string(out)); ok {
				return fg, nil
			}
		}
		out2, err2 := r.adbRun(ctx, dev.ID, 4*time.Second, "shell", "dumpsys", "window", "windows")
		if err2 == nil {
			if fg, ok := parseAndroidForegroundApp(string(out2)); ok {
				return fg, nil
			}
		}
		return ForegroundApp{}, errors.New("could not determine foreground Android app")

	case platformIOS:
		if mcli := findOptionalBinary("mobilecli"); mcli != "" {
			cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
			out, err := exec.CommandContext(cctx, mcli, "apps", "foreground", "--device", dev.ID).Output()
			cancel()
			if err == nil {
				var resp struct {
					Data struct {
						PackageName string `json:"packageName"`
						AppName     string `json:"appName"`
						Activity    string `json:"activity"`
					} `json:"data"`
				}
				if json.Unmarshal(out, &resp) == nil && resp.Data.PackageName != "" {
					return ForegroundApp{
						PackageName: resp.Data.PackageName,
						AppName:     firstNonEmptyStr(resp.Data.AppName, resp.Data.PackageName),
						Activity:    resp.Data.Activity,
					}, nil
				}
			}
		}
		return ForegroundApp{}, errors.New("foreground app detection on iOS requires `mobilecli` on PATH")

	default:
		return ForegroundApp{}, fmt.Errorf("unsupported platform %q", dev.Platform)
	}
}

func parseAndroidForegroundApp(raw string) (ForegroundApp, bool) {
	m := resumedActRe.FindStringSubmatch(raw)
	if len(m) != 3 {
		return ForegroundApp{}, false
	}
	pkg := strings.TrimSpace(m[1])
	act := strings.TrimSpace(m[2])
	return ForegroundApp{
		PackageName: pkg,
		AppName:     pkg,
		Activity:    act,
	}, pkg != ""
}

func (r *execDeviceRunner) LaunchApp(ctx context.Context, dev Device, packageName string, locale string, launchArgs []string) error {
	if err := validatePackageName(packageName); err != nil {
		return err
	}
	if locale != "" && !localeRe.MatchString(locale) {
		return fmt.Errorf("invalid locale %q", locale)
	}
	switch dev.Platform {
	case platformAndroid:
		if locale != "" {
			_, _ = r.adbRun(ctx, dev.ID, 3*time.Second, "shell", "cmd", "locale", "set-app-locales", packageName, "--locales", locale)
		}
		if len(launchArgs) > 0 {
			// Resolve launcher component so `am start` can carry string extras.
			compOut, err := r.adbRun(ctx, dev.ID, 4*time.Second, "shell", "cmd", "package", "resolve-activity", "--brief", packageName)
			if err == nil {
				lines := strings.Split(strings.TrimSpace(string(compOut)), "\n")
				comp := strings.TrimSpace(lines[len(lines)-1])
				if strings.Contains(comp, "/") {
					cmdArgs := []string{"shell", "am", "start", "-n", comp}
					for _, a := range launchArgs {
						if k, v, ok := strings.Cut(a, "="); ok && k != "" {
							cmdArgs = append(cmdArgs, "-e", k, v)
						}
					}
					_, err = r.adbRun(ctx, dev.ID, 6*time.Second, cmdArgs...)
					return err
				}
			}
		}
		_, err := r.adbRun(ctx, dev.ID, 6*time.Second, "shell", "monkey", "-p", packageName, "-c", "android.intent.category.LAUNCHER", "1")
		return err

	case platformIOS:
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		args := []string{"launch", dev.ID, packageName}
		if locale != "" {
			parts := strings.Split(locale, ",")
			primary := strings.TrimSpace(parts[0])
			args = append(args, "-AppleLanguages", "("+primary+")", "-AppleLocale", primary)
		}
		args = append(args, launchArgs...)
		if out, err := r.simctlCmd(cctx, args...).CombinedOutput(); err != nil {
			return fmt.Errorf("simctl launch failed: %s", strings.TrimSpace(string(out)))
		}
		return nil

	default:
		return fmt.Errorf("unsupported platform %q", dev.Platform)
	}
}

func (r *execDeviceRunner) TerminateApp(ctx context.Context, dev Device, packageName string) error {
	if err := validatePackageName(packageName); err != nil {
		return err
	}
	switch dev.Platform {
	case platformAndroid:
		_, err := r.adbRun(ctx, dev.ID, 5*time.Second, "shell", "am", "force-stop", packageName)
		return err
	case platformIOS:
		cctx, cancel := context.WithTimeout(ctx, 6*time.Second)
		defer cancel()
		if out, err := r.simctlCmd(cctx, "terminate", dev.ID, packageName).CombinedOutput(); err != nil {
			msg := strings.TrimSpace(string(out))
			if strings.Contains(strings.ToLower(msg), "found nothing to terminate") {
				return nil
			}
			return fmt.Errorf("simctl terminate failed: %s", msg)
		}
		return nil
	default:
		return fmt.Errorf("unsupported platform %q", dev.Platform)
	}
}

func (r *execDeviceRunner) ClearAppData(ctx context.Context, dev Device, packageName string) error {
	if err := validatePackageName(packageName); err != nil {
		return err
	}
	switch dev.Platform {
	case platformAndroid:
		_, err := r.adbRun(ctx, dev.ID, 6*time.Second, "shell", "pm", "clear", packageName)
		return err
	case platformIOS:
		_ = r.TerminateApp(ctx, dev, packageName)
		cctx, cancel := context.WithTimeout(ctx, 6*time.Second)
		defer cancel()
		out, err := r.simctlCmd(cctx, "get_app_container", dev.ID, packageName, "data").Output()
		if err != nil {
			return fmt.Errorf("simctl get_app_container failed: %w", err)
		}
		dataDir := strings.TrimSpace(string(out))
		if dataDir == "" || dataDir == "/" {
			return errors.New("refusing to clear empty or root data container")
		}
		for _, sub := range []string{"Documents", "Library/Caches", "tmp"} {
			target := filepath.Join(dataDir, sub)
			if entries, err := os.ReadDir(target); err == nil {
				for _, e := range entries {
					_ = os.RemoveAll(filepath.Join(target, e.Name()))
				}
			}
		}
		return nil
	default:
		return fmt.Errorf("unsupported platform %q", dev.Platform)
	}
}

func (r *execDeviceRunner) InstallApp(ctx context.Context, dev Device, appPath string) error {
	clean := filepath.Clean(strings.TrimSpace(appPath))
	if _, err := os.Stat(clean); err != nil {
		return fmt.Errorf("app file not found: %s", clean)
	}
	ext := strings.ToLower(filepath.Ext(clean))
	switch dev.Platform {
	case platformAndroid:
		if ext != ".apk" {
			return fmt.Errorf("Android install requires an .apk file, got %q", ext)
		}
		_, err := r.adbRun(ctx, dev.ID, 60*time.Second, "install", "-r", clean)
		return err
	case platformIOS:
		if ext != ".app" && ext != ".ipa" && ext != ".zip" {
			return fmt.Errorf("iOS install requires .app, .ipa, or .zip, got %q", ext)
		}
		cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		if out, err := r.simctlCmd(cctx, "install", dev.ID, clean).CombinedOutput(); err != nil {
			return fmt.Errorf("simctl install failed: %s", strings.TrimSpace(string(out)))
		}
		return nil
	default:
		return fmt.Errorf("unsupported platform %q", dev.Platform)
	}
}

func (r *execDeviceRunner) UninstallApp(ctx context.Context, dev Device, packageName string) error {
	if err := validatePackageName(packageName); err != nil {
		return err
	}
	switch dev.Platform {
	case platformAndroid:
		_, err := r.adbRun(ctx, dev.ID, 15*time.Second, "uninstall", packageName)
		return err
	case platformIOS:
		cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		if out, err := r.simctlCmd(cctx, "uninstall", dev.ID, packageName).CombinedOutput(); err != nil {
			return fmt.Errorf("simctl uninstall failed: %s", strings.TrimSpace(string(out)))
		}
		return nil
	default:
		return fmt.Errorf("unsupported platform %q", dev.Platform)
	}
}

func (r *execDeviceRunner) OpenURL(ctx context.Context, dev Device, rawURL string) error {
	switch dev.Platform {
	case platformAndroid:
		_, err := r.adbRun(ctx, dev.ID, 5*time.Second, "shell", "am", "start", "-a", "android.intent.action.VIEW", "-d", rawURL)
		return err
	case platformIOS:
		return r.OpenIOSURL(ctx, dev.ID, rawURL)
	default:
		return fmt.Errorf("unsupported platform %q", dev.Platform)
	}
}

func (r *execDeviceRunner) GetOrientation(ctx context.Context, dev Device) (string, error) {
	switch dev.Platform {
	case platformAndroid:
		out, err := r.adbRun(ctx, dev.ID, 3*time.Second, "shell", "dumpsys", "input")
		if err == nil {
			if m := surfaceRotRe.FindStringSubmatch(string(out)); len(m) == 2 {
				if m[1] == "1" || m[1] == "3" {
					return "landscape", nil
				}
				return "portrait", nil
			}
		}
		_, w, h, err := r.CapturePNG(ctx, dev)
		if err != nil {
			return "", err
		}
		if w > h {
			return "landscape", nil
		}
		return "portrait", nil

	case platformIOS:
		_, w, h, err := r.CapturePNG(ctx, dev)
		if err != nil {
			return "", err
		}
		if w > h {
			return "landscape", nil
		}
		return "portrait", nil

	default:
		return "", fmt.Errorf("unsupported platform %q", dev.Platform)
	}
}

func (r *execDeviceRunner) SetOrientation(ctx context.Context, dev Device, orientation string) error {
	orient := strings.ToLower(strings.TrimSpace(orientation))
	if orient != "portrait" && orient != "landscape" {
		return fmt.Errorf("orientation must be portrait or landscape, got %q", orientation)
	}
	switch dev.Platform {
	case platformAndroid:
		rot := "0"
		if orient == "landscape" {
			rot = "1"
		}
		_, _ = r.adbRun(ctx, dev.ID, 3*time.Second, "shell", "settings", "put", "system", "accelerometer_rotation", "0")
		_, err := r.adbRun(ctx, dev.ID, 3*time.Second, "shell", "settings", "put", "system", "user_rotation", rot)
		return err

	case platformIOS:
		if mcli := findOptionalBinary("mobilecli"); mcli != "" {
			cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			if out, err := exec.CommandContext(cctx, mcli, "device", "orientation", "set", orient, "--device", dev.ID).CombinedOutput(); err != nil {
				return fmt.Errorf("mobilecli orientation failed: %s", strings.TrimSpace(string(out)))
			}
			return nil
		}
		return errors.New("setting iOS Simulator orientation requires `mobilecli` on PATH")

	default:
		return fmt.Errorf("unsupported platform %q", dev.Platform)
	}
}

func (r *execDeviceRunner) GetLogs(ctx context.Context, dev Device, limit int, filters []string) ([]string, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000
	}
	var rawLines []string
	switch dev.Platform {
	case platformAndroid:
		out, err := r.adbRun(ctx, dev.ID, 6*time.Second, "logcat", "-d", "-v", "time", "-t", strconv.Itoa(limit*2))
		if err != nil {
			return nil, err
		}
		rawLines = strings.Split(strings.TrimSpace(string(out)), "\n")

	case platformIOS:
		cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		out, err := r.simctlCmd(cctx, "spawn", dev.ID, "log", "show", "--last", "30s", "--style", "compact").Output()
		if err != nil {
			return nil, fmt.Errorf("simctl log show failed: %w", err)
		}
		rawLines = strings.Split(strings.TrimSpace(string(out)), "\n")

	default:
		return nil, fmt.Errorf("unsupported platform %q", dev.Platform)
	}

	filtered := filterLogLines(rawLines, filters)
	if len(filtered) > limit {
		filtered = filtered[len(filtered)-limit:]
	}
	return filtered, nil
}

func filterLogLines(lines []string, filters []string) []string {
	var out []string
	for _, line := range lines {
		l := strings.TrimSpace(line)
		if l == "" {
			continue
		}
		if matchesLogFilters(l, filters) {
			out = append(out, l)
		}
	}
	return out
}

func matchesLogFilters(line string, filters []string) bool {
	if len(filters) == 0 {
		return true
	}
	low := strings.ToLower(line)
	for _, f := range filters {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		neg := false
		var val string
		if idx := strings.Index(f, "!="); idx >= 0 {
			neg = true
			val = strings.ToLower(strings.TrimSpace(f[idx+2:]))
		} else if idx := strings.Index(f, "="); idx >= 0 {
			val = strings.ToLower(strings.TrimSpace(f[idx+1:]))
		} else {
			val = strings.ToLower(f)
		}
		if val == "" {
			continue
		}
		contains := strings.Contains(low, val)
		if neg && contains {
			return false
		}
		if !neg && !contains {
			return false
		}
	}
	return true
}
