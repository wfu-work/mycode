package capture

// Only the full-display backing window of the system Dock can pass through.
// The actual Dock, menus, other layers and unverified owners still block.
// A fresh AX hit on the same enabled element is required after this check.
func dockBackdrop(layer int, name, bundle, executable string, bounds rect, displays []rect) bool {
	if layer != 20 || name != "Dock" || bundle != "com.apple.dock" ||
		executable != "/System/Library/CoreServices/Dock.app/Contents/MacOS/Dock" {
		return false
	}
	for _, display := range displays {
		if bounds == display && display.W > 0 && display.H > 0 {
			return true
		}
	}
	return false
}
