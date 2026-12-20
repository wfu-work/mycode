package capture

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"time"

	"github.com/ebitengine/purego/objc"
)

// pool pins the autorelease pool to the calling goroutine's native thread.
func pool() func() {
	runtime.LockOSThread()
	p := objc.ID(objc.GetClass("NSAutoreleasePool")).Send(sel("new"))
	return func() { p.Send(sel("drain")); runtime.UnlockOSThread() }
}

func stringValue(v objc.ID) string {
	if v == 0 {
		return ""
	}
	return objc.Send[string](v, sel("UTF8String"))
}

// content returns a retained SCShareableContent. The process-only selector
// is reserved for the self test and never falls back to global enumeration.
func content(ctx context.Context, own bool) (objc.ID, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if !own && !mac.preflight() {
		return 0, ErrPermission
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	type result struct {
		value objc.ID
		err   error
	}
	ready := make(chan result)
	cb := objc.NewBlock(func(_ objc.Block, v, e objc.ID) {
		r := result{}
		if e != 0 || v == 0 {
			r.err = fmt.Errorf("SCShareableContent (code %d)", int64(e.Send(sel("code"))))
		} else {
			r.value = v.Send(sel("retain"))
		}
		select {
		case ready <- r:
		case <-ctx.Done():
			r.value.Send(sel("release"))
		}
	})
	defer cb.Release()
	class := objc.ID(objc.GetClass("SCShareableContent"))
	if own {
		class.Send(sel("getCurrentProcessShareableContentWithCompletionHandler:"), cb)
	} else {
		class.Send(sel("getShareableContentExcludingDesktopWindows:onScreenWindowsOnly:completionHandler:"), true, true, cb)
	}
	select {
	case r := <-ready:
		return r.value, r.err
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

// A window ID by itself can be reused. Never select by title, by most recent
// focus or by falling back to the display containing a missing window.
func eachWindow(ctx context.Context, own bool, fn func(Window, objc.ID) bool) error {
	c, err := content(ctx, own)
	if err != nil {
		return err
	}
	defer c.Send(sel("release"))
	list := c.Send(sel("windows"))
	count := int(list.Send(sel("count")))
	for i := 0; i < count; i++ {
		w := list.Send(sel("objectAtIndex:"), i)
		app := w.Send(sel("owningApplication"))
		pid := int32(app.Send(sel("processID")))
		if pid <= 0 || (own && int(pid) != os.Getpid()) || w.Send(sel("windowLayer")) != 0 || !objc.Send[bool](w, sel("isOnScreen")) {
			continue
		}
		entry := Window{Bundle: stringValue(app.Send(sel("bundleIdentifier"))), ID: uint32(w.Send(sel("windowID"))), PID: pid, App: stringValue(app.Send(sel("applicationName"))), Title: stringValue(w.Send(sel("title")))}
		if entry.ID != 0 && fn(entry, w) {
			break
		}
	}
	return nil
}

func Windows(ctx context.Context, own bool) ([]Window, error) {
	if err := load(); err != nil {
		return nil, err
	}
	defer pool()()
	windows := []Window{}
	err := eachWindow(ctx, own, func(w Window, _ objc.ID) bool { windows = append(windows, w); return false })
	return windows, err
}

// Display capture is a distinct local selection. A missing window never
// falls back to a display, and a removed display never falls back to main.
func eachDisplay(ctx context.Context, fn func(Window, objc.ID) bool) error {
	c, err := content(ctx, false)
	if err != nil {
		return err
	}
	defer c.Send(sel("release"))
	list := c.Send(sel("displays"))
	for i, n := 0, int(list.Send(sel("count"))); i < n; i++ {
		d := list.Send(sel("objectAtIndex:"), i)
		id := uint32(d.Send(sel("displayID")))
		q := Window{Display: id, App: fmt.Sprintf("▣ %d · %d × %d", i+1, d.Send(sel("width")), d.Send(sel("height")))}
		if id != 0 && fn(q, d) {
			break
		}
	}
	return nil
}

func Displays(ctx context.Context) ([]Window, error) {
	if err := load(); err != nil {
		return nil, err
	}
	defer pool()()
	var list []Window
	err := eachDisplay(ctx, func(w Window, _ objc.ID) bool { list = append(list, w); return false })
	return list, err
}

func filterFor(ctx context.Context, target Window) (objc.ID, error) {
	if !target.valid() {
		return 0, ErrTarget
	}
	// The sidecar has no AppKit window to initialize CoreGraphics. Resolve
	// the display connection before creating either SCContentFilter; a cold
	// filter can otherwise abort the process in CGS_REQUIRE_INIT.
	if mac.mainDisplay() == 0 {
		return 0, ErrSuspended
	}
	if target.Display != 0 {
		var filter objc.ID
		err := eachDisplay(ctx, func(w Window, id objc.ID) bool {
			if w.Display != target.Display {
				return false
			}
			empty := objc.ID(objc.GetClass("NSArray")).Send(sel("array"))
			filter = objc.ID(objc.GetClass("SCContentFilter")).Send(sel("alloc")).Send(sel("initWithDisplay:excludingWindows:"), id, empty)
			return true
		})
		if err != nil {
			return 0, err
		}
		if filter == 0 {
			return 0, ErrTarget
		}
		return filter, nil
	}
	var filter objc.ID
	err := eachWindow(ctx, int(target.PID) == os.Getpid(), func(w Window, id objc.ID) bool {
		if target.ID != w.ID || target.PID != w.PID || (target.Bundle != "" && w.Bundle != target.Bundle) {
			return false
		}
		filter = objc.ID(objc.GetClass("SCContentFilter")).Send(sel("alloc")).Send(sel("initWithDesktopIndependentWindow:"), id)
		return true
	})
	if err != nil {
		return 0, err
	}
	if filter == 0 {
		return 0, fmt.Errorf("%w (window lookup)", ErrTarget)
	}
	return filter, nil
}
