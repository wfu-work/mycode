package mycodeui

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/contract/plugin"
	"mycode/internal/pluginhost"
	"mycode/internal/pluginhost/signing"
)

func TestLiveTasksPluginEndToEndTopBarPopoverJumpAndStop(t *testing.T) {
	ctx := context.Background()
	pluginDir, err := filepath.Abs(filepath.Join("..", "..", "plugins", "live-tasks"))
	if err != nil {
		t.Fatal(err)
	}
	binPath := filepath.Join(t.TempDir(), "mycode-live-tasks")
	cmd := exec.CommandContext(ctx, "go", "build", "-o", binPath, ".")
	cmd.Dir = pluginDir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build live-tasks plugin: %v\n%s", err, string(out))
	}
	binBytes, err := os.ReadFile(binPath)
	if err != nil {
		t.Fatal(err)
	}
	rawManifest, err := os.ReadFile(filepath.Join(pluginDir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var mf plugin.Manifest
	if err := json.Unmarshal(rawManifest, &mf); err != nil {
		t.Fatal(err)
	}
	pub, priv, err := signing.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(binBytes)
	mf.FilesSHA256 = map[string]string{mf.Entrypoint: hex.EncodeToString(sum[:])}
	if err := signing.SignManifest(&mf, priv); err != nil {
		t.Fatal(err)
	}
	archiveBytes, _, err := signing.BuildArchiveBytes(mf, []signing.PackageFile{
		{Name: mf.Entrypoint, Data: binBytes, Mode: 0o755},
	})
	if err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(t.TempDir(), "mycode-live-tasks.mcpkg")
	if err := os.WriteFile(archivePath, archiveBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	app, tester := newHeadlessApp(false, "zh-Hans")
	app.ShowDiff = false
	app.RightPanel.Visible = false

	// Normalize pre-seeded demo threads to idle so live counts reflect our 3 test sessions cleanly.
	for _, existing := range app.Threads {
		if existing == nil {
			continue
		}
		existing.Status = StatusReady
		existing.runningMessage = nil
		for _, m := range existing.Messages {
			if m == nil {
				continue
			}
			m.ThinkingLive = false
			for _, ap := range m.Approvals {
				if ap != nil {
					ap.State = ApprovalApproved
				}
			}
		}
	}

	// Seed 3 threads across projects:
	// 1) Active running thread with live command + 2 subagents (1 running, 1 done) + speed/context
	// 2) Background running thread with 1 running subagent + Stop handle
	// 3) Waiting-approval thread
	th1 := app.activeThread()
	if th1 == nil {
		t.Fatal("expected active thread")
	}
	th1.Title = "Desktop Plugin Architecture Planning"
	th1.Status = StatusRunning
	th1.StartedAt = time.Now().Add(-36 * time.Second)
	th1.ContextUsed = 160000
	th1.ContextWindow = 512000
	th1Live := &Message{
		ID:           "msg-lt-1",
		ThinkingLive: true,
		startedAt:    time.Now().Add(-36 * time.Second),
		Usage:        &MessageUsage{TokensPerSec: 23.7},
		Tools: &ToolCallGroup{
			ID:   "tg-lt-1",
			Open: true,
			Items: []*ToolCallItem{
				{ID: "cmd-1", Kind: "command", Label: "run_command", Summary: "go test ./internal/ui/...", Running: true},
				{ID: "sub-1", Kind: "subagent", Target: "Codebase Researcher", Detail: "Inspecting pluginhost callbacks", Running: true},
				{ID: "sub-2", Kind: "subagent", Target: "Visual QA", Detail: "Audited 4 screenshots", Meta: "3.2s"},
			},
		},
	}
	th1.Messages = append(th1.Messages, th1Live)
	th1.runningMessage = th1Live

	th2Cancelled := false
	th2Live := &Message{
		ID:           "msg-lt-2",
		ThinkingLive: true,
		startedAt:    time.Now().Add(-18 * time.Minute),
		Usage:        &MessageUsage{TokensPerSec: 33.1},
		Reasoning:    &ReasoningBlock{Steps: []string{"Repository analysis confirms zero-CGO pure Go architecture..."}},
		Tools: &ToolCallGroup{
			ID:   "tg-lt-2",
			Open: true,
			Items: []*ToolCallItem{
				{ID: "sub-3", Kind: "subagent", Target: "Image Generator", Detail: "Generating multi-agent emblem", Running: true},
			},
		},
	}
	th2 := &Thread{
		ID:             "th-live-bg",
		RepoID:         th1.RepoID,
		Title:          "项目分析与评估",
		Provider:       ProviderAntigravity,
		ModelLabel:     "Gemini 4",
		Status:         StatusRunning,
		StartedAt:      time.Now().Add(-18 * time.Minute),
		ContextUsed:    64000,
		ContextWindow:  512000,
		Messages:       []*Message{th2Live},
		runningMessage: th2Live,
		RunHandle:      agent.NewRunHandle(func() { th2Cancelled = true }, make(chan struct{})),
	}
	th3 := &Thread{
		ID:         "th-live-wait",
		RepoID:     th1.RepoID,
		Title:      "发布前检查与推送",
		Provider:   ProviderClaude,
		ModelLabel: "Claude Opus",
		Status:     StatusWaiting,
		StartedAt:  time.Now().Add(-2 * time.Minute),
		Messages: []*Message{
			{
				ID: "msg-lt-3",
				Approvals: []*ApprovalCard{
					{ID: "ap-1", Risk: "high", Headline: "Run git push -u origin main", State: ApprovalPending},
				},
			},
		},
	}
	app.Threads = append(app.Threads, th2, th3)

	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir:              t.TempDir(),
		Role:                 plugin.RoleDesktop,
		TrustedKeys:          []ed25519.PublicKey{pub},
		SessionProvider:      app.SessionSnapshot,
		LiveSessionsProvider: app.LiveSessionsSnapshot,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()
	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if _, err := mgr.InstallFromFile(ctx, archivePath, pluginhost.InstallOptions{
		Source:             "official",
		GrantedPermissions: mf.Permissions,
		HasGrantedOverride: true,
		Enable:             true,
		RequireSignature:   true,
	}); err != nil {
		t.Fatalf("InstallFromFile: %v", err)
	}

	// Verify permission guard on ListLiveSessions for a plugin lacking session.read.
	if err := mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:                 "test-no-session-read-live",
		Enabled:            true,
		Verified:           true,
		Manifest:           plugin.Manifest{ID: "test-no-session-read-live", Version: "1.0.0", Runtime: plugin.RuntimeInProcess},
		GrantedPermissions: []plugin.Permission{plugin.PermUISlot},
	}, &pluginhost.InProcessHandler{}); err != nil {
		t.Fatalf("RegisterInProcessPlugin: %v", err)
	}
	if _, permErr := mgr.HostCallbacks().ListLiveSessions(ctx, "test-no-session-read-live"); !errors.Is(permErr, plugin.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied without session.read, got %v", permErr)
	}

	app.AttachPluginManager(mgr)
	app.Sync()
	tester.Frame()

	// 1. Topbar capsule renders "2 运行 · 2 子 · 1 待审".
	if !tester.HasText("2 运行 · 2 子 · 1 待审") {
		t.Fatalf("expected live tasks topbar capsule, got texts: %v", tester.Texts())
	}

	// 2. Click topbar capsule -> opens floating "实时运行会话" popover.
	if err := tester.Click("2 运行 · 2 子 · 1 待审"); err != nil {
		t.Fatalf("click topbar live tasks capsule: %v", err)
	}
	tester.Frame()
	if !app.pluginUI.popover.Open || app.pluginUI.popover.PluginID != "mycode-live-tasks" {
		t.Fatalf("expected mycode-live-tasks popover open, got %+v", app.pluginUI.popover)
	}
	for _, want := range []string{"2 运行中 · 2 子代理 · 1 待审批", "Desktop Plugin Architecture Planning", "acme/api-server · 23.7 t/s · 31%", "Codebase Researcher", "项目分析与评估", "Image Generator", "发布前检查与推送"} {
		if !tester.HasText(want) {
			t.Fatalf("expected %q inside live tasks popover, got texts: %v", want, tester.Texts())
		}
	}

	// Capture Light & Dark Visual QA screenshots of the open popover.
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(240 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "live-tasks-popover-light-zh.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		tester.Advance(240 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "live-tasks-popover-dark-zh.png"), tester.Image())
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
		tester.Advance(240 * time.Millisecond)
	}

	// Capture the full-screen monitor page while all 3 sessions are active (no toast overlap).
	app.ClosePluginPopover()
	ptab := app.OpenPluginTab("mycode-live-tasks", "monitor")
	if ptab == nil {
		t.Fatal("expected mycode-live-tasks monitor page tab")
	}
	app.Sync()
	tester.Frame()
	if !tester.HasText("运行中主会话") || !tester.HasText("工作区会话总数") || !tester.HasText("Desktop Plugin Architecture Planning") {
		t.Fatalf("expected full-screen monitor page KPIs and live sessions, got texts: %v", tester.Texts())
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(240 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "live-tasks-page-light-zh.png"), tester.Image())
	}

	// Switch back to th1 and reopen the popover to verify one-click Stop and session jump.
	app.selectThread(th1.ID)
	app.Sync()
	tester.Frame()
	if err := tester.Click("2 运行 · 2 子 · 1 待审"); err != nil {
		t.Fatalf("reopen topbar live tasks popover: %v", err)
	}
	tester.Frame()

	// 3. One-click Stop on th2 cancels its RunHandle & updates status to Ready.
	app.dispatchPluginUIEvent(
		app.pluginViewState("popover:mycode-live-tasks:popover:live_tasks", "mycode-live-tasks", "popover:live_tasks"),
		"mycode-live-tasks",
		"popover:live_tasks",
		"stop_thread:"+th2.ID,
		app.ActiveThreadID,
		nil,
	)
	app.Sync()
	tester.Frame()
	if !th2Cancelled || th2.Status != StatusReady || th2.RunHandle != nil {
		t.Fatalf("expected th2 stopped cleanly, cancelled=%v status=%v handle=%v", th2Cancelled, th2.Status, th2.RunHandle)
	}
	if !tester.HasText("1 运行 · 1 子 · 1 待审") {
		t.Fatalf("expected topbar capsule updated after stop, got texts: %v", tester.Texts())
	}

	// 4. Clicking a session in the popover jumps to that thread and closes the popover.
	if err := tester.Click("发布前检查与推送"); err != nil {
		t.Fatalf("click waiting session in popover: %v", err)
	}
	tester.Frame()
	if app.ActiveThreadID != th3.ID {
		t.Fatalf("expected ActiveThreadID=%q after jump, got %q", th3.ID, app.ActiveThreadID)
	}
	if app.pluginUI.popover.Open {
		t.Fatalf("expected popover closed after jumping to session")
	}

	// 5. When all threads become idle, topbar capsule gently shows "0 运行".
	th1.Status = StatusReady
	th1.runningMessage = nil
	th1Live.ThinkingLive = false
	for _, it := range th1Live.Tools.Items {
		it.Running = false
	}
	th3.Status = StatusReady
	th3.Messages[0].Approvals[0].State = ApprovalApproved
	app.scheduleTopBarPluginRefresh()
	app.Sync()
	tester.Frame()

	if !tester.HasText("0 运行") {
		t.Fatalf("expected soft idle capsule '0 运行', got texts: %v", tester.Texts())
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		// Advance past the transient stop toast so the idle capture is uncluttered.
		tester.Advance(4500 * time.Millisecond)
		tester.Frame()
		savePNG(t, filepath.Join(dir, "live-tasks-idle-light-zh.png"), tester.Image())
	}
}
