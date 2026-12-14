package sessionlog

import (
	"context"
	"os"
	"path/filepath"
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
