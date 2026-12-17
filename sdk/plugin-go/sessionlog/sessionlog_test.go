package sessionlog

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestFindClaudeAndCodexSessionsWithCache(t *testing.T) {
	home := t.TempDir()
	claudeDir := filepath.Join(home, ".claude", "projects", "demo")
	codexDir := filepath.Join(home, ".codex", "sessions", "2026", "12")
	if err := os.MkdirAll(claudeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(codexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	clPath := filepath.Join(claudeDir, "cl-123.jsonl")
	cxPath := filepath.Join(codexDir, "rollout-cx-999.jsonl")
	if err := os.WriteFile(clPath, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cxPath, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cache := NewPathCache()
	if got := FindClaudeSession(context.Background(), home, "cl-123", 100, cache); got != clPath {
		t.Fatalf("FindClaudeSession = %q, want %q", got, clPath)
	}
	// Cache hit should return same path.
	if got := FindClaudeSession(context.Background(), home, "cl-123", 100, cache); got != clPath {
		t.Fatalf("cached FindClaudeSession = %q, want %q", got, clPath)
	}
	if got := FindCodexSession(context.Background(), home, "cx-999", 100, cache); got != cxPath {
		t.Fatalf("FindCodexSession = %q, want %q", got, cxPath)
	}
	if got := FindClaudeSession(context.Background(), home, "../escape", 100, cache); got != "" {
		t.Fatalf("expected unsafe sessionID rejected, got %q", got)
	}
	if cands := AntigravityTranscriptCandidates(home, "ag-1"); len(cands) != 4 {
		t.Fatalf("expected 4 antigravity transcript candidates, got %d", len(cands))
	}
}

func TestSQLiteReadOnlyImmutableURIAndIdleWALQuery(t *testing.T) {
	if got := sqliteReadOnlyImmutableURI("/tmp/a%b?c#d.db"); got != "file:/tmp/a%25b%3Fc%23d.db?mode=ro&immutable=1" {
		t.Fatalf("unexpected unix URI: %q", got)
	}
	if got := sqliteReadOnlyImmutableURI("C:/Users/demo/conv.db"); got != "file:///C:/Users/demo/conv.db?mode=ro&immutable=1" && got != "file:/C:/Users/demo/conv.db?mode=ro&immutable=1" {
		t.Fatalf("unexpected windows URI: %q", got)
	}

	sqliteBin, err := exec.LookPath("sqlite3")
	if err != nil || sqliteBin == "" {
		t.Skip("sqlite3 CLI not available")
	}
	dbPath := filepath.Join(t.TempDir(), "wal_idle.db")
	cmd := exec.Command(sqliteBin, dbPath)
	cmd.Stdin = strings.NewReader(`
PRAGMA journal_mode = WAL;
CREATE TABLE steps (idx INTEGER PRIMARY KEY, step_type INTEGER);
CREATE TABLE gen_metadata (idx INTEGER PRIMARY KEY, data BLOB);
INSERT INTO steps(idx, step_type) VALUES (5, 23);
INSERT INTO gen_metadata(idx, data) VALUES (0, X'0A020801');
PRAGMA wal_checkpoint(TRUNCATE);
`)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("seed wal db: %v (%s)", err, string(out))
	}
	_ = os.Remove(dbPath + "-wal")
	_ = os.Remove(dbPath + "-shm")

	snap, ok := QueryAntigravitySQLite(context.Background(), dbPath)
	if !ok || snap == nil || len(snap.GenRows) != 1 || !snap.CheckpointSteps[5] {
		t.Fatalf("expected QueryAntigravitySQLite to read idle WAL DB cleanly, ok=%v snap=%+v", ok, snap)
	}
	if _, err := os.Stat(dbPath + "-shm"); !os.IsNotExist(err) {
		t.Fatalf("expected immutable read not to create -shm sidecar")
	}
}
