package sdui

import (
	"fmt"
	"strings"
	"sync"

	"mycode/internal/components"
	contractsdui "mycode/internal/contract/sdui"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

type topbarCapsuleMatch struct{}

type sduiVisualTokens struct {
	accentBg   s.Color
	accentFg   s.Color
	barAccent  s.Color
	barMuted   s.Color
	barTrack   s.Color
	tableHdrBg s.Color
	cardSubtle s.Color
	hairline   s.Color
}

var (
	sduiTokensOnce sync.Once
	sduiTokensVal  sduiVisualTokens
)

func mesoSDUITokens() sduiVisualTokens {
	sduiTokensOnce.Do(func() {
		sduiTokensVal = sduiVisualTokens{
			barTrack:   s.LightDark(s.RGBA(0, 0, 0, 0.055), s.RGBA(255, 255, 255, 0.08)),
			tableHdrBg: s.LightDark(s.Hex("#F6F6F8"), s.Hex("#303032")),
			cardSubtle: s.LightDark(s.Hex("#FFFFFF"), s.Hex("#2A2A2C")),
			hairline:   s.LightDark(s.RGBA(0, 0, 0, 0.052), s.RGBA(255, 255, 255, 0.062)),
		}
	})
	mt := components.MesoSettingsTokens()
	tok := sduiTokensVal
	tok.accentBg = mt.AccentTint
	tok.accentFg = mt.AccentSolid
	tok.barAccent = mt.AccentSolid
	tok.barMuted = mt.AccentSolid.Alpha(0.35)
	return tok
}

// RenderOptions configures native Arc SDUI rendering for one mounted plugin surface.
type RenderOptions struct {
	Palette         components.Palette
	Locale          string
	ScopeKey        string // Unique host scope (e.g. pane.ID+":"+tab.ID, "slot:...", "inspector:...")
	PluginID        string
	ViewID          string
	State           *ViewState
	MarkdownOpts    *markdown.Options
	RetryLabel      string
	DisableLabel    string
	CopyLabel       string
	OnAction        func(actionID string, formValues map[string]any)
	OnOpenFile      func(path string, line int)
	OnPickFolder    func(title string, onPicked func(path string))
	OnCopyText      func(text string)
	OnRetry         func()
	OnDisablePlugin func(pluginID string)
	IsCapsuleActive func() bool
	OnCapsuleHover  func(actionID string, hovered bool)
	ClaimedMetrics  map[string]bool
	DragTopHeader   bool
	RunOnUI         func(func())

	// testNodeHook is used exclusively by white-box tests (e.g. panic boundary verification).
	testNodeHook func(node contractsdui.UINode)
}

// RenderNode validates and renders a complete Arc SDUI tree with scoped keys
// and a panic isolation boundary so a broken plugin never crashes MyCode.
func RenderNode(opts RenderOptions, root *contractsdui.UINode) {
	if root == nil {
		return
	}
	if err := contractsdui.ValidateTree(root); err != nil {
		renderIsolatedErrorCard(opts, fmt.Sprintf("Invalid plugin UI: %v", err))
		return
	}
	if opts.State == nil {
		opts.State = NewViewState(opts.ScopeKey, opts.PluginID, opts.ViewID)
	}
	renderWithBoundary(opts, func() {
		renderNodeRec(opts, *root, "root", 0)
	})
}

func renderWithBoundary(opts RenderOptions, fn func()) {
	defer func() {
		if r := recover(); r != nil {
			renderIsolatedErrorCard(opts, fmt.Sprintf("Plugin UI panic recovered: %v", r))
		}
	}()
	fn()
}

func renderIsolatedErrorCard(opts RenderOptions, detail string) {
	pal := opts.Palette
	retryLbl := opts.RetryLabel
	if retryLbl == "" {
		retryLbl = "Retry"
	}
	disableLbl := opts.DisableLabel
	if disableLbl == "" {
		disableLbl = "Disable Plugin"
	}
	title := "Plugin UI error"
	if opts.PluginID != "" {
		title = fmt.Sprintf("Plugin UI isolated (%s)", opts.PluginID)
	}

	components.Card(pal).Key(scopedKey(opts, "err-boundary")).Style(
		s.Width(s.Fill),
		s.Background(pal.DangerBg),
		s.BorderWidth(1),
		s.BorderColor(pal.Danger),
		s.Padding(12, 14),
		s.Gap(8),
	).Children(func() {
		ui.Text(title).Style(
			s.FontSize(13),
			s.FontWeight(components.WeightMedium),
			s.TextColor(pal.Danger),
		)
		ui.Text(detail).Style(
			s.FontSize(12),
			s.TextColor(pal.TextSecondary),
		)
		if opts.OnRetry != nil || (opts.OnDisablePlugin != nil && opts.PluginID != "") {
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				if opts.OnRetry != nil {
					components.SecondaryButton(pal, retryLbl, nil).
						Key(scopedKey(opts, "err-retry")).
						OnClick(func() { opts.OnRetry() })
				}
				if opts.OnDisablePlugin != nil && opts.PluginID != "" {
					components.GhostButton(pal, disableLbl, nil, pal.Danger, false).
						Key(scopedKey(opts, "err-disable")).
						OnClick(func() { opts.OnDisablePlugin(opts.PluginID) })
				}
			})
		}
	})
}

func scopedKey(opts RenderOptions, local string) string {
	return fmt.Sprintf("sdui:%s:%s:%s:%s", opts.ScopeKey, opts.PluginID, opts.ViewID, local)
}

func nodeKey(opts RenderOptions, node contractsdui.UINode, pathID string) string {
	if id := strings.TrimSpace(node.ID); id != "" {
		return scopedKey(opts, id+"@"+pathID)
	}
	return scopedKey(opts, pathID)
}

func toneColors(pal components.Palette, tone contractsdui.Tone) (bg, fg s.Color) {
	tok := mesoSDUITokens()
	switch tone {
	case contractsdui.ToneSuccess:
		return pal.SuccessBg, pal.Success
	case contractsdui.ToneWarning:
		return pal.WarningBg, pal.Warning
	case contractsdui.ToneDanger:
		return pal.DangerBg, pal.Danger
	case contractsdui.ToneAccent:
		return tok.accentBg, tok.accentFg
	default:
		return pal.SurfaceMuted, pal.TextSecondary
	}
}

func toneTextColor(pal components.Palette, tone contractsdui.Tone) s.Color {
	tok := mesoSDUITokens()
	switch tone {
	case contractsdui.ToneSuccess:
		return pal.Success
	case contractsdui.ToneWarning:
		return pal.Warning
	case contractsdui.ToneDanger:
		return pal.Danger
	case contractsdui.ToneAccent:
		return tok.accentFg
	default:
		return pal.Text
	}
}

func fireAction(opts RenderOptions, actionID string) {
	if opts.OnAction == nil || strings.TrimSpace(actionID) == "" {
		return
	}
	opts.OnAction(actionID, opts.State.SnapshotFormValues())
}

func renderChildren(opts RenderOptions, children []contractsdui.UINode, parentPath string, depth int) {
	for i, ch := range children {
		renderNodeRec(opts, ch, fmt.Sprintf("%s.%d", parentPath, i), depth+1)
	}
}

func renderNodeRec(opts RenderOptions, node contractsdui.UINode, pathID string, depth int) {
	if depth > contractsdui.MaxTreeDepth {
		return
	}
	if opts.testNodeHook != nil {
		opts.testNodeHook(node)
	}
	pal := opts.Palette
	key := nodeKey(opts, node, pathID)

	switch node.Kind {
	case contractsdui.NodeStackedBar:
		renderStackedBarNode(opts, node, key)
	case contractsdui.NodeBarChart:
		renderBarChartNode(opts, node, key)
	case contractsdui.NodeImage:
		renderImageNode(opts, node, key)
	default:
		if renderLayoutNode(opts, node, pathID, depth, pal, key) {
			return
		}
		if renderDataNode(opts, node, pathID, depth, pal, key) {
			return
		}
		renderInputNode(opts, node, pathID, depth, pal, key)
	}
}
