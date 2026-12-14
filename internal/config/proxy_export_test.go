package config

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestProxyEnvAndProxyFunc(t *testing.T) {
	base := []string{
		"PATH=/usr/bin",
		"HTTP_PROXY=http://old:8080",
		"https_proxy=http://old:8080",
		"NO_PROXY=old.local",
	}

	// System mode leaves base untouched.
	sys := ApplyProxyEnv(base, ProxyModeSystem, "http://ignored:1", "x")
	if len(sys) != len(base) {
		t.Fatalf("system mode mutated env length: %v", sys)
	}

	// Direct mode strips all proxy keys.
	direct := ApplyProxyEnv(base, ProxyModeDirect, "http://ignored:1", "x")
	for _, kv := range direct {
		if strings.Contains(strings.ToUpper(kv), "PROXY=") {
			t.Fatalf("direct mode left proxy var: %q", kv)
		}
	}

	// Custom mode replaces proxy vars and injects NO_PROXY.
	custom := ApplyProxyEnv(base, ProxyModeCustom, "127.0.0.1:7890", "localhost,10.0.0.0/8,.corp.local")
	envMap := map[string]string{}
	for _, kv := range custom {
		if k, v, ok := strings.Cut(kv, "="); ok {
			envMap[k] = v
		}
	}
	if envMap["HTTP_PROXY"] != "http://127.0.0.1:7890" || envMap["HTTPS_PROXY"] != "http://127.0.0.1:7890" || envMap["ALL_PROXY"] != "http://127.0.0.1:7890" {
		t.Fatalf("unexpected custom proxy env: %v", envMap)
	}
	if envMap["NO_PROXY"] != "localhost,10.0.0.0/8,.corp.local" {
		t.Fatalf("unexpected NO_PROXY: %q", envMap["NO_PROXY"])
	}

	// ProxyFunc respects NO_PROXY host, subdomain, and CIDR rules.
	pfn := ProxyFunc(ProxyModeCustom, "socks5://127.0.0.1:1080", "localhost,10.0.0.0/8,.corp.local")
	for _, tc := range []struct {
		rawURL    string
		wantProxy bool
	}{
		{"https://api.github.com/repos", true},
		{"http://localhost:8420/health", false},
		{"https://git.corp.local/api", false},
		{"http://10.12.3.4/internal", false},
	} {
		u, _ := url.Parse(tc.rawURL)
		got, err := pfn(&http.Request{URL: u})
		if err != nil {
			t.Fatalf("ProxyFunc(%s): %v", tc.rawURL, err)
		}
		if tc.wantProxy && (got == nil || got.String() != "socks5://127.0.0.1:1080") {
			t.Fatalf("ProxyFunc(%s) = %v, want socks5://127.0.0.1:1080", tc.rawURL, got)
		}
		if !tc.wantProxy && got != nil {
			t.Fatalf("ProxyFunc(%s) = %v, want nil (direct)", tc.rawURL, got)
		}
	}

	if _, err := ParseProxyURL("ftp://127.0.0.1:21"); err == nil {
		t.Fatalf("expected error for unsupported proxy scheme")
	}
}

func TestExportSanitizeAndImportMerge(t *testing.T) {
	orig := DefaultPreferences()
	orig.WorkspaceName = "Team Workspace"
	orig.ExternalEditor = 3
	orig.CustomEditorCmd = "idea {path}"
	orig.TerminalShell = "fish"
	orig.ExternalTerminal = "ghostty"
	orig.LaunchAtLogin = true
	orig.PreventSleep = true
	orig.StartupBehavior = 1
	orig.ConfirmOnQuit = true
	orig.ProxyMode = ProxyModeCustom
	orig.ProxyURL = "http://127.0.0.1:7890"
	orig.NoProxy = "localhost"
	orig.RelayHostID = "secret-host-id"
	orig.Repos = []SavedRepo{
		{ID: "repo-1", Name: "Alpha", Path: "/tmp/alpha"},
		{ID: "repo-2", Name: "Beta", Path: "/tmp/beta"},
	}
	orig.Threads = []SavedThread{
		{ID: "th-1", Title: "Private thread"},
	}
	orig.ChatLayout = &SavedPane{Tabs: []SavedTab{{ThreadID: "th-1"}}}

	raw, err := MarshalExport(orig)
	if err != nil {
		t.Fatalf("MarshalExport: %v", err)
	}
	if strings.Contains(string(raw), "Private thread") || strings.Contains(string(raw), "secret-host-id") {
		t.Fatalf("export leaked private threads or relay host ID: %s", raw)
	}

	imported, err := UnmarshalImport(raw)
	if err != nil {
		t.Fatalf("UnmarshalImport: %v", err)
	}

	cur := DefaultPreferences()
	cur.RelayHostID = "local-host-id"
	cur.Repos = []SavedRepo{{ID: "repo-local", Name: "Alpha Local", Path: "/tmp/alpha"}}
	cur.Threads = []SavedThread{{ID: "th-local", Title: "Keep me"}}
	cur.ChatLayout = &SavedPane{Tabs: []SavedTab{{ThreadID: "th-local"}}}

	merged := MergeImportedPreferences(cur, imported)
	if merged.WorkspaceName != "Team Workspace" || merged.CustomEditorCmd != "idea {path}" ||
		merged.TerminalShell != "fish" || merged.ExternalTerminal != "ghostty" ||
		!merged.LaunchAtLogin || !merged.PreventSleep || merged.StartupBehavior != 1 ||
		!merged.ConfirmOnQuit || merged.ProxyMode != ProxyModeCustom || merged.ProxyURL != "http://127.0.0.1:7890" {
		t.Fatalf("merged settings mismatch: %+v", merged)
	}
	if merged.RelayHostID != "local-host-id" || len(merged.Threads) != 1 || merged.Threads[0].ID != "th-local" {
		t.Fatalf("merge must preserve local host ID and active threads: %+v", merged)
	}
	if len(merged.Repos) != 2 {
		t.Fatalf("expected deduplicated merge of 2 repos, got %+v", merged.Repos)
	}
}
