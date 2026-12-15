package storage

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"mycode/internal/config"
)

// Export writes a consistent profile snapshot for older hosts. Never write
// into an existing directory: an export must not prune another profile.
func Export(path, dir string) error {
	if path == "" || dir == "" {
		return errors.New("workspace path and a new export directory are required")
	}
	p, err := Load(path)
	if err != nil {
		return err
	}
	for _, th := range p.Threads {
		if !validID(path, th.ID) {
			return fmt.Errorf("cannot export invalid session ID %q", th.ID)
		}
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	p.WorkspaceRevision = 0
	return config.Save(filepath.Join(dir, "preferences.json"), p)
}
