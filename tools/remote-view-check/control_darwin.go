package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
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
		if os.Getenv("MYCODE_CHECK_CHILD") == "1" {
			// Only bring this freshly created test fixture to the front.
			app := objc.ID(objc.GetClass("NSApplication")).Send(sel("sharedApplication"))
			app.Send(sel("setActivationPolicy:"), 0)
			app.Send(sel("activateIgnoringOtherApps:"), true)
			w.Send(sel("makeKeyAndOrderFront:"), objc.ID(0))
		}
		installed <- uint32(w.Send(sel("windowNumber")))
		return
	}
	installed <- 0
}
func controlCheck(ctx context.Context, w capture.Window) error {
	id := <-installed
	if int(w.PID) != os.Getpid() || id == 0 || w.ID != 0 && w.ID != id {
		return capture.ErrTarget
	}
	if os.Getenv("MYCODE_CHECK_CHILD") == "1" {
		// Pass only the ID of the checkbox window installed by this process.
		pipe := os.NewFile(3, "fixture")
		if pipe == nil {
			return capture.ErrTarget
		}
		if _, err := fmt.Fprintln(pipe, id); err != nil {
			return err
		}
		pipe.Close()
		return checkState(ctx)
	}
	if w.ID != id {
		return capture.ErrTarget
	}
	return pressFixture(ctx, w, true)
}

func pressFixture(ctx context.Context, w capture.Window, local bool) error {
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
	commit := func(send func() error) error { return send() }
	if *mousePair && !local {
		// The parent cannot inspect the child's checkbox directly. The
		// child must independently observe its value changing before exit.
		_, err = capture.Perform(ctx, frame, 0.405, 0.5, capture.Action{Kind: "tap"}, commit)
		return err
	}
	if err = capture.Press(ctx, frame, 0.405, 0.5, commit); err != nil {
		if err != capture.ErrSuspended {
			return err
		}
		fmt.Println("AXPress returned an uncertain result; checking the fixture without retrying")
	}
	if !local {
		return nil
	}
	return checkState(ctx)
}

func checkState(ctx context.Context) error {
	budget := time.Second
	if os.Getenv("MYCODE_CHECK_CHILD") == "1" {
		budget = 12 * time.Second
	}
	limit, cancel := context.WithTimeout(ctx, budget)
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
					fmt.Println("Input verified on the fixture checkbox")
					return nil
				}
			case <-limit.Done():
				return limit.Err()
			}
		}
	}
}

// Only a new child of this executable can supply the test window. No external
// PID, title, coordinates or window ID are accepted from the command line.
func controlPair(ctx context.Context) error {
	if ok, err := capture.Status(); err != nil {
		return err
	} else if !ok {
		return capture.ErrPermission
	}
	if !*capturePair && !capture.Trusted() {
		return fmt.Errorf("accessibility permission required")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	defer r.Close()
	defer w.Close()
	child := exec.CommandContext(ctx, exe, "-control")
	child.ExtraFiles = []*os.File{w}
	child.Env = append(os.Environ(), "MYCODE_CHECK_CHILD=1")
	child.Stdout, child.Stderr = os.Stdout, os.Stderr
	if err = child.Start(); err != nil {
		return err
	}
	w.Close()
	scan := bufio.NewScanner(r)
	if !scan.Scan() {
		_ = child.Wait()
		return capture.ErrTarget
	}
	id, err := strconv.ParseUint(scan.Text(), 10, 32)
	if err == nil && id != 0 {
		target := capture.Window{ID: uint32(id), PID: int32(child.Process.Pid)}
		if *capturePair {
			defer func() { _ = child.Process.Kill(); _ = child.Wait() }()
			// Run video before taking any snapshot. Snapshot bounds queries
			// also initialize CoreGraphics and would mask cold-start failures.
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
			stats, err := capture.Run(ctx, target, 3*time.Second, nil)
			if err != nil {
				return err
			}
			if stats.Keyframes == 0 {
				return capture.ErrNoFrames
			}
			thumbnail, err := capture.Thumbnail(ctx, target)
			if err != nil {
				return err
			}
			fmt.Printf("cross-process frames=%d keyframes=%d first=%dms thumbnail=%d bytes\n", stats.Frames, stats.Keyframes, stats.FirstFrameMS, len(thumbnail))
			return nil
		}
		err = pressFixture(ctx, target, false)
	} else {
		err = capture.ErrTarget
	}
	if err != nil {
		_ = child.Process.Kill()
		_ = child.Wait()
		return err
	}
	return child.Wait()
}
