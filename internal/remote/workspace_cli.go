package remote

import (
	"errors"
	"fmt"

	"mycode/internal/config"
	"mycode/internal/storage"
)

// RunWorkspaceCLI exposes SQLite migration, export and backup in both hosts.
func RunWorkspaceCLI(args []string) error {
	const usage = "usage: workspace migrate | workspace export --out NEW_DIRECTORY | workspace backup --out NEW_DIRECTORY | workspace restore --from DIRECTORY --out NEW_DIRECTORY"
	if len(args) == 0 {
		return errors.New(usage)
	}
	if len(args) == 5 && args[0] == "restore" && args[1] == "--from" && args[3] == "--out" {
		return storage.Restore(args[2], args[4])
	}
	path, err := config.DefaultPath()
	if err != nil {
		return err
	}
	switch {
	case len(args) == 3 && args[0] == "backup" && args[1] == "--out":
		return storage.Backup(path, args[2])
	case len(args) == 3 && args[0] == "export" && args[1] == "--out":
		return storage.Export(path, args[2])
	case len(args) == 1 && args[0] == "migrate":
		owner, err := storage.Claim(path)
		if err != nil {
			return err
		}
		defer owner.Close()
		p, err := storage.Load(path)
		if err != nil {
			return err
		}
		if p.WorkspaceRevision == 0 {
			return errors.New("no stored SQLite workspace to migrate")
		}
		fmt.Printf("Workspace checked (%d sessions)\n", len(p.Threads))
		return nil
	default:
		return errors.New(usage)
	}
}
