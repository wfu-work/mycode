package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/git"
	"mycode/internal/storage"
)

type fakeRunner struct {
	mu      sync.Mutex
	lastReq agent.RunRequest
	onStart func(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error)
}

func TestHeadlessSessionTitle(t *testing.T) {
	th := &Thread{
		ID: "mock-thread", Title: "Sample prompt", SessionID: "session-a", Provider: "pi", Workspace: "quick",
		Messages: []Message{{ID: "mock-answer", Role: "assistant"}},
	}
	e := &Engine{
		prefsPath:  filepath.Join(t.TempDir(), "preferences.json"),
		threads:    []*Thread{th},
		activeRuns: map[string]*activeRun{th.ID: {messageID: "mock-answer"}},
		bus:        NewEventBus(8),
	}
	_, _, events, unsub := e.bus.Subscribe(0)
	defer unsub()
	for _, ev := range []agent.Event{
		{Kind: agent.EventSessionInfo, SessionID: "session-a", SessionTitle: " Sample\n parser "},
		{Kind: agent.EventSessionInfo, SessionID: "session-b", SessionTitle: "Different task"},
		{Kind: agent.EventSessionInfo, SessionTitle: "Sample parser"},
		{Kind: agent.EventSessionInfo, SessionTitle: " "},
	} {
		e.applyAgentEvent(th.ID, "mock-answer", ev)
	}
	if th.Title != "Sample parser" || len(events) != 1 || (<-events).Kind != "thread.updated" {
		t.Fatalf("title = %q, published %d events", th.Title, e.bus.Seq())
	}
	prefs, err := storage.Load(e.prefsPath)
	if err != nil || len(prefs.Threads) != 1 || prefs.Threads[0].Title != "Sample parser" {
		t.Fatalf("persisted threads = %+v, err = %v", prefs.Threads, err)
	}
}

func TestHeadlessSessionTitleFromLegacyTab(t *testing.T) {
	path := filepath.Join(t.TempDir(), "preferences.json")
	prefs := config.Preferences{
		Threads: []config.SavedThread{{ID: "mock-thread", Title: "Sample prompt", Provider: "pi", Workspace: "quick"}},
		ChatLayout: &config.SavedPane{
			First:  &config.SavedPane{Tabs: []config.SavedTab{{Title: "Blank tab"}}},
			Second: &config.SavedPane{Tabs: []config.SavedTab{{ThreadID: "mock-thread", Title: "Chosen task"}}},
		},
	}
	if err := storage.SaveSettings(path, prefs); err != nil {
		t.Fatal(err)
	}
	loaded, err := storage.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	e := &Engine{prefsPath: path, prefs: loaded, bus: NewEventBus(8)}
	e.hydrateFromPreferences(loaded)
	th := e.threads[0]
	th.Messages = []Message{{ID: "answer", Role: "assistant"}}
	e.activeRuns = map[string]*activeRun{th.ID: {messageID: "answer"}}
	e.applyAgentEvent(th.ID, "answer", agent.Event{Kind: agent.EventSessionInfo, SessionTitle: "New task"})
	snap, err := e.ThreadByID(th.ID)
	if err != nil || snap.Title != "Chosen task" || e.bus.Seq() != 0 {
		t.Fatalf("title = %q, events = %d, err = %v", snap.Title, e.bus.Seq(), err)
	}
	reloaded, err := storage.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	restored := &Engine{prefsPath: path}
	restored.hydrateFromPreferences(reloaded)
	if snap, err := restored.ThreadByID(th.ID); err != nil || snap.Title != "Chosen task" {
		t.Fatalf("restored title = %q, err = %v", snap.Title, err)
	}
}

func TestHeadlessTimelineKeepsMessageDeltasTogether(t *testing.T) {
	m := Message{Role: "assistant"}
	var run activeRun
	run.applyText(&m, agent.Event{TextID: "a", Text: "Preview.\n\n1. **Sample"})
	run.applyTool(&m, agent.Event{Kind: agent.EventToolEnd, ToolID: "mock-check", ToolKind: "command"})
	run.applyText(&m, agent.Event{TextID: "a", Text: "** output\n2. Another sample"})
	run.appendActivity(&m, ToolCall{ID: "mock-status", Kind: "status"})
	run.applyText(&m, agent.Event{TextID: "b", Text: "Next message."})
	presentMessage(&m)
	m.buildTimeline()
	if len(m.Timeline) != 5 || m.Timeline[0].Text != "Preview." || m.Timeline[1].ID != "activity-mock-check" ||
		m.Timeline[2].Text != "1. **Sample** output\n2. Another sample" || m.Timeline[3].ID != "activity-mock-status" ||
		strings.TrimSpace(m.Timeline[4].Text) != "Next message." {
		t.Fatalf("unexpected timeline: %+v", m.Timeline)
	}
}

func TestHeadlessTimelineSurvivesPiSnapshotsAndRestore(t *testing.T) {
	th := &Thread{
		ID: "mock-thread", Provider: "pi", Workspace: "quick", Status: "running",
		Messages: []Message{{ID: "mock-answer", Role: "assistant", IsStreaming: true}},
	}
	e := &Engine{
		prefsPath:  filepath.Join(t.TempDir(), "preferences.json"),
		threads:    []*Thread{th},
		activeRuns: map[string]*activeRun{th.ID: {messageID: "mock-answer"}},
		bus:        NewEventBus(32),
	}
	for _, ev := range []agent.Event{
		{Kind: agent.EventText, BlockID: "block-0", Text: "Draft."},
		{Kind: agent.EventToolStart, BlockID: "block-2", ToolID: "mock-read", ToolAction: agent.ToolActionRead, ToolTarget: "sample.txt"},
		{Kind: agent.EventThinking, BlockID: "block-1", Text: "Sample reasoning.", ReplaceBlock: true},
		{Kind: agent.EventText, BlockID: "block-0", Text: "Initial sample.", ReplaceBlock: true},
		{Kind: agent.EventText, BlockID: "block-3", Text: "Second sample."},
		{Kind: agent.EventToolEnd, ToolID: "mock-read", ToolDetail: "Sample contents."},
		{Kind: agent.EventToolEnd, ToolID: "mock-check", ToolAction: agent.ToolActionCommand, ToolTarget: "check-sample"},
	} {
		e.applyAgentEvent(th.ID, "mock-answer", ev)
	}
	e.persistThreadMessagesLocked(th)
	assertTimeline := func(engine *Engine) {
		t.Helper()
		snapshot, err := engine.ThreadByID(th.ID)
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(snapshot.Messages[0])
		if err != nil {
			t.Fatal(err)
		}
		var wire struct {
			Timeline []struct {
				Kind  string
				Text  string
				Tools []ToolCall
			}
		}
		if err := json.Unmarshal(data, &wire); err != nil {
			t.Fatal(err)
		}
		entries := wire.Timeline
		if len(entries) != 4 || entries[0].Text != "Initial sample." || entries[2].Text != "Second sample." ||
			entries[1].Kind != "activity" || len(entries[1].Tools) != 2 ||
			entries[1].Tools[0].Kind != "reasoning" || entries[1].Tools[1].Output != "Sample contents." ||
			len(entries[3].Tools) != 1 || entries[3].Tools[0].ID != "mock-check" {
			t.Fatalf("incorrect headless timeline: %s", data)
		}
	}
	assertTimeline(e)
	loaded, err := storage.Load(e.prefsPath)
	if err != nil {
		t.Fatal(err)
	}
	restored := &Engine{prefsPath: e.prefsPath}
	restored.hydrateFromPreferences(loaded)
	assertTimeline(restored)
}

func TestHeadlessPreservesSpeed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prefs.json")
	e := &Engine{prefsPath: path}
	e.hydrateFromPreferences(config.Preferences{Threads: []config.SavedThread{{ID: "mock", Workspace: "quick", Provider: "codex", ServiceTier: "priority"}}})
	e.persistLocked()
	saved, err := storage.Load(path)
	if err != nil || len(saved.Threads) != 1 || saved.Threads[0].ServiceTier != "priority" {
		t.Fatalf("speed lost: %v %+v", err, saved.Threads)
	}
}

func TestHeadlessPreservesSavedChangedFiles(t *testing.T) {
	const threadID = "mock-thread"
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	want := config.SavedChangedFile{
		Path: "src/sample.txt", Name: "sample.txt", ChangeKind: "M", Added: 3, Deleted: 1,
	}
	messages := []config.SavedMessage{{
		ID: "mock-answer", Text: "Updated the sample.", ChangedFiles: []config.SavedChangedFile{want},
		Questions: json.RawMessage(`[{"id":"mock-history","submitted":true}]`),
	}}
	saved := config.Preferences{Threads: []config.SavedThread{{ID: threadID, Workspace: "quick", Messages: messages}}}
	if err := storage.SaveSettings(prefsPath, saved); err != nil {
		t.Fatal(err)
	}
	restore := func() *Engine {
		t.Helper()
		loaded, err := storage.Load(prefsPath)
		if err != nil {
			t.Fatal(err)
		}
		engine := &Engine{prefsPath: prefsPath, prefs: loaded}
		engine.hydrateFromPreferences(loaded)
		return engine
	}
	engine := restore()
	engine.persistThreadMessagesLocked(engine.findThreadLocked(threadID))
	history, err := storage.LoadPrefix(t.Context(), prefsPath, threadID, 1)
	if err != nil || len(history) != 1 || !strings.Contains(string(history[0].Questions), "mock-history") {
		t.Errorf("lost desktop question history: %v, %v", history, err)
	}

	thread, err := restore().ThreadByID(threadID)
	if err != nil {
		t.Fatal(err)
	}
	files := thread.Messages[0].ChangedFiles
	if len(files) != 1 || files[0].Path != want.Path || files[0].Name != want.Name ||
		files[0].ChangeKind != want.ChangeKind || files[0].Added != want.Added || files[0].Deleted != want.Deleted {
		t.Fatalf("changed files after saving and restoring = %+v, want %+v", files, want)
	}
}

func TestHeadlessTimelineKeepsToolLabelAndClearsEmptyResult(t *testing.T) {
	run := &activeRun{}
	message := &Message{ID: "mock-answer", Role: "assistant", Text: "Inspecting the sample."}
	run.applyTool(message, agent.Event{
		Kind: agent.EventToolStart, ToolID: "mock-read", ToolKind: "file", ToolAction: agent.ToolActionRead,
		ToolLabel: "Read sample.txt", ToolDetail: "Draft output.",
	})
	run.applyTool(message, agent.Event{
		Kind: agent.EventToolEnd, ToolID: "mock-read", ToolLabel: "read", ToolImages: []string{},
	})
	presentMessage(message)
	if len(message.Tools) != 1 {
		t.Fatalf("expected one legacy tool row, got %+v", message.Tools)
	}
	tool := message.Tools[0]
	if tool.Kind != "file" || tool.Label != "Read sample.txt" || tool.Output != "" || tool.IsRunning {
		t.Fatalf("completion changed the legacy label or retained draft output: %+v", tool)
	}
}

func TestHeadlessTimelineKeepsHookNameAfterCompletion(t *testing.T) {
	run := &activeRun{}
	message := &Message{ID: "mock-answer", Role: "assistant"}
	run.applyTool(message, agent.Event{
		Kind: agent.EventToolStart, ToolID: "mock-hook", ToolKind: "status", ToolHookName: "MockEvent",
	})
	run.applyTool(message, agent.Event{
		Kind: agent.EventToolEnd, ToolID: "mock-hook", ToolDetail: "Mock output", ToolError: true,
	})
	presentMessage(message)
	if len(message.Tools) != 1 || message.Tools[0].HookName != "MockEvent" ||
		message.Tools[0].Output != "Mock output" || !message.Tools[0].Failed || message.Tools[0].IsRunning {
		t.Fatalf("unexpected hook after completion: %+v", message.Tools)
	}
}

func (f *fakeRunner) Start(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	f.mu.Lock()
	f.lastReq = req
	fn := f.onStart
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, req, onEvent)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		onEvent(agent.Event{Kind: agent.EventThinking, Text: "inspecting repository"})
		onEvent(agent.Event{Kind: agent.EventPlan, PlanSteps: []agent.PlanStep{{Title: "patch bug", Status: "done"}}})
		onEvent(agent.Event{Kind: agent.EventToolStart, ToolID: "t-1", ToolKind: "edit", ToolLabel: "edit main.go"})
		onEvent(agent.Event{Kind: agent.EventToolEnd, ToolID: "t-1", ToolMeta: "0.2s", ToolDetail: "updated 2 lines"})
		onEvent(agent.Event{Kind: agent.EventText, Text: "Fixed and verified."})
	}()
	return agent.NewRunHandle(func() {}, done), nil
}

func TestEventBusReplayAndResync(t *testing.T) {
	bus := NewEventBus(3)
	e1 := bus.Publish("a", 1)
	e2 := bus.Publish("b", 2)
	e3 := bus.Publish("c", 3)

	replay, resync, ch, unsub := bus.Subscribe(e1.Seq)
	defer unsub()
	if resync {
		t.Fatalf("expected incremental replay, got resync")
	}
	if len(replay) != 2 || replay[0].Seq != e2.Seq || replay[1].Seq != e3.Seq {
		t.Fatalf("unexpected replay: %+v", replay)
	}

	e4 := bus.Publish("d", 4)
	select {
	case got := <-ch:
		if got.Seq != e4.Seq {
			t.Fatalf("expected live seq %d, got %d", e4.Seq, got.Seq)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for live event")
	}

	// Ring capacity is 3 -> holds [2, 3, 4]. Client at since=1 only needs [2, 3, 4] (no gap).
	replay2, resync2, _, unsub2 := bus.Subscribe(e1.Seq)
	unsub2()
	if resync2 || len(replay2) != 3 {
		t.Fatalf("expected contiguous replay of [2,3,4], got resync=%v len=%d", resync2, len(replay2))
	}

	// Publishing e5 evicts event 2 (ring holds [3, 4, 5]), creating a gap after since=1.
	bus.Publish("e", 5)
	_, resync3, _, unsub3 := bus.Subscribe(e1.Seq)
	defer unsub3()
	if !resync3 {
		t.Fatal("expected resyncRequired after ring eviction created a gap")
	}
}

func TestBuildDiffFileComputesStructuredAdditionsAndDeletions(t *testing.T) {
	df := BuildDiffFile("d1", git.FileChange{
		Name:       "sample.go",
		Path:       "pkg/sample.go",
		ChangeKind: "M",
		OldContent: "line1\nold2\nline3\n",
		NewContent: "line1\nnew2a\nnew2b\nline3\n",
	})
	if df.Added != 2 || df.Deleted != 1 {
		t.Fatalf("expected +2 -1, got +%d -%d", df.Added, df.Deleted)
	}
	if len(df.Lines) != 5 {
		t.Fatalf("expected 5 unified lines, got %d", len(df.Lines))
	}
	if df.TotalLines != 5 || df.Truncated {
		t.Fatalf("expected TotalLines=5 Truncated=false, got TotalLines=%d Truncated=%v", df.TotalLines, df.Truncated)
	}
}

func TestBuildDiffFilesCapsUntrackedAndSupportsPaging(t *testing.T) {
	// Regression: a huge untracked file has OldContent="" so len(old)*len(new)==0.
	// It must still be capped in memory while reporting exact Added/TotalLines and supporting offset/limit paging.
	var sb strings.Builder
	for i := 0; i < 5000; i++ {
		fmt.Fprintf(&sb, "line-%d: %s\n", i+1, strings.Repeat("x", 10))
	}
	longSingleLine := strings.Repeat("a", MaxDiffLineChars+250)
	fc := git.FileChange{
		Name:       "huge.log",
		Path:       "logs/huge.log",
		ChangeKind: "A",
		OldContent: "",
		NewContent: longSingleLine + "\n" + sb.String(),
	}
	df := BuildDiffFile("d-huge", fc)
	if df.Added != 5001 || df.Deleted != 0 {
		t.Fatalf("expected +5001 -0, got +%d -%d", df.Added, df.Deleted)
	}
	if df.TotalLines != 5001 || !df.Truncated {
		t.Fatalf("expected TotalLines=5001 Truncated=true, got %d %v", df.TotalLines, df.Truncated)
	}
	if len(df.Lines) != MaxDiffLinesPerFile {
		t.Fatalf("expected capped %d lines, got %d", MaxDiffLinesPerFile, len(df.Lines))
	}
	if len(df.Lines[0].Text) > MaxDiffLineChars+len("…") {
		t.Fatalf("expected overlong line to be truncated, got len=%d", len(df.Lines[0].Text))
	}

	page := BuildDiffFileRange("d-huge", fc, 200, 150)
	if len(page.Lines) != 150 || page.Lines[0].LineNumber != 201 || !page.Truncated || page.TotalLines != 5001 {
		t.Fatalf("unexpected paged diff: len=%d first=%d total=%d trunc=%v", len(page.Lines), page.Lines[0].LineNumber, page.TotalLines, page.Truncated)
	}

	// Thread-wide inline budget must stop materializing lines once MaxDiffTotalLinesPerThread is reached.
	many := make([]git.FileChange, 10)
	for i := range many {
		many[i] = git.FileChange{
			Name:       fmt.Sprintf("f%d.txt", i),
			Path:       fmt.Sprintf("dir/f%d.txt", i),
			ChangeKind: "A",
			NewContent: sb.String(),
		}
	}
	files, totalAdd, totalDel := BuildDiffFiles("diff", many)
	if totalAdd != 50000 || totalDel != 0 {
		t.Fatalf("expected aggregate +50000 -0, got +%d -%d", totalAdd, totalDel)
	}
	inlined := 0
	for _, f := range files {
		inlined += len(f.Lines)
	}
	if inlined > MaxDiffTotalLinesPerThread {
		t.Fatalf("expected total inlined lines <= %d, got %d", MaxDiffTotalLinesPerThread, inlined)
	}
}

func TestEngineThreadLifecycleStreamingApprovalAndDiffSandbox(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "demo-repo")
	initTempGitRepo(t, repoDir)

	var approvedCh = make(chan agent.ApprovalDecision, 1)
	runner := &fakeRunner{
		onStart: func(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
			done := make(chan struct{})
			handle := agent.NewInteractiveRunHandle(func() {}, done, func(approvalID string, dec agent.ApprovalDecision) bool {
				approvedCh <- dec
				return true
			})
			go func() {
				defer close(done)
				onEvent(agent.Event{Kind: agent.EventApproval, ApprovalID: "appr-test-1", ToolLabel: "PreToolUse", ToolCommand: "git push origin feat/test"})
				<-approvedCh
				onEvent(agent.Event{Kind: agent.EventText, Text: "All done!"})
			}()
			return handle, nil
		},
	}

	prefsPath := filepath.Join(tmp, "mycode", "preferences.json")
	eng, err := NewEngine(Options{
		PrefsPath:     prefsPath,
		HostName:      "Test Mini",
		TailscaleHost: "test-mini.tail.ts.net",
		Version:       "v0.4.0",
		HookPort:      "0",
		Runner:        runner,
		CreatePRFunc: func(ctx context.Context, wt, base, title, body string) (PRResult, error) {
			return PRResult{Number: "#77", URL: "https://github.com/example/demo/pull/77"}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewEngine failed: %v", err)
	}
	defer eng.Close()

	repo, err := eng.RegisterRepo(context.Background(), repoDir)
	if err != nil {
		t.Fatalf("RegisterRepo failed: %v", err)
	}

	th, err := eng.CreateThread(context.Background(), CreateThreadInput{
		RepoName:      repo.Name,
		WorkspaceMode: "main",
		Provider:      "claude",
		Prompt:        "Fix synthetic issue",
	})
	if err != nil {
		t.Fatalf("CreateThread failed: %v", err)
	}

	// Wait for approval gate to appear
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		snap := eng.Snapshot()
		if len(snap.Approvals) == 1 && snap.Approvals[0].ID == "appr-test-1" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(eng.Snapshot().Approvals) != 1 {
		t.Fatalf("expected pending approval gate")
	}

	// Approve via Engine API and verify agent finishes cleanly
	resAp, err := eng.ResolveApproval("appr-test-1", "approved")
	if err != nil || resAp.Decision != "approved" {
		t.Fatalf("ResolveApproval failed: %+v %v", resAp, err)
	}

	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		got, _ := eng.ThreadByID(th.ID)
		if got.Status == "ready" && len(got.Messages) == 2 && strings.Contains(got.Messages[1].Text, "All done!") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	got, _ := eng.ThreadByID(th.ID)
	if got.Status != "ready" || !strings.Contains(got.Messages[1].Text, "All done!") {
		t.Fatalf("expected completed reply, got status=%s msgs=%+v", got.Status, got.Messages)
	}

	// Modify file and verify single-file diff + path traversal rejection
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# demo\nadded line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.ThreadFileDiff(context.Background(), th.ID, "../etc/passwd"); err != ErrInvalidFilePath {
		t.Fatalf("expected ErrInvalidFilePath, got %v", err)
	}
	df, err := eng.ThreadFileDiff(context.Background(), th.ID, "README.md")
	if err != nil || df.Added != 1 {
		t.Fatalf("expected README.md +1 diff, got %+v err=%v", df, err)
	}

	// Create PR via injected func
	pr, err := eng.CreatePR(context.Background(), th.ID, "Synthetic PR", "")
	if err != nil || pr.Number != "#77" {
		t.Fatalf("CreatePR failed: %+v %v", pr, err)
	}
}

func TestCreateThreadUsesAdvertisedPermission(t *testing.T) {
	runner := &fakeRunner{}
	eng, err := NewEngine(Options{PrefsPath: filepath.Join(t.TempDir(), "prefs.json"), HookPort: "0", Runner: runner})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	found := false
	for _, item := range eng.Snapshot().Agents {
		if item.ID != "codex" {
			continue
		}
		for _, choice := range item.Permissions {
			if choice.ID == agent.ModeCodexReadOnly && choice.Label != "" {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("Codex read-only mode missing from catalog")
	}
	thread, err := eng.CreateThread(t.Context(), CreateThreadInput{
		WorkspaceMode: "quick", Provider: "codex", PermissionMode: "read-only", Prompt: "Review synthetic notes",
	})
	if err != nil {
		t.Fatal(err)
	}
	if thread.PermissionMode != agent.ModeCodexReadOnly || runner.lastReq.Mode != agent.ModeCodexReadOnly {
		t.Fatalf("permission mismatch: thread=%q run=%q", thread.PermissionMode, runner.lastReq.Mode)
	}
}

func TestEngineAgentsCatalogDirectoryListingAndQuickThread(t *testing.T) {
	tmp := t.TempDir()
	plainDir := filepath.Join(tmp, "aaa-notes")
	repoDir := filepath.Join(tmp, "zzz-repo")
	if err := os.MkdirAll(plainDir, 0o755); err != nil {
		t.Fatal(err)
	}
	initTempGitRepo(t, repoDir)

	eng, err := NewEngine(Options{
		PrefsPath: filepath.Join(tmp, "mycode", "preferences.json"),
		HostName:  "Test Host",
		Version:   "v0.5.0",
		HookPort:  "0",
		Runner:    &fakeRunner{},
	})
	if err != nil {
		t.Fatalf("NewEngine failed: %v", err)
	}
	defer eng.Close()

	// 1. Core Top-3 built-in agents are exposed in Snapshot.Agents by default
	// (migrated long-tail agents appear dynamically when their .mcpkg plugins are enabled).
	snap := eng.Snapshot()
	wantIDs := []string{"claude", "codex", "antigravity"}
	if len(snap.Agents) != len(wantIDs) {
		t.Fatalf("expected %d agents in catalog, got %d", len(wantIDs), len(snap.Agents))
	}
	for i, id := range wantIDs {
		if snap.Agents[i].ID != id {
			t.Fatalf("agent[%d] = %q, want %q", i, snap.Agents[i].ID, id)
		}
	}
	if got := NormalizeProvider(" MiMoCode "); got != "mimocode" {
		t.Fatalf("NormalizeProvider(MiMoCode) = %q", got)
	}
	for raw, want := range map[string]string{
		" factory-droid ":    "droid",
		" OMP ":              "ohmypi",
		"ohmypi":             "ohmypi",
		" CodeBuddy ":        "codebuddy",
		"GitHub Copilot CLI": "copilot",
		"Qwen Code":          "qwen",
		"kiro-cli":           "kiro",
		"Cline":              "cline",
		" Cursor-Agent ":     "cursor",
	} {
		if got := string(NormalizeProvider(raw)); got != want {
			t.Errorf("NormalizeProvider(%q) = %q, want %q", raw, got, want)
		}
	}

	// 2. ListDirectory marks git repos and sorts them before plain directories.
	listing, err := eng.ListDirectory(tmp)
	if err != nil {
		t.Fatalf("ListDirectory failed: %v", err)
	}
	if listing.CurrentPath != tmp || listing.IsGitRepo {
		t.Fatalf("unexpected listing root: %+v", listing)
	}
	if len(listing.Entries) < 2 {
		t.Fatalf("expected at least 2 entries, got %+v", listing.Entries)
	}
	if listing.Entries[0].Name != "zzz-repo" || !listing.Entries[0].IsGitRepo {
		t.Fatalf("expected git repo sorted first, got %+v", listing.Entries[0])
	}
	if listing.Entries[1].Name != "aaa-notes" || listing.Entries[1].IsGitRepo {
		t.Fatalf("expected plain dir second, got %+v", listing.Entries[1])
	}

	// 3. CreateThread using RepoPath auto-registers git repo & RefreshAllThreadDiffs computes stats.
	th, err := eng.CreateThread(context.Background(), CreateThreadInput{
		RepoPath:      repoDir,
		WorkspaceMode: "main",
		Provider:      "opencode",
		Prompt:        "Inspect synthetic repo",
	})
	if err != nil {
		t.Fatalf("CreateThread via RepoPath failed: %v", err)
	}
	if th.RepoName != "zzz-repo" || th.Provider != "opencode" {
		t.Fatalf("unexpected thread from RepoPath: %+v", th)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# demo\nline2\nline3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	eng.RefreshAllThreadDiffs(context.Background())
	updated, err := eng.ThreadByID(th.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Added != 2 || updated.Deleted != 0 {
		t.Fatalf("expected +2 -0 after RefreshAllThreadDiffs, got +%d -%d", updated.Added, updated.Deleted)
	}

	// 4. Quick chat thread without repository succeeds.
	quickTh, err := eng.CreateThread(context.Background(), CreateThreadInput{
		WorkspaceMode: "quick",
		Provider:      "hermes",
		Prompt:        "Quick synthetic question",
	})
	if err != nil {
		t.Fatalf("CreateThread quick mode failed: %v", err)
	}
	if quickTh.Workspace != "quick" || quickTh.Provider != "hermes" {
		t.Fatalf("unexpected quick thread: %+v", quickTh)
	}
}

func TestDeleteThreadRetainsWorktreeOnRefusal(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	initTempGitRepo(t, root)
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	prefs := config.DefaultPreferences()
	prefs.WorktreeRoot = t.TempDir()
	if err := storage.SaveSettings(prefsPath, prefs); err != nil {
		t.Fatal(err)
	}
	e, err := NewEngine(Options{PrefsPath: prefsPath})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	repo, err := e.RegisterRepo(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	thread, err := e.CreateThread(ctx, CreateThreadInput{RepoName: repo.ID, WorkspaceMode: "worktree", Provider: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(thread.WorktreePath, "draft.txt")
	if err := os.WriteFile(path, []byte("draft\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := e.DeleteThread(ctx, thread.ID, true, true); err == nil {
		t.Error("deletion unexpectedly succeeded")
	}
	if _, err := e.ThreadByID(thread.ID); err != nil {
		t.Fatalf("thread disappeared after refusal: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("draft disappeared after refusal: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "info", "exclude"), []byte("draft.txt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var ignored *git.WorktreeIgnoredError
	if err := e.DeleteThread(ctx, thread.ID, true, false); !errors.As(err, &ignored) || ignored.Count != 1 {
		t.Fatalf("expected confirmation for one ignored path, got %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("ignored file disappeared before confirmation: %v", err)
	}
	if err := e.DeleteThread(ctx, thread.ID, true, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(thread.WorktreePath); !os.IsNotExist(err) {
		t.Fatalf("worktree was not removed: %v", err)
	}
}

func initTempGitRepo(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %s (%v)", args, string(out), err)
		}
	}
	run("init", "-b", "main")
	run("config", "user.email", "test@example.com")
	run("config", "user.name", "Test Bot")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-m", "initial")
}

func TestRemoteQuestionReplyResumesActiveTurn(t *testing.T) {
	replies := make(chan string, 1)
	done := make(chan struct{})
	runner := &fakeRunner{onStart: func(_ context.Context, _ agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
		emit(agent.Event{Kind: agent.EventQuestions, QuestionID: "mock-question", Questions: []agent.QuestionItem{
			{Prompt: "Which color?", Options: []agent.QuestionOption{{Number: 1, Label: "Blue"}}},
		}})
		return agent.NewRunHandle(func() {}, done).WithUserInputResolver(func(id, answer string) bool {
			if id != "mock-question" {
				return false
			}
			replies <- answer
			return true
		}), nil
	}}
	engine, err := NewEngine(Options{Runner: runner})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	defer close(done)
	thread, err := engine.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "codex", Prompt: "Mock prompt"})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := engine.ThreadByID(thread.ID)
	if err != nil {
		t.Fatal(err)
	}
	questions := snapshot.Messages[len(snapshot.Messages)-1].Questions
	if len(questions) != 1 || snapshot.Status != "waiting" {
		t.Fatalf("pending question missing from thread detail: %+v", snapshot)
	}
	if pending := engine.Snapshot().Questions; len(pending) != 1 || pending[0].ID != questions[0].ID || pending[0].CreatedAt.IsZero() || pending[0].MessageID != snapshot.Messages[len(snapshot.Messages)-1].ID {
		t.Fatal("question identity mismatch")
	}
	if _, err := engine.SendMessage(t.Context(), thread.ID, SendMessageInput{Text: "Premature follow-up"}); !errors.Is(err, ErrQuestionPending) {
		t.Fatalf("message during live question returned %v", err)
	}
	answer := AnswerQuestionInput{Answers: []agent.QuestionAnswer{{Selected: []int{0}}}}
	if err := engine.AnswerQuestion(t.Context(), thread.ID, questions[0].ID, answer); err != nil {
		t.Fatal(err)
	}
	if len(engine.Snapshot().Questions) != 0 {
		t.Fatal("resolved question in pending snapshot")
	}
	if got := <-replies; got != "[1] Blue" {
		t.Fatalf("reply = %q", got)
	}
	if err := engine.AnswerQuestion(t.Context(), thread.ID, questions[0].ID, answer); !errors.Is(err, ErrQuestionClosed) {
		t.Fatalf("duplicate reply returned %v", err)
	}
}

func TestRemoteQuestionDisappearsOnStop(t *testing.T) {
	done := make(chan struct{})
	runner := &fakeRunner{onStart: func(_ context.Context, _ agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
		emit(agent.Event{Kind: agent.EventQuestions, QuestionID: "mock-question", Questions: []agent.QuestionItem{{Prompt: "Which color?"}}})
		return agent.NewRunHandle(func() {}, done), nil
	}}
	engine, err := NewEngine(Options{Runner: runner})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	defer close(done)
	thread, err := engine.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "codex", Prompt: "Mock prompt"})
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.CancelThread(thread.ID); err != nil {
		t.Fatal(err)
	}
	snapshot, err := engine.ThreadByID(thread.ID)
	if err != nil {
		t.Fatal(err)
	}
	if message := snapshot.Messages[len(snapshot.Messages)-1]; message.IsStreaming || len(message.Questions) != 0 {
		t.Fatalf("stopped turn still offers a question: %+v", message)
	}
}

func TestStoppedTurnCannotTakeOverNewTurnWhileStarting(t *testing.T) {
	starting := make(chan context.Context, 1)
	releaseStart := make(chan struct{})
	oldFinished := make(chan struct{})
	newFinished := make(chan struct{})
	closeOld := sync.OnceFunc(func() { close(oldFinished) })
	closeNew := sync.OnceFunc(func() { close(newFinished) })
	runner := &fakeRunner{onStart: func(ctx context.Context, req agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
		if req.Prompt == "First turn" {
			starting <- ctx
			<-releaseStart
			emit(agent.Event{Kind: agent.EventSession, SessionID: "stale-session"})
			emit(agent.Event{Kind: agent.EventError, Err: "stale error"})
			return agent.NewRunHandle(closeOld, oldFinished), nil
		}
		emit(agent.Event{Kind: agent.EventSession, SessionID: "current-session"})
		return agent.NewRunHandle(closeNew, newFinished), nil
	}}
	engine, err := NewEngine(Options{Runner: runner})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	defer closeOld()
	defer closeNew()
	thread, err := engine.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	firstReturn := make(chan error, 1)
	go func() {
		_, err := engine.SendMessage(t.Context(), thread.ID, SendMessageInput{Text: "First turn"})
		firstReturn <- err
	}()
	firstContext := <-starting
	stopErr := engine.CancelThread(thread.ID)
	_, sendErr := engine.SendMessage(t.Context(), thread.ID, SendMessageInput{Text: "Second turn"})
	close(releaseStart)
	if err := errors.Join(stopErr, sendErr, <-firstReturn); err != nil {
		t.Fatal(err)
	}
	snapshot, err := engine.ThreadByID(thread.ID)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Status != "running" || snapshot.SessionID != "current-session" {
		t.Errorf("stopped turn changed the active run: status = %q, session = %q", snapshot.Status, snapshot.SessionID)
	}
	if firstContext.Err() != context.Canceled {
		t.Errorf("stopping the launch left its context alive: %v", firstContext.Err())
	}
	if err := engine.CancelThread(thread.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-newFinished:
	default:
		t.Error("stopping the second turn did not reach its runner")
	}
}

func TestRemoteTextQuestionContinuesSession(t *testing.T) {
	const transcript = "Pick a value.\n\nWhich color?\n- [1] Red\n- [2] Blue\n\nThanks."
	runner := &fakeRunner{onStart: func(_ context.Context, req agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
		if req.SessionID == "" {
			emit(agent.Event{Kind: agent.EventSession, SessionID: "mock-session"})
			emit(agent.Event{Kind: agent.EventText, Text: transcript})
		}
		done := make(chan struct{})
		close(done)
		return agent.NewRunHandle(func() {}, done), nil
	}}
	engine, err := NewEngine(Options{Runner: runner})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	thread, err := engine.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "antigravity", Prompt: "Mock prompt"})
	if err != nil {
		t.Fatal(err)
	}
	engine.bgWG.Wait()
	snapshot, err := engine.ThreadByID(thread.ID)
	if err != nil {
		t.Fatal(err)
	}
	message := snapshot.Messages[len(snapshot.Messages)-1]
	if len(message.Questions) != 1 || message.Text != transcript {
		t.Fatalf("completed Antigravity question missing: %+v", message)
	}
	if before := message.Questions[0].BeforeText; before == nil || *before != "Pick a value." || message.Questions[0].AfterText != "Thanks." {
		t.Fatalf("question card did not preserve surrounding prose: %+v", message.Questions[0])
	}
	answer := AnswerQuestionInput{Answers: []agent.QuestionAnswer{{Selected: []int{1}}}}
	if err := engine.AnswerQuestion(t.Context(), thread.ID, message.Questions[0].ID, answer); err != nil {
		t.Fatal(err)
	}
	if req := runner.lastReq; req.SessionID != "mock-session" || req.Prompt != "[2] Blue" {
		t.Fatalf("question reply did not continue session: %+v", req)
	}
	if err := engine.AnswerQuestion(t.Context(), thread.ID, message.Questions[0].ID, answer); !errors.Is(err, ErrQuestionClosed) {
		t.Fatalf("duplicate reply returned %v", err)
	}
}

func TestRemoteProviderAndSettingsSurviveReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prefs.json")
	runner := &fakeRunner{onStart: func(_ context.Context, _ agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
		emit(agent.Event{Kind: agent.EventSession, SessionID: "mock-session"})
		done := make(chan struct{})
		close(done)
		return agent.NewRunHandle(func() {}, done), nil
	}}
	engine, err := NewEngine(Options{PrefsPath: path, Runner: runner})
	if err != nil {
		t.Fatal(err)
	}
	thread, err := engine.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "zcode"})
	if err != nil {
		t.Fatal(err)
	}
	if thread.Provider != "zcode" {
		t.Errorf("provider = %q, want zcode", thread.Provider)
	}
	if _, err := engine.UpdateThread(t.Context(), thread.ID, UpdateThreadInput{ModelID: "mock-id", ModelLabel: "Mock Label", Effort: "high"}); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.SendMessage(t.Context(), thread.ID, SendMessageInput{Text: "First message", PermissionMode: "plan_only"}); err != nil {
		t.Fatal(err)
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	reloaded, err := NewEngine(Options{PrefsPath: path, Runner: runner})
	if err != nil {
		t.Fatal(err)
	}
	defer reloaded.Close()
	got, err := reloaded.ThreadByID(thread.ID)
	if err != nil || got.Model != "Mock Label" || got.ModelID != "mock-id" || got.Effort != "high" {
		t.Fatalf("restored thread = %+v, error = %v", got, err)
	}
	if _, err := reloaded.SendMessage(t.Context(), thread.ID, SendMessageInput{Text: "Continue"}); err != nil {
		t.Fatal(err)
	}
	if req := runner.lastReq; req.Provider != agent.ProviderZCode || req.SessionID != "mock-session" ||
		req.Mode != agent.ModeZCodePlan || req.Model != "mock-id" || req.Effort != "high" {
		t.Fatalf("follow-up did not use the saved session settings: %+v", req)
	}
}

func TestSendMessageQueuesFollowUpsInOrder(t *testing.T) {
	type turn struct {
		req    agent.RunRequest
		ctx    context.Context
		finish func()
	}
	started := make(chan turn, 3)
	runner := &fakeRunner{onStart: func(ctx context.Context, req agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
		done := make(chan struct{})
		finish := sync.OnceFunc(func() { close(done) })
		emit(agent.Event{Kind: agent.EventSession, SessionID: "mock-session"})
		started <- turn{req, ctx, finish}
		return agent.NewRunHandle(finish, done), nil
	}}
	engine, err := NewEngine(Options{Runner: runner, PrefsPath: filepath.Join(t.TempDir(), "prefs.json")})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	thread, err := engine.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	send := func(in SendMessageInput) Message {
		t.Helper()
		msg, err := engine.SendMessage(t.Context(), thread.ID, in)
		if err != nil {
			t.Fatal(err)
		}
		return msg
	}
	next := func() turn {
		t.Helper()
		select {
		case run := <-started:
			return run
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for next turn")
			return turn{}
		}
	}
	send(SendMessageInput{Text: "First"})
	first := next()
	secondMessage := send(SendMessageInput{Text: "Second", Attachments: []AttachmentUpload{{Name: "mock.log", Data: []byte("synthetic")}}, QuotedFiles: []string{"sample.txt"}, PermissionMode: "plan_only"})
	send(SendMessageInput{Text: "Third"})
	snapshot, err := engine.ThreadByID(thread.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Messages) != 2 || first.ctx.Err() != nil {
		t.Fatalf("follow-ups replaced active turn: messages=%d, context=%v", len(snapshot.Messages), first.ctx.Err())
	}
	payload, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	var detail struct {
		Queued []Message `json:"queued_messages"`
	}
	if err := json.Unmarshal(payload, &detail); err != nil {
		t.Fatal(err)
	}
	if len(detail.Queued) != 2 || detail.Queued[0].ID != secondMessage.ID || detail.Queued[1].Text != "Third" {
		t.Fatalf("remote detail did not expose FIFO queue: %s", payload)
	}
	summary := engine.Snapshot().Threads[0]
	if len(summary.QueuedMessages) != 2 || summary.QueuedMessages[0].ID != secondMessage.ID || len(summary.Messages) != 0 {
		t.Fatalf("remote snapshot did not include the FIFO queue separately from the transcript: %+v", summary)
	}
	first.finish()
	second := next()
	if !strings.HasPrefix(second.req.Prompt, "Referenced files: sample.txt\n\nSecond\n\n[Attached file: ") || len(second.req.Files) != 1 || second.req.SessionID != "mock-session" || second.req.Mode != agent.NormalizePermissionMode(agent.ProviderCodex, ParsePermissionMode("plan_only")) {
		t.Fatalf("unexpected second turn: %+v", second.req)
	}
	if data, err := os.ReadFile(second.req.Files[0]); err != nil || string(data) != "synthetic" {
		t.Fatalf("queued attachment content: %q, %v", data, err)
	}
	snapshot, err = engine.ThreadByID(thread.ID)
	if err != nil || len(snapshot.Messages) != 4 || snapshot.Messages[2].ID != secondMessage.ID {
		t.Fatalf("queued message identity changed: %+v, %v", snapshot.Messages, err)
	}
	second.finish()
	if third := next(); third.req.Prompt != "Third" {
		t.Fatalf("unexpected third prompt: %q", third.req.Prompt)
	}
}

func TestCreateThreadUsesSelectedModelForInitialPrompt(t *testing.T) {
	runner := &fakeRunner{}
	engine, err := NewEngine(Options{Runner: runner})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()

	var input CreateThreadInput
	if err := json.Unmarshal([]byte(`{"workspace_mode":"quick","provider":"codex","model_label":"Mock Model","model_id":"mock-model","effort":"high","prompt":"Mock prompt"}`), &input); err != nil {
		t.Fatal(err)
	}
	thread, err := engine.CreateThread(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if thread.Model != "Mock Model" || thread.ModelID != "mock-model" || thread.Effort != "high" {
		t.Fatalf("unexpected model settings: %q / %q / %q", thread.Model, thread.ModelID, thread.Effort)
	}
	if req := runner.lastReq; req.Model != "mock-model" || req.Effort != "high" {
		t.Fatalf("initial prompt used %q / %q", req.Model, req.Effort)
	}
}

func TestRegisterNonGitAndMultiRepoFolder(t *testing.T) {
	ctx := context.Background()
	prefsPath := filepath.Join(t.TempDir(), "mycode", "preferences.json")
	eng, err := NewEngine(Options{PrefsPath: prefsPath, Runner: &fakeRunner{}})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	// 1. Plain non-Git folder registers cleanly and runs threads in main mode.
	plainDir := filepath.Join(t.TempDir(), "scratch-docs")
	if err := os.MkdirAll(plainDir, 0o755); err != nil {
		t.Fatal(err)
	}
	plainRepo, err := eng.RegisterRepo(ctx, plainDir)
	if err != nil {
		t.Fatalf("RegisterRepo(plainDir): %v", err)
	}
	if !plainRepo.NonGit || len(plainRepo.SubRepos) != 0 {
		t.Fatalf("expected plain NonGit repo, got %+v", plainRepo)
	}
	thPlain, err := eng.CreateThread(ctx, CreateThreadInput{
		RepoName:      plainRepo.ID,
		WorkspaceMode: "worktree", // should fall back to main for non-Git folders
		Provider:      "codex",
		Prompt:        "Inspect folder",
	})
	if err != nil {
		t.Fatalf("CreateThread(plain): %v", err)
	}
	if thPlain.Workspace != "main" || thPlain.WorktreePath != plainRepo.Path {
		t.Fatalf("expected plain folder thread in main mode at %q, got %+v", plainRepo.Path, thPlain)
	}
	if diffs, err := eng.RefreshThreadDiffs(ctx, thPlain.ID); err != nil || len(diffs) != 0 {
		t.Fatalf("expected empty diffs without error on plain folder, got diffs=%+v err=%v", diffs, err)
	}

	// 2. Multi-repo folder aggregates diffs from child repositories.
	multiDir := filepath.Join(t.TempDir(), "multi-suite")
	initTempGitRepo(t, filepath.Join(multiDir, "api"))
	initTempGitRepo(t, filepath.Join(multiDir, "web"))
	multiRepo, err := eng.RegisterRepo(ctx, multiDir)
	if err != nil {
		t.Fatalf("RegisterRepo(multiDir): %v", err)
	}
	if !multiRepo.NonGit || len(multiRepo.SubRepos) != 2 {
		t.Fatalf("expected multi-repo NonGit folder with 2 sub-repos, got %+v", multiRepo)
	}
	thMulti, err := eng.CreateThread(ctx, CreateThreadInput{
		RepoName:      multiRepo.ID,
		WorkspaceMode: "worktree",
		Provider:      "codex",
	})
	if err != nil {
		t.Fatalf("CreateThread(multi): %v", err)
	}
	if thMulti.Workspace != "main" || thMulti.WorktreePath != multiRepo.Path {
		t.Fatalf("expected multi-repo thread in main mode at %q, got %+v", multiRepo.Path, thMulti)
	}
	if err := os.WriteFile(filepath.Join(multiDir, "api", "README.md"), []byte("# demo\nchanged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	diffs, err := eng.RefreshThreadDiffs(ctx, thMulti.ID)
	if err != nil {
		t.Fatalf("RefreshThreadDiffs(multi): %v", err)
	}
	if len(diffs) != 1 || diffs[0].Path != "api/README.md" {
		t.Fatalf("expected aggregated api/README.md diff, got %+v", diffs)
	}
}

func TestRemoteTypedQuestionValidation(t *testing.T) {
	blank := AnswerQuestionInput{Answers: []agent.QuestionAnswer{{}}}
	if !blank.Validate([]agent.QuestionItem{{Required: true, TextInput: &agent.QuestionTextInput{}}}, true) {
		t.Fatal("empty text should be allowed for Pi")
	}
	if blank.Validate([]agent.QuestionItem{{Required: true}}, true) {
		t.Fatal("required answers still need input")
	}
	invalid := AnswerQuestionInput{Answers: []agent.QuestionAnswer{{Other: "1.5"}}}
	if invalid.Validate([]agent.QuestionItem{{Number: &agent.QuestionNumber{Integer: true}}}, true) {
		t.Fatal("fractional integer")
	}
}

func TestEngineUnreadLifecycle(t *testing.T) {
	type runControl struct {
		emit   func(agent.Event)
		finish func()
	}
	started := make(chan runControl, 4)
	runner := &fakeRunner{onStart: func(_ context.Context, _ agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
		done := make(chan struct{})
		finish := sync.OnceFunc(func() { close(done) })
		started <- runControl{emit: emit, finish: finish}
		return agent.NewRunHandle(finish, done), nil
	}}
	engine, err := NewEngine(Options{Runner: runner, PrefsPath: filepath.Join(t.TempDir(), "prefs.json")})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()

	thread, err := engine.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "codex"})
	if err != nil {
		t.Fatal(err)
	}

	nextRun := func() runControl {
		t.Helper()
		select {
		case rc := <-started:
			return rc
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for synthetic run")
			return runControl{}
		}
	}
	waitReady := func() Thread {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			cur, err := engine.ThreadByID(thread.ID)
			if err == nil && cur.Status == "ready" {
				return cur
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("timed out waiting for thread ready")
		return Thread{}
	}

	// 1. Cancelled turn must not mark thread unread.
	if _, err := engine.SendMessage(t.Context(), thread.ID, SendMessageInput{Text: "Run 1"}); err != nil {
		t.Fatal(err)
	}
	r1 := nextRun()
	r1.emit(agent.Event{Kind: agent.EventDone, Outcome: agent.TurnCancelled})
	r1.finish()
	if got := waitReady(); got.Unread {
		t.Fatal("cancelled turn should not mark thread unread")
	}

	// 2. Approval request marks thread unread, and sending a follow-up message clears unread.
	if _, err := engine.SendMessage(t.Context(), thread.ID, SendMessageInput{Text: "Run 2"}); err != nil {
		t.Fatal(err)
	}
	r2 := nextRun()
	r2.emit(agent.Event{
		Kind:             agent.EventApproval,
		ApprovalID:       "ap-synthetic",
		ToolLabel:        "Bash",
		ApprovalHeadline: "Run synthetic check",
	})
	cur, err := engine.ThreadByID(thread.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !cur.Unread || cur.Status != "waiting" {
		t.Fatalf("approval event = unread %v, status %q; want true, waiting", cur.Unread, cur.Status)
	}
	if _, err := engine.ResolveApproval("ap-synthetic", "approved"); err != nil {
		t.Fatal(err)
	}
	r2.finish()
	_ = waitReady()

	if _, err := engine.SendMessage(t.Context(), thread.ID, SendMessageInput{Text: "Run 3"}); err != nil {
		t.Fatal(err)
	}
	cur, err = engine.ThreadByID(thread.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cur.Unread {
		t.Fatal("sending a message should clear unread")
	}
	r3 := nextRun()
	r3.emit(agent.Event{
		Kind:       agent.EventQuestions,
		QuestionID: "q-synthetic",
		Questions:  []agent.QuestionItem{{Prompt: "Choose a synthetic option"}},
	})
	cur, err = engine.ThreadByID(thread.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !cur.Unread {
		t.Fatal("question event should mark thread unread")
	}
	r3.finish()
}

func TestAsyncQuestionQueuesWithoutBlocking(t *testing.T) {
	done := make(chan struct{})
	runner := &fakeRunner{onStart: func(_ context.Context, _ agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
		emit(agent.Event{Kind: agent.EventQuestions, AsyncQuestionID: "mock-async", Questions: []agent.QuestionItem{{Prompt: "Mock color?", Options: []agent.QuestionOption{{Label: "Blue"}}}}})
		return agent.NewRunHandle(func() {}, done), nil
	}}
	engine, err := NewEngine(Options{Runner: runner})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	defer close(done)
	th, err := engine.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "codex", Prompt: "Mock prompt"})
	if err != nil {
		t.Fatal(err)
	}
	snap, _ := engine.ThreadByID(th.ID)
	m := snap.Messages[len(snap.Messages)-1]
	if len(m.Questions) != 1 || m.hasPendingQuestion() || snap.Status != "running" {
		t.Fatal("async question missing or blocking")
	}
	in := AnswerQuestionInput{Answers: []agent.QuestionAnswer{{Selected: []int{0}}}}
	if err := engine.AnswerQuestion(t.Context(), th.ID, m.Questions[0].ID, in); err != nil {
		t.Fatal(err)
	}
	if err := engine.AnswerQuestion(t.Context(), th.ID, m.Questions[0].ID, in); !errors.Is(err, ErrQuestionClosed) {
		t.Fatal("accepted duplicate")
	}
	snap, _ = engine.ThreadByID(th.ID)
	if len(snap.QueuedMessages) != 1 || snap.QueuedMessages[0].Text != "> Mock color?\n\nBlue" {
		t.Fatalf("queue: %+v", snap.QueuedMessages)
	}
}

func TestAsyncQuestionExpiresOnNextTurn(t *testing.T) {
	runner := &fakeRunner{onStart: func(_ context.Context, req agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
		if req.Prompt == "mock-first" {
			emit(agent.Event{Kind: agent.EventQuestions, AsyncQuestionID: "mock", Questions: []agent.QuestionItem{{Prompt: "Mock choice?"}}})
		}
		done := make(chan struct{})
		close(done)
		return agent.NewRunHandle(nil, done), nil
	}}
	engine, err := NewEngine(Options{Runner: runner})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	th, err := engine.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "codex", Prompt: "mock-first"})
	if err != nil {
		t.Fatal(err)
	}
	engine.bgWG.Wait()
	first, _ := engine.ThreadByID(th.ID)
	if len(first.Messages[1].Questions) != 1 {
		t.Fatal("lost optional question at completion")
	}
	if _, err := engine.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "mock-next"}); err != nil {
		t.Fatal(err)
	}
	engine.bgWG.Wait()
	second, _ := engine.ThreadByID(th.ID)
	if len(second.Messages[1].Questions) != 0 || len(first.Messages[1].Questions) != 1 {
		t.Fatal("stale actions or mutated prior snapshot")
	}
}

func TestAsyncQuestionTimeline(t *testing.T) {
	for _, withTool := range []bool{false, true} {
		m := Message{ID: "mock-turn", Role: "assistant", Text: "Mock intro."}
		add := func(id, prompt string) {
			echo := prompt + "\n- Mock choice"
			m.Text += "\n\n" + echo
			m.AddAsyncQuestion(id, []agent.QuestionItem{{Prompt: prompt}}, echo, len(m.Text))
		}
		add("first", "Mock one?")
		if withTool {
			m.Tools = []ToolCall{{ID: "mock-tool", Kind: "command", TextOffset: len(m.Text)}}
			m.TimelineRecorded = true
		}
		m.Text += "\n\nMock middle."
		add("second", "Mock two?")
		m.Text += "\n\nMock end."
		presentMessage(&m)
		data, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		var wire Message
		if err = json.Unmarshal(data, &wire); err != nil {
			t.Fatal(err)
		}
		var parts []string
		for _, entry := range wire.Timeline {
			switch entry.Kind {
			case "text":
				parts = append(parts, entry.Text)
			case "question":
				parts = append(parts, entry.QuestionID)
			case "activity":
				parts = append(parts, entry.Tools[0].ID)
			}
		}
		want := "Mock intro.|first|Mock middle.|second|Mock end."
		if withTool {
			want = "Mock intro.|first|mock-tool|Mock middle.|second|Mock end."
		}
		if wire.Text != m.Text || len(wire.Questions) != 2 || strings.Join(parts, "|") != want {
			t.Errorf("unexpected timeline with tool=%t: %q", withTool, parts)
		}
	}
}
