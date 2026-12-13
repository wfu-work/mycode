package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// AuthState summarizes whether a local agent CLI appears to have credentials
// configured on disk or via environment variables.
type AuthState string

const (
	AuthStateUnknown         AuthState = "unknown"
	AuthStateAuthenticated   AuthState = "authenticated"
	AuthStateUnauthenticated AuthState = "unauthenticated"
)

// AuthStatus describes the fast, offline credential check result for a provider.
type AuthStatus struct {
	Provider Provider
	State    AuthState
	Source   string // Optional short hint such as "ANTHROPIC_API_KEY" or "~/.codex/auth.json"
}

// ProbeAuthStatus checks well-known local credential files and environment
// variables for provider without invoking network calls or interactive logins.
func ProbeAuthStatus(p Provider) AuthStatus {
	if prov, ok := DefaultRegistry().Get(p); ok && isExternalProvider(prov) {
		if st, err := prov.ProbeAuth(context.Background()); err == nil {
			return st
		}
	}
	home, _ := os.UserHomeDir()
	return probeAuthStatusWithEnv(p, home, os.Getenv)
}

func probeAuthStatusWithEnv(p Provider, home string, getenv func(string) string) AuthStatus {
	env := func(key string) string {
		if getenv == nil {
			return ""
		}
		return strings.TrimSpace(getenv(key))
	}
	nonEmptyFile := func(path string) bool {
		if path == "" {
			return false
		}
		st, err := os.Stat(path)
		return err == nil && !st.IsDir() && st.Size() > 2
	}
	nonEmptyJSONObject := func(path string) bool {
		raw, err := os.ReadFile(path)
		if err != nil {
			return false
		}
		var m map[string]any
		if json.Unmarshal(raw, &m) != nil {
			return false
		}
		return len(m) > 0
	}

	switch p {
	case ProviderClaude:
		for _, k := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY"} {
			if env(k) != "" {
				return AuthStatus{Provider: p, State: AuthStateAuthenticated, Source: k}
			}
		}
		cfgDir := env("CLAUDE_CONFIG_DIR")
		if cfgDir == "" && home != "" {
			cfgDir = filepath.Join(home, ".claude")
		}
		if cfgDir != "" {
			if nonEmptyJSONObject(filepath.Join(cfgDir, ".credentials.json")) {
				return AuthStatus{Provider: p, State: AuthStateAuthenticated, Source: ".credentials.json"}
			}
			if raw, err := os.ReadFile(filepath.Join(cfgDir, "settings.json")); err == nil {
				var doc struct {
					APIKeyHelper string            `json:"apiKeyHelper"`
					Env          map[string]string `json:"env"`
				}
				if json.Unmarshal(raw, &doc) == nil {
					if strings.TrimSpace(doc.APIKeyHelper) != "" || strings.TrimSpace(doc.Env["ANTHROPIC_API_KEY"]) != "" || strings.TrimSpace(doc.Env["ANTHROPIC_AUTH_TOKEN"]) != "" {
						return AuthStatus{Provider: p, State: AuthStateAuthenticated, Source: "settings.json"}
					}
				}
			}
		}
		if home != "" {
			if raw, err := os.ReadFile(filepath.Join(home, ".claude.json")); err == nil {
				var doc struct {
					OAuthAccount map[string]any `json:"oauthAccount"`
					UserID       string         `json:"userID"`
				}
				if json.Unmarshal(raw, &doc) == nil && (len(doc.OAuthAccount) > 0 || strings.TrimSpace(doc.UserID) != "") {
					return AuthStatus{Provider: p, State: AuthStateAuthenticated, Source: ".claude.json"}
				}
			}
		}
		return AuthStatus{Provider: p, State: AuthStateUnauthenticated}

	case ProviderCodex:
		if env("OPENAI_API_KEY") != "" {
			return AuthStatus{Provider: p, State: AuthStateAuthenticated, Source: "OPENAI_API_KEY"}
		}
		codexHome := env("CODEX_HOME")
		if codexHome == "" && home != "" {
			codexHome = filepath.Join(home, ".codex")
		}
		if codexHome != "" && nonEmptyJSONObject(filepath.Join(codexHome, "auth.json")) {
			return AuthStatus{Provider: p, State: AuthStateAuthenticated, Source: "auth.json"}
		}
		return AuthStatus{Provider: p, State: AuthStateUnauthenticated}

	case ProviderAntigravity:
		for _, k := range []string{"GEMINI_API_KEY", "GOOGLE_API_KEY"} {
			if env(k) != "" {
				return AuthStatus{Provider: p, State: AuthStateAuthenticated, Source: k}
			}
		}
		if home != "" {
			for _, rel := range []string{
				filepath.Join(".gemini", "antigravity-cli", "auth.json"),
				filepath.Join(".gemini", "antigravity-cli", "credentials.json"),
				filepath.Join(".gemini", "antigravity-cli", "oauth_creds.json"),
				filepath.Join(".gemini", "oauth_creds.json"),
				filepath.Join(".gemini", "google_accounts.json"),
			} {
				if nonEmptyFile(filepath.Join(home, rel)) {
					return AuthStatus{Provider: p, State: AuthStateAuthenticated, Source: filepath.Base(rel)}
				}
			}
			// Antigravity CLI also persists active session state under ~/.gemini/antigravity-cli.
			if st, err := os.Stat(filepath.Join(home, ".gemini", "antigravity-cli", "brain")); err == nil && st.IsDir() {
				return AuthStatus{Provider: p, State: AuthStateAuthenticated, Source: "antigravity-cli"}
			}
		}
		return AuthStatus{Provider: p, State: AuthStateUnknown}
	}

	return AuthStatus{Provider: p, State: AuthStateUnknown}
}
