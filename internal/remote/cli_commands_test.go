package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mycode/internal/config"
	"mycode/internal/core"
)

type cliStubBackend struct {
	bus      *core.EventBus
	snapshot core.Snapshot
	threads  map[string]core.Thread
}

func newCLIStubBackend() *cliStubBackend {
	th := core.Thread{
		ID:       "th-1",
		RepoName: "mycode",
		Title:    "Initial task",
		Provider: "claude",
		Status:   "idle",
		Messages: []core.Message{
			{ID: "m-1", Role: "user", Text: "Hello"},
			{ID: "m-2", Role: "assistant", Text: "Ready to help"},
		},
	}
	return &cliStubBackend{
		bus: core.NewEventBus(32),
		snapshot: core.Snapshot{
			Host: core.HostInfo{Name: "TestHost", Version: "1.0.0"},
			Repos: []core.Repo{
				{ID: "repo-1", Name: "mycode", Path: "/tmp/mycode", BaseBranch: "main"},
			},
			Agents: []core.AgentInfo{
				{ID: "claude", Name: "Claude Code", Installed: true, DefaultModel: "sonnet"},
				{ID: "codex", Name: "Codex", Installed: true, DefaultModel: "gpt-5"},
			},
			Threads: []core.Thread{th},
		},
		threads: map[string]core.Thread{th.ID: th},
	}
}

func (b *cliStubBackend) Bus() *core.EventBus                   { return b.bus }
func (b *cliStubBackend) Snapshot() core.Snapshot               { return b.snapshot }
func (b *cliStubBackend) RefreshAllThreadDiffs(context.Context) {}
func (b *cliStubBackend) ListDirectory(string) (core.DirListing, error) {
	return core.DirListing{}, nil
}
func (b *cliStubBackend) RegisterRepo(_ context.Context, p string) (core.Repo, error) {
	return core.Repo{ID: "repo-2", Name: filepath.Base(p), Path: p}, nil
}
func (b *cliStubBackend) UpdateThread(context.Context, string, core.UpdateThreadInput) (core.Thread, error) {
	return core.Thread{}, nil
}
func (b *cliStubBackend) DeleteThread(context.Context, string, bool, bool) error { return nil }
func (b *cliStubBackend) RefreshThreadDiffs(context.Context, string) ([]core.DiffFile, error) {
	return nil, nil
}
func (b *cliStubBackend) ThreadFileDiff(context.Context, string, string) (core.DiffFile, error) {
	return core.DiffFile{}, nil
}
func (b *cliStubBackend) CancelThread(string) error { return nil }
func (b *cliStubBackend) AnswerQuestion(context.Context, string, string, core.AnswerQuestionInput) error {
	return nil
}
func (b *cliStubBackend) ResolveApproval(string, string) (core.Approval, error) {
	return core.Approval{}, nil
}
func (b *cliStubBackend) CommitAndPush(context.Context, string, string) (string, error) {
	return "", nil
}
func (b *cliStubBackend) CreatePR(context.Context, string, string, string) (core.PRResult, error) {
	return core.PRResult{}, nil
}

func (b *cliStubBackend) CreateThread(_ context.Context, in core.CreateThreadInput) (core.Thread, error) {
	th := core.Thread{
		ID:       "th-created",
		RepoName: in.RepoName,
		Title:    in.Prompt,
		Provider: in.Provider,
		Status:   "idle",
		Messages: []core.Message{
			{ID: "m-u", Role: "user", Text: in.Prompt},
			{ID: "m-a", Role: "assistant", Text: "Answered by " + in.Provider},
		},
	}
	b.threads[th.ID] = th
	b.snapshot.Threads = append(b.snapshot.Threads, th)
	return th, nil
}

func (b *cliStubBackend) ThreadByID(id string) (core.Thread, error) {
	th, ok := b.threads[id]
	if !ok {
		return core.Thread{}, core.ErrThreadNotFound
	}
	return th, nil
}

func (b *cliStubBackend) SendMessage(_ context.Context, threadID string, in core.SendMessageInput) (core.Message, error) {
	th, ok := b.threads[threadID]
	if !ok {
		return core.Message{}, core.ErrThreadNotFound
	}
	msg := core.Message{ID: "m-reply", Role: "assistant", Text: "Follow-up ack: " + in.Text}
	th.Messages = append(th.Messages, core.Message{ID: "m-user", Role: "user", Text: in.Text}, msg)
	b.threads[threadID] = th
	return msg, nil
}

func TestHeadlessCLISubcommandsEndToEnd(t *testing.T) {
	auth, err := NewAuthStore("")
	if err != nil {
		t.Fatal(err)
	}
	code := auth.CreatePairingCode(0)
	_, token, err := auth.ExchangePairingCode(code, "CLI-Test")
	if err != nil {
		t.Fatal(err)
	}

	stub := newCLIStubBackend()
	srv := NewServer(stub, auth)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	// Configure a saved named device under isolated MYCODE_HOME.
	home := t.TempDir()
	t.Setenv(config.EnvHome, home)
	devList, _ := json.Marshal([]SavedCLIDevice{{Name: "studio", URL: ts.URL, Token: token}})
	if err := os.WriteFile(filepath.Join(home, "cli-devices.json"), devList, 0o600); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()

	// 1. threads --json --device studio
	var out, errOut bytes.Buffer
	if err := runThreadsCLIWithIO(ctx, []string{"--json", "--device", "studio"}, &out, &errOut); err != nil {
		t.Fatalf("threads cli: %v", err)
	}
	if !strings.Contains(out.String(), `"th-1"`) {
		t.Fatalf("threads output missing th-1: %s", out.String())
	}

	// 2. devices --json
	out.Reset()
	if err := runDevicesCLIWithIO(ctx, []string{"--json", "--device", "studio"}, &out, &errOut); err != nil {
		t.Fatalf("devices cli: %v", err)
	}
	if !strings.Contains(out.String(), `"CLI-Test"`) {
		t.Fatalf("devices output missing CLI-Test: %s", out.String())
	}

	// 3. peers --json
	out.Reset()
	if err := runPeersCLIWithIO(ctx, []string{"--json", "--device", "studio"}, &out, &errOut); err != nil {
		t.Fatalf("peers cli: %v", err)
	}
	if !strings.Contains(out.String(), `"codex"`) {
		t.Fatalf("peers output missing codex: %s", out.String())
	}

	// 4. run --device studio --project mycode --agent codex --wait "ship it"
	out.Reset()
	if err := runRunCLIWithIO(ctx, []string{"--device", "studio", "--project", "mycode", "--agent", "codex", "--wait", "ship", "it"}, &out, &errOut); err != nil {
		t.Fatalf("run cli: %v", err)
	}
	if !strings.Contains(out.String(), "Answered by codex") {
		t.Fatalf("run output missing answer: %s", out.String())
	}

	// 5. say --device studio --wait th-1 "follow up"
	out.Reset()
	if err := runSayCLIWithIO(ctx, []string{"--device", "studio", "--wait", "th-1", "follow", "up"}, &out, &errOut); err != nil {
		t.Fatalf("say cli: %v", err)
	}
	if !strings.Contains(out.String(), "Follow-up ack: follow up") {
		t.Fatalf("say output missing follow-up ack: %s", out.String())
	}

	// 6. ask --device studio codex "review patch"
	out.Reset()
	if err := runAskCLIWithIO(ctx, []string{"--device", "studio", "codex", "review", "patch"}, &out, &errOut); err != nil {
		t.Fatalf("ask cli: %v", err)
	}
	if !strings.Contains(out.String(), "Answered by codex") {
		t.Fatalf("ask output missing answer: %s", out.String())
	}

	// 7. mcp stdio over live HTTP server
	out.Reset()
	mcpIn := strings.NewReader(
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}` + "\n" +
			`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_projects","arguments":{}}}` + "\n",
	)
	if err := runMCPCLIWithIO(ctx, []string{"--device", "studio", "--with-peers"}, "v1.0", mcpIn, &out, &errOut); err != nil {
		t.Fatalf("mcp cli: %v", err)
	}
	if !strings.Contains(out.String(), "mycode") || !strings.Contains(out.String(), "2025-06-18") {
		t.Fatalf("unexpected mcp stdio output: %s", out.String())
	}
}
