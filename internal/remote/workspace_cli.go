package remote

import (
	"errors"
	"fmt"

	"mycode/internal/config"
	"mycode/internal/storage"
)

// RunWorkspaceCLI exposes the same migration and downgrade path in both hosts.
func RunWorkspaceCLI(args []string) error {
	const usage = "usage: workspace migrate | workspace export --out NEW_DIRECTORY"
	if len(args) == 0 {
		return errors.New(usage)
	}
	path, err := config.DefaultPath()
	if err != nil {
		return err
	}
	switch {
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
		if err := storage.SaveSettings(path, p); err != nil {
			return err
		}
		fmt.Printf("Workspace saved (%d sessions)\n", len(p.Threads))
		return nil
	default:
		return errors.New(usage)
	}
}
