package mycodeui

import (
	"path/filepath"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/storage"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func TestQuietHoursParsingAndWindow(t *testing.T) {
	at := func(h, m int) time.Time {
		return time.Date(2026, 12, 14, h, m, 0, 0, time.Local)
	}
	// Overnight window: 22:00 -> 08:00
	if !isInQuietHours(at(22, 0), "22:00", "08:00") {
		t.Fatalf("expected 22:00 inside overnight quiet window")
	}
	if !isInQuietHours(at(2, 30), "22:00", "08:00") {
		t.Fatalf("expected 02:30 inside overnight quiet window")
	}
	if isInQuietHours(at(8, 0), "22:00", "08:00") {
		t.Fatalf("expected 08:00 outside overnight quiet window")
	}
	if isInQuietHours(at(14, 0), "22:00", "08:00") {
		t.Fatalf("expected 14:00 outside overnight quiet window")
	}
	// Daytime window: 12:00 -> 13:30
	if !isInQuietHours(at(12, 45), "12:00", "13:30") {
		t.Fatalf("expected 12:45 inside daytime quiet window")
	}
	if isInQuietHours(at(14, 0), "12:00", "13:30") {
		t.Fatalf("expected 14:00 outside daytime quiet window")
	}
	if _, ok := parseQuietClock("25:99"); ok {
		t.Fatalf("expected invalid clock rejected")
	}
}

func TestMessageNotificationsPageDockBadgeAndDelivery(t *testing.T) {
	for _, tc := range []struct {
		name      string
		locale    string
		themeMode int
	}{
		{"dark-zh", "zh-Hans", 2},
		{"light-en", "en", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prefsPath := filepath.Join(t.TempDir(), "mycode", "preferences.json")
			app := NewApp()
			app.DisableLiveTerminal()
			app.ApplyPreferences(prefsPath, config.Preferences{
				Onboarded:      true,
				Locale:         tc.locale,
				ThemeMode:      tc.themeMode,
				NotifyApproval: true,
				NotifyComplete: true,
			})
			defer app.Close()

			var (
				badges  []string
				bounces []bool
				sent    []mygo.NotificationOptions
			)
			app.setDockBadgeFunc = func(text string) { badges = append(badges, text) }
			app.dockBounceFunc = func(critical bool) { bounces = append(bounces, critical) }
			app.notifyFunc = func(opts mygo.NotificationOptions) { sent = append(sent, opts) }

			// Seed 2 unread threads and 1 separate waiting thread.
			app.Threads = []*Thread{
				{ID: "th-u1", Title: "Build API", Status: StatusReady, Unread: true},
				{ID: "th-u2", Title: "Fix CSS", Status: StatusReady, Unread: true},
				{ID: "th-w1", Title: "Deploy DB", Status: StatusWaiting, Unread: false},
			}
			app.syncDockBadge()
			if got := badges[len(badges)-1]; got != "2" {
				t.Fatalf("expected initial unread Dock badge \"2\", got %q", got)
			}

			app.ShowSettings = true
			app.SettingsSection = settingsSecGeneral
			tester := ui.NewTester(app.View, 1280, 1600)

			// 1. Navigate to Messages & Notifications under Preferences.
			if err := tester.Click(app.t("settings.nav.messageNotifications")); err != nil {
				t.Fatalf("click Notifications nav item: %v", err)
			}
			if app.SettingsSection != settingsSecMsgNotify {
				t.Fatalf("expected SettingsSection=%d, got %d", settingsSecMsgNotify, app.SettingsSection)
			}
			for _, want := range []string{
				app.t("settings.msgNotify.groupDock"),
				app.t("settings.msgNotify.groupEvents"),
				app.t("settings.msgNotify.groupStyle"),
				app.t("settings.msgNotify.groupQuietTest"),
			} {
				if !tester.HasText(want) {
					t.Fatalf("missing section %q among %q", want, tester.Texts())
				}
			}

			// 2. Switch Dock badge scopes -> updates OS Dock badge live.
			if err := tester.Click(app.t("settings.msgNotify.scopeWaiting")); err != nil {
				t.Fatalf("select waiting scope: %v", err)
			}
			if got := badges[len(badges)-1]; got != "1" {
				t.Fatalf("expected waiting-only badge \"1\", got %q", got)
			}
			if err := tester.Click(app.t("settings.msgNotify.scopeAll")); err != nil {
				t.Fatalf("select all pending scope: %v", err)
			}
			if got := badges[len(badges)-1]; got != "3" {
				t.Fatalf("expected combined pending badge \"3\", got %q", got)
			}

			// Toggle Dock badge off -> clears badge immediately, then re-enable.
			if err := tester.Click(app.t("settings.msgNotify.dockBadge")); err != nil {
				t.Fatalf("disable Dock badge: %v", err)
			}
			if got := badges[len(badges)-1]; got != "" {
				t.Fatalf("expected empty Dock badge when disabled, got %q", got)
			}
			if err := tester.Click(app.t("settings.msgNotify.dockBadge")); err != nil {
				t.Fatalf("re-enable Dock badge: %v", err)
			}
			if got := badges[len(badges)-1]; got != "3" {
				t.Fatalf("expected Dock badge restored to \"3\", got %q", got)
			}

			// 3. Toggle Dock bounce, Background-only, Sound off, Passive style, Hide preview.
			if err := tester.Click(app.t("settings.msgNotify.dockBounce")); err != nil {
				t.Fatalf("enable dock bounce: %v", err)
			}
			if err := tester.Click(app.t("settings.msgNotify.onlyBackground")); err != nil {
				t.Fatalf("enable only-background: %v", err)
			}
			if err := tester.Click(app.t("settings.msgNotify.sound")); err != nil {
				t.Fatalf("disable notification sound: %v", err)
			}
			if err := tester.Click(app.t("settings.msgNotify.stylePassive")); err != nil {
				t.Fatalf("select passive delivery: %v", err)
			}
			if err := tester.Click(app.t("settings.msgNotify.hidePreview")); err != nil {
				t.Fatalf("enable hide preview: %v", err)
			}

			// Active window suppresses notification when NotifyOnlyBackground == true.
			active := true
			app.windowActiveOverride = &active
			app.notifyThreadCompleted(app.Threads[0], &Message{Text: "Sensitive secret output"})
			if len(sent) != 0 {
				t.Fatalf("expected foreground window suppressed notification, got %d", len(sent))
			}

			// Inactive window delivers silent, passive, privacy-masked notification + Dock bounce.
			active = false
			app.notifyThreadCompleted(app.Threads[0], &Message{Text: "Sensitive secret output"})
			if len(sent) != 1 {
				t.Fatalf("expected 1 background notification, got %d", len(sent))
			}
			gotNoti := sent[0]
			if !gotNoti.Silent || gotNoti.Level != mygo.NotificationPassive || gotNoti.Body != app.t("notify.hiddenPreviewBody") {
				t.Fatalf("unexpected notification options: %+v", gotNoti)
			}
			if len(bounces) != 1 || bounces[0] {
				t.Fatalf("expected informational dock bounce, got %v", bounces)
			}

			// 4. Quiet hours suppress regular alerts during schedule, while Send Test still fires.
			if err := tester.Click(app.t("settings.msgNotify.quietHours")); err != nil {
				t.Fatalf("enable quiet hours: %v", err)
			}
			if err := app.SetNotifyQuietWindow("22:00", "08:00"); err != nil {
				t.Fatalf("set quiet window: %v", err)
			}
			tester.Frame()
			app.notifyNowFunc = func() time.Time {
				return time.Date(2026, 12, 14, 23, 30, 0, 0, time.Local)
			}
			app.notifyThreadCompleted(app.Threads[0], &Message{Text: "Night job done"})
			if len(sent) != 1 {
				t.Fatalf("expected quiet hours to suppress regular completion alert, got %d", len(sent))
			}

			if err := tester.Click(app.t("settings.msgNotify.sendTest")); err != nil {
				t.Fatalf("click Send test: %v", err)
			}
			if len(sent) != 2 || sent[1].Title != app.t("notify.testTitle") {
				t.Fatalf("expected test notification delivered during quiet hours, got %+v", sent)
			}

			// 5. Mark all read clears unread badge.
			if err := tester.Click(app.t("settings.msgNotify.markAllRead")); err != nil {
				t.Fatalf("click Mark all read: %v", err)
			}
			if u, _, _ := app.dockBadgeCounts(); u != 0 {
				t.Fatalf("expected 0 unread after mark all read, got %d", u)
			}
			// Scope is still All pending, so only the 1 waiting thread remains on badge.
			if got := badges[len(badges)-1]; got != "1" {
				t.Fatalf("expected badge \"1\" (waiting only) after mark all read, got %q", got)
			}

			// 6. Independent NotifyError setting controls TurnFailed even when NotifyComplete is off.
			app.NotifyQuietEnabled = false
			app.SetNotifyComplete(false)
			app.SetNotifyError(true)
			failMsg := &Message{ID: "m-fail", ThinkingLive: true}
			failTh := &Thread{ID: "th-fail", Title: "Failing job", Status: StatusRunning, Messages: []*Message{failMsg}}
			app.applyAgentEvent(failTh, failMsg, agent.Event{Kind: agent.EventError, Err: "boom"}, nil, false)
			app.applyAgentEvent(failTh, failMsg, agent.Event{Kind: agent.EventDone, Outcome: agent.TurnFailed}, nil, false)
			if len(sent) != 3 {
				t.Fatalf("expected failure notification delivered when NotifyError=true and NotifyComplete=false, got %d", len(sent))
			}
			if !bounces[len(bounces)-1] {
				t.Fatalf("expected critical dock bounce on failure, got %v", bounces)
			}
			app.SetNotifyError(false)
			failMsg2 := &Message{ID: "m-fail-2", ThinkingLive: true}
			app.applyAgentEvent(failTh, failMsg2, agent.Event{Kind: agent.EventError, Err: "boom2"}, nil, false)
			app.applyAgentEvent(failTh, failMsg2, agent.Event{Kind: agent.EventDone, Outcome: agent.TurnFailed}, nil, false)
			if len(sent) != 3 {
				t.Fatalf("expected failure notification suppressed when NotifyError=false, got %d", len(sent))
			}
			app.SetNotifyError(true)

			// 7. Verify all new preferences persisted cleanly across reload.
			loaded, err := storage.Load(prefsPath)
			if err != nil {
				t.Fatalf("load prefs: %v", err)
			}
			if !loaded.DockBadgeOn() || loaded.DockBadgeScope != 2 || !loaded.DockBounce ||
				!loaded.NotifyOnlyBackground || loaded.NotifySoundOn() || loaded.NotifyLevel != 1 ||
				!loaded.NotifyHidePreview || loaded.NotifyComplete || !loaded.NotifyErrorOn() {
				t.Fatalf("unexpected persisted notification prefs: %+v", loaded)
			}
		})
	}
}
