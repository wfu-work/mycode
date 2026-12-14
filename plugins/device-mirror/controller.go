package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	pluginID            = "mycode-device-mirror"
	kvCollection        = "mobile_use"
	kvSettingsKey       = "settings_v1"
	maxBatchSteps       = 25
	maxBatchDelayMs     = 10000
	maxTypeTextLength   = 4096
	defaultShotMaxSize  = 1024
	defaultSwipeDistPx  = 400
	defaultLongPressMs  = 500
	maxAuditEntries     = 80
	maxScreenshotB64Cap = 3 * 1024 * 1024
)

type appPolicy string

const (
	appPolicyAllow appPolicy = "allow"
	appPolicyDeny  appPolicy = "deny"
	appPolicyAsk   appPolicy = "ask"
)

// sensitiveMobileApps are hard-blocked unless allow_sensitive_apps=true AND explicitly allowlisted.
var sensitiveMobileApps = map[string]bool{
	"com.android.settings":                   true,
	"com.android.vending":                    true, // Google Play Store
	"com.android.packageinstaller":           true,
	"com.google.android.packageinstaller":    true,
	"com.google.android.apps.walletnfcrel":   true, // Google Wallet
	"com.google.android.apps.authenticator2": true,
	"com.apple.preferences":                  true, // iOS Settings
	"com.apple.passbook":                     true, // Apple Wallet
	"com.apple.appstore":                     true,
	"com.apple.passwords":                    true,
	"com.1password.1password":                true,
	"com.agilebits.onepassword-ios":          true,
	"com.x8bit.bitwarden":                    true,
	"com.eg.android.alipaygphone":            true, // Alipay
	"com.alipay.iphoneclient":                true,
	"com.tencent.mm":                         true, // WeChat (payments/auth)
	"com.tencent.xin":                        true,
}

type mobileAuditEntry struct {
	Timestamp time.Time `json:"timestamp"`
	Action    string    `json:"action"`
	Device    string    `json:"device,omitempty"`
	Target    string    `json:"target,omitempty"`
	Status    string    `json:"status"`
	Detail    string    `json:"detail,omitempty"`
}

type persistedMobileSettings struct {
	AgentControlEnabled bool                 `json:"agent_control_enabled"`
	AutoAllowApps       bool                 `json:"auto_allow_apps"`
	AllowSensitiveApps  bool                 `json:"allow_sensitive_apps"`
	AllowUnsafeURLs     bool                 `json:"allow_unsafe_urls"`
	Policies            map[string]appPolicy `json:"policies,omitempty"`
}

type kvBackend interface {
	KVGet(ctx context.Context, collection, key string) ([]byte, int64, bool, error)
	KVPut(ctx context.Context, collection, key string, value []byte, expectedVer *int64, ttlSeconds int64) (int64, error)
}

type mobileController struct {
	mu                  sync.RWMutex
	ops                 mobileOps
	kv                  kvBackend
	kvLoaded            bool
	agentControlEnabled bool
	autoAllowApps       bool
	allowSensitiveApps  bool
	allowUnsafeURLs     bool
	policies            map[string]appPolicy
	refCache            map[string]map[string]ScreenElement // deviceID -> "@e5" -> element
	cachedApps          []InstalledApp
	cachedAppsDevice    string
	audit               []mobileAuditEntry
	lastToolchain       ToolchainStatus
	hasProbedTools      bool
	lastSelfTest        string
	lastSelfTestOK      bool
	lastSelfTestAt      time.Time
	nowFn               func() time.Time
	onDeviceMutated     func(deviceID string)
}

func newMobileController(ops mobileOps, onMutated func(string)) *mobileController {
	return &mobileController{
		ops:                 ops,
		agentControlEnabled: true,
		autoAllowApps:       true,
		policies:            make(map[string]appPolicy),
		refCache:            make(map[string]map[string]ScreenElement),
		nowFn:               time.Now,
		onDeviceMutated:     onMutated,
	}
}

func (c *mobileController) AttachKV(kv kvBackend) {
	c.mu.Lock()
	c.kv = kv
	c.mu.Unlock()
}

func (c *mobileController) LoadPersisted(ctx context.Context) {
	c.mu.Lock()
	if c.kvLoaded || c.kv == nil {
		c.mu.Unlock()
		return
	}
	kv := c.kv
	c.kvLoaded = true
	c.mu.Unlock()

	kvCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	raw, _, found, err := kv.KVGet(kvCtx, kvCollection, kvSettingsKey)
	if err != nil || !found || len(raw) == 0 {
		return
	}
	var st persistedMobileSettings
	if json.Unmarshal(raw, &st) != nil {
		return
	}
	c.mu.Lock()
	c.agentControlEnabled = st.AgentControlEnabled
	c.autoAllowApps = st.AutoAllowApps
	c.allowSensitiveApps = st.AllowSensitiveApps
	c.allowUnsafeURLs = st.AllowUnsafeURLs
	if st.Policies != nil {
		c.policies = make(map[string]appPolicy, len(st.Policies))
		for k, v := range st.Policies {
			if nk := normalizePkgKey(k); nk != "" && (v == appPolicyAllow || v == appPolicyDeny) {
				c.policies[nk] = v
			}
		}
	}
	c.mu.Unlock()
}

func (c *mobileController) savePersisted(ctx context.Context) error {
	c.mu.RLock()
	kv := c.kv
	if kv == nil {
		c.mu.RUnlock()
		return nil
	}
	st := persistedMobileSettings{
		AgentControlEnabled: c.agentControlEnabled,
		AutoAllowApps:       c.autoAllowApps,
		AllowSensitiveApps:  c.allowSensitiveApps,
		AllowUnsafeURLs:     c.allowUnsafeURLs,
		Policies:            make(map[string]appPolicy, len(c.policies)),
	}
	for k, v := range c.policies {
		st.Policies[k] = v
	}
	c.mu.RUnlock()

	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	kvCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_, err = kv.KVPut(kvCtx, kvCollection, kvSettingsKey, raw, nil, 0)
	return err
}

func normalizePkgKey(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

func isSensitiveMobileApp(pkg string) bool {
	return sensitiveMobileApps[normalizePkgKey(pkg)]
}

func (c *mobileController) SetAgentControlEnabled(v bool) {
	c.mu.Lock()
	c.agentControlEnabled = v
	c.mu.Unlock()
}

func (c *mobileController) SetAutoAllowApps(v bool) {
	c.mu.Lock()
	c.autoAllowApps = v
	c.mu.Unlock()
}

func (c *mobileController) SetAllowSensitiveApps(v bool) {
	c.mu.Lock()
	c.allowSensitiveApps = v
	c.mu.Unlock()
}

func (c *mobileController) SetAllowUnsafeURLs(v bool) {
	c.mu.Lock()
	c.allowUnsafeURLs = v
	c.mu.Unlock()
}

func (c *mobileController) SetAppPolicy(pkg string, pol appPolicy) (string, error) {
	norm := normalizePkgKey(pkg)
	if norm == "" {
		return "", errors.New("package name or bundle id is required")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.policies == nil {
		c.policies = make(map[string]appPolicy)
	}
	switch pol {
	case appPolicyAllow, appPolicyDeny:
		c.policies[norm] = pol
	case appPolicyAsk, "":
		delete(c.policies, norm)
	default:
		return "", fmt.Errorf("invalid policy %q (want allow, deny, or ask)", pol)
	}
	return norm, nil
}

func (c *mobileController) ListPolicies() map[string]appPolicy {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make(map[string]appPolicy, len(c.policies))
	for k, v := range c.policies {
		out[k] = v
	}
	return out
}

func (c *mobileController) recordAudit(action, device, target, status, detail string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := mobileAuditEntry{
		Timestamp: c.nowFn().UTC(),
		Action:    action,
		Device:    device,
		Target:    target,
		Status:    status,
		Detail:    detail,
	}
	c.audit = append(c.audit, entry)
	if len(c.audit) > maxAuditEntries {
		c.audit = c.audit[len(c.audit)-maxAuditEntries:]
	}
}

func (c *mobileController) recentAudit(limit int) []mobileAuditEntry {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if limit <= 0 || limit > len(c.audit) {
		limit = len(c.audit)
	}
	out := make([]mobileAuditEntry, 0, limit)
	for i := len(c.audit) - 1; i >= len(c.audit)-limit; i-- {
		out = append(out, c.audit[i])
	}
	return out
}

func (c *mobileController) ProbeToolchain(ctx context.Context) ToolchainStatus {
	st := ToolchainStatus{Platform: "unknown"}
	if c.ops != nil {
		st = c.ops.ProbeToolchain(ctx)
	}
	c.mu.Lock()
	c.lastToolchain = st
	c.hasProbedTools = true
	c.mu.Unlock()
	return st
}

func (c *mobileController) CurrentToolchain(ctx context.Context) ToolchainStatus {
	c.mu.RLock()
	if c.hasProbedTools {
		st := c.lastToolchain
		c.mu.RUnlock()
		return st
	}
	c.mu.RUnlock()
	return c.ProbeToolchain(ctx)
}

func (c *mobileController) checkEnabled() error {
	c.mu.RLock()
	enabled := c.agentControlEnabled
	c.mu.RUnlock()
	if !enabled {
		return errors.New("mobile_control_paused: agent mobile control is paused via kill switch; resume it in Settings -> Mobile Use or the Device panel")
	}
	return nil
}

func (c *mobileController) checkAppAccess(pkg string) error {
	norm := normalizePkgKey(pkg)
	if norm == "" {
		return nil
	}
	c.mu.RLock()
	pol, hasPol := c.policies[norm]
	autoAllow := c.autoAllowApps
	allowSensitive := c.allowSensitiveApps
	c.mu.RUnlock()

	if hasPol && pol == appPolicyDeny {
		return fmt.Errorf("app_denied: mobile control for %q is explicitly denied by policy", pkg)
	}
	if isSensitiveMobileApp(norm) {
		if !allowSensitive || !hasPol || pol != appPolicyAllow {
			return fmt.Errorf("sensitive_app_blocked: %q is a protected sensitive app; enable sensitive app override and allowlist it explicitly in Settings -> Mobile Use", pkg)
		}
		return nil
	}
	if hasPol && pol == appPolicyAllow {
		return nil
	}
	if autoAllow {
		return nil
	}
	return fmt.Errorf("app_approval_required: %q is not allowlisted; add it to allowed apps or enable auto-allow in Settings -> Mobile Use", pkg)
}

func (c *mobileController) checkURLAllowed(rawURL string) (string, error) {
	u := strings.TrimSpace(rawURL)
	if u == "" {
		return "", errors.New("url is required")
	}
	idx := strings.Index(u, ":")
	if idx <= 0 {
		return "", fmt.Errorf("invalid url %q: missing scheme", rawURL)
	}
	scheme := strings.ToLower(u[:idx])
	normalized := scheme + u[idx:]
	c.mu.RLock()
	allowUnsafe := c.allowUnsafeURLs
	c.mu.RUnlock()
	if !allowUnsafe && scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("unsafe_url_scheme: only http:// and https:// URLs are allowed by default (got %s://); enable unsafe URL schemes in Settings -> Mobile Use to open deep links", scheme)
	}
	return normalized, nil
}

func (c *mobileController) resolveDevice(ctx context.Context, deviceID string) (Device, error) {
	if c.ops == nil {
		return Device{}, errors.New("mobile device driver is unavailable")
	}
	devs, err := c.ops.Discover(ctx)
	if err != nil {
		return Device{}, err
	}
	wanted := strings.TrimSpace(deviceID)
	if wanted == "" {
		for _, d := range devs {
			if d.State == stateRunning {
				return d, nil
			}
		}
		return Device{}, errors.New("no online mobile device, emulator, or simulator found; connect a device or boot a simulator first")
	}
	for _, d := range devs {
		if d.ID == wanted {
			if d.State != stateRunning {
				return Device{}, fmt.Errorf("device %q (%s) is %s, not running", d.ID, d.Name, d.State)
			}
			return d, nil
		}
	}
	return Device{}, fmt.Errorf("device %q not found; call mobile_list_devices to inspect available devices", wanted)
}

func (c *mobileController) cacheElements(deviceID string, elements []ScreenElement) {
	m := make(map[string]ScreenElement, len(elements))
	for _, el := range elements {
		if el.Ref != "" {
			m[el.Ref] = el
		}
	}
	c.mu.Lock()
	c.refCache[deviceID] = m
	c.mu.Unlock()
}

func (c *mobileController) resolvePoint(deviceID, ref string, hasXY bool, x, y int) (int, int, string, error) {
	ref = strings.TrimSpace(ref)
	if ref != "" {
		if !strings.HasPrefix(ref, "@") {
			ref = "@" + ref
		}
		c.mu.RLock()
		el, ok := c.refCache[deviceID][ref]
		c.mu.RUnlock()
		if !ok {
			return 0, 0, "", fmt.Errorf("unknown element ref %q for device %s; call mobile_list_elements first to refresh refs", ref, deviceID)
		}
		cx, cy := el.Rect.Center()
		return cx, cy, ref, nil
	}
	if !hasXY {
		return 0, 0, "", errors.New("either ref or both x and y coordinates must be provided")
	}
	if x < 0 || y < 0 {
		return 0, 0, "", fmt.Errorf("coordinates must be non-negative (got %d,%d)", x, y)
	}
	return x, y, fmt.Sprintf("%d,%d", x, y), nil
}

func (c *mobileController) notifyMutated(deviceID string) {
	if c.onDeviceMutated != nil {
		c.onDeviceMutated(deviceID)
	}
}

func (c *mobileController) RunSelfTest(ctx context.Context) (bool, string) {
	tc := c.ProbeToolchain(ctx)
	devs, err := c.ops.Discover(ctx)
	var running int
	for _, d := range devs {
		if d.State == stateRunning {
			running++
		}
	}
	ok := err == nil && (tc.ADB || tc.Simctl)
	var summary string
	if err != nil {
		summary = fmt.Sprintf("Device scan error: %v", err)
	} else if !tc.ADB && !tc.Simctl {
		summary = "Neither adb nor xcrun simctl detected on PATH"
	} else {
		var drivers []string
		if tc.ADB {
			drivers = append(drivers, "adb")
		}
		if tc.Simctl {
			drivers = append(drivers, "simctl")
		}
		if tc.IDB {
			drivers = append(drivers, "idb")
		}
		if tc.MobileCLI {
			drivers = append(drivers, "mobilecli")
		}
		summary = fmt.Sprintf("Drivers ready (%s) · %d online / %d total device(s)", strings.Join(drivers, ", "), running, len(devs))
	}

	c.mu.Lock()
	c.lastSelfTest = summary
	c.lastSelfTestOK = ok
	c.lastSelfTestAt = c.nowFn().UTC()
	c.mu.Unlock()
	status := "ok"
	if !ok {
		status = "warn"
	}
	c.recordAudit("self_test", "", "", status, summary)
	return ok, summary
}

// Execute dispatches one `mobile.<action>` RPC call with full guardrails,
// coordinate/ref resolution, live mirror synchronization, and audit logging.
func (c *mobileController) Execute(ctx context.Context, action string, params map[string]any) (any, error) {
	c.LoadPersisted(ctx)
	if params == nil {
		params = map[string]any{}
	}
	act := strings.TrimSpace(action)
	devID := strParam(params, "device")

	switch act {
	case "status":
		tc := c.CurrentToolchain(ctx)
		devs, _ := c.ops.Discover(ctx)
		c.mu.RLock()
		res := map[string]any{
			"agent_control_enabled": c.agentControlEnabled,
			"auto_allow_apps":       c.autoAllowApps,
			"allow_sensitive_apps":  c.allowSensitiveApps,
			"allow_unsafe_urls":     c.allowUnsafeURLs,
			"toolchain":             tc,
			"devices":               devs,
			"policy_count":          len(c.policies),
		}
		c.mu.RUnlock()
		return res, nil

	case "devices":
		devs, err := c.ops.Discover(ctx)
		if err != nil {
			c.recordAudit(act, "", "", "error", err.Error())
			return nil, err
		}
		includeOffline := boolParam(params, "include_offline", false)
		out := make([]map[string]any, 0, len(devs))
		for _, d := range devs {
			if !includeOffline && d.State != stateRunning {
				continue
			}
			out = append(out, map[string]any{
				"id":       d.ID,
				"name":     d.Name,
				"platform": d.Platform,
				"kind":     d.Kind,
				"runtime":  d.Runtime,
				"state":    d.State,
			})
		}
		c.recordAudit(act, "", "", "ok", fmt.Sprintf("%d device(s)", len(out)))
		return map[string]any{"devices": out, "total": len(devs)}, nil

	case "screen_size":
		dev, err := c.resolveDevice(ctx, devID)
		if err != nil {
			return nil, err
		}
		w, h, sc, err := c.ops.ScreenSize(ctx, dev)
		if err != nil {
			c.recordAudit(act, dev.ID, "", "error", err.Error())
			return nil, err
		}
		return map[string]any{
			"device": dev.ID,
			"width":  w,
			"height": h,
			"scale":  sc,
		}, nil

	case "elements":
		dev, err := c.resolveDevice(ctx, devID)
		if err != nil {
			return nil, err
		}
		dump, err := c.ops.DumpUI(ctx, dev)
		if err != nil {
			c.recordAudit(act, dev.ID, "", "error", err.Error())
			return nil, err
		}
		c.cacheElements(dev.ID, dump.Elements)
		format := strings.ToLower(firstNonEmptyStr(strParam(params, "format"), "text"))
		c.recordAudit(act, dev.ID, format, "ok", fmt.Sprintf("%d elements (%s)", len(dump.Elements), dump.Backend))
		switch format {
		case "raw":
			return map[string]any{
				"device":  dev.ID,
				"format":  "raw",
				"backend": dump.Backend,
				"raw":     dump.Raw,
			}, nil
		case "json":
			return map[string]any{
				"device":   dev.ID,
				"format":   "json",
				"backend":  dump.Backend,
				"count":    len(dump.Elements),
				"elements": dump.Elements,
			}, nil
		default:
			return map[string]any{
				"device":  dev.ID,
				"format":  "text",
				"backend": dump.Backend,
				"count":   len(dump.Elements),
				"text":    formatElementsText(dump.Elements),
			}, nil
		}

	case "screenshot":
		dev, err := c.resolveDevice(ctx, devID)
		if err != nil {
			return nil, err
		}
		rawPNG, _, _, err := c.ops.CapturePNG(ctx, dev)
		if err != nil {
			c.recordAudit(act, dev.ID, "", "error", err.Error())
			return nil, err
		}
		screenW, screenH, _, _ := c.ops.ScreenSize(ctx, dev)
		opts := ScreenshotProcessOptions{
			Format:  firstNonEmptyStr(strParam(params, "format"), "jpeg"),
			Quality: intParam(params, "quality", 75),
			MaxSize: intParam(params, "max_size", 0),
			Scale:   floatParam(params, "scale", 0),
		}
		if opts.MaxSize <= 0 && opts.Scale <= 0 {
			opts.MaxSize = defaultShotMaxSize
		}
		if clipMap, ok := params["clip"].(map[string]any); ok {
			opts.Clip = &ClipRegion{
				X:      intParam(clipMap, "x", 0),
				Y:      intParam(clipMap, "y", 0),
				Width:  intParam(clipMap, "width", 0),
				Height: intParam(clipMap, "height", 0),
			}
		}
		shot, err := processScreenshot(rawPNG, screenW, screenH, opts)
		if err != nil {
			c.recordAudit(act, dev.ID, "", "error", err.Error())
			return nil, err
		}
		b64 := base64.StdEncoding.EncodeToString(shot.Data)
		if len(b64) > maxScreenshotB64Cap {
			return nil, fmt.Errorf("screenshot payload too large (%d bytes); specify a smaller max_size or clip region", len(b64))
		}
		c.recordAudit(act, dev.ID, shot.MIMEType, "ok", fmt.Sprintf("%dx%d", shot.Width, shot.Height))
		return map[string]any{
			"device":             dev.ID,
			"mime_type":          shot.MIMEType,
			"data_base64":        b64,
			"width":              shot.Width,
			"height":             shot.Height,
			"screen_width":       shot.ScreenWidth,
			"screen_height":      shot.ScreenHeight,
			"coordinate_mapping": shot.CoordinateMapping,
		}, nil

	case "tap":
		if err := c.checkEnabled(); err != nil {
			c.recordAudit(act, devID, "", "blocked", err.Error())
			return nil, err
		}
		dev, err := c.resolveDevice(ctx, devID)
		if err != nil {
			return nil, err
		}
		x, hasX := optIntParam(params, "x")
		y, hasY := optIntParam(params, "y")
		px, py, label, err := c.resolvePoint(dev.ID, strParam(params, "ref"), hasX && hasY, x, y)
		if err != nil {
			return nil, err
		}
		if err := c.ops.Tap(ctx, dev, px, py); err != nil {
			c.recordAudit(act, dev.ID, label, "error", err.Error())
			return nil, err
		}
		c.notifyMutated(dev.ID)
		c.recordAudit(act, dev.ID, label, "ok", fmt.Sprintf("tap %d,%d", px, py))
		return map[string]any{"ok": true, "device": dev.ID, "target": label, "x": px, "y": py}, nil

	case "double_tap":
		if err := c.checkEnabled(); err != nil {
			c.recordAudit(act, devID, "", "blocked", err.Error())
			return nil, err
		}
		dev, err := c.resolveDevice(ctx, devID)
		if err != nil {
			return nil, err
		}
		x, hasX := optIntParam(params, "x")
		y, hasY := optIntParam(params, "y")
		px, py, label, err := c.resolvePoint(dev.ID, strParam(params, "ref"), hasX && hasY, x, y)
		if err != nil {
			return nil, err
		}
		if err := c.ops.DoubleTap(ctx, dev, px, py); err != nil {
			c.recordAudit(act, dev.ID, label, "error", err.Error())
			return nil, err
		}
		c.notifyMutated(dev.ID)
		c.recordAudit(act, dev.ID, label, "ok", fmt.Sprintf("double_tap %d,%d", px, py))
		return map[string]any{"ok": true, "device": dev.ID, "target": label, "x": px, "y": py}, nil

	case "long_press":
		if err := c.checkEnabled(); err != nil {
			c.recordAudit(act, devID, "", "blocked", err.Error())
			return nil, err
		}
		dev, err := c.resolveDevice(ctx, devID)
		if err != nil {
			return nil, err
		}
		x, hasX := optIntParam(params, "x")
		y, hasY := optIntParam(params, "y")
		px, py, label, err := c.resolvePoint(dev.ID, strParam(params, "ref"), hasX && hasY, x, y)
		if err != nil {
			return nil, err
		}
		dur := intParam(params, "duration_ms", intParam(params, "duration", defaultLongPressMs))
		if dur <= 0 || dur > 10000 {
			dur = defaultLongPressMs
		}
		if err := c.ops.LongPress(ctx, dev, px, py, dur); err != nil {
			c.recordAudit(act, dev.ID, label, "error", err.Error())
			return nil, err
		}
		c.notifyMutated(dev.ID)
		c.recordAudit(act, dev.ID, label, "ok", fmt.Sprintf("long_press %d,%d (%dms)", px, py, dur))
		return map[string]any{"ok": true, "device": dev.ID, "target": label, "x": px, "y": py, "duration_ms": dur}, nil

	case "swipe":
		if err := c.checkEnabled(); err != nil {
			c.recordAudit(act, devID, "", "blocked", err.Error())
			return nil, err
		}
		dev, err := c.resolveDevice(ctx, devID)
		if err != nil {
			return nil, err
		}
		x1, hasX1 := optIntParam(params, "x1")
		y1, hasY1 := optIntParam(params, "y1")
		x2, hasX2 := optIntParam(params, "x2")
		y2, hasY2 := optIntParam(params, "y2")
		dur := intParam(params, "duration_ms", 250)
		dir := strings.ToLower(strParam(params, "direction"))

		if hasX1 && hasY1 && hasX2 && hasY2 {
			// Explicit point-to-point swipe.
		} else {
			if dir != "up" && dir != "down" && dir != "left" && dir != "right" {
				return nil, errors.New("provide direction (up/down/left/right) or explicit x1,y1,x2,y2 coordinates")
			}
			sx, hasSX := optIntParam(params, "x")
			sy, hasSY := optIntParam(params, "y")
			if hasSX != hasSY {
				return nil, errors.New("provide both x and y, or neither to swipe from screen center")
			}
			dist := intParam(params, "distance", 0)
			w, h, _, _ := c.ops.ScreenSize(ctx, dev)
			if w <= 0 || h <= 0 {
				w, h = 1080, 1920
			}
			if dist <= 0 {
				dist = defaultSwipeDistPx
				if dev.Platform == platformAndroid {
					if dir == "up" || dir == "down" {
						dist = int(math.Round(float64(h) * 0.35))
					} else {
						dist = int(math.Round(float64(w) * 0.35))
					}
				}
			}
			if hasSX && hasSY {
				x1, y1 = sx, sy
				x2, y2 = sx, sy
				switch dir {
				case "up":
					y2 = maxInt(0, sy-dist)
				case "down":
					y2 = minInt(h-1, sy+dist)
				case "left":
					x2 = maxInt(0, sx-dist)
				case "right":
					x2 = minInt(w-1, sx+dist)
				}
			} else {
				cx, cy := w/2, h/2
				x1, y1, x2, y2 = cx, cy, cx, cy
				half := dist / 2
				switch dir {
				case "up":
					y1, y2 = minInt(h-1, cy+half), maxInt(0, cy-half)
				case "down":
					y1, y2 = maxInt(0, cy-half), minInt(h-1, cy+half)
				case "left":
					x1, x2 = minInt(w-1, cx+half), maxInt(0, cx-half)
				case "right":
					x1, x2 = maxInt(0, cx-half), minInt(w-1, cx+half)
				}
			}
		}
		if err := c.ops.Swipe(ctx, dev, x1, y1, x2, y2, dur); err != nil {
			c.recordAudit(act, dev.ID, dir, "error", err.Error())
			return nil, err
		}
		c.notifyMutated(dev.ID)
		c.recordAudit(act, dev.ID, firstNonEmptyStr(dir, "coords"), "ok", fmt.Sprintf("%d,%d -> %d,%d", x1, y1, x2, y2))
		return map[string]any{"ok": true, "device": dev.ID, "from": [2]int{x1, y1}, "to": [2]int{x2, y2}}, nil

	case "drag":
		if err := c.checkEnabled(); err != nil {
			c.recordAudit(act, devID, "", "blocked", err.Error())
			return nil, err
		}
		dev, err := c.resolveDevice(ctx, devID)
		if err != nil {
			return nil, err
		}
		x1, hasX1 := optIntParam(params, "x1")
		y1, hasY1 := optIntParam(params, "y1")
		fx, fy, fromLbl, err := c.resolvePoint(dev.ID, strParam(params, "from_ref"), hasX1 && hasY1, x1, y1)
		if err != nil {
			return nil, fmt.Errorf("drag start: %w", err)
		}
		x2, hasX2 := optIntParam(params, "x2")
		y2, hasY2 := optIntParam(params, "y2")
		tx, ty, toLbl, err := c.resolvePoint(dev.ID, strParam(params, "to_ref"), hasX2 && hasY2, x2, y2)
		if err != nil {
			return nil, fmt.Errorf("drag end: %w", err)
		}
		hold := intParam(params, "hold_ms", intParam(params, "hold", 0))
		if hold < 0 || hold > 10000 {
			hold = 0
		}
		if err := c.ops.Drag(ctx, dev, fx, fy, tx, ty, hold); err != nil {
			c.recordAudit(act, dev.ID, fromLbl+"->"+toLbl, "error", err.Error())
			return nil, err
		}
		c.notifyMutated(dev.ID)
		c.recordAudit(act, dev.ID, fromLbl+"->"+toLbl, "ok", fmt.Sprintf("drag %d,%d -> %d,%d", fx, fy, tx, ty))
		return map[string]any{"ok": true, "device": dev.ID, "from": fromLbl, "to": toLbl}, nil

	case "type":
		if err := c.checkEnabled(); err != nil {
			c.recordAudit(act, devID, "", "blocked", err.Error())
			return nil, err
		}
		dev, err := c.resolveDevice(ctx, devID)
		if err != nil {
			return nil, err
		}
		text := strParam(params, "text")
		if len(text) > maxTypeTextLength {
			return nil, fmt.Errorf("text exceeds maximum length %d", maxTypeTextLength)
		}
		if err := c.ops.TypeText(ctx, dev, text); err != nil {
			c.recordAudit(act, dev.ID, "", "error", err.Error())
			return nil, err
		}
		if boolParam(params, "submit", false) {
			if err := c.ops.PressButton(ctx, dev, "ENTER"); err != nil {
				c.recordAudit(act, dev.ID, "ENTER", "error", err.Error())
				return nil, err
			}
		}
		c.notifyMutated(dev.ID)
		c.recordAudit(act, dev.ID, "", "ok", fmt.Sprintf("typed %d chars", len(text)))
		return map[string]any{"ok": true, "device": dev.ID, "length": len(text)}, nil

	case "fill":
		if err := c.checkEnabled(); err != nil {
			c.recordAudit(act, devID, "", "blocked", err.Error())
			return nil, err
		}
		dev, err := c.resolveDevice(ctx, devID)
		if err != nil {
			return nil, err
		}
		text := strParam(params, "text")
		if len(text) > maxTypeTextLength {
			return nil, fmt.Errorf("text exceeds maximum length %d", maxTypeTextLength)
		}
		if err := c.ops.FillText(ctx, dev, text); err != nil {
			c.recordAudit(act, dev.ID, "", "error", err.Error())
			return nil, err
		}
		c.notifyMutated(dev.ID)
		c.recordAudit(act, dev.ID, "", "ok", fmt.Sprintf("filled %d chars", len(text)))
		return map[string]any{"ok": true, "device": dev.ID, "length": len(text)}, nil

	case "button":
		if err := c.checkEnabled(); err != nil {
			c.recordAudit(act, devID, "", "blocked", err.Error())
			return nil, err
		}
		dev, err := c.resolveDevice(ctx, devID)
		if err != nil {
			return nil, err
		}
		btn := strings.ToUpper(strParam(params, "button"))
		if btn == "" {
			return nil, errors.New("button is required")
		}
		if err := c.ops.PressButton(ctx, dev, btn); err != nil {
			c.recordAudit(act, dev.ID, btn, "error", err.Error())
			return nil, err
		}
		c.notifyMutated(dev.ID)
		c.recordAudit(act, dev.ID, btn, "ok", "button pressed")
		return map[string]any{"ok": true, "device": dev.ID, "button": btn}, nil

	case "apps":
		dev, err := c.resolveDevice(ctx, devID)
		if err != nil {
			return nil, err
		}
		apps, err := c.ops.ListApps(ctx, dev)
		if err != nil {
			c.recordAudit(act, dev.ID, "", "error", err.Error())
			return nil, err
		}
		c.mu.Lock()
		c.cachedApps = append([]InstalledApp(nil), apps...)
		c.cachedAppsDevice = dev.ID
		c.mu.Unlock()
		c.recordAudit(act, dev.ID, "", "ok", fmt.Sprintf("%d apps", len(apps)))
		return map[string]any{"device": dev.ID, "apps": apps}, nil

	case "foreground_app":
		dev, err := c.resolveDevice(ctx, devID)
		if err != nil {
			return nil, err
		}
		fg, err := c.ops.GetForegroundApp(ctx, dev)
		if err != nil {
			c.recordAudit(act, dev.ID, "", "error", err.Error())
			return nil, err
		}
		return map[string]any{
			"device":       dev.ID,
			"package_name": fg.PackageName,
			"app_name":     fg.AppName,
			"activity":     fg.Activity,
		}, nil

	case "launch_app":
		if err := c.checkEnabled(); err != nil {
			c.recordAudit(act, devID, "", "blocked", err.Error())
			return nil, err
		}
		pkg := firstNonEmptyStr(strParam(params, "package_name"), strParam(params, "packageName"))
		if err := c.checkAppAccess(pkg); err != nil {
			c.recordAudit(act, devID, pkg, "blocked", err.Error())
			return nil, err
		}
		dev, err := c.resolveDevice(ctx, devID)
		if err != nil {
			return nil, err
		}
		locale := strParam(params, "locale")
		launchArgs := strSliceParam(params, "arguments")
		if err := c.ops.LaunchApp(ctx, dev, pkg, locale, launchArgs); err != nil {
			c.recordAudit(act, dev.ID, pkg, "error", err.Error())
			return nil, err
		}
		c.notifyMutated(dev.ID)
		c.recordAudit(act, dev.ID, pkg, "ok", "launched")
		return map[string]any{"ok": true, "device": dev.ID, "package_name": pkg}, nil

	case "terminate_app":
		if err := c.checkEnabled(); err != nil {
			c.recordAudit(act, devID, "", "blocked", err.Error())
			return nil, err
		}
		pkg := firstNonEmptyStr(strParam(params, "package_name"), strParam(params, "packageName"))
		if err := c.checkAppAccess(pkg); err != nil {
			c.recordAudit(act, devID, pkg, "blocked", err.Error())
			return nil, err
		}
		dev, err := c.resolveDevice(ctx, devID)
		if err != nil {
			return nil, err
		}
		if err := c.ops.TerminateApp(ctx, dev, pkg); err != nil {
			c.recordAudit(act, dev.ID, pkg, "error", err.Error())
			return nil, err
		}
		c.notifyMutated(dev.ID)
		c.recordAudit(act, dev.ID, pkg, "ok", "terminated")
		return map[string]any{"ok": true, "device": dev.ID, "package_name": pkg}, nil

	case "clear_app_data":
		if err := c.checkEnabled(); err != nil {
			c.recordAudit(act, devID, "", "blocked", err.Error())
			return nil, err
		}
		pkg := firstNonEmptyStr(strParam(params, "package_name"), strParam(params, "packageName"))
		if err := c.checkAppAccess(pkg); err != nil {
			c.recordAudit(act, devID, pkg, "blocked", err.Error())
			return nil, err
		}
		dev, err := c.resolveDevice(ctx, devID)
		if err != nil {
			return nil, err
		}
		if err := c.ops.ClearAppData(ctx, dev, pkg); err != nil {
			c.recordAudit(act, dev.ID, pkg, "error", err.Error())
			return nil, err
		}
		c.notifyMutated(dev.ID)
		c.recordAudit(act, dev.ID, pkg, "ok", "cleared data")
		return map[string]any{"ok": true, "device": dev.ID, "package_name": pkg}, nil

	case "install_app":
		if err := c.checkEnabled(); err != nil {
			c.recordAudit(act, devID, "", "blocked", err.Error())
			return nil, err
		}
		appPath := strParam(params, "path")
		if appPath == "" {
			return nil, errors.New("path is required")
		}
		dev, err := c.resolveDevice(ctx, devID)
		if err != nil {
			return nil, err
		}
		if err := c.ops.InstallApp(ctx, dev, appPath); err != nil {
			c.recordAudit(act, dev.ID, appPath, "error", err.Error())
			return nil, err
		}
		c.recordAudit(act, dev.ID, appPath, "ok", "installed")
		return map[string]any{"ok": true, "device": dev.ID, "path": appPath}, nil

	case "uninstall_app":
		if err := c.checkEnabled(); err != nil {
			c.recordAudit(act, devID, "", "blocked", err.Error())
			return nil, err
		}
		pkg := firstNonEmptyStr(strParam(params, "package_name"), strParam(params, "packageName"))
		if err := c.checkAppAccess(pkg); err != nil {
			c.recordAudit(act, devID, pkg, "blocked", err.Error())
			return nil, err
		}
		dev, err := c.resolveDevice(ctx, devID)
		if err != nil {
			return nil, err
		}
		if err := c.ops.UninstallApp(ctx, dev, pkg); err != nil {
			c.recordAudit(act, dev.ID, pkg, "error", err.Error())
			return nil, err
		}
		c.recordAudit(act, dev.ID, pkg, "ok", "uninstalled")
		return map[string]any{"ok": true, "device": dev.ID, "package_name": pkg}, nil

	case "open_url":
		if err := c.checkEnabled(); err != nil {
			c.recordAudit(act, devID, "", "blocked", err.Error())
			return nil, err
		}
		normURL, err := c.checkURLAllowed(strParam(params, "url"))
		if err != nil {
			c.recordAudit(act, devID, strParam(params, "url"), "blocked", err.Error())
			return nil, err
		}
		dev, err := c.resolveDevice(ctx, devID)
		if err != nil {
			return nil, err
		}
		if err := c.ops.OpenURL(ctx, dev, normURL); err != nil {
			c.recordAudit(act, dev.ID, normURL, "error", err.Error())
			return nil, err
		}
		c.notifyMutated(dev.ID)
		c.recordAudit(act, dev.ID, normURL, "ok", "opened url")
		return map[string]any{"ok": true, "device": dev.ID, "url": normURL}, nil

	case "orientation":
		dev, err := c.resolveDevice(ctx, devID)
		if err != nil {
			return nil, err
		}
		desired := strings.ToLower(strParam(params, "orientation"))
		if desired == "" {
			cur, err := c.ops.GetOrientation(ctx, dev)
			if err != nil {
				return nil, err
			}
			return map[string]any{"device": dev.ID, "orientation": cur}, nil
		}
		if err := c.checkEnabled(); err != nil {
			c.recordAudit(act, devID, desired, "blocked", err.Error())
			return nil, err
		}
		if err := c.ops.SetOrientation(ctx, dev, desired); err != nil {
			c.recordAudit(act, dev.ID, desired, "error", err.Error())
			return nil, err
		}
		c.notifyMutated(dev.ID)
		c.recordAudit(act, dev.ID, desired, "ok", "set orientation")
		return map[string]any{"ok": true, "device": dev.ID, "orientation": desired}, nil

	case "logs":
		dev, err := c.resolveDevice(ctx, devID)
		if err != nil {
			return nil, err
		}
		limit := intParam(params, "limit", 100)
		filters := strSliceParam(params, "filter")
		lines, err := c.ops.GetLogs(ctx, dev, limit, filters)
		if err != nil {
			c.recordAudit(act, dev.ID, "", "error", err.Error())
			return nil, err
		}
		c.recordAudit(act, dev.ID, "", "ok", fmt.Sprintf("%d lines", len(lines)))
		return map[string]any{
			"device": dev.ID,
			"count":  len(lines),
			"logs":   strings.Join(lines, "\n"),
		}, nil

	case "batch":
		if err := c.checkEnabled(); err != nil {
			c.recordAudit(act, devID, "", "blocked", err.Error())
			return nil, err
		}
		return c.executeBatch(ctx, devID, params)

	default:
		return nil, fmt.Errorf("unknown mobile action %q", act)
	}
}

func (c *mobileController) executeBatch(ctx context.Context, defaultDevice string, params map[string]any) (any, error) {
	rawSteps, ok := params["steps"].([]any)
	if !ok || len(rawSteps) == 0 {
		return nil, errors.New("steps array is required and must not be empty")
	}
	if len(rawSteps) > maxBatchSteps {
		return nil, fmt.Errorf("batch exceeds maximum %d steps", maxBatchSteps)
	}
	stopOnError := boolParam(params, "stop_on_error", true)
	listEnd := boolParam(params, "list_elements_at_end", false)

	results := make([]map[string]any, 0, len(rawSteps))
	for i, item := range rawSteps {
		stepMap, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("step %d must be an object", i+1)
		}
		stepAction := strings.TrimSpace(firstNonEmptyStr(strParam(stepMap, "action"), strParam(stepMap, "name")))
		stepAction = strings.TrimPrefix(stepAction, "mobile.")
		stepAction = normalizeBatchStepAction(stepAction)
		if stepAction == "" || stepAction == "batch" {
			return nil, fmt.Errorf("step %d has invalid or nested action %q", i+1, stepAction)
		}
		stepArgs, _ := stepMap["arguments"].(map[string]any)
		if stepArgs == nil {
			stepArgs, _ = stepMap["params"].(map[string]any)
		}
		if stepArgs == nil {
			stepArgs = map[string]any{}
		}
		merged := make(map[string]any, len(stepArgs)+1)
		for k, v := range stepArgs {
			merged[k] = v
		}
		if strParam(merged, "device") == "" && defaultDevice != "" {
			merged["device"] = defaultDevice
		}

		if stepAction == "delay" {
			ms := intParam(merged, "milliseconds", intParam(merged, "ms", 0))
			if ms < 1 || ms > maxBatchDelayMs {
				errMsg := fmt.Sprintf("delay milliseconds must be 1..%d", maxBatchDelayMs)
				results = append(results, map[string]any{"step": i + 1, "action": "delay", "ok": false, "error": errMsg})
				if stopOnError {
					break
				}
				continue
			}
			t := time.NewTimer(time.Duration(ms) * time.Millisecond)
			select {
			case <-ctx.Done():
				t.Stop()
				return nil, ctx.Err()
			case <-t.C:
			}
			results = append(results, map[string]any{"step": i + 1, "action": "delay", "ok": true, "waited_ms": ms})
			continue
		}

		res, err := c.Execute(ctx, stepAction, merged)
		if err != nil {
			results = append(results, map[string]any{"step": i + 1, "action": stepAction, "ok": false, "error": err.Error()})
			if stopOnError {
				break
			}
			continue
		}
		results = append(results, map[string]any{"step": i + 1, "action": stepAction, "ok": true, "result": res})
	}

	out := map[string]any{
		"device":  defaultDevice,
		"steps":   results,
		"success": true,
	}
	for _, r := range results {
		if okVal, _ := r["ok"].(bool); !okVal {
			out["success"] = false
			break
		}
	}
	if listEnd {
		if els, err := c.Execute(ctx, "elements", map[string]any{"device": defaultDevice, "format": "text"}); err == nil {
			out["elements"] = els
		} else {
			out["elements_error"] = err.Error()
		}
	}
	return out, nil
}

// normalizeBatchStepAction accepts both short names ("tap", "type") and MCP tool names ("mobile_tap", "mobile_type_text").
func normalizeBatchStepAction(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "mobile_tap":
		return "tap"
	case "mobile_double_tap":
		return "double_tap"
	case "mobile_long_press":
		return "long_press"
	case "mobile_swipe":
		return "swipe"
	case "mobile_drag":
		return "drag"
	case "mobile_type_text":
		return "type"
	case "mobile_fill_text":
		return "fill"
	case "mobile_press_button":
		return "button"
	case "mobile_list_elements":
		return "elements"
	case "mobile_take_screenshot":
		return "screenshot"
	case "mobile_launch_app":
		return "launch_app"
	case "mobile_terminate_app":
		return "terminate_app"
	case "mobile_clear_app_data":
		return "clear_app_data"
	case "mobile_open_url":
		return "open_url"
	case "mobile_orientation":
		return "orientation"
	case "mobile_get_logs":
		return "logs"
	case "mobile_batch_commands":
		return "batch"
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

func sortedPolicyKeys(m map[string]appPolicy) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func strParam(m map[string]any, key string) string {
	if s, ok := m[key].(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

func boolParam(m map[string]any, key string, def bool) bool {
	if b, ok := m[key].(bool); ok {
		return b
	}
	return def
}

func intParam(m map[string]any, key string, def int) int {
	if v, ok := optIntParam(m, key); ok {
		return v
	}
	return def
}

func optIntParam(m map[string]any, key string) (int, bool) {
	v, exists := m[key]
	if !exists || v == nil {
		return 0, false
	}
	switch x := v.(type) {
	case int:
		return x, true
	case int64:
		return int(x), true
	case float64:
		return int(math.Round(x)), true
	case float32:
		return int(math.Round(float64(x))), true
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return int(i), true
		}
		if f, err := x.Float64(); err == nil {
			return int(math.Round(f)), true
		}
	}
	return 0, false
}

func floatParam(m map[string]any, key string, def float64) float64 {
	v, exists := m[key]
	if !exists || v == nil {
		return def
	}
	switch x := v.(type) {
	case float64:
		return x
	case float32:
		return float64(x)
	case int:
		return float64(x)
	case int64:
		return float64(x)
	}
	return def
}

func strSliceParam(m map[string]any, key string) []string {
	switch raw := m[key].(type) {
	case []string:
		return raw
	case []any:
		out := make([]string, 0, len(raw))
		for _, item := range raw {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	}
	return nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
