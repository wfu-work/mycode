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
	Mode           browserMode
	ExtensionURL   string
	CDPEndpoint    string
	DefaultPolicy  originPolicy
	OriginPolicies map[string]originPolicy
}

type browserEngine struct {
	mu     sync.RWMutex
	cfg    browserConfig
	client *http.Client
	audit  []auditEntry
}

func newBrowserEngine() *browserEngine {
	return &browserEngine{
		cfg: browserConfig{
			Mode:          modeAuto,
			ExtensionURL:  "http://127.0.0.1:9333",
			CDPEndpoint:   "http://127.0.0.1:9222",
			DefaultPolicy: policyAsk,
			OriginPolicies: map[string]originPolicy{
				"http://127.0.0.1": policyAllow,
				"http://localhost": policyAllow,
			},
		},
		client: &http.Client{Timeout: 8 * time.Second},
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
		case modeAuto, modeUser, modeHeadless:
			e.cfg.Mode = browserMode(strings.ToLower(strings.TrimSpace(v)))
		}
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

func normalizeOrigin(rawURL string) (string, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return "", errors.New("empty url")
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

// CheckOrigin enforces per-origin approval policies and blocks unsafe schemes.
func (e *browserEngine) CheckOrigin(rawURL string) (string, error) {
	if strings.EqualFold(strings.TrimSpace(rawURL), "about:blank") {
		return "about:blank", nil
	}
	origin, err := normalizeOrigin(rawURL)
	if err != nil {
		return "", fmt.Errorf("origin_denied: %w", err)
	}

	e.mu.RLock()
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
		pol = e.cfg.DefaultPolicy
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

// resolveBackend selects `user` extension bridge or `headless` CDP based on mode.
func (e *browserEngine) resolveBackend(ctx context.Context) (browserMode, error) {
	e.mu.RLock()
	cfg := e.cfg
	hc := e.client
	e.mu.RUnlock()

	switch cfg.Mode {
	case modeUser:
		return modeUser, nil
	case modeHeadless:
		return modeHeadless, nil
	default: // modeAuto
		if cfg.ExtensionURL != "" {
			hctx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
			req, err := http.NewRequestWithContext(hctx, http.MethodGet, cfg.ExtensionURL+"/health", nil)
			if err == nil {
				resp, err := hc.Do(req)
				cancel()
				if err == nil {
					_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 512))
					resp.Body.Close()
					if resp.StatusCode == http.StatusOK {
						return modeUser, nil
					}
				}
			} else {
				cancel()
			}
		}
		return modeHeadless, nil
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

func (e *browserEngine) cdp() *cdpClient {
	e.mu.RLock()
	ep := e.cfg.CDPEndpoint
	hc := e.client
	e.mu.RUnlock()
	return newCDPClient(ep, hc)
}

func (e *browserEngine) Execute(ctx context.Context, action string, params map[string]any) (any, error) {
	if params == nil {
		params = map[string]any{}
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
	cdp := e.cdp()
	switch action {
	case "tabs":
		tabs, err := cdp.ListTabs(ctx)
		if err != nil {
			e.recordAudit(string(mode), action, "", "error", err.Error())
			return nil, err
		}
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
