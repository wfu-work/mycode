package capture

import (
	"bytes"
	"context"
	"image/png"
	"math"
	"os"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// Load independently of the viewer. A missing input API must never prevent
// read-only sharing or cause a system authorization prompt.
var ax struct {
	trusted     func() bool
	prompt      func(ref) bool
	promptKey   ref
	system      func() ref
	app         func(int32) ref
	hit         func(ref, float32, float32, *ref) int32
	pid         func(ref, *int32) int32
	attribute   func(ref, objc.ID, *ref) int32
	timeout     func(ref, float32) int32
	action      func(ref, objc.ID) int32
	value       func(ref, uint32, *point) bool
	equal       func(ref, ref) bool
	retain      func(ref) ref
	autorelease func(ref) ref
	list        func(uint32, uint32) objc.ID
}
var inputAPI = sync.OnceValue(func() bool {
	if load() != nil {
		return false
	}
	for _, name := range []string{"ApplicationServices", "AppKit"} {
		if _, err := purego.Dlopen("/System/Library/Frameworks/"+name+".framework/"+name, purego.RTLD_NOW|purego.RTLD_GLOBAL); err != nil {
			return false
		}
	}
	for name, dst := range map[string]any{
		"AXIsProcessTrusted": &ax.trusted, "AXIsProcessTrustedWithOptions": &ax.prompt, "AXUIElementCreateSystemWide": &ax.system,
		"AXUIElementCreateApplication": &ax.app, "AXUIElementGetPid": &ax.pid,
		"AXUIElementCopyElementAtPosition": &ax.hit, "AXUIElementCopyAttributeValue": &ax.attribute,
		"AXUIElementPerformAction": &ax.action, "AXUIElementSetMessagingTimeout": &ax.timeout,
		"AXValueGetValue": &ax.value, "CFEqual": &ax.equal, "CFRetain": &ax.retain, "CFAutorelease": &ax.autorelease,
		"CGWindowListCopyWindowInfo": &ax.list,
	} {
		fn, err := purego.Dlsym(purego.RTLD_DEFAULT, name)
		if err != nil {
			return false
		}
		purego.RegisterFunc(dst, fn)
	}
	addr, err := purego.Dlsym(purego.RTLD_DEFAULT, "kAXTrustedCheckOptionPrompt")
	if err != nil {
		return false
	}
	var copyRef func(*ref, ref, uintptr) ref
	purego.RegisterLibFunc(&copyRef, purego.RTLD_DEFAULT, "memcpy")
	copyRef(&ax.promptKey, addr, 8)
	return ax.promptKey != 0 && objc.GetClass("SCScreenshotManager") != 0
})

func Trusted() bool { return inputAPI() && ax.trusted() }

// RequestAccessibility is only wired to an explicit local settings action.
func RequestAccessibility() {
	if !inputAPI() || ax.trusted() {
		return
	}
	defer pool()()
	opts := mac.dict(0, &ax.promptKey, &mac.yes, 1, 0, 0)
	if opts != 0 {
		defer mac.release(opts)
		ax.prompt(opts)
	}
}

func ns(s string) objc.ID {
	return objc.ID(objc.GetClass("NSString")).Send(sel("stringWithUTF8String:"), s)
}
func get(d objc.ID, k string) objc.ID    { return d.Send(sel("objectForKey:"), ns(k)) }
func number(d objc.ID, k string) float64 { return objc.Send[float64](get(d, k), sel("doubleValue")) }

// The on-screen list is front-to-back. Never activate, raise, or switch to
// another window. Reject even transient overlays at the selected location.
func placement(w Window, hit *point) (rect, error) {
	list := ax.list(1, 0)
	if list == 0 {
		return rect{}, ErrTarget
	}
	defer mac.release(ref(list))
	for i, n := 0, int(list.Send(sel("count"))); i < n; i++ {
		d := list.Send(sel("objectAtIndex:"), i)
		if number(d, "kCGWindowAlpha") <= 0 {
			continue
		}
		b := get(d, "kCGWindowBounds")
		bounds := rect{number(b, "X"), number(b, "Y"), number(b, "Width"), number(b, "Height")}
		if uint32(number(d, "kCGWindowNumber")) == w.ID {
			if int32(number(d, "kCGWindowOwnerPID")) != w.PID || number(d, "kCGWindowLayer") != 0 || bounds.W < 32 || bounds.H < 32 || hit != nil && !bounds.contains(*hit) {
				break
			}
			return bounds, nil
		}
		if hit != nil && bounds.contains(*hit) {
			break
		}
	}
	return rect{}, ErrTarget
}

func Snapshot(ctx context.Context, w Window) (*Frame, error) {
	if !inputAPI() {
		return nil, ErrUnsupported
	}
	defer pool()()
	before, err := placement(w, nil)
	if err != nil {
		return nil, err
	}
	filter, err := filterFor(ctx, w)
	if err != nil {
		return nil, err
	}
	defer filter.Send(sel("release"))
	scale := min(2.0, 1600/max(before.W, before.H))
	width, height := int(math.Round(before.W*scale)), int(math.Round(before.H*scale))
	if min(width, height) < 32 {
		return nil, ErrTarget
	}
	cfg := objc.ID(objc.GetClass("SCStreamConfiguration")).Send(sel("new"))
	defer cfg.Send(sel("release"))
	cfg.Send(sel("setWidth:"), width)
	cfg.Send(sel("setHeight:"), height)
	cfg.Send(sel("setIgnoreShadowsSingleWindow:"), true)
	cfg.Send(sel("setPreservesAspectRatio:"), false)
	cfg.Send(sel("setScalesToFit:"), true)
	cfg.Send(sel("setShowsCursor:"), false)
	ready := make(chan ref)
	cb := objc.NewBlock(func(_ objc.Block, cg ref, e objc.ID) {
		var retained ref
		if cg != 0 && e == 0 {
			retained = ax.retain(cg)
		}
		select {
		case ready <- retained:
		case <-ctx.Done():
			if retained != 0 {
				mac.release(retained)
			}
		}
	})
	defer cb.Release()
	objc.ID(objc.GetClass("SCScreenshotManager")).Send(sel("captureImageWithFilter:configuration:completionHandler:"), filter, cfg, cb)
	var cg ref
	select {
	case cg = <-ready:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if cg == 0 {
		return nil, ErrTarget
	}
	defer mac.release(cg)
	after, err := placement(w, nil)
	if err != nil || before != after {
		return nil, ErrTarget
	}
	rep := objc.ID(objc.GetClass("NSBitmapImageRep")).Send(sel("alloc")).Send(sel("initWithCGImage:"), cg)
	defer rep.Send(sel("release"))
	data := rep.Send(sel("representationUsingType:properties:"), 4, objc.ID(objc.GetClass("NSDictionary")).Send(sel("dictionary")))
	length := int(data.Send(sel("length")))
	if length <= 0 || length > 24<<20 {
		return nil, ErrTarget
	}
	pixels, err := png.Decode(bytes.NewReader(unsafe.Slice(objc.Send[*byte](data, sel("bytes")), length)))
	if err != nil || pixels.Bounds().Dx() != width || pixels.Bounds().Dy() != height {
		return nil, ErrTarget
	}
	return &Frame{pixels, w, before}, nil
}

func attribute(element ref, k string) ref {
	var value ref
	if element == 0 || ax.attribute(element, ns(k), &value) != 0 || value == 0 {
		return 0
	}
	// Release in this call's autorelease pool, including early returns.
	ax.autorelease(value)
	return value
}
func matches(element ref, k, v string) bool {
	a := attribute(element, k)
	return a != 0 && ax.equal(a, ref(ns(v)))
}
func flag(element ref, k string, expected bool) bool {
	a := attribute(element, k)
	return a != 0 && objc.Send[bool](objc.ID(a), sel("boolValue")) == expected
}
func standardWindow(win ref, b rect) bool {
	if !matches(win, "AXRole", "AXWindow") || !matches(win, "AXSubrole", "AXStandardWindow") || !flag(win, "AXModal", false) {
		return false
	}
	var p, size point
	pos, dimensions := attribute(win, "AXPosition"), attribute(win, "AXSize")
	return pos != 0 && dimensions != 0 && ax.value(pos, 1, &p) && ax.value(dimensions, 2, &size) && b == (rect{p.X, p.Y, size.X, size.Y})
}

// Perform only a public accessibility action on the exact element hit.
// There is no synthetic global mouse fallback for ambiguous/custom surfaces.
func Press(ctx context.Context, f *Frame, u, v float64, commit func(func() error) error) error {
	if !InRange(u, v) || !Trusted() {
		return ErrPermission
	}
	defer pool()()
	p := f.bounds.at(u, v)
	w := f.window
	if int(w.PID) == os.Getppid() {
		return ErrTarget
	} // The authorizing desktop host.
	process := objc.ID(objc.GetClass("NSRunningApplication")).Send(sel("runningApplicationWithProcessIdentifier:"), w.PID)
	if process == 0 {
		return ErrTarget
	}
	switch stringValue(process.Send(sel("bundleIdentifier"))) {
	case "com.apple.systempreferences", "com.apple.Passwords", "com.apple.keychainaccess", "com.apple.SecurityAgent", "com.apple.loginwindow", "com.apple.UserNotificationCenter", "com.apple.CoreServicesUIAgent":
		return ErrTarget
	}
	sys, app := ax.system(), ax.app(w.PID)
	if sys != 0 {
		defer mac.release(sys)
	}
	if app != 0 {
		defer mac.release(app)
	}
	if sys == 0 || app == 0 || ax.timeout(sys, 0.4) != 0 || !flag(app, "AXFrontmost", true) {
		return ErrTarget
	}
	hit := func() ref {
		var e ref
		if ax.hit(sys, float32(p.X), float32(p.Y), &e) != 0 || e == 0 {
			return 0
		}
		ax.autorelease(e)
		return e
	}
	element := hit()
	var pid int32
	if element == 0 || ax.pid(element, &pid) != 0 || pid != w.PID || ax.timeout(element, 0.4) != 0 {
		return ErrTarget
	}
	win, top, focus := attribute(element, "AXWindow"), attribute(element, "AXTopLevelUIElement"), attribute(app, "AXFocusedWindow")
	if win == 0 || top == 0 || focus == 0 || !ax.equal(top, win) || !ax.equal(focus, win) || !standardWindow(win, f.bounds) {
		return ErrTarget
	}
	if !matches(element, "AXRole", "AXButton") && !matches(element, "AXRole", "AXCheckBox") && !matches(element, "AXRole", "AXRadioButton") && !matches(element, "AXRole", "AXLink") {
		return ErrTarget
	}
	if sub := attribute(element, "AXSubrole"); sub != 0 && !ax.equal(sub, ref(ns("AXUnknown"))) {
		return ErrTarget
	}
	fresh, err := Snapshot(ctx, w)
	if err != nil || !f.unchanged(fresh, u, v) {
		return ErrTarget
	}
	again := hit()
	if again == 0 || !ax.equal(again, element) || !flag(app, "AXFrontmost", true) || !flag(element, "AXEnabled", true) || ctx.Err() != nil {
		return ErrTarget
	}
	return commit(func() error {
		if b, err := placement(w, &p); err != nil || b != f.bounds || ctx.Err() != nil {
			return ErrTarget
		}
		if ax.action(element, ns("AXPress")) != 0 {
			return ErrSuspended
		}
		return nil
	})
}
