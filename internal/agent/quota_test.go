package agent

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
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

	sqlite3 "github.com/ncruces/go-sqlite3"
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
		{"OpenCode Go", parseOpenCodeQuota, `{"usage":{"rolling":{"percent":25,"resetsAt":"` + reset + `"},"weekly":{"percent":41,"resetsAt":"` + reset + `"}}}`, 25, 300, ""},
		{"Hermes", parseHermesQuota, `{"provider":"example-provider","plan":"test-plan","windows":[{"label":"Example window","used_percent":25,"resets_at":"` + reset + `"}]}`, 25, 0, "test-plan"},
		{"ZCode", parseZCodeQuota, `{"success":true,"data":{"level":"test-plan","limits":[{"type":"TOKENS_LIMIT","unit":3,"number":5,"usage":200,"remaining":150,"nextResetTime":1893456000000}]}}`, 25, 300, "test-plan"},
		{"Grok", parseGrokQuota, `{"config":{"subscriptionTier":"test-plan","creditUsagePercent":25,"currentPeriod":{"type":"USAGE_PERIOD_TYPE_WEEKLY","end":"` + reset + `"}}}`, 25, 10080, "test-plan"},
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

func TestQuotaPreservesZeroAndDoesNotGuessGrokPeriod(t *testing.T) {
	q, err := parseClaudeQuota([]byte(`{"five_hour":{"utilization":0},"seven_day":{}}`))
	if err != nil || len(q.Windows) != 1 || q.Windows[0].UsedPercent != 0 {
		t.Fatalf("quota = %+v, %v", q, err)
	}
	if _, err := parseGrokQuota([]byte(`{"creditUsagePercent":25}`)); !errors.Is(err, ErrQuotaUnavailable) {
		t.Fatalf("Grok result without a window = %v", err)
	}
}

func TestGrokQuotaPrefersCurrentCreditPeriod(t *testing.T) {
	for _, tc := range []struct {
		name    string
		payload string
		minutes int
		used    float64
	}{
		{"monthly credits", `{"config":{"creditUsagePercent":30,"currentPeriod":{"type":"USAGE_PERIOD_TYPE_MONTHLY","end":"2030-01-01T00:00:00Z"}}}`, quotaMonth, 30},
		{"weekly credits with legacy fields", `{"config":{"creditUsagePercent":0,"currentPeriod":{"type":"USAGE_PERIOD_TYPE_WEEKLY","end":"2030-01-01T00:00:00Z"},"monthlyLimit":{"val":100},"used":{"val":40}}}`, quotaWeek, 0},
		{"legacy monthly credits", `{"config":{"monthlyLimit":{"val":100},"used":{"val":40},"billingPeriodEnd":"2030-01-01T00:00:00Z"}}`, quotaMonth, 40},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q, err := parseGrokQuota([]byte(tc.payload))
			if err != nil || len(q.Windows) != 1 {
				t.Fatalf("quota = %+v, err = %v", q, err)
			}
			w := q.Windows[0]
			if w.Minutes != tc.minutes || w.UsedPercent != tc.used || w.ResetsAt != quotaTime("2030-01-01T00:00:00Z") {
				t.Fatalf("window = %+v", w)
			}
		})
	}
}

func TestPiQuotaPreservesPartialResultsAndLongestCooldown(t *testing.T) {
	dir := t.TempDir()
	auth := `{"openai-codex":{"type":"oauth","access":"mock-codex"},"anthropic":{"type":"oauth","access":"mock-claude"},"opencode-go":{"type":"api_key","key":"mock-go"}}`
	if err := os.WriteFile(filepath.Join(dir, "auth.json"), []byte(auth), 0600); err != nil {
		t.Fatal(err)
	}
	s := quotaSource{
		getenv: func(key string) string {
			if key == "PI_CODING_AGENT_DIR" {
				return dir
			}
			return ""
		},
		http: &http.Client{Transport: quotaTestTransport(func(r *http.Request) (*http.Response, error) {
			w := httptest.NewRecorder()
			switch r.URL.Host {
			case "chatgpt.com":
				w.Header().Set("Retry-After", "3600")
				w.WriteHeader(http.StatusTooManyRequests)
			case "api.anthropic.com":
				w.Header().Set("Retry-After", "1800")
				w.WriteHeader(http.StatusTooManyRequests)
			case "opencode.ai":
				w.WriteString(`{"usage":{"rolling":{"percent":25}}}`)
			default:
				t.Fatalf("unexpected quota host %q", r.URL.Host)
			}
			return w.Result(), nil
		})},
	}
	start := time.Now()
	q, err := s.read(t.Context(), CLIStatus{Provider: ProviderPi, Installed: true})
	if len(q.Windows) != 1 || q.Windows[0].Name != "OpenCode Go" || q.Windows[0].UsedPercent != 25 {
		t.Fatalf("partial quota = %+v", q)
	}
	var limited *QuotaRateLimit
	if !errors.As(err, &limited) || limited.RetryAt.Before(start.Add(time.Hour)) {
		t.Fatalf("expected the longest provider cooldown, got %v", err)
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
	write := func(path, payload string) {
		t.Helper()
		path = filepath.Join(home, path)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(payload), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(".claude/.credentials.json", `{"claudeAiOauth":{"accessToken":"mock-claude"}}`)
	write(".pi/agent/auth.json", `{"openai-codex":{"type":"oauth","access":"mock-pi","accountId":"mock-account"},"anthropic":{"type":"api_key","key":"mock-key"}}`)
	write(".local/share/opencode/auth.json", `{"opencode-go":{"type":"api","key":"mock-go"}}`)
	write(".zcode/cli/config.json", `{"model":{"main":"example/model"},"provider":{"example":{"options":{"apiKey":"mock-zcode","baseURL":"https://open.bigmodel.cn/api/paas/v4"}}}}`)
	write(".grok/auth.json", `{"https://auth.x.ai":{"key":"mock-grok"}}`)
	answers := map[string]string{
		"Bearer mock-claude": `{"five_hour":{"utilization":10}}`,
		"Bearer mock-pi":     `{"rate_limit":{"primary_window":{"used_percent":20,"limit_window_seconds":18000}}}`,
		"Bearer mock-go":     `{"usage":{"rolling":{"percent":30}}}`,
		"mock-zcode":         `{"success":true,"data":{"limits":[{"type":"TOKENS_LIMIT","unit":3,"number":5,"percentage":40}]}}`,
		"Bearer mock-grok":   `{"config":{"currentPeriod":{"type":"USAGE_PERIOD_TYPE_WEEKLY"},"creditUsagePercent":50}}`,
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if auth == "Bearer mock-pi" && r.Header.Get("ChatGPT-Account-Id") != "mock-account" {
			t.Error("Pi Codex account header was lost")
		}
		if reply, ok := answers[auth]; ok {
			_, _ = w.Write([]byte(reply))
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	netClient := server.Client()
	source := quotaSource{
		home: home, getenv: func(string) string { return "" },
		run: func(_ context.Context, bin string, _ []string, args ...string) ([]byte, error) {
			if bin == "mock-hermes" && slices.Equal(args, []string{"usage", "--json"}) {
				return []byte(`{"provider":"example","windows":[{"label":"weekly","used_percent":60}]}`), nil
			}
			return nil, ErrQuotaUnavailable
		},
		http: &http.Client{Transport: quotaTestTransport(func(r *http.Request) (*http.Response, error) {
			local, err := http.NewRequestWithContext(r.Context(), r.Method, server.URL+r.URL.RequestURI(), nil)
			if err != nil {
				return nil, err
			}
			local.Header = r.Header.Clone()
			return netClient.Transport.RoundTrip(local)
		})},
	}
	for _, tt := range []struct {
		provider Provider
		bin      string
		used     float64
	}{
		{ProviderClaude, "", 10}, {ProviderPi, "", 20}, {ProviderOpenCode, "", 30},
		{ProviderZCode, "", 40}, {ProviderGrok, "", 50}, {ProviderHermes, "mock-hermes", 60},
	} {
		t.Run(string(tt.provider), func(t *testing.T) {
			q, err := source.read(t.Context(), CLIStatus{Provider: tt.provider, Installed: true, Path: tt.bin})
			if err != nil || len(q.Windows) != 1 || q.Windows[0].UsedPercent != tt.used {
				t.Fatalf("quota = %+v, %v", q, err)
			}
		})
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

func TestZCodeV2UsesSelectedCodingPlan(t *testing.T) {
	const secret = "synthetic-secret"
	const id = zcodeGlobalPlan
	sum := sha256.Sum256([]byte(secret))
	block, err := aes.NewCipher(sum[:])
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	encrypted := func(value string, seed byte) string {
		nonce := make([]byte, gcm.NonceSize())
		nonce[0] = seed
		sealed := gcm.Seal(nil, nonce, []byte(value), nil)
		ciphertext, tag := sealed[:len(value)], sealed[len(value):]
		encode := base64.RawURLEncoding.EncodeToString
		return "enc:v1:" + encode(nonce) + "." + encode(tag) + "." + encode(ciphertext)
	}
	dir := t.TempDir()
	v2 := filepath.Join(dir, "v2")
	if err := os.Mkdir(v2, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(v2, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("provider_config.json", []byte(`{"schemaVersion":1,"config":{"defaultModelSelection":{"providerId":"`+id+`"}}}`))
	data, err := json.Marshal(map[string]string{
		"account-provider:" + id + ":identity":                                        encrypted("test@example.test", 1),
		"account-provider:coding-plan:" + id + ":account:test%40example.test:api-key": encrypted("mock-plan-key", 2),
	})
	if err != nil {
		t.Fatal(err)
	}
	write("credentials.json", data)
	source := quotaSource{getenv: func(name string) string {
		if name == "ZCODE_CREDENTIAL_SECRET" {
			return secret
		}
		return ""
	}}
	_, key, configured := source.zcodeV2Login(dir)
	if key != "mock-plan-key" || !configured {
		t.Fatal("the selected ZCode Coding Plan credential was not resolved")
	}
	write("provider_config.json", []byte(`{"schemaVersion":1,"config":{"defaultModelSelection":{"providerId":"example-custom"}}}`))
	if _, key, configured := source.zcodeV2Login(dir); key != "" || !configured {
		t.Fatal("custom provider incorrectly fell back to a Coding Plan account")
	}
}

func TestOpenCodeConsoleQuotaCredential(t *testing.T) {
	for _, tt := range []struct {
		name, integration, credentials, key, org string
	}{
		{"Go key", "opencode-go", `{"type":"key","key":"mock-go"}`, "mock-go", ""},
		{"Console login", "opencode", `{"type":"oauth","access":"mock-oauth","metadata":{"orgID":"example-org"}}`, "mock-oauth", "example-org"},
		{"Different console", "opencode", `{"type":"oauth","access":"mock-other","metadata":{"server":"https://example.test","orgID":"example-org"}}`, "", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			db, err := sqlite3.Open(filepath.Join(dir, "mock.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if err := db.Exec(`PRAGMA journal_mode=WAL;
CREATE TABLE credential (id INTEGER, integration_id TEXT, value TEXT, active INTEGER, time_created INTEGER);
INSERT INTO credential VALUES (1, ` + sqlite3.Quote(tt.integration) + `, ` + sqlite3.Quote(tt.credentials) + `, 1, 0);`); err != nil {
				t.Fatal(err)
			}
			s := quotaSource{
				getenv: func(string) string { return "mock.db" },
				run: func(context.Context, string, []string, ...string) ([]byte, error) {
					t.Error("OpenCode quota required an external command")
					return nil, errQuotaRead
				},
			}
			key, console := s.openCodeDatabaseLogin(t.Context(), dir)
			if console.org != tt.org || firstNonEmpty(key, console.key) != tt.key {
				t.Errorf("unexpected credential selection: Go key present = %t, console org = %q", key != "", console.org)
			}
		})
	}
}

func TestQuotaHTTPDoesNotFollowRedirectsAndHonorsRetryAfter(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/redirect", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/unexpected", http.StatusFound)
	})
	mux.HandleFunc("/unexpected", func(http.ResponseWriter, *http.Request) {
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
