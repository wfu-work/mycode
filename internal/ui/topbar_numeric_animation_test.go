package mycodeui

import (
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
)

func TestTopBarDiffAndQuotaSmoothNumericTransition(t *testing.T) {
	a, tester := newHeadlessApp(true, "zh-Hans")
	defer a.Close()
	a.MotionMode = config.MotionModeFull
	a.ShowDiff = false

	th := a.activeThread()
	if th == nil {
		t.Fatal("expected active thread")
	}
	th.Workspace = WorkspaceMainRepo
	th.WorktreePath = t.TempDir()
	th.Files = nil
	a.quota.tracked = map[Provider]bool{ProviderAntigravity: true}
	a.CLIStatus = map[agent.Provider]agent.CLIStatus{agent.ProviderAntigravity: {Installed: true}}
	a.quota.entries = map[Provider]*quotaEntry{
		ProviderAntigravity: {
			reading: agent.Quota{
				Windows: []agent.QuotaWindow{{Name: "Gemini Weekly", Minutes: 10080, UsedPercent: 3}},
			},
			checkedAt: time.Now(),
		},
	}
	a.quota.topBarMetric = quotaMetricUsed
	a.quota.topBarWindows = []string{quotaPeriodWeekly}
	a.quota.topBarWindowsSet = true
	th.Provider = ProviderAntigravity
	th.ModelID = "gemini-neon"
	a.Sync()
	settleTesterSpring(tester)

	if tester.Animating() {
		t.Fatal("expected top-bar diff and quota buttons to rest with zero animation frames")
	}
	if !tester.HasText("3%") {
		t.Fatalf("expected initial quota 3%% in topbar, got texts: %v", tester.Texts())
	}

	// 1. Update diff count 0 -> 2: should animate smoothly in-place via Numeric ContentTransition.
	th.Files = []*DiffFile{
		newDiffFile("a.go", "a.go", "M", "a", "b"),
		newDiffFile("b.go", "b.go", "M", "c", "d"),
	}
	bumpSig(th.filesRev)
	tester.Frame()
	if !tester.Animating() {
		t.Fatal("expected diff count change 0 -> 2 to trigger smooth numeric transition")
	}
	settleTesterSpring(tester)
	if tester.Animating() {
		t.Fatal("expected diff count numeric transition to settle cleanly")
	}

	// 2. Update quota percent 3% -> 12%: should animate smoothly in-place without remounting.
	a.quota.entries[ProviderAntigravity] = &quotaEntry{
		reading: agent.Quota{
			Windows: []agent.QuotaWindow{{Name: "Gemini Weekly", Minutes: 10080, UsedPercent: 12}},
		},
		checkedAt: time.Now(),
	}
	a.markSettings()
	tester.Frame()
	if !tester.Animating() {
		t.Fatal("expected quota percent change 3% -> 12% to trigger smooth numeric transition")
	}
	settleTesterSpring(tester)
	if tester.Animating() {
		t.Fatal("expected quota numeric transition to settle cleanly")
	}
	if !tester.HasText("12%") {
		t.Fatalf("expected updated quota 12%% in topbar, got texts: %v", tester.Texts())
	}
}
