package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mycode/internal/contract/plugin"
)

func newTestRegistryWithOfficialPlugins(t *testing.T, providers ...Provider) *ProviderRegistry {
	t.Helper()
	reg := NewCoreRegistry()
	for _, p := range providers {
		dir := filepath.Join("..", "..", "plugins", "agent-"+string(p))
		raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
		if err != nil {
			t.Fatalf("read official plugin manifest for %s: %v", p, err)
		}
		var mf plugin.Manifest
		if err := json.Unmarshal(raw, &mf); err != nil {
			t.Fatalf("parse official plugin manifest for %s: %v", p, err)
		}
		if mf.Agent == nil {
			t.Fatalf("official plugin %s missing agent spec", p)
		}
		prov, err := NewACPSpecProvider(mf.ID, *mf.Agent, "")
		if err != nil {
			t.Fatalf("NewACPSpecProvider(%s): %v", p, err)
		}
		if err := reg.Register(prov); err != nil {
			t.Fatalf("register %s: %v", p, err)
		}
	}
	return reg
}

func TestMain(m *testing.M) {
	if bin := os.Getenv("MYCODE_TEST_ACP_BINARY"); bin != "" && strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe") == bin {
		want := map[string][]string{
			"copilot": {"--acp"}, "qwen": {"--acp"}, "kiro-cli": {"acp"}, "cline": {"--acp"},
			"omp": {"acp"}, "codebuddy": {"--acp"}, "cursor-agent": {"--disable-auto-update", "acp"},
		}[bin]
		if want == nil || !slices.Equal(os.Args[1:], want) {
			fmt.Fprintln(os.Stderr, "unexpected fixture arguments", os.Args[1:])
			os.Exit(2)
		}
		actual, actualErr := os.Stat(".")
		expected, expectedErr := os.Stat(os.Getenv("MYCODE_TEST_ACP_WORKTREE"))
		if actualErr != nil || expectedErr != nil || !os.SameFile(actual, expected) {
			fmt.Fprintln(os.Stderr, "unexpected fixture worktree", actualErr, expectedErr)
			os.Exit(2)
		}
		if strings.HasPrefix(os.Getenv("MYCODE_TEST_ACP_SCENARIO"), "session_features") {
			runACPSessionFixture()
			os.Exit(0)
		}
		runFixtureACPServer()
	}
	os.Exit(m.Run())
}

func TestACPCLIProviders(t *testing.T) {
	for _, tc := range []struct {
		provider Provider
		bin      string
	}{
		{"ohmypi", "omp"},
		{"codebuddy", "codebuddy"},
		{"cursor", "cursor-agent"},
		{"copilot", "copilot"},
		{"qwen", "qwen"},
		{"kiro", "kiro-cli"},
		{"cline", "cline"},
	} {
		t.Run(string(tc.provider), func(t *testing.T) {
			binDir, worktree := t.TempDir(), t.TempDir()
			installFixtureACPBinary(t, binDir, tc.bin)
			t.Setenv("PATH", binDir)
			t.Setenv("MYCODE_TEST_ACP_BINARY", tc.bin)
			t.Setenv("MYCODE_TEST_ACP_WORKTREE", worktree)
			t.Setenv("MYCODE_TEST_ACP_SCENARIO", "fixture_cli")

			reg := newTestRegistryWithOfficialPlugins(t, tc.provider)
			if status := reg.DetectLocalCLIs(t.Context())[tc.provider]; !status.Installed || status.Binary != tc.bin {
				t.Fatalf("detection for %s = %+v", tc.provider, status)
			}
			runner := NewExecRunnerWithRegistry(reg)
			defer runner.Close()
			for _, turn := range []struct {
				session string
				fork    bool
				want    string
			}{
				{want: "acp-sess-101"},
				{session: "mock-resumed-session", want: "mock-resumed-session"},
				{session: "mock-resumed-session", fork: true, want: "mock-fork"},
			} {
				if turn.fork && tc.provider != "ohmypi" && tc.provider != "codebuddy" {
					continue
				}
				// A cold resume must open the saved session in a fresh subprocess.
				runner.CloseThread("mock-thread")
				events := make(chan Event, 32)
				handle, err := runner.Start(t.Context(), RunRequest{
					Provider: tc.provider, WorktreePath: worktree, ThreadID: "mock-thread",
					SessionID: turn.session, ForkSession: turn.fork, Prompt: "Inspect the sample", Model: "example/mock",
				}, func(e Event) { events <- e })
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(handle.Cancel)
				assertFixtureACPTurn(t, handle, events, turn.want)
			}
		})
	}
}

func TestACPCLIForkFailureKeepsSourceSessionUntouched(t *testing.T) {
	for _, provider := range []Provider{ProviderOhMyPi, ProviderCodeBuddy, "cursor", "copilot", "qwen", "kiro", "cline"} {
		t.Run(string(provider), func(t *testing.T) {
			var methods []string
			call := func(_ context.Context, method string, _ any) (acpMessage, error) {
				methods = append(methods, method)
				return acpMessage{Error: &acpRPCError{Code: -32602, Message: "Synthetic fork rejection"}}, nil
			}
			_, err := startACPSession(t.Context(), call, "mock CLI", t.TempDir(), false, RunRequest{
				Provider: provider, SessionID: "mock-source", ForkSession: true,
			}, &atomic.Bool{})
			if err == nil || !strings.Contains(err.Error(), "Synthetic fork rejection") || len(methods) != 1 {
				t.Fatalf("fork should stop after a rejected fork, got %v via %v", err, methods)
			}
		})
	}
}

func installFixtureACPBinary(t *testing.T, dir, bin string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst, err := os.OpenFile(filepath.Join(dir, bin), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
	if err != nil {
		t.Fatal(err)
	}
	_, copyErr := io.Copy(dst, src)
	closeErr := dst.Close()
	if copyErr != nil || closeErr != nil {
		t.Fatalf("copy fixture CLI: %v, %v", copyErr, closeErr)
	}
}

func assertFixtureACPTurn(t *testing.T, handle *RunHandle, events <-chan Event, wantSession string) {
	t.Helper()
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	var session, reply string
	var thinking, tool, approved bool
	for {
		select {
		case e := <-events:
			switch e.Kind {
			case EventSession:
				session = e.SessionID
			case EventThinking:
				thinking = true
			case EventToolEnd:
				tool = !e.ToolError
			case EventApproval:
				approved = handle.ResolveApproval(e.ApprovalID, ApprovalAllowOnce)
			case EventText:
				reply += e.Text
			case EventError:
				t.Fatal(e.Err)
			case EventDone:
				if session != wantSession || !thinking || !tool || !approved || !strings.Contains(reply, "model=true img=false opt=allow") {
					t.Fatalf("session=%q (want %q), thinking=%v, tool=%v, approved=%v, reply=%q", session, wantSession, thinking, tool, approved, reply)
				}
				select {
				case <-handle.Done():
				case <-timeout.C:
					t.Fatal("fixture cleanup timed out")
				}
				return
			}
		case <-timeout.C:
			t.Fatal("fixture turn timed out")
		}
	}
}

func TestOhMyPiAndCodeBuddyInteractive(t *testing.T) {
	for _, tc := range []struct {
		provider Provider
		command  []string
		mode     PermissionMode
	}{
		{"ohmypi", []string{"omp", "--resume", "mock-session", "--model", "example/mock:high"}, ModeAsk},
		{"codebuddy", []string{"codebuddy", "--resume", "mock-session", "--model", "example/mock", "--effort", "high"}, ModeAsk},
		{"codebuddy", []string{"codebuddy", "--resume", "mock-session", "--model", "example/mock", "--effort", "high", "--permission-mode", "acceptEdits"}, "acceptEdits"},
	} {
		t.Run(string(tc.provider), func(t *testing.T) {
			reg := newTestRegistryWithOfficialPlugins(t, tc.provider)
			spec, err := reg.BuildInteractiveCommand(RunRequest{
				Provider: tc.provider, SessionID: "mock-session", Model: "example/mock", Effort: "high", Mode: tc.mode,
			}, CLIStatus{}, false)
			if err != nil || !slices.Equal(spec.Command, tc.command) {
				t.Fatalf("interactive command = %v, want %v, err = %v", spec.Command, tc.command, err)
			}
			if mode := reg.DefaultPermissionMode(tc.provider); mode != ModeAsk {
				t.Fatalf("default permission = %q, want CLI policy", mode)
			}
		})
	}
}

func TestACPCLIHonorsSelectedModes(t *testing.T) {
	for _, provider := range []Provider{ProviderOhMyPi, ProviderCodeBuddy} {
		t.Run(string(provider), func(t *testing.T) {
			binDir, worktree := t.TempDir(), t.TempDir()
			bin := BinaryName(provider)
			installFixtureACPBinary(t, binDir, bin)
			t.Setenv("PATH", binDir)
			t.Setenv("MYCODE_TEST_ACP_BINARY", bin)
			t.Setenv("MYCODE_TEST_ACP_WORKTREE", worktree)
			t.Setenv("MYCODE_TEST_ACP_SCENARIO", "fixture_cli_modes")

			type turn struct {
				mode PermissionMode
				want string
				cold bool
			}
			turns := []turn{
				{mode: ModeAsk, want: "configured"},
				{mode: ModePlan, want: "plan"},
				{mode: ModePlan, want: "plan"},
				{mode: "default", want: "default"},
				{mode: ModePlan, want: "plan", cold: true},
			}
			if provider == ProviderCodeBuddy {
				turns = append(turns, turn{mode: "accept-edits", want: "acceptEdits"})
			}

			reg := newTestRegistryWithOfficialPlugins(t, provider)
			runner := NewExecRunnerWithRegistry(reg)
			defer runner.Close()
			var sessionID string
			for i, turn := range turns {
				if turn.cold {
					runner.CloseThread("mock-thread")
				}
				events := make(chan Event, 24)
				h, err := runner.Start(t.Context(), RunRequest{
					Provider: provider, WorktreePath: worktree, ThreadID: "mock-thread",
					SessionID: sessionID, Prompt: "Inspect the sample", Mode: turn.mode,
				}, func(e Event) { events <- e })
				if err != nil {
					t.Fatal(err)
				}
				select {
				case <-h.Done():
				case <-time.After(5 * time.Second):
					h.Cancel()
					t.Fatalf("turn %d did not finish", i)
				}
				close(events)
				var reply string
				var reused bool
				for e := range events {
					switch e.Kind {
					case EventSession:
						sessionID = e.SessionID
					case EventText:
						reply += e.Text
					case EventLog:
						reused = reused || strings.Contains(e.Text, "reused warm session")
					case EventError:
						t.Fatalf("turn %d: %s", i, e.Err)
					}
				}
				if reply != turn.want || sessionID != "acp-sess-101" || reused != (i > 0 && !turn.cold) {
					t.Fatalf("turn %d mode=%q session=%q reused=%t, want mode=%q", i, reply, sessionID, reused, turn.want)
				}
			}
		})
	}
}

func TestACPCLIWindowsLaunchers(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows package-manager launchers")
	}
	for _, tc := range []struct {
		provider Provider
		bin      string
		runtime  string
		script   string
	}{
		{"ohmypi", "omp", "bun.exe", "node_modules/@oh-my-pi/pi-coding-agent/dist/cli.js"},
		{"copilot", "copilot", "node.exe", "node_modules/@github/copilot/npm-loader.js"},
		{"qwen", "qwen", "node.exe", "node_modules/@qwen-code/qwen-code/cli-entry.js"},
		{"cline", "cline", "node.exe", "node_modules/cline/bin/cline"},
		{"codebuddy", "codebuddy", "node.exe", "node_modules/@tencent-ai/codebuddy-code/bin/codebuddy"},
	} {
		t.Run(string(tc.provider), func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "fixture & tools")
			script := filepath.Join(dir, filepath.FromSlash(tc.script))
			if err := os.MkdirAll(filepath.Dir(script), 0o700); err != nil {
				t.Fatal(err)
			}
			runtimePath := filepath.Join(dir, tc.runtime)
			for _, path := range []string{script, runtimePath, filepath.Join(dir, tc.bin+".cmd")} {
				if err := os.WriteFile(path, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("PATH", dir)
			t.Setenv("PATHEXT", ".EXE;.CMD")
			t.Setenv("NoDefaultCurrentDirectoryInExePath", "1")
			reg := newTestRegistryWithOfficialPlugins(t, tc.provider)
			spec, err := reg.BuildInteractiveCommand(RunRequest{Provider: tc.provider, SessionID: "mock session"}, CLIStatus{}, true)
			want := []string{runtimePath, script, "--resume", "mock session"}
			if tc.provider == ProviderCline {
				want = []string{runtimePath, script, "--tui", "--id", "mock session"}
			}
			if err != nil || !slices.Equal(spec.Command, want) {
				t.Fatalf("command = %v, want %v, err = %v", spec.Command, want, err)
			}
		})
	}
}

func TestACPProbeModelsWithGroupedChoicesAndBooleanOptions(t *testing.T) {
	var res acpSessionProbeResult
	err := json.Unmarshal([]byte(`{"configOptions":[
		{"id":"model","category":"model","type":"select","currentValue":"example/mock","options":[
			{"group":"fixture","name":"Fixture models","options":[{"value":"example/mock","name":"Mock Model"}]}
		]},
		{"id":"thinking","category":"thought_level","type":"select","currentValue":"low","options":[
			{"value":"low","name":"Low"},{"value":"high","name":"High"}
		]},
		{"id":"fixture-toggle","type":"boolean","currentValue":false}
	]}`), &res)
	if err != nil {
		t.Fatal(err)
	}
	models := extractACPProbeModels(res, "ohmypi")
	if len(models) != 1 || models[0].ID != "example/mock" || models[0].Label != "Mock Model" || models[0].DefaultEffort != "low" || len(models[0].Efforts) != 2 {
		t.Fatalf("probe models = %+v", models)
	}
}

func TestACPProviderTerminals(t *testing.T) {
	for _, tc := range []struct {
		provider Provider
		want     []string
	}{
		{"copilot", []string{"copilot", "--resume", "mock-id", "--model", "mock-model"}},
		{"qwen", []string{"qwen", "--resume", "mock-id", "--model", "mock-model"}},
		{"kiro", []string{"kiro-cli", "chat", "--resume-id", "mock-id", "--model", "mock-model"}},
		{"cline", []string{"cline", "--tui", "--id", "mock-id", "--model", "mock-model"}},
	} {
		reg := newTestRegistryWithOfficialPlugins(t, tc.provider)
		spec, err := reg.BuildInteractiveCommand(RunRequest{Provider: tc.provider, SessionID: "mock-id", Model: "mock-model"}, CLIStatus{}, false)
		if err != nil || !slices.Equal(spec.Command, tc.want) || reg.DefaultPermissionMode(tc.provider) != ModeAsk {
			t.Errorf("%s: %q, %v, mode %s", tc.provider, spec.Command, err, reg.DefaultPermissionMode(tc.provider))
		}
	}
}
