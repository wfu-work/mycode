package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/ebitengine/purego/objc"
	"mycode-plugin-remote-view/internal/capture"
)

var sel = objc.RegisterName
var checked func() <-chan bool
var installed = make(chan uint32, 1)

// Called on the AppKit UI thread. The button is local to this process.
func installFixture(update func(func())) {
	windows := objc.ID(objc.GetClass("NSApplication")).Send(sel("sharedApplication")).Send(sel("windows"))
	for i, n := 0, int(windows.Send(sel("count"))); i < n; i++ {
		w := windows.Send(sel("objectAtIndex:"), i)
		if objc.Send[string](w.Send(sel("title")), sel("UTF8String")) != "MyCode · Remote View" {
			continue
		}
		button := objc.ID(objc.GetClass("NSButton")).Send(sel("alloc")).Send(sel("initWithFrame:"), struct{ X, Y, W, H float64 }{380, 230, 200, 80})
		button.Send(sel("setButtonType:"), 3)
		button.Send(sel("setTitle:"), objc.ID(objc.GetClass("NSString")).Send(sel("stringWithUTF8String:"), "Test click"))
		w.Send(sel("contentView")).Send(sel("addSubview:"), button)
		checked = func() <-chan bool {
			ch := make(chan bool, 1)
			update(func() { ch <- button.Send(sel("state")) == 1 })
			return ch
		}
		button.Send(sel("release"))
		installed <- uint32(w.Send(sel("windowNumber")))
		return
	}
	installed <- 0
}
func controlCheck(ctx context.Context, w capture.Window) error {
	if int(w.PID) != os.Getpid() || w.ID != <-installed {
		return capture.ErrTarget
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Second):
	}
	frame, err := capture.Snapshot(ctx, w)
	if err != nil {
		return err
	}
	data, err := frame.JPEG()
	if err != nil {
		return err
	}
	fmt.Println("snapshot", frame.Pixels.Bounds(), len(data), "bytes")
	if !capture.Trusted() {
		fmt.Println("SKIP AXPress (no Accessibility permission)")
		return nil
	}
	if err = capture.Press(ctx, frame, 0.405, 0.5, func(send func() error) error { return send() }); err != nil {
		return err
	}
	limit, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-limit.Done():
			return fmt.Errorf("test checkbox did not change: %w", limit.Err())
		case <-ticker.C:
			select {
			case ok := <-checked():
				if ok {
					fmt.Println("AXPress verified on the fixture checkbox")
					return nil
				}
			case <-limit.Done():
				return limit.Err()
			}
		}
	}
}
