// Package sessionlog provides shared, cached, read-only local session log
// path discovery for Antigravity, Claude Code, and OpenAI Codex across MyCode
// telemetry plugins.
package sessionlog

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const DefaultMaxScanFiles = 4000

// PathCache caches resolved sessionID -> file path entries validated by os.Stat
// so polling plugins avoid repeating full directory walks on every refresh.
type PathCache struct {
	mu    sync.RWMutex
	paths map[string]string
}

// NewPathCache returns an empty PathCache safe for concurrent use.
func NewPathCache() *PathCache {
	return &PathCache{paths: make(map[string]string)}
}

// IsSafeSessionID guards against path traversal in untrusted session identifiers.
func IsSafeSessionID(sid string) bool {
	sid = strings.TrimSpace(sid)
	if sid == "" || len(sid) > 256 {
		return false
	}
	return !strings.ContainsAny(sid, "/\\\x00") && !strings.Contains(sid, "..")
}

// AntigravityTranscriptCandidates returns ordered transcript JSONL candidates
// (preferring untruncated transcript_full.jsonl over compact transcript.jsonl).
func AntigravityTranscriptCandidates(home, sessionID string) []string {
	if home == "" || !IsSafeSessionID(sessionID) {
		return nil
	}
	return []string{
		filepath.Join(home, ".gemini", "antigravity-cli", "brain", sessionID, ".system_generated", "logs", "transcript_full.jsonl"),
		filepath.Join(home, ".gemini", "antigravity-cli", "brain", sessionID, ".system_generated", "logs", "transcript.jsonl"),
		filepath.Join(home, ".gemini", "antigravity", "brain", sessionID, ".system_generated", "logs", "transcript_full.jsonl"),
		filepath.Join(home, ".gemini", "antigravity", "brain", sessionID, ".system_generated", "logs", "transcript.jsonl"),
	}
}

// AntigravityConversationDBCandidates returns local SQLite conversation DB paths.
func AntigravityConversationDBCandidates(home, sessionID string) []string {
	if home == "" || !IsSafeSessionID(sessionID) {
		return nil
	}
	return []string{
		filepath.Join(home, ".gemini", "antigravity-cli", "conversations", sessionID+".db"),
		filepath.Join(home, ".gemini", "antigravity", "conversations", sessionID+".db"),
	}
}

// ClaudeSubagentsDir returns the sibling subagents directory for a Claude main session JSONL.
func ClaudeSubagentsDir(mainSessionPath string) string {
	if mainSessionPath == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(mainSessionPath), strings.TrimSuffix(filepath.Base(mainSessionPath), ".jsonl"), "subagents")
}

// FindClaudeSession locates ~/.claude/projects/*/<sessionID>.jsonl using the
// optional PathCache before falling back to a bounded WalkDir.
func FindClaudeSession(ctx context.Context, home, sessionID string, maxScan int, cache *PathCache) string {
	if home == "" || !IsSafeSessionID(sessionID) {
		return ""
	}
	cacheKey := "claude|" + home + "|" + sessionID
	if hit := cache.lookupExisting(cacheKey); hit != "" {
		return hit
	}
	target := sessionID + ".jsonl"
	found := findFileBounded(ctx, filepath.Join(home, ".claude", "projects"), maxScan, func(name string) bool {
		return name == target
	})
	cache.store(cacheKey, found)
	return found
}

// FindCodexSession locates ~/.codex/sessions/**/*<sessionID>*.jsonl using the
// optional PathCache before falling back to a bounded WalkDir.
func FindCodexSession(ctx context.Context, home, sessionID string, maxScan int, cache *PathCache) string {
	if home == "" || !IsSafeSessionID(sessionID) {
		return ""
	}
	cacheKey := "codex|" + home + "|" + sessionID
	if hit := cache.lookupExisting(cacheKey); hit != "" {
		return hit
	}
	found := findFileBounded(ctx, filepath.Join(home, ".codex", "sessions"), maxScan, func(name string) bool {
		return strings.HasSuffix(name, ".jsonl") && strings.Contains(name, sessionID)
	})
	cache.store(cacheKey, found)
	return found
}

func (c *PathCache) lookupExisting(key string) string {
	if c == nil {
		return ""
	}
	c.mu.RLock()
	p := c.paths[key]
	c.mu.RUnlock()
	if p == "" {
		return ""
	}
	if info, err := os.Stat(p); err == nil && !info.IsDir() {
		return p
	}
	c.mu.Lock()
	delete(c.paths, key)
	c.mu.Unlock()
	return ""
}

func (c *PathCache) store(key, path string) {
	if c == nil || path == "" {
		return
	}
	c.mu.Lock()
	if len(c.paths) > 512 {
		clear(c.paths)
	}
	c.paths[key] = path
	c.mu.Unlock()
}

func findFileBounded(ctx context.Context, root string, maxScan int, match func(name string) bool) string {
	if maxScan <= 0 {
		maxScan = DefaultMaxScanFiles
	}
	var found string
	scanned := 0
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if ctx != nil && ctx.Err() != nil {
			return filepath.SkipAll
		}
		if err != nil || d.IsDir() {
			return nil
		}
		scanned++
		if scanned > maxScan {
			return filepath.SkipAll
		}
		if match(d.Name()) {
			found = p
			return filepath.SkipAll
		}
		return nil
	})
	return found
}
