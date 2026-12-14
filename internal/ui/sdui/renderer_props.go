package sdui

import (
	"fmt"
	"strings"

	contractsdui "mycode/internal/contract/sdui"

	s "github.com/egoist/mygo/style"
)

// ---------------------------------------------------------------------------
// Prop Helpers (handles localized maps, numeric JSON float64, slices)
// ---------------------------------------------------------------------------

func bindKeyFor(node contractsdui.UINode, fallbackKey string) string {
	if k := strings.TrimSpace(node.BindKey); k != "" {
		return k
	}
	if id := strings.TrimSpace(node.ID); id != "" {
		return id
	}
	return fallbackKey
}

func propString(props map[string]any, key, locale string) string {
	if props == nil {
		return ""
	}
	v, ok := props[key]
	if !ok || v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return x
	case contractsdui.LocalizedText:
		return x.Resolve(locale, "")
	case map[string]string:
		return contractsdui.LocalizedText(x).Resolve(locale, "")
	case map[string]any:
		lt := make(contractsdui.LocalizedText, len(x))
		for k, val := range x {
			if s, ok := val.(string); ok {
				lt[k] = s
			}
		}
		return lt.Resolve(locale, "")
	default:
		return fmt.Sprint(x)
	}
}

func propBool(props map[string]any, key string, def bool) bool {
	if props == nil {
		return def
	}
	v, ok := props[key]
	if !ok || v == nil {
		return def
	}
	if b, ok := v.(bool); ok {
		return b
	}
	return def
}

func propFloat(props map[string]any, key string, def float32) float32 {
	if props == nil {
		return def
	}
	v, ok := props[key]
	if !ok || v == nil {
		return def
	}
	switch x := v.(type) {
	case float64:
		return float32(x)
	case float32:
		return x
	case int:
		return float32(x)
	case int64:
		return float32(x)
	default:
		return def
	}
}

func propStringSlice(props map[string]any, key, locale string) []string {
	if props == nil {
		return nil
	}
	v, ok := props[key]
	if !ok || v == nil {
		return nil
	}
	switch x := v.(type) {
	case []string:
		return x
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			switch it := item.(type) {
			case string:
				out = append(out, it)
			case map[string]any:
				lt := make(contractsdui.LocalizedText, len(it))
				for k, val := range it {
					if str, ok := val.(string); ok {
						lt[k] = str
					}
				}
				out = append(out, lt.Resolve(locale, ""))
			default:
				out = append(out, fmt.Sprint(it))
			}
		}
		return out
	default:
		return nil
	}
}

func propMatrix(props map[string]any, key string) [][]string {
	if props == nil {
		return nil
	}
	v, ok := props[key]
	if !ok || v == nil {
		return nil
	}
	switch x := v.(type) {
	case [][]string:
		return x
	case []any:
		out := make([][]string, 0, len(x))
		for _, rowAny := range x {
			switch row := rowAny.(type) {
			case []string:
				out = append(out, row)
			case []any:
				r := make([]string, 0, len(row))
				for _, cell := range row {
					r = append(r, fmt.Sprint(cell))
				}
				out = append(out, r)
			}
		}
		return out
	default:
		return nil
	}
}

type tableCellSpec struct {
	text    string
	tone    contractsdui.Tone
	badge   bool
	mono    bool
	muted   bool
	weight  string
	tooltip string
}

func resolveAnyString(v any, locale string) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case contractsdui.LocalizedText:
		return x.Resolve(locale, "")
	case map[string]string:
		return contractsdui.LocalizedText(x).Resolve(locale, "")
	case map[string]any:
		lt := make(contractsdui.LocalizedText, len(x))
		for k, val := range x {
			if str, ok := val.(string); ok {
				lt[k] = str
			}
		}
		return lt.Resolve(locale, "")
	default:
		return fmt.Sprint(x)
	}
}

func parseTableCell(v any, locale string) tableCellSpec {
	switch x := v.(type) {
	case string:
		return tableCellSpec{text: x}
	case contractsdui.LocalizedText:
		return tableCellSpec{text: x.Resolve(locale, "")}
	case map[string]string:
		return tableCellSpec{text: contractsdui.LocalizedText(x).Resolve(locale, "")}
	case map[string]any:
		if _, hasText := x["text"]; hasText {
			return tableCellSpec{
				text:    resolveAnyString(x["text"], locale),
				tone:    contractsdui.Tone(strings.ToLower(strings.TrimSpace(resolveAnyString(x["tone"], locale)))),
				badge:   propBool(x, "badge", false),
				mono:    propBool(x, "mono", false),
				muted:   propBool(x, "muted", false),
				weight:  strings.ToLower(strings.TrimSpace(resolveAnyString(x["weight"], locale))),
				tooltip: resolveAnyString(x["tooltip"], locale),
			}
		}
		return tableCellSpec{text: resolveAnyString(x, locale)}
	default:
		return tableCellSpec{text: fmt.Sprint(x)}
	}
}

func propTableRows(props map[string]any, key, locale string) [][]tableCellSpec {
	if props == nil {
		return nil
	}
	v, ok := props[key]
	if !ok || v == nil {
		return nil
	}
	switch x := v.(type) {
	case [][]string:
		out := make([][]tableCellSpec, 0, len(x))
		for _, row := range x {
			r := make([]tableCellSpec, len(row))
			for i, c := range row {
				r[i] = tableCellSpec{text: c}
			}
			out = append(out, r)
		}
		return out
	case []any:
		out := make([][]tableCellSpec, 0, len(x))
		for _, rowAny := range x {
			switch row := rowAny.(type) {
			case []string:
				r := make([]tableCellSpec, len(row))
				for i, c := range row {
					r[i] = tableCellSpec{text: c}
				}
				out = append(out, r)
			case []any:
				r := make([]tableCellSpec, len(row))
				for i, c := range row {
					r[i] = parseTableCell(c, locale)
				}
				out = append(out, r)
			}
		}
		return out
	default:
		return nil
	}
}

func propFloatSlice(props map[string]any, key string) []float32 {
	if props == nil {
		return nil
	}
	v, ok := props[key]
	if !ok || v == nil {
		return nil
	}
	switch x := v.(type) {
	case []float32:
		return x
	case []float64:
		out := make([]float32, len(x))
		for i, n := range x {
			out[i] = float32(n)
		}
		return out
	case []any:
		out := make([]float32, 0, len(x))
		for _, item := range x {
			switch n := item.(type) {
			case float64:
				out = append(out, float32(n))
			case float32:
				out = append(out, n)
			case int:
				out = append(out, float32(n))
			case int64:
				out = append(out, float32(n))
			}
		}
		return out
	default:
		return nil
	}
}

func parseHexColor(raw string) (s.Color, bool) {
	c := strings.TrimSpace(raw)
	if len(c) != 7 || c[0] != '#' {
		return s.Color{}, false
	}
	for i := 1; i < 7; i++ {
		ch := c[i]
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')) {
			return s.Color{}, false
		}
	}
	return s.Hex(c), true
}

func alignAttr(raw string) s.Attr {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "start":
		return s.Align(s.Start)
	case "end":
		return s.Align(s.End)
	case "stretch":
		return s.Align(s.Stretch)
	default:
		return s.Align(s.Center)
	}
}

func justifyAttr(raw string) (s.Attr, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "between", "space_between", "space-between":
		return s.Justify(s.SpaceBetween), true
	case "center":
		return s.Justify(s.Center), true
	case "end":
		return s.Justify(s.End), true
	case "start":
		return s.Justify(s.Start), true
	default:
		return s.Attr{}, false
	}
}
