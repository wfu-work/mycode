package agent

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Metadata requests never attach to a workspace or an existing conversation.
// Keep user text off the command line and discard provider diagnostics.
var assistSlots = make(chan struct{}, 2)
var errAssist = errors.New("project assistant unavailable")

func assistArgs(provider string) []string {
	switch provider {
	case "codex":
		return []string{"exec", "--ephemeral", "--ignore-user-config", "--skip-git-repo-check", "--no-subagents", "--no-read-memories", "--web-search", "disabled", "--sandbox", "read-only", "--color", "never", "-"}
	case "claude":
		return []string{"--print", "--strict-mcp-config", "--disable-slash-commands", "--no-session-persistence", "--setting-sources", "user", "--output-format", "text", "--max-turns", "1", "--tools", ""}
	}
	return nil
}

type assistOutput struct{ buf bytes.Buffer }

func (w *assistOutput) Write(p []byte) (int, error) {
	if w.buf.Len()+len(p) > 32<<10 {
		return 0, errAssist
	}
	return w.buf.Write(p)
}

func ProjectAssist(ctx context.Context, provider, prompt string) (string, error) {
	args := assistArgs(provider)
	if args == nil || len(prompt) > 128<<10 || ctx.Err() != nil {
		return "", errAssist
	}
	select {
	case assistSlots <- struct{}{}:
		defer func() { <-assistSlots }()
	default:
		return "", errAssist
	}
	path, err := ResolveCLI(provider)
	if err != nil {
		return "", errAssist
	}
	return runProjectAssist(ctx, path, args, prompt)
}

func runProjectAssist(ctx context.Context, path string, args []string, prompt string) (string, error) {
	dir, err := os.MkdirTemp("", "mycode-assist-")
	if err != nil {
		return "", errAssist
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	var out assistOutput
	cmd.WaitDelay = 2 * time.Second
	cmd.Dir, cmd.Stdin, cmd.Stdout = dir, strings.NewReader(prompt), &out
	if err = newAgentProcess(cmd).Run(); err != nil || ctx.Err() != nil {
		return "", errAssist
	}
	return out.buf.String(), nil
}
