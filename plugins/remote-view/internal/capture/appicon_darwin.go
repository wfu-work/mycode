package capture

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/png"
	"runtime"
	"sync"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

var iconAPI struct {
	rgb    func() ref
	bitmap func(*byte, uintptr, uintptr, uintptr, uintptr, ref, uint32) ref
	draw   func(ref, rect, ref)
}

var loadIconAPI = sync.OnceValue(func() bool {
	if load() != nil {
		return false
	}
	if _, err := purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_NOW|purego.RTLD_GLOBAL); err != nil {
		return false
	}
	for name, dst := range map[string]any{"CGColorSpaceCreateDeviceRGB": &iconAPI.rgb, "CGBitmapContextCreate": &iconAPI.bitmap, "CGContextDrawImage": &iconAPI.draw} {
		fn, err := purego.Dlsym(purego.RTLD_DEFAULT, name)
		if err != nil {
			return false
		}
		purego.RegisterFunc(dst, fn)
	}
	return true
})

// AppIcon uses only locally enumerated applications. No paths, icons or
// bundle IDs are included in the mobile source directory.
func AppIcon(bundle string, pid int32) string {
	if !loadIconAPI() {
		return ""
	}
	defer pool()()
	var icon objc.ID
	if pid > 0 {
		app := objc.ID(objc.GetClass("NSRunningApplication")).Send(sel("runningApplicationWithProcessIdentifier:"), pid)
		if app != 0 && (bundle == "" || stringValue(app.Send(sel("bundleIdentifier"))) == bundle) {
			icon = app.Send(sel("icon"))
		}
	}
	if icon == 0 && bundle != "" {
		workspace := objc.ID(objc.GetClass("NSWorkspace")).Send(sel("sharedWorkspace"))
		url := workspace.Send(sel("URLForApplicationWithBundleIdentifier:"), ns(bundle))
		if url != 0 {
			icon = workspace.Send(sel("iconForFile:"), url.Send(sel("path")))
		}
	}
	if icon == 0 {
		return ""
	}
	const side = 64
	bounds := rect{W: side, H: side}
	img := icon.Send(sel("CGImageForProposedRect:context:hints:"), &bounds, uintptr(0), uintptr(0))
	if img == 0 {
		return ""
	}
	space := iconAPI.rgb()
	if space == 0 {
		return ""
	}
	defer mac.release(space)
	rgba := image.NewRGBA(image.Rect(0, 0, side, side))
	// kCGImageAlphaPremultipliedLast matches Go's image.RGBA format.
	ctx := iconAPI.bitmap(&rgba.Pix[0], side, side, 8, side*4, space, 1)
	if ctx == 0 {
		return ""
	}
	iconAPI.draw(ctx, rect{W: side, H: side}, ref(img))
	mac.release(ctx)
	runtime.KeepAlive(rgba)
	var out bytes.Buffer
	if png.Encode(&out, rgba) != nil {
		return ""
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(out.Bytes())
}
