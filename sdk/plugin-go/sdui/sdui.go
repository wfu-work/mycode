// Package sdui provides MyCode's zero-dependency Arc SDUI wire contract and
// fluent builders for plugin pages, inspector panels, settings tabs, and slots.
package sdui

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

const (
	MaxTreeNodes = 2000
	MaxTreeDepth = 24
)

// ProtectedSurfaceIDs mirrors MyCode's immutable host security surfaces that
// no plugin node, slot, or patch may override or hide.
var ProtectedSurfaceIDs = map[string]bool{
	"security:approval_gate":            true,
	"security:plugin_permission_review": true,
	"security:plugin_uninstall_confirm": true,
	"security:plugin_rollback_confirm":  true,
	"security:worktree_delete_confirm":  true,
	"security:remote_pairing_qr":        true,
	"security:app_update_verify":        true,
}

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

type LocalizedText map[string]string

func (lt LocalizedText) Resolve(locale, fallback string) string {
	if len(lt) == 0 {
		return fallback
	}
	if v := strings.TrimSpace(lt[locale]); v != "" {
		return v
	}
	if v := strings.TrimSpace(lt["en"]); v != "" {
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

type NodeKind string

const (
	NodeColumn      NodeKind = "column"
	NodeRow         NodeKind = "row"
	NodeGrid        NodeKind = "grid"
	NodeSplitPane   NodeKind = "split_pane"
	NodeScroll      NodeKind = "scroll"
	NodeCard        NodeKind = "card"
	NodeInset       NodeKind = "inset"
	NodeDivider     NodeKind = "divider"
	NodeSpacer      NodeKind = "spacer"
	NodeText        NodeKind = "text"
	NodeKpiMetric   NodeKind = "kpi_metric"
	NodeStatusPill  NodeKind = "status_pill"
	NodeBadge       NodeKind = "badge"
	NodeKeyValueRow NodeKind = "key_value_row"
	NodeListItem    NodeKind = "list_item"
	NodeDataTable   NodeKind = "data_table"
	NodeProgress    NodeKind = "progress"
	NodeMarkdown    NodeKind = "markdown"
	NodeEmptyState  NodeKind = "empty_state"
	NodeImage       NodeKind = "image"
	NodeCodeBlock   NodeKind = "code_block"
	NodeDiffViewer  NodeKind = "diff_viewer"
	NodeFileChip    NodeKind = "file_chip"
	NodeCollapsible NodeKind = "collapsible"
	NodeButton      NodeKind = "button"
	NodeSegmented   NodeKind = "segmented"
	NodeSwitch      NodeKind = "switch"
	NodeInput       NodeKind = "input"
	NodeSecretInput NodeKind = "secret_input"
	NodeSelect      NodeKind = "select"
)

var validKinds = map[NodeKind]bool{
	NodeColumn: true, NodeRow: true, NodeGrid: true, NodeSplitPane: true, NodeScroll: true,
	NodeCard: true, NodeInset: true, NodeDivider: true, NodeSpacer: true,
	NodeText: true, NodeKpiMetric: true, NodeStatusPill: true, NodeBadge: true,
	NodeKeyValueRow: true, NodeListItem: true, NodeDataTable: true, NodeProgress: true,
	NodeMarkdown: true, NodeEmptyState: true, NodeImage: true, NodeCodeBlock: true, NodeDiffViewer: true,
	NodeFileChip: true, NodeCollapsible: true, NodeButton: true, NodeSegmented: true,
	NodeSwitch: true, NodeInput: true, NodeSecretInput: true, NodeSelect: true,
}

func ValidNodeKind(k NodeKind) bool { return validKinds[k] }

type Tone string

const (
	ToneNeutral Tone = "neutral"
	ToneAccent  Tone = "accent"
	ToneSuccess Tone = "success"
	ToneWarning Tone = "warning"
	ToneDanger  Tone = "danger"
)

type SlotID string

const (
	SlotSidebarTopWidget     SlotID = "sidebar.top_widget"
	SlotSidebarRepoBadges    SlotID = "sidebar.repo.badges"
	SlotSidebarWorktreeBadge SlotID = "sidebar.worktree.badges"
	SlotSidebarSessionBadges SlotID = "sidebar.session.badges"
	SlotSidebarFooterWidgets SlotID = "sidebar.footer.widgets"
	SlotChatSubheaderActions SlotID = "chat.subheader.actions"
	SlotChatBanner           SlotID = "chat.banner"
	SlotChatMessageFooter    SlotID = "chat.message.footer"
	SlotChatComposerToolbar  SlotID = "chat.composer.toolbar"
	SlotChatComposerChips    SlotID = "chat.composer.chips"
	SlotDiffFileActions      SlotID = "diff.file.actions"
)

type UINode struct {
	ID       string         `json:"id,omitempty"`
	Kind     NodeKind       `json:"kind"`
	Props    map[string]any `json:"props,omitempty"`
	ActionID string         `json:"action_id,omitempty"`
	BindKey  string         `json:"bind_key,omitempty"`
	Tone     Tone           `json:"tone,omitempty"`
	Children []UINode       `json:"children,omitempty"`
}

type ViewRequest struct {
	ViewID    string         `json:"view_id"`
	Kind      string         `json:"kind"`
	Route     string         `json:"route,omitempty"`
	PanelID   string         `json:"panel_id,omitempty"`
	SlotID    SlotID         `json:"slot_id,omitempty"`
	ContextID string         `json:"context_id,omitempty"`
	Params    map[string]any `json:"params,omitempty"`
}

type UIEvent struct {
	PluginID   string         `json:"plugin_id"`
	ViewID     string         `json:"view_id"`
	ActionID   string         `json:"action_id"`
	ContextID  string         `json:"context_id,omitempty"`
	FormValues map[string]any `json:"form_values,omitempty"`
}

type NodeDelta struct {
	TargetNodeID string  `json:"target_node_id"`
	Op           string  `json:"op"`
	Node         *UINode `json:"node,omitempty"`
}

type ToastMessage struct {
	Text string `json:"text"`
	Tone Tone   `json:"tone,omitempty"`
}

type FilePreviewTarget struct {
	Path string `json:"path"`
	Line int    `json:"line,omitempty"`
}

type PluginTabTarget struct {
	PluginID string `json:"plugin_id"`
	Route    string `json:"route"`
}

type InspectorTarget struct {
	PluginID string `json:"plugin_id,omitempty"`
	PanelID  string `json:"panel_id"`
}

type UIResponse struct {
	Root            *UINode            `json:"root,omitempty"`
	Deltas          []NodeDelta        `json:"deltas,omitempty"`
	Toast           *ToastMessage      `json:"toast,omitempty"`
	CopyText        string             `json:"copy_text,omitempty"`
	InsertPrompt    string             `json:"insert_prompt,omitempty"`
	QuoteFile       string             `json:"quote_file,omitempty"`
	OpenFilePreview *FilePreviewTarget `json:"open_file_preview,omitempty"`
	OpenPluginTab   *PluginTabTarget   `json:"open_plugin_tab,omitempty"`
	OpenInspector   *InspectorTarget   `json:"open_inspector,omitempty"`
	OpenExternalURL string             `json:"open_external_url,omitempty"`
	RefreshHost     []string           `json:"refresh_host,omitempty"`
}

type PatchOp string

const (
	PatchInsertItem    PatchOp = "insert_item"
	PatchHideItem      PatchOp = "hide_item"
	PatchRenameItem    PatchOp = "rename_item"
	PatchAppendSection PatchOp = "append_section"
	PatchOverrideSlot  PatchOp = "override_slot"
	PatchOverrideTheme PatchOp = "override_theme"
)

type ThemeOverride struct {
	AppName     string `json:"app_name,omitempty"`
	LogoSVG     string `json:"logo_svg,omitempty"`
	AccentLight string `json:"accent_light,omitempty"`
	AccentDark  string `json:"accent_dark,omitempty"`
	FooterText  string `json:"footer_text,omitempty"`
}

type UIPatch struct {
	ID          string         `json:"id"`
	PluginID    string         `json:"plugin_id,omitempty"`
	Target      string         `json:"target"`
	Op          PatchOp        `json:"op"`
	Priority    int            `json:"priority,omitempty"`
	Enabled     bool           `json:"enabled"`
	Description string         `json:"description,omitempty"`
	AfterID     string         `json:"after_id,omitempty"`
	ItemID      string         `json:"item_id,omitempty"`
	Label       LocalizedText  `json:"label,omitempty"`
	Theme       *ThemeOverride `json:"theme,omitempty"`
	Replacement *UINode        `json:"replacement,omitempty"`
}

// ValidateTree enforces depth, node-count, known-primitive, and protected-surface limits.
func ValidateTree(root *UINode) error {
	if root == nil {
		return errors.New("sdui: root node is nil")
	}
	count := 0
	var walk func(n *UINode, depth int) error
	walk = func(n *UINode, depth int) error {
		if depth > MaxTreeDepth {
			return fmt.Errorf("sdui: tree depth %d exceeds %d", depth, MaxTreeDepth)
		}
		count++
		if count > MaxTreeNodes {
			return fmt.Errorf("sdui: node count exceeds %d", MaxTreeNodes)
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

func ValidatePatch(p UIPatch) error {
	if strings.TrimSpace(p.Target) == "" || strings.TrimSpace(string(p.Op)) == "" {
		return errors.New("sdui: patch target and op are required")
	}
	if IsProtectedSurface(p.Target) || IsProtectedSurface(p.ItemID) {
		return fmt.Errorf("sdui: patch %q cannot target protected surface", p.ID)
	}
	if p.Replacement != nil {
		return ValidateTree(p.Replacement)
	}
	return nil
}

// Fluent Arc SDUI node builders.

func Column(id string, gap float64, children ...UINode) UINode {
	return UINode{ID: id, Kind: NodeColumn, Props: map[string]any{"gap": gap}, Children: children}
}

func Row(id string, gap float64, justify, align string, children ...UINode) UINode {
	props := map[string]any{"gap": gap}
	if justify != "" {
		props["justify"] = justify
	}
	if align != "" {
		props["align"] = align
	}
	return UINode{ID: id, Kind: NodeRow, Props: props, Children: children}
}

func Grid(id string, columns int, gap float64, children ...UINode) UINode {
	return UINode{ID: id, Kind: NodeGrid, Props: map[string]any{"columns": columns, "gap": gap}, Children: children}
}

func Card(id, title, subtitle string, children ...UINode) UINode {
	props := map[string]any{"gap": 8}
	if title != "" {
		props["title"] = title
	}
	if subtitle != "" {
		props["subtitle"] = subtitle
	}
	return UINode{ID: id, Kind: NodeCard, Props: props, Children: children}
}

func Inset(id string, children ...UINode) UINode {
	return UINode{ID: id, Kind: NodeInset, Props: map[string]any{"gap": 6}, Children: children}
}

func Text(id, text string, size float64, muted bool) UINode {
	props := map[string]any{"text": text}
	if size > 0 {
		props["size"] = size
	}
	if muted {
		props["muted"] = true
	}
	return UINode{ID: id, Kind: NodeText, Props: props}
}

func KpiMetric(id, label, value, caption string, tone Tone) UINode {
	props := map[string]any{"label": label, "value": value}
	if caption != "" {
		props["caption"] = caption
	}
	return UINode{ID: id, Kind: NodeKpiMetric, Tone: tone, Props: props}
}

func StatusPill(id, label string, tone Tone) UINode {
	return UINode{ID: id, Kind: NodeStatusPill, Tone: tone, Props: map[string]any{"label": label}}
}

func Badge(id, label string, tone Tone) UINode {
	return UINode{ID: id, Kind: NodeBadge, Tone: tone, Props: map[string]any{"label": label}}
}

func KeyValueRow(id, label, value string, mono bool, tone Tone) UINode {
	return UINode{ID: id, Kind: NodeKeyValueRow, Tone: tone, Props: map[string]any{"label": label, "value": value, "mono": mono}}
}

func DataTable(id string, columns []string, rows [][]string) UINode {
	return UINode{ID: id, Kind: NodeDataTable, Props: map[string]any{"columns": columns, "rows": rows}}
}

func Progress(id, label string, percent float64, tone Tone) UINode {
	return UINode{ID: id, Kind: NodeProgress, Tone: tone, Props: map[string]any{"label": label, "value": percent}}
}

func Button(id, label, variant, actionID string) UINode {
	if variant == "" {
		variant = "secondary"
	}
	return UINode{ID: id, Kind: NodeButton, ActionID: actionID, Props: map[string]any{"label": label, "variant": variant}}
}

func Input(id, bindKey, label, placeholder, value string) UINode {
	props := map[string]any{"label": label, "placeholder": placeholder}
	if value != "" {
		props["value"] = value
	}
	return UINode{ID: id, Kind: NodeInput, BindKey: bindKey, Props: props}
}

func Switch(id, bindKey, label string, checked bool, actionID string) UINode {
	return UINode{ID: id, Kind: NodeSwitch, BindKey: bindKey, ActionID: actionID, Props: map[string]any{"label": label, "checked": checked}}
}

func Image(id, src string, props map[string]any, actionID string) UINode {
	merged := make(map[string]any, len(props)+1)
	for k, v := range props {
		merged[k] = v
	}
	if src != "" {
		merged["src"] = src
	}
	return UINode{ID: id, Kind: NodeImage, ActionID: actionID, Props: merged}
}
