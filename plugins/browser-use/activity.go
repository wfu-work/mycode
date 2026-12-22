package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"
)

// The opt-in MCP adapter supplies a specific tab ID after opening its own
// headless tab. Never fall back to the current foreground tab.
type activityReply struct {
	TabID  string `json:"tab_id"`
	Result any    `json:"result,omitempty"`
	Image  string `json:"image,omitempty"`
	Paused bool   `json:"paused,omitempty"`
}

func (e *browserEngine) activity(ctx context.Context, p map[string]any) (activityReply, error) {
	var reply activityReply
	action, _ := p["action"].(string)
	id, _ := p["tab_id"].(string)
	switch action {
	case "open", "navigate", "scroll", "click", "snapshot", "screenshot":
	default:
		return reply, errors.New("unsupported browser activity")
	}
	if action != "open" && id == "" {
		return reply, errors.New("browser activity requires a tab")
	}
	e.mu.RLock()
	enabled := e.cfg.HeadlessEnabled && e.cfg.Mode != modeUser
	e.mu.RUnlock()
	if !enabled {
		return reply, errors.New("headless browser unavailable")
	}
	cdp := e.cdp(ctx)
	target, _ := p["url"].(string)
	var origin string
	var err error
	if action == "open" || action == "navigate" {
		if origin, err = e.CheckOrigin(target); err != nil {
			e.recordAudit(string(modeHeadless), action, origin, "blocked", err.Error())
			return reply, err
		}
	}
	if action == "open" {
		tab, err := cdp.OpenTab(ctx, target)
		if err != nil {
			return reply, err
		}
		id = tab.ID
		if id == "" {
			return reply, errors.New("missing headless tab id")
		}
		p["tab_id"] = id
	}
	reply.TabID = id
	reply.Result = map[string]string{"status": action}
	if action != "open" && action != "screenshot" {
		ws, current, err := e.resolveTabWS(ctx, cdp, p)
		if err != nil {
			return reply, err
		}
		if action != "navigate" {
			if origin, err = e.CheckOrigin(current); err != nil {
				return reply, err
			}
		}
		reply.Result, err = e.runCDPAction(ctx, cdp, ws, action, p)
		if err != nil {
			return reply, err
		}
	}
	e.recordAudit(string(modeHeadless), action, origin, "ok", "session tab")
	if capture, _ := p["capture"].(bool); !capture {
		return reply, nil
	}

	// A failed preview must not turn a successful click into a retriable action.
	previewCtx, cancel := context.WithTimeout(ctx, 2200*time.Millisecond)
	defer cancel()
	if action != "screenshot" && action != "snapshot" {
		select {
		case <-previewCtx.Done():
			return reply, nil
		case <-time.After(120 * time.Millisecond):
		}
	}
	ws, page, err := e.resolveTabWS(previewCtx, cdp, p)
	if err != nil {
		if action == "screenshot" {
			return reply, err
		}
		return reply, nil
	}
	if action == "navigate" || action == "open" {
		// Wait briefly for the target to replace about:blank or the prior page.
		for attempt := 0; attempt < 6 && (page == "" || page == "about:blank"); attempt++ {
			select {
			case <-previewCtx.Done():
				return reply, nil
			case <-time.After(100 * time.Millisecond):
			}
			ws, page, err = e.resolveTabWS(previewCtx, cdp, p)
			if err != nil {
				return reply, nil
			}
		}
	}
	if !e.canPreviewPage(previewCtx, cdp, ws, page) {
		reply.Paused = true
		reply.Result = nil
		return reply, nil
	}
	raw, err := cdp.CallTab(previewCtx, ws, "Page.captureScreenshot", map[string]any{"format": "jpeg", "quality": 76, "captureBeyondViewport": false})
	if err != nil {
		return reply, nil
	}
	var data struct {
		Data string `json:"data"`
	}
	if json.Unmarshal(raw, &data) != nil || len(data.Data) > 16<<20 {
		return reply, nil
	}
	if !e.canPreviewPage(previewCtx, cdp, ws, page) {
		reply.Paused = true
		reply.Result = nil
		return reply, nil
	}
	reply.Image = data.Data
	return reply, nil
}

// Recheck the actual document both before and after capture. A redirect,
// password prompt or missing document invalidates the entire picture.
func (e *browserEngine) canPreviewPage(ctx context.Context, cdp *cdpClient, ws, page string) bool {
	u, err := url.Parse(page)
	if err != nil || u.User != nil || u.Hostname() == "" {
		return false
	}
	if _, err = e.CheckOrigin(page); err != nil {
		return false
	}
	for _, word := range []string{"password", "login", "signin", "sign-in", "checkout", "payment", "token", "secret", "otp", "oauth", "authorize", "2fa"} {
		if strings.Contains(strings.ToLower(page), word) {
			return false
		}
	}
	const probe = `(() => {
  if (document.readyState === "loading" || !document.body ||
      document.querySelector('input[type=password],input[autocomplete="one-time-code"],input[autocomplete^="cc-"],input[autocomplete*="password"],iframe')) return "";
  return location.href;
 })()`
	raw, err := cdp.CallTab(ctx, ws, "Runtime.evaluate", map[string]any{"expression": probe, "returnByValue": true})
	if err != nil {
		return false
	}
	var doc struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	return json.Unmarshal(raw, &doc) == nil && doc.Result.Value == page
}
