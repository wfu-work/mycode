package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"golang.org/x/text/unicode/norm"
)

func (s quotaSource) claude(ctx context.Context) (Quota, error) {
	if token := strings.TrimSpace(s.getenv("CLAUDE_CODE_OAUTH_TOKEN")); token != "" {
		return s.claudeWeb(ctx, token)
	}
	for _, name := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY"} {
		if v := s.getenv(name); v != "" && v != "0" && v != "false" {
			return Quota{}, ErrQuotaUnavailable
		}
	}
	type credential struct {
		OAuth struct {
			Access string `json:"accessToken"`
			Plan   string `json:"subscriptionType"`
		} `json:"claudeAiOauth"`
	}
	var auth credential
	dir := s.dir("CLAUDE_CONFIG_DIR", ".claude")
	if runtime.GOOS == "darwin" {
		service := "Claude Code-credentials"
		if s.getenv("CLAUDE_CONFIG_DIR") != "" {
			digest := sha256.Sum256([]byte(norm.NFC.String(filepath.Clean(dir))))
			service += "-" + hex.EncodeToString(digest[:4])
		}
		args := []string{"find-generic-password", "-s", service, "-w"}
		user := firstNonEmpty(s.getenv("USER"), s.getenv("USERNAME"))
		if user != "" {
			args = append(args, "-a", user)
		}
		keychainCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		raw, err := s.run(keychainCtx, "/usr/bin/security", nil, args...)
		cancel()
		if err == nil {
			_ = json.Unmarshal(raw, &auth)
		}
	}
	if auth.OAuth.Access == "" && dir != "" {
		auth, _ = quotaJSON[credential](filepath.Join(dir, ".credentials.json"))
	}
	q, err := s.claudeWeb(ctx, auth.OAuth.Access)
	if err == nil {
		q.Plan = auth.OAuth.Plan
	}
	return q, err
}

func (s quotaSource) claudeWeb(ctx context.Context, token string) (Quota, error) {
	headers := map[string]string{
		"anthropic-beta": "oauth-2025-04-20",
		"User-Agent":     "claude-code/2.1.0",
	}
	return s.fetch(ctx, claudeUsageURL, token, headers, parseClaudeQuota)
}
