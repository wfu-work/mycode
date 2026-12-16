// Package store implements MyCode's pure-Go (CGO_ENABLED=0) WAL SQLite
// persistence layer for installed plugins, upgrade rollback snapshots, and
// namespace-isolated plugin KV storage with optimistic CAS and TTL expiry.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	sqlite3 "github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/driver"

	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
)

const schemaV1 = `
CREATE TABLE IF NOT EXISTS schema_migrations (
	version INTEGER PRIMARY KEY,
	applied_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS installed_plugins (
	id TEXT PRIMARY KEY,
	enabled INTEGER NOT NULL DEFAULT 0,
	verified INTEGER NOT NULL DEFAULT 0,
	source TEXT NOT NULL DEFAULT '',
	source_url TEXT NOT NULL DEFAULT '',
	current_version TEXT NOT NULL DEFAULT '',
	previous_version TEXT NOT NULL DEFAULT '',
	archive_digest TEXT NOT NULL DEFAULT '',
	extract_dir TEXT NOT NULL DEFAULT '',
	manifest_json TEXT NOT NULL DEFAULT '{}',
	config_plain_json TEXT NOT NULL DEFAULT '{}',
	encrypted_secrets TEXT NOT NULL DEFAULT '',
	granted_permissions_json TEXT NOT NULL DEFAULT '[]',
	disabled_patch_ids_json TEXT NOT NULL DEFAULT '[]',
	disabled_slot_ids_json TEXT NOT NULL DEFAULT '[]',
	state TEXT NOT NULL DEFAULT 'disabled',
	metrics_json TEXT NOT NULL DEFAULT '{}',
	installed_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS plugin_snapshots (
	plugin_id TEXT NOT NULL,
	version TEXT NOT NULL,
	archive_digest TEXT NOT NULL DEFAULT '',
	extract_dir TEXT NOT NULL DEFAULT '',
	manifest_json TEXT NOT NULL DEFAULT '{}',
	verified INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	PRIMARY KEY (plugin_id, version)
);

CREATE INDEX IF NOT EXISTS idx_plugin_snapshots_created
	ON plugin_snapshots(plugin_id, created_at DESC);

CREATE TABLE IF NOT EXISTS plugin_kv (
	plugin_id TEXT NOT NULL,
	collection TEXT NOT NULL,
	key TEXT NOT NULL,
	value_json BLOB NOT NULL,
	version INTEGER NOT NULL DEFAULT 1,
	expires_at TEXT,
	updated_at TEXT NOT NULL,
	PRIMARY KEY (plugin_id, collection, key)
);

CREATE INDEX IF NOT EXISTS idx_plugin_kv_expires
	ON plugin_kv(expires_at) WHERE expires_at IS NOT NULL;
`

// SQLiteStore persists plugin state in a pure-Go SQLite database configured
// for safe multi-process WAL access (Desktop + mycode serve + desktop-dir).
type SQLiteStore struct {
	db     *sql.DB
	dbPath string
}

var _ plugin.Store = (*SQLiteStore)(nil)

// Open opens or creates the SQLite plugin database at dbPath (or ":memory:").
func Open(ctx context.Context, dbPath string) (*SQLiteStore, error) {
	trimmed := strings.TrimSpace(dbPath)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: db path is required", plugin.ErrInvalidInput)
	}
	isMemory := trimmed == ":memory:" || strings.HasPrefix(trimmed, "file::memory:")
	dsn := trimmed
	if !isMemory {
		if err := os.MkdirAll(filepath.Dir(trimmed), 0o755); err != nil {
			return nil, fmt.Errorf("pluginhost/store: create db dir: %w", err)
		}
		absPath, err := filepath.Abs(trimmed)
		if err != nil {
			return nil, fmt.Errorf("pluginhost/store: resolve db path: %w", err)
		}
		// Preserve the native drive prefix when the WASM VFS decodes the URI.
		dsn = "file:" + url.PathEscape(absPath) + "?_txlock=immediate&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(ON)"
	}

	db, err := driver.Open(dsn, func(conn *sqlite3.Conn) error {
		if isMemory {
			return conn.Exec("PRAGMA foreign_keys=ON; PRAGMA busy_timeout=5000;")
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("pluginhost/store: open sqlite %q: %w", trimmed, err)
	}
	if isMemory {
		db.SetMaxOpenConns(1)
		db.SetMaxIdleConns(1)
	} else {
		db.SetMaxOpenConns(4)
		db.SetMaxIdleConns(2)
	}

	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("pluginhost/store: ping sqlite: %w", err)
	}

	s := &SQLiteStore{db: db, dbPath: trimmed}
	if err := s.migrate(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *SQLiteStore) migrate(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("pluginhost/store: begin migration tx: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, schemaV1); err != nil {
		return fmt.Errorf("pluginhost/store: apply schema v1: %w", err)
	}
	now := formatTime(time.Now().UTC())
	if _, err := tx.ExecContext(ctx,
		`INSERT OR IGNORE INTO schema_migrations (version, applied_at) VALUES (1, ?)`,
		now,
	); err != nil {
		return fmt.Errorf("pluginhost/store: record schema version: %w", err)
	}
	hasSourceURL, err := tableHasColumn(ctx, tx, "installed_plugins", "source_url")
	if err != nil {
		return fmt.Errorf("pluginhost/store: inspect installed_plugins columns: %w", err)
	}
	if !hasSourceURL {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE installed_plugins ADD COLUMN source_url TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("pluginhost/store: add source_url column: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT OR IGNORE INTO schema_migrations (version, applied_at) VALUES (2, ?)`,
		now,
	); err != nil {
		return fmt.Errorf("pluginhost/store: record schema version 2: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("pluginhost/store: commit migration: %w", err)
	}
	return nil
}

// Close closes the underlying SQLite connection pool.
func (s *SQLiteStore) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// UpsertPlugin inserts or updates an InstalledPlugin record atomically.
func (s *SQLiteStore) UpsertPlugin(ctx context.Context, p *plugin.InstalledPlugin) error {
	if p == nil || strings.TrimSpace(p.ID) == "" {
		return fmt.Errorf("%w: plugin id is required", plugin.ErrInvalidInput)
	}
	manifestJSON, err := json.Marshal(p.Manifest)
	if err != nil {
		return fmt.Errorf("pluginhost/store: marshal manifest: %w", err)
	}
	cfgPlain := p.ConfigPlain
	if cfgPlain == nil {
		cfgPlain = map[string]any{}
	}
	cfgJSON, err := json.Marshal(cfgPlain)
	if err != nil {
		return fmt.Errorf("pluginhost/store: marshal config_plain: %w", err)
	}
	perms := p.GrantedPermissions
	if perms == nil {
		perms = []plugin.Permission{}
	}
	permsJSON, err := json.Marshal(perms)
	if err != nil {
		return fmt.Errorf("pluginhost/store: marshal granted_permissions: %w", err)
	}
	disabledPatches := p.DisabledPatchIDs
	if disabledPatches == nil {
		disabledPatches = []string{}
	}
	patchesJSON, err := json.Marshal(disabledPatches)
	if err != nil {
		return fmt.Errorf("pluginhost/store: marshal disabled_patch_ids: %w", err)
	}
	disabledSlots := p.DisabledSlotIDs
	if disabledSlots == nil {
		disabledSlots = []sdui.SlotID{}
	}
	slotsJSON, err := json.Marshal(disabledSlots)
	if err != nil {
		return fmt.Errorf("pluginhost/store: marshal disabled_slot_ids: %w", err)
	}
	metricsJSON, err := json.Marshal(p.Metrics)
	if err != nil {
		return fmt.Errorf("pluginhost/store: marshal metrics: %w", err)
	}

	now := time.Now().UTC()
	installedAt := p.InstalledAt
	if installedAt.IsZero() {
		installedAt = now
	}
	updatedAt := p.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = now
	}
	state := p.State
	if state == "" {
		state = plugin.StateDisabled
	}

	_, err = s.db.ExecContext(ctx, `
		INSERT INTO installed_plugins (
			id, enabled, verified, source, source_url, current_version, previous_version,
			archive_digest, extract_dir, manifest_json, config_plain_json,
			encrypted_secrets, granted_permissions_json, disabled_patch_ids_json,
			disabled_slot_ids_json, state, metrics_json, installed_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			enabled = excluded.enabled,
			verified = excluded.verified,
			source = excluded.source,
			source_url = excluded.source_url,
			current_version = excluded.current_version,
			previous_version = excluded.previous_version,
			archive_digest = excluded.archive_digest,
			extract_dir = excluded.extract_dir,
			manifest_json = excluded.manifest_json,
			config_plain_json = excluded.config_plain_json,
			encrypted_secrets = excluded.encrypted_secrets,
			granted_permissions_json = excluded.granted_permissions_json,
			disabled_patch_ids_json = excluded.disabled_patch_ids_json,
			disabled_slot_ids_json = excluded.disabled_slot_ids_json,
			state = excluded.state,
			metrics_json = excluded.metrics_json,
			installed_at = excluded.installed_at,
			updated_at = excluded.updated_at
	`,
		p.ID,
		boolToInt(p.Enabled),
		boolToInt(p.Verified),
		p.Source,
		p.SourceURL,
		p.CurrentVersion,
		p.PreviousVersion,
		p.ArchiveDigest,
		p.ExtractDir,
		string(manifestJSON),
		string(cfgJSON),
		p.EncryptedSecrets,
		string(permsJSON),
		string(patchesJSON),
		string(slotsJSON),
		string(state),
		string(metricsJSON),
		formatTime(installedAt),
		formatTime(updatedAt),
	)
	if err != nil {
		return fmt.Errorf("pluginhost/store: upsert plugin %q: %w", p.ID, err)
	}
	return nil
}

// GetPlugin loads a single InstalledPlugin by ID.
func (s *SQLiteStore) GetPlugin(ctx context.Context, id string) (*plugin.InstalledPlugin, error) {
	if strings.TrimSpace(id) == "" {
		return nil, fmt.Errorf("%w: plugin id is required", plugin.ErrInvalidInput)
	}
	row := s.db.QueryRowContext(ctx, `
		SELECT
			id, enabled, verified, source, source_url, current_version, previous_version,
			archive_digest, extract_dir, manifest_json, config_plain_json,
			encrypted_secrets, granted_permissions_json, disabled_patch_ids_json,
			disabled_slot_ids_json, state, metrics_json, installed_at, updated_at
		FROM installed_plugins WHERE id = ?
	`, id)
	pl, err := scanInstalledPlugin(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, plugin.ErrNotFound
		}
		return nil, fmt.Errorf("pluginhost/store: get plugin %q: %w", id, err)
	}
	return pl, nil
}

// ListPlugins returns all installed plugins ordered deterministically by ID.
func (s *SQLiteStore) ListPlugins(ctx context.Context) ([]plugin.InstalledPlugin, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT
			id, enabled, verified, source, source_url, current_version, previous_version,
			archive_digest, extract_dir, manifest_json, config_plain_json,
			encrypted_secrets, granted_permissions_json, disabled_patch_ids_json,
			disabled_slot_ids_json, state, metrics_json, installed_at, updated_at
		FROM installed_plugins ORDER BY id ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("pluginhost/store: list plugins: %w", err)
	}
	defer rows.Close()

	out := make([]plugin.InstalledPlugin, 0)
	for rows.Next() {
		pl, err := scanInstalledPlugin(rows)
		if err != nil {
			return nil, fmt.Errorf("pluginhost/store: scan plugin: %w", err)
		}
		out = append(out, *pl)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("pluginhost/store: iterate plugins: %w", err)
	}
	return out, nil
}

// DeletePlugin removes an installed plugin metadata row by ID.
func (s *SQLiteStore) DeletePlugin(ctx context.Context, id string) error {
	if strings.TrimSpace(id) == "" {
		return fmt.Errorf("%w: plugin id is required", plugin.ErrInvalidInput)
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM installed_plugins WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("pluginhost/store: delete plugin %q: %w", id, err)
	}
	return nil
}

// SaveSnapshot records or updates a version snapshot for 30s auto-rollback.
func (s *SQLiteStore) SaveSnapshot(ctx context.Context, snap plugin.VersionSnapshot) error {
	if strings.TrimSpace(snap.PluginID) == "" || strings.TrimSpace(snap.Version) == "" {
		return fmt.Errorf("%w: plugin_id and version are required", plugin.ErrInvalidInput)
	}
	manifestJSON, err := json.Marshal(snap.Manifest)
	if err != nil {
		return fmt.Errorf("pluginhost/store: marshal snapshot manifest: %w", err)
	}
	createdAt := snap.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO plugin_snapshots (
			plugin_id, version, archive_digest, extract_dir, manifest_json, verified, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(plugin_id, version) DO UPDATE SET
			archive_digest = excluded.archive_digest,
			extract_dir = excluded.extract_dir,
			manifest_json = excluded.manifest_json,
			verified = excluded.verified,
			created_at = excluded.created_at
	`,
		snap.PluginID,
		snap.Version,
		snap.ArchiveDigest,
		snap.ExtractDir,
		string(manifestJSON),
		boolToInt(snap.Verified),
		formatTime(createdAt),
	)
	if err != nil {
		return fmt.Errorf("pluginhost/store: save snapshot %s@%s: %w", snap.PluginID, snap.Version, err)
	}
	return nil
}

// GetSnapshot loads a specific version snapshot for pluginID.
func (s *SQLiteStore) GetSnapshot(ctx context.Context, pluginID, version string) (*plugin.VersionSnapshot, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT plugin_id, version, archive_digest, extract_dir, manifest_json, verified, created_at
		FROM plugin_snapshots WHERE plugin_id = ? AND version = ?
	`, pluginID, version)
	snap, err := scanSnapshot(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, plugin.ErrNotFound
		}
		return nil, fmt.Errorf("pluginhost/store: get snapshot %s@%s: %w", pluginID, version, err)
	}
	return snap, nil
}

// ListSnapshots returns all stored snapshots for pluginID ordered newest first.
func (s *SQLiteStore) ListSnapshots(ctx context.Context, pluginID string) ([]plugin.VersionSnapshot, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT plugin_id, version, archive_digest, extract_dir, manifest_json, verified, created_at
		FROM plugin_snapshots WHERE plugin_id = ? ORDER BY created_at DESC, version DESC
	`, pluginID)
	if err != nil {
		return nil, fmt.Errorf("pluginhost/store: list snapshots %q: %w", pluginID, err)
	}
	defer rows.Close()

	out := make([]plugin.VersionSnapshot, 0)
	for rows.Next() {
		snap, err := scanSnapshot(rows)
		if err != nil {
			return nil, fmt.Errorf("pluginhost/store: scan snapshot: %w", err)
		}
		out = append(out, *snap)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("pluginhost/store: iterate snapshots: %w", err)
	}
	return out, nil
}

// DeleteSnapshotsByPlugin removes all snapshots for pluginID.
func (s *SQLiteStore) DeleteSnapshotsByPlugin(ctx context.Context, pluginID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM plugin_snapshots WHERE plugin_id = ?`, pluginID)
	if err != nil {
		return fmt.Errorf("pluginhost/store: delete snapshots %q: %w", pluginID, err)
	}
	return nil
}

// KVGet fetches an isolated KV record, returning plugin.ErrNotFound if missing or expired.
func (s *SQLiteStore) KVGet(ctx context.Context, pluginID, collection, key string) (*plugin.KVRecord, error) {
	if strings.TrimSpace(pluginID) == "" || strings.TrimSpace(collection) == "" || strings.TrimSpace(key) == "" {
		return nil, fmt.Errorf("%w: plugin_id, collection, and key are required", plugin.ErrInvalidInput)
	}
	var (
		rec        plugin.KVRecord
		expiresStr sql.NullString
		updatedStr string
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT plugin_id, collection, key, value_json, version, expires_at, updated_at
		FROM plugin_kv WHERE plugin_id = ? AND collection = ? AND key = ?
	`, pluginID, collection, key).Scan(
		&rec.PluginID, &rec.Collection, &rec.Key, &rec.ValueJSON, &rec.Version, &expiresStr, &updatedStr,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, plugin.ErrNotFound
		}
		return nil, fmt.Errorf("pluginhost/store: kv get: %w", err)
	}
	now := time.Now().UTC()
	if expiresStr.Valid && expiresStr.String != "" {
		exp, perr := parseTime(expiresStr.String)
		if perr == nil {
			if !exp.After(now) {
				return nil, plugin.ErrNotFound
			}
			rec.ExpiresAt = &exp
		}
	}
	if ts, perr := parseTime(updatedStr); perr == nil {
		rec.UpdatedAt = ts
	}
	return &rec, nil
}

// KVPut writes a KV record atomically with optional optimistic CAS expectedVersion.
// When expectedVersion != nil:
//   - *expectedVersion == 0 requires the key to be absent or expired (sets version = 1).
//   - *expectedVersion > 0 requires an active live record with matching version (increments version).
func (s *SQLiteStore) KVPut(ctx context.Context, rec *plugin.KVRecord, expectedVersion *int64) (int64, error) {
	if rec == nil || strings.TrimSpace(rec.PluginID) == "" || strings.TrimSpace(rec.Collection) == "" || strings.TrimSpace(rec.Key) == "" {
		return 0, fmt.Errorf("%w: plugin_id, collection, and key are required", plugin.ErrInvalidInput)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("pluginhost/store: begin kv put tx: %w", err)
	}
	defer tx.Rollback()

	now := time.Now().UTC()
	var (
		curVer     int64
		expiresStr sql.NullString
		exists     bool
	)
	err = tx.QueryRowContext(ctx, `
		SELECT version, expires_at FROM plugin_kv
		WHERE plugin_id = ? AND collection = ? AND key = ?
	`, rec.PluginID, rec.Collection, rec.Key).Scan(&curVer, &expiresStr)
	switch {
	case err == nil:
		exists = true
		if expiresStr.Valid && expiresStr.String != "" {
			if exp, perr := parseTime(expiresStr.String); perr == nil && !exp.After(now) {
				exists = false
				curVer = 0
			}
		}
	case errors.Is(err, sql.ErrNoRows):
		exists = false
	default:
		return 0, fmt.Errorf("pluginhost/store: kv put probe: %w", err)
	}

	var nextVer int64
	if expectedVersion != nil {
		want := *expectedVersion
		if want == 0 {
			if exists {
				return 0, plugin.ErrConflict
			}
			nextVer = 1
		} else {
			if !exists || curVer != want {
				return 0, plugin.ErrConflict
			}
			nextVer = curVer + 1
		}
	} else {
		if exists {
			nextVer = curVer + 1
		} else {
			nextVer = 1
		}
	}

	var nextExpires any
	if rec.ExpiresAt != nil {
		nextExpires = formatTime(rec.ExpiresAt.UTC())
	}
	valBytes := rec.ValueJSON
	if valBytes == nil {
		valBytes = []byte{}
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO plugin_kv (plugin_id, collection, key, value_json, version, expires_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(plugin_id, collection, key) DO UPDATE SET
			value_json = excluded.value_json,
			version = excluded.version,
			expires_at = excluded.expires_at,
			updated_at = excluded.updated_at
	`, rec.PluginID, rec.Collection, rec.Key, valBytes, nextVer, nextExpires, formatTime(now)); err != nil {
		return 0, fmt.Errorf("pluginhost/store: kv put write: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("pluginhost/store: kv put commit: %w", err)
	}
	return nextVer, nil
}

// KVDelete deletes a single KV entry.
func (s *SQLiteStore) KVDelete(ctx context.Context, pluginID, collection, key string) error {
	_, err := s.db.ExecContext(ctx, `
		DELETE FROM plugin_kv WHERE plugin_id = ? AND collection = ? AND key = ?
	`, pluginID, collection, key)
	if err != nil {
		return fmt.Errorf("pluginhost/store: kv delete: %w", err)
	}
	return nil
}

// KVDeleteByPlugin deletes all KV entries belonging to pluginID.
func (s *SQLiteStore) KVDeleteByPlugin(ctx context.Context, pluginID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM plugin_kv WHERE plugin_id = ?`, pluginID)
	if err != nil {
		return fmt.Errorf("pluginhost/store: kv delete by plugin %q: %w", pluginID, err)
	}
	return nil
}

// KVCleanupExpired deletes expired KV entries up to batchLimit (<= 0 deletes all expired rows).
func (s *SQLiteStore) KVCleanupExpired(ctx context.Context, now time.Time, batchLimit int) (int64, error) {
	nowStr := formatTime(now.UTC())
	var (
		res sql.Result
		err error
	)
	if batchLimit <= 0 {
		res, err = s.db.ExecContext(ctx, `
			DELETE FROM plugin_kv WHERE expires_at IS NOT NULL AND expires_at <= ?
		`, nowStr)
	} else {
		res, err = s.db.ExecContext(ctx, `
			DELETE FROM plugin_kv WHERE rowid IN (
				SELECT rowid FROM plugin_kv
				WHERE expires_at IS NOT NULL AND expires_at <= ?
				LIMIT ?
			)
		`, nowStr, batchLimit)
	}
	if err != nil {
		return 0, fmt.Errorf("pluginhost/store: kv cleanup expired: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// KVStats returns the active (non-expired) key count and total payload bytes for pluginID.
func (s *SQLiteStore) KVStats(ctx context.Context, pluginID string) (int64, int64, error) {
	nowStr := formatTime(time.Now().UTC())
	var keys, totalBytes int64
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*), COALESCE(SUM(LENGTH(value_json)), 0)
		FROM plugin_kv
		WHERE plugin_id = ? AND (expires_at IS NULL OR expires_at > ?)
	`, pluginID, nowStr).Scan(&keys, &totalBytes)
	if err != nil {
		return 0, 0, fmt.Errorf("pluginhost/store: kv stats %q: %w", pluginID, err)
	}
	return keys, totalBytes, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func tableHasColumn(ctx context.Context, tx *sql.Tx, table, column string) (bool, error) {
	rows, err := tx.QueryContext(ctx, "PRAGMA table_info("+table+")")
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			cid       int
			name      string
			colType   string
			notNull   int
			dfltValue sql.NullString
			pk        int
		)
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dfltValue, &pk); err != nil {
			return false, err
		}
		if strings.EqualFold(name, column) {
			return true, nil
		}
	}
	return false, rows.Err()
}

func scanInstalledPlugin(sc rowScanner) (*plugin.InstalledPlugin, error) {
	var (
		pl                                     plugin.InstalledPlugin
		enabledInt, verifiedInt                int
		manifestJSON, cfgJSON, permsJSON       string
		patchesJSON, slotsJSON, metricsJSON    string
		stateStr, installedAtStr, updatedAtStr string
	)
	if err := sc.Scan(
		&pl.ID,
		&enabledInt,
		&verifiedInt,
		&pl.Source,
		&pl.SourceURL,
		&pl.CurrentVersion,
		&pl.PreviousVersion,
		&pl.ArchiveDigest,
		&pl.ExtractDir,
		&manifestJSON,
		&cfgJSON,
		&pl.EncryptedSecrets,
		&permsJSON,
		&patchesJSON,
		&slotsJSON,
		&stateStr,
		&metricsJSON,
		&installedAtStr,
		&updatedAtStr,
	); err != nil {
		return nil, err
	}
	pl.Enabled = enabledInt != 0
	pl.Verified = verifiedInt != 0
	pl.State = plugin.PluginState(stateStr)
	if manifestJSON != "" {
		if err := json.Unmarshal([]byte(manifestJSON), &pl.Manifest); err != nil {
			return nil, fmt.Errorf("decode manifest_json: %w", err)
		}
	}
	if cfgJSON != "" {
		if err := json.Unmarshal([]byte(cfgJSON), &pl.ConfigPlain); err != nil {
			return nil, fmt.Errorf("decode config_plain_json: %w", err)
		}
	}
	if permsJSON != "" {
		if err := json.Unmarshal([]byte(permsJSON), &pl.GrantedPermissions); err != nil {
			return nil, fmt.Errorf("decode granted_permissions_json: %w", err)
		}
	}
	if patchesJSON != "" {
		if err := json.Unmarshal([]byte(patchesJSON), &pl.DisabledPatchIDs); err != nil {
			return nil, fmt.Errorf("decode disabled_patch_ids_json: %w", err)
		}
	}
	if slotsJSON != "" {
		if err := json.Unmarshal([]byte(slotsJSON), &pl.DisabledSlotIDs); err != nil {
			return nil, fmt.Errorf("decode disabled_slot_ids_json: %w", err)
		}
	}
	if metricsJSON != "" {
		if err := json.Unmarshal([]byte(metricsJSON), &pl.Metrics); err != nil {
			return nil, fmt.Errorf("decode metrics_json: %w", err)
		}
	}
	if ts, err := parseTime(installedAtStr); err == nil {
		pl.InstalledAt = ts
	}
	if ts, err := parseTime(updatedAtStr); err == nil {
		pl.UpdatedAt = ts
	}
	return &pl, nil
}

func scanSnapshot(sc rowScanner) (*plugin.VersionSnapshot, error) {
	var (
		snap         plugin.VersionSnapshot
		manifestJSON string
		verifiedInt  int
		createdStr   string
	)
	if err := sc.Scan(
		&snap.PluginID,
		&snap.Version,
		&snap.ArchiveDigest,
		&snap.ExtractDir,
		&manifestJSON,
		&verifiedInt,
		&createdStr,
	); err != nil {
		return nil, err
	}
	snap.Verified = verifiedInt != 0
	if manifestJSON != "" {
		if err := json.Unmarshal([]byte(manifestJSON), &snap.Manifest); err != nil {
			return nil, fmt.Errorf("decode snapshot manifest_json: %w", err)
		}
	}
	if ts, err := parseTime(createdStr); err == nil {
		snap.CreatedAt = ts
	}
	return &snap, nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Fixed-width UTC RFC3339Nano format guarantees lexicographical SQLite time comparisons match chronological order.
const timeLayout = "2006-01-02T15:04:05.000000000Z"

func formatTime(t time.Time) string {
	return t.UTC().Format(timeLayout)
}

func parseTime(s string) (time.Time, error) {
	if t, err := time.Parse(timeLayout, s); err == nil {
		return t.UTC(), nil
	}
	return time.Parse(time.RFC3339Nano, s)
}
