package mycodeui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestEditLastMessage(t *testing.T) {
	for _, locale := range []string{"en", "zh-Hans"} {
		t.Run(locale, func(t *testing.T) {
			a, tester := newHeadlessApp(locale != "en", locale)
			defer a.Close()
			th, tab := a.activeThread(), a.activeTab()
			original := &Message{ID: "prompt", IsUser: true, Text: "Check mock data", Attachments: []Attachment{{ID: "file", Name: "sample.txt", Path: "/mock/sample.txt"}}}
			th.Messages = []*Message{original, {ID: "reply", Text: "Checked."}}
			th.Status = StatusReady
			tab.ComposerInput = "unsent draft"
			tab.QuotedRefs = []string{"mock.go"}
			a.Sync()
			tester.Frame()
			if err := tester.Hover(original.Text); err != nil {
				t.Fatal(err)
			}
			shot := func(name string) {
				tester.Advance(250 * time.Millisecond)
				if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
					savePNG(t, filepath.Join(dir, "edit-"+name+"-"+locale+".png"), tester.Image())
				}
			}
			shot("hover")
			msgRect, ok := tester.Find(original.Text)
			if !ok {
				t.Fatal("user message text not found")
			}
			copyRect, ok := tester.Find(a.t("chat.copyMessage"))
			if !ok {
				t.Fatal("copy user message button not found")
			}
			editRect, ok := tester.Find(a.t("chat.editLast"))
			if !ok {
				t.Fatal("edit last message button not found")
			}
			if editRect.Y < msgRect.Y+msgRect.H || copyRect.Y < msgRect.Y+msgRect.H {
				t.Fatalf("expected user actions below bubble: msg=%+v copy=%+v edit=%+v", msgRect, copyRect, editRect)
			}
			if editRect.X+editRect.W <= msgRect.X {
				t.Fatalf("expected edit button aligned under bubble instead of left of it: msg=%+v edit=%+v", msgRect, editRect)
			}
			if err := tester.Click(a.t("chat.copyMessage")); err != nil || a.uiCtx.Clipboard().Text() != original.Text {
				t.Fatalf("copy user message: %v", err)
			}
			if err := tester.Click(a.t("chat.editLast")); err != nil {
				t.Fatal(err)
			}
			shot("composer")
			if tab.ComposerInput != original.Text || len(tab.Attachments) != 1 || len(tab.QuotedRefs) != 0 {
				t.Fatal("edit did not load the original draft")
			}
			tester.Type(" again")
			if tab.ComposerInput != "Check mock data again" {
				t.Fatalf("expected focus at end of edit, got %q", tab.ComposerInput)
			}
			tester.Key(0, ui.KeyEscape)
			if tab.ComposerInput != "unsent draft" || len(tab.QuotedRefs) != 1 || len(tab.Attachments) != 0 || th.Messages[0] != original {
				t.Fatal("cancel must restore the draft and preserve the original turn")
			}
			tester.Key(0, ui.KeyUp)
			if tab.ComposerInput != "unsent draft" {
				t.Fatal("up replaced an existing draft")
			}
		})
	}
}

func TestEditLastMessageSession(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	defer a.Close()
	runner := &featureCaptureRunner{}
	a.Runner = runner
	th, tab := a.activeThread(), a.activeTab()
	th.IsDemo, th.Workspace, th.Status = false, WorkspaceQuick, StatusReady
	th.WorktreePath = ""
	th.SessionID, th.ForkPending, th.cacheGeneration = "old-session", true, "old-generation"
	th.Messages = []*Message{
		{ID: "u1", IsUser: true, Text: "Earlier request"}, {ID: "a1", Text: "Earlier result"},
		{ID: "u2", IsUser: true, Text: "Obsolete request", Attachments: []Attachment{{ID: "file", Name: "sample.txt", Path: "/mock/sample.txt"}}},
		{ID: "a2", Text: "Obsolete result"},
	}
	a.Sync()
	tester.Frame()
	if err := tester.Click(a.t("chat.composerPlaceholder")); err != nil {
		t.Fatal(err)
	}
	tester.Key(0, ui.KeyUp)
	if tab.ComposerInput != "Obsolete request" || th.SessionID != "old-session" || len(th.Messages) != 4 {
		t.Fatalf("unexpected recall %q", tab.ComposerInput)
	}
	tester.Key(ui.Cmd, ui.KeyA)
	tester.Type("Revised request")
	tester.Key(0, ui.KeyEnter)
	frameUntil(t, tester, "edited turn", func() bool { return th.RunHandle == nil })
	if len(runner.reqs) != 1 || len(th.Messages) != 4 || th.Messages[2].Text != "Revised request" || th.Messages[3].Text != "Done." {
		t.Fatalf("edit must replace only the final turn, requests=%d messages=%d draft=%q", len(runner.reqs), len(th.Messages), tab.ComposerInput)
	}
	req := runner.reqs[0]
	if req.SessionID != "" || req.ForkSession || req.SessionCacheGeneration == "old-generation" || req.SessionCacheGeneration == "" ||
		strings.Contains(req.Prompt, "Obsolete") || !strings.Contains(req.Prompt, "Earlier request") || !strings.Contains(req.Prompt, "Earlier result") ||
		!strings.Contains(req.Prompt, "Revised request") || len(req.Files) != 1 || req.Files[0] != "/mock/sample.txt" {
		t.Fatalf("unexpected edit request %+v", req)
	}
	tab.ComposerInput = "Follow up"
	a.sendMessageInTab(a.focusedPane(), tab)
	<-th.RunHandle.Done()
	tester.Frame()
	if len(runner.reqs) != 2 || runner.reqs[1].SessionID != "sess-captured-1" || runner.reqs[1].Prompt != "Follow up" {
		t.Fatal("follow-up did not resume the new session")
	}
}

func TestEditLastMessageGuards(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	defer a.Close()
	th, tab := a.activeThread(), a.activeTab()
	latest := &Message{ID: "u2", IsUser: true, Attachments: []Attachment{{ID: "a", Path: "/mock/a.txt", Name: "a.txt"}}}
	th.Messages = []*Message{{ID: "u1", IsUser: true, Text: "Earlier"}, latest, {ID: "a2", Text: "Result"}}
	th.Status = StatusRunning
	a.Sync()
	tester.Frame()
	if err := tester.Click(a.t("chat.composerPlaceholder")); err != nil {
		t.Fatal(err)
	}
	up := func() {
		t.Helper()
		tester.Key(0, ui.KeyUp)
		if tab.edit != nil || tab.ComposerInput != "" {
			t.Fatal("unexpected edit while busy or drafting")
		}
	}
	up()
	th.Status = StatusReady
	th.Queue = []QueuedMessage{{Text: "Pending"}}
	up()
	th.Queue = nil
	tab.QuotedRefs = []string{"file.go"}
	up()
	tab.QuotedRefs = nil
	tester.Key(0, ui.KeyUp)
	if tab.edit == nil || tab.ComposerInput != "" || len(tab.Attachments) != 1 {
		t.Fatal("expected attachment-only last prompt")
	}
	tester.Type("Revised")
	th.Messages = append(th.Messages, &Message{ID: "a3", Text: "Later event"})
	tester.Key(0, ui.KeyEnter)
	if tab.ComposerInput != "Revised" || len(th.Messages) != 4 || th.Messages[3].ID != "a3" || th.Messages[1] != latest {
		t.Fatal("stale edit removed new activity")
	}
}

func TestEditLastMessageContext(t *testing.T) {
	for _, tc := range []struct{ name, text string }{
		{"after switch", "Replacement"},
		{"slash command", "/demo new arguments"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, tester := newHeadlessApp(false, "en")
			defer a.Close()
			runner := &featureCaptureRunner{}
			a.Runner = runner
			th, tab, pane := a.activeThread(), a.activeTab(), a.focusedPane()
			th.IsDemo, th.Workspace, th.Status = false, WorkspaceQuick, StatusReady
			th.WorktreePath = ""
			th.Messages = []*Message{
				{ID: "u1", IsUser: true, Text: "Other agent history"},
				{ID: "u2", IsUser: true, Text: "Current agent goal", HandoffFrom: ProviderCodex, HandoffTo: th.Provider},
				{ID: "u3", IsUser: true, Text: "Old request"},
			}
			tab.ComposerInput = "Preserved draft"
			if !a.beginMessageEdit(pane, tab, th, th.Messages[2]) {
				t.Fatal("could not edit last message")
			}
			tab.ComposerInput = tc.text
			a.sendMessageInTab(pane, tab)
			<-th.RunHandle.Done()
			tester.Frame()
			if len(runner.reqs) != 1 {
				t.Fatal("expected one edited request")
			}
			prompt := runner.reqs[0].Prompt
			if strings.HasPrefix(tc.text, "/") {
				if prompt != tc.text {
					t.Fatal("edited command must stay at the start of the request")
				}
			} else if strings.Contains(prompt, "Other agent history") || !strings.Contains(prompt, "Current agent goal") {
				t.Fatal("edit crossed a provider boundary or lost the current goal")
			}
			if tab.edit != nil || tab.ComposerInput != "Preserved draft" || th.Messages[2].HandoffFrom != "" {
				t.Fatal("edit leaked into the draft or added an extra switch")
			}
		})
	}
}

func TestEditLastMessageSplit(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	defer a.Close()
	th, left := a.activeThread(), a.activeTab()
	th.Status = StatusReady
	th.Messages = []*Message{{ID: "u", IsUser: true, Text: strings.Repeat("Test a longer synthetic request. ", 4)}, {ID: "a", Text: "Example result"}}
	a.Sync()
	tester.Frame()
	if err := tester.Click(a.t("tab.splitChatLabel")); err != nil {
		t.Fatal(err)
	}
	right := a.activeTab()
	if err := tester.Click(a.t("chat.editLast")); err != nil {
		t.Fatal(err)
	}
	if a.activeTab() != left || left.edit == nil || right.edit != nil {
		t.Fatal("edit must belong to the clicked pane")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "edit-split.png"), tester.Image())
	}
	if err := tester.Click(a.t("rename.cancel")); err != nil || left.edit != nil || left.ComposerInput != "" {
		t.Fatalf("cancel in split: %v", err)
	}
}
