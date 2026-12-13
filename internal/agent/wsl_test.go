package agent

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const mockWSL = `C:\Windows\System32\wsl.exe`

const mockWSLProbe = "shell startup output\nmycode-wsl\x00Mock Linux\x00/usr/bin:/home/mock/nvm/bin\x00/home/mock\x00codex\x00/home/mock/nvm/bin/codex\x00claude\x00/home/mock/.local/bin/claude\x00opencode\x00/home/mock/.local/bin/opencode\x00dsh\x00/home/mock/.local/bin/dsh\x00\x00"

func TestDetectCLIsFallsBackToWSL(t *testing.T) {
	for _, nativeCodex := range []bool{false, true} {
		status := detectCLIs(func(bin string) (string, error) {
			if bin == "codex" && nativeCodex {
				return `C:\mock\codex.exe`, nil
			}
			return "", errors.New("not installed")
		}, func() map[Provider]CLIStatus {
			return parseWSLCLIs(mockWSL, mockWSLProbe)
		})
		claude := status[ProviderClaude]
		if !claude.Installed || !claude.InWSL() || claude.Path != "/home/mock/.local/bin/claude" {
			t.Fatalf("Claude = %+v", claude)
		}
		codex := status[ProviderCodex]
		if !codex.Installed || codex.InWSL() == nativeCodex {
			t.Fatalf("Codex = %+v, native installed = %t", codex, nativeCodex)
		}
		if status[ProviderAntigravity].Installed {
			t.Fatal("WSL discovery enabled a missing provider")
		}
		if st := status[ProviderOpenCode]; !st.Installed || !st.InWSL() || st.Path != "/home/mock/.local/bin/opencode" {
			t.Fatalf("OpenCode = %+v", st)
		}
	}
}

func TestParseWSLCLIsIgnoresShellAliasesAndIncompleteOutput(t *testing.T) {
	for _, output := range []string{
		"WSL has no default distribution",
		"mycode-wsl\x00Mock Linux\x00/usr/bin\x00/home/mock\x00codex\x00/usr/bin/codex",
		"mycode-wsl\x00Mock Linux\x00/usr/bin\x00/home/mock\x00codex\x00codex is an alias\x00claude\x00claude\x00\x00",
	} {
		if got := parseWSLCLIs(mockWSL, output); len(got) != 0 {
			t.Fatalf("accepted invalid discovery output %q: %v", output, got)
		}
	}
}

func TestWSLDiscoveryIncludesEveryProvider(t *testing.T) {
	providers := []Provider{
		ProviderClaude, ProviderCodex, ProviderAntigravity, ProviderOpenCode, ProviderHermes,
		ProviderZCode, ProviderPi, ProviderGrok, ProviderMiMoCode, ProviderKimi,
		ProviderDSH, ProviderDroid, ProviderOhMyPi, ProviderCodeBuddy, "cursor",
		"copilot", "qwen", "kiro", "cline",
	}
	output := "mycode-wsl\x00Mock Linux\x00/usr/bin\x00/home/mock\x00"
	for _, p := range providers {
		bin := BinaryName(p)
		output += bin + "\x00/usr/bin/" + bin + "\x00"
	}
	statuses := parseWSLCLIs(mockWSL, output+"\x00")
	for _, p := range providers {
		status := statuses[p]
		if !status.InWSL() || !status.Installed || status.Path != "/usr/bin/"+BinaryName(p) {
			t.Errorf("WSL %s status = %+v", p, status)
			continue
		}
		spec, err := status.BuildInteractiveCommand(RunRequest{Provider: p, WorktreePath: `C:\mock repo`})
		if err != nil || len(spec.Command) < 9 || spec.Command[0] != mockWSL || spec.Command[8] != status.Path {
			t.Fatalf("%s interactive command = %q, %v", p, spec.Command, err)
		}
		if slices.Contains(spec.Command[9:], `C:\mock repo`) {
			t.Fatalf("%s passed a Windows path to the Linux CLI: %q", p, spec.Command)
		}
	}
}

func TestWSLInteractiveCommand(t *testing.T) {
	status := parseWSLCLIs(mockWSL, mockWSLProbe)
	for _, p := range []Provider{ProviderCodex, ProviderClaude} {
		t.Run(string(p), func(t *testing.T) {
			req := RunRequest{Provider: p, WorktreePath: `\\wsl.localhost\Mock Linux\home\mock\my project`, SessionID: "mock-session"}
			spec, err := status[p].BuildInteractiveCommand(req)
			if err != nil {
				t.Fatal(err)
			}
			prefix := []string{mockWSL, "--distribution", "Mock Linux", "--cd", "/home/mock/my project", "--exec", "/usr/bin/env", "PATH=/usr/bin:/home/mock/nvm/bin", status[p].Path}
			if len(spec.Command) <= len(prefix) || !reflect.DeepEqual(spec.Command[:len(prefix)], prefix) {
				t.Fatalf("command = %q, want prefix %q", spec.Command, prefix)
			}
			args := spec.Command[len(prefix):]
			if !slices.Contains(args, "mock-session") || slices.Contains(args, req.WorktreePath) || !strings.Contains(spec.Display, string(p)) {
				t.Fatalf("command = %q, display = %q", spec.Command, spec.Display)
			}
		})
	}
}

func TestWSLRunRequestUsesLinuxPaths(t *testing.T) {
	status := parseWSLCLIs(mockWSL, mockWSLProbe)[ProviderCodex]
	const worktree = `\\wsl$\Mock Linux\home\mock\sample repo`
	const attachment = worktree + `\sample image.png`
	req := RunRequest{
		Provider: ProviderCodex, WorktreePath: worktree,
		Images: []string{attachment}, AddDirs: []string{worktree + `\other`},
		Prompt: "Inspect the example.\n\n[Attached image: " + attachment + "]",
	}
	linux, err := status.wsl.linuxRequest(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	const linuxRepo = "/home/mock/sample repo"
	if linux.WorktreePath != linuxRepo || linux.Images[0] != linuxRepo+"/sample image.png" || linux.AddDirs[0] != linuxRepo+"/other" || !strings.Contains(linux.Prompt, "[Attached image: "+linux.Images[0]+"]") {
		t.Fatalf("Linux request = %+v", linux)
	}
	if req.Images[0] != attachment {
		t.Fatalf("request mutated: %+v", req)
	}
	if _, err := status.wsl.workDir(`\\wsl.localhost\Other Linux\home\sample`); err == nil {
		t.Fatal("accepted a worktree in a different distribution")
	}
}

func TestWSLProbeLoadsUserShellPATH(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the synthetic WSL launcher is a POSIX script")
	}
	root := t.TempDir()
	launcher := writeWSLTestScript(t, filepath.Join(root, "wsl"), `shift 3; exec "$@"`)
	shell := writeWSLTestScript(t, filepath.Join(root, "shell"), `export PATH="$MOCK_WSL_BIN:/usr/bin:/bin"; exec /bin/sh -c "$2"`)
	bin := writeWSLTestScript(t, filepath.Join(root, "codex"), `exit 0`)
	writeWSLTestScript(t, filepath.Join(root, "node"), `exit 0`)
	zcode := filepath.Join(root, "zcode.cjs")
	if err := os.WriteFile(zcode, []byte("// mock ZCode script\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MOCK_WSL_BIN", root)
	t.Setenv("WSL_DISTRO_NAME", "Mock Linux")
	t.Setenv("SHELL", shell)
	t.Setenv("HOME", root)
	statuses := probeWSLCLIs(t.Context(), launcher)
	status := statuses[ProviderCodex]
	if status.Path != bin || status.wsl == nil || !strings.HasPrefix(status.wsl.pathEnv, root+":") {
		t.Fatalf("Codex = %+v", status)
	}
	spec, err := statuses[ProviderZCode].BuildInteractiveCommand(RunRequest{Provider: ProviderZCode})
	if err != nil || len(spec.Command) < 10 || spec.Command[8] != "node" || spec.Command[9] != zcode {
		t.Fatalf("ZCode command = %q, %v", spec.Command, err)
	}
}

func TestWSLWindowsPathsUseDistroMounts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the synthetic WSL launcher is a POSIX script")
	}
	root := t.TempDir()
	launcher := writeWSLTestScript(t, filepath.Join(root, "wsl"), `shift 5; exec "$@"`)
	writeWSLTestScript(t, filepath.Join(root, "wslpath"), `
[ "$1 $2" = '-a -u' ] || exit 1
case "$3" in
  'C:\mock repo') printf '%s\n' '/vol/c/mock repo' ;;
  'D:\image.png') printf '%s\n' '/vol/d/image.png' ;;
  *) exit 1 ;;
esac`)
	wsl := wslCLI{launcher: launcher, distro: "Mock Linux", pathEnv: root + ":/usr/bin:/bin"}
	got, err := wsl.linuxPaths(t.Context(), []string{`C:\mock repo`, `/home/mock/other`, `D:\image.png`})
	want := []string{"/vol/c/mock repo", "/home/mock/other", "/vol/d/image.png"}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("paths = %q, %v, want %q", got, err, want)
	}
	pi, err := wsl.linuxRequest(t.Context(), RunRequest{Provider: ProviderPi, WorktreePath: `C:\mock repo`, Images: []string{`D:\image.png`}})
	if err != nil || !slices.Equal(pi.Images, []string{`D:\image.png`}) {
		t.Fatalf("Pi request = %+v, %v", pi, err)
	}
}

func TestWSLACPFileLinkAndEnvironment(t *testing.T) {
	file := filepath.Join(t.TempDir(), "mock file.txt")
	if err := os.WriteFile(file, []byte("sample"), 0o600); err != nil {
		t.Fatal(err)
	}
	cli := parseWSLCLIs(mockWSL, mockWSLProbe)[ProviderOpenCode]
	req := RunRequest{
		Provider: ProviderOpenCode, Files: []string{file}, Mode: ModeOpenCodeAllowAll,
		wsl: &wslRun{cli: cli.wsl, files: []string{"/home/mock/mock file.txt"}},
	}
	blocks := acpPromptBlocks(req)
	if len(blocks) != 2 || blocks[1]["uri"] != "file:///home/mock/mock%20file.txt" {
		t.Fatalf("ACP prompt blocks = %v", blocks)
	}
	t.Setenv("WSLENV", "MOCK_HOME/p:OPENCODE_PERMISSION/u")
	cmd, err := newCLIProcess(req, cli.Path, []string{"acp"}, buildOpenCodeACPEnv(req))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(cmd.Env, "WSLENV=MOCK_HOME/p:MYCODE_HOOK_URL:MYCODE_THREAD_ID:OPENCODE_PERMISSION") || !slices.Contains(cmd.Env, "OPENCODE_PERMISSION="+openCodeAllowAllPermission) {
		t.Fatal("CLI launch did not forward the OpenCode settings to WSL")
	}
}

func TestWSLZCodeImageReadsHostAndSendsLinuxPath(t *testing.T) {
	file := filepath.Join(t.TempDir(), "mock.png")
	if err := os.WriteFile(file, []byte("mock-image"), 0o600); err != nil {
		t.Fatal(err)
	}
	const guest = "/home/mock/mock.png"
	blocks, attachments := buildZCodeMultimodalPayload(RunRequest{
		Images: []string{file}, wsl: &wslRun{images: []string{guest}},
	})
	if len(blocks) != 2 || len(attachments) != 1 || blocks[1]["path"] != guest || attachments[0]["path"] != guest || attachments[0]["data"] != "bW9jay1pbWFnZQ==" {
		t.Fatalf("ZCode payload = %v, %v", blocks, attachments)
	}
}

func TestWSLStreamsAgentTurn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the synthetic WSL launcher is a POSIX script")
	}
	worktree := t.TempDir()
	t.Setenv("MOCK_WSL_WORKTREE", worktree)
	launcher := writeWSLTestScript(t, filepath.Join(worktree, "wsl"), `
[ "$1" = --distribution ] && [ "$2" = 'Mock Linux' ] && [ "$3" = --cd ] && [ "$4" = "$MOCK_WSL_WORKTREE" ] && [ "$5" = --exec ] || exit 1
shift 5
exec "$@"`)
	for _, fixture := range []struct {
		provider Provider
		script   string
	}{
		{ProviderCodex, `
[ "$1 $2" = 'app-server --stdio' ] || exit 1
IFS= read -r initialize && printf '%s\n' '{"id":1,"result":{}}'
IFS= read -r initialized && IFS= read -r thread
case "$thread" in *'"cwd":"'"$MOCK_WSL_WORKTREE"'"'*) ;; *) exit 1 ;; esac
printf '%s\n' '{"id":2,"result":{"thread":{"id":"mock-session"}}}'
IFS= read -r skills
case "$skills" in *'"method":"skills/list"'*'"cwds":["'"$MOCK_WSL_WORKTREE"'"]'*) ;; *) exit 1 ;; esac
printf '%s\n' '{"id":3,"result":{"data":[]}}'
IFS= read -r turn
case "$turn" in *'"text":"Mock prompt"'*) ;; *) exit 1 ;; esac
printf '%s\n' '{"id":4,"result":{"turn":{"id":"mock-turn"}}}' '{"method":"turn/completed","params":{"turn":{"id":"mock-turn","status":"completed"}}}'
IFS= read -r unused || :`},
		{ProviderClaude, `
[ "$1 $2 $3" = '-p --input-format stream-json' ] || exit 1
IFS= read -r user
case "$user" in *'Mock prompt'*) ;; *) exit 1 ;; esac
printf '%s\n' '{"type":"result","subtype":"success","session_id":"mock-session","result":"Mock result"}'`},
		{ProviderOpenCode, `
[ "$1" = acp ] || exit 1
IFS= read -r initialize && printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}'
IFS= read -r session
case "$session" in *'"cwd":"'"$MOCK_WSL_WORKTREE"'"'*) ;; *) exit 1 ;; esac
printf '%s\n' '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"mock-session"}}'
IFS= read -r mode
case "$mode" in *'"method":"session/set_mode"'*) ;; *) exit 1 ;; esac
printf '%s\n' '{"jsonrpc":"2.0","id":3,"result":{}}'
IFS= read -r prompt
case "$prompt" in *'Mock prompt'*) ;; *) exit 1 ;; esac
printf '%s\n' '{"jsonrpc":"2.0","id":4,"result":{"stopReason":"end_turn"}}'
IFS= read -r unused || :`},
	} {
		t.Run(string(fixture.provider), func(t *testing.T) {
			cli := CLIStatus{Provider: fixture.provider, Installed: true,
				Path: writeWSLTestScript(t, filepath.Join(worktree, string(fixture.provider)), fixture.script),
				wsl:  &wslCLI{launcher: launcher, distro: "Mock Linux", pathEnv: "/usr/bin:/bin"},
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var complete, session atomic.Bool
			runner := NewExecRunner()
			defer runner.Close()
			handle, err := runner.startCLI(ctx, cli, RunRequest{Provider: fixture.provider, WorktreePath: worktree, Prompt: "Mock prompt"}, func(event Event) {
				switch event.Kind {
				case EventError:
					t.Errorf("agent turn failed: %s", event.Err)
				case EventTurnCompleted:
					complete.Store(true)
				case EventSession:
					if event.SessionID == "mock-session" {
						session.Store(true)
					}
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			<-handle.Done()
			if !complete.Load() || !session.Load() {
				t.Fatalf("turn complete = %t, session detected = %t", complete.Load(), session.Load())
			}
		})
	}
}

func TestWSLRunnerDispatchesEveryProvider(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the synthetic WSL launcher is a POSIX script")
	}
	workspace := t.TempDir()
	launcher := writeWSLTestScript(t, filepath.Join(workspace, "wsl"), `
shift 5
printf '%s\n' "$@" > "$MOCK_WSL_CAPTURE"
IFS= read -r unused || :`)
	for _, tc := range []struct {
		provider Provider
		args     []string
	}{
		{ProviderClaude, []string{"-p", "--input-format", "stream-json"}},
		{ProviderCodex, []string{"app-server", "--stdio"}},
		{ProviderAntigravity, []string{"acp"}},
		{ProviderOpenCode, []string{"acp"}},
		{ProviderHermes, []string{"acp", "--accept-hooks"}},
		{ProviderZCode, []string{"app-server", "--stdio"}},
		{ProviderPi, []string{"--mode", "rpc"}},
		{ProviderGrok, []string{"--no-auto-update", "agent", "stdio"}},
		{ProviderMiMoCode, []string{"acp"}},
		{ProviderKimi, []string{"acp"}},
		{ProviderDSH, []string{"--profile", "acp"}},
		{ProviderDroid, []string{"exec", "--output-format", "acp"}},
		{ProviderOhMyPi, []string{"acp"}},
		{ProviderCodeBuddy, []string{"--acp"}},
		{"copilot", []string{"--acp"}},
		{"qwen", []string{"--acp"}},
		{"kiro", []string{"acp"}},
		{"cline", []string{"--acp"}},
		{"cursor", []string{"--disable-auto-update", "acp"}},
	} {
		t.Run(string(tc.provider), func(t *testing.T) {
			capture := filepath.Join(t.TempDir(), "argv")
			t.Setenv("MOCK_WSL_CAPTURE", capture)
			status := CLIStatus{Provider: tc.provider, Path: "/mock/" + BinaryName(tc.provider), wsl: &wslCLI{
				launcher: launcher, distro: "Mock Linux", pathEnv: "/usr/bin:/bin",
			}}
			runner := NewExecRunner()
			defer runner.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			handle, err := runner.startCLI(ctx, status, RunRequest{Provider: tc.provider, WorktreePath: workspace, Prompt: "mock prompt"}, nil)
			if err != nil {
				t.Fatal(err)
			}
			<-handle.Done()
			raw, err := os.ReadFile(capture)
			if err != nil {
				t.Fatal(err)
			}
			argv := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
			want := append([]string{"/usr/bin/env", "PATH=/usr/bin:/bin", status.Path}, tc.args...)
			if len(argv) < len(want) || !slices.Equal(argv[:len(want)], want) {
				t.Fatalf("argv = %q, want prefix %q", argv, want)
			}
		})
	}
}

func TestWSLDoesNotUseWindowsUpdatePlan(t *testing.T) {
	cli := parseWSLCLIs(mockWSL, mockWSLProbe)[ProviderCodex]
	u := &CLIUpdater{
		LookPath: func(string) (string, error) { return `C:\mock\npm.cmd`, nil },
		ProbeVersionFn: func(context.Context, Provider, string) (string, error) {
			t.Fatal("WSL executable passed to native version probe")
			return "", nil
		},
		HTTPClient: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			t.Fatal("WSL installation checked against native updater")
			return nil, nil
		})},
	}
	if info := u.CheckProvider(t.Context(), cli); info.UpdatePlan.Command != "" || info.UpdateAvailable {
		t.Fatalf("unexpected update for WSL: %+v", info)
	}
}

func writeWSLTestScript(t *testing.T, path, body string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}
