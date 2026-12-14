package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	pluginID          = "mycode-computer-use-macos"
	kvCollection      = "computer_use"
	kvSettingsKey     = "settings_v1"
	appCacheTTL       = 15 * time.Second
	maxBatchSteps     = 25
	maxScreenCoord    = 16384
	maxTypeTextLength = 4096
	maxWaitMillis     = 10000
	maxScreenshotB64  = 2 * 1024 * 1024 // 2 MiB guard for inline preview
)

const (
	sysPrefsAccessibilityURL   = "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility"
	sysPrefsScreenRecordingURL = "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture"
)

type appPolicy string

const (
	appPolicyAllow appPolicy = "allow"
	appPolicyDeny  appPolicy = "deny"
	appPolicyAsk   appPolicy = "ask"
)

// sensitiveAppKeys are hard-blocked unless allow_sensitive_apps=true AND explicitly allowlisted.
var sensitiveAppKeys = map[string]bool{
	"keychain access":             true,
	"钥匙串访问":                       true,
	"com.apple.keychainaccess":    true,
	"1password":                   true,
	"com.1password.1password":     true,
	"com.agilebits.onepassword7":  true,
	"bitwarden":                   true,
	"com.bitwarden.desktop":       true,
	"system settings":             true,
	"system preferences":          true,
	"系统设置":                        true,
	"系统偏好设置":                      true,
	"com.apple.systempreferences": true,
	"terminal":                    true,
	"终端":                          true,
	"com.apple.terminal":          true,
	"iterm":                       true,
	"iterm2":                      true,
	"com.googlecode.iterm2":       true,
	"warp":                        true,
	"dev.warp.warp-stable":        true,
	"ghostty":                     true,
	"com.mitchellh.ghostty":       true,
	"securityagent":               true,
}

var allowedKeyModifiers = map[string]string{
	"cmd":     "command down",
	"command": "command down",
	"shift":   "shift down",
	"alt":     "option down",
	"option":  "option down",
	"ctrl":    "control down",
	"control": "control down",
}

// PermissionStatus reports live macOS Accessibility & Screen Recording TCC grants.
type PermissionStatus struct {
	Supported       bool      `json:"supported"`
	Accessibility   bool      `json:"accessibility"`
	ScreenRecording bool      `json:"screen_recording"`
	CheckedAt       time.Time `json:"checked_at,omitempty"`
	Note            string    `json:"note,omitempty"`
}

func (p PermissionStatus) Ready() bool {
	return p.Supported && p.Accessibility && p.ScreenRecording
}

// AppApprovalRequiredError signals that an application must be granted permission first.
type AppApprovalRequiredError struct {
	App string `json:"app"`
}

func (e *AppApprovalRequiredError) Error() string {
	return fmt.Sprintf("app_approval_required: desktop control for app %q requires explicit per-app authorization", e.App)
}

// RunningApp describes one discovered macOS desktop application.
type RunningApp struct {
	Name        string `json:"name"`
	BundleID    string `json:"bundle_id,omitempty"`
	PID         int    `json:"pid,omitempty"`
	Frontmost   bool   `json:"frontmost,omitempty"`
	WindowTitle string `json:"window_title,omitempty"`
}

// DesktopStep represents one operation in a batched `computer.steps` call.
type DesktopStep struct {
	Action string         `json:"action"`
	Params map[string]any `json:"params,omitempty"`
}

type desktopAuditEntry struct {
	Timestamp time.Time `json:"timestamp"`
	Action    string    `json:"action"`
	App       string    `json:"app,omitempty"`
	Status    string    `json:"status"`
	Detail    string    `json:"detail,omitempty"`
}

type persistedSettings struct {
	Enabled            bool                 `json:"enabled"`
	AutoAllowApps      bool                 `json:"auto_allow_apps"`
	AllowSensitiveApps bool                 `json:"allow_sensitive_apps"`
	Policies           map[string]appPolicy `json:"policies,omitempty"`
}

type kvBackend interface {
	KVGet(ctx context.Context, collection, key string) ([]byte, int64, bool, error)
	KVPut(ctx context.Context, collection, key string, value []byte, expectedVer *int64, ttlSeconds int64) (int64, error)
}

// commandRunner abstracts osascript/open/screencapture invocation for zero-CGO execution and deterministic tests.
type commandRunner func(ctx context.Context, name string, args ...string) ([]byte, error)

func defaultRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	return cmd.CombinedOutput()
}

type computerController struct {
	mu                 sync.RWMutex
	kv                 kvBackend
	kvLoaded           bool
	enabled            bool
	autoAllowApps      bool
	allowSensitiveApps bool
	policies           map[string]appPolicy
	cachedApps         []RunningApp
	cacheAt            time.Time
	audit              []desktopAuditEntry
	platform           string
	nowFn              func() time.Time
	runCmd             commandRunner
	permProbe          func(requestScreen bool) PermissionStatus

	lastPerms          PermissionStatus
	hasCheckedPerms    bool
	lastSelfTest       string
	lastSelfTestOK     bool
	lastSelfTestAt     time.Time
	lastScreenshotData string
}

func newComputerController() *computerController {
	return &computerController{
		enabled:   true,
		policies:  make(map[string]appPolicy),
		platform:  runtime.GOOS,
		nowFn:     time.Now,
		runCmd:    defaultRunner,
		permProbe: probeMacOSPermissions,
	}
}

func (c *computerController) AttachKV(kv kvBackend) {
	c.mu.Lock()
	c.kv = kv
	c.mu.Unlock()
}

func (c *computerController) LoadPersisted(ctx context.Context) {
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
	var st persistedSettings
	if json.Unmarshal(raw, &st) != nil {
		return
	}
	c.mu.Lock()
	c.enabled = st.Enabled
	c.autoAllowApps = st.AutoAllowApps
	c.allowSensitiveApps = st.AllowSensitiveApps
	if st.Policies != nil {
		c.policies = make(map[string]appPolicy, len(st.Policies))
		for k, v := range st.Policies {
			if nk := normalizeAppKey(k); nk != "" && (v == appPolicyAllow || v == appPolicyDeny) {
				c.policies[nk] = v
			}
		}
	}
	c.mu.Unlock()
}

func (c *computerController) savePersisted(ctx context.Context) error {
	c.mu.RLock()
	kv := c.kv
	if kv == nil {
		c.mu.RUnlock()
		return nil
	}
	st := persistedSettings{
		Enabled:            c.enabled,
		AutoAllowApps:      c.autoAllowApps,
		AllowSensitiveApps: c.allowSensitiveApps,
		Policies:           make(map[string]appPolicy, len(c.policies)),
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

// applyConfig imports legacy config_schema values (when present) before KV overrides.
func (c *computerController) applyConfig(raw map[string]any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if raw == nil {
		return
	}
	if b, ok := raw["enabled"].(bool); ok {
		c.enabled = b
	}
	if b, ok := raw["auto_allow_apps"].(bool); ok {
		c.autoAllowApps = b
	}
	if b, ok := raw["allow_sensitive_apps"].(bool); ok {
		c.allowSensitiveApps = b
	}
	if v, ok := raw["allowed_apps"].(string); ok {
		for _, item := range strings.Split(v, ",") {
			if k := normalizeAppKey(item); k != "" {
				c.policies[k] = appPolicyAllow
			}
		}
	}
	if v, ok := raw["denied_apps"].(string); ok {
		for _, item := range strings.Split(v, ",") {
			if k := normalizeAppKey(item); k != "" {
				c.policies[k] = appPolicyDeny
			}
		}
	}
}

func normalizeAppKey(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

func isSensitiveApp(name, bundleID string) bool {
	return sensitiveAppKeys[normalizeAppKey(name)] || sensitiveAppKeys[normalizeAppKey(bundleID)]
}

func (c *computerController) now() time.Time {
	if c.nowFn != nil {
		return c.nowFn()
	}
	return time.Now()
}

func (c *computerController) SetEnabled(on bool) {
	c.mu.Lock()
	c.enabled = on
	c.mu.Unlock()
}

func (c *computerController) SetAutoAllowApps(on bool) {
	c.mu.Lock()
	c.autoAllowApps = on
	c.mu.Unlock()
}

func (c *computerController) SetAllowSensitiveApps(on bool) {
	c.mu.Lock()
	c.allowSensitiveApps = on
	c.mu.Unlock()
}

func (c *computerController) CheckPermissions(requestScreen bool) PermissionStatus {
	c.mu.RLock()
	plat := c.platform
	probe := c.permProbe
	c.mu.RUnlock()

	var st PermissionStatus
	if plat != "darwin" {
		st = PermissionStatus{
			Supported: false,
			CheckedAt: c.now().UTC(),
			Note:      fmt.Sprintf("Computer Use is currently supported on macOS only (current: %s).", plat),
		}
	} else if probe != nil {
		st = probe(requestScreen)
		if st.CheckedAt.IsZero() {
			st.CheckedAt = c.now().UTC()
		}
	}

	c.mu.Lock()
	c.lastPerms = st
	c.hasCheckedPerms = true
	c.mu.Unlock()
	return st
}

func (c *computerController) CurrentPermissions() PermissionStatus {
	c.mu.RLock()
	checked := c.hasCheckedPerms
	last := c.lastPerms
	c.mu.RUnlock()
	if checked {
		return last
	}
	return c.CheckPermissions(false)
}

func (c *computerController) OpenSystemSettings(ctx context.Context, pane string) error {
	if err := c.requireDarwin(); err != nil {
		return err
	}
	var targetURL string
	requestScreen := false
	switch strings.ToLower(strings.TrimSpace(pane)) {
	case "accessibility", "ax":
		targetURL = sysPrefsAccessibilityURL
	case "screen", "screen_recording", "screencapture":
		targetURL = sysPrefsScreenRecordingURL
		requestScreen = true
	default:
		return fmt.Errorf("unsupported system settings pane %q", pane)
	}
	if requestScreen {
		// Register MyCode in macOS Screen Recording list so the user can toggle it immediately.
		c.CheckPermissions(true)
	}
	c.mu.RLock()
	run := c.runCmd
	c.mu.RUnlock()
	if out, err := run(ctx, "open", targetURL); err != nil {
		return fmt.Errorf("open System Settings failed: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	c.recordAudit("permissions.open", pane, "ok", targetURL)
	return nil
}

func (c *computerController) SetAppPolicy(appName string, pol appPolicy) (string, error) {
	key := normalizeAppKey(appName)
	if key == "" {
		return "", errors.New("app name or bundle_id is required")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if pol == appPolicyAllow && sensitiveAppKeys[key] && !c.allowSensitiveApps {
		return "", fmt.Errorf("sensitive_app_blocked: %q cannot be authorized while allow_sensitive_apps is disabled", appName)
	}
	if pol == appPolicyAsk {
		delete(c.policies, key)
	} else {
		c.policies[key] = pol
	}
	return key, nil
}

func (c *computerController) ListPolicies() map[string]appPolicy {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make(map[string]appPolicy, len(c.policies))
	for k, v := range c.policies {
		out[k] = v
	}
	return out
}

func (c *computerController) CachedApps() []RunningApp {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return append([]RunningApp(nil), c.cachedApps...)
}

func (c *computerController) ClearAudit() {
	c.mu.Lock()
	c.audit = nil
	c.mu.Unlock()
}

// AuthorizeApp enforces kill-switch, sensitive-app guardrails, explicit deny,
// per-app allowlist, and auto-allow for non-sensitive desktop apps.
func (c *computerController) AuthorizeApp(appName, bundleID string) error {
	c.mu.RLock()
	enabled := c.enabled
	autoAllow := c.autoAllowApps
	allowSensitive := c.allowSensitiveApps
	nameKey := normalizeAppKey(appName)
	bundleKey := normalizeAppKey(bundleID)
	polName, okName := c.policies[nameKey]
	polBundle, okBundle := c.policies[bundleKey]
	c.mu.RUnlock()

	if !enabled {
		return errors.New("kill_switch_active: desktop control actions are paused")
	}
	if nameKey == "" && bundleKey == "" {
		return errors.New("target app is required")
	}
	isSensitive := sensitiveAppKeys[nameKey] || sensitiveAppKeys[bundleKey]
	if isSensitive {
		if !allowSensitive {
			return fmt.Errorf("sensitive_app_blocked: %q is protected by sensitive-app guardrail", firstNonEmpty(appName, bundleID))
		}
		// Sensitive apps NEVER inherit autoAllowApps — they require explicit allowlist entry.
		if (okName && polName == appPolicyDeny) || (okBundle && polBundle == appPolicyDeny) {
			return fmt.Errorf("app_denied: %q is explicitly denied", firstNonEmpty(appName, bundleID))
		}
		if (okName && polName == appPolicyAllow) || (okBundle && polBundle == appPolicyAllow) {
			return nil
		}
		return &AppApprovalRequiredError{App: firstNonEmpty(appName, bundleID)}
	}
	if (okName && polName == appPolicyDeny) || (okBundle && polBundle == appPolicyDeny) {
		return fmt.Errorf("app_denied: %q is explicitly denied", firstNonEmpty(appName, bundleID))
	}
	if (okName && polName == appPolicyAllow) || (okBundle && polBundle == appPolicyAllow) {
		return nil
	}
	if autoAllow {
		return nil
	}
	return &AppApprovalRequiredError{App: firstNonEmpty(appName, bundleID)}
}

func (c *computerController) requireDarwin() error {
	if c.platform != "darwin" {
		return fmt.Errorf("computer-use-macos requires macOS (current platform: %s)", c.platform)
	}
	return nil
}

// ListApps queries running foreground macOS apps using a 15-second TTL cache.
func (c *computerController) ListApps(ctx context.Context, forceRefresh bool) ([]RunningApp, bool, error) {
	if err := c.requireDarwin(); err != nil {
		return nil, false, err
	}
	now := c.now()
	c.mu.RLock()
	if !forceRefresh && len(c.cachedApps) > 0 && now.Sub(c.cacheAt) < appCacheTTL {
		cp := append([]RunningApp(nil), c.cachedApps...)
		c.mu.RUnlock()
		return cp, true, nil
	}
	run := c.runCmd
	c.mu.RUnlock()

	const listAppsJXA = `
const se = Application("System Events");
const procs = se.applicationProcesses.whose({ backgroundOnly: false })();
const out = procs.map(p => {
  let title = "";
  try { if (p.windows.length > 0) title = String(p.windows[0].name() || ""); } catch (e) {}
  return {
    name: String(p.name() || ""),
    bundle_id: String(p.bundleIdentifier() || ""),
    pid: Number(p.unixId() || 0),
    frontmost: Boolean(p.frontmost()),
    window_title: title
  };
});
JSON.stringify(out);
`
	raw, err := run(ctx, "osascript", "-l", "JavaScript", "-e", listAppsJXA)
	if err != nil {
		return nil, false, fmt.Errorf("list apps failed: %v (%s)", err, strings.TrimSpace(string(raw)))
	}
	var apps []RunningApp
	if err := json.Unmarshal(raw, &apps); err != nil {
		return nil, false, fmt.Errorf("parse apps JSON: %w", err)
	}
	sort.SliceStable(apps, func(i, j int) bool {
		if apps[i].Frontmost != apps[j].Frontmost {
			return apps[i].Frontmost
		}
		return strings.ToLower(apps[i].Name) < strings.ToLower(apps[j].Name)
	})
	c.mu.Lock()
	c.cachedApps = apps
	c.cacheAt = now
	c.mu.Unlock()
	return append([]RunningApp(nil), apps...), false, nil
}

func (c *computerController) ResolveApp(ctx context.Context, target string) (RunningApp, error) {
	apps, _, err := c.ListApps(ctx, false)
	if err != nil {
		return RunningApp{}, err
	}
	norm := normalizeAppKey(target)
	for _, a := range apps {
		if norm == "" && a.Frontmost {
			return a, nil
		}
		if normalizeAppKey(a.Name) == norm || normalizeAppKey(a.BundleID) == norm {
			return a, nil
		}
	}
	if norm != "" {
		return RunningApp{Name: strings.TrimSpace(target)}, nil
	}
	return RunningApp{}, errors.New("no active frontmost app found")
}

// CaptureScreenshot takes a silent PNG screenshot via macOS `screencapture` (zero-CGO).
func (c *computerController) CaptureScreenshot(ctx context.Context, params map[string]any) (map[string]any, error) {
	if err := c.requireDarwin(); err != nil {
		return nil, err
	}
	c.mu.RLock()
	enabled := c.enabled
	run := c.runCmd
	c.mu.RUnlock()
	if !enabled {
		return nil, errors.New("kill_switch_active: desktop control actions are paused")
	}

	tmp, err := os.CreateTemp("", "mycode-computer-shot-*.png")
	if err != nil {
		return nil, fmt.Errorf("create screenshot temp file: %w", err)
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	defer func() { _ = os.Remove(tmpPath) }()

	args := []string{"-x", "-t", "png"}
	if winID := numParam(params, "window_id"); winID > 0 {
		args = append(args, "-l", fmt.Sprintf("%d", winID))
	} else if reg, ok := params["region"].(map[string]any); ok {
		rx, ry := numParam(reg, "x"), numParam(reg, "y")
		rw, rh := numParam(reg, "width"), numParam(reg, "height")
		if rw > 0 && rh > 0 && rx >= 0 && ry >= 0 && rw <= maxScreenCoord && rh <= maxScreenCoord {
			args = append(args, "-R", fmt.Sprintf("%d,%d,%d,%d", rx, ry, rw, rh))
		}
	}
	args = append(args, tmpPath)

	out, err := run(ctx, "screencapture", args...)
	if err != nil {
		return nil, fmt.Errorf("screenshot failed: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	raw, err := os.ReadFile(tmpPath)
	if err != nil || len(raw) == 0 {
		return nil, errors.New("screenshot produced empty output (check macOS Screen Recording permission)")
	}
	b64 := base64.StdEncoding.EncodeToString(raw)
	dataURL := ""
	if len(b64) <= maxScreenshotB64 {
		dataURL = "data:image/png;base64," + b64
	}
	return map[string]any{
		"mime_type":   "image/png",
		"bytes":       len(raw),
		"base64":      b64,
		"data_url":    dataURL,
		"captured_at": c.now().UTC().Format(time.RFC3339),
	}, nil
}

// RunSelfTest verifies live macOS permissions, app discovery, and (when granted) silent screenshot capture.
func (c *computerController) RunSelfTest(ctx context.Context) (bool, string) {
	perms := c.CheckPermissions(false)
	var parts []string
	allOK := true
	if !perms.Supported {
		allOK = false
		parts = append(parts, "Non-macOS host")
	} else {
		if perms.Accessibility {
			parts = append(parts, "辅助功能 ✓")
		} else {
			allOK = false
			parts = append(parts, "辅助功能 ✗")
		}
		if perms.ScreenRecording {
			parts = append(parts, "录屏 ✓")
		} else {
			allOK = false
			parts = append(parts, "录屏 ✗")
		}
		if apps, _, err := c.ListApps(ctx, true); err == nil {
			parts = append(parts, fmt.Sprintf("探测到 %d 个运行中应用", len(apps)))
		} else {
			allOK = false
			parts = append(parts, "应用探测受限")
		}
		if perms.ScreenRecording {
			if shot, err := c.CaptureScreenshot(ctx, map[string]any{"region": map[string]any{"x": 0, "y": 0, "width": 640, "height": 360}}); err == nil {
				if du, _ := shot["data_url"].(string); du != "" {
					c.mu.Lock()
					c.lastScreenshotData = du
					c.mu.Unlock()
				}
				if n, _ := shot["bytes"].(int); n > 0 {
					parts = append(parts, fmt.Sprintf("截图校验 %.1f KB", float64(n)/1024))
				}
			} else {
				allOK = false
				parts = append(parts, "截图校验失败")
			}
		}
	}
	summary := strings.Join(parts, " · ")
	c.mu.Lock()
	c.lastSelfTest = summary
	c.lastSelfTestOK = allOK
	c.lastSelfTestAt = c.now().UTC()
	c.mu.Unlock()

	st := "ok"
	if !allOK {
		st = "warn"
	}
	c.recordAudit("self_test", "macOS", st, summary)
	return allOK, summary
}

func (c *computerController) Execute(ctx context.Context, action string, params map[string]any) (any, error) {
	if params == nil {
		params = map[string]any{}
	}
	if action == "permissions" {
		req, _ := params["request"].(bool)
		perms := c.CheckPermissions(req)
		c.mu.RLock()
		en := c.enabled
		autoAllow := c.autoAllowApps
		allowSens := c.allowSensitiveApps
		allowed, denied := make([]string, 0), make([]string, 0)
		for _, k := range sortedAppKeys(c.policies) {
			if c.policies[k] == appPolicyAllow {
				allowed = append(allowed, k)
			} else if c.policies[k] == appPolicyDeny {
				denied = append(denied, k)
			}
		}
		c.mu.RUnlock()
		return map[string]any{
			"supported":            perms.Supported,
			"enabled":              en,
			"auto_allow_apps":      autoAllow,
			"allow_sensitive_apps": allowSens,
			"accessibility":        perms.Accessibility,
			"screen_recording":     perms.ScreenRecording,
			"ready":                perms.Ready(),
			"allowed_apps":         allowed,
			"denied_apps":          denied,
			"checked_at":           perms.CheckedAt.Format(time.RFC3339),
			"note":                 perms.Note,
		}, nil
	}

	if err := c.requireDarwin(); err != nil {
		c.recordAudit(action, "", "error", err.Error())
		return nil, err
	}

	switch action {
	case "apps":
		force, _ := params["refresh"].(bool)
		apps, cached, err := c.ListApps(ctx, force)
		if err != nil {
			c.recordAudit(action, "", "error", err.Error())
			return nil, err
		}
		c.recordAudit(action, "", "ok", fmt.Sprintf("%d apps (cached=%v)", len(apps), cached))
		return map[string]any{"apps": apps, "cached": cached}, nil

	case "state":
		app, err := c.ResolveApp(ctx, strParam(params, "app"))
		if err != nil {
			c.recordAudit(action, "", "error", err.Error())
			return nil, err
		}
		res := map[string]any{"app": app}
		if includeShot, _ := params["include_screenshot"].(bool); includeShot {
			if shot, serr := c.CaptureScreenshot(ctx, params); serr == nil {
				res["screenshot"] = shot
			}
		}
		c.recordAudit(action, app.Name, "ok", app.WindowTitle)
		return res, nil

	case "screenshot":
		shot, err := c.CaptureScreenshot(ctx, params)
		if err != nil {
			c.recordAudit(action, "", "error", err.Error())
			return nil, err
		}
		c.recordAudit(action, "", "ok", fmt.Sprintf("%d bytes", shot["bytes"]))
		return shot, nil

	case "wait":
		ms := numParam(params, "ms")
		if ms <= 0 {
			ms = numParam(params, "duration_ms")
		}
		if ms <= 0 {
			ms = 300
		}
		if ms > maxWaitMillis {
			ms = maxWaitMillis
		}
		timer := time.NewTimer(time.Duration(ms) * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
		}
		c.recordAudit("wait", "", "ok", fmt.Sprintf("%dms", ms))
		return map[string]any{"waited_ms": ms}, nil

	case "steps":
		rawSteps, err := json.Marshal(params["steps"])
		if err != nil {
			return nil, err
		}
		var steps []DesktopStep
		if err := json.Unmarshal(rawSteps, &steps); err != nil {
			return nil, fmt.Errorf("invalid steps array: %w", err)
		}
		if len(steps) == 0 || len(steps) > maxBatchSteps {
			return nil, fmt.Errorf("steps count must be 1..%d", maxBatchSteps)
		}
		results := make([]any, 0, len(steps))
		for idx, st := range steps {
			if st.Action == "steps" {
				return nil, errors.New("nested steps not permitted")
			}
			res, err := c.Execute(ctx, st.Action, st.Params)
			if err != nil {
				return map[string]any{"completed": idx, "results": results}, fmt.Errorf("step[%d] (%s): %w", idx, st.Action, err)
			}
			results = append(results, res)
		}
		return map[string]any{"completed": len(results), "results": results}, nil
	}

	// Mutating / interactive actions require per-app authorization.
	appParam := strParam(params, "app")
	resolved, err := c.ResolveApp(ctx, appParam)
	if err != nil && appParam != "" {
		resolved = RunningApp{Name: appParam}
	} else if err != nil {
		c.recordAudit(action, appParam, "error", err.Error())
		return nil, err
	}
	if err := c.AuthorizeApp(resolved.Name, resolved.BundleID); err != nil {
		c.recordAudit(action, resolved.Name, "blocked", err.Error())
		return nil, err
	}

	out, err := c.runAuthorizedAction(ctx, action, resolved, params)
	if err != nil {
		c.recordAudit(action, resolved.Name, "error", err.Error())
		return nil, err
	}
	c.recordAudit(action, resolved.Name, "ok", "executed")
	return out, nil
}

func (c *computerController) runAuthorizedAction(ctx context.Context, action string, app RunningApp, params map[string]any) (any, error) {
	c.mu.RLock()
	run := c.runCmd
	c.mu.RUnlock()

	quotedApp, _ := json.Marshal(app.Name)
	switch action {
	case "open":
		if strings.HasPrefix(app.Name, "-") {
			return nil, errors.New("invalid app name")
		}
		out, err := run(ctx, "open", "-a", app.Name)
		if err != nil {
			return nil, fmt.Errorf("open %q failed: %v (%s)", app.Name, err, strings.TrimSpace(string(out)))
		}
		return map[string]any{"opened": app.Name}, nil

	case "click":
		x, y, err := validCoords(params, "x", "y")
		if err != nil {
			return nil, err
		}
		count := numParam(params, "count")
		if count <= 0 {
			if dbl, _ := params["double"].(bool); dbl {
				count = 2
			} else {
				count = 1
			}
		}
		if count > 3 {
			count = 3
		}
		button := strings.ToLower(strParam(params, "button"))
		if button != "right" {
			button = "left"
		}
		downType := "$.kCGEventLeftMouseDown"
		upType := "$.kCGEventLeftMouseUp"
		btnConst := "$.kCGMouseButtonLeft"
		if button == "right" {
			downType = "$.kCGEventRightMouseDown"
			upType = "$.kCGEventRightMouseUp"
			btnConst = "$.kCGMouseButtonRight"
		}
		script := fmt.Sprintf(`
ObjC.import('CoreGraphics');
Application(%s).activate();
const pt = $.CGPointMake(%d, %d);
for (let i = 1; i <= %d; i++) {
  const down = $.CGEventCreateMouseEvent(null, %s, pt, %s);
  $.CGEventSetIntegerValueField(down, $.kCGMouseEventClickState, i);
  $.CGEventPost($.kCGHIDEventTap, down);
  const up = $.CGEventCreateMouseEvent(null, %s, pt, %s);
  $.CGEventSetIntegerValueField(up, $.kCGMouseEventClickState, i);
  $.CGEventPost($.kCGHIDEventTap, up);
}
"ok";`, string(quotedApp), x, y, count, downType, btnConst, upType, btnConst)
		if out, err := run(ctx, "osascript", "-l", "JavaScript", "-e", script); err != nil {
			return nil, fmt.Errorf("click failed: %v (%s)", err, strings.TrimSpace(string(out)))
		}
		return map[string]any{"app": app.Name, "x": x, "y": y, "button": button, "count": count}, nil

	case "type":
		text := strParam(params, "text")
		if text == "" || len(text) > maxTypeTextLength {
			return nil, fmt.Errorf("text length must be 1..%d", maxTypeTextLength)
		}
		quotedText, _ := json.Marshal(text)
		script := fmt.Sprintf(`Application(%s).activate(); const se = Application("System Events"); se.keystroke(%s); "ok";`,
			string(quotedApp), string(quotedText))
		if out, err := run(ctx, "osascript", "-l", "JavaScript", "-e", script); err != nil {
			return nil, fmt.Errorf("type failed: %v (%s)", err, strings.TrimSpace(string(out)))
		}
		return map[string]any{"app": app.Name, "chars": len([]rune(text))}, nil

	case "key":
		key := strParam(params, "key")
		if key == "" || len(key) > 32 {
			return nil, errors.New("invalid key")
		}
		var mods []string
		if rawMods, ok := params["modifiers"].([]any); ok {
			for _, m := range rawMods {
				if ms, ok := m.(string); ok {
					if mapped, valid := allowedKeyModifiers[strings.ToLower(strings.TrimSpace(ms))]; valid {
						mods = append(mods, mapped)
					} else {
						return nil, fmt.Errorf("unsupported modifier %q", ms)
					}
				}
			}
		}
		quotedKey, _ := json.Marshal(key)
		quotedMods, _ := json.Marshal(mods)
		script := fmt.Sprintf(`Application(%s).activate(); const se = Application("System Events"); se.keystroke(%s, { using: %s }); "ok";`,
			string(quotedApp), string(quotedKey), string(quotedMods))
		if out, err := run(ctx, "osascript", "-l", "JavaScript", "-e", script); err != nil {
			return nil, fmt.Errorf("key failed: %v (%s)", err, strings.TrimSpace(string(out)))
		}
		return map[string]any{"app": app.Name, "key": key, "modifiers": mods}, nil

	case "scroll":
		dy := numParam(params, "delta_y")
		dx := numParam(params, "delta_x")
		if dy == 0 && dx == 0 {
			dy = -3
		}
		moveSnippet := ""
		if params["x"] != nil && params["y"] != nil {
			if sx, sy, err := validCoords(params, "x", "y"); err == nil {
				moveSnippet = fmt.Sprintf(`const mv = $.CGEventCreateMouseEvent(null, $.kCGEventMouseMoved, $.CGPointMake(%d, %d), $.kCGMouseButtonLeft); $.CGEventPost($.kCGHIDEventTap, mv);`, sx, sy)
			}
		}
		script := fmt.Sprintf(`
ObjC.import('CoreGraphics');
Application(%s).activate();
%s
const ev = $.CGEventCreateScrollWheelEvent(null, $.kCGScrollEventUnitLine, 2, %d, %d);
$.CGEventPost($.kCGHIDEventTap, ev);
"ok";`, string(quotedApp), moveSnippet, dy, dx)
		if out, err := run(ctx, "osascript", "-l", "JavaScript", "-e", script); err != nil {
			return nil, fmt.Errorf("scroll failed: %v (%s)", err, strings.TrimSpace(string(out)))
		}
		return map[string]any{"app": app.Name, "delta_y": dy, "delta_x": dx}, nil

	case "drag":
		x1, y1, err := validCoords(params, "x1", "y1")
		if err != nil {
			return nil, err
		}
		x2, y2, err := validCoords(params, "x2", "y2")
		if err != nil {
			return nil, err
		}
		script := fmt.Sprintf(`
ObjC.import('CoreGraphics');
Application(%s).activate();
const p1 = $.CGPointMake(%d, %d);
const p2 = $.CGPointMake(%d, %d);
$.CGEventPost($.kCGHIDEventTap, $.CGEventCreateMouseEvent(null, $.kCGEventLeftMouseDown, p1, $.kCGMouseButtonLeft));
const steps = 6;
for (let i = 1; i <= steps; i++) {
  const px = %d + (%d - %d) * (i / steps);
  const py = %d + (%d - %d) * (i / steps);
  $.CGEventPost($.kCGHIDEventTap, $.CGEventCreateMouseEvent(null, $.kCGEventLeftMouseDragged, $.CGPointMake(px, py), $.kCGMouseButtonLeft));
  delay(0.015);
}
$.CGEventPost($.kCGHIDEventTap, $.CGEventCreateMouseEvent(null, $.kCGEventLeftMouseUp, p2, $.kCGMouseButtonLeft));
"ok";`, string(quotedApp), x1, y1, x2, y2, x1, x2, x1, y1, y2, y1)
		if out, err := run(ctx, "osascript", "-l", "JavaScript", "-e", script); err != nil {
			return nil, fmt.Errorf("drag failed: %v (%s)", err, strings.TrimSpace(string(out)))
		}
		return map[string]any{"app": app.Name, "from": []int{x1, y1}, "to": []int{x2, y2}}, nil

	default:
		return nil, fmt.Errorf("unsupported desktop action %q", action)
	}
}

func (c *computerController) recordAudit(action, app, status, detail string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.audit = append(c.audit, desktopAuditEntry{
		Timestamp: c.now().UTC(),
		Action:    action,
		App:       app,
		Status:    status,
		Detail:    detail,
	})
	if len(c.audit) > 100 {
		c.audit = c.audit[len(c.audit)-100:]
	}
}

func (c *computerController) recentAudit(limit int) []desktopAuditEntry {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if limit <= 0 || limit > len(c.audit) {
		limit = len(c.audit)
	}
	out := make([]desktopAuditEntry, 0, limit)
	for i := len(c.audit) - 1; i >= len(c.audit)-limit; i-- {
		out = append(out, c.audit[i])
	}
	return out
}

func strParam(m map[string]any, k string) string {
	v, _ := m[k].(string)
	return strings.TrimSpace(v)
}

func numParam(m map[string]any, k string) int {
	switch v := m[k].(type) {
	case float64:
		return int(v)
	case int:
		return v
	default:
		return 0
	}
}

func validCoords(m map[string]any, kx, ky string) (int, int, error) {
	x, y := numParam(m, kx), numParam(m, ky)
	if x < 0 || y < 0 || x > maxScreenCoord || y > maxScreenCoord {
		return 0, 0, fmt.Errorf("coordinates (%d, %d) out of bounds [0..%d]", x, y, maxScreenCoord)
	}
	return x, y, nil
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return strings.TrimSpace(a)
	}
	return strings.TrimSpace(b)
}

func sortedAppKeys(m map[string]appPolicy) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
