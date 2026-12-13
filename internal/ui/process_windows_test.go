package mycodeui

import (
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"mycode/internal/agent"
	"mycode/internal/git"
)

func TestMain(m *testing.M) {
	if addr := os.Getenv("MYCODE_TEST_CONSOLE_ADDRESS"); addr != "" {
		if slices.Contains(os.Args[1:], "--probe-console-child") {
			fmt.Print(windowsConsoleState())
			os.Exit(0)
		}
		runWindowsConsoleProbe(addr)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func runWindowsConsoleProbe(addr string) {
	state := windowsConsoleState()
	bin, err := os.Executable()
	if err != nil {
		panic(err)
	}
	// Agent CLIs and editor wrappers can start their own console subprocesses.
	child, err := exec.Command(bin, "--probe-console-child").CombinedOutput()
	if err != nil {
		panic(fmt.Errorf("launch probe child: %w (%s)", err, child))
	}
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		panic(err)
	}
	fmt.Fprintf(conn, "%s\n%s\n%s", state, child, strings.Join(os.Args[1:], "\n"))
	conn.Close()
	if slices.Contains(os.Args[1:], "models") {
		if strings.Contains(strings.ToLower(filepath.Base(os.Args[0])), "opencode") {
			fmt.Println("sample-provider/sample-model")
		} else {
			fmt.Println("sample-model\tSample Model")
		}
	}
}

func windowsConsoleState() string {
	kernel := syscall.NewLazyDLL("kernel32.dll")
	window, _, _ := kernel.NewProc("GetConsoleWindow").Call()
	if window != 0 {
		return "has a console window"
	}

	// Some test runners already run in a windowless console. Reject inheriting
	// that console as well, so the test still distinguishes default launches.
	var pids [64]uint32
	count, _, _ := kernel.NewProc("GetConsoleProcessList").Call(
		uintptr(unsafe.Pointer(&pids[0])), uintptr(len(pids)),
	)
	parent, _ := strconv.ParseUint(os.Getenv("MYCODE_TEST_CONSOLE_PARENT"), 10, 32)
	if count > uintptr(len(pids)) || slices.Contains(pids[:count], uint32(parent)) {
		return "inherited the parent console"
	}
	return "windowless"
}

func TestWindowsBackgroundCommandsAreWindowless(t *testing.T) {
	probe, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { probe.Close() })
	t.Setenv("MYCODE_TEST_CONSOLE_ADDRESS", probe.Addr().String())
	t.Setenv("MYCODE_TEST_CONSOLE_PARENT", strconv.Itoa(os.Getpid()))

	dir := t.TempDir()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	executable, err := os.ReadFile(bin)
	if err != nil {
		t.Fatal(err)
	}
	copyProbe := func(t *testing.T, name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), executable, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"agy.exe", "claude.exe", "codex.exe", "opencode.exe", "hermes.exe", "zcode.exe", "editor.exe"} {
		copyProbe(t, name)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	checkProbe := func(t *testing.T, wantArgs ...string) {
		t.Helper()
		if err := probe.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
			t.Fatal(err)
		}
		conn, err := probe.Accept()
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(conn)
		if err != nil {
			t.Fatal(err)
		}
		report := strings.Split(string(raw), "\n")
		if len(report) < 2 || report[0] != "windowless" || report[1] != "windowless" {
			t.Fatalf("expected a windowless process and child, got %q", report)
		}
		if wantArgs != nil && !slices.Equal(report[2:], wantArgs) {
			t.Errorf("expected arguments %q, got %q", wantArgs, report[2:])
		}
	}

	for _, provider := range []agent.Provider{agent.ProviderCodex, agent.ProviderClaude, agent.ProviderAntigravity, agent.ProviderOpenCode, agent.ProviderHermes, agent.ProviderZCode} {
		t.Run(string(provider), func(t *testing.T) {
			req := agent.RunRequest{Provider: provider, WorktreePath: dir, Prompt: "sample prompt"}
			handle, err := agent.NewExecRunner().Start(t.Context(), req, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer handle.Cancel()
			checkProbe(t)
			select {
			case <-handle.Done():
			case <-time.After(10 * time.Second):
				t.Fatal("synthetic agent did not exit")
			}
		})
	}

	t.Run("model discovery", func(t *testing.T) {
		models, err := agent.FetchAntigravityModels(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		checkProbe(t, "models")
		if len(models) != 2 || models[1].ID != "sample-model" {
			t.Fatalf("unexpected models: %+v", models)
		}

		ocModels, err := agent.FetchOpenCodeModels(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		checkProbe(t, "models")
		if len(ocModels) != 2 || ocModels[1].ID != "sample-provider/sample-model" {
			t.Fatalf("unexpected OpenCode models: %+v", ocModels)
		}
	})

	t.Run("editor", func(t *testing.T) {
		const script = "@echo off\r\n\"%~dp0editor.exe\" %*\r\n"
		if err := os.WriteFile(filepath.Join(dir, "code.cmd"), []byte(script), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := git.OpenInEditor(0, dir); err != nil {
			t.Fatal(err)
		}
		checkProbe(t, dir)
	})

	t.Run("external link", func(t *testing.T) {
		copyProbe(t, "cmd.exe")
		app := NewApp()
		app.DisableLiveTerminal()
		const url = "https://example.test/release"
		app.openExternalURL(url)
		checkProbe(t, "/c", "start", "", url)
	})
}
