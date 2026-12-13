package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

const (
	defaultFrameInterval = 400 * time.Millisecond
	minFrameInterval     = 200 * time.Millisecond
	maxFrameInterval     = 2000 * time.Millisecond

	androidKeyHome    = 3
	androidKeyBack    = 4
	androidKeyPower   = 26
	androidKeyRecents = 187
)

type mirrorEngine struct {
	runner   deviceRunner
	notify   func(delta sdui.NodeDelta) error
	frameDir string

	mu            sync.Mutex
	devices       []Device
	selectedID    string
	paused        bool
	visible       bool
	interval      time.Duration
	autoMirror    bool
	frameBufIdx   int
	frameRev      int64
	framePath     string
	frameW        int
	frameH        int
	lastLatencyMs int64
	fps           float64
	lastErr       string
	lastCaptured  time.Time

	loopCancel context.CancelFunc
	loopGen    uint64
	pokeCh     chan struct{}
}

func newMirrorEngine(runner deviceRunner, notify func(sdui.NodeDelta) error) (*mirrorEngine, error) {
	if runner == nil {
		runner = newExecDeviceRunner()
	}
	dir, err := os.MkdirTemp("", "mycode-device-mirror-*")
	if err != nil {
		return nil, err
	}
	return &mirrorEngine{
		runner:     runner,
		notify:     notify,
		frameDir:   dir,
		visible:    true,
		interval:   defaultFrameInterval,
		autoMirror: true,
		pokeCh:     make(chan struct{}, 1),
	}, nil
}

func (e *mirrorEngine) close() {
	e.mu.Lock()
	if e.loopCancel != nil {
		e.loopCancel()
		e.loopCancel = nil
	}
	dir := e.frameDir
	e.mu.Unlock()
	if dir != "" {
		_ = os.RemoveAll(dir)
	}
}

func (e *mirrorEngine) applyConfig(cfg map[string]any) {
	if cfg == nil {
		return
	}
	e.mu.Lock()
	if v, ok := cfg["refresh_interval_ms"]; ok {
		if ms := toInt(v); ms > 0 {
			d := time.Duration(ms) * time.Millisecond
			if d < minFrameInterval {
				d = minFrameInterval
			}
			if d > maxFrameInterval {
				d = maxFrameInterval
			}
			e.interval = d
		}
	}
	if v, ok := cfg["auto_mirror"].(bool); ok {
		e.autoMirror = v
		if !v {
			e.paused = true
		}
	}
	e.mu.Unlock()
	e.syncLoopLockedOuter()
}

func (e *mirrorEngine) discoverAndSelect(ctx context.Context, startLoop bool) {
	devs, err := e.runner.Discover(ctx)
	e.mu.Lock()
	if err != nil {
		e.lastErr = err.Error()
		e.mu.Unlock()
		return
	}
	e.devices = devs
	e.lastErr = ""

	// Preserve existing selection if still present; otherwise auto-pick first running device.
	found := false
	for _, d := range devs {
		if d.ID == e.selectedID {
			found = true
			break
		}
	}
	if !found {
		e.selectedID = ""
		e.framePath = ""
		e.frameW = 0
		e.frameH = 0
		for _, d := range devs {
			if d.State == stateRunning {
				e.selectedID = d.ID
				break
			}
		}
		if e.selectedID == "" && len(devs) > 0 {
			e.selectedID = devs[0].ID
		}
	}
	e.mu.Unlock()
	if startLoop {
		e.syncLoopLockedOuter()
	}
}

func (e *mirrorEngine) selectedDeviceLocked() *Device {
	for i := range e.devices {
		if e.devices[i].ID == e.selectedID {
			cp := e.devices[i]
			return &cp
		}
	}
	return nil
}

func (e *mirrorEngine) syncLoopLockedOuter() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.syncLoopLocked()
}

func (e *mirrorEngine) syncLoopLocked() {
	dev := e.selectedDeviceLocked()
	shouldRun := e.visible && !e.paused && dev != nil && dev.State == stateRunning
	if !shouldRun {
		if e.loopCancel != nil {
			e.loopCancel()
			e.loopCancel = nil
		}
		return
	}
	if e.loopCancel != nil {
		// Already running; restart only if device changed (handled on select).
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	e.loopCancel = cancel
	e.loopGen++
	gen := e.loopGen
	target := *dev
	go e.captureLoop(ctx, gen, target)
}

func (e *mirrorEngine) restartLoopLocked() {
	if e.loopCancel != nil {
		e.loopCancel()
		e.loopCancel = nil
	}
	e.syncLoopLocked()
}

func (e *mirrorEngine) pokeCapture() {
	select {
	case e.pokeCh <- struct{}{}:
	default:
	}
}

func (e *mirrorEngine) captureOnce(ctx context.Context, dev Device, pushDelta bool) error {
	started := time.Now()
	pngData, w, h, err := e.runner.CapturePNG(ctx, dev)
	if err != nil {
		e.mu.Lock()
		e.lastErr = err.Error()
		e.mu.Unlock()
		return err
	}
	latencyMs := time.Since(started).Milliseconds()

	e.mu.Lock()
	e.frameBufIdx = (e.frameBufIdx + 1) % 2
	targetPath := filepath.Join(e.frameDir, fmt.Sprintf("frame-%d.png", e.frameBufIdx))
	tmpPath := targetPath + ".tmp"
	e.mu.Unlock()

	if err := os.WriteFile(tmpPath, pngData, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}

	now := time.Now()
	e.mu.Lock()
	// Ignore late frame if the user switched to a different device mid-capture.
	if e.selectedID != dev.ID {
		e.mu.Unlock()
		return nil
	}
	if !e.lastCaptured.IsZero() {
		dt := now.Sub(e.lastCaptured).Seconds()
		if dt > 0.05 {
			inst := 1.0 / dt
			if e.fps == 0 {
				e.fps = inst
			} else {
				e.fps = e.fps*0.65 + inst*0.35
			}
		}
	}
	e.lastCaptured = now
	e.frameRev++
	e.framePath = targetPath
	if w > 0 && h > 0 {
		e.frameW = w
		e.frameH = h
	}
	e.lastLatencyMs = latencyMs
	e.lastErr = ""
	var screenNode, statusNode sdui.UINode
	var notify func(sdui.NodeDelta) error
	if pushDelta {
		screenNode = e.buildScreenNodeLocked(&dev)
		statusNode = e.buildStatusPillLocked(&dev)
		notify = e.notify
	}
	e.mu.Unlock()

	if pushDelta && notify != nil {
		_ = notify(sdui.NodeDelta{
			TargetNodeID: "mirror-screen",
			Op:           "replace",
			Node:         &screenNode,
		})
		_ = notify(sdui.NodeDelta{
			TargetNodeID: "mirror-status-pill",
			Op:           "replace",
			Node:         &statusNode,
		})
	}
	return nil
}

func (e *mirrorEngine) captureLoop(ctx context.Context, gen uint64, dev Device) {
	defer func() {
		e.mu.Lock()
		if e.loopGen == gen {
			e.loopCancel = nil
		}
		e.mu.Unlock()
	}()

	// If handleRender/select just captured a fresh frame, wait one interval before
	// taking the next frame so we never collide on back-to-back adb/simctl calls.
	e.mu.Lock()
	hasFreshFrame := e.framePath != "" && time.Since(e.lastCaptured) < e.interval
	waitFirst := e.interval
	e.mu.Unlock()
	if hasFreshFrame {
		t := time.NewTimer(waitFirst)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-e.pokeCh:
			t.Stop()
		case <-t.C:
		}
	}

	for {
		if ctx.Err() != nil {
			return
		}
		_ = e.captureOnce(ctx, dev, true)

		e.mu.Lock()
		wait := e.interval
		e.mu.Unlock()
		if wait < minFrameInterval {
			wait = minFrameInterval
		}

		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-e.pokeCh:
			timer.Stop()
			// Brief settle delay so Android renders the UI response to tap/key before capture.
			settle := time.NewTimer(120 * time.Millisecond)
			select {
			case <-ctx.Done():
				settle.Stop()
				return
			case <-settle.C:
			}
		case <-timer.C:
		}
	}
}

func (e *mirrorEngine) buildStatusPillLocked(dev *Device) sdui.UINode {
	if dev == nil {
		return sdui.StatusPill("mirror-status-pill", "无设备", sdui.ToneNeutral)
	}
	switch dev.State {
	case stateRunning:
		if e.paused {
			return sdui.StatusPill("mirror-status-pill", "已暂停", sdui.ToneWarning)
		}
		if !e.visible {
			return sdui.StatusPill("mirror-status-pill", "后台省电", sdui.ToneNeutral)
		}
		if e.fps > 0.1 {
			return sdui.StatusPill("mirror-status-pill", fmt.Sprintf("实时 · %.1f fps", e.fps), sdui.ToneSuccess)
		}
		return sdui.StatusPill("mirror-status-pill", "连接中", sdui.ToneAccent)
	case stateUnauthorized:
		return sdui.StatusPill("mirror-status-pill", "待授权", sdui.ToneWarning)
	case stateOffline:
		return sdui.StatusPill("mirror-status-pill", "离线", sdui.ToneDanger)
	default:
		return sdui.StatusPill("mirror-status-pill", "未启动", sdui.ToneNeutral)
	}
}

func (e *mirrorEngine) buildScreenNodeLocked(dev *Device) sdui.UINode {
	if dev == nil {
		return sdui.UINode{
			ID:   "mirror-screen",
			Kind: sdui.NodeEmptyState,
			Props: map[string]any{
				"title":    sdui.LocalizedText{"en": "No mobile devices found", "zh-Hans": "未检测到手机设备或模拟器"},
				"subtitle": sdui.LocalizedText{"en": "Connect an Android device via adb, launch an Android Emulator, or install an iOS Simulator in Xcode.", "zh-Hans": "请通过 USB/adb 连接 Android 真机、启动 Android 模拟器，或安装 Xcode iOS Simulator 后点击刷新。"},
			},
			Children: []sdui.UINode{
				sdui.Button("empty-rescan", "重新扫描", "primary", "refresh_devices"),
			},
		}
	}

	if dev.State == stateStopped {
		return sdui.UINode{
			ID:   "mirror-screen",
			Kind: sdui.NodeEmptyState,
			Props: map[string]any{
				"title":    fmt.Sprintf("%s 未启动", dev.Name),
				"subtitle": fmt.Sprintf("%s · 点击下方按钮一键启动并自动接入镜像", dev.Runtime),
			},
			Children: []sdui.UINode{
				sdui.Button("boot-selected", "启动模拟器", "primary", "boot_device"),
			},
		}
	}

	if dev.State == stateUnauthorized {
		return sdui.UINode{
			ID:   "mirror-screen",
			Kind: sdui.NodeEmptyState,
			Props: map[string]any{
				"title":    fmt.Sprintf("%s 等待 USB 调试授权", dev.Name),
				"subtitle": "请在手机屏幕上勾选允许 USB 调试，然后点击刷新。",
			},
			Children: []sdui.UINode{
				sdui.Button("unauth-rescan", "重新检查", "primary", "refresh_devices"),
			},
		}
	}

	if dev.State != stateRunning {
		return sdui.UINode{
			ID:   "mirror-screen",
			Kind: sdui.NodeEmptyState,
			Props: map[string]any{
				"title":    fmt.Sprintf("%s 当前离线", dev.Name),
				"subtitle": "请检查数据线连接或重启 adb 后刷新。",
			},
			Children: []sdui.UINode{
				sdui.Button("offline-rescan", "重新扫描", "secondary", "refresh_devices"),
			},
		}
	}

	captionParts := []string{}
	if dev.Platform == platformAndroid {
		captionParts = append(captionParts, "支持点击与滑动操控")
	} else {
		captionParts = append(captionParts, "iOS 实时镜像（纯原生只读）")
	}
	if e.frameW > 0 && e.frameH > 0 {
		captionParts = append(captionParts, fmt.Sprintf("%d×%d", e.frameW, e.frameH))
	}
	if e.lastLatencyMs > 0 {
		captionParts = append(captionParts, fmt.Sprintf("%dms", e.lastLatencyMs))
	}
	if e.lastErr != "" {
		captionParts = append(captionParts, "提示: "+e.lastErr)
	}

	props := map[string]any{
		"fit":        "contain",
		"height":     460,
		"radius":     14,
		"dark_stage": true,
		"rev":        e.frameRev,
		"alt":        sdui.LocalizedText{"en": "Capturing live screen…", "zh-Hans": "正在捕获设备画面…"},
		"caption":    strings.Join(captionParts, " · "),
	}
	actionID := ""
	if dev.Platform == platformAndroid {
		props["interactive"] = true
		actionID = "screen_pointer"
	}
	return sdui.Image("mirror-screen", e.framePath, props, actionID)
}

func (e *mirrorEngine) buildTree() sdui.UINode {
	e.mu.Lock()
	defer e.mu.Unlock()

	dev := e.selectedDeviceLocked()

	// 1. Top Header Bar: device name + platform badge + live status pill + quick buttons.
	headerTitle := "手机镜像"
	platformBadge := "Device"
	platformTone := sdui.ToneNeutral
	if dev != nil {
		headerTitle = dev.Name
		if dev.Platform == platformAndroid {
			platformBadge = "Android"
			platformTone = sdui.ToneSuccess
		} else {
			platformBadge = "iOS"
			platformTone = sdui.ToneAccent
		}
	}

	pauseLabel := "⏸ 暂停"
	if e.paused {
		pauseLabel = "▶ 继续"
	}

	header := sdui.UINode{
		ID:   "mirror-header",
		Kind: sdui.NodeRow,
		Props: map[string]any{
			"gap":     6,
			"justify": "between",
			"align":   "center",
			"wrap":    true,
		},
		Children: []sdui.UINode{
			sdui.Text("mirror-dev-name", headerTitle, 13, false),
			sdui.Badge("mirror-platform-badge", platformBadge, platformTone),
			e.buildStatusPillLocked(dev),
			{ID: "mirror-hdr-spacer", Kind: sdui.NodeSpacer},
			sdui.Button("btn-refresh", "↻ 刷新", "ghost", "refresh_devices"),
		},
	}

	children := []sdui.UINode{
		header,
		e.buildScreenNodeLocked(dev),
	}

	// 2. Contextual Device Control Dock.
	if dev != nil && dev.State == stateRunning {
		if dev.Platform == platformAndroid {
			navRow := sdui.UINode{
				ID:   "android-nav-row",
				Kind: sdui.NodeRow,
				Props: map[string]any{
					"gap":     6,
					"justify": "start",
					"align":   "center",
					"wrap":    true,
				},
				Children: []sdui.UINode{
					sdui.Button("key-back", "◀ 返回", "secondary", "key_back"),
					sdui.Button("key-home", "● 主页", "secondary", "key_home"),
					sdui.Button("key-recents", "▢ 多任务", "secondary", "key_recents"),
					sdui.Button("key-power", "⏻ 电源", "secondary", "key_power"),
					sdui.Button("btn-pause", pauseLabel, "ghost", "toggle_pause"),
					sdui.Button("btn-shot", "截屏", "ghost", "save_screenshot"),
				},
			}
			inputBox := sdui.Column("android-text-box", 6,
				sdui.UINode{
					ID:       "android-text-input",
					Kind:     sdui.NodeInput,
					BindKey:  "input_text",
					ActionID: "send_text",
					Props: map[string]any{
						"placeholder": sdui.LocalizedText{"en": "Type text & press Enter to send to Android…", "zh-Hans": "输入文本并按回车发送到手机…"},
					},
				},
				sdui.Row("android-text-actions", 6, "end", "center",
					sdui.Button("android-text-send", "发送文本", "primary", "send_text"),
				),
			)
			children = append(children, sdui.Inset("android-controls", navRow, inputBox))
		} else if dev.Platform == platformIOS {
			iosRow := sdui.UINode{
				ID:   "ios-ctrl-row",
				Kind: sdui.NodeRow,
				Props: map[string]any{
					"gap":     6,
					"justify": "start",
					"align":   "center",
					"wrap":    true,
				},
				Children: []sdui.UINode{
					sdui.Button("ios-open-app", "打开 Simulator", "secondary", "open_simulator"),
					sdui.Button("btn-pause", pauseLabel, "ghost", "toggle_pause"),
					sdui.Button("ios-shot", "截屏", "ghost", "save_screenshot"),
					sdui.UINode{
						ID:       "ios-shutdown",
						Kind:     sdui.NodeButton,
						ActionID: "shutdown_device",
						Tone:     sdui.ToneDanger,
						Props:    map[string]any{"label": "关闭模拟器", "variant": "danger"},
					},
				},
			}
			urlBox := sdui.Column("ios-url-box", 6,
				sdui.UINode{
					ID:       "ios-url-input",
					Kind:     sdui.NodeInput,
					BindKey:  "open_url",
					ActionID: "open_url",
					Props: map[string]any{
						"placeholder": sdui.LocalizedText{"en": "Open URL / Deep Link in Simulator (Enter)…", "zh-Hans": "在 Simulator 中打开 URL / Deep Link（回车）…"},
					},
				},
				sdui.Row("ios-url-actions", 6, "end", "center",
					sdui.Button("ios-url-go", "打开链接", "primary", "open_url"),
				),
			)
			children = append(children, sdui.Inset("ios-controls", iosRow, urlBox))
		}
	}

	// 3. Device Switcher List (all Android devices, stopped AVDs, and iOS Simulators).
	if len(e.devices) > 0 {
		listNodes := make([]sdui.UINode, 0, len(e.devices))
		for i, d := range e.devices {
			meta := "未启动"
			tone := sdui.ToneNeutral
			switch d.State {
			case stateRunning:
				meta = "运行中"
				tone = sdui.ToneSuccess
			case stateUnauthorized:
				meta = "待授权"
				tone = sdui.ToneWarning
			case stateOffline:
				meta = "离线"
				tone = sdui.ToneDanger
			}
			title := d.Name
			if d.ID == e.selectedID {
				title = "● " + title
			}
			sub := fmt.Sprintf("%s · %s", strings.ToUpper(d.Platform), d.Runtime)
			if d.Kind == "device" || d.Kind == "emulator" {
				sub = fmt.Sprintf("%s · %s", d.Runtime, d.ID)
			}
			listNodes = append(listNodes, sdui.UINode{
				ID:       fmt.Sprintf("dev-item-%d", i),
				Kind:     sdui.NodeListItem,
				ActionID: "select:" + d.ID,
				Tone:     tone,
				Props: map[string]any{
					"title":    title,
					"subtitle": sub,
					"meta":     meta,
				},
			})
		}
		children = append(children, sdui.UINode{
			ID:   "device-switcher",
			Kind: sdui.NodeCollapsible,
			Props: map[string]any{
				"title":        fmt.Sprintf("可用设备与模拟器 (%d)", len(e.devices)),
				"default_open": len(e.devices) > 1 || dev == nil || dev.State != stateRunning,
			},
			Children: listNodes,
		})
	}

	return sdui.Column("device-mirror-root", 10, children...)
}

func (e *mirrorEngine) handleRender(ctx context.Context, _ sdui.ViewRequest) (*sdui.UIResponse, error) {
	e.mu.Lock()
	e.visible = true
	hasDevices := len(e.devices) > 0
	e.mu.Unlock()

	if !hasDevices {
		e.discoverAndSelect(ctx, false)
	}

	// Capture an immediate first frame before starting the background loop so we
	// avoid overlapping two adb/simctl captures on initial open.
	e.mu.Lock()
	dev := e.selectedDeviceLocked()
	needFirst := dev != nil && dev.State == stateRunning && e.framePath == "" && !e.paused
	e.mu.Unlock()
	if needFirst && dev != nil {
		_ = e.captureOnce(ctx, *dev, false)
	}
	e.syncLoopLockedOuter()

	root := e.buildTree()
	return &sdui.UIResponse{Root: &root}, nil
}

func (e *mirrorEngine) handleEvent(ctx context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
	action := strings.TrimSpace(ev.ActionID)

	if action == "__host.visibility" {
		vis, _ := ev.FormValues["visible"].(bool)
		e.mu.Lock()
		e.visible = vis
		e.syncLoopLocked()
		e.mu.Unlock()
		if vis {
			e.pokeCapture()
		}
		return &sdui.UIResponse{}, nil
	}

	if strings.HasPrefix(action, "select:") {
		targetID := strings.TrimPrefix(action, "select:")
		e.mu.Lock()
		if e.loopCancel != nil {
			e.loopCancel()
			e.loopCancel = nil
		}
		e.selectedID = targetID
		e.framePath = ""
		e.frameW = 0
		e.frameH = 0
		e.fps = 0
		e.lastCaptured = time.Time{}
		e.lastErr = ""
		dev := e.selectedDeviceLocked()
		needCap := dev != nil && dev.State == stateRunning && !e.paused
		e.mu.Unlock()

		if needCap && dev != nil {
			_ = e.captureOnce(ctx, *dev, false)
		}
		e.syncLoopLockedOuter()
		root := e.buildTree()
		return &sdui.UIResponse{Root: &root}, nil
	}

	switch action {
	case "refresh_devices":
		e.discoverAndSelect(ctx, false)
		e.mu.Lock()
		dev := e.selectedDeviceLocked()
		needCap := dev != nil && dev.State == stateRunning && !e.paused
		e.mu.Unlock()
		if needCap && dev != nil {
			_ = e.captureOnce(ctx, *dev, false)
		}
		e.syncLoopLockedOuter()
		root := e.buildTree()
		return &sdui.UIResponse{Root: &root}, nil

	case "toggle_pause":
		e.mu.Lock()
		e.paused = !e.paused
		if !e.paused {
			e.lastCaptured = time.Time{}
		}
		e.syncLoopLocked()
		e.mu.Unlock()
		root := e.buildTree()
		return &sdui.UIResponse{Root: &root}, nil

	case "boot_device":
		e.mu.Lock()
		dev := e.selectedDeviceLocked()
		e.mu.Unlock()
		if dev == nil {
			root := e.buildTree()
			return &sdui.UIResponse{Root: &root}, nil
		}
		if err := e.runner.BootDevice(ctx, *dev); err != nil {
			root := e.buildTree()
			return &sdui.UIResponse{
				Root:  &root,
				Toast: &sdui.ToastMessage{Text: fmt.Sprintf("启动失败: %v", err), Tone: sdui.ToneDanger},
			}, nil
		}
		e.discoverAndSelect(ctx, true)
		root := e.buildTree()
		msg := fmt.Sprintf("正在启动 %s，稍后点击刷新或自动接入画面", dev.Name)
		return &sdui.UIResponse{
			Root:  &root,
			Toast: &sdui.ToastMessage{Text: msg, Tone: sdui.ToneSuccess},
		}, nil

	case "shutdown_device":
		e.mu.Lock()
		dev := e.selectedDeviceLocked()
		e.mu.Unlock()
		if dev != nil && dev.Platform == platformIOS {
			if err := e.runner.ShutdownIOS(ctx, dev.ID); err != nil {
				root := e.buildTree()
				return &sdui.UIResponse{
					Root:  &root,
					Toast: &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger},
				}, nil
			}
			e.discoverAndSelect(ctx, true)
		}
		root := e.buildTree()
		return &sdui.UIResponse{
			Root:  &root,
			Toast: &sdui.ToastMessage{Text: "模拟器已关闭", Tone: sdui.ToneNeutral},
		}, nil

	case "open_simulator":
		if err := e.runner.OpenSimulatorApp(ctx); err != nil {
			return &sdui.UIResponse{Toast: &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}}, nil
		}
		return &sdui.UIResponse{}, nil

	case "save_screenshot":
		return e.handleSaveScreenshot(ctx)

	case "screen_pointer":
		return e.handleScreenPointer(ctx, ev.FormValues)

	case "key_back":
		return e.handleAndroidKey(ctx, androidKeyBack)
	case "key_home":
		return e.handleAndroidKey(ctx, androidKeyHome)
	case "key_recents":
		return e.handleAndroidKey(ctx, androidKeyRecents)
	case "key_power":
		return e.handleAndroidKey(ctx, androidKeyPower)

	case "send_text":
		text, _ := ev.FormValues["input_text"].(string)
		text = strings.TrimSpace(text)
		if text == "" {
			return &sdui.UIResponse{}, nil
		}
		e.mu.Lock()
		dev := e.selectedDeviceLocked()
		e.mu.Unlock()
		if dev == nil || dev.Platform != platformAndroid || dev.State != stateRunning {
			return &sdui.UIResponse{}, nil
		}
		if err := e.runner.AndroidInputText(ctx, dev.ID, text); err != nil {
			return &sdui.UIResponse{Toast: &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}}, nil
		}
		e.pokeCapture()
		return &sdui.UIResponse{Toast: &sdui.ToastMessage{Text: "已发送到设备", Tone: sdui.ToneSuccess}}, nil

	case "open_url":
		rawURL, _ := ev.FormValues["open_url"].(string)
		rawURL = strings.TrimSpace(rawURL)
		if rawURL == "" {
			return &sdui.UIResponse{}, nil
		}
		if !strings.Contains(rawURL, "://") {
			rawURL = "https://" + rawURL
		}
		e.mu.Lock()
		dev := e.selectedDeviceLocked()
		e.mu.Unlock()
		if dev == nil || dev.Platform != platformIOS || dev.State != stateRunning {
			return &sdui.UIResponse{}, nil
		}
		if err := e.runner.OpenIOSURL(ctx, dev.ID, rawURL); err != nil {
			return &sdui.UIResponse{Toast: &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}}, nil
		}
		e.pokeCapture()
		return &sdui.UIResponse{Toast: &sdui.ToastMessage{Text: "已在 Simulator 打开链接", Tone: sdui.ToneSuccess}}, nil
	}

	root := e.buildTree()
	return &sdui.UIResponse{Root: &root}, nil
}

func (e *mirrorEngine) handleAndroidKey(ctx context.Context, keycode int) (*sdui.UIResponse, error) {
	e.mu.Lock()
	dev := e.selectedDeviceLocked()
	e.mu.Unlock()
	if dev == nil || dev.Platform != platformAndroid || dev.State != stateRunning {
		return &sdui.UIResponse{}, nil
	}
	if err := e.runner.AndroidKeyEvent(ctx, dev.ID, keycode); err != nil {
		return &sdui.UIResponse{Toast: &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}}, nil
	}
	e.pokeCapture()
	return &sdui.UIResponse{}, nil
}

func (e *mirrorEngine) handleScreenPointer(ctx context.Context, vals map[string]any) (*sdui.UIResponse, error) {
	e.mu.Lock()
	dev := e.selectedDeviceLocked()
	fw, fh := e.frameW, e.frameH
	e.mu.Unlock()
	if dev == nil || dev.Platform != platformAndroid || dev.State != stateRunning {
		return &sdui.UIResponse{}, nil
	}

	// Prefer physical display size from `wm size` (matching `input tap` coordinate space);
	// fall back to captured PNG dimensions when wm size is unavailable.
	devW, devH, _ := e.runner.PhysicalSize(ctx, *dev)
	if devW <= 0 || devH <= 0 {
		devW, devH = fw, fh
	}
	if devW <= 0 || devH <= 0 {
		devW = toInt(vals["image_w"])
		devH = toInt(vals["image_h"])
	}
	if devW <= 0 || devH <= 0 {
		return &sdui.UIResponse{}, nil
	}
	// If the captured screenshot is rotated to landscape while `wm size` reports portrait,
	// swap target dimensions so taps map accurately in landscape too.
	if fw > 0 && fh > 0 && ((fw > fh && devW < devH) || (fh > fw && devH < devW)) {
		devW, devH = devH, devW
	}

	kind, _ := vals["pointer_kind"].(string)
	nx := toFloat(vals["pointer_x"])
	ny := toFloat(vals["pointer_y"])
	px := clampInt(int(math.Round(nx*float64(devW))), 0, devW-1)
	py := clampInt(int(math.Round(ny*float64(devH))), 0, devH-1)

	var err error
	if kind == "swipe" {
		nx2 := toFloat(vals["pointer_x2"])
		ny2 := toFloat(vals["pointer_y2"])
		px2 := clampInt(int(math.Round(nx2*float64(devW))), 0, devW-1)
		py2 := clampInt(int(math.Round(ny2*float64(devH))), 0, devH-1)
		durMs := toInt(vals["pointer_duration_ms"])
		if durMs < 80 {
			durMs = 180
		}
		err = e.runner.AndroidSwipe(ctx, dev.ID, px, py, px2, py2, durMs)
	} else {
		err = e.runner.AndroidTap(ctx, dev.ID, px, py)
	}
	if err != nil {
		return &sdui.UIResponse{Toast: &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}}, nil
	}
	e.pokeCapture()
	return &sdui.UIResponse{}, nil
}

func (e *mirrorEngine) handleSaveScreenshot(ctx context.Context) (*sdui.UIResponse, error) {
	e.mu.Lock()
	dev := e.selectedDeviceLocked()
	e.mu.Unlock()
	if dev == nil || dev.State != stateRunning {
		return &sdui.UIResponse{}, nil
	}
	pngData, _, _, err := e.runner.CapturePNG(ctx, *dev)
	if err != nil {
		return &sdui.UIResponse{Toast: &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}}, nil
	}
	outDir := os.TempDir()
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		desktop := filepath.Join(home, "Desktop")
		if st, err := os.Stat(desktop); err == nil && st.IsDir() {
			outDir = desktop
		}
	}
	safeName := strings.NewReplacer(" ", "_", "/", "_", ":", "_").Replace(dev.Name)
	fileName := fmt.Sprintf("mycode_%s_%s.png", safeName, time.Now().Format("20060102_150405"))
	outPath := filepath.Join(outDir, fileName)
	if err := os.WriteFile(outPath, pngData, 0o644); err != nil {
		return &sdui.UIResponse{Toast: &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}}, nil
	}
	return &sdui.UIResponse{
		Toast:           &sdui.ToastMessage{Text: "截屏已保存: " + fileName, Tone: sdui.ToneSuccess},
		OpenFilePreview: &sdui.FilePreviewTarget{Path: outPath},
	}, nil
}

func toFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case float32:
		return float64(x)
	case int:
		return float64(x)
	case int64:
		return float64(x)
	default:
		return 0
	}
}

func toInt(v any) int {
	switch x := v.(type) {
	case int:
		return x
	case int64:
		return int(x)
	case float64:
		return int(x)
	case float32:
		return int(x)
	default:
		return 0
	}
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func buildServer(in io.Reader, out io.Writer, runner deviceRunner) (*sidecar.Server, *mirrorEngine, error) {
	srv := sidecar.NewServer(in, out)
	eng, err := newMirrorEngine(runner, srv.NotifyUIDelta)
	if err != nil {
		return nil, nil, err
	}
	srv.OnInit(func(_ context.Context, init sidecar.InitParams) error {
		eng.applyConfig(init.Config)
		return nil
	})
	srv.Handle("plugin.config_updated", func(_ context.Context, params json.RawMessage) (any, error) {
		var payload struct {
			Config map[string]any `json:"config"`
		}
		if err := json.Unmarshal(params, &payload); err == nil && payload.Config != nil {
			eng.applyConfig(payload.Config)
		}
		return map[string]any{"ok": true}, nil
	})
	srv.OnShutdown(func() {
		eng.close()
	})
	srv.HandleUI(eng.handleRender, eng.handleEvent)
	return srv, eng, nil
}

func main() {
	srv, eng, err := buildServer(os.Stdin, os.Stdout, newExecDeviceRunner())
	if err != nil {
		fmt.Fprintf(os.Stderr, "device-mirror init error: %v\n", err)
		os.Exit(1)
	}
	defer eng.close()
	if err := srv.Serve(context.Background()); err != nil {
		fmt.Fprintf(os.Stderr, "device-mirror error: %v\n", err)
		os.Exit(1)
	}
}
