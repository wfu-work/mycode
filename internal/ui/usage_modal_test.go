package mycodeui

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/components"
	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/pluginhost"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wfu/mycode/sdk/plugin-go/sessionlog"
)

func TestUsageQuotaColorThresholds(t *testing.T) {
	pal := components.NewPalette(false)
	for pct, want := range map[int]s.Color{
		0: pal.Danger, 19: pal.Danger,
		20: pal.Warning, 49: pal.Warning,
		50: pal.Link, 74: pal.Link,
		75: pal.Success, 100: pal.Success,
	} {
		if got := usageQuotaColor(pal, pct); got != want {
			t.Errorf("remaining %d%%: got %v, want %v", pct, got, want)
		}
	}
}

func TestUsageQuotaRings(t *testing.T) {
	for _, tc := range []struct {
		name, locale string
		dark         bool
	}{
		{"light-zh", "zh-Hans", false},
		{"dark-zh", "zh-Hans", true},
		{"dark-en", "en", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, tester := newHeadlessApp(tc.dark, tc.locale)
			defer a.Close()
			now := time.Now()
			a.quota.entries = map[Provider]*quotaEntry{
				ProviderCodex: {reading: agent.Quota{Windows: []agent.QuotaWindow{
					{Minutes: 10080, UsedPercent: 49, ResetsAt: now.Add(142 * time.Hour)},
				}}},
				ProviderAntigravity: {reading: agent.Quota{Windows: []agent.QuotaWindow{
					{Name: "Gemini Pro", Minutes: 10080, UsedPercent: 100, ResetsAt: now.Add(34 * time.Minute)},
					{Name: "Gemini", Minutes: 300, UsedPercent: 0, ResetsAt: now.Add(5 * time.Hour)},
					{Name: "Gemini", Minutes: 10080, UsedPercent: 67, ResetsAt: now.Add(120 * time.Hour)},
					{Name: "Claude & GPT", Minutes: 300, UsedPercent: 88, ResetsAt: now.Add(2 * time.Hour)},
					{Name: "Claude & GPT", Minutes: 10080, UsedPercent: 18, ResetsAt: now.Add(110 * time.Hour)},
				}}},
			}
			a.OpenUsageModal()
			tester.Advance(time.Second)
			img := tester.Image()
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "quota-rings-"+tc.name+".png"), img)
			}
			if !tester.HasExactText(a.t("quota.statusExhausted")) {
				t.Error("0% should be marked as exhausted")
			}
			pal := components.NewPalette(tc.dark)
			cards := a.cachedUsageModalReport().QuotaCards
			if len(cards) != 6 {
				t.Fatalf("got %d quota cards, want 6", len(cards))
			}
			for _, card := range cards {
				meter, ok := tester.AccessByRole(ui.RoleMeter, card.Title)
				if !ok || meter.Now != float64(card.RemainingPct) {
					t.Fatalf("missing remaining quota for %s", card.Title)
				}
				fg := usageQuotaColor(pal, card.RemainingPct)
				near := func(x, y int, want s.Color) bool {
					p := img.RGBAAt(x, y)
					dr, dg, db := int(p.R)-int(want.R), int(p.G)-int(want.G), int(p.B)-int(want.B)
					return dr*dr+dg*dg+db*db < 24*24
				}
				// Sample the painted stroke clockwise from twelve. An icon tint
				// used to flatten the arc and track into a single solid ring.
				r := meter.Bounds
				center := r.Center()
				for _, pct := range []int{6, 25, 42, 65, 75, 92} {
					sin, cos := math.Sincos(float64(pct) * 2 * math.Pi / 100)
					x := int(center.X + r.W*0.42*float32(sin))
					y := int(center.Y - r.H*0.42*float32(cos))
					want := fg
					if pct > card.RemainingPct {
						want = pal.Surface.Mix(fg, 0.20)
					}
					if !near(x, y, want) {
						t.Errorf("%d%% remaining: unexpected stroke at %d%%: %v, want %v", card.RemainingPct, pct, img.RGBAAt(x, y), want)
					}
				}
				digits := false
				for y := int(center.Y - r.H/6); y < int(center.Y+r.H/6); y++ {
					for x := int(center.X - r.W/4); x < int(center.X+r.W/4); x++ {
						digits = digits || near(x, y, fg)
					}
				}
				if !digits {
					t.Errorf("%d%%: missing percentage text in the expected color", card.RemainingPct)
				}
			}
		})
	}
}

func TestSidebarUsageTriggerVisibilityAndModalDashboard(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	defer app.Close()

	// 1. Before enabling mycode-quota-monitor, the sidebar footer statistics button must NOT render.
	if _, ok := tester.Find(app.t("usageModal.triggerLabel")); ok {
		t.Fatalf("expected sidebar usage modal trigger hidden when quota-monitor plugin is not installed")
	}

	// 2. Register & enable mycode-quota-monitor via a real PluginManager.
	ctx := context.Background()
	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: t.TempDir(),
		Role:    plugin.RoleDesktop,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()

	if err := mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:                 quotaMonitorPluginID,
		CurrentVersion:     "1.3.0",
		Enabled:            true,
		Verified:           true,
		State:              plugin.StateRunning,
		Source:             "builtin",
		GrantedPermissions: []plugin.Permission{plugin.PermUISlot},
		ConfigPlain: map[string]any{
			"daily_budget_usd":    50,
			"monthly_budget_usd":  500,
			"alert_threshold_pct": 80,
			"scan_local_logs":     true,
		},
		Manifest: plugin.Manifest{
			ID:          quotaMonitorPluginID,
			Version:     "1.3.0",
			Runtime:     plugin.RuntimeInProcess,
			Name:        sdui.LocalizedText{"zh-Hans": "配额与成本", "en": "Quota Monitor"},
			Permissions: []plugin.Permission{plugin.PermUISlot},
			SettingsTabs: []sdui.SettingsTabDeclaration{
				{ID: "quota_settings", Title: sdui.LocalizedText{"zh-Hans": "配额与成本"}, Icon: "gauge"},
			},
		},
	}, &pluginhost.InProcessHandler{
		RenderView: func(_ context.Context, _ pluginhost.ViewRequest) (*sdui.UIResponse, error) {
			return &sdui.UIResponse{Root: &sdui.UINode{ID: "root", Kind: sdui.NodeColumn}}, nil
		},
	}); err != nil {
		t.Fatalf("register quota-monitor: %v", err)
	}
	app.Plugins = mgr
	app.RefreshPluginUI()

	// Seed real Antigravity & Claude usage + Antigravity live quota windows matching Screenshot 3.
	now := time.Now()
	if app.CLIStatus == nil {
		app.CLIStatus = make(map[agent.Provider]agent.CLIStatus)
	}
	app.CLIStatus[agent.ProviderAntigravity] = agent.CLIStatus{Provider: agent.ProviderAntigravity, Installed: true}
	app.CLIStatus[agent.ProviderClaude] = agent.CLIStatus{Provider: agent.ProviderClaude, Installed: true}
	app.CLIStatus[agent.ProviderCodex] = agent.CLIStatus{Provider: agent.ProviderCodex, Installed: true}
	app.quota.entries = map[Provider]*quotaEntry{
		ProviderAntigravity: {
			checkedAt: now,
			reading: agent.Quota{
				Windows: []agent.QuotaWindow{
					{Name: "Gemini", Minutes: 7 * 24 * 60, UsedPercent: 15, ResetsAt: now.Add(5*24*time.Hour + 18*time.Hour)},
					{Name: "Gemini", Minutes: 5 * 60, UsedPercent: 10, ResetsAt: now.Add(2 * time.Minute)},
					{Name: "Claude & GPT", Minutes: 7 * 24 * 60, UsedPercent: 7, ResetsAt: now.Add(5*24*time.Hour + 4*time.Hour)},
					{Name: "Claude & GPT", Minutes: 5 * 60, UsedPercent: 0, ResetsAt: now.Add(5 * time.Hour)},
				},
			},
		},
	}

	repoID := ""
	if len(app.Repos) > 0 {
		repoID = app.Repos[0].ID
	}
	app.Threads = append(app.Threads, &Thread{
		ID:           "th-agy-usage",
		Title:        "Antigravity heavy coding",
		Provider:     ProviderAntigravity,
		ModelID:      "gemini-4-neon",
		RepoID:       repoID,
		Workspace:    WorkspaceMainRepo,
		LastActiveAt: now.Add(-2 * time.Hour),
		Messages: []*Message{
			{
				ID:         "m1",
				finishedAt: now.Add(-2 * time.Hour),
				UsageSteps: []UsageStep{
					{
						StepID:        "s1",
						Model:         "gemini-4-neon",
						StartedAtUnix: now.Add(-2 * time.Hour).Unix(),
						InputTokens:   2_000_000,
						CachedTokens:  8_000_000,
						OutputTokens:  500_000,
						TotalTokens:   10_500_000,
						CostUSD:       13.00,
					},
				},
			},
		},
	})

	// Seed a synthetic local ~/.claude/projects JSONL log to verify local log merging.
	fakeHome := t.TempDir()
	claudeDir := filepath.Join(fakeHome, ".claude", "projects", "demo")
	if err := os.MkdirAll(claudeDir, 0o755); err != nil {
		t.Fatalf("mkdir claudeDir: %v", err)
	}
	jsonlLine := `{"timestamp":"` + now.Add(-1*time.Hour).UTC().Format(time.RFC3339Nano) + `","sessionId":"ext-claude-1","message":{"model":"claude-sonnet-4","usage":{"input_tokens":100000,"output_tokens":50000,"cache_read_input_tokens":900000}}}` + "\n"
	if err := os.WriteFile(filepath.Join(claudeDir, "ext-claude-1.jsonl"), []byte(jsonlLine), 0o644); err != nil {
		t.Fatalf("write claude jsonl: %v", err)
	}
	app.UsageModal.localHomeHook = fakeHome

	app.Sync()
	tester.Frame()

	// 3. Sidebar footer statistics icon must now appear strictly left of the Settings gear button.
	statsBounds, okStats := tester.Find(app.t("usageModal.triggerLabel"))
	settingsBounds, okSet := tester.Find(app.t("settings.title"))
	if !okStats || !okSet {
		t.Fatalf("expected sidebar stats trigger (%v) and settings button (%v)", okStats, okSet)
	}
	if statsBounds.X >= settingsBounds.X {
		t.Fatalf("expected stats trigger strictly left of settings icon (statsX=%.1f, settingsX=%.1f)", statsBounds.X, settingsBounds.X)
	}

	// 4. Click stats trigger -> centered modal opens with real-time circular quota rings, chart, cache savings, and models.
	if err := tester.Click(app.t("usageModal.triggerLabel")); err != nil {
		t.Fatalf("click stats trigger: %v", err)
	}
	tester.Frame()
	if !app.UsageModal.Open {
		t.Fatalf("expected UsageModal open after clicking sidebar stats icon")
	}

	for _, want := range []string{
		app.t("usageModal.liveQuota"),
		"Antigravity · Weekly · Gemini",
		"Antigravity · 5h · Gemini",
		"Antigravity · Weekly · Claude & GPT",
		"Antigravity · 5h · Claude & GPT",
		"85%",
		"100%",
		app.t("usageModal.tokenBreakdown"),
		app.t("usageModal.cacheSavings"),
		"gemini-4-neon",
		"claude-sonnet-4",
	} {
		if !tester.HasText(want) {
			t.Fatalf("expected UsageModal to display %q", want)
		}
	}

	// 5. Switch timeframe (7D) and metric (Tokens), and filter by Antigravity on left rail.
	if err := tester.Click(app.t("usageModal.range7d")); err != nil {
		t.Fatalf("click 7D range: %v", err)
	}
	tester.Frame()
	if app.UsageModal.RangeIdx != usageRange7d {
		t.Fatalf("expected RangeIdx=7d, got %d", app.UsageModal.RangeIdx)
	}

	if err := tester.Click(app.t("usageModal.metricTokens")); err != nil {
		t.Fatalf("click Tokens metric: %v", err)
	}
	tester.Frame()
	if app.UsageModal.MetricIdx != usageMetricTokens {
		t.Fatalf("expected MetricIdx=Tokens, got %d", app.UsageModal.MetricIdx)
	}

	if err := tester.Click("Antigravity"); err != nil {
		t.Fatalf("click Antigravity rail filter: %v", err)
	}
	tester.Frame()
	if app.UsageModal.SelectedAgent != ProviderAntigravity {
		t.Fatalf("expected SelectedAgent=antigravity, got %q", app.UsageModal.SelectedAgent)
	}
	if tester.HasText("claude-sonnet-4") {
		t.Fatalf("expected claude-sonnet-4 filtered out when Antigravity agent is selected")
	}

	// 6. Esc closes the modal cleanly.
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if app.UsageModal.Open {
		t.Fatalf("expected Esc to close UsageModal")
	}

	// 7. Host action OpenModal="usage_quota" from plugin Settings closes Settings and opens UsageModal.
	app.OpenSettings()
	tester.Frame()
	app.applyPluginUIHostActions(quotaMonitorPluginID, "settings:quota_settings", "", &sdui.UIResponse{
		OpenModal: "usage_quota",
	})
	tester.Frame()
	if app.ShowSettings || !app.UsageModal.Open {
		t.Fatalf("expected Settings closed and UsageModal opened via plugin OpenModal host action (settings=%v modal=%v)", app.ShowSettings, app.UsageModal.Open)
	}

	// 8. Scroll smoothness & zero-jank regression: hovering chart bars and receiving unrelated
	// overlay ticks must preserve scroll position without remounting the modal or replaying transitions.
	tester.Advance(900 * time.Millisecond)
	mainScroll := app.UsageModal.ensureMainScroll()
	mainScroll.ScrollTo(0, 120)
	tester.Frame()
	if mainScroll.MaxY() > 0 && mainScroll.Y() <= 0 {
		t.Fatalf("expected UsageModal scroll view to scroll down (Y=%v MaxY=%v)", mainScroll.Y(), mainScroll.MaxY())
	}
	scrollYBefore := mainScroll.Y()
	beforeRemakes := len(tester.Remakes())

	// Simulate hovering across multiple chart buckets + unrelated background overlay ticks.
	hoverSig := app.UsageModal.ensureHoverBucketSig()
	for i := 0; i < 6; i++ {
		app.UsageModal.HoverBucket = i
		hoverSig.Set(i)
		app.markOverlays()
		tester.Frame()
	}
	app.UsageModal.HoverBucket = -1
	hoverSig.Set(-1)
	tester.Frame()

	if mainScroll.Y() != scrollYBefore {
		t.Fatalf("expected chart hover and unrelated overlay ticks to preserve scroll Y=%v, got %v", scrollYBefore, mainScroll.Y())
	}
	if tester.Animating() {
		t.Fatalf("expected no modal transition animation replayed during chart hover or unrelated overlay ticks")
	}
	// Hovering chart bars and unrelated overlay ticks must cause ZERO remakes in usage_modal.go.
	usageRemakes := 0
	for _, r := range tester.Remakes()[beforeRemakes:] {
		if strings.Contains(r.At, "usage_modal.go") {
			usageRemakes++
		}
	}
	if usageRemakes != 0 {
		t.Fatalf("expected 0 remakes in usage_modal.go on hover/overlay ticks, got %d", usageRemakes)
	}

	// 9. Clicking non-button content inside the modal (headers, cards, text) must NOT dismiss it;
	// clicking the dimmed backdrop outside the modal MUST dismiss it cleanly.
	if err := tester.Click(app.t("usageModal.tokenBreakdown")); err != nil {
		t.Fatalf("click inside usage modal content: %v", err)
	}
	tester.Frame()
	if !app.UsageModal.Open {
		t.Fatalf("expected UsageModal to stay open when clicking content inside the modal")
	}
	if err := tester.Click(app.t("usageModal.cacheSavings")); err != nil {
		t.Fatalf("click inside usage modal cache savings: %v", err)
	}
	tester.Frame()
	if !app.UsageModal.Open {
		t.Fatalf("expected UsageModal to stay open when clicking cache savings area")
	}
	// Clicking outside the centered modal sheet on the backdrop closes it.
	tester.Press(ui.Point{X: 8, Y: 8}, 0)
	tester.Release(ui.Point{X: 8, Y: 8})
	tester.Frame()
	if app.UsageModal.Open {
		t.Fatalf("expected clicking outer backdrop to dismiss UsageModal")
	}
}

func TestUsageModalOpenFullLedgerEntry(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	defer app.Close()

	ctx := context.Background()
	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: t.TempDir(),
		Role:    plugin.RoleDesktop,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()

	if err := mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:                 quotaMonitorPluginID,
		CurrentVersion:     "1.3.0",
		Enabled:            true,
		Verified:           true,
		State:              plugin.StateRunning,
		Source:             "builtin",
		GrantedPermissions: []plugin.Permission{plugin.PermUISlot},
		Manifest: plugin.Manifest{
			ID:          quotaMonitorPluginID,
			Version:     "1.3.0",
			Runtime:     plugin.RuntimeInProcess,
			Name:        sdui.LocalizedText{"zh-Hans": "配额与成本", "en": "Quota Monitor"},
			Permissions: []plugin.Permission{plugin.PermUISlot},
			Pages: []sdui.PageDeclaration{
				{ID: "quota", Route: quotaMonitorPageRoute, Title: sdui.LocalizedText{"zh-Hans": "配额监控", "en": "Quota & Cost Center"}},
			},
		},
	}, &pluginhost.InProcessHandler{
		RenderView: func(_ context.Context, _ pluginhost.ViewRequest) (*sdui.UIResponse, error) {
			return &sdui.UIResponse{Root: &sdui.UINode{
				ID:   "quota-page-root",
				Kind: sdui.NodeColumn,
				Children: []sdui.UINode{
					{ID: "quota-page-title", Kind: sdui.NodeText, Props: map[string]any{"text": "Agent 配额与成本中心"}},
				},
			}}, nil
		},
	}); err != nil {
		t.Fatalf("register quota-monitor: %v", err)
	}
	app.Plugins = mgr
	app.RefreshPluginUI()
	app.Sync()
	tester.Frame()

	// 1. Open Usage Modal and click the Full Ledger button -> closes modal & opens quota plugin page tab.
	app.OpenUsageModal()
	tester.Frame()
	if !app.UsageModal.Open {
		t.Fatalf("expected UsageModal open")
	}
	ledgerLabel := app.t("usageModal.openFullLedger")
	if _, ok := tester.Find(ledgerLabel); !ok {
		t.Fatalf("expected full ledger button %q visible in UsageModal", ledgerLabel)
	}
	if err := tester.Click(ledgerLabel); err != nil {
		t.Fatalf("click full ledger button: %v", err)
	}
	tester.Frame()

	if app.UsageModal.Open {
		t.Fatalf("expected UsageModal closed after clicking full ledger entry")
	}
	if !app.isPluginPageActive(quotaMonitorPluginID, quotaMonitorPageRoute) {
		tab := app.activeTab()
		gotID, gotRoute := "", ""
		if tab != nil {
			gotID, gotRoute = tab.PluginID, tab.PluginRoute
		}
		t.Fatalf("expected active tab to be (%q, %q), got (%q, %q)", quotaMonitorPluginID, quotaMonitorPageRoute, gotID, gotRoute)
	}

	// Clicking the entry a second time must focus the existing tab without duplicating it.
	countBefore := len(app.focusedPane().Tabs)
	app.OpenUsageModal()
	tester.Frame()
	if err := tester.Click(ledgerLabel); err != nil {
		t.Fatalf("click full ledger button second time: %v", err)
	}
	tester.Frame()
	if got := len(app.focusedPane().Tabs); got != countBefore {
		t.Fatalf("expected existing full ledger tab reused (tabs=%d, want %d)", got, countBefore)
	}

	// 2. When the plugin is unavailable (Plugins == nil), clicking the entry falls back cleanly to Plugin Center search.
	app.Plugins = nil
	app.RefreshPluginUI()
	app.OpenUsageModal()
	tester.Frame()
	if err := tester.Click(ledgerLabel); err != nil {
		t.Fatalf("click full ledger fallback: %v", err)
	}
	tester.Frame()
	if app.UsageModal.Open {
		t.Fatalf("expected UsageModal closed in fallback path")
	}
	if !app.ShowPluginCenter {
		t.Fatalf("expected Plugin Center opened when quota-monitor plugin is unavailable")
	}
	if got := app.ensurePluginCenterState().searchSig.Get(); got != "quota" {
		t.Fatalf("expected Plugin Center search query %q, got %q", "quota", got)
	}
}

func TestUsageModalDelegatesLocalScanToQuotaMonitorRPC(t *testing.T) {
	app := NewApp()
	app.DisableLiveTerminal()
	defer app.Close()

	ctx := context.Background()
	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: t.TempDir(),
		Role:    plugin.RoleDesktop,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()

	now := time.Now().UTC()
	rpcCalls := 0
	if err := mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:                 quotaMonitorPluginID,
		CurrentVersion:     "1.3.0",
		Enabled:            true,
		Verified:           true,
		State:              plugin.StateRunning,
		Source:             "builtin",
		GrantedPermissions: []plugin.Permission{plugin.PermUISlot},
		Manifest: plugin.Manifest{
			ID:          quotaMonitorPluginID,
			Version:     "1.3.0",
			Runtime:     plugin.RuntimeInProcess,
			Name:        sdui.LocalizedText{"en": "Quota Monitor"},
			Permissions: []plugin.Permission{plugin.PermUISlot},
		},
	}, &pluginhost.InProcessHandler{
		CallRPC: func(_ context.Context, method string, _ json.RawMessage) (json.RawMessage, error) {
			if method != "usage.scan" {
				t.Fatalf("unexpected RPC method %q", method)
			}
			rpcCalls++
			return json.Marshal(map[string]any{
				"total_files": 1,
				"events": []sessionlog.UsageEvent{{
					Provider:  "codex",
					Model:     "gpt-5.3-codex",
					SessionID: "rpc-codex-1",
					Timestamp: now.Add(-30 * time.Minute),
					Input:     20000,
					Output:    5000,
					CacheRead: 80000,
					DedupKey:  "codex:rpc-1",
				}},
			})
		},
	}); err != nil {
		t.Fatalf("register quota-monitor: %v", err)
	}
	app.AttachPluginManager(mgr)
	app.refreshUsageModalLocalScan(true)

	if rpcCalls != 1 {
		t.Fatalf("expected 1 usage.scan RPC call to quota-monitor, got %d", rpcCalls)
	}
	rep := app.buildUsageModalReport(now)
	foundCodex := false
	for _, m := range rep.Models {
		if m.Model == "gpt-5.3-codex" && m.TotalTokens == 105000 && m.CostUSD > 0 {
			foundCodex = true
		}
	}
	if !foundCodex {
		t.Fatalf("expected RPC-scanned gpt-5.3-codex model in usage report, got %+v", rep.Models)
	}
}
