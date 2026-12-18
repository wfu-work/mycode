package mycodeui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/storage"

	"github.com/egoist/mygo/ui"
)

type featureCaptureRunner struct {
	reqs     []agent.RunRequest
	failFork bool
}

func (r *featureCaptureRunner) Start(_ context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	r.reqs = append(r.reqs, req)
	if r.failFork && req.ForkSession {
		return nil, errors.New("synthetic fork failure")
	}
	done := make(chan struct{})
	close(done)
	if onEvent != nil {
		onEvent(agent.Event{Kind: agent.EventSession, SessionID: "sess-captured-1"})
		onEvent(agent.Event{Kind: agent.EventCommands, Commands: []agent.SlashCommand{
			{Name: "deploy", Description: "Deploy preview"},
		}})
		onEvent(agent.Event{Kind: agent.EventSessionInfo, SessionTitle: "Auto Generated Title"})
		onEvent(agent.Event{Kind: agent.EventText, Text: "Done."})
		onEvent(agent.Event{Kind: agent.EventSuggestions, Suggestions: []string{"Add tests next"}})
		onEvent(agent.Event{Kind: agent.EventUsage, Usage: &agent.UsageStats{
			InputTokens:   8000,
			OutputTokens:  2000,
			TotalTokens:   10000,
			ContextUsed:   10000,
			ContextWindow: 200000,
			CostUSD:       0.02,
		}})
		onEvent(agent.Event{Kind: agent.EventTurnCompleted})
		onEvent(agent.Event{Kind: agent.EventDone})
	}
	return agent.NewRunHandle(func() {}, done), nil
}

func TestSessionTitleFollowsThreadAcrossRenameAndRestore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "preferences.json")
	prefs := config.DefaultPreferences()
	prefs.Onboarded = true
	prefs.Threads = []config.SavedThread{{
		ID: "th-301", Title: "Sample prompt", SessionID: "session-a", Workspace: "quick", Provider: "codex",
	}}
	app := NewApp()
	app.DisableLiveTerminal()
	app.ApplyPreferences(path, prefs)
	tester := ui.NewTester(app.View, 1320, 840)
	tester.SetLocale("en")
	th := app.activeThread()
	update := func(id, title string) {
		app.applyAgentEvent(th, &Message{}, agent.Event{Kind: agent.EventSessionInfo, SessionID: id, SessionTitle: title}, nil, false)
		tester.Frame()
	}
	check := func(want string) {
		t.Helper()
		if _, ok := tester.Find("Tab " + want); !ok {
			t.Errorf("tab title = %q, want %q", app.tabTitle("en", app.activeTab()), want)
		}
		if _, ok := tester.Find(want); !ok || !threadMatchesSidebarFilter(th, 0, strings.ToLower(want)) {
			t.Errorf("sidebar missing %q", want)
		}
		app.CommandPalette.Query = want
		if items := app.buildCommandPaletteItems(); len(items) == 0 || items[0].label != want {
			t.Errorf("command palette missing %q", want)
		}
		if got := app.threadNotificationTaskTitle(th, "Codex"); got != want {
			t.Errorf("notification title = %q, want %q", got, want)
		}
	}
	update("session-a", "  Sample\n  parser  ")
	update("session-b", "Different task")
	update("session-a", "  ")
	check("Sample parser")

	app.startRenameTab("en", app.focusedPane(), app.activeTab())
	app.RenameTab.Draft = "Pinned name"
	app.commitRenameTab()
	app.ThemeMode = 2
	app.Sync()
	update("session-a", "New suggestion")
	check("Pinned name")
	app.closeTab(app.focusedPane(), 0)
	app.Close()

	loaded, err := storage.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	app = NewApp()
	app.DisableLiveTerminal()
	defer app.Close()
	app.ApplyPreferences(path, loaded)
	app.openThreadInPane(app.focusedPane(), "th-301")
	th = app.threadByID("th-301")
	tester = ui.NewTester(app.View, 1320, 840)
	tester.SetLocale("en")
	check("Pinned name")
	app.startRenameTab("en", app.focusedPane(), app.activeTab())
	app.RenameTab.Draft = ""
	app.commitRenameTab()
	tester.Frame()
	check("New suggestion")
}

func TestSessionTitleOnRenamedBlankTab(t *testing.T) {
	app, _ := newHeadlessApp(false, "en")
	defer app.Close()
	pane := app.focusedPane()
	tab := app.openBlankTabInMode(pane, NewSessionQuick)
	tab.NewPrompt = "Sample\n  prompt"
	app.startRenameTab("en", pane, tab)
	app.RenameTab.Draft = "Chosen title"
	app.commitRenameTab()
	app.createThreadInTab(pane, tab)
	th := app.threadByID(tab.ThreadID)
	if th == nil || th.Title != "Sample prompt" {
		t.Fatalf("missing single-line fallback for %q", tab.ThreadID)
	}
	app.applyAgentEvent(th, &Message{}, agent.Event{Kind: agent.EventSessionInfo, SessionTitle: "Suggested title"}, nil, false)
	if title, _ := sessionDisplayLabel(th, ""); title != "Chosen title" {
		t.Fatalf("sidebar title = %q", title)
	}
}

func TestSessionTitleRestoresExistingTabName(t *testing.T) {
	prefs := config.DefaultPreferences()
	prefs.Threads = []config.SavedThread{{ID: "th-401", Title: "Sample prompt", Workspace: "quick", Provider: "pi"}}
	prefs.ChatLayout = &config.SavedPane{Tabs: []config.SavedTab{{ThreadID: "th-401", Title: "User choice"}}}
	app := NewApp()
	app.DisableLiveTerminal()
	defer app.Close()
	path := filepath.Join(t.TempDir(), "preferences.json")
	if err := storage.SaveSettings(path, prefs); err != nil {
		t.Fatal(err)
	}
	loaded, err := storage.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	app.ApplyPreferences(path, loaded)
	th := app.threadByID("th-401")
	app.applyAgentEvent(th, &Message{}, agent.Event{Kind: agent.EventSessionInfo, SessionTitle: "Agent choice"}, nil, false)
	if title, _ := sessionDisplayLabel(th, ""); title != "User choice" {
		t.Fatalf("restored sidebar title = %q", title)
	}
}

func TestUIContextWindowSuggestionsSlashCommandsAndFork(t *testing.T) {
	app := NewApp()
	app.DisableNextPrompt = true // Legacy suggestion chips alongside the slash menu.
	app.DisableLiveTerminal()
	app.ShowOnboarding = false
	app.LocaleOverride = "en"
	runner := &featureCaptureRunner{}
	app.Runner = runner

	th := &Thread{
		ID:         "th-feat-1",
		Title:      "feat/demo",
		Branch:     "feat/demo",
		Workspace:  WorkspaceQuick,
		Provider:   ProviderClaude,
		ModelLabel: "Claude",
		Mode:       agent.ModeClaudeAuto,
		Status:     StatusReady,
		IsDemo:     false,
	}
	app.Threads = []*Thread{th}
	app.ActiveThreadID = th.ID
	app.resetChatPanes()
	app.CLIStatus = map[agent.Provider]agent.CLIStatus{
		agent.ProviderClaude: {Provider: agent.ProviderClaude, Binary: "claude", Installed: true},
	}

	tester := ui.NewTester(app.View, 1280, 820)
	defer app.Close()
	app.Sync()
	tester.Frame()

	// Dispatch a turn with a non-image file attachment and verify events populate thread/message.
	app.dispatchPromptToThread(app.Panes[0].Tabs[0], th, "Check this file", nil, []Attachment{
		{ID: "att-1", Name: "README.md", Path: "/tmp/synthetic-readme.md", IsImage: false},
	})
	if th.RunHandle != nil {
		<-th.RunHandle.Done()
	}
	tester.Frame()

	if len(runner.reqs) != 1 || len(runner.reqs[0].Files) != 1 || runner.reqs[0].Files[0] != "/tmp/synthetic-readme.md" {
		t.Fatalf("expected non-image file passed in req.Files, got %+v", runner.reqs)
	}
	if th.Title != "Auto Generated Title" {
		t.Fatalf("unexpected thread title: %q", th.Title)
	}
	if len(th.AvailableCommands) != 1 || th.AvailableCommands[0].Name != "deploy" {
		t.Fatalf("expected EventCommands stored on thread, got %+v", th.AvailableCommands)
	}
	if th.ContextUsed != 10000 || th.ContextWindow != 200000 {
		t.Fatalf("expected thread context window updated, got %d/%d", th.ContextUsed, th.ContextWindow)
	}

	lastMsg := th.Messages[len(th.Messages)-1]
	summary := app.formatUsageSummary(lastMsg.Usage)
	if !strings.Contains(summary, "Total 10.0k") || !strings.Contains(summary, "In 8.0k") || !strings.Contains(summary, "Out 2.0k") || !strings.Contains(summary, "Cache 0 (0% hit)") {
		t.Fatalf("expected total/input/output/cache breakdown in usage summary, got %q", summary)
	}
	if tip := app.formatUsageTooltip(lastMsg.Usage); !strings.Contains(tip, "Context 10.0k/200.0k (5%)") {
		t.Fatalf("expected context window detail in usage tooltip, got %q", tip)
	}
	if len(lastMsg.Suggestions) != 1 || lastMsg.Suggestions[0] != "Add tests next" {
		t.Fatalf("expected prompt suggestions on message, got %+v", lastMsg.Suggestions)
	}

	// Verify slash command filtering includes both dynamic ACP commands and built-in commands.
	cmds := filterSlashCommands(app.slashCommandsForThread(app.Panes[0], app.Panes[0].Tabs[0], th), "/")
	if len(cmds) < 4 {
		t.Fatalf("expected dynamic + built-in slash commands, got %+v", cmds)
	}
	if matches := filterSlashCommands(app.slashCommandsForThread(app.Panes[0], app.Panes[0].Tabs[0], th), "/dep"); len(matches) != 1 || matches[0].Name != "deploy" {
		t.Fatalf("expected /dep to match deploy command, got %+v", matches)
	}

	// Trigger slash menu rendering in Light and Dark modes without duplicate-key panics.
	tab := app.Panes[0].Tabs[0]
	tab.ComposerInput = "/"
	tab.ensureComposerSig().Set("/")
	app.ThemeMode = 1
	app.Sync()
	tester.Frame()
	if !tester.HasText("/deploy") || !tester.HasText("/compact") || !tester.HasText("Add tests next") {
		t.Fatalf("expected slash menu (/deploy, /compact) and suggestion chip rendered in frame")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "slash-commands-light.png"), tester.Image())
	}
	app.ThemeMode = 2
	app.Sync()
	tester.Frame()
	tester.Advance(260 * time.Millisecond)

	// A command update must refresh an already-open menu and preserve CLI spelling.
	app.applyAgentEvent(th, lastMsg, agent.Event{Kind: agent.EventCommands, Commands: []agent.SlashCommand{{Name: "Mock:Check"}}}, nil, false)
	tester.Frame()
	if tester.HasText("/deploy") || !tester.HasText("/Mock:Check") {
		t.Fatal("slash menu did not refresh with the updated command list")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "slash-commands-dark.png"), tester.Image())
	}
	if err := tester.Click("/Mock:Check"); err != nil {
		t.Fatal(err)
	}
	if tab.ComposerInput != "/Mock:Check " {
		t.Fatalf("command selection = %q", tab.ComposerInput)
	}
	tab.ComposerInput += "sample arguments"
	app.sendMessageInTab(app.Panes[0], tab)
	if th.RunHandle != nil {
		<-th.RunHandle.Done()
	}
	tester.Frame()
	if len(runner.reqs) != 2 || runner.reqs[1].Prompt != "/Mock:Check sample arguments" {
		t.Fatalf("command did not reach the runner with its original spelling and arguments: %+v", runner.reqs)
	}
	app.applyAgentEvent(th, lastMsg, agent.Event{Kind: agent.EventCommands}, nil, false)
	if len(th.AvailableCommands) != 0 {
		t.Fatal("empty command update did not clear the old list")
	}

	// Fork the conversation and verify the first turn passes ForkSession=true.
	forked := app.forkThreadToNewTab(app.Panes[0], th)
	if forked == nil || !forked.ForkPending || forked.SessionID != "sess-captured-1" {
		t.Fatalf("expected forked thread with ForkPending=true and inherited SessionID, got %+v", forked)
	}
	runner.failFork = true
	app.dispatchPromptToThread(app.activeTab(), forked, "Explore alternative", nil, nil)
	if forked.RunHandle != nil {
		<-forked.RunHandle.Done()
	}
	tester.Frame()
	if !forked.ForkPending {
		t.Fatal("expected the failed fork to stay pending for retry")
	}
	runner.failFork = false
	app.dispatchPromptToThread(app.activeTab(), forked, "Explore alternative", nil, nil)
	if forked.RunHandle != nil {
		<-forked.RunHandle.Done()
	}
	tester.Frame()

	if len(runner.reqs) != 4 || !runner.reqs[3].ForkSession || runner.reqs[3].SessionID != "sess-captured-1" {
		t.Fatalf("expected retry to fork the source session, got %+v", runner.reqs)
	}
	if forked.ForkPending {
		t.Fatal("expected ForkPending cleared after first forked turn")
	}
}

func TestSlashCommandMenuForEveryAgent(t *testing.T) {
	app := NewApp()
	app.DisableLiveTerminal()
	defer app.Close()
	for _, model := range availableModels {
		t.Run(string(model.Provider), func(t *testing.T) {
			th := &Thread{Provider: model.Provider, AvailableCommands: []agent.SlashCommand{{Name: "example-command"}}}
			commands := app.slashCommandsForThread(nil, nil, th)
			if matches := filterSlashCommands(commands, "/example-command"); len(matches) != 1 || matches[0].Name != "example-command" {
				t.Fatalf("advertised command missing from menu: %+v", commands)
			}
			if matches := filterSlashCommands(commands, "/review"); len(matches) != 1 || matches[0].Name != "review" {
				t.Fatalf("review command missing from menu: %+v", commands)
			}
			supportsCompact := model.Provider == ProviderCodex || model.Provider == ProviderPi || model.Provider == ProviderClaude
			if matches := filterSlashCommands(commands, "/compact"); (len(matches) > 0) != supportsCompact {
				t.Fatalf("unexpected compact entry for %s: %+v", model.Provider, matches)
			}
		})
	}
}

func TestSlashReviewDispatch(t *testing.T) {
	app := NewApp()
	app.DisableLiveTerminal()
	defer app.Close()
	runner := &featureCaptureRunner{}
	app.Runner = runner
	for _, tc := range []struct {
		name     string
		provider Provider
		commands []agent.SlashCommand
		want     string
	}{
		{name: "fallback", provider: ProviderZCode, want: "Review the changes on the current branch."},
		{name: "advertised", provider: ProviderOpenCode, commands: []agent.SlashCommand{{Name: "review"}}, want: "/review example"},
		{name: "native", provider: ProviderCodex, want: "/review example"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			th := &Thread{ID: tc.name, Provider: tc.provider, Workspace: WorkspaceQuick, AvailableCommands: tc.commands}
			app.Threads = []*Thread{th}
			app.dispatchPromptToThread(nil, th, "/review example", nil, nil)
			<-th.RunHandle.Done()
			prompt := runner.reqs[len(runner.reqs)-1].Prompt
			if !strings.HasPrefix(prompt, tc.want) || !strings.HasSuffix(prompt, "example") || th.Messages[0].Text != "/review example" {
				t.Fatalf("review prompt = %q, visible command = %q, want prefix %q", prompt, th.Messages[0].Text, tc.want)
			}
		})
	}
}

func TestACPCLIPermissionPicker(t *testing.T) {
	for _, tc := range []struct {
		provider Provider
		label    string
		mode     agent.PermissionMode
		theme    int
	}{
		{ProviderOhMyPi, "Plan", agent.ModePlan, 1},
		{ProviderCodeBuddy, "Accept Edits", "acceptEdits", 2},
		{"cursor", "Plan", agent.ModePlan, 2},
	} {
		t.Run(string(tc.provider), func(t *testing.T) {
			app := NewApp()
			app.DisableLiveTerminal()
			t.Cleanup(app.Close)
			registerOfficialTestAgentPlugins(t, app, tc.provider)
			app.ShowOnboarding = false
			app.ThemeMode = tc.theme
			app.LocaleOverride = "en"
			thread := &Thread{
				ID: "mock-thread", Title: "Mock session", Workspace: WorkspaceQuick,
				Provider: tc.provider, Mode: agent.ModeAsk, Status: StatusReady,
			}
			app.Threads = []*Thread{thread}
			app.ActiveThreadID = thread.ID
			app.resetChatPanes()
			tester := ui.NewTester(app.View, 880, 580)
			tester.SetLocale("en")

			trigger := "Default (CLI) ▾"
			if tc.provider == "cursor" {
				trigger = "Ask ▾"
			}
			if err := tester.Click(trigger); err != nil {
				t.Fatal(err)
			}
			tester.Advance(260 * time.Millisecond)
			if !tester.HasText(tc.label) {
				t.Fatalf("missing %s option for %s", tc.label, tc.provider)
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "mycode-permissions-"+string(tc.provider)+".png"), tester.Image())
			}
			if err := tester.Click(tc.label); err != nil {
				t.Fatal(err)
			}
			if thread.Mode != tc.mode {
				t.Fatalf("selected mode = %q, want %q", thread.Mode, tc.mode)
			}
		})
	}
}

func TestNonForkingACPSessionActions(t *testing.T) {
	for _, provider := range []Provider{ProviderCursor, ProviderCopilot, ProviderQwen, ProviderKiro, ProviderCline} {
		t.Run(string(provider), func(t *testing.T) {
			app, tester := newHeadlessApp(false, "en")
			th := app.activeThread()
			th.Provider = provider
			th.SessionID = "mock-session"
			th.AvailableCommands = []agent.SlashCommand{{Name: "mock-check"}}
			app.Sync()
			tester.Frame()
			commands := app.slashCommandsForThread(app.focusedPane(), app.activeTab(), th)
			if len(filterSlashCommands(commands, "/mock-check")) != 1 || len(filterSlashCommands(commands, "/fork")) != 0 {
				t.Fatalf("unexpected session actions: %+v", commands)
			}
			for _, item := range app.buildCommandPaletteItems() {
				if item.id == "act-fork-chat" {
					t.Fatal("session cannot be forked")
				}
			}
			if fork := app.forkThreadToNewTab(app.focusedPane(), th); fork != nil || app.activeThread() != th {
				t.Fatal("unsupported fork changed active session")
			}
		})
	}
}
