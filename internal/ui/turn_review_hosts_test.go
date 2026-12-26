package mycodeui

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/core"
	"mycode/internal/remote"
)

// A deterministic task with real file edits and a real, local verification command.
type reviewRunner struct{ dir string }

func (r reviewRunner) Start(ctx context.Context, req agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
	if strings.Contains(req.Prompt, "Check delivery") && req.WorktreePath != r.dir {
		path := filepath.Join(req.WorktreePath, "delivery.txt")
		if req.Prompt == "Check delivery" {
			if err := os.WriteFile(path, []byte("published locally"), 0644); err != nil {
				return nil, err
			}
		} else if content, err := os.ReadFile(path); err != nil || string(content) != "published locally" {
			return nil, fmt.Errorf("missing implementation in downstream checkout")
		}
		return syntheticRemoteRunner{}.Start(ctx, req, emit)
	}
	if req.WorktreePath != r.dir || !strings.Contains(req.Prompt, "Update README") {
		return nil, fmt.Errorf("unexpected review request: %s %s", req.WorktreePath, req.Prompt)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := os.WriteFile(filepath.Join(r.dir, "README.md"), []byte("# Revised\n"), 0644); err != nil {
			emit(agent.Event{Kind: agent.EventError, Err: err.Error()})
		} else {
			emit(agent.Event{Kind: agent.EventToolStart, ToolID: "check", ToolCommand: "git diff --check"})
			cmd := exec.CommandContext(ctx, "git", "diff", "--check")
			cmd.Dir = r.dir
			code := 0
			if err := cmd.Run(); err != nil {
				code = 1
			}
			emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "check", ToolExitCode: &code})
			emit(agent.Event{Kind: agent.EventText, Text: "Updated the heading."})
		}
		emit(agent.Event{Kind: agent.EventDone})
	}()
	return agent.NewRunHandle(func() {}, done), nil
}

func reviewHost(t *testing.T, host string) (core.Workspace, string, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "demo")
	initSynthGitRepo(t, dir, "main")
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Local draft\n"), 0644); err != nil {
		t.Fatal(err)
	}
	w := taskTestWorkspaceAt(t, host, reviewRunner{dir}, filepath.Join(t.TempDir(), "prefs.json"))
	th, err := w.CreateThread(t.Context(), core.CreateThreadInput{WorkspaceMode: "main", RepoPath: dir, Provider: taskTestProvider, Title: "Readme"})
	if err != nil {
		t.Fatal(err)
	}
	return w, th.ID, dir
}

func TestTurnReviewHosts(t *testing.T) {
	for _, host := range []string{"desktop", "headless"} {
		t.Run(host, func(t *testing.T) {
			w, id, dir := reviewHost(t, host)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			call := func(in core.ReviewCommand) core.ReviewPage {
				t.Helper()
				p, err := core.ReviewTurn(ctx, w, id, in)
				if err != nil {
					t.Fatalf("%s: %v", in.Action, err)
				}
				return p
			}
			call(core.ReviewCommand{Action: "track", Enabled: true, Check: "git diff --check"})
			if _, err := w.SendMessage(ctx, id, core.SendMessageInput{Text: "Update README"}); err != nil {
				t.Fatal(err)
			}
			var p core.ReviewPage
			for {
				p = call(core.ReviewCommand{Action: "list"})
				if len(p.Inbox) > 0 {
					break
				}
				select {
				case <-ctx.Done():
					t.Fatalf("review timeout: %+v", p)
				case <-time.After(20 * time.Millisecond):
				}
			}
			if len(p.Turns) != 1 || p.Inbox[0].State != "review" {
				t.Fatalf("unexpected result: %+v", p)
			}
			r := p.Turns[0]
			if !r.Available || r.ExitCode == nil || *r.ExitCode != 0 || r.Verified == "" || r.Verified != r.Version || r.Stale || len(r.Changed) != 1 || r.Changed[0] != "README.md" {
				t.Fatalf("review: %+v", r)
			}
			p = call(core.ReviewCommand{Action: "preview", RunID: r.RunID, Version: r.Before})
			if !strings.Contains(p.Code, "# Local draft") || !strings.Contains(p.Summary, "Update README") || strings.Contains(p.Summary, "Updated the heading") {
				t.Fatalf("wrong preview: %q %q", p.Code, p.Summary)
			}
			p = call(core.ReviewCommand{Action: "accept", RunID: r.RunID, Version: r.Version})
			if len(p.Inbox) != 0 || p.Turns[0].State != "accepted" {
				t.Fatal("not accepted")
			}
			p = call(core.ReviewCommand{Action: "fork", RunID: r.RunID, Version: r.Before})
			fork, err := w.ThreadByID(p.NewThread)
			if err != nil || fork.Status != "ready" || len(fork.Messages) > 0 || fork.ID == id {
				t.Fatalf("fork: %s %v", fork.Status, err)
			}
			for path, want := range map[string]string{dir: "# Revised\n", fork.WorktreePath: "# Local draft\n"} {
				data, err := os.ReadFile(filepath.Join(path, "README.md"))
				if err != nil || string(data) != want {
					t.Fatalf("%s: %q %v", path, data, err)
				}
			}
		})
	}
}

func TestAndroidReviewLoopback(t *testing.T) {
	project := os.Getenv("MYCODE_ANDROID_PROJECT")
	if project == "" {
		t.Skip("set MYCODE_ANDROID_PROJECT to the Android project directory")
	}
	var endpoints []string
	for _, host := range []string{"desktop", "headless"} {
		w, id, _ := reviewHost(t, host)
		auth, err := remote.NewAuthStore("")
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(remote.NewServer(w, auth))
		t.Cleanup(srv.Close)
		endpoints = append(endpoints, srv.URL+" "+auth.MintEphemeralToken("reviews-test")+" "+id)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "./gradlew", "testDebugUnitTest", "--tests", "*ReviewHostLoopbackTest", "--offline", "--no-configuration-cache", "--max-workers=2", "--rerun")
	cmd.Dir = project
	cmd.Env = append(os.Environ(), "MYCODE_TEST_REVIEWS="+strings.Join(endpoints, ","))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Android turn review: %v\n%s", err, out)
	}
}
