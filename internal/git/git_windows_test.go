package git

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

const gitConsoleProbe = "MYCODE_TEST_GIT_CONSOLE_PROBE"

func TestMain(m *testing.M) {
	// The copied test executable acts as git.exe so it can inspect its own console.
	if os.Getenv(gitConsoleProbe) == "1" && len(os.Args) == 2 && os.Args[1] == "console-probe" {
		getConsoleCP := syscall.NewLazyDLL("kernel32.dll").NewProc("GetConsoleCP")
		if codePage, _, _ := getConsoleCP.Call(); codePage != 0 {
			fmt.Fprintln(os.Stderr, "git subprocess is attached to a console")
			os.Exit(1)
		}
		fmt.Fprintln(os.Stdout, "console probe ok")
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestRunGitWithoutConsole(t *testing.T) {
	dir := t.TempDir()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	probe, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "git.exe"), probe, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv(gitConsoleProbe, "1")

	out, err := runGit(context.Background(), dir, "console-probe")
	if err != nil {
		t.Fatal(err)
	}
	if out != "console probe ok\n" {
		t.Fatalf("unexpected git subprocess output: %q", out)
	}
}
