package mycodeui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"mycode/internal/git"

	"github.com/egoist/mygo/ui"
)

func TestLargeDiffListsOnlyMountVisibleRows(t *testing.T) {
	for _, inline := range []bool{false, true} {
		for _, dark := range []bool{false, true} {
			a, tester := newHeadlessApp(dark, "en")
			th := a.activeThread()
			th.Files = nil
			for i := range 300 {
				name := fmt.Sprintf("example-%03d.go", i)
				th.Files = append(th.Files, newDiffFile(name, name, "M", "one", "two"))
			}
			th.Messages = nil
			if inline {
				th.Messages = []*Message{{ID: "changes", InlineDiff: &InlineDiffBlock{Files: th.Files}}}
			}
			a.ShowDiff = !inline
			a.Sync()
			tester.Advance(400 * time.Millisecond)
			first, ok := tester.Find("example-000.go")
			if !ok {
				t.Fatalf("missing first row, inline=%v", inline)
			}
			if _, mounted := tester.Find("example-150.go"); mounted {
				t.Errorf("off-screen row mounted, inline=%v", inline)
			}
			tester.Scroll(ui.Point{X: first.X + 5, Y: first.Y + 5}, 0, 30000)
			tester.Frame()
			if err := tester.Click("example-299.go"); err != nil {
				t.Fatalf("cannot select last row, inline=%v: %v", inline, err)
			}
			if !a.ShowDiff || a.ActiveFileIdx != 299 {
				t.Fatalf("wrong selection: %d", a.ActiveFileIdx)
			}
			tester.Advance(400 * time.Millisecond)
			if err := tester.Click("example-298.go"); err != nil {
				t.Fatalf("lost position on selection, inline=%v: %v", inline, err)
			}
			if a.ActiveFileIdx != 298 {
				t.Fatalf("wrong second selection: %d", a.ActiveFileIdx)
			}
		}
	}
}

func TestDiffCountsMatchViewer(t *testing.T) {
	for _, tc := range [][2]string{{"", "alpha\n"}, {"beta\r\n", ""}, {"one\ntwo", "one\ntwo\n"}, {"one\r\ntwo\r\n", "one\nthree\n"}, {"a\nb\nc\n", "c\nb\na\n"}} {
		file := newDiffFile("sample.txt", "sample.txt", "M", tc[0], tc[1])
		if added, deleted := file.PanelDiff.Stats(); added != file.Added || deleted != file.Deleted {
			t.Fatalf("summary +%d -%d differs from viewer +%d -%d for %q", file.Added, file.Deleted, added, deleted, tc)
		}
	}
}

func TestTurnSnapshotRestoresCompressedFilesOnDemand(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	th := a.activeThread()
	th.Files = nil
	old := strings.Repeat("original line\n", 2000)
	changes := []git.FileChange{
		{Name: "first.go", Path: "first.go", ChangeKind: "M", OldContent: old, NewContent: old + "first"},
		{Name: "second.go", Path: "second.go", ChangeKind: "M", OldContent: old, NewContent: "second\n" + old},
	}
	block := snapshotChanges(changes, buildDiffFiles(changes))
	msg := &Message{ID: "turn", InlineDiff: block}
	th.Messages = []*Message{msg}
	a.Sync()
	tester.Frame()
	for i, ch := range changes {
		saved := block.Files[i]
		if saved.PanelDiff != nil || saved.snapshot.Size() >= len(old) {
			t.Fatal("snapshot retained full text or editor")
		}
		if !a.openToolFileDiff(a.focusedPane(), th, msg, &toolFileRef{RelPath: ch.Path}) {
			t.Fatal("failed to open snapshot")
		}
		a.diffRefreshWG.Wait()
		tester.Frame()
		f := a.activePreviewFile()
		if f == nil || f.PanelDiff.Old.String() != ch.OldContent || f.PanelDiff.New.String() != ch.NewContent || len(th.Files) != 0 {
			t.Fatal("snapshot lost content or modified the working tree list")
		}
	}
}

func TestTurnSummaryKeepsCountsAcrossLaterEdits(t *testing.T) {
	a, _ := newHeadlessApp(false, "en")
	th := a.activeThread()
	turn := git.FileChange{Name: "sample.txt", Path: "sample.txt", ChangeKind: "M", OldContent: "base\n", NewContent: "base\nfirst\nsecond\n"}
	th.Files = []*DiffFile{newDiffFile(turn.Name, turn.Path, "M", "base\nfirst\n", turn.NewContent)}
	block := snapshotChanges([]git.FileChange{turn}, th.Files)
	th.Messages = []*Message{{ID: "turn", InlineDiff: block}}
	if block.Files[0].Added != 2 {
		t.Errorf("turn includes both committed and pending additions, got +%d", block.Files[0].Added)
	}
	before := threadMessagesFingerprint(th)
	th.Files = []*DiffFile{newDiffFile(turn.Name, turn.Path, "D", turn.NewContent, "")}
	if before != threadMessagesFingerprint(th) {
		t.Error("later edits changed the saved turn fingerprint")
	}
	if f := buildSavedMessages(th)[0].ChangedFiles[0]; f.ChangeKind != "M" || f.Added != 2 || f.Deleted != 0 {
		t.Fatalf("saved turn contains later edits: %+v", f)
	}
}

func TestTurnPreviewSupersededBeforeFrame(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	th := a.activeThread()
	a.ShowDiff = true
	tester.Frame()
	files := snapshotChanges([]git.FileChange{
		{Name: "first.txt", Path: "first.txt", NewContent: "first"},
		{Name: "second.txt", Path: "second.txt", NewContent: "second"},
	}, nil).Files
	a.openTurnDiff(th, files[0])
	a.openTurnDiff(th, files[1])
	if a.activePreviewFile() != nil {
		t.Error("snapshot decoded synchronously on the UI thread")
	}
	a.diffRefreshWG.Wait()
	tester.Frame()
	if got := a.activePreviewFile(); got == nil || got.Path != "second.txt" {
		t.Fatal("most recent preview did not win")
	}
	a.openTurnDiff(th, files[0])
	a.toggleDiffPanel()
	a.diffRefreshWG.Wait()
	tester.Frame()
	if a.activePreviewFile() != nil || a.ShowDiff {
		t.Fatal("preview reappeared after dismissal")
	}
}

func TestDiffPanelHeaderMatchesTopBarFileCount(t *testing.T) {
	a, tester := newHeadlessApp(false, "zh-Hans")
	th := a.activeThread()
	th.Files = []*DiffFile{
		newDiffFile("alpha.go", "alpha.go", "M", "old1\n", "new1\nnew2\n"),
		newDiffFile("beta.go", "beta.go", "A", "", "line1\nline2\nline3\n"),
		newDiffFile("gamma.go", "gamma.go", "D", "gone1\ngone2\n", ""),
	}
	a.ShowDiff = true
	a.Sync()
	tester.Frame()

	// Both the top-bar Diff button and the expanded Diff panel header must display file count "3".
	countMatches := 0
	for _, txt := range tester.Texts() {
		if txt == "3" {
			countMatches++
		}
	}
	if countMatches < 2 {
		t.Fatalf("expected file count \"3\" in both top bar and diff panel header, got %d matches in %v", countMatches, tester.Texts())
	}
	if !tester.HasText("+5") || !tester.HasText("-3") {
		t.Fatalf("expected aggregate line stats +5 and -3 in diff panel header, texts=%v", tester.Texts())
	}
}

func TestBuildDiffFilesLazyMaterializationAndRelease(t *testing.T) {
	changes := []git.FileChange{
		{Name: "alpha.go", Path: "pkg/alpha.go", ChangeKind: "M", OldContent: "package pkg\nvar a = 1\n", NewContent: "package pkg\nvar a = 2\nvar b = 3\n"},
		{Name: "beta.go", Path: "pkg/beta.go", ChangeKind: "A", OldContent: "", NewContent: "package pkg\nfunc beta() {}\n"},
		{Name: "gamma.go", Path: "pkg/gamma.go", ChangeKind: "M", OldContent: "one\r\ntwo\r\n", NewContent: "one\nthree\n"},
	}

	files := buildDiffFiles(changes)
	if len(files) != 3 {
		t.Fatalf("len(files) = %d, want 3", len(files))
	}
	for _, f := range files {
		if f.PanelDiff != nil || f.InlineDiff != nil {
			t.Fatalf("expected lazy DiffFile %s to defer editor state allocation", f.Path)
		}
		if f.snapshot == nil {
			t.Fatalf("expected lazy DiffFile %s to retain compressed snapshot", f.Path)
		}
	}
	if files[2].Added != 1 || files[2].Deleted != 1 {
		t.Fatalf("CRLF diff counts = +%d -%d, want +1 -1", files[2].Added, files[2].Deleted)
	}

	// captureDiffInputs must match without materializing any editor buffers.
	inputs := captureDiffInputs(files)
	if !inputs.matches(changes) {
		t.Fatalf("captureDiffInputs failed to match identical lazy changes")
	}
	for _, f := range files {
		if f.PanelDiff != nil {
			t.Fatalf("captureDiffInputs unexpectedly materialized PanelDiff for %s", f.Path)
		}
	}

	// Rendering the Diff panel materializes ONLY the active file and releases others on switch.
	a, tester := newHeadlessApp(false, "zh-Hans")
	th := a.activeThread()
	th.Files = files
	a.ShowDiff = true
	a.ActiveFileIdx = 0
	a.Sync()
	tester.Frame()

	if files[0].PanelDiff == nil {
		t.Fatalf("expected active file 0 to materialize PanelDiff when rendered")
	}
	if files[1].PanelDiff != nil || files[2].PanelDiff != nil {
		t.Fatalf("expected unselected files 1 and 2 to stay lazy (nil PanelDiff)")
	}

	// Switch to file 1: file 1 materializes and file 0 releases its PanelDiff while keeping snapshot.
	a.ActiveFileIdx = 1
	a.markDiff()
	tester.Frame()
	if files[1].PanelDiff == nil {
		t.Fatalf("expected newly active file 1 to materialize PanelDiff")
	}
	if files[0].PanelDiff != nil {
		t.Fatalf("expected previously viewed file 0 to release PanelDiff after switching away")
	}
	if old, next, ok := files[0].diffTexts(); !ok || old != changes[0].OldContent || next != changes[0].NewContent {
		t.Fatalf("file 0 snapshot failed to restore cleanly after release: ok=%v", ok)
	}
}
