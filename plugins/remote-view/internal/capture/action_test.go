package capture

import (
	"math"
	"strings"
	"testing"
)

func TestInputAllowlist(t *testing.T) {
	x, y, bad := 0.0, 0.8, math.NaN()
	for _, a := range []Action{{Kind: "drag", X: &x, Y: &y}, {Kind: "tap"}, {Kind: "text", Text: "你好👋"}, {Kind: "clipboardWrite", Text: "a\nb"}, {Kind: "rightScroll"}, {Kind: "undo"}} {
		if !a.Valid() {
			t.Fatal(a.Kind)
		}
	}
	for _, a := range []Action{{}, {Kind: "arbitraryKey"}, {Kind: "drag", X: &x}, {Kind: "drag", X: &x, Y: &bad}, {Kind: "tap", Y: &y}, {Kind: "copy", Text: "reject"}, {Kind: "text", Text: "ab\n"}, {Kind: "text", Text: strings.Repeat("界", 171)}, {Kind: "clipboardWrite", Text: "\x00"}, {Kind: "clipboardRead", Text: "data"}} {
		if a.Valid() {
			t.Fatal(a.Kind)
		}
	}
	for _, kind := range []string{"copy", "paste", "clipboardRead", "clipboardWrite"} {
		if !(Action{Kind: kind}).Clipboard() {
			t.Fatal(kind)
		}
	}
}
func TestDistinctCaptureTargets(t *testing.T) {
	if (Window{}).valid() || (Window{Display: 1, PID: 2, ID: 3}).valid() || !(Window{Display: 1}).valid() || !(Window{PID: 2, ID: 3}).valid() {
		t.Fatal("ambiguous capture target")
	}
}
