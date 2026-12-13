package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
)

func TestSQLiteStorePluginAndSnapshotLifecycle(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("open memory store: %v", err)
	}
	defer st.Close()

	now := time.Now().UTC().Truncate(time.Millisecond)
	pl := &plugin.InstalledPlugin{
		ID:              "mycode-agent-cline",
		Enabled:         true,
		Verified:        true,
		Source:          "official",
		CurrentVersion:  "1.0.0",
		PreviousVersion: "0.9.0",
		ArchiveDigest:   "sha256-abc",
		ExtractDir:      "/tmp/plugins/cline/1.0.0",
		Manifest: plugin.Manifest{
			ID:          "mycode-agent-cline",
			Name:        sdui.LocalizedText{"en": "Cline", "zh-Hans": "Cline"},
			Version:     "1.0.0",
			Runtime:     plugin.RuntimeACPSpec,
			Permissions: []plugin.Permission{plugin.PermAgentProvider},
			Agent: &plugin.AgentManifestSpec{
				ProviderID:  "cline",
				DisplayName: "Cline",
				Binary:      "cline",
				ACP:         &plugin.ACPSpec{Args: []string{"--acp"}},
			},
		},
		ConfigPlain:        map[string]any{"timeout_sec": float64(60)},
		EncryptedSecrets:   "enc:v1:deadbeef",
		GrantedPermissions: []plugin.Permission{plugin.PermAgentProvider},
		DisabledSlotIDs:    []sdui.SlotID{sdui.SlotSidebarTopWidget},
		State:              plugin.StateRunning,
		Metrics:            plugin.PluginMetrics{PID: 4321, Restarts: 1, SampledAt: now},
		InstalledAt:        now,
		UpdatedAt:          now,
	}

	if err := st.UpsertPlugin(ctx, pl); err != nil {
		t.Fatalf("upsert plugin: %v", err)
	}

	got, err := st.GetPlugin(ctx, pl.ID)
	if err != nil {
		t.Fatalf("get plugin: %v", err)
	}
	if !got.Enabled || !got.Verified || got.CurrentVersion != "1.0.0" || got.PreviousVersion != "0.9.0" {
		t.Fatalf("unexpected plugin fields: %+v", got)
	}
	if got.Manifest.Agent == nil || got.Manifest.Agent.ProviderID != "cline" {
		t.Fatalf("expected agent manifest round-trip, got: %+v", got.Manifest.Agent)
	}
	if got.EncryptedSecrets != "enc:v1:deadbeef" {
		t.Fatalf("encrypted secrets lost: %q", got.EncryptedSecrets)
	}
	if len(got.DisabledSlotIDs) != 1 || got.DisabledSlotIDs[0] != sdui.SlotSidebarTopWidget {
		t.Fatalf("disabled slots mismatch: %+v", got.DisabledSlotIDs)
	}

	list, err := st.ListPlugins(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("list plugins = (%d, %v), want 1", len(list), err)
	}

	// Version snapshots
	if err := st.SaveSnapshot(ctx, plugin.VersionSnapshot{
		PluginID:      pl.ID,
		Version:       "0.9.0",
		ArchiveDigest: "sha256-old",
		ExtractDir:    "/tmp/plugins/cline/0.9.0",
		Manifest:      pl.Manifest,
		Verified:      true,
		CreatedAt:     now.Add(-time.Hour),
	}); err != nil {
		t.Fatalf("save old snapshot: %v", err)
	}
	if err := st.SaveSnapshot(ctx, plugin.VersionSnapshot{
		PluginID:      pl.ID,
		Version:       "1.0.0",
		ArchiveDigest: "sha256-new",
		ExtractDir:    "/tmp/plugins/cline/1.0.0",
		Manifest:      pl.Manifest,
		Verified:      true,
		CreatedAt:     now,
	}); err != nil {
		t.Fatalf("save new snapshot: %v", err)
	}

	snaps, err := st.ListSnapshots(ctx, pl.ID)
	if err != nil || len(snaps) != 2 || snaps[0].Version != "1.0.0" {
		t.Fatalf("list snapshots = (%+v, %v), want newest first", snaps, err)
	}
	oldSnap, err := st.GetSnapshot(ctx, pl.ID, "0.9.0")
	if err != nil || oldSnap.ArchiveDigest != "sha256-old" {
		t.Fatalf("get old snapshot = (%+v, %v)", oldSnap, err)
	}

	if err := st.DeleteSnapshotsByPlugin(ctx, pl.ID); err != nil {
		t.Fatalf("delete snapshots: %v", err)
	}
	if err := st.DeletePlugin(ctx, pl.ID); err != nil {
		t.Fatalf("delete plugin: %v", err)
	}
	if _, err := st.GetPlugin(ctx, pl.ID); !errors.Is(err, plugin.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}

func TestSQLiteStoreKVOptimisticCASAndTTL(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("open memory store: %v", err)
	}
	defer st.Close()

	zero := int64(0)
	v1, err := st.KVPut(ctx, &plugin.KVRecord{
		PluginID:   "p1",
		Collection: "cache",
		Key:        "k1",
		ValueJSON:  []byte(`{"a":1}`),
	}, &zero)
	if err != nil || v1 != 1 {
		t.Fatalf("insert CAS=0 -> (%d, %v), want (1, nil)", v1, err)
	}

	// Duplicate insert with CAS=0 must conflict.
	if _, err := st.KVPut(ctx, &plugin.KVRecord{
		PluginID:   "p1",
		Collection: "cache",
		Key:        "k1",
		ValueJSON:  []byte(`{"a":2}`),
	}, &zero); !errors.Is(err, plugin.ErrConflict) {
		t.Fatalf("expected ErrConflict on duplicate CAS=0, got %v", err)
	}

	// Update with matching CAS=1 succeeds -> version 2.
	v2, err := st.KVPut(ctx, &plugin.KVRecord{
		PluginID:   "p1",
		Collection: "cache",
		Key:        "k1",
		ValueJSON:  []byte(`{"a":2}`),
	}, &v1)
	if err != nil || v2 != 2 {
		t.Fatalf("update CAS=1 -> (%d, %v), want (2, nil)", v2, err)
	}

	// Stale CAS=1 must conflict.
	if _, err := st.KVPut(ctx, &plugin.KVRecord{
		PluginID:   "p1",
		Collection: "cache",
		Key:        "k1",
		ValueJSON:  []byte(`{"a":3}`),
	}, &v1); !errors.Is(err, plugin.ErrConflict) {
		t.Fatalf("expected ErrConflict on stale CAS=1, got %v", err)
	}

	// Expired key reads as ErrNotFound and can be re-created with CAS=0.
	past := time.Now().UTC().Add(-time.Second)
	if _, err := st.KVPut(ctx, &plugin.KVRecord{
		PluginID:   "p1",
		Collection: "cache",
		Key:        "exp",
		ValueJSON:  []byte(`"stale"`),
		ExpiresAt:  &past,
	}, nil); err != nil {
		t.Fatalf("put expired: %v", err)
	}
	if _, err := st.KVGet(ctx, "p1", "cache", "exp"); !errors.Is(err, plugin.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for expired key, got %v", err)
	}

	// Stats should only count active non-expired keys.
	keys, bytes, err := st.KVStats(ctx, "p1")
	if err != nil || keys != 1 || bytes != int64(len(`{"a":2}`)) {
		t.Fatalf("KVStats = (%d, %d, %v), want (1, 7, nil)", keys, bytes, err)
	}

	// Cleanup expired removes the stale row.
	removed, err := st.KVCleanupExpired(ctx, time.Now().UTC(), 10)
	if err != nil || removed != 1 {
		t.Fatalf("KVCleanupExpired = (%d, %v), want (1, nil)", removed, err)
	}

	// Re-creating expired key with CAS=0 succeeds cleanly.
	if v, err := st.KVPut(ctx, &plugin.KVRecord{
		PluginID:   "p1",
		Collection: "cache",
		Key:        "exp",
		ValueJSON:  []byte(`"fresh"`),
	}, &zero); err != nil || v != 1 {
		t.Fatalf("recreate expired with CAS=0 -> (%d, %v), want (1, nil)", v, err)
	}

	if err := st.KVDeleteByPlugin(ctx, "p1"); err != nil {
		t.Fatalf("KVDeleteByPlugin: %v", err)
	}
	keys, _, err = st.KVStats(ctx, "p1")
	if err != nil || keys != 0 {
		t.Fatalf("expected 0 keys after KVDeleteByPlugin, got (%d, %v)", keys, err)
	}
}

func TestSQLiteStoreMultiConnectionWALConcurrency(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "plugins.db")

	// Simulate Desktop + mycode serve --desktop-dir opening the same WAL file concurrently.
	s1, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open s1: %v", err)
	}
	defer s1.Close()

	s2, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open s2: %v", err)
	}
	defer s2.Close()

	var wg sync.WaitGroup
	errCh := make(chan error, 40)
	for worker := range 2 {
		st := s1
		if worker == 1 {
			st = s2
		}
		wg.Add(1)
		go func(id int, store *SQLiteStore) {
			defer wg.Done()
			for i := range 20 {
				if _, err := store.KVPut(ctx, &plugin.KVRecord{
					PluginID:   fmt.Sprintf("worker-%d", id),
					Collection: "sync",
					Key:        fmt.Sprintf("k-%d", i),
					ValueJSON:  []byte(`true`),
				}, nil); err != nil {
					errCh <- err
					return
				}
			}
		}(worker, st)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent WAL write failed: %v", err)
	}

	k0, _, err := s1.KVStats(ctx, "worker-0")
	if err != nil || k0 != 20 {
		t.Fatalf("worker-0 stats = (%d, %v), want 20", k0, err)
	}
	k1, _, err := s2.KVStats(ctx, "worker-1")
	if err != nil || k1 != 20 {
		t.Fatalf("worker-1 stats = (%d, %v), want 20", k1, err)
	}
}
