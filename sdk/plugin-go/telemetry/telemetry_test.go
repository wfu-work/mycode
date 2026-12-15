package telemetry

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"
)

func TestCollectorMergesMyCodeThreadsAndCLILogsWithDedup(t *testing.T) {
	home := t.TempDir()
	dataDir := t.TempDir()
	now := time.Date(2026, 12, 15, 10, 30, 0, 0, time.UTC)

	// 1. Write a MyCode preferences.json + split thread file covering:
	//    - claude session "sess-shared" (should dedup against CLI log!)
	//    - non-CLI deepseek session "th-deepseek" (only exists in MyCode!)
	threadsDir := filepath.Join(dataDir, "threads")
	if err := os.MkdirAll(threadsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	prefsJSON := `{
		"threads": [
			{"id":"th-claude","provider":"claude","model_id":"claude-sonnet-4-5","session_id":"sess-shared","last_active_unix":1797330000},
			{"id":"th-deepseek","provider":"deepseek","model_id":"deepseek-r1","last_active_unix":1796000000}
		]
	}`
	if err := os.WriteFile(filepath.Join(dataDir, "preferences.json"), []byte(prefsJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	recentTS := now.Add(-1 * time.Hour).Format(time.RFC3339)
	oldTS := now.Add(-10 * 24 * time.Hour).Format(time.RFC3339)

	thClaudeMsgs := `[{"is_user":false,"finished_at":"` + recentTS + `","usage":{"input_tokens":1000,"output_tokens":400,"cached_tokens":3000,"thinking_tokens":200,"cost_usd":0.05}}]`
	if err := os.WriteFile(filepath.Join(threadsDir, "th-claude.json"), []byte(thClaudeMsgs), 0o600); err != nil {
		t.Fatal(err)
	}
	thDeepSeekMsgs := `[{"is_user":false,"finished_at":"` + oldTS + `","usage_steps":[{"model":"deepseek-r1","started_at_unix":` + formatInt64(now.Add(-10*24*time.Hour).Unix()) + `,"input_tokens":2000,"output_tokens":500,"thinking_tokens":300}]}]`
	if err := os.WriteFile(filepath.Join(threadsDir, "th-deepseek.json"), []byte(thDeepSeekMsgs), 0o600); err != nil {
		t.Fatal(err)
	}

	// 2. Write local Claude CLI logs:
	//    - one with sessionId "sess-shared" (MUST be skipped as duplicate of MyCode thread)
	//    - one with sessionId "sess-terminal-only" (MUST be included!)
	claudeDir := filepath.Join(home, ".claude", "projects", "proj-a")
	if err := os.MkdirAll(claudeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cliJSONL := `{"timestamp":"` + recentTS + `","sessionId":"sess-shared","requestId":"req-1","message":{"id":"m1","model":"claude-sonnet-4-5","usage":{"input_tokens":1000,"output_tokens":400,"cache_read_input_tokens":3000}}}` + "\n" +
		`{"timestamp":"` + recentTS + `","sessionId":"sess-terminal-only","requestId":"req-2","message":{"id":"m2","model":"claude-opus-4","usage":{"input_tokens":500,"output_tokens":250,"cache_read_input_tokens":1000}}}` + "\n"
	if err := os.WriteFile(filepath.Join(claudeDir, "sess.jsonl"), []byte(cliJSONL), 0o600); err != nil {
		t.Fatal(err)
	}

	col := NewCollector(CollectorOptions{
		HomeDir: home,
		DataDir: dataDir,
		Now:     func() time.Time { return now },
	})
	res := col.Collect()

	if len(res.Buckets) != 3 {
		t.Fatalf("expected 3 buckets (claude-sonnet hour, claude-opus hour, deepseek day), got %d: %+v", len(res.Buckets), res.Buckets)
	}

	byModel := make(map[string]Bucket, len(res.Buckets))
	for _, b := range res.Buckets {
		byModel[b.Model] = b
	}

	// Verify claude-sonnet-4-5 was NOT double-counted with CLI log!
	sonnet, ok := byModel["claude-sonnet-4-5"]
	if !ok {
		t.Fatalf("missing claude-sonnet-4-5 bucket: %+v", byModel)
	}
	if sonnet.Granularity != GranularityHour || sonnet.InputTokens != 1000 || sonnet.OutputTokens != 400 || sonnet.ThinkingTokens != 200 || sonnet.CacheReadTokens != 3000 || sonnet.Turns != 1 {
		t.Fatalf("unexpected sonnet bucket (double-count?): %+v", sonnet)
	}

	// Verify terminal-only claude-opus-4 WAS included!
	opus, ok := byModel["claude-opus-4"]
	if !ok || opus.Granularity != GranularityHour || opus.InputTokens != 500 || opus.OutputTokens != 250 || opus.CacheReadTokens != 1000 {
		t.Fatalf("expected terminal-only claude-opus-4 bucket, got %+v", opus)
	}

	// Verify >7d deepseek-r1 collapsed into daily bucket!
	ds, ok := byModel["deepseek-r1"]
	if !ok || ds.Granularity != GranularityDay || ds.Agent != "deepseek" || ds.InputTokens != 2000 || ds.OutputTokens != 500 || ds.ThinkingTokens != 300 {
		t.Fatalf("expected >7d daily deepseek-r1 bucket, got %+v", ds)
	}
	if ds.CostUSD <= 0 {
		t.Fatalf("expected auto-estimated USD cost > 0 for deepseek-r1")
	}
}

func TestReporterIdempotentIncrementalPushAnd404Backoff(t *testing.T) {
	home := t.TempDir()
	dataDir := t.TempDir()
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

	claudeDir := filepath.Join(home, ".claude", "projects", "p1")
	if err := os.MkdirAll(claudeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ts := now.Format(time.RFC3339)
	line1 := `{"timestamp":"` + ts + `","sessionId":"s1","requestId":"r1","message":{"id":"m1","model":"claude-sonnet-4","usage":{"input_tokens":800,"output_tokens":200}}}` + "\n"
	logFile := filepath.Join(claudeDir, "s1.jsonl")
	if err := os.WriteFile(logFile, []byte(line1), 0o600); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var received []IngestPayload
	var authHeader string
	statusCode := http.StatusOK

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != IngestPath {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		code := statusCode
		authHeader = r.Header.Get("Authorization")
		mu.Unlock()
		if code != http.StatusOK {
			w.WriteHeader(code)
			return
		}
		var p IngestPayload
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		received = append(received, p)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	rep, err := NewReporter(ReporterConfig{
		RelayURL:      srv.URL,
		Secret:        "mcs_test_token_123",
		ClientVersion: "1.0.5",
		HomeDir:       home,
		DataDir:       dataDir,
		Now:           func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. First sync sends full batch with Bearer mcs_* header.
	if err := rep.SyncNow(context.Background(), true); err != nil {
		t.Fatalf("first sync failed: %v", err)
	}
	mu.Lock()
	if authHeader != "Bearer mcs_test_token_123" {
		t.Fatalf("expected Bearer mcs_test_token_123, got %q", authHeader)
	}
	if len(received) != 1 || len(received[0].Buckets) != 1 {
		t.Fatalf("expected 1 push with 1 bucket, got %+v", received)
	}
	mu.Unlock()

	// 2. Second non-forced sync with unchanged data must NOT send redundant HTTP request!
	if err := rep.SyncNow(context.Background(), false); err != nil {
		t.Fatalf("second sync failed: %v", err)
	}
	mu.Lock()
	if len(received) != 1 {
		t.Fatalf("expected zero redundant pushes when buckets unchanged, got %d pushes", len(received))
	}
	mu.Unlock()

	// 3. Append a new line -> incremental sync pushes the updated bucket!
	line2 := `{"timestamp":"` + ts + `","sessionId":"s1","requestId":"r2","message":{"id":"m2","model":"claude-sonnet-4","usage":{"input_tokens":400,"output_tokens":100}}}` + "\n"
	if err := os.WriteFile(logFile, []byte(line1+line2), 0o600); err != nil {
		t.Fatal(err)
	}
	// Bump mtime explicitly in case filesystem has 1s granularity.
	_ = os.Chtimes(logFile, now.Add(2*time.Second), now.Add(2*time.Second))

	if err := rep.SyncNow(context.Background(), false); err != nil {
		t.Fatalf("incremental sync failed: %v", err)
	}
	mu.Lock()
	if len(received) != 2 || received[1].Buckets[0].InputTokens != 1200 {
		t.Fatalf("expected updated input_tokens=1200 on 2nd push, got %+v", received)
	}
	// 4. Simulate 404 (plugin disabled on server).
	statusCode = http.StatusNotFound
	mu.Unlock()

	if err := rep.SyncNow(context.Background(), true); err == nil {
		t.Fatalf("expected error on 404")
	}
	if st := rep.Status(); st.State != StatePluginDisabled {
		t.Fatalf("expected StatePluginDisabled on 404, got %s", st.State)
	}
}

func formatInt64(v int64) string {
	return strconv.FormatInt(v, 10)
}
