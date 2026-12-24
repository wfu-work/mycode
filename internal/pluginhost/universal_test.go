package pluginhost

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/contract/plugin"
	"mycode/internal/pluginhost/signing"
)

// Exercise the released agent via the real supervisor, SDK, SQLite KV and
// credential store. Neither the operator's CLI nor an external API is used.
func TestUniversalSidecar(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the official sidecar")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	dir := filepath.Join("..", "..", "plugins", "agent-universal")
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var mf plugin.Manifest
	if err = json.Unmarshal(raw, &mf); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		mf.Entrypoint += ".exe"
	}
	bin := filepath.Join(t.TempDir(), mf.Entrypoint)
	build := exec.CommandContext(ctx, "go", "build", "-o", bin, ".")
	build.Dir = dir
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOPROXY=off")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v", output, err)
	}
	data, err := os.ReadFile(bin)
	if err != nil {
		t.Fatal(err)
	}
	svg, err := os.ReadFile(filepath.Join(dir, "brand.svg"))
	if err != nil {
		t.Fatal(err)
	}
	files := []signing.PackageFile{{Name: mf.Entrypoint, Data: data, Mode: 0755}, {Name: "brand.svg", Data: svg, Mode: 0644}}
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = signing.SignPackage(&mf, files, priv); err != nil {
		t.Fatal(err)
	}
	pkg, _, err := signing.BuildArchiveBytes(mf, files)
	if err != nil {
		t.Fatal(err)
	}
	catalog := t.TempDir()
	if err := os.WriteFile(filepath.Join(catalog, mf.ID+".mcpkg"), pkg, 0600); err != nil {
		t.Fatal(err)
	}
	mgr, err := NewManager(ctx, ManagerConfig{DataDir: t.TempDir(), CatalogDirs: []string{catalog}, Role: plugin.RoleDesktop, TrustedKeys: []ed25519.PublicKey{pub}, RequireSignature: true})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close(ctx)
	reg := agent.NewProviderRegistry()
	mgr.BindProviderRegistry(reg)
	if installed, err := mgr.EnsureBundledPlugin(ctx, mf.ID); err != nil || !installed {
		t.Fatalf("bundled installation %v, %v", installed, err)
	}
	for _, bad := range []string{"https://key@host.example/v1", "https://api.example/v1?key=hidden", "http://api.example/v1"} {
		if err = mgr.UpdateConfig(ctx, mf.ID, map[string]any{"base_url_2": bad}); err != plugin.ErrInvalidInput {
			t.Fatal("unsafe URL accepted")
		}
	}
	var requests atomic.Int32
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer synthetic" {
			t.Error("key missing")
			w.WriteHeader(401)
			return
		}
		if r.URL.Path == "/v1/models" {
			fmt.Fprint(w, `{"data":[{"id":"alpha"},{"id":"beta"},{"id":"some-embedding"}]}`)
			return
		}
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("path %q", r.URL.Path)
			w.WriteHeader(404)
			return
		}
		var p struct {
			Model    string
			Messages []struct {
				Role    string
				Content string
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			t.Error(err)
			return
		}
		n := requests.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			if p.Model != "alpha" {
				t.Errorf("first model = %s", p.Model)
			}
			fmt.Fprintln(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"w1","function":{"name":"write_file","arguments":"{\"path\":\"demo.txt\",\"content\":\"OK\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":7,"completion_tokens":2}}`)
		} else {
			if n == 2 && p.Messages[len(p.Messages)-1].Role != "tool" {
				t.Error("missing tool result")
			}
			if n == 3 && (p.Model != "beta" || len(p.Messages) < 6 || p.Messages[1].Content != "test") {
				t.Errorf("session not resumed: %+v", p)
			}
			fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"done"},"finish_reason":"stop"}],"usage":{"prompt_tokens":7,"completion_tokens":2}}`)
		}
		fmt.Fprint(w, "\n"+"data: [DONE]\n\n")
	}))
	defer gw.Close()
	cfg := map[string]any{"base_url": gw.URL + "/v1", "api_key": "synthetic", "api_key_2": "second"}
	if err = mgr.UpdateConfig(ctx, mf.ID, cfg); err != nil {
		t.Fatal(err)
	}
	pl, err := mgr.Get(ctx, mf.ID)
	if err != nil {
		t.Fatal(err)
	}
	if pl.ConfigPlain["api_key"] != nil || pl.ConfigPlain["api_key_2"] != nil || strings.Contains(pl.EncryptedSecrets, "synthetic") {
		t.Fatal("plaintext credentials")
	}
	p, ok := reg.Get("universal")
	if !ok {
		t.Fatal("not registered")
	}
	cli, err := p.DetectCLI(ctx, nil)
	if err != nil || !cli.Installed || cli.Path != "" {
		t.Fatalf("CLI %+v, %v", cli, err)
	}
	models, err := p.FetchModels(ctx, cli, "")
	if err != nil || len(models) != 2 {
		t.Fatalf("models %+v: %v", models, err)
	}
	commands, err := p.ListSlashCommands(ctx, cli, "", "")
	if err != nil || len(commands) < 4 {
		t.Fatalf("commands: %v %v", commands, err)
	}
	runner := agent.NewExecRunnerWithRegistry(reg)
	defer runner.Close()
	work := t.TempDir()
	req := agent.RunRequest{Provider: "universal", Prompt: "test", ThreadID: "thread", WorktreePath: work, Mode: agent.ModeAsk}
	for i, m := range models {
		req.Model = m.ID
		events := make(chan agent.Event, 64)
		handle, err := runner.Start(ctx, req, func(e agent.Event) { events <- e })
		if err != nil {
			t.Fatal(err)
		}
		gotText, gotApproval, usage, done := "", false, 0, false
		for !done {
			select {
			case <-ctx.Done():
				t.Fatal("timed out")
			case e := <-events:
				switch e.Kind {
				case agent.EventApproval:
					gotApproval = handle.ResolveApproval(e.ApprovalID, agent.ApprovalAllowOnce)
				case agent.EventText:
					gotText += e.Text
				case agent.EventUsage:
					usage = e.Usage.TotalTokens
				case agent.EventSession:
					req.SessionID = e.SessionID
				case agent.EventError:
					t.Fatal(e.Err)
				case agent.EventDone:
					done = true
				}
			}
		}
		<-handle.Done()
		if gotText != "done" || gotApproval != (i == 0) || usage != 9*(2-i) || req.SessionID == "" {
			t.Fatalf("turn %d = %s, approval %v, usage %d, session %s", i, gotText, gotApproval, usage, req.SessionID)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(work, "demo.txt")); string(b) != "OK" {
		t.Fatal("file not created")
	}
	if err = mgr.UpdateConfig(ctx, mf.ID, map[string]any{"base_url": gw.URL + "/other", "api_key": ""}); err != nil {
		t.Fatal(err)
	}
	pl, _ = mgr.Get(ctx, mf.ID)
	if mgr.runtimeConfig(*pl)["api_key"] != nil {
		t.Fatal("old key followed URL change")
	}
}
