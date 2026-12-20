package capture

import (
	"context"
	"math"
	"sync"
	"unicode/utf16"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// Only per-process events. The global event tap is never used.
var events struct {
	field    func(ref, uint32, int64)
	setType  func(ref, uint32)
	location func(ref) point

	key   func(ref, uint16, bool) ref
	flags func(ref, uint64)
	text  func(ref, uintptr, *uint16)
	post  func(int32, ref)
}
var eventAPI = sync.OnceValue(func() bool {
	for name, dst := range map[string]any{
		"CGEventGetLocation":          &events.location,
		"CGEventSetType":              &events.setType,
		"CGEventSetIntegerValueField": &events.field, "CGEventCreateKeyboardEvent": &events.key, "CGEventSetFlags": &events.flags,
		"CGEventKeyboardSetUnicodeString": &events.text, "CGEventPostToPid": &events.post,
	} {
		f, err := purego.Dlsym(purego.RTLD_DEFAULT, name)
		if err != nil {
			return false
		}
		purego.RegisterFunc(dst, f)
	}
	return true
})

// On a display grant, resolve the actual frontmost ordinary window at
// the selected point. Never activate a background application.
func displayTarget(p point) (Window, error) {
	list := ax.list(1, 0)
	if list == 0 {
		return Window{}, ErrTarget
	}
	defer mac.release(ref(list))
	for i, n := 0, int(list.Send(sel("count"))); i < n; i++ {
		d := list.Send(sel("objectAtIndex:"), i)
		if number(d, "kCGWindowAlpha") <= 0 {
			continue
		}
		b := get(d, "kCGWindowBounds")
		bounds := rect{number(b, "X"), number(b, "Y"), number(b, "Width"), number(b, "Height")}
		if !bounds.contains(p) || systemBackdrop(d, bounds) {
			continue
		}
		if number(d, "kCGWindowLayer") != 0 {
			return Window{}, ErrCovered
		}
		w := Window{ID: uint32(number(d, "kCGWindowNumber")), PID: int32(number(d, "kCGWindowOwnerPID"))}
		if w.valid() {
			return w, nil
		}
		break
	}
	return Window{}, ErrTarget
}

func focusedEditor(app, element ref) bool {
	focus := attribute(app, "AXFocusedUIElement")
	return focus != 0 && ax.equal(focus, element) && (matches(focus, "AXRole", "AXTextArea") || matches(focus, "AXRole", "AXTextField") || matches(focus, "AXRole", "AXComboBox")) && !matches(focus, "AXSubrole", "AXSecureTextField")
}

func pasteboard(a Action, out *string) error {
	board := objc.ID(objc.GetClass("NSPasteboard")).Send(sel("generalPasteboard"))
	kind := ns("public.utf8-plain-text")
	if board == 0 {
		return ErrControl
	}
	if a.Kind == "clipboardRead" {
		v := board.Send(sel("stringForType:"), kind)
		if v == 0 || v.Send(sel("length")) > 512 {
			return ErrControl
		}
		s := stringValue(v)
		if !ValidText(s, true) {
			return ErrControl
		}
		*out = s
		return nil
	}
	board.Send(sel("clearContents"))
	if !objc.Send[bool](board, sel("setString:forType:"), ns(a.Text), kind) {
		return ErrSuspended
	}
	return nil
}

const cmdMask = 1 << 20

var shortcuts = map[string]struct {
	code  uint16
	flags uint64
}{
	"enter": {36, 0}, "backspace": {51, 0}, "escape": {53, 0}, "tab": {48, 0},
	"arrowLeft": {123, 0}, "arrowRight": {124, 0}, "arrowDown": {125, 0}, "arrowUp": {126, 0},
	"selectAll": {0, cmdMask}, "undo": {6, cmdMask}, "redo": {6, cmdMask | 1<<17}, "copy": {8, cmdMask}, "paste": {9, cmdMask},
}

// A PID-directed event bypasses global WindowServer hit testing. Start
// with an NSEvent so the event carries the verified window number and
// AppKit's bottom-left window coordinates. Setting a global location on
// the resulting CGEvent would discard its window-relative coordinates.
func windowMouse(w Window, b rect, which uint32, q point) ref {
	target := point{q.X - b.X, q.Y - b.Y}
	local := point{target.X, b.H - target.Y}
	now := objc.Send[float64](objc.ID(objc.GetClass("NSProcessInfo")).Send(sel("processInfo")), sel("systemUptime"))
	// For a foreign window AppKit initially flips Y relative to the main
	// display, since it has no local NSWindow. Measure the conversion on
	// an unsent event, compensate once and verify the final coordinates.
	for attempt := 0; attempt < 2; attempt++ {
		event := objc.ID(objc.GetClass("NSEvent")).Send(sel("mouseEventWithType:location:modifierFlags:timestamp:windowNumber:context:eventNumber:clickCount:pressure:"),
			uintptr(which), local, uintptr(0), now, int64(w.ID), objc.ID(0), int64(0), int64(1), float32(1))
		cg := ref(event.Send(sel("CGEvent")))
		if cg == 0 || uint32(event.Send(sel("windowNumber"))) != w.ID {
			return 0
		}
		got := events.location(cg)
		if math.Abs(got.X-target.X) < 0.01 && math.Abs(got.Y-target.Y) < 0.01 {
			return ax.retain(cg)
		}
		local.Y += got.Y - target.Y
	}
	return 0
}

func postAction(ctx context.Context, w Window, b rect, p, end point, a Action, out *string) error {
	if a.Kind == "clipboardRead" || a.Kind == "clipboardWrite" {
		return pasteboard(a, out)
	}
	if !eventAPI() {
		return ErrControl
	}
	var queue []ref
	defer func() {
		for _, e := range queue {
			if e != 0 {
				mac.release(e)
			}
		}
	}()
	switch a.Kind {
	case "up", "down", "left", "rightScroll":
		e := windowMouse(w, b, 5, p) // mouse moved
		if e == 0 {
			return ErrControl
		}
		events.setType(e, 22) // kCGEventScrollWheel
		axis, delta := uint32(0), int64(3)
		if a.Kind == "left" || a.Kind == "rightScroll" {
			axis = 1
		}
		if a.Kind == "down" || a.Kind == "rightScroll" {
			delta = -delta
		}
		events.field(e, 11+axis, delta)     // kCGScrollWheelEventDeltaAxis1/2
		events.field(e, 93+axis, delta<<16) // fixed point lines
		events.field(e, 96+axis, delta*10)  // points
		queue = append(queue, e)
	case "tap", "right", "drag":
		down, up := uint32(1), uint32(2)
		if a.Kind == "right" {
			down, up = 3, 4
		}
		queue = append(queue, windowMouse(w, b, down, p))
		if a.Kind == "drag" {
			if !b.contains(end) {
				return ErrTarget
			}
			for i := 1; i <= 12; i++ {
				q := point{p.X + (end.X-p.X)*float64(i)/12, p.Y + (end.Y-p.Y)*float64(i)/12}
				if actual, err := placement(w, &q); err != nil || actual != b {
					return ErrCovered
				}
				queue = append(queue, windowMouse(w, b, 6, q))
			}
		}
		queue = append(queue, windowMouse(w, b, up, end))
	default:
		spec, ok := shortcuts[a.Kind]
		if !ok && a.Kind != "text" {
			return ErrControl
		}
		for _, down := range []bool{true, false} {
			e := events.key(0, spec.code, down)
			if e == 0 {
				return ErrControl
			}
			queue = append(queue, e)
			events.flags(e, spec.flags)
			if a.Kind == "text" {
				units := utf16.Encode([]rune(a.Text))
				events.text(e, uintptr(len(units)), &units[0])
			}
		}
	}
	for _, e := range queue {
		if e == 0 {
			return ErrControl
		}
		// A per-process mouse event does not pass through WindowServer's
		// global hit testing. Bind both public window fields to the same
		// locally verified NSWindow, without moving the system pointer.
		if !a.keyboard() {
			events.field(e, 91, int64(w.ID)) // kCGMouseEventWindowUnderMousePointer
			events.field(e, 92, int64(w.ID)) // ...ThatCanHandleThisEvent
			if a.Kind == "tap" || a.Kind == "right" || a.Kind == "drag" {
				events.field(e, 1, 1) // kCGMouseEventClickState
			}
		}
	}
	if ctx.Err() != nil {
		return ErrTarget
	}
	// Send complete down/up pairs. A cancellation cannot leave a key held.
	for _, e := range queue {
		events.post(w.PID, e)
	}
	return nil
}
