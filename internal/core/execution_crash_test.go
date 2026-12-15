package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/contract/task"
)

// Unlike TestExecutionQueueRestart, this never gives the writer a chance to
// flush during Engine.Close. The pipe signals that SendMessage acknowledged
// the queued prompt while the synthetic runner was still active.
func TestExecutionQueueCrashRecovery(t *testing.T) {
	const child = "MYCODE_TEST_EXECUTION_CRASH_CHILD"
	if profile := os.Getenv(child); profile != "" {
		if profile != os.Getenv(config.EnvHome) || !filepath.IsAbs(profile) {
			t.Fatal("missing isolated crash fixture profile")
		}
		startCrashFixture(t, profile)
		return
	}
	home := t.TempDir()
	t.Setenv(config.EnvHome, home)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, "-test.run=^TestExecutionQueueCrashRecovery$", "-test.timeout=30s")
	cmd.Dir = home
	cmd.Env = append(os.Environ(), child+"="+home)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	ready, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var before task.Task
	var stdout bytes.Buffer
	readErr := json.NewDecoder(io.TeeReader(ready, &stdout)).Decode(&before)
	killErr := cmd.Process.Kill()
	waitErr := cmd.Wait()
	var exit *exec.ExitError
	if readErr != nil || killErr != nil || !errors.As(waitErr, &exit) || ctx.Err() != nil {
		t.Fatalf("crash fixture: ready=%v kill=%v wait=%v context=%v output=%s %s", readErr, killErr, waitErr, ctx.Err(), stdout.String(), stderr.String())
	}
	if before.Status != task.Running || len(before.Runs) != 2 || before.Runs[0].Status != task.Running ||
		before.Runs[1].Status != task.Queued || before.Runs[1].QueuePaused {
		t.Fatalf("expected an active turn with one pending prompt: %+v", before)
	}

	runner := funcRunner{start: func(context.Context, agent.RunRequest, func(agent.Event)) (*agent.RunHandle, error) {
		t.Error("startup reran an interrupted or queued prompt")
		return nil, errors.New("unexpected automatic dispatch")
	}}
	e, err := NewEngine(Options{PrefsPath: filepath.Join(home, "preferences.json"), DisableHookServer: true, Runner: runner})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	th, err := e.ThreadByID(before.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(th.Messages) != 2 || th.Messages[0].Text != "first prompt" || th.Messages[1].Text != "partial reply" ||
		th.Messages[1].IsStreaming || th.Messages[1].ID != before.Runs[0].AssistantID {
		t.Fatalf("restored transcript: %+v", th.Messages)
	}
	if len(th.QueuedMessages) != 1 || th.QueuedMessages[0].ID != before.Runs[1].ID ||
		th.QueuedMessages[0].Text != "queued prompt" || !th.QueuedMessages[0].QueuePaused {
		t.Fatalf("restored queue: %+v", th.QueuedMessages)
	}
	after, err := e.ExecutionTask(t.Context(), before.ID)
	if err != nil || after.Status != task.Interrupted || len(after.Runs) != 2 ||
		after.Runs[0].ID != before.Runs[0].ID || after.Runs[0].Status != task.Interrupted ||
		after.Runs[1].ID != before.Runs[1].ID || after.Runs[1].Status != task.Queued ||
		!after.Runs[1].QueuePaused || after.Runs[1].DependsOn != after.Runs[0].ID {
		t.Fatalf("restored task: %+v, err=%v", after, err)
	}
}

func startCrashFixture(t *testing.T, home string) {
	t.Helper()
	runner := funcRunner{start: func(_ context.Context, _ agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
		emit(agent.Event{Kind: agent.EventText, Text: "partial reply"})
		return agent.NewRunHandle(func() {}, make(chan struct{})), nil
	}}
	e, err := NewEngine(Options{PrefsPath: filepath.Join(home, "preferences.json"), DisableHookServer: true, Runner: runner})
	if err != nil {
		t.Fatal(err)
	}
	th, err := e.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "codex", Prompt: "first prompt"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "queued prompt"}); err != nil {
		t.Fatal(err)
	}
	view, err := e.ExecutionTask(t.Context(), th.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.NewEncoder(os.Stdout).Encode(view); err != nil {
		t.Fatal(err)
	}
	<-t.Context().Done()
}
