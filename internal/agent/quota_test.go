package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestQuotaResponses(t *testing.T) {
	const reset = "2030-01-01T00:00:00Z"
	wantReset, _ := time.Parse(time.RFC3339, reset)
	tests := []struct {
		name    string
		parse   func([]byte) (Quota, error)
		payload string
		used    float64
		minutes int
		plan    string
	}{
		{"Codex RPC", parseCodexQuota, `{"rateLimits":{"primary":{"usedPercent":25,"windowDurationMins":300,"resetsAt":1893456000},"planType":"test-plan"}}`, 25, 300, "test-plan"},
		{"Codex HTTP", parseCodexWebQuota, `{"plan_type":"test-plan","rate_limit":{"primary_window":{"used_percent":25,"limit_window_seconds":18000,"reset_at":1893456000}}}`, 25, 300, "test-plan"},
		{"Claude", parseClaudeQuota, `{"five_hour":{"utilization":25,"resets_at":"` + reset + `"}}`, 25, 300, ""},
		{"Antigravity", parseAntigravityQuota, `log line` + "\n" + `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Example pool","buckets":[{"window":"5h","remaining_fraction":0.75,"reset_time":"` + reset + `"}]}]}}}`, 25, 300, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q, err := tt.parse([]byte(tt.payload))
			if err != nil || len(q.Windows) == 0 {
				t.Fatalf("quota = %+v, %v", q, err)
			}
			w := q.Windows[0]
			if w.UsedPercent != tt.used || w.Minutes != tt.minutes || !w.ResetsAt.Equal(wantReset) || q.Plan != tt.plan {
				t.Fatalf("quota = %+v", q)
			}
			if _, err := tt.parse([]byte(`{}`)); err == nil {
				t.Fatal("empty payload accepted as quota")
			}
		})
	}
}

func TestQuotaPreservesZero(t *testing.T) {
	q, err := parseClaudeQuota([]byte(`{"five_hour":{"utilization":0},"seven_day":{}}`))
	if err != nil || len(q.Windows) != 1 || q.Windows[0].UsedPercent != 0 {
		t.Fatalf("quota = %+v, %v", q, err)
	}
}

func TestCodexQuotaRPC(t *testing.T) {
	var sent bytes.Buffer
	responses := strings.NewReader(strings.Join([]string{
		`{"id":1,"result":{}}`,
		`{"method":"account/rateLimits/updated","params":{}}`,
		`{"id":2,"result":{"rateLimits":{"primary":{"usedPercent":50,"windowDurationMins":300}}}}`,
	}, "\n"))
	q, err := readCodexQuotaRPC(responses, &sent)
	if err != nil || len(q.Windows) != 1 || q.Windows[0].UsedPercent != 50 {
		t.Fatalf("quota = %+v, %v", q, err)
	}
	dec := json.NewDecoder(&sent)
	for _, method := range []string{"initialize", "initialized", "account/rateLimits/read"} {
		var msg codexRPCMessage
		if err := dec.Decode(&msg); err != nil || msg.Method != method {
			t.Fatalf("expected %s, got %+v, %v", method, msg, err)
		}
	}
}

type quotaTestTransport func(*http.Request) (*http.Response, error)

func (f quotaTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestQuotaSourcesUseAgentCredentials(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".claude", ".credentials.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"claudeAiOauth":{"accessToken":"mock-claude"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer mock-claude" {
			_, _ = w.Write([]byte(`{"five_hour":{"utilization":10}}`))
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	netClient := server.Client()
	source := quotaSource{
		home: home, getenv: func(string) string { return "" },
		run: func(context.Context, string, []string, ...string) ([]byte, error) { return nil, ErrQuotaUnavailable },
		http: &http.Client{Transport: quotaTestTransport(func(r *http.Request) (*http.Response, error) {
			local, err := http.NewRequestWithContext(r.Context(), r.Method, server.URL+r.URL.RequestURI(), nil)
			if err != nil {
				return nil, err
			}
			local.Header = r.Header.Clone()
			return netClient.Transport.RoundTrip(local)
		})},
	}
	q, err := source.read(t.Context(), CLIStatus{Provider: ProviderClaude, Installed: true})
	if err != nil || len(q.Windows) != 1 || q.Windows[0].UsedPercent != 10 {
		t.Fatalf("quota = %+v, %v", q, err)
	}
}

func TestAntigravityQuotaGatesOldCLI(t *testing.T) {
	source := quotaSource{run: func(_ context.Context, _ string, _ []string, args ...string) ([]byte, error) {
		if !slices.Equal(args, []string{"--version"}) {
			t.Fatalf("old CLI was asked to run %v", args)
		}
		return []byte("1.1.10"), nil
	}}
	_, err := source.antigravity(t.Context(), "mock-agy")
	if !errors.Is(err, ErrQuotaUnavailable) {
		t.Fatalf("quota error = %v", err)
	}
}

func TestAntigravityRunsQuotaCommand(t *testing.T) {
	source := quotaSource{run: func(_ context.Context, _ string, env []string, args ...string) ([]byte, error) {
		if slices.Equal(args, []string{"--version"}) {
			return []byte("agy 1.2.3"), nil
		}
		if !slices.Contains(env, "AGY_CLI_DISABLE_AUTO_UPDATE=true") ||
			!slices.Equal(args, []string{"-p", "/usage", "--output-format", "json", "--print-timeout", "20s"}) {
			t.Fatalf("unexpected Antigravity quota command: %v", args)
		}
		return []byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Example pool","buckets":[{"window":"weekly","remaining_fraction":0.5},{"window":"weekly","remaining_fraction":1,"disabled":true}]}]}}}`), nil
	}}
	q, err := source.antigravity(t.Context(), "mock-agy")
	if err != nil || len(q.Windows) != 1 || q.Windows[0].UsedPercent != 50 {
		t.Fatalf("quota = %+v, %v", q, err)
	}
}

func TestQuotaHTTPDoesNotFollowRedirectsAndHonorsRetryAfter(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/redirect", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/unexpected", http.StatusFound)
	})
	mux.HandleFunc("/unexpected", func(w http.ResponseWriter, _ *http.Request) {
		t.Error("followed a redirect from an authenticated usage request")
	})
	mux.HandleFunc("/limited", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "90")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	source := quotaSource{http: server.Client()}
	if _, err := source.fetch(t.Context(), server.URL+"/redirect", "mock-token", nil, parseClaudeQuota); !errors.Is(err, errQuotaRead) {
		t.Fatalf("redirect error = %v", err)
	}
	start := time.Now()
	_, err := source.fetch(t.Context(), server.URL+"/limited", "mock-token", nil, parseClaudeQuota)
	var limited *QuotaRateLimit
	if !errors.As(err, &limited) || limited.RetryAt.Before(start.Add(90*time.Second)) || limited.RetryAt.After(time.Now().Add(90*time.Second)) {
		t.Fatalf("rate limit = %+v, %v", limited, err)
	}
}
