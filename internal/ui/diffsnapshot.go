package mycodeui

import (
	"bytes"
	"compress/flate"
	"context"
	"io"

	"mycode/internal/core"
	"mycode/internal/git"
)

// A turn outlives the working tree diff. Keep its two texts together so the
// editor, syntax state and layout caches can be collected after a refresh.
type diffSnapshot struct {
	data       []byte
	split      int
	compressed bool
}

func snapshotChanges(changes []git.FileChange, live []*DiffFile) *InlineDiffBlock {
	if len(changes) == 0 {
		return nil
	}
	byPath := make(map[string]*DiffFile, len(live))
	for _, file := range live {
		byPath[file.Path] = file
	}
	var writer *flate.Writer
	block := &InlineDiffBlock{}
	for _, ch := range changes {
		file := byPath[ch.Path]
		// A commit during a turn can leave only part of its edits in the working tree.
		if file == nil || file.ChangeKind != ch.ChangeKind || file.PanelDiff == nil ||
			file.PanelDiff.Old.String() != ch.OldContent || file.PanelDiff.New.String() != ch.NewContent {
			file = newDiffFile(ch.Name, ch.Path, ch.ChangeKind, ch.OldContent, ch.NewContent)
		}
		snap := &diffSnapshot{split: len(ch.OldContent)}
		size := len(ch.OldContent) + len(ch.NewContent)
		if size >= 4096 {
			var buf bytes.Buffer
			if writer == nil {
				writer, _ = flate.NewWriter(&buf, flate.BestSpeed)
			} else {
				writer.Reset(&buf)
			}
			io.WriteString(writer, ch.OldContent)
			io.WriteString(writer, ch.NewContent)
			if writer.Close() == nil && buf.Len() < size {
				snap.data = buf.Bytes()
				snap.compressed = true
			}
		}
		if !snap.compressed {
			snap.data = append(make([]byte, 0, size), ch.OldContent...)
			snap.data = append(snap.data, ch.NewContent...)
		}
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
	data := snap.data
	if snap.compressed {
		r := flate.NewReader(bytes.NewReader(data))
		defer r.Close()
		var err error
		if data, err = io.ReadAll(r); err != nil || len(data) < snap.split {
			return nil
		}
	}
	return newDiffFile(file.Name, file.Path, file.ChangeKind, string(data[:snap.split]), string(data[snap.split:]))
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
