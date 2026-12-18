package storage

import (
	"errors"
	"os"
	"path/filepath"
)

// Export creates a standalone SQLite workspace containing the settings and
// sessions from one read transaction, without the source's receipt history.
func Export(path, dir string) error {
	if path == "" || dir == "" {
		return errors.New("workspace path and a new export directory are required")
	}
	if _, err := os.Stat(databasePath(path)); err != nil {
		return err
	}
	p, err := Load(path)
	if err != nil {
		return err
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	p.WorkspaceRevision = 0
	if err := SaveSettings(filepath.Join(dir, profileName), p); err != nil {
		return errors.Join(err, os.RemoveAll(dir))
	}
	return nil
}
