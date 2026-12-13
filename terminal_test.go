package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestCacheTerminalDLL(t *testing.T) {
	cache := t.TempDir()
	for _, dll := range []string{"synthetic old terminal library", "synthetic new terminal library"} {
		path := filepath.Join(cache, "mygo", "natives", fmt.Sprintf("%x", sha256.Sum256([]byte(dll))), "ghostty-vt.dll")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("invalid cache file"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := cacheTerminalDLL(cache, []byte(dll)); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil || string(data) != dll {
			t.Fatalf("cached DLL = %q, err = %v, want %q", data, err, dll)
		}
		if err := cacheTerminalDLL(cache, []byte(dll)); err != nil {
			t.Fatalf("reuse existing DLL: %v", err)
		}
	}
	versions, err := os.ReadDir(filepath.Join(cache, "mygo", "natives"))
	if err != nil || len(versions) != 2 {
		t.Fatalf("expected two separately cached DLL versions, got %v, err = %v", versions, err)
	}
}
