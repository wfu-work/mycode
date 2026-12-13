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

	case ProviderOpenCode:
		for _, k := range []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "OPENROUTER_API_KEY", "GEMINI_API_KEY", "DEEPSEEK_API_KEY"} {
			if env(k) != "" {
				return AuthStatus{Provider: p, State: AuthStateAuthenticated, Source: k}
			}
		}
		if xdg := env("XDG_DATA_HOME"); xdg != "" && nonEmptyJSONObject(filepath.Join(xdg, "opencode", "auth.json")) {
			return AuthStatus{Provider: p, State: AuthStateAuthenticated, Source: "auth.json"}
		}
		if home != "" {
			for _, rel := range []string{
				filepath.Join(".local", "share", "opencode", "auth.json"),
				filepath.Join(".config", "opencode", "opencode.json"),
				filepath.Join(".opencode", "auth.json"),
			} {
				if nonEmptyJSONObject(filepath.Join(home, rel)) {
					return AuthStatus{Provider: p, State: AuthStateAuthenticated, Source: filepath.Base(rel)}
				}
			}
		}
		return AuthStatus{Provider: p, State: AuthStateUnauthenticated}

	case ProviderHermes:
		for _, k := range []string{"OPENROUTER_API_KEY", "ANTHROPIC_API_KEY", "OPENAI_API_KEY", "HERMES_API_KEY", "NOUS_API_KEY"} {
			if env(k) != "" {
				return AuthStatus{Provider: p, State: AuthStateAuthenticated, Source: k}
			}
		}
		hermesHome := env("HERMES_HOME")
		if hermesHome == "" && home != "" {
			hermesHome = filepath.Join(home, ".hermes")
		}
		if hermesHome != "" {
			if nonEmptyFile(filepath.Join(hermesHome, ".env")) || nonEmptyJSONObject(filepath.Join(hermesHome, "auth.json")) {
				return AuthStatus{Provider: p, State: AuthStateAuthenticated, Source: ".hermes"}
			}
		}
		return AuthStatus{Provider: p, State: AuthStateUnauthenticated}

	case ProviderZCode:
		for _, k := range []string{"ZHIPU_API_KEY", "BIGMODEL_API_KEY", "GLM_API_KEY"} {
			if env(k) != "" {
				return AuthStatus{Provider: p, State: AuthStateAuthenticated, Source: k}
			}
		}
		zcodeHome := env("ZCODE_HOME")
		if zcodeHome == "" && home != "" {
			zcodeHome = filepath.Join(home, ".zcode")
		}
		if zcodeHome != "" {
			for _, rel := range []string{
				filepath.Join("v2", "auth.json"),
				filepath.Join("v2", "provider_config.json"),
				filepath.Join("cli", "config.json"),
			} {
				if nonEmptyJSONObject(filepath.Join(zcodeHome, rel)) {
					return AuthStatus{Provider: p, State: AuthStateAuthenticated, Source: filepath.Base(rel)}
				}
			}
		}
		return AuthStatus{Provider: p, State: AuthStateUnauthenticated}

	case ProviderKimi:
		for _, k := range []string{"KIMI_API_KEY", "MOONSHOT_API_KEY"} {
			if env(k) != "" {
				return AuthStatus{Provider: p, State: AuthStateAuthenticated, Source: k}
			}
		}
		var dirs []string
		if kimiHome := env("KIMI_CODE_HOME"); kimiHome != "" {
			dirs = append(dirs, kimiHome)
		} else if home != "" {
			dirs = append(dirs, filepath.Join(home, ".kimi-code"), filepath.Join(home, ".kimi"))
		}
		for _, dir := range dirs {
			for _, name := range []string{"credentials.json", "oauth.json", "auth.json"} {
				if nonEmptyJSONObject(filepath.Join(dir, name)) {
					return AuthStatus{Provider: p, State: AuthStateAuthenticated, Source: name}
				}
			}
			if raw, err := os.ReadFile(filepath.Join(dir, "config.toml")); err == nil && len(raw) > 2 {
				text := string(raw)
				if strings.Contains(text, "[providers.") || strings.Contains(text, "api_key") {
					return AuthStatus{Provider: p, State: AuthStateAuthenticated, Source: "config.toml"}
				}
			}
		}
		return AuthStatus{Provider: p, State: AuthStateUnauthenticated}

	case ProviderDSH:
		for _, k := range []string{"DEEPSEEK_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY"} {
			if env(k) != "" {
				return AuthStatus{Provider: p, State: AuthStateAuthenticated, Source: k}
			}
		}
		dshHome := env("DSH_HOME")
		if dshHome == "" && home != "" {
			dshHome = filepath.Join(home, ".dsh")
		}
		if dshHome != "" {
			for _, name := range []string{".credentials.yaml", "settings.yaml"} {
				if nonEmptyFile(filepath.Join(dshHome, name)) {
					return AuthStatus{Provider: p, State: AuthStateAuthenticated, Source: name}
				}
			}
		}
		return AuthStatus{Provider: p, State: AuthStateUnauthenticated}

	case ProviderDroid:
		if env("FACTORY_API_KEY") != "" {
			return AuthStatus{Provider: p, State: AuthStateAuthenticated, Source: "FACTORY_API_KEY"}
		}
		factoryHome := env("FACTORY_HOME")
		if factoryHome == "" && home != "" {
			factoryHome = filepath.Join(home, ".factory")
		}
		if factoryHome != "" {
			if nonEmptyFile(filepath.Join(factoryHome, "auth.v2.file")) {
				return AuthStatus{Provider: p, State: AuthStateAuthenticated, Source: "auth.v2.file"}
			}
			for _, name := range []string{"auth.json", "credentials.json"} {
				if nonEmptyJSONObject(filepath.Join(factoryHome, name)) {
					return AuthStatus{Provider: p, State: AuthStateAuthenticated, Source: name}
				}
			}
			for _, name := range []string{"settings.local.json", "settings.json"} {
				if raw, err := os.ReadFile(filepath.Join(factoryHome, name)); err == nil {
					var doc struct {
						CustomModels []struct {
							APIKey string `json:"apiKey"`
						} `json:"customModels"`
					}
					if json.Unmarshal(raw, &doc) == nil {
						for _, cm := range doc.CustomModels {
							if strings.TrimSpace(cm.APIKey) != "" {
								return AuthStatus{Provider: p, State: AuthStateAuthenticated, Source: name}
							}
						}
					}
				}
			}
		}
		// Interactive `droid login` stores OAuth tokens in the OS system keyring
		// rather than a plaintext file, so avoid flagging an unconfirmed install
		// as unauthenticated.
		return AuthStatus{Provider: p, State: AuthStateUnknown}
	}

	return AuthStatus{Provider: p, State: AuthStateUnknown}
}
