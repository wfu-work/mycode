package mycodeui

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"mycode/internal/agent"
	"mycode/internal/components"
	"mycode/internal/config"
	"mycode/internal/storage"

	"github.com/egoist/mygo/ui"
)

func TestAgentQuotaPopover(t *testing.T) {
	for _, theme := range []struct {
		name, locale, shortcut, title, usage string
		dark                                 bool
	}{
		{"light", "en", "Agent usage", "Account usage", "64% used", false},
		{"dark", "en", "Agent usage", "Account usage", "64% used", true},
		{"compact-zh", "zh-Hans", "智能体额度", "账户额度", "已用 64%", false},
	} {
		t.Run(theme.name, func(t *testing.T) {
			app, tester := newHeadlessApp(theme.dark, theme.locale)
			t.Cleanup(app.Close)
			app.CLIStatus = agentQuotaTestCLIs()
			app.CLIStatus[agent.ProviderKimi] = agent.CLIStatus{Installed: true}
			app.quota.tracked = map[Provider]bool{ProviderCodex: true, ProviderClaude: true}
			reset := time.Date(2026, 12, 10, 14, 30, 0, 0, time.UTC)
			app.quota.entries = map[Provider]*quotaEntry{
				ProviderCodex: {checkedAt: reset.Add(-3 * time.Hour), reading: agent.Quota{Plan: "Example Plus", Windows: []agent.QuotaWindow{
					{Minutes: 300, UsedPercent: 64, ResetsAt: reset},
					{Minutes: 10080, UsedPercent: 28, ResetsAt: reset.Add(72 * time.Hour)},
				}}},
				ProviderClaude: {checkedAt: reset.Add(-3 * time.Hour), reading: agent.Quota{
					Windows: []agent.QuotaWindow{{Minutes: 300, UsedPercent: 83, ResetsAt: reset}},
					Details: []string{"Example credits remaining"},
				}},
				ProviderKimi: {reading: agent.Quota{Details: []string{"Disabled example quota"}}},
			}
			if theme.name == "compact-zh" {
				tester.Resize(880, 580)
			}
			app.Sync()
			tester.Frame()
			trigger, ok := tester.Find(theme.shortcut)
			if !ok {
				t.Fatal("quota button is missing")
			}
			open := func() {
				t.Helper()
				if err := tester.Click(theme.shortcut); err != nil {
					t.Fatal(err)
				}
				if app.ShowSettings || !tester.HasExactText(theme.title) {
					t.Fatal("quota button did not open a popover in the workspace")
				}
			}
			open()
			heading, ok := tester.Find(theme.title)
			if !ok || heading.Y <= trigger.Y || heading.X < 0 || heading.Y < 0 {
				t.Fatalf("popover heading %+v is not below the top-right quota button %+v", heading, trigger)
			}
			for _, label := range []string{theme.usage, "Example Plus", "Example credits remaining"} {
				if !tester.HasText(label) {
					t.Errorf("popover is missing %q", label)
				}
			}
			if tester.HasExactText("Kimi") || tester.HasText("Disabled example quota") {
				t.Error("popover shows an agent with quota tracking off")
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				tester.Advance(260 * time.Millisecond)
				savePNG(t, filepath.Join(dir, "mycode-quota-popover-"+theme.name+".png"), tester.Image())
			}
			app.quota.entries[ProviderClaude].reading.Details[0] = "Updated example credits"
			app.markSettings()
			app.markSidebar()
			tester.Frame()
			if !tester.HasText("Updated example credits") || tester.HasText("Example credits remaining") {
				t.Error("open popover did not update when the quota changed")
			}
			app.setAgentQuotaTracking(ProviderClaude, false)
			tester.Frame()
			if tester.HasText("Updated example credits") || !tester.HasExactText(theme.usage) {
				t.Error("open popover did not remove the disabled quota")
			}
			tester.Key(0, ui.KeyEscape)
			if tester.HasExactText(theme.title) {
				t.Error("Escape did not dismiss the quota popover")
			}
			open()
			tester.ClickAt(ui.Point{X: 120, Y: 420})
			if tester.HasExactText(theme.title) {
				t.Error("clicking outside did not dismiss the quota popover")
			}
			open()
			tester.ClickAt(trigger.Center())
			if tester.HasExactText(theme.title) {
				t.Error("clicking the button again did not dismiss the quota popover")
			}
		})
	}
}

func TestAgentQuotaPopoverEmpty(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	t.Cleanup(app.Close)
	app.CLIStatus = agentQuotaTestCLIs()
	app.Sync()
	tester.Frame()
	if err := tester.Click("Agent usage"); err != nil {
		t.Fatal(err)
	}
	if app.ShowSettings || !tester.HasExactText("Usage tracking is off for all agents.") {
		t.Fatal("popover did not show the empty tracking state")
	}
}

func TestAgentQuotaSettings(t *testing.T) {
	for _, theme := range []struct {
		name, locale string
		dark         bool
		labels       []string
	}{
		{"light", "en", false, []string{"Check Updates", "Default model", "Account usage", "Refresh usage", "Track usage", "5 hours", "64% used"}},
		{"dark", "en", true, []string{"Check Updates", "Default model", "Account usage", "Refresh usage", "Track usage", "5 hours", "64% used"}},
		{"compact-zh", "zh-Hans", false, []string{"检查更新", "默认模型", "账户额度", "刷新额度", "额度跟踪", "5 小时", "已用 64%"}},
	} {
		t.Run(theme.name, func(t *testing.T) {
			app, tester := newHeadlessApp(theme.dark, theme.locale)
			app.CLIStatus = agentQuotaTestCLIs()
			app.quota.tracked = map[Provider]bool{ProviderCodex: true, ProviderClaude: true}
			reset := time.Date(2026, 12, 10, 14, 30, 0, 0, time.UTC)
			app.quota.entries = map[Provider]*quotaEntry{
				ProviderCodex: {checkedAt: reset.Add(-3 * time.Hour), reading: agent.Quota{Plan: "Example Plus", Windows: []agent.QuotaWindow{
					{Minutes: 300, UsedPercent: 64, ResetsAt: reset},
					{Minutes: 10080, UsedPercent: 28, ResetsAt: reset.Add(72 * time.Hour)},
				}}},
				ProviderClaude: {checkedAt: reset.Add(-3 * time.Hour), reading: agent.Quota{Plan: "Example Pro", Windows: []agent.QuotaWindow{
					{Minutes: 300, UsedPercent: 19, ResetsAt: reset.Add(30 * time.Minute)},
					{Minutes: 10080, UsedPercent: 83, ResetsAt: reset.Add(48 * time.Hour)},
				}}},
			}
			app.SettingsSection = settingsSecAgents
			app.OpenSettings()
			tester.Frame()
			for _, label := range theme.labels {
				if !tester.HasText(label) {
					t.Errorf("missing %q", label)
				}
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				if theme.name == "compact-zh" {
					tester.Resize(880, 580)
					tester.Frame()
				}
				savePNG(t, filepath.Join(dir, "mycode-agent-quota-"+theme.name+".png"), tester.Image())
			}
		})
	}
}

func TestAgentQuotaSwitchesDefaultOffAndPersist(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	app.CLIStatus = agentQuotaTestCLIs()
	path := filepath.Join(t.TempDir(), "preferences.json")
	app.ApplyPreferences(path, config.DefaultPreferences())
	t.Cleanup(app.Close)
	app.SettingsSection = settingsSecAgents
	app.OpenSettings()
	tester.Frame()
	if len(app.quota.tracked) != 0 {
		t.Fatalf("tracking enabled by default: %v", app.quota.tracked)
	}
	if err := tester.Click("Track usage for Codex"); err != nil {
		t.Fatal(err)
	}
	if !app.quota.tracked[ProviderCodex] || app.quota.tracked[ProviderClaude] {
		t.Fatalf("the switch changed the wrong agent: %v", app.quota.tracked)
	}
	saved, err := storage.Load(path)
	if err != nil || len(saved.QuotaAgents) != 1 || saved.QuotaAgents[0] != "codex" {
		t.Fatalf("stored quota tracking = %v, %v", saved.QuotaAgents, err)
	}
	reopened := NewApp()
	reopened.DisableLiveTerminal()
	reopened.ApplyPreferences("", saved)
	if !reopened.quota.tracked[ProviderCodex] || reopened.quota.tracked[ProviderClaude] {
		t.Fatalf("reopened tracking = %v", reopened.quota.tracked)
	}
	tester.Frame()
	if err := tester.Click("Track usage for Codex"); err != nil {
		t.Fatal(err)
	}
	if app.quota.tracked[ProviderCodex] {
		t.Fatal("Codex quota tracking was not turned off")
	}
	saved, err = storage.Load(path)
	if err != nil || len(saved.QuotaAgents) != 0 {
		t.Fatalf("disabled tracking persisted as %v, %v", saved.QuotaAgents, err)
	}
}

func TestAgentQuotaHidesUnsupportedProviders(t *testing.T) {
	for _, theme := range []struct {
		name string
		dark bool
	}{{"light", false}, {"dark", true}} {
		t.Run(theme.name, func(t *testing.T) {
			app, tester := newHeadlessApp(theme.dark, "en")
			defer app.Close()
			registerOfficialTestAgentPlugins(t, app, ProviderMiMoCode, ProviderOhMyPi, ProviderCodeBuddy)
			prefs := config.DefaultPreferences()
			prefs.Onboarded = true
			prefs.QuotaAgents = []string{string(ProviderClaude), string(ProviderMiMoCode), string(ProviderOhMyPi), string(ProviderCodeBuddy)}
			app.ApplyPreferences("", prefs)
			app.CLIStatus = map[agent.Provider]agent.CLIStatus{
				agent.ProviderClaude:    {Installed: true},
				agent.ProviderMiMoCode:  {Installed: true},
				agent.ProviderOhMyPi:    {Installed: true},
				agent.ProviderCodeBuddy: {Installed: true},
			}
			app.ShowSettings = true
			app.SettingsSection = settingsSecAgents
			app.Sync()
			tester.Frame()
			if _, ok := tester.Find("Track usage for Claude"); !ok || !app.quota.tracked[ProviderClaude] {
				t.Error("a supported Agent lost its quota setting")
			}
			for _, provider := range []struct {
				id   Provider
				name string
			}{{ProviderMiMoCode, "MiMo Code"}, {ProviderOhMyPi, "Oh My Pi"}, {ProviderCodeBuddy, "CodeBuddy"}} {
				if _, ok := tester.Find("Track usage for " + provider.name); ok {
					t.Errorf("found a quota switch for %s", provider.name)
				}
				if app.quota.tracked[provider.id] {
					t.Errorf("restored an unsupported quota setting for %s", provider.name)
				}
				app.setAgentQuotaTracking(provider.id, true)
				if app.quota.tracked[provider.id] {
					t.Errorf("%s was tracked without an implemented reader", provider.name)
				}
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				if header, ok := tester.Find("Account usage"); ok {
					tester.Scroll(header.Center(), 0, 1600)
					tester.Frame()
				}
				savePNG(t, filepath.Join(dir, "mycode-agent-quota-support-"+theme.name+".png"), tester.Image())
			}
		})
	}
}

func TestSidebarClickDuringQuotaUpdate(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	t.Cleanup(app.Close)
	app.CLIStatus = agentQuotaTestCLIs()
	app.quota.tracked = map[Provider]bool{ProviderCodex: true}
	app.quota.read = func(context.Context, agent.CLIStatus) (agent.Quota, error) {
		return agent.Quota{Plan: "Sample plan"}, nil
	}
	clickDuringOutput(t, tester, app.t("sidebar.toggleProjectsSection"), func() {
		app.StartQuotaPolling()
		frameUntil(t, tester, "quota reading", func() bool {
			entry := app.quota.entries[ProviderCodex]
			return entry != nil && entry.reading.Plan == "Sample plan"
		})
	})
	if !app.ProjectsSectionCollapsed {
		t.Fatal("quota update interrupted sidebar collapse")
	}
}

func TestAgentQuotaPollsOnlyTrackedAgentsOnTheirOwnSchedule(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		app := NewApp()
		app.DisableLiveTerminal()
		defer app.Close()
		app.CLIStatus = agentQuotaTestCLIs()
		calls := make(chan agent.Provider, 8)
		app.quota.read = func(_ context.Context, status agent.CLIStatus) (agent.Quota, error) {
			calls <- status.Provider
			return agent.Quota{Windows: []agent.QuotaWindow{{Minutes: 300, UsedPercent: 12}}}, nil
		}
		expect := func(want ...agent.Provider) {
			t.Helper()
			synctest.Wait()
			if len(calls) != len(want) {
				t.Fatalf("got %d probes, want %v", len(calls), want)
			}
			for _, p := range want {
				if got := <-calls; got != p {
					t.Fatalf("got %s probe, want %s", got, p)
				}
			}
		}
		app.StartQuotaPolling()
		app.refreshAgentQuotas(true)
		expect()
		app.setAgentQuotaTracking(ProviderCodex, true)
		expect(agent.ProviderCodex)
		<-time.After(5 * time.Minute)
		app.setAgentQuotaTracking(ProviderClaude, true)
		expect(agent.ProviderClaude)
		<-time.After(quotaPollInterval - 5*time.Minute)
		expect(agent.ProviderCodex)
		<-time.After(5 * time.Minute)
		expect(agent.ProviderClaude)
		app.setAgentQuotaTracking(ProviderCodex, false)
		<-time.After(quotaPollInterval)
		expect(agent.ProviderClaude)
		app.setAgentQuotaTracking(ProviderClaude, false)
		if app.quota.timer != nil {
			t.Fatal("quota timer is still armed with tracking off")
		}
	})
}

func TestAgentQuotaStopsPendingProbeAndHonorsRetryAfter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		app := NewApp()
		app.DisableLiveTerminal()
		defer app.Close()
		app.CLIStatus = agentQuotaTestCLIs()
		calls := make(chan agent.Provider, 8)
		app.quota.read = func(ctx context.Context, status agent.CLIStatus) (agent.Quota, error) {
			calls <- status.Provider
			switch status.Provider {
			case agent.ProviderClaude:
				return agent.Quota{}, &agent.QuotaRateLimit{RetryAt: time.Now().Add(2 * quotaPollInterval)}
			default:
				<-ctx.Done()
				return agent.Quota{Windows: []agent.QuotaWindow{{Minutes: 300, UsedPercent: 99}}}, nil
			}
		}
		app.setAgentQuotaTracking(ProviderClaude, true)
		synctest.Wait()
		app.setAgentQuotaTracking(ProviderCodex, true)
		synctest.Wait()
		app.refreshAgentQuotas(true)
		app.setAgentQuotaTracking(ProviderCodex, false)
		synctest.Wait()
		if entry := app.quota.entries[ProviderCodex]; entry != nil {
			t.Fatalf("stopped probe published a result: %+v", entry)
		}
		<-time.After(quotaPollInterval)
		synctest.Wait()
		if len(calls) != 2 {
			t.Fatalf("unexpected probes during backoff: %d", len(calls))
		}
		<-time.After(quotaPollInterval)
		synctest.Wait()
		if len(calls) != 3 {
			t.Fatalf("should retry after provider cooldown, got %d calls", len(calls))
		}
	})
}

func agentQuotaTestCLIs() map[agent.Provider]agent.CLIStatus {
	return map[agent.Provider]agent.CLIStatus{
		agent.ProviderCodex:       {Installed: true},
		agent.ProviderClaude:      {Installed: true},
		agent.ProviderAntigravity: {Installed: true},
		agent.ProviderOpenCode:    {Installed: true},
		agent.ProviderHermes:      {Installed: true},
		agent.ProviderZCode:       {Installed: true},
		agent.ProviderPi:          {Installed: true},
		agent.ProviderGrok:        {Installed: false},
	}
}

func TestQuotaSummaryKeepsLongLabelsOnOneLine(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	a.CLIStatus = agentQuotaTestCLIs()
	entry := &quotaEntry{}
	a.quota.entries = map[Provider]*quotaEntry{ProviderCodex: entry}
	height := func(label string) (float32, float32) {
		entry.reading.Plan = label
		status := a.quotaStatus(ProviderCodex, entry)
		tt := ui.NewTester(func() {
			a.renderQuotaSummary(components.NewPalette(false), modelOption{Provider: ProviderCodex, Name: label})
		}, 294, 300)
		name, ok := tt.Find(label)
		line, found := tt.Find(status)
		if !ok || !found {
			t.Fatal("missing quota labels")
		}
		return name.H, line.H
	}
	name, status := height("Sample")
	longName, longStatus := height("Example plan with a very long name that exceeds the width of the quota popover")
	if longName > name+1 || longStatus > status+1 {
		t.Errorf("summary heights grew from %v/%v to %v/%v", name, status, longName, longStatus)
	}
}

func TestQuotaWindowVisualTiers(t *testing.T) {
	cases := []struct {
		used       float64
		wantTier   quotaTier
		wantStatus string
		wantClamp  float64
		wantPct    int
	}{
		{0, quotaTierHealthy, "", 0, 0},
		{27, quotaTierHealthy, "", 27, 27},
		{79.4, quotaTierHealthy, "", 79.4, 79},
		{79.6, quotaTierLow, "quota.statusLow", 79.6, 80},
		{80, quotaTierLow, "quota.statusLow", 80, 80},
		{83, quotaTierLow, "quota.statusLow", 83, 83},
		{99.4, quotaTierLow, "quota.statusLow", 99.4, 99},
		{99.6, quotaTierExhausted, "quota.statusExhausted", 100, 100},
		{100, quotaTierExhausted, "quota.statusExhausted", 100, 100},
		{120, quotaTierExhausted, "quota.statusExhausted", 100, 120},
	}
	for _, tc := range cases {
		got := resolveQuotaWindowVisual(tc.used)
		if got.Tier != tc.wantTier || got.StatusKey != tc.wantStatus || got.ClampedUsed != tc.wantClamp || got.Percent != tc.wantPct {
			t.Errorf("resolveQuotaWindowVisual(%v) = %+v, want tier=%v status=%q clamp=%v pct=%d",
				tc.used, got, tc.wantTier, tc.wantStatus, tc.wantClamp, tc.wantPct)
		}
	}
	healthy := resolveQuotaWindowVisual(27)
	low := resolveQuotaWindowVisual(85)
	exhausted := resolveQuotaWindowVisual(100)
	if healthy.Fill == low.Fill || low.Fill == exhausted.Fill || healthy.Fill == exhausted.Fill {
		t.Fatalf("expected distinct fill colors across healthy/low/exhausted tiers: %v / %v / %v",
			healthy.Fill, low.Fill, exhausted.Fill)
	}
	if healthy.Text == low.Text || low.Text == exhausted.Text || healthy.Text == exhausted.Text {
		t.Fatalf("expected distinct text colors across healthy/low/exhausted tiers: %v / %v / %v",
			healthy.Text, low.Text, exhausted.Text)
	}
}

func TestAgentQuotaTierBadgesRender(t *testing.T) {
	for _, tc := range []struct {
		name, locale, lowBadge, exhaustedBadge string
		dark                                   bool
	}{
		{"zh-light", "zh-Hans", "额度不足", "已用完", false},
		{"zh-dark", "zh-Hans", "额度不足", "已用完", true},
		{"en-light", "en", "Low", "Exhausted", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, tc.locale)
			t.Cleanup(app.Close)
			app.CLIStatus = agentQuotaTestCLIs()
			app.quota.tracked = map[Provider]bool{ProviderAntigravity: true}
			reset := time.Date(2026, 12, 20, 7, 24, 0, 0, time.UTC)
			app.quota.entries = map[Provider]*quotaEntry{
				ProviderAntigravity: {checkedAt: reset.Add(-2 * time.Hour), reading: agent.Quota{
					Windows: []agent.QuotaWindow{
						{Name: "Gemini Models", Minutes: 10080, UsedPercent: 27, ResetsAt: reset},
						{Name: "Gemini Models", Minutes: 300, UsedPercent: 0},
						{Name: "Claude and GPT models", Minutes: 10080, UsedPercent: 86, ResetsAt: reset.Add(-15 * time.Hour)},
						{Name: "Claude and GPT models", Minutes: 300, UsedPercent: 100, ResetsAt: reset.Add(-58 * time.Hour)},
					},
				}},
			}
			app.Sync()
			tester.Frame()
			if err := tester.Click(app.t("quota.shortcut")); err != nil {
				t.Fatal(err)
			}
			tester.Advance(260 * time.Millisecond)
			if !tester.HasExactText(tc.lowBadge) {
				t.Errorf("popover missing low quota badge %q", tc.lowBadge)
			}
			if !tester.HasExactText(tc.exhaustedBadge) {
				t.Errorf("popover missing exhausted quota badge %q", tc.exhaustedBadge)
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "mycode-quota-tiers-popover-"+tc.name+".png"), tester.Image())
			}
			app.SettingsSection = settingsSecAgents
			app.OpenSettings()
			tester.Advance(260 * time.Millisecond)
			if !tester.HasExactText(tc.lowBadge) || !tester.HasExactText(tc.exhaustedBadge) {
				t.Errorf("settings missing quota status badges %q / %q", tc.lowBadge, tc.exhaustedBadge)
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "mycode-quota-tiers-settings-"+tc.name+".png"), tester.Image())
			}
		})
	}
}

func TestQuotaTopBarMultiSelectAndMetricPersistence(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	t.Cleanup(app.Close)
	app.CLIStatus = agentQuotaTestCLIs()
	app.quota.tracked = map[Provider]bool{ProviderAntigravity: true}
	reset := time.Date(2026, 12, 20, 7, 24, 0, 0, time.UTC)
	app.quota.entries = map[Provider]*quotaEntry{
		ProviderAntigravity: {checkedAt: reset.Add(-1 * time.Hour), reading: agent.Quota{
			Windows: []agent.QuotaWindow{
				{Name: "Gemini Models", Minutes: 10080, UsedPercent: 37, ResetsAt: reset},
				{Name: "Gemini Models", Minutes: 300, UsedPercent: 4, ResetsAt: reset.Add(-5 * time.Hour)},
				{Name: "Claude and GPT models", Minutes: 10080, UsedPercent: 13, ResetsAt: reset.Add(-15 * time.Hour)},
				{Name: "Claude and GPT models", Minutes: 300, UsedPercent: 0},
			},
		}},
	}
	if th := app.activeThread(); th != nil {
		th.Provider = ProviderAntigravity
		th.ModelID = "gemini-4-neon-xhigh"
		th.ModelLabel = "Gemini 4 Neon"
	}
	app.Sync()
	tester.Frame()

	// 1. Default selects Weekly remaining percentage (100 - 37 = 63% for Gemini Models).
	if got := app.effectiveQuotaTopBarWindows(); len(got) != 1 || got[0] != quotaPeriodWeekly {
		t.Fatalf("expected default top-bar quota windows [weekly], got %v", got)
	}
	if !tester.HasExactText("G周") || !tester.HasExactText("63%") {
		t.Fatalf("expected default top-bar pill to display G周 63%%")
	}
	if tester.HasExactText("G5h") {
		t.Fatalf("expected 5h hidden by default")
	}

	// 2. Switching active thread model to Claude automatically switches to Claude group (100 - 13 = 87%).
	if th := app.activeThread(); th != nil {
		th.ModelID = "claude-opus-5-5"
		th.ModelLabel = "Claude Opus 5.5"
	}
	app.markTabs()
	tester.Frame()
	if !tester.HasExactText("C周") || !tester.HasExactText("87%") {
		t.Fatalf("expected Claude model thread to display C周 87%%")
	}

	// Switch back to Gemini and enable multi-select: Weekly + 5h simultaneously.
	if th := app.activeThread(); th != nil {
		th.ModelID = "gemini-4-neon-xhigh"
		th.ModelLabel = "Gemini 4 Neon"
	}
	app.toggleQuotaTopBarWindow(quotaPeriod5h)
	tester.Frame()
	if !tester.HasExactText("G周") || !tester.HasExactText("63%") || !tester.HasExactText("G5h") || !tester.HasExactText("96%") {
		t.Fatalf("expected multi-selected Weekly + 5h pills (G周 63%% & G5h 96%%)")
	}

	// 3. Switch percentage mode to Used -> shows 37% and 4%.
	app.setQuotaTopBarMetric(quotaMetricUsed)
	tester.Frame()
	if !tester.HasExactText("37%") || !tester.HasExactText("4%") {
		t.Fatalf("expected Used metric mode to show 37%% and 4%%")
	}

	// 4. Verify snapshot persistence round-trip including explicit empty (icon-only) selection.
	snap := app.currentPreferencesSnapshot()
	if !snap.QuotaTopBarWindowsSet || len(snap.QuotaTopBarWindows) != 2 || snap.QuotaTopBarMetric != quotaMetricUsed {
		t.Fatalf("unexpected persisted quota top-bar prefs: %+v", snap)
	}
	app.toggleQuotaTopBarWindow(quotaPeriodWeekly)
	app.toggleQuotaTopBarWindow(quotaPeriod5h)
	tester.Frame()
	if tester.HasExactText("G周") || tester.HasExactText("G5h") {
		t.Fatalf("expected icon-only top-bar trigger when all windows unchecked")
	}
	emptySnap := app.currentPreferencesSnapshot()
	if !emptySnap.QuotaTopBarWindowsSet || len(emptySnap.QuotaTopBarWindows) != 0 {
		t.Fatalf("expected empty customized windows persisted cleanly, got %+v", emptySnap)
	}
	reloaded := NewApp()
	reloaded.ApplyPreferences("", emptySnap)
	if got := reloaded.effectiveQuotaTopBarWindows(); len(got) != 0 {
		t.Fatalf("expected reloaded empty selection to stay icon-only, got %v", got)
	}
}

func TestAgentQuotaInlineRefreshButton(t *testing.T) {
	for _, tc := range []struct {
		name, locale   string
		codexRefresh   string
		claudeRefresh  string
		antigravBtn    string
		updatedUsedTxt string
	}{
		{
			name:           "zh",
			locale:         "zh-Hans",
			codexRefresh:   "刷新 Codex 的额度",
			claudeRefresh:  "刷新 Claude 的额度",
			antigravBtn:    "刷新 Antigravity 的额度",
			updatedUsedTxt: "已用 42%",
		},
		{
			name:           "en",
			locale:         "en",
			codexRefresh:   "Refresh usage for Codex",
			claudeRefresh:  "Refresh usage for Claude",
			antigravBtn:    "Refresh usage for Antigravity",
			updatedUsedTxt: "42% used",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(false, tc.locale)
			t.Cleanup(app.Close)
			app.CLIStatus = agentQuotaTestCLIs()
			app.quota.tracked = map[Provider]bool{
				ProviderCodex:  true,
				ProviderClaude: true,
			}
			now := time.Now()
			app.quota.entries = map[Provider]*quotaEntry{
				ProviderCodex: {
					checkedAt: now.Add(-2 * time.Minute),
					reading: agent.Quota{
						Plan:    "Starter",
						Windows: []agent.QuotaWindow{{Minutes: 10080, UsedPercent: 10}},
					},
				},
				ProviderClaude: {
					checkedAt: now.Add(-2 * time.Minute),
					reading: agent.Quota{
						Plan:    "Max",
						Windows: []agent.QuotaWindow{{Minutes: 10080, UsedPercent: 20}},
					},
				},
			}
			started := make(chan agent.Provider, 4)
			release := make(chan struct{})
			app.quota.read = func(_ context.Context, status agent.CLIStatus) (agent.Quota, error) {
				started <- status.Provider
				<-release
				return agent.Quota{
					Plan:    "Pro Plus",
					Windows: []agent.QuotaWindow{{Minutes: 10080, UsedPercent: 42}},
				}, nil
			}

			app.SettingsSection = settingsSecAgents
			app.OpenSettings()
			tester.Frame()

			if _, ok := tester.Find(tc.codexRefresh); !ok {
				t.Fatalf("missing inline quota refresh button %q", tc.codexRefresh)
			}
			if _, ok := tester.Find(tc.claudeRefresh); !ok {
				t.Fatalf("missing inline quota refresh button %q", tc.claudeRefresh)
			}
			if _, ok := tester.Find(tc.antigravBtn); ok {
				t.Fatalf("unexpected inline quota refresh button %q for untracked agent", tc.antigravBtn)
			}

			if err := tester.Click(tc.codexRefresh); err != nil {
				t.Fatalf("click %q failed: %v", tc.codexRefresh, err)
			}
			select {
			case got := <-started:
				if got != agent.ProviderCodex {
					t.Fatalf("clicked Codex refresh but probed %s", got)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for Codex quota refresh probe")
			}

			tester.Frame()
			if !app.isRefreshingAgentQuota(ProviderCodex) {
				t.Fatal("expected Codex quota probe to report refreshing while in-flight")
			}
			if app.canRefreshAgentQuota(ProviderCodex) {
				t.Fatal("expected Codex refresh button disabled while in-flight")
			}
			if !app.canRefreshAgentQuota(ProviderClaude) {
				t.Fatal("expected Claude refresh button to stay enabled while only Codex refreshes")
			}
			if !tester.HasText(app.t("quota.loading")) {
				t.Fatalf("expected loading status %q while Codex refreshes", app.t("quota.loading"))
			}

			// Clicking again while in-flight must not start a duplicate probe.
			_ = tester.Click(tc.codexRefresh)
			select {
			case dup := <-started:
				t.Fatalf("unexpected duplicate probe for %s while in-flight", dup)
			default:
			}

			close(release)
			frameUntil(t, tester, "updated codex quota", func() bool {
				entry := app.quota.entries[ProviderCodex]
				return entry != nil && entry.cancel == nil && entry.reading.Plan == "Pro Plus"
			})
			if !tester.HasExactText(tc.updatedUsedTxt) || !tester.HasText("Pro Plus") {
				t.Fatalf("expected updated quota (%q, Pro Plus) rendered after refresh", tc.updatedUsedTxt)
			}
			if !app.canRefreshAgentQuota(ProviderCodex) {
				t.Fatal("expected Codex refresh button re-enabled after completion")
			}
			select {
			case other := <-started:
				t.Fatalf("unexpected extra probe for %s; only Codex should have refreshed", other)
			default:
			}

			// Rate-limit cooldown must disable Codex's inline refresh button.
			app.quota.retryAt = map[Provider]time.Time{ProviderCodex: time.Now().Add(10 * time.Minute)}
			app.markSettings()
			tester.Frame()
			if app.canRefreshAgentQuota(ProviderCodex) {
				t.Fatal("expected Codex refresh disabled during rate-limit cooldown")
			}
			_ = tester.Click(tc.codexRefresh)
			select {
			case p := <-started:
				t.Fatalf("probed %s during rate-limit cooldown", p)
			default:
			}
		})
	}
}

func TestMobileQuotaTopBarPreferences(t *testing.T) {
	a, v := newHeadlessApp(false, "zh-Hans")
	t.Cleanup(a.Close)
	v.Frame()
	adapter := &desktopRemoteAdapter{app: a}
	initial := adapter.buildAccountQuotasLocked().TopBar
	if initial == nil || len(initial.Periods) != 1 || initial.Periods[0] != "weekly" || initial.Metric != "remaining" {
		t.Fatalf("unexpected default: %+v", initial)
	}
	a.toggleQuotaTopBarWindow(quotaPeriodWeekly)
	if periods := adapter.buildAccountQuotasLocked().TopBar.Periods; periods == nil || len(periods) != 0 {
		t.Fatal("explicit empty selection lost")
	}
	a.toggleQuotaTopBarWindow(quotaPeriod5h)
	a.setQuotaTopBarMetric(quotaMetricUsed)
	current := adapter.buildAccountQuotasLocked().TopBar
	if len(current.Periods) != 1 || current.Periods[0] != "5h" || current.Metric != "used" || initial.Periods[0] != "weekly" {
		t.Fatalf("snapshot mismatch: %+v", current)
	}
}
