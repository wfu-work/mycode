package sidecar

import (
	"runtime"
	"sort"
	"strings"
)

// defaultSidecarEnvAllowlist defines the minimal runtime environment variables
// inherited by standard (non-agent.provider) L2 Sidecar processes. Host shell
// credentials such as ANTHROPIC_API_KEY, OPENAI_API_KEY, AWS_*, GITHUB_TOKEN,
// and SSH_AUTH_SOCK are excluded by default so UI/hook/mention plugins cannot
// exfiltrate developer secrets.
var defaultSidecarEnvAllowlist = map[string]struct{}{
	// Core POSIX / cross-platform runtime basics
	"PATH":            {},
	"HOME":            {},
	"USER":            {},
	"LOGNAME":         {},
	"SHELL":           {},
	"TMPDIR":          {},
	"TMP":             {},
	"TEMP":            {},
	"LANG":            {},
	"LC_ALL":          {},
	"LC_CTYPE":        {},
	"TZ":              {},
	"TERM":            {},
	"COLORTERM":       {},
	"SSL_CERT_FILE":   {},
	"SSL_CERT_DIR":    {},
	"XDG_CACHE_HOME":  {},
	"XDG_RUNTIME_DIR": {},
	"MYCODE_HOME":     {},
	"MYCODE_DEV":      {},

	// Proxy settings needed for outbound HTTP when permitted
	"HTTP_PROXY":  {},
	"HTTPS_PROXY": {},
	"ALL_PROXY":   {},
	"NO_PROXY":    {},
	"http_proxy":  {},
	"https_proxy": {},
	"all_proxy":   {},
	"no_proxy":    {},

	// Windows runtime essentials
	"USERPROFILE":            {},
	"HOMEDRIVE":              {},
	"HOMEPATH":               {},
	"SYSTEMROOT":             {},
	"WINDIR":                 {},
	"COMSPEC":                {},
	"LOCALAPPDATA":           {},
	"APPDATA":                {},
	"PATHEXT":                {},
	"OS":                     {},
	"PROCESSOR_ARCHITECTURE": {},
	"NUMBER_OF_PROCESSORS":   {},
}

// alwaysBlockedHostEnvKeys are stripped from inherited host environment even
// for plugins granted agent.provider, so no Sidecar can read MyCode's own
// master encryption keys or relay authentication secrets.
var alwaysBlockedHostEnvKeys = map[string]struct{}{
	"MYCODE_PLUGIN_SECRETS_KEY": {},
	"MYCODE_SERVER_SECRETS_KEY": {},
	"MYCODE_RELAY_SECRET":       {},
	"MYCODE_SESSION_SECRET":     {},
	"MYCODE_ADMIN_PASSWORD":     {},
	"MYCODE_DB_KEY":             {},
}

func isAlwaysBlockedHostEnvKey(key string) bool {
	upper := strings.ToUpper(strings.TrimSpace(key))
	if upper == "" {
		return true
	}
	if _, blocked := alwaysBlockedHostEnvKeys[upper]; blocked {
		return true
	}
	return strings.HasPrefix(upper, "MYCODE_SECRET_")
}

func isAllowlistedEnvKey(key string, extra map[string]struct{}) bool {
	if _, ok := defaultSidecarEnvAllowlist[key]; ok {
		return true
	}
	upper := strings.ToUpper(key)
	if _, ok := defaultSidecarEnvAllowlist[upper]; ok {
		return true
	}
	if len(extra) > 0 {
		if _, ok := extra[key]; ok {
			return true
		}
		if _, ok := extra[upper]; ok {
			return true
		}
	}
	return false
}

// BuildSanitizedEnv constructs the exact, non-nil environment slice passed to a
// Sidecar child process. When spec.InheritHostEnv is false (default), only
// defaultSidecarEnvAllowlist and spec.AllowedEnv keys are copied from hostEnv.
// MyCode's own internal secret env vars are always stripped from hostEnv even
// when spec.InheritHostEnv is true. Explicit spec.Env entries are overlaid last.
func BuildSanitizedEnv(hostEnv []string, spec ProcessSpec) []string {
	caseInsensitive := runtime.GOOS == "windows"
	normKey := func(k string) string {
		if caseInsensitive {
			return strings.ToUpper(k)
		}
		return k
	}

	var extraAllow map[string]struct{}
	if len(spec.AllowedEnv) > 0 {
		extraAllow = make(map[string]struct{}, len(spec.AllowedEnv))
		for _, k := range spec.AllowedEnv {
			k = strings.TrimSpace(k)
			if k != "" && !isAlwaysBlockedHostEnvKey(k) {
				extraAllow[k] = struct{}{}
				extraAllow[strings.ToUpper(k)] = struct{}{}
			}
		}
	}

	merged := make(map[string]string, 32)
	setKV := func(raw string) {
		k, _, ok := strings.Cut(raw, "=")
		if !ok || strings.TrimSpace(k) == "" {
			return
		}
		merged[normKey(k)] = raw
	}

	for _, entry := range hostEnv {
		k, _, ok := strings.Cut(entry, "=")
		if !ok || strings.TrimSpace(k) == "" {
			continue
		}
		if isAlwaysBlockedHostEnvKey(k) {
			continue
		}
		if spec.InheritHostEnv || isAllowlistedEnvKey(k, extraAllow) {
			setKV(entry)
		}
	}

	if id := strings.TrimSpace(spec.PluginID); id != "" {
		setKV("MYCODE_PLUGIN_ID=" + id)
	}
	if ver := strings.TrimSpace(spec.Manifest.Version); ver != "" {
		setKV("MYCODE_PLUGIN_VERSION=" + ver)
	}
	for _, entry := range spec.Env {
		setKV(entry)
	}

	out := make([]string, 0, len(merged))
	for _, entry := range merged {
		out = append(out, entry)
	}
	sort.Strings(out)
	return out
}
