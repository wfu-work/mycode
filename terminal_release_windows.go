//go:build mycode_release

package main

import _ "embed"

// The Windows packager overlays the verified DLL for the selected architecture.
// Keep it with the EXE so an in-app update also replaces its matching library.
//
//go:embed assets/ghostty-vt.dll
var releaseTerminalDLL []byte

func init() {
	bundledTerminalDLL = releaseTerminalDLL
}
