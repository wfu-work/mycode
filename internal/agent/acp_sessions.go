package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

type acpInitialization struct {
	Meta struct {
		Steering struct {
			Supported bool `json:"supported"`
		} `json:"steering"`
	} `json:"_meta"`
}

func isBuiltinACPCLISession(provider Provider) bool {
	switch provider {
	case ProviderOhMyPi, ProviderCodeBuddy, ProviderCursor, ProviderCopilot, ProviderQwen, ProviderKiro, ProviderCline:
		return true
	}
	return false
}

func supportsACPCLISessions(provider Provider) bool {
	if isBuiltinACPCLISession(provider) {
		return true
	}
	if defaultRegReady.Load() {
		if prov, ok := DefaultRegistry().Get(provider); ok && isExternalProvider(prov) {
			if cap, ok := prov.(acpSessionCapable); ok && cap.usesACPSessionProtocol() {
				return true
			}
		}
	}
	return false
}

func (w *acpPersistentWorker) initialize(ctx context.Context, provider Provider) (acpInitialization, error) {
	var init acpInitialization
	capabilities := acpClientCapabilities()
	if provider == ProviderCursor {
		capabilities["_meta"] = cursorModelCapabilities()
	}
	resp, err := w.callRPC(ctx, "initialize", map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": capabilities,
		"clientInfo":         map[string]string{"name": "mycode", "version": "1.0.0"},
	})
	if err == nil && resp.Error != nil && resp.Error.Code == -32602 {
		// Strict ACP v1 servers predating elicitation reject unknown clientCapabilities keys.
		fallbackCaps := map[string]any{}
		if provider == ProviderCursor {
			fallbackCaps["_meta"] = cursorModelCapabilities()
		}
		resp, err = w.callRPC(ctx, "initialize", map[string]any{
			"protocolVersion":    1,
			"clientCapabilities": fallbackCaps,
			"clientInfo":         map[string]string{"name": "mycode", "version": "1.0.0"},
		})
	}
	if err != nil {
		return init, fmt.Errorf("%s initialize failed: %w", w.label, err)
	}
	if resp.Error != nil {
		return init, fmt.Errorf("%s initialize: %s", w.label, resp.Error.Message)
	}
	// Some older agents omit capabilities. They can still run ordinary prompts.
	_ = json.Unmarshal(resp.Result, &init)
	return init, nil
}

func (w *acpPersistentWorker) steer(ctx context.Context, sessionID, prompt string, images []string) bool {
	resp, err := w.callRPC(ctx, "_session/steering", map[string]any{
		"sessionId": sessionID,
		"prompt":    buildACPPromptBlocks(prompt, images),
	})
	if err != nil || resp.Error != nil {
		return false
	}
	var result struct {
		Outcome string `json:"outcome"`
	}
	return json.Unmarshal(resp.Result, &result) == nil && result.Outcome == "injected"
}

func (r acpSessionResult) configOption(id string) acpConfigOptionEntry {
	for _, option := range r.ConfigOptions {
		if option.ID == id || option.Category == id {
			return option
		}
	}
	return acpConfigOptionEntry{}
}

func (o acpConfigOptionEntry) value() string {
	var value string
	_ = json.Unmarshal(o.CurrentValue, &value)
	return value
}

func (r *acpSessionResult) setConfigOptions(options []acpConfigOptionEntry) {
	r.ConfigOptions = options
	if mode := r.configOption("mode").value(); mode != "" {
		r.reportedMode = PermissionMode(mode)
	}
}

func (r acpSessionResult) contextWindow() ContextWindowConfig {
	option := r.configOption("context_window")
	window := ContextWindowConfig{Current: option.value()}
	for _, item := range option.allOptions() {
		value := strings.TrimSpace(item.Value)
		if value == "" || slices.ContainsFunc(window.Choices, func(choice ContextWindowChoice) bool {
			return choice.Value == value
		}) {
			continue
		}
		window.Choices = append(window.Choices, ContextWindowChoice{Value: value, Label: firstNonEmpty(item.Name, item.Label, value)})
	}
	return window
}

func (r acpSessionResult) hermesTiers() []ServiceTier {
	var tiers []ServiceTier
	for _, item := range r.configOption("service_tier").allOptions() {
		tiers = appendTier(tiers, ServiceTier{ID: item.Value, Name: firstNonEmpty(item.Name, item.Label)})
	}
	return tiers
}

func (r acpSessionResult) configEvent(provider Provider) Event {
	mode := firstNonEmpty(string(r.reportedMode), r.configOption("mode").value(), string(r.Modes.CurrentModeID))
	config := &SessionConfig{Mode: PermissionMode(mode)}
	if provider == ProviderHermes {
		config.ServiceTiers = r.hermesTiers()
		config.CurrentTier = r.configOption("service_tier").value()
	}
	if provider == ProviderCodeBuddy {
		window := r.contextWindow()
		config.ContextWindow = &window
	}
	return Event{Kind: EventSessionConfig, SessionID: r.SessionID, SessionConfig: config}
}

func (w *acpPersistentWorker) updateSessionConfig(sessionID string, upd acpUpdate) *acpSessionResult {
	for {
		current := w.session.Load()
		if current == nil || sessionID != current.SessionID {
			return nil
		}
		next := *current
		switch upd.SessionUpdate {
		case "current_mode_update":
			if upd.CurrentModeID == "" {
				return nil
			}
			next.reportedMode = upd.CurrentModeID
		case "config_option_update":
			if upd.ConfigOptions == nil {
				return nil
			}
			next.setConfigOptions(upd.ConfigOptions)
		}
		if w.session.CompareAndSwap(current, &next) {
			return &next
		}
	}
}
