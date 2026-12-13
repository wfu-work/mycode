package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
)

var bundledTerminalDLL []byte

func cacheBundledTerminal() error {
	if len(bundledTerminalDLL) == 0 || os.Getenv("MYGO_GHOSTTY_VT") != "" {
		return nil
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return err
	}
	return cacheTerminalDLL(cache, bundledTerminalDLL)
}

func cacheTerminalDLL(cache string, dll []byte) error {
	// MyGo looks here before downloading. Each library version gets its own
	// path so updates also work when a previous app still has its DLL loaded.
	dir := filepath.Join(cache, "mygo", "natives", fmt.Sprintf("%x", sha256.Sum256(dll)))
	path := filepath.Join(dir, "ghostty-vt.dll")
	if terminalDLLMatches(path, dll) {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	staged, err := os.CreateTemp(dir, "ghostty-vt-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(staged.Name())
	if _, err := staged.Write(dll); err != nil {
		_ = staged.Close()
		return err
	}
	if err := staged.Close(); err != nil {
		return err
	}
	// Another MyCode instance may have installed and loaded the same DLL.
	if err := os.Rename(staged.Name(), path); err != nil && !terminalDLLMatches(path, dll) {
		return err
	}
	return nil
}

func terminalDLLMatches(path string, dll []byte) bool {
	info, err := os.Stat(path)
	if err != nil || info.Size() != int64(len(dll)) {
		return false
	}
	cached, err := os.ReadFile(path)
	return err == nil && bytes.Equal(cached, dll)
}
