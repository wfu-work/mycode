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
	ctrl     *mobileController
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
	iosInteractive := dev.Platform == platformIOS && e.ctrl != nil && (e.ctrl.CurrentToolchain(context.Background()).IDB || e.ctrl.CurrentToolchain(context.Background()).MobileCLI)
	if dev.Platform == platformAndroid || iosInteractive {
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
		"fit":          "contain",
		"height":       472,
		"device_frame": dev.Platform,
		"rev":          e.frameRev,
		"alt":          sdui.LocalizedText{"en": "Capturing live screen…", "zh-Hans": "正在捕获设备画面…"},
		"caption":      strings.Join(captionParts, " · "),
	}
	actionID := ""
	if dev.Platform == platformAndroid || iosInteractive {
		props["interactive"] = true
		actionID = "screen_pointer"
	}
	return sdui.Image("mirror-screen", e.framePath, props, actionID)
}

func (e *mirrorEngine) buildTree() sdui.UINode {
	return e.buildTreeWithOptions(true)
}

func (e *mirrorEngine) buildTreeWithOptions(showWorkbenchCTA bool) sdui.UINode {
	e.mu.Lock()
	defer e.mu.Unlock()

	dev := e.selectedDeviceLocked()

	// 1. Top Header Bar: device name + platform badge + live status pill + quick buttons.
	var headerTitle any = sdui.Bi("手机镜像", "Device Mirror")
	var platformBadge any = sdui.Bi("设备", "Device")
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

	pauseLabel := sdui.Bi("⏸ 暂停", "⏸ Pause")
	if e.paused {
		pauseLabel = sdui.Bi("▶ 继续", "▶ Resume")
	}

	headerChildren := []sdui.UINode{
		sdui.TextL("mirror-dev-name", headerTitle, 13.5, "semibold", false, ""),
		sdui.BadgeL("mirror-platform-badge", platformBadge, platformTone),
		e.buildStatusPillLocked(dev),
		{ID: "mirror-hdr-spacer", Kind: sdui.NodeSpacer},
	}
	if showWorkbenchCTA {
		headerChildren = append(headerChildren, sdui.ButtonL("btn-workbench", sdui.Bi("操控台", "Mobile Use"), "ghost", "open_workbench"))
	}
	headerChildren = append(headerChildren, sdui.ButtonL("btn-refresh", sdui.Bi("↻ 刷新", "↻ Refresh"), "ghost", "refresh_devices"))

	header := sdui.UINode{
		ID:   "mirror-header",
		Kind: sdui.NodeRow,
		Props: map[string]any{
			"gap":     6,
			"justify": "between",
			"align":   "center",
			"wrap":    true,
		},
		Children: headerChildren,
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
					sdui.ButtonL("btn-pause", pauseLabel, "ghost", "toggle_pause"),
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
					sdui.ButtonL("btn-pause", pauseLabel, "ghost", "toggle_pause"),
					sdui.Button("ios-shot", "截屏", "ghost", "save_screenshot"),
					{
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

func (e *mirrorEngine) handleRender(ctx context.Context, req sdui.ViewRequest) (*sdui.UIResponse, error) {
	isSettings := req.Kind == "settings" || strings.HasPrefix(req.ViewID, "settings:")
	isPage := req.Kind == "page" || req.Route == "mobile-use" || strings.HasPrefix(req.ViewID, "page:")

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

	if (isSettings || isPage) && e.ctrl != nil {
		return renderMobileUseView(ctx, req, e, e.ctrl), nil
	}

	root := e.buildTree()
	return &sdui.UIResponse{Root: &root}, nil
}

func (e *mirrorEngine) handleEvent(ctx context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
	action := strings.TrimSpace(ev.ActionID)

	if action == "open_workbench" {
		return &sdui.UIResponse{
			OpenPluginTab: &sdui.PluginTabTarget{PluginID: pluginID, Route: "mobile-use"},
		}, nil
	}

	isSettingsOrPage := strings.HasPrefix(ev.ViewID, "settings:") || strings.HasPrefix(ev.ViewID, "page:") || ev.ViewID == "mobile-use"
	if isSettingsOrPage && e.ctrl != nil {
		if resp, handled, err := e.handleMobileUseEvent(ctx, ev); handled || err != nil {
			return resp, err
		}
		// Mirror controls triggered from Settings/Workbench run the shared mirror action,
		// then re-render the Mobile Use view when a full tree redraw is returned.
		mirrorEv := ev
		mirrorEv.ViewID = "inspector:device"
		resp, err := e.handleEvent(ctx, mirrorEv)
		if err != nil {
			return nil, err
		}
		if resp != nil && resp.Root != nil {
			viewReq := sdui.ViewRequest{ViewID: ev.ViewID, Kind: "page", Route: "mobile-use"}
			if strings.HasPrefix(ev.ViewID, "settings:") {
				viewReq.Kind = "settings"
				viewReq.Route = ""
			}
			full := renderMobileUseView(ctx, viewReq, e, e.ctrl)
			full.Toast = resp.Toast
			full.OpenFilePreview = resp.OpenFilePreview
			return full, nil
		}
		return resp, nil
	}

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

func (e *mirrorEngine) handleMobileUseEvent(ctx context.Context, ev sdui.UIEvent) (*sdui.UIResponse, bool, error) {
	e.ctrl.LoadPersisted(ctx)
	viewReq := sdui.ViewRequest{ViewID: ev.ViewID, Kind: "page", Route: "mobile-use"}
	if strings.HasPrefix(ev.ViewID, "settings:") {
		viewReq.Kind = "settings"
		viewReq.Route = ""
	}
	action := strings.TrimSpace(ev.ActionID)

	switch {
	case action == "toggle_agent_control":
		e.ctrl.mu.RLock()
		cur := e.ctrl.agentControlEnabled
		e.ctrl.mu.RUnlock()
		next := !cur
		if v, ok := ev.FormValues["agent_control_enabled"].(bool); ok {
			next = v
		}
		e.ctrl.SetAgentControlEnabled(next)
		_ = e.ctrl.savePersisted(ctx)
		resp := renderMobileUseView(ctx, viewReq, e, e.ctrl)
		if next {
			resp.Toast = sdui.ToastBi("已恢复 Agent 手机操控", "Agent Mobile Control enabled", sdui.ToneSuccess)
		} else {
			resp.Toast = sdui.ToastBi("已触发全局急停，暂停 Agent 手机操控", "Kill switch active — Agent Mobile Control paused", sdui.ToneWarning)
		}
		return resp, true, nil

	case action == "toggle_auto_allow_apps":
		e.ctrl.mu.RLock()
		cur := e.ctrl.autoAllowApps
		e.ctrl.mu.RUnlock()
		next := !cur
		if v, ok := ev.FormValues["auto_allow_apps"].(bool); ok {
			next = v
		}
		e.ctrl.SetAutoAllowApps(next)
		_ = e.ctrl.savePersisted(ctx)
		return renderMobileUseView(ctx, viewReq, e, e.ctrl), true, nil

	case action == "toggle_unsafe_urls":
		e.ctrl.mu.RLock()
		cur := e.ctrl.allowUnsafeURLs
		e.ctrl.mu.RUnlock()
		next := !cur
		if v, ok := ev.FormValues["allow_unsafe_urls"].(bool); ok {
			next = v
		}
		e.ctrl.SetAllowUnsafeURLs(next)
		_ = e.ctrl.savePersisted(ctx)
		return renderMobileUseView(ctx, viewReq, e, e.ctrl), true, nil

	case action == "toggle_allow_sensitive":
		e.ctrl.mu.RLock()
		cur := e.ctrl.allowSensitiveApps
		e.ctrl.mu.RUnlock()
		next := !cur
		if v, ok := ev.FormValues["allow_sensitive_apps"].(bool); ok {
			next = v
		}
		e.ctrl.SetAllowSensitiveApps(next)
		_ = e.ctrl.savePersisted(ctx)
		return renderMobileUseView(ctx, viewReq, e, e.ctrl), true, nil

	case action == "probe_toolchain":
		e.ctrl.ProbeToolchain(ctx)
		e.discoverAndSelect(ctx, false)
		resp := renderMobileUseView(ctx, viewReq, e, e.ctrl)
		resp.Toast = sdui.ToastBi("已重新探测本地移动端驱动与设备", "Re-probed local mobile toolchain and devices", sdui.ToneAccent)
		return resp, true, nil

	case action == "run_self_test":
		ok, summary := e.ctrl.RunSelfTest(ctx)
		e.discoverAndSelect(ctx, false)
		resp := renderMobileUseView(ctx, viewReq, e, e.ctrl)
		tone := sdui.ToneWarning
		if ok {
			tone = sdui.ToneSuccess
		}
		resp.Toast = &sdui.ToastMessage{Text: summary, Tone: tone}
		return resp, true, nil

	case action == "scan_device_apps":
		_, err := e.ctrl.Execute(ctx, "apps", map[string]any{})
		resp := renderMobileUseView(ctx, viewReq, e, e.ctrl)
		if err != nil {
			resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
		} else {
			resp.Toast = sdui.ToastBi("已扫描当前在线设备应用列表", "Scanned installed apps on active device", sdui.ToneSuccess)
		}
		return resp, true, nil

	case action == "allow_app" || strings.HasPrefix(action, "allow_app:"):
		pkg := strings.TrimPrefix(action, "allow_app:")
		if action == "allow_app" {
			pkg, _ = ev.FormValues["package_name"].(string)
		}
		if _, err := e.ctrl.SetAppPolicy(pkg, appPolicyAllow); err != nil {
			resp := renderMobileUseView(ctx, viewReq, e, e.ctrl)
			resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneWarning}
			return resp, true, nil
		}
		_ = e.ctrl.savePersisted(ctx)
		resp := renderMobileUseView(ctx, viewReq, e, e.ctrl)
		resp.Toast = sdui.ToastBi("已允许控制应用："+strings.TrimSpace(pkg), "Allowed app: "+strings.TrimSpace(pkg), sdui.ToneSuccess)
		return resp, true, nil

	case action == "deny_app" || strings.HasPrefix(action, "deny_app:"):
		pkg := strings.TrimPrefix(action, "deny_app:")
		if action == "deny_app" {
			pkg, _ = ev.FormValues["package_name"].(string)
		}
		if _, err := e.ctrl.SetAppPolicy(pkg, appPolicyDeny); err != nil {
			resp := renderMobileUseView(ctx, viewReq, e, e.ctrl)
			resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneWarning}
			return resp, true, nil
		}
		_ = e.ctrl.savePersisted(ctx)
		resp := renderMobileUseView(ctx, viewReq, e, e.ctrl)
		resp.Toast = sdui.ToastBi("已禁止控制应用："+strings.TrimSpace(pkg), "Denied app: "+strings.TrimSpace(pkg), sdui.ToneWarning)
		return resp, true, nil

	case strings.HasPrefix(action, "revoke_app:"):
		pkg := strings.TrimPrefix(action, "revoke_app:")
		_, _ = e.ctrl.SetAppPolicy(pkg, appPolicyAsk)
		_ = e.ctrl.savePersisted(ctx)
		resp := renderMobileUseView(ctx, viewReq, e, e.ctrl)
		resp.Toast = sdui.ToastBi("已移除应用规则："+pkg, "Removed app rule: "+pkg, sdui.ToneNeutral)
		return resp, true, nil
	}

	return nil, false, nil
}

// runnerOpsAdapter bridges minimal deviceRunner test doubles onto mobileOps so
// existing mirror-only tests continue to work without implementing every op.
type runnerOpsAdapter struct {
	base deviceRunner
}

func (a runnerOpsAdapter) ProbeToolchain(_ context.Context) ToolchainStatus {
	return ToolchainStatus{ADB: true, Simctl: true, Platform: "test"}
}
func (a runnerOpsAdapter) Discover(ctx context.Context) ([]Device, error) {
	return a.base.Discover(ctx)
}
func (a runnerOpsAdapter) CapturePNG(ctx context.Context, dev Device) ([]byte, int, int, error) {
	return a.base.CapturePNG(ctx, dev)
}
func (a runnerOpsAdapter) ScreenSize(ctx context.Context, dev Device) (int, int, float64, error) {
	w, h, err := a.base.PhysicalSize(ctx, dev)
	return w, h, 1.0, err
}
func (a runnerOpsAdapter) DumpUI(_ context.Context, _ Device) (*UIDumpResult, error) {
	return nil, fmt.Errorf("UI dump not supported by test stub")
}
func (a runnerOpsAdapter) Tap(ctx context.Context, dev Device, x, y int) error {
	return a.base.AndroidTap(ctx, dev.ID, x, y)
}
func (a runnerOpsAdapter) DoubleTap(ctx context.Context, dev Device, x, y int) error {
	if err := a.base.AndroidTap(ctx, dev.ID, x, y); err != nil {
		return err
	}
	return a.base.AndroidTap(ctx, dev.ID, x, y)
}
func (a runnerOpsAdapter) LongPress(ctx context.Context, dev Device, x, y, dur int) error {
	return a.base.AndroidSwipe(ctx, dev.ID, x, y, x, y, dur)
}
func (a runnerOpsAdapter) Swipe(ctx context.Context, dev Device, x1, y1, x2, y2, dur int) error {
	return a.base.AndroidSwipe(ctx, dev.ID, x1, y1, x2, y2, dur)
}
func (a runnerOpsAdapter) Drag(ctx context.Context, dev Device, x1, y1, x2, y2, hold int) error {
	return a.base.AndroidSwipe(ctx, dev.ID, x1, y1, x2, y2, 300+hold)
}
func (a runnerOpsAdapter) TypeText(ctx context.Context, dev Device, text string) error {
	return a.base.AndroidInputText(ctx, dev.ID, text)
}
func (a runnerOpsAdapter) FillText(ctx context.Context, dev Device, text string) error {
	return a.base.AndroidInputText(ctx, dev.ID, text)
}
func (a runnerOpsAdapter) PressButton(ctx context.Context, dev Device, button string) error {
	code, ok := androidButtonKeycodes[strings.ToUpper(strings.TrimSpace(button))]
	if !ok {
		return fmt.Errorf("unsupported button %q", button)
	}
	return a.base.AndroidKeyEvent(ctx, dev.ID, code)
}
func (a runnerOpsAdapter) ListApps(_ context.Context, _ Device) ([]InstalledApp, error) {
	return nil, nil
}
func (a runnerOpsAdapter) GetForegroundApp(_ context.Context, _ Device) (ForegroundApp, error) {
	return ForegroundApp{}, nil
}
func (a runnerOpsAdapter) LaunchApp(_ context.Context, _ Device, _ string, _ string, _ []string) error {
	return nil
}
func (a runnerOpsAdapter) TerminateApp(_ context.Context, _ Device, _ string) error { return nil }
func (a runnerOpsAdapter) ClearAppData(_ context.Context, _ Device, _ string) error { return nil }
func (a runnerOpsAdapter) InstallApp(_ context.Context, _ Device, _ string) error   { return nil }
func (a runnerOpsAdapter) UninstallApp(_ context.Context, _ Device, _ string) error { return nil }
func (a runnerOpsAdapter) OpenURL(ctx context.Context, dev Device, rawURL string) error {
	return a.base.OpenIOSURL(ctx, dev.ID, rawURL)
}
func (a runnerOpsAdapter) GetOrientation(_ context.Context, _ Device) (string, error) {
	return "portrait", nil
}
func (a runnerOpsAdapter) SetOrientation(_ context.Context, _ Device, _ string) error { return nil }
func (a runnerOpsAdapter) GetLogs(_ context.Context, _ Device, _ int, _ []string) ([]string, error) {
	return nil, nil
}

func buildServer(in io.Reader, out io.Writer, runner deviceRunner) (*sidecar.Server, *mirrorEngine, error) {
	srv := sidecar.NewServer(in, out)
	eng, err := newMirrorEngine(runner, srv.NotifyUIDelta)
	if err != nil {
		return nil, nil, err
	}
	var ops mobileOps
	if mo, ok := eng.runner.(mobileOps); ok {
		ops = mo
	} else {
		ops = runnerOpsAdapter{base: eng.runner}
	}
	ctrl := newMobileController(ops, func(_ string) {
		eng.pokeCapture()
	})
	ctrl.AttachKV(srv.Host())
	eng.ctrl = ctrl

	srv.OnInit(func(ctx context.Context, init sidecar.InitParams) error {
		eng.applyConfig(init.Config)
		ctrl.LoadPersisted(ctx)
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

	for _, action := range []string{
		"status", "devices", "screen_size", "elements", "screenshot",
		"tap", "double_tap", "long_press", "swipe", "drag",
		"type", "fill", "button",
		"apps", "foreground_app", "launch_app", "terminate_app", "clear_app_data", "install_app", "uninstall_app",
		"open_url", "orientation", "logs", "batch",
	} {
		act := action
		srv.Handle("mobile."+act, func(ctx context.Context, params json.RawMessage) (any, error) {
			var p map[string]any
			if len(params) > 0 {
				_ = json.Unmarshal(params, &p)
			}
			return ctrl.Execute(ctx, act, p)
		})
	}

	srv.Handle("mobile.policy.set", func(ctx context.Context, params json.RawMessage) (any, error) {
		var p struct {
			PackageName string    `json:"package_name"`
			App         string    `json:"app"`
			Policy      appPolicy `json:"policy"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: err.Error()}
		}
		target := firstNonEmptyStr(p.PackageName, p.App)
		norm, err := ctrl.SetAppPolicy(target, p.Policy)
		if err != nil {
			return nil, err
		}
		_ = ctrl.savePersisted(ctx)
		return map[string]any{"package_name": norm, "policy": p.Policy}, nil
	})

	srv.Handle("mobile.policy.list", func(_ context.Context, _ json.RawMessage) (any, error) {
		return map[string]any{"policies": ctrl.ListPolicies()}, nil
	})

	srv.Handle("mobile.settings.set", func(ctx context.Context, params json.RawMessage) (any, error) {
		var p struct {
			AgentControlEnabled *bool  `json:"agent_control_enabled,omitempty"`
			AutoAllowApps       *bool  `json:"auto_allow_apps,omitempty"`
			AllowSensitiveApps  *bool  `json:"allow_sensitive_apps,omitempty"`
			AllowUnsafeURLs     *bool  `json:"allow_unsafe_urls,omitempty"`
			RevokeApp           string `json:"revoke_app,omitempty"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: err.Error()}
		}
		if p.AgentControlEnabled != nil {
			ctrl.SetAgentControlEnabled(*p.AgentControlEnabled)
		}
		if p.AutoAllowApps != nil {
			ctrl.SetAutoAllowApps(*p.AutoAllowApps)
		}
		if p.AllowSensitiveApps != nil {
			ctrl.SetAllowSensitiveApps(*p.AllowSensitiveApps)
		}
		if p.AllowUnsafeURLs != nil {
			ctrl.SetAllowUnsafeURLs(*p.AllowUnsafeURLs)
		}
		if strings.TrimSpace(p.RevokeApp) != "" {
			_, _ = ctrl.SetAppPolicy(p.RevokeApp, appPolicyAsk)
		}
		_ = ctrl.savePersisted(ctx)
		return ctrl.Execute(ctx, "status", nil)
	})

	srv.Handle("mobile.self_test", func(ctx context.Context, _ json.RawMessage) (any, error) {
		ok, summary := ctrl.RunSelfTest(ctx)
		return map[string]any{"ok": ok, "summary": summary}, nil
	})

	srv.HandleComposerCommand(func(_ context.Context, req sidecar.ComposerCommandInvokeRequest) (*sidecar.ComposerCommandInvokeResponse, error) {
		if req.Name != "mobile" && req.Name != "device" {
			return &sidecar.ComposerCommandInvokeResponse{Handled: false}, nil
		}
		return &sidecar.ComposerCommandInvokeResponse{
			Handled:       true,
			OpenPluginTab: &sdui.PluginTabTarget{PluginID: pluginID, Route: "mobile-use"},
			Toast:         sdui.ToastBi("已打开手机操控工作台", "Opened Mobile Use workbench", sdui.ToneAccent),
		}, nil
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
