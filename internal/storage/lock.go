package storage

import (
	"fmt"
	"os"
	"path/filepath"
)

// Claim reserves the profile for a desktop or standalone host. The desktop
// worker does not own workspace state and never claims a profile. Keep the
// lock inode stable across restarts. The OS releases it on close or crash.
func Claim(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path+".lock", os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return nil, err
	}
	if err = lock(f); err != nil {
		f.Close()
		return nil, fmt.Errorf("cannot lock workspace %q (use a different MYCODE_HOME for a second host): %w", filepath.Dir(path), err)
	}
	return f, nil
}
