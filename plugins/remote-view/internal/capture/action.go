package capture

import (
	"unicode"
	"unicode/utf8"
)

// Action never carries a PID, window ID, virtual key code or modifier mask.
type Action struct {
	Kind string   `json:"kind"`
	Text string   `json:"text,omitempty"`
	X    *float64 `json:"x,omitempty"`
	Y    *float64 `json:"y,omitempty"`
}

func (a Action) Clipboard() bool {
	switch a.Kind {
	case "clipboardRead", "clipboardWrite", "copy", "paste":
		return true
	}
	return false
}

func ValidText(s string, multiline bool) bool {
	if s == "" || !utf8.ValidString(s) || len(s) > 512 {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) && !(multiline && (r == '\n' || r == '\r' || r == '\t')) {
			return false
		}
	}
	return true
}
func (a Action) Valid() bool {
	if a.Kind == "drag" {
		return a.Text == "" && a.X != nil && a.Y != nil && InRange(*a.X, *a.Y)
	}
	if a.X != nil || a.Y != nil {
		return false
	}
	switch a.Kind {
	case "text", "clipboardWrite":
		return ValidText(a.Text, a.Kind == "clipboardWrite")
	case "tap", "right", "up", "down", "left", "rightScroll", "enter", "backspace", "tab", "escape", "selectAll", "undo", "redo", "copy", "paste", "clipboardRead", "arrowLeft", "arrowRight", "arrowUp", "arrowDown":
		return a.Text == ""
	}
	return false
}
func (a Action) keyboard() bool {
	switch a.Kind {
	case "tap", "drag", "right", "up", "down", "left", "rightScroll", "clipboardRead", "clipboardWrite", "":
		return false
	}
	return true
}
