package capture

import "testing"

func TestOnlySystemDockDisplayBackdropIsExempt(t *testing.T) {
	main := rect{0, 0, 1710, 1107}
	second := rect{-1920, -100, 1920, 1080}
	screens := []rect{main, second}
	const exe = "/System/Library/CoreServices/Dock.app/Contents/MacOS/Dock"
	for _, screen := range screens {
		if !dockBackdrop(20, "Dock", "com.apple.dock", exe, screen, screens) {
			t.Fatal("system backing surface", screen)
		}
	}
	for _, tc := range []struct {
		layer              int
		name, bundle, path string
		bounds             rect
	}{
		{0, "Dock", "com.apple.dock", exe, main},
		{20, "Menu", "com.apple.dock", exe, main},
		{20, "Dock", "demo", exe, main},
		{20, "Dock", "com.apple.dock", "/tmp/Dock", main},
		{20, "Dock", "com.apple.dock", exe, rect{0, 1020, 1710, 87}},
		{20, "Dock", "com.apple.dock", exe, rect{1, 0, 1710, 1107}},
	} {
		if dockBackdrop(tc.layer, tc.name, tc.bundle, tc.path, tc.bounds, screens) {
			t.Fatal("allowed an overlay", tc)
		}
	}
	if dockBackdrop(20, "Dock", "com.apple.dock", exe, main, nil) {
		t.Fatal("missing display information")
	}
}
