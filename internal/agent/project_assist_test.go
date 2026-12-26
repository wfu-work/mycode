package agent

import (
	"context"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestProjectAssistProcess(t *testing.T) {
	if os.Getenv("MYCODE_PROJECT_ASSIST_TEST_CHILD") == "1" {
		data, err := io.ReadAll(os.Stdin)
		files, readErr := os.ReadDir(".")
		if err != nil || readErr != nil || len(files) != 0 || slices.Contains(os.Args, string(data)) {
			os.Exit(2)
		}
		_, _ = os.Stderr.WriteString("private diagnostics")
		_, _ = os.Stdout.Write(data)
		os.Exit(0)
	}
	t.Setenv("MYCODE_PROJECT_ASSIST_TEST_CHILD", "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"-test.run=^TestProjectAssistProcess$"}
	text := "Example sensitive input"
	got, err := runProjectAssist(t.Context(), exe, args, text)
	if err != nil || got != text {
		t.Fatal("stdin or process isolation failed", err)
	}
	if got, err = runProjectAssist(t.Context(), exe, args, strings.Repeat("a", 33000)); err == nil || got != "" {
		t.Fatal("oversized output accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = ProjectAssist(ctx, "codex", "test"); err == nil {
		t.Fatal("cancelled request started")
	}
	if _, err = ProjectAssist(t.Context(), exe, "test"); err == nil {
		t.Fatal("unexpected provider accepted")
	}
	if !slices.Contains(assistArgs("codex"), "read-only") || !slices.Contains(assistArgs("claude"), "--no-session-persistence") {
		t.Fatal("CLI isolation flags missing")
	}
}
