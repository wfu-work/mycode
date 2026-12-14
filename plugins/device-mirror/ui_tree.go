package main

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// ElementRect represents an element bounding box in device screen coordinates.
type ElementRect struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

// Center returns the center coordinates of the rectangle.
func (r ElementRect) Center() (int, int) {
	return r.X + r.Width/2, r.Y + r.Height/2
}

// ScreenElement represents one semantic, actionable UI element on screen.
type ScreenElement struct {
	Ref        string      `json:"ref,omitempty"`
	Type       string      `json:"type"`
	Text       string      `json:"text,omitempty"`
	Label      string      `json:"label,omitempty"`
	Name       string      `json:"name,omitempty"`
	Value      string      `json:"value,omitempty"`
	Identifier string      `json:"identifier,omitempty"`
	Rect       ElementRect `json:"rect"`
	Focused    bool        `json:"focused,omitempty"`
	Selected   bool        `json:"selected,omitempty"`
	Checked    bool        `json:"checked,omitempty"`
	Enabled    *bool       `json:"enabled,omitempty"`
	Clickable  bool        `json:"clickable,omitempty"`
	Editable   bool        `json:"editable,omitempty"`
	Scrollable bool        `json:"scrollable,omitempty"`
}

const uiTextHeader = "One element per line: @ref Type text= label= name= value= id= at=x,y size=WxH [focused] [selected] [checked] [disabled]"

var androidBoundsRe = regexp.MustCompile(`^\[\s*(-?\d+)\s*,\s*(-?\d+)\s*\]\[\s*(-?\d+)\s*,\s*(-?\d+)\s*\]$`)

type uiautomatorNode struct {
	Class       string            `xml:"class,attr"`
	Text        string            `xml:"text,attr"`
	ResourceID  string            `xml:"resource-id,attr"`
	ContentDesc string            `xml:"content-desc,attr"`
	Hint        string            `xml:"hint,attr"`
	Package     string            `xml:"package,attr"`
	Bounds      string            `xml:"bounds,attr"`
	Clickable   string            `xml:"clickable,attr"`
	Focusable   string            `xml:"focusable,attr"`
	Focused     string            `xml:"focused,attr"`
	Selected    string            `xml:"selected,attr"`
	Checkable   string            `xml:"checkable,attr"`
	Checked     string            `xml:"checked,attr"`
	Enabled     string            `xml:"enabled,attr"`
	Scrollable  string            `xml:"scrollable,attr"`
	Password    string            `xml:"password,attr"`
	Nodes       []uiautomatorNode `xml:"node"`
}

type uiautomatorHierarchy struct {
	XMLName xml.Name          `xml:"hierarchy"`
	Nodes   []uiautomatorNode `xml:"node"`
}

// parseAndroidBounds parses Android UIAutomator bounds strings like "[0,120][1080,260]".
func parseAndroidBounds(raw string) (ElementRect, bool) {
	m := androidBoundsRe.FindStringSubmatch(strings.TrimSpace(raw))
	if len(m) != 5 {
		return ElementRect{}, false
	}
	x1, _ := strconv.Atoi(m[1])
	y1, _ := strconv.Atoi(m[2])
	x2, _ := strconv.Atoi(m[3])
	y2, _ := strconv.Atoi(m[4])
	w := x2 - x1
	h := y2 - y1
	if w <= 0 || h <= 0 {
		return ElementRect{}, false
	}
	return ElementRect{X: x1, Y: y1, Width: w, Height: h}, true
}

// parseAndroidUIHierarchyXML parses an Android UIAutomator XML dump into filtered
// ScreenElements with sequential @e1..@eN refs.
func parseAndroidUIHierarchyXML(rawXML []byte) ([]ScreenElement, error) {
	trimmed := bytes.TrimSpace(rawXML)
	// `uiautomator dump /dev/tty` often prepends/appends "UI hierchary dumped to: /dev/tty".
	if start := bytes.Index(trimmed, []byte("<?xml")); start >= 0 {
		trimmed = trimmed[start:]
	} else if start := bytes.Index(trimmed, []byte("<hierarchy")); start >= 0 {
		trimmed = trimmed[start:]
	}
	if end := bytes.LastIndex(trimmed, []byte("</hierarchy>")); end >= 0 {
		trimmed = trimmed[:end+len("</hierarchy>")]
	}
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("empty Android UI hierarchy XML")
	}

	var doc uiautomatorHierarchy
	dec := xml.NewDecoder(bytes.NewReader(trimmed))
	dec.Strict = false
	if err := dec.Decode(&doc); err != nil && err != io.EOF {
		return nil, fmt.Errorf("parse Android UI hierarchy XML: %w", err)
	}

	var out []ScreenElement
	var walk func(nodes []uiautomatorNode)
	walk = func(nodes []uiautomatorNode) {
		for _, n := range nodes {
			// Skip Android SystemUI overlay bars unless nothing else exists; keep app content clean.
			if n.Package == "com.android.systemui" && strings.Contains(n.ResourceID, "statusBarBackground") {
				continue
			}
			rect, validRect := parseAndroidBounds(n.Bounds)
			text := strings.TrimSpace(n.Text)
			label := strings.TrimSpace(n.ContentDesc)
			if label == "" {
				label = strings.TrimSpace(n.Hint)
			}
			resID := shortResourceID(n.ResourceID)
			clickable := n.Clickable == "true"
			focusable := n.Focusable == "true"
			focused := n.Focused == "true"
			selected := n.Selected == "true"
			checkable := n.Checkable == "true"
			checked := n.Checked == "true"
			scrollable := n.Scrollable == "true"
			editable := strings.Contains(strings.ToLower(n.Class), "edittext")
			isWebView := strings.Contains(strings.ToLower(n.Class), "webview")
			enabled := n.Enabled != "false"

			interesting := text != "" || label != "" || resID != "" || clickable || checkable || editable || isWebView || (focusable && len(n.Nodes) == 0)
			if validRect && interesting {
				// Avoid noisy empty root container views that span the screen with no label/text/interaction.
				isEmptyContainer := text == "" && label == "" && resID == "" && !clickable && !editable && !checkable && !isWebView
				if !isEmptyContainer {
					en := enabled
					el := ScreenElement{
						Type:       shortClassName(n.Class),
						Text:       text,
						Label:      label,
						Identifier: resID,
						Rect:       rect,
						Focused:    focused,
						Selected:   selected,
						Checked:    checked,
						Clickable:  clickable,
						Editable:   editable,
						Scrollable: scrollable,
					}
					if !en {
						el.Enabled = &en
					}
					out = append(out, el)
				}
			}
			if len(n.Nodes) > 0 {
				walk(n.Nodes)
			}
		}
	}
	walk(doc.Nodes)
	assignElementRefs(out)
	return out, nil
}

// parseIDBUIJSON parses `idb ui describe-all --json` output for iOS Simulator.
func parseIDBUIJSON(raw []byte) ([]ScreenElement, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("empty idb UI JSON")
	}
	var items []map[string]any
	if err := json.Unmarshal(trimmed, &items); err != nil {
		var single map[string]any
		if err2 := json.Unmarshal(trimmed, &single); err2 != nil {
			return nil, fmt.Errorf("parse idb UI JSON: %w", err)
		}
		items = []map[string]any{single}
	}

	var out []ScreenElement
	var walk func(node map[string]any)
	walk = func(node map[string]any) {
		if node == nil {
			return
		}
		elType := firstNonEmptyStr(stringField(node, "type"), stringField(node, "role"), "Element")
		label := stringField(node, "AXLabel")
		title := stringField(node, "title")
		val := stringField(node, "AXValue")
		uid := stringField(node, "AXUniqueId")
		rect, ok := parseIDBFrame(node["frame"])
		enabled := true
		if v, exists := node["enabled"].(bool); exists {
			enabled = v
		}
		if ok && (label != "" || title != "" || val != "" || uid != "" || isInteractiveIOSType(elType)) {
			el := ScreenElement{
				Type:       shortClassName(elType),
				Text:       title,
				Label:      label,
				Value:      val,
				Identifier: uid,
				Rect:       rect,
			}
			if !enabled {
				en := false
				el.Enabled = &en
			}
			out = append(out, el)
		}
		if kids, ok := node["children"].([]any); ok {
			for _, k := range kids {
				if km, ok := k.(map[string]any); ok {
					walk(km)
				}
			}
		}
	}
	for _, it := range items {
		walk(it)
	}
	assignElementRefs(out)
	return out, nil
}

// parseMobilecliDumpUI parses `mobilecli dump ui --device <id>` JSON output when
// the user has opted into a local mobilecli binary on PATH.
func parseMobilecliDumpUI(raw []byte) ([]ScreenElement, any, error) {
	var env struct {
		Status string `json:"status"`
		Data   struct {
			Elements []mobilecliUIElement `json:"elements"`
			RawData  any                  `json:"rawData"`
		} `json:"data"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(raw), &env); err != nil {
		return nil, nil, fmt.Errorf("parse mobilecli dump ui: %w", err)
	}
	var out []ScreenElement
	var flatten func(list []mobilecliUIElement)
	flatten = func(list []mobilecliUIElement) {
		for _, item := range list {
			el := ScreenElement{
				Ref:        strings.TrimSpace(item.Ref),
				Type:       shortClassName(item.Type),
				Text:       strings.TrimSpace(item.Text),
				Label:      strings.TrimSpace(item.Label),
				Name:       strings.TrimSpace(item.Name),
				Value:      strings.TrimSpace(item.Value),
				Identifier: strings.TrimSpace(item.Identifier),
				Rect: ElementRect{
					X:      int(math.Round(item.Rect.X)),
					Y:      int(math.Round(item.Rect.Y)),
					Width:  int(math.Round(item.Rect.Width)),
					Height: int(math.Round(item.Rect.Height)),
				},
				Focused:  item.Focused,
				Selected: item.Selected,
				Checked:  item.Checked,
				Enabled:  item.Enabled,
			}
			out = append(out, el)
			if len(item.Children) > 0 {
				flatten(item.Children)
			}
		}
	}
	flatten(env.Data.Elements)
	assignElementRefs(out)
	return out, env.Data.RawData, nil
}

type mobilecliUIElement struct {
	Ref        string `json:"ref"`
	Type       string `json:"type"`
	Label      string `json:"label"`
	Text       string `json:"text"`
	Name       string `json:"name"`
	Value      string `json:"value"`
	Identifier string `json:"identifier"`
	Rect       struct {
		X      float64 `json:"x"`
		Y      float64 `json:"y"`
		Width  float64 `json:"width"`
		Height float64 `json:"height"`
	} `json:"rect"`
	Focused  bool                 `json:"focused"`
	Selected bool                 `json:"selected"`
	Checked  bool                 `json:"checked"`
	Enabled  *bool                `json:"enabled"`
	Children []mobilecliUIElement `json:"children"`
}

func parseIDBFrame(v any) (ElementRect, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		return ElementRect{}, false
	}
	x := int(math.Round(toFloat(m["x"])))
	y := int(math.Round(toFloat(m["y"])))
	w := int(math.Round(toFloat(m["width"])))
	h := int(math.Round(toFloat(m["height"])))
	if w <= 0 || h <= 0 {
		return ElementRect{}, false
	}
	return ElementRect{X: x, Y: y, Width: w, Height: h}, true
}

func isInteractiveIOSType(t string) bool {
	low := strings.ToLower(t)
	for _, kw := range []string{"button", "textfield", "securetextfield", "searchfield", "switch", "slider", "cell", "link", "tab"} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

func assignElementRefs(elements []ScreenElement) {
	for i := range elements {
		if strings.TrimSpace(elements[i].Ref) == "" {
			elements[i].Ref = fmt.Sprintf("@e%d", i+1)
		}
	}
}

func shortClassName(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "View"
	}
	if idx := strings.LastIndex(raw, "."); idx >= 0 && idx+1 < len(raw) {
		return raw[idx+1:]
	}
	return raw
}

func shortResourceID(raw string) string {
	raw = strings.TrimSpace(raw)
	if idx := strings.Index(raw, ":id/"); idx >= 0 && idx+4 < len(raw) {
		return raw[idx+4:]
	}
	return raw
}

func stringField(m map[string]any, key string) string {
	if s, ok := m[key].(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// formatElementsText encodes ScreenElements in a compact, LLM-friendly one-line-per-element
// format (~5x smaller than JSON) matching Mobile Use best practices.
func formatElementsText(elements []ScreenElement) string {
	lines := make([]string, 0, len(elements)+1)
	lines = append(lines, uiTextHeader)
	for _, el := range elements {
		parts := make([]string, 0, 10)
		if el.Ref != "" {
			parts = append(parts, el.Ref)
		}
		parts = append(parts, shortClassName(el.Type))
		if el.Text != "" {
			parts = append(parts, "text="+strconv.Quote(el.Text))
		}
		if el.Label != "" && el.Label != el.Text {
			parts = append(parts, "label="+strconv.Quote(el.Label))
		}
		if el.Name != "" && el.Name != el.Text && el.Name != el.Label {
			parts = append(parts, "name="+strconv.Quote(el.Name))
		}
		if el.Value != "" {
			parts = append(parts, "value="+strconv.Quote(el.Value))
		}
		if el.Identifier != "" {
			parts = append(parts, "id="+strconv.Quote(el.Identifier))
		}
		parts = append(parts, fmt.Sprintf("at=%d,%d", el.Rect.X, el.Rect.Y))
		parts = append(parts, fmt.Sprintf("size=%dx%d", el.Rect.Width, el.Rect.Height))
		if el.Focused {
			parts = append(parts, "focused")
		}
		if el.Selected {
			parts = append(parts, "selected")
		}
		if el.Checked {
			parts = append(parts, "checked")
		}
		if el.Enabled != nil && !*el.Enabled {
			parts = append(parts, "disabled")
		}
		lines = append(lines, strings.Join(parts, " "))
	}
	return strings.Join(lines, "\n")
}
