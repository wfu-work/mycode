// Package sdui defines MyCode's frozen Arc Server/Plugin-Driven Native UI
// (SDUI) schema, named workspace slots, declarative UI patches, host actions,
// and interaction events.
//
// This package must remain 100% pure Go standard library (zero external or
// MyGo dependencies) so host UI, headless pluginhost, remote APIs, and
// external SDKs share an identical wire contract.
package sdui

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// Hard structural safety bounds enforced by the SDUI broker and native renderer.
const (
	MaxTreeNodes = 2000
	MaxTreeDepth = 24
)

// ProtectedSurfaceIDs lists immutable host security surfaces that NO plugin
// slot, page, or UI patch is permitted to override, hide, or intercept.
var ProtectedSurfaceIDs = map[string]bool{
	"security:approval_gate":            true,
	"security:plugin_permission_review": true,
	"security:plugin_uninstall_confirm": true,
	"security:plugin_rollback_confirm":  true,
	"security:worktree_delete_confirm":  true,
	"security:remote_pairing_qr":        true,
	"security:app_update_verify":        true,
}

// IsProtectedSurface reports whether id targets a protected host security surface.
func IsProtectedSurface(id string) bool {
	norm := strings.TrimSpace(id)
	if norm == "" {
		return false
	}
	if ProtectedSurfaceIDs[norm] {
		return true
	}
	norm = strings.TrimPrefix(norm, "v1:")
	norm = strings.TrimPrefix(norm, "slot:")
	return ProtectedSurfaceIDs[norm]
}

// LocalizedText maps BCP-47 locale tags (e.g. "en", "zh-Hans", "ja") to
// localized display strings. Plugins are encouraged to provide at least "en".
type LocalizedText map[string]string

// Resolve selects the best matching localized text for locale, falling back
// through canonical tag normalization, primary language prefix, "en", the
// lexicographically first non-empty entry, and finally fallback.
func (lt LocalizedText) Resolve(locale, fallback string) string {
	if len(lt) == 0 {
		return fallback
	}
	tryKeys := candidateLocaleKeys(locale)
	for _, k := range tryKeys {
		if v := strings.TrimSpace(lt[k]); v != "" {
			return v
		}
	}
	// Case-insensitive pass for manifests using non-canonical casing (e.g. zh-hans).
	lowerIndex := make(map[string]string, len(lt))
	for k, v := range lt {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			lowerIndex[strings.ToLower(strings.TrimSpace(k))] = trimmed
		}
	}
	for _, k := range tryKeys {
		if v := lowerIndex[strings.ToLower(k)]; v != "" {
			return v
		}
	}
	if v := lowerIndex["en"]; v != "" {
		return v
	}
	if fallback != "" {
		return fallback
	}
	keys := make([]string, 0, len(lt))
	for k := range lt {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if v := strings.TrimSpace(lt[k]); v != "" {
			return v
		}
	}
	return ""
}

func candidateLocaleKeys(raw string) []string {
	loc := strings.ReplaceAll(strings.TrimSpace(raw), "_", "-")
	if loc == "" {
		return []string{"en"}
	}
	out := []string{loc}
	lower := strings.ToLower(loc)
	switch {
	case strings.HasPrefix(lower, "zh-hant") || strings.HasPrefix(lower, "zh-tw") || strings.HasPrefix(lower, "zh-hk") || strings.HasPrefix(lower, "zh-mo"):
		out = append(out, "zh-Hant", "zh")
	case strings.HasPrefix(lower, "zh"):
		out = append(out, "zh-Hans", "zh")
	}
	if i := strings.IndexByte(loc, '-'); i > 0 {
		out = append(out, loc[:i])
	}
	out = append(out, "en")
	return out
}

// NodeKind enumerates MyCode's 32 Arc-faithful native GPU UI primitives.
type NodeKind string

const (
	// Layout primitives (9)
	NodeColumn    NodeKind = "column"
	NodeRow       NodeKind = "row"
	NodeGrid      NodeKind = "grid"
	NodeSplitPane NodeKind = "split_pane"
	NodeScroll    NodeKind = "scroll"
	NodeCard      NodeKind = "card"
	NodeInset     NodeKind = "inset"
	NodeDivider   NodeKind = "divider"
	NodeSpacer    NodeKind = "spacer"

	// Data display primitives (13)
	NodeText        NodeKind = "text"
	NodeKpiMetric   NodeKind = "kpi_metric"
	NodeStatusPill  NodeKind = "status_pill"
	NodeBadge       NodeKind = "badge"
	NodeKeyValueRow NodeKind = "key_value_row"
	NodeListItem    NodeKind = "list_item"
	NodeDataTable   NodeKind = "data_table"
	NodeProgress    NodeKind = "progress"
	NodeStackedBar  NodeKind = "stacked_bar"
	NodeBarChart    NodeKind = "bar_chart"
	NodeMarkdown    NodeKind = "markdown"
	NodeEmptyState  NodeKind = "empty_state"
	NodeImage       NodeKind = "image"

	// MyCode developer-specific primitives (4)
	NodeCodeBlock   NodeKind = "code_block"
	NodeDiffViewer  NodeKind = "diff_viewer"
	NodeFileChip    NodeKind = "file_chip"
	NodeCollapsible NodeKind = "collapsible"

	// Interactive & form primitives (6)
	NodeButton      NodeKind = "button"
	NodeSegmented   NodeKind = "segmented"
	NodeSwitch      NodeKind = "switch"
	NodeInput       NodeKind = "input"
	NodeSecretInput NodeKind = "secret_input"
	NodeSelect      NodeKind = "select"
)

var validNodeKinds = map[NodeKind]bool{
	NodeColumn:      true,
	NodeRow:         true,
	NodeGrid:        true,
	NodeSplitPane:   true,
	NodeScroll:      true,
	NodeCard:        true,
	NodeInset:       true,
	NodeDivider:     true,
	NodeSpacer:      true,
	NodeText:        true,
	NodeKpiMetric:   true,
	NodeStatusPill:  true,
	NodeBadge:       true,
	NodeKeyValueRow: true,
	NodeListItem:    true,
	NodeDataTable:   true,
	NodeProgress:    true,
	NodeStackedBar:  true,
	NodeBarChart:    true,
	NodeMarkdown:    true,
	NodeEmptyState:  true,
	NodeImage:       true,
	NodeCodeBlock:   true,
	NodeDiffViewer:  true,
	NodeFileChip:    true,
	NodeCollapsible: true,
	NodeButton:      true,
	NodeSegmented:   true,
	NodeSwitch:      true,
	NodeInput:       true,
	NodeSecretInput: true,
	NodeSelect:      true,
}

// ValidNodeKind reports whether k is a supported Arc SDUI primitive.
func ValidNodeKind(k NodeKind) bool {
	return validNodeKinds[k]
}

// Tone aligns plugin visual accents with MyCode's semantic OKLCH palette.
type Tone string

const (
	ToneNeutral Tone = "neutral"
	ToneAccent  Tone = "accent"
	ToneSuccess Tone = "success"
	ToneWarning Tone = "warning"
	ToneDanger  Tone = "danger"
)

// SlotID identifies stable named injection points exposed by MyCode's desktop shell.
type SlotID string

const (
	SlotTopBarRightActions SlotID = "topbar.right.actions"

	SlotSidebarTopWidget     SlotID = "sidebar.top_widget"
	SlotSidebarSections      SlotID = "sidebar.sections"
	SlotSidebarRepoBadges    SlotID = "sidebar.repo.badges"
	SlotSidebarWorktreeBadge SlotID = "sidebar.worktree.badges"
	SlotSidebarSessionBadges SlotID = "sidebar.session.badges"
	SlotSidebarFooterWidgets SlotID = "sidebar.footer.widgets"

	SlotChatSubheaderActions SlotID = "chat.subheader.actions"
	SlotChatBanner           SlotID = "chat.banner"
	SlotChatMessageFooter    SlotID = "chat.message.footer"
	SlotChatComposerToolbar  SlotID = "chat.composer.toolbar"
	SlotChatComposerChips    SlotID = "chat.composer.chips"

	SlotDiffFileActions SlotID = "diff.file.actions"
)

// Well-known top-bar telemetry metric keys used by MyCode's host-level slot
// deduplication. When multiple plugins render into SlotTopBarRightActions,
// higher-priority plugins claim their metric keys and duplicate segments or
// single-metric capsules from lower-priority plugins are omitted automatically.
const (
	MetricKeyRunningCount = "running_count"
	MetricKeyStepSpeed    = "step_speed"
	MetricKeyStepTTFT     = "step_ttft"
	MetricKeyContextUsage = "context_usage"
)

// UINode is a recursive declarative Arc UI component rendered natively via MyGo 1.0 signals.
type UINode struct {
	ID       string         `json:"id,omitempty"`
	Kind     NodeKind       `json:"kind"`
	Props    map[string]any `json:"props,omitempty"`
	ActionID string         `json:"action_id,omitempty"`
	BindKey  string         `json:"bind_key,omitempty"`
	Tone     Tone           `json:"tone,omitempty"`
	Children []UINode       `json:"children,omitempty"`
}

// PageDeclaration registers a full-pane plugin view mountable as a first-class ChatTab
// (supporting pinning, tab color swatches, and 4-way split panes). When SidebarNav is
// true, MyCode also mounts a primary navigation entry directly below "New Chat" in the
// main workspace sidebar while the plugin is enabled.
type PageDeclaration struct {
	ID         string        `json:"id"`
	PluginID   string        `json:"plugin_id,omitempty"`
	Route      string        `json:"route"`
	Title      LocalizedText `json:"title"`
	Icon       string        `json:"icon,omitempty"`
	IconSVG    string        `json:"icon_svg,omitempty"`
	SidebarNav bool          `json:"sidebar_nav,omitempty"`
	Priority   int           `json:"priority,omitempty"`
}

// InspectorPanelDeclaration registers a panel tab inside the collapsible right-hand Inspector.
type InspectorPanelDeclaration struct {
	ID       string        `json:"id"`
	PluginID string        `json:"plugin_id,omitempty"`
	Title    LocalizedText `json:"title"`
	IconSVG  string        `json:"icon_svg,omitempty"`
	Priority int           `json:"priority,omitempty"`
}

// SettingsTabDeclaration registers a plugin section inside MyCode's Settings nav rail.
type SettingsTabDeclaration struct {
	ID       string        `json:"id"`
	PluginID string        `json:"plugin_id,omitempty"`
	Title    LocalizedText `json:"title"`
	Icon     string        `json:"icon,omitempty"`
	Keywords string        `json:"keywords,omitempty"`
	Priority int           `json:"priority,omitempty"`
}

// SidebarSectionDeclaration registers a collapsible plugin-owned group inside the
// left workspace sidebar (directly below Projects and Chats) rendered with native
// MyCode section chrome. Threads carrying SidebarGroup == ID automatically route
// into this section, and ItemsViewID may contribute additional dynamic rows (e.g.
// multi-bot group rooms).
type SidebarSectionDeclaration struct {
	ID          string        `json:"id"`
	PluginID    string        `json:"plugin_id,omitempty"`
	Title       LocalizedText `json:"title"`
	EmptyText   LocalizedText `json:"empty_text,omitempty"`
	ManageRoute string        `json:"manage_route,omitempty"`
	ManageTitle LocalizedText `json:"manage_title,omitempty"`
	AddViewID   string        `json:"add_view_id,omitempty"`
	AddTitle    LocalizedText `json:"add_title,omitempty"`
	ItemsViewID string        `json:"items_view_id,omitempty"`
	Priority    int           `json:"priority,omitempty"`
}

// SlotDeclaration declares a plugin's contribution to a named host slot.
type SlotDeclaration struct {
	SlotID   SlotID        `json:"slot_id"`
	Title    LocalizedText `json:"title,omitempty"`
	Priority int           `json:"priority,omitempty"`
}

// SlotContribution is the live rendered SDUI subtree returned by a plugin for a slot.
type SlotContribution struct {
	PluginID string        `json:"plugin_id"`
	SlotID   SlotID        `json:"slot_id"`
	Title    LocalizedText `json:"title,omitempty"`
	Priority int           `json:"priority,omitempty"`
	Enabled  bool          `json:"enabled"`
	Root     UINode        `json:"root"`
}

// PatchOp enumerates declarative host UI modifications a plugin may apply.
type PatchOp string

const (
	PatchInsertItem    PatchOp = "insert_item"
	PatchHideItem      PatchOp = "hide_item"
	PatchRenameItem    PatchOp = "rename_item"
	PatchAppendSection PatchOp = "append_section"
	PatchOverrideSlot  PatchOp = "override_slot"
	PatchOverrideTheme PatchOp = "override_theme"
)

// FormFieldSpec describes an injected declarative form field stored in entity extensions.
type FormFieldSpec struct {
	Key        string        `json:"key"`
	Label      LocalizedText `json:"label"`
	Subtitle   LocalizedText `json:"subtitle,omitempty"`
	InputKind  string        `json:"input_kind"` // "text" | "secret" | "number" | "switch" | "select"
	Options    []string      `json:"options,omitempty"`
	DefaultVal any           `json:"default_val,omitempty"`
	Required   bool          `json:"required,omitempty"`
}

// ThemeOverride enables constrained appearance customization honoring Arc contrast guardrails.
type ThemeOverride struct {
	AppName     string `json:"app_name,omitempty"`
	LogoSVG     string `json:"logo_svg,omitempty"`
	AccentLight string `json:"accent_light,omitempty"`
	AccentDark  string `json:"accent_dark,omitempty"`
	FooterText  string `json:"footer_text,omitempty"`
}

// UIPatch is a single declarative host-UI modification contributed by a plugin.
type UIPatch struct {
	ID          string          `json:"id"`
	PluginID    string          `json:"plugin_id,omitempty"`
	Target      string          `json:"target"` // e.g. "v1:sidebar:sections", "v1:form:new_worktree", "v1:theme:brand"
	Op          PatchOp         `json:"op"`
	Priority    int             `json:"priority,omitempty"`
	Enabled     bool            `json:"enabled"`
	Description string          `json:"description,omitempty"`
	AfterID     string          `json:"after_id,omitempty"`
	ItemID      string          `json:"item_id,omitempty"`
	Label       LocalizedText   `json:"label,omitempty"`
	Fields      []FormFieldSpec `json:"fields,omitempty"`
	Theme       *ThemeOverride  `json:"theme,omitempty"`
	Replacement *UINode         `json:"replacement,omitempty"`
}

// ViewRequest identifies a page, inspector, settings tab, section, popover or slot.
type ViewRequest struct {
	ViewID    string         `json:"view_id"`
	Kind      string         `json:"kind"`
	Route     string         `json:"route,omitempty"`
	PanelID   string         `json:"panel_id,omitempty"`
	SlotID    SlotID         `json:"slot_id,omitempty"`
	ContextID string         `json:"context_id,omitempty"`
	Params    map[string]any `json:"params,omitempty"`
}

// UIEvent is dispatched from MyCode's native UI to PluginHost on user interaction.
type UIEvent struct {
	PluginID   string         `json:"plugin_id"`
	ViewID     string         `json:"view_id"`
	ActionID   string         `json:"action_id"`
	ContextID  string         `json:"context_id,omitempty"` // e.g. thread_id, repo_id, file_path
	FormValues map[string]any `json:"form_values,omitempty"`
}

// NodeDelta incrementally mutates a single UINode by ID without replacing the entire tree.
type NodeDelta struct {
	TargetNodeID string  `json:"target_node_id"`
	Op           string  `json:"op"` // "replace" | "remove" | "append_child"
	Node         *UINode `json:"node,omitempty"`
}

// ToastMessage triggers a native top-center MyCode toast notification.
type ToastMessage struct {
	Text     string        `json:"text"`
	TextI18n LocalizedText `json:"text_i18n,omitempty"`
	Tone     Tone          `json:"tone,omitempty"`
}

// FilePreviewTarget opens a workspace file at an optional 1-based line inside the host previewer.
type FilePreviewTarget struct {
	Path string `json:"path"`
	Line int    `json:"line,omitempty"`
}

// PluginTabTarget opens or focuses a plugin page inside a ChatPane tab.
type PluginTabTarget struct {
	PluginID string `json:"plugin_id"`
	Route    string `json:"route"`
	Reload   bool   `json:"reload,omitempty"`
}

// NewSessionTarget opens a zero-warmup native blank chat tab pre-bound to a
// plugin-defined persona or session group. The user's first real prompt creates
// the thread directly inside the plugin's sidebar section with SystemPrompt
// prepended transparently to the agent turn.
type NewSessionTarget struct {
	GroupKey     string   `json:"group_key"`
	PluginID     string   `json:"plugin_id,omitempty"`
	EntityID     string   `json:"entity_id,omitempty"`
	Title        string   `json:"title"`
	Badge        string   `json:"badge,omitempty"`
	Avatar       string   `json:"avatar,omitempty"`
	Subtitle     string   `json:"subtitle,omitempty"`
	SystemPrompt string   `json:"system_prompt,omitempty"`
	Provider     string   `json:"provider,omitempty"`
	ModelID      string   `json:"model_id,omitempty"`
	WorkDir      string   `json:"work_dir,omitempty"`
	Suggestions  []string `json:"suggestions,omitempty"`
}

// InspectorTarget activates a specific panel in the right-hand Inspector.
type InspectorTarget struct {
	PluginID string `json:"plugin_id,omitempty"`
	PanelID  string `json:"panel_id"`
}

// PopoverTarget opens, updates, or toggles a floating plugin popover card.
type PopoverTarget struct {
	PluginID string `json:"plugin_id,omitempty"`
	ViewID   string `json:"view_id"`
	Title    string `json:"title,omitempty"`
	Width    int    `json:"width,omitempty"`
	Anchor   string `json:"anchor,omitempty"` // "" / "top_right" or "sidebar"
}

// UIResponse is returned by a plugin after rendering a view or handling a UIEvent.
type UIResponse struct {
	Root                  *UINode            `json:"root,omitempty"`
	Deltas                []NodeDelta        `json:"deltas,omitempty"`
	Toast                 *ToastMessage      `json:"toast,omitempty"`
	CopyText              string             `json:"copy_text,omitempty"`
	InsertPrompt          string             `json:"insert_prompt,omitempty"`
	QuoteFile             string             `json:"quote_file,omitempty"`
	OpenFilePreview       *FilePreviewTarget `json:"open_file_preview,omitempty"`
	OpenPluginTab         *PluginTabTarget   `json:"open_plugin_tab,omitempty"`
	OpenNewSession        *NewSessionTarget  `json:"open_new_session,omitempty"`
	OpenThreadID          string             `json:"open_thread_id,omitempty"`
	StopThreadID          string             `json:"stop_thread_id,omitempty"`
	OpenInspector         *InspectorTarget   `json:"open_inspector,omitempty"`
	OpenPopover           *PopoverTarget     `json:"open_popover,omitempty"`
	ClosePopover          bool               `json:"close_popover,omitempty"`
	OpenModal             string             `json:"open_modal,omitempty"`
	OpenExternalURL       string             `json:"open_external_url,omitempty"`
	LoadWorkflowDraftJSON string             `json:"load_workflow_draft_json,omitempty"`
	RefreshHost           []string           `json:"refresh_host,omitempty"`
}

// UIManifestBundle aggregates all active plugin UI contributions for the current desktop session.
type UIManifestBundle struct {
	Revision        int64                       `json:"revision"`
	Pages           []PageDeclaration           `json:"pages"`
	InspectorPanels []InspectorPanelDeclaration `json:"inspector_panels"`
	Settings        []SettingsTabDeclaration    `json:"settings"`
	SidebarSections []SidebarSectionDeclaration `json:"sidebar_sections"`
	Slots           []SlotContribution          `json:"slots"`
	Patches         []UIPatch                   `json:"patches"`
	Theme           *ThemeOverride              `json:"theme,omitempty"`
}

// ValidateTree enforces depth, node-count, known-primitive, and protected-surface guardrails.
func ValidateTree(root *UINode) error {
	if root == nil {
		return errors.New("sdui: root node is nil")
	}
	count := 0
	var walk func(n *UINode, depth int) error
	walk = func(n *UINode, depth int) error {
		if depth > MaxTreeDepth {
			return fmt.Errorf("sdui: tree depth %d exceeds limit %d", depth, MaxTreeDepth)
		}
		count++
		if count > MaxTreeNodes {
			return fmt.Errorf("sdui: node count exceeds limit %d", MaxTreeNodes)
		}
		if !ValidNodeKind(n.Kind) {
			return fmt.Errorf("sdui: unsupported node kind %q", n.Kind)
		}
		if IsProtectedSurface(n.ID) {
			return fmt.Errorf("sdui: node id %q targets protected security surface", n.ID)
		}
		for i := range n.Children {
			if err := walk(&n.Children[i], depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	return walk(root, 1)
}

// ValidatePatch rejects malformed patches or any patch targeting protected host security surfaces.
func ValidatePatch(p UIPatch) error {
	if strings.TrimSpace(p.Target) == "" || strings.TrimSpace(string(p.Op)) == "" {
		return errors.New("sdui: patch target and op are required")
	}
	if IsProtectedSurface(p.Target) || IsProtectedSurface(p.ItemID) {
		return fmt.Errorf("sdui: patch %q cannot modify protected surface %q", p.ID, p.Target)
	}
	if p.Replacement != nil {
		if err := ValidateTree(p.Replacement); err != nil {
			return err
		}
	}
	return nil
}
