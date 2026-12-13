package plugin

import (
	"context"
	"errors"
	"time"
)

// Canonical storage & permission errors shared across PluginHost and store implementations.
var (
	ErrNotFound         = errors.New("plugin: not found")
	ErrConflict         = errors.New("plugin: version conflict")
	ErrPermissionDenied = errors.New("plugin: permission denied")
	ErrInvalidInput     = errors.New("plugin: invalid input")
)

// KVRecord represents one isolated key-value entry owned by a plugin.
type KVRecord struct {
	PluginID   string     `json:"plugin_id"`
	Collection string     `json:"collection"`
	Key        string     `json:"key"`
	ValueJSON  []byte     `json:"value_json"`
	Version    int64      `json:"version"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

// Store defines the persistence contract for installed plugins, rollback snapshots,
// and per-plugin isolated KV storage (implemented by WAL SQLite).
type Store interface {
	// Installed plugin registry
	UpsertPlugin(ctx context.Context, p *InstalledPlugin) error
	GetPlugin(ctx context.Context, id string) (*InstalledPlugin, error)
	ListPlugins(ctx context.Context) ([]InstalledPlugin, error)
	DeletePlugin(ctx context.Context, id string) error

	// Version snapshots for 30s upgrade auto-rollback
	SaveSnapshot(ctx context.Context, snap VersionSnapshot) error
	GetSnapshot(ctx context.Context, pluginID, version string) (*VersionSnapshot, error)
	ListSnapshots(ctx context.Context, pluginID string) ([]VersionSnapshot, error)
	DeleteSnapshotsByPlugin(ctx context.Context, pluginID string) error

	// Isolated plugin KV store with optimistic CAS and TTL
	KVGet(ctx context.Context, pluginID, collection, key string) (*KVRecord, error)
	KVPut(ctx context.Context, rec *KVRecord, expectedVersion *int64) (int64, error)
	KVDelete(ctx context.Context, pluginID, collection, key string) error
	KVDeleteByPlugin(ctx context.Context, pluginID string) error
	KVCleanupExpired(ctx context.Context, now time.Time, batchLimit int) (int64, error)
	KVStats(ctx context.Context, pluginID string) (keys int64, totalBytes int64, err error)

	Close() error
}
