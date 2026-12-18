package mycodeui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/storage"

	"github.com/egoist/mygo/ui"
)

func TestGoalComposer(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	a.ShowOnboarding = false
	a.LocaleOverride = "en"
	a.ThemeMode = 1
	th := &Thread{ID: "mock", Workspace: WorkspaceQuick, Title: "Mock task", Provider: ProviderCodex, SessionID: "mock-session", Status: StatusReady}
	a.Threads = []*Thread{th}
	a.ActiveThreadID = th.ID
	a.resetChatPanes()
	a.CLIStatus = map[agent.Provider]agent.CLIStatus{agent.ProviderCodex: {Installed: true}, agent.ProviderClaude: {Installed: true}}
	tester := ui.NewTester(a.View, 1200, 780)
	tab := a.activeTab()
	tab.ComposerInput = "Check mock data"
	tab.ensureComposerSig().Set(tab.ComposerInput)
	a.Sync()
	tester.Frame()
	if err := tester.Click("Goal mode"); err != nil {
		t.Fatal(err)
	}
	if got := tab.ensureComposerSig().Peek(); got != "/goal Check mock data" {
		t.Fatal(got)
	}
	if !tester.HasText("Goal mode") {
		t.Fatal("missing active goal label")
	}
	if err := tester.Click("Exit goal mode"); err != nil {
		t.Fatal(err)
	}
	if got := tab.ensureComposerSig().Peek(); got != "Check mock data" {
		t.Fatal(got)
	}
	tab.ensureComposerSig().Set("/")
	tester.Frame()
	if !tester.HasText("/goal") {
		t.Fatal("missing goal command")
	}
	tab.ensureComposerSig().Set("Keep draft")
	msg := &Message{ID: "msg"}
	update := func(sid, status string) {
		a.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventGoal, SessionID: sid, Goal: &agent.Goal{Status: status, Objective: "Check mock data"}}, nil, false)
		tester.Frame()
	}
	live := make(chan string, 1)
	th.RunHandle = agent.NewRunHandle(func() {}, make(chan struct{})).WithSteer(func(text string, _ []string) bool { live <- text; return true })
	th.Status = StatusRunning
	update(th.SessionID, "active")
	update("another-session", "paused")
	if _, ok := tester.Find("Pause"); !tester.HasText("Check mock data") || !ok {
		t.Fatal("missing active goal")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "goal-light.png"), tester.Image())
	}
	tab.ensureComposerSig().Set("/goal pause")
	tester.Frame()
	if !tester.HasText("Send") || tester.HasText("Queue") {
		t.Error("live goal control offered as a queued prompt")
	}
	tab.ensureComposerSig().Set("Keep draft")
	tester.Frame()
	if err := tester.Click("Pause"); err != nil {
		t.Fatal(err)
	}
	if got := <-live; got != "/goal pause" || len(th.Queue) != 0 {
		t.Fatalf("live command %q queue %v", got, th.Queue)
	}
	th.cancelTurn()
	a.Sync()
	tester.Frame()
	if _, ok := tester.Find("Resume"); tester.HasText("Goal active") || !ok {
		t.Error("stopped CLI still appears to be working")
	}
	a.ThemeMode = 2
	a.LocaleOverride = "zh-Hans"
	a.Sync()
	update(th.SessionID, "paused")
	if _, ok := tester.Find("继续"); !ok {
		t.Fatal("missing resume")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "goal-dark.png"), tester.Image())
	}
	runner := &featureCaptureRunner{}
	a.Runner = runner
	if err := tester.Click("继续"); err != nil {
		t.Fatal(err)
	}
	if th.RunHandle != nil {
		<-th.RunHandle.Done()
	}
	tester.Frame()
	if len(runner.reqs) != 1 || runner.reqs[0].Prompt != "/goal resume" || runner.reqs[0].SessionGoal == nil || tab.ensureComposerSig().Peek() != "Keep draft" {
		t.Fatalf("resume overwrote draft or misrouted: %v", runner.reqs)
	}
}

func TestGoalDiscovery(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	th := &Thread{Provider: ProviderClaude}
	options := func() []slashCommandOption {
		return filterSlashCommands(a.slashCommandsForThread(nil, nil, th), "/goal")
	}
	if len(options()) != 0 {
		t.Fatal("unadvertised")
	}
	th.AvailableCommands = []agent.SlashCommand{{Name: "goal"}}
	if got := options(); len(got) != 1 || got[0].Description == "" {
		t.Fatalf("missing description: %v", got)
	}
	th.Provider = ProviderCodex
	if len(options()) != 1 {
		t.Fatal("duplicate")
	}
}

func TestGoalSessionReplacement(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	th := &Thread{ID: "mock-thread", Provider: ProviderClaude, SessionID: "old", AvailableCommands: []agent.SlashCommand{{Name: "goal"}}}
	a.setThreadSession(th, "replacement")
	if th.supportsGoal() {
		t.Error("inherited goal capability from a different session")
	}
}

func TestGoalUnsupportedServer(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	th := &Thread{ID: "mock-thread", Provider: ProviderCodex, SessionID: "example"}
	a.applyAgentEvent(th, &Message{}, agent.Event{Kind: agent.EventGoal, SessionID: "example", Err: "method not found"}, nil, false)
	if th.supportsGoal() {
		t.Error("unsupported server still offers goal controls")
	}
}

func TestAdvertisedGoalCommand(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	a.ShowOnboarding = false
	a.LocaleOverride = "en"
	th := &Thread{ID: "mock", Workspace: WorkspaceQuick, Provider: ProviderClaude, SessionID: "mock-session", Status: StatusReady}
	a.Threads = []*Thread{th}
	a.ActiveThreadID = th.ID
	a.resetChatPanes()
	a.CLIStatus = map[agent.Provider]agent.CLIStatus{agent.ProviderClaude: {Installed: true}}
	runner := &featureCaptureRunner{}
	a.Runner = runner
	tester := ui.NewTester(a.View, 1100, 740)
	a.Sync()
	tester.Frame()
	if _, ok := tester.Find("Goal mode"); ok {
		t.Fatal("control shown before discovery")
	}
	a.applyAgentEvent(th, &Message{}, agent.Event{Kind: agent.EventCommands, Commands: []agent.SlashCommand{{Name: "goal", InputHint: "condition"}}}, nil, false)
	tester.Frame()
	tab := a.activeTab()
	tab.ensureComposerSig().Set("Check mock data\nthen verify")
	tester.Frame()
	if err := tester.Click("Goal mode"); err != nil {
		t.Fatal(err)
	}
	a.sendMessageInTab(a.Panes[0], tab)
	if th.RunHandle != nil {
		<-th.RunHandle.Done()
	}
	tester.Frame()
	if len(runner.reqs) != 1 || runner.reqs[0].Prompt != "/goal Check mock data\nthen verify" {
		t.Fatalf("wrong request %v", runner.reqs)
	}
	if _, ok := tester.Find("Goal mode"); ok {
		t.Fatal("control shown after capability removed")
	}
}

func TestGoalSnapshotDoesNotAddWorkToOrdinaryReply(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	th := &Thread{ID: "mock", Provider: ProviderCodex, SessionID: "mock-session"}
	for _, g := range []*agent.Goal{nil, {Status: "paused", Objective: "Check mock data"}} {
		msg := &Message{ID: "mock-message"}
		a.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventGoal, SessionID: th.SessionID, Goal: g}, nil, false)
		if msg.Tools != nil || th.goal != g {
			t.Error("a session snapshot became work in this reply or was lost")
		}
	}
}

func TestNativeGoalShortcuts(t *testing.T) {
	for _, tc := range []struct {
		provider             Provider
		name, action, prompt string
	}{
		{ProviderClaude, "goal", "Clear", "/goal clear"},
		{ProviderKimi, "goal", "Clear", "/goal cancel"},
		{ProviderCopilot, "autopilot", "Turn off", "/autopilot off"},
		{ProviderCline, "goal", "Goal status", "/goal status"},
		{ProviderGrok, "goal", "Pause", "/goal pause"},
		{ProviderOpenCode, "goal", "Resume", "/goal resume"},
	} {
		t.Run(string(tc.provider), func(t *testing.T) {
			a := NewApp()
			a.DisableLiveTerminal()
			defer a.Close()
			if tc.provider != ProviderClaude && tc.provider != ProviderCodex && tc.provider != ProviderAntigravity {
				registerOfficialTestAgentPlugins(t, a, tc.provider)
			}
			a.ShowOnboarding = false
			a.LocaleOverride = "en"
			th := &Thread{ID: "mock", Workspace: WorkspaceQuick, Provider: tc.provider, SessionID: "mock-session", Status: StatusReady, AvailableCommands: []agent.SlashCommand{{Name: tc.name}}}
			a.Threads = []*Thread{th}
			a.ActiveThreadID = th.ID
			a.resetChatPanes()
			a.CLIStatus = map[agent.Provider]agent.CLIStatus{agent.Provider(tc.provider): {Installed: true}}
			runner := &featureCaptureRunner{}
			a.Runner = runner
			tester := ui.NewTester(a.View, 1100, 740)
			a.Sync()
			tester.Frame()
			tab := a.activeTab()
			tab.ensureComposerSig().Set("Verify mock data")
			tester.Frame()
			if err := tester.Click("Goal mode"); err != nil {
				t.Fatal(err)
			}
			if tab.ComposerInput != "/"+tc.name+" Verify mock data" {
				t.Fatalf("draft %q", tab.ComposerInput)
			}
			if _, ok := tester.Find(tc.action); ok {
				t.Fatal("goal actions should be collapsed while drafting")
			}
			if err := tester.Click("Goal actions"); err != nil {
				t.Fatal(err)
			}
			tester.Frame()
			if tc.provider == ProviderOpenCode {
				tester.Key(0, ui.KeyEscape)
				tester.Frame()
				if a.SimplePicker.Open || tab.ComposerInput != "/goal Verify mock data" {
					t.Fatal("dismissal changed the goal draft or left the menu open")
				}
				if err := tester.Click("Goal actions"); err != nil {
					t.Fatal(err)
				}
				tester.Frame()
			}
			if tc.provider == ProviderGrok && tester.HasText("Clear") {
				t.Error("Grok cannot clear goals")
			}
			if tc.provider == ProviderOpenCode {
				tester.Advance(260 * time.Millisecond)
				input, foundInput := tester.Find(a.t("chat.composerPlaceholder"))
				last, foundLast := tester.Find("Open in TUI")
				if !foundInput || !foundLast || last.Y+last.H > input.Y {
					t.Fatalf("goal menu overlaps the draft: input %v last action %v", input, last)
				}
				if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
					savePNG(t, filepath.Join(dir, "goal-controls.png"), tester.Image())
				}
			}
			if err := tester.Click(tc.action); err != nil {
				t.Fatal(err)
			}
			if th.RunHandle != nil {
				<-th.RunHandle.Done()
			}
			tester.Frame()
			if a.SimplePicker.Open {
				t.Fatal("goal menu stayed open after dispatch")
			}
			if len(runner.reqs) != 1 || runner.reqs[0].Prompt != tc.prompt || tab.ComposerInput != "/"+tc.name+" Verify mock data" {
				t.Fatalf("control or draft mismatch: %v %q", runner.reqs, tab.ComposerInput)
			}
		})
	}
}

func TestGoalTerminalFallback(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	a.ShowOnboarding = false
	a.LocaleOverride = "en"
	a.ThemeMode = 2
	th := &Thread{ID: "mock", Workspace: WorkspaceQuick, Provider: ProviderHermes, SessionID: "mock-session", Status: StatusReady}
	a.Threads = []*Thread{th}
	a.ActiveThreadID = th.ID
	a.resetChatPanes()
	tester := ui.NewTester(a.View, 1100, 740)
	a.Sync()
	tester.Frame()
	tab := a.activeTab()
	tab.ensureComposerSig().Set("Unrelated draft")
	a.applyAgentEvent(th, &Message{}, agent.Event{Kind: agent.EventGoalFallback, Text: "/goal Verify mock data"}, nil, false)
	tester.Frame()
	if err := tester.Click("Open in TUI"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if tab.ViewMode != 1 || tab.ComposerInput != "Unrelated draft" {
		t.Fatalf("view %d draft %q", tab.ViewMode, tab.ComposerInput)
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "goal-tui.png"), tester.Image())
	}
	if err := tester.Click("Copy goal"); err != nil {
		t.Fatal(err)
	}
	if got := tester.Clipboard(); got != "/goal Verify mock data" {
		t.Fatalf("goal copy %q", got)
	}
}

func TestFirstMessageGoal(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	a.ShowOnboarding = false
	a.LocaleOverride = "en"
	a.CLIStatus = map[agent.Provider]agent.CLIStatus{agent.ProviderClaude: {Installed: true}}
	a.NewTab()
	tab := a.activeTab()
	tab.NewProvider = ProviderClaude
	tab.NewSessionMode = NewSessionQuick
	tester := ui.NewTester(a.View, 1200, 820)
	a.Sync()
	tester.Frame()
	if err := tester.Click("Goal mode"); err != nil {
		t.Fatal(err)
	}
	if tab.NewPrompt != "/goal " {
		t.Fatalf("new prompt %q", tab.NewPrompt)
	}
	tester.Frame()
	if err := tester.Click("Exit goal mode"); err != nil {
		t.Fatal(err)
	}
	if tab.NewPrompt != "" {
		t.Fatalf("new draft %q", tab.NewPrompt)
	}
}

func TestDroidMissionDraft(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	registerOfficialTestAgentPlugins(t, a, ProviderDroid)
	a.ShowOnboarding = false
	a.LocaleOverride = "en"
	th := &Thread{ID: "mock", Workspace: WorkspaceQuick, Provider: ProviderDroid, SessionID: "mock-session", Status: StatusReady}
	a.Threads = []*Thread{th}
	a.ActiveThreadID = th.ID
	a.resetChatPanes()
	tester := ui.NewTester(a.View, 1100, 740)
	a.Sync()
	tester.Frame()
	tab := a.activeTab()
	tab.ensureComposerSig().Set("/missions Verify mock data")
	tester.Frame()
	if err := tester.Click("Goal actions"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if err := tester.Click("Open in TUI"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	for _, tc := range []struct{ button, want string }{{"Copy goal", "/missions"}, {"Mission objective", "Verify mock data"}} {
		if err := tester.Click(tc.button); err != nil {
			t.Fatal(err)
		}
		if got := tester.Clipboard(); got != tc.want {
			t.Fatalf("%s copied %q", tc.button, got)
		}
	}
}

func TestBusyAgentGoalQueuesWithoutSteering(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	registerOfficialTestAgentPlugins(t, a, ProviderKimi)
	a.ShowOnboarding = false
	a.LocaleOverride = "en"
	th := &Thread{ID: "mock", Workspace: WorkspaceQuick, Provider: ProviderKimi, SessionID: "mock-session", Status: StatusRunning, AvailableCommands: []agent.SlashCommand{{Name: "goal"}}}
	a.CLIStatus = map[agent.Provider]agent.CLIStatus{agent.ProviderKimi: {Installed: true}}
	a.Threads = []*Thread{th}
	a.ActiveThreadID = th.ID
	a.resetChatPanes()
	h := agent.NewRunHandle(func() {}, make(chan struct{}))
	th.RunHandle = h
	tester := ui.NewTester(a.View, 1100, 740)
	tab := a.activeTab()
	tab.ensureComposerSig().Set("/goal pause")
	a.Sync()
	tester.Frame()
	if _, ok := tester.Find("Steer"); ok {
		t.Fatal("Steer would bypass command routing")
	}
	a.steerMessageInTab(a.Panes[0], tab)
	if th.RunHandle != h || len(th.Queue) != 1 || th.Queue[0].Text != "/goal pause" {
		t.Fatal("goal should queue without interrupting the running turn")
	}
}

func TestClaudeTerminalOnlyGoalPreservesDraft(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	a.ShowOnboarding = false
	a.LocaleOverride = "en"
	th := &Thread{ID: "mock", Workspace: WorkspaceQuick, Provider: ProviderClaude, SessionID: "mock-session", Status: StatusReady}
	a.CLIStatus = map[agent.Provider]agent.CLIStatus{agent.ProviderClaude: {Installed: true}}
	a.Threads = []*Thread{th}
	a.ActiveThreadID = th.ID
	a.resetChatPanes()
	runner := &featureCaptureRunner{}
	a.Runner = runner
	tester := ui.NewTester(a.View, 1100, 740)
	a.Sync()
	tester.Frame()
	a.applyAgentEvent(th, &Message{}, agent.Event{Kind: agent.EventCommands, Commands: []agent.SlashCommand{}}, nil, false)
	tab := a.activeTab()
	tab.ensureComposerSig().Set("/goal Check mock data")
	tester.Frame()
	a.sendMessageInTab(a.Panes[0], tab)
	if th.RunHandle != nil {
		<-th.RunHandle.Done()
	}
	tester.Frame()
	if len(runner.reqs) != 0 || tab.ComposerInput != "/goal Check mock data" {
		t.Fatal("an unavailable goal was submitted")
	}
	if err := tester.Click("Goal actions"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if _, ok := tester.Find("Open in TUI"); !ok {
		t.Fatal("missing terminal option")
	}
}

func TestRemoveDraftGoalPrefix(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	a.ShowOnboarding = false
	a.LocaleOverride = "en"
	saved := &agent.Goal{Status: "paused", Objective: "Original mock objective"}
	th := &Thread{ID: "mock", Workspace: WorkspaceQuick, Provider: ProviderCodex, Status: StatusReady, goal: saved}
	a.Threads = []*Thread{th}
	a.ActiveThreadID = th.ID
	a.resetChatPanes()
	runner := &featureCaptureRunner{}
	a.Runner = runner
	tester := ui.NewTester(a.View, 880, 620)
	a.Sync()
	tester.Frame()
	tab := a.activeTab()
	for _, tc := range []struct{ draft, want string }{
		{"/goal", ""},
		{"/goal Verify mock input\n第二行  ", "Verify mock input\n第二行  "},
		{"/goal\nVerify mock input", "Verify mock input"},
		{"/goal   indented", "  indented"},
	} {
		tab.ensureComposerSig().Set(tc.draft)
		tester.Frame()
		if !tester.HasText("Goal mode") || tester.HasText(a.t("chat.slashCommands")) {
			t.Fatalf("expected only the chip for %q", tc.draft)
		}
		if err := tester.Click("Exit goal mode"); err != nil {
			t.Fatal(err)
		}
		tester.Frame()
		if tab.ComposerInput != tc.want || tab.ensureComposerSig().Peek() != tc.want {
			t.Fatalf("after cancel %q, got %q", tc.draft, tab.ComposerInput)
		}
		if _, ok := tester.Find("Exit goal mode"); ok {
			t.Fatal("dismissed chip still visible")
		}
	}
	if len(runner.reqs) != 0 || th.goal != saved || len(th.Queue) != 0 {
		t.Fatal("removing a draft prefix affected a saved goal")
	}
}

func TestCompactGoalComposer(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	registerOfficialTestAgentPlugins(t, a, ProviderOpenCode)
	a.ShowOnboarding = false
	a.LocaleOverride = "zh-Hans"
	a.SidebarHidden = false
	th := &Thread{ID: "mock", Workspace: WorkspaceQuick, Provider: ProviderOpenCode, Status: StatusReady, AvailableCommands: []agent.SlashCommand{{Name: "goal"}}}
	th.Messages = []*Message{{ID: "mock-message", IsUser: true, Text: "Example"}}
	a.Threads = []*Thread{th}
	a.ActiveThreadID = th.ID
	a.resetChatPanes()
	tester := ui.NewTester(a.View, 880, 610)
	a.Sync()
	tester.Frame()
	tab := a.activeTab()
	tab.ensureComposerSig().Set("/goal Check mock data")
	tester.Frame()
	if _, ok := tester.Find("退出目标模式"); !ok || !tester.HasText("目标模式") {
		t.Fatal("missing goal label or close button")
	}
	terminal, ok := tester.Find("终端")
	if !ok || terminal.W > 36 {
		t.Fatalf("expected compact terminal button next to the goal chip, got %v", terminal)
	}
	if err := tester.Click("退出目标模式"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if got := tab.ComposerInput; got != "Check mock data" {
		t.Fatalf("draft %q", got)
	}
	if button, ok := tester.Find("终端"); !ok || button.W <= terminal.W {
		t.Fatal("terminal label not restored")
	}
}

func TestGoalEditorOnlyShowsObjective(t *testing.T) {
	for _, tc := range []struct {
		path     string
		provider Provider
		command  string
	}{
		{"typed", ProviderCodex, "goal"},
		{"pasted", ProviderOpenCode, "goal"},
		{"target", ProviderCopilot, "autopilot"},
		{"new", ProviderClaude, "goal"},
		{"menu", ProviderCodex, "goal"},
		{"cancel", ProviderCodex, "goal"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			a := NewApp()
			a.DisableLiveTerminal()
			defer a.Close()
			if tc.provider != ProviderClaude && tc.provider != ProviderCodex && tc.provider != ProviderAntigravity {
				registerOfficialTestAgentPlugins(t, a, tc.provider)
			}
			a.ShowOnboarding = false
			a.LocaleOverride = "en"
			th := &Thread{ID: "mock", Workspace: WorkspaceQuick, Provider: tc.provider, SessionID: "mock-session", Status: StatusReady, AvailableCommands: []agent.SlashCommand{{Name: tc.command}}}
			a.Threads = []*Thread{th}
			a.ActiveThreadID = th.ID
			a.resetChatPanes()
			a.CLIStatus = map[agent.Provider]agent.CLIStatus{agent.Provider(tc.provider): {Installed: true}}
			runner := &featureCaptureRunner{}
			a.Runner = runner
			placeholder := a.t("chat.composerPlaceholder")
			if tc.path == "new" {
				a.NewTab()
				tab := a.activeTab()
				tab.NewProvider = tc.provider
				tab.NewSessionMode = NewSessionQuick
				placeholder = a.t("blank.placeholder")
			}
			tester := ui.NewTester(a.View, 1100, 760)
			a.Sync()
			tester.Frame()
			const body = "Verify 示例"
			if err := tester.Focus(placeholder); err != nil {
				t.Fatal(err)
			}
			switch tc.path {
			case "typed":
				for _, r := range "/goal " + body {
					tester.Type(string(r))
				}
			case "pasted":
				tester.Type("/goal " + body)
			case "menu":
				tester.Type("/go")
				if err := tester.Click("/goal"); err != nil {
					t.Fatal(err)
				}
				if err := tester.Focus(placeholder); err != nil {
					t.Fatal(err)
				}
				tester.Type(body)
			default:
				tester.Type(body)
				if err := tester.Click("Goal mode"); err != nil {
					t.Fatal(err)
				}
			}
			tester.Frame()
			if !tester.HasText("Goal mode") {
				t.Fatal("missing goal label")
			}
			tester.Key(ui.Cmd, ui.KeyA)
			tester.Key(ui.Cmd, ui.KeyC)
			if got := tester.Clipboard(); got != body {
				t.Fatalf("editor text %q, want %q", got, body)
			}
			tester.Type("Mock task")
			want := "/" + tc.command + " Mock task"
			if tc.path == "cancel" {
				if err := tester.Click("Exit goal mode"); err != nil {
					t.Fatal(err)
				}
				want = "Mock task"
			}
			if tc.path == "target" {
				if err := tester.Click("Send"); err != nil {
					t.Fatal(err)
				}
			} else {
				tester.Key(0, ui.KeyEnter)
			}
			tester.Frame()
			if run := a.activeThread().RunHandle; run != nil {
				<-run.Done()
			}
			tester.Frame()
			if len(runner.reqs) != 1 || runner.reqs[0].Prompt != want {
				t.Fatalf("got requests %+v, want %q", runner.reqs, want)
			}
			if _, ok := tester.Find("Exit goal mode"); ok || a.activeTab().ComposerInput != "" {
				t.Fatalf("goal leaked after send: %q", a.activeTab().ComposerInput)
			}
		})
	}
}

func TestReportedGoalBanner(t *testing.T) {
	for _, p := range []Provider{ProviderClaude, ProviderGrok, ProviderOpenCode} {
		t.Run(string(p), func(t *testing.T) {
			a := NewApp()
			a.DisableLiveTerminal()
			defer a.Close()
			a.ShowOnboarding = false
			a.LocaleOverride = "en"
			th := &Thread{ID: "mock", Workspace: WorkspaceQuick, Provider: p, SessionID: "mock-session", Status: StatusReady, AvailableCommands: []agent.SlashCommand{{Name: "goal"}}}
			a.Threads = []*Thread{th}
			a.ActiveThreadID = th.ID
			a.resetChatPanes()
			a.CLIStatus = map[agent.Provider]agent.CLIStatus{agent.Provider(p): {Installed: true}}
			tester := ui.NewTester(a.View, 880, 580)
			msg := &Message{ID: "mock-msg"}
			g := agent.Goal{ID: "mock-id", Objective: "Verify synthetic example", Status: "paused", TimeUsedSeconds: 65, TokensUsed: 20, TokenBudget: 200}
			if p == ProviderClaude {
				g.Status = "complete"
				g.LastCheck = "Mock check pending"
				g.Checks = 2
			}
			report := func(goal *agent.Goal) {
				a.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventGoal, SessionID: th.SessionID, Goal: goal}, nil, false)
				tester.Frame()
			}
			report(&g)
			if !tester.HasText(g.Objective) || !tester.HasText("1m5s") {
				t.Fatal("missing goal or elapsed time")
			}
			if _, ok := tester.Find("Resume"); ok != (p != ProviderClaude) {
				t.Fatal("wrong resume capability")
			}
			if p == ProviderClaude && !tester.HasText("Likely complete") {
				t.Fatal("unmarked inference")
			}
			if err := tester.Click("Show goal details"); err != nil {
				t.Fatal(err)
			}
			tester.Frame()
			if !tester.HasText("20 / 200 tokens") || p == ProviderClaude && !tester.HasText(g.LastCheck) {
				t.Fatal("missing counters or check")
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "goal-details-"+string(p)+".png"), tester.Image())
			}
			if err := tester.Click("Hide goal details"); err != nil {
				t.Fatal(err)
			}
			tester.Frame()
			if tester.HasText("20 / 200 tokens") {
				t.Fatal("details still expanded")
			}
			if p == ProviderClaude {
				th.RunHandle = agent.NewRunHandle(func() {}, make(chan struct{}))
				if err := tester.Click("Clear"); err != nil {
					t.Fatal(err)
				}
				if len(th.Queue) != 1 || th.Queue[0].Text != "/goal clear" {
					t.Fatal("busy agent should queue clear")
				}
				th.cancelTurn()
			}
			next := g
			next.Status = "active"
			report(&next)
			counted := next
			counted.TokensUsed++
			report(&counted)
			if msg.Tools == nil || len(msg.Tools.Items) != 1 {
				t.Fatal("expected a single state transition")
			}
			report(nil)
			if th.goal != nil || tester.HasText(g.Objective) {
				t.Fatal("stale goal")
			}
		})
	}
}

func TestGoalRestore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "preferences.json")
	prefs := config.DefaultPreferences()
	prefs.Onboarded = true
	prefs.Threads = []config.SavedThread{{ID: "mock", Title: "Mock thread", SessionID: "mock-session", Workspace: "quick", Provider: "grok"}}
	a := NewApp()
	a.DisableLiveTerminal()
	a.ApplyPreferences(path, prefs)
	th := a.activeThread()
	g := &agent.Goal{Objective: "Mock objective", Status: "paused", ID: "mock-id", TimeUsedSeconds: 19, TokenBudget: 99}
	a.applyAgentEvent(th, &Message{}, agent.Event{Kind: agent.EventGoal, SessionID: th.SessionID, Goal: g}, nil, false)
	a.Close()
	loaded, err := storage.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	a = NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	a.ApplyPreferences(path, loaded)
	th = a.activeThread()
	if th.goal == nil || *th.goal != *g {
		t.Fatalf("lost saved goal %+v", th.goal)
	}
	a.setThreadSession(th, "mock-replacement")
	if th.goal != nil {
		t.Fatal("leaked goal across sessions")
	}
}

func TestGoalQuotaResume(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	a.ShowOnboarding = false
	a.LocaleOverride = "en"
	th := &Thread{ID: "mock", Workspace: WorkspaceQuick, Provider: ProviderCodex, SessionID: "mock-session", Status: StatusReady, goal: &agent.Goal{Objective: "mock task", Status: "usageLimited"}}
	a.Threads = []*Thread{th}
	a.ActiveThreadID = th.ID
	a.resetChatPanes()
	a.CLIStatus = map[agent.Provider]agent.CLIStatus{agent.ProviderCodex: {Installed: true}}
	a.quota.tracked = map[Provider]bool{ProviderCodex: true}
	runner := &featureCaptureRunner{}
	a.Runner = runner
	tester := ui.NewTester(a.View, 1100, 720)
	if err := tester.Click("Resume once when quota resets"); err != nil {
		t.Fatal(err)
	}
	if err := tester.Click("Cancel automatic resume"); err != nil {
		t.Fatal(err)
	}
	if err := tester.Click("Resume once when quota resets"); err != nil {
		t.Fatal(err)
	}
	if len(runner.reqs) > 0 {
		t.Fatal("resumed before quota update")
	}
}

func TestGoalElapsedAndQuotaGuards(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	th := &Thread{ID: "mock", Workspace: WorkspaceQuick, Provider: ProviderCodex, SessionID: "mock-session", Status: StatusReady, goal: &agent.Goal{Objective: "mock task", Status: "active", TimeUsedSeconds: 15}}
	start := time.Unix(100, 0)
	th.StartedAt = start
	th.goalAt = start.Add(5 * time.Second)
	th.RunHandle = agent.NewRunHandle(func() {}, make(chan struct{}))
	if n := th.goalSeconds(start.Add(8 * time.Second)); n != 18 {
		t.Fatal(n)
	}
	th.RunHandle = nil
	if n := th.goalSeconds(start.Add(9 * time.Second)); n != 15 {
		t.Fatal(n)
	}
	th.goal.Status = "usageLimited"
	a.Threads = []*Thread{th}
	a.CLIStatus = map[agent.Provider]agent.CLIStatus{agent.ProviderCodex: {Installed: true}}
	a.quota.tracked = map[Provider]bool{ProviderCodex: true}
	runner := &featureCaptureRunner{}
	a.Runner = runner
	available := agent.Quota{Windows: []agent.QuotaWindow{{Minutes: 300, UsedPercent: 15}}}
	a.resumeLimitedGoals(available)
	th.resumeOnQuota = true
	a.resumeLimitedGoals(agent.Quota{})
	a.resumeLimitedGoals(agent.Quota{Windows: []agent.QuotaWindow{{Minutes: 300, UsedPercent: 25}, {Minutes: 10080, UsedPercent: 100}}})
	if len(runner.reqs) > 0 {
		t.Fatal("unsafe resume")
	}
	a.resumeLimitedGoals(available)
	if th.RunHandle != nil {
		<-th.RunHandle.Done()
	}
	a.resumeLimitedGoals(available)
	if len(runner.reqs) != 1 || runner.reqs[0].Prompt != "/goal resume" || th.resumeOnQuota {
		t.Fatal("expected one explicit resume")
	}
}

func TestCodexGoalStatusEcho(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	th := &Thread{ID: "mock", SessionID: "mock-session", Provider: ProviderCodex, goal: &agent.Goal{Status: "active", Objective: "Example"}}
	msg := &Message{ID: "mock-reply"}
	a.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventGoal, SessionID: th.SessionID, Goal: &agent.Goal{Status: "paused", Objective: "Example"}}, nil, false)
	a.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventStatus, StatusKey: "goal.paused"}, nil, false)
	if msg.Tools == nil || len(msg.Tools.Items) != 1 {
		t.Fatal("duplicate pause in the timeline")
	}
}

func TestGoalQueueIsolation(t *testing.T) {
	for _, change := range []string{"replace", "clear", "session", "commands", "complete"} {
		t.Run(change, func(t *testing.T) {
			a := NewApp()
			a.DisableLiveTerminal()
			defer a.Close()
			th := &Thread{ID: "mock", Provider: ProviderOpenCode, SessionID: "mock-session", AvailableCommands: []agent.SlashCommand{{Name: "goal"}}, goal: &agent.Goal{ID: "a", Objective: "Example", Status: "active"}, Status: StatusRunning}
			a.Threads = []*Thread{th}
			th.RunHandle = agent.NewRunHandle(func() {}, make(chan struct{}))
			msg := &Message{ID: "mock-msg"}
			report := func(goal *agent.Goal) {
				a.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventGoal, SessionID: th.SessionID, Goal: goal}, nil, false)
			}
			a.sendGoalCommand(nil, th, "/goal pause")
			a.sendOrQueuePrompt(nil, th, "/goal  pause", nil, nil)
			if len(th.Queue) != 1 {
				t.Errorf("repeated pause queued %d times", len(th.Queue))
			}
			a.sendOrQueuePrompt(nil, th, "ordinary", nil, nil)
			a.sendOrQueuePrompt(nil, th, "/goal pause the mock job", nil, nil)
			report(&agent.Goal{ID: "a", Objective: "Example", Status: "active", TokensUsed: 32})
			if len(th.Queue) != 3 {
				t.Errorf("counter update disturbed queue: %v", th.Queue)
			}
			switch change {
			case "replace":
				report(&agent.Goal{ID: "b", Objective: "Example", Status: "active"})
			case "clear":
				report(nil)
			case "session":
				a.setThreadSession(th, "new-session")
			case "commands":
				a.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventCommands, Commands: []agent.SlashCommand{}}, nil, false)
			case "complete":
				report(&agent.Goal{ID: "a", Objective: "Example", Status: "complete"})
			}
			if len(th.Queue) != 2 || th.Queue[0].Text != "ordinary" || th.Queue[1].Text != "/goal pause the mock job" {
				t.Fatalf("stale control or lost draft: %v", th.Queue)
			}
			th.cancelTurn()
		})
	}
}

func TestGoalLiveControlSingleFlight(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	a.ShowOnboarding = false
	a.LocaleOverride = "en"
	th := &Thread{ID: "mock", Provider: ProviderCodex, Workspace: WorkspaceQuick, SessionID: "mock-session", Status: StatusRunning, goal: &agent.Goal{Objective: "Example", Status: "active"}}
	a.Threads = []*Thread{th}
	a.ActiveThreadID = th.ID
	a.resetChatPanes()
	a.CLIStatus = map[agent.Provider]agent.CLIStatus{agent.ProviderCodex: {Installed: true}}
	entered := make(chan string, 2)
	release := make(chan struct{})

	th.RunHandle = agent.NewRunHandle(func() {}, make(chan struct{})).WithSteer(func(s string, _ []string) bool { entered <- s; <-release; return true })
	tester := ui.NewTester(a.View, 1080, 720)
	if err := tester.Click("Pause"); err != nil {
		t.Fatal(err)
	}
	if got := <-entered; got != "/goal pause" {
		t.Fatal(got)
	}
	tester.Frame()
	r, visible := tester.Find("Pause")
	if !visible {
		close(release)
		t.Fatal("action moved during request")
	}
	tester.ClickAt(r.Center())
	close(release)
	frameUntil(t, tester, "goal control reply", func() bool { return th.pendingGoal == "" })
	if len(entered) > 0 {
		t.Fatal("sent another pause while request was pending")
	}
}

func TestGoalBannerLifecycle(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	a.ShowOnboarding = false
	a.LocaleOverride = "en"
	th := &Thread{ID: "mock", Workspace: WorkspaceQuick, Provider: ProviderOpenCode, SessionID: "mock-session", Status: StatusReady, AvailableCommands: []agent.SlashCommand{}}
	a.Threads = []*Thread{th}
	a.ActiveThreadID = th.ID
	a.resetChatPanes()
	a.CLIStatus = map[agent.Provider]agent.CLIStatus{agent.ProviderOpenCode: {Installed: true}}
	tester := ui.NewTester(a.View, 880, 580)
	if _, ok := tester.Find("Check goal support"); ok {
		t.Error("unavailable toggle after command discovery")
	}
	msg := &Message{ID: "m"}
	a.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventCommands, Commands: []agent.SlashCommand{{Name: "goal"}}}, nil, false)
	report := func(status string, n int64) {
		a.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventGoal, SessionID: th.SessionID, Goal: &agent.Goal{ID: "mock-id", Status: status, Objective: "Verify a long synthetic example and the dependent mock modules across several configurations without truncating the original goal", TokensUsed: n}}, nil, false)
		tester.Frame()
	}
	report("paused", 2)
	if err := tester.Click("Show goal details"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	rev := th.turnRev.Peek()
	report("paused", 3)
	if th.turnRev.Peek() != rev || !tester.HasText("3 tokens") {
		t.Error("counter refresh invalidated the whole chat or missed the detail")
	}
	report("complete", 3)
	if tester.HasText("3 tokens") {
		t.Fatal("completed goal remained expanded")
	}
	if _, ok := tester.Find("Show goal details"); !ok {
		t.Fatal("cannot inspect completed goal")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "goal-complete.png"), tester.Image())
	}
}
