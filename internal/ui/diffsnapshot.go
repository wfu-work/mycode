package mycodeui

import (
	"context"

	"mycode/internal/core"
	"mycode/internal/git"
	"mycode/internal/ui/diff"
)

func snapshotChanges(changes []git.FileChange, live []*DiffFile) *InlineDiffBlock {
	if len(changes) == 0 {
		return nil
	}
	byPath := make(map[string]*DiffFile, len(live))
	for _, file := range live {
		byPath[file.Path] = file
	}
	var encoder diff.Encoder
	block := &InlineDiffBlock{}
	for _, ch := range changes {
		file := byPath[ch.Path]
		// A commit during a turn can leave only part of its edits in the working tree.
		if file == nil || file.ChangeKind != ch.ChangeKind || file.PanelDiff == nil ||
			file.PanelDiff.Old.String() != ch.OldContent || file.PanelDiff.New.String() != ch.NewContent {
			file = newDiffFile(ch.Name, ch.Path, ch.ChangeKind, ch.OldContent, ch.NewContent)
		}
		snap := encoder.Capture(ch.OldContent, ch.NewContent)
		block.Paths = append(block.Paths, ch.Path)
		block.Files = append(block.Files, &DiffFile{Name: file.Name, Path: file.Path, ChangeKind: file.ChangeKind, Added: file.Added, Deleted: file.Deleted, snapshot: snap})
	}
	return block
}

func (file *DiffFile) restoreDiff() *DiffFile {
	snap := file.snapshot
	if snap == nil {
		return file
	}
	old, next, ok := snap.Restore()
	if !ok {
		return nil
	}
	return newDiffFile(file.Name, file.Path, file.ChangeKind, old, next)
}

func (a *App) openTurnDiff(th *Thread, file *DiffFile) {
	if file.snapshot == nil {
		a.setPreviewFile(th.ID, file)
		return
	}
	a.clearPreviewFile()
	request := a.previewRequestSeq
	ctx, cancel := context.WithCancel(context.Background())
	a.cancelTurnPreview = cancel
	a.diffRefreshWG.Add(1)
	go func() {
		defer a.diffRefreshWG.Done()
		defer cancel()
		if core.AcquireDiffWorker(ctx) != nil {
			return
		}
		defer core.ReleaseDiffWorker()
		if ctx.Err() != nil {
			return
		}
		preview := file.restoreDiff()
		a.postOnUI(func() {
			// A more recent selection or a dismissed drawer wins over this decode.
			if preview != nil && request == a.previewRequestSeq && a.ActiveThreadID == th.ID && a.ShowDiff {
				a.setPreviewFile(th.ID, preview)
				a.markDiff()
			}
		})
	}()
}
