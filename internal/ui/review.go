package mycodeui

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui/editor"
	"mycode/internal/config"
)

func reviewSide(file *DiffFile, old bool) *editor.Buffer {
	if file == nil {
		return nil
	}
	panel := file.ensurePanelDiff()
	if panel == nil {
		return nil
	}
	if old {
		return panel.Old
	}
	return panel.New
}

func captureReviewAnchor(file *DiffFile, selected editor.DiffLineRange) (config.SavedReviewAnchor, bool) {
	old := selected.Side == editor.DiffOld
	buffer := reviewSide(file, old)
	if buffer == nil || cleanRelPath(file.Path) == "" {
		return config.SavedReviewAnchor{}, false
	}
	snapshot := buffer.Snapshot()
	if selected.Start < 0 || selected.End < selected.Start || selected.End >= snapshot.LineCount() {
		return config.SavedReviewAnchor{}, false
	}
	first, last := max(0, selected.Start-1), min(snapshot.LineCount(), selected.End+2)
	lines := make([]string, 0, last-first)
	for line := first; line < last; line++ {
		lines = append(lines, snapshot.Line(line))
	}
	return config.SavedReviewAnchor{
		Path: cleanRelPath(file.Path), Old: old, Start: selected.Start, End: selected.End,
		Offset: selected.Start - first, Context: lines, Digest: fmt.Sprintf("%x", sha256.Sum256([]byte(snapshot.String()))),
	}, true
}

func reviewLocation(anchor config.SavedReviewAnchor, file *DiffFile) (editor.DiffLineRange, bool) {
	buffer := reviewSide(file, anchor.Old)
	if buffer == nil || cleanRelPath(file.Path) != anchor.Path || len(anchor.Context) == 0 {
		return editor.DiffLineRange{}, false
	}
	snapshot := buffer.Snapshot()
	length := anchor.End - anchor.Start + 1
	if anchor.Start < 0 || length <= 0 || anchor.Offset < 0 || anchor.Offset > len(anchor.Context)-length {
		return editor.DiffLineRange{}, false
	}
	location := editor.DiffLineRange{Side: editor.DiffNew, Start: anchor.Start, End: anchor.End}
	if anchor.Old {
		location.Side = editor.DiffOld
	}
	text := snapshot.String()
	if anchor.Digest == fmt.Sprintf("%x", sha256.Sum256([]byte(text))) && anchor.End < snapshot.LineCount() {
		return location, true
	}
	// Re-anchor only when the selected lines and their surrounding context
	// match in exactly one place. Repeated snippets require manual selection.
	match := -1
	lines := strings.Split(text, "\n")
	for i := 0; i <= len(lines)-len(anchor.Context); i++ {
		if slices.Equal(lines[i:i+len(anchor.Context)], anchor.Context) {
			if match >= 0 {
				return editor.DiffLineRange{}, false
			}
			match = i
		}
	}
	if match < 0 {
		return editor.DiffLineRange{}, false
	}
	location.Start = match + anchor.Offset
	location.End = location.Start + length - 1
	return location, true
}

func locateReviewNote(note config.SavedReviewNote, files []*DiffFile) (editor.DiffLineRange, bool) {
	for _, file := range files {
		if location, ok := reviewLocation(note.Anchor, file); ok {
			return location, true
		}
	}
	return editor.DiffLineRange{}, false
}

func reviewLineLabel(path string, r editor.DiffLineRange) string {
	if r.Start == r.End {
		return fmt.Sprintf("%s:%d", path, r.Start+1)
	}
	return fmt.Sprintf("%s:%d–%d", path, r.Start+1, r.End+1)
}

func buildReviewPrompt(intro string, notes []config.SavedReviewNote, files []*DiffFile) (string, int) {
	var prompt strings.Builder
	var stale int
	for _, note := range notes {
		if note.Resolved {
			continue
		}
		r, ok := locateReviewNote(note, files)
		if !ok {
			stale++
			continue
		}
		if prompt.Len() == 0 {
			prompt.WriteString(intro)
		}
		side := "new"
		if note.Anchor.Old {
			side = "old"
		}
		fmt.Fprintf(&prompt, "\n\n- %s (%s)\n  %s", reviewLineLabel(note.Anchor.Path, r), side, strings.ReplaceAll(note.Text, "\n", "\n  "))
	}
	return prompt.String(), stale
}
