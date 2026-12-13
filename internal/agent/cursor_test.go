package agent

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"
)

func TestCursorModes(t *testing.T) {
	if DefaultPermissionMode("cursor") != "agent" || NormalizePermissionMode("cursor", "read-only") != ModeAsk {
		t.Fatal("Cursor should start in Agent mode and preserve read-only requests")
	}
	for _, mode := range []PermissionMode{"agent", ModeAsk, ModePlan} {
		req := RunRequest{Provider: "cursor", SessionID: "mock-session", Model: "mock-model", Mode: mode}
		if cfg := acpCLIConfig(req); cfg.ModeID != string(mode) || !cfg.ModePerTurn {
			t.Fatalf("wrong ACP mode: %+v", cfg)
		}
		spec, err := BuildInteractiveCommand(req, false)
		want := []string{"cursor-agent", "--resume", "mock-session", "--model", "mock-model"}
		if mode != "agent" {
			want = append(want, "--mode", string(mode))
		}
		if err != nil || !slices.Equal(spec.Command, want) {
			t.Fatalf("TUI command: %q, %v", spec.Command, err)
		}
	}
}

func TestCursorWorkspaceModelsAndCommands(t *testing.T) {
	cwd := startACPSessionFixture(t, "cursor", "cursor")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cli := DetectCLIs()["cursor"]
	if !cli.Installed || !UsesWorkspaceModels("cursor") {
		t.Fatal("missing workspace CLI")
	}
	models, err := FetchWorkspaceModels(ctx, "cursor", cli.Path, cwd)
	if err != nil || len(models) != 3 || models[0].ID != "" || models[1].ID != "mock-model" || models[1].DefaultEffort != "low" || len(models[1].Efforts) != 2 || len(models[2].Efforts) != 0 {
		t.Fatalf("model catalog: %+v, %v", models, err)
	}
	runner := NewExecRunner()
	defer runner.Close()
	req := RunRequest{Provider: "cursor", ThreadID: "mock-thread", WorktreePath: cwd, Model: "mock-model", Effort: "high", Mode: ModeAsk, Prompt: "List mock tasks"}
	for i := 0; i < 3; i++ {
		if i == 2 {
			runner.CloseThread(req.ThreadID)
		}
		events := make(chan Event, 32)
		h, err := runner.Start(ctx, req, func(e Event) { events <- e })
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
			h.Cancel()
			t.Fatal(ctx.Err())
		case <-h.Done():
		}
		close(events)
		var text string
		var commands []SlashCommand
		for e := range events {
			switch e.Kind {
			case EventError:
				t.Fatal(e.Err)
			case EventSession:
				req.SessionID = e.SessionID
			case EventCommands:
				commands = e.Commands
			case EventText:
				text += e.Text
			}
		}
		if i != 1 && (len(commands) != 1 || commands[0].Name != "Mock:Check" || commands[0].InputHint != "target") {
			t.Fatalf("commands: %+v", commands)
		}
		if req.SessionID != "mock-acp-session" || text != "ask mock-model high "+req.Prompt {
			t.Fatalf("turn %d: %q, %q", i, req.SessionID, text)
		}
		req.Prompt = "/Mock:Check sample  --flag\nextra line"
	}
}

func TestCursorUpdate(t *testing.T) {
	u := NewCLIUpdater()
	u.HTTPClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://cursor.com/install" {
			t.Fatalf("unexpected request %s", r.URL)
		}
		return textResponse(200, "DOWNLOAD_URL=\"https://downloads.cursor.com/lab/2099.10.03-abc1234/${OS}/${ARCH}/agent-cli-package.tar.gz\""), nil
	})}
	u.ProbeVersionFn = func(context.Context, Provider, string) (string, error) { return "2099.10.02-def1234", nil }
	info := u.CheckProvider(t.Context(), CLIStatus{Provider: "cursor", Installed: true, Path: "/mock/cursor-agent"})
	if !info.UpdateAvailable || info.LatestVersion != "2099.10.03-abc1234" || info.UpdatePlan.DisplayCommand != "cursor-agent update" {
		t.Fatalf("update: %+v", info)
	}
}

func TestCursorUnifiedGrokAlias(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	grok := filepath.Join(dir, "grok"+ext)
	if err := os.WriteFile(grok, nil, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(grok, filepath.Join(dir, "cursor-agent"+ext)); err != nil {
		t.Fatal(err)
	}
	statuses := DetectCLIs()
	if _, err := ResolveCLI("cursor-agent"); err == nil || statuses["cursor"].Installed || !statuses["grok"].Installed {
		t.Fatal("unified Grok alias must not launch as legacy Cursor")
	}
}
