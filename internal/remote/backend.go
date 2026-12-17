package remote

import (
	"path/filepath"

	"mycode/internal/config"
	"mycode/internal/core"
)

// WorkspaceBackend remains available to existing adapters and partial v1 clients.
type WorkspaceBackend = core.WorkspaceBackend
type queueBackend = core.QueueBackend
type pagedDiffBackend = core.PagedDiffBackend
type listEntriesBackend = core.ListEntriesBackend
type quotaBackend = core.QuotaBackend
type handoffBackend = core.HandoffBackend

// DefaultAuthPath returns the shared paired-devices store path used by both
// desktop MyCode and headless `mycode serve` so paired phones stay authenticated.
func DefaultAuthPath() (string, error) {
	prefsPath, err := config.DefaultPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(prefsPath), "remote-devices.json"), nil
}
