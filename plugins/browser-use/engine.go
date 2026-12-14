package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	pluginID      = "mycode-browser-use"
	kvCollection  = "browser_use"
	kvSettingsKey = "settings_v1"
)

type browserMode string

const (
	modeAuto     browserMode = "auto"
	modeUser     browserMode = "user"
	modeHeadless browserMode = "headless"
)

type originPolicy string

const (
	policyAllow originPolicy = "allow"
	policyDeny  originPolicy = "deny"
	policyAsk   originPolicy = "ask"
)

// ApprovalRequiredError signals that an origin requires explicit user confirmation.
type ApprovalRequiredError struct {
	Origin string `json:"origin"`
}

func (e *ApprovalRequiredError) Error() string {
	return fmt.Sprintf("approval_required: origin %q is not yet approved for browser automation", e.Origin)
}

type auditEntry struct {
	Timestamp time.Time `json:"timestamp"`
	Mode      string    `json:"mode"`
	Action    string    `json:"action"`
	Origin    string    `json:"origin,omitempty"`
	Status    string    `json:"status"`
	Detail    string    `json:"detail,omitempty"`
}

type browserConfig struct {
	Mode               browserMode             `json:"mode"`
	UserBrowserEnabled bool                    `json:"user_browser_enabled"`
	HeadlessEnabled    bool                    `json:"headless_enabled"`
	AutoAllowSites     bool                    `json:"auto_allow_sites"`
	ExtensionURL       string                  `json:"extension_bridge_url"`
	CDPEndpoint        string                  `json:"cdp_endpoint"`
	DefaultPolicy      originPolicy            `json:"default_origin_policy"`
	OriginPolicies     map[string]originPolicy `json:"origin_policies,omitempty"`
	ExtraExtensionIDs  []string                `json:"extra_extension_ids,omitempty"`
}

// BrowserStatus summarizes live extension, Native Host, and headless Chromium state.
type BrowserStatus struct {
	Mode               browserMode       `json:"mode"`
	UserBrowserEnabled bool              `json:"user_browser_enabled"`
	HeadlessEnabled    bool              `json:"headless_enabled"`
	AutoAllowSites     bool              `json:"auto_allow_sites"`
	ExtensionConnected bool              `json:"extension_connected"`
	ExtensionURL       string            `json:"extension_bridge_url"`
	NativeHost         NativeHostStatus  `json:"native_host"`
	LocalChromium      BrowserBinaryInfo `json:"local_chromium"`
	HeadlessReady      bool              `json:"headless_ready"`
	ManagedHeadless    bool              `json:"managed_headless_running"`
	ActiveCDPEndpoint  string            `json:"active_cdp_endpoint"`
	DefaultPolicy      originPolicy      `json:"default_origin_policy"`
	AllowedOrigins     []string          `json:"allowed_origins"`
	DeniedOrigins      []string          `json:"denied_origins"`
	CheckedAt          time.Time         `json:"checked_at"`
}

type kvBackend interface {
	KVGet(ctx context.Context, collection, key string) ([]byte, int64, bool, error)
	KVPut(ctx context.Context, collection, key string, value []byte, expectedVer *int64, ttlSeconds int64) (int64, error)
}

type browserEngine struct {
	mu           sync.RWMutex
	kv           kvBackend
	kvLoaded     bool
	cfg          browserConfig
	client       *http.Client
	audit        []auditEntry
	nativeHost   *nativeHostManager
	headless     *managedHeadless
	lastStatus   BrowserStatus
	hasStatus    bool
	lastSelfTest string
	lastTestOK   bool
	lastTestAt   time.Time
	lastTabs     []TabInfo
}

func newBrowserEngine() *browserEngine {
	return &browserEngine{
		cfg: browserConfig{
			Mode:               modeAuto,
			UserBrowserEnabled: true,
			HeadlessEnabled:    true,
			AutoAllowSites:     false,
			ExtensionURL:       "http://127.0.0.1:9333",
			CDPEndpoint:        "http://127.0.0.1:9222",
			DefaultPolicy:      policyAsk,
			OriginPolicies: map[string]originPolicy{
				"http://127.0.0.1": policyAllow,
				"http://localhost": policyAllow,
			},
		},
		client:     &http.Client{Timeout: 8 * time.Second},
		nativeHost: newNativeHostManager(),
		headless:   newManagedHeadless(),
	}
}

func (e *browserEngine) AttachKV(kv kvBackend) {
	e.mu.Lock()
	e.kv = kv
	e.mu.Unlock()
}

func (e *browserEngine) Close() {
	if e.headless != nil {
		e.headless.Stop()
	}
}

func (e *browserEngine) LoadPersisted(ctx context.Context) {
	e.mu.Lock()
	if e.kvLoaded || e.kv == nil {
		e.mu.Unlock()
		return
	}
	kv := e.kv
	e.kvLoaded = true
	e.mu.Unlock()

	kvCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	raw, _, found, err := kv.KVGet(kvCtx, kvCollection, kvSettingsKey)
	if err != nil || !found || len(raw) == 0 {
		return
	}
	var st browserConfig
	if json.Unmarshal(raw, &st) != nil {
		return
	}
	e.mu.Lock()
	e.cfg.UserBrowserEnabled = st.UserBrowserEnabled
	e.cfg.HeadlessEnabled = st.HeadlessEnabled
	e.cfg.AutoAllowSites = st.AutoAllowSites
	if st.Mode == modeAuto || st.Mode == modeUser || st.Mode == modeHeadless {
		e.cfg.Mode = st.Mode
	}
	if strings.TrimSpace(st.ExtensionURL) != "" {
		e.cfg.ExtensionURL = strings.TrimRight(strings.TrimSpace(st.ExtensionURL), "/")
	}
	if strings.TrimSpace(st.CDPEndpoint) != "" {
		e.cfg.CDPEndpoint = strings.TrimRight(strings.TrimSpace(st.CDPEndpoint), "/")
	}
	if st.DefaultPolicy == policyAllow || st.DefaultPolicy == policyDeny || st.DefaultPolicy == policyAsk {
		e.cfg.DefaultPolicy = st.DefaultPolicy
	}
	if st.OriginPolicies != nil {
		e.cfg.OriginPolicies = make(map[string]originPolicy, len(st.OriginPolicies))
		for k, v := range st.OriginPolicies {
			if norm, err := normalizeOrigin(k); err == nil && (v == policyAllow || v == policyDeny) {
				e.cfg.OriginPolicies[norm] = v
			}
		}
	}
	e.cfg.ExtraExtensionIDs = append([]string(nil), st.ExtraExtensionIDs...)
	e.syncModeLocked()
	e.mu.Unlock()
}

func (e *browserEngine) savePersisted(ctx context.Context) error {
	e.mu.RLock()
	kv := e.kv
	if kv == nil {
		e.mu.RUnlock()
		return nil
	}
	cp := e.cfg
	cp.OriginPolicies = make(map[string]originPolicy, len(e.cfg.OriginPolicies))
	for k, v := range e.cfg.OriginPolicies {
		cp.OriginPolicies[k] = v
	}
	cp.ExtraExtensionIDs = append([]string(nil), e.cfg.ExtraExtensionIDs...)
	e.mu.RUnlock()

	raw, err := json.Marshal(cp)
	if err != nil {
		return err
	}
	kvCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_, err = kv.KVPut(kvCtx, kvCollection, kvSettingsKey, raw, nil, 0)
	return err
}

func (e *browserEngine) syncModeLocked() {
	switch {
	case e.cfg.UserBrowserEnabled && e.cfg.HeadlessEnabled:
		e.cfg.Mode = modeAuto
	case e.cfg.UserBrowserEnabled:
		e.cfg.Mode = modeUser
	default:
		e.cfg.Mode = modeHeadless
	}
}

func (e *browserEngine) applyConfig(raw map[string]any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if raw == nil {
		return
	}
	if v, ok := raw["mode"].(string); ok {
		switch browserMode(strings.ToLower(strings.TrimSpace(v))) {
		case modeAuto:
			e.cfg.Mode = modeAuto
			e.cfg.UserBrowserEnabled = true
			e.cfg.HeadlessEnabled = true
		case modeUser:
			e.cfg.Mode = modeUser
			e.cfg.UserBrowserEnabled = true
			e.cfg.HeadlessEnabled = false
		case modeHeadless:
			e.cfg.Mode = modeHeadless
			e.cfg.UserBrowserEnabled = false
			e.cfg.HeadlessEnabled = true
		}
	}
	if b, ok := raw["user_browser_enabled"].(bool); ok {
		e.cfg.UserBrowserEnabled = b
		e.syncModeLocked()
	}
	if b, ok := raw["headless_browser_enabled"].(bool); ok {
		e.cfg.HeadlessEnabled = b
		e.syncModeLocked()
	}
	if b, ok := raw["auto_allow_sites"].(bool); ok {
		e.cfg.AutoAllowSites = b
	}
	if v, ok := raw["extension_bridge_url"].(string); ok && strings.TrimSpace(v) != "" {
		e.cfg.ExtensionURL = strings.TrimRight(strings.TrimSpace(v), "/")
	}
	if v, ok := raw["cdp_endpoint"].(string); ok && strings.TrimSpace(v) != "" {
		e.cfg.CDPEndpoint = strings.TrimRight(strings.TrimSpace(v), "/")
	}
	if v, ok := raw["default_origin_policy"].(string); ok {
		switch originPolicy(strings.ToLower(strings.TrimSpace(v))) {
		case policyAllow, policyDeny, policyAsk:
			e.cfg.DefaultPolicy = originPolicy(strings.ToLower(strings.TrimSpace(v)))
		}
	}
	if v, ok := raw["allowed_origins"].(string); ok {
		for _, item := range strings.Split(v, ",") {
			if norm, err := normalizeOrigin(item); err == nil {
				e.cfg.OriginPolicies[norm] = policyAllow
			}
		}
	}
	if v, ok := raw["denied_origins"].(string); ok {
		for _, item := range strings.Split(v, ",") {
			if norm, err := normalizeOrigin(item); err == nil {
				e.cfg.OriginPolicies[norm] = policyDeny
			}
		}
	}
}

func (e *browserEngine) SetUserBrowserEnabled(on bool) {
	e.mu.Lock()
	e.cfg.UserBrowserEnabled = on
	e.syncModeLocked()
	e.mu.Unlock()
}

func (e *browserEngine) SetHeadlessEnabled(on bool) {
	e.mu.Lock()
	e.cfg.HeadlessEnabled = on
	e.syncModeLocked()
	e.mu.Unlock()
	if !on && e.headless != nil {
		e.headless.Stop()
	}
}

func (e *browserEngine) SetAutoAllowSites(on bool) {
	e.mu.Lock()
	e.cfg.AutoAllowSites = on
	e.mu.Unlock()
}

func (e *browserEngine) SetDefaultPolicy(pol originPolicy) {
	if pol != policyAllow && pol != policyDeny && pol != policyAsk {
		return
	}
	e.mu.Lock()
	e.cfg.DefaultPolicy = pol
	e.mu.Unlock()
}

func (e *browserEngine) UpdateAdvancedConfig(extURL, cdpEP, extraIDsCSV string) {
	e.mu.Lock()
	if strings.TrimSpace(extURL) != "" {
		e.cfg.ExtensionURL = strings.TrimRight(strings.TrimSpace(extURL), "/")
	}
	if strings.TrimSpace(cdpEP) != "" {
		e.cfg.CDPEndpoint = strings.TrimRight(strings.TrimSpace(cdpEP), "/")
	}
	var ids []string
	for _, part := range strings.Split(extraIDsCSV, ",") {
		if t := strings.TrimSpace(part); t != "" {
			ids = append(ids, t)
		}
	}
	e.cfg.ExtraExtensionIDs = ids
	e.mu.Unlock()
}

func normalizeOrigin(rawURL string) (string, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return "", errors.New("empty url")
	}
	// Convenience: if user typed bare hostname like "github.com", prefix https://.
	if !strings.Contains(rawURL, "://") && !strings.HasPrefix(strings.ToLower(rawURL), "file:") && !strings.HasPrefix(strings.ToLower(rawURL), "chrome:") && !strings.HasPrefix(strings.ToLower(rawURL), "javascript:") && !strings.HasPrefix(strings.ToLower(rawURL), "about:") {
		rawURL = "https://" + rawURL
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme == "" {
		return "", fmt.Errorf("invalid url %q", rawURL)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("blocked scheme %q", scheme)
	}
	host := strings.ToLower(u.Host)
	if host == "" {
		return "", fmt.Errorf("missing host in %q", rawURL)
	}
	return scheme + "://" + host, nil
}

// CheckOrigin enforces per-origin approval policies, auto-allow for standard http/https origins,
// explicit deny overrides, and hard blocking of unsafe schemes.
func (e *browserEngine) CheckOrigin(rawURL string) (string, error) {
	if strings.EqualFold(strings.TrimSpace(rawURL), "about:blank") {
		return "about:blank", nil
	}
	origin, err := normalizeOrigin(rawURL)
	if err != nil {
		return "", fmt.Errorf("origin_denied: %w", err)
	}

	e.mu.RLock()
	autoAllow := e.cfg.AutoAllowSites
	pol, exact := e.cfg.OriginPolicies[origin]
	if !exact {
		// Also match host-only rule when port differs (e.g. http://127.0.0.1 allows http://127.0.0.1:8080).
		if u, uerr := url.Parse(origin); uerr == nil {
			base := u.Scheme + "://" + u.Hostname()
			if bp, ok := e.cfg.OriginPolicies[base]; ok {
				pol, exact = bp, true
			}
		}
	}
	if !exact {
		if autoAllow {
			pol = policyAllow
		} else {
			pol = e.cfg.DefaultPolicy
		}
	}
	e.mu.RUnlock()

	switch pol {
	case policyAllow:
		return origin, nil
	case policyDeny:
		return origin, fmt.Errorf("origin_denied: %q is blocked by policy", origin)
	default:
		return origin, &ApprovalRequiredError{Origin: origin}
	}
}

func (e *browserEngine) SetOriginPolicy(rawOrigin string, pol originPolicy) (string, error) {
	origin, err := normalizeOrigin(rawOrigin)
	if err != nil {
		return "", err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if pol == policyAsk {
		delete(e.cfg.OriginPolicies, origin)
	} else {
		e.cfg.OriginPolicies[origin] = pol
	}
	return origin, nil
}

func (e *browserEngine) ListOriginPolicies() map[string]originPolicy {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make(map[string]originPolicy, len(e.cfg.OriginPolicies))
	for k, v := range e.cfg.OriginPolicies {
		out[k] = v
	}
	return out
}

func (e *browserEngine) ClearAudit() {
	e.mu.Lock()
	e.audit = nil
	e.mu.Unlock()
}

func (e *browserEngine) recordAudit(mode, action, origin, status, detail string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.audit = append(e.audit, auditEntry{
		Timestamp: time.Now().UTC(),
		Mode:      mode,
		Action:    action,
		Origin:    origin,
		Status:    status,
		Detail:    detail,
	})
	if len(e.audit) > 100 {
		e.audit = e.audit[len(e.audit)-100:]
	}
}

func (e *browserEngine) recentAudit(limit int) []auditEntry {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if limit <= 0 || limit > len(e.audit) {
		limit = len(e.audit)
	}
	out := make([]auditEntry, 0, limit)
	for i := len(e.audit) - 1; i >= len(e.audit)-limit; i-- {
		out = append(out, e.audit[i])
	}
	return out
}

func (e *browserEngine) probeExtensionBridge(ctx context.Context) bool {
	e.mu.RLock()
	extURL := e.cfg.ExtensionURL
	hc := e.client
	e.mu.RUnlock()
	if extURL == "" {
		return false
	}
	hctx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(hctx, http.MethodGet, extURL+"/health", nil)
	if err != nil {
		return false
	}
	resp, err := hc.Do(req)
	if err != nil {
		return false
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 512))
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// RefreshStatus probes live Chrome extension bridge, Native Host registration, and local Chromium readiness.
func (e *browserEngine) RefreshStatus(ctx context.Context) BrowserStatus {
	e.mu.RLock()
	cfg := e.cfg
	hc := e.client
	nh := e.nativeHost
	hl := e.headless
	e.mu.RUnlock()

	extOK := e.probeExtensionBridge(ctx)
	var nhStatus NativeHostStatus
	if nh != nil {
		// Ensure bundled MV3 extension is extracted on disk so Open Folder works immediately.
		_, _ = nh.ExtractExtension()
		nhStatus = nh.Status()
	}
	var bin BrowserBinaryInfo
	var managedEP string
	var managedRun bool
	if hl != nil {
		bin = hl.Detect()
		managedEP, managedRun = hl.RunningEndpoint()
	}

	activeCDP := cfg.CDPEndpoint
	cdpLive := probeCDPEndpoint(ctx, hc, activeCDP)
	if managedRun && managedEP != "" {
		activeCDP = managedEP
		cdpLive = true
	}

	allowed, denied := make([]string, 0), make([]string, 0)
	for _, o := range sortedOrigins(cfg.OriginPolicies) {
		if cfg.OriginPolicies[o] == policyAllow {
			allowed = append(allowed, o)
		} else if cfg.OriginPolicies[o] == policyDeny {
			denied = append(denied, o)
		}
	}

	st := BrowserStatus{
		Mode:               cfg.Mode,
		UserBrowserEnabled: cfg.UserBrowserEnabled,
		HeadlessEnabled:    cfg.HeadlessEnabled,
		AutoAllowSites:     cfg.AutoAllowSites,
		ExtensionConnected: extOK,
		ExtensionURL:       cfg.ExtensionURL,
		NativeHost:         nhStatus,
		LocalChromium:      bin,
		HeadlessReady:      cdpLive || bin.Found,
		ManagedHeadless:    managedRun,
		ActiveCDPEndpoint:  activeCDP,
		DefaultPolicy:      cfg.DefaultPolicy,
		AllowedOrigins:     allowed,
		DeniedOrigins:      denied,
		CheckedAt:          time.Now().UTC(),
	}
	e.mu.Lock()
	e.lastStatus = st
	e.hasStatus = true
	e.mu.Unlock()
	return st
}

func (e *browserEngine) CurrentStatus(ctx context.Context) BrowserStatus {
	e.mu.RLock()
	ok := e.hasStatus
	st := e.lastStatus
	e.mu.RUnlock()
	if ok {
		return st
	}
	return e.RefreshStatus(ctx)
}

func (e *browserEngine) RegisterNativeHost(ctx context.Context) (NativeHostStatus, error) {
	e.mu.RLock()
	nh := e.nativeHost
	extra := append([]string(nil), e.cfg.ExtraExtensionIDs...)
	extURL := e.cfg.ExtensionURL
	e.mu.RUnlock()
	if nh == nil {
		return NativeHostStatus{}, errors.New("native host manager unavailable")
	}
	st, err := nh.Install(extra, extURL)
	if err != nil {
		e.recordAudit("native_host", "register", "", "error", err.Error())
		return st, err
	}
	e.recordAudit("native_host", "register", "", "ok", strings.Join(st.Browsers, ", "))
	e.RefreshStatus(ctx)
	return st, nil
}

func (e *browserEngine) OpenExtensionFolder(ctx context.Context) (string, error) {
	e.mu.RLock()
	nh := e.nativeHost
	e.mu.RUnlock()
	if nh == nil {
		return "", errors.New("native host manager unavailable")
	}
	dir, err := nh.OpenExtensionFolder(ctx)
	if err != nil {
		return dir, err
	}
	e.recordAudit("native_host", "open_extension_dir", "", "ok", dir)
	e.RefreshStatus(ctx)
	return dir, nil
}

func (e *browserEngine) RunSelfTest(ctx context.Context) (bool, string) {
	st := e.RefreshStatus(ctx)
	var parts []string
	anyReady := false
	if st.ExtensionConnected {
		anyReady = true
		parts = append(parts, "Chrome 扩展已连接 ✓")
	} else if st.NativeHost.Registered {
		parts = append(parts, fmt.Sprintf("原生主机已注册（%s），等待扩展连接", strings.Join(st.NativeHost.Browsers, "/")))
	} else {
		parts = append(parts, "未注册原生主机")
	}

	if st.HeadlessEnabled {
		if ep, err := e.ensureHeadlessEndpoint(ctx); err == nil {
			anyReady = true
			cdp := newCDPClient(ep, e.client)
			if tabs, terr := cdp.ListTabs(ctx); terr == nil {
				e.mu.Lock()
				e.lastTabs = tabs
				e.mu.Unlock()
				parts = append(parts, fmt.Sprintf("无头 CDP 正常（%d 个标签页）✓", len(tabs)))
			} else {
				parts = append(parts, "无头 CDP 端点就绪 ✓")
			}
		} else if st.LocalChromium.Found {
			parts = append(parts, fmt.Sprintf("检测到 %s（未启动无头实例）", st.LocalChromium.Name))
		} else {
			parts = append(parts, "未检测到本机 Chromium")
		}
	}

	summary := strings.Join(parts, " · ")
	e.mu.Lock()
	e.lastSelfTest = summary
	e.lastTestOK = anyReady
	e.lastTestAt = time.Now().UTC()
	e.mu.Unlock()

	audSt := "ok"
	if !anyReady {
		audSt = "warn"
	}
	e.recordAudit("diag", "self_test", "", audSt, summary)
	return anyReady, summary
}

func (e *browserEngine) ensureHeadlessEndpoint(ctx context.Context) (string, error) {
	e.mu.RLock()
	cfgEP := e.cfg.CDPEndpoint
	hc := e.client
	hl := e.headless
	e.mu.RUnlock()

	if hl != nil {
		if ep, ok := hl.RunningEndpoint(); ok && probeCDPEndpoint(ctx, hc, ep) {
			return ep, nil
		}
	}
	if cfgEP != "" && probeCDPEndpoint(ctx, hc, cfgEP) {
		return cfgEP, nil
	}
	if hl != nil && hl.Detect().Found {
		return hl.Start(ctx, hc)
	}
	if cfgEP != "" {
		return cfgEP, nil
	}
	return "", errors.New("no headless Chromium CDP endpoint available")
}

// resolveBackend selects `user` extension bridge or `headless` CDP based on enabled modes.
func (e *browserEngine) resolveBackend(ctx context.Context) (browserMode, error) {
	e.mu.RLock()
	cfg := e.cfg
	e.mu.RUnlock()

	switch cfg.Mode {
	case modeUser:
		if !cfg.UserBrowserEnabled {
			return "", errors.New("browser_disabled: enable Chrome Extension or Headless Chromium in Settings → Browser Use")
		}
		return modeUser, nil
	case modeHeadless:
		if !cfg.HeadlessEnabled {
			return "", errors.New("browser_disabled: enable Chrome Extension or Headless Chromium in Settings → Browser Use")
		}
		return modeHeadless, nil
	default: // modeAuto
		if cfg.UserBrowserEnabled && e.probeExtensionBridge(ctx) {
			return modeUser, nil
		}
		if cfg.HeadlessEnabled {
			return modeHeadless, nil
		}
		if cfg.UserBrowserEnabled {
			return modeUser, nil
		}
		return "", errors.New("browser_disabled: enable Chrome Extension or Headless Chromium in Settings → Browser Use")
	}
}

func (e *browserEngine) callExtensionBridge(ctx context.Context, action string, params map[string]any, out any) error {
	e.mu.RLock()
	baseURL := e.cfg.ExtensionURL
	hc := e.client
	e.mu.RUnlock()

	raw, err := json.Marshal(map[string]any{"action": action, "params": params})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/command", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("extension bridge HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if out != nil && len(body) > 0 {
		return json.Unmarshal(body, out)
	}
	return nil
}

func (e *browserEngine) cdp(ctx context.Context) *cdpClient {
	e.mu.RLock()
	ep := e.cfg.CDPEndpoint
	hc := e.client
	hl := e.headless
	e.mu.RUnlock()

	if hl != nil {
		if managedEP, ok := hl.RunningEndpoint(); ok {
			ep = managedEP
		} else if !probeCDPEndpoint(ctx, hc, ep) && hl.Detect().Found {
			// Only auto-start managed headless when configured endpoint is the default loopback
			// (avoid spawning Chromium during unit tests using httptest mock CDP servers).
			if ep == "http://127.0.0.1:9222" {
				if started, err := hl.Start(ctx, hc); err == nil {
					ep = started
				}
			}
		}
	}
	return newCDPClient(ep, hc)
}

func (e *browserEngine) Execute(ctx context.Context, action string, params map[string]any) (any, error) {
	if params == nil {
		params = map[string]any{}
	}
	if action == "status" {
		return e.RefreshStatus(ctx), nil
	}
	mode, err := e.resolveBackend(ctx)
	if err != nil {
		return nil, err
	}

	// Enforce per-origin policy on navigation/open actions.
	var checkedOrigin string
	if action == "open" || action == "navigate" {
		targetURL, _ := params["url"].(string)
		origin, oerr := e.CheckOrigin(targetURL)
		if oerr != nil {
			e.recordAudit(string(mode), action, origin, "blocked", oerr.Error())
			return nil, oerr
		}
		checkedOrigin = origin
	}

	if mode == modeUser {
		var res map[string]any
		if err := e.callExtensionBridge(ctx, action, params, &res); err != nil {
			e.recordAudit(string(mode), action, checkedOrigin, "error", err.Error())
			return nil, err
		}
		res["transport"] = string(modeUser)
		e.recordAudit(string(mode), action, checkedOrigin, "ok", "extension bridge")
		return res, nil
	}

	// Headless Chromium CDP backend.
	cdp := e.cdp(ctx)
	switch action {
	case "tabs":
		tabs, err := cdp.ListTabs(ctx)
		if err != nil {
			e.recordAudit(string(mode), action, "", "error", err.Error())
			return nil, err
		}
		e.mu.Lock()
		e.lastTabs = tabs
		e.mu.Unlock()
		e.recordAudit(string(mode), action, "", "ok", fmt.Sprintf("%d tabs", len(tabs)))
		return map[string]any{"transport": string(modeHeadless), "tabs": tabs}, nil

	case "open":
		targetURL, _ := params["url"].(string)
		tab, err := cdp.OpenTab(ctx, targetURL)
		if err != nil {
			e.recordAudit(string(mode), action, checkedOrigin, "error", err.Error())
			return nil, err
		}
		e.recordAudit(string(mode), action, checkedOrigin, "ok", tab.ID)
		return map[string]any{"transport": string(modeHeadless), "tab": tab}, nil

	default:
		wsURL, tabURL, err := e.resolveTabWS(ctx, cdp, params)
		if err != nil {
			e.recordAudit(string(mode), action, checkedOrigin, "error", err.Error())
			return nil, err
		}
		if checkedOrigin == "" && tabURL != "" && tabURL != "about:blank" {
			origin, oerr := e.CheckOrigin(tabURL)
			if oerr != nil {
				e.recordAudit(string(mode), action, origin, "blocked", oerr.Error())
				return nil, oerr
			}
			checkedOrigin = origin
		}
		out, err := e.runCDPAction(ctx, cdp, wsURL, action, params)
		if err != nil {
			e.recordAudit(string(mode), action, checkedOrigin, "error", err.Error())
			return nil, err
		}
		e.recordAudit(string(mode), action, checkedOrigin, "ok", "cdp")
		return out, nil
	}
}

func (e *browserEngine) resolveTabWS(ctx context.Context, cdp *cdpClient, params map[string]any) (string, string, error) {
	tabs, err := cdp.ListTabs(ctx)
	if err != nil {
		return "", "", err
	}
	if len(tabs) == 0 {
		return "", "", errors.New("no open browser tabs")
	}
	wantID, _ := params["tab_id"].(string)
	for _, t := range tabs {
		if wantID == "" || t.ID == wantID {
			if t.WSDebuggerID == "" {
				return "", t.URL, fmt.Errorf("tab %q has no webSocketDebuggerUrl", t.ID)
			}
			return t.WSDebuggerID, t.URL, nil
		}
	}
	return "", "", fmt.Errorf("tab %q not found", wantID)
}

func (e *browserEngine) runCDPAction(ctx context.Context, cdp *cdpClient, wsURL, action string, params map[string]any) (any, error) {
	evalJS := func(expr string) (string, error) {
		raw, err := cdp.CallTab(ctx, wsURL, "Runtime.evaluate", map[string]any{
			"expression":    expr,
			"returnByValue": true,
		})
		if err != nil {
			return "", err
		}
		var env struct {
			Result struct {
				Value any `json:"value"`
			} `json:"result"`
		}
		_ = json.Unmarshal(raw, &env)
		if s, ok := env.Result.Value.(string); ok {
			return s, nil
		}
		b, _ := json.Marshal(env.Result.Value)
		return string(b), nil
	}

	switch action {
	case "navigate":
		targetURL, _ := params["url"].(string)
		raw, err := cdp.CallTab(ctx, wsURL, "Page.navigate", map[string]any{"url": targetURL})
		return map[string]any{"transport": string(modeHeadless), "result": json.RawMessage(raw)}, err

	case "snapshot":
		s, err := evalJS(numberedSnapshotJS)
		if err != nil {
			return nil, err
		}
		var snap PageSnapshot
		if err := json.Unmarshal([]byte(s), &snap); err != nil {
			return map[string]any{"transport": string(modeHeadless), "raw": s}, nil
		}
		return map[string]any{"transport": string(modeHeadless), "snapshot": snap}, nil

	case "click":
		idx := intParam(params, "index")
		expr := fmt.Sprintf(`(() => { const el = document.querySelector('[data-mycode-idx="%d"]'); if (!el) return 'not_found'; el.click(); return 'clicked'; })()`, idx)
		val, err := evalJS(expr)
		return map[string]any{"transport": string(modeHeadless), "status": val}, err

	case "type":
		idx := intParam(params, "index")
		text, _ := params["text"].(string)
		quoted, _ := json.Marshal(text)
		expr := fmt.Sprintf(`(() => { const el = document.querySelector('[data-mycode-idx="%d"]'); if (!el) return 'not_found'; el.focus(); el.value = %s; el.dispatchEvent(new Event('input', {bubbles:true})); return 'typed'; })()`, idx, string(quoted))
		val, err := evalJS(expr)
		return map[string]any{"transport": string(modeHeadless), "status": val}, err

	case "select":
		idx := intParam(params, "index")
		value, _ := params["value"].(string)
		quoted, _ := json.Marshal(value)
		expr := fmt.Sprintf(`(() => { const el = document.querySelector('[data-mycode-idx="%d"]'); if (!el) return 'not_found'; el.value = %s; el.dispatchEvent(new Event('change', {bubbles:true})); return 'selected'; })()`, idx, string(quoted))
		val, err := evalJS(expr)
		return map[string]any{"transport": string(modeHeadless), "status": val}, err

	case "scroll":
		dy := intParam(params, "delta_y")
		if dy == 0 {
			dy = 500
		}
		expr := fmt.Sprintf(`(() => { window.scrollBy(0, %d); return String(window.scrollY); })()`, dy)
		val, err := evalJS(expr)
		return map[string]any{"transport": string(modeHeadless), "scroll_y": val}, err

	case "key":
		keyName, _ := params["key"].(string)
		_, err := cdp.CallTab(ctx, wsURL, "Input.dispatchKeyEvent", map[string]any{"type": "keyDown", "key": keyName})
		return map[string]any{"transport": string(modeHeadless), "key": keyName}, err

	case "read":
		val, err := evalJS(`document.body ? document.body.innerText.slice(0, 12000) : ""`)
		return map[string]any{"transport": string(modeHeadless), "text": val}, err

	case "eval":
		expr, _ := params["expression"].(string)
		val, err := evalJS(expr)
		return map[string]any{"transport": string(modeHeadless), "value": val}, err

	case "screenshot":
		raw, err := cdp.CallTab(ctx, wsURL, "Page.captureScreenshot", map[string]any{"format": "png"})
		return map[string]any{"transport": string(modeHeadless), "screenshot": json.RawMessage(raw)}, err

	default:
		return nil, fmt.Errorf("unsupported browser action %q", action)
	}
}

func intParam(params map[string]any, key string) int {
	switch v := params[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	default:
		return 0
	}
}

func sortedOrigins(m map[string]originPolicy) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
