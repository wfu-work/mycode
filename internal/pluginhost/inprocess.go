package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
)

// ViewRequest describes a page, inspector panel, settings tab, or named slot render request.
type ViewRequest struct {
	ViewID    string         `json:"view_id"`
	Kind      string         `json:"kind"` // "page" | "inspector" | "slot" | "settings"
	Route     string         `json:"route,omitempty"`
	PanelID   string         `json:"panel_id,omitempty"`
	SlotID    sdui.SlotID    `json:"slot_id,omitempty"`
	ContextID string         `json:"context_id,omitempty"`
	Params    map[string]any `json:"params,omitempty"`
}

// InProcessHandler allows registering Go plugins directly inside Manager (L0) for
// Core built-in adapters, progressive migration, and deterministic unit tests while
// preserving full permission gating, SDUI validation, and SafeMode semantics.
type InProcessHandler struct {
	HookStages        []plugin.HookStage
	EvaluateHook      func(ctx context.Context, req plugin.HookRequest) (*plugin.HookDecision, error)
	RenderView        func(ctx context.Context, req ViewRequest) (*sdui.UIResponse, error)
	HandleEvent       func(ctx context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error)
	GetPatches        func(ctx context.Context) ([]sdui.UIPatch, error)
	RunCron           func(ctx context.Context, taskName string) error
	Health            func(ctx context.Context) error
	SearchMentions    func(ctx context.Context, req plugin.MentionSearchRequest) ([]plugin.MentionItem, error)
	ResolveMention    func(ctx context.Context, req plugin.MentionResolveRequest) (*plugin.MentionResolveResponse, error)
	RenderToolOutput  func(ctx context.Context, req plugin.ToolOutputRenderRequest) (*plugin.ToolOutputRenderResponse, error)
	InvokeComposerCmd func(ctx context.Context, req plugin.ComposerCommandInvokeRequest) (*plugin.ComposerCommandInvokeResponse, error)
	CallRPC           func(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, error)
}

// RegisterInProcessPlugin installs and activates an L0 in-process plugin directly in Manager.
func (m *Manager) RegisterInProcessPlugin(ctx context.Context, installed plugin.InstalledPlugin, handler *InProcessHandler) error {
	if installed.ID == "" {
		installed.ID = installed.Manifest.ID
	}
	if installed.ID == "" {
		return errors.New("pluginhost: in-process plugin ID is required")
	}
	if handler == nil {
		handler = &InProcessHandler{}
	}
	if installed.Manifest.ID == "" {
		installed.Manifest.ID = installed.ID
	}
	if len(installed.Manifest.Name) == 0 {
		installed.Manifest.Name = sdui.LocalizedText{"en": installed.ID}
	}
	if installed.Manifest.Version == "" {
		installed.Manifest.Version = "0.1.0-builtin"
	}
	if installed.Manifest.Runtime == "" {
		installed.Manifest.Runtime = plugin.RuntimeInProcess
	}
	if installed.CurrentVersion == "" {
		installed.CurrentVersion = installed.Manifest.Version
	}
	if installed.Source == "" {
		installed.Source = "builtin"
	}
	now := time.Now().UTC()
	if installed.InstalledAt.IsZero() {
		installed.InstalledAt = now
	}
	installed.UpdatedAt = now
	if installed.Enabled {
		if handler.Health != nil {
			if err := handler.Health(ctx); err != nil {
				return err
			}
		}
		installed.State = plugin.StateRunning
	} else {
		installed.State = plugin.StateDisabled
	}

	if err := m.store.UpsertPlugin(ctx, &installed); err != nil {
		return err
	}

	m.mu.Lock()
	m.inProcess[installed.ID] = handler
	m.installed[installed.ID] = cloneInstalled(installed)
	m.ensureLogBufLocked(installed.ID)
	m.mu.Unlock()

	if installed.Enabled && m.allowsCron() && hasPermission(&installed, plugin.PermCronTask) && len(installed.Manifest.CronTasks) > 0 {
		if err := m.cron.RegisterPlugin(installed.ID, installed.Manifest.CronTasks); err != nil {
			return err
		}
	}
	m.notifyChanged(true)
	return nil
}
