package mycodeui

import (
	"strings"
	"testing"
	"time"

	"mycode/internal/config"
	"mycode/internal/storage"
)

func TestWorkspaceLoadClose(t *testing.T) {
	for _, mode := range []string{"startup", "deferred"} {
		t.Run(mode, func(t *testing.T) {
			a, seed := newDeepTestApp(t)
			path := a.PrefsPath
			rows := buildSavedMessages(seed)
			original := "before\n\n::browser-complete{title=\"Checked sample\"}\n\nafter"
			rows[1].Text = original
			detail := strings.Repeat("历史输出", 12000)
			exit := 1
			rows[3].Tools = []config.SavedToolItem{{ID: "tool-700", Kind: "command", Detail: detail, ExitCode: &exit, Images: []string{"before.png"}}}
			rows[5].Usage = &config.SavedUsage{TotalTokens: 9}
			rows[7].ReasoningSteps = []string{"original"}
			rows[9].Approvals = []config.SavedApproval{{ToolID: "tool-700", Headline: "approval", Decision: "approved"}}
			rows[11].ChangedFiles = []config.SavedChangedFile{{Path: "a", Added: 4}}
			rows[511].Queue = []config.SavedQueuedPrompt{{ID: "draft-701", Text: "draft", QuotedFiles: []string{"quoted"}}}
			p := config.DefaultPreferences()
			p.StartupBehavior = 0
			p.Threads = []config.SavedThread{
				{ID: seed.ID, Workspace: "quick", Provider: "codex", Messages: rows},
				{ID: "other", Workspace: "quick", Provider: "claude"},
			}
			p.ChatLayout = &config.SavedPane{Tabs: []config.SavedTab{{ThreadID: seed.ID}, {ThreadID: "other"}}, Focused: true}
			if mode == "deferred" {
				p.ChatLayout.ActiveTab = 1
			}
			if err := storage.SaveSettings(path, p); err != nil {
				t.Fatal(err)
			}
			p, err := storage.LoadStartup(path)
			if err != nil {
				t.Fatal(err)
			}
			a.ApplyPreferences(path, p)
			th := a.threadByID(seed.ID)
			if th == nil || len(th.Queue) != 1 || !th.Queue[0].paused {
				t.Fatal("draft was not restored behind the send gate")
			}
			if mode == "deferred" {
				if th.history == nil || len(th.Messages) != 8 {
					t.Fatal("not deferred")
				}
				prefix, err := readHistory(t.Context(), path, th.ID, th.history.Count)
				if err != nil {
					t.Fatal(err)
				}
				// Commit a tail edit after the read but before the UI callback.
				last := th.Messages[7]
				last.Text = "committed"
				a.saveReply(th, last)
				th.Messages[0].Text = "changed while loading"
				a.prependHistory(th, prefix)
				if len(th.Messages) != 512 || th.Messages[511] != last {
					t.Fatal("lost the live tail")
				}
			}
			if len(th.Messages) != 512 || th.history != nil || th.Messages[1].Tools == nil || th.Messages[1].Tools.Items[0].Label != "Checked sample" || th.Messages[3].Tools.ID == "" || th.Messages[7].Reasoning.ID == "" || th.Messages[9].Approvals[0].ID == "" {
				t.Fatal("lost history, migrated directive or presentation IDs")
			}
			base := a.workspaceWriter.saved[th.ID]
			if base.start != 0 || len(base.rows) != 512 {
				t.Fatal("incomplete checkpoint baseline")
			}
			var digest rowDigester
			canonical := buildSavedMessages(th)
			for i := range canonical {
				wantMatch := mode != "deferred" || i != 504
				if digest.matches(base.rows[i], &canonical[i]) != wantMatch {
					t.Fatalf("incorrect baseline at %d", i)
				}
			}
			// Leave no dirty hints. Exercise scalar, tool, rich and queued state.
			tool := th.Messages[3].Tools.Items[0]
			*tool.ExitCode = 0
			tool.Images[0] = "changed.png"
			th.Messages[5].Usage.TotalTokens = 13
			th.Messages[7].Reasoning.Steps[0] = "changed"
			th.Messages[9].Approvals[0].State = ApprovalDenied
			th.Messages[11].InlineDiff.Files[0].Added = 8
			th.Messages[13].execution.Model = "updated"
			th.Messages[13].finishedAt = time.Unix(100, 1)
			th.Messages[15].Text = "early"
			th.Queue[0].QuotedRefs[0] = "new"
			a.Close()
			checkWorkspaceSaved(t, path, func(saved config.Preferences) {
				got := saved.Threads[0].Messages
				if len(got) != 512 || got[1].Text != original || len(got[1].Tools) != 0 ||
					got[3].Tools[0].Detail != detail || *got[3].Tools[0].ExitCode != 0 || got[3].Tools[0].Images[0] != "changed.png" ||
					got[5].Usage.TotalTokens != 13 || got[7].ReasoningSteps[0] != "changed" || got[9].Approvals[0].Decision != "denied" ||
					got[11].ChangedFiles[0].Added != 8 || got[13].Execution.Model != "updated" || !got[13].FinishedAt.Equal(time.Unix(100, 1)) ||
					got[15].Text != "early" || got[511].Queue[0].QuotedFiles[0] != "new" {
					t.Fatal("close lost a silent change or rewrote unedited original data")
				}
				if mode == "deferred" && (got[504].Text != "changed while loading" || got[511].Text != "committed") {
					t.Fatal("tail edits lost across import")
				}
			})
		})
	}
}

func TestWorkspaceLoadDetachedProjection(t *testing.T) {
	a, seed := newDeepTestApp(t)
	p := config.DefaultPreferences()
	p.Threads = []config.SavedThread{{ID: seed.ID, Provider: "claude", Workspace: "quick", Goal: &config.SavedGoal{Objective: "initial"}, Messages: []config.SavedMessage{
		{ID: "msg-1", Usage: &config.SavedUsage{TotalTokens: 5}, CreatedPR: &config.SavedPRBadge{Number: "1"}, BackgroundRun: &config.SavedAgentRun{ID: "run", Request: []byte(`{"n":1}`)}},
	}}}
	a.ApplyPreferences(a.PrefsPath, p)
	defer a.Close()
	th := a.threadByID(seed.ID)
	th.goal.Objective = "changed"
	m := th.Messages[0]
	m.Usage.TotalTokens++
	m.CreatedPR.Number = "2"
	m.backgroundRun.Request[5] = '2'
	_, threads, msgs := a.ensureEngine().ExportWorkspace()
	got := msgs[seed.ID][0]
	if threads[0].Goal.Objective != "initial" || got.Usage.TotalTokens != 5 || got.CreatedPR.Number != "1" || string(got.BackgroundRun.Request) != `{"n":1}` {
		t.Fatal("UI edits aliased the restored engine snapshot")
	}
}
