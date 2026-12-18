package mycodeui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mycode/internal/storage"

	"github.com/egoist/mygo/ui/editor"

	"mycode/internal/config"
)

func TestReviewAnchorRelocatesOrBecomesStale(t *testing.T) {
	file := newDiffFile("sample.go", "pkg/sample.go", "M", "before\nold\nafter", "before\nfirst\nsecond\nafter")
	selected := editor.DiffLineRange{Side: editor.DiffNew, Start: 1, End: 2}
	anchor, ok := captureReviewAnchor(file, selected)
	if !ok {
		t.Fatal("could not capture selection")
	}
	for _, tc := range []struct {
		name, content string
		start         int
		ok            bool
	}{
		{"unchanged", "before\nfirst\nsecond\nafter", 1, true},
		{"shifted", "header\nbefore\nfirst\nsecond\nafter", 2, true},
		{"changed", "before\nfixed\nsecond\nafter", 0, false},
		{"ambiguous", "before\nfirst\nsecond\nafter\nbefore\nfirst\nsecond\nafter", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			current := newDiffFile(file.Name, file.Path, "M", "before\nold\nafter", tc.content)
			r, ok := reviewLocation(anchor, current)
			if ok != tc.ok || ok && (r.Side != selected.Side || r.Start != tc.start || r.End != tc.start+1) {
				t.Fatalf("got %v, %v", r, ok)
			}
		})
	}
}

func TestReviewPromptBatchesOpenNotesWithoutStaleLocations(t *testing.T) {
	first := newDiffFile("sample.go", "pkg/sample.go", "M", "old text", "new text")
	second := newDiffFile("other.go", "pkg/other.go", "M", "remove this\ncontext", "context")
	a, _ := captureReviewAnchor(first, editor.DiffLineRange{Side: editor.DiffNew})
	b, _ := captureReviewAnchor(second, editor.DiffLineRange{Side: editor.DiffOld})
	notes := []config.SavedReviewNote{
		{Anchor: a, Text: "Explain this change"},
		{Anchor: b, Text: "Keep the guard"},
		{Anchor: a, Text: "Resolved text", Resolved: true},
	}
	files := []*DiffFile{first, second}
	prompt, stale := buildReviewPrompt("Review notes", notes, files)
	if stale != 0 || !strings.Contains(prompt, "pkg/sample.go:1 (new)") || !strings.Contains(prompt, "pkg/other.go:1 (old)") ||
		!strings.Contains(prompt, "Explain this change") || !strings.Contains(prompt, "Keep the guard") || strings.Contains(prompt, "Resolved text") {
		t.Fatalf("prompt = %q, stale = %d", prompt, stale)
	}
	if _, stale := buildReviewPrompt("Review notes", notes, files[:1]); stale != 1 {
		t.Fatalf("expected one stale note, got %d", stale)
	}
}

func TestReviewPanelBatchesAcrossFiles(t *testing.T) {
	for _, mode := range []string{"light", "dark"} {
		t.Run(mode, func(t *testing.T) {
			app, tester := newHeadlessApp(mode == "dark", "en")
			thread := app.activeThread()
			thread.Status = StatusReady
			thread.Messages = nil
			thread.Files = []*DiffFile{
				newDiffFile("sample.go", "pkg/sample.go", "M", "old\nafter", "first\nsecond\nafter"),
				newDiffFile("other.go", "pkg/other.go", "M", "remove this\ncontext", "context"),
			}
			app.ShowDiff = true
			app.ActiveFileIdx = 0
			app.Sync()
			tester.Advance(260 * time.Millisecond)
			click := func(label string) {
				t.Helper()
				if err := tester.Click(label); err != nil {
					t.Fatalf("click %q: %v", label, err)
				}
			}
			add := func(lines editor.DiffLineRange, text string) {
				t.Helper()
				app.activeDiffPanelFile().PanelDiff.SetSelectedLines(lines, true)
				click("Add comment")
				tester.Advance(260 * time.Millisecond)
				click("What should the agent change?")
				tester.Type(text)
				click("Save comment")
				tester.Advance(260 * time.Millisecond)
			}
			add(editor.DiffLineRange{Side: editor.DiffNew, Start: 0, End: 1}, "Explain the two new lines")
			click("pkg/other.go")
			add(editor.DiffLineRange{Side: editor.DiffOld}, "Keep the old guard")
			if len(thread.ReviewNotes) != 2 || len(thread.Files[1].PanelDiff.Annotations) != 1 {
				t.Fatalf("expected two saved comments and one annotation on the active file: %+v", thread.ReviewNotes)
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "mycode-review-"+mode+".png"), tester.Image())
			}
			app.activeTab().ensureComposerSig().Set("keep the draft")
			tester.Frame()
			count := len(thread.Messages)
			click("Send to agent")
			if len(thread.Messages) <= count || !strings.Contains(thread.Messages[count].Text, "pkg/sample.go:1–2 (new)") ||
				!strings.Contains(thread.Messages[count].Text, "pkg/other.go:1 (old)") || app.activeTab().ComposerInput != "keep the draft" {
				t.Fatal("batch did not reach the active conversation with both anchors and an intact composer draft")
			}
			click("Mark resolved")
			if !thread.ReviewNotes[0].Resolved || thread.ReviewNotes[1].Resolved {
				t.Fatalf("resolved the wrong comment: %+v", thread.ReviewNotes)
			}
			thread.IsDemo = false
			app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
			app.savePreferences()
			app.persistWG.Wait()
			saved, err := storage.Load(app.PrefsPath)
			if err != nil || len(saved.Threads) != 1 || len(saved.Threads[0].ReviewNotes) != 2 || !saved.Threads[0].ReviewNotes[0].Resolved {
				t.Fatalf("comments did not persist: %+v, %v", saved.Threads, err)
			}
		})
	}
}
