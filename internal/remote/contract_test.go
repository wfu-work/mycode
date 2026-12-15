package remote

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mycode/internal/core"
)

type contractGitBackend struct {
	WorkspaceBackend
	lastCommitThread  string
	lastCommitMessage string
	lastPRThread      string
	lastPRTitle       string
	lastPRBody        string
}

func (b *contractGitBackend) ThreadFileDiff(_ context.Context, _ string, file string) (core.DiffFile, error) {
	lines := make([]core.DiffLine, 10)
	for i := range lines {
		lines[i] = core.DiffLine{Kind: "addition", LineNumber: i + 1, Text: "line"}
	}
	return core.DiffFile{
		ID:         "d-big",
		Name:       "big.go",
		Path:       file,
		ChangeKind: "A",
		Added:      10,
		Lines:      lines,
		TotalLines: 10,
	}, nil
}

func (b *contractGitBackend) CommitAndPush(_ context.Context, threadID, message string) (string, error) {
	b.lastCommitThread = threadID
	b.lastCommitMessage = message
	return "[main abc1234] " + message, nil
}

func (b *contractGitBackend) CreatePR(_ context.Context, threadID, title, body string) (core.PRResult, error) {
	b.lastPRThread = threadID
	b.lastPRTitle = title
	b.lastPRBody = body
	return core.PRResult{
		Number: "42",
		URL:    "https://github.com/wfu-work/mycode/pull/42",
	}, nil
}

// TestAPIv1WireContract locks the canonical /api/v1/* JSON wire shapes consumed
// by mycode-server's lightweight workspace UI and mycode-app (iOS & Android).
func TestAPIv1WireContract(t *testing.T) {
	tmp := t.TempDir()
	eng, err := core.NewEngine(core.Options{
		PrefsPath: filepath.Join(tmp, "prefs.json"),
		HostName:  "Contract Host",
		Version:   "v1.0.0",
		HookPort:  "0",
		Runner:    stubRunner{},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	backend := &contractGitBackend{WorkspaceBackend: eng}
	auth, err := NewAuthStore(filepath.Join(tmp, "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	code := auth.CreatePairingCode(5 * time.Minute)
	ts := httptest.NewServer(NewServer(backend, auth))
	defer ts.Close()

	// 1. Pair contract
	pairResp, err := http.Post(ts.URL+"/api/v1/pair", "application/json",
		strings.NewReader(`{"code":"`+code+`","device_name":"Contract Mobile"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer pairResp.Body.Close()
	if pairResp.StatusCode != http.StatusOK {
		t.Fatalf("pair status = %d", pairResp.StatusCode)
	}
	var pairPayload map[string]any
	if err := json.NewDecoder(pairResp.Body).Decode(&pairPayload); err != nil {
		t.Fatal(err)
	}
	token, _ := pairPayload["token"].(string)
	if token == "" || pairPayload["device_id"] == "" {
		t.Fatalf("pair contract missing token/device_id: %#v", pairPayload)
	}

	doJSON := func(method, path, body string) (int, map[string]any) {
		t.Helper()
		var reader *strings.Reader
		if body != "" {
			reader = strings.NewReader(body)
		} else {
			reader = strings.NewReader("")
		}
		req, err := http.NewRequest(method, ts.URL+path, reader)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("%s %s invalid json: %v", method, path, err)
		}
		return resp.StatusCode, out
	}

	// 2. Snapshot top-level contract keys
	status, snap := doJSON(http.MethodGet, "/api/v1/snapshot", "")
	if status != http.StatusOK {
		t.Fatalf("snapshot status = %d", status)
	}
	for _, key := range []string{"host", "repos", "threads", "approvals", "agents", "event_seq"} {
		if _, ok := snap[key]; !ok {
			t.Fatalf("snapshot missing canonical key %q: %#v", key, snap)
		}
	}
	hostObj, _ := snap["host"].(map[string]any)
	for _, hkey := range []string{"id", "name", "online", "version"} {
		if _, ok := hostObj[hkey]; !ok {
			t.Fatalf("snapshot.host missing canonical key %q: %#v", hkey, hostObj)
		}
	}

	// 3. Git Commit & Push contract
	status, commitOut := doJSON(http.MethodPost, "/api/v1/threads/th-contract/git/commit", `{"message":"feat: ship contract test"}`)
	if status != http.StatusOK {
		t.Fatalf("git/commit status = %d body=%#v", status, commitOut)
	}
	if ok, _ := commitOut["ok"].(bool); !ok {
		t.Fatalf("git/commit ok != true: %#v", commitOut)
	}
	if out, _ := commitOut["output"].(string); !strings.Contains(out, "feat: ship contract test") {
		t.Fatalf("git/commit unexpected output: %#v", commitOut)
	}
	if backend.lastCommitThread != "th-contract" || backend.lastCommitMessage != "feat: ship contract test" {
		t.Fatalf("git/commit args mismatch: thread=%q msg=%q", backend.lastCommitThread, backend.lastCommitMessage)
	}

	// 4. Git Create PR contract
	status, prOut := doJSON(http.MethodPost, "/api/v1/threads/th-contract/git/pr", `{"title":"Add contract test","body":"Locks /api/v1 wire schema"}`)
	if status != http.StatusCreated {
		t.Fatalf("git/pr status = %d want 201 body=%#v", status, prOut)
	}
	if prOut["number"] != "42" || prOut["url"] != "https://github.com/wfu-work/mycode/pull/42" {
		t.Fatalf("git/pr unexpected body: %#v", prOut)
	}
	if backend.lastPRThread != "th-contract" || backend.lastPRTitle != "Add contract test" || backend.lastPRBody != "Locks /api/v1 wire schema" {
		t.Fatalf("git/pr args mismatch: %q %q %q", backend.lastPRThread, backend.lastPRTitle, backend.lastPRBody)
	}

	// 5. Push token registration contract
	status, pushOut := doJSON(http.MethodPost, "/api/v1/devices/push-tokens", `{"apns_device_token":"aabbccdd","live_activity_push_token":"11223344"}`)
	if status != http.StatusOK {
		t.Fatalf("push-tokens status = %d body=%#v", status, pushOut)
	}
	if ok, _ := pushOut["ok"].(bool); !ok {
		t.Fatalf("push-tokens ok != true: %#v", pushOut)
	}

	// 6. Paginated single-file diff contract (?file=...&offset=...&limit=...)
	status, diffPage := doJSON(http.MethodGet, "/api/v1/threads/th-contract/diff?file=pkg/big.go&offset=2&limit=3", "")
	if status != http.StatusOK {
		t.Fatalf("paged diff status = %d body=%#v", status, diffPage)
	}
	rawLines, _ := diffPage["lines"].([]any)
	if len(rawLines) != 3 {
		t.Fatalf("expected 3 paged diff lines, got %d (%#v)", len(rawLines), diffPage)
	}
	if trunc, _ := diffPage["truncated"].(bool); !trunc {
		t.Fatalf("expected truncated=true for partial diff page, got %#v", diffPage)
	}
	if total, _ := diffPage["total_lines"].(float64); int(total) != 10 {
		t.Fatalf("expected total_lines=10, got %#v", diffPage["total_lines"])
	}
}
