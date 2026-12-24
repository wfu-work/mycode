package mycodeui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"mycode/internal/components"
	"mycode/internal/contract/plugin"
	uisdui "mycode/internal/ui/sdui"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const maxPluginToolViews = 128

type toolRenderEntry struct {
	fingerprint string
	pluginID    string
	title       string
	handled     bool
	lastUsed    uint64
	loading     *ui.Signal[bool]
	ready       *ui.Signal[bool]
	rawMode     *ui.Signal[bool]
	vs          *uisdui.ViewState
}

func (a *App) trimPluginToolViews(keepKey string) {
	for len(a.pluginUI.toolViews) > maxPluginToolViews {
		var oldestKey string
		var oldestUsed uint64
		for key, entry := range a.pluginUI.toolViews {
			if key == keepKey || entry == nil {
				continue
			}
			if entry.loading != nil && entry.loading.Peek() {
				continue
			}
			if oldestKey == "" || entry.lastUsed < oldestUsed {
				oldestKey, oldestUsed = key, entry.lastUsed
			}
		}
		if oldestKey == "" {
			// Fall back to evicting the oldest entry even if all are loading.
			for key, entry := range a.pluginUI.toolViews {
				if key == keepKey {
					continue
				}
				var used uint64
				if entry != nil {
					used = entry.lastUsed
				}
				if oldestKey == "" || used < oldestUsed {
					oldestKey, oldestUsed = key, used
				}
			}
		}
		if oldestKey == "" {
			return
		}
		delete(a.pluginUI.toolViews, oldestKey)
	}
}

func (a *App) ensureToolRenderEntry(pane *ChatPane, t *Thread, item *ToolCallItem, detailText string) *toolRenderEntry {
	if a.Plugins == nil || a.Plugins.SafeMode() || item == nil || strings.TrimSpace(detailText) == "" {
		return nil
	}
	if len(a.Plugins.ToolOutputRenderers()) == 0 {
		return nil
	}
	cacheKey := pane.ID + ":" + item.ID
	fp := fmt.Sprintf("%d:%v:%s", len(detailText), item.Failed, item.Label)

	if a.pluginUI.toolViews == nil {
		a.pluginUI.toolViews = make(map[string]*toolRenderEntry)
	}
	a.pluginUI.toolViewClock++
	entry, ok := a.pluginUI.toolViews[cacheKey]
	if ok && entry.fingerprint == fp {
		entry.lastUsed = a.pluginUI.toolViewClock
		return entry
	}
	entry = &toolRenderEntry{
		fingerprint: fp,
		lastUsed:    a.pluginUI.toolViewClock,
		loading:     ui.NewSignal(false),
		ready:       ui.NewSignal(false),
		rawMode:     ui.NewSignal(false),
	}
	a.pluginUI.toolViews[cacheKey] = entry
	a.trimPluginToolViews(cacheKey)

	workDir := ""
	if t != nil {
		workDir = t.WorktreePath
	}
	req := plugin.ToolOutputRenderRequest{
		ToolID:       item.ID,
		ToolName:     item.Label,
		ToolKind:     item.Kind,
		Command:      item.command,
		Output:       detailText,
		ExitCode:     item.ExitCode,
		Failed:       item.Failed,
		WorktreePath: workDir,
	}

	applyRes := func(pid string, resp *plugin.ToolOutputRenderResponse, matched bool) {
		entry.loading.Set(false)
		if !matched || resp == nil || !resp.Handled || resp.Root == nil {
			entry.handled = false
			entry.ready.Set(true)
			return
		}
		entry.pluginID = pid
		entry.title = resp.Title
		entry.handled = true
		vs := uisdui.NewViewState("tool:"+cacheKey, pid, "tool:"+item.ID)
		vs.Root.Set(resp.Root)
		entry.vs = vs
		entry.ready.Set(true)
	}

	mgr := a.Plugins
	if a.Win != nil {
		entry.loading.Set(true)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			pid, resp, matched := mgr.RenderToolOutput(ctx, req)
			cancel()
			a.runOnUI(func() {
				applyRes(pid, resp, matched)
			})
		}()
		return entry
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	pid, resp, matched := mgr.RenderToolOutput(ctx, req)
	cancel()
	applyRes(pid, resp, matched)
	return entry
}

// renderPluginToolOutputHeader renders the pinned header bar (title, plugin badge,
// and instant Formatted <-> Raw toggle) above a plugin-rendered tool output body.
func (a *App) renderPluginToolOutputHeader(pal components.Palette, pane *ChatPane, item *ToolCallItem, entry *toolRenderEntry) {
	if entry == nil || !entry.handled {
		return
	}
	raw := entry.rawMode.Get()
	ui.Row().Key("tool-sdui-hdr-"+pane.ID+"-"+item.ID).Style(
		style.Width(style.Fill),
		style.Align(style.Center),
		style.Justify(style.SpaceBetween),
		style.Padding(7, 12),
		style.BorderWidth(0, 0, 1, 0),
		style.BorderColor(pal.BorderSubtle),
		style.Gap(8),
	).Children(func() {
		ui.Row().Style(style.Gap(6), style.Align(style.Center), style.MinWidth(0)).Children(func() {
			if entry.title != "" {
				ui.Text(entry.title).Style(style.FontSize(11.5), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text), style.SingleLine(true))
			}
			components.Badge(pal.SurfaceMuted, pal.TextMuted, entry.pluginID)
		})
		toggleLabel := a.t("chat.toolRaw")
		if raw {
			toggleLabel = a.t("chat.toolFormatted")
		}
		components.GhostButton(pal, toggleLabel, nil, pal.TextSecondary, false).
			Key("tool-sdui-toggle-" + pane.ID + "-" + item.ID).
			OnClick(func() {
				entry.rawMode.Set(!entry.rawMode.Peek())
			})
	})
}

// renderPluginToolOutputBody renders the validated Arc SDUI tree for a
// plugin-handled tool call.
func (a *App) renderPluginToolOutputBody(pal components.Palette, pane *ChatPane, item *ToolCallItem, entry *toolRenderEntry) {
	if entry == nil || !entry.handled || entry.vs == nil || entry.vs.Root.Get() == nil {
		return
	}
	opts := a.buildSDUIRenderOptions(pal, "tool:"+pane.ID+":"+item.ID, entry.pluginID, "tool:"+item.ID, item.ID, entry.vs)
	uisdui.RenderNode(opts, entry.vs.Root.Get())
}
