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
	NodeStackedBar  NodeKind = "stacked_bar"
	NodeBarChart    NodeKind = "bar_chart"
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
	NodeKeyValueRow: true, NodeListItem: true, NodeDataTable: true, NodeProgress: true, NodeStackedBar: true, NodeBarChart: true,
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
	SlotTopBarRightActions   SlotID = "topbar.right.actions"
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
	SlotDiffFileActions      SlotID = "diff.file.actions"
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
	Text     string        `json:"text"`
	TextI18n LocalizedText `json:"text_i18n,omitempty"`
	Tone     Tone          `json:"tone,omitempty"`
}

// Bi builds a bilingual LocalizedText resolved dynamically at paint time by MyCode's SDUI renderer.
func Bi(zh, en string) LocalizedText {
	return LocalizedText{
		"zh-Hans": zh,
		"en":      en,
	}
}

// ToastBi builds a bilingual toast while keeping English Text for fallback/test assertions.
func ToastBi(zh, en string, tone Tone) *ToastMessage {
	return &ToastMessage{
		Text:     en,
		TextI18n: Bi(zh, en),
		Tone:     tone,
	}
}

type FilePreviewTarget struct {
	Path string `json:"path"`
	Line int    `json:"line,omitempty"`
}

type PluginTabTarget struct {
	PluginID string `json:"plugin_id"`
	Route    string `json:"route"`
	Reload   bool   `json:"reload,omitempty"`
}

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

type InspectorTarget struct {
	PluginID string `json:"plugin_id,omitempty"`
	PanelID  string `json:"panel_id"`
}

type PopoverTarget struct {
	PluginID string `json:"plugin_id,omitempty"`
	ViewID   string `json:"view_id"`
	Title    string `json:"title,omitempty"`
	Width    int    `json:"width,omitempty"`
	Anchor   string `json:"anchor,omitempty"`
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
	OpenNewSession  *NewSessionTarget  `json:"open_new_session,omitempty"`
	OpenThreadID    string             `json:"open_thread_id,omitempty"`
	StopThreadID    string             `json:"stop_thread_id,omitempty"`
	OpenInspector   *InspectorTarget   `json:"open_inspector,omitempty"`
	OpenPopover     *PopoverTarget     `json:"open_popover,omitempty"`
	ClosePopover    bool               `json:"close_popover,omitempty"`
	OpenModal       string             `json:"open_modal,omitempty"`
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

// BarChartItem represents one bar datum in a NodeBarChart primitive.
type BarChartItem struct {
	Label      any     `json:"label"`
	Value      float64 `json:"value"`
	ValueLabel any     `json:"value_label,omitempty"`
	Sublabel   any     `json:"sublabel,omitempty"`
	Tone       Tone    `json:"tone,omitempty"`
	Highlight  bool    `json:"highlight,omitempty"`
}

// BarChart builds a native GPU vertical or horizontal bar chart primitive.
func BarChart(id, orientation string, height float64, items []BarChartItem, emptyText any) UINode {
	rawItems := make([]any, 0, len(items))
	for _, it := range items {
		m := map[string]any{
			"label": it.Label,
			"value": it.Value,
		}
		if it.ValueLabel != nil {
			m["value_label"] = it.ValueLabel
		}
		if it.Sublabel != nil {
			m["sublabel"] = it.Sublabel
		}
		if it.Tone != "" {
			m["tone"] = string(it.Tone)
		}
		if it.Highlight {
			m["highlight"] = true
		}
		rawItems = append(rawItems, m)
	}
	props := map[string]any{
		"orientation": orientation,
		"items":       rawItems,
	}
	if height > 0 {
		props["height"] = height
	}
	if emptyText != nil {
		props["empty_text"] = emptyText
	}
	return UINode{ID: id, Kind: NodeBarChart, Props: props}
}

// Segmented builds a segmented tab/filter control bound to bindKey.
func Segmented(id, bindKey string, options []any, selected int, actionID string) UINode {
	return UINode{
		ID:       id,
		Kind:     NodeSegmented,
		BindKey:  bindKey,
		ActionID: actionID,
		Props: map[string]any{
			"options":  options,
			"selected": selected,
		},
	}
}

// Select builds a chip-style single-select control bound to bindKey.
func Select(id, bindKey string, label any, options []any, selected int, actionID string) UINode {
	props := map[string]any{
		"options":  options,
		"selected": selected,
	}
	if label != nil {
		props["label"] = label
	}
	return UINode{
		ID:       id,
		Kind:     NodeSelect,
		BindKey:  bindKey,
		ActionID: actionID,
		Props:    props,
	}
}

// Collapsible builds a disclosure container with optional default open state.
func Collapsible(id string, title any, defaultOpen bool, children ...UINode) UINode {
	return UINode{
		ID:       id,
		Kind:     NodeCollapsible,
		Props:    map[string]any{"title": title, "default_open": defaultOpen},
		Children: children,
	}
}

// EmptyState builds a calm centered placeholder with optional child actions.
func EmptyState(id string, title, subtitle any, children ...UINode) UINode {
	props := map[string]any{"title": title}
	if subtitle != nil {
		props["subtitle"] = subtitle
	}
	return UINode{ID: id, Kind: NodeEmptyState, Props: props, Children: children}
}

// Divider builds a subtle hairline horizontal separator.
func Divider(id string) UINode {
	return UINode{ID: id, Kind: NodeDivider}
}

// Scroll builds a vertically scrollable container bounded by maxHeight pixels.
func Scroll(id string, maxHeight, gap float64, children ...UINode) UINode {
	props := map[string]any{"gap": gap}
	if maxHeight > 0 {
		props["max_height"] = maxHeight
	}
	return UINode{ID: id, Kind: NodeScroll, Props: props, Children: children}
}

// StackedBarSegment represents one colored slice inside a NodeStackedBar.
type StackedBarSegment struct {
	Label   any     `json:"label,omitempty"`
	Value   float64 `json:"value"`
	Color   string  `json:"color,omitempty"`
	Tone    Tone    `json:"tone,omitempty"`
	Tooltip any     `json:"tooltip,omitempty"`
}

// StackedBar builds a multi-segment horizontal composition bar (e.g. context window breakdown).
func StackedBar(id string, total, height float64, segments []StackedBarSegment) UINode {
	raw := make([]any, 0, len(segments))
	for _, seg := range segments {
		m := map[string]any{"value": seg.Value}
		if seg.Label != nil {
			m["label"] = seg.Label
		}
		if seg.Color != "" {
			m["color"] = seg.Color
		}
		if seg.Tone != "" {
			m["tone"] = string(seg.Tone)
		}
		if seg.Tooltip != nil {
			m["tooltip"] = seg.Tooltip
		}
		raw = append(raw, m)
	}
	props := map[string]any{"segments": raw}
	if total > 0 {
		props["total"] = total
	}
	if height > 0 {
		props["height"] = height
	}
	return UINode{ID: id, Kind: NodeStackedBar, Props: props}
}

// CapsuleButton builds a compact top-bar capsule button with optional dot and tooltip.
func CapsuleButton(id, label, actionID, dotColor, tooltip string, tone Tone) UINode {
	props := map[string]any{"label": label, "variant": "capsule"}
	if dotColor != "" {
		props["dot_color"] = dotColor
	}
	if tooltip != "" {
		props["tooltip"] = tooltip
	}
	return UINode{ID: id, Kind: NodeButton, ActionID: actionID, Tone: tone, Props: props}
}

// CapsuleButtonL builds a localized top-bar capsule button with a semantic dot tone.
func CapsuleButtonL(id string, label any, actionID string, dotTone Tone, tooltip any, tone Tone) UINode {
	props := map[string]any{"label": label, "variant": "capsule"}
	if dotTone != "" {
		props["dot_tone"] = string(dotTone)
	}
	if tooltip != nil {
		props["tooltip"] = tooltip
	}
	return UINode{ID: id, Kind: NodeButton, ActionID: actionID, Tone: tone, Props: props}
}

// PillButton builds a compact selectable pill chip (e.g. agent/subagent switcher).
func PillButton(id, label, actionID string, active bool, tone Tone) UINode {
	props := map[string]any{"label": label, "variant": "pill", "active": active}
	return UINode{ID: id, Kind: NodeButton, ActionID: actionID, Tone: tone, Props: props}
}

// KeyValueRowDetailed builds a key-value row with optional color dot, dotted underline, and tooltip.
func KeyValueRowDetailed(id, label, value, dotColor, tooltip string, dotted, mono, boldValue bool, tone Tone) UINode {
	props := map[string]any{
		"label": label,
		"value": value,
		"mono":  mono,
	}
	if dotColor != "" {
		props["dot_color"] = dotColor
	}
	if tooltip != "" {
		props["tooltip"] = tooltip
	}
	if dotted {
		props["dotted"] = true
	}
	if boldValue {
		props["bold_value"] = true
	}
	return UINode{ID: id, Kind: NodeKeyValueRow, Tone: tone, Props: props}
}

// Meso Bilingual UI Builders — accept either string or LocalizedText (e.g. sdui.Bi(zh, en)).

// PageHeader renders a unified Meso plugin page hero header (18px semibold title,
// muted subtitle, and right-aligned action strip).
func PageHeader(id string, title, subtitle any, actions ...UINode) UINode {
	titleChildren := []UINode{
		{
			ID:   id + "-title",
			Kind: NodeText,
			Props: map[string]any{
				"text":   title,
				"size":   18,
				"weight": "semibold",
			},
		},
	}
	if subtitle != nil {
		titleChildren = append(titleChildren, UINode{
			ID:   id + "-sub",
			Kind: NodeText,
			Props: map[string]any{
				"text":  subtitle,
				"size":  12,
				"muted": true,
			},
		})
	}
	rowChildren := []UINode{
		{
			ID:       id + "-titles",
			Kind:     NodeColumn,
			Props:    map[string]any{"grow": true, "gap": 3},
			Children: titleChildren,
		},
	}
	if len(actions) > 0 {
		rowChildren = append(rowChildren, UINode{
			ID:       id + "-actions",
			Kind:     NodeRow,
			Props:    map[string]any{"gap": 8, "align": "center", "fit_content": true, "wrap": true},
			Children: actions,
		})
	}
	return UINode{
		ID:       id,
		Kind:     NodeRow,
		Props:    map[string]any{"justify": "between", "align": "center", "gap": 12, "wrap": true},
		Children: rowChildren,
	}
}

func CardL(id string, title, subtitle, badge any, badgeTone Tone, children ...UINode) UINode {
	props := map[string]any{"gap": 8}
	if title != nil {
		props["title"] = title
	}
	if subtitle != nil {
		props["subtitle"] = subtitle
	}
	if badge != nil {
		props["badge"] = badge
		if badgeTone != "" {
			props["badge_tone"] = string(badgeTone)
		}
	}
	return UINode{ID: id, Kind: NodeCard, Props: props, Children: children}
}

func KpiL(id string, label, value, caption any, tone Tone) UINode {
	props := map[string]any{"label": label, "value": value}
	if caption != nil {
		props["caption"] = caption
	}
	return UINode{ID: id, Kind: NodeKpiMetric, Tone: tone, Props: props}
}

func TextL(id string, text any, size float64, weight string, muted bool, tone Tone) UINode {
	props := map[string]any{"text": text}
	if size > 0 {
		props["size"] = size
	}
	if weight != "" {
		props["weight"] = weight
	}
	if muted {
		props["muted"] = true
	}
	return UINode{ID: id, Kind: NodeText, Tone: tone, Props: props}
}

func KeyValuePill(id string, label, value any, tone Tone, divider bool) UINode {
	props := map[string]any{"label": label, "value": value, "pill": true}
	if divider {
		props["divider"] = true
	}
	return UINode{ID: id, Kind: NodeKeyValueRow, Tone: tone, Props: props}
}

func KeyValueL(id string, label, value any, mono bool, tone Tone, divider bool) UINode {
	props := map[string]any{"label": label, "value": value, "mono": mono}
	if divider {
		props["divider"] = true
	}
	return UINode{ID: id, Kind: NodeKeyValueRow, Tone: tone, Props: props}
}

func DataTableL(id string, columns []any, rows [][]any, opts map[string]any) UINode {
	props := map[string]any{"columns": columns, "rows": rows}
	for k, v := range opts {
		props[k] = v
	}
	return UINode{ID: id, Kind: NodeDataTable, Props: props}
}

func ButtonL(id string, label any, variant, actionID string) UINode {
	if variant == "" {
		variant = "secondary"
	}
	return UINode{ID: id, Kind: NodeButton, ActionID: actionID, Props: map[string]any{"label": label, "variant": variant}}
}

func StatusPillL(id string, label any, tone Tone) UINode {
	return UINode{ID: id, Kind: NodeStatusPill, Tone: tone, Props: map[string]any{"label": label}}
}

func BadgeL(id string, label any, tone Tone) UINode {
	return UINode{ID: id, Kind: NodeBadge, Tone: tone, Props: map[string]any{"label": label}}
}

func InputL(id, bindKey string, label, placeholder any, value string) UINode {
	props := map[string]any{"label": label, "placeholder": placeholder}
	if value != "" {
		props["value"] = value
	}
	return UINode{ID: id, Kind: NodeInput, BindKey: bindKey, Props: props}
}

func SwitchL(id, bindKey string, label any, checked bool, actionID string) UINode {
	return UINode{ID: id, Kind: NodeSwitch, BindKey: bindKey, ActionID: actionID, Props: map[string]any{"label": label, "checked": checked}}
}

func ProgressL(id string, label, valueLabel any, percent float64, tone Tone) UINode {
	props := map[string]any{"label": label, "value": percent}
	if valueLabel != nil {
		props["value_label"] = valueLabel
	}
	return UINode{ID: id, Kind: NodeProgress, Tone: tone, Props: props}
}

func ListItemL(id string, title, subtitle, meta any, tone Tone, actionID string, extra map[string]any) UINode {
	props := map[string]any{"title": title}
	if subtitle != nil {
		props["subtitle"] = subtitle
	}
	if meta != nil {
		props["meta"] = meta
	}
	for k, v := range extra {
		props[k] = v
	}
	return UINode{ID: id, Kind: NodeListItem, Tone: tone, ActionID: actionID, Props: props}
}
