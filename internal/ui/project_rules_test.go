package mycodeui

import (
	"bytes"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"mycode/internal/core"

	"github.com/egoist/mygo/ui"
)

type crossDraftHost struct {
	core.WorkspaceBackend
	root, repo string
}

func (h crossDraftHost) ThreadByID(id string) (core.Thread, error) {
	return core.Thread{ID: id, Provider: "codex", RepoID: h.repo, WorktreePath: h.root, ProfilePath: h.root + "/prefs"}, nil
}

func (h crossDraftHost) Snapshot() core.Snapshot {
	return core.Snapshot{Repos: []core.Repo{{ID: h.repo, Path: h.root}}, Agents: []core.AgentInfo{
		{ID: "codex", Enabled: true, Installed: true}, {ID: "claude", Enabled: true, Installed: true},
	}}
}

func TestRuleDialogAndDeliveryDraft(t *testing.T) {
	for _, locale := range []string{"zh-Hans", "en"} {
		t.Run(locale, func(t *testing.T) {
			a := NewApp()
			a.DisableLiveTerminal()
			defer a.Close()
			a.LocaleOverride = locale
			a.ThemeMode = 1
			if locale == "zh-Hans" {
				a.ThemeMode = 2
			}
			th := a.activeThread()
			th.Status = StatusReady
			tester := ui.NewTester(a.View, 1320, 840)
			tester.SetLocale(locale)
			frame := func(name string) {
				t.Helper()
				tester.Advance(300 * time.Millisecond)
				if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
					savePNG(t, filepath.Join(dir, name+"-"+locale+".png"), tester.Image())
				}
			}
			goal, rule := "Improve offline support for Android", "Prefer the Huawei phone for Android device testing."
			if locale == "zh-Hans" {
				goal = "优化 Android 离线发送体验"
				rule = "Android 真机测试优先使用华为手机。"
			}
			f := &a.rulesDialog
			f.goal, f.check, f.target = ui.NewSignal(goal), ui.NewSignal("go test ./..."), ui.NewSignal("")
			f.tab = a.activeTab()
			f.query, f.thread = goal, th.ID
			candidate := "Always test offline operation before release."
			if locale == "zh-Hans" {
				candidate = "每次发版前都要验证离线模式。"
			}
			f.cross = ui.NewSignal(true)
			f.current = core.RulePage{CanCross: true, Planner: "codex", Suggestions: []core.ProjectRule{{Scope: "project", Text: candidate, SourceMessage: "msg-3"}}, Project: "mycode", CanPlan: true, Rules: []core.ProjectRule{
				{ID: "one", Matched: true, Text: rule, Scope: "project", Keywords: "Android", SourceThread: "th-1", SourceMessage: "msg-1"},
				{ID: "two", Text: "CGO_ENABLED=0", Scope: "project", Keywords: "Go", Expired: true},
			}}
			f.selected = map[string]*ui.Signal[bool]{"one": ui.NewSignal(true)}
			f.open.Set(true)
			a.markOverlays()
			frame("project-rules")
			if _, ok := tester.Find(a.t("rules.draft")); !ok {
				t.Fatal("no proposal button")
			}
			if err := tester.Click(a.t("rules.adopt")); err != nil {
				t.Fatal(err)
			}
			if f.text.Peek() != candidate {
				t.Fatal("candidate text missing")
			}
			f.text.Set(candidate)
			f.keys.Set("Android")
			frame("rule-editor")
			if !f.editing || f.source != "msg-3" || f.editID != "" {
				t.Fatal("missing editor")
			}
			if err := tester.Click(a.t("rules.cancel")); err != nil {
				t.Fatal(err)
			}
			f.open.Set(false)
			a.openWorkflowPanel()
			w := &a.workflows
			spec, err := core.DeliveryDraft(th.RepoID, "codex", goal, "go test ./...", locale == "zh-Hans")
			if err != nil {
				t.Fatal(err)
			}
			draft := draftFromWorkflow(spec)
			restored := draft.data().draft()
			actual, _, why := a.workflowSpecFromDraft(restored, false)
			if why != "" || !reflect.DeepEqual(actual, spec) {
				t.Fatalf("lost fields in editor: %s %+v", why, actual)
			}
			a.replaceWorkflowDraft(restored)
			w.choose("verify")
			frame("delivery-draft")
			restored.nodes[2].unlink("implement")
			if restored.nodes[2].codeFrom.Peek() != "" {
				t.Fatal("orphaned code input")
			}
			host := crossDraftHost{root: t.TempDir(), repo: th.RepoID}
			page, err := core.ProjectRules(t.Context(), host, th.ID, core.RuleCommand{})
			if err != nil || !page.CanCross {
				t.Fatal(page, err)
			}
			result, err := core.ProjectRules(t.Context(), host, th.ID, core.RuleCommand{Action: "draft", Revision: page.Revision, Query: goal, Check: "go test ./...", CrossReview: true, Chinese: locale == "zh-Hans"})
			if err != nil || result.Draft == nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "cross.json")
			if err := writeWorkflowFile(path, draftFromWorkflow(*result.Draft).data(), workflowJSONLimit); err != nil {
				t.Fatal(err)
			}
			var loaded workflowDraftData
			if err := readWorkflowFile(path, &loaded, workflowJSONLimit); err != nil || !loaded.validGraph() {
				t.Fatal("reload failed", err)
			}
			rebuilt := loaded.draft()
			actual, _, why = a.workflowSpecFromDraft(rebuilt, false)
			// An absent dependency list round-trips through disk as an empty array.
			// Compare the canonical workflow document used for submission.
			got, err := json.Marshal(actual)
			if err != nil {
				t.Fatal(err)
			}
			expected, err := json.Marshal(result.Draft)
			if err != nil {
				t.Fatal(err)
			}
			if why != "" || !bytes.Equal(got, expected) {
				t.Fatalf("lost review metadata on reload %s %+v", why, actual)
			}
			a.replaceWorkflowDraft(rebuilt)
			w.choose("repair")
			frame("cross-review")
		})
	}
}
