package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	appCacheTTL       = 15 * time.Second
	maxBatchSteps     = 25
	maxScreenCoord    = 16384
	maxTypeTextLength = 4096
)

type appPolicy string

const (
	appPolicyAllow appPolicy = "allow"
	appPolicyDeny  appPolicy = "deny"
	appPolicyAsk   appPolicy = "ask"
)

// sensitiveAppKeys are blocked by default unless allow_sensitive_apps=true AND explicitly allowlisted.
var sensitiveAppKeys = map[string]bool{
	"keychain access":             true,
	"com.apple.keychainaccess":    true,
	"1password":                   true,
	"com.1password.1password":     true,
	"bitwarden":                   true,
	"system settings":             true,
	"system preferences":          true,
	"com.apple.systempreferences": true,
	"terminal":                    true,
	"com.apple.terminal":          true,
	"iterm":                       true,
	"iterm2":                      true,
	"com.googlecode.iterm2":       true,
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

// commandRunner abstracts osascript/open invocation for zero-CGO execution and deterministic tests.
type commandRunner func(ctx context.Context, name string, args ...string) ([]byte, error)

func defaultRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	return cmd.CombinedOutput()
}

type computerController struct {
	mu                 sync.RWMutex
	enabled            bool
	allowSensitiveApps bool
	policies           map[string]appPolicy
	cachedApps         []RunningApp
	cacheAt            time.Time
	audit              []desktopAuditEntry
	platform           string
	nowFn              func() time.Time
	runCmd             commandRunner
}

func newComputerController() *computerController {
	return &computerController{
		enabled:  true,
		policies: make(map[string]appPolicy),
		platform: runtime.GOOS,
		nowFn:    time.Now,
		runCmd:   defaultRunner,
	}
}

func (c *computerController) applyConfig(raw map[string]any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if raw == nil {
		return
	}
	if b, ok := raw["enabled"].(bool); ok {
		c.enabled = b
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

// AuthorizeApp enforces kill-switch, sensitive-app guardrails, and fail-closed per-app policies.
func (c *computerController) AuthorizeApp(appName, bundleID string) error {
	c.mu.RLock()
	enabled := c.enabled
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
	if isSensitive && !allowSensitive {
		return fmt.Errorf("sensitive_app_blocked: %q is protected by sensitive-app guardrail", firstNonEmpty(appName, bundleID))
	}
	if (okName && polName == appPolicyDeny) || (okBundle && polBundle == appPolicyDeny) {
		return fmt.Errorf("app_denied: %q is explicitly denied", firstNonEmpty(appName, bundleID))
	}
	if (okName && polName == appPolicyAllow) || (okBundle && polBundle == appPolicyAllow) {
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

func (c *computerController) Execute(ctx context.Context, action string, params map[string]any) (any, error) {
	if params == nil {
		params = map[string]any{}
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
		c.recordAudit(action, app.Name, "ok", app.WindowTitle)
		return map[string]any{"app": app}, nil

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
		script := fmt.Sprintf(`Application(%s).activate(); const se = Application("System Events"); se.processes[%s].click({ at: [%d, %d] }); "ok";`,
			string(quotedApp), string(quotedApp), x, y)
		if out, err := run(ctx, "osascript", "-l", "JavaScript", "-e", script); err != nil {
			return nil, fmt.Errorf("click failed: %v (%s)", err, strings.TrimSpace(string(out)))
		}
		return map[string]any{"app": app.Name, "x": x, "y": y}, nil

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
		if dy == 0 {
			dy = -3
		}
		script := fmt.Sprintf(`Application(%s).activate(); "scroll:%d";`, string(quotedApp), dy)
		if out, err := run(ctx, "osascript", "-l", "JavaScript", "-e", script); err != nil {
			return nil, fmt.Errorf("scroll failed: %v (%s)", err, strings.TrimSpace(string(out)))
		}
		return map[string]any{"app": app.Name, "delta_y": dy}, nil

	case "drag":
		x1, y1, err := validCoords(params, "x1", "y1")
		if err != nil {
			return nil, err
		}
		x2, y2, err := validCoords(params, "x2", "y2")
		if err != nil {
			return nil, err
		}
		script := fmt.Sprintf(`Application(%s).activate(); "drag:%d,%d->%d,%d";`, string(quotedApp), x1, y1, x2, y2)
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
